package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cloud"
	"github.com/rescale/rescale-int/internal/cloud/credentials"
	"github.com/rescale/rescale-int/internal/cloud/state"
	"github.com/rescale/rescale-int/internal/cloud/upload"
	"github.com/rescale/rescale-int/internal/config"
	inthttp "github.com/rescale/rescale-int/internal/http"
	"github.com/rescale/rescale-int/internal/logging"
	"github.com/rescale/rescale-int/internal/progress"
	"github.com/rescale/rescale-int/internal/reporting"
	"github.com/rescale/rescale-int/internal/transfer"
	"github.com/rescale/rescale-int/internal/util/glob"
)

// retryBar is the part of a progress bar that a retry notice touches. Both
// progress.FileBar and progress.DownloadFileBar satisfy it.
type retryBar interface {
	SetRetry(count int)
}

// retryReporter builds the OnRetry hook for a transfer: label the bar with the
// retry count, and from the second retry print one line through the progress
// writer. Writing through the UI's writer keeps the line above the bars instead
// of tearing them (mpb owns the terminal while bars are live).
func retryReporter(bar retryBar, w io.Writer) func(cloud.RetryEvent) {
	return func(ev cloud.RetryEvent) {
		if bar != nil {
			bar.SetRetry(ev.Attempt)
		}
		if msg := ev.Notice(); msg != "" {
			fmt.Fprintf(w, "%s\n", msg)
		}
	}
}

// cancelledTransferError is how an upload or download the user cancelled ends.
// When each of judged, the errors a report decision rests on, is the cancel, it
// says so and counts the files never started, with no advice: the stop was the
// user's. Otherwise something else failed, and err, the run's own error, stays
// whole, only marked as cancelled, so its advice and report decision hold.
func cancelledTransferError(ctx context.Context, what string, notStarted int, err error, judged []error) error {
	if slices.ContainsFunc(judged, func(e error) bool { return !isCancellation(e) }) {
		return fmt.Errorf("%s cancelled after an earlier failure: %w", what, err)
	}
	msg := what + " cancelled"
	if notStarted > 0 {
		msg += fmt.Sprintf(": %d file(s) not started", notStarted)
	}
	return fmt.Errorf("%s: %w", msg, ctx.Err())
}

// uploadFilesWithIDsFn is a test seam, following the pattern of the download
// seams in download_helper.go: the upload path needs an API client and live
// cloud credentials, which a unit test cannot supply. Overriding it lets a test
// assert that a code path performs no upload at all.
var uploadFilesWithIDsFn = UploadFilesWithIDs

// cliUploadItem wraps a file for upload with index info.
// Implements transfer.WorkItem for BatchExecutor.
type cliUploadItem struct {
	idx  int
	path string
	size int64
}

// FileSize implements transfer.WorkItem.
func (u cliUploadItem) FileSize() int64 { return u.size }

// expandGlobPatterns expands glob patterns like *.zip, even when quoted.
// Delegates to the shared glob.ExpandPatterns utility. A pattern it refuses is
// the user's to correct.
func expandGlobPatterns(patterns []string) ([]string, error) {
	files, err := glob.ExpandPatterns(patterns)
	if err != nil {
		return nil, reporting.UsageError(err)
	}
	return files, nil
}

// validateUploadPaths checks that every path exists and is a regular file, so a
// batch fails before any bytes move rather than partway through. onNotFound, when
// supplied, is called with the offending path just before the not-found error is
// returned. A missing path and a directory are the user's to correct.
func validateUploadPaths(filePaths []string, onNotFound func(path string)) error {
	for _, filePath := range filePaths {
		if _, err := os.Stat(filePath); os.IsNotExist(err) {
			if onNotFound != nil {
				onNotFound(filePath)
			}
			return reporting.UsageError(fmt.Errorf("file not found: %s", filePath))
		}
		fileInfo, err := os.Stat(filePath)
		if err != nil {
			return fmt.Errorf("failed to stat %s: %w", filePath, err)
		}
		if fileInfo.IsDir() {
			return reporting.UsageError(fmt.Errorf("'%s' is a directory, not a file. Use 'folders upload-dir' to upload directories", filePath))
		}
	}
	return nil
}

