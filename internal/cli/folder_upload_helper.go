package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cloud/credentials"
	"github.com/rescale/rescale-int/internal/cloud/upload"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/constants"
	"github.com/rescale/rescale-int/internal/localfs"
	"github.com/rescale/rescale-int/internal/logging"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/progress"
	"github.com/rescale/rescale-int/internal/reporting"
	"github.com/rescale/rescale-int/internal/resources"
	"github.com/rescale/rescale-int/internal/transfer"
	"github.com/rescale/rescale-int/internal/transfer/folder"
	"github.com/rescale/rescale-int/internal/validation"
)

// UploadResult tracks what happened during upload
type UploadResult struct {
	FoldersCreated  int
	FilesUploaded   int
	FilesSkipped    int
	FilesIgnored    int
	TotalBytes      int64
	Errors          []UploadError
	EntriesSkipped  int
	UploadedFileIDs []string

	// Aborted is set when the user chose Abort at a conflict or error prompt.
	// Callers must treat it as a failure: files were left unprocessed on purpose.
	Aborted bool

	// Cancelled is what a run that a signal cut short ends with; see endCancelled.
	Cancelled error
}

// UploadError tracks failed uploads
type UploadError struct {
	FilePath string
	Error    error
}

// Test seams, following the same pattern as the download seams in
// download_helper.go: the folder upload path needs an API client and live cloud
// credentials, which a unit test cannot supply. Its prompts need a terminal.
var (
	checkFileExistsFn      = checkFileExists
	promptFolderConflictFn = promptFolderConflict
	promptFileConflictFn   = promptFileConflict
	promptUploadErrorFn    = promptUploadError
	uploadFileFn           = func(ctx context.Context, params upload.UploadParams) (*models.CloudFile, error) {
		return upload.UploadFile(ctx, params)
	}
)

// replacementError is why a file did not upload after the remote file it was to
// replace had been deleted, which the user must know: neither copy is there.
type replacementError struct{ error }

func (e replacementError) Error() string {
	return e.error.Error() + " (the existing remote file is already deleted, so upload this one again)"
}

func (e replacementError) Unwrap() error { return e.error }

// deleteReplaced deletes the remote file id, which the file now uploaded as
// newID replaces; an empty id is none. The platform keeps two files of one name
// in a folder, so the old one stays until the new one is there, and an upload
// that fails loses nothing. A cancel that comes in between does not leave both.
func deleteReplaced(ctx context.Context, apiClient *api.Client, id, newID string) error {
	if id == "" {
		return nil
	}
	if newID == "" || newID == id {
		return fmt.Errorf("uploaded, but the platform's answer names no new file, so the remote file it replaces (ID %s) was kept", id)
	}
	err := apiClient.DeleteFile(ctx, id)
	if err != nil && ctx.Err() != nil {
		detached, cancel := context.WithTimeout(context.WithoutCancel(ctx), constants.AbortOperationTimeout)
		defer cancel()
		err = apiClient.DeleteFile(detached, id)
	}
	if err == nil {
		return nil
	}
	if status, _ := reporting.StatusOf(err); status == http.StatusNotFound {
		return nil // someone else deleted it, or an attempt whose answer was lost did
	}
	return fmt.Errorf("uploaded, but the platform did not confirm that the remote file it replaces (ID %s) is deleted, so both may be there: %w", id, err)
}

// reportableErrors returns the failures worth showing the user. After a user
// abort, whatever was mid-flight fails with a cancellation — that is the abort
// itself, not four extra problems, and listing them buries the one line that
// explains what happened. One that cost the user a remote file is shown.
func (r *UploadResult) reportableErrors() []UploadError {
	if r == nil {
		return nil
	}
	if !r.Aborted {
		return r.Errors
	}
	kept := make([]UploadError, 0, len(r.Errors))
	for _, e := range r.Errors {
		if isCancellation(e.Error) && !errors.As(e.Error, new(replacementError)) {
			continue
		}
		kept = append(kept, e)
	}
	return kept
}

