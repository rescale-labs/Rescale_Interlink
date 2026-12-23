package paths

import (
	"errors"
	"strings"
	"testing"
)

func TestResolveCollisions(t *testing.T) {
	tests := []struct {
		name      string
		files     []FileForDownload
		wantCount int
		wantPaths []string
	}{
		{
			name: "no collisions",
			files: []FileForDownload{
				{FileID: "ABC123", Name: "file1.zip", LocalPath: "/dest/file1.zip", Size: 100},
				{FileID: "DEF456", Name: "file2.zip", LocalPath: "/dest/file2.zip", Size: 200},
				{FileID: "GHI789", Name: "file3.zip", LocalPath: "/dest/file3.zip", Size: 300},
			},
			wantCount: 0,
			wantPaths: []string{"/dest/file1.zip", "/dest/file2.zip", "/dest/file3.zip"},
		},
		{
			name: "two duplicates both get the file ID",
			files: []FileForDownload{
				{FileID: "ABC123", Name: "output.zip", LocalPath: "/dest/output.zip", Size: 100},
				{FileID: "DEF456", Name: "output.zip", LocalPath: "/dest/output.zip", Size: 200},
			},
			wantCount: 2,
			wantPaths: []string{"/dest/output_ABC123.zip", "/dest/output_DEF456.zip"},
		},
		{
			name: "three duplicates",
			files: []FileForDownload{
				{FileID: "A", Name: "model.sim", LocalPath: "/out/model.sim", Size: 100},
				{FileID: "B", Name: "model.sim", LocalPath: "/out/model.sim", Size: 200},
				{FileID: "C", Name: "model.sim", LocalPath: "/out/model.sim", Size: 300},
			},
			wantCount: 3,
			wantPaths: []string{"/out/model_A.sim", "/out/model_B.sim", "/out/model_C.sim"},
		},
		{
			name: "only the duplicates are renamed",
			files: []FileForDownload{
				{FileID: "A", Name: "unique.txt", LocalPath: "/dest/unique.txt", Size: 100},
				{FileID: "B", Name: "duplicate.zip", LocalPath: "/dest/duplicate.zip", Size: 200},
				{FileID: "C", Name: "duplicate.zip", LocalPath: "/dest/duplicate.zip", Size: 300},
				{FileID: "D", Name: "another.dat", LocalPath: "/dest/another.dat", Size: 400},
			},
			wantCount: 2,
			wantPaths: []string{"/dest/unique.txt", "/dest/duplicate_B.zip", "/dest/duplicate_C.zip", "/dest/another.dat"},
		},
		{
			name: "no extension still gets the file ID",
			files: []FileForDownload{
				{FileID: "ABC", Name: "README", LocalPath: "/dest/README", Size: 100},
				{FileID: "DEF", Name: "README", LocalPath: "/dest/README", Size: 200},
			},
			wantCount: 2,
			wantPaths: []string{"/dest/README_ABC", "/dest/README_DEF"},
		},
		{
			name: "same name in different directories is not a collision",
			files: []FileForDownload{
				{FileID: "A", Name: "data.txt", LocalPath: "/dest/dir1/data.txt", Size: 100},
				{FileID: "B", Name: "data.txt", LocalPath: "/dest/dir2/data.txt", Size: 200},
			},
			wantCount: 0,
			wantPaths: []string{"/dest/dir1/data.txt", "/dest/dir2/data.txt"},
		},
		{
			name:      "empty list",
			files:     []FileForDownload{},
			wantCount: 0,
			wantPaths: []string{},
		},
		{
			name: "single file",
			files: []FileForDownload{
				{FileID: "ABC", Name: "single.zip", LocalPath: "/dest/single.zip", Size: 100},
			},
			wantCount: 0,
			wantPaths: []string{"/dest/single.zip"},
		},
		{
			name: "multiple dots keep only the last extension",
			files: []FileForDownload{
				{FileID: "A", Name: "data.tar.gz", LocalPath: "/dest/data.tar.gz", Size: 100},
				{FileID: "B", Name: "data.tar.gz", LocalPath: "/dest/data.tar.gz", Size: 200},
			},
			wantCount: 2,
			wantPaths: []string{"/dest/data.tar_A.gz", "/dest/data.tar_B.gz"},
		},
		{
			// As a folder holds them once an earlier download is uploaded to it.
			name: "a file already named what a duplicate would get keeps its name",
			files: []FileForDownload{
				{FileID: "A", Name: "out.dat", LocalPath: "/dest/out.dat", Size: 100},
				{FileID: "B", Name: "out.dat", LocalPath: "/dest/out.dat", Size: 200},
				{FileID: "C", Name: "out_A.dat", LocalPath: "/dest/out_A.dat", Size: 100},
			},
			wantCount: 2,
			wantPaths: []string{"/dest/out_A_A.dat", "/dest/out_B.dat", "/dest/out_A.dat"},
		},
		{
			// As the next listing, with one entry for it, names it.
			name: "a file listed twice is one file and keeps its name",
			files: []FileForDownload{
				{FileID: "A", Name: "out.dat", LocalPath: "/dest/out.dat", Size: 100},
				{FileID: "A", Name: "out.dat", LocalPath: "/dest/out.dat", Size: 100},
			},
			wantCount: 0,
			wantPaths: []string{"/dest/out.dat", "/dest/out.dat"},
		},
		{
			name: "a file listed twice beside another of its name",
			files: []FileForDownload{
				{FileID: "A", Name: "out.dat", LocalPath: "/dest/out.dat", Size: 100},
				{FileID: "A", Name: "out.dat", LocalPath: "/dest/out.dat", Size: 100},
				{FileID: "B", Name: "out.dat", LocalPath: "/dest/out.dat", Size: 200},
			},
			wantCount: 3,
			wantPaths: []string{"/dest/out_A.dat", "/dest/out_A.dat", "/dest/out_B.dat"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, count := ResolveCollisions(tt.files)

			if count != tt.wantCount {
				t.Errorf("collisions = %d, want %d", count, tt.wantCount)
			}
			if len(result) != len(tt.wantPaths) {
				t.Fatalf("result has %d items, want %d", len(result), len(tt.wantPaths))
			}
			for i, want := range tt.wantPaths {
				if result[i].LocalPath != want {
					t.Errorf("result[%d].LocalPath = %s, want %s", i, result[i].LocalPath, want)
				}
			}
		})
	}
}

