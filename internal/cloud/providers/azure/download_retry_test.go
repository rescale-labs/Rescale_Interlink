package azure

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/rescale/rescale-int/internal/cloud/providers/testsupport"
	"github.com/rescale/rescale-int/internal/cloud/transfer"
)

// A small blob whose body breaks off part way is fetched again, whole and
// still without a range: the request and the body read are retried together.
func TestSmallDownloadThatBreaksOffIsRetried(t *testing.T) {
	server := &testsupport.BreaksFirstGet{Body: bytes.Repeat([]byte("results "), 512<<10)}
	ts := httptest.NewTLSServer(server)
	t.Cleanup(ts.Close)
	client := newTestAzureClient(t, ts)
	provider := &Provider{storageInfo: client.storageInfo, apiClient: client.apiClient, azureClient: client}
	path := filepath.Join(t.TempDir(), "results.dat.encrypted")

	err := provider.DownloadEncryptedFile(context.Background(), transfer.LegacyDownloadParams{RemotePath: "user/job/results.dat",
		EncryptedPath: path, FileSize: int64(len(server.Body)), ProgressCallback: func(float64) {}})

	got, _ := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, server.Body) {
		t.Fatalf("download returned %v with %d of %d bytes, want the whole blob", err, len(got), len(server.Body))
	}
	if server.Gets.Load() != 2 || server.Ranged.Load() != 0 {
		t.Errorf("%d GETs, %d with a range; want 2 GETs, none with a range", server.Gets.Load(), server.Ranged.Load())
	}
}
