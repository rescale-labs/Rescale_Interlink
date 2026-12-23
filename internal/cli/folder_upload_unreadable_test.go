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
	"sync/atomic"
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
	if runtime.GOOS == "windows" && len(modes) > 0 {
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

// A folder that is gone by the time it is walked, as one on a drive that was
// unplugged, fails the command, which would otherwise report an empty upload.
func TestUploadDirFailsForAFolderThatIsGone(t *testing.T) {
	for _, flags := range [][]string{nil, {"--sequential"}} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			root := treeWithModes(t, []string{"a.txt"}, nil)
			useFolderTreeAPI(t, &folderTreeAPI{children: map[string][]string{}, onCreate: func(string) { _ = os.RemoveAll(root) }})
			e := transferRun{}.runCommand(t, "rescale-int folders upload-dir", newFoldersUploadDirCmd(),
				append([]string{root, "--parent-id", "lib"}, flags...)...)
			if e.err == nil || e.report {
				t.Errorf("the command returned %v (error report: %v), want a failure and no report", e.err, e.report)
			}
		})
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

// Merging into a folder that is there leaves the files it holds alone, with
// --sequential too: the platform would keep a second file of each name.
func TestUploadDirMergeSkipsExistingFiles(t *testing.T) {
	overwriteEverything(t)
	uploadFileFn = func(_ context.Context, p upload.UploadParams) (*models.CloudFile, error) {
		t.Errorf("%s was uploaded again", filepath.Base(p.LocalPath))
		return &models.CloudFile{ID: "FAKEID"}, nil
	}
	for _, flags := range [][]string{{"-m"}, {"--sequential", "-m"}, {"--sequential", "--skip-existing"}} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			useFolderTreeAPI(t, &folderTreeAPI{children: map[string][]string{"lib": {"tree"}}})
			e := transferRun{}.runCommand(t, "rescale-int folders upload-dir", newFoldersUploadDirCmd(),
				append([]string{treeWithModes(t, []string{"a.txt"}, nil), "--parent-id", "lib"}, flags...)...)
			if want := "  Files ignored:      1 (already existed)\n"; e.err != nil || !strings.Contains(e.printed, want) {
				t.Errorf("the command returned %v and printed\n%s\nwant %q", e.err, e.printed, want)
			}
		})
	}
}

// overwriteEverything makes every file of an upload meet a remote one of its
// name, with the ID remote-<name>, and answers Overwrite for one test.
func overwriteEverything(t *testing.T) {
	t.Helper()
	exists, prompt, uploadFile := checkFileExistsFn, promptFileConflictFn, uploadFileFn
	t.Cleanup(func() { checkFileExistsFn, promptFileConflictFn, uploadFileFn = exists, prompt, uploadFile })
	checkFileExistsFn = func(_ context.Context, _ *api.Client, _ *folder.FolderCache, _, name string) (string, bool, error) {
		return "remote-" + name, true, nil
	}
	promptFileConflictFn = func(string, string) (FileConflictAction, error) { return FileOverwriteAll, nil }
}

// useDeletingAPI points the CLI at a platform that creates folders, lists files
// in the one named tree, and answers the delete of a file with the status
// deleted returns for its ID.
func useDeletingAPI(t *testing.T, deleted func(id string) int, files ...string) {
	t.Helper()
	tree := &folderTreeAPI{children: map[string][]string{}, files: map[string][]string{"tree": files}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(deleted(filepath.Base(r.URL.Path)))
			return
		}
		tree.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	client := getAPIClientFn
	t.Cleanup(func() { getAPIClientFn = client })
	getAPIClientFn = func() (*api.Client, error) {
		return api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"}), nil
	}
}

// Overwrite deletes the remote file once the local one is uploaded. A local file
// that cannot be read keeps its remote copy and is named among the files that
// failed.
func TestUploadDirKeepsTheRemoteCopyOfAFileItCannotRead(t *testing.T) {
	overwriteEverything(t)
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
			useDeletingAPI(t, func(id string) int {
				mu.Lock()
				defer mu.Unlock()
				did = append(did, "delete "+id)
				return http.StatusNoContent
			})

			root := treeWithModes(t, []string{"closed/x.txt", "secret.txt", "z.txt"},
				map[string]os.FileMode{"closed": 0o444, "secret.txt": 0}) // closed can be listed, not entered

			e := transferRun{}.runCommand(t, "rescale-int folders upload-dir", newFoldersUploadDirCmd(),
				append([]string{root, "--parent-id", "lib"}, flags...)...)
			if want := []string{"upload z.txt", "delete remote-z.txt"}; !slices.Equal(did, want) {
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

// The remote file an upload replaces is there until the upload has succeeded.
// When the platform then refuses to delete it, both are there: the command says
// so and fails.
func TestUploadDirKeepsTheRemoteCopyUntilTheUploadSucceeds(t *testing.T) {
	overwriteEverything(t)
	uploadFileFn = func(_ context.Context, p upload.UploadParams) (*models.CloudFile, error) {
		if name := filepath.Base(p.LocalPath); name == "broken.txt" {
			return nil, &os.PathError{Op: "read", Path: name, Err: os.ErrPermission}
		}
		return &models.CloudFile{ID: "FAKEID"}, nil
	}
	for _, flags := range [][]string{nil, {"--sequential", "--check-conflicts", "--continue-on-error"}} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			var mu sync.Mutex
			var asked []string
			useDeletingAPI(t, func(id string) int {
				mu.Lock()
				defer mu.Unlock()
				asked = append(asked, id)
				return http.StatusForbidden
			})
			root := treeWithModes(t, []string{"broken.txt", "kept.txt"}, nil)
			e := transferRun{}.runCommand(t, "rescale-int folders upload-dir", newFoldersUploadDirCmd(),
				append([]string{root, "--parent-id", "lib"}, flags...)...)
			if e.err == nil || e.report {
				t.Errorf("the command returned %v (error report: %v), want a failure and no report", e.err, e.report)
			}
			mu.Lock()
			defer mu.Unlock()
			if want := []string{"remote-kept.txt"}; !slices.Equal(asked, want) {
				t.Errorf("the platform was asked to delete %q, want %q", asked, want)
			}
			for _, want := range []string{
				"  - broken.txt: read broken.txt: permission denied\n",
				"  - kept.txt: uploaded, but the platform did not confirm that the remote file it replaces (ID remote-kept.txt) is deleted, so both may be there: ",
				"  Files uploaded:     1\n",
			} {
				if !strings.Contains(e.printed, want) {
					t.Errorf("the command printed\n%s\nwant %q", e.printed, want)
				}
			}
		})
	}
}

