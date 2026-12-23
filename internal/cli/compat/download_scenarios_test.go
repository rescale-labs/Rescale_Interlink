package compat

import (
	"fmt"
	"testing"

	"github.com/rescale/rescale-int/internal/downloadtest"
)

// What compat mode does in each download scenario of the table all front ends
// share. sync and download-file place a job's files by the same rules.
func TestDownloadScenarios(t *testing.T) {
	downloadtest.Run(t, downloadtest.Compat, func(t *testing.T, p *downloadtest.Platform) string {
		cmd, cc := NewCompatRootCmd()
		cc.apiClient = p.Client
		cmd.SetArgs([]string{"-q", "sync", "-j", downloadtest.JobID, "-o", p.Dir})
		if err := cmd.Execute(); err != nil {
			return fmt.Sprintf("exit %d: %v", ExitCodeCompatError, err) // as ExecuteCompat has it
		}
		return "exit 0"
	})
}
