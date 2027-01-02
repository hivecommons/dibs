package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeProof is an in-memory ProofClient: owners names the identity each
// repo's proof carries (a missing entry is a proof naming no one), errs
// pins a read error per repo, onRead runs before each read, and calls
// records every read.
type fakeProof struct {
	owners map[string]string
	errs   map[string]error
	onRead func(repoID string)
	calls  []string
}

func (f *fakeProof) ReadProof(_ context.Context, repoID string) (string, error) {
	f.calls = append(f.calls, repoID)
	if f.onRead != nil {
		f.onRead(repoID)
	}
	if err, ok := f.errs[repoID]; ok {
		return "", err
	}
	return f.owners[repoID], nil
}

func mustRegister(t *testing.T, r *Registry, repoID, actor string) *RepoProfile {
	t.Helper()
	rp, err := r.RegisterSelf(repoID, actor)
	if err != nil {
		t.Fatalf("RegisterSelf(%s, %s): %v", repoID, actor, err)
	}
	return rp
}

func mustModerateRegistration(t *testing.T, r *Registry, repoID, to string) *RepoProfile {
	t.Helper()
	rp, _, err := r.ModerateRegistration(repoID, to)
	if err != nil {
		t.Fatalf("ModerateRegistration(%s, %s): %v", repoID, to, err)
	}
	return rp
}

func listedIDs(repos []RepoProfile) []string {
	ids := make([]string, 0, len(repos))
	for _, rp := range repos {
		ids = append(ids, rp.RepoID)
	}
	return ids
}

