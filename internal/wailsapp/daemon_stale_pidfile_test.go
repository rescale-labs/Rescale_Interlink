//go:build !windows

package wailsapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/daemon"
	"github.com/rescale/rescale-int/internal/service"
)

// A PID file naming another user's process holds, as one a daemon ended by
// force leaves behind does once its PID is reused. Stop refuses, and the status
// is an error once the pending time is over, at that refresh and the ones after
// it, with Start not offered: both say how to clear the file if no daemon runs.
func TestStalePIDFileSaysHowToClearIt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	conf, err := config.DefaultDaemonConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{daemon.PIDFilePath(): "1", conf: "[daemon]\nenabled = true\n"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if daemon.IsDaemonRunning() != 1 {
		t.Skip("PID 1 is this user's, so a PID file naming it does not hold")
	}
	clear := "is not a rescale-int process, delete " + daemon.PIDFilePath()
	a := &App{priorState: service.State{PerUser: service.PerUserPending, DaemonPID: 1, PendingSince: time.Now().Add(-time.Minute)}}

	if err := a.StopDaemon(); err == nil || !strings.Contains(err.Error(), clear) {
		t.Errorf("StopDaemon: %v; want a refusal saying %q", err, clear)
	}
	for refresh := range 3 {
		if st := a.GetDaemonStatus(); st.UserState != "error" || !st.Running || !strings.Contains(st.UserStateDetail, clear) {
			t.Errorf("GetDaemonStatus at refresh %d = %+v; want a running error state whose detail says %q", refresh, st, clear)
		}
	}
}
