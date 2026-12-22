// Package cli provides job operation commands.
package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/constants"
	inthttp "github.com/rescale/rescale-int/internal/http"
	"github.com/rescale/rescale-int/internal/logging"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/pur/parser"
	purvalidation "github.com/rescale/rescale-int/internal/pur/validation"
	"github.com/rescale/rescale-int/internal/reporting"
	"github.com/rescale/rescale-int/internal/util/analysis"
	"github.com/rescale/rescale-int/internal/util/filter"
	"github.com/rescale/rescale-int/internal/validation"
	"github.com/rescale/rescale-int/internal/watch"
)

// newJobsCmd creates the 'jobs' command group.
func newJobsCmd() *cobra.Command {
	jobsCmd := &cobra.Command{
		Use:   "jobs",
		Short: "Job operations (list, get, submit, stop, delete, tail, watch, download, listfiles)",
		Long:  `Commands for managing jobs on the Rescale platform.`,
	}

	// Add job subcommands
	jobsCmd.AddCommand(newJobsListCmd())
	jobsCmd.AddCommand(newJobsGetCmd())
	jobsCmd.AddCommand(newJobsDeleteCmd())
	jobsCmd.AddCommand(newJobsSubmitCmd())
	jobsCmd.AddCommand(newJobsStopCmd())
	jobsCmd.AddCommand(newJobsTailCmd())
	jobsCmd.AddCommand(newJobsListFilesCmd())
	jobsCmd.AddCommand(newJobsWatchCmd())
	jobsCmd.AddCommand(newJobsDownloadCmd())

	return jobsCmd
}

// newJobsListCmd creates the 'jobs list' command.
func newJobsListCmd() *cobra.Command {
	var limit int

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List all jobs",
		Long: `List all jobs associated with your account.

Example:
  # List all jobs
  rescale-int jobs list

  # List first 10 jobs
  rescale-int jobs list --limit 10`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runJobsList(limit)
		},
	}

	cmd.Flags().IntVarP(&limit, "limit", "n", 0, "Limit number of jobs displayed (0 = all)")

	return cmd
}

// runJobsList fetches and prints the account's jobs, showing at most limit of
// them (limit <= 0 shows all). Shared by 'jobs list' and the 'ls' shortcut.
func runJobsList(limit int) error {
	logger := GetLogger()

	// Get API client
	apiClient, err := getAPIClient()
	if err != nil {
		return err
	}

	ctx := GetContext()

	// List jobs
	logger.Info().Msg("Fetching jobs")
	jobs, err := apiClient.ListJobs(ctx)
	if err != nil {
		return fmt.Errorf("failed to list jobs: %w", err)
	}

	if len(jobs) == 0 {
		fmt.Println("No jobs found")
		return nil
	}

	// Display jobs
	fmt.Printf("Found %d job(s):\n\n", len(jobs))

	displayCount := len(jobs)
	if limit > 0 && limit < len(jobs) {
		displayCount = limit
	}

	for i := 0; i < displayCount; i++ {
		job := jobs[i]
		fmt.Printf("Job #%d:\n", i+1)
		fmt.Printf("  ID: %s\n", job.ID)
		fmt.Printf("  Name: %s\n", job.Name)
		fmt.Printf("  Status: %s\n", job.JobStatus.Status)
		fmt.Printf("  Created: %s\n", job.CreatedAt)
		fmt.Printf("  Owner: %s\n", job.Owner)
		if job.JobStatus.Content != "" {
			fmt.Printf("  Status Reason: %s\n", job.JobStatus.Content)
		}
		fmt.Println()
	}

	if limit > 0 && limit < len(jobs) {
		fmt.Printf("(Showing %d of %d jobs. Use --limit to change)\n", displayCount, len(jobs))
	}

	return nil
}

// rejectBothIDSpellings errors when one invocation uses both --job-id and its
// --id alias. They are two pflag entries sharing one variable, and the second one
// to be set replaces what the first wrote — "--job-id A --id B" acted on B and
// silently discarded A. Refusing beats guessing which one was meant.
func rejectBothIDSpellings(cmd *cobra.Command) error {
	if cmd.Flags().Changed("job-id") && cmd.Flags().Changed("id") {
		return fmt.Errorf("use either --job-id or --id, not both: they are the same flag, so passing both discards one of the values")
	}
	return nil
}

// newJobsGetCmd creates the 'jobs get' command.
func newJobsGetCmd() *cobra.Command {
	var jobID string

	cmd := &cobra.Command{
		Use:   "get",
		Short: "Get job details and status",
		Long: `Get detailed information about a specific job.

Example:
  rescale-int jobs get --job-id XxYyZz`,
		RunE: func(cmd *cobra.Command, args []string) error {
			logger := GetLogger()

			if err := rejectBothIDSpellings(cmd); err != nil {
				return err
			}
			if jobID == "" {
				return fmt.Errorf("--job-id (or --id) is required")
			}

			// Get API client
			apiClient, err := getAPIClient()
			if err != nil {
				return err
			}

			ctx := GetContext()

			// Get job
			logger.Info().Str("job_id", jobID).Msg("Fetching job details")
			job, err := apiClient.GetJob(ctx, jobID)
			if err != nil {
				return fmt.Errorf("failed to get job: %w", err)
			}

			// Get job statuses to retrieve current status
			// Note: v3 API /jobs/{id}/ endpoint doesn't include status, so we need to fetch it separately
			statuses, err := apiClient.GetJobStatuses(ctx, jobID)
			if err != nil {
				return fmt.Errorf("failed to get job statuses: %w", err)
			}

			// Display job details
			fmt.Printf("Job Details:\n")
			fmt.Printf("  ID: %s\n", job.ID)
			fmt.Printf("  Name: %s\n", job.Name)

			// Get latest status from statuses array (API returns newest first)
			if len(statuses) > 0 {
				latestStatus := statuses[0]
				fmt.Printf("  Status: %s\n", latestStatus.Status)
				if latestStatus.StatusReason != "" {
					fmt.Printf("  Status Reason: %s\n", latestStatus.StatusReason)
				}
			} else {
				fmt.Printf("  Status: Unknown\n")
			}

			fmt.Printf("  Created: %s\n", job.CreatedAt)
			fmt.Printf("  Owner: %s\n", job.Owner)

			return nil
		},
	}

	cmd.Flags().StringVarP(&jobID, "job-id", "j", "", "Job ID (required; --id is accepted too)")
	cmd.Flags().StringVar(&jobID, "id", "", "Job ID (alias for --job-id)")
	// No MarkFlagRequired: --job-id and --id are two pflag entries sharing one
	// variable, so cobra's required check on --job-id rejected a perfectly good
	// --id. The RunE body checks the variable, which both flags write to.

	return cmd
}

