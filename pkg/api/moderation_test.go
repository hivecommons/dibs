package api

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/hivecommons/dibs/pkg/auth"
	"github.com/hivecommons/dibs/pkg/store"
)

// moderate posts an admin moderation decision as root.
func moderate(t *testing.T, mux *http.ServeMux, id, to, reason string, rev int64) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, mux, ident("root"), "POST", "/api/admin/ideas/"+id+"/moderate",
		`{"to":"`+to+`","reason":"`+reason+`","contentRev":`+strconv.FormatInt(rev, 10)+`}`)
}

// createPending lists an idea through the HTTP path the UI uses: it starts
// pending moderation review.
func createPending(t *testing.T, mux *http.ServeMux, author, title, visibility string) *store.Idea {
	t.Helper()
	rec := do(t, mux, ident(author), "POST", "/api/ideas",
		`{"title":"`+title+`","body":"body of `+title+`","visibility":"`+visibility+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create %s: %d %s", title, rec.Code, rec.Body.String())
	}
	idea := decodeBody[store.Idea](t, rec)
	if idea.ModerationState != store.ModerationPending {
		t.Fatalf("created idea moderation = %q, want pending", idea.ModerationState)
	}
	return &idea
}

// TestCreateIdeaStartsPendingHiddenFromOthers: a fresh idea is pending, so
// it is absent from public discovery and reads as 404 to strangers — the
// same not-found as an inaccessible private idea — while the author and an
// admin still see it.
func TestCreateIdeaStartsPendingHiddenFromOthers(t *testing.T) {
	t.Setenv("DIBS_ADMINS", "root")
	_, mux := newAPIFixture(t)
	idea := createPending(t, mux, "bob", "Fresh idea", store.VisibilityPublic)

	// Public discovery: empty.
	rec := do(t, mux, ident("carol"), "GET", "/api/ideas?scope=public", "")
	if got := decodeBody[[]store.Idea](t, rec); len(got) != 0 {
		t.Fatalf("public listing shows a pending idea: %+v", got)
	}
	// The author still sees it, with its state.
	rec = do(t, mux, ident("bob"), "GET", "/api/ideas", "")
	if got := decodeBody[[]store.Idea](t, rec); len(got) != 1 || got[0].ModerationState != store.ModerationPending {
		t.Fatalf("author's own listing = %+v, want the pending idea", got)
	}
	// A stranger's direct read: 404, not 403 — existence must not leak.
	if rec := do(t, mux, ident("carol"), "GET", "/api/ideas/"+idea.ID, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("stranger reading pending public idea: %d, want 404", rec.Code)
	}
	// An admin can read it for review.
	if rec := do(t, mux, ident("root"), "GET", "/api/ideas/"+idea.ID, ""); rec.Code != http.StatusOK {
		t.Fatalf("admin reading pending idea: %d, want 200", rec.Code)
	}
	// Author writes still work (revise or delete are the author's moves).
	if rec := do(t, mux, ident("bob"), "DELETE", "/api/ideas/"+idea.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("author deleting pending idea: %d, want 204", rec.Code)
	}
}

