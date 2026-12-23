package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	nethttp "net/http"

	"github.com/rescale/rescale-int/internal/models"
)

func (c *Client) GetUserProfile(ctx context.Context) (*models.UserProfile, error) {
	resp, err := c.doRequest(ctx, "GET", "/api/v3/users/me/", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != nethttp.StatusOK {
		body := readResponseBody(resp.Body)
		return nil, fmt.Errorf("get user profile failed: status %d: %s", resp.StatusCode, body)
	}

	var profile models.UserProfile
	if err := json.NewDecoder(resp.Body).Decode(&profile); err != nil {
		return nil, fmt.Errorf("failed to decode user profile: %w", err)
	}

	return &profile, nil
}

// ErrOrgCodeUnavailable marks a key whose own profile carries no organization
// code. It is not transient — the profile answered, and its answer is that
// there is no code — so a caller that retries an org-scoped request on other
// failures has no reason to retry this one. A profile that could not be
// fetched is a different thing and is not marked with it: that one may well
// succeed on the next attempt.
var ErrOrgCodeUnavailable = errors.New("organization code unavailable")

// OrgCode returns the organization code the API key belongs to.
//
// Org-scoped endpoints carry the code in their path, but it is not something the
// user should have to look up and type: the key already identifies the account,
// and /api/v3/users/me/ reports its company code. Resolved once and cached — it
// cannot change for a given key — so a batch assigning projects to 200 jobs
// costs one profile request, not 200.
func (c *Client) OrgCode(ctx context.Context) (string, error) {
	c.orgCodeMu.Lock()
	defer c.orgCodeMu.Unlock()

	if c.orgCode != "" {
		return c.orgCode, nil
	}

	profile, err := c.GetUserProfile(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to resolve the organization code from the API key: %w", err)
	}
	if profile.Company.Code == "" {
		return "", fmt.Errorf("%w: the API key's user profile reports no company code", ErrOrgCodeUnavailable)
	}

	c.orgCode = profile.Company.Code
	return c.orgCode, nil
}
