package compat

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/config"
)

// sync ends the same way however it waits for the job: with an error, which is
// exit 33, when the job completed and its files could not be downloaded, and
// without one when they could.
func TestSyncFailsWhenTheLastDownloadPassDoes(t *testing.T) {
	const refused = `{"id": "F1", "name": "a\tb"}` // a name no download may use
	for files, want := range map[string]string{refused: `"a\tb"`, "": ""} {
		mux := http.NewServeMux()
		for path, body := range map[string]string{
			"/api/v3/jobs/JOB1/":          `{"id": "JOB1", "dateInserted": "2026-01-01T00:00:00Z"}`,
			"/api/v3/jobs/JOB2/statuses/": `{"results": [{"status": "Completed"}]}`,
			"/api/v3/jobs/":               `{"results": [{"id": "JOB2", "dateInserted": "2026-01-02T00:00:00Z"}]}`,
			"/api/v2/jobs/JOB2/files/":    `{"results": [` + files + `]}`,
			"/":                           `{}`,
		} {
			mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			})
		}
		server := httptest.NewServer(mux)
		defer server.Close()

		for name, args := range map[string][]string{
			"sync":              {"-j", "JOB2"},
			"sync -d":           {"-j", "JOB2", "-d", "30"},
			"sync -n":           {"-n", "JOB1"},
			"sync -n and an -d": {"-n", "JOB1", "-d", "30"},
		} {
			cmd, cc := NewCompatRootCmd()
			cc.apiClient = api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"})
			cmd.SetArgs(append([]string{"-q", "sync", "-o", t.TempDir()}, args...))
			err := cmd.Execute()
			if (err != nil) != (want != "") || err != nil && !strings.Contains(err.Error(), want) {
				t.Errorf("%s, job files [%s]: %v, want an error naming %q", name, files, err, want)
			}
		}
	}
}

// Both forms of sync download only what the file filters let through.
func TestSyncFiltersFiles(t *testing.T) {
	mux := http.NewServeMux()
	for path, body := range map[string]string{
		"/api/v3/jobs/JOB1/":          `{"id": "JOB1", "dateInserted": "2026-01-01T00:00:00Z"}`,
		"/api/v3/jobs/JOB2/statuses/": `{"results": [{"status": "Completed"}]}`,
		"/api/v3/jobs/":               `{"results": [{"id": "JOB2", "dateInserted": "2026-01-02T00:00:00Z"}]}`,
		"/api/v2/jobs/JOB2/files/":    `{"results": [{"id": "F1", "name": "a\tb"}]}`, // a name no download may use
		"/":                           `{}`,
	} {
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
		})
	}
	server := httptest.NewServer(mux)
	defer server.Close()

	for _, job := range [][]string{{"-j", "JOB2"}, {"-n", "JOB1"}} {
		for _, filter := range [][]string{{"-f", "*.dat"}, {"--exclude", "a"}, {"-s", "results"}} {
			cmd, cc := NewCompatRootCmd()
			cc.apiClient = api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"})
			args := append(append([]string{"-q", "sync", "-o", t.TempDir()}, job...), filter...)
			cmd.SetArgs(args)
			if err := cmd.Execute(); err != nil {
				t.Errorf("%v: %v, want the file left out", args, err)
			}
		}
	}
}
