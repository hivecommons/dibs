package registry

// Self-registration of non-hive repos as matching venues
// (hivecommons/dibs#928, decision D4 of the forge-and-repo-coverage
// design): a signed-in user proves they maintain a repo by committing a
// .dibs.yml naming their Dibs identity on its default branch (see
// proof.go), an admin approves the registration, and from then on the repo
// behaves like a hive-managed venue in matching, offers and accept/pass.
// A hub takeover — the hub starting to report the same repo — replaces the
// registrant, the same way Merge treats any known repo.

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Profile sources, stamped on every profile RepoProfile carries.
const (
	// SourceHub marks a profile synced from the hub. The zero value behaves
	// like SourceHub: profiles written before the field existed are
	// hub-synced ones.
	SourceHub = "hub"
	// SourceSeed marks a profile loaded from REPOS_SEED_FILE.
	SourceSeed = "seed"
	// SourceSelf marks an owner-verified registration (#928).
	SourceSelf = "self"
)

// Self-registration review states.
const (
	// RegPending is a fresh registration awaiting admin approval.
	RegPending = "pending"
	// RegApproved is an admin-approved registration: the repo is listed.
	RegApproved = "approved"
	// RegRejected is an admin-rejected registration.
	RegRejected = "rejected"
	// RegRevoked is a registration whose .dibs.yml proof failed a re-check:
	// the file is gone, or it names someone else. System-set only.
	RegRevoked = "revoked"
)

// Listed reports whether the profile may appear in public listings and in
// matching. Every profile qualifies except a self-registration that is not
// admin-approved — one that is pending, admin-rejected, or revoked by a
// failed proof re-check.
func (rp *RepoProfile) Listed() bool {
	return rp.Source != SourceSelf || rp.RegState == RegApproved
}

// SelfEnded reports whether the profile is a self-registration that is no
// longer a venue and will not become one by waiting: admin-rejected, or
// revoked by a failed proof re-check. A pending registration is not ended —
// it is still awaiting review — and a hub- or seed-sourced profile never
// is. Surfaces treat an ended registration the way they treat a repo with
// no profile at all, so it blocks nothing that worked before it existed.
func (rp *RepoProfile) SelfEnded() bool {
	return rp.Source == SourceSelf && (rp.RegState == RegRejected || rp.RegState == RegRevoked)
}

// ErrAlreadyManaged is returned when the repo to register already has a
// hub-synced or seeded profile: those sources own the profile.
var ErrAlreadyManaged = errors.New("registry: repo is already managed by a hive")

// RegisterSelf records an owner-verified registration for repoID: a
// self-sourced profile owned by actor, pending admin approval. The caller
// has verified the .dibs.yml proof (ProofClient); this method only records
// the result. Re-registering the actor's own registration returns it to
// pending — the path a registrant takes after a revoked or rejected one;
// a repo managed by a hive (hub or seed) is refused, as is a registration
// owned by someone else. The returned profile is a copy.
func (r *Registry) RegisterSelf(repoID, actor string) (*RepoProfile, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.lookupLocked(repoID); ok {
		if existing.Source != SourceSelf {
			return nil, ErrAlreadyManaged
		}
		if !strings.EqualFold(existing.Owner, actor) {
			return nil, ErrForbidden
		}
		if existing.RegState != RegPending {
			prev := existing.RegState
			existing.RegState = RegPending
			if err := r.persistLocked(); err != nil {
				existing.RegState = prev
				return nil, err
			}
		}
		cp := *existing
		return &cp, nil
	}
	rp := &RepoProfile{RepoID: repoID, Owner: actor, Source: SourceSelf, RegState: RegPending, Topics: []string{}}
	r.repos[repoID] = rp
	r.ensureRepoSymbolsLocked()
	if err := r.persistLocked(); err != nil {
		delete(r.repos, repoID)
		return nil, err
	}
	cp := *rp
	return &cp, nil
}

// ModerateRegistration applies an admin decision to a self-registration:
// to must be RegPending, RegApproved or RegRejected (RegRevoked stays
// system-only — a failed proof re-check sets it). Returns ErrNotFound when
// repoID is not a self registration, and a *ValidationError for any other
// target state. The returned profile is a copy; prev is the registration's
// state as it was under the same lock the decision took, so a caller can
// tell a real transition from an idempotent re-request without a racing
// re-check revocation rewriting the answer between its own read and this
// call. On error prev is empty.
func (r *Registry) ModerateRegistration(repoID, to string) (*RepoProfile, string, error) {
	switch to {
	case RegPending, RegApproved, RegRejected:
	default:
		return nil, "", &ValidationError{fmt.Sprintf("to must be %q, %q, or %q", RegPending, RegApproved, RegRejected)}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	rp, ok := r.lookupLocked(repoID)
	if !ok || rp.Source != SourceSelf {
		return nil, "", ErrNotFound
	}
	prev := rp.RegState
	if rp.RegState != to {
		rp.RegState = to
		if err := r.persistLocked(); err != nil {
			rp.RegState = prev
			return nil, "", err
		}
	}
	cp := *rp
	return &cp, prev, nil
}

// ListSelf returns every self-sourced profile regardless of registration
// state — the admin review queue's backing listing — sorted by RepoID.
func (r *Registry) ListSelf() []RepoProfile {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []RepoProfile{}
	for _, rp := range r.repos {
		if rp.Source == SourceSelf {
			out = append(out, *rp)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RepoID < out[j].RepoID })
	return out
}

// RecheckSelfRegistrations re-reads the .dibs.yml proof of every
// self-registration that is pending or approved. A proof that is gone, or
// that names someone other than the registrant, revokes the registration;
// a proof that could not be read right now (network or rate limit) is left
// for the next pass, so a transient GitHub failure never delists a repo.
// Only persistence errors are returned.
func (r *Registry) RecheckSelfRegistrations(ctx context.Context, client ProofClient) error {
	type target struct{ repoID, owner string }
	r.mu.RLock()
	targets := make([]target, 0, len(r.repos))
	for _, rp := range r.repos {
		if rp.Source == SourceSelf && (rp.RegState == RegPending || rp.RegState == RegApproved) {
			targets = append(targets, target{rp.RepoID, rp.Owner})
		}
	}
	r.mu.RUnlock()
	var revoke []string
	for _, tg := range targets {
		owner, err := client.ReadProof(ctx, tg.repoID)
		switch {
		case errors.Is(err, ErrProofMissing):
			revoke = append(revoke, tg.repoID)
		case err != nil:
			// Unreadable right now: leave the registration for the next pass.
		case !strings.EqualFold(owner, tg.owner):
			revoke = append(revoke, tg.repoID)
		}
	}
	if len(revoke) == 0 {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	prev := map[string]string{}
	for _, id := range revoke {
		rp, ok := r.lookupLocked(id)
		if !ok || rp.Source != SourceSelf || rp.RegState == RegRejected || rp.RegState == RegRevoked {
			continue // gone, taken over by the hub, or already out
		}
		prev[id] = rp.RegState
		rp.RegState = RegRevoked
	}
	if len(prev) == 0 {
		return nil
	}
	if err := r.persistLocked(); err != nil {
		for id, state := range prev {
			if rp, ok := r.lookupLocked(id); ok {
				rp.RegState = state
			}
		}
		return err
	}
	return nil
}
