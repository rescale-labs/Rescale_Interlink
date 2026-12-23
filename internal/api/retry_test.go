package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/ratelimit"
)

// --- Retry policy: backoff clamping, retry budget, notices, body handling ---

// newRetryTestPolicy builds a policy with an isolated limiter store and a
// notice recorder.
func newRetryTestPolicy(t *testing.T, maxElapsed time.Duration) (*retryPolicy, func() []string) {
	t.Helper()

	var mu sync.Mutex
	var notices []string
	policy := &retryPolicy{
		store:      ratelimit.NewTestStore(),
		baseURL:    "https://platform.rescale.com",
		apiKey:     "test-key",
		maxElapsed: maxElapsed,
		notify: func(_, message string) {
			mu.Lock()
			defer mu.Unlock()
			notices = append(notices, message)
		},
	}
	return policy, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), notices...)
	}
}

// retryTestResponse fabricates a response carrying the request that produced it,
// which is what the backoff and retry callbacks read.
func retryTestResponse(status int, retryAfter string) *http.Response {
	u, _ := neturl.Parse("https://platform.rescale.com/api/v3/files/?page=2")
	header := http.Header{}
	if retryAfter != "" {
		header.Set("Retry-After", retryAfter)
	}
	return &http.Response{
		StatusCode: status,
		Header:     header,
		Request:    &http.Request{Method: "GET", URL: u},
	}
}

// TestRetryBackoffClampsToWaitMax covers the sleep math: go-retryablehttp's
// DefaultBackoff returns Retry-After verbatim on 429/503 without applying
// RetryWaitMax, and a 429 cooldown can be just as long.
func TestRetryBackoffClampsToWaitMax(t *testing.T) {
	const (
		waitMin = 1 * time.Second
		waitMax = 30 * time.Second
	)

	t.Run("retry-after far beyond max is clamped and announced", func(t *testing.T) {
		policy, notices := newRetryTestPolicy(t, 0)

		got := policy.backoff(waitMin, waitMax, 0, retryTestResponse(429, "1800"))
		if got != waitMax {
			t.Errorf("backoff() = %v, want %v (Retry-After 1800s clamped)", got, waitMax)
		}

		msgs := notices()
		if len(msgs) != 1 {
			t.Fatalf("expected one notice before a %v sleep, got %d: %v", got, len(msgs), msgs)
		}
		for _, want := range []string{"Waiting 30s", "GET /api/v3/files/", "HTTP 429", "server asked for 30m0s", "capped at 30s"} {
			if !strings.Contains(msgs[0], want) {
				t.Errorf("notice %q missing %q", msgs[0], want)
			}
		}
	})

	t.Run("503 retry-after is clamped too", func(t *testing.T) {
		policy, _ := newRetryTestPolicy(t, 0)

		if got := policy.backoff(waitMin, waitMax, 0, retryTestResponse(503, "600")); got != waitMax {
			t.Errorf("backoff() = %v, want %v", got, waitMax)
		}
	})

	t.Run("limiter cooldown beyond max is clamped", func(t *testing.T) {
		policy, _ := newRetryTestPolicy(t, 0)
		policy.store.GetLimiter(policy.baseURL, policy.apiKey, ratelimit.ScopeUser).SetCooldown(20 * time.Minute)

		if got := policy.backoff(waitMin, waitMax, 0, retryTestResponse(429, "")); got != waitMax {
			t.Errorf("backoff() = %v, want %v (cooldown clamped)", got, waitMax)
		}
	})

	t.Run("short retry-after passes through unannounced", func(t *testing.T) {
		policy, notices := newRetryTestPolicy(t, 0)

		if got := policy.backoff(waitMin, waitMax, 0, retryTestResponse(429, "2")); got != 2*time.Second {
			t.Errorf("backoff() = %v, want 2s", got)
		}
		if msgs := notices(); len(msgs) != 0 {
			t.Errorf("a 2s wait should not notify, got %v", msgs)
		}
	})

	t.Run("exponential growth stops at max", func(t *testing.T) {
		policy, notices := newRetryTestPolicy(t, 0)

		// 2^5 * 1s = 32s, over the 30s ceiling.
		if got := policy.backoff(waitMin, waitMax, 5, retryTestResponse(500, "")); got != waitMax {
			t.Errorf("backoff() = %v, want %v", got, waitMax)
		}
		msgs := notices()
		if len(msgs) != 1 {
			t.Fatalf("expected one notice, got %d: %v", len(msgs), msgs)
		}
		if strings.Contains(msgs[0], "server asked") {
			t.Errorf("notice should not blame the server for our own backoff: %q", msgs[0])
		}
	})

	t.Run("first 500 retry is quiet", func(t *testing.T) {
		policy, notices := newRetryTestPolicy(t, 0)

		if got := policy.backoff(waitMin, waitMax, 0, retryTestResponse(500, "")); got != waitMin {
			t.Errorf("backoff() = %v, want %v", got, waitMin)
		}
		if msgs := notices(); len(msgs) != 0 {
			t.Errorf("a 1s wait should not notify, got %v", msgs)
		}
	})
}

