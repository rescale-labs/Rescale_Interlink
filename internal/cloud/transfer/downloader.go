// Package transfer provides unified upload and download orchestration.
// This file implements the unified download orchestrator that works with any CloudTransfer provider.
//
// Format versions supported:
//   - v0 (legacy): Download all → decrypt all, requires .encrypted temp file
//   - v1 (HKDF): Per-part key derivation, parallel decryption, no temp file
//   - v2 (CBC streaming): Parallel download + sequential CBC decryption, no temp file
package transfer

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rescale/rescale-int/internal/cloud"
	"github.com/rescale/rescale-int/internal/cloud/storage"
	"github.com/rescale/rescale-int/internal/constants"
	"github.com/rescale/rescale-int/internal/crypto" // package name is 'encryption'
	"github.com/rescale/rescale-int/internal/diskspace"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/resources"
	"github.com/rescale/rescale-int/internal/transfer"
	"github.com/rescale/rescale-int/internal/validation"
)

// Downloader orchestrates file downloads using a CloudTransfer provider.
// It automatically detects encryption format (legacy v0 or streaming v1),
// supports resume for both formats, and enables concurrent chunk downloads
// when a TransferHandle is provided.
type Downloader struct {
	provider cloud.CloudTransfer
}

// NewDownloader creates a new Downloader with the given provider.
func NewDownloader(provider cloud.CloudTransfer) *Downloader {
	return &Downloader{
		provider: provider,
	}
}

// DownloadPrep contains prepared download parameters and detected format info.
type DownloadPrep struct {
	Params         cloud.DownloadParams
	TransferHandle *transfer.Transfer

	// Format detection results
	FormatVersion int    // 0 = legacy, 1 = streaming
	FileID        string // For streaming format (base64 encoded)
	PartSize      int64  // For streaming format

	// Encryption key and IV (decoded from file info)
	EncryptionKey []byte
	IV            []byte // For legacy format only

	// Hash computed during download to avoid re-reading file for verification
	ComputedHash string

	// Cached encrypted size from verification probe, avoids redundant HEAD request in downloadCBCStreaming
	EncryptedSize int64

	// ObjectVersion is the version EncryptedSize was measured against, and what
	// every part fetch of that download is pinned to. Empty when the backend
	// reported none.
	ObjectVersion string

	// versionEvidence is what the parts of this download have reported about
	// the object they came from. Built on first use, so a caller that builds a
	// prep by hand gets one too.
	versionEvidence *objectVersionEvidence
}

// evidence returns the download's version evidence, creating it on first use.
func (p *DownloadPrep) evidence() *objectVersionEvidence {
	if p.versionEvidence == nil {
		p.versionEvidence = &objectVersionEvidence{}
	}
	return p.versionEvidence
}

// objectVersionEvidence is one download's record of what its parts reported
// about the version of the object they came from.
//
// A download that fetches its object as many independent ranges is only one
// download if the ranges all came from one object. The provider can compare the
// ranges of a single call, and no more than that: with nothing pinned up front
// each call adopts whatever the first response it saw reported, so one part can
// adopt the version of an object another part never read. The first answer this
// sees settles what the download is reading — a version, or a backend that
// reports none — and any later answer that disagrees means the bytes already
// written and the ones still to come are not the same object.
type objectVersionEvidence struct {
	mu      sync.Mutex
	settled bool
	pinned  string // the version the download settled on; "" for a backend that reports none
}

// observe records what one part reported, and refuses evidence that contradicts
// what the download has already accepted. A version after none is refused as
// firmly as none after a version: adopting it now would say nothing about the
// parts already written, which nothing ever compared.
func (e *objectVersionEvidence) observe(version string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if !e.settled {
		e.settled = true
		e.pinned = version
		if version == "" {
			log.Printf("[DOWNLOAD] the backend reports no object version, so this download cannot be pinned to one")
		}
		return nil
	}
	if version == e.pinned {
		return nil
	}

	switch {
	case e.pinned == "":
		log.Printf("[DOWNLOAD] a part reported object version %s, after parts that reported none", version)
		return fmt.Errorf("a part carried an object version after parts that carried none: %w", ErrObjectReplaced)
	case version == "":
		log.Printf("[DOWNLOAD] a part reported no object version, and the download settled on %s", e.pinned)
		return fmt.Errorf("a part carried no object version: %w", ErrObjectReplaced)
	default:
		log.Printf("[DOWNLOAD] object version changed between parts: got %s, the download settled on %s", version, e.pinned)
		return fmt.Errorf("a part carried a different object version: %w", ErrObjectReplaced)
	}
}

