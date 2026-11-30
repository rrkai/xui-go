package service

import (
	"fmt"
	"time"

	"github.com/alireza0/x-ui/logger"
)

type ReverseProxySiteView struct {
	ReverseProxySite
	URL  string    `json:"url"`
	Cert *CertView `json:"cert,omitempty"`
}

type ReverseProxyStatus struct {
	State *ReverseProxyState     `json:"state"`
	Caddy CaddyStatus            `json:"caddy"`
	Sites []ReverseProxySiteView `json:"sites"`
}

func GetReverseProxyStatus() (*ReverseProxyStatus, error) {
	st, err := readReverseProxyState()
	if err != nil {
		return nil, err
	}
	status := &ReverseProxyStatus{
		State: st,
		Caddy: GetCaddyStatus(),
		Sites: make([]ReverseProxySiteView, 0, len(st.Sites)),
	}
	for _, site := range st.Sites {
		view := ReverseProxySiteView{ReverseProxySite: site, URL: siteURL(site.Domain, site.Path)}
		if st.Enabled && st.Phase == reverseProxyPhaseActive {
			view.Cert = CaddyCertStatus(site.Domain)
		}
		status.Sites = append(status.Sites, view)
	}
	return status, nil
}

func StartReverseProxyEnable() (*ReverseProxyState, error) {
	reverseProxyMu.Lock()
	defer reverseProxyMu.Unlock()

	st, err := readReverseProxyState()
	if err != nil {
		return nil, err
	}
	if st.Enabled {
		return st, fmt.Errorf("网站反代组件已经启用")
	}
	if st.Job != nil && st.Job.Running {
		return st, fmt.Errorf("已有反代任务在执行")
	}

	setting := SettingService{}
	port, err := setting.GetPort()
	if err != nil {
		return st, err
	}
	if port == 80 || port == 443 {
		return st, fmt.Errorf("面板当前使用 %d 端口，与站点反代冲突，请先把面板改到其他端口", port)
	}
	if !caddyActive() {
		if err := checkReverseProxyPorts(); err != nil {
			return st, err
		}
	}

	// The panel entry is intentionally left alone: this component only owns the
	// 80/443 listeners used by the configured sites.
	st.Enabled = true
	st.Phase = reverseProxyPhaseInstalling
	st.LastError = ""
	st.Job = &ReverseProxyJob{
		Running:   true,
		Action:    "enable",
		Step:      "install",
		Message:   "安装 Caddy 组件",
		Progress:  5,
		StartedAt: time.Now().Unix(),
	}
	if err := writeReverseProxyState(st); err != nil {
		return nil, err
	}
	go runEnableJob()
	return st, nil
}

func setReverseProxyJob(st *ReverseProxyState, step, message string, progress int) {
	if st.Job == nil {
		st.Job = &ReverseProxyJob{Action: "enable", StartedAt: time.Now().Unix()}
	}
	st.Job.Running = true
	st.Job.Step = step
	st.Job.Message = message
	st.Job.Progress = progress
	_, _ = updateReverseProxyState(func(s *ReverseProxyState) error {
		*s = *st
		return nil
	})
}

func runEnableJob() {
	st, err := readReverseProxyState()
	if err != nil {
		logger.Error("read reverse proxy state failed: ", err)
		return
	}
	fail := func(step string, cause error) {
		logger.Warning("reverse proxy enable failed at ", step, ": ", cause)
		_ = stopCaddy()
		_ = disableCaddyService()
		st.Enabled = false
		st.Phase = reverseProxyPhaseFailed
		st.LastError = cause.Error()
		if st.Job != nil {
			st.Job.Running = false
			st.Job.Step = step
			st.Job.Message = "启用失败"
			st.Job.Error = cause.Error()
			st.Job.Progress = 100
			st.Job.FinishedAt = time.Now().Unix()
		}
		_, _ = updateReverseProxyState(func(s *ReverseProxyState) error {
			*s = *st
			return nil
		})
	}

	setReverseProxyJob(st, "install", "安装 Caddy 组件", 20)
	if err := ensureCaddyInstalled(); err != nil {
		fail("install", err)
		return
	}
	st.CaddyVersion = caddyVersion()

	setReverseProxyJob(st, "start", "启动 Caddy", 60)
	if err := installInitialCaddyConfig(st); err != nil {
		fail("start", err)
		return
	}

	setReverseProxyJob(st, "verify", "验证 Caddy 服务", 90)
	if !caddyActive() {
		fail("verify", fmt.Errorf("Caddy 服务未运行"))
		return
	}

	st.Enabled = true
	st.Phase = reverseProxyPhaseActive
	st.CaddyVersion = caddyVersion()
	st.LastError = ""
	if st.Job != nil {
		st.Job.Running = false
		st.Job.Step = "done"
		st.Job.Message = "站点反代组件已启用"
		st.Job.Progress = 100
		st.Job.Error = ""
		st.Job.FinishedAt = time.Now().Unix()
	}
	_, _ = updateReverseProxyState(func(s *ReverseProxyState) error {
		*s = *st
		return nil
	})
}

