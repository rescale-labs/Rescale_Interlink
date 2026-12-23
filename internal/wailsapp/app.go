// Package wailsapp provides the Wails-based GUI for Rescale Interlink.
package wailsapp

import (
	"context"
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/rs/zerolog"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	"github.com/wailsapp/wails/v2/pkg/options/windows"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cli"
	"github.com/rescale/rescale-int/internal/cloud"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/core"
	"github.com/rescale/rescale-int/internal/events"
	"github.com/rescale/rescale-int/internal/ipc"
	"github.com/rescale/rescale-int/internal/logging"
	"github.com/rescale/rescale-int/internal/reporting"
	"github.com/rescale/rescale-int/internal/service"
	"github.com/rescale/rescale-int/internal/services"
	"github.com/rescale/rescale-int/internal/startup"
)

// Assets holds the embedded frontend files, passed in from main package.
var Assets embed.FS

var (
	// wailsLogger is the package-level logger for Wails mode. Errors it logs can
	// quote a signed URL, so it writes through the redactor.
	wailsLogger = reporting.RedactedLogger(os.Stderr)
)

// App is the main Wails application struct.
// All public methods are exposed to the frontend as callable functions.
type App struct {
	ctx context.Context

	// The engine holds the settings, the only ones there are: read them with
	// settings, change them with changeConfig.
	engine *core.Engine

	// Event bridge for forwarding EventBus events to frontend
	eventBridge *EventBridge

	// Protected by runMu to prevent race conditions on concurrent cancel/start
	runMu     sync.Mutex
	runCancel context.CancelFunc

	catalogCacheMu  sync.RWMutex
	cachedCoreTypes []CoreTypeDTO
	cachedAnalyses  []AnalysisCodeDTO

	reporter *reporting.Reporter

	// State helper shared with Tray and CLI; owns the canonical (installation,
	// per-user) state model plus the 10s transient-pending timeout.
	stateMu    sync.Mutex
	stateComp  *service.Computer
	priorState service.State
}

// ensureStateComputer lazily constructs the shared service.Computer. Called
// from GetDaemonStatus so tests and early-startup callers that don't need
// status never pay the cost of an IPC client.
func (a *App) ensureStateComputer() *service.Computer {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if a.stateComp == nil {
		a.stateComp = service.DefaultComputer(ipc.NewClient())
	}
	return a.stateComp
}

// settings returns a copy of the current settings, or nil without an engine.
func (a *App) settings() *config.Config {
	if a.engine == nil {
		return nil
	}
	return a.engine.GetConfig()
}

// changeConfig edits the engine's settings. An API client that no longer fits
// them is rebuilt in the background, since a proxy can take many seconds to
// warm up.
func (a *App) changeConfig(change func(cfg *config.Config)) {
	newKey := false
	needsAPIClient := a.engine.ChangeConfig(func(cfg *config.Config) {
		oldKey := cfg.APIKey
		change(cfg)
		newKey = cfg.APIKey != oldKey
	})
	if newKey {
		// The cached catalogs belong to the account the old key named. Test
		// Connection also clears them, but it is optional: without this,
		// changing keys and going straight to the job form shows account A's
		// coretypes and software beside account B's projects.
		a.clearCatalogCache()
	}
	if needsAPIClient {
		wailsLogger.Info().Msg("API settings changed, updating the engine's client in the background")
		go func() {
			if err := a.engine.RefreshAPIClient(); err != nil {
				// The message names the proxy by its host name.
				host := a.settings().ProxyHost
				cause := strings.ReplaceAll(err.Error(), host[:strings.LastIndex(host, "@")+1], "")
				a.logError("config", fmt.Sprintf("The new connection settings are not in use yet: %s. Apply the settings again to retry.", cause))
				return
			}
			// The earlier client served until now, so a list cached meanwhile
			// may be the earlier account's. A retry of a rebuild that failed
			// switches accounts although its own change brought no new key.
			// After this, keepCatalog leaves out what that client still answers.
			a.clearCatalogCache()
		}()
	}
}

