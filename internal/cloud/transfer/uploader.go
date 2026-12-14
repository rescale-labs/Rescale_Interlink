// Package transfer provides unified upload and download orchestration.
// This file defines the interfaces and types used by upload orchestration.
// The actual upload entry point is in internal/cloud/upload/upload.go.
package transfer

import (
	"context"
	"fmt"
	"io"
	"log"
	"time"

	"github.com/rescale/rescale-int/internal/cloud"
	"github.com/rescale/rescale-int/internal/cloud/state"
	"github.com/rescale/rescale-int/internal/constants"
	"github.com/rescale/rescale-int/internal/crypto" // package name is 'encryption'
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/resources"
	"github.com/rescale/rescale-int/internal/transfer"
)

// StreamingConcurrentUploader extends CloudTransfer with concurrent streaming upload support.
// Providers that support concurrent streaming uploads implement this interface.
type StreamingConcurrentUploader interface {
	cloud.CloudTransfer

	// UploadLimits reports the backend's hard multipart ceilings so the
	// orchestrator can size parts before it opens an upload against it.
	UploadLimits() resources.UploadLimits

	// InitStreamingUpload initializes a multipart upload with streaming encryption.
	// Returns a StreamingUpload handle that tracks the upload state.
	InitStreamingUpload(ctx context.Context, params StreamingUploadInitParams) (*StreamingUpload, error)

	// InitStreamingUploadFromState resumes a streaming upload with existing encryption params.
	// Uses key/IV from resume state to continue CBC-chained encryption.
	// This allows resuming an interrupted streaming upload.
	InitStreamingUploadFromState(ctx context.Context, params StreamingUploadResumeParams) (*StreamingUpload, error)

	// ValidateStreamingUploadExists checks if a streaming upload can be resumed.
	// For S3: calls ListParts to verify multipart upload still exists.
	// For Azure: blocks auto-expire after 7 days, so validates state age.
	// Returns (exists, error) where exists=false means upload expired and should start fresh.
	ValidateStreamingUploadExists(ctx context.Context, uploadID, storagePath string) (bool, error)

	// EncryptStreamingPart encrypts plaintext and returns ciphertext.
	// Must be called sequentially due to CBC chaining constraint.
	// Separated from upload to enable pipelining.
	EncryptStreamingPart(ctx context.Context, upload *StreamingUpload, partIndex int64, plaintext []byte) ([]byte, error)

	// UploadCiphertext uploads already-encrypted data to cloud storage.
	// Can be called concurrently with EncryptStreamingPart (pipelining).
	// Separated from encryption to enable pipelining.
	UploadCiphertext(ctx context.Context, upload *StreamingUpload, partIndex int64, ciphertext []byte) (*PartResult, error)

	// CompleteStreamingUpload completes the multipart upload.
	// parts must contain results for all uploaded parts in order.
	CompleteStreamingUpload(ctx context.Context, upload *StreamingUpload, parts []*PartResult) (*cloud.UploadResult, error)

	// AbortStreamingUpload aborts a streaming upload and cleans up resources.
	AbortStreamingUpload(ctx context.Context, upload *StreamingUpload) error
}

// StreamingUploadInitParams contains parameters for initializing a streaming upload.
type StreamingUploadInitParams struct {
	LocalPath    string    // Path to the file to upload
	FileSize     int64     // Size of the file in bytes
	FolderID     string    // Target folder ID (empty = MyLibrary)
	OutputWriter io.Writer // Optional output for status messages

	// Plan is the pipeline geometry the caller reserved for this upload.
	// Providers take PartSize from it. Nil means the caller did not plan; see
	// PartSize below.
	Plan *resources.UploadPlan
}

// PartSize is the plaintext part size this upload must use. It comes from the
// caller's plan when there is a usable one, and otherwise from a plan the
// provider makes on the spot, so no path can reach a backend without a
// part-count guard. A plan carrying no part size is treated as no plan: a zero
// would divide by zero in CalculateTotalParts, and this fallback exists to catch
// exactly that kind of caller mistake.
func (p StreamingUploadInitParams) PartSize(limits resources.UploadLimits) (int64, error) {
	if p.Plan != nil && p.Plan.PartSize > 0 {
		return p.Plan.PartSize, nil
	}
	plan, err := resources.PlanUpload(resources.UploadPlanRequest{
		FileSize: p.FileSize,
		Threads:  constants.MaxThreadsPerFile,
		Limits:   limits,
	})
	if err != nil {
		return 0, err
	}
	return plan.PartSize, nil
}

