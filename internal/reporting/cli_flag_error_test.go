package reporting

import (
	"errors"
	"testing"
)

// A mistyped flag value is the user's to put right: no error report. The
// home is isolated so a regression cannot save one into the real folders.
func TestMistypedFlagValueSavesNoReport(t *testing.T) {
	home := t.TempDir()
	for _, env := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "LOCALAPPDATA", "APPDATA"} {
		t.Setenv(env, home)
	}
	err := errors.New(`invalid --param "bad": expected name=domain, e.g. "alpha=10:20:5"`)
	if saved := HandleCLIError(err, "cli", "rescale-int pur doe", ""); saved != "" {
		t.Errorf("a mistyped --param saved an error report to %s", saved)
	}
}
