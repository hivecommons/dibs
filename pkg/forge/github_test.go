package forge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hivecommons/dibs/pkg/ghrate"
)

// TestGitHubValidateRepoID pins GitHub's bare org/name shape rule.
func TestGitHubValidateRepoID(t *testing.T) {
	g := &GitHub{}
	for _, id := range []string{"kubernetes/kubernetes", "a/b", "my-org/my.repo_name", "Org-1/Repo-2"} {
		if err := g.ValidateRepoID(id); err != nil {
			t.Errorf("ValidateRepoID(%q) = %v, want nil", id, err)
		}
	}
	for _, id := range []string{
		"", "norepo", "org/", "/repo", "org/repo/extra", "-org/repo",
		"org/re po", "https://github.com/org/repo", "org//repo",
		// "." and ".." are path segments, not repo names (D3): an API
		// path must never be built from them.
		"org/.", "org/..",
		// Host-qualified github.com IDs are not GitHub's bare shape (D1).
		"github.com/org/repo",
	} {
		if err := g.ValidateRepoID(id); err == nil {
			t.Errorf("ValidateRepoID(%q) = nil, want error", id)
		}
	}
}

// TestGitHubNewIssueURL pins the prefilled form URL: repo path, query
// round-trip, the forge's URL-length limit, and no labels parameter when
// none are asked for.
func TestGitHubNewIssueURL(t *testing.T) {
	g := &GitHub{}
	got, limit := g.NewIssueURL("org/repo", "T & B", "line\n", []string{"ideated"})
	if limit != MaxIssueURLLen {
		t.Fatalf("limit = %d, want MaxIssueURLLen", limit)
	}
	if !strings.HasPrefix(got, "https://github.com/org/repo/issues/new?") {
		t.Fatalf("url prefix: %q", got)
	}
	u, err := url.Parse(got)
	if err != nil {
		t.Fatalf("parsing built url: %v", err)
	}
	q := u.Query()
	if q.Get("title") != "T & B" || q.Get("body") != "line\n" || q.Get("labels") != "ideated" {
		t.Fatalf("query round-trip: %q", got)
	}
	noLabels, _ := g.NewIssueURL("org/repo", "t", "b", nil)
	if u, err := url.Parse(noLabels); err != nil || u.Query().Has("labels") {
		t.Fatalf("empty labels must not add a labels parameter: %q (%v)", noLabels, err)
	}
}

// TestGitHubParseIssueURL pins the issue-URL shape an ideator pastes back:
// https, github.com (www accepted), four path segments with "issues" third,
// and a canonical positive number.
func TestGitHubParseIssueURL(t *testing.T) {
	g := &GitHub{}
	for _, tc := range []struct {
		raw    string
		repoID string
		number int
	}{
		{"https://github.com/org/repo/issues/42", "org/repo", 42},
		{"  https://www.github.com/Org/Repo/issues/7 ", "Org/Repo", 7},
	} {
		repoID, n, err := g.ParseIssueURL(tc.raw)
		if err != nil || repoID != tc.repoID || n != tc.number {
			t.Errorf("ParseIssueURL(%q) = %q, %d, %v; want %q, %d", tc.raw, repoID, n, err, tc.repoID, tc.number)
		}
	}
	for _, bad := range []string{
		"",
		"://nope",
		"http://github.com/org/repo/issues/1",
		"https://gitlab.com/org/repo/issues/1",
		"https://github.com/org/repo",
		"https://github.com/org/repo/pull/1",
		"https://github.com/org/repo/issues",
		"https://github.com/org/repo/issues/new",
		"https://github.com/org/repo/issues/x",
		"https://github.com/org/repo/issues/0",
		"https://github.com/org/repo/issues/+5",
		"https://github.com/org/repo/issues/05",
		"https://github.com/org/repo/issues/42/extra",
	} {
		if repoID, n, err := g.ParseIssueURL(bad); err == nil {
			t.Errorf("ParseIssueURL(%q) = %q, %d, want error", bad, repoID, n)
		}
	}
}

