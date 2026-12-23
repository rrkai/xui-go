package service

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"strings"
	"time"

	"github.com/alireza0/x-ui/database"
	"github.com/alireza0/x-ui/database/model"
	"github.com/alireza0/x-ui/logger"
	"github.com/alireza0/x-ui/util/common"
	"github.com/alireza0/x-ui/xray"

	"gorm.io/gorm"
)

type InboundService struct {
	xrayApi xray.XrayAPI
}

const (
	safeBatchSize = 500
	// dailyTrafficBatchSize keeps the multi-row upsert well below SQLite's
	// bound-parameter limit (4 parameters per row).
	dailyTrafficBatchSize = 250
	maxSpeedKbps          = 100_000_000
)

func validateInboundSpeed(inbound *model.Inbound) error {
	if inbound.SpeedUp < 0 || inbound.SpeedUp > maxSpeedKbps {
		return common.NewError("inbound speedUp must be between 0 and 100000000 kbps:", inbound.SpeedUp)
	}
	if inbound.SpeedDown < 0 || inbound.SpeedDown > maxSpeedKbps {
		return common.NewError("inbound speedDown must be between 0 and 100000000 kbps:", inbound.SpeedDown)
	}
	return nil
}

func (s *InboundService) GetInbounds(userId int) ([]*model.Inbound, error) {
	db := database.GetDB()
	var inbounds []*model.Inbound
	err := db.Model(model.Inbound{}).Preload("ClientStats").Where("user_id = ?", userId).Find(&inbounds).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return nil, err
	}
	return inbounds, nil
}

func (s *InboundService) GetAllInbounds() ([]*model.Inbound, error) {
	db := database.GetDB()
	var inbounds []*model.Inbound
	err := db.Model(model.Inbound{}).Preload("ClientStats").Find(&inbounds).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return nil, err
	}
	return inbounds, nil
}

func (s *InboundService) checkPortExist(listen string, port int, ignoreId int) (bool, error) {
	db := database.GetDB()
	if listen == "" || listen == "0.0.0.0" || listen == "::" || listen == "::0" {
		db = db.Model(model.Inbound{}).Where("port = ?", port)
	} else {
		db = db.Model(model.Inbound{}).
			Where("port = ?", port).
			Where(
				db.Model(model.Inbound{}).Where(
					"listen = ?", listen,
				).Or(
					"listen = \"\"",
				).Or(
					"listen = \"0.0.0.0\"",
				).Or(
					"listen = \"::\"",
				).Or(
					"listen = \"::0\""))
	}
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

// GetFreePort returns a random port in [min, max] that is neither used by an
// existing inbound nor currently bound by another process on this host.
func (s *InboundService) GetFreePort(min, max int) (int, error) {
	if min < 1 || max > 65535 || min > max {
		return 0, common.NewError("invalid port range")
	}
	db := database.GetDB()
	var ports []int
	if err := db.Model(model.Inbound{}).Pluck("port", &ports).Error; err != nil {
		return 0, err
	}
	used := make(map[int]struct{}, len(ports))
	for _, port := range ports {
		used[port] = struct{}{}
	}
	span := int64(max - min + 1)
	for attempt := 0; attempt < 1000; attempt++ {
		n, err := rand.Int(rand.Reader, big.NewInt(span))
		if err != nil {
			return 0, err
		}
		port := min + int(n.Int64())
		if _, exists := used[port]; exists {
			continue
		}
		if !PortAvailable(port) {
			continue
		}
		return port, nil
	}
	return 0, common.NewError("no free port available")
}

// PortAvailable reports whether both TCP and UDP can be bound on the port.
func PortAvailable(port int) bool {
	tcpListener, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return false
	}
	tcpListener.Close()
	udpListener, err := net.ListenPacket("udp", fmt.Sprintf(":%d", port))
	if err != nil {
		return false
	}
	udpListener.Close()
	return true
}

func (s *InboundService) GetClients(inbound *model.Inbound) ([]model.Client, error) {
	settings := map[string][]model.Client{}
	json.Unmarshal([]byte(inbound.Settings), &settings)
	if settings == nil {
		return nil, fmt.Errorf("setting is null")
	}

	clients := settings["clients"]
	if clients == nil {
		return nil, nil
	}
	return clients, nil
}

func (s *InboundService) getAllEmails() ([]string, error) {
	db := database.GetDB()
	var emails []string
	err := db.Raw(`
		SELECT JSON_EXTRACT(client.value, '$.email')
		FROM inbounds,
			JSON_EACH(JSON_EXTRACT(inbounds.settings, '$.clients')) AS client
		`).Scan(&emails).Error
	if err != nil {
		return nil, err
	}
	return emails, nil
}

func (s *InboundService) findDuplicateEmail(clients []model.Client, allEmails []string) string {
	existing := make(map[string]struct{}, len(allEmails))
	for _, email := range allEmails {
		existing[strings.ToLower(email)] = struct{}{}
	}
	seen := make(map[string]struct{}, len(clients))
	for _, client := range clients {
		if client.Email == "" {
			continue
		}
		key := strings.ToLower(client.Email)
		if _, ok := seen[key]; ok {
			return client.Email
		}
		if _, ok := existing[key]; ok {
			return client.Email
		}
		seen[key] = struct{}{}
	}
	return ""
}

func (s *InboundService) checkEmailsExistForClients(clients []model.Client) (string, error) {
	allEmails, err := s.getAllEmails()
	if err != nil {
		return "", err
	}
	return s.findDuplicateEmail(clients, allEmails), nil
}

func (s *InboundService) checkEmailExistForInbound(inbound *model.Inbound) (string, error) {
	clients, err := s.GetClients(inbound)
	if err != nil {
		return "", err
	}
	allEmails, err := s.getAllEmails()
	if err != nil {
		return "", err
	}
	return s.findDuplicateEmail(clients, allEmails), nil
}

