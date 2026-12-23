// Package wailsapp provides tests for job bindings.
package wailsapp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/core"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/pur/state"
)

// TestScanDirectoryNoEngine verifies ScanDirectory returns error when engine is nil.
func TestScanDirectoryNoEngine(t *testing.T) {
	app := &App{} // engine is nil

	result := app.ScanDirectory(ScanOptionsDTO{
		RootDir: "/tmp",
		Pattern: "Run_*",
	}, JobSpecDTO{})

	if result.Error == "" {
		t.Fatal("expected error when engine is nil")
	}
	if result.Error != ErrNoEngine.Error() {
		t.Errorf("expected ErrNoEngine, got: %s", result.Error)
	}
}

// filesScanOpts describes a file-mode scan of dir for pattern, which is matched
// under RootDir.
func filesScanOpts(dir, pattern string) ScanOptionsDTO {
	return ScanOptionsDTO{RootDir: dir, ScanMode: "files", PrimaryPattern: pattern}
}

// writeScanFile creates one file under dir, making parents as needed.
func writeScanFile(t *testing.T, dir, name string) {
	t.Helper()

	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("mkdir for %s: %v", name, err)
	}
	if err := os.WriteFile(path, []byte("data"), 0644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// The GUI's files mode is filescan.BuildJobs behind a DTO conversion. What that
// helper refuses, skips and builds is covered once in its own package; what this
// pins is that a refusal reaches the GUI as an error, and that the jobs it does
// build arrive as DTOs carrying their own file lists.
func TestScanFilesMode_SurfacesBuildJobsResults(t *testing.T) {
	root := t.TempDir()
	writeScanFile(t, root, filepath.Join("case1", "model.inp"))
	writeScanFile(t, root, filepath.Join("case2", "model.inp"))

	app := &App{}
	result := app.scanFilesMode(filesScanOpts(root, "*/model.inp"), JobSpecDTO{
		Command: "solve {{file}}",
		JobName: "{{base}}",
	})
	if result.Error == "" {
		t.Fatal("two files rendering to one job name were accepted")
	}
	if len(result.Jobs) != 0 {
		t.Errorf("%d jobs built from a refused scan", len(result.Jobs))
	}

	// {{dir}} is one of the two remedies the message offers, so it must work.
	result = app.scanFilesMode(filesScanOpts(root, "*/model.inp"), JobSpecDTO{
		Command: "solve {{file}}",
		JobName: "{{dir}}-{{base}}",
	})
	if result.Error != "" {
		t.Fatalf("scanFilesMode with {{dir}}: %s", result.Error)
	}
	if len(result.Jobs) != 2 {
		t.Fatalf("%d jobs kept with {{dir}} in the name, want 2 (skipped: %v)",
			len(result.Jobs), result.SkippedFiles)
	}
	for _, job := range result.Jobs {
		if len(job.LocalInputFiles) != 1 {
			t.Errorf("job %s carries %v, want just its own primary file",
				job.JobName, job.LocalInputFiles)
		}
	}
}

// Recursive scan, ticked in Files mode, runs a pattern without "**" as
// "**/<pattern>", so "*.xml" finds what "**/*.xml" finds. A pattern that holds
// "**" already, or that the scan root cannot hold, is left as typed.
func TestScanFilesMode_RecursiveSearchesSubfolders(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"top.xml", "caseA/run1/vasprun.xml", "caseB/run1/vasprun.xml", "a/x.dat", "b/a/x.dat"} {
		writeScanFile(t, root, filepath.FromSlash(f))
	}

	for _, tc := range []struct {
		pattern   string
		recursive bool
		want      int    // jobs built
		wantErr   string // what the refusal says, when there is one
	}{
		{"*.xml", true, 3, ""},
		{"vasprun.xml", true, 2, ""},
		{"run1/*.xml", true, 2, ""},
		{"*.xml", false, 1, ""},
		{"vasprun.xml", false, 0, "no files found matching pattern: vasprun.xml; to search subfolders too, use **/vasprun.xml"},
		// "**/a/**/x.dat" would find b/a/x.dat as well.
		{"a/**/x.dat", true, 1, ""},
		{filepath.Join("..", "*.xml"), true, 0, "outside the scan root"},
		{filepath.Join(root, "*.xml"), true, 0, "absolute path"},
	} {
		opts := filesScanOpts(root, tc.pattern)
		opts.Recursive = tc.recursive
		result := (&App{}).scanFilesMode(opts, JobSpecDTO{Command: "solve {{file}}", JobName: "job-{{index}}"})
		if len(result.Jobs) != tc.want || !strings.Contains(result.Error, tc.wantErr) || (tc.wantErr == "") != (result.Error == "") {
			t.Errorf("%q, recursive %v: %d jobs, error %q; want %d jobs and an error saying %q",
				tc.pattern, tc.recursive, len(result.Jobs), result.Error, tc.want, tc.wantErr)
		}
	}
}

