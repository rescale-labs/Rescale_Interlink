package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	nethttp "net/http"
	neturl "net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rescale/rescale-int/internal/constants"
	"github.com/rescale/rescale-int/internal/models"
)

// ErrJobMayExist marks a job creation whose outcome the client cannot know: the
// request reached the platform, or may have, and the connection failed before
// the answer came back. There is no idempotency key to make a second attempt
// safe and no name to look the job up by that the platform enforces as unique,
// so the caller is told to check rather than handed a silent duplicate.
var ErrJobMayExist = errors.New("job may have been created")

func (c *Client) CreateJob(ctx context.Context, jobReq models.JobRequest) (*models.JobResponse, error) {
	jobReq.NormalizeAutomations() // Ensure environmentVariables is always present
	live := ctx.Err() == nil
	ctx = withConnectionRecord(ctx)
	resp, err := c.doRequest(ctx, "POST", "/api/v3/jobs/", jobReq)
	if err != nil {
		if isAmbiguousDelivery(live, err) && !neverConnected(ctx) {
			ended := "the connection failed before it answered"
			if ctx.Err() != nil {
				// The caller walked away mid-flight. The platform still had the
				// request, and may have created the job anyway.
				ended = "the call ended before it answered"
			}
			return nil, fmt.Errorf("%w: %q — the request reached the platform but %s; "+
				"check for a job named %q before creating it again: %w",
				ErrJobMayExist, jobReq.Name, ended, jobReq.Name, err)
		}
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != nethttp.StatusCreated && resp.StatusCode != nethttp.StatusOK {
		body := readResponseBody(resp.Body)
		bodyLower := strings.ToLower(body)
		if strings.Contains(bodyLower, "interactive") && strings.Contains(bodyLower, "flag must be present") {
			return nil, fmt.Errorf("create job failed: status %d: %s\n\n"+
				"Hint: this analysis requires the 'interactive' keyword at the end of its "+
				"command (e.g. \"abaqus job=... double=both interactive\"). Add it to the "+
				"command and resubmit. The Rescale platform lists each analysis's example commands.",
				resp.StatusCode, body)
		}
		return nil, fmt.Errorf("create job failed: status %d: %s", resp.StatusCode, body)
	}

	var job models.JobResponse
	if err := json.NewDecoder(resp.Body).Decode(&job); err != nil {
		// The platform answered 2xx, so the job exists; the answer naming it did
		// not survive. Nothing identifies it to look it up by, so the caller checks.
		return nil, fmt.Errorf("%w: %q — the platform accepted the job but its response "+
			"could not be read; check for a job named %q before creating it again: %v",
			ErrJobMayExist, jobReq.Name, jobReq.Name, err)
	}

	return &job, nil
}

func (c *Client) SubmitJob(ctx context.Context, jobID string) error {
	path := fmt.Sprintf("/api/v2/jobs/%s/submit/", jobID)

	resp, err := c.doRequest(ctx, "POST", path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != nethttp.StatusOK && resp.StatusCode != nethttp.StatusCreated {
		body := readResponseBody(resp.Body)
		return fmt.Errorf("submit job failed: status %d: %s", resp.StatusCode, body)
	}

	return nil
}

func (c *Client) GetJob(ctx context.Context, jobID string) (*models.JobResponse, error) {
	path := fmt.Sprintf("/api/v3/jobs/%s/", jobID)

	resp, err := c.doRequest(ctx, "GET", path, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != nethttp.StatusOK {
		body := readResponseBody(resp.Body)
		return nil, fmt.Errorf("get job failed: status %d: %s", resp.StatusCode, body)
	}

	var job models.JobResponse
	if err := json.NewDecoder(resp.Body).Decode(&job); err != nil {
		return nil, fmt.Errorf("failed to decode job response: %w", err)
	}

	return &job, nil
}

// ListJobs lists all of the user's jobs, 200 a page, the size the workspace
// listing asks for: a page of 1000 jobs has not been timed against server and
// proxy timeouts, and at 200 a history of 20,000 jobs still takes 100 requests.
func (c *Client) ListJobs(ctx context.Context) ([]models.JobResponse, error) {
	return listAll[models.JobResponse](ctx, c, "jobs", "/api/v3/jobs/", 200)
}

// ListJobsPage fetches exactly one page of jobs ordered by newest first, and
// reports whether more pages exist. The jobs endpoint uses page-number
// pagination: page and page_size are honored, while limit/offset are accepted
// but ignored (verified against the live API), so deep pages must be addressed
// by page number — an offset-style request silently returns page one again.
func (c *Client) ListJobsPage(ctx context.Context, page, pageSize int) ([]models.JobResponse, bool, error) {
	url := fmt.Sprintf("/api/v3/jobs/?ordering=-dateInserted&page=%d&page_size=%d", page, pageSize)
	resp, err := c.doRequest(ctx, "GET", url, nil)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != nethttp.StatusOK {
		body := readResponseBody(resp.Body)
		return nil, false, fmt.Errorf("list jobs page failed: status %d: %s", resp.StatusCode, body)
	}

	var result struct {
		Next    *string              `json:"next"`
		Results []models.JobResponse `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, false, fmt.Errorf("failed to decode jobs response: %w", err)
	}

	hasMore := result.Next != nil && *result.Next != ""
	return result.Results, hasMore, nil
}

// ListJobsWithCutoff lists jobs ordered by dateInserted (newest first) and stops
// when hitting jobs older than the cutoff. This is more efficient for daemon scans
// that only care about recent jobs within a lookback window.
func (c *Client) ListJobsWithCutoff(ctx context.Context, cutoff time.Time) ([]models.JobResponse, error) {
	log.Printf("Daemon scan: Fetching jobs (cutoff: %s)", cutoff.Format("2006-01-02"))
	// Order by dateInserted descending (newest first) for early termination
	return c.listJobsSince(ctx, "/api/v3/jobs/?ordering=-dateInserted", cutoff, 0)
}

// workspaceJobsPageSize is how many jobs a page of a workspace listing asks
// for: few requests for thousands of jobs, while the page the listing stops on,
// the first all older than the cutoff, brings few jobs back for nothing.
const workspaceJobsPageSize = 200

// listJobsSince pages through a jobs listing ordered newest first, stopping at
// the first page whose jobs all predate the cutoff. A pageSize above zero is
// asked for on every page, since the server's next link is not relied on to
// keep it.
func (c *Client) listJobsSince(ctx context.Context, nextURL string, cutoff time.Time, pageSize int) ([]models.JobResponse, error) {
	var allJobs []models.JobResponse
	pageCount := 0

	for nextURL != "" {
		pageCount++
		if pageCount > constants.MaxPaginationPages {
			return nil, fmt.Errorf("jobs listing incomplete after %d pages", constants.MaxPaginationPages)
		}
		if u, err := neturl.Parse(nextURL); err == nil && pageSize > 0 {
			q := u.Query()
			q.Set("page_size", strconv.Itoa(pageSize))
			u.RawQuery = q.Encode()
			nextURL = u.RequestURI()
		}

		resp, err := c.doRequest(ctx, "GET", nextURL, nil)
		if err != nil {
			return nil, err
		}

		if resp.StatusCode != nethttp.StatusOK {
			body := readResponseBody(resp.Body)
			resp.Body.Close()
			return nil, fmt.Errorf("list jobs failed: status %d: %s", resp.StatusCode, body)
		}

		var result struct {
			Next    *string              `json:"next"`
			Results []models.JobResponse `json:"results"`
		}

		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("failed to decode jobs response: %w", err)
		}
		resp.Body.Close()

		// Check if we should stop early (all jobs on this page are older than cutoff)
		// Safety: We only stop if ALL remaining jobs on this page are older than cutoff
		// This ensures we don't miss any jobs that might be out of order
		stopEarly := false
		oldJobsOnPage := 0
		for _, job := range result.Results {
			// Parse job's dateInserted (CreatedAt maps to dateInserted)
			if job.CreatedAt != "" {
				if createdAt, err := time.Parse(time.RFC3339, job.CreatedAt); err == nil {
					if createdAt.Before(cutoff) {
						// This job is older than cutoff
						oldJobsOnPage++
						// Safety: Still add the job - let FindCompletedJobs do the filtering
						// This ensures we don't accidentally skip a job
					}
				}
			}
			allJobs = append(allJobs, job)
		}

		// Only stop early if ALL jobs on this page are older than cutoff
		// This is conservative - we'd rather fetch a few extra jobs than miss any
		if oldJobsOnPage == len(result.Results) && len(result.Results) > 0 {
			stopEarly = true
			log.Printf("Daemon scan: Stopped at page %d - all jobs on page older than cutoff (%d jobs collected)", pageCount, len(allJobs))
		}

		if stopEarly {
			break
		}

		if result.Next != nil && *result.Next != "" {
			nextURL = extractAPIPath(*result.Next)
		} else {
			nextURL = ""
		}
	}

	return allJobs, nil
}

// ListJobsInFolder lists jobs in a specific workspace folder, ordered by
// dateInserted (newest first), stopping when all jobs on a page predate the
// cutoff. Mirrors ListJobsWithCutoff's early-termination but scopes to one
// folder via the q=folder:<id> filter. Each returned job is expected to carry
// its Folder.
//
// f=0 means "all jobs in the folder" rather than the default "only my jobs"
// (f=1). This is required for workspace-folder auto-download to see jobs owned
// by other users that live in shared folders. Pages are larger than the
// server's default: a workspace can hold thousands of jobs, and every page is a
// request against the rate limit.
func (c *Client) ListJobsInFolder(ctx context.Context, folderID string, cutoff time.Time) ([]models.JobResponse, error) {
	return c.listJobsSince(ctx, fmt.Sprintf("/api/v3/jobs/?q=folder:%s&f=0&ordering=-dateInserted", neturl.QueryEscape(folderID)), cutoff, workspaceJobsPageSize)
}

func (c *Client) StopJob(ctx context.Context, jobID string) error {
	path := fmt.Sprintf("/api/v3/jobs/%s/stop/", jobID)

	resp, err := c.doRequest(ctx, "POST", path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != nethttp.StatusOK && resp.StatusCode != nethttp.StatusAccepted {
		body := readResponseBody(resp.Body)
		return fmt.Errorf("stop job failed: status %d: %s", resp.StatusCode, body)
	}

	return nil
}

func (c *Client) GetJobStatuses(ctx context.Context, jobID string) ([]models.JobStatusEntry, error) {
	path := fmt.Sprintf("/api/v3/jobs/%s/statuses/", jobID)

	resp, err := c.doRequest(ctx, "GET", path, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != nethttp.StatusOK {
		body := readResponseBody(resp.Body)
		return nil, fmt.Errorf("get job statuses failed: status %d: %s", resp.StatusCode, body)
	}

	var result struct {
		Results []models.JobStatusEntry `json:"results"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode job statuses response: %w", err)
	}

	return result.Results, nil
}

// ListJobFiles lists a job's output files. The v2 endpoint's jobs-usage scope
// allows far more requests than the v3 user scope, and at the largest page a
// job with tens of thousands of files takes a few dozen requests.
func (c *Client) ListJobFiles(ctx context.Context, jobID string) ([]models.JobFile, error) {
	return listAll[models.JobFile](ctx, c, "job files", fmt.Sprintf("/api/v2/jobs/%s/files/", jobID), listPageSize)
}

// GetJobRuns lists runs for a job via the v2 API.
// Returns all run records; the caller checks for an active run (dateStarted set, dateCompleted empty).
func (c *Client) GetJobRuns(ctx context.Context, jobID string) ([]models.JobRun, error) {
	var allRuns []models.JobRun
	nextURL := fmt.Sprintf("/api/v2/jobs/%s/runs/", jobID)
	pageCount := 0

	for nextURL != "" {
		pageCount++
		if pageCount > constants.MaxPaginationPages {
			return nil, fmt.Errorf("job runs listing incomplete after %d pages", constants.MaxPaginationPages)
		}

		resp, err := c.doRequest(ctx, "GET", nextURL, nil)
		if err != nil {
			return nil, err
		}

		if resp.StatusCode != nethttp.StatusOK {
			body := readResponseBody(resp.Body)
			resp.Body.Close()
			return nil, fmt.Errorf("list job runs failed: status %d: %s", resp.StatusCode, body)
		}

		var result struct {
			Next    *string         `json:"next"`
			Results []models.JobRun `json:"results"`
		}

		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("failed to decode job runs response: %w", err)
		}
		resp.Body.Close()

		allRuns = append(allRuns, result.Results...)

		if result.Next != nil && *result.Next != "" {
			nextURL = extractAPIPath(*result.Next)
		} else {
			nextURL = ""
		}
	}

	return allRuns, nil
}

// GetRunFiles lists files for a run via the v2 API.
// The endpoint is /api/v2/jobs/{jobID}/runs/{runID}/files/ (compound path).
func (c *Client) GetRunFiles(ctx context.Context, jobID, runID string) ([]models.RunFile, error) {
	return listAll[models.RunFile](ctx, c, "run files", fmt.Sprintf("/api/v2/jobs/%s/runs/%s/files/", jobID, runID), listPageSize)
}

func (c *Client) DeleteJob(ctx context.Context, jobID string) error {
	path := fmt.Sprintf("/api/v3/jobs/%s/", jobID)

	resp, err := c.doRequest(ctx, "DELETE", path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != nethttp.StatusNoContent && resp.StatusCode != nethttp.StatusOK {
		body := readResponseBody(resp.Body)
		return fmt.Errorf("delete job failed: status %d: %s", resp.StatusCode, body)
	}

	return nil
}
