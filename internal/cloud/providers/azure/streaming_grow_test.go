package azure

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/rescale/rescale-int/internal/cloud/transfer"
)

// TestUploadCiphertextRefusesABlockPastThePlannedCount covers a source that grew
// after it was planned: a block past the planned count is an error, not a panic
// that would end every transfer in the process.
func TestUploadCiphertextRefusesABlockPastThePlannedCount(t *testing.T) {
	provider, _ := streamingTestProvider(t)
	ctx := context.Background()
	upload, err := provider.InitStreamingUpload(ctx, transfer.StreamingUploadInitParams{
		LocalPath: filepath.Join(t.TempDir(), "streamed.dat"), FileSize: 2 * 64, Plan: &streamingTestPlan,
	})
	if err != nil {
		t.Fatalf("InitStreamingUpload: %v", err)
	}
	stageStreamingParts(t, provider, upload, streamingTestData(2, 64), 0, 2)

	if _, err := provider.UploadCiphertext(ctx, upload, 2, make([]byte, 64)); err == nil {
		t.Fatal("UploadCiphertext staged block 2 of an upload planned with 2 blocks")
	}
}
