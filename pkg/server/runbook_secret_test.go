package server

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The Deployment reads its Secret as optional, so an operator who follows a
// runbook to a wrongly named one gets NotFound, or creates a Secret the pod
// silently ignores. Pin every Secret and ConfigMap a runbook names to a
// reference in deploy/deployment.yaml.
func TestRunbookSecretAndConfigMapNamesMatchDeployment(t *testing.T) {
	manifest, err := os.ReadFile(filepath.Join(runbooksDir, "..", "deploy", "deployment.yaml"))
	if err != nil {
		t.Fatalf("read deployment.yaml: %v", err)
	}
	mounted := map[string]string{}
	refRe := regexp.MustCompile(`(configMapRef|secretRef):\s+name:\s+(\S+)`)
	for _, m := range refRe.FindAllStringSubmatch(string(manifest), -1) {
		mounted[strings.TrimSuffix(m[1], "Ref")] = m[2]
	}

	files, err := filepath.Glob(filepath.Join(runbooksDir, "*.md"))
	if err != nil {
		t.Fatalf("glob %s: %v", runbooksDir, err)
	}
	namedRe := regexp.MustCompile("`([a-z0-9-]+)`\\s+(?i:(secret|configmap))\\b")
	checked := map[string]int{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		for _, m := range namedRe.FindAllStringSubmatch(string(raw), -1) {
			kind := strings.ToLower(m[2])
			if kind == "configmap" {
				kind = "configMap"
			}
			checked[kind]++
			if m[1] != mounted[kind] {
				t.Errorf("%s: names the %q %s but deploy/deployment.yaml reads %q", filepath.Base(f), m[1], kind, mounted[kind])
			}
		}
	}
	if checked["secret"] == 0 || checked["configMap"] == 0 {
		t.Fatalf("expected the runbooks to name both the Secret and the ConfigMap, found %v", checked)
	}
}