func (s *InboundService) AddInbound(inbound *model.Inbound) (*model.Inbound, bool, error) {
	exist, err := s.checkPortExist(inbound.Listen, inbound.Port, 0)
	if err != nil {
		return inbound, false, err
	}
	if exist {
		return inbound, false, common.NewError("Port already exists:", inbound.Port)
	}

	existEmail, err := s.checkEmailExistForInbound(inbound)
	if err != nil {
		return inbound, false, err
	}
	if existEmail != "" {
		return inbound, false, common.NewError("Duplicate email:", existEmail)
	}
	if err := validateInboundSpeed(inbound); err != nil {
		return inbound, false, err
	}
	if err = xray.CheckShadowsocks2022Keys(string(inbound.Protocol), inbound.Settings); err != nil {
		return inbound, false, err
	}
	if err = checkInboundForCore(inbound); err != nil {
		return inbound, false, err
	}

	clients, err := s.GetClients(inbound)
	if err != nil {
		return inbound, false, err
	}

	// Secure client ID
	for _, client := range clients {
		switch inbound.Protocol {
		case "trojan":
			if client.Password == "" {
				return inbound, false, common.NewError("empty client ID")
			}
		case "shadowsocks":
			if client.Email == "" {
				return inbound, false, common.NewError("empty client ID")
			}
		case "hysteria":
			if client.Auth == "" {
				return inbound, false, common.NewError("empty client ID")
			}
		default:
			if client.ID == "" {
				return inbound, false, common.NewError("empty client ID")
			}
		}
	}

	db := database.GetDB()
	tx := db.Begin()

	err = tx.Save(inbound).Error
	if err == nil {
		if len(inbound.ClientStats) == 0 {
			for _, client := range clients {
				s.AddClientStat(tx, inbound.Id, &client)
			}
		}
	} else {
		tx.Rollback()
		return inbound, false, err
	}
	if err = tx.Commit().Error; err != nil {
		return inbound, false, err
	}

	(&SyncStateService{}).Touch(SyncKindInbound, inboundEntryTag(inbound), false)

	needRestart := false
	if inbound.Enable {
		s.xrayApi.Init(p.GetAPIAddr())
		inboundJson, err1 := json.MarshalIndent(inbound.GenXrayInboundConfig(), "", "  ")
		if err1 != nil {
			logger.Debug("Unable to marshal inbound config:", err1)
		}

		err1 = s.xrayApi.AddInbound(inboundJson)
		if err1 == nil {
			logger.Debug("New inbound added by api:", inbound.Tag)
		} else {
			logger.Warning("Unable to add inbound by api, falling back to restart:", inbound.Tag, " ", err1)
			needRestart = true
		}
		s.xrayApi.Close()
	}

	s.syncIpLimitStore(ipLimitUpdatesFromClients(inbound, clients), nil)
	reconcileRateLimit()
	return inbound, needRestart, nil
}

func (s *InboundService) DelInbound(id int) (bool, error) {
	db := database.GetDB()

	inbound, err := s.GetInbound(id)
	if err != nil {
		return false, err
	}
	clients, err := s.GetClients(inbound)
	if err != nil {
		return false, err
	}
	removeEmails := make([]string, 0, len(clients))
	for _, client := range clients {
		if client.Email != "" {
			removeEmails = append(removeEmails, client.Email)
		}
	}

	var tag string
	needRestart := false
	result := db.Model(model.Inbound{}).Select("tag").Where("id = ? and enable = ?", id, true).First(&tag)
	if result.Error == nil {
		s.xrayApi.Init(p.GetAPIAddr())
		err1 := s.xrayApi.DelInbound(tag)
		if err1 == nil {
			logger.Debug("Inbound deleted by api:", tag)
		} else {
			logger.Warning("Unable to delete inbound by api, falling back to restart:", tag, " ", err1)
			needRestart = true
		}
		s.xrayApi.Close()
	} else {
		logger.Debug("No enabled inbound founded to removing by api", tag)
	}

	// Delete client traffics of inbounds
	err = db.Where("inbound_id = ?", id).Delete(xray.ClientTraffic{}).Error
	if err != nil {
		return false, err
	}

	s.syncIpLimitStore(nil, removeEmails)
	err = db.Delete(model.Inbound{}, id).Error
	if err == nil {
		(&SyncStateService{}).Touch(SyncKindInbound, inboundEntryTag(inbound), true)
		reconcileRateLimit()
	}
	return needRestart, err
}

func (s *InboundService) GetInbound(id int) (*model.Inbound, error) {
	db := database.GetDB()
	inbound := &model.Inbound{}
	err := db.Model(model.Inbound{}).First(inbound, id).Error
	if err != nil {
		return nil, err
	}
	return inbound, nil
}

func (s *InboundService) UpdateInbound(inbound *model.Inbound) (*model.Inbound, bool, error) {
	exist, err := s.checkPortExist(inbound.Listen, inbound.Port, inbound.Id)
	if err != nil {
		return inbound, false, err
	}
	if exist {
		return inbound, false, common.NewError("Port already exists:", inbound.Port)
	}
	if err = xray.CheckShadowsocks2022Keys(string(inbound.Protocol), inbound.Settings); err != nil {
		return inbound, false, err
	}
	if err := validateInboundSpeed(inbound); err != nil {
		return inbound, false, err
	}
	if err = checkInboundForCore(inbound); err != nil {
		return inbound, false, err
	}

	oldInbound, err := s.GetInbound(inbound.Id)
	if err != nil {
		return inbound, false, err
	}

	oldClients, err := s.GetClients(oldInbound)
	if err != nil {
		return inbound, false, err
	}

	oldEnabled := oldInbound.Enable
	oldXrayConfig, oldXrayConfigErr := json.Marshal(oldInbound.GenXrayInboundConfig())
	tag := oldInbound.Tag

	db := database.GetDB()
	tx := db.Begin()

	err = s.updateClientTraffics(tx, oldInbound, inbound)
	if err != nil {
		tx.Rollback()
		return inbound, false, err
	}

	oldInbound.Up = inbound.Up
	oldInbound.Down = inbound.Down
	oldInbound.Total = inbound.Total
	oldInbound.Remark = inbound.Remark
	oldInbound.Enable = inbound.Enable
	oldInbound.ExpiryTime = inbound.ExpiryTime
	oldInbound.SpeedUp = inbound.SpeedUp
	oldInbound.SpeedDown = inbound.SpeedDown
	oldInbound.Listen = inbound.Listen
	oldInbound.Port = inbound.Port
	oldInbound.Protocol = inbound.Protocol
	oldInbound.Settings = inbound.Settings
	oldInbound.StreamSettings = inbound.StreamSettings
	oldInbound.Sniffing = inbound.Sniffing
	if inbound.Listen == "" || inbound.Listen == "0.0.0.0" || inbound.Listen == "::" || inbound.Listen == "::0" {
		oldInbound.Tag = fmt.Sprintf("inbound-%v", inbound.Port)
	} else {
		oldInbound.Tag = fmt.Sprintf("inbound-%v:%v", inbound.Listen, inbound.Port)
	}
	if err = tx.Save(oldInbound).Error; err != nil {
		tx.Rollback()
		return inbound, false, err
	}
	if err = tx.Commit().Error; err != nil {
		return inbound, false, err
	}

	stateService := &SyncStateService{}
	stateService.Touch(SyncKindInbound, inboundEntryTag(oldInbound), false)
	if tag != "" && tag != oldInbound.Tag {
		stateService.Touch(SyncKindInbound, tag, true)
	}

	needRestart := false
	// Remarks and rate limits are panel-side data: when the generated Xray
	// config is unchanged, skip the Del/Add round trip entirely so existing
	// connections stay up.
	xrayConfigChanged := oldXrayConfigErr != nil || oldEnabled != oldInbound.Enable || tag != oldInbound.Tag
	if !xrayConfigChanged {
		newXrayConfig, err2 := json.Marshal(oldInbound.GenXrayInboundConfig())
		xrayConfigChanged = err2 != nil || !bytes.Equal(oldXrayConfig, newXrayConfig)
	}
	if xrayConfigChanged {
		s.xrayApi.Init(p.GetAPIAddr())
		if s.xrayApi.DelInbound(tag) == nil {
			logger.Debug("Old inbound deleted by api:", tag)
		}
		if inbound.Enable {
			inboundJson, err2 := json.MarshalIndent(oldInbound.GenXrayInboundConfig(), "", "  ")
			if err2 != nil {
				logger.Debug("Unable to marshal updated inbound config:", err2)
				needRestart = true
			} else {
				err2 = s.xrayApi.AddInbound(inboundJson)
				if err2 == nil {
					logger.Debug("Updated inbound added by api:", oldInbound.Tag)
				} else {
					logger.Warning("Unable to update inbound by api, falling back to restart:", oldInbound.Tag, " ", err2)
					needRestart = true
				}
			}
		}
		s.xrayApi.Close()
	}

	syncInbound := *oldInbound
	syncInbound.Enable = inbound.Enable
	newClients, err := s.GetClients(&syncInbound)
	if err != nil {
		return inbound, needRestart, err
	}
	s.syncIpLimitStore(
		ipLimitUpdatesFromClients(&syncInbound, newClients),
		ipLimitRemovedEmails(oldClients, newClients),
	)
	reconcileRateLimit()
	return inbound, needRestart, nil
}

