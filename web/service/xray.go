package service

import (
	"encoding/json"
	"errors"
	"net"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alireza0/x-ui/database/model"
	"github.com/alireza0/x-ui/logger"
	"github.com/alireza0/x-ui/util/json_util"
	"github.com/alireza0/x-ui/xray"

	"go.uber.org/atomic"
)

var (
	p                 *xray.Process
	lock              sync.Mutex
	isNeedXrayRestart atomic.Bool
	result            string

	onlineAPIMu   sync.Mutex
	onlineAPIAddr string
	onlineAPI     *xray.XrayAPI

	statsAPIAddr string
	statsAPI     *xray.XrayAPI

	// xrayAPIPaused blocks stats/online polling from reconnecting while the
	// kernel is being stopped or replaced. Persistent gRPC connections keep
	// old Xray from exiting promptly and leave 127.0.0.1 API sockets bound,
	// which makes the Rust kernel fail with "address already in use".
	xrayAPIPaused atomic.Bool
)

type XrayService struct {
	inboundService     InboundService
	outboundService    OutboundService
	routingRuleService RoutingRuleService
	settingService     SettingService
	xraySettingService XraySettingService
}

func (s *XrayService) IsXrayRunning() bool {
	return p != nil && p.IsRunning()
}

func (s *XrayService) GetXrayErr() error {
	if p == nil {
		return nil
	}

	err := p.GetErr()
	if err == nil {
		return nil
	}

	if runtime.GOOS == "windows" && err.Error() == "exit status 1" {
		// exit status 1 on Windows means that Xray process was killed
		// as we kill process to stop in on Windows, this is not an error
		return nil
	}

	return err
}

func (s *XrayService) GetXrayResult() string {
	if result != "" {
		return result
	}
	if s.IsXrayRunning() {
		return ""
	}
	if p == nil {
		return ""
	}

	result = p.GetResult()

	if runtime.GOOS == "windows" && result == "exit status 1" {
		// exit status 1 on Windows means that Xray process was killed
		// as we kill process to stop in on Windows, this is not an error
		return ""
	}

	return result
}

func (s *XrayService) GetXrayVersion() string {
	if p == nil {
		return "Unknown"
	}
	return p.GetVersion()
}

func RemoveIndex(s []interface{}, index int) []interface{} {
	return append(s[:index], s[index+1:]...)
}

// prepareInboundClients filters clients that are disabled or out of traffic
// and strips x-ui-only fields so the Xray core accepts them. Hot reloads must
// go through it as well, otherwise a sync would revive blocked clients that a
// full restart filters out.
func prepareInboundClients(inbound *model.Inbound) error {
	settings := map[string]interface{}{}
	if err := json.Unmarshal([]byte(inbound.Settings), &settings); err != nil {
		return nil
	}
	clients, ok := settings["clients"].([]interface{})
	if !ok {
		return nil
	}
	// check users active or not
	clientStats := inbound.ClientStats
	for _, clientTraffic := range clientStats {
		indexDecrease := 0
		for index, client := range clients {
			c, ok := client.(map[string]interface{})
			if !ok {
				continue
			}
			if c["email"] == clientTraffic.Email {
				if !clientTraffic.Enable {
					clients = RemoveIndex(clients, index-indexDecrease)
					indexDecrease++
				}
			}
		}
	}

	// clear client config for additional parameters
	var final_clients []interface{}
	for _, client := range clients {
		c, ok := client.(map[string]interface{})
		if !ok {
			continue
		}

		if c["enable"] != nil {
			if enable, ok := c["enable"].(bool); ok && !enable {
				continue
			}
		}
		for key := range c {
			if key != "email" && key != "id" && key != "password" && key != "flow" && key != "method" && key != "auth" && key != "reverse" {
				delete(c, key)
			}
			if flow, ok := c["flow"].(string); ok && flow == "xtls-rprx-vision-udp443" {
				c["flow"] = "xtls-rprx-vision"
			}
		}
		final_clients = append(final_clients, interface{}(c))
	}

	settings["clients"] = final_clients
	modifiedSettings, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}

	inbound.Settings = string(modifiedSettings)
	return nil
}