// newJobsDeleteCmd creates the 'jobs delete' command.
func newJobsDeleteCmd() *cobra.Command {
	var jobIDs []string
	var confirm bool

	cmd := &cobra.Command{
		Use:   "delete",
		Short: "Delete one or more jobs",
		Long: `Delete one or more jobs from the Rescale platform.

WARNING: This operation cannot be undone!

Example:
  # Delete single job
  rescale-int jobs delete --job-id XxYyZz

  # Delete multiple jobs (short form)
  rescale-int jobs delete -j XxYyZz -j AaBbCc -j DdEeFf`,
		RunE: func(cmd *cobra.Command, args []string) error {
			logger := GetLogger()

			if err := rejectBothIDSpellings(cmd); err != nil {
				return err
			}
			if len(jobIDs) == 0 {
				return fmt.Errorf("at least one --job-id (or --id) is required")
			}

			// Confirmation prompt
			if !confirm {
				fmt.Printf("You are about to delete %d job(s). This cannot be undone.\n", len(jobIDs))
				for i, id := range jobIDs {
					fmt.Printf("  %d. %s\n", i+1, id)
				}
				fmt.Println()
				ok, err := confirmDestructive("deleting jobs", "--confirm")
				if err != nil {
					return err
				}
				if !ok {
					fmt.Println("Deletion cancelled")
					return nil
				}
			}

			// Get API client
			apiClient, err := getAPIClient()
			if err != nil {
				return err
			}

			ctx := GetContext()

			// Delete jobs
			var successCount int
			var failures []string

			for _, jobID := range jobIDs {
				logger.Info().Str("job_id", jobID).Msg("Deleting job")
				if err := apiClient.DeleteJob(ctx, jobID); err != nil {
					logger.Error().Err(err).Str("job_id", jobID).Msg("Failed to delete job")
					failures = append(failures, fmt.Sprintf("%s: %v", jobID, err))
				} else {
					successCount++
					fmt.Printf("✓ Deleted job: %s\n", jobID)
				}
			}

			// Summary
			fmt.Printf("\n")
			if successCount > 0 {
				fmt.Printf("✓ Successfully deleted %d job(s)\n", successCount)
			}
			if len(failures) > 0 {
				fmt.Printf("❌ Failed to delete %d job(s):\n", len(failures))
				for _, failure := range failures {
					fmt.Printf("  - %s\n", failure)
				}
				return fmt.Errorf("%d deletion(s) failed", len(failures))
			}

			return nil
		},
	}

	cmd.Flags().StringArrayVarP(&jobIDs, "job-id", "j", []string{}, "Job ID to delete (can be specified multiple times, required; --id is accepted too)")
	cmd.Flags().StringArrayVar(&jobIDs, "id", []string{}, "Job ID to delete (alias for --job-id)")
	cmd.Flags().BoolVarP(&confirm, "confirm", "y", false, "Skip confirmation prompt")
	// No MarkFlagRequired — see newJobsGetCmd. Both flags append to jobIDs and
	// RunE rejects an empty list.

	return cmd
}

// noArguments refuses a command line that carries an argument the command
// does not read, with advice on how to give what it was meant for. A flag
// takes one value, so a second name after a space is such an argument: the
// shell makes several of an unquoted pattern.
func noArguments(advice string) cobra.PositionalArgs {
	return func(_ *cobra.Command, args []string) error {
		if len(args) == 0 {
			return nil
		}
		return reporting.UsageError(fmt.Errorf("unexpected argument %q: the command reads only flags; %s", args[0], advice))
	}
}

