package core

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/events"
	inthttp "github.com/rescale/rescale-int/internal/http"
	"github.com/rescale/rescale-int/internal/localfs"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/pathutil"
	"github.com/rescale/rescale-int/internal/pur/pattern"
	"github.com/rescale/rescale-int/internal/pur/pipeline"
	"github.com/rescale/rescale-int/internal/pur/state"
	"github.com/rescale/rescale-int/internal/ratelimit"
	"github.com/rescale/rescale-int/internal/reporting"
	"github.com/rescale/rescale-int/internal/services"
	"github.com/rescale/rescale-int/internal/transfer/folder"
	"github.com/rescale/rescale-int/internal/util/glob"
	"github.com/rescale/rescale-int/internal/util/multipart"
)

// RunOptions groups PUR-specific pipeline options to avoid parameter creep.
type RunOptions struct {
	// CommonInputFiles are shared across every job in the batch, as
	// filescan.CommonFiles checked them; local files are uploaded once at
	// pipeline start.
	CommonInputFiles []string
	DecompressCommon bool
	RmTarOnSuccess   bool

	// UploadFolder is a remote folder path for the batch's uploads (tars and
	// common input files). Segments are created on demand under UploadFolderParent.
	// Empty means upload to UploadFolderParent directly.
	UploadFolder string

	// UploadFolderParent is the folder ID UploadFolder is resolved beneath.
	// Empty means My Library.
	UploadFolderParent string

	// FileTags are applied to every file the batch uploads. Best-effort:
	// tagging failures are logged, never fatal.
	FileTags []string

	// Config is the settings the caller checked before the run started; nil
	// means the engine's current ones.
	Config *config.Config
}

// syncUploaderAdapter wraps TransferService to implement pipeline.SyncUploader.
type syncUploaderAdapter struct {
	ts *services.TransferService
}

func (a *syncUploaderAdapter) UploadFileSync(ctx context.Context, params pipeline.SyncUploadParams) (*models.CloudFile, error) {
	return a.ts.UploadFileSync(ctx, services.TransferRequest{
		Type:        services.TransferTypeUpload,
		Source:      params.LocalPath,
		Dest:        params.FolderID,
		Name:        params.Name,
		SourceLabel: params.SourceLabel,
		BatchID:     params.BatchID,
		BatchLabel:  params.BatchLabel,
		Tags:        params.Tags,
	}, services.UploadFileSyncParams{
		ExtraProgressCallback: params.ExtraProgressCallback,
	})
}

// RunContext tracks metadata about an active pipeline run.
type RunContext struct {
	RunID     string    // Unique identifier for this run
	StartTime time.Time // When the run started
}

// Engine is the main orchestrator for PUR operations with GUI support
type Engine struct {
	// config is the current settings. The struct is never written to: a change
	// replaces it, so whoever holds it keeps the settings it started with.
	config    *config.Config
	state     *state.Manager
	eventBus  *events.EventBus
	apiClient *api.Client
	cancel    context.CancelFunc
	mu        sync.RWMutex

	runCtx   *RunContext
	runCtxMu sync.RWMutex

	transferService *services.TransferService
	fileService     *services.FileService
}

// NewEngine creates a new engine instance with a copy of cfg as its settings.
func NewEngine(cfg *config.Config) (*Engine, error) {
	if cfg == nil {
		// LoadConfigCSV with empty string returns default config
		var err error
		cfg, err = config.LoadConfigCSV("")
		if err != nil {
			return nil, fmt.Errorf("failed to create default config: %w", err)
		}
	}
	own := *cfg

	// Create API client
	apiClient, err := api.NewClient(&own)
	if err != nil {
		return nil, fmt.Errorf("failed to create API client: %w", err)
	}

	// Create event bus
	eventBus := events.NewEventBus(10000) // Increased buffer for rapid events

	transferService := services.NewTransferService(apiClient, eventBus, services.TransferServiceConfig{})
	fileService := services.NewFileService(apiClient)

	return &Engine{
		config:          &own,
		eventBus:        eventBus,
		apiClient:       apiClient,
		transferService: transferService,
		fileService:     fileService,
	}, nil
}

