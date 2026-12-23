package http

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math/rand"
	"net"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/rescale/rescale-int/internal/reporting"
)

// ErrorType represents different classes of errors for retry strategy
type ErrorType int

const (
	// ErrorTypeSuccess indicates operation succeeded
	ErrorTypeSuccess ErrorType = iota
	// ErrorTypeCredential indicates authentication/authorization failure (403, expired token)
	ErrorTypeCredential
	// ErrorTypeNetwork indicates network/connection issues (timeouts, connection refused, etc.)
	ErrorTypeNetwork
	// ErrorTypeRetryable indicates server errors that can be retried (500, 502, 503, throttling)
	ErrorTypeRetryable
	// ErrorTypeFatal indicates client errors that should not be retried (400, 404, invalid request)
	ErrorTypeFatal
)

// Config holds retry parameters for ExecuteWithRetry
type Config struct {
	// MaxRetries is how many times the operation may run, the first included
	MaxRetries int
	// InitialDelay is the base delay for exponential backoff
	InitialDelay time.Duration
	// MaxDelay is the maximum delay between retries
	MaxDelay time.Duration
	// MaxElapsed caps the wall-clock time one operation may spend retrying,
	// counted from its first failure so that an attempt that broke after a long
	// transfer still gets its retry. A first attempt that ran out of time counts
	// against it. Checked before each wait: if the wait would carry the retrying
	// past the cap, the retry loop gives up and returns the failure instead of
	// sleeping. Zero means no cap (MaxRetries alone decides).
	MaxElapsed time.Duration
	// CredentialRefresh is an optional function to refresh credentials before each attempt
	CredentialRefresh func(context.Context) error
	// OnRetry is an optional callback invoked before each retry attempt.
	// nextDelay is how long the loop is about to wait before retrying.
	OnRetry func(attempt int, err error, errorType ErrorType, nextDelay time.Duration)
}

// CredentialRetryPause is the wait before a refused request is sent again with
// fresh credentials. A variable only so that tests can shorten it.
var CredentialRetryPause = 1 * time.Second

// ClassifyError determines the error type for retry strategy
// This error classification is based on extensive testing with S3/Azure uploads and downloads
func ClassifyError(err error) ErrorType {
	if err == nil {
		return ErrorTypeSuccess
	}

	// Type-based checks for common error types (more robust than string matching).
	// User cancellation should NOT be retried (avoids wasted backoff delay).
	if errors.Is(err, context.Canceled) {
		return ErrorTypeFatal
	}
	// Timeouts ARE retryable
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrorTypeNetwork
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return ErrorTypeNetwork
	}
	// DNS resolution errors — type-based check (preferred over string matching).
	// Catches all DNS errors regardless of message format: "no such host",
	// "server misbehaving", temporary failures, etc.
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return ErrorTypeNetwork
	}
	if driveTimedOut(err) {
		return ErrorTypeNetwork
	}
	// A local file or folder that refuses a read or write refuses it again on a
	// retry, and its message holds a path, where "geoffrey" is no EOF and
	// "timeout_study" no timeout.
	var fileErr *fs.PathError
	if errors.As(err, &fileErr) {
		return ErrorTypeFatal
	}

	errStr := strings.ToLower(err.Error())
	status, _ := reporting.StatusOf(err) // the status err states, not digits in a path

	// Proxy authentication failures should not be retried (must check before generic network errors).
	if status == 407 ||
		strings.Contains(errStr, "proxy authentication required") ||
		strings.Contains(errStr, "proxyauthenticationrequired") {
		return ErrorTypeFatal
	}

	// Credential-related errors - need token/credential refresh
	// Includes both AWS (expired token) and Azure (authentication failed, invalid SAS) errors
	if strings.Contains(errStr, "expired") ||
		strings.Contains(errStr, "invalid token") ||
		strings.Contains(errStr, "expiredtoken") ||
		status == 403 ||
		strings.Contains(errStr, "unauthorized") ||
		strings.Contains(errStr, "authentication failed") ||
		strings.Contains(errStr, "authenticationfailed") ||
		strings.Contains(errStr, "invalid sas") ||
		strings.Contains(errStr, "sas token") ||
		strings.Contains(errStr, "signature not valid") ||
		strings.Contains(errStr, "authorization failure") {
		return ErrorTypeCredential
	}

	// Network errors - retryable with backoff.
	// Includes proxy/connection errors that occur mid-transfer and DNS resolution
	// error string fallbacks for SDK-wrapped errors where errors.As won't unwrap
	// to *net.DNSError.
	if strings.Contains(errStr, "tls handshake timeout") ||
		strings.Contains(errStr, "connection reset") ||
		strings.Contains(errStr, "i/o timeout") ||
		strings.Contains(errStr, "eof") ||
		strings.Contains(errStr, "connection refused") ||
		strings.Contains(errStr, "broken pipe") ||
		strings.Contains(errStr, "timeout") ||
		strings.Contains(errStr, "use of closed network connection") ||
		strings.Contains(errStr, "server closed idle connection") ||
		strings.Contains(errStr, "proxyconnect tcp") ||
		strings.Contains(errStr, "stream error") ||
		strings.Contains(errStr, "http2: server sent goaway") ||
		strings.Contains(errStr, "no such host") ||
		strings.Contains(errStr, "temporary failure in name resolution") ||
		strings.Contains(errStr, "server misbehaving") ||
		strings.Contains(errStr, "nodename nor servname provided") {
		return ErrorTypeNetwork
	}

	// AWS/Azure retryable errors - server issues, rate limiting
	// Includes both AWS (RequestTimeout, InternalError) and Azure (ServerBusy, OperationTimeout) errors
	if strings.Contains(errStr, "requesttimeout") ||
		strings.Contains(errStr, "internalerror") ||
		strings.Contains(errStr, "serviceunavailable") ||
		strings.Contains(errStr, "slowdown") ||
		strings.Contains(errStr, "throttl") ||
		status == 429 || status == 500 || status == 502 || status == 503 || status == 504 ||
		strings.Contains(errStr, "server busy") ||
		strings.Contains(errStr, "serverbusy") ||
		strings.Contains(errStr, "operationtimeout") ||
		strings.Contains(errStr, "operation timeout") ||
		strings.Contains(errStr, "service unavailable") {
		return ErrorTypeRetryable
	}

	// Client errors (bad request, not found) and unknown errors - don't retry,
	// to avoid infinite retries on unexpected errors
	return ErrorTypeFatal
}

