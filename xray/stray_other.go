//go:build !linux

package xray

// TerminateStrayProcesses is only implemented on Linux.
func TerminateStrayProcesses() (int, error) {
	return 0, nil
}
