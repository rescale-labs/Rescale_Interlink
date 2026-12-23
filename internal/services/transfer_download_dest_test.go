package services

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/events"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/transfer"
)

// The file browser builds Dest as the chosen folder plus the server's file
// name. The service applies the same name rule as every other download
// surface, holds Dest to ending in that name, and refuses a link there.
func TestGUIDownloadKeepsTheFileInTheChosenFolder(t *testing.T) {
	eventBus := events.NewEventBus(100)
	defer eventBus.Close()
	ts := NewTransferService(nil, eventBus, TransferServiceConfig{MaxConcurrent: 1})

	dir := t.TempDir()
	// A link to a folder outside, named like the file: following it, as a
	// folder to append the name to, wrote the file outside the chosen folder.
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "linked.txt")); err != nil {
		t.Skipf("cannot make a symbolic link here: %v", err)
	}
	tests := []struct {
		name, dest string
		refused    bool
	}{
		{"../escaped.txt", dir + "/../escaped.txt", true},
		{"report.txt", filepath.Join(dir, "other.txt"), true},
		{"linked.txt", filepath.Join(dir, "linked.txt"), true},
		{"report.txt", filepath.Join(dir, "report.txt"), false},
		{"report.txt", dir, false}, // a folder: the service appends the name
	}
	for _, tt := range tests {
		req := TransferRequest{Type: TransferTypeDownload, Source: "FAKEID", Dest: tt.dest, Name: tt.name}
		taskID := ts.registerDownloadTask(req)
		attempt, owned := ts.queue.BeginAttempt(taskID, transfer.NoAttempt)
		if !owned || !ts.queue.Activate(taskID) {
			t.Fatalf("%s: could not start the task", tt.name)
		}

		// No API client: a download that gets past the destination check stops
		// at DownloadFile's first check, before anything touches the network.
		ts.runDownload(taskExecution{
			ctx: context.Background(), taskCtx: context.Background(),
			req: req, taskID: taskID, attempt: attempt, fileName: tt.name, workerCount: 1,
		})

		task, _ := ts.queue.GetTask(taskID)
		if task.Error == nil {
			t.Fatalf("%s -> %s: the task did not fail", tt.name, tt.dest)
		}
		refused := !strings.Contains(task.Error.Error(), "API client is required")
		if refused != tt.refused {
			t.Errorf("%s -> %s: refused = %v (%v), want %v", tt.name, tt.dest, refused, task.Error, tt.refused)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "escaped.txt")); !os.IsNotExist(err) {
		t.Errorf("a file appeared outside the chosen folder: %v", err)
	}
}

// Files selected together that would land on one local path get a path each,
// also when Dest is the folder they go to, and their rows the names they are
// saved under. A file alone on its path, and an upload, keep theirs. An ID that
// cannot be part of a name fails its file's row and starts nothing.
func TestSelectedDownloadsGetAPathEach(t *testing.T) {
	eventBus := events.NewEventBus(100)
	defer eventBus.Close()
	client := api.NewClientForTest(&config.Config{APIBaseURL: "http://127.0.0.1:1", APIKey: "test"})
	ts := NewTransferService(client, eventBus, TransferServiceConfig{MaxConcurrent: 1})
	dir := t.TempDir()
	request := func(id, name, dest string) TransferRequest {
		return TransferRequest{Type: TransferTypeDownload, Source: id, Name: name, Dest: dest}
	}
	upload := TransferRequest{Type: TransferTypeUpload, Source: filepath.Join(dir, "out.dat"), Name: "out.dat", Dest: "LIB"}
	in := []TransferRequest{
		request("F1", "out.dat", filepath.Join(dir, "out.dat")), upload, request("F2", "out.dat", filepath.Join(dir, "out.dat")),
		request("F3", "a.dat", dir), request("F4", "b.dat", dir), request("F5", "b.dat", dir),
	}
	want := []TransferRequest{
		request("F1", "out_F1.dat", filepath.Join(dir, "out_F1.dat")), upload, request("F2", "out_F2.dat", filepath.Join(dir, "out_F2.dat")),
		request("F3", "a.dat", dir), request("F4", "b_F4.dat", filepath.Join(dir, "b_F4.dat")), request("F5", "b_F5.dat", filepath.Join(dir, "b_F5.dat")),
	}
	if got, _ := ts.placeDownloads(in); !reflect.DeepEqual(got, want) {
		t.Errorf("got\n%+v\nwant\n%+v", got, want)
	}

	if err := ts.StartTransfers(context.Background(), []TransferRequest{
		request("../1", "out.dat", filepath.Join(dir, "out.dat")), request("../2", "out.dat", filepath.Join(dir, "out.dat"))}); err != nil {
		t.Fatal(err)
	}
	for _, task := range ts.GetTasks() {
		if task.State != TransferState(transfer.TaskFailed) || !task.StartedAt.IsZero() || !strings.Contains(task.Error.Error(), "invalid file ID from API for out.dat") {
			t.Errorf("file %s is %s, started %v, error %v; want its ID refused and nothing started", task.Source, task.State, !task.StartedAt.IsZero(), task.Error)
		}
	}
}

