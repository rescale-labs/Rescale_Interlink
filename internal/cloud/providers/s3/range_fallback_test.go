package s3

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/cloud"
	"github.com/rescale/rescale-int/internal/cloud/providers/testsupport"
	"github.com/rescale/rescale-int/internal/cloud/state"
	"github.com/rescale/rescale-int/internal/cloud/transfer"
	"github.com/rescale/rescale-int/internal/constants"
	inthttp "github.com/rescale/rescale-int/internal/http"
)

// period holds two rounds of the test object's bytes, byte(i*31 + 7), which
// repeat every 256.
var period = func() (p [512]byte) {
	for i := range p {
		p[i] = byte(i*31 + 7)
	}
	return p
}()

// pattern reads bytes off..n-1 of the test object without holding it.
type pattern struct{ off, n int64 }

func (p *pattern) Read(b []byte) (int, error) {
	if p.off >= p.n {
		return 0, io.EOF
	}
	b = b[:min(int64(len(b)), p.n-p.off)]
	for i := 0; i < len(b); {
		i += copy(b[i:], period[(p.off+int64(i))%256:][:256])
	}
	p.off += int64(len(b))
	return len(b), nil
}

// isTestObject reports whether the file at path is the n-byte test object.
func isTestObject(t *testing.T, path string, n int64) bool {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	got, want := make([]byte, 1<<20), make([]byte, 1<<20)
	object := &pattern{n: n}
	for {
		g, gErr := io.ReadFull(f, got)
		w, _ := io.ReadFull(object, want)
		if g != w || !bytes.Equal(got[:g], want[:w]) {
			return false
		}
		if gErr != nil {
			return true
		}
	}
}

// s3BehindADevice serves the test object as S3 does, and refuses a GET the way
// S3 refuses one whose signed headers did not all arrive as signed: a device on
// the way removes them or, marking what it did with X-Test-Changed, alters them.
type s3BehindADevice struct {
	size    int64
	refusal nethttp.HandlerFunc // nil: S3's SignatureDoesNotMatch with the request as it arrived

	// What a GET without a range gets: zero values are a whole, correct answer.
	wholeStatus  int
	wholeRange   string
	wholeETag    string
	wholeSize    int64
	wholeStalled bool          // half the body, then nothing until the client goes
	wholeSilent  bool          // no answer at all until the client goes
	wholeLate    time.Duration // the answer this long after the request, and the body this long after the answer
	wholeSlow    time.Duration // the body in 20 pieces, this long apart
	wholeRefused int           // that many are refused first, though they arrived as signed

	mu                      sync.Mutex
	refused, ranged, wholes int
}

func (b *s3BehindADevice) ServeHTTP(w nethttp.ResponseWriter, r *nethttp.Request) {
	w.Header().Set("ETag", `"v1"`)
	if r.Method == nethttp.MethodHead {
		w.Header().Set("Content-Length", strconv.FormatInt(b.size, 10))
		return
	}
	_, signed, _ := strings.Cut(r.Header.Get("Authorization"), "SignedHeaders=")
	signed, _, _ = strings.Cut(signed, ",")
	for _, name := range strings.Split(signed, ";") {
		if name != "host" && (r.Header.Get(name) == "" || r.Header.Get("X-Test-Changed") != "") {
			b.count(&b.refused)
			if b.refusal != nil {
				b.refusal(w, r)
			} else {
				testsupport.S3SignatureMismatch(nil)(w, r)
			}
			return
		}
	}
	if rng := r.Header.Get("Range"); rng != "" {
		b.count(&b.ranged)
		var start, end int64
		_, _ = fmt.Sscanf(rng, "bytes=%d-%d", &start, &end)
		w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, b.size))
		w.WriteHeader(nethttp.StatusPartialContent)
		_, _ = io.Copy(w, &pattern{off: start, n: end + 1})
		return
	}
	b.count(&b.wholes)
	if b.wholeSilent {
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
		return
	}
	if b.wholes <= b.wholeRefused {
		testsupport.S3SignatureMismatch(nil)(w, r)
		return
	}
	n := cmp.Or(b.wholeSize, b.size)
	w.Header().Set("Content-Length", strconv.FormatInt(n, 10))
	if b.wholeETag != "" {
		w.Header().Set("ETag", b.wholeETag)
	}
	if b.wholeRange != "" {
		w.Header().Set("Content-Range", b.wholeRange)
	}
	time.Sleep(b.wholeLate)
	w.WriteHeader(cmp.Or(b.wholeStatus, nethttp.StatusOK))
	if b.wholeLate > 0 {
		w.(nethttp.Flusher).Flush()
		time.Sleep(b.wholeLate)
	}
	if b.wholeStalled {
		_, _ = io.Copy(w, &pattern{n: n / 2})
		w.(nethttp.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
		return
	}
	body := &pattern{n: n}
	for b.wholeSlow > 0 && body.off < n {
		_, _ = io.CopyN(w, body, n/20)
		w.(nethttp.Flusher).Flush()
		time.Sleep(b.wholeSlow)
	}
	_, _ = io.Copy(w, body)
}

