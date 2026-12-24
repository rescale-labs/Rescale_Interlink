package cli

import (
	"os"
	"testing"
)

// TestMain ends a copy of this test binary that 'daemon run' under test started
// as the rate limit coordinator ("<binary> ratelimit-coordinator run"). The copy
// would run every test again, and the daemon in it would start more.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "ratelimit-coordinator" {
		return
	}
	m.Run()
}
