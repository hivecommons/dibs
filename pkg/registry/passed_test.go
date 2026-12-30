package registry

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRepoProfileHasPassed(t *testing.T) {
	rp := &RepoProfile{PassedIdeas: []string{"idea-1", "idea-2"}}
	if !rp.HasPassed("idea-2") {
		t.Fatal("HasPassed(idea-2) = false, want true")
	}
	if rp.HasPassed("idea-3") {
		t.Fatal("HasPassed(idea-3) = true, want false")
	}
	if (&RepoProfile{}).HasPassed("idea-1") {
		t.Fatal("empty profile HasPassed = true, want false")
	}
}

func TestAddPassedIdea(t *testing.T) {
	r, dir := newTestRegistry(t)
	if err := r.Merge([]RepoProfile{{RepoID: "org/repo", HiveID: "h", Owner: "alice"}}); err != nil {
		t.Fatalf("Merge: %v", err)
	}

	if err := r.AddPassedIdea("org/missing", "alice", "idea-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown repo err = %v, want ErrNotFound", err)
	}
	if err := r.AddPassedIdea("org/repo", "mallory", "idea-1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-owner err = %v, want ErrForbidden", err)
	}

	if err := r.AddPassedIdea("org/repo", "alice", "idea-1"); err != nil {
		t.Fatalf("AddPassedIdea: %v", err)
	}
	// Idempotent: a second swipe must not duplicate the entry.
	if err := r.AddPassedIdea("org/repo", "alice", "idea-1"); err != nil {
		t.Fatalf("repeat AddPassedIdea: %v", err)
	}
	rp, err := r.Get("org/repo")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if len(rp.PassedIdeas) != 1 || rp.PassedIdeas[0] != "idea-1" {
		t.Fatalf("PassedIdeas = %v, want [idea-1]", rp.PassedIdeas)
	}

	// The pass must survive a reopen (persisted to disk).
	r2, err := New(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	rp2, err := r2.Get("org/repo")
	if err != nil {
		t.Fatalf("Get after reopen: %v", err)
	}
	if !rp2.HasPassed("idea-1") {
		t.Fatal("passed idea lost after reopen")
	}
}

func TestListOmitsPassedIdeas(t *testing.T) {
	r, _ := newTestRegistry(t)
	if err := r.Merge([]RepoProfile{{RepoID: "org/repo", HiveID: "h", Owner: "alice", AcceptingIdeas: true}}); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if err := r.AddPassedIdea("org/repo", "alice", "idea-1"); err != nil {
		t.Fatalf("AddPassedIdea: %v", err)
	}
	for _, acceptingOnly := range []bool{false, true} {
		got := r.List(acceptingOnly)
		if len(got) != 1 {
			t.Fatalf("List(%v) len = %d, want 1", acceptingOnly, len(got))
		}
		if got[0].PassedIdeas != nil {
			t.Fatalf("List(%v) carried PassedIdeas %v", acceptingOnly, got[0].PassedIdeas)
		}
	}
	// Owner reads keep the field.
	if owned := r.ListByOwner("alice"); len(owned) != 1 || !owned[0].HasPassed("idea-1") {
		t.Fatalf("ListByOwner lost PassedIdeas: %+v", owned)
	}
	if rp, err := r.Get("org/repo"); err != nil || !rp.HasPassed("idea-1") {
		t.Fatalf("Get lost PassedIdeas: %+v, %v", rp, err)
	}
}

func TestRemovePassedIdea(t *testing.T) {
	r, dir := newTestRegistry(t)
	if err := r.Merge([]RepoProfile{
		{RepoID: "org/a", HiveID: "h", Owner: "alice"},
		{RepoID: "org/b", HiveID: "h", Owner: "bob"},
		{RepoID: "org/c", HiveID: "h", Owner: "carol"},
	}); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	for _, p := range []struct{ repo, owner, idea string }{
		{"org/a", "alice", "gone"}, {"org/a", "alice", "kept"},
		{"org/b", "bob", "gone"}, {"org/c", "carol", "kept"},
	} {
		if err := r.AddPassedIdea(p.repo, p.owner, p.idea); err != nil {
			t.Fatalf("AddPassedIdea(%s, %s): %v", p.repo, p.idea, err)
		}
	}

	if err := r.RemovePassedIdea("gone"); err != nil {
		t.Fatalf("RemovePassedIdea: %v", err)
	}
	// Idempotent: an ID no profile names is a no-op.
	if err := r.RemovePassedIdea("gone"); err != nil {
		t.Fatalf("repeat RemovePassedIdea: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "repos.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"gone"`) {
		t.Fatalf("repos.json still names the removed idea: %s", raw)
	}
	r2, err := New(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	for repo, want := range map[string][]string{"org/a": {"kept"}, "org/b": nil, "org/c": {"kept"}} {
		rp, err := r2.Get(repo)
		if err != nil {
			t.Fatalf("Get(%s): %v", repo, err)
		}
		if !reflect.DeepEqual(rp.PassedIdeas, want) {
			t.Fatalf("%s PassedIdeas = %v, want %v", repo, rp.PassedIdeas, want)
		}
	}
}

func TestRemovePassedIdeaPersistFailureRollsBack(t *testing.T) {
	r, dir := newTestRegistry(t)
	if err := r.Merge([]RepoProfile{{RepoID: "org/a", HiveID: "h", Owner: "alice"}}); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if err := r.AddPassedIdea("org/a", "alice", "idea-1"); err != nil {
		t.Fatalf("AddPassedIdea: %v", err)
	}
	r.path = filepath.Join(dir, "missing", "repos.json")
	if err := r.RemovePassedIdea("idea-1"); err == nil {
		t.Fatal("RemovePassedIdea persisted into a missing dir")
	}
	rp, err := r.Get("org/a")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !rp.HasPassed("idea-1") {
		t.Fatalf("failed remove was not rolled back: %v", rp.PassedIdeas)
	}
}
