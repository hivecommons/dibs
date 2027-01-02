// Package forge is the per-host forge layer: the single place that knows
// how a repo ID is shaped on each forge, how its issue and repo URLs are
// built and parsed, and how its issues are read (decisions D1–D3 in
// docs/forge-and-repo-coverage.md, issue #927).
//
// Settlement, catalog and UI code never build or parse a forge URL
// themselves and never split a repo ID on "/": they resolve the forge that
// owns the ID or URL and call it. GitHub keeps bare "org/name" repo IDs, so
// no stored data changes; every other forge uses "{host}/{path}" (D1).
//
// Exactly one forge ships today, GitHub. A second one is added only when a
// real receiving project asks (D3): resolution rejects every host-bearing
// input whose host is not a known forge, so no user input can make Dibs
// fetch from an arbitrary host, and multi-segment repo IDs pass per-segment
// validation before any API path is built from them. Self-hosted instances
// of a self-hostable forge would join through an operator allow-list
// resolved here — never through user input.
package forge

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// FiledIssue is what settlement needs to know about the issue an ideator
// says they filed: who opened it, when, and whether it is really an issue.
type FiledIssue struct {
	// Author is the login that opened the issue on the filing forge.
	Author    string
	CreatedAt time.Time
	// PullRequest is true when the number resolves to a pull request; the
	// issues endpoint returns those too.
	PullRequest bool
	// Body is the issue text, checked for the IdeaMarker the launch footer
	// carries when no comparable login is available.
	Body string
	// MarkerOnly reports that attribution for this issue rests on the
	// IdeaMarker alone: the filing forge exposes no author login comparable
	// to the ideator's GitHub identity (every forge other than GitHub, D2).
	// The zero value (false) compares the login, which is GitHub's rule.
	MarkerOnly bool
}

// ErrIssueNotFound means the forge has no such issue on that repo (404/410).
var ErrIssueNotFound = errors.New("forge: issue not found")

// ErrRepoFileNotFound means the forge has no such file on that repo's
// default branch (404/410) — or the repo is not public, which the contents
// APIs answer the same way.
var ErrRepoFileNotFound = errors.New("forge: repo file not found")

// Forge is the per-host surface settlement and registration need (D2, and
// D4's proof read). Every host-specific rule — repo ID shape, URL building
// and parsing, the anonymous issue and repo-file reads — lives behind it.
// Callers resolve a forge with Resolve, ForURL or ForHost and never inspect
// the host themselves.
type Forge interface {
	// Host is the forge's canonical public host (github.com).
	Host() string
	// ValidateRepoID applies the forge's own shape rules to a repo ID.
	ValidateRepoID(repoID string) error
	// NewIssueURL builds the prefilled new-issue URL for repoID; the second
	// return is that forge's URL-length limit, for truncation.
	NewIssueURL(repoID, title, body string, labels []string) (issueURL string, urlLimit int)
	// ParseIssueURL returns the repo ID and issue number a raw URL names,
	// rejecting anything that is not an issue URL on this forge's host.
	ParseIssueURL(raw string) (repoID string, number int, err error)
	// ParseRepoURL returns the repo ID a raw repo URL names, if it is a repo
	// URL on this forge's host.
	ParseRepoURL(raw string) (repoID string, ok bool)
	// GetIssue reads an issue's attribution facts through an anonymous
	// public read (a token is sent when the client has one).
	GetIssue(ctx context.Context, repoID string, number int) (*FiledIssue, error)
	// ReadRepoFile reads a file from the repo's default branch through an
	// anonymous public read (a token is sent when the client has one). It
	// is how the D4 ownership proof is read; the repo ID must already have
	// passed this forge's ValidateRepoID.
	ReadRepoFile(ctx context.Context, repoID, path string) ([]byte, error)
	// RepoURL is the forge's web URL for a repo ID (UI, catalog, credit wall).
	RepoURL(repoID string) string
}

// github is the stateless GitHub forge Resolve and ForHost hand out. Reads
// through a configured transport construct their own GitHub value.
var github = &GitHub{}

// knownForges maps every public forge host Dibs understands to its forge.
// A second forge is added here, and only when a real receiving project on
// it asks (D3).
var knownForges = map[string]Forge{
	"github.com": github,
}

// ForHost returns the forge for host (case-insensitive; a www. prefix is
// ignored). An unknown host is an error, not a nil Forge: this is the D3
// host check, and it is what keeps no user input from making Dibs read
// from an arbitrary host.
func ForHost(host string) (Forge, error) {
	h := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(host)), "www.")
	if f, ok := knownForges[h]; ok {
		return f, nil
	}
	return nil, fmt.Errorf("forge: %q is not a forge Dibs supports", host)
}

// Resolve returns the forge that owns repoID (D1): a repo ID whose first
// segment has no dot is a bare GitHub "org/name" — GitHub owner names
// cannot contain dots, so the rule is unambiguous — and any other ID starts
// with its forge host and carries a path that may have more than two
// segments. The path passes per-segment validation before any API path is
// built from it, so a repo ID cannot smuggle "..", "?" or "#" past
// resolution (D3).
func Resolve(repoID string) (Forge, error) {
	first, rest, _ := strings.Cut(repoID, "/")
	if first == "" || rest == "" {
		return nil, fmt.Errorf("forge: %q is not a repo ID", repoID)
	}
	if !strings.Contains(first, ".") {
		return github, nil
	}
	if err := validRepoPath(rest); err != nil {
		return nil, err
	}
	return ForHost(first)
}

// validRepoPath rejects path segments that are empty or that could smuggle
// traversal, query or fragment markers into the API path GetIssue builds
// from the repo ID.
func validRepoPath(path string) error {
	for _, seg := range strings.Split(path, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "?#%") {
			return fmt.Errorf("forge: %q is not a valid repo path", path)
		}
	}
	return nil
}

// ForURL returns the forge that owns raw's host, enforcing the D3 host
// check for every host-bearing URL input: the scheme must be https and the
// host a known forge.
func ForURL(raw string) (Forge, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("forge: not a valid URL: %w", err)
	}
	if u.Scheme != "https" {
		return nil, errors.New("forge: URL must use https")
	}
	return ForHost(u.Hostname())
}

// ParseRepoURL returns the repo ID a raw repo URL names, resolving the
// forge from the URL's host. ok is false for a non-URL, an unknown forge
// host, or a path too short to name a repo.
func ParseRepoURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	f, err := ForHost(u.Hostname())
	if err != nil {
		return "", false
	}
	return f.ParseRepoURL(raw)
}

// RepoURL returns the web URL for repoID on its forge. An ID that resolves
// to no forge keeps today's behaviour — the GitHub URL built from the raw
// string — because every repo ID Dibs stores was validated first; the
// fallback only covers callers handing over an unchecked string.
func RepoURL(repoID string) string {
	f, err := Resolve(repoID)
	if err != nil {
		f = github
	}
	return f.RepoURL(repoID)
}

// RepoName returns a repo ID's last path segment — the project's own name
// (the "repo" of org/repo). Repo IDs are the forge layer's data shape (D1:
// a forge-qualified ID's path may have any number of segments), so the one
// place allowed to pick a segment out of an ID lives here; nothing outside
// the forge layer splits a repo ID on "/".
func RepoName(repoID string) string {
	if i := strings.LastIndexByte(repoID, '/'); i >= 0 {
		return repoID[i+1:]
	}
	return repoID
}
