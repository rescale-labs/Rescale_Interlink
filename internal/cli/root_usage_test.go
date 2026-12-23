package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// The usage text follows a mistake in the flags or arguments typed, below
// cobra's Error: line, and nothing else: below any other failure it buries the
// error.
func TestUsageTextOnlyAfterMistakesAtTheKeyboard(t *testing.T) {
	for _, tt := range []struct {
		args  []string
		usage string // the usage text's first line; "" for none
	}{
		// 'fail' fails with its argument, as a command's run would.
		{[]string{"fail", `download failed for "results.dat" (file abc123, storage: S3Storage)`}, ""},
		{[]string{"fail", "download aborted by user"}, ""},
		{[]string{"fail", `no valid files to download: failed to get file info for abc123: get file info failed: status 404: {"detail":"Not found."}`}, ""},
		{[]string{"jobs", "stop", "--no-such-flag"}, "rescale-int jobs stop [flags]"},
		{[]string{"jobs", "stop"}, "rescale-int jobs stop [flags]"},   // required --job-id not set
		{[]string{"jobs", "watch"}, "rescale-int jobs watch [flags]"}, // the command's own refusal
		{[]string{"jobs", "submit", "--script", "run.sh", "--job-id", "BcDeFg"}, "rescale-int jobs submit [flags]"},
		{[]string{"jobs", "downlaod"}, "rescale-int jobs [command]"},
		{[]string{"no-such-command"}, ""}, // cobra points to --help instead
	} {
		printed := captureStderr(t, func() {
			rootCmd := NewRootCmd() // binds os.Stderr, so it is built inside the capture
			AddCommands(rootCmd)
			rootCmd.PersistentPreRun = nil // replaces process-wide state; not under test
			rootCmd.AddCommand(&cobra.Command{Use: "fail", RunE: func(_ *cobra.Command, args []string) error {
				return errors.New(args[0])
			}})
			rootCmd.SetArgs(tt.args)
			_, _ = executeRoot(rootCmd)
		})
		_, usage, _ := strings.Cut(printed, "\nUsage:\n  ")
		if first, _, _ := strings.Cut(usage, "\n"); !strings.HasPrefix(printed, "Error: ") || first != tt.usage {
			t.Errorf("%q printed\n%s\nwant the Error: line, then usage text %q", tt.args, printed, tt.usage)
		}
	}
}
