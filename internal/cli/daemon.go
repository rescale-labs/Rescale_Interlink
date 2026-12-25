// Package cli provides the daemon CLI commands for rescale-int.
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cloud/state"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/constants"
	"github.com/rescale/rescale-int/internal/daemon"
	"github.com/rescale/rescale-int/internal/ipc"
	"github.com/rescale/rescale-int/internal/logging"
	"github.com/rescale/rescale-int/internal/pathutil"
	"github.com/rescale/rescale-int/internal/reporting"
	"github.com/rescale/rescale-int/internal/service"
	"github.com/rescale/rescale-int/internal/startup"
)

// daemonStopGrace bounds how long `daemon run` waits for Daemon.Stop() to
// finish cleaning up before exiting anyway. Stop() cancels in-flight transfers
// and saves state; a hung transfer must not keep the process alive forever.
const daemonStopGrace = 5 * time.Second

// daemonStopWait bounds how long 'daemon stop' waits for the daemon process to
// exit. The daemon gives its own cleanup daemonStopGrace and then exits anyway,
// so twice that leaves room for its IPC server to close, its PID file to go and
// the process to end on a busy machine, while a daemon that is stuck is still
// reported within seconds. A variable only so tests need not wait it out.
var daemonStopWait = 2 * daemonStopGrace

// daemonExited reports whether the daemon process with this PID has exited,
// which only the system saying so establishes: the probe the upload lock judges
// its owners with. A variable so a test can decide it.
var daemonExited = func(pid int) bool {
	exited, _ := state.ProcessExited(pid)
	return exited
}

// daemonize starts the daemon as a detached process and exits this one. A
// variable so a test can see whether 'daemon run --background' would start one.
var daemonize = daemon.Daemonize

// startupLog is the Windows daemon's early log; elsewhere it writes nothing. A
// variable so a test can see when 'daemon run' would write it.
var startupLog = daemon.WriteStartupLog

// shouldBlockSubprocess finds a Windows daemon a new one would conflict with;
// elsewhere it finds none. A variable so a test can refuse on any system.
var shouldBlockSubprocess = service.ShouldBlockSubprocess

// isWindowsService reports whether the Service Control Manager started this
// process, and runDisabledService runs the retired service, reporting whether
// an SCM started it. Variables so a test can take the service path on any
// system.
var (
	isWindowsService   = service.IsWindowsService
	runDisabledService = service.RunDisabled
)

// daemonNotifyFunc adapts the rate limit notice hook to the daemon's logger,
// which reaches the log file and the IPC log buffer. Levels come from the
// ratelimit package as plain strings; anything that is not a warning is
// informational.
func daemonNotifyFunc(logger *logging.Logger) func(level, message string) {
	return func(level, message string) {
		if level == "warn" {
			logger.Warn().Str("source", "rate-limit").Msg(message)
			return
		}
		logger.Info().Str("source", "rate-limit").Msg(message)
	}
}

// newDaemonCmd creates the 'daemon' command group.
func newDaemonCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "daemon",
		Short: "Background service for auto-downloading completed jobs",
		Long: `Background service that polls for completed jobs and automatically
downloads their output files.

The daemon monitors your Rescale jobs and downloads results when they complete.
This is useful for automated workflows where you want results downloaded
without manual intervention.

The daemon reads settings from ~/.config/rescale/daemon.conf (Unix) or
%APPDATA%\Rescale\Interlink\daemon.conf (Windows). CLI flags override config
file values. Use 'daemon config' commands to manage the config file.

Examples:
  # Start daemon using daemon.conf settings
  rescale-int daemon run

  # Start daemon with CLI flags (override config file)
  rescale-int daemon run --download-dir ./results

  # Start daemon in background with IPC control
  rescale-int daemon run --background --ipc

  # Show/edit daemon configuration
  rescale-int daemon config show
  rescale-int daemon config edit

  # Check status of running daemon (queries via IPC)
  rescale-int daemon status

  # Stop a running daemon (via IPC)
  rescale-int daemon stop

  # List downloaded jobs
  rescale-int daemon list

  # Retry failed downloads
  rescale-int daemon retry --all`,
	}

	cmd.AddCommand(newDaemonRunCmd())
	cmd.AddCommand(newDaemonStatusCmd())
	cmd.AddCommand(newDaemonStopCmd())
	cmd.AddCommand(newDaemonListCmd())
	cmd.AddCommand(newDaemonRetryCmd())
	cmd.AddCommand(newDaemonConfigCmd())

	return cmd
}

