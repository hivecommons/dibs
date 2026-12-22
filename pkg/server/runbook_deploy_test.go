package server

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The pod-restart runbook tells the operator answering an OOMKill what memory
// limit the Deployment sets. Nothing ties that figure to deploy/deployment.yaml:
// the 256Mi → 512Mi raise for the extraction worker (#595) left the runbook
// quoting a limit the Deployment no longer had (#750), and an operator
// mid-incident either misjudged the headroom or concluded the deployed
// manifest was not the one in git. This test pins every Kubernetes memory
// quantity a runbook cites in a paragraph about the memory limit to the
// manifest's actual value, the same way runbook_logs_test.go pins quoted log
// lines to the slog calls that emit them.

var (
	// memQuantityRe finds a Kubernetes memory quantity (512Mi, 2Gi) in runbook
	// prose. The trailing \b keeps it from matching "MiB" (as in the worker's
	// "~160 MiB data budget"), which is prose, not a manifest value.
	memQuantityRe = regexp.MustCompile(`\b(\d+)(Mi|Gi)\b`)

	// manifestMemRe anchors the same quantity to a whole manifest value.
	manifestMemRe = regexp.MustCompile(`^(\d+)(Mi|Gi)$`)
)

// memQuantityBytes converts a <n>Mi or <n>Gi quantity to bytes, or -1 when
// the value is not in a form this test understands.
func memQuantityBytes(raw string) int64 {
	m := manifestMemRe.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return -1
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return -1
	}
	if m[2] == "Gi" {
		return n << 30
	}
	return n << 20
}

// deploymentMemoryLimit reads resources.limits.memory of the dibs container
// from deploy/deployment.yaml.
func deploymentMemoryLimit(t *testing.T) (string, int64) {
	t.Helper()
	var d k8sDeployment
	loadManifest(t, "deployment.yaml", "Deployment", &d)
	for _, c := range d.Spec.Template.Spec.Containers {
		if c.Name != "dibs" {
			continue
		}
		raw := strings.TrimSpace(c.Resources.Limits.Memory)
		if raw == "" {
			t.Fatalf("deploy/deployment.yaml container %s sets no resources.limits.memory", c.Name)
		}
		bytes := memQuantityBytes(raw)
		if bytes < 0 {
			t.Fatalf("deploy/deployment.yaml resources.limits.memory = %q; only <n>Mi/<n>Gi is understood here, extend this test when changing units", raw)
		}
		return raw, bytes
	}
	t.Fatal("deploy/deployment.yaml has no dibs container")
	return "", 0
}

// TestRunbookMemoryLimitMatchesDeployment checks that every memory quantity
// in a runbook paragraph about the Deployment memory limit is the limit
// deploy/deployment.yaml actually sets. Wrapping is joined first, so a
// quantity and the phrase it belongs to may span a line break.
func TestRunbookMemoryLimitMatchesDeployment(t *testing.T) {
	rawLimit, limit := deploymentMemoryLimit(t)

	files, err := filepath.Glob(filepath.Join(runbooksDir, "*.md"))
	if err != nil || len(files) == 0 {
		t.Fatalf("glob %s: %v (%d files)", runbooksDir, err, len(files))
	}

	checked := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		for _, para := range strings.Split(string(raw), "\n\n") {
			joined := strings.Join(strings.Fields(para), " ")
			if !strings.Contains(joined, "memory limit") && !strings.Contains(joined, "limits.memory") {
				continue
			}
			for _, m := range memQuantityRe.FindAllStringSubmatch(joined, -1) {
				checked++
				q := m[1] + m[2]
				if got := memQuantityBytes(q); got != limit {
					t.Errorf("%s: cites %s as the Deployment memory limit but deploy/deployment.yaml sets %s; update the runbook together with the manifest so the two agree",
						filepath.Base(f), q, rawLimit)
				}
			}
		}
	}
	// The pod-restart runbook is expected to state the concrete limit — an
	// operator mid-incident should not have to open the manifest to know the
	// order of magnitude. Zero matches means it stopped doing so, or the
	// extraction broke.
	if checked == 0 {
		t.Fatalf("no runbook paragraph about the memory limit cites a <n>Mi/<n>Gi figure; the pod-restart runbook is expected to state the limit")
	}
}
