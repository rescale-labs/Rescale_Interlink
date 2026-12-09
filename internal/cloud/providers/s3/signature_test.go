package s3

import (
	"context"
	"errors"
	"fmt"
	"log"
	nethttp "net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscreds "github.com/aws/aws-sdk-go-v2/credentials"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/rescale/rescale-int/internal/cloud/providers/testsupport"
)

// A GET that S3 rejects for its signature says what a proxy changed on the
// way, from the canonical request in S3's answer, and quotes no credential:
// its body holds the access key ID, the signature and the session token. An
// answer not laid out as SigV4 lays a canonical request out says nothing, as
// a credential could then sit where a method or a name is printed.
func TestSignatureMismatchSaysWhatChangedOnTheWay(t *testing.T) {
	const keyID, secret, token = "EXAMPLEACCESSKEYID", "EXAMPLESECRETKEY", "EXAMPLESESSIONTOKEN0123456789"
	signature := regexp.MustCompile(`[0-9a-f]{64}`)
	answer := func(canonical string) func(string) string { return func(string) string { return canonical } }
	tests := []struct {
		name   string
		change func(*nethttp.Request) // on the way to S3
		edit   func(c string) string  // S3's canonical request
		want   string
	}{
		{"range removed", func(r *nethttp.Request) { r.Header.Del("Range") }, nil,
			"S3 received the range header empty (sent: bytes=0-33554431)"},
		{"range rewritten", func(r *nethttp.Request) { r.Header.Set("Range", "bytes=0-1023") }, nil,
			"S3 received range: bytes=0-1023 (sent: bytes=0-33554431)"},
		{"accept-encoding rewritten", func(r *nethttp.Request) { r.Header.Set("Accept-Encoding", "gzip") }, nil,
			"S3 received accept-encoding: gzip (sent: identity)"},
		{"x-amz-checksum-mode removed", func(r *nethttp.Request) { r.Header.Del("X-Amz-Checksum-Mode") }, nil,
			"S3 received the x-amz-checksum-mode header empty (sent: ENABLED)"},
		{"token rewritten", func(r *nethttp.Request) { r.Header.Set("X-Amz-Security-Token", "EXAMPLEOTHERTOKEN") }, nil,
			"S3 received a different x-amz-security-token header"},
		{"query rewritten", func(r *nethttp.Request) { r.URL.RawQuery = "x-id=PutObject" }, nil,
			"S3 received a different x-id query parameter"},
		{"method rewritten", func(r *nethttp.Request) { r.Method = nethttp.MethodPost }, nil,
			"S3 received a POST request (sent: GET)"},
		{"nothing changed", nil, nil, ""},
		{"no canonical request", nil, answer(""), ""},
		{"no blank line", nil, func(c string) string { return strings.Replace(c, "\n\n", "\n", 1) }, ""},
		{"a header's line missing", nil, func(c string) string { return strings.Replace(c, "x-amz-checksum-mode:ENABLED\n", "", 1) }, ""},
		{"a token for the method", nil, answer(token + "\n/results.dat\nx-id=GetObject\nhost:example\n\nhost\nUNSIGNED-PAYLOAD"), ""},
		{"no path or query", nil, answer("GET\nhost:example\nx-amz-security-token:" + token + "\nrange:\n\nhost;range\nUNSIGNED-PAYLOAD"), ""},
		{"a blank line before a token", nil, answer("GET\n/results.dat\nx-id=GetObject\nhost:example\n\n" + token + "\nUNSIGNED-PAYLOAD"), ""},
		{"a token for a header's name", nil, answer("GET\n/results.dat\nx-id=GetObject\nhost:example\n" + token + ":example\n\nhost;" + token + "\nUNSIGNED-PAYLOAD"), ""},
		{"a token for the query", nil, answer("GET\n/results.dat\n" + token + "\nhost:example\n\nhost\nUNSIGNED-PAYLOAD"), ""},
	}
	var logged strings.Builder
	prev := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(prev) })
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logged.Reset()
			server := httptest.NewTLSServer(testsupport.S3SignatureMismatch(tt.edit))
			t.Cleanup(server.Close)
			httpClient := testsupport.RedirectingHTTPClient(server.Listener.Addr().String())
			if tt.change != nil {
				httpClient.Transport = testsupport.Changing(httpClient.Transport, tt.change)
			}
			client := newSDKClient("us-east-1", httpClient, awscreds.NewStaticCredentialsProvider(keyID, secret, token), false)

			_, err := client.GetObject(context.Background(), &awss3.GetObjectInput{Bucket: aws.String(testBucket),
				Key: aws.String("results.dat"), Range: aws.String("bytes=0-33554431")})
			if err == nil || !strings.Contains(err.Error(), "api error SignatureDoesNotMatch: The request signature we calculated") {
				t.Fatalf("GetObject returned %v, want S3's SignatureDoesNotMatch as the SDK reads it", err)
			}
			got := ""
			var changed interface{ ChangedOnTheWay() string }
			if errors.As(err, &changed) {
				got = changed.ChangedOnTheWay()
			}
			if got != tt.want {
				t.Errorf("changed on the way: %q, want %q", got, tt.want)
			}
			if lines := strings.Count(logged.String(), "changed on the way: "+tt.want+"\n"); tt.want != "" && lines != 1 {
				t.Errorf("logged %d lines for the failed attempt, want 1:\n%s", lines, logged.String())
			}
			for _, said := range []string{got, err.Error(), logged.String()} {
				if strings.Contains(said, keyID) || strings.Contains(said, secret) || strings.Contains(said, "TOKEN") || signature.MatchString(said) {
					t.Errorf("a credential came out: %q", said)
				}
			}
		})
	}
}

// Ranges in flight together on one client each say what happened to their own
// request: a proxy here strips every other range.
func TestSignatureMismatchKeepsConcurrentRangesApart(t *testing.T) {
	server := httptest.NewTLSServer(testsupport.S3SignatureMismatch(nil))
	t.Cleanup(server.Close)
	httpClient := testsupport.RedirectingHTTPClient(server.Listener.Addr().String())
	httpClient.Transport = testsupport.Changing(httpClient.Transport, func(r *nethttp.Request) {
		var start, end int
		if _, _ = fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); start%2 == 0 {
			r.Header.Del("Range")
		}
	})
	client := newSDKClient("us-east-1", httpClient, awscreds.NewStaticCredentialsProvider("EXAMPLEACCESSKEYID", "EXAMPLESECRETKEY", ""), false)

	var wg sync.WaitGroup
	for start := range 16 {
		wg.Go(func() {
			sent := fmt.Sprintf("bytes=%d-%d", start, start+1000)
			_, err := client.GetObject(context.Background(), &awss3.GetObjectInput{Bucket: aws.String(testBucket),
				Key: aws.String("results.dat"), Range: aws.String(sent)})
			got, want := "", ""
			var changed interface{ ChangedOnTheWay() string }
			if errors.As(err, &changed) {
				got = changed.ChangedOnTheWay()
			}
			if start%2 == 0 {
				want = "S3 received the range header empty (sent: " + sent + ")"
			}
			if got != want {
				t.Errorf("range %s: changed on the way: %q, want %q", sent, got, want)
			}
		})
	}
	wg.Wait()
}
