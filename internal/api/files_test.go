package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"testing"

	"github.com/rescale/rescale-int/internal/models"
)

func TestListFilesPage_NormalizesFullNextURLAndCursor(t *testing.T) {
	var server *httptest.Server
	fullNext := ""
	seenPage2 := false
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/files/" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Query().Get("page") {
		case "":
			fullNext = server.URL + "/api/v3/files/?page=2&page_size=25"
			json.NewEncoder(w).Encode(map[string]interface{}{
				"count":    2,
				"next":     fullNext,
				"previous": "",
				"results":  []map[string]interface{}{},
			})
		case "2":
			seenPage2 = true
			if got := r.URL.Query().Get("page_size"); got != "25" {
				t.Errorf("page_size = %q, want 25", got)
			}
			json.NewEncoder(w).Encode(map[string]interface{}{
				"count":    2,
				"next":     "",
				"previous": "",
				"results":  []map[string]interface{}{},
			})
		default:
			http.Error(w, "unexpected page", http.StatusBadRequest)
		}
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	page, err := client.ListFilesPageWithOptions(context.Background(), "", 25, nil)
	if err != nil {
		t.Fatalf("ListFilesPageWithOptions(first page) error = %v", err)
	}
	if page.NextURL != "/api/v3/files/?page=2&page_size=25" {
		t.Fatalf("NextURL = %q, want normalized API path", page.NextURL)
	}

	if _, err := client.ListFilesPageWithOptions(context.Background(), fullNext, 25, nil); err != nil {
		t.Fatalf("ListFilesPageWithOptions(full cursor) error = %v", err)
	}
	if !seenPage2 {
		t.Fatal("server did not receive normalized page 2 request")
	}
}

// TestListFilesPageWithOptions_BuildsQuery covers the filtered request shape and,
// crucially, pins the unfiltered one: passing no options must produce exactly the
// request every pre-existing caller made, so adding filters cannot change what an
// unfiltered file listing returns.
func TestListFilesPageWithOptions_BuildsQuery(t *testing.T) {
	tests := []struct {
		name    string
		options *FileListOptions
		// wantURI is the exact request URI when it must be byte-identical;
		// wantParams is used when only individual parameters matter.
		wantURI    string
		wantParams map[string]string
		wantAbsent []string
	}{
		{
			name:    "nil options is byte-identical to the unfiltered listing",
			options: nil,
			wantURI: "/api/v3/files/?page_size=25&ordering=-dateUploaded",
		},
		{
			name:    "empty options is byte-identical to the unfiltered listing",
			options: &FileListOptions{},
			wantURI: "/api/v3/files/?page_size=25&ordering=-dateUploaded",
		},
		{
			name:       "owner my-files",
			options:    &FileListOptions{OwnerFilter: "1"},
			wantParams: map[string]string{"owner": "1", "ordering": "-dateUploaded", "page_size": "25"},
			wantAbsent: []string{"search"},
		},
		{
			name:       "owner shared-with-me",
			options:    &FileListOptions{OwnerFilter: "2"},
			wantParams: map[string]string{"owner": "2"},
		},
		{
			name:       "search term is percent-encoded",
			options:    &FileListOptions{SearchQuery: "my mesh & stuff/v2"},
			wantParams: map[string]string{"search": "my mesh & stuff/v2"},
		},
		{
			name:       "custom ordering replaces the default",
			options:    &FileListOptions{Ordering: "-decryptedSize"},
			wantParams: map[string]string{"ordering": "-decryptedSize"},
			wantAbsent: []string{"owner", "search"},
		},
		{
			name:       "owner, search and ordering combined",
			options:    &FileListOptions{OwnerFilter: "1", SearchQuery: "mesh", Ordering: "name"},
			wantParams: map[string]string{"owner": "1", "search": "mesh", "ordering": "name", "page_size": "25"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var gotURI string
			var gotRawQuery string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v3/files/" {
					http.Error(w, "not found", http.StatusNotFound)
					return
				}
				gotURI = r.URL.RequestURI()
				gotRawQuery = r.URL.RawQuery
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]interface{}{
					"count":    0,
					"next":     "",
					"previous": "",
					"results":  []map[string]interface{}{},
				})
			}))
			defer server.Close()

			client := newTestClient(t, server.URL)
			if _, err := client.ListFilesPageWithOptions(context.Background(), "", 25, tc.options); err != nil {
				t.Fatalf("ListFilesPageWithOptions() error = %v", err)
			}

			if tc.wantURI != "" && gotURI != tc.wantURI {
				t.Fatalf("request URI = %q, want %q", gotURI, tc.wantURI)
			}

			q, err := neturl.ParseQuery(gotRawQuery)
			if err != nil {
				t.Fatalf("ParseQuery(%q) error = %v", gotRawQuery, err)
			}
			for key, want := range tc.wantParams {
				if got := q.Get(key); got != want {
					t.Errorf("query %s = %q, want %q", key, got, want)
				}
			}
			for _, key := range tc.wantAbsent {
				if _, ok := q[key]; ok {
					t.Errorf("query %s = %q, want absent", key, q.Get(key))
				}
			}
		})
	}
}

