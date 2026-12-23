package cli

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// An example is there to be pasted, and interactive zsh and cmd.exe pass a
// comment behind a command on as arguments: comments get lines of their own.
func TestHelpExamplesHoldNoCommentBehindACommand(t *testing.T) {
	root := NewRootCmd()
	AddCommands(root)
	commands := 0
	var check func(cmd *cobra.Command)
	check = func(cmd *cobra.Command) {
		for _, line := range strings.Split(cmd.Long+"\n"+cmd.Example, "\n") {
			if line = strings.TrimSpace(line); strings.HasPrefix(line, "rescale-int ") {
				commands++
				if strings.Contains(line, " #") {
					t.Errorf("%s --help: %s", cmd.CommandPath(), line)
				}
			}
		}
		for _, sub := range cmd.Commands() {
			check(sub)
		}
	}
	check(root)
	if commands == 0 {
		t.Error("found no example command in the help texts")
	}
}
