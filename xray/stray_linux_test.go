//go:build linux

package xray

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestTerminateStrayProcesses(t *testing.T) {
	sleepPath, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("sleep binary not found")
	}
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XUI_BIN_FOLDER", binDir)
	binaryPath := GetBinaryPath()
	data, err := os.ReadFile(sleepPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binaryPath, data, 0755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binaryPath, "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}()
	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()

	// Wait until the child is visible as an independent process.
	time.Sleep(200 * time.Millisecond)
	killed, err := TerminateStrayProcesses()
	if err != nil {
		t.Fatalf("terminate stray processes: %v", err)
	}
	if killed < 1 {
		t.Fatalf("killed = %d, want at least 1", killed)
	}
	select {
	case <-waitDone:
	case <-time.After(2 * time.Second):
		t.Fatal("stray process was not terminated")
	}
}
