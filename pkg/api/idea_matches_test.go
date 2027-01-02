package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/hivecommons/dibs/pkg/catalog"
	"github.com/hivecommons/dibs/pkg/match"
	"github.com/hivecommons/dibs/pkg/registry"
	"github.com/hivecommons/dibs/pkg/store"
)

// seedCatalog writes a cncf-catalog.json into dir and opens a catalog store
// over it. One project deliberately shares its RepoID with a hive-managed
// registry repo so the handler's "keep CNCF section non-hive only" filter
// has something to drop.
func seedCatalog(t *testing.T, dir string) *catalog.Store {
	t.Helper()
	projects := []catalog.Project{
		{Name: "Dibs", RepoID: "kubestellar/dibs", RepoURL: "https://github.com/kubestellar/dibs",
			Maturity: "sandbox", Category: "Exchange", Description: "ideas exchange kubernetes"},
		{Name: "Istio", RepoID: "istio/istio", RepoURL: "https://github.com/istio/istio",
			Maturity: "graduated", Category: "Service Mesh", Description: "ideas exchange kubernetes mesh"},
	}
	raw, err := json.Marshal(projects)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if err := os.WriteFile(dir+"/cncf-catalog.json", raw, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	cs, err := catalog.New(dir, "")
	if err != nil {
		t.Fatalf("catalog.New: %v", err)
	}
	return cs
}

func TestIdeaMatchesWithoutEngineIs503(t *testing.T) {
	a, mux := newAPIFixture(t)
	idea := mustCreate(t, a, "bob", "Sched idea", store.VisibilityPrivate, store.StatusDraft)
	rec := do(t, mux, ident("bob"), "GET", "/api/ideas/"+idea.ID+"/matches", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("matches without engine: status=%d, want 503", rec.Code)
	}
}

func TestIdeaMatchesFallbackScoringAndCNCFFilter(t *testing.T) {
	a, mux := newAPIFixture(t)
	a.Engine = &match.Engine{Store: a.Store.(*store.Store), Registry: a.Registry.(*registry.Registry), Catalog: seedCatalog(t, t.TempDir())}

	idea := mustCreate(t, a, "bob", "Kubernetes ideas exchange", store.VisibilityPrivate, store.StatusDraft)
	rec := do(t, mux, ident("bob"), "GET", "/api/ideas/"+idea.ID+"/matches", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("matches: status=%d body=%s", rec.Code, rec.Body.String())
	}
	out := decodeBody[struct {
		TLDR    string            `json:"tldr"`
		Matches []matchView       `json:"matches"`
		CNCF    []store.CNCFMatch `json:"cncf"`
	}](t, rec)
	if out.TLDR == "" {
		t.Fatal("matches response has empty tldr; want fallback TLDR")
	}
	// The registry holds two repos, but the ideator feed is capped at
	// maxIdeaHiveMatches (1) and returns full repo profiles.
	if len(out.Matches) != maxIdeaHiveMatches {
		t.Fatalf("hive matches = %+v, want %d entry", out.Matches, maxIdeaHiveMatches)
	}
	if out.Matches[0].Repo == nil || out.Matches[0].Repo.RepoID == "" {
		t.Fatalf("hive match missing repo profile: %+v", out.Matches[0])
	}
	// kubestellar/dibs is hive-managed, so only istio/istio may appear in
	// the CNCF companion section.
	for _, m := range out.CNCF {
		if m.RepoID == "kubestellar/dibs" {
			t.Fatalf("cncf section includes hive-managed repo: %+v", out.CNCF)
		}
	}
	if len(out.CNCF) != 1 || out.CNCF[0].RepoID != "istio/istio" {
		t.Fatalf("cncf matches = %+v, want exactly istio/istio", out.CNCF)
	}

	// The scored matches were persisted on the idea.
	stored, err := a.Store.Get(idea.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if len(stored.Matches) == 0 || stored.MatchesUpdatedAt.IsZero() {
		t.Fatalf("stored idea matches = %+v (updated %v), want persisted scores", stored.Matches, stored.MatchesUpdatedAt)
	}
	if stored.TLDR == "" {
		t.Fatal("stored idea TLDR empty; want persisted fallback TLDR")
	}
}

func TestIdeaMatchesSkipsPassedAndOfferedRepos(t *testing.T) {
	a, mux := newAPIFixture(t)
	a.Engine = &match.Engine{Store: a.Store.(*store.Store), Registry: a.Registry.(*registry.Registry)}

	idea := mustCreate(t, a, "bob", "Kubernetes ideas exchange", store.VisibilityPrivate, store.StatusDraft)
	if _, err := a.Store.Mutate(idea.ID, false, func(i *store.Idea) error {
		i.PassedRepos = append(i.PassedRepos, "kubestellar/dibs", "org/other")
		return nil
	}); err != nil {
		t.Fatalf("Mutate: %v", err)
	}
	rec := do(t, mux, ident("bob"), "GET", "/api/ideas/"+idea.ID+"/matches", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("matches: status=%d body=%s", rec.Code, rec.Body.String())
	}
	out := decodeBody[struct {
		Matches []matchView       `json:"matches"`
		CNCF    []store.CNCFMatch `json:"cncf"`
	}](t, rec)
	if len(out.Matches) != 0 {
		t.Fatalf("matches = %+v, want none after passing on every repo", out.Matches)
	}
	if len(out.CNCF) != 0 {
		t.Fatalf("cncf = %+v, want empty with nil catalog", out.CNCF)
	}
}

// The ideator feed embeds full repo profiles, so it must apply the same
// non-owner redaction as /api/repos: a repo's PassedIdeas names other
// people's (possibly private) ideas and must not reach the idea's author.
func TestIdeaMatchesHidesRepoPassedIdeas(t *testing.T) {
	a, mux := newAPIFixture(t)
	a.Engine = &match.Engine{Store: a.Store.(*store.Store), Registry: a.Registry.(*registry.Registry)}
	for repo, owner := range map[string]string{"kubestellar/dibs": "alice", "org/other": "charlie"} {
		if err := a.Registry.AddPassedIdea(repo, owner, "secret-idea-id"); err != nil {
			t.Fatalf("AddPassedIdea(%s): %v", repo, err)
		}
	}

	idea := mustCreate(t, a, "bob", "Kubernetes ideas exchange", store.VisibilityPrivate, store.StatusDraft)
	rec := do(t, mux, ident("bob"), "GET", "/api/ideas/"+idea.ID+"/matches", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("matches: status=%d body=%s", rec.Code, rec.Body.String())
	}
	out := decodeBody[struct {
		Matches []matchView `json:"matches"`
	}](t, rec)
	if len(out.Matches) == 0 || out.Matches[0].Repo == nil {
		t.Fatalf("matches = %+v, want a repo profile to check", out.Matches)
	}
	if strings.Contains(rec.Body.String(), "secret-idea-id") {
		t.Fatalf("matches leaked repo passedIdeas: %s", rec.Body)
	}
}

// TestIdeaMatchesCNCFKeepsUnapprovedRegistrations pins the handler-side
// twin of the engine's nonHiveCNCF gate: a repo whose self-registration is
// not approved is not a venue, so it must stay in the CNCF companion
// section. The persisted CNCF set is filtered when it is computed, so once
// the registration is approved the handler's own Get+Listed filter is what
// drops the repo — the same gate, one place later.
func TestIdeaMatchesCNCFKeepsUnapprovedRegistrations(t *testing.T) {
	a, mux := newAPIFixture(t)
	a.Engine = &match.Engine{Store: a.Store.(*store.Store), Registry: a.Registry.(*registry.Registry), Catalog: seedCatalog(t, t.TempDir())}
	reg := a.Registry.(*registry.Registry)
	if _, err := reg.RegisterSelf("istio/istio", "bob"); err != nil {
		t.Fatalf("RegisterSelf: %v", err)
	}
	getCNCF := func(t *testing.T, ideaID string) []store.CNCFMatch {
		t.Helper()
		rec := do(t, mux, ident("bob"), "GET", "/api/ideas/"+ideaID+"/matches", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("matches: status=%d body=%s", rec.Code, rec.Body.String())
		}
		return decodeBody[struct {
			CNCF []store.CNCFMatch `json:"cncf"`
		}](t, rec).CNCF
	}
	hasIstio := func(ms []store.CNCFMatch) bool {
		for _, m := range ms {
			if m.RepoID == "istio/istio" {
				return true
			}
		}
		return false
	}
	idea := mustCreate(t, a, "bob", "Kubernetes ideas exchange", store.VisibilityPrivate, store.StatusDraft)
	// A pending registration must not hide the repo from the CNCF section.
	if cncf := getCNCF(t, idea.ID); !hasIstio(cncf) {
		t.Fatalf("cncf = %+v, want istio/istio kept despite the pending registration", cncf)
	}
	// Once approved the repo is a venue: the handler's filter drops it
	// from the CNCF section (the persisted set still names it, so this is
	// the handler's gate, not the engine's).
	if _, _, err := reg.ModerateRegistration("istio/istio", registry.RegApproved); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if cncf := getCNCF(t, idea.ID); hasIstio(cncf) {
		t.Fatalf("cncf = %+v, want istio/istio filtered once approved", cncf)
	}
	// A revoked registration is not a venue either: the repo comes back.
	revoked := &regProof{errs: map[string]error{"istio/istio": registry.ErrProofMissing}}
	if err := reg.RecheckSelfRegistrations(context.Background(), revoked); err != nil {
		t.Fatalf("recheck: %v", err)
	}
	if cncf := getCNCF(t, idea.ID); !hasIstio(cncf) {
		t.Fatalf("cncf = %+v, want istio/istio back after revocation", cncf)
	}
}