// Download downloads and decrypts a file using the configured provider.
// The download mode (legacy vs streaming) is automatically detected from cloud metadata.
//
// Returns the computed SHA-512 hash of the downloaded file along with any error.
// This eliminates a race condition where post-download verification re-reads the file
// and may get stale cache data. The caller should use this hash for verification instead
// of re-reading the file.
//
// Default behavior:
//   - Automatically detects encryption format (legacy v0 or streaming v1)
//   - Resumes from last completed chunk if resume state exists
//   - Uses concurrent chunk downloads if TransferHandle has threads > 1
//
// Legacy format (v0):
//   - Downloads encrypted file, then decrypts as a whole
//   - Uses single IV from metadata
//
// Streaming format (v1):
//   - Downloads and decrypts part by part
//   - Uses per-part key derivation from master key + file ID
//
// Supports cross-storage downloads via FileInfoSetter interface.
func (d *Downloader) Download(ctx context.Context, params cloud.DownloadParams) (string, error) {
	// Validate required parameters
	if params.RemotePath == "" {
		return "", fmt.Errorf("remote path is required")
	}
	if params.LocalPath == "" {
		return "", fmt.Errorf("local path is required")
	}
	if params.FileInfo == nil {
		return "", fmt.Errorf("file info is required")
	}
	if params.FileInfo.EncodedEncryptionKey == "" {
		return "", fmt.Errorf("encryption key is required in file info")
	}

	// Set file info for cross-storage credential fetching.
	// If the provider supports FileInfoSetter, call SetFileInfo before any operations.
	// This enables downloading files from storage different than user's default
	// (e.g., S3 user downloading Azure-stored job outputs).
	if fileInfoSetter, ok := d.provider.(cloud.FileInfoSetter); ok {
		fileInfoSetter.SetFileInfo(params.FileInfo)
	}

	// Decode encryption key from file info
	encryptionKey, err := encryption.DecodeBase64(params.FileInfo.EncodedEncryptionKey)
	if err != nil {
		return "", fmt.Errorf("failed to decode encryption key: %w", err)
	}

	// Decode IV if present (for legacy format)
	var iv []byte
	if params.FileInfo.IV != "" {
		iv, err = encryption.DecodeBase64(params.FileInfo.IV)
		if err != nil {
			return "", fmt.Errorf("failed to decode IV: %w", err)
		}
	}

	threads := 1
	if params.TransferHandle != nil {
		threads = params.TransferHandle.GetThreads()
	}
	cloud.TimingLog(params.OutputWriter, "Download threads: %d", threads)

	// Log download start if output writer is provided
	if params.OutputWriter != nil {
		filename := filepath.Base(params.LocalPath)
		if threads > 1 {
			fmt.Fprintf(params.OutputWriter, "Starting download of %s with %d concurrent threads\n",
				filename, threads)
		}
	}

	formatTimer := cloud.StartTimer(params.OutputWriter, "Format detection")

	// Check if provider supports format detection
	formatDetector, hasFormatDetection := d.provider.(StreamingConcurrentDownloader)
	if hasFormatDetection {
		// Detect format from cloud metadata
		// DetectFormat returns IV for legacy format (v0)
		formatVersion, fileID, partSize, metadataIV, err := formatDetector.DetectFormat(ctx, params.RemotePath)
		if err != nil {
			// Fall back to using IV presence to detect format
			if iv != nil {
				formatVersion = 0 // Legacy format
			} else {
				// If no IV and no format detected, assume streaming
				formatVersion = 1
			}
			if params.OutputWriter != nil {
				fmt.Fprintf(params.OutputWriter, "Note: Format detection failed (%v), inferred format version %d\n", err, formatVersion)
			}
			formatTimer.StopWithMessage("fallback version=%d", formatVersion)
		} else {
			if params.OutputWriter != nil {
				fmt.Fprintf(params.OutputWriter, "Format detection successful: version=%d\n", formatVersion)
			}
			formatTimer.StopWithMessage("version=%d part_size=%s", formatVersion, cloud.FormatBytes(partSize))
		}

		// Use IV from metadata if available (for legacy format), otherwise use from FileInfo
		effectiveIV := iv
		if metadataIV != nil && len(metadataIV) > 0 {
			effectiveIV = metadataIV
		}

		// Prepare download with detected format
		prep := &DownloadPrep{
			Params:         params,
			TransferHandle: params.TransferHandle,
			FormatVersion:  formatVersion,
			FileID:         fileID,
			PartSize:       partSize,
			EncryptionKey:  encryptionKey,
			IV:             effectiveIV,
		}

		// Route to appropriate download method based on format version
		// v0: Legacy (download all → decrypt all → temp file)
		// v1: HKDF streaming (per-part keys, parallel decryption possible)
		// v2: CBC streaming (sequential decryption, no temp file)
		if params.OutputWriter != nil {
			fmt.Fprintf(params.OutputWriter, "Format detection: version=%d (0=legacy, 1=HKDF, 2=CBC streaming)\n", formatVersion)
		}
		switch formatVersion {
		case 2:
			// CBC streaming download with fast verification:
			// 1. Quick 32-byte probe verifies key/IV work BEFORE full download
			// 2. If probe fails, return clear error immediately (no wasted bandwidth)
			// 3. If probe passes, proceed with streaming download
			// 4. On chunk size errors, use probe to find correct size (fast)
			// 5. Fall back to legacy only if streaming isn't supported

			// Check if provider supports part downloads (needed for verification)
			partDownloader, hasPartDownload := d.provider.(StreamingPartDownloader)
			if hasPartDownload {
				// Get encrypted size for verification probe
				encryptedSize, objectVersion, sizeErr := partDownloader.GetEncryptedSize(ctx, params.RemotePath)
				if sizeErr == nil && encryptedSize > 0 {
					prep.EncryptedSize = encryptedSize // Cache for downloadCBCStreaming to avoid redundant HEAD
					prep.ObjectVersion = objectVersion // The version that size was measured against, and what the parts are pinned to
					// Run quick 32-byte verification probe
					verifyErr := d.verifyDecryptionQuick(ctx, partDownloader, params.RemotePath, encryptedSize, objectVersion, prep.evidence(), effectiveIV, encryptionKey)
					if verifyErr != nil {
						// Verification failed - file cannot be decrypted with this key/IV
						// Return early with clear error message
						return "", verifyErr
					}
				}
			}

			// Verification passed (or skipped) - proceed with download
			err := d.downloadCBCStreaming(ctx, prep)
			if err != nil {
				errStr := err.Error()
				// A replaced object is not something the legacy path could get
				// past: it would fetch the object again, from whichever version
				// is there now. Excluded by identity rather than left to the
				// wording of the sentinel, which is all that kept the fallback
				// from firing on one.
				isDecryptionError := !errors.Is(err, ErrObjectReplaced) &&
					(strings.Contains(errStr, "padding") ||
						strings.Contains(errStr, "decrypt") ||
						strings.Contains(errStr, "chunk size"))

				if isDecryptionError {
					// CBC streaming failed - try legacy as fallback
					// (CBC streaming produces identical ciphertext to legacy)
					if params.OutputWriter != nil {
						fmt.Fprintf(params.OutputWriter, "CBC streaming failed, falling back to legacy download...\n")
					}
					if legacyErr := d.downloadLegacy(ctx, prep); legacyErr != nil {
						return "", legacyErr
					}
					return prep.ComputedHash, nil
				}
				return "", err
			}
			return prep.ComputedHash, nil
		case 1:
			if err := d.downloadStreaming(ctx, prep, formatDetector); err != nil {
				return "", err
			}
			return prep.ComputedHash, nil
		default:
			if err := d.downloadLegacy(ctx, prep); err != nil {
				return "", err
			}
			return prep.ComputedHash, nil
		}
	}

	// Without format detection there is no way to tell which encryption format
	// the object uses, and nothing else here can download it. Both shipped
	// providers implement StreamingConcurrentDownloader, so this is a guard
	// against a future provider, not a path.
	formatTimer.StopWithMessage("no format detection support")
	return "", fmt.Errorf("provider %s does not support encryption format detection", d.provider.StorageType())
}

