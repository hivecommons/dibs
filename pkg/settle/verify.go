package settle

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/hivecommons/dibs/pkg/forge"
	"github.com/hivecommons/dibs/pkg/store"
)

// FiledIssue is what settlement needs to know about the issue an ideator
// says they filed: who opened it, when, and whether it is really an issue
// (see forge.FiledIssue, which every forge's read returns).
type FiledIssue = forge.FiledIssue

// ErrIssueNotFound means the filing forge has no such issue on that repo.
var ErrIssueNotFound = forge.ErrIssueNotFound

// IssueLookup fetches an issue's attribution facts from its forge.
type IssueLookup interface {
	GetIssue(ctx context.Context, repoID string, number int) (*FiledIssue, error)
}

// IssueNumber extracts the trailing issue number from an already-validated
// issue URL on the idea's forge (see ValidateIssueURL).
func IssueNumber(raw string) (int, error) {
	f, err := forge.ForURL(raw)
	if err != nil {
		return 0, err
	}
	_, n, err := f.ParseIssueURL(strings.TrimSpace(raw))
	return n, err
}

// GetIssue implements IssueLookup through the GitHub forge's read, so the
// issue lookup carries this client's token, API base and HTTP client.
func (c *HTTPClient) GetIssue(ctx context.Context, repoID string, number int) (*FiledIssue, error) {
	return c.gh().GetIssue(ctx, repoID, number)
}

// githubLogin returns the GitHub login behind an idea author key, or false
// when the author signed in through another provider ("provider:sub").
func githubLogin(author string) (string, bool) {
	if rest, ok := strings.CutPrefix(author, "github:"); ok {
		return rest, rest != ""
	}
	if strings.Contains(author, ":") {
		return "", false
	}
	return author, author != ""
}

// VerifyFiledIssue checks that issue is one the ideator could have filed for
// idea through the launch flow: a real issue (not a pull request), opened no
// earlier than the idea itself, and tied to the ideator — opened by the
// same login when they signed in with GitHub AND the issue was filed on
// GitHub, and otherwise carrying the IdeaMarker the launch footer embeds
// for this idea. A pasted URL that fails these checks is somebody else's
// issue, and settling against it would credit the ideator on the public
// wall for work that is not theirs.
//
// The check is forge-neutral: on a forge other than GitHub (issue.MarkerOnly)
// there is no login comparable to the ideator's GitHub identity, so
// attribution rests on the IdeaMarker alone (design D2); only the idea's
// author can complete the confirm step, which is what keeps a constructed
// marker from letting anyone else settle the idea.
func VerifyFiledIssue(issue *FiledIssue, idea *store.Idea) error {
	if issue == nil {
		return errors.New("settle: no issue to verify")
	}
	if issue.PullRequest {
		return errors.New("settle: the URL points at a pull request, not an issue")
	}
	if !idea.CreatedAt.IsZero() && issue.CreatedAt.Before(idea.CreatedAt) {
		return errors.New("settle: the issue predates this idea — file a new issue from the launch step")
	}
	login, ok := githubLogin(idea.Author)
	switch {
	case ok && !issue.MarkerOnly && !strings.EqualFold(login, issue.Author):
		return fmt.Errorf("settle: the issue was not opened by @%s", login)
	case (!ok || issue.MarkerOnly) && !HasIdeaMarker(issue.Body, idea.ID):
		// No comparable login — the ideator signed in another way, or the
		// issue was filed on a forge whose logins cannot be compared with
		// a GitHub identity — so without the marker any issue on the repo
		// filed after the idea would be claimable.
		return errors.New("settle: the issue does not carry this idea's Dibs marker — file it from the launch step, or add the marker line from the launch body to the issue")
	}
	return nil
}

// FakeIssueLookup is an in-memory IssueLookup for tests: Issues is keyed by
// "org/repo#N"; unknown keys report ErrIssueNotFound. Err, when set, is
// returned for every call (a forge outage).
type FakeIssueLookup struct {
	Issues map[string]FiledIssue
	Err    error
}

// GetIssue implements IssueLookup.
func (f *FakeIssueLookup) GetIssue(_ context.Context, repoID string, number int) (*FiledIssue, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	is, ok := f.Issues[repoID+"#"+strconv.Itoa(number)]
	if !ok {
		return nil, ErrIssueNotFound
	}
	cp := is
	return &cp, nil
}
