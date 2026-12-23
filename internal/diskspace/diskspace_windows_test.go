package diskspace

import (
	"io/fs"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

// Windows can word these in its own language, so the number has to be enough.
func TestIsDiskFull_WindowsErrorNumbers(t *testing.T) {
	for errno, want := range map[syscall.Errno]bool{
		windows.ERROR_DISK_FULL:           true,
		windows.ERROR_HANDLE_DISK_FULL:    true,
		windows.ERROR_DISK_QUOTA_EXCEEDED: true,
		windows.ERROR_ACCESS_DENIED:       false,
	} {
		if got := IsDiskFull(&fs.PathError{Op: "write", Path: `C:\data\out.dat`, Err: errno}); got != want {
			t.Errorf("IsDiskFull(error %d, %v) = %v, want %v", uint32(errno), errno, got, want)
		}
	}
}
