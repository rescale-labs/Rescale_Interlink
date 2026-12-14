package validation

import (
	"runtime"
	"strings"
	"testing"
)

// windowsOnlyNames are names Windows cannot hold as given, and that macOS and
// Linux hold as ordinary files: device names, with or without an extension,
// alternate data streams, the characters < > " | ? *, a trailing dot or space,
// and the colons WRF puts in its output names.
var windowsOnlyNames = []string{
	"CON", "nul", "NUL.txt", "aux .log", "COM1", "LPT²", "CONIN$",
	"a.txt:stream", "trail.", "trail ",
	"a<b.txt", "a>b.txt", `say "hi".txt`, "a|b.txt", "why?.txt", "all*.txt",
	"wrfout_d01_2026-12-12_00:00:00", "met_em.d01.2026-12-12_00:00:00.nc", "FILE:2026-12-12_00",
}

// WindowsNameError refuses each of them on every platform, with the name
// quoted so a trailing space shows, and accepts names that only look like one.
func TestWindowsNameError(t *testing.T) {
	for _, name := range windowsOnlyNames {
		if err := WindowsNameError(name); err == nil || !strings.HasSuffix(err.Error(), ": "+Quote(name)) {
			t.Errorf("WindowsNameError(%q) = %v, want it refused, the name quoted", name, err)
		}
	}
	for _, name := range []string{"file.txt", ".hidden", "CONSOLE.txt", "COM10", "my-NUL.txt", " lead.txt"} {
		if err := WindowsNameError(name); err != nil {
			t.Errorf("WindowsNameError(%q) = %v, want nil", name, err)
		}
	}
}

// On macOS and Linux they download under their own names, as files and as
// folders on a file's path.
func TestValidateFilename_AcceptsNamesOnlyWindowsCannotHold(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows refuses these names")
	}
	for _, name := range windowsOnlyNames {
		if err := ValidateFilename(name); err != nil {
			t.Errorf("ValidateFilename(%q) = %v, want nil", name, err)
		}
		if _, err := DownloadPath("results", "x.dat", name+"/x.dat"); err != nil {
			t.Errorf("DownloadPath under %q: %v, want it placed", name, err)
		}
	}
}

// On Windows they are refused, as files and as folders on a file's path.
func TestValidateFilename_RefusesNamesWindowsCannotHold(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows refuses these names")
	}
	for _, name := range windowsOnlyNames {
		if err := ValidateFilename(name); err == nil {
			t.Errorf("ValidateFilename(%q) = nil, want it refused", name)
		}
		if _, err := DownloadPath("results", "x.dat", name+"/x.dat"); err == nil {
			t.Errorf("DownloadPath under %q placed the file, want it refused", name)
		}
	}
}