func (s *InboundService) updateClientTraffics(tx *gorm.DB, oldInbound *model.Inbound, newInbound *model.Inbound) error {
	oldClients, err := s.GetClients(oldInbound)
	if err != nil {
		return err
	}
	newClients, err := s.GetClients(newInbound)
	if err != nil {
		return err
	}

	var emailExists bool

	for _, oldClient := range oldClients {
		emailExists = false
		for _, newClient := range newClients {
			if oldClient.Email == newClient.Email {
				emailExists = true
				break
			}
		}
		if !emailExists {
			err = s.DelClientStat(tx, oldClient.Email)
			if err != nil {
				return err
			}
		}
	}
	for _, newClient := range newClients {
		emailExists = false
		for _, oldClient := range oldClients {
			if newClient.Email == oldClient.Email {
				emailExists = true
				break
			}
		}
		if !emailExists {
			err = s.AddClientStat(tx, oldInbound.Id, &newClient)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *InboundService) AddInboundClient(data *model.Inbound) (bool, error) {
	clients, err := s.GetClients(data)
	if err != nil {
		return false, err
	}

	var settings map[string]interface{}
	err = json.Unmarshal([]byte(data.Settings), &settings)
	if err != nil {
		return false, err
	}

	interfaceClients := settings["clients"].([]interface{})
	existEmail, err := s.checkEmailsExistForClients(clients)
	if err != nil {
		return false, err
	}
	if existEmail != "" {
		return false, common.NewError("Duplicate email:", existEmail)
	}

	oldInbound, err := s.GetInbound(data.Id)
	if err != nil {
		return false, err
	}

	// Secure client ID
	for _, client := range clients {
		switch oldInbound.Protocol {
		case "trojan":
			if client.Password == "" {
				return false, common.NewError("empty client ID")
			}
		case "shadowsocks":
			if client.Email == "" {
				return false, common.NewError("empty client ID")
			}
		case "hysteria":
			if client.Auth == "" {
				return false, common.NewError("empty client ID")
			}
		default:
			if client.ID == "" {
				return false, common.NewError("empty client ID")
			}
		}
	}

	var oldSettings map[string]interface{}
	err = json.Unmarshal([]byte(oldInbound.Settings), &oldSettings)
	if err != nil {
		return false, err
	}

	oldClients := oldSettings["clients"].([]interface{})
	oldClients = append(oldClients, interfaceClients...)

	oldSettings["clients"] = oldClients

	newSettings, err := json.MarshalIndent(oldSettings, "", "  ")
	if err != nil {
		return false, err
	}

	oldInbound.Settings = string(newSettings)
	if err = xray.CheckShadowsocks2022Keys(string(oldInbound.Protocol), oldInbound.Settings); err != nil {
		return false, err
	}

	db := database.GetDB()
	tx := db.Begin()

	for _, client := range clients {
		if len(client.Email) > 0 {
			s.AddClientStat(tx, data.Id, &client)
		}
	}
	if err = tx.Save(oldInbound).Error; err != nil {
		tx.Rollback()
		return false, err
	}
	if err = tx.Commit().Error; err != nil {
		return false, err
	}

	(&SyncStateService{}).Touch(SyncKindInbound, inboundEntryTag(oldInbound), false)

	needRestart := false
	s.xrayApi.Init(p.GetAPIAddr())
	for _, client := range clients {
		if len(client.Email) > 0 {
			if client.Enable {
				err1 := s.xrayApi.AddUser(string(oldInbound.Protocol), oldInbound.Tag, xrayUserPayload(oldSettings, &client))
				if err1 == nil {
					logger.Debug("Client added by api:", client.Email)
				} else {
					logger.Debug("Error in adding client by api:", err1)
					needRestart = true
				}
			}
		} else {
			needRestart = true
		}
	}
	s.xrayApi.Close()

	s.syncIpLimitStore(ipLimitUpdatesFromClients(oldInbound, clients), nil)
	return needRestart, nil
}

func (s *InboundService) DelInboundClient(inboundId int, clientId string) (bool, error) {
	oldInbound, err := s.GetInbound(inboundId)
	if err != nil {
		logger.Error("Load Old Data Error")
		return false, err
	}
	var settings map[string]interface{}
	err = json.Unmarshal([]byte(oldInbound.Settings), &settings)
	if err != nil {
		return false, err
	}

	email := ""
	client_key := "id"
	switch oldInbound.Protocol {
	case "trojan":
		client_key = "password"
	case "shadowsocks":
		client_key = "email"
	case "hysteria":
		client_key = "auth"
	}

	interfaceClients := settings["clients"].([]interface{})
	var newClients []interface{}
	needApiDel := false
	for _, client := range interfaceClients {
		c := client.(map[string]interface{})
		c_id := c[client_key].(string)
		if c_id == clientId {
			email, _ = c["email"].(string)
			needApiDel, _ = c["enable"].(bool)
		} else {
			newClients = append(newClients, client)
		}
	}

	if len(newClients) == 0 {
		return false, common.NewError("no client remained in Inbound")
	}

	settings["clients"] = newClients
	newSettings, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return false, err
	}

	oldInbound.Settings = string(newSettings)

	db := database.GetDB()
	needRestart := false

	if len(email) > 0 {
		notDepleted := true
		err = db.Model(xray.ClientTraffic{}).Select("enable").Where("email = ?", email).First(&notDepleted).Error
		if err != nil {
			logger.Error("Get stats error")
			return false, err
		}
		err = s.DelClientStat(db, email)
		if err != nil {
			logger.Error("Delete stats Data Error")
			return false, err
		}
		if needApiDel && notDepleted {
			s.xrayApi.Init(p.GetAPIAddr())
			onlineIPs := s.collectClientOnlineIPs(email)
			err1 := s.xrayApi.RemoveUser(oldInbound.Tag, email)
			if err1 == nil {
				logger.Debug("Client deleted by api:", email)
				blockIPsForPort(onlineIPs, uint16(oldInbound.Port))
				needRestart = false
			} else {
				if strings.Contains(err1.Error(), fmt.Sprintf("User %s not found.", email)) {
					logger.Debug("User is already deleted. Nothing to do more...")
				} else {
					logger.Debug("Error in deleting client by api:", err1)
					needRestart = true
				}
			}
			s.xrayApi.Close()
		}
	}
	err = db.Save(oldInbound).Error
	if err == nil {
		(&SyncStateService{}).Touch(SyncKindInbound, inboundEntryTag(oldInbound), false)
		if email != "" {
			s.syncIpLimitStore(nil, []string{email})
		}
	}
	return needRestart, err
}

func (s *InboundService) UpdateInboundClient(data *model.Inbound, clientId string) (bool, error) {
	clients, err := s.GetClients(data)
	if err != nil {
		return false, err
	}

	var settings map[string]interface{}
	err = json.Unmarshal([]byte(data.Settings), &settings)
	if err != nil {
		return false, err
	}

	interfaceClients := settings["clients"].([]interface{})

	oldInbound, err := s.GetInbound(data.Id)
	if err != nil {
		return false, err
	}

	oldClients, err := s.GetClients(oldInbound)
	if err != nil {
		return false, err
	}

	oldEmail := ""
	newClientId := ""
	clientIndex := -1
	for index, oldClient := range oldClients {
		oldClientId := ""
		switch oldInbound.Protocol {
		case "trojan":
			oldClientId = oldClient.Password
			newClientId = clients[0].Password
		case "shadowsocks":
			oldClientId = oldClient.Email
			newClientId = clients[0].Email
		case "hysteria":
			oldClientId = oldClient.Auth
			newClientId = clients[0].Auth
		default:
			oldClientId = oldClient.ID
			newClientId = clients[0].ID
		}
		if clientId == oldClientId {
			oldEmail = oldClient.Email
			clientIndex = index
			break
		}
	}

	// Validate new client ID
	if newClientId == "" || clientIndex == -1 {
		return false, common.NewError("empty client ID")
	}

	if len(clients[0].Email) > 0 && clients[0].Email != oldEmail {
		existEmail, err := s.checkEmailsExistForClients(clients)
		if err != nil {
			return false, err
		}
		if existEmail != "" {
			return false, common.NewError("Duplicate email:", existEmail)
		}
	}

	var oldSettings map[string]interface{}
	err = json.Unmarshal([]byte(oldInbound.Settings), &oldSettings)
	if err != nil {
		return false, err
	}
	settingsClients := oldSettings["clients"].([]interface{})
	settingsClients[clientIndex] = interfaceClients[0]
	oldSettings["clients"] = settingsClients

	newSettings, err := json.MarshalIndent(oldSettings, "", "  ")
	if err != nil {
		return false, err
	}

	oldInbound.Settings = string(newSettings)
	if err = xray.CheckShadowsocks2022Keys(string(oldInbound.Protocol), oldInbound.Settings); err != nil {
		return false, err
	}
	db := database.GetDB()
	tx := db.Begin()

	if len(clients[0].Email) > 0 {
		if len(oldEmail) > 0 {
			err = s.UpdateClientStat(tx, oldEmail, &clients[0])
			if err != nil {
				tx.Rollback()
				return false, err
			}
		} else {
			s.AddClientStat(tx, data.Id, &clients[0])
		}
	} else {
		err = s.DelClientStat(tx, oldEmail)
		if err != nil {
			tx.Rollback()
			return false, err
		}
	}
	if err = tx.Save(oldInbound).Error; err != nil {
		tx.Rollback()
		return false, err
	}
	if err = tx.Commit().Error; err != nil {
		return false, err
	}

	(&SyncStateService{}).Touch(SyncKindInbound, inboundEntryTag(oldInbound), false)

	needRestart := false
	if len(oldEmail) > 0 {
		s.xrayApi.Init(p.GetAPIAddr())
		if oldClients[clientIndex].Enable {
			var onlineIPs []string
			if !clients[0].Enable {
				onlineIPs = s.collectClientOnlineIPs(oldEmail)
			}
			err1 := s.xrayApi.RemoveUser(oldInbound.Tag, oldEmail)
			if err1 == nil {
				logger.Debug("Old client deleted by api:", oldEmail)
				blockIPsForPort(onlineIPs, uint16(oldInbound.Port))
			} else {
				if strings.Contains(err1.Error(), fmt.Sprintf("User %s not found.", oldEmail)) {
					logger.Debug("User is already deleted. Nothing to do more...")
				} else {
					logger.Debug("Error in deleting client by api:", err1)
					needRestart = true
				}
			}
		}
		if clients[0].Enable {
			cipher := ""
			if oldInbound.Protocol == "shadowsocks" {
				cipher = oldSettings["method"].(string)
			}
			err1 := s.xrayApi.AddUser(string(oldInbound.Protocol), oldInbound.Tag, map[string]interface{}{
				"email":    clients[0].Email,
				"id":       clients[0].ID,
				"flow":     clients[0].Flow,
				"auth":     clients[0].Auth,
				"password": clients[0].Password,
				"cipher":   cipher,
			})
			if err1 == nil {
				logger.Debug("Client edited by api:", clients[0].Email)
			} else {
				logger.Debug("Error in adding client by api:", err1)
				needRestart = true
			}
		}
		s.xrayApi.Close()
	} else {
		logger.Debug("Client old email not found")
		needRestart = true
	}

	removeEmails := []string{}
	if oldEmail != "" && oldEmail != clients[0].Email {
		removeEmails = append(removeEmails, oldEmail)
	}
	update := ipLimitUpdatesFromClients(oldInbound, []model.Client{clients[0]})
	update[0].ResetIPs = true
	s.syncIpLimitStore(update, removeEmails)
	return needRestart, nil
}

func (s *InboundService) AddTraffic(inboundTraffics []*xray.Traffic, clientTraffics []*xray.ClientTraffic) (error, bool) {
	var err error
	db := database.GetDB()
	tx := db.Begin()

	defer func() {
		if err != nil {
			tx.Rollback()
		} else {
			tx.Commit()
		}
	}()
	err = s.addInboundTraffic(tx, inboundTraffics)
	if err != nil {
		return err, false
	}
	err = s.addClientTraffic(tx, clientTraffics)
	if err != nil {
		return err, false
	}

	needRestart0, count, err := s.autoRenewClients(tx)
	if err != nil {
		logger.Warning("Error in renew clients:", err)
	} else if count > 0 {
		logger.Debugf("%v clients renewed", count)
	}

	needRestart1, count, err := s.disableInvalidClients(tx)
	if err != nil {
		logger.Warning("Error in disabling invalid clients:", err)
	} else if count > 0 {
		logger.Debugf("%v clients disabled", count)
	}

	needRestart2, count, err := s.disableInvalidInbounds(tx)
	if err != nil {
		logger.Warning("Error in disabling invalid inbounds:", err)
	} else if count > 0 {
		logger.Debugf("%v inbounds disabled", count)
	}
	return nil, (needRestart0 || needRestart1 || needRestart2)
}

func (s *InboundService) addInboundTraffic(tx *gorm.DB, traffics []*xray.Traffic) error {
	if len(traffics) == 0 {
		return nil
	}
	deltas := make([]trafficDelta, 0, len(traffics))
	for _, traffic := range traffics {
		if traffic.IsInbound {
			deltas = append(deltas, trafficDelta{key: traffic.Tag, up: traffic.Up, down: traffic.Down})
		}
	}
	return addTrafficByKey(tx, "inbounds", "tag", deltas)
}

type newExpiryTime struct {
	Email         string
	NewExpiryTime int64
}

func (s *InboundService) addClientTraffic(tx *gorm.DB, traffics []*xray.ClientTraffic) (err error) {
	if len(traffics) == 0 {
		return nil
	}

	emails := make([]string, 0, len(traffics))
	for _, traffic := range traffics {
		emails = append(emails, traffic.Email)
	}
	dbClientTraffics := make([]*xray.ClientTraffic, 0, len(traffics))
	for i := 0; i < len(emails); i += safeBatchSize {
		end := i + safeBatchSize
		if end > len(emails) {
			end = len(emails)
		}

		batchClientTraffics := make([]*xray.ClientTraffic, 0, end-i)
		err = tx.Model(xray.ClientTraffic{}).Where("email IN ?", emails[i:end]).Find(&batchClientTraffics).Error
		if err != nil {
			return err
		}
		dbClientTraffics = append(dbClientTraffics, batchClientTraffics...)
	}

	// Avoid empty slice error
	if len(dbClientTraffics) == 0 {
		return nil
	}

	// Keep a per-day bucket alongside the cumulative row so the dashboard
	// can rank clients without replaying months of counters. Use one multi-row
	// upsert per chunk: a statement per client becomes thousands of writes
	// every 10 seconds on large panels.
	day := time.Now().Format("2006-01-02")
	dayTraffics := make([]*xray.ClientTraffic, 0, len(traffics))
	for _, traffic := range traffics {
		if traffic.Email == "" || (traffic.Up <= 0 && traffic.Down <= 0) {
			continue
		}
		dayTraffics = append(dayTraffics, traffic)
	}
	for i := 0; i < len(dayTraffics); i += dailyTrafficBatchSize {
		end := i + dailyTrafficBatchSize
		if end > len(dayTraffics) {
			end = len(dayTraffics)
		}
		var sql strings.Builder
		sql.WriteString("INSERT INTO client_traffic_dailies (email, day, up, down) VALUES ")
		args := make([]interface{}, 0, (end-i)*4)
		for j, traffic := range dayTraffics[i:end] {
			if j > 0 {
				sql.WriteString(", ")
			}
			sql.WriteString("(?, ?, ?, ?)")
			args = append(args, traffic.Email, day, traffic.Up, traffic.Down)
		}
		sql.WriteString(" ON CONFLICT(email, day) DO UPDATE SET up = client_traffic_dailies.up + excluded.up, down = client_traffic_dailies.down + excluded.down")
		err = tx.Exec(sql.String(), args...).Error
		if err != nil {
			logger.Warning("add client daily traffic failed:", err)
			return nil
		}
	}

	inboundExpiryTimeMap := make(map[int][]newExpiryTime, 0)
	expiryUpdates := make([]expiryDelta, 0)
	for _, t := range dbClientTraffics {
		if t.ExpiryTime < 0 {
			newClientExpiryTime := (time.Now().Unix() * 1000) - int64(t.ExpiryTime)
			inboundExpiryTimeMap[t.InboundId] = append(inboundExpiryTimeMap[t.InboundId], newExpiryTime{
				Email:         t.Email,
				NewExpiryTime: newClientExpiryTime,
			})
			expiryUpdates = append(expiryUpdates, expiryDelta{key: t.Email, expiry: newClientExpiryTime})
		}
	}

	if err = s.adjustTraffics(tx, inboundExpiryTimeMap); err != nil {
		return err
	}
	if err = setClientExpiryByKey(tx, expiryUpdates); err != nil {
		logger.Warning("AddClientTraffic update expiry ", err)
		return err
	}

	trafficByEmail := make(map[string]*xray.ClientTraffic, len(traffics))
	for _, traffic := range traffics {
		trafficByEmail[traffic.Email] = traffic
	}
	deltas := make([]trafficDelta, 0, len(dbClientTraffics))
	for _, dbTraffic := range dbClientTraffics {
		if traffic, ok := trafficByEmail[dbTraffic.Email]; ok {
			deltas = append(deltas, trafficDelta{key: dbTraffic.Email, up: traffic.Up, down: traffic.Down})
		}
	}
	if err = addTrafficByKey(tx, "client_traffics", "email", deltas); err != nil {
		logger.Warning("AddClientTraffic update data ", err)
		return err
	}

	return nil
}

func (s *InboundService) adjustTraffics(tx *gorm.DB, inboundExpiryTimeMap map[int][]newExpiryTime) error {
	if len(inboundExpiryTimeMap) == 0 {
		return nil
	}

	inboundIds := make([]int, 0)
	for inId := range inboundExpiryTimeMap {
		inboundIds = append(inboundIds, inId)
	}
	inbounds := make([]*model.Inbound, 0, len(inboundIds))
	for i := 0; i < len(inboundIds); i += safeBatchSize {
		end := i + safeBatchSize
		if end > len(inboundIds) {
			end = len(inboundIds)
		}

		batchInbounds := make([]*model.Inbound, 0, end-i)
		err := tx.Model(model.Inbound{}).Where("id IN ?", inboundIds[i:end]).Find(&batchInbounds).Error
		if err != nil {
			return err
		}
		inbounds = append(inbounds, batchInbounds...)
	}
	for inbound_index := range inbounds {
		settings := map[string]interface{}{}
		json.Unmarshal([]byte(inbounds[inbound_index].Settings), &settings)
		clients, ok := settings["clients"].([]interface{})
		inbEmails := inboundExpiryTimeMap[inbounds[inbound_index].Id]
		if ok {
			var newClients []interface{}
			for client_index := range clients {
				c := clients[client_index].(map[string]interface{})
				for index := range inbEmails {
					if c["email"] == inbEmails[index].Email {
						c["expiryTime"] = inbEmails[index].NewExpiryTime
						break
					}
				}
				newClients = append(newClients, interface{}(c))
			}
			settings["clients"] = newClients
			modifiedSettings, err := json.MarshalIndent(settings, "", "  ")
			if err != nil {
				return err
			}

			inbounds[inbound_index].Settings = string(modifiedSettings)
		}
	}

	for i := 0; i < len(inbounds); i += safeBatchSize {
		end := i + safeBatchSize
		if end > len(inbounds) {
			end = len(inbounds)
		}

		err := tx.Save(inbounds[i:end]).Error
		if err != nil {
			logger.Warning("AddClientTraffic update inbounds ", err)
			break
		}
	}

	return nil
}

func (s *InboundService) autoRenewClients(tx *gorm.DB) (bool, int64, error) {
	// check for time expired
	var traffics []*xray.ClientTraffic
	now := time.Now().Unix() * 1000
	var err, err1 error

	err = tx.Model(xray.ClientTraffic{}).Where("reset > 0 and expiry_time > 0 and expiry_time <= ?", now).Find(&traffics).Error
	if err != nil {
		return false, 0, err
	}
	// return if there is no client to renew
	if len(traffics) == 0 {
		return false, 0, nil
	}

	var inbound_ids []int
	var inbounds []*model.Inbound
	needRestart := false
	var clientsToAdd []struct {
		protocol string
		tag      string
		client   map[string]interface{}
	}

	for _, traffic := range traffics {
		inbound_ids = append(inbound_ids, traffic.InboundId)
	}
	err = tx.Model(model.Inbound{}).Where("id IN ?", inbound_ids).Find(&inbounds).Error
	if err != nil {
		return false, 0, err
	}
	for inbound_index := range inbounds {
		settings := map[string]interface{}{}
		json.Unmarshal([]byte(inbounds[inbound_index].Settings), &settings)
		clients := settings["clients"].([]interface{})
		for client_index := range clients {
			c := clients[client_index].(map[string]interface{})
			for traffic_index, traffic := range traffics {
				if traffic.Email == c["email"].(string) {
					newExpiryTime := traffic.ExpiryTime
					for newExpiryTime < now {
						newExpiryTime += (int64(traffic.Reset) * 86400000)
					}
					c["expiryTime"] = newExpiryTime
					traffics[traffic_index].ExpiryTime = newExpiryTime
					traffics[traffic_index].Down = 0
					traffics[traffic_index].Up = 0
					if !traffic.Enable {
						traffics[traffic_index].Enable = true
						clientsToAdd = append(clientsToAdd,
							struct {
								protocol string
								tag      string
								client   map[string]interface{}
							}{
								protocol: string(inbounds[inbound_index].Protocol),
								tag:      inbounds[inbound_index].Tag,
								client:   xrayUserPayload(settings, clientOf(c)),
							})
					}
					clients[client_index] = interface{}(c)
					break
				}
			}
		}
		settings["clients"] = clients
		newSettings, err := json.MarshalIndent(settings, "", "  ")
		if err != nil {
			return false, 0, err
		}
		inbounds[inbound_index].Settings = string(newSettings)
	}
	if len(inbounds) > 0 {
		err = tx.Save(inbounds).Error
		if err != nil {
			return false, 0, err
		}
		stateService := &SyncStateService{}
		for _, inbound := range inbounds {
			stateService.TouchTx(tx, SyncKindInbound, inboundEntryTag(inbound), false)
		}
	}
	err = tx.Save(traffics).Error
	if err != nil {
		return false, 0, err
	}
	if p != nil {
		err1 = s.xrayApi.Init(p.GetAPIAddr())
		if err1 != nil {
			return true, int64(len(traffics)), nil
		}
		for _, clientToAdd := range clientsToAdd {
			err1 = s.xrayApi.AddUser(clientToAdd.protocol, clientToAdd.tag, clientToAdd.client)
			if err1 != nil {
				needRestart = true
			}
		}
		s.xrayApi.Close()
	}
	return needRestart, int64(len(traffics)), nil
}

func (s *InboundService) disableInvalidInbounds(tx *gorm.DB) (bool, int64, error) {
	now := time.Now().Unix() * 1000
	needRestart := false

	var tags []string
	err := tx.Table("inbounds").
		Select("inbounds.tag").
		Where("((total > 0 and up + down >= total) or (expiry_time > 0 and expiry_time <= ?)) and enable = ?", now, true).
		Scan(&tags).Error
	if err != nil {
		return false, 0, err
	}
	if len(tags) == 0 {
		return false, 0, nil
	}

	if p != nil {
		s.xrayApi.Init(p.GetAPIAddr())
		for _, tag := range tags {
			err1 := s.xrayApi.DelInbound(tag)
			if err1 == nil {
				logger.Debug("Inbound disabled by api:", tag)
			} else {
				logger.Debug("Error in disabling inbound by api:", err1)
				needRestart = true
			}
		}
		s.xrayApi.Close()
	}

	result := tx.Model(model.Inbound{}).
		Where("((total > 0 and up + down >= total) or (expiry_time > 0 and expiry_time <= ?)) and enable = ?", now, true).
		Update("enable", false)
	stateService := &SyncStateService{}
	for _, tag := range tags {
		stateService.TouchTx(tx, SyncKindInbound, tag, false)
	}
	err = result.Error
	count := result.RowsAffected
	return needRestart, count, err
}

func (s *InboundService) collectClientOnlineIPs(email string) []string {
	if ipLimitFw == nil || !ipLimitFw.Supported() {
		return nil
	}
	ipMap, err := s.xrayApi.GetUserOnlineIpList(email)
	if err != nil {
		logger.Debug("get online ip list failed for ", email, ": ", err)
		return nil
	}
	ips := make([]string, 0, len(ipMap))
	for ip := range ipMap {
		ips = append(ips, ip)
	}
	return ips
}

func (s *InboundService) disableInvalidClients(tx *gorm.DB) (bool, int64, error) {
	now := time.Now().Unix() * 1000
	needRestart := false

	if p != nil {
		var results []struct {
			Tag   string
			Port  int
			Email string
		}

		err := tx.Table("inbounds").
			Select("inbounds.tag, inbounds.port, client_traffics.email").
			Joins("JOIN client_traffics ON inbounds.id = client_traffics.inbound_id").
			Where("((client_traffics.total > 0 AND client_traffics.up + client_traffics.down >= client_traffics.total) OR (client_traffics.expiry_time > 0 AND client_traffics.expiry_time <= ?)) AND client_traffics.enable = ?", now, true).
			Scan(&results).Error
		if err != nil {
			return false, 0, err
		}
		if len(results) > 0 {
			s.xrayApi.Init(p.GetAPIAddr())
			for _, result := range results {
				onlineIPs := s.collectClientOnlineIPs(result.Email)
				err1 := s.xrayApi.RemoveUser(result.Tag, result.Email)
				if err1 == nil {
					logger.Debug("Client disabled by api:", result.Email)
					blockIPsForPort(onlineIPs, uint16(result.Port))
				} else {
					if strings.Contains(err1.Error(), fmt.Sprintf("User %s not found.", result.Email)) {
						logger.Debug("User is already disabled. Nothing to do more...")
					} else {
						logger.Debug("Error in disabling client by api:", err1)
						needRestart = true
					}
				}
			}
			s.xrayApi.Close()
		}
	}
	result := tx.Model(xray.ClientTraffic{}).
		Where("((total > 0 and up + down >= total) or (expiry_time > 0 and expiry_time <= ?)) and enable = ?", now, true).
		Update("enable", false)
	err := result.Error
	count := result.RowsAffected
	return needRestart, count, err
}

func (s *InboundService) ClientEmailExists(email string) (bool, error) {
	var count int64
	err := database.GetDB().Model(xray.ClientTraffic{}).Where("email = ?", email).Count(&count).Error
	return count > 0, err
}

func (s *InboundService) AddClientStat(tx *gorm.DB, inboundId int, client *model.Client) error {
	clientTraffic := xray.ClientTraffic{}
	clientTraffic.InboundId = inboundId
	clientTraffic.Email = client.Email
	clientTraffic.Total = client.TotalGB
	clientTraffic.ExpiryTime = client.ExpiryTime
	clientTraffic.Enable = client.Enable
	clientTraffic.Up = 0
	clientTraffic.Down = 0
	clientTraffic.Reset = client.Reset
	result := tx.Create(&clientTraffic)
	err := result.Error
	return err
}

func (s *InboundService) UpdateClientStat(tx *gorm.DB, email string, client *model.Client) error {
	result := tx.Model(xray.ClientTraffic{}).
		Where("email = ?", email).
		Updates(map[string]interface{}{
			"enable":      client.Enable,
			"email":       client.Email,
			"total":       client.TotalGB,
			"expiry_time": client.ExpiryTime,
			"reset":       client.Reset,
		})
	err := result.Error
	return err
}

func (s *InboundService) DelClientStat(tx *gorm.DB, email string) error {
	return tx.Where("email = ?", email).Delete(xray.ClientTraffic{}).Error
}

func (s *InboundService) ResetClientTraffic(id int, clientEmail string) (bool, error) {
	needRestart := false

	traffic, err := s.GetClientTrafficByEmail(clientEmail)
	if err != nil {
		return false, err
	}

	if !traffic.Enable {
		inbound, err := s.GetInbound(id)
		if err != nil {
			return false, err
		}
		clients, err := s.GetClients(inbound)
		if err != nil {
			return false, err
		}
		for _, client := range clients {
			if client.Email == clientEmail && client.Enable {
				s.xrayApi.Init(p.GetAPIAddr())
				cipher := ""
				if string(inbound.Protocol) == "shadowsocks" {
					var oldSettings map[string]interface{}
					err = json.Unmarshal([]byte(inbound.Settings), &oldSettings)
					if err != nil {
						return false, err
					}
					cipher = oldSettings["method"].(string)
				}
				err1 := s.xrayApi.AddUser(string(inbound.Protocol), inbound.Tag, map[string]interface{}{
					"email":    client.Email,
					"id":       client.ID,
					"flow":     client.Flow,
					"password": client.Password,
					"cipher":   cipher,
				})
				if err1 == nil {
					logger.Debug("Client enabled due to reset traffic:", clientEmail)
				} else {
					logger.Debug("Error in enabling client by api:", err1)
					needRestart = true
				}
				s.xrayApi.Close()
				break
			}
		}
	}

	traffic.Up = 0
	traffic.Down = 0
	traffic.Enable = true

	db := database.GetDB()
	err = db.Save(traffic).Error
	if err != nil {
		return false, err
	}

	return needRestart, nil
}

func (s *InboundService) ResetAllClientTraffics(id int) error {
	db := database.GetDB()

	whereText := "inbound_id "
	if id == -1 {
		whereText += " > ?"
	} else {
		whereText += " = ?"
	}

	result := db.Model(xray.ClientTraffic{}).
		Where(whereText, id).
		Updates(map[string]interface{}{"enable": true, "up": 0, "down": 0})

	err := result.Error
	return err
}

func (s *InboundService) ResetAllTraffics() error {
	db := database.GetDB()

	result := db.Model(model.Inbound{}).
		Where("user_id > ?", 0).
		Updates(map[string]interface{}{"up": 0, "down": 0})

	err := result.Error
	return err
}

func (s *InboundService) DelDepletedClients(id int) (err error) {
	db := database.GetDB()
	tx := db.Begin()
	defer func() {
		if err == nil {
			tx.Commit()
		} else {
			tx.Rollback()
		}
	}()

	whereText := "reset = 0 and inbound_id "
	if id < 0 {
		whereText += "> ?"
	} else {
		whereText += "= ?"
	}

	depletedClients := []xray.ClientTraffic{}
	err = db.Model(xray.ClientTraffic{}).Where(whereText+" and enable = ?", id, false).Select("inbound_id, GROUP_CONCAT(email) as email").Group("inbound_id").Find(&depletedClients).Error
	if err != nil {
		return err
	}

	for _, depletedClient := range depletedClients {
		emails := strings.Split(depletedClient.Email, ",")
		oldInbound, err := s.GetInbound(depletedClient.InboundId)
		if err != nil {
			return err
		}
		var oldSettings map[string]interface{}
		err = json.Unmarshal([]byte(oldInbound.Settings), &oldSettings)
		if err != nil {
			return err
		}

		oldClients := oldSettings["clients"].([]interface{})
		var newClients []interface{}
		for _, client := range oldClients {
			deplete := false
			c := client.(map[string]interface{})
			for _, email := range emails {
				if email == c["email"].(string) {
					deplete = true
					break
				}
			}
			if !deplete {
				newClients = append(newClients, client)
			}
		}
		if len(newClients) > 0 {
			oldSettings["clients"] = newClients

			newSettings, err := json.MarshalIndent(oldSettings, "", "  ")
			if err != nil {
				return err
			}

			oldInbound.Settings = string(newSettings)
			err = tx.Save(oldInbound).Error
			if err != nil {
				return err
			}
			(&SyncStateService{}).TouchTx(tx, SyncKindInbound, inboundEntryTag(oldInbound), false)
		} else {
			// Delete inbound if no client remains
			s.DelInbound(depletedClient.InboundId)
		}
	}

	err = tx.Where(whereText+" and enable = ?", id, false).Delete(xray.ClientTraffic{}).Error
	if err != nil {
		return err
	}

	return nil
}

func (s *InboundService) GetClientTrafficTgBot(tgid string, tguname string) ([]*xray.ClientTraffic, error) {
	db := database.GetDB()
	var traffics []*xray.ClientTraffic
	err := db.Model(xray.ClientTraffic{}).Where(`email IN(
		SELECT JSON_EXTRACT(client.value, '$.email') as email
		FROM inbounds,
	  	JSON_EACH(JSON_EXTRACT(inbounds.settings, '$.clients')) AS client
		WHERE
	  	JSON_EXTRACT(client.value, '$.tgId') in (?,?)
		)`, tgid, tguname).Find(&traffics).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			logger.Warning(err)
			return nil, err
		}
	}
	return traffics, err
}

