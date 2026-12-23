package wailsapp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cloud/providers/testsupport"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/core"
	"github.com/rescale/rescale-int/internal/events"
	inthttp "github.com/rescale/rescale-int/internal/http"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/reporting"
)

// A run is refused, or cannot be set up, after the app has started it. The
// status the GUI reads then says failed, with the reason, and never idle, which
// the GUI takes for a completed run. One completion event goes out, one error
// line gives the reason in the Activity log, and there is no error report: the
// user can resolve each of these.
func TestARunThatDoesNotStartIsShownAsFailed(t *testing.T) {
	job := JobSpecDTO{JobName: "job1", AnalysisCode: "user_included", Command: "./run.sh",
		CoreType: "emerald", CoresPerSlot: 1, Slots: 1, WalltimeHours: 1}
	for name, tc := range map[string]struct {
		start func(*testing.T, *App) (string, error)
		want  string
	}{
		"single job, a connection setting changed during its upload": {
			start: func(t *testing.T, a *App) (string, error) {
				input := t.TempDir()
				writeScanFile(t, input, "model.inp")
				a.engine.TransferService().SetAPIClient(platformForOneUpload(t, func() {
					settings := a.GetConfig()
					settings.NoProxy = "intranet.example.com"
					if err := a.UpdateConfig(settings); err != nil {
						t.Errorf("UpdateConfig: %v", err)
					}
					for end := time.Now().Add(10 * time.Second); a.engine.API().GetConfig().NoProxy == "" && time.Now().Before(end); {
						time.Sleep(time.Millisecond) // the client for it is built in the background
					}
				}))
				return a.StartSingleJob(SingleJobInputDTO{InputMode: "localFiles", LocalFiles: []string{filepath.Join(input, "model.inp")}, Job: job})
			},
			want: "the connection settings were changed after this run was checked: start it again",
		},
		"PUR run, an upload folder that cannot be resolved": {
			start: func(_ *testing.T, a *App) (string, error) {
				return a.StartBulkRunWithOptions([]JobSpecDTO{job}, PURRunOptionsDTO{UploadFolderParent: "FAKE", UploadFolder: "../runs"})
			},
			want: `failed to resolve upload folder: invalid folder path "../runs"`,
		},
		"single job, an input folder that cannot be read in full": {
			start: func(t *testing.T, a *App) (string, error) {
				if runtime.GOOS == "windows" {
					t.Skip("a mode does not keep a folder from being read on Windows")
				}
				input := t.TempDir()
				locked := filepath.Join(input, "locked")
				writeScanFile(t, input, "model.inp")
				if err := os.Mkdir(locked, 0); err != nil {
					t.Fatal(err)
				}
				if _, err := os.ReadDir(locked); err == nil {
					t.Skip("this user reads every folder")
				}
				a.engine.TransferService().SetAPIClient(platformForOneUpload(t, func() { t.Error("a file was uploaded") }))
				return a.StartSingleJob(SingleJobInputDTO{InputMode: "localFiles", LocalFiles: []string{input}, Job: job})
			},
			want: "/locked (permission denied), so a job would run without the files in there",
		},
	} {
		t.Run(name, func(t *testing.T) {
			setIsolatedUserConfigEnv(t)
			// The engine's own client goes to a proxy on a closed local port:
			// nothing leaves the machine.
			cfg, err := config.LoadConfigCSV("")
			if err != nil {
				t.Fatal(err)
			}
			cfg.APIKey, cfg.ProxyMode, cfg.ProxyHost, cfg.ProxyPort = "test-key", "basic", "127.0.0.1", 9
			eng, err := core.NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			a := &App{engine: eng, reporter: reporting.NewReporter(eng.Events())}
			ended, reports := eng.Events().Subscribe(events.EventComplete), eng.Events().Subscribe(events.EventReportableError)
			logs := eng.Events().Subscribe(events.EventLog)

			if _, err := tc.start(t, a); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(30 * time.Second); eng.IsRunActive(); time.Sleep(5 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the run did not end")
				}
			}
			if status := a.GetRunStatus(); status.State != "failed" || status.FailedJobs != 1 || !strings.Contains(status.Error, tc.want) {
				t.Errorf("the run reads as %+v, want it failed with %q", status, tc.want)
			}
			if rows := a.GetJobRows(); len(rows) != 1 || rows[0].SubmitStatus != "failed" || !strings.Contains(rows[0].Error, tc.want) {
				t.Errorf("the run's rows are %+v, want one, failed with %q", rows, tc.want)
			}
			if len(ended) != 1 || (<-ended).(*events.CompleteEvent).FailedJobs != 1 {
				t.Errorf("want one completion event, with one failed job")
			}
			var errorLines []string
			for len(logs) > 0 {
				if e := (<-logs).(*events.LogEvent); e.Level == events.ErrorLevel {
					errorLines = append(errorLines, e.Message)
				}
			}
			if len(errorLines) != 1 || !strings.Contains(errorLines[0], tc.want) {
				t.Errorf("the Activity log's error lines are %q, want one with %q", errorLines, tc.want)
			}
			if len(reports) != 0 {
				t.Errorf("the run offered an error report on %q", (<-reports).(*events.ReportableErrorEvent).ErrorMessage)
			}
		})
	}
}

