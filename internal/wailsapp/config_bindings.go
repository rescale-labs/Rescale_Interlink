// Package wailsapp provides configuration-related Wails bindings.
package wailsapp

import (
	"context"
	"fmt"
	goruntime "runtime"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cli"
	"github.com/rescale/rescale-int/internal/cloud"
	"github.com/rescale/rescale-int/internal/config"
	intfips "github.com/rescale/rescale-int/internal/fips"
	"github.com/rescale/rescale-int/internal/pur/pipeline"
	"github.com/rescale/rescale-int/internal/reporting"
)

// AppInfoDTO contains application version, FIPS, and platform information.
//
// OS and SessionScopedDaemon describe the runtime's auto-download lifecycle:
// on macOS and Linux the daemon is a detached subprocess scoped to the user's
// login session (dies on logout/reboot, not on GUI close). The frontend uses
// SessionScopedDaemon to render an informational banner on non-Windows.
type AppInfoDTO struct {
	Version             string           `json:"version"`
	BuildTime           string           `json:"buildTime"`
	FIPSEnabled         bool             `json:"fipsEnabled"`
	FIPSStatus          string           `json:"fipsStatus"`
	OS                  string           `json:"os"`
	SessionScopedDaemon bool             `json:"sessionScopedDaemon"`
	NTLMProxySupported  bool             `json:"ntlmProxySupported"`
	VersionCheck        *VersionCheckDTO `json:"versionCheck,omitempty"`
}

// GetAppInfo returns version, build time, FIPS status, and platform info.
func (a *App) GetAppInfo() AppInfoDTO {
	// The frontend calls this as it starts. build/linux/verify-appimage.sh waits
	// for this exact message to know the page loaded and its scripts ran.
	wailsLogger.Debug().Msg("Frontend requested app info")
	info := AppInfoDTO{
		Version:             cli.Version,
		BuildTime:           cli.BuildTime,
		FIPSEnabled:         intfips.Enabled,
		FIPSStatus:          cli.FIPSStatus(),
		OS:                  goruntime.GOOS,
		SessionScopedDaemon: goruntime.GOOS == "darwin" || goruntime.GOOS == "linux",
		NTLMProxySupported:  config.NTLMProxySupported(),
	}

	// Include cached version check if available and not expired
	versionCheckCache.mu.RLock()
	if versionCheckCache.cacheValid {
		cacheTTL := successCacheDuration
		if versionCheckCache.result.Error != "" {
			cacheTTL = errorCacheDuration
		}
		if time.Since(versionCheckCache.lastCheck) < cacheTTL {
			result := versionCheckCache.result
			info.VersionCheck = &result
		}
	}
	versionCheckCache.mu.RUnlock()

	return info
}

// ConfigDTO is the JSON-safe configuration structure.
type ConfigDTO struct {
	APIBaseURL         string `json:"apiBaseUrl"`
	TenantURL          string `json:"tenantUrl"`
	APIKey             string `json:"apiKey"`
	ProxyMode          string `json:"proxyMode"`
	ProxyHost          string `json:"proxyHost"`
	ProxyPort          int    `json:"proxyPort"`
	ProxyUser          string `json:"proxyUser"`
	ProxyPassword      string `json:"proxyPassword"`
	NoProxy            string `json:"noProxy"`
	ProxyWarmup        bool   `json:"proxyWarmup"`
	TarWorkers         int    `json:"tarWorkers"`
	UploadWorkers      int    `json:"uploadWorkers"`
	JobWorkers         int    `json:"jobWorkers"`
	ExcludePatterns    string `json:"excludePatterns"`
	IncludePatterns    string `json:"includePatterns"`
	FlattenTar         bool   `json:"flattenTar"`
	TarCompression     string `json:"tarCompression"`
	ValidationPattern  string `json:"validationPattern"`
	RunSubpath         string `json:"runSubpath"`
	MaxRetries         int    `json:"maxRetries"`
	DetailedLogging    bool   `json:"detailedLogging"`
	FlattenJobDownload bool   `json:"flattenJobDownload"`
}

