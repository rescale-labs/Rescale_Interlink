package reporting

import (
	"strings"
	"testing"
)

// An escaped line break in a JSON log entry starts a line, as a real one does in
// plain text. A credential on it is redacted, and prose stays as it is.
func TestRedactSecretsStartsALineAtAnEscapedBreak(t *testing.T) {
	for _, entry := range []string{
		`{"level":"error","error":"the proxy answered:\nBearer abc123def456\nfor this request"}`,
		`{"level":"error","error":"the proxy answered:\r\ntoken abc123def456\r\n"}`,
		`{"level":"error","error":"first line\n\tBearer abc123def456"}`,
		`{"level":"error","error":"the proxy answered:\nBearer one\nToken abc123def456\nBearer abc123def456"}`,
	} {
		if got := RedactSecrets(entry); strings.Contains(got, "abc123def456") {
			t.Errorf("%s\nbecame\n%s\nwant the credential gone", entry, got)
		}
	}
	// Prose after such a break stays.
	for _, entry := range []string{
		`{"error":"could not start:\nToken file could not be read"}`,
		`{"error":"line one\nbearer of bad news, line two"}`,
	} {
		if got := RedactSecrets(entry); got != entry {
			t.Errorf("%s\nbecame\n%s\nwant it unchanged", entry, got)
		}
	}
}
