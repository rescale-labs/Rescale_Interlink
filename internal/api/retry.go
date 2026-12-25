package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	nethttp "net/http"
	"net/http/httptrace"
	neturl "net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hashicorp/go-retryablehttp"
	"github.com/rescale/rescale-int/internal/ratelimit"
	"github.com/rescale/rescale-int/internal/reporting"
)

// retryNoticeMinWait is the shortest retry backoff that gets its own notice.
// Below it the pause is too short for a user to wonder about; at or above it,
// someone is watching a command sit there and needs to be told why.
const retryNoticeMinWait = 5 * time.Second

// retryDrainLimit caps how much of an abandoned response body is read back so
// the connection can be reused. Matches go-retryablehttp's own limit.
const retryDrainLimit = 4 << 10

// retryBodyExcerptLimit caps how much of a failing response body is quoted back
// in a spent-budget error. Long enough for a Rescale API error payload, short
// enough not to bury the message it is attached to.
const retryBodyExcerptLimit = 200

// retryLogger implements the retryablehttp.LeveledLogger interface.
//
// go-retryablehttp announces every retry through Debug("retrying request"),
// which is the only signal that a call is stalling instead of failing. Those go
// to the user through the rate limit notice hook — not the standard logger,
// which the CLI discards at default verbosity. The remaining levels stay behind
// RESCALE_DEBUG; the library never calls Warn at all.
type retryLogger struct {
	policy *retryPolicy
}

func (l *retryLogger) Error(msg string, keysAndValues ...interface{}) {
	// Context canceled errors are expected during shutdown, don't log them
	errStr := fmt.Sprintf("%v", keysAndValues)
	if strings.Contains(errStr, "context canceled") {
		return // Expected during shutdown, don't spam console
	}
	if os.Getenv("RESCALE_DEBUG") != "" {
		log.Printf("🔄 [RETRY ERROR] %s %v", msg, keysAndValues)
	}
}

func (l *retryLogger) Info(msg string, keysAndValues ...interface{}) {
	if os.Getenv("RESCALE_DEBUG") != "" {
		log.Printf("[RETRY INFO] %s %v", msg, keysAndValues)
	}
}

// Debug surfaces retry attempts. Every "retrying request" is attempt 2 or later
// by construction — go-retryablehttp only logs it once it has decided to retry.
func (l *retryLogger) Debug(msg string, keysAndValues ...interface{}) {
	if msg != "retrying request" || l.policy == nil {
		return
	}

	wait, _ := kvValue(keysAndValues, "timeout").(time.Duration)
	// A wait this long was already announced by retryPolicy.backoff, in more
	// detail than is available here.
	if wait >= retryNoticeMinWait {
		return
	}

	desc, _ := kvValue(keysAndValues, "request").(string)
	remaining, _ := kvValue(keysAndValues, "remaining").(int)
	l.policy.emit(fmt.Sprintf("Retrying %s in %s (%d attempt(s) left)",
		desc, wait.Round(time.Millisecond), remaining))
}

func (l *retryLogger) Warn(msg string, keysAndValues ...interface{}) {
	if os.Getenv("RESCALE_DEBUG") != "" {
		log.Printf("⚠️  [RETRY WARN] %s %v", msg, keysAndValues)
	}
}

// kvValue pulls one value out of go-retryablehttp's alternating key/value log
// arguments. Returns nil when the key is absent.
func kvValue(keysAndValues []interface{}, key string) interface{} {
	for i := 0; i+1 < len(keysAndValues); i += 2 {
		if k, ok := keysAndValues[i].(string); ok && k == key {
			return keysAndValues[i+1]
		}
	}
	return nil
}

// retryBudgetKey marks a context that carries the start time of one logical API
// call.
type retryBudgetKey struct{}

// withRetryBudget stamps ctx with the moment the HTTP work for one API call
// starts, so the retry policy can bound the wall-clock time spent retrying it.
// Stamp after any rate limiter wait: queuing for a token is not retrying.
func withRetryBudget(ctx context.Context) context.Context {
	return context.WithValue(ctx, retryBudgetKey{}, time.Now())
}

