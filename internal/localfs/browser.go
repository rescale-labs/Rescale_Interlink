// Package localfs provides local filesystem abstractions for shared use by CLI and GUI.
package localfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rescale/rescale-int/internal/cloud/state"
	"github.com/rescale/rescale-int/internal/constants"
)

// ancestryMap tracks the chain of real directory identities from root
// to the current walk position. It uses a depth-indexed map: when entering a
// directory at depth D, entries at depth >= D are removed (they belong to a
// previous sibling branch). This ensures only true ancestors are tracked,
// not previously-visited siblings — preventing false cycle detection.
// Negative depths hold every folder that contains the root or a followed
// link's target (see below), since a link into one would repeat the walk too.
//
// Example: walking root/a/sub then root/b/link -> root/a/sub:
//   - At root/a: map = {0: root, 1: a}
//   - At root/a/sub: map = {0: root, 1: a, 2: sub}
//   - At root/b: trim >= 1 → map = {0: root}, then add {1: b}
//   - At root/b/link -> root/a/sub: check if a/sub is in map → NO (only root, b) → not a cycle ✓
type ancestryMap struct {
	entries map[int]dirIdentity
}

func newAncestryMap() *ancestryMap {
	return &ancestryMap{entries: make(map[int]dirIdentity)}
}

// trimTo removes all entries at depth >= d. Used before a link or a directory
// at depth d is checked or recorded, so that sibling real directories don't
// cause false cycle detection.
func (a *ancestryMap) trimTo(depth int) {
	for d := range a.entries {
		if d >= depth {
			delete(a.entries, d)
		}
	}
}

// contains reports whether id is on the chain: a folder the walk is inside, or
// one that contains it.
func (a *ancestryMap) contains(id dirIdentity) bool {
	for _, existing := range a.entries {
		if existing == id {
			return true
		}
	}
	return false
}

// below returns the chain for a walk that starts at dir, a real path: dir at
// depth 0, then each folder that contains dir, then the current chain, at
// depths the new walk never trims. A link to any of them would walk dir, or a
// folder on the chain, again. An empty dir (a root that did not resolve) adds
// no folders. The caller's chain is not changed.
func (a *ancestryMap) below(dir string) *ancestryMap {
	child := newAncestryMap()
	for parent := ""; dir != parent; dir, parent = filepath.Dir(dir), dir {
		if info, err := os.Stat(dir); err == nil {
			if id, ok := getDirIdentity(info); ok {
				child.entries[-len(child.entries)] = id
			}
		}
	}
	for _, id := range a.entries {
		child.entries[-len(child.entries)] = id
	}
	return child
}

// realPath is p made absolute, with every link in it resolved.
func realPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// followLink resolves a link met at depth by a walk that follows links, to
// wherever it points. It returns the target's real path and Stat info.
// Otherwise reason says why the link is left out: it is broken, or its target
// is a directory on the chain being walked, or one containing it, which would
// walk that directory again.
func followLink(path string, ancestry *ancestryMap, depth int) (target string, info os.FileInfo, reason string) {
	target, err := realPath(path)
	if err == nil {
		info, err = os.Stat(target)
	}
	switch {
	case err != nil:
		return "", nil, skipBroken
	case !info.IsDir():
		return target, info, ""
	}
	id, ok := getDirIdentity(info)
	if !ok {
		return "", info, skipNoDirLink
	}
	ancestry.trimTo(depth)
	if ancestry.contains(id) {
		return "", info, skipCycle
	}
	return target, info, ""
}

// skippedLink is the entry a walk reports for a link it leaves out. target is
// the link's Stat info, nil when the link is broken.
func skippedLink(path string, target os.FileInfo, reason string) FileEntry {
	return FileEntry{
		Path: path, Name: filepath.Base(path), IsDir: target != nil && target.IsDir(),
		IsSymlink: true, SkipReason: reason,
	}
}

// emitSkipped non-blockingly delivers an entry to the streaming-walk
// "skipped" channel, dropping the entry if the channel is full or the
// caller has cancelled. The channel is informational; missing one
// notification is preferable to stalling a long-running walk.
func emitSkipped(ctx context.Context, skipped chan<- FileEntry, entry FileEntry) {
	if skipped == nil {
		return
	}
	select {
	case skipped <- entry:
	case <-ctx.Done():
	default:
		// Channel full — drop the notification.
	}
}

