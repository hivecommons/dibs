// Offers API: matching, offers, the repo-side feed, decisions, and the
// notification bell. Settlement itself moved to the matchmaker URL flow in
// settlement.go; accept only records the acceptance (plus the demoted
// legacy token-based settlement).
package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strings"

	"github.com/hivecommons/dibs/pkg/notify"
	"github.com/hivecommons/dibs/pkg/registry"
	"github.com/hivecommons/dibs/pkg/settle"
	"github.com/hivecommons/dibs/pkg/store"
)

const (
	// maxFeedCandidates caps the repo-side candidate feed (LLM cost control).
	maxFeedCandidates = 25
	// maxIdeaHiveMatches keeps idea match results focused: hive capacity first.
	maxIdeaHiveMatches = 1
	// maxIdeaCNCFMatches is the CNCF companion count shown after the hive match.
	maxIdeaCNCFMatches = 2
)

// registerOfferRoutes mounts the matching/settlement/notification routes.
func (a *API) registerOfferRoutes(mux Router, basePath string) {
	mux.HandleFunc("GET "+basePath+"/api/ideas/{id}/matches", a.handleIdeaMatches)
	mux.HandleFunc("POST "+basePath+"/api/ideas/{id}/matches/seen", a.handleIdeaMatchesSeen)
	mux.HandleFunc("POST "+basePath+"/api/ideas/{id}/offer", a.handleOffer)
	mux.HandleFunc("POST "+basePath+"/api/ideas/{id}/pass", a.handleIdeatorPass)
	mux.HandleFunc("GET "+basePath+"/api/repos/{org}/{repo}/feed", a.handleRepoFeed)
	mux.HandleFunc("POST "+basePath+"/api/repos/{org}/{repo}/decide", a.handleDecide)
	mux.HandleFunc("GET "+basePath+"/api/notifications", a.handleListNotifications)
	mux.HandleFunc("POST "+basePath+"/api/notifications/read", a.handleMarkRead)
}

// notifyAdd records a notification, logging (never failing the request) on
// store errors. No-op when notifications are not wired. The Warn line
// carries the kind and idea_id so a dropped notification can be attributed
// (issue #826); the drop itself is counted in dibs_notifications_total.
func (a *API) notifyAdd(user, kind, message, ideaID, repoID string) {
	if a.Notify == nil {
		return
	}
	if err := a.Notify.Add(user, kind, message, ideaID, repoID); err != nil {
		slog.Warn("api adding notification failed", "kind", kind, "idea_id", ideaID, "err", err)
	}
}

// MatchNotifier bridges the match engine's fresh-match events into the
// notification store. It NEVER notifies a repo owner about a private idea —
// private ideas reach repo owners only through an explicit offer.
type MatchNotifier struct{ Notify Notifier }

// NewMatch implements match.Notifier.
func (n *MatchNotifier) NewMatch(ideaAuthor, repoOwner string, idea *store.Idea, repo *registry.RepoProfile, score float64) {
	if n.Notify == nil {
		return
	}
	add := func(user, msg string) {
		if err := n.Notify.Add(user, notify.KindMatch, msg, idea.ID, repo.RepoID); err != nil {
			slog.Warn("api adding match notification failed", "kind", notify.KindMatch, "idea_id", idea.ID, "err", err)
		}
	}
	add(ideaAuthor, "Match: “"+idea.Title+"” fits "+repo.RepoID+".")
	if idea.Visibility == store.VisibilityPublic && !strings.EqualFold(repoOwner, ideaAuthor) {
		add(repoOwner, "Match: “"+idea.Title+"” fits "+repo.RepoID+".")
	}
}

// matchView is one scored candidate in either direction's feed.
type matchView struct {
	Repo   *registry.RepoProfile `json:"repo,omitempty"`
	Idea   *store.Idea           `json:"idea,omitempty"`
	Score  float64               `json:"score"`
	Reason string                `json:"reason"`
	ByLLM  bool                  `json:"byLLM"`
}