// =============================================================================
// Template and normalization tests
// =============================================================================

// TestNormalizeJobSpecDTO verifies nil slices are replaced with empty slices,
// zero numeric fields get sensible defaults, existing values are preserved, and
// the result stays marshalable (the Wails binding panic scenario).
func TestNormalizeJobSpecDTO(t *testing.T) {
	tests := []struct {
		name string
		json string // when set, the input is unmarshaled from this JSON instead of using in
		in   JobSpecDTO
		want JobSpecDTO
	}{
		{
			name: "nil slices and zero numerics get defaults",
			in:   JobSpecDTO{},
			want: JobSpecDTO{Tags: []string{}, Automations: []string{}, InputFiles: []string{}, CoresPerSlot: 1, Slots: 1, WalltimeHours: 1.0},
		},
		{
			name: "non-zero and non-nil values preserved",
			in:   JobSpecDTO{Tags: []string{"tag1", "tag2"}, Automations: []string{"auto1"}, InputFiles: []string{"file1.inp"}, CoresPerSlot: 4, Slots: 2, WalltimeHours: 8.5},
			want: JobSpecDTO{Tags: []string{"tag1", "tag2"}, Automations: []string{"auto1"}, InputFiles: []string{"file1.inp"}, CoresPerSlot: 4, Slots: 2, WalltimeHours: 8.5},
		},
		{
			name: "minimal JSON with missing fields",
			json: `{"jobName":"test","analysisCode":"openfoam"}`,
			want: JobSpecDTO{Tags: []string{}, Automations: []string{}, InputFiles: []string{}, CoresPerSlot: 1, Slots: 1, WalltimeHours: 1.0},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			job := tt.in
			if tt.json != "" {
				job = JobSpecDTO{}
				if err := json.Unmarshal([]byte(tt.json), &job); err != nil {
					t.Fatalf("unmarshal failed: %v", err)
				}
			}

			normalizeJobSpecDTO(&job)

			if !reflect.DeepEqual(job.Tags, tt.want.Tags) {
				t.Errorf("Tags = %#v, want %#v", job.Tags, tt.want.Tags)
			}
			if !reflect.DeepEqual(job.Automations, tt.want.Automations) {
				t.Errorf("Automations = %#v, want %#v", job.Automations, tt.want.Automations)
			}
			if !reflect.DeepEqual(job.InputFiles, tt.want.InputFiles) {
				t.Errorf("InputFiles = %#v, want %#v", job.InputFiles, tt.want.InputFiles)
			}
			if job.CoresPerSlot != tt.want.CoresPerSlot {
				t.Errorf("CoresPerSlot = %d, want %d", job.CoresPerSlot, tt.want.CoresPerSlot)
			}
			if job.Slots != tt.want.Slots {
				t.Errorf("Slots = %d, want %d", job.Slots, tt.want.Slots)
			}
			if job.WalltimeHours != tt.want.WalltimeHours {
				t.Errorf("WalltimeHours = %f, want %f", job.WalltimeHours, tt.want.WalltimeHours)
			}

			out, err := json.Marshal(job)
			if err != nil {
				t.Fatalf("marshal after normalization failed: %v", err)
			}
			if len(out) == 0 {
				t.Error("marshal produced empty output")
			}
		})
	}
}

