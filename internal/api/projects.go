package api

import (
	"context"
	"fmt"
)

// Project is a Rescale project a job's usage can be billed to.
type Project struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsDefault bool   `json:"isDefault"`

	// RemainingAmounts are the platform's own pre-formatted budget lines, e.g.
	// "All: My budget ($100.00 available)" or "(no budget)". Display strings,
	// not values to compute with.
	RemainingAmounts []string `json:"remainingAmounts"`
}

// ListProjects returns the projects the authenticated user may assign jobs to.
//
// The endpoint is user-scoped rather than organization-scoped, so unlike
// AssignProjectToJob it needs no company code. Paginated like the other list
// endpoints; most accounts fit in one page.
func (c *Client) ListProjects(ctx context.Context) ([]Project, error) {
	return listAll[Project](ctx, c, "projects", "/api/v2/users/me/projects/", listPageSize)
}

// AssignProjectToJob assigns a project to a job using the organization-scoped endpoint.
//
// An empty orgCode is resolved from the API key via OrgCode. Callers pass one
// only to override that — a configured org_code for an account whose profile
// reports a different code.
func (c *Client) AssignProjectToJob(ctx context.Context, orgCode, jobID, projectID string) error {
	if orgCode == "" {
		resolved, err := c.OrgCode(ctx)
		if err != nil {
			return err
		}
		orgCode = resolved
	}

	path := fmt.Sprintf("/api/v2/organizations/%s/jobs/%s/project-assignment/", orgCode, jobID)
	body := map[string]string{"projectId": projectID}
	resp, err := c.doRequest(ctx, "POST", path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyStr := readResponseBody(resp.Body)
		return fmt.Errorf("project assignment failed: status %d: %s", resp.StatusCode, bodyStr)
	}

	return nil
}
