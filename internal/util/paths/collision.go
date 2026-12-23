// Package paths decides where the files of a download go and what is done about
// what is already there, and replaces files atomically.
package paths

import (
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/rescale/rescale-int/internal/validation"
)

// FileForDownload represents a file to be downloaded with source and destination
// info.
type FileForDownload struct {
	FileID    string // Unique file identifier from Rescale
	Name      string // Original filename
	LocalPath string // Full local destination path
	Size      int64  // File size in bytes

	// Refused is why the file is not downloaded: its caller sets it for a name
	// that gives no safe path, and ResolveCollisions for an ID that cannot be
	// part of one.
	Refused error
	// Renamed is set when the file's ID was added to its local name.
	Renamed bool
}

// LocalName is the name the file is saved under, which its row on the Transfers
// tab shows.
func (f FileForDownload) LocalName() string {
	if f.Renamed {
		return filepath.Base(f.LocalPath)
	}
	return f.Name
}

// ResolveCollisions takes a list of files and ensures all LocalPaths are unique.
// When multiple files have the same LocalPath, each gets the FileID appended
// before the extension to make it unique. On macOS and Windows, whose file
// systems ignore case by default, paths that differ only in case are the same.
// Refused files take no path, and entries that all have one ID are one file,
// which has its path to itself.
//
// Example: Two files named "output.zip" become:
//   - output_ABC123.zip
//   - output_DEF456.zip
//
// This prevents concurrent downloads from corrupting each other when writing
// to the same file path. The names depend on nothing but the files, so a
// download run again finds the ones it already has.
//
// Returns the modified list (same slice, modified in place) and count of files
// that were involved in collisions.
func ResolveCollisions(files []FileForDownload) ([]FileForDownload, int) {
	if len(files) == 0 {
		return files, 0
	}

	key := func(path string) string { return path }
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		key = strings.ToLower
	}

	// Group files by their LocalPath
	pathToIndices := make(map[string][]int)
	for i, f := range files {
		if f.Refused == nil {
			pathToIndices[key(f.LocalPath)] = append(pathToIndices[key(f.LocalPath)], i)
		}
	}

	// Resolve collisions by appending FileID
	collisionCount := 0
	for _, indices := range pathToIndices {
		first := files[indices[0]].FileID
		if !slices.ContainsFunc(indices, func(i int) bool { return files[i].FileID != first }) {
			continue // No collision for this path
		}

		// Multiple files have the same path - resolve by appending FileID
		collisionCount += len(indices)
		for _, idx := range indices {
			f := &files[idx]
			if err := validation.ValidateID(f.FileID); err != nil {
				f.Refused = fmt.Errorf("invalid file ID from API for %s: %w", validation.QuoteUnsafe(f.Name), err)
				continue
			}
			ext := filepath.Ext(f.LocalPath)
			base := f.LocalPath[:len(f.LocalPath)-len(ext)]
			// Insert FileID before extension: "file.zip" -> "file_ABC123.zip",
			// and again while that is another file's own name.
			for {
				base += "_" + f.FileID
				f.LocalPath = base + ext
				if len(pathToIndices[key(f.LocalPath)]) == 0 {
					break
				}
			}
			f.Renamed = true
		}
	}

	return files, collisionCount
}

// CollisionNotice says what ResolveCollisions did, for the user to find the files.
func CollisionNotice(count int) string {
	return fmt.Sprintf("Found %d files with duplicate names. File IDs will be appended to ensure unique downloads.", count)
}
