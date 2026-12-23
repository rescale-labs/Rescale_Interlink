package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cloud"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/events"
	"github.com/rescale/rescale-int/internal/logging"
)

// daemonLog returns a daemon that logs to a file, and what is in that file once
// the daemon has finished.
func daemonLog(t *testing.T) (*Daemon, func() []string) {
	t.Helper()
	isolateHome(t)
	path := filepath.Join(t.TempDir(), "daemon.log")
	w := NewDaemonLogWriter(DaemonLogConfig{LogFile: path, BufferSize: 10})
	t.Cleanup(func() { w.Close() })
	appCfg := &config.Config{APIKey: "test-key", APIBaseURL: "http://127.0.0.1:0", ProxyMode: "no-proxy"}
	cfg := &Config{StateFile: filepath.Join(t.TempDir(), "state.json")}
	d := newDaemon(appCfg, cfg, api.NewClientForTest(appCfg), NewState(cfg.StateFile), logging.NewLoggerWithWriter(w))
	return d, func() []string {
		d.finishNotices()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
}

// A detached daemon has nothing but its log to say why a transfer is slow, or
// that a file came in one request because its Range header was changed on the
// way. Each notice is there once, as a warning, without credentials.
func TestTransferNoticesReachTheDaemonLog(t *testing.T) {
	const oneRequest = "results.dat: S3 refused the ranged request because the range header was changed on the way; downloading results.dat in one request instead"
	d, log := daemonLog(t)
	d.bus.PublishLog(events.WarnLevel, oneRequest, "transfer", "")
	d.bus.PublishLog(events.WarnLevel, `a.dat: retried after Get "https://a.blob.core.windows.net/c/f?sig=SECRET": EOF`, "transfer", "")
	lines := log()
	if len(lines) != 2 || !strings.HasSuffix(lines[0], " [warn] transfer: "+oneRequest) ||
		!strings.Contains(lines[1], " [warn] transfer: a.dat: retried after Get ") || !strings.Contains(lines[1], "sig=REDACTED") || strings.Contains(lines[1], "SECRET") {
		t.Errorf("the log holds\n%s\nwant both notices, redacted, once each", strings.Join(lines, "\n"))
	}
}

// An error can span lines, as Azure storage's do, but its notice is one line of
// the log, so that a search for the file or the stage finds the cause too.
// Credentials are redacted from it.
func TestATransferNoticeIsOneLineOfTheDaemonLog(t *testing.T) {
	d, log := daemonLog(t)
	azure := errors.New("GET https://a.blob.core.windows.net/c/f\n--------\nRESPONSE 503: 503 The server is busy.\nERROR CODE: ServerBusy\n--------\n<?xml version=\"1.0\"?>\n\t<Error>\n--------\n")
	d.bus.PublishLog(events.WarnLevel, "a.dat: "+cloud.RetryEvent{Operation: "DownloadPart 3", Attempt: 2, MaxAttempts: 10,
		Cause: "server", Err: azure, NextDelay: time.Second}.Notice(), "transfer", "")
	d.bus.PublishLog(events.WarnLevel, "b.dat: the proxy answered:\r\nBearer abc123def456\r\nfor this request", "transfer", "")
	lines := log()
	if len(lines) != 2 ||
		!strings.HasSuffix(lines[0], ` [warn] transfer: a.dat: ⟳ Retrying DownloadPart 3 (attempt 2/10, server): GET https://a.blob.core.windows.net/c/f -------- `+
			`RESPONSE 503: 503 The server is busy. ERROR CODE: ServerBusy -------- <?xml version="1.0"?> <Error> -------- — waiting 1s`) ||
		!strings.Contains(lines[1], " [warn] transfer: b.dat: the proxy answered: ") || !strings.HasSuffix(lines[1], " for this request") || strings.Contains(lines[1], "abc123def456") {
		t.Errorf("the log holds\n%s\nwant one line for each notice, with its cause and without the credential", strings.Join(lines, "\n"))
	}
}

// 'daemon run --once' and a daemon that is stopped end right after their last
// transfer, whose notices must not be lost with the process.
func TestTransferNoticesAreLoggedBeforeTheDaemonEnds(t *testing.T) {
	for name, end := range map[string]func(*Daemon){
		"--once": func(d *Daemon) { _ = d.RunOnce(context.Background()) },
		"stop": func(d *Daemon) {
			d.running, d.cancelFunc = true, func() {}
			d.Stop()
		},
	} {
		d, log := daemonLog(t)
		for i := range 500 {
			d.bus.PublishLog(events.WarnLevel, fmt.Sprintf("notice %d", i), "transfer", "")
		}
		end(d)
		select {
		case <-d.noticesLogged:
		default:
			t.Errorf("%s: the daemon ended with notices still to log", name)
		}
		if n := strings.Count(strings.Join(log(), "\n"), "] transfer: notice "); n != 500 {
			t.Errorf("%s: %d of 500 notices are in the log", name, n)
		}
	}
}

// A retry storm, every part of a file retrying every few seconds, is logged
// once a minute for each file and operation, with how many retries went by, and
// how many since the last one logged when the daemon ends. Nothing else is left
// out.
func TestARetryStormDoesNotFloodTheDaemonLog(t *testing.T) {
	d, log := daemonLog(t)
	start := time.Now()
	publish := func(after time.Duration, message string) {
		d.bus.Publish(&events.LogEvent{BaseEvent: events.BaseEvent{EventType: events.EventLog, Time: start.Add(after)},
			Level: events.WarnLevel, Stage: "transfer", Message: message})
	}
	retry := func(file, operation string, part, attempt int) string {
		return file + ": " + cloud.RetryEvent{Operation: fmt.Sprintf("%s %d", operation, part), Attempt: attempt, MaxAttempts: 10,
			Cause: "network", Err: fmt.Errorf("connection reset (request %d)", part*attempt)}.Notice()
	}
	for second := range 90 {
		after := time.Duration(second) * time.Second
		publish(after, retry("a.dat", "DownloadPart", second%16+1, 2+second%9))
		publish(after, retry("b.dat", "DownloadPart", second%16+1, 2+second%9))
		if second == 30 {
			publish(after, retry("a.dat", "HeadObject", 1, 2))
			publish(after, "a.dat: downloading in one request instead")
		}
	}
	lines := log()
	want := []string{
		"a.dat: ⟳ Retrying DownloadPart 1 (attempt 2/10, ",
		"b.dat: ⟳ Retrying DownloadPart 1 (attempt 2/10, ",
		"a.dat: ⟳ Retrying HeadObject 1 (attempt 2/10, ",
		"a.dat: downloading in one request instead",
		"a.dat: ⟳ Retrying DownloadPart 13 (attempt 8/10, ",
		"b.dat: ⟳ Retrying DownloadPart 13 (attempt 8/10, ",
		"a.dat: DownloadPart: retries left out since the last one logged: 29",
		"b.dat: DownloadPart: retries left out since the last one logged: 29",
	}
	if len(lines) != len(want) {
		t.Fatalf("the log has %d lines, want %d:\n%s", len(lines), len(want), strings.Join(lines, "\n"))
	}
	for i, line := range lines {
		if leftOut := strings.HasSuffix(line, " (59 more left out since the last such line)"); !strings.Contains(line, " [warn] transfer: "+want[i]) || leftOut != (i == 4 || i == 5) {
			t.Errorf("line %d is %q, want %q, and only the fifth and sixth to say that 59 were left out", i+1, line, want[i])
		}
	}
}

// A daemon runs for weeks. How many retries of a file were left out is logged
// when it is forgotten, not lost, and only once.
func TestTheCountOfAForgottenRetryStormIsLogged(t *testing.T) {
	d, log := daemonLog(t)
	start := time.Now()
	for _, notice := range []struct {
		file   string
		second int
	}{{"a.dat", 0}, {"a.dat", 1}, {"a.dat", 2}, {"b.dat", 11 * 60}, {"b.dat", 11*60 + 1}, {"b.dat", 22 * 60}, {"c.dat", 33 * 60}} {
		d.bus.Publish(&events.LogEvent{BaseEvent: events.BaseEvent{EventType: events.EventLog, Time: start.Add(time.Duration(notice.second) * time.Second)},
			Level: events.WarnLevel, Stage: "transfer", Message: notice.file + ": ⟳ Retrying HeadObject (attempt 2/10, network): EOF — waiting 1s"})
	}
	var got []string
	for _, line := range log() {
		_, message, _ := strings.Cut(line, " [warn] transfer: ")
		got = append(got, strings.Replace(message, " (attempt 2/10, network): EOF — waiting 1s", "", 1))
	}
	want := []string{
		"a.dat: ⟳ Retrying HeadObject",
		"a.dat: HeadObject: retries left out since the last one logged: 2", // as b.dat's first is logged
		"b.dat: ⟳ Retrying HeadObject",
		"b.dat: ⟳ Retrying HeadObject (1 more left out since the last such line)", // with its own next one
		"c.dat: ⟳ Retrying HeadObject",
	}
	if !slices.Equal(got, want) {
		t.Errorf("the log has\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
