package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/hivecommons/dibs/pkg/agenttoken"
	"github.com/hivecommons/dibs/pkg/ratelimit"
)

// stubAgentTokens stubs the AgentTokenStore seam for error-arm tests.
type stubAgentTokens struct {
	create    func(owner, name string) (agenttoken.Token, string, error)
	list      func(owner string) []agenttoken.Token
	revoke    func(owner, id string) (bool, error)
	revokeAny func(id string) (bool, error)
}

func (s *stubAgentTokens) Create(owner, name string) (agenttoken.Token, string, error) {
	if s.create == nil {
		return agenttoken.Token{}, "", errors.New("stub: create not wired")
	}
	return s.create(owner, name)
}

func (s *stubAgentTokens) ListByOwner(owner string) []agenttoken.Token {
	if s.list == nil {
		return nil
	}
	return s.list(owner)
}

func (s *stubAgentTokens) Revoke(owner, id string) (bool, error) {
	if s.revoke == nil {
		return false, errors.New("stub: revoke not wired")
	}
	return s.revoke(owner, id)
}

func (s *stubAgentTokens) RevokeAny(id string) (bool, error) {
	if s.revokeAny == nil {
		return false, errors.New("stub: revokeAny not wired")
	}
	return s.revokeAny(id)
}

func newAgentTokenFixture(t *testing.T) (*API, *http.ServeMux, *agenttoken.Store) {
	t.Helper()
	a, mux := newAPIFixture(t)
	tokens, err := agenttoken.New(t.TempDir())
	if err != nil {
		t.Fatalf("agenttoken.New: %v", err)
	}
	a.AgentTokens = tokens
	return a, mux, tokens
}

func mustCreateAgentToken(t *testing.T, mux *http.ServeMux, user, name string) (map[string]any, string) {
	t.Helper()
	rec := do(t, mux, ident(user), http.MethodPost, "/api/agent-tokens", `{"name":"`+name+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create for %s: status %d body %s", user, rec.Code, rec.Body.String())
	}
	body := decodeBody[map[string]any](t, rec)
	secret, _ := body["token"].(string)
	if secret == "" {
		t.Fatalf("create response missing secret: %v", body)
	}
	return body, secret
}

func tokenID(t *testing.T, body map[string]any) string {
	t.Helper()
	id, _ := body["id"].(string)
	if id == "" {
		t.Fatalf("create response missing id: %v", body)
	}
	return id
}

