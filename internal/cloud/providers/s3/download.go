// Package s3 provides an S3 implementation of the CloudTransfer interface.
// This file implements the LegacyDownloader interface for legacy (v0) format downloads.
//
// Uses S3Client directly for all operations.
// Note: StreamingConcurrentDownloader (DetectFormat, DownloadStreaming) is in
// streaming_concurrent.go.
package s3

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	nethttp "net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/rescale/rescale-int/internal/cloud"
	"github.com/rescale/rescale-int/internal/cloud/state"
	"github.com/rescale/rescale-int/internal/cloud/storage"
	"github.com/rescale/rescale-int/internal/cloud/transfer"
	"github.com/rescale/rescale-int/internal/constants"
	inthttp "github.com/rescale/rescale-int/internal/http"
	internaltransfer "github.com/rescale/rescale-int/internal/transfer"
)

// Verify that Provider implements LegacyDownloader
var _ transfer.LegacyDownloader = (*Provider)(nil)

// DownloadEncryptedFile downloads an encrypted file (legacy v0 format) to a local path.
// This implements the LegacyDownloader interface.
// The orchestrator handles decryption; this method just downloads the encrypted bytes.
// Uses S3Client with file-specific credentials for cross-storage downloads.
func (p *Provider) DownloadEncryptedFile(ctx context.Context, params transfer.LegacyDownloadParams) error {
	// Get or create S3 client with file-specific credentials (for cross-storage downloads)
	s3Client, err := p.getOrCreateS3ClientForFile(ctx, params.FileInfo)
	if err != nil {
		return fmt.Errorf("failed to get S3 client: %w", err)
	}

	// Ensure fresh credentials
	if err := s3Client.EnsureFreshCredentials(ctx); err != nil {
		return fmt.Errorf("failed to refresh credentials: %w", err)
	}

	// Get file size from params, or fetch from S3 if not provided
	fileSize, etag := params.FileSize, ""
	if fileSize == 0 {
		// Fetch file size from S3 metadata
		headResp, err := s3Client.HeadObject(ctx, params.RemotePath)
		if err != nil {
			return fmt.Errorf("failed to get object metadata: %w", err)
		}
		if fileSize, err = required(headResp.ContentLength, "Content-Length"); err != nil {
			return err
		}
		etag = aws.ToString(headResp.ETag)
	}

	// Choose download method based on file size and transfer handle
	if fileSize > constants.MultipartThreshold {
		var accepted atomic.Bool // S3 answered a range
		// Use chunked download for large files
		if params.TransferHandle != nil && params.TransferHandle.GetThreads() > 1 {
			// Concurrent chunked download
			err = p.downloadChunkedConcurrent(
				ctx,
				s3Client,
				params.RemotePath,
				params.EncryptedPath,
				fileSize,
				params.ProgressCallback,
				params.TransferHandle,
				&accepted,
			)
		} else {
			// Sequential chunked download
			err = p.downloadChunkedWithProgress(
				ctx,
				s3Client,
				params.RemotePath,
				params.EncryptedPath,
				fileSize,
				params.ProgressCallback,
				&accepted,
			)
		}
		if !rangeChangedOnTheWay(ctx, err, params, etag, accepted.Load()) {
			return err
		}
		return downloadWholeAfterRangeChanged(ctx, s3Client, params, fileSize, etag, err)
	}

	// Small file: single download
	return p.downloadSingleWithProgress(
		ctx,
		s3Client,
		params.RemotePath,
		params.EncryptedPath,
		params.ProgressCallback,
		fileSize,
	)
}

// downloadSingleWithProgress downloads a file in a single GET request with
// progress callback. A retry rewrites the file from its first byte, so the
// progress shown can step back.
func (p *Provider) downloadSingleWithProgress(ctx context.Context, s3Client *S3Client, objectKey, localPath string, progressCallback func(float64), totalSize int64) error {
	if err := s3Client.GetObject(ctx, objectKey, func(body io.Reader) error {
		return transfer.WriteBodyWithProgress(body, localPath, progressCallback, totalSize)
	}); err != nil {
		return fmt.Errorf("failed to get object: %w", err)
	}
	return nil
}

// rangeChangedOnTheWay reports whether err, what the ranged download of a
// legacy object ended with, is S3 refusing the signature of a range only
// because its range header arrived changed, with nothing yet that a rerun
// could resume from. A proxy or security software on the way that removes or
// rewrites the header leaves the same GET without a range untouched: that is
// the request objects of 100 MB or less are always fetched with.
func rangeChangedOnTheWay(ctx context.Context, err error, params transfer.LegacyDownloadParams, etag string, accepted bool) bool {
	var refused *signatureMismatch
	if ctx.Err() != nil || params.FormatVersion != 0 || etag == "" || accepted ||
		!errors.As(err, &refused) || !refused.onlyRangeChanged() {
		return false
	}
	resume, loadErr := state.LoadDownloadState(params.EncryptedPath)
	return loadErr == nil && (resume == nil || len(resume.CompletedChunks) == 0)
}