// GetConfig returns a copy of the current settings: all of them as one change
// left them, whatever changes next.
func (e *Engine) GetConfig() *config.Config {
	e.mu.RLock()
	defer e.mu.RUnlock()
	cfg := *e.config
	return &cfg
}

// ChangeConfig replaces the settings with a copy that change has edited, so
// that a reader sees all of a change or none of it. change runs under the
// engine's lock: it must be quick, and replace a list rather than edit it.
//
// It reports whether the settings now ask for another API client than the one
// in use, which the caller then gets from RefreshAPIClient. After a refresh that
// failed, the same settings ask again.
func (e *Engine) ChangeConfig(change func(cfg *config.Config)) (needsAPIClient bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	next := *e.config
	change(&next)
	needsAPIClient = !sameAPIClient(e.apiClient.GetConfig(), &next)
	e.config = &next
	return needsAPIClient
}

// sameAPIClient reports whether an API client built from a serves b too: it and
// the storage clients read these settings from it and no others.
func sameAPIClient(a, b *config.Config) bool {
	return a.APIKey == b.APIKey &&
		a.APIBaseURL == b.APIBaseURL &&
		a.ProxyMode == b.ProxyMode &&
		a.ProxyHost == b.ProxyHost &&
		a.ProxyPort == b.ProxyPort &&
		a.ProxyUser == b.ProxyUser &&
		a.ProxyPassword == b.ProxyPassword &&
		a.NoProxy == b.NoProxy &&
		a.ProxyWarmup == b.ProxyWarmup
}

// ErrClientNotCurrent is why a run does not start while the API client in use
// was built from other connection settings than the run's: it would go to the
// account, platform or proxy of the settings before. The error that wraps it
// says what to do, which depends on when the settings were changed.
var ErrClientNotCurrent = reporting.UsageError(errors.New("the connection settings were changed"))

// ClientServes returns an ErrClientNotCurrent unless the API client in use was
// built from cfg's connection settings. It was not while the client for a
// change is being built, or after that failed.
func (e *Engine) ClientServes(cfg *config.Config) error {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if !sameAPIClient(e.apiClient.GetConfig(), cfg) {
		return fmt.Errorf("%w and the new ones are not in use yet: "+
			"wait a moment and start again, or apply them again in the Setup tab", ErrClientNotCurrent)
	}
	return nil
}

// RefreshAPIClient builds an API client from the current settings and switches
// the engine to it. No lock is held while it is built: api.NewClient can take 15
// seconds or more as a proxy warms up, and everything that calls GetConfig or
// API would freeze for as long.
//
// Settings can be replaced while their client is built. It is then of no use
// and dropped, and that it could not be built is no error: the settings that
// replaced them have a refresh of their own, or their client is still in use.
// Nor is it one when the client in use serves the same settings by then: they
// were applied twice, and the other refresh succeeded.
func (e *Engine) RefreshAPIClient() error {
	cfg := e.GetConfig()
	apiClient, err := api.NewClient(cfg)
	if err != nil {
		if !sameAPIClient(cfg, e.GetConfig()) || e.ClientServes(cfg) == nil {
			return nil
		}
		return fmt.Errorf("failed to create API client: %w", err)
	}
	if !e.useAPIClient(apiClient) {
		return nil
	}

	e.publishLog(events.InfoLevel, "Configuration updated", "", "")

	// The user's email for the event, best effort: waits at most 5 seconds.
	var email string
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if profile, err := apiClient.GetUserProfile(ctx); err == nil {
		email = profile.Email
	}

	e.eventBus.Publish(&events.ConfigChangedEvent{
		BaseEvent: events.BaseEvent{
			EventType: events.EventConfigChanged,
			Time:      time.Now(),
		},
		Source: "config_update",
		Email:  email,
	})

	return nil
}

