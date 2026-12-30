# Hub contract fixtures

`dibs-repos.json` and `whoami.json` are the recorded responses of the hub's
`GET /api/saas/dibs/repos` and `GET /api/saas/whoami` (producer:
hivecommons/hive, `src/pkg/hub/saas.go`). fakehub serves the repos fixture, and
`contract_test.go` decodes both through Dibs' real hub clients, failing on any
key outside the hub's field set, on a missing or empty `repoID`, `hiveID` or
`owner`, and on a whoami response missing any of its four keys. `description`
and `contributeURL` are optional because the hub omits them when empty.

**Status: not yet recorded.** Today both files are hand-written to the shape
the clients decode, so the gate checks Dibs against itself; recording from a
real hub is pending (tracked by #835). Re-record with
`hack/record-hub-fixtures.sh` against a hub build — it rewrites whoami's
`email`, `display_name` and `avatar_url` to placeholders, and
`TestFixtures_Anonymised` fails a recording that bypassed the script — then
review the diff for anything else identifying (real owners, hive names) before
committing. Record under a session whose user owns a feed repo when you can:
`TestFixtures_DecodeThroughClients` byte-asserts `owner` against the whoami
`username` for that user's entries, pinning the normalization the hub
guarantees both endpoints share.
