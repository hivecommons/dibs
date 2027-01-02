package registry

// The .dibs.yml ownership proof (#928, decision D4): a user registering a
// repo they maintain commits a small file on its default branch naming
// their Dibs identity, and Dibs reads it anonymously — once at registration
// and again on every re-check. The first version is GitHub-only: the read
// goes to a fixed api.github.com host, and the repo ID is shape-checked
// before any URL is built, so no user input ever selects the fetch host.
// When the forge abstraction (#927) lands, this read moves behind it.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/hivecommons/dibs/pkg/ghrate"
)

// ProofFile is the path of the ownership proof on the default branch.
const ProofFile = ".dibs.yml"

// maxProofBody bounds the proof file we are willing to parse.
const maxProofBody = 64 << 10

// ErrProofMissing means the repo has no .dibs.yml on its default branch.
// GitHub answers 404 for a missing file on a public repo and for any file
// on a private one, so only public repos can register.
var ErrProofMissing = errors.New("registry: no " + ProofFile + " on the default branch")

// ErrProofUnreadable means the proof could not be read right now (network
// or rate limit); trying again later may succeed, so a re-check skips
// instead of revoking.
var ErrProofUnreadable = errors.New("registry: " + ProofFile + " could not be read")

// ProofClient reads the .dibs.yml ownership proof from a repo's default
// branch and returns the Dibs identity it names. HTTPProofClient is the
// production implementation; tests use their own.
type ProofClient interface {
	ReadProof(ctx context.Context, repoID string) (owner string, err error)
}

// HTTPProofClient is the GitHub-only ProofClient: it fetches the proof
// through the contents API, which resolves the default branch by itself.
type HTTPProofClient struct {
	// GitHubAPI overrides the API base URL (tests only); the default is
	// api.github.com.
	GitHubAPI string
	// Token is an optional GitHub token (DIBS_GITHUB_TOKEN) lifting the
	// anonymous 60 req/hr read limit.
	Token string
	// Client defaults to a 10s-timeout client when nil.
	Client *http.Client
}

// proofRequestTimeout bounds one proof read.
const proofRequestTimeout = 10 * time.Second

// ReadProof implements ProofClient.
func (c *HTTPProofClient) ReadProof(ctx context.Context, repoID string) (string, error) {
	if !proofRepoIDValid(repoID) {
		return "", fmt.Errorf("registry: %q is not a GitHub org/repo", repoID)
	}
	base := strings.TrimRight(c.GitHubAPI, "/")
	if base == "" {
		base = "https://api.github.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/repos/"+repoID+"/contents/"+ProofFile, nil)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrProofUnreadable, err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: proofRequestTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrProofUnreadable, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusNotFound:
		return "", ErrProofMissing
	case ghrate.IsLimited(resp):
		return "", fmt.Errorf("%w: GitHub rate limit (status %d)", ErrProofUnreadable, resp.StatusCode)
	default:
		return "", fmt.Errorf("%w: status %d", ErrProofUnreadable, resp.StatusCode)
	}
	var payload struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxProofBody)).Decode(&payload); err != nil {
		return "", fmt.Errorf("%w: decoding response: %v", ErrProofUnreadable, err)
	}
	if payload.Encoding != "" && payload.Encoding != "base64" {
		return "", fmt.Errorf("%w: unexpected encoding %q", ErrProofUnreadable, payload.Encoding)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(payload.Content), ""))
	if err != nil {
		return "", fmt.Errorf("%w: decoding file: %v", ErrProofUnreadable, err)
	}
	return ProofOwner(string(raw)), nil
}

// ProofOwner extracts the Dibs identity a .dibs.yml proof names: the value
// of its top-level `owner:` key. The format is deliberately a minimal YAML
// subset — `owner: <identity>` on one line — so it needs no YAML
// dependency; blank lines and # comments are allowed, and one matching
// pair of surrounding quotes is stripped. The first owner key wins; ""
// means the file names no one.
func ProofOwner(content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if value, ok := strings.CutPrefix(line, "owner:"); ok {
			return unquoteProofValue(strings.TrimSpace(value))
		}
	}
	return ""
}

// unquoteProofValue strips one matching pair of surrounding quotes, the way
// YAML users write plain scalars.
func unquoteProofValue(v string) string {
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		return v[1 : len(v)-1]
	}
	return v
}

// proofRepoIDValid defends the URL ReadProof builds: exactly two segments
// of GitHub-safe characters, so a repo ID cannot smuggle path traversal or
// a query into the API path. The API layer applies the user-facing shape
// rule (settle.ValidateRepoID); this is defense in depth for stored IDs.
func proofRepoIDValid(repoID string) bool {
	org, repo, ok := strings.Cut(repoID, "/")
	return ok && proofSegmentValid(org) && proofSegmentValid(repo)
}

func proofSegmentValid(s string) bool {
	if s == "" || len(s) > 100 || s == "." || s == ".." {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_', c == '.':
		default:
			return false
		}
	}
	return true
}
