package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/reporting"
)

// TestConcurrentTransitionsDoNotRaceWithCheckpoints reproduces F16 under -race:
// one worker changes a job's fields while another worker's checkpoint
// serializes every job under the manager's lock. The manager's lock cannot
// cover a state object it has handed out, so the write and the checkpoint's
// read of the same field are unsynchronized.
//
// Without -race this is a liveness check; the failure it exists for is the race
// report.
func TestConcurrentTransitionsDoNotRaceWithCheckpoints(t *testing.T) {
	mgr := NewManager(filepath.Join(t.TempDir(), "state.csv"))

	const jobs = 4
	for i := 1; i <= jobs; i++ {
		mgr.InitializeState(i, fmt.Sprintf("job_%d", i), "/runs")
	}

	var wg sync.WaitGroup
	for i := 1; i <= jobs; i++ {
		index := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 200; n++ {
				// The upload worker's sequence: take the job's state, record
				// what the upload produced, then checkpoint it.
				st := mgr.GetState(index)
				if st == nil {
					t.Errorf("job %d has no state", index)
					return
				}
				st.FileID = fmt.Sprintf("file-%d-%d", index, n)
				st.UploadStatus = "success"
				if err := mgr.UpdateState(st); err != nil {
					t.Errorf("UpdateState: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()

	// Every job's last transition survived, and the file the checkpoints wrote
	// is readable.
	reloaded := NewManager(mgr.FilePath())
	if err := reloaded.Load(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	for i := 1; i <= jobs; i++ {
		st := reloaded.GetState(i)
		if st == nil {
			t.Fatalf("job %d missing from the reloaded state file", i)
		}
		if st.UploadStatus != "success" {
			t.Errorf("job %d: UploadStatus = %q, want success", i, st.UploadStatus)
		}
	}
}

// TestUpdateStateKeepsLiveUploadProgress guards the one field snapshots would
// otherwise roll back: the pipeline reports progress through the manager while
// holding a snapshot taken before the transfer began, so checkpointing that
// snapshot must not reset what the transfer has reported since.
func TestUpdateStateKeepsLiveUploadProgress(t *testing.T) {
	mgr := NewManager(filepath.Join(t.TempDir(), "state.csv"))
	snapshot := mgr.InitializeState(1, "job_1", "/runs/Run_1")

	mgr.UpdateUploadProgressByName("job_1", 0.6)

	snapshot.UploadStatus = "success"
	if err := mgr.UpdateState(snapshot); err != nil {
		t.Fatalf("UpdateState: %v", err)
	}

	if got := mgr.GetState(1).UploadProgress; got != 0.6 {
		t.Errorf("UploadProgress = %v, want the 0.6 the transfer reported", got)
	}

	// A caller with something to say about progress still sets it.
	snapshot.UploadProgress = 1
	if err := mgr.UpdateState(snapshot); err != nil {
		t.Fatalf("UpdateState: %v", err)
	}
	if got := mgr.GetState(1).UploadProgress; got != 1 {
		t.Errorf("UploadProgress = %v, want 1", got)
	}
}

// TestHandedOutStateDoesNotReachTheManager pins the other half of F16: a state
// object the manager gave out is the caller's own. Changing it must not alter
// what a checkpoint would write, since the manager cannot lock around a change
// it never sees.
func TestHandedOutStateDoesNotReachTheManager(t *testing.T) {
	mgr := NewManager(filepath.Join(t.TempDir(), "state.csv"))
	mgr.InitializeState(1, "job_1", "/runs/Run_1")

	for name, taken := range map[string]func() *models.JobState{
		"GetState":        func() *models.JobState { return mgr.GetState(1) },
		"GetAllStates":    func() *models.JobState { return mgr.GetAllStates()[0] },
		"InitializeState": func() *models.JobState { return mgr.InitializeState(2, "job_2", "/runs/Run_2") },
	} {
		t.Run(name, func(t *testing.T) {
			st := taken()
			index := st.Index
			st.JobID = "leaked"

			if stored := mgr.GetState(index); stored.JobID != "" {
				t.Errorf("job %d: JobID = %q in the manager, want it unchanged until UpdateState",
					index, stored.JobID)
			}
		})
	}
}

// TestStateWrittenBeforeIndeterminateLoadsUnchanged pins the compatibility
// claim behind SubmitStatusIndeterminate: it is another value in a column that
// already exists, so a state file an earlier binary wrote reads back exactly as
// it did. The fixture is literal for that reason — a file this test constructed
// through the manager would only prove the manager agrees with itself.
func TestStateWrittenBeforeIndeterminateLoadsUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.csv")
	fixture := "Index,JobName,Directory,TarPath,TarStatus,FileID,UploadStatus,JobID,SubmitStatus,ExtraFileIDs,ErrorMessage,LastUpdated\n" +
		"1,job_1,/runs/Run_1,/runs/job_1.tar.gz,success,file-1,success,job-abc,success,extra-1,,2026-01-02T03:04:05Z\n" +
		"2,job_2,/runs/Run_2,,pending,,pending,,failed,,tar failed,2026-01-02T03:04:06Z\n"
	if err := os.WriteFile(path, []byte(fixture), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	mgr := NewManager(path)
	if err := mgr.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}

	want := map[int]models.JobState{
		1: {Index: 1, JobName: "job_1", Directory: "/runs/Run_1", TarPath: "/runs/job_1.tar.gz",
			TarStatus: "success", FileID: "file-1", UploadStatus: "success", JobID: "job-abc",
			SubmitStatus: "success", ExtraFileIDs: "extra-1",
			LastUpdated: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)},
		2: {Index: 2, JobName: "job_2", Directory: "/runs/Run_2", TarStatus: "pending",
			UploadStatus: "pending", SubmitStatus: "failed", ErrorMessage: "tar failed",
			LastUpdated: time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC)},
	}
	for index, expected := range want {
		got := mgr.GetState(index)
		if got == nil {
			t.Fatalf("job %d missing after load", index)
		}
		if !got.LastUpdated.Equal(expected.LastUpdated) {
			t.Errorf("job %d LastUpdated = %s, want %s", index, got.LastUpdated, expected.LastUpdated)
		}
		got.LastUpdated = expected.LastUpdated
		if *got != expected {
			t.Errorf("job %d loaded as %+v, want %+v", index, *got, expected)
		}
	}
}

// TestUnconfirmedStatusesSurviveTheStateFile is the other half: both values a
// job's creation can be left at are written and read back like any other,
// without changing the columns a state file has.
func TestUnconfirmedStatusesSurviveTheStateFile(t *testing.T) {
	for _, status := range []string{SubmitStatusIndeterminate, SubmitStatusCreating} {
		t.Run(status, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.csv")
			mgr := NewManager(path)
			st := mgr.InitializeState(1, "job_1", "/runs/Run_1")
			st.TarStatus = "success"
			st.UploadStatus = "success"
			st.SubmitStatus = status
			st.ErrorMessage = "job may have been created"
			if err := mgr.UpdateState(st); err != nil {
				t.Fatalf("UpdateState: %v", err)
			}

			written, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read state: %v", err)
			}
			header := strings.SplitN(string(written), "\n", 2)[0]
			if got := len(strings.Split(header, ",")); got != 12 {
				t.Errorf("state file header has %d columns, want the unchanged 12: %s", got, header)
			}

			reread := NewManager(path)
			if err := reread.Load(); err != nil {
				t.Fatalf("Load: %v", err)
			}
			got := reread.GetState(1)
			if got == nil {
				t.Fatal("job 1 missing after reload")
			}
			if got.SubmitStatus != status {
				t.Errorf("SubmitStatus = %q, want %q", got.SubmitStatus, status)
			}
			if got.ErrorMessage != "job may have been created" {
				t.Errorf("ErrorMessage = %q, want it preserved", got.ErrorMessage)
			}
			if got.JobID != "" {
				t.Errorf("JobID = %q, want empty", got.JobID)
			}
			if !MayAlreadyExist(got) {
				t.Errorf("a job reloaded at %q is not treated as possibly created", status)
			}
		})
	}
}

