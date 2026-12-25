package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cloud/download"
	"github.com/rescale/rescale-int/internal/cloud/state"
	"github.com/rescale/rescale-int/internal/logging"
	"github.com/rescale/rescale-int/internal/progress"
	"github.com/rescale/rescale-int/internal/reporting"
	"github.com/rescale/rescale-int/internal/resources"
	"github.com/rescale/rescale-int/internal/transfer"
	"github.com/rescale/rescale-int/internal/transfer/scan"
	"github.com/rescale/rescale-int/internal/util/paths"
	"github.com/rescale/rescale-int/internal/validation"
)

// DownloadResult tracks what happened during download
type DownloadResult struct {
	FoldersCreated  int
	FilesDownloaded int
	FilesSkipped    int
	FilesFailed     int
	FilesNotStarted int // not downloaded because the download stopped: never started, or cut off by an Abort or a failure
	TotalBytes      int64

	failures []error // why each file failed, in the order they did
}

// Err is the error a download with failed files ends in, nil when none failed.
// It says how many there are and names the first with its reason, for a caller
// that reads nothing else. A report is offered by the rules of the other
// download commands.
func (r *DownloadResult) Err() error {
	if len(r.failures) == 0 {
		return nil
	}
	return reporting.BatchError(fmt.Sprintf("some files failed to download: %d failed, the first: %s",
		len(r.failures), reporting.RedactSecrets(r.failures[0].Error())), r.failures)
}

// A folder download's questions at a terminal and its removal of a local file
// it replaces, as variables so that a test can answer them and make the removal
// fail on any system.
var (
	// askFolderDownloadMode asks at a terminal. Without one, only a download
	// into a folder that holds something needs a mode: a new or empty one has
	// nothing to conflict with.
	askFolderDownloadMode = func(dest string) (FolderDownloadMode, error) {
		switch {
		case IsTerminal():
			return promptFolderDownloadMode()
		case !holdsEntries(dest):
			return FolderDownloadModeMerge, nil
		}
		return FolderDownloadModePrompt, reporting.UsageError(fmt.Errorf(
			"conflict handling mode required in non-interactive mode: %s is not empty; use --skip, --overwrite, or --merge", dest))
	}
	promptFolderDownloadConflictFn = promptFolderDownloadConflict
	promptDownloadConflictFn       = promptDownloadConflict
	removeFile                     = os.Remove
)

// holdsEntries reports whether dir holds anything, or cannot be read as a
// folder (a file there is a conflict too).
func holdsEntries(dir string) bool {
	f, err := os.Open(dir)
	if err != nil {
		return !os.IsNotExist(err)
	}
	defer f.Close()
	names, err := f.Readdirnames(1)
	return len(names) > 0 || err != io.EOF
}

// replaceStep runs when a worker has decided to replace an existing file,
// before it checks that the download is still going. Only a test sets it.
var replaceStep = func(context.Context) {}

