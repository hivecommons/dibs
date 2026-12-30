package reqid

import (
	"regexp"
	"testing"
)

// hex12 is the shape every consumer (log lines, 500 bodies, runbook
// grepping) relies on: 12 lowercase hex characters.
var hex12 = regexp.MustCompile(`^[0-9a-f]{12}$`)

func TestNewIsTwelveHexChars(t *testing.T) {
	for i := 0; i < 100; i++ {
		if got := New(); !hex12.MatchString(got) {
			t.Fatalf("New() = %q, want 12 lowercase hex characters", got)
		}
	}
}

func TestNewIsRandomPerCall(t *testing.T) {
	seen := make(map[string]bool, 100)
	for i := 0; i < 100; i++ {
		id := New()
		if seen[id] {
			t.Fatalf("New() repeated %q within 100 calls", id)
		}
		seen[id] = true
	}
}
