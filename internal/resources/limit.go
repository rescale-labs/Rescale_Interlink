package resources

import (
	"os"
	"runtime/debug"
)

// LimitMemory asks the Go runtime to keep the process within the memory budget
// transfers are planned with: about 3 GB on macOS and Linux, and on Windows the
// physical memory that is free now. Each part of a transfer is a buffer of its
// own, and without a limit the runtime frees used ones only once they take as
// much memory as the parts in flight do.
//
// The limit is a soft one. A process that needs more gets it, and collects
// garbage more often meanwhile. A GOMEMLIMIT the user set, "off" included, is
// left alone.
func LimitMemory() {
	if _, set := os.LookupEnv("GOMEMLIMIT"); !set {
		debug.SetMemoryLimit(int64(getAvailableMemory()))
	}
}