func shouldProbeResolvedDirectory(mode fs.FileMode, isDir bool) bool {
	// Windows junctions can appear as non-directories with irregular mode bits.
	// Regular files should stay on the hot path without an extra Stat call.
	return !isDir && !mode.IsRegular()
}

// FileEntry represents a file or directory in the local filesystem.
type FileEntry struct {
	Path      string    // Full path to the file
	Name      string    // Base name of the file
	Size      int64     // Size in bytes (0 for directories, target size for symlinks)
	IsDir     bool      // True if this is a directory (or symlink to directory)
	ModTime   time.Time // Last modification time
	IsSymlink bool      // True if this is a symbolic link

	// SkipReason says why a walk that follows links left this entry out.
	SkipReason string

	// Err says why a walk could not read this folder. What is in it is
	// missing from the walk, so the upload has to fail it.
	Err error
}

// SkipMessage says that a walk left the entry out, and why, naming it as path.
func (e FileEntry) SkipMessage(path string) string {
	kind := ""
	switch {
	case e.IsSymlink:
		kind = "link "
	case e.IsDir:
		kind = "folder "
	}
	return fmt.Sprintf("Skipped %s%s: %s", kind, path, e.SkipReason)
}

// The reasons a walk that follows links gives for one it does not follow.
const (
	skipBroken    = "its target is missing or cannot be read"
	skipCycle     = "it leads back into a folder that contains it"
	skipNoDirLink = "links to folders are not followed on Windows"
)

// systemFolders are the folders, in lower case, that an operating system keeps
// for itself on each volume. An ordinary user can rarely read them, so counting
// them as failures would fail every upload of a whole volume.
var systemFolders = []string{
	"lost+found",                // Linux: what a file system check recovered
	"system volume information", // Windows: restore points and the search index
	"$recycle.bin",              // Windows: deleted files, in a folder for each user
	".trashes",                  // macOS: deleted files, in a folder for each user
	".spotlight-v100",           // macOS: the search index
	".fseventsd",                // macOS: a record of the volume's changes
	".documentrevisions-v100",   // macOS: earlier versions of documents
	".temporaryitems",           // macOS: temporary files of applications
}

// skipSystemFolder is the reason a walk gives for a system folder it cannot read.
const skipSystemFolder = "it belongs to the system and cannot be read"

// IsSystemFolder reports whether rel, a folder's path below the one a walk
// started at, is a system folder or in one, as another user's part of the
// recycle bin is.
func IsSystemFolder(rel string) bool {
	return slices.ContainsFunc(strings.Split(rel, string(filepath.Separator)), func(name string) bool {
		return slices.Contains(systemFolders, strings.ToLower(name))
	})
}

// cannotList reports whether the folder at path is there and cannot be read.
func cannotList(path string) bool {
	dir, err := os.Open(path)
	if err == nil {
		defer dir.Close()
		_, err = dir.Readdirnames(1)
	}
	return err != nil && err != io.EOF && !errors.Is(err, fs.ErrNotExist)
}

// UnreadableFolder is the error of a folder whose reading failed with err.
func UnreadableFolder(err error) error {
	return fmt.Errorf("cannot read this folder, so files in it are not uploaded: %w (make it readable, then upload again)", err)
}

// SkipUploadSidecar is the reason a walk, or a file pattern, gives for leaving
// out an upload's resume record or lock file (state.IsUploadSidecar). Rerunning
// an interrupted folder upload is how it resumes, and that rerun would
// otherwise send Interlink's own files as the user's.
const SkipUploadSidecar = "it is the resume or lock file Interlink keeps for the file beside it"

// entryInfo is a helper struct for ListDirectoryEx internal use.
type entryInfo struct {
	entry     os.DirEntry
	fullPath  string
	info      os.FileInfo
	isSymlink bool
}

// ListDirectoryExOptions configures the behavior of ListDirectoryEx.
type ListDirectoryExOptions struct {
	// IncludeHidden includes hidden files (starting with .) in results.
	IncludeHidden bool

	// Timeout is the maximum duration for the directory read operation.
	// Zero means no timeout (use context deadline instead).
	Timeout time.Duration
}