func (s *InboundService) GetClientTrafficByEmail(email string) (traffic *xray.ClientTraffic, err error) {
	db := database.GetDB()
	var traffics []*xray.ClientTraffic

	err = db.Model(xray.ClientTraffic{}).Where("email = ?", email).Find(&traffics).Error
	if err != nil {
		logger.Warning(err)
		return nil, err
	}
	if len(traffics) > 0 {
		return traffics[0], nil
	}

	return nil, nil
}

func (s *InboundService) GetClientTrafficByID(id string) ([]xray.ClientTraffic, error) {
	db := database.GetDB()
	var traffics []xray.ClientTraffic

	err := db.Model(xray.ClientTraffic{}).Where(`email IN(
		SELECT JSON_EXTRACT(client.value, '$.email') as email
		FROM inbounds,
	  	JSON_EACH(JSON_EXTRACT(inbounds.settings, '$.clients')) AS client
		WHERE
	  	JSON_EXTRACT(client.value, '$.id') in (?)
		)`, id).Find(&traffics).Error

	if err != nil {
		logger.Debug(err)
		return nil, err
	}
	return traffics, err
}

func (s *InboundService) SearchClientTraffic(query string) (traffic *xray.ClientTraffic, err error) {
	db := database.GetDB()
	inbound := &model.Inbound{}
	traffic = &xray.ClientTraffic{}

	err = db.Model(model.Inbound{}).Where("settings like ?", "%\""+query+"\"%").First(inbound).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			logger.Warning(err)
			return nil, err
		}
	}
	traffic.InboundId = inbound.Id

	// get settings clients
	settings := map[string][]model.Client{}
	json.Unmarshal([]byte(inbound.Settings), &settings)
	clients := settings["clients"]
	for _, client := range clients {
		if client.ID == query && client.Email != "" {
			traffic.Email = client.Email
			break
		}
		if client.Password == query && client.Email != "" {
			traffic.Email = client.Email
			break
		}
	}
	if traffic.Email == "" {
		return nil, err
	}
	err = db.Model(xray.ClientTraffic{}).Where("email = ?", traffic.Email).First(traffic).Error
	if err != nil {
		logger.Warning(err)
		return nil, err
	}
	return traffic, err
}

