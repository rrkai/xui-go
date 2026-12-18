package service

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	reverseProxyPhaseDisabled   = "disabled"
	reverseProxyPhaseInstalling = "installing"
	reverseProxyPhaseActive     = "active"
	reverseProxyPhaseDisabling  = "disabling"
	reverseProxyPhaseFailed     = "failed"
)

// reverseProxyMu serializes state mutations and Caddy config applies. Reads
// are lock-free because panel.json is replaced atomically.
var reverseProxyMu sync.Mutex

type ReverseProxySite struct {
	Id              string `json:"id"`
	Domain          string `json:"domain"`
	Kind            string `json:"kind"`
	Upstream        string `json:"upstream"`
	Root            string `json:"root"`
	Path            string `json:"path,omitempty"`
	StripPath       bool   `json:"stripPath,omitempty"`
	Compress        bool   `json:"compress,omitempty"`
	RequestHeaders  string `json:"requestHeaders,omitempty"`
	ResponseHeaders string `json:"responseHeaders,omitempty"`
	PreserveHost    bool   `json:"preserveHost"`
	SkipVerify      bool   `json:"skipVerify"`
	UpstreamHost    string `json:"upstreamHost,omitempty"`
	Enabled         bool   `json:"enabled"`
	CreatedAt       int64  `json:"createdAt"`
	LastError       string `json:"lastError,omitempty"`
}

type ReverseProxyJob struct {
	Running    bool   `json:"running"`
	Action     string `json:"action"`
	Step       string `json:"step"`
	Message    string `json:"message"`
	Progress   int    `json:"progress"`
	Error      string `json:"error,omitempty"`
	StartedAt  int64  `json:"startedAt"`
	FinishedAt int64  `json:"finishedAt,omitempty"`
}

type ReverseProxyState struct {
	Enabled      bool               `json:"enabled"`
	Phase        string             `json:"phase"`
	CaddyVersion string             `json:"caddyVersion,omitempty"`
	Sites        []ReverseProxySite `json:"sites"`
	Job          *ReverseProxyJob   `json:"job,omitempty"`
	LastError    string             `json:"lastError,omitempty"`
	UpdatedAt    int64              `json:"updatedAt"`
}

