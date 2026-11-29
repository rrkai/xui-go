package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/alireza0/x-ui/database"
)

func writeTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
}

func TestPanelTitleFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), panelConfigFileName)

	if _, found, err := readPanelTitleFile(path); found || !os.IsNotExist(err) {
		t.Fatalf("missing file: found=%v err=%v", found, err)
	}

	if err := writePanelTitleFile(path, "B 节点"); err != nil {
		t.Fatal(err)
	}
	title, found, err := readPanelTitleFile(path)
	if err != nil || !found || title != "B 节点" {
		t.Fatalf("read back: title=%q found=%v err=%v", title, found, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0644 {
			t.Fatalf("mode = %o, want 644", perm)
		}
	}
}

func TestPanelTitleFilePreservesUnknownFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), panelConfigFileName)
	writeTestFile(t, path, []byte(`{"title":"old","future":{"enabled":true}}`))

	if err := writePanelTitleFile(path, "new"); err != nil {
		t.Fatal(err)
	}
	cfg, err := readPanelConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(cfg["title"]) != `"new"` {
		t.Fatalf("title raw = %s", cfg["title"])
	}
	var future struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.Unmarshal(cfg["future"], &future); err != nil || !future.Enabled {
		t.Fatalf("future field lost: %s err=%v", cfg["future"], err)
	}
}

func TestPanelTitleFileHandlesBOM(t *testing.T) {
	path := filepath.Join(t.TempDir(), panelConfigFileName)
	writeTestFile(t, path, append([]byte{0xEF, 0xBB, 0xBF}, []byte(`{"title":"bom"}`)...))

	title, found, err := readPanelTitleFile(path)
	if err != nil || !found || title != "bom" {
		t.Fatalf("title=%q found=%v err=%v", title, found, err)
	}
}

func TestPanelTitleFileNoTitle(t *testing.T) {
	path := filepath.Join(t.TempDir(), panelConfigFileName)
	writeTestFile(t, path, []byte(`{"future":true}`))

	title, found, err := readPanelTitleFile(path)
	if err != nil || !found || title != "" {
		t.Fatalf("title=%q found=%v err=%v", title, found, err)
	}
}

func TestPanelTitleFileInvalid(t *testing.T) {
	path := filepath.Join(t.TempDir(), panelConfigFileName)
	writeTestFile(t, path, []byte(`{"title":`))

	if _, found, err := readPanelTitleFile(path); found || err == nil {
		t.Fatalf("invalid file: found=%v err=%v", found, err)
	}
}

func TestGetPanelTitleReadsFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XUI_DB_FOLDER", dir)
	if err := writePanelTitleFile(filepath.Join(dir, panelConfigFileName), "文件标题"); err != nil {
		t.Fatal(err)
	}
	title, err := (&SettingService{}).GetPanelTitle()
	if err != nil || title != "文件标题" {
		t.Fatalf("title=%q err=%v", title, err)
	}

	if err := writePanelTitleFile(filepath.Join(dir, panelConfigFileName), ""); err != nil {
		t.Fatal(err)
	}
	title, err = (&SettingService{}).GetPanelTitle()
	if err != nil || title != "" {
		t.Fatalf("empty title=%q err=%v", title, err)
	}
}

func TestPanelTitleFileWinsOverDatabase(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XUI_DB_FOLDER", dir)
	if err := database.InitDB(filepath.Join(dir, "x-ui.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = database.CloseDB()
	})

	s := &SettingService{}
	if err := s.setString("panelTitle", "B标题"); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsurePanelTitleFile(); err != nil {
		t.Fatal(err)
	}

	// A restored database only changes the legacy setting; the file must win.
	if err := s.setString("panelTitle", "A标题"); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsurePanelTitleFile(); err != nil {
		t.Fatal(err)
	}
	title, err := s.GetPanelTitle()
	if err != nil || title != "B标题" {
		t.Fatalf("after database change: title=%q err=%v", title, err)
	}

	if err := s.SetPanelTitle("B新标题"); err != nil {
		t.Fatal(err)
	}
	title, err = s.GetPanelTitle()
	if err != nil || title != "B新标题" {
		t.Fatalf("after set: title=%q err=%v", title, err)
	}
	legacy, err := s.getString("panelTitle")
	if err != nil || legacy != "B新标题" {
		t.Fatalf("legacy title=%q err=%v", legacy, err)
	}
}
