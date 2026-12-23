package core

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/events"
	"github.com/rescale/rescale-int/internal/models"
)

// newLocalEngine returns an engine whose settings and client go to the server
// at url. The client it was built with goes to a proxy on a closed local port:
// nothing leaves the machine.
func newLocalEngine(t *testing.T, url string) *Engine {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	cfg, _ := config.LoadConfigCSV("")
	cfg.APIKey, cfg.ProxyMode, cfg.ProxyHost, cfg.ProxyPort = "first-account", "basic", "127.0.0.1", 9
	engine, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	engine.ChangeConfig(func(cfg *config.Config) { cfg.APIBaseURL = url })
	engine.useAPIClient(api.NewClientForTest(engine.GetConfig())) // which uses no proxy
	return engine
}

// changeKey gives the engine another key and the client for it, as a refresh would.
func changeKey(engine *Engine) {
	engine.ChangeConfig(func(cfg *config.Config) { cfg.APIKey = "second-account" })
	engine.useAPIClient(api.NewClientForTest(engine.GetConfig()))
}

// The GUI reads a finished run with no failed job as completed. A run that is
// refused, or that cannot be set up, ends with every job failed and the reason
// on it, one completion event that counts them and one line in the Activity
// log. What stopped it is the user's to resolve: no error report.
func TestARunThatCannotBeSetUpEndsAsFailed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"detail":"refused"}`, http.StatusBadRequest)
	}))
	defer server.Close()
	common := filepath.Join(t.TempDir(), "common.dat")
	if err := os.WriteFile(common, []byte("shared"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		opts   RunOptions
		before func(*Engine)
		want   string
	}{
		"settings changed since the run was checked": {before: changeKey, want: "the connection settings were changed after this run was checked: start it again"},
		"upload folder the platform refuses":         {opts: RunOptions{UploadFolder: "runs"}, want: "failed to resolve upload folder: "},
		"upload folder that is no path":              {opts: RunOptions{UploadFolderParent: "parent", UploadFolder: "../runs"}, want: `invalid folder path "../runs"`},
		"common input file that does not upload":     {opts: RunOptions{CommonInputFiles: []string{common}}, want: "failed to upload shared file"},
	} {
		for _, rows := range []bool{true, false} { // a single job's run starts without its row
			t.Run(fmt.Sprintf("%s, rows %v", name, rows), func(t *testing.T) {
				engine := newLocalEngine(t, server.URL)
				job := models.JobSpec{JobName: "job1", Command: "run", CoreType: "emerald", CoresPerSlot: 1, Slots: 1, ExtraInputFileIDs: "file1"}
				second := job
				second.JobName = "job2"
				jobs := []models.JobSpec{job, second}
				if err := engine.StartRun("run", filepath.Join(t.TempDir(), "state.csv"), len(jobs)); err != nil {
					t.Fatal(err)
				}
				for i := range jobs {
					if rows {
						engine.GetState().InitializeState(i+1, jobs[i].JobName, "")
					}
				}
				tc.opts.Config = engine.GetConfig()
				if tc.before != nil {
					tc.before(engine)
				}
				var ended, reports, changes, logs = engine.Events().Subscribe(events.EventComplete), engine.Events().Subscribe(events.EventReportableError),
					engine.Events().Subscribe(events.EventStateChange), engine.Events().Subscribe(events.EventLog)

				if err := engine.RunFromSpecsWithOptions(context.Background(), jobs, "", tc.opts); err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Errorf("the run returned %v, want %q", err, tc.want)
				}

				states := engine.GetState().GetAllStates()
				if len(states) != len(jobs) {
					t.Fatalf("the run has %d job(s), want %d", len(states), len(jobs))
				}
				for i, st := range states {
					if st.JobName != jobs[i].JobName || st.SubmitStatus != "failed" || !strings.Contains(st.ErrorMessage, tc.want) {
						t.Errorf("job %d is %q, submit status %q, error %q; want it failed with %q", i, st.JobName, st.SubmitStatus, st.ErrorMessage, tc.want)
					}
				}
				if len(changes) != len(jobs) {
					t.Errorf("%d job(s) reported as failed, want %d", len(changes), len(jobs))
				}
				if len(ended) != 1 {
					t.Errorf("%d completion events, want 1", len(ended))
				} else if e := (<-ended).(*events.CompleteEvent); e.TotalJobs != len(jobs) || e.FailedJobs != len(jobs) {
					t.Errorf("the completion event counts %d job(s), %d failed; want %d of each", e.TotalJobs, e.FailedJobs, len(jobs))
				}
				errorLines := 0
				for len(logs) > 0 {
					if e := (<-logs).(*events.LogEvent); e.Level == events.ErrorLevel && strings.Contains(e.Message, tc.want) {
						errorLines++
					}
				}
				if errorLines != 1 {
					t.Errorf("%d error lines in the Activity log give the reason, want 1", errorLines)
				}
				if len(reports) != 0 {
					t.Errorf("the run offered an error report on %q", (<-reports).(*events.ReportableErrorEvent).ErrorMessage)
				}
			})
		}
	}
}

// The state file is written once for all the jobs of a refused run. Each write
// holds every job, so one for each would take over a minute for 3,000. Here none
// can be written, and the Activity log has a line for each attempt.
func TestARefusedRunSavesItsJobsOnce(t *testing.T) {
	engine := newLocalEngine(t, "http://127.0.0.1:9")
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := engine.StartRun("run", filepath.Join(file, "state.csv"), 3); err != nil {
		t.Fatal(err)
	}
	logs := engine.Events().Subscribe(events.EventLog)
	jobs := []models.JobSpec{{JobName: "job1"}, {JobName: "job2"}, {JobName: "job3"}}
	_ = engine.RunFromSpecsWithOptions(context.Background(), jobs, "", RunOptions{UploadFolderParent: "parent", UploadFolder: "../runs"})
	saves := 0
	for len(logs) > 0 {
		if strings.HasPrefix((<-logs).(*events.LogEvent).Message, "Failed to save the run's state: ") {
			saves++
		}
	}
	if _, _, failed, _, _ := engine.GetRunStats(); saves != 1 || failed != 3 {
		t.Errorf("%d attempts to save the state and %d failed jobs, want 1 and 3", saves, failed)
	}
}

// A run belongs to one account. When the key changes while the upload folder is
// looked up, the jobs still go to the account the folder is in.
func TestARunKeepsTheClientItWasCheckedWith(t *testing.T) {
	var engine *Engine
	var mu sync.Mutex
	var keys []string
	created := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if key := r.Header.Get("Authorization"); !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/folders/parent/contents/"):
			changeKey(engine)
			_, _ = io.WriteString(w, `{"results":[{"type":"folder","item":{"id":"RUNS","name":"runs"}}]}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/jobs/"):
			created = true
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"id":"JOB1","name":"job1"}`)
		default:
			_, _ = io.WriteString(w, `{"results":[]}`)
		}
	}))
	defer server.Close()
	engine = newLocalEngine(t, server.URL)
	job := models.JobSpec{JobName: "job1", Command: "run", CoreType: "emerald", CoresPerSlot: 1, Slots: 1, ExtraInputFileIDs: "file1"}
	if err := engine.RunFromSpecsWithOptions(context.Background(), []models.JobSpec{job}, "",
		RunOptions{UploadFolderParent: "parent", UploadFolder: "runs"}); err != nil {
		t.Fatal(err)
	}
	if !created || !slices.Equal(keys, []string{"Token first-account"}) {
		t.Errorf("job created: %v, requests with %q; want it created, all with the first account's key", created, keys)
	}
}
