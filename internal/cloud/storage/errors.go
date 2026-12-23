// Package storage tells a full disk from other download errors, for the
// download orchestrator and the S3 provider.
package storage

import "github.com/rescale/rescale-int/internal/diskspace"

// IsDiskFullError reports whether err is a full disk; see diskspace.IsDiskFull.
func IsDiskFullError(err error) bool { return diskspace.IsDiskFull(err) }
