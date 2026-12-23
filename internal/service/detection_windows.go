//go:build windows

// Package service provides Windows Service Control Manager integration.
package service

import (
	"fmt"
	"os"

	"github.com/rescale/rescale-int/internal/daemon"
	"github.com/rescale/rescale-int/internal/ipc"
)

// debugLog logs only when RESCALE_DEBUG is set (non-production debugging)
func debugLog(format string, args ...interface{}) {
	if os.Getenv("RESCALE_DEBUG") != "" {
		fmt.Printf("[DetectDaemon] "+format+"\n", args...)
	}
}

// DetectDaemon performs multi-layer detection to determine daemon state, for
// the GUI, the CLI and the tray alike.
func DetectDaemon() ServiceDetectionResult {
	result := ServiceDetectionResult{}
	debugLog("Starting detection...")

	// Layer 1: the SCM, which tells a standard user too; see scmQuery.
	installed, reason := IsInstalledWithReason()
	debugLog("SCM: installed=%v, reason=%s", installed, reason)
	result.Installed = installed
	if installed && OldServiceIsRunning() {
		result.ServiceMode = true
		debugLog("Result: ServiceMode=true (via SCM)")
		return result
	}

	// Layer 2: Check for subprocess via PID file
	if pid := daemon.IsDaemonRunning(); pid != 0 {
		result.SubprocessPID = pid
		debugLog("Result: SubprocessPID=%d", pid)
		return result
	}

	// Layer 3: Check if pipe exists (daemon may be running but slow)
	if ipc.IsPipeInUse() {
		result.PipeInUse = true
		result.Error = "Daemon appears to be running but not responding (pipe exists)"
		if ipc.PipeOwnedByAnotherUser() {
			result.Error = PipeTaken
		}
		debugLog("Result: PipeInUse=true")
	}

	debugLog("Result: No daemon detected")
	return result
}

// PipeTaken is why auto-download cannot start while another user holds the
// name of this user's pipe.
const PipeTaken = "Another user on this computer holds the name auto-download listens on; restart Windows, or ask your administrator"

// ShouldBlockSubprocess reports whether starting this user's daemon must be
// refused, and why: one runs, its pipe exists, or a service from an earlier
// version is running. An installed service that is stopped blocks nothing.
func ShouldBlockSubprocess() (bool, string) {
	return blockSubprocess(DetectDaemon())
}

// blockSubprocess is ShouldBlockSubprocess for a detection already made.
func blockSubprocess(d ServiceDetectionResult) (bool, string) {
	if d.ServiceMode {
		return true, OldServiceRunning
	}
	if d.SubprocessPID > 0 {
		return true, fmt.Sprintf("Auto-download is already running (PID %d). %s. %s", d.SubprocessPID, EarlierDaemonRunning, daemon.StalePIDFileAdvice(d.SubprocessPID))
	}
	if d.PipeInUse {
		return true, d.Error
	}

	return false, ""
}
