package wailsapp

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/downloadtest"
)

// What the app's two ways to download do in each scenario of the table all
// front ends share.
func TestDownloadScenarios(t *testing.T) {
	app := func(t *testing.T, p *downloadtest.Platform) *App {
		previous := folderDownloadAPI
		t.Cleanup(func() { folderDownloadAPI = previous })
		folderDownloadAPI = func(*App) *api.Client { return p.Client }
		a, eng := appWithEngine(t)
		eng.TransferService().SetAPIClient(p.Client)
		return a
	}
	// rows waits for every transfer to end and returns their rows.
	rows := func(t *testing.T, a *App) string {
		ended := func() bool {
			for _, b := range a.GetTransferBatches() {
				if !b.TotalKnown || b.Total < b.DiscoveredTotal {
					return false // still finding files, or making their rows
				}
			}
			stats := a.GetTransferStats()
			return stats.Total > 0 && stats.Completed+stats.Failed == stats.Total
		}
		for deadline := time.Now().Add(20 * time.Second); !ended(); time.Sleep(2 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the transfers did not end: %+v", a.GetTransferTasks())
			}
		}
		var rows []string
		for _, task := range a.GetTransferTasks() {
			row := task.Name + " " + task.State
			if task.Error != "" {
				row += ": " + task.Error
			}
			rows = append(rows, row)
		}
		slices.Sort(rows)
		return strings.Join(rows, ", ")
	}

	downloadtest.Run(t, downloadtest.AppFolder, func(t *testing.T, p *downloadtest.Platform) string {
		a := app(t, p)
		if result := a.StartFolderDownload(downloadtest.FolderID, downloadtest.FolderID, p.Root, "merge"); result.Error != "" {
			return result.Error
		}
		return rows(t, a)
	})
	downloadtest.Run(t, downloadtest.AppFiles, func(t *testing.T, p *downloadtest.Platform) string {
		a := app(t, p)
		var requests []TransferRequestDTO
		for _, f := range p.Files { // as the file browser asks for them
			requests = append(requests, TransferRequestDTO{Type: "download", Source: f.ID, Dest: p.Dir + "/" + f.Name,
				Name: f.Name, Size: int64(len(f.Content())), SourceLabel: "FileBrowser"})
		}
		if err := a.StartTransfers(requests); err != nil {
			return err.Error()
		}
		return rows(t, a)
	})
}
