package http

import (
	"context"
	"fmt"
	"io/fs"
	"net"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
)

// TestExecuteWithRetry_Success verifies basic success case returns nil on first attempt.
func TestExecuteWithRetry_Success(t *testing.T) {
	ctx := context.Background()
	cfg := Config{
		MaxRetries:   3,
		InitialDelay: 10 * time.Millisecond,
		MaxDelay:     100 * time.Millisecond,
	}

	calls := 0
	err := ExecuteWithRetry(ctx, cfg, func() error {
		calls++
		return nil
	})
	if err != nil {
		t.Fatalf("expected nil error, got: %v", err)
	}
	if calls != 1 {
		t.Errorf("expected 1 call, got %d", calls)
	}
}

// TestExecuteWithRetry_FatalError verifies no retry on fatal errors.
func TestExecuteWithRetry_FatalError(t *testing.T) {
	ctx := context.Background()
	cfg := Config{
		MaxRetries:   5,
		InitialDelay: 10 * time.Millisecond,
		MaxDelay:     100 * time.Millisecond,
	}

	calls := 0
	err := ExecuteWithRetry(ctx, cfg, func() error {
		calls++
		return fmt.Errorf("400 bad request")
	})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if calls != 1 {
		t.Errorf("expected 1 call (no retry on fatal), got %d", calls)
	}
}

// TestExecuteWithRetry_ContextCancelledDuringSleep verifies retry returns quickly when context cancelled.
func TestExecuteWithRetry_ContextCancelledDuringSleep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cfg := Config{
		MaxRetries:   5,
		InitialDelay: 5 * time.Second, // Long backoff to ensure we'd be sleeping
		MaxDelay:     30 * time.Second,
	}

	calls := 0
	start := time.Now()

	// Cancel context after a short delay (while retry is sleeping)
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	err := ExecuteWithRetry(ctx, cfg, func() error {
		calls++
		return fmt.Errorf("connection reset") // Network error, triggers backoff
	})

	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected error, got nil")
	}

	// Should return quickly (within ~200ms), not wait for full backoff
	if elapsed > 1*time.Second {
		t.Errorf("expected quick return after context cancel, but took %v", elapsed)
	}

	// Should have attempted at least once
	if calls < 1 {
		t.Errorf("expected at least 1 call, got %d", calls)
	}
}

