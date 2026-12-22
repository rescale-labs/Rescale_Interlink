package cli

import (
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// A name after a flag's value is not part of the flag. The commands whose own
// examples invite one refuse it and say how to give several, before anything
// else happens.
func TestCommandsRefuseArgumentsTheyDoNotRead(t *testing.T) {
	for name, tt := range map[string]struct {
		cmd  *cobra.Command
		args []string
		want string
	}{
		"jobs submit": {newJobsSubmitCmd(), []string{"--script", "run.sh", "--files", "a.dat", "b.dat"},
			`unexpected argument "b.dat": the command reads only flags; to give several files, use --files a.dat,b.dat or repeat --files`},
		"pur make-dirs-csv": {newMakeDirsCSVCmd(), []string{"--template", "t.csv", "--pattern", "Run_*", "--part-dirs", "DOE_1", "DOE_2"},
			`unexpected argument "DOE_2": the command reads only flags; to give several directories, use --part-dirs a,b or repeat --part-dirs`},
	} {
		t.Run(name, func(t *testing.T) {
			tt.cmd.SetArgs(tt.args)
			tt.cmd.SetOut(io.Discard)
			tt.cmd.SetErr(io.Discard)
			tt.cmd.SilenceUsage, tt.cmd.SilenceErrors = true, true
			if err := tt.cmd.Execute(); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("the command returned %v, want a refusal saying %q", err, tt.want)
			}
		})
	}
}