func StartReverseProxyDisable() (*ReverseProxyState, error) {
	reverseProxyMu.Lock()
	defer reverseProxyMu.Unlock()

	st, err := readReverseProxyState()
	if err != nil {
		return nil, err
	}
	if !st.Enabled {
		return st, fmt.Errorf("网站反代组件未启用")
	}
	if st.Job != nil && st.Job.Running {
		return st, fmt.Errorf("已有反代任务在执行")
	}
	st.Phase = reverseProxyPhaseDisabling
	st.Job = &ReverseProxyJob{
		Running:   true,
		Action:    "disable",
		Step:      "stop",
		Message:   "正在停止 Caddy",
		Progress:  10,
		StartedAt: time.Now().Unix(),
	}
	if err := writeReverseProxyState(st); err != nil {
		return nil, err
	}
	go runDisableJob()
	return st, nil
}

func runDisableJob() {
	st, err := readReverseProxyState()
	if err != nil {
		logger.Error("read reverse proxy state failed: ", err)
		return
	}
	_ = stopCaddy()
	_ = disableCaddyService()
	st.Enabled = false
	st.Phase = reverseProxyPhaseDisabled
	st.LastError = ""
	if st.Job != nil {
		st.Job.Running = false
		st.Job.Step = "done"
		st.Job.Message = "站点反代组件已停用"
		st.Job.Progress = 100
		st.Job.Error = ""
		st.Job.FinishedAt = time.Now().Unix()
	}
	_, _ = updateReverseProxyState(func(s *ReverseProxyState) error {
		*s = *st
		return nil
	})
}

func ListReverseProxySites() ([]ReverseProxySite, error) {
	st, err := readReverseProxyState()
	if err != nil {
		return nil, err
	}
	return st.Sites, nil
}

func AddReverseProxySite(site ReverseProxySite) (*ReverseProxyState, error) {
	reverseProxyMu.Lock()
	defer reverseProxyMu.Unlock()
	st, err := readReverseProxyState()
	if err != nil {
		return nil, err
	}
	if !st.Enabled || st.Phase != reverseProxyPhaseActive {
		return st, fmt.Errorf("网站反代组件未启用")
	}
	if st.Job != nil && st.Job.Running {
		return st, fmt.Errorf("反代任务执行中，请稍候")
	}
	if err := validateReverseProxySite(&site); err != nil {
		return st, err
	}
	if reverseProxySiteDomainUsed(st, site.Domain, "") {
		return st, fmt.Errorf("域名已存在：%s", site.Domain)
	}
	site.Id = randomSiteID()
	site.CreatedAt = time.Now().Unix()
	st.Sites = append(st.Sites, site)
	if err := applyCaddyfile(st); err != nil {
		return st, err
	}
	if err := writeReverseProxyState(st); err != nil {
		return st, err
	}
	return st, nil
}

func UpdateReverseProxySite(site ReverseProxySite) (*ReverseProxyState, error) {
	reverseProxyMu.Lock()
	defer reverseProxyMu.Unlock()
	st, err := readReverseProxyState()
	if err != nil {
		return nil, err
	}
	if !st.Enabled || st.Phase != reverseProxyPhaseActive {
		return st, fmt.Errorf("网站反代组件未启用")
	}
	if st.Job != nil && st.Job.Running {
		return st, fmt.Errorf("反代任务执行中，请稍候")
	}
	if err := validateReverseProxySite(&site); err != nil {
		return st, err
	}
	idx, existing := findReverseProxySite(st, site.Id)
	if existing == nil {
		return st, fmt.Errorf("站点不存在")
	}
	if reverseProxySiteDomainUsed(st, site.Domain, site.Id) {
		return st, fmt.Errorf("域名已存在：%s", site.Domain)
	}
	site.CreatedAt = existing.CreatedAt
	st.Sites[idx] = site
	if err := applyCaddyfile(st); err != nil {
		return st, err
	}
	if err := writeReverseProxyState(st); err != nil {
		return st, err
	}
	return st, nil
}