// TestClassifyError verifies all error classification paths including DNS errors.
func TestClassifyError(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected ErrorType
	}{
		// DNS errors — type-based
		{"dns type-based", &net.DNSError{Err: "no such host", Name: "example.com"}, ErrorTypeNetwork},
		{"dns temporary", &net.DNSError{Err: "server misbehaving", Name: "api.rescale.com", IsTemporary: true}, ErrorTypeNetwork},

		// DNS errors — string fallbacks (SDK-wrapped)
		{"dns no such host string", fmt.Errorf("dial tcp: lookup example-bucket.s3.us-east-1.amazonaws.com: no such host"), ErrorTypeNetwork},
		{"dns temporary failure string", fmt.Errorf("temporary failure in name resolution"), ErrorTypeNetwork},
		{"dns server misbehaving string", fmt.Errorf("lookup api.rescale.com: server misbehaving"), ErrorTypeNetwork},
		{"dns nodename macOS string", fmt.Errorf("nodename nor servname provided, or not known"), ErrorTypeNetwork},

		// Existing network errors
		{"connection reset", fmt.Errorf("connection reset by peer"), ErrorTypeNetwork},
		{"timeout", fmt.Errorf("i/o timeout"), ErrorTypeNetwork},
		{"eof", fmt.Errorf("unexpected eof"), ErrorTypeNetwork},
		{"connection refused", fmt.Errorf("connection refused"), ErrorTypeNetwork},
		{"broken pipe", fmt.Errorf("broken pipe"), ErrorTypeNetwork},
		{"tls handshake timeout", fmt.Errorf("tls handshake timeout"), ErrorTypeNetwork},
		{"context deadline", context.DeadlineExceeded, ErrorTypeNetwork},
		{"net.Error timeout", &net.OpError{Err: &timeoutErr{}}, ErrorTypeNetwork},

		// Credential errors
		{"403 forbidden", fmt.Errorf("403 forbidden"), ErrorTypeCredential},
		{"expired token", fmt.Errorf("token expired"), ErrorTypeCredential},

		// Retryable errors
		{"500 server error", fmt.Errorf("500 internal server error"), ErrorTypeRetryable},
		{"503 unavailable", fmt.Errorf("503 service unavailable"), ErrorTypeRetryable},
		{"throttling", fmt.Errorf("request throttled"), ErrorTypeRetryable},

		// Fatal errors
		{"400 bad request", fmt.Errorf("400 bad request"), ErrorTypeFatal},
		{"context canceled", context.Canceled, ErrorTypeFatal},
		{"proxy 407", fmt.Errorf("407 proxy authentication required"), ErrorTypeFatal},
		{"unknown error", fmt.Errorf("something completely unexpected"), ErrorTypeFatal},

		// A status is the one an error states, never digits in a path or URL.
		{"API 503", fmt.Errorf("register file failed: status 503: busy"), ErrorTypeRetryable},
		{"Azure 503 under Run_403/", fmt.Errorf("failed to stage block 0 of /sweep/Run_403/in.dat: %w",
			&azcore.ResponseError{StatusCode: 503, ErrorCode: "ServerBusy"}), ErrorTypeRetryable},
		{"Azure 404 under Run_503/", fmt.Errorf("failed to get properties of /sweep/Run_503/in.dat: %w",
			&azcore.ResponseError{StatusCode: 404, ErrorCode: "BlobNotFound"}), ErrorTypeFatal},
		{"local error under Run_503/", fmt.Errorf("open /sweep/Run_503/in.dat: permission denied"), ErrorTypeFatal},
		{"local error under case_403/", fmt.Errorf("read /sweep/case_403/in.dat: input/output error"), ErrorTypeFatal},

		// A local file's error is told by its type, never by the words of its path.
		{"local error under geoffrey/", fmt.Errorf("failed to create file: %w",
			&fs.PathError{Op: "open", Path: "/sweep/geoffrey/in.dat", Err: syscall.EACCES}), ErrorTypeFatal},
		{"local error under timeout_study/", fmt.Errorf("failed to write file: %w",
			&fs.PathError{Op: "write", Path: "/sweep/timeout_study/in.dat", Err: syscall.ENOSPC}), ErrorTypeFatal},
		{"local error under expired/", &fs.PathError{Op: "open", Path: "/sweep/expired/in.dat", Err: syscall.ENOENT}, ErrorTypeFatal},
		{"network drive that timed out", &fs.PathError{Op: "read", Path: "/mnt/nfs/in.dat", Err: syscall.ETIMEDOUT}, ErrorTypeNetwork},

		// nil
		{"nil error", nil, ErrorTypeSuccess},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ClassifyError(tt.err)
			if got != tt.expected {
				t.Errorf("ClassifyError(%v) = %v (%s), want %v (%s)",
					tt.err, got, ErrorTypeName(got), tt.expected, ErrorTypeName(tt.expected))
			}
		})
	}
}

// A network drive that stalls on Windows is tried again, told by the error
// number in any language. Elsewhere the same numbers are other errors.
func TestClassifyErrorOfAStalledWindowsDrive(t *testing.T) {
	defer func(was bool) { onWindows = was }(onWindows)
	for _, errno := range []syscall.Errno{121, 1460} {
		err := fmt.Errorf("failed to write file: %w", &fs.PathError{Op: "write", Path: `\\server\share\out.dat`, Err: errno})
		for windows, want := range map[bool]ErrorType{true: ErrorTypeNetwork, false: ErrorTypeFatal} {
			onWindows = windows
			if got := ClassifyError(err); got != want {
				t.Errorf("error %d, on Windows %v: classified %s, want %s", uint(errno), windows, ErrorTypeName(got), ErrorTypeName(want))
			}
		}
	}
}