// GetConfig returns the current configuration.
func (a *App) GetConfig() ConfigDTO {
	cfg := a.settings()
	if cfg == nil {
		return ConfigDTO{}
	}
	// Normalize legacy "gz" to "gzip" for consistent frontend display
	compression := cfg.TarCompression
	if compression == "gz" {
		compression = "gzip"
	}
	return ConfigDTO{
		APIBaseURL:         cfg.APIBaseURL,
		TenantURL:          cfg.TenantURL,
		APIKey:             cfg.APIKey,
		ProxyMode:          cfg.ProxyMode,
		ProxyHost:          cfg.ProxyHost,
		ProxyPort:          cfg.ProxyPort,
		ProxyUser:          cfg.ProxyUser,
		ProxyPassword:      cfg.ProxyPassword,
		NoProxy:            cfg.NoProxy,
		ProxyWarmup:        cfg.ProxyWarmup,
		TarWorkers:         cfg.TarWorkers,
		UploadWorkers:      cfg.UploadWorkers,
		JobWorkers:         cfg.JobWorkers,
		ExcludePatterns:    strings.Join(cfg.ExcludePatterns, ","),
		IncludePatterns:    strings.Join(cfg.IncludePatterns, ","),
		FlattenTar:         cfg.FlattenTar,
		TarCompression:     compression,
		ValidationPattern:  cfg.ValidationPattern,
		RunSubpath:         cfg.RunSubpath,
		MaxRetries:         cfg.MaxRetries,
		DetailedLogging:    cfg.DetailedLogging,
		FlattenJobDownload: cfg.FlattenJobDownload,
	}
}

// UpdateConfig applies a complete configuration update.
func (a *App) UpdateConfig(cfg ConfigDTO) error {
	wailsLogger.Info().Msg("UpdateConfig: ENTER")
	if a.engine == nil {
		wailsLogger.Warn().Msg("UpdateConfig: no engine, returning")
		return nil
	}
	if err := config.ValidateProxyModeForBuild(cfg.ProxyMode); err != nil {
		wailsLogger.Warn().Err(err).Str("proxy_mode", cfg.ProxyMode).Msg("UpdateConfig: unsupported proxy mode")
		return err
	}
	if err := pipeline.ValidateWorkerCounts(&config.Config{
		TarWorkers: cfg.TarWorkers, UploadWorkers: cfg.UploadWorkers, JobWorkers: cfg.JobWorkers,
	}); err != nil {
		return err
	}

	a.changeConfig(func(c *config.Config) {
		c.APIBaseURL = cfg.APIBaseURL
		c.TenantURL = cfg.TenantURL
		c.APIKey = cfg.APIKey
		c.ProxyMode = cfg.ProxyMode
		c.ProxyHost = cfg.ProxyHost
		c.ProxyPort = cfg.ProxyPort
		c.ProxyUser = cfg.ProxyUser
		c.ProxyPassword = cfg.ProxyPassword
		c.NoProxy = cfg.NoProxy
		c.ProxyWarmup = cfg.ProxyWarmup
		c.TarWorkers = cfg.TarWorkers
		c.UploadWorkers = cfg.UploadWorkers
		c.JobWorkers = cfg.JobWorkers
		if cfg.ExcludePatterns != "" {
			c.ExcludePatterns = strings.Split(cfg.ExcludePatterns, ",")
		} else {
			c.ExcludePatterns = nil
		}
		if cfg.IncludePatterns != "" {
			c.IncludePatterns = strings.Split(cfg.IncludePatterns, ",")
		} else {
			c.IncludePatterns = nil
		}
		c.FlattenTar = cfg.FlattenTar
		c.TarCompression = cfg.TarCompression
		c.ValidationPattern = cfg.ValidationPattern
		c.RunSubpath = cfg.RunSubpath
		c.MaxRetries = cfg.MaxRetries
		c.DetailedLogging = cfg.DetailedLogging
		c.FlattenJobDownload = cfg.FlattenJobDownload

		// tenant_url is a legacy alias — keep in sync (both directions)
		if c.TenantURL == "" && c.APIBaseURL != "" {
			c.TenantURL = c.APIBaseURL
		}
		if c.APIBaseURL == "" && c.TenantURL != "" {
			c.APIBaseURL = c.TenantURL
		}
	})

	// Update timing system when DetailedLogging changes
	cloud.SetDetailedLogging(cfg.DetailedLogging)

	wailsLogger.Info().Msg("UpdateConfig: EXIT")
	return nil
}