// TestInMemoryManagerWritesNothing covers a run started without --state: there
// is no file to write, so the manager holds the run in memory and every write
// succeeds.
//
// The empty path used to be persisted like any other, which meant
// os.MkdirAll("."), os.Create(".tmp") in the working directory and a rename onto
// "" that cannot succeed. Every save reported that failure. It went unnoticed
// while the pipeline ignored save errors; now that a save it cannot make stops
// the job before the next irreversible step, an unstated run archived and
// uploaded every job and then failed each one at the first checkpoint.
func TestInMemoryManagerWritesNothing(t *testing.T) {
	// The directory the empty path resolved against. os.Chdir with the old
	// directory restored on cleanup, which is what t.Chdir does.
	work := t.TempDir()
	t.Chdir(work)

	mgr := NewManager("")
	if err := mgr.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := mgr.FilePath(); got != "" {
		t.Errorf("FilePath() = %q, want empty: the pipeline seeds this run's archive namespace from it", got)
	}
	if err := mgr.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// The pipeline's own sequence, whose checkpoints are what failed: the
	// upload's file ID, then the intent recorded before a creation, then the
	// job the platform named.
	st := mgr.InitializeState(1, "job_1", "/runs/Run_1")
	st.TarStatus = "success"
	st.UploadStatus = "success"
	st.FileID = "file-123"
	if err := mgr.UpdateState(st); err != nil {
		t.Fatalf("checkpoint after upload: %v", err)
	}

	st.SubmitStatus = SubmitStatusCreating
	if err := mgr.UpdateState(st); err != nil {
		t.Fatalf("record create intent: %v", err)
	}
	if !MayAlreadyExist(mgr.GetState(1)) {
		t.Error("a creation recorded as going out is not held in memory as unconfirmed")
	}

	st.JobID = "job-abc"
	st.SubmitStatus = "skipped"
	if err := mgr.UpdateState(st); err != nil {
		t.Fatalf("checkpoint after create: %v", err)
	}

	got := mgr.GetState(1)
	if got == nil {
		t.Fatal("job 1 has no state")
	}
	if got.FileID != "file-123" || got.JobID != "job-abc" || got.SubmitStatus != "skipped" {
		t.Errorf("state = %+v, want the upload's file ID, the job ID and SubmitStatus skipped", *got)
	}
	if all := mgr.GetAllStates(); len(all) != 1 || all[0].JobID != "job-abc" {
		t.Errorf("GetAllStates() = %v, want the one job the run recorded", all)
	}

	// Nothing reached the filesystem: no ".tmp" left behind, and no entry named
	// after the empty path.
	entries, err := os.ReadDir(work)
	if err != nil {
		t.Fatalf("read working directory: %v", err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Errorf("a run with no state file wrote %v into the working directory", names)
	}
}

// A file that is not a state file is refused rather than loaded as a state with
// no jobs, which the first save would replace it with. An empty file, and a
// state that another program saved with a byte order mark, still load.
func TestLoadRefusesAnotherKindOfFile(t *testing.T) {
	const head = "Index,JobName,Directory,TarPath,TarStatus,FileID,UploadStatus,JobID,SubmitStatus,ExtraFileIDs,ErrorMessage,LastUpdated\n"
	const row = "1,job_1,,,skipped,,skipped,J1,success,,,2026-01-02T03:04:05Z\n"
	for name, tc := range map[string]struct {
		content string
		refused bool
		jobs    int
	}{
		"empty":                    {"", false, 0},
		"header alone":             {head, false, 0},
		"byte order mark":          {"\ufeff" + head + row, false, 1},
		"byte order mark, quotes":  {"\ufeff" + strings.Replace(head, "Index", `"Index"`, 1) + row, false, 1},
		"jobs CSV":                 {"Directory,JobName,AnalysisCode,Command,CoreType,CoresPerSlot,WalltimeHours,Slots,LicenseSettings\nrun_1,run_1,user_included,./run.sh,emerald,4,1.0,1,\n", true, 0},
		"jobs CSV, no rows":        {"Directory,JobName,AnalysisCode\n", true, 0},
		"semicolons":               {strings.ReplaceAll(head+row, ",", ";"), true, 0},
		"a script":                 {"#!/bin/sh\n./run.sh\n", true, 0},
		"a script that is no CSV":  {"echo \"run\"\n", true, 0},
		"state rows and no header": {row, true, 0},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "file")
			if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			mgr := NewManager(path)
			err := mgr.Load()
			if (err != nil) != tc.refused || (tc.refused && !reporting.IsUsageError(err)) {
				t.Errorf("Load returned %v, want a refusal that is the user's own: %v", err, tc.refused)
			}
			if got := len(mgr.GetAllStates()); got != tc.jobs {
				t.Errorf("%d jobs loaded, want %d", got, tc.jobs)
			}
		})
	}
}

