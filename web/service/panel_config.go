package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/alireza0/x-ui/config"
	"github.com/alireza0/x-ui/logger"
)

const panelConfigFileName = "panel.json"

func panelConfigPath() string {
	return filepath.Join(config.GetDBFolderPath(), panelConfigFileName)
}

// readPanelConfig keeps unknown fields intact so the file can grow later
// without losing settings written by a newer build.
func readPanelConfig(path string) (map[string]json.RawMessage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil, fmt.Errorf("panel config is empty")
	}
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	if cfg == nil {
		return nil, fmt.Errorf("panel config is not a JSON object")
	}
	return cfg, nil
}

func readPanelTitleFile(path string) (string, bool, error) {
	cfg, err := readPanelConfig(path)
	if err != nil {
		return "", false, err
	}
	raw, ok := cfg["title"]
	if !ok {
		return "", true, nil
	}
	var title string
	if err := json.Unmarshal(raw, &title); err != nil {
		return "", false, fmt.Errorf("invalid panel title: %w", err)
	}
	return title, true, nil
}

func writePanelTitleFile(path string, title string) error {
	cfg := make(map[string]json.RawMessage)
	if existing, err := readPanelConfig(path); err == nil {
		cfg = existing
	} else if !os.IsNotExist(err) {
		logger.Warning("replace invalid panel config:", err)
	}

	rawTitle, err := json.Marshal(title)
	if err != nil {
		return err
	}
	cfg["title"] = rawTitle

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".panel.json-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0644); err != nil {
		logger.Debug("chmod panel config failed:", err)
	}
	return os.Rename(tmpName, path)
}

// EnsurePanelTitleFile seeds panel.json from the legacy database setting once
// after the upgrade. It never overwrites an existing file, so restoring another
// panel's database cannot rename this panel.
func (s *SettingService) EnsurePanelTitleFile() error {
	path := panelConfigPath()
	if _, err := os.Stat(path); err == nil {
		if _, _, err := readPanelTitleFile(path); err != nil {
			logger.Warning("panel config is invalid, keeping it and using the database title:", err)
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}

	title, err := s.getString("panelTitle")
	if err != nil {
		return err
	}
	if err := writePanelTitleFile(path, title); err != nil {
		return err
	}
	logger.Info("panel title file created:", path)
	return nil
}
