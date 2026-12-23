package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/rescale/rescale-int/internal/models"
)

func TestCreateJob_AppendsHintForInteractiveFlagError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"jobanalyses":[{"command":["the 'interactive' flag must be present"]}]}`))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	_, err := client.CreateJob(context.Background(), models.JobRequest{Name: "t"})
	if err == nil {
		t.Fatal("CreateJob() should return error on 400")
	}
	if !strings.Contains(err.Error(), "interactive' flag must be present") {
		t.Errorf("error should preserve original body, got %q", err.Error())
	}
	if !strings.Contains(err.Error(), "Hint:") {
		t.Errorf("error should append actionable hint, got %q", err.Error())
	}
}

func TestCreateJob_NoHintForGenericError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"name":["This field is required."]}`))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	_, err := client.CreateJob(context.Background(), models.JobRequest{Name: "t"})
	if err == nil {
		t.Fatal("CreateJob() should return error on 400")
	}
	if strings.Contains(err.Error(), "Hint:") {
		t.Errorf("generic error should not append interactive hint, got %q", err.Error())
	}
}

// TestListJobsPage verifies deep pages are addressed by page number in a
// single request. The live jobs endpoint honors page/page_size and ignores
// limit/offset, so page-number addressing is the only correct windowing.
func TestListJobsPage(t *testing.T) {
	makeJobs := func(start, n int) []models.JobResponse {
		jobs := make([]models.JobResponse, n)
		for i := range jobs {
			jobs[i] = models.JobResponse{ID: "job-" + strconv.Itoa(start+i)}
		}
		return jobs
	}

	t.Run("requests exactly one page with more remaining", func(t *testing.T) {
		var gotQueries []string
		var server *httptest.Server
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v3/jobs/" {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			gotQueries = append(gotQueries, r.URL.RawQuery)
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]interface{}{
				"next":    server.URL + "/api/v3/jobs/?ordering=-dateInserted&page=4&page_size=50",
				"results": makeJobs(100, 50),
			})
		}))
		defer server.Close()

		client := newTestClient(t, server.URL)
		jobs, hasMore, err := client.ListJobsPage(context.Background(), 3, 50)
		if err != nil {
			t.Fatalf("ListJobsPage() error = %v", err)
		}
		if len(jobs) != 50 || !hasMore {
			t.Errorf("got %d jobs, hasMore=%v; want 50, true", len(jobs), hasMore)
		}
		if len(gotQueries) != 1 {
			t.Fatalf("server saw %d requests, want 1: %v", len(gotQueries), gotQueries)
		}
		for _, want := range []string{"page=3", "page_size=50", "ordering=-dateInserted"} {
			if !strings.Contains(gotQueries[0], want) {
				t.Errorf("request query %q missing %q", gotQueries[0], want)
			}
		}
	})

	t.Run("last page reports no more", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]interface{}{
				"next":    nil,
				"results": makeJobs(150, 12),
			})
		}))
		defer server.Close()

		client := newTestClient(t, server.URL)
		jobs, hasMore, err := client.ListJobsPage(context.Background(), 4, 50)
		if err != nil {
			t.Fatalf("ListJobsPage() error = %v", err)
		}
		if len(jobs) != 12 || hasMore {
			t.Errorf("got %d jobs, hasMore=%v; want 12, false", len(jobs), hasMore)
		}
	})
}
