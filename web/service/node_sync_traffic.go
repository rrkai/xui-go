package service

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/alireza0/x-ui/config"
	"github.com/alireza0/x-ui/database"
	"github.com/alireza0/x-ui/database/model"
	"github.com/alireza0/x-ui/logger"
	"github.com/alireza0/x-ui/util/common"
	"github.com/alireza0/x-ui/xray"

	"gorm.io/gorm"
)

// SyncTrafficPayload mirrors local traffic counters to standby peers so a
// failover keeps the usage shown by the panel and the quota checks.
type SyncTrafficPayload struct {
	App       string              `json:"app,omitempty"`
	Version   string              `json:"version,omitempty"`
	PanelId   string              `json:"panelId"`
	SentAt    int64               `json:"sentAt"`
	Clients   []SyncTrafficClient `json:"clients"`
	Inbounds  []SyncTrafficTag    `json:"inbounds,omitempty"`
	Outbounds []SyncTrafficTag    `json:"outbounds,omitempty"`
}

type SyncTrafficClient struct {
	Email  string `json:"email"`
	Up     int64  `json:"up"`
	Down   int64  `json:"down"`
	Enable bool   `json:"enable"`
}

type SyncTrafficTag struct {
	Tag  string `json:"tag"`
	Up   int64  `json:"up"`
	Down int64  `json:"down"`
}

type SyncTrafficApplyResult struct {
	Clients        int `json:"clients"`
	ClientsSkipped int `json:"clientsSkipped"`
	Inbounds       int `json:"inbounds"`
	Outbounds      int `json:"outbounds"`
}

type trafficEnableChange struct {
	inboundId int
	email     string
	enable    bool
}

func (s *NodeSyncService) TrafficSyncConfig() (bool, int, error) {
	enabled, err := s.settingService.GetSyncTrafficEnable()
	if err != nil {
		return false, 0, err
	}
	interval, err := s.settingService.GetSyncTrafficInterval()
	if err != nil {
		return enabled, 0, err
	}
	return enabled, interval, nil
}

func (s *NodeSyncService) SetTrafficSyncConfig(enabled bool, interval int) error {
	if !trafficSyncIntervals[interval] {
		return common.NewError("流量同步频率无效")
	}
	if err := s.settingService.SetSyncTrafficInterval(interval); err != nil {
		return err
	}
	if err := s.settingService.SetSyncTrafficEnable(enabled); err != nil {
		return err
	}
	trafficSyncAttemptMu.Lock()
	trafficSyncAttemptAt = map[int]int64{}
	trafficSyncAttemptMu.Unlock()
	return nil
}

// TrafficSyncTick pushes the local traffic snapshot to every ready downstream
// peer that is due. It is independent from the configuration sync interval.
func (s *NodeSyncService) TrafficSyncTick() {
	if !trafficSyncMu.TryLock() {
		return
	}
	defer trafficSyncMu.Unlock()

	enabled, err := s.settingService.GetSyncTrafficEnable()
	if err != nil || !enabled {
		return
	}
	interval, err := s.settingService.GetSyncTrafficInterval()
	if err != nil || interval <= 0 {
		return
	}

	nodes := make([]*model.SyncNode, 0, 8)
	if err := database.GetDB().Order("sort asc, id asc").Find(&nodes).Error; err != nil {
		return
	}
	now := time.Now().Unix()
	for _, node := range nodes {
		if node.Passive || !node.Ready || node.PeerId == "" {
			continue
		}
		trafficSyncAttemptMu.Lock()
		last := trafficSyncAttemptAt[node.Id]
		due := last == 0 || now-last >= int64(interval)*60
		if due {
			trafficSyncAttemptAt[node.Id] = now
		}
		trafficSyncAttemptMu.Unlock()
		if !due {
			continue
		}
		if err := s.pushTrafficSnapshot(node); err != nil {
			logger.Warning("node sync: traffic sync peer ", node.Id, " failed: ", err)
		}
	}
}

