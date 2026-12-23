package folder

import (
	"context"
	"io"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/constants"
	"github.com/rescale/rescale-int/internal/localfs"
	"github.com/rescale/rescale-int/internal/logging"
)

// ProgressSnapshot is a full point-in-time snapshot of discovery counters.
// Both OnFileDiscovered and OnFolderReady carry the full snapshot so the
// frontend can overwrite all counts atomically (it treats each enumeration
// event as authoritative, see handleEnumerationEvent in transferStore.ts).
type ProgressSnapshot struct {
	TotalDirs  int
	TotalFiles int
	TotalBytes int64
}

// OrchestratorCallbacks[T any] — caller-provided hooks.
// T is the backlog item type (services.TransferRequest for GUI,
// cliPipelinedUploadItem for CLI). No WorkItem constraint needed —
// the orchestrator just collects and forwards items.
type OrchestratorCallbacks[T any] struct {
	// OnFileDiscovered: called each time a file is found by the walk.
	// Carries FULL snapshot (dirs, files, bytes) — not just the file count.
	// GUI: UpdateBatchDiscovered + emit enumeration events with all counters.
	// CLI: uploadUI.IncrementTotal().
	OnFileDiscovered func(snap ProgressSnapshot)

	// OnFolderReady: called each time a folder is created/merged.
	// Carries FULL snapshot so GUI can emit events with all counters.
	// GUI: emit enumeration progress every 3 folders.
	// CLI: nil (no-op).
	OnFolderReady func(snap ProgressSnapshot, localPath, remoteID string)

	// BuildItem: constructs a backlog item from a discovered file
	// and its parent folder's remote ID.
	BuildItem func(file localfs.FileEntry, remoteFolderID, rootPath string) T

	// OnUnreadableFolder: called for each folder the walk could not read, with
	// folder.Err saying why. The files in it are missing from the upload, so
	// callers show it as a failure. It is not among the discovered files.
	OnUnreadableFolder func(folder localfs.FileEntry)

	// OnUnmappedFiles: called at shutdown for files whose parent was never created.
	OnUnmappedFiles func(parentDir string, count int)

	// OnSkippedEntry: called for each filesystem entry the walker chose to
	// skip rather than upload — such as a link it does not follow, or a system
	// folder it cannot read — with entry.SkipReason saying why. Callers show
	// it, so users know why a folder upload didn't include certain children.
	OnSkippedEntry func(entry localfs.FileEntry)

	// OnOrchestratorDone: called when Part C (orchestrator) exits,
	// BEFORE Part B (dispatcher) finishes draining.
	// GUI: MarkBatchScanInProgress(false) + emitCompletion.
	// CLI: closes the channel it waits on before it reads the result.
	OnOrchestratorDone func(result *OrchestratorResult)
}

// OrchestratorConfig holds the configuration for RunOrchestrator.
type OrchestratorConfig struct {
	RootPath          string
	RootRemoteID      string
	IncludeHidden     bool
	FolderConcurrency int
	ConflictMode      ConflictAction
	ConflictPrompt    ConflictPrompt // nil = no interactive prompting (GUI path)
	Logger            *logging.Logger
	APIClient         *api.Client
	Cache             *FolderCache // caller creates, orchestrator uses
	ProgressWriter    io.Writer    // nil for GUI, uploadUI.Writer() for CLI
}

// OrchestratorResult holds the final counters from the orchestration pipeline.
// Sole owner: Part C goroutine. Populated after both fileChan and folderReadyChan close.
type OrchestratorResult struct {
	FoldersCreated  int
	DiscoveredFiles int
	DiscoveredBytes int64
	DiscoveredDirs  int
	WalkError       error
	FolderError     error

	// Cancelled is true when the pipeline stopped because its context was
	// cancelled rather than because discovery finished. The counters are then
	// whatever was discovered before the cancel, not a final total — callers
	// must not treat a zero count as "the folder was empty".
	Cancelled bool
}

