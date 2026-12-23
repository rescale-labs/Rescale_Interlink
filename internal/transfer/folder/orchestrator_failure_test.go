package folder

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/config"
)

// walkDirChannelBuffer mirrors the directory channel localfs.WalkStream
// allocates. The tree below has to outgrow it: the hang only appears once the
// walker has more directories to hand over than the buffer will hold.
const walkDirChannelBuffer = 1000

// TestRunOrchestrator_FolderCreationFailureTerminates covers F13. Folder
// creation stops consuming directories on its first failure. Nothing else reads
// that channel, so the walker filled its buffer and blocked — and a blocked
// walker never closes the file channel the orchestrator is waiting on, so the
// upload never finished and never failed.
func TestRunOrchestrator_FolderCreationFailureTerminates(t *testing.T) {
	root := t.TempDir()

	// More directories than the walker can hold, so it is still producing when
	// folder creation gives up.
	for i := 0; i < walkDirChannelBuffer*3; i++ {
		if err := os.Mkdir(filepath.Join(root, fmt.Sprintf("dir-%04d", i)), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}
	writeFiles(t, root, 1, 2, 3)

	// Every folder call fails, which is what stops the creator consuming.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"detail":"folder service unavailable"}`, http.StatusInternalServerError)
	}))
	defer server.Close()

	cfg := orchConfig(root)
	cfg.APIClient = api.NewClientForTest(&config.Config{
		APIBaseURL: server.URL,
		APIKey:     "test-key",
		ProxyMode:  "no-proxy",
	})

	done := make(chan *OrchestratorResult, 1)
	outputCh := make(chan testItem, 16)
	dispatchDone, result := RunOrchestrator(context.Background(), cfg, OrchestratorCallbacks[testItem]{
		BuildItem:          buildTestItem,
		OnOrchestratorDone: func(r *OrchestratorResult) { done <- r },
	}, outputCh)

	go drainItems(outputCh)

	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the orchestrator never finished after folder creation failed")
	}
	awaitClose(t, dispatchDone, "dispatch")

	if result.FolderError == nil {
		t.Error("the folder-creation failure was not reported")
	}
	if result.Cancelled {
		t.Error("a failed upload was reported as cancelled by the caller")
	}
}

// lateCancelContext is cancelled just after the orchestrator first asks whether
// it is, once its merge loop has ended.
type lateCancelContext struct {
	context.Context
	asked atomic.Int64
}

func (c *lateCancelContext) Err() error {
	pc, _, _, _ := runtime.Caller(1)
	if strings.Contains(runtime.FuncForPC(pc).Name(), "RunOrchestrator") && c.asked.Add(1) > 1 {
		return context.Canceled
	}
	return nil
}

// TestRunOrchestrator_LateCancelHidesNoFailure: wherever the cancel lands, a run
// that missed files says so, by its error or by reporting the cancel. The CLI
// takes a result with neither for a complete upload.
func TestRunOrchestrator_LateCancelHidesNoFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"detail":"refused"}`, http.StatusBadRequest)
	}))
	defer server.Close()

	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	cfg := orchConfig(root)
	cfg.APIClient = api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test-key", ProxyMode: "no-proxy"})

	orchDone := make(chan struct{})
	outputCh := make(chan testItem, 16)
	_, result := RunOrchestrator(&lateCancelContext{Context: context.Background()}, cfg, OrchestratorCallbacks[testItem]{
		BuildItem:          buildTestItem,
		OnOrchestratorDone: func(*OrchestratorResult) { close(orchDone) },
	}, outputCh)
	awaitClose(t, orchDone, "OnOrchestratorDone")
	drainItems(outputCh)
	if result.FolderError == nil && !result.Cancelled {
		t.Error("the refused folder is lost: the result reads as a complete upload")
	}
}

// TestRunOrchestrator_CancelKeepsTheFolderCount cancels while the second remote
// folder is being created. The first one exists and is counted. Its contents
// cannot be listed, which a caller without a logger must survive.
func TestRunOrchestrator_CancelKeepsTheFolderCount(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a", "b"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var creations atomic.Int32
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method != http.MethodPost && strings.Contains(r.URL.Path, "/root-id/"):
			fmt.Fprint(w, `{"count":0,"results":[]}`)
		case r.Method != http.MethodPost:
			http.Error(w, `{"detail":"refused"}`, http.StatusBadRequest)
		case creations.Add(1) == 1:
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":"first"}`)
		default:
			cancel()
			<-release
		}
	}))
	defer server.Close()
	defer close(release) // before server.Close, which waits for the handler

	cfg := orchConfig(root)
	cfg.FolderConcurrency = 1
	cfg.APIClient = api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test-key", ProxyMode: "no-proxy"})
	orchDone := make(chan struct{})
	outputCh := make(chan testItem, 16)
	_, result := RunOrchestrator(ctx, cfg, OrchestratorCallbacks[testItem]{
		BuildItem:          buildTestItem,
		OnOrchestratorDone: func(*OrchestratorResult) { close(orchDone) },
	}, outputCh)
	awaitClose(t, orchDone, "OnOrchestratorDone")
	drainItems(outputCh)
	if !result.Cancelled || result.FoldersCreated != 1 {
		t.Errorf("cancelled %v with %d folders created, want true and 1", result.Cancelled, result.FoldersCreated)
	}
}

// pollCountingContext counts how often it is polled. A select that lists
// ctx.Done() among its cases calls it once each time it runs.
type pollCountingContext struct {
	context.Context
	polls atomic.Int64
}

func (c *pollCountingContext) Done() <-chan struct{} {
	c.polls.Add(1)
	return c.Context.Done()
}

// TestRunOrchestrator_WaitsIdleForFolders holds the last remote folder back
// long after the local scan has ended, as a throttled platform does. The merge
// loop has nothing to do until that folder arrives, so it must block there and
// not go round on the file channel, which is closed by then.
func TestRunOrchestrator_WaitsIdleForFolders(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeFiles(t, filepath.Join(root, "sub"), 1)

	asked := make(chan struct{})
	answer := make(chan struct{})
	var askedOnce, answerOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		askedOnce.Do(func() { close(asked) })
		<-answer
		http.Error(w, `{"detail":"folder service unavailable"}`, http.StatusBadRequest)
	}))
	defer server.Close()
	release := func() { answerOnce.Do(func() { close(answer) }) }
	defer release() // before server.Close, which waits for the handler

	cfg := orchConfig(root)
	cfg.APIClient = api.NewClientForTest(&config.Config{
		APIBaseURL: server.URL,
		APIKey:     "test-key",
		ProxyMode:  "no-proxy",
	})

	ctx := &pollCountingContext{Context: context.Background()}
	orchDone := make(chan struct{})
	outputCh := make(chan testItem, 16)
	dispatchDone, _ := RunOrchestrator(ctx, cfg, OrchestratorCallbacks[testItem]{
		BuildItem:          buildTestItem,
		OnOrchestratorDone: func(*OrchestratorResult) { close(orchDone) },
	}, outputCh)
	awaitClose(t, asked, "the first folder request")

	// Setting up and waiting take about ten polls, however slow the machine is.
	// A loop that goes round passes the limit within milliseconds.
	const idleLimit = 5000
	for deadline := time.Now().Add(500 * time.Millisecond); time.Now().Before(deadline); {
		if polls := ctx.polls.Load(); polls > idleLimit {
			t.Errorf("the merge loop is spinning: %d polls while one folder was being created", polls)
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	release()
	awaitClose(t, orchDone, "OnOrchestratorDone")
	awaitClose(t, dispatchDone, "dispatchDone")
	drainItems(outputCh)
}
