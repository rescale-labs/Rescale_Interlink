package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/rescale/rescale-int/internal/constants"
	"github.com/rescale/rescale-int/internal/ratelimit"
)

// A job's file listing that reaches the page cap says how many files it had
// listed, and the warning that it is near the cap reaches the user: it went to
// the standard logger, which the CLI discards unless --verbose is set.
func TestListJobFilesCapCountsFilesAndWarnsTheUser(t *testing.T) {
	var mu sync.Mutex
	var notices []string
	ratelimit.SetGlobalNotifyFunc(func(_, message string) {
		mu.Lock()
		defer mu.Unlock()
		notices = append(notices, message)
	})
	defer ratelimit.SetGlobalNotifyFunc(nil)

	// One file a page and a next page always, each page a new link: a server
	// that ignores page_size, in front of a job too large for the cap.
	var pages atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages.Add(1)
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"results":[{"id":"F%d","name":"out.dat"}],"next":"http://%s/api/v2/jobs/JOB1/files/?page=%d"}`, page, r.Host, max(page, 1)+1)
	}))
	defer server.Close()

	files, err := newTestClient(t, server.URL).ListJobFiles(context.Background(), "JOB1")
	if want := "job files listing incomplete after 1000 pages (1000 listed)"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("ListJobFiles returned %v, want %q", err, want)
	}
	if files != nil {
		t.Errorf("got %d files alongside the error; a partial listing must not be returned", len(files))
	}
	if n := pages.Load(); n != constants.MaxPaginationPages {
		t.Errorf("fetched %d pages, want the %d-page cap", n, constants.MaxPaginationPages)
	}
	mu.Lock()
	defer mu.Unlock()
	want := "Warning: job files listing has read 900 of at most 1000 pages (900 listed so far)"
	if len(notices) != 1 || notices[0] != want {
		t.Errorf("notices = %q, want one: %q", notices, want)
	}
}

// The platform's default page is ten for most listings, which costs a request
// for every ten entries and meets the page cap at ten thousand. These listings
// ask for large pages, 200 jobs or 1000 of anything else at a time, on every
// request, keep their filter, and return every entry in order.
func TestListingsAskForLargePages(t *testing.T) {
	const n = 2500
	want := make([]string, n)
	for i := range want {
		want[i] = fmt.Sprintf("E%04d", i)
	}
	for _, tc := range []struct {
		path  string
		query string // sent with every page, beside the page number
		size  int    // the page size in it
		list  func(c *Client) ([]string, error)
	}{
		{"/api/v3/jobs/", "page_size=200", 200, func(c *Client) (ids []string, err error) {
			jobs, err := c.ListJobs(context.Background())
			for _, j := range jobs {
				ids = append(ids, j.ID)
			}
			return ids, err
		}},
		{"/api/v2/jobs/JOB1/runs/1/files/", "page_size=1000", 1000, func(c *Client) (ids []string, err error) {
			files, err := c.GetRunFiles(context.Background(), "JOB1", "1")
			for _, f := range files {
				ids = append(ids, f.ID)
			}
			return ids, err
		}},
		{"/api/v3/coretypes/", "page_size=1000", 1000, func(c *Client) (ids []string, err error) {
			coreTypes, err := c.GetCoreTypes(context.Background(), true)
			for _, ct := range coreTypes {
				ids = append(ids, ct.Code)
			}
			return ids, err
		}},
		{"/api/v3/coretypes/", "isActive=true&page_size=1000", 1000, func(c *Client) (ids []string, err error) {
			coreTypes, err := c.GetCoreTypes(context.Background(), false)
			for _, ct := range coreTypes {
				ids = append(ids, ct.Code)
			}
			return ids, err
		}},
		{"/api/v3/analyses/", "page_size=1000", 1000, func(c *Client) (ids []string, err error) {
			analyses, err := c.GetAnalyses(context.Background())
			for _, a := range analyses {
				ids = append(ids, a.Code)
			}
			return ids, err
		}},
		{"/api/v2/users/me/projects/", "page_size=1000", 1000, func(c *Client) (ids []string, err error) {
			projects, err := c.ListProjects(context.Background())
			for _, p := range projects {
				ids = append(ids, p.ID)
			}
			return ids, err
		}},
	} {
		t.Run(tc.path+"?"+tc.query, func(t *testing.T) {
			var mu sync.Mutex
			var queries []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tc.path {
					http.NotFound(w, r)
					return
				}
				q := r.URL.Query()
				size, page := 10, 1
				if s, err := strconv.Atoi(q.Get("page_size")); err == nil && s > 0 {
					size = min(s, 1000)
				}
				if p, err := strconv.Atoi(q.Get("page")); err == nil && p > 0 {
					page = p
				}
				q.Del("page")
				mu.Lock()
				queries = append(queries, q.Encode())
				mu.Unlock()
				start, end := min((page-1)*size, n), min(page*size, n)
				results := []map[string]string{}
				for _, id := range want[start:end] {
					results = append(results, map[string]string{"id": id, "code": id})
				}
				body := map[string]any{"count": n, "results": results}
				if end < n {
					q.Set("page", strconv.Itoa(page+1))
					body["next"] = "http://" + r.Host + r.URL.Path + "?" + q.Encode()
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(body)
			}))
			defer server.Close()

			got, err := tc.list(newTestClient(t, server.URL))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, want) {
				i := 0
				for i < min(len(got), n) && got[i] == want[i] {
					i++
				}
				t.Errorf("listed %d entries, want all %d in order; they differ from entry %d on", len(got), n, i)
			}
			mu.Lock()
			defer mu.Unlock()
			pages := (n + tc.size - 1) / tc.size
			if !slices.Equal(queries, slices.Repeat([]string{tc.query}, pages)) {
				t.Errorf("made %d requests with %q, want %d with %q", len(queries), slices.Compact(queries), pages, tc.query)
			}
		})
	}
}

// The platform's page count can promise more than the list holds, and a
// listing read every empty page it promised, up to the page cap. Pages are
// numbered over an ordered list, so none can follow an empty one: the listing
// stops there.
func TestListingsStopAtTheFirstEmptyPage(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		page = max(page, 1)
		results := `[]`
		if page == 1 {
			results = `[{"id":"F1","name":"a.dat"},{"id":"F2","name":"b.dat"}]`
		}
		next := "null" // a count of 50,000 promises fifty pages of a thousand
		if page < 50 {
			next = fmt.Sprintf(`"http://%s/api/v2/jobs/JOB1/files/?page=%d&page_size=1000"`, r.Host, page+1)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"count":50000,"next":%s,"results":%s}`, next, results)
	}))
	defer server.Close()

	files, err := newTestClient(t, server.URL).ListJobFiles(context.Background(), "JOB1")
	if err != nil || len(files) != 2 {
		t.Fatalf("ListJobFiles returned %d files and %v, want the two", len(files), err)
	}
	if n := requests.Load(); n != 2 {
		t.Errorf("made %d requests, want 2: the second page was empty", n)
	}
}

