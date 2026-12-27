package mcpserver

import (
	"context"
	"errors"
	"testing"

	"github.com/hivecommons/dibs/pkg/auth"
	"github.com/hivecommons/dibs/pkg/store"
)

// TestSubmitIdeaStartsPending: an MCP submission awaits admin review before
// it is publicly visible or offerable, and the response says so.
func TestSubmitIdeaStartsPending(t *testing.T) {
	tls := newTestTools(t)
	_, out, err := tls.submitIdea(context.Background(), callReq("github-token"), submitIdeaInput{Title: "Agent idea", Description: "from an agent"})
	if err != nil {
		t.Fatalf("submitIdea: %v", err)
	}
	if out.ModerationState != store.ModerationPending {
		t.Fatalf("moderationState = %q, want pending", out.ModerationState)
	}
	idea, err := tls.cfg.Store.Get(out.ID)
	if err != nil {
		t.Fatalf("Store.Get: %v", err)
	}
	if idea.ModerationState != store.ModerationPending {
		t.Fatalf("stored moderation = %q, want pending", idea.ModerationState)
	}
	// The author's own listing carries the state.
	_, mine, err := tls.listMyIdeas(context.Background(), callReq("github-token"), listMyIdeasInput{})
	if err != nil {
		t.Fatalf("listMyIdeas: %v", err)
	}
	if len(mine.Ideas) != 1 || mine.Ideas[0].ModerationState != store.ModerationPending {
		t.Fatalf("listMyIdeas = %+v, want the pending idea", mine.Ideas)
	}
}

// TestGetIdeaModerationGate: a suppressed idea reads as not-found for
// strangers (anonymous included) over MCP too; the author still sees it,
// with its moderation state. An admin passes the gate.
func TestGetIdeaModerationGate(t *testing.T) {
	tls := newTestTools(t)
	idea := &store.Idea{Author: "alice", AuthorDisplay: "Alice", Title: "Unreviewed", Body: "detail", Visibility: store.VisibilityPublic, Status: store.StatusOffered}
	if err := tls.cfg.Store.Create(idea); err != nil {
		t.Fatalf("Store.Create: %v", err)
	}

	for _, token := range []string{"", "cookie-token"} { // anonymous, unrelated carol
		if _, _, err := tls.getIdea(context.Background(), callReq(token), getIdeaInput{ID: idea.ID}); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("getIdea as %q: err = %v, want ErrNotFound", token, err)
		}
	}
	_, out, err := tls.getIdea(context.Background(), callReq("github-token"), getIdeaInput{ID: idea.ID})
	if err != nil {
		t.Fatalf("getIdea as author: %v", err)
	}
	if out.ModerationState != store.ModerationPending {
		t.Fatalf("author view moderationState = %q, want pending", out.ModerationState)
	}

	// Approval publishes it; anonymous reads then work.
	if _, err := tls.cfg.Store.Moderate(idea.ID, store.ModerationApproved, "root", "", 0); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if _, out, err := tls.getIdea(context.Background(), callReq(""), getIdeaInput{ID: idea.ID}); err != nil || out.ModerationState != store.ModerationApproved {
		t.Fatalf("getIdea anonymous after approval: %v %+v", err, out)
	}

	// A flagged idea hides again, but an admin can still read it.
	t.Setenv("DIBS_ADMINS", "root")
	if _, err := tls.cfg.Store.Moderate(idea.ID, store.ModerationFlagged, "root", "reported", 0); err != nil {
		t.Fatalf("flag: %v", err)
	}
	if _, _, err := tls.getIdea(context.Background(), callReq(""), getIdeaInput{ID: idea.ID}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("getIdea anonymous while flagged: err = %v, want ErrNotFound", err)
	}
	// Give the hub a root bearer token and confirm the admin read path.
	tls.cfg.Hub = &auth.FakeHub{
		Sessions:     map[string]auth.Identity{"cookie-token": {Username: "carol"}},
		BearerTokens: map[string]auth.Identity{"github-token": {Username: "alice"}, "root-token": {Username: "root"}},
	}
	if _, out, err := tls.getIdea(context.Background(), callReq("root-token"), getIdeaInput{ID: idea.ID}); err != nil || out.ModerationState != store.ModerationFlagged {
		t.Fatalf("getIdea as admin while flagged: %v %+v", err, out)
	}
}