// newJobsSubmitCmd creates the 'jobs submit' command.
func newJobsSubmitCmd() *cobra.Command {
	var jobFile string
	var scriptFile string
	var jobID string
	var inputFiles []string
	var automations []string
	var createOnly bool
	var submitMode bool
	var endToEnd bool
	var autoDownload bool
	var noTar bool
	var maxConcurrent int

	cmd := &cobra.Command{
		Use:   "submit",
		Short: "Create and/or submit jobs from JSON or SGE script",
		Long: `Create and/or submit jobs to the Rescale platform from either a JSON job specification
or an SGE-style script with #RESCALE_* metadata comments.

JSON Format:
  The job file should contain a complete job specification including job name,
  analysis configuration, hardware requirements, input files, and command.

SGE Script Format:
  Shell script with metadata in #RESCALE_* comments:
    #RESCALE_NAME my_job
    #RESCALE_COMMAND ./run.sh
    #RESCALE_ANALYSIS openfoam
    #RESCALE_ANALYSIS_VERSION 8.0
    #RESCALE_CORES emerald
    #RESCALE_CORES_PER_SLOT 16
    #RESCALE_SLOTS 2
    #RESCALE_WALLTIME 24
    #RESCALE_TAGS simulation,cfd
    #RESCALE_PROJECT_ID proj_123

Workflow Modes:
  --create       Create job only (don't submit). Files are uploaded if --files specified.
  --submit       Create and submit job (or submit existing job if --job-id provided).
                 Files are uploaded if --files specified. This is the default mode.
  --end-to-end   Full workflow: upload files → create → submit → monitor → download.
                 Use --download to enable result download after completion.

File Uploads:
  The --files flag uploads input files with any workflow mode. Files are associated
  with the job automatically.

Examples:
  # Create job only (don't submit)
  rescale-int jobs submit --script run.sh --create

  # Create and submit job (default behavior)
  rescale-int jobs submit --script run.sh --submit
  rescale-int jobs submit --script run.sh  # same as above

  # Upload files and submit
  rescale-int jobs submit --script run.sh --files input.dat,config.txt

  # Create job with files (don't submit yet)
  rescale-int jobs submit --script run.sh --files "*.dat" --create

  # Submit existing job by ID
  rescale-int jobs submit --job-id XxYyZz --submit

  # End-to-end with monitoring
  rescale-int jobs submit --script run.sh --files "*.dat" --end-to-end

  # End-to-end with auto-download
  rescale-int jobs submit --script run.sh --files "*.dat" --end-to-end --download`,
		Args: noArguments("to give several files, use --files a.dat,b.dat or repeat --files, and quote a pattern (--files \"*.dat\")"),
		RunE: func(cmd *cobra.Command, args []string) error {
			logger := GetLogger()

			// Validate input: need either job spec OR job ID
			hasJobSpec := jobFile != "" || scriptFile != ""
			hasJobID := jobID != ""

			if !hasJobSpec && !hasJobID {
				return fmt.Errorf("either --job-file/--script OR --job-id is required")
			}
			if jobFile != "" && scriptFile != "" {
				return reporting.UsageError(fmt.Errorf("cannot specify both --job-file and --script"))
			}
			if hasJobSpec && hasJobID {
				return reporting.UsageError(fmt.Errorf("cannot specify both job specification (--job-file/--script) and --job-id"))
			}

			// Count workflow flags
			workflowFlagCount := 0
			if createOnly {
				workflowFlagCount++
			}
			if submitMode {
				workflowFlagCount++
			}
			if endToEnd {
				workflowFlagCount++
			}

			// Validate workflow flags
			if workflowFlagCount > 1 {
				return fmt.Errorf("only one of --create, --submit, or --end-to-end can be specified")
			}

			// Default to --submit if no workflow flag specified
			if workflowFlagCount == 0 {
				submitMode = true
			}

			// Validate flag combinations
			if autoDownload && !endToEnd {
				return fmt.Errorf("--download requires --end-to-end")
			}
			if createOnly && hasJobID {
				return fmt.Errorf("--create cannot be used with --job-id (job already exists)")
			}
			if endToEnd && hasJobID {
				return fmt.Errorf("--end-to-end cannot be used with --job-id (requires job creation)")
			}
			if hasJobID && len(inputFiles) > 0 {
				return fmt.Errorf("--files cannot be used with --job-id (files must be uploaded before job creation)")
			}
			if noTar && len(inputFiles) == 0 {
				logger.Warn().Msg("--no-tar has no effect without --files")
			}
			if err := config.CheckMaxConcurrent(maxConcurrent, "--max-concurrent"); err != nil {
				return err
			}

			// Get API client
			apiClient, err := getAPIClientFn()
			if err != nil {
				return err
			}

			ctx := GetContext()

			// Handle submit existing job by ID
			if hasJobID {
				logger.Info().Str("job_id", jobID).Msg("Submitting existing job")
				if err := apiClient.SubmitJob(ctx, jobID); err != nil {
					return fmt.Errorf("failed to submit job: %w", err)
				}
				fmt.Printf("✓ Job submitted successfully\n")
				fmt.Printf("  Job ID: %s\n", jobID)
				return nil
			}

			// Parse job specification
			var jobReq *models.JobRequest

			if scriptFile != "" {
				// Parse SGE script
				logger.Info().Str("script", scriptFile).Msg("Parsing SGE script")

				sgeParser := parser.NewSGEParser()
				metadata, err := sgeParser.Parse(scriptFile)
				if err != nil {
					return fmt.Errorf("failed to parse SGE script: %w", err)
				}
				for _, w := range metadata.Warnings {
					logger.Warn().Msg(w)
				}

				// Display parsed metadata
				fmt.Println("Parsed SGE script metadata:")
				fmt.Println(strings.Repeat("-", 60))
				fmt.Print(metadata.String())
				fmt.Println(strings.Repeat("-", 60))

				// Convert to job request
				if jobReq, err = metadata.ToJobRequest(ctx, apiClient); err != nil {
					return fmt.Errorf("failed to parse SGE script: %w", err)
				}
			} else {
				req, ignored, err := decodeJobFile(jobFile)
				if err != nil {
					return err
				}
				if len(ignored) > 0 {
					logger.Warn().
						Str("file", jobFile).
						Strs("fields", ignored).
						Msg("Job file contains fields Interlink does not support — they are NOT sent to Rescale")
				}
				if err := purvalidation.ValidatePublicKey(req.PublicKey); err != nil {
					return reporting.UsageError(fmt.Errorf("%s: %w", jobFile, err))
				}
				jobReq = req
			}

			// Resolve analysis version names to version codes
			// The API expects versionCode (like "0") not version name (like "CPU")
			for i := range jobReq.JobAnalyses {
				if jobReq.JobAnalyses[i].Analysis.Version != "" {
					resolved := resolveAnalysisVersion(ctx, apiClient, jobReq.JobAnalyses[i].Analysis.Code, jobReq.JobAnalyses[i].Analysis.Version)
					if resolved != jobReq.JobAnalyses[i].Analysis.Version {
						logger.Debug().
							Str("code", jobReq.JobAnalyses[i].Analysis.Code).
							Str("from", jobReq.JobAnalyses[i].Analysis.Version).
							Str("to", resolved).
							Msg("Resolved analysis version")
					}
					jobReq.JobAnalyses[i].Analysis.Version = resolved
				}
			}

			if len(automations) > 0 {
				for _, autoID := range automations {
					jobReq.JobAutomations = append(jobReq.JobAutomations, models.JobAutomationRequest{
						Automation:           models.AutomationRef{ID: autoID},
						EnvironmentVariables: map[string]string{},
					})
				}
				logger.Info().Strs("automations", automations).Msg("Attaching automations to job")
			}

			// Route to appropriate workflow
			if endToEnd {
				return runEndToEndJobWorkflow(ctx, jobReq, inputFiles, autoDownload, noTar, maxConcurrent, apiClient, logger)
			} else if createOnly {
				return runCreateOnlyWorkflow(ctx, jobReq, inputFiles, noTar, maxConcurrent, apiClient, logger)
			} else {
				// submitMode (default)
				return runSubmitWorkflow(ctx, jobReq, inputFiles, noTar, maxConcurrent, apiClient, logger)
			}
		},
	}

	cmd.Flags().StringVarP(&jobFile, "job-file", "f", "", "Path to job specification JSON file")
	cmd.Flags().StringVarP(&scriptFile, "script", "s", "", "Path to SGE-style script with #RESCALE_* metadata")
	cmd.Flags().StringVarP(&jobID, "job-id", "j", "", "Existing job ID to submit (use with --submit only)")
	cmd.Flags().StringSliceVar(&inputFiles, "files", nil, "Input files to upload (supports glob patterns)")
	cmd.Flags().BoolVar(&createOnly, "create", false, "Create job only (don't submit)")
	cmd.Flags().BoolVar(&submitMode, "submit", false, "Create and submit job (default behavior)")
	cmd.Flags().BoolVarP(&endToEnd, "end-to-end", "E", false, "Full workflow: upload → create → submit → monitor → download")
	cmd.Flags().BoolVar(&autoDownload, "download", false, "Auto-download results after job completes (requires --end-to-end)")
	cmd.Flags().BoolVar(&noTar, "no-tar", false, "Accepted for compatibility; has no effect")
	cmd.Flags().IntVarP(&maxConcurrent, "max-concurrent", "m", constants.DefaultMaxConcurrent,
		fmt.Sprintf("Maximum concurrent file uploads (%d-%d)", constants.MinMaxConcurrent, constants.MaxMaxConcurrent))
	cmd.Flags().StringSliceVar(&automations, "automation", nil, "Automation ID(s) to attach (can specify multiple)")

	return cmd
}