// handleIdeaMatches is the ideator side: candidate repos for one of the
// caller's own ideas, scored lazily and cached. Suppressed ideas get no
// matching: LLM spend on unreviewed content is exactly what moderation
// gates.
func (a *API) handleIdeaMatches(w http.ResponseWriter, r *http.Request) {
	idea := a.loadAuthorized(w, r, true)
	if idea == nil {
		return
	}
	if msg := moderationBlockMsg(idea); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if a.Engine == nil {
		writeError(w, http.StatusServiceUnavailable, "matching not configured")
		return
	}
	if _, err := a.Engine.EnsureTLDR(r.Context(), idea); err != nil {
		internalError(w, r, err)
		return
	}
	matches, err := a.Engine.MatchesForIdea(r.Context(), idea)
	if err != nil {
		internalError(w, r, err)
		return
	}
	cncf, err := a.Engine.CNCFMatchesForIdea(r.Context(), idea)
	if err != nil {
		internalError(w, r, err)
		return
	}
	views := []matchView{}
	for _, m := range matches {
		if len(views) >= maxIdeaHiveMatches {
			break
		}
		rp, err := a.Registry.Get(m.RepoID)
		if err != nil {
			continue // repo vanished from the registry since scoring
		}
		public := rp.Public()
		views = append(views, matchView{Repo: &public, Score: m.Score, Reason: m.Reason, ByLLM: m.ByLLM})
	}
	cncfViews := cncf[:0]
	for _, m := range cncf {
		if len(cncfViews) >= maxIdeaCNCFMatches {
			break
		}
		// Only a listed repo is a hive venue: a self-registration that is
		// pending, rejected or revoked must not silently hide the repo
		// from the non-hive CNCF suggestions (#928) — the same gate the
		// engine's nonHiveCNCF applies.
		if rp, err := a.Registry.Get(m.RepoID); err == nil && rp.Listed() {
			continue // already a listed venue; keep the CNCF section non-hive only
		}
		cncfViews = append(cncfViews, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"tldr": idea.TLDR, "matches": views, "cncf": cncfViews})
}

