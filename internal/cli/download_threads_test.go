package cli

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/rescale/rescale-int/internal/cloud/download"
	"github.com/rescale/rescale-int/internal/constants"
)

// A file that fails gives its threads back to the batch, so the file after it
// gets as many as the first one did.
func TestFailedDownloadGivesItsThreadsBack(t *testing.T) {
	origDownload, origMax, origNoAuto := downloadFileFn, maxThreads, noAutoScale
	t.Cleanup(func() { downloadFileFn, maxThreads, noAutoScale = origDownload, origMax, origNoAuto })
	// A pool exactly one large file's share in size, whatever machine runs this.
	maxThreads, noAutoScale = constants.ThreadsForLargeFiles, true

	var threads []int
	downloadFileFn = func(_ context.Context, params download.DownloadParams) error {
		threads = append(threads, params.TransferHandle.GetThreads())
		return errors.New("connection reset by peer")
	}
	dir := t.TempDir()
	items := []cliDownloadItem{
		{idx: 0, fileID: "abc123", name: "results.dat", size: 2 * constants.LargeFile1GB, localPath: filepath.Join(dir, "results.dat")},
		{idx: 1, fileID: "abc124", name: "results2.dat", size: 2 * constants.LargeFile1GB, localPath: filepath.Join(dir, "results2.dat")},
	}

	if err := runDownloadBatch(context.Background(), items, downloadBatchOptions{maxConcurrent: 1, logger: GetLogger()}); err == nil {
		t.Fatal("the batch succeeded, want both downloads failed")
	}
	if len(threads) != 2 || threads[0] != constants.ThreadsForLargeFiles || threads[1] != threads[0] {
		t.Errorf("threads per file: %v, want %d for each", threads, constants.ThreadsForLargeFiles)
	}
}
