// Package validation provides job spec and core type validation for the PUR pipeline.
//
// This package provides shared validation logic used by both CLI and GUI code paths,
// ensuring architectural consistency between modes. It validates job specifications
// (required fields, positive values, submit mode) and hardware core types.
//
// Features:
//   - ValidateJobSpec: shared job validation for CLI and GUI
//   - CoreTypeValidator: API-based hardware validation that suggests similar core types
package validation

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/reporting"
)

// ValidateJobSpec validates a job specification, returning a list of errors.
// Shared validation used by both CLI (plan command) and GUI (ValidateJobSpec binding).
func ValidateJobSpec(job models.JobSpec) []string {
	var errors []string

	if job.JobName == "" {
		errors = append(errors, "Job name is required")
	}
	if job.AnalysisCode == "" {
		errors = append(errors, "Analysis code is required")
	}
	if job.CoreType == "" {
		errors = append(errors, "Core type is required")
	}
	if job.Command == "" {
		errors = append(errors, "Command is required")
	}
	if job.CoresPerSlot <= 0 {
		errors = append(errors, "Cores per slot must be positive")
	}
	if job.Slots <= 0 {
		errors = append(errors, "Slots must be positive")
	}
	if job.WalltimeHours <= 0 {
		errors = append(errors, "Walltime must be positive")
	}

	if err := ValidateLicensePair(job.LicenseFeatureName, job.LicensesPerJob); err != nil {
		errors = append(errors, err.Error())
	}
	if err := ValidatePublicKey(job.PublicKey); err != nil {
		errors = append(errors, err.Error())
	}

	// Validate submitMode using the same logic as pipeline.NormalizeSubmitMode.
	if job.SubmitMode != "" {
		switch strings.ToLower(strings.TrimSpace(job.SubmitMode)) {
		case "", "yes", "true", "submit", "create_and_submit":
			// valid
		case "no", "false", "create_only", "draft":
			// valid
		default:
			errors = append(errors, fmt.Sprintf("Invalid submit mode: unrecognized submitMode: %q", job.SubmitMode))
		}
	}

	return errors
}

// ValidateLicensePair reports a user-defined license feature given by halves: a
// name without a count above zero, or a count without a name. It is the same
// pair BuildJobRequest refuses, checked again ahead of it because that check
// runs per job after the archive has been built and uploaded, so a CSV that
// passed would otherwise fail every job at the last step.
func ValidateLicensePair(name string, count int) error {
	switch {
	case name != "" && count > 0:
		// A complete pair.
	case name != "":
		return fmt.Errorf("license feature %q needs a licenses-per-job count greater than zero", name)
	case count != 0:
		// Not "> 0": CSV parsing accepts a negative integer, and treating that as
		// "unset" would drop the half-pair silently instead of reporting it.
		return fmt.Errorf("licenses per job is set to %d but no license feature name was given", count)
	}
	return nil
}

// publicKeyTypes are the SSH public-key types the platform accepts for a job.
var publicKeyTypes = []string{"ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521", "ssh-dss", "ssh-rsa"}

// ValidatePublicKey reports a job's SSH public key the platform refuses: of a
// type it does not accept, or with nothing after the type. Like the license
// pair, the platform checks it only at job creation, after the uploads. An
// empty key is none, which the platform accepts.
func ValidatePublicKey(key string) error {
	fields := strings.Fields(key)
	switch {
	case len(fields) == 0:
		return nil
	case !slices.Contains(publicKeyTypes, strings.ToLower(fields[0])):
		// Only the start of the first word: enough to show a key type, not a
		// key pasted into the wrong field.
		return fmt.Errorf("public key type %.40q is not one the platform accepts; use one of %s",
			fields[0], strings.Join(publicKeyTypes, ", "))
	case len(fields) == 1:
		return fmt.Errorf("public key %q has no key after its type", fields[0])
	}
	return nil
}

// CoreTypeValidator checks that a new job can use a core type: the platform
// refuses a job on one that is inactive or that it does not have.
type CoreTypeValidator struct {
	client      *api.Client
	coreTypes   []models.CoreType
	coreTypeMap map[string]bool
}

// NewCoreTypeValidator creates a new core type validator
func NewCoreTypeValidator(client *api.Client) *CoreTypeValidator {
	return &CoreTypeValidator{client: client}
}

// FetchCoreTypes fetches the active core types from API
func (v *CoreTypeValidator) FetchCoreTypes(ctx context.Context) error {
	coreTypes, err := v.client.GetCoreTypes(ctx, false)
	if err != nil {
		return fmt.Errorf("failed to fetch core types: %w", err)
	}

	v.coreTypes = coreTypes
	v.coreTypeMap = make(map[string]bool)
	for _, ct := range coreTypes {
		v.coreTypeMap[strings.ToLower(ct.Code)] = true
	}

	return nil
}

// Validate checks that a core type is one of the active ones
func (v *CoreTypeValidator) Validate(coreType string) error {
	if len(v.coreTypeMap) == 0 {
		return fmt.Errorf("core types not loaded - call FetchCoreTypes first")
	}

	normalizedType := strings.ToLower(strings.TrimSpace(coreType))
	if !v.coreTypeMap[normalizedType] {
		return reporting.UsageError(fmt.Errorf("core type %q is not one of the platform's active core types, so a job on it "+
			"would be refused; did you mean: %s ('rescale-int hardware list' shows them all)",
			coreType, strings.Join(v.findSimilarCoreTypes(normalizedType), ", ")))
	}

	return nil
}

// maxSuggestions is how many core types findSimilarCoreTypes returns at most.
const maxSuggestions = 3

// findSimilarCoreTypes finds core types similar to the given invalid type, or
// the first available ones when none is.
func (v *CoreTypeValidator) findSimilarCoreTypes(invalid string) []string {
	var similar []string

	for _, ct := range v.coreTypes {
		code := strings.ToLower(ct.Code)

		// Check if invalid type is a substring of valid type
		if strings.Contains(code, invalid) || strings.Contains(invalid, code) {
			similar = append(similar, ct.Code)
			if len(similar) >= maxSuggestions {
				break
			}
		}
	}

	// If no similar found, return first few available types
	if len(similar) == 0 {
		for _, ct := range v.coreTypes[:min(maxSuggestions, len(v.coreTypes))] {
			similar = append(similar, ct.Code)
		}
	}

	return similar
}
