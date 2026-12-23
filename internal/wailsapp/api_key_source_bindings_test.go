package wailsapp

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/config"
)

func TestCredentialSourceEnvironmentIsNotSaved(t *testing.T) {
	setIsolatedUserConfigEnv(t)
	t.Setenv("RESCALE_API_KEY", "env-key")

	apiKey, source := resolveGUIAPIKeySource()
	if apiKey != "env-key" || source != "environment" {
		t.Fatalf("expected environment source, got (%q, %q)", apiKey, source)
	}

	app := appWithSettings(t, config.Config{APIKey: apiKey})
	dto := app.GetCredentialSource()
	if dto.Source != "environment" {
		t.Fatalf("expected credential source environment, got %q", dto.Source)
	}
	if dto.HasSavedToken {
		t.Fatal("environment-sourced API key should not imply a saved token")
	}
	if _, err := os.Stat(config.GetDefaultTokenPath()); !os.IsNotExist(err) {
		t.Fatalf("environment source created token file unexpectedly: %v", err)
	}
}

func TestClearSavedAPIKeyFallsBackToEnvironment(t *testing.T) {
	setIsolatedUserConfigEnv(t)
	t.Setenv("RESCALE_API_KEY", "env-key")

	tokenPath := config.GetDefaultTokenPath()
	if err := config.WriteTokenFile(tokenPath, "saved-key"); err != nil {
		t.Fatalf("WriteTokenFile: %v", err)
	}

	app := appWithSettings(t, config.Config{APIKey: "saved-key"})
	result, err := app.ClearSavedAPIKey()
	if err != nil {
		t.Fatalf("ClearSavedAPIKey: %v", err)
	}
	if !result.Removed {
		t.Fatal("expected saved token removal")
	}
	if key := app.settings().APIKey; key != "env-key" {
		t.Fatalf("expected config to fall back to env key, got %q", key)
	}
	if result.CredentialSource.Source != "environment" {
		t.Fatalf("expected environment source after clear, got %q", result.CredentialSource.Source)
	}
	if _, err := os.Stat(tokenPath); !os.IsNotExist(err) {
		t.Fatalf("expected token file to be removed, stat err: %v", err)
	}
}

// The settings changed after "Clear saved API key" reach the runs, as the ones
// changed before it do: the clearing rebuilds the engine's API client, and
// leaves the app and the engine with the same settings.
func TestSettingsReachRunsAfterClearingTheSavedKey(t *testing.T) {
	setIsolatedUserConfigEnv(t)
	t.Setenv("RESCALE_API_KEY", "env-key")
	if err := config.WriteTokenFile(config.GetDefaultTokenPath(), "saved-key"); err != nil {
		t.Fatal(err)
	}
	// The new client asks the platform for the user's profile. A proxy on this
	// machine that refuses every request keeps that one from leaving it.
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer proxy.Close()
	app := appWithSettings(t, config.Config{APIKey: "saved-key", APIBaseURL: "https://platform.rescale.com",
		ProxyMode: "basic", ProxyHost: "127.0.0.1", ProxyPort: proxy.Listener.Addr().(*net.TCPAddr).Port,
		TarWorkers: 4, UploadWorkers: 4, JobWorkers: 4})

	if _, err := app.ClearSavedAPIKey(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); app.engine.API().GetConfig().APIKey != "env-key"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the engine's API client does not use the key from the environment")
		}
	}
	dto := app.GetConfig()
	dto.TarWorkers = 7
	if err := app.UpdateConfig(dto); err != nil {
		t.Fatal(err)
	}
	cfg, err := app.runConfig(nil)
	if err != nil || cfg.TarWorkers != 7 || cfg.APIKey != "env-key" {
		t.Errorf("a run would use %d tar workers and key %q (%v), want 7 and the environment's", cfg.TarWorkers, cfg.APIKey, err)
	}
}

// Clearing the saved key removes every token file the app reads: the current one
// and that of an earlier version.
func TestClearSavedAPIKeyRemovesEveryTokenFile(t *testing.T) {
	setIsolatedUserConfigEnv(t)
	t.Setenv("RESCALE_API_KEY", "")
	current := config.GetDefaultTokenPath()
	earlier := filepath.Join(os.Getenv("HOME"), ".config", "rescale-int", "token")
	if runtime.GOOS == "windows" {
		earlier = filepath.Join(os.Getenv("APPDATA"), "Rescale", "Interlink", "token")
	}
	for _, path := range []string{current, earlier} {
		if err := config.WriteTokenFile(path, "FAKE-key"); err != nil {
			t.Fatal(err)
		}
	}
	app := appWithSettings(t, config.Config{APIKey: "FAKE-key"})

	result, err := app.ClearSavedAPIKey()

	if err != nil || !result.Removed || result.CredentialSource.HasSavedToken || app.settings().APIKey != "" {
		t.Errorf("ClearSavedAPIKey gave %+v, %v and settings with the key %q; want it removed and none in use", result, err, app.settings().APIKey)
	}
	for _, path := range []string{current, earlier} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s is still there (%v)", path, err)
		}
	}
}

// A save of settings without a key fails when the token file cannot be removed.
func TestSaveConfigFailsWhenTheTokenFileCannotBeRemoved(t *testing.T) {
	setIsolatedUserConfigEnv(t)
	// A folder with something in it, which cannot be removed as a file is.
	if err := os.MkdirAll(filepath.Join(config.GetDefaultTokenPath(), "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	app := appWithSettings(t, config.Config{})

	if err := app.SaveConfig(); err == nil || !strings.Contains(err.Error(), "failed to remove the saved API key") {
		t.Errorf("SaveConfig returned %v, want it to say that the key was not removed", err)
	}
}

func TestCredentialSourceWarning_NotShownOnNonWindows(t *testing.T) {
	setIsolatedUserConfigEnv(t)
	t.Setenv("RESCALE_API_KEY", "env-key")

	app := appWithSettings(t, config.Config{APIKey: "env-key"})
	dto := app.GetCredentialSource()

	if runtime.GOOS == "windows" {
		if !strings.Contains(dto.Warning, "Windows") {
			t.Fatalf("on Windows, expected Windows-specific env-var warning, got %q", dto.Warning)
		}
		return
	}

	if strings.Contains(dto.Warning, "Windows") {
		t.Fatalf("on %s, did not expect Windows-specific warning, got %q", runtime.GOOS, dto.Warning)
	}
}

// setIsolatedUserConfigEnv points every per-user config root at a fresh temp
// directory, and returns it. Every test that touches config/token/template
// paths needs this, or it reads and writes the developer's real home.
func setIsolatedUserConfigEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)        // Unix home — drives config/token paths
	t.Setenv("USERPROFILE", home) // Windows
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	return home
}