func (a *API) handleIdeaMatchesSeen(w http.ResponseWriter, r *http.Request) {
	idea := a.loadAuthorized(w, r, true)
	if idea == nil {
		return
	}
	updated, err := a.Store.Mutate(idea.ID, false, func(i *store.Idea) error {
		if !i.MatchesUpdatedAt.IsZero() {
			i.SuggestionsSeenAt = i.MatchesUpdatedAt
		}
		return nil
	})
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

type offerInput struct {
	RepoID string `json:"repoID"`
}

// handleOffer is the ideator swiping right: offer the idea to one repo. For
// a PRIVATE idea this is the explicit reveal — and only to that repo's
// owner. A suppressed idea makes no offers: the reveal would be invisible
// (the repo owner cannot see it) until approval anyway.
func (a *API) handleOffer(w http.ResponseWriter, r *http.Request) {
	idea := a.loadAuthorized(w, r, true)
	if idea == nil {
		return
	}
	if msg := moderationBlockMsg(idea); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	var in offerInput
	if !decodeInput(w, r, &in) {
		return
	}
	rp, err := a.Registry.Get(in.RepoID)
	if err != nil || rp.SelfEnded() {
		// Not a hive-managed venue: either the repo is unknown to the
		// registry, or its self-registration was rejected or revoked —
		// ended, with no removal path for the profile. The ideator may
		// still target ANY open-source GitHub repo: the external path,
		// the same degrade-to-external semantics handleLaunch gives a
		// registration that lost its listing, so an ended registration
		// cannot block the offer flow that worked for the repo before
		// it registered. The registered spelling keys the offer, the
		// way the registered path keys it.
		target := in.RepoID
		if err == nil {
			target = rp.RepoID
		}
		a.offerExternal(w, r, idea, target)
		return
	}
	// A pending self-registration is not a venue yet (#928): the offer is
	// refused with the same not-accepting answer a not-accepting hive repo
	// gives. The refusal is a weak existence oracle — a repo unknown to
	// the registry would take the external path below — but it names no
	// state and no registrant.
	if !rp.AcceptingIdeas || !rp.Listed() {
		writeError(w, http.StatusBadRequest, "repo is not accepting ideas")
		return
	}
	updated, err := a.Store.Mutate(idea.ID, true, func(i *store.Idea) error {
		if err := requireApproved(i); err != nil {
			return err
		}
		if o := i.OfferTo(rp.RepoID); o != nil && o.Status != store.OfferDeclined {
			return &store.ValidationError{Msg: "already offered to this repo"}
		}
		if err := i.TransitionTo(store.StatusOffered, "offer"); err != nil {
			return err
		}
		if o := i.OfferTo(rp.RepoID); o != nil {
			o.Status = store.OfferPending
			o.CreatedAt = timeNow()
			o.DecidedAt = nil
		} else {
			i.Offers = append(i.Offers, store.Offer{RepoID: rp.RepoID, Status: store.OfferPending, CreatedAt: timeNow()})
		}
		return nil
	})
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	a.notifyAdd(rp.Owner, notify.KindOffer,
		updated.AuthorDisplay+" offered the idea “"+updated.Title+"” to "+rp.RepoID+".", updated.ID, rp.RepoID)
	writeJSON(w, http.StatusOK, updated)
}

// offerExternal records an offer aimed at a repo OUTSIDE the hive registry.
// There is no repo owner on our side to notify or to accept, so the repo
// becomes the idea's launch target immediately: the ideator proceeds
// straight to the credited-issue launch flow (offered → issue_launched →
// settled). A private idea reveals nothing here — nobody on our side can
// see it, and the reveal happens only when the ideator files the public
// GitHub issue themselves.
func (a *API) offerExternal(w http.ResponseWriter, r *http.Request, idea *store.Idea, repoID string) {
	if err := settle.ValidateRepoID(repoID); err != nil {
		writeError(w, http.StatusBadRequest, "not a hive-managed repo — to target any GitHub repo, use the org/repo format")
		return
	}
	updated, err := a.Store.Mutate(idea.ID, true, func(i *store.Idea) error {
		if err := requireApproved(i); err != nil {
			return err
		}
		if o := i.OfferTo(repoID); o != nil && o.Status != store.OfferDeclined {
			return &store.ValidationError{Msg: "already offered to this repo"}
		}
		if err := i.TransitionTo(store.StatusOffered, "offer"); err != nil {
			return err
		}
		if o := i.OfferTo(repoID); o != nil {
			o.Status = store.OfferPending
			o.External = true
			o.CreatedAt = timeNow()
			o.DecidedAt = nil
		} else {
			i.Offers = append(i.Offers, store.Offer{RepoID: repoID, Status: store.OfferPending, External: true, CreatedAt: timeNow()})
		}
		// No acceptance step: the external repo is the launch target now.
		i.TargetRepo = repoID
		return nil
	})
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	a.notifyAdd(updated.Author, notify.KindOffer,
		"“"+updated.Title+"” aimed at "+repoID+" (external). File the GitHub issue when ready.",
		updated.ID, repoID)
	writeJSON(w, http.StatusOK, updated)
}

// handleIdeatorPass is the ideator swiping left on a suggested repo.
func (a *API) handleIdeatorPass(w http.ResponseWriter, r *http.Request) {
	idea := a.loadAuthorized(w, r, true)
	if idea == nil {
		return
	}
	var in offerInput
	if !decodeInput(w, r, &in) {
		return
	}
	if in.RepoID == "" {
		writeError(w, http.StatusBadRequest, "repoID is required")
		return
	}
	// Same shape rule offerExternal applies: the list is persisted on the
	// idea, so an arbitrary string here is an arbitrary string in every
	// listing that decodes the idea file.
	if err := settle.ValidateRepoID(in.RepoID); err != nil {
		writeError(w, http.StatusBadRequest, "repoID must be in org/repo format")
		return
	}
	repoID := in.RepoID
	if rp, err := a.Registry.Get(repoID); err == nil {
		repoID = rp.RepoID
	}
	updated, err := a.Store.Mutate(idea.ID, false, func(i *store.Idea) error {
		if !i.HasPassed(repoID) {
			i.PassedRepos = append(i.PassedRepos, repoID)
		}
		return nil
	})
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// listedRepo loads the repo from the path and enforces that it is listed —
// the public repo surfaces' counterpart of ownedRepo. A repo whose
// self-registration is not admin-approved is not a listed repo (#928), and
// answers the same 404 as an unknown one, so the registration's existence
// leaks nowhere. A lookup failure other than not-found is a 500.
func (a *API) listedRepo(w http.ResponseWriter, r *http.Request) *registry.RepoProfile {
	repoID := r.PathValue("org") + "/" + r.PathValue("repo")
	rp, err := a.Registry.Get(repoID)
	if err != nil || !rp.Listed() {
		if err != nil && !errors.Is(err, registry.ErrNotFound) {
			internalError(w, r, err)
			return nil
		}
		writeError(w, http.StatusNotFound, "repo not found")
		return nil
	}
	return rp
}

// ownedRepo loads the repo from the path and enforces that the caller owns
// it. A self-registration that is not admin-approved is not a venue yet
// (#928): its owner can still edit the profile, but the feed and decide
// routes wait for approval — a revoked registration must not keep
// accepting ideas either.
func (a *API) ownedRepo(w http.ResponseWriter, r *http.Request) *registry.RepoProfile {
	repoID := r.PathValue("org") + "/" + r.PathValue("repo")
	rp, err := a.Registry.Get(repoID)
	if err != nil {
		writeError(w, http.StatusNotFound, "repo not found")
		return nil
	}
	if !strings.EqualFold(rp.Owner, identity(r).Username) {
		writeError(w, http.StatusForbidden, "only the repo owner can do this")
		return nil
	}
	if !rp.Listed() {
		writeError(w, http.StatusForbidden, "this repo's registration is not approved")
		return nil
	}
	return rp
}

// handleRepoFeed is the repo side: incoming offers (any visibility — the
// ideator explicitly revealed those) plus candidate PUBLIC ideas, scored.
// Private ideas can only ever appear in the offers list, and only on the
// one repo they were offered to — this is the invariant the tests pin down.
func (a *API) handleRepoFeed(w http.ResponseWriter, r *http.Request) {
	rp := a.ownedRepo(w, r)
	if rp == nil {
		return
	}
	offered, err := a.Store.ListOfferedTo([]string{rp.RepoID})
	if err != nil {
		internalError(w, r, err)
		return
	}
	offers := []matchView{}
	for _, idea := range offered {
		offers = append(offers, a.repoView(r.Context(), idea, rp))
	}

	publics, err := a.Store.ListPublic()
	if err != nil {
		internalError(w, r, err)
		return
	}
	candidates := []matchView{}
	for _, idea := range publics {
		if idea.Status != store.StatusDraft && idea.Status != store.StatusOffered {
			continue // already accepted/settled/declined elsewhere
		}
		if rp.HasPassed(idea.ID) || idea.OfferTo(rp.RepoID) != nil {
			continue // swiped away, or already in the offers list
		}
		if idea.TargetRepo != "" {
			continue // the ideator already aimed it at a repo
		}
		candidates = append(candidates, a.repoView(r.Context(), idea, rp))
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].Score > candidates[j].Score })
	if len(candidates) > maxFeedCandidates {
		candidates = candidates[:maxFeedCandidates]
	}
	writeJSON(w, http.StatusOK, map[string]any{"offers": offers, "candidates": candidates})
}

