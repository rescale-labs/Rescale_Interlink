package pipeline

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cloud"
	"github.com/rescale/rescale-int/internal/cloud/upload"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/constants"
	inthttp "github.com/rescale/rescale-int/internal/http"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/pathutil"
	"github.com/rescale/rescale-int/internal/pur/state"
	"github.com/rescale/rescale-int/internal/ratelimit"
	"github.com/rescale/rescale-int/internal/reporting"
	"github.com/rescale/rescale-int/internal/resources"
	"github.com/rescale/rescale-int/internal/transfer"
	"github.com/rescale/rescale-int/internal/util/tags"
	"github.com/rescale/rescale-int/internal/util/tar"
)

// AnalysisResolver abstracts the API call used by resolveAnalysisVersions.
// This allows tests to inject a fast mock instead of calling the real API.
type AnalysisResolver interface {
	GetAnalyses(ctx context.Context) ([]models.Analysis, error)
}

// SyncUploader abstracts synchronous file upload with transfer queue visibility.
// CLI mode passes nil (falls back to direct upload).
type SyncUploader interface {
	// UploadFileSync uploads a file synchronously and returns the cloud file result.
	// The upload is tracked in the transfer queue (visible in Transfers tab).
	UploadFileSync(ctx context.Context, params SyncUploadParams) (*models.CloudFile, error)
}

// SyncUploadParams contains parameters for SyncUploader.UploadFileSync.
// Uses primitive types to keep the pipeline testable without importing services.
type SyncUploadParams struct {
	LocalPath             string                 // Path to the local file
	FolderID              string                 // Destination folder ID (empty = root)
	Name                  string                 // Display name
	SourceLabel           string                 // "PUR", "SingleJob", "FileBrowser"
	BatchID               string                 // Batch grouping ID
	BatchLabel            string                 // Batch display label
	ExtraProgressCallback func(progress float64) // Pipeline's own progress reporting
	Tags                  []string               // Applied after upload (non-fatal on failure)
}

// ProgressCallback is called when job progress updates
type ProgressCallback func(completed, total int, stage string, jobName string)

// LogCallback is called when a log message is generated
type LogCallback func(level string, message string, stage string, jobName string)

// StateChangeCallback is called when a job's state changes
// uploadProgress is 0.0-1.0 and only used for upload stage, 0.0 for other stages
type StateChangeCallback func(jobName, stage, newStatus, jobID, errorMessage string, uploadProgress float64)

// Pipeline orchestrates the parallel tar/upload/job workflow
type Pipeline struct {
	cfg              *config.Config
	apiClient        *api.Client
	analysisResolver AnalysisResolver // For version resolution (defaults to apiClient)
	stateMgr         *state.Manager
	jobs             []models.JobSpec
	tempDir          string
	multiPartMode    bool
	skipTarUpload    bool // true for submit-existing: skip tar/upload, go directly to job creation

	// Shared files attached to all jobs (from --common-input-files)
	commonInputFiles []string // PipelineOptions.CommonInputFiles; resolved in ResolveSharedFiles
	sharedFileIDs    []string // Resolved file IDs (after upload of local paths)
	decompressCommon bool     // Whether to decompress shared files on cluster

	// Upload destination and tagging (applies to tars and common input files)
	uploadFolderID string   // Target folder for uploads ("" = My Library)
	fileTags       []string // Tags applied to every file this pipeline uploads

	// Cleanup options
	rmTarOnSuccess bool // Delete local tar file after successful upload

	// Create the jobs a previous run could not confirm; see
	// PipelineOptions.RecreateIndeterminate.
	recreateIndeterminate bool

	// Resource and transfer management
	resourceMgr *resources.Manager
	transferMgr *transfer.Manager

	// Worker pools
	tarWorkers    int
	uploadWorkers int
	jobWorkers    int

	// Channels
	tarQueue    chan *workItem
	uploadQueue chan *workItem
	jobQueue    chan *workItem

	// Synchronization for safe channel close
	feederDone      chan struct{}
	closeUploadOnce sync.Once
	closeJobOnce    sync.Once

	// Concurrent version resolution
	versionsResolved chan struct{}
	resolvedVersions map[string]string // "analysisCode:displayVersion" -> versionCode

	// Progress tracking
	mu            sync.Mutex
	activeWorkers map[string]int
	completedJobs int
	totalJobs     int
	jobErrs       []error // each failed job's error, which a report on the run weighs

	// Phase timing
	pipelineStart time.Time
	firstTarOnce  sync.Once

	// Logged once rather than per job, since the setting is batch-wide and the
	// notice would otherwise repeat for every job in a file-scan batch.
	explicitFilesNoticeOnce sync.Once

	// Callbacks (optional)
	onProgress    ProgressCallback
	onLog         LogCallback
	onStateChange StateChangeCallback

	// When non-nil, uploadWorker and ResolveSharedFiles delegate uploads here
	// instead of calling upload.UploadFile() directly.
	syncUploader SyncUploader

	batchID    string
	batchLabel string
}

type workItem struct {
	index   int
	jobSpec models.JobSpec
	state   *models.JobState

	// recreate carries --recreate-indeterminate's authorization for this one
	// job, in memory only. The unconfirmed creation it replaces stays on disk
	// until the worker records the intent to send the new request, so an
	// interruption before that leaves a record the next resume still refuses to
	// create from.
	recreate bool
}

// hasLocalArchive reports whether a job builds and uploads a tarball of its own.
//
// Two stages have to agree on this: the feeder skips tar/upload without it, and
// the job worker then takes the job's input file IDs from the spec rather than
// from the upload. A job carrying an explicit file list has an archive to build
// whether or not Directory is set; see models.JobSpec.LocalInputFiles.
func hasLocalArchive(spec models.JobSpec) bool {
	return spec.Directory != "" || len(spec.LocalInputFiles) > 0
}

// archiveNamespacePrefix marks a directory as one a batch's archives live in.
// safeRemoveTar tests for it, so the name is load-bearing rather than cosmetic.
const archiveNamespacePrefix = ".rescale-int-"

// The stateless seed's clock, which tests fix, and its per-process count.
var (
	namespaceClock = time.Now
	namespaceCount atomic.Uint64
)

// archiveNamespace names the directory a batch writes its archives to, inside
// the jobs' common parent.
//
// An archive's filename identifies a job within its batch — the row index and
// the hash of its source paths — but says nothing about which batch. Two runs
// over one file list therefore resolved to a single path, and one process would
// truncate and rewrite the archive another was uploading, or delete it after
// upload before the other had opened it. Different state files did not separate
// them, because the state file did not reach the name.
//
// The state file is what already identifies a run: it is the file a resume
// reads back. Hashing its absolute path gives each batch a directory of its own
// and gives a resumed batch the same one, so an unfinished archive is
// recomputed to the path it had before.
//
// With no state file there is nothing to resume, so a value unique to this
// batch stands in: the PID, the clock and a count of this process's batches,
// because two batches can read one clock value (Windows' clock moves once per
// timer tick). That is the case with no other protection at all: two
// concurrent stateless runs over one file list share every input the name is
// built from.
func archiveNamespace(statePath string) string {
	seed := strings.TrimSpace(statePath)
	if seed != "" {
		if abs, err := filepath.Abs(seed); err == nil {
			seed = abs
		}
	} else {
		seed = fmt.Sprintf("pid-%d-%d-%d", os.Getpid(), namespaceClock().UnixNano(), namespaceCount.Add(1))
	}

	h := fnv.New32a()
	h.Write([]byte(seed))
	return fmt.Sprintf("%s%08x", archiveNamespacePrefix, h.Sum32())
}

// stagingDir is the archive directory of a batch whose inputs share only a
// volume root: in the user's cache rather than a shared temp directory, and the
// same for each run of a state file, so that a resume can remove an archive an
// earlier run left there. The cache is the user's own, and these checks do not
// defend it against anyone who can already write to it: the directory is
// refused if it is itself a link, and on Unix it is set to mode 0700, which
// fails unless the user owns it. On Windows it keeps the access the cache
// gives it. With no cache location it is a new temporary directory, mode 0700
// on Unix, so a resume there cannot remove an earlier run's archives.
func stagingDir(statePath string) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return os.MkdirTemp("", archiveNamespacePrefix)
	}
	dir := filepath.Join(cache, "rescale", "staging", archiveNamespace(statePath))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return "", fmt.Errorf("%s is a link or not a directory", dir)
	}
	return dir, os.Chmod(dir, 0o700)
}

// findCommonParent finds the common parent directory of the jobs that have
// something to archive, "" when none has, or "." when they share nothing below
// a volume root. A job without one has no directory, and Abs("") is the working
// directory, whose parent is not the batch's to write in: "/" for a GUI
// launched from Finder.
func findCommonParent(jobs []models.JobSpec) string {
	var absPaths []string
	for _, job := range jobs {
		if !hasLocalArchive(job) {
			continue
		}
		dir := job.Directory
		// A job archiving an explicit file list has no directory of its own.
		// Deriving one from its first file keeps a batch of such rows anchored on
		// their inputs, rather than on the process working directory Abs("")
		// would otherwise resolve to.
		if dir == "" && len(job.LocalInputFiles) > 0 {
			dir = filepath.Dir(job.LocalInputFiles[0])
		}
		absPath, err := filepath.Abs(dir)
		if err != nil {
			// If we can't get absolute path, use the directory as-is
			absPath = dir
		}
		// Get the parent directory (the directory containing Run_X)
		parent := filepath.Dir(absPath)
		absPaths = append(absPaths, parent)
	}
	if len(absPaths) == 0 {
		return ""
	}

	// Find common prefix
	common := absPaths[0]
	for _, path := range absPaths[1:] {
		// A string prefix is not a path prefix: /data/run would otherwise be
		// accepted as a parent of /data/runner. Only a whole component boundary
		// counts.
		for !(path == common || strings.HasPrefix(path, common+string(filepath.Separator))) {
			parent := filepath.Dir(common)
			// Dir is idempotent at a filesystem root, and roots differ per
			// volume ("C:\" on Windows, "/" on unix), so stopping on a literal
			// "/" would spin forever on two paths from different drives.
			if parent == common || parent == "." {
				return "."
			}
			common = parent
		}
	}

	// A batch whose only shared ancestor is a volume root would site every
	// archive in "/" or "C:\".
	if filepath.Dir(common) == common {
		return "."
	}
	return common
}