// TestModerateApproveFlow: an admin approval publishes the idea everywhere
// the author expects, and records the review trail.
func TestModerateApproveFlow(t *testing.T) {
	t.Setenv("DIBS_ADMINS", "root")
	_, mux := newAPIFixture(t)
	idea := createPending(t, mux, "bob", "Publishable", store.VisibilityPublic)

	rec := moderate(t, mux, idea.ID, store.ModerationApproved, "looks good", idea.ContentRev)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", rec.Code, rec.Body.String())
	}
	updated := decodeBody[store.Idea](t, rec)
	if updated.ModerationState != store.ModerationApproved || len(updated.Reviews) != 1 {
		t.Fatalf("approved idea = %+v", updated)
	}
	if updated.Reviews[0].Reason != "looks good" || updated.Reviews[0].Actor != "root" {
		t.Fatalf("review event = %+v", updated.Reviews[0])
	}

	// Now publicly readable and listed.
	if rec := do(t, mux, ident("carol"), "GET", "/api/ideas/"+idea.ID, ""); rec.Code != http.StatusOK {
		t.Fatalf("stranger reading approved idea: %d, want 200", rec.Code)
	}
	rec = do(t, mux, ident("carol"), "GET", "/api/ideas?scope=public", "")
	if got := decodeBody[[]store.Idea](t, rec); len(got) != 1 || got[0].ID != idea.ID {
		t.Fatalf("public listing after approval = %+v", got)
	}

	// The review trail is author-visible but stripped for other viewers.
	rec = do(t, mux, ident("bob"), "GET", "/api/ideas/"+idea.ID, "")
	if got := decodeBody[store.Idea](t, rec); len(got.Reviews) != 1 {
		t.Fatalf("author must see the review trail: %+v", got.Reviews)
	}
	rec = do(t, mux, ident("carol"), "GET", "/api/ideas/"+idea.ID, "")
	if got := decodeBody[store.Idea](t, rec); len(got.Reviews) != 0 {
		t.Fatalf("stranger must not see the review trail: %+v", got.Reviews)
	}
}

// TestModerateRejectsNonAdmins: only DIBS_ADMINS can moderate.
func TestModerateRejectsNonAdmins(t *testing.T) {
	t.Setenv("DIBS_ADMINS", "root")
	_, mux := newAPIFixture(t)
	idea := createPending(t, mux, "bob", "Guarded", store.VisibilityPublic)
	for _, id := range []*auth.Identity{ident("bob"), nil} {
		rec := do(t, mux, id, "POST", "/api/admin/ideas/"+idea.ID+"/moderate", `{"to":"approved","contentRev":0}`)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("moderate as %v: %d, want 403", id, rec.Code)
		}
	}
}

// TestModerateValidation: bad target state, unknown idea, stale revision,
// and an illegal transition each get their own response.
func TestModerateValidation(t *testing.T) {
	t.Setenv("DIBS_ADMINS", "root")
	_, mux := newAPIFixture(t)
	idea := createPending(t, mux, "bob", "Edge cases", store.VisibilityPublic)

	if rec := moderate(t, mux, idea.ID, "bogus", "", 0); rec.Code != http.StatusBadRequest {
		t.Fatalf("bogus target: %d, want 400", rec.Code)
	}
	if rec := moderate(t, mux, "nosuchidea", store.ModerationApproved, "", 0); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown idea: %d, want 404", rec.Code)
	}
	// A revision the idea does not have: the author edited since.
	if rec := moderate(t, mux, idea.ID, store.ModerationApproved, "", 7); rec.Code != http.StatusConflict {
		t.Fatalf("stale revision: %d, want 409", rec.Code)
	}
	// Approve, then try an illegal direct move to rejected.
	if rec := moderate(t, mux, idea.ID, store.ModerationApproved, "", 0); rec.Code != http.StatusOK {
		t.Fatalf("approve: %d", rec.Code)
	}
	if rec := moderate(t, mux, idea.ID, store.ModerationRejected, "spam", 0); rec.Code != http.StatusBadRequest {
		t.Fatalf("approved → rejected: %d, want 400", rec.Code)
	}
	// Malformed JSON body.
	rec := do(t, mux, ident("root"), "POST", "/api/admin/ideas/"+idea.ID+"/moderate", "{not json")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed body: %d, want 400", rec.Code)
	}
}

