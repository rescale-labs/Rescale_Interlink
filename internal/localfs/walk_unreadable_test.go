package localfs

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// restrict gives dir mode for the test, and puts the old one back so that the
// test's folder can be removed.
func restrict(t *testing.T, dir string, mode os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a mode does not keep a folder from being read on Windows")
	}
	if err := os.Chmod(dir, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if _, err := os.Stat(filepath.Join(dir, "x")); !os.IsPermission(err) {
		t.Skip("this user reads every folder")
	}
}

// What a walk cannot read is handed on with the files, for the upload to fail
// by name: a folder with the reason, also when a link leads to it, and a file
// that a folder lists but does not let anyone look at. The rest is walked.
func TestWalkReportsWhatItCannotRead(t *testing.T) {
	root := mkTree(t, nil, []string{"locked/x", "listed/x", "listed/sub/x", "ok/a.txt", "z.txt", ".hidden/x"})
	elsewhere := mkTree(t, nil, []string{"locked/x"})
	addSymlinks(t, root, [][2]string{{filepath.Join(elsewhere, "locked"), "link"}})
	restrict(t, filepath.Join(root, "locked"), 0)
	restrict(t, filepath.Join(root, "listed"), 0o444)
	restrict(t, filepath.Join(elsewhere, "locked"), 0)
	restrict(t, filepath.Join(root, ".hidden"), 0)

	want := linkWalk{
		dirs: []string{".hidden", "link", "listed", "locked", "ok"},
		files: []string{".hidden" + cannotRead, "link" + cannotRead, "listed/sub" + cannotRead, "listed/x",
			"locked" + cannotRead, "ok/a.txt", "z.txt"},
		skipped: map[string]string{},
	}
	for name, walk := range map[string]func(*testing.T, string) linkWalk{"WalkStream": streamLinkWalk, "WalkCollect": collectLinkWalk} {
		if got := walk(t, root); !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, want)
		}
	}

	if result, _ := WalkCollect(root, WalkOptions{}); slices.ContainsFunc(result.Files, func(e FileEntry) bool { return e.Name == ".hidden" }) {
		t.Error("a walk without hidden entries reports a hidden folder")
	}
	result, err := WalkCollect(filepath.Join(root, "locked"), WalkOptions{})
	if err != nil || len(result.Files) != 1 || result.Files[0].Path != filepath.Join(root, "locked") {
		t.Fatalf("a walk of an unreadable folder gave %+v (%v), want the folder itself", result, err)
	}
	if reason := result.Files[0].Err; !errors.Is(reason, fs.ErrPermission) || !strings.Contains(reason.Error(), "files in it are not uploaded") {
		t.Errorf("the reason is %q, want the refusal and what it means", reason)
	}
}

// A folder removed while the walk is under way is not there to upload, and is
// no failure.
func TestWalkPassesOverAFolderRemovedMeanwhile(t *testing.T) {
	root := mkTree(t, []string{"gone"}, []string{"z.txt"})
	var result WalkCollectResult
	emit := appendTo(&result)
	err := walker{ctx: context.Background(), emit: func(e FileEntry) error {
		if e.Name == "gone" {
			_ = os.Remove(e.Path)
		}
		return emit(e)
	}}.walkRoot(root)
	if err != nil || len(result.Files) != 1 || result.Files[0].Name != "z.txt" {
		t.Errorf("the walk gave files %+v (%v), want z.txt alone", result.Files, err)
	}
}

// atEachEntry is a walk's context that does something as the walk asks it
// whether to go on, which it does for a root it could not find too.
type atEachEntry struct {
	context.Context
	do func() error
}

func (c atEachEntry) Err() error { return c.do() }

// A walk whose root is gone when it starts, also when it is back later, or by
// the time it ends, or is a file by then, fails: the upload would otherwise pass
// for one of an empty or a smaller folder.
func TestWalkFailsForAMissingRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "root")
	nothing := func() error { return nil }
	for name, tc := range map[string]struct{ start, during func() error }{
		"gone":           {nothing, nothing},
		"gone, but back": {nothing, func() error { return os.MkdirAll(root, 0o755) }},
		"a file":         {func() error { return os.WriteFile(root, nil, 0o644) }, nothing},
		"gone midway":    {func() error { return os.MkdirAll(filepath.Join(root, "a", "b"), 0o755) }, func() error { return os.RemoveAll(root) }},
	} {
		if err := errors.Join(os.RemoveAll(root), tc.start()); err != nil {
			t.Fatal(err)
		}
		w := walker{ctx: atEachEntry{context.Background(), tc.during}, emit: func(FileEntry) error { return nil }}
		if err := w.walkRoot(root); err == nil {
			t.Errorf("%s: the walk returned no error", name)
		}
	}
}

// A folder the system keeps for itself on a volume is passed over when it, or a
// folder in it, cannot be read, whatever the case of its name. One that can be
// read is walked as any folder is, and one the walk starts at is reported.
func TestWalkPassesOverSystemFoldersItCannotRead(t *testing.T) {
	root := mkTree(t, nil, []string{"locked/x", "lost+found/x", "disk/System Volume Information/x", "$RECYCLE.BIN/S-1-5-18/x",
		".Trashes/x", "old/lost+found/a.txt"})
	for _, dir := range []string{"locked", "lost+found", "disk/System Volume Information", "$RECYCLE.BIN/S-1-5-18", ".Trashes"} {
		restrict(t, filepath.Join(root, filepath.FromSlash(dir)), 0)
	}
	want := linkWalk{
		dirs:  []string{"$RECYCLE.BIN", "disk", "locked", "old", "old/lost+found"},
		files: []string{"locked" + cannotRead, "old/lost+found/a.txt"},
		skipped: map[string]string{"lost+found": skipSystemFolder, "disk/System Volume Information": skipSystemFolder,
			"$RECYCLE.BIN/S-1-5-18": skipSystemFolder, ".Trashes": skipSystemFolder},
	}
	for name, walk := range map[string]func(*testing.T, string) linkWalk{"WalkStream": streamLinkWalk, "WalkCollect": collectLinkWalk} {
		if got := walk(t, root); !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, want)
		}
	}
	if result, err := WalkCollect(filepath.Join(root, "lost+found"), WalkOptions{}); err != nil || len(result.Files) != 1 || result.Files[0].Err == nil {
		t.Errorf("a walk of an unreadable system folder gave %+v (%v), want the folder itself", result, err)
	}
}
