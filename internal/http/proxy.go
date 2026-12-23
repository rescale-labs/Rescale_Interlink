package http

import (
	"context"
	"crypto/tls"
	"fmt"
	"log"
	"net"
	nethttp "net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/constants"
	"golang.org/x/net/http/httpproxy"
)

// ConfigureHTTPClient configures an HTTP client with proxy settings
func ConfigureHTTPClient(cfg *config.Config) (*nethttp.Client, error) {
	if err := config.ValidateProxyModeForBuild(cfg.ProxyMode); err != nil {
		return nil, err
	}

	transport := &nethttp.Transport{
		DialContext: (&net.Dialer{
			Timeout:   constants.HTTPDialTimeout,
			KeepAlive: constants.HTTPDialKeepAlive,
		}).DialContext,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
		MaxIdleConns:          constants.HTTPMaxIdleConns,
		MaxIdleConnsPerHost:   constants.HTTPMaxIdleConnsPerHost,
		MaxConnsPerHost:       constants.HTTPMaxConnsPerHost,
		IdleConnTimeout:       constants.HTTPIdleConnTimeout,
		TLSHandshakeTimeout:   constants.HTTPTLSHandshakeTimeout, // Extended for slow networks and high concurrency
		ExpectContinueTimeout: constants.HTTPExpectContinueTimeout,
	}

	// Configure proxy based on mode
	switch strings.ToLower(cfg.ProxyMode) {
	case "no-proxy", "":
		// No proxy
		transport.Proxy = nil

	case "system":
		// Use system proxy settings from environment
		transport.Proxy = systemProxy()

	case "ntlm":
		// NTLM authentication
		// Fall back to no-proxy if host is missing (incomplete saved config).
		// This allows GUI to start so user can reconfigure proxy settings.
		if cfg.ProxyHost == "" {
			log.Printf("[WARN] Proxy mode is NTLM but host is missing - falling back to no-proxy mode")
			transport.Proxy = nil
			return &nethttp.Client{
				Transport: transport,
				Timeout:   constants.HTTPClientTimeout,
			}, nil
		}

		proxyURL := BuildProxyURL(cfg)
		transport.Proxy = proxyFuncWithBypass(proxyURL, cfg.NoProxy)

		ntlmRoundTripper, err := ntlmTransport(transport)
		if err != nil {
			return nil, err
		}

		client := &nethttp.Client{
			Transport: ntlmRoundTripper,
			Timeout:   constants.HTTPClientTimeout,
		}

		// Only perform warmup if credentials are complete and warmup is requested.
		// If password is missing, skip warmup - let the caller prompt for password.
		if cfg.ProxyWarmup && cfg.ProxyUser != "" && cfg.ProxyPassword != "" {
			if err := warmupProxy(client, cfg); err != nil {
				return nil, fmt.Errorf("proxy warmup failed: %w", err)
			}
		}

		return client, nil

	case "basic":
		// Basic authentication
		// Fall back to no-proxy if host is missing (incomplete saved config).
		// This allows GUI to start so user can reconfigure proxy settings.
		if cfg.ProxyHost == "" {
			log.Printf("[WARN] Proxy mode is basic but host is missing - falling back to no-proxy mode")
			transport.Proxy = nil
			return &nethttp.Client{
				Transport: transport,
				Timeout:   constants.HTTPClientTimeout,
			}, nil
		}

		proxyURL := BuildProxyURL(cfg)
		transport.Proxy = proxyFuncWithBypass(proxyURL, cfg.NoProxy)

		// Log warning when credentials incomplete (user set but password missing).
		// This typically happens on startup when password wasn't saved for security.
		if cfg.ProxyUser != "" && cfg.ProxyPassword == "" {
			log.Printf("[WARN] Proxy user configured but password missing - proxy auth disabled until password is set")
		}

		client := &nethttp.Client{
			Transport: transport,
			Timeout:   constants.HTTPClientTimeout,
		}

		// Only perform warmup if ProxyWarmup is true AND credentials are complete.
		// Basic mode must mirror NTLM behavior to avoid 30s delays on startup.
		if cfg.ProxyWarmup && cfg.ProxyUser != "" && cfg.ProxyPassword != "" {
			if err := warmupProxy(client, cfg); err != nil {
				return nil, fmt.Errorf("proxy warmup failed: %w", err)
			}
		}

		return client, nil

	default:
		return nil, fmt.Errorf("unsupported proxy mode: %s", cfg.ProxyMode)
	}

	client := &nethttp.Client{
		Transport: transport,
		Timeout:   constants.HTTPClientTimeout,
	}

	// Perform warmup if requested
	if cfg.ProxyWarmup && cfg.ProxyMode != "no-proxy" && cfg.ProxyMode != "" {
		if err := warmupProxy(client, cfg); err != nil {
			return nil, fmt.Errorf("proxy warmup failed: %w", err)
		}
	}

	return client, nil
}