func (b *s3BehindADevice) count(n *int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	*n++
}

// rangeFallbackProvider is a provider on backend whose requests pass device,
// and the notices its downloads give. The ten refused attempts of a range take
// a millisecond each instead of a second.
func rangeFallbackProvider(t *testing.T, backend *s3BehindADevice, device func(*nethttp.Request)) (*Provider, *S3Client, *[]string) {
	t.Helper()
	pause := inthttp.CredentialRetryPause
	inthttp.CredentialRetryPause = time.Millisecond
	t.Cleanup(func() { inthttp.CredentialRetryPause = pause })
	server := httptest.NewTLSServer(backend)
	t.Cleanup(server.Close)
	client := newTestS3Client(t, server)
	if device != nil {
		client.httpClient.Transport = testsupport.Changing(client.httpClient.Transport, device)
	}
	var mu sync.Mutex
	var notices []string
	client.retryObserver = cloud.RetryObserver{OnRetry: func(ev cloud.RetryEvent) {
		mu.Lock()
		defer mu.Unlock()
		if ev.Message != "" {
			notices = append(notices, ev.Notice())
		}
	}}
	return &Provider{storageInfo: client.storageInfo, apiClient: client.apiClient, s3Client: client}, client, &notices
}

func stripRange(r *nethttp.Request) { r.Header.Del("Range") }

func rewriteRange(r *nethttp.Request) {
	if r.Header.Get("Range") != "" {
		r.Header.Set("Range", "bytes=0-1023")
		r.Header.Set("X-Test-Changed", "range")
	}
}

func changeEncoding(r *nethttp.Request) {
	if r.Method == nethttp.MethodGet {
		r.Header.Set("Accept-Encoding", "gzip")
		r.Header.Set("X-Test-Changed", "accept-encoding")
	}
}

const fallbackNotice = "S3 refused the ranged request because the range header was changed on the way; downloading results.dat in one request instead (ask your network team to let the Range header through unchanged)"

// A device that removes or rewrites the range header of every GET: a legacy
// object over 100 MB comes, on either ranged path, with one GET without a
// range after its ranges were refused, and says so. One of exactly 100 MB is
// fetched that way in the first place.
func TestRangeChangedOnTheWayDownloadsInOneRequest(t *testing.T) {
	tests := []struct {
		name     string
		device   func(*nethttp.Request)
		size     int64
		threads  bool
		fallback bool // ranges refused first, and the notice
	}{
		{"range removed, one thread", stripRange, constants.MultipartThreshold + 1, false, true},
		{"range removed, several threads", stripRange, constants.MultipartThreshold + 1, true, true},
		{"range rewritten, one thread", rewriteRange, constants.MultipartThreshold + 1, false, true},
		{"range rewritten, several threads", rewriteRange, constants.MultipartThreshold + 1, true, true},
		{"exactly 100 MB", stripRange, constants.MultipartThreshold, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			backend := &s3BehindADevice{size: tt.size}
			provider, _, notices := rangeFallbackProvider(t, backend, tt.device)
			path := filepath.Join(t.TempDir(), "results.dat.encrypted")
			params := transfer.LegacyDownloadParams{RemotePath: "results.dat", EncryptedPath: path, ProgressCallback: func(float64) {}}
			if tt.threads {
				params.TransferHandle = testsupport.MultiThreadedHandle(t)
			}

			if err := provider.DownloadEncryptedFile(context.Background(), params); err != nil {
				t.Fatalf("download failed: %v", err)
			}
			if !isTestObject(t, path, tt.size) {
				t.Error("the file is not the object")
			}
			refusedOK, wantNotices := backend.refused == 0, []string(nil)
			if tt.fallback {
				refusedOK, wantNotices = backend.refused >= constants.MaxRetries, []string{fallbackNotice}
			}
			if !refusedOK || backend.wholes != 1 || backend.ranged != 0 {
				t.Errorf("%d refused, %d ranges served, %d whole GETs; want refusals %v, no range, one whole GET",
					backend.refused, backend.ranged, backend.wholes, tt.fallback)
			}
			if !slices.Equal(*notices, wantNotices) {
				t.Errorf("notices %q, want %q", *notices, wantNotices)
			}
			if state.DownloadResumeStateExists(path) {
				t.Error("a resume record was left beside the file")
			}
		})
	}
}

