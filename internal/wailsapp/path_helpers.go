package wailsapp

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/rescale/rescale-int/internal/reporting"
	"github.com/rescale/rescale-int/internal/validation"
)

// resolveSafeDownloadPath validates that relativePath stays within baseDir
// and returns the resolved absolute path. Returns error if path escapes baseDir.
func resolveSafeDownloadPath(relativePath, baseDir string) (string, error) {
	localPath, err := validation.ResolvePathInDirectory(relativePath, baseDir)
	if err != nil {
		return "", fmt.Errorf("path traversal rejected: %w", err)
	}
	return localPath, nil
}

// explainMkdirError returns err, why the folder at path could not be made,
// unless a file has its name: then it names that file and what to do about it.
func explainMkdirError(path string, err error) error {
	if info, statErr := os.Stat(path); statErr == nil && !info.IsDir() {
		return reporting.UsageError(fmt.Errorf("a file named %s is in the way in %s; move or rename it, then download again",
			filepath.Base(path), filepath.Dir(path)))
	}
	return err
}

// stripJobIOPrefix removes a leading "Input" or "Output" path segment (the
// platform's job-folder split) from a scanned relative path, so a job folder
// downloads with its files directly under the job folder — matching the
// auto-download layout. Deeper structure is preserved (e.g. "Output/run1/a.dat"
// -> "run1/a.dat"). A bare "Input"/"Output" segment maps to "". Comparison is
// case-insensitive since the platform's casing is not guaranteed. Paths without
// such a prefix are returned unchanged.
func stripJobIOPrefix(relPath string) string {
	if relPath == "" {
		return ""
	}
	// Normalize separators so the split is consistent regardless of how the
	// scanner joined the path on this platform.
	norm := filepath.ToSlash(relPath)
	first := norm
	rest := ""
	if idx := strings.IndexByte(norm, '/'); idx >= 0 {
		first = norm[:idx]
		rest = norm[idx+1:]
	}
	switch strings.ToLower(first) {
	case "input", "output":
		// An Input or Output folder inside one stays: moved up, it could hold
		// the split path a refused file's row keeps.
		if next, _, _ := strings.Cut(rest, "/"); jobIOSplit(next) != "" {
			return relPath
		}
		return filepath.FromSlash(rest)
	default:
		return relPath
	}
}

// jobIOSplit returns "input" or "output" for a name that is one half of a job
// folder's split, and "" for any other.
func jobIOSplit(name string) string {
	if lower := strings.ToLower(name); lower == "input" || lower == "output" {
		return lower
	}
	return ""
}

// jobIOMove returns where flattening puts a scanned file and the half of the
// split it leaves, or the path unchanged and "" for a file it does not move,
// a top-level file named Input or Output among them.
func jobIOMove(relPath string) (string, string) {
	flat := stripJobIOPrefix(relPath)
	if flat == "" || flat == relPath {
		return relPath, ""
	}
	first, _, _ := strings.Cut(filepath.ToSlash(relPath), "/")
	return flat, jobIOSplit(first)
}
