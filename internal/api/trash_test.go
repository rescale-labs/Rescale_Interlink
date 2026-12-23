package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestListTrashBinPage_ParsesFilesymlinkID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/users/me/folders/trash-bin/" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if got := r.URL.Query().Get("page_size"); got != "50" {
			t.Errorf("page_size = %q, want 50", got)
		}
		w.Header().Set("Content-Type", "application/json")
		// The trash-bin response shape this pins: filesymlink entries carry
		// only {type, item} with no top-level id. The id used for recover/delete
		// (SymlinkID) is item.id.
		json.NewEncoder(w).Encode(map[string]interface{}{
			"results": []map[string]interface{}{
				{
					"type": "filesymlink",
					"item": map[string]interface{}{
						"id":            "uvwxyz",
						"name":          "result.dat",
						"decryptedSize": "12345",
						"dateInserted":  "2026-05-01T12:00:00Z",
					},
				},
				{
					"type": "folder",
					"item": map[string]interface{}{
						"id":          "folder-789",
						"name":        "job-output",
						"dateCreated": "2026-05-02T12:00:00Z",
					},
				},
			},
			"next": nil,
		})
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	contents, err := client.ListTrashBinPage(context.Background(), "", 50)
	if err != nil {
		t.Fatalf("ListTrashBinPage() error = %v", err)
	}
	if len(contents.Files) != 1 {
		t.Fatalf("len(Files) = %d, want 1", len(contents.Files))
	}
	if contents.Files[0].ID != "uvwxyz" {
		t.Errorf("Files[0].ID = %q, want uvwxyz", contents.Files[0].ID)
	}
	if contents.Files[0].SymlinkID != "uvwxyz" {
		t.Errorf("Files[0].SymlinkID = %q, want uvwxyz", contents.Files[0].SymlinkID)
	}
	if len(contents.Folders) != 1 || contents.Folders[0].ID != "folder-789" {
		t.Fatalf("Folders = %#v, want folder-789", contents.Folders)
	}
}

func TestPostTrashBinAction_SendsMixedPayload(t *testing.T) {
	var gotPayload map[string][]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.URL.Path != "/api/v3/users/me/folders/trash-bin/recover/" {
			t.Errorf("path = %s, want recover trash endpoint", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&gotPayload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	err := client.PostTrashBinAction(
		context.Background(),
		"recover",
		[]string{"filesymlink-123"},
		[]string{"folder-789"},
	)
	if err != nil {
		t.Fatalf("PostTrashBinAction() error = %v", err)
	}
	if got := gotPayload["filesymlink_ids"]; len(got) != 1 || got[0] != "filesymlink-123" {
		t.Errorf("filesymlink_ids = %#v, want filesymlink-123", got)
	}
	if got := gotPayload["folderIds"]; len(got) != 1 || got[0] != "folder-789" {
		t.Errorf("folderIds = %#v, want folder-789", got)
	}
}

func TestPostTrashBinAction_RejectsInvalidAction(t *testing.T) {
	client := newTestClient(t, "https://platform.rescale.com")
	err := client.PostTrashBinAction(context.Background(), "empty", nil, nil)
	if err == nil {
		t.Fatal("PostTrashBinAction() should reject invalid actions")
	}
	if !strings.Contains(err.Error(), "invalid trash-bin action") {
		t.Errorf("error = %q, want invalid action message", err.Error())
	}
}

func TestArchiveContents_PostsCorrectURLAndBody(t *testing.T) {
	var gotPath string
	var gotBody map[string][]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		gotPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	err := client.ArchiveContents(context.Background(), "MmNnO", []string{"f1", "f2"}, []string{"d1"})
	if err != nil {
		t.Fatalf("ArchiveContents() error = %v", err)
	}
	if gotPath != "/api/v3/folders/MmNnO/contents/archive/" {
		t.Errorf("path = %q, want folder-scoped archive endpoint", gotPath)
	}
	if len(gotBody["fileIds"]) != 2 || gotBody["fileIds"][0] != "f1" {
		t.Errorf("fileIds = %v, want [f1 f2]", gotBody["fileIds"])
	}
	if len(gotBody["folderIds"]) != 1 || gotBody["folderIds"][0] != "d1" {
		t.Errorf("folderIds = %v, want [d1]", gotBody["folderIds"])
	}
}

func TestArchiveContents_RequiresParentFolder(t *testing.T) {
	client := newTestClient(t, "http://example.invalid")
	if err := client.ArchiveContents(context.Background(), "", []string{"f1"}, nil); err == nil {
		t.Fatal("ArchiveContents() should error when folderID is empty")
	}
}

func TestArchiveContents_EncodesEmptyListsNotNull(t *testing.T) {
	var raw string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		raw = string(b)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	if err := client.ArchiveContents(context.Background(), "MmNnO", []string{"f1"}, nil); err != nil {
		t.Fatalf("ArchiveContents() error = %v", err)
	}
	if strings.Contains(raw, "null") {
		t.Errorf("body should encode empty lists as [], not null: %s", raw)
	}
}
