package pipeline

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/reporting"
)

// Building a pipeline is what refuses a batch it could not run, so a caller that
// makes no check of its own is covered too. The refusal comes before anything is
// written, and the first of several mistakes is the one named.
func TestNewPipelineRefusesABatchItCannotRun(t *testing.T) {
	for want, change := range map[string]func(*config.Config, *models.JobSpec){
		"tar_workers must be at least 1 (got 0)":     func(c *config.Config, j *models.JobSpec) { c.TarWorkers, j.SubmitMode = 0, "maybe" },
		"upload_workers must be at least 1 (got -4)": func(c *config.Config, _ *models.JobSpec) { c.UploadWorkers = -4 },
		"job_workers must be at least 1 (got 0)":     func(c *config.Config, _ *models.JobSpec) { c.JobWorkers = 0 },
		`job 2 (run_2): Invalid submit mode: unrecognized submitMode: "maybe"`: func(_ *config.Config, j *models.JobSpec) {
			j.SubmitMode, j.PublicKey = "maybe", "ssh-rsa"
		},
		`job 2 (run_2): license feature "ansys_hpc" needs a licenses-per-job count greater than zero`: func(_ *config.Config, j *models.JobSpec) {
			j.LicenseFeatureName = "ansys_hpc"
		},
		`job 2 (run_2): public key "ssh-rsa" has no key after its type`: func(_ *config.Config, j *models.JobSpec) { j.PublicKey = "ssh-rsa" },
	} {
		root := namespaceTestRoot(t)
		cfg := &config.Config{TarWorkers: 1, UploadWorkers: 1, JobWorkers: 1}
		jobs := []models.JobSpec{{JobName: "run_1", Directory: filepath.Join(root, "run_1")}, {JobName: "run_2", Directory: filepath.Join(root, "run_2")}}
		change(cfg, &jobs[1])
		_, err := NewPipeline(cfg, nil, jobs, PipelineOptions{StateFile: filepath.Join(root, "state.csv")})
		if err == nil || err.Error() != want || !reporting.IsUsageError(err) {
			t.Errorf("NewPipeline returned %v, want the usage error %q", err, want)
		}
		if left, _ := os.ReadDir(root); len(left) != 0 {
			t.Errorf("%s: the refused batch left %v behind", want, left)
		}
	}
}
