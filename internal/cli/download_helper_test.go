package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"

	azruntime "github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/aws/aws-sdk-go-v2/aws"
	awscreds "github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cloud/download"
	s3provider "github.com/rescale/rescale-int/internal/cloud/providers/s3"
	"github.com/rescale/rescale-int/internal/cloud/providers/testsupport"
	cloudtransfer "github.com/rescale/rescale-int/internal/cloud/transfer"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/models"
	"github.com/rescale/rescale-int/internal/reporting"
	"github.com/rescale/rescale-int/internal/resources"
	"github.com/rescale/rescale-int/internal/validation"
)

// --- formatDownloadError tests ---

func TestFormatDownloadError(t *testing.T) {
	// A deep chain the user must not be shown verbatim.
	connRefused := fmt.Errorf("file download orchestration: %w",
		fmt.Errorf("Azure client creation error: %w",
			fmt.Errorf("failed to get credentials: %w",
				fmt.Errorf("HTTP request failed: %w", errors.New("connection refused")))))

	// The 403 chain a shared job produces when the caller lacks access.
	forbidden := fmt.Errorf("abc123 download failed: %w",
		fmt.Errorf("failed to get Azure credentials for file abc123: %w",
			fmt.Errorf("get storage credentials failed: status 403: %w", errors.New("Forbidden"))))

	// The chain produced by a credential payload we cannot unmarshal.
	badPayload := fmt.Errorf("abc123 download failed: %w",
		fmt.Errorf("failed to get Azure credentials for file abc123: %w",
			fmt.Errorf("failed to parse Azure credentials: %w",
				errors.New(`json: cannot unmarshal object into Go struct field AzureCredentials.paths of type string`))))

	// A body that ends early, and a local file that cannot be opened.
	brokenOff := cloudtransfer.WriteBodyWithProgress(io.MultiReader(strings.NewReader("abc"), iotest.ErrReader(io.ErrUnexpectedEOF)),
		filepath.Join(t.TempDir(), "out.dat"), nil, 0)
	noFolder := filepath.Join(t.TempDir(), "gone", "out.dat")
	_, openErr := os.Create(noFolder)

	tests := []struct {
		name        string
		fileName    string
		fileID      string
		jobID       string
		noJobID     bool // exercise the empty-job-ID path instead of defaulting
		storageType string
		err         error
		wantPresent []string
		wantAbsent  []string
	}{
		{
			name: "collapses the chain to the root cause",
			err:  connRefused,
			// Intermediate wrapper messages are noise to the user.
			wantPresent: []string{"connection refused"},
			wantAbsent:  []string{"orchestration"},
		},
		{
			name:        "includes file, job and storage context",
			fileName:    "output.dat",
			fileID:      "fileXYZ",
			jobID:       "jobABC",
			err:         errors.New("timeout"),
			wantPresent: []string{"output.dat", "fileXYZ", "jobABC", "AzureStorage"},
		},
		{
			name:        "omits job context when the job ID is empty",
			fileName:    "output.dat",
			fileID:      "fileXYZ",
			noJobID:     true,
			storageType: "S3Storage",
			err:         errors.New("timeout"),
			wantPresent: []string{"file fileXYZ", "verify you have access to this file"},
			wantAbsent:  []string{"job "},
		},
		{
			name:        "sanitizes Go internals out of a credential parse failure",
			err:         fmt.Errorf("failed to parse Azure credentials: %w", errors.New(`json: cannot unmarshal object into Go struct field AzureCredentials.paths of type string`)),
			wantPresent: []string{"unexpected credential response format"},
			wantAbsent:  []string{"Go struct field"},
		},
		{
			name:        "sanitizes the full malformed-payload chain",
			err:         badPayload,
			wantPresent: []string{"unexpected credential response format"},
			wantAbsent:  []string{"Go struct field", "json:"},
		},
		{
			name:        "includes actionable guidance",
			err:         errors.New("something failed"),
			wantPresent: []string{"--debug", "verify you have access"},
		},
		{
			name:        "403 classifies as credential fetching and keeps the root cause",
			err:         forbidden,
			wantPresent: []string{"fetching storage credentials", "Forbidden", "--debug"},
			wantAbsent:  []string{"Go struct field"},
		},
		{
			name:        "says how much of the file arrived",
			err:         fmt.Errorf("S3Storage download failed: %w", fmt.Errorf("operation failed after 10 attempts: %w", brokenOff)),
			wantPresent: []string{"Cause: the download broke off after 3 bytes: unexpected EOF\n"},
			wantAbsent:  []string{"attempts"},
		},
		{
			name:        "names the local file the system refused",
			err:         fmt.Errorf("S3Storage download failed: %w", fmt.Errorf("failed to create file: %w", openErr)),
			wantPresent: []string{"Step: downloading from storage\n  Cause: open " + noFolder + ": "},
		},
		{
			name: "says where a file that failed its check was put",
			err: fmt.Errorf("checksum verification failed for %s: %w\n\n%s\n\nTo download despite checksum mismatch, use --skip-checksum flag (not recommended)",
				"/dl/out.dat", errors.New("checksum mismatch: expected SHA-512=aa, got bb"), "The corrupt file was moved to /dl/out.dat.corrupt"),
			wantPresent: []string{"Step: verifying checksum\n  Cause: checksum mismatch: expected SHA-512=aa, got bb\n" +
				"  The corrupt file was moved to /dl/out.dat.corrupt\n  To download despite checksum mismatch, use --skip-checksum flag (not recommended)\n  Try: "},
		},
		{
			name: "redacts and sanitizes what a later step added",
			err: fmt.Errorf("%w; %v", fmt.Errorf("%w; then https://example.invalid/b?sig=FAKESIG failed too", errors.New("refused")),
				errors.New("json: cannot unmarshal")),
			wantPresent: []string{"Cause: refused\n  Unexpected credential response format\n  Then https://example.invalid/b?sig=REDACTED failed too\n"},
			wantAbsent:  []string{"FAKESIG", "json"},
		},

		// Step classification: the phrase the user sees for where it broke.
		{name: "step: credentials", err: errors.New("failed to get Azure credentials for file abc123: Forbidden"), wantPresent: []string{"fetching storage credentials"}},
		{name: "step: the retry's refusal, no storage answer", err: errors.New("refused after 10 attempts with fresh credentials: Forbidden"), wantPresent: []string{"fetching storage credentials"}},
		{name: "step: download", err: errors.New("file size mismatch"), wantPresent: []string{"downloading from storage"}},
		{name: "step: checksum", err: errors.New("checksum verification failed"), wantPresent: []string{"verifying checksum"}},
		{name: "step: client creation", err: errors.New("failed to create Azure client: invalid SAS"), wantPresent: []string{"creating storage client"}},
		{name: "step: generic", err: errors.New("something unexpected"), wantPresent: []string{"downloading"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fileName, fileID, jobID := tt.fileName, tt.fileID, tt.jobID
			if fileName == "" {
				fileName = "results.dat"
			}
			if fileID == "" {
				fileID = "abc123"
			}
			if jobID == "" && !tt.noJobID {
				jobID = "BcDeFg"
			}
			storageType := tt.storageType
			if storageType == "" {
				storageType = "AzureStorage"
			}

			errMsg := formatDownloadError(fileName, fileID, jobID, storageType, tt.err).Error()

			for _, want := range tt.wantPresent {
				if !strings.Contains(errMsg, want) {
					t.Errorf("error should contain %q, got %q", want, errMsg)
				}
			}
			for _, absent := range tt.wantAbsent {
				if strings.Contains(errMsg, absent) {
					t.Errorf("error should not contain %q, got %q", absent, errMsg)
				}
			}
		})
	}
}

