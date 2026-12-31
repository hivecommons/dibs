package store

import (
	"strings"
	"time"
)

// PubliclyReadable reports whether anyone, signed in or not, may read the
// idea: it is public and cleared by moderation.
func (i *Idea) PubliclyReadable() bool {
	return i.ModerationApproved() && i.Visibility == VisibilityPublic
}

// ReadableBy reports whether viewer may read the idea: its author and admins
// always; everyone else only once moderation has approved it, and then only
// if it is public or carries a standing offer to a repo they own. An empty
// viewer is anonymous and gets public ideas only.
//
// This is the single read-access decision for every entry layer (the HTTP API
// and the MCP get_idea tool). Callers must answer a false exactly like a
// missing idea, so its existence doesn't leak. It says nothing about writes.
func (i *Idea) ReadableBy(viewer string, isAdmin bool, owns func(repoID string) bool) bool {
	if i.PubliclyReadable() {
		return true
	}
	if viewer == "" {
		return false
	}
	if isAdmin || strings.EqualFold(i.Author, viewer) {
		return true
	}
	return i.ModerationApproved() && i.HasStandingOfferTo(owns)
}

// HasStandingOfferTo reports whether the idea carries a standing (pending or
// accepted) offer to a repo for which owns returns true. A declined offer no
// longer reveals a private idea to the repo's owner.
//
// Read access as a whole is decided by ReadableBy, which applies this rule.
func (i *Idea) HasStandingOfferTo(owns func(repoID string) bool) bool {
	for _, o := range i.Offers {
		if o.Status == OfferDeclined {
			continue
		}
		if owns(o.RepoID) {
			return true
		}
	}
	return false
}

// OffersVisibleTo returns the offers a non-author may see: decided offers are
// public record, and a pending offer is kept only when owns reports the
// viewer owns the offered repo. The result is nil when nothing is visible.
func (i *Idea) OffersVisibleTo(owns func(repoID string) bool) []Offer {
	var out []Offer
	for _, o := range i.Offers {
		if o.Status != OfferPending || owns(o.RepoID) {
			out = append(out, o)
		}
	}
	return out
}

// ViewFor returns the idea as viewer may see it, as a shallow copy: the
// author's own record comes back unchanged, while anyone else — admins
// included — gets the author-only state dropped (match suggestions, swiped
// repos, the moderation review trail, the actionable-detail hint, and the
// suggestions-seen stamp) and the offers scoped by OffersVisibleTo.
//
// This is the single non-author field projection for every entry layer (the
// HTTP API and the MCP get_idea tool), so a field added to Idea is hidden
// here once instead of per surface. Read access itself is decided by
// ReadableBy; ViewFor only shapes what an already-authorized reader sees.
func (i *Idea) ViewFor(viewer string, owns func(repoID string) bool) *Idea {
	cp := *i
	if strings.EqualFold(cp.Author, viewer) {
		return &cp
	}
	cp.Matches = nil
	cp.CNCFMatches = nil
	cp.PassedRepos = nil
	cp.Reviews = nil
	cp.ActionableDetail = nil
	cp.SuggestionsSeenAt = time.Time{}
	cp.Offers = cp.OffersVisibleTo(owns)
	return &cp
}
