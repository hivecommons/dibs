package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/hivecommons/dibs/pkg/agenttoken"
	"github.com/hivecommons/dibs/pkg/ratelimit"
)

// registerAgentTokenRoutes mounts the agent-token management routes: the
// mint/list/revoke surface for the durable credentials non-interactive
// clients (MCP endpoint, ingest pollers) authenticate with. Every route is
// behind auth.Middleware like the rest of the private API, so minting
// requires a live hub session or a hub-accepted bearer token — the one-time
// cost that buys an unattended client a credential that never expires with
// a browser session. Only minting is rate-limited: it is the route that
// grows the store, so a client cannot loop mint+revoke for unbounded
// fsynced store writes (each loop pass is charged a mint). Revocation is
// deliberately free: it only shrinks the store — at most once per token,
// never for a 404 or an idempotent repeat — and a leaked token must stay
// revocable at the moment its owner's mint budget is already spent.
func (a *API) registerAgentTokenRoutes(mux Router, basePath string) {
	mux.HandleFunc("GET "+basePath+"/api/agent-tokens", a.handleListAgentTokens)
	mux.HandleFunc("POST "+basePath+"/api/agent-tokens", a.limited(ratelimit.OpAgentToken, a.handleCreateAgentToken))
	mux.HandleFunc("DELETE "+basePath+"/api/agent-tokens/{id}", a.handleRevokeAgentToken)
	mux.HandleFunc("GET "+basePath+"/api/admin/agent-tokens", a.handleAdminListAgentTokens)
	mux.HandleFunc("DELETE "+basePath+"/api/admin/agent-tokens/{id}", a.handleAdminRevokeAgentToken)
}

// agentTokenView is one listed token. The plaintext secret is never here:
// it exists only in the creation response.
type agentTokenView struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	CreatedAt string  `json:"createdAt"`
	LastUsed  string  `json:"lastUsed,omitempty"`
	RevokedAt *string `json:"revokedAt,omitempty"`
}

func viewAgentToken(t agenttoken.Token) agentTokenView {
	v := agentTokenView{ID: t.ID, Name: t.Name, CreatedAt: t.CreatedAt.UTC().Format(time.RFC3339)}
	if !t.LastUsed.IsZero() {
		v.LastUsed = t.LastUsed.UTC().Format(time.RFC3339)
	}
	if t.RevokedAt != nil {
		rfc := t.RevokedAt.UTC().Format(time.RFC3339)
		v.RevokedAt = &rfc
	}
	return v
}

// handleListAgentTokens returns the caller's tokens (never anyone else's).
// Like the notification feed, an unwired store degrades to an empty list.
func (a *API) handleListAgentTokens(w http.ResponseWriter, r *http.Request) {
	if a.AgentTokens == nil {
		writeJSON(w, http.StatusOK, map[string]any{"tokens": []agentTokenView{}})
		return
	}
	tokens := a.AgentTokens.ListByOwner(identity(r).Username)
	views := make([]agentTokenView, 0, len(tokens))
	for _, t := range tokens {
		views = append(views, viewAgentToken(t))
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": views})
}

// handleCreateAgentToken mints a token for the signed-in caller and returns
// the plaintext secret exactly once.
func (a *API) handleCreateAgentToken(w http.ResponseWriter, r *http.Request) {
	if a.AgentTokens == nil {
		writeError(w, http.StatusServiceUnavailable, "agent tokens unavailable")
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if !decodeInput(w, r, &in) {
		return
	}
	rec, secret, err := a.AgentTokens.Create(identity(r).Username, in.Name)
	var ve *agenttoken.ValidationError
	switch {
	case errors.Is(err, agenttoken.ErrTooMany):
		writeError(w, http.StatusConflict, "agent token limit reached; revoke one first")
	case errors.As(err, &ve):
		writeError(w, http.StatusBadRequest, ve.Msg)
	case err != nil:
		internalError(w, r, err)
	default:
		writeJSON(w, http.StatusCreated, map[string]any{
			"id": rec.ID, "name": rec.Name, "token": secret,
			"createdAt": rec.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
}

// handleRevokeAgentToken revokes one of the caller's tokens. Unknown or
// other-owned IDs are a plain 404: the caller cannot learn which IDs exist.
func (a *API) handleRevokeAgentToken(w http.ResponseWriter, r *http.Request) {
	if a.AgentTokens == nil {
		writeError(w, http.StatusServiceUnavailable, "agent tokens unavailable")
		return
	}
	ok, err := a.AgentTokens.Revoke(identity(r).Username, r.PathValue("id"))
	if err != nil {
		internalError(w, r, err)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "agent token not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}

// handleAdminListAgentTokens lists one user's tokens (?owner=<login>) so an
// admin can find the ID of a leaked token. Admin only; never returns secrets.
func (a *API) handleAdminListAgentTokens(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	owner := r.URL.Query().Get("owner")
	if owner == "" {
		writeError(w, http.StatusBadRequest, "owner is required")
		return
	}
	views := []agentTokenView{}
	if a.AgentTokens != nil {
		for _, t := range a.AgentTokens.ListByOwner(owner) {
			views = append(views, viewAgentToken(t))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": views})
}

// handleAdminRevokeAgentToken revokes any user's token by ID. Admin only.
func (a *API) handleAdminRevokeAgentToken(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	if a.AgentTokens == nil {
		writeError(w, http.StatusServiceUnavailable, "agent tokens unavailable")
		return
	}
	ok, err := a.AgentTokens.RevokeAny(r.PathValue("id"))
	if err != nil {
		internalError(w, r, err)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "agent token not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}
