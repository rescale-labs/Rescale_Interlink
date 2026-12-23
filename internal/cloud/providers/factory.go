// Package providers contains the cloud storage providers and picks the one for
// a storage type.
package providers

import (
	"fmt"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cloud"
	"github.com/rescale/rescale-int/internal/cloud/providers/azure"
	"github.com/rescale/rescale-int/internal/cloud/providers/s3"
	"github.com/rescale/rescale-int/internal/models"
)

// New creates the provider for the storage type storageInfo names: "S3Storage"
// or "AzureStorage".
func New(storageInfo *models.StorageInfo, apiClient *api.Client) (cloud.CloudTransfer, error) {
	if storageInfo == nil {
		return nil, fmt.Errorf("storageInfo is required")
	}
	switch storageInfo.StorageType {
	case "S3Storage":
		return s3.NewProvider(storageInfo, apiClient)
	case "AzureStorage":
		return azure.NewProvider(storageInfo, apiClient)
	default:
		return nil, fmt.Errorf("unsupported storage type: %s", storageInfo.StorageType)
	}
}
