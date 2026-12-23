package cli

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/rescale/rescale-int/internal/reporting"
)

// takesArguments lists every command that reads arguments, each with some it
// accepts. Every other command must refuse them.
var takesArguments = map[string]string{
	"daemon config set":    "daemon.enabled true",
	"download":             "FILE1 FILE2",
	"files download":       "FILE1 FILE2",
	"files tags add":       "FILE1 cfd v2",
	"files tags list":      "FILE1",
	"files tags remove":    "FILE1 cfd v2",
	"files tags set":       "FILE1 cfd v2",
	"files upload":         "a.dat b.dat",
	"folders download-dir": "FOLDER1",
	"folders upload-dir":   "results",
	"upload":               "a.dat b.dat",
}

// commandLines returns, without the program's name, each command below cmd that
// is no group.
func commandLines(cmd *cobra.Command) (lines []string) {
	for _, sub := range cmd.Commands() {
		if sub.HasSubCommands() {
			lines = append(lines, commandLines(sub)...)
		} else {
			lines = append(lines, strings.TrimPrefix(sub.CommandPath(), "rescale-int "))
		}
	}
	return lines
}

// groupLines returns, without the program's name, each command below cmd that
// has subcommands.
func groupLines(cmd *cobra.Command) (lines []string) {
	for _, sub := range cmd.Commands() {
		if sub.HasSubCommands() {
			lines = append(append(lines, strings.TrimPrefix(sub.CommandPath(), "rescale-int ")), groupLines(sub)...)
		}
	}
	return lines
}

// runCommandLine runs args through the command tree the binary builds, with
// each command's work left out. It returns whether the command got as far as
// its work, what it printed and its error.
func runCommandLine(args ...string) (ran bool, printed string, err error) {
	root := NewRootCmd()
	AddCommands(root)
	root.PersistentPreRun = nil // replaces process-wide state; not under test
	for _, line := range commandLines(root) {
		cmd, _, err := root.Find(strings.Fields(line))
		if err != nil {
			return false, "", err
		}
		cmd.RunE = func(*cobra.Command, []string) error { ran = true; return nil }
	}
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(io.Discard)
	root.SetArgs(args)
	err = root.Execute()
	return ran, out.String(), err
}

// A command that reads no arguments refuses one before it does anything, as a
// usage error, and one that reads them still gets them. The commands come from
// the tree itself, so one added later is held to this too.
func TestEveryCommandRefusesArgumentsItDoesNotRead(t *testing.T) {
	root := NewRootCmd()
	AddCommands(root)
	lines := commandLines(root)
	for line := range takesArguments {
		if !slices.Contains(lines, line) {
			t.Errorf("there is no command %q", line)
		}
	}
	for _, line := range lines {
		if accepted, ok := takesArguments[line]; ok {
			if ran, _, err := runCommandLine(strings.Fields(line + " " + accepted)...); !ran || err != nil {
				t.Errorf("%s %s: ran %v, error %v; want it to run", line, accepted, ran, err)
			}
			continue
		}
		ran, _, err := runCommandLine(append(strings.Fields(line), "stray")...)
		if ran || !reporting.IsUsageError(err) || !strings.HasPrefix(err.Error(), `unexpected argument "stray": the command reads only flags; `) {
			t.Errorf("%s stray: ran %v, error %v; want the argument refused", line, ran, err)
		}
	}
}

