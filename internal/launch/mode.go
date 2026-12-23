// Package launch decides from the command line whether the app opens its
// window or runs the CLI.
package launch

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
)

// Mode reads --gui and --cli, the app's own two flags, from its command line
// args, the program's name included. gui reports whether the app opens its
// window: for --gui, or for no arguments where there is a display to show it
// on. Anything else, subcommands and typos alike, runs the CLI. --cli runs it
// whatever else is there, and rest is then the command line without the two
// flags, which the CLI does not know; otherwise rest is args.
//
// The window runs no command, so one typed with --gui is an error rather than
// left undone without a word.
func Mode(args []string) (gui bool, rest []string, err error) {
	switch {
	case slices.Contains(args, "--cli"):
		return false, slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return arg == "--cli" || arg == "--gui" }), nil
	case slices.Contains(args, "--gui"):
		for _, arg := range args[1:] {
			if !strings.HasPrefix(arg, "-") {
				return true, args, fmt.Errorf("--gui opens the app's window, which runs no command, so %q would be ignored; leave out --gui to run it", arg)
			}
		}
		return true, args, nil
	case len(args) > 1:
		return false, args, nil
	}
	return runtime.GOOS != "linux" || os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "", args, nil
}
