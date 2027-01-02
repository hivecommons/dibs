# Runbook: backing up and recovering Dibs data

Dibs persists everything as JSON files under `DATA_DIR` (`/data` in the pod,
the `dibs-data-rwx` volume): ideas in `ideas/<id>.json` with an
`ideas/index.json`, plus notifications and repo profiles. There is no
database and no built-in backup, so recovery depends on copies taken here.
The backing `PersistentVolume` uses `Retain`, so deleting the PVC does not
delete the data, but nothing protects against bad writes or deleted files.

## Take a backup

Before any risky change (migration, manual edit, release with store changes).
The Dibs image is distroless (no shell, no `tar`), so `kubectl exec deploy/dibs
-- tar` fails. Mount the claim **read-only** in a short-lived helper pod and
stream a tar out of it:

```sh
kubectl apply -f deploy/backup-pod.yaml
kubectl -n dibs wait --for=condition=Ready pod/dibs-backup-manual --timeout=120s
TS=$(date -u +%Y%m%dT%H%M%SZ)
kubectl -n dibs exec dibs-backup-manual -- sh -c 'cd /data && find . -type f -exec sha256sum {} + | sort -k2' > dibs-data-$TS.sha256
kubectl -n dibs exec dibs-backup-manual -- tar -C /data -cf - . > dibs-data-$TS.tar
kubectl -n dibs delete pod dibs-backup-manual
```

Verify before relying on it:

```sh
tar -tf dibs-data-$TS.tar | grep -x './ideas/index.json'
tar -tvf dibs-data-$TS.tar | awk '{print $3":"$4}' | sort -u   # 65532:65532
mkdir v && tar -C v -xf dibs-data-$TS.tar && (cd v && find . -type f -exec shasum -a 256 {} + | sort -k2) | diff dibs-data-$TS.sha256 -
```