// ListDirectoryEx returns the contents of a directory with extended options.
//
// The app's local file browser lists folders with it. It handles:
//   - Context cancellation and timeout
//   - Hidden file filtering
//   - Symlinks, each listed with its target's kind, size and time, or its own
//     when the target cannot be read
func ListDirectoryEx(ctx context.Context, path string, opts ListDirectoryExOptions) ([]FileEntry, error) {
	// Apply timeout if specified
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	// Read directory in a goroutine for timeout protection
	type readResult struct {
		entries []os.DirEntry
		err     error
	}
	resultChan := make(chan readResult, 1)

	go func() {
		entries, err := os.ReadDir(path)
		resultChan <- readResult{entries: entries, err: err}
	}()

	// Wait for result or context cancellation
	var entries []os.DirEntry
	select {
	case result := <-resultChan:
		if result.err != nil {
			return nil, result.err
		}
		entries = result.entries
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	// First pass: filter entries and build FileEntry slice
	var filtered []entryInfo
	var symlinkIndices []int

	for _, entry := range entries {
		name := entry.Name()

		// Filter hidden files
		if !opts.IncludeHidden && IsHiddenName(name) {
			continue
		}

		fullPath := filepath.Join(path, name)

		// Get file info (uses cached info from DirEntry, fast)
		info, err := entry.Info()
		if err != nil {
			// Skip entries we can't stat
			continue
		}

		// Check if symlink
		isSymlink := entry.Type()&os.ModeSymlink != 0

		ei := entryInfo{
			entry:     entry,
			fullPath:  fullPath,
			info:      info,
			isSymlink: isSymlink,
		}

		if isSymlink {
			symlinkIndices = append(symlinkIndices, len(filtered))
		}

		filtered = append(filtered, ei)
	}

	// Second pass: resolve the symlinks in parallel
	if len(symlinkIndices) > 0 {
		resolveSymlinksParallel(ctx, filtered, symlinkIndices)
	}

	// Build result
	result := make([]FileEntry, len(filtered))
	for i, ei := range filtered {
		isDir := ei.entry.IsDir()
		// A resolved symlink's info is its target's
		if ei.isSymlink {
			isDir = ei.info.IsDir()
		}

		result[i] = FileEntry{
			Path:      ei.fullPath,
			Name:      ei.entry.Name(),
			Size:      ei.info.Size(),
			IsDir:     isDir,
			ModTime:   ei.info.ModTime(),
			IsSymlink: ei.isSymlink,
		}
	}

	return result, nil
}

// resolveSymlinksParallel resolves symlinks in parallel using a worker pool.
// Updates the info field of entryInfo in-place for symlinks.
func resolveSymlinksParallel(ctx context.Context, entries []entryInfo, symlinkIndices []int) {
	workerCount := min(constants.SymlinkWorkerCount, len(symlinkIndices))

	// Create job channel
	jobs := make(chan int, len(symlinkIndices))
	for _, idx := range symlinkIndices {
		jobs <- idx
	}
	close(jobs)

	// Start workers
	var wg sync.WaitGroup
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case idx, ok := <-jobs:
					if !ok {
						return
					}
					// Resolve symlink target with os.Stat (follows symlinks)
					info, err := os.Stat(entries[idx].fullPath)
					if err == nil {
						entries[idx].info = info
					}
					// On error, keep original cached info (shows as broken symlink)
				}
			}
		}()
	}

	wg.Wait()
}

