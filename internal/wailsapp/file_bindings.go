// Package wailsapp provides file-related Wails bindings.
package wailsapp

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/constants"
	"github.com/rescale/rescale-int/internal/events"
	inthttp "github.com/rescale/rescale-int/internal/http"
	"github.com/rescale/rescale-int/internal/localfs"
	"github.com/rescale/rescale-int/internal/pathutil"
	"github.com/rescale/rescale-int/internal/reporting"
	"github.com/rescale/rescale-int/internal/services"
	"github.com/rescale/rescale-int/internal/transfer"
	"github.com/rescale/rescale-int/internal/transfer/folder"
	"github.com/rescale/rescale-int/internal/transfer/scan"
	"github.com/rescale/rescale-int/internal/util/paths"
	"github.com/rescale/rescale-int/internal/validation"
)

// translateAPIError converts common API errors to user-friendly messages.
func translateAPIError(err error) string {
	if err == nil {
		return ""
	}

	errStr := err.Error()
	status, _ := reporting.StatusOf(err) // the status err states, not digits in a name or ID
	// Words decide only where no status is stated: beside one they can be a
	// folder's name, as in the classifier.
	words := ""
	if status == 0 {
		words = strings.ToLower(errStr)
	}

	// Common error patterns and their user-friendly messages
	switch {
	case strings.Contains(words, "duplicate") || strings.Contains(words, "already exists"):
		return "Item already exists with that name"
	case status == 401 || strings.Contains(words, "unauthorized"):
		return "API key is invalid or expired - please update your API key"
	case status == 403 || strings.Contains(words, "forbidden"):
		return "Access denied - you don't have permission for this operation"
	case status == 404 || strings.Contains(words, "not found"):
		return "Item not found - it may have been deleted or moved"
	case status == 429 || strings.Contains(words, "rate limit"):
		return "Rate limit exceeded - please wait a moment and try again"
	case status == 500 || strings.Contains(words, "internal server"):
		return "Server error - please try again later"
	case strings.Contains(words, "timeout") || strings.Contains(words, "deadline exceeded"):
		return "Request timed out - check your network connection"
	case strings.Contains(words, "connection refused") || strings.Contains(words, "no such host"):
		return "Cannot connect to server - check your network connection"
	default:
		// Pass through the original error for uncommon errors
		return reporting.RedactSecrets(errStr)
	}
}

// FileItemDTO is the JSON-safe version of services.FileItem.
type FileItemDTO struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	IsFolder     bool   `json:"isFolder"`
	Size         int64  `json:"size"`
	ModTime      string `json:"modTime"`
	Path         string `json:"path,omitempty"`
	ParentID     string `json:"parentId,omitempty"`
	SymlinkID    string `json:"symlinkId,omitempty"`
	TypeCode     string `json:"typeCode,omitempty"`
	Owner        string `json:"owner,omitempty"`
	DateInserted string `json:"dateInserted,omitempty"`
}

// FolderContentsDTO is the JSON-safe version of services.FolderContents.
type FolderContentsDTO struct {
	FolderID   string        `json:"folderId"`
	FolderPath string        `json:"folderPath"`
	Items      []FileItemDTO `json:"items"`
	HasMore    bool          `json:"hasMore"`
	NextCursor string        `json:"nextCursor,omitempty"`
	IsSlowPath bool          `json:"isSlowPath,omitempty"` // True if directory took >5s to read
	Warning    string        `json:"warning,omitempty"`    // Timeout or error message
}

// DeleteResultDTO contains the result of a delete operation.
type DeleteResultDTO struct {
	Deleted int    `json:"deleted"`
	Failed  int    `json:"failed"`
	Error   string `json:"error,omitempty"`
}

// localDirCancelMu protects localDirCancelFunc and localDirGeneration for concurrent access.
var localDirCancelMu sync.Mutex

// localDirCancelFunc stores the cancel function for the current local directory operation.
var localDirCancelFunc context.CancelFunc

// localDirGeneration tracks the generation of the current directory operation.
// Used to avoid clearing a newer operation's cancel function.
var localDirGeneration int64

// ListLocalDirectoryEx returns the contents of a local directory with options.
// Features: timeout protection (prevents UI freeze on hung mounts), hidden file
// filtering, cancellation support (previous operation cancelled when new one starts),
// and parallel symlink resolution.
func (a *App) ListLocalDirectoryEx(path string, includeHidden bool) FolderContentsDTO {
	// Default to home directory if path is empty
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return FolderContentsDTO{FolderPath: "/", Items: []FileItemDTO{}}
		}
		path = home
	}

	// Cancel any previous directory operation (GUI-specific)
	localDirCancelMu.Lock()
	if localDirCancelFunc != nil {
		localDirCancelFunc()
	}
	// Create new context for this operation
	ctx, cancel := context.WithCancel(context.Background())
	localDirCancelFunc = cancel
	localDirGeneration++
	myGeneration := localDirGeneration
	localDirCancelMu.Unlock()

	defer func() {
		localDirCancelMu.Lock()
		// Only clear if we're still the current operation
		if localDirGeneration == myGeneration {
			localDirCancelFunc = nil
		}
		localDirCancelMu.Unlock()
		cancel()
	}()

	// Track start time for slow path detection (GUI-specific)
	startTime := time.Now()

	// Resolve junction points before listing to handle Windows cloud VM environments
	// where user folders are junction points to mapped network drives.
	// If resolution fails (junction target inaccessible), fall back to the raw path.
	resolvedPath, resolveErr := pathutil.ResolveAbsolutePath(path)
	if resolveErr != nil {
		resolvedPath = path // Fallback to original if resolution fails
	}

	// Core directory reading — handles timeout, hidden filtering, and parallel symlink resolution
	entries, err := localfs.ListDirectoryEx(ctx, resolvedPath, localfs.ListDirectoryExOptions{
		IncludeHidden: includeHidden,
		Timeout:       constants.DirectoryReadTimeout,
	})

	// If resolved path failed and it differs from original, try original path
	if err != nil && resolvedPath != path {
		entries, err = localfs.ListDirectoryEx(ctx, path, localfs.ListDirectoryExOptions{
			IncludeHidden: includeHidden,
			Timeout:       constants.DirectoryReadTimeout,
		})
	}

	// Handle errors
	if err != nil {
		warning := err.Error()
		isSlowPath := false
		if err == context.DeadlineExceeded {
			warning = fmt.Sprintf("Timeout reading directory after %v", constants.DirectoryReadTimeout)
			isSlowPath = true
		} else if err == context.Canceled {
			warning = "Operation cancelled"
		} else if strings.Contains(warning, "mount point") || strings.Contains(warning, "reparse point") ||
			strings.Contains(warning, "untrusted") {
			// User-friendly error for junction/reparse-point failures
			warning = fmt.Sprintf("Cannot access directory (may be a junction to an inaccessible drive): %v", err)
		}
		return FolderContentsDTO{
			FolderPath: path,
			Items:      []FileItemDTO{},
			Warning:    warning,
			IsSlowPath: isSlowPath,
		}
	}

	// Check for slow path (>5s) (GUI-specific warning)
	elapsed := time.Since(startTime)
	isSlowPath := elapsed > constants.SlowPathWarningThreshold

	// Convert localfs.FileEntry to FileItemDTO
	items := make([]FileItemDTO, 0, len(entries))
	for _, entry := range entries {
		items = append(items, FileItemDTO{
			ID:       entry.Path,
			Name:     entry.Name,
			IsFolder: entry.IsDir,
			Size:     entry.Size,
			ModTime:  entry.ModTime.Format(time.RFC3339),
			Path:     entry.Path,
		})
	}

	// Sort: folders first, then by name (GUI-specific ordering)
	sort.Slice(items, func(i, j int) bool {
		if items[i].IsFolder != items[j].IsFolder {
			return items[i].IsFolder
		}
		return items[i].Name < items[j].Name
	})

	result := FolderContentsDTO{
		FolderID:   path,
		FolderPath: path,
		Items:      items,
		HasMore:    false,
		IsSlowPath: isSlowPath,
	}

	if isSlowPath {
		result.Warning = fmt.Sprintf("Directory listing took %.1fs", elapsed.Seconds())
	}

	return result
}