// nonIdempotentCreateKey marks a context whose request mints a new record on
// the platform.
type nonIdempotentCreateKey struct{}

// withNonIdempotentCreate marks ctx as belonging to a request that creates a
// record. Carried on the context rather than read off the request because
// go-retryablehttp reports a transport failure with a nil response, and the
// context is then the only part of the failed attempt the policy still has.
func withNonIdempotentCreate(ctx context.Context) context.Context {
	return context.WithValue(ctx, nonIdempotentCreateKey{}, true)
}

// isNonIdempotentCreate reports whether repeating this request could leave the
// platform holding two records where the caller asked for one.
func isNonIdempotentCreate(ctx context.Context) bool {
	marked, _ := ctx.Value(nonIdempotentCreateKey{}).(bool)
	return marked
}

// createsPlatformRecord reports whether a request mints a new file or job.
//
// Only the collection endpoints: POSTs further down those trees act on a record
// that already exists (a tag, a submission) and repeating one cannot mint a
// second.
func createsPlatformRecord(method, path string) bool {
	if method != nethttp.MethodPost {
		return false
	}
	switch strings.TrimSuffix(path, "/") {
	case "/api/v3/files", "/api/v3/jobs":
		return true
	}
	return false
}

// connectionRecordKey marks a context that records whether its API call was
// ever handed a connection.
type connectionRecordKey struct{}

// withConnectionRecord returns a context for one API call that keeps the record
// neverConnected reads.
func withConnectionRecord(ctx context.Context) context.Context {
	connected := new(atomic.Bool)
	return httptrace.WithClientTrace(
		context.WithValue(ctx, connectionRecordKey{}, connected),
		&httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }})
}

// neverConnected reports that no attempt of the call made with ctx, from
// withConnectionRecord, was handed a connection. The transport hands one over
// only when it can carry the request, after a proxy's tunnel and the TLS
// handshake, so such a call sent nothing, whatever its error says. It decides
// how a failed create is reported, not whether it is sent again.
func neverConnected(ctx context.Context) bool {
	connected, ok := ctx.Value(connectionRecordKey{}).(*atomic.Bool)
	return ok && !connected.Load()
}

// requestNeverLeft reports that a transport failure's error alone shows that it
// happened before the request could reach the platform, so nothing can have
// acted on it. It decides whether a create is sent again.
//
// A dial that never connected, a name that never resolved and a proxy that
// refused its credentials are the three cases that say so. Everything else — a
// timeout, a reset, a connection closed with no response — leaves it unknown
// whether the platform received the request and acted on it, which for a create
// means a retry can mint a duplicate.
func requestNeverLeft(err error) bool {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return true
	}
	return proxyRefusedCredentials(err)
}

// proxyRefusedCredentials reports that a proxy answered the CONNECT for an
// HTTPS request with 407. net/http reports that as an error holding nothing but
// the proxy's reason phrase, which some proxies follow with words of their own,
// so the phrase is matched at its start.
func proxyRefusedCredentials(err error) bool {
	var urlErr *neturl.Error
	return errors.As(err, &urlErr) &&
		strings.HasPrefix(strings.ToLower(urlErr.Err.Error()), "proxy authentication required")
}

// isAmbiguousDelivery reports a request that may have reached the platform and
// been acted on before the caller learned what it did.
//
// live is whether the caller's context was still alive when the request was
// handed over: a call that started on a dead context sent nothing. From there
// on it goes by the error, and only what requestNeverLeft accepts is proof that
// nothing was delivered; neverConnected knows of more such calls.
// A cancellation or deadline arriving mid-flight is
// not: it cannot be told from one that arrives after the platform already acted,
// so it is reported as possible delivery rather than a plain cancellation. That
// the caller can no longer reconcile is a separate question from whether there
// is anything to reconcile — the call site answers it.
func isAmbiguousDelivery(live bool, err error) bool {
	if err == nil || !live {
		return false
	}
	if errors.Is(err, errRecordUnconfirmed) {
		return true
	}
	// A response, however bad, means the platform answered and the caller knows
	// where it stands; only a transport failure is ambiguous.
	var urlErr *neturl.Error
	if !errors.As(err, &urlErr) {
		return false
	}
	return !requestNeverLeft(err)
}