// StreamingUploadResumeParams contains parameters for resuming a streaming upload.
// Used by InitStreamingUploadFromState to resume an interrupted streaming upload.
// Uses CBC chaining with InitialIV and CurrentIV.
type StreamingUploadResumeParams struct {
	LocalPath    string    // Original source file path
	FileSize     int64     // Size of the file in bytes
	StoragePath  string    // Existing storage path from resume state
	UploadID     string    // S3 upload ID from resume state (empty for Azure)
	MasterKey    []byte    // Encryption key from resume state
	InitialIV    []byte    // Initial IV from resume state (for metadata)
	CurrentIV    []byte    // Current IV from resume state (last ciphertext block)
	PartSize     int64     // Part size from resume state
	RandomSuffix string    // Random suffix from resume state
	OutputWriter io.Writer // Optional output for status messages

	// CompletedParts is the contiguous prefix of parts the interrupted attempt
	// got onto the backend, in index order, as it recorded them.
	//
	// It is here for backends that identify a staged part by something they
	// chose rather than by its position: Azure commits a list of block IDs, and
	// a resumed upload that only knew the IDs of the parts IT staged would
	// commit a list with holes where the first attempt's blocks are. S3 needs
	// nothing from this — its parts are addressed by part number — but the
	// orchestrator has the list either way, so both providers are handed it.
	CompletedParts []*PartResult
}

// StreamingUpload represents an in-progress streaming multipart upload.
// Uses CBC chaining with InitialIV for Rescale-compatible format.
type StreamingUpload struct {
	// Upload identifiers
	UploadID    string // S3 upload ID or Azure block blob path
	StoragePath string // Path in cloud storage

	// Encryption state (CBC chaining format)
	MasterKey []byte // Encryption key used for CBC
	InitialIV []byte // Initial IV for CBC chaining (stored in metadata)
	PartSize  int64  // Size of each part in bytes

	// EncryptState is the CBC chain this upload is encrypting through, exposed
	// so the orchestrator can read the chain position after each part and
	// checkpoint it with the parts the backend has accepted. Nothing else can
	// reach it: the encryptor itself lives in ProviderData, which is opaque
	// here. A provider that leaves this nil is uploading in one shot as far as
	// the orchestrator is concerned — its uploads still work, they just cannot
	// be resumed, because nothing would know where to pick the chain back up.
	EncryptState *encryption.CBCStreamingEncryptor

	// File info
	LocalPath    string
	TotalSize    int64
	TotalParts   int64
	RandomSuffix string

	// Provider-specific data (for S3 bucket, Azure container, etc.)
	ProviderData interface{}

	// Progress callback for real-time byte tracking during uploads.
	// Called with bytes sent so far for each part being uploaded.
	// This enables progress updates during part uploads, not just at completion.
	ByteProgressCallback func(bytesUploaded int64)
}

// PartResult contains the result of uploading a single part.
type PartResult struct {
	PartIndex  int64  // 0-based part index
	PartNumber int32  // 1-based part number (for S3 compatibility)
	ETag       string // S3 ETag or Azure block ID
	Size       int64  // Size of plaintext data uploaded
}

// PreEncryptUploader extends CloudTransfer with pre-encrypted upload support.
// Providers that support pre-encrypted uploads implement this interface.
// This interface allows the transfer orchestrator to handle encryption
// while delegating the actual upload to the provider.
type PreEncryptUploader interface {
	cloud.CloudTransfer

	// UploadLimits reports the backend's hard multipart ceilings so the
	// orchestrator can size parts before it opens an upload against it.
	UploadLimits() resources.UploadLimits

	// UploadEncryptedFile uploads an already-encrypted file.
	// The file at EncryptedPath is the pre-encrypted data.
	// Handles multipart upload with optional concurrency via TransferHandle.
	// Resume state is managed by the provider using LocalPath as the resume key.
	UploadEncryptedFile(ctx context.Context, params EncryptedFileUploadParams) (*cloud.UploadResult, error)
}

