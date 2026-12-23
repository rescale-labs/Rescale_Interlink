package cli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/rescale/rescale-int/internal/cloud/upload"
	"github.com/rescale/rescale-int/internal/models"
)

// folders upload-dir uploads what it can read, names each folder it cannot,
// with the reason, among the files that failed, and fails without an error
// report. When the folder given is itself unreadable, that is the failure.
func TestUploadDirFailsForAFolderItCannotRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a mode does not keep a folder from being read on Windows")
	}
	defer func(fn func(context.Context, upload.UploadParams) (*models.CloudFile, error)) { uploadFileFn = fn }(uploadFileFn)
	var mu sync.Mutex
	var uploaded []string
	uploadFileFn = func(_ context.Context, p upload.UploadParams) (*models.CloudFile, error) {
		mu.Lock()
		defer mu.Unlock()
		uploaded = append(uploaded, filepath.Base(p.LocalPath))
		return &models.CloudFile{ID: "FAKEID"}, nil
	}
	for _, flags := range [][]string{nil, {"--continue-on-error"}, {"--sequential"}, {"--sequential", "--continue-on-error"}} {
		for locked, want := range map[string]struct {
			files  []string
			listed string // in the summary, or in the error when that comes before it
		}{
			"locked": {[]string{"a.txt", "z.txt"}, "  - locked: cannot read this folder, so files in it are not uploaded: "},
			".":      {nil, ": cannot read this folder, so files in it are not uploaded: "},
		} {
			t.Run(strings.Join(append(flags, locked), " "), func(t *testing.T) {
				useFolderTreeAPI(t, &folderTreeAPI{children: map[string][]string{}})
				root := filepath.Join(t.TempDir(), "tree")
				for _, name := range []string{"locked/x.txt", "ok/a.txt", "z.txt"} {
					path := filepath.Join(root, name)
					if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				unreadable := filepath.Join(root, locked)
				if err := os.Chmod(unreadable, 0); err != nil {
					t.Fatal(err)
				}
				defer func() { _ = os.Chmod(unreadable, 0o755) }()
				if _, err := os.ReadDir(unreadable); err == nil {
					t.Skip("this user reads every folder")
				}

				uploaded = nil
				e := transferRun{}.runCommand(t, "rescale-int folders upload-dir", newFoldersUploadDirCmd(),
					append([]string{root, "--parent-id", "lib"}, flags...)...)
				slices.Sort(uploaded)
				if !slices.Equal(uploaded, want.files) {
					t.Errorf("uploaded %q, want %q", uploaded, want.files)
				}
				if e.err == nil || e.report {
					t.Errorf("the command returned %v (error report: %v), want a failure and no report", e.err, e.report)
				} else if said := e.printed + e.err.Error(); !strings.Contains(said, want.listed) || !strings.Contains(said, "permission denied") {
					t.Errorf("the command said\n%s\nwant %q and the reason", said, want.listed)
				}
			})
		}
	}
}
