// Package paths decides where the files of a download go and what is done about
// what is already there, and replaces files atomically.
package paths

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
)

// FileForDownload represents a file to be downloaded with source and destination
// info.
type FileForDownload struct {
	FileID    string // Unique file identifier from Rescale
	Name      string // Original filename
	LocalPath string // Full local destination path
	Size      int64  // File size in bytes

	// Refused is why the file is not downloaded; its caller sets it for a name
	// that gives no safe path.
	Refused error
}

// ResolveCollisions takes a list of files and ensures all LocalPaths are unique.
// When multiple files have the same LocalPath, each gets the FileID appended
// before the extension to make it unique. On macOS and Windows, whose file
// systems ignore case by default, paths that differ only in case are the same.
// Refused files take no path.
//
// Example: Two files named "output.zip" become:
//   - output_ABC123.zip
//   - output_DEF456.zip
//
// This prevents concurrent downloads from corrupting each other when writing
// to the same file path.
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
		if len(indices) <= 1 {
			continue // No collision for this path
		}

		// Multiple files have the same path - resolve by appending FileID
		collisionCount += len(indices)
		for _, idx := range indices {
			f := &files[idx]
			ext := filepath.Ext(f.LocalPath)
			base := f.LocalPath[:len(f.LocalPath)-len(ext)]
			// Insert FileID before extension: "file.zip" -> "file_ABC123.zip"
			f.LocalPath = fmt.Sprintf("%s_%s%s", base, f.FileID, ext)
		}
	}

	return files, collisionCount
}

// CollisionNotice says what ResolveCollisions did, for the user to find the files.
func CollisionNotice(count int) string {
	return fmt.Sprintf("Found %d files with duplicate names. File IDs will be appended to ensure unique downloads.", count)
}