// SaveConfig saves to the default location.
// The API key is saved separately from config.csv for security (0600 permissions on token file).
func (a *App) SaveConfig() error {
	cfg := a.settings()
	if cfg == nil {
		return nil
	}

	// Save config.csv (everything except api_key and proxy_password for security)
	configPath := config.GetDefaultConfigPath()
	a.logInfo("config", fmt.Sprintf("Saving config to %s", configPath))
	if err := config.SaveConfigCSV(cfg, configPath); err != nil {
		a.logError("config", fmt.Sprintf("Failed to save config.csv: %v", err))
		return err
	}

	// Save API key to token file so it persists across restarts
	if cfg.APIKey != "" {
		tokenPath := config.GetDefaultTokenPath()
		a.logDebug("config", fmt.Sprintf("Saving API key to token file %s", tokenPath))
		if err := config.WriteTokenFile(tokenPath, cfg.APIKey); err != nil {
			a.logError("config", fmt.Sprintf("Failed to save token file: %v", err))
			return fmt.Errorf("failed to save API key: %w", err)
		}
		a.logInfo("config", "API key saved successfully")
	} else {
		// User cleared the API key — remove persisted token file
		removed, err := removeSavedAPIKeyTokenFiles()
		if err != nil {
			a.logError("config", fmt.Sprintf("Failed to remove token file: %v", err))
			return fmt.Errorf("failed to remove the saved API key: %w", err)
		}
		if removed > 0 {
			a.logInfo("config", "API key cleared, token file removed")
		}
	}

	a.logInfo("config", "Config saved successfully")
	return nil
}

// SetFlattenJobDownload saves the File Browser's Input/Output split option on
// its own, as the Setup tab's checkbox changes. config.csv takes that one value;
// the tab's other unsaved edits stay unsaved, and the token file is left alone.
func (a *App) SetFlattenJobDownload(enabled bool) error {
	path := config.GetDefaultConfigPath()
	saved, err := config.LoadConfigCSV(path)
	if err != nil {
		return err
	}
	saved.FlattenJobDownload = enabled
	if err := config.SaveConfigCSV(saved, path); err != nil {
		return err
	}
	if a.engine != nil {
		a.changeConfig(func(cfg *config.Config) { cfg.FlattenJobDownload = enabled })
	}
	return nil
}

// SaveConfigAs saves to a user-specified location (export).
func (a *App) SaveConfigAs(path string) error {
	cfg := a.settings()
	if cfg == nil {
		return nil
	}
	if path == "" {
		return nil
	}
	return config.SaveConfigCSV(cfg, path)
}

// GetDefaultConfigPath returns the default config file location.
func (a *App) GetDefaultConfigPath() string {
	return config.GetDefaultConfigPath()
}

// LoadConfigFromPath loads configuration from a specific path. The API key and
// the proxy password stay as they are: a config file holds neither.
func (a *App) LoadConfigFromPath(path string) error {
	if a.engine == nil {
		return ErrNoEngine
	}
	loaded, err := config.LoadConfigCSV(path)
	if err != nil {
		return err
	}
	a.changeConfig(func(cfg *config.Config) {
		loaded.APIKey, loaded.ProxyPassword = cfg.APIKey, cfg.ProxyPassword
		*cfg = *loaded
	})
	return nil
}

// ConnectionResultDTO contains the result of a connection test.
type ConnectionResultDTO struct {
	Success       bool   `json:"success"`
	Email         string `json:"email,omitempty"`
	FullName      string `json:"fullName,omitempty"`
	WorkspaceID   string `json:"workspaceId,omitempty"`
	WorkspaceName string `json:"workspaceName,omitempty"`
	Error         string `json:"error,omitempty"`
}

// testConnectionMu prevents concurrent TestConnection calls
var testConnectionMu sync.Mutex
var testConnectionInProgress bool

