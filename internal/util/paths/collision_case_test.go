package paths

import (
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// Names that differ only in case are one file on macOS and Windows, so there
// both get their file ID, each keeping its own spelling; elsewhere they are
// two files and keep their names.
func TestResolveCollisionsFoldsCaseWhereTheFileSystemDoes(t *testing.T) {
	files := []FileForDownload{
		{FileID: "A", Name: "Result.dat", LocalPath: filepath.Join("dest", "Result.dat")},
		{FileID: "B", Name: "result.dat", LocalPath: filepath.Join("dest", "result.dat")},
		{FileID: "C", Name: "other.dat", LocalPath: filepath.Join("dest", "other.dat")},
	}
	want, wantCount := []string{filepath.Join("dest", "Result.dat"), filepath.Join("dest", "result.dat")}, 0
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		want, wantCount = []string{filepath.Join("dest", "Result_A.dat"), filepath.Join("dest", "result_B.dat")}, 2
	}
	want = append(want, filepath.Join("dest", "other.dat"))

	result, count := ResolveCollisions(files)

	var got []string
	for _, f := range result {
		got = append(got, f.LocalPath)
	}
	if count != wantCount || !slices.Equal(got, want) {
		t.Errorf("on %s: %d collisions, paths %q; want %d, %q", runtime.GOOS, count, got, wantCount, want)
	}
}
