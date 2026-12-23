package config_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/reporting"
	"github.com/rescale/rescale-int/internal/validation"
)

// refusedSave saves over a jobs CSV already at path and returns the error. The
// user can put the reason right, so it must offer no error report.
func refusedSave(t *testing.T, path string) string {
	t.Helper()
	err := config.SaveJobsCSV(path, []models.JobSpec{{JobName: "Run_2"}})
	if err == nil {
		t.Fatal("the save reported success")
	}
	if reporting.IsReportable(err, reporting.CategoryPURPipeline) {
		t.Errorf("an error report is saved for: %v", err)
	}
	return err.Error()
}

// A file in a folder that allows no new ones can be writable itself, and the
// error names a file the user never gave: it says where that one comes from.
func TestSaveInAFolderThatAllowsNoNewFilesSaysWhatItNeeds(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("the folder's mode keeps no one here from creating a file in it")
	}
	path := filepath.Join(t.TempDir(), "jobs.csv")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(path), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(path), 0o755) })

	got := refusedSave(t, path)
	want := "a save first writes a new file beside " + path + ", so its folder must allow new files: open " + path + ".tmp: "
	if !strings.Contains(got, want) {
		t.Errorf("the save failed with %q, want it to say %q", got, want)
	}
}

// What stands at the name a save stages its file under is left alone, and the
// error names it.
func TestSaveRefusedForWhatIsAtItsStagingNameNamesIt(t *testing.T) {
	for name, place := range map[string]func(staging string) error{
		"a folder": func(staging string) error { return os.Mkdir(staging, 0o700) },
		"a link":   func(staging string) error { return os.Symlink("elsewhere", staging) },
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "jobs.csv")
			if err := place(path + ".tmp"); err != nil {
				t.Skipf("cannot make %s here: %v", name, err)
			}
			got := refusedSave(t, path)
			want := validation.Quote(path+".tmp") + " is a link or not a regular file; move it away, then save again"
			if !strings.HasSuffix(got, want) {
				t.Errorf("the save failed with %q, want it to end %q", got, want)
			}
		})
	}
}