// onWindows is a variable so that a test can stand in for Windows.
var onWindows = runtime.GOOS == "windows"

// driveTimedOut reports whether Windows gave up on a network drive that did not
// answer in time: ERROR_SEM_TIMEOUT or ERROR_TIMEOUT. Go counts neither as a
// timeout, as it does ETIMEDOUT, by which macOS and Linux say the same.
func driveTimedOut(err error) bool {
	return onWindows && (errors.Is(err, syscall.Errno(121)) || errors.Is(err, syscall.Errno(1460)))
}

// CalculateBackoff returns exponential backoff duration with full jitter
// Full jitter prevents thundering herd problem when many clients retry simultaneously
//
// Formula: random(0, min(maxDelay, initialDelay * 2^attempt))
func CalculateBackoff(attempt int, initialDelay, maxDelay time.Duration) time.Duration {
	if attempt <= 0 {
		return 0
	}

	// Exponential: 2^attempt * initialDelay
	base := time.Duration(1<<uint(attempt)) * initialDelay

	// Cap at maxDelay
	if base > maxDelay {
		base = maxDelay
	}

	// Full jitter: random value between 0 and base
	// This spreads out retry attempts to avoid synchronized retries
	return time.Duration(rand.Int63n(int64(base)))
}

// ExecuteWithRetry runs an operation with intelligent retry logic
//
// Retry strategy:
//   - Credential errors: Refresh credentials and retry after CredentialRetryPause
//   - Network/Retryable errors: Exponential backoff with full jitter
//   - Fatal errors: Return immediately without retry
//   - Context cancellation: Return immediately
//
// The function will make up to config.MaxRetries attempts. If all attempts fail,
// it returns an error wrapping the last failure.
func ExecuteWithRetry(ctx context.Context, config Config, operation func() error) error {
	var lastErr error
	budgetStart := time.Now()

	// budgetExceeded reports whether waiting for `wait` would push the retrying
	// past MaxElapsed. Keeping the check on the sleep (rather than on the
	// attempt count) is what bounds the time spent retrying; an attempt already
	// in flight runs to its own end.
	budgetExceeded := func(wait time.Duration) (time.Duration, bool) {
		elapsed := time.Since(budgetStart)
		if config.MaxElapsed <= 0 {
			return elapsed, false
		}
		return elapsed, elapsed+wait > config.MaxElapsed
	}

	for attempt := 0; attempt < config.MaxRetries; attempt++ {
		// Check context cancellation before each attempt
		if ctx.Err() != nil {
			return ctx.Err()
		}

		// Refresh credentials before each attempt (if provided)
		if config.CredentialRefresh != nil {
			if err := config.CredentialRefresh(ctx); err != nil {
				return fmt.Errorf("credential refresh failed: %w", err)
			}
		}

		// Execute the operation
		err := operation()
		if err == nil {
			// Log success after retries (helps diagnose intermittent issues)
			if attempt > 0 {
				log.Printf("Operation succeeded after %d retry(s)", attempt)
			}
			return nil // Success!
		}

		lastErr = err
		// A first attempt that ran out of time was stalled, not transferring:
		// the time it spent stays spent.
		if attempt == 0 && !errors.Is(err, context.DeadlineExceeded) {
			budgetStart = time.Now()
		}

		// Classify the error to determine retry strategy
		errType := ClassifyError(err)

		switch errType {
		case ErrorTypeSuccess:
			return nil

		case ErrorTypeFatal:
			// Don't retry fatal errors (bad request, not found, etc.)
			return err

		case ErrorTypeCredential:
			// Credential errors - a brief pause, then the next attempt refreshes them
			if attempt < config.MaxRetries-1 {
				credentialRetryPause := CredentialRetryPause
				// Budget first, then announce: telling the user we are "waiting 1s"
				// for a retry that is about to be abandoned is worse than silence.
				if elapsed, over := budgetExceeded(credentialRetryPause); over {
					return fmt.Errorf("retries exhausted after %v (limit %v, %d attempt(s)): %w",
						elapsed.Round(time.Millisecond), config.MaxElapsed, attempt+1, err)
				}
				if config.OnRetry != nil {
					config.OnRetry(attempt+1, err, errType, credentialRetryPause)
				}
				// Brief pause before credential refresh, context-aware
				select {
				case <-time.After(credentialRetryPause):
				case <-ctx.Done():
					return fmt.Errorf("context cancelled during credential retry: %w", ctx.Err())
				}
				continue
			}
			// Says what happened, not why: a changed signature or a denied or
			// archived object is refused the same way as a stale credential.
			return fmt.Errorf("refused after %d attempts with fresh credentials: %w", config.MaxRetries, err)

		case ErrorTypeNetwork, ErrorTypeRetryable:
			// Network or server errors - use exponential backoff
			if attempt < config.MaxRetries-1 {
				backoff := CalculateBackoff(attempt, config.InitialDelay, config.MaxDelay)
				// Budget first, then announce. Give up rather than keep an
				// unreachable endpoint spinning for minutes with nothing to show
				// for it — and do not announce a wait we are not going to do, or
				// count a retry that never happens against the file's retry label.
				if elapsed, over := budgetExceeded(backoff); over {
					return fmt.Errorf("retries exhausted after %v (limit %v, %d attempt(s)): %w",
						elapsed.Round(time.Millisecond), config.MaxElapsed, attempt+1, err)
				}
				if config.OnRetry != nil {
					config.OnRetry(attempt+1, err, errType, backoff)
				}
				// Check if remaining deadline is sufficient for the backoff sleep
				if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < backoff {
					return fmt.Errorf("insufficient time for retry (need %v, have %v): %w", backoff, time.Until(deadline), err)
				}
				// Context-aware sleep: returns immediately if context is cancelled
				select {
				case <-time.After(backoff):
				case <-ctx.Done():
					return fmt.Errorf("context cancelled during retry backoff: %w", ctx.Err())
				}
				continue
			}
		}
	}

	return fmt.Errorf("operation failed after %d attempts: %w", config.MaxRetries, lastErr)
}

// ErrorTypeName returns the name retry notices give an ErrorType: what
// happened, not a diagnosis.
func ErrorTypeName(errType ErrorType) string {
	switch errType {
	case ErrorTypeSuccess:
		return "success"
	case ErrorTypeCredential:
		return "refused"
	case ErrorTypeNetwork:
		return "network"
	case ErrorTypeRetryable:
		return "retryable"
	case ErrorTypeFatal:
		return "fatal"
	default:
		return "unknown"
	}
}
