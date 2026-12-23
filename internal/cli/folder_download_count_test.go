package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cloud/download"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/logging"
	"github.com/rescale/rescale-int/internal/reporting"
	"github.com/rescale/rescale-int/internal/resources"
)

// Every file of a folder download is counted once: downloaded, skipped, failed,
// or not started because a failure stopped the download first. A conflict it
// cannot settle fails like a failed download, and says why: without
// --continue-on-error the first one stops the rest, and an Abort always does,
// even for a worker already waiting to ask or about to replace a file, which
// keeps it; the command fails. --overwrite replaces an existing file however
// big it is.
func TestDownloadFolderRecursive_CountsEveryFile(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"results":[`+
			`{"type":"file","item":{"id":"f1","name":"a.dat","decryptedSize":4}},`+
			`{"type":"file","item":{"id":"f2","name":"b.dat","decryptedSize":4}},`+
			`{"type":"file","item":{"id":"f3","name":"c.dat","decryptedSize":4}}]}`)
	}))
	defer server.Close()
	client := api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"})
	origDownload, origRemove, origClient := downloadFileFn, removeFile, getAPIClientFn
	origMode, origFolder, origFile, origStep := askFolderDownloadMode, promptFolderDownloadConflictFn, promptDownloadConflictFn, replaceStep
	t.Cleanup(func() {
		downloadFileFn, removeFile, getAPIClientFn = origDownload, origRemove, origClient
		askFolderDownloadMode, promptFolderDownloadConflictFn, promptDownloadConflictFn, replaceStep = origMode, origFolder, origFile, origStep
	})
	refuse := func(string) error { return errors.New("FAKE removal refused") }
	getAPIClientFn = func() (*api.Client, error) { return client, nil }
	askFolderDownloadMode = func(string) (FolderDownloadMode, error) { return FolderDownloadModePrompt, nil }
	promptFolderDownloadConflictFn = func(string, string) (FolderDownloadConflictAction, error) { return FolderDownloadMergeOnce, nil }
	// What an earlier run left: a.dat, c.dat, and b.dat beside a folder of that
	// name, which it is saved as b.dat.file.
	leftovers := func(t *testing.T, dir, content string) {
		if err := os.MkdirAll(filepath.Join(dir, "b.dat"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"a.dat", "b.dat.file", "c.dat"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	unexpected := func(context.Context, download.DownloadParams) error {
		t.Error("downloaded a file it could not replace")
		return errors.New("unexpected download")
	}
	answer := func(action DownloadConflictAction, err error) func(string, string) (DownloadConflictAction, error) {
		return func(string, string) (DownloadConflictAction, error) { return action, err }
	}
	// Two workers: b.dat's reaches its conflict once a.dat's is asking or about
	// to replace its file, which its warning about the folder named b.dat tells.
	// An Abort from a.dat's means b.dat's is not asked; one from b.dat's, that
	// a.dat is not replaced.
	var asking, waiting chan struct{}
	var passing func()
	logger := logging.NewLoggerWithWriter(writerFunc(func(p []byte) (int, error) {
		if passing != nil && strings.Contains(string(p), "renaming file") {
			passing()
		}
		return len(p), nil
	}))

	for _, tc := range []struct {
		name, flag, local           string // local: what an earlier run left of each file, "" for no folder
		ask                         func(name, path string) (DownloadConflictAction, error)
		continueOnError, removes    bool
		workers                     int
		downloaded, failed, stopped int
		said                        string // printed for the file that failed
	}{
		{"a failure without --continue-on-error", "--overwrite", "", nil, false, true, 1, 0, 1, 2, ""},
		{"existing files it cannot replace", "--merge", "x", nil, true, false, 1, 0, 3, 0, "b.dat: failed to remove incomplete existing file: FAKE removal refused"},
		{"--overwrite over files of the same size", "--overwrite", "old!", nil, false, true, 1, 3, 0, 0, ""},
		{"an Abort", "", "x", answer(DownloadAbort, nil), false, true, 1, 0, 1, 2, "a.dat: download aborted by user"},
		{"an Abort with --continue-on-error", "", "x", answer(DownloadAbort, nil), true, true, 1, 0, 1, 2, "a.dat: download aborted by user"},
		{"no answer", "", "x", answer(DownloadAbort, io.EOF), false, true, 1, 0, 1, 2, "a.dat: no answer (end of input)"},
		{"a prompt that fails", "", "x", answer(DownloadAbort, errors.New("FAKE prompt failure on https://example.invalid/?sig=FAKESIG")), false, true, 1, 0, 1, 2,
			"a.dat: FAKE prompt failure on https://example.invalid/?sig=REDACTED"},
		{"a file it cannot overwrite", "", "x", answer(DownloadOverwriteOnce, nil), false, false, 1, 0, 1, 2, "a.dat: failed to remove existing file: FAKE removal refused"},
		{"an Abort while another worker waits to ask", "", "x", func(name, _ string) (DownloadConflictAction, error) {
			if name != "a.dat" {
				t.Errorf("asked about %s after an Abort", name)
				return DownloadSkipOnce, nil
			}
			close(asking)
			<-waiting
			return DownloadAbort, nil
		}, false, true, 2, 0, 1, 2, "a.dat: download aborted by user"},
		{"an Abort before another worker replaces its file", "", "x", func(name, _ string) (DownloadConflictAction, error) {
			if name == "a.dat" {
				return DownloadOverwriteOnce, nil
			}
			return DownloadAbort, nil
		}, false, true, 2, 0, 1, 2, "b.dat: download aborted by user"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outDir := t.TempDir()
			if tc.local != "" {
				leftovers(t, filepath.Join(outDir, "myfolder"), tc.local)
			}
			downloadFileFn = func(ctx context.Context, p download.DownloadParams) error {
				if tc.local == "x" {
					return unexpected(ctx, p)
				}
				if tc.flag == "--overwrite" && tc.local == "" {
					return errors.New("connection reset")
				}
				return os.WriteFile(p.LocalPath, []byte("new!"), 0o644)
			}
			removeFile, promptDownloadConflictFn, passing, replaceStep = refuse, tc.ask, nil, func(context.Context) {}
			if tc.removes {
				removeFile = os.Remove
			}
			if tc.workers > 1 {
				asking, waiting = make(chan struct{}), make(chan struct{})
				passing = func() { <-asking; close(waiting) }
				replaceStep = func(ctx context.Context) { close(asking); <-ctx.Done() }
			}

			var result *DownloadResult
			var err error
			said := captureStderr(t, func() {
				result, err = DownloadFolderRecursive(context.Background(), "folder123", "myfolder", outDir,
					tc.flag == "--overwrite", false, tc.flag == "--merge", tc.continueOnError, tc.workers, true, false, client, logger,
					resources.NewManager(resources.Config{AutoScale: true, MaxThreads: 4}))
			})
			if err != nil {
				t.Fatalf("DownloadFolderRecursive: %v", err)
			}
			if result.FilesDownloaded != tc.downloaded || result.FilesSkipped != 0 || result.FilesFailed != tc.failed || result.FilesNotStarted != tc.stopped {
				t.Errorf("counted %d downloaded, %d skipped, %d failed, %d not started; want %d, 0, %d, %d",
					result.FilesDownloaded, result.FilesSkipped, result.FilesFailed, result.FilesNotStarted, tc.downloaded, tc.failed, tc.stopped)
			}
			if !strings.Contains(said, tc.said) || strings.Contains(said, "FAKESIG") {
				t.Errorf("printed %q, want %q", said, tc.said)
			}
			want := tc.local
			if tc.downloaded > 0 {
				want = "new!"
			}
			if got, _ := os.ReadFile(filepath.Join(outDir, "myfolder", "a.dat")); tc.local != "" && string(got) != want {
				t.Errorf("a.dat holds %q, want %q", got, want)
			}
		})
	}

	removeFile, replaceStep = refuse, origStep
	out := t.TempDir()
	leftovers(t, filepath.Join(out, "folder123"), "x")
	var printed string
	var err error
	said := captureStderr(t, func() {
		printed, err = runWithCancel(t, newFoldersCmd(), unexpected, "download-dir", "folder123", "--outdir", out, "--merge", "--max-concurrent", "1")
	})
	if err == nil || !strings.Contains(printed, "Files failed:       1\n") || !strings.Contains(printed, "Not downloaded:     2\n") ||
		!strings.Contains(said, "failed to remove incomplete existing file: FAKE removal refused") {
		t.Errorf("folders download-dir returned %v after printing\n%s%s\nwant it to stop at the first file, fail and say why", err, printed, said)
	}
}

// The error a folder download ends in says how many files failed and names the
// first with its reason, worded and redacted as jobs download does it.
// It is offered as an error report only where that of jobs download is, and not
// for a name the download refuses, a link in the way or a question nobody
// answered.
func TestDownloadFolderRecursive_ErrNamesTheFirstFailure(t *testing.T) {
	origDownload, origMode := downloadFileFn, askFolderDownloadMode
	origFolder, origFile := promptFolderDownloadConflictFn, promptDownloadConflictFn
	t.Cleanup(func() {
		downloadFileFn, askFolderDownloadMode = origDownload, origMode
		promptFolderDownloadConflictFn, promptDownloadConflictFn = origFolder, origFile
	})
	askFolderDownloadMode = func(string) (FolderDownloadMode, error) { return FolderDownloadModePrompt, nil }
	promptFolderDownloadConflictFn = func(string, string) (FolderDownloadConflictAction, error) { return FolderDownloadMergeOnce, nil }
	promptDownloadConflictFn = func(string, string) (DownloadConflictAction, error) { return DownloadAbort, io.EOF }
	downloadFileFn = func(_ context.Context, p download.DownloadParams) error {
		if strings.HasPrefix(filepath.Base(p.LocalPath), "bad") {
			return fmt.Errorf("S3Storage download failed: %w", errors.New("broken at https://example.invalid/b?sig=FAKESIG"))
		}
		return os.WriteFile(p.LocalPath, []byte("new!"), 0o644)
	}

	for _, tc := range []struct {
		name, files string // the remote files' names, in JSON
		inTheWay    func(path string) error
		want        string // "" for no error
		reportable  bool
	}{
		{"nothing", `a.dat`, nil, "", false},
		{"two transfers", `a.dat bad1.dat bad2.dat`, nil, `2 failed, the first: download failed for "bad1.dat" (file F2, storage: S3Storage)` +
			"\n  Step: downloading from storage\n  Cause: broken at https://example.invalid/b?sig=REDACTED\n  Try: ", true},
		{"a name", `a.dat b\t.dat`, nil, `1 failed, the first: file at the top level not downloaded: filename cannot contain a control character: "b\t.dat"`, false},
		{"a link", `a.dat`, func(path string) error { return os.Symlink(t.TempDir(), path) }, "1 failed, the first: refusing to download to ", false},
		{"no answer", `a.dat`, func(path string) error { return os.WriteFile(path, []byte("x"), 0o644) }, "1 failed, the first: a.dat: no answer (end of input)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var entries []string
			for i, name := range strings.Fields(tc.files) {
				entries = append(entries, fmt.Sprintf(`{"type":"file","item":{"id":"F%d","name":"%s","decryptedSize":4,"encodedEncryptionKey":"a2V5","path":"p","pathParts":{"container":"c","path":"p"},"storage":{"id":"S1","storageType":"S3Storage"}}}`, i+1, name))
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"results":[%s]}`, strings.Join(entries, ","))
			}))
			defer server.Close()
			outDir := t.TempDir()
			if tc.inTheWay != nil {
				if err := os.Mkdir(filepath.Join(outDir, "myfolder"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := tc.inTheWay(filepath.Join(outDir, "myfolder", "a.dat")); err != nil {
					t.Skipf("cannot put that there here: %v", err)
				}
			}

			var result *DownloadResult
			var err error
			captureStderr(t, func() {
				result, err = DownloadFolderRecursive(context.Background(), "folder123", "myfolder", outDir, false, false, false, true, 1, true, false,
					api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"}), logging.NewLoggerWithWriter(io.Discard),
					resources.NewManager(resources.Config{AutoScale: true, MaxThreads: 4}))
			})
			if err != nil {
				t.Fatalf("DownloadFolderRecursive: %v", err)
			}
			got := result.Err()
			if tc.want == "" {
				if got != nil {
					t.Errorf("no file failed, and the error is %q", got)
				}
				return
			}
			if want := "some files failed to download: " + tc.want; got == nil || !strings.HasPrefix(got.Error(), want) {
				t.Fatalf("got\n%v\nwant it to begin\n%s", got, want)
			}
			if reportable := reporting.IsReportable(got, reporting.CategoryTransfer); reportable != tc.reportable {
				t.Errorf("reportable %v, want %v", reportable, tc.reportable)
			}
		})
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// captureStderr returns what f writes to os.Stderr.
func captureStderr(t *testing.T, f func()) string {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	defer func(orig *os.File) { os.Stderr = orig }(os.Stderr)
	os.Stderr = file
	f()
	said, _ := os.ReadFile(file.Name())
	return string(said)
}