// TestGitHubGetIssue pins the anonymous read: fields decoded, no token sent
// by default, the bearer sent when configured, 404/410 mapped to
// ErrIssueNotFound, other statuses to an error naming the status, and
// transport failures reported as errors.
func TestGitHubGetIssue(t *testing.T) {
	var gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		switch r.URL.Path {
		case "/repos/org/repo/issues/1":
			_, _ = w.Write([]byte(`{"user":{"login":"octocat"},"created_at":"2026-09-01T12:00:00Z","body":"hello <!-- dibs-idea: abc -->"}`))
		case "/repos/org/repo/issues/2":
			_, _ = w.Write([]byte(`{"user":{"login":"octocat"},"created_at":"2026-09-01T12:00:00Z","pull_request":{"url":"x"}}`))
		case "/repos/org/repo/issues/3":
			w.WriteHeader(http.StatusGone)
		case "/repos/org/repo/issues/4":
			w.WriteHeader(http.StatusForbidden)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	ctx := context.Background()

	c := &GitHub{BaseURL: srv.URL}
	is, err := c.GetIssue(ctx, "org/repo", 1)
	if err != nil || is.Author != "octocat" || is.PullRequest || !is.CreatedAt.Equal(time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)) || !strings.Contains(is.Body, "dibs-idea") || is.MarkerOnly {
		t.Fatalf("issue 1: %+v, %v", is, err)
	}
	if gotAuth != "" || gotPath != "/repos/org/repo/issues/1" {
		t.Fatalf("anonymous lookup sent auth=%q path=%q", gotAuth, gotPath)
	}
	if is, err := c.GetIssue(ctx, "org/repo", 2); err != nil || !is.PullRequest {
		t.Fatalf("issue 2 should be a pull request: %+v, %v", is, err)
	}
	for _, n := range []int{3, 99} {
		if _, err := c.GetIssue(ctx, "org/repo", n); !errors.Is(err, ErrIssueNotFound) {
			t.Errorf("issue %d: err=%v, want ErrIssueNotFound", n, err)
		}
	}
	if _, err := c.GetIssue(ctx, "org/repo", 4); err == nil || errors.Is(err, ErrIssueNotFound) || !strings.Contains(err.Error(), "status 403") {
		t.Errorf("issue 4: err=%v, want status error", err)
	}

	withToken := &GitHub{BaseURL: srv.URL, Token: "tok"}
	if _, err := withToken.GetIssue(ctx, "org/repo", 1); err != nil {
		t.Fatalf("with token: %v", err)
	}
	if gotAuth != "Bearer tok" {
		t.Fatalf("token lookup sent auth=%q", gotAuth)
	}

	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	if _, err := (&GitHub{BaseURL: closed.URL}).GetIssue(ctx, "org/repo", 1); err == nil || errors.Is(err, ErrIssueNotFound) {
		t.Errorf("unreachable: err=%v, want transport error", err)
	}
}

// TestGitHubGetIssueRateLimit pins the per-host back-off: a limited
// response is observed for the forge's host, further reads return an error
// without a request, and reads resume once the reset passes. A limiter for
// another host is untouched.
func TestGitHubGetIssueRateLimit(t *testing.T) {
	var reqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reqs.Add(1)
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	var limits ghrate.Keyed
	l := limits.For("github.com")
	base := time.Unix(1_700_000_000, 0)
	l.Now = func() time.Time { return base }
	g := &GitHub{BaseURL: srv.URL, Limits: &limits}
	ctx := context.Background()

	if _, err := g.GetIssue(ctx, "org/repo", 1); err == nil || errors.Is(err, ErrIssueNotFound) {
		t.Fatalf("limited response: err=%v, want status error", err)
	}
	if got := reqs.Load(); got != 1 {
		t.Fatalf("requests = %d, want 1", got)
	}
	// The observed limit backs off: no request, a clear error.
	if _, err := g.GetIssue(ctx, "org/repo", 2); err == nil || !strings.Contains(err.Error(), "rate-limited") {
		t.Fatalf("backed-off read: err=%v, want rate-limited error", err)
	}
	if got := reqs.Load(); got != 1 {
		t.Fatalf("requests during back-off = %d, want 1", got)
	}
	// A limit on one forge's host never pauses another host's reads.
	if limits.For("codeberg.org").Wait() {
		t.Fatal("a github.com limit must not pause another host")
	}
	// Once the retry-after passes, reads resume (and observe the next
	// limited response).
	l.Now = func() time.Time { return base.Add(61 * time.Second) }
	if _, err := g.GetIssue(ctx, "org/repo", 1); err == nil || !strings.Contains(err.Error(), "status 429") {
		t.Fatalf("read after reset: err=%v, want the fresh 429", err)
	}
	if got := reqs.Load(); got != 2 {
		t.Fatalf("requests after reset = %d, want 2", got)
	}
}

