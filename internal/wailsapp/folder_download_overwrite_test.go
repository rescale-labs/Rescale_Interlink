package wailsapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Overwrite replaces a folder downloaded before, and nothing else: a file with
// the folder's name is left as it is, and that folder's download fails,
// saying why.
func TestFolderDownloadOverwriteLeavesASameNamedFile(t *testing.T) {
	a, _ := flattenApp(t, nil, nil)
	dest := t.TempDir()
	file := filepath.Join(dest, "FOLDER")
	if err := os.WriteFile(file, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := a.StartFolderDownload("root", "FOLDER", dest, "overwrite")
	for _, want := range []string{"Failed to create root folder", "a file named FOLDER is in the way", "move or rename it"} {
		if !strings.Contains(result.Error, want) {
			t.Errorf("StartFolderDownload returned error %q, want it to say %q", result.Error, want)
		}
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "keep" {
		t.Errorf("the file named like the folder holds %q (%v), want it left as it was", got, err)
	}
}