// repoView scores one idea for one repo (cached both directions) and
// ensures the TLDR exists for display.
func (a *API) repoView(ctx context.Context, idea *store.Idea, rp *registry.RepoProfile) matchView {
	if a.Engine == nil {
		return matchView{Idea: a.publicIdeaView(idea, rp.Owner)}
	}
	if _, err := a.Engine.EnsureTLDR(ctx, idea); err != nil {
		slog.Warn("api ensuring tldr failed", "idea_id", idea.ID, "err", err)
	}
	// The view is a copy, so take it after EnsureTLDR has filled idea.TLDR.
	v := matchView{Idea: a.publicIdeaView(idea, rp.Owner)}
	m, err := a.Engine.ScoreForRepo(ctx, idea, rp)
	if err != nil {
		slog.Warn("api scoring failed", "idea_id", idea.ID, "repo_id", rp.RepoID, "err", err)
		return v
	}
	v.Score, v.Reason, v.ByLLM = m.Score, m.Reason, m.ByLLM
	return v
}

type decideInput struct {
	IdeaID   string `json:"ideaID"`
	Decision string `json:"decision"` // accept | decline | pass
}

// handleDecide is the repo owner swiping on an idea: accept (→ settlement),
// decline (pending offers only), or pass (hide a public candidate).
func (a *API) handleDecide(w http.ResponseWriter, r *http.Request) {
	rp := a.ownedRepo(w, r)
	if rp == nil {
		return
	}
	var in decideInput
	if !decodeInput(w, r, &in) {
		return
	}
	idea, err := a.Store.Get(in.IdeaID)
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	// A suppressed idea is invisible to the repo owner too — no acceptance,
	// decline, or pass on content awaiting or failing review.
	viewer := identity(r).Username
	if err := requireDecidable(idea, viewer); err != nil {
		writeStoreError(w, r, err)
		return
	}
	offer := idea.OfferTo(rp.RepoID)
	// A private idea is invisible to this repo unless its ideator offered it
	// HERE — reply 404 so even its existence doesn't leak.
	if idea.Visibility == store.VisibilityPrivate && offer == nil {
		writeError(w, http.StatusNotFound, "idea not found")
		return
	}
	switch in.Decision {
	case "pass":
		if offer != nil && offer.Status == store.OfferPending && idea.Status == store.StatusOffered {
			writeError(w, http.StatusBadRequest, `pending offers must be declined, use decision "decline"`)
			return
		}
		if err := a.Registry.AddPassedIdea(rp.RepoID, identity(r).Username, idea.ID); err != nil {
			internalError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"result": "passed"})
	case "decline":
		if offer == nil || offer.Status != store.OfferPending || idea.Status != store.StatusOffered {
			writeError(w, http.StatusBadRequest, "no pending offer from this idea")
			return
		}
		updated, err := a.Store.Mutate(idea.ID, true, func(i *store.Idea) error {
			if err := requireDecidable(i, viewer); err != nil {
				return err
			}
			o := i.OfferTo(rp.RepoID)
			if o == nil || o.Status != store.OfferPending || i.Status != store.StatusOffered {
				return &store.ValidationError{Msg: "no pending offer from this idea"}
			}
			now := timeNow()
			o.Status = store.OfferDeclined
			o.DecidedAt = &now
			for _, other := range i.Offers {
				if other.Status == store.OfferPending {
					return nil // other repos are still considering it
				}
			}
			i.TryTransition(store.StatusDeclined)
			return nil
		})
		if err != nil {
			writeStoreError(w, r, err)
			return
		}
		a.notifyAdd(updated.Author, notify.KindDeclined,
			rp.RepoID+" declined your idea “"+updated.Title+"”.", updated.ID, rp.RepoID)
		writeJSON(w, http.StatusOK, map[string]any{"result": "declined", "idea": a.publicIdeaView(updated, identity(r).Username)})
	case "accept":
		a.accept(w, r, idea, rp, offer)
	default:
		writeError(w, http.StatusBadRequest, `decision must be "accept", "decline", or "pass"`)
	}
}

