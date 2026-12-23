// Package cli provides PUR (Parallel Uploader and Runner) commands.
package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/http"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/pur/filescan"
	"github.com/rescale/rescale-int/internal/pur/pattern"
	"github.com/rescale/rescale-int/internal/pur/pipeline"
	"github.com/rescale/rescale-int/internal/pur/state"
	"github.com/rescale/rescale-int/internal/pur/validation"
	"github.com/rescale/rescale-int/internal/reporting"
	"github.com/rescale/rescale-int/internal/transfer/folder"
	"github.com/rescale/rescale-int/internal/util/multipart"
	"github.com/rescale/rescale-int/internal/util/tags"
)

// newPURCmd creates the 'pur' command group.
func newPURCmd() *cobra.Command {
	purCmd := &cobra.Command{
		Use:   "pur",
		Short: "PUR (Parallel Upload and Run) for Rescale",
		Long:  `PUR (Parallel Upload and Run) commands for batch job submission.`,
	}

	// Add PUR subcommands
	purCmd.AddCommand(newMakeDirsCSVCmd())
	purCmd.AddCommand(newScanFilesCmd())
	purCmd.AddCommand(newDOECmd())
	purCmd.AddCommand(newPlanCmd())
	purCmd.AddCommand(newRunCmd())
	purCmd.AddCommand(newResumeCmd())
	purCmd.AddCommand(newSubmitExistingCmd())

	return purCmd
}

// newMakeDirsCSVCmd creates the 'make-dirs-csv' command.
func newMakeDirsCSVCmd() *cobra.Command {
	var templatePath string
	var outputPath string
	var dirPattern string
	var overwrite bool
	var iteratePatterns bool
	var commandPatternTest bool
	var cwd string
	var runSubpath string
	var validationPattern string
	var startIndex int
	var partDirs []string

	cmd := &cobra.Command{
		Use:   "make-dirs-csv",
		Short: "Generate jobs CSV from directory pattern",
		Long: `Generate a jobs CSV file by scanning directories matching a pattern.

This command scans for directories matching the pattern and creates a jobs CSV
file with one job per directory, using the template CSV as a base.

Use --part-dirs for multi-part mode to scan multiple project directories
(e.g., DOE_1,DOE_2,DOE_3). Job names will include a project suffix for uniqueness.

Use --iterate-command-patterns to automatically vary numeric patterns in the
template command across jobs (e.g., data_1.txt becomes data_2.txt for Run_2).

Use --command-pattern-test to preview detected patterns without generating CSV.

Examples:
  rescale-int pur make-dirs-csv --template template.csv --output jobs.csv --pattern "Run_*"
  rescale-int pur make-dirs-csv --template template.csv --output jobs.csv --pattern "Run_*" --iterate-command-patterns
  rescale-int pur make-dirs-csv --template template.csv --pattern "Run_*" --command-pattern-test
  rescale-int pur make-dirs-csv --template template.csv --output jobs.csv --pattern "Run_*" \
    --part-dirs /data/DOE_1,/data/DOE_2,/data/DOE_3 --validation-pattern "*.avg.fnc"`,
		Args: noArguments("to give several directories, use --part-dirs a,b or repeat --part-dirs, and quote a pattern (--pattern \"Run_*\")"),
		RunE: func(cmd *cobra.Command, args []string) error {
			logger := GetLogger()

			if templatePath == "" {
				return fmt.Errorf("--template is required")
			}
			if dirPattern == "" {
				return fmt.Errorf("--pattern is required")
			}

			// Load template
			templateJobs, err := config.LoadJobsCSV(templatePath)
			if err != nil {
				return reporting.UsageError(fmt.Errorf("failed to load template: %w", err))
			}

			// Use first row as template; LoadJobsCSV returns at least one
			tmpl := templateJobs[0]

			// --command-pattern-test: preview pattern detection and exit
			if commandPatternTest {
				patterns := pattern.DetectNumericPatterns(tmpl.Command)
				if len(patterns) == 0 {
					fmt.Println("No numeric patterns detected in command:")
					fmt.Printf("  %s\n", tmpl.Command)
					return nil
				}

				fmt.Printf("Command: %s\n\n", tmpl.Command)
				fmt.Printf("Detected %d pattern(s):\n", len(patterns))
				for i, p := range patterns {
					fmt.Printf("  [%d] %q  (prefix=%q number=%q suffix=%q)\n", i+1, p.FullMatch, p.Prefix, p.Number, p.Suffix)
				}

				templateIdx := pattern.ExtractIndexFromJobName(tmpl.JobName)
				fmt.Printf("\nTemplate index (from job name %q): %d\n", tmpl.JobName, templateIdx)
				fmt.Println("\nPreview of iteration:")
				for _, idx := range []int{1, 2, 3, 5, 10} {
					iterated := pattern.IterateCommandPatterns(tmpl.Command, templateIdx, idx)
					fmt.Printf("  index=%d: %s\n", idx, iterated)
				}
				return nil
			}

			if outputPath == "" {
				return fmt.Errorf("--output is required")
			}
			if err := refuseExistingOutput(outputPath, overwrite); err != nil {
				return err
			}

			logger.Info().
				Str("template", templatePath).
				Str("output", outputPath).
				Str("pattern", dirPattern).
				Bool("iteratePatterns", iteratePatterns).
				Msg("Generating jobs CSV from directories")

			baseJobName := strings.TrimSuffix(tmpl.JobName, "_1")
			if baseJobName == "" {
				baseJobName = "Job"
			}

			skipped := 0
			scanOpts := multipart.ScanOpts{
				Pattern:           filepath.Base(dirPattern),
				ValidationPattern: validationPattern,
				BaseJobName:       baseJobName,
				StartIndex:        startIndex,
				RunSubpath:        runSubpath,
				// Said per directory, or the batch is quietly smaller than the folders.
				OnSkip: func(dir, reason string) {
					skipped++
					logger.Info().Str("dir", dir).Msg("Skipped directory: " + reason)
				},
			}

			if len(partDirs) > 0 {
				// Multi-part mode
				scanOpts.PartDirs = partDirs
				logger.Info().Int("partDirs", len(partDirs)).Msg("Multi-part mode enabled")
			} else {
				// Single-directory mode
				baseDir := cwd
				if baseDir == "" {
					baseDir = filepath.Dir(dirPattern)
					if baseDir == "." {
						baseDir, err = os.Getwd()
						if err != nil {
							return fmt.Errorf("failed to get current directory: %w", err)
						}
					}
				}
				scanOpts.SingleDir = baseDir
			}

			results, err := multipart.ScanDirectories(scanOpts)
			if err != nil {
				return fmt.Errorf("directory scan failed: %w", err)
			}

			// Convert ScanResults to JobSpecs
			templateIdx := pattern.ExtractIndexFromJobName(tmpl.JobName)
			var jobs []models.JobSpec
			for _, r := range results {
				job := tmpl
				job.JobName = r.JobName
				job.Directory = r.Directory
				// As in the GUI's directory scan: each job archives the directory
				// found for it, not a file list inherited from a scan template.
				job.LocalInputFiles = nil

				// Iterate command patterns if requested
				if iteratePatterns {
					job.Command = pattern.IterateCommandPatterns(tmpl.Command, templateIdx, r.DirNumber)
				}

				jobs = append(jobs, job)
				logger.Info().Str("dir", filepath.Base(r.Directory)).Str("job", r.JobName).Msg("Added job")
			}

			// Save jobs CSV
			if err := config.SaveJobsCSV(outputPath, jobs); err != nil {
				return fmt.Errorf("failed to save jobs CSV: %w", err)
			}

			logger.Info().
				Int("count", len(jobs)).
				Str("output", outputPath).
				Msg("Jobs CSV generated successfully")

			fmt.Printf("Generated %d jobs in %s", len(jobs), outputPath)
			if skipped > 0 {
				fmt.Printf(" (%d skipped, listed above)", skipped)
			}
			fmt.Println()
			return nil
		},
	}

	cmd.Flags().StringVarP(&templatePath, "template", "t", "", "Template CSV file (required)")
	cmd.Flags().StringVarP(&outputPath, "output", "o", "", "Output jobs CSV file (required unless --command-pattern-test)")
	cmd.Flags().StringVarP(&dirPattern, "pattern", "p", "", "Directory pattern, e.g., 'Run_*' (required)")
	cmd.Flags().BoolVar(&overwrite, "overwrite", false, "Overwrite existing output file")
	cmd.Flags().BoolVar(&iteratePatterns, "iterate-command-patterns", false, "Vary command across runs by iterating numeric patterns")
	cmd.Flags().BoolVar(&commandPatternTest, "command-pattern-test", false, "Preview pattern detection without generating CSV")
	cmd.Flags().StringVar(&cwd, "cwd", "", "Working directory (default: current directory)")
	cmd.Flags().StringVar(&runSubpath, "run-subpath", "", "Subdirectory path to navigate before finding runs")
	cmd.Flags().StringVar(&validationPattern, "validation-pattern", "", "File pattern to validate directories")
	cmd.Flags().IntVar(&startIndex, "start-index", 1, "Starting index for job numbering")
	cmd.Flags().StringSliceVar(&partDirs, "part-dirs", nil, "Project directories for multi-part mode (e.g., DOE_1,DOE_2,DOE_3)")

	cmd.MarkFlagRequired("template")
	cmd.MarkFlagRequired("pattern")

	return cmd
}