// A row recorded for a name refused before any transfer, the empty one
// included, fails again on retry without starting: a retry took the file ID
// for the missing name and fetched the file under it.
func TestRetryOfARefusedRowStartsNoTransfer(t *testing.T) {
	eventBus := events.NewEventBus(100)
	defer eventBus.Close()
	client := api.NewClientForTest(&config.Config{APIBaseURL: "http://127.0.0.1:1", APIKey: "test"})
	ts := NewTransferService(client, eventBus, TransferServiceConfig{MaxConcurrent: 1})
	ts.RecordRefusedDownload("BATCH1", "FOLDER", "", "FAKEID", t.TempDir(), errors.New("file at the top level not downloaded: filename cannot be empty"))
	tasks := ts.queue.GetTasks()
	if len(tasks) != 1 || tasks[0].State != transfer.TaskFailed {
		t.Fatalf("recorded %d rows, want one failed row", len(tasks))
	}
	if _, err := ts.queue.Retry(tasks[0].ID); err != nil {
		t.Fatalf("retry: %v", err)
	}
	var task transfer.TransferTask
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if task, _ = ts.queue.GetTask(tasks[0].ID); task.State == transfer.TaskFailed {
			break
		}
	}
	if task.State != transfer.TaskFailed || !task.StartedAt.IsZero() || task.Error == nil || !strings.Contains(task.Error.Error(), "filename cannot be empty") {
		t.Errorf("after a retry the row is %s, started %v, error %v; want it failed again for its name without starting", task.State, !task.StartedAt.IsZero(), task.Error)
	}
}

// A retry has the file's details from the first attempt, so it asks the
// platform for none, also when the retry fails and is made again. They are kept
// until the row is cleared.
func TestRetryKeepsTheFileDetails(t *testing.T) {
	var fileInfos, credentials atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/files/"):
			fileInfos.Add(1)
		case strings.Contains(r.URL.Path, "/credentials/"):
			credentials.Add(1)
		}
		w.WriteHeader(http.StatusForbidden) // so every download fails as it starts
	}))
	defer server.Close()
	eventBus := events.NewEventBus(100)
	defer eventBus.Close()
	ts := NewTransferService(api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"}), eventBus, TransferServiceConfig{MaxConcurrent: 1})
	// failed waits for an attempt that asked for storage credentials, which
	// comes after the file's details, to fail, and returns the row's task ID.
	failed := func(credentialsBefore int32) string {
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if tasks := ts.queue.GetTasks(); credentials.Load() > credentialsBefore && len(tasks) == 1 && tasks[0].State == transfer.TaskFailed {
				return tasks[0].ID
			}
		}
		t.Fatal("no attempt asked for storage credentials and failed")
		return ""
	}

	info := &models.CloudFile{ID: "F1", Name: "out.dat", Storage: &models.CloudFileStorage{ID: "S1", StorageType: "S3Storage"},
		PathParts: &models.CloudFilePathParts{Container: "bucket", Path: "F1"}}
	if err := ts.StartTransfers(context.Background(), []TransferRequest{{Type: TransferTypeDownload, Source: "F1", Name: "out.dat",
		Dest: filepath.Join(t.TempDir(), "out.dat"), FileInfo: info}}); err != nil {
		t.Fatal(err)
	}
	taskID := failed(0)
	for range 2 {
		before := credentials.Load()
		if _, err := ts.RetryTransfer(taskID); err != nil {
			t.Fatal(err)
		}
		failed(before)
	}
	if n := fileInfos.Load(); n != 0 {
		t.Errorf("asked for the file's details %d times, want none", n)
	}

	ts.ClearCompleted()
	ts.fileInfos.Range(func(taskID, _ any) bool {
		t.Errorf("still holds the details for %v, whose row was cleared", taskID)
		return true
	})
}