// A group refuses a word that is none of its subcommands, as a usage error
// that names both, whatever flags are typed with it; with no word, or an empty
// one, it prints its help and succeeds. The groups come from the tree too.
func TestEveryGroupRefusesAWordThatIsNoSubcommand(t *testing.T) {
	root := NewRootCmd()
	AddCommands(root)
	groups := groupLines(root)
	for _, line := range []string{"jobs", "files tags", "daemon config", "completion"} {
		if !slices.Contains(groups, line) {
			t.Errorf("%q is not in the list of groups: %q", line, groups)
		}
	}
	for _, line := range groups {
		if line == "service" {
			continue // answers for itself: TestServiceRefusesTheRemovedCommands
		}
		want := `unknown command "stray" for "rescale-int ` + line + `"`
		for _, typed := range []string{" stray", " stray list", " --max-threads 4 stray", " stray --no-such-flag X"} {
			ran, printed, err := runCommandLine(strings.Fields(line + typed)...)
			if ran || printed != "" || !reporting.IsUsageError(err) || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("%s: ran %v, error %v, printed %q; want only the error %s", line+typed, ran, err, printed, want)
			}
		}
		ran, printed, err := runCommandLine(strings.Fields(line)...)
		if ran || err != nil || !strings.Contains(printed, "\nUsage:\n") || strings.Contains(printed, line+" [flags]") {
			t.Errorf("%s: ran %v, error %v, printed\n%s\nwant its help, as of a command that does nothing alone", line, ran, err, printed)
		}
		// What a script's unset variable leaves, as in: jobs "$SUB"
		if ran, same, err := runCommandLine(append(strings.Fields(line), "")...); ran || err != nil || same != printed {
			t.Errorf("%s with an empty word: ran %v, error %v, printed\n%s\nwant the help it prints alone", line, ran, err, same)
		}
		if _, _, err := runCommandLine(append(strings.Fields(line), "", "stray")...); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s with an empty word before stray: error %v, want %s", line, err, want)
		}
		if _, _, err := runCommandLine(append(strings.Fields(line), "", "--no-such-flag")...); err == nil || err.Error() != "unknown flag: --no-such-flag" {
			t.Errorf("%s with an empty word before a mistyped flag: error %v, want the flag refused", line, err)
		}
	}
}

// The refusal offers the subcommand the word is close to.
func TestAnUnknownSubcommandComesWithTheNearestOne(t *testing.T) {
	for line, want := range map[string]string{
		"jobs downlaod":            "download",
		"jobs downlaod --job-id X": "download",
		"files tags remvoe FILE1":  "remove",
		"daemon config shwo":       "show",
	} {
		if _, _, err := runCommandLine(strings.Fields(line)...); err == nil || !strings.HasSuffix(err.Error(), "\n\nDid you mean this?\n\t"+want+"\n") {
			t.Errorf("%s: error %v, want %q suggested", line, err, want)
		}
	}
}

// The refusal says how to give the command what the argument was meant for.
func TestARefusedArgumentComesWithAdvice(t *testing.T) {
	for line, want := range map[string]string{
		"jobs submit --script run.sh --files a.dat b.dat":                            `"b.dat": the command reads only flags; to give several files, use --files a.dat,b.dat or repeat --files`,
		"pur make-dirs-csv --template t.csv --pattern Run_* --part-dirs DOE_1 DOE_2": `"DOE_2": the command reads only flags; to give several directories, use --part-dirs a,b or repeat --part-dirs`,
		"pur run --jobs-csv jobs.csv --common-input-files a.dat b.dat":               `"b.dat": the command reads only flags; to give several files, use --common-input-files a.dat,b.dat; to give several patterns, repeat --include-pattern or --exclude-pattern`,
		"pur resume --jobs-csv jobs.csv --state s.csv --include-pattern a.dat b.dat": `"b.dat": the command reads only flags; to give several files, use --common-input-files a.dat,b.dat; to give several patterns, repeat --include-pattern or --exclude-pattern`,
		"pur submit-existing --ids JOB1 JOB2":                                        `"JOB2": the command reads only flags; to give several job IDs, use --ids`,
		"pur scan-files --primary a.inp b.inp":                                       `"b.inp": the command reads only flags; --primary takes one pattern, so quote it (--primary "*.inp"); to give several secondary patterns, repeat --secondary`,
		"pur doe --template t.csv --param alpha=1:2:2 beta=1:2:2":                    `"beta=1:2:2": the command reads only flags; to sweep several parameters, repeat --param`,
		"jobs download --job-id JOB1 --filter a.dat b.dat":                           `"b.dat": the command reads only flags; to give several patterns, separate them with commas and quote them (--filter "*.dat,*.log")`,
		"jobs watch --job-id JOB1 --filter a.dat b.dat":                              `"b.dat": the command reads only flags; to give several patterns, separate them with commas and quote them (--filter "*.dat,*.log")`,
		"files list --filter a.dat b.dat":                                            `"b.dat": the command reads only flags; to give several patterns, separate them with commas and quote them (--include "*.dat,*.log")`,
		"files delete --fileid FILE1 FILE2":                                          `"FILE2": the command reads only flags; to delete several files, repeat --fileid`,
		"jobs delete --job-id JOB1 JOB2":                                             `"JOB2": the command reads only flags; to delete several jobs, repeat --job-id`,
		"daemon retry --job-id JOB1 JOB2":                                            `"JOB2": the command reads only flags; to retry several jobs, repeat --job-id`,
		"daemon run --exclude test tmp":                                              `"tmp": the command reads only flags; to exclude several name prefixes, repeat --exclude`,
		"folders create --name Wing sweep":                                           `"sweep": the command reads only flags; see 'rescale-int folders create --help' for them, and quote a value that contains spaces`,
	} {
		if ran, _, err := runCommandLine(strings.Fields(line)...); ran || err == nil || !strings.HasPrefix(err.Error(), "unexpected argument "+want) {
			t.Errorf("%s: ran %v, error %v\nwant it refused with: unexpected argument %s", line, ran, err, want)
		}
	}
}