// systemProxy chooses a request's proxy as net/http's ProxyFromEnvironment does,
// from the same variables, but without the spaces around an address, such as the
// one that cmd keeps from set HTTPS_PROXY=http://proxy:8080 && …. With one, net/http
// reads a wrong address or none, and requests fail or go out without the proxy.
func systemProxy() func(*nethttp.Request) (*url.URL, error) {
	env := httpproxy.FromEnvironment()
	env.HTTPProxy, env.HTTPSProxy = strings.TrimSpace(env.HTTPProxy), strings.TrimSpace(env.HTTPSProxy)
	proxyFor := env.ProxyFunc()
	return func(req *nethttp.Request) (*url.URL, error) { return proxyFor(req.URL) }
}

// BuildProxyURL constructs a proxy URL from config.
func BuildProxyURL(cfg *config.Config) *url.URL {
	scheme := "http"
	host := cfg.ProxyHost
	port := cfg.ProxyPort

	if port == 0 {
		port = 8080 // Default proxy port
	}

	proxyURL := &url.URL{
		Scheme: scheme,
		Host:   fmt.Sprintf("%s:%d", host, port),
	}

	// Only embed credentials if both user AND password are provided.
	// Empty password in URL can cause auth failures with some proxies.
	if cfg.ProxyUser != "" && cfg.ProxyPassword != "" {
		proxyURL.User = url.UserPassword(cfg.ProxyUser, cfg.ProxyPassword)
	}

	return proxyURL
}

// hostError is a failed request's error that names the proxy by the host name in
// its Host setting.
type hostError struct {
	error
	typed string
}

func (e hostError) Error() string { return strings.ReplaceAll(e.error.Error(), e.typed, "") }
func (e hostError) Unwrap() error { return e.error }

// namingHost returns err, of a request through cfg's proxy, as a hostError.
func namingHost(cfg *config.Config, err error) error {
	return hostError{err, cfg.ProxyHost[:strings.LastIndex(cfg.ProxyHost, "@")+1]}
}