// decodeJobFile reads a JSON job specification. Alongside the request it returns
// the top-level keys the decode ignored: typed decoding discards anything
// JobRequest does not model, so without this the caller cannot tell a supported
// field from a misspelled or unsupported one — both simply vanish before the
// request is built.
func decodeJobFile(path string) (*models.JobRequest, []string, error) {
	fileData, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read job file: %w", err)
	}

	var req models.JobRequest
	if err := json.Unmarshal(fileData, &req); err != nil {
		return nil, nil, fmt.Errorf("failed to parse job file: %w", err)
	}

	return &req, models.UnknownJobRequestFields(fileData), nil
}

// newJobsStopCmd creates the 'jobs stop' command.
func newJobsStopCmd() *cobra.Command {
	var jobID string
	var confirm bool

	cmd := &cobra.Command{
		Use:   "stop",
		Short: "Stop a running job",
		Long: `Stop a running or queued job.

WARNING: This operation cannot be undone!

Example:
  rescale-int jobs stop --job-id XxYyZz`,
		RunE: func(cmd *cobra.Command, args []string) error {
			logger := GetLogger()

			if jobID == "" {
				return fmt.Errorf("--job-id (or --id) is required")
			}

			// Confirmation prompt
			if !confirm {
				fmt.Printf("You are about to stop job %s. This cannot be undone.\n", jobID)
				ok, err := confirmDestructive("stopping a job", "--confirm")
				if err != nil {
					return err
				}
				if !ok {
					fmt.Println("Stop cancelled")
					return nil
				}
			}

			// Get API client
			apiClient, err := getAPIClient()
			if err != nil {
				return err
			}

			ctx := GetContext()

			// Stop job
			logger.Info().Str("job_id", jobID).Msg("Stopping job")
			if err := apiClient.StopJob(ctx, jobID); err != nil {
				return fmt.Errorf("failed to stop job: %w", err)
			}

			fmt.Printf("✓ Job stop request sent successfully\n")
			fmt.Printf("  Job ID: %s\n", jobID)
			fmt.Println("\nNote: It may take a few moments for the job to fully stop.")

			return nil
		},
	}

	cmd.Flags().StringVarP(&jobID, "job-id", "j", "", "Job ID (required)")
	cmd.Flags().BoolVarP(&confirm, "confirm", "y", false, "Skip confirmation prompt")
	cmd.MarkFlagRequired("job-id")

	return cmd
}

// newJobsTailCmd creates the 'jobs tail' command for real-time log monitoring.
func newJobsTailCmd() *cobra.Command {
	var jobID string
	var pollInterval int

	cmd := &cobra.Command{
		Use:   "tail",
		Short: "Tail job status logs in real-time",
		Long: `Monitor job status changes in real-time.

This command polls the job status at regular intervals and displays updates.
Press Ctrl+C to stop monitoring.

Example:
  # Monitor job with 5-second polling
  rescale-int jobs tail --job-id XxYyZz --interval 5`,
		RunE: func(cmd *cobra.Command, args []string) error {
			logger := GetLogger()

			if jobID == "" {
				return fmt.Errorf("--job-id (or --id) is required")
			}
			// Before the client is built and the first poll goes out:
			// time.NewTicker panics on a non-positive duration.
			if pollInterval < 1 {
				return fmt.Errorf("--interval must be at least 1 second (got %d)", pollInterval)
			}

			// Get API client
			apiClient, err := getAPIClientFn()
			if err != nil {
				return err
			}

			ctx := GetContext()

			fmt.Printf("Monitoring job %s (polling every %d seconds, Ctrl+C to stop)...\n\n", jobID, pollInterval)

			// Track last status to avoid duplicate prints
			var lastStatus string
			var lastDate string

			ticker := time.NewTicker(time.Duration(pollInterval) * time.Second)
			defer ticker.Stop()

			// Poll immediately on start
			statuses, err := apiClient.GetJobStatuses(ctx, jobID)
			if err != nil {
				return fmt.Errorf("failed to get job statuses: %w", err)
			}

			// Statuses come back newest-first, so the first entry is current.
			if len(statuses) > 0 {
				latest := statuses[0]
				lastStatus = latest.Status
				lastDate = latest.StatusDate
				fmt.Printf("[%s] %s", latest.StatusDate, latest.Status)
				if latest.StatusReason != "" {
					fmt.Printf(" - %s", latest.StatusReason)
				}
				fmt.Println()

				// A job that is already finished when tail starts must not wait
				// for a transition that will never come.
				if watch.TerminalStatuses[latest.Status] {
					fmt.Printf("\nJob reached terminal state: %s\n", latest.Status)
					return nil
				}
			}

			// Poll for updates. Ctrl+C cancels the shared context, and only this
			// select answers it: a poll made with a cancelled context fails, and
			// the error path below retries, so waiting on the ticker alone kept
			// the command polling for as long as the process lived.
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-ticker.C:
				}

				statuses, err := apiClient.GetJobStatuses(ctx, jobID)
				if err != nil {
					logger.Error().Err(err).Msg("Failed to get job statuses")
					continue
				}

				if len(statuses) == 0 {
					continue
				}
				latest := statuses[0]

				// Only print if status or date changed
				if latest.Status != lastStatus || latest.StatusDate != lastDate {
					lastStatus = latest.Status
					lastDate = latest.StatusDate

					fmt.Printf("[%s] %s", latest.StatusDate, latest.Status)
					if latest.StatusReason != "" {
						fmt.Printf(" - %s", latest.StatusReason)
					}
					fmt.Println()
				}

				// Checked on every poll rather than only on change: a repeated
				// terminal status still has to end the loop. Tail only reports,
				// so it returns nil for every terminal status.
				if watch.TerminalStatuses[latest.Status] {
					fmt.Printf("\nJob reached terminal state: %s\n", latest.Status)
					return nil
				}
			}
		},
	}

	cmd.Flags().StringVarP(&jobID, "job-id", "j", "", "Job ID (required)")
	cmd.Flags().IntVarP(&pollInterval, "interval", "i", 10, "Polling interval in seconds (minimum 1)")
	cmd.MarkFlagRequired("job-id")

	return cmd
}