// When anything but the range header alone is known to have changed, the
// object is not a legacy one, or S3 has already answered a range, the download
// ends as it would without the fallback: ten refused ranges and their error,
// and no GET without a range.
func TestRangeFallbackRunsOnlyWhenTheRangeAloneChanged(t *testing.T) {
	accessDenied := func(w nethttp.ResponseWriter, _ *nethttp.Request) {
		w.WriteHeader(nethttp.StatusForbidden)
		_, _ = io.WriteString(w, "<Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>")
	}
	tests := []struct {
		name          string
		device        func(*nethttp.Request)
		refusal       nethttp.HandlerFunc
		formatVersion int
		wantChanged   string
	}{
		{"another header changed", changeEncoding, nil, 0, "S3 received accept-encoding: gzip (sent: identity)"},
		{"two headers changed", func(r *nethttp.Request) { changeEncoding(r); stripRange(r) }, nil, 0,
			"S3 received accept-encoding: gzip (sent: identity); S3 received the range header empty (sent: bytes=0-33554431)"},
		{"no canonical request", stripRange, testsupport.S3SignatureMismatch(func(string) string { return "" }), 0, ""},
		{"access denied", stripRange, accessDenied, 0, ""},
		{"a streaming object read the legacy way", stripRange, nil, 2, "S3 received the range header empty (sent: bytes=0-33554431)"},
		{"a range already accepted", func(r *nethttp.Request) {
			if !strings.HasPrefix(r.Header.Get("Range"), "bytes=0-") {
				stripRange(r)
			}
		}, nil, 0, "S3 received the range header empty (sent: bytes=33554432-67108863)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			backend := &s3BehindADevice{size: constants.MultipartThreshold + 1, refusal: tt.refusal}
			provider, _, notices := rangeFallbackProvider(t, backend, tt.device)
			path := filepath.Join(t.TempDir(), "results.dat.encrypted")

			err := provider.DownloadEncryptedFile(context.Background(), transfer.LegacyDownloadParams{
				RemotePath: "results.dat", EncryptedPath: path, FormatVersion: tt.formatVersion})

			if err == nil || strings.Contains(err.Error(), "one request") {
				t.Fatalf("download returned %v, want the ranges' own refusal", err)
			}
			changed := ""
			var diagnosis interface{ ChangedOnTheWay() string }
			if errors.As(err, &diagnosis) {
				changed = diagnosis.ChangedOnTheWay()
			}
			if changed != tt.wantChanged {
				t.Errorf("changed on the way: %q, want %q", changed, tt.wantChanged)
			}
			if backend.refused != constants.MaxRetries || backend.wholes != 0 || len(*notices) != 0 {
				t.Errorf("%d refused, %d whole GETs, notices %q; want %d refused, none whole, no notice",
					backend.refused, backend.wholes, *notices, constants.MaxRetries)
			}
		})
	}
}

// Chunks completed by an earlier run are worth more than a fresh start: the
// fallback does not run and their resume record stays.
func TestRangeFallbackKeepsAnEarlierRunsChunks(t *testing.T) {
	size := int64(constants.MultipartThreshold + 1)
	backend := &s3BehindADevice{size: size}
	provider, _, _ := rangeFallbackProvider(t, backend, stripRange)
	path := filepath.Join(t.TempDir(), "results.dat.encrypted")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := state.SaveDownloadState(&state.DownloadResumeState{LocalPath: path, EncryptedPath: path, RemotePath: "results.dat",
		TotalSize: size, DownloadedBytes: constants.ChunkSize, ETag: `"v1"`, CreatedAt: now, LastUpdate: now,
		StorageType: "S3Storage", ChunkSize: constants.ChunkSize, CompletedChunks: []int64{1}}, path); err != nil {
		t.Fatal(err)
	}

	err := provider.DownloadEncryptedFile(context.Background(), transfer.LegacyDownloadParams{
		RemotePath: "results.dat", EncryptedPath: path, TransferHandle: testsupport.MultiThreadedHandle(t)})

	if err == nil || strings.Contains(err.Error(), "one request") || backend.wholes != 0 {
		t.Errorf("download returned %v after %d whole GETs, want the ranges' refusal and none", err, backend.wholes)
	}
	if resume, _ := state.LoadDownloadState(path); resume == nil || len(resume.CompletedChunks) != 1 {
		t.Errorf("resume record %+v, want the earlier run's chunk kept", resume)
	}
}

