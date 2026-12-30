package server

import (
	"net/http"
	"strings"
	"testing"
)

// TestUIPageShipsNoThirdPartyAnalytics pins the privacy invariant of the
// served UI page: it loads no client-side analytics or tracking. The page
// once loaded Google Analytics (gtag.js) unconditionally in <head> with no
// consent notice, opt-out, or Do-Not-Track handling; instead of gating it,
// the gtag block was removed (usage is measurable server-side from
// dibs_http_requests_total{route_group="ui"}). No <script> in the page may
// point at a third-party origin, so the beacon cannot quietly return.
func TestUIPageShipsNoThirdPartyAnalytics(t *testing.T) {
	h := newTestServer(t, "/")
	rec := doJSON(t, h, "GET", "/", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("UI page: %d", rec.Code)
	}
	page := rec.Body.String()

	// The scripts the page loads are checked too, not only the page.
	ui := servedUI(t, h, "/", "")
	for _, banned := range []string{"googletagmanager.com", "google-analytics.com", "gtag("} {
		if strings.Contains(ui, banned) {
			t.Errorf("UI page references %q — client-side tracking is not allowed", banned)
		}
	}

	// Every <script> in the page must be inline or load a relative URL;
	// an absolute src would be a third-party (or origin-hardcoded) load.
	for i := 0; ; {
		j := strings.Index(page[i:], "<script")
		if j < 0 {
			break
		}
		tag := page[i+j:]
		if end := strings.Index(tag, ">"); end >= 0 {
			tag = tag[:end]
		}
		if src := attrValue(tag, "src"); src != "" && (strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") || strings.HasPrefix(src, "//")) {
			t.Errorf("UI page has <script> with external src %q — scripts must be inline or relative", src)
		}
		i += j + len("<script")
	}
}

// attrValue returns the value of attribute name in an HTML open tag
// ("" when absent), handling double- and single-quoted values.
func attrValue(tag, name string) string {
	for _, q := range []string{`"`, `'`} {
		prefix := " " + name + "=" + q
		if i := strings.Index(tag, prefix); i >= 0 {
			rest := tag[i+len(prefix):]
			if end := strings.Index(rest, q); end >= 0 {
				return rest[:end]
			}
		}
	}
	return ""
}