// downloadLegacy downloads using legacy (v0) format.
// The entire file is downloaded encrypted, then decrypted.
// Orchestrator handles disk space, temp file, and decryption.
func (d *Downloader) downloadLegacy(ctx context.Context, prep *DownloadPrep) error {
	if prep.Params.OutputWriter != nil {
		fmt.Fprintf(prep.Params.OutputWriter, "Using legacy format (v0) download\n")
	}

	// Both shipped providers implement LegacyDownloader; one that does not
	// cannot fetch the encrypted file this path decrypts.
	legacyProvider, ok := d.provider.(LegacyDownloader)
	if !ok {
		return fmt.Errorf("provider %s does not support legacy (v0) downloads", d.provider.StorageType())
	}

	// Orchestrator handles: disk space, temp file, decryption
	localPath := prep.Params.LocalPath
	targetDir := filepath.Dir(localPath)
	encryptedPath := localPath + ".encrypted"

	// Get DECRYPTED file size from file info for disk space calculation
	// Note: The encrypted file in storage is slightly larger due to PKCS7 padding
	// DecryptedSize is what we'll end up with after decryption
	fileSize := prep.Params.FileInfo.DecryptedSize

	// IMPORTANT: Pass 0 as FileSize to let the provider fetch the actual encrypted
	// blob size from storage. Using DecryptedSize would truncate the encrypted file
	// incorrectly since encrypted size = DecryptedSize + PKCS7 padding (1-16 bytes).
	// This was causing "input not full blocks" panics when the truncated encrypted
	// file wasn't a multiple of AES block size (16 bytes).

	// CHECK DISK SPACE before download (with 15% safety buffer for both encrypted + decrypted)
	// Need space for: encrypted file + decrypted file during transition.
	// Return the error verbatim: it already reports the margined requirement this
	// check enforced and the free space on localPath's own filesystem. Rebuilding
	// it here would understate the requirement and stat the wrong volume.
	if err := diskspace.CheckAvailableSpace(localPath, fileSize*2, 1+constants.DiskSpaceBufferPercent); err != nil {
		return err
	}

	// The partial ciphertext is the artifact a retry resumes from: the chunked
	// driver records which chunks it holds in a .download.resume sidecar beside
	// it, and the CLI guide promises a rerun fetches only the missing ones.
	// Removing it on every return made that sidecar describe a file that was no
	// longer there, so every documented v0 resume in fact started from zero.
	// Arm the removal only once the plaintext has been written from it, or once
	// this attempt has decided the bytes are not worth coming back to.
	dropEncrypted := false

	// Retry cleanup of temp file with backoff for Windows file locking.
	// Log the actual error even when OutputWriter is nil.
	defer func() {
		if !dropEncrypted {
			return
		}
		var lastErr error
		for i := 0; i < 3; i++ {
			if lastErr = os.Remove(encryptedPath); lastErr == nil || os.IsNotExist(lastErr) {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		if prep.Params.OutputWriter != nil {
			fmt.Fprintf(prep.Params.OutputWriter, "Warning: Failed to cleanup encrypted temp file %s after 3 attempts: %v\n", encryptedPath, lastErr)
		}
		log.Printf("Warning: Failed to cleanup encrypted temp file %s after 3 attempts: %v", encryptedPath, lastErr)
	}()

	// Report 0% progress immediately so users see the transfer has started.
	if prep.Params.ProgressCallback != nil {
		prep.Params.ProgressCallback(0.0)
	}

	// Download encrypted file via provider
	// FileSize set to 0 so provider fetches actual encrypted blob size from storage
	downloadParams := LegacyDownloadParams{
		RemotePath:       prep.Params.RemotePath,
		EncryptedPath:    encryptedPath,
		EncryptionKey:    prep.EncryptionKey,
		IV:               prep.IV,
		FileSize:         0, // Let provider fetch actual encrypted size from storage
		FormatVersion:    prep.FormatVersion,
		FileInfo:         prep.Params.FileInfo,
		TransferHandle:   prep.TransferHandle,
		ProgressCallback: prep.Params.ProgressCallback,
		OutputWriter:     prep.Params.OutputWriter,
	}

	if err := validation.ValidateDownloadTarget(localPath, encryptedPath); err != nil {
		return err
	}
	if err := legacyProvider.DownloadEncryptedFile(ctx, downloadParams); err != nil {
		// The filesystem filled up mid-download, so no pre-flight check produced
		// this: report the encrypted file's size as what still had to fit, and
		// the free space on targetDir's own filesystem (near zero by now).
		if storage.IsDiskFullError(err) {
			return &diskspace.InsufficientSpaceError{
				Path:           encryptedPath,
				RequiredBytes:  fileSize,
				AvailableBytes: diskspace.GetAvailableSpace(targetDir),
			}
		}
		return fmt.Errorf("download failed: %w", err)
	}

	// Decrypt the file
	if prep.Params.OutputWriter != nil {
		fmt.Fprintf(prep.Params.OutputWriter, "Decrypting %s...\n", filepath.Base(localPath))
	}

	// Checked again: the first check was a whole download ago.
	if err := validation.ValidateDownloadTarget(localPath); err != nil {
		return err
	}
	// Use DecryptFileWithHash to compute hash during decryption, avoiding a race
	// condition where post-download verification re-reads the file and may get
	// stale cache data.
	computedHash, err := encryption.DecryptFileWithHash(encryptedPath, localPath, prep.EncryptionKey, prep.IV)
	if err != nil {
		// A whole ciphertext that this key will not decrypt is not something a
		// retry can make progress on — the same bytes would fail the same way
		// forever — so this attempt abandons it rather than resuming from it.
		// The exception is a write that the filesystem refused: the ciphertext
		// is fine there, only the room for the plaintext was missing.
		dropEncrypted = !storage.IsDiskFullError(err)
		// Same as the download branch above: the OS refused the write, so the
		// figures describe the plaintext that still had to fit and the free space
		// on targetDir's own filesystem.
		if storage.IsDiskFullError(err) {
			return &diskspace.InsufficientSpaceError{
				Path:           localPath,
				RequiredBytes:  fileSize,
				AvailableBytes: diskspace.GetAvailableSpace(targetDir),
			}
		}
		return fmt.Errorf("decryption failed: %w", err)
	}
	// Verified completion: the plaintext has been written from this ciphertext,
	// so there is nothing left for it to describe.
	dropEncrypted = true
	prep.ComputedHash = computedHash

	// Complete transfer handle if provided
	if prep.TransferHandle != nil {
		prep.TransferHandle.Complete()
	}

	return nil
}

// downloadJob represents a part download task for the worker pool.
type downloadJob struct {
	partIndex int64
	startByte int64
	length    int64
}

// downloadResult holds the result of a download worker.
type downloadResult struct {
	partIndex  int64
	ciphertext []byte
	err        error
}

// verifyDecryptionQuick performs a fast 32-byte probe to verify the key/IV will produce
// valid decrypted output. This catches wrong keys, corrupted files, or incompatible
// encryption BEFORE downloading the full file, failing fast without wasting bandwidth.
// Returns nil if decryption verification passes, error otherwise.
func (d *Downloader) verifyDecryptionQuick(
	ctx context.Context,
	partDownloader StreamingPartDownloader,
	remotePath string,
	encryptedSize int64,
	objectVersion string,
	evidence *objectVersionEvidence,
	initialIV []byte,
	encryptionKey []byte,
) error {
	// We need the last 32 bytes: 16 bytes IV + 16 bytes last block
	// For files < 32 bytes, use initial IV
	var probeStart int64
	var probeSize int64

	if encryptedSize <= 16 {
		// Very small file (empty or near-empty after encryption)
		// Just download all and verify
		probeStart = 0
		probeSize = encryptedSize
	} else if encryptedSize < 32 {
		// Small file - download all, use initial IV
		probeStart = 0
		probeSize = encryptedSize
	} else {
		// Normal case - download last 32 bytes
		probeStart = encryptedSize - 32
		probeSize = 32
	}

	// Download probe bytes
	probeData, probeVersion, err := partDownloader.DownloadEncryptedRange(ctx, remotePath, probeStart, probeSize, objectVersion, nil)
	if err != nil {
		return fmt.Errorf("verification probe failed: %w", err)
	}

	// The probe reads a range of the object like every part does, so what it was
	// told is this download's first evidence of which version it is reading.
	if err := evidence.observe(probeVersion); err != nil {
		return fmt.Errorf("verification probe: %w", err)
	}

	// Extract IV and last block
	var iv, lastBlock []byte
	if len(probeData) < 16 {
		return fmt.Errorf("encrypted file too small: %d bytes", len(probeData))
	}

	if len(probeData) == 16 {
		// Only one block - use initial IV
		iv = initialIV
		lastBlock = probeData
	} else if len(probeData) < 32 {
		// Use initial IV, last block is the last 16 bytes
		iv = initialIV
		lastBlock = probeData[len(probeData)-16:]
	} else {
		// Normal case: IV is bytes 0-15, last block is bytes 16-31
		iv = probeData[0:16]
		lastBlock = probeData[16:32]
	}

	// Try to decrypt last block
	decryptor, err := encryption.NewCBCStreamingDecryptor(encryptionKey, iv)
	if err != nil {
		return fmt.Errorf("failed to create decryptor for verification: %w", err)
	}

	// Decrypt as final part (will validate PKCS7 padding)
	_, err = decryptor.DecryptPart(lastBlock, true)
	if err != nil {
		return fmt.Errorf("decryption verification failed - the file cannot be decrypted with the provided key. "+
			"This may indicate: (1) the file was uploaded by a different tool, (2) the encryption metadata is incorrect, "+
			"(3) the file is corrupted, or (4) the file upload was incomplete. Original error: %w", err)
	}

	return nil
}

// downloadCBCStreaming downloads using CBC chaining format (v2) with parallel fetch.
// Downloads happen in parallel, but decryption is sequential (CBC constraint) for
// 2-4x throughput improvement. CBC decryption MUST be sequential because each part's IV
// is the last ciphertext block of the previous part. Downloads are parallelized by
// downloading ahead and buffering parts, then decrypting in order as they become available.
func (d *Downloader) downloadCBCStreaming(ctx context.Context, prep *DownloadPrep) (retErr error) {
	if prep.Params.OutputWriter != nil {
		fmt.Fprintf(prep.Params.OutputWriter, "Using CBC streaming format (v2) download with parallel fetch - no temp file\n")
	}

	// Check if provider supports part-level downloads
	partDownloader, ok := d.provider.(StreamingPartDownloader)
	if !ok {
		// Fall back to legacy if provider doesn't support part downloads
		if prep.Params.OutputWriter != nil {
			fmt.Fprintf(prep.Params.OutputWriter, "Note: Provider doesn't support part downloads, falling back to legacy\n")
		}
		return d.downloadLegacy(ctx, prep)
	}

	// Use cached encrypted size from verification probe if available, avoiding a redundant HEAD request
	encryptedSize := prep.EncryptedSize
	objectVersion := prep.ObjectVersion
	evidence := prep.evidence()
	if encryptedSize == 0 {
		var err error
		encryptedSize, objectVersion, err = partDownloader.GetEncryptedSize(ctx, prep.Params.RemotePath)
		if err != nil {
			return fmt.Errorf("failed to get encrypted size: %w", err)
		}
	}

	if err := validation.ValidateDownloadTarget(prep.Params.LocalPath); err != nil {
		return err
	}
	// Create output file directly (no temp file!)
	outFile, err := os.Create(prep.Params.LocalPath)
	if err != nil {
		return fmt.Errorf("failed to create output file: %w", err)
	}
	// Track whether we successfully closed the file.
	// We DON'T use defer outFile.Close() because that causes a race condition:
	// the deferred Close() executes AFTER the function returns, but verifyChecksum()
	// is called IMMEDIATELY after this function returns. On Windows, this can cause
	// verification to read an empty file while Close() is still pending.
	// Instead, we close explicitly after Sync() on success, and use this cleanup
	// function to ensure the file is closed on error paths.
	fileClosed := false
	defer func() {
		if !fileClosed {
			_ = outFile.Close()
		}
		// A failed download leaves nothing usable: this path keeps no resume
		// state, so its output is only ever re-fetched from the start. And it is
		// not always short — when the plaintext is a whole number of parts the
		// final encrypted part is padding only, so every plaintext byte can be
		// on disk before that part fails — which is exactly the file the daemon
		// adopts by size when no checksum is registered. Removed after the
		// close, because Windows refuses to remove a file anything still holds
		// open.
		if retErr != nil {
			_ = os.Remove(prep.Params.LocalPath)
		}
	}()

	// Create CBC streaming decryptor
	decryptor, err := encryption.NewCBCStreamingDecryptor(prep.EncryptionKey, prep.IV)
	if err != nil {
		return fmt.Errorf("failed to create CBC decryptor: %w", err)
	}

	// Create hasher to compute checksum during write, eliminating a race condition
	// where post-download verification could read stale data from filesystem cache.
	hasher := sha512.New()

	// Use part size from metadata, or calculate for files that lack partsize metadata.
	// Older uploads don't have partsize metadata, and the chunk size used during upload
	// may vary based on file size and memory constraints at upload time. The two
	// need not match: the object is one CBC chain decrypted in order, so any split
	// at a 16-byte boundary decrypts to the same bytes.
	decryptedSize := int64(0)
	if prep.Params.FileInfo != nil {
		decryptedSize = prep.Params.FileInfo.DecryptedSize
	}

	partSize := prep.PartSize
	if partSize == 0 {
		// No partsize in metadata - use calculated size based on file size.
		// This is fast (no probe download needed) and works for the vast majority of files.
		partSize = resources.ChunkSizeFromFileSize(decryptedSize)
		if prep.Params.OutputWriter != nil {
			fmt.Fprintf(prep.Params.OutputWriter, "Using calculated chunk size: %s (file missing partsize metadata)\n",
				cloud.FormatBytes(partSize))
		}
	}

	// Calculate number of parts using encryptedSize (from storage), NOT decryptedSize.
	// The API's decryptedSize may not match the actual encrypted data size,
	// especially if the file was compressed or if the metadata is stale.
	// We must download what's actually in storage, not what the API says "should" be there.
	numParts := (encryptedSize + partSize - 1) / partSize
	if numParts < 1 {
		numParts = 1
	}

	concurrency := 4
	if prep.TransferHandle != nil && prep.TransferHandle.GetThreads() > 1 {
		concurrency = prep.TransferHandle.GetThreads()
	}

	// Context with cancellation for error propagation
	// Note: cancelDownload is deferred AFTER scaler goroutine is created (see below)
	// to ensure proper cleanup order: cancel context, then wait for scaler to finish.
	downloadCtx, cancelDownload := context.WithCancel(ctx)

	// Track first error for clean shutdown
	var firstErr error
	var errOnce sync.Once

	// Decryption is sequential because CBC chains, so a part that arrives before
	// the one ahead of it has to wait in partBuffer. Queueing every part up front
	// meant a stalled part 0 slowed nothing down: the other workers fetched the
	// rest of the object and every one of those ranges sat in the buffer at once,
	// with nothing capping it — a large enough object buffered itself into RAM
	// until the process died.
	//
	// Parts are therefore dispatched lazily against a fixed number of slots: a
	// slot is taken before a part is queued and given back once that part has
	// been decrypted and dropped, so no more than reorderWindow parts exist
	// beyond nextPartToDecrypt at any moment, queued, in flight and buffered
	// together. Twice the concurrency keeps every worker fed while an earlier
	// part is still in flight. Workers the scaler adds later share the same
	// window rather than widening it; the bound is the point.
	reorderWindow := int64(concurrency) * 2
	if reorderWindow > numParts {
		reorderWindow = numParts
	}
	windowSlots := make(chan struct{}, reorderWindow)

	// Job channel for download workers
	jobChan := make(chan downloadJob, concurrency)

	// Result channel for downloaded parts
	resultChan := make(chan downloadResult, concurrency*2)

	// Dispatch parts into the window as it opens. Both sends watch the context
	// so a cancelled or failed download does not leave this goroutine parked on
	// a channel nobody will read again.
	dispatchDone := make(chan struct{})
	go func() {
		defer close(dispatchDone)
		defer close(jobChan)

		for i := int64(0); i < numParts; i++ {
			select {
			case windowSlots <- struct{}{}:
			case <-downloadCtx.Done():
				return
			}

			startByte := i * partSize
			length := partSize
			if startByte+length > encryptedSize {
				length = encryptedSize - startByte
			}

			select {
			case jobChan <- downloadJob{partIndex: i, startByte: startByte, length: length}:
			case <-downloadCtx.Done():
				return
			}
		}
	}()

	var workerCount int32 = int32(concurrency)

	// Declared before worker function so the closure can capture it
	var downloadedBytes int64 // Bytes downloaded from cloud (updated via streaming callback)

	// Download worker function - shared by initial workers and dynamically spawned workers
	downloadWorker := func(workerID int) {
		for job := range jobChan {
			// Check for cancellation
			select {
			case <-downloadCtx.Done():
				return
			default:
			}

			// Progress callback updates downloadedBytes atomically during the download,
			// providing smooth byte-level progress instead of jumpy per-part updates.
			progressCallback := func(bytesRead int64) {
				atomic.AddInt64(&downloadedBytes, bytesRead)
			}

			// Download this part (with streaming progress callback)
			// objectVersion pins every part to the object GetEncryptedSize
			// measured: a part that comes from a re-upload aborts the download
			// instead of being decrypted into the file alongside the parts of
			// the version it replaced.
			ciphertext, partVersion, downloadErr := partDownloader.DownloadEncryptedRange(
				downloadCtx, prep.Params.RemotePath, job.startByte, job.length, objectVersion, progressCallback)

			// The part's own pin only compared the ranges of that one call. The
			// version it settled on is compared against the rest of the
			// download's here, which is the only place they meet.
			if downloadErr == nil {
				downloadErr = evidence.observe(partVersion)
			}

			if downloadErr != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("failed to download part %d: %w", job.partIndex, downloadErr) })
				cancelDownload()
				resultChan <- downloadResult{partIndex: job.partIndex, err: downloadErr}
				return
			}

			// Send downloaded part to result channel
			select {
			case resultChan <- downloadResult{partIndex: job.partIndex, ciphertext: ciphertext}:
			case <-downloadCtx.Done():
				return
			}
		}
	}

	// Start initial download worker pool
	var downloadWg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		downloadWg.Add(1)
		go func(workerID int) {
			defer downloadWg.Done()
			downloadWorker(workerID)
		}(i)
	}

	// Background scaler - dynamically spawns additional workers when threads become available.
	// This handles the case where other concurrent transfers finish and release their threads.
	scalerDone := make(chan struct{})
	go func() {
		defer close(scalerDone)

		if prep.TransferHandle == nil {
			return // No transfer handle, can't scale
		}

		ticker := time.NewTicker(constants.ProgressUpdateInterval)
		defer ticker.Stop()

		for {
			select {
			case <-downloadCtx.Done():
				return
			case <-ticker.C:
				// Try to acquire up to 4 more threads at a time
				acquired := prep.TransferHandle.TryAcquireMore(4)
				if acquired > 0 {
					// Spawn additional workers
					for i := 0; i < acquired; i++ {
						newWorkerID := int(atomic.AddInt32(&workerCount, 1))
						downloadWg.Add(1)
						go func(wid int) {
							defer downloadWg.Done()
							downloadWorker(wid)
						}(newWorkerID)
					}
				}
			}
		}
	}()

	// Ensure the scaler and dispatcher goroutines are properly cleaned up on
	// function exit. Cancel the context first (signals both to stop), then wait
	// for them to finish. This prevents goroutine leaks.
	defer func() {
		cancelDownload()
		<-scalerDone
		<-dispatchDone
	}()

	// Close result channel when all workers finish
	go func() {
		downloadWg.Wait()
		close(resultChan)
	}()

	// Buffer for out-of-order parts (download may complete in any order)
	partBuffer := make(map[int64][]byte)
	var bufferMu sync.Mutex

	// Track progress
	// Note: downloadedBytes is declared earlier (before worker function) for closure capture
	var decryptedBytes int64 // Bytes actually written to disk
	decryptedParts := int64(0)
	nextPartToDecrypt := int64(0)

	// Progress ticker for smooth updates using downloadedBytes (encrypted bytes downloaded)
	// for byte-level progress. Progress reflects actual network I/O.
	progressTicker := time.NewTicker(constants.ProgressUpdateInterval)
	progressDone := make(chan struct{})
	progressStopped := make(chan struct{})
	go func() {
		defer close(progressStopped)
		defer progressTicker.Stop()
		for {
			select {
			case <-progressTicker.C:
				if prep.Params.ProgressCallback != nil && encryptedSize > 0 {
					// Progress = bytes downloaded / total encrypted bytes.
					// downloadedBytes is updated in real-time via streaming callback.
					currentBytes := atomic.LoadInt64(&downloadedBytes)
					progress := float64(currentBytes) / float64(encryptedSize)
					if progress > 1.0 {
						progress = 1.0
					}
					prep.Params.ProgressCallback(progress)
				}
			case <-progressDone:
				return
			}
		}
	}()
	// Join it, not just signal it — see downloadStreamingConcurrent.
	stopProgress := sync.OnceFunc(func() {
		close(progressDone)
		<-progressStopped
	})
	defer stopProgress()

	// Report 0% progress immediately so users see the transfer has started.
	if prep.Params.ProgressCallback != nil {
		prep.Params.ProgressCallback(0.0)
	}

	// Process downloaded parts - decrypt in order
	for result := range resultChan {
		if result.err != nil {
			// Error already recorded, continue draining
			continue
		}

		// Buffer this part
		// downloadedBytes is updated via streaming progress callback in the worker,
		// so we don't add here (would double-count).
		bufferMu.Lock()
		partBuffer[result.partIndex] = result.ciphertext

		// Decrypt all consecutive parts starting from nextPartToDecrypt
		for {
			ciphertext, exists := partBuffer[nextPartToDecrypt]
			if !exists {
				bufferMu.Unlock()
				break
			}

			// Remove from buffer to free memory
			delete(partBuffer, nextPartToDecrypt)
			bufferMu.Unlock()

			// Determine if this is the final part
			isFinal := (nextPartToDecrypt == numParts-1)

			// Decrypt this part (sequential - CBC constraint)
			plaintext, decryptErr := decryptor.DecryptPart(ciphertext, isFinal)
			if decryptErr != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("failed to decrypt part %d: %w", nextPartToDecrypt, decryptErr) })
				cancelDownload()
				break
			}

			// Write plaintext directly to output file
			bytesWritten, writeErr := outFile.Write(plaintext)
			if writeErr != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("failed to write part %d: %w", nextPartToDecrypt, writeErr) })
				cancelDownload()
				break
			}
			hasher.Write(plaintext)

			atomic.AddInt64(&decryptedBytes, int64(bytesWritten))
			decryptedParts++
			nextPartToDecrypt++

			// This part is written and its ciphertext is gone, so the slot it
			// occupied lets the dispatcher queue one more. Always available:
			// every buffered part holds a slot taken when it was queued.
			<-windowSlots

			// Progress is reported only by the ticker using decryptedBytes,
			// not per-part, to prevent jumpy progress from two conflicting sources.

			bufferMu.Lock()
		}

	}

	// Check for errors
	if firstErr != nil {
		return firstErr
	}

	// Verify all parts were processed
	if decryptedParts != numParts {
		return fmt.Errorf("incomplete download: processed %d of %d parts", decryptedParts, numParts)
	}

	// Store computed hash for caller — this hash was computed during write, so it's
	// authoritative. Comparing it against the expected checksum is DownloadFile's
	// job, not ours: it owns the strict-vs---skip-checksum decision and the
	// quarantine of a corrupt file. Failing here instead would return before any
	// of that, leaving the corrupt file in place. The v1 and legacy paths already
	// hand the hash back the same way.
	prep.ComputedHash = hex.EncodeToString(hasher.Sum(nil))

	stopProgress()
	// Report 100% at end
	if prep.Params.ProgressCallback != nil {
		prep.Params.ProgressCallback(1.0)
	}

	// Complete transfer handle if provided
	if prep.TransferHandle != nil {
		prep.TransferHandle.Complete()
	}

	// Sync file to disk before returning to ensure all data is written before
	// checksum verification. Without this, sporadic checksum failures occur where
	// the file is read as empty due to OS buffer not being flushed.
	if err := outFile.Sync(); err != nil {
		return fmt.Errorf("failed to sync file to disk: %w", err)
	}

	// Explicit Close() BEFORE returning to prevent race condition.
	// verifyChecksum() is called immediately after this function returns,
	// so we must ensure the file handle is fully closed before returning.
	// Without this, sporadic checksum failures occur on Windows where the
	// deferred Close() was still pending when verification tried to read the file.
	if err := outFile.Close(); err != nil {
		return fmt.Errorf("failed to close file: %w", err)
	}
	fileClosed = true

	return nil
}