// PipelineOptions carries everything a pipeline needs beyond the config, API
// client and job list. Every field has a usable zero value.
type PipelineOptions struct {
	// StateFile is where a newly created state manager persists job state.
	// Ignored when ExistingState is set.
	StateFile string

	// ExistingState shares the caller's state manager instead of creating a
	// duplicate (GUI, via Engine). CLI callers leave it nil.
	ExistingState *state.Manager

	// MultiPartMode tars run directories using absolute paths, so runs with the
	// same name coming from different project trees stay distinct in the tarball.
	MultiPartMode bool

	// SkipTarUpload goes straight to job creation from pre-uploaded file IDs
	// (submit-existing); no tar is built and nothing is uploaded.
	SkipTarUpload bool

	// CommonInputFiles are shared by every job in the batch, as
	// filescan.CommonFiles returns them: id:<fileId> refs and the absolute paths
	// of local files. Local files need a ctx, so they are uploaded in
	// ResolveSharedFiles during Run rather than here.
	CommonInputFiles []string

	// DecompressCommon decompresses the shared files on the cluster.
	DecompressCommon bool

	// UploadFolderID is the destination folder for every file the pipeline
	// uploads (job tars and common input files). Empty means My Library.
	// Callers resolve a folder path to an ID with folder.ResolveOrCreatePath.
	UploadFolderID string

	// FileTags are applied to every file the pipeline uploads. Best-effort:
	// tagging failures are logged, never fatal.
	FileTags []string

	// RmTarOnSuccess deletes the local tar file after a successful upload.
	RmTarOnSuccess bool

	// RecreateIndeterminate creates the jobs a previous run could not confirm
	// (state.MayAlreadyExist) rather than reporting and skipping them. It is
	// batch-wide: every such job in the batch is created, not a chosen one. The
	// caller is saying it has checked the platform and none of them are there;
	// nothing else sets it, so a resume never recreates one on its own.
	RecreateIndeterminate bool
}

// NewPipeline creates a new pipeline.
func NewPipeline(cfg *config.Config, apiClient *api.Client, jobs []models.JobSpec, opts PipelineOptions) (*Pipeline, error) {
	// Normalize all job directories to absolute paths at ingress.
	// This prevents CWD-dependent failures when paths were generated
	// with a different working directory (especially GUI mode).
	for i := range jobs {
		if jobs[i].Directory != "" && !filepath.IsAbs(jobs[i].Directory) {
			if abs, err := pathutil.ResolveAbsolutePath(jobs[i].Directory); err == nil {
				jobs[i].Directory = abs
			}
		}

		// Same reasoning for a job's own file list, which is read from disk by the
		// tar worker and may point outside Directory.
		for j, file := range jobs[i].LocalInputFiles {
			if file == "" || filepath.IsAbs(file) {
				continue
			}
			if abs, err := pathutil.ResolveAbsolutePath(file); err == nil {
				jobs[i].LocalInputFiles[j] = abs
			}
		}
	}

	// Find common parent directory of all jobs - this is where the batch's
	// archive directory is created
	commonParent := findCommonParent(jobs)

	// Use existing state manager if provided (shared with Engine/GUI),
	// otherwise create a new one (CLI paths). Resolved before the archive
	// directory because that directory is named after the state file.
	stateMgr := opts.ExistingState
	if stateMgr == nil {
		stateMgr = state.NewManager(opts.StateFile)
		if err := stateMgr.Load(); err != nil {
			return nil, fmt.Errorf("failed to load state: %w", err)
		}
	}

	statePath := opts.StateFile
	if statePath == "" {
		statePath = stateMgr.FilePath()
	}
	if err := CheckStateMatchesJobs(stateMgr, statePath, jobs); err != nil {
		return nil, err
	}
	var tempDir string
	var err error
	switch {
	case commonParent == "" || opts.SkipTarUpload: // nothing to archive
	case commonParent == ".":
		// No directory below a volume root holds every input, and the working
		// directory is not the run's to write in: "/" for a GUI launched from
		// Finder.
		tempDir, err = stagingDir(statePath)
	default:
		tempDir = filepath.Join(commonParent, archiveNamespace(statePath))
		err = os.MkdirAll(tempDir, 0755)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to access tarball directory: %w", err)
	}

	// Initialize resource and transfer managers for efficient upload management
	resourceMgr := resources.NewManager(resources.Config{
		MaxThreads: 0, // Auto-detect
		AutoScale:  true,
	})
	transferMgr := transfer.NewManager(resourceMgr)

	return &Pipeline{
		cfg:              cfg,
		apiClient:        apiClient,
		analysisResolver: apiClient, // Default: real API client satisfies AnalysisResolver
		stateMgr:         stateMgr,
		jobs:             jobs,
		tempDir:          tempDir,
		multiPartMode:    opts.MultiPartMode,
		skipTarUpload:    opts.SkipTarUpload,
		commonInputFiles: opts.CommonInputFiles,
		decompressCommon: opts.DecompressCommon,
		uploadFolderID:   opts.UploadFolderID,
		fileTags:         tags.NormalizeTags(opts.FileTags),
		rmTarOnSuccess:   opts.RmTarOnSuccess,
		resourceMgr:      resourceMgr,
		transferMgr:      transferMgr,
		feederDone:       make(chan struct{}),
		versionsResolved: make(chan struct{}),
		tarWorkers:       cfg.TarWorkers,
		uploadWorkers:    cfg.UploadWorkers,
		jobWorkers:       cfg.JobWorkers,
		// Dynamic queue sizes based on worker count for better throughput
		tarQueue:              make(chan *workItem, cfg.TarWorkers*constants.DefaultQueueMultiplier),
		uploadQueue:           make(chan *workItem, cfg.UploadWorkers*constants.DefaultQueueMultiplier),
		jobQueue:              make(chan *workItem, cfg.JobWorkers*constants.DefaultQueueMultiplier),
		activeWorkers:         make(map[string]int),
		totalJobs:             len(jobs),
		recreateIndeterminate: opts.RecreateIndeterminate,
	}, nil
}

// CheckStateMatchesJobs refuses a state file whose saved job names differ from
// the jobs' own. Saved state is matched to a job by its row number alone, so a
// state file written for another batch, or a CSV whose rows have moved, would
// hand one row's progress to another: rows counted as created that this batch
// never created, or a job created with another row's files. A saved name is the
// one its row had when the row was first seen, so a resume of the same CSV
// always matches; an empty name on either side says nothing, and is skipped.
// The way out depends on the cause, and the message gives both: a new state
// file for another batch, the rows as they were for this one, where a new
// state file would create its jobs again.
func CheckStateMatchesJobs(stateMgr *state.Manager, statePath string, jobs []models.JobSpec) error {
	var row, differ int
	var saved string
	for i, job := range jobs {
		st := stateMgr.GetState(i + 1)
		if st == nil || st.JobName == "" || job.JobName == "" || st.JobName == job.JobName {
			continue
		}
		if differ == 0 {
			row, saved = i+1, st.JobName
		}
		differ++
	}
	if differ == 0 {
		return nil
	}
	return reporting.UsageError(fmt.Errorf("state file %s does not match the jobs CSV: row %d is %q in the state "+
		"file and %q in the CSV (%d of %d rows differ). If the CSV is another batch, start it with pur run or "+
		"pur submit-existing and --state <a new file>. If it is this batch's CSV with rows renamed, moved, "+
		"added or removed, put the rows back as they were and run again: a new state file would create the "+
		"jobs this one records a second time", statePath, row, saved, jobs[row-1].JobName, differ, len(jobs)))
}

// SetProgressCallback sets the progress callback function
func (p *Pipeline) SetProgressCallback(callback ProgressCallback) {
	p.onProgress = callback
}

// SetLogCallback sets the log callback function
func (p *Pipeline) SetLogCallback(callback LogCallback) {
	p.onLog = callback
}

// SetStateChangeCallback sets the state change callback function
func (p *Pipeline) SetStateChangeCallback(callback StateChangeCallback) {
	p.onStateChange = callback
}

// SetSyncUploader sets the sync uploader for TransferService integration.
// When set, uploads are routed through TransferService for queue visibility.
func (p *Pipeline) SetSyncUploader(u SyncUploader) {
	p.syncUploader = u
}

// applyFileTags tags an uploaded file. Only used on the CLI fallback path; the
// SyncUploader path passes tags through to TransferService, which applies them.
// Failures are non-fatal, matching job tag handling in jobWorker.
func (p *Pipeline) applyFileTags(ctx context.Context, fileID, jobName string) {
	if len(p.fileTags) == 0 || fileID == "" {
		return
	}
	if err := p.apiClient.AddFileTags(ctx, fileID, p.fileTags); err != nil {
		p.logf("WARN", "upload", jobName, "Failed to tag file %s: %v", fileID, err)
	}
}

// logf logs a message, using callback if available.
// When a callback is set (GUI mode via Engine), the callback path handles
// both log.Printf and EventBus emission, so we skip direct logging to
// avoid duplicate stdout output.
func (p *Pipeline) logf(level, stage, jobName, format string, args ...interface{}) {
	message := fmt.Sprintf(format, args...)
	if p.onLog != nil {
		p.onLog(level, message, stage, jobName)
	} else {
		// Only log directly when no callback is set (CLI mode without Engine)
		if jobName != "" {
			message = jobName + ": " + message
		}
		log.Printf("[%s] [%s] %s", level, stage, message)
	}
}

