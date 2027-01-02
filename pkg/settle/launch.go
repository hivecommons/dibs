package settle

// This file is the DEFAULT settlement flow — Dibs as pure matchmaker.
// Instead of opening the issue server-side, Dibs hands the ideator a
// prefilled new-issue URL on the target repo's forge; they file it with
// their OWN account, so the forge natively attributes the issue to them.
// Dibs then records the issue URL the ideator pastes back
// (accepted → issue_launched → settled).
//
// The URL building, URL parsing and repo-ID shape rules live in the forge
// layer (pkg/forge, decisions D1–D3 in docs/forge-and-repo-coverage.md);
// only the forge-neutral text assembly — footers, the IdeaMarker and the
// truncation note — stays here.

import (
	"fmt"
	"strings"

	"github.com/hivecommons/dibs/pkg/forge"
)

// Footer is the attribution line issues filed on HIVE-MANAGED repos end
// with — they already have agent capacity, so no pitch is needed. It is
// public-facing text on real repos: one plain line, no flourish.
const Footer = "Listed via dibs.hivecommons.dev"

// ExternalFooter is the growth-loop call-to-action appended to issues filed
// on repos NOT managed by a hive: every idea filed externally advertises
// hive to that repo's maintainers.
const ExternalFooter = "Listed via dibs.hivecommons.dev.\n" +
	"This idea arrived via DIBS (https://dibs.hivecommons.dev). Give this repo agent capacity by requesting a hive at https://hive.hivecommons.dev; clankers, powered by donated AI tokens, implement accepted ideas. Once the repo has a hive, this issue can be assigned to it and built."

// footerFor picks the footer by hive membership of the target repo.
func footerFor(hiveManaged bool) string {
	if hiveManaged {
		return Footer
	}
	return ExternalFooter
}

// footerBlockFor is footerFor with its separator, as appended to bodies.
// A non-empty ideaID appends IdeaMarker on its own line after the footer.
func footerBlockFor(hiveManaged bool, ideaID string) string {
	block := "\n\n---\n" + footerFor(hiveManaged)
	if ideaID != "" {
		block += "\n" + IdeaMarker(ideaID)
	}
	return block
}

// markerPrefix/markerSuffix delimit the HTML comment IdeaMarker emits.
// GitHub does not render HTML comments but returns them verbatim through
// the issues API, so the marker ties a filed issue to one Dibs idea.
const (
	markerPrefix = "<!-- dibs-idea: "
	markerSuffix = " -->"
)

// IdeaMarker is the hidden line the launch footer carries so settlement can
// verify that the pasted issue was filed for this idea and not merely on
// the right repo (see VerifyFiledIssue).
func IdeaMarker(ideaID string) string { return markerPrefix + ideaID + markerSuffix }

// HasIdeaMarker reports whether body carries IdeaMarker(ideaID).
func HasIdeaMarker(body, ideaID string) bool {
	return ideaID != "" && strings.Contains(body, IdeaMarker(ideaID))
}

// stripTrailingMarker removes a trailing IdeaMarker line so footer
// idempotence checks see the footer itself.
func stripTrailingMarker(body string) string {
	if !strings.HasSuffix(body, markerSuffix) {
		return body
	}
	if i := strings.LastIndex(body, "\n"+markerPrefix); i >= 0 {
		return strings.TrimRight(body[:i], "\n ")
	}
	return body
}

// MaxIssueURLLen is the prefilled new-issue URL budget, kept for callers
// that reason about truncation; the per-forge limit a settlement actually
// uses comes from forge.Forge.NewIssueURL.
const MaxIssueURLLen = forge.MaxIssueURLLen

// truncationNote is appended (before the footer) when the body had to be
// cut to fit the URL budget.
const truncationNote = "\n\n_(Draft truncated to fit the URL. Paste the full text from Dibs over this section.)_"

// LaunchBody returns body terminated by the Dibs footer (idempotent).
// hiveManaged selects the footer: the short attribution for hive-managed
// repos, the "request a hive" growth CTA for external ones.
func LaunchBody(body string, hiveManaged bool) string {
	return LaunchBodyFor(body, hiveManaged, "")
}