// downloadStreaming downloads using streaming (v1) format.
// Parts are downloaded and decrypted individually.
func (d *Downloader) downloadStreaming(ctx context.Context, prep *DownloadPrep, streamingProvider StreamingConcurrentDownloader) error {
	if prep.Params.OutputWriter != nil {
		fmt.Fprintf(prep.Params.OutputWriter, "Using streaming format (v1) download\n")
	}

	// Determine concurrency
	threads := 1
	if prep.TransferHandle != nil {
		threads = prep.TransferHandle.GetThreads()
	}

	// Decode fileId for streaming decryption
	fileId, err := encryption.DecodeBase64(prep.FileID)
	if err != nil {
		return fmt.Errorf("failed to decode file ID: %w", err)
	}

	// For concurrent streaming download, use the provider's concurrent method
	if threads > 1 {
		return d.downloadStreamingConcurrent(ctx, prep, threads, streamingProvider, fileId)
	}

	// Sequential streaming download
	return d.downloadStreamingSequential(ctx, prep, streamingProvider, fileId)
}

// downloadStreamingSequential performs a sequential streaming download.
func (d *Downloader) downloadStreamingSequential(
	ctx context.Context,
	prep *DownloadPrep,
	streamingProvider StreamingConcurrentDownloader,
	fileId []byte,
) error {
	if err := validation.ValidateDownloadTarget(prep.Params.LocalPath); err != nil {
		return err
	}
	// Use the provider's streaming download method
	return streamingProvider.DownloadStreaming(
		ctx,
		prep.Params.RemotePath,
		prep.Params.LocalPath,
		prep.EncryptionKey,
		prep.Params.ProgressCallback,
	)
}