// newScanFilesCmd creates the 'scan-files' command.
func newScanFilesCmd() *cobra.Command {
	var rootDir string
	var primaryPattern string
	var secondaryPatterns []string
	var templatePath string
	var outputPath string
	var outputJSON bool
	var overwrite bool
	var recursive bool

	cmd := &cobra.Command{
		Use:   "scan-files",
		Short: "Scan for primary files and attach secondary files",
		Long: `Scan for primary files matching a pattern and attach secondary files to create jobs.

This command uses the unified file scanning backend shared with the GUI.
Each primary file becomes a job, with optional secondary files attached.

Secondary patterns support:
  - Wildcards: "*" is replaced with primary file's basename (e.g., "*.mesh" for "model.inp" becomes "model.mesh")
  - Subpaths: Relative paths like "../meshes/*.cfg" are resolved from primary file's directory
  - Required/Optional: Append ":required" or ":optional" (default: required)

Examples:
  # Scan for .inp files with required .mesh secondary
  rescale-int pur scan-files --root /data --primary "*.inp" --secondary "*.mesh"

  # With optional config from parent directory
  rescale-int pur scan-files --root /data --primary "inputs/*.inp" \
    --secondary "*.mesh:required" --secondary "../common.cfg:optional"

  # Generate jobs.csv from template
  rescale-int pur scan-files --root /data --primary "*.inp" \
    --template template.csv --output jobs.csv`,
		Args: noArguments("--primary takes one pattern, so quote it (--primary \"*.inp\"); to give several secondary patterns, repeat --secondary and quote each one"),
		RunE: func(cmd *cobra.Command, args []string) error {
			logger := GetLogger()

			if primaryPattern == "" {
				return fmt.Errorf("--primary is required")
			}

			patterns := make([]filescan.SecondaryPattern, 0, len(secondaryPatterns))
			for _, sp := range secondaryPatterns {
				required := true
				pattern := sp
				if strings.HasSuffix(sp, ":optional") {
					required = false
					pattern = strings.TrimSuffix(sp, ":optional")
				} else if strings.HasSuffix(sp, ":required") {
					pattern = strings.TrimSuffix(sp, ":required")
				}
				patterns = append(patterns, filescan.SecondaryPattern{
					Pattern:  pattern,
					Required: required,
				})
			}

			if rootDir == "" {
				var err error
				rootDir, err = os.Getwd()
				if err != nil {
					return fmt.Errorf("failed to get current directory: %w", err)
				}
			}

			// --json prints the JSON alone, as the other --json commands do.
			if !outputJSON {
				logger.Info().
					Str("root", rootDir).
					Str("primary", primaryPattern).
					Int("secondaryCount", len(patterns)).
					Msg("Scanning for files")
			}

			result := filescan.ScanFiles(filescan.ScanOptions{
				RootDir:           rootDir,
				PrimaryPattern:    primaryPattern,
				SecondaryPatterns: patterns,
				Recursive:         recursive,
			})

			if result.Error != "" {
				return fmt.Errorf("scan failed: %s", result.Error)
			}

			if outputJSON {
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(result)
			}

			generate := templatePath != "" && outputPath != ""

			// The jobs are built before anything is printed, so the summary can
			// report the count the CSV will actually hold: rendering skips files
			// the scan matched, and the scan's own count announced jobs the run
			// then declined to generate.
			var jobs []models.JobSpec
			skipped := append([]string(nil), result.SkippedFiles...)
			warnings := result.Warnings

			if generate {
				if err := refuseExistingOutput(outputPath, overwrite); err != nil {
					return err
				}

				templateJobs, err := config.LoadJobsCSV(templatePath)
				if err != nil {
					return reporting.UsageError(fmt.Errorf("failed to load template: %w", err))
				}

				var renderSkips, templateWarnings []string
				jobs, renderSkips, templateWarnings, err = filescan.BuildJobs(templateJobs[0], result.Jobs)
				if err != nil {
					return reporting.UsageError(err) // the template's own mistake
				}
				// A file the template could not render is as skipped as one the
				// scan itself passed over, so the summary reports them together.
				skipped = append(skipped, renderSkips...)
				warnings = append(warnings, templateWarnings...)
			}

			created := result.MatchCount
			if generate {
				created = len(jobs)
			}

			fmt.Printf("\nScan Results:\n")
			fmt.Printf("  Total primary files found: %d\n", result.TotalCount)
			fmt.Printf("  Jobs created: %d\n", created)
			if len(skipped) > 0 {
				fmt.Printf("  Skipped: %d\n", len(skipped))
				for _, skip := range skipped {
					fmt.Printf("    - %s\n", skip)
				}
			}
			if len(warnings) > 0 {
				fmt.Printf("  Warnings:\n")
				for _, w := range warnings {
					fmt.Printf("    - %s\n", w)
				}
			}

			if generate {
				// Nothing built means every matched file was skipped, and the
				// reasons are listed above. Writing anyway produced a header-only
				// CSV that LoadJobsCSV refuses — and under --overwrite that write
				// had already destroyed a working file.
				if len(jobs) == 0 {
					return fmt.Errorf("no jobs to write to %s: all %d matched files were skipped, "+
						"for the reasons listed above", outputPath, result.TotalCount)
				}

				if err := config.SaveJobsCSV(outputPath, jobs); err != nil {
					return fmt.Errorf("failed to save jobs CSV: %w", err)
				}

				fmt.Printf("\n✓ Generated %d jobs in %s\n", len(jobs), outputPath)
			} else {
				fmt.Printf("\nJobs:\n")
				for i, jf := range result.Jobs {
					fmt.Printf("  [%d] %s\n", i+1, filepath.Base(jf.PrimaryFile))
					fmt.Printf("      Dir: %s\n", jf.PrimaryDir)
					fmt.Printf("      Files: %d\n", len(jf.InputFiles))
					for _, f := range jf.InputFiles {
						fmt.Printf("        - %s\n", filepath.Base(f))
					}
				}
			}

			return nil
		},
	}

	cmd.Flags().StringVarP(&rootDir, "root", "r", "", "Root directory to scan (default: current dir)")
	cmd.Flags().StringVar(&primaryPattern, "primary", "", "Primary file pattern, e.g., '*.inp', or '**/*.inp' to search subfolders too (required)")
	cmd.Flags().BoolVar(&recursive, "recursive", false, "Search subfolders too, as '**/' in front of --primary does; a pattern holding ** is unchanged")
	cmd.Flags().StringArrayVar(&secondaryPatterns, "secondary", nil, "Secondary file patterns (can repeat), e.g., '*.mesh:required'")
	cmd.Flags().StringVarP(&templatePath, "template", "t", "", "Template CSV file for generating jobs")
	cmd.Flags().StringVarP(&outputPath, "output", "o", "", "Output jobs CSV file")
	cmd.Flags().BoolVar(&outputJSON, "json", false, "Output results as JSON")
	cmd.Flags().BoolVar(&overwrite, "overwrite", false, "Overwrite existing output file")

	cmd.MarkFlagRequired("primary")

	return cmd
}