func (s *NodeSyncService) pushTrafficSnapshot(node *model.SyncNode) error {
	password, err := decryptSyncPassword(node.Password)
	if err != nil {
		return common.NewError("节点密码解密失败，请重新编辑节点信息")
	}
	client, err := newPanelClient(node.Address, syncRequestTimeout)
	if err != nil {
		return err
	}
	if err := client.login(node.Username, password); err != nil {
		return err
	}
	info, err := client.info()
	if err != nil {
		return err
	}
	if info.PanelId != node.PeerId {
		return common.NewError("对端面板标识与记录不一致，请删除后重新添加")
	}
	payload, err := s.buildTrafficPayload()
	if err != nil {
		return err
	}
	result := &SyncTrafficApplyResult{}
	if err := client.postJSON("/xui/node_sync/receive-traffic", payload, result); err != nil {
		if strings.Contains(err.Error(), "HTTP 404") {
			return common.NewError("对端版本不支持流量同步，请把两端面板都升级到新版")
		}
		return err
	}
	return nil
}

func (s *NodeSyncService) buildTrafficPayload() (*SyncTrafficPayload, error) {
	panelId, err := s.settingService.GetPanelUUID()
	if err != nil {
		return nil, err
	}
	payload := &SyncTrafficPayload{
		App:     SyncAppID,
		Version: config.GetVersion(),
		PanelId: panelId,
		SentAt:  time.Now().UnixMilli(),
	}
	db := database.GetDB()
	if err := db.Model(&xray.ClientTraffic{}).
		Where("email <> ''").
		Select("email, up, down, enable").
		Order("id asc").
		Scan(&payload.Clients).Error; err != nil {
		return nil, err
	}
	if err := db.Model(&model.Inbound{}).
		Where("tag <> ''").
		Select("tag, up, down").
		Order("id asc").
		Scan(&payload.Inbounds).Error; err != nil {
		return nil, err
	}
	if err := db.Model(&model.Outbound{}).
		Where("tag <> ''").
		Select("tag, up, down").
		Order("id asc").
		Scan(&payload.Outbounds).Error; err != nil {
		return nil, err
	}
	return payload, nil
}

func (s *NodeSyncService) ReceiveTraffic(payload *SyncTrafficPayload) (*SyncTrafficApplyResult, error) {
	if payload == nil {
		return nil, common.NewError("流量同步数据为空")
	}
	localPanelId, err := s.settingService.GetPanelUUID()
	if err != nil {
		return nil, err
	}
	if payload.PanelId == "" {
		return nil, common.NewError("对端缺少面板标识，请升级对端")
	}
	if payload.PanelId == localPanelId {
		return nil, common.NewError("不能与自身同步")
	}

	syncOperationMu.Lock()
	defer syncOperationMu.Unlock()

	var peerCount int64
	if err := database.GetDB().Model(&model.SyncNode{}).
		Where("peer_id = ?", payload.PanelId).
		Count(&peerCount).Error; err != nil {
		return nil, err
	}
	if peerCount == 0 {
		return nil, common.NewError("未知对端，请先完成一次节点同步")
	}
	return s.applyTrafficSnapshot(payload)
}