// transferService returns the engine's transfer service, or ErrNoEngine or
// ErrNoTransferService.
func (a *App) transferService() (*services.TransferService, error) {
	if a.engine == nil {
		return nil, ErrNoEngine
	}
	ts := a.engine.TransferService()
	if ts == nil {
		return nil, ErrNoTransferService
	}
	return ts, nil
}

// fileService returns the engine's file service, or ErrNoEngine or
// ErrNoFileService.
func (a *App) fileService() (*services.FileService, error) {
	if a.engine == nil {
		return nil, ErrNoEngine
	}
	fs := a.engine.FileService()
	if fs == nil {
		return nil, ErrNoFileService
	}
	return fs, nil
}

// apiClient returns the engine's API client, or ErrNoEngine or ErrNoAPIClient.
// Callers that report a different message for a missing client keep their own
// guard.
func (a *App) apiClient() (*api.Client, error) {
	if a.engine == nil {
		return nil, ErrNoEngine
	}
	client := a.engine.API()
	if client == nil {
		return nil, ErrNoAPIClient
	}
	return client, nil
}

// NewApp creates a new Wails application instance.
func NewApp() *App {
	return &App{}
}

// Unified logging helper that logs to terminal, Activity Logs tab, and log file.
// Messages are truncated to 1000 chars to prevent unbounded log growth.
const maxLogMessageLen = 1000

func (a *App) log(level string, stage string, message string) {
	// A message can quote an error, and the terminal and interlink.log get no
	// credentials.
	message = reporting.RedactSecrets(message)

	// Truncate very long messages to prevent memory issues
	if len(message) > maxLogMessageLen {
		message = message[:maxLogMessageLen] + "... (truncated)"
	}

	// Always log to terminal for debugging
	fmt.Printf("[%s] %s: %s\n", level, stage, message)

	WriteToLogFile(level, stage, message)

	// Also emit to EventBus if available (appears in Activity Logs tab)
	if a.engine == nil {
		fmt.Println("  [log] WARNING: engine is nil, cannot emit to Activity Logs")
		return
	}
	if a.engine.Events() == nil {
		fmt.Println("  [log] WARNING: engine.Events() is nil, cannot emit to Activity Logs")
		return
	}

	var logLevel events.LogLevel
	switch level {
	case "DEBUG":
		logLevel = events.DebugLevel
	case "INFO":
		logLevel = events.InfoLevel
	case "WARN":
		logLevel = events.WarnLevel
	case "ERROR":
		logLevel = events.ErrorLevel
	default:
		logLevel = events.InfoLevel
	}
	publishWritten(a.engine.Events(), logLevel, message, stage)
}

// logDebug logs a debug-level message to terminal and Activity Log.
func (a *App) logDebug(stage, message string) {
	a.log("DEBUG", stage, message)
}

// logInfo logs an info-level message to terminal and Activity Log.
func (a *App) logInfo(stage, message string) {
	a.log("INFO", stage, message)
}

// logWarn logs a warning-level message to terminal and Activity Log.
func (a *App) logWarn(stage, message string) {
	a.log("WARN", stage, message)
}

// logError logs an error-level message to terminal and Activity Log.
func (a *App) logError(stage, message string) {
	a.log("ERROR", stage, message)
}

// clearCatalogCache clears the cached software/hardware catalogs.
func (a *App) clearCatalogCache() {
	a.catalogCacheMu.Lock()
	defer a.catalogCacheMu.Unlock()
	a.cachedCoreTypes = nil
	a.cachedAnalyses = nil
}

// keepCatalog caches a list that client gave, unless the engine uses another
// client by then: the list may be the earlier account's.
func (a *App) keepCatalog(client *api.Client, keep func()) {
	a.catalogCacheMu.Lock()
	defer a.catalogCacheMu.Unlock()
	if a.engine.API() == client {
		keep()
	}
}

