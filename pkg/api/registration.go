// Repo self-registration API (#928): a signed-in user registers a GitHub
// repo they maintain as a matching venue, proving ownership with a
// .dibs.yml on the default branch that names their Dibs identity (read
// anonymously through the registry's proof client). A new registration is
// not listed until an admin approves it — the same review posture as idea
// moderation — and it is rate-limited per user.
package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/hivecommons/dibs/pkg/notify"
	"github.com/hivecommons/dibs/pkg/ratelimit"
	"github.com/hivecommons/dibs/pkg/registry"
	"github.com/hivecommons/dibs/pkg/settle"
)

// registerRegistrationRoutes mounts the self-registration routes.
func (a *API) registerRegistrationRoutes(mux Router, basePath string) {
	mux.HandleFunc("POST "+basePath+"/api/repos/{org}/{repo}/register", a.limited(ratelimit.OpRegister, a.handleRegisterRepo))
	mux.HandleFunc("GET "+basePath+"/api/admin/registrations", a.handleAdminRegistrations)
	mux.HandleFunc("POST "+basePath+"/api/admin/registrations/{org}/{repo}/moderate", a.handleAdminRegistrationModerate)
}

// handleRegisterRepo registers a repo the caller maintains. The .dibs.yml
// proof must already name them: this handler only verifies and records, it
// never writes the file. A registration is pending until an admin approves
// it, so a 201 here does not mean the repo is listed yet.
func (a *API) handleRegisterRepo(w http.ResponseWriter, r *http.Request) {
	id := identity(r)
	repoID := r.PathValue("org") + "/" + r.PathValue("repo")
	if err := settle.ValidateRepoID(repoID); err != nil {
		writeError(w, http.StatusBadRequest, "to register a repo, use the org/repo format of its GitHub path")
		return
	}
	if a.Proof == nil {
		writeError(w, http.StatusServiceUnavailable, "repo registration is not configured")
		return
	}
	owner, err := a.Proof.ReadProof(r.Context(), repoID)
	switch {
	case errors.Is(err, registry.ErrProofMissing):
		writeError(w, http.StatusBadRequest, "no "+registry.ProofFile+" on the default branch of "+repoID+
			" — commit one naming your Dibs identity (owner: "+id.Username+") and register again")
		return
	case err != nil:
		writeError(w, http.StatusBadGateway, "could not read "+registry.ProofFile+" from GitHub — try again shortly")
		return
	case !strings.EqualFold(owner, id.Username):
		writeError(w, http.StatusBadRequest, registry.ProofFile+" on "+repoID+" does not name your Dibs identity")
		return
	}
	rp, err := a.Registry.RegisterSelf(repoID, id.Username)
	switch {
	case errors.Is(err, registry.ErrAlreadyManaged):
		writeError(w, http.StatusConflict, "repo is already managed by a hive")
	case errors.Is(err, registry.ErrForbidden):
		writeError(w, http.StatusForbidden, "only the repo's registrant can re-register it")
	case err != nil:
		internalError(w, r, err)
	default:
		writeJSON(w, http.StatusCreated, rp)
	}
}

// handleAdminRegistrations lists the self-registration review queue. An
// optional ?state=<pending|approved|rejected|revoked> filter narrows it to
// one queue, the way the idea admin listing's ?moderation= does.
func (a *API) handleAdminRegistrations(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	want := r.URL.Query().Get("state")
	switch want {
	case "", registry.RegPending, registry.RegApproved, registry.RegRejected, registry.RegRevoked:
	default:
		writeError(w, http.StatusBadRequest, `state must be "pending", "approved", "rejected", or "revoked"`)
		return
	}
	repos := a.Registry.ListSelf()
	out := make([]registry.RepoProfile, 0, len(repos))
	for _, rp := range repos {
		if want != "" && rp.RegState != want {
			continue
		}
		out = append(out, rp.Public())
	}
	writeJSON(w, http.StatusOK, out)
}

// registrationModerateInput is an admin decision on a repo registration.
type registrationModerateInput struct {
	To     string `json:"to"`
	Reason string `json:"reason"`
}

// handleAdminRegistrationModerate applies an admin decision to a
// self-registration (approve, reject, or reopen to pending). The revocation
// a failed proof re-check causes is system-only: an admin does not set it
// by hand, and the next re-check would only re-set it.
func (a *API) handleAdminRegistrationModerate(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	var in registrationModerateInput
	if !decodeInput(w, r, &in) {
		return
	}
	repoID := r.PathValue("org") + "/" + r.PathValue("repo")
	existing, err := a.Registry.Get(repoID)
	if err != nil || existing.Source != registry.SourceSelf {
		writeError(w, http.StatusNotFound, "registration not found")
		return
	}
	updated, prev, err := a.Registry.ModerateRegistration(repoID, in.To)
	var ve *registry.ValidationError
	switch {
	case errors.As(err, &ve):
		writeError(w, http.StatusBadRequest, ve.Msg)
		return
	case errors.Is(err, registry.ErrNotFound):
		writeError(w, http.StatusNotFound, "registration not found")
		return
	case err != nil:
		internalError(w, r, err)
		return
	}
	// Tell the registrant what happened, the reason included, so a
	// rejection is actionable — the same posture as idea moderation. Only
	// a decision that moved the state notifies; an idempotent re-request
	// of the state the registration already has stays silent. prev comes
	// from inside ModerateRegistration's lock, so a re-check revocation
	// landing between the lookup above and the decision cannot make a
	// genuine transition compare equal and notify nobody.
	if updated.RegState != prev {
		a.notifyAdd(updated.Owner, notify.KindModeration,
			registrationNotice(updated, strings.TrimSpace(in.Reason)), "", updated.RepoID)
	}
	writeJSON(w, http.StatusOK, updated.Public())
}

// registrationNotice is the registrant-facing message for a registration
// decision.
func registrationNotice(rp *registry.RepoProfile, reason string) string {
	switch rp.RegState {
	case registry.RegApproved:
		return rp.RepoID + " is approved and now listed as a matching venue. Set acceptingIdeas, topics and appetite from your repos page to receive ideas."
	case registry.RegPending:
		return rp.RepoID + " was reopened for review."
	default: // rejected
		msg := rp.RepoID + " was rejected as a matching venue"
		if reason != "" {
			msg += ": " + reason
		}
		return msg + "."
	}
}
