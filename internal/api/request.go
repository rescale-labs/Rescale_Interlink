package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	nethttp "net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/rescale/rescale-int/internal/ratelimit"
	"github.com/rescale/rescale-int/internal/reporting"
)

// authScheme picks the Authorization scheme for a Rescale API key.
// Legacy long-lived API tokens use "Token"; short-lived session JWTs
// (three dot-separated base64url segments starting with "ey") use "Bearer".
func authScheme(apiKey string) string {
	parts := strings.Split(apiKey, ".")
	if len(parts) == 3 && strings.HasPrefix(parts[0], "ey") {
		return "Bearer"
	}
	return "Token"
}

// doRequest performs an HTTP request with authentication and rate limiting.
// Scope resolution uses the unified registry (ratelimit.Registry) — the same
// registry is used by the CheckRetry callback for 429 feedback, ensuring
// consistent scope identification across the request lifecycle.
func (c *Client) doRequest(ctx context.Context, method, path string, body interface{}) (*nethttp.Response, error) {
	// Resolve scope via the unified registry and get the shared limiter
	registry := c.store.Registry()
	scope := registry.ResolveScope(method, path)
	limiter := c.store.GetLimiter(c.baseURL, c.apiKey, scope)

	// Wait for rate limiter to allow request
	if err := limiter.Wait(ctx); err != nil {
		return nil, fmt.Errorf("rate limiter cancelled: %w", err)
	}

	// Track API call metrics per scope
	c.metrics.Lock()
	c.metrics.totalCalls++
	c.metrics.callsInWindow++
	c.metrics.scopeInWindow[scope]++

	// Log stats every 30 seconds
	if time.Since(c.metrics.windowStart) >= 30*time.Second {
		reqPerSec := float64(c.metrics.callsInWindow) / 30.0

		// Per-scope breakdown
		scopeCfg := registry.GetScopeConfig(scope)
		percentOfTarget := (reqPerSec / scopeCfg.TargetRate) * 100
		percentOfLimit := (reqPerSec / scopeCfg.HardLimitPerS) * 100

		log.Printf("📊 API usage: %.2f req/sec (%.0f%% of %.1f/sec target, %.0f%% of %.1f/sec limit), %d total calls",
			reqPerSec, percentOfTarget, scopeCfg.TargetRate, percentOfLimit, scopeCfg.HardLimitPerS, c.metrics.totalCalls)

		// Log per-scope breakdown if multiple scopes active
		if len(c.metrics.scopeInWindow) > 1 {
			for s, count := range c.metrics.scopeInWindow {
				sPerSec := float64(count) / 30.0
				sCfg := registry.GetScopeConfig(s)
				log.Printf("   └─ %s: %.2f req/sec (%.0f%% of %.1f/sec limit)",
					s, sPerSec, (sPerSec/sCfg.HardLimitPerS)*100, sCfg.HardLimitPerS)
			}
		}

		c.metrics.callsInWindow = 0
		c.metrics.scopeInWindow = make(map[ratelimit.Scope]int64)
		c.metrics.windowStart = time.Now()
	}
	c.metrics.Unlock()

	var reqBody io.Reader
	if body != nil {
		jsonData, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal request body: %w", err)
		}
		reqBody = bytes.NewReader(jsonData)
	}

	// Start the retry budget here, not before the limiter wait above: queuing
	// for a token is not retrying, and must not spend the budget.
	ctx = withRetryBudget(ctx)

	// Tell the retry policy which requests it must not repeat blindly; see
	// createsPlatformRecord.
	if createsPlatformRecord(method, path) {
		ctx = withNonIdempotentCreate(ctx)
	}

	url := c.baseURL + path
	req, err := nethttp.NewRequestWithContext(ctx, method, url, reqBody)
	if err != nil {
		// It quotes the URL, which a next page's link can make a signed one.
		return nil, fmt.Errorf("failed to create request: %w", reporting.RedactedError(err))
	}

	// Add headers
	req.Header.Set("Authorization", authScheme(c.apiKey)+" "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	// Note: Go's http.Transport automatically handles Accept-Encoding: gzip
	// and transparently decompresses responses. Do NOT set this header manually
	// as it disables automatic decompression (causing JSON decode errors).

	resp, err := c.httpClient.Do(req)
	if err != nil {
		// A redirect can make the URL it quotes a signed one.
		err = reporting.RedactedError(err)

		// Check for specific error types by string matching
		errStr := err.Error()

		// Don't log context canceled errors - they're expected during shutdown
		// Only log in debug mode (RESCALE_DEBUG=1) to keep GUI console clean
		if !strings.Contains(errStr, "context canceled") && os.Getenv("RESCALE_DEBUG") != "" {
			log.Printf("❌ API call failed: %s %s - Error: %v", method, path, err)
			if strings.Contains(errStr, "timeout") {
				log.Printf("   └─ Timeout error (client timeout or network issue)")
			}
			if strings.Contains(errStr, "TLS handshake timeout") {
				log.Printf("   └─ TLS handshake timeout (connection pool may be exhausted)")
			}
		}

		return nil, fmt.Errorf("request failed: %w", err)
	}

	// Check for rate limit (429 Too Many Requests) response.
	//
	// Most 429s are absorbed by retryablehttp's retry loop, and checkRetry
	// already drains the limiter and applies the cooldown for every one of them.
	// This handler only sees a 429 that outlived the retries, which is the case
	// worth telling the user about.
	if resp.StatusCode == 429 {
		// Drain the limiter for this scope to prevent further requests
		limiter.Drain()

		// Parse and apply Retry-After header as cooldown
		cooldown := ""
		if retryAfter := resp.Header.Get("Retry-After"); retryAfter != "" {
			if seconds, err := strconv.Atoi(retryAfter); err == nil && seconds > 0 {
				limiter.SetCooldown(time.Duration(seconds) * time.Second)
				cooldown = fmt.Sprintf("; Retry-After %ds applied as cooldown", seconds)
			} else {
				cooldown = fmt.Sprintf("; Retry-After %q unparseable, draining only", retryAfter)
			}
		}

		// Include the server's own budget accounting when it sends it.
		budget := ""
		remaining := resp.Header.Get("X-RateLimit-Remaining")
		limit := resp.Header.Get("X-RateLimit-Limit")
		if remaining != "" || limit != "" {
			budget = fmt.Sprintf(" (X-RateLimit-Remaining: %s, X-RateLimit-Limit: %s)",
				orDash(remaining), orDash(limit))
		}

		// One line, through the notice channel rather than the standard logger:
		// this is how a user learns their commands are crawling because the
		// server is refusing calls, and the CLI discards the logger by default.
		// Scope identification uses the same registry as doRequest routing.
		notifyUser(fmt.Sprintf("Throttled by the Rescale API: %s %s exceeded the %s scope limit%s%s",
			method, path, registry.ScopeDisplayString(scope), cooldown, budget))
	}

	resp.Body = redactedBody{resp.Body}
	return resp, nil
}