// isCancellation reports whether err is a context cancellation. The string check
// backs up errors.Is because parts of the transfer stack format the cause with %v
// and lose the chain.
func isCancellation(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "context canceled")
}

// endCancelled sets Cancelled when a signal cut the run short: when stopped
// says so, or a file was cut off as it uploaded. It counts the files that never
// started, which leave no error in Errors, and, apart from the cancel, the ones
// that failed.
func (r *UploadResult) endCancelled(ctx context.Context, stopped bool, notStarted int) {
	if ctx.Err() == nil {
		return
	}
	failed := 0
	judged := make([]error, len(r.Errors))
	for i, e := range r.Errors {
		judged[i] = e.Error
		if isCancellation(e.Error) {
			stopped = true
		} else {
			failed++
		}
	}
	if stopped {
		r.Cancelled = cancelledTransferError(ctx, "upload", notStarted, uploadsFailed(failed), judged)
	}
}

// uploadsFailed is what a folder upload with n failures ends with, once its
// summary has listed each. One can be a folder with any number of files in it.
func uploadsFailed(n int) error { return fmt.Errorf("%d upload failure(s), listed in the summary", n) }

// uploadDirOutcome turns an upload result into the command's exit status.
// A printed failure list with a zero exit status is invisible to scripts, so
// anything the summary reports as not uploaded must fail the command.
func uploadDirOutcome(result *UploadResult) error {
	if result == nil {
		return nil
	}
	if result.Aborted {
		return fmt.Errorf("upload aborted by user")
	}
	if result.Cancelled != nil {
		return result.Cancelled
	}
	if errs := result.reportableErrors(); len(errs) > 0 {
		return uploadsFailed(len(errs))
	}
	return nil
}

// uploadQuestionMu lets one question of a folder upload at a time onto the
// terminal. With two open, an answer goes to whichever of them reads first.
var uploadQuestionMu sync.Mutex

// askUpload asks one question of a folder upload that runs under ctx, once no
// other is open, unless the run has been stopped by then. The answer abort calls
// stop, which cancels ctx, before the next question can open.
func askUpload[A comparable](ctx context.Context, abort A, stop func(), ask func() (A, error)) (A, error) {
	uploadQuestionMu.Lock()
	defer uploadQuestionMu.Unlock()
	if err := ctx.Err(); err != nil {
		return abort, err
	}
	action, err := ask()
	if err == nil && action == abort {
		stop()
	}
	return action, err
}

// warmUploadCredentials pre-warms the credential caches. No client, nothing to warm
// (unit tests drive the upload workers without an API client).
func warmUploadCredentials(ctx context.Context, apiClient *api.Client, logger *logging.Logger) {
	if apiClient == nil {
		return
	}
	logger.Debug().Msg("Pre-warming credential caches")
	credentials.GetManager(apiClient).WarmAll(ctx)
}

// printSkippedLink shows an entry the folder walk left out, and why.
func printSkippedLink(w io.Writer, root string, link localfs.FileEntry) {
	rel, err := filepath.Rel(root, link.Path)
	if err != nil {
		rel = link.Path
	}
	fmt.Fprintf(w, "⚠️  %s\n", link.SkipMessage(rel))
}

// checkFileExists checks if a file with the given name exists in the folder
func checkFileExists(ctx context.Context, apiClient *api.Client, cache *folder.FolderCache, folderID, fileName string) (string, bool, error) {
	// Get contents from cache (will fetch from API if not cached)
	contents, err := cache.Get(ctx, apiClient, folderID)
	if err != nil {
		return "", false, err
	}

	for _, file := range contents.Files {
		if file.Name == fileName {
			return file.ID, true, nil
		}
	}

	return "", false, nil
}