func (s *InboundService) SearchInbounds(query string) ([]*model.Inbound, error) {
	db := database.GetDB()
	var inbounds []*model.Inbound
	err := db.Model(model.Inbound{}).Preload("ClientStats").Where("remark like ?", "%"+query+"%").Find(&inbounds).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return nil, err
	}
	return inbounds, nil
}

func (s *InboundService) GetInboundTags() (string, error) {
	db := database.GetDB()
	var inboundTags []string
	err := db.Model(model.Inbound{}).Select("tag").Find(&inboundTags).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return "", err
	}
	tags, _ := json.Marshal(inboundTags)
	return string(tags), nil
}

func (s *InboundService) GetClientReverseTags() (string, error) {
	db := database.GetDB()
	var rawTags []string
	err := db.Raw(`
		SELECT DISTINCT JSON_EXTRACT(client.value, '$.reverse.tag')
		FROM inbounds,
			JSON_EACH(JSON_EXTRACT(inbounds.settings, '$.clients')) AS client
		WHERE inbounds.protocol = 'vless'
		  AND JSON_EXTRACT(client.value, '$.reverse.tag') IS NOT NULL
		  AND JSON_EXTRACT(client.value, '$.reverse.tag') != ''
	`).Scan(&rawTags).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return "[]", err
	}
	result, _ := json.Marshal(rawTags)
	return string(result), nil
}

