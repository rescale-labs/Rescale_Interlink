package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/models"
)

// jobs submit adds each tag of the script or job file to the job with its own
// request, after the create and before the submit, on both of its create
// paths. A tag that is not added leaves the submit successful and is named in
// a warning.
func TestJobsSubmitAddsEachTagAfterCreate(t *testing.T) {
	orig := jobMonitorInterval
	jobMonitorInterval = 5 * time.Millisecond
	t.Cleanup(func() { jobMonitorInterval = orig })

	workflows := map[string]func(context.Context, *models.JobRequest, *api.Client) error{
		"submit": func(ctx context.Context, req *models.JobRequest, c *api.Client) error {
			return runSubmitWorkflow(ctx, req, nil, false, 1, c, GetLogger())
		},
		"end-to-end": func(ctx context.Context, req *models.JobRequest, c *api.Client) error {
			return runEndToEndJobWorkflow(ctx, req, nil, false, false, 1, c, GetLogger())
		},
	}
	for name, run := range workflows {
		for _, tagStatus := range []int{http.StatusCreated, http.StatusInternalServerError} {
			t.Run(fmt.Sprintf("%s/tag answer %d", name, tagStatus), func(t *testing.T) {
				var mu sync.Mutex
				var steps []string
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body, _ := io.ReadAll(r.Body)
					mu.Lock()
					defer mu.Unlock()
					switch r.Method + " " + r.URL.Path {
					case "POST /api/v3/jobs/":
						steps = append(steps, "create")
						w.WriteHeader(http.StatusCreated)
						fmt.Fprint(w, `{"id":"BcDeFg"}`)
					case "POST /api/v3/jobs/BcDeFg/tags/":
						steps = append(steps, "tag "+string(body))
						w.WriteHeader(tagStatus)
					case "POST /api/v2/jobs/BcDeFg/submit/":
						steps = append(steps, "submit")
					case "GET /api/v3/jobs/BcDeFg/statuses/":
						fmt.Fprint(w, `{"results":[{"status":"Completed"}]}`)
					default:
						http.NotFound(w, r)
					}
				}))
				t.Cleanup(server.Close)
				client := api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"})

				req := &models.JobRequest{Name: "tagged", Tags: []string{"autodownload", "cfd"}}
				var err error
				out := captureStdout(t, func() { err = run(context.Background(), req, client) })

				if err != nil {
					t.Fatalf("submit returned %v, want success", err)
				}
				mu.Lock()
				defer mu.Unlock()
				want := []string{"create", `tag {"name":"autodownload"}`, `tag {"name":"cfd"}`, "submit"}
				if !reflect.DeepEqual(steps, want) {
					t.Errorf("requests = %q, want %q", steps, want)
				}
				warned := strings.Contains(out, "these tags were not added") &&
					strings.Contains(out, `"autodownload"`) && strings.Contains(out, `"cfd"`)
				if warned != (tagStatus != http.StatusCreated) {
					t.Errorf("tag answer %d printed:\n%s", tagStatus, out)
				}
			})
		}
	}
}
