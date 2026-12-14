package pipeline

import (
	"context"
	"errors"
	"fmt"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/util/tar"
)

// overlapUploader refuses a file another upload is still reading, as the real
// uploader's source lock does, and holds each upload until two have started, so
// the two rows' uploads always overlap.
type overlapUploader struct {
	mu       sync.Mutex
	inFlight map[string]bool
	started  int
	both     chan struct{}
}

func (u *overlapUploader) UploadFileSync(_ context.Context, p SyncUploadParams) (*models.CloudFile, error) {
	u.mu.Lock()
	busy := u.inFlight[p.LocalPath]
	u.inFlight[p.LocalPath] = true
	if u.started++; u.started == 2 {
		close(u.both)
	}
	u.mu.Unlock()
	if busy {
		return nil, fmt.Errorf("%s is already being uploaded", p.LocalPath)
	}
	defer func() {
		u.mu.Lock()
		delete(u.inFlight, p.LocalPath)
		u.mu.Unlock()
	}()
	select {
	case <-u.both:
		return &models.CloudFile{ID: "abc123"}, nil
	case <-time.After(10 * time.Second):
		return nil, errors.New("the two uploads never overlapped")
	}
}

// Two rows that run one folder with different commands each build and upload
// their own archive, so both jobs succeed.
func TestTwoRowsOnOneFolderBothSucceed(t *testing.T) {
	var mu sync.Mutex
	created := 0
	srv := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		if isCreate(r) {
			mu.Lock()
			created++
			id := fmt.Sprintf(`{"id":"BcDeFg%d"}`, created)
			mu.Unlock()
			w.WriteHeader(nethttp.StatusCreated)
			_, _ = w.Write([]byte(id))
			return
		}
		w.WriteHeader(nethttp.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	root := namespaceTestRoot(t)
	dir := filepath.Join(root, "case")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "deck.dat"), []byte("deck"), 0o644); err != nil {
		t.Fatal(err)
	}
	coarse, fine := uploadedJobSpec(dir), uploadedJobSpec(dir)
	coarse.JobName, coarse.Command = "coarse", "./run.sh 1"
	fine.JobName, fine.Command = "fine", "./run.sh 2"
	stateFile := filepath.Join(root, "state.csv")

	cfg := &config.Config{TarWorkers: 1, UploadWorkers: 2, JobWorkers: 1, TarCompression: "none"}
	p, err := NewPipeline(cfg, nil, []models.JobSpec{coarse, fine}, PipelineOptions{StateFile: stateFile})
	if err != nil {
		t.Fatal(err)
	}
	p.apiClient = api.NewClientForTest(&config.Config{APIBaseURL: srv.URL, APIKey: "test"})
	p.analysisResolver = &mockAnalysisResolver{}
	p.SetSyncUploader(&overlapUploader{inFlight: map[string]bool{}, both: make(chan struct{})})

	if err := p.Run(context.Background()); err != nil {
		t.Errorf("Run: %v", err)
	}
	first, second := stateOf(t, stateFile, 1), stateOf(t, stateFile, 2)
	for _, st := range []*models.JobState{first, second} {
		if st.UploadStatus != "success" || st.JobID == "" {
			t.Errorf("%s: upload %s, job %q (%s), want uploaded and created", st.JobName, st.UploadStatus, st.JobID, st.ErrorMessage)
		}
	}
	if first.TarPath == second.TarPath {
		t.Errorf("both rows used the archive %s", first.TarPath)
	}
}

// An archive a state file already records as built is used under that name,
// whatever name the row would be given now.
func TestASavedArchivePathIsUsedAsSaved(t *testing.T) {
	root := namespaceTestRoot(t)
	runDir := filepath.Join(root, "Run_1")
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stateFile := filepath.Join(root, "state.csv")
	p := newBatch(t, []models.JobSpec{{JobName: "job_1", Directory: runDir}}, stateFile)
	saved := tar.GenerateTarPath(runDir, p.tempDir, "gzip")
	if err := os.WriteFile(saved, []byte("archive"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := p.stateMgr.InitializeState(1, "job_1", runDir)
	st.TarPath, st.TarStatus = saved, "success"
	if err := p.stateMgr.UpdateState(st); err != nil {
		t.Fatal(err)
	}

	if got := tarBatch(t, p)["job_1"]; got != saved {
		t.Errorf("the tar stage used %s, want the saved %s", got, saved)
	}
}
