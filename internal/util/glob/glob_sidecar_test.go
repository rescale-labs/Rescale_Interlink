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

// A pattern whose only matches are resume and lock files is refused as one
// that matches nothing is, saying why; one that also matches the file beside
// them expands to that file.
func TestExpandPatternsRefusesAPatternOfOnlyUploadSidecars(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"big.dat", "big.dat.upload.resume", "big.dat.upload.lock"} {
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

	sidecars := filepath.Join(dir, "*.upload.*")
	got, err := ExpandPatterns([]string{sidecars})
	if err == nil || !strings.Contains(err.Error(), "no files match pattern: "+sidecars+" (its only matches are resume and lock files") {
		t.Errorf("expanded to %v with error %v, want the pattern refused", got, err)
	}

	got, err = ExpandPatterns([]string{filepath.Join(dir, "big.dat*")})
	if err != nil || !slices.Equal(got, []string{filepath.Join(dir, "big.dat")}) {
		t.Errorf("expanded to %v with error %v, want big.dat alone", got, err)
	}
}

// A name that holds a bracket and names a file is that file, not a pattern: a
// shell hands over such names for an unquoted pattern, and a folder's own name
// may hold one. Read as a pattern, "proj [v2]/a.dat" is the file in "proj v".
func TestExpandPatternsTakesAnExistingNameAsWritten(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "proj [v2]")
	for _, f := range []string{filepath.Join(dir, "a.dat"), filepath.Join(dir, "run[1].dat"), filepath.Join(dir, "run1.dat"),
		filepath.Join(root, "proj v", "a.dat")} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{filepath.Join(dir, "a.dat"), filepath.Join(dir, "run[1].dat")}
	if got, err := ExpandPatterns(want); err != nil || !slices.Equal(got, want) {
		t.Errorf("ExpandPatterns(%q) = %q, %v; want the two files named", want, got, err)
	}
}
