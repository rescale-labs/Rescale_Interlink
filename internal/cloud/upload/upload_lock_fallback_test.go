package upload

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/rescale/rescale-int/internal/cloud/state"
)

// thisPIDDomain is the PID domain a lock taken here records, which is the one a
// lock must name for its PID to be tested for liveness.
func thisPIDDomain(t *testing.T) string {
	t.Helper()
	lock, err := state.AcquireUploadLock(filepath.Join(t.TempDir(), "probe.dat"))
	if err != nil {
		t.Fatalf("failed to take a lock: %v", err)
	}
	defer state.ReleaseUploadLock(lock)
	data, err := os.ReadFile(lock.LockFilePath)
	if err != nil {
		t.Fatalf("failed to read the lock: %v", err)
	}
	var record struct {
		PIDDomain string `json:"pid_domain"`
	}
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatalf("failed to decode the lock: %v", err)
	}
	return record.PIDDomain
}

// TestUploadRunsStatelessPastALockItCannotTake: a lock this upload cannot take
// leaves it to run without resume. The upload says so where the user sees it,
// names the lock and when it may be deleted, and leaves the lock as it was.
func TestUploadRunsStatelessPastALockItCannotTake(t *testing.T) {
	lockRecord := func(pid int, domain string) string {
		return fmt.Sprintf(`{"process_id":%d,"owner_token":"EXAMPLE","host":"example-host","pid_domain":%q,"acquired_at":"2026-01-02T03:04:05Z"}`, pid, domain)
	}
	for _, tc := range []struct {
		name       string
		record     string
		unreadable bool
	}{
		{name: "another machine's lock", record: lockRecord(424302, "another-machine")},
		{name: "a running process's lock", record: lockRecord(os.Getppid(), thisPIDDomain(t))},
		{name: "a lock naming no owner", record: "{}"},
		{name: "a lock that cannot be read", record: lockRecord(424303, "another-machine"), unreadable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.unreadable && (runtime.GOOS == "windows" || os.Geteuid() == 0) {
				t.Skip("file permissions do not stop this user reading the lock")
			}
			const partSize = 64
			localPath, data := writeStreamingSource(t, 3*partSize)
			lockPath := state.UploadLockPath(localPath)
			if err := os.WriteFile(lockPath, []byte(tc.record), 0600); err != nil {
				t.Fatalf("failed to plant the lock: %v", err)
			}
			if tc.unreadable {
				if err := os.Chmod(lockPath, 0); err != nil {
					t.Fatalf("failed to make the lock unreadable: %v", err)
				}
				t.Cleanup(func() { os.Chmod(lockPath, 0600) })
			}

			var said bytes.Buffer
			backend := newFakeStreamingBackend()
			uploader := newResumableStreamingUploader(backend, partSize)
			result, err := uploadStreaming(context.Background(), uploader, UploadParams{LocalPath: localPath, OutputWriter: &said}, int64(len(data)))
			if err != nil {
				t.Fatalf("the upload failed: %v", err)
			}
			if want := uninterruptedCiphertext(t, data, result.EncryptionKey, result.IV, partSize); !bytes.Equal(backend.object(t, uploader.uploadID), want) {
				t.Error("the object differs from the one an uninterrupted upload writes")
			}
			notice := said.String()
			for _, want := range []string{"without resume", lockPath, "If no other upload of streamed.dat is running, delete"} {
				if !strings.Contains(notice, want) {
					t.Errorf("the upload said %q, want it to say %q", notice, want)
				}
			}
			os.Chmod(lockPath, 0600)
			if got, err := os.ReadFile(lockPath); err != nil || string(got) != tc.record {
				t.Errorf("the lock is %q (%v), want it left as %q", got, err, tc.record)
			}
			if _, err := os.Stat(localPath + ".upload.resume"); !os.IsNotExist(err) {
				t.Errorf("the upload wrote a resume record beside a lock it does not hold: %v", err)
			}
		})
	}
}

// TestLockNoticeReachesTheLogWhenOutputIsDiscarded: a caller that discards the
// upload's output, or sets none, still gets the notice, in its log and on
// standard error, where a command shows it even when it discards the log.
func TestLockNoticeReachesTheLogWhenOutputIsDiscarded(t *testing.T) {
	for name, tt := range map[string]struct {
		out     io.Writer
		keepLog bool // the caller keeps the standard logger, so the notice goes there
	}{"output discarded": {io.Discard, true}, "no output": {nil, true}, "output and log discarded": {io.Discard, false}} {
		t.Run(name, func(t *testing.T) {
			out := tt.out
			const partSize = 64
			localPath, data := writeStreamingSource(t, 2*partSize)
			lockPath := state.UploadLockPath(localPath)
			if err := os.WriteFile(lockPath, []byte("{}"), 0600); err != nil {
				t.Fatalf("failed to plant the lock: %v", err)
			}
			var logged bytes.Buffer
			log.SetOutput(&logged)
			if !tt.keepLog {
				log.SetOutput(io.Discard)
			}
			t.Cleanup(func() { log.SetOutput(os.Stderr) })
			stderr, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
			if err != nil {
				t.Fatal(err)
			}
			defer stderr.Close()
			defer func(orig *os.File) { os.Stderr = orig }(os.Stderr)
			os.Stderr = stderr

			uploader := newResumableStreamingUploader(newFakeStreamingBackend(), partSize)
			if _, err := uploadStreaming(context.Background(), uploader, UploadParams{LocalPath: localPath, OutputWriter: out}, int64(len(data))); err != nil {
				t.Fatalf("the upload failed: %v", err)
			}
			shown, _ := os.ReadFile(stderr.Name())
			if tt.keepLog && !strings.Contains(logged.String(), "[UPLOAD] Uploading") {
				t.Errorf("the log holds %q, want the line tagged [UPLOAD]", logged.String())
			}
			where, got, other := "log", logged.String(), string(shown)
			if !tt.keepLog {
				where, got, other = "standard error", string(shown), logged.String()
			}
			for _, want := range []string{"without resume", lockPath} {
				if !strings.Contains(got, want) {
					t.Errorf("the %s holds %q, want it to say %q", where, got, want)
				}
			}
			if other != "" {
				t.Errorf("the notice was also written elsewhere: %q", other)
			}
		})
	}
}