// GetHomeDirectory returns the user's home directory.
func (a *App) GetHomeDirectory() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "/"
	}
	return home
}

// ListRemoteFolder returns the contents of a remote folder (first page only).
// Deprecated: Use ListRemoteFolderPage for paginated access.
func (a *App) ListRemoteFolder(folderID string) FolderContentsDTO {
	return a.ListRemoteFolderPage(folderID, "", 0)
}

// ListRemoteFolderPage returns a single page of remote folder contents.
// Pass empty cursor for first page, or use nextCursor from previous response.
// Pass pageSize=0 for API default.
func (a *App) ListRemoteFolderPage(folderID string, cursor string, pageSize int) FolderContentsDTO {
	fs, err := a.fileService()
	if err != nil {
		return failedListing(folderID, err)
	}

	ctx := context.Background()
	contents, err := fs.ListFolderPage(ctx, folderID, cursor, pageSize)
	if err != nil {
		return failedListing(folderID, err)
	}

	return folderContentsToDTO(contents)
}

// failedListing answers a folder listing or search that failed: no items and
// a warning that says why, so that the File Browser does not call the folder
// empty.
func failedListing(folderID string, err error) FolderContentsDTO {
	return FolderContentsDTO{FolderID: folderID, Items: []FileItemDTO{}, Warning: translateAPIError(err)}
}

// SearchRemoteFolderContents searches within a folder for files/folders matching the query.
// Pass empty cursor for first page, or use nextCursor from previous response.
// Returns paginated results similar to ListRemoteFolderPage.
func (a *App) SearchRemoteFolderContents(folderID string, searchQuery string, cursor string, pageSize int) FolderContentsDTO {
	fs, err := a.fileService()
	if err != nil {
		return failedListing(folderID, err)
	}

	ctx := context.Background()
	contents, err := fs.SearchFolderContents(ctx, folderID, searchQuery, cursor, pageSize)
	if err != nil {
		return failedListing(folderID, err)
	}

	return folderContentsToDTO(contents)
}

// ListRemoteLegacy returns a flat list of all files (legacy mode).
// Pass pageSize=0 for API default.
func (a *App) ListRemoteLegacy(cursor string, pageSize int) FolderContentsDTO {
	return a.ListRemoteLegacyWithFilters(cursor, pageSize, "", "", "", "")
}

// ListRemoteLegacyWithFilters returns a flat list of files with optional filtering.
// cursor: pass "" for first page, or nextCursor from previous response.
// pageSize: pass 0 for API default (25).
// ownerFilter: "1" for the user's own files, "2" for files shared with them,
// "0" or "" for any owner.
// searchQuery: search term for filtering by file name, "" for no search.
// sortField: "name", "size", or "created" - field to sort by.
// sortDirection: "asc" or "desc" - sort direction.
func (a *App) ListRemoteLegacyWithFilters(cursor string, pageSize int, ownerFilter string, searchQuery string, sortField string, sortDirection string) FolderContentsDTO {
	fs, err := a.fileService()
	if err != nil {
		return FolderContentsDTO{}
	}

	ordering := mapSortToOrdering(sortField, sortDirection)

	// "0" is the owner dropdown's "any owner" choice, not a server-side filter.
	// Forwarding it would send owner=0 on every legacy request.
	if ownerFilter == "0" {
		ownerFilter = ""
	}

	var options *api.FileListOptions
	if ownerFilter != "" || searchQuery != "" || sortField != "" {
		options = &api.FileListOptions{
			OwnerFilter: ownerFilter,
			SearchQuery: searchQuery,
			Ordering:    ordering,
		}
	}

	ctx := context.Background()
	contents, err := fs.ListLegacyFilesWithOptions(ctx, cursor, pageSize, options)
	if err != nil {
		return FolderContentsDTO{
			FolderPath: "Legacy Files",
			Items:      []FileItemDTO{},
			Warning:    translateAPIError(err),
		}
	}

	return folderContentsToDTO(contents)
}

// mapSortToOrdering converts frontend sort field/direction to API ordering parameter.
func mapSortToOrdering(sortField string, sortDirection string) string {
	if sortField == "" {
		return ""
	}

	var apiField string
	switch sortField {
	case "name":
		apiField = "name"
	case "size":
		apiField = "decryptedSize"
	case "created":
		apiField = "dateUploaded"
	default:
		return ""
	}

	if sortDirection == "desc" {
		return "-" + apiField
	}
	return apiField
}

// ListRemoteTrash returns a single page of the user's trash bin.
// Items include both files (with SymlinkID populated) and folder-like entries.
// Pass pageSize=0 for API default.
func (a *App) ListRemoteTrash(cursor string, pageSize int) FolderContentsDTO {
	fs, err := a.fileService()
	if err != nil {
		return FolderContentsDTO{}
	}

	ctx := context.Background()
	contents, err := fs.ListTrashBinPage(ctx, cursor, pageSize)
	if err != nil {
		return FolderContentsDTO{
			FolderID:   "trash",
			FolderPath: "Trash",
			Items:      []FileItemDTO{},
			Warning:    translateAPIError(err),
		}
	}

	dto := folderContentsToDTO(contents)
	dto.FolderID = "trash"
	return dto
}

// RecoverTrashItems restores selected trash items to their original locations.
func (a *App) RecoverTrashItems(items []FileItemDTO) DeleteResultDTO {
	return a.postTrashItems(items, true)
}

// PurgeTrashItems permanently deletes selected trash items. Irreversible.
func (a *App) PurgeTrashItems(items []FileItemDTO) DeleteResultDTO {
	return a.postTrashItems(items, false)
}

func (a *App) postTrashItems(items []FileItemDTO, recover bool) DeleteResultDTO {
	fs, err := a.fileService()
	if err != nil {
		return DeleteResultDTO{Error: err.Error(), Failed: len(items)}
	}

	serviceItems := make([]services.FileItem, len(items))
	for i, item := range items {
		serviceItems[i] = services.FileItem{
			ID:        item.ID,
			Name:      item.Name,
			IsFolder:  item.IsFolder,
			SymlinkID: item.SymlinkID,
		}
	}

	ctx := context.Background()
	var count, failed int
	if recover {
		count, failed, err = fs.RecoverTrashItems(ctx, serviceItems)
	} else {
		count, failed, err = fs.PurgeTrashItems(ctx, serviceItems)
	}

	result := DeleteResultDTO{
		Deleted: count,
		Failed:  failed,
	}
	if err != nil {
		result.Error = translateAPIError(err)
	}
	return result
}

