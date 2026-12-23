package daemon

import (
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/crypto" // package name is 'encryption'
	"github.com/rescale/rescale-int/internal/events"
	"github.com/rescale/rescale-int/internal/logging"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/services"
	"github.com/rescale/rescale-int/internal/transfer"
)

// newDownloadTestDaemon assembles a Daemon, as New does, around a test API
// client pointed at a local httptest server. New() cannot be used here: it
// builds a real API client, which rejects non-HTTPS base URLs.
func newDownloadTestDaemon(t *testing.T, baseURL, downloadDir string, elig EligibilityConfig) *Daemon {
	t.Helper()
	isolateHome(t)
	appCfg := &config.Config{APIKey: "test-key", APIBaseURL: baseURL, ProxyMode: "no-proxy"}
	cfg := DefaultConfig()
	cfg.StateFile = filepath.Join(t.TempDir(), "state.json")
	cfg.DownloadDir = downloadDir
	cfg.UseJobNameDir = false
	cfg.Eligibility = elig
	return newDaemon(appCfg, cfg, api.NewClientForTest(appCfg), NewState(cfg.StateFile), logging.NewLogger("daemon-test", nil))
}

// runDownloadJob calls downloadJob with a hard deadline, for a job whose folder
// goes straight in the download folder. A wedged downloadJob (the zero-task
// WaitForBatch spin) leaks a goroutine rather than blocking the test run, and
// reports as a failure instead of a 10-minute hang.
func runDownloadJob(t *testing.T, d *Daemon, job *CompletedJob, budget time.Duration) DownloadOutcome {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()

	done := make(chan DownloadOutcome, 1)
	go func() { done <- d.downloadJob(ctx, job, d.cfg.DownloadDir) }()

	select {
	case outcome := <-done:
		return outcome
	case <-time.After(budget):
		t.Fatalf("downloadJob did not return within %s", budget)
		return ""
	}
}

// Every file already on disk means zero requests reach the queue. The batch
// then registers no tasks, its pre-registered metadata is cleaned up, and
// GetBatchStats can never resolve the batch ID again — WaitForBatch used to
// spin on that forever, wedging the poll guard for the daemon's lifetime.
func TestDownloadJob_AllFilesPresentDoesNotHang(t *testing.T) {
	const jobID = "abcdef"
	dir := t.TempDir()

	files := []models.JobFile{
		{ID: "f1", Name: "out1.txt", DecryptedSize: 5},
		{ID: "f2", Name: "out2.txt", DecryptedSize: 3},
	}
	d := newPlatform(t, &fakeJob{id: jobID, files: files}).daemon(dir, EligibilityConfig{})

	outDir := ComputeOutputDir(dir, jobID, "job", false)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "out1.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "out2.txt"), []byte("abc"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	outcome := runDownloadJob(t, d, &CompletedJob{ID: jobID, Name: "job"}, 20*time.Second)
	if outcome != OutcomeDownloaded {
		t.Fatalf("outcome = %q, want %q", outcome, OutcomeDownloaded)
	}
	entry := d.state.Downloaded[jobID]
	if entry == nil {
		t.Fatal("job not recorded in state")
	}
	if entry.Error != "" {
		t.Errorf("state error = %q, want empty", entry.Error)
	}
	if entry.FileCount != 2 {
		t.Errorf("FileCount = %d, want 2", entry.FileCount)
	}
	if entry.TotalSize != 8 {
		t.Errorf("TotalSize = %d, want 8", entry.TotalSize)
	}
}

// A completed job with an empty output set must be tagged. Without the tag it
// passes the tag-first eligibility check on every subsequent poll forever.
func TestDownloadJob_NoFilesAppliesDownloadedTag(t *testing.T) {
	const jobID = "mnopqr"
	dir := t.TempDir()

	p := newPlatform(t, &fakeJob{id: jobID})
	d := p.daemon(dir, EligibilityConfig{LookbackDays: 7})

	outcome := runDownloadJob(t, d, &CompletedJob{ID: jobID, Name: "job"}, 20*time.Second)
	if outcome != OutcomeNoFiles {
		t.Fatalf("outcome = %q, want %q", outcome, OutcomeNoFiles)
	}
	if n := p.puts(config.DownloadedTag); n != 1 {
		t.Errorf("the done tag was put on %d times, want 1", n)
	}
	if entry := d.state.Downloaded[jobID]; entry == nil || entry.PendingTagApply {
		t.Errorf("expected a tagged state entry, got %+v", entry)
	}
}