// downloadWholeAfterRangeChanged fetches, once, the object whose ranges S3
// refused because their range header was changed on the way, as one GET
// without a range. If that fails too, refused, the ranged download's error
// with its diagnosis, stays the error, unless the download was cancelled or
// the disk filled.
func downloadWholeAfterRangeChanged(ctx context.Context, s3Client *S3Client, params transfer.LegacyDownloadParams, size int64, etag string, refused error) error {
	// The ranges' resume record, which holds no chunk, would describe a file
	// that is about to be written again from its start.
	if state.DeleteDownloadState(params.EncryptedPath) != nil {
		return refused
	}
	s3Client.retryObserver.Notify(cloud.RetryEvent{Message: "S3 refused the ranged request because the range header was changed on the way; downloading " +
		strings.TrimSuffix(filepath.Base(params.EncryptedPath), ".encrypted") + " in one request instead" +
		" (ask your network team to let the Range header through unchanged)"})

	err := downloadWhole(ctx, s3Client, params, size, etag)
	if err == nil {
		return nil
	}
	_ = os.Remove(params.EncryptedPath)
	if ctx.Err() != nil || storage.IsDiskFullError(err) {
		return err
	}
	return fmt.Errorf("%w; downloading it in one request instead failed too: %v", refused, err)
}

// wholeStallLimit is how long the one GET without a range may go without S3's
// answer, or its body without another byte, before the download gives up on
// it, as it would on one range. A variable so a test can shorten it.
var wholeStallLimit = constants.PartOperationTimeout

// downloadWhole fetches the object as one GET without a range into
// params.EncryptedPath. Its time limit is what the ranges would have had one
// after another, and a request that brings nothing for wholeStallLimit is
// given up on. The answer has to be all of the object the HEAD described:
// status 200 with no Content-Range, the same ETag and exactly size bytes.
//
// For a second or two after S3 has refused a GET of an object it refuses the
// next one too, correctly signed and received unchanged. A refused request is
// therefore sent again, as a refused range is. Any other failure, and the
// body, get one try.
func downloadWhole(ctx context.Context, s3Client *S3Client, params transfer.LegacyDownloadParams, size int64, etag string) error {
	chunks := (size + constants.ChunkSize - 1) / constants.ChunkSize
	ctx, cancel := context.WithTimeout(ctx, time.Duration(chunks)*constants.PartOperationTimeout)
	defer cancel()
	ctx, stall := context.WithCancelCause(ctx)
	defer stall(nil)
	stalled := fmt.Errorf("no data arrived for %v", wholeStallLimit)
	timer := time.AfterFunc(wholeStallLimit, func() { stall(stalled) })
	defer timer.Stop()
	var resp *s3.GetObjectOutput
	var failed error
	err := s3Client.RetryWithBackoff(ctx, "GetObject", func() (err error) {
		timer.Reset(wholeStallLimit)
		resp, err = s3Client.Client().GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s3Client.Bucket()), Key: aws.String(params.RemotePath)},
			func(o *s3.Options) { o.RetryMaxAttempts = 1 })
		timer.Reset(wholeStallLimit) // S3 answered
		if err != nil && inthttp.ClassifyError(err) != inthttp.ErrorTypeCredential {
			failed, err = err, nil
		}
		return err
	})
	if err = cmp.Or(err, failed); err != nil {
		if context.Cause(ctx) == stalled {
			return stalled
		}
		return err
	}
	defer resp.Body.Close()

	status := 0
	if raw, ok := awsmiddleware.GetRawResponse(resp.ResultMetadata).(*smithyhttp.Response); ok {
		status = raw.StatusCode
	}
	if status != nethttp.StatusOK || resp.ContentRange != nil {
		return fmt.Errorf("S3 answered %d with Content-Range %q, not the whole object", status, aws.ToString(resp.ContentRange))
	}
	if got := aws.ToString(resp.ETag); got != etag {
		return fmt.Errorf("S3 answered with ETag %s, not the object's %s", got, etag)
	}
	body := &transfer.ProgressReader{Reader: io.LimitReader(resp.Body, size+1), Callback: func(int64) { timer.Reset(wholeStallLimit) }}
	if err := transfer.WriteBodyWithProgress(body, params.EncryptedPath, params.ProgressCallback, size); err != nil {
		if context.Cause(ctx) == stalled {
			return stalled
		}
		return err
	}
	info, err := os.Stat(params.EncryptedPath)
	if err != nil {
		return err
	}
	if info.Size() != size {
		return fmt.Errorf("S3 sent %d bytes, not the object's %d", info.Size(), size)
	}
	return nil
}

