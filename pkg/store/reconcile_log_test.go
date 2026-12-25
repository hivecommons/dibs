package store

import (
	"bytes"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/hivecommons/dibs/pkg/fsutil"
)

// An idea file that reconcile skips is missing from every listing, so each one
// must be named in the logs.
func TestNewReconcileLogsSkippedIdeaFiles(t *testing.T) {
	s, dir := newTestStore(t)
	if err := os.WriteFile(s.ideaPath("corrupt001"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	wrong := validIdea("bob")
	wrong.ID = "other00001"
	if err := fsutil.AtomicWriteJSON(s.ideaPath("mismatch01"), wrong); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(s.ideaPath("doesnotexist"), s.ideaPath("dangling01")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}

	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	if _, err := New(dir); err != nil {
		t.Fatalf("New: %v", err)
	}
	for _, id := range []string{"corrupt001", "mismatch01", "dangling01"} {
		want := `"msg":"store reconcile skipped idea file","idea_id":"` + id + `","err":`
		if !strings.Contains(buf.String(), want) {
			t.Errorf("no warning for %s in logs:\n%s", id, buf.String())
		}
	}
}