// TestModerateStaleAfterAuthorEdit: an author edit bumps the revision and
// returns the idea to pending; a decision naming the old revision is 409.
func TestModerateStaleAfterAuthorEdit(t *testing.T) {
	t.Setenv("DIBS_ADMINS", "root")
	_, mux := newAPIFixture(t)
	idea := createPending(t, mux, "bob", "Racy", store.VisibilityPublic)
	if rec := moderate(t, mux, idea.ID, store.ModerationApproved, "", 0); rec.Code != http.StatusOK {
		t.Fatalf("approve: %d", rec.Code)
	}
	rec := do(t, mux, ident("bob"), "PUT", "/api/ideas/"+idea.ID,
		`{"title":"Racy v2","body":"body of Racy","visibility":"public"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("edit: %d %s", rec.Code, rec.Body.String())
	}
	edited := decodeBody[store.Idea](t, rec)
	if edited.ModerationState != store.ModerationPending || edited.ContentRev != 1 {
		t.Fatalf("edit: state=%q rev=%d, want pending/1", edited.ModerationState, edited.ContentRev)
	}
	// The pre-edit decision no longer describes the content.
	if rec := moderate(t, mux, idea.ID, store.ModerationApproved, "", 0); rec.Code != http.StatusConflict {
		t.Fatalf("stale decision: %d, want 409", rec.Code)
	}
	// The public listing dropped it again.
	rec = do(t, mux, ident("carol"), "GET", "/api/ideas?scope=public", "")
	if got := decodeBody[[]store.Idea](t, rec); len(got) != 0 {
		t.Fatalf("public listing after edit = %+v, want empty", got)
	}
}

// TestRejectedAuthorFlow: the author sees the rejection reason, can revise
// (which reopens review), and an admin can re-approve or explicitly reopen.
func TestRejectedAuthorFlow(t *testing.T) {
	t.Setenv("DIBS_ADMINS", "root")
	_, mux := newAPIFixture(t)
	idea := createPending(t, mux, "bob", "Not a fit", store.VisibilityPublic)
	if rec := moderate(t, mux, idea.ID, store.ModerationRejected, "duplicate of 12", 0); rec.Code != http.StatusOK {
		t.Fatalf("reject: %d", rec.Code)
	}

	// The author reads the reason and revises.
	rec := do(t, mux, ident("bob"), "GET", "/api/ideas/"+idea.ID, "")
	got := decodeBody[store.Idea](t, rec)
	if len(got.Reviews) != 1 || got.Reviews[0].Reason != "duplicate of 12" {
		t.Fatalf("author review view = %+v", got.Reviews)
	}
	rec = do(t, mux, ident("bob"), "PUT", "/api/ideas/"+idea.ID,
		`{"title":"Not a fit, revised","body":"narrower scope","visibility":"public"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("revise rejected idea: %d", rec.Code)
	}
	if revised := decodeBody[store.Idea](t, rec); revised.ModerationState != store.ModerationPending {
		t.Fatalf("revised rejected idea = %q, want pending", revised.ModerationState)
	}
	// The admin re-approves the fresh revision.
	if rec := moderate(t, mux, idea.ID, store.ModerationApproved, "", 1); rec.Code != http.StatusOK {
		t.Fatalf("re-approve: %d", rec.Code)
	}
	// And an admin can reopen a rejection to pending on appeal.
	idea2 := createPending(t, mux, "bob", "Appeal me", store.VisibilityPublic)
	moderate(t, mux, idea2.ID, store.ModerationApproved, "", 0)
	moderate(t, mux, idea2.ID, store.ModerationFlagged, "reported", 0)
	moderate(t, mux, idea2.ID, store.ModerationRejected, "spam", 0)
	if rec := moderate(t, mux, idea2.ID, store.ModerationPending, "appeal accepted", 0); rec.Code != http.StatusOK {
		t.Fatalf("reopen: %d", rec.Code)
	}
	if got := decodeBody[store.Idea](t, rec); got.ModerationState != store.ModerationPending {
		t.Fatalf("reopened = %q, want pending", got.ModerationState)
	}
}

// TestDownstreamWritesBlockedWhilePending: a suppressed idea makes no
// offers, gets no matching, and cannot launch or settle.
func TestDownstreamWritesBlockedWhilePending(t *testing.T) {
	a, mux := newAPIFixture(t)
	idea := createPending(t, mux, "bob", "Grounded", store.VisibilityPublic)

	// Set a target and status so only the moderation gate can reject.
	if _, err := a.Store.Mutate(idea.ID, true, func(i *store.Idea) error {
		i.Status = store.StatusOffered
		i.TargetRepo = "kubestellar/dibs"
		return nil
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	if rec := do(t, mux, ident("bob"), "POST", "/api/ideas/"+idea.ID+"/offer", `{"repoID":"kubestellar/dibs"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("offer while pending: %d, want 400", rec.Code)
	}
	if rec := do(t, mux, ident("bob"), "GET", "/api/ideas/"+idea.ID+"/matches", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("matches while pending: %d, want 400", rec.Code)
	}
	if rec := do(t, mux, ident("bob"), "POST", "/api/ideas/"+idea.ID+"/launch", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("launch while pending: %d, want 400", rec.Code)
	}
	if rec := do(t, mux, ident("bob"), "POST", "/api/ideas/"+idea.ID+"/confirm-issue",
		`{"issueURL":"https://github.com/kubestellar/dibs/issues/1"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("confirm while pending: %d, want 400", rec.Code)
	}

	// A rejected idea is blocked too, with the revise hint.
	t.Setenv("DIBS_ADMINS", "root")
	if rec := moderate(t, mux, idea.ID, store.ModerationRejected, "spam", 0); rec.Code != http.StatusOK {
		t.Fatalf("reject: %d", rec.Code)
	}
	rec := do(t, mux, ident("bob"), "POST", "/api/ideas/"+idea.ID+"/offer", `{"repoID":"kubestellar/dibs"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("offer while rejected: %d, want 400", rec.Code)
	}
	if body := decodeBody[map[string]string](t, rec); body["error"] != "idea was rejected by moderation — revise it to request a new review" {
		t.Fatalf("rejected offer error = %q", body["error"])
	}
}

// TestRepoFeedAndDecideGate: a repo owner neither sees nor decides a
// suppressed idea; approval restores the offer to the feed.
func TestRepoFeedAndDecideGate(t *testing.T) {
	a, mux := newAPIFixture(t)
	idea := createPending(t, mux, "bob", "Offered but hidden", store.VisibilityPublic)
	// Seed a pending offer to alice's repo directly: the HTTP offer path is
	// moderation-blocked, but a pre-moderation offer must not leak either.
	if _, err := a.Store.Mutate(idea.ID, true, func(i *store.Idea) error {
		i.Status = store.StatusOffered
		i.Offers = []store.Offer{{RepoID: "kubestellar/dibs", Status: store.OfferPending}}
		return nil
	}); err != nil {
		t.Fatalf("seed offer: %v", err)
	}

	rec := do(t, mux, ident("alice"), "GET", "/api/repos/kubestellar/dibs/feed", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("feed: %d", rec.Code)
	}
	feed := decodeBody[map[string]any](t, rec)
	if n := len(feed["offers"].([]any)); n != 0 {
		t.Fatalf("repo feed offers = %d, want 0 while suppressed", n)
	}

	// Deciding on the suppressed idea is a 404 for the repo owner.
	for _, decision := range []string{"accept", "decline", "pass"} {
		rec = do(t, mux, ident("alice"), "POST", "/api/repos/kubestellar/dibs/decide",
			`{"ideaID":"`+idea.ID+`","decision":"`+decision+`"}`)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("decide %s on suppressed idea: %d, want 404", decision, rec.Code)
		}
	}

	// Approval brings the offer back.
	t.Setenv("DIBS_ADMINS", "root")
	if rec := moderate(t, mux, idea.ID, store.ModerationApproved, "", 0); rec.Code != http.StatusOK {
		t.Fatalf("approve: %d", rec.Code)
	}
	rec = do(t, mux, ident("alice"), "GET", "/api/repos/kubestellar/dibs/feed", "")
	feed = decodeBody[map[string]any](t, rec)
	if n := len(feed["offers"].([]any)); n != 1 {
		t.Fatalf("repo feed offers after approval = %d, want 1", n)
	}
}

// TestDerivedFeedsExcludeSuppressed: market surfaces, the credit wall, the
// leaderboard, and the repo stats skip suppressed ideas, and count them
// again once approved.
func TestDerivedFeedsExcludeSuppressed(t *testing.T) {
	a, mux := newAPIFixture(t)
	// The public surfaces live on the server's root mux; mount them here
	// like market_symbol_test.go does.
	mux.HandleFunc("GET /api/board", a.HandleBoard)
	mux.HandleFunc("GET /api/credits", a.HandleCredits)
	mux.HandleFunc("GET /api/stats", a.HandleStats)
	mux.HandleFunc("GET /api/leaderboard", a.HandleLeaderboard)
	idea := createPending(t, mux, "bob", "Invisible", store.VisibilityPublic)
	// Settle it directly: even a settled idea leaves the public wall while
	// quarantined.
	if _, err := a.Store.Mutate(idea.ID, true, func(i *store.Idea) error {
		i.Status = store.StatusSettled
		i.TargetRepo = "kubestellar/dibs"
		i.IssueURL = "https://github.com/kubestellar/dibs/issues/9"
		return nil
	}); err != nil {
		t.Fatalf("settle: %v", err)
	}

	counts := func() (board, credits, stats, leaders int) {
		rec := do(t, mux, nil, "GET", "/api/board", "")
		for _, r := range decodeBody[map[string]any](t, rec)["board"].([]any) {
			if r.(map[string]any)["id"] == idea.ID {
				board++
			}
		}
		rec = do(t, mux, nil, "GET", "/api/credits", "")
		for _, c := range decodeBody[map[string]any](t, rec)["credits"].([]any) {
			if c.(map[string]any)["title"] == idea.Title {
				credits++
			}
		}
		rec = do(t, mux, nil, "GET", "/api/stats", "")
		stats = int(decodeBody[map[string]any](t, rec)["listed"].(float64))
		rec = do(t, mux, nil, "GET", "/api/leaderboard", "")
		for _, l := range decodeBody[map[string]any](t, rec)["leaderboard"].([]any) {
			if l.(map[string]any)["author"] == idea.Author {
				leaders++
			}
		}
		return
	}
	b, c, s, l := counts()
	if b != 0 || c != 0 || s != 0 || l != 0 {
		t.Fatalf("suppressed settled idea surfaced: board=%d credits=%d listed=%d leaderboard=%d", b, c, s, l)
	}

	t.Setenv("DIBS_ADMINS", "root")
	if rec := moderate(t, mux, idea.ID, store.ModerationApproved, "", 0); rec.Code != http.StatusOK {
		t.Fatalf("approve: %d", rec.Code)
	}
	b, c, s, l = counts()
	if b != 1 || c != 1 || s != 1 || l != 1 {
		t.Fatalf("approved settled idea missing: board=%d credits=%d listed=%d leaderboard=%d", b, c, s, l)
	}
}

// TestAdminIdeasModerationFilter: the admin review queue narrows by state
// and carries the moderation fields.
func TestAdminIdeasModerationFilter(t *testing.T) {
	t.Setenv("DIBS_ADMINS", "root")
	_, mux := newAPIFixture(t)
	pending := createPending(t, mux, "bob", "In review", store.VisibilityPublic)
	approved := createPending(t, mux, "bob", "Cleared", store.VisibilityPublic)
	if rec := moderate(t, mux, approved.ID, store.ModerationApproved, "fine", 0); rec.Code != http.StatusOK {
		t.Fatalf("approve: %d", rec.Code)
	}

	rec := do(t, mux, ident("root"), "GET", "/api/admin/ideas?moderation=pending", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("filter: %d", rec.Code)
	}
	got := decodeBody[[]adminIdea](t, rec)
	if len(got) != 1 || got[0].ID != pending.ID {
		t.Fatalf("pending queue = %+v", got)
	}
	if got[0].ModerationState != store.ModerationPending || got[0].ContentRev != 0 {
		t.Fatalf("queue row missing moderation fields: %+v", got[0])
	}

	rec = do(t, mux, ident("root"), "GET", "/api/admin/ideas?moderation=approved", "")
	got = decodeBody[[]adminIdea](t, rec)
	if len(got) != 1 || got[0].ID != approved.ID || len(got[0].Reviews) != 1 {
		t.Fatalf("approved queue = %+v", got)
	}
	if rec := do(t, mux, ident("root"), "GET", "/api/admin/ideas?moderation=bogus", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bogus filter: %d, want 400", rec.Code)
	}
	// Unfiltered: everything, with state.
	rec = do(t, mux, ident("root"), "GET", "/api/admin/ideas", "")
	if got := decodeBody[[]adminIdea](t, rec); len(got) != 2 {
		t.Fatalf("admin listing = %d ideas, want 2", len(got))
	}
}

// TestModerationNotice messages: the author-facing text for each decision.
func TestModerationNotice(t *testing.T) {
	idea := &store.Idea{Title: "T", Visibility: store.VisibilityPublic, Reviews: []store.ReviewEvent{{To: store.ModerationApproved}}}
	if got := moderationNotice(idea, store.ModerationApproved); !strings.Contains(got, "approved") {
		t.Fatalf("approved notice = %q", got)
	}
	if got := moderationNotice(idea, store.ModerationApproved); !strings.Contains(got, "now listed") {
		t.Fatalf("public approved notice = %q, want it to say the idea is listed", got)
	}
	// A private idea stays private on approval: the notice must not claim
	// it is listed, and must say it stays private.
	priv := &store.Idea{Title: "T", Visibility: store.VisibilityPrivate, Reviews: []store.ReviewEvent{{To: store.ModerationApproved}}}
	if got := moderationNotice(priv, store.ModerationApproved); strings.Contains(got, "listed") || !strings.Contains(got, "approved") || !strings.Contains(got, "stays private") {
		t.Fatalf("private approved notice = %q", got)
	}
	idea = &store.Idea{Title: "T", Reviews: []store.ReviewEvent{{To: store.ModerationFlagged, Reason: "reports"}}}
	if got := moderationNotice(idea, store.ModerationFlagged); !strings.Contains(got, "reports") || !strings.Contains(got, "revise") {
		t.Fatalf("flagged notice = %q", got)
	}
	idea = &store.Idea{Title: "T", Reviews: []store.ReviewEvent{{To: store.ModerationRejected}}}
	if got := moderationNotice(idea, store.ModerationRejected); !strings.Contains(got, "rejected") {
		t.Fatalf("rejected notice = %q", got)
	}
	idea = &store.Idea{Title: "T", Reviews: []store.ReviewEvent{{To: store.ModerationPending}}}
	if got := moderationNotice(idea, store.ModerationPending); !strings.Contains(got, "reopened") {
		t.Fatalf("pending notice = %q", got)
	}
	// No event, or the last event disagrees with the request: silent.
	if got := moderationNotice(&store.Idea{Title: "T"}, store.ModerationApproved); got != "" {
		t.Fatalf("no-event notice = %q, want empty", got)
	}
	idea = &store.Idea{Title: "T", Reviews: []store.ReviewEvent{{To: store.ModerationRejected}}}
	if got := moderationNotice(idea, store.ModerationApproved); got != "" {
		t.Fatalf("mismatched notice = %q, want empty", got)
	}
}
