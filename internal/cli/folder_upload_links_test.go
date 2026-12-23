package cli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cloud/upload"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/resources"
	"github.com/rescale/rescale-int/internal/transfer/folder"
)

// folders upload-dir uploads a file that a link leads to outside the chosen
// folder, leaves out a link back into the folder's parent and a broken link,
// says so once per link with the reason, and counts them for the summary.
// --sequential scans with BuildDirectoryTree, which finds the same files and
// links; the command itself cannot run here, as it needs an allowlisted API URL.
func TestUploadDir_ReportsLinksLeftOut(t *testing.T) {
	parent, elsewhere := t.TempDir(), t.TempDir()
	root := filepath.Join(parent, "tree")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{"data.txt": root, "beside.txt": parent, "far.txt": elsewhere} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{"far.txt": filepath.Join(elsewhere, "far.txt"), "loop": "..", "broken": "missing"} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Fatalf("symlink %s: %v", link, err)
		}
	}

	origCheck, origUpload := checkFileExistsFn, uploadFileFn
	defer func() { checkFileExistsFn, uploadFileFn = origCheck, origUpload }()
	checkFileExistsFn = func(context.Context, *api.Client, *folder.FolderCache, string, string) (string, bool, error) {
		return "", false, nil
	}
	var mu sync.Mutex
	var uploaded []string
	uploadFileFn = func(_ context.Context, p upload.UploadParams) (*models.CloudFile, error) {
		mu.Lock()
		defer mu.Unlock()
		uploaded = append(uploaded, filepath.Base(p.LocalPath))
		return &models.CloudFile{ID: "file-1"}, nil
	}
	var skipped int
	said := captureStderr(t, func() {
		result, _, err := uploadDirectoryPipelined(context.Background(), nil, folder.NewFolderCache(), root, "root-id", true, 1, 1, false,
			GetLogger(), resources.NewManager(resources.Config{MaxThreads: 1}))
		if err != nil {
			t.Fatal(err)
		}
		skipped = result.SymlinksSkipped
	})
	if skipped != 2 {
		t.Errorf("links skipped = %d, want 2", skipped)
	}
	if slices.Sort(uploaded); !slices.Equal(uploaded, []string{"data.txt", "far.txt"}) {
		t.Errorf("uploaded %v, want data.txt and far.txt", uploaded)
	}
	loop := "it leads back into a folder that contains it"
	if runtime.GOOS == "windows" {
		loop = "links to folders are not followed on Windows"
	}
	for _, want := range []string{
		"Skipped link loop: " + loop + "\n",
		"Skipped link broken: its target is missing or cannot be read\n",
	} {
		if strings.Count(said, want) != 1 {
			t.Errorf("want %q once in:\n%s", want, said)
		}
	}

	_, files, links, err := folder.BuildDirectoryTree(root, true)
	for i := range files {
		files[i] = filepath.Base(files[i])
	}
	if slices.Sort(files); err != nil || !slices.Equal(files, []string{"data.txt", "far.txt"}) || len(links) != 2 {
		t.Errorf("BuildDirectoryTree: files %v, links %v, error %v; want data.txt, far.txt and 2 links", files, links, err)
	}
}
