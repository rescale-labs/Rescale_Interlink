// Package s3 provides an S3 implementation of the CloudTransfer interface.
// This file contains the S3 client factory with auto-refreshing credentials.
//
// This file contains the core S3 client logic. The provider files use this
// directly for all S3 operations.
package s3

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log"
	nethttp "net/http"
	"net/http/httptrace"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscreds "github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cloud"
	"github.com/rescale/rescale-int/internal/cloud/credentials"
	cloudtransfer "github.com/rescale/rescale-int/internal/cloud/transfer"
	"github.com/rescale/rescale-int/internal/http"
	"github.com/rescale/rescale-int/internal/models"
)

// shouldUseFIPSEndpoint returns true if the platform URL is an ITAR/GovCloud
// deployment that requires FIPS 140-validated S3 endpoints.
func shouldUseFIPSEndpoint(platformURL string) bool {
	lower := strings.ToLower(platformURL)
	return strings.Contains(lower, "itar.rescale-gov.com") ||
		strings.Contains(lower, "itar.rescale.com")
}

// S3Client wraps the AWS S3 client with auto-refreshing credentials and connection pooling.
// This is the core S3 client used by all provider operations (streaming, pre-encrypt, download).
//
// Thread-safe: All operations are safe for concurrent use.
//
// Added fileInfo and apiClient fields for cross-bucket credential refresh.
// When fileInfo is set, EnsureFreshCredentials uses file-specific credentials instead
// of the global credential manager's default storage credentials.
type S3Client struct {
	client      *s3.Client
	storageInfo *models.StorageInfo
	credManager *credentials.Manager
	apiClient   *api.Client       // For file-specific credential refresh
	fileInfo    *models.CloudFile // For cross-bucket credential fetching (nil for uploads)
	httpClient  *nethttp.Client   // Shared HTTP client for connection reuse
	clientMu    sync.Mutex        // Protects client updates during credential refresh

	// appliedCreds is the credential the current client was built with, so a
	// rejection can name exactly which one the shared cache must forget.
	// Guarded by clientMu, like client itself.
	appliedCreds *models.S3Credentials

	// retryObserver reports retries to whoever started the transfer. Set at
	// construction and never mutated, so it is safe to read from the concurrent
	// part workers without a lock.
	retryObserver cloud.RetryObserver
}

// NewS3Client creates a new S3 client with auto-refreshing credentials.
//
// The client:
//   - Uses the global credential manager for auto-refresh (shared across operations)
//   - Maintains a connection pool via the shared HTTP client
//   - Is thread-safe for concurrent operations
//
// Parameters:
//   - storageInfo: S3 storage configuration (bucket, region, path base)
//   - apiClient: Rescale API client for credential refresh
//   - fileInfo: Optional file info for cross-storage downloads (nil for uploads)
//   - retryObserver: Where to report retries (zero value: stderr plus event bus)
func NewS3Client(storageInfo *models.StorageInfo, apiClient *api.Client, fileInfo *models.CloudFile, retryObserver cloud.RetryObserver) (*S3Client, error) {
	if storageInfo == nil {
		return nil, fmt.Errorf("storageInfo is required")
	}
	if apiClient == nil {
		return nil, fmt.Errorf("apiClient is required")
	}

	// Create shared optimized HTTP client with proxy support
	// IMPORTANT: Reuse this client across credential refreshes to maintain connection pool
	purCfg := apiClient.GetConfig()
	httpClient, err := http.CreateOptimizedClient(purCfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create HTTP client: %w", err)
	}

	// Create auto-refreshing credential provider
	// For uploads: fileInfo is nil, so uses user's default storage
	// For downloads: fileInfo may be provided for cross-storage access
	credProvider := credentials.NewRescaleCredentialProvider(apiClient, fileInfo)

	// Wrap with credentials cache for automatic refresh
	credCache := aws.NewCredentialsCache(credProvider, func(o *aws.CredentialsCacheOptions) {
		// Refresh 5 minutes before the 15-minute expiry Retrieve stamps
		o.ExpiryWindow = 5 * time.Minute
	})

	fips := shouldUseFIPSEndpoint(purCfg.APIBaseURL)
	if fips {
		log.Printf("[S3] FIPS endpoint enabled for ITAR platform: %s", purCfg.APIBaseURL)
	}
	client := newSDKClient(storageInfo.ConnectionSettings.Region, httpClient, credCache, fips)

	// Get the global credential manager
	credManager := credentials.GetManager(apiClient)

	return &S3Client{
		client:        client,
		storageInfo:   storageInfo,
		credManager:   credManager,
		apiClient:     apiClient, // Store for file-specific credential refresh
		fileInfo:      fileInfo,  // Store for cross-bucket downloads
		httpClient:    httpClient,
		retryObserver: retryObserver,
	}, nil
}