// xrayUserPayload builds the user map AddUser sends to the running core, as
// the config builds it: the core knows only the vision flow, and the reverse
// proxy carries its sniffing.
func xrayUserPayload(settings map[string]interface{}, client *model.Client) map[string]interface{} {
	cipher, _ := settings["method"].(string)
	flow := client.Flow
	if flow == "xtls-rprx-vision-udp443" {
		flow = "xtls-rprx-vision"
	}
	payload := map[string]interface{}{
		"email":    client.Email,
		"id":       client.ID,
		"auth":     client.Auth,
		"flow":     flow,
		"password": client.Password,
		"cipher":   cipher,
	}
	if client.Reverse != nil && client.Reverse.Tag != "" {
		reverse := map[string]interface{}{"tag": client.Reverse.Tag}
		if len(client.Reverse.Sniffing) > 0 {
			reverse["sniffing"] = client.Reverse.Sniffing
		}
		payload["reverse"] = reverse
	}
	return payload
}

// clientOf reads a client as stored in an inbound's settings.
func clientOf(raw map[string]interface{}) *model.Client {
	client := &model.Client{}
	if data, err := json.Marshal(raw); err == nil {
		json.Unmarshal(data, client)
	}
	return client
}

// checkInboundForCore builds the inbound with Xray-core's own config code, as
// GetXrayConfig sends it, so that one the core refuses is not saved: it would
// keep all of Xray from starting.
func checkInboundForCore(inbound *model.Inbound) error {
	probe := *inbound
	config, err := coreInbound(&probe)
	if err != nil {
		return err
	}
	return xray.CheckInboundForCore(config)
}