// withTemplatesHome redirects getTemplatesDir() at a temporary home so the
// template bindings can be exercised for real. It returns the templates dir.
func withTemplatesHome(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(setIsolatedUserConfigEnv(t), ".config", "rescale", "templates")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("failed to create templates dir: %v", err)
	}
	return dir
}

// TestListSavedTemplatesNormalizes verifies normalizeJobSpecDTO's nil-safe
// defaults are applied to on-disk template JSON (null tags, zero numerics), so
// the GUI never receives a nil slice or a zero core/slot/walltime value.
// Corrupt-file handling is covered by TestTemplateRoundTrip.
func TestListSavedTemplatesNormalizes(t *testing.T) {
	dir := withTemplatesHome(t)
	app := &App{}

	tests := []struct {
		name string
		json string
	}{
		{name: "nil-tags", json: `{"jobName":"test-job","analysisCode":"openfoam","tags":null,"coresPerSlot":0}`},
		{name: "minimal", json: `{}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, tt.name+".json"), []byte(tt.json), 0644); err != nil {
				t.Fatalf("failed to write template: %v", err)
			}

			// Subtests share the templates dir, so select by name rather than index.
			var job JobSpecDTO
			found := false
			for _, tpl := range app.ListSavedTemplates() {
				if tpl.Name == tt.name {
					job, found = tpl.Job, true
				}
			}
			if !found {
				t.Fatalf("template %q missing from ListSavedTemplates", tt.name)
			}

			if job.Tags == nil || job.Automations == nil || job.InputFiles == nil {
				t.Error("all slice fields should be non-nil after load and normalize")
			}
			if job.CoresPerSlot != 1 || job.Slots != 1 || job.WalltimeHours != 1.0 {
				t.Errorf("numeric defaults not applied: cores=%d slots=%d walltime=%f",
					job.CoresPerSlot, job.Slots, job.WalltimeHours)
			}
		})
	}
}

// TestTemplateRoundTrip verifies SaveTemplate writes atomically (no .tmp left
// behind) with the spec intact on disk, ListSavedTemplates reports it while
// skipping corrupt and non-JSON files, and DeleteTemplate removes it.
func TestTemplateRoundTrip(t *testing.T) {
	dir := withTemplatesHome(t)
	app := &App{}

	job := JobSpecDTO{
		JobName:       "atomic-test",
		AnalysisCode:  "openfoam",
		CoresPerSlot:  4,
		Slots:         2,
		WalltimeHours: 8.0,
		Tags:          []string{"test"},
	}
	if err := app.SaveTemplate("valid", job); err != nil {
		t.Fatalf("SaveTemplate failed: %v", err)
	}

	fullPath := filepath.Join(dir, "valid.json")
	if _, err := os.Stat(fullPath); err != nil {
		t.Errorf("final file should exist after atomic write: %v", err)
	}
	if _, err := os.Stat(fullPath + ".tmp"); !os.IsNotExist(err) {
		t.Error("tmp file should not exist after successful rename")
	}

	data, err := os.ReadFile(fullPath)
	if err != nil {
		t.Fatalf("failed to read saved template: %v", err)
	}
	var saved JobSpecDTO
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatalf("saved template is not valid JSON: %v", err)
	}
	if saved.JobName != "atomic-test" {
		t.Errorf("expected job name 'atomic-test', got '%s'", saved.JobName)
	}

	// Corrupt and non-JSON files must be skipped, not fatal.
	if err := os.WriteFile(filepath.Join(dir, "corrupt.json"), []byte(`{broken`), 0644); err != nil {
		t.Fatalf("failed to write corrupt template: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "readme.txt"), []byte("not a template"), 0644); err != nil {
		t.Fatalf("failed to write non-json file: %v", err)
	}

	templates := app.ListSavedTemplates()
	if len(templates) != 1 {
		t.Fatalf("expected 1 valid template, got %d", len(templates))
	}
	if templates[0].Name != "valid" {
		t.Errorf("expected template name 'valid', got '%s'", templates[0].Name)
	}
	if templates[0].Job.Tags == nil {
		t.Error("valid template Tags should be normalized to non-nil")
	}

	if err := app.DeleteTemplate("valid"); err != nil {
		t.Fatalf("DeleteTemplate failed: %v", err)
	}
	if remaining := app.ListSavedTemplates(); len(remaining) != 0 {
		t.Errorf("expected 0 templates after delete, got %d", len(remaining))
	}
}

// =============================================================================
// Run history and historical job row tests
// =============================================================================

func TestGetHistoricalJobRows_PathTraversal(t *testing.T) {
	app := &App{}

	// Test various path traversal attempts
	testCases := []string{
		"../../../etc/passwd",
		"../../secret",
		"foo/../bar",
		"/absolute/path",
		"normal/../sneaky",
	}

	for _, tc := range testCases {
		_, err := app.GetHistoricalJobRows(tc)
		if err == nil {
			t.Errorf("expected error for run ID %q, got nil", tc)
		}
		if err != nil && !strings.Contains(err.Error(), "invalid run ID") {
			// Absolute paths will fail at filepath.Base check differently
			// but still should not succeed
			t.Logf("run ID %q correctly rejected: %v", tc, err)
		}
	}
}

func TestGetHistoricalJobRows_MissingFile(t *testing.T) {
	// The lookup creates the states directory, so keep it out of the real home.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
	app := &App{}
	_, err := app.GetHistoricalJobRows("nonexistent_run_12345")
	if err == nil {
		t.Error("expected error for missing state file")
	}
}

// stateFileHeader is the first line of every state file.
const stateFileHeader = "Index,JobName,Directory,TarPath,TarStatus,FileID,UploadStatus,JobID,SubmitStatus,ExtraFileIDs,ErrorMessage,LastUpdated\n"

// A run read back from disk, in the run history and after a restart of the app,
// shows each job as the run left it, at every stage a job can stop at. The app
// counts a job as done, failed or unconfirmed from these columns.
func TestHistoricalJobRowsShowHowEachJobEnded(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
	app := &App{}

	saved := state.NewManager(generateStateFilePath("run_1"))
	var want []JobRowDTO
	for i, job := range []models.JobState{
		{JobName: "submitted", TarStatus: "success", UploadStatus: "success", JobID: "FAKE1", SubmitStatus: "success"},
		{JobName: "created only", TarStatus: "success", UploadStatus: "success", JobID: "FAKE2", SubmitStatus: "skipped"},
		{JobName: "remote inputs", TarStatus: "skipped", UploadStatus: "skipped", JobID: "FAKE3", SubmitStatus: "success"},
		{JobName: "archive failed", TarStatus: "failed", UploadStatus: "pending", SubmitStatus: "failed", ErrorMessage: "no such folder"},
		{JobName: "upload failed", TarStatus: "success", UploadStatus: "failed", SubmitStatus: "failed", ErrorMessage: "connection lost"},
		{JobName: "create failed", TarStatus: "success", UploadStatus: "success", SubmitStatus: "failed", ErrorMessage: "400 \"bad core type\",\nchoose another"},
		{JobName: "submit failed", TarStatus: "success", UploadStatus: "success", JobID: "FAKE4", SubmitStatus: "failed", ErrorMessage: "403"},
		{JobName: "creating", TarStatus: "success", UploadStatus: "success", SubmitStatus: state.SubmitStatusCreating},
		{JobName: "no answer", TarStatus: "success", UploadStatus: "success", SubmitStatus: state.SubmitStatusIndeterminate, ErrorMessage: "timed out"},
		{JobName: "not reached", TarStatus: "pending", UploadStatus: "pending", SubmitStatus: "pending"},
	} {
		job.Index, job.Directory, job.TarPath = i+1, "/work/"+job.JobName, "/work/a.tar.gz"
		job.FileID, job.ExtraFileIDs = "FAKEfile", "FAKEa,FAKEb"
		if err := saved.UpdateState(&job); err != nil {
			t.Fatal(err)
		}
		want = append(want, JobRowDTO{Index: i, Directory: job.Directory, JobName: job.JobName,
			TarStatus: job.TarStatus, UploadStatus: job.UploadStatus, SubmitStatus: job.SubmitStatus,
			Status: job.SubmitStatus, JobID: job.JobID, Error: job.ErrorMessage})
	}

	rows, err := app.GetHistoricalJobRows("run_1")
	if err != nil || len(rows) != len(want) {
		t.Fatalf("GetHistoricalJobRows returned %d rows (%v), want %d", len(rows), err, len(want))
	}
	for i, row := range rows {
		if row != want[i] {
			t.Errorf("%s reads back as\n%+v, want\n%+v", want[i].JobName, row, want[i])
		}
	}
	// A line break in an error is not another job.
	if history := app.GetRunHistory(); len(history) != 1 || history[0].JobCount != len(want) {
		t.Errorf("GetRunHistory() = %+v, want one run of %d jobs", history, len(want))
	}
}

// An earlier release wrote this file, and users have its runs in their history.
func TestHistoricalJobRowsReadAnEarlierReleasesFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
	file := stateFileHeader + `1,done,/work/Run_1,/work/Run_1.tar.gz,success,FAKEf1,success,FAKEj1,success,"FAKEx1,FAKEx2",,2026-12-22T23:08:28-05:00
2,refused,"/work/Run_2, second",/work/Run_2.tar.gz,success,FAKEf2,success,,failed,,"400 ""bad core type"",
choose another",2026-12-22T23:08:28-05:00
`
	if err := os.WriteFile(generateStateFilePath("run_earlier"), []byte(file), 0600); err != nil {
		t.Fatal(err)
	}
	want := []JobRowDTO{
		{JobName: "done", Directory: "/work/Run_1", TarStatus: "success", UploadStatus: "success", SubmitStatus: "success", Status: "success", JobID: "FAKEj1"},
		{Index: 1, JobName: "refused", Directory: "/work/Run_2, second", TarStatus: "success", UploadStatus: "success", SubmitStatus: "failed", Status: "failed", Error: "400 \"bad core type\",\nchoose another"},
	}
	if rows, err := (&App{}).GetHistoricalJobRows("run_earlier"); err != nil || !slices.Equal(rows, want) {
		t.Errorf("GetHistoricalJobRows = %+v, %v; want %+v", rows, err, want)
	}
}

// The row the GUI shows for a job in the state file quotes no signed URL,
// whatever the file holds.
func TestGetHistoricalJobRowsQuoteNoCredentials(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
	statesDir := filepath.Join(home, ".rescale-int", "states")
	if err := os.MkdirAll(statesDir, 0700); err != nil {
		t.Fatal(err)
	}
	row := `1,job1,/work/job1,/work/job1.tar.gz,success,,failed,,failed,,"upload failed: Put ""https://acct.blob.core.windows.net/c/f?sv=2020-10-02&sig=FAKESIG"": EOF",2026-01-02T03:04:05Z`
	if err := os.WriteFile(filepath.Join(statesDir, "pur_old.state"), []byte(stateFileHeader+row+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	rows, err := (&App{}).GetHistoricalJobRows("pur_old")
	if err != nil || len(rows) != 1 || strings.Contains(rows[0].Error, "FAKESIG") || !strings.Contains(rows[0].Error, "sig=REDACTED") {
		t.Errorf("GetHistoricalJobRows = %+v, %v; want the row's error without its signature", rows, err)
	}
}

// TestGetRunHistory pins the home directory so the result does not depend on
// whatever the developer's own states directory holds: a missing directory
// yields an empty list rather than a panic, and a directory yields one entry
// per .state file with the run type and job count read off it.
func TestGetRunHistory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows

	app := &App{}

	if got := app.GetRunHistory(); len(got) != 0 {
		t.Fatalf("GetRunHistory() with no states directory = %+v, want no entries", got)
	}

	statesDir := filepath.Join(home, ".rescale-int", "states")
	if err := os.MkdirAll(statesDir, 0700); err != nil {
		t.Fatalf("failed to create states dir: %v", err)
	}
	saved := state.NewManager(filepath.Join(statesDir, "single_abc.state"))
	saved.InitializeState(1, "job1", "/work/job1")
	saved.InitializeState(2, "job2", "/work/job2")
	if err := saved.Save(); err != nil {
		t.Fatalf("failed to write state file: %v", err)
	}
	// Anything that is not a .state file is not a run.
	if err := os.WriteFile(filepath.Join(statesDir, "notes.txt"), []byte("ignore\n"), 0600); err != nil {
		t.Fatalf("failed to write decoy file: %v", err)
	}

	got := app.GetRunHistory()
	if len(got) != 1 {
		t.Fatalf("GetRunHistory() returned %d entries, want 1: %+v", len(got), got)
	}
	if got[0].RunID != "single_abc" || got[0].RunType != "single" || got[0].JobCount != 2 {
		t.Errorf("GetRunHistory()[0] = %+v, want runID single_abc, runType single, jobCount 2", got[0])
	}
}

// The DTO is the only path between the GUI and models.JobSpec, so a field
// missing from it is dropped in both directions: an SGE script's SSH directives
// reached the editor and then vanished on save, silently.
func TestJobSpecDTORoundTrip_CarriesEveryField(t *testing.T) {
	spec := models.JobSpec{
		Directory:             "/work/case1",
		JobName:               "case1",
		AnalysisCode:          "user_included",
		AnalysisVersion:       "1.0",
		Command:               "./run.sh",
		CoreType:              "emerald",
		CoresPerSlot:          4,
		WalltimeHours:         2.5,
		Slots:                 2,
		LicenseSettings:       `{"seats":1}`,
		ExtraInputFileIDs:     "abc,def",
		NoDecompress:          true,
		SubmitMode:            "draft",
		IsLowPriority:         true,
		OnDemandLicenseSeller: "rescale",
		LicenseFeatureName:    "abaqus",
		LicensesPerJob:        4,
		Tags:                  []string{"cfd"},
		ProjectID:             "proj-1",
		OrgCode:               "acme",
		Automations:           []string{"auto-1"},
		InputFiles:            []string{"file-1"},
		LocalInputFiles:       []string{"/work/case1/model.inp"},
		TarSubpath:            "outputs",
		CIDRRule:              "10.0.0.0/8",
		PublicKey:             "ssh-ed25519 AAAAC3Nz",
		SSHPort:               2222,
	}

	if got := dtoToJobSpec(jobSpecToDTO(spec)); !reflect.DeepEqual(got, spec) {
		t.Errorf("round trip lost fields:\n got %+v\nwant %+v", got, spec)
	}
}

// The three SSH fields are the ones the DTO was missing; named individually so
// a regression says which one went.
func TestJobSpecDTO_CarriesSSHFields(t *testing.T) {
	dto := jobSpecToDTO(models.JobSpec{
		CIDRRule:  "10.0.0.0/8",
		PublicKey: "ssh-ed25519 AAAAC3Nz",
		SSHPort:   2222,
	})

	if dto.CIDRRule != "10.0.0.0/8" {
		t.Errorf("CIDRRule = %q, want the rule the job was given", dto.CIDRRule)
	}
	if dto.PublicKey != "ssh-ed25519 AAAAC3Nz" {
		t.Errorf("PublicKey = %q, want the key the job was given", dto.PublicKey)
	}
	if dto.SSHPort != 2222 {
		t.Errorf("SSHPort = %d, want 2222", dto.SSHPort)
	}

	spec := dtoToJobSpec(dto)
	if spec.CIDRRule != "10.0.0.0/8" || spec.PublicKey != "ssh-ed25519 AAAAC3Nz" || spec.SSHPort != 2222 {
		t.Errorf("dtoToJobSpec dropped the SSH fields: %+v", spec)
	}
}

// Common Input Files are checked, and a folder in them expanded, before a PUR
// run starts: an entry that cannot be uploaded refuses the run, naming it, where
// it used to fail the run after it had begun. What CommonFiles refuses is
// covered in its own package; this pins where the GUI asks.
func TestStartBulkRun_RefusesCommonFilesItCannotUpload(t *testing.T) {
	setIsolatedUserConfigEnv(t)
	root := t.TempDir()
	caseA, caseB := filepath.Join(root, "caseA"), filepath.Join(root, "caseB")
	writeScanFile(t, caseA, "model.inp")
	writeScanFile(t, caseB, filepath.Join("mesh", "model.inp"))

	cfg, err := config.LoadConfigCSV("") // defaults, no API key: nothing can reach a server
	if err != nil {
		t.Fatal(err)
	}
	eng, err := core.NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	runID, err := (&App{engine: eng}).StartBulkRunWithOptions([]JobSpecDTO{{JobName: "job1"}},
		PURRunOptionsDTO{CommonInputFiles: caseA + "," + caseB})
	if err == nil || eng.IsRunActive() || !strings.Contains(err.Error(), filepath.Join(caseA, "model.inp")) ||
		!strings.Contains(err.Error(), filepath.Join(caseB, "mesh", "model.inp")) {
		t.Errorf("started run %q (error %v), want it refused before it starts, naming both files", runID, err)
	}
}

// The GUI's PUR and single-job runs are refused before they start, with the
// CLI's own checks, when the pipeline cannot run them: a worker count of zero
// stalled the run, a negative one panicked while the pipeline was built, and an
// unrecognized submit mode created every job and submitted none.
func TestStartRun_RefusesWhatThePipelineCannotRun(t *testing.T) {
	setIsolatedUserConfigEnv(t)
	for _, tc := range []struct {
		name, submitMode string
		tarWorkers       int
		want             string
	}{
		{"zero workers", "", 0, "tar_workers must be at least 1 (got 0)"},
		{"negative workers", "", -1, "tar_workers must be at least 1 (got -1)"},
		{"unknown submit mode", "maybe", 4, `unrecognized submitMode: "maybe"`},
	} {
		for _, start := range []struct {
			name string
			run  func(*App, JobSpecDTO) (string, error)
		}{
			{"PUR", func(a *App, job JobSpecDTO) (string, error) {
				return a.StartBulkRunWithOptions([]JobSpecDTO{job}, PURRunOptionsDTO{})
			}},
			{"single job", func(a *App, job JobSpecDTO) (string, error) {
				return a.StartSingleJob(SingleJobInputDTO{InputMode: "remoteFiles", RemoteFileIDs: []string{"FAKE"}, Job: job})
			}},
		} {
			t.Run(start.name+"/"+tc.name, func(t *testing.T) {
				cfg, err := config.LoadConfigCSV("") // defaults, no API key: nothing can reach a server
				if err != nil {
					t.Fatal(err)
				}
				cfg.TarWorkers = tc.tarWorkers
				eng, err := core.NewEngine(cfg)
				if err != nil {
					t.Fatal(err)
				}
				a := &App{engine: eng}
				runID, err := start.run(a, JobSpecDTO{JobName: "job1", SubmitMode: tc.submitMode})
				if err == nil || !strings.Contains(err.Error(), tc.want) || eng.IsRunActive() {
					t.Errorf("started run %q (active %v) with error %v, want it refused with %q",
						runID, eng.IsRunActive(), err, tc.want)
				}
			})
		}
	}
}
