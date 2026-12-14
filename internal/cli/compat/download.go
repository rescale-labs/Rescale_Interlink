package compat

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cloud/credentials"
	"github.com/rescale/rescale-int/internal/cloud/download"
	"github.com/rescale/rescale-int/internal/constants"
	inthttp "github.com/rescale/rescale-int/internal/http"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/progress"
	"github.com/rescale/rescale-int/internal/resources"
	"github.com/rescale/rescale-int/internal/transfer"
	"github.com/rescale/rescale-int/internal/validation"
)

// compatDownloadItem implements transfer.WorkItem for compat download.
type compatDownloadItem struct {
	idx       int
	fileID    string
	name      string
	size      int64
	localPath string
	pathErr   error // why the server's path gives no local path
}

func (d compatDownloadItem) FileSize() int64 { return d.size }

func newDownloadFileCmd() *cobra.Command {
	var jobID string
	var fileID string
	var fileName string
	var outputPath string
	var extendedOutput bool
	var runID string

	cmd := &cobra.Command{
		Use:   "download-file",
		Short: "Download job output files",
		RunE: func(cmd *cobra.Command, args []string) error {
			if jobID == "" && fileID == "" {
				return fmt.Errorf("one of -j (--job-id) or --file-id is required")
			}
			if jobID != "" && fileID != "" {
				return fmt.Errorf("-j (--job-id) and --file-id are mutually exclusive")
			}

			cc := GetCompatContext(cmd)
			client, err := cc.GetAPIClient(cmd.Context())
			if err != nil {
				return err
			}

			if extendedOutput {
				if jobID != "" {
					return fmt.Errorf("download-file -e -j is not supported (broken in rescale-cli due to Java NPE)")
				}
				return compatDownloadExtended(cmd.Context(), fileID, client)
			}

			if fileID != "" {
				return compatDownloadByFileID(cmd.Context(), fileID, outputPath, client, cc)
			}

			// Run-id download: list files from specific run, resolve via GetFileInfo, batch download
			if runID != "" {
				return compatDownloadByRunFiles(cmd.Context(), jobID, runID,
					compatDownloadOpts{FileName: fileName, OutputDir: outputPath}, client, cc)
			}

			if fileName == "" {
				// Rescale-cli prints this as SLF4J INFO (not error) and exits 0.
				if !cc.Quiet {
					fmt.Fprintf(os.Stdout, "%s - Please provide a file name to download\n", FormatSLF4JTimestamp(time.Now()))
				}
				return nil
			}
			return compatDownloadByJobID(cmd.Context(), jobID, compatDownloadOpts{FileName: fileName, OutputDir: outputPath}, client, cc)
		},
	}

	cmd.Flags().StringVarP(&jobID, "job-id", "j", "", "Job ID")
	// --file-id has no single-char shorthand; -fid is normalized to --file-id by NormalizeCompatArgs
	cmd.Flags().StringVar(&fileID, "file-id", "", "File ID to download")
	cmd.Flags().StringVarP(&fileName, "file-name", "f", "", "Filter by filename (exact match)")
	cmd.Flags().StringVarP(&outputPath, "output", "o", "", "Output path or directory")

	cmd.Flags().BoolVarP(&extendedOutput, "extended-output", "e", false, "Extended JSON output")
	cmd.Flags().StringVarP(&runID, "run-id", "r", "", "Run ID")

	return cmd
}

// compatDownloadExtended handles download-file -e -fid: metadata query, no download.
// Uses typed GetFileInfo + toCompatFileEntry to produce exactly the 9-field set
// matching rescale-cli's output (not raw API passthrough which has 17+ fields).
func compatDownloadExtended(ctx context.Context, fileID string, apiClient *api.Client) error {
	startTime := time.Now()

	fileInfo, err := apiClient.GetFileInfo(ctx, fileID)
	if err != nil {
		endTime := time.Now()
		writeTransferEnvelope(os.Stdout, false, startTime, endTime, []compatFileEntry{})
		return fmt.Errorf("failed to get file info: %w", err)
	}

	endTime := time.Now()
	entry := toCompatFileEntry(fileInfo)
	return writeTransferEnvelope(os.Stdout, true, startTime, endTime, []compatFileEntry{entry})
}

