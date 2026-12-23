package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	nethttp "net/http"

	"github.com/rescale/rescale-int/internal/constants"
	"github.com/rescale/rescale-int/internal/models"
)

// GetCoreTypes retrieves available hardware core types from the Rescale API.
// This is used for validation to ensure jobs use valid core types.
// By default (includeInactive=false), only returns active core types.
// Set includeInactive=true to include deprecated/inactive types (for validation).
// Handles pagination to retrieve all core types.
func (c *Client) GetCoreTypes(ctx context.Context, includeInactive bool) ([]models.CoreType, error) {
	var allCoreTypes []models.CoreType
	nextURL := fmt.Sprintf("/api/v3/coretypes/?page_size=%d", listPageSize)
	if !includeInactive {
		nextURL += "&isActive=true"
	}
	pageCount := 0

	for nextURL != "" {
		// Pagination safety: prevent infinite loops from malformed API responses
		pageCount++
		if pageCount > constants.MaxPaginationPages {
			return nil, fmt.Errorf("core types listing incomplete after %d pages", constants.MaxPaginationPages)
		}

		resp, err := c.doRequest(ctx, "GET", nextURL, nil)
		if err != nil {
			return nil, err
		}

		if resp.StatusCode != nethttp.StatusOK {
			body := readResponseBody(resp.Body)
			resp.Body.Close()
			return nil, fmt.Errorf("get core types failed: status %d: %s", resp.StatusCode, body)
		}

		var result struct {
			Next    *string           `json:"next"`
			Results []models.CoreType `json:"results"`
		}

		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("failed to decode core types response: %w", err)
		}
		resp.Body.Close()

		allCoreTypes = append(allCoreTypes, result.Results...)

		if result.Next != nil && *result.Next != "" {
			nextURL = extractAPIPath(*result.Next)
		} else {
			nextURL = ""
		}
	}

	return allCoreTypes, nil
}

func (c *Client) GetAnalyses(ctx context.Context) ([]models.Analysis, error) {
	var allAnalyses []models.Analysis
	nextURL := fmt.Sprintf("/api/v3/analyses/?page_size=%d", listPageSize)
	pageCount := 0

	for nextURL != "" {
		pageCount++
		if pageCount > constants.MaxPaginationPages {
			return nil, fmt.Errorf("analyses listing incomplete after %d pages", constants.MaxPaginationPages)
		}
		if pageCount == constants.PaginationWarningThreshold {
			log.Printf("Warning: Approaching pagination limit (page %d of %d)", pageCount, constants.MaxPaginationPages)
		}

		resp, err := c.doRequest(ctx, "GET", nextURL, nil)
		if err != nil {
			return nil, err
		}

		if resp.StatusCode != nethttp.StatusOK {
			body := readResponseBody(resp.Body)
			resp.Body.Close()
			return nil, fmt.Errorf("get analyses failed: status %d: %s", resp.StatusCode, body)
		}

		var result struct {
			Next    *string           `json:"next"`
			Results []models.Analysis `json:"results"`
		}

		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("failed to decode analyses response: %w", err)
		}
		resp.Body.Close()

		allAnalyses = append(allAnalyses, result.Results...)

		if result.Next != nil && *result.Next != "" {
			nextURL = extractAPIPath(*result.Next)
		} else {
			nextURL = ""
		}
	}

	return allAnalyses, nil
}
