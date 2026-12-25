package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hivecommons/dibs/pkg/auth"
	"github.com/hivecommons/dibs/pkg/store"
)

// racingBody is a request body whose first Read runs fn: whatever fn
// commits lands in the window between handleUpdateIdea's loadAuthorized
// and its write, which is exactly the mid-request race pinned here
// (hivecommons/dibs#765).
type racingBody struct {
	remaining string
	armed     bool
	fn        func()
}

func (b *racingBody) Read(p []byte) (int, error) {
	if !b.armed {
		b.armed = true
		b.fn()
	}
	if b.remaining == "" {
		return 0, io.EOF
	}
	n := copy(p, b.remaining)
	b.remaining = b.remaining[n:]
	return n, nil
}

// TestUpdateIdeaKeepsConcurrentDeclineAndRematch: the author's PUT loads
// the idea, then reads the request body. While the client is still
// sending, a repo owner declines the offer and a rematch commits fresh
// matches. The title-preserving PUT must apply the edit to the stored
// record without undoing either: the client's echoed "offered" status
// must not resurrect the declined offer, and the stale match lists must
// not revert the fresh ones (hivecommons/dibs#765).
func TestUpdateIdeaKeepsConcurrentDeclineAndRematch(t *testing.T) {
	now := time.Date(2026, 12, 25, 7, 0, 0, 0, time.UTC)
	freshAt := now.Add(2 * time.Minute)
	a, mux := newAPIFixture(t)
	idea := mustCreate(t, a, "bob", "Raced edit", store.VisibilityPublic, store.StatusOffered)
	seedPendingOffer(t, a.Store, idea.ID, "kubestellar/dibs", now)
	// The copy the handler loads carries the PREVIOUS rematch's cached
	// matches; the mid-request rematch below replaces them.
	if _, err := a.Store.Mutate(idea.ID, false, func(i *store.Idea) error {
		i.Matches = []store.Match{{RepoID: "org/other", Score: 1}}
		i.MatchesUpdatedAt = now
		return nil
	}); err != nil {
		t.Fatalf("seed stale matches: %v", err)
	}

	real := a.Store
	race := func() {
		if _, err := real.Mutate(idea.ID, true, func(i *store.Idea) error {
			o := i.OfferTo("kubestellar/dibs")
			o.Status = store.OfferDeclined
			o.DecidedAt = &now
			return i.TransitionTo(store.StatusDeclined, "decline")
		}); err != nil {
			t.Errorf("concurrent decline: %v", err)
		}
		if _, err := real.Mutate(idea.ID, false, func(i *store.Idea) error {
			i.TLDR = "fresh rematch tldr"
			i.Matches = []store.Match{{RepoID: "kubestellar/dibs", Score: 9}}
			i.CNCFMatches = []store.CNCFMatch{{Name: "fresh", RepoID: "cncf/project"}}
			i.MatchesUpdatedAt = freshAt
			return nil
		}); err != nil {
			t.Errorf("concurrent rematch: %v", err)
		}
	}
	body := `{"title":"Raced edit","body":"body of Raced edit","visibility":"public","status":"offered"}`
	req := httptest.NewRequest("PUT", "/api/ideas/"+idea.ID, &racingBody{remaining: body, fn: race})
	req = req.WithContext(auth.WithIdentity(req.Context(), ident("bob")))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("raced PUT: status=%d body=%s, want 200", rec.Code, rec.Body.String())
	}
	// The response reports the record as stored, decline included.
	if resp := decodeBody[store.Idea](t, rec); resp.Status != store.StatusDeclined {
		t.Fatalf("raced PUT response status=%s, want declined", resp.Status)
	}

	got, err := real.Get(idea.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status != store.StatusDeclined {
		t.Fatalf("echoed status resurrected the decline: status=%s", got.Status)
	}
	if o := got.OfferTo("kubestellar/dibs"); o == nil || o.Status != store.OfferDeclined {
		t.Fatalf("offer after raced PUT = %+v, want declined", o)
	}
	if len(got.Matches) != 1 || got.Matches[0].RepoID != "kubestellar/dibs" {
		t.Fatalf("stale matches reverted the rematch: %+v", got.Matches)
	}
	if len(got.CNCFMatches) != 1 || got.CNCFMatches[0].Name != "fresh" {
		t.Fatalf("stale CNCF matches reverted the rematch: %+v", got.CNCFMatches)
	}
	if !got.MatchesUpdatedAt.Equal(freshAt) || got.TLDR != "fresh rematch tldr" {
		t.Fatalf("match cache after raced PUT: tldr=%q at=%v", got.TLDR, got.MatchesUpdatedAt)
	}
}
