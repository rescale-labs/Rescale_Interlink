// Package api provides automation-related API methods.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	nethttp "net/http"

	"github.com/rescale/rescale-int/internal/models"
)

// paginatedAutomationsResponse handles paginated API responses.
type paginatedAutomationsResponse struct {
	Count   int                 `json:"count"`
	Results []models.Automation `json:"results"`
}

// ListAutomations returns all available automations for the user's account.
// Automations are pre-configured scripts that can run before/after job execution.
func (c *Client) ListAutomations(ctx context.Context) ([]models.Automation, error) {
	resp, err := c.doRequest(ctx, "GET", "/api/v3/automations/", nil)
	if err != nil {
		return nil, fmt.Errorf("failed to list automations: %w", err)
	}
	defer resp.Body.Close()

	// The platform answers some accounts with 404 here. To the user that is an
	// account with no automations, so it lists none: an empty list, which
	// --json prints as [].
	if resp.StatusCode == nethttp.StatusNotFound {
		return []models.Automation{}, nil
	}
	if resp.StatusCode != nethttp.StatusOK {
		body := readResponseBody(resp.Body)
		return nil, fmt.Errorf("list automations failed: status %d: %s", resp.StatusCode, body)
	}

	// Read body to allow trying multiple decode formats
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read automations response: %w", err)
	}

	// Try decoding as array first (some API versions return array directly)
	var automations []models.Automation
	arrErr := json.Unmarshal(body, &automations)
	if arrErr == nil {
		return automations, nil
	}

	// Try paginated response format
	var paginated paginatedAutomationsResponse
	if err := json.Unmarshal(body, &paginated); err != nil {
		// Both decodes failed. Surface the array-decode error too — it is the
		// more informative one when the response is an array whose element
		// shape has drifted from models.Automation.
		log.Printf("Warning: automations array decode failed (%v); paginated decode also failed (%v)", arrErr, err)
		return nil, fmt.Errorf("failed to decode automations response: %w", err)
	}

	return paginated.Results, nil
}

// GetAutomation returns details for a specific automation by ID.
func (c *Client) GetAutomation(ctx context.Context, automationID string) (*models.Automation, error) {
	automations, err := c.ListAutomations(ctx)
	if err != nil {
		return nil, err
	}

	for _, a := range automations {
		if a.ID == automationID {
			return &a, nil
		}
	}

	return nil, fmt.Errorf("automation not found: %s", automationID)
}
