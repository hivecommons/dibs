package registry

// The .dibs.yml ownership proof (#928, decision D4): a user registering a
// repo they maintain commits a small file on its default branch naming
// their Dibs identity, and Dibs reads it anonymously — once at registration
// and again on every re-check. The read goes through the forge layer
// (pkg/forge): forge.Resolve applies the host check and the repo-ID shape
// rules before any URL is built, so no user input ever selects the fetch
// host, and nothing outside the forge layer inspects a repo ID's segments.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/hivecommons/dibs/pkg/forge"
	"github.com/hivecommons/dibs/pkg/ghrate"
)

// ProofFile is the path of the ownership proof on the default branch.
const ProofFile = ".dibs.yml"

// ErrProofMissing means the repo has no .dibs.yml on its default branch.
// The contents API answers 404 for a missing file on a public repo and for
// any file on a private one, so only public repos can register.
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

// HTTPProofClient is the GitHub-only ProofClient: it reads the proof
// through the GitHub forge, so the read carries this client's token
// (DIBS_GITHUB_TOKEN, lifting the anonymous 60 req/hr limit), API base and
// HTTP client, and backs off per host on rate limits the same way
// settlement's forge reads do.
type HTTPProofClient struct {
	// GitHubAPI overrides the API base URL (tests only); the default is
	// api.github.com.
	GitHubAPI string
	// Token is an optional GitHub token (DIBS_GITHUB_TOKEN).
	Token string
	// Client defaults to the forge's 15s-timeout client when nil.
	Client *http.Client

	// limits backs the forge reads with per-host rate-limit back-offs
	// (see forge.GitHub.Limits).
	limits ghrate.Keyed
}

// gh returns the GitHub forge configured with this client's transport, the
// same shape settle.HTTPClient uses.
func (c *HTTPProofClient) gh() *forge.GitHub {
	return &forge.GitHub{Token: c.Token, BaseURL: c.GitHubAPI, Client: c.Client, Limits: &c.limits}
}

// ReadProof implements ProofClient. The repo ID is resolved and validated
// by the forge layer (the D3 host check and the per-forge shape rules)
// before any URL is built from it; the file read is the forge's anonymous
// contents-API read. Today the only forge is GitHub, so the forge Resolve
// hands back is the one this client reads through; when a second forge
// ships, its ProofClient arrives with it.
func (c *HTTPProofClient) ReadProof(ctx context.Context, repoID string) (string, error) {
	f, err := forge.Resolve(repoID)
	if err != nil {
		return "", fmt.Errorf("registry: %q is not a repo ID Dibs can read a proof from: %v", repoID, err)
	}
	if err := f.ValidateRepoID(repoID); err != nil {
		return "", fmt.Errorf("registry: %q is not a GitHub org/repo", repoID)
	}
	raw, err := c.gh().ReadRepoFile(ctx, repoID, ProofFile)
	switch {
	case errors.Is(err, forge.ErrRepoFileNotFound):
		return "", ErrProofMissing
	case err != nil:
		return "", fmt.Errorf("%w: %v", ErrProofUnreadable, err)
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
