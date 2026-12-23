// Package diskspace provides utilities for checking available disk space
// across different operating systems and file systems.
package diskspace

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
)

// InsufficientSpaceError indicates that there is not enough disk space available.
type InsufficientSpaceError struct {
	Path           string
	RequiredBytes  int64
	AvailableBytes int64
}

func (e *InsufficientSpaceError) Error() string {
	requiredMB := float64(e.RequiredBytes) / (1024 * 1024)
	availableMB := float64(e.AvailableBytes) / (1024 * 1024)
	return fmt.Sprintf("insufficient disk space for %s: need %.2f MB, have %.2f MB available",
		e.Path, requiredMB, availableMB)
}

// IsInsufficientSpaceError checks if an error is an InsufficientSpaceError
func IsInsufficientSpaceError(err error) bool {
	_, ok := err.(*InsufficientSpaceError)
	return ok
}

// diskFullWords are how Linux, macOS, Windows and InsufficientSpaceError word a
// full disk or a used-up quota, which macOS spells "disc quota".
var diskFullWords = []string{
	"no space left", "disk full", "out of disk space", "insufficient disk space",
	"not enough space", "enospc", "disk quota", "disc quota",
}

// IsDiskFull reports whether err says that a disk is full or its quota used up:
// the one such check, for the downloads and the error reports. The type decides,
// InsufficientSpaceError's or the system's error number. Words are read only for
// an error that has reached here as text, and never those of a file's path.
func IsDiskFull(err error) bool {
	if err == nil {
		return false
	}
	var insufficient *InsufficientSpaceError
	if errors.As(err, &insufficient) {
		return true
	}
	for _, errno := range diskFullErrnos {
		if errors.Is(err, errno) {
			return true
		}
	}
	var fileErr *fs.PathError
	if errors.As(err, &fileErr) {
		err = fileErr.Err
	}
	text := strings.ToLower(err.Error())
	return slices.ContainsFunc(diskFullWords, func(words string) bool { return strings.Contains(text, words) })
}
