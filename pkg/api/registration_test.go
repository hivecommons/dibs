package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hivecommons/dibs/pkg/match"
	"github.com/hivecommons/dibs/pkg/notify"
	"github.com/hivecommons/dibs/pkg/ratelimit"
	"github.com/hivecommons/dibs/pkg/registry"
	"github.com/hivecommons/dibs/pkg/settle"
	"github.com/hivecommons/dibs/pkg/store"
)

// regProof is an in-memory registration proof: owners names the identity
// each repo's .dibs.yml carries, errs pins a read error per repo.
type regProof struct {
	owners map[string]string
	errs   map[string]error
}

func (p *regProof) ReadProof(_ context.Context, repoID string) (string, error) {
	if err, ok := p.errs[repoID]; ok {
		return "", err
	}
	return p.owners[repoID], nil
}

// registerFixture wires a fake proof naming bob for outside/project (and
// for the fixture's hive-managed repo, so the "already managed" refusal is
// reachable: the handler verifies the proof before recording anything).
func registerFixture(t *testing.T) (*API, *http.ServeMux) {
	t.Helper()
	a, mux := newAPIFixture(t)
	a.Proof = &regProof{owners: map[string]string{
		"outside/project":  "bob",
		"kubestellar/dibs": "bob",
	}}
	return a, mux
}

func listedRepoIDs(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	repos := decodeBody[[]registry.RepoProfile](t, rec)
	ids := make([]string, 0, len(repos))
	for _, rp := range repos {
		ids = append(ids, rp.RepoID)
	}
	return ids
}