// ValidateRemoteFolder checks that a remote folder exists and is accessible.
// Lightweight preflight check — fetches a single item from the first page.
// Does NOT use FolderCache.Get() (which fetches all pages).
func (a *App) ValidateRemoteFolder(folderID string) error {
	apiClient, err := a.apiClient()
	if err != nil {
		return err
	}
	if folderID == "" {
		return fmt.Errorf("no destination folder specified")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := apiClient.ListFolderContentsPage(ctx, folderID, "", 1); err != nil {
		return fmt.Errorf("folder not found or inaccessible: %w", err)
	}
	return nil
}

// ValidateLocalDirectory checks that a local directory exists and is a directory.
func (a *App) ValidateLocalDirectory(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("directory not found: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("path is not a directory: %s", path)
	}
	return nil
}

// CreateRemoteFolder creates a new folder.
func (a *App) CreateRemoteFolder(name string, parentID string) (string, error) {
	fs, err := a.fileService()
	if err != nil {
		return "", err
	}

	ctx := context.Background()
	folderID, err := fs.CreateFolder(ctx, name, parentID)
	return folderID, api.ExplainFolderNameTaken(err)
}

// DeleteRemoteItems moves multiple files and/or folders to the user's Trash
// (soft delete), matching the web UI. parentFolderID is the folder currently
// being viewed (the items' parent), required by the folder-scoped archive
// endpoint. Items can be recovered from the Trash view. Permanent deletion is
// handled separately by the Trash view's purge action.
func (a *App) DeleteRemoteItems(parentFolderID string, items []FileItemDTO) DeleteResultDTO {
	fs, err := a.fileService()
	if err != nil {
		return DeleteResultDTO{Error: err.Error(), Failed: len(items)}
	}

	// Convert DTOs to service items
	serviceItems := make([]services.FileItem, len(items))
	for i, item := range items {
		serviceItems[i] = services.FileItem{
			ID:       item.ID,
			Name:     item.Name,
			IsFolder: item.IsFolder,
		}
	}

	ctx := context.Background()
	archived, failed, err := fs.ArchiveItems(ctx, parentFolderID, serviceItems)

	result := DeleteResultDTO{
		Deleted: archived,
		Failed:  failed,
	}
	if err != nil {
		result.Error = err.Error()
	}
	return result
}

// GetMyLibraryFolderID returns the MyLibrary root folder ID.
func (a *App) GetMyLibraryFolderID() (string, error) {
	fs, err := a.fileService()
	if err != nil {
		return "", err
	}

	ctx := context.Background()
	return fs.GetMyLibraryFolderID(ctx)
}

// GetMyJobsFolderID returns the MyJobs root folder ID.
func (a *App) GetMyJobsFolderID() (string, error) {
	fs, err := a.fileService()
	if err != nil {
		return "", err
	}

	ctx := context.Background()
	return fs.GetMyJobsFolderID(ctx)
}

// folderContentsToDTO converts a services.FolderContents to a DTO.
func folderContentsToDTO(contents *services.FolderContents) FolderContentsDTO {
	if contents == nil {
		return FolderContentsDTO{Items: []FileItemDTO{}}
	}

	items := make([]FileItemDTO, len(contents.Items))
	for i, item := range contents.Items {
		dto := FileItemDTO{
			ID:        item.ID,
			Name:      item.Name,
			IsFolder:  item.IsFolder,
			Size:      item.Size,
			ModTime:   item.ModTime.Format(time.RFC3339),
			SymlinkID: item.SymlinkID,
			TypeCode:  item.TypeCode,
			Owner:     item.Owner,
		}

		// Format dates only if not zero
		if !item.DateInserted.IsZero() {
			dto.DateInserted = item.DateInserted.Format(time.RFC3339)
		}

		items[i] = dto
	}

	return FolderContentsDTO{
		FolderID:   contents.FolderID,
		FolderPath: contents.FolderPath,
		Items:      items,
		HasMore:    contents.HasMore,
		NextCursor: contents.NextCursor,
	}
}

// FolderDownloadResultDTO is the JSON-safe version of cli.DownloadResult.
type FolderDownloadResultDTO struct {
	FoldersCreated  int    `json:"foldersCreated"`
	FilesDownloaded int    `json:"filesDownloaded"`
	FilesSkipped    int    `json:"filesSkipped"`
	FilesFailed     int    `json:"filesFailed"`
	TotalBytes      int64  `json:"totalBytes"`
	Error           string `json:"error,omitempty"`
}

// folderDownloadAPI is the API a folder download scans with: the engine's. A
// test swaps in a fake, as for folderUploadAPI.
var folderDownloadAPI = func(a *App) *api.Client { return a.engine.API() }

// StartFolderDownload downloads a remote folder recursively to the local filesystem.
// Scans remote folder via streaming, creates local directory structure, and queues files
// to TransferService. Returns immediately. A folder's downloads begin once it is listed:
// where a file goes depends on whether another has its name.
// folderName: the display name for the folder (used as the local folder name).
// conflictMode: "merge" (replace only files whose size differs), "overwrite" (delete existing folder first), or "" (default, same as merge).
func (a *App) StartFolderDownload(folderID string, folderName string, destPath string, conflictMode string) FolderDownloadResultDTO {
	displayName := folderName
	if displayName == "" {
		displayName = folderID
	}
	emitLog := func(level events.LogLevel, msg string) {
		if a.engine != nil && a.engine.Events() != nil {
			a.engine.Events().Publish(&events.LogEvent{
				BaseEvent: events.BaseEvent{EventType: events.EventLog, Time: time.Now()},
				Level:     level,
				Message:   msg,
				Stage:     "folder-download",
				JobName:   displayName,
			})
		}
	}

	enumID := fmt.Sprintf("enum_dl_%d", time.Now().UnixNano())
	emitEnumeration := func(eventType events.EventType, foldersFound, filesFound int, bytesFound int64, isComplete bool, errMsg, phase string) {
		if a.engine != nil && a.engine.Events() != nil {
			a.engine.Events().Publish(&events.EnumerationEvent{
				BaseEvent:    events.BaseEvent{EventType: eventType, Time: time.Now()},
				ID:           enumID,
				FolderName:   displayName,
				Direction:    "download",
				FoldersFound: foldersFound,
				FilesFound:   filesFound,
				BytesFound:   bytesFound,
				IsComplete:   isComplete,
				Error:        errMsg,
				Phase:        phase,
			})
		}
	}

	startTime := time.Now()
	emitLog(events.InfoLevel, fmt.Sprintf("[TIMING] StartFolderDownload entry at %s — folder=%s dest=%s", startTime.Format("15:04:05.000"), displayName, destPath))

	if a.engine == nil {
		emitLog(events.ErrorLevel, "Engine not initialized")
		emitEnumeration(events.EventEnumerationCompleted, 0, 0, 0, true, ErrNoEngine.Error(), events.EnumPhaseError)
		return FolderDownloadResultDTO{Error: ErrNoEngine.Error()}
	}

	apiClient := folderDownloadAPI(a)
	if apiClient == nil {
		emitLog(events.ErrorLevel, "API client not configured")
		emitEnumeration(events.EventEnumerationCompleted, 0, 0, 0, true, "API client not configured", events.EnumPhaseError)
		return FolderDownloadResultDTO{Error: "API client not configured"}
	}

	ts := a.engine.TransferService()
	if ts == nil {
		emitLog(events.ErrorLevel, "TransferService not available")
		emitEnumeration(events.EventEnumerationCompleted, 0, 0, 0, true, ErrNoTransferService.Error(), events.EnumPhaseError)
		return FolderDownloadResultDTO{Error: ErrNoTransferService.Error()}
	}

	// CancelBatch() invokes scanCancel(), which cancels scanCtx and stops both scan and downloads.
	scanCtx, scanCancel := context.WithCancel(context.Background())

	// Emit enumeration started
	emitEnumeration(events.EventEnumerationStarted, 0, 0, 0, false, "", events.EnumPhaseScanning)

	if info, err := os.Stat(destPath); err != nil {
		scanCancel()
		errMsg := fmt.Sprintf("Download destination not found: %s", err.Error())
		emitLog(events.ErrorLevel, errMsg)
		emitEnumeration(events.EventEnumerationCompleted, 0, 0, 0, true, errMsg, events.EnumPhaseError)
		return FolderDownloadResultDTO{Error: errMsg}
	} else if !info.IsDir() {
		scanCancel()
		errMsg := fmt.Sprintf("Download destination is not a directory: %s", destPath)
		emitLog(events.ErrorLevel, errMsg)
		emitEnumeration(events.EventEnumerationCompleted, 0, 0, 0, true, errMsg, events.EnumPhaseError)
		return FolderDownloadResultDTO{Error: errMsg}
	}

	// Create root output directory
	rootFolderName := folderName
	if rootFolderName == "" {
		rootFolderName = folderID
	}
	// Validate folder name from API to prevent path traversal
	if err := validation.ValidateFilename(rootFolderName); err != nil {
		scanCancel()
		emitLog(events.ErrorLevel, fmt.Sprintf("Invalid folder name from API: %s", err.Error()))
		emitEnumeration(events.EventEnumerationCompleted, 0, 0, 0, true, "Invalid folder name: "+err.Error(), events.EnumPhaseError)
		return FolderDownloadResultDTO{Error: "Invalid folder name: " + err.Error()}
	}
	rootOutputDir := filepath.Join(destPath, rootFolderName)

	// Handle conflict mode for existing directories
	if conflictMode == "overwrite" {
		if info, err := os.Stat(rootOutputDir); err == nil && info.IsDir() {
			emitLog(events.InfoLevel, fmt.Sprintf("Overwrite mode: removing existing folder %s", rootOutputDir))
			if err := os.RemoveAll(rootOutputDir); err != nil {
				scanCancel()
				emitLog(events.ErrorLevel, fmt.Sprintf("Failed to remove existing folder: %s", err.Error()))
				emitEnumeration(events.EventEnumerationCompleted, 0, 0, 0, true, "Failed to remove existing folder: "+err.Error(), events.EnumPhaseError)
				return FolderDownloadResultDTO{Error: "Failed to remove existing folder: " + err.Error()}
			}
		}
	}

	policy := paths.AppFolder
	if conflictMode != "merge" && conflictMode != "" {
		policy.File = paths.Replace
	}

	if err := os.MkdirAll(rootOutputDir, 0755); err != nil {
		scanCancel() // Release context resources on early return
		reason := "Failed to create root folder: " + explainMkdirError(rootOutputDir, err).Error()
		emitLog(events.ErrorLevel, reason)
		emitEnumeration(events.EventEnumerationCompleted, 0, 0, 0, true, reason, events.EnumPhaseError)
		return FolderDownloadResultDTO{Error: reason}
	}

	inthttp.WarmupProxyIfNeeded(scanCtx, apiClient.GetConfig())

	// Pre-warm credentials synchronously before scan starts. This eliminates 2-5s of
	// credential lock contention on the first download, since the warm-up and the
	// download both take the credential manager's lock.
	emitLog(events.InfoLevel, fmt.Sprintf("[TIMING] Starting credential pre-warm — elapsed=%s", time.Since(startTime)))
	ts.WarmCredentialCache(scanCtx)
	emitLog(events.InfoLevel, fmt.Sprintf("[TIMING] Credential pre-warm complete — elapsed=%s", time.Since(startTime)))

	emitLog(events.InfoLevel, fmt.Sprintf("Scanning folder '%s' for files to download...", displayName))
	// No enumeration progress events during scan — the batch row handles progress display.
	// Emitting EventEnumerationProgress here would cause a phantom "Scanning" row flash
	// when reconciliation removes the enumeration and the event re-creates it.
	emitLog(events.InfoLevel, fmt.Sprintf("[TIMING] Starting ScanRemoteFolderStreaming — elapsed=%s", time.Since(startTime)))
	scanEventCh, scanErrCh := scan.ScanRemoteFolderStreaming(scanCtx, apiClient, folderID, nil)

	// Create request channel for streaming batch
	requestCh := make(chan services.TransferRequest, constants.DispatchChannelBuffer)

	// Mark scan in progress for TotalKnown tracking
	ts.GetQueue().MarkBatchScanInProgress(enumID, true)

	// Start streaming download batch (workers start consuming immediately)
	// Pass scanCancel so CancelBatch() cancels scanCtx, stopping both scan and downloads.
	if err := ts.StartStreamingDownloadBatch(scanCtx, requestCh, enumID, displayName, "FileBrowser", scanCancel); err != nil {
		scanCancel() // Stop scan goroutines on batch start failure
		emitLog(events.ErrorLevel, fmt.Sprintf("Failed to start streaming batch: %s", err.Error()))
		close(requestCh)
		ts.GetQueue().MarkBatchScanInProgress(enumID, false)
		emitEnumeration(events.EventEnumerationCompleted, 0, 0, 0, true, err.Error(), events.EnumPhaseError)
		return FolderDownloadResultDTO{Error: err.Error()}
	}

	// When flatten_job_download is enabled, strip the leading "Input"/"Output"
	// job subfolder segment so a downloaded job folder mirrors the auto-download
	// layout (files directly under the job folder) instead of the platform's
	// Input/ + Output/ split. Default false keeps the existing behavior.
	flattenJobDownload := a.settings().FlattenJobDownload

	// Scan-consumer goroutine — owns requestCh, closes it on all exit paths.
	go func() {
		defer close(requestCh)

		var completionOnce sync.Once
		emitCompletion := func(folders, files int, bytes int64, errMsg string) {
			completionOnce.Do(func() {
				phase := events.EnumPhaseComplete
				if errMsg != "" {
					phase = events.EnumPhaseError
				}
				ts.GetQueue().MarkBatchScanInProgress(enumID, false)
				emitEnumeration(events.EventEnumerationCompleted, folders, files, bytes, true, errMsg, phase)
			})
		}
		// Safety net: ensure completion is emitted even on panic
		defer emitCompletion(0, 0, 0, "scan goroutine exited unexpectedly")

		var foldersCreated, foldersFailed int
		var filesQueued int // the files found, less those kept
		var totalBytes int64
		firstScanEvent := true

		// dispatch places files found by the scan and queues their downloads. It
		// returns false when the scan was cancelled.
		dispatch := func(found []scan.RemoteFileTask) bool {
			files := placeFolderFiles(found, rootOutputDir, flattenJobDownload)
			if renamed := policy.Place(files); renamed > 0 {
				emitLog(events.WarnLevel, paths.CollisionNotice(renamed))
			}
			for i, file := range files {
				place, refusal := policy.Decide(file)
				if refusal != nil {
					emitLog(events.WarnLevel, refusal.Error())
					ts.RecordRefusedDownload(enumID, displayName, file.LocalName(), file.FileID, place.Path, refusal)
					totalBytes -= file.Size
					ts.GetQueue().UpdateBatchDiscovered(enumID, filesQueued, totalBytes)
					continue
				}
				if place.Keep {
					filesQueued--
					totalBytes -= file.Size
					ts.GetQueue().UpdateBatchDiscovered(enumID, filesQueued, totalBytes)
					continue
				}
				select {
				case requestCh <- services.TransferRequest{
					Type:       services.TransferTypeDownload,
					Source:     file.FileID,
					Dest:       place.Path,
					Name:       file.LocalName(),
					Size:       file.Size,
					BatchID:    enumID,
					BatchLabel: displayName,
					FileInfo:   found[i].CloudFile,
				}:
				case <-scanCtx.Done():
					return false
				}
			}
			return true
		}

		// The files of a folder wait until nothing more can land in its local
		// folder: it and those above it are listed whole, and none of them has
		// a twin whose name differs only in case. The rest, and all files when
		// the split is dropped, wait for the scan to end.
		held := map[string][]scan.RemoteFileTask{} // by remote folder, "." for the root
		listed := map[string]bool{}
		sameFolder := map[string]int{} // remote folders by local path, case-folded
		settled := func(dir string) bool {
			for ; listed[dir] && sameFolder[strings.ToLower(dir)] <= 1; dir = filepath.Dir(dir) {
				if dir == "." {
					return true
				}
			}
			return false
		}

		for event := range scanEventCh {
			if firstScanEvent {
				emitLog(events.InfoLevel, fmt.Sprintf("[TIMING] First scan event received — elapsed=%s", time.Since(startTime)))
				firstScanEvent = false
			}
			if event.Folder != nil {
				relPath := event.Folder.RelativePath
				sameFolder[strings.ToLower(relPath)]++
				if flattenJobDownload {
					relPath = stripJobIOPrefix(relPath)
				}
				// A folder whose only purpose was the Input/Output level collapses
				// to empty after stripping — nothing to create for it.
				if flattenJobDownload && relPath == "" {
					continue
				}
				// Validate folder path to prevent path traversal
				if localPath, err := resolveSafeDownloadPath(relPath, rootOutputDir); err != nil {
					emitLog(events.WarnLevel, fmt.Sprintf("Skipping folder with invalid path %q: %s", relPath, err.Error()))
				} else if err := os.MkdirAll(localPath, 0755); err != nil {
					// A failed row: a folder without files has no other to show it.
					err = fmt.Errorf("folder not created: %w", explainMkdirError(localPath, err))
					emitLog(events.WarnLevel, err.Error())
					ts.RecordRefusedDownload(enumID, displayName, event.Folder.Name, "", localPath, err)
					foldersFailed++
				} else {
					foldersCreated++
				}
			}
			if event.File != nil {
				dir := "."
				if !flattenJobDownload {
					dir = filepath.Dir(event.File.RelativePath)
				}
				held[dir] = append(held[dir], *event.File)
				filesQueued++
				totalBytes += event.File.Size
				// Update discovered totals immediately at file discovery
				// for accurate progress denominator (symmetric with upload path).
				ts.GetQueue().UpdateBatchDiscovered(enumID, filesQueued, totalBytes)
			}
			if event.Listed != nil && !flattenJobDownload {
				listed[filepath.Clean(*event.Listed)] = true
				for dir, files := range held {
					if !settled(dir) {
						continue
					}
					delete(held, dir)
					if !dispatch(files) {
						emitCompletion(foldersCreated, filesQueued, totalBytes, "")
						return
					}
				}
			}
		}

		emitLog(events.InfoLevel, fmt.Sprintf("[TIMING] Scan loop exited — folders=%d files=%d elapsed=%s", foldersCreated, filesQueued, time.Since(startTime)))

		// Check for scan errors
		var scanErr error
		select {
		case scanErr = <-scanErrCh:
		default:
		}

		// Only report as error if we weren't cancelled — cancel is clean termination.
		// What the scan found before it failed is still downloaded.
		if scanCtx.Err() != nil {
			emitCompletion(foldersCreated, filesQueued, totalBytes, "")
			return
		}
		if scanErr != nil {
			emitLog(events.ErrorLevel, fmt.Sprintf("Scan error: %s", scanErr.Error()))
		}

		waiting := slices.Concat(slices.Collect(maps.Values(held))...)
		if flattenJobDownload {
			slices.SortStableFunc(waiting, bySplit)
		}
		if !dispatch(waiting) {
			emitCompletion(foldersCreated, filesQueued, totalBytes, "")
			return
		}

		if scanErr != nil {
			// A failed row, or the Transfers tab shows the files found as the
			// whole download, finished. It has no file ID: no retry of one file
			// brings the rest. The batch's end decides whether to offer a report.
			ts.RecordRefusedDownload(enumID, displayName, displayName, "", rootOutputDir,
				fmt.Errorf("files are missing, because the folder could not be listed to its end; download it again to get them: %w", scanErr))
			emitCompletion(foldersCreated, filesQueued, totalBytes, scanErr.Error())
			return
		}

		// Anchor a zero-file download so the Transfers row survives CleanupBatch.
		// The scan succeeded; the folder simply had no files. Without this, the
		// batch would vanish from the Transfers tab, unlike every other completed
		// transfer (see RegisterEmptyBatchPlaceholder).
		//
		// Only when the scan wasn't cancelled: the placeholder is a COMPLETED
		// task, so it made a cancelled download render as a finished one.
		if filesQueued == 0 && foldersFailed == 0 && scanCtx.Err() == nil {
			ts.RegisterEmptyBatchPlaceholder(enumID, displayName, "download")
		}

		emitLog(events.InfoLevel, fmt.Sprintf("Scan complete: %d folders, %d files (%.2f MB). Downloads in progress.",
			foldersCreated, filesQueued, float64(totalBytes)/(1024*1024)))
		emitCompletion(foldersCreated, filesQueued, totalBytes, "")
	}()

	// Return immediately — scan and downloads proceed in background
	return FolderDownloadResultDTO{
		FoldersCreated:  1, // Root folder created synchronously
		FilesDownloaded: 0, // Streaming — files are being discovered/queued
	}
}

// bySplit orders a flattened download's files so that every clash is settled
// the same way, whatever order the scan met them in: a file that is not moved
// takes its path first, then an Output file, then an Input file.
func bySplit(a, b scan.RemoteFileTask) int {
	rank := func(file scan.RemoteFileTask) int {
		_, split := jobIOMove(file.RelativePath)
		return slices.Index([]string{"", "output", "input"}, split)
	}
	return rank(a) - rank(b)
}

// placeFolderFiles returns where each file of a scanned folder goes under root,
// or why it goes nowhere: a failed row with the reason, and no transfer.
//
// With flatten, which drops a job folder's Input/Output split, the files come
// in bySplit's order. Input/x and Output/x then come to one local file. The
// first keeps the path. The other's row keeps its split path, which no download
// takes, so a retry cannot write over the file that took the path. Case is
// folded, as Windows and macOS file systems fold it by default.
func placeFolderFiles(found []scan.RemoteFileTask, root string, flatten bool) []paths.FileForDownload {
	type claim struct{ from, split string } // the remote path of the first file to take a local one, and jobIOMove's half of the split
	claims := map[string]claim{}
	files := make([]paths.FileForDownload, len(found))
	for i, task := range found {
		file := &files[i]
		*file = paths.FileForDownload{FileID: task.FileID, Name: task.Name, LocalPath: root, Size: task.Size}
		if task.Err != nil {
			file.Refused = reporting.UsageError(task.Err) // the user's to fix on the platform, never a report
			continue
		}
		relPath, split := task.RelativePath, ""
		if flatten {
			relPath, split = jobIOMove(relPath)
		}
		// Validate file path to prevent path traversal
		localPath, err := resolveSafeDownloadPath(relPath, root)
		if err != nil {
			file.Refused = err
			continue
		}
		file.LocalPath = localPath
		if !flatten {
			continue
		}
		key := strings.ToLower(localPath)
		if first, taken := claims[key]; !taken {
			claims[key] = claim{task.RelativePath, split}
		} else if split != first.split {
			file.Refused = reporting.UsageError(fmt.Errorf("file %s not downloaded: without the Input/Output split it lands on the same local file as %s",
				validation.Quote(task.RelativePath), validation.Quote(first.from)))
			file.LocalPath, _ = resolveSafeDownloadPath(task.RelativePath, root)
		}
	}
	return files
}

// FolderUploadResultDTO is the JSON-safe version of cli.UploadResult.
type FolderUploadResultDTO struct {
	FoldersCreated int    `json:"foldersCreated"`
	FilesQueued    int    `json:"filesQueued"`
	TotalBytes     int64  `json:"totalBytes"`
	MergedInto     string `json:"mergedInto,omitempty"` // Name of existing folder we merged into (empty if new folder created)
	Error          string `json:"error,omitempty"`
}

// FolderExistsCheckDTO returns info about whether a folder with the given name exists.
type FolderExistsCheckDTO struct {
	Exists   bool   `json:"exists"`             // True if a visible folder with this name exists
	FolderID string `json:"folderId,omitempty"` // ID of existing folder (if found)
	Error    string `json:"error,omitempty"`    // Error message if check failed
}

// LocalFolderExistsCheckDTO returns info about whether a local folder exists.
type LocalFolderExistsCheckDTO struct {
	Exists bool   `json:"exists"`
	Error  string `json:"error,omitempty"`
}

// CheckLocalFolderExists checks if a local folder with the given name already exists
// at the destination path. Used to show conflict dialog before folder download.
func (a *App) CheckLocalFolderExists(folderName string, destPath string) LocalFolderExistsCheckDTO {
	fullPath := filepath.Join(destPath, folderName)
	info, err := os.Stat(fullPath)
	if err != nil {
		if os.IsNotExist(err) {
			return LocalFolderExistsCheckDTO{Exists: false}
		}
		return LocalFolderExistsCheckDTO{Error: fmt.Sprintf("Failed to check path: %s", err.Error())}
	}
	if !info.IsDir() {
		return LocalFolderExistsCheckDTO{Error: fmt.Sprintf("Path exists but is a file, not a folder: %s", fullPath)}
	}
	return LocalFolderExistsCheckDTO{Exists: true}
}

// CheckFoldersExistForUpload checks if multiple folders with the given names already exist
// in the destination folder. Uses a shared FolderCache so that parent folder contents are
// fetched once instead of once per folder.
func (a *App) CheckFoldersExistForUpload(folderNames []string, parentFolderID string) []FolderExistsCheckDTO {
	ctx := context.Background()
	results := make([]FolderExistsCheckDTO, len(folderNames))

	apiClient, err := a.apiClient()
	if err != nil {
		for i := range results {
			results[i] = FolderExistsCheckDTO{Error: err.Error()}
		}
		return results
	}

	// Single shared cache — parent folder contents fetched once for all checks
	cache := folder.NewFolderCache()
	for i, name := range folderNames {
		folderID, exists, err := folder.CheckFolderExists(ctx, apiClient, cache, parentFolderID, name)
		if err != nil {
			results[i] = FolderExistsCheckDTO{Error: "Failed to check folder: " + err.Error()}
		} else {
			results[i] = FolderExistsCheckDTO{
				Exists:   exists,
				FolderID: folderID,
			}
		}
	}

	return results
}

// folderUploadAPI is the API a folder upload runs against: the engine's. A test
// swaps in a fake, since the engine's own client reaches only the platform.
var folderUploadAPI = func(a *App) *api.Client { return a.engine.API() }

// StartFolderUpload uploads a local folder recursively to the Rescale platform.
// Creates remote folder structure (merge mode: reuses existing folders), scans local
// files, and queues them to TransferService. Returns immediately — scan and uploads
// proceed in background.
func (a *App) StartFolderUpload(localPath string, destFolderID string, uploadTags []string) (result FolderUploadResultDTO) {
	displayName := filepath.Base(localPath)
	a.logInfo("folder-upload", fmt.Sprintf("Starting folder upload: %s", displayName))

	enumID := fmt.Sprintf("enum_ul_%d", time.Now().UnixNano())
	emitEnumeration := func(eventType events.EventType, foldersFound, filesFound int, bytesFound int64, isComplete bool, errMsg string, statusMessage string, phase string) {
		if a.engine != nil && a.engine.Events() != nil {
			a.engine.Events().Publish(&events.EnumerationEvent{
				BaseEvent:     events.BaseEvent{EventType: eventType, Time: time.Now()},
				ID:            enumID,
				FolderName:    displayName,
				Direction:     "upload",
				FoldersFound:  foldersFound,
				FilesFound:    filesFound,
				BytesFound:    bytesFound,
				IsComplete:    isComplete,
				Error:         errMsg,
				StatusMessage: statusMessage,
				Phase:         phase,
			})
		}
	}

	emitLog := func(level events.LogLevel, msg string) {
		if a.engine != nil && a.engine.Events() != nil {
			a.engine.Events().Publish(&events.LogEvent{
				BaseEvent: events.BaseEvent{EventType: events.EventLog, Time: time.Now()},
				Level:     level,
				Message:   msg,
				Stage:     "folder-upload",
				JobName:   displayName,
			})
		}
	}

	// Deferred completion — ensures EventEnumerationCompleted is emitted on ALL exit paths.
	// The result's error quotes the API's, which can quote credentials.
	completionEmitted := false
	var deferredError string
	defer func() {
		result.Error = reporting.RedactSecrets(result.Error)
		if !completionEmitted {
			phase := events.EnumPhaseComplete
			if deferredError != "" {
				phase = events.EnumPhaseError
			}
			emitEnumeration(events.EventEnumerationCompleted, 0, 0, 0, true, deferredError, "", phase)
		}
	}()

	if a.engine == nil {
		a.logError("folder-upload", "Engine not initialized")
		deferredError = ErrNoEngine.Error()
		return FolderUploadResultDTO{Error: ErrNoEngine.Error()}
	}

	// Get API client from engine
	apiClient := folderUploadAPI(a)
	if apiClient == nil {
		deferredError = "API client not configured"
		return FolderUploadResultDTO{Error: "API client not configured"}
	}

	// Get TransferService for queueing file uploads
	ts := a.engine.TransferService()
	if ts == nil {
		deferredError = ErrNoTransferService.Error()
		return FolderUploadResultDTO{Error: ErrNoTransferService.Error()}
	}

	// Validate local path
	fileInfo, err := os.Stat(localPath)
	if err != nil {
		deferredError = "Failed to access directory: " + err.Error()
		return FolderUploadResultDTO{Error: deferredError}
	}
	if !fileInfo.IsDir() {
		deferredError = "Path is not a directory: " + localPath
		return FolderUploadResultDTO{Error: deferredError}
	}

	// Resolve symlinks in root path so WalkStream operates on the real directory.
	// IMPORTANT: Do NOT overwrite localPath — it's used for display name (rootFolderName)
	// and user-facing messages. Only use resolvedLocalPath for filesystem operations.
	resolvedLocalPath, err := pathutil.ResolveAbsolutePath(localPath)
	if err != nil {
		deferredError = "Failed to resolve directory path: " + err.Error()
		return FolderUploadResultDTO{Error: deferredError}
	}

	// The GUI's logger, which keeps credentials off stderr
	logger := wailsLogger
	ctx := context.Background()

	inthttp.WarmupProxyIfNeeded(ctx, apiClient.GetConfig())

	// Pre-warm credentials synchronously — eliminates credential lock contention.
	ts.WarmCredentialCache(ctx)

	emitEnumeration(events.EventEnumerationStarted, 0, 0, 0, false, "", "", events.EnumPhaseScanning)

	// Get parent folder ID (default to My Library if empty)
	parentID := destFolderID
	if parentID == "" {
		folders, err := apiClient.GetRootFolders(ctx)
		if err != nil {
			deferredError = err.Error()
			if a.reporter != nil {
				a.reporter.Report(err, reporting.CategoryTransfer, "folder_upload")
			}
			return FolderUploadResultDTO{Error: "Failed to get root folders: " + err.Error()}
		}
		parentID = folders.MyLibrary
	}

	// Validate destination folder exists before starting heavy work
	if parentID != "" {
		valCtx, valCancel := context.WithTimeout(ctx, 30*time.Second)
		if _, err := apiClient.ListFolderContentsPage(valCtx, parentID, "", 1); err != nil {
			valCancel()
			deferredError = fmt.Sprintf("Destination folder not found or inaccessible: %s", err.Error())
			if a.reporter != nil {
				a.reporter.Report(err, reporting.CategoryTransfer, "folder_upload")
			}
			return FolderUploadResultDTO{Error: deferredError}
		}
		valCancel()
	}

	// Initialize folder cache for API call optimization
	cache := folder.NewFolderCache()

	// Create or get root folder (merge mode: use existing if it exists)
	rootFolderName := filepath.Base(localPath)
	a.logInfo("folder-upload", fmt.Sprintf("Checking if folder '%s' exists in parent %s...", rootFolderName, parentID))
	rootFolderID, exists, err := folder.CheckFolderExists(ctx, apiClient, cache, parentID, rootFolderName)
	if err != nil {
		a.logError("folder-upload", fmt.Sprintf("Failed to check root folder: %v", err))
		deferredError = "Failed to check root folder: " + err.Error()
		return FolderUploadResultDTO{Error: deferredError}
	}
	a.logInfo("folder-upload", fmt.Sprintf("Folder check complete: exists=%v, id=%s", exists, rootFolderID))

	foldersCreated := 0
	mergedIntoFolder := ""
	if !exists {
		a.logInfo("folder-upload", fmt.Sprintf("Creating root folder '%s'...", rootFolderName))
		rootFolderID, err = apiClient.CreateFolder(ctx, rootFolderName, parentID)
		if err != nil {
			// The name is taken: by a folder another upload created since the
			// check, which this one merges into, or by a folder in Trash.
			if api.IsFolderNameTakenError(err) {
				a.logWarn("folder-upload", fmt.Sprintf("Folder '%s' already exists, checking if visible...", rootFolderName))
				cache.Invalidate(parentID)
				existingID, found, findErr := folder.CheckFolderExists(ctx, apiClient, cache, parentID, rootFolderName)
				if findErr != nil {
					a.logError("folder-upload", fmt.Sprintf("Failed to find existing folder: %v", findErr))
				}
				if !found {
					deferredError = "Failed to create folder '" + rootFolderName + "': " + api.ExplainFolderNameTaken(err).Error()
					a.logError("folder-upload", deferredError)
					return FolderUploadResultDTO{Error: deferredError}
				}
				rootFolderID = existingID
				mergedIntoFolder = rootFolderName
				a.logInfo("folder-upload", fmt.Sprintf("Found existing folder '%s' (ID: %s) - uploading files into it", rootFolderName, rootFolderID))
			} else {
				a.logError("folder-upload", fmt.Sprintf("Failed to create root folder: %v", err))
				deferredError = translateAPIError(err)
				return FolderUploadResultDTO{Error: "Failed to create folder: " + translateAPIError(err)}
			}
		} else {
			a.logInfo("folder-upload", fmt.Sprintf("Created root folder with ID: %s", rootFolderID))
			foldersCreated++
		}
	} else {
		mergedIntoFolder = rootFolderName
		a.logInfo("folder-upload", fmt.Sprintf("Found existing folder '%s' (ID: %s) - uploading files into it", rootFolderName, rootFolderID))
	}

	// Populate cache for root folder
	if _, err := cache.Get(ctx, apiClient, rootFolderID); err != nil {
		logger.Warn().Err(err).Str("folderID", rootFolderID).Msg("Failed to warm cache for root folder")
	}

	uploadCtx, uploadCancel := context.WithCancel(context.Background())

	requestCh := make(chan services.TransferRequest, constants.DispatchChannelBuffer)

	// Mark scan in progress + start streaming upload batch
	ts.GetQueue().MarkBatchScanInProgress(enumID, true)

	if err := ts.StartStreamingUploadBatch(uploadCtx, requestCh, enumID, displayName, "FileBrowser", uploadCancel); err != nil {
		uploadCancel()
		close(requestCh)
		ts.GetQueue().MarkBatchScanInProgress(enumID, false)
		deferredError = "Failed to start streaming batch: " + err.Error()
		return FolderUploadResultDTO{Error: deferredError}
	}

	var completionOnce sync.Once
	emitCompletion := func(foldersFound, filesFound int, bytesFound int64, errMsg string) {
		completionOnce.Do(func() {
			phase := events.EnumPhaseComplete
			if errMsg != "" {
				phase = events.EnumPhaseError
			}
			emitEnumeration(events.EventEnumerationCompleted,
				foldersFound, filesFound, bytesFound, true, errMsg, "", phase)
		})
	}

	// Skip-entry counter shared between OnSkippedEntry (drain goroutine) and
	// OnOrchestratorDone. Atomic for memory safety; the orchestrator's
	// skipDrainWG.Wait() before OnOrchestratorDone guarantees this is the final
	// count by the time the post-walk decision logic runs.
	var skipCount atomic.Int64
	// Counted and read on the orchestrator's goroutine.
	unreadable := 0 // folders
	unmapped := 0   // files whose folder was not created on Rescale

	// logCapped logs the nth message of its kind. A tree can give thousands: the
	// Activity tab gets ten and a line that says so, interlink.log all of them.
	logCapped := func(n int, level, kind, msg string) {
		if n <= 10 {
			a.log(level, "folder-upload", msg)
			return
		}
		if n == 11 {
			a.log(level, "folder-upload", fmt.Sprintf(
				"Further %s messages suppressed in Activity Logs — see interlink.log for full list (best-effort).", kind))
		}
		WriteToLogFile(level, "folder-upload", msg)
	}

	// failRow shows a folder that is missing files as a failed row, as a file that
	// cannot be read gets. It has no source, since a retry can upload a file but
	// not a folder.
	failRow := func(name string, err error) {
		queue := ts.GetQueue()
		task := queue.TrackTransferWithBatch(name, 0, transfer.TaskTypeUpload, "", "", services.SourceLabelFileBrowser, enumID, displayName)
		queue.Fail(task.ID, err)
	}

	_, _ = folder.RunOrchestrator(uploadCtx,
		folder.OrchestratorConfig{
			RootPath:          resolvedLocalPath, // Use resolved path for filesystem walk
			RootRemoteID:      rootFolderID,
			IncludeHidden:     true,
			FolderConcurrency: constants.DefaultFolderConcurrency,
			ConflictMode:      folder.ConflictMergeAll,
			ConflictPrompt:    nil, // GUI: always merge, no interactive prompt
			Logger:            logger,
			APIClient:         apiClient,
			Cache:             cache,
		},
		folder.OrchestratorCallbacks[services.TransferRequest]{
			OnSkippedEntry: func(entry localfs.FileEntry) {
				n := skipCount.Add(1)
				ts.GetQueue().IncrementBatchSkipped(enumID, 1)
				logCapped(int(n), "WARN", "skip", entry.SkipMessage(entry.Path))
			},
			OnUnreadableFolder: func(dir localfs.FileEntry) {
				unreadable++
				logCapped(unreadable, "ERROR", "unreadable folder", fmt.Sprintf("Folder %s: %v", dir.Path, dir.Err))
				failRow(dir.Name, dir.Err)
			},
			OnFileDiscovered: func(snap folder.ProgressSnapshot) {
				// Update discovered totals on every file so the polling path always has an accurate count.
				ts.GetQueue().UpdateBatchDiscovered(enumID, snap.TotalFiles, snap.TotalBytes)
				// Enumeration events emitted every 100 files to limit event volume.
				if snap.TotalFiles%100 == 0 || snap.TotalFiles == 1 {
					emitEnumeration(events.EventEnumerationProgress,
						snap.TotalDirs, snap.TotalFiles, snap.TotalBytes, false, "",
						fmt.Sprintf("Scanning local files... (%d found)", snap.TotalFiles),
						events.EnumPhaseScanning)
				}
			},
			OnFolderReady: func(snap folder.ProgressSnapshot, localPath, remoteID string) {
				// Emit folder creation progress every 3 folders
				if snap.TotalDirs%3 == 0 || snap.TotalDirs == 1 {
					emitEnumeration(events.EventEnumerationProgress,
						snap.TotalDirs, snap.TotalFiles, snap.TotalBytes, false, "",
						fmt.Sprintf("Creating remote folders... (%d created)", snap.TotalDirs),
						events.EnumPhaseCreatingFolders)
				}
			},
			BuildItem: func(file localfs.FileEntry, remoteFolderID, rootPath string) services.TransferRequest {
				return services.TransferRequest{
					Type:        services.TransferTypeUpload,
					Source:      file.Path,
					Dest:        remoteFolderID,
					Name:        file.Name,
					Size:        file.Size,
					SourceLabel: services.SourceLabelFileBrowser,
					BatchID:     enumID,
					BatchLabel:  displayName,
					Tags:        uploadTags,
				}
			},
			OnUnmappedFiles: func(parentDir string, count int) {
				unmapped += count
				emitLog(events.WarnLevel, fmt.Sprintf("Skipping %d files in unmapped folder: %s", count, parentDir))
			},
			OnOrchestratorDone: func(r *folder.OrchestratorResult) {
				// Mark scan complete when discovery count is final, BEFORE dispatcher
				// drains (which blocks for minutes).
				ts.GetQueue().MarkBatchScanInProgress(enumID, false)

				// Final update of discovered totals
				ts.GetQueue().UpdateBatchDiscovered(enumID, r.DiscoveredFiles, r.DiscoveredBytes)

				errMsg := ""
				failure := r.WalkError
				if r.WalkError != nil {
					emitLog(events.ErrorLevel, fmt.Sprintf("Walk error: %v", r.WalkError))
					errMsg = r.WalkError.Error()
				}
				if r.FolderError != nil {
					folderErr := api.ExplainFolderNameTaken(r.FolderError)
					emitLog(events.ErrorLevel, fmt.Sprintf("Folder creation error: %v", folderErr))
					if errMsg == "" {
						errMsg = "Folder creation failed: " + folderErr.Error()
						failure = folderErr
					}
				} else {
					emitLog(events.InfoLevel, fmt.Sprintf("Created %d remote folders", r.FoldersCreated))
				}
				queued := r.DiscoveredFiles - unmapped
				emitLog(events.InfoLevel, fmt.Sprintf("%d of %d discovered files queued for upload", queued, r.DiscoveredFiles))

				// Finish bookend: a.logInfo writes to BOTH Activity tab AND interlink.log,
				// giving customer support an authoritative file-log record of every folder
				// upload outcome (including skip-only and empty-folder cases).
				skips := int(skipCount.Load())
				outcome := fmt.Sprintf("%d files queued", queued)
				if unmapped > 0 {
					outcome += fmt.Sprintf(", at least %d not uploaded", unmapped) // the failure stopped the scan
				}
				if skips > 0 {
					outcome += fmt.Sprintf(", %d items skipped", skips)
				}
				if unreadable > 0 {
					outcome += fmt.Sprintf(", %d folder(s) could not be read", unreadable)
				}
				switch {
				case r.Cancelled || uploadCtx.Err() != nil:
					// Cancelled mid-scan. The counters are partial, so neither the
					// "empty folder" reading nor a placeholder anchor applies: the
					// placeholder is a COMPLETED task and would render a cancelled
					// upload as a finished one.
					a.logInfo("folder-upload", fmt.Sprintf(
						"Folder upload cancelled: %s — %d files queued before cancel, %d items skipped",
						displayName, queued, skips))
				case failure != nil:
					// The files that had a folder to go to would read as the whole
					// upload, finished, and none at all as an empty folder.
					a.logError("folder-upload", fmt.Sprintf("Folder upload incomplete: %s — %s", displayName, outcome))
					failRow(displayName, fmt.Errorf("the folder was not uploaded in full (%s): %w", outcome, failure))
				case r.DiscoveredFiles > 0 || skips > 0 || unreadable > 0:
					a.logInfo("folder-upload", fmt.Sprintf("Folder upload finished: %s — %s", displayName, outcome))
					// Anchor a batch of skips alone with a placeholder task so the
					// Transfers row survives CleanupBatch and the user can see the
					// transaction. A folder that could not be read has a row already.
					if r.DiscoveredFiles == 0 && unreadable == 0 {
						ts.RegisterSkipPlaceholderTask(enumID, displayName)
					}
				default:
					a.logInfo("folder-upload", fmt.Sprintf(
						"Folder upload finished: %s — empty folder, no files to upload",
						displayName))
					// Anchor the empty upload so its Transfers row survives CleanupBatch,
					// symmetric with the empty-download case (see RegisterEmptyBatchPlaceholder).
					ts.RegisterEmptyBatchPlaceholder(enumID, displayName, "upload")
				}

				emitCompletion(r.DiscoveredDirs, r.DiscoveredFiles, r.DiscoveredBytes, errMsg)
			},
		},
		requestCh,
	)

	// Orchestrator owns completion via OnOrchestratorDone — prevent deferred emitter
	completionEmitted = true

	// Return immediately — files are discovered asynchronously.
	// Frontend already handles !totalKnown state. Batch events drive UI updates.
	return FolderUploadResultDTO{
		FoldersCreated: foldersCreated,
		FilesQueued:    0,
		TotalBytes:     0,
		MergedInto:     mergedIntoFolder,
	}
}

// LocalFileInfoDTO contains information about a local file or directory.
type LocalFileInfoDTO struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	IsDir     bool   `json:"isDir"`
	Size      int64  `json:"size"`      // For files: file size; for dirs: total size of contents
	FileCount int    `json:"fileCount"` // For dirs: number of files inside; for files: 0
	ModTime   string `json:"modTime"`
	Error     string `json:"error,omitempty"`
}

// GetLocalFilesInfo returns file information for a list of paths.
// For directories, it calculates total size and file count recursively.
func (a *App) GetLocalFilesInfo(paths []string) []LocalFileInfoDTO {
	results := make([]LocalFileInfoDTO, len(paths))

	for i, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			results[i] = LocalFileInfoDTO{
				Path:  path,
				Name:  filepath.Base(path),
				Error: err.Error(),
			}
			continue
		}

		dto := LocalFileInfoDTO{
			Path:    path,
			Name:    info.Name(),
			IsDir:   info.IsDir(),
			ModTime: info.ModTime().Format(time.RFC3339),
		}

		if info.IsDir() {
			// Calculate total size and file count for directories
			totalSize, fileCount := calculateDirStats(path)
			dto.Size = totalSize
			dto.FileCount = fileCount
		} else {
			dto.Size = info.Size()
			dto.FileCount = 0
		}

		results[i] = dto
	}

	return results
}

// calculateDirStats recursively calculates total size and file count for a directory.
func calculateDirStats(dirPath string) (totalSize int64, fileCount int) {
	filepath.Walk(dirPath, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // Continue on error
		}
		if !info.IsDir() {
			totalSize += info.Size()
			fileCount++
		}
		return nil
	})
	return
}
