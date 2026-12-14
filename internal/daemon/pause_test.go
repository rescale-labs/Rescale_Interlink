package daemon

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/config"
)

// Pausing stops the poll under way: the job being downloaded finishes, no
// other job is started, and the log says the jobs left wait for a resume, not
// that the scan ran out of budget. The first poll after the resume takes them.
func TestPoll_PausingStopsThePollUnderWay(t *testing.T) {
	orig := claimSettle
	claimSettle = time.Millisecond // one client: no other claim to wait for
	t.Cleanup(func() { claimSettle = orig })
	p := newPlatform(t, &fakeJob{id: "a"}, &fakeJob{id: "b"}, &fakeJob{id: "c"})
	d, logged := p.client("", EligibilityConfig{LookbackDays: 7})
	p.onClaim = func(string) { d.SetPaused(true) } // the user pauses as a is claimed
	done := []string{config.DownloadedTag}

	d.poll(context.Background())
	if !slices.Equal(p.tags("a"), done) || len(p.tags("b")) != 0 || len(p.tags("c")) != 0 || p.listed() != 1 {
		t.Errorf("tags a %v, b %v, c %v after %d downloads; want only a downloaded and tagged %v", p.tags("a"), p.tags("b"), p.tags("c"), p.listed(), done)
	}
	if _, _, unchecked := d.state.GetLeftOut(); unchecked != 2 {
		t.Errorf("the paused poll left %d jobs unchecked, want 2", unchecked)
	}
	lines := strings.Join(logged(), "\n")
	if !strings.Contains(lines, "Auto-download paused; the jobs left unchecked wait for the first poll after it resumes") || strings.Contains(lines, "Scan budget used up") {
		t.Errorf("the paused poll did not log that the jobs left wait for a resume, or blamed the scan budget:\n%s", lines)
	}

	d.SetPaused(false)
	p.set(func() { p.onClaim = nil })
	d.poll(context.Background())
	for _, id := range []string{"a", "b", "c"} {
		if tags := p.tags(id); !slices.Equal(tags, done) {
			t.Errorf("after the resume %s's tags are %v, want %v", id, tags, done)
		}
	}
	if _, _, unchecked := d.state.GetLeftOut(); unchecked != 0 || p.listed() != 3 {
		t.Errorf("the poll after the resume left %d jobs unchecked after %d downloads in all; want none left, and 3", unchecked, p.listed())
	}
}
