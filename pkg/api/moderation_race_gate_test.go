package api

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/dibs/pkg/auth"
	"github.com/hivecommons/dibs/pkg/notify"
	"github.com/hivecommons/dibs/pkg/settle"
	"github.com/hivecommons/dibs/pkg/store"
)

// This file is the gate for hivecommons/dibs#800: a handler that checks an
// idea's moderation state on a copy read before the store lock must check it
// again inside Store.Mutate. Every non-GET API route is either raced against
// an admin rejection (moderationRaceCases) or listed with the reason it needs
// no race (moderationRaceExempt); a route in neither fails the gate.

// raceStore runs race once, right before the onWrite-th write (1-based)
// reaches the underlying store. Zero never fires.
type raceStore struct {
	IdeaStore
	onWrite int
	writes  int
	race    func()
}

func (s *raceStore) beforeWrite() {
	s.writes++
	if s.writes == s.onWrite {
		s.race()
	}
}

func (s *raceStore) Mutate(id string, touch bool, fn func(*store.Idea) error) (*store.Idea, error) {
	s.beforeWrite()
	return s.IdeaStore.Mutate(id, touch, fn)
}

func (s *raceStore) Update(idea *store.Idea) error {
	s.beforeWrite()
	return s.IdeaStore.Update(idea)
}

func (s *raceStore) Moderate(id, to, actor, reason string, contentRev int64) (*store.Idea, error) {
	s.beforeWrite()
	return s.IdeaStore.Moderate(id, to, actor, reason, contentRev)
}

// routeRecorder is a ServeMux that remembers what was registered on it.
type routeRecorder struct {
	*http.ServeMux
	patterns []string
}

func (r *routeRecorder) HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request)) {
	r.patterns = append(r.patterns, pattern)
	r.ServeMux.HandleFunc(pattern, h)
}

const (
	raceRepo     = "kubestellar/dibs" // registered, owned by alice
	raceExternal = "outside/project"  // not in the registry
)

// moderationRaceCase is one request by a caller who may act on bob's
// approved idea until an admin rejects it mid-request.
type moderationRaceCase struct {
	name  string
	route string // pattern as registered
	as    string
	body  string // {id} expands to the idea ID; "" skips the body-read race
	write int    // which store write to race; 0 when the route writes no idea
	want  int    // status once the rejection has landed

	status string // seeded lifecycle status
	target string // seeded TargetRepo
	offer  bool   // seed a pending offer to raceRepo
	legacy bool   // server-side settlement (DIBS_GITHUB_TOKEN mode)
}

const decideRoute = "POST /api/repos/{org}/{repo}/decide"

var moderationRaceCases = []moderationRaceCase{
	{name: "offer", route: "POST /api/ideas/{id}/offer", as: "bob",
		body: `{"repoID":"` + raceRepo + `"}`, write: 1, want: http.StatusBadRequest,
		status: store.StatusDraft},
	{name: "offer external", route: "POST /api/ideas/{id}/offer", as: "bob",
		body: `{"repoID":"` + raceExternal + `"}`, write: 1, want: http.StatusBadRequest,
		status: store.StatusDraft},
	{name: "accept", route: decideRoute, as: "alice",
		body: `{"ideaID":"{id}","decision":"accept"}`, write: 1, want: http.StatusNotFound,
		status: store.StatusOffered, offer: true},
	{name: "legacy settle", route: decideRoute, as: "alice",
		body: `{"ideaID":"{id}","decision":"accept"}`, write: 2, want: http.StatusNotFound,
		status: store.StatusOffered, offer: true, legacy: true},
	{name: "decline", route: decideRoute, as: "alice",
		body: `{"ideaID":"{id}","decision":"decline"}`, write: 1, want: http.StatusNotFound,
		status: store.StatusOffered, offer: true},
	{name: "repo pass", route: decideRoute, as: "alice",
		body: `{"ideaID":"{id}","decision":"pass"}`, want: http.StatusNotFound,
		status: store.StatusDraft},
	{name: "launch", route: "POST /api/ideas/{id}/launch", as: "bob",
		body: `{}`, write: 1, want: http.StatusBadRequest,
		status: store.StatusAccepted, target: raceRepo},
	{name: "relaunch", route: "POST /api/ideas/{id}/launch", as: "bob",
		body: `{}`, write: 1, want: http.StatusBadRequest,
		status: store.StatusIssueLaunched, target: raceRepo},
	{name: "confirm issue", route: "POST /api/ideas/{id}/confirm-issue", as: "bob",
		body: `{"issueURL":"https://github.com/` + raceRepo + `/issues/12"}`, write: 1, want: http.StatusBadRequest,
		status: store.StatusIssueLaunched, target: raceRepo},
	{name: "moderate", route: "POST /api/admin/ideas/{id}/moderate", as: "root",
		body: `{"to":"flagged"}`, write: 1, want: http.StatusBadRequest,
		status: store.StatusDraft},

	// The author may still do these to a rejected idea, so they succeed; they
	// must not move it or lift the rejection.
	{name: "edit", route: "PUT /api/ideas/{id}", as: "bob",
		body: `{"title":"Raced","body":"body of Raced","visibility":"public","status":"offered"}`, write: 1, want: http.StatusOK,
		status: store.StatusOffered},
	{name: "ideator pass", route: "POST /api/ideas/{id}/pass", as: "bob",
		body: `{"repoID":"` + raceRepo + `"}`, write: 1, want: http.StatusOK,
		status: store.StatusDraft},
	{name: "matches seen", route: "POST /api/ideas/{id}/matches/seen", as: "bob",
		write: 1, want: http.StatusOK,
		status: store.StatusDraft},
}

