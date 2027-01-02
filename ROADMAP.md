# Dibs Roadmap

Dibs connects idea contributors to projects. A project can accept an idea;
**settlement** records the resulting GitHub issue URL, not a completed implementation.
This roadmap gives maintainers, ideators, and adopters a shared view of where
the project is headed next.

## Recently shipped

- End-to-end ideation, matching, and settlement flows for GitHub issue-backed
  work.
- Idea intake from common document formats, with limits on PDF text extraction
  and recovery when an uploaded document is malformed.
- Repository registry, credit-wall mechanics, notifications, and guided server
  flows covered by automated tests.
- **Credit-wall integrations:** the [public read contract](docs/credit-wall-api.md#public-read-compatibility)
  covers `GET /api/credits` and `GET /api/leaderboard` with compatibility
  guarantees, a 90-day deprecation notice period, and HTTP contract tests.
  Session, admin, and write routes remain Experimental.
- A remote MCP endpoint at `https://dibs.hivecommons.dev/mcp`, so coding agents
  can submit and track ideas (`submit_idea`, `list_my_ideas`, `get_idea`,
  `list_repos`) and run the `recall_ideas` prompt. It is listed in the official
  MCP Registry as `dev.hivecommons/dibs`; see
  [Submit ideas from your agent](README.md#submit-ideas-from-your-agent) and
  [MCP Registry publishing](docs/mcp-registry.md).
- Voice capture: `dibs ingest plaud` turns Plaud recordings into private
  draft ideas, and `dibs ingest wisprflow` imports the Wispr Flow dictations
  marked as ideas by a trigger phrase or app allow-list; see
  [Capture voice notes from a Plaud recorder](README.md#capture-voice-notes-from-a-plaud-recorder)
  and [Capture ideas dictated with Wispr Flow](README.md#capture-ideas-dictated-with-wispr-flow).

## Near term

1. **Trust and abuse controls:** improve spam resistance for public idea intake.
   Moderation states shipped ([#790](https://github.com/hivecommons/dibs/issues/790)):
   new and materially edited ideas await admin review before they are listed,
   offered, matched, or settled, with a revision-bound review trail — see
   [the idea-intake trust design](docs/idea-intake-trust.md). Per-ideator rate
   limits shipped too ([#789](https://github.com/hivecommons/dibs/issues/789)),
   and so did the actionable-detail quality hint
   ([#912](https://github.com/hivecommons/dibs/issues/912)).
2. **Forge and repo coverage:** support issue hosts other than GitHub and grow
   the repository registry beyond hive-managed projects. The
   [forge and repo coverage design](docs/forge-and-repo-coverage.md)
   ([#925](https://github.com/hivecommons/dibs/issues/925)) defined the scope,
   and both halves shipped: the per-host forge abstraction for settlement
   ([#927](https://github.com/hivecommons/dibs/issues/927)) and owner-verified
   registration of non-hive repos as matching venues
   ([#928](https://github.com/hivecommons/dibs/issues/928); see
   [Repo self-registration](docs/repo-registration.md)). A second forge is
   added only when a real receiving project asks for it.

## Deferred / non-goals

- Custodial payments or token issuance.
- Replacing project maintainers' review and merge authority.
- Accepting arbitrary unauthenticated uploads or anonymous settlement claims.
