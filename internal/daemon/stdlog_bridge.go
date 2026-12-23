// Package daemon provides background service functionality for auto-downloading completed jobs.
package daemon

import (
	"io"
	"strings"

	"github.com/rescale/rescale-int/internal/logging"
)

// stdlogBridge adapts the standard library logger to a zerolog logger.
type stdlogBridge struct {
	logger *logging.Logger
}

// Write implements io.Writer for log.SetOutput. The standard logger hands over
// one already-formatted line per call.
func (b stdlogBridge) Write(p []byte) (int, error) {
	msg := strings.TrimRight(string(p), "\n")
	if msg != "" {
		b.logger.Debug().Str("source", "stdlog").Msg(msg)
	}
	return len(p), nil
}

// StdlibLog returns a writer that puts the standard library logger's lines, as
// debug entries, into the daemon's own logger, which reaches the log file and
// the IPC log buffer. The daemon logger timestamps every entry.
//
// The shared transfer path writes its per-file diagnostics ([SLOT], [CRED],
// [TIMING], [BATCH]) through the standard logger. A daemon child process is
// started with stderr closed, so anywhere else those lines are lost, and they
// are what explains a stalled or failing auto-download.
func StdlibLog(logger *logging.Logger) io.Writer {
	return stdlogBridge{logger: logger}
}
