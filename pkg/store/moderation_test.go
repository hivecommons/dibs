package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hivecommons/dibs/pkg/fsutil"
)

// pendingIdea returns a fixture whose moderation state Create will default
// to pending (the client-facing layers' path).
func pendingIdea(author string) *Idea {
	idea := validIdea(author)
	idea.ModerationState = ""
	return idea
}

// TestCanModerate pins the moderation state machine: admins approve or
// reject pending content, flag pending or approved content, review resolves
// a flag, and only an appeal reopen leaves rejected.
func TestCanModerate(t *testing.T) {
	allowed := map[[2]string]bool{
		{ModerationPending, ModerationApproved}: true,
		{ModerationPending, ModerationRejected}: true,
		{ModerationPending, ModerationFlagged}:  true,
		{ModerationFlagged, ModerationApproved}: true,
		{ModerationFlagged, ModerationRejected}: true,
		{ModerationRejected, ModerationPending}: true, // admin reopen on appeal
		{ModerationApproved, ModerationFlagged}: true,
	}
	states := []string{ModerationPending, ModerationApproved, ModerationFlagged, ModerationRejected}
	for _, from := range states {
		for _, to := range states {
			want := allowed[[2]string{from, to}]
			if got := CanModerate(from, to); got != want {
				t.Errorf("CanModerate(%s, %s) = %v, want %v", from, to, got, want)
			}
		}
	}
	if CanModerate(ModerationApproved, ModerationRejected) {
		t.Error("approved → rejected must go through flagged")
	}
	if CanModerate("bogus", ModerationApproved) || CanModerate(ModerationApproved, "bogus") {
		t.Error("unknown states must not transition")
	}
}

// TestCreateStartsPending: every new idea — private ones included — starts
// pending moderation review.
func TestCreateStartsPending(t *testing.T) {
	for _, visibility := range []string{VisibilityPublic, VisibilityPrivate} {
		s, _ := newTestStore(t)
		idea := pendingIdea("alice")
		idea.Visibility = visibility
		if err := s.Create(idea); err != nil {
			t.Fatalf("Create(%s): %v", visibility, err)
		}
		if idea.ModerationState != ModerationPending {
			t.Fatalf("%s idea moderation = %q, want pending", visibility, idea.ModerationState)
		}
		got, err := s.Get(idea.ID)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if got.ModerationState != ModerationPending {
			t.Fatalf("stored %s idea moderation = %q, want pending", visibility, got.ModerationState)
		}
		if got.ModerationApproved() {
			t.Fatal("pending idea must not report ModerationApproved")
		}
	}
}

