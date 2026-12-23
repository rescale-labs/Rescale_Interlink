package daemon

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/rs/zerolog"

	"github.com/rescale/rescale-int/internal/events"
	"github.com/rescale/rescale-int/internal/logging"
	"github.com/rescale/rescale-int/internal/reporting"
)

// retryNoticeInterval is how often the retries of one operation on one file are
// logged. While the storage cannot be reached, every part of every file under
// way retries every few seconds, each with a notice of its own.
const retryNoticeInterval = time.Minute

// logNotices writes the transfer notices on the daemon's bus to its log, each
// at the level it was published with, which is the one the app's Activity tab
// shows it at: a storage request that is retried, a file fetched in one request
// because its Range header was changed on the way. Of one operation's retries
// it logs the first in each retryNoticeInterval, and then says how many it left
// out: with the next one it logs or, if none comes, when it forgets the file or
// ends. It returns once the bus is closed and what it held is logged.
func logNotices(notices <-chan events.Event, logger *logging.Logger) {
	type retries struct {
		logged  time.Time
		leftOut int
	}
	seen := map[string]retries{}
	logLeftOut := func(operation string, r retries) {
		if r.leftOut > 0 {
			logger.Warn().Str("stage", "transfer").Msgf("%s: retries left out since the last one logged: %d", operation, r.leftOut)
		}
	}
	for event := range notices {
		notice, ok := event.(*events.LogEvent)
		if !ok {
			continue
		}
		// One line, whatever the error in it spans, and redacted first, as in
		// fileFailure.
		message := strings.Join(strings.Fields(reporting.RedactSecrets(notice.Message)), " ")
		now := notice.Timestamp()
		if retried := retriedOperation(message); retried != "" {
			last, again := seen[retried]
			if again && now.Sub(last.logged) < retryNoticeInterval {
				last.leftOut++
				seen[retried] = last
				continue
			}
			if last.leftOut > 0 {
				message = fmt.Sprintf("%s (%d more left out since the last such line)", message, last.leftOut)
			}
			seen[retried] = retries{logged: now}
			// Files whose retries ended long ago. The others keep their counts.
			maps.DeleteFunc(seen, func(operation string, r retries) bool {
				ended := now.Sub(r.logged) >= 10*retryNoticeInterval
				if ended {
					logLeftOut(operation, r)
				}
				return ended
			})
		}

		var line *zerolog.Event
		switch notice.Level {
		case events.DebugLevel:
			line = logger.Debug()
		case events.WarnLevel:
			line = logger.Warn()
		case events.ErrorLevel:
			line = logger.Error()
		default:
			line = logger.Info()
		}
		line.Str("stage", notice.Stage).Err(notice.Error).Msg(message)
	}
	for _, operation := range slices.Sorted(maps.Keys(seen)) {
		logLeftOut(operation, seen[operation])
	}
}

// retriedOperation returns the file and the operation a retry notice is about,
// without the number of the part, or "" for any other notice. The words are
// cloud.RetryEvent.Notice's behind the file name the transfer service adds.
func retriedOperation(message string) string {
	file, retry, ok := strings.Cut(message, ": ⟳ Retrying ")
	if !ok {
		return ""
	}
	operation, _, _ := strings.Cut(retry, " ")
	return file + ": " + operation
}
