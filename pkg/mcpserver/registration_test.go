package mcpserver

import (
	"context"
	"testing"

	"github.com/hivecommons/dibs/pkg/registry"
)

// TestListReposHidesUnapprovedRegistrations pins the list_repos half of the
// #928 acceptance criterion: a self-registered repo appears only once an
// admin has approved it.
func TestListReposHidesUnapprovedRegistrations(t *testing.T) {
	tls := newTestTools(t)
	reg := tls.cfg.Registry
	if _, err := reg.RegisterSelf("outside/project", "bob"); err != nil {
		t.Fatalf("RegisterSelf: %v", err)
	}
	_, out, err := tls.listRepos(context.Background(), callReq(""), listReposInput{})
	if err != nil {
		t.Fatalf("listRepos: %v", err)
	}
	for _, rp := range out.Repos {
		if rp.RepoID == "outside/project" {
			t.Fatalf("list_repos included an unapproved registration: %+v", rp)
		}
	}
	if _, _, err := reg.ModerateRegistration("outside/project", registry.RegApproved); err != nil {
		t.Fatalf("approve: %v", err)
	}
	_, out, err = tls.listRepos(context.Background(), callReq(""), listReposInput{})
	if err != nil {
		t.Fatalf("listRepos after approval: %v", err)
	}
	found := false
	for _, rp := range out.Repos {
		if rp.RepoID == "outside/project" {
			found = true
		}
	}
	if !found {
		t.Fatalf("list_repos omitted the approved registration: %+v", out.Repos)
	}
}
