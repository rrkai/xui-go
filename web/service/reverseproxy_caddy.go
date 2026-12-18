package service

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/alireza0/x-ui/logger"
)

const (
	caddyReleaseVersion = "2.11.9"
	caddyDownloadURL    = "https://github.com/caddyserver/caddy/releases/download/v2.11.9/caddy_2.11.9_linux_amd64.tar.gz"
	caddyDownloadSHA256 = "5b8cb7faf8726a2028ad96a66e54e6e81e8f361bc6175e5d22bbd997cc5177fb"

	caddyUnitName  = "x-ui-caddy"
	caddyUnitPath  = "/etc/systemd/system/x-ui-caddy.service"
	caddyAdminSock = "/run/x-ui-caddy/admin.sock"
	caddyUserName  = "caddy"
	caddyUserHome  = "/var/lib/x-ui-caddy"
)

type CaddyStatus struct {
	Installed   bool   `json:"installed"`
	Version     string `json:"version"`
	Active      bool   `json:"active"`
	Port80Free  bool   `json:"port80Free"`
	Port443Free bool   `json:"port443Free"`
}

type CertView struct {
	Valid    bool   `json:"valid"`
	Subject  string `json:"subject"`
	Issuer   string `json:"issuer"`
	NotAfter string `json:"notAfter"`
	DaysLeft int    `json:"daysLeft"`
	Error    string `json:"error,omitempty"`
}

func caddyBinaryPath() string  { return filepath.Join(caddyUserHome, "caddy") }
func caddyfilePath() string    { return filepath.Join(caddyUserHome, "Caddyfile") }
func caddyDataPath() string    { return filepath.Join(caddyUserHome, "data") }
func caddyCertDirPath() string { return filepath.Join(caddyUserHome, "certs") }

func runCommand(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}

func commandError(action string, out string, err error) error {
	text := strings.TrimSpace(out)
	if text == "" {
		return fmt.Errorf("%s失败：%v", action, err)
	}
	return fmt.Errorf("%s失败：%v：%s", action, err, text)
}

func caddyVersion() string {
	out, err := runCommand(10*time.Second, caddyBinaryPath(), "version")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) == 0 {
			continue
		}
		token := fields[0]
		if len(token) > 1 && token[0] == 'v' && token[1] >= '0' && token[1] <= '9' {
			return token
		}
	}
	return ""
}

func caddyActive() bool {
	out, err := runCommand(10*time.Second, "systemctl", "is-active", caddyUnitName)
	return err == nil && strings.TrimSpace(out) == "active"
}