// Placeholders shaped like S3's IDs: a request ID is 16 upper-case letters and
// digits, a host ID about 76 base64 characters.
const (
	s3RequestID = "EXAMPLEREQUESTID"
	s3HostID    = "EXAMPLEhostIDexampleHOSTidEXAMPLEhostIDexampleHOSTidEXAMPLEhostIDexample+/0="
)

// s3Error is the error the S3 SDK returns from op (HeadObject, or a ranged
// GetObject) when whatever listens at S3's address handles the request with
// answer, from a client built with options.
func s3Error(t *testing.T, op string, answer http.HandlerFunc, options ...func(*s3.Options)) error {
	t.Helper()
	server := httptest.NewServer(answer)
	defer server.Close()
	client := s3.New(s3.Options{Region: "us-east-1", BaseEndpoint: aws.String(server.URL), UsePathStyle: true,
		Credentials: aws.AnonymousCredentials{}, Retryer: aws.NopRetryer{}}, options...)
	bucket, key := aws.String("example-bucket"), aws.String("results.dat")
	var err error
	if op == "HeadObject" {
		_, err = client.HeadObject(context.Background(), &s3.HeadObjectInput{Bucket: bucket, Key: key})
	} else {
		_, err = client.GetObject(context.Background(), &s3.GetObjectInput{Bucket: bucket, Key: key, Range: aws.String("bytes=0-33554431")})
	}
	if err == nil {
		t.Fatalf("%s succeeded against an error answer", op)
	}
	return err
}