// nextSkipStatus returns the new status value for the pre-specified
// InputFiles feeder branch: unless the current status is already
// terminal, the branch marks it skipped. Preserves upload "success" /
// "failed" set out-of-band by Engine.ReportUploadProgress for Single Job
// localFiles uploads, while still flipping "pending" → "skipped" for the
// remoteFiles case (no local upload ever happens).
func nextSkipStatus(current string) string {
	switch current {
	case "success", "failed", "skipped":
		return current
	default:
		return "skipped"
	}
}

// reportStateChange reports a state change, using callback if available
func (p *Pipeline) reportStateChange(jobName, stage, newStatus, jobID, errorMessage string, uploadProgress float64) {
	if p.onStateChange != nil {
		p.onStateChange(jobName, stage, newStatus, jobID, errorMessage, uploadProgress)
	}
}

// resolveAnalysisVersions resolves display names (e.g. "CPU") to versionCodes
// (e.g. "0") for all jobs. This catches every entry path: GUI, CLI PUR (CSV),
// legacy saved templates, JSON/SGE imports.
func (p *Pipeline) resolveAnalysisVersions(ctx context.Context) {
	p.logf("INFO", "pipeline", "", "Resolving analysis versions...")
	analyses, err := p.analysisResolver.GetAnalyses(ctx)
	if err != nil {
		p.logf("WARN", "pipeline", "", "Could not fetch analyses for version resolution: %v", err)
		return // best-effort; API will reject invalid versions later
	}

	// Build lookup: analysisCode -> (version display name -> versionCode)
	resolved := make(map[string]string)
	for _, a := range analyses {
		for _, v := range a.Versions {
			if v.Version != "" && v.VersionCode != "" {
				resolved[a.Code+":"+v.Version] = v.VersionCode
			}
		}
	}
	p.resolvedVersions = resolved // Single write before channel close

	// Preflight validation: check that each (analysisCode, analysisVersion) pair
	// is recognized before tar/upload work begins.
	var validationErrors []string
	for _, job := range p.jobs {
		if job.AnalysisVersion == "" {
			continue
		}
		found := false
		for _, a := range analyses {
			if a.Code == job.AnalysisCode {
				for _, v := range a.Versions {
					if v.VersionCode == job.AnalysisVersion || v.Version == job.AnalysisVersion {
						found = true
						break
					}
				}
				break
			}
		}
		if !found {
			validationErrors = append(validationErrors, fmt.Sprintf("%s: analysis %q version %q not found",
				job.JobName, job.AnalysisCode, job.AnalysisVersion))
		}
	}
	if len(validationErrors) > 0 {
		for _, e := range validationErrors {
			p.logf("ERROR", "pipeline", "", "PREFLIGHT: %s", e)
		}
		// Log prominently but don't block — the API will reject invalid versions
		// and the error messages above give users clear diagnosis.
		p.logf("WARN", "pipeline", "", "%d job(s) have unrecognized analysis versions - these will likely fail at job creation", len(validationErrors))
	}
}

// ResolveSharedFiles uploads the local common input files and collects every
// file ID. Called once at the start of Run() so the IDs are available for
// every job.
func (p *Pipeline) ResolveSharedFiles(ctx context.Context) error {
	for _, item := range p.commonInputFiles {
		if fileID, ok := strings.CutPrefix(item, "id:"); ok {
			p.sharedFileIDs = append(p.sharedFileIDs, fileID)
		} else {
			// Local file — upload it
			p.logf("INFO", "pipeline", "", "Uploading shared file: %s", item)

			var cloudFile *models.CloudFile
			var err error
			if p.syncUploader != nil {
				cloudFile, err = p.syncUploader.UploadFileSync(ctx, SyncUploadParams{
					LocalPath:   item,
					FolderID:    p.uploadFolderID,
					Name:        filepath.Base(item),
					SourceLabel: "PUR",
					BatchID:     p.batchID,
					BatchLabel:  p.batchLabel,
					Tags:        p.fileTags,
				})
			} else {
				// CLI fallback: direct upload.
				// Signal active transfer since CLI fallback bypasses RunBatch.
				fileInfo, statErr := os.Stat(item)
				if statErr != nil {
					return fmt.Errorf("failed to stat shared file %s: %w", item, statErr)
				}
				transferHandle := p.transferMgr.AllocateTransfer(fileInfo.Size(), 1)
				ratelimit.GlobalStore().BeginTransferActivity()
				cloudFile, err = upload.UploadFile(ctx, upload.UploadParams{
					LocalPath:      item,
					FolderID:       p.uploadFolderID,
					APIClient:      p.apiClient,
					TransferHandle: transferHandle,
					OutputWriter:   io.Discard,
					OnRetry:        p.retryLogger("pipeline", ""),
				})
				ratelimit.GlobalStore().EndTransferActivity()
				transferHandle.Complete()
				if err == nil && cloudFile != nil {
					p.applyFileTags(ctx, cloudFile.ID, "")
				}
			}
			if err != nil {
				return fmt.Errorf("failed to upload shared file %s: %w", item, err)
			}
			p.sharedFileIDs = append(p.sharedFileIDs, cloudFile.ID)
			p.logf("INFO", "pipeline", "", "Shared file uploaded: %s -> %s", item, cloudFile.ID)
		}
	}
	return nil
}

// SharedFileIDs returns the IDs of the common input files resolved so far,
// which no state file records.
func (p *Pipeline) SharedFileIDs() []string {
	return p.sharedFileIDs
}

// Run executes the pipeline
func (p *Pipeline) Run(ctx context.Context) error {
	p.pipelineStart = time.Now()

	// Generate batch ID for grouping all uploads in this pipeline run
	if p.syncUploader != nil {
		p.batchID = fmt.Sprintf("pur_%d", p.pipelineStart.UnixNano())
		p.batchLabel = fmt.Sprintf("PUR: %d jobs", p.totalJobs)
	}

	p.logf("INFO", "pipeline", "", "Starting pipeline with %d jobs", p.totalJobs)
	p.logf("INFO", "pipeline", "", "Workers: tar=%d upload=%d job=%d", p.tarWorkers, p.uploadWorkers, p.jobWorkers)

	// The batch's archive directory is not left behind empty, however the run
	// ends. os.Remove refuses a directory that still holds anything, which is
	// exactly the archives a run without --rm-tar-on-success is meant to keep.
	defer os.Remove(p.tempDir)

	// Resolve shared files synchronously: every job's request carries their IDs
	sharedStart := time.Now()
	if err := p.ResolveSharedFiles(ctx); err != nil {
		return fmt.Errorf("failed to resolve shared files: %w", err)
	}
	p.logf("INFO", "pipeline", "", "Shared files resolved in %v", time.Since(sharedStart))

	// Resolve analysis versions concurrently - only job workers need this
	go func() {
		defer close(p.versionsResolved)
		vStart := time.Now()
		p.resolveAnalysisVersions(ctx)
		p.logf("INFO", "pipeline", "", "Analysis versions resolved in %v", time.Since(vStart))
	}()

	var wg sync.WaitGroup

	// Start worker pools IMMEDIATELY (tar/upload don't need version info)
	p.logf("INFO", "pipeline", "", "Workers started at %v after pipeline entry", time.Since(p.pipelineStart))
	for i := 0; i < p.tarWorkers; i++ {
		wg.Add(1)
		go p.tarWorker(ctx, &wg, i)
	}

	for i := 0; i < p.uploadWorkers; i++ {
		wg.Add(1)
		go p.uploadWorker(ctx, &wg, i)
	}

	for i := 0; i < p.jobWorkers; i++ {
		wg.Add(1)
		go p.jobWorker(ctx, &wg, i)
	}

	// Start progress reporter
	stopProgress := make(chan struct{})
	go p.progressReporter(stopProgress)

	// Feed work items to tar queue (context-aware to support cancellation)
	go func() {
		defer close(p.tarQueue)
		defer close(p.feederDone)
		for i, jobSpec := range p.jobs {
			index := i + 1
			state := p.stateMgr.GetState(index)

			// Initialize state if needed
			if state == nil {
				state = p.stateMgr.InitializeState(index, jobSpec.JobName, jobSpec.Directory)
				p.stateMgr.Save()
			}

			// A resumed run re-tries whatever did not finish, so any "failed"
			// left over from the previous attempt is about to be superseded.
			// Clearing it here keeps both the state file and the end-of-run
			// failure count honest: without this, a job whose tar failed last
			// time still carried SubmitStatus="failed" after a clean retry, so a
			// successful resume reported "N of M jobs failed" and exited 1.
			if clearStaleFailures(state) {
				p.stateMgr.UpdateState(state)
			}

			// A creation a previous run could not confirm is not retried on its
			// own: the platform may be running and billing that job already, and
			// nothing identifies it to look it up by. The job is named here with
			// what to check, and creating it again takes an explicit flag from
			// someone who has checked.
			stage := ResumeStage(state, jobSpec, p.skipTarUpload, p.recreateIndeterminate)
			recreate := false
			if mayAlreadyExist(state) {
				if stage == StageUnconfirmed {
					p.logf("WARN", "job", state.JobName,
						"Skipped: a previous run could not confirm whether %q was created (%s). "+
							"Check the platform for a job of that name; once every unconfirmed job "+
							"in this batch has been checked, resume with --recreate-indeterminate, "+
							"which creates all of them.",
						state.JobName, state.ErrorMessage)
					continue
				}
				p.logf("WARN", "job", state.JobName,
					"Creating %q again: --recreate-indeterminate says it is not on the platform",
					state.JobName)
				// Authorization only, carried on the item: the feeder's own
				// checkpoints below would otherwise write a cleared status to
				// disk, and a death between one of those and the worker's intent
				// leaves an ordinary pending job the next resume creates with no
				// flag at all.
				recreate = true
			}

			item := &workItem{
				index:    index,
				jobSpec:  jobSpec,
				state:    state,
				recreate: recreate,
			}

			// Submit-existing mode — skip tar/upload, go directly to job creation
			if p.skipTarUpload && state.TarStatus != "success" {
				item.state.TarStatus = "skipped"
				item.state.UploadStatus = "skipped"
				p.stateMgr.UpdateState(item.state)
				p.reportStateChange(item.state.JobName, "tar", "skipped", "", "", 0.0)
				p.reportStateChange(item.state.JobName, "upload", "skipped", "", "", 0.0)
				select {
				case <-ctx.Done():
					return
				case p.jobQueue <- item:
				}
				continue
			}

			// A job with nothing of its own to archive skips tar/upload and goes
			// directly to job creation. Its inputs come from pre-specified file IDs
			// (single-job remoteFiles/localFiles mode, or a DOE sweep referencing a
			// shared deck) and/or batch-level Common Files, both attached at job
			// creation.
			//
			// Use nextSkipStatus so a terminal status already written by the
			// engine (Single Job localFiles uploads via ReportUploadProgress)
			// is preserved — only non-terminal statuses flip to "skipped".
			if !hasLocalArchive(jobSpec) {
				// A job already created took its inputs then; what this run was
				// given says nothing about them.
				if err := p.checkJobHasInputs(jobSpec); err != nil && item.state.JobID == "" {
					p.logf("ERROR", "job", item.state.JobName, "REJECTED: %v", err)
					// Nothing is sent from here, so a job being created again
					// keeps the unconfirmed record this run was authorized to
					// supersede rather than a failure the next resume creates
					// from with no flag.
					p.failBeforeCreate(item, err.Error())
					continue
				}

				item.state.TarStatus = nextSkipStatus(item.state.TarStatus)
				item.state.UploadStatus = nextSkipStatus(item.state.UploadStatus)
				p.stateMgr.UpdateState(item.state)
				if item.state.TarStatus == "skipped" {
					p.reportStateChange(item.state.JobName, "tar", "skipped", "", "", 0.0)
				}
				if item.state.UploadStatus == "skipped" {
					p.reportStateChange(item.state.JobName, "upload", "skipped", "", "", 0.0)
				}
				select {
				case <-ctx.Done():
					return
				case p.jobQueue <- item:
				}
				continue
			}

			var queue chan *workItem
			switch stage {
			case StageTar:
				queue = p.tarQueue
			case StageUpload:
				queue = p.uploadQueue
			case StageCreate, StageSubmit:
				queue = p.jobQueue
			default:
				continue // done, or a failed submit, which is not retried
			}
			select {
			case <-ctx.Done():
				return
			case queue <- item:
			}
		}
	}()

	// Wait for all workers to complete, and for the feeder: a cancel stops the
	// workers while the feeder may still be writing a job's state.
	wg.Wait()
	<-p.feederDone
	close(stopProgress)

	outcome := "completed"
	if ctx.Err() != nil {
		outcome = "cancelled"
	}
	finished, total := p.FinishedJobs()
	p.logf("INFO", "pipeline", "", "Pipeline %s: %d/%d jobs finished in %v",
		outcome, finished, total, time.Since(p.pipelineStart))

	// A job that may already exist is neither done nor failed, so it is counted
	// and named on its own: only someone looking at the platform can say which
	// of the two it is, and until they do the batch is not finished.
	unconfirmed := p.indeterminateJobNames()
	if len(unconfirmed) > 0 {
		p.logf("WARN", "pipeline", "", "%d of %d job(s) could not be confirmed as created: %s. "+
			"Check the platform for a job of each name; --recreate-indeterminate creates every "+
			"one of them on the next resume, so use it only once none of them are there.",
			len(unconfirmed), p.totalJobs, strings.Join(unconfirmed, ", "))
	}

	// A run where jobs failed is not a successful run. Without this the CLI
	// prints "Pipeline completed" and exits 0 even when every job failed.
	// A cancelled run is the user's own doing, so it is not reported as failure.
	if ctx.Err() != nil {
		return nil
	}
	return p.Problems()
}

