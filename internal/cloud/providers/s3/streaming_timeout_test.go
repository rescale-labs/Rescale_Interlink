package s3

import (
	"context"
	nethttp "net/http"
	"sync"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/cloud/providers/testsupport"
	"github.com/rescale/rescale-int/internal/cloud/transfer"
	"github.com/rescale/rescale-int/internal/constants"
)

// A streaming part larger than the base deadline covers at the minimum rate is
// sent under the longer deadline.
func TestUploadCiphertextGivesALargePartItsDeadline(t *testing.T) {
	_, server := newFakeS3Backend(t)
	s3Client := newTestS3Client(t, server)
	var (
		mu   sync.Mutex
		left time.Duration
	)
	s3Client.httpClient.Transport = testsupport.Changing(s3Client.httpClient.Transport, func(r *nethttp.Request) {
		if deadline, ok := r.Context().Deadline(); ok && r.URL.Query().Has("partNumber") {
			mu.Lock()
			left = time.Until(deadline)
			mu.Unlock()
		}
	})

	ciphertext := make([]byte, 20*1024*1024)
	uploadState := &transfer.StreamingUpload{
		UploadID:     testUploadID,
		StoragePath:  testPathBase + "/object",
		ProviderData: &s3ProviderData{bucket: testBucket, s3Client: s3Client},
	}
	if _, err := (&Provider{}).UploadCiphertext(context.Background(), uploadState, 0, ciphertext); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := transfer.PartUploadTimeout(int64(len(ciphertext))); left <= constants.PartOperationTimeout || left > want {
		t.Errorf("a %d-byte part was sent with %v left, want close to %v", len(ciphertext), left, want)
	}
}
