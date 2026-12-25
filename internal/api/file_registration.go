package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	nethttp "net/http"
	"strings"
	"time"

	"github.com/rescale/rescale-int/internal/models"
)

// registerFileAttempts bounds the reconcile-then-retry loop in RegisterFile.
// Each round costs a listing of the target folder, and a platform dropping
// every connection is not going to be talked round by a fourth try.
const registerFileAttempts = 3

// registerReconcileWindow is how far back RegisterFile will believe a record it
// finds belongs to the request it just sent. Wide enough for a request that
// stalled before the connection dropped, narrow enough that an unrelated file
// of the same name and size registered earlier is not adopted.
const registerReconcileWindow = 10 * time.Minute

// registerLookupMaxPages bounds the reconciliation search. The folder is
// searched by the registered name, so a match is normally on the first page;
// the bound stops a folder the platform keeps paginating from stalling an
// upload, and an exhausted bound is reported rather than treated as a "no".
const registerLookupMaxPages = 10

// errRecordUnconfirmed marks a create the platform accepted — it answered 2xx —
// whose body could not be read or parsed. The record exists; only its ID is
// missing, so the request must not be sent again.
var errRecordUnconfirmed = errors.New("the platform accepted the request but its response could not be read")

// RegisterFile creates the platform's record of an uploaded file.
//
// A failure that may have been delivered is reconciled rather than repeated:
// the record it would have created is looked up and adopted. Registering twice
// would leave a second record describing the same uploaded bytes, which nothing
// tracks and the caller never learns about, since it keeps only the ID of the
// last response.
//
// A request that never got a connection goes the same way, though it created
// nothing: the lookup's own retries outlast a proxy that fails for a moment,
// and the file is then registered. Where they do not, it is a plain failure.
func (c *Client) RegisterFile(ctx context.Context, fileReq *models.CloudFileRequest) (*models.CloudFile, error) {
	sent := time.Now()
	requests := withConnectionRecord(ctx) // for the registrations alone, all of them; a lookup does not count

	for attempt := 1; ; attempt++ {
		live := ctx.Err() == nil
		file, err := c.registerFileOnce(requests, fileReq)
		if err == nil || !isAmbiguousDelivery(live, err) {
			return file, err
		}
		if ctx.Err() != nil {
			if neverConnected(requests) {
				return nil, err
			}
			// The caller ended the call after the request was handed over.
			// Confirming what the platform did with it needs the context that
			// just died, so the record may exist and this call cannot find out.
			return nil, fmt.Errorf(
				"registering %q was cancelled after the request was sent and could not be confirmed: %w",
				fileReq.Name, err)
		}

		existing, lookupErr := c.findRegisteredFile(ctx, fileReq, sent.Add(-registerReconcileWindow))
		if lookupErr != nil {
			if ctx.Err() == nil && neverConnected(requests) {
				return nil, err
			}
			return nil, fmt.Errorf("registering %q failed and could not be confirmed: %w (registration error: %v)",
				fileReq.Name, lookupErr, err)
		}
		if existing != nil {
			return existing, nil
		}
		if errors.Is(err, errRecordUnconfirmed) {
			// The platform accepted this one, so a second attempt would leave a
			// second record describing the same uploaded bytes.
			return nil, fmt.Errorf("registering %q was accepted but no record of it could be found: %w",
				fileReq.Name, err)
		}
		if attempt >= registerFileAttempts {
			return nil, err
		}
		// Nothing was created, so the request did not take effect and sending
		// it again cannot duplicate anything.
	}
}

