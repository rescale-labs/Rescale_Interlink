//go:build !windows

// Package daemon provides background service functionality for auto-downloading completed jobs.
package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// PIDFilePath returns the path to the daemon PID file.
func PIDFilePath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "/tmp/rescale-daemon.pid"
	}
	return filepath.Join(home, ".config", "rescale", "daemon.pid")
}

// oldPIDFilePath returns where an earlier version kept the PID file: nowhere
// else, on Unix.
func oldPIDFilePath() string { return "" }

// lockExclusive takes an exclusive lock on the file at path, creating it, and
// holds it until unlock is called; see lockFile.
func lockExclusive(path string) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	for {
		if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// endProcess asks the process with this PID to end, or with force makes it.
func endProcess(pid int, force bool) error {
	if force {
		return syscall.Kill(pid, syscall.SIGKILL)
	}
	return syscall.Kill(pid, syscall.SIGTERM)
}

// Daemonize starts this executable again, with args, as the daemon child
// process (see IsDaemonChild): in a session of its own, with no standard
// input, output or error. It then exits this process, so it returns only when
// the child could not be started.
func Daemonize(args []string) error {
	// Get the current executable
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to get executable path: %w", err)
	}

	// Prepare the command with the same arguments
	cmd := exec.Command(executable, args...)

	// Set environment to indicate this is the daemon child
	cmd.Env = append(os.Environ(), "RESCALE_DAEMON_CHILD=1")

	// Detach from terminal
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil

	// Set process group for full detachment
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true, // Create new session (setsid)
	}

	// Start the daemon
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start daemon: %w", err)
	}

	// Parent exits successfully
	fmt.Printf("Daemon started with PID %d\n", cmd.Process.Pid)
	os.Exit(0)

	return nil // Never reached
}

// IsDaemonChild returns true if we're running as the daemon child process.
func IsDaemonChild() bool {
	return os.Getenv("RESCALE_DAEMON_CHILD") == "1"
}