// WalkStream walks a directory tree and streams entries through separate channels
// for directories and files. Unlike WalkCollect which returns all results at once,
// WalkStream enables pipelined processing where folder creation can begin while
// the walk is still discovering files.
//
// Avoids loading all files into memory before uploads start. It is the same
// walk as WalkCollect (see walker), so both see the same entries.
//
// Ordering is guaranteed per channel, never across channels. filepath.WalkDir
// visits entries in lexical order, parents before children, and reads through
// os.ReadDir, which sorts — so dirChan delivers every directory after the parent
// it will be created under, whatever order the filesystem itself returns entries
// in. CreateFolderStructureStreaming relies on that to keep its pending-parent
// buffer small.
//
// dirChan and fileChan are independent, so a consumer reading both concurrently
// observes an arbitrary interleaving of the two and must not assume a directory
// arrives before the files inside it. The folder-upload orchestrator buffers
// files whose parent folder is not mapped yet for exactly this reason.
//
// All channels are closed when the walk completes. Errors are sent to errChan
// (buffered at 1). Context cancellation stops the walk and closes all channels.
//
// A folder that cannot be read arrives on fileChan too, with Err set: like a
// file that cannot be read, it is the upload's to fail.
//
// skippedChan receives entries that the walker chose not to descend into and
// not to emit as a file or directory: links it does not follow (see
// followLink), Windows reparse-point junctions, an upload's resume and lock
// files, and system folders it cannot read (see systemFolders). Each entry has
// a SkipReason, and IsSymlink=true when it is a link, with IsDir reflecting the
// target type when there is a target. Consumers should report these to the user
// so that "missing files" cases are visible rather than silent.
func WalkStream(ctx context.Context, root string, opts WalkOptions) (
	dirChan <-chan FileEntry,
	fileChan <-chan FileEntry,
	skippedChan <-chan FileEntry,
	errChan <-chan error,
) {
	dirs := make(chan FileEntry, 1000)
	files := make(chan FileEntry, 1000)
	skipped := make(chan FileEntry, 100)
	errs := make(chan error, 1)

	go func() {
		defer close(dirs)
		defer close(files)
		defer close(skipped)
		defer close(errs)

		w := walker{ctx: ctx, opts: opts, emit: sendTo(ctx, dirs, files, skipped)}
		if err := w.walkRoot(root); err != nil && ctx.Err() == nil {
			errs <- err
		}
	}()

	return dirs, files, skipped, errs
}

// sendTo is WalkStream's sink: a directory or a file waits for room on its
// channel, as does an unreadable folder on the files', and an entry left out
// goes through emitSkipped.
func sendTo(ctx context.Context, dirs, files, skipped chan<- FileEntry) func(FileEntry) error {
	return func(e FileEntry) error {
		ch := files
		switch {
		case e.SkipReason != "":
			emitSkipped(ctx, skipped, e)
			return nil
		case e.IsDir && e.Err == nil:
			ch = dirs
		}
		select {
		case ch <- e:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// walker is the one walk behind WalkStream and WalkCollect. It follows links
// to files and directories wherever they point, except a link to a directory
// the walk is inside, or to one containing it, which would walk it again; it
// reports every entry it leaves out, with a SkipReason, and every folder it
// cannot read, with an Err. Cycle detection uses device+inode ancestry tracking
// on Unix. On Windows, links to directories are NOT followed (getDirIdentity
// returns false). Unless opts.IncludeHidden is set, hidden entries are left out
// and a hidden directory is not walked into.
type walker struct {
	ctx  context.Context
	opts WalkOptions
	emit func(FileEntry) error // a directory, a file, an unreadable folder, or an entry left out
}

// walkRoot walks root, whose chain starts with its real path and every
// directory that contains it (ancestryMap.below).
func (w walker) walkRoot(root string) error {
	realRoot, _ := realPath(root)
	if err := w.walk(root, root, newAncestryMap().below(realRoot), false); err != nil {
		return err
	}
	// What is removed during the walk is passed over, so a root that is gone by
	// its end would pass for an empty or a smaller one.
	info, err := os.Stat(root)
	if err == nil && !info.IsDir() {
		err = fmt.Errorf("%s is no longer a folder", root)
	}
	return err
}

// walk walks dir and reports each entry under shown, the path the caller sees
// for dir: the root itself, or the link a followed walk came through, so that
// the orchestrator builds the remote folder structure under the link's name.
// ancestry is this walk's own chain, which it extends with every directory it
// enters. A linked walk also leaves out a directory already on the chain: a
// mount alias or firmlink leads back that way where no link's real path shows
// it. The root's own walk only records its directories: checking them would
// change uploads from a tree holding a bind mount, or a file system that reuses
// inode numbers.
func (w walker) walk(dir, shown string, ancestry *ancestryMap, linked bool) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && path == dir {
			return nil // dir itself is the caller's
		}
		if err := w.ctx.Err(); err != nil {
			return err
		}
		rel, relErr := filepath.Rel(dir, path)
		if relErr != nil {
			return nil
		}
		shownPath := filepath.Join(shown, rel)
		if err != nil {
			if path == dir && errors.Is(err, fs.ErrNotExist) {
				return err // also when it is back by the end of the walk
			}
			return w.unreadable(shownPath, err)
		}
		name := d.Name()

		if !w.opts.IncludeHidden && IsHiddenName(name) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.IsDir() && state.IsUploadSidecar(path) {
			return w.emit(FileEntry{Path: shownPath, Name: name, SkipReason: SkipUploadSidecar})
		}
		if d.IsDir() && IsSystemFolder(rel) && cannotList(path) {
			_ = w.emit(FileEntry{Path: shownPath, Name: name, IsDir: true, SkipReason: skipSystemFolder})
			return filepath.SkipDir
		}

		// Check if symlink using Lstat (doesn't follow symlinks)
		info, err := os.Lstat(path)
		switch {
		case err == nil:
		case d.IsDir():
			if err := w.unreadable(shownPath, err); err != nil {
				return err
			}
			return filepath.SkipDir
		case errors.Is(err, fs.ErrNotExist):
			return nil // removed since its folder was read
		default:
			return w.emit(FileEntry{Path: shownPath, Name: name}) // the upload fails it, saying why
		}
		depth := strings.Count(rel, string(filepath.Separator)) + 1 // dir is depth 0

		if info.Mode()&os.ModeSymlink != 0 {
			target, realInfo, reason := followLink(path, ancestry, depth)
			if reason != "" {
				return w.emit(skippedLink(shownPath, realInfo, reason))
			}
			if realInfo.IsDir() {
				// A directory entry for the link itself, then its target's
				// entries under the link's path.
				if err := w.emit(FileEntry{Path: shownPath, Name: name, Size: realInfo.Size(), IsDir: true,
					ModTime: realInfo.ModTime()}); err != nil {
					return err
				}
				_ = w.walk(target, shownPath, ancestry.below(target), true)
				return nil // not SkipDir: d.IsDir() is false for a link
			}
			info = realInfo // Symlinked file — use real info for size/modtime
		}

		// Defensive: an entry not classified as a directory by Lstat may
		// still resolve to a directory through Stat — e.g. a Windows
		// reparse-point junction whose Lstat mode lacks ModeSymlink (some
		// legacy junctions are tagged ModeIrregular instead). Emitting it
		// as a file would propagate to UploadFile and fail with
		// "cannot upload a directory". Detect, skip, and surface.
		if shouldProbeResolvedDirectory(info.Mode(), d.IsDir()) {
			if realInfo, statErr := os.Stat(path); statErr == nil && realInfo.IsDir() {
				return w.emit(skippedLink(shownPath, realInfo, skipNoDirLink))
			}
		}

		if d.IsDir() {
			if id, ok := getDirIdentity(info); ok {
				if ancestry.trimTo(depth); linked && ancestry.contains(id) {
					_ = w.emit(skippedLink(shownPath, info, skipCycle))
					return filepath.SkipDir
				}
				ancestry.entries[depth] = id
			}
		}
		return w.emit(FileEntry{Path: shownPath, Name: name, Size: info.Size(), IsDir: d.IsDir(),
			ModTime: info.ModTime()})
	})
}