var reverseProxySiteDomainRegex = regexp.MustCompile(`^(?i)[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
var reverseProxyHeaderNameRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
var reverseProxyUpstreamHostRegex = regexp.MustCompile(`^[A-Za-z0-9.:\[\]-]+$`)

func newReverseProxyState() *ReverseProxyState {
	return &ReverseProxyState{
		Phase: reverseProxyPhaseDisabled,
		Sites: make([]ReverseProxySite, 0),
	}
}

func readReverseProxyState() (*ReverseProxyState, error) {
	st := newReverseProxyState()
	cfg, err := readPanelConfig(panelConfigPath())
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return st, err
	}
	raw, ok := cfg["reverseProxy"]
	if !ok || len(raw) == 0 {
		return st, nil
	}
	if err := json.Unmarshal(raw, st); err != nil {
		return newReverseProxyState(), fmt.Errorf("invalid reverseProxy in panel.json: %w", err)
	}
	st.normalize()
	return st, nil
}

func writeReverseProxyState(st *ReverseProxyState) error {
	if st == nil {
		return fmt.Errorf("reverse proxy state is nil")
	}
	st.normalize()
	st.UpdatedAt = time.Now().Unix()
	return writePanelConfigValue(panelConfigPath(), "reverseProxy", st)
}

// GetReverseProxyState returns a lock-free snapshot for the panel start path
// and the status API. Mutations must go through updateReverseProxyState.
func GetReverseProxyState() (*ReverseProxyState, error) {
	return readReverseProxyState()
}

func IsReverseProxyEnabled() bool {
	st, err := readReverseProxyState()
	return err == nil && st.Enabled
}

func updateReverseProxyState(fn func(st *ReverseProxyState) error) (*ReverseProxyState, error) {
	reverseProxyMu.Lock()
	defer reverseProxyMu.Unlock()
	st, err := readReverseProxyState()
	if err != nil {
		return nil, err
	}
	if err := fn(st); err != nil {
		return st, err
	}
	if err := writeReverseProxyState(st); err != nil {
		return st, err
	}
	return st, nil
}

func (st *ReverseProxyState) normalize() {
	if st.Phase == "" {
		if st.Enabled {
			st.Phase = reverseProxyPhaseActive
		} else {
			st.Phase = reverseProxyPhaseDisabled
		}
	}
	if st.Sites == nil {
		st.Sites = make([]ReverseProxySite, 0)
	}
	for i := range st.Sites {
		st.Sites[i].normalize()
	}
}

func siteURL(domain, sitePath string) string {
	domain = strings.TrimSpace(domain)
	if sitePath = strings.TrimSpace(sitePath); sitePath != "" {
		return "https://" + domain + sitePath + "/"
	}
	return "https://" + domain + "/"
}

func randomSiteID() string {
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(buf)
}

func (site *ReverseProxySite) normalize() {
	site.Domain = strings.ToLower(strings.TrimSpace(site.Domain))
	site.Kind = strings.TrimSpace(site.Kind)
	if site.Kind == "" {
		site.Kind = "proxy"
	}
	site.Upstream = strings.TrimSpace(site.Upstream)
	site.UpstreamHost = strings.ToLower(strings.TrimSpace(site.UpstreamHost))
	site.Root = strings.TrimSpace(site.Root)
	site.Path = strings.TrimSpace(site.Path)
	site.RequestHeaders = normalizeHeaderText(site.RequestHeaders)
	site.ResponseHeaders = normalizeHeaderText(site.ResponseHeaders)
}

func normalizeHeaderText(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	return strings.TrimSpace(raw)
}

func validateReverseProxySite(site *ReverseProxySite) error {
	site.normalize()
	if site.Domain == "" {
		return fmt.Errorf("请填写域名")
	}
	if len(site.Domain) > 253 {
		return fmt.Errorf("域名过长")
	}
	if strings.ContainsAny(site.Domain, "\r\n\t /\\") {
		return fmt.Errorf("域名格式不正确")
	}
	if net.ParseIP(site.Domain) != nil {
		return fmt.Errorf("站点请填写域名，不要直接填 IP")
	}
	if !reverseProxySiteDomainRegex.MatchString(site.Domain) {
		return fmt.Errorf("域名格式不正确：%s", site.Domain)
	}
	sitePath, err := normalizeReverseProxyPath(site.Path)
	if err != nil {
		return err
	}
	site.Path = sitePath
	if site.Path == "" {
		site.StripPath = false
	}
	if site.Kind == "static" {
		site.RequestHeaders = ""
	} else {
		headers, err := parseReverseProxyHeaders(site.RequestHeaders)
		if err != nil {
			return fmt.Errorf("请求头：%v", err)
		}
		if err := validateRequestHeaderNames(headers); err != nil {
			return err
		}
	}
	if _, err := parseReverseProxyHeaders(site.ResponseHeaders); err != nil {
		return fmt.Errorf("响应头：%v", err)
	}
	switch site.Kind {
	case "proxy":
		if site.Upstream == "" {
			return fmt.Errorf("请填写上游地址")
		}
		if len(site.Upstream) > 2048 {
			return fmt.Errorf("上游地址过长")
		}
		if strings.ContainsAny(site.Upstream, " \t\r\n") {
			return fmt.Errorf("上游地址不能包含空格或换行")
		}
		u, err := url.Parse(site.Upstream)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf("上游地址必须是 http:// 或 https:// 开头")
		}
		// Go's URL parser accepts quotes and other characters in the host,
		// which would break out of the Caddyfile token.
		if !reverseProxyUpstreamHostRegex.MatchString(u.Host) {
			return fmt.Errorf("上游地址主机部分包含不支持的字符")
		}
		if u.Path != "" && u.Path != "/" {
			return fmt.Errorf("上游地址不要带路径，请把路径填到“路径前缀”")
		}
		if u.RawQuery != "" || u.Fragment != "" || u.User != nil {
			return fmt.Errorf("上游地址不能包含查询参数、锚点或账号密码")
		}
		if site.UpstreamHost != "" {
			if len(site.UpstreamHost) > 253 {
				return fmt.Errorf("源站域名过长")
			}
			if net.ParseIP(site.UpstreamHost) != nil {
				return fmt.Errorf("源站域名请填写域名，不要直接填 IP")
			}
			if !reverseProxySiteDomainRegex.MatchString(site.UpstreamHost) {
				return fmt.Errorf("源站域名格式不正确：%s", site.UpstreamHost)
			}
		}
		if site.SkipVerify && u.Scheme != "https" {
			return fmt.Errorf("忽略上游证书校验仅适用于 https:// 上游")
		}
		site.Root = ""
	case "static":
		if site.Root == "" {
			return fmt.Errorf("请填写静态目录")
		}
		if len(site.Root) > 1024 {
			return fmt.Errorf("静态目录过长")
		}
		if strings.ContainsAny(site.Root, "\"\r\n") {
			return fmt.Errorf("静态目录不能包含引号或换行")
		}
		if !filepath.IsAbs(site.Root) {
			return fmt.Errorf("静态目录必须是绝对路径")
		}
		site.Root = filepath.Clean(site.Root)
		site.Upstream = ""
		site.UpstreamHost = ""
	default:
		return fmt.Errorf("未知站点类型：%s", site.Kind)
	}
	return nil
}

func findReverseProxySite(st *ReverseProxyState, id string) (int, *ReverseProxySite) {
	for i := range st.Sites {
		if st.Sites[i].Id == id {
			return i, &st.Sites[i]
		}
	}
	return -1, nil
}

func reverseProxySiteDomainUsed(st *ReverseProxyState, domain string, exceptId string) bool {
	domain = strings.ToLower(strings.TrimSpace(domain))
	for _, site := range st.Sites {
		if site.Id != exceptId && strings.EqualFold(site.Domain, domain) {
			return true
		}
	}
	return false
}

type reverseProxyHeader struct {
	Name  string
	Value string
}

func normalizeReverseProxyPath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "/" {
		return "", nil
	}
	if !strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("路径前缀必须以 / 开头")
	}
	if len(raw) > 256 {
		return "", fmt.Errorf("路径前缀过长")
	}
	if strings.ContainsAny(raw, " \t\r\n\"'`\\*?#{}") {
		return "", fmt.Errorf("路径前缀不能包含空格、引号、反斜杠或通配符")
	}
	cleaned := strings.TrimRight(raw, "/")
	if cleaned == "" {
		return "", nil
	}
	if path.Clean(cleaned) != cleaned {
		return "", fmt.Errorf("路径前缀格式不正确：%s", raw)
	}
	return cleaned, nil
}

