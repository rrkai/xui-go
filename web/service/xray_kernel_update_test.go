//go:build linux

package service

import (
	"archive/zip"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alireza0/x-ui/database/model"
	"github.com/alireza0/x-ui/xray"
)

func TestUpdateXrayRollsBackWhenNewKernelFailsToStart(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XUI_BIN_FOLDER", dir)
	binaryPath := xray.GetBinaryPath()

	oldBinary := `#!/bin/sh
if [ "$1" = "-version" ]; then
  echo "Xray-Rs v26.98"
  exit 0
fi
exec sleep 30
`
	newBinary := `#!/bin/sh
if [ "$1" = "-version" ]; then
  echo "Xray-Rs v26.99"
  exit 0
fi
exit 1
`
	if err := os.WriteFile(binaryPath, []byte(oldBinary), 0755); err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	template := fmt.Sprintf(`{"api":{"services":["HandlerService","StatsService","RoutingService"],"listen":"127.0.0.1:%d","tag":"api"},"log":{"loglevel":"warning"},"inbounds":[],"outbounds":[],"routing":{"rules":[]}}`, port)
	db := initTrafficTestDB(t)
	if err := db.Create(&model.Setting{Key: "xrayTemplateConfig", Value: template}).Error; err != nil {
		t.Fatal(err)
	}

	xrayService := &XrayService{}
	if err := xrayService.RestartXray(true); err != nil {
		t.Fatalf("start old kernel: %v", err)
	}
	defer xrayService.StopXray()

	zipPath := filepath.Join(dir, "release.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	w, err := zw.Create("xray")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(newBinary)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zf.Close(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/rrkai/Xray-core/releases/download/Xray-Rs-v26.99/"+xrayReleaseAssetName()) {
			http.NotFound(rw, r)
			return
		}
		http.ServeFile(rw, r, zipPath)
	}))
	defer server.Close()
	oldBase := githubDownloadBaseURL
	githubDownloadBaseURL = server.URL
	defer func() { githubDownloadBaseURL = oldBase }()

	if err := (&ServerService{}).UpdateXray("Xray-Rs v26.99"); err == nil {
		t.Fatal("UpdateXray should fail when the new kernel cannot start")
	}
	restored, err := os.ReadFile(binaryPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(restored) != oldBinary {
		t.Fatal("previous kernel binary was not restored after failed start")
	}
	if !xrayService.IsXrayRunning() {
		t.Fatal("previous kernel should be running after rollback")
	}
	if got := xrayService.GetXrayVersion(); got != "Xray-Rs v26.98" {
		t.Fatalf("running kernel version = %q, want Xray-Rs v26.98", got)
	}
}