// useAPIClient switches the engine to apiClient, unless the settings it was
// built from have changed since: the refresh of that change brings the client
// for them, and a slower one must not undo it.
func (e *Engine) useAPIClient(apiClient *api.Client) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !sameAPIClient(apiClient.GetConfig(), e.config) {
		return false
	}
	e.apiClient = apiClient
	e.transferService.SetAPIClient(apiClient)
	e.fileService.SetAPIClient(apiClient)

	// Re-registered with each client so the hook always points at the current one.
	ratelimit.GlobalStore().SetStaleConnectionCleanup(func() {
		apiClient.CloseIdleConnections()  // API client transport
		inthttp.CloseAllIdleConnections() // S3 + Azure provider transports
	})
	return true
}

// Events returns the event bus for subscriptions
func (e *Engine) Events() *events.EventBus {
	return e.eventBus
}

// API returns the API client for direct API calls
// This is used by the GUI file browser and other components that need direct API access
func (e *Engine) API() *api.Client {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.apiClient
}

// TransferService returns the transfer service for upload/download operations.
func (e *Engine) TransferService() *services.TransferService {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.transferService
}

// FileService returns the file service for file/folder operations.
func (e *Engine) FileService() *services.FileService {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.fileService
}

// reDirNumber matches the first run of digits in a run directory's base name.
var reDirNumber = regexp.MustCompile(`\d+`)

// ScanOptions contains options for directory scanning
type ScanOptions struct {
	Pattern           string
	Recursive         bool
	IncludeHidden     bool
	StartIndex        int
	IteratePatterns   bool
	ValidationPattern string
	RunSubpath        string   // Subpath to navigate before finding runs (e.g., "Simcodes/Powerflow")
	PartDirs          []string // Scan root; only the first entry is read, empty means the current directory
	TarSubpath        string   // Subdirectory within each Run_* to tar (optional)
}

// rejectResidualTokens fails a scanned spec that still carries a {{...}}
// placeholder.
//
// Folder scans substitute nothing — they pair one template with one directory
// each — so a template written for file-scan or DOE mode is a mode mix-up, not
// a value that failed to resolve. Naming the offending placeholder and the two
// modes that do substitute is the whole fix the user needs.
func rejectResidualTokens(job models.JobSpec) error {
	if residual := pattern.ExtractTokens(job.Command); len(residual) > 0 {
		return fmt.Errorf("command contains {{%s}}, which a folder scan does not substitute; "+
			"use 'pur scan-files' for per-file placeholders or 'pur doe' for swept parameters",
			residual[0])
	}
	if residual := pattern.ExtractTokens(job.JobName); len(residual) > 0 {
		return fmt.Errorf("job name contains {{%s}}, which a folder scan does not substitute; "+
			"use 'pur scan-files' for per-file placeholders or 'pur doe' for swept parameters",
			residual[0])
	}
	return nil
}