// refuseExistingOutput is how each PUR command that writes a jobs CSV refuses
// to replace a file it was not told to overwrite. An empty path, doe's
// --preview, names no file.
func refuseExistingOutput(path string, overwrite bool) error {
	if _, err := os.Stat(path); err != nil || overwrite {
		return nil
	}
	return reporting.UsageError(fmt.Errorf("output file %s already exists (use --overwrite to replace)", path))
}

// newPlanCmd creates the 'plan' command.
func newPlanCmd() *cobra.Command {
	var jobsCSV string
	var validateCoretype bool

	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Plan and validate job pipeline",
		Long: `Analyze and validate the job pipeline without executing it.

Example:
  rescale-int pur plan --jobs-csv jobs.csv --validate-coretype`,
		RunE: func(cmd *cobra.Command, args []string) error {
			logger := GetLogger()

			if jobsCSV == "" {
				return fmt.Errorf("--jobs-csv is required")
			}

			logger.Info().Str("jobs", jobsCSV).Msg("Planning job pipeline")

			// Load config
			cfg, err := loadConfig()
			if err != nil {
				return fmt.Errorf("failed to load config: %w", err)
			}

			// Load jobs
			jobs, err := config.LoadJobsCSV(jobsCSV)
			if err != nil {
				return fmt.Errorf("failed to load jobs CSV: %w", err)
			}

			logger.Info().Int("count", len(jobs)).Msg("Loaded jobs")

			// Validate core types if requested
			if validateCoretype {
				apiClient, err := api.NewClient(cfg)
				if err != nil {
					return fmt.Errorf("failed to create API client: %w", err)
				}

				validator := validation.NewCoreTypeValidator(apiClient)
				ctx := GetContext()

				// Fetch available core types
				if err := validator.FetchCoreTypes(ctx); err != nil {
					return fmt.Errorf("failed to fetch core types: %w", err)
				}

				// Validate each job's core type
				for i, job := range jobs {
					if err := validator.Validate(job.CoreType); err != nil {
						return fmt.Errorf("job %s (index %d): %w", job.JobName, i+1, err)
					}
					logger.Info().
						Int("index", i+1).
						Str("name", job.JobName).
						Str("coretype", job.CoreType).
						Msg("Core type validated")
				}
			}

			hasErrors := false
			for i, job := range jobs {
				errs := validation.ValidateJobSpec(job)

				// Also check directory exists (warning, not fatal)
				if _, err := os.Stat(job.Directory); os.IsNotExist(err) {
					logger.Warn().
						Str("job", job.JobName).
						Str("dir", job.Directory).
						Msg("Directory does not exist")
				}

				if len(errs) > 0 {
					hasErrors = true
					fmt.Printf("[%d/%d] ✗ %s\n", i+1, len(jobs), job.JobName)
					for _, e := range errs {
						fmt.Printf("        - %s\n", e)
					}
				} else {
					fmt.Printf("[%d/%d] ✓ %s\n", i+1, len(jobs), job.JobName)
				}
			}

			if hasErrors {
				return fmt.Errorf("validation failed: one or more jobs have errors")
			}

			logger.Info().Msg("All jobs validated successfully")
			fmt.Println("\n✓ Pipeline plan is valid")
			return nil
		},
	}

	cmd.Flags().StringVarP(&jobsCSV, "jobs-csv", "j", "", "Jobs CSV file (required)")
	cmd.Flags().BoolVar(&validateCoretype, "validate-coretype", false, "Validate core type with Rescale API")

	cmd.MarkFlagRequired("jobs-csv")

	return cmd
}

