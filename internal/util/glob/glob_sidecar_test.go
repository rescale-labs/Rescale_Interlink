package glob

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A pattern leaves out the resume record and the lock file beside a file, and
// names each on stderr. One with no file beside it is the user's own, and an
// explicitly named one is uploaded as asked.
func TestExpandPatternsLeavesOutUploadSidecars(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"big.dat", "big.dat.upload.resume", "big.dat.upload.lock", "orphan.dat.upload.lock"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stderr, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()
	defer func(orig *os.File) { os.Stderr = orig }(os.Stderr)
	os.Stderr = stderr

	got, err := ExpandPatterns([]string{filepath.Join(dir, "*"), filepath.Join(dir, "big.dat.upload.lock")})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, path := range got {
		names = append(names, filepath.Base(path))
	}
	if want := []string{"big.dat", "orphan.dat.upload.lock", "big.dat.upload.lock"}; !slices.Equal(names, want) {
		t.Errorf("expanded to %v, want %v", names, want)
	}
	said, _ := os.ReadFile(stderr.Name())
	for _, name := range []string{"big.dat.upload.resume", "big.dat.upload.lock"} {
		if !strings.Contains(string(said), "Skipped "+filepath.Join(dir, name)+": ") {
			t.Errorf("stderr %q does not name %s", said, name)
		}
	}
}