// newDaemonRunCmd creates the 'daemon run' command.
func newDaemonRunCmd() *cobra.Command {
	var (
		downloadDir   string
		pollInterval  string
		namePrefix    string
		nameContains  string
		excludeNames  []string
		maxConcurrent int
		stateFile     string
		useJobID      bool
		runOnce       bool
		logFile       string
		background    bool
		enableIPC     bool
	)

	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run the daemon to auto-download completed jobs",
		Long: `Start the daemon to auto-download completed jobs.

Settings are read from daemon.conf at startup. CLI flags override
config file values. If no config file exists, defaults are used.

By default, the daemon runs in foreground mode. Use --background to
detach from the terminal and run as a background process. Only one
daemon runs at a time, in any mode: while one is running, 'daemon run'
refuses to start and names its PID.

When --ipc is enabled, the daemon listens for control commands via
Unix socket (Mac/Linux) or named pipe (Windows), allowing other
processes (like the GUI) to query status, pause/resume, and stop
the daemon.

Press Ctrl+C to stop a foreground daemon gracefully.

Examples:
  # Start daemon using daemon.conf settings
  rescale-int daemon run

  # Override download directory from CLI
  rescale-int daemon run --download-dir /path/to/results

  # Background mode with IPC control (recommended for GUI integration)
  rescale-int daemon run --background --ipc

  # Poll every 2 minutes (overrides config)
  rescale-int daemon run --poll-interval 2m

  # Run once and exit (useful for cron jobs)
  rescale-int daemon run --once`,
		Args: noArguments("to exclude several name prefixes, repeat --exclude, and quote a value that contains spaces"),
		RunE: func(cmd *cobra.Command, args []string) error {
			// A service installed by an earlier version still starts this
			// command. It removes itself and stops before anything reads or
			// writes a profile. A process that cannot tell whether it is a
			// service asks the SCM, which dispatches only a service it started.
			if isService, err := isWindowsService(); isService || err != nil {
				if runDisabledService() {
					return nil
				}
			}
			if err := config.CheckMaxConcurrent(maxConcurrent, "--max-concurrent"); err != nil {
				return reporting.UsageError(err)
			}
			if namesDirectory(logFile) {
				return reporting.UsageError(fmt.Errorf("--log-file %s names a directory; give the path of the file to write", logFile))
			}

			// Early startup logging for debugging Windows subprocess launch issues.
			// This writes to a file BEFORE the logger is fully initialized.
			logStartup := func() {
				startupLog("=== DAEMON CLI STARTING ===")
				startupLog("PID: %d", os.Getpid())
				startupLog("Args: %v", redactArgs(os.Args))
				if wd, err := os.Getwd(); err == nil {
					startupLog("Working directory: %s", wd)
				}
			}
			// Only blocks when service is RUNNING (not just installed)
			if blocked, reason := shouldBlockSubprocess(); blocked {
				return reporting.UsageError(fmt.Errorf("cannot start daemon: %s", reason))
			}

			// One daemon at a time, in every mode: two would poll the same jobs
			// into the same folder. The process that will run the daemon claims
			// the PID file before any other work, migrations, startup log and
			// config reads included, so one that is refused has changed nothing.
			// The parent of a background daemon claims nothing, so it checks first.
			if err := daemon.CheckPIDFile(); err != nil {
				return err
			}
			sigChan := make(chan os.Signal, 1)
			if !background || daemon.IsDaemonChild() {
				// Catch the signals that end a daemon before claiming the PID file:
				// by default they exit without running deferred calls, leaving it.
				signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
				defer signal.Stop(sigChan)
				if !signal.Ignored(syscall.SIGHUP) { // a closed terminal; nohup keeps it ignored
					signal.Notify(sigChan, syscall.SIGHUP)
				}
				// A closed terminal also takes the reader of 'daemon run | tee' with
				// it, and the next log line would then kill the daemon without any
				// cleanup; ignored, the write fails instead. Catching SIGPIPE would
				// stop the daemon whenever an IPC client hung up.
				signal.Ignore(syscall.SIGPIPE)

				// The claim is how 'daemon status', 'daemon stop' and the GUI find
				// the daemon, and a foreground run without one was invisible to
				// them. It is exclusive, so a live daemon's file is never taken over.
				if err := daemon.WritePIDFile(); err != nil {
					return fmt.Errorf("failed to write PID file: %w", err)
				}
				defer daemon.RemovePIDFile()
			}

			// Path migrations (idempotent). Must run before any file I/O that
			// reads credentials / state / logs.
			config.RunStartupMigrations(nil)
			logStartup()

			// The parent of a background daemon checks too: no one sees its child's refusal.
			if logFile != "" {
				if err := daemon.CheckLogFile(logFile); err != nil {
					return reporting.UsageError(err)
				}
			}

			// Create daemon-specific logger with log buffer for IPC streaming.
			// The logWriter captures logs for both console output and IPC retrieval.
			logWriter := daemon.NewDaemonLogWriter(daemon.DaemonLogConfig{
				Console:    !daemon.IsDaemonChild(), // Console output only in foreground
				BufferSize: 1000,                    // Keep 1000 log entries for IPC
				LogFile:    logFile,                 // Persistent file logging (empty = disabled)
			})
			logger := logging.NewLoggerWithWriter(logWriter)

			// The root command has set the process up for a terminal, which a
			// detached daemon child does not have. RunE runs after it, so from
			// here the transfer diagnostics and the throttling, cooldown and
			// API retry notices reach the log file and the IPC buffer.
			startup.Init(startup.Options{
				Log:            daemon.StdlibLog(logger),
				LogStamps:      true,
				Notice:         daemonNotifyFunc(logger),
				ShareRateLimit: true,
			})

			// Load daemon config file
			daemonConf, err := config.LoadDaemonConfig("")
			if err != nil {
				logger.Warn().Err(err).Msg("Failed to load daemon.conf, using defaults")
				daemonConf = config.NewDaemonConfig()
			}

			// Apply config file values as defaults, CLI flags override
			// Only override if the flag was actually set by the user
			if !cmd.Flags().Changed("download-dir") && daemonConf.Daemon.DownloadFolder != "" {
				if err := config.CheckDownloadFolder(daemonConf.Daemon.DownloadFolder); err != nil {
					return reporting.UsageError(err)
				}
				downloadDir = daemonConf.Daemon.DownloadFolder
			}
			if !cmd.Flags().Changed("poll-interval") && daemonConf.Daemon.PollIntervalMinutes > 0 {
				pollInterval = fmt.Sprintf("%dm", daemonConf.Daemon.PollIntervalMinutes)
			}
			if !cmd.Flags().Changed("max-concurrent") {
				maxConcurrent = daemonConf.Daemon.MaxConcurrent
				// Here, not in a background daemon's child, whose refusal no one sees.
				if err := config.CheckMaxConcurrent(maxConcurrent, "max_concurrent in daemon.conf"); err != nil {
					return reporting.UsageError(err)
				}
			}
			if !cmd.Flags().Changed("use-job-id") {
				useJobID = !daemonConf.Daemon.UseJobNameDir
			}
			if !cmd.Flags().Changed("name-prefix") && daemonConf.Filters.NamePrefix != "" {
				namePrefix = daemonConf.Filters.NamePrefix
			}
			if !cmd.Flags().Changed("name-contains") && daemonConf.Filters.NameContains != "" {
				nameContains = daemonConf.Filters.NameContains
			}
			if !cmd.Flags().Changed("exclude") && daemonConf.Filters.Exclude != "" {
				excludeNames = daemonConf.GetExcludePatterns()
			}

			// Handle background mode (Unix only)
			if background {
				if runtime.GOOS == "windows" {
					return reporting.UsageError(fmt.Errorf("--background is not supported on Windows; start auto-download from the Interlink app, or run 'daemon run' without --background"))
				}

				// If we're not the daemon child, fork and exit. The child gets the
				// user's own arguments, global flags and --once included, and
				// reads daemon.conf for itself.
				if !daemon.IsDaemonChild() {
					return daemonize(slices.DeleteFunc(slices.Clone(os.Args[1:]), func(arg string) bool {
						return arg == "--background" || strings.HasPrefix(arg, "--background=")
					}))
				}
			}

			// Parse poll interval
			interval, err := time.ParseDuration(pollInterval)
			if err != nil {
				return reporting.UsageError(fmt.Errorf("invalid poll interval %q: %w", pollInterval, err))
			}

			// Validate interval
			if interval < 30*time.Second {
				return reporting.UsageError(fmt.Errorf("poll interval must be at least 30 seconds"))
			}
			if interval > 24*time.Hour {
				return reporting.UsageError(fmt.Errorf("poll interval must be at most 24 hours"))
			}

			// Validate download directory
			if downloadDir == "" {
				downloadDir = config.DefaultDownloadFolder()
			}
			absDownloadDir, err := pathutil.ResolveAbsolutePath(downloadDir)
			if err != nil {
				return fmt.Errorf("invalid download directory: %w", err)
			}

			// Create download directory if it doesn't exist
			if err := os.MkdirAll(absDownloadDir, 0755); err != nil {
				return fmt.Errorf("failed to create download directory: %w", err)
			}

			// Build daemon config. Workspace-folder options are read straight
			// from daemon.conf (no CLI flags) — the GUI/tray persist config
			// before spawning the daemon, so the file is authoritative.
			daemonCfg := &daemon.Config{
				PollInterval:           interval,
				DownloadDir:            absDownloadDir,
				UseJobNameDir:          !useJobID,
				MaxConcurrent:          maxConcurrent,
				StateFile:              stateFile,
				FlattenFolderStructure: daemonConf.Daemon.FlattenFolderStructure,
			}

			// Build filter if any filter options specified
			if namePrefix != "" || nameContains != "" || len(excludeNames) > 0 {
				daemonCfg.Filter = &daemon.JobFilter{
					NamePrefix:   namePrefix,
					NameContains: nameContains,
					ExcludeNames: excludeNames,
				}
			}

			// Simplified eligibility - mode is per-job, only tag and lookback configurable
			daemonCfg.Eligibility = daemon.EligibilityConfig{
				AutoDownloadTag:         daemonConf.Eligibility.AutoDownloadTag,
				LookbackDays:            daemonConf.Daemon.LookbackDays,
				IncludeWorkspaceFolders: daemonConf.Daemon.IncludeWorkspaceFolders,
			}

			// Load app config
			cfg, err := loadConfig()
			if err != nil {
				return fmt.Errorf("failed to load config: %w", err)
			}

			if cfg.APIBaseURL == "" {
				return fmt.Errorf("API base URL is empty — cannot start daemon. Check config.csv or set RESCALE_API_URL")
			}

			// Create daemon
			d, err := daemon.New(cfg, daemonCfg, logger)
			if err != nil {
				return fmt.Errorf("failed to create daemon: %w", err)
			}

			// Set up signal handling
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			// Shutdown function for IPC handler. Guarded: a second shutdown
			// request (double-click in the GUI, GUI plus CLI) would otherwise
			// close an already-closed channel and panic the daemon.
			shutdownRequested := make(chan struct{})
			var shutdownOnce sync.Once
			shutdownFunc := func() {
				shutdownOnce.Do(func() { close(shutdownRequested) })
			}

			// Start IPC server if enabled.
			// Windows IPC uses a named pipe per user (\\.\pipe\rescale-interlink-<SID>), which works without admin.
			// This allows GUI/tray to communicate with daemon running as subprocess.
			var ipcServer *ipc.Server
			if enableIPC {
				if runtime.GOOS == "windows" {
					daemon.WriteStartupLog("Starting IPC server...")
				}
				ipcHandler := daemon.NewIPCHandler(d, shutdownFunc)
				// Connect log buffer for IPC log streaming
				ipcHandler.SetLogBuffer(logWriter.GetBuffer())
				ipcServer = ipc.NewServer(ipcHandler, logger)
				if err := ipcServer.Start(); err != nil {
					if runtime.GOOS == "windows" {
						daemon.WriteStartupLog("ERROR: IPC server failed to start: %v", err)
					}
					return fmt.Errorf("failed to start IPC server: %w", err)
				}
				defer ipcServer.Stop()
				logger.Info().Str("socket", ipcServer.GetSocketPath()).Msg("IPC server listening")

				// Log successful IPC start but DON'T clear startup log.
				// Keeping the log aids debugging - users can see the full startup sequence.
				if runtime.GOOS == "windows" {
					daemon.WriteStartupLog("SUCCESS: IPC server started at %s", ipcServer.GetSocketPath())
				}
			}

			// Closed once Daemon.Stop() has finished its cleanup (in-flight
			// transfers cancelled, final state saved). The main goroutine waits
			// on it so the process does not exit mid-cleanup.
			stopComplete := make(chan struct{})
			go func() {
				select {
				case sig := <-sigChan:
					logger.Info().Str("signal", sig.String()).Msg("Received shutdown signal")
				case <-shutdownRequested:
					logger.Info().Msg("Shutdown requested via IPC")
				case <-ctx.Done(): // the command has returned
					return
				}
				cancel()
				d.Stop()
				close(stopComplete)
			}()

			// Print startup info (only in foreground mode)
			if !daemon.IsDaemonChild() {
				fmt.Println("======================================================================")
				fmt.Println("  RESCALE INTERLINK DAEMON")
				fmt.Println("======================================================================")
				fmt.Printf("Download Directory: %s\n", absDownloadDir)
				fmt.Printf("Poll Interval: %s\n", interval)
				if daemonCfg.Filter != nil {
					if namePrefix != "" {
						fmt.Printf("Name Filter (prefix): %s\n", namePrefix)
					}
					if nameContains != "" {
						fmt.Printf("Name Filter (contains): %s\n", nameContains)
					}
					if len(excludeNames) > 0 {
						fmt.Printf("Excluded Names: %v\n", excludeNames)
					}
				}
				if enableIPC {
					fmt.Printf("IPC: Enabled (%s)\n", ipcServer.GetSocketPath())
				}
				fmt.Println("----------------------------------------------------------------------")
				if runOnce {
					fmt.Println("Mode: Single poll (--once)")
				} else {
					fmt.Println("Mode: Continuous polling (Ctrl+C to stop)")
				}
				fmt.Println("======================================================================")
				fmt.Println()
			}

			// Run daemon
			if runOnce {
				return runSinglePoll(ctx, d)
			}

			if err := d.Start(ctx); err != nil {
				return fmt.Errorf("failed to start daemon: %w", err)
			}

			// Wait for shutdown signal, then give Stop() a bounded window to
			// finish. Returning as soon as the context is cancelled raced the
			// deferred PID-file removal and IPC-server shutdown against
			// process exit, so a stale PID file or socket could outlive the
			// daemon.
			<-ctx.Done()
			select {
			case <-stopComplete:
			case <-time.After(daemonStopGrace):
				logger.Warn().Dur("grace", daemonStopGrace).
					Msg("Daemon cleanup did not finish in time; exiting anyway")
			}

			return nil
		},
	}

	// Set default values - these can be overridden by daemon.conf at runtime
	cmd.Flags().StringVarP(&downloadDir, "download-dir", "d", "", "Directory to download job outputs to (default: from daemon.conf or ~/Downloads/rescale-jobs)")
	cmd.Flags().StringVar(&pollInterval, "poll-interval", "5m", "How often to check for completed jobs (e.g., 30s, 5m, 1h)")
	cmd.Flags().StringVar(&namePrefix, "name-prefix", "", "Only download jobs with names starting with this prefix")
	cmd.Flags().StringVar(&nameContains, "name-contains", "", "Only download jobs with names containing this string")
	cmd.Flags().StringArrayVar(&excludeNames, "exclude", nil, "Exclude jobs with names starting with these prefixes")
	cmd.Flags().IntVar(&maxConcurrent, "max-concurrent", constants.DefaultMaxConcurrent,
		fmt.Sprintf("Maximum concurrent file downloads per job (%d-%d)", constants.MinMaxConcurrent, constants.MaxMaxConcurrent))
	cmd.Flags().StringVar(&stateFile, "state-file", daemon.DefaultStateFilePath(), "Path to daemon state file")
	cmd.Flags().BoolVar(&useJobID, "use-job-id", false, "Use job ID instead of job name for output directory names")
	cmd.Flags().BoolVar(&runOnce, "once", false, "Run once and exit (useful for cron jobs)")
	cmd.Flags().StringVar(&logFile, "log-file", "", "Path to log file (empty = stdout)")
	cmd.Flags().BoolVar(&background, "background", false, "Run as a background daemon (Unix only)")
	cmd.Flags().BoolVar(&enableIPC, "ipc", false, "Enable IPC server for remote control (pause/resume/status/stop)")

	return cmd
}

