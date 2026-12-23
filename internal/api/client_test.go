package api

import (
	"strings"
	"testing"

	"github.com/rescale/rescale-int/internal/config"
)

// TestNewClientRejectsBadBaseURL verifies that NewClient fails with a clear
// error instead of creating a broken client: an empty APIBaseURL would produce
// "unsupported protocol scheme" errors on every request, and a URL outside the
// allowlist — localhost gets no exemption — must be refused outright.
func TestNewClientRejectsBadBaseURL(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		reason  string
		wantErr string
	}{
		{"empty", "", "empty APIBaseURL", "API base URL is empty"},
		{"not_allowlisted", "https://evil.example.com", "non-allowlisted URL", "invalid platform URL"},
		{"localhost", "http://127.0.0.1:12345", "localhost URL (no exemption)", "invalid platform URL"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{
				APIBaseURL: tt.baseURL,
				APIKey:     "test-key",
				ProxyMode:  "no-proxy",
			}

			_, err := NewClient(cfg)
			if err == nil {
				t.Fatalf("NewClient() should return error for %s", tt.reason)
			}

			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("NewClient() error = %q, want error containing %q", err.Error(), tt.wantErr)
			}
		})
	}
}

// TestNewClientAcceptsValidBaseURL verifies NewClient works with a valid config.
func TestNewClientAcceptsValidBaseURL(t *testing.T) {
	cfg := &config.Config{
		APIBaseURL: "https://platform.rescale.com",
		APIKey:     "test-key",
		ProxyMode:  "no-proxy",
	}

	client, err := NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient() error = %v, want nil", err)
	}
	if client == nil {
		t.Fatal("NewClient() returned nil client")
	}
}

// newTestClient creates a Client pointing at the given test server URL.
// Delegates to NewClientForTest to avoid duplicating Client construction.
func newTestClient(t *testing.T, serverURL string) *Client {
	t.Helper()
	return NewClientForTest(&config.Config{
		APIBaseURL: serverURL,
		APIKey:     "test-key",
		ProxyMode:  "no-proxy",
	})
}