// ScanToSpecs generates job specs from a directory scan, without writing CSV.
func (e *Engine) ScanToSpecs(template models.JobSpec, opts ScanOptions) ([]models.JobSpec, error) {
	e.publishLog(events.InfoLevel, "Starting in-memory directory scan...", "scan", "")
	e.publishLog(events.InfoLevel, fmt.Sprintf("Using template: %s", template.JobName), "scan", "")

	validationPattern := opts.ValidationPattern

	scanRoot := ""
	if len(opts.PartDirs) > 0 {
		scanRoot = opts.PartDirs[0]
	} else {
		scanRoot, _ = os.Getwd()
	}

	// Navigate through run_subpath if specified
	if opts.RunSubpath != "" {
		scanRoot = filepath.Join(scanRoot, opts.RunSubpath)
		if _, err := os.Stat(scanRoot); os.IsNotExist(err) {
			return nil, fmt.Errorf("subpath '%s' not found", opts.RunSubpath)
		}
		e.publishLog(events.InfoLevel, fmt.Sprintf("Scanning run directories under subpath: %s", opts.RunSubpath), "scan", "")
	}

	e.publishLog(events.InfoLevel, fmt.Sprintf("Scanning directory: %s (pattern: %s)", scanRoot, opts.Pattern), "scan", "")

	var dirs []string
	if opts.Recursive {
		// Recursive mode - walk directory tree.
		// Uses WalkDir instead of Walk to avoid per-entry os.Stat syscalls.
		err := filepath.WalkDir(scanRoot, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				// Skip hidden directories unless specified
				if !opts.IncludeHidden && localfs.IsHidden(path) && path != scanRoot {
					return filepath.SkipDir
				}
				// Check if this directory matches the pattern
				matched, matchErr := filepath.Match(opts.Pattern, filepath.Base(path))
				if matchErr == nil && matched && path != scanRoot {
					dirs = append(dirs, path)
					// SkipDir: intentionally stop descending into matched directories.
					// Run directories (e.g., Run_*) are expected to be siblings, not nested.
					// This avoids walking the full contents of each matched directory,
					// which is the primary source of slow recursive scans.
					return filepath.SkipDir
				}
			}
			return nil
		})
		if err != nil {
			e.publishLog(events.ErrorLevel, fmt.Sprintf("Failed to walk directory: %v", err), "scan", "")
			return nil, fmt.Errorf("failed to walk directory tree: %w", err)
		}
	} else {
		// Non-recursive mode - single level glob
		matches, err := glob.UnderRoot(scanRoot, opts.Pattern)
		if err != nil {
			e.publishLog(events.ErrorLevel, fmt.Sprintf("Failed to glob: %v", err), "scan", "")
			return nil, err
		}
		// Filter to directories only
		for _, match := range matches {
			info, err := os.Stat(match)
			if err == nil && info.IsDir() {
				if !opts.IncludeHidden && localfs.IsHidden(match) {
					continue
				}
				dirs = append(dirs, match)
			}
		}
	}

	e.publishLog(events.InfoLevel, fmt.Sprintf("Found %d directories matching pattern", len(dirs)), "scan", "")

	// Validate directories if validation pattern specified
	var validDirs []string
	if validationPattern != "" {
		e.publishLog(events.InfoLevel, fmt.Sprintf("Validating directories (pattern: %s)", validationPattern), "scan", "")
		for _, dir := range dirs {
			if multipart.ValidateRunDirectory(dir, validationPattern) {
				validDirs = append(validDirs, dir)
			} else {
				e.publishLog(events.DebugLevel, fmt.Sprintf("Skipped %s (no matching file)", filepath.Base(dir)), "scan", "")
			}
		}
		if len(validDirs) == 0 {
			return nil, fmt.Errorf("no directories found matching validation pattern '%s'", validationPattern)
		}
		e.publishLog(events.InfoLevel, fmt.Sprintf("Valid directories after validation: %d/%d", len(validDirs), len(dirs)), "scan", "")
	} else {
		validDirs = dirs
	}

	sort.Strings(validDirs)

	baseJobName := strings.TrimSuffix(template.JobName, "_1")

	// Generate JobSpecs directly (instead of CSV rows)
	var jobs []models.JobSpec
	for i, dir := range validDirs {
		dirNum := i + opts.StartIndex

		// Extract directory number if using default start index
		if opts.StartIndex == 1 {
			if match := reDirNumber.FindString(filepath.Base(dir)); match != "" {
				if num, err := strconv.Atoi(match); err == nil {
					dirNum = num
				}
			}
		}

		// Create job from template
		job := template

		// Each generated job archives the directory found for it; a file-scan
		// template's list would take precedence and give them all the same inputs.
		job.LocalInputFiles = nil

		// Normalize directory path to absolute
		if absPath, err := pathutil.ResolveAbsolutePath(dir); err == nil {
			job.Directory = absPath
		} else {
			job.Directory = dir
		}

		job.JobName = fmt.Sprintf("%s_%d", baseJobName, dirNum)

		// Iterate command patterns if requested
		if opts.IteratePatterns {
			job.Command = pattern.IterateCommandPatterns(template.Command, dirNum)
		}

		if opts.TarSubpath != "" {
			job.TarSubpath = opts.TarSubpath
		}

		// A folder scan copies the command through and only numbers the name, so
		// anything still in braces here reaches the platform verbatim: the job
		// runs "solve {{base}}.inp" and fails on the cluster. Checked on the
		// built spec rather than the template because the command can still be
		// rewritten above.
		if err := rejectResidualTokens(job); err != nil {
			e.publishLog(events.ErrorLevel, err.Error(), "scan", "")
			return nil, err
		}

		jobs = append(jobs, job)
	}

	e.publishLog(events.InfoLevel, fmt.Sprintf("Generated %d jobs in memory", len(jobs)), "scan", "")
	return jobs, nil
}