// accept records the acceptance (offered/draft → accepted). Settlement is
// the IDEATOR's move from here: Dibs is just the matchmaker, so the default
// flow hands them a prefilled GitHub new-issue URL (see settlement.go) and
// they file the issue under their own account. Only in the optional legacy
// mode (DIBS_GITHUB_TOKEN set → Settler.GitHub non-nil) does Dibs still
// open the issue server-side.
func (a *API) accept(w http.ResponseWriter, r *http.Request, idea *store.Idea, rp *registry.RepoProfile, offer *store.Offer) {
	if offer == nil && idea.Status != store.StatusDraft && idea.Status != store.StatusOffered {
		writeError(w, http.StatusBadRequest, "idea is not available to accept")
		return
	}
	if offer != nil && offer.Status != store.OfferPending {
		writeError(w, http.StatusBadRequest, "no pending offer from this idea")
		return
	}
	viewer := identity(r).Username
	updated, err := a.Store.Mutate(idea.ID, true, func(i *store.Idea) error {
		if err := requireDecidable(i, viewer); err != nil {
			return err
		}
		if o := i.OfferTo(rp.RepoID); o != nil && o.Status != store.OfferPending {
			return &store.ValidationError{Msg: "no pending offer from this idea"}
		}
		// TransitionTo treats same-status as a no-op success, so guard
		// explicitly: a second repo must not re-accept an already-accepted
		// idea and overwrite TargetRepo.
		if i.Status == store.StatusAccepted {
			return &store.ValidationError{Msg: "cannot accept an idea in status " + i.Status}
		}
		// A candidate accept must not override the ideator's chosen target.
		if i.OfferTo(rp.RepoID) == nil && i.TargetRepo != "" && !strings.EqualFold(i.TargetRepo, rp.RepoID) {
			return &store.ValidationError{Msg: "idea is already aimed at " + i.TargetRepo}
		}
		if err := i.TransitionTo(store.StatusAccepted, "accept"); err != nil {
			return err
		}
		if o := i.OfferTo(rp.RepoID); o != nil {
			now := timeNow()
			o.Status = store.OfferAccepted
			o.DecidedAt = &now
		}
		// Sibling pending offers are left as-is: once the idea leaves
		// offered, ListOfferedTo and the decline arm ignore them.
		i.TargetRepo = rp.RepoID
		return nil
	})
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	if a.Engine != nil {
		if _, err := a.Engine.EnsureTLDR(r.Context(), updated); err != nil {
			slog.Warn("api ensuring tldr after accept failed", "err", err)
		}
	}

	if a.Settler != nil && a.Settler.HasGitHub() {
		a.legacySettle(w, r, updated, rp)
		return
	}

	// Default matchmaker flow: the ideator files the issue themselves.
	a.notifyAdd(updated.Author, notify.KindAccepted,
		rp.RepoID+" accepted “"+updated.Title+"”. File the GitHub issue to settle.",
		updated.ID, rp.RepoID)
	writeJSON(w, http.StatusOK, map[string]any{
		"result": "accepted",
		"idea":   a.publicIdeaView(updated, identity(r).Username),
		"next":   "the ideator files the prefilled GitHub issue themselves and confirms its URL",
	})
}

