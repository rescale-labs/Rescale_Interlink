// Package api is the client of the Rescale platform's REST API: its requests,
// their retries and paging, and what they answer.
package api

import (
	"fmt"
	nethttp "net/http"
	"strings"
	"sync"
	"time"

	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/constants"
	"github.com/rescale/rescale-int/internal/http"
	"github.com/rescale/rescale-int/internal/ratelimit"
)

// apiMetrics tracks API usage statistics per scope
type apiMetrics struct {
	sync.Mutex
	totalCalls    int64
	windowStart   time.Time
	callsInWindow int64
	scopeInWindow map[ratelimit.Scope]int64
}

// Client represents the Rescale API client.
//
// Rate limiters are obtained from the process-level singleton store
// (ratelimit.GlobalStore), so multiple Client instances pointing at the same
// Rescale account share the same token buckets. This prevents independent
// clients from exceeding the server-side rate limit.
type Client struct {
	httpClient *nethttp.Client
	config     *config.Config
	baseURL    string
	apiKey     string
	store      *ratelimit.LimiterStore // Process-level singleton limiter store
	metrics    *apiMetrics             // API usage tracking

	// Organization code for this API key, resolved on first use. See OrgCode.
	orgCodeMu sync.Mutex
	orgCode   string
}

// NewClient creates a new API client
func NewClient(cfg *config.Config) (*Client, error) {
	if cfg.APIBaseURL == "" {
		return nil, fmt.Errorf("API base URL is empty — check configuration (config.csv api_base_url)")
	}
	// Validate platform URL against allowlist — this is the primary enforcement point,
	// covering all call sites including paths that bypass config.Validate().
	if err := config.ValidatePlatformURL(cfg.APIBaseURL); err != nil {
		return nil, fmt.Errorf("invalid platform URL %q: %w", config.AddressForMessages(cfg.APIBaseURL), err)
	}

	// Configure HTTP client with proxy support
	httpClient, err := http.ConfigureHTTPClient(cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to configure HTTP client: %w", err)
	}

	// Capture baseURL and apiKey for the retry callbacks
	clientBaseURL := strings.TrimSuffix(cfg.APIBaseURL, "/")
	clientAPIKey := cfg.APIKey
	store := ratelimit.GlobalStore()

	// The retry policy owns 429 feedback to the rate limiter, the wall-clock
	// retry budget, backoff clamping, and the notices a user sees while a call
	// is stalling. Shared with the same wall-clock cap the storage layer uses.
	policy := &retryPolicy{
		store:      store,
		baseURL:    clientBaseURL,
		apiKey:     clientAPIKey,
		maxElapsed: constants.RetryMaxElapsed,
	}

	retryClient := newRetryClient(httpClient, policy, apiRetryMax, apiRetryWaitMin, apiRetryWaitMax)

	// Rate Limiter Setup
	// Rate limiters are obtained from the process-level singleton store, keyed by
	// {baseURL, apiKey, scope}. Multiple Client instances sharing the same account
	// share token buckets — preventing independent clients from exceeding the limit.
	// See internal/ratelimit/registry.go for scope definitions and routing rules.

	return &Client{
		httpClient: retryClient.StandardClient(),
		config:     cfg,
		baseURL:    clientBaseURL,
		apiKey:     clientAPIKey,
		store:      store,
		metrics: &apiMetrics{
			windowStart:   time.Now(),
			scopeInWindow: make(map[ratelimit.Scope]int64),
		},
	}, nil
}

// GetConfig returns the configuration used by this API client
// This is needed by upload/download modules to configure their HTTP clients with proxy settings
func (c *Client) GetConfig() *config.Config {
	return c.config
}

// CloseIdleConnections closes idle connections in the API HTTP client pool.
// Called after sleep/wake or long idle periods to discard potentially stale connections.
// Note: This only covers the API client pool. S3/Azure transport pools are separate.
func (c *Client) CloseIdleConnections() {
	if c.httpClient != nil {
		c.httpClient.CloseIdleConnections()
	}
}