// Problems is what a run that was not cancelled reports at its end: the
// batch's failed jobs and those whose creation could not be confirmed, or nil.
func (p *Pipeline) Problems() error {
	var problems []string
	if failed := p.countFailedJobs(); failed > 0 {
		problems = append(problems, fmt.Sprintf("%d of %d job(s) failed", failed, p.totalJobs))
	}
	if unconfirmed := p.indeterminateJobNames(); len(unconfirmed) > 0 {
		problems = append(problems, fmt.Sprintf("%d job(s) could not be confirmed as created: %s",
			len(unconfirmed), strings.Join(unconfirmed, ", ")))
	}
	if len(problems) == 0 {
		return nil
	}
	return reporting.BatchError(strings.Join(problems, "; "), p.jobErrs)
}

// jobFailed keeps a job's error for the error the run returns, and returns
// its text for the job's row.
func (p *Pipeline) jobFailed(err error) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.jobErrs = append(p.jobErrs, err)
	return err.Error()
}

// clearStaleFailures resets the failure markers belonging to stages this run is
// about to retry, and reports whether it changed anything.
//
// A resumed run re-tries whatever did not finish, so a "failed" left from the
// previous attempt is about to be superseded. Every tar and upload failure path
// also stamps SubmitStatus="failed", so that marker is collateral whenever an
// earlier stage runs again — which is how a clean resume in create-only mode
// still reported "N of M job(s) failed" and exited 1.
//
// A job whose tar and upload both succeeded is left alone: its submit failure is
// its real, unretried outcome, and the feeder only re-queues a submit that is
// still "pending", so clearing the marker would silently resubmit it.
//
// Chosen over an in-memory this-run counter because the counter would leave the
// state file carrying a stale failure that the CSV, the GUI and the next resume
// all still read.
func clearStaleFailures(state *models.JobState) bool {
	if state == nil {
		return false
	}

	clear := func(status *string) bool {
		if *status == "failed" {
			*status = "pending"
			return true
		}
		return false
	}

	changed := false
	switch {
	case state.TarStatus != "success":
		// Tar, upload and submit will all be attempted again.
		changed = clear(&state.TarStatus) || changed
		changed = clear(&state.UploadStatus) || changed
		changed = clear(&state.SubmitStatus) || changed
	case state.UploadStatus != "success":
		// Tar is done; upload and submit will be attempted again.
		changed = clear(&state.UploadStatus) || changed
		changed = clear(&state.SubmitStatus) || changed
	default:
		return false
	}

	if changed && state.ErrorMessage != "" {
		state.ErrorMessage = ""
	}
	return changed
}

// countFailedJobs counts the jobs FailedJobs names.
func (p *Pipeline) countFailedJobs() int {
	return len(p.FailedJobs())
}

// FailedJobs returns the jobs that failed at any stage, in state order, each
// with the reason the run recorded for it. The state manager is the
// authoritative record (it is what --state resume reads back), so reading it
// covers every failure path without a list kept at each one.
func (p *Pipeline) FailedJobs() []*models.JobState {
	if p.stateMgr == nil {
		return nil
	}
	var failed []*models.JobState
	for _, st := range p.stateMgr.GetAllStates() {
		if st == nil {
			continue
		}
		if st.TarStatus == "failed" || st.UploadStatus == "failed" || st.SubmitStatus == "failed" {
			failed = append(failed, st)
		}
	}
	return failed
}

// FinishedJobs counts the batch's jobs ResumeStage finds done, this run's and
// a previous run's alike, and the jobs in the batch.
func (p *Pipeline) FinishedJobs() (finished, total int) {
	for i, spec := range p.jobs {
		if ResumeStage(p.stateMgr.GetState(i+1), spec, p.skipTarUpload, p.recreateIndeterminate) == StageNone {
			finished++
		}
	}
	return finished, p.totalJobs
}

// mayAlreadyExist reports a job whose creation a previous run could not
// confirm. Written as a function because the feeder's own local variable hides
// the state package.
func mayAlreadyExist(st *models.JobState) bool {
	return state.MayAlreadyExist(st)
}

// indeterminateJobNames names the jobs this run could not confirm the creation
// of, in state order. They are counted apart from failures: a failure is work
// to retry, while these may be running and billing already.
func (p *Pipeline) indeterminateJobNames() []string {
	if p.stateMgr == nil {
		return nil
	}
	var names []string
	for _, st := range p.stateMgr.GetAllStates() {
		if mayAlreadyExist(st) {
			names = append(names, st.JobName)
		}
	}
	return names
}

// recordIndeterminateCreate durably records a creation whose outcome the
// platform never confirmed: it had the request and its answer never came back.
// There is no job ID to record and no name the platform enforces as unique to
// look the job up by, so the run keeps the ambiguity rather than a failure it
// would silently retry — a resume reports the job and skips it, and only
// --recreate-indeterminate creates it again.
func (p *Pipeline) recordIndeterminateCreate(item *workItem, cause error) {
	item.state.SubmitStatus = state.SubmitStatusIndeterminate
	item.state.ErrorMessage = cause.Error()

	p.logf("ERROR", "job", item.state.JobName,
		"Creation could not be confirmed: %v; this run will not create it again", cause)

	if err := p.stateMgr.UpdateState(item.state); err != nil {
		// The ambiguity itself did not reach disk, but the intent recorded
		// before the request did, and a resume reads that the same way.
		p.logf("ERROR", "job", item.state.JobName,
			"Could not record that %q may already exist (%v); the creation recorded before "+
				"the request still stops a resume from creating it again",
			item.state.JobName, err)
	}
	p.reportStateChange(item.state.JobName, "create", state.SubmitStatusIndeterminate, "",
		item.state.ErrorMessage, 0.0)
}