// LaunchBodyFor is LaunchBody with the IdeaMarker for ideaID appended after
// the footer (omitted when ideaID is empty). A body that already ends with
// the footer keeps that footer; when ideaID is set it still ends with this
// idea's marker (VerifyFiledIssue needs it for ideators without a GitHub
// login), replacing a trailing marker that names another idea.
func LaunchBodyFor(body string, hiveManaged bool, ideaID string) string {
	body = strings.TrimRight(body, "\n ")
	bare := stripTrailingMarker(body)
	if strings.HasSuffix(bare, Footer) || strings.HasSuffix(bare, ExternalFooter) {
		if ideaID == "" || strings.HasSuffix(body, "\n"+IdeaMarker(ideaID)) {
			return body
		}
		return bare + "\n" + IdeaMarker(ideaID)
	}
	return body + footerBlockFor(hiveManaged, ideaID)
}

// NewIssueURL builds the prefilled new-issue URL for repoID with the
// ideated label. When the encoded URL would exceed the forge's URL-length
// limit the body is truncated rune-safely (a note and the footer matching
// hiveManaged are preserved) and truncated=true — callers should then offer
// the full body via copy-to-clipboard.
func NewIssueURL(repoID, title, body string, hiveManaged bool) (issueURL string, truncated bool) {
	return NewIssueURLFor(repoID, title, body, hiveManaged, "")
}

// NewIssueURLFor is NewIssueURL whose truncation tail also preserves the
// IdeaMarker for ideaID (omitted when empty), so a shortened body still
// identifies the idea it was filed for.
func NewIssueURLFor(repoID, title, body string, hiveManaged bool, ideaID string) (issueURL string, truncated bool) {
	f := forgeFor(repoID)
	full, limit := f.NewIssueURL(repoID, title, body, []string{Label})
	if len(full) <= limit {
		return full, false
	}
	build := func(b string) string {
		u, _ := f.NewIssueURL(repoID, title, b, []string{Label})
		return u
	}
	tail := truncationNote + footerBlockFor(hiveManaged, ideaID)
	runes := []rune(body)
	// Binary-search the longest body prefix whose encoded URL fits.
	lo, hi := 0, len(runes)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if len(build(string(runes[:mid])+"…"+tail)) <= limit {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return build(string(runes[:lo]) + "…" + tail), true
}

// forgeFor resolves repoID's forge for URL building. A repo ID that
// resolves to no forge keeps today's behaviour — the GitHub URL built from
// the raw string — because every TargetRepo is validated at offer time or
// registry-synced before it is stored, so an unresolvable ID cannot reach
// here through the API.
func forgeFor(repoID string) forge.Forge {
	if f, err := forge.Resolve(repoID); err == nil {
		return f
	}
	return &forge.GitHub{}
}

// ValidateIssueURL checks that raw is a real issue URL on repoID's forge —
// on GitHub, https://github.com/{org}/{repo}/issues/{N} — the shape the
// ideator pastes back to confirm they filed the issue. A URL on any host
// Dibs does not know is rejected by forge resolution (the D3 host check).
func ValidateIssueURL(raw, repoID string) error {
	f, err := forge.ForURL(raw)
	if err != nil {
		return err
	}
	got, _, err := f.ParseIssueURL(strings.TrimSpace(raw))
	if err != nil {
		return err
	}
	if !strings.EqualFold(got, repoID) {
		return fmt.Errorf("settle: issue URL is not on the accepting repo %s", repoID)
	}
	return nil
}

// ValidateRepoID checks that repoID is well-formed for its forge — on
// GitHub, the "org/name" shape required when an ideator targets an
// EXTERNAL (non-hive) repo. A repo ID naming an unknown forge host is
// rejected by forge resolution (the D3 host check).
func ValidateRepoID(repoID string) error {
	f, err := forge.Resolve(repoID)
	if err != nil {
		return err
	}
	return f.ValidateRepoID(repoID)
}