// newJobsListFilesCmd creates the 'jobs listfiles' command.
func newJobsListFilesCmd() *cobra.Command {
	var jobID string

	cmd := &cobra.Command{
		Use:   "listfiles",
		Short: "List output files for a job",
		Long: `List all output files generated by a job.

Example:
  rescale-int jobs listfiles --job-id XxYyZz`,
		RunE: func(cmd *cobra.Command, args []string) error {
			logger := GetLogger()

			if jobID == "" {
				return fmt.Errorf("--job-id (or --id) is required")
			}

			// Get API client (via the test seam, so a command test can reach RunE)
			apiClient, err := getAPIClientFn()
			if err != nil {
				return err
			}

			ctx := GetContext()

			// List job files
			fmt.Printf("Fetching output files for job %s...\n", jobID)
			logger.Info().Str("job_id", jobID).Msg("Fetching job files")
			files, err := apiClient.ListJobFiles(ctx, jobID)
			if err != nil {
				return fmt.Errorf("failed to list job files: %w", err)
			}

			if len(files) == 0 {
				fmt.Println("No output files found for this job")
				return nil
			}

			// Display files
			fmt.Printf("Output files for job %s:\n\n", jobID)

			for i, file := range files {
				sizeMB := float64(file.DecryptedSize) / (1024 * 1024)
				fmt.Printf("File #%d:\n", i+1)
				fmt.Printf("  ID: %s\n", file.ID)
				fmt.Printf("  Name: %s\n", file.Name)
				fmt.Printf("  Size: %.2f MB\n", sizeMB)
				fmt.Printf("  Uploaded: %s\n", file.DateUploaded)
				if file.RelativePath != "" {
					fmt.Printf("  Path: %s\n", file.RelativePath)
				}
				fmt.Println()
			}

			fmt.Printf("Total: %d file(s)\n", len(files))

			return nil
		},
	}

	cmd.Flags().StringVarP(&jobID, "job-id", "j", "", "Job ID (required)")
	cmd.MarkFlagRequired("job-id")

	return cmd
}