// recordCreateIntent puts the creation on disk before the request that performs
// it, and reports the status to restore once the platform names the job.
//
// CreateJob carries no idempotency key and the platform enforces no unique job
// name, so an intent that never reached the state file is one a restart cannot
// see: it would find an ordinary pending job and create it a second time. That
// is why a refused record refuses the request too — the job certainly does not
// exist yet, so the item fails and the next resume retries it.
func (p *Pipeline) recordCreateIntent(item *workItem) (string, error) {
	before := item.state.SubmitStatus
	// A job being created again still carries the unconfirmed record on disk;
	// this request's own outcome is what replaces it, so the status to restore
	// is an ordinary new job's rather than the ambiguity being superseded.
	outcome := before
	if item.recreate {
		outcome = "pending"
	}
	item.state.SubmitStatus = state.SubmitStatusCreating

	if err := p.stateMgr.UpdateState(item.state); err != nil {
		reason := fmt.Sprintf("could not record the job creation before sending it: %v", err)
		p.logf("ERROR", "job", item.state.JobName, "%s", reason)

		item.state.SubmitStatus = before
		p.failBeforeCreate(item, reason)
		return outcome, errors.New(reason)
	}
	return outcome, nil
}

// failBeforeCreate records a create-stage failure whose request never went out.
//
// A job this run was authorized to create again keeps the unconfirmed record it
// started from: nothing was sent, so that creation is still the one someone has
// to check the platform for, and a plain failure in its place is a record the
// next resume creates from with no flag at all.
func (p *Pipeline) failBeforeCreate(item *workItem, reason string) {
	if item.recreate {
		p.logf("WARN", "job", item.state.JobName,
			"%q was not created again; the creation a previous run could not confirm still stands",
			item.state.JobName)
		p.reportStateChange(item.state.JobName, "create", state.SubmitStatusIndeterminate, "", reason, 0.0)
		return
	}

	item.state.SubmitStatus = "failed"
	item.state.ErrorMessage = reason
	// Where the state file is what failed, the same write is about to fail
	// again; this is for the in-memory map countFailedJobs reads, which
	// UpdateState owns.
	_ = p.stateMgr.UpdateState(item.state)

	p.reportStateChange(item.state.JobName, "create", "failed", "", reason, 0.0)
}

// checkJobHasInputs rejects a job that would be created with nothing attached.
//
// Precondition: the job has no archive of its own to build. The feeder calls
// this only where hasLocalArchive(spec) is false, so a working directory and a
// local file list are already ruled out and what is left to account for the
// job's inputs is per-job file IDs, per-job extra file IDs, or the batch-level
// Common Files that ResolveSharedFiles has resolved by the time the feeder runs.
// Skipping tar and upload is right for a DOE sweep or a single job built from
// pre-uploaded IDs; with none of those, the pipeline creates and submits a job
// carrying no input files at all, which the API accepts.
//
// submit-existing keeps its bypass: that mode's premise is that the caller
// placed the inputs on Rescale itself.
func (p *Pipeline) checkJobHasInputs(spec models.JobSpec) error {
	if p.skipTarUpload {
		return nil
	}
	if len(spec.InputFiles) > 0 || strings.TrimSpace(spec.ExtraInputFileIDs) != "" ||
		len(p.sharedFileIDs) > 0 {
		return nil
	}

	return fmt.Errorf("job %q has no working directory, no input file IDs and no common input files, "+
		"so it would run with no inputs at all; give it a directory, pre-uploaded file IDs, or pass "+
		"--common-input-files", spec.JobName)
}

// retryLogger reports storage retries through the pipeline log so a stalled
// upload is visible. The pipeline discards the transfer's output writer (its
// progress goes through callbacks), so without this the retries were silent.
func (p *Pipeline) retryLogger(stage, jobName string) func(cloud.RetryEvent) {
	return func(ev cloud.RetryEvent) {
		if msg := ev.Notice(); msg != "" {
			p.logf("WARN", stage, jobName, "%s", msg)
		}
	}
}

// tarWorker processes tar operations.
func (p *Pipeline) tarWorker(ctx context.Context, wg *sync.WaitGroup, workerID int) {
	defer wg.Done()

	for {
		select {
		case <-ctx.Done():
			goto shutdown
		case item, ok := <-p.tarQueue:
			if !ok {
				goto shutdown
			}

			p.setActiveWorker("tar", 1)

			// Belt-and-suspenders normalization for paths from legacy CSV/state
			// files. Skipped when empty: a job reaching tar on its file list alone
			// has no directory, and resolving "" would silently adopt the process
			// working directory as one.
			if item.jobSpec.Directory != "" && !filepath.IsAbs(item.jobSpec.Directory) {
				if abs, err := pathutil.ResolveAbsolutePath(item.jobSpec.Directory); err == nil {
					item.jobSpec.Directory = abs
					p.logf("WARN", "tar", item.state.JobName,
						"Normalized relative directory to absolute: %s", abs)
				}
			}

			// Check if already tarred
			if item.state.TarStatus == "success" {
				exists, err := tar.ValidateTarExists(item.state.TarPath)
				if err != nil {
					p.logf("WARN", "tar", item.state.JobName,
						"Error checking existing tar file %s: %v (will recreate)", item.state.TarPath, err)
				} else if exists {
					p.setActiveWorker("tar", -1)
					select {
					case <-ctx.Done():
						goto shutdown
					case p.uploadQueue <- item:
					}
					continue
				}
			}

			// The archive is built one of two ways, and everything downstream —
			// upload, FileID, job creation, state, resume — is the same either way.
			// A job carrying its own file list archives exactly those files (see
			// models.JobSpec.LocalInputFiles), so there is nothing for a directory
			// walk, a TarSubpath or the include/exclude patterns to narrow.
			// Otherwise Directory is walked, as it always has been.
			var tarPath string
			var createArchive func() error
			var archiveSource string

			if files := item.jobSpec.LocalInputFiles; len(files) > 0 {
				tarPath = tar.GenerateTarPathForFiles(files, item.index, p.tempDir, p.cfg.TarCompression)
				archiveSource = fmt.Sprintf("%d file(s)", len(files))
				createArchive = func() error {
					if len(p.cfg.IncludePatterns) > 0 || len(p.cfg.ExcludePatterns) > 0 || p.cfg.FlattenTar {
						p.explicitFilesNoticeOnce.Do(func() {
							p.logf("INFO", "tar", item.state.JobName,
								"Include/exclude/flatten settings do not apply to jobs with an explicit "+
									"file list; archiving exactly the listed files")
						})
					}
					return tar.CreateTarGzFromFiles(files, tarPath, p.cfg.TarCompression)
				}
			} else {
				var ok bool
				tarPath, createArchive, ok = p.directoryArchiver(item)
				if !ok {
					p.setActiveWorker("tar", -1)
					continue
				}
				archiveSource = item.jobSpec.Directory
				if item.jobSpec.TarSubpath != "" {
					archiveSource = filepath.Join(item.jobSpec.Directory, item.jobSpec.TarSubpath)
				}
			}

			item.state.TarPath = tarPath

			p.reportStateChange(item.state.JobName, "tar", "in_progress", "", "", 0.0)

			p.firstTarOnce.Do(func() {
				p.logf("INFO", "tar", item.state.JobName,
					"First tarball creation started at %v after pipeline entry",
					time.Since(p.pipelineStart))
			})

			p.logf("INFO", "tar", item.state.JobName, "Creating archive: %s -> %s", archiveSource, tarPath)

			if err := createArchive(); err != nil {
				p.logf("ERROR", "tar", item.state.JobName, "Failed: %v", err)
				item.state.TarStatus = "failed"
				item.state.SubmitStatus = "failed"
				item.state.ErrorMessage = p.jobFailed(err)
				p.stateMgr.UpdateState(item.state)
				p.reportStateChange(item.state.JobName, "tar", "failed", "", err.Error(), 0.0)
				p.setActiveWorker("tar", -1)
				continue
			}

			item.state.TarStatus = "success"
			item.state.ErrorMessage = ""
			p.stateMgr.UpdateState(item.state)
			p.reportStateChange(item.state.JobName, "tar", "completed", "", "", 0.0)
			p.logf("INFO", "tar", item.state.JobName, "Success")

			p.setActiveWorker("tar", -1)
			select {
			case <-ctx.Done():
				goto shutdown
			case p.uploadQueue <- item:
			}
		}
	}

shutdown:
	p.mu.Lock()
	p.activeWorkers["tar_finished"]++
	if p.activeWorkers["tar_finished"] == p.tarWorkers {
		go func() {
			<-p.feederDone
			p.closeUploadOnce.Do(func() { close(p.uploadQueue) })
		}()
	}
	p.mu.Unlock()
}