// TestGitHubGetIssueTruncatedBody pins the read-failure arm: a body shorter
// than its Content-Length is a transport error, never ErrIssueNotFound, so a
// cut-off response cannot be mistaken for a missing issue.
func TestGitHubGetIssueTruncatedBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Promise more bytes than we send: the client's read sees an
		// unexpected EOF once the server closes the connection.
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{"))
	}))
	defer srv.Close()

	g := &GitHub{BaseURL: srv.URL}
	_, err := g.GetIssue(context.Background(), "org/repo", 1)
	if err == nil || !strings.Contains(err.Error(), "reading github response") {
		t.Fatalf("truncated body: err=%v, want reading github response error", err)
	}
	if errors.Is(err, ErrIssueNotFound) {
		t.Fatalf("truncated body: err=%v, must not be ErrIssueNotFound", err)
	}
}

// TestGitHubReadRepoFileRateLimit mirrors the GetIssue back-off for file
// reads: a limited response is observed, and the next read returns a
// rate-limited error without another request.
func TestGitHubReadRepoFileRateLimit(t *testing.T) {
	var reqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reqs.Add(1)
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	var limits ghrate.Keyed
	l := limits.For("github.com")
	base := time.Unix(1_700_000_000, 0)
	l.Now = func() time.Time { return base }
	g := &GitHub{BaseURL: srv.URL, Limits: &limits}
	ctx := context.Background()

	if _, err := g.ReadRepoFile(ctx, "org/repo", "README.md"); err == nil {
		t.Fatal("limited response: err=nil, want status error")
	}
	if got := reqs.Load(); got != 1 {
		t.Fatalf("requests = %d, want 1", got)
	}
	if _, err := g.ReadRepoFile(ctx, "org/repo", "README.md"); err == nil || !strings.Contains(err.Error(), "rate-limited") {
		t.Fatalf("backed-off read: err=%v, want rate-limited error", err)
	}
	if got := reqs.Load(); got != 1 {
		t.Fatalf("requests during back-off = %d, want 1", got)
	}
}

// TestGitHubGetIssueBuildError covers an API base that cannot form a
// request at all.
func TestGitHubGetIssueBuildError(t *testing.T) {
	g := &GitHub{BaseURL: "://bad"}
	if _, err := g.GetIssue(context.Background(), "org/repo", 1); err == nil || !strings.Contains(err.Error(), "building request") {
		t.Fatalf("err=%v, want building request error", err)
	}
}

// TestGitHubAPIBase pins the REST API base: the public default when
// BaseURL is unset, and the configured override the tests rely on.
func TestGitHubAPIBase(t *testing.T) {
	if got := (&GitHub{}).apiBase(); got != "https://api.github.com" {
		t.Errorf("apiBase() = %q, want https://api.github.com", got)
	}
	if got := (&GitHub{BaseURL: "http://api.test"}).apiBase(); got != "http://api.test" {
		t.Errorf("apiBase() with BaseURL set = %q, want the override", got)
	}
}

// TestGitHubRepoURL pins the web URL construction.
func TestGitHubRepoURL(t *testing.T) {
	if got := (&GitHub{}).RepoURL("org/repo"); got != "https://github.com/org/repo" {
		t.Fatalf("RepoURL = %q", got)
	}
}

