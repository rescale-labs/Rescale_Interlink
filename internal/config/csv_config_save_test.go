package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// saveAndLoad saves cfg to path and returns what loading path gives back.
func saveAndLoad(t *testing.T, cfg *Config, path string) *Config {
	t.Helper()
	if err := SaveConfigCSV(cfg, path); err != nil {
		t.Fatalf("SaveConfigCSV: %v", err)
	}
	loaded, err := LoadConfigCSV(path)
	if err != nil {
		t.Fatalf("LoadConfigCSV: %v", err)
	}
	return loaded
}

// The app's region selector changes APIBaseURL alone and keeps the TenantURL
// it loaded; the region it saves is the one the next start loads.
func TestSaveConfigCSVSecondRegionSurvivesReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.csv")
	loaded := saveAndLoad(t, &Config{ProxyMode: "no-proxy", APIBaseURL: "https://platform.rescale.com"}, path)

	loaded.APIBaseURL = "https://eu.rescale.com"
	again := saveAndLoad(t, loaded, path)
	if again.APIBaseURL != "https://eu.rescale.com" || again.TenantURL != "https://eu.rescale.com" {
		t.Errorf("after choosing the second region, the load gives api_base_url %q and tenant_url %q, want both %q",
			again.APIBaseURL, again.TenantURL, "https://eu.rescale.com")
	}
}

// A config that names its platform through the older tenant_url alone keeps it.
func TestSaveConfigCSVTenantURLAloneSurvivesReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.csv")
	loaded := saveAndLoad(t, &Config{ProxyMode: "no-proxy", TenantURL: "https://kr.rescale.com"}, path)
	if loaded.APIBaseURL != "https://kr.rescale.com" || loaded.TenantURL != "https://kr.rescale.com" {
		t.Errorf("the load gives api_base_url %q and tenant_url %q, want both %q",
			loaded.APIBaseURL, loaded.TenantURL, "https://kr.rescale.com")
	}
}

// fullConfig sets every field config.csv holds to a value other than its default.
func fullConfig() *Config {
	return &Config{
		TarWorkers: 2, UploadWorkers: 3, JobWorkers: 5,
		ProxyMode: "basic", ProxyHost: "proxy.example.com", ProxyPort: 3128, ProxyUser: "example-user",
		NoProxy: "localhost,.example.com", ProxyWarmup: true,
		APIBaseURL: "https://eu.rescale.com", TenantURL: "https://eu.rescale.com",
		ExcludePatterns: []string{"*.log", "*.tmp"}, FlattenTar: true,
		RunSubpath: "Simcodes/Powerflow", ValidationPattern: "*.avg.fnc", TarCompression: "gzip",
		MaxRetries: 0, SortField: "size", SortAscending: false, DetailedLogging: true,
		OrgCode: "EXAMPLEORG", FlattenJobDownload: true,
	}
}

func TestSaveConfigCSVRoundTripsEveryField(t *testing.T) {
	if got := saveAndLoad(t, fullConfig(), filepath.Join(t.TempDir(), "config.csv")); !reflect.DeepEqual(got, fullConfig()) {
		t.Errorf("after a save and a load:\n got %+v\nwant %+v", got, fullConfig())
	}
}

// A save that cannot finish returns its error and leaves the earlier file as
// it was, so the next start does not load an empty file as the defaults.
func TestSaveConfigCSVFailedSaveKeepsEarlierFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.csv")
	if err := SaveConfigCSV(fullConfig(), path); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// A folder where the save stages its file makes the save fail.
	if err := os.Mkdir(path+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := SaveConfigCSV(&Config{ProxyMode: "no-proxy"}, path); err == nil {
		t.Error("the save reported success")
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(after, before) {
		t.Errorf("the failed save left the file holding:\n%s", after)
	}
}

// A config.csv that is a link stays a link, and the file it names is written
// with the mode it had.
func TestSaveConfigCSVWritesThroughLink(t *testing.T) {
	target := filepath.Join(t.TempDir(), "shared.csv")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "config.csv")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot make a symbolic link here: %v", err)
	}
	if err := SaveConfigCSV(fullConfig(), link); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("config.csv is no longer a link (%v)", err)
	}
	if after, err := os.Stat(target); err != nil {
		t.Error(err)
	} else if after.Mode().Perm() != before.Mode().Perm() {
		t.Errorf("the linked file's mode is %v, want %v", after.Mode().Perm(), before.Mode().Perm())
	}
	if got, err := LoadConfigCSV(target); err != nil || !reflect.DeepEqual(got, fullConfig()) {
		t.Errorf("the linked file loads as %+v (%v), want the saved config", got, err)
	}
}

// A config.csv made read-only is refused, saying what to do, and kept as it is.
func TestSaveConfigCSVRefusesAReadOnlyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.csv")
	if err := SaveConfigCSV(fullConfig(), path); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })

	err = SaveConfigCSV(&Config{ProxyMode: "no-proxy"}, path)

	if !errors.Is(err, ErrReadOnlyFile) || !strings.Contains(err.Error(), "is read-only; make it writable") {
		t.Errorf("the save returned %v, want a refusal saying the file is read-only", err)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(after, before) {
		t.Errorf("the refused save left the file holding:\n%s", after)
	}
}

// An existing config.csv keeps the mode it had, whatever the umask.
func TestSaveConfigCSVKeepsAnExistingFilesMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows files have no group and other bits to keep")
	}
	path := filepath.Join(t.TempDir(), "config.csv")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o664); err != nil {
		t.Fatal(err)
	}
	if err := SaveConfigCSV(fullConfig(), path); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o664 {
		t.Errorf("after the save the file's mode is %v (%v), want -rw-rw-r--", info.Mode().Perm(), err)
	}
}

// Saves under way together each succeed, and the file is one of them, whole.
func TestSaveConfigCSVSavesTogetherAllSucceed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.csv")
	errs := make(chan error, 16)
	for range cap(errs) {
		go func() { errs <- SaveConfigCSV(fullConfig(), path) }()
	}
	for range cap(errs) {
		if err := <-errs; err != nil {
			t.Errorf("a save failed: %v", err)
		}
	}
	if got, err := LoadConfigCSV(path); err != nil || !reflect.DeepEqual(got, saveAndLoad(t, fullConfig(), filepath.Join(t.TempDir(), "alone.csv"))) {
		t.Errorf("the file the saves left does not load as the config saved alone: %v", err)
	}
}
