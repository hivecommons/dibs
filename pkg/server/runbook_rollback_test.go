package server

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// autodeploy.sh rolls back with `kubectl set image`, which leaves the failed
// release as the revision before the current one. A bare `rollout undo` would
// deploy it again, so every documented undo must name its revision.
func TestRunbooksNameTheRevisionWhenUndoingARollout(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(runbooksDir, "*.md"))
	if err != nil || len(files) == 0 {
		t.Fatalf("glob %s: %v (%d files)", runbooksDir, err, len(files))
	}
	files = append(files, filepath.Join(runbooksDir, "..", "deploy", "README.md"))

	// A command line, not prose that mentions `rollout undo` by name.
	undo := regexp.MustCompile(`(?m)^\s*kubectl\b.*\brollout undo\b.*$`)
	named := regexp.MustCompile(`--to-revision=`)
	checked := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		for _, cmd := range undo.FindAllString(string(raw), -1) {
			checked++
			if !named.MatchString(cmd) {
				t.Errorf("%s: %q needs --to-revision", f, cmd)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no rollout undo command found; update this test if the rollback procedure changed")
	}
}