// spentBudgetContext stamps a call as having started `ago` in the past, so any
// budget shorter than that is already gone — without spending real time.
func spentBudgetContext(ago time.Duration) context.Context {
	return context.WithValue(context.Background(), retryBudgetKey{}, time.Now().Add(-ago))
}

// budgetErrOwnWords cuts a spent-budget error at the end of the policy's own
// text, before the quoted cause. A server is free to say "rate limit exceeded"
// in its body; checking the whole message would read that back as ours.
func budgetErrOwnWords(msg string) string {
	const end = "elapsed:"
	if i := strings.Index(msg, end); i >= 0 {
		return msg[:i+len(end)]
	}
	return msg
}

// TestRetryBudgetAppliesOnlyToRetries pins what the wall-clock budget may and
// may not refuse. go-retryablehttp asks checkRetry about every attempt,
// including the one that succeeded, so a budget consulted before the response
// was classified turned a slow 200 into an error carrying the caller's own
// result, and reported a terminal 404 as a generic exhaustion. Every answer is
// delivered however late it arrives; only a decision to retry can be refused.
func TestRetryBudgetAppliesOnlyToRetries(t *testing.T) {
	const budget = 50 * time.Millisecond

	dialErr := errors.New("dial tcp: lookup platform.rescale.com: no such host")

	tests := []struct {
		name       string
		method     string // defaults to GET
		path       string // defaults to the files listing
		status     int    // 0 => transport error, no response at all
		body       string
		retryAfter string

		wantRetry    bool     // what classification alone says
		wantSpentErr []string // past the budget: substrings of the error, nil => same answer as inside it
		wantCooldown bool     // the 429 limiter hook has to run in both phases
	}{
		{
			name:   "success arriving late is still a success",
			status: 200,
			body:   `{"count":226680,"results":[]}`,
		},
		{
			name:   "terminal 404 is reported as a 404",
			status: 404,
			body:   `{"detail":"Not found."}`,
		},
		{
			name:   "501 is terminal for the default policy",
			status: 501,
			body:   `{"detail":"not implemented"}`,
		},
		{
			name:   "5xx on job creation stays a pass-through",
			method: "POST",
			path:   "/api/v3/jobs/",
			status: 500,
			body:   `{"detail":"job service down"}`,
		},
		{
			name:         "retryable 500 stops and quotes the server",
			status:       500,
			body:         `{"detail":"backend on fire"}`,
			wantRetry:    true,
			wantSpentErr: []string{"retry budget (50ms) spent after", "elapsed", "HTTP 500", "backend on fire"},
		},
		{
			// The body says "rate limit exceeded" — the words the guard below
			// looks for in our own text. Quoting the server must not read back
			// as us claiming a limit.
			name:         "429 stops but still teaches the limiter",
			status:       429,
			retryAfter:   "2",
			body:         `{"detail":"Request was throttled. Rate limit exceeded, expected available in 2 seconds."}`,
			wantRetry:    true,
			wantSpentErr: []string{"retry budget (50ms) spent after", "HTTP 429", "Rate limit exceeded"},
			wantCooldown: true,
		},
		{
			name:         "transport error stops",
			wantRetry:    true,
			wantSpentErr: []string{"retry budget (50ms) spent after", "no such host"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// A fresh response per phase: the exhaustion path consumes the body.
			newResp := func() (*http.Response, *trackedBody) {
				if tt.status == 0 {
					return nil, nil
				}
				resp := retryTestResponse(tt.status, tt.retryAfter)
				if tt.method != "" {
					resp.Request.Method = tt.method
				}
				if tt.path != "" {
					resp.Request.URL.Path = tt.path
				}
				body := &trackedBody{reader: strings.NewReader(tt.body)}
				resp.Body = body
				return resp, body
			}
			var attemptErr error
			if tt.status == 0 {
				attemptErr = dialErr
			}

			t.Run("inside the budget", func(t *testing.T) {
				policy, _ := newRetryTestPolicy(t, budget)
				resp, body := newResp()

				retry, err := policy.checkRetry(withRetryBudget(context.Background()), resp, attemptErr)
				if retry != tt.wantRetry || err != nil {
					t.Fatalf("checkRetry() = (%v, %v), want (%v, nil)", retry, err, tt.wantRetry)
				}
				if body != nil && body.read != 0 {
					t.Errorf("checkRetry() read %d bytes of a body the caller still has to decode", body.read)
				}
				if tt.wantCooldown && policy.limiterFor(resp.Request).CooldownRemaining() <= 0 {
					t.Error("a 429 must set the limiter cooldown")
				}
			})

			t.Run("past the budget", func(t *testing.T) {
				policy, _ := newRetryTestPolicy(t, budget)
				resp, body := newResp()

				retry, err := policy.checkRetry(spentBudgetContext(2*budget), resp, attemptErr)
				if retry {
					t.Error("checkRetry() must not ask for another attempt once the budget is spent")
				}

				if tt.wantSpentErr == nil {
					if err != nil {
						t.Fatalf("checkRetry() = (%v, %v), want the answer delivered unchanged", retry, err)
					}
					if body != nil && body.read != 0 {
						t.Errorf("checkRetry() read %d bytes of a body the caller still has to decode", body.read)
					}
					return
				}

				if err == nil {
					t.Fatal("a spent budget has to explain what the call was still failing on")
				}
				for _, want := range tt.wantSpentErr {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error %q missing %q", err.Error(), want)
					}
				}
				if own := budgetErrOwnWords(err.Error()); strings.Contains(own, "limit") {
					t.Errorf("error %q claims a limit the budget cannot enforce mid-attempt", own)
				}
				if tt.wantCooldown && policy.limiterFor(resp.Request).CooldownRemaining() <= 0 {
					t.Error("the 429 cooldown has to be applied even when the budget is spent")
				}
			})
		})
	}

	t.Run("the transport error is preserved as the cause", func(t *testing.T) {
		policy, _ := newRetryTestPolicy(t, budget)
		if _, err := policy.checkRetry(spentBudgetContext(2*budget), nil, dialErr); !errors.Is(err, dialErr) {
			t.Errorf("error %v should wrap the transport error", err)
		}
	})

	t.Run("unstamped context is not capped", func(t *testing.T) {
		policy, _ := newRetryTestPolicy(t, budget)
		retry, err := policy.checkRetry(context.Background(), retryTestResponse(500, ""), nil)
		if !retry || err != nil {
			t.Errorf("checkRetry() without a budget stamp = (%v, %v), want (true, nil)", retry, err)
		}
	})
}

