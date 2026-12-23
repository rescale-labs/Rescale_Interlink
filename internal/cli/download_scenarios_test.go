package cli

import (
	"testing"

	"github.com/spf13/cobra"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cloud/download"
	"github.com/rescale/rescale-int/internal/downloadtest"
)

// What the two download commands of the native CLI do in each scenario of the
// table all front ends share.
func TestDownloadScenarios(t *testing.T) {
	// run returns the command's exit code with its error.
	run := func(t *testing.T, p *downloadtest.Platform, cmd *cobra.Command, args ...string) string {
		defer func(f func() (*api.Client, error)) { getAPIClientFn = f }(getAPIClientFn)
		getAPIClientFn = func() (*api.Client, error) { return p.Client, nil }
		var err error
		captureStderr(t, func() { _, err = runWithCancel(t, cmd, download.DownloadFile, args...) })
		if err != nil {
			return "exit 1: " + err.Error() // main exits 1 for any error
		}
		return "exit 0"
	}

	downloadtest.Run(t, downloadtest.CLIJob, func(t *testing.T, p *downloadtest.Platform) string {
		return run(t, p, newJobsDownloadCmd(), "--job-id", downloadtest.JobID, "--outdir", p.Dir)
	})
	downloadtest.Run(t, downloadtest.CLIFolder, func(t *testing.T, p *downloadtest.Platform) string {
		// One file at a time, so that which ones a failure stops is not down to timing.
		workers := "1"
		if p.Together {
			workers = "2"
		}
		return run(t, p, newFoldersCmd(), "download-dir", downloadtest.FolderID, "--outdir", p.Root, "--merge", "--max-concurrent", workers)
	})
}