func TestCreateAgentToken(t *testing.T) {
	_, mux, tokens := newAgentTokenFixture(t)

	rec := do(t, mux, ident("alice"), http.MethodPost, "/api/agent-tokens", `{"name":"nightly poller"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	body := decodeBody[map[string]any](t, rec)
	secret, _ := body["token"].(string)
	if !strings.HasPrefix(secret, agenttoken.TokenPrefix) {
		t.Fatalf("response missing secret: %v", body)
	}
	if body["name"] != "nightly poller" || body["id"] == "" || body["createdAt"] == "" {
		t.Fatalf("response missing fields: %v", body)
	}
	// The minted secret authenticates its owner on the MCP surface.
	owner, err := tokens.Verify(secret)
	if err != nil || owner != "alice" {
		t.Fatalf("Verify: owner=%q err=%v", owner, err)
	}
	// The secret is stored hashed, never in plaintext.
	listed := tokens.ListByOwner("alice")
	if len(listed) != 1 || listed[0].Hash == secret {
		t.Fatalf("stored record wrong: %+v", listed)
	}
}

func TestCreateAgentTokenInputValidation(t *testing.T) {
	_, mux, _ := newAgentTokenFixture(t)

	cases := []struct {
		name string
		body string
		want int
	}{
		{"invalid JSON", `{name`, http.StatusBadRequest},
		{"empty name", `{"name":"  "}`, http.StatusBadRequest},
		{"missing name", `{}`, http.StatusBadRequest},
		{"long name", `{"name":"` + strings.Repeat("n", agenttoken.MaxNameLen+1) + `"}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		rec := do(t, mux, ident("alice"), http.MethodPost, "/api/agent-tokens", tc.body)
		if rec.Code != tc.want {
			t.Errorf("%s: status = %d, want %d, body %s", tc.name, rec.Code, tc.want, rec.Body.String())
		}
	}
}

func TestCreateAgentTokenOverCap(t *testing.T) {
	_, mux, _ := newAgentTokenFixture(t)
	for i := 0; i < agenttoken.MaxPerOwner; i++ {
		rec := do(t, mux, ident("alice"), http.MethodPost, "/api/agent-tokens", `{"name":"t"}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create %d: status %d body %s", i, rec.Code, rec.Body.String())
		}
	}
	rec := do(t, mux, ident("alice"), http.MethodPost, "/api/agent-tokens", `{"name":"over"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("over cap: status %d, want 409, body %s", rec.Code, rec.Body.String())
	}
}

func TestCreateAgentTokenStoreErrors(t *testing.T) {
	a, mux := newAPIFixture(t)

	a.AgentTokens = &stubAgentTokens{create: func(owner, name string) (agenttoken.Token, string, error) {
		return agenttoken.Token{}, "", &agenttoken.ValidationError{Msg: "owner is required"}
	}}
	rec := do(t, mux, ident("alice"), http.MethodPost, "/api/agent-tokens", `{"name":"x"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("validation error: status %d, want 400", rec.Code)
	}

	boom := errors.New("disk on fire")
	a.AgentTokens = &stubAgentTokens{create: func(owner, name string) (agenttoken.Token, string, error) {
		return agenttoken.Token{}, "", boom
	}}
	rec = do(t, mux, ident("alice"), http.MethodPost, "/api/agent-tokens", `{"name":"x"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("storage error: status %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "disk on fire") {
		t.Fatal("500 body leaked the underlying error")
	}
}

func TestListAgentTokens(t *testing.T) {
	_, mux, tokens := newAgentTokenFixture(t)
	// Alice's first token is used on the MCP surface so its listing shows
	// a lastUsed stamp.
	_, usedSecret := mustCreateAgentToken(t, mux, "alice", "laptop")
	if _, err := tokens.Verify(usedSecret); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if _, _, err := tokens.Create("alice", "server"); err != nil {
		t.Fatalf("Create alice 2: %v", err)
	}
	if _, _, err := tokens.Create("bob", "bobs"); err != nil {
		t.Fatalf("Create bob: %v", err)
	}

	rec := do(t, mux, ident("alice"), http.MethodGet, "/api/agent-tokens", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Tokens []map[string]any `json:"tokens"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response is not JSON: %v", err)
	}
	if len(body.Tokens) != 2 {
		t.Fatalf("alice listed %d tokens, want 2: %+v", len(body.Tokens), body.Tokens)
	}
	sawLastUsed := false
	for _, tok := range body.Tokens {
		if _, has := tok["token"]; has {
			t.Fatalf("listing leaked the plaintext secret: %v", tok)
		}
		if tok["name"] == "bobs" {
			t.Fatalf("listing leaked another user's token: %v", tok)
		}
		if tok["name"] == "laptop" {
			if lu, _ := tok["lastUsed"].(string); lu != "" {
				sawLastUsed = true
			}
		}
	}
	if !sawLastUsed {
		t.Fatalf("used token's listing must show lastUsed: %+v", body.Tokens)
	}
}

func TestListAgentTokensUnwired(t *testing.T) {
	_, mux := newAPIFixture(t) // no AgentTokens wired
	rec := do(t, mux, ident("alice"), http.MethodGet, "/api/agent-tokens", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (degrades to empty list)", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"tokens":[]`) {
		t.Fatalf("unwired listing must be empty: %s", rec.Body.String())
	}
}

func TestAgentTokenWriteRoutesUnwired(t *testing.T) {
	_, mux := newAPIFixture(t)
	rec := do(t, mux, ident("alice"), http.MethodPost, "/api/agent-tokens", `{"name":"x"}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("create status = %d, want 503", rec.Code)
	}
	rec = do(t, mux, ident("alice"), http.MethodDelete, "/api/agent-tokens/whatever", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("revoke status = %d, want 503", rec.Code)
	}
}

func TestRevokeAgentToken(t *testing.T) {
	_, mux, tokens := newAgentTokenFixture(t)
	body, secret := mustCreateAgentToken(t, mux, "alice", "mine")
	id := tokenID(t, body)

	// Another user cannot revoke it (and learns nothing).
	if r := do(t, mux, ident("bob"), http.MethodDelete, "/api/agent-tokens/"+id, ""); r.Code != http.StatusNotFound {
		t.Fatalf("foreign revoke: status %d, want 404", r.Code)
	}
	if r := do(t, mux, ident("alice"), http.MethodDelete, "/api/agent-tokens/no-such-id", ""); r.Code != http.StatusNotFound {
		t.Fatalf("unknown id: status %d, want 404", r.Code)
	}
	if r := do(t, mux, ident("alice"), http.MethodDelete, "/api/agent-tokens/"+id, ""); r.Code != http.StatusOK {
		t.Fatalf("revoke: status %d, want 200, body %s", r.Code, r.Body.String())
	}
	if _, err := tokens.Verify(secret); !errors.Is(err, agenttoken.ErrUnverified) {
		t.Fatalf("revoked secret still verifies: %v", err)
	}
	// Idempotent.
	if r := do(t, mux, ident("alice"), http.MethodDelete, "/api/agent-tokens/"+id, ""); r.Code != http.StatusOK {
		t.Fatalf("repeat revoke: status %d, want 200", r.Code)
	}
}

func TestRevokeAgentTokenStoreError(t *testing.T) {
	a, mux := newAPIFixture(t)
	boom := errors.New("disk on fire")
	a.AgentTokens = &stubAgentTokens{revoke: func(owner, id string) (bool, error) { return false, boom }}
	rec := do(t, mux, ident("alice"), http.MethodDelete, "/api/agent-tokens/x", "")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "disk on fire") {
		t.Fatal("500 body leaked the underlying error")
	}
}

func TestAgentTokenRoutesBehindBasePath(t *testing.T) {
	tokens, err := agenttoken.New(t.TempDir())
	if err != nil {
		t.Fatalf("agenttoken.New: %v", err)
	}
	a := &API{AgentTokens: tokens}
	mux := http.NewServeMux()
	a.Register(mux, "/ideas")

	rec := do(t, mux, ident("alice"), http.MethodPost, "/ideas/api/agent-tokens", `{"name":"prefixed"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("prefixed create: status %d, body %s", rec.Code, rec.Body.String())
	}
	rec = do(t, mux, ident("alice"), http.MethodGet, "/ideas/api/agent-tokens", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "prefixed") {
		t.Fatalf("prefixed list: status %d body %s", rec.Code, rec.Body.String())
	}
}

// Only minting is budgeted. Revocation must stay available after the mint
// budget is spent — that is exactly the moment revoking a leaked token
// matters most — and leaving it free is safe: a revoke only shrinks the
// store (at most once per token; a 404 or an idempotent repeat writes
// nothing), so a mint+revoke loop stays bounded by the mint budget alone.
func TestAgentTokenMintRateLimited(t *testing.T) {
	a, mux, _ := newAgentTokenFixture(t)
	l, err := ratelimit.New(t.TempDir(), map[ratelimit.Op]ratelimit.Budget{
		ratelimit.OpAgentToken: {PerHour: 1, PerDay: 1},
	})
	if err != nil {
		t.Fatalf("ratelimit.New: %v", err)
	}
	a.Limiter = l

	body, _ := mustCreateAgentToken(t, mux, "alice", "first")
	rec := do(t, mux, ident("alice"), http.MethodPost, "/api/agent-tokens", `{"name":"second"}`)
	want429(t, rec)

	// The mint budget is spent, yet both a real revocation and a miss still
	// answer as the store decides, never 429.
	rec = do(t, mux, ident("alice"), http.MethodDelete, "/api/agent-tokens/"+tokenID(t, body), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke over mint budget: status %d, want 200, body %s", rec.Code, rec.Body.String())
	}
	rec = do(t, mux, ident("alice"), http.MethodDelete, "/api/agent-tokens/whatever", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown revoke over mint budget: status %d, want 404", rec.Code)
	}

	// The read-only listing is not budgeted either.
	rec = do(t, mux, ident("alice"), http.MethodGet, "/api/agent-tokens", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list: status %d, want 200", rec.Code)
	}
}

func TestAdminAgentTokens(t *testing.T) {
	t.Setenv("DIBS_ADMINS", "root")
	_, mux, tokens := newAgentTokenFixture(t)
	body, secret := mustCreateAgentToken(t, mux, "alice", "leaked")
	id := tokenID(t, body)

	// Non-admins are refused on both routes.
	if r := do(t, mux, ident("alice"), http.MethodGet, "/api/admin/agent-tokens?owner=alice", ""); r.Code != http.StatusForbidden {
		t.Fatalf("non-admin list: status %d, want 403", r.Code)
	}
	if r := do(t, mux, ident("alice"), http.MethodDelete, "/api/admin/agent-tokens/"+id, ""); r.Code != http.StatusForbidden {
		t.Fatalf("non-admin revoke: status %d, want 403", r.Code)
	}
	if r := do(t, mux, ident("root"), http.MethodGet, "/api/admin/agent-tokens", ""); r.Code != http.StatusBadRequest {
		t.Fatalf("list without owner: status %d, want 400", r.Code)
	}
	rec := do(t, mux, ident("root"), http.MethodGet, "/api/admin/agent-tokens?owner=alice", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), id) || strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("admin list: status %d body %s", rec.Code, rec.Body.String())
	}
	if r := do(t, mux, ident("root"), http.MethodDelete, "/api/admin/agent-tokens/no-such-id", ""); r.Code != http.StatusNotFound {
		t.Fatalf("unknown id: status %d, want 404", r.Code)
	}
	if r := do(t, mux, ident("root"), http.MethodDelete, "/api/admin/agent-tokens/"+id, ""); r.Code != http.StatusOK {
		t.Fatalf("admin revoke: status %d body %s", r.Code, r.Body.String())
	}
	if _, err := tokens.Verify(secret); !errors.Is(err, agenttoken.ErrUnverified) {
		t.Fatalf("admin-revoked secret still verifies: %v", err)
	}
}

func TestAdminAgentTokensUnwiredAndStoreError(t *testing.T) {
	t.Setenv("DIBS_ADMINS", "root")
	a, mux := newAPIFixture(t)
	rec := do(t, mux, ident("root"), http.MethodGet, "/api/admin/agent-tokens?owner=alice", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"tokens":[]`) {
		t.Fatalf("unwired list: status %d body %s", rec.Code, rec.Body.String())
	}
	if r := do(t, mux, ident("root"), http.MethodDelete, "/api/admin/agent-tokens/x", ""); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired revoke: status %d, want 503", r.Code)
	}
	a.AgentTokens = &stubAgentTokens{revokeAny: func(string) (bool, error) { return false, errors.New("disk on fire") }}
	r := do(t, mux, ident("root"), http.MethodDelete, "/api/admin/agent-tokens/x", "")
	if r.Code != http.StatusInternalServerError || strings.Contains(r.Body.String(), "disk on fire") {
		t.Fatalf("store error: status %d body %s", r.Code, r.Body.String())
	}
}