// moderationRaceExempt lists the non-GET routes with nothing to race.
var moderationRaceExempt = map[string]string{
	"POST /api/ideas":                                     "creates an idea; there is no earlier copy to go stale",
	"DELETE /api/ideas/{id}":                              "authors may delete an idea in any moderation state",
	"POST /api/admin/ideas/{id}/rematch":                  "writes only the match cache, which the engine binds to UpdatedAt inside the store lock",
	"POST /api/intake":                                    "writes no idea",
	"POST /api/intake/audio":                              "writes no idea",
	"PUT /api/intake/audio/{id}/chunks/{n}":               "writes no idea",
	"POST /api/intake/audio/{id}/finish":                  "writes no idea",
	"DELETE /api/intake/audio/{id}":                       "writes no idea",
	"PUT /api/repos/{org}/{repo}":                         "writes no idea",
	"POST /api/repos/{org}/{repo}/register":               "registers a repo; writes no idea",
	"POST /api/admin/registrations/{org}/{repo}/moderate": "writes no idea",
	"POST /api/notifications/read":                        "writes no idea",
	"POST /api/refine":                                    "writes no idea",
	"POST /api/agent-tokens":                              "writes no idea",
	"DELETE /api/agent-tokens/{id}":                       "writes no idea",
	"DELETE /api/admin/agent-tokens/{id}":                 "writes no idea",
}

// TestModerationRaceGateCoversEveryWriteRoute fails when a non-GET route is
// registered without a race case or an exemption, and when an entry names a
// route that no longer exists.
func TestModerationRaceGateCoversEveryWriteRoute(t *testing.T) {
	unregistered := map[string]bool{}
	for _, c := range moderationRaceCases {
		if _, dup := moderationRaceExempt[c.route]; dup {
			t.Errorf("%s is both raced and exempt", c.route)
		}
		unregistered[c.route] = true
	}
	for route := range moderationRaceExempt {
		unregistered[route] = true
	}

	rec := &routeRecorder{ServeMux: http.NewServeMux()}
	(&API{}).Register(rec, "")
	sort.Strings(rec.patterns)
	for _, route := range rec.patterns {
		if strings.HasPrefix(route, "GET ") {
			continue
		}
		if !unregistered[route] {
			t.Errorf("%s has no entry: add it to moderationRaceCases, or to moderationRaceExempt with a reason", route)
		}
		delete(unregistered, route)
	}
	for route := range unregistered {
		t.Errorf("%s is listed but not registered", route)
	}
}

// TestModerationRejectionMidRequestHoldsIdea rejects the idea in each window
// a write route has — while the client is still sending the body, and right
// before the write takes the store lock — and asserts the request leaves the
// stored idea exactly where the rejection put it.
func TestModerationRejectionMidRequestHoldsIdea(t *testing.T) {
	for _, c := range moderationRaceCases {
		if c.body == "" && c.write == 0 {
			t.Errorf("%s races nothing: set body or write", c.name)
		}
		if c.body != "" {
			t.Run(c.name+"/during body read", func(t *testing.T) { runModerationRace(t, c, 0) })
		}
		if c.write > 0 {
			t.Run(c.name+"/before write", func(t *testing.T) { runModerationRace(t, c, c.write) })
		}
	}
}