// A refused file takes no path from the others, and an ID that cannot be part of
// a file name gets its file refused instead of a path.
func TestResolveCollisionsRefuses(t *testing.T) {
	files := []FileForDownload{
		{FileID: "A", Name: "out.dat", LocalPath: "/dest/out.dat"},
		{FileID: "B", Name: "out.dat", LocalPath: "/dest/out.dat", Refused: errors.New("why")},
		{FileID: "C", Name: "two.dat", LocalPath: "/dest/two.dat"},
		{FileID: "../D", Name: "two.dat", LocalPath: "/dest/two.dat"},
	}
	ResolveCollisions(files)
	if files[0].LocalPath != "/dest/out.dat" || files[0].Renamed {
		t.Errorf("a file beside a refused one of its name went to %s", files[0].LocalPath)
	}
	if files[2].LocalPath != "/dest/two_C.dat" || !files[2].Renamed || files[2].Refused != nil {
		t.Errorf("a duplicate went to %s, refused %v; want its ID in its name", files[2].LocalPath, files[2].Refused)
	}
	if err := files[3].Refused; err == nil || !strings.Contains(err.Error(), "invalid file ID from API for two.dat") {
		t.Errorf("an ID with a path in it: %v at %s, want the file refused", err, files[3].LocalPath)
	}
}