// TestRetryBudgetErrorWording pins the exhaustion message. Reporting the budget
// as a "limit" describes something the mechanism cannot enforce: it is only
// consulted between attempts, so one attempt that hangs overshoots it by however
// long it hangs. The live report read "retries exhausted after 4m31.162s (limit
// 1m30s)", which reads as a broken limiter rather than an honest account.
func TestRetryBudgetErrorWording(t *testing.T) {
	policy, _ := newRetryTestPolicy(t, 90*time.Second)
	resp := retryTestResponse(500, "")
	resp.Body = io.NopCloser(strings.NewReader(`{"detail":"backend on fire"}`))

	retry, err := policy.checkRetry(spentBudgetContext(4*time.Minute+31*time.Second), resp, nil)
	if retry || err == nil {
		t.Fatalf("checkRetry() = (%v, %v), want (false, an error)", retry, err)
	}

	msg := err.Error()
	if !strings.HasPrefix(msg, "retry budget (1m30s) spent after 4m31") {
		t.Errorf("error %q should lead with the budget and the elapsed time", msg)
	}
	if !strings.Contains(msg, `elapsed: HTTP 500: {"detail":"backend on fire"}`) {
		t.Errorf("error %q should end with the server's own words", msg)
	}
	if own := budgetErrOwnWords(msg); strings.Contains(own, "limit") || strings.Contains(own, "exhausted") {
		t.Errorf("error %q claims a limit the budget cannot enforce mid-attempt", own)
	}
}

