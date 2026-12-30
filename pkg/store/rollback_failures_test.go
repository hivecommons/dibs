package store

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

// failRollbackWrite makes every rollback write fail, modelling the faulting
// data volume that made the index write fail in the first place (issue
// #856): the same EIO/ENOSPC fault hits both writes.
func failRollbackWrite(t *testing.T) {
	t.Helper()
	orig := rollbackWriteFile
	rollbackWriteFile = func(string, []byte) error { return errors.New("rollback boom") }
	t.Cleanup(func() { rollbackWriteFile = orig })
}

// A rollback whose own write fails must not be discarded (issue #856): the
// counter increments, the store goes degraded so /readyz stops reporting
// the pod ready, and the idea file keeps the content the client was told
// failed — the divergence the degraded state exists to flag.
func TestMutateRollbackFailureIsSurfaced(t *testing.T) {
	s, _ := newTestStore(t)
	idea := validIdea("alice")
	if err := s.Create(idea); err != nil {
		t.Fatal(err)
	}
	before := rollbackFailures.Load()
	failRollbackWrite(t)
	blockIndex(t, s)
	if _, err := s.Mutate(idea.ID, true, func(i *Idea) error {
		i.Title = "Changed title"
		return nil
	}); err == nil {
		t.Fatal("Mutate succeeded, want index write error")
	}
	if got := rollbackFailures.Load(); got != before+1 {
		t.Fatalf("rollbackFailures = %d, want %d", got, before+1)
	}
	if err := s.Ping(); err == nil || !strings.Contains(err.Error(), "degraded") {
		t.Fatalf("Ping err = %v, want degraded error", err)
	}
	raw, err := os.ReadFile(s.ideaPath(idea.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "Changed title") {
		t.Fatalf("idea file = %q, want the mutated content the failed rollback left behind", raw)
	}

	// A second failure keeps counting and does not overwrite the degraded
	// error: only a restart clears it.
	if _, err := s.Mutate(idea.ID, true, func(i *Idea) error {
		i.Title = "Changed again"
		return nil
	}); err == nil {
		t.Fatal("second Mutate succeeded, want index write error")
	}
	if got := rollbackFailures.Load(); got != before+2 {
		t.Fatalf("rollbackFailures = %d, want %d", got, before+2)
	}
	if err := s.Ping(); err == nil || !strings.Contains(err.Error(), idea.ID) {
		t.Fatalf("Ping err = %v, want the first failure's idea id to survive", err)
	}
}

// The create path rolls back by removing the new idea file; a failing
// remove is surfaced the same way.
func TestCreateRollbackRemoveFailureIsSurfaced(t *testing.T) {
	s, _ := newTestStore(t)
	before := rollbackFailures.Load()
	orig := rollbackRemoveFile
	rollbackRemoveFile = func(string) error { return errors.New("remove boom") }
	t.Cleanup(func() { rollbackRemoveFile = orig })
	blockIndex(t, s)
	idea := validIdea("alice")
	if err := s.Create(idea); err == nil {
		t.Fatal("Create succeeded, want index write error")
	}
	if got := rollbackFailures.Load(); got != before+1 {
		t.Fatalf("rollbackFailures = %d, want %d", got, before+1)
	}
	if err := s.Ping(); err == nil || !strings.Contains(err.Error(), "degraded") {
		t.Fatalf("Ping err = %v, want degraded error", err)
	}
}

// The undo remove reporting the file already gone means the wanted end
// state (no file) holds: not a divergence, so it is neither counted nor
// degrading.
func TestCreateRollbackRemoveMissingFileNotCounted(t *testing.T) {
	s, _ := newTestStore(t)
	before := rollbackFailures.Load()
	orig := rollbackRemoveFile
	rollbackRemoveFile = func(string) error { return os.ErrNotExist }
	t.Cleanup(func() { rollbackRemoveFile = orig })
	blockIndex(t, s)
	if err := s.Create(validIdea("alice")); err == nil {
		t.Fatal("Create succeeded, want index write error")
	}
	if got := rollbackFailures.Load(); got != before {
		t.Fatalf("rollbackFailures = %d, want %d", got, before)
	}
	if err := s.Ping(); err != nil {
		t.Fatalf("Ping err = %v, want nil", err)
	}
}

// The delete path restores the removed idea file on a failed index write;
// a failing restore is surfaced, and the restored index row now points at
// a file that is gone — the divergence until restart reconciles it.
func TestDeleteRollbackFailureIsSurfaced(t *testing.T) {
	s, _ := newTestStore(t)
	idea := validIdea("alice")
	if err := s.Create(idea); err != nil {
		t.Fatal(err)
	}
	before := rollbackFailures.Load()
	failRollbackWrite(t)
	blockIndex(t, s)
	if err := s.Delete(idea.ID); err == nil {
		t.Fatal("Delete succeeded, want index write error")
	}
	if got := rollbackFailures.Load(); got != before+1 {
		t.Fatalf("rollbackFailures = %d, want %d", got, before+1)
	}
	if err := s.Ping(); err == nil || !strings.Contains(err.Error(), "degraded") {
		t.Fatalf("Ping err = %v, want degraded error", err)
	}
	if _, err := s.Get(idea.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get err = %v, want ErrNotFound for the file the failed rollback could not restore", err)
	}
}

// A rollback that succeeds keeps the store ready: the degraded state is
// only for the divergence a failed rollback leaves behind.
func TestSuccessfulRollbackKeepsStoreReady(t *testing.T) {
	s, _ := newTestStore(t)
	idea := validIdea("alice")
	if err := s.Create(idea); err != nil {
		t.Fatal(err)
	}
	before := rollbackFailures.Load()
	blockIndex(t, s)
	if _, err := s.Mutate(idea.ID, true, func(i *Idea) error {
		i.Title = "Changed title"
		return nil
	}); err == nil {
		t.Fatal("Mutate succeeded, want index write error")
	}
	if got := rollbackFailures.Load(); got != before {
		t.Fatalf("rollbackFailures = %d, want %d", got, before)
	}
	if err := s.Ping(); err != nil {
		t.Fatalf("Ping err = %v, want nil after a successful rollback", err)
	}
}

// The counter is exposed at /metrics in Prometheus text format with a
// stable name, which is what the DibsStoreRollbackFailed alert selects on.
func TestRollbackFailuresExposition(t *testing.T) {
	s, _ := newTestStore(t)
	idea := validIdea("alice")
	if err := s.Create(idea); err != nil {
		t.Fatal(err)
	}
	before := rollbackFailures.Load()
	failRollbackWrite(t)
	blockIndex(t, s)
	if _, err := s.Mutate(idea.ID, true, func(i *Idea) error {
		i.Title = "Changed title"
		return nil
	}); err == nil {
		t.Fatal("Mutate succeeded, want index write error")
	}
	var b strings.Builder
	WritePrometheus(&b)
	want := fmt.Sprintf("dibs_store_rollback_failures_total %d\n", before+1)
	if !strings.Contains(b.String(), want) {
		t.Fatalf("exposition = %q, want it to contain %q", b.String(), want)
	}
}