// newJobsDownloadCmd creates the 'jobs download' command.
func newJobsDownloadCmd() *cobra.Command {
	var jobID string
	var fileID string
	var outputPath string
	var outputDir string
	var maxConcurrent int
	var overwriteAll bool
	var skipAll bool
	var resumeAll bool
	var skipChecksum bool
	var filterPatterns string
	var excludePatterns string
	var searchTerms string
	var pathFilterPatterns string

	cmd := &cobra.Command{
		Use:   "download",
		Short: "Download job output files",
		Long: `Download job output files with concurrent download support and filtering.

MODE 1: Download all job output files (default)
  Download all output files from a job to a directory, preserving relative paths.
  Supports concurrent downloads, filtering, and conflict resolution.

MODE 2: Download specific file (--file-id)
  Download a single file by file ID to the file path --output (default:
  ./<file name>). Only MODE 2 takes --output, and only MODE 1 takes --outdir,
  --max-concurrent and the filter flags; each is refused in the other mode.

Existing files (both modes): with no flag, or with --skip, a file already on
disk at its expected size is kept and one of any other size is downloaded
again; --overwrite replaces it and --resume continues an interrupted download.
Give at most one of the three. There is no prompt.

Examples:
  # Download all job output files to directory (concurrent)
  rescale-int jobs download -j XxYyZz -d ./results

  # Download with high concurrency
  rescale-int jobs download -j XxYyZz --max-concurrent 10

  # Download only specific file types
  rescale-int jobs download -j XxYyZz --filter "*.dat,*.log"

  # Download all except debug files
  rescale-int jobs download -j XxYyZz --exclude "debug*,temp*"

  # Download files containing "results" in filename
  rescale-int jobs download -j XxYyZz --search "results"

  # Combined filters (include .dat files, exclude debug files, must contain "final")
  rescale-int jobs download -j XxYyZz --filter "*.dat" --exclude "debug*" --search "final"

  # Download files from specific folder paths (--path-filter)
  rescale-int jobs download -j XxYyZz --path-filter "run_1/*.dat"
  rescale-int jobs download -j XxYyZz --path-filter "run_*/output/*"
  rescale-int jobs download -j XxYyZz --path-filter "**/results/*.csv"

  # Download all files, overwriting existing
  rescale-int jobs download --job-id XxYyZz --overwrite

  # Download specific file by ID
  rescale-int jobs download --job-id XxYyZz --file-id AbCdEf --output /path/to/file.dat`,
		RunE: func(cmd *cobra.Command, args []string) error {
			logger := GetLogger()

			if err := rejectBothIDSpellings(cmd); err != nil {
				return err
			}
			if jobID == "" {
				return fmt.Errorf("--job-id (or --id) is required")
			}

			// Validate conflict flags (only one can be set)
			conflictFlags := 0
			if overwriteAll {
				conflictFlags++
			}
			if skipAll {
				conflictFlags++
			}
			if resumeAll {
				conflictFlags++
			}
			if conflictFlags > 1 {
				return fmt.Errorf("only one of --overwrite, --skip, or --resume can be specified")
			}

			// Each mode refuses the other's flags rather than ignore them: one
			// file has no list to filter or share out between workers, and
			// --output is that file's path, not a directory.
			if fileID != "" {
				if cmd.Flags().Changed("outdir") {
					return fmt.Errorf("--outdir applies only when downloading all of a job's files; with --file-id, use --output to set the file's path")
				}
				for _, name := range []string{"max-concurrent", "filter", "exclude", "search", "path-filter"} {
					if cmd.Flags().Changed(name) {
						return fmt.Errorf("--%s applies only when downloading all of a job's files, not with --file-id", name)
					}
				}
				if namesDirectory(outputPath) {
					return fmt.Errorf("--output %s names a directory; give the path of the file to write", outputPath)
				}
			} else if cmd.Flags().Changed("output") {
				return fmt.Errorf("--output applies only when downloading one file with --file-id; to set the directory for all of a job's files, use --outdir")
			}
			if err := config.CheckMaxConcurrent(maxConcurrent, "--max-concurrent"); err != nil {
				return err
			}

			// Get API client
			apiClient, err := getAPIClientFn()
			if err != nil {
				return err
			}

			ctx := GetContext()

			// MODE 1: Download all files if no specific file ID provided
			if fileID == "" {
				// Determine output directory
				if outputDir == "" {
					outputDir = "."
				}

				// Parse filter patterns
				filterList := filter.ParsePatternList(filterPatterns)
				excludeList := filter.ParsePatternList(excludePatterns)
				searchList := filter.ParsePatternList(searchTerms)
				pathFilterList := filter.ParsePatternList(pathFilterPatterns)

				// Use helper function for symmetry with files download
				return executeJobDownload(ctx, jobID, outputDir, maxConcurrent, overwriteAll, skipAll, resumeAll, skipChecksum, filterList, excludeList, searchList, pathFilterList, apiClient, logger)
			}

			// MODE 2: Download specific file
			logger.Info().Str("file_id", fileID).Msg("Downloading specific file")

			inthttp.WarmupProxyIfNeeded(ctx, apiClient.GetConfig())

			// Get file info
			fileInfo, err := apiClient.GetFileInfo(ctx, fileID)
			if err != nil {
				return fmt.Errorf("failed to get file info: %w", err)
			}

			// Without --output the server's name is the local path.
			if outputPath == "" {
				if err := validation.ValidateFilename(fileInfo.Name); err != nil {
					return fmt.Errorf("invalid filename from API for file %s: %w", fileID, err)
				}
				outputPath = filepath.Join(".", fileInfo.Name)
			}

			// The name is shown, not used, when --output is given: quoted if unsafe.
			name := validation.QuoteUnsafe(fileInfo.Name)
			fmt.Printf("Downloading file: %s\n", name)
			fmt.Printf("  Size: %.2f MB\n", float64(fileInfo.DecryptedSize)/(1024*1024))
			fmt.Printf("  Output: %s\n\n", outputPath)

			// A batch of one, so the conflict flags and --skip-checksum act
			// exactly as they do for a whole job.
			return runDownloadBatch(ctx, []cliDownloadItem{{
				fileID:    fileID,
				name:      name,
				size:      fileInfo.DecryptedSize,
				localPath: outputPath,
				cloudFile: fileInfo,
			}}, downloadBatchOptions{
				label:          "JOB-DOWNLOAD",
				jobID:          jobID,
				maxConcurrent:  1,
				skipChecksum:   skipChecksum,
				conflictMode:   initialDownloadConflictMode(overwriteAll, skipAll, resumeAll),
				makeParentDirs: true,
				announceSkip:   true,
				apiClient:      apiClient,
				logger:         logger,
			})
		},
	}

	cmd.Flags().StringVarP(&jobID, "job-id", "j", "", "Job ID (required; --id is accepted too)")
	cmd.Flags().StringVar(&jobID, "id", "", "Job ID (alias for --job-id)")
	cmd.Flags().StringVar(&fileID, "file-id", "", "Specific file ID to download (optional, downloads all files if not specified)")
	cmd.Flags().StringVarP(&outputDir, "outdir", "d", "", "Output directory for batch download (default: current directory)")
	cmd.Flags().StringVarP(&outputPath, "output", "o", "", "Output file path for single file download")
	cmd.Flags().IntVarP(&maxConcurrent, "max-concurrent", "m", constants.DefaultMaxConcurrent,
		fmt.Sprintf("Maximum concurrent downloads (%d-%d)", constants.MinMaxConcurrent, constants.MaxMaxConcurrent))
	cmd.Flags().BoolVarP(&overwriteAll, "overwrite", "w", false, "Overwrite existing files without prompting")
	cmd.Flags().BoolVarP(&skipAll, "skip", "S", false, "Skip existing files without prompting")
	cmd.Flags().BoolVarP(&resumeAll, "resume", "r", false, "Resume interrupted downloads without prompting")
	cmd.Flags().BoolVar(&skipChecksum, "skip-checksum", false, skipChecksumUsage)
	cmd.Flags().StringVar(&filterPatterns, "filter", "", "Include only files matching these patterns (comma-separated glob patterns, e.g. \"*.dat,*.log\")")
	cmd.Flags().StringVarP(&excludePatterns, "exclude", "x", "", "Exclude files matching these patterns (comma-separated glob patterns, e.g. \"debug*,temp*\")")
	cmd.Flags().StringVarP(&searchTerms, "search", "s", "", "Include only files containing these terms in filename (comma-separated, case-insensitive)")
	cmd.Flags().StringVar(&pathFilterPatterns, "path-filter", "", "Include only files matching these path patterns (supports ** for recursive matching, e.g. \"run_1/*.dat\" or \"**/results/*\")")

	// No MarkFlagRequired — see newJobsGetCmd.

	return cmd
}

