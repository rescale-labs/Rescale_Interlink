package wailsapp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/downloadtest"
	"github.com/rescale/rescale-int/internal/reporting"
	"github.com/rescale/rescale-int/internal/transfer"
)

// Every entry a folder download refuses is a failed row on the Transfers tab,
// with the reason, and does no transfer work: an entry the scan refused by
// name, the empty name included, and a link where a file belongs, which merge
// mode took for the file already downloaded. Merge mode skips a regular file
// already there only when it is the remote file's size: a truncated or an
// oversized one, like a missing one, is downloaded.
func TestFolderDownloadShowsEveryRefusedEntryAsAFailedRow(t *testing.T) {
	entry := func(kind, id, name string) map[string]any {
		return map[string]any{"type": kind, "item": map[string]any{"id": id, "name": name, "decryptedSize": 4}}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if !strings.HasSuffix(r.URL.Path, "/folders/root/contents/") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{
			entry("folder", "bad", "run\t1"), entry("file", "f1", "."), entry("file", "f2", ".."), entry("file", "f3", ""),
			entry("file", "f4", "results\t1"), entry("file", "f5", "linked.dat"), entry("file", "f6", "kept.dat"), entry("file", "f7", "ok.dat"), entry("file", "f8", "short.dat"),
			entry("file", "f9", "long.dat")}})
	}))
	defer server.Close()
	client := api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"})
	defer func(f func(*App) *api.Client) { folderDownloadAPI = f }(folderDownloadAPI)
	folderDownloadAPI = func(*App) *api.Client { return client }
	a, eng := appWithEngine(t)
	eng.TransferService().SetAPIClient(client)

	dest := t.TempDir()
	root := filepath.Join(dest, "FOLDER")
	victim := filepath.Join(t.TempDir(), "victim.txt")
	for path, content := range map[string]string{filepath.Join(root, "kept.dat"): "keep", filepath.Join(root, "short.dat"): "k", filepath.Join(root, "long.dat"): "keep+more", victim: "keep"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(victim, filepath.Join(root, "linked.dat")); err != nil {
		t.Skipf("cannot make a symbolic link here: %v", err)
	}
	if result := a.StartFolderDownload("root", "FOLDER", dest, ""); result.Error != "" {
		t.Fatalf("StartFolderDownload: %s", result.Error)
	}

	want := []string{"", ".", "..", "linked.dat", "results\t1", "run\t1"}
	wantStarted := []string{"long.dat", "ok.dat", "short.dat"}
	var refused, started []string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		refused, started = nil, nil
		tasks := eng.TransferService().GetQueue().GetTasks()
		for i := range tasks {
			task := &tasks[i]
			reason := "not downloaded: "
			if task.Name == "linked.dat" {
				reason = "is a symbolic link"
			}
			if !task.StartedAt.IsZero() {
				started = append(started, task.Name)
			} else if task.State == transfer.TaskFailed && task.Error != nil && strings.Contains(task.Error.Error(), reason) {
				refused = append(refused, task.Name)
			}
		}
		slices.Sort(started)
		if slices.Sort(refused); slices.Equal(refused, want) && slices.Equal(started, wantStarted) {
			break
		}
	}
	if !slices.Equal(refused, want) || !slices.Equal(started, wantStarted) {
		t.Errorf("refused rows %q and transfers %q, want refused rows %q, each with its reason and never started, and transfers %q only", refused, started, want, wantStarted)
	}
	if info, err := os.Lstat(filepath.Join(root, "linked.dat")); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link was not left in place: %v", err)
	}
	for _, path := range []string{victim, filepath.Join(root, "kept.dat")} {
		if got, _ := os.ReadFile(path); string(got) != "keep" {
			t.Errorf("%s now holds %q", path, got)
		}
	}
}