// The catalogs and the projects take whatever page size the server serves and
// return every entry once, and a server that names a page a second time gets
// one error instead of a thousand requests.
func TestCatalogListingsFollowTheServersPages(t *testing.T) {
	const n = 25
	for _, tc := range []struct {
		what, path string
		list       func(c *Client) (ids []string, err error)
	}{
		{"core types", "/api/v3/coretypes/", func(c *Client) (ids []string, err error) {
			coreTypes, err := c.GetCoreTypes(context.Background(), false)
			for _, ct := range coreTypes {
				ids = append(ids, ct.Code)
			}
			return ids, err
		}},
		{"analyses", "/api/v3/analyses/", func(c *Client) (ids []string, err error) {
			analyses, err := c.GetAnalyses(context.Background())
			for _, a := range analyses {
				ids = append(ids, a.Code)
			}
			return ids, err
		}},
		{"projects", "/api/v2/users/me/projects/", func(c *Client) (ids []string, err error) {
			projects, err := c.ListProjects(context.Background())
			for _, p := range projects {
				ids = append(ids, p.ID)
			}
			return ids, err
		}},
	} {
		for _, repeats := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/repeated=%v", tc.what, repeats), func(t *testing.T) {
				var requests atomic.Int64
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)
					if r.URL.Path != tc.path {
						http.NotFound(w, r)
						return
					}
					q := r.URL.Query()
					start, _ := strconv.Atoi(q.Get("page"))
					start = (max(start, 1) - 1) * 10
					results := []map[string]string{}
					for i := start; i < min(start+10, n); i++ {
						id := fmt.Sprintf("E%02d", i)
						results = append(results, map[string]string{"id": id, "code": id})
					}
					body := map[string]any{"count": n, "results": results}
					if start+10 < n || repeats {
						q.Set("page", strconv.Itoa(min(start/10+2, 3)))
						body["next"] = "http://" + r.Host + r.URL.Path + "?" + q.Encode()
					}
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(body)
				}))
				defer server.Close()

				got, err := tc.list(newTestClient(t, server.URL))
				if repeats {
					want := tc.what + " listing stopped: the server repeated a page link (25 listed)"
					if err == nil || err.Error() != want || got != nil {
						t.Errorf("listed %d entries with error %v, want none and %q", len(got), err, want)
					}
				} else if err != nil || len(got) != n || !slices.IsSorted(got) || len(slices.Compact(got)) != n {
					t.Errorf("listed %d entries (%v), want each of the %d once, in order", len(got), err, n)
				}
				if made := requests.Load(); made != 3 {
					t.Errorf("made %d requests, want 3", made)
				}
			})
		}
	}
}
