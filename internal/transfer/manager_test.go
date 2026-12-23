package transfer

import (
	"testing"

	"github.com/rescale/rescale-int/internal/resources"
)

// The manager only wraps resources.Manager, whose tests pin the thread
// policy. These pin the wrapper: it hands back the pool's allocation (one
// thread for a small file, several for a large one), releases it on Complete,
// which is idempotent, and gives every transfer its own ID.
func TestManagerWrapsResourceManager(t *testing.T) {
	// A pinned 16-core machine, so the per-file cap is not the host's core count.
	pool := resources.NewManager(resources.Config{MaxThreads: 16, AutoScale: true, CPUCores: 16, MemoryBudget: 8 << 30})
	transferMgr := NewManager(pool)

	small := transferMgr.AllocateTransfer(50*1024*1024, 1)
	if small.GetThreads() != 1 {
		t.Errorf("a 50 MB file got %d threads, want 1", small.GetThreads())
	}
	small.Complete()

	large := transferMgr.AllocateTransfer(10*1024*1024*1024, 1)
	if large.GetThreads() < 5 {
		t.Errorf("a 10 GB file got %d threads, want at least 5", large.GetThreads())
	}
	other := transferMgr.AllocateTransfer(2*1024*1024*1024, 1)
	if large.id == "" || large.id == other.id {
		t.Errorf("IDs %q and %q, want two distinct ones", large.id, other.id)
	}
	if got, want := pool.GetAvailableThreads(), 16-large.GetThreads()-other.GetThreads(); got != want {
		t.Errorf("%d threads available with two transfers running, want %d", got, want)
	}

	for i := 0; i < 3; i++ {
		large.Complete()
	}
	other.Complete()
	if got := pool.GetAvailableThreads(); got != 16 {
		t.Errorf("%d threads available after completion, want all 16", got)
	}
}

func TestGenerateTransferID(t *testing.T) {
	// Test that IDs are unique
	ids := make(map[string]bool)
	for i := 0; i < 100; i++ {
		id := generateTransferID()
		if ids[id] {
			t.Errorf("Duplicate transfer ID generated: %s", id)
		}
		ids[id] = true
	}

	if len(ids) != 100 {
		t.Errorf("Expected 100 unique IDs, got %d", len(ids))
	}
}