// commonInputFileFlags holds the batch-level shared input file flags along with
// their deprecated aliases. Shared by 'pur run' and 'pur resume'.
type commonInputFileFlags struct {
	commonInputFiles string
	decompressCommon bool

	files []string // what resolve checked, which the run uploads

	// Deprecated aliases, retained for backwards compatibility.
	legacyInputFiles string
	legacyDecompress bool
}

// register adds --common-input-files/--decompress-common plus the hidden
// deprecated --extra-input-files/--decompress-extras aliases.
func (f *commonInputFileFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.commonInputFiles, "common-input-files", "", "Comma-separated local files, folders (each adds every file under it, leaving out hidden files and folders) and/or id:<fileId> references to share across all jobs")
	cmd.Flags().BoolVar(&f.decompressCommon, "decompress-common", false, "Decompress common input files on cluster")

	cmd.Flags().StringVar(&f.legacyInputFiles, "extra-input-files", "", "DEPRECATED: Use --common-input-files instead")
	cmd.Flags().BoolVar(&f.legacyDecompress, "decompress-extras", false, "DEPRECATED: Use --decompress-common instead")
	cmd.Flags().MarkHidden("extra-input-files")
	cmd.Flags().MarkHidden("decompress-extras")
}

// resolve folds any deprecated alias values into the canonical fields, refusing
// a flag set together with its alias. It then checks the common input files,
// expanding any folder among them, before the command reads anything else or
// reaches the platform.
func (f *commonInputFileFlags) resolve(cmd *cobra.Command) error {
	logger := GetLogger()

	if cmd.Flags().Changed("extra-input-files") {
		if cmd.Flags().Changed("common-input-files") {
			return fmt.Errorf("--extra-input-files is a deprecated alias for --common-input-files; specify only one")
		}
		logger.Warn().Msg("--extra-input-files is deprecated, use --common-input-files instead")
		f.commonInputFiles = f.legacyInputFiles
	}

	if cmd.Flags().Changed("decompress-extras") {
		if cmd.Flags().Changed("decompress-common") {
			return fmt.Errorf("--decompress-extras is a deprecated alias for --decompress-common; specify only one")
		}
		logger.Warn().Msg("--decompress-extras is deprecated, use --decompress-common instead")
		f.decompressCommon = f.legacyDecompress
	}

	files, err := filescan.CommonFiles(f.commonInputFiles)
	if err != nil {
		return reporting.UsageError(err)
	}
	f.files = files
	return nil
}

// uploadTargetFlags holds the batch-level upload destination and file tagging
// flags. Shared by 'pur run' and 'pur resume'.
type uploadTargetFlags struct {
	folder       string
	folderParent string
	fileTags     string
}

func (f *uploadTargetFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.folder, "folder", "", "Remote folder path for this batch's uploads, created if missing (e.g. \"sweeps/alpha-beta\")")
	cmd.Flags().StringVar(&f.folderParent, "folder-parent", "", "Folder ID that --folder is resolved beneath (default: My Library)")
	cmd.Flags().StringVar(&f.fileTags, "file-tags", "", "Comma-separated tags applied to every file this batch uploads")
}

// resolve turns the flags into a destination folder ID and a normalized tag list,
// creating any missing folder segments. Returns an empty folder ID when neither
// folder flag was given, which leaves uploads in My Library.
//
// Called before the pipeline starts so a bad folder path fails the command up
// front rather than after tarring is already underway.
func (f *uploadTargetFlags) resolve(ctx context.Context, apiClient *api.Client) (string, []string, error) {
	fileTags := tags.ParseCommaSeparated(f.fileTags)

	if f.folder == "" && f.folderParent == "" {
		return "", fileTags, nil
	}

	folderID, err := folder.ResolveOrCreatePath(ctx, apiClient, f.folderParent, f.folder)
	if err != nil {
		return "", fileTags, fmt.Errorf("failed to resolve upload folder: %w", err)
	}

	return folderID, fileTags, nil
}