// downloadStreamingConcurrent performs a concurrent streaming download.
// Parts are downloaded and decrypted in parallel using worker goroutines.
// Each part is independently encrypted with a key derived from (masterKey, fileId, partIndex),
// enabling true parallel decryption without dependencies between parts.
func (d *Downloader) downloadStreamingConcurrent(
	ctx context.Context,
	prep *DownloadPrep,
	threads int,
	streamingProvider StreamingConcurrentDownloader,
	fileId []byte,
) error {
	// Check if provider supports part-level downloads
	partDownloader, ok := streamingProvider.(StreamingPartDownloader)
	if !ok {
		// Fall back to sequential if provider doesn't support part downloads
		if prep.Params.OutputWriter != nil {
			fmt.Fprintf(prep.Params.OutputWriter, "Note: Provider doesn't support concurrent streaming, using sequential mode\n")
		}
		return d.downloadStreamingSequential(ctx, prep, streamingProvider, fileId)
	}

	if prep.Params.OutputWriter != nil {
		fmt.Fprintf(prep.Params.OutputWriter, "Using concurrent streaming download with %d threads\n", threads)
	}

	// Ensure transfer handle is completed when done
	if prep.TransferHandle != nil {
		defer prep.TransferHandle.Complete()
	}

	// Get streaming metadata from provider
	encryptedSize, objectVersion, err := partDownloader.GetEncryptedSize(ctx, prep.Params.RemotePath)
	if err != nil {
		return fmt.Errorf("failed to get encrypted file size: %w", err)
	}
	evidence := prep.evidence()

	// Calculate encrypted part size (plaintext partSize + PKCS7 padding = multiple of 16)
	encryptedPartSize := encryption.CalculateEncryptedPartSize(prep.PartSize)

	// Calculate number of parts
	numParts := (encryptedSize + encryptedPartSize - 1) / encryptedPartSize

	// Download into a scratch file beside the destination rather than into the
	// destination itself. The first act below is to pre-allocate the whole part
	// span, so a part that never arrives would otherwise leave a full-size file
	// holed with zeros exactly where the finished download belongs — and a file
	// whose size matches DecryptedSize is one the daemon adopts on the next run
	// instead of fetching again. Same directory, so the rename at the end is
	// atomic.
	partialPath := prep.Params.LocalPath + ".partial"

	if err := validation.ValidateDownloadTarget(prep.Params.LocalPath, partialPath); err != nil {
		return err
	}
	// Create output file and pre-allocate
	outFile, err := os.OpenFile(partialPath, os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return fmt.Errorf("failed to create output file: %w", err)
	}
	// Track whether we successfully closed the file (see downloadCBCStreaming for explanation)
	fileClosed := false
	renamed := false
	defer func() {
		if !fileClosed {
			_ = outFile.Close()
		}
		// Nothing reads the scratch file back — every attempt downloads all of
		// the parts, so there is no resume that would adopt it — which makes a
		// leftover pure litter. Removed after the close, because Windows refuses
		// to remove a file anything still holds open.
		if !renamed {
			_ = os.Remove(partialPath)
		}
	}()

	// Pre-allocate file to maximum possible size (will truncate later)
	maxPossibleSize := numParts * prep.PartSize
	if err := outFile.Truncate(maxPossibleSize); err != nil {
		return fmt.Errorf("failed to pre-allocate file: %w", err)
	}

	// Create streaming decryptor (thread-safe for per-part decryption)
	decryptor, err := encryption.NewStreamingDecryptor(prep.EncryptionKey, fileId, prep.PartSize)
	if err != nil {
		return fmt.Errorf("failed to create streaming decryptor: %w", err)
	}

	// Set up concurrent download
	type partJob struct {
		partIndex       int64
		encryptedStart  int64
		encryptedEnd    int64
		plaintextOffset int64
	}

	type partResult struct {
		partIndex     int64
		plaintextSize int64
		err           error
	}

	// Create channels
	jobChan := make(chan partJob, threads*2)
	resultChan := make(chan partResult, numParts)

	// Context with cancellation for error handling
	opCtx, cancelOp := context.WithCancel(ctx)
	defer cancelOp()

	// Error handling
	var firstError error
	var errorMu sync.Mutex
	var errorOnce sync.Once
	setError := func(err error) {
		errorOnce.Do(func() {
			errorMu.Lock()
			firstError = err
			errorMu.Unlock()
			cancelOp()
		})
	}

	// Progress tracking
	var decryptedBytes int64
	progressTicker := time.NewTicker(300 * time.Millisecond)
	defer progressTicker.Stop()

	decryptedSize := int64(0)
	if prep.Params.FileInfo != nil {
		decryptedSize = prep.Params.FileInfo.DecryptedSize
	}

	progressDone := make(chan struct{})
	progressStopped := make(chan struct{})
	go func() {
		defer close(progressStopped)
		for {
			select {
			case <-progressTicker.C:
				if prep.Params.ProgressCallback != nil && decryptedSize > 0 {
					currentBytes := atomic.LoadInt64(&decryptedBytes)
					prep.Params.ProgressCallback(float64(currentBytes) / float64(decryptedSize))
				}
			case <-progressDone:
				return
			}
		}
	}()
	// Join it, not just signal it: the callback belongs to the caller, and one
	// that runs after this download has returned reports progress for a transfer
	// that is over — to a progress bar that may already have been torn down.
	// The final 100% report stops it first, so that report never runs
	// alongside a tick.
	stopProgress := sync.OnceFunc(func() {
		close(progressDone)
		<-progressStopped
	})
	defer stopProgress()

	// Report 0% progress immediately so users see the transfer has started.
	if prep.Params.ProgressCallback != nil {
		prep.Params.ProgressCallback(0.0)
	}

	// File write mutex (for WriteAt operations)
	var fileMu sync.Mutex

	// Start worker goroutines
	var wg sync.WaitGroup
	for i := 0; i < threads; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()

			for job := range jobChan {
				select {
				case <-opCtx.Done():
					return
				default:
				}

				// Download encrypted part bytes
				// Note: For HKDF format, progress callback is nil since this legacy format
				// uses decryptedBytes for progress. CBC format (v2) uses streaming progress.
				ciphertext, partVersion, err := partDownloader.DownloadEncryptedRange(
					opCtx,
					prep.Params.RemotePath,
					job.encryptedStart,
					job.encryptedEnd-job.encryptedStart,
					objectVersion,
					nil, // Progress callback not used for HKDF format
				)
				// The part's own pin only compared the ranges of that one call.
				// The version it settled on is compared against the rest of the
				// download's here, which is the only place they meet.
				if err == nil {
					err = evidence.observe(partVersion)
				}
				if err != nil {
					setError(fmt.Errorf("failed to download part %d: %w", job.partIndex, err))
					resultChan <- partResult{partIndex: job.partIndex, err: err}
					return
				}

				// Decrypt this part (uses per-part key derivation)
				plaintext, err := decryptor.DecryptPart(job.partIndex, ciphertext)
				if err != nil {
					setError(fmt.Errorf("failed to decrypt part %d: %w", job.partIndex, err))
					resultChan <- partResult{partIndex: job.partIndex, err: err}
					return
				}

				// Write plaintext to correct offset in file
				fileMu.Lock()
				_, writeErr := outFile.WriteAt(plaintext, job.plaintextOffset)
				fileMu.Unlock()

				if writeErr != nil {
					setError(fmt.Errorf("failed to write part %d: %w", job.partIndex, writeErr))
					resultChan <- partResult{partIndex: job.partIndex, err: writeErr}
					return
				}

				atomic.AddInt64(&decryptedBytes, int64(len(plaintext)))

				resultChan <- partResult{
					partIndex:     job.partIndex,
					plaintextSize: int64(len(plaintext)),
					err:           nil,
				}
			}
		}(i)
	}

	// Queue jobs
	producerDone := make(chan struct{})
	go func() {
		defer close(producerDone)
		defer close(jobChan)

		var plaintextOffset int64 = 0
		for partIdx := int64(0); partIdx < numParts; partIdx++ {
			select {
			case <-opCtx.Done():
				return
			default:
			}

			encStart := partIdx * encryptedPartSize
			encEnd := encStart + encryptedPartSize
			if encEnd > encryptedSize {
				encEnd = encryptedSize
			}

			// The send watches the context because the workers are the only
			// readers: once a failed part cancels the operation they exit, and
			// an unguarded send here would park forever on a queue nobody will
			// drain again.
			select {
			case jobChan <- partJob{
				partIndex:       partIdx,
				encryptedStart:  encStart,
				encryptedEnd:    encEnd,
				plaintextOffset: plaintextOffset,
			}:
			case <-opCtx.Done():
				return
			}

			// Calculate plaintext offset for next part
			// For non-last parts, this is exactly partSize
			// For last part, it doesn't matter (no next part)
			if partIdx < numParts-1 {
				plaintextOffset += prep.PartSize
			}
		}
	}()

	// Join the producer before returning. The wait group below covers the
	// workers only, so without this the driver could return while the producer
	// and its queued buffers stayed alive — one leak per attempt, and a retried
	// download runs the attempt again. Cancelling first releases a producer
	// parked on a send.
	defer func() {
		cancelOp()
		<-producerDone
	}()

	// Collect results and track final file size
	var finalFileSize int64
	var resultsReceived int64
	var lastPartPlaintextSize int64

	// Wait for workers to finish
	go func() {
		wg.Wait()
		close(resultChan)
	}()

	for result := range resultChan {
		if result.err != nil {
			// Error already set via setError
			continue
		}

		resultsReceived++

		// Track the last part's plaintext size for accurate file truncation
		if result.partIndex == numParts-1 {
			lastPartPlaintextSize = result.plaintextSize
		}
	}

	// Check for errors
	errorMu.Lock()
	if firstError != nil {
		err := firstError
		errorMu.Unlock()
		return err
	}
	errorMu.Unlock()

	// Workers return silently on a cancelled context, so no error does not mean
	// every part arrived. resultsReceived is the assertion that makes the
	// difference visible: without it a cancellation between two part requests
	// ran on to truncation, hashing and the rename, publishing a file of the
	// right length with holes wherever a part never landed.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("download cancelled after %d of %d parts: %w", resultsReceived, numParts, ctxErr)
	}
	if resultsReceived < numParts {
		return fmt.Errorf("incomplete download: received %d of %d parts", resultsReceived, numParts)
	}

	// Calculate and set final file size
	if numParts > 0 {
		finalFileSize = (numParts-1)*prep.PartSize + lastPartPlaintextSize
	}

	// Truncate file to exact size
	if err := outFile.Truncate(finalFileSize); err != nil {
		return fmt.Errorf("failed to truncate file to final size: %w", err)
	}

	// Compute hash after all parts written (still open file handle).
	// HKDF uses WriteAt for parallel writes, so we must read sequentially to hash.
	// This avoids a race condition where post-download verification re-reads
	// the file and may get stale cache data.
	if _, err := outFile.Seek(0, 0); err != nil {
		return fmt.Errorf("failed to seek to beginning for hash: %w", err)
	}
	hasher := sha512.New()
	if _, err := io.Copy(hasher, outFile); err != nil {
		return fmt.Errorf("failed to compute hash: %w", err)
	}
	prep.ComputedHash = hex.EncodeToString(hasher.Sum(nil))

	// Sync file to disk before returning to ensure all data is written before
	// checksum verification (see downloadCBCStreaming for full explanation).
	if err := outFile.Sync(); err != nil {
		return fmt.Errorf("failed to sync file to disk: %w", err)
	}

	// Explicit Close() BEFORE returning (see downloadCBCStreaming for explanation)
	if err := outFile.Close(); err != nil {
		return fmt.Errorf("failed to close file: %w", err)
	}
	fileClosed = true

	// Every part is written, the size is final, the hash is computed and the
	// bytes are on disk: only now does the scratch file become the download,
	// if nothing but a file has appeared at the destination meanwhile.
	if err := validation.ValidateDownloadTarget(prep.Params.LocalPath); err != nil {
		return err
	}
	if err := os.Rename(partialPath, prep.Params.LocalPath); err != nil {
		return fmt.Errorf("failed to move the completed download into place: %w", err)
	}
	renamed = true

	stopProgress()
	// Report 100% progress
	if prep.Params.ProgressCallback != nil {
		prep.Params.ProgressCallback(1.0)
	}

	return nil
}

