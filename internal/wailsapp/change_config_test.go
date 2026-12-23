package wailsapp

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/core"
	"github.com/rescale/rescale-int/internal/events"
)

// When the client for new connection settings cannot be built, the engine goes
// on with the one it has. The Activity log says so: the Setup tab shows the new
// settings either way.
func TestAClientThatCannotBeBuiltReachesTheActivityLog(t *testing.T) {
	a, eng := appWithEngine(t)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer proxy.Close()
	logs := eng.Events().Subscribe(events.EventLog)

	a.changeConfig(func(cfg *config.Config) {
		cfg.ProxyMode, cfg.ProxyHost = "basic", "127.0.0.1"
		cfg.ProxyPort = proxy.Listener.Addr().(*net.TCPAddr).Port
		cfg.ProxyUser, cfg.ProxyPassword, cfg.ProxyWarmup = "user", "password", true
	})

	timeout := time.After(30 * time.Second)
	for {
		select {
		case event := <-logs:
			if entry := event.(*events.LogEvent); entry.Level == events.ErrorLevel && strings.Contains(entry.Message, "not in use yet") {
				if strings.Contains(entry.Message, "password") {
					t.Errorf("the message holds the proxy password: %s", entry.Message)
				}
				return
			}
		case <-timeout:
			t.Fatal("no error in the Activity log after the client could not be built")
		}
	}
}

// The client for a new key is built in the background. A run asked for before
// it is in place would go to the account before, so it is refused at once.
func TestNoRunBeforeTheNewClientIsInPlace(t *testing.T) {
	a, eng := appWithEngine(t)
	eng.ChangeConfig(func(cfg *config.Config) { cfg.APIKey = "another-account" })
	if _, err := a.runConfig(nil); !errors.Is(err, core.ErrClientNotCurrent) {
		t.Errorf("a run with the earlier key's client: %v, want %v", err, core.ErrClientNotCurrent)
	}
}
