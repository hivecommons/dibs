package store

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

// TestEvaluateActionableDetail pins the hint rule from
// docs/idea-intake-trust.md: complete needs a nonempty trimmed title and
// nonempty Problem and Proposed change sections; anything else is
// needs_detail naming what is missing. Headings ignore case, and
// whitespace-only section content is empty.
func TestEvaluateActionableDetail(t *testing.T) {
	both := "## Problem\nIt is slow.\n\n## Proposed change\nCache it.\n"
	cases := []struct {
		name, title, body string
		missing           []string // nil = complete
	}{
		{"template filled", "Speed up", both, nil},
		{"case and level ignored", "T", "# PROBLEM\nx\n#### proposed CHANGE ##\ny", nil},
		{"trailing colon and closing hashes", "T", "### Problem:\nx\n## Proposed change: ##\ny", nil},
		{"indented headings and extra spaces", "T", "   ##   Problem  \nx\n  ## Proposed   change\ny", nil},
		{"subheading counts as content", "T", "## Problem\n### Detail\n## Proposed change\ny", nil},
		{"duplicate heading, one filled", "T", "## Problem\n\n## Problem\nx\n## Proposed change\ny", nil},
		{"blank title", "  \t", both, []string{DetailPartTitle}},
		{"empty problem", "T", "## Problem\n   \n\t\n## Proposed change\ny", []string{DetailPartProblem}},
		{"empty proposed change at end", "T", "## Problem\nx\n## Proposed change\n  \n", []string{DetailPartProposedChange}},
		{"sibling heading ends the section", "T", "## Problem\n## Other\nx\n## Proposed change\ny", []string{DetailPartProblem}},
		{"non-template submission", "Idea", "Just a paragraph about the idea.", []string{DetailPartProblem, DetailPartProposedChange}},
		{"empty everything", "", "", []string{DetailPartTitle, DetailPartProblem, DetailPartProposedChange}},
		{"hashtag is not a heading", "T", "#Problem\nx\n#Proposed change\ny", []string{DetailPartProblem, DetailPartProposedChange}},
		{"four-space indent is code", "T", "    ## Problem\nx\n## Proposed change\ny", []string{DetailPartProblem}},
		{"seven hashes is not a heading", "T", "####### Problem\nx\n## Proposed change\ny", []string{DetailPartProblem}},
		{"heading inside a fence ignored", "T", "```\n## Problem\nx\n```\n## Proposed change\ny", []string{DetailPartProblem}},
		{"fence is section content", "T", "## Problem\n~~~\n## Proposed change\n~~~\n## Proposed change\ny", nil},
		{"other wording does not count", "T", "## Problems\nx\n## Proposal\ny", []string{DetailPartProblem, DetailPartProposedChange}},
		{"CRLF line endings", "T", "## Problem\r\nx\r\n## Proposed change\r\ny\r\n", nil},
		{"bare hashes heading", "T", "## Problem\nx\n##\n## Proposed change\ny", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluateActionableDetail(tc.title, tc.body)
			if tc.missing == nil {
				if got.State != DetailComplete || got.Missing != nil {
					t.Fatalf("got %+v, want complete", got)
				}
				return
			}
			if got.State != DetailNeedsDetail || !slices.Equal(got.Missing, tc.missing) {
				t.Fatalf("got %+v, want needs_detail missing %v", got, tc.missing)
			}
		})
	}
}

// TestDetailTemplateIsComplete: the suggested template, once each section
// has text, satisfies the hint.
func TestDetailTemplateIsComplete(t *testing.T) {
	if got := EvaluateActionableDetail("T", DetailTemplate); got.State != DetailNeedsDetail {
		t.Fatalf("empty template = %+v, want needs_detail", got)
	}
	filled := "## Problem\nslow\n\n## Proposed change\ncache\n"
	if got := EvaluateActionableDetail("T", filled); got.State != DetailComplete {
		t.Fatalf("filled template = %+v, want complete", got)
	}
}

// TestStoreRecomputesActionableDetail: the hint is derived on create, on
// every read, and on saved edits — a stale value on disk is never trusted.
func TestStoreRecomputesActionableDetail(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	idea := &Idea{Author: "bob", Title: "T", Body: "plain", Visibility: VisibilityPrivate}
	if err := s.Create(idea); err != nil {
		t.Fatal(err)
	}
	if idea.ActionableDetail == nil || idea.ActionableDetail.State != DetailNeedsDetail {
		t.Fatalf("created hint = %+v", idea.ActionableDetail)
	}
	got, err := s.Mutate(idea.ID, true, func(i *Idea) error {
		i.Body = "## Problem\nx\n## Proposed change\ny"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.ActionableDetail.State != DetailComplete {
		t.Fatalf("edited hint = %+v, want complete", got.ActionableDetail)
	}

	// Tamper with the stored value: reads recompute from the content.
	path := s.ideaPath(idea.ID)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["actionableDetail"] = map[string]any{"state": "bogus"}
	if raw, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	read, err := s.Get(idea.ID)
	if err != nil {
		t.Fatal(err)
	}
	if read.ActionableDetail.State != DetailComplete {
		t.Fatalf("read hint = %+v, want recomputed complete", read.ActionableDetail)
	}
}

// TestViewForDropsActionableDetail: the hint is for the author (and admins,
// through the admin listing) only — never a public per-idea quality score.
func TestViewForDropsActionableDetail(t *testing.T) {
	d := EvaluateActionableDetail("T", "x")
	idea := &Idea{Author: "bob", ActionableDetail: &d}
	if v := idea.ViewFor("Bob", func(string) bool { return false }); v.ActionableDetail == nil {
		t.Fatal("author view dropped the hint")
	}
	if v := idea.ViewFor("carol", func(string) bool { return true }); v.ActionableDetail != nil {
		t.Fatalf("non-author view kept the hint: %+v", v.ActionableDetail)
	}
	if idea.ActionableDetail == nil {
		t.Fatal("ViewFor mutated the original")
	}
}