// A folder download counts a folder it creates, root included, as created, and
// one it merges into as merged: merges used to be counted as creations, and the
// root's count was overwritten by the count of the folders below it.
func TestDownloadFolderRecursive_CountsFolders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if !strings.Contains(r.URL.Path, "/folder123/") {
			fmt.Fprint(w, `{"results":[]}`)
			return
		}
		fmt.Fprint(w, `{"results":[`+
			`{"type":"folder","item":{"id":"d1","name":"new1"}},`+
			`{"type":"folder","item":{"id":"d2","name":"new2"}},`+
			`{"type":"folder","item":{"id":"d3","name":"old1"}},`+
			`{"type":"folder","item":{"id":"d4","name":"old2"}},`+
			`{"type":"folder","item":{"id":"d5","name":"old3"}}]}`)
	}))
	defer server.Close()
	client := api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"})
	origMode, origFolder := askFolderDownloadMode, promptFolderDownloadConflictFn
	t.Cleanup(func() { askFolderDownloadMode, promptFolderDownloadConflictFn = origMode, origFolder })
	askFolderDownloadMode = func(string) (FolderDownloadMode, error) { return FolderDownloadModePrompt, nil }
	promptFolderDownloadConflictFn = func(name, _ string) (FolderDownloadConflictAction, error) {
		if name == "old3" {
			return FolderDownloadSkipOnce, nil
		}
		return FolderDownloadMergeOnce, nil
	}

	for _, tc := range []struct {
		name     string
		existing []string // folders an earlier run left, root first
		created  int
		said     string
	}{
		{"into a new root", nil, 6, "✓ Created 5 local directories\n"},
		{"into an existing tree", []string{"", "old1", "old2", "old3"}, 2, "✓ Handled 5 directories (2 created, 2 merged, 1 skipped)\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outDir := t.TempDir()
			for _, dir := range tc.existing {
				if err := os.MkdirAll(filepath.Join(outDir, "myfolder", dir), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			var result *DownloadResult
			var err error
			var printed string
			captureStderr(t, func() { // the scan's progress line
				printed = captureStdout(t, func() {
					result, err = DownloadFolderRecursive(context.Background(), "folder123", "myfolder", outDir,
						false, false, false, false, 1, true, false, client, logging.NewLoggerWithWriter(io.Discard),
						resources.NewManager(resources.Config{AutoScale: true, MaxThreads: 4}))
				})
			})
			if err != nil {
				t.Fatalf("DownloadFolderRecursive: %v", err)
			}
			if result.FoldersCreated != tc.created || !strings.Contains(printed, tc.said) {
				t.Errorf("counted %d folders created and printed\n%s\nwant %d and %q", result.FoldersCreated, printed, tc.created, tc.said)
			}
		})
	}
}

