package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cloud/upload"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/transfer/folder"
)

// treeWithModes makes a folder named tree with files in it, then gives some of
// its paths the modes for the test.
func treeWithModes(t *testing.T, files []string, modes map[string]os.FileMode) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a mode does not keep anything from being read on Windows")
	}
	root := filepath.Join(t.TempDir(), "tree")
	for _, name := range files {
		path := filepath.Join(root, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte("x"), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	for name, mode := range modes {
		path := filepath.Join(root, name)
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o755) })
		if f, err := os.Open(path); err == nil && mode == 0 {
			_ = f.Close()
			t.Skip("this user reads everything")
		}
	}
	return root
}

// folders upload-dir uploads what it can read, names each folder it cannot,
// with the reason, among the files that failed, and fails without an error
// report. When the folder given is itself unreadable, that is the failure.
func TestUploadDirFailsForAFolderItCannotRead(t *testing.T) {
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
				root := treeWithModes(t, []string{"locked/x.txt", "ok/a.txt", "z.txt"}, map[string]os.FileMode{locked: 0})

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

// A folder the system keeps for itself, such as a volume's lost+found, holds
// nothing of the user's. One that cannot be read is named as skipped, is not
// created on the platform and does not fail the upload. An ordinary folder
// beside it that cannot be read still does.
func TestUploadDirPassesOverASystemFolderItCannotRead(t *testing.T) {
	defer func(fn func(context.Context, upload.UploadParams) (*models.CloudFile, error)) { uploadFileFn = fn }(uploadFileFn)
	uploadFileFn = func(context.Context, upload.UploadParams) (*models.CloudFile, error) {
		return &models.CloudFile{ID: "FAKEID"}, nil
	}
	for _, flags := range [][]string{nil, {"--sequential", "--continue-on-error"}} {
		for wantErr, modes := range map[string]map[string]os.FileMode{
			"":                           {"lost+found": 0},
			"1 file(s) failed to upload": {"lost+found": 0, "locked": 0},
		} {
			t.Run(strings.Join(append(flags, wantErr), " "), func(t *testing.T) {
				platform := &folderTreeAPI{children: map[string][]string{}}
				useFolderTreeAPI(t, platform)
				root := treeWithModes(t, []string{"locked/x.txt", "lost+found/x.txt", "z.txt"}, modes)
				e := transferRun{}.runCommand(t, "rescale-int folders upload-dir", newFoldersUploadDirCmd(),
					append([]string{root, "--parent-id", "lib"}, flags...)...)
				if got := strings.TrimPrefix(fmt.Sprint(e.err), "<nil>"); got != wantErr {
					t.Errorf("the command returned %v, want %q", e.err, wantErr)
				}
				if want := "Skipped folder lost+found: it belongs to the system and cannot be read\n"; !strings.Contains(e.printed, want) || strings.Contains(e.printed, "  - lost+found") {
					t.Errorf("the command printed\n%s\nwant %q, and no failure for the folder", e.printed, want)
				}
				if slices.Contains(platform.children["tree"], "lost+found") {
					t.Error("the skipped folder was created on the platform")
				}
			})
		}
	}
}

// Overwrite deletes the remote file for good before the upload starts. A local
// file that cannot be read keeps its remote copy and is named among the files
// that failed; one that can be read replaces it.
func TestUploadDirKeepsTheRemoteCopyOfAFileItCannotRead(t *testing.T) {
	defer func(exists func(context.Context, *api.Client, *folder.FolderCache, string, string) (string, bool, error),
		prompt func(string, string) (FileConflictAction, error),
		upload func(context.Context, upload.UploadParams) (*models.CloudFile, error), client func() (*api.Client, error)) {
		checkFileExistsFn, promptFileConflictFn, uploadFileFn, getAPIClientFn = exists, prompt, upload, client
	}(checkFileExistsFn, promptFileConflictFn, uploadFileFn, getAPIClientFn)
	checkFileExistsFn = func(_ context.Context, _ *api.Client, _ *folder.FolderCache, _, name string) (string, bool, error) {
		return "remote-" + name, true, nil
	}
	promptFileConflictFn = func(string, string) (FileConflictAction, error) { return FileOverwriteAll, nil }
	var mu sync.Mutex
	var did []string
	uploadFileFn = func(_ context.Context, p upload.UploadParams) (*models.CloudFile, error) {
		mu.Lock()
		defer mu.Unlock()
		did = append(did, "upload "+filepath.Base(p.LocalPath))
		return &models.CloudFile{ID: "FAKEID"}, nil
	}

	for _, flags := range [][]string{nil, {"--sequential", "--check-conflicts"}} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			did = nil
			tree := &folderTreeAPI{children: map[string][]string{}}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodDelete {
					tree.ServeHTTP(w, r)
					return
				}
				mu.Lock()
				defer mu.Unlock()
				did = append(did, "delete "+filepath.Base(r.URL.Path))
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			getAPIClientFn = func() (*api.Client, error) {
				return api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"}), nil
			}

			root := treeWithModes(t, []string{"closed/x.txt", "secret.txt", "z.txt"},
				map[string]os.FileMode{"closed": 0o444, "secret.txt": 0}) // closed can be listed, not entered

			e := transferRun{}.runCommand(t, "rescale-int folders upload-dir", newFoldersUploadDirCmd(),
				append([]string{root, "--parent-id", "lib"}, flags...)...)
			if want := []string{"delete remote-z.txt", "upload z.txt"}; !slices.Equal(did, want) {
				t.Errorf("the run did %q, want %q", did, want)
			}
			if e.err == nil || e.report {
				t.Errorf("the command returned %v (error report: %v), want a failure and no report", e.err, e.report)
			}
			for _, name := range []string{"closed/x.txt", "secret.txt"} {
				if want := "  - " + name + ": cannot read the local file, so the existing remote file was kept: "; !strings.Contains(e.printed, want) {
					t.Errorf("the command printed\n%s\nwant %q", e.printed, want)
				}
			}
		})
	}
}