// runSinglePoll runs the one poll of 'daemon run --once'. The poll logs a scan
// that failed and goes on, as the daemon does between polls, but a script or
// cron job running this has only the exit code: the scan's failure is the run's.
func runSinglePoll(ctx context.Context, d interface {
	RunOnce(context.Context) error
	LastScanError() (string, time.Time)
}) error {
	if err := d.RunOnce(ctx); err != nil {
		return err
	}
	if scanErr, _ := d.LastScanError(); scanErr != "" {
		return errors.New(scanErr)
	}
	return nil
}

// onWindows is a variable so a test on any system can see the Windows advice.
var onWindows = runtime.GOOS == "windows"

// oldServiceRunning reports whether a service installed by an earlier version
// is running. A variable so a test on any system can run one.
var oldServiceRunning = service.OldServiceIsRunning

// newDaemonStatusCmd creates the 'daemon status' command.
func newDaemonStatusCmd() *cobra.Command {
	var stateFile string

	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show daemon status (queries running daemon via IPC, or shows state file)",
		Long: `Display the current daemon status.

If a daemon is running with --ipc enabled, this queries the daemon directly
via IPC and shows live status including:
- Running/paused state
- Active downloads
- Last scan time
- Uptime

If no daemon is running (or IPC is not enabled), shows the state file with:
- Number of jobs downloaded
- Number of failed downloads
- Last poll time
- Recent download history`,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := context.Background()

			// Query running daemon via IPC on all platforms
			client := ipc.NewClient()
			client.SetTimeout(2 * time.Second)

			// Derive live state via the shared service.Computer so the CLI,
			// GUI, and Tray all speak the same vocabulary.
			comp := service.DefaultComputer(client)
			live := comp.Compute(ctx, service.State{})
			pres := live.Presentation()

			if live.IPCConnected {
				fmt.Println("======================================================================")
				fmt.Println("  DAEMON STATUS (Live)")
				fmt.Println("======================================================================")
				fmt.Println(pres.CLIStatusLine)
				fmt.Printf("Version: %s\n", live.Version)
				fmt.Printf("Uptime: %s\n", live.Uptime)
				fmt.Printf("Active Downloads: %d\n", live.ActiveDownloads)
				if live.LastScanTime != nil {
					fmt.Printf("Last Scan: %s (%s ago)\n",
						live.LastScanTime.Format(time.RFC3339),
						time.Since(*live.LastScanTime).Round(time.Second))
				} else {
					fmt.Println("Last Scan: Never")
				}
				if live.LastError != "" {
					if live.LastErrorTime != nil && !live.LastErrorTime.IsZero() {
						fmt.Printf("Last Error: %s (%s ago)\n",
							live.LastError,
							time.Since(*live.LastErrorTime).Round(time.Second))
					} else {
						fmt.Printf("Last Error: %s\n", live.LastError)
					}
					if hint := ipc.HintFor(live.LastErrorCode); hint != "" {
						fmt.Printf("            %s\n", hint)
					}
				}

				// Per-user detail straight from IPC for the full view.
				if users, err := client.GetUserList(ctx); err == nil && len(users) > 0 {
					fmt.Println("----------------------------------------------------------------------")
					fmt.Println("User Status:")
					for _, user := range users {
						fmt.Printf("  %s: %s\n", user.Username, user.State)
						fmt.Printf("    Download Folder: %s\n", user.DownloadFolder)
						fmt.Printf("    Jobs Downloaded: %d\n", user.JobsDownloaded)
						fmt.Printf("    Jobs Other Clients Are Downloading (last scan): %d\n", user.JobsHeldElsewhere)
						fmt.Printf("    Workspace Folders Skipped (last scan): %d\n", user.WorkspaceFoldersSkipped)
						fmt.Printf("    Jobs Outside the Lookback Window (last scan): %d\n", user.JobsOutsideLookback)
						fmt.Printf("    Jobs Left Unchecked (last scan): %d\n", user.JobsUnchecked)
					}
				}

				fmt.Println("======================================================================")
				fmt.Println()
				fmt.Println("Use 'rescale-int daemon stop' to stop the daemon.")
				return nil
			}

			// IPC not responding — fall through to the state-file view.
			if oldServiceRunning() {
				fmt.Println(service.OldServiceRunning + ".")
				fmt.Println()
			}

			// Check PID file
			if pid := daemon.IsDaemonRunning(); pid != 0 {
				fmt.Printf("Daemon process found (PID %d) but IPC not responding.\n", pid)
				fmt.Println("It may be starting, stopping, or running without --ipc.")
				if onWindows {
					fmt.Println(service.EarlierDaemonRunning + ".")
				}
				fmt.Println(daemon.StalePIDFileAdvice(pid) + ".")
				fmt.Println()
			} else {
				fmt.Println("No running daemon detected.")
				fmt.Println()
			}

			// Fall back to state file
			state := daemon.NewState(stateFile)
			if err := state.Load(); err != nil {
				return fmt.Errorf("failed to load state: %w", err)
			}

			fmt.Println("======================================================================")
			fmt.Println("  DAEMON STATE (From state file)")
			fmt.Println("======================================================================")
			fmt.Printf("State File: %s\n", stateFile)
			fmt.Println("----------------------------------------------------------------------")

			lastPoll := state.GetLastPoll()
			if lastPoll.IsZero() {
				fmt.Println("Last Poll: Never")
			} else {
				fmt.Printf("Last Poll: %s (%s ago)\n",
					lastPoll.Format(time.RFC3339),
					time.Since(lastPoll).Round(time.Second))
			}

			fmt.Printf("Downloaded Jobs: %d\n", state.GetDownloadedCount())
			fmt.Printf("Failed Jobs: %d\n", state.GetFailedCount())
			fmt.Printf("Jobs Other Clients Are Downloading (last poll): %d\n", state.GetHeldElsewhere())
			folders, outsideLookback, unchecked := state.GetLeftOut()
			fmt.Printf("Workspace Folders Skipped (last poll): %d\n", folders)
			fmt.Printf("Jobs Outside the Lookback Window (last poll): %d\n", outsideLookback)
			fmt.Printf("Jobs Left Unchecked (last poll): %d\n", unchecked)

			// Show recent downloads
			recent := state.GetRecentDownloads(5)
			if len(recent) > 0 {
				fmt.Println("\nRecent Downloads:")
				for _, job := range recent {
					sizeMB := float64(job.TotalSize) / (1024 * 1024)
					fmt.Printf("  - %s (%s): %d files, %.2f MB\n",
						job.JobName, job.JobID, job.FileCount, sizeMB)
					fmt.Printf("    Downloaded: %s\n", job.DownloadedAt.Format(time.RFC3339))
					fmt.Printf("    Location: %s\n", job.OutputDir)
				}
			}

			// Show failed downloads
			failed := state.GetFailedJobs()
			if len(failed) > 0 {
				fmt.Println("\nFailed Downloads:")
				for _, job := range failed {
					fmt.Printf("  - %s (%s)\n", job.JobName, job.JobID)
					fmt.Printf("    Error: %s\n", job.Error)
				}
				fmt.Printf("\nUse 'rescale-int daemon retry --all' to retry failed downloads.\n")
			}

			fmt.Println("======================================================================")

			return nil
		},
	}

	cmd.Flags().StringVar(&stateFile, "state-file", daemon.DefaultStateFilePath(), "Path to daemon state file")

	return cmd
}