// TestInMemoryManagerLoadReadsNothing pins the other half: an in-memory manager
// starts empty however the working directory looks, so a file some earlier run
// left there is never picked up as this run's state.
func TestInMemoryManagerLoadReadsNothing(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	if err := os.WriteFile(filepath.Join(work, ".tmp"), []byte(
		"Index,JobName,Directory,TarPath,TarStatus,FileID,UploadStatus,JobID,SubmitStatus,ExtraFileIDs,ErrorMessage,LastUpdated\n"+
			"1,job_1,/runs/Run_1,,success,file-1,success,job-old,success,,,2026-01-02T03:04:05Z\n"), 0o644); err != nil {
		t.Fatalf("write leftover: %v", err)
	}

	mgr := NewManager("")
	if err := mgr.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if all := mgr.GetAllStates(); len(all) != 0 {
		t.Errorf("Load() picked up %v, want nothing: this run has no state file", all)
	}
}

// TestMayAlreadyExist pins what the pipeline and the CLI both ask of a loaded
// state: a creation that went out, or was recorded as going out, and never came
// back with a job ID. Answering yes to anything else would skip work a resume
// owes; answering no to either would create a job the platform may be running.
func TestMayAlreadyExist(t *testing.T) {
	for name, tc := range map[string]struct {
		st   *models.JobState
		want bool
	}{
		"sent, never answered":  {&models.JobState{SubmitStatus: SubmitStatusIndeterminate}, true},
		"recorded as going out": {&models.JobState{SubmitStatus: SubmitStatusCreating}, true},
		"named by the platform": {&models.JobState{SubmitStatus: SubmitStatusCreating, JobID: "job-abc"}, false},
		"answered late":         {&models.JobState{SubmitStatus: SubmitStatusIndeterminate, JobID: "job-abc"}, false},
		"not attempted":         {&models.JobState{SubmitStatus: "pending"}, false},
		"failed outright":       {&models.JobState{SubmitStatus: "failed"}, false},
		"created and submitted": {&models.JobState{SubmitStatus: "success", JobID: "job-abc"}, false},
		"absent":                {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := MayAlreadyExist(tc.st); got != tc.want {
				t.Errorf("MayAlreadyExist() = %v, want %v", got, tc.want)
			}
		})
	}
}