// compatDownloadByFileID downloads a single file by its file ID.
func compatDownloadByFileID(ctx context.Context, fileID, outputPath string, apiClient *api.Client, cc *CompatContext) error {
	inthttp.WarmupProxyIfNeeded(ctx, apiClient.GetConfig())
	credentials.GetManager(apiClient).WarmAll(ctx)

	fileInfo, err := apiClient.GetFileInfo(ctx, fileID)
	if err != nil {
		return fmt.Errorf("failed to get file info: %w", err)
	}

	// The server's name is part of the local path unless -o names a file.
	if info, err := os.Stat(outputPath); outputPath == "" || (err == nil && info.IsDir()) || outputPath[len(outputPath)-1] == filepath.Separator {
		if err := validation.ValidateFilename(fileInfo.Name); err != nil {
			return fmt.Errorf("invalid filename from API for file %s: %w", fileID, err)
		}
		outputPath = filepath.Join(outputPath, fileInfo.Name)
	}

	if err := os.MkdirAll(filepath.Dir(outputPath), 0755); err != nil {
		return fmt.Errorf("failed to create output directory: %w", err)
	}

	name := validation.QuoteUnsafe(fileInfo.Name) // shown, not used, when -o names a file
	cc.Printf("Downloading %s (%.2f MB)\n", name, float64(fileInfo.DecryptedSize)/(1024*1024))

	resourceMgr := resources.NewManager(resources.Config{AutoScale: true})
	transferMgr := transfer.NewManager(resourceMgr)
	transferHandle := transferMgr.AllocateTransfer(fileInfo.DecryptedSize, 1)
	defer transferHandle.Complete()

	var downloadUI *progress.DownloadUI
	if !cc.Quiet {
		downloadUI = progress.NewDownloadUI(1)
		defer downloadUI.Wait()
	}

	var fileBar *progress.DownloadFileBar
	var barOnce sync.Once

	var progressCB func(float64)
	if downloadUI != nil {
		progressCB = func(fraction float64) {
			barOnce.Do(func() {
				fileBar = downloadUI.AddFileBar(1, fileID, name, outputPath, fileInfo.DecryptedSize)
			})
			if fileBar != nil {
				fileBar.UpdateProgress(fraction)
			}
		}
	}

	err = download.DownloadFile(ctx, download.DownloadParams{
		FileID:           fileID,
		LocalPath:        outputPath,
		APIClient:        apiClient,
		ProgressCallback: progressCB,
		TransferHandle:   transferHandle,
	})

	if downloadUI != nil {
		if fileBar == nil {
			fileBar = downloadUI.AddFileBar(1, fileID, name, outputPath, fileInfo.DecryptedSize)
		}
		if err != nil {
			fileBar.Complete(err)
		} else {
			fileBar.Complete(nil)
		}
	}

	if err != nil {
		return fmt.Errorf("failed to download file: %w", err)
	}

	cc.Printf("Downloaded: %s\n", outputPath)
	return nil
}

// compatDownloadOpts configures file filtering for job downloads.
type compatDownloadOpts struct {
	FileName     string // exact match (for download-file -f)
	OutputDir    string
	FileMatchers []string // glob include patterns (for sync -f)
	ExcludeTerm  string   // exclude pattern (for sync --exclude)
	SearchTerm   string   // search substring (for sync -s)
}

// compatDownloadByJobID downloads output files for a job, optionally filtered by filename or glob patterns.
func compatDownloadByJobID(ctx context.Context, jobID string, opts compatDownloadOpts, apiClient *api.Client, cc *CompatContext) error {
	// sync names each job's output folder "rescale_job_<id>".
	if err := validation.ValidateID(jobID); err != nil {
		return fmt.Errorf("invalid job ID: %w", err)
	}
	inthttp.WarmupProxyIfNeeded(ctx, apiClient.GetConfig())
	credentials.GetManager(apiClient).WarmAll(ctx)

	cc.Printf("Fetching output files for job %s...\n", jobID)

	allFiles, err := apiClient.ListJobFiles(ctx, jobID)
	if err != nil {
		return fmt.Errorf("failed to list job files: %w", err)
	}

	if len(allFiles) == 0 {
		cc.Printf("No output files found for job %s\n", jobID)
		return nil
	}

	// Filter by exact filename or glob patterns
	files := allFiles
	if opts.FileName != "" {
		var matched []models.JobFile
		for _, f := range allFiles {
			if f.Name == opts.FileName {
				matched = append(matched, f)
			}
		}
		files = matched
		if len(files) == 0 {
			return fmt.Errorf("no files matching '%s' found in job %s", opts.FileName, jobID)
		}
	} else if len(opts.FileMatchers) > 0 || opts.ExcludeTerm != "" || opts.SearchTerm != "" {
		var filtered []models.JobFile
		for _, f := range allFiles {
			if matchesE2EFilters(f.Name, opts.FileMatchers, opts.ExcludeTerm, opts.SearchTerm) {
				filtered = append(filtered, f)
			}
		}
		files = filtered
	}

	outputDir := opts.OutputDir
	if outputDir == "" {
		outputDir = "."
	}
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return fmt.Errorf("failed to create output directory: %w", err)
	}

	cc.Printf("Downloading %d file(s) from job %s\n", len(files), jobID)

	items := make([]compatDownloadItem, len(files))
	for i, f := range files {
		localPath, pathErr := validation.DownloadPath(outputDir, f.Name, f.RelativePath)
		items[i] = compatDownloadItem{
			idx:       i,
			fileID:    f.ID,
			name:      f.Name,
			size:      f.DecryptedSize,
			localPath: localPath,
			pathErr:   pathErr,
		}
	}

	// Use job file metadata directly to avoid per-file GetFileInfo calls
	return runCompatDownloadBatch(ctx, items, "COMPAT-DOWNLOAD", func(idx int) *models.CloudFile {
		return files[idx].ToCloudFile()
	}, apiClient, cc)
}

