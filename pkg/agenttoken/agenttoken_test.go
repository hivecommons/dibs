package agenttoken

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

func TestCreateReturnsSecretOnce(t *testing.T) {
	s := newTestStore(t)
	rec, secret, err := s.Create("alice", "nightly poller")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if rec.ID == "" || rec.Owner != "alice" || rec.Name != "nightly poller" {
		t.Fatalf("unexpected record: %+v", rec)
	}
	if rec.CreatedAt.IsZero() {
		t.Fatal("CreatedAt not set")
	}
	if !strings.HasPrefix(secret, TokenPrefix) || len(secret) != len(TokenPrefix)+43 {
		t.Fatalf("secret has unexpected shape: %q (len %d)", secret, len(secret))
	}
	if rec.Hash == "" || strings.Contains(rec.Hash, secret) {
		t.Fatalf("hash must be a digest, not the secret: %q", rec.Hash)
	}
	// The plaintext secret must never reach the file.
	raw, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatalf("reading store file: %v", err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatal("plaintext secret persisted to disk")
	}
	if !strings.Contains(string(raw), rec.Hash) {
		t.Fatal("hash not persisted to disk")
	}
}

func TestCreatePersistsAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rec, secret, err := s.Create("alice", "laptop")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	reopened, err := New(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	owner, err := reopened.Verify(secret)
	if err != nil {
		t.Fatalf("Verify after reopen: %v", err)
	}
	if owner != "alice" {
		t.Fatalf("owner = %q, want alice", owner)
	}
	if got := reopened.ListByOwner("alice"); len(got) != 1 || got[0].ID != rec.ID {
		t.Fatalf("record missing after reopen: %+v", got)
	}
}

func TestCreateValidation(t *testing.T) {
	s := newTestStore(t)
	if _, _, err := s.Create("  ", "x"); err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("empty owner err = %v", err)
	}
	if _, _, err := s.Create("alice", "   "); err == nil || !strings.Contains(err.Error(), "name") {
		t.Fatalf("empty name err = %v", err)
	}
	if _, _, err := s.Create("alice", strings.Repeat("n", MaxNameLen+1)); err == nil || !strings.Contains(err.Error(), "name exceeds") {
		t.Fatalf("long name err = %v", err)
	}
	// Whitespace is trimmed, so a padded name is accepted.
	if rec, _, err := s.Create("alice", "  padded  "); err != nil || rec.Name != "padded" {
		t.Fatalf("trimmed name: rec = %+v, err = %v", rec, err)
	}
}

func TestCreateSecretsAreUnique(t *testing.T) {
	s := newTestStore(t)
	first, secret1, err := s.Create("alice", "one")
	if err != nil {
		t.Fatalf("Create one: %v", err)
	}
	second, secret2, err := s.Create("alice", "two")
	if err != nil {
		t.Fatalf("Create two: %v", err)
	}
	if secret1 == secret2 || first.Hash == second.Hash || first.ID == second.ID {
		t.Fatal("two creates produced identical credentials")
	}
}

func TestCreateActiveCap(t *testing.T) {
	s := newTestStore(t)
	var firstID string
	for i := 0; i < MaxPerOwner; i++ {
		rec, _, err := s.Create("alice", "t")
		if err != nil {
			t.Fatalf("Create %d: %v", i, err)
		}
		if i == 0 {
			firstID = rec.ID
		}
	}
	if _, _, err := s.Create("alice", "over"); !errors.Is(err, ErrTooMany) {
		t.Fatalf("over cap err = %v, want ErrTooMany", err)
	}
	// Another owner is unaffected: the cap is per owner.
	if _, _, err := s.Create("bob", "mine"); err != nil {
		t.Fatalf("Create bob: %v", err)
	}
	// Revoking one frees a slot.
	if ok, err := s.Revoke("alice", firstID); !ok || err != nil {
		t.Fatalf("Revoke: ok=%v err=%v", ok, err)
	}
	if _, _, err := s.Create("alice", "after revoke"); err != nil {
		t.Fatalf("Create after revoke: %v", err)
	}
}

