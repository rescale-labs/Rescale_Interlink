package api

import (
	"context"
	"encoding/json"
	"fmt"
	nethttp "net/http"
	neturl "net/url"
	"strconv"
	"time"

	"github.com/rescale/rescale-int/internal/models"
)

// FileInfo represents file information from folder contents listing.
type FileInfo struct {
	ID            string
	Name          string
	DecryptedSize int64
	DateUploaded  time.Time

	// SymlinkID is the filesymlink id from trash listings, taken from item.id.
	// It is the value the bulk recover/delete API expects in filesymlink_ids.
	// Empty for non-trash listings.
	SymlinkID string

	// Full metadata fields — when populated, downloads skip GetFileInfo()
	EncodedEncryptionKey string
	IV                   string
	PathParts            *models.CloudFilePathParts
	Storage              *models.CloudFileStorage
	FileChecksums        []models.FileChecksum
	Owner                string
	Path                 string

	// Additional display fields for legacy files browser
	TypeCode     string
	DateInserted time.Time
}

// ToCloudFile converts a FileInfo to a models.CloudFile for use by download.DownloadFile().
// Returns nil if required fields are missing (encryption key, PathParts, Storage),
// signaling the caller to fall back to GetFileInfo().
func (fi *FileInfo) ToCloudFile() *models.CloudFile {
	if fi.EncodedEncryptionKey == "" || fi.PathParts == nil || fi.Storage == nil {
		return nil
	}
	return &models.CloudFile{
		ID:                   fi.ID,
		Name:                 fi.Name,
		Owner:                fi.Owner,
		Path:                 fi.Path,
		EncodedEncryptionKey: fi.EncodedEncryptionKey,
		IV:                   fi.IV,
		PathParts:            fi.PathParts,
		Storage:              fi.Storage,
		DecryptedSize:        fi.DecryptedSize,
		FileChecksums:        fi.FileChecksums,
	}
}