// retryPolicy holds what go-retryablehttp's callbacks need: the shared limiter
// store, so every 429 teaches the rate limiter about itself, and the wall-clock
// budget that bounds how long one API call may spend retrying.
type retryPolicy struct {
	store   *ratelimit.LimiterStore
	baseURL string
	apiKey  string

	// maxElapsed bounds the total time one logical API call may spend retrying.
	// Zero disables the bound.
	maxElapsed time.Duration

	// notify replaces the process-level rate limit notice hook. Tests set it;
	// production leaves it nil so the hook is resolved when a notice is emitted,
	// which may be long after the client was built.
	notify func(level, message string)
}

// notifyUser sends a user-visible warning through the rate limit notice channel:
// the CLI's stderr sink, the GUI's Activity Logs, the daemon's log file and IPC
// buffer. Falls back to the standard logger only when no hook is registered —
// which at default CLI verbosity means the message is dropped.
func notifyUser(message string) {
	if fn := ratelimit.NotifyFunc(); fn != nil {
		fn("warn", message)
		return
	}
	log.Print(message)
}

// emit routes a notice through the policy's own hook when one is set (tests),
// otherwise through the process-level channel.
func (p *retryPolicy) emit(message string) {
	if p.notify != nil {
		p.notify("warn", message)
		return
	}
	notifyUser(message)
}

// limiterFor resolves the shared limiter that governs a request's scope.
func (p *retryPolicy) limiterFor(req *nethttp.Request) *ratelimit.RateLimiter {
	scope := p.store.Registry().ResolveScope(req.Method, req.URL.Path)
	return p.store.GetLimiter(p.baseURL, p.apiKey, scope)
}

// checkRetry decides whether an attempt gets retried.
//
// go-retryablehttp asks this after every attempt, including the one that
// succeeded, so the answer has to be classified before the retry budget is
// consulted. Applying the budget first turned a slow-but-successful call into a
// failure whose message carried the very result the caller had asked for, and
// buried a terminal 4xx behind a generic exhaustion error.
func (p *retryPolicy) checkRetry(ctx context.Context, resp *nethttp.Response, err error) (bool, error) {
	// Don't retry on context cancellation
	if ctx.Err() != nil {
		return false, ctx.Err()
	}

	// On 429, drain + cooldown through the coordinator hooks first, so the
	// limiter learns about every 429 rather than only those that exhaust
	// retries, and can block other processes' requests too. This runs even when
	// the budget below is already spent — the cooldown outlives this call.
	if err == nil && resp != nil && resp.StatusCode == nethttp.StatusTooManyRequests && resp.Request != nil {
		limiter := p.limiterFor(resp.Request)
		limiter.Drain()

		// Parse Retry-After per RFC 7231: delta-seconds or HTTP-date
		if retryAfter := resp.Header.Get("Retry-After"); retryAfter != "" {
			if seconds, parseErr := strconv.Atoi(retryAfter); parseErr == nil && seconds > 0 {
				limiter.SetCooldown(time.Duration(seconds) * time.Second)
			} else if t, parseErr := nethttp.ParseTime(retryAfter); parseErr == nil {
				if d := time.Until(t); d > 0 {
					limiter.SetCooldown(d)
				}
			}
		}
	}

	retry, classifyErr := p.classify(ctx, resp, err)

	// The budget bounds retrying and nothing else. An answer — a success, or a
	// refusal that was never going to be retried — is delivered however long it
	// took to arrive; only a decision to go round again can be refused.
	if retry {
		if budgetErr := p.budgetExceeded(ctx, resp, err); budgetErr != nil {
			return false, budgetErr
		}
	}
	return retry, classifyErr
}