// coreInbound builds the inbound as GetXrayConfig hands it to the core, with
// disabled and exhausted clients filtered out and panel-only stream fields
// stripped. Saving an inbound runs the same build before the core would.
func coreInbound(inbound *model.Inbound) (*xray.InboundConfig, error) {
	if err := prepareInboundClients(inbound); err != nil {
		return nil, err
	}

	if len(inbound.StreamSettings) > 0 {
		// Unmarshal stream JSON
		var stream map[string]interface{}
		json.Unmarshal([]byte(inbound.StreamSettings), &stream)

		// Remove the "settings" field under "tlsSettings" and "realitySettings"
		tlsSettings, ok1 := stream["tlsSettings"].(map[string]interface{})
		realitySettings, ok2 := stream["realitySettings"].(map[string]interface{})
		if ok1 || ok2 {
			if ok1 {
				delete(tlsSettings, "settings")
			} else if ok2 {
				delete(realitySettings, "settings")
			}
		}

		delete(stream, "externalProxy")

		newStream, err := json.MarshalIndent(stream, "", "  ")
		if err != nil {
			return nil, err
		}
		inbound.StreamSettings = string(newStream)
	}

	return inbound.GenXrayInboundConfig(), nil
}

// ssServesServerKeyAlone reports whether a Shadowsocks inbound without users
// would accept anyone holding its server key: the multi-user Shadowsocks 2022
// methods fall back to a single-user server on that key. The legacy methods
// just serve nobody, and 2022-blake3-chacha20-poly1305, which has no
// multi-user mode, is meant to run on the key.
func ssServesServerKeyAlone(inbound *model.Inbound) bool {
	if inbound.Protocol != model.Shadowsocks {
		return false
	}
	var settings map[string]interface{}
	if json.Unmarshal([]byte(inbound.Settings), &settings) != nil {
		return false
	}
	method, _ := settings["method"].(string)
	method = strings.ToLower(method)
	if !strings.HasPrefix(method, "2022-") || method == "2022-blake3-chacha20-poly1305" {
		return false
	}
	clients, _ := settings["clients"].([]interface{})
	return len(clients) == 0
}

func (s *XrayService) GetXrayConfig() (*xray.Config, error) {
	templateConfig, err := s.settingService.GetXrayConfigTemplate()
	if err != nil {
		return nil, err
	}

	xrayConfig := &xray.Config{}
	err = json.Unmarshal([]byte(templateConfig), xrayConfig)
	if err != nil {
		return nil, err
	}

	err = s.xraySettingService.ensureLocalLogFile(xrayConfig, false)
	if err != nil {
		return nil, err
	}

	s.inboundService.AddTraffic(nil, nil)

	inbounds, err := s.inboundService.GetAllInbounds()
	if err != nil {
		return nil, err
	}
	for _, inbound := range inbounds {
		if !inbound.Enable {
			continue
		}
		inboundConfig, err := coreInbound(inbound)
		if err != nil {
			return nil, err
		}
		// Shadowsocks 2022 with no users serves the server key alone, which
		// every user's link contains, so it is left out until one is enabled
		// again (adding that user through the API fails and restarts Xray).
		if ssServesServerKeyAlone(inbound) {
			logger.Info("inbound ", inbound.Tag, " left out: no enabled Shadowsocks 2022 user")
			continue
		}
		xrayConfig.InboundConfigs = append(xrayConfig.InboundConfigs, *inboundConfig)
	}
	stripDuplicateAPIInbound(xrayConfig)

	xrayConfig.OutboundConfigs = []xray.OutboundConfig{}

	outbounds, err := s.outboundService.GetAllOutbounds()
	if err != nil {
		return nil, err
	}
	for _, outbound := range outbounds {
		outboundConfig := outbound.GenXrayOutboundConfig()
		xrayConfig.OutboundConfigs = append(xrayConfig.OutboundConfigs, *outboundConfig)
	}
	mergedRouting, err := s.mergeRoutingRules(xrayConfig.RouterConfig)
	if err != nil {
		return nil, err
	}
	xrayConfig.RouterConfig = mergedRouting

	return xrayConfig, nil
}