// purPipelineFlags holds the flag set that 'pur run' and 'pur resume' share:
// batch inputs, the tar/upload/job worker overrides, and the two nested flag
// groups. The commands differ only in their cobra metadata, resume's state-file
// precondition, and the report each one prints for --dry-run.
type purPipelineFlags struct {
	jobsCSV         string
	stateFile       string
	multiPart       bool
	includePatterns []string
	excludePatterns []string
	flattenTar      bool
	tarCompression  string
	tarWorkers      int
	uploadWorkers   int
	jobWorkers      int
	rmTarOnSuccess  bool
	sharedFiles     commonInputFileFlags
	uploadTarget    uploadTargetFlags
	dryRun          bool

	// recreateIndeterminate says the user has checked the platform for the jobs
	// a previous run could not confirm and found none of them there.
	recreateIndeterminate bool
}

// register adds the shared flags. The --state and --dry-run descriptions are
// caller-supplied because they read differently on run than on resume.
func (f *purPipelineFlags) register(cmd *cobra.Command, stateUsage, dryRunUsage string) {
	cmd.Flags().StringVarP(&f.jobsCSV, "jobs-csv", "j", "", "Jobs CSV file (required)")
	cmd.Flags().StringVarP(&f.stateFile, "state", "s", "", stateUsage)
	cmd.Flags().BoolVar(&f.multiPart, "multipart", false, "Enable multi-part mode")
	cmd.Flags().StringArrayVar(&f.includePatterns, "include-pattern", nil, "Only tar files matching glob pattern (can repeat)")
	cmd.Flags().StringArrayVar(&f.excludePatterns, "exclude-pattern", nil, "Exclude files matching glob from tar (can repeat)")
	cmd.Flags().BoolVar(&f.flattenTar, "flatten-tar", false, "Remove subdirectory structure in tarball")
	cmd.Flags().StringVar(&f.tarCompression, "tar-compression", "", "Tar compression: 'none' or 'gzip' (default from config)")
	cmd.Flags().IntVar(&f.tarWorkers, "tar-workers", 0, "Number of parallel tar workers (default from config)")
	cmd.Flags().IntVar(&f.uploadWorkers, "upload-workers", 0, "Number of parallel upload workers (default from config)")
	cmd.Flags().IntVar(&f.jobWorkers, "job-workers", 0, "Number of parallel job creation workers (default from config)")
	cmd.Flags().BoolVar(&f.rmTarOnSuccess, "rm-tar-on-success", false, "Delete local tar file after successful upload")
	cmd.Flags().BoolVar(&f.recreateIndeterminate, "recreate-indeterminate", false,
		"Create every job in the batch a previous run could not confirm, not a chosen one; "+
			"use only after checking the platform for each of them")
	f.sharedFiles.register(cmd)
	f.uploadTarget.register(cmd)
	cmd.Flags().BoolVar(&f.dryRun, "dry-run", false, dryRunUsage)

	cmd.MarkFlagRequired("jobs-csv")
}

// warnNoStateFile says that a run given no --state keeps its record in memory.
//
// Such a run works and is not blocked — a one-off batch nobody means to resume
// is a fair thing to ask for — but nothing survives it: no file records which
// jobs were created, and `pur resume` has nothing to read. That is worth one
// line before the work starts rather than a discovery afterwards.
func (f *purPipelineFlags) warnNoStateFile(w io.Writer) {
	if f.stateFile != "" {
		return
	}
	fmt.Fprintln(w, "No --state file given: this run cannot be resumed and its progress is not recorded.")
}

