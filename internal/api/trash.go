package api

import (
	"context"
	"fmt"
	nethttp "net/http"
	neturl "net/url"
	"strconv"
)

// ListTrashBinPage fetches a page of the user's trash bin.
// Trash contains both files (filesymlink entries; SymlinkID is taken from item.id)
// and folder-like items (job outputs, identified by item.id / FolderInfo.ID).
// Pass pageURL="" for the first page; use NextURL from the previous response for subsequent pages.
func (c *Client) ListTrashBinPage(ctx context.Context, pageURL string, pageSize int) (*FolderContents, error) {
	url := pageURL
	if url == "" {
		if pageSize > 0 {
			url = fmt.Sprintf("/api/v3/users/me/folders/trash-bin/?page_size=%d", pageSize)
		} else {
			url = "/api/v3/users/me/folders/trash-bin/"
		}
	}

	if pageSize > 0 && pageURL != "" {
		if u, err := neturl.Parse(url); err == nil {
			q := u.Query()
			q.Set("page_size", strconv.Itoa(pageSize))
			u.RawQuery = q.Encode()
			url = u.String()
		}
	}

	return c.fetchFolderContentsPage(ctx, url)
}

// ArchiveContents moves files and/or folders to the user's Trash (soft delete),
// matching the web UI's delete behavior. This is distinct from DeleteFile/
// DeleteFolder, which permanently delete.
//
// The endpoint is folder-scoped: folderID must be the parent folder the items
// currently live in, and the IDs are the items' library IDs (NOT trash symlink
// IDs). Passing the wrong parent returns HTTP 400. Recovering a trashed item
// uses the separate trash symlink ID via PostTrashBinAction.
func (c *Client) ArchiveContents(ctx context.Context, folderID string, fileIDs, folderIDs []string) error {
	if folderID == "" {
		return fmt.Errorf("archive requires a parent folder ID")
	}

	// Ensure JSON encodes empty lists as [] rather than null.
	if fileIDs == nil {
		fileIDs = []string{}
	}
	if folderIDs == nil {
		folderIDs = []string{}
	}

	body := map[string]interface{}{
		"fileIds":   fileIDs,
		"folderIds": folderIDs,
	}

	url := fmt.Sprintf("/api/v3/folders/%s/contents/archive/", folderID)
	resp, err := c.doRequest(ctx, "POST", url, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != nethttp.StatusCreated && resp.StatusCode != nethttp.StatusOK &&
		resp.StatusCode != nethttp.StatusAccepted && resp.StatusCode != nethttp.StatusNoContent {
		respBody := readResponseBody(resp.Body)
		return fmt.Errorf("archive (move to trash) failed with status %d: %s", resp.StatusCode, respBody)
	}

	return nil
}

// PostTrashBinAction POSTs a bulk recover or permanent-delete to the trash-bin endpoint.
// action must be "recover" or "delete". Both take the same payload:
//
//	{"folderIds": [...], "filesymlink_ids": [...]}
//
// The endpoint returns 201 Created on success and is all-or-nothing.
func (c *Client) PostTrashBinAction(ctx context.Context, action string, fileSymlinkIDs []string, folderIDs []string) error {
	if action != "recover" && action != "delete" {
		return fmt.Errorf("invalid trash-bin action %q (must be \"recover\" or \"delete\")", action)
	}

	// Ensure JSON encodes empty lists as [] rather than null.
	if fileSymlinkIDs == nil {
		fileSymlinkIDs = []string{}
	}
	if folderIDs == nil {
		folderIDs = []string{}
	}

	body := map[string]interface{}{
		"filesymlink_ids": fileSymlinkIDs,
		"folderIds":       folderIDs,
	}

	url := fmt.Sprintf("/api/v3/users/me/folders/trash-bin/%s/", action)
	resp, err := c.doRequest(ctx, "POST", url, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != nethttp.StatusCreated && resp.StatusCode != nethttp.StatusOK && resp.StatusCode != nethttp.StatusNoContent {
		respBody := readResponseBody(resp.Body)
		return fmt.Errorf("trash-bin %s failed with status %d: %s", action, resp.StatusCode, respBody)
	}

	return nil
}
