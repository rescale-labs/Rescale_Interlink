package azure

import (
	"context"
	nethttp "net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/cloud/providers/testsupport"
	"github.com/rescale/rescale-int/internal/cloud/transfer"
	"github.com/rescale/rescale-int/internal/constants"
)

// A streaming block larger than the base deadline covers at the minimum rate is
// staged under the longer deadline.
func TestUploadCiphertextGivesALargeBlockItsDeadline(t *testing.T) {
	provider, _ := streamingTestProvider(t)
	var (
		mu   sync.Mutex
		left time.Duration
	)
	httpClient := provider.azureClient.httpClient
	httpClient.Transport = testsupport.Changing(httpClient.Transport, func(r *nethttp.Request) {
		if deadline, ok := r.Context().Deadline(); ok && r.URL.Query().Get("comp") == "block" {
			mu.Lock()
			left = time.Until(deadline)
			mu.Unlock()
		}
	})

	ctx := context.Background()
	upload, err := provider.InitStreamingUpload(ctx, transfer.StreamingUploadInitParams{
		LocalPath: filepath.Join(t.TempDir(), "streamed.dat"), FileSize: 64, Plan: &streamingTestPlan,
	})
	if err != nil {
		t.Fatalf("InitStreamingUpload: %v", err)
	}
	ciphertext := make([]byte, 20*1024*1024)
	if _, err := provider.UploadCiphertext(ctx, upload, 0, ciphertext); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := transfer.PartUploadTimeout(int64(len(ciphertext))); left <= constants.PartOperationTimeout || left > want {
		t.Errorf("a %d-byte block was staged with %v left, want close to %v", len(ciphertext), left, want)
	}
}