// executeFileUploadWithDuplicateCheck handles file uploads with optional duplicate detection
func executeFileUploadWithDuplicateCheck(
	ctx context.Context,
	filePatterns []string,
	folderID string,
	maxConcurrent int,
	duplicateMode UploadDuplicateMode,
	dryRun bool,
	preEncrypt bool,
	uploadTags []string,
	apiClient *api.Client,
	logger *logging.Logger,
) error {
	// Expand glob patterns first
	filePaths, err := expandGlobPatterns(filePatterns)
	if err != nil {
		return err
	}

	// Validate all files exist before starting upload
	if err := validateUploadPaths(filePaths, nil); err != nil {
		return err
	}

	// If not checking duplicates, use the fast path. --dry-run still has to be
	// answered here, before the upload: skipping the duplicate check is no reason
	// to move bytes the user only asked to preview.
	if duplicateMode == UploadDuplicateModeNoCheck {
		if dryRun {
			printUploadDryRun(filePaths, 0, folderID, duplicateMode)
			return nil
		}
		_, err := uploadFilesWithIDsFn(ctx, filePaths, folderID, maxConcurrent, preEncrypt, uploadTags, apiClient, logger, false)
		return err
	}

	// Get destination folder ID (resolve to My Library if empty)
	destFolderID := folderID
	if destFolderID == "" {
		folders, err := apiClient.GetRootFolders(ctx)
		if err != nil {
			return fmt.Errorf("failed to get root folders: %w", err)
		}
		destFolderID = folders.MyLibrary
	}

	// Get existing files in destination folder
	fmt.Println("📡 Checking for existing files in destination...")
	folderContents, err := apiClient.ListFolderContentsAll(ctx, destFolderID)
	if err != nil {
		return fmt.Errorf("failed to list destination folder: %w", err)
	}

	// Build set of existing file names
	existingFiles := make(map[string]bool)
	for _, file := range folderContents.Files {
		existingFiles[file.Name] = true
	}

	fmt.Printf("✓ Found %d existing file(s) in destination\n\n", len(existingFiles))

	// Filter files based on duplicate mode
	var filesToUpload []string
	var filesSkipped int
	var conflictMode UploadConflictAction

	// Set initial conflict mode based on duplicate mode
	switch duplicateMode {
	case UploadDuplicateModeSkipAll:
		conflictMode = UploadSkipAll
	case UploadDuplicateModeUploadAll:
		conflictMode = UploadOverwriteAll
	default:
		conflictMode = UploadSkipOnce // Will prompt
	}

	for _, filePath := range filePaths {
		fileName := filepath.Base(filePath)

		if !existingFiles[fileName] {
			// No duplicate, upload it
			filesToUpload = append(filesToUpload, filePath)
			continue
		}

		// File exists - handle based on mode
		action := conflictMode
		if action == UploadSkipOnce || action == UploadOverwriteOnce {
			// Need to prompt for this file
			action, err = promptUploadConflict(fileName, "")
			if err != nil {
				return err
			}

			// Update mode if user chose "for all"
			if action == UploadSkipAll || action == UploadOverwriteAll {
				conflictMode = action
			}
		}

		switch action {
		case UploadSkipOnce, UploadSkipAll:
			fmt.Printf("⊘ Skipping duplicate: %s\n", fileName)
			filesSkipped++
		case UploadOverwriteOnce, UploadOverwriteAll:
			fmt.Printf("⊕ Uploading duplicate: %s\n", fileName)
			filesToUpload = append(filesToUpload, filePath)
		case UploadAbort:
			return fmt.Errorf("upload aborted by user")
		}
	}

	if filesSkipped > 0 {
		fmt.Printf("\n📊 Pre-upload summary: %d file(s) to upload, %d skipped as duplicates\n\n", len(filesToUpload), filesSkipped)
	}

	if len(filesToUpload) == 0 {
		if dryRun {
			printUploadDryRun(nil, filesSkipped, folderID, duplicateMode)
			return nil
		}
		fmt.Println("✓ No files to upload (all were duplicates)")
		return nil
	}

	// DRY-RUN MODE: Show what would happen without uploading
	if dryRun {
		printUploadDryRun(filesToUpload, filesSkipped, folderID, duplicateMode)
		return nil
	}

	// Upload the filtered files
	_, err = uploadFilesWithIDsFn(ctx, filesToUpload, folderID, maxConcurrent, preEncrypt, uploadTags, apiClient, logger, false)
	return err
}