// A cancel while a single job's files upload is the user's own: the Activity log
// says that the job was not submitted, and has no error line.
func TestACancelledSingleJobLogsNoError(t *testing.T) {
	setIsolatedUserConfigEnv(t)
	a, eng := appWithEngine(t)
	eng.EndRun()
	input := t.TempDir()
	writeScanFile(t, input, "model.inp")
	eng.TransferService().SetAPIClient(platformForOneUpload(t, func() { _ = a.CancelRun() }))
	logs := eng.Events().Subscribe(events.EventLog)
	if _, err := a.StartSingleJob(SingleJobInputDTO{InputMode: "localFiles", LocalFiles: []string{input}, Job: JobSpecDTO{JobName: "job1"}}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); eng.IsRunActive(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the run did not end")
		}
	}
	said := false
	for len(logs) > 0 {
		e := (<-logs).(*events.LogEvent)
		said = said || strings.HasPrefix(e.Message, "Job job1 was not submitted: ")
		if e.Level == events.ErrorLevel {
			t.Errorf("the Activity log has the error %q after a cancel", e.Message)
		}
	}
	if !said {
		t.Error("the Activity log does not say that the job was not submitted")
	}
}

// platformForOneUpload returns a client for a platform on this machine that
// takes the upload of one small file, and calls during while its bytes arrive.
func platformForOneUpload(t *testing.T, during func()) *api.Client {
	t.Helper()
	storage := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch {
		case r.Method == http.MethodPut:
			during()
			w.Header().Set("ETag", `"FAKE"`)
		case r.URL.Query().Has("uploads"):
			_, _ = io.WriteString(w, `<InitiateMultipartUploadResult><Bucket>bucket</Bucket><Key>FAKE</Key><UploadId>FAKE</UploadId></InitiateMultipartUploadResult>`)
		default:
			_, _ = io.WriteString(w, `<CompleteMultipartUploadResult><Bucket>bucket</Bucket><Key>FAKE</Key><ETag>"FAKE"</ETag></CompleteMultipartUploadResult>`)
		}
	}))
	t.Cleanup(storage.Close)
	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body any = map[string]string{"id": "FAKE", "myLibrary": "FAKE"}
		switch r.URL.Path {
		case "/api/v3/users/me/":
			body = models.UserProfile{Email: "user@example.com", DefaultStorage: models.StorageInfo{ID: "FAKE", StorageType: "S3Storage",
				ConnectionSettings: models.ConnectionSettings{Region: "us-east-1", Container: "bucket", PathBase: "base"}}}
		case "/api/v3/credentials/":
			body = models.S3Credentials{StorageType: "S3Storage", AccessKeyID: "FAKEKEY", SecretKey: "FAKESECRET", SessionToken: "FAKETOKEN"}
		case "/api/v3/files/":
			w.WriteHeader(http.StatusCreated)
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(platform.Close)

	// Storage clients are shared by all callers with the same proxy settings.
	// These settings are this function's alone, so nothing else uses the client.
	cfg := &config.Config{APIBaseURL: platform.URL, APIKey: "test-key", ProxyMode: "no-proxy", NoProxy: t.Name()}
	client, err := inthttp.CreateOptimizedClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	client.Transport = testsupport.RedirectingHTTPClient(storage.Listener.Addr().String()).Transport
	t.Cleanup(client.CloseIdleConnections)
	return api.NewClientForTest(cfg)
}