// directoryArchiver resolves which directory a job's archive is built from and
// returns the tar path plus the function that writes it. ok is false when the
// job's TarSubpath is unusable, in which case the job has already been marked
// failed and the caller should move on.
//
// Split out of tarWorker so the walk-a-directory case and the explicit-file-list
// case share one path for state, logging and hand-off to the upload queue.
func (p *Pipeline) directoryArchiver(item *workItem) (tarPath string, createArchive func() error, ok bool) {
	// fail marks the job failed. The log line and the recorded error differ where
	// the log carries a REJECTED prefix a reader scans for.
	fail := func(logMsg, reason string) {
		p.logf("ERROR", "tar", item.state.JobName, "%s", logMsg)
		item.state.TarStatus = "failed"
		item.state.SubmitStatus = "failed"
		item.state.ErrorMessage = reason
		p.stateMgr.UpdateState(item.state)
		p.reportStateChange(item.state.JobName, "tar", "failed", "", reason, 0.0)
	}

	// Resolve tar source directory, applying TarSubpath if set
	tarSourceDir := item.jobSpec.Directory
	if item.jobSpec.TarSubpath != "" {
		tarSourceDir = filepath.Join(item.jobSpec.Directory, item.jobSpec.TarSubpath)
		// Path traversal guard: prevent ../ escape outside run directory
		absSource, errAbs := filepath.Abs(tarSourceDir)
		absRunDir, errRun := filepath.Abs(item.jobSpec.Directory)
		rel, errRel := filepath.Rel(absRunDir, absSource)
		if errAbs != nil || errRun != nil || errRel != nil || strings.HasPrefix(rel, "..") {
			reason := fmt.Sprintf("tar subpath '%s' escapes run directory", item.jobSpec.TarSubpath)
			fail("REJECTED: "+reason, reason)
			return "", nil, false
		}
		// Verify subpath exists
		if _, errStat := os.Stat(tarSourceDir); os.IsNotExist(errStat) {
			reason := fmt.Sprintf("tar subpath '%s' does not exist in %s",
				item.jobSpec.TarSubpath, item.jobSpec.Directory)
			fail(reason, reason)
			return "", nil, false
		}
	}

	// The row index leads the name for the reason GenerateTarPathForFiles gives:
	// two rows may run one folder with different commands, and would otherwise
	// share one archive path.
	tarPath = filepath.Join(p.tempDir, fmt.Sprintf("%d_%s", item.index,
		filepath.Base(tar.GenerateTarPath(tarSourceDir, p.tempDir, p.cfg.TarCompression))))

	createArchive = func() error {
		if len(p.cfg.IncludePatterns) > 0 || len(p.cfg.ExcludePatterns) > 0 || p.cfg.FlattenTar {
			if len(p.cfg.IncludePatterns) > 0 {
				p.logf("INFO", "tar", item.state.JobName, "Include patterns: %v", p.cfg.IncludePatterns)
			}
			if len(p.cfg.ExcludePatterns) > 0 {
				p.logf("INFO", "tar", item.state.JobName, "Exclude patterns: %v", p.cfg.ExcludePatterns)
			}
			if p.cfg.FlattenTar {
				p.logf("INFO", "tar", item.state.JobName, "Flatten mode enabled")
			}
			return tar.CreateTarGzWithOptions(tarSourceDir, tarPath, p.multiPartMode,
				p.cfg.IncludePatterns, p.cfg.ExcludePatterns, p.cfg.FlattenTar, p.cfg.TarCompression)
		}
		return tar.CreateTarGz(tarSourceDir, tarPath, p.multiPartMode, p.cfg.TarCompression)
	}

	return tarPath, createArchive, true
}

// uploadWorker processes upload operations.
func (p *Pipeline) uploadWorker(ctx context.Context, wg *sync.WaitGroup, workerID int) {
	defer wg.Done()

	for {
		select {
		case <-ctx.Done():
			goto shutdown
		case item, ok := <-p.uploadQueue:
			if !ok {
				goto shutdown
			}

			p.setActiveWorker("upload", 1)

			// Check if already uploaded
			if item.state.UploadStatus == "success" && item.state.FileID != "" {
				p.setActiveWorker("upload", -1)
				select {
				case <-ctx.Done():
					goto shutdown
				case p.jobQueue <- item:
				}
				continue
			}

			p.logf("INFO", "upload", item.state.JobName, "Uploading: %s", item.state.TarPath)
			p.reportStateChange(item.state.JobName, "upload", "in_progress", "", "", 0.0)

			// Per-upload proxy warmup for Basic proxy mode.
			// Prevents proxy session expiry during long batch runs.
			if strings.ToLower(p.cfg.ProxyMode) == "basic" {
				if err := inthttp.WarmupProxyConnection(ctx, p.cfg); err != nil {
					p.logf("WARN", "upload", item.state.JobName, "Proxy warmup failed: %v (continuing anyway)", err)
				}
			}

			var cloudFile *models.CloudFile
			var err error
			maxRetries := p.cfg.MaxRetries
			if maxRetries < 1 {
				maxRetries = 1
			}

			fileInfo, err := os.Stat(item.state.TarPath)
			if err != nil {
				p.logf("ERROR", "upload", item.state.JobName, "Failed to stat file: %v", err)
				item.state.UploadStatus = "failed"
				item.state.SubmitStatus = "failed"
				item.state.ErrorMessage = p.jobFailed(err)
				p.stateMgr.UpdateState(item.state)
				p.reportStateChange(item.state.JobName, "upload", "failed", "", err.Error(), 0.0)
				p.setActiveWorker("upload", -1)
				continue
			}

			var transferHandle *transfer.Transfer

			for attempt := 1; attempt <= maxRetries; attempt++ {
				progressCallback := func(progress float64) {
					p.reportStateChange(item.state.JobName, "upload", "in_progress", "", "", progress)
				}

				if p.syncUploader != nil {
					cloudFile, err = p.syncUploader.UploadFileSync(ctx, SyncUploadParams{
						LocalPath:             item.state.TarPath,
						FolderID:              p.uploadFolderID,
						Name:                  filepath.Base(item.state.TarPath),
						SourceLabel:           "PUR",
						BatchID:               p.batchID,
						BatchLabel:            p.batchLabel,
						ExtraProgressCallback: progressCallback,
						Tags:                  p.fileTags,
					})
				} else {
					// CLI fallback: direct upload.
					// Signal active transfer since CLI fallback bypasses RunBatch.
					if transferHandle == nil {
						transferHandle = p.transferMgr.AllocateTransfer(fileInfo.Size(), 1)
					}
					ratelimit.GlobalStore().BeginTransferActivity()
					cloudFile, err = upload.UploadFile(ctx, upload.UploadParams{
						LocalPath:        item.state.TarPath,
						FolderID:         p.uploadFolderID,
						APIClient:        p.apiClient,
						ProgressCallback: progressCallback,
						TransferHandle:   transferHandle,
						OutputWriter:     io.Discard,
						OnRetry:          p.retryLogger("upload", item.state.JobName),
					})
					ratelimit.GlobalStore().EndTransferActivity()
					if err == nil && cloudFile != nil {
						p.applyFileTags(ctx, cloudFile.ID, item.state.JobName)
					}
				}

				if err == nil {
					break
				}

				errStr := err.Error()
				isTimeout := strings.Contains(errStr, "timeout") ||
					strings.Contains(errStr, "SocketTimeoutException") ||
					strings.Contains(errStr, "connection reset") ||
					strings.Contains(errStr, "EOF")

				if isTimeout && attempt < maxRetries {
					p.logf("WARN", "upload", item.state.JobName, "Detected proxy timeout, forcing fresh auth and retrying...")
					// Warmup proxy on retry to re-establish session
					if strings.ToLower(p.cfg.ProxyMode) == "basic" {
						_ = inthttp.WarmupProxyConnection(ctx, p.cfg)
					}
					if strings.ToLower(p.cfg.ProxyMode) == "basic" || strings.ToLower(p.cfg.ProxyMode) == "ntlm" {
						p.logf("INFO", "upload", item.state.JobName, "Waiting 2 seconds before retry...")
						time.Sleep(2 * time.Second)
					}
					p.logf("INFO", "upload", item.state.JobName, "Retry attempt %d/%d", attempt+1, maxRetries)
					continue
				}

				break
			}

			if err != nil {
				if strings.Contains(err.Error(), "timeout") {
					p.logf("ERROR", "upload", item.state.JobName, "Failed after %d retries: %v", maxRetries, err)
				} else {
					p.logf("ERROR", "upload", item.state.JobName, "Failed: %v", err)
				}
				item.state.UploadStatus = "failed"
				item.state.SubmitStatus = "failed"
				item.state.ErrorMessage = p.jobFailed(err)
				p.stateMgr.UpdateState(item.state)
				p.reportStateChange(item.state.JobName, "upload", "failed", "", err.Error(), 0.0)
				p.setActiveWorker("upload", -1)
				if transferHandle != nil {
					transferHandle.Complete()
				}
				continue
			}

			item.state.FileID = cloudFile.ID
			item.state.UploadStatus = "success"
			item.state.ErrorMessage = ""
			// Before the archive is deleted and before the job is created: an
			// unrecorded file ID means a restart re-uploads, which it cannot do
			// once the archive is gone, and cannot attach what was uploaded.
			if err := p.checkpoint(item, "upload"); err != nil {
				p.setActiveWorker("upload", -1)
				if transferHandle != nil {
					transferHandle.Complete()
				}
				continue
			}
			p.reportStateChange(item.state.JobName, "upload", "completed", "", "", 1.0)
			p.logf("INFO", "upload", item.state.JobName, "Success: File ID %s", cloudFile.ID)

			// Clean up tar file if requested
			if p.rmTarOnSuccess && item.state.TarPath != "" {
				if err := p.safeRemoveTar(item.state.TarPath, item.state.JobName); err != nil {
					p.logf("WARN", "upload", item.state.JobName, "Tar cleanup skipped: %v", err)
				}
			}

			if transferHandle != nil {
				transferHandle.Complete()
			}

			p.setActiveWorker("upload", -1)
			select {
			case <-ctx.Done():
				goto shutdown
			case p.jobQueue <- item:
			}
		}
	}

shutdown:
	p.mu.Lock()
	p.activeWorkers["upload_finished"]++
	if p.activeWorkers["upload_finished"] == p.uploadWorkers {
		go func() {
			<-p.feederDone
			p.closeJobOnce.Do(func() { close(p.jobQueue) })
		}()
	}
	p.mu.Unlock()
}

// checkpoint persists the item's state and reports whether the pipeline may go
// on to the next irreversible step with it.
//
// The state file is the run's only record of what has already happened, so a
// write that failed has to stop the item before anything that cannot be undone:
// deleting the archive that was just uploaded, creating a job whose ID would
// exist only in memory, or submitting one. Each of those left a restart with
// nothing to work from — an archive to upload that is gone, or a second job for
// work the platform is already running.
//
// The item is marked failed so the end-of-run count reports it, and a resume
// retries the stage. Retrying is safe precisely because nothing reached disk.
func (p *Pipeline) checkpoint(item *workItem, stage string) error {
	err := p.stateMgr.UpdateState(item.state)
	if err == nil {
		return nil
	}

	reason := fmt.Sprintf("could not record %s state: %v", stage, err)
	p.logf("ERROR", stage, item.state.JobName, "%s", reason)

	item.state.SubmitStatus = "failed"
	item.state.ErrorMessage = reason
	// The same write is about to fail again; this is for the in-memory map
	// countFailedJobs reads, which UpdateState owns.
	_ = p.stateMgr.UpdateState(item.state)

	p.reportStateChange(item.state.JobName, stage, "failed", item.state.JobID, reason, 0.0)
	return errors.New(reason)
}