// EncryptedFileUploadParams contains parameters for uploading a pre-encrypted file.
type EncryptedFileUploadParams struct {
	LocalPath        string             // Original file path (for path generation and resume key)
	EncryptedPath    string             // Path to the encrypted temp file
	EncryptionKey    []byte             // Encryption key (for resume state)
	IV               []byte             // IV (for cloud metadata)
	RandomSuffix     string             // Pre-generated random suffix for storage path
	OriginalSize     int64              // Original file size (for resume state)
	SourceModTime    time.Time          // Source modification time when the encrypted copy was made (for resume state)
	TransferHandle   *transfer.Transfer // For concurrency
	ProgressCallback func(float64)      // Progress reporting
	OutputWriter     io.Writer          // Status messages

	// Plan is the pipeline geometry the caller reserved for this upload, sized
	// against the ENCRYPTED file rather than the original. Providers take part
	// size, worker cap and queue depth from it. Nil means the caller did not
	// plan; see UploadPlan below.
	Plan *resources.UploadPlan

	// Stateless says the caller holds no upload lock for this source, so nothing
	// excludes a second invocation from the resume state beside it. A provider
	// must then neither read, write nor delete that state: the attempt cannot be
	// resumed, and the checkpoint it would touch belongs to whoever else is
	// running.
	Stateless bool

	// IgnoreResumeState says the caller has already judged the resume state
	// beside this source unusable — it was going somewhere else, or describes a
	// file that has since changed — and could not delete it. A provider must
	// treat that sidecar as absent: adopting it would continue an upload the
	// caller refused, and retiring it would discard an upload identity this
	// destination may not own. Unlike Stateless this attempt does hold the
	// upload lock, so its own checkpoint lifecycle is unchanged: the record the
	// caller could not remove is one it may overwrite and delete.
	IgnoreResumeState bool
}

// UploadPlan is the geometry this upload must run with. It comes from the
// caller's plan when there is a usable one, and otherwise from a plan the
// provider makes on the spot, so no path can reach a backend without a
// part-count guard. A plan carrying no part size is treated as no plan: a zero
// would divide by zero in CalculateTotalParts, and this fallback exists to catch
// exactly that kind of caller mistake.
//
// encryptedSize, not the original file size, is what the fallback plans against:
// the parts the backend counts are ciphertext.
func (p EncryptedFileUploadParams) UploadPlan(encryptedSize int64, limits resources.UploadLimits) (resources.UploadPlan, error) {
	if p.Plan != nil && p.Plan.PartSize > 0 {
		return *p.Plan, nil
	}
	return resources.PlanUpload(resources.UploadPlanRequest{
		FileSize: encryptedSize,
		Threads:  constants.MaxThreadsPerFile,
		Limits:   limits,
	})
}

// LoadResumeState loads the checkpoint beside the source, or nothing at all when
// this attempt must not read it (Stateless, IgnoreResumeState).
func (p EncryptedFileUploadParams) LoadResumeState() (*state.UploadResumeState, error) {
	if p.Stateless || p.IgnoreResumeState {
		return nil, nil
	}
	return state.LoadUploadState(p.LocalPath)
}

// RetireCheckpoint deletes the resume state beside the source. A stateless
// attempt has none of its own: that sidecar belongs to whoever holds the upload
// lock it could not take.
func (p EncryptedFileUploadParams) RetireCheckpoint(objectKey string) {
	if p.Stateless {
		return
	}
	if err := state.DeleteUploadState(p.LocalPath); err != nil {
		log.Printf("Warning: failed to delete the resume state of %s: %v", objectKey, err)
	}
}

// ResumeState is this upload's checkpoint as far as the source, the encryption
// and the destination describe it; the provider adds what its backend holds.
func (p EncryptedFileUploadParams) ResumeState(storageType string, storage *models.StorageInfo, objectKey string, totalSize, partSize int64, createdAt time.Time) *state.UploadResumeState {
	storageID, container := StorageDestination(storage)
	return &state.UploadResumeState{
		LocalPath:     p.LocalPath,
		EncryptedPath: p.EncryptedPath,
		ObjectKey:     objectKey,
		TotalSize:     totalSize,
		OriginalSize:  p.OriginalSize,
		SourceModTime: p.SourceModTime,
		PartSize:      partSize,
		EncryptionKey: encryption.EncodeBase64(p.EncryptionKey),
		IV:            encryption.EncodeBase64(p.IV),
		RandomSuffix:  p.RandomSuffix,
		CreatedAt:     createdAt,
		LastUpdate:    time.Now(),
		StorageType:   storageType,
		StorageID:     storageID,
		Container:     container,
	}
}

