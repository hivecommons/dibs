// Matchmaker settlement API: LLM-assisted refinement, the prefilled
// GitHub-issue launch URL, and the ideator's "I filed it" confirmation.
//
// Dibs never opens the issue itself in this flow — the ideator's browser is
// pointed at github.com/{org}/{repo}/issues/new with title/body/labels
// prefilled, so the issue is filed under THEIR account and GitHub natively
// attributes it to them. Dibs just records the resulting issue URL
// (accepted → issue_launched → settled).
package api

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/hivecommons/dibs/pkg/notify"
	"github.com/hivecommons/dibs/pkg/ratelimit"
	"github.com/hivecommons/dibs/pkg/registry"
	"github.com/hivecommons/dibs/pkg/settle"
	"github.com/hivecommons/dibs/pkg/store"
)

// registerSettlement mounts the refine/launch/confirm routes.
func (a *API) registerSettlement(mux Router, basePath string) {
	mux.HandleFunc("POST "+basePath+"/api/refine", a.limited(ratelimit.OpRefine, a.handleRefine))
	mux.HandleFunc("POST "+basePath+"/api/ideas/{id}/launch", a.handleLaunch)
	mux.HandleFunc("POST "+basePath+"/api/ideas/{id}/confirm-issue", a.handleConfirmIssue)
}

// errIdeaNotAccepted is launch's answer while an idea is still waiting on
// the venue owner's accept — one message, so the three arms cannot drift.
const errIdeaNotAccepted = "idea must be accepted before launching the issue"

type refineInput struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	// RepoID, when set, tailors the draft to that repo (the pre-submission
	// expansion); empty means the generic posting-time refinement.
	RepoID string `json:"repoID"`
}

