package launch

import (
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The GUI opens for --gui, or for no arguments, and never for --cli, which
// hands the CLI a command line without either flag. Any other argument runs the
// CLI, and a command beside --gui is refused.
func TestMode(t *testing.T) {
	t.Setenv("DISPLAY", ":0")
	for _, tc := range []struct {
		args    string
		gui     bool
		rest    string
		refused string
	}{
		{"", true, "", ""},
		{"--gui", true, "--gui", ""},
		{"--gui --timing", true, "--gui --timing", ""},
		{"--gui jobs list", true, "--gui jobs list", "jobs"},
		{"jobs --gui", true, "jobs --gui", "jobs"},
		{"--cli", false, "", ""},
		{"--cli jobs list --limit 3", false, "jobs list --limit 3", ""},
		{"jobs list --cli", false, "jobs list", ""},
		{"--gui --cli jobs list", false, "jobs list", ""},
		{"--cli --compat sync", false, "--compat sync", ""},
		{"-gui", false, "-gui", ""},
		{"jobs list", false, "jobs list", ""},
		{"daemon run", false, "daemon run", ""},
	} {
		args := append([]string{"rescale-int-gui"}, strings.Fields(tc.args)...)
		gui, rest, err := Mode(args)
		if want := append([]string{"rescale-int-gui"}, strings.Fields(tc.rest)...); gui != tc.gui || !slices.Equal(rest, want) {
			t.Errorf("Mode(%q) = %v, %q; want %v, %q", args, gui, rest, tc.gui, want)
		}
		if refused := err != nil; refused != (tc.refused != "") || refused && !strings.Contains(err.Error(), `"`+tc.refused+`"`) {
			t.Errorf("Mode(%q) returned error %v, want %q refused", args, err, tc.refused)
		}
	}
}

// Only on Linux do no arguments need a display, X11 or Wayland.
func TestModeWithNoArgumentsNeedsADisplay(t *testing.T) {
	t.Setenv("DISPLAY", "")
	for wayland, want := range map[string]bool{"": runtime.GOOS != "linux", "wayland-0": true} {
		t.Setenv("WAYLAND_DISPLAY", wayland)
		if gui, _, err := Mode([]string{"rescale-int-gui"}); gui != want || err != nil {
			t.Errorf("Mode with no arguments, no DISPLAY and WAYLAND_DISPLAY=%q = %v, %v; want %v", wayland, gui, err, want)
		}
	}
}