// DownloadFolderRecursive recursively downloads a folder and all its contents.
// folderName: optional name for the downloaded folder. If empty, uses folderID.
func DownloadFolderRecursive(
	ctx context.Context,
	folderID string,
	folderName string,
	outputDir string,
	overwriteAll bool,
	skipAll bool,
	mergeAll bool,
	continueOnError bool,
	maxConcurrent int,
	skipChecksum bool,
	dryRun bool,
	apiClient *api.Client,
	logger *logging.Logger,
	resourceMgr *resources.Manager,
) (*DownloadResult, error) {
	result := &DownloadResult{}

	// Use provided folder name, or fall back to folder ID
	rootFolderName := folderName
	if rootFolderName == "" {
		rootFolderName = folderID
	}
	rootOutputDir := filepath.Join(outputDir, rootFolderName)

	logger.Info().
		Str("folder_id", folderID).
		Str("output_dir", rootOutputDir).
		Msg("Starting recursive folder download")

	// A file where a folder has to be is no conflict that a mode settles.
	for _, dir := range []string{outputDir, rootOutputDir} {
		if info, err := os.Stat(dir); err == nil && !info.IsDir() {
			return nil, reporting.UsageError(fmt.Errorf(
				"cannot download into %s: it is a file, not a folder; give another output folder with --outdir", dir))
		}
	}

	// Determine conflict handling mode
	var refusal error // why the download itself would not start, for a dry run to say
	var initialFileMode DownloadConflictAction
	var initialFolderMode FolderDownloadConflictAction

	// Count how many conflict flags are set
	flagsSet := 0
	if overwriteAll {
		flagsSet++
	}
	if skipAll {
		flagsSet++
	}
	if mergeAll {
		flagsSet++
	}

	if flagsSet == 0 {
		// No flags specified - prompt user for mode selection
		mode, err := askFolderDownloadMode(rootOutputDir)
		if err != nil && !dryRun {
			return nil, err
		}
		refusal = err // a dry run reports it instead
		switch mode {
		case FolderDownloadModeSkip:
			skipAll = true
		case FolderDownloadModeOverwrite:
			overwriteAll = true
		case FolderDownloadModeMerge:
			mergeAll = true
		case FolderDownloadModePrompt:
			// Will prompt for each conflict individually
		}
	}

	// Set initial conflict modes based on flags
	if overwriteAll {
		initialFileMode = DownloadOverwriteAll
		initialFolderMode = FolderDownloadMergeAll // Overwrite files but merge into folders
	} else if skipAll {
		initialFileMode = DownloadSkipAll
		initialFolderMode = FolderDownloadSkipAll
	} else if mergeAll {
		initialFileMode = DownloadSkipAll // Merge = use existing folders, keep existing files of the same size
		initialFolderMode = FolderDownloadMergeAll
	} else {
		initialFileMode = DownloadSkipOnce // Will prompt
		initialFolderMode = FolderDownloadSkipOnce
	}

	fileConflictResolver := NewDownloadConflictResolver(initialFileMode)
	folderConflictResolver := NewFolderDownloadConflictResolver(initialFolderMode)

	// Scan the remote folder structure with live progress
	fmt.Println("📡 Scanning remote folder structure...")
	allFolders, allFiles, err := scanRemoteFolder(ctx, apiClient, folderID)
	fmt.Fprintf(os.Stderr, "\r%80s\r", "") // Clear the progress line
	if err != nil {
		return nil, fmt.Errorf("failed to scan remote folder: %w", err)
	}

	fmt.Printf("\n📊 Scan complete:\n")
	fmt.Printf("  Folders: %d\n", len(allFolders))
	fmt.Printf("  Files: %d\n", len(allFiles))
	fmt.Println()

	files := make([]paths.FileForDownload, len(allFiles))
	for i, f := range allFiles {
		files[i] = paths.FileForDownload{FileID: f.FileID, Name: f.Name, LocalPath: filepath.Join(rootOutputDir, f.RelativePath), Size: f.Size, Refused: f.Err}
	}
	if renamed := paths.CLI.Place(files); renamed > 0 {
		fmt.Fprintf(os.Stderr, "⚠️  %s\n", paths.CollisionNotice(renamed))
	}

	// DRY-RUN MODE: Show what would happen without downloading
	if dryRun {
		performDryRunAnalysis(rootOutputDir, allFolders, files, overwriteAll, skipAll, mergeAll, refusal)
		return result, nil
	}

	// Check if root output directory already exists
	if info, err := os.Stat(rootOutputDir); err == nil && info.IsDir() {
		action, err := folderConflictResolver.Resolve(func() (FolderDownloadConflictAction, error) {
			return promptFolderDownloadConflictFn(rootFolderName, rootOutputDir)
		})
		if err != nil {
			return nil, err
		}
		// Cascade folder "All" decision to file conflict mode; --overwrite still
		// replaces the files of a folder it merges into.
		if !overwriteAll && (action == FolderDownloadSkipAll || action == FolderDownloadMergeAll) {
			fileConflictResolver.SetMode(DownloadSkipAll)
		}

		switch action {
		case FolderDownloadSkipOnce, FolderDownloadSkipAll:
			fmt.Println("⊘ Skipping download - folder already exists")
			return result, nil
		case FolderDownloadAbort:
			return nil, fmt.Errorf("download aborted by user")
		case FolderDownloadMergeOnce, FolderDownloadMergeAll:
			fmt.Printf("⊕ Merging into existing folder: %s\n", rootOutputDir)
			// Continue with download, existing folder will be used
		}
	} else {
		// Root folder doesn't exist - create it
		if err := os.MkdirAll(rootOutputDir, 0755); err != nil {
			return nil, fmt.Errorf("failed to create root directory %s: %w", rootOutputDir, err)
		}
		fmt.Printf("✓ Created root folder: %s\n", rootOutputDir)
		result.FoldersCreated++
	}

	// Create local directory structure
	fmt.Println("📂 Creating local directory structure...")
	foldersCreated, foldersMerged, foldersSkipped := 0, 0, 0
	isDir := func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && info.IsDir()
	}
	// Looked up before any folder is made. A second remote folder of one name,
	// or on some systems of one but for case, finds the first one's, which is
	// no conflict to ask about or to skip.
	existed := make([]bool, len(allFolders))
	for i, folder := range allFolders {
		existed[i] = isDir(filepath.Join(rootOutputDir, folder.RelativePath))
	}
	skipped := map[string]bool{} // folders left as they are, with all that is in them
	inSkipped := func(relativePath string) bool {
		for i := range len(relativePath) {
			if os.IsPathSeparator(relativePath[i]) && skipped[relativePath[:i]] {
				return true
			}
		}
		return false
	}
	for i, folder := range allFolders {
		// Validate folder path to prevent escaping output directory
		if err := validation.ValidatePathInDirectory(folder.RelativePath, rootOutputDir); err != nil {
			return nil, fmt.Errorf("invalid folder path from API: %w", err)
		}
		localPath := filepath.Join(rootOutputDir, folder.RelativePath)
		// One answer goes for all remote folders of one path, which are next to
		// each other here: they share the local one, and a question names no more.
		if skipped[folder.RelativePath] || inSkipped(folder.RelativePath) {
			foldersSkipped++
			continue
		}

		if existed[i] && (i == 0 || folder.RelativePath != allFolders[i-1].RelativePath) {
			action, err := folderConflictResolver.Resolve(func() (FolderDownloadConflictAction, error) {
				return promptFolderDownloadConflictFn(folder.Name, localPath)
			})
			if err != nil {
				return nil, err
			}

			switch action {
			case FolderDownloadSkipOnce, FolderDownloadSkipAll:
				foldersSkipped++
				skipped[folder.RelativePath] = true
				continue
			case FolderDownloadAbort:
				return nil, fmt.Errorf("download aborted by user")
			case FolderDownloadMergeOnce, FolderDownloadMergeAll:
				foldersMerged++
				continue
			}
		}
		if isDir(localPath) {
			foldersMerged++ // into the one made above
			continue
		}

		// Create new folder
		if err := os.MkdirAll(localPath, 0755); err != nil {
			return nil, fmt.Errorf("failed to create directory %s: %w", localPath, err)
		}
		foldersCreated++
	}
	result.FoldersCreated += foldersCreated
	if foldersMerged+foldersSkipped > 0 {
		fmt.Printf("✓ Handled %d directories (%d created, %d merged, %d skipped)\n",
			foldersCreated+foldersMerged+foldersSkipped, foldersCreated, foldersMerged, foldersSkipped)
	} else {
		fmt.Printf("✓ Created %d local directories\n", foldersCreated)
	}

	// Download all files
	fmt.Println("\n📥 Downloading files...")
	downloadUI := progress.NewDownloadUI(len(allFiles))

	// Route this command's logs through the bars — see UploadFilesWithIDs for why.
	if downloadUI.IsTerminal() {
		logger = logger.WithOutput(downloadUI.Writer())
	}

	defer downloadUI.Wait()

	var downloadMutex sync.Mutex

	// Create cancelable context for stopping on error when !continueOnError.
	// It is cancelled under downloadMutex, which replace holds.
	downloadCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cancelDownload := func() {
		downloadMutex.Lock()
		cancel()
		downloadMutex.Unlock()
	}

	if resourceMgr == nil {
		panic("DownloadFolderRecursive: resourceMgr is required (use CreateResourceManager())")
	}
	cliTransferMgr := transfer.NewManager(resourceMgr)

	// Build work items for transfer.RunBatch. A refused entry fails here: it is
	// known before any transfer starts, so it stops nothing else, with or
	// without --continue-on-error.
	items := make([]folderDownloadWorkItem, 0, len(allFiles))
	for i, file := range files {
		if inSkipped(allFiles[i].RelativePath) {
			result.FilesSkipped++
			continue
		}
		if file.Refused != nil {
			fmt.Fprintf(downloadUI.Writer(), "✗ %v\n", file.Refused)
			result.FilesFailed++
			result.failures = append(result.failures, reporting.UsageError(file.Refused))
			continue
		}
		items = append(items, folderDownloadWorkItem{idx: i, file: file, task: allFiles[i]})
	}

	cfg := transfer.BatchConfig{
		MaxWorkers:  maxConcurrent,
		ResourceMgr: resourceMgr,
		Label:       "FOLDER-DOWNLOAD",
	}
	numWorkers := transfer.ComputedWorkers(items, cfg)
	fmt.Printf("  Workers: %d (adaptive, based on file sizes)\n", numWorkers)

	// fail counts a file that was not downloaded, a conflict it could not settle
	// included, and keeps why for Err; the caller prints it. Without
	// --continue-on-error the first one stops the rest of the download, and an
	// Abort always does.
	fail := func(err error, abort bool) error {
		downloadMutex.Lock()
		result.FilesFailed++
		result.failures = append(result.failures, err)
		downloadMutex.Unlock()
		if abort || !continueOnError {
			cancelDownload()
		}
		return nil
	}
	// replace removes an existing file to download it again, unless the
	// download has stopped: it checks and removes under the lock the download
	// is cancelled under, so once one worker stops it no other replaces a file.
	replace := func(ctx context.Context, localPath string) (stopped bool, err error) {
		replaceStep(ctx)
		downloadMutex.Lock()
		defer downloadMutex.Unlock()
		if ctx.Err() != nil {
			return true, nil
		}
		return false, removeFile(localPath)
	}
	// cutOff reports a file the download's own stop (a failure or an Abort, not
	// the user's cancel) cut off: it did not fail, it was not downloaded.
	cutOff := func(err error) bool { return isCancellation(err) && downloadCtx.Err() != nil && ctx.Err() == nil }

	transfer.RunBatch(downloadCtx, items, cfg, func(ctx context.Context, item folderDownloadWorkItem) error {
		task := item.task

		if ctx.Err() != nil {
			return nil // not started
		}

		place, err := paths.CLI.Decide(item.file)
		localPath := place.Path
		if localPath != item.file.LocalPath {
			logger.Warn().
				Str("original_path", item.file.LocalPath).
				Str("renamed_to", localPath).
				Msg("File name conflicts with existing directory, renaming file")
		}
		if err != nil {
			fmt.Fprintf(downloadUI.Writer(), "✗ %v\n", err)
			return fail(err, false)
		}

		if place.There != nil {
			// A conflict it cannot settle has no bar to say why it failed.
			conflictFailed := func(err error, abort bool) error {
				err = fmt.Errorf("%s: %w", task.Name, err)
				fail(err, abort) // stop before a write that can block
				fmt.Fprintf(downloadUI.Writer(), "✗ %v\n", err)
				return nil
			}
			// Asked under the resolver's lock, where other workers wait to ask:
			// an answer that stops the download cancels it before they can, and
			// a worker that finds it stopped asks nothing.
			action, err := fileConflictResolver.Resolve(func() (DownloadConflictAction, error) {
				if ctx.Err() != nil {
					return DownloadSkipOnce, nil
				}
				action, err := promptDownloadConflictFn(task.Name, localPath)
				if err == nil && action == DownloadAbort || err != nil && !continueOnError {
					cancelDownload()
				}
				return action, err
			})
			if errors.Is(err, io.EOF) {
				err = errors.New("no answer (end of input)")
			}
			if err != nil {
				return conflictFailed(reporting.UsageError(err), false)
			}
			if action == DownloadAbort {
				return conflictFailed(reporting.UsageError(errors.New("download aborted by user")), true)
			}
			if ctx.Err() != nil {
				return nil // stopped while it waited: not started, and nothing removed
			}

			switch action {
			case DownloadSkipOnce, DownloadSkipAll:
				// Reached via --merge, the folder-level skip cascade, or an
				// interactive Skip answer (bare --skip returns at the root-folder
				// check before any file is examined). Existence alone is not
				// proof the file is already in hand: an interrupted earlier run
				// leaves a short file at the same path, and counting it as
				// skipped hands the user a truncated result while reporting
				// success. Same size gate as resolveDownloadConflict and the
				// auto-download daemon.
				if !paths.SameSize(place.There, task.Size) {
					if stopped, rmErr := replace(ctx, localPath); stopped {
						return nil
					} else if rmErr != nil {
						return conflictFailed(fmt.Errorf("failed to remove incomplete existing file: %w", rmErr), false)
					}
					fmt.Fprintf(downloadUI.Writer(), "⚠️  Existing file %s is %d bytes, expected %d — re-downloading\n",
						task.Name, place.There.Size(), task.Size)
					break // leave the switch and download the file
				}
				downloadMutex.Lock()
				result.FilesSkipped++
				downloadMutex.Unlock()
				return nil
			case DownloadOverwriteOnce, DownloadOverwriteAll:
				if stopped, err := replace(ctx, localPath); stopped {
					return nil
				} else if err != nil {
					return conflictFailed(fmt.Errorf("failed to remove existing file: %w", err), false)
				}
			}
		}

		fileBar := downloadUI.AddFileBar(item.idx+1, task.FileID, task.Name, localPath, task.Size)

		transferHandle := cliTransferMgr.AllocateTransfer(task.Size, numWorkers)

		err = downloadFileFn(ctx, download.DownloadParams{
			FileID:         task.FileID,
			FileInfo:       task.CloudFile,
			LocalPath:      localPath,
			APIClient:      apiClient,
			TransferHandle: transferHandle,
			ProgressCallback: func(fraction float64) {
				fileBar.UpdateProgress(fraction)
			},
			OnRetry:      retryReporter(fileBar, downloadUI.Writer()),
			OutputWriter: timingWriter(downloadUI),
			SkipChecksum: skipChecksum,
		})
		transferHandle.Complete()

		if err != nil {
			stopped := cutOff(err)
			if stopped {
				err = errors.New("not downloaded: the download stopped")
			}
			fileBar.Complete(err)

			if state.DownloadResumeStateExists(localPath + ".encrypted") {
				fmt.Fprintf(downloadUI.Writer(), "\n💡 Resume state saved for %s. To resume, run the download again with --merge.\n", filepath.Base(localPath))
			}
			if stopped {
				return nil // counted with the files the stop left not downloaded
			}
			storage := cliDownloadItem{cloudFile: task.CloudFile}.storageType()
			return fail(formatDownloadError(task.Name, task.FileID, "", storage, err), false)
		}

		logger.Info().
			Str("file_id", task.FileID).
			Str("path", localPath).
			Msg("File downloaded successfully")

		fileBar.Complete(nil)

		downloadMutex.Lock()
		result.FilesDownloaded++
		result.TotalBytes += task.Size
		downloadMutex.Unlock()
		return nil
	})

	// RunBatch starts no file once the download is cancelled.
	result.FilesNotStarted = len(allFiles) - result.FilesDownloaded - result.FilesSkipped - result.FilesFailed

	return result, nil
}