// orDash renders a missing header value as a dash so a partial pair still reads
// as a pair.
func orDash(v string) string {
	if v == "" {
		return "—"
	}
	return v
}

// redactedBody redacts the errors a response's reads return, as doRequest
// does the transport's, and passes its content and io.EOF through untouched.
type redactedBody struct{ io.ReadCloser }

func (b redactedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		err = reporting.RedactedError(err)
	}
	return n, err
}

// readResponseBody reads and returns the response body content as a string.
// If reading fails, returns a placeholder message indicating the failure.
// This ensures error messages are always informative even when body reading fails.
// An error page can quote a signed URL or a key, and the error that quotes the
// page reaches terminals, logs, the daemon's state file and the GUI.
func readResponseBody(body io.ReadCloser) string {
	data, err := io.ReadAll(io.LimitReader(body, 1<<20)) // 1MB cap for error bodies
	if err != nil {
		return fmt.Sprintf("(failed to read response body: %v)", reporting.RedactedError(err))
	}
	return reporting.RedactSecrets(string(data))
}

// getStringField safely extracts a string value from a map[string]interface{}
// Returns empty string if the key is missing, and logs a warning too if its
// value is not a string
func getStringField(m map[string]interface{}, key string, context string) string {
	if m == nil {
		return ""
	}
	val, exists := m[key]
	if !exists {
		// Key missing - this is often expected for optional fields, no warning needed
		return ""
	}
	str, ok := val.(string)
	if !ok {
		// Key exists but is wrong type - log warning
		log.Printf("Warning: expected string for %s.%s, got %T", context, key, val)
		return ""
	}
	return str
}