// compatDownloadByRunFiles downloads files from a specific job run.
// Lists files via GetRunFiles, resolves each via GetFileInfo for full download metadata,
// then uses the same batch download pattern as compatDownloadByJobID.
func compatDownloadByRunFiles(ctx context.Context, jobID, runID string, opts compatDownloadOpts, apiClient *api.Client, cc *CompatContext) error {
	inthttp.WarmupProxyIfNeeded(ctx, apiClient.GetConfig())
	credentials.GetManager(apiClient).WarmAll(ctx)

	runFiles, err := apiClient.GetRunFiles(ctx, jobID, runID)
	if err != nil {
		return fmt.Errorf("failed to list run files: %w", err)
	}

	if len(runFiles) == 0 {
		cc.Printf("No files found for job %s run %s\n", jobID, runID)
		return nil
	}

	// Filter by filename if specified
	if opts.FileName != "" {
		var matched []models.RunFile
		for _, f := range runFiles {
			if f.Name == opts.FileName {
				matched = append(matched, f)
			}
		}
		if len(matched) == 0 {
			return fmt.Errorf("no files matching '%s' found in job %s run %s", opts.FileName, jobID, runID)
		}
		runFiles = matched
	}

	outputDir := opts.OutputDir
	if outputDir == "" {
		outputDir = "."
	}
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return fmt.Errorf("failed to create output directory: %w", err)
	}

	cc.Printf("Downloading %d file(s) from job %s run %s\n", len(runFiles), jobID, runID)

	// Resolve each RunFile via GetFileInfo to get full download metadata
	type resolvedFile struct {
		cloudFile *models.CloudFile
		runFile   models.RunFile
	}
	var resolved []resolvedFile
	for _, rf := range runFiles {
		fileInfo, err := apiClient.GetFileInfo(ctx, rf.ID)
		if err != nil {
			return fmt.Errorf("failed to get file info for %s: %w", rf.Name, err)
		}
		resolved = append(resolved, resolvedFile{cloudFile: fileInfo, runFile: rf})
	}

	items := make([]compatDownloadItem, len(resolved))
	for i, r := range resolved {
		localPath, pathErr := validation.DownloadPath(outputDir, r.runFile.Name, r.runFile.RelativePath)
		items[i] = compatDownloadItem{
			idx:       i,
			fileID:    r.runFile.ID,
			name:      r.runFile.Name,
			size:      r.cloudFile.DecryptedSize,
			localPath: localPath,
			pathErr:   pathErr,
		}
	}

	return runCompatDownloadBatch(ctx, items, "COMPAT-RUN-DOWNLOAD", func(idx int) *models.CloudFile {
		return resolved[idx].cloudFile
	}, apiClient, cc)
}

// existingFileIsComplete reports whether a file already on disk can stand in for
// the download. Existence alone is not proof: an interrupted or checksum-failed
// earlier attempt leaves a file at the same path, and skipping it would report
// success over bad data. Size is the same evidence the native CLI's
// existingFileIsComplete and the auto-download daemon use — kept here as a
// deliberate copy: by layering policy this package takes no dependency on
// internal/cli (no import cycle forces it). The two bodies are intentionally
// character-identical. When
// the expected size is unknown (metadata omitted it) existence is all there is
// to go on.
func existingFileIsComplete(info os.FileInfo, expectedSize int64) bool {
	if expectedSize <= 0 {
		return true
	}
	return info.Size() == expectedSize
}

