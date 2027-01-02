package forge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hivecommons/dibs/pkg/ghrate"
)

// MaxIssueURLLen is GitHub's budget for a prefilled new-issue URL. Browsers
// and GitHub tolerate roughly 8k characters; stay safely under it.
const MaxIssueURLLen = 7500

// githubRequestTimeout bounds one GitHub API read.
const githubRequestTimeout = 15 * time.Second

// maxGitHubResponse bounds GitHub responses we parse.
const maxGitHubResponse = 1 << 20

// repoIDPattern approximates GitHub's "org/name" shape: owners are
// alphanumeric with hyphens (max 39 chars); repo names add dots and
// underscores (max 100 chars). GitHub keeps bare org/name repo IDs (D1).
var repoIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)

// GitHub is the Forge for github.com. The zero value is ready to use: it
// reads anonymously from https://api.github.com (public repos, GitHub's
// anonymous rate limit). Token, BaseURL and Client exist for configured
// production clients and tests.
type GitHub struct {
	// Token is sent as a bearer when set; anonymous reads work without it.
	Token string
	// BaseURL overrides the API base (tests); default https://api.github.com.
	BaseURL string
	// Client is the HTTP client; nil means a client with a 15s timeout.
	Client *http.Client
	// Limits, when set, records rate-limit back-offs for this forge's host
	// so a limited read backs off instead of hammering (ghrate.Keyed: a
	// limit on one forge never pauses another, D2).
	Limits *ghrate.Keyed
}

// Host implements Forge.
func (g *GitHub) Host() string { return "github.com" }

// ValidateRepoID implements Forge: GitHub repo IDs are bare "org/name".
// Dots are legal in repo names but "." and ".." are not — they are path
// segments the API path must never receive (D3).
func (g *GitHub) ValidateRepoID(repoID string) error {
	if _, repo, ok := strings.Cut(repoID, "/"); ok && (repo == "." || repo == "..") {
		return fmt.Errorf("forge: %q is not a GitHub repo — use the org/repo format", repoID)
	}
	if repoIDPattern.MatchString(repoID) {
		return nil
	}
	return fmt.Errorf("forge: %q is not a GitHub repo — use the org/repo format", repoID)
}

// NewIssueURL implements Forge: the prefilled new-issue form on
// github.com, with title, body and labels as query parameters.
func (g *GitHub) NewIssueURL(repoID, title, body string, labels []string) (string, int) {
	q := url.Values{}
	q.Set("title", title)
	q.Set("body", body)
	q["labels"] = labels
	return "https://github.com/" + repoID + "/issues/new?" + q.Encode(), MaxIssueURLLen
}

// ParseIssueURL implements Forge: https://github.com/{org}/{repo}/issues/{N}
// (a www. host is accepted), the shape an ideator pastes back to confirm
// they filed the issue.
func (g *GitHub) ParseIssueURL(raw string) (string, int, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", 0, fmt.Errorf("forge: not a valid URL: %w", err)
	}
	if u.Scheme != "https" {
		return "", 0, errors.New("forge: issue URL must use https")
	}
	if host := strings.ToLower(u.Hostname()); host != "github.com" && host != "www.github.com" {
		return "", 0, errors.New("forge: issue URL must be on github.com")
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 4 || parts[2] != "issues" {
		return "", 0, errors.New("forge: expected an URL like https://github.com/org/repo/issues/<number>")
	}
	n, err := parseIssueNumber(parts[3])
	if err != nil {
		return "", 0, err
	}
	return parts[0] + "/" + parts[1], n, nil
}

// parseIssueNumber accepts only the canonical spelling of a positive issue
// number: plain digits, no sign and no leading zeros. strconv.Atoi alone
// would also accept "+5" and "05", letting one issue wear several URLs.
func parseIssueNumber(seg string) (int, error) {
	n, err := strconv.Atoi(seg)
	if err != nil || n <= 0 || seg != strconv.Itoa(n) {
		return 0, fmt.Errorf("forge: %q is not an issue number", seg)
	}
	return n, nil
}

// ParseRepoURL implements Forge: any github.com URL whose path names at
// least an owner and a repo (extra path segments are ignored, a .git
// suffix is stripped) — the shape the CNCF landscape carries.
func (g *GitHub) ParseRepoURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Host, "github.com") {
		return "", false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", false
	}
	repo := strings.TrimSuffix(parts[1], ".git")
	return parts[0] + "/" + repo, true
}

