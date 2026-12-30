package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hivecommons/dibs/pkg/registry"
	"github.com/hivecommons/dibs/pkg/store"
)

func TestRepoListingsHidePassedIdeasFromNonOwners(t *testing.T) {
	a, mux := newAPIFixture(t)
	if err := a.Registry.AddPassedIdea("kubestellar/dibs", "alice", "secret-idea-id"); err != nil {
		t.Fatalf("AddPassedIdea: %v", err)
	}
	for _, path := range []string{"/api/repos", "/api/repos?scope=all"} {
		rec := do(t, mux, ident("bob"), http.MethodGet, path, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", path, rec.Code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), "secret-idea-id") {
			t.Fatalf("GET %s leaked passedIdeas: %s", path, rec.Body)
		}
	}
	rec := do(t, mux, ident("alice"), http.MethodGet, "/api/repos?scope=mine", "")
	if !strings.Contains(rec.Body.String(), "secret-idea-id") {
		t.Fatalf("owner lost passedIdeas: %s", rec.Body)
	}
}

// TestDeleteIdeaPrunesPassedIdeas: deleting an idea a repo owner passed on
// must leave no trace of its ID in repos.json (#893).
func TestDeleteIdeaPrunesPassedIdeas(t *testing.T) {
	a, mux := newAPIFixture(t)
	dir := t.TempDir()
	reg, err := registry.New(dir)
	if err != nil {
		t.Fatalf("registry.New: %v", err)
	}
	if err := reg.Merge([]registry.RepoProfile{
		{RepoID: "kubestellar/dibs", HiveID: "hive-ks", Owner: "alice", AcceptingIdeas: true},
	}); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	a.Registry = reg
	idea := mustCreate(t, a, "bob", "Passed then deleted", store.VisibilityPublic, store.StatusDraft)
	if rec := do(t, mux, ident("alice"), http.MethodPost, "/api/repos/kubestellar/dibs/decide",
		`{"ideaID":"`+idea.ID+`","decision":"pass"}`); rec.Code/100 != 2 {
		t.Fatalf("pass = %d: %s", rec.Code, rec.Body)
	}
	if rp, _ := reg.Get("kubestellar/dibs"); !rp.HasPassed(idea.ID) {
		t.Fatal("pass was not recorded")
	}
	if rec := do(t, mux, ident("bob"), http.MethodDelete, "/api/ideas/"+idea.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d: %s", rec.Code, rec.Body)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "repos.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), idea.ID) {
		t.Fatalf("repos.json still names deleted idea %s: %s", idea.ID, raw)
	}
}

// TestDeleteIdeaPruneFailureStillDeletes: the idea is already gone when the
// prune runs, so a registry failure must not turn the delete into an error.
func TestDeleteIdeaPruneFailureStillDeletes(t *testing.T) {
	a, mux := newAPIFixture(t)
	idea := mustCreate(t, a, "bob", "Doomed", store.VisibilityPublic, store.StatusDraft)
	a.Registry = &faultRegistry{RepoRegistry: a.Registry, removeErr: errBoom}
	if rec := do(t, mux, ident("bob"), http.MethodDelete, "/api/ideas/"+idea.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d: %s", rec.Code, rec.Body)
	}
	if _, err := a.Store.Get(idea.ID); err == nil {
		t.Fatal("idea survived the delete")
	}
}