// RunFromSpecsWithOptions executes the pipeline from an in-memory job list with
// additional PUR options (extra input files, decompress flag, tar cleanup).
//
// The GUI already shows the run by then (StartRun) and reads one that ends with
// no job failed as completed. So a run that is refused, or whose set-up fails,
// ends as one that fails later does: its jobs failed, each with the reason, a
// completion event and a log line.
func (e *Engine) RunFromSpecsWithOptions(ctx context.Context, jobs []models.JobSpec, stateFile string, opts RunOptions) error {
	e.mu.Lock()
	ctx, e.cancel = context.WithCancel(ctx)
	// Safety fallback — if state wasn't already initialized by StartRun()
	if e.state == nil {
		e.state = state.NewManager(stateFile)
	}
	st := e.state
	e.mu.Unlock()

	startTime := time.Now()
	err := e.runPipeline(ctx, st, jobs, opts)
	duration := time.Since(startTime)

	if err != nil && ctx.Err() == nil {
		e.failWaitingJobs(st, jobs, err)
	}

	// Emit completion event
	stats := e.publishComplete(duration)

	// Only report if all jobs failed, not cancelled, and there were jobs to run,
	// on the first job error that warrants a report: the pipeline's roll-up
	// names no cause, and a job an upload lock refused is the user's to act on.
	if stats.Failed > 0 && stats.Completed == 0 && ctx.Err() == nil {
		reporting.ClassifyAndPublish(e.eventBus, err, reporting.CategoryPURPipeline, "run")
	}

	// A stopped run reads as stopped whatever the pipeline returned: nil, or
	// the error of the common-file upload the stop cut off.
	switch {
	case ctx.Err() != nil:
		e.publishLog(events.InfoLevel, "Pipeline stopped by user", "run", "")
	case err != nil:
		e.publishLog(events.ErrorLevel, fmt.Sprintf("Pipeline error: %v", err), "run", "")
	default:
		e.publishLog(events.InfoLevel, fmt.Sprintf("Pipeline completed successfully in %s", duration.Round(time.Second)), "run", "")
	}
	return err
}

// failWaitingJobs fails each job the run ended without starting, with err as
// the reason: the run was refused, or its set-up or a common input file failed.
// A single job has no row until its pipeline starts, so one is made for it.
func (e *Engine) failWaitingJobs(st *state.Manager, jobs []models.JobSpec, err error) {
	var waiting []*models.JobState
	for i, job := range jobs {
		row := st.GetState(i + 1)
		if row == nil {
			row = st.InitializeState(i+1, job.JobName, job.Directory)
		}
		if row.SubmitStatus == "pending" {
			row.SubmitStatus, row.ErrorMessage = "failed", err.Error()
			waiting = append(waiting, row)
		}
	}
	if len(waiting) == 0 {
		return
	}
	if saveErr := st.UpdateState(waiting...); saveErr != nil {
		e.publishLog(events.WarnLevel, fmt.Sprintf("Failed to save the run's state: %v", saveErr), "run", "")
	}
	for _, row := range waiting {
		e.eventBus.Publish(&events.StateChangeEvent{
			BaseEvent:    events.BaseEvent{EventType: events.EventStateChange, Time: time.Now()},
			JobName:      row.JobName,
			Stage:        "submit",
			NewStatus:    "failed",
			ErrorMessage: row.ErrorMessage,
		})
	}
}