func portFree(port int) bool {
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

func checkReverseProxyPorts() error {
	if !portFree(80) {
		return fmt.Errorf("80 端口已被占用，请先释放（Nginx/宝塔/其他服务）再启用")
	}
	if !portFree(443) {
		return fmt.Errorf("443 端口已被占用，请先释放（Nginx/宝塔/其他服务）再启用")
	}
	return nil
}

func GetCaddyStatus() CaddyStatus {
	s := CaddyStatus{Installed: fileExists(caddyBinaryPath())}
	if s.Installed {
		s.Version = caddyVersion()
	}
	s.Active = caddyActive()
	if !s.Active {
		s.Port80Free = portFree(80)
		s.Port443Free = portFree(443)
	}
	return s
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func ensureCaddyUser() (int, int, error) {
	if u, err := user.Lookup(caddyUserName); err == nil {
		uid, _ := strconv.Atoi(u.Uid)
		gid, _ := strconv.Atoi(u.Gid)
		_ = os.MkdirAll(caddyUserHome, 0750)
		_ = os.Chown(caddyUserHome, uid, gid)
		return uid, gid, nil
	}
	out, err := runCommand(30*time.Second, "useradd", "--system", "--user-group",
		"--home-dir", caddyUserHome, "--shell", "/usr/sbin/nologin", caddyUserName)
	if err != nil {
		return 0, 0, commandError("创建 caddy 用户", out, err)
	}
	u, err := user.Lookup(caddyUserName)
	if err != nil {
		return 0, 0, err
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	_ = os.MkdirAll(caddyUserHome, 0750)
	_ = os.Chown(caddyUserHome, uid, gid)
	return uid, gid, nil
}

func caddyUserIDs() (int, int, error) {
	u, err := user.Lookup(caddyUserName)
	if err != nil {
		return 0, 0, err
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	return uid, gid, nil
}

func ensureCaddyInstalled() error {
	uid, gid, err := ensureCaddyUser()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(caddyUserHome, 0750); err != nil {
		return err
	}
	_ = os.Chown(caddyUserHome, uid, gid)
	if err := os.MkdirAll(caddyDataPath(), 0750); err != nil {
		return err
	}
	_ = os.Chown(caddyDataPath(), uid, gid)
	if !fileExists(caddyBinaryPath()) {
		if err := downloadCaddy(); err != nil {
			return err
		}
	}
	_ = os.Chmod(caddyBinaryPath(), 0755)
	if err := installCaddyUnit(); err != nil {
		return err
	}
	out, err := runCommand(30*time.Second, "systemctl", "daemon-reload")
	if err != nil {
		return commandError("systemctl daemon-reload", out, err)
	}
	out, err = runCommand(30*time.Second, "systemctl", "enable", caddyUnitName)
	if err != nil {
		return commandError("启用 Caddy 服务", out, err)
	}
	return nil
}

func downloadCaddy() error {
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Get(caddyDownloadURL)
	if err != nil {
		return fmt.Errorf("下载 Caddy 失败：%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载 Caddy 失败：HTTP %d", resp.StatusCode)
	}
	tmp, err := os.CreateTemp("", "x-ui-caddy-*.tar.gz")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, hasher), resp.Body); err != nil {
		tmp.Close()
		return fmt.Errorf("下载 Caddy 失败：%v", err)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	sum := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(sum, caddyDownloadSHA256) {
		return fmt.Errorf("Caddy 安装包校验失败：SHA256 %s", sum)
	}
	f, err := os.Open(tmpName)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("解压 Caddy 失败：%v", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	outPath := caddyBinaryPath() + ".new"
	found := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("解压 Caddy 失败：%v", err)
		}
		if hdr.Typeflag != tar.TypeReg || filepath.Base(hdr.Name) != "caddy" {
			continue
		}
		out, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, tr); err != nil {
			out.Close()
			return fmt.Errorf("写入 Caddy 失败：%v", err)
		}
		if err := out.Close(); err != nil {
			return err
		}
		found = true
		break
	}
	if !found {
		return fmt.Errorf("Caddy 安装包中未找到 caddy 可执行文件")
	}
	_ = os.Chmod(outPath, 0755)
	if err := os.Rename(outPath, caddyBinaryPath()); err != nil {
		return err
	}
	ver := caddyVersion()
	if ver == "" {
		return fmt.Errorf("Caddy 下载后无法执行，请检查服务器架构")
	}
	logger.Info("Caddy installed:", ver)
	return nil
}

func installCaddyUnit() error {
	unit := fmt.Sprintf(`[Unit]
Description=x-ui Caddy reverse proxy
After=network-online.target
Wants=network-online.target

[Service]
User=%s
Group=%s
Environment=HOME=%s
ExecStart=%s run --config %s --adapter caddyfile
ExecReload=%s reload --config %s --adapter caddyfile --address unix//%s
Restart=on-failure
RestartSec=5
LimitNOFILE=1048576
AmbientCapabilities=CAP_NET_BIND_SERVICE
RuntimeDirectory=%s
RuntimeDirectoryMode=0750

[Install]
WantedBy=multi-user.target
`, caddyUserName, caddyUserName, caddyUserHome,
		caddyBinaryPath(), caddyfilePath(),
		caddyBinaryPath(), caddyfilePath(), caddyAdminSock,
		caddyUnitName)
	if err := os.WriteFile(caddyUnitPath, []byte(unit), 0644); err != nil {
		return err
	}
	out, err := runCommand(30*time.Second, "systemctl", "daemon-reload")
	if err != nil {
		return commandError("systemctl daemon-reload", out, err)
	}
	return nil
}

func writeCaddyfile(content string) error {
	if err := os.MkdirAll(caddyUserHome, 0750); err != nil {
		return err
	}
	path := caddyfilePath()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0640); err != nil {
		return err
	}
	if _, gid, err := caddyUserIDs(); err == nil {
		_ = os.Chown(tmp, 0, gid)
	}
	return os.Rename(tmp, path)
}

