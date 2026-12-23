package wailsapp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/core"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// stubDialogs replaces the package-level runtime indirection with
// test-controlled functions. Returns a restore closure for defer.
//
// Because portalEnabled() defaults to true on Linux, the helper also
// forces portalEnabledFunc to return false so the portalAware* routing
// falls straight through to the GTK indirection the test set up. Tests
// that want to exercise the portal path explicitly re-enable it.
func stubDialogs(
	dir func(context.Context, runtime.OpenDialogOptions) (string, error),
	file func(context.Context, runtime.OpenDialogOptions) (string, error),
	multi func(context.Context, runtime.OpenDialogOptions) ([]string, error),
	save func(context.Context, runtime.SaveDialogOptions) (string, error),
) func() {
	origDir := openDirectoryDialog
	origFile := openFileDialog
	origMulti := openMultipleFilesDialog
	origSave := saveFileDialog
	origPortalEnabled := portalEnabledFunc
	if dir != nil {
		openDirectoryDialog = dir
	}
	if file != nil {
		openFileDialog = file
	}
	if multi != nil {
		openMultipleFilesDialog = multi
	}
	if save != nil {
		saveFileDialog = save
	}
	portalEnabledFunc = func() bool { return false }
	return func() {
		openDirectoryDialog = origDir
		openFileDialog = origFile
		openMultipleFilesDialog = origMulti
		saveFileDialog = origSave
		portalEnabledFunc = origPortalEnabled
	}
}

// TestGetAppInfo_OSAndSessionScopedDaemon verifies that on macOS and Linux the
// daemon is session-scoped, and that the DTO exposes goruntime.GOOS directly so
// the frontend can render platform-specific messaging without duplicating the
// check in React.
func TestGetAppInfo_OSAndSessionScopedDaemon(t *testing.T) {
	a := &App{}
	info := a.GetAppInfo()

	if info.OS != goruntime.GOOS {
		t.Errorf("OS = %q, want %q", info.OS, goruntime.GOOS)
	}

	wantSessionScoped := goruntime.GOOS == "darwin" || goruntime.GOOS == "linux"
	if info.SessionScopedDaemon != wantSessionScoped {
		t.Errorf("SessionScopedDaemon = %v, want %v (GOOS=%s)",
			info.SessionScopedDaemon, wantSessionScoped, goruntime.GOOS)
	}
	if info.NTLMProxySupported != config.NTLMProxySupported() {
		t.Errorf("NTLMProxySupported = %v, want %v",
			info.NTLMProxySupported, config.NTLMProxySupported())
	}
}

// TestDialogBinding_NilCtxReturnsError guards against the binding being
// invoked before OnStartup has captured a context.
func TestDialogBinding_NilCtxReturnsError(t *testing.T) {
	a := &App{} // ctx intentionally nil

	if _, err := a.SelectDirectory("x"); err == nil {
		t.Error("SelectDirectory: expected error with nil ctx, got nil")
	}
	if _, err := a.SelectFile("x"); err == nil {
		t.Error("SelectFile: expected error with nil ctx, got nil")
	}
	if _, err := a.SelectMultipleFiles("x"); err == nil {
		t.Error("SelectMultipleFiles: expected error with nil ctx, got nil")
	}
	if _, err := a.SaveFile("x"); err == nil {
		t.Error("SaveFile: expected error with nil ctx, got nil")
	}
}

// TestDialogBinding_PanicRecovered proves the named-return + assign-in-recover
// contract: if the underlying dialog call panics, the wrapper returns a
// non-nil err rather than a zero-value false success like (nil, nil).
// Regression guard for the class of bug where unnamed returns would silently
// swallow panics as clean "no selection" results.
func TestDialogBinding_PanicRecovered(t *testing.T) {
	restore := stubDialogs(
		func(context.Context, runtime.OpenDialogOptions) (string, error) {
			panic("simulated GTK crash")
		},
		func(context.Context, runtime.OpenDialogOptions) (string, error) {
			panic("simulated GTK crash")
		},
		func(context.Context, runtime.OpenDialogOptions) ([]string, error) {
			panic("simulated GTK crash")
		},
		func(context.Context, runtime.SaveDialogOptions) (string, error) {
			panic("simulated GTK crash")
		},
	)
	defer restore()

	a := &App{ctx: context.Background()}

	if _, err := a.SelectDirectory("x"); err == nil {
		t.Error("SelectDirectory: expected non-nil err on panic, got nil (false success)")
	}
	if _, err := a.SelectFile("x"); err == nil {
		t.Error("SelectFile: expected non-nil err on panic, got nil (false success)")
	}
	if got, err := a.SelectMultipleFiles("x"); err == nil {
		t.Errorf("SelectMultipleFiles: expected non-nil err on panic, got result=%v err=nil (false success)", got)
	}
	if _, err := a.SaveFile("x"); err == nil {
		t.Error("SaveFile: expected non-nil err on panic, got nil (false success)")
	}
}