// printUploadDryRun prints the --dry-run preview for a file upload: every file
// that would be uploaded with its size, the destination folder, and the summary
// counts. It reads nothing but the local files, so every duplicate mode can
// reach it before any upload starts — the no-check fast path included.
func printUploadDryRun(filesToUpload []string, filesSkipped int, folderID string, duplicateMode UploadDuplicateMode) {
	fmt.Println("🔍 DRY-RUN MODE - Analyzing what would happen...")
	fmt.Println()

	if folderID != "" {
		fmt.Printf("📁 Destination: folder ID %s\n", folderID)
	} else {
		fmt.Println("📁 Destination: root (My Library)")
	}
	fmt.Println()

	// List each file with its size, and total as we go
	var totalBytes int64
	for _, filePath := range filesToUpload {
		var size int64
		if info, err := os.Stat(filePath); err == nil {
			size = info.Size()
		}
		totalBytes += size
		fmt.Printf("✓ Would upload: %s (%.2f MB)\n", filePath, float64(size)/(1024*1024))
	}

	fmt.Println("\n" + strings.Repeat("=", 60))
	fmt.Println("📊 Dry-Run Summary")
	fmt.Println(strings.Repeat("=", 60))

	fmt.Printf("\n📄 Files:\n")
	fmt.Printf("  Would upload:     %d\n", len(filesToUpload))
	if filesSkipped > 0 {
		fmt.Printf("  Would skip:       %d (duplicates)\n", filesSkipped)
	}
	fmt.Printf("\n💾 Total data to upload: %.2f MB\n", float64(totalBytes)/(1024*1024))

	// Duplicate mode reminder
	fmt.Printf("\n🔧 Duplicate mode: ")
	switch duplicateMode {
	case UploadDuplicateModeNoCheck:
		fmt.Println("NO-CHECK (no duplicate checking)")
	case UploadDuplicateModeSkipAll:
		fmt.Println("SKIP-DUPLICATES (skip existing files)")
	case UploadDuplicateModeUploadAll:
		fmt.Println("ALLOW-DUPLICATES (upload even if exists)")
	default:
		fmt.Println("CHECK (prompt for each duplicate)")
	}

	fmt.Println(strings.Repeat("=", 60))
	fmt.Println("\n✅ Dry-run complete. No files were uploaded.")
	fmt.Println("   Remove --dry-run to perform the actual upload.")
}

// interruptedUploadHint returns the line printed after a failed upload that left
// a resume record behind, or "" when there is nothing to resume from.
//
// The record is what the next attempt continues from, so the hint says so: the
// old text promised the opposite ("starts it from the beginning; the partial
// upload state is discarded") and sent users to delete a record that was about
// to save them the transfer. The two conditions named are the ones a user
// controls — both backends drop an unfinished upload after state.MaxResumeAge,
// and a source whose size or modification time has changed no longer matches
// the parts already sent. The rest of what resume checks is internal.
func interruptedUploadHint(localPath string) string {
	if !state.UploadResumeStateExists(localPath) {
		return ""
	}
	return fmt.Sprintf("\n💡 Re-running the same command can resume this upload using its completed parts "+
		"if the file is unchanged, the interrupted upload is less than %d days old, and its saved resume data is still usable.\n\n",
		int(state.MaxResumeAge.Hours()/24))
}