func TestRegisterSelfCreatesPendingProfile(t *testing.T) {
	reg, dir := newTestRegistry(t)
	rp := mustRegister(t, reg, "outside/project", "bob")
	if rp.Source != SourceSelf || rp.RegState != RegPending || rp.Owner != "bob" || rp.HiveID != "" {
		t.Fatalf("profile = %+v, want a pending self registration owned by bob", rp)
	}
	if rp.Symbol == "" {
		t.Fatalf("no ticker symbol assigned: %+v", rp)
	}
	if rp.Listed() {
		t.Fatal("a pending registration is listed")
	}
	if got := listedIDs(reg.List(false)); len(got) != 0 {
		t.Fatalf("List included a pending registration: %v", got)
	}
	if got := reg.ListByOwner("bob"); len(got) != 1 || got[0].RepoID != "outside/project" {
		t.Fatalf("ListByOwner(bob) = %+v, want the registrant's own registration", got)
	}
	// The registration persists across a reopen.
	reopened, err := New(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got, err := reopened.Get("outside/project")
	if err != nil || got.Source != SourceSelf || got.RegState != RegPending || got.Owner != "bob" {
		t.Fatalf("registration did not persist: %+v err=%v", got, err)
	}
}

func TestRegisterSelfRefusals(t *testing.T) {
	reg, _ := newTestRegistry(t)
	if err := reg.Merge([]RepoProfile{{RepoID: "hub/managed", HiveID: "h", Owner: "alice"}}); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if err := reg.LoadSeedFile(seedFile(t, []RepoProfile{{RepoID: "seed/managed", Owner: "alice"}})); err != nil {
		t.Fatalf("LoadSeedFile: %v", err)
	}
	if _, err := reg.RegisterSelf("hub/managed", "bob"); !errors.Is(err, ErrAlreadyManaged) {
		t.Fatalf("hub-managed: err = %v, want ErrAlreadyManaged", err)
	}
	if _, err := reg.RegisterSelf("seed/managed", "bob"); !errors.Is(err, ErrAlreadyManaged) {
		t.Fatalf("seeded: err = %v, want ErrAlreadyManaged", err)
	}
	// The repo ID matches case-insensitively, so a differently-spelled ID
	// cannot slip a second registration past the owner check.
	mustRegister(t, reg, "outside/project", "bob")
	if _, err := reg.RegisterSelf("Outside/Project", "eve"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("foreign owner: err = %v, want ErrForbidden", err)
	}
	// The registrant may re-register under any spelling of their own name.
	if rp, err := reg.RegisterSelf("OUTSIDE/PROJECT", "Bob"); err != nil || rp.RegState != RegPending {
		t.Fatalf("re-register own: rp = %+v err = %v", rp, err)
	}
}

func TestRegisterSelfReregisterReturnsToPending(t *testing.T) {
	reg, _ := newTestRegistry(t)
	mustRegister(t, reg, "outside/project", "bob")
	mustModerateRegistration(t, reg, "outside/project", RegApproved)
	// A revoked registration is the registrant's to fix: re-registering
	// (after repairing the proof, which the API layer re-reads) returns
	// it to pending, so an admin looks at it again.
	reg.repos["outside/project"].RegState = RegRevoked
	rp := mustRegister(t, reg, "outside/project", "bob")
	if rp.RegState != RegPending {
		t.Fatalf("RegState = %q, want pending after re-registering a revoked one", rp.RegState)
	}
	if rp.Listed() {
		t.Fatal("a re-registered pending profile is listed")
	}
}

func TestModerateRegistration(t *testing.T) {
	reg, _ := newTestRegistry(t)
	if err := reg.Merge([]RepoProfile{{RepoID: "hub/managed", HiveID: "h", Owner: "alice"}}); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	mustRegister(t, reg, "outside/project", "bob")

	if _, _, err := reg.ModerateRegistration("hub/managed", RegApproved); !errors.Is(err, ErrNotFound) {
		t.Fatalf("hub repo: err = %v, want ErrNotFound", err)
	}
	if _, _, err := reg.ModerateRegistration("missing/repo", RegApproved); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing repo: err = %v, want ErrNotFound", err)
	}
	var ve *ValidationError
	if _, _, err := reg.ModerateRegistration("outside/project", RegRevoked); !errors.As(err, &ve) {
		t.Fatalf("revoked target: err = %v, want a ValidationError (it is system-only)", err)
	}

	approved := mustModerateRegistration(t, reg, "outside/project", RegApproved)
	if !approved.Listed() {
		t.Fatal("approved registration is not listed")
	}
	if got := listedIDs(reg.List(false)); len(got) != 2 || got[1] != "outside/project" {
		t.Fatalf("List = %v, want the hub repo and the approved registration", got)
	}
	// Idempotent re-decision keeps the state and returns the profile.
	if rp := mustModerateRegistration(t, reg, "outside/project", RegApproved); rp.RegState != RegApproved {
		t.Fatalf("idempotent re-decision moved the state: %+v", rp)
	}
	rejected := mustModerateRegistration(t, reg, "outside/project", RegRejected)
	if rejected.Listed() || rejected.RegState != RegRejected {
		t.Fatalf("rejected registration: %+v", rejected)
	}
	if got := listedIDs(reg.List(false)); len(got) != 1 || got[0] != "hub/managed" {
		t.Fatalf("List included a rejected registration: %v", got)
	}
}

// TestModerateRegistrationPersistFailureRollsBack pins that a failed write
// leaves the registration exactly where it was.
func TestModerateRegistrationPersistFailureRollsBack(t *testing.T) {
	reg, _ := newTestRegistry(t)
	mustRegister(t, reg, "outside/project", "bob")
	reg.path = filepath.Join(reg.path, "missing", "repos.json")
	if _, _, err := reg.ModerateRegistration("outside/project", RegApproved); err == nil {
		t.Fatal("expected a persist error")
	}
	if rp, _ := reg.Get("outside/project"); rp.RegState != RegPending {
		t.Fatalf("RegState = %q, want pending after a failed persist", rp.RegState)
	}
}

// TestModerateRegistrationReturnsPrev pins the prev return the notify rule
// relies on: the state the decision replaced, read under the decision's own
// lock, so a re-check revocation racing the caller's earlier lookup cannot
// make a genuine transition compare equal and notify nobody.
func TestModerateRegistrationReturnsPrev(t *testing.T) {
	reg, _ := newTestRegistry(t)
	mustRegister(t, reg, "outside/project", "bob")
	rp, prev, err := reg.ModerateRegistration("outside/project", RegApproved)
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	if prev != RegPending || rp.RegState != RegApproved {
		t.Fatalf("approve: prev=%q state=%q, want pending→approved", prev, rp.RegState)
	}
	// An idempotent re-decision reports the state it left alone.
	if _, prev, err = reg.ModerateRegistration("outside/project", RegApproved); err != nil || prev != RegApproved {
		t.Fatalf("idempotent re-approve: prev=%q err=%v, want approved", prev, err)
	}
	if _, prev, err = reg.ModerateRegistration("outside/project", RegRejected); err != nil || prev != RegApproved {
		t.Fatalf("reject: prev=%q err=%v, want approved", prev, err)
	}
}

