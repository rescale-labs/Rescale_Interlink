package launch

import (
	"os"
	"runtime"
	"testing"
)

// The GUI opens for --gui wherever it is, or for no arguments, and never
// for --cli; any other argument runs the CLI. Only on Linux do no arguments
// need a display, X11 or Wayland.
func TestGUIMode(t *testing.T) {
	t.Setenv("DISPLAY", ":0")
	orig := os.Args
	t.Cleanup(func() { os.Args = orig })
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{nil, true},
		{[]string{"--gui"}, true},
		{[]string{"jobs", "--gui"}, true},
		{[]string{"--cli"}, false},
		{[]string{"--gui", "--cli"}, false},
		{[]string{"-gui"}, false},
		{[]string{"jobs", "list"}, false},
		{[]string{"daemon", "run"}, false},
	} {
		os.Args = append([]string{"rescale-int"}, tc.args...)
		if got := GUIMode(); got != tc.want {
			t.Errorf("GUIMode() with %q = %v, want %v", tc.args, got, tc.want)
		}
	}
	os.Args = []string{"rescale-int"}
	t.Setenv("DISPLAY", "")
	for _, tc := range []struct {
		wayland string
		want    bool
	}{
		{"", runtime.GOOS != "linux"},
		{"wayland-0", true},
	} {
		t.Setenv("WAYLAND_DISPLAY", tc.wayland)
		if got := GUIMode(); got != tc.want {
			t.Errorf("GUIMode() with no arguments, no DISPLAY and WAYLAND_DISPLAY=%q = %v, want %v", tc.wayland, got, tc.want)
		}
	}
}
