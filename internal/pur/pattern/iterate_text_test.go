package pattern

import "testing"

// Text of any kind around the number is carried over unchanged.
func TestIterateCommandPatterns_NonASCIIText(t *testing.T) {
	for command, want := range map[string]string{
		"café run_1.sh":        "café run_7.sh",
		"run_1.sh --label été": "run_7.sh --label été",
	} {
		if got := IterateCommandPatterns(command, 1, 7); got != want {
			t.Errorf("IterateCommandPatterns(%q, 1, 7) = %q, want %q", command, got, want)
		}
	}
}
