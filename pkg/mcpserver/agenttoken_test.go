package mcpserver

import (
	"context"
	"errors"
	"testing"

	"github.com/hivecommons/dibs/pkg/agenttoken"
	"github.com/hivecommons/dibs/pkg/auth"
	"github.com/hivecommons/dibs/pkg/store"
)

// newAgentTokenTools returns test tools whose hub knows carol (session
// "cookie-token") and alice (bearer "github-token"), plus a wired agent
// token store holding one token for carol.
func newAgentTokenTools(t *testing.T) (*tools, string) {
	t.Helper()
	tls := newTestTools(t)
	tokens, err := agenttoken.New(t.TempDir())
	if err != nil {
		t.Fatalf("agenttoken.New: %v", err)
	}
	tls.cfg.AgentTokens = tokens
	_, secret, err := tokens.Create("carol", "test poller")
	if err != nil {
		t.Fatalf("Create agent token: %v", err)
	}
	return tls, secret
}

func TestSubmitIdeaWithAgentToken(t *testing.T) {
	tls, secret := newAgentTokenTools(t)
	_, out, err := tls.submitIdea(context.Background(), callReq(secret), submitIdeaInput{Title: "Unattended", Description: "Minted once, runs forever"})
	if err != nil {
		t.Fatalf("submitIdea with agent token: %v", err)
	}
	idea, err := tls.cfg.Store.Get(out.ID)
	if err != nil {
		t.Fatalf("Store.Get: %v", err)
	}
	if idea.Author != "carol" {
		t.Fatalf("author = %q, want carol (the token's owner)", idea.Author)
	}
}

func TestAgentTokenRevokedFails(t *testing.T) {
	tls, secret := newAgentTokenTools(t)
	listed := tls.cfg.AgentTokens.ListByOwner("carol")
	if len(listed) != 1 {
		t.Fatalf("ListByOwner = %+v, want one token", listed)
	}
	if ok, err := tls.cfg.AgentTokens.Revoke("carol", listed[0].ID); !ok || err != nil {
		t.Fatalf("Revoke: ok=%v err=%v", ok, err)
	}
	if _, _, err := tls.submitIdea(context.Background(), callReq(secret), submitIdeaInput{Title: "Nope", Description: "Revoked"}); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatalf("revoked agent token err = %v, want ErrUnauthenticated", err)
	}
}

func TestUnknownAgentTokenDoesNotFallBackToHub(t *testing.T) {
	tls, _ := newAgentTokenTools(t)
	// A Dibs-prefixed secret the store does not know must fail closed: it
	// must never be forwarded to the hub as a session value or bearer.
	if _, _, err := tls.submitIdea(context.Background(), callReq(agenttoken.TokenPrefix+"never-issued"), submitIdeaInput{Title: "Nope", Description: "Unknown"}); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatalf("unknown agent token err = %v, want ErrUnauthenticated", err)
	}
}

func TestAgentTokenWithNilStoreFails(t *testing.T) {
	tls := newTestTools(t) // no AgentTokens wired
	if _, _, err := tls.submitIdea(context.Background(), callReq(agenttoken.TokenPrefix+"anything"), submitIdeaInput{Title: "Nope", Description: "No store"}); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatalf("agent token without store err = %v, want ErrUnauthenticated", err)
	}
}

func TestAgentTokenOwnerSeesOnlyOwnIdeas(t *testing.T) {
	tls, secret := newAgentTokenTools(t)
	other := &store.Idea{Author: "alice", Title: "Alice private", Body: "Not carol's", Visibility: store.VisibilityPrivate, Status: store.StatusDraft}
	if err := tls.cfg.Store.Create(other); err != nil {
		t.Fatalf("Store.Create: %v", err)
	}
	mine := &store.Idea{Author: "carol", Title: "Carol private", Body: "Hers", Visibility: store.VisibilityPrivate, Status: store.StatusDraft}
	if err := tls.cfg.Store.Create(mine); err != nil {
		t.Fatalf("Store.Create mine: %v", err)
	}
	if _, _, err := tls.getIdea(context.Background(), callReq(secret), getIdeaInput{ID: other.ID}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("agent token read of another user's private idea err = %v, want ErrNotFound", err)
	}
	if _, _, err := tls.getIdea(context.Background(), callReq(secret), getIdeaInput{ID: mine.ID}); err != nil {
		t.Fatalf("agent token read of own private idea: %v", err)
	}
	_, listed, err := tls.listMyIdeas(context.Background(), callReq(secret), listMyIdeasInput{})
	if err != nil {
		t.Fatalf("listMyIdeas with agent token: %v", err)
	}
	if len(listed.Ideas) != 1 || listed.Ideas[0].ID != mine.ID {
		t.Fatalf("listMyIdeas must scope to the token owner: %+v", listed.Ideas)
	}
}

func TestAgentTokenAdminFlagApplied(t *testing.T) {
	t.Setenv("DIBS_ADMINS", "carol")
	tls, secret := newAgentTokenTools(t)
	id, err := tls.identity(context.Background(), callReq(secret))
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	if !id.Admin {
		t.Fatal("agent token identity missing admin flag for a DIBS_ADMINS login")
	}
}
