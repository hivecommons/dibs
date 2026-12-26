package server

import (
	"os"
	"strings"
	"testing"
)

// The autodeploy runbook tells an operator whether a failed run touched the
// cluster by which lines its log has. That only holds while autodeploy.sh
// still writes those lines, and writes "backup verified:" before it applies.
func TestRunbookAutodeployPreApplyMarkers(t *testing.T) {
	read := func(path string) string {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return string(raw)
	}
	runbook := read(runbooksDir + "/incident-response.md")
	script := read("../../deploy/autodeploy/autodeploy.sh")

	for _, marker := range []string{"backup verified:", "rollback:", "rolled out"} {
		if !strings.Contains(runbook, "`"+marker+"`") {
			t.Errorf("incident-response.md does not name the %q log line", marker)
		}
		if !strings.Contains(script, `log "`+marker) {
			t.Errorf("autodeploy.sh no longer logs %q", marker)
		}
	}
	for _, marker := range []string{"cannot resolve", "cannot fetch", "backup:", "pin is not", "unexpected shape", "server-side dry run rejected"} {
		if !strings.Contains(runbook, marker) || !strings.Contains(script, marker) {
			t.Errorf("%q must appear in both incident-response.md and autodeploy.sh", marker)
		}
	}

	backup := strings.Index(script, "\n\tbackup\n")
	apply := strings.Index(script, "kc apply -f ")
	if backup < 0 || apply < 0 || backup > apply {
		t.Errorf("autodeploy.sh must run backup before the first apply (backup=%d apply=%d)", backup, apply)
	}
}