// startup is called when the app starts. The context is saved
// so we can call the Wails runtime methods.
func (a *App) startup(ctx context.Context) {
	a.ctx = ctx

	// Initialize event bridge if engine exists
	if a.engine != nil {
		a.eventBridge = NewEventBridge(ctx, a.engine.Events())
		if err := a.eventBridge.Start(); err != nil {
			wailsLogger.Error().Err(err).Msg("Failed to start event bridge")
		}

		a.reporter = reporting.NewReporter(a.engine.Events())

		// Set EventBus for timing infrastructure so timing logs appear in Activity tab
		cloud.SetEventBus(a.engine.Events())

		startup.Init(startupOptions(a.engine.Events()))
	}

	// Initialize detailed logging from config
	if cfg := a.settings(); cfg != nil {
		cloud.SetDetailedLogging(cfg.DetailedLogging)
	}

	// Moves files an earlier version kept elsewhere; safe on every start.
	config.RunStartupMigrations(wailsLogger)

	// Auto-launch tray companion if available (Windows only, no-op on other platforms)
	go a.launchTrayIfNeeded()

	wailsLogger.Info().Msg("Wails application started")
}

// startupOptions sends the standard logger's lines to stderr, and the rate limit
// notices to standard output, and both to the Activity tab through bus.
func startupOptions(bus *events.EventBus) startup.Options {
	return startup.Options{
		Log: logging.NewTeeWriter(os.Stderr, bus),
		Notice: func(level, message string) {
			// Not through the standard logger, whose tee would publish the
			// notice a second time.
			fmt.Printf("%s\n", message)
			if bus != nil {
				lvl := events.InfoLevel
				if level == "warn" {
					lvl = events.WarnLevel
				}
				bus.PublishLog(lvl, message, "rate-limit", "")
			}
		},
		ShareRateLimit: true,
	}
}

func getHomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// domReady is called after the frontend DOM is ready.
func (a *App) domReady(ctx context.Context) {
	wailsLogger.Debug().Msg("Frontend DOM ready")
}

// beforeClose is called when the window close is requested.
// Return true to prevent closing.
func (a *App) beforeClose(ctx context.Context) bool {
	return false
}

// shutdown is called at application termination.
func (a *App) shutdown(ctx context.Context) {
	wailsLogger.Info().Msg("Wails application shutting down")

	if a.eventBridge != nil {
		a.eventBridge.Stop()
	}

	if a.engine != nil {
		a.engine.Stop()
	}
}

// Run launches the Wails GUI application.
func Run() error {
	// Single-instance enforcement (Windows only) — prevents multiple GUI instances
	if !EnsureSingleInstance() {
		// Another instance is running - exit silently
		return nil
	}

	// Initialize file logging (additive to Activity tab)
	if err := InitFileLogger(); err != nil {
		// Non-fatal - just log to console
		fmt.Printf("[WARN] Failed to initialize file logging: %v\n", err)
	}
	defer CloseFileLogger()

	// Set log level based on RESCALE_DEBUG environment variable
	if os.Getenv("RESCALE_DEBUG") != "" {
		logging.SetGlobalLevel(zerolog.DebugLevel)
		wailsLogger.Info().Msg("Debug logging enabled via RESCALE_DEBUG")
	} else {
		logging.SetGlobalLevel(zerolog.WarnLevel)
	}

	// Check for display on Linux
	if runtime.GOOS == "linux" {
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return fmt.Errorf("GUI mode requires a display. No display detected.\n" +
				"DISPLAY and WAYLAND_DISPLAY are not set.\n" +
				"Use 'rescale-int' without --gui flag for CLI mode")
		}
	}

	// Load configuration
	cfg, err := loadConfiguration()
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	// Create engine
	engine, err := core.NewEngine(cfg)
	if err != nil {
		return fmt.Errorf("failed to create engine: %w", err)
	}

	// Create application
	app := NewApp()
	app.engine = engine

	// Create Wails application
	err = wails.Run(&options.App{
		Title:     windowTitle(),
		Width:     1300,
		Height:    700,
		MinWidth:  800,
		MinHeight: 600,
		AssetServer: &assetserver.Options{
			Assets: Assets,
		},
		BackgroundColour: &options.RGBA{R: 248, G: 250, B: 252, A: 1}, // slate-50
		OnStartup:        app.startup,
		OnDomReady:       app.domReady,
		OnBeforeClose:    app.beforeClose,
		OnShutdown:       app.shutdown,
		Bind: []interface{}{
			app,
		},
		// Platform-specific options
		Mac: &mac.Options{
			About: &mac.AboutInfo{
				Title:   "Rescale Interlink",
				Message: fmt.Sprintf("Version %s\n\nUnified CLI and GUI for Rescale HPC platform.", cli.Version),
			},
		},
		Windows: &windows.Options{
			// Use bundled WebView2 Fixed Version Runtime if present, allowing
			// Windows Server 2019 to run without system-wide WebView2 installation
			WebviewBrowserPath: getWebView2BrowserPath(),
		},
		Linux: &linux.Options{
			WebviewGpuPolicy: linux.WebviewGpuPolicyOnDemand,
			ProgramName:      "rescale-int-gui",
		},
	})

	if err != nil {
		return fmt.Errorf("wails application error: %w", err)
	}

	return nil
}

