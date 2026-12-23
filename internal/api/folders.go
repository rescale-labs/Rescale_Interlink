package api

import (
	"context"
	"encoding/json"
	"fmt"
	nethttp "net/http"

	"github.com/rescale/rescale-int/internal/models"
)

func (c *Client) GetRootFolders(ctx context.Context) (*models.RootFolders, error) {
	resp, err := c.doRequest(ctx, "GET", "/api/v3/users/me/folders/", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != nethttp.StatusOK {
		body := readResponseBody(resp.Body)
		return nil, fmt.Errorf("get root folders failed: status %d: %s", resp.StatusCode, body)
	}

	var folders models.RootFolders
	if err := json.NewDecoder(resp.Body).Decode(&folders); err != nil {
		return nil, fmt.Errorf("failed to decode root folders: %w", err)
	}

	return &folders, nil
}

// GetMetaFolders retrieves the workspace folder roots
// (GET /api/v3/meta/folders/). Used by workspace-folder auto-download to find
// the sharedWithWorkspace root and the folders under it.
func (c *Client) GetMetaFolders(ctx context.Context) (*models.MetaFolders, error) {
	resp, err := c.doRequest(ctx, "GET", "/api/v3/meta/folders/", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != nethttp.StatusOK {
		body := readResponseBody(resp.Body)
		return nil, fmt.Errorf("get meta folders failed: status %d: %s", resp.StatusCode, body)
	}

	var folders models.MetaFolders
	if err := json.NewDecoder(resp.Body).Decode(&folders); err != nil {
		return nil, fmt.Errorf("failed to decode meta folders: %w", err)
	}

	return &folders, nil
}

// FindItemParentFolder locates the parent folder of a file or folder by walking
// the user's library tree (breadth-first from MyLibrary). It is used by the CLI
// archive (move-to-trash) path, where only a bare item ID is supplied but the
// archive endpoint requires the parent folder ID.
//
// isFolder selects whether to match against folders or files at each level.
// Returns the parent folder ID, or an error if the item is not found anywhere
// under the library (e.g. it lives under MyJobs, or the ID is wrong). Callers
// should surface that error rather than guessing a parent.
func (c *Client) FindItemParentFolder(ctx context.Context, itemID string, isFolder bool) (string, error) {
	if itemID == "" {
		return "", fmt.Errorf("item ID is required")
	}

	roots, err := c.GetRootFolders(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to resolve library root: %w", err)
	}

	// BFS over the library folder tree.
	queue := []string{roots.MyLibrary}
	visited := map[string]bool{}
	for len(queue) > 0 {
		folderID := queue[0]
		queue = queue[1:]
		if folderID == "" || visited[folderID] {
			continue
		}
		visited[folderID] = true

		contents, err := c.ListFolderContentsAll(ctx, folderID)
		if err != nil {
			return "", fmt.Errorf("failed to list folder %s: %w", folderID, err)
		}

		if isFolder {
			for _, f := range contents.Folders {
				if f.ID == itemID {
					return folderID, nil
				}
			}
		} else {
			for _, f := range contents.Files {
				if f.ID == itemID {
					return folderID, nil
				}
			}
		}

		// Descend into subfolders.
		for _, sub := range contents.Folders {
			if !visited[sub.ID] {
				queue = append(queue, sub.ID)
			}
		}
	}

	return "", fmt.Errorf("could not locate item %s under the library — it may be in a job folder or the ID is incorrect", itemID)
}

func (c *Client) CreateFolder(ctx context.Context, name, parentID string) (string, error) {
	requestBody := map[string]interface{}{
		"name": name,
	}

	// Use the folders API endpoint, not files
	path := fmt.Sprintf("/api/v3/folders/%s/", parentID)
	resp, err := c.doRequest(ctx, "POST", path, requestBody)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != nethttp.StatusCreated && resp.StatusCode != nethttp.StatusOK {
		body := readResponseBody(resp.Body)
		return "", fmt.Errorf("API request failed with status %d: %s", resp.StatusCode, body)
	}

	var result struct {
		ID string `json:"id"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("failed to decode response: %w", err)
	}

	return result.ID, nil
}

func (c *Client) DeleteFolder(ctx context.Context, folderID string) error {
	path := fmt.Sprintf("/api/v3/folders/%s/", folderID)

	resp, err := c.doRequest(ctx, "DELETE", path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != nethttp.StatusNoContent && resp.StatusCode != nethttp.StatusOK {
		body := readResponseBody(resp.Body)
		return fmt.Errorf("API request failed with status %d: %s", resp.StatusCode, body)
	}

	return nil
}