// TestDialogBinding_MutexSerializesConcurrentCalls verifies that a second
// concurrent dialog attempt returns a clean busy error instead of stacking
// behind the first. Wails's Linux dialog path deadlocks under overlap.
func TestDialogBinding_MutexSerializesConcurrentCalls(t *testing.T) {
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	restore := stubDialogs(
		func(context.Context, runtime.OpenDialogOptions) (string, error) {
			close(firstEntered)
			<-releaseFirst
			return "/tmp/first", nil
		},
		nil, nil, nil,
	)
	defer restore()

	a := &App{ctx: context.Background()}

	var wg sync.WaitGroup
	wg.Add(1)
	var firstResult string
	var firstErr error
	go func() {
		defer wg.Done()
		firstResult, firstErr = a.SelectDirectory("first")
	}()

	<-firstEntered
	// While the first call is blocked inside the stub (lock held), a second
	// attempt must return the busy error immediately.
	secondResult, secondErr := a.SelectDirectory("second")
	if secondErr == nil {
		t.Fatalf("second concurrent call: expected busy error, got result=%q err=nil", secondResult)
	}
	if !strings.Contains(secondErr.Error(), "already open") {
		t.Errorf("second concurrent call: expected 'already open' message, got %q", secondErr.Error())
	}

	// Release the first; it should complete cleanly.
	close(releaseFirst)
	wg.Wait()
	if firstErr != nil {
		t.Errorf("first call: expected success, got err=%v", firstErr)
	}
	if firstResult != "/tmp/first" {
		t.Errorf("first call: expected /tmp/first, got %q", firstResult)
	}
}

// TestDialogBinding_MutexReleasedAfterError confirms the lock is released
// after both success and error paths, so subsequent calls work.
func TestDialogBinding_MutexReleasedAfterError(t *testing.T) {
	restore := stubDialogs(
		func(context.Context, runtime.OpenDialogOptions) (string, error) {
			return "", errors.New("dialog internal failure")
		},
		nil, nil, nil,
	)
	defer restore()

	a := &App{ctx: context.Background()}

	if _, err := a.SelectDirectory("first"); err == nil {
		t.Fatal("first call: expected error from stub, got nil")
	}
	// Second call must not see the busy error — the mutex should be released.
	if _, err := a.SelectDirectory("second"); err == nil {
		t.Error("second call: expected error from stub, got nil")
	} else if strings.Contains(err.Error(), "already open") {
		t.Errorf("second call: mutex not released after first errored; got busy error %q", err.Error())
	}
}

// The catalogs belong to the account the key names. Clearing them only on a
// successful Test Connection left the coretypes and software of account A on
// screen next to the projects of account B, with nothing to say which was which.
func TestUpdateConfig_ClearsCatalogCacheWhenTheAPIKeyChanges(t *testing.T) {
	for _, tt := range []struct {
		name       string
		newKey     string
		wantCached bool
	}{
		{"a different key", "key-b", false},
		{"the same key", "key-a", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			app := appWithSettings(t, config.Config{APIKey: "key-a"})
			app.cachedCoreTypes = []CoreTypeDTO{{Code: "emerald"}}
			app.cachedAnalyses = []AnalysisCodeDTO{{Code: "user_included"}}

			if err := app.UpdateConfig(ConfigDTO{APIKey: tt.newKey, TarWorkers: 1, UploadWorkers: 1, JobWorkers: 1}); err != nil {
				t.Fatalf("UpdateConfig: %v", err)
			}

			app.catalogCacheMu.RLock()
			defer app.catalogCacheMu.RUnlock()
			gotCached := len(app.cachedCoreTypes) > 0 || len(app.cachedAnalyses) > 0
			if gotCached != tt.wantCached {
				t.Errorf("catalogs cached = %v, want %v (coreTypes=%v analyses=%v)",
					gotCached, tt.wantCached, app.cachedCoreTypes, app.cachedAnalyses)
			}
		})
	}
}

