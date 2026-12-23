package api

import (
	"context"
	"encoding/json"
	"fmt"
	nethttp "net/http"
	neturl "net/url"
	"strconv"
	"time"

	"github.com/rescale/rescale-int/internal/constants"
	"github.com/rescale/rescale-int/internal/models"
)

// FolderContents represents the contents of a folder.
// Returns single page with pagination metadata for server-side pagination.
type FolderContents struct {
	Folders []FolderInfo
	Files   []FileInfo
	// Pagination metadata for server-side pagination
	NextURL string // URL to fetch next page (empty if no more pages)
	HasMore bool   // True if there are more pages after this one
}

// FolderInfo represents basic folder information
type FolderInfo struct {
	ID           string
	Name         string
	DateUploaded time.Time
	Size         int64  // Storage size for job folders
	Owner        string // Job owner email
}

// ListFolderContentsPage fetches a specific page of folder contents.
// Pass pageURL="" for the first page, or use NextURL from the previous response.
// pageSize: pass 0 for API default, or specify items per page.
func (c *Client) ListFolderContentsPage(ctx context.Context, folderID, pageURL string, pageSize int) (*FolderContents, error) {
	url := pageURL
	if url == "" {
		if pageSize > 0 {
			url = fmt.Sprintf("/api/v3/folders/%s/contents/?page_size=%d", folderID, pageSize)
		} else {
			url = fmt.Sprintf("/api/v3/folders/%s/contents/", folderID)
		}
	}

	// Force page_size on ALL pagination URLs — the API's nextURL may carry
	// page_size=25 (server default), reintroducing slow pagination.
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

// SearchFolderContents searches within a folder for files/folders matching the query.
// pageURL: pass "" for the first page, or NextURL from a previous response — the
// cursor already carries the search term, so paging past page one requires it.
// Returns results paginated similar to ListFolderContentsPage.
func (c *Client) SearchFolderContents(ctx context.Context, folderID, searchQuery, pageURL string, pageSize int) (*FolderContents, error) {
	if searchQuery == "" {
		// If no search query, just return regular contents
		return c.ListFolderContentsPage(ctx, folderID, pageURL, pageSize)
	}

	url := extractAPIPath(pageURL)
	if url == "" {
		url = fmt.Sprintf("/api/v3/folders/%s/contents/search/?search=%s", folderID, neturl.QueryEscape(searchQuery))
		if pageSize > 0 {
			url = fmt.Sprintf("%s&page_size=%d", url, pageSize)
		}
	} else if pageSize > 0 {
		// Force page_size on pagination URLs — the API's nextURL may carry
		// page_size=25 (server default), reintroducing slow pagination.
		if u, err := neturl.Parse(url); err == nil {
			q := u.Query()
			q.Set("page_size", strconv.Itoa(pageSize))
			u.RawQuery = q.Encode()
			url = extractAPIPath(u.String())
		}
	}

	return c.fetchFolderContentsPage(ctx, url)
}

// ListFolderContentsAll fetches ALL pages of folder contents (may be slow for large folders).
// Use this when you need the complete list, not for interactive browsing.
func (c *Client) ListFolderContentsAll(ctx context.Context, folderID string) (*FolderContents, error) {
	contents := &FolderContents{
		Folders: make([]FolderInfo, 0),
		Files:   make([]FileInfo, 0),
	}

	nextURL := fmt.Sprintf("/api/v3/folders/%s/contents/", folderID)
	pageCount := 0

	for nextURL != "" {
		pageCount++
		if pageCount > constants.MaxPaginationPages {
			return nil, fmt.Errorf("pagination limit exceeded: %d pages (%d items), folder too large",
				pageCount-1, len(contents.Folders)+len(contents.Files))
		}

		// A large page size reduces the calls; the platform may serve smaller pages
		page, err := c.ListFolderContentsPage(ctx, folderID, nextURL, 1000)
		if err != nil {
			return nil, err
		}

		contents.Folders = append(contents.Folders, page.Folders...)
		contents.Files = append(contents.Files, page.Files...)
		nextURL = page.NextURL
	}

	return contents, nil
}

// ListFolderContentsStreaming paginates through folder contents, calling onPage
// after each API page with the folders and files from that page. This enables
// callers to process items as they're discovered rather than waiting for the
// full folder to be enumerated.
//
// onPage receives the folders and files from each page. If onPage returns an
// error, pagination stops and that error is returned. Context cancellation is
// returned directly (not wrapped) so callers can distinguish cancel from real errors.
//
// Streaming pagination enables immediate download start as items are discovered.
func (c *Client) ListFolderContentsStreaming(
	ctx context.Context,
	folderID string,
	onPage func(folders []FolderInfo, files []FileInfo) error,
) error {
	nextURL := fmt.Sprintf("/api/v3/folders/%s/contents/", folderID)
	pageCount := 0

	for nextURL != "" {
		pageCount++
		if pageCount > constants.MaxPaginationPages {
			return fmt.Errorf("pagination limit exceeded: %d pages, folder too large", pageCount-1)
		}

		page, err := c.ListFolderContentsPage(ctx, folderID, nextURL, 1000)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}

		if err := onPage(page.Folders, page.Files); err != nil {
			return err
		}

		nextURL = page.NextURL
	}

	return nil
}