// RepoURL implements Forge.
func (g *GitHub) RepoURL(repoID string) string { return "https://github.com/" + repoID }

// apiBase is the REST API base URL.
func (g *GitHub) apiBase() string {
	if g.BaseURL != "" {
		return g.BaseURL
	}
	return "https://api.github.com"
}

// GetIssue implements Forge: an anonymous (or tokened) read of the issue
// endpoint. While a previously observed rate limit for this forge's host
// is in effect it backs off instead of hammering.
func (g *GitHub) GetIssue(ctx context.Context, repoID string, number int) (*FiledIssue, error) {
	if g.Limits != nil && g.Limits.For(g.Host()).Wait() {
		return nil, fmt.Errorf("forge: %s is rate-limited; retry later", g.Host())
	}
	var got struct {
		User struct {
			Login string `json:"login"`
		} `json:"user"`
		CreatedAt   time.Time       `json:"created_at"`
		PullRequest *map[string]any `json:"pull_request,omitempty"`
		Body        string          `json:"body"`
	}
	status, err := g.get(ctx, "/repos/"+repoID+"/issues/"+strconv.Itoa(number), &got)
	if err != nil {
		return nil, err
	}
	switch status {
	case http.StatusOK:
		return &FiledIssue{Author: got.User.Login, CreatedAt: got.CreatedAt, PullRequest: got.PullRequest != nil, Body: got.Body}, nil
	case http.StatusNotFound, http.StatusGone:
		return nil, ErrIssueNotFound
	default:
		return nil, fmt.Errorf("forge: fetching issue %s#%d: status %d", repoID, number, status)
	}
}

// maxRepoFileLen bounds a repo file ReadRepoFile returns: the D4 ownership
// proof is a one-line file, so anything larger is not a proof.
const maxRepoFileLen = 64 << 10

// ReadRepoFile implements Forge: the contents API, which resolves the
// default branch by itself. While a previously observed rate limit for
// this forge's host is in effect it backs off instead of hammering. The
// file comes back base64-encoded; a 404/410 is ErrRepoFileNotFound (a
// missing file on a public repo and any file on a private one look the
// same, so only public repos can carry a proof).
func (g *GitHub) ReadRepoFile(ctx context.Context, repoID, path string) ([]byte, error) {
	if g.Limits != nil && g.Limits.For(g.Host()).Wait() {
		return nil, fmt.Errorf("forge: %s is rate-limited; retry later", g.Host())
	}
	var payload struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	status, err := g.get(ctx, "/repos/"+repoID+"/contents/"+path, &payload)
	if err != nil {
		return nil, err
	}
	switch status {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusGone:
		return nil, ErrRepoFileNotFound
	default:
		return nil, fmt.Errorf("forge: fetching %s from %s: status %d", path, repoID, status)
	}
	if payload.Encoding != "" && payload.Encoding != "base64" {
		return nil, fmt.Errorf("forge: %s on %s has unexpected encoding %q", path, repoID, payload.Encoding)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(payload.Content), ""))
	if err != nil {
		return nil, fmt.Errorf("forge: decoding %s from %s: %w", path, repoID, err)
	}
	if len(raw) > maxRepoFileLen {
		return nil, fmt.Errorf("forge: %s on %s is larger than %d bytes", path, repoID, maxRepoFileLen)
	}
	return raw, nil
}

// get performs one GET against the API base, observes a rate-limited
// response into Limits, and decodes a 2xx body into out.
func (g *GitHub) get(ctx context.Context, path string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.apiBase()+path, nil)
	if err != nil {
		return 0, fmt.Errorf("forge: building request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if g.Token != "" {
		req.Header.Set("Authorization", "Bearer "+g.Token)
	}
	client := g.Client
	if client == nil {
		client = &http.Client{Timeout: githubRequestTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("forge: github unreachable: %w", err)
	}
	defer resp.Body.Close()
	if g.Limits != nil {
		g.Limits.For(g.Host()).Observe(resp)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxGitHubResponse))
	if err != nil {
		return resp.StatusCode, fmt.Errorf("forge: reading github response: %w", err)
	}
	if resp.StatusCode < 300 && out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, fmt.Errorf("forge: decoding github response: %w", err)
		}
	}
	return resp.StatusCode, nil
}
