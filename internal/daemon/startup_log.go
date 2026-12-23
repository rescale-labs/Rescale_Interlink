//go:build !windows

// Package daemon provides the auto-download daemon functionality.
package daemon

// WriteStartupLog does nothing here: the startup log is for diagnosing how
// Windows launches the daemon.
func WriteStartupLog(format string, args ...interface{}) {}
