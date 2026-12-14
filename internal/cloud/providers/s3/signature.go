package s3

import (
	"bytes"
	"cmp"
	"context"
	"encoding/xml"
	"io"
	"log"
	"maps"
	nethttp "net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go/middleware"
)

// S3 answers a request whose signature it cannot match with 403
// SignatureDoesNotMatch in the same words whatever the cause, so the user
// cannot tell a proxy or security software that changed the request from
// anything else. The error body also holds S3's canonical request: the request
// as it arrived, with the value of each header the signature covers. Set beside
// the request as sent, it names what changed on the way.
//
// The same body holds the access key ID, the string to sign, the signature and,
// inside the canonical request, the session token. Nothing here keeps the body,
// and nothing leaves it but one of five methods, the names of query parameters
// and headers this client sent, and the values of shownHeaders.

// shownHeaders are the signed headers whose values may be shown: none of them
// can carry a credential.
var shownHeaders = map[string]bool{"range": true, "accept-encoding": true, "x-amz-checksum-mode": true,
	"content-type": true, "content-length": true, "host": true, "x-amz-date": true}

// maxErrorBody bounds what is read of a 403's body. S3's answer to a rejected
// signature is a few kilobytes; a longer body is not that answer.
const maxErrorBody = 64 << 10

// DiagnoseSignatureMismatch makes the error of a GET that S3 rejects for its
// signature say what S3 received differently from what was sent, through a
// ChangedOnTheWay method. The error's text stays the SDK's, so retries and
// error reports read it as they read any SDK error. It wraps the client's
// HTTP client rather than changing it: the transfer client is shared with
// every other S3 and Azure client built with the same proxy settings.
func DiagnoseSignatureMismatch(o *s3.Options) {
	o.HTTPClient = signatureChecker{o.HTTPClient}
	o.APIOptions = append(o.APIOptions, func(stack *middleware.Stack) error {
		return stack.Initialize.Add(middleware.InitializeMiddlewareFunc("DiagnoseSignatureMismatch", recordChanges), middleware.Before)
	})
}

type changesKey struct{}

// recordChanges gives each call its own place for signatureChecker to write
// in, so calls in flight together on one client never see each other's, and
// wraps the call's error with what its last attempt found.
func recordChanges(ctx context.Context, in middleware.InitializeInput, next middleware.InitializeHandler) (middleware.InitializeOutput, middleware.Metadata, error) {
	var changes []change
	out, metadata, err := next.HandleInitialize(context.WithValue(ctx, changesKey{}, &changes), in)
	if err != nil && changes != nil {
		err = &signatureMismatch{err, changes}
	}
	return out, metadata, err
}

// change is one way the request S3 received differs from the one sent, said
// in words, and the signed header it is in ("" for the method or the query).
type change struct{ header, said string }

// signatureMismatch is the SDK's error with what S3 received differently.
type signatureMismatch struct {
	error
	changes []change
}

func (e *signatureMismatch) Unwrap() error { return e.error }

// ChangedOnTheWay says how the request S3 received differs from the one sent.
func (e *signatureMismatch) ChangedOnTheWay() string { return said(e.changes) }

// onlyRangeChanged reports whether the range header is the one part of the
// request S3 received differently, so the same GET sent without a range
// carries nothing that was seen to change.
func (e *signatureMismatch) onlyRangeChanged() bool {
	return len(e.changes) == 1 && e.changes[0].header == "range"
}

// said is changes in words, as ChangedOnTheWay and the log give them.
func said(changes []change) string {
	words := make([]string, len(changes))
	for i, c := range changes {
		words[i] = c.said
	}
	return strings.Join(words, "; ")
}

// signatureChecker sends each request through the client underneath and, when
// S3 refuses any GET with 403 (a range of a download, and also a listing such
// as ListParts), reads what changed from its answer. Requests with any other
// method pass through untouched.
type signatureChecker struct{ s3.HTTPClient }

func (c signatureChecker) Do(req *nethttp.Request) (*nethttp.Response, error) {
	resp, err := c.HTTPClient.Do(req)
	changes, _ := req.Context().Value(changesKey{}).(*[]change)
	if changes == nil {
		return resp, err
	}
	*changes = nil // each attempt answers for itself
	if err != nil || resp.StatusCode != nethttp.StatusForbidden || req.Method != nethttp.MethodGet {
		return resp, err
	}
	// A body cut short does not parse here, and the SDK meets the same failure
	// reading the rest. It reads the answer as it came, this part first.
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(body), resp.Body), resp.Body}
	if *changes = changedOnTheWay(body, req); *changes != nil {
		log.Printf("[S3] GET signature rejected; changed on the way: %s", said(*changes))
	}
	return resp, err
}

// changedOnTheWay compares the canonical request in S3's SignatureDoesNotMatch
// answer with req as it was sent and says what differs: nil when nothing does,
// or when the answer holds no canonical request in SigV4's layout. Only that
// layout puts the session token where nothing is printed, so anything else (a
// method that is none, a path without its slash, a signed header without its
// line, a header or query parameter this client never sent) says nothing.
func changedOnTheWay(body []byte, req *nethttp.Request) []change {
	var answer struct{ Code, CanonicalRequest string }
	if xml.Unmarshal(body, &answer) != nil || answer.Code != "SignatureDoesNotMatch" {
		return nil
	}
	// The method, path and query, a line per signed header, a blank line, the
	// signed headers' names and the payload's hash.
	lines := strings.Split(strings.TrimSpace(answer.CanonicalRequest), "\n")
	n := len(lines)
	if n < 7 || lines[n-3] != "" || !strings.HasPrefix(lines[1], "/") ||
		!slices.Contains([]string{"GET", "HEAD", "PUT", "POST", "DELETE"}, lines[0]) {
		return nil
	}
	query, err := url.ParseQuery(lines[2])
	if err != nil {
		return nil
	}
	sentQuery := req.URL.Query()
	for name := range query {
		if !sentQuery.Has(name) {
			return nil
		}
	}
	received := map[string]string{}
	for _, line := range lines[3 : n-3] {
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			return nil
		}
		received[name] = squeeze(value)
	}

	var changes []change
	if lines[0] != req.Method {
		changes = append(changes, change{"", "S3 received a " + lines[0] + " request (sent: " + req.Method + ")"})
	}
	for _, name := range slices.Sorted(maps.Keys(sentQuery)) {
		if !slices.Equal(slices.Sorted(slices.Values(query[name])), slices.Sorted(slices.Values(sentQuery[name]))) {
			changes = append(changes, change{"", "S3 received a different " + name + " query parameter"})
		}
	}
	for _, name := range strings.Split(lines[n-2], ";") {
		got, ok := received[name]
		sent := squeeze(strings.Join(req.Header.Values(name), ","))
		if name == "host" {
			sent = cmp.Or(req.Host, req.URL.Host)
		} else if req.Header.Values(name) == nil {
			return nil // a header this client never sent
		}
		switch show := shownHeaders[name]; {
		case !ok:
			return nil // S3 writes a line, empty or not, for every header it lists
		case got == sent:
		case got == "" && show:
			changes = append(changes, change{name, "S3 received the " + name + " header empty (sent: " + sent + ")"})
		case show:
			changes = append(changes, change{name, "S3 received " + name + ": " + got + " (sent: " + sent + ")"})
		default:
			changes = append(changes, change{name, "S3 received a different " + name + " header"})
		}
	}
	return changes
}

// squeeze is a header value as a signature covers it, trimmed and with each
// run of spaces made one, so only a change in the value itself counts.
func squeeze(value string) string { return strings.Join(strings.Fields(value), " ") }