// warmupProxy performs a warmup request to establish proxy connection.
func warmupProxy(client *nethttp.Client, cfg *config.Config) error {
	// Use a lightweight endpoint for warmup
	warmupURL := cfg.APIBaseURL
	if warmupURL == "" {
		warmupURL = "https://platform.rescale.com"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	req, err := nethttp.NewRequestWithContext(ctx, "GET", warmupURL+"/api/v3/", nil)
	if err != nil {
		return err
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("warmup request failed: %w", namingHost(cfg, err))
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 500 {
		return fmt.Errorf("warmup request returned server error: %d", resp.StatusCode)
	}

	return nil
}

// WarmupProxyConnection performs a standalone proxy warmup using a temporary HTTP client.
// Called in Basic proxy mode before transfers and credential requests, to prevent
// proxy session expiry during long batch runs. This is separate from the startup warmup in
// ConfigureHTTPClient -- it creates a fresh connection each time.
// Scoped to Basic proxy mode only (NTLM requires full transport setup).
func WarmupProxyConnection(ctx context.Context, cfg *config.Config) error {
	proxyURL := BuildProxyURL(cfg)

	transport := &nethttp.Transport{
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
		Proxy: proxyFuncWithBypass(proxyURL, cfg.NoProxy),
		// This transport is dropped on return, so a kept-alive connection would
		// only sit open to the proxy with nothing left to close it.
		DisableKeepAlives: true,
	}

	// Derive timeout from context, cap at 15 seconds
	timeout := 15 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining < timeout {
			timeout = remaining
		}
	}

	client := &nethttp.Client{
		Transport: transport,
		Timeout:   timeout,
	}

	warmupURL := cfg.APIBaseURL
	if warmupURL == "" {
		warmupURL = "https://platform.rescale.com"
	}

	warmupCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := nethttp.NewRequestWithContext(warmupCtx, "GET", warmupURL+"/api/v3/", nil)
	if err != nil {
		return err
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("per-upload proxy warmup failed: %w", namingHost(cfg, err))
	}
	defer resp.Body.Close()

	// Validate response — 407/401 indicate proxy auth failure,
	// 5xx indicates proxy/server error. Non-fatal but improves observability.
	if resp.StatusCode == 407 || resp.StatusCode == 401 {
		return fmt.Errorf("proxy warmup: authentication error (HTTP %d)", resp.StatusCode)
	} else if resp.StatusCode >= 500 {
		return fmt.Errorf("proxy warmup: server error (HTTP %d)", resp.StatusCode)
	}
	return nil
}

// warmupFailure is the warmup failure last logged. Every transfer worker warms
// up at once, so a proxy that fails fails them all alike: that is logged once,
// until a warmup succeeds.
var (
	warmupMu      sync.Mutex
	warmupFailure string
)

// WarmupProxyIfNeeded calls WarmupProxyConnection if the proxy mode is "basic".
// Safe to call unconditionally — returns immediately for non-basic proxy modes.
// Errors are logged but non-fatal (warmup failure should not block transfers).
func WarmupProxyIfNeeded(ctx context.Context, cfg *config.Config) {
	if cfg == nil || strings.ToLower(cfg.ProxyMode) != "basic" {
		return
	}
	failure := ""
	if err := WarmupProxyConnection(ctx, cfg); err != nil {
		failure = err.Error()
	}
	warmupMu.Lock()
	repeated := failure == warmupFailure
	warmupFailure = failure
	warmupMu.Unlock()
	if failure != "" && !repeated {
		log.Printf("[PROXY] warmup warning (non-fatal): %s", failure)
	}
}

// proxyFuncWithBypass returns a proxy function that respects the NoProxy bypass list.
// If noProxy is empty, behaves identically to nethttp.ProxyURL.
// When noProxy is set, uses golang.org/x/net/http/httpproxy to match hosts/CIDRs.
func proxyFuncWithBypass(proxyURL *url.URL, noProxy string) func(*nethttp.Request) (*url.URL, error) {
	if noProxy == "" {
		return nethttp.ProxyURL(proxyURL)
	}
	cfg := httpproxy.Config{
		HTTPProxy:  proxyURL.String(),
		HTTPSProxy: proxyURL.String(),
		NoProxy:    noProxy,
	}
	proxyFunc := cfg.ProxyFunc()
	// Per-request routing logs are noisy on concurrent transfer workloads; gate
	// them behind RESCALE_DEBUG. Evaluated once here, not per request.
	proxyDebug := os.Getenv("RESCALE_DEBUG") != ""
	return func(req *nethttp.Request) (*url.URL, error) {
		result, err := proxyFunc(req.URL)
		if proxyDebug {
			if result == nil {
				log.Printf("[PROXY] Bypass: %s (direct connection)", req.URL.Host)
			} else {
				log.Printf("[PROXY] Proxied: %s → %s", req.URL.Host, result.Host)
			}
		}
		return result, err
	}
}

// NeedsProxyPassword returns true if the proxy configuration requires a password
// but one has not been provided. Used by CLI to determine if interactive prompt is needed.
func NeedsProxyPassword(cfg *config.Config) bool {
	mode := strings.ToLower(cfg.ProxyMode)
	// Only basic and ntlm modes require credentials
	if mode != "basic" && mode != "ntlm" {
		return false
	}
	// If user is set but password is not, we need to prompt
	if cfg.ProxyUser != "" && cfg.ProxyPassword == "" {
		return true
	}
	return false
}