// A file refused for what is at its path can be retried once that is gone. Its
// row has the name it is saved under, here with its ID, since another file of
// the folder has its name.
func TestFolderDownloadRetriesARenamedFileOnceItsPathIsFree(t *testing.T) {
	for what, block := range map[string]func(path string) error{
		"a folder": func(path string) error { return os.Mkdir(path, 0o755) },
		"a link":   func(path string) error { return os.Symlink("elsewhere", path) },
	} {
		t.Run(what, func(t *testing.T) {
			p := downloadtest.New(t, downloadtest.File{ID: "F1", Name: "out.dat"}, downloadtest.File{ID: "F2", Name: "out.dat"})
			defer func(f func(*App) *api.Client) { folderDownloadAPI = f }(folderDownloadAPI)
			folderDownloadAPI = func(*App) *api.Client { return p.Client }
			a, eng := appWithEngine(t)
			eng.TransferService().SetAPIClient(p.Client)
			path := filepath.Join(p.Dir, "out_F1.dat")
			if err := os.Mkdir(p.Dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := block(path); err != nil {
				t.Skipf("cannot make %s here: %v", what, err)
			}
			if result := a.StartFolderDownload(downloadtest.FolderID, downloadtest.FolderID, p.Root, "merge"); result.Error != "" {
				t.Fatalf("StartFolderDownload: %s", result.Error)
			}
			ends := func(state transfer.TaskState) *transfer.TransferTask {
				tasks := waitForTasks(eng, func(tasks []transfer.TransferTask) bool {
					row := find(tasks, "F1")
					return row != nil && row.State == state
				})
				if find(tasks, "F1") == nil {
					t.Fatalf("no row for file F1: %s", describe(tasks))
				}
				return find(tasks, "F1")
			}
			refused := ends(transfer.TaskFailed)
			if refused.Name != "out_F1.dat" || refused.Dest != path || refused.Error == nil || !strings.Contains(refused.Error.Error(), "refusing to download to") {
				t.Errorf("the refused file's row is %q, %s: %v; want out_F1.dat refused", refused.Name, refused.State, refused.Error)
			}

			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if _, err := eng.TransferService().RetryTransfer(refused.ID); err != nil {
				t.Fatalf("RetryTransfer: %v", err)
			}
			if retried := ends(transfer.TaskCompleted); retried.State != transfer.TaskCompleted {
				t.Fatalf("the retry with the path free ended as %s: %v", retried.State, retried.Error)
			}
			if got, err := os.ReadFile(path); string(got) != "<F1>" {
				t.Errorf("%s holds %q (%v), want the file's content", path, got, err)
			}
		})
	}
}

// A folder download whose listing fails part way still downloads what it found,
// and a failed row says that files are missing: the rows of the files found
// would alone show a finished download. A listing that finds nothing leaves the
// row too. A retry of the row, which stands for no single file, says what to do.
func TestFolderDownloadShowsAListingThatFailed(t *testing.T) {
	for name, tree := range map[string]map[string][][]map[string]any{
		"a subfolder": {"root": {{folderEntry("file", "f1", "a.dat"), folderEntry("folder", "gone", "sub")}}},
		"the folder":  {},
	} {
		t.Run(name, func(t *testing.T) {
			a, eng := flattenApp(t, tree, nil)
			if result := a.StartFolderDownload("root", "FOLDER", t.TempDir(), "merge"); result.Error != "" {
				t.Fatalf("StartFolderDownload: %s", result.Error)
			}
			want := 1 + len(tree)
			tasks := waitForTasks(eng, func(tasks []transfer.TransferTask) bool {
				row := find(tasks, "")
				return len(tasks) == want && row != nil && row.State == transfer.TaskFailed
			})
			row := find(tasks, "")
			if len(tasks) != want || row == nil {
				t.Fatalf("rows %s; want %d, one of them for the listing that failed", describe(tasks), want)
			}
			if row.Name != "FOLDER" || row.State != transfer.TaskFailed || row.Error == nil ||
				!strings.HasPrefix(row.Error.Error(), "files are missing") || !strings.Contains(row.Error.Error(), "failed to list folder") {
				t.Errorf("the row is %q, %s: %v; want FOLDER failed for the listing", row.Name, row.State, row.Error)
			}
			if _, err := a.RetryTransfer(row.ID); err == nil || !strings.Contains(err.Error(), "start the upload or download again") {
				t.Errorf("a retry of that row gave %v, want it refused with what to do instead", err)
			}
		})
	}
}

// A folder that cannot be made, here for a local file of its name, is a failed
// row that names the file. Empty, it has no file to fail, and the download would
// show as complete. The user can settle it, so no error report is offered.
func TestFolderDownloadShowsAFolderItCannotMake(t *testing.T) {
	a, eng := flattenApp(t, map[string][][]map[string]any{"root": {{folderEntry("folder", "d1", "Data")}}, "d1": {{}}}, nil)
	dest := t.TempDir()
	inTheWay := filepath.Join(dest, "FOLDER", "Data")
	if err := os.MkdirAll(filepath.Dir(inTheWay), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inTheWay, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if result := a.StartFolderDownload("root", "FOLDER", dest, "merge"); result.Error != "" {
		t.Fatalf("StartFolderDownload: %s", result.Error)
	}
	// The placeholder of an empty download is there once the scan is over.
	tasks := waitForTasks(eng, func(tasks []transfer.TransferTask) bool {
		if len(tasks) == 0 {
			return false
		}
		stats, ok := eng.TransferService().GetQueue().GetBatchStats(tasks[0].BatchID)
		return ok && stats.TotalKnown
	})
	if len(tasks) != 1 || tasks[0].Name != "Data" || tasks[0].State != transfer.TaskFailed {
		t.Fatalf("rows %s; want Data alone, failed", describe(tasks))
	}
	if err := tasks[0].Error; !strings.Contains(err.Error(), "folder not created: a file named Data is in the way in "+filepath.Dir(inTheWay)) ||
		reporting.IsReportable(err, reporting.CategoryTransfer) {
		t.Errorf("the row says %q (reportable: %v); want the file in the way, and no report", err, reporting.IsReportable(err, reporting.CategoryTransfer))
	}
	if got, _ := os.ReadFile(inTheWay); string(got) != "keep" {
		t.Errorf("the file in the way now holds %q", got)
	}
}
