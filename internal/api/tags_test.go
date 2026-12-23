package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestFileTagErrorsCarryServerText verifies the tag calls read the body before
// closing it, so the server's explanation survives into the error.
func TestFileTagErrorsCarryServerText(t *testing.T) {
	const serverText = `{"detail":"tag name is reserved"}`

	tests := []struct {
		name    string
		call    func(c *Client) error
		wantMsg string
	}{
		{
			name:    "AddFileTags",
			call:    func(c *Client) error { return c.AddFileTags(context.Background(), "file-1", []string{"bad tag"}) },
			wantMsg: `failed to add tag "bad tag"`,
		},
		{
			name:    "RemoveFileTags",
			call:    func(c *Client) error { return c.RemoveFileTags(context.Background(), "file-1", []string{"bad tag"}) },
			wantMsg: `failed to remove tag "bad tag"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(serverText))
			}))
			defer server.Close()

			err := tc.call(newTestClient(t, server.URL))
			if err == nil {
				t.Fatal("expected an error for a 400 response")
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("error %q missing %q", err.Error(), tc.wantMsg)
			}
			if !strings.Contains(err.Error(), "tag name is reserved") {
				t.Errorf("error %q dropped the server's explanation", err.Error())
			}
		})
	}
}