// Each way cobra lets a flag be written still reaches the command, and help and
// shell completion answer whatever else was typed.
func TestRefusingArgumentsLeavesFlagsAlone(t *testing.T) {
	for _, line := range []string{
		"jobs list",
		"jobs download --job-id=JOB1 --overwrite --filter=*.dat,*.log",
		"jobs download -j JOB1 -w -m 3",
		"jobs download -jJOB1 -wm3 --",
		"jobs download --overwrite=false --job-id JOB1",
		"jobs submit --script run.sh --files a.dat,b.dat --files c.dat",
		"files delete --fileid FILE1 -i FILE2 -y",
		"--verbose jobs --max-threads 4 list --limit 3",
	} {
		if ran, _, err := runCommandLine(strings.Fields(line)...); !ran || err != nil {
			t.Errorf("%s: ran %v, error %v; want it to run", line, ran, err)
		}
	}
	// What a script's unset variable leaves, as in: daemon status "$EXTRA"
	if ran, _, err := runCommandLine("daemon", "status", ""); !ran || err != nil {
		t.Errorf("daemon status with an empty argument: ran %v, error %v; want it to run", ran, err)
	}
	for line, stray := range map[string]string{
		"jobs download --overwrite false --job-id JOB1": `"false": a flag that is on or off takes its value only after '=', as in --overwrite=false`,
		"jobs download --job-id JOB1 EXTRA --":          `"EXTRA"`,
		"jobs download --job-id JOB1 -- --overwrite":    `"--overwrite"`,
		"jobs download FILE1 --job-id JOB1":             `"FILE1"`,
	} {
		if ran, _, err := runCommandLine(strings.Fields(line)...); ran || err == nil || !strings.HasPrefix(err.Error(), "unexpected argument "+stray) {
			t.Errorf("%s: ran %v, error %v; want %s refused", line, ran, err, stray)
		}
	}
	for line, want := range map[string]string{
		"jobs download stray --help":                             "Usage:\n  rescale-int jobs download [flags]",
		"help jobs download":                                     "Usage:\n  rescale-int jobs download [flags]",
		cobra.ShellCompRequestCmd + " jobs down":                 "download\t",
		cobra.ShellCompRequestCmd + " jobs download --outd":      "--outdir\t",
		cobra.ShellCompRequestCmd + " jobs download stray --out": "--outdir\t",
	} {
		if ran, printed, err := runCommandLine(strings.Fields(line)...); ran || err != nil || !strings.Contains(printed, want) {
			t.Errorf("%s: ran %v, error %v, printed\n%s\nwant %q in it", line, ran, err, printed, want)
		}
	}
}
