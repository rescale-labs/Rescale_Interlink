package wailsapp

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/events"
	"github.com/rescale/rescale-int/internal/reporting"
	"github.com/rescale/rescale-int/internal/transfer"
)

// A folder upload shows a folder it cannot read as a failed row with the
// reason, beside the rows of the files it can, and in the Activity log. It is
// no reason for an error report, and a retry, which cannot upload a folder,
// leaves the row as it is. With nothing else to upload, the upload does not
// pass for one of an empty folder. A folder the system keeps for itself has no
// row when it cannot be read: the Activity log names it as skipped.
func TestFolderUploadShowsAFolderItCannotRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a mode does not keep a folder from being read on Windows")
	}
	server := httptest.NewServer(&folderAPI{children: map[string][]string{}})
	defer server.Close()
	client := api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"})
	defer func(f func(*App) *api.Client) { folderUploadAPI = f }(folderUploadAPI)
	folderUploadAPI = func(*App) *api.Client { return client }

	for _, tc := range []struct {
		name, finish string
		files        int
	}{
		{"mixed", "Folder upload finished: mixed — 1 files queued, 1 items skipped, 1 folder(s) could not be read", 1},
		{"alone", "Folder upload finished: alone — 0 files queued, 1 items skipped, 1 folder(s) could not be read", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The messages name the folder where links lead, and macOS keeps
			// its temporary folder behind one.
			temp, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			root := filepath.Join(temp, tc.name)
			locked, system := filepath.Join(root, "locked"), filepath.Join(root, "lost+found")
			if err := errors.Join(os.MkdirAll(locked, 0o755), os.Mkdir(system, 0o755)); err != nil {
				t.Fatal(err)
			}
			if tc.files > 0 {
				if err := os.WriteFile(filepath.Join(root, "z.txt"), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := errors.Join(os.Chmod(locked, 0), os.Chmod(system, 0)); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = errors.Join(os.Chmod(locked, 0o755), os.Chmod(system, 0o755)) }()
			if _, err := os.ReadDir(locked); err == nil {
				t.Skip("this user reads every folder")
			}
			a, eng := appWithEngine(t)
			eng.TransferService().SetAPIClient(client)
			scans, logs := eng.Events().Subscribe(events.EventEnumerationCompleted), eng.Events().Subscribe(events.EventLog)

			if result := a.StartFolderUpload(root, "lib", nil); result.Error != "" {
				t.Fatalf("StartFolderUpload: %s", result.Error)
			}
			select {
			case <-scans: // the last thing the scan does
			case <-time.After(10 * time.Second):
				t.Fatal("the folder upload never finished its scan")
			}
			tasks := waitForTasks(eng, func(tasks []transfer.TransferTask) bool {
				batches := a.GetTransferBatches()
				return len(tasks) == tc.files+1 && len(batches) == 1 && batches[0].Queued+batches[0].Active == 0
			})
			var row *transfer.TransferTask
			for i := range tasks {
				if tasks[i].Name == "locked" {
					row = &tasks[i]
				}
			}
			if len(tasks) != tc.files+1 || row == nil || row.State != transfer.TaskFailed {
				t.Fatalf("rows %s, want a failed one for the folder and %d for files", describe(tasks), tc.files)
			}
			for _, want := range []string{"cannot read this folder", locked, "permission denied"} {
				if !strings.Contains(row.Error.Error(), want) {
					t.Errorf("the folder's row says %q, want it to say %q", row.Error, want)
				}
			}
			if reporting.IsReportable(row.Error, reporting.CategoryTransfer) {
				t.Errorf("%q is reportable", row.Error)
			}
			if _, err := a.RetryTransfer(row.ID); err == nil {
				t.Error("a retry of the folder's row was taken")
			}

			var logged strings.Builder
			for len(logs) > 0 {
				logged.WriteString((<-logs).(*events.LogEvent).Message + "\n")
			}
			for _, want := range []string{tc.finish, "Folder " + locked + ": cannot read this folder", "Skipped folder " + system + ": it belongs to the system and cannot be read"} {
				if !strings.Contains(logged.String(), want) {
					t.Errorf("the log says\n%s\nwant %q", logged.String(), want)
				}
			}
		})
	}
}

// A tree with many folders that cannot be read names ten in the Activity log
// and says once that the log file has the rest, as for skipped entries. Each
// still has its failed row, and the last line counts them all.
func TestFolderUploadCapsItsMessagesAboutUnreadableFolders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a mode does not keep a folder from being read on Windows")
	}
	server := httptest.NewServer(&folderAPI{children: map[string][]string{}})
	defer server.Close()
	client := api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"})
	defer func(f func(*App) *api.Client) { folderUploadAPI = f }(folderUploadAPI)
	folderUploadAPI = func(*App) *api.Client { return client }
	root := filepath.Join(t.TempDir(), "tree")
	for i := range 13 {
		locked := filepath.Join(root, fmt.Sprintf("locked%02d", i))
		if err := errors.Join(os.MkdirAll(locked, 0o755), os.Chmod(locked, 0)); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(locked, 0o755) }()
		if _, err := os.ReadDir(locked); err == nil {
			t.Skip("this user reads every folder")
		}
	}
	a, eng := appWithEngine(t)
	eng.TransferService().SetAPIClient(client)
	scans, logs := eng.Events().Subscribe(events.EventEnumerationCompleted), eng.Events().Subscribe(events.EventLog)
	if result := a.StartFolderUpload(root, "lib", nil); result.Error != "" {
		t.Fatalf("StartFolderUpload: %s", result.Error)
	}
	select {
	case <-scans: // the last thing the scan does
	case <-time.After(10 * time.Second):
		t.Fatal("the folder upload never finished its scan")
	}
	named, capped, counted := 0, 0, false
	for len(logs) > 0 {
		message := (<-logs).(*events.LogEvent).Message
		if strings.Contains(message, "cannot read this folder") {
			named++
		}
		if strings.HasPrefix(message, "Further unreadable folder messages suppressed in Activity Logs") {
			capped++
		}
		counted = counted || strings.Contains(message, "13 folder(s) could not be read")
	}
	if named != 10 || capped != 1 || !counted {
		t.Errorf("the log names %d folders and says %d times that there are more, all counted: %v; want 10, 1 and true", named, capped, counted)
	}
	if rows := len(eng.TransferService().GetTasks()); rows != 13 {
		t.Errorf("%d rows, want one for each of the 13 folders", rows)
	}
}