// TestConnection tests API connectivity with a guaranteed 7-second timeout.
// Uses goroutine with hard select/time.After to guarantee return even if the
// underlying HTTP request hangs. Prevents concurrent calls which cause UI confusion.
func (a *App) TestConnection() ConnectionResultDTO {
	a.logInfo("connection", "Testing API connection...")

	// Prevent concurrent calls
	testConnectionMu.Lock()
	if testConnectionInProgress {
		testConnectionMu.Unlock()
		a.logWarn("connection", "Connection test already in progress")
		return ConnectionResultDTO{
			Success: false,
			Error:   "Connection test already in progress",
		}
	}
	testConnectionInProgress = true
	testConnectionMu.Unlock()

	// Ensure we clear the flag when done
	defer func() {
		testConnectionMu.Lock()
		testConnectionInProgress = false
		testConnectionMu.Unlock()
	}()

	// Quick validation checks - these don't block, do them first
	cfg := a.settings()
	if cfg == nil {
		a.logError("connection", "No configuration loaded")
		return ConnectionResultDTO{
			Success: false,
			Error:   "No configuration loaded",
		}
	}

	if cfg.APIKey == "" {
		a.logWarn("connection", "API key is empty")
		return ConnectionResultDTO{
			Success: false,
			Error:   "API key is empty - please enter an API key",
		}
	}

	a.logDebug("connection", "Testing API connection...")

	cfg.ProxyWarmup = false // CRITICAL: Disable proxy warmup for connection test to avoid blocking

	// Channel to receive result from worker goroutine
	resultChan := make(chan ConnectionResultDTO, 1)

	// Run all potentially blocking work in a goroutine
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()

		apiClient, err := api.NewClient(cfg)
		if err != nil {
			resultChan <- ConnectionResultDTO{
				Success: false,
				// It quotes the configured URL, which can be a pasted signed link.
				Error: "Failed to create API client: " + reporting.RedactSecrets(err.Error()),
			}
			return
		}

		profile, err := apiClient.GetUserProfile(ctx)
		if err != nil {
			errMsg := err.Error()
			if ctx.Err() == context.DeadlineExceeded {
				errMsg = "Connection timed out - check your network and API key"
			} else if strings.Contains(errMsg, "401") || strings.Contains(errMsg, "Unauthorized") || strings.Contains(errMsg, "Invalid token") {
				errMsg = "Invalid API key - please check your API key"
			}
			resultChan <- ConnectionResultDTO{
				Success: false,
				Error:   errMsg,
			}
			return
		}

		resultChan <- ConnectionResultDTO{
			Success:       true,
			Email:         profile.Email,
			FullName:      profile.FullName,
			WorkspaceID:   profile.Workspace.ID,
			WorkspaceName: profile.Workspace.Name,
		}
	}()

	// CRITICAL: Hard timeout guarantee - function WILL return within 7 seconds
	select {
	case result := <-resultChan:
		if result.Success {
			a.logInfo("connection", fmt.Sprintf("Connected successfully - %s (%s)", result.Email, result.WorkspaceName))
			// Clear catalog cache when connection succeeds - user may have switched accounts
			a.clearCatalogCache()
		} else {
			a.logError("connection", fmt.Sprintf("Connection failed: %s", result.Error))
		}
		return result
	case <-time.After(7 * time.Second):
		a.logError("connection", "Connection timed out after 7 seconds")
		return ConnectionResultDTO{
			Success: false,
			Error:   "Connection timed out after 7 seconds",
		}
	}
}

// dialogMu serializes all native file/folder dialog calls so we never invoke
// two GTK dialog runs concurrently. Wails's Linux dialog path uses a shared
// unbuffered result channel that deadlocks under overlap. This also lets
// the GVFS / WebKit stack finish one dialog's teardown before the next
// starts. Frontend button-gating is best-effort UX; this is the correctness
// layer.
var dialogMu sync.Mutex

const (
	dialogBusyMessage = "a file dialog is already open"
	appNotReadyError  = "application not ready"
)

// Runtime indirection for tests. Production code uses the real Wails runtime;
// tests swap these to stubs that panic or return fixed values to verify the
// wrapper's mutex, recovery, and error-handling contract.
var (
	openDirectoryDialog     = runtime.OpenDirectoryDialog
	openFileDialog          = runtime.OpenFileDialog
	openMultipleFilesDialog = runtime.OpenMultipleFilesDialog
	saveFileDialog          = runtime.SaveFileDialog
)

// dialogPathLogged ensures we log the selected dialog path (portal or
// GTK fallback) once per binding, not per invocation. Useful for field
// debugging without flooding the logs.
var dialogPathLogged sync.Map

