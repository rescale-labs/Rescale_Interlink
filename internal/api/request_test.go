package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/ratelimit"
)

// TestAuthScheme_TokenForLegacyKeys verifies legacy API tokens continue to use "Token".
func TestAuthScheme_TokenForLegacyKeys(t *testing.T) {
	cases := []string{
		"abc123def456",
		"legacy-api-key-no-dots",
		"two.segment.key-but-not-ey-prefixed",
		"",
	}
	for _, k := range cases {
		if got := authScheme(k); got != "Token" {
			t.Errorf("authScheme(%q) = %q, want Token", k, got)
		}
	}
}

// TestAuthScheme_BearerForJWT verifies JWT-shaped keys switch to "Bearer".
// Rescale session JWTs are three dot-separated base64url segments with the
// header starting with "ey" (base64 of '{"').
func TestAuthScheme_BearerForJWT(t *testing.T) {
	// Joined here so that the source holds no token-shaped literal.
	jwt := strings.Join([]string{"eyJhbGciOiJIUzI1NiJ9", "eyJzdWIiOiIxMjM0In0", "signature"}, ".")
	if got := authScheme(jwt); got != "Bearer" {
		t.Errorf("authScheme(jwt) = %q, want Bearer", got)
	}
}

// TestDoRequest_AuthorizationHeader verifies the request actually sends the
// correct scheme end-to-end for both key shapes.
func TestDoRequest_AuthorizationHeader(t *testing.T) {
	cases := []struct {
		name   string
		apiKey string
		want   string
	}{
		{"legacy token", "abc123", "Token abc123"},
		{"jwt bearer", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0In0.sig", "Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0In0.sig"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotAuth string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotAuth = r.Header.Get("Authorization")
				w.WriteHeader(http.StatusOK)
				w.Write([]byte("{}"))
			}))
			defer server.Close()

			client := NewClientForTest(&config.Config{
				APIBaseURL: server.URL,
				APIKey:     tc.apiKey,
				ProxyMode:  "no-proxy",
			})
			_, _ = client.doRequest(context.Background(), "GET", "/api/v3/ping/", nil)

			if gotAuth != tc.want {
				t.Errorf("Authorization header = %q, want %q", gotAuth, tc.want)
			}
		})
	}
}

// TestThrottleNoticeReachesTheUser covers the surviving-429 handler in
// doRequest. The line is the clearest signal a user gets that the server is
// refusing calls, so it must go through the notice channel rather than the
// standard logger, which the CLI discards at default verbosity.
func TestThrottleNoticeReachesTheUser(t *testing.T) {
	var mu sync.Mutex
	var notices []string
	ratelimit.SetGlobalNotifyFunc(func(_, message string) {
		mu.Lock()
		defer mu.Unlock()
		notices = append(notices, message)
	})
	defer ratelimit.SetGlobalNotifyFunc(nil)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Limit", "7200")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()

	// newTestClient has no retry wrapper, so the 429 lands in doRequest's
	// surviving-429 handler exactly as it would after retries are exhausted.
	client := newTestClient(t, server.URL)
	resp, err := client.doRequest(context.Background(), "GET", "/api/v3/files/", nil)
	if err != nil {
		t.Fatalf("doRequest() error = %v", err)
	}
	resp.Body.Close()

	mu.Lock()
	defer mu.Unlock()
	if len(notices) != 1 {
		t.Fatalf("a surviving 429 should emit exactly one notice, got %d: %v", len(notices), notices)
	}
	// The scope's numbers come from the registry, which NewTestStore overrides,
	// so assert on the scope name rather than pinning test-store limits.
	for _, want := range []string{
		"Throttled by the Rescale API",
		"GET /api/v3/files/",
		"the user (",
		"Retry-After 7s applied as cooldown",
		"X-RateLimit-Remaining: 0",
		"X-RateLimit-Limit: 7200",
	} {
		if !strings.Contains(notices[0], want) {
			t.Errorf("throttle notice %q missing %q", notices[0], want)
		}
	}
}
