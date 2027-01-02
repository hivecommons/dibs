# Forge and repo coverage

Status: DESIGN. This note is the definition that the
[ROADMAP](../ROADMAP.md) near-term item "Forge and repo coverage" asks for. It
was tracked in [issue #925](https://github.com/hivecommons/dibs/issues/925).
The implementation is split into the tracked issues listed under
[Work items](#work-items).

The item has two halves that can ship separately:

1. **Forge coverage.** Settle ideas against issue hosts other than GitHub.
2. **Repo coverage.** Let repositories that no hive manages join the registry
   as matching venues. Today they can only be settlement targets.

## Where Dibs stands today

| Concern | Today | Code |
|---|---|---|
| Repo identity | `org/name`, and GitHub is assumed. The shape check is GitHub's owner and repo rules. | `settle.ValidateRepoID` in `pkg/settle/launch.go` |
| Launch | The prefilled URL is always `https://github.com/{org}/{repo}/issues/new?...` with the `ideated` label. | `settle.NewIssueURLFor` |
| Confirm | A pasted URL must be `https://github.com/{org}/{repo}/issues/{N}` on the target repo. | `settle.ValidateIssueURL`, `settle.IssueNumber` |
| Verify | The issue is fetched from `api.github.com`. It must be an issue, not a PR, and no older than the idea. It must be opened by the ideator's GitHub login, or carry the `IdeaMarker` when the ideator signed in another way. | `settle.HTTPClient.GetIssue`, `settle.VerifyFiledIssue` |
| Legacy server-side filing | Optional. It uses a GitHub PAT (`DIBS_GITHUB_TOKEN`). | `settle.Settler` |
| Uniqueness | One issue URL settles one idea. The key already includes the host. | `store.issueURLKey` |
| Registry | Hive-managed repos only. They are synced from `GET {HUB_URL}/api/saas/dibs/repos`, plus `REPOS_SEED_FILE` for dev and demo. `Owner` is the hive owner's hub identity. | `pkg/registry` |
| Non-hive targets | An ideator can aim an idea at any GitHub `org/name`. The offer is `External`, nobody on the Dibs side accepts it, and the idea goes straight to launch. It never appears in matching. | `api.offerExternal` |
| Catalog | The CNCF project catalog keeps only `github.com` repo URLs. | `catalog.repoIDFromURL` |

Two things already generalise. The launch flow never needs a forge API token,
because the ideator files the issue from their own account. The `IdeaMarker`
fallback already verifies attribution without matching the forge login to the
Dibs identity. A new forge therefore needs URL building and an anonymous issue
read. It does not need an OAuth app or a bot account.

## Decisions

### D1. Repo IDs become forge-qualified, and GitHub stays the default

A repo ID stays `org/name` for GitHub, so every stored idea, offer, ticker and
credit-wall row keeps its meaning and no data needs migrating. Every other
forge uses `{host}/{path}`. Examples are `gitlab.com/group/sub/project` and
`codeberg.org/org/name`. GitLab's nested groups mean the path can have more than
two segments, so no code outside the forge layer may split a repo ID on `/`.

A repo ID without a dot in its first segment is GitHub. GitHub owner names
cannot contain dots, so the rule is unambiguous.

### D2. One `Forge` interface holds every host-specific rule

Settlement code stops building or parsing URLs itself. It resolves the target
repo ID to a forge and calls:

- `ValidateRepoID(id)`: the forge's own shape rules.
- `NewIssueURL(id, title, body, labels)`: the prefilled "new issue" URL, plus
  that forge's URL-length limit for the existing truncation logic.
- `ParseIssueURL(raw)`: returns the repo ID and issue number, and rejects
  anything that is not an issue URL on that host.
- `GetIssue(ctx, id, number)`: returns the `FiledIssue` facts through an
  anonymous public read.
- `RepoURL(id)`: used by the UI, the catalog and the credit wall.

`VerifyFiledIssue` stays forge-neutral. On a forge other than GitHub the login
comparison is skipped, because the Dibs identity is a hub or GitHub identity.
Attribution then rests on the `IdeaMarker`, which is what already happens for
ideators who did not sign in with GitHub. `ghrate` becomes per-host, so a rate
limit on one forge never pauses reads on another.

The legacy token path (`DIBS_GITHUB_TOKEN`) stays GitHub-only. New forges get
only the matchmaker flow.

### D3. Forges are added only on demand, and only for public instances

The first step ships the interface with a single GitHub implementation and no
change in behaviour. A second forge is added only when a real receiving
project on it asks. A maintainer request on an issue counts as asking. The
forge must allow anonymous reads of public issues and offer a prefilled
new-issue URL. gitlab.com, Forgejo and Gitea instances such as codeberg.org
qualify. Self-hosted instances are allowed only through an operator allow-list
of hosts, so a pasted URL can never make Dibs fetch from an arbitrary host
(SSRF).

### D4. Non-hive repos join the registry by owner-verified registration

This closes the roadmap's "grow the registry" half, and it also covers the
README's "Later: non-hive receptor repos" entry.

- A signed-in user registers a repo they maintain. To prove it, they commit
  a small file on the default branch, `.dibs.yml`, that names their Dibs
  identity. Dibs reads the file anonymously through the forge layer. The same
  proof works on every forge and needs no token with repo scopes. Removing the
  file, or naming someone else in it, revokes the registration on the next
  re-check.
- A registered repo gets a `RepoProfile` with a new `Source` field, `self`.
  Hub-synced repos are `hub` and seeded repos are `seed`. It has an empty
  `HiveID`, and `Owner` is the verified registrant. Hub syncs never overwrite
  or drop `self` profiles. If the hub later reports the same repo, the hub
  profile wins and the local owner fields are kept, the same way `Merge`
  treats them today.
- A new registration starts out not listed. An admin approves it, with the
  same review posture as [idea moderation](idea-intake-trust.md), before it
  appears in matching or in `list_repos`. Registrations are rate-limited
  for each user.
- After that, a registered repo behaves like a hive repo: its owner sets
  `acceptingIdeas`, topics and appetite, receives offers, and accepts or
  passes. The launch footer stays the external one, because no hive will pick
  the issue up.

A curated path remains available. An operator can still add venues with
`REPOS_SEED_FILE`, which needs no code.

### D5. What stays out of scope

- Forge-side webhooks or bots. Dibs stays a matchmaker that the ideator
  drives. It never needs write access to a receiving repo.
- Identity linking across forges, for example matching a GitLab login to a Dibs
  account. The `IdeaMarker` is sufficient for attribution.
- Non-issue venues such as mailing lists, Discourse or Jira. They have no
  public issue URL to settle against.

## Work items

Each item is tracked separately and can merge on its own:

1. [#927](https://github.com/hivecommons/dibs/issues/927) adds the forge
   abstraction for settlement (D1, D2). It introduces the `Forge` interface
   and a GitHub implementation, and moves `pkg/settle`, the catalog's repo URL
   and `ghrate` behind it. GitHub users see no change. Tests must keep the
   existing GitHub URL, verify and uniqueness cases.
2. [#928](https://github.com/hivecommons/dibs/issues/928) adds owner-verified
   registration of non-hive repos as matching venues (D4). It needs the
   `Source` field, the `.dibs.yml` proof, admin approval, and persistence
   across hub syncs. It depends on #927 only for the proof-file read, and the
   first version can be GitHub-only.
3. The first non-GitHub forge (D3) has no issue yet. It is filed when a real
   receiving project asks for it, and it names the forge and the project.
