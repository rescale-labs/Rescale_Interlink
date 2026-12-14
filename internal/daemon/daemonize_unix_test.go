//go:build !windows

package daemon

import (
	"os"
	"strings"
	"testing"
)

// A claim takes nothing over without evidence that no daemon runs. A probe the
// system refuses is no such evidence: kill answers EPERM for a live process of
// another user, and taking that for "gone" deleted a running daemon's PID file,
// so a second daemon started. Nor is a PID file this process cannot read. A
// start, and 'daemon stop --force', refused over such a file say how to clear
// it if no daemon runs: one a daemon ended by force left behind holds as long
// as its PID names another user's process.
func TestWritePIDFile_KeepsAClaimItCannotDisprove(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may signal every process and read every file")
	}
	if _, _, err := processInfo(1); err == nil {
		t.Skip("PID 1 is this user's, as in a container, so a claim can read how it was started")
	}
	isolateHome(t)
	writeFile(t, PIDFilePath(), "1") // init: running, and not ours
	clear := "is not a rescale-int process, delete " + PIDFilePath()

	if got := IsDaemonRunning(); got != 1 {
		t.Errorf("a PID file naming PID 1 reads as daemon %d, want 1", got)
	}
	if err := WritePIDFile(); err == nil || !strings.Contains(err.Error(), clear) {
		t.Errorf("WritePIDFile over the PID file of PID 1, which is running: %v; want a refusal saying %q", err, clear)
	}
	if err := checkDaemonProcess(1); err == nil || !strings.Contains(err.Error(), clear) {
		t.Errorf("'daemon stop --force' on PID 1: %v; want a refusal saying %q", err, clear)
	}
	RemovePIDFile() // a daemon's exit removes its own claim only
	if got := ReadPIDFile(); got != 1 {
		t.Errorf("the PID file names %d now, want 1", got)
	}
	if err := os.Chmod(PIDFilePath(), 0); err != nil {
		t.Fatal(err)
	}
	if err := WritePIDFile(); err == nil {
		t.Error("a daemon claimed a PID file it could not read, which names PID 1")
	}
}