// runPipeline sets the run up and runs it to its end.
func (e *Engine) runPipeline(ctx context.Context, st *state.Manager, jobs []models.JobSpec, opts RunOptions) error {
	// The upload folder and the jobs go through the client that is checked here:
	// the settings can change meanwhile, and a client read again would be the new
	// account's. Uploads, of archives and of common input files, do not: the
	// transfer service sends each through the client in use when it starts.
	e.mu.RLock()
	cfg, apiClient := opts.Config, e.apiClient
	if cfg == nil {
		cfg = e.config
	}
	e.mu.RUnlock()

	if cfg.APIKey == "" {
		return reporting.UsageError(errors.New("API key not configured - please enter your API key in the Setup tab and click 'Apply Changes' before running jobs"))
	}
	if !sameAPIClient(apiClient.GetConfig(), cfg) {
		// The caller checked cfg with ClientServes, so a client for newer
		// settings has come into use since.
		return fmt.Errorf("%w after this run was checked: start it again", ErrClientNotCurrent)
	}

	if len(jobs) == 0 {
		return reporting.UsageError(errors.New("no jobs provided"))
	}

	e.publishLog(events.InfoLevel, fmt.Sprintf("Starting pipeline with %d jobs (in-memory, with options)...", len(jobs)), "run", "")

	// Resolve the upload folder path to an ID before any upload starts, so a bad
	// path fails the run up front rather than after tarring has begun. It is one
	// API round trip per path segment, so no lock is held: everything that calls
	// GetConfig or API would freeze for as long.
	var uploadFolderID string
	if opts.UploadFolder != "" || opts.UploadFolderParent != "" {
		var err error
		uploadFolderID, err = folder.ResolveOrCreatePath(ctx, apiClient, opts.UploadFolderParent, opts.UploadFolder)
		if err != nil {
			return fmt.Errorf("failed to resolve upload folder: %w", err)
		}
		e.publishLog(events.InfoLevel, fmt.Sprintf("Uploads target folder %s", uploadFolderID), "run", "")
	}

	// Create pipeline directly from JobSpecs with shared state manager and extra input files
	pip, err := pipeline.NewPipeline(cfg, apiClient, jobs, pipeline.PipelineOptions{
		ExistingState:    st,
		CommonInputFiles: opts.CommonInputFiles,
		DecompressCommon: opts.DecompressCommon,
		UploadFolderID:   uploadFolderID,
		FileTags:         opts.FileTags,
		RmTarOnSuccess:   opts.RmTarOnSuccess,
	})
	if err != nil {
		return fmt.Errorf("failed to create pipeline: %w", err)
	}

	pip.SetSyncUploader(&syncUploaderAdapter{ts: e.transferService})

	pip.SetLogCallback(func(level, message, stage, jobName string) {
		var eventLevel events.LogLevel
		switch level {
		case "DEBUG":
			eventLevel = events.DebugLevel
		case "INFO":
			eventLevel = events.InfoLevel
		case "WARN":
			eventLevel = events.WarnLevel
		case "ERROR":
			eventLevel = events.ErrorLevel
		default:
			eventLevel = events.InfoLevel
		}
		e.publishLog(eventLevel, message, stage, jobName)
	})

	pip.SetStateChangeCallback(func(jobName, stage, newStatus, jobID, errorMessage string, uploadProgress float64) {
		e.publishLog(events.DebugLevel, fmt.Sprintf("[DEBUG] StateChangeCallback: job=%s, stage=%s, status=%s, progress=%.2f",
			jobName, stage, newStatus, uploadProgress), "engine", "")

		if stage == "upload" && uploadProgress > 0 {
			st.UpdateUploadProgressByName(jobName, uploadProgress)
		}

		e.eventBus.Publish(&events.StateChangeEvent{
			BaseEvent: events.BaseEvent{
				EventType: events.EventStateChange,
				Time:      time.Now(),
			},
			JobName:        jobName,
			Stage:          stage,
			NewStatus:      newStatus,
			JobID:          jobID,
			ErrorMessage:   errorMessage,
			UploadProgress: uploadProgress,
		})
	})

	return pip.Run(ctx)
}

// Stop cancels any running operations
func (e *Engine) Stop() {
	e.mu.RLock()
	cancel := e.cancel
	e.mu.RUnlock()

	if cancel != nil {
		e.publishLog(events.InfoLevel, "Stopping pipeline...", "", "")
		cancel()
	}
}

// GetState returns the current state
func (e *Engine) GetState() *state.Manager {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.state
}

