package match

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hivecommons/dibs/pkg/catalog"
	"github.com/hivecommons/dibs/pkg/registry"
	"github.com/hivecommons/dibs/pkg/store"
)

// ageAttempts backdates every recorded LLM attempt past FallbackRetryAfter and
// returns the stored idea.
func ageAttempts(t *testing.T, st *store.Store, id string) *store.Idea {
	t.Helper()
	past := time.Now().UTC().Add(-2 * FallbackRetryAfter)
	idea, err := st.Mutate(id, false, func(i *store.Idea) error {
		i.TLDRTriedAt, i.CNCFTriedAt = past, past
		for k := range i.Matches {
			i.Matches[k].SuggestedAt = past
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Mutate: %v", err)
	}
	return idea
}

func storedIdea(t *testing.T, st *store.Store, id string) *store.Idea {
	t.Helper()
	idea, err := st.Get(id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	return idea
}

// TestDoneContextPersistsNothing: a request that has gone away leaves neither
// fallback results nor notifications behind.
func TestDoneContextPersistsNothing(t *testing.T) {
	st, reg := newFixtures(t)
	if err := reg.Merge([]registry.RepoProfile{{RepoID: "org/a", Owner: "bob", Topics: []string{"kubernetes"}}}); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	rp, err := reg.Get("org/a")
	if err != nil {
		t.Fatalf("Get repo: %v", err)
	}
	srv, _ := fakeGateway(t, func(string) string { return `{"score": 90, "reason": "fits"}` })
	cs := cncfTestCatalog(t, []catalog.Project{{Name: "K", RepoID: "k/k", Description: "kubernetes"}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	for name, run := range map[string]func(*Engine, *store.Idea) error{
		"EnsureTLDR":     func(e *Engine, i *store.Idea) error { _, err := e.EnsureTLDR(ctx, i); return err },
		"MatchesForIdea": func(e *Engine, i *store.Idea) error { _, err := e.MatchesForIdea(ctx, i); return err },
		"ScoreForRepo":   func(e *Engine, i *store.Idea) error { _, err := e.ScoreForRepo(ctx, i, rp); return err },
		"CNCFMatches":    func(e *Engine, i *store.Idea) error { _, err := e.CNCFMatchesForIdea(ctx, i); return err },
		"RematchIdea": func(e *Engine, i *store.Idea) error {
			for _, persist := range []bool{false, true} {
				if _, _, _, err := e.RematchIdea(ctx, i, persist, nil); !errors.Is(err, context.Canceled) {
					t.Errorf("RematchIdea(persist=%v) error = %v, want context.Canceled", persist, err)
				}
			}
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			notes := &countingNotifier{}
			e := &Engine{Store: st, Registry: reg, Catalog: cs, Notifier: notes, LLM: &LLM{BaseURL: srv.URL + "/v1", Model: "test"}}
			idea := createIdea(t, st, "Kubernetes thing", "All about kubernetes")
			if err := run(e, idea); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			got := storedIdea(t, st, idea.ID)
			if got.TLDR != "" || len(got.Matches) != 0 || len(got.CNCFMatches) != 0 || got.CNCFCatalogHash != "" || !got.MatchesUpdatedAt.IsZero() {
				t.Fatalf("done context persisted results: %+v", got)
			}
			if notes.n != 0 {
				t.Fatalf("done context sent %d notifications", notes.n)
			}
		})
	}
}

// TestFallbackMatchIsRetried: a fallback score is served without LLM traffic
// until FallbackRetryAfter, then replaced once the LLM answers, and the pair is
// notified once in total.
func TestFallbackMatchIsRetried(t *testing.T) {
	paths := map[string]func(*testing.T, *Engine, *store.Idea) store.Match{
		"MatchesForIdea": func(t *testing.T, e *Engine, i *store.Idea) store.Match {
			ms, err := e.MatchesForIdea(context.Background(), i)
			if err != nil || len(ms) != 1 {
				t.Fatalf("MatchesForIdea = %+v, %v", ms, err)
			}
			return ms[0]
		},
		"ScoreForRepo": func(t *testing.T, e *Engine, i *store.Idea) store.Match {
			rp, err := e.Registry.Get("org/a")
			if err != nil {
				t.Fatalf("Get repo: %v", err)
			}
			m, err := e.ScoreForRepo(context.Background(), i, rp)
			if err != nil {
				t.Fatalf("ScoreForRepo: %v", err)
			}
			return m
		},
	}
	ideas := map[string]struct {
		title         string
		fallbackNotes int
	}{
		"strong fallback": {"Kubernetes thing", 1},
		"weak fallback":   {"Unrelated", 0},
	}
	for path, read := range paths {
		for kind, tc := range ideas {
			t.Run(path+"/"+kind, func(t *testing.T) {
				st, reg := newFixtures(t)
				if err := reg.Merge([]registry.RepoProfile{{RepoID: "org/a", Owner: "bob", Topics: []string{"kubernetes"}}}); err != nil {
					t.Fatalf("Merge: %v", err)
				}
				var up atomic.Bool
				srv, calls := fakeGateway(t, func(string) string {
					if up.Load() {
						return `{"score": 90, "reason": "fits"}`
					}
					return ""
				})
				notes := &countingNotifier{}
				e := &Engine{Store: st, Registry: reg, Notifier: notes, LLM: &LLM{BaseURL: srv.URL + "/v1", Model: "test"}}
				idea := createIdea(t, st, tc.title, "A body")
				check := func(step string, m store.Match, byLLM bool, wantCalls int64, wantNotes int) {
					t.Helper()
					if m.ByLLM != byLLM || calls.Load() != wantCalls || notes.n != wantNotes {
						t.Fatalf("%s: match %+v, calls %d (want %d), notifications %d (want %d)", step, m, calls.Load(), wantCalls, notes.n, wantNotes)
					}
				}

				first := read(t, e, idea)
				check("outage", first, false, 1, tc.fallbackNotes)
				updatedAt := storedIdea(t, st, idea.ID).MatchesUpdatedAt
				check("inside the wait", read(t, e, storedIdea(t, st, idea.ID)), false, 1, tc.fallbackNotes)

				again := read(t, e, ageAttempts(t, st, idea.ID))
				check("failed retry", again, false, 2, tc.fallbackNotes)
				if again.Score != first.Score {
					t.Fatalf("failed retry changed the score: %v, want %v", again.Score, first.Score)
				}
				if got := storedIdea(t, st, idea.ID).MatchesUpdatedAt; !got.Equal(updatedAt) {
					t.Fatal("failed retry marked the suggestions as changed")
				}
				check("wait restarted", read(t, e, storedIdea(t, st, idea.ID)), false, 2, tc.fallbackNotes)

				up.Store(true)
				check("recovered", read(t, e, ageAttempts(t, st, idea.ID)), true, 3, 1)
				if got := storedIdea(t, st, idea.ID).MatchesUpdatedAt; !got.After(updatedAt) {
					t.Fatal("recovered score did not mark the suggestions as changed")
				}
				check("final", read(t, e, ageAttempts(t, st, idea.ID)), true, 3, 1)
			})
		}
	}
}

// TestFallbackTLDRIsRetried: a cached fallback TLDR is replaced after the wait,
// and an LLM TLDR is final.
func TestFallbackTLDRIsRetried(t *testing.T) {
	st, reg := newFixtures(t)
	var up atomic.Bool
	srv, calls := fakeGateway(t, func(string) string {
		if up.Load() {
			return "A punchy TLDR."
		}
		return ""
	})
	e := &Engine{Store: st, Registry: reg, LLM: &LLM{BaseURL: srv.URL + "/v1", Model: "test"}}
	idea := createIdea(t, st, "T", "First paragraph.\n\nSecond paragraph.")
	check := func(step string, i *store.Idea, want string, wantCalls int64) {
		t.Helper()
		got, err := e.EnsureTLDR(context.Background(), i)
		if err != nil || got != want || calls.Load() != wantCalls {
			t.Fatalf("%s: EnsureTLDR = %q, %v with %d calls; want %q with %d", step, got, err, calls.Load(), want, wantCalls)
		}
		if stored := storedIdea(t, st, idea.ID).TLDR; stored != want {
			t.Fatalf("%s: stored TLDR = %q, want %q", step, stored, want)
		}
	}
	check("outage", idea, "First paragraph.", 1)
	check("inside the wait", storedIdea(t, st, idea.ID), "First paragraph.", 1)
	check("failed retry", ageAttempts(t, st, idea.ID), "First paragraph.", 2)
	check("wait restarted", storedIdea(t, st, idea.ID), "First paragraph.", 2)
	up.Store(true)
	check("recovered", ageAttempts(t, st, idea.ID), "A punchy TLDR.", 3)
	check("final", ageAttempts(t, st, idea.ID), "A punchy TLDR.", 3)
}

// TestFallbackCNCFMatchIsRetried: only the project the LLM failed on is asked
// about again, and only after the wait.
func TestFallbackCNCFMatchIsRetried(t *testing.T) {
	st, reg := newFixtures(t)
	// Hive-managed projects are scored but never cached in the CNCF set, so a
	// retry must not ask about this one again.
	if err := reg.Merge([]registry.RepoProfile{{RepoID: "hive/mesh", Owner: "bob"}}); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	cs := cncfTestCatalog(t, []catalog.Project{
		{Name: "Istio", RepoID: "istio/istio", Description: "Service mesh sidecar proxy"},
		{Name: "Hive", RepoID: "hive/mesh", Description: "Service mesh sidecar proxy traffic"},
		{Name: "Vitess", RepoID: "vitessio/vitess", Description: "MySQL clustering database mesh"},
	})
	var up atomic.Bool
	srv, calls := fakeGateway(t, func(user string) string {
		if !up.Load() && strings.Contains(user, "vitessio/vitess") {
			return ""
		}
		return `{"score": 90, "reason": "fits"}`
	})
	e := &Engine{Store: st, Registry: reg, Catalog: cs, LLM: &LLM{BaseURL: srv.URL + "/v1", Model: "test"}}
	idea := createIdea(t, st, "Service mesh sidecar proxy", "Route traffic through sidecars.")
	check := func(step string, i *store.Idea, wantLLM int, wantCalls int64) {
		t.Helper()
		ms, err := e.CNCFMatchesForIdea(context.Background(), i)
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		byLLM := 0
		for _, m := range e.nonHiveCNCF(ms) {
			if m.ByLLM {
				byLLM++
			}
		}
		if len(e.nonHiveCNCF(ms)) != 2 || byLLM != wantLLM || calls.Load() != wantCalls {
			t.Fatalf("%s: matches %+v with %d calls; want 2 non-hive matches, %d by LLM, %d calls", step, ms, calls.Load(), wantLLM, wantCalls)
		}
	}
	check("partial outage", idea, 1, 3)
	updatedAt := storedIdea(t, st, idea.ID).MatchesUpdatedAt
	check("inside the wait", storedIdea(t, st, idea.ID), 1, 3)
	check("failed retry", ageAttempts(t, st, idea.ID), 1, 4)
	if got := storedIdea(t, st, idea.ID).MatchesUpdatedAt; !got.Equal(updatedAt) {
		t.Fatal("failed retry marked the suggestions as changed")
	}
	check("wait restarted", storedIdea(t, st, idea.ID), 1, 4)
	up.Store(true)
	check("recovered", ageAttempts(t, st, idea.ID), 2, 5)
	check("final", ageAttempts(t, st, idea.ID), 2, 5)
}

// TestFallbackCNCFRetryPersistError: a store miss while recording a failed
// retry surfaces as the call's error.
func TestFallbackCNCFRetryPersistError(t *testing.T) {
	st, reg := newFixtures(t)
	cs := cncfTestCatalog(t, []catalog.Project{{Name: "Istio", RepoID: "istio/istio", Description: "Service mesh"}})
	srv, _ := fakeGateway(t, func(string) string { return "" })
	e := &Engine{Store: st, Registry: reg, Catalog: cs, LLM: &LLM{BaseURL: srv.URL + "/v1", Model: "test"}}
	idea := createIdea(t, st, "Service mesh", "A body")
	if _, err := e.CNCFMatchesForIdea(context.Background(), idea); err != nil {
		t.Fatalf("CNCFMatchesForIdea: %v", err)
	}
	aged := ageAttempts(t, st, idea.ID)
	if err := st.Delete(idea.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := e.CNCFMatchesForIdea(context.Background(), aged); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
}

// TestRematchTailIsNotRetried: repos below the rerank cap are lexical by
// design, so later reads do not spend LLM calls on them.
func TestRematchTailIsNotRetried(t *testing.T) {
	st, reg := newFixtures(t)
	seedHiveRepos(t, reg, MaxCNCFCandidates+2)
	srv, calls := fakeGateway(t, func(string) string { return `{"score": 80, "reason": "fits"}` })
	e := &Engine{Store: st, Registry: reg, LLM: &LLM{BaseURL: srv.URL + "/v1", Model: "test"}}
	idea := createIdea(t, st, "Kubernetes multicluster scheduling", "Schedule workloads across clusters.")
	if _, _, _, err := e.RematchIdea(context.Background(), idea, true, nil); err != nil {
		t.Fatalf("RematchIdea: %v", err)
	}
	aged := ageAttempts(t, st, idea.ID)
	before := calls.Load()
	if _, err := e.MatchesForIdea(context.Background(), aged); err != nil {
		t.Fatalf("MatchesForIdea: %v", err)
	}
	if got := calls.Load() - before; got != 0 {
		t.Fatalf("%d LLM calls for repos below the rerank cap, want 0", got)
	}
}