func TestCreatePrunesOldestRevoked(t *testing.T) {
	s := newTestStore(t)
	// Two full generations of create-then-revoke reach the retention
	// ceiling (2*MaxPerOwner records, none active).
	var oldestRevoked string
	for i := 0; i < 2*MaxPerOwner; i++ {
		rec, _, err := s.Create("alice", "gen")
		if err != nil {
			t.Fatalf("Create %d: %v", i, err)
		}
		if i == 0 {
			oldestRevoked = rec.ID
		}
		if ok, err := s.Revoke("alice", rec.ID); !ok || err != nil {
			t.Fatalf("Revoke %d: ok=%v err=%v", i, ok, err)
		}
	}
	// Pin the first generation's revoke time an hour back so "oldest
	// revoked" is deterministic even if the loop ran within one clock tick.
	s.mu.Lock()
	if tok := s.byID[oldestRevoked]; tok != nil && tok.RevokedAt != nil {
		old := time.Now().UTC().Add(-time.Hour)
		tok.RevokedAt = &old
	}
	s.mu.Unlock()
	if _, _, err := s.Create("alice", "prunes"); err != nil {
		t.Fatalf("Create past retention ceiling: %v", err)
	}
	listed := s.ListByOwner("alice")
	if len(listed) != 2*MaxPerOwner {
		t.Fatalf("retention ceiling not enforced: %d records", len(listed))
	}
	for _, tok := range listed {
		if tok.ID == oldestRevoked {
			t.Fatal("oldest revoked record was not pruned")
		}
	}
}

func TestCreatePersistFailureRollsBack(t *testing.T) {
	s := newTestStore(t)
	if _, _, err := s.Create("alice", "first"); err != nil {
		t.Fatalf("Create first: %v", err)
	}
	before := s.ListByOwner("alice")
	realPath := s.path
	s.path = filepath.Join(t.TempDir(), "missing", "agent-tokens.json")
	if _, _, err := s.Create("alice", "second"); err == nil {
		t.Fatal("Create with unwritable path succeeded")
	}
	s.path = realPath
	after := s.ListByOwner("alice")
	if len(after) != len(before) {
		t.Fatalf("rollback failed: %d records after failed create, want %d", len(after), len(before))
	}
}

func TestListByOwnerScopesAndOrders(t *testing.T) {
	s := newTestStore(t)
	older, _, err := s.Create("alice", "older")
	if err != nil {
		t.Fatalf("Create older: %v", err)
	}
	// Give the first token an earlier creation time for a deterministic
	// ordering check.
	s.mu.Lock()
	if tok := s.byID[older.ID]; tok != nil {
		tok.CreatedAt = time.Now().UTC().Add(-time.Hour)
	}
	s.mu.Unlock()
	newer, _, err := s.Create("alice", "newer")
	if err != nil {
		t.Fatalf("Create newer: %v", err)
	}
	if _, _, err := s.Create("bob", "bobs"); err != nil {
		t.Fatalf("Create bob: %v", err)
	}
	if ok, err := s.Revoke("alice", older.ID); !ok || err != nil {
		t.Fatalf("Revoke: %v", err)
	}

	got := s.ListByOwner("alice")
	if len(got) != 2 {
		t.Fatalf("ListByOwner(alice) = %+v, want 2 records", got)
	}
	if got[0].ID != newer.ID || got[0].RevokedAt != nil {
		t.Fatalf("active tokens must sort first: %+v", got)
	}
	if got[1].ID != older.ID || got[1].RevokedAt == nil {
		t.Fatalf("revoked tokens must sort last: %+v", got)
	}
	if len(s.ListByOwner("nobody")) != 0 {
		t.Fatal("unknown owner listed records")
	}
}