// StreamingConcurrentDownloader extends CloudTransfer with concurrent streaming download support.
// Providers that support format detection and streaming downloads implement this interface.
type StreamingConcurrentDownloader interface {
	cloud.CloudTransfer

	// DetectFormat detects the encryption format from cloud storage metadata.
	// Returns: formatVersion (0=legacy, 1=streaming), fileId (base64), partSize, iv (for legacy), error
	// For legacy format (v0): fileId and partSize will be empty/zero, iv is populated from metadata.
	// For streaming format (v1): fileId and partSize are populated, iv will be empty.
	// Returns iv for legacy format support.
	DetectFormat(ctx context.Context, remotePath string) (formatVersion int, fileId string, partSize int64, iv []byte, err error)

	// DownloadStreaming downloads and decrypts a file using streaming format (v1).
	// masterKey is the encryption key from Rescale API.
	// Format metadata (fileId, partSize) is read from cloud storage metadata.
	DownloadStreaming(ctx context.Context, remotePath, localPath string, masterKey []byte, progressCallback cloud.ProgressCallback) error
}

// StreamingPartDownloader extends StreamingConcurrentDownloader with methods needed
// for concurrent part-level downloads. Providers implement this to enable true parallel
// streaming downloads where each part can be downloaded and decrypted independently.
type StreamingPartDownloader interface {
	StreamingConcurrentDownloader

	// GetEncryptedSize returns the total encrypted size of the file in cloud
	// storage, and the version of the object it measured — the S3 or Azure
	// ETag, empty when the backend reported none.
	// This is needed to calculate the number of parts for concurrent download.
	GetEncryptedSize(ctx context.Context, remotePath string) (size int64, version string, err error)

	// DownloadEncryptedRange downloads a specific byte range of the encrypted file.
	// Used by the concurrent download orchestrator to download individual parts.
	// Returns the raw encrypted bytes for the specified range.
	// version pins the range to one version of the object: a range that comes
	// back from a different one fails with ErrObjectReplaced instead of being
	// decrypted into a file alongside parts of the version it replaced. Empty
	// means this call has nothing to compare against, for a backend whose
	// metadata request reported no version at all.
	// The version the returned bytes did come from is reported back, empty when
	// the backend reported none. One call sees only its own range, so the
	// caller is the only place the answers given to the parts of one download
	// can be held against each other.
	// progressCallback (optional) is called with bytes downloaded for smooth progress.
	// Pass nil if progress tracking is not needed (e.g., during chunk size probing).
	DownloadEncryptedRange(ctx context.Context, remotePath string, offset, length int64, version string, progressCallback func(int64)) (data []byte, observedVersion string, err error)
}

