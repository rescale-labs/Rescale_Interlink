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
	"github.com/rescale/rescale-int/internal/downloadtest"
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

// A dry run counts by what the download would find in each file's way: a local
// file of another size is replaced under --merge too, a link is refused, and a
// folder of the file's name does not stand in for the file.
func TestFoldersDownloadDirDryRunAgreesWithTheDownload(t *testing.T) {
	p := downloadtest.New(t, downloadtest.File{ID: "F1", Name: "short.dat"}, downloadtest.File{ID: "F2", Name: "same.dat"},
		downloadtest.File{ID: "F3", Name: "folder.dat"}, downloadtest.File{ID: "F4", Name: "new.dat"}, downloadtest.File{ID: "F5", Name: "link.dat"})
	defer func(f func() (*api.Client, error)) { getAPIClientFn = f }(getAPIClientFn)
	getAPIClientFn = func() (*api.Client, error) { return p.Client, nil }
	if err := os.MkdirAll(filepath.Join(p.Dir, "folder.dat"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"short.dat": "x", "same.dat": "mine"} {
		if err := os.WriteFile(filepath.Join(p.Dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("elsewhere", filepath.Join(p.Dir, "link.dat")); err != nil {
		t.Skipf("cannot make a symbolic link here: %v", err)
	}
	run := func(more ...string) string {
		var printed string
		captureStderr(t, func() {
			printed, _ = runWithCancel(t, newFoldersCmd(), download.DownloadFile, append([]string{"download-dir", downloadtest.FolderID,
				"--outdir", p.Root, "--merge", "--continue-on-error", "--max-concurrent", "1"}, more...)...)
		})
		return printed
	}
	dry := run("--dry-run")
	for _, line := range []string{"Would download:   3\n", "Would skip:       1 (already exist)\n",
		"Would overwrite:  1 (already exist with another size)\n", "Would fail:       1 "} {
		if !strings.Contains(dry, line) {
			t.Errorf("the dry run printed\n%s\nwithout %q", dry, line)
		}
	}
	if done := run(); !strings.Contains(done, "Files downloaded:   3\n") || !strings.Contains(done, "Files skipped:      1\n") {
		t.Errorf("the download printed\n%s\nwant 3 files downloaded and 1 skipped", done)
	}
}