func TestRevokeOwnershipAndIdempotence(t *testing.T) {
	s := newTestStore(t)
	rec, secret, err := s.Create("alice", "mine")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if ok, err := s.Revoke("bob", rec.ID); ok || err != nil {
		t.Fatalf("Revoke by non-owner: ok=%v err=%v", ok, err)
	}
	if ok, err := s.Revoke("alice", "no-such-id"); ok || err != nil {
		t.Fatalf("Revoke unknown id: ok=%v err=%v", ok, err)
	}
	if ok, err := s.Revoke("alice", rec.ID); !ok || err != nil {
		t.Fatalf("Revoke: ok=%v err=%v", ok, err)
	}
	// A revoked token no longer verifies.
	if _, err := s.Verify(secret); !errors.Is(err, ErrUnverified) {
		t.Fatalf("Verify revoked err = %v, want ErrUnverified", err)
	}
	// Repeated revoke is idempotent.
	if ok, err := s.Revoke("alice", rec.ID); !ok || err != nil {
		t.Fatalf("Revoke again: ok=%v err=%v", ok, err)
	}
}

func TestRevokePersistFailureRollsBack(t *testing.T) {
	s := newTestStore(t)
	rec, secret, err := s.Create("alice", "mine")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	s.mu.Lock()
	s.path = filepath.Join(t.TempDir(), "missing", "agent-tokens.json")
	s.mu.Unlock()
	ok, err := s.Revoke("alice", rec.ID)
	if ok || err == nil {
		t.Fatalf("Revoke with unwritable path: ok=%v err=%v", ok, err)
	}
	// The rollback restored the token: it still verifies.
	if _, err := s.Verify(secret); err != nil {
		t.Fatalf("Verify after failed revoke: %v", err)
	}
}

func TestVerifyRejectsUnknownAndMalformed(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Verify("ghp_notanagenttoken"); !errors.Is(err, ErrUnverified) {
		t.Fatalf("non-prefixed err = %v", err)
	}
	if _, err := s.Verify(TokenPrefix + "never-issued"); !errors.Is(err, ErrUnverified) {
		t.Fatalf("unknown prefixed err = %v", err)
	}
	if _, err := s.Verify(""); !errors.Is(err, ErrUnverified) {
		t.Fatalf("empty err = %v", err)
	}
}

func TestVerifyLastUsedThrottled(t *testing.T) {
	s := newTestStore(t)
	_, secret, err := s.Create("alice", "mine")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// First use stamps LastUsed.
	if _, err := s.Verify(secret); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	first := s.ListByOwner("alice")[0].LastUsed
	if first.IsZero() {
		t.Fatal("LastUsed not stamped on first verify")
	}
	// An immediate second use does not rewrite it.
	if _, err := s.Verify(secret); err != nil {
		t.Fatalf("Verify again: %v", err)
	}
	if got := s.ListByOwner("alice")[0].LastUsed; !got.Equal(first) {
		t.Fatalf("LastUsed bumped within the interval: %v -> %v", first, got)
	}
	// A use after the interval does.
	s.mu.Lock()
	for _, tok := range s.byID {
		tok.LastUsed = time.Now().UTC().Add(-2 * lastUsedInterval)
	}
	s.mu.Unlock()
	if _, err := s.Verify(secret); err != nil {
		t.Fatalf("Verify after interval: %v", err)
	}
	if got := s.ListByOwner("alice")[0].LastUsed; !got.After(first) {
		t.Fatalf("LastUsed not bumped after the interval: %v", got)
	}
}

func TestVerifyLastUsedPersistFailureIsBestEffort(t *testing.T) {
	s := newTestStore(t)
	_, secret, err := s.Create("alice", "mine")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	stale := time.Now().UTC().Add(-2 * lastUsedInterval)
	s.mu.Lock()
	for _, tok := range s.byID {
		tok.LastUsed = stale
	}
	s.path = filepath.Join(t.TempDir(), "missing", "agent-tokens.json")
	s.mu.Unlock()
	owner, err := s.Verify(secret)
	if err != nil {
		t.Fatalf("Verify must succeed when only the LastUsed persist fails: %v", err)
	}
	if owner != "alice" {
		t.Fatalf("owner = %q, want alice", owner)
	}
	if got := s.ListByOwner("alice")[0].LastUsed; !got.Equal(stale) {
		t.Fatalf("LastUsed not rolled back after failed persist: %v, want %v", got, stale)
	}
}

