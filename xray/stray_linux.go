//go:build linux

package xray

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// TerminateStrayProcesses stops leftover Xray processes started from this
// panel's binary path. They can survive a panel restart and keep the API
// listener occupied, making the next Xray start fail with address in use.
func TerminateStrayProcesses() (int, error) {
	binaryPath := GetBinaryPath()
	if abs, err := filepath.Abs(binaryPath); err == nil {
		binaryPath = abs
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, err
	}
	self := os.Getpid()
	killed := 0
	var firstErr error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 || pid == self {
			continue
		}
		if !processMatchesXrayBinary(pid, binaryPath) || processIsZombie(pid) {
			continue
		}
		if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
			if err != syscall.ESRCH && firstErr == nil {
				firstErr = err
			}
			continue
		}
		killed++
		if waitProcessExit(pid, 3*time.Second) {
			continue
		}
		_ = syscall.Kill(pid, syscall.SIGKILL)
		waitProcessExit(pid, time.Second)
	}
	return killed, firstErr
}

func processMatchesXrayBinary(pid int, binaryPath string) bool {
	procDir := filepath.Join("/proc", strconv.Itoa(pid))
	if exe, err := os.Readlink(filepath.Join(procDir, "exe")); err == nil {
		exe = strings.TrimSuffix(exe, " (deleted)")
		if exe == binaryPath {
			return true
		}
	}
	data, err := os.ReadFile(filepath.Join(procDir, "cmdline"))
	if err != nil {
		return false
	}
	parts := strings.Split(string(data), "\x00")
	if len(parts) == 0 || parts[0] == "" {
		return false
	}
	arg0 := parts[0]
	if arg0 == binaryPath {
		return true
	}
	if abs, err := filepath.Abs(arg0); err == nil && abs == binaryPath {
		return true
	}
	return false
}

func processIsZombie(pid int) bool {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	idx := strings.LastIndexByte(string(data), ')')
	if idx < 0 || idx+2 >= len(data) {
		return false
	}
	return data[idx+2] == 'Z'
}

func waitProcessExit(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if err := syscall.Kill(pid, 0); err != nil {
			return err == syscall.ESRCH
		}
		if processIsZombie(pid) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}