// The scan's progress line counts everything found so far. Each folder used to
// report its own subtree, so the line read "0 folders" once a subfolder had
// been listed and dropped back as each one finished. A listing that fails ends
// the download before any folder is made, without waiting for another listing
// still out, and so does a cancel.
func TestDownloadFolderRecursive_ScanCountsEverythingFound(t *testing.T) {
	folder := func(id string) string { return `{"type":"folder","item":{"id":"` + id + `","name":"` + id + `"}}` }
	file := func(id string) string {
		return `{"type":"file","item":{"id":"` + id + `","name":"` + id + `.dat","decryptedSize":1}}`
	}
	for _, tc := range []string{"complete", "a listing fails", "cancelled"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case strings.Contains(r.URL.Path, "/folder123/") && tc == "a listing fails":
				fmt.Fprint(w, `{"results":[`+folder("sub")+`,`+folder("waits")+`]}`)
			case strings.Contains(r.URL.Path, "/folder123/"):
				fmt.Fprint(w, `{"results":[`+folder("sub")+`,`+file("a")+`,`+file("b")+`]}`)
			case strings.Contains(r.URL.Path, "/waits/"): // answers only once the scan gives up on it
				select {
				case <-r.Context().Done():
				case <-time.After(time.Minute):
					t.Error("a listing still ran a minute after another had failed")
				}
			case tc == "a listing fails":
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"detail":"FAKE refusal"}`)
			default:
				fmt.Fprint(w, `{"results":[`+file("c")+`,`+file("d")+`,`+file("e")+`]}`)
			}
		}))
		client := api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"})
		ctx, cancel := context.WithCancel(context.Background())
		if tc == "cancelled" {
			cancel()
		}
		outDir := t.TempDir()
		var err error
		said := captureStderr(t, func() {
			captureStdout(t, func() {
				_, err = DownloadFolderRecursive(ctx, "folder123", "myfolder", outDir,
					false, false, true, false, 1, true, false, client, logging.NewLoggerWithWriter(io.Discard),
					resources.NewManager(resources.Config{AutoScale: true, MaxThreads: 4}))
			})
		})
		cancel()
		server.Close()
		if tc != "complete" {
			if _, statErr := os.Stat(filepath.Join(outDir, "myfolder")); err == nil || !os.IsNotExist(statErr) {
				t.Errorf("%s: returned %v, root folder stat %v; want an error and no folder", tc, err, statErr)
			}
			continue
		}
		lines := regexp.MustCompile(`Scanning: \d+ folders, \d+ files`).FindAllString(said, -1)
		if err != nil || len(lines) == 0 || !slices.Contains(lines, "Scanning: 1 folders, 5 files") {
			t.Errorf("returned %v, progress %q; want the whole tree counted", err, lines)
		}
		for _, line := range lines {
			if !strings.HasPrefix(line, "Scanning: 1 folders") {
				t.Errorf("progress %q: the one folder was already found", lines)
				break
			}
		}
	}
}

// "Skip folder" at the prompt for a subfolder leaves it alone with all that is
// in it: no file is downloaded into it, replaced or asked about, and no folder
// is made there. The files beside it are downloaded. A folder the download has
// made itself, for another remote one of its name, is not asked about, and
// neither is a second remote folder of the name of one that was there, skipped
// or merged into.
func TestFoldersDownloadDirLeavesASkippedFolderAlone(t *testing.T) {
	contents := map[string]string{
		"/root/": `{"type":"folder","item":{"id":"data","name":"Data"}},{"type":"folder","item":{"id":"again","name":"Data"}},{"type":"folder","item":{"id":"data2","name":"Data 2"}},` +
			`{"type":"folder","item":{"id":"one","name":"Twice"}},{"type":"folder","item":{"id":"two","name":"Twice"}},` +
			`{"type":"folder","item":{"id":"first","name":"Merged"}},{"type":"folder","item":{"id":"second","name":"Merged"}},{"type":"file","item":{"id":"f1","name":"top.dat"}}`,
		"/data/": `{"type":"folder","item":{"id":"deep","name":"deep"}},{"type":"file","item":{"id":"f2","name":"new.dat"}},{"type":"file","item":{"id":"f3","name":"old.dat","decryptedSize":99}}`,
		"/deep/": `{"type":"file","item":{"id":"f4","name":"d.dat"}}`, "/data2/": `{"type":"file","item":{"id":"f5","name":"beside.dat"}}`,
		"/again/": `{"type":"file","item":{"id":"f8","name":"again.dat"}}`,
		"/one/":   `{"type":"file","item":{"id":"f6","name":"one.dat"}}`, "/two/": `{"type":"file","item":{"id":"f7","name":"two.dat"}}`,
		"/first/": `{"type":"file","item":{"id":"f9","name":"first.dat"}}`, "/second/": `{"type":"file","item":{"id":"f10","name":"second.dat"}}`,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		for id, entries := range contents {
			if strings.Contains(r.URL.Path, id) {
				fmt.Fprint(w, `{"results":[`+entries+`]}`)
			}
		}
	}))
	defer server.Close()
	origMode, origFolder, origFile, origDownload := askFolderDownloadMode, promptFolderDownloadConflictFn, promptDownloadConflictFn, downloadFileFn
	t.Cleanup(func() {
		askFolderDownloadMode, promptFolderDownloadConflictFn, promptDownloadConflictFn, downloadFileFn = origMode, origFolder, origFile, origDownload
	})
	askFolderDownloadMode = func(string) (FolderDownloadMode, error) { return FolderDownloadModePrompt, nil }
	var asked []string
	promptFolderDownloadConflictFn = func(name, _ string) (FolderDownloadConflictAction, error) {
		asked = append(asked, name)
		if name == "Data" {
			return FolderDownloadSkipOnce, nil
		}
		return FolderDownloadMergeOnce, nil
	}
	promptDownloadConflictFn = func(name, _ string) (DownloadConflictAction, error) {
		t.Errorf("asked about %s in a skipped folder", name)
		return DownloadSkipOnce, nil
	}
	downloadFileFn = func(_ context.Context, params download.DownloadParams) error {
		return os.WriteFile(params.LocalPath, []byte("remote"), 0o600)
	}
	outDir := t.TempDir()
	root := filepath.Join(outDir, "ROOT")
	if err := errors.Join(os.MkdirAll(filepath.Join(root, "Data"), 0o755), os.Mkdir(filepath.Join(root, "Merged"), 0o755)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Data", "old.dat"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}

	var result *DownloadResult
	var err error
	captureStderr(t, func() {
		captureStdout(t, func() {
			result, err = DownloadFolderRecursive(context.Background(), "root", "ROOT", outDir, false, false, false, false, 1, true, false,
				api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"}), logging.NewLoggerWithWriter(io.Discard),
				resources.NewManager(resources.Config{AutoScale: true, MaxThreads: 4}))
		})
	})
	if err != nil || result.FilesDownloaded != 6 || result.FilesSkipped != 4 || result.FilesFailed != 0 || result.FilesNotStarted != 0 {
		t.Errorf("result %+v, %v; want 6 files downloaded and 4 skipped", result, err)
	}
	if got := strings.Join(asked, ", "); got != "ROOT, Data, Merged" {
		t.Errorf("asked about %s; want each folder that was there asked about once", got)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "Data", "old.dat")); string(got) != "mine" {
		t.Errorf("the file in the skipped folder now holds %q", got)
	}
	if entries, _ := os.ReadDir(filepath.Join(root, "Data")); len(entries) != 1 {
		t.Errorf("the skipped folder now holds %v, want old.dat alone", entries)
	}
}