// findRegisteredFile looks for the record a registration request would have
// created, or nil when the platform holds no such record.
//
// What identifies the record is the stored object the request named — its path
// in its container, on its storage — not its name and size, which the platform
// lets two uploads of different content share. Adopting a namesake would hand
// the caller a file ID describing someone else's bytes. Name, size, folder and
// recency only narrow the search; a record with no upload date yet is accepted,
// since registration precedes the platform stamping one.
//
// A negative answer has to be a complete one: every page is read before
// reporting that nothing was created, and a search that cannot be completed —
// or two records that cannot be told apart — is an error rather than a "no".
func (c *Client) findRegisteredFile(ctx context.Context, fileReq *models.CloudFileRequest, notBefore time.Time) (*models.CloudFile, error) {
	folderID := fileReq.CurrentFolderID
	if folderID == "" {
		roots, err := c.GetRootFolders(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve library root: %w", err)
		}
		folderID = roots.MyLibrary
	}

	var adopted *models.CloudFile
	adoptedIsListing := false
	pageURL := ""
	for page := 1; ; page++ {
		contents, err := c.SearchFolderContents(ctx, folderID, fileReq.Name, pageURL, 100)
		if err != nil {
			return nil, fmt.Errorf("failed to search folder %s: %w", folderID, err)
		}

		for _, candidate := range contents.Files {
			if candidate.Name != fileReq.Name || candidate.DecryptedSize != fileReq.DecryptedSize {
				continue
			}
			if !candidate.DateUploaded.IsZero() && candidate.DateUploaded.Before(notBefore) {
				continue
			}

			record := &models.CloudFile{
				ID:            candidate.ID,
				PathParts:     candidate.PathParts,
				Storage:       candidate.Storage,
				FileChecksums: candidate.FileChecksums,
			}
			fromListing := true
			same, known := describesSameObject(fileReq, record)
			if !known {
				// The listing did not carry a storage path; the record itself does.
				record, err = c.GetFileInfo(ctx, candidate.ID)
				if err != nil {
					return nil, fmt.Errorf("failed to read file %s: %w", candidate.ID, err)
				}
				fromListing = false
				same, known = describesSameObject(fileReq, record)
			}
			if !known {
				return nil, fmt.Errorf("record %s has the registered name and size but names no stored object, "+
					"so it cannot be told apart from another upload", candidate.ID)
			}
			if !same {
				continue
			}
			if adopted != nil {
				return nil, fmt.Errorf("records %s and %s both name %s, so neither can be adopted as this registration's",
					adopted.ID, record.ID, fileReq.PathParts.Path)
			}
			adopted = record
			adoptedIsListing = fromListing
		}

		if contents.NextURL == "" {
			break
		}
		if page >= registerLookupMaxPages {
			return nil, fmt.Errorf("folder %s still had results for %q after %d pages",
				folderID, fileReq.Name, registerLookupMaxPages)
		}
		pageURL = contents.NextURL
	}

	if adopted == nil || !adoptedIsListing {
		return adopted, nil
	}
	// The listing carries less than a registration response does, and the
	// caller's next step is to upload against this record.
	return c.GetFileInfo(ctx, adopted.ID)
}

// describesSameObject reports whether a platform record describes the object
// this registration named, and whether the record says enough to tell.
//
// The storage path in its container is the discriminator: two uploads of
// different content may share a name and a size, but never a path. Storage
// identity and checksums are compared where both sides carry them; a record
// carrying no path at all cannot be told apart from a namesake and is reported
// as unknown rather than guessed at.
func describesSameObject(fileReq *models.CloudFileRequest, record *models.CloudFile) (same, known bool) {
	if fileReq.PathParts.Path == "" || record.PathParts == nil || record.PathParts.Path == "" {
		return false, false
	}
	if record.PathParts.Path != fileReq.PathParts.Path {
		return false, true
	}
	if record.PathParts.Container != "" && fileReq.PathParts.Container != "" &&
		record.PathParts.Container != fileReq.PathParts.Container {
		return false, true
	}
	if record.Storage != nil {
		if record.Storage.ID != "" && fileReq.Storage.ID != "" && record.Storage.ID != fileReq.Storage.ID {
			return false, true
		}
		if record.Storage.StorageType != "" && fileReq.Storage.StorageType != "" &&
			record.Storage.StorageType != fileReq.Storage.StorageType {
			return false, true
		}
	}
	return checksumsAgree(fileReq.FileChecksums, record.FileChecksums), true
}

// checksumsAgree reports whether the hashes the two sides both carry are equal.
// A hash function only one side carries says nothing either way.
func checksumsAgree(want, got []models.FileChecksum) bool {
	for _, w := range want {
		for _, g := range got {
			if strings.EqualFold(w.HashFunction, g.HashFunction) && !strings.EqualFold(w.FileHash, g.FileHash) {
				return false
			}
		}
	}
	return true
}

// registerFileOnce performs a single registration request.
func (c *Client) registerFileOnce(ctx context.Context, fileReq *models.CloudFileRequest) (*models.CloudFile, error) {
	resp, err := c.doRequest(ctx, "POST", "/api/v3/files/", fileReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// Check for success
	if resp.StatusCode == nethttp.StatusCreated || resp.StatusCode == nethttp.StatusOK {
		var file models.CloudFile
		if err := json.NewDecoder(resp.Body).Decode(&file); err != nil {
			return nil, fmt.Errorf("%w: failed to decode file response: %v", errRecordUnconfirmed, err)
		}
		return &file, nil
	}

	// Handle error responses
	bodyStr := readResponseBody(resp.Body)

	// Check for "file already exists" conflict (HTTP 409 Conflict or similar)
	if resp.StatusCode == nethttp.StatusConflict || resp.StatusCode == nethttp.StatusBadRequest {
		// Check if error message indicates duplicate file
		bodyLower := strings.ToLower(bodyStr)
		if strings.Contains(bodyLower, "already exists") ||
			strings.Contains(bodyLower, "duplicate") ||
			strings.Contains(bodyLower, "conflict") {
			// Wrap with ErrFileAlreadyExists for easy detection
			return nil, fmt.Errorf("%w: %s", ErrFileAlreadyExists, bodyStr)
		}
	}

	// Other error
	return nil, fmt.Errorf("register file failed: status %d: %s", resp.StatusCode, bodyStr)
}