// A config file holds neither the API key nor the proxy password, so loading one
// leaves the session's as they are.
func TestLoadConfigFromPath_KeepsTheAPIKeyAndTheProxyPassword(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.csv")
	if err := os.WriteFile(path, []byte("key,value\napi_base_url,https://not-a-platform.invalid\nproxy_host,from-the-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	app := appWithSettings(t, config.Config{APIKey: "session-key", ProxyHost: "from-the-session", ProxyPassword: "session-password"})
	if err := app.LoadConfigFromPath(path); err != nil {
		t.Fatal(err)
	}
	if cfg := app.settings(); cfg.ProxyHost != "from-the-file" || cfg.APIKey != "session-key" || cfg.ProxyPassword != "session-password" {
		t.Errorf("after the load: proxy host %q, API key %q, proxy password %q; want the file's host and the session's key and password",
			cfg.ProxyHost, cfg.APIKey, cfg.ProxyPassword)
	}
}

// A run is built from this configuration, and a worker count below one panics
// or stalls its pipeline, so UpdateConfig refuses one with the CLI's check and
// keeps the count it had.
func TestUpdateConfig_RefusesWorkerCountsBelowOne(t *testing.T) {
	for _, n := range []int{0, -1} {
		app := appWithSettings(t, config.Config{TarWorkers: 4, UploadWorkers: 4, JobWorkers: 4})
		err := app.UpdateConfig(ConfigDTO{TarWorkers: 4, UploadWorkers: n, JobWorkers: 4})
		want := "upload_workers must be at least 1 (got " + strconv.Itoa(n) + ")"
		if err == nil || err.Error() != want || app.settings().UploadWorkers != 4 {
			t.Errorf("UpdateConfig(upload_workers %d) = %v with the count now %d, want %q and 4 kept",
				n, err, app.settings().UploadWorkers, want)
		}
	}
}

// appWithSettings is an App whose engine holds these settings.
func appWithSettings(t *testing.T, cfg config.Config) *App {
	t.Helper()
	eng, err := core.NewEngine(nil)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	eng.ChangeConfig(func(c *config.Config) { *c = cfg })
	return &App{engine: eng}
}

// Leaving a PUR field saves the settings, and a click on Start Pipeline does
// both at once. The run gets the settings as they were or as they became, never
// some of each, and so does everything else that reads them.
func TestARunStartsWithOneSetOfSettings(t *testing.T) {
	setIsolatedUserConfigEnv(t)
	// The engine's own connection settings stay, so that its client is theirs
	// and a run may start.
	eng, err := core.NewEngine(nil)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	eng.ChangeConfig(func(c *config.Config) {
		c.TarWorkers, c.UploadWorkers, c.JobWorkers, c.ExcludePatterns = 1, 1, 1, []string{"1"}
	})
	app := &App{engine: eng}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for n := 1; n <= 500; n++ {
			dto := app.GetConfig()
			dto.TarWorkers, dto.UploadWorkers, dto.JobWorkers, dto.ExcludePatterns = n, n, n, strconv.Itoa(n)
			if err := app.UpdateConfig(dto); err != nil {
				t.Errorf("UpdateConfig: %v", err)
				return
			}
		}
	}()
	for updating := true; updating; {
		select {
		case <-done:
			updating = false
		default:
		}
		cfg, err := app.runConfig(nil) // what both kinds of run start from
		if err != nil {
			t.Fatalf("runConfig: %v", err)
		}
		dto := app.GetConfig()
		for _, got := range []struct {
			tar, upload, job int
			exclude          string
		}{
			{cfg.TarWorkers, cfg.UploadWorkers, cfg.JobWorkers, strings.Join(cfg.ExcludePatterns, ",")},
			{dto.TarWorkers, dto.UploadWorkers, dto.JobWorkers, dto.ExcludePatterns},
		} {
			if got.upload != got.tar || got.job != got.tar || got.exclude != strconv.Itoa(got.tar) {
				t.Fatalf("read %+v: parts of different updates", got)
			}
		}
	}
}