// EnsureSingleJobState idempotently creates the single-job state row at
// index 1. Callers use this before driving upload progress outside the
// pipeline loop (e.g. Single Job localFiles mode, where files are uploaded
// via TransferService before RunFromSpecsWithOptions is invoked). The pipeline
// feeder's state==nil check will see the existing row and skip its own
// InitializeState call.
func (e *Engine) EnsureSingleJobState(jobName string) {
	e.mu.RLock()
	sm := e.state
	e.mu.RUnlock()
	if sm == nil {
		return
	}
	if sm.GetState(1) == nil {
		sm.InitializeState(1, jobName, "")
	}
}

// ReportUploadProgress publishes per-job upload progress/state for uploads
// that run outside the pipeline loop (Single Job localFiles). Caller must
// have called EnsureSingleJobState first for terminal statuses to persist.
//
// status "in_progress" updates only transient UploadProgress; the state
// manager's UploadStatus stays at its initialized value ("pending"). The
// UI sees the transition to "in_progress" via the published
// StateChangeEvent, and the runStore polling merge is guarded against
// pending-over-in_progress downgrade. This mirrors PUR's existing pattern.
//
// Terminal statuses "success"/"failed" persist UploadStatus + error via
// UpdateState so the pipeline InputFiles skip branch preserves them
// instead of overwriting to "skipped".
func (e *Engine) ReportUploadProgress(jobName string, fraction float64, status, errMsg string) {
	e.mu.RLock()
	sm := e.state
	e.mu.RUnlock()
	if sm != nil {
		if status == "in_progress" {
			sm.UpdateUploadProgressByName(jobName, fraction)
		} else {
			found := false
			for _, js := range sm.GetAllStates() {
				if js.JobName == jobName {
					js.UploadStatus = status
					js.UploadProgress = fraction
					if errMsg != "" {
						js.ErrorMessage = errMsg
					}
					sm.UpdateState(js)
					found = true
					break
				}
			}
			if !found {
				e.publishLog(events.WarnLevel,
					fmt.Sprintf("ReportUploadProgress: no state row for %q (missing EnsureSingleJobState?)", jobName),
					"upload", jobName)
			}
		}
	}
	e.eventBus.Publish(&events.StateChangeEvent{
		BaseEvent: events.BaseEvent{
			EventType: events.EventStateChange,
			Time:      time.Now(),
		},
		JobName:        jobName,
		Stage:          "upload",
		NewStatus:      status,
		UploadProgress: fraction,
		ErrorMessage:   errMsg,
	})
}

// ============================================================================
// Run Context Management
// These methods provide GUI state synchronization for pipeline runs.
// ============================================================================

// StartRun initializes a new run context. Returns error if a run is already active.
// The caller is responsible for starting the actual pipeline execution.
// Also initializes the state manager here (before the goroutine) so that
// GetState()/GetRunStats() is never nil while a run is active.
func (e *Engine) StartRun(runID, stateFile string, totalJobs int) error {
	e.runCtxMu.Lock()
	defer e.runCtxMu.Unlock()

	if e.runCtx != nil {
		return fmt.Errorf("a run is already in progress (ID: %s)", e.runCtx.RunID)
	}

	e.runCtx = &RunContext{
		RunID:     runID,
		StartTime: time.Now(),
	}

	// Initialize state manager eagerly so it's available before the pipeline goroutine starts.
	e.mu.Lock()
	e.state = state.NewManager(stateFile)
	e.mu.Unlock()

	e.publishLog(events.InfoLevel, fmt.Sprintf("Started run %s with %d jobs", runID, totalJobs), "run", "")
	return nil
}

// GetRunContext returns a copy of the current run context, or nil if no run is active.
func (e *Engine) GetRunContext() *RunContext {
	e.runCtxMu.RLock()
	defer e.runCtxMu.RUnlock()

	if e.runCtx == nil {
		return nil
	}

	// Return a copy to prevent external modification
	return &RunContext{
		RunID:     e.runCtx.RunID,
		StartTime: e.runCtx.StartTime,
	}
}

// IsRunActive returns true if a pipeline run is currently active.
func (e *Engine) IsRunActive() bool {
	e.runCtxMu.RLock()
	defer e.runCtxMu.RUnlock()
	return e.runCtx != nil
}

