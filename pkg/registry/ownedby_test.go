package registry

import "testing"

func TestOwnedBy(t *testing.T) {
	reg, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := reg.Merge([]RepoProfile{
		{RepoID: "org/bobs", HiveID: "h1", Owner: "Bob"},
		{RepoID: "org/ownerless", HiveID: "h2"},
	}); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	// A self-registration grants ownership only while it is listed: a
	// pending, rejected or revoked one must not keep reading the private
	// ideas offered to the repo (#928).
	mustRegister(t, reg, "self/live", "bob")
	mustModerateRegistration(t, reg, "self/live", RegApproved)
	mustRegister(t, reg, "self/waiting", "bob")
	mustRegister(t, reg, "self/rejected", "bob")
	mustModerateRegistration(t, reg, "self/rejected", RegRejected)
	mustRegister(t, reg, "self/revoked", "bob")
	reg.repos["self/revoked"].RegState = RegRevoked
	for _, tc := range []struct {
		username, repoID string
		want             bool
	}{
		{"bob", "org/bobs", true},
		{"carol", "org/bobs", false},
		{"bob", "org/unregistered", false},
		{"", "org/ownerless", false},
		{"bob", "self/live", true},
		{"bob", "self/waiting", false},
		{"bob", "self/rejected", false},
		{"bob", "self/revoked", false},
	} {
		if got := OwnedBy(reg, tc.username)(tc.repoID); got != tc.want {
			t.Errorf("OwnedBy(%q)(%q) = %v, want %v", tc.username, tc.repoID, got, tc.want)
		}
	}
}