func (c *Client) GetFileInfo(ctx context.Context, fileID string) (*models.CloudFile, error) {
	path := fmt.Sprintf("/api/v3/files/%s/", fileID)

	resp, err := c.doRequest(ctx, "GET", path, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != nethttp.StatusOK {
		body := readResponseBody(resp.Body)
		return nil, fmt.Errorf("get file info failed: status %d: %s", resp.StatusCode, body)
	}

	var file models.CloudFile
	if err := json.NewDecoder(resp.Body).Decode(&file); err != nil {
		return nil, fmt.Errorf("failed to decode file info: %w", err)
	}

	return &file, nil
}

// ListFiles passes the files of the user's library to keep, newest first, until
// keep returns false or none is left. pageSize is how many to ask for at a
// time; none above zero, or more than the platform serves, asks for its
// largest. A search is run by the platform over the whole library; it also
// splits terms at spaces, so a name it returns can still fail the caller's own
// match.
func (c *Client) ListFiles(ctx context.Context, search string, pageSize int, keep func(map[string]interface{}) bool) error {
	if pageSize <= 0 || pageSize > listPageSize {
		pageSize = listPageSize
	}
	query := neturl.Values{"page_size": {strconv.Itoa(pageSize)}}
	if search != "" {
		query.Set("search", search)
	}
	return listPages(ctx, c, "files", "/api/v3/files/?"+query.Encode(), keep)
}

// LegacyFilesPage represents a page of legacy files listing (flat file list view).
type LegacyFilesPage struct {
	Files   []FileInfo
	NextURL string // URL to fetch next page (empty if no more)
	HasMore bool   // True if there are more pages
}

// FileListOptions contains optional filters for listing files.
type FileListOptions struct {
	// OwnerFilter is sent as the owner query parameter: "1" for the caller's
	// own files, "2" for files shared with them, "" to omit the parameter.
	// Those two values come from the web UI's dropdown and have not yet been
	// confirmed against the live API.
	OwnerFilter string
	SearchQuery string // Search term for filtering by file name
	Ordering    string // Sort order: "name", "-name", "decryptedSize", "-decryptedSize", "dateUploaded", "-dateUploaded"
}

// ListFilesPageWithOptions retrieves a page of files from the user's library
// (flat list), newest first, with optional filtering.
// pageURL: pass "" for first page, or NextURL from previous response.
// pageSize: pass 0 for default (25), or specify items per page.
// options: optional filters (owner, search), pass nil for no filters.
func (c *Client) ListFilesPageWithOptions(ctx context.Context, pageURL string, pageSize int, options *FileListOptions) (*LegacyFilesPage, error) {
	url := extractAPIPath(pageURL)
	if url == "" {
		// Use specified page size or default to 25
		ps := 25
		if pageSize > 0 {
			ps = pageSize
		}

		// Newest first unless the caller asked for a different sort.
		ordering := "-dateUploaded"
		if options != nil && options.Ordering != "" {
			ordering = options.Ordering
		}

		// The nil-options request stays byte-identical to the unfiltered
		// listing every existing caller relies on. Filter parameters are
		// appended below only when options actually carry them, so adding
		// filtering support cannot alter which files an unfiltered listing
		// returns.
		//
		// The web UI also sends include_jobs=1 and isActive=true here. Those
		// are result-set filters, not field selectors: the owner and typeId
		// fields parsed below for the Owner/Type/Created columns are present
		// without them, so they are deliberately omitted rather than silently
		// changing which files this endpoint returns.
		url = fmt.Sprintf("/api/v3/files/?page_size=%d&ordering=%s", ps, ordering)

		if options != nil && (options.OwnerFilter != "" || options.SearchQuery != "") {
			u, err := neturl.Parse(url)
			if err == nil {
				q := u.Query()
				if options.OwnerFilter != "" {
					q.Set("owner", options.OwnerFilter)
				}
				if options.SearchQuery != "" {
					q.Set("search", options.SearchQuery)
				}
				u.RawQuery = q.Encode()
				url = u.RequestURI()
			}
		}
	} else if pageSize > 0 {
		if u, err := neturl.Parse(url); err == nil {
			q := u.Query()
			q.Set("page_size", strconv.Itoa(pageSize))
			u.RawQuery = q.Encode()
			url = extractAPIPath(u.String())
		}
	}

	resp, err := c.doRequest(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != nethttp.StatusOK {
		body := readResponseBody(resp.Body)
		return nil, fmt.Errorf("API request failed with status %d: %s", resp.StatusCode, body)
	}

	var result struct {
		Next    string `json:"next"`
		Results []struct {
			ID            string    `json:"id"`
			Name          string    `json:"name"`
			DecryptedSize int64     `json:"decryptedSize"`
			DateUploaded  time.Time `json:"dateUploaded"`
			IsUploaded    bool      `json:"isUploaded"`
			IsDeleted     bool      `json:"isDeleted"`
			Owner         string    `json:"owner"`
			TypeID        int       `json:"typeId"`
		} `json:"results"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	page := &LegacyFilesPage{
		Files:   make([]FileInfo, 0, len(result.Results)),
		NextURL: extractAPIPath(result.Next),
		HasMore: result.Next != "",
	}

	// Filter to only include uploaded, non-deleted files
	for _, f := range result.Results {
		if f.IsUploaded && !f.IsDeleted {
			fileInfo := FileInfo{
				ID:            f.ID,
				Name:          f.Name,
				DecryptedSize: f.DecryptedSize,
				DateUploaded:  f.DateUploaded,
				Owner:         f.Owner,
				DateInserted:  f.DateUploaded, // Use DateUploaded as creation date
			}

			// Map TypeID to readable string
			fileInfo.TypeCode = getTypeCodeFromID(f.TypeID)

			page.Files = append(page.Files, fileInfo)
		}
	}

	return page, nil
}

// getTypeCodeFromID maps file type IDs to their string codes
func getTypeCodeFromID(typeID int) string {
	switch typeID {
	case 1:
		return "Input"
	case 2:
		return "Template"
	case 3:
		return "Param"
	case 4:
		return "Script"
	case 5:
		return "Output"
	case 6:
		return "Case"
	case 7:
		return "Checkpoint"
	case 8:
		return "Pending"
	case 9:
		return "Placeholder"
	default:
		return "Unknown"
	}
}

func (c *Client) DeleteFile(ctx context.Context, fileID string) error {
	path := fmt.Sprintf("/api/v3/files/%s/", fileID)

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