// newDaemonStopCmd creates the 'daemon stop' command.
func newDaemonStopCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "stop",
		Short: "Stop a running daemon via IPC",
		Long: `Stop a running daemon process.

This sends a shutdown command via IPC to gracefully stop the daemon,
then waits up to 10 seconds for the daemon process to exit, and fails
if it has not. The daemon must have been started with --ipc: one found
by its PID file that does not answer over IPC is not stopped, and the
command fails.

With --force, a daemon that does not answer over IPC, refuses the
shutdown, or has not exited within the 10 seconds is ended through the
PID in its PID file, if that process is this user's Interlink daemon.

When no PID file names the daemon's process, the command sends the
shutdown request and returns without waiting: it has no process to
watch, so it cannot confirm the exit.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := context.Background()
			client := ipc.NewClient()
			client.SetTimeout(5 * time.Second)

			// The service is not this user's daemon, which is still stopped.
			if oldServiceRunning() {
				fmt.Println(service.OldServiceRunning + ".")
			}

			// Check if daemon is running (subprocess mode)
			pid := daemon.IsDaemonRunning()
			if pid == 0 {
				// Also check via IPC in case PID file is missing
				if !client.IsServiceRunning(ctx) {
					fmt.Println("No running daemon detected.")
					return nil
				}
			}

			// forceKill terminates the process directly. Used as the --force
			// fallback whenever a graceful IPC shutdown is unavailable or times
			// out: the daemon is a detached, windowless subprocess, so Windows
			// Restart Manager cannot close it and its .exe stays locked during
			// an uninstall.
			forceKill := func() error {
				if err := daemon.KillDaemon(pid, daemonStopWait); err != nil {
					return fmt.Errorf("failed to force-stop daemon: %w", err)
				}
				fmt.Println("Daemon force-stopped.")
				return nil
			}

			// First check if IPC is responding
			if !client.IsServiceRunning(ctx) {
				if pid != 0 {
					fmt.Printf("Daemon process found (PID %d) but IPC not responding.\n", pid)
					if force {
						return forceKill()
					}
					fmt.Println("It was started without --ipc, or it is not answering.")
					advice := fmt.Sprintf("Use 'rescale-int daemon stop --force' or 'kill %d' to terminate it", pid)
					if onWindows {
						advice = service.EarlierDaemonRunning
					}
					return reporting.UsageError(fmt.Errorf("daemon (PID %d) was not stopped. %s. %s", pid, advice, daemon.StalePIDFileAdvice(pid)))
				}
				return nil
			}

			name := "daemon"
			if pid != 0 {
				name = fmt.Sprintf("daemon (PID %d)", pid)
			}
			fmt.Printf("Stopping %s...\n", name)

			if err := client.Shutdown(ctx); err != nil {
				if force {
					fmt.Printf("Graceful shutdown failed (%v); forcing termination...\n", err)
					return forceKill()
				}
				return fmt.Errorf("failed to send shutdown command: %w", err)
			}
			if pid == 0 {
				fmt.Println("Shutdown requested. No PID file names the daemon's process, so its exit cannot be confirmed.")
				return nil
			}

			// Wait for the process to exit. IPC going quiet and the PID file
			// going away both come before that, and a 'daemon run' started in
			// between still finds the old daemon.
			for deadline := time.Now().Add(daemonStopWait); !daemonExited(pid); time.Sleep(250 * time.Millisecond) {
				if time.Now().After(deadline) {
					if force {
						fmt.Println("Graceful shutdown timed out; forcing termination...")
						return forceKill()
					}
					return reporting.UsageError(fmt.Errorf("%s did not exit within %s of the shutdown request; check with 'rescale-int daemon status'", name, daemonStopWait))
				}
			}
			fmt.Println("Daemon stopped successfully.")
			return nil
		},
	}

	cmd.Flags().BoolVar(&force, "force", false, "Force-terminate the daemon if graceful IPC shutdown is unavailable or times out")

	return cmd
}

// newDaemonListCmd creates the 'daemon list' command.
func newDaemonListCmd() *cobra.Command {
	var (
		stateFile  string
		showFailed bool
		limit      int
	)

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List downloaded or failed jobs",
		Long: `List jobs that have been downloaded by the daemon.