// A file where the resume record goes that cannot be read as one is left as
// it is, and the download ends with the ranges' refusal.
func TestRangeFallbackLeavesARecordItCannotRead(t *testing.T) {
	backend := &s3BehindADevice{size: constants.MultipartThreshold + 1}
	provider, _, _ := rangeFallbackProvider(t, backend, stripRange)
	path := filepath.Join(t.TempDir(), "results.dat.encrypted")
	record := path + ".download.resume"
	const content = "not a resume record"
	if err := os.WriteFile(record, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	err := provider.DownloadEncryptedFile(context.Background(), transfer.LegacyDownloadParams{RemotePath: "results.dat", EncryptedPath: path})

	var refused *signatureMismatch
	if !errors.As(err, &refused) || strings.Contains(err.Error(), "one request") || backend.wholes != 0 {
		t.Errorf("download returned %v after %d whole GETs, want the ranges' refusal and none", err, backend.wholes)
	}
	if got, readErr := os.ReadFile(record); readErr != nil || string(got) != content {
		t.Errorf("the file at the record's path holds %q (%v), want it unchanged", got, readErr)
	}
}

// S3 refuses a GET of an object for a moment after it has refused one, as it
// just refused the ranges: the one request is sent again until S3 answers it.
func TestRangeFallbackSendsARefusedRequestAgain(t *testing.T) {
	const size = 2000
	backend := &s3BehindADevice{size: size, wholeRefused: 2}
	_, client, _ := rangeFallbackProvider(t, backend, nil)
	path := filepath.Join(t.TempDir(), "results.dat.encrypted")

	err := downloadWholeAfterRangeChanged(context.Background(), client, transfer.LegacyDownloadParams{RemotePath: "results.dat",
		EncryptedPath: path, ProgressCallback: func(float64) {}}, size, `"v1"`, errors.New("the ranges were refused"))

	if err != nil || !isTestObject(t, path, size) || backend.wholes != 3 {
		t.Errorf("error %v after %d whole GETs, want the object from the third", err, backend.wholes)
	}
}

// The answer to the one request has to be all of the object the HEAD
// described. Anything else is refused, the partial file goes, and the
// error stays the ranges' refusal with its diagnosis; cancelling it is a
// cancellation.
func TestRangeFallbackRefusesAnythingButTheWholeObject(t *testing.T) {
	const size = 2000
	tests := []struct {
		name    string
		backend *s3BehindADevice
		want    string
	}{
		{"a 206", &s3BehindADevice{wholeStatus: nethttp.StatusPartialContent, wholeRange: "bytes 0-1999/2000"}, "S3 answered 206"},
		{"a 206 without a Content-Range", &s3BehindADevice{wholeStatus: nethttp.StatusPartialContent}, "S3 answered 206"},
		{"a Content-Range", &s3BehindADevice{wholeRange: "bytes 0-1999/2000"}, `Content-Range "bytes 0-1999/2000"`},
		{"too short", &s3BehindADevice{wholeSize: size - 1}, "S3 sent 1999 bytes, not the object's 2000"},
		{"too long", &s3BehindADevice{wholeSize: size + 1}, "S3 sent 2001 bytes, not the object's 2000"},
		{"another ETag", &s3BehindADevice{wholeETag: `"v2"`}, `ETag "v2", not the object's "v1"`},
		{"a server error, not retried", &s3BehindADevice{wholeStatus: nethttp.StatusServiceUnavailable}, "StatusCode: 503"},
		{"cancelled", &s3BehindADevice{wholeStalled: true}, "context canceled"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			backend := tt.backend
			backend.size = size
			_, client, notices := rangeFallbackProvider(t, backend, nil)
			if err := client.EnsureFreshCredentials(context.Background()); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "results.dat.encrypted")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			progress := func(float64) {}
			if backend.wholeStalled {
				progress = func(float64) { cancel() }
			}
			refused := fmt.Errorf("failed to download chunk at offset 0: %w", &signatureMismatch{errors.New("SignatureDoesNotMatch"),
				[]change{{"range", "S3 received the range header empty (sent: bytes=0-1999)"}}})

			err := downloadWholeAfterRangeChanged(ctx, client, transfer.LegacyDownloadParams{RemotePath: "results.dat",
				EncryptedPath: path, ProgressCallback: progress}, size, `"v1"`, refused)

			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error %v, want it to say %q", err, tt.want)
			}
			var diagnosis interface{ ChangedOnTheWay() string }
			if backend.wholeStalled != errors.Is(err, context.Canceled) || backend.wholeStalled == errors.As(err, &diagnosis) {
				t.Errorf("error %v: want the cancellation alone if cancelled, else the refusal with its diagnosis", err)
			}
			if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
				t.Errorf("the partial file was left: %v", statErr)
			}
			if backend.wholes != 1 || len(*notices) != 1 {
				t.Errorf("%d whole GETs and notices %q, want one of each", backend.wholes, *notices)
			}
		})
	}
}