// ValidateWorkerCounts refuses a worker count below one.
//
// Config.Validate enforces the same minimum but only 'config test' calls it, so
// a count from config.csv reached the pipeline unchecked: zero sizes a stage's
// queue at zero and starts no workers for it, which leaves the run stalled or
// reports success having done nothing, and a negative count panics in
// make(chan …) while the pipeline is being built. Both are answered here, where
// the PUR commands and the GUI's runs read the config and before any of them
// has a pipeline.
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
// 'pur plan' reports such a value, but the pipeline itself swallowed it:
// shouldSubmit turns any normalisation error into false, so an unrecognized
// value created every job and submitted none of them without saying so. The
// accepted set is NormalizeSubmitMode's own, called here rather than restated,
// so this gate cannot drift from what the pipeline will honour.
func ValidateSubmitModes(jobs []models.JobSpec) error {
	for i, job := range jobs {
		if _, err := pipeline.NormalizeSubmitMode(job.SubmitMode); err != nil {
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

// loadInputs loads the config, applies the tar and worker overrides the user
// explicitly set, and reads the jobs CSV.
//
// It reaches no network, so both commands call it ahead of their --dry-run
// branch and print their report from the jobs it returns.
func (f *purPipelineFlags) loadInputs(cmd *cobra.Command) (*config.Config, []models.JobSpec, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to load config: %w", err)
	}

	if cmd.Flags().Changed("include-pattern") {
		cfg.IncludePatterns = f.includePatterns
	}
	if cmd.Flags().Changed("exclude-pattern") {
		cfg.ExcludePatterns = f.excludePatterns
	}
	if cmd.Flags().Changed("flatten-tar") {
		cfg.FlattenTar = f.flattenTar
	}
	if cmd.Flags().Changed("tar-compression") {
		cfg.TarCompression = f.tarCompression
	}
	if cmd.Flags().Changed("tar-workers") && f.tarWorkers > 0 {
		cfg.TarWorkers = f.tarWorkers
	}
	if cmd.Flags().Changed("upload-workers") && f.uploadWorkers > 0 {
		cfg.UploadWorkers = f.uploadWorkers
	}
	if cmd.Flags().Changed("job-workers") && f.jobWorkers > 0 {
		cfg.JobWorkers = f.jobWorkers
	}

	if err := ValidateWorkerCounts(cfg); err != nil {
		return nil, nil, err
	}

	jobs, err := config.LoadJobsCSV(f.jobsCSV)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to load jobs CSV: %w", err)
	}

	if err := ValidateSubmitModes(jobs); err != nil {
		return nil, nil, err
	}
	if err := ValidateJobFields(jobs); err != nil {
		return nil, nil, err
	}

	GetLogger().Info().Int("count", len(jobs)).Msg("Loaded jobs")
	return cfg, jobs, nil
}

// newPipelineClientFn is the API client of the commands that run a pipeline: a
// test seam, like getAPIClientFn, since a test server cannot pass the allowlist.
var newPipelineClientFn = api.NewClient

// runPipeline creates the API client, resolves the batch upload destination and
// runs the pipeline to completion.
//
// Callers must have returned already when --dry-run is set: resolving the upload
// target creates the remote folder, which a dry run must never do.
func (f *purPipelineFlags) runPipeline(cfg *config.Config, jobs []models.JobSpec, doneMsg string) error {
	apiClient, err := newPipelineClientFn(cfg)
	if err != nil {
		return fmt.Errorf("failed to create API client: %w", err)
	}

	ctx := GetContext()

	// Resolve the upload destination and tags before any work starts, so a
	// bad folder path fails before tarring begins.
	folderID, fileTags, err := f.uploadTarget.resolve(ctx, apiClient)
	if err != nil {
		return err
	}

	pipe, err := pipeline.NewPipeline(cfg, apiClient, jobs, pipeline.PipelineOptions{
		StateFile:             f.stateFile,
		MultiPartMode:         f.multiPart,
		CommonInputFiles:      f.sharedFiles.files,
		DecompressCommon:      f.sharedFiles.decompressCommon,
		UploadFolderID:        folderID,
		FileTags:              fileTags,
		RmTarOnSuccess:        f.rmTarOnSuccess,
		RecreateIndeterminate: f.recreateIndeterminate,
	})
	if err != nil {
		return fmt.Errorf("failed to create pipeline: %w", err)
	}

	// Without --state nothing else records a job's ID, and the pipeline's own
	// log shows only with --verbose.
	pipe.SetStateChangeCallback(func(jobName, stage, status, jobID, _ string, _ float64) {
		if stage == "create" && status == "completed" {
			fmt.Printf("✓ %s: created job %s\n", jobField(jobName, pattern.MaxJobNameLength), jobID)
		}
	})

	if err = pipe.Run(ctx); err != nil {
		err = fmt.Errorf("pipeline failed: %w", err)
	}
	if ids := pipe.SharedFileIDs(); len(ids) > 0 {
		fmt.Printf("Common input file IDs: %s\n", strings.Join(ids, ", "))
	}
	if ctx.Err() != nil {
		return endCancelled(pipe, err)
	}
	if err != nil {
		printFailedJobs(os.Stderr, pipe.FailedJobs())
		return err
	}

	GetLogger().Info().Msg(doneMsg)
	fmt.Println("\n✓ Pipeline completed")
	return nil
}

// endCancelled ends a PUR command whose run the user cancelled. It names the
// jobs the batch is left with failed or unconfirmed, as a run that ends that
// way without a cancel does, says how far the run got, and fails the command,
// as a cancelled transfer does: with runErr where the run itself failed, else
// with the cancel. This is the one place that decides a cancelled run's exit
// code.
func endCancelled(pipe *pipeline.Pipeline, runErr error) error {
	printFailedJobs(os.Stderr, pipe.FailedJobs())
	// Unless runErr says them already: a run that failed does, but a cancel
	// that cut off the common files' upload returns that upload's error.
	if problems := pipe.Problems(); problems != nil &&
		(runErr == nil || !strings.Contains(runErr.Error(), problems.Error())) {
		fmt.Fprintln(os.Stderr, problems)
	}
	finished, total := pipe.FinishedJobs()
	fmt.Printf("\nCancelled: %d of %d job(s) finished, %d did not\n", finished, total, total-finished)
	if runErr == nil {
		runErr = fmt.Errorf("run cancelled: %w", context.Canceled)
	}
	return runErr
}

// jobField is a job's name or reason as one line of output, cut to width. A
// name comes from the jobs CSV or the state file, and a reason can quote an API
// response body: either can run to many lines, and a reason to a megabyte.
func jobField(s string, width int) string {
	return truncateField(reporting.RedactSecrets(oneLine.Replace(s)), width)
}

var oneLine = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")

// printFailedJobs names each failed job with the reason the run recorded for it,
// one line each: at most ten, or every one with --verbose. Without these lines a
// failed run said how many jobs failed and never why. The pipeline's log shows
// only with --verbose, and a resumed run does not log again a failure its state
// file already holds.
func printFailedJobs(w io.Writer, failed []*models.JobState) {
	shown := 10
	if VerboseOutput() {
		shown = len(failed)
	}
	for i, st := range failed {
		if i == shown {
			fmt.Fprintf(w, "... and %d more (--verbose lists them all)\n", len(failed)-shown)
			return
		}
		fmt.Fprintf(w, "✗ %s: %s\n", jobField(st.JobName, pattern.MaxJobNameLength), jobField(st.ErrorMessage, 1000))
	}
}

// newRunCmd creates the 'run' command.
func newRunCmd() *cobra.Command {
	var f purPipelineFlags

	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run the job pipeline",
		Long: `Execute the complete job pipeline: tar → upload → submit.

Example:
  rescale-int pur run --jobs-csv jobs.csv --state state.csv`,
		Args: noArguments("to give several files, use --common-input-files a.dat,b.dat; to give several patterns, repeat --include-pattern or --exclude-pattern and quote each one"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if f.jobsCSV == "" {
				return fmt.Errorf("--jobs-csv is required")
			}

			if err := f.sharedFiles.resolve(cmd); err != nil {
				return err
			}

			GetLogger().Info().
				Str("jobs", f.jobsCSV).
				Str("state", f.stateFile).
				Msg("Starting job pipeline")

			cfg, jobs, err := f.loadInputs(cmd)
			if err != nil {
				return err
			}

			if f.dryRun {
				fmt.Printf("\n=== DRY RUN: %d jobs loaded ===\n\n", len(jobs))
				fmt.Printf("%-5s %-30s %-20s %-10s %-8s %s\n", "#", "Job Name", "Directory", "CoreType", "Hours", "Command (preview)")
				fmt.Println(strings.Repeat("-", 110))
				for i, job := range jobs {
					cmdPreview := job.Command
					if len(cmdPreview) > 40 {
						cmdPreview = cmdPreview[:37] + "..."
					}
					// A sweep case has no working directory, and filepath.Base("")
					// is ".", which reads as the current directory rather than none.
					dirPreview := "—"
					if job.Directory != "" {
						dirPreview = filepath.Base(job.Directory)
					}
					fmt.Printf("%-5d %-30s %-20s %-10s %-8.1f %s\n",
						i+1, job.JobName, dirPreview, job.CoreType, job.WalltimeHours, cmdPreview)
				}
				fmt.Printf("\nTotal: %d jobs\n", len(jobs))
				fmt.Println("\n(dry-run mode: no jobs were created or submitted)")
				return nil
			}

			// After the --dry-run branch: a dry run starts no pipeline, so it
			// has nothing to record and nothing to resume.
			f.warnNoStateFile(os.Stderr)

			return f.runPipeline(cfg, jobs, "Pipeline completed successfully")
		},
	}

	f.register(cmd, "State file for resume capability", "Validate and show plan without executing")

	return cmd
}

