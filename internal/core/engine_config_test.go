package core

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/config"
)

// A reader gets all of a change or none of it, as a run that starts while the
// settings are being edited does, and of two changes at once neither is lost.
func TestSettingsChangeWhole(t *testing.T) {
	engine, err := NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}
	next := func(cfg *config.Config) {
		cfg.TarWorkers++
		cfg.ExcludePatterns = []string{strconv.Itoa(cfg.TarWorkers)}
		cfg.UploadWorkers = cfg.TarWorkers
	}
	engine.ChangeConfig(next)
	start := engine.GetConfig().TarWorkers

	const writers, changes = 2, 2000
	var writing sync.WaitGroup
	for range writers {
		writing.Go(func() {
			for range changes {
				engine.ChangeConfig(next)
			}
		})
	}
	done := make(chan struct{})
	go func() { writing.Wait(); close(done) }()
	for reading := true; reading; {
		select {
		case <-done:
			reading = false
		default:
		}
		cfg := engine.GetConfig()
		if n := cfg.TarWorkers; cfg.UploadWorkers != n || cfg.ExcludePatterns[0] != strconv.Itoa(n) {
			t.Fatalf("a reader got tar %d, upload %d and exclude %v: parts of different changes", n, cfg.UploadWorkers, cfg.ExcludePatterns)
		}
	}
	if got := engine.GetConfig().TarWorkers; got != start+writers*changes {
		t.Errorf("%d of %d changes are in the settings", got-start, writers*changes)
	}
}

// Only a change of what the API client is built from asks for a new client.
// Two such changes close together start two refreshes; the first one's client
// can be ready last, and the engine then keeps the client for the settings it
// has.
func TestRefreshUsesTheClientOfTheCurrentSettings(t *testing.T) {
	engine, err := NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}
	if engine.ChangeConfig(func(cfg *config.Config) { cfg.TarWorkers, cfg.FlattenTar = 9, true }) {
		t.Error("a change of the pipeline settings asks for a new API client")
	}
	clientFor := func(key string) *api.Client {
		if !engine.ChangeConfig(func(cfg *config.Config) { cfg.APIKey = key }) {
			t.Error("a new API key asks for no new API client")
		}
		client, err := api.NewClient(engine.GetConfig())
		if err != nil {
			t.Fatal(err)
		}
		return client
	}
	slow, current := clientFor("first"), clientFor("second")
	if !engine.useAPIClient(current) || engine.useAPIClient(slow) || engine.API() != current {
		t.Errorf("the engine uses the client of key %q, want the current settings' client", engine.API().GetConfig().APIKey)
	}
}

// A proxy that takes long to warm up holds up nothing else: while it does, the
// settings can be read and changed. This proxy answers only once they were.
func TestRefreshHoldsNoLockWhileItBuildsTheClient(t *testing.T) {
	engine, err := NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}
	changed := make(chan struct{}, 1)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		engine.ChangeConfig(func(cfg *config.Config) { cfg.TarWorkers = 9 })
		engine.GetConfig()
		changed <- struct{}{}
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer proxy.Close()
	engine.ChangeConfig(func(cfg *config.Config) {
		cfg.ProxyMode, cfg.ProxyHost = "basic", "127.0.0.1"
		cfg.ProxyPort = proxy.Listener.Addr().(*net.TCPAddr).Port
		cfg.ProxyUser, cfg.ProxyPassword, cfg.ProxyWarmup = "user", "password", true
	})
	if err := engine.RefreshAPIClient(); err == nil {
		t.Error("the refresh succeeded through a proxy that refuses it")
	}
	select {
	case <-changed:
	default:
		t.Error("the settings could not be changed while the client was being built")
	}
}