// UploadFilesWithIDs uploads files concurrently and returns their file IDs.
// This is a shared helper for both 'files upload' and 'jobs submit --files'.
// Returns file IDs in the same order as input files.
// If preEncrypt is true, uses legacy pre-encryption mode (creates temp file before upload).
// If preEncrypt is false (default), uses streaming encryption (encrypts on-the-fly, no temp file).
func UploadFilesWithIDs(
	ctx context.Context,
	filePatterns []string,
	folderID string,
	maxConcurrent int,
	preEncrypt bool,
	uploadTags []string,
	apiClient *api.Client,
	logger *logging.Logger,
	silent bool, // If true, skip summary output (for use in job submission)
) ([]string, error) {
	inthttp.WarmupProxyIfNeeded(ctx, apiClient.GetConfig())
	credentials.GetManager(apiClient).WarmAll(ctx)

	// Expand glob patterns
	filePaths, err := expandGlobPatterns(filePatterns)
	if err != nil {
		return nil, err
	}

	if !silent {
		logger.Info().
			Int("count", len(filePaths)).
			Msg("Starting file upload")
	}

	// Validate all files exist before starting upload
	if err := validateUploadPaths(filePaths, func(missing string) {
		logger.Error().Str("file", missing).Msg("File not found")
	}); err != nil {
		return nil, err
	}

	// Show target location
	if !silent {
		if folderID != "" {
			fmt.Printf("Uploading %d file(s) to folder ID: %s\n\n", len(filePaths), folderID)
		} else {
			fmt.Printf("Uploading %d file(s) to root (My Library)\n\n", len(filePaths))
		}
	}

	if err := config.CheckMaxConcurrent(maxConcurrent, "--max-concurrent"); err != nil {
		return nil, err
	}

	// Create UploadUI for professional progress bars
	uploadUI := progress.NewUploadUI(len(filePaths))
	uploadUI.SetFolderPath("", "My Library") // no folder ID: the top of My Library

	// With bars on screen, route this command's logs through them: mpb
	// interleaves each line above the frame, where writing to the terminal
	// directly would tear it. The logger wraps the writer in a ConsoleWriter, so
	// the bars receive plain lines, and WithOutput copies rather than mutating,
	// leaving the shared logger alone for goroutines that already hold it. With
	// no bars (piped output) nothing changes: logs keep going where they went.
	if uploadUI.IsTerminal() {
		logger = logger.WithOutput(uploadUI.Writer())
	}

	defer uploadUI.Wait()

	// Pre-allocate results slice to maintain order
	uploadedFileIDs := make([]string, len(filePaths))

	// Create resource manager from global flags
	resourceMgr := CreateResourceManager()
	transferMgr := transfer.NewManager(resourceMgr)

	items := make([]cliUploadItem, len(filePaths))
	for i, fPath := range filePaths {
		fileInfo, _ := os.Stat(fPath)
		var size int64
		if fileInfo != nil {
			size = fileInfo.Size()
		}
		items[i] = cliUploadItem{idx: i, path: fPath, size: size}
	}

	cfg := transfer.BatchConfig{
		MaxWorkers:  maxConcurrent,
		ResourceMgr: resourceMgr,
		Label:       "FILE-UPLOAD",
	}
	numWorkers := transfer.ComputedWorkers(items, cfg)

	// Upload each file concurrently via BatchExecutor
	batchResult := transfer.RunBatch(ctx, items, cfg, func(ctx context.Context, item cliUploadItem) error {
		fPath := item.path

		// Unnumbered: the progress line numbers each file, in the order transfers start.
		if !silent {
			fmt.Fprintf(uploadUI.Writer(), "Preparing to upload %s...\n", filepath.Base(fPath))
		}

		transferHandle := transferMgr.AllocateTransfer(item.size, numWorkers)
		defer transferHandle.Complete()

		// The progress and retry callbacks run on different transfer goroutines,
		// so the bar is created under a lock rather than with a bare sync.Once.
		var (
			barMu   sync.Mutex
			fileBar *progress.FileBar
		)
		ensureBar := func() *progress.FileBar {
			barMu.Lock()
			defer barMu.Unlock()
			if fileBar == nil {
				fileBar = uploadUI.AddFileBar(fPath, folderID, item.size)
			}
			return fileBar
		}

		cloudFile, err := uploadFileFn(ctx, upload.UploadParams{
			LocalPath: fPath,
			FolderID:  folderID,
			APIClient: apiClient,
			ProgressCallback: func(fraction float64) {
				ensureBar().UpdateProgress(fraction)
			},
			OnRetry: func(ev cloud.RetryEvent) {
				retryReporter(ensureBar(), uploadUI.Writer())(ev)
			},
			TransferHandle: transferHandle,
			OutputWriter:   uploadUI.Writer(),
			PreEncrypt:     preEncrypt,
		})

		if err != nil {
			fileBar = ensureBar()
			fileBar.Complete("", err)

			if hint := interruptedUploadHint(fPath); hint != "" {
				fmt.Fprint(uploadUI.Writer(), hint)
			}

			return fmt.Errorf("failed to upload %s: %w", fPath, err)
		}

		if len(uploadTags) > 0 {
			if err := apiClient.AddFileTags(ctx, cloudFile.ID, uploadTags); err != nil {
				logger.Warn().Err(err).
					Str("file", fPath).
					Str("fileID", cloudFile.ID).
					Msg("Failed to apply tags after upload (non-fatal)")
			}
		}

		ensureBar().Complete(cloudFile.ID, nil)

		uploadedFileIDs[item.idx] = cloudFile.ID
		return nil
	})

	// Return every error, read as the count of all failures and the first. A
	// cancel stops the batch before it starts the files still queued, which
	// leave no error of their own.
	errs := batchResult.Errors
	failed := len(items) - batchResult.Completed
	if failed > len(errs) {
		errs = append(errs, fmt.Errorf("%d file(s) not uploaded: %w", failed-len(errs), ctx.Err()))
	}
	if len(errs) > 0 {
		err := errs[0]
		if len(errs) > 1 {
			err = reporting.BatchError(fmt.Sprintf("upload failed: %d file(s) failed (first error: %v)", failed, errs[0]), errs)
		}
		if ctx.Err() != nil { // every error weighs on whether an upload files a report
			err = cancelledTransferError(ctx, "upload", failed-len(batchResult.Errors), err, errs)
		}
		return nil, err
	}

	// Summary
	if !silent {
		fmt.Printf("\n✓ Successfully uploaded %d file(s)\n", len(uploadedFileIDs))
		if len(uploadedFileIDs) > 0 {
			fmt.Println("\nFile IDs:")
			for i, fileID := range uploadedFileIDs {
				fmt.Printf("  [%d] %s\n", i+1, fileID)
			}
		}
	}

	return uploadedFileIDs, nil
}