// stripDuplicateAPIInbound removes the legacy api inbound that listens on the
// same address as api.listen. Go/upstream kernels tolerate this duplicate via
// reuseport, but the Rust kernel fails to start with "address already in use".
func stripDuplicateAPIInbound(xrayConfig *xray.Config) {
	if xrayConfig == nil {
		return
	}
	listen := strings.TrimSpace(xrayConfig.API.Listen)
	tag := strings.TrimSpace(xrayConfig.API.Tag)
	if listen == "" || tag == "" {
		return
	}
	_, portStr, err := net.SplitHostPort(listen)
	if err != nil {
		return
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return
	}
	inbounds := xrayConfig.InboundConfigs
	kept := inbounds[:0]
	removed := 0
	for _, inbound := range inbounds {
		if inbound.Port == port && strings.TrimSpace(inbound.Tag) == tag {
			removed++
			continue
		}
		kept = append(kept, inbound)
	}
	if removed == 0 {
		return
	}
	xrayConfig.InboundConfigs = kept
	logger.Info("skip duplicate api inbound on ", listen)
}

func (s *XrayService) mergeRoutingRules(routerConfig json_util.RawMessage) (json_util.RawMessage, error) {
	routing := map[string]interface{}{}
	if len(routerConfig) > 0 {
		json.Unmarshal(routerConfig, &routing)
	}
	ruleList, err := s.routingRuleService.BuildDbRulesArray()
	if err != nil {
		return nil, err
	}
	routing["rules"] = ruleList
	b, err := json.Marshal(routing)
	if err != nil {
		return nil, err
	}
	return json_util.RawMessage(b), nil
}

// sharedStatsAPI keeps one gRPC connection for stats polling. Callers must
// hold xrayStatsMu.
func sharedStatsAPI(addr string) (*xray.XrayAPI, error) {
	if xrayAPIPaused.Load() {
		return nil, errors.New("xray is restarting")
	}
	if statsAPI == nil || statsAPIAddr != addr {
		if statsAPI != nil {
			statsAPI.Close()
			statsAPI = nil
			statsAPIAddr = ""
		}
		api := &xray.XrayAPI{}
		if err := api.Init(addr); err != nil {
			return nil, err
		}
		statsAPI = api
		statsAPIAddr = addr
	}
	return statsAPI, nil
}

func (s *XrayService) GetXrayTraffic() ([]*xray.Traffic, []*xray.ClientTraffic, error) {
	if !s.IsXrayRunning() {
		return nil, nil, errors.New("xray is not running")
	}
	xrayStatsMu.Lock()
	defer xrayStatsMu.Unlock()

	api, err := sharedStatsAPI(p.GetAPIAddr())
	if err != nil {
		return nil, nil, err
	}
	traffics, clientTraffics, err := api.GetTraffic(true)
	if err != nil {
		return nil, nil, err
	}
	resetInboundSpeedBaselineLocked(time.Now())
	return traffics, clientTraffics, nil
}

func (s *XrayService) RefreshOnlineUsersCache() error {
	if !s.IsXrayRunning() {
		ClearOnlineUsersCache()
		return nil
	}
	onlineAPIMu.Lock()
	defer onlineAPIMu.Unlock()
	if xrayAPIPaused.Load() {
		ClearOnlineUsersCache()
		return nil
	}
	addr := p.GetAPIAddr()
	if onlineAPI == nil || onlineAPIAddr != addr {
		if onlineAPI != nil {
			onlineAPI.Close()
			onlineAPI = nil
			onlineAPIAddr = ""
		}
		api := &xray.XrayAPI{}
		if err := api.Init(addr); err != nil {
			return err
		}
		onlineAPI = api
		onlineAPIAddr = addr
	}
	users, err := onlineAPI.GetUsersOnlineInfo()
	if err != nil {
		return err
	}
	SetOnlineUsersCache(filterActiveOnlineUsers(users, time.Now()))
	return nil
}

