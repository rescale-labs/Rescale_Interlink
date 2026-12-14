package pipeline

import (
	"path/filepath"
	"sync"
	"testing"

	"github.com/rescale/rescale-int/internal/models"
)

// A sweep whose only inputs are common files, created and submitted, then
// resumed without --common-input-files: the finished job is left as it is.
// A job not yet created with no inputs is still refused, as
// TestOrdinaryJobWithNoInputsStillFails shows.
func TestResumeWithoutCommonFilesLeavesFinishedJobsAlone(t *testing.T) {
	var mu sync.Mutex
	creates := 0
	srv := answeringServer(&creates, &mu)
	defer srv.Close()

	stateFile := filepath.Join(namespaceTestRoot(t), "sweep.state")
	spec := remoteInputJobSpec()
	spec.InputFiles, spec.SubmitMode = nil, "submit"

	if _, _, err := runBatchOpts(t, []models.JobSpec{spec}, srv.URL,
		PipelineOptions{StateFile: stateFile, CommonInputFiles: []string{"id:abc123"}}); err != nil {
		t.Fatalf("first run: %v", err)
	}
	finished := stateOf(t, stateFile, 1)
	if finished.JobID == "" || finished.SubmitStatus != "success" {
		t.Fatalf("first run left job %q with submit %q, want a submitted job", finished.JobID, finished.SubmitStatus)
	}

	if _, _, err := runBatch(t, []models.JobSpec{spec}, stateFile, srv.URL); err != nil {
		t.Errorf("resume without common files: %v", err)
	}
	if after := stateOf(t, stateFile, 1); after.JobID != finished.JobID || after.SubmitStatus != "success" ||
		after.ErrorMessage != "" {
		t.Errorf("resume left job %q with submit %q (%q), want it as it was", after.JobID, after.SubmitStatus,
			after.ErrorMessage)
	}
	mu.Lock()
	defer mu.Unlock()
	if creates != 1 {
		t.Errorf("%d create(s) in all, want 1", creates)
	}
}