// newResumeCmd creates the 'resume' command.
func newResumeCmd() *cobra.Command {
	var f purPipelineFlags

	cmd := &cobra.Command{
		Use:   "resume",
		Short: "Resume a previously interrupted pipeline",
		Long: `Resume pipeline execution from saved state.

Example:
  rescale-int pur resume --jobs-csv jobs.csv --state state.csv`,
		Args: noArguments("to give several files, use --common-input-files a.dat,b.dat; to give several patterns, repeat --include-pattern or --exclude-pattern and quote each one"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if f.stateFile == "" {
				return fmt.Errorf("--state is required")
			}
			if f.jobsCSV == "" {
				return fmt.Errorf("--jobs-csv is required")
			}

			if err := f.sharedFiles.resolve(cmd); err != nil {
				return err
			}

			GetLogger().Info().
				Str("jobs", f.jobsCSV).
				Str("state", f.stateFile).
				Msg("Resuming pipeline")

			// Check that state file exists
			if _, err := os.Stat(f.stateFile); os.IsNotExist(err) {
				return fmt.Errorf("state file does not exist: %s", f.stateFile)
			}

			cfg, jobs, err := f.loadInputs(cmd)
			if err != nil {
				return err
			}

			if f.dryRun {
				// Load state file to analyze what's remaining
				stateMgr := state.NewManager(f.stateFile)
				if err := stateMgr.Load(); err != nil {
					return fmt.Errorf("failed to load state: %w", err)
				}
				if err := pipeline.CheckStateMatchesJobs(stateMgr, f.stateFile, jobs); err != nil {
					return err
				}

				// Counted by the stage the resume itself would start each job at.
				// A job whose creation could not be confirmed is work only with
				// --recreate-indeterminate, and is named either way.
				stages := map[pipeline.Stage]int{}
				var unconfirmed []string
				for i, job := range jobs {
					st := stateMgr.GetState(i + 1)
					if state.MayAlreadyExist(st) {
						unconfirmed = append(unconfirmed, st.JobName)
					}
					stages[pipeline.ResumeStage(st, job, false, f.recreateIndeterminate)]++
				}

				fmt.Printf("\n=== DRY RUN: Resume Analysis ===\n\n")
				fmt.Printf("Total jobs:       %d\n", len(jobs))
				fmt.Printf("Already complete: %d\n", stages[pipeline.StageNone])
				fmt.Printf("Need tar:         %d\n", stages[pipeline.StageTar])
				fmt.Printf("Need upload:      %d\n", stages[pipeline.StageUpload])
				fmt.Printf("Need job create:  %d\n", stages[pipeline.StageCreate])
				fmt.Printf("Need submit:      %d\n", stages[pipeline.StageSubmit])
				fmt.Printf("Remaining:        %d\n", stages[pipeline.StageTar]+stages[pipeline.StageUpload]+
					stages[pipeline.StageCreate]+stages[pipeline.StageSubmit])
				if n := stages[pipeline.StageSubmitFailed]; n > 0 {
					fmt.Printf("\nSubmit failed:    %d (a resume does not retry these)\n", n)
				}
				if len(unconfirmed) > 0 {
					fmt.Printf("\nCould not be confirmed as created: %d\n", len(unconfirmed))
					for _, name := range unconfirmed {
						fmt.Printf("  %s\n", name)
					}
					if !f.recreateIndeterminate {
						fmt.Println("Check the platform for a job of each name; " +
							"--recreate-indeterminate creates every job listed here, " +
							"so use it only once none of them are there.")
					}
				}
				fmt.Println("\n(dry-run mode: no work was performed)")
				return nil
			}

			return f.runPipeline(cfg, jobs, "Pipeline resumed and completed")
		},
	}

	f.register(cmd, "State file (required)", "Show what would be resumed without executing")
	cmd.MarkFlagRequired("state")

	return cmd
}

