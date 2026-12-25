package server

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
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

// The autodeploy job applies the whole `main` copy of deploy/deployment.yaml
// and deploy/ingress.yaml, while the pin-bump workflow rewrites only the
// image line. Resuming on a good pin alone would let the next bump reapply a
// bad probe, env, limit or Ingress rule that is still on `main`, so the
// runbook's resume step must also condition removing the pause on the
// offending manifest change being reverted or fixed there.
func TestRunbookResumeRequiresManifestRevertOnMain(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(runbooksDir, "release-rollback.md"))
	if err != nil {
		t.Fatalf("read release-rollback.md: %v", err)
	}
	joined := strings.Join(strings.Fields(string(raw)), " ")
	i := strings.Index(joined, "Resume automatic rollouts")
	if i < 0 {
		t.Fatal("release-rollback.md lost its resume-automatic-rollouts step; update this test if the rollback procedure changed")
	}
	resume := joined[i:]
	for _, needle := range []string{"deployment.yaml", "ingress.yaml", "main", "revert"} {
		if !strings.Contains(resume, needle) {
			t.Errorf("the resume step must condition removing the pause on the offending manifest change being reverted or fixed on `main`; %q is missing from it", needle)
		}
	}
}