func caddyValidate(path string) error {
	out, err := runCommand(30*time.Second, caddyBinaryPath(), "validate", "--config", path, "--adapter", "caddyfile")
	if err != nil {
		return commandError("Caddyfile 校验", out, err)
	}
	return nil
}

func caddyReload() error {
	out, err := runCommand(30*time.Second, caddyBinaryPath(), "reload",
		"--config", caddyfilePath(), "--adapter", "caddyfile",
		"--address", "unix//"+caddyAdminSock)
	if err != nil {
		return commandError("重载 Caddy 配置", out, err)
	}
	return nil
}

func buildCaddyfile(st *ReverseProxyState) (string, error) {
	if st == nil {
		return "", fmt.Errorf("状态为空")
	}

	var b strings.Builder
	b.WriteString("{\n\tadmin unix/" + caddyAdminSock + "\n\tstorage file_system " + caddyDataPath() + "\n}\n\n")

	for _, site := range st.Sites {
		if !site.Enabled {
			continue
		}
		if err := writeReverseProxySiteBlock(&b, site); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

func writeReverseProxySiteBlock(b *strings.Builder, site ReverseProxySite) error {
	requestHeaders, err := parseReverseProxyHeaders(site.RequestHeaders)
	if err != nil {
		return fmt.Errorf("站点 %s 请求头：%v", site.Domain, err)
	}
	if site.Kind == "static" {
		requestHeaders = nil
	} else if err := validateRequestHeaderNames(requestHeaders); err != nil {
		return fmt.Errorf("站点 %s：%v", site.Domain, err)
	}
	responseHeaders, err := parseReverseProxyHeaders(site.ResponseHeaders)
	if err != nil {
		return fmt.Errorf("站点 %s 响应头：%v", site.Domain, err)
	}

	b.WriteString(site.Domain + " {\n")
	b.WriteString("\tlog\n")
	if site.Compress {
		b.WriteString("\tencode zstd gzip\n")
	}
	for _, header := range responseHeaders {
		b.WriteString("\theader " + header.Name + " " + strconv.Quote(header.Value) + "\n")
	}
	if site.Path != "" {
		matcher := strconv.Quote(site.Path + "/*")
		if site.StripPath {
			b.WriteString("\thandle_path " + matcher + " {\n")
		} else {
			b.WriteString("\thandle " + matcher + " {\n")
		}
		writeReverseProxyHandler(b, site, requestHeaders, "\t\t")
		b.WriteString("\t}\n")
		b.WriteString("\trespond 404\n")
	} else {
		writeReverseProxyHandler(b, site, requestHeaders, "\t")
	}
	b.WriteString("}\n\n")
	return nil
}

func writeReverseProxyHandler(b *strings.Builder, site ReverseProxySite, requestHeaders []reverseProxyHeader, indent string) {
	if site.Kind == "static" {
		b.WriteString(indent + "root * " + strconv.Quote(site.Root) + "\n")
		b.WriteString(indent + "file_server\n")
		return
	}
	b.WriteString(indent + "reverse_proxy " + site.Upstream + " {\n")
	if site.UpstreamHost != "" {
		b.WriteString(indent + "\theader_up Host " + site.UpstreamHost + "\n")
	} else if site.PreserveHost {
		b.WriteString(indent + "\theader_up Host {host}\n")
	} else {
		b.WriteString(indent + "\theader_up Host {upstream_hostport}\n")
	}
	for _, header := range requestHeaders {
		b.WriteString(indent + "\theader_up " + header.Name + " " + strconv.Quote(header.Value) + "\n")
	}
	useTLSName := site.UpstreamHost != "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(site.Upstream)), "https://")
	if site.SkipVerify || useTLSName {
		b.WriteString(indent + "\ttransport http {\n")
		if useTLSName {
			b.WriteString(indent + "\t\ttls_server_name " + site.UpstreamHost + "\n")
		}
		if site.SkipVerify {
			b.WriteString(indent + "\t\ttls_insecure_skip_verify\n")
		}
		b.WriteString(indent + "\t}\n")
	}
	b.WriteString(indent + "}\n")
}

func validateCaddyfileContent(content string) error {
	checkPath := caddyfilePath() + ".check"
	if err := os.WriteFile(checkPath, []byte(content), 0600); err != nil {
		return err
	}
	defer os.Remove(checkPath)
	return caddyValidate(checkPath)
}

func applyCaddyfile(st *ReverseProxyState) error {
	content, err := buildCaddyfile(st)
	if err != nil {
		return err
	}
	if err := validateCaddyfileContent(content); err != nil {
		return err
	}
	old, oldErr := os.ReadFile(caddyfilePath())
	if err := writeCaddyfile(content); err != nil {
		return err
	}
	if err := caddyReload(); err != nil {
		if oldErr == nil {
			_ = writeCaddyfile(string(old))
			_ = caddyReload()
		}
		return err
	}
	return nil
}

func installInitialCaddyConfig(st *ReverseProxyState) error {
	content, err := buildCaddyfile(st)
	if err != nil {
		return err
	}
	if err := writeCaddyfile(content); err != nil {
		return err
	}
	out, err := runCommand(60*time.Second, "systemctl", "restart", caddyUnitName)
	if err != nil {
		return commandError("启动 Caddy 服务", out, err)
	}
	return nil
}

func restartCaddy() error {
	out, err := runCommand(60*time.Second, "systemctl", "restart", caddyUnitName)
	if err != nil {
		return commandError("重启 Caddy 服务", out, err)
	}
	return nil
}

func stopCaddy() error {
	out, err := runCommand(30*time.Second, "systemctl", "stop", caddyUnitName)
	if err != nil {
		return commandError("停止 Caddy 服务", out, err)
	}
	return nil
}

func disableCaddyService() error {
	out, err := runCommand(30*time.Second, "systemctl", "disable", caddyUnitName)
	if err != nil {
		return commandError("禁用 Caddy 服务", out, err)
	}
	return nil
}

func uninstallCaddy() error {
	_ = stopCaddy()
	_, _ = runCommand(30*time.Second, "systemctl", "disable", caddyUnitName)
	_ = os.Remove(caddyUnitPath)
	_, _ = runCommand(30*time.Second, "systemctl", "daemon-reload")
	return os.RemoveAll(caddyUserHome)
}

func CaddyCertStatus(host string) *CertView {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil
	}
	// Read the certificate Caddy actually stored. A TLS dial to an IP address
	// sends no SNI, so the served certificate may belong to another site.
	if view := caddyStorageCertStatus(host); view != nil {
		return view
	}
	if net.ParseIP(host) != nil {
		return &CertView{Error: "证书尚未签发"}
	}
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	conn, err := tls.DialWithDialer(dialer, "tcp", net.JoinHostPort(host, "443"), &tls.Config{
		ServerName:         host,
		InsecureSkipVerify: true,
	})
	if err != nil {
		return &CertView{Error: err.Error()}
	}
	defer conn.Close()
	certs := conn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return &CertView{Error: "no certificate"}
	}
	return certViewFromX509(certs[0])
}

func caddyStorageCertStatus(host string) *CertView {
	root := filepath.Join(caddyDataPath(), "certificates")
	dirs, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	for _, ca := range dirs {
		if !ca.IsDir() {
			continue
		}
		path := filepath.Join(root, ca.Name(), host, host+".crt")
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		block, _ := pem.Decode(data)
		if block == nil {
			continue
		}
		leaf, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			continue
		}
		return certViewFromX509(leaf)
	}
	return nil
}

func certViewFromX509(leaf *x509.Certificate) *CertView {
	now := time.Now()
	return &CertView{
		Valid:    now.After(leaf.NotBefore) && now.Before(leaf.NotAfter),
		Subject:  leaf.Subject.CommonName,
		Issuer:   leaf.Issuer.CommonName,
		NotAfter: leaf.NotAfter.Format("2006-01-02 15:04:05"),
		DaysLeft: int(time.Until(leaf.NotAfter).Hours() / 24),
	}
}

func CaddyLogs() (string, error) {
	out, err := runCommand(20*time.Second, "journalctl", "-u", caddyUnitName, "-n", "250", "--no-pager", "--output=short-iso")
	return out, err
}
