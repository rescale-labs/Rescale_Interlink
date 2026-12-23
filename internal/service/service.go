// Package service provides Windows Service Control Manager integration.
// On non-Windows platforms, it provides stub implementations that allow
// the daemon to run as a regular process.
package service

// ServiceName is the Windows service name.
const ServiceName = "RescaleInterlink"

// Status represents the current service status.
type Status int

const (
	StatusUnknown Status = iota
	StatusStopped
	StatusStartPending
	StatusStopPending
	StatusRunning
	StatusContinuePending
	StatusPausePending
	StatusPaused
)

// ServiceDetectionResult is what DetectDaemon found; empty on every system but
// Windows.
type ServiceDetectionResult struct {
	Installed     bool   // True if a Windows Service is registered, running or not
	ServiceMode   bool   // True if Windows Service is running
	SubprocessPID int    // PID if subprocess daemon is running
	PipeInUse     bool   // True if named pipe exists
	Error         string // Error message if detection failed
}