// s3Answer answers as S3 does: its IDs in headers, and an XML body with code
// and message, which net/http leaves out of a HEAD's answer as S3 does.
func s3Answer(status int, code, message string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("x-amz-request-id", s3RequestID)
		w.Header().Set("x-amz-id-2", s3HostID)
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, "<Error><Code>%s</Code><Message>%s</Message><RequestId>%s</RequestId><HostId>%s</HostId></Error>",
			code, message, s3RequestID, s3HostID)
	}
}

// A storage service's answer is the step and the cause, whatever the transfer
// wrapped around it, and is offered a report as the SDK's own text is: S3's
// 403s are, but for a HEAD's, and Azure's are not. A request nothing answered
// keeps its root cause. A rejected signature says what changed on the way when
// the S3 client knows.
func TestFormatDownloadErrorStorageResponse(t *testing.T) {
	const signature = "The request signature we calculated does not match the signature you provided. Check your key and signing method."
	const proxy = ". The storage service rejected the request's signature. If this keeps happening, a proxy or security software that " +
		"inspects HTTPS traffic may be changing the request on the way: ask your IT team to check it."
	const access = ", or verify you have access to this job"
	const refused = "refused after 10 attempts with fresh credentials" // the retry's name for every 403
	s3IDs := " (request ID " + s3RequestID + ", host ID " + s3HostID + ")"
	stripRange := func(o *s3.Options) { // a signed request, and a proxy that removes its Range header
		o.Credentials = awscreds.NewStaticCredentialsProvider("EXAMPLEACCESSKEYID", "EXAMPLESECRETKEY", "EXAMPLESESSIONTOKEN0123456789")
		o.HTTPClient = &http.Client{Transport: testsupport.Changing(http.DefaultTransport, func(r *http.Request) { r.Header.Del("Range") })}
	}
	proxyPage := func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprint(w, "<!DOCTYPE html><html><head><meta charset=utf-8><title>Blocked</title></head><body>Blocked</body></html>")
	}
	hangUp := func(w http.ResponseWriter, _ *http.Request) {
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			conn.Close()
		}
	}
	tests := []struct {
		name, storage, retry string
		err                  error
		cause, try           string
		class                reporting.ErrorClass
		reportable           bool
	}{
		{"S3 signature rejected", "S3Storage", refused, s3Error(t, "GetObject", s3Answer(403, "SignatureDoesNotMatch", signature)),
			"S3 GetObject returned HTTP 403 SignatureDoesNotMatch: " + signature + s3IDs, proxy, reporting.ClassInternal, true},
		{"S3 signature rejected, Range removed on the way", "S3Storage", refused,
			s3Error(t, "GetObject", testsupport.S3SignatureMismatch(nil), stripRange, s3provider.DiagnoseSignatureMismatch),
			"S3 GetObject returned HTTP 403 SignatureDoesNotMatch: " + signature +
				"\n  Changed on the way: S3 received the range header empty (sent: bytes=0-33554431)",
			proxy, reporting.ClassInternal, true},
		{"S3 signature rejected, and the one request without Range too", "S3Storage", refused,
			fmt.Errorf("%w; downloading it in one request instead failed too: %v",
				s3Error(t, "GetObject", testsupport.S3SignatureMismatch(nil), stripRange, s3provider.DiagnoseSignatureMismatch),
				"failed to get object: https response error StatusCode: 403, RequestID: "+s3RequestID),
			"S3 GetObject returned HTTP 403 SignatureDoesNotMatch: " + signature +
				"\n  Changed on the way: S3 received the range header empty (sent: bytes=0-33554431)" +
				"\n  Downloading it in one request instead failed too: failed to get object: https response error StatusCode: 403, RequestID: " + s3RequestID,
			proxy, reporting.ClassInternal, true},
		{"S3 access denied", "S3Storage", refused, s3Error(t, "GetObject", s3Answer(403, "AccessDenied", "Access Denied")),
			"S3 GetObject returned HTTP 403 AccessDenied: Access Denied" + s3IDs, access, reporting.ClassInternal, true},
		{"S3 HEAD refused", "S3Storage", refused, s3Error(t, "HeadObject", s3Answer(403, "AccessDenied", "Access Denied")),
			"S3 HeadObject returned HTTP 403 Forbidden: Forbidden" + s3IDs, access, reporting.ClassAuth, false},
		{"S3 HEAD found nothing", "S3Storage", "", s3Error(t, "HeadObject", s3Answer(404, "NoSuchKey", "The specified key does not exist.")),
			"S3 HeadObject returned HTTP 404 NotFound" + s3IDs, access, reporting.ClassInternal, true},
		{"a proxy's page in S3's place", "S3Storage", refused, s3Error(t, "GetObject", proxyPage),
			"S3 GetObject got HTTP 403 with a response S3 did not write (XML syntax error on line 1: unquoted or missing attribute value in element)",
			access, reporting.ClassInternal, true},
		{"S3 never answered", "S3Storage", "operation failed after 10 attempts", s3Error(t, "GetObject", hangUp),
			"EOF", access, reporting.ClassInternal, true},
		{"Azure authentication failed", "AzureStorage", refused, azruntime.NewResponseError(&http.Response{StatusCode: 403, Body: http.NoBody,
			Header: http.Header{"X-Ms-Error-Code": {"AuthenticationFailed"}, "X-Ms-Request-Id": {"12345678-90ab-4cde-8f01-23456789abcd"}}}),
			"Azure Storage returned HTTP 403: AuthenticationFailed (request ID 12345678-90ab-4cde-8f01-23456789abcd)",
			access, reporting.ClassAuth, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.err
			if tt.retry != "" { // a 404 is not retried
				err = fmt.Errorf("%s: %w", tt.retry, err)
			}
			err = fmt.Errorf("%s download failed: download failed: failed to download chunk at offset 0: %w", tt.storage, err)
			got := formatDownloadError("results.dat", "abc123", "BcDeFg", tt.storage, err)
			want := `download failed for "results.dat" (file abc123, job BcDeFg, storage: ` + tt.storage +
				")\n  Step: downloading from storage\n  Cause: " + tt.cause + "\n  Try: rerun with --debug for details" + tt.try
			if got.Error() != want {
				t.Errorf("got\n%s\nwant\n%s", got, want)
			}
			class := reporting.Classify(got, reporting.CategoryTransfer, "").ErrorClass
			if reportable := reporting.IsReportable(got, reporting.CategoryTransfer); class != tt.class || reportable != tt.reportable {
				t.Errorf("classed %s, reportable %v; want %s, %v", class, reportable, tt.class, tt.reportable)
			}
		})
	}
}

