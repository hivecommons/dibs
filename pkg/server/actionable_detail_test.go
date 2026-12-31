package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hivecommons/dibs/pkg/auth"
	"github.com/hivecommons/dibs/pkg/deps"
	"github.com/hivecommons/dibs/pkg/match"
	"github.com/hivecommons/dibs/pkg/registry"
	"github.com/hivecommons/dibs/pkg/store"
)

type detailView struct {
	ID               string                  `json:"id"`
	ContentRev       int64                   `json:"contentRev"`
	ModerationState  string                  `json:"moderationState"`
	ActionableDetail *store.ActionableDetail `json:"actionableDetail"`
}

// TestActionableDetailHintAcrossRoutes drives the actionable-detail hint
// through the assembled server, at the root and behind DIBS_BASE_PATH: it is
// evaluated on the author's input before refinement, returned to the author
// on create and recomputed on saved edits, filterable in the admin review
// queue, hidden from everyone else, and it never moves moderation.
func TestActionableDetailHintAcrossRoutes(t *testing.T) {
	t.Setenv("DIBS_ADMINS", "root")
	for _, base := range []string{"", "/ideas"} {
		t.Run("base="+base, func(t *testing.T) {
			dir := t.TempDir()
			st, err := store.New(dir)
			if err != nil {
				t.Fatal(err)
			}
			reg, err := registry.New(dir)
			if err != nil {
				t.Fatal(err)
			}
			// The LLM "refines" into a fully templated body: the hint must
			// still describe what the author wrote.
			llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"Refined\n\n## Problem\nx\n\n## Proposed change\ny"}}]}`))
			}))
			defer llm.Close()
			h := New(Config{
				BasePath: base,
				Hub: &auth.FakeHub{Sessions: map[string]auth.Identity{
					"bob":   {Username: "bob"},
					"carol": {Username: "carol"},
					"root":  {Username: "root"},
				}},
				Deps: deps.Deps{Store: st, Registry: reg, Engine: &match.Engine{Store: st, Registry: reg, LLM: &match.LLM{BaseURL: llm.URL}}},
			})

			rec := doJSON(t, h, "POST", base+"/api/refine", "bob", map[string]string{"title": "Rough", "body": "Just an idea."})
			if rec.Code != http.StatusOK {
				t.Fatalf("refine: %d %s", rec.Code, rec.Body.String())
			}
			ref := decode[struct {
				Refined          bool                   `json:"refined"`
				ActionableDetail store.ActionableDetail `json:"actionableDetail"`
			}](t, rec)
			if !ref.Refined || ref.ActionableDetail.State != store.DetailNeedsDetail ||
				!slices.Equal(ref.ActionableDetail.Missing, []string{store.DetailPartProblem, store.DetailPartProposedChange}) {
				t.Fatalf("refine hint must describe the input: %+v", ref)
			}

			// Submission without the template is allowed.
			rec = doJSON(t, h, "POST", base+"/api/ideas", "bob", map[string]string{"title": "Rough", "body": "Just an idea.", "visibility": "public"})
			if rec.Code != http.StatusCreated {
				t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
			}
			rough := decode[detailView](t, rec)
			if rough.ActionableDetail == nil || rough.ActionableDetail.State != store.DetailNeedsDetail {
				t.Fatalf("created hint = %+v", rough.ActionableDetail)
			}
			rec = doJSON(t, h, "POST", base+"/api/ideas", "bob", map[string]string{
				"title": "Ready", "body": "## Problem\nslow\n\n## Proposed change\ncache", "visibility": "public"})
			if rec.Code != http.StatusCreated {
				t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
			}
			ready := decode[detailView](t, rec)
			if ready.ActionableDetail.State != store.DetailComplete || ready.ModerationState != store.ModerationPending {
				t.Fatalf("complete idea = %+v: the hint must not move moderation", ready)
			}

			queue := func(query string) []detailView {
				t.Helper()
				rec := doJSON(t, h, "GET", base+"/api/admin/ideas"+query, "root", nil)
				if rec.Code != http.StatusOK {
					t.Fatalf("admin %s: %d %s", query, rec.Code, rec.Body.String())
				}
				return decode[[]detailView](t, rec)
			}
			if got := queue("?moderation=pending&detail=needs_detail"); len(got) != 1 || got[0].ID != rough.ID || got[0].ActionableDetail.State != store.DetailNeedsDetail {
				t.Fatalf("needs_detail queue = %+v", got)
			}
			if got := queue("?detail=complete"); len(got) != 1 || got[0].ID != ready.ID {
				t.Fatalf("complete queue = %+v", got)
			}
			if got := queue(""); len(got) != 2 || got[0].ActionableDetail == nil || got[1].ActionableDetail == nil {
				t.Fatalf("unfiltered admin listing = %+v", got)
			}
			if rec := doJSON(t, h, "GET", base+"/api/admin/ideas?detail=great", "root", nil); rec.Code != http.StatusBadRequest {
				t.Fatalf("bad detail filter: %d, want 400", rec.Code)
			}

			// A saved edit recomputes the hint.
			rec = doJSON(t, h, "PUT", base+"/api/ideas/"+rough.ID, "bob", map[string]string{
				"title": "Rough", "body": "## Problem\nit hurts\n## Proposed change\nfix it", "visibility": "public"})
			if rec.Code != http.StatusOK {
				t.Fatalf("edit: %d %s", rec.Code, rec.Body.String())
			}
			if got := decode[detailView](t, rec); got.ActionableDetail.State != store.DetailComplete {
				t.Fatalf("edited hint = %+v", got.ActionableDetail)
			}

			// Approved and public, the idea is readable by others — without
			// the hint, in direct reads and in the public listing.
			if rec := doJSON(t, h, "POST", base+"/api/admin/ideas/"+ready.ID+"/moderate", "root",
				map[string]any{"to": "approved", "contentRev": ready.ContentRev}); rec.Code != http.StatusOK {
				t.Fatalf("approve: %d %s", rec.Code, rec.Body.String())
			}
			rec = doJSON(t, h, "GET", base+"/api/ideas/"+ready.ID, "carol", nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("stranger read: %d", rec.Code)
			}
			if got := decode[detailView](t, rec); got.ActionableDetail != nil {
				t.Fatalf("stranger sees the hint: %+v", got.ActionableDetail)
			}
			rec = doJSON(t, h, "GET", base+"/api/ideas?scope=public", "carol", nil)
			if got := decode[[]detailView](t, rec); len(got) != 1 || got[0].ActionableDetail != nil {
				t.Fatalf("public listing = %+v, want the idea without its hint", got)
			}
			rec = doJSON(t, h, "GET", base+"/api/ideas/"+ready.ID, "bob", nil)
			if got := decode[detailView](t, rec); got.ActionableDetail == nil {
				t.Fatal("author read lost the hint")
			}
		})
	}
}

// TestUIDetailHelpers: the wizard's optional template and its tip text.
func TestUIDetailHelpers(t *testing.T) {
	out := runUIJS(t, `
var b = $('f-body');
b.value = '';
addDetailTemplate();
var empty = b.value;
b.value = 'My idea.  \n';
addDetailTemplate();
console.log(JSON.stringify({
  empty: empty,
  appended: b.value,
  complete: detailNote({state: 'complete'}),
  none: detailNote(undefined),
  needs: detailNote({state: 'needs_detail', missing: ['Problem', 'Proposed change']})
}));
`)
	var got struct{ Empty, Appended, Complete, None, Needs string }
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("bad node output %q: %v", out, err)
	}
	// The UI inserts the same template the store documents.
	if got.Empty != store.DetailTemplate || got.Appended != "My idea.\n\n"+store.DetailTemplate {
		t.Fatalf("template insertion = %+v", got)
	}
	if got.Complete != "" || got.None != "" ||
		got.Needs != "Tip: your draft has no Problem / Proposed change yet. Adding it helps reviewers, but you can continue without it." {
		t.Fatalf("detail notes = %+v", got)
	}
}
