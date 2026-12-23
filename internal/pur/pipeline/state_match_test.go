package pipeline

import (
	"bytes"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/pur/state"
)

// existingFilesJob is a submit-existing row: its inputs are already on Rescale.
func existingFilesJob(name, fileID string) models.JobSpec {
	return models.JobSpec{JobName: name, AnalysisCode: "user_included", AnalysisVersion: "1.0",
		Command: "./run.sh", CoreType: "emerald", CoresPerSlot: 1, Slots: 1, WalltimeHours: 1,
		SubmitMode: "submit", ExtraInputFileIDs: fileID}
}

// A second batch run on the first one's state file, as two submit-existing
// runs in one folder share the default, is refused before anything happens,
// while the first batch resumes on it as before.
func TestStateFileOfAnotherBatchIsRefused(t *testing.T) {
	var mu sync.Mutex
	creates := 0
	srv := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if isCreate(r) {
			mu.Lock()
			creates++
			mu.Unlock()
			w.WriteHeader(nethttp.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"BcDeFg"}`))
			return
		}
		w.WriteHeader(nethttp.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	createCount := func() int { mu.Lock(); defer mu.Unlock(); return creates }

	stateFile := filepath.Join(namespaceTestRoot(t), "submit_existing_state.csv")
	opts := PipelineOptions{StateFile: stateFile, SkipTarUpload: true}
	batchA := []models.JobSpec{existingFilesJob("a1", "abc121"), existingFilesJob("a2", "abc122")}
	batchB := []models.JobSpec{existingFilesJob("b1", "abc123"), existingFilesJob("b2", "abc124")}

	if _, _, err := runBatchOpts(t, batchA, srv.URL, opts); err != nil || createCount() != 2 {
		t.Fatalf("batch A: %v, %d create(s), want 2", err, createCount())
	}
	if _, _, err := runBatchOpts(t, batchA, srv.URL, opts); err != nil || createCount() != 2 {
		t.Fatalf("batch A resumed on its own state: %v, %d create(s) in all, want 2", err, createCount())
	}

	before, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewPipeline(&config.Config{TarWorkers: 1, UploadWorkers: 1, JobWorkers: 1}, nil, batchB, opts)
	if err == nil {
		t.Fatal("batch B was accepted on batch A's state file")
	}
	for _, want := range []string{stateFile, "row 1", `"a1"`, `"b1"`, "2 of 2 rows", "pur run or pur submit-existing and --state <a new file>",
		"put the rows back as they were"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q does not say %q", err, want)
		}
	}
	if after, _ := os.ReadFile(stateFile); !bytes.Equal(before, after) {
		t.Errorf("the refused run changed the state file:\n%s", after)
	}
	if got := createCount(); got != 2 {
		t.Errorf("%d create(s) in all, want 2", got)
	}
}

// A saved row without a name says nothing about which row it is, so it is
// not compared.
func TestStateRowWithoutNameIsNotRefused(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "state.csv")
	mgr := state.NewManager(stateFile)
	mgr.InitializeState(1, "", "")
	if err := mgr.Save(); err != nil {
		t.Fatal(err)
	}
	// newPipelineWith fails the test on a refusal.
	newPipelineWith(t, []models.JobSpec{existingFilesJob("b1", "abc123")},
		PipelineOptions{StateFile: stateFile, SkipTarUpload: true})
}