// EndRun clears the run context. Called when a run completes or is cancelled.
func (e *Engine) EndRun() {
	e.runCtxMu.Lock()
	defer e.runCtxMu.Unlock()

	if e.runCtx != nil {
		e.publishLog(events.InfoLevel, fmt.Sprintf("Ended run %s", e.runCtx.RunID), "run", "")
		e.runCtx = nil
	}
}

// ResetRun cancels any active run and clears all run state.
func (e *Engine) ResetRun() {
	// Cancel any running context first
	e.mu.RLock()
	cancel := e.cancel
	e.mu.RUnlock()
	if cancel != nil {
		cancel()
	}

	// Clear run context
	e.runCtxMu.Lock()
	e.runCtx = nil
	e.runCtxMu.Unlock()

	// Clear state manager
	e.mu.Lock()
	e.state = nil
	e.mu.Unlock()

	e.publishLog(events.InfoLevel, "Run state reset", "run", "")
}

// GetRunStats returns current job statistics for the active run.
// Returns zeros if no run is active.
func (e *Engine) GetRunStats() (total, completed, failed, pending, unconfirmed int) {
	stats := e.getJobStats()
	return stats.Total, stats.Completed, stats.Failed, stats.Pending, stats.Unconfirmed
}

// Private helper methods

func (e *Engine) publishLog(level events.LogLevel, message, stage, jobName string) {
	// Write to stdout directly (not log.Printf) to avoid double-publish
	// when TeeWriter is active on stdlib log.
	fmt.Printf("[%s] %s\n", level.String(), reporting.RedactSecrets(message))

	e.eventBus.PublishLog(level, message, stage, jobName)
}

type jobStats struct {
	Total     int
	Completed int
	Failed    int
	Pending   int
	// Unconfirmed counts jobs the platform may or may not hold: their creation
	// was neither confirmed nor refused, so they are not done, not failed and
	// not waiting for this run to do anything more with them.
	Unconfirmed int
}

// IsUnconfirmedCreate reports whether a SubmitStatus means the job's creation
// was never resolved either way: a job left between the create-intent
// checkpoint and the platform's answer means the same as an indeterminate one.
//
// This is the status half of the rule only. A caller holding the whole record
// classifies it with state.MayAlreadyExist, which also requires that no job ID
// came back — the platform naming the job is what resolves the ambiguity.
func IsUnconfirmedCreate(submitStatus string) bool {
	return submitStatus == state.SubmitStatusIndeterminate || submitStatus == state.SubmitStatusCreating
}

// publishComplete emits the run's completion event and returns the statistics it reported.
func (e *Engine) publishComplete(duration time.Duration) jobStats {
	stats := e.getJobStats()

	e.eventBus.Publish(&events.CompleteEvent{
		BaseEvent: events.BaseEvent{
			EventType: events.EventComplete,
			Time:      time.Now(),
		},
		TotalJobs:       stats.Total,
		SuccessJobs:     stats.Completed,
		FailedJobs:      stats.Failed,
		UnconfirmedJobs: stats.Unconfirmed,
		Duration:        duration,
	})

	return stats
}

// getJobStats returns pipeline job statistics from the run's job states. It is the
// one classification of SubmitStatus: GetRunStats and the completion event both read it.
func (e *Engine) getJobStats() jobStats {
	e.mu.RLock()
	st := e.state
	e.mu.RUnlock()

	stats := jobStats{}
	if st == nil {
		return stats
	}

	jobs := st.GetAllStates()
	stats.Total = len(jobs)

	for _, job := range jobs {
		switch {
		case job.SubmitStatus == "success" || job.SubmitStatus == "completed":
			stats.Completed++
		case job.SubmitStatus == "failed":
			stats.Failed++
		case job.SubmitStatus == "skipped":
			stats.Completed++ // create-only mode
		case state.MayAlreadyExist(job):
			stats.Unconfirmed++
		default:
			if job.TarStatus == "failed" || job.UploadStatus == "failed" {
				stats.Failed++
			} else {
				stats.Pending++
			}
		}
	}

	return stats
}
