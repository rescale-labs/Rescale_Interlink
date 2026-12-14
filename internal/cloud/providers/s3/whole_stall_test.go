package s3

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/cloud/transfer"
)

// shortenWholeStallLimit sets the stall limit of the one request for one test.
func shortenWholeStallLimit(t *testing.T, limit time.Duration) {
	t.Helper()
	was := wholeStallLimit
	wholeStallLimit = limit
	t.Cleanup(func() { wholeStallLimit = was })
}

// A request that gets no answer, and a body that stops arriving, are given up
// on once nothing has come for the limit: the partial file goes, and the error
// is the ranges' refusal followed by the stall.
func TestRangeFallbackGivesUpOnARequestThatBringsNothing(t *testing.T) {
	const size = 2000
	for name, backend := range map[string]*s3BehindADevice{
		"no answer":         {size: size, wholeSilent: true},
		"a body that stops": {size: size, wholeStalled: true},
	} {
		t.Run(name, func(t *testing.T) {
			shortenWholeStallLimit(t, 100*time.Millisecond)
			_, client, _ := rangeFallbackProvider(t, backend, nil)
			path := filepath.Join(t.TempDir(), "results.dat.encrypted")
			refused := errors.New("the ranges were refused")

			start := time.Now()
			err := downloadWholeAfterRangeChanged(context.Background(), client, transfer.LegacyDownloadParams{RemotePath: "results.dat",
				EncryptedPath: path, ProgressCallback: func(float64) {}}, size, `"v1"`, refused)

			want := "the ranges were refused; downloading it in one request instead failed too: no data arrived for 100ms"
			if err == nil || err.Error() != want || !errors.Is(err, refused) {
				t.Errorf("error %v, want %q", err, want)
			}
			if elapsed := time.Since(start); elapsed > 5*time.Second {
				t.Errorf("gave up after %v, want soon after the limit", elapsed)
			}
			if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
				t.Errorf("the partial file was left: %v", statErr)
			}
		})
	}
}

// A request that takes longer than the limit in all, with no wait in it as
// long as the limit, is downloaded: a body that keeps arriving slowly, and an
// answer and a first byte that each come late. The waits are far below the
// limit, so a busy machine does not turn one into a stall.
func TestRangeFallbackWaitsForARequestThatKeepsMoving(t *testing.T) {
	const size = 2000
	for name, backend := range map[string]*s3BehindADevice{
		"a slow body":                  {size: size, wholeSlow: 60 * time.Millisecond},
		"a late answer, then its body": {size: size, wholeLate: 600 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			shortenWholeStallLimit(t, time.Second)
			_, client, _ := rangeFallbackProvider(t, backend, nil)
			path := filepath.Join(t.TempDir(), "results.dat.encrypted")

			start := time.Now()
			err := downloadWholeAfterRangeChanged(context.Background(), client, transfer.LegacyDownloadParams{RemotePath: "results.dat",
				EncryptedPath: path, ProgressCallback: func(float64) {}}, size, `"v1"`, errors.New("the ranges were refused"))

			if err != nil || !isTestObject(t, path, size) {
				t.Errorf("error %v, want the object", err)
			}
			if time.Since(start) <= wholeStallLimit {
				t.Error("the request took no longer than the limit, so this shows nothing")
			}
		})
	}
}