// newSubmitExistingCmd creates the 'submit-existing' command.
func newSubmitExistingCmd() *cobra.Command {
	var jobsCSV string
	var stateFile string
	var ids string
	var recreateIndeterminate bool

	cmd := &cobra.Command{
		Use:   "submit-existing",
		Short: "Submit jobs using existing uploaded file IDs",
		Long: `Create and submit jobs using file IDs that have already been uploaded to Rescale.
This skips the tar and upload phases.

The jobs CSV must contain the extrainputfileids column with existing file IDs.

Example:
  rescale-int pur submit-existing --jobs-csv jobs.csv --state state.csv`,
		Args: noArguments("to give several job IDs, use --ids XxYyZz,AaBbCc"),
		RunE: func(cmd *cobra.Command, args []string) error {
			logger := GetLogger()

			if ids != "" && cmd.Flags().Changed("jobs-csv") {
				return fmt.Errorf("cannot use both --ids and --jobs-csv")
			}

			if ids != "" {
				cfg, err := loadConfig()
				if err != nil {
					return fmt.Errorf("failed to load config: %w", err)
				}

				apiClient, err := api.NewClient(cfg)
				if err != nil {
					return fmt.Errorf("failed to create API client: %w", err)
				}

				ctx := GetContext()
				jobIDs := strings.Split(ids, ",")
				var failed int
				for _, id := range jobIDs {
					id = strings.TrimSpace(id)
					if id == "" {
						continue
					}
					err := apiClient.SubmitJob(ctx, id)
					if err != nil {
						fmt.Printf("[SUBMIT] %s -> FAILED: %v\n", id, err)
						failed++
					} else {
						fmt.Printf("[SUBMIT] %s -> OK\n", id)
					}
				}

				if failed > 0 {
					return fmt.Errorf("%d of %d submissions failed", failed, len(jobIDs))
				}
				fmt.Printf("\nAll %d jobs submitted successfully\n", len(jobIDs))
				return nil
			}

			logger.Info().
				Str("jobs_csv", jobsCSV).
				Str("state_file", stateFile).
				Msg("Starting submit-existing command")

			fmt.Println("Submit-existing: Creating jobs from existing file IDs")
			fmt.Printf("  Jobs CSV: %s\n", jobsCSV)
			fmt.Printf("  State file: %s\n\n", stateFile)

			// Load configuration
			cfg, err := loadConfig()
			if err != nil {
				return fmt.Errorf("failed to load config: %w", err)
			}

			if err := ValidateWorkerCounts(cfg); err != nil {
				return err
			}

			// Load jobs from CSV
			logger.Info().Msg("Loading jobs from CSV")
			jobs, err := config.LoadJobsCSV(jobsCSV)
			if err != nil {
				return fmt.Errorf("failed to load jobs CSV: %w", err)
			}

			fmt.Printf("Loaded %d job(s) from %s\n\n", len(jobs), jobsCSV)

			if err := ValidateSubmitModes(jobs); err != nil {
				return err
			}
			if err := ValidateJobFields(jobs); err != nil {
				return err
			}

			// Preflight validation: submit-existing requires ExtraInputFileIDs
			for i, job := range jobs {
				if job.ExtraInputFileIDs == "" {
					return fmt.Errorf("job %d (%s): ExtraInputFileIDs is empty — submit-existing requires pre-uploaded file IDs", i+1, job.JobName)
				}
			}

			// Create API client
			apiClient, err := newPipelineClientFn(cfg)
			if err != nil {
				return fmt.Errorf("failed to create API client: %w", err)
			}

			// SkipTarUpload: the pipeline only creates and submits the jobs.
			logger.Info().Msg("Creating pipeline (submit-existing mode)")
			pipe, err := pipeline.NewPipeline(cfg, apiClient, jobs, pipeline.PipelineOptions{
				StateFile:             stateFile,
				SkipTarUpload:         true,
				RecreateIndeterminate: recreateIndeterminate,
			})
			if err != nil {
				return fmt.Errorf("failed to create pipeline: %w", err)
			}

			ctx := GetContext()
			if err = pipe.Run(ctx); err != nil {
				err = fmt.Errorf("submit-existing failed: %w", err)
			}
			if ctx.Err() != nil {
				return endCancelled(pipe, err)
			}
			if err != nil {
				printFailedJobs(os.Stderr, pipe.FailedJobs())
				return err
			}

			logger.Info().Msg("Submit-existing completed")
			fmt.Println("\n✓ Jobs submitted successfully")
			return nil
		},
	}

	cmd.Flags().StringVar(&jobsCSV, "jobs-csv", "jobs.csv", "Jobs CSV file (must contain extrainputfileids column)")
	cmd.Flags().StringVar(&stateFile, "state", "submit_existing_state.csv", "State file")
	cmd.Flags().StringVar(&ids, "ids", "", "Comma-separated job IDs to submit directly")
	cmd.Flags().BoolVar(&recreateIndeterminate, "recreate-indeterminate", false,
		"Create every job in the batch a previous run could not confirm, not a chosen one; "+
			"use only after checking the platform for each of them")

	return cmd
}

// loadConfig loads the configuration file.
func loadConfig() (*config.Config, error) {
	configPath := cfgFile
	if configPath == "" {
		configPath = config.GetDefaultConfigPath()
	}

	cfg, err := config.LoadConfigCSV(configPath)
	if err != nil {
		// Go on without the file: the key and URL can come from the merge below
		log.Printf("Warning: Could not load config from %s, using defaults", configPath)
		cfg = &config.Config{
			APIKey:     apiKey,
			APIBaseURL: apiBaseURL,
		}
	}

	// Merge with environment variables, token file, and flags. For the API key:
	// --api-key > RESCALE_API_KEY > --token-file > default token file
	cfg.MergeWithFlagsAndTokenFile(apiKey, tokenFile, apiBaseURL, "", "", 0)

	// Validate required fields
	if cfg.APIKey == "" {
		return nil, fmt.Errorf("API key is required (use --api-key flag, --token-file flag, or RESCALE_API_KEY env var)")
	}

	// Prompt for proxy password if needed (only in interactive terminal)
	if http.NeedsProxyPassword(cfg) {
		if IsTerminal() {
			password, err := PromptProxyPassword(cfg.ProxyUser, cfg.ProxyHost)
			if err != nil {
				return nil, fmt.Errorf("proxy authentication required but failed to get password: %w", err)
			}
			cfg.ProxyPassword = password
		} else {
			return nil, fmt.Errorf("proxy authentication required but no password provided and not running in interactive terminal")
		}
	}

	return cfg, nil
}
