package ingest

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCursorRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "cursor.json")
	c, err := LoadCursor(path)
	if err != nil {
		t.Fatalf("LoadCursor(missing): %v", err)
	}
	if len(c.Seen) != 0 || !c.Newest.IsZero() {
		t.Fatalf("missing cursor = %+v, want empty", c)
	}
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	rec := now.Add(-2 * time.Hour)
	c.markSubmitted("a", rec, now)
	c.markSubmitted("b", time.Time{}, now)
	if err := c.Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("cursor file mode = %v, %v; want 0600", info, err)
	}
	got, err := LoadCursor(path)
	if err != nil {
		t.Fatalf("LoadCursor: %v", err)
	}
	if !got.Seen["a"].Equal(rec) || !got.Seen["b"].Equal(now) || !got.Newest.Equal(now) || len(got.Submitted) != 2 {
		t.Fatalf("reloaded cursor = %+v", got)
	}
}

func TestCursorNewestNeverPassesNow(t *testing.T) {
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	today := now.Add(-time.Hour)
	c := &Cursor{Seen: map[string]time.Time{}}
	c.markSubmitted("today", today, now)
	c.markSubmitted("future", now.Add(1000*time.Hour), now)
	if !c.Newest.Equal(now) {
		t.Fatalf("newest = %v, want %v", c.Newest, now)
	}
	if since := c.Newest.Add(-24 * time.Hour); since.After(today) {
		t.Fatalf("next listing starts at %v, after today's recording %v", since, today)
	}
	c.prune(now)
	for _, id := range []string{"today", "future"} {
		if _, ok := c.Seen[id]; !ok {
			t.Errorf("prune dropped %q", id)
		}
	}
}

func TestLoadCursorErrors(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadCursor(dir); err == nil {
		t.Fatal("directory as cursor: want read error")
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCursor(bad); err == nil {
		t.Fatal("corrupt cursor: want parse error")
	}
	null := filepath.Join(dir, "null.json")
	if err := os.WriteFile(null, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadCursor(null)
	if err != nil || c.Seen == nil {
		t.Fatalf("null cursor = %+v, %v; want usable empty cursor", c, err)
	}
}

func TestCursorSaveErrors(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c := &Cursor{Seen: map[string]time.Time{}}
	if err := c.Save(filepath.Join(file, "sub", "c.json")); err == nil {
		t.Fatal("parent is a file: want mkdir error")
	}
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := c.Save(target); err == nil {
		t.Fatal("target is a directory: want write error")
	}
}

func TestCursorPruneAndAllow(t *testing.T) {
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	c := &Cursor{
		Newest: now,
		Seen: map[string]time.Time{
			"old":    now.Add(-seenRetention - time.Hour),
			"recent": now.Add(-time.Hour),
		},
		Submitted: []time.Time{now.Add(-25 * time.Hour), now.Add(-2 * time.Hour), now.Add(-time.Minute)},
	}
	c.prune(now)
	if _, ok := c.Seen["old"]; ok {
		t.Fatal("prune kept an id far behind the newest recording")
	}
	if _, ok := c.Seen["recent"]; !ok {
		t.Fatal("prune dropped a recent id")
	}
	if len(c.Submitted) != 2 {
		t.Fatalf("Submitted after prune = %v, want the two within 24h", c.Submitted)
	}
	cases := []struct {
		perHour, perDay int
		want            bool
	}{
		{0, 0, true},
		{2, 0, true},
		{1, 0, false},
		{0, 2, false},
		{0, 3, true},
		{10, 30, true},
	}
	for _, tc := range cases {
		if got := c.allow(now, tc.perHour, tc.perDay); got != tc.want {
			t.Errorf("allow(perHour=%d, perDay=%d) = %v, want %v", tc.perHour, tc.perDay, got, tc.want)
		}
	}
}

func TestCursorAdvance(t *testing.T) {
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	c := &Cursor{Seen: map[string]time.Time{}, Newest: now.Add(-time.Hour)}
	if c.advance(now.Add(-2*time.Hour), now) || !c.Newest.Equal(now.Add(-time.Hour)) {
		t.Fatalf("advance moved backwards: %v", c.Newest)
	}
	if !c.advance(now.Add(time.Hour), now) || !c.Newest.Equal(now) {
		t.Fatalf("advance past now: newest = %v, want clamped to %v", c.Newest, now)
	}
	if c.advance(now, now) {
		t.Fatal("advance to the same time reported a move")
	}
}

func TestCursorPruneKeepsSeenWithinRetryReach(t *testing.T) {
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	old := now.Add(-2 * seenRetention)
	c := &Cursor{Newest: now, Seen: map[string]time.Time{"after": old.Add(time.Hour)}}
	c.markSkipped("broken", old, now)
	c.prune(now)
	if _, ok := c.Seen["after"]; !ok {
		t.Fatal("prune dropped an id the listing still reaches; it would be resubmitted")
	}
	c.prune(now.Add(skipRetry + time.Hour))
	if len(c.Seen) != 0 || len(c.Skipped) != 0 {
		t.Fatalf("seen=%v skipped=%v, want both pruned after the retry window", c.Seen, c.Skipped)
	}
}

// A repeat skip must not restart the retry window, or an item that fails on
// every run would hold the listing back forever.
func TestMarkSkippedRepeatKeepsFirstSkip(t *testing.T) {
	first := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	when := first.Add(-time.Hour)
	c := &Cursor{Seen: map[string]time.Time{}}
	if !c.markSkipped("broken", when, first) {
		t.Fatal("first skip: retrying = false, want true")
	}
	for _, tc := range []struct {
		after time.Duration
		want  bool
	}{
		{skipRetry, true},
		{skipRetry + time.Second, false},
		{2 * skipRetry, false},
	} {
		if got := c.markSkipped("broken", when, first.Add(tc.after)); got != tc.want {
			t.Fatalf("skip after %v: retrying = %v, want %v", tc.after, got, tc.want)
		}
		if got := c.Skipped["broken"]; !got.First.Equal(first) || !got.When.Equal(when) {
			t.Fatalf("skip after %v: recorded %+v, want first=%v when=%v", tc.after, got, first, when)
		}
	}
}

// An item with no capture time cannot be listed again from a time, so it is
// retried without being recorded.
func TestMarkSkippedWithoutCaptureTime(t *testing.T) {
	c := &Cursor{Seen: map[string]time.Time{}}
	if !c.markSkipped("undated", time.Time{}, time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)) {
		t.Fatal("retrying = false, want true")
	}
	if len(c.Skipped) != 0 {
		t.Fatalf("skipped = %v, want nothing recorded", c.Skipped)
	}
}
