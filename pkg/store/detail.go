package store

import "strings"

// Actionable-detail hint states (docs/idea-intake-trust.md, "One quality
// signal: actionable detail").
const (
	DetailComplete    = "complete"
	DetailNeedsDetail = "needs_detail"
)

// Names of the parts the actionable-detail hint looks for, in the order a
// needs_detail hint lists them.
const (
	DetailPartTitle          = "Title"
	DetailPartProblem        = "Problem"
	DetailPartProposedChange = "Proposed change"
)

// DetailTemplate is the body template suggested to authors. Submitting
// without it is allowed; it only helps the hint read complete.
const DetailTemplate = "## Problem\n\n\n## Proposed change\n\n"

// ActionableDetail is the deterministic actionable-detail hint: a writing aid
// for the author and a review-queue hint for admins. It is never a spam
// verdict, ranking score, or measure of the ideator, and nothing in Dibs acts
// on it automatically — moderation, quotas, matching, and repository
// decisions ignore it.
type ActionableDetail struct {
	// State is DetailComplete or DetailNeedsDetail.
	State string `json:"state"`
	// Missing names the absent or empty parts (DetailPart* values) when
	// State is DetailNeedsDetail.
	Missing []string `json:"missing,omitempty"`
}

// EvaluateActionableDetail computes the hint from a title and markdown body:
// complete when the trimmed title is nonempty and the body has nonempty
// "Problem" and "Proposed change" sections (ATX headings of any level, case
// ignored, a trailing colon allowed); otherwise needs_detail naming what is
// missing. A section's content runs to the next heading of the same or a
// higher level; whitespace-only content counts as empty. Headings inside
// fenced code blocks are ignored. It is a pure function: no I/O and no
// third-party service sees the text.
func EvaluateActionableDetail(title, body string) ActionableDetail {
	var missing []string
	if strings.TrimSpace(title) == "" {
		missing = append(missing, DetailPartTitle)
	}
	found := markdownSections(body)
	for _, part := range []string{DetailPartProblem, DetailPartProposedChange} {
		if !found[strings.ToLower(part)] {
			missing = append(missing, part)
		}
	}
	if len(missing) == 0 {
		return ActionableDetail{State: DetailComplete}
	}
	return ActionableDetail{State: DetailNeedsDetail, Missing: missing}
}

// markdownSections maps each lowercased ATX heading text in body to whether
// at least one section under that heading has non-whitespace content.
func markdownSections(body string) map[string]bool {
	type open struct {
		name  string
		level int
	}
	found := map[string]bool{}
	var stack []open
	fence := ""
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if fence == "" {
			if level, name, ok := atxHeading(line); ok {
				for len(stack) > 0 && stack[len(stack)-1].level >= level {
					stack = stack[:len(stack)-1]
				}
				for _, s := range stack {
					found[s.name] = true // a subheading is content of its parent
				}
				if _, seen := found[name]; !seen {
					found[name] = false
				}
				stack = append(stack, open{name: name, level: level})
				continue
			}
			if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
				fence = trimmed[:3]
			}
		} else if strings.HasPrefix(trimmed, fence) {
			fence = ""
		}
		if trimmed != "" {
			for _, s := range stack {
				found[s.name] = true
			}
		}
	}
	return found
}

// atxHeading parses a markdown ATX heading ("## Problem", "# Proposed
// change ##", "### problem:"), returning its level and lowercased text.
func atxHeading(line string) (int, string, bool) {
	indent := len(line) - len(strings.TrimLeft(line, " "))
	if indent > 3 {
		return 0, "", false
	}
	s := line[indent:]
	level := len(s) - len(strings.TrimLeft(s, "#"))
	if level < 1 || level > 6 {
		return 0, "", false
	}
	rest := s[level:]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
		return 0, "", false // "#hashtag" is not a heading
	}
	text := strings.TrimSpace(rest)
	if closed := strings.TrimRight(text, "#"); closed != text && (closed == "" || strings.HasSuffix(closed, " ") || strings.HasSuffix(closed, "\t")) {
		text = strings.TrimSpace(closed)
	}
	text = strings.TrimSpace(strings.TrimSuffix(text, ":"))
	return level, strings.ToLower(strings.Join(strings.Fields(text), " ")), true
}

// refreshDetail recomputes the idea's actionable-detail hint from its current
// title and body. The hint is derived, never trusted from storage, so every
// read and write reflects the content as saved.
func (i *Idea) refreshDetail() {
	d := EvaluateActionableDetail(i.Title, i.Body)
	i.ActionableDetail = &d
}