// TestRetryEmitsNoticesAndHonorsBudget drives the real go-retryablehttp wiring
// against a server that never recovers: the retries have to be visible and the
// call has to give up well short of all 11 attempts.
func TestRetryEmitsNoticesAndHonorsBudget(t *testing.T) {
	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"detail":"backend on fire"}`))
	}))
	defer server.Close()

	policy, notices := newRetryTestPolicy(t, 120*time.Millisecond)
	policy.baseURL = server.URL
	retryClient := newRetryClient(&http.Client{}, policy, apiRetryMax, 20*time.Millisecond, 40*time.Millisecond)

	req, err := http.NewRequestWithContext(withRetryBudget(context.Background()), "GET", server.URL+"/api/v3/jobs/", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext() error = %v", err)
	}

	resp, err := retryClient.StandardClient().Do(req)
	if err == nil {
		resp.Body.Close()
		t.Fatal("Do() should fail once the retry budget is spent")
	}
	if !strings.Contains(err.Error(), "retry budget (120ms) spent after") {
		t.Errorf("error %q should name the spent retry budget", err.Error())
	}
	// The budget always fires before attempt exhaustion, so this error is the
	// only place the server's own explanation can still reach the caller.
	if !strings.Contains(err.Error(), "HTTP 500") || !strings.Contains(err.Error(), "backend on fire") {
		t.Errorf("error %q should quote the failing status and the server's detail", err.Error())
	}

	attempts := atomic.LoadInt32(&hits)
	if attempts < 2 {
		t.Errorf("server saw %d requests, want at least one retry", attempts)
	}
	if attempts > apiRetryMax {
		t.Errorf("server saw %d requests — the budget should stop the loop short of %d attempts",
			attempts, apiRetryMax+1)
	}

	msgs := notices()
	if len(msgs) == 0 {
		t.Fatal("retries produced no user-visible notice")
	}
	if !strings.Contains(msgs[0], "Retrying") || !strings.Contains(msgs[0], "500") {
		t.Errorf("first notice %q should name the retry and the status", msgs[0])
	}
}

// TestSlowSuccessSurvivesTheRetryBudget drives the real go-retryablehttp wiring
// against a server that answers correctly, just slowly. The budget cannot
// interrupt an attempt already in flight, so a single slow attempt outlives it
// and checkRetry sees a 200 with the budget already spent. Reported live as
// `retries exhausted after 4m31.162s (limit 1m30s): HTTP 200: {"count":226680`
// — an error carrying the result the caller had asked for.
func TestSlowSuccessSurvivesTheRetryBudget(t *testing.T) {
	const (
		budget   = 40 * time.Millisecond
		payload  = `{"count":226680,"results":[]}`
		slowness = 3 * budget
	)

	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		time.Sleep(slowness)
		_, _ = w.Write([]byte(payload))
	}))
	defer server.Close()

	policy, _ := newRetryTestPolicy(t, budget)
	policy.baseURL = server.URL
	retryClient := newRetryClient(&http.Client{}, policy, apiRetryMax, 20*time.Millisecond, 40*time.Millisecond)

	req, err := http.NewRequestWithContext(withRetryBudget(context.Background()), "GET", server.URL+"/api/v3/files/", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext() error = %v", err)
	}

	resp, err := retryClient.StandardClient().Do(req)
	if err != nil {
		t.Fatalf("Do() = %v, want the 200 the server sent", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll() error = %v", err)
	}
	// The old order quoted the head of the body into the error, which also left
	// the caller nothing to decode.
	if string(body) != payload {
		t.Errorf("body = %q, want the untouched payload %q", body, payload)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Errorf("server saw %d requests, want 1 — a success must not be retried", got)
	}
}

// TestProxyRefusingCredentialsIsNotRetried drives the real retry wiring through
// a proxy that answers every CONNECT alike. A refusal of the proxy credentials
// will be the same on every retry, so the call fails on the first CONNECT; a
// proxy that is failing rather than refusing is still retried.
func TestProxyRefusingCredentialsIsNotRetried(t *testing.T) {
	const retryMax = 2
	for _, tc := range []struct {
		name, status string
		wantConnects int32
	}{
		{"407", "407 Proxy Authentication Required", 1},
		{"407 with the proxy's own words after the phrase", "407 Proxy Authentication Required (example detail)", 1},
		{"503 from the proxy", "503 Service Unavailable", retryMax + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var connects int32
			policy, _ := newRetryTestPolicy(t, time.Minute)
			retryClient := newRetryClient(throughProxy(t, tc.status, &connects), policy, retryMax, time.Millisecond, 2*time.Millisecond)
			req, _ := http.NewRequestWithContext(withRetryBudget(context.Background()), "GET",
				"https://platform.rescale.test/api/v3/users/me/", nil)

			resp, err := retryClient.StandardClient().Do(req)
			if err == nil {
				resp.Body.Close()
				t.Fatal("Do() succeeded through a proxy that answered every CONNECT with an error")
			}
			if got := atomic.LoadInt32(&connects); got != tc.wantConnects {
				t.Errorf("proxy saw %d CONNECTs, want %d", got, tc.wantConnects)
			}
			if _, phrase, _ := strings.Cut(tc.status, " "); !strings.HasSuffix(err.Error(), ": "+phrase) {
				t.Errorf("error %q does not end with the proxy's answer %q", err, phrase)
			}
		})
	}
}

// throughProxy returns a client that sends through a local proxy answering
// every CONNECT with status, a status line such as "407 Proxy Authentication
// Required", and counts the CONNECTs into connects.
func throughProxy(t *testing.T, status string, connects *int32) *http.Client {
	t.Helper()

	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(connects, 1) // an HTTPS request through a proxy is a CONNECT
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = buf.WriteString("HTTP/1.1 " + status + "\r\nContent-Length: 0\r\n\r\n")
		_ = buf.Flush()
	}))
	t.Cleanup(proxy.Close)
	proxyURL, _ := neturl.Parse(proxy.URL)
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)}}
}

// trackedBody records whether a response body was read and closed.
type trackedBody struct {
	reader io.Reader
	read   int
	closed bool
}

func (b *trackedBody) Read(p []byte) (int, error) {
	n, err := b.reader.Read(p)
	b.read += n
	return n, err
}

func (b *trackedBody) Close() error {
	b.closed = true
	return nil
}

// TestRetryErrorHandlerBodyHandling covers both exits from the retry loop: a
// cancelled call must not leak the response net/http is about to discard, and an
// unbudgeted policy that runs out of attempts must hand the body back.
func TestRetryErrorHandlerBodyHandling(t *testing.T) {
	policy, _ := newRetryTestPolicy(t, 0)

	t.Run("error path drains and closes", func(t *testing.T) {
		body := &trackedBody{reader: strings.NewReader("server said no")}
		got, err := policy.errorHandler(&http.Response{StatusCode: 500, Body: body}, context.Canceled, 3)

		if got != nil {
			t.Error("errorHandler() must not hand back a response alongside an error — net/http drops it unclosed")
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("errorHandler() error = %v, want context.Canceled", err)
		}
		if !body.closed {
			t.Error("response body was not closed")
		}
		if body.read == 0 {
			t.Error("response body was not drained, so the connection cannot be reused")
		}
	})

	t.Run("exhaustion path keeps the response readable", func(t *testing.T) {
		body := &trackedBody{reader: strings.NewReader(`{"detail":"still broken"}`)}
		resp := &http.Response{StatusCode: 500, Body: body}

		got, err := policy.errorHandler(resp, nil, 11)
		if got != resp || err != nil {
			t.Fatalf("errorHandler() = (%v, %v), want the response and nil", got, err)
		}
		if body.closed {
			t.Error("body must stay open for the caller to read the server's error")
		}
	})
}