// timeoutErr implements net.Error with Timeout() = true for testing.
type timeoutErr struct{}

func (e *timeoutErr) Error() string   { return "i/o timeout" }
func (e *timeoutErr) Timeout() bool   { return true }
func (e *timeoutErr) Temporary() bool { return true }

// TestExecuteWithRetry_DNSError verifies DNS errors re-enter the retry flow.
func TestExecuteWithRetry_DNSError(t *testing.T) {
	ctx := context.Background()
	cfg := Config{
		MaxRetries:   5,
		InitialDelay: 10 * time.Millisecond,
		MaxDelay:     100 * time.Millisecond,
	}

	calls := 0
	err := ExecuteWithRetry(ctx, cfg, func() error {
		calls++
		if calls == 1 {
			return &net.DNSError{Err: "no such host", Name: "example-bucket.s3.us-east-1.amazonaws.com"}
		}
		return nil // Success on second attempt
	})

	if err != nil {
		t.Fatalf("expected nil error after DNS retry, got: %v", err)
	}
	if calls != 2 {
		t.Errorf("expected 2 calls (initial + 1 retry), got %d", calls)
	}
}

// TestExecuteWithRetry_DNSErrorString verifies string-wrapped DNS errors also retry.
func TestExecuteWithRetry_DNSErrorString(t *testing.T) {
	ctx := context.Background()
	cfg := Config{
		MaxRetries:   5,
		InitialDelay: 10 * time.Millisecond,
		MaxDelay:     100 * time.Millisecond,
	}

	calls := 0
	err := ExecuteWithRetry(ctx, cfg, func() error {
		calls++
		if calls == 1 {
			return fmt.Errorf("dial tcp: lookup api.rescale.com: no such host")
		}
		return nil
	})

	if err != nil {
		t.Fatalf("expected nil error after DNS string retry, got: %v", err)
	}
	if calls != 2 {
		t.Errorf("expected 2 calls (initial + 1 retry), got %d", calls)
	}
}

// TestExecuteWithRetry_InsufficientDeadline verifies early exit when deadline < backoff.
func TestExecuteWithRetry_InsufficientDeadline(t *testing.T) {
	// Set a deadline that's shorter than any reasonable backoff
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	cfg := Config{
		MaxRetries:   5,
		InitialDelay: 5 * time.Second, // Backoff will exceed deadline
		MaxDelay:     30 * time.Second,
	}

	calls := 0
	start := time.Now()

	err := ExecuteWithRetry(ctx, cfg, func() error {
		calls++
		return fmt.Errorf("timeout") // Network error, triggers backoff
	})

	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected error, got nil")
	}

	// Should return quickly, not wait for full backoff
	if elapsed > 1*time.Second {
		t.Errorf("expected quick return due to insufficient deadline, but took %v", elapsed)
	}

	// Should have attempted at least once
	if calls < 1 {
		t.Errorf("expected at least 1 call, got %d", calls)
	}
}