func (s *NodeSyncService) applyTrafficSnapshot(payload *SyncTrafficPayload) (*SyncTrafficApplyResult, error) {
	db := database.GetDB()
	result := &SyncTrafficApplyResult{}
	transitions := make([]trafficEnableChange, 0)
	now := time.Now().Unix() * 1000

	err := db.Transaction(func(tx *gorm.DB) error {
		oldClients := make([]*xray.ClientTraffic, 0)
		if err := tx.Find(&oldClients).Error; err != nil {
			return err
		}
		byEmail := make(map[string]*xray.ClientTraffic, len(oldClients))
		for _, old := range oldClients {
			byEmail[old.Email] = old
		}
		seen := make(map[string]bool, len(payload.Clients))
		for _, item := range payload.Clients {
			email := strings.TrimSpace(item.Email)
			if email == "" || seen[email] {
				result.ClientsSkipped++
				continue
			}
			seen[email] = true
			old, ok := byEmail[email]
			if !ok {
				result.ClientsSkipped++
				continue
			}
			enable := item.Enable
			if enable && ((old.Total > 0 && item.Up+item.Down >= old.Total) || (old.ExpiryTime > 0 && old.ExpiryTime <= now)) {
				enable = false
			}
			if old.Up == item.Up && old.Down == item.Down && old.Enable == enable {
				continue
			}
			if old.Enable != enable {
				transitions = append(transitions, trafficEnableChange{
					inboundId: old.InboundId,
					email:     email,
					enable:    enable,
				})
			}
			if err := tx.Model(xray.ClientTraffic{}).Where("id = ?", old.Id).Updates(map[string]interface{}{
				"up":     item.Up,
				"down":   item.Down,
				"enable": enable,
			}).Error; err != nil {
				return err
			}
			result.Clients++
		}

		oldInbounds := make([]*model.Inbound, 0)
		if err := tx.Model(&model.Inbound{}).Select("id, tag, up, down").Find(&oldInbounds).Error; err != nil {
			return err
		}
		inboundByTag := make(map[string]*model.Inbound, len(oldInbounds))
		for _, old := range oldInbounds {
			inboundByTag[old.Tag] = old
		}
		for _, item := range payload.Inbounds {
			tag := strings.TrimSpace(item.Tag)
			if tag == "" {
				continue
			}
			old, ok := inboundByTag[tag]
			if !ok || (old.Up == item.Up && old.Down == item.Down) {
				continue
			}
			if err := tx.Model(&model.Inbound{}).Where("id = ?", old.Id).Updates(map[string]interface{}{
				"up":   item.Up,
				"down": item.Down,
			}).Error; err != nil {
				return err
			}
			result.Inbounds++
		}

		oldOutbounds := make([]*model.Outbound, 0)
		if err := tx.Model(&model.Outbound{}).Select("id, tag, up, down").Find(&oldOutbounds).Error; err != nil {
			return err
		}
		outboundByTag := make(map[string]*model.Outbound, len(oldOutbounds))
		for _, old := range oldOutbounds {
			outboundByTag[old.Tag] = old
		}
		for _, item := range payload.Outbounds {
			tag := strings.TrimSpace(item.Tag)
			if tag == "" {
				continue
			}
			old, ok := outboundByTag[tag]
			if !ok || (old.Up == item.Up && old.Down == item.Down) {
				continue
			}
			if err := tx.Model(&model.Outbound{}).Where("id = ?", old.Id).Updates(map[string]interface{}{
				"up":   item.Up,
				"down": item.Down,
			}).Error; err != nil {
				return err
			}
			result.Outbounds++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.applyTrafficEnableTransitions(transitions)
	return result, nil
}

// applyTrafficEnableTransitions keeps the standby Xray user list consistent
// with the enabled flag received from the active panel. Normal traffic ticks
// do not change this flag, so this only runs when a client is blocked or
// re-enabled after a reset.
func (s *NodeSyncService) applyTrafficEnableTransitions(changes []trafficEnableChange) {
	if len(changes) == 0 || p == nil || !p.IsRunning() {
		return
	}
	api := &xray.XrayAPI{}
	if err := api.Init(p.GetAPIAddr()); err != nil {
		logger.Warning("node sync: connect xray api for traffic sync failed: ", err)
		(&XrayService{}).SetToNeedRestart()
		return
	}
	defer api.Close()

	inboundService := &InboundService{}
	inboundCache := make(map[int]*model.Inbound, len(changes))
	needRestart := false
	for _, change := range changes {
		inbound, ok := inboundCache[change.inboundId]
		if !ok {
			loaded, err := inboundService.GetInbound(change.inboundId)
			if err != nil {
				continue
			}
			inbound = loaded
			inboundCache[change.inboundId] = inbound
		}
		if change.enable {
			if !inbound.Enable {
				continue
			}
			clients, err := inboundService.GetClients(inbound)
			if err != nil {
				continue
			}
			var settings map[string]interface{}
			if err := json.Unmarshal([]byte(inbound.Settings), &settings); err != nil {
				continue
			}
			for i := range clients {
				client := &clients[i]
				if client.Email != change.email || !client.Enable {
					continue
				}
				if err := api.AddUser(string(inbound.Protocol), inbound.Tag, xrayUserPayload(settings, client)); err != nil {
					if !strings.Contains(strings.ToLower(err.Error()), "already") {
						logger.Debug("node sync: re-enable client by api failed: ", err)
						needRestart = true
					}
				}
				break
			}
		} else {
			if err := api.RemoveUser(inbound.Tag, change.email); err != nil {
				if !strings.Contains(strings.ToLower(err.Error()), "not found") {
					logger.Debug("node sync: disable client by api failed: ", err)
					needRestart = true
				}
			}
		}
	}
	if needRestart {
		(&XrayService{}).SetToNeedRestart()
	}
}