// uploadAndCreateJob uploads any input files, associates them with the job
// request, and creates the job. Shared by the create-only and submit workflows,
// which differ only in what they do with the created job.
func uploadAndCreateJob(
	ctx context.Context,
	jobReq *models.JobRequest,
	inputFiles []string,
	maxConcurrent int,
	apiClient *api.Client,
	logger *logging.Logger,
) (*models.JobResponse, error) {
	// Upload files if specified
	var uploadedFileIDs []string
	if len(inputFiles) > 0 {
		logger.Info().Int("count", len(inputFiles)).Msg("Uploading input files")
		fileIDs, err := uploadFilesWithIDsFn(ctx, inputFiles, "", maxConcurrent, false, nil, apiClient, logger, false)
		if err != nil {
			return nil, fmt.Errorf("file upload failed: %w", err)
		}
		uploadedFileIDs = fileIDs

		// Associate files with job
		if len(jobReq.JobAnalyses) > 0 {
			inputFileRequests := make([]models.InputFileRequest, len(uploadedFileIDs))
			for i, fileID := range uploadedFileIDs {
				inputFileRequests[i] = models.InputFileRequest{ID: fileID}
			}
			jobReq.JobAnalyses[0].InputFiles = append(jobReq.JobAnalyses[0].InputFiles, inputFileRequests...)
			logger.Info().Int("count", len(uploadedFileIDs)).Msg("Associated files with job")
		}
		fmt.Printf("\n✓ Uploaded %d file(s)\n\n", len(uploadedFileIDs))
	}

	// Create job
	logger.Info().Str("name", jobReq.Name).Msg("Creating job")
	jobResp, err := apiClient.CreateJob(ctx, *jobReq)
	if err != nil {
		return nil, fmt.Errorf("failed to create job: %w", err)
	}
	tagCreatedJob(ctx, apiClient, jobResp.ID, jobReq.Tags)

	return jobResp, nil
}

// tagCreatedJob adds the request's tags to the job just created. A tag that
// is not added is a warning, not a failure: the job exists either way.
func tagCreatedJob(ctx context.Context, apiClient *api.Client, jobID string, tags []string) {
	if err := apiClient.AddJobTags(ctx, jobID, tags); err != nil {
		fmt.Printf("⚠️  Job %s was created, but these tags were not added; add them on the Rescale platform:\n%v\n", jobID, err)
	}
}

// runCreateOnlyWorkflow handles creating a job without submitting
func runCreateOnlyWorkflow(
	ctx context.Context,
	jobReq *models.JobRequest,
	inputFiles []string,
	noTar bool,
	maxConcurrent int,
	apiClient *api.Client,
	logger *logging.Logger,
) error {
	jobResp, err := uploadAndCreateJob(ctx, jobReq, inputFiles, maxConcurrent, apiClient, logger)
	if err != nil {
		return err
	}

	fmt.Printf("✓ Job created (not submitted)\n")
	fmt.Printf("  Job ID: %s\n", jobResp.ID)
	fmt.Printf("  Name: %s\n", jobResp.Name)
	fmt.Printf("\nTo submit this job later, run:\n")
	fmt.Printf("  rescale-int jobs submit --job-id %s\n", jobResp.ID)

	return nil
}

// runSubmitWorkflow handles creating and submitting a job
func runSubmitWorkflow(
	ctx context.Context,
	jobReq *models.JobRequest,
	inputFiles []string,
	noTar bool,
	maxConcurrent int,
	apiClient *api.Client,
	logger *logging.Logger,
) error {
	jobResp, err := uploadAndCreateJob(ctx, jobReq, inputFiles, maxConcurrent, apiClient, logger)
	if err != nil {
		return err
	}

	fmt.Printf("✓ Job created: %s\n", jobResp.ID)
	fmt.Printf("  Name: %s\n", jobResp.Name)

	// Submit job automatically
	logger.Info().Str("job_id", jobResp.ID).Msg("Submitting job")
	if err := apiClient.SubmitJob(ctx, jobResp.ID); err != nil {
		return fmt.Errorf("failed to submit job: %w", err)
	}

	fmt.Printf("✓ Job submitted successfully\n")
	fmt.Printf("  Job ID: %s\n", jobResp.ID)

	return nil
}