// fetchFolderContentsPage issues a GET to the given URL and parses the
// standard folder-contents response shape (results / next).
// Shared by folder listings and trash-bin listings.
func (c *Client) fetchFolderContentsPage(ctx context.Context, url string) (*FolderContents, error) {
	contents := &FolderContents{
		Folders: make([]FolderInfo, 0),
		Files:   make([]FileInfo, 0),
	}

	resp, err := c.doRequest(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != nethttp.StatusOK {
		body := readResponseBody(resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("API request failed with status %d: %s", resp.StatusCode, body)
	}

	var result struct {
		Results []map[string]interface{} `json:"results"`
		Next    *string                  `json:"next"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		resp.Body.Close()
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}
	resp.Body.Close()

	for _, entry := range result.Results {
		itemType := getStringField(entry, "type", "folderContents")
		itemData, ok := entry["item"].(map[string]interface{})
		if !ok {
			continue
		}

		if itemType == "folder" {
			if id, ok := itemData["id"].(string); ok {
				if name, ok := itemData["name"].(string); ok {
					folder := FolderInfo{
						ID:   id,
						Name: name,
					}
					// Parse size (job storage size)
					if rawSize, ok := itemData["size"]; ok {
						switch v := rawSize.(type) {
						case float64:
							folder.Size = int64(v)
						case string:
							if parsed, err := strconv.ParseInt(v, 10, 64); err == nil {
								folder.Size = parsed
							}
						}
					}
					// Parse owner from job object (for My Jobs folders)
					if jobData, ok := itemData["job"].(map[string]interface{}); ok {
						if ownerEmail, ok := jobData["owner"].(string); ok {
							folder.Owner = ownerEmail
						}
					}
					if dateStr, ok := itemData["dateUploaded"].(string); ok {
						if t, err := time.Parse(time.RFC3339, dateStr); err == nil {
							folder.DateUploaded = t
						}
					} else if dateStr, ok := itemData["dateInserted"].(string); ok {
						if t, err := time.Parse(time.RFC3339, dateStr); err == nil {
							folder.DateUploaded = t
						}
					} else if dateStr, ok := itemData["dateCreated"].(string); ok {
						if t, err := time.Parse(time.RFC3339, dateStr); err == nil {
							folder.DateUploaded = t
						}
					}
					contents.Folders = append(contents.Folders, folder)
				}
			}
		} else if itemType == "file" || itemType == "filesymlink" {
			id := getStringField(itemData, "id", "file")
			name := getStringField(itemData, "name", "file")
			symlinkID := ""
			if itemType == "filesymlink" {
				// Trash filesymlink entries carry only {type, item}; the id the
				// bulk recover/delete API expects in filesymlink_ids is item.id.
				symlinkID = id
			}
			size := int64(0)
			if rawSize, ok := itemData["decryptedSize"]; ok {
				switch v := rawSize.(type) {
				case float64:
					size = int64(v)
				case string:
					if parsed, err := strconv.ParseInt(v, 10, 64); err == nil {
						size = parsed
					}
				}
			}
			file := FileInfo{
				ID:            id,
				Name:          name,
				DecryptedSize: size,
				SymlinkID:     symlinkID,
			}
			file.EncodedEncryptionKey, _ = itemData["encodedEncryptionKey"].(string)
			file.IV, _ = itemData["iv"].(string)
			file.Owner, _ = itemData["owner"].(string)
			file.Path, _ = itemData["path"].(string)
			file.PathParts = parsePathParts(itemData)
			file.Storage = parseStorage(itemData)
			file.FileChecksums = parseFileChecksums(itemData)

			if dateStr, ok := itemData["dateUploaded"].(string); ok {
				if t, err := time.Parse(time.RFC3339, dateStr); err == nil {
					file.DateUploaded = t
				}
			} else if dateStr, ok := itemData["dateInserted"].(string); ok {
				if t, err := time.Parse(time.RFC3339, dateStr); err == nil {
					file.DateUploaded = t
				}
			} else if dateStr, ok := itemData["dateCreated"].(string); ok {
				if t, err := time.Parse(time.RFC3339, dateStr); err == nil {
					file.DateUploaded = t
				}
			}
			contents.Files = append(contents.Files, file)
		}
	}

	if result.Next != nil && *result.Next != "" {
		contents.NextURL = extractAPIPath(*result.Next)
		contents.HasMore = true
	}

	return contents, nil
}

// parsePathParts extracts CloudFilePathParts from raw JSON item data.
func parsePathParts(itemData map[string]interface{}) *models.CloudFilePathParts {
	ppRaw, ok := itemData["pathParts"]
	if !ok || ppRaw == nil {
		return nil
	}
	ppMap, ok := ppRaw.(map[string]interface{})
	if !ok {
		return nil
	}
	container, _ := ppMap["container"].(string)
	path, _ := ppMap["path"].(string)
	if container == "" && path == "" {
		return nil
	}
	return &models.CloudFilePathParts{
		Container: container,
		Path:      path,
	}
}

// parseStorage extracts CloudFileStorage from raw JSON item data.
func parseStorage(itemData map[string]interface{}) *models.CloudFileStorage {
	storRaw, ok := itemData["storage"]
	if !ok || storRaw == nil {
		return nil
	}
	storMap, ok := storRaw.(map[string]interface{})
	if !ok {
		return nil
	}
	id, _ := storMap["id"].(string)
	storageType, _ := storMap["storageType"].(string)
	encryptionType, _ := storMap["encryptionType"].(string)
	if storageType == "" {
		return nil
	}

	cs := models.ConnectionSettings{}
	if connRaw, ok := storMap["connectionSettings"].(map[string]interface{}); ok {
		cs.Region, _ = connRaw["region"].(string)
		cs.Container, _ = connRaw["container"].(string)
		cs.PathBase, _ = connRaw["pathBase"].(string)
		cs.PathPartsBase, _ = connRaw["pathPartsBase"].(string)
		cs.StorageAccount, _ = connRaw["storageAccount"].(string)
		cs.AccountName, _ = connRaw["accountName"].(string)
	}

	return &models.CloudFileStorage{
		ID:                 id,
		StorageType:        storageType,
		EncryptionType:     encryptionType,
		ConnectionSettings: cs,
	}
}

// parseFileChecksums extracts []FileChecksum from raw JSON item data.
func parseFileChecksums(itemData map[string]interface{}) []models.FileChecksum {
	csRaw, ok := itemData["fileChecksums"]
	if !ok || csRaw == nil {
		return nil
	}
	csSlice, ok := csRaw.([]interface{})
	if !ok || len(csSlice) == 0 {
		return nil
	}
	result := make([]models.FileChecksum, 0, len(csSlice))
	for _, item := range csSlice {
		csMap, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		hashFunc, _ := csMap["hashFunction"].(string)
		fileHash, _ := csMap["fileHash"].(string)
		if hashFunc != "" && fileHash != "" {
			result = append(result, models.FileChecksum{
				HashFunction: hashFunc,
				FileHash:     fileHash,
			})
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}