// newSDKClient builds the SDK client from what the platform supplied and nothing
// else. config.LoadDefaultConfig also reads the user's AWS environment and shared
// config files: AWS_CA_BUNDLE made every build fail, and AWS_ENDPOINT_URL sent
// the transfer to an endpoint other than the platform's bucket. The CRC32 checks
// it switched on by default are switched on here.
func newSDKClient(region string, httpClient *nethttp.Client, creds aws.CredentialsProvider, fips bool) *s3.Client {
	opts := s3.Options{Region: region, HTTPClient: httpClient, Credentials: creds,
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenSupported,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenSupported}
	if fips {
		opts.EndpointOptions.UseFIPSEndpoint = aws.FIPSEndpointStateEnabled
	}
	return s3.New(opts, DiagnoseSignatureMismatch)
}

// Client returns the underlying S3 client.
// Thread-safe: Returns the current client under mutex protection.
func (c *S3Client) Client() *s3.Client {
	c.clientMu.Lock()
	defer c.clientMu.Unlock()
	return c.client
}

// Bucket returns the S3 bucket name.
func (c *S3Client) Bucket() string {
	return c.storageInfo.ConnectionSettings.Container
}

// PathBase returns the path prefix for object keys.
func (c *S3Client) PathBase() string {
	return c.storageInfo.ConnectionSettings.PathBase
}

// EnsureFreshCredentials refreshes S3 credentials.
// Uses the credential manager's cache for BOTH user's default storage AND file-specific storage.
// This prevents redundant API calls during concurrent downloads from the same storage.
// Thread-safe and shares credentials across all concurrent operations.
// IMPORTANT: Reuses the existing HTTP client to maintain connection pool.
func (c *S3Client) EnsureFreshCredentials(ctx context.Context) error {
	var s3Creds *models.S3Credentials
	var err error

	// Use credential manager for all credential fetching (both default and file-specific)
	if c.fileInfo != nil {
		// Get cached credentials for the specific file's storage
		s3Creds, err = c.credManager.GetS3CredentialsForStorage(ctx, c.fileInfo)
		if err != nil {
			return fmt.Errorf("failed to get file-specific credentials: %w", err)
		}
	} else {
		// Get cached credentials for user's default storage
		s3Creds, err = c.credManager.GetS3Credentials(ctx)
		if err != nil {
			return fmt.Errorf("failed to get credentials: %w", err)
		}
	}

	if s3Creds == nil {
		return fmt.Errorf("received nil S3 credentials")
	}

	// Update S3 client with fresh credentials
	// Lock to prevent concurrent client updates
	c.clientMu.Lock()
	defer c.clientMu.Unlock()

	// IMPORTANT: Reuse existing HTTP client instead of creating new one
	// This preserves the connection pool and prevents TLS handshake overhead
	c.client = newSDKClient(c.storageInfo.ConnectionSettings.Region, c.httpClient,
		awscreds.NewStaticCredentialsProvider(s3Creds.AccessKeyID, s3Creds.SecretKey, s3Creds.SessionToken),
		c.apiClient != nil && shouldUseFIPSEndpoint(c.apiClient.GetConfig().APIBaseURL))
	c.appliedCreds = s3Creds

	return nil
}

// RetryWithBackoff executes a function with exponential backoff retry logic.
// Delegates to the shared implementation so both storage backends retry,
// refresh credentials, and report attempts identically.
//
// A rejected credential is dropped from the shared cache here. The refresh that
// runs before the next attempt reads through that cache, which serves the same
// credential for its whole ten-minute lifetime: without this, every retry of an
// authentication failure rebuilt the client around the credential that had just
// been rejected and the attempts ran out with no replacement ever fetched.
func (c *S3Client) RetryWithBackoff(ctx context.Context, operation string, fn func() error) error {
	return cloudtransfer.RetryWithBackoff(ctx, operation, c.retryObserver, c.EnsureFreshCredentials, func() error {
		// The credential this attempt is about to run on, read before it runs.
		// Another request can install a replacement while this one is in flight,
		// and invalidating whatever is current when the rejection finally
		// arrives would drop that healthy replacement instead of the credential
		// the backend actually refused.
		attemptCreds := c.currentCredentials()
		err := fn()
		if err != nil && http.ClassifyError(err) == http.ErrorTypeCredential {
			c.invalidateCredentials(attemptCreds)
		}
		return err
	})
}

