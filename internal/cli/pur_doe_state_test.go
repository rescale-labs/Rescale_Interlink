package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/models"
)

// The command pur doe prints to run the sweep names a state file of the
// sweep's own, so a second sweep run in the same folder is not refused for
// meeting the first one's.
func TestDOEPrintsAStateFileOfTheSweepsOwn(t *testing.T) {
	dir := t.TempDir()
	template := filepath.Join(dir, "base.csv")
	if err := config.SaveJobsCSV(template, []models.JobSpec{{JobName: "case", Command: "solve -a {{alpha}}",
		AnalysisCode: "user_included", CoreType: "emerald", CoresPerSlot: 1, Slots: 1, WalltimeHours: 1}}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ output, extra, want string }{
		{"sweepA.csv", "--base-file-ids=abc123", "pur submit-existing --jobs-csv %s --state %s\n"},
		{"sweepB.csv", "", "pur run --jobs-csv %s --state %s --common-input-files"},
	} {
		output := filepath.Join(dir, tt.output)
		args := []string{"--template", template, "--output", output, "--param", "alpha=1:2:2"}
		if tt.extra != "" {
			args = append(args, tt.extra)
		}
		cmd := newDOECmd()
		cmd.SetArgs(args)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		var err error
		out := captureStdout(t, func() { err = cmd.Execute() })
		if err != nil {
			t.Fatalf("%s: %v", tt.output, err)
		}
		state := strings.TrimSuffix(output, ".csv") + ".state"
		if want := fmt.Sprintf(tt.want, output, state); !strings.Contains(out, want) || strings.Contains(out, "already exists") {
			t.Errorf("%s: want a line with %q and no note about the state file:\n%s", tt.output, want, out)
		}

		// Generated again under the same name, after a run left its state file.
		if err := os.WriteFile(state, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		cmd = newDOECmd()
		cmd.SetArgs(append(args, "--overwrite"))
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		out = captureStdout(t, func() { err = cmd.Execute() })
		if err != nil || !strings.Contains(out, state+" already exists") {
			t.Errorf("%s again: %v, and no note that %s already exists:\n%s", tt.output, err, state, out)
		}
		// It can be another sweep's, whose cases have the same names.
		if !strings.Contains(out, "with other values and the same case names") {
			t.Errorf("%s again: the note does not say that another sweep's state file counts:\n%s", tt.output, out)
		}
		// The file may be the user's own, so the note does not advise deleting it.
		if strings.Contains(strings.ToLower(out), "delete") {
			t.Errorf("%s again: the note advises deleting the file:\n%s", tt.output, out)
		}
	}
}

// The resume dry run refuses a state file of another batch, as the resume does.
func TestPURResumeDryRunRefusesAnotherBatchsState(t *testing.T) {
	usePURConfig(t)
	t.Chdir(t.TempDir())
	writeOutcomeFiles(t, ",run_1,user_included,./solve.sh,emerald,4,1.0,1,,deck1,yes\n",
		"1,other_1,,,skipped,,skipped,J1,success,,,\n")
	fake := &fakePlatform{}
	fake.use(t)

	err := runPURCommand(t, newResumeCmd(), "--jobs-csv", "jobs.csv", "--state", "state.csv", "--dry-run")

	if err == nil || !strings.Contains(err.Error(), "does not match the jobs CSV") {
		t.Errorf("dry run on another batch's state file returned %v, want the refusal", err)
	}
}
