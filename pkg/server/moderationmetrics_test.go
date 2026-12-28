package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/hivecommons/dibs/pkg/store"
)

func scrapeModeration(t *testing.T, st *store.Store) string {
	t.Helper()
	rr := httptest.NewRecorder()
	MetricsHandler(ModerationMetrics(st)).ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	return rr.Body.String()
}

func TestModerationMetrics(t *testing.T) {
	dir := t.TempDir()
	st, err := store.New(dir)
	if err != nil {
		t.Fatal(err)
	}

	empty := scrapeModeration(t, st)
	if !strings.Contains(empty, `dibs_moderation_queue_ideas{state="pending"} 0`) {
		t.Errorf("empty queue not reported as 0:\n%s", empty)
	}
	if strings.Contains(empty, "dibs_moderation_oldest_pending_timestamp_seconds") {
		t.Errorf("empty queue reports an oldest pending idea:\n%s", empty)
	}

	create := func(title, state string) *store.Idea {
		idea := &store.Idea{Author: "octocat", Title: title, Body: "body", Visibility: store.VisibilityPublic, ModerationState: state}
		if err := st.Create(idea); err != nil {
			t.Fatal(err)
		}
		return idea
	}
	oldest := create("first", "")
	create("second", "")
	create("third", store.ModerationFlagged)
	create("fourth", store.ModerationApproved)

	got := scrapeModeration(t, st)
	for _, want := range []string{
		`dibs_moderation_queue_ideas{state="flagged"} 1`,
		`dibs_moderation_queue_ideas{state="pending"} 2`,
		"\ndibs_moderation_oldest_pending_timestamp_seconds " + strconv.FormatInt(oldest.UpdatedAt.Unix(), 10) + "\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "octocat") {
		t.Error("author reached /metrics")
	}

	// An unreadable record must not look like an empty queue.
	if err := os.WriteFile(filepath.Join(dir, "ideas", oldest.ID+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if broken := scrapeModeration(t, st); strings.Contains(broken, "dibs_moderation_") {
		t.Errorf("series reported despite a failed read:\n%s", broken)
	}
}
