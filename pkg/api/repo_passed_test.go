package api

import (
	"net/http"
	"strings"
	"testing"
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
