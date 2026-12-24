package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A paused Deployment skips every later pin and no alert sees the annotation
// (#760), so a runbook or deploy doc that sets the pause must also lift it.
func TestRunbooksThatPauseAutodeployAlsoResume(t *testing.T) {
	const annotation = "dibs.hivecommons.dev/autodeploy-pause"
	files, err := filepath.Glob(filepath.Join(runbooksDir, "*.md"))
	if err != nil || len(files) == 0 {
		t.Fatalf("glob %s: %v (%d files)", runbooksDir, err, len(files))
	}
	files = append(files, filepath.Join(runbooksDir, "..", "deploy", "README.md"))

	checked := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		if !strings.Contains(string(raw), annotation+"=true") {
			continue
		}
		checked++
		// kubectl removes an annotation with a trailing "-".
		if !strings.Contains(string(raw), annotation+"-") {
			t.Errorf("%s sets %s=true but never removes it", f, annotation)
		}
	}
	if checked == 0 {
		t.Fatalf("no document sets %s=true; update this test if the pause mechanism changed", annotation)
	}
}