// safeRemoveTar safely deletes a tar file with multiple guardrails.
func (p *Pipeline) safeRemoveTar(tarPath, jobName string) error {
	// 1. Canonical path: resolve symlinks, get absolute path
	canonical, err := filepath.EvalSymlinks(tarPath)
	if err != nil {
		return fmt.Errorf("cannot resolve path %s: %w", tarPath, err)
	}
	canonical, err = filepath.Abs(canonical)
	if err != nil {
		return fmt.Errorf("cannot get absolute path for %s: %w", tarPath, err)
	}

	// 2. Must sit directly in this batch's own archive directory. That is the
	// ownership test: a filename shape can be arrived at by coincidence, but
	// only this batch writes into the directory archiveNamespace named for it.
	// Both sides are symlink-resolved because canonical already is, and a
	// symlinked parent would otherwise never compare equal.
	nsDir, err := filepath.Abs(p.tempDir)
	if err != nil {
		return fmt.Errorf("cannot get absolute path for %s: %w", p.tempDir, err)
	}
	if resolved, errNS := filepath.EvalSymlinks(nsDir); errNS == nil {
		nsDir = resolved
	}
	if !strings.HasPrefix(filepath.Base(nsDir), archiveNamespacePrefix) {
		return fmt.Errorf("%s is not an Interlink archive directory", nsDir)
	}
	if filepath.Dir(canonical) != nsDir {
		return fmt.Errorf("path %s is not in this batch's archive directory %s", canonical, nsDir)
	}

	// 3. Must be a regular file (not directory, symlink, etc.)
	info, err := os.Lstat(tarPath) // Lstat to detect symlinks
	if err != nil {
		return fmt.Errorf("cannot stat %s: %w", tarPath, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("not a regular file: %s (mode=%s)", tarPath, info.Mode())
	}

	// 4. Expected extension
	base := filepath.Base(canonical)
	if !strings.HasSuffix(base, ".tar.gz") && !strings.HasSuffix(base, ".tar") {
		return fmt.Errorf("unexpected extension for tar file: %s", base)
	}

	// 5. Filename must contain FNV hash suffix (created by GenerateTarPath)
	// Pattern: name_XXXXXXXX.tar.gz where X is hex
	if !pathutil.HasFNVSuffix(base) {
		return fmt.Errorf("filename lacks FNV hash suffix (not created by Interlink): %s", base)
	}

	if err := os.Remove(tarPath); err != nil {
		return fmt.Errorf("failed to remove %s: %w", tarPath, err)
	}
	p.logf("INFO", "upload", jobName, "Removed tar file: %s", tarPath)
	return nil
}

// jobWorker processes job creation and submission
func (p *Pipeline) jobWorker(ctx context.Context, wg *sync.WaitGroup, workerID int) {
	defer wg.Done()

	for {
		select {
		case <-ctx.Done():
			return
		case item, ok := <-p.jobQueue:
			if !ok {
				return
			}

			p.setActiveWorker("job", 1)

			if item.state.JobID != "" && item.state.SubmitStatus == "success" {
				p.setActiveWorker("job", -1)
				p.incrementCompleted()
				continue
			}

			if item.state.JobID == "" {
				// Wait for version resolution (concurrent with tar/upload)
				select {
				case <-ctx.Done():
					p.setActiveWorker("job", -1)
					continue
				case <-p.versionsResolved:
				}

				// Apply resolved version
				if p.resolvedVersions != nil {
					key := item.jobSpec.AnalysisCode + ":" + item.jobSpec.AnalysisVersion
					if code, ok := p.resolvedVersions[key]; ok {
						p.logf("INFO", "job", item.state.JobName,
							"Resolved version %q -> %q", item.jobSpec.AnalysisVersion, code)
						item.jobSpec.AnalysisVersion = code
					}
				}

				p.logf("INFO", "job", item.state.JobName, "Creating job: %s", item.jobSpec.JobName)
				p.reportStateChange(item.state.JobName, "create", "in_progress", "", "", 0.0)

				// With nothing of its own to archive, nothing was tarred or
				// uploaded, so the upload stage's FileID is empty; inputs come from
				// any pre-specified file IDs (possibly none) plus batch-level Common
				// Files, merged in BuildJobRequest.
				var fileIDs []string
				if !hasLocalArchive(item.jobSpec) {
					fileIDs = item.jobSpec.InputFiles
				} else {
					fileIDs = []string{item.state.FileID}
				}
				jobReq, err := BuildJobRequest(item.jobSpec, fileIDs, p.sharedFileIDs, p.decompressCommon)
				if err != nil {
					p.logf("ERROR", "job", item.state.JobName, "Failed to build request: %v", err)
					p.failBeforeCreate(item, err.Error())
					p.setActiveWorker("job", -1)
					continue
				}

				previousSubmitStatus, err := p.recordCreateIntent(item)
				if err != nil {
					p.setActiveWorker("job", -1)
					continue
				}

				jobResp, err := p.apiClient.CreateJob(ctx, *jobReq)
				if err != nil {
					if errors.Is(err, api.ErrJobMayExist) {
						p.recordIndeterminateCreate(item, err)
						p.setActiveWorker("job", -1)
						continue
					}
					p.logf("ERROR", "job", item.state.JobName, "Failed to create: %v", err)
					item.state.SubmitStatus = "failed"
					item.state.ErrorMessage = p.jobFailed(err)
					p.stateMgr.UpdateState(item.state)
					p.reportStateChange(item.state.JobName, "create", "failed", "", err.Error(), 0.0)
					p.setActiveWorker("job", -1)
					continue
				}

				item.state.JobID = jobResp.ID
				// The outcome replaces the intent: the platform named the job,
				// so there is nothing left for anyone to check for — including
				// the unconfirmed creation a recreation was authorized to
				// supersede, or a creation that failed before, whose cause goes
				// with it.
				item.state.SubmitStatus = previousSubmitStatus
				if item.recreate || previousSubmitStatus == "failed" {
					item.state.SubmitStatus, item.state.ErrorMessage = "pending", ""
				}
				// Before submission: a job whose ID exists only in memory is a
				// job a restart creates and submits all over again.
				if err := p.checkpoint(item, "create"); err != nil {
					p.setActiveWorker("job", -1)
					continue
				}
				p.reportStateChange(item.state.JobName, "create", "completed", jobResp.ID, "", 0.0)
				p.logf("INFO", "job", item.state.JobName, "Created: Job ID %s", jobResp.ID)

				// Apply user tags. The job-creation body's "tags" field is ignored
				// by the platform; tags must be POSTed one at a time to the
				// per-job tags endpoint. Non-fatal: a tag failure does not fail
				// the job.
				for _, tag := range item.jobSpec.Tags {
					if tag == "" {
						continue
					}
					if err := p.apiClient.AddJobTag(ctx, jobResp.ID, tag); err != nil {
						p.logf("WARN", "job", item.state.JobName, "Failed to apply tag %q: %v", tag, err)
					}
				}

				// Org-scoped project assignment. An explicit code overrides — job
				// spec first, then config; an empty one resolves from the API key,
				// so choosing a project is enough on its own. Precedence is owned
				// by Client.AssignProjectToJob.
				if item.jobSpec.ProjectID != "" {
					orgCode := item.jobSpec.OrgCode
					if orgCode == "" {
						orgCode = p.cfg.OrgCode
					}
					maxAssignRetries := 3
					for assignAttempt := 1; assignAttempt <= maxAssignRetries; assignAttempt++ {
						err := p.apiClient.AssignProjectToJob(ctx, orgCode, item.state.JobID, item.jobSpec.ProjectID)
						if err == nil {
							p.logf("INFO", "job", item.state.JobName, "Project assignment successful")
							break
						}
						p.logf("WARN", "job", item.state.JobName, "Project assignment attempt %d failed: %v", assignAttempt, err)
						// Not transient, so retrying only stalls the worker for the
						// back-off; see api.ErrOrgCodeUnavailable.
						if errors.Is(err, api.ErrOrgCodeUnavailable) {
							break
						}
						if assignAttempt < maxAssignRetries {
							time.Sleep(time.Duration(min(60, 1<<uint(assignAttempt))) * time.Second)
						}
					}
					// Non-fatal: job continues even if assignment fails
				}
			}

			if submitDue(item.state, item.jobSpec.SubmitMode) {
				p.logf("INFO", "job", item.state.JobName, "Submitting job %s", item.state.JobID)
				p.reportStateChange(item.state.JobName, "submit", "in_progress", item.state.JobID, "", 0.0)

				err := p.apiClient.SubmitJob(ctx, item.state.JobID)
				if err != nil {
					if ctx.Err() != nil {
						// The cancel cut the submit off, which says nothing of the
						// job: left pending rather than failed, a resume submits it.
						p.logf("WARN", "job", item.state.JobName, "Submit of job %s cancelled; it stays pending", item.state.JobID)
						p.reportStateChange(item.state.JobName, "submit", "pending", item.state.JobID, "", 0.0)
						p.setActiveWorker("job", -1)
						continue
					}
					p.logf("ERROR", "job", item.state.JobName, "Failed to submit: %v", err)
					item.state.SubmitStatus = "failed"
					item.state.ErrorMessage = p.jobFailed(err)
					p.stateMgr.UpdateState(item.state)
					p.reportStateChange(item.state.JobName, "submit", "failed", item.state.JobID, err.Error(), 0.0)
					p.setActiveWorker("job", -1)
					continue
				}

				item.state.SubmitStatus = "success"
				if err := p.checkpoint(item, "submit"); err != nil {
					// Nothing irreversible is left to stop, but the run must not
					// call this job done: the state file still shows it pending,
					// so a resume submits the running job a second time unless
					// someone reconciles it first. Hence the job ID in the line.
					p.logf("ERROR", "job", item.state.JobName,
						"Job %s was submitted but its state could not be recorded; "+
							"a resume from this state file would submit it again",
						item.state.JobID)
					p.setActiveWorker("job", -1)
					continue
				}
				p.reportStateChange(item.state.JobName, "submit", "completed", item.state.JobID, "", 0.0)
				p.logf("INFO", "job", item.state.JobName, "Submitted successfully")
			} else if item.state.SubmitStatus != "success" && item.state.SubmitStatus != "failed" {
				item.state.SubmitStatus = "skipped"
				p.stateMgr.UpdateState(item.state)
			}

			p.setActiveWorker("job", -1)
			p.incrementCompleted()
		}
	}
}

// BuildJobRequest builds a job request from job spec.
// This is the single source of truth for JobSpec -> JobRequest conversion.
// Used by both GUI (single job tab) and PUR pipeline.
// fileIDs are the primary input files; ExtraInputFileIDs from spec are also included.
// sharedFileIDs are pipeline-level shared files (from --common-input-files) attached to every job.
// decompressCommon controls whether those shared files are decompressed on the cluster.
func BuildJobRequest(spec models.JobSpec, fileIDs []string, sharedFileIDs []string, decompressCommon bool) (*models.JobRequest, error) {
	// Parse license settings (optional - empty string is valid)
	var licenseEnv map[string]string
	if spec.LicenseSettings != "" {
		var err error
		licenseEnv, err = config.ParseLicenseJSON(spec.LicenseSettings)
		if err != nil {
			return nil, fmt.Errorf("invalid license settings: %w", err)
		}
	}

	// Build input files from provided file IDs
	inputFiles := make([]models.InputFileRequest, 0, len(fileIDs))
	for _, id := range fileIDs {
		if id != "" {
			inputFiles = append(inputFiles, models.InputFileRequest{
				ID:         id,
				Decompress: !spec.NoDecompress,
			})
		}
	}

	// Add extra input files if specified in spec (per-job)
	if spec.ExtraInputFileIDs != "" {
		extraIDs := strings.Split(spec.ExtraInputFileIDs, ",")
		for _, id := range extraIDs {
			id = strings.TrimSpace(id)
			if id != "" {
				inputFiles = append(inputFiles, models.InputFileRequest{
					ID:         id,
					Decompress: true,
				})
			}
		}
	}

	// Add shared files (pipeline-level --common-input-files), deduplicating
	// against files already in the list.
	if len(sharedFileIDs) > 0 {
		seen := make(map[string]bool, len(inputFiles))
		for _, f := range inputFiles {
			seen[f.ID] = true
		}
		for _, id := range sharedFileIDs {
			if !seen[id] {
				inputFiles = append(inputFiles, models.InputFileRequest{
					ID:         id,
					Decompress: decompressCommon,
				})
				seen[id] = true
			}
		}
	}

	// A user-defined license feature needs both halves: a name with no count, or a
	// count with no name, is not a payload the platform accepts, and quietly
	// dropping half of what the user asked for would submit a job that takes no
	// license at all.
	var userLicense any
	switch {
	case spec.LicenseFeatureName != "" && spec.LicensesPerJob > 0:
		userLicense = models.NewUserDefinedLicense(spec.LicenseFeatureName, spec.LicensesPerJob)
	case spec.LicenseFeatureName != "":
		return nil, fmt.Errorf("license feature %q needs a licenses-per-job count greater than zero", spec.LicenseFeatureName)
	case spec.LicensesPerJob != 0:
		// Not "> 0": CSV parsing accepts a negative integer, and treating that as
		// "unset" would drop the half-pair silently instead of reporting it.
		return nil, fmt.Errorf("licenses per job is set to %d but no license feature name was given", spec.LicensesPerJob)
	}

	// Build job request
	jobReq := &models.JobRequest{
		Name: spec.JobName,
		JobAnalyses: []models.JobAnalysisRequest{
			{
				Command: spec.Command,
				Analysis: models.AnalysisRequest{
					Code:    spec.AnalysisCode,
					Version: spec.AnalysisVersion,
				},
				Hardware: models.HardwareRequest{
					CoreType: models.CoreTypeRequest{
						Code: spec.CoreType,
					},
					CoresPerSlot: spec.CoresPerSlot,
					Slots:        spec.Slots,
					Walltime:     walltimeHoursToAPI(spec.WalltimeHours),
				},
				InputFiles:                 inputFiles,
				EnvVars:                    licenseEnv,
				UseRescaleLicense:          false,
				OnDemandLicenseSeller:      nil,
				UserDefinedLicenseSettings: userLicense,
			},
		},
		IsLowPriority: spec.IsLowPriority,
		Tags:          spec.Tags,
		ProjectID:     spec.ProjectID,
		CIDRRule:      spec.CIDRRule,
		PublicKey:     spec.PublicKey,
		SSHPort:       spec.SSHPort,
	}

	if spec.OnDemandLicenseSeller != "" {
		jobReq.JobAnalyses[0].OnDemandLicenseSeller = &spec.OnDemandLicenseSeller
	}

	// Add automations from JobSpec
	if len(spec.Automations) > 0 {
		jobReq.JobAutomations = make([]models.JobAutomationRequest, len(spec.Automations))
		for i, autoID := range spec.Automations {
			jobReq.JobAutomations[i] = models.JobAutomationRequest{
				Automation:           models.AutomationRef{ID: autoID},
				EnvironmentVariables: map[string]string{},
			}
		}
	}

	return jobReq, nil
}

// walltimeHoursToAPI converts a user-specified walltime in hours to the value
// the Rescale job API expects, which is also in hours (NOT seconds). Rounds up
// to the next whole hour and enforces a minimum of 1 so a job never submits
// with a zero walltime.
func walltimeHoursToAPI(hours float64) int {
	if hours <= 1 {
		return 1
	}
	whole := int(hours)
	if float64(whole) < hours {
		whole++ // round fractional hours up
	}
	return whole
}

// NormalizeSubmitMode converts UI mode strings to canonical pipeline values.
// Returns "submit", "create_only", or error for unrecognized modes.
func NormalizeSubmitMode(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "yes", "true", "submit", "create_and_submit":
		return "submit", nil
	case "no", "false", "create_only", "draft":
		return "create_only", nil
	default:
		return "", fmt.Errorf("unrecognized submitMode: %q", mode)
	}
}

