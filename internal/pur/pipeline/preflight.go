package pipeline

import (
	"fmt"

	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/pur/validation"
	"github.com/rescale/rescale-int/internal/reporting"
)

// ValidateBatch refuses a configuration or a job that a run would stall on, or
// fail only after a job's inputs are uploaded. NewPipeline makes these checks,
// so no run goes without them. A caller that shows the batch or does work of
// its own before it builds a pipeline makes them first.
func ValidateBatch(cfg *config.Config, jobs []models.JobSpec) error {
	if err := ValidateWorkerCounts(cfg); err != nil {
		return err
	}
	if err := ValidateSubmitModes(jobs); err != nil {
		return err
	}
	return ValidateJobFields(jobs)
}

// ValidateWorkerCounts refuses a worker count below one.
//
// Config.Validate enforces the same minimum but only 'config test' calls it.
// Zero sizes a stage's queue at zero and starts no workers for it, which leaves
// the run stalled or reports success having done nothing, and a negative count
// panics in make(chan …) while the pipeline is being built.
func ValidateWorkerCounts(cfg *config.Config) error {
	for _, w := range []struct {
		key   string
		value int
	}{
		{"tar_workers", cfg.TarWorkers},
		{"upload_workers", cfg.UploadWorkers},
		{"job_workers", cfg.JobWorkers},
	} {
		if w.value < 1 {
			return reporting.UsageError(fmt.Errorf("%s must be at least 1 (got %d)", w.key, w.value))
		}
	}
	return nil
}

// ValidateSubmitModes refuses a job whose submit mode the pipeline cannot read.
//
// shouldSubmit turns any normalisation error into false, so with an unrecognized
// value a run would create every job and submit none of them without saying so.
// The accepted set is NormalizeSubmitMode's own, called here rather than
// restated, so this gate cannot drift from what the pipeline will honour.
func ValidateSubmitModes(jobs []models.JobSpec) error {
	for i, job := range jobs {
		if _, err := NormalizeSubmitMode(job.SubmitMode); err != nil {
			return reporting.UsageError(fmt.Errorf("job %d (%s): Invalid submit mode: %w", i+1, job.JobName, err))
		}
	}
	return nil
}

// ValidateJobFields refuses a job whose license pair or SSH public key the
// platform would refuse, which it does only as it creates the job: after the
// job's inputs are uploaded.
func ValidateJobFields(jobs []models.JobSpec) error {
	for i, job := range jobs {
		err := validation.ValidateLicensePair(job.LicenseFeatureName, job.LicensesPerJob)
		if err == nil {
			err = validation.ValidatePublicKey(job.PublicKey)
		}
		if err != nil {
			return reporting.UsageError(fmt.Errorf("job %d (%s): %w", i+1, job.JobName, err))
		}
	}
	return nil
}
