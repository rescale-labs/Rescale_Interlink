package api

import (
	"context"

	"github.com/rescale/rescale-int/internal/models"
)

// GetCoreTypes retrieves available hardware core types from the Rescale API.
// Without includeInactive it returns only the active ones, the only core types
// the platform creates a job on.
func (c *Client) GetCoreTypes(ctx context.Context, includeInactive bool) ([]models.CoreType, error) {
	var filters []string
	if !includeInactive {
		filters = append(filters, "isActive=true")
	}
	return listAll[models.CoreType](ctx, c, "core types", "/api/v3/coretypes/", listPageSize, filters...)
}

// GetAnalyses retrieves all available software analyses from the Rescale API.
func (c *Client) GetAnalyses(ctx context.Context) ([]models.Analysis, error) {
	return listAll[models.Analysis](ctx, c, "analyses", "/api/v3/analyses/", listPageSize)
}
