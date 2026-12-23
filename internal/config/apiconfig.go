// Package config provides configuration management for Rescale Interlink.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"gopkg.in/ini.v1"
)

// APIConfig is what Interlink still reads from the apiconfig file of an older
// version: the API key it kept there. Prefer ResolveAPIKey() for the key: this
// file is only one of its sources. LoadCompatProfile reads the same file for
// compat mode's profiles.
//
// Config file location:
//   - Windows: %APPDATA%\Rescale\Interlink\apiconfig
//   - Unix: ~/.config/rescale/apiconfig
//
// INI format:
//
//	[rescale]
//	api_key = <key>
type APIConfig struct {
	APIKey string
}

// NotificationConfig contains settings for desktop notifications.
type NotificationConfig struct {
	// Enabled indicates whether notifications are shown.
	// Default: true
	Enabled bool `ini:"enabled"`

	// ShowDownloadComplete shows a notification when a download completes.
	// Default: true
	ShowDownloadComplete bool `ini:"show_download_complete"`

	// ShowDownloadFailed shows a notification when a download fails.
	// Default: true
	ShowDownloadFailed bool `ini:"show_download_failed"`
}

// DefaultAPIConfigPath returns the default path for the apiconfig file.
// - Windows: %APPDATA%\Rescale\Interlink\apiconfig (standard Windows location)
// - Unix: ~/.config/rescale/apiconfig (XDG standard)
func DefaultAPIConfigPath() (string, error) {
	var configDir string

	if runtime.GOOS == "windows" {
		// This is C:\Users\<user>\AppData\Roaming\Rescale\Interlink
		appData := os.Getenv("APPDATA")
		if appData == "" {
			// Fallback to USERPROFILE if APPDATA not set (unusual)
			userProfile := os.Getenv("USERPROFILE")
			if userProfile == "" {
				return "", errors.New("neither APPDATA nor USERPROFILE environment variable set")
			}
			appData = filepath.Join(userProfile, "AppData", "Roaming")
		}
		configDir = filepath.Join(appData, "Rescale", "Interlink")
	} else {
		// On Unix, use ~/.config/rescale (XDG standard)
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("failed to get home directory: %w", err)
		}
		configDir = filepath.Join(home, ".config", "rescale")
	}

	return filepath.Join(configDir, "apiconfig"), nil
}

// APIConfigPathForUser returns the apiconfig path for a specific user profile directory.
// - Windows: <userProfileDir>\AppData\Roaming\Rescale\Interlink\apiconfig
// - Unix: <userProfileDir>/.config/rescale/apiconfig
func APIConfigPathForUser(userProfileDir string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(userProfileDir, "AppData", "Roaming", "Rescale", "Interlink", "apiconfig")
	}
	return filepath.Join(userProfileDir, ".config", "rescale", "apiconfig")
}

// LoadAPIConfig loads configuration from an INI file.
// If the file doesn't exist, returns an empty config and no error.
// If the file exists but is invalid, returns an error.
func LoadAPIConfig(path string) (*APIConfig, error) {
	cfg := &APIConfig{}

	// If no path provided, use default
	if path == "" {
		var err error
		path, err = DefaultAPIConfigPath()
		if err != nil {
			return cfg, nil // Return an empty config if we can't determine path
		}
	}

	// Check if file exists
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return cfg, nil // Return an empty config if the file doesn't exist
	}

	// Load INI file
	iniFile, err := ini.Load(path)
	if err != nil {
		return nil, fmt.Errorf("failed to load apiconfig: %w", err)
	}

	cfg.APIKey = iniFile.Section("rescale").Key("api_key").String()
	return cfg, nil
}

// LoadCompatProfile reads API credentials from an INI config file's named profile section.
// This supports rescale-cli's --profile flag and multi-profile apiconfig files.
//
// Config file resolution: configPath > RESCALE_CONFIG_FILE env > DefaultAPIConfigPath()
// Returns ("", "", nil) if the file doesn't exist (not an error if simply absent).
// Returns an error if the file exists but the named section is missing.
func LoadCompatProfile(configPath, profileName string) (apiKey, baseURL string, err error) {
	if configPath == "" {
		configPath = os.Getenv("RESCALE_CONFIG_FILE")
	}
	if configPath == "" {
		var pathErr error
		configPath, pathErr = DefaultAPIConfigPath()
		if pathErr != nil {
			return "", "", nil
		}
	}

	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		return "", "", nil
	}

	iniFile, err := ini.Load(configPath)
	if err != nil {
		return "", "", fmt.Errorf("failed to load config file %s: %w", configPath, err)
	}

	section, err := iniFile.GetSection(profileName)
	if err != nil {
		return "", "", fmt.Errorf("profile section [%s] not found in %s", profileName, configPath)
	}

	// Try CLI key name first, fall back to INT key name
	apiKey = section.Key("apikey").String()
	if apiKey == "" {
		apiKey = section.Key("api_key").String()
	}

	// Try CLI URL key first, fall back to INT URL key
	baseURL = section.Key("apibaseurl").String()
	if baseURL == "" {
		baseURL = section.Key("platform_url").String()
	}

	return apiKey, baseURL, nil
}
