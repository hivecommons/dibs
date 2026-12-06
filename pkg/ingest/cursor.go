package ingest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/hivecommons/dibs/pkg/fsutil"
)

// seenRetention is how long a submitted item id is remembered past the
// newest item; listing only reaches Ingester.Overlap behind it.
const seenRetention = 30 * 24 * time.Hour

// skipRetry is how long after its first skip an item holds the listing back,
// so a permanently failing item cannot pin it forever.
const skipRetry = 7 * 24 * time.Hour

// Cursor is the persisted ingest state: which items were already submitted
// (dedupe on the source's id), the newest item time (the next listing starts
// there, minus Ingester.Overlap), recent submission times (rate budget) and
// skipped items still to be retried.
type Cursor struct {
	Newest    time.Time            `json:"newest,omitzero"`
	Seen      map[string]time.Time `json:"seen"`
	Submitted []time.Time          `json:"submitted,omitempty"`
	Skipped   map[string]Skip      `json:"skipped,omitempty"`
}

// Skip is an item that could not be rendered into an idea yet.
type Skip struct {
	// When is the item's capture time; the listing reaches back to it.
	When time.Time `json:"when"`
	// First is when the item was first skipped.
	First time.Time `json:"first"`
	// Partial marks an item with a partial result still to be submitted once
	// its retry window ends (see PartialError).
	Partial bool `json:"partial,omitempty"`
}

func (s Skip) retrying(now time.Time) bool { return now.Sub(s.First) <= skipRetry }

// LoadCursor reads path; a missing file is an empty cursor.
func LoadCursor(path string) (*Cursor, error) {
	c := &Cursor{}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("ingest: reading cursor: %w", err)
	default:
		if err := json.Unmarshal(data, c); err != nil {
			return nil, fmt.Errorf("ingest: parsing cursor %s: %w", path, err)
		}
	}
	if c.Seen == nil {
		c.Seen = map[string]time.Time{}
	}
	return c, nil
}

// Save writes the cursor atomically (mode 0600), creating its directory.
func (c *Cursor) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("ingest: creating cursor directory: %w", err)
	}
	if err := fsutil.AtomicWriteJSON(path, c); err != nil {
		return fmt.Errorf("ingest: writing cursor: %w", err)
	}
	return nil
}

// markSubmitted records item id, captured at when, as submitted at now.
func (c *Cursor) markSubmitted(id string, when, now time.Time) {
	if when.IsZero() || when.After(now) {
		when = now
	}
	c.Seen[id] = when
	delete(c.Skipped, id)
	c.advance(when, now)
	c.Submitted = append(c.Submitted, now)
}

// markSkipped records that item id, captured at when, was skipped at now and
// reports whether it is still within its retry window. An item with no
// capture time cannot hold the listing back, so it is not recorded.
func (c *Cursor) markSkipped(id string, when, now time.Time) bool {
	if when.IsZero() {
		return true
	}
	if s, ok := c.Skipped[id]; ok {
		return s.retrying(now)
	}
	if when.After(now) {
		when = now
	}
	if c.Skipped == nil {
		c.Skipped = map[string]Skip{}
	}
	c.Skipped[id] = Skip{When: when, First: now}
	return true
}

// markPartial flags the recorded skip of item id as having a partial result.
func (c *Cursor) markPartial(id string) {
	if s, ok := c.Skipped[id]; ok {
		s.Partial = true
		c.Skipped[id] = s
	}
}

// retryExpired reports whether item id was skipped and its retry window has
// ended.
func (c *Cursor) retryExpired(id string, now time.Time) bool {
	s, ok := c.Skipped[id]
	return ok && !s.retrying(now)
}

// oldestRetry is the capture time of the oldest skipped item the listing must
// still reach (zero if none): one within its retry window, or a partial one
// for one more window, so that its partial result can be submitted.
func (c *Cursor) oldestRetry(now time.Time) time.Time {
	var oldest time.Time
	for _, s := range c.Skipped {
		listed := s.retrying(now) || s.Partial && now.Sub(s.First) <= 2*skipRetry
		if listed && (oldest.IsZero() || s.When.Before(oldest)) {
			oldest = s.When
		}
	}
	return oldest
}

// advance moves Newest forward to when (clamped to now) and reports whether
// it moved.
func (c *Cursor) advance(when, now time.Time) bool {
	if when.After(now) {
		when = now
	}
	if !when.After(c.Newest) {
		return false
	}
	c.Newest = when
	return true
}

// prune forgets submission times older than a day, and seen ids and expired
// skips well behind both the newest item and any item still being retried (the
// listing reaches back to it), so the file stays small.
func (c *Cursor) prune(now time.Time) {
	kept := c.Submitted[:0]
	for _, t := range c.Submitted {
		if now.Sub(t) < 24*time.Hour {
			kept = append(kept, t)
		}
	}
	c.Submitted = kept
	floor := c.Newest
	if t := c.oldestRetry(now); !t.IsZero() && t.Before(floor) {
		floor = t
	}
	for id, t := range c.Seen {
		if floor.Sub(t) > seenRetention {
			delete(c.Seen, id)
		}
	}
	// Expired skips are kept as long as seen ids, so that listing one again
	// does not restart its retry window.
	for id, s := range c.Skipped {
		if !s.retrying(now) && floor.Sub(s.When) > seenRetention {
			delete(c.Skipped, id)
		}
	}
}

// allow reports whether another submission fits the per-hour and per-day
// budgets (a budget <= 0 is unlimited).
func (c *Cursor) allow(now time.Time, perHour, perDay int) bool {
	hour, day := 0, 0
	for _, t := range c.Submitted {
		if now.Sub(t) < time.Hour {
			hour++
		}
		if now.Sub(t) < 24*time.Hour {
			day++
		}
	}
	return (perHour <= 0 || hour < perHour) && (perDay <= 0 || day < perDay)
}