// downloadChunkedWithProgress downloads a file in chunks with progress callback.
// Uses S3Client directly.
// Wraps request+read+close in single retry to handle mid-transfer proxy failures.
func (p *Provider) downloadChunkedWithProgress(ctx context.Context, s3Client *S3Client, objectKey, localPath string, totalSize int64, progressCallback func(float64), accepted *atomic.Bool) error {
	// GetObjectRangeOnce is the non-retrying variant, so the shared helper's
	// per-chunk retry is the only retry. This download has no HEAD of its own,
	// so the first range's ETag is what the rest are pinned to.
	return transfer.DownloadChunkedToFile(ctx, s3Client.RetryWithBackoff, localPath, totalSize, progressCallback,
		transfer.PinObjectVersion(noteAccepted(rangeReaderWithETag(s3Client, objectKey), accepted), ""))
}

// noteAccepted is open, recording in accepted when S3 answers a range at all.
func noteAccepted(open transfer.OpenRangeVersioned, accepted *atomic.Bool) transfer.OpenRangeVersioned {
	return func(ctx context.Context, offset, length int64) (io.ReadCloser, string, error) {
		body, etag, err := open(ctx, offset, length)
		if err == nil {
			accepted.Store(true)
		}
		return body, etag, err
	}
}

// rangeReaderWithETag opens one byte range and reports the ETag S3 answered
// with, which is what pins a download made of many ranges to one version of the
// object.
func rangeReaderWithETag(s3Client *S3Client, objectKey string) transfer.OpenRangeVersioned {
	return func(attemptCtx context.Context, offset, length int64) (io.ReadCloser, string, error) {
		// Per-request If-Match is deliberately not sent: intercepting proxies
		// (issue #22) can mangle ETag headers into spurious 412s.
		// Comparing the ETag that comes back detects the same replacement
		// without putting a condition on the wire.
		resp, err := s3Client.GetObjectRangeOnce(attemptCtx, objectKey, offset, offset+length-1, "")
		if err != nil {
			return nil, "", err
		}
		etag := ""
		if resp.ETag != nil {
			etag = *resp.ETag
		}
		return resp.Body, etag, nil
	}
}

// downloadChunkedConcurrent downloads a file using concurrent range requests.
// The shared driver owns the chunking, resume state, worker pool and writes; this
// wrapper supplies only the S3 calls.
func (p *Provider) downloadChunkedConcurrent(
	ctx context.Context,
	s3Client *S3Client,
	objectKey, localPath string,
	totalSize int64,
	progressCallback func(float64),
	transferHandle *internaltransfer.Transfer,
	accepted *atomic.Bool,
) error {
	// If no transfer handle provided or only 1 thread, fall back to sequential
	if transferHandle == nil || transferHandle.GetThreads() <= 1 {
		return p.downloadChunkedWithProgress(ctx, s3Client, objectKey, localPath, totalSize, progressCallback, accepted)
	}
	defer transferHandle.Complete()

	// The ETag pins the object twice over: a resume state naming a different one
	// is discarded, and every range this attempt fetches has to come back
	// carrying it (see below).
	var etag string
	headResp, err := s3Client.HeadObject(ctx, objectKey)
	if err != nil {
		return fmt.Errorf("failed to get object metadata: %w", err)
	}
	if headResp.ETag != nil {
		etag = *headResp.ETag
	}

	return transfer.DownloadChunkedConcurrent(ctx, transfer.ChunkedConcurrentParams{
		RemotePath:       objectKey,
		LocalPath:        localPath,
		TotalSize:        totalSize,
		Concurrency:      transferHandle.GetThreads(),
		StorageType:      "S3Storage",
		ObjectETag:       etag,
		Retry:            s3Client.RetryWithBackoff,
		ProgressCallback: progressCallback,
		// GetObjectRangeOnce is the non-retrying variant, so the driver's
		// per-chunk retry is the only retry. Every range has to come back
		// carrying the ETag the HEAD above reported, so an object replaced
		// while this download is running aborts it instead of producing a file
		// stitched from two versions.
		Open: transfer.PinObjectVersion(noteAccepted(rangeReaderWithETag(s3Client, objectKey), accepted), etag),
	})
}