func logDialogPathOnce(binding, result string, fallback bool) {
	if _, loaded := dialogPathLogged.LoadOrStore(binding, true); loaded {
		return
	}
	wailsLogger.Info().
		Str("binding", binding).
		Str("result", result).
		Bool("fallback", fallback).
		Msg("dialog path selected")
}

// portalAwareOpenDirectory routes directory-picker calls through
// xdg-desktop-portal when available; falls back to the Wails GTK path on
// errPortalUnavailable (missing D-Bus/portal service). Callers must hold
// dialogMu and install the recover + resetLinuxSignalHandlers guards, as
// the fallback path still invokes a GTK CGo call.
func portalAwareOpenDirectory(ctx context.Context, opts runtime.OpenDialogOptions) (string, error) {
	if portalEnabledFunc() {
		result, err := portalOpenDirectoryFunc("", opts.Title)
		if err == nil {
			logDialogPathOnce("SelectDirectory", "portal", false)
			return result, nil
		}
		if !isPortalUnavailableFunc(err) {
			// Real portal error (timeout, response-code-2, etc.): surface it.
			return "", err
		}
		// Fall through to GTK.
	}
	resetLinuxSignalHandlers()
	result, err := openDirectoryDialog(ctx, opts)
	if err == nil {
		logDialogPathOnce("SelectDirectory", "gtk", true)
	}
	return result, err
}

// portalAwareOpenFile routes single-file open calls through the portal
// when available; falls back to GTK on errPortalUnavailable.
func portalAwareOpenFile(ctx context.Context, opts runtime.OpenDialogOptions) (string, error) {
	if portalEnabledFunc() {
		result, err := portalOpenFileFunc("", opts.Title)
		if err == nil {
			logDialogPathOnce("SelectFile", "portal", false)
			return result, nil
		}
		if !isPortalUnavailableFunc(err) {
			return "", err
		}
	}
	resetLinuxSignalHandlers()
	result, err := openFileDialog(ctx, opts)
	if err == nil {
		logDialogPathOnce("SelectFile", "gtk", true)
	}
	return result, err
}

// portalAwareOpenMultipleFiles routes multi-file open calls through the
// portal when available; falls back to GTK on errPortalUnavailable.
func portalAwareOpenMultipleFiles(ctx context.Context, opts runtime.OpenDialogOptions) ([]string, error) {
	if portalEnabledFunc() {
		result, err := portalOpenMultipleFilesFunc("", opts.Title)
		if err == nil {
			logDialogPathOnce("SelectMultipleFiles", "portal", false)
			return result, nil
		}
		if !isPortalUnavailableFunc(err) {
			return nil, err
		}
	}
	resetLinuxSignalHandlers()
	result, err := openMultipleFilesDialog(ctx, opts)
	if err == nil {
		logDialogPathOnce("SelectMultipleFiles", "gtk", true)
	}
	return result, err
}

// portalAwareSaveFile routes save-file calls through the portal when
// available; falls back to GTK on errPortalUnavailable. Preserves
// DefaultFilename + Filters across both paths.
func portalAwareSaveFile(ctx context.Context, binding string, opts runtime.SaveDialogOptions) (string, error) {
	if portalEnabledFunc() {
		result, err := portalSaveFileFunc("", opts.Title, opts.DefaultFilename, opts.Filters)
		if err == nil {
			logDialogPathOnce(binding, "portal", false)
			return result, nil
		}
		if !isPortalUnavailableFunc(err) {
			return "", err
		}
	}
	resetLinuxSignalHandlers()
	result, err := saveFileDialog(ctx, opts)
	if err == nil {
		logDialogPathOnce(binding, "gtk", true)
	}
	return result, err
}

// recoverDialogPanic turns a panic inside the CGo dialog call into the error
// returned to the caller. On Linux, WebKit's signal handler setup can make such
// a panic fatal (wailsapp/wails#3965); resetLinuxSignalHandlers, called before
// each GTK dialog, lets this recovery run.
func recoverDialogPanic(binding string, err *error) {
	if r := recover(); r != nil {
		wailsLogger.Error().Interface("panic", r).Str("binding", binding).Msg("recovered panic in dialog binding")
		*err = fmt.Errorf("dialog call failed: %v", r)
	}
}

