package cli

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cloud/download"
	"github.com/rescale/rescale-int/internal/downloadtest"
)

// What the two download commands of the native CLI do in each scenario of the
// table all front ends share.
func TestDownloadScenarios(t *testing.T) {
	// run returns the command's exit code with its error, and what it printed.
	run := func(t *testing.T, p *downloadtest.Platform, cmd *cobra.Command, args ...string) (report, printed string) {
		defer func(f func() (*api.Client, error)) { getAPIClientFn = f }(getAPIClientFn)
		getAPIClientFn = func() (*api.Client, error) { return p.Client, nil }
		var err error
		said := captureStderr(t, func() { printed, err = runWithCancel(t, cmd, download.DownloadFile, args...) })
		if err != nil {
			return "exit 1: " + err.Error(), said + printed // main exits 1 for any error
		}
		return "exit 0", said + printed
	}

	downloadtest.Run(t, downloadtest.CLIJob, func(t *testing.T, p *downloadtest.Platform) string {
		report, _ := run(t, p, newJobsDownloadCmd(), "--job-id", downloadtest.JobID, "--outdir", p.Dir)
		return report
	})
	downloadtest.Run(t, downloadtest.CLIFolder, func(t *testing.T, p *downloadtest.Platform) string {
		// One file at a time, so that which ones a failure stops is not down to timing.
		workers := "1"
		if p.Together {
			workers = "2"
		}
		report, printed := run(t, p, newFoldersCmd(), "download-dir", downloadtest.FolderID, "--outdir", p.Root, "--merge", "--max-concurrent", workers)
		// The error does not say why: the line printed for the file does.
		if _, why, ok := strings.Cut(printed, "✗ "); ok {
			why, _, _ = strings.Cut(why, "\n")
			report += " ✗ " + why
		}
		return report
	})
}