func TestRegisterRepoFlow(t *testing.T) {
	t.Setenv("DIBS_ADMINS", "root")
	a, mux := registerFixture(t)
	ntf, err := notify.New(t.TempDir())
	if err != nil {
		t.Fatalf("notify.New: %v", err)
	}
	a.Notify = ntf

	// A repo whose proof names someone else is refused.
	rec := do(t, mux, ident("eve"), "POST", "/api/repos/outside/project/register", "")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "does not name your Dibs identity") {
		t.Fatalf("mismatched proof: status=%d body=%s", rec.Code, rec.Body.String())
	}
	// The registrant registers; the registration is pending, not listed.
	rec = do(t, mux, ident("bob"), "POST", "/api/repos/outside/project/register", "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("register: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rp := decodeBody[registry.RepoProfile](t, rec)
	if rp.Source != registry.SourceSelf || rp.RegState != registry.RegPending || rp.Owner != "bob" {
		t.Fatalf("registered profile = %+v", rp)
	}
	rec = do(t, mux, ident("bob"), "GET", "/api/repos?scope=all", "")
	if got := listedRepoIDs(t, rec); strings.Join(got, ",") != "kubestellar/dibs,org/other" {
		t.Fatalf("pending registration listed: %v", got)
	}
	rec = do(t, mux, ident("bob"), "GET", "/api/repos?scope=mine", "")
	if got := listedRepoIDs(t, rec); strings.Join(got, ",") != "outside/project" {
		t.Fatalf("registrant's own listing = %v", got)
	}

	// An admin approves; the repo is listed and the registrant is told.
	rec = do(t, mux, ident("root"), "GET", "/api/admin/registrations?state=pending", "")
	if got := listedRepoIDs(t, rec); strings.Join(got, ",") != "outside/project" {
		t.Fatalf("admin queue = %v", got)
	}
	rec = do(t, mux, ident("root"), "POST", "/api/admin/registrations/outside/project/moderate", `{"to":"approved"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = do(t, mux, ident("bob"), "GET", "/api/repos?scope=all", "")
	if got := listedRepoIDs(t, rec); strings.Join(got, ",") != "kubestellar/dibs,org/other,outside/project" {
		t.Fatalf("approved registration not listed: %v", got)
	}
	if got := ntf.ListByUser("bob", true); len(got) != 1 || got[0].Kind != notify.KindModeration {
		t.Fatalf("registrant notifications = %+v, want one moderation notice", got)
	}
}

func TestRegisterRepoErrorArms(t *testing.T) {
	a, mux := registerFixture(t)

	// A repo already managed by a hive is refused.
	rec := do(t, mux, ident("bob"), "POST", "/api/repos/kubestellar/dibs/register", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("hive-managed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	// A shape the GitHub path cannot carry.
	rec = do(t, mux, ident("bob"), "POST", "/api/repos/-bad/name/register", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad shape: status=%d body=%s", rec.Code, rec.Body.String())
	}
	// No proof file on the default branch.
	a.Proof = &regProof{
		owners: map[string]string{"outside/project": "bob", "kubestellar/dibs": "bob"},
		errs:   map[string]error{"gone/repo": registry.ErrProofMissing},
	}
	rec = do(t, mux, ident("bob"), "POST", "/api/repos/gone/repo/register", "")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "no .dibs.yml") {
		t.Fatalf("missing proof: status=%d body=%s", rec.Code, rec.Body.String())
	}
	// GitHub could not be read right now.
	a.Proof = &regProof{errs: map[string]error{"flaky/repo": registry.ErrProofUnreadable}}
	rec = do(t, mux, ident("bob"), "POST", "/api/repos/flaky/repo/register", "")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("unreadable proof: status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Registration not configured (tests only; main wires it).
	a.Proof = nil
	rec = do(t, mux, ident("bob"), "POST", "/api/repos/outside/project/register", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no proof client: status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestRegisterRepoRateLimited(t *testing.T) {
	a, mux := registerFixture(t)
	limiter, err := ratelimit.New(t.TempDir(), map[ratelimit.Op]ratelimit.Budget{
		ratelimit.OpRegister: {PerHour: 1, PerDay: 1},
	})
	if err != nil {
		t.Fatalf("ratelimit.New: %v", err)
	}
	a.Limiter = limiter
	rec := do(t, mux, ident("bob"), "POST", "/api/repos/outside/project/register", "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("first register: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = do(t, mux, ident("bob"), "POST", "/api/repos/another/repo/register", "")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second register: status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAdminRegistrationsGuards(t *testing.T) {
	t.Setenv("DIBS_ADMINS", "root")
	a, mux := registerFixture(t)
	reg := a.Registry.(*registry.Registry)
	if _, err := reg.RegisterSelf("outside/project", "bob"); err != nil {
		t.Fatalf("RegisterSelf: %v", err)
	}

	rec := do(t, mux, ident("bob"), "GET", "/api/admin/registrations", "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = do(t, mux, ident("root"), "GET", "/api/admin/registrations?state=bogus", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad state filter: status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Every state is filterable; the queue lists self registrations only.
	for _, state := range []string{"", "pending", "approved", "rejected", "revoked"} {
		rec = do(t, mux, ident("root"), "GET", "/api/admin/registrations?state="+state, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("state=%s: status=%d body=%s", state, rec.Code, rec.Body.String())
		}
	}
	// Moderating is admin-only too, and a body that is not JSON is a 400.
	rec = do(t, mux, ident("bob"), "POST", "/api/admin/registrations/outside/project/moderate", `{"to":"approved"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin moderate: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = do(t, mux, ident("root"), "POST", "/api/admin/registrations/outside/project/moderate", `{`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed moderate body: status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Moderating a hub repo or an unknown repo is a 404, and a bad target
	// state is a 400.
	rec = do(t, mux, ident("root"), "POST", "/api/admin/registrations/kubestellar/dibs/moderate", `{"to":"approved"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("hub repo moderate: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = do(t, mux, ident("root"), "POST", "/api/admin/registrations/missing/repo/moderate", `{"to":"approved"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing repo moderate: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = do(t, mux, ident("root"), "POST", "/api/admin/registrations/outside/project/moderate", `{"to":"revoked"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("revoked target: status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Rejecting names the reason to the registrant.
	ntf, err := notify.New(t.TempDir())
	if err != nil {
		t.Fatalf("notify.New: %v", err)
	}
	a.Notify = ntf
	rec = do(t, mux, ident("root"), "POST", "/api/admin/registrations/outside/project/moderate", `{"to":"rejected","reason":"not a real project"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("reject: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := ntf.ListByUser("bob", true); len(got) != 1 || !strings.Contains(got[0].Message, "not a real project") {
		t.Fatalf("registrant notifications = %+v", got)
	}
	// Reopening a rejected registration notifies the registrant too.
	rec = do(t, mux, ident("root"), "POST", "/api/admin/registrations/outside/project/moderate", `{"to":"pending"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("reopen: status=%d body=%s", rec.Code, rec.Body.String())
	}
	reopened := false
	for _, n := range ntf.ListByUser("bob", true) {
		if strings.Contains(n.Message, "reopened") {
			reopened = true
		}
	}
	if got := ntf.ListByUser("bob", true); len(got) != 2 || !reopened {
		t.Fatalf("registrant notifications = %+v, want a reopened notice among two", got)
	}
	// An idempotent re-decision of the state the registration already has
	// stays silent.
	rec = do(t, mux, ident("root"), "POST", "/api/admin/registrations/outside/project/moderate", `{"to":"rejected"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("re-reject: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = do(t, mux, ident("root"), "POST", "/api/admin/registrations/outside/project/moderate", `{"to":"rejected"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("idempotent re-reject: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := ntf.ListByUser("bob", false); len(got) != 3 {
		t.Fatalf("idempotent re-decision notified: %+v", got)
	}
}

// TestRegisterRepoForeignOwner pins the handler's owner arm: a user whose
// proof names them cannot take over someone else's registration of the
// same repo.
func TestRegisterRepoForeignOwner(t *testing.T) {
	a, mux := registerFixture(t)
	reg := a.Registry.(*registry.Registry)
	if _, err := reg.RegisterSelf("outside/project", "bob"); err != nil {
		t.Fatalf("RegisterSelf: %v", err)
	}
	// The proof names eve, so eve passes the proof check — but the
	// registration is bob's.
	a.Proof = &regProof{owners: map[string]string{"outside/project": "eve"}}
	rec := do(t, mux, ident("eve"), "POST", "/api/repos/outside/project/register", "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("foreign owner: status=%d body=%s", rec.Code, rec.Body.String())
	}
}

// TestUnapprovedRegistrationIsNotAVenue pins the acceptance criterion: an
// unapproved or revoked self-registered repo never appears in matching or
// list_repos. While pending it takes no offers, feed or decisions; once
// rejected or revoked — ended, with no profile-removal path — offers to it
// degrade to the external path instead of blocking the flow that worked
// for the repo before it registered.
func TestUnapprovedRegistrationIsNotAVenue(t *testing.T) {
	t.Setenv("DIBS_ADMINS", "root")
	a, mux := registerFixture(t)
	reg := a.Registry.(*registry.Registry)
	a.Engine = &match.Engine{Store: a.Store.(*store.Store), Registry: reg, Catalog: seedCatalog(t, t.TempDir())}

	rec := do(t, mux, ident("bob"), "POST", "/api/repos/outside/project/register", "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("register: status=%d body=%s", rec.Code, rec.Body.String())
	}

	idea := mustCreate(t, a, "carol", "Widgets for projects", store.VisibilityPublic, store.StatusDraft)

	// No offer to a pending registration.
	rec = do(t, mux, ident("carol"), "POST", "/api/ideas/"+idea.ID+"/offer", `{"repoID":"outside/project"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "not accepting") {
		t.Fatalf("offer to pending: status=%d body=%s", rec.Code, rec.Body.String())
	}
	// No matching against it.
	matches, err := a.Engine.MatchesForIdea(context.Background(), idea)
	if err != nil {
		t.Fatalf("MatchesForIdea: %v", err)
	}
	for _, m := range matches {
		if m.RepoID == "outside/project" {
			t.Fatalf("pending registration matched: %+v", m)
		}
	}
	// The owner's feed and decide routes wait for approval.
	rec = do(t, mux, ident("bob"), "GET", "/api/repos/outside/project/feed", "")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "not approved") {
		t.Fatalf("feed on pending: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = do(t, mux, ident("bob"), "POST", "/api/repos/outside/project/decide", `{"ideaID":"`+idea.ID+`","decision":"pass"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("decide on pending: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Approve, opt in, and the venue behaves like a hive repo.
	if _, _, err := reg.ModerateRegistration("outside/project", registry.RegApproved); err != nil {
		t.Fatalf("approve: %v", err)
	}
	on := true
	if _, err := a.Registry.ApplyOwnerUpdate("outside/project", "bob", registry.OwnerUpdate{AcceptingIdeas: &on}); err != nil {
		t.Fatalf("opt in: %v", err)
	}
	rec = do(t, mux, ident("carol"), "POST", "/api/ideas/"+idea.ID+"/offer", `{"repoID":"outside/project"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("offer to approved: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = do(t, mux, ident("bob"), "GET", "/api/repos/outside/project/feed", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("feed on approved: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// A revoked registration stops being a venue: no feed, and offers to
	// the repo degrade to the external path — the same semantics launch
	// gives a registration that lost its listing — instead of blocking the
	// flow that worked for the repo before it registered.
	revoked := &regProof{errs: map[string]error{"outside/project": registry.ErrProofMissing}}
	if err := reg.RecheckSelfRegistrations(context.Background(), revoked); err != nil {
		t.Fatalf("recheck: %v", err)
	}
	fresh := mustCreate(t, a, "carol", "Second idea", store.VisibilityPublic, store.StatusDraft)
	rec = do(t, mux, ident("carol"), "POST", "/api/ideas/"+fresh.ID+"/offer", `{"repoID":"outside/project"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("offer to revoked: status=%d body=%s", rec.Code, rec.Body.String())
	}
	external := decodeBody[store.Idea](t, rec)
	if o := external.OfferTo("outside/project"); o == nil || !o.External {
		t.Fatalf("offer to revoked is not external: %+v", external.Offers)
	}
	if external.TargetRepo != "outside/project" {
		t.Fatalf("TargetRepo = %q, want outside/project", external.TargetRepo)
	}
	rec = do(t, mux, ident("bob"), "GET", "/api/repos/outside/project/feed", "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("feed on revoked: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// An admin-rejected registration degrades the same way: the refusal is
	// deliberate only while a registration is pending review.
	if _, _, err := reg.ModerateRegistration("outside/project", registry.RegRejected); err != nil {
		t.Fatalf("reject: %v", err)
	}
	third := mustCreate(t, a, "carol", "Third idea", store.VisibilityPublic, store.StatusDraft)
	rec = do(t, mux, ident("carol"), "POST", "/api/ideas/"+third.ID+"/offer", `{"repoID":"outside/project"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("offer to rejected: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if external = decodeBody[store.Idea](t, rec); external.OfferTo("outside/project") == nil || !external.OfferTo("outside/project").External {
		t.Fatalf("offer to rejected is not external: %+v", external.Offers)
	}
}

func TestApprovedSelfRegistrationMatches(t *testing.T) {
	a, mux := registerFixture(t)
	reg := a.Registry.(*registry.Registry)
	a.Engine = &match.Engine{Store: a.Store.(*store.Store), Registry: reg, Catalog: seedCatalog(t, t.TempDir())}

	rec := do(t, mux, ident("bob"), "POST", "/api/repos/outside/project/register", "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("register: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, _, err := reg.ModerateRegistration("outside/project", registry.RegApproved); err != nil {
		t.Fatalf("approve: %v", err)
	}
	idea := mustCreate(t, a, "carol", "Widgets for projects", store.VisibilityPublic, store.StatusDraft)
	matches, err := a.Engine.MatchesForIdea(context.Background(), idea)
	if err != nil {
		t.Fatalf("MatchesForIdea: %v", err)
	}
	found := false
	for _, m := range matches {
		if m.RepoID == "outside/project" {
			found = true
		}
	}
	if !found {
		t.Fatalf("approved registration not matched: %+v", matches)
	}
}

// TestLaunchFromSelfRegistrationKeepsExternalFooter pins the footer rule:
// a self-registered venue gates launch on accept like a hive repo, but its
// issues carry the external footer — no hive will pick them up.
func TestLaunchFromSelfRegistrationKeepsExternalFooter(t *testing.T) {
	a, mux := registerFixture(t)
	reg := a.Registry.(*registry.Registry)
	rec := do(t, mux, ident("bob"), "POST", "/api/repos/outside/project/register", "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("register: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, _, err := reg.ModerateRegistration("outside/project", registry.RegApproved); err != nil {
		t.Fatalf("approve: %v", err)
	}
	on := true
	if _, err := a.Registry.ApplyOwnerUpdate("outside/project", "bob", registry.OwnerUpdate{AcceptingIdeas: &on}); err != nil {
		t.Fatalf("opt in: %v", err)
	}

	idea := mustCreate(t, a, "carol", "Widgets", store.VisibilityPublic, store.StatusDraft)
	rec = do(t, mux, ident("carol"), "POST", "/api/ideas/"+idea.ID+"/offer", `{"repoID":"outside/project"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("offer: status=%d body=%s", rec.Code, rec.Body.String())
	}
	// A registered venue must accept first, like a hive repo.
	rec = do(t, mux, ident("carol"), "POST", "/api/ideas/"+idea.ID+"/launch", `{}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "accepted") {
		t.Fatalf("launch while offered: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = do(t, mux, ident("bob"), "POST", "/api/repos/outside/project/decide", `{"ideaID":"`+idea.ID+`","decision":"accept"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("accept: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = do(t, mux, ident("carol"), "POST", "/api/ideas/"+idea.ID+"/launch", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("launch: status=%d body=%s", rec.Code, rec.Body.String())
	}
	out := decodeBody[struct {
		URL      string `json:"url"`
		FullBody string `json:"fullBody"`
	}](t, rec)
	if !strings.Contains(out.FullBody, settle.ExternalFooter) {
		t.Fatalf("launch body lacks the external footer:\n%s", out.FullBody)
	}
	if !strings.HasPrefix(out.URL, "https://github.com/outside/project/issues/new?") {
		t.Fatalf("launch URL = %q", out.URL)
	}
}

// TestPublicRepoSurfacesHideUnapprovedRegistration pins the public per-repo
// endpoints: a repo whose registration is not approved is not a listed
// repo, so its index, news and QR answer 404 exactly like an unknown one.
func TestPublicRepoSurfacesHideUnapprovedRegistration(t *testing.T) {
	a, _ := registerFixture(t)
	reg := a.Registry.(*registry.Registry)
	if _, err := reg.RegisterSelf("outside/project", "bob"); err != nil {
		t.Fatalf("RegisterSelf: %v", err)
	}

	for _, h := range []struct {
		name string
		call func(w http.ResponseWriter, r *http.Request)
	}{
		{"index", a.HandleRepoIndex},
		{"news", a.HandleRepoNews},
		{"qr", a.HandleRepoQR},
	} {
		t.Run(h.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.call(rec, repoPathReq("/api/repos/outside/project/"+h.name, "outside", "project"))
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status=%d body=%s, want 404", rec.Code, rec.Body.String())
			}
		})
	}

	// Once approved, the surfaces answer for it.
	if _, _, err := reg.ModerateRegistration("outside/project", registry.RegApproved); err != nil {
		t.Fatalf("approve: %v", err)
	}
	rec := httptest.NewRecorder()
	a.HandleRepoNews(rec, repoPathReq("/api/repos/outside/project/news", "outside", "project"))
	if rec.Code != http.StatusOK {
		t.Fatalf("news on approved: status=%d body=%s", rec.Code, rec.Body.String())
	}
}

// TestMarketSurfacesExcludeUnapprovedVenue pins the venue rule the board
// and ticker share: an idea aimed at an unapproved registration shows no
// venue; an approved one names it.
func TestMarketSurfacesExcludeUnapprovedVenue(t *testing.T) {
	a, _ := registerFixture(t)
	reg := a.Registry.(*registry.Registry)
	if _, err := reg.RegisterSelf("outside/project", "bob"); err != nil {
		t.Fatalf("RegisterSelf: %v", err)
	}

	idea := mustCreate(t, a, "carol", "Widgets", store.VisibilityPublic, store.StatusAccepted)
	if _, err := a.Store.Mutate(idea.ID, false, func(i *store.Idea) error {
		i.TargetRepo = "outside/project"
		return nil
	}); err != nil {
		t.Fatalf("seed target: %v", err)
	}
	if a.hiveManagedRepo("outside/project") {
		t.Fatal("unapproved registration counts as a public venue")
	}
	if _, _, err := reg.ModerateRegistration("outside/project", registry.RegApproved); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if !a.hiveManagedRepo("outside/project") {
		t.Fatal("approved registration is not a public venue")
	}
}

// TestRefineRepoScopedToUnapprovedRegistration pins the refine gate: repo
// tailoring names a listed venue or nothing.
func TestRefineRepoScopedToUnapprovedRegistration(t *testing.T) {
	a, mux := registerFixture(t)
	a.Engine = &match.Engine{Store: a.Store.(*store.Store), Registry: a.Registry.(*registry.Registry)}
	rec := do(t, mux, ident("bob"), "POST", "/api/repos/outside/project/register", "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("register: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = do(t, mux, ident("bob"), "POST", "/api/refine", `{"title":"T","body":"B","repoID":"outside/project"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("refine pending repo: status=%d body=%s", rec.Code, rec.Body.String())
	}
}