// TestSelfEnded pins the predicate the offer route's degrade-to-external
// path keys on: only a rejected or revoked self-registration is ended; a
// pending one is still awaiting review, and hub/seed profiles never are.
func TestSelfEnded(t *testing.T) {
	reg, _ := newTestRegistry(t)
	if err := reg.Merge([]RepoProfile{{RepoID: "hub/managed", HiveID: "h", Owner: "alice"}}); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	mustRegister(t, reg, "self/pending", "bob")
	mustRegister(t, reg, "self/approved", "bob")
	mustModerateRegistration(t, reg, "self/approved", RegApproved)
	mustRegister(t, reg, "self/rejected", "bob")
	mustModerateRegistration(t, reg, "self/rejected", RegRejected)
	mustRegister(t, reg, "self/revoked", "bob")
	reg.repos["self/revoked"].RegState = RegRevoked
	for repoID, want := range map[string]bool{
		"hub/managed":   false,
		"self/pending":  false,
		"self/approved": false,
		"self/rejected": true,
		"self/revoked":  true,
	} {
		rp, err := reg.Get(repoID)
		if err != nil {
			t.Fatalf("Get(%s): %v", repoID, err)
		}
		if got := rp.SelfEnded(); got != want {
			t.Errorf("SelfEnded(%s) = %v, want %v", repoID, got, want)
		}
	}
}

func TestListExcludesUnapprovedSelfRegistrations(t *testing.T) {
	reg, _ := newTestRegistry(t)
	if err := reg.Merge([]RepoProfile{{RepoID: "hub/listed", HiveID: "h", Owner: "alice", AcceptingIdeas: true}}); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if err := reg.LoadSeedFile(seedFile(t, []RepoProfile{{RepoID: "seed/listed", Owner: "alice"}})); err != nil {
		t.Fatalf("LoadSeedFile: %v", err)
	}
	// A profile written before Source existed (empty value) is a hub one
	// and stays listed.
	reg.repos["legacy/listed"] = &RepoProfile{RepoID: "legacy/listed", Owner: "alice"}
	mustRegister(t, reg, "self/pending", "bob")
	mustRegister(t, reg, "self/rejected", "bob")
	mustModerateRegistration(t, reg, "self/rejected", RegRejected)
	mustRegister(t, reg, "self/revoked", "bob")
	reg.repos["self/revoked"].RegState = RegRevoked
	mustRegister(t, reg, "self/approved", "bob")
	mustModerateRegistration(t, reg, "self/approved", RegApproved)

	got := listedIDs(reg.List(false))
	want := []string{"hub/listed", "legacy/listed", "seed/listed", "self/approved"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("List = %v, want %v", got, want)
	}
	// The accepting filter still applies on top: an approved registration
	// that has not opted in stays out of the accepting list.
	if got := listedIDs(reg.List(true)); strings.Join(got, ",") != "hub/listed" {
		t.Fatalf("List(true) = %v, want only the accepting hub repo", got)
	}
}