// runModerationRace runs c with the rejection landing right before store
// write number onWrite, or during the body read when onWrite is 0.
func runModerationRace(t *testing.T, c moderationRaceCase, onWrite int) {
	t.Setenv("DIBS_ADMINS", "root")
	a, mux := newAPIFixture(t)
	if c.legacy {
		a.Settler = &settle.Settler{GitHub: &settle.Fake{}}
	}
	idea := mustCreate(t, a, "bob", "Raced", store.VisibilityPublic, c.status)
	if c.offer {
		seedPendingOffer(t, a.Store, idea.ID, raceRepo, time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC))
	}
	if _, err := a.Store.Mutate(idea.ID, false, func(i *store.Idea) error {
		i.TargetRepo = c.target
		return nil
	}); err != nil {
		t.Fatalf("seed target: %v", err)
	}

	real := a.Store
	var rejected *store.Idea
	reject := func() { rejected = rejectIdea(t, real, idea.ID) }
	a.Store = &raceStore{IdeaStore: real, onWrite: onWrite, race: reject}

	method, path, _ := strings.Cut(c.route, " ")
	org, repo, _ := strings.Cut(raceRepo, "/")
	path = strings.NewReplacer("{id}", idea.ID, "{org}", org, "{repo}", repo).Replace(path)
	body := &racingBody{remaining: strings.ReplaceAll(c.body, "{id}", idea.ID), fn: func() {}}
	if onWrite == 0 {
		body.fn = reject
	}
	req := httptest.NewRequest(method, path, body)
	req = req.WithContext(auth.WithIdentity(req.Context(), ident(c.as)))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rejected == nil {
		t.Fatalf("the rejection never ran: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Code != c.want {
		t.Errorf("status=%d body=%s, want %d", rec.Code, rec.Body.String(), c.want)
	}
	got, err := real.Get(idea.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !reflect.DeepEqual(withoutAuthorNotes(got), withoutAuthorNotes(rejected)) {
		t.Errorf("a rejected idea moved:\n got %+v\nwant %+v", got, rejected)
	}
}

// TestContentEditRacingRejectionReturnsToReview: unlike the no-op edit in
// moderationRaceCases, an edit that changes the content sends the rejected
// idea back to review as a new revision. It must not restore the approval the
// handler read before the rejection.
func TestContentEditRacingRejectionReturnsToReview(t *testing.T) {
	a, mux := newAPIFixture(t)
	idea := mustCreate(t, a, "bob", "Raced", store.VisibilityPublic, store.StatusDraft)
	real := a.Store
	var rejected *store.Idea
	a.Store = &raceStore{IdeaStore: real, onWrite: 1, race: func() { rejected = rejectIdea(t, real, idea.ID) }}

	rec := do(t, mux, ident("bob"), "PUT", "/api/ideas/"+idea.ID, `{"title":"Raced, revised","body":"new body","visibility":"public"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s, want 200", rec.Code, rec.Body.String())
	}
	if rejected == nil {
		t.Fatal("the rejection never ran")
	}
	got, err := real.Get(idea.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Title != "Raced, revised" || got.Body != "new body" {
		t.Errorf("edit was not stored: title=%q body=%q", got.Title, got.Body)
	}
	if got.ModerationState != store.ModerationPending || got.ContentRev != rejected.ContentRev+1 {
		t.Errorf("moderation=%s rev=%d, want pending rev %d", got.ModerationState, got.ContentRev, rejected.ContentRev+1)
	}
	if !reflect.DeepEqual(got.Reviews, rejected.Reviews) {
		t.Errorf("review history changed:\n got %+v\nwant %+v", got.Reviews, rejected.Reviews)
	}
}

// rejectIdea takes an approved idea to rejected the way an admin does
// (approved → flagged → rejected) and returns the stored result.
func rejectIdea(t *testing.T, st IdeaStore, id string) *store.Idea {
	t.Helper()
	for _, to := range []string{store.ModerationFlagged, store.ModerationRejected} {
		if _, err := st.Moderate(id, to, "root", "spam", 0); err != nil {
			t.Fatalf("moderate to %s: %v", to, err)
		}
	}
	idea, err := st.Get(id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	return idea
}

// withoutAuthorNotes drops the fields an author may still change on a
// rejected idea: none of them moves it or exposes it.
func withoutAuthorNotes(idea *store.Idea) store.Idea {
	cp := *idea
	cp.UpdatedAt = time.Time{}
	cp.PassedRepos = nil
	cp.SuggestionsSeenAt = time.Time{}
	return cp
}

// rejectAfterFirstWrite rejects the idea as soon as the first write commits.
type rejectAfterFirstWrite struct {
	IdeaStore
	reject func()
}

func (s *rejectAfterFirstWrite) Mutate(id string, touch bool, fn func(*store.Idea) error) (*store.Idea, error) {
	updated, err := s.IdeaStore.Mutate(id, touch, fn)
	if s.reject != nil {
		s.reject()
		s.reject = nil
	}
	return updated, err
}

// TestLegacySettleFilesNoIssueForRejectedIdea: in token mode an idea rejected
// between the accept and the GitHub call must not be published as an issue. The
// accept itself has committed, so its author is still told.
func TestLegacySettleFilesNoIssueForRejectedIdea(t *testing.T) {
	a, mux := newAPIFixture(t)
	fake := &settle.Fake{}
	a.Settler = &settle.Settler{GitHub: fake}
	ntf, err := notify.New(t.TempDir())
	if err != nil {
		t.Fatalf("notify.New: %v", err)
	}
	a.Notify = ntf
	idea := mustCreate(t, a, "bob", "Raced", store.VisibilityPublic, store.StatusDraft)
	real := a.Store
	a.Store = &rejectAfterFirstWrite{IdeaStore: real, reject: func() { rejectIdea(t, real, idea.ID) }}

	rec := do(t, mux, ident("alice"), "POST", "/api/repos/"+raceRepo+"/decide", `{"ideaID":"`+idea.ID+`","decision":"accept"}`)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status=%d body=%s, want 404", rec.Code, rec.Body.String())
	}
	if len(fake.Issues) != 0 {
		t.Errorf("filed %d GitHub issues for a rejected idea, want 0", len(fake.Issues))
	}
	if got := ntf.ListByUser("bob", true); len(got) != 1 || got[0].Kind != notify.KindAccepted {
		t.Errorf("author notifications = %+v, want one %q", got, notify.KindAccepted)
	}
}