func TestNewErrors(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "agent-tokens.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(dir); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Fatalf("corrupt file err = %v", err)
	}
	// A regular file where the data dir should be makes MkdirAll fail.
	f := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(f); err == nil || !strings.Contains(err.Error(), "creating data dir") {
		t.Fatalf("bad dir err = %v", err)
	}
}

func TestReopenSkipsRevokedInHashIndex(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rec, secret, err := s.Create("alice", "mine")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if ok, err := s.Revoke("alice", rec.ID); !ok || err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	other, otherSecret, err := s.Create("alice", "active")
	if err != nil {
		t.Fatalf("Create active: %v", err)
	}
	reopened, err := New(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if _, err := reopened.Verify(secret); !errors.Is(err, ErrUnverified) {
		t.Fatalf("revoked secret verified after reopen: %v", err)
	}
	if owner, err := reopened.Verify(otherSecret); err != nil || owner != "alice" {
		t.Fatalf("active secret after reopen: owner=%q err=%v", owner, err)
	}
	if len(reopened.byHash) != 1 || reopened.byHash[other.Hash] == nil {
		t.Fatalf("byHash must hold only the active token: %+v", reopened.byHash)
	}
}

func TestVerifyConcurrent(t *testing.T) {
	s := newTestStore(t)
	_, secret, err := s.Create("alice", "mine")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if owner, err := s.Verify(secret); err != nil || owner != "alice" {
				t.Errorf("concurrent Verify: owner=%q err=%v", owner, err)
			}
		}()
	}
	wg.Wait()
}

func TestPersistLockedErrors(t *testing.T) {
	t.Run("temp file in missing dir", func(t *testing.T) {
		s := newTestStore(t)
		s.path = filepath.Join(t.TempDir(), "missing", "agent-tokens.json")
		if err := s.persistLocked(); err == nil || !strings.Contains(err.Error(), "creating temp file") {
			t.Fatalf("err = %v, want creating temp file error", err)
		}
	})
	t.Run("rename onto directory", func(t *testing.T) {
		dir := t.TempDir()
		s := newTestStore(t)
		s.path = filepath.Join(dir, "asdir")
		if err := os.MkdirAll(filepath.Join(s.path, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := s.persistLocked(); err == nil || !strings.Contains(err.Error(), "renaming temp file") {
			t.Fatalf("err = %v, want renaming temp file error", err)
		}
		matches, err := filepath.Glob(filepath.Join(dir, ".tmp-*"))
		if err != nil {
			t.Fatal(err)
		}
		if len(matches) != 0 {
			t.Fatalf("leftover temporary files after failed persist: %v", matches)
		}
	})
}

func TestRevokeAnyIgnoresOwner(t *testing.T) {
	s := newTestStore(t)
	rec, secret, err := s.Create("alice", "mine")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if ok, err := s.RevokeAny("no-such-id"); ok || err != nil {
		t.Fatalf("RevokeAny unknown: ok=%v err=%v", ok, err)
	}
	if ok, err := s.RevokeAny(rec.ID); !ok || err != nil {
		t.Fatalf("RevokeAny: ok=%v err=%v", ok, err)
	}
	if _, err := s.Verify(secret); !errors.Is(err, ErrUnverified) {
		t.Fatalf("Verify after RevokeAny err = %v, want ErrUnverified", err)
	}
	if ok, err := s.RevokeAny(rec.ID); !ok || err != nil {
		t.Fatalf("RevokeAny again: ok=%v err=%v", ok, err)
	}
}