// legacySettle is the demoted token-based settlement: Dibs opens the
// credited issue itself. Reachable only when DIBS_GITHUB_TOKEN is set.
func (a *API) legacySettle(w http.ResponseWriter, r *http.Request, updated *store.Idea, rp *registry.RepoProfile) {
	// The accept has committed, so the author hears of it even when the check
	// below stops the settlement.
	a.notifyAdd(updated.Author, notify.KindAccepted,
		rp.RepoID+" accepted “"+updated.Title+"”.", updated.ID, rp.RepoID)
	// The TLDR call between the accept and here can take seconds, and a filed
	// GitHub issue is public and never revoked: look at the stored record
	// again before opening one.
	viewer := identity(r).Username
	current, err := a.Store.Get(updated.ID)
	if err == nil {
		err = requireDecidable(current, viewer)
	}
	if err != nil {
		writeStoreError(w, r, err)
		return
	}
	issueURL, err := a.Settler.Settle(r.Context(), updated, rp.RepoID)
	if err != nil {
		warning := "accepted, but opening the GitHub issue failed: " + err.Error()
		slog.Warn("api legacy settlement failed", "idea_id", updated.ID, "repo_id", rp.RepoID, "err", err)
		writeJSON(w, http.StatusOK, map[string]any{"result": "accepted", "idea": a.publicIdeaView(updated, identity(r).Username), "warning": warning})
		return
	}
	settled, err := a.Store.Mutate(updated.ID, true, func(i *store.Idea) error {
		if err := requireDecidable(i, viewer); err != nil {
			return err
		}
		if err := i.TransitionTo(store.StatusSettled, "settle"); err != nil {
			return err
		}
		i.IssueURL = issueURL
		if i.SettledAt.IsZero() {
			i.SettledAt = timeNow()
		}
		return nil
	})
	if err != nil {
		// The issue is already open, and nothing else records its URL.
		slog.Warn("api legacy settlement filed an issue but did not settle the idea",
			"idea_id", updated.ID, "issue_url", issueURL, "err", err)
		writeStoreError(w, r, err)
		return
	}
	a.notifyAdd(settled.Author, notify.KindIssue,
		"“"+settled.Title+"” is now a GitHub issue on "+rp.RepoID+": "+issueURL, settled.ID, rp.RepoID)
	writeJSON(w, http.StatusOK, map[string]any{"result": "settled", "idea": a.publicIdeaView(settled, identity(r).Username), "issueURL": issueURL})
}

// handleListNotifications returns the caller's feed (?unread=1 filters) and
// the unread count for the bell badge.
func (a *API) handleListNotifications(w http.ResponseWriter, r *http.Request) {
	if a.Notify == nil {
		writeJSON(w, http.StatusOK, map[string]any{"notifications": []notify.Notification{}, "unread": 0})
		return
	}
	user := identity(r).Username
	unreadOnly := r.URL.Query().Get("unread") == "1"
	writeJSON(w, http.StatusOK, map[string]any{
		"notifications": a.Notify.ListByUser(user, unreadOnly),
		"unread":        len(a.Notify.ListByUser(user, true)),
	})
}

type markReadInput struct {
	IDs []string `json:"ids"`
	All bool     `json:"all"`
}

func (a *API) handleMarkRead(w http.ResponseWriter, r *http.Request) {
	var in markReadInput
	if !decodeInput(w, r, &in) {
		return
	}
	if a.Notify != nil {
		if err := a.Notify.MarkRead(identity(r).Username, in.IDs, in.All); err != nil {
			internalError(w, r, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