Use --failed to show failed downloads instead, with when the daemon
will try each one again.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			// Load state
			state := daemon.NewState(stateFile)
			if err := state.Load(); err != nil {
				return fmt.Errorf("failed to load state: %w", err)
			}

			if showFailed {
				failed := state.GetFailedJobs()
				if len(failed) == 0 {
					fmt.Println("No failed downloads.")
					return nil
				}

				fmt.Printf("Failed Downloads (%d):\n\n", len(failed))
				now := time.Now()
				for i, job := range failed {
					fmt.Printf("%d. %s (%s)\n", i+1, job.JobName, job.JobID)
					fmt.Printf("   Error: %s\n", job.Error)
					fmt.Printf("   Time: %s\n", job.DownloadedAt.Format(time.RFC3339))
					fmt.Printf("   Next attempt: %s\n\n", nextAttemptText(job, now))
				}
			} else {
				downloads := state.GetRecentDownloads(limit)
				if len(downloads) == 0 {
					fmt.Println("No downloaded jobs.")
					return nil
				}

				fmt.Printf("Downloaded Jobs (%d):\n\n", len(downloads))
				for i, job := range downloads {
					sizeMB := float64(job.TotalSize) / (1024 * 1024)
					fmt.Printf("%d. %s (%s)\n", i+1, job.JobName, job.JobID)
					fmt.Printf("   Files: %d (%.2f MB)\n", job.FileCount, sizeMB)
					fmt.Printf("   Location: %s\n", job.OutputDir)
					fmt.Printf("   Downloaded: %s\n\n", job.DownloadedAt.Format(time.RFC3339))
				}
			}

			return nil
		},
	}

	cmd.Flags().StringVar(&stateFile, "state-file", daemon.DefaultStateFilePath(), "Path to daemon state file")
	cmd.Flags().BoolVar(&showFailed, "failed", false, "Show failed downloads instead of successful ones")
	cmd.Flags().IntVar(&limit, "limit", 0, "Limit number of entries shown (0 = all)")

	return cmd
}

// nextAttemptText says when the daemon will try a failed job again, or that it
// has stopped trying and how to release the job.
func nextAttemptText(job *daemon.DownloadedJob, now time.Time) string {
	at, gaveUp := job.NextAttempt()
	switch {
	case gaveUp:
		return fmt.Sprintf("none, %d attempts failed; run 'rescale-int daemon retry --job-id %s' to try again", job.RetryCount, job.JobID)
	case now.Before(at):
		return fmt.Sprintf("after %s (%d of %d attempts failed)", at.Format(time.RFC3339), job.RetryCount, daemon.MaxDownloadAttempts)
	default:
		return fmt.Sprintf("at the next poll (%d of %d attempts failed)", job.RetryCount, daemon.MaxDownloadAttempts)
	}
}

