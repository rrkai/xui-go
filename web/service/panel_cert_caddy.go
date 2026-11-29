package service

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/alireza0/x-ui/logger"
	"github.com/alireza0/x-ui/web/network"
)

var errPanelCertCaddyUnavailable = fmt.Errorf("caddy panel certificate renewal unavailable")

// renewPanelCertViaCaddy renews the panel certificate through the already
// running sites component. Caddy owns 80/443 and can answer the ACME
// challenge without stopping any site. A temporary panel host block that only
// returns 204 is added for the renewal and removed again before returning;
// the panel itself is never proxied.
func renewPanelCertViaCaddy(target, provider string) error {
	if strings.ToLower(strings.TrimSpace(provider)) != CertProviderLetsEncrypt {
		return errPanelCertCaddyUnavailable
	}

	setting := SettingService{}
	certFile, err := setting.GetCertFile()
	if err != nil {
		return errPanelCertCaddyUnavailable
	}
	keyFile, err := setting.GetKeyFile()
	if err != nil {
		return errPanelCertCaddyUnavailable
	}
	if filepath.Clean(certFile) != filepath.Clean(managedCertPath()) ||
		filepath.Clean(keyFile) != filepath.Clean(managedKeyPath()) {
		return errPanelCertCaddyUnavailable
	}

	st, err := readReverseProxyState()
	if err != nil || !st.Enabled || st.Phase != reverseProxyPhaseActive || !caddyActive() {
		return errPanelCertCaddyUnavailable
	}

	target = strings.TrimSpace(target)
	if target == "" {
		return errPanelCertCaddyUnavailable
	}

	reverseProxyMu.Lock()
	defer reverseProxyMu.Unlock()

	// Re-check under the config lock: site edits and enable/disable share it.
	st, err = readReverseProxyState()
	if err != nil || !st.Enabled || st.Phase != reverseProxyPhaseActive || !caddyActive() {
		return errPanelCertCaddyUnavailable
	}

	isIP := net.ParseIP(target) != nil
	siteManaged := false
	for _, site := range st.Sites {
		if site.Enabled && strings.EqualFold(site.Domain, target) {
			siteManaged = true
			break
		}
	}

	// A site certificate that Caddy already renewed can be used directly.
	if crt, key, ok := caddyStoredCertFiles(target); ok {
		if leaf := readCertLeaf(crt); leaf != nil && certUsableFor(leaf, target, time.Now().Add(certRenewWindow)) {
			if err := installPanelCertFromCaddy(crt, key, target); err != nil {
				return err
			}
			logger.Infof("Panel certificate refreshed from Caddy storage for %s", target)
			return nil
		}
	}
	if siteManaged {
		return fmt.Errorf("Caddy 站点证书尚未更新，稍后重试")
	}

	old, err := os.ReadFile(caddyfilePath())
	if err != nil {
		return fmt.Errorf("读取 Caddyfile 失败：%v", err)
	}
	oldContent := string(old)
	if strings.TrimSpace(oldContent) == "" {
		generated, buildErr := buildCaddyfile(st)
		if buildErr != nil {
			return buildErr
		}
		oldContent = generated
	}

	temp := strings.TrimRight(oldContent, "\n") + "\n\n" + panelCertCaddyBlock(target, isIP)
	if err := validateCaddyfileContent(temp); err != nil {
		return err
	}

	// Drop the stale certificate so Caddy is forced to issue a fresh one.
	if crt, key, ok := caddyStoredCertFiles(target); ok {
		_ = os.Remove(crt)
		_ = os.Remove(key)
	}

	if err := writeCaddyfile(temp); err != nil {
		return err
	}
	defer func() {
		if err := writeCaddyfile(oldContent); err != nil {
			logger.Error("restore Caddyfile after panel certificate renewal failed: ", err)
			return
		}
		if err := caddyReload(); err != nil {
			logger.Error("reload restored Caddyfile failed: ", err)
			_ = restartCaddy()
		}
	}()
	if err := caddyReload(); err != nil {
		return fmt.Errorf("加载 Caddy 临时配置失败：%v", err)
	}

	deadline := time.Now().Add(120 * time.Second)
	for {
		if crt, key, ok := caddyStoredCertFiles(target); ok {
			if leaf := readCertLeaf(crt); leaf != nil && certUsableFor(leaf, target, time.Now().Add(certRenewWindow)) {
				if err := installPanelCertFromCaddy(crt, key, target); err != nil {
					return err
				}
				logger.Infof("Panel certificate issued via Caddy for %s", target)
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待 Caddy 为 %s 签发面板证书超时", target)
		}
		time.Sleep(2 * time.Second)
	}
}

func panelCertCaddyBlock(target string, isIP bool) string {
	var b strings.Builder
	b.WriteString("https://" + target + " {\n")
	b.WriteString("\ttls {\n\t\tissuer acme {\n\t\t\tdir https://acme-v02.api.letsencrypt.org/directory\n")
	if isIP {
		b.WriteString("\t\t\tprofile shortlived\n")
	}
	b.WriteString("\t\t}\n\t}\n")
	b.WriteString("\trespond 204\n}\n")
	return b.String()
}

func caddyStoredCertFiles(host string) (string, string, bool) {
	root := filepath.Join(caddyDataPath(), "certificates")
	dirs, err := os.ReadDir(root)
	if err != nil {
		return "", "", false
	}
	for _, ca := range dirs {
		if !ca.IsDir() {
			continue
		}
		base := filepath.Join(root, ca.Name(), host)
		crt := filepath.Join(base, host+".crt")
		key := filepath.Join(base, host+".key")
		if fileExists(crt) && fileExists(key) {
			return crt, key, true
		}
	}
	return "", "", false
}

func readCertLeaf(path string) *x509.Certificate {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil
	}
	return leaf
}

func certUsableFor(leaf *x509.Certificate, host string, freshAfter time.Time) bool {
	now := time.Now()
	if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
		return false
	}
	if !leaf.NotAfter.After(freshAfter) {
		return false
	}
	return leaf.VerifyHostname(host) == nil
}

func installPanelCertFromCaddy(crtPath, keyPath, target string) error {
	certData, err := os.ReadFile(crtPath)
	if err != nil {
		return fmt.Errorf("读取 Caddy 证书失败：%v", err)
	}
	keyData, err := os.ReadFile(keyPath)
	if err != nil {
		return fmt.Errorf("读取 Caddy 私钥失败：%v", err)
	}
	pair, err := tls.X509KeyPair(certData, keyData)
	if err != nil || len(pair.Certificate) == 0 {
		return fmt.Errorf("Caddy 证书校验失败：%v", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || leaf.VerifyHostname(target) != nil {
		return fmt.Errorf("Caddy 证书不包含目标地址 %s", target)
	}
	if err := writeFileAtomic(managedCertPath(), certData, 0644); err != nil {
		return err
	}
	if err := writeFileAtomic(managedKeyPath(), keyData, 0600); err != nil {
		return err
	}
	setting := SettingService{}
	if err := setting.SetCertFile(managedCertPath()); err != nil {
		return err
	}
	if err := setting.SetKeyFile(managedKeyPath()); err != nil {
		return err
	}
	network.ReloadPanelCert()
	return nil
}