// A wrong proxy can take many seconds to answer, and the user corrects it
// meanwhile. The failure is then of settings nobody uses, and is not reported:
// the refresh of the correction answers for the ones in use. Nor is it reported
// when the same settings, applied again meanwhile, have their client by then.
func TestAFailedRefreshOfReplacedSettingsIsNoError(t *testing.T) {
	engine, err := NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}
	replace := func() {}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		replace()
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer proxy.Close()
	throughProxy := func(password string) {
		engine.ChangeConfig(func(cfg *config.Config) {
			cfg.ProxyMode, cfg.ProxyHost = "basic", "127.0.0.1"
			cfg.ProxyPort = proxy.Listener.Addr().(*net.TCPAddr).Port
			cfg.ProxyUser, cfg.ProxyPassword, cfg.ProxyWarmup = "user", password, true
		})
	}

	throughProxy("wrong")
	replace = func() { engine.ChangeConfig(func(cfg *config.Config) { cfg.ProxyMode = "no-proxy" }) }
	if err := engine.RefreshAPIClient(); err != nil {
		t.Errorf("the settings were replaced before their proxy refused them: %v, want no error", err)
	}

	// Another wrong proxy setting is no correction, but its own refresh says so.
	throughProxy("wrong")
	replace = func() { throughProxy("wrong too") }
	if err := engine.RefreshAPIClient(); err != nil {
		t.Errorf("the refresh of the first wrong password: %v, want no error", err)
	}
	if err := engine.RefreshAPIClient(); err == nil {
		t.Error("the refresh of the second wrong password, which is still set, reports no error")
	}

	replace = func() { engine.useAPIClient(api.NewClientForTest(engine.GetConfig())) }
	if err := engine.RefreshAPIClient(); err != nil {
		t.Errorf("a client for the same settings came into use before the proxy refused: %v, want no error", err)
	}
}

// A refresh that fails leaves the engine with the client of the earlier
// settings, so applying the same settings again asks for a client again; once
// one was built, they do not. Neither does any other setting, from the first
// client on.
func TestSettingsAskForAClientUntilTheyHaveOne(t *testing.T) {
	engine, err := NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}
	asks := func(when string, want bool, change func(cfg *config.Config)) {
		t.Helper()
		if got := engine.ChangeConfig(change); got != want {
			t.Errorf("%s: asks for a new client = %v, want %v", when, got, want)
		}
	}
	otherWorkers := func(cfg *config.Config) { cfg.UploadWorkers++ }
	asks("another worker count at start-up", false, otherWorkers)

	unreachable := httptest.NewServer(nil)
	unreachable.Close()
	throughProxy := func(cfg *config.Config) {
		cfg.ProxyMode, cfg.ProxyHost = "basic", "127.0.0.1"
		cfg.ProxyPort = unreachable.Listener.Addr().(*net.TCPAddr).Port
		cfg.ProxyUser, cfg.ProxyPassword, cfg.ProxyWarmup = "user", "password", true
	}
	asks("a proxy", true, throughProxy)
	if err := engine.RefreshAPIClient(); err == nil {
		t.Fatal("the refresh succeeded through a proxy that is not there")
	}
	asks("the same proxy after a refresh that failed", true, throughProxy)

	withoutWarmup := func(cfg *config.Config) { throughProxy(cfg); cfg.ProxyWarmup = false }
	asks("no warm-up", true, withoutWarmup)
	client, err := api.NewClient(engine.GetConfig())
	if err != nil {
		t.Fatal(err)
	}
	engine.useAPIClient(client)
	asks("the same settings after a refresh that succeeded", false, withoutWarmup)
	asks("another worker count after it", false, otherWorkers)
	asks("the warm-up alone", true, func(cfg *config.Config) { cfg.ProxyWarmup = true })
}

// A run goes to the account of the client it is given. While the client for
// changed connection settings is not in place, no run starts.
func TestNoRunWhileTheClientIsNotTheSettingsOwn(t *testing.T) {
	engine, err := NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}
	change := func(key string) *api.Client {
		engine.ChangeConfig(func(cfg *config.Config) { cfg.APIKey = key })
		client, err := api.NewClient(engine.GetConfig())
		if err != nil {
			t.Fatal(err)
		}
		return client
	}
	engine.useAPIClient(change("first"))
	second := change("second")
	if err := engine.RunFromSpecsWithOptions(context.Background(), nil, "", RunOptions{}); !errors.Is(err, ErrClientNotCurrent) {
		t.Errorf("a run with the first key's client and the second key's settings: %v, want it refused", err)
	}
	engine.useAPIClient(second)
	if err := engine.RunFromSpecsWithOptions(context.Background(), nil, "", RunOptions{}); err == nil || errors.Is(err, ErrClientNotCurrent) {
		t.Errorf("a run once the client is the second key's: %v, want it to get as far as its jobs", err)
	}
}

// serveFrom points the engine at a fake platform, its settings and its client
// alike, as a refresh would. The client goes there directly, whatever proxy the
// settings name.
func serveFrom(engine *Engine, url string) {
	engine.ChangeConfig(func(cfg *config.Config) { cfg.APIBaseURL = url })
	engine.apiClient = api.NewClientForTest(engine.GetConfig())
}
