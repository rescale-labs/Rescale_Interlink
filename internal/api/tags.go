package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	nethttp "net/http"
)

// FileTag represents a tag on a file
type FileTag struct {
	Name           string `json:"name"`
	NormalizedName string `json:"normalizedName"`
}

// GetFileTags retrieves all tags for a file
func (c *Client) GetFileTags(ctx context.Context, fileID string) ([]string, error) {
	path := fmt.Sprintf("/api/v3/files/%s/tags/", fileID)

	resp, err := c.doRequest(ctx, "GET", path, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get file tags: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != nethttp.StatusOK {
		body := readResponseBody(resp.Body)
		return nil, fmt.Errorf("API request failed with status %d: %s", resp.StatusCode, body)
	}

	var tags []FileTag
	if err := json.NewDecoder(resp.Body).Decode(&tags); err != nil {
		return nil, fmt.Errorf("failed to decode tags response: %w", err)
	}

	// Extract just the names
	result := make([]string, len(tags))
	for i, t := range tags {
		result[i] = t.Name
	}
	return result, nil
}

// AddFileTags adds tags to a file (one POST per tag)
func (c *Client) AddFileTags(ctx context.Context, fileID string, tagsToAdd []string) error {
	path := fmt.Sprintf("/api/v3/files/%s/tags/", fileID)

	for _, tag := range tagsToAdd {
		requestBody := map[string]string{"name": tag}
		resp, err := c.doRequest(ctx, "POST", path, requestBody)
		if err != nil {
			return fmt.Errorf("failed to add tag %q: %w", tag, err)
		}

		// Accept 200, 201, 202 (Accepted), or 204 as success.
		// Read the body before closing it: on failure it carries the reason.
		ok := resp.StatusCode == nethttp.StatusOK || resp.StatusCode == nethttp.StatusCreated ||
			resp.StatusCode == nethttp.StatusAccepted || resp.StatusCode == nethttp.StatusNoContent
		if !ok {
			body := readResponseBody(resp.Body)
			resp.Body.Close()
			return fmt.Errorf("failed to add tag %q: status %d: %s", tag, resp.StatusCode, body)
		}
		resp.Body.Close()
	}
	return nil
}

// RemoveFileTags removes specific tags from a file (one DELETE per tag)
func (c *Client) RemoveFileTags(ctx context.Context, fileID string, tagsToRemove []string) error {
	path := fmt.Sprintf("/api/v3/files/%s/tags/", fileID)

	for _, tag := range tagsToRemove {
		requestBody := map[string]string{"name": tag}
		resp, err := c.doRequest(ctx, "DELETE", path, requestBody)
		if err != nil {
			return fmt.Errorf("failed to remove tag %q: %w", tag, err)
		}

		// Accept 200, 202 (Accepted), or 204 as success.
		// Read the body before closing it: on failure it carries the reason.
		ok := resp.StatusCode == nethttp.StatusOK || resp.StatusCode == nethttp.StatusAccepted ||
			resp.StatusCode == nethttp.StatusNoContent
		if !ok {
			body := readResponseBody(resp.Body)
			resp.Body.Close()
			return fmt.Errorf("failed to remove tag %q: status %d: %s", tag, resp.StatusCode, body)
		}
		resp.Body.Close()
	}
	return nil
}

// UpdateFileTags replaces all tags on a file with the given tags
func (c *Client) UpdateFileTags(ctx context.Context, fileID string, newTags []string) error {
	// Get current tags
	currentTags, err := c.GetFileTags(ctx, fileID)
	if err != nil {
		return fmt.Errorf("failed to get current tags: %w", err)
	}

	// Remove all existing tags
	if len(currentTags) > 0 {
		if err := c.RemoveFileTags(ctx, fileID, currentTags); err != nil {
			return fmt.Errorf("failed to clear existing tags: %w", err)
		}
	}

	// Add new tags
	if len(newTags) > 0 {
		if err := c.AddFileTags(ctx, fileID, newTags); err != nil {
			return fmt.Errorf("failed to add new tags: %w", err)
		}
	}

	return nil
}

// =============================================================================
// Job Tags API (Auto-Download Eligibility Engine)
// =============================================================================

// JobTag represents a tag on a job
type JobTag struct {
	Name           string `json:"name"`
	NormalizedName string `json:"normalizedName"`
}

// GetJobTags retrieves all tags for a job.
// Used by auto-download eligibility engine to check for the tag a job set to
// "Conditional" needs, and for the tags clients leave on jobs they download.
func (c *Client) GetJobTags(ctx context.Context, jobID string) ([]string, error) {
	path := fmt.Sprintf("/api/v3/jobs/%s/tags/", jobID)

	resp, err := c.doRequest(ctx, "GET", path, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get job tags: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != nethttp.StatusOK {
		body := readResponseBody(resp.Body)
		return nil, fmt.Errorf("get job tags failed: status %d: %s", resp.StatusCode, body)
	}

	var tags []JobTag
	if err := json.NewDecoder(resp.Body).Decode(&tags); err != nil {
		return nil, fmt.Errorf("failed to decode job tags response: %w", err)
	}

	// Extract just the names
	result := make([]string, len(tags))
	for i, t := range tags {
		result[i] = t.Name
	}
	return result, nil
}

// AddJobTag adds a tag to a job.
// Used by auto-download to mark jobs as downloaded (config.DownloadedTag).
func (c *Client) AddJobTag(ctx context.Context, jobID, tag string) error {
	path := fmt.Sprintf("/api/v3/jobs/%s/tags/", jobID)

	requestBody := map[string]string{"name": tag}
	resp, err := c.doRequest(ctx, "POST", path, requestBody)
	if err != nil {
		return fmt.Errorf("failed to add job tag: %w", err)
	}
	defer resp.Body.Close()

	// Accept 200, 201, 202 (Accepted), or 204 as success
	if resp.StatusCode != nethttp.StatusOK && resp.StatusCode != nethttp.StatusCreated &&
		resp.StatusCode != nethttp.StatusAccepted && resp.StatusCode != nethttp.StatusNoContent {
		body := readResponseBody(resp.Body)
		return fmt.Errorf("add job tag failed: status %d: %s", resp.StatusCode, body)
	}

	return nil
}

// AddJobTags adds each tag to a job with its own request. The platform does
// not apply the tags field of a job's create body, so this is how a new job
// gets its tags. Empty tags are skipped. Every tag is tried, and the error
// names each one that was not added.
func (c *Client) AddJobTags(ctx context.Context, jobID string, tags []string) error {
	var errs []error
	for _, tag := range tags {
		if tag == "" {
			continue
		}
		if err := c.AddJobTag(ctx, jobID, tag); err != nil {
			errs = append(errs, fmt.Errorf("tag %q: %w", tag, err))
		}
	}
	return errors.Join(errs...)
}

// DeleteJobTag removes a tag from a job.
// Used by auto-download to release the "started" lock on error (so the job
// can be retried) and to clear the "started" tag once "done" is applied.
func (c *Client) DeleteJobTag(ctx context.Context, jobID, tag string) error {
	path := fmt.Sprintf("/api/v3/jobs/%s/tags/", jobID)

	requestBody := map[string]string{"name": tag}
	resp, err := c.doRequest(ctx, "DELETE", path, requestBody)
	if err != nil {
		return fmt.Errorf("failed to delete job tag: %w", err)
	}
	defer resp.Body.Close()

	// Accept 200, 202 (Accepted), or 204 as success. 404 means the tag is
	// already gone, which is the desired end state, so treat it as success.
	if resp.StatusCode != nethttp.StatusOK && resp.StatusCode != nethttp.StatusAccepted &&
		resp.StatusCode != nethttp.StatusNoContent && resp.StatusCode != nethttp.StatusNotFound {
		body := readResponseBody(resp.Body)
		return fmt.Errorf("delete job tag failed: status %d: %s", resp.StatusCode, body)
	}

	return nil
}
