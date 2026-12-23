package folder

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/localfs"
)

// Folders are created side by side, and the user is asked about those that
// exist one after another: an answer for all of them, or Abort, is the last one
// asked for.
func TestFolderConflictsAreAskedInTurn(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"type":"folder","item":{"id":"a","name":"a"}},{"type":"folder","item":{"id":"b","name":"b"}},{"type":"folder","item":{"id":"c","name":"c"}}]}`))
	}))
	defer server.Close()
	client := api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"})
	root := t.TempDir()
	dirs := []string{filepath.Join(root, "a"), filepath.Join(root, "b"), filepath.Join(root, "c")}

	for _, c := range []struct {
		name    string
		answer  ConflictAction
		asked   int32
		wantErr error
	}{
		{"once", ConflictMergeOnce, 3, nil},
		{"for all", ConflictMergeAll, 1, nil},
		{"abort", ConflictAbort, 1, ErrAbortedByUser},
	} {
		var open, asked atomic.Int32
		prompt := func(string) (ConflictAction, error) {
			if open.Add(1) > 1 {
				t.Errorf("%s: a question was asked while another was open", c.name)
			}
			time.Sleep(20 * time.Millisecond)
			open.Add(-1)
			asked.Add(1)
			return c.answer, nil
		}
		mode := ConflictMergeOnce
		_, _, err := CreateFolderStructure(context.Background(), client, NewFolderCache(), root, dirs, "root", &mode, 4, nil, nil, nil, prompt)
		if asked.Load() != c.asked || !errors.Is(err, c.wantErr) {
			t.Errorf("%s: asked %d times and ended with %v, want %d and %v", c.name, asked.Load(), err, c.asked, c.wantErr)
		}

		asked.Store(0)
		mode = ConflictMergeOnce
		found := make(chan localfs.FileEntry, len(dirs))
		for _, dir := range dirs {
			found <- localfs.FileEntry{Path: dir, IsDir: true}
		}
		close(found)
		var created int32
		_, err = CreateFolderStructureStreaming(context.Background(), client, NewFolderCache(), root, found, "root", &mode, 4, nil, nil, nil, prompt, &created)
		if asked.Load() != c.asked || !errors.Is(err, c.wantErr) {
			t.Errorf("%s, streaming: asked %d times and ended with %v, want %d and %v", c.name, asked.Load(), err, c.asked, c.wantErr)
		}
	}
}
