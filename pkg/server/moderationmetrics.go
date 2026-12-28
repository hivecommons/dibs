package server

import (
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/hivecommons/dibs/pkg/store"
)

// ModerationMetrics returns a /metrics writer for the admin review queue,
// read from the store at scrape time so it is right after a restart. The
// moderation state is the only label; idea text and authors never reach a
// metric. When the store cannot be read the series are left out, so a failed
// read never looks like an empty queue.
func ModerationMetrics(ideas *store.Store) func(io.Writer) {
	return func(w io.Writer) {
		all, err := ideas.ListAll()
		if err != nil {
			slog.Warn("metrics could not read the moderation queue", "err", err)
			return
		}
		counts := map[string]int{}
		var oldest time.Time
		for _, idea := range all {
			counts[idea.ModerationState]++
			if idea.ModerationState == store.ModerationPending && (oldest.IsZero() || idea.UpdatedAt.Before(oldest)) {
				oldest = idea.UpdatedAt
			}
		}
		fmt.Fprintln(w, "# HELP dibs_moderation_queue_ideas Ideas in a state that waits for an admin decision.")
		fmt.Fprintln(w, "# TYPE dibs_moderation_queue_ideas gauge")
		for _, state := range []string{store.ModerationFlagged, store.ModerationPending} {
			fmt.Fprintf(w, "dibs_moderation_queue_ideas{state=%q} %d\n", state, counts[state])
		}
		if oldest.IsZero() {
			return
		}
		fmt.Fprintln(w, "# HELP dibs_moderation_oldest_pending_timestamp_seconds Unix time of the last change to the longest-untouched pending idea.")
		fmt.Fprintln(w, "# TYPE dibs_moderation_oldest_pending_timestamp_seconds gauge")
		fmt.Fprintf(w, "dibs_moderation_oldest_pending_timestamp_seconds %d\n", oldest.Unix())
	}
}
