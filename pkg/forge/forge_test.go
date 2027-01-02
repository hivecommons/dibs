package forge

import (
	"testing"
)

// TestResolve pins the D1 repo-ID rule: a first segment without a dot is a
// bare GitHub org/name; any other ID names a forge host and must pass
// per-segment path validation (D3) and resolve to a known forge.
func TestResolve(t *testing.T) {
	f, err := Resolve("org/repo")
	if err != nil || f.Host() != "github.com" {
		t.Fatalf("Resolve(org/repo) = %v, %v; want github.com", f, err)
	}
	// A host-qualified github.com ID resolves to the GitHub forge too; its
	// bare shape rule still applies (ValidateRepoID rejects it).
	if f, err = Resolve("github.com/org/repo"); err != nil || f.Host() != "github.com" {
		t.Fatalf("Resolve(github.com/org/repo) = %v, %v; want github.com", f, err)
	}
	for _, bad := range []string{
		"",       // nothing
		"norepo", // no slash
		"org/",   // empty path
		"/repo",  // empty owner
		// Unknown forge hosts (D3): nothing outside github.com is known.
		"gitlab.com/org/repo",
		"gitlab.com/group/sub/project",
		"codeberg.org/org/repo",
		"example.com/a/b",
		// Per-segment validation before any API path is built (D3).
		"gitlab.com/a//b",
		"gitlab.com/a/./b",
		"gitlab.com/a/../b",
		"gitlab.com/a/b?c",
		"gitlab.com/a/b#c",
		"gitlab.com/a/b%c",
	} {
		if f, err := Resolve(bad); err == nil {
			t.Errorf("Resolve(%q) = %v, want error", bad, f)
		}
	}
}

// TestForHost pins the D3 host check: github.com (any spelling) is the only
// known forge host, and an unknown host is an error, never a nil Forge.
func TestForHost(t *testing.T) {
	for _, h := range []string{"github.com", "GitHub.com", " www.github.com ", "WWW.GITHUB.COM"} {
		f, err := ForHost(h)
		if err != nil || f.Host() != "github.com" {
			t.Errorf("ForHost(%q) = %v, %v; want github.com", h, f, err)
		}
	}
	for _, h := range []string{"", "gitlab.com", "example.com", "api.github.com", "raw.githubusercontent.com"} {
		if f, err := ForHost(h); err == nil {
			t.Errorf("ForHost(%q) = %v, want error", h, f)
		}
	}
}

// TestForURL pins URL-input resolution: https and a known forge host, the
// check every pasted URL goes through before anything is read from it.
func TestForURL(t *testing.T) {
	f, err := ForURL("https://github.com/org/repo/issues/1")
	if err != nil || f.Host() != "github.com" {
		t.Fatalf("ForURL(github issue) = %v, %v; want github.com", f, err)
	}
	if f, err = ForURL("  https://www.github.com/org/repo  "); err != nil || f.Host() != "github.com" {
		t.Fatalf("ForURL(www, trimmed) = %v, %v; want github.com", f, err)
	}
	for _, bad := range []string{
		"",                                    // parses, but no scheme or host
		"://nope",                             // unparseable
		"http://github.com/org/repo/issues/1", // not https
		"ftp://github.com/x",                  // not https
		"https://gitlab.com/org/repo/issues/1",
		"https://evil.com/https://github.com/org/repo/issues/1",
	} {
		if f, err := ForURL(bad); err == nil {
			t.Errorf("ForURL(%q) = %v, want error", bad, f)
		}
	}
}

// TestParseRepoURL pins the repo-URL extraction the CNCF catalog uses: the
// forge comes from the URL's host, the path needs owner and repo, a .git
// suffix is stripped and extra segments are ignored. The scheme is not
// checked, matching the landscape's loose URLs.
func TestParseRepoURL(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"https://github.com/istio/istio", "istio/istio"},
		{"https://github.com/vitessio/vitess.git", "vitessio/vitess"},
		{"https://github.com/org/repo/tree/main", "org/repo"},
		{"https://GITHUB.com/org/repo", "org/repo"},
		{"http://github.com/org/repo", "org/repo"},
		{"  https://github.com/org/repo  ", "org/repo"},
	} {
		if got, ok := ParseRepoURL(tc.raw); !ok || got != tc.want {
			t.Errorf("ParseRepoURL(%q) = %q, %v; want %q, true", tc.raw, got, ok, tc.want)
		}
	}
	for _, bad := range []string{
		"",
		"not a url at all ://",
		"https://example.com/not/github",
		"https://gitlab.com/org/repo",
		"https://github.com/onlyone",
		"https://github.com//repo",
	} {
		if got, ok := ParseRepoURL(bad); ok {
			t.Errorf("ParseRepoURL(%q) = %q, want not-ok", bad, got)
		}
	}
}

// TestRepoURL pins the web-URL construction: a resolvable ID gets its
// forge's URL, and an unchecked string keeps today's GitHub URL rather
// than an empty one.
func TestRepoURL(t *testing.T) {
	if got := RepoURL("org/repo"); got != "https://github.com/org/repo" {
		t.Fatalf("RepoURL(org/repo) = %q", got)
	}
	if got := RepoURL("weird"); got != "https://github.com/weird" {
		t.Fatalf("RepoURL(unresolvable) = %q, want the GitHub fallback", got)
	}
}

// TestRepoName pins the one allowed repo-ID split: the last path segment is
// the project's own name, whatever the segment count.
func TestRepoName(t *testing.T) {
	for _, tc := range []struct{ repoID, want string }{
		{"org/repo", "repo"},
		{"gitlab.com/group/sub/project", "project"},
		{"norepo", "norepo"},
		{"", ""},
	} {
		if got := RepoName(tc.repoID); got != tc.want {
			t.Errorf("RepoName(%q) = %q, want %q", tc.repoID, got, tc.want)
		}
	}
}