// TestExecuteWithRetry_MaxElapsed verifies the wall-clock retry budget. Without
// it, ten attempts against an unreachable endpoint spend over a minute in
// backoff with nothing on screen, which is what made uploads look like a hang.
func TestExecuteWithRetry_MaxElapsed(t *testing.T) {
	tests := []struct {
		name         string
		maxElapsed   time.Duration
		initialDelay time.Duration
		maxRetries   int
		perCall      time.Duration
		wantCallsMax int
		wantExhaust  bool
	}{
		{
			name:         "budget stops the loop early",
			maxElapsed:   100 * time.Millisecond,
			initialDelay: 40 * time.Millisecond,
			maxRetries:   10,
			wantCallsMax: 9, // fewer than MaxRetries: the budget, not the count, ends it
			wantExhaust:  true,
		},
		{
			name:         "slow attempts consume the budget too",
			maxElapsed:   120 * time.Millisecond,
			initialDelay: time.Millisecond,
			maxRetries:   10,
			perCall:      50 * time.Millisecond,
			wantCallsMax: 4,
			wantExhaust:  true,
		},
		{
			name:         "generous budget lets MaxRetries decide",
			maxElapsed:   30 * time.Second,
			initialDelay: time.Millisecond,
			maxRetries:   4,
			wantCallsMax: 4,
			wantExhaust:  false,
		},
		{
			name:         "zero budget means no cap",
			maxElapsed:   0,
			initialDelay: time.Millisecond,
			maxRetries:   4,
			wantCallsMax: 4,
			wantExhaust:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{
				MaxRetries:   tt.maxRetries,
				InitialDelay: tt.initialDelay,
				MaxDelay:     tt.initialDelay * 8,
				MaxElapsed:   tt.maxElapsed,
			}

			calls := 0
			start := time.Now()
			err := ExecuteWithRetry(context.Background(), cfg, func() error {
				calls++
				if tt.perCall > 0 {
					time.Sleep(tt.perCall)
				}
				return fmt.Errorf("503 service unavailable")
			})
			elapsed := time.Since(start)

			if err == nil {
				t.Fatal("expected an error from a permanently failing operation")
			}
			exhausted := strings.Contains(err.Error(), "retries exhausted after")
			if exhausted != tt.wantExhaust {
				t.Errorf("error %q: exhausted=%v, want %v", err, exhausted, tt.wantExhaust)
			}
			if calls > tt.wantCallsMax {
				t.Errorf("made %d attempts, want at most %d", calls, tt.wantCallsMax)
			}
			if calls == 0 {
				t.Error("operation was never attempted")
			}
			// The budget starts at the first failure and bounds the sleeping, so a
			// capped run overshoots it by at most the first attempt and the last.
			if tt.wantExhaust && elapsed > tt.maxElapsed+tt.initialDelay*8+2*tt.perCall+time.Second {
				t.Errorf("took %v, well past the %v budget", elapsed, tt.maxElapsed)
			}
		})
	}
}

// TestExecuteWithRetry_BudgetStartsAtFirstFailure: one attempt of a ranged read
// is the whole range, so on a slow link a single attempt can outlast the budget
// and then break. That attempt's own transfer time is not retrying and must not
// use the budget up, unless the attempt ran out of time: then it was stalled.
// Each long attempt runs three times the budget.
func TestExecuteWithRetry_BudgetStartsAtFirstFailure(t *testing.T) {
	const budget = 50 * time.Millisecond
	cfg := Config{MaxRetries: 10, InitialDelay: time.Millisecond, MaxDelay: 8 * time.Millisecond, MaxElapsed: budget}

	t.Run("a long first attempt that fails is retried", func(t *testing.T) {
		calls := 0
		err := ExecuteWithRetry(context.Background(), cfg, func() error {
			calls++
			if calls > 1 {
				return nil
			}
			time.Sleep(3 * budget)
			return fmt.Errorf("connection reset by peer")
		})
		if err != nil || calls != 2 {
			t.Fatalf("got %v after %d attempt(s), want the retry's success after 2", err, calls)
		}
	})

	t.Run("two long failures end the operation", func(t *testing.T) {
		calls := 0
		err := ExecuteWithRetry(context.Background(), cfg, func() error {
			calls++
			time.Sleep(3 * budget)
			return fmt.Errorf("connection reset by peer")
		})
		if calls != 2 || err == nil || !strings.Contains(err.Error(), "retries exhausted after") {
			t.Fatalf("got %v after %d attempt(s), want retries exhausted after 2", err, calls)
		}
	})

	t.Run("a first attempt that ran out of time is not retried", func(t *testing.T) {
		calls := 0
		err := ExecuteWithRetry(context.Background(), cfg, func() error {
			calls++
			time.Sleep(3 * budget)
			return fmt.Errorf("reading body: %w", context.DeadlineExceeded)
		})
		if calls != 1 || err == nil || !strings.Contains(err.Error(), "retries exhausted after") {
			t.Fatalf("got %v after %d attempt(s), want retries exhausted after 1", err, calls)
		}
	})
}

