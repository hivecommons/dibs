package server

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// servedUI returns everything a browser loads for the UI under prefix (the
// page plus each script and style file it references), for tests that pin
// copy or markers wherever in the UI they live.
func servedUI(t *testing.T, h http.Handler, prefix, session string) string {
	t.Helper()
	var b strings.Builder
	for _, p := range append([]string{""}, uiAssetNames()...) {
		rec := doJSON(t, h, "GET", prefix+p, session, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s%s: %d", prefix, p, rec.Code)
		}
		b.WriteString(rec.Body.String())
		b.WriteString("\n")
	}
	return b.String()
}

func uiAssetNames() []string {
	var names []string
	for n := range uiAssets {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// TestUIAssetsServed pins how the page's script and style files are served:
// public (logged-out visitors get the landing), at the root and behind a
// DIBS_BASE_PATH prefix, with their Content-Type, and revalidated on every
// load (no-cache + ETag) because their URLs carry no version.
func TestUIAssetsServed(t *testing.T) {
	for _, base := range []string{"/", "/ideas"} {
		h := newTestServer(t, base)
		prefix := strings.TrimSuffix(base, "/") + "/"
		for _, name := range uiAssetNames() {
			rec := doJSON(t, h, "GET", prefix+name, "", nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s%s logged out: %d", prefix, name, rec.Code)
			}
			if got := rec.Header().Get("Content-Type"); got != uiAssets[name] {
				t.Errorf("%s Content-Type = %q, want %q", name, got, uiAssets[name])
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
				t.Errorf("%s Cache-Control = %q, want no-cache", name, got)
			}
			etag := rec.Header().Get("ETag")
			if etag == "" || rec.Body.Len() == 0 {
				t.Fatalf("%s: empty body or no ETag", name)
			}
			req := httptest.NewRequest("GET", prefix+name, nil)
			req.Header.Set("If-None-Match", etag)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != http.StatusNotModified {
				t.Errorf("%s with matching If-None-Match: %d, want 304", name, rr.Code)
			}
		}
	}
}

// TestUIPageLoadsItsAssetsRelatively pins the split of the UI into
// index.html + app.css/app.js/landing.js: the page links each asset by a
// RELATIVE URL (so it resolves under any DIBS_BASE_PATH) and carries no
// inline <script> or <style> block, so UI code stays in the files the node
// tests load.
func TestUIPageLoadsItsAssetsRelatively(t *testing.T) {
	h := newTestServer(t, "/")
	page := doJSON(t, h, "GET", "/", "", nil).Body.String()
	for _, want := range []string{
		`<link rel="stylesheet" href="app.css">`,
		`<script src="app.js"></script>`,
		`<script src="landing.js"></script>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("UI page missing %s", want)
		}
	}
	if strings.Contains(page, "<script>") || strings.Contains(page, "<style>") {
		t.Error("UI page has an inline <script> or <style> block; put it in static/app.js or app.css")
	}
}