// newDaemonRetryCmd creates the 'daemon retry' command.
func newDaemonRetryCmd() *cobra.Command {
	var (
		stateFile string
		retryAll  bool
		jobIDs    []string
	)

	cmd := &cobra.Command{
		Use:   "retry",
		Short: "Retry failed job downloads",
		Long: `Mark failed jobs for retry on the next poll cycle.

The daemon retries a failed download by itself, waiting 5, 10, 20 and
then 30 minutes after successive failed attempts. After five failed
attempts it stops trying the job until the job is marked for retry here.

This clears the failed status so the daemon will attempt to download
the job again during its next poll, whether it is running now or
starts later.

When no daemon is running, it also takes off the started tags this
client left on the jobs named, or with --all on every job, so other
clients may download them. A running daemon takes its own off at every
poll. A job whose downloaded tag is still to be applied keeps its
started tag.

Examples:
  # Retry all failed jobs
  rescale-int daemon retry --all

  # Retry specific job
  rescale-int daemon retry --job-id XxYyZz`,
		Args: noArguments("to retry several jobs, repeat --job-id"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !retryAll && len(jobIDs) == 0 {
				return reporting.UsageError(fmt.Errorf("either --all or --job-id must be specified"))
			}

			if retryAll {
				jobIDs = nil // every failed job
			}
			failed, err := daemon.NewState(stateFile).Retry(jobIDs...)
			if err != nil {
				return fmt.Errorf("failed to save state: %w", err)
			}
			if daemon.IsDaemonRunning() == 0 {
				removeStartedTags(stateFile, jobIDs)
			}

			for _, job := range failed {
				fmt.Printf("Marked for retry: %s (%s)\n", job.JobName, job.JobID)
			}
			for _, id := range jobIDs {
				if !slices.ContainsFunc(failed, func(job *daemon.DownloadedJob) bool { return job.JobID == id }) {
					fmt.Printf("Not a failed download: %s\n", id)
				}
			}
			if len(failed) == 0 {
				fmt.Println("No failed downloads to retry.")
				return nil
			}
			fmt.Printf("\n%d job(s) marked for retry.\n", len(failed))

			fmt.Println("\nRun 'rescale-int daemon run --once' to retry immediately,")
			fmt.Println("or wait for the next scheduled poll if daemon is running.")

			return nil
		},
	}

	cmd.Flags().StringVar(&stateFile, "state-file", daemon.DefaultStateFilePath(), "Path to daemon state file")
	cmd.Flags().BoolVar(&retryAll, "all", false, "Retry all failed jobs")
	cmd.Flags().StringArrayVarP(&jobIDs, "job-id", "j", nil, "Job ID to retry (can be specified multiple times)")

	return cmd
}

// removeStartedTags takes the started tags this client left on the jobs named,
// or on every job when none is, off, saying which. One it cannot take off is
// reported, not fatal: the daemon tries again when it next polls.
func removeStartedTags(stateFile string, jobIDs []string) {
	var client *api.Client
	removed, err := daemon.NewState(stateFile).RemoveStarted(func(jobID, tag string) error {
		if client == nil {
			c, err := getAPIClientFn()
			if err != nil {
				return err
			}
			client = c
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return client.DeleteJobTag(ctx, jobID, tag)
	}, jobIDs...)
	for _, id := range removed {
		fmt.Printf("Took this client's started tag off job %s.\n", id)
	}
	if err != nil {
		fmt.Printf("%v; the daemon tries again when it next polls.\n", err)
	}
}

// newDaemonConfigCmd creates the 'daemon config' command group.
func newDaemonConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "View and manage daemon configuration",
		Long: `View and manage the daemon configuration file (daemon.conf).

The daemon configuration file stores settings for the auto-download service:
- Download folder
- Poll interval
- Job name filters
- Notification settings

Location:
  - Unix: ~/.config/rescale/daemon.conf
  - Windows: %APPDATA%\Rescale\Interlink\daemon.conf

Examples:
  # Show current configuration
  rescale-int daemon config show

  # Show config file path
  rescale-int daemon config path

  # Edit config in default editor
  rescale-int daemon config edit

  # Set a specific value
  rescale-int daemon config set download_folder /path/to/downloads
  rescale-int daemon config set poll_interval_minutes 10`,
	}

	cmd.AddCommand(newDaemonConfigShowCmd())
	cmd.AddCommand(newDaemonConfigPathCmd())
	cmd.AddCommand(newDaemonConfigEditCmd())
	cmd.AddCommand(newDaemonConfigSetCmd())
	cmd.AddCommand(newDaemonConfigInitCmd())
	cmd.AddCommand(newDaemonConfigValidateCmd())

	return cmd
}

// newDaemonConfigShowCmd creates the 'daemon config show' command.
func newDaemonConfigShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Display the current daemon configuration",
		Long: `Display the current daemon configuration.

Shows all settings from daemon.conf, or defaults if the file doesn't exist.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.LoadDaemonConfig("")
			if err != nil {
				return fmt.Errorf("failed to load config: %w", err)
			}

			path, _ := config.DefaultDaemonConfigPath()
			if _, err := os.Stat(path); os.IsNotExist(err) {
				fmt.Printf("Config file: %s (not created yet, showing defaults)\n\n", path)
			} else {
				fmt.Printf("Config file: %s\n\n", path)
			}

			fmt.Println("[daemon]")
			fmt.Printf("enabled = %t\n", cfg.Daemon.Enabled)
			fmt.Printf("download_folder = %s\n", cfg.Daemon.DownloadFolder)
			fmt.Printf("poll_interval_minutes = %d\n", cfg.Daemon.PollIntervalMinutes)
			fmt.Printf("use_job_name_dir = %t\n", cfg.Daemon.UseJobNameDir)
			fmt.Printf("max_concurrent = %d\n", cfg.Daemon.MaxConcurrent)
			fmt.Printf("lookback_days = %d\n", cfg.Daemon.LookbackDays)
			fmt.Printf("include_workspace_folders = %t\n", cfg.Daemon.IncludeWorkspaceFolders)
			fmt.Printf("flatten_folder_structure = %t\n", cfg.Daemon.FlattenFolderStructure)
			fmt.Println()

			fmt.Println("[filters]")
			fmt.Printf("name_prefix = %s\n", cfg.Filters.NamePrefix)
			fmt.Printf("name_contains = %s\n", cfg.Filters.NameContains)
			fmt.Printf("exclude = %s\n", cfg.Filters.Exclude)
			fmt.Println()

			fmt.Println("[eligibility]")
			fmt.Printf("auto_download_tag = %s\n", cfg.Eligibility.AutoDownloadTag)
			fmt.Println()
			fmt.Println("# Note: Mode (Enabled/Conditional/Disabled) is set per-job via the")
			fmt.Println("# 'Auto Download' custom field in Rescale workspace, not here.")
			fmt.Printf("# Started tag (hardcoded, cross-client lock): %s:<client>:<time>\n", config.StartedTag)
			fmt.Printf("# Downloaded tag (hardcoded): %s\n", config.DownloadedTag)
			fmt.Println()

			fmt.Println("[notifications]")
			fmt.Printf("enabled = %t\n", cfg.Notifications.Enabled)
			fmt.Printf("show_download_complete = %t\n", cfg.Notifications.ShowDownloadComplete)
			fmt.Printf("show_download_failed = %t\n", cfg.Notifications.ShowDownloadFailed)

			return nil
		},
	}
}

// newDaemonConfigPathCmd creates the 'daemon config path' command.
func newDaemonConfigPathCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "path",
		Short: "Show the daemon configuration file path",
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := config.DefaultDaemonConfigPath()
			if err != nil {
				return fmt.Errorf("failed to determine config path: %w", err)
			}
			fmt.Println(path)
			return nil
		},
	}
}

// newDaemonConfigEditCmd creates the 'daemon config edit' command.
func newDaemonConfigEditCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "edit",
		Short: "Open the daemon configuration file in your default editor",
		Long: `Open the daemon configuration file in your default editor.