func DeleteReverseProxySite(id string) (*ReverseProxyState, error) {
	reverseProxyMu.Lock()
	defer reverseProxyMu.Unlock()
	st, err := readReverseProxyState()
	if err != nil {
		return nil, err
	}
	if !st.Enabled || st.Phase != reverseProxyPhaseActive {
		return st, fmt.Errorf("网站反代组件未启用")
	}
	if st.Job != nil && st.Job.Running {
		return st, fmt.Errorf("反代任务执行中，请稍候")
	}
	idx, existing := findReverseProxySite(st, id)
	if existing == nil {
		return st, fmt.Errorf("站点不存在")
	}
	st.Sites = append(st.Sites[:idx], st.Sites[idx+1:]...)
	if err := applyCaddyfile(st); err != nil {
		return st, err
	}
	if err := writeReverseProxyState(st); err != nil {
		return st, err
	}
	return st, nil
}

func ToggleReverseProxySite(id string, enabled bool) (*ReverseProxyState, error) {
	reverseProxyMu.Lock()
	defer reverseProxyMu.Unlock()
	st, err := readReverseProxyState()
	if err != nil {
		return nil, err
	}
	if !st.Enabled || st.Phase != reverseProxyPhaseActive {
		return st, fmt.Errorf("网站反代组件未启用")
	}
	if st.Job != nil && st.Job.Running {
		return st, fmt.Errorf("反代任务执行中，请稍候")
	}
	_, existing := findReverseProxySite(st, id)
	if existing == nil {
		return st, fmt.Errorf("站点不存在")
	}
	existing.Enabled = enabled
	if err := applyCaddyfile(st); err != nil {
		return st, err
	}
	if err := writeReverseProxyState(st); err != nil {
		return st, err
	}
	return st, nil
}

func RestartReverseProxyCaddy() error {
	return runCaddyControl(func() error { return restartCaddy() })
}

func ReloadReverseProxyCaddy() error {
	return runCaddyControl(func() error { return caddyReload() })
}

// runCaddyControl serializes manual Caddy operations with site edits and
// refuses to start a stopped Caddy while the panel reports it as disabled.
func runCaddyControl(action func() error) error {
	reverseProxyMu.Lock()
	defer reverseProxyMu.Unlock()
	st, err := readReverseProxyState()
	if err != nil {
		return err
	}
	if !st.Enabled || st.Phase != reverseProxyPhaseActive {
		return fmt.Errorf("网站反代组件未启用")
	}
	if st.Job != nil && st.Job.Running {
		return fmt.Errorf("反代任务执行中，请稍候")
	}
	return action()
}

// ClearStaleReverseProxyJob releases a job that a previous panel process left
// marked as running; the flag is persisted and would block every action.
func ClearStaleReverseProxyJob() {
	reverseProxyMu.Lock()
	defer reverseProxyMu.Unlock()
	st, err := readReverseProxyState()
	if err != nil || st.Job == nil || !st.Job.Running {
		return
	}
	st.Job.Running = false
	st.Job.Step = "interrupted"
	st.Job.Message = "面板重启，任务已中断"
	st.Job.Error = "面板在任务执行中退出，请检查 Caddy 状态后再操作"
	st.Job.Progress = 100
	st.Job.FinishedAt = time.Now().Unix()
	if st.Phase == reverseProxyPhaseInstalling || st.Phase == reverseProxyPhaseDisabling {
		st.Phase = reverseProxyPhaseFailed
		st.LastError = st.Job.Error
	}
	if err := writeReverseProxyState(st); err != nil {
		logger.Warning("clear stale reverse proxy job failed: ", err)
		return
	}
	logger.Warning("cleared stale reverse proxy job: ", st.Job.Action, " ", st.Job.Step)
}

func UninstallReverseProxy() error {
	reverseProxyMu.Lock()
	defer reverseProxyMu.Unlock()
	st, err := readReverseProxyState()
	if err != nil {
		return err
	}
	if st.Enabled {
		return fmt.Errorf("请先停用网站反代组件")
	}
	if st.Job != nil && st.Job.Running {
		return fmt.Errorf("已有反代任务在执行")
	}
	return uninstallCaddy()
}
