package pathutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/rescale/rescale-int/internal/ipc"
)

// The check writes a file of its own: one already in the folder under the
// name the check uses keeps its contents, and nothing else is left behind.
func TestValidateWritablePath_LeavesAFileAlreadyThereAlone(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, ".interlink_write_test")
	if err := os.WriteFile(existing, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if result := ValidateWritablePath(dir); !result.Reachable {
		t.Fatalf("ValidateWritablePath = %+v, want the folder writable", result)
	}
	if got, err := os.ReadFile(existing); err != nil || string(got) != "keep" {
		t.Errorf("%s holds %q (%v), want it left as it was", existing, got, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("the folder holds %v, want only the file that was there", entries)
	}
}

// A folder that exists but cannot be written to is reported as not writable.
func TestValidateWritablePath_ReadOnlyFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a read-only mode does not stop Windows creating files in a folder")
	}
	if os.Getuid() == 0 {
		t.Skip("root can write to any folder")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if result := ValidateWritablePath(dir); result.Reachable || result.ErrorCode != ipc.CodeDownloadFolderInaccessible {
		t.Errorf("ValidateWritablePath = %+v, want the folder reported as not writable", result)
	}
}
