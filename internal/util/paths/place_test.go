package paths

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Where the ways to download differ over what is in a file's way, each by its
// policy. The scenario table (internal/downloadtest) runs them for real; this
// is the decision alone.
func TestDecide(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	if err := os.Mkdir(at("folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(at("file"), []byte("four"), 0o644); err != nil {
		t.Fatal(err)
	}
	const missing, keep, there, refused = "missing", "keep", "there", "refused"
	for _, tc := range []struct {
		name, local string
		size        int64
		policy      Policy
		path, want  string // want: what of missing, keep, there and refused it is
	}{
		{"nothing there", "none", 4, CLI, "none", missing},
		{"a folder, the CLI", "folder", 4, CLI, "folder.file", missing},
		{"a folder, a file selected in the app", "folder", 4, AppFile, filepath.Join("folder", "name"), missing},
		{"a folder, a folder download in the app", "folder", 4, AppFolder, "folder", refused},
		{"a folder, compat mode", "folder", 4, Compat, "folder", refused},
		{"a folder, auto-download", "folder", 4, AutoDownload, "folder", refused},
		{"a file of the size, compat mode", "file", 4, Compat, "file", keep},
		{"a file of the size, a folder download in the app", "file", 4, AppFolder, "file", keep},
		{"a file of another size, compat mode", "file", 5, Compat, "file", there},
		{"a file of the size, the CLI", "file", 4, CLI, "file", there},
		{"a file of the size, auto-download", "file", 4, AutoDownload, "file", there},
		{"a file of the size, a file selected in the app", "file", 4, AppFile, "file", there},
	} {
		d, err := tc.policy.Decide(FileForDownload{Name: "name", LocalPath: at(tc.local), Size: tc.size})
		got := missing
		switch {
		case err != nil:
			got = refused
		case d.Keep:
			got = keep
		case d.There != nil:
			got = there
		}
		if got != tc.want || d.Path != at(tc.path) {
			t.Errorf("%s: %s at %s (%v), want %s at %s", tc.name, got, d.Path, err, tc.want, at(tc.path))
		}
	}

	reason := errors.New("why")
	if _, err := CLI.Decide(FileForDownload{LocalPath: at("none"), Refused: reason}); err != reason {
		t.Errorf("a file its caller refused: %v, want its reason", err)
	}
}

// A local file stands in for the download only at the remote file's size, so a
// partial or corrupt leftover is never accepted; with no size known, being
// there is enough.
func TestSameSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	for _, tc := range []struct {
		onDisk, expected int64
		want             bool
	}{{1024, 1024, true}, {512, 1024, false}, {2048, 1024, false}, {0, 1024, false}, {512, 0, true}} {
		if err := os.WriteFile(path, make([]byte, tc.onDisk), 0o644); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := SameSize(info, tc.expected); got != tc.want {
			t.Errorf("%d bytes on disk, %d expected: %v, want %v", tc.onDisk, tc.expected, got, tc.want)
		}
	}
}