// unreadable reports a folder that reading failed for, unless it was removed
// since its parent was read.
func (w walker) unreadable(path string, err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return w.emit(FileEntry{Path: path, Name: filepath.Base(path), IsDir: true, Err: UnreadableFolder(err)})
}

// WalkCollectResult contains the categorized results of WalkCollect.
type WalkCollectResult struct {
	Directories []FileEntry // All directories found
	Files       []FileEntry // All regular files found, and the unreadable folders, each with its Err
	Symlinks    []FileEntry // The entries the walk left out, each with its SkipReason
}

// WalkCollect walks a directory tree and collects entries into categorized
// slices: the same walk as WalkStream (see walker), returned all at once. This
// is useful when you need to process all files/directories after scanning.
func WalkCollect(root string, opts WalkOptions) (*WalkCollectResult, error) {
	result := &WalkCollectResult{
		Directories: make([]FileEntry, 0),
		Files:       make([]FileEntry, 0),
		Symlinks:    make([]FileEntry, 0),
	}
	err := walker{ctx: context.Background(), opts: opts, emit: appendTo(result)}.walkRoot(root)
	return result, err
}

// appendTo is WalkCollect's sink: each entry goes on the list of its kind.
func appendTo(result *WalkCollectResult) func(FileEntry) error {
	return func(e FileEntry) error {
		switch {
		case e.SkipReason != "":
			result.Symlinks = append(result.Symlinks, e)
		case e.IsDir && e.Err == nil:
			result.Directories = append(result.Directories, e)
		default:
			result.Files = append(result.Files, e)
		}
		return nil
	}
}