// RunOrchestrator runs the three-part streaming pipeline for folder uploads.
//
// Channel ownership contract:
//   - Part A: sole owner of folderReadyChan (closes it on exit)
//   - Part B (dispatcher): sole owner of outputCh (closes it on exit)
//   - Part C (orchestrator): sole owner of backlogDone (closes it on exit)
//     and sole owner of OrchestratorResult (no mutex needed)
//
// Returns immediately. All work runs in goroutines.
// dispatchDone closes when dispatcher has sent all items to outputCh
// and closed it. result is populated asynchronously by Part C.
func RunOrchestrator[T any](
	ctx context.Context,
	cfg OrchestratorConfig,
	callbacks OrchestratorCallbacks[T],
	outputCh chan<- T,
) (dispatchDone <-chan struct{}, result *OrchestratorResult) {
	orchResult := &OrchestratorResult{}

	// discoveryCtx stops the walk once nothing is left to consume it, and is
	// derived from ctx so the caller's own cancel still reaches the walker.
	//
	// Part A is the only reader of dirChan. When it stops reading — which it
	// does on the first folder-creation failure — the walker fills its
	// directory buffer and blocks, and a blocked walker never closes fileChan,
	// which Part C waits on. The upload then neither finished nor failed. Part A
	// cancels this on its way out, so the walker unblocks and closes its
	// channels. Cancelling it is not the caller's cancel: ctx is what
	// Cancelled and the error reporting below are judged against.
	discoveryCtx, stopDiscovery := context.WithCancel(ctx)

	// Start streaming walk — directories and files arrive as they're discovered.
	dirChan, fileChan, skippedChan, walkErrChan := localfs.WalkStream(discoveryCtx, cfg.RootPath, localfs.WalkOptions{IncludeHidden: cfg.IncludeHidden})

	// Drain skippedChan to surface entries the walker chose to skip.
	// Always drain (even when no callback is wired) so the walker is not
	// blocked by a full channel. Tracked by skipDrainWG so OnOrchestratorDone
	// can wait for the final skip count before deciding upload outcome.
	var skipDrainWG sync.WaitGroup
	skipDrainWG.Add(1)
	go func() {
		defer skipDrainWG.Done()
		for entry := range skippedChan {
			if cfg.Logger != nil {
				cfg.Logger.Debug().
					Str("path", entry.Path).
					Str("reason", entry.SkipReason).
					Bool("isDir", entry.IsDir).
					Msg("Skipped during folder upload")
			}
			if callbacks.OnSkippedEntry != nil {
				callbacks.OnSkippedEntry(entry)
			}
		}
	}()

	// Create folder ready channel (buffered to prevent blocking)
	folderReadyChan := make(chan FolderReadyEvent, constants.WorkChannelBuffer)

	// Part A's error, communicated to Part C via channel.
	folderErrCh := make(chan error, 1)

	// Part A's count of the folders it created. Part C reads it as it ends, which
	// after a cancel can be while Part A still runs: an open prompt may hold it.
	var foldersCreated int32

	// === Part A: Folder creation goroutine ===
	// Uses CreateFolderStructureStreaming to process directories as they arrive from WalkStream.
	// Sole owner of folderReadyChan (closes it via defer).
	conflictMode := cfg.ConflictMode
	go func() {
		// Last out: the walk has no other consumer of its directories, so it
		// stops when this goroutine does — whether directories ran out or a
		// failure stopped it reading them.
		defer stopDiscovery()
		defer close(folderReadyChan)
		_, err := CreateFolderStructureStreaming(
			ctx, cfg.APIClient, cfg.Cache, cfg.RootPath, dirChan, cfg.RootRemoteID,
			&conflictMode, cfg.FolderConcurrency, cfg.Logger,
			folderReadyChan, cfg.ProgressWriter, cfg.ConflictPrompt, &foldersCreated,
		)
		folderErrCh <- err
		if cfg.Logger != nil {
			cfg.Logger.Info().Int32("folders", atomic.LoadInt32(&foldersCreated)).Msg("Folder creation complete")
		}
	}()

	// === Part B: Unbounded backlog + dispatcher ===
	// Decouples discovery speed from outputCh consumption rate.
	// Sole owner of outputCh (closes it via defer).
	var readyBacklog []T
	var backlogMu sync.Mutex
	backlogReady := make(chan struct{}, 1)
	backlogDone := make(chan struct{}) // closed by Part C

	appendToBacklog := func(item T) {
		backlogMu.Lock()
		readyBacklog = append(readyBacklog, item)
		backlogMu.Unlock()
		select {
		case backlogReady <- struct{}{}:
		default:
		}
	}

	done := make(chan struct{})

	// Dispatcher goroutine: drains backlog into outputCh, then closes outputCh.
	go func() {
		defer close(done)
		defer close(outputCh)
		for {
			backlogMu.Lock()
			if len(readyBacklog) == 0 {
				backlogMu.Unlock()
				select {
				case <-backlogReady:
					continue
				case <-backlogDone:
					// Producer done — drain any remaining items
					backlogMu.Lock()
					remaining := readyBacklog
					readyBacklog = nil
					backlogMu.Unlock()
					for _, item := range remaining {
						select {
						case outputCh <- item:
						case <-ctx.Done():
							return
						}
					}
					return
				case <-ctx.Done():
					return
				}
			}
			item := readyBacklog[0]
			readyBacklog = readyBacklog[1:]
			backlogMu.Unlock()

			select {
			case outputCh <- item:
			case <-ctx.Done():
				return
			}
		}
	}()

	// === Part C: Orchestrator ===
	// Merges fileChan + folderReadyChan, appends to backlog via appendToBacklog.
	// Sole owner of backlogDone (closes it on exit).
	// Sole owner of OrchestratorResult (populated after select loop exits).
	go func() {
		var backlogDoneClosed bool
		defer func() {
			if !backlogDoneClosed {
				close(backlogDone)
			}
		}()

		// Folder mapping: populated by folderReadyChan events
		folderMapping := make(map[string]string) // localDirPath → remoteID
		folderMapping[cfg.RootPath] = cfg.RootRemoteID

		// Pending files: buffered until parent folder is ready
		pendingFiles := make(map[string][]localfs.FileEntry) // parentDir → files

		// Discovery counters (Part C is sole owner — no mutex needed)
		var discoveredFiles int
		var discoveredBytes int64
		var discoveredDirs int

		// A channel that has closed is set to nil, which takes its case out of
		// the select. Left in, it is always ready, and the loop then keeps a CPU
		// core busy until the other channel closes too: after the scan, for as
		// long as the remote folders take to create.
		files, folders := fileChan, (<-chan FolderReadyEvent)(folderReadyChan)

		for files != nil || folders != nil {
			select {
			case file, ok := <-files:
				if !ok {
					files = nil
					continue
				}
				if file.Err != nil {
					if callbacks.OnUnreadableFolder != nil {
						callbacks.OnUnreadableFolder(file)
					}
					continue
				}
				discoveredFiles++
				discoveredBytes += file.Size

				if callbacks.OnFileDiscovered != nil {
					callbacks.OnFileDiscovered(ProgressSnapshot{
						TotalDirs:  discoveredDirs,
						TotalFiles: discoveredFiles,
						TotalBytes: discoveredBytes,
					})
				}

				parentDir := filepath.Dir(file.Path)
				if remoteID, ready := folderMapping[parentDir]; ready {
					// Parent folder ready — build item and append to backlog
					if callbacks.BuildItem != nil {
						item := callbacks.BuildItem(file, remoteID, cfg.RootPath)
						appendToBacklog(item)
					}
				} else {
					// Parent not ready — buffer
					pendingFiles[parentDir] = append(pendingFiles[parentDir], file)
				}

			case event, ok := <-folders:
				if !ok {
					folders = nil
					continue
				}
				discoveredDirs++
				folderMapping[event.LocalPath] = event.RemoteID

				if callbacks.OnFolderReady != nil {
					callbacks.OnFolderReady(ProgressSnapshot{
						TotalDirs:  discoveredDirs,
						TotalFiles: discoveredFiles,
						TotalBytes: discoveredBytes,
					}, event.LocalPath, event.RemoteID)
				}

				// Flush any pending files for this folder
				if pending, has := pendingFiles[event.LocalPath]; has {
					if callbacks.BuildItem != nil {
						for _, file := range pending {
							item := callbacks.BuildItem(file, event.RemoteID, cfg.RootPath)
							appendToBacklog(item)
						}
					}
					delete(pendingFiles, event.LocalPath)
				}

			case <-ctx.Done():
				// Report what discovery actually found before the cancel.
				// Returning zeros here made a cancelled upload indistinguishable
				// from an empty folder, so callers anchored a "no files"
				// placeholder and the batch rendered as a clean completion.
				orchResult.Cancelled = true
				orchResult.FoldersCreated = int(atomic.LoadInt32(&foldersCreated))
				orchResult.DiscoveredFiles = discoveredFiles
				orchResult.DiscoveredBytes = discoveredBytes
				orchResult.DiscoveredDirs = discoveredDirs

				skipDrainWG.Wait()
				close(backlogDone)
				backlogDoneClosed = true
				if callbacks.OnOrchestratorDone != nil {
					callbacks.OnOrchestratorDone(orchResult)
				}
				return
			}
		}

		// A cancel can land here rather than in the ctx.Done() branch above: it
		// closes both channels, and a select takes any case that is ready, so
		// the merge loop may finish by seeing both closed. Either way the
		// counters are partial and callers must not read a low count as "the
		// folder was empty". Asked once: a cancel that lands after this must not
		// drop an error below while the result says there was no cancel.
		orchResult.Cancelled = ctx.Err() != nil

		// Check for walk errors
		select {
		case walkErr := <-walkErrChan:
			if walkErr != nil && !orchResult.Cancelled {
				orchResult.WalkError = walkErr
			}
		default:
		}

		// Part A has already sent its error, because folderReadyChan is closed,
		// which means Part A exited.
		if folderErr := <-folderErrCh; folderErr != nil && !orchResult.Cancelled {
			orchResult.FolderError = folderErr
		}
		orchResult.FoldersCreated = int(atomic.LoadInt32(&foldersCreated))

		// Warn about unmapped pending files
		if callbacks.OnUnmappedFiles != nil {
			for parentDir, pending := range pendingFiles {
				callbacks.OnUnmappedFiles(parentDir, len(pending))
			}
		}

		// Populate final counters
		orchResult.DiscoveredFiles = discoveredFiles
		orchResult.DiscoveredBytes = discoveredBytes
		orchResult.DiscoveredDirs = discoveredDirs

		// Wait for the skip-drain goroutine to fully process skippedChan before
		// signaling completion. Without this, OnOrchestratorDone could fire while
		// the drain goroutine still has buffered entries to process — a skipped-
		// only upload could be misclassified as "empty folder" because the skip
		// counter hasn't been fully incremented yet. WalkStream always closes
		// skippedChan via defer, so this Wait cannot deadlock.
		//
		// Wait BEFORE close(backlogDone) so OnOrchestratorDone still fires while
		// the dispatcher has work left to do — otherwise the dispatcher could
		// race ahead and close dispatchDone before the GUI's
		// MarkBatchScanInProgress(false) callback runs.
		skipDrainWG.Wait()

		// Signal dispatcher to drain remaining items and close outputCh
		close(backlogDone)
		backlogDoneClosed = true

		// Call OnOrchestratorDone AFTER closing backlogDone but BEFORE the
		// dispatcher finishes draining. The GUI's MarkBatchScanInProgress(false)
		// must fire when the discovery count is final — not after all items
		// have been sent through outputCh — otherwise the progress UI shows a
		// stuck "scanning" state until the very last item dispatches.
		if callbacks.OnOrchestratorDone != nil {
			callbacks.OnOrchestratorDone(orchResult)
		}
	}()

	return done, orchResult
}
