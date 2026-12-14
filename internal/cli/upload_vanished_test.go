package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cloud/upload"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/models"
)

// A file removed after the up-front check, while it waits for its turn, fails
// on its own: the batch returns its error instead of stopping the program.
func TestUploadFilesFailsOnlyAFileThatVanished(t *testing.T) {
	defer func(orig func(context.Context, upload.UploadParams) (*models.CloudFile, error)) { uploadFileFn = orig }(uploadFileFn)
	kept, vanished := writeUploadFixture(t, "a.bin", 16), writeUploadFixture(t, "b.bin", 16)
	uploadFileFn = func(_ context.Context, p upload.UploadParams) (*models.CloudFile, error) {
		if p.LocalPath == kept {
			return &models.CloudFile{ID: "abc123"}, os.Remove(vanished)
		}
		_, err := os.Stat(p.LocalPath)
		return nil, err
	}
	apiClient := api.NewClientForTest(&config.Config{APIBaseURL: "http://127.0.0.1:1", APIKey: "test"})

	var err error
	captureStdout(t, func() {
		_, err = UploadFilesWithIDs(context.Background(), []string{kept, vanished}, "", 1, false, nil, apiClient, GetLogger(), true)
	})
	if err == nil || !strings.Contains(err.Error(), vanished) || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("returned %v, want the missing %s reported", err, vanished)
	}
}