// files download names each file it leaves in place, in the words jobs
// download uses.
func TestDownloadsNameEachSkippedFile(t *testing.T) {
	const size = 4
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"file123","name":"results.dat","decryptedSize":%d}`, size)
	}))
	defer server.Close()
	client := api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"})
	origClient, origList, origDownload := getAPIClientFn, listJobFilesFn, downloadFileFn
	t.Cleanup(func() { getAPIClientFn, listJobFilesFn, downloadFileFn = origClient, origList, origDownload })
	getAPIClientFn = func() (*api.Client, error) { return client, nil }
	listJobFilesFn = func(context.Context, *api.Client, string) ([]models.JobFile, error) {
		return []models.JobFile{{ID: "file123", Name: "results.dat", DecryptedSize: size}}, nil
	}
	kept := func(context.Context, download.DownloadParams) error {
		t.Error("a complete file on disk was downloaded again")
		return nil
	}

	for name, run := range map[string]func(out string) error{
		"files download": func(out string) (err error) {
			downloadFileFn = kept
			captureStdout(t, func() {
				err = executeFileDownload(context.Background(), []string{"file123"}, out, 1, false, true, false, false, client, GetLogger())
			})
			return err
		},
		"jobs download": func(out string) error {
			_, err := runWithCancel(t, newJobsDownloadCmd(), kept, "--job-id", "job123", "--outdir", out, "--skip")
			return err
		},
	} {
		out := t.TempDir()
		if err := os.WriteFile(filepath.Join(out, "results.dat"), make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
		var err error
		said := captureStderr(t, func() { err = run(out) })
		if err != nil || !strings.Contains(said, "⊘ Skipping existing file: results.dat\n") {
			t.Errorf("%s --skip returned %v after writing\n%s\nwant the file named as skipped", name, err, said)
		}
	}
}

// --- server-supplied filename validation ---

// TestFilterValidJobFiles covers the guard on the Name fallback used to build
// local paths in executeJobDownload.
func TestFilterValidJobFiles(t *testing.T) {
	const name = "invalid filename from API for file file123"
	tests := []struct {
		name, id, fileName string
		refusal            string // how the refusal reads; "" keeps the file
	}{
		{"plain name", "file123", "results.dat", ""},
		{"unix traversal", "file123", "../../etc/passwd", name},
		{"an ID that is not one", "x/../../../../tmp/escaped", "results.dat", "invalid file ID from API for results.dat"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kept, errs := filterValidJobFiles([]models.JobFile{{ID: tt.id, Name: tt.fileName}})
			if tt.refusal == "" {
				if len(kept) != 1 || len(errs) != 0 {
					t.Fatalf("kept %d files with %d errors, want 1 file and no errors", len(kept), len(errs))
				}
				return
			}
			if len(kept) != 0 || len(errs) != 1 || !strings.Contains(errs[0].Error(), tt.refusal) {
				t.Errorf("kept %d files with errors %v, want it refused: %s", len(kept), errs, tt.refusal)
			}
		})
	}
}

// TestDownloadFolderRecursive_SkipExistingSizeGate is the wiring test for the
// folder download's skip-existing gate: a file whose size matches the scan
// stands, and one whose size does not is replaced, because a wrong-size file is
// a partial or corrupt leftover rather than a download already in hand.
//
// Driven with --merge rather than --skip because --skip stops at the root folder
// conflict — an output folder that already exists ends the whole download before
// any file is looked at — so --merge (and a per-file Skip answer at the prompt)
// is how this branch is reached.
func TestDownloadFolderRecursive_SkipExistingSizeGate(t *testing.T) {
	const expectedSize = 1024

	tests := []struct {
		name            string
		onDisk          int
		wantDownloads   int32
		wantSkipped     int
		wantDownloadedN int
	}{
		{"wrong-size leftover is replaced", 9, 1, 0, 1},
		{"matching size is skipped", expectedSize, 0, 1, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			orig := downloadFileFn
			t.Cleanup(func() { downloadFileFn = orig })

			var downloads int32
			downloadFileFn = func(_ context.Context, params download.DownloadParams) error {
				atomic.AddInt32(&downloads, 1)
				return os.WriteFile(params.LocalPath, make([]byte, expectedSize), 0o644)
			}

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w,
					`{"results":[{"type":"file","item":{"id":"file123","name":"results.dat","decryptedSize":%d}}]}`,
					expectedSize)
			}))
			defer server.Close()
			client := api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"})

			// The download nests under outputDir/folderName, and that directory
			// already existing is what sends --merge into the per-file branch.
			outDir := t.TempDir()
			rootDir := filepath.Join(outDir, "myfolder")
			if err := os.MkdirAll(rootDir, 0o755); err != nil {
				t.Fatalf("create root folder: %v", err)
			}
			target := filepath.Join(rootDir, "results.dat")
			if err := os.WriteFile(target, make([]byte, tt.onDisk), 0o644); err != nil {
				t.Fatalf("seed existing file: %v", err)
			}

			result, err := DownloadFolderRecursive(context.Background(), "folder123", "myfolder", outDir,
				false, false, true, true, 1, true, false, client, GetLogger(),
				resources.NewManager(resources.Config{AutoScale: true, MaxThreads: 4}))
			if err != nil {
				t.Fatalf("DownloadFolderRecursive: %v", err)
			}

			if got := atomic.LoadInt32(&downloads); got != tt.wantDownloads {
				t.Errorf("downloadFileFn called %d times, want %d", got, tt.wantDownloads)
			}
			if result.FilesSkipped != tt.wantSkipped {
				t.Errorf("FilesSkipped = %d, want %d", result.FilesSkipped, tt.wantSkipped)
			}
			if result.FilesDownloaded != tt.wantDownloadedN {
				t.Errorf("FilesDownloaded = %d, want %d", result.FilesDownloaded, tt.wantDownloadedN)
			}
			info, statErr := os.Stat(target)
			if statErr != nil {
				t.Fatalf("stat target: %v", statErr)
			}
			if info.Size() != expectedSize {
				t.Errorf("target is %d bytes after the run, want the complete %d", info.Size(), expectedSize)
			}
		})
	}
}

// A link or folder where a download keeps its temporary file is the user's to
// move away. The refusal stays whole, on one line, and is no fault to report.
func TestFormatDownloadErrorKeepsARefusedPathWhole(t *testing.T) {
	link := filepath.Join(t.TempDir(), "out.dat.encrypted")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Skip("links cannot be made here:", err)
	}
	refusal := validation.ValidateDownloadTarget(link)
	if refusal == nil {
		t.Fatal("a link at the path was not refused")
	}
	got := formatDownloadError("out.dat", "F1", "J1", "S3Storage", fmt.Errorf("S3Storage download failed: %w", refusal))
	if !errors.Is(got, validation.ErrRefusedTarget) || strings.Contains(got.Error(), "\n") || !strings.Contains(got.Error(), link) {
		t.Errorf("got %q, want the refusal of %s on one line", got, link)
	}
	if class := reporting.ClassifyErrorClass(got); class != reporting.ClassLocalFS {
		t.Errorf("classed %s, want %s: no error report", class, reporting.ClassLocalFS)
	}
}
