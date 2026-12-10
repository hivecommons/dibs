package server

import (
	"os"
	"strings"
	"testing"
)

// The voice-capture sections tell readers to run `dibs ingest ...` on their own
// machine. There are no release binaries, so the README must also say how to
// install the binary, and point both sections at it.
func TestReadmeSaysHowToInstallTheCLIItDocuments(t *testing.T) {
	readme, err := os.ReadFile(readmePath)
	if err != nil {
		t.Fatalf("read %s: %v", readmePath, err)
	}
	text := string(readme)
	if !strings.Contains(text, "dibs ingest") {
		t.Skip("README no longer documents dibs ingest")
	}
	const install = "go install github.com/hivecommons/dibs/cmd/dibs@latest"
	if !strings.Contains(text, install) {
		t.Errorf("%s documents `dibs ingest` but not how to install it (%q)", readmePath, install)
	}
	const link = "](#install-the-dibs-cli)"
	if !strings.Contains(text, "\n## Install the `dibs` CLI\n") {
		t.Errorf("%s has no \"Install the `dibs` CLI\" section for %s to target", readmePath, link)
	}
	for _, section := range []string{
		"## Capture voice notes from a Plaud recorder",
		"## Capture ideas dictated with Wispr Flow",
	} {
		body := sectionBody(text, section)
		if body == "" {
			t.Errorf("%s has no %q section", readmePath, section)
			continue
		}
		if !strings.Contains(body, link) {
			t.Errorf("%s section %q does not link the CLI install steps (%s)", readmePath, section, link)
		}
	}
}

// sectionBody returns the text under a level-2 heading, up to the next one.
func sectionBody(text, heading string) string {
	i := strings.Index(text, "\n"+heading+"\n")
	if i < 0 {
		return ""
	}
	body := text[i+len(heading)+2:]
	if j := strings.Index(body, "\n## "); j >= 0 {
		body = body[:j]
	}
	return body
}