// TestExecuteWithRetry_OnRetryReportsDelay verifies OnRetry receives the wait it
// is about to perform, which is what the user-facing notice reports.
func TestExecuteWithRetry_OnRetryReportsDelay(t *testing.T) {
	type call struct {
		attempt   int
		errType   ErrorType
		nextDelay time.Duration
	}
	var calls []call

	cfg := Config{
		MaxRetries:   3,
		InitialDelay: time.Millisecond,
		MaxDelay:     5 * time.Millisecond,
		OnRetry: func(attempt int, err error, errType ErrorType, nextDelay time.Duration) {
			calls = append(calls, call{attempt, errType, nextDelay})
		},
	}

	err := ExecuteWithRetry(context.Background(), cfg, func() error {
		return fmt.Errorf("503 service unavailable")
	})
	if err == nil {
		t.Fatal("expected an error")
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 retry notifications for 3 attempts, got %d", len(calls))
	}
	for i, c := range calls {
		if c.attempt != i+1 {
			t.Errorf("call %d: attempt = %d, want %d", i, c.attempt, i+1)
		}
		if c.errType != ErrorTypeRetryable {
			t.Errorf("call %d: errType = %v, want retryable", i, c.errType)
		}
		if c.nextDelay < 0 || c.nextDelay > cfg.MaxDelay {
			t.Errorf("call %d: nextDelay = %v, want within [0, %v]", i, c.nextDelay, cfg.MaxDelay)
		}
	}
}

// A 403 is retried on fresh credentials whatever refused it, and a changed
// signature or a denied object is no credential error: the final error and the
// cause each retry notice names say what happened instead.
func TestExecuteWithRetry_RefusalSaysWhatHappened(t *testing.T) {
	denied := &azcore.ResponseError{StatusCode: 403, ErrorCode: "AuthorizationPermissionMismatch"}
	err := ExecuteWithRetry(context.Background(), Config{MaxRetries: 1}, func() error { return denied })
	if got, want := fmt.Sprint(err), "refused after 1 attempts with fresh credentials: "+denied.Error(); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := ErrorTypeName(ClassifyError(denied)); got != "refused" {
		t.Errorf("retry notices name the cause %q, want refused", got)
	}
}

// TestExecuteWithRetry_NoNoticeForAbandonedRetry pins the ordering: the budget is
// checked before OnRetry fires, so the loop never announces "waiting 12.8s" for a
// retry it is about to abandon (and never bumps a progress bar's retry count for
// an attempt that does not happen).
func TestExecuteWithRetry_NoNoticeForAbandonedRetry(t *testing.T) {
	var notices []time.Duration
	cfg := Config{
		MaxRetries:   10,
		InitialDelay: 30 * time.Millisecond,
		MaxDelay:     240 * time.Millisecond,
		MaxElapsed:   60 * time.Millisecond,
		OnRetry: func(attempt int, err error, errType ErrorType, nextDelay time.Duration) {
			notices = append(notices, nextDelay)
		},
	}

	calls := 0
	err := ExecuteWithRetry(context.Background(), cfg, func() error {
		calls++
		return fmt.Errorf("503 service unavailable")
	})

	if err == nil || !strings.Contains(err.Error(), "retries exhausted after") {
		t.Fatalf("expected the budget to end the loop, got %v", err)
	}
	// Every notice precedes a real sleep, and the abandoned attempt gets none:
	// one notice per retry actually taken, i.e. one fewer than the attempts made.
	if len(notices) != calls-1 {
		t.Errorf("%d notices for %d attempts — want %d (no notice for the abandoned retry)",
			len(notices), calls, calls-1)
	}
}