// TestListFilesPage_UnfilteredRequestKeepsItsShape: with no options the listing
// sends the request it always has, which every unfiltered caller relies on.
func TestListFilesPage_UnfilteredRequestKeepsItsShape(t *testing.T) {
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/files/" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		seen = append(seen, r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"count": 0, "next": "", "previous": "", "results": []map[string]interface{}{},
		})
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	if _, err := client.ListFilesPageWithOptions(context.Background(), "", 0, nil); err != nil {
		t.Fatalf("ListFilesPageWithOptions() error = %v", err)
	}
	if len(seen) != 1 || seen[0] != "/api/v3/files/?page_size=25&ordering=-dateUploaded" {
		t.Errorf("requests %q, want the historical unfiltered shape", seen)
	}
}

// FileInfo.ToCloudFile() tests

func TestToCloudFile(t *testing.T) {
	// ToCloudFile returns nil unless the API gave us everything a transfer
	// needs: the encryption key, the path parts, and the storage descriptor.
	complete := func() *FileInfo {
		return &FileInfo{
			ID:                   "file123",
			Name:                 "test.dat",
			DecryptedSize:        1024,
			EncodedEncryptionKey: "base64key==",
			IV:                   "base64iv==",
			Owner:                "user1",
			Path:                 "/some/path",
			PathParts:            &models.CloudFilePathParts{Container: "bucket", Path: "user/file"},
			Storage:              &models.CloudFileStorage{ID: "stor1", StorageType: "S3"},
			FileChecksums:        []models.FileChecksum{{HashFunction: "md5", FileHash: "abc123"}},
		}
	}

	t.Run("complete metadata", func(t *testing.T) {
		cf := complete().ToCloudFile()
		if cf == nil {
			t.Fatal("ToCloudFile() returned nil for complete metadata")
		}
		if cf.ID != "file123" {
			t.Errorf("ID = %q, want %q", cf.ID, "file123")
		}
		if cf.Name != "test.dat" {
			t.Errorf("Name = %q, want %q", cf.Name, "test.dat")
		}
		if cf.EncodedEncryptionKey != "base64key==" {
			t.Errorf("EncodedEncryptionKey = %q, want %q", cf.EncodedEncryptionKey, "base64key==")
		}
		if cf.PathParts == nil || cf.PathParts.Container != "bucket" {
			t.Errorf("PathParts.Container = %v, want %q", cf.PathParts, "bucket")
		}
		if cf.Storage == nil || cf.Storage.StorageType != "S3" {
			t.Errorf("Storage.StorageType = %v, want S3", cf.Storage)
		}
		if cf.DecryptedSize != 1024 {
			t.Errorf("DecryptedSize = %d, want 1024", cf.DecryptedSize)
		}
		if len(cf.FileChecksums) != 1 || cf.FileChecksums[0].FileHash != "abc123" {
			t.Errorf("FileChecksums unexpected: %v", cf.FileChecksums)
		}
	})

	missing := []struct {
		name  string
		clear func(*FileInfo)
	}{
		{name: "encryption key", clear: func(fi *FileInfo) { fi.EncodedEncryptionKey = "" }},
		{name: "path parts", clear: func(fi *FileInfo) { fi.PathParts = nil }},
		{name: "storage", clear: func(fi *FileInfo) { fi.Storage = nil }},
	}

	for _, tt := range missing {
		t.Run("missing "+tt.name, func(t *testing.T) {
			fi := complete()
			tt.clear(fi)
			if cf := fi.ToCloudFile(); cf != nil {
				t.Errorf("ToCloudFile() should return nil when %s is missing, got %+v", tt.name, cf)
			}
		})
	}
}