// StorageDestination names the destination a provider uploads to. A resume
// state records it so that an upload of the same source to another destination
// (the sidecar keys on the local path alone) is not continued as this one. A
// provider built without its storage info names neither, which reads as "not
// recorded" rather than as a different destination.
func StorageDestination(storage *models.StorageInfo) (storageID, container string) {
	if storage == nil {
		return "", ""
	}
	return storage.ID, storage.ConnectionSettings.Container
}

// VerifyUploadComplete reports whether an upload holds every byte and every part
// of the file it is about to assemble. Both backends assemble whatever subset of
// parts they are handed and report success, so a reader that stopped early would
// otherwise register a truncated object as the whole file. Call this immediately
// before CompleteMultipartUpload / CommitBlockList and abort instead of
// committing when it fails.
func VerifyUploadComplete(uploadedBytes, expectedBytes, partCount, expectedParts int64) error {
	if uploadedBytes != expectedBytes || partCount != expectedParts {
		return fmt.Errorf("upload incomplete: holding %d of %d bytes in %d of %d parts",
			uploadedBytes, expectedBytes, partCount, expectedParts)
	}
	return nil
}

// VerifyPartSequence reports whether partNumbers, in the order given, is exactly
// 1..len(partNumbers). S3 assembles an object in part-number order, so a gap, a
// duplicate or an out-of-order list changes the stored bytes without failing.
func VerifyPartSequence(partNumbers []int32) error {
	for i, num := range partNumbers {
		if num != int32(i+1) {
			return fmt.Errorf("part numbers are not contiguous: position %d holds part %d", i+1, num)
		}
	}
	return nil
}

// PartUploadTimeout is the deadline for staging one upload part of size bytes,
// retries included: PartOperationTimeout, or longer for a part that would not
// cross a link at PartUploadMinRate within it.
func PartUploadTimeout(size int64) time.Duration {
	return max(constants.PartOperationTimeout, time.Duration(size/constants.PartUploadMinRate)*time.Second)
}

// VerifyBlockList reports whether every slot of an ordered Azure block list was
// filled. An unfilled slot is a block that was never staged; committing the list
// without it silently drops that block's bytes from the blob.
func VerifyBlockList(blockIDs []string) error {
	for i, id := range blockIDs {
		if id == "" {
			return fmt.Errorf("block %d of %d was never staged", i+1, len(blockIDs))
		}
	}
	return nil
}

// CheckpointInterval bounds how often a streaming or pre-encrypt upload rewrites
// its resume checkpoint. Each write carries every part recorded
// so far, so one per part made the traffic grow with the square of the part
// count: 4.7 GB beside the source for a 10,000-part S3 upload, about 100 GB for
// a 49,450-block Azure one. A checkpoint that lags the backend is still a
// correct one: a resumed attempt re-sends the parts after it, under the same
// part numbers and block IDs. A variable so a test can hold back every
// checkpoint after the first, however slowly its parts land.
var CheckpointInterval = 10 * time.Second

// CheckpointThrottle writes the first checkpoint it is offered at once and then
// at most one per CheckpointInterval. One it holds back is owed until a later
// Offer finds the interval passed, or until Flush, which every upload path
// calls on every orderly exit: success, failure or cancel. There is no timer,
// so an upload that stalls leaves its owed checkpoint unwritten, and a crash
// replays everything after the last one written; the interval does not bound
// that.
type CheckpointThrottle struct {
	save func()
	last time.Time
	owed bool
}

func NewCheckpointThrottle(save func()) *CheckpointThrottle {
	return &CheckpointThrottle{save: save}
}

// Offer says the state has moved on since the last checkpoint.
func (t *CheckpointThrottle) Offer() {
	t.owed = true
	if t.last.IsZero() || time.Since(t.last) >= CheckpointInterval {
		t.Flush()
	}
}

// Flush writes the checkpoint an Offer left owed, if there is one.
func (t *CheckpointThrottle) Flush() {
	if t.owed {
		t.owed, t.last = false, time.Now()
		t.save()
	}
}
