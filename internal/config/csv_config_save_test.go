package config

import (
	"path/filepath"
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