// A batch cancelled before its first task registers leaves nothing for the
// queue to resolve. Waiting on it used to spin for the whole context budget;
// the wait now fails fast, and a user cancel is not reported as a fault.
func TestWaitForRegisteredBatch_FailsFastWhenBatchVanished(t *testing.T) {
	appCfg := &config.Config{APIKey: "test-key", APIBaseURL: "http://127.0.0.1:0", ProxyMode: "no-proxy"}
	ts := services.NewTransferService(api.NewClientForTest(appCfg), events.NewEventBus(0), services.TransferServiceConfig{MaxConcurrent: 2})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	start := time.Now()
	_, err := ts.WaitForRegisteredBatch(ctx, "daemon:gone:1")
	if !errors.Is(err, services.ErrBatchVanished) {
		t.Fatalf("err = %v, want ErrBatchVanished", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("took %s to give up; it should fail on the first tick", elapsed)
	}

	// The tolerant variant must keep its behaviour: before dispatch finishes, a
	// batch that is not registered yet is normal, not an error.
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer shortCancel()
	if _, err := ts.WaitForBatch(shortCtx, "daemon:gone:1"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("WaitForBatch err = %v, want DeadlineExceeded (it must keep waiting)", err)
	}
}

// Repeated attempts at the same job produce one Transfers row each. Without the
// attempt number they are indistinguishable, since the label is otherwise
// identical and the start time is dropped with the batch's scan metadata.
func TestDownloadJob_LabelsRepeatAttempts(t *testing.T) {
	const jobID = "efghij"
	dir := t.TempDir()

	files := []models.JobFile{{ID: "f1", Name: "out1.txt", DecryptedSize: 9}}
	d := newPlatform(t, &fakeJob{id: jobID, files: files}).daemon(dir, EligibilityConfig{})
	job := &CompletedJob{ID: jobID, Name: "job"}

	for i := 0; i < 2; i++ {
		if outcome := runDownloadJob(t, d, job, 60*time.Second); outcome != OutcomePartialFailure {
			t.Fatalf("attempt %d outcome = %q, want %q", i+1, outcome, OutcomePartialFailure)
		}
	}

	labels := make(map[string]struct{})
	tasks := d.ts.GetQueue().GetTasks()
	for i := range tasks {
		labels[tasks[i].BatchLabel] = struct{}{}
	}
	if _, ok := labels["Auto: job"]; !ok {
		t.Errorf("first attempt should carry the plain label, got %v", labels)
	}
	if _, ok := labels["Auto: job (attempt 2)"]; !ok {
		t.Errorf("second attempt should be labelled as such, got %v", labels)
	}
}

// The job's file listing carries all a download needs to know of a file. Asking
// for each file's details again costs a rate-limited request per file, which
// for a job of a thousand files is minutes before its last download can start.
func TestDownloadJob_UsesTheDetailsTheListingGave(t *testing.T) {
	const jobID = "details1"
	files := []models.JobFile{
		{ID: "f1", Name: "a.txt", DecryptedSize: 1},
		{ID: "f2", Name: "b.txt", DecryptedSize: 1},
		{ID: "f3", Name: "c.txt", DecryptedSize: 1},
	}
	p := newPlatform(t, &fakeJob{id: jobID, files: files})
	d := p.daemon(t.TempDir(), EligibilityConfig{})

	// The platform refuses the credentials every download asks for first, so
	// the job fails, with each file's download under way.
	if outcome := runDownloadJob(t, d, &CompletedJob{ID: jobID, Name: "job"}, 60*time.Second); outcome != OutcomePartialFailure {
		t.Fatalf("outcome = %q, want %q", outcome, OutcomePartialFailure)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.fileInfos) != 0 {
		t.Errorf("asked for the details of %v again after listing them", p.fileInfos)
	}
	for _, f := range files {
		if p.fetches[storagePath(f.ID)] == 0 {
			t.Errorf("%s was not fetched from where the listing says it is; fetched %v", f.Name, p.fetches)
		}
	}
}

// The shared queue never removes terminal tasks, so a daemon polling for weeks
// would keep one task per downloaded file forever. Finished batches beyond the
// most recent daemonBatchHistoryLimit are retired; the recent ones stay so the
// Transfers tab still shows them.
func TestRetireOldBatchesBoundsTheQueue(t *testing.T) {
	d := newDownloadTestDaemon(t, "http://127.0.0.1:0", t.TempDir(), EligibilityConfig{})
	queue := d.ts.GetQueue()

	total := daemonBatchHistoryLimit + 5
	ids := make([]string, 0, total)
	for i := 0; i < total; i++ {
		batchID := fmt.Sprintf("daemon:job%02d:1", i)
		ids = append(ids, batchID)
		task := queue.TrackTransferWithBatch("f.dat", 1, transfer.TaskTypeDownload,
			"src", "/dest", services.SourceLabelDaemon, batchID, "Auto: job")
		queue.Complete(task.ID)
		d.retireOldBatches(batchID)
	}

	if got := len(queue.GetTasks()); got != daemonBatchHistoryLimit {
		t.Errorf("tasks retained = %d, want %d", got, daemonBatchHistoryLimit)
	}

	live := make(map[string]struct{})
	tasks := queue.GetTasks()
	for i := range tasks {
		live[tasks[i].BatchID] = struct{}{}
	}
	for _, id := range ids[:5] {
		if _, ok := live[id]; ok {
			t.Errorf("batch %s should have been retired", id)
		}
	}
	for _, id := range ids[5:] {
		if _, ok := live[id]; !ok {
			t.Errorf("recent batch %s should still be visible", id)
		}
	}
}

// Each attempt gets its own batch ID. Terminal tasks are never removed from the
// shared queue, so a stable per-job ID made attempt N see attempts 1..N-1's
// failures and the job could never stop being reported as failed.
func TestDownloadJob_RetryDoesNotInheritEarlierFailures(t *testing.T) {
	const jobID = "stuvwx"
	dir := t.TempDir()

	// Not on disk, and its storage credentials 404, so the dispatched download
	// fails fast.
	files := []models.JobFile{{ID: "f1", Name: "out1.txt", DecryptedSize: 9}}
	d := newPlatform(t, &fakeJob{id: jobID, files: files}).daemon(dir, EligibilityConfig{})

	job := &CompletedJob{ID: jobID, Name: "job"}

	if outcome := runDownloadJob(t, d, job, 60*time.Second); outcome != OutcomePartialFailure {
		t.Fatalf("attempt 1 outcome = %q, want %q", outcome, OutcomePartialFailure)
	}
	firstErr := d.state.Downloaded[jobID].Error
	if !strings.HasPrefix(firstErr, "1 failed") {
		t.Fatalf("attempt 1 error = %q, want it to start with %q", firstErr, "1 failed")
	}

	if outcome := runDownloadJob(t, d, job, 60*time.Second); outcome != OutcomePartialFailure {
		t.Fatalf("attempt 2 outcome = %q, want %q", outcome, OutcomePartialFailure)
	}
	secondErr := d.state.Downloaded[jobID].Error
	if !strings.HasPrefix(secondErr, "1 failed") {
		t.Errorf("attempt 2 error = %q; attempt 1's failure leaked into this attempt's batch stats", secondErr)
	}

	// Two distinct daemon batches, one per attempt.
	seen := make(map[string]struct{})
	tasks := d.ts.GetQueue().GetTasks()
	for i := range tasks {
		if tasks[i].BatchID != "" {
			seen[tasks[i].BatchID] = struct{}{}
		}
	}
	if len(seen) != 2 {
		t.Errorf("distinct batch IDs = %d, want 2 (%v)", len(seen), seen)
	}
}

// sha512Of returns the checksum the API would carry for these bytes.
func sha512Of(t *testing.T, data []byte) []models.FileChecksum {
	t.Helper()
	sum := sha512.Sum512(data)
	return []models.FileChecksum{{HashFunction: "sha512", FileHash: hex.EncodeToString(sum[:])}}
}

// alreadyDownloaded adopts a same-size file only when its SHA-512 matches it.
// With nothing to check against it adopts by length, and warns when the file
// carried some other checksum, as downloads do; a file with no checksum at all
// stays quiet.
func TestAlreadyDownloadedChecksums(t *testing.T) {
	localPath := filepath.Join(t.TempDir(), "out1.txt")
	writeFile(t, localPath, "world") // what an interrupted download of "hello" leaves
	remote := sha512Of(t, []byte("hello"))[0].FileHash
	for _, tc := range []struct {
		checksums   []models.FileChecksum
		adopt, warn bool
	}{
		{[]models.FileChecksum{{HashFunction: "md5", FileHash: "abc"}}, true, true},
		{nil, true, false},
		{[]models.FileChecksum{{HashFunction: "sha512"}}, true, false}, // no hash: no checksum
		{[]models.FileChecksum{{HashFunction: "sha512", FileHash: remote}}, false, true},
	} {
		var logs bytes.Buffer
		d := &Daemon{logger: logging.NewLoggerWithWriter(&logs)}
		if got := d.alreadyDownloaded(localPath, models.JobFile{DecryptedSize: 5, FileChecksums: tc.checksums}); got != tc.adopt {
			t.Errorf("checksums %v: adopted %v, want %v", tc.checksums, got, tc.adopt)
		}
		if warned := strings.Contains(logs.String(), `"level":"warn"`); warned != tc.warn {
			t.Errorf("checksums %v: warned %v, want %v; logged %s", tc.checksums, warned, tc.warn, logs.String())
		}
	}
}

// The daemon adopted any file whose length matched the remote file's, which is
// exactly what a failed download leaves behind: a pre-allocated or partly
// written file is full-size and holed. Once that file is adopted, no later poll
// ever fetches the real bytes — the job is permanently recorded as downloaded
// with a corrupt file in place. When the remote file carries a checksum, that
// checksum is the test.
func TestDownloadJob_ReDownloadsAnExistingFileThatFailsItsChecksum(t *testing.T) {
	const jobID = "checksum1"
	dir := t.TempDir()

	// The remote file's checksum belongs to different bytes of the same length.
	files := []models.JobFile{{
		ID:            "f1",
		Name:          "out1.txt",
		DecryptedSize: 5,
		FileChecksums: sha512Of(t, []byte("hello")),
	}}
	d := newPlatform(t, &fakeJob{id: jobID, files: files}).daemon(dir, EligibilityConfig{})

	outDir := ComputeOutputDir(dir, jobID, "job", false)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "out1.txt"), []byte("world"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	// Its storage credentials 404, so the re-download this must trigger fails
	// fast — and a failure is itself the proof that the file was not adopted.
	outcome := runDownloadJob(t, d, &CompletedJob{ID: jobID, Name: "job"}, 60*time.Second)
	if outcome != OutcomePartialFailure {
		t.Fatalf("outcome = %q, want %q: the wrong-content file was adopted instead of re-downloaded",
			outcome, OutcomePartialFailure)
	}
}

// The other half: a file that does hash to the remote checksum is adopted, and
// the next poll must not hash it again. Auto-download polls every few minutes
// over job output directories that can run to many gigabytes, so re-reading
// every adopted file each cycle is not a cost the daemon can carry.
func TestDownloadJob_DoesNotRehashAVerifiedFile(t *testing.T) {
	const jobID = "checksum2"
	dir := t.TempDir()

	payload := []byte("hello")
	files := []models.JobFile{{
		ID:            "f1",
		Name:          "out1.txt",
		DecryptedSize: int64(len(payload)),
		FileChecksums: sha512Of(t, payload),
	}}
	d := newPlatform(t, &fakeJob{id: jobID, files: files}).daemon(dir, EligibilityConfig{})

	outDir := ComputeOutputDir(dir, jobID, "job", false)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "out1.txt"), payload, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	var hashCalls int
	d.hashLocalFile = func(path string) (string, error) {
		hashCalls++
		return encryption.CalculateSHA512(path)
	}

	job := &CompletedJob{ID: jobID, Name: "job"}
	for poll := 1; poll <= 2; poll++ {
		if outcome := runDownloadJob(t, d, job, 20*time.Second); outcome != OutcomeDownloaded {
			t.Fatalf("poll %d outcome = %q, want %q: the verified file was not adopted", poll, outcome, OutcomeDownloaded)
		}
	}

	if hashCalls != 1 {
		t.Errorf("the file was hashed %d times over two polls, want once", hashCalls)
	}
}

