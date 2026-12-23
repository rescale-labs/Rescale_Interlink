package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cloud/download"
	"github.com/rescale/rescale-int/internal/config"
)

// folders download-dir names two files of one name after their IDs, says so on
// standard error, and finds them again on a later --merge. A file an earlier
// version left under the plain name may hold parts of both: it is not taken for
// either, whatever its size, and stays. A dry run counts by the same names.
func TestFoldersDownloadDirKeepsSameNamesApart(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"results":[{"type":"file","item":{"id":"F1","name":"out.dat","decryptedSize":4}},`+
			`{"type":"file","item":{"id":"F2","name":"out.dat","decryptedSize":4}}]}`)
	}))
	defer server.Close()
	defer func(f func() (*api.Client, error)) { getAPIClientFn = f }(getAPIClientFn)
	getAPIClientFn = func() (*api.Client, error) {
		return api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"}), nil
	}
	out := t.TempDir()
	mixed := filepath.Join(out, "FOLDER1", "out.dat")
	if err := os.MkdirAll(filepath.Dir(mixed), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mixed, []byte("1122"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, run := range []struct {
		name, flag, said string
		downloaded       []string
	}{
		{"a dry run", "--dry-run", "Would download:   2\n", nil},
		{"the first run", "--merge", "Files downloaded:   2\n", []string{"out_F1.dat", "out_F2.dat"}},
		{"the second", "--merge", "Files skipped:      2\n", nil},
	} {
		var downloaded []string
		var printed string
		var err error
		said := captureStderr(t, func() {
			printed, err = runWithCancel(t, newFoldersCmd(), func(_ context.Context, p download.DownloadParams) error {
				downloaded = append(downloaded, filepath.Base(p.LocalPath))
				return os.WriteFile(p.LocalPath, []byte("new!"), 0o644)
			}, "download-dir", "FOLDER1", "--outdir", out, "--merge", run.flag, "--max-concurrent", "1")
		})
		if err != nil || !strings.Contains(printed, run.said) || !strings.Contains(said, "Found 2 files with duplicate names") {
			t.Errorf("%s returned %v after printing\n%s%s\nwant %q and the notice", run.name, err, printed, said, run.said)
		}
		if slices.Sort(downloaded); !slices.Equal(downloaded, run.downloaded) {
			t.Errorf("%s downloaded %q, want %q", run.name, downloaded, run.downloaded)
		}
		if got, _ := os.ReadFile(mixed); string(got) != "1122" {
			t.Errorf("%s: out.dat now holds %q, want it left alone", run.name, got)
		}
	}
}