// SelectDirectory opens a directory dialog, preferring xdg-desktop-portal
// on Linux to avoid GTK file chooser crashes (#41 SIGTRAP on RHEL 9 VDI).
func (a *App) SelectDirectory(title string) (result string, err error) {
	if !dialogMu.TryLock() {
		return "", fmt.Errorf(dialogBusyMessage)
	}
	defer dialogMu.Unlock()
	defer recoverDialogPanic("SelectDirectory", &err)
	if a.ctx == nil {
		wailsLogger.Error().Str("binding", "SelectDirectory").Msg("dialog binding invoked before context ready")
		return "", fmt.Errorf(appNotReadyError)
	}
	wailsLogger.Debug().Str("binding", "SelectDirectory").Str("title", title).Msg("opening dialog")
	result, err = portalAwareOpenDirectory(a.ctx, runtime.OpenDialogOptions{Title: title})
	if err != nil {
		wailsLogger.Error().Err(err).Str("binding", "SelectDirectory").Msg("dialog returned error")
	} else {
		wailsLogger.Debug().Str("binding", "SelectDirectory").Str("result", result).Msg("dialog returned")
	}
	return
}

// SelectFile opens a file dialog, preferring xdg-desktop-portal on Linux.
func (a *App) SelectFile(title string) (result string, err error) {
	if !dialogMu.TryLock() {
		return "", fmt.Errorf(dialogBusyMessage)
	}
	defer dialogMu.Unlock()
	defer recoverDialogPanic("SelectFile", &err)
	if a.ctx == nil {
		wailsLogger.Error().Str("binding", "SelectFile").Msg("dialog binding invoked before context ready")
		return "", fmt.Errorf(appNotReadyError)
	}
	wailsLogger.Debug().Str("binding", "SelectFile").Str("title", title).Msg("opening dialog")
	result, err = portalAwareOpenFile(a.ctx, runtime.OpenDialogOptions{Title: title})
	if err != nil {
		wailsLogger.Error().Err(err).Str("binding", "SelectFile").Msg("dialog returned error")
	} else {
		wailsLogger.Debug().Str("binding", "SelectFile").Str("result", result).Msg("dialog returned")
	}
	return
}

// SelectMultipleFiles opens a file dialog that allows selecting multiple
// files, preferring xdg-desktop-portal on Linux.
func (a *App) SelectMultipleFiles(title string) (result []string, err error) {
	if !dialogMu.TryLock() {
		return nil, fmt.Errorf(dialogBusyMessage)
	}
	defer dialogMu.Unlock()
	defer recoverDialogPanic("SelectMultipleFiles", &err)
	if a.ctx == nil {
		wailsLogger.Error().Str("binding", "SelectMultipleFiles").Msg("dialog binding invoked before context ready")
		return nil, fmt.Errorf(appNotReadyError)
	}
	wailsLogger.Debug().Str("binding", "SelectMultipleFiles").Str("title", title).Msg("opening dialog")
	result, err = portalAwareOpenMultipleFiles(a.ctx, runtime.OpenDialogOptions{Title: title})
	if err != nil {
		wailsLogger.Error().Err(err).Str("binding", "SelectMultipleFiles").Msg("dialog returned error")
	} else {
		wailsLogger.Debug().Str("binding", "SelectMultipleFiles").Int("count", len(result)).Msg("dialog returned")
	}
	return
}

// SaveFile opens a save file dialog, preferring xdg-desktop-portal on Linux.
func (a *App) SaveFile(title string) (result string, err error) {
	if !dialogMu.TryLock() {
		return "", fmt.Errorf(dialogBusyMessage)
	}
	defer dialogMu.Unlock()
	defer recoverDialogPanic("SaveFile", &err)
	if a.ctx == nil {
		wailsLogger.Error().Str("binding", "SaveFile").Msg("dialog binding invoked before context ready")
		return "", fmt.Errorf(appNotReadyError)
	}
	wailsLogger.Debug().Str("binding", "SaveFile").Str("title", title).Msg("opening dialog")
	result, err = portalAwareSaveFile(a.ctx, "SaveFile", runtime.SaveDialogOptions{Title: title})
	if err != nil {
		wailsLogger.Error().Err(err).Str("binding", "SaveFile").Msg("dialog returned error")
	} else {
		wailsLogger.Debug().Str("binding", "SaveFile").Str("result", result).Msg("dialog returned")
	}
	return
}