// A file whose bytes change after it was verified has to be checked again: the
// cache is a shortcut past the hash, not a substitute for the file.
func TestDownloadJob_RehashesAFileThatChangedAfterVerification(t *testing.T) {
	const jobID = "checksum3"
	dir := t.TempDir()

	payload := []byte("hello")
	files := []models.JobFile{{
		ID:            "f1",
		Name:          "out1.txt",
		DecryptedSize: int64(len(payload)),
		FileChecksums: sha512Of(t, payload),
	}}
	d := newPlatform(t, &fakeJob{id: jobID, files: files}).daemon(dir, EligibilityConfig{})

	outDir := ComputeOutputDir(dir, jobID, "job", false)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	localPath := filepath.Join(outDir, "out1.txt")
	if err := os.WriteFile(localPath, payload, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	job := &CompletedJob{ID: jobID, Name: "job"}
	if outcome := runDownloadJob(t, d, job, 20*time.Second); outcome != OutcomeDownloaded {
		t.Fatalf("first outcome = %q, want %q", outcome, OutcomeDownloaded)
	}

	// Same length, different bytes, and a modification time the cache can see.
	if err := os.WriteFile(localPath, []byte("world"), 0o644); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if err := os.Chtimes(localPath, time.Now().Add(time.Hour), time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	if outcome := runDownloadJob(t, d, job, 60*time.Second); outcome != OutcomePartialFailure {
		t.Errorf("second outcome = %q, want %q: the cached verification outlived the file it described",
			outcome, OutcomePartialFailure)
	}
}

// A dispatch the batch's cancellation cuts short never queues the rest of the
// job's files, so the job must not be recorded or tagged as downloaded: not when
// every file it had reached was already on disk, not when the files it had
// queued finished before the cancel, and not when the cancel came between
// handing the last file over and its registration, which then never happens,
// even when it was the only one. A user's cancel is a failed attempt that says
// so; a stop is not counted.
func TestDownloadJob_CutShortDispatchIsNotADownload(t *testing.T) {
	const jobID = "cutshort"
	payload := []byte("abc")
	present := models.JobFile{ID: "p", Name: "present.txt", DecryptedSize: 3, FileChecksums: sha512Of(t, payload)}
	queued := models.JobFile{ID: "a", Name: "a.txt", DecryptedSize: 1} // finishes before the cancel
	missing := models.JobFile{ID: "b", Name: "b.txt", DecryptedSize: 1}

	for _, tc := range []struct {
		name  string
		files []models.JobFile
		stop  bool // the daemon stops, where otherwise the user cancels the batch
	}{
		{"nothing queued yet", []models.JobFile{present, missing}, false},
		{"after the queued file finished", []models.JobFile{queued, present, missing}, false},
		{"the daemon stops", []models.JobFile{present, missing}, true},
		{"after the last file was handed over", []models.JobFile{queued, missing}, false},
		{"after the only file was handed over", []models.JobFile{missing}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPlatform(t, &fakeJob{id: jobID, files: tc.files})
			inFlight := make(chan struct{})
			var once sync.Once
			p.onFetch = func() { once.Do(func() { close(inFlight) }) } // a.txt's download, running until the cancel
			dir := t.TempDir()
			d := p.daemon(dir, EligibilityConfig{LookbackDays: 7})
			outDir := ComputeOutputDir(dir, jobID, "job", false)
			if err := os.MkdirAll(outDir, 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			if err := os.WriteFile(filepath.Join(outDir, present.Name), payload, 0o644); err != nil {
				t.Fatalf("write: %v", err)
			}

			ctx, stopDaemon := context.WithCancel(context.Background())
			defer stopDaemon()
			cancel := func() {
				if tc.files[0].ID == queued.ID {
					<-inFlight
					d.ts.GetQueue().Complete(d.ts.GetQueue().GetTasks()[0].ID) // stands in for a.txt finishing
				}
				id := d.ts.GetQueue().GetAllBatchStats()[0].BatchID
				switch {
				case tc.stop:
					stopDaemon()
				case tc.files[0].ID == missing.ID:
					// No task registers. The queue's cancel alone is the moment a wait
					// finds the batch gone, before CancelBatch adds its row for it.
					_ = d.ts.GetQueue().CancelBatch(id)
				default:
					_ = d.ts.CancelBatch(id)
				}
			}
			// The cancel comes while the dispatcher checks present.txt, or else
			// once b.txt is handed over, and registration then never reads it.
			d.hashLocalFile = func(path string) (string, error) { cancel(); return encryption.CalculateSHA512(path) }
			start := startDownloadBatch
			t.Cleanup(func() { startDownloadBatch = start })
			startDownloadBatch = func(ts *services.TransferService, ctx context.Context, handed <-chan services.TransferRequest, batchID, label, source string, cancelFn context.CancelFunc) error {
				read := make(chan services.TransferRequest)
				go func() {
					defer close(read)
					for req := range handed {
						if req.Name == missing.Name {
							cancel()
							continue
						}
						read <- req
					}
				}()
				return start(ts, ctx, read, batchID, label, source, cancelFn)
			}

			outcome := d.downloadJob(ctx, &CompletedJob{ID: jobID, Name: "job"}, d.cfg.DownloadDir)
			entry := d.state.Downloaded[jobID]
			if tagged := p.puts(config.DownloadedTag); outcome == OutcomeDownloaded || tagged != 0 || entry != nil && (entry.Error == "" || entry.PendingTagApply) {
				t.Fatalf("a cut-short dispatch was taken for a download: outcome %s, state %+v, done tag put on %d times",
					outcome, entry, tagged)
			}
			if tc.stop && entry != nil {
				t.Errorf("a stop that cut the dispatch short was counted as a failed attempt: %+v", entry)
			}
			if !tc.stop && (entry == nil || !strings.HasPrefix(entry.Error, "cancelled before all")) {
				t.Errorf("recorded %+v, want an error saying the batch was cancelled before all files were queued", entry)
			}
		})
	}
}

// A file whose folder cannot be made, whose name or path is refused, or where a
// link stands is neither verified nor downloaded, so its job is not downloaded,
// however many of its other files are on disk: the attempt fails, and no tag
// goes on. The failure leads with why, and counts every file of the job, the
// file left out included. A link of the right size used to count as the file.
func TestDownloadJob_AFileItCannotPlaceIsNotADownload(t *testing.T) {
	payload := []byte("abc")
	present := models.JobFile{ID: "p", Name: "present.txt", DecryptedSize: 3, FileChecksums: sha512Of(t, payload)}
	refused := models.JobFile{ID: "r", Name: "../escape.txt", DecryptedSize: 1}
	victim := filepath.Join(t.TempDir(), "victim.txt")
	writeFile(t, victim, string(payload))
	for _, tc := range []struct {
		jobID string
		files []models.JobFile
		want  string // how the failure begins; nothing is appended to it
	}{
		{"nofolder", []models.JobFile{present, {ID: "y", Name: "y.txt", RelativePath: "sub/y.txt", DecryptedSize: 1}}, "1 of 2 files could not be downloaded: mkdir "},
		{"refused", []models.JobFile{present, refused}, "1 of 2 files could not be downloaded: filename cannot contain path separators: \"../escape.txt\""},
		{"refused-alone", []models.JobFile{refused}, "1 of 1 file could not be downloaded: filename cannot contain path separators: \"../escape.txt\""},
		{"badpath", []models.JobFile{present, {ID: "y", Name: "y.txt", RelativePath: "run\t1/y.txt", DecryptedSize: 1}},
			`1 of 2 files could not be downloaded: invalid path from API for file y: in "run\t1/y.txt": filename cannot contain a control character: "run\t1"`},
		{"link", []models.JobFile{present, {ID: "l", Name: "linked.txt", DecryptedSize: 3}}, "1 of 2 files could not be downloaded: refusing to download to "},
	} {
		p := newPlatform(t, &fakeJob{id: tc.jobID, files: tc.files})
		dir := t.TempDir()
		d := p.daemon(dir, EligibilityConfig{LookbackDays: 7})
		outDir := ComputeOutputDir(dir, tc.jobID, "job", false)
		writeFile(t, filepath.Join(outDir, "present.txt"), string(payload))
		writeFile(t, filepath.Join(outDir, "sub"), "") // a file where y.txt's folder belongs
		if err := os.Symlink(victim, filepath.Join(outDir, "linked.txt")); err != nil {
			t.Skipf("cannot make a symbolic link here: %v", err)
		}

		outcome := runDownloadJob(t, d, &CompletedJob{ID: tc.jobID, Name: "job"}, 20*time.Second)
		if entry, tagged := d.state.Downloaded[tc.jobID], p.puts(config.DownloadedTag); outcome != OutcomePartialFailure || tagged != 0 || d.state.AttemptCount(tc.jobID) != 1 ||
			entry.PendingTagApply || !strings.HasPrefix(entry.Error, tc.want) || strings.Contains(entry.Error, ";") {
			t.Errorf("%s: outcome %s, state %+v, done tag put on %d times: want one failed attempt recorded as %q", tc.jobID, outcome, entry, tagged, tc.want)
		}
		if info, err := os.Lstat(filepath.Join(outDir, "linked.txt")); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s: the link was not left in place: %v", tc.jobID, err)
		}
	}
	if got, _ := os.ReadFile(victim); string(got) != string(payload) {
		t.Errorf("the link's target now holds %q", got)
	}
}

// Files of one name in a job are told apart by their IDs, the same at every
// attempt: a file an attempt saved is found again, checked against its own
// checksum and not fetched again. The file an earlier version left under the
// plain name is counted for neither, though it holds one of them, and stays.
func TestDownloadJob_FindsRenamedFilesAgain(t *testing.T) {
	const jobID = "samename"
	files := []models.JobFile{
		{ID: "f1", Name: "out.dat", DecryptedSize: 5, FileChecksums: sha512Of(t, []byte("first"))},
		{ID: "f2", Name: "out.dat", DecryptedSize: 6, FileChecksums: sha512Of(t, []byte("second"))},
	}
	dir := t.TempDir()
	p := newPlatform(t, &fakeJob{id: jobID, files: files})
	d := p.daemon(dir, EligibilityConfig{})
	outDir := ComputeOutputDir(dir, jobID, "job", false)
	writeFile(t, filepath.Join(outDir, "out.dat"), "second")
	writeFile(t, filepath.Join(outDir, "out_f1.dat"), "first")

	// The fake platform's downloads fail, so the test saves the second file.
	job := &CompletedJob{ID: jobID, Name: "job"}
	if outcome := runDownloadJob(t, d, job, 60*time.Second); outcome != OutcomePartialFailure {
		t.Fatalf("outcome = %q with one of two files there, want %q", outcome, OutcomePartialFailure)
	}
	p.mu.Lock()
	first, second := p.fetches[storagePath("f1")], p.fetches[storagePath("f2")]
	clear(p.fetches)
	p.mu.Unlock()
	if first != 0 || second == 0 {
		t.Errorf("asked %d times for the file already there and %d times for the other, want none and some", first, second)
	}

	writeFile(t, filepath.Join(outDir, "out_f2.dat"), "second")
	if outcome := runDownloadJob(t, d, job, 60*time.Second); outcome != OutcomeDownloaded {
		t.Fatalf("outcome = %q with both files there, want %q", outcome, OutcomeDownloaded)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.fetches) != 0 {
		t.Errorf("fetched %v again", p.fetches)
	}
	if got, _ := os.ReadFile(filepath.Join(outDir, "out.dat")); string(got) != "second" {
		t.Errorf("out.dat now holds %q, want it left alone", got)
	}
}
