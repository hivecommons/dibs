package store

import (
	"reflect"
	"testing"
	"time"
)

func visibilityFixture() *Idea {
	return &Idea{Offers: []Offer{
		{RepoID: "org/pending-mine", Status: OfferPending},
		{RepoID: "org/pending-other", Status: OfferPending},
		{RepoID: "org/accepted-other", Status: OfferAccepted},
		{RepoID: "org/declined-mine", Status: OfferDeclined},
	}}
}

func ownsOnly(repos ...string) func(string) bool {
	return func(repoID string) bool {
		for _, r := range repos {
			if r == repoID {
				return true
			}
		}
		return false
	}
}

func TestHasStandingOfferTo(t *testing.T) {
	idea := visibilityFixture()
	cases := []struct {
		name  string
		owned []string
		want  bool
	}{
		{"pending offer to owned repo reveals", []string{"org/pending-mine"}, true},
		{"accepted offer to owned repo reveals", []string{"org/accepted-other"}, true},
		{"declined offer to owned repo does not reveal", []string{"org/declined-mine"}, false},
		{"no owned repo does not reveal", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := idea.HasStandingOfferTo(ownsOnly(tc.owned...)); got != tc.want {
				t.Fatalf("HasStandingOfferTo(%v) = %v, want %v", tc.owned, got, tc.want)
			}
		})
	}
}

func TestOffersVisibleTo(t *testing.T) {
	idea := visibilityFixture()

	got := idea.OffersVisibleTo(ownsOnly("org/pending-mine"))
	want := []Offer{idea.Offers[0], idea.Offers[2], idea.Offers[3]}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("owner of org/pending-mine sees %+v, want %+v", got, want)
	}

	got = idea.OffersVisibleTo(ownsOnly())
	want = []Offer{idea.Offers[2], idea.Offers[3]}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("viewer owning nothing sees %+v, want decided offers only %+v", got, want)
	}

	if got := (&Idea{Offers: []Offer{{RepoID: "x", Status: OfferPending}}}).OffersVisibleTo(ownsOnly()); got != nil {
		t.Fatalf("nothing visible: got %+v, want nil", got)
	}
}

func TestReadableBy(t *testing.T) {
	const (
		approved = ModerationApproved
		public   = VisibilityPublic
		private  = VisibilityPrivate
	)
	offerOwner := ownsOnly("org/pending-mine")
	cases := []struct {
		name       string
		visibility string
		moderation string
		viewer     string
		admin      bool
		owns       func(string) bool
		want       bool
	}{
		{"public approved, anonymous", public, approved, "", false, ownsOnly(), true},
		{"public approved, stranger", public, approved, "carol", false, ownsOnly(), true},
		{"private, anonymous", private, approved, "", false, offerOwner, false},
		{"private, stranger", private, approved, "carol", false, ownsOnly(), false},
		{"private, author casefold", private, approved, "ALICE", false, ownsOnly(), true},
		{"private, admin", private, approved, "root", true, ownsOnly(), true},
		{"private, standing offer owner", private, approved, "bob", false, offerOwner, true},
		{"private, declined offer owner", private, approved, "bob", false, ownsOnly("org/declined-mine"), false},
	}
	for _, state := range []string{ModerationPending, ModerationFlagged, ModerationRejected} {
		for _, vis := range []string{public, private} {
			for _, v := range []struct {
				viewer string
				admin  bool
				want   bool
			}{{"", false, false}, {"bob", false, false}, {"alice", false, true}, {"root", true, true}} {
				cases = append(cases, struct {
					name       string
					visibility string
					moderation string
					viewer     string
					admin      bool
					owns       func(string) bool
					want       bool
				}{state + " " + vis + ", viewer " + v.viewer, vis, state, v.viewer, v.admin, offerOwner, v.want})
			}
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idea := visibilityFixture()
			idea.Author, idea.Visibility, idea.ModerationState = "alice", tc.visibility, tc.moderation
			if got := idea.ReadableBy(tc.viewer, tc.admin, tc.owns); got != tc.want {
				t.Fatalf("ReadableBy(%q, admin=%v) = %v, want %v", tc.viewer, tc.admin, got, tc.want)
			}
		})
	}
}

func TestViewFor(t *testing.T) {
	seen := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	idea := &Idea{
		Author:            "alice",
		Matches:           []Match{{RepoID: "org/fit"}},
		CNCFMatches:       []CNCFMatch{{Name: "proj"}},
		PassedRepos:       []string{"org/swiped"},
		Reviews:           []ReviewEvent{{Actor: "root"}},
		SuggestionsSeenAt: seen,
		Offers: []Offer{
			{RepoID: "org/pending-mine", Status: OfferPending},
			{RepoID: "org/pending-other", Status: OfferPending},
			{RepoID: "org/accepted-other", Status: OfferAccepted},
		},
	}

	author := idea.ViewFor("ALICE", ownsOnly())
	if !reflect.DeepEqual(*author, *idea) {
		t.Fatalf("author view = %+v, want the record unchanged", *author)
	}
	if author == idea {
		t.Fatalf("ViewFor returned the original record, not a copy")
	}

	stranger := idea.ViewFor("bob", ownsOnly("org/pending-mine"))
	for _, leaked := range []struct {
		name string
		bad  bool
	}{
		{"Matches", stranger.Matches != nil},
		{"CNCFMatches", stranger.CNCFMatches != nil},
		{"PassedRepos", stranger.PassedRepos != nil},
		{"Reviews", stranger.Reviews != nil},
		{"SuggestionsSeenAt", !stranger.SuggestionsSeenAt.IsZero()},
	} {
		if leaked.bad {
			t.Fatalf("non-author view kept %s", leaked.name)
		}
	}
	wantOffers := []Offer{idea.Offers[0], idea.Offers[2]}
	if !reflect.DeepEqual(stranger.Offers, wantOffers) {
		t.Fatalf("non-author offers = %+v, want %+v", stranger.Offers, wantOffers)
	}
	if got := (&Idea{Offers: []Offer{{RepoID: "x", Status: OfferPending}}}).ViewFor("bob", ownsOnly()); got.Offers != nil {
		t.Fatalf("nothing visible: offers = %+v, want nil", got.Offers)
	}

	if !idea.SuggestionsSeenAt.Equal(seen) || idea.Matches == nil || len(idea.Offers) != 3 {
		t.Fatalf("ViewFor mutated the original: %+v", *idea)
	}
}
