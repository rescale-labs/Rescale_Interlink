package compat

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/config"
)

// A file removed after the caller checked it fails with its own error, with
// progress shown, instead of stopping the program.
func TestCompatUploadFailsOnlyAFileThatVanished(t *testing.T) {
	stdout, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	defer stdout.Close()
	defer func(orig *os.File) { os.Stdout = orig }(os.Stdout)
	os.Stdout = stdout

	vanished := filepath.Join(t.TempDir(), "results.dat")
	apiClient := api.NewClientForTest(&config.Config{APIBaseURL: "http://127.0.0.1:1", APIKey: "test"})
	_, err = compatUploadCoreValidated(context.Background(), []string{vanished}, "", apiClient, &CompatContext{})
	if err == nil || !strings.Contains(err.Error(), "results.dat") || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("returned %v, want the missing results.dat reported", err)
	}
}
