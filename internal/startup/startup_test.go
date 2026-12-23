package startup

import (
	"bytes"
	"errors"
	"log"
	"strings"
	"testing"

	"github.com/rescale/rescale-int/internal/ratelimit"
)

// initForTest is Init with what it changes for the whole process undone when
// the test ends.
func initForTest(t *testing.T, o Options) {
	t.Helper()
	flags, out, notify := log.Flags(), log.Writer(), ratelimit.NotifyFunc()
	t.Cleanup(func() {
		log.SetFlags(flags)
		log.SetOutput(out)
		ratelimit.SetGlobalNotifyFunc(notify)
		ratelimit.ResetGlobalStore()
	})
	Init(o)
}

// Neither the log nor the notices carry a credential, whatever the front end
// does with them, and a later call replaces what an earlier one set.
func TestInitRoutesLogAndNotices(t *testing.T) {
	const line = `Put "https://a.blob.core.windows.net/c/f?comp=block&sig=SECRET": EOF`
	var first, second bytes.Buffer
	var notices []string
	initForTest(t, Options{Log: &first, LogStamps: true, Notice: func(level, message string) {
		notices = append(notices, level+": "+message)
	}})
	log.Print(line)
	ratelimit.NotifyFunc()("warn", line)
	want := strings.Replace(line, "SECRET", "REDACTED", 1)
	if got := first.String(); got != want+"\n" {
		t.Errorf("the log got %q, want the line redacted and without a time", got)
	}
	if len(notices) != 1 || notices[0] != "warn: "+want {
		t.Errorf("the notices are %q, want the one redacted", notices)
	}

	initForTest(t, Options{Log: &second})
	log.Print("next")
	if got := second.String(); len(got) <= len("next\n") || !strings.HasSuffix(got, " next\n") {
		t.Errorf("the second log got %q, want the line with its time", got)
	}
	if ratelimit.NotifyFunc() != nil {
		t.Error("the first front end still shows the notices")
	}
	initForTest(t, Options{})
	log.Print("dropped")
	if first.String() != want+"\n" || strings.Contains(second.String(), "dropped") {
		t.Errorf("without a log, the earlier ones got %q and %q", first.String(), second.String())
	}
}

// Only a front end that asks for it shares its rate limit: the first request of
// any other must not look for the coordinator, let alone start it.
func TestInitSharesTheRateLimitOnlyWhenAsked(t *testing.T) {
	orig := ensureCoordinator
	t.Cleanup(func() { ensureCoordinator = orig })
	for _, share := range []bool{false, true} {
		asked := 0
		ensureCoordinator = func() (ratelimit.CoordinatorClient, error) {
			asked++
			return nil, errors.New("no coordinator in this test")
		}
		ratelimit.ResetGlobalStore()
		initForTest(t, Options{ShareRateLimit: share})
		if asked != 0 {
			t.Errorf("ShareRateLimit %v: Init itself looked for the coordinator", share)
		}
		ratelimit.GlobalStore().GetLimiter("http://127.0.0.1", "test-key", ratelimit.ScopeUser)
		if want := map[bool]int{true: 1}[share]; asked != want {
			t.Errorf("ShareRateLimit %v: the first request looked for the coordinator %d times, want %d", share, asked, want)
		}
	}
}
