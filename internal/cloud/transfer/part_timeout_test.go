package transfer

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/constants"
)

func TestPartUploadTimeoutGrowsWithThePart(t *testing.T) {
	const mib = 1024 * 1024
	for _, tc := range []struct {
		size int64
		want time.Duration
	}{
		{0, constants.PartOperationTimeout},
		{16 * mib, constants.PartOperationTimeout},
		{64 * mib, 2048 * time.Second}, // about 34 minutes
		{5 * 1024 * mib, 163840 * time.Second},
	} {
		if got := PartUploadTimeout(tc.size); got != tc.want {
			t.Errorf("PartUploadTimeout(%d) = %v, want %v", tc.size, got, tc.want)
		}
	}
}

// A part larger than the base deadline covers at the minimum rate is staged
// under the longer deadline.
func TestRunPartPipelineGivesALargePartItsDeadline(t *testing.T) {
	const partSize = 20 * 1024 * 1024
	var left time.Duration
	_, err := RunPartPipeline(context.Background(), PartPipelineConfig{
		Reader:      bytes.NewReader(make([]byte, partSize)),
		PartSize:    partSize,
		TotalParts:  1,
		Concurrency: 1,
		QueueDepth:  1,
		WorkerLabel: "test staging worker",
		StagePart: func(ctx context.Context, _ PartAssignment) (string, error) {
			deadline, _ := ctx.Deadline()
			left = time.Until(deadline)
			return "tag", nil
		},
		RecordPart: func(int64, string) {},
		SaveState:  func(int64, int) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := PartUploadTimeout(partSize); left <= constants.PartOperationTimeout || left > want {
		t.Errorf("a %d-byte part was staged with %v left, want close to %v", partSize, left, want)
	}
}