// A cancel as the replacement finishes does not leave both files, and a remote
// one that is gone by then is no failure.
func TestDeleteReplacedLeavesNoSecondFile(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for status, ctx := range map[int]context.Context{http.StatusNoContent: cancelled, http.StatusNotFound: context.Background()} {
		var asked atomic.Int32
		useDeletingAPI(t, func(string) int { asked.Add(1); return status })
		client, err := getAPIClientFn()
		if err != nil {
			t.Fatal(err)
		}
		if err := deleteReplaced(ctx, client, "old", "new"); err != nil || asked.Load() != 1 {
			t.Errorf("answer %d: deleteReplaced returned %v after %d requests, want none and 1", status, err, asked.Load())
		}
	}
}

// An upload whose answer names no new file, or the old one, deletes nothing.
func TestUploadDirKeepsTheRemoteCopyWithoutANewFile(t *testing.T) {
	overwriteEverything(t)
	for _, id := range []string{"", "remote-kept.txt"} {
		uploadFileFn = func(context.Context, upload.UploadParams) (*models.CloudFile, error) {
			return &models.CloudFile{ID: id}, nil
		}
		for _, flags := range [][]string{nil, {"--sequential", "--check-conflicts", "--continue-on-error"}} {
			useDeletingAPI(t, func(id string) int {
				t.Errorf("%s was deleted", id)
				return http.StatusNoContent
			})
			e := transferRun{}.runCommand(t, "rescale-int folders upload-dir", newFoldersUploadDirCmd(),
				append([]string{treeWithModes(t, []string{"kept.txt"}, nil), "--parent-id", "lib"}, flags...)...)
			if want := "so the remote file it replaces (ID remote-kept.txt) was kept\n"; e.err == nil || e.report || !strings.Contains(e.printed, want) {
				t.Errorf("new ID %q, %q: the command returned %v (error report: %v) and printed\n%s\nwant a failure and %q", id, flags, e.err, e.report, e.printed, want)
			}
		}
	}
}

// Where the platform refuses a second file of the name, the remote one goes
// first. When the upload then fails, the file's line says that it is gone.
func TestUploadDirSaysThatTheRemoteCopyIsGone(t *testing.T) {
	overwriteEverything(t)
	uploads := 0
	uploadFileFn = func(_ context.Context, p upload.UploadParams) (*models.CloudFile, error) {
		if uploads++; uploads == 1 {
			return nil, api.ErrFileAlreadyExists
		}
		return nil, &os.PathError{Op: "open", Path: filepath.Base(p.LocalPath), Err: os.ErrPermission}
	}
	useDeletingAPI(t, func(string) int { return http.StatusNoContent }, "gone.txt")
	e := transferRun{}.runCommand(t, "rescale-int folders upload-dir", newFoldersUploadDirCmd(),
		treeWithModes(t, []string{"gone.txt"}, nil), "--parent-id", "lib", "--sequential", "--continue-on-error")
	if want := "  - gone.txt: open gone.txt: permission denied (the existing remote file is already deleted, so upload this one again)\n"; e.err == nil || !strings.Contains(e.printed, want) {
		t.Errorf("the command returned %v and printed\n%s\nwant a failure and %q", e.err, e.printed, want)
	}
}

// An upload that failed for another reason deletes nothing, also when the file's
// own name reads like the refusal of a name that is taken.
func TestUploadDirDeletesNothingForAnotherRefusal(t *testing.T) {
	overwriteEverything(t)
	uploadFileFn = func(_ context.Context, p upload.UploadParams) (*models.CloudFile, error) {
		return nil, fmt.Errorf("failed to register file %s: register file failed: status 400: refused", filepath.Base(p.LocalPath))
	}
	useDeletingAPI(t, func(id string) int {
		t.Errorf("%s was deleted", id)
		return http.StatusNoContent
	}, "conflict.dat")
	e := transferRun{}.runCommand(t, "rescale-int folders upload-dir", newFoldersUploadDirCmd(),
		treeWithModes(t, []string{"conflict.dat"}, nil), "--parent-id", "lib", "--sequential", "--continue-on-error")
	if want := "  - conflict.dat: failed to register file conflict.dat: register file failed: status 400: refused\n"; e.err == nil || !strings.Contains(e.printed, want) {
		t.Errorf("the command returned %v and printed\n%s\nwant a failure and %q", e.err, e.printed, want)
	}
}