type refineOutput struct {
	// Refined is false when no LLM is configured (or it failed) — the
	// caller should skip the refinement step; Title/Body echo the input.
	Refined bool   `json:"refined"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	// ActionableDetail is the hint for the author's input, evaluated
	// before refinement so it describes what the author wrote, not the
	// LLM's suggestion.
	ActionableDetail store.ActionableDetail `json:"actionableDetail"`
}

// handleRefine runs the LLM refinement. The result is ONLY a suggestion:
// nothing is persisted — the user edits and decides what to keep.
func (a *API) handleRefine(w http.ResponseWriter, r *http.Request) {
	var in refineInput
	if !decodeInput(w, r, &in) {
		return
	}
	if in.Title == "" || in.Body == "" {
		writeError(w, http.StatusBadRequest, "title and body are required")
		return
	}
	out := refineOutput{Title: in.Title, Body: in.Body, ActionableDetail: store.EvaluateActionableDetail(in.Title, in.Body)}
	if a.Engine != nil {
		var rp *registry.RepoProfile
		if in.RepoID != "" {
			p, err := a.Registry.Get(in.RepoID)
			if err != nil || !p.Listed() {
				writeError(w, http.StatusNotFound, "repo not found")
				return
			}
			rp = p
		}
		if d := a.Engine.Refine(r.Context(), in.Title, in.Body, rp); d != nil {
			out.Refined, out.Title, out.Body = true, d.Title, d.Body
		}
	}
	writeJSON(w, http.StatusOK, out)
}

type launchInput struct {
	// Title/Body override the defaults (the user-edited, LLM-expanded
	// draft). Empty means use the idea's own title/body.
	Title string `json:"title"`
	Body  string `json:"body"`
}

// handleLaunch builds the prefilled GitHub new-issue URL for an ACCEPTED
// idea's target repo and records that the ideator launched it
// (accepted → issue_launched). Idempotent from issue_launched: re-launching
// just rebuilds the URL. A suppressed idea cannot launch: quarantine blocks
// new downstream work.
func (a *API) handleLaunch(w http.ResponseWriter, r *http.Request) {
	idea := a.loadAuthorized(w, r, true)
	if idea == nil {
		return
	}
	if msg := moderationBlockMsg(idea); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	var in launchInput
	if !decodeInput(w, r, &in) {
		return
	}
	if idea.TargetRepo == "" {
		// An offer to a registered venue only sets the target once the
		// owner accepts, so an offered idea without one is waiting on that.
		if idea.Status == store.StatusOffered {
			writeError(w, http.StatusBadRequest, errIdeaNotAccepted)
			return
		}
		writeError(w, http.StatusBadRequest, "idea has no target repo")
		return
	}
	// A registered venue — hive-synced, seeded, or an approved
	// self-registration — has an owner on our side who must accept first;
	// a bare external target launches straight from offered (see
	// offerExternal). A self-registration that lost its listing degrades
	// to the external path.
	rp, regErr := a.Registry.Get(idea.TargetRepo)
	registered := regErr == nil && rp.Listed()
	// The footer stays the external one for a self-registered repo: no
	// hive will pick the issue up (#928).
	hiveManaged := registered && rp.Source != registry.SourceSelf
	switch idea.Status {
	case store.StatusAccepted, store.StatusIssueLaunched:
	case store.StatusOffered:
		if registered {
			writeError(w, http.StatusBadRequest, errIdeaNotAccepted)
			return
		}
	default:
		writeError(w, http.StatusBadRequest, errIdeaNotAccepted)
		return
	}
	title := in.Title
	if title == "" {
		title = settle.IssueTitle(idea)
	}
	body := in.Body
	if body == "" {
		body = idea.Body
	}
	fullBody := settle.LaunchBodyFor(body, hiveManaged, idea.ID)
	issueURL, truncated := settle.NewIssueURLFor(idea.TargetRepo, title, fullBody, hiveManaged, idea.ID)

	// A relaunch changes nothing, so it does not touch UpdatedAt, but it still
	// goes through Mutate: the moderation check has to see the stored record.
	touch := idea.Status != store.StatusIssueLaunched
	if _, err := a.Store.Mutate(idea.ID, touch, func(i *store.Idea) error {
		if err := requireApproved(i); err != nil {
			return err
		}
		return i.TransitionTo(store.StatusIssueLaunched, "launch")
	}); err != nil {
		writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"url":       issueURL,
		"repoID":    idea.TargetRepo,
		"title":     title,
		"fullBody":  fullBody,
		"truncated": truncated,
	})
}

type confirmInput struct {
	IssueURL string `json:"issueURL"`
}

// handleConfirmIssue is the ideator's "I filed it — here's the link": the
// pasted URL must be a real github.com/{org}/{repo}/issues/N URL on the
// accepting repo. It completes settlement and feeds the credit wall. A
// suppressed idea cannot settle — an already-filed GitHub issue is never
// revoked, but a quarantined idea stops new downstream work.
func (a *API) handleConfirmIssue(w http.ResponseWriter, r *http.Request) {
	idea := a.loadAuthorized(w, r, true)
	if idea == nil {
		return
	}
	if msg := moderationBlockMsg(idea); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	var in confirmInput
	if !decodeInput(w, r, &in) {
		return
	}
	if idea.Status != store.StatusAccepted && idea.Status != store.StatusIssueLaunched {
		writeError(w, http.StatusBadRequest, "idea is not awaiting an issue confirmation")
		return
	}
	if idea.TargetRepo == "" {
		writeError(w, http.StatusBadRequest, "idea has no target repo")
		return
	}
	in.IssueURL = strings.TrimSpace(in.IssueURL)
	if err := settle.ValidateIssueURL(in.IssueURL, idea.TargetRepo); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// The URL shape alone proves nothing: any existing issue on the target
	// repo matches it. Settlement credits the ideator on the public wall and
	// leaderboard, so the issue must really be theirs — fetched from GitHub
	// and checked for author, age, and kind before the idea flips to
	// settled.
	if !a.verifyFiledIssue(w, r, idea, in.IssueURL) {
		return
	}
	settled, err := a.Store.Mutate(idea.ID, true, func(i *store.Idea) error {
		if err := requireApproved(i); err != nil {
			return err
		}
		if err := i.TransitionTo(store.StatusSettled, "settle"); err != nil {
			return err
		}
		i.IssueURL = in.IssueURL
		if i.SettledAt.IsZero() {
			i.SettledAt = timeNow()
		}
		return nil
	})
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	// Tell the accepting repo's owner the credited issue landed.
	if rp, err := a.Registry.Get(settled.TargetRepo); err == nil && !strings.EqualFold(rp.Owner, settled.Author) {
		a.notifyAdd(rp.Owner, notify.KindIssue,
			settled.AuthorDisplay+" filed the idea “"+settled.Title+"” as an issue on "+rp.RepoID+": "+in.IssueURL,
			settled.ID, rp.RepoID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": "settled", "idea": a.publicIdeaView(settled, identity(r).Username)})
}

// verifyFiledIssue resolves issueURL on GitHub and checks it is an issue the
// ideator filed for this idea (settle.VerifyFiledIssue). It writes the error
// response itself and reports whether the caller may proceed. A nil Issues
// lookup skips verification.
func (a *API) verifyFiledIssue(w http.ResponseWriter, r *http.Request, idea *store.Idea, issueURL string) bool {
	if a.Issues == nil {
		return true
	}
	number, err := settle.IssueNumber(issueURL)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return false
	}
	issue, err := a.Issues.GetIssue(r.Context(), idea.TargetRepo, number)
	switch {
	case errors.Is(err, settle.ErrIssueNotFound):
		writeError(w, http.StatusBadRequest, "that issue does not exist on "+idea.TargetRepo)
		return false
	case err != nil:
		slog.Warn("api verifying confirmed issue failed", "idea_id", idea.ID, "repo_id", idea.TargetRepo, "err", err)
		writeError(w, http.StatusBadGateway, "could not verify the issue with GitHub — try again shortly")
		return false
	}
	if err := settle.VerifyFiledIssue(issue, idea); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}