// shouldSubmit determines if a job should be submitted based on submit mode
func shouldSubmit(submitMode string) bool {
	normalized, err := NormalizeSubmitMode(submitMode)
	if err != nil {
		return false
	}
	return normalized == "submit"
}

// submitDue reports a created job the job worker submits: one its row asks to
// submit and that is not submitted yet.
func submitDue(st *models.JobState, submitMode string) bool {
	return shouldSubmit(submitMode) && st.SubmitStatus != "success"
}

// Stage is what a run does first for a job, judged from its recorded state.
type Stage int

// The stages, in the order a job passes through them.
const (
	StageNone         Stage = iota // nothing: the job is done, or created and not to be submitted
	StageTar                       // build the archive, then upload, create and submit
	StageUpload                    // upload the archive, then create and submit
	StageCreate                    // create, then submit
	StageSubmit                    // submit
	StageSubmitFailed              // nothing: the submit failed, and is not retried
	StageUnconfirmed               // nothing: the creation could not be confirmed
)

// ResumeStage is the stage a run starts a job at, given its recorded state, nil
// for none. skipTarUpload and recreate are PipelineOptions.SkipTarUpload and
// RecreateIndeterminate. The feeder routes by it, and the job worker submits by
// the submitDue it applies, so a dry run and a count of finished jobs that use
// it say what a run does.
//
// A job with an archive of its own resumes at the first stage its statuses do
// not record as done, and once created is submitted only if its submit was
// never tried. Any other job goes to the job worker, which creates it if it has
// no ID and submits it if submitDue.
func ResumeStage(st *models.JobState, spec models.JobSpec, skipTarUpload, recreate bool) Stage {
	s := models.JobState{TarStatus: "pending", UploadStatus: "pending", SubmitStatus: "pending"}
	if st != nil {
		s = *st
		clearStaleFailures(&s) // as the feeder does first
	}
	ownArchive := hasLocalArchive(spec) && !(skipTarUpload && s.TarStatus != "success")
	switch {
	case mayAlreadyExist(&s) && !recreate:
		return StageUnconfirmed
	case ownArchive && s.TarStatus != "success":
		return StageTar
	case ownArchive && s.UploadStatus != "success":
		return StageUpload
	case s.JobID == "":
		return StageCreate
	case ownArchive && s.SubmitStatus == "pending" && shouldSubmit(spec.SubmitMode),
		!ownArchive && submitDue(&s, spec.SubmitMode):
		return StageSubmit
	case s.SubmitStatus == "failed":
		return StageSubmitFailed
	}
	return StageNone
}

// setActiveWorker updates the active worker count
func (p *Pipeline) setActiveWorker(workerType string, delta int) {
	p.mu.Lock()
	p.activeWorkers[workerType] += delta
	if p.activeWorkers[workerType] < 0 {
		p.activeWorkers[workerType] = 0
	}
	p.mu.Unlock()
}

// incrementCompleted increments completed job count
func (p *Pipeline) incrementCompleted() {
	p.mu.Lock()
	p.completedJobs++
	p.mu.Unlock()
}

// progressReporter reports progress every 10 seconds
func (p *Pipeline) progressReporter(stop chan struct{}) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			p.mu.Lock()
			tarActive := p.activeWorkers["tar"]
			uploadActive := p.activeWorkers["upload"]
			jobActive := p.activeWorkers["job"]
			completed := p.completedJobs
			p.mu.Unlock()

			p.logf("INFO", "pipeline", "", "Active workers: tar=%d upload=%d job=%d | Completed: %d/%d",
				tarActive, uploadActive, jobActive, completed, p.totalJobs)

		case <-stop:
			return
		}
	}
}