// TestLegacyRecordReadsAsApproved pins the #790 option-A migration: records
// written before moderation existed (no moderationState field) read as
// approved, so nothing users can see today disappears.
func TestLegacyRecordReadsAsApproved(t *testing.T) {
	s, dir := newTestStore(t)
	legacy := validIdea("alice")
	legacy.ID = "legacy0001"
	legacy.ModerationState = "" // pre-migration record
	legacy.Matches = []Match{}
	if err := fsutil.AtomicWriteJSON(s.ideaPath(legacy.ID), legacy); err != nil {
		t.Fatalf("write legacy file: %v", err)
	}
	// The file sits on disk but not in the in-memory index of THIS store;
	// reopen to adopt it, exactly like a restart after deploy.
	s2, err := New(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got, err := s2.Get(legacy.ID)
	if err != nil {
		t.Fatalf("Get legacy: %v", err)
	}
	if got.ModerationState != ModerationApproved || !got.ModerationApproved() {
		t.Fatalf("legacy moderation = %q, want approved", got.ModerationState)
	}
	pub, err := s2.ListPublic()
	if err != nil {
		t.Fatalf("ListPublic: %v", err)
	}
	if len(pub) != 1 || pub[0].ID != legacy.ID {
		t.Fatalf("legacy idea must stay listed: %+v", pub)
	}
}

// TestModerateRecordsEvents: legal moves append a review event naming the
// actor, reason, and reviewed revision; the state moves with it.
func TestModerateRecordsEvents(t *testing.T) {
	s, _ := newTestStore(t)
	idea := pendingIdea("alice")
	if err := s.Create(idea); err != nil {
		t.Fatalf("Create: %v", err)
	}
	approved, err := s.Moderate(idea.ID, ModerationApproved, "root", "looks fine", 0)
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	if approved.ModerationState != ModerationApproved {
		t.Fatalf("state = %q, want approved", approved.ModerationState)
	}
	if len(approved.Reviews) != 1 {
		t.Fatalf("reviews = %+v, want one event", approved.Reviews)
	}
	ev := approved.Reviews[0]
	if ev.Actor != "root" || ev.From != ModerationPending || ev.To != ModerationApproved ||
		ev.Reason != "looks fine" || ev.ContentRev != 0 || ev.At.IsZero() {
		t.Fatalf("review event = %+v", ev)
	}

	flagged, err := s.Moderate(idea.ID, ModerationFlagged, "root", "reported", 0)
	if err != nil {
		t.Fatalf("flag: %v", err)
	}
	if flagged.ModerationState != ModerationFlagged || len(flagged.Reviews) != 2 {
		t.Fatalf("flagged = %q with %d reviews", flagged.ModerationState, len(flagged.Reviews))
	}
	rejected, err := s.Moderate(idea.ID, ModerationRejected, "root", "spam", 0)
	if err != nil {
		t.Fatalf("reject: %v", err)
	}
	if rejected.ModerationState != ModerationRejected {
		t.Fatalf("state = %q, want rejected", rejected.ModerationState)
	}
	reopened, err := s.Moderate(idea.ID, ModerationPending, "root", "appeal accepted", 0)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if reopened.ModerationState != ModerationPending || len(reopened.Reviews) != 4 {
		t.Fatalf("reopened = %q with %d reviews", reopened.ModerationState, len(reopened.Reviews))
	}
}

// TestModerateRejectsIllegalMoves: the state machine is enforced under the
// store lock, with a validation error naming the move.
func TestModerateRejectsIllegalMoves(t *testing.T) {
	s, _ := newTestStore(t)
	idea := pendingIdea("alice")
	if err := s.Create(idea); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := s.Moderate(idea.ID, ModerationApproved, "root", "", 0); err != nil {
		t.Fatalf("approve: %v", err)
	}
	var ve *ValidationError
	_, err := s.Moderate(idea.ID, ModerationRejected, "root", "", 0)
	if !errors.As(err, &ve) || !strings.Contains(err.Error(), "approved") {
		t.Fatalf("approved → rejected err = %v, want validation error", err)
	}
	if _, err := s.Moderate(idea.ID, "bogus", "root", "", 0); !errors.As(err, &ve) {
		t.Fatalf("bogus target err = %v, want validation error", err)
	}
	got, _ := s.Get(idea.ID)
	if got.ModerationState != ModerationApproved || len(got.Reviews) != 1 {
		t.Fatalf("failed moves must not change state: %q %+v", got.ModerationState, got.Reviews)
	}
}

// TestModerateIdempotent: re-requesting the state the idea already has is a
// success that records no duplicate event.
func TestModerateIdempotent(t *testing.T) {
	s, _ := newTestStore(t)
	idea := pendingIdea("alice")
	if err := s.Create(idea); err != nil {
		t.Fatalf("Create: %v", err)
	}
	for i := 0; i < 2; i++ {
		updated, err := s.Moderate(idea.ID, ModerationApproved, "root", "", 0)
		if err != nil {
			t.Fatalf("approve #%d: %v", i, err)
		}
		if len(updated.Reviews) != 1 {
			t.Fatalf("approve #%d: reviews = %d, want 1", i, len(updated.Reviews))
		}
	}
}

// TestModerateStaleRevision: an author edit bumps the content revision;
// a decision naming the old revision is stale and must be redone.
func TestModerateStaleRevision(t *testing.T) {
	s, _ := newTestStore(t)
	idea := pendingIdea("alice")
	if err := s.Create(idea); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := s.Moderate(idea.ID, ModerationApproved, "root", "", 0); err != nil {
		t.Fatalf("approve: %v", err)
	}
	edited, err := s.Mutate(idea.ID, true, func(i *Idea) error {
		i.Title = "Edited title"
		return nil
	})
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	if edited.ContentRev != 1 || edited.ModerationState != ModerationPending {
		t.Fatalf("edit: rev=%d state=%q, want rev 1 pending", edited.ContentRev, edited.ModerationState)
	}
	_, err = s.Moderate(idea.ID, ModerationApproved, "root", "", 0)
	if !errors.Is(err, ErrStaleReview) {
		t.Fatalf("stale decision err = %v, want ErrStaleReview", err)
	}
	// The fresh revision is accepted and records the revision it reviewed.
	updated, err := s.Moderate(idea.ID, ModerationApproved, "root", "", 1)
	if err != nil {
		t.Fatalf("approve fresh revision: %v", err)
	}
	last := updated.Reviews[len(updated.Reviews)-1]
	if last.ContentRev != 1 {
		t.Fatalf("event revision = %d, want 1", last.ContentRev)
	}
}

// TestModerateReasonCap: an over-long reason is rejected before any write.
func TestModerateReasonCap(t *testing.T) {
	s, _ := newTestStore(t)
	idea := pendingIdea("alice")
	if err := s.Create(idea); err != nil {
		t.Fatalf("Create: %v", err)
	}
	long := strings.Repeat("x", MaxReasonLen+1)
	var ve *ValidationError
	if _, err := s.Moderate(idea.ID, ModerationApproved, "root", long, 0); !errors.As(err, &ve) {
		t.Fatalf("long reason err = %v, want validation error", err)
	}
}

// TestContentEditReturnsToPending: an author edit of title, body, or tags
// returns the idea to pending from ANY state and bumps the revision —
// an edit can never keep a stale approval. Non-content mutations keep the
// state.
func TestContentEditReturnsToPending(t *testing.T) {
	s, _ := newTestStore(t)
	idea := pendingIdea("alice")
	if err := s.Create(idea); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := s.Moderate(idea.ID, ModerationApproved, "root", "", 0); err != nil {
		t.Fatalf("approve: %v", err)
	}

	// A visibility-only change is not a content edit.
	vis, err := s.Mutate(idea.ID, true, func(i *Idea) error {
		i.Visibility = VisibilityPrivate
		return nil
	})
	if err != nil {
		t.Fatalf("visibility change: %v", err)
	}
	if vis.ModerationState != ModerationApproved || vis.ContentRev != 0 {
		t.Fatalf("visibility change: state=%q rev=%d, want approved/0", vis.ModerationState, vis.ContentRev)
	}

	for _, edit := range []func(*Idea) error{
		func(i *Idea) error { i.Title = "New title"; return nil },
		func(i *Idea) error { i.Body = "New body"; return nil },
		func(i *Idea) error { i.Tags = []string{"new-tag"}; return nil },
		func(i *Idea) error { i.Tags = []string{"other-tag"}; return nil }, // same length, different tag
	} {
		// Re-approve, then edit.
		if _, err := s.Moderate(idea.ID, ModerationApproved, "root", "", s.mustRev(t, idea.ID)); err != nil {
			t.Fatalf("re-approve: %v", err)
		}
		updated, err := s.Mutate(idea.ID, true, edit)
		if err != nil {
			t.Fatalf("content edit: %v", err)
		}
		if updated.ModerationState != ModerationPending {
			t.Fatalf("content edit left state %q, want pending", updated.ModerationState)
		}
		if updated.ContentRev < 1 {
			t.Fatalf("content edit did not bump revision: %d", updated.ContentRev)
		}
	}

	// Store.Update takes the same path for whole-record writes.
	upd := *idea
	upd.Title = "Updated through Update"
	if err := s.Update(&upd); err != nil {
		t.Fatalf("Update: %v", err)
	}
	got, _ := s.Get(idea.ID)
	if got.ModerationState != ModerationPending {
		t.Fatalf("Update content edit state = %q, want pending", got.ModerationState)
	}
}

// mustRev reads an idea's current content revision for test sequencing.
func (s *Store) mustRev(t *testing.T, id string) int64 {
	t.Helper()
	idea, err := s.Get(id)
	if err != nil {
		t.Fatalf("Get %s: %v", id, err)
	}
	return idea.ContentRev
}

// TestUpdateCannotChangeModeration: a whole-record Update cannot approve an
// idea, reject it, or rewrite the review audit trail — those move only
// through Moderate.
func TestUpdateCannotChangeModeration(t *testing.T) {
	s, _ := newTestStore(t)
	idea := pendingIdea("alice")
	if err := s.Create(idea); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := s.Moderate(idea.ID, ModerationFlagged, "root", "suspect", 0); err != nil {
		t.Fatalf("flag: %v", err)
	}
	upd := *idea
	upd.ModerationState = ModerationApproved
	upd.Reviews = []ReviewEvent{{Actor: "mallory", To: ModerationApproved}}
	upd.ContentRev = 99
	if err := s.Update(&upd); err != nil {
		t.Fatalf("Update: %v", err)
	}
	got, _ := s.Get(idea.ID)
	if got.ModerationState != ModerationFlagged {
		t.Fatalf("Update changed moderation to %q", got.ModerationState)
	}
	if len(got.Reviews) != 1 || got.Reviews[0].Actor != "root" {
		t.Fatalf("Update rewrote reviews: %+v", got.Reviews)
	}
	if got.ContentRev == 99 {
		t.Fatal("Update let the caller forge a content revision")
	}
}

// TestValidationRejectsUnknownModerationState.
func TestValidationRejectsUnknownModerationState(t *testing.T) {
	idea := validIdea("alice")
	idea.ModerationState = "bogus"
	err := Validate(idea)
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("err = %v, want validation error", err)
	}
}

