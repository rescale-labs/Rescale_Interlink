// Package launch decides from the command line whether the app opens its
// window or runs the CLI.
package launch

import (
	"os"
	"runtime"
	"slices"
)

// Mode reads --gui and --cli, the app's own two flags, from its command line
// args, the program's name included. gui reports whether the app opens its
// window: for --gui, or for no arguments where there is a display to show it
// on. Anything else, subcommands and typos alike, runs the CLI. --cli runs it
// whatever else is there, and rest is then the command line without the two
// flags, which the CLI does not know; otherwise rest is args.
//
// The window reads no arguments. What stands beside --gui is passed over rather
// than refused: on Windows the app has no console, so a refusal would show only
// as a window that does not open.
func Mode(args []string) (gui bool, rest []string) {
	switch {
	case slices.Contains(args, "--cli"):
		return false, slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return arg == "--cli" || arg == "--gui" })
	case slices.Contains(args, "--gui"):
		return true, args
	case len(args) > 1:
		return false, args
	}
	return runtime.GOOS != "linux" || os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "", args
}
