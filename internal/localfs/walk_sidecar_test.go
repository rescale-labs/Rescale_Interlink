package localfs

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
)

// A folder walk leaves out the resume record, the record being written and the
// lock file beside a file, and reports each with its reason, in both of its
// forms. A file with one of those endings and no file beside it is the user's
// own, and is walked, as is any other ".tmp" file.
func TestWalkLeavesOutUploadSidecars(t *testing.T) {
	root := mkTree(t, nil, []string{
		"big.dat", "big.dat.upload.resume", "big.dat.upload.resume.tmp", "big.dat.upload.lock", "big.dat.tmp",
		"sub/orphan.dat.upload.lock", "sub/orphan.dat.upload.resume.tmp", "sub/run.upload.resume",
	})
	wantFiles := []string{"big.dat", "big.dat.tmp", filepath.Join("sub", "orphan.dat.upload.lock"),
		filepath.Join("sub", "orphan.dat.upload.resume.tmp"), filepath.Join("sub", "run.upload.resume")}
	wantSkipped := []string{"big.dat.upload.lock", "big.dat.upload.resume", "big.dat.upload.resume.tmp"}

	check := func(form string, files, skipped []FileEntry) {
		t.Helper()
		var gotFiles, gotSkipped []string
		for _, e := range files {
			rel, _ := filepath.Rel(root, e.Path)
			gotFiles = append(gotFiles, rel)
		}
		for _, e := range skipped {
			rel, _ := filepath.Rel(root, e.Path)
			gotSkipped = append(gotSkipped, rel)
			if e.SkipReason != SkipUploadSidecar || e.IsSymlink {
				t.Errorf("%s: %s skipped as link=%v for %q", form, rel, e.IsSymlink, e.SkipReason)
			}
		}
		slices.Sort(gotFiles)
		slices.Sort(gotSkipped)
		if !slices.Equal(gotFiles, wantFiles) || !slices.Equal(gotSkipped, wantSkipped) {
			t.Errorf("%s: files %v, skipped %v; want files %v, skipped %v", form, gotFiles, gotSkipped, wantFiles, wantSkipped)
		}
	}

	collected, err := WalkCollect(root, WalkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	check("WalkCollect", collected.Files, collected.Symlinks)

	_, fileChan, skippedChan, errChan := WalkStream(context.Background(), root, WalkOptions{})
	var files, skipped []FileEntry
	for fileChan != nil || skippedChan != nil {
		select {
		case e, ok := <-fileChan:
			if !ok {
				fileChan = nil
				continue
			}
			files = append(files, e)
		case e, ok := <-skippedChan:
			if !ok {
				skippedChan = nil
				continue
			}
			skipped = append(skipped, e)
		}
	}
	if err := <-errChan; err != nil {
		t.Fatal(err)
	}
	check("WalkStream", files, skipped)
}