// scanRemoteFolder lists the whole tree under folderID, with a running count
// on stderr, and returns it in path order, entries at one path in the API's
// order. The first listing that fails cancels the others: the download does
// not start without all of it.
func scanRemoteFolder(ctx context.Context, apiClient *api.Client, folderID string) ([]scan.RemoteFolderInfo, []scan.RemoteFileTask, error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	events, errs := scan.ScanRemoteFolderStreaming(ctx, apiClient, folderID, func(p scan.ScanProgress) {
		fmt.Fprintf(os.Stderr, "\r  Scanning: %d folders, %d files (%.1f MB)...",
			p.FoldersFound, p.FilesFound, float64(p.BytesFound)/(1024*1024))
	})
	var folders []scan.RemoteFolderInfo
	var files []scan.RemoteFileTask
	for events != nil {
		select {
		case err, ok := <-errs:
			if !ok {
				errs = nil // closed: the scan has ended, and what is left of events is buffered
				continue
			}
			stop()
			for range events { // let it end before the caller clears its progress line
			}
			return nil, nil, err
		case event, ok := <-events:
			switch {
			case !ok:
				events = nil
			case event.Folder != nil:
				folders = append(folders, *event.Folder)
			case event.File != nil:
				files = append(files, *event.File)
			}
		}
	}
	if errs != nil { // closed before events, so a failure not yet read waits in it
		if err := <-errs; err != nil {
			return nil, nil, err
		}
	}
	slices.SortStableFunc(folders, func(a, b scan.RemoteFolderInfo) int { return strings.Compare(a.RelativePath, b.RelativePath) })
	slices.SortStableFunc(files, func(a, b scan.RemoteFileTask) int { return strings.Compare(a.RelativePath, b.RelativePath) })
	return folders, files, ctx.Err()
}