// classify applies the retry rules for one attempt, with no regard for how long
// the call has been running.
//
// Never retries 4xx (not recoverable) except 429. Never retries 5xx on job
// creation or submission POSTs: those are not idempotent, so a retry could
// duplicate a job — the response is passed through instead so the caller can
// report the server's own error.
//
// Must never pair a retry with an error: checkRetry hands this error straight
// back, so a (true, err) would let a stale error outlive the retries it allowed.
// DefaultRetryPolicy holds to that; retryablehttp's ErrorPropagatedRetryPolicy
// does not, and cannot be swapped in here without gating its error too.
func (p *retryPolicy) classify(ctx context.Context, resp *nethttp.Response, err error) (bool, error) {
	// Retry transport/connection errors (all methods)
	if err != nil {
		// Except where the request may already have been delivered and the
		// platform may already have acted on it. There is no idempotency key to
		// make a second create harmless, and the caller keeps only the last
		// response's ID, so the earlier records would exist untracked. The
		// caller is handed the failure instead, to reconcile or report.
		if isNonIdempotentCreate(ctx) && !requestNeverLeft(err) {
			return false, nil
		}
		// Nor where a proxy refused its credentials: it refuses every retry alike.
		if proxyRefusedCredentials(err) {
			return false, nil
		}
		return retryablehttp.DefaultRetryPolicy(ctx, resp, err)
	}

	// Never retry 4xx (client errors) — not recoverable.
	// Return (false, nil) so the response flows through to the caller.
	if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 429 {
		return false, nil
	}
	// Job creation/submission POSTs: pass the 5xx through cleanly so CreateJob
	// can read the body and report the actual error.
	if resp.StatusCode >= 500 && resp.Request != nil {
		if resp.Request.Method == "POST" && (strings.Contains(resp.Request.URL.Path, "/api/v3/jobs/") ||
			strings.Contains(resp.Request.URL.Path, "/submit/")) {
			return false, nil
		}
	}
	// Fall back to default policy for everything else
	// (retries 5xx on GET, retries 429, etc.)
	return retryablehttp.DefaultRetryPolicy(ctx, resp, err)
}

// budgetExceeded reports that this call has spent its wall-clock retry budget,
// as an error describing what it was still failing on. Bounds the stall a user
// sees: an unreachable host or a stuck 500 otherwise burns all 11 attempts,
// silently, for minutes.
//
// The budget is only ever consulted between attempts, so it cannot interrupt one
// that is in flight: a single attempt that hangs for minutes overshoots the
// budget by however long it hangs. Even between attempts the check is on elapsed
// time alone, not elapsed plus the next backoff, adding up to one RetryWaitMax.
// This is a bound on retrying, not a deadline on the call — enforcing one of
// those is the HTTP client's timeout, not this.
func (p *retryPolicy) budgetExceeded(ctx context.Context, resp *nethttp.Response, err error) error {
	if p.maxElapsed <= 0 {
		return nil
	}
	start, ok := ctx.Value(retryBudgetKey{}).(time.Time)
	if !ok {
		return nil // Not stamped — no budget to enforce
	}
	elapsed := time.Since(start)
	if elapsed <= p.maxElapsed {
		return nil
	}

	cause := err
	if cause == nil {
		switch {
		case resp == nil:
			cause = errors.New("request failed")
		default:
			// The budget always fires before attempt exhaustion, so this is the
			// only path that reports a persistently failing endpoint. Carry the
			// server's own words: without them the caller sees a bare status and
			// has to go to the platform to find out what was wrong.
			if excerpt := bodyExcerpt(resp.Body); excerpt != "" {
				cause = fmt.Errorf("HTTP %d: %s", resp.StatusCode, excerpt)
			} else {
				cause = fmt.Errorf("HTTP %d", resp.StatusCode)
			}
		}
	}
	// Reports the budget and the elapsed time as two separate facts rather than
	// as a limit and an overrun: elapsed can exceed the budget by any margin
	// when one attempt runs long, and calling that a limit reads as a bug.
	return fmt.Errorf("retry budget (%v) spent after %v elapsed: %w",
		p.maxElapsed, elapsed.Round(time.Millisecond), cause)
}

