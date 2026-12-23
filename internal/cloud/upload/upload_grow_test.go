package upload

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/rescale/rescale-int/internal/cloud/state"
)

// TestUploadStreamingSourceGrewAfterStat covers a source that reads longer than
// planned. No part past the planned count may reach the provider: Azure's block
// list has no slot for it, and S3 would fail with a part count that hides the
// cause.
func TestUploadStreamingSourceGrewAfterStat(t *testing.T) {
	const partSize = 64
	const planned = 2 * partSize
	for _, size := range []int{planned + 1, planned + 16, planned + partSize} {
		localPath, _ := writeStreamingSource(t, size)
		uploader := newResumableStreamingUploader(newFakeStreamingBackend(), partSize)
		_, err := uploadStreaming(context.Background(), uploader, UploadParams{LocalPath: localPath}, planned)
		if !errors.Is(err, state.ErrSourceChanged) || !strings.Contains(err.Error(), "changed during the upload: it grew past its planned 2 parts") {
			t.Errorf("%d bytes planned as %d: got %v, want the upload refused because the source grew", size, planned, err)
		}
		for _, index := range append(uploader.encrypted, uploader.uploaded...) {
			if index >= 2 {
				t.Errorf("%d bytes planned as %d: part index %d reached the provider", size, planned, index)
			}
		}
	}
}