Uses $EDITOR environment variable, or falls back to:
  - Unix: vi, nano
  - Windows: notepad`,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := config.DefaultDaemonConfigPath()
			if err != nil {
				return fmt.Errorf("failed to determine config path: %w", err)
			}

			// Create config with defaults if it doesn't exist
			if _, err := os.Stat(path); os.IsNotExist(err) {
				cfg := config.NewDaemonConfig()
				if err := config.SaveDaemonConfig(cfg, path); err != nil {
					return fmt.Errorf("failed to create config file: %w", err)
				}
				fmt.Printf("Created new config file: %s\n", path)
			}

			// Find editor
			editor := os.Getenv("EDITOR")
			if editor == "" {
				if runtime.GOOS == "windows" {
					editor = "notepad"
				} else {
					// Try common editors
					for _, e := range []string{"vim", "vi", "nano"} {
						if _, err := exec.LookPath(e); err == nil {
							editor = e
							break
						}
					}
					if editor == "" {
						return reporting.UsageError(fmt.Errorf("no editor found; set $EDITOR environment variable"))
					}
				}
			}

			// Open editor
			editCmd := exec.Command(editor, path)
			editCmd.Stdin = os.Stdin
			editCmd.Stdout = os.Stdout
			editCmd.Stderr = os.Stderr

			return editCmd.Run()
		},
	}
}

// newDaemonConfigSetCmd creates the 'daemon config set' command.
func newDaemonConfigSetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "set <key> <value>",
		Short: "Set a daemon configuration value",
		Long: `Set a specific configuration value in daemon.conf.

Available keys:
  [daemon]
    enabled                  - true/false
    download_folder          - absolute path to download directory
    poll_interval_minutes    - polling interval (1-1440)
    use_job_name_dir         - true/false
    max_concurrent           - concurrent downloads (` + fmt.Sprintf("%d-%d", constants.MinMaxConcurrent, constants.MaxMaxConcurrent) + `)
    lookback_days            - days to look back (1-365)
    include_workspace_folders - true/false (also scan workspace shared folders)
    flatten_folder_structure  - true/false (don't mirror folder tree)

  [filters]
    name_prefix              - job name prefix filter
    name_contains            - job name contains filter
    exclude                  - comma-separated exclude patterns

  [eligibility]
    auto_download_tag        - tag to check for jobs with "Conditional" mode

  [notifications]
    notifications_enabled    - true/false
    show_download_complete   - true/false
    show_download_failed     - true/false

A true/false setting also takes yes/no, on/off or 1/0, in any case;
anything else is refused.

Which jobs are downloaded (Enabled, Conditional or Disabled) is set per job
in the "Auto Download" custom field of your Rescale workspace, not here.

Examples:
  rescale-int daemon config set download_folder /path/to/downloads
  rescale-int daemon config set poll_interval_minutes 10
  rescale-int daemon config set auto_download_tag autodownload
  rescale-int daemon config set exclude "test,debug,scratch"`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			key := args[0]
			value := args[1]
			usage := func(format string, a ...any) error { return reporting.UsageError(fmt.Errorf(format, a...)) }

			// Load existing config
			cfg, err := config.LoadDaemonConfig("")
			if err != nil {
				return fmt.Errorf("failed to load config: %w", err)
			}

			// Set the value; the confirmation shows it as stored.
			var flag *bool // the true/false setting key names, if it names one
			switch key {
			// [daemon] section
			case "enabled":
				flag = &cfg.Daemon.Enabled
			case "download_folder":
				expanded, err := pathutil.ExpandHome(value)
				if err != nil {
					return usage("invalid path: %w", err)
				}
				if !filepath.IsAbs(expanded) {
					return usage("download_folder must be an absolute path, got %q", value)
				}
				absPath, err := pathutil.ResolveAbsolutePath(expanded)
				if err != nil {
					return usage("invalid path: %w", err)
				}
				cfg.Daemon.DownloadFolder, value = absPath, absPath
			case "poll_interval_minutes":
				var v int
				if _, err := fmt.Sscanf(value, "%d", &v); err != nil {
					return usage("invalid integer: %s", value)
				}
				if v < 1 || v > 1440 {
					return usage("poll_interval_minutes must be between 1 and 1440")
				}
				cfg.Daemon.PollIntervalMinutes, value = v, strconv.Itoa(v)
			case "use_job_name_dir":
				flag = &cfg.Daemon.UseJobNameDir
			case "max_concurrent":
				var v int
				if _, err := fmt.Sscanf(value, "%d", &v); err != nil {
					return usage("invalid integer: %s", value)
				}
				if err := config.CheckMaxConcurrent(v, "max_concurrent"); err != nil {
					return reporting.UsageError(err)
				}
				cfg.Daemon.MaxConcurrent, value = v, strconv.Itoa(v)
			case "lookback_days":
				var v int
				if _, err := fmt.Sscanf(value, "%d", &v); err != nil {
					return usage("invalid integer: %s", value)
				}
				if v < 1 || v > 365 {
					return usage("lookback_days must be between 1 and 365")
				}
				cfg.Daemon.LookbackDays, value = v, strconv.Itoa(v)
			case "include_workspace_folders":
				flag = &cfg.Daemon.IncludeWorkspaceFolders
			case "flatten_folder_structure":
				flag = &cfg.Daemon.FlattenFolderStructure

			// [filters] section
			case "name_prefix":
				cfg.Filters.NamePrefix = value
			case "name_contains":
				cfg.Filters.NameContains = value
			case "exclude":
				cfg.Filters.Exclude = value

			// [eligibility] section
			case "auto_download_tag":
				cfg.Eligibility.AutoDownloadTag = value
			case "correctness_tag": // backwards compatibility alias
				cfg.Eligibility.AutoDownloadTag = value
				fmt.Println("Note: 'correctness_tag' is deprecated, use 'auto_download_tag' instead")
			case "mode", "auto_download_value", "downloaded_tag":
				fmt.Printf("Note: %s is no longer a setting.\n", key)
				fmt.Println("Which jobs are downloaded is set per job in the 'Auto Download' custom field of your Rescale workspace.")
				return nil

			// [notifications] section
			case "notifications_enabled":
				flag = &cfg.Notifications.Enabled
			case "show_download_complete":
				flag = &cfg.Notifications.ShowDownloadComplete
			case "show_download_failed":
				flag = &cfg.Notifications.ShowDownloadFailed

			default:
				return usage("unknown setting %q; 'rescale-int daemon config set --help' lists them", key)
			}
			if flag != nil {
				switch strings.ToLower(value) {
				case "true", "1", "yes", "on":
					*flag = true
				case "false", "0", "no", "off":
					*flag = false
				default:
					return usage("%s must be true or false, got %q", key, value)
				}
				value = strconv.FormatBool(*flag)
			}

			// Save config
			if err := config.SaveDaemonConfig(cfg, ""); err != nil {
				return fmt.Errorf("failed to save config: %w", err)
			}

			fmt.Printf("Set %s = %s\n", key, value)
			return nil
		},
	}
}

// newDaemonConfigInitCmd creates the 'daemon config init' command.
func newDaemonConfigInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Create a new daemon configuration file with default values",
		Long: `Create a new daemon configuration file with default values.

If a config file already exists, this command will not overwrite it.
Use 'daemon config edit' to modify an existing config.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := config.DefaultDaemonConfigPath()
			if err != nil {
				return fmt.Errorf("failed to determine config path: %w", err)
			}

			// Check if file already exists
			if _, err := os.Stat(path); err == nil {
				fmt.Printf("Config file already exists: %s\n", path)
				fmt.Println("Use 'rescale-int daemon config edit' to modify it.")
				return nil
			}

			// Create with defaults
			cfg := config.NewDaemonConfig()
			if err := config.SaveDaemonConfig(cfg, path); err != nil {
				return fmt.Errorf("failed to create config file: %w", err)
			}

			fmt.Printf("Created config file: %s\n\n", path)
			fmt.Println("Default settings:")
			fmt.Printf("  Download folder: %s\n", cfg.Daemon.DownloadFolder)
			fmt.Printf("  Poll interval: %d minutes\n", cfg.Daemon.PollIntervalMinutes)
			fmt.Printf("  Max concurrent: %d\n", cfg.Daemon.MaxConcurrent)
			fmt.Printf("  Auto-download enabled: %t\n", cfg.Daemon.Enabled)
			fmt.Println()
			fmt.Println("Use 'rescale-int daemon config edit' to customize settings.")
			fmt.Println("Use 'rescale-int daemon config set <key> <value>' to set individual values.")

			return nil
		},
	}
}