// TestGitHubReadRepoFile pins the D4 proof read: the contents-API path and
// headers, base64 decoding (newlines inside the payload included), the
// 404/410 mapping to ErrRepoFileNotFound, and the arms that must not be
// mistaken for a missing proof.
func TestGitHubReadRepoFile(t *testing.T) {
	var gotAuth, gotPath, gotAccept string
	oversized := strings.Repeat("a", maxRepoFileLen+1)
	// filePayload is a contents-API entry: base64 content by default, so
	// JSON encoding escapes the newlines GitHub wraps long payloads with.
	filePayload := func(t *testing.T, content, encoding string) map[string]any {
		t.Helper()
		if encoding == "" {
			encoding = "base64"
			content = base64.StdEncoding.EncodeToString([]byte(content))
		}
		return map[string]any{"content": content, "encoding": encoding}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath, gotAccept = r.Header.Get("Authorization"), r.URL.Path, r.Header.Get("Accept")
		switch r.URL.Path {
		case "/repos/org/repo/contents/.dibs.yml":
			_ = json.NewEncoder(w).Encode(filePayload(t, "owner: bob\n", ""))
		case "/repos/org/repo/contents/wrapped":
			// GitHub wraps long base64 payloads across lines.
			wrapped := strings.ReplaceAll(base64.StdEncoding.EncodeToString([]byte("owner: bob\n")), "A", "A\n")
			_ = json.NewEncoder(w).Encode(map[string]any{"content": wrapped, "encoding": "base64"})
		case "/repos/org/repo/contents/raw":
			_ = json.NewEncoder(w).Encode(filePayload(t, "owner: bob\n", "none"))
		case "/repos/org/repo/contents/bad":
			_ = json.NewEncoder(w).Encode(filePayload(t, "!!not base64!!", "base64"))
		case "/repos/org/repo/contents/huge":
			_ = json.NewEncoder(w).Encode(filePayload(t, oversized, ""))
		case "/repos/org/repo/contents/gone":
			w.WriteHeader(http.StatusGone)
		case "/repos/org/repo/contents/nope":
			w.WriteHeader(http.StatusNotFound)
		case "/repos/org/repo/contents/limited":
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	ctx := context.Background()

	c := &GitHub{BaseURL: srv.URL}
	got, err := c.ReadRepoFile(ctx, "org/repo", ".dibs.yml")
	if err != nil || string(got) != "owner: bob\n" {
		t.Fatalf("read .dibs.yml = %q, %v", got, err)
	}
	if gotAuth != "" || gotPath != "/repos/org/repo/contents/.dibs.yml" || gotAccept != "application/vnd.github+json" {
		t.Fatalf("anonymous read sent auth=%q path=%q accept=%q", gotAuth, gotPath, gotAccept)
	}
	if got, err := c.ReadRepoFile(ctx, "org/repo", "wrapped"); err != nil || string(got) != "owner: bob\n" {
		t.Fatalf("wrapped base64 = %q, %v", got, err)
	}
	for _, tc := range []struct {
		path string
		want error
	}{
		{"nope", ErrRepoFileNotFound},
		{"gone", ErrRepoFileNotFound},
	} {
		if _, err := c.ReadRepoFile(ctx, "org/repo", tc.path); !errors.Is(err, tc.want) {
			t.Errorf("%s: err=%v, want %v", tc.path, err, tc.want)
		}
	}
	for _, path := range []string{"limited", "boom"} {
		if _, err := c.ReadRepoFile(ctx, "org/repo", path); err == nil || errors.Is(err, ErrRepoFileNotFound) {
			t.Errorf("%s: err=%v, want a status error", path, err)
		}
	}
	for _, path := range []string{"raw", "bad", "huge"} {
		if _, err := c.ReadRepoFile(ctx, "org/repo", path); err == nil || errors.Is(err, ErrRepoFileNotFound) {
			t.Errorf("%s: err=%v, want a decoding error", path, err)
		}
	}

	withToken := &GitHub{BaseURL: srv.URL, Token: "tok"}
	if _, err := withToken.ReadRepoFile(ctx, "org/repo", ".dibs.yml"); err != nil {
		t.Fatalf("with token: %v", err)
	}
	if gotAuth != "Bearer tok" {
		t.Fatalf("token read sent auth=%q", gotAuth)
	}

	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	if _, err := (&GitHub{BaseURL: closed.URL}).ReadRepoFile(ctx, "org/repo", ".dibs.yml"); err == nil || errors.Is(err, ErrRepoFileNotFound) {
		t.Errorf("unreachable: err=%v, want transport error", err)
	}
}