// windowTitle is the title of the app's window. On Windows a second launch
// finds the first one's window by it.
func windowTitle() string {
	return fmt.Sprintf("Rescale Interlink %s %s", cli.Version, cli.FIPSStatus())
}

// loadConfiguration loads config.csv from its default location, or the defaults
// when it is missing or cannot be read.
func loadConfiguration() (*config.Config, error) {
	var cfg *config.Config
	var err error

	defaultConfigPath := config.GetDefaultConfigPath()
	if _, statErr := os.Stat(defaultConfigPath); statErr == nil {
		cfg, err = config.LoadConfigCSV(defaultConfigPath)
		if err != nil {
			wailsLogger.Warn().Err(err).Str("path", defaultConfigPath).Msg("Failed to load default config file, using defaults")
			cfg, err = config.LoadConfigCSV("")
			if err != nil {
				return nil, fmt.Errorf("failed to create default config: %w", err)
			}
		} else {
			wailsLogger.Info().Str("path", defaultConfigPath).Msg("Auto-loaded configuration from default location")
		}
	} else {
		cfg, err = config.LoadConfigCSV("")
		if err != nil {
			return nil, fmt.Errorf("failed to create default config: %w", err)
		}
	}

	// Load the GUI-supported credential source when config.csv did not
	// provide an in-memory key.
	if cfg.APIKey == "" {
		if apiKey, source := resolveGUIAPIKeySource(); apiKey != "" {
			cfg.APIKey = apiKey
			switch source {
			case "token-file":
				wailsLogger.Info().Msg("Loaded API key from saved token file")
			case "environment":
				wailsLogger.Info().Msg("Loaded API key from RESCALE_API_KEY environment variable")
			}
		}
	}

	return cfg, nil
}

// getWebView2BrowserPath returns the path to a bundled WebView2 Fixed Version Runtime.
// Returns empty string to use system-installed WebView2, or path to bundled runtime.
//
// The portable distribution includes a webview2/ folder with Fixed Version Runtime,
// enabling Windows Server 2019 to run without a system-wide WebView2 installation.
func getWebView2BrowserPath() string {
	if runtime.GOOS != "windows" {
		return "" // Only relevant for Windows
	}

	// Get the directory of the current executable
	exePath, err := os.Executable()
	if err != nil {
		return "" // Fall back to system WebView2
	}

	return bundledWebView2Dir(filepath.Dir(exePath))
}

// bundledWebView2Dir returns the webview2/ folder beside the executable when it
// holds both the runtime's browser executable and its engine, and "" otherwise.
// A runtime without its engine cannot start, while a system runtime usually can.
func bundledWebView2Dir(exeDir string) string {
	webview2Dir := filepath.Join(exeDir, "webview2")
	for _, name := range []string{"msedgewebview2.exe", "msedge.dll"} {
		if info, err := os.Stat(filepath.Join(webview2Dir, name)); err != nil || !info.Mode().IsRegular() {
			return "" // Use system WebView2
		}
	}
	return webview2Dir
}