func (s *XrayService) GetOnlineUsers() []xray.OnlineUserInfo {
	return GetOnlineUsersCache()
}

func (s *XrayService) RestartXray(isForce bool) error {
	lock.Lock()
	defer lock.Unlock()
	return s.restartXrayLocked(isForce)
}

func closeXrayAPIClients() {
	onlineAPIMu.Lock()
	if onlineAPI != nil {
		onlineAPI.Close()
		onlineAPI = nil
		onlineAPIAddr = ""
	}
	onlineAPIMu.Unlock()

	xrayStatsMu.Lock()
	if statsAPI != nil {
		statsAPI.Close()
		statsAPI = nil
		statsAPIAddr = ""
	}
	inboundSpeedBaseline = map[string]inboundCounter{}
	inboundSpeedBaselineAt = time.Time{}
	xrayStatsMu.Unlock()
}

func terminateStrayXray() int {
	killed, err := xray.TerminateStrayProcesses()
	if err != nil {
		logger.Warning("failed to terminate stray xray processes:", err)
	}
	if killed > 0 {
		logger.Info("terminated stray xray processes:", killed)
	}
	return killed
}

func isAddressInUseStartError(err error) bool {
	if err == nil {
		return false
	}
	if strings.Contains(strings.ToLower(err.Error()), "address already in use") {
		return true
	}
	if p != nil {
		return strings.Contains(strings.ToLower(p.GetResult()), "address already in use")
	}
	return false
}

func (s *XrayService) restartXrayLocked(isForce bool) error {
	logger.Debug("restart xray, force:", isForce)

	xrayConfig, err := s.GetXrayConfig()
	if err != nil {
		return err
	}

	if p != nil && p.IsRunning() && !isForce && p.GetConfig().Equals(xrayConfig) {
		logger.Debug("It does not need to restart xray")
		return nil
	}

	xrayAPIPaused.Store(true)
	defer xrayAPIPaused.Store(false)
	closeXrayAPIClients()

	if p != nil && p.IsRunning() {
		if err := p.Stop(); err != nil {
			logger.Warning("failed to stop xray before restart:", err)
		}
	}
	closeXrayAPIClients()
	terminateStrayXray()

	p = xray.NewProcess(xrayConfig)
	result = ""
	err = p.Start()
	if isAddressInUseStartError(err) {
		// The Rust kernel cannot bind while a socket from the old kernel's API
		// port is still lingering; give the kernel a moment to release it.
		for _, delay := range []time.Duration{100 * time.Millisecond, 300 * time.Millisecond, time.Second} {
			closeXrayAPIClients()
			time.Sleep(delay)
			p = xray.NewProcess(xrayConfig)
			result = ""
			err = p.Start()
			if err == nil || !isAddressInUseStartError(err) {
				break
			}
		}
	}
	if err != nil {
		return err
	}
	return nil
}

func (s *XrayService) stopXrayLocked() error {
	logger.Debug("stop xray")
	ClearOnlineUsersCache()
	xrayAPIPaused.Store(true)
	defer xrayAPIPaused.Store(false)
	closeXrayAPIClients()

	stopped := false
	if p != nil && p.IsRunning() {
		if err := p.Stop(); err != nil {
			logger.Warning("failed to stop xray:", err)
		} else {
			stopped = true
		}
	}
	closeXrayAPIClients()
	if terminateStrayXray() > 0 {
		stopped = true
	}
	if stopped {
		return nil
	}
	return errors.New("xray is not running")
}

func (s *XrayService) StopXray() error {
	lock.Lock()
	defer lock.Unlock()
	return s.stopXrayLocked()
}

func (s *XrayService) SetToNeedRestart() {
	isNeedXrayRestart.Store(true)
}

func (s *XrayService) IsNeedRestartAndSetFalse() bool {
	return isNeedXrayRestart.CompareAndSwap(true, false)
}