// A job's recorded reason can quote a storage URL with its SAS signature, and
// the state file stays on disk after the run. It is the user's alone, and it
// keeps the reason without the credential.
func TestStateFileIsPrivateAndHoldsNoCredentials(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	mgr := NewManager(filepath.Join(dir, "run.csv"))
	st := mgr.InitializeState(1, "job_1", "/runs/Run_1")
	st.UploadStatus = "failed"
	st.ErrorMessage = `failed to stage block 0: Put "https://acct.blob.core.windows.net/container/file.bin?comp=block` +
		`&sig=SECRETSIGNATURE%3D&sp=rwdlac": dial tcp 192.0.2.1:443: connect: connection refused`
	if err := mgr.UpdateState(st); err != nil {
		t.Fatalf("UpdateState: %v", err)
	}

	data, err := os.ReadFile(mgr.FilePath())
	if err != nil || strings.Contains(string(data), "SECRETSIGNATURE") || !strings.Contains(string(data), "sig=REDACTED") {
		t.Errorf("the state file holds %q (%v), want the reason without its signature", data, err)
	}
	if runtime.GOOS == "windows" {
		return // no Unix permission bits
	}
	for path, want := range map[string]os.FileMode{dir: 0o700, mgr.FilePath(): 0o600} {
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s has mode %v, want %v", path, got, want)
		}
	}
}

// Two runs on one state file can save at once. Each save writes a temp file of
// its own, so none fails and the state file is always one run's whole state,
// saved in the latest round.
func TestConcurrentSavesKeepTheStateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.csv")
	for round := range 50 {
		var wg sync.WaitGroup
		errs := make(chan error, 8)
		for run := range 2 {
			mgr := NewManager(path)
			name := fmt.Sprintf("job_%d_%d", round, run)
			mgr.InitializeState(1, name, "/runs/"+name)
			for range 4 {
				wg.Go(func() {
					// Windows can refuse a rename onto a file another rename is
					// replacing, with ERROR_ACCESS_DENIED (5) or ERROR_SHARING_VIOLATION
					// (32), two of the errors Go's own robustio retries a rename on.
					var linkErr *os.LinkError
					if err := mgr.Save(); err != nil && !(runtime.GOOS == "windows" && errors.As(err, &linkErr) && linkErr.Op == "rename" &&
						(linkErr.Err == syscall.Errno(5) || linkErr.Err == syscall.Errno(32))) {
						errs <- err
					}
				})
			}
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("round %d: a save failed: %v", round, err)
		}
		loaded := NewManager(path)
		err := loaded.Load()
		if got := loaded.GetState(1); err != nil || got == nil || !strings.HasPrefix(got.JobName, fmt.Sprintf("job_%d_", round)) || got.Directory != "/runs/"+got.JobName {
			t.Fatalf("round %d: the state file holds %+v (%v), want one of this round's runs, whole", round, got, err)
		}
	}
	if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 1 {
		t.Errorf("the state directory holds %d entries (%v), want the state file alone", len(entries), err)
	}
}
