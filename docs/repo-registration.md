# Repo self-registration

Status: SHIPPED (GitHub-only). This page documents how a repository that no
hive manages joins the Dibs registry as a matching venue — the "repo
coverage" half of the [forge and repo coverage
design](forge-and-repo-coverage.md)
([#928](https://github.com/hivecommons/dibs/issues/928),
decision D4). A curated path remains available: an operator can add venues
with `REPOS_SEED_FILE`, which needs no code.

## The flow

1. **The owner proves ownership.** A signed-in user registers a repo they
   maintain with `POST /api/repos/{org}/{repo}/register`. As proof, they
   commit a `.dibs.yml` on the repo's **default branch** naming their Dibs
   identity:

   ```yaml
   owner: your-dibs-identity
   ```

   The file is a minimal YAML subset: one top-level `owner:` key, blank
   lines and `#` comments allowed, one pair of surrounding quotes
   stripped. Dibs reads it anonymously from GitHub — no token with repo
   scopes is needed, and only public repos can register (GitHub answers
   404 for a private repo's contents either way).

2. **An admin approves.** A new registration is **pending** and appears
   nowhere until an admin approves it — the same review posture as [idea
   moderation](idea-intake-trust.md). Admins work the queue at
   `GET /api/admin/registrations` (`?state=pending` and the other states
   filter it) and decide with
   `POST /api/admin/registrations/{org}/{repo}/moderate`
   (`{"to": "approved" | "rejected" | "pending", "reason": "..."}`).
   The registrant is notified of each decision that changes the state (an
   idempotent re-request of the current state stays silent); a rejection
   includes the admin's reason, so it is actionable.

3. **The venue behaves like a hive repo.** Once approved, the repo appears
   in `list_repos`, in matching, and on the public repo surfaces. Its
   owner sets `acceptingIdeas`, topics and appetite, receives offers, and
   accepts or passes, exactly like a hive-managed repo. One difference
   stays: launched issues carry the **external** footer, because no hive
   will pick them up.

Registrations are rate-limited per user (3/hour, 10/day by default;
override with `DIBS_RATE_REGISTER_PER_HOUR` / `DIBS_RATE_REGISTER_PER_DAY`).

## Profiles and hub syncs

A registered repo gets a `RepoProfile` with `source: "self"`, an empty
`hiveID`, and `owner` set to the verified registrant. Hub-synced repos are
`source: "hub"`, seeded ones `source: "seed"`.

- Hub syncs never drop or overwrite a `self` profile the hub does not
  report.
- If the hub later reports the same repo, the hub profile wins: `owner`
  and `hiveID` come from the hub, and the locally edited fields
  (`acceptingIdeas`, topics, appetite, passed ideas) are kept the way
  every merge keeps them. A hub takeover replaces the registrant.

## Revocation

Dibs re-reads every registration's `.dibs.yml` periodically (every six
hours). Removing the file, or changing it to name someone else, **revokes**
the registration: the repo disappears from every listing, matching stops,
and venue behavior (feed, decisions) stops — offers to the repo take the
external path again, the same one that worked before it registered. The
registrant must fix the proof and register again — which returns the
registration to pending for a fresh admin review. A proof that merely could
not be read (a network or rate-limit failure) never revokes anything; it is
retried on the next pass. An admin rejection does not lock the repo out
either: the registrant can address what the admin objected to and register
again, which likewise returns the registration to pending. Revocation is
the only state a human cannot set or undo directly — an admin reopens the
registration by returning it to pending, and the next re-check re-revokes
it if the proof still fails.

## Limits of this version

- **GitHub-only.** The proof read goes through the forge layer
  ([#927](https://github.com/hivecommons/dibs/issues/927)): forge
  resolution applies the host check and the repo-ID shape rules before any
  URL is built, so no user input selects the fetch host. Today the only
  forge is GitHub; when a second one ships, its repos can qualify too.
- The web UI has no registration form yet; the HTTP API above is the
  contract.
