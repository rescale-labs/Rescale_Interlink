//go:build windows

package wailsapp

import (
	"runtime"
	"syscall"
	"testing"
	"unsafe"
)

// A second launch brings the first one's window forward, so it has to find a
// window with the title the app gives its own.
func TestASecondLaunchFindsTheAppWindow(t *testing.T) {
	runtime.LockOSThread() // a window belongs to the thread that made it
	defer runtime.UnlockOSThread()
	class, _ := syscall.UTF16PtrFromString("STATIC")
	title, _ := syscall.UTF16PtrFromString(windowTitle())
	hwnd, _, err := user32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(class)),
		uintptr(unsafe.Pointer(title)), 0, 0, 0, 0, 0, 0, 0, 0, 0)
	if hwnd == 0 {
		t.Fatalf("CreateWindowExW: %v", err)
	}
	defer user32.NewProc("DestroyWindow").Call(hwnd)
	if got := findAppWindow(); got != hwnd {
		t.Errorf("found window %#x for the title %q, want %#x", got, windowTitle(), hwnd)
	}
}