// currentCredentials is the credential the client is built around right now.
func (c *S3Client) currentCredentials() *models.S3Credentials {
	c.clientMu.Lock()
	defer c.clientMu.Unlock()
	return c.appliedCreds
}

// invalidateCredentials asks the shared cache to forget one rejected credential.
// The manager matches on identity and drops it once, so a burst of rejected
// parts on one credential costs one replacement fetch — and a rejection that
// names a credential the cache has already replaced changes nothing.
func (c *S3Client) invalidateCredentials(rejected *models.S3Credentials) {
	if rejected == nil || c.credManager == nil {
		return
	}
	c.credManager.InvalidateS3Credentials(rejected)
}

// TraceContext adds HTTP connection tracing when DEBUG_HTTP=true.
// This is useful for debugging connection reuse and TLS handshake overhead.
func TraceContext(ctx context.Context, operation string) context.Context {
	if os.Getenv("DEBUG_HTTP") != "true" {
		return ctx
	}

	var handshakeStart time.Time
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			if info.Reused {
				log.Printf("[HTTP] %s: reused connection", operation)
			} else {
				log.Printf("[HTTP] %s: NEW connection", operation)
			}
		},
		TLSHandshakeStart: func() {
			handshakeStart = time.Now()
		},
		TLSHandshakeDone: func(_ tls.ConnectionState, _ error) {
			log.Printf("[HTTP] %s: TLS handshake took %v", operation, time.Since(handshakeStart))
		},
	})
}

// =============================================================================
// Download Operations
// =============================================================================

// HeadObject retrieves object metadata (size, etc.) from S3.
// Uses retry logic with credential refresh.
func (c *S3Client) HeadObject(ctx context.Context, objectKey string) (*s3.HeadObjectOutput, error) {
	var headResp *s3.HeadObjectOutput
	err := c.RetryWithBackoff(ctx, "HeadObject", func() error {
		resp, err := c.Client().HeadObject(ctx, &s3.HeadObjectInput{
			Bucket: aws.String(c.Bucket()),
			Key:    aws.String(objectKey),
		})
		headResp = resp
		return err
	})
	return headResp, err
}

// required returns *field, or an error naming it when the response left it
// unset. A proxy that strips response headers does that, and a nil dereference
// inside a transfer worker would take the whole process down with it.
func required[T any](field *T, name string) (T, error) {
	if field == nil {
		var zero T
		return zero, fmt.Errorf("the S3 response has no %s (a proxy may have removed it)", name)
	}
	return *field, nil
}

// GetObject downloads an entire object from S3 and hands its body to read.
// The request and the read are retried together, with credential refresh, so
// a body that breaks off part way is fetched again from its first byte.
func (c *S3Client) GetObject(ctx context.Context, objectKey string, read func(io.Reader) error) error {
	return c.RetryWithBackoff(ctx, "GetObject", func() error {
		resp, err := c.Client().GetObject(ctx, &s3.GetObjectInput{
			Bucket: aws.String(c.Bucket()),
			Key:    aws.String(objectKey),
		})
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		return read(resp.Body)
	})
}

// GetObjectRangeOnce downloads a range of bytes WITHOUT retry (for use in provider-level retry).
// This allows the provider to wrap the full request+read+close cycle in a single
// retry loop, so a mid-transfer failure retries the whole cycle.
//
// A non-empty ifMatch pins the request to that ETag, so a download made of many
// ranges fails outright if the object is replaced part way through instead of
// returning a file stitched from two versions. S3 answers a mismatch with 412,
// which the retry classifier treats as fatal.
// ifMatch is accepted but currently always passed empty by callers
// (intercepting proxies can turn a per-request If-Match into a spurious 412;
// issue #22).
func (c *S3Client) GetObjectRangeOnce(ctx context.Context, objectKey string, startByte, endByte int64, ifMatch string) (*s3.GetObjectOutput, error) {
	rangeHeader := fmt.Sprintf("bytes=%d-%d", startByte, endByte)
	input := &s3.GetObjectInput{
		Bucket: aws.String(c.Bucket()),
		Key:    aws.String(objectKey),
		Range:  aws.String(rangeHeader),
	}
	if ifMatch != "" {
		input.IfMatch = aws.String(ifMatch)
	}
	return c.Client().GetObject(ctx, input)
}
