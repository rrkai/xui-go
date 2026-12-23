package service

import (
	"encoding/json"

	"github.com/alireza0/x-ui/database"
	"github.com/alireza0/x-ui/database/model"
	"github.com/alireza0/x-ui/logger"
	"github.com/alireza0/x-ui/util/common"
	"github.com/alireza0/x-ui/xray"

	"gorm.io/gorm"
)

type OutboundService struct {
	xrayApi        xray.XrayAPI
	settingService SettingService
}

func (s *OutboundService) GetAllOutbounds() ([]*model.Outbound, error) {
	db := database.GetDB()
	var outbounds []*model.Outbound
	err := db.Model(model.Outbound{}).Order("sort asc, id asc").Find(&outbounds).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return nil, err
	}
	return outbounds, nil
}

func (s *OutboundService) GetOutbound(id int) (*model.Outbound, error) {
	db := database.GetDB()
	outbound := &model.Outbound{}
	err := db.Model(model.Outbound{}).First(outbound, id).Error
	if err != nil {
		return nil, err
	}
	return outbound, nil
}

func (s *OutboundService) checkTagExist(tag string, ignoreId int) (bool, error) {
	db := database.GetDB().Model(model.Outbound{}).Where("tag = ?", tag)
	if ignoreId > 0 {
		db = db.Where("id != ?", ignoreId)
	}
	var count int64
	err := db.Count(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func (s *OutboundService) AddOutbound(outbound *model.Outbound) (*model.Outbound, bool, error) {
	exist, err := s.checkTagExist(outbound.Tag, 0)
	if err != nil {
		return outbound, false, err
	}
	if exist {
		return outbound, false, common.NewError("Tag already exists:", outbound.Tag)
	}
	if err = xray.CheckOutboundForCore(outbound.GenXrayOutboundConfig()); err != nil {
		return outbound, false, err
	}

	db := database.GetDB()
	var maxSort int
	db.Model(model.Outbound{}).Select("COALESCE(MAX(sort), -1)").Scan(&maxSort)
	outbound.Sort = maxSort + 1

	err = db.Save(outbound).Error
	if err != nil {
		return outbound, false, err
	}
	(&SyncStateService{}).Touch(SyncKindOutbound, outbound.Tag, false)

	needRestart := false
	if p != nil && p.IsRunning() {
		s.xrayApi.Init(p.GetAPIAddr())
		outboundJson, err1 := json.MarshalIndent(outbound.GenXrayOutboundConfig(), "", "  ")
		if err1 != nil {
			logger.Debug("Unable to marshal outbound config:", err1)
			needRestart = true
		} else {
			err1 = s.xrayApi.AddOutbound(outboundJson)
			if err1 == nil {
				logger.Debug("New outbound added by api:", outbound.Tag)
			} else {
				logger.Debug("Unable to add outbound by api:", err1)
				needRestart = true
			}
		}
		s.xrayApi.Close()
	}

	return outbound, needRestart, nil
}

func (s *OutboundService) promoteOutboundDefault(outbound *model.Outbound, payload []byte) error {
	logger.Debug("Promoting outbound as default by api:", outbound.Tag)
	if err := s.xrayApi.DelOutbound(outbound.Tag); err != nil {
		return err
	}
	return s.xrayApi.AddOutbound(payload)
}

func (s *OutboundService) DelOutbound(id int) (bool, error) {
	db := database.GetDB()
	outbound, err := s.GetOutbound(id)
	if err != nil {
		return false, err
	}
	wasFirst := s.isFirstOutbound(outbound)

	needRestart := false
	if p != nil && p.IsRunning() {
		s.xrayApi.Init(p.GetAPIAddr())
		err1 := s.xrayApi.DelOutbound(outbound.Tag)
		if err1 == nil {
			logger.Debug("Outbound deleted by api:", outbound.Tag)
			if wasFirst {
				var next model.Outbound
				nextErr := db.Model(model.Outbound{}).Where("id != ?", outbound.Id).
					Order("sort asc, id asc").First(&next).Error
				if nextErr != nil && !database.IsNotFound(nextErr) {
					logger.Warning("Unable to find next outbound for default promotion:", nextErr)
					needRestart = true
				} else if nextErr == nil {
					nextJson, marshalErr := json.MarshalIndent(next.GenXrayOutboundConfig(), "", "  ")
					if marshalErr != nil {
						logger.Warning("Unable to marshal outbound config for default promotion:", next.Tag, " ", marshalErr)
						needRestart = true
					} else if err1 = s.promoteOutboundDefault(&next, nextJson); err1 != nil {
						logger.Warning("Unable to promote default outbound by api, falling back to restart:", next.Tag, " ", err1)
						needRestart = true
					}
				}
			}
		} else {
			logger.Debug("Unable to delete outbound by api:", err1)
			needRestart = true
		}
		s.xrayApi.Close()
	}

	err = db.Delete(model.Outbound{}, id).Error
	if err == nil {
		(&SyncStateService{}).Touch(SyncKindOutbound, outbound.Tag, true)
	}
	return needRestart, err
}

func (s *OutboundService) UpdateOutbound(outbound *model.Outbound) (*model.Outbound, bool, error) {
	exist, err := s.checkTagExist(outbound.Tag, outbound.Id)
	if err != nil {
		return outbound, false, err
	}
	if exist {
		return outbound, false, common.NewError("Tag already exists:", outbound.Tag)
	}
	if err = xray.CheckOutboundForCore(outbound.GenXrayOutboundConfig()); err != nil {
		return outbound, false, err
	}

	oldOutbound, err := s.GetOutbound(outbound.Id)
	if err != nil {
		return outbound, false, err
	}
	wasFirst := s.isFirstOutbound(oldOutbound)
	previousJson, _ := json.MarshalIndent(oldOutbound.GenXrayOutboundConfig(), "", "  ")

	oldTag := oldOutbound.Tag
	oldOutbound.SendThrough = outbound.SendThrough
	oldOutbound.Protocol = outbound.Protocol
	oldOutbound.Settings = outbound.Settings
	oldOutbound.Tag = outbound.Tag
	oldOutbound.StreamSettings = outbound.StreamSettings
	oldOutbound.ProxySettings = outbound.ProxySettings
	oldOutbound.Mux = outbound.Mux
	oldOutbound.TargetStrategy = outbound.TargetStrategy

	needRestart := false
	if p != nil && p.IsRunning() {
		s.xrayApi.Init(p.GetAPIAddr())
		outboundJson, err2 := json.MarshalIndent(oldOutbound.GenXrayOutboundConfig(), "", "  ")
		if err2 != nil {
			logger.Debug("Unable to marshal updated outbound config:", err2)
			needRestart = true
		} else if oldTag != oldOutbound.Tag {
			// Add the replacement before removing the old handler so the
			// outbound keeps working if the new configuration is rejected.
			if err2 = s.xrayApi.AddOutbound(outboundJson); err2 != nil {
				logger.Debug("Unable to update outbound by api:", err2)
				needRestart = true
			} else if err2 = s.xrayApi.DelOutbound(oldTag); err2 != nil {
				logger.Debug("Unable to delete replaced outbound by api:", err2)
				needRestart = true
			} else if wasFirst {
				// Removing the default handler clears Xray's default route;
				// re-adding the new handler takes over as default.
				if err2 = s.promoteOutboundDefault(oldOutbound, outboundJson); err2 != nil {
					logger.Warning("Unable to promote updated default outbound by api, falling back to restart:", oldOutbound.Tag, " ", err2)
					needRestart = true
				}
			}
		} else {
			if err2 = s.xrayApi.DelOutbound(oldTag); err2 != nil {
				logger.Debug("Unable to delete old outbound by api:", err2)
				needRestart = true
			} else if err2 = s.xrayApi.AddOutbound(outboundJson); err2 != nil {
				logger.Debug("Unable to update outbound by api:", err2)
				if len(previousJson) > 0 {
					_ = s.xrayApi.AddOutbound(previousJson)
				}
				needRestart = true
			}
		}
		s.xrayApi.Close()
	}

	db := database.GetDB()
	err = db.Save(oldOutbound).Error
	if err == nil {
		stateService := &SyncStateService{}
		stateService.Touch(SyncKindOutbound, oldOutbound.Tag, false)
		if oldTag != "" && oldTag != oldOutbound.Tag {
			stateService.Touch(SyncKindOutbound, oldTag, true)
		}
	}
	return outbound, needRestart, err
}

func (s *OutboundService) isFirstOutbound(outbound *model.Outbound) bool {
	if outbound == nil {
		return false
	}
	var firstId int
	err := database.GetDB().Model(model.Outbound{}).
		Select("id").Order("sort asc, id asc").Limit(1).Scan(&firstId).Error
	if err != nil {
		return false
	}
	return firstId == outbound.Id
}

func (s *OutboundService) SetFirstOutbound(id int) error {
	db := database.GetDB()
	outbound, err := s.GetOutbound(id)
	if err != nil {
		return err
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(model.Outbound{}).Where("sort < ?", outbound.Sort).
			Update("sort", gorm.Expr("sort + 1")).Error; err != nil {
			return err
		}
		return tx.Model(model.Outbound{}).Where("id = ?", id).Update("sort", 0).Error
	})
	if err != nil {
		return err
	}
	all, err := s.GetAllOutbounds()
	if err != nil {
		return err
	}
	stateService := &SyncStateService{}
	for _, item := range all {
		stateService.Touch(SyncKindOutbound, item.Tag, false)
	}
	return nil
}

func (s *OutboundService) ResetTraffic(id int) error {
	db := database.GetDB()
	return db.Model(model.Outbound{}).Where("id = ?", id).
		Updates(map[string]interface{}{"up": 0, "down": 0}).Error
}

func (s *OutboundService) ResetAllTraffics() error {
	db := database.GetDB()
	return db.Model(model.Outbound{}).Where("1 = 1").
		Updates(map[string]interface{}{"up": 0, "down": 0}).Error
}

func (s *OutboundService) GetOutboundSummariesJSON() (string, error) {
	outbounds, err := s.GetAllOutbounds()
	if err != nil {
		return "", err
	}
	summaries := make([]map[string]interface{}, 0, len(outbounds))
	for _, o := range outbounds {
		var settings interface{}
		if len(o.Settings) > 0 {
			json.Unmarshal([]byte(o.Settings), &settings)
		}
		summaries = append(summaries, map[string]interface{}{
			"id":       o.Id,
			"tag":      o.Tag,
			"protocol": o.Protocol,
			"settings": settings,
			// editing one field must not drop the rest of the outbound
			"streamSettings": o.StreamSettings,
			"proxySettings":  o.ProxySettings,
			"mux":            o.Mux,
			"sendThrough":    o.SendThrough,
			"targetStrategy": o.TargetStrategy,
		})
	}
	result, _ := json.Marshal(summaries)
	return string(result), nil
}

func (s *OutboundService) GetOutboundReverseTags() (string, error) {
	outbounds, err := s.GetAllOutbounds()
	if err != nil {
		return "", err
	}
	var tags []string
	for _, o := range outbounds {
		if o.Protocol != "vless" {
			continue
		}
		var settings map[string]interface{}
		if json.Unmarshal([]byte(o.Settings), &settings) != nil {
			continue
		}
		reverse, ok := settings["reverse"].(map[string]interface{})
		if !ok {
			continue
		}
		if tag, ok := reverse["tag"].(string); ok && tag != "" {
			tags = append(tags, tag)
		}
	}
	result, _ := json.Marshal(tags)
	return string(result), nil
}

func (s *OutboundService) GetOutboundTags() (string, error) {
	db := database.GetDB()
	var tags []string
	err := db.Model(model.Outbound{}).Select("tag").Order("sort asc, id asc").Find(&tags).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return "", err
	}
	result, _ := json.Marshal(tags)
	return string(result), nil
}

func (s *OutboundService) AddTraffic(traffics []*xray.Traffic) error {
	hasOutboundTraffic := false
	for _, traffic := range traffics {
		if !traffic.IsInbound {
			hasOutboundTraffic = true
			break
		}
	}
	if !hasOutboundTraffic {
		if p != nil {
			p.SetOnlineOutbounds(nil)
		}
		return nil
	}

	var onlineOutbounds []string
	deltas := make([]trafficDelta, 0, len(traffics))
	for _, traffic := range traffics {
		if traffic.IsInbound {
			continue
		}
		deltas = append(deltas, trafficDelta{key: traffic.Tag, up: traffic.Up, down: traffic.Down})
		if traffic.Up+traffic.Down > 0 {
			onlineOutbounds = append(onlineOutbounds, traffic.Tag)
		}
	}
	if err := addTrafficByKey(database.GetDB(), "outbounds", "tag", deltas); err != nil {
		return err
	}
	if p != nil {
		p.SetOnlineOutbounds(onlineOutbounds)
	}
	return nil
}

func (s *OutboundService) GetOnlineOutbounds() []string {
	if p == nil {
		return nil
	}
	return p.GetOnlineOutbounds()
}
