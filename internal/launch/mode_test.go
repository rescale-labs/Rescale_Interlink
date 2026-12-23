package launch

import (
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The GUI opens for --gui, whatever stands beside it, or for no arguments, and
// never for --cli, which hands the CLI a command line without either flag. Any
// other argument runs the CLI.
func TestMode(t *testing.T) {
	t.Setenv("DISPLAY", ":0")
	for _, tc := range []struct {
		args string
		gui  bool
		rest string
	}{
		{"", true, ""},
		{"--gui", true, "--gui"},
		{"--gui --timing", true, "--gui --timing"},
		{"--gui --config x.csv", true, "--gui --config x.csv"},
		{"--gui jobs list", true, "--gui jobs list"},
		{"jobs --gui", true, "jobs --gui"},
		{"--cli", false, ""},
		{"--cli jobs list --limit 3", false, "jobs list --limit 3"},
		{"jobs list --cli", false, "jobs list"},
		{"--gui --cli jobs list", false, "jobs list"},
		{"--cli --compat sync", false, "--compat sync"},
		{"files upload -- --cli data.dat", false, "files upload -- --cli data.dat"},
		{"files upload -- --gui", false, "files upload -- --gui"},
		{"--cli files upload -- --cli", false, "files upload -- --cli"},
		{"-gui", false, "-gui"},
		{"jobs list", false, "jobs list"},
		{"daemon run", false, "daemon run"},
	} {
		args := append([]string{"rescale-int-gui"}, strings.Fields(tc.args)...)
		gui, rest := Mode(args)
		if want := append([]string{"rescale-int-gui"}, strings.Fields(tc.rest)...); gui != tc.gui || !slices.Equal(rest, want) {
			t.Errorf("Mode(%q) = %v, %q; want %v, %q", args, gui, rest, tc.gui, want)
		}
	}
}

// Only on Linux do no arguments need a display, X11 or Wayland.
func TestModeWithNoArgumentsNeedsADisplay(t *testing.T) {
	t.Setenv("DISPLAY", "")
	for wayland, want := range map[string]bool{"": runtime.GOOS != "linux", "wayland-0": true} {
		t.Setenv("WAYLAND_DISPLAY", wayland)
		if gui, _ := Mode([]string{"rescale-int-gui"}); gui != want {
			t.Errorf("Mode with no arguments, no DISPLAY and WAYLAND_DISPLAY=%q = %v, want %v", wayland, gui, want)
		}
	}
}