// bodyExcerpt reads the head of a response body for use in an error message,
// collapsed to a single bounded line. Safe to call on a body that is about to be
// drained and closed by errorHandler; nothing else reads it on this path.
func bodyExcerpt(body io.ReadCloser) string {
	if body == nil {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(body, retryBodyExcerptLimit))
	if err != nil && len(data) == 0 {
		return ""
	}
	return strings.Join(strings.Fields(reporting.RedactSecrets(string(data))), " ")
}

// backoff resolves how long to sleep before the next attempt.
//
// DefaultBackoff returns Retry-After verbatim on 429/503 without applying
// RetryWaitMax, so a server asking for 1800s would sleep half an hour inside a
// single call, up to RetryMax times over. A coordinator cooldown seeded from the
// same header arrives here too. Both are clamped to max.
func (p *retryPolicy) backoff(min, max time.Duration, attemptNum int, resp *nethttp.Response) time.Duration {
	wait := retryablehttp.DefaultBackoff(min, max, attemptNum, resp)

	if resp != nil && resp.StatusCode == nethttp.StatusTooManyRequests && resp.Request != nil {
		if cooldown := p.limiterFor(resp.Request).CooldownRemaining(); cooldown > wait {
			wait = cooldown
		}
	}

	asked := wait
	if max > 0 && wait > max {
		wait = max
	}
	if wait >= retryNoticeMinWait {
		p.emit(longWaitMessage(wait, asked, resp))
	}
	return wait
}

// longWaitMessage explains a retry sleep long enough for a user to notice.
func longWaitMessage(wait, asked time.Duration, resp *nethttp.Response) string {
	target := "the Rescale API"
	status := ""
	if resp != nil {
		status = fmt.Sprintf(" (HTTP %d)", resp.StatusCode)
		if resp.Request != nil && resp.Request.URL != nil {
			target = resp.Request.Method + " " + resp.Request.URL.Path
		}
	}
	msg := fmt.Sprintf("Waiting %s before retrying %s%s", wait.Round(time.Second), target, status)
	if asked > wait {
		msg += fmt.Sprintf(" — server asked for %s, capped at %s", asked.Round(time.Second), wait)
	}
	return msg
}

// Retry bounds for every API client. RetryMax is attempts after the first, so
// 10 means 11 total.
const (
	apiRetryMax     = 10
	apiRetryWaitMin = 1 * time.Second
	apiRetryWaitMax = 30 * time.Second
)

// newRetryClient wires a retry policy onto a go-retryablehttp client. The bounds
// are parameters so tests can drive the same callbacks without sleeping through
// production backoff.
func newRetryClient(inner *nethttp.Client, policy *retryPolicy, retryMax int, waitMin, waitMax time.Duration) *retryablehttp.Client {
	rc := retryablehttp.NewClient()
	rc.HTTPClient = inner
	rc.RetryMax = retryMax
	rc.RetryWaitMin = waitMin
	rc.RetryWaitMax = waitMax
	rc.Logger = &retryLogger{policy: policy}
	rc.CheckRetry = policy.checkRetry
	rc.Backoff = policy.backoff
	rc.ErrorHandler = policy.errorHandler
	return rc
}

// errorHandler decides what the caller sees once the retry loop gives up.
//
// A non-nil error means there is no usable response, but there may still be a
// body: a context cancelled between the response arriving and checkRetry running
// leaves one behind, and net/http discards any response returned alongside an
// error without closing it. Drain it here rather than leak the connection. The
// server's explanation is not lost — budgetExceeded quotes it into the error.
//
// A nil error means the loop ran out of attempts rather than erroring, and the
// response goes back intact. With a retry budget configured that cannot happen:
// the budget always expires first, since ten backoffs total more than
// constants.RetryMaxElapsed. The branch is what makes an unbudgeted policy
// (maxElapsed == 0) behave sanely.
func (p *retryPolicy) errorHandler(resp *nethttp.Response, err error, _ int) (*nethttp.Response, error) {
	if err == nil {
		return resp, nil
	}
	if resp != nil && resp.Body != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, retryDrainLimit))
		resp.Body.Close()
	}
	return nil, err
}