func parseReverseProxyHeaders(raw string) ([]reverseProxyHeader, error) {
	raw = normalizeHeaderText(raw)
	if raw == "" {
		return nil, nil
	}
	if len(raw) > 8192 {
		return nil, fmt.Errorf("内容不能超过 8KB")
	}
	lines := strings.Split(raw, "\n")
	headers := make([]reverseProxyHeader, 0, len(lines))
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.Index(line, ":")
		if idx <= 0 {
			return nil, fmt.Errorf("第 %d 行格式应为 Name: Value", i+1)
		}
		name := strings.TrimSpace(line[:idx])
		value := strings.TrimSpace(line[idx+1:])
		if len(name) > 64 || !reverseProxyHeaderNameRegex.MatchString(name) {
			return nil, fmt.Errorf("第 %d 行头名称不合法：%s", i+1, name)
		}
		if len(value) > 1024 {
			return nil, fmt.Errorf("第 %d 行内容过长", i+1)
		}
		switch strings.ToLower(name) {
		case "connection", "upgrade", "content-length", "transfer-encoding":
			return nil, fmt.Errorf("第 %d 行不能设置 %s，该头由 Caddy 管理", i+1, name)
		}
		headers = append(headers, reverseProxyHeader{Name: name, Value: value})
	}
	if len(headers) > 50 {
		return nil, fmt.Errorf("头数量不能超过 50 个")
	}
	return headers, nil
}

func validateRequestHeaderNames(headers []reverseProxyHeader) error {
	for _, header := range headers {
		if strings.EqualFold(header.Name, "Host") {
			return fmt.Errorf("请求头不要写 Host，请使用“保留访问域名 Host”开关")
		}
	}
	return nil
}