// LegacyDownloader extends CloudTransfer with legacy format (v0) download support.
// Providers that support legacy pre-encrypted downloads implement this interface.
// The orchestrator handles disk space checks, resume state, and decryption coordination.
type LegacyDownloader interface {
	cloud.CloudTransfer

	// DownloadEncryptedFile downloads an encrypted file (legacy v0 format) to a local path.
	// This downloads the encrypted file; the orchestrator handles decryption.
	// The params contain all information needed for download including resume state.
	DownloadEncryptedFile(ctx context.Context, params LegacyDownloadParams) error
}

// LegacyDownloadParams contains parameters for downloading a legacy (v0) format file.
type LegacyDownloadParams struct {
	RemotePath       string                 // Cloud storage path
	EncryptedPath    string                 // Local path to save encrypted file
	EncryptionKey    []byte                 // Encryption key for decryption
	IV               []byte                 // IV from cloud metadata
	FileSize         int64                  // Total file size
	FormatVersion    int                    // Detected format; not 0 when another format is read the legacy way
	FileInfo         *models.CloudFile      // File metadata (for cross-storage credential fetching)
	TransferHandle   *transfer.Transfer     // For concurrency control
	ProgressCallback cloud.ProgressCallback // Progress reporting
	OutputWriter     io.Writer              // Status messages
}
