package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hivecommons/dibs/pkg/agenttoken"
	"github.com/hivecommons/dibs/pkg/auth"
	"github.com/hivecommons/dibs/pkg/deps"
	"github.com/hivecommons/dibs/pkg/registry"
	"github.com/hivecommons/dibs/pkg/store"
)

// newAgentTokenServer wires the full handler with a fake hub (sessions:
// "alice-session"→alice; GitHub bearer "alice-gh"→alice) and an agent-token
// store, so the mint → use → revoke flow runs through the real middleware
// and CSRF guard. It returns the fake hub so a test can shape what the hub
// would accept.
func newAgentTokenServer(t *testing.T) (http.Handler, *auth.FakeHub) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.New(dir)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	reg, err := registry.New(dir)
	if err != nil {
		t.Fatalf("registry.New: %v", err)
	}
	if err := reg.Merge([]registry.RepoProfile{{RepoID: "kubestellar/dibs", HiveID: "hive-ks", Owner: "alice"}}); err != nil {
		t.Fatalf("registry.Merge: %v", err)
	}
	tokens, err := agenttoken.New(dir)
	if err != nil {
		t.Fatalf("agenttoken.New: %v", err)
	}
	hub := &auth.FakeHub{
		Sessions:     map[string]auth.Identity{"alice-session": {Username: "alice", DisplayName: "Alice A"}},
		BearerTokens: map[string]auth.Identity{"alice-gh": {Username: "alice", DisplayName: "Alice A"}},
	}
	return New(Config{
		BasePath: "",
		HubURL:   "https://hive.kubestellar.io",
		Hub:      hub,
		Deps:     deps.Deps{Store: st, Registry: reg, AgentTokens: tokens},
		Version:  "test-hash",
	}), hub
}

func doBearer(t *testing.T, h http.Handler, method, path, token string, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAgentTokenMintedWithBearerCredential(t *testing.T) {
	h, _ := newAgentTokenServer(t)

	// A GitHub bearer token the hub accepts authenticates the minting call
	// with no session cookie at all — the one-time sign-in that buys an
	// unattended client a durable credential.
	rec := doBearer(t, h, http.MethodPost, "/api/agent-tokens", "alice-gh", `{"name":"nightly poller"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("mint with bearer: status %d, body %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), agenttoken.TokenPrefix) {
		t.Fatalf("mint response missing the secret: %s", rec.Body.String())
	}

	// The same bearer credential lists what was minted...
	rec = doBearer(t, h, http.MethodGet, "/api/agent-tokens", "alice-gh", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "nightly poller") {
		t.Fatalf("list with bearer: status %d body %s", rec.Code, rec.Body.String())
	}
	// ...and a session cookie works too.
	rec = doJSON(t, h, http.MethodGet, "/api/agent-tokens", "alice-session", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "nightly poller") {
		t.Fatalf("list with session: status %d body %s", rec.Code, rec.Body.String())
	}
}

func TestAgentTokenIsScopedToMCP(t *testing.T) {
	h, hub := newAgentTokenServer(t)

	rec := doJSON(t, h, http.MethodPost, "/api/agent-tokens", "alice-session", map[string]any{"name": "mine"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("mint: status %d body %s", rec.Code, rec.Body.String())
	}
	secret := decode[struct {
		Token string `json:"token"`
	}](t, rec).Token

	// An agent token is not a session credential: the private API must
	// reject it, so a leaked agent token cannot drive the web surface —
	// offers, settlement, moderation, minting. The hub is made to accept
	// the secret to pin the stronger invariant: the middleware never even
	// forwards a dibs_ credential to the hub.
	hub.BearerTokens[secret] = auth.Identity{Username: "alice", DisplayName: "Alice A"}
	rec = doBearer(t, h, http.MethodGet, "/api/agent-tokens", secret, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("agent token on the private API: status %d, want 401", rec.Code)
	}
	rec = doBearer(t, h, http.MethodPost, "/api/agent-tokens", secret, `{"name":"escalate"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("agent token minting more tokens: status %d, want 401", rec.Code)
	}
}

func TestAgentTokenRevokedThroughTheAPI(t *testing.T) {
	h, _ := newAgentTokenServer(t)

	rec := doJSON(t, h, http.MethodPost, "/api/agent-tokens", "alice-session", map[string]any{"name": "retire me"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("mint: status %d body %s", rec.Code, rec.Body.String())
	}
	created := decode[struct {
		ID string `json:"id"`
	}](t, rec)

	rec = doJSON(t, h, http.MethodDelete, "/api/agent-tokens/"+created.ID, "alice-session", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke: status %d body %s", rec.Code, rec.Body.String())
	}
	// The revocation is visible in the listing.
	rec = doJSON(t, h, http.MethodGet, "/api/agent-tokens", "alice-session", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "revokedAt") {
		t.Fatalf("listing must show the revoked token: status %d body %s", rec.Code, rec.Body.String())
	}
}
