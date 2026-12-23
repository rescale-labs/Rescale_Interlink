package paths

import (
	"os"
	"path/filepath"

	"github.com/rescale/rescale-int/internal/validation"
)

// Policy is what one way to download does about what is in a file's way. All of
// them decide through Place, once for the files of a download, and Decide, for
// each file just before it is fetched. Where they differ, the difference is in
// the policies below.
type Policy struct {
	// OnePath leaves files that land on one local path on it. Otherwise each
	// of them gets its file ID in its name.
	OnePath bool
	// Folder is what becomes of a file whose path a folder has.
	Folder FolderInTheWay
	// File is what becomes of a file whose path a local file has.
	File FileInTheWay
}

// The policies.
var (
	// CLI is jobs download, files download and folders download-dir. A local
	// file is for their flags, or the user, to settle.
	CLI = Policy{Folder: SaveBeside, File: CallerDecides}

	// Compat is compat mode. Its scripts look for a file under the name
	// rescale-cli gives it, so no name gets an ID.
	Compat = Policy{OnePath: true, Folder: Refuse, File: KeepSameSize}

	// AppFolder is a folder downloaded in the app and merged into a local one.
	AppFolder = Policy{OnePath: true, Folder: Refuse, File: KeepSameSize}

	// AppFile is a file selected in the app. The transfer service also holds
	// every file to it as its transfer starts, whoever asked for it.
	AppFile = Policy{OnePath: true, Folder: SaveInside, File: Replace}

	// AutoDownload is the daemon. It keeps a local file by its checksum.
	AutoDownload = Policy{OnePath: true, Folder: Refuse, File: CallerDecides}
)

// FolderInTheWay is what becomes of a file whose path a folder has. The folder
// always stays.
type FolderInTheWay int

const (
	Refuse     FolderInTheWay = iota // the file is not downloaded
	SaveBeside                       // it is saved next to the folder, as <name>.file
	SaveInside                       // it is saved in the folder, under its own name
)

// FileInTheWay is what becomes of a file whose path a local file has.
type FileInTheWay int

const (
	Replace       FileInTheWay = iota // the local file is replaced
	KeepSameSize                      // it is kept if it is as long as the remote file, and replaced if not
	CallerDecides                     // Decision.There hands it to the caller
)

// Decision is what becomes of one file that is not refused.
type Decision struct {
	Path  string      // where the file is saved
	Keep  bool        // the local file at Path is the file: there is nothing to download
	There os.FileInfo // the local file at Path when it is not kept; nil when there is none
}

// Place gives each file of one download a local path of its own and returns how
// many it had to rename for that.
func (p Policy) Place(files []FileForDownload) int {
	if p.OnePath {
		return 0
	}
	_, renamed := ResolveCollisions(files)
	return renamed
}

// Decide says where f is saved, or that the local file there stands in for it.
// The error is why f is refused, with Path what it was refused for. A symbolic
// link or special file in its place is refused by every policy and left alone.
//
// It reads the disk, so it is called just before the file is fetched, and before
// anything that would remove, follow or keep what is there.
func (p Policy) Decide(f FileForDownload) (Decision, error) {
	d := Decision{Path: f.LocalPath}
	if f.Refused != nil {
		return d, f.Refused
	}
	// Lstat: a link to a folder is not the folder, and is refused below.
	if info, err := os.Lstat(d.Path); err == nil && info.IsDir() {
		switch p.Folder {
		case SaveBeside:
			d.Path += ".file"
		case SaveInside:
			d.Path = filepath.Join(d.Path, f.Name)
		}
	}
	if err := validation.ValidateDownloadTarget(d.Path); err != nil {
		return d, err
	}
	if info, err := os.Stat(d.Path); err == nil && !info.IsDir() {
		if d.Keep = p.File == KeepSameSize && SameSize(info, f.Size); !d.Keep {
			d.There = info
		}
	}
	return d, nil
}

// SameSize reports whether a file already on disk can stand in for the
// download. Existence alone is not proof: an interrupted or checksum-failed
// earlier attempt leaves a file at the same path, and skipping it would hand the
// user bad data while reporting success. When the expected size is unknown
// (metadata omitted it) existence is all there is to go on.
func SameSize(info os.FileInfo, expectedSize int64) bool {
	return expectedSize <= 0 || info.Size() == expectedSize
}
