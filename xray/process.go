package xray

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/alireza0/x-ui/config"
	"github.com/alireza0/x-ui/logger"
	"github.com/alireza0/x-ui/util/common"
)

func GetBinaryName() string {
	return fmt.Sprintf("xray-%s-%s", runtime.GOOS, runtime.GOARCH)
}

func GetBinaryPath() string {
	return config.GetBinFolderPath() + "/" + GetBinaryName()
}

func GetConfigPath() string {
	return config.GetBinFolderPath() + "/config.json"
}

func GetGeositePath() string {
	return config.GetBinFolderPath() + "/geosite.dat"
}

func GetGeoipPath() string {
	return config.GetBinFolderPath() + "/geoip.dat"
}

func stopProcess(p *Process) {
	p.Stop()
}

type Process struct {
	*process
}

func NewProcess(xrayConfig *Config) *Process {
	p := &Process{newProcess(xrayConfig)}
	runtime.SetFinalizer(p, stopProcess)
	return p
}

type process struct {
	cmd *exec.Cmd

	version string
	apiAddr string

	onlineOutbounds []string

	config    *Config
	logWriter *LogWriter
	exitErr   error
	startTime time.Time
	done      chan struct{}
}

func newProcess(config *Config) *process {
	return &process{
		version:   "Unknown",
		config:    config,
		logWriter: NewLogWriter(),
		startTime: time.Now(),
	}
}

func (p *process) IsRunning() bool {
	if p.cmd == nil || p.cmd.Process == nil {
		return false
	}
	if p.done == nil {
		return true
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *process) GetErr() error {
	return p.exitErr
}

func (p *process) GetResult() string {
	if len(p.logWriter.lastLine) == 0 && p.exitErr != nil {
		return p.exitErr.Error()
	}
	return p.logWriter.lastLine
}

func (p *process) GetVersion() string {
	return p.version
}

func (p *Process) GetAPIAddr() string {
	return p.apiAddr
}

func (p *Process) GetConfig() *Config {
	return p.config
}

func (p *Process) GetOnlineOutbounds() []string {
	return p.onlineOutbounds
}

func (p *Process) SetOnlineOutbounds(tags []string) {
	p.onlineOutbounds = tags
}

func (p *Process) GetUptime() uint64 {
	return uint64(time.Since(p.startTime).Seconds())
}

func (p *process) refreshAPIAddr() {
	p.apiAddr = p.config.API.Listen
}

func parseBinaryVersionOutput(data []byte) string {
	line := strings.TrimSpace(strings.SplitN(string(data), "\n", 2)[0])
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return "Unknown"
	}
	switch fields[0] {
	case "Xray-Go", "Xray-Rs":
		return fields[0] + " " + fields[1]
	default:
		return fields[1]
	}
}

func ReadBinaryVersion(binaryPath string) string {
	cmd := exec.Command(binaryPath, "-version")
	data, err := cmd.Output()
	if err != nil {
		return "Unknown"
	}
	return parseBinaryVersionOutput(data)
}

func (p *process) refreshVersion() {
	p.version = ReadBinaryVersion(GetBinaryPath())
}

func (p *process) Start() (err error) {
	if p.IsRunning() {
		return errors.New("xray is already running")
	}

	logged := false
	defer func() {
		if err != nil {
			if !logged {
				logger.Error("Failure in running xray-core process: ", err)
			}
			p.exitErr = err
		}
	}()

	data, err := json.MarshalIndent(p.config, "", "  ")
	if err != nil {
		return common.NewErrorf("Failed to generate XRAY configuration files: %v", err)
	}
	configPath := GetConfigPath()
	err = os.WriteFile(configPath, data, fs.ModePerm)
	if err != nil {
		return common.NewErrorf("Write the configuration file failed: %v", err)
	}

	cmd := exec.Command(GetBinaryPath(), "-c", configPath)
	cmd.Stdout = p.logWriter
	cmd.Stderr = p.logWriter
	if err = cmd.Start(); err != nil {
		p.cmd = cmd
		return err
	}
	p.cmd = cmd

	done := make(chan struct{})
	exitErrCh := make(chan error, 1)
	p.done = done
	go func() {
		waitErr := cmd.Wait()
		if waitErr != nil {
			logger.Error("Failure in running xray-core: ", waitErr)
			p.exitErr = waitErr
		}
		exitErrCh <- waitErr
		close(done)
	}()

	p.refreshVersion()
	p.refreshAPIAddr()

	// Catch immediate startup failures (bad config, occupied API port) so
	// callers do not report success for a process that already exited.
	select {
	case waitErr := <-exitErrCh:
		if waitErr != nil {
			logged = true
			p.exitErr = waitErr
			return waitErr
		}
		return errors.New("xray exited immediately after start")
	case <-time.After(500 * time.Millisecond):
	}
	return nil
}

func (p *process) Stop() error {
	if !p.IsRunning() {
		return errors.New("xray is not running")
	}

	done := p.done
	var err error
	if runtime.GOOS == "windows" {
		err = p.cmd.Process.Kill()
	} else {
		err = p.cmd.Process.Signal(syscall.SIGTERM)
	}
	if err != nil {
		return err
	}
	if done == nil {
		return nil
	}

	// Wait for the process to actually exit and release its listeners.
	// Restarting right after the signal races with the dying process and
	// the new one fails to bind with "address already in use", which takes
	// every inbound down until the next retry.
	select {
	case <-done:
		return nil
	case <-time.After(10 * time.Second):
	}
	logger.Warning("xray did not exit within 10s, killing it")
	_ = p.cmd.Process.Kill()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		logger.Warning("xray still did not exit after kill")
	}
	return nil
}

func writeCrashReport(m []byte) error {
	crashReportPath := config.GetBinFolderPath() + "/core_crash_" + time.Now().Format("20060102_150405") + ".log"
	return os.WriteFile(crashReportPath, m, os.ModePerm)
}