func TestHubSyncLeavesSelfProfilesIntact(t *testing.T) {
	reg, _ := newTestRegistry(t)
	mustRegister(t, reg, "outside/project", "bob")
	if _, err := reg.ApplyOwnerUpdate("outside/project", "bob", OwnerUpdate{
		AcceptingIdeas: boolPtr(true), Topics: &[]string{"widgets"}, Appetite: strPtr("fast widgets"),
	}); err != nil {
		t.Fatalf("ApplyOwnerUpdate: %v", err)
	}

	// A hub sync that does not name the repo leaves the self profile
	// untouched — it is never dropped, and its state survives.
	if err := reg.Merge([]RepoProfile{{RepoID: "other/repo", HiveID: "h", Owner: "alice"}}); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	got, err := reg.Get("outside/project")
	if err != nil || got.Source != SourceSelf || got.RegState != RegPending || got.Owner != "bob" ||
		!got.AcceptingIdeas || got.HiveID != "" {
		t.Fatalf("self profile changed by a hub sync that skips it: %+v err=%v", got, err)
	}

	// A hub takeover — the hub starting to report the repo — replaces the
	// registrant: the hub profile wins, the locally edited fields are kept
	// the way Merge keeps them for every known repo, and the registration
	// state is gone.
	if err := reg.Merge([]RepoProfile{{RepoID: "outside/project", HiveID: "hive-x", Owner: "alice"}}); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	got, err = reg.Get("outside/project")
	if err != nil || got.Source != SourceHub || got.RegState != "" || got.Owner != "alice" || got.HiveID != "hive-x" {
		t.Fatalf("hub takeover did not replace the registrant: %+v err=%v", got, err)
	}
	if !got.AcceptingIdeas || len(got.Topics) != 1 || got.Topics[0] != "widgets" || got.Appetite != "fast widgets" {
		t.Fatalf("locally edited fields not kept on takeover: %+v", got)
	}
	if !got.Listed() {
		t.Fatal("a hub profile is not listed")
	}
}

func TestSeedFileDoesNotClobberSelfRegistration(t *testing.T) {
	reg, _ := newTestRegistry(t)
	mustRegister(t, reg, "outside/project", "bob")
	if err := reg.LoadSeedFile(seedFile(t, []RepoProfile{{RepoID: "outside/project", Owner: "alice"}})); err != nil {
		t.Fatalf("LoadSeedFile: %v", err)
	}
	got, err := reg.Get("outside/project")
	if err != nil || got.Source != SourceSelf || got.Owner != "bob" || got.RegState != RegPending {
		t.Fatalf("seed clobbered a self registration: %+v err=%v", got, err)
	}
}

func TestListSelfSortsByRepoID(t *testing.T) {
	reg, _ := newTestRegistry(t)
	if err := reg.Merge([]RepoProfile{{RepoID: "hub/managed", HiveID: "h", Owner: "alice"}}); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	mustRegister(t, reg, "self/b", "bob")
	mustRegister(t, reg, "self/a", "bob")
	got := listedIDs(reg.ListSelf())
	if strings.Join(got, ",") != "self/a,self/b" {
		t.Fatalf("ListSelf = %v, want the self registrations sorted", got)
	}
}

func TestRecheckSelfRegistrationsRevokes(t *testing.T) {
	reg, _ := newTestRegistry(t)
	mustRegister(t, reg, "self/approved", "bob")
	mustModerateRegistration(t, reg, "self/approved", RegApproved)
	mustRegister(t, reg, "self/pending", "bob")
	mustRegister(t, reg, "self/rejected", "bob")
	mustModerateRegistration(t, reg, "self/rejected", RegRejected)
	mustRegister(t, reg, "self/flaky", "bob")
	mustModerateRegistration(t, reg, "self/flaky", RegApproved)
	proof := &fakeProof{
		owners: map[string]string{
			"self/approved": "bob", // proof still names the registrant
			"self/pending":  "eve", // proof names someone else
			"self/rejected": "bob", // not rechecked (the admin decision stands)
			"self/flaky":    "bob",
		},
		// A proof that cannot be read right now must not revoke.
		errs: map[string]error{"self/flaky": fmt.Errorf("%w: network blip", ErrProofUnreadable)},
	}

	if err := reg.RecheckSelfRegistrations(context.Background(), proof); err != nil {
		t.Fatalf("RecheckSelfRegistrations: %v", err)
	}
	for id, want := range map[string]string{
		"self/approved": RegApproved, // proof intact: untouched
		"self/pending":  RegRevoked,  // names someone else: revoked
		"self/flaky":    RegApproved, // unreadable: left for the next pass
		"self/rejected": RegRejected, // admin decision: not rechecked
	} {
		if rp, err := reg.Get(id); err != nil || rp.RegState != want {
			t.Fatalf("%s RegState = %q (err %v), want %q", id, rp.RegState, err, want)
		}
	}
	// A missing proof file (the 404 a removed .dibs.yml produces) revokes
	// an approved registration too.
	proof.errs["self/approved"] = ErrProofMissing
	if err := reg.RecheckSelfRegistrations(context.Background(), proof); err != nil {
		t.Fatalf("RecheckSelfRegistrations: %v", err)
	}
	if rp, _ := reg.Get("self/approved"); rp.RegState != RegRevoked {
		t.Fatalf("missing proof did not revoke: %+v", rp)
	}
	// Only pending and approved registrations are read.
	for _, call := range proof.calls {
		if call == "self/rejected" {
			t.Fatal("re-check read the rejected registration's proof")
		}
	}
}