Every file must match, except three that the running pod rewrites often and
that may differ between the two passes: `repo-news.json`, a derived cache;
`rate-limits.json`, the per-ideator rate-limit counters; and
`agent-tokens.json`, the hashed agent credentials, rewritten by minting,
revocation and the throttled last-used bump. Rerun if anything
else differs. Writes are atomic (temp file then rename), so a copy
taken while the pod is running is consistent per file. They are also fsynced
(file before the rename, directory after it) before the client gets a reply,
so an acknowledged write survives a node power loss. Releases before
hivecommons/dibs#820 did not fsync: after a power loss or kernel panic on
those, a file written just before it can be empty or truncated (see
[Corrupt index.json](#corrupt-indexjson)). Keep copies outside
the cluster, access-controlled (they contain private ideas), and never attach
them to GitHub.

### Automatic pre-rollout backups

When [automatic rollouts](../deploy/README.md#automatic-rollouts) are
enabled, every rollout first writes a verified
`dibs-data-<UTC time>-<previous version>.tar` and its `.sha256` manifest to
the `dibs-backups` volume, keeping the newest `BACKUP_RETENTION_COUNT`
(default 30). That volume is separate from the data file system but still
in the cluster: keep taking the manual, off-cluster copy above before risky
changes. To use one of them, mount both claims in a one-off pod (as in
`deploy/backup-pod.yaml`, with `dibs-backups` added and the data claim
writable only for the restore), with writers stopped as in [Restore](#restore).

## Decide

| Symptom | Action |
|---|---|
| `/readyz` 503, volume missing or read-only | Not a data loss yet. Fix the mount first ([incident-response.md](incident-response.md)). |
| One idea or the index is corrupt or wrong | Restore only those files (below). |
| Pod crash-loops and its log has `store: corrupt index` | Delete `ideas/index.json` ([below](#corrupt-indexjson)); startup rebuilds it from the idea files, no restore needed. |
| Pod crash-loops and its log has `opening rate limit store: ratelimit: corrupt rate-limits.json` | Delete that file ([below](#corrupt-rate-limitsjson)); no restore needed. |
| Pod crash-loops and its log has `opening repo history store: history: corrupt repo-history.json`, `opening repo news store: news: corrupt repo-news.json` or `opening CNCF catalog: catalog: corrupt cncf-catalog.json` | Delete that file ([below](#corrupt-derived-cache)); it is a derived cache that Dibs rebuilds, no restore needed. |
| Pod crash-loops and its log has `opening repo registry: registry: corrupt repos.json` | Restore `repos.json` from the newest good backup ([Restore](#restore)); deleting it loses owner-edited registry fields ([below](#corrupt-reposjson)). |
| Pod crash-loops and its log has `opening notification store: notify: corrupt notifications.json` | Restore `notifications.json` from the newest good backup ([Restore](#restore)); deleting it empties every user's feed ([below](#corrupt-notificationsjson)). |
| Pod crash-loops and its log has `opening agent token store: agenttoken: corrupt agent-tokens.json` | Restore `agent-tokens.json` from the newest good backup ([Restore](#restore)); deleting it revokes every agent token and each owner must mint a new one ([below](#corrupt-agent-tokensjson)). |
| Pod crash-loops and its log has `reading <file>: ... permission denied` for any of the store files above (`store: reading index: ... permission denied` for `ideas/index.json`) | Not corruption: the file has the wrong owner or mode, often after a restore. Fix it to `65532:65532` from a one-off pod ([below](#wrong-ownership)), then restart. |
| Many files missing or bad data written by a release | Roll back first ([release-rollback.md](release-rollback.md)), then restore. |

## Restore

1. Stop writers so nothing overwrites the restore:
   `kubectl -n dibs scale deploy/dibs --replicas=0`. The auto-rollout job
   skips a Deployment scaled to zero; pause it anyway
   (`kubectl -n dibs annotate deploy/dibs dibs.hivecommons.dev/autodeploy-pause=true --overwrite`).
2. Keep the current state: take a backup of whatever is on the volume now.
3. Restore from a backup tar by running a one-off pod that mounts the
   `dibs-data-rwx` claim, then extract the needed paths (or all) into `/data`
   and keep ownership at uid/gid `65532`.
4. Restart: `kubectl -n dibs scale deploy/dibs --replicas=1`.
5. If only individual `ideas/<id>.json` files were restored and `index.json`
   was not, restore `index.json` from the same backup so listings match.
6. Check the startup logs for `store reconcile skipped idea file`
   (`kubectl -n dibs logs deploy/dibs`). Each line names an idea file that is
   on the volume but not in the index, because it cannot be read (often wrong
   ownership after a restore) or parsed. Fix the file, then restart the pod.

Leave automatic rollouts paused until the checks below pass; the last one
resumes them.

### Corrupt rate-limits.json

Dibs refuses to start when it cannot parse `rate-limits.json`. The file holds
only the attempts of the last 24 hours, so it is safe to delete: Dibs starts
without it and creates it again on the next metered request. The only effect
is that everyone starts with a full budget.

1. Stop the pod as in step 1 of [Restore](#restore), so a pod that is still
   running cannot write the file again.
2. Delete the file from a one-off pod running as the Dibs uid:

   ```sh
   kubectl -n dibs run dibs-rm-limits --rm -i --restart=Never --image=busybox:1.36 \
     --overrides='{"spec":{"automountServiceAccountToken":false,
       "securityContext":{"runAsNonRoot":true,"runAsUser":65532,"runAsGroup":65532,"seccompProfile":{"type":"RuntimeDefault"}},
       "containers":[{"name":"dibs-rm-limits","image":"busybox:1.36",
         "securityContext":{"allowPrivilegeEscalation":false,"capabilities":{"drop":["ALL"]}},
         "command":["rm","-v","/data/rate-limits.json"],
         "volumeMounts":[{"name":"data","mountPath":"/data"}]}],
       "volumes":[{"name":"data","persistentVolumeClaim":{"claimName":"dibs-data-rwx"}}]}}'
   ```

3. Restart as in step 4 of [Restore](#restore), then go through
   [Verify](#verify), which also resumes automatic rollouts.

### Corrupt derived cache

Dibs refuses to start when it cannot parse any of these three files, but
each is a cache of data fetched or generated elsewhere, so it is safe to
delete: Dibs starts without it and writes it again on its own.

| File | Log line | Rebuilt by | Effect until rebuilt |
|---|---|---|---|
| `repo-history.json` | `opening repo history store: history: corrupt repo-history.json` | the history backfiller, which refetches activity from GitHub | repo activity charts are empty or partial |
| `repo-news.json` | `opening repo news store: news: corrupt repo-news.json` | the news generator | repo news is empty |
| `cncf-catalog.json` | `opening CNCF catalog: catalog: corrupt cncf-catalog.json` | the catalog refresh that starts with the pod | the CNCF project list is empty until the refresh finishes |

1. Stop the pod as in step 1 of [Restore](#restore).
2. Delete the file the same way as [rate-limits.json](#corrupt-rate-limitsjson),
   with the pod named `dibs-rm-cache` and the command
   `["rm","-v","/data/<file>"]`, for example
   `["rm","-v","/data/repo-history.json"]`.
3. Restart as in step 4 of [Restore](#restore), then go through
   [Verify](#verify), which also resumes automatic rollouts. If the log then
   names a different corrupt file, handle it by its own row in
   [Decide](#decide).

### Corrupt repos.json

`repos.json` is the repo registry. Part of it is re-merged by the hub sync
(and by `REPOS_SEED_FILE`, when set), but owner-edited fields (accepting
ideas, topics, appetite, ticker symbols) exist only in this file. Restore it
from the newest backup whose copy parses, as in [Restore](#restore),
extracting only `./repos.json`. Record the edits made since that backup as
lost in the postmortem.

Delete it instead (as for a [derived cache](#corrupt-derived-cache), with the
command `["rm","-v","/data/repos.json"]`) only when no backup has a usable
copy: Dibs then starts with a registry rebuilt from the hub sync and seed
file, and every owner edit is gone.

### Corrupt notifications.json

`notifications.json` holds every user's notification feed, which nothing else
regenerates. Restore it from the newest backup whose copy parses, as in
[Restore](#restore), extracting only `./notifications.json`. Notifications
created since that backup are lost.

Delete it instead (as for a [derived cache](#corrupt-derived-cache), with the
command `["rm","-v","/data/notifications.json"]`) only when no backup has a
usable copy: Dibs then starts with every feed empty.

### Corrupt agent-tokens.json

`agent-tokens.json` holds the hashed agent credentials unattended clients
(MCP endpoint, ingest pollers) authenticate with; nothing else regenerates
them. Restore it from the newest backup whose copy parses, as in
[Restore](#restore), extracting only `./agent-tokens.json`. Tokens minted
since that backup stop working; their owners re-mint.

Delete it instead (as for a [derived cache](#corrupt-derived-cache), with the
command `["rm","-v","/data/agent-tokens.json"]`) only when no backup has a
usable copy: Dibs then starts with no agent tokens, every unattended client
gets `auth: not authenticated`, and each owner mints a new token (see the
README's Token section). The file stores only SHA-256 hashes, so a deleted or
leaked copy exposes no usable secrets.

### Wrong ownership

A `reading <file>: ... permission denied` error at startup means Dibs (uid
`65532`) cannot read the file, usually because a restore wrote it as another
user. The content is fine; do not delete it.

1. Stop the pod as in step 1 of [Restore](#restore).
2. Reset ownership from a one-off pod. `chown` needs root and the `CHOWN`
   capability, so this pod, unlike the delete pods above, does not run as
   the Dibs uid:

   ```sh
   kubectl -n dibs run dibs-chown --rm -i --restart=Never --image=busybox:1.36 \
     --overrides='{"spec":{"automountServiceAccountToken":false,
       "securityContext":{"runAsUser":0,"runAsGroup":0,"seccompProfile":{"type":"RuntimeDefault"}},
       "containers":[{"name":"dibs-chown","image":"busybox:1.36",
         "securityContext":{"allowPrivilegeEscalation":false,"capabilities":{"drop":["ALL"],"add":["CHOWN"]}},
         "command":["chown","-R","65532:65532","/data"],
         "volumeMounts":[{"name":"data","mountPath":"/data"}]}],
       "volumes":[{"name":"data","persistentVolumeClaim":{"claimName":"dibs-data-rwx"}}]}}'
   ```

3. Restart as in step 4 of [Restore](#restore), then go through
   [Verify](#verify), which also resumes automatic rollouts.

### Corrupt index.json

Dibs refuses to start when it cannot parse `ideas/index.json`, for example a
zero-length file after a power loss. The index holds nothing that is not also
in the `ideas/<id>.json` files: when it is missing, startup rebuilds it from
them. Ideas whose own file is also corrupt stay missing; restore those as in
[Restore](#restore).

1. Stop the pod as in step 1 of [Restore](#restore), and take a backup of the
   volume as in step 2.
2. Delete the index the same way as [rate-limits.json](#corrupt-rate-limitsjson),
   with the pod named `dibs-rm-index` and the command
   `["rm","-v","/data/ideas/index.json"]`.
3. Restart as in step 4 of [Restore](#restore), check the startup logs for
   `store reconcile skipped idea file` as in step 6, then go through
   [Verify](#verify), which also resumes automatic rollouts.

## Verify

- `curl -fsS <base>/readyz` returns `ok` and the pod is Ready.
- Spot-check restored ideas through the API and confirm `metrics http` log lines show
  no sustained `status=5xx`.
- Record what was lost (the window between the backup and the incident) in the
  postmortem ([postmortem-template.md](postmortem-template.md)).
- Resume automatic rollouts once `main` pins a release you want running (if
  you rolled back, merge the pin revert or the fix first):
  `kubectl -n dibs annotate deploy/dibs dibs.hivecommons.dev/autodeploy-pause-`.
  Until then every later pin is skipped, security fixes included, and no
  alert fires.
