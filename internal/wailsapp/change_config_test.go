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
	message := refusedSettings(t, a, eng, func(cfg *config.Config) {
		cfg.ProxyHost = "127.0.0.1"
		cfg.ProxyPort = proxy.Listener.Addr().(*net.TCPAddr).Port
	})
	if strings.Contains(message, "password") {
		t.Errorf("the message holds the proxy password: %s", message)
	}
}

// refusedSettings applies change, on top of a proxy in basic mode with a login,
// and returns the error the Activity log then shows.
func refusedSettings(t *testing.T, a *App, eng *core.Engine, change func(cfg *config.Config)) string {
	t.Helper()
	logs := eng.Events().Subscribe(events.EventLog)
	a.changeConfig(func(cfg *config.Config) {
		cfg.ProxyMode, cfg.ProxyUser, cfg.ProxyPassword, cfg.ProxyWarmup = "basic", "user", "password", true
		change(cfg)
	})
	timeout := time.After(30 * time.Second)
	for {
		select {
		case event := <-logs:
			if entry := event.(*events.LogEvent); entry.Level == events.ErrorLevel && strings.Contains(entry.Message, "not in use yet") {
				return entry.Message
			}
		case <-timeout:
			t.Fatal("no error in the Activity log after the client could not be built")
		}
	}
}

// The message names the proxy by its host name.
func TestTheProxyErrorNamesTheHost(t *testing.T) {
	for _, login := range []string{"jdoe:hunter2@", "http://jdoe:hun@ter2@", "jdoe@"} {
		a, eng := appWithEngine(t)
		message := refusedSettings(t, a, eng, func(cfg *config.Config) { cfg.ProxyHost = login + "proxy.example.invalid" })
		if !strings.Contains(message, "lookup proxy.example.invalid") || strings.Contains(message, "jdoe") || strings.Contains(message, "ter2") {
			t.Errorf("with %q in front of the host, the message is %q; want it to name proxy.example.invalid alone", login, message)
		}
	}
}

// A new client can belong to another account, also when it retries a rebuild
// that failed and brings no new key. It clears the cached lists, and a list the
// client before it still answers is shown to who asked but not cached.
func TestANewClientClearsTheCatalogCache(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer proxy.Close()
	a, eng := appWithEngine(t)
	before := eng.API()
	keep := func() {
		a.cachedCoreTypes, a.cachedAnalyses = []CoreTypeDTO{{Code: "emerald"}}, []AnalysisCodeDTO{{Code: "user_included"}}
	}
	cached := func() int {
		a.catalogCacheMu.RLock()
		defer a.catalogCacheMu.RUnlock()
		return len(a.cachedCoreTypes) + len(a.cachedAnalyses)
	}
	if a.keepCatalog(before, keep); cached() != 2 {
		t.Fatal("the lists of the client in use were not cached")
	}

	a.changeConfig(func(cfg *config.Config) {
		cfg.ProxyMode, cfg.ProxyHost, cfg.ProxyPort = "basic", "127.0.0.1", proxy.Listener.Addr().(*net.TCPAddr).Port
	})
	for end := time.Now().Add(20 * time.Second); cached() > 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the lists of the earlier client are still cached")
		}
	}
	if a.keepCatalog(before, keep); cached() != 0 {
		t.Error("a list the earlier client answered was cached")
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
