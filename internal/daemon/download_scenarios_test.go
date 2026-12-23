package daemon

import (
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/downloadtest"
)

// What auto-download does in each download scenario of the table all front ends
// share.
func TestDownloadScenarios(t *testing.T) {
	downloadtest.Run(t, downloadtest.Daemon, func(t *testing.T, p *downloadtest.Platform) string {
		d := newDownloadTestDaemon(t, "", p.Root, EligibilityConfig{LookbackDays: 7})
		d.apiClient = p.Client
		d.ts.SetAPIClient(p.Client)
		report := string(runDownloadJob(t, d, &CompletedJob{ID: downloadtest.JobID, Name: "job"}, 20*time.Second))
		if entry := d.state.Downloaded[downloadtest.JobID]; entry != nil && entry.Error != "" {
			report += ": " + entry.Error
		}
		return report
	})
}