// checkReplacement reports why the local file at path cannot take the place of
// a remote one, nil when it can. Where the platform refuses a second file of the
// name, an overwrite deletes the remote file for good before the upload starts,
// so the local file has to give up its first byte before that: a stat succeeds
// for a file this user may not open, and an open for one whose content a cloud
// drive or a network share cannot deliver.
func checkReplacement(path string) error {
	err := func() error {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !validation.IsFile(info.Mode()) {
			return errors.New("not a regular file") // opening a FIFO would block
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		if _, err = f.Read(make([]byte, 1)); err == io.EOF {
			return nil
		}
		return err
	}()
	if err != nil {
		return fmt.Errorf("cannot read the local file, so the existing remote file was kept: %w", err)
	}
	return nil
}

// cliPipelinedUploadItem implements transfer.WorkItem for uploadDirectoryPipelined.
type cliPipelinedUploadItem struct {
	fpath          string
	remoteFolderID string
	relativePath   string
	size           int64
}

func (p cliPipelinedUploadItem) FileSize() int64 { return p.size }

// uploadDirectoryPipelined coordinates streaming pipelined folder creation and file uploads.
// Uses WalkStream for streaming discovery — files start uploading before scan completes.
// Uses shared folder.RunOrchestrator for the three-part streaming pipeline.
//
// There is no continue-on-error switch here: a per-file failure never stops the
// batch, it is recorded in UploadResult.Errors and the caller decides. Only an
// explicit user Abort stops the run.
func uploadDirectoryPipelined(
	ctx context.Context,
	apiClient *api.Client,
	cache *folder.FolderCache,
	rootPath string,
	rootRemoteID string,
	includeHidden bool,
	folderConcurrency int,
	fileConcurrency int,
	skipExisting bool,
	logger *logging.Logger,
	resourceMgr *resources.Manager,
) *UploadResult {
	result := &UploadResult{}
	var resultMutex sync.Mutex

	// Abort at a prompt must stop the whole operation, not just the current file.
	// Cancelling this context drains the folder orchestrator and the upload batch.
	uploadCtx, cancelUpload := context.WithCancel(ctx)
	defer cancelUpload()
	abortUpload := func() {
		resultMutex.Lock()
		result.Aborted = true
		resultMutex.Unlock()
		cancelUpload()
	}

	// recordError appends a failure so the caller can exit non-zero. Prompt
	// failures count as failures: the file was neither uploaded nor skipped.
	recordError := func(path string, err error) {
		resultMutex.Lock()
		result.Errors = append(result.Errors, UploadError{path, err})
		resultMutex.Unlock()
	}

	// Streaming progress UI — total starts at 0, increments as files are discovered.
	uploadUI := progress.NewUploadUI(0)

	// Route this command's logs through the bars — see UploadFilesWithIDs for why.
	if uploadUI.IsTerminal() {
		logger = logger.WithOutput(uploadUI.Writer())
	}
	defer uploadUI.Wait()

	warmUploadCredentials(ctx, apiClient, logger)

	// Shared state for conflict modes
	folderConflictMode := folder.ConflictMergeOnce
	if skipExisting {
		folderConflictMode = folder.ConflictMergeAll
	}
	initialFileMode := FileOverwriteOnce
	if skipExisting {
		initialFileMode = FileSkipAll
	}
	fileConflictResolver := NewFileConflictResolver(initialFileMode)

	if resourceMgr == nil {
		panic("uploadDirectoryPipelined: resourceMgr is required (use CreateResourceManager())")
	}
	cliUploadTransferMgr := transfer.NewManager(resourceMgr)

	// Use RunBatchFromChannel with AdaptiveCount for dynamic worker scaling.
	var adaptive *transfer.AdaptiveWorkerCount
	batchCfg := transfer.BatchConfig{
		MaxWorkers:    fileConcurrency,
		ResourceMgr:   resourceMgr,
		Label:         "CLI-PIPELINED-UPLOAD",
		AdaptiveCount: &adaptive,
	}

	batchCh := make(chan cliPipelinedUploadItem, constants.WorkChannelBuffer)

	// Start RunBatchFromChannel consumer
	var batchWg sync.WaitGroup
	var batch *transfer.BatchResult
	batchWg.Add(1)
	go func() {
		defer batchWg.Done()
		batch, _ = transfer.RunBatchFromChannel(uploadCtx, batchCh, batchCfg,
			func(ctx context.Context, item cliPipelinedUploadItem) error {
				fpath := item.fpath
				remoteFolderID := item.remoteFolderID
				relativePath := item.relativePath
				fileName := filepath.Base(fpath)

				// Check if file exists. Either way this file is not uploaded, so
				// the error is recorded — a logged-and-dropped failure would leave
				// the command reporting success.
				existingFileID, exists, checkErr := checkFileExistsFn(ctx, apiClient, cache, remoteFolderID, fileName)
				if checkErr != nil {
					logger.Error().Str("file", fpath).Err(checkErr).Msg("Error checking file existence")
					recordError(fpath, checkErr)
					return nil
				}

				replaced := ""
				if exists {
					action, promptErr := fileConflictResolver.Resolve(func() (FileConflictAction, error) {
						return askUpload(uploadCtx, FileAbort, abortUpload, func() (FileConflictAction, error) {
							return promptFileConflictFn(fileName, relativePath)
						})
					})
					if promptErr != nil {
						if uploadCtx.Err() == nil {
							logger.Error().Err(promptErr).Str("file", fileName).Msg("Error prompting for file conflict")
						}
						recordError(fpath, promptErr)
						return nil
					}

					switch action {
					case FileSkipOnce, FileSkipAll:
						logger.Debug().Str("file", fileName).Msg("Ignoring existing file")
						resultMutex.Lock()
						result.FilesIgnored++
						resultMutex.Unlock()
						return nil
					case FileOverwriteOnce, FileOverwriteAll:
						if readErr := checkReplacement(fpath); readErr != nil {
							logger.Error().Str("file", fpath).Err(readErr).Msg("Existing file not replaced")
							recordError(fpath, readErr)
							return nil
						}
						replaced = existingFileID
					case FileAbort:
						logger.Info().Msg("Upload aborted by user")
						return nil
					}
				}

				// Get file info for size
				fileInfo, statErr := os.Stat(fpath)
				if statErr != nil {
					recordError(fpath, statErr)
					return nil
				}

				// Create progress bar
				fileBar := uploadUI.AddFileBar(fpath, remoteFolderID, fileInfo.Size())
				onRetry := retryReporter(fileBar, uploadUI.Writer())

				workerCount := constants.DefaultMaxConcurrent
				if adaptive != nil {
					workerCount = adaptive.Load()
				}
				transferHandle := cliUploadTransferMgr.AllocateTransfer(fileInfo.Size(), workerCount)

				// Upload file
				cloudFile, uploadErr := uploadFileFn(ctx, upload.UploadParams{
					LocalPath: fpath,
					FolderID:  remoteFolderID,
					APIClient: apiClient,
					ProgressCallback: func(fraction float64) {
						fileBar.UpdateProgress(fraction)
					},
					OnRetry:        onRetry,
					OutputWriter:   uploadUI.Writer(),
					TransferHandle: transferHandle,
				})
				transferHandle.Complete()

				if uploadErr != nil {
					fileBar.Complete("", uploadErr)
					if hint := interruptedUploadHint(fpath); hint != "" {
						fmt.Fprintf(uploadUI.Writer(), "\n💡 %s left a resume record.%s", filepath.Base(fpath), strings.TrimPrefix(hint, "\n💡"))
					}
					recordError(fpath, uploadErr)
					logger.Error().Str("file", fpath).Err(uploadErr).Msg("Failed to upload file")
					return nil
				}

				// Success
				fileBar.Complete(cloudFile.ID, nil)
				resultMutex.Lock()
				result.FilesUploaded++
				result.TotalBytes += fileInfo.Size()
				result.UploadedFileIDs = append(result.UploadedFileIDs, cloudFile.ID)
				resultMutex.Unlock()
				if delErr := deleteReplaced(ctx, apiClient, replaced, cloudFile.ID); delErr != nil {
					logger.Error().Str("file", fpath).Err(delErr).Msg("Existing file not deleted")
					recordError(fpath, delErr)
				}
				return nil
			})
	}()

	unmapped := 0 // files below a folder that was skipped or not created
	orchestratorDone := make(chan struct{})

	// rootPath is already resolved by caller (folders.go) — no need to double-resolve.
	dispatchDone, orchResult := folder.RunOrchestrator(uploadCtx,
		folder.OrchestratorConfig{
			RootPath:          rootPath,
			RootRemoteID:      rootRemoteID,
			IncludeHidden:     includeHidden,
			FolderConcurrency: folderConcurrency,
			ConflictMode:      folderConflictMode,
			ConflictPrompt: func(name string) (folder.ConflictAction, error) {
				return askUpload(uploadCtx, folder.ConflictAbort, abortUpload, func() (folder.ConflictAction, error) {
					return promptFolderConflictFn(name)
				})
			},
			Logger:         logger,
			APIClient:      apiClient,
			Cache:          cache,
			ProgressWriter: uploadUI.Writer(),
		},
		folder.OrchestratorCallbacks[cliPipelinedUploadItem]{
			OnFileDiscovered: func(snap folder.ProgressSnapshot) {
				uploadUI.IncrementTotal()
			},
			OnSkippedEntry: func(link localfs.FileEntry) {
				printSkippedLink(uploadUI.Writer(), rootPath, link)
				resultMutex.Lock()
				result.EntriesSkipped++
				resultMutex.Unlock()
			},
			OnUnreadableFolder: func(dir localfs.FileEntry) {
				logger.Error().Str("folder", dir.Path).Err(dir.Err).Msg("Failed to read folder")
				recordError(dir.Path, dir.Err)
			},
			OnFolderReady:      nil, // CLI: no folder progress events
			OnOrchestratorDone: func(*folder.OrchestratorResult) { close(orchestratorDone) },
			BuildItem: func(file localfs.FileEntry, remoteFolderID, rootPath string) cliPipelinedUploadItem {
				relativePath, relErr := filepath.Rel(rootPath, filepath.Dir(file.Path))
				if relErr != nil {
					relativePath = filepath.Base(filepath.Dir(file.Path))
				} else if relativePath == "." {
					relativePath = filepath.Base(rootPath)
				}
				uploadUI.SetFolderPath(remoteFolderID, relativePath)
				return cliPipelinedUploadItem{
					fpath:          file.Path,
					remoteFolderID: remoteFolderID,
					relativePath:   relativePath,
					size:           file.Size,
				}
			},
			OnUnmappedFiles: func(parentDir string, count int) {
				unmapped += count
				logger.Warn().Int("count", count).Str("dir", parentDir).Msg("Skipping files in unmapped folder")
			},
		},
		batchCh,
	)

	// Wait for orchestrator + dispatcher to finish sending all items to batchCh.
	// After a cancel the dispatcher does not wait for the orchestrator, which
	// may still be writing orchResult.
	<-dispatchDone
	<-orchestratorDone

	// Scan and folder-creation failures are operation-wide: record them so the
	// command exits non-zero instead of printing a summary of what it skipped.
	// An Abort is not among them: it has cancelled uploadCtx by the time a folder
	// ends with it, and a cancelled orchestrator reports neither error.
	if orchResult.WalkError != nil {
		logger.Error().Err(orchResult.WalkError).Msg("Walk error during streaming scan")
		recordError(rootPath, orchResult.WalkError)
	}
	if orchResult.FolderError != nil {
		folderErr := api.ExplainFolderNameTaken(orchResult.FolderError)
		logger.Error().Err(folderErr).Msg("Folder creation failed")
		failed := rootPath
		if refused := (folder.NameRefusedError{}); errors.As(folderErr, &refused) {
			failed = refused.LocalPath
		}
		recordError(failed, folderErr)
	}

	// Wait for RunBatchFromChannel to finish all uploads
	batchWg.Wait()

	// Every file the batch started counts as completed: its worker returns nil.
	notStarted := orchResult.DiscoveredFiles - unmapped - batch.Completed
	if orchResult.Cancelled {
		result.endCancelled(ctx, true, 0) // not every file was found, so there is no count to give
	} else {
		result.endCancelled(ctx, notStarted > 0, notStarted)
	}

	result.FoldersCreated = orchResult.FoldersCreated
	return result
}

// cliUploadWorkItem implements transfer.WorkItem for uploadFiles RunBatch.
type cliUploadWorkItem struct {
	fpath  string
	size   int64
	folder bool // one the scan could not read, see folder.BuildDirectoryTree
}

func (u cliUploadWorkItem) FileSize() int64 { return u.size }

// uploadFiles uploads all files with progress tracking and conflict/error handling.
func uploadFiles(
	ctx context.Context,
	rootPath string,
	files []string,
	mapping map[string]string,
	apiClient *api.Client,
	cache *folder.FolderCache,
	uploadUI *progress.UploadUI,
	fileConflictResolver *ConflictResolver[FileConflictAction],
	errorResolver *ConflictResolver[ErrorAction],
	continueOnError bool,
	maxConcurrent int,
	cfg *config.Config,
	logger *logging.Logger,
	resourceMgr *resources.Manager,
) (*UploadResult, error) {
	result := &UploadResult{}
	var resultMutex sync.Mutex

	// Abort at a prompt must stop the batch, not just skip the current file.
	batchCtx, cancelBatch := context.WithCancel(ctx)
	defer cancelBatch()
	abortUpload := func() {
		resultMutex.Lock()
		result.Aborted = true
		resultMutex.Unlock()
		cancelBatch()
	}

	// recordError appends a failure so the caller can exit non-zero. Prompt
	// failures count as failures: the file was neither uploaded nor skipped.
	recordError := func(path string, err error) {
		resultMutex.Lock()
		result.Errors = append(result.Errors, UploadError{path, err})
		resultMutex.Unlock()
	}

	// ignoreExisting accounts for a file the user chose to leave untouched. It
	// is not an error, so it is counted separately from skips and failures.
	ignoreExisting := func(fileName string) {
		logger.Debug().Str("file", fileName).Msg("Ignoring existing file")
		fmt.Fprintf(uploadUI.Writer(), "  ⏭  Ignoring existing file: %s\n", fileName)
		resultMutex.Lock()
		result.FilesIgnored++
		resultMutex.Unlock()
	}

	// abortByUser reports the user's Abort choice and stops the whole batch.
	abortByUser := func() {
		logger.Info().Msg("Upload aborted by user")
		abortUpload()
	}

	// fail records why a file was not uploaded. Without --continue-on-error it
	// first asks the user whether to go on with the others; a stopped run asks
	// nothing. msg is the log line of a failure nobody is asked about.
	fail := func(ctx context.Context, fpath string, err error, msg string) {
		if continueOnError || ctx.Err() != nil {
			recordError(fpath, err)
			logger.Error().Str("file", fpath).Err(err).Msg(msg)
			return
		}
		action, promptErr := errorResolver.Resolve(func() (ErrorAction, error) {
			return askUpload(ctx, ErrorAbort, abortUpload, func() (ErrorAction, error) {
				return promptUploadErrorFn(filepath.Base(fpath), err)
			})
		})
		switch {
		case ctx.Err() != nil && promptErr != nil: // stopped while another question was open
			recordError(fpath, err)
		case promptErr != nil:
			logger.Error().Err(promptErr).Msg("Error prompting user")
			recordError(fpath, fmt.Errorf("%w; %v", err, promptErr))
		case action == ErrorAbort:
			recordError(fpath, err)
			abortByUser()
		default:
			recordError(fpath, err)
		}
	}

	// resolveConflict asks what to do about a remote file of the same name,
	// naming the folder the user sees. ok is false when the prompt itself
	// failed, or the local file cannot replace the remote one — that has already
	// been recorded against fpath, and the caller must stop working on that file.
	resolveConflict := func(fpath, relativePath, fileName string) (action FileConflictAction, ok bool) {
		action, promptErr := fileConflictResolver.Resolve(func() (FileConflictAction, error) {
			folderPath := filepath.Dir(relativePath)
			if folderPath == "." {
				folderPath = filepath.Base(rootPath)
			}
			return askUpload(batchCtx, FileAbort, abortUpload, func() (FileConflictAction, error) {
				return promptFileConflictFn(fileName, folderPath)
			})
		})
		if promptErr != nil {
			if batchCtx.Err() == nil {
				logger.Error().Err(promptErr).Msg("Error prompting user")
			}
			recordError(fpath, promptErr)
			return action, false
		}
		if action == FileOverwriteOnce || action == FileOverwriteAll {
			if err := checkReplacement(fpath); err != nil {
				fail(batchCtx, fpath, err, "Existing file not replaced")
				return action, false
			}
		}
		return action, true
	}

	warmUploadCredentials(ctx, apiClient, logger)
	if resourceMgr == nil {
		panic("uploadFiles: resourceMgr is required (use CreateResourceManager())")
	}
	seqTransferMgr := transfer.NewManager(resourceMgr)

	items := make([]cliUploadWorkItem, len(files))
	for i, f := range files {
		items[i].fpath = f
		if info, statErr := os.Stat(f); statErr == nil {
			items[i].size, items[i].folder = info.Size(), info.IsDir()
		}
	}

	batchCfg := transfer.BatchConfig{
		MaxWorkers:  maxConcurrent,
		ResourceMgr: resourceMgr,
		Label:       "CLI-UPLOAD",
	}
	adaptiveWorkers := transfer.ComputedWorkers(items, batchCfg)

	// BatchResult.Completed counts the files started, not uploaded: many nil
	// returns are skips/conflicts. All real outcomes are tracked by manual counters.
	batch := transfer.RunBatch(batchCtx, items, batchCfg, func(ctx context.Context, item cliUploadWorkItem) error {
		fpath := item.fpath

		// Get parent directory
		dirPath := filepath.Dir(fpath)
		remoteFolderID, ok := mapping[dirPath]
		if !ok {
			resultMutex.Lock()
			result.FilesSkipped++
			resultMutex.Unlock()
			logger.Info().Str("file", fpath).Msg("Skipping file (parent folder was skipped)")
			return nil
		}

		if item.folder {
			_, readErr := os.ReadDir(fpath)
			readErr = cmp.Or(readErr, errors.New("the scan failed to read it"))
			fail(ctx, fpath, localfs.UnreadableFolder(readErr), "Failed to read folder")
			return nil
		}

		fileName := filepath.Base(fpath)
		relativePath, relErr := filepath.Rel(rootPath, fpath)
		if relErr != nil {
			relativePath = fileName
		}

		// SAFE MODE: Check if file exists before uploading (uses cache)
		var existingFileID string
		var exists bool
		var checkErr error

		if cfg.CheckConflictsBeforeUpload {
			existingFileID, exists, checkErr = checkFileExistsFn(ctx, apiClient, cache, remoteFolderID, fileName)
		}

		if cfg.CheckConflictsBeforeUpload && checkErr != nil {
			fail(ctx, fpath, checkErr, "Error checking file existence")
			return nil
		}

		// SAFE MODE: Handle conflicts BEFORE upload
		replaced := ""
		if cfg.CheckConflictsBeforeUpload && exists {
			action, ok := resolveConflict(fpath, relativePath, fileName)
			if !ok {
				return nil
			}

			switch action {
			case FileSkipOnce, FileSkipAll:
				ignoreExisting(fileName)
				return nil
			case FileOverwriteOnce, FileOverwriteAll:
				replaced = existingFileID
			case FileAbort:
				abortByUser()
				return nil
			}
		}

		// Get file info
		fileInfo, statErr := os.Stat(fpath)
		if statErr != nil {
			fail(ctx, fpath, statErr, "Error getting file info")
			return nil
		}

		// Create progress bar for this file
		fileBar := uploadUI.AddFileBar(fpath, remoteFolderID, fileInfo.Size())
		onRetry := retryReporter(fileBar, uploadUI.Writer())

		seqHandle := seqTransferMgr.AllocateTransfer(fileInfo.Size(), adaptiveWorkers)

		// Upload with progress callback
		cloudFile, uploadErr := uploadFileFn(ctx, upload.UploadParams{
			LocalPath: fpath,
			FolderID:  remoteFolderID,
			APIClient: apiClient,
			ProgressCallback: func(prog float64) {
				fileBar.UpdateProgress(prog)
			},
			OnRetry:        onRetry,
			OutputWriter:   uploadUI.Writer(),
			TransferHandle: seqHandle,
		})
		seqHandle.Complete()

		fileID := ""
		if cloudFile != nil {
			fileID = cloudFile.ID
		}

		if uploadErr != nil {
			fileBar.Complete(fileID, uploadErr)

			// FAST MODE: Handle conflict detected on upload
			if !cfg.CheckConflictsBeforeUpload && api.IsFileExistsError(uploadErr) {
				logger.Warn().Str("file", fileName).Msg("File already exists (detected on upload)")

				// Query folder to get existing file ID — use cache with stale fallback
				contents, queryErr := cache.Get(ctx, apiClient, remoteFolderID)
				if queryErr != nil {
					logger.Error().Err(queryErr).Msg("Failed to query folder after conflict")
					recordError(fpath, queryErr)
					return nil
				}

				foundExisting := false
				for _, file := range contents.Files {
					if file.Name == fileName {
						existingFileID = file.ID
						foundExisting = true
						break
					}
				}

				// Stale-cache fallback: invalidate and retry once
				if !foundExisting {
					cache.Invalidate(remoteFolderID)
					contents, queryErr = cache.Get(ctx, apiClient, remoteFolderID)
					if queryErr == nil {
						for _, file := range contents.Files {
							if file.Name == fileName {
								existingFileID = file.ID
								foundExisting = true
								break
							}
						}
					}
				}

				if !foundExisting {
					logger.Error().Msg("File exists error but couldn't find existing file")
					recordError(fpath, uploadErr)
					return nil
				}

				action, ok := resolveConflict(fpath, relativePath, fileName)
				if !ok {
					return nil
				}

				switch action {
				case FileSkipOnce, FileSkipAll:
					ignoreExisting(fileName)
					return nil

				case FileOverwriteOnce, FileOverwriteAll:
					logger.Info().Str("file", fileName).Str("file_id", existingFileID).Msg("Deleting existing file for overwrite")
					if delErr := apiClient.DeleteFile(ctx, existingFileID); delErr != nil {
						logger.Error().Err(delErr).Msg("Failed to delete existing file")
						recordError(fpath, delErr)
						return nil
					}

					logger.Info().Str("file", fileName).Msg("Retrying upload after deletion")
					cloudFile, retryErr := uploadFileFn(ctx, upload.UploadParams{
						LocalPath: fpath,
						FolderID:  remoteFolderID,
						APIClient: apiClient,
						ProgressCallback: func(prog float64) {
							fileBar.UpdateProgress(prog)
						},
						OnRetry:      onRetry,
						OutputWriter: uploadUI.Writer(),
					})

					if retryErr != nil {
						fileBar.Complete("", retryErr)
						logger.Error().Err(retryErr).Msg("Upload failed after overwrite")
						recordError(fpath, replacementError{retryErr})
						return nil
					}

					fileBar.Complete(cloudFile.ID, nil)
					resultMutex.Lock()
					result.FilesUploaded++
					result.TotalBytes += cloudFile.DecryptedSize
					resultMutex.Unlock()
					logger.Info().Str("file", fileName).Str("file_id", cloudFile.ID).Msg("Upload successful (after overwrite)")
					return nil

				case FileAbort:
					abortByUser()
					return nil
				}

				return nil
			}

			// Handle other upload errors
			fail(ctx, fpath, uploadErr, "Upload failed")
			return nil
		}

		// Mark upload as successful
		fileBar.Complete(fileID, nil)

		resultMutex.Lock()
		result.FilesUploaded++
		result.TotalBytes += fileInfo.Size()
		if fileID != "" {
			result.UploadedFileIDs = append(result.UploadedFileIDs, fileID)
		}
		resultMutex.Unlock()
		if delErr := deleteReplaced(ctx, apiClient, replaced, fileID); delErr != nil {
			fail(ctx, fpath, delErr, "Existing file not deleted")
		}
		return nil
	})
	notStarted := len(items) - batch.Completed
	result.endCancelled(ctx, notStarted > 0, notStarted)

	return result, nil
}
