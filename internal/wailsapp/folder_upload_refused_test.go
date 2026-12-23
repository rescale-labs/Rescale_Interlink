package wailsapp

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/events"
	"github.com/rescale/rescale-int/internal/transfer"
)

// A folder upload that cannot create one of its folders on Rescale has a failed
// row with the reason: the files that belong in that folder have no rows, and
// those beside it would show a finished upload. It does not pass for the upload
// of an empty folder either.
func TestFolderUploadShowsAFolderItCannotCreate(t *testing.T) {
	const taken = "failed to create folder sub: a folder of that name already exists in this location, possibly in Trash"
	for name, tc := range map[string]struct {
		files                   []string
		refusal, finish, reason string
	}{
		"files":           {[]string{"a.txt", "sub/b.txt", "sub/c.txt"}, takenName, "1 files queued, at least 2 not uploaded", taken},
		"no files":        {nil, takenName, "0 files queued", taken},
		"another refusal": {[]string{"a.txt", "sub/b.txt"}, "FAKE: refused", "1 files queued, at least 1 not uploaded", "failed to create folder sub: "},
	} {
		t.Run(name, func(t *testing.T) {
			platform := &folderAPI{children: map[string][]string{}, refusals: map[string]string{"sub": tc.refusal}}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					time.Sleep(100 * time.Millisecond) // the refusal stops the scan, which finds all files first
				}
				platform.ServeHTTP(w, r)
			}))
			defer server.Close()
			client := api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"})
			defer func(f func(*App) *api.Client) { folderUploadAPI = f }(folderUploadAPI)
			folderUploadAPI = func(*App) *api.Client { return client }
			root := filepath.Join(t.TempDir(), "tree")
			err := os.MkdirAll(filepath.Join(root, "sub"), 0o755)
			for _, file := range tc.files {
				err = errors.Join(err, os.WriteFile(filepath.Join(root, filepath.FromSlash(file)), []byte("x"), 0o644))
			}
			if err != nil {
				t.Fatal(err)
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

			rows := min(len(tc.files), 1) + 1 // a.txt, and the failed one
			tasks := waitForTasks(eng, func(tasks []transfer.TransferTask) bool { return len(tasks) == rows })
			row := find(tasks, "")
			want := "the folder was not uploaded in full (" + tc.finish + "): " + tc.reason
			if len(tasks) != rows || row == nil || row.Name != "tree" || row.State != transfer.TaskFailed || !strings.HasPrefix(row.Error.Error(), want) {
				t.Errorf("rows %s; want %d, one of them tree, failed: %s", describe(tasks), rows, want)
			}
			var logged strings.Builder
			for len(logs) > 0 {
				logged.WriteString((<-logs).(*events.LogEvent).Message + "\n")
			}
			if want := "Folder upload incomplete: tree — " + tc.finish + "\n"; !strings.Contains(logged.String(), want) {
				t.Errorf("the log says\n%s\nwant %q", logged.String(), want)
			}
		})
	}
}