// TestValidationRejectsLongReviewReason: the cap applies to any write path
// that persists reviews, not only Moderate.
func TestValidationRejectsLongReviewReason(t *testing.T) {
	idea := validIdea("alice")
	idea.Reviews = []ReviewEvent{{Actor: "root", To: ModerationApproved, Reason: strings.Repeat("x", MaxReasonLen+1)}}
	err := Validate(idea)
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("err = %v, want validation error", err)
	}
}

// TestListFiltersModeration: public discovery, offers, and settled listings
// carry only approved ideas; the author's own listing and ListAll keep
// every state.
func TestListFiltersModeration(t *testing.T) {
	s, _ := newTestStore(t)

	mk := func(author, title string, state string) *Idea {
		idea := validIdea(author)
		idea.Title = title
		// Overrides validIdea's approved default; "" lets Create decide.
		idea.ModerationState = state
		if err := s.Create(idea); err != nil {
			t.Fatalf("Create(%s): %v", title, err)
		}
		return idea
	}

	approved := mk("alice", "Approved", ModerationApproved)
	pending := mk("bob", "Pending", "") // Create defaults pending
	flagged := mk("carol", "Flagged", ModerationApproved)
	rejected := mk("dave", "Rejected", ModerationApproved)
	for _, i := range []*Idea{flagged, rejected} {
		if _, err := s.Moderate(i.ID, ModerationFlagged, "root", "", 0); err != nil {
			t.Fatalf("flag %s: %v", i.Title, err)
		}
	}
	if _, err := s.Moderate(rejected.ID, ModerationRejected, "root", "", 0); err != nil {
		t.Fatalf("reject: %v", err)
	}

	pub, err := s.ListPublic()
	if err != nil {
		t.Fatalf("ListPublic: %v", err)
	}
	if len(pub) != 1 || pub[0].ID != approved.ID {
		t.Fatalf("ListPublic = %+v, want only the approved idea", pub)
	}

	// Settle them all; only the approved one reaches the credit wall.
	for _, i := range []*Idea{approved, pending, flagged, rejected} {
		if _, err := s.Mutate(i.ID, true, func(x *Idea) error { x.Status = StatusSettled; return nil }); err != nil {
			t.Fatalf("settle %s: %v", i.Title, err)
		}
	}
	settled, err := s.ListSettled()
	if err != nil {
		t.Fatalf("ListSettled: %v", err)
	}
	if len(settled) != 1 || settled[0].ID != approved.ID {
		t.Fatalf("ListSettled = %+v, want only the approved idea", settled)
	}

	// A pending offer on a suppressed idea never reaches the repo feed.
	for _, i := range []*Idea{pending, flagged, rejected} {
		if _, err := s.Mutate(i.ID, true, func(x *Idea) error {
			x.Status = StatusOffered
			x.Offers = []Offer{{RepoID: "org/repo", Status: OfferPending}}
			return nil
		}); err != nil {
			t.Fatalf("offer %s: %v", i.Title, err)
		}
	}
	offered, err := s.ListOfferedTo([]string{"org/repo"})
	if err != nil {
		t.Fatalf("ListOfferedTo: %v", err)
	}
	if len(offered) != 0 {
		t.Fatalf("ListOfferedTo = %+v, want none (all suppressed)", offered)
	}

	// The author still sees their own suppressed ideas...
	mine, err := s.ListByAuthor("bob")
	if err != nil {
		t.Fatalf("ListByAuthor: %v", err)
	}
	if len(mine) != 1 || mine[0].ID != pending.ID {
		t.Fatalf("ListByAuthor(bob) = %+v, want the pending idea", mine)
	}
	// ...and ListAll (admin surface) keeps everything.
	all, err := s.ListAll()
	if err != nil {
		t.Fatalf("ListAll: %v", err)
	}
	if len(all) != 4 {
		t.Fatalf("ListAll = %d ideas, want 4", len(all))
	}
}

// TestModerationStatePersistedAcrossReopen: the moderation fields round-trip
// through the JSON store.
func TestModerationStatePersistedAcrossReopen(t *testing.T) {
	s, dir := newTestStore(t)
	idea := pendingIdea("alice")
	if err := s.Create(idea); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := s.Moderate(idea.ID, ModerationRejected, "root", "not a fit", 0); err != nil {
		t.Fatalf("reject: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "ideas", idea.ID+".json"))
	if err != nil {
		t.Fatalf("read idea file: %v", err)
	}
	if !strings.Contains(string(raw), `"moderationState": "rejected"`) {
		t.Fatalf("idea file missing moderation state: %s", raw)
	}
	s2, err := New(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got, err := s2.Get(idea.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ModerationState != ModerationRejected || len(got.Reviews) != 1 || got.Reviews[0].Reason != "not a fit" {
		t.Fatalf("reopened idea = %+v", got)
	}
}
