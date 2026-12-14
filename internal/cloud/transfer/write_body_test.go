package transfer

import (
	"io"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

// A body that breaks off is a network failure and says so, with or without a
// progress callback; it is not reported as a file that could not be written.
func TestWriteBodySaysTheDownloadBrokeOff(t *testing.T) {
	for _, progress := range []func(float64){nil, func(float64) {}} {
		body := io.MultiReader(strings.NewReader("results"), iotest.ErrReader(io.ErrUnexpectedEOF))
		err := WriteBodyWithProgress(body, filepath.Join(t.TempDir(), "results.dat"), progress, 100)
		if err == nil || !strings.Contains(err.Error(), "the download broke off after 7 bytes: unexpected EOF") {
			t.Errorf("progress callback %v: error %v, want the download said to have broken off", progress != nil, err)
		}
	}
}