func TestRecheckSelfRegistrationsNoTargets(t *testing.T) {
	reg, _ := newTestRegistry(t)
	if err := reg.Merge([]RepoProfile{{RepoID: "hub/managed", HiveID: "h", Owner: "alice"}}); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	// A nil client would panic on any read: with nothing to re-check the
	// client is never consulted.
	if err := reg.RecheckSelfRegistrations(context.Background(), nil); err != nil {
		t.Fatalf("RecheckSelfRegistrations with no targets: %v", err)
	}
}

func TestRecheckSelfRegistrationsPersistFailureRollsBack(t *testing.T) {
	reg, dir := newTestRegistry(t)
	mustRegister(t, reg, "self/pending", "bob")
	proof := &fakeProof{owners: map[string]string{"self/pending": "eve"}}
	origPath := reg.path
	reg.path = filepath.Join(dir, "missing", "repos.json")
	if err := reg.RecheckSelfRegistrations(context.Background(), proof); err == nil {
		t.Fatal("expected a persist error")
	}
	reg.path = origPath
	if rp, _ := reg.Get("self/pending"); rp.RegState != RegPending {
		t.Fatalf("RegState = %q, want pending after a failed persist", rp.RegState)
	}
}

// TestRecheckSelfRegistrationsSkipsDecidedRegistrations pins the window
// between the snapshot and the write lock: a registration an admin decided
// (or a proof re-check already revoked) while the pass was reading is left
// exactly where that decision put it.
func TestRecheckSelfRegistrationsSkipsDecidedRegistrations(t *testing.T) {
	reg, _ := newTestRegistry(t)
	mustRegister(t, reg, "self/raced", "bob")
	proof := &fakeProof{
		owners: map[string]string{"self/raced": "eve"}, // would revoke...
		onRead: func(string) {
			// ...but an admin rejects it mid-pass.
			reg.mu.Lock()
			defer reg.mu.Unlock()
			if rp, ok := reg.repos["self/raced"]; ok {
				rp.RegState = RegRejected
			}
		},
	}
	if err := reg.RecheckSelfRegistrations(context.Background(), proof); err != nil {
		t.Fatalf("RecheckSelfRegistrations: %v", err)
	}
	if rp, _ := reg.Get("self/raced"); rp.RegState != RegRejected {
		t.Fatalf("RegState = %q, want the admin's rejection kept", rp.RegState)
	}
}

// TestRegisterSelfPersistFailureLeavesRegistryUnchanged pins that a failed
// write records nothing.
func TestRegisterSelfPersistFailureLeavesRegistryUnchanged(t *testing.T) {
	reg, dir := newTestRegistry(t)
	reg.path = filepath.Join(dir, "missing", "repos.json")
	if _, err := reg.RegisterSelf("outside/project", "bob"); err == nil {
		t.Fatal("expected a persist error")
	}
	reg.path = filepath.Join(dir, "repos.json")
	if _, err := reg.Get("outside/project"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after failed persist: %v, want ErrNotFound", err)
	}
}

// seedFile writes profiles to a temporary REPOS_SEED_FILE and returns its
// path.
func seedFile(t *testing.T, repos []RepoProfile) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "repos-seed.json")
	raw, err := json.Marshal(repos)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	return path
}

func boolPtr(b bool) *bool    { return &b }
func strPtr(s string) *string { return &s }