// runEndToEndJobWorkflow handles the complete end-to-end workflow
func runEndToEndJobWorkflow(
	ctx context.Context,
	jobReq *models.JobRequest,
	inputFiles []string,
	autoDownload bool,
	noTar bool,
	maxConcurrent int,
	apiClient *api.Client,
	logger *logging.Logger,
) error {
	fmt.Println("\n" + strings.Repeat("=", 70))
	fmt.Println("  END-TO-END JOB WORKFLOW")
	fmt.Println(strings.Repeat("=", 70))

	// Step 1: Upload input files if specified
	var uploadedFileIDs []string
	if len(inputFiles) > 0 {
		fmt.Println("\n[1/4] Uploading input files...")
		fmt.Println(strings.Repeat("-", 70))

		fileIDs, err := UploadFilesWithIDs(ctx, inputFiles, "", maxConcurrent, false, nil, apiClient, logger, false)
		if err != nil {
			return fmt.Errorf("file upload failed: %w", err)
		}
		uploadedFileIDs = fileIDs

		// Associate files with job
		if len(jobReq.JobAnalyses) > 0 {
			inputFileRequests := make([]models.InputFileRequest, len(uploadedFileIDs))
			for i, fileID := range uploadedFileIDs {
				inputFileRequests[i] = models.InputFileRequest{ID: fileID}
			}
			jobReq.JobAnalyses[0].InputFiles = append(jobReq.JobAnalyses[0].InputFiles, inputFileRequests...)
			logger.Info().Int("count", len(uploadedFileIDs)).Msg("Associated files with job")
		}
	} else {
		fmt.Println("\n[1/4] No input files to upload (skipped)")
	}

	// Step 2: Create and submit job
	fmt.Println("\n[2/4] Creating and submitting job...")
	fmt.Println(strings.Repeat("-", 70))

	logger.Info().Str("name", jobReq.Name).Msg("Creating job")
	jobResp, err := apiClient.CreateJob(ctx, *jobReq)
	if err != nil {
		return fmt.Errorf("failed to create job: %w", err)
	}

	fmt.Printf("✓ Job created: %s\n", jobResp.ID)
	fmt.Printf("  Name: %s\n", jobResp.Name)
	tagCreatedJob(ctx, apiClient, jobResp.ID, jobReq.Tags)

	logger.Info().Str("job_id", jobResp.ID).Msg("Submitting job")
	if err := apiClient.SubmitJob(ctx, jobResp.ID); err != nil {
		return fmt.Errorf("failed to submit job: %w", err)
	}

	fmt.Printf("✓ Job submitted successfully\n")

	// Step 3: Monitor job status
	fmt.Println("\n[3/4] Monitoring job status...")
	fmt.Println(strings.Repeat("-", 70))
	fmt.Println("Press Ctrl+C to stop monitoring (job will continue running)")

	if err := monitorJobUntilComplete(ctx, jobResp.ID, apiClient, logger); err != nil {
		logger.Warn().Err(err).Msg("Monitoring stopped")
		fmt.Printf("\n⚠️  Monitoring stopped: %v\n", err)
		fmt.Printf("Job ID: %s (use 'rescale-int jobs get --id %s' to check status)\n", jobResp.ID, jobResp.ID)
		return nil // Not a fatal error - job is still running
	}

	// Step 4: Download results if requested
	if autoDownload {
		fmt.Println("\n[4/4] Downloading job results...")
		fmt.Println(strings.Repeat("-", 70))

		if err := downloadJobResults(ctx, jobResp.ID, apiClient, logger); err != nil {
			return fmt.Errorf("failed to download results: %w", err)
		}
	} else {
		fmt.Println("\n[4/4] Download skipped (use --download to auto-download results)")
		fmt.Printf("\nTo download results manually:\n")
		fmt.Printf("  rescale-int jobs download --id %s\n", jobResp.ID)
	}

	fmt.Println("\n" + strings.Repeat("=", 70))
	fmt.Println("  END-TO-END WORKFLOW COMPLETE")
	fmt.Println(strings.Repeat("=", 70))
	fmt.Printf("\nJob ID: %s\n", jobResp.ID)

	return nil
}

// jobMonitorInterval is the poll interval for monitorJobUntilComplete. A
// variable so tests can drive the loop without waiting on the real ticker.
var jobMonitorInterval = constants.JobTailTickerInterval

// monitorJobUntilComplete monitors job status with live updates until the job
// reaches a terminal status. Returns nil only for Completed.
func monitorJobUntilComplete(ctx context.Context, jobID string, apiClient *api.Client, logger *logging.Logger) error {
	lastStatus := ""
	ticker := time.NewTicker(jobMonitorInterval)
	defer ticker.Stop()

	consecutiveErrors := 0
	lastProgressMsg := time.Now()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			// Show periodic "still monitoring" message
			if time.Since(lastProgressMsg) > constants.JobProgressLogInterval {
				fmt.Printf("⏳ Still monitoring job %s...\n", jobID)
				lastProgressMsg = time.Now()
			}

			// Add per-request timeout
			// Note: GetJob() doesn't return jobStatus - use GetJobStatuses() instead
			// See models/job.go comment: "The /jobs/{id}/ GET endpoint does NOT include jobStatus"
			reqCtx, cancel := context.WithTimeout(ctx, constants.APIContextTimeout)
			statuses, err := apiClient.GetJobStatuses(reqCtx, jobID)
			cancel()

			if err != nil {
				consecutiveErrors++
				logger.Warn().Err(err).Int("consecutiveErrors", consecutiveErrors).
					Msg("Failed to get job status")

				// Abort after too many consecutive errors
				if consecutiveErrors >= constants.MaxConsecutiveWatchErrors {
					return fmt.Errorf("failed to get job status after %d attempts: %w",
						consecutiveErrors, err)
				}
				continue // Retry
			}

			consecutiveErrors = 0 // Reset on success

			// Statuses are returned newest-first; first entry is current status
			if len(statuses) == 0 {
				logger.Warn().Msg("No status entries returned for job")
				continue
			}
			currentStatus := statuses[0].Status
			if currentStatus != lastStatus {
				// Status changed, show update
				timestamp := time.Now().Format("15:04:05")
				fmt.Printf("[%s] Status: %s\n", timestamp, currentStatus)
				lastStatus = currentStatus
			}

			// Check if job is finished. Only Completed counts as success —
			// Stopped and Force Stopped end the job without producing results.
			if watch.TerminalStatuses[currentStatus] {
				if currentStatus == watch.StatusCompleted {
					fmt.Printf("\n✓ Job completed successfully\n")
					return nil
				}
				fmt.Printf("\n✗ Job ended with status: %s\n", currentStatus)
				return fmt.Errorf("job ended with status: %s", currentStatus)
			}
		}
	}
}

// resolveAnalysisVersion delegates to the shared analysis.ResolveVersion utility.
func resolveAnalysisVersion(ctx context.Context, apiClient *api.Client, analysisCode, versionInput string) string {
	return analysis.ResolveVersion(ctx, apiClient, analysisCode, versionInput)
}

// downloadJobResults downloads all output files from a completed job
// Uses the same modern infrastructure as the jobs download command
func downloadJobResults(ctx context.Context, jobID string, apiClient *api.Client, logger *logging.Logger) error {
	fmt.Println()
	fmt.Println("======================================================================")
	fmt.Println("  DOWNLOADING JOB RESULTS")
	fmt.Println("======================================================================")
	fmt.Println()

	// Create output directory: job_<jobID>_results/
	outputDir := fmt.Sprintf("job_%s_results", jobID)

	// Use the same helper as jobs download command for consistency
	// This provides concurrent downloads, modern progress UI, and fixes zerolog warnings
	// No filters for E2E workflow - download all files
	// Use strict checksum verification (skipChecksum=false)
	return executeJobDownload(ctx, jobID, outputDir, 5, false, false, false, false, nil, nil, nil, nil, apiClient, logger)
}