// validateAutoDownloadSetup is the call 'daemon config validate' makes; a test
// replaces it.
var validateAutoDownloadSetup = (*api.Client).ValidateAutoDownloadSetup

// newDaemonConfigValidateCmd creates the 'daemon config validate' command.
func newDaemonConfigValidateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "validate",
		Short: "Validate auto-download workspace configuration",
		Long: `Validate that your Rescale workspace is properly configured for auto-download.

This command checks:
1. Whether custom fields are enabled for your workspace
2. Whether the required "Auto Download" custom field exists
3. Whether the optional "Auto Download Path" custom field exists

The auto-download daemon requires a custom field named "Auto Download" to be
configured in your Rescale workspace. The daemon recognizes exactly three
values, matched case-insensitively:

  Enabled      - download the job when it completes
  Conditional  - download only if the job also carries the tag named by
                 auto_download_tag in daemon.conf (default: autodownload)
  Disabled     - never auto-download the job

These values are fixed and cannot be changed in Interlink. A job whose field
is unset, or set to anything the daemon does not recognize, is skipped —
including near-misses such as "Enable" and "Disable".

To create the custom field:
1. Go to Rescale Platform → Workspace Settings → Custom Fields
2. Create a new Job custom field named "Auto Download"
3. Set Type to "Select" (Option List)
4. Add all three options: "Enabled", "Conditional", "Disabled"`,
		RunE: func(cmd *cobra.Command, args []string) error {
			// Load app config for API client
			cfg, err := loadConfig()
			if err != nil {
				return fmt.Errorf("failed to load config: %w", err)
			}

			// Create API client
			apiClient, err := api.NewClient(cfg)
			if err != nil {
				return fmt.Errorf("failed to create API client: %w", err)
			}

			fmt.Println("Validating auto-download workspace configuration...")
			fmt.Println()

			// Run validation
			ctx := cmd.Context()
			validation, err := validateAutoDownloadSetup(apiClient, ctx)
			if err != nil {
				return fmt.Errorf("validation failed: %w", err)
			}
			if !validation.CustomFieldsEnabled && len(validation.Errors) > 0 {
				// The workspace could not be read. The platform's answer, such
				// as a rejected key, decides whether that is reported.
				return fmt.Errorf("validation failed: %s", validation.Errors[0])
			}

			// Display results
			fmt.Printf("Custom Fields Enabled: %t\n", validation.CustomFieldsEnabled)
			fmt.Printf("'Auto Download' Field: %t\n", validation.HasAutoDownloadField)

			if validation.HasAutoDownloadField {
				fmt.Printf("  - Type: %s\n", validation.AutoDownloadFieldType)
				fmt.Printf("  - Section: %s\n", validation.AutoDownloadFieldSection)
				if len(validation.AvailableValues) > 0 {
					fmt.Printf("  - Values: %v\n", validation.AvailableValues)
				}
			}

			fmt.Printf("'Auto Download Path' Field: %t (optional)\n", validation.HasAutoDownloadPathField)
			fmt.Println()

			// Show errors
			if len(validation.Errors) > 0 {
				fmt.Println("ERRORS:")
				for _, e := range validation.Errors {
					fmt.Printf("  ✗ %s\n", e)
				}
				fmt.Println()
			}

			// Show warnings
			if len(validation.Warnings) > 0 {
				fmt.Println("WARNINGS:")
				for _, w := range validation.Warnings {
					fmt.Printf("  ⚠ %s\n", w)
				}
				fmt.Println()
			}

			// Summary
			if len(validation.Errors) == 0 && len(validation.Warnings) == 0 {
				fmt.Println("✓ Workspace is properly configured for auto-download.")
			} else if len(validation.Errors) == 0 {
				fmt.Println("✓ Workspace is configured for auto-download (with warnings).")
			} else {
				// What the workspace lacks is the user's to set up, not a
				// failure to report.
				fmt.Println("✗ Workspace needs configuration before auto-download can work.")
				return reporting.UsageError(fmt.Errorf("validation failed with %d error(s)", len(validation.Errors)))
			}

			return nil
		},
	}
}

// redactArgs returns a copy of args with --api-key values replaced by [REDACTED].
// Handles both "--api-key VALUE" (space-separated) and "--api-key=VALUE" (equals-joined).
func redactArgs(args []string) []string {
	redacted := make([]string, len(args))
	copy(redacted, args)
	for i := 0; i < len(redacted); i++ {
		if redacted[i] == "--api-key" && i+1 < len(redacted) {
			redacted[i+1] = "[REDACTED]"
		} else if strings.HasPrefix(redacted[i], "--api-key=") {
			redacted[i] = "--api-key=[REDACTED]"
		}
	}
	return redacted
}