// runCompatDownloadBatch downloads items concurrently and prints the compat
// CLI's summary lines. cloudFileFor supplies the download metadata for an
// item's index, which the two callers obtain differently.
//
// A complete file already on disk is skipped rather than overwritten: that is
// the compat CLI's documented default and scripts depend on it. A file of the
// wrong size is not that file, so it is replaced instead of skipped.
func runCompatDownloadBatch(ctx context.Context, items []compatDownloadItem, label string, cloudFileFor func(idx int) *models.CloudFile, apiClient *api.Client, cc *CompatContext) error {
	resourceMgr := resources.NewManager(resources.Config{AutoScale: true})
	transferMgr := transfer.NewManager(resourceMgr)

	cfg := transfer.BatchConfig{
		MaxWorkers:  constants.DefaultMaxConcurrent,
		ResourceMgr: resourceMgr,
		Label:       label,
	}
	numWorkers := transfer.ComputedWorkers(items, cfg)

	var downloadUI *progress.DownloadUI
	if !cc.Quiet {
		downloadUI = progress.NewDownloadUI(len(items))
		defer downloadUI.Wait()
	}

	batchResult := transfer.RunBatch(ctx, items, cfg, func(ctx context.Context, item compatDownloadItem) error {
		// A file without a relative path is placed by its server-supplied
		// name, so the name must be a plain filename or the API could place a
		// file anywhere on disk. Checked here rather than at the two call sites
		// so both the job and run download paths are covered once.
		if err := validation.ValidateFilename(item.name); err != nil {
			return fmt.Errorf("invalid filename from API for file %s: %w", validation.QuoteUnsafe(item.fileID), err)
		}
		if item.pathErr != nil {
			return fmt.Errorf("invalid path from API for file %s: %w", validation.QuoteUnsafe(item.fileID), item.pathErr)
		}

		outputPath := item.localPath

		// Ensure directory exists for relative paths
		if err := os.MkdirAll(filepath.Dir(outputPath), 0755); err != nil {
			return fmt.Errorf("failed to create directory for %s: %w", item.name, err)
		}

		// Before any conflict handling, which would remove or keep it.
		if err := validation.ValidateDownloadTarget(outputPath); err != nil {
			return err
		}
		if info, err := os.Stat(outputPath); err == nil && !info.IsDir() {
			if existingFileIsComplete(info, item.size) {
				cc.Printf("Skipping existing: %s\n", item.name)
				return nil
			}
			// Wrong size: a leftover from an interrupted attempt, not the file
			// the caller asked for. Reporting it as skipped is silent data loss,
			// so clear it and download again.
			// ASCII only: every other line this layer prints to stdout is, and
			// scripts written against rescale-cli parse it.
			cc.Printf("Existing file %s is %d bytes, expected %d - re-downloading\n",
				item.name, info.Size(), item.size)
			if rmErr := os.Remove(outputPath); rmErr != nil {
				return fmt.Errorf("failed to remove incomplete existing file %s: %w", item.name, rmErr)
			}
		}

		transferHandle := transferMgr.AllocateTransfer(item.size, numWorkers)
		// The downloader gives the threads back only when it succeeds; a failed
		// file would keep them from the rest of the batch.
		defer transferHandle.Complete()

		var fileBar *progress.DownloadFileBar
		var barOnce sync.Once

		var progressCB func(float64)
		if downloadUI != nil {
			progressCB = func(fraction float64) {
				barOnce.Do(func() {
					fileBar = downloadUI.AddFileBar(item.idx+1, item.fileID, item.name, outputPath, item.size)
				})
				if fileBar != nil {
					fileBar.UpdateProgress(fraction)
				}
			}
		}

		dlErr := download.DownloadFile(ctx, download.DownloadParams{
			FileInfo:         cloudFileFor(item.idx),
			LocalPath:        outputPath,
			APIClient:        apiClient,
			ProgressCallback: progressCB,
			TransferHandle:   transferHandle,
		})

		if downloadUI != nil {
			if fileBar == nil {
				fileBar = downloadUI.AddFileBar(item.idx+1, item.fileID, item.name, outputPath, item.size)
			}
			if dlErr != nil {
				fileBar.Complete(dlErr)
			} else {
				fileBar.Complete(nil)
			}
		}

		if dlErr != nil {
			return fmt.Errorf("failed to download %s: %w", item.name, dlErr)
		}
		return nil
	})

	if len(batchResult.Errors) > 0 {
		cc.Printf("Downloaded %d file(s), %d failed\n", batchResult.Completed, batchResult.Failed)
		// The first is the command's error; the rest would go unsaid.
		for _, err := range batchResult.Errors[1:] {
			fmt.Fprintln(os.Stderr, err)
		}
		return batchResult.Errors[0]
	}

	cc.Printf("Successfully downloaded %d file(s)\n", batchResult.Completed)
	return nil
}