// folderDownloadWorkItem wraps scan.RemoteFileTask with its index and where it
// goes for transfer.RunBatch. Implements transfer.WorkItem.
type folderDownloadWorkItem struct {
	idx  int
	file paths.FileForDownload
	task scan.RemoteFileTask
}

// FileSize implements transfer.WorkItem.
func (f folderDownloadWorkItem) FileSize() int64 { return f.task.Size }

// performDryRunAnalysis analyzes what would happen during download without actually downloading
func performDryRunAnalysis(
	rootOutputDir string,
	allFolders []scan.RemoteFolderInfo,
	files []paths.FileForDownload,
	overwriteAll bool,
	skipAll bool,
	mergeAll bool,
	refusal error,
) {
	fmt.Println("🔍 DRY-RUN MODE - Analyzing what would happen...")
	fmt.Println()

	// Track statistics
	var foldersToCreate, foldersExisting int
	var filesToDownload, filesSkipped, filesToOverwrite, filesFailing int
	var totalBytes int64

	// Check root folder
	if info, err := os.Stat(rootOutputDir); err == nil && info.IsDir() {
		foldersExisting++
		if skipAll {
			fmt.Printf("⊘ Would SKIP root folder (exists): %s\n", rootOutputDir)
			fmt.Println("\n" + strings.Repeat("=", 60))
			fmt.Println("📊 Dry-Run Summary (NOTHING WOULD BE DOWNLOADED)")
			fmt.Println(strings.Repeat("=", 60))
			fmt.Println("  Root folder would be skipped - entire download cancelled")
			fmt.Println(strings.Repeat("=", 60))
			return
		} else if mergeAll {
			fmt.Printf("⊕ Would MERGE into root folder: %s\n", rootOutputDir)
		} else if overwriteAll {
			fmt.Printf("⊕ Would MERGE into root folder: %s (overwrite files)\n", rootOutputDir)
		}
	} else {
		foldersToCreate++
		fmt.Printf("✓ Would CREATE root folder: %s\n", rootOutputDir)
	}

	// Check folders
	for _, folder := range allFolders {
		localPath := filepath.Join(rootOutputDir, folder.RelativePath)
		if info, err := os.Stat(localPath); err == nil && info.IsDir() {
			foldersExisting++
		} else {
			foldersToCreate++
		}
	}

	// Check files
	for _, file := range files {
		// As the download decides: a link is refused, and --skip and --merge
		// too replace a local file of another size.
		place, err := paths.CLI.Decide(file)
		if err != nil {
			fmt.Printf("✗ Would fail: %v\n", err)
			filesFailing++
			continue
		}
		if place.There != nil {
			switch {
			case overwriteAll, (skipAll || mergeAll) && !paths.SameSize(place.There, file.Size):
				filesToOverwrite++
			case skipAll || mergeAll:
				filesSkipped++
				continue
			default:
				continue // for the user to say
			}
		}
		filesToDownload++
		totalBytes += file.Size
	}

	// Print summary
	fmt.Println()
	fmt.Println(strings.Repeat("=", 60))
	fmt.Println("📊 Dry-Run Summary")
	fmt.Println(strings.Repeat("=", 60))

	// Folders
	fmt.Printf("\n📁 Folders:\n")
	fmt.Printf("  Would create:     %d\n", foldersToCreate)
	if foldersExisting > 0 {
		if skipAll {
			fmt.Printf("  Would skip:       %d (already exist)\n", foldersExisting)
		} else {
			fmt.Printf("  Would merge into: %d (already exist)\n", foldersExisting)
		}
	}

	// Files
	fmt.Printf("\n📄 Files:\n")
	fmt.Printf("  Would download:   %d\n", filesToDownload)
	if filesSkipped > 0 {
		fmt.Printf("  Would skip:       %d (already exist)\n", filesSkipped)
	}
	if filesToOverwrite > 0 {
		why := "already exist"
		if !overwriteAll {
			why += " with another size"
		}
		fmt.Printf("  Would overwrite:  %d (%s)\n", filesToOverwrite, why)
	}
	if filesFailing > 0 {
		fmt.Printf("  Would fail:       %d (the download would exit 1; a dry run exits 0)\n", filesFailing)
	}

	// Size
	if totalBytes > 0 {
		fmt.Printf("\n💾 Total data to download: %.2f MB\n", float64(totalBytes)/(1024*1024))
	}

	// Conflict mode reminder
	fmt.Printf("\n🔧 Conflict mode: ")
	if skipAll {
		fmt.Println("SKIP (skip the download if its folder already exists)")
	} else if mergeAll {
		fmt.Println("MERGE (merge folders, replace only files whose size differs)")
	} else if overwriteAll {
		fmt.Println("OVERWRITE (merge folders, overwrite existing files)")
	} else if refusal != nil {
		fmt.Printf("NONE (the download would refuse: %v)\n", refusal)
	} else {
		fmt.Println("PROMPT (would ask for each conflict)")
	}

	fmt.Println(strings.Repeat("=", 60))
	fmt.Println("\n✅ Dry-run complete. No files were downloaded.")
	fmt.Println("   Remove --dry-run to perform the actual download.")
}
