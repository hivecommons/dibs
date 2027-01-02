# Runbook: responding to a Dibs incident

Use this when users report errors or the service looks unhealthy and the cause
is not yet known. If a recent merge is the obvious cause, go straight to
[release-rollback.md](release-rollback.md).

## 1. Triage (first 5 minutes)

1. Confirm user impact: which routes fail, since when, for whom.
2. Check the pods: `kubectl -n dibs get pods -l app=dibs`.
3. Probe both endpoints (see `pkg/server/server.go`):
   - `curl -fsS <base>/healthz`: process is alive; reports `version`.
   - `curl -fsS <base>/readyz`: 503 means the store's data directory is not
     accessible and writable, or the store is degraded by a failed rollback
     ([section 13](#13-store-rollback-alert)), so the pod is not serving
     traffic.
4. Read the logs: `kubectl -n dibs logs deploy/dibs --since=30m`.
   - `readyz store ping failed` lines carry the cause in `err`: a filesystem
     error, or `store: degraded until restart: ...` after a failed rollback.
   - `metrics http` JSON lines (`method`, `route`, `status`=5xx, `count`, `avg_ms`) are
     flushed periodically and show which route groups are failing or slow.
   - `api internal error` and `intake internal error` lines carry the cause of
     a 500 in `err`, with the `method` and `route` that failed, and a random
     `req_id` that the 500 body echoed as `request_id` — a user reporting the
     failure names that ID, and it matches exactly one log line.
   - `auth hub check failed` lines carry in `err` why the Hive Hub could not
     verify a session or token: unreachable, an unexpected status, or an
     unreadable reply. The web API answers 502 `auth backend unavailable`.
   - `rate limit store failed` lines carry in `err` why an attempt could not
     be saved to `rate-limits.json`. The request was refused with 503. They
     have a `method` and `route`, or `tool` for an MCP `submit_idea`, and the
     HTTP 503 body echoed the line's `req_id` as `request_id`.
   - `intake extraction worker failed` lines (`ext`, `err`, `timed_out`)
     record why a document upload was answered 400, so no 5xx is counted.
     `exit status 1` is usually an unreadable document; `exit status 2`,
     `signal: killed` or a start error across many uploads points at the
     worker (memory budget, timeout or binary).
   - `intake transcription upstream error` lines carry the `status` the
     speech-to-text service returned (401/403: check `DIBS_STT_KEY`) and a
     random `req_id` that the 502 body echoed as `request_id` — a user
     reporting the failed upload names that ID, and it matches exactly one
     log line.
   - `admin rematch failed` lines (`idea_id`, `job_id`, `err`) record why a
     background admin rematch failed; it has already answered 202, so no 5xx
     is counted.

## 2. Decide

| Symptom | Likely cause | Action |
|---|---|---|
| `DibsDown` firing (no successful scrape) | no pods running, pods crash-looping, or the metrics port/ServiceMonitor is broken | `kubectl -n dibs get pods -l app=dibs`; if pods are Ready, check the `dibs` Service `metrics` port and the ServiceMonitor target. |
| `/readyz` 503, pod not Ready | data volume unavailable or read-only | Check the `dibs-data-rwx` PVC and mount (`kubectl -n dibs describe pod`, `kubectl -n dibs get pvc`). Do not delete the PVC. |
| `/readyz` 503, and the `readyz store ping failed` `err` starts with `store: degraded until restart` | a rollback after a failed index write also failed, so memory and disk have diverged; the volume may be healthy again | Follow [section 13](#13-store-rollback-alert): fix the volume if it is still faulting, then restart. `/readyz` does not recover without a restart. |
| Write routes return 5xx while reads succeed, or the `readyz store ping failed` `err` reads `no space left on device` / `disk quota exceeded` | data volume full | Follow [section 8](#8-data-volume-full). |
| Creating, uploading, refining or editing ideas returns 503 while reads succeed, with `rate limit store failed` in the logs | `rate-limits.json` cannot be written, so metered work is refused | Read the line's `err`. `no space left on device` or `disk quota exceeded`: follow [section 8](#8-data-volume-full). Otherwise check the ownership (65532:65532) and mode of `/data` and the mount. |
| Errors began right after a rollout | bad release | Follow [release-rollback.md](release-rollback.md). |
| Pod restarting | crash, OOM or a corrupt store file | `kubectl -n dibs describe pod` for last state; `kubectl -n dibs logs --previous`. If the log says `corrupt <file>` or `reading <file>: ... permission denied` for a `DATA_DIR` store (`rate-limits.json`, `ideas/index.json`, `repo-history.json`, `repo-news.json`, `cncf-catalog.json`, `repos.json`, `notifications.json`, `agent-tokens.json`), find its row in [data-recovery.md](data-recovery.md#decide). |
| A new or edited idea is visible to its author only; no matching or offers | it is waiting for moderation review, or no admin is configured | Follow [section 10](#10-idea-moderation-queue). |
| Document uploads all return 400 `could not extract text from document` while other routes work, and `DibsIntakeExtractionFailing` is firing (or `worker_error` climbs on `dibs_intake_extraction_total`) | the extraction worker is broken — timed out, killed on its memory budget, or a bad binary after a rollout | Follow [section 11](#11-intake-extraction-failures). |
| Voice (audio) uploads all return 502 `audio transcription failed` while other routes work, and `DibsIntakeTranscriptionFailing` is firing (or `upstream_error` climbs on `dibs_intake_transcription_total`) | the speech-to-text upstream is failing every request — an expired `DIBS_STT_KEY` (401/403) or quota exhaustion (429) | Follow [section 14](#14-intake-transcription-failures). |
| 4xx on authenticated routes only | auth or secret misconfiguration | Verify the deployed `dibs-secrets` Secret and `dibs-config` ConfigMap against `deploy/`. |
| `kubectl drain` or an upgrade stuck on `Cannot evict pod as it would violate the pod's disruption budget` | a voluntary disruption of the single replica was attempted while it runs | Expected: the PodDisruptionBudget (`deploy/pdb.yaml`) is doing its job. Follow the drain procedure in [deploy/README.md](../deploy/README.md); do not delete the PDB to force it through. |

## 3. Communicate

Record in the tracking issue: start time, user impact, current hypothesis, and
each action taken with its time. Update it whenever the state changes.

## 4. Close out

- Verify `/healthz` and `/readyz` are `ok` and the 5xx `metrics http` log lines have
  stopped.
- If data was lost or corrupted, follow [data-recovery.md](data-recovery.md).
- Open a postmortem from [postmortem-template.md](postmortem-template.md) for
  any user-visible outage or data-affecting event.

## 5. Background job alerts

For `DibsBackgroundJobFailing` and `DibsBackgroundJobStale`. These jobs do not
affect `/readyz`, so the service can look healthy while they fail.

1. Identify the job from the alert's `job` label. "Stale" is per job:
   `registry_sync` runs every 5 minutes and alerts after 1h; `catalog_refresh`
   runs weekly and alerts after 8 days. `history_backfill` and `news_refresh`
   run once per repo per UTC day and only raise `DibsBackgroundJobStale`, after
   2 days with no repo succeeding; one failing repo never alerts, so check
   step 3 when a single repo's activity chart or news card looks stale.
   `self_recheck` re-reads the `.dibs.yml` proof of self-registered repos
   every 6 hours and alerts after 1 day. A
   GitHub rate limit skips these jobs without counting an error, so a stale
   alert with no error increase in step 3 usually means a rate limit (or an
   empty registry), not a broken job.
2. Find its errors. Only `registry_sync` failures carry a `job` field; the
   others log under `msg` `catalog`, `history` or `news` with the cause in
   `detail`:

   ```sh
   kubectl -n dibs logs deploy/dibs --since=2h \
     | jq -c 'select(.msg == "registry sync failed" or ((.detail // "") | test("^(catalog refresh:|history backfill |news refresh )")))'
   ```

3. Check counters: `dibs_background_job_runs_total{job="<job>",result="error"}`
   and `time() - dibs_background_job_last_success_timestamp_seconds{job="<job>"}`.
4. Typical causes are an upstream (hub, GitHub, LLM) outage or an expired
   credential in the `dibs-secrets` Secret. If an upstream is down, wait for recovery
   and confirm the staleness gauge resets; otherwise fix the credential and
   restart with `kubectl -n dibs rollout restart deploy/dibs`.
5. If errors began right after a rollout, follow [release-rollback.md](release-rollback.md).

## 6. Match-engine LLM alert

For `DibsMatchLLMErrorRatio`. LLM failures do not affect `/readyz`; matching
falls back to the deterministic path, so the service looks healthy while match
quality degrades.

1. Identify the affected operation from the alert's `op` label.
2. Confirm the failure rate: `dibs_match_llm_calls_total{op="<op>",outcome!="llm_ok"}`
   (outcomes `llm_error`, `llm_empty` and `unparsable` all count as failures)
   against the total for the same `op`, or in logs:
   `kubectl -n dibs logs deploy/dibs --since=1h | grep '"metrics match_llm"'`.
3. Typical causes are a gateway outage or rate limiting, or an expired or wrong
   `DIBS_LLM_API_KEY`, `DIBS_LLM_BASE_URL` or `DIBS_LLM_MODEL` in the `dibs-secrets` Secret.
4. If the upstream is down, wait for recovery and confirm the ratio drops. If a
   credential or model name is wrong, fix the secret and restart with
   `kubectl -n dibs rollout restart deploy/dibs`.
5. If errors began right after a rollout, follow [release-rollback.md](release-rollback.md).

## 7. Pod restart alert

For `DibsPodRestarting`. A container that restarts and recovers can leave
`/readyz` green at scrape time while requests in flight are dropped.

1. Find the last termination reason:
   `kubectl -n dibs describe pod -l app=dibs` (`Last State`, `Reason`, `Exit Code`).
2. `OOMKilled` means the memory limit in `deploy/deployment.yaml` is too
   low for the current load; raise the limit and roll out. Read the current
   value from `resources.limits.memory` there (512Mi at the time of writing)
   instead of trusting this page. The limit budgets two processes — the
   parent holding an upload (`DIBS_INTAKE_MAX_MB`, default 25 MB, plus
   copies) and the document-extraction worker child with its ~160 MiB data
   budget (pkg/intake/worker.go) — and both count against it, so size any
   new limit with both in mind.
3. Otherwise read the crash output: `kubectl -n dibs logs deploy/dibs --previous`.
4. If restarts began right after a rollout, follow [release-rollback.md](release-rollback.md).

## 8. Data volume full

No alert covers this; headroom is checked by hand (see
[slo.md](slo.md#storage-headroom) for why). A full volume, or an exhausted
File Storage quota, makes store writes fail:

- Mutating routes answer 500 `internal error` while reads keep working, so
  `DibsHigh5xxRatio` is usually the first alert. The `err` of the
  `api internal error` or `intake internal error` log line carries the
  filesystem error; a user report quoting the body's `request_id` matches the
  line with the same `req_id`. Routes with a per-ideator rate limit (creating,
  uploading, refining, editing) answer 503 instead, and the error is in the
  `rate limit store failed` line.
- `/readyz` can stay 200: its probe creates an empty file, which may still
  succeed when there is no room for data. When it does fail, the
  `readyz store ping failed` line's `err` reads `no space left on device`
  (ENOSPC) or `disk quota exceeded` (EDQUOT) and `DibsReadyzFailing` fires.

1. Measure. The image is distroless (no shell, `df` or `du`), so
   `kubectl exec deploy/dibs -- df` does not work. Mount the claim read-only
   in a one-off pod running as the Dibs uid (the store files are mode 0600):

   ```sh
   kubectl -n dibs run dibs-df --rm -i --restart=Never --image=busybox:1.36 \
     --overrides='{"spec":{"automountServiceAccountToken":false,
       "securityContext":{"runAsNonRoot":true,"runAsUser":65532,"runAsGroup":65532,"seccompProfile":{"type":"RuntimeDefault"}},
       "containers":[{"name":"dibs-df","image":"busybox:1.36",
         "securityContext":{"allowPrivilegeEscalation":false,"capabilities":{"drop":["ALL"]}},
         "command":["sh","-c","df -h /data; du -sh /data; du -sh /data/* /data/.[!.]* 2>/dev/null"],
         "volumeMounts":[{"name":"data","mountPath":"/data","readOnly":true}]}],
       "volumes":[{"name":"data","persistentVolumeClaim":{"claimName":"dibs-data-rwx"}}]}}'
   ```

   `df` describes the whole FSS file system behind the export, shared with
   the hub; `du` is Dibs' own share of it. A `Size` around `8.0E` means no
   limit is reported; anything smaller is a mount-target Reported Size
   (cosmetic) or a file-system quota (enforced). Only the cluster operator
   can tell which. `df` can lag the real usage by up to an hour.
2. If `du` is small next to the `df` `Used` column, the hub's data is
   consuming the share. Dibs cannot free it: escalate to the hub/cluster
   operator to free space or raise the quota.
3. If Dibs' own files dominate, look for leftover `.tmp-*` files (a write
   that crashed between create and rename; a live write lasts milliseconds).
   Take a backup first ([data-recovery.md](data-recovery.md#take-a-backup)),
   then rerun the pod above with `"readOnly":false` and the command
   `find /data -name '.tmp-*' -mmin +60 -print -delete`. Do not delete
   ideas, notifications or repo profiles to make room; ask the cluster
   operator to raise the quota instead.
4. Never delete the `dibs-data-rwx` PVC or the `dibs-fss-pv` volume.
5. Verify: `/readyz` returns `ok`, a write through the UI succeeds, and the
   5xx `metrics http` log lines stop. Record the `du` and `df` figures in the
   tracking issue so the next check in [slo.md](slo.md#storage-headroom) has
   a baseline.

## 9. Auto-rollout alerts

For `DibsAutodeployJobFailed`, `DibsAutodeploySuspended` and
`DibsAutodeployStale`. Like `DibsPodRestarting` these need kube-state-metrics
in the cluster. The `dibs-autodeploy` CronJob is the only mechanism that
moves the digest pinned on `main` into the cluster
([deploy/README.md](../deploy/README.md), "Automatic rollouts"). While it
stalls, the service itself stays healthy — `/healthz` keeps reporting the old
version and no request-based alert fires.

1. See what the pipeline last did:

   ```sh
   kubectl -n dibs get cronjob dibs-autodeploy
   kubectl -n dibs get jobs --sort-by=.metadata.creationTimestamp
   kubectl -n dibs logs job/dibs-autodeploy-<timestamp>
   ```

2. `DibsAutodeployJobFailed`: first check whether the run got as far as the
   cluster. If the job log has neither a `backup verified:` line nor a
   `rollback:` line, it died before applying anything: **do not roll back**,
   which would move a healthy Deployment to an older release. No pin is
   marked failed and no issue is filed, so every later run tries again. Fix
   what the log names:

   - `cannot resolve` or `cannot fetch`: the job cannot reach GitHub.
   - `backup:`, or a `tar`, `sha256sum` or `No space left on device` error:
     the pre-rollout backup failed. For a missing `ideas/index.json`, see
     [data-recovery.md](data-recovery.md). Old backups are pruned only after a
     new one verifies, so a full `dibs-backups` volume stays full until you
     copy off and delete the oldest `dibs-data-*` files from a one-off pod
     that mounts that claim.
   - a rejected pin or manifest (`pin is not`, `unexpected shape`,
     `server-side dry run rejected`): fix `deploy/` on `main`.

   Then delete the failed Jobs (`kubectl -n dibs delete job <name>`) to clear
   the alert.

   If the log has `backup verified:` but ends with neither `rolled out` nor
   `rollback:`, or the log is gone, the run may have stopped mid-apply:
   compare the live image with the pin in `deploy/deployment.yaml` and check
   `kubectl -n dibs rollout status deploy/dibs` before changing anything.

   If the job logs say the rollout failed, the run
   already tried to roll the Deployment back to the previous image (the image
   only) and annotated the digest with
   `dibs.hivecommons.dev/autodeploy-failed-image`, so every later run skips
   it — production stays on the old image until the pin is reverted or
   replaced. Whatever the `rollback:` log line ended with (`manual rollback
   needed`, `manual action needed`, or a verified rollback), restore the
   Deployment with
   [release-rollback.md, Roll back](release-rollback.md#3-roll-back). It is
   still mid-rollout — and later runs skip new pins as `deployment not
   steady` — only when that line says the previous image did not finish
   rolling out, or `kubectl -n dibs rollout status deploy/dibs` does not
   finish; a `manual action needed` line about health means the old image is
   already serving but `/healthz` does not report its version. Read the
   failure reason in the job logs (the run also tries to
   file an `auto-rollout` issue, best effort and only when the token Secret
   exists). Follow [release-rollback.md](release-rollback.md), then fix the
   pin; the retry and pause commands are in
   [deploy/README.md](../deploy/README.md), "Pause, retry, disable". The
   alert clears only when the failed Job object is deleted — it is kept
   until five newer failed Jobs evict it — so delete it once the pin is
   fixed, or expect the alert to stay on.
3. `DibsAutodeploySuspended`: someone suspended the CronJob. If deliberate
   (a release freeze), acknowledge the alert for that window; otherwise
   un-suspend it with the `kubectl patch cronjob` command in
   [deploy/README.md](../deploy/README.md), "Enable", and watch the next run
   complete.
4. `DibsAutodeployStale`: no run has completed in over an hour, the CronJob
   is missing entirely, or kube-state-metrics stopped scraping it. Check
   that the CronJob exists and shows `SUSPEND=False` with a recent
   `LAST_SCHEDULE_TIME`; jobs that are created but never complete point at
   the job itself (image pull, RBAC, or a stale script ConfigMap — the job
   never updates itself, so re-apply it after `autodeploy.sh` changes; see
   [deploy/README.md](../deploy/README.md), "Enable"). A suspended CronJob
   also trips this once its last success ages out.
5. These alerts see Job outcomes, not rollout outcomes: a run that exits 0
   without rolling out (pin already failed and skipped, deployment paused
   with `autodeploy-pause`, or not steady) still counts as a completed run
   for `DibsAutodeployStale`. The skip-forever state is covered by
   `DibsAutodeployJobFailed` staying on. A pause by annotation raises no
   alert (`DibsAutodeploySuspended` only sees a suspended CronJob), so check
   for a leftover one with
   `kubectl -n dibs get deploy/dibs -o jsonpath='{.metadata.annotations}'`.
   Nothing yet compares the running version with
   the digest pinned on `main` as a query — when in doubt, check `/healthz`
   against the pin in `deploy/deployment.yaml`.

## 10. Idea moderation queue

No alert covers this. Every new idea, and every idea whose author edits its
title, body or tags, is `pending` and hidden from everyone but its author and
admins until an admin approves it. `/readyz` stays `ok` while ideas wait.

With metrics on, `dibs_moderation_queue_ideas` counts the `pending` and
`flagged` ideas, and
`time() - dibs_moderation_oldest_pending_timestamp_seconds` is how long the
longest-untouched pending idea has sat. An edit or visibility change restarts
that idea's clock, so read it as a lower bound on the wait.

1. Check that there is an admin:
   `kubectl -n dibs logs deploy/dibs | grep 'no moderation admins configured'`
   prints a line when `DIBS_ADMINS` was empty at startup. The log may have
   rotated, so also check the Secret:
   `kubectl -n dibs get secret dibs-secrets -o jsonpath='{.data.DIBS_ADMINS}' | base64 -d`.
2. To set the list (comma-separated GitHub logins; this replaces it):

   ```sh
   kubectl -n dibs patch secret dibs-secrets --type merge \
     -p '{"stringData":{"DIBS_ADMINS":"<login1>,<login2>"}}'
   kubectl -n dibs rollout restart deploy/dibs
   ```

3. Review the queue as one of those logins. The admin API authenticates like
   the rest of the private API: the Hive Hub session cookie, or any
   hub-accepted bearer token (`Authorization: Bearer $(gh auth token)`).
   Dibs-issued agent tokens are scoped to the MCP endpoint and are rejected
   here. Put the session value in `HUB_SESSION` without leaving it in
   the shell history (`read -rs HUB_SESSION`), and never paste it into an issue:

   ```sh
   curl -fsS --cookie "hive_hub_user=$HUB_SESSION" \
     '<base>/api/admin/ideas?moderation=pending'
   ```

4. Read an idea (`GET <base>/api/ideas/{id}`), then decide with the
   `contentRev` the listing reported. `to` is `approved`, `flagged` or
   `rejected`; the author sees `reason` when flagged or rejected:

   ```sh
   curl -fsS --cookie "hive_hub_user=$HUB_SESSION" -H 'Content-Type: application/json' \
     -d '{"to":"approved","contentRev":<n>,"reason":""}' \
     '<base>/api/admin/ideas/<id>/moderate'
   ```

   A 409 means the author edited the idea after you listed it: list again.

## 11. Intake extraction failures

For `DibsIntakeExtractionFailing`. A document upload whose text cannot be
extracted is answered 400 `could not extract text from document`, so no 5xx
is counted and `/readyz` stays `ok` even when every upload fails — the first
signal without this alert is user reports. The counter separates the two
causes: `outcome="unparsable"` is the uploaded document (a user error, the
normal 400), `outcome="worker_error"` is the extraction worker itself —
timed out, killed on its memory budget, or a broken binary after a rollout.

1. Confirm the failure rate: `dibs_intake_extraction_total{outcome="worker_error"}`
   against the total for all outcomes, or in logs:
   `kubectl -n dibs logs deploy/dibs --since=1h | grep '"intake extraction worker failed"'`.
   Each line carries `ext`, `err` and `timed_out` (see section 1): `exit
   status 2`, `signal: killed`, `timed_out=true` or a start error (`no such
   file or directory`) across many uploads points at the worker, while
   `exit status 1` is usually an unreadable document — those land on
   `outcome="unparsable"`, do not raise this alert, and are the worker
   doing its job.
2. `signal: killed` means the worker exceeded its data budget
   (`workerDataBudget`, pkg/intake/worker.go). If the pod itself restarts
   too, follow [section 7](#7-pod-restart-alert) for how the pod limit and
   the worker budgets are sized together.
3. If failures began right after a rollout, follow
   [release-rollback.md](release-rollback.md): a broken worker binary is
   exactly the case where `/readyz` stays `ok` while every document upload
   fails.
4. As a stopgap only, extraction can run in the parent process by setting
   `DIBS_INTAKE_EXTRACT_WORKER=off` (an env entry in the `dibs-config`
   ConfigMap, then `kubectl -n dibs rollout restart deploy/dibs`). This
   trades the worker's memory isolation — a crafted document can then take
   down the whole pod (hivecommons/dibs#590) — so remove it once the
   rollout is fixed.

## 12. Notification drop alert

For `DibsNotificationsDropped`. In-app notifications (the navbar bell) are
written best-effort: when `notifications.json` cannot be persisted, the store
rolls the notification back and the recipient never receives it, while the
request that triggered it still returned 200. Before issue #826 the only
trace was a Warn line with no identifier.

1. Confirm the drops: `dibs_notifications_total{kind="<kind>",outcome="error"}`
   (the alert's `kind` label says which feed is affected: `match`, `offer`,
   `accepted`, `declined`, `issue` or `moderation`).
2. Find the affected ideas — the Warn lines carry the kind and idea ID:

   ```sh
   kubectl -n dibs logs deploy/dibs --since=1h \
     | jq -c 'select(.msg == "api adding notification failed" or .msg == "api adding match notification failed") | {kind, idea_id, err}'
   ```

3. Typical cause is the data volume: full (see
   [section 8](#8-data-volume-full)) or read-only after a bad rollout
   ([release-rollback.md](release-rollback.md)). `/readyz` can stay green: it
   probes the idea store's directory, not `notifications.json` itself.
4. Dropped notifications are not replayed — once the volume is writable
   again, confirm `outcome="error"` stops increasing, and tell the affected
   users what they missed (the idea IDs from step 2).

## 13. Store rollback alert

For `DibsStoreRollbackFailed`. Every store mutation writes the idea file
first and `index.json` second; when the index write fails, the store rewinds
its in-memory index and undoes the idea-file change so the error returned to
the client is truthful. That undo is best-effort, and the faulting data
volume that made the index write fail (EIO, ENOSPC, an NFS hiccup) is
exactly what makes the undo fail too. Since issue #856 such a double failure
is counted (`dibs_store_rollback_failures_total`) and marks the store
degraded: `/readyz` fails — so `DibsReadyzFailing` (critical) fires alongside
this alert — until the pod restarts and reconcile re-aligns memory with
disk.

1. Confirm with the counter and the Error lines, which carry the idea ID:

   ```sh
   kubectl -n dibs logs deploy/dibs --since=1h \
     | jq -c 'select(.msg == "store rollback failed") | {idea_id, err}'
   ```

2. What diverged: the in-memory index was rewound while the idea file on
   disk kept the change the client was told failed. A create whose undo
   failed resurfaces after the restart (reconcile adopts the orphaned
   file); a delete whose undo failed completes at the restart (reconcile
   prunes the index row whose file is gone); an update whose undo failed
   keeps the new content. Until then, `Get` answers from
   the divergent pair: `ErrNotFound` for the "failed" create, or the new
   content for the "failed" update.
3. Typical cause is the data volume — work
   [section 8](#8-data-volume-full) first; the same fault that broke the
   index write broke the rollback.
4. Recovery is a restart: `kubectl -n dibs rollout restart deploy/dibs`.
   Startup reconcile clears the degraded state. Afterwards check the ideas
   from step 2: a create the client retried may have left a duplicate, and
   an update or delete the client was told failed is now permanent.

## 14. Intake transcription failures

For `DibsIntakeTranscriptionFailing`. A failed speech-to-text transcription
is answered 502 `audio transcription failed`, which on a low-volume audio
path stays under `DibsHigh5xxRatio` (total 5xx above 0.5% of all traffic):
an STT outage — an expired `DIBS_STT_KEY` answering 401 to every request,
quota exhaustion answering 429, an upstream 5xx — takes voice intake fully
down while `/readyz` stays `ok` and no other alert fires. The counter
separates the causes: `outcome="upstream_error"` is the STT service
refusing or failing (answered 502), `outcome="transport_error"` is failing
to reach it at all — DNS, refused connection, the 5-minute `sttTimeout`
budget expiring (answered 500 via the generic intake internal error, which
already carries a `request_id`), and `outcome="unparsable"` is a 2xx body
that is not JSON (a proxy page; also answered 500).

1. Confirm the failure rate: `dibs_intake_transcription_total{outcome="upstream_error"}`
   against the total for all outcomes, or in logs:
   `kubectl -n dibs logs deploy/dibs --since=1h | grep '"intake transcription upstream error"'`.
   Each line carries the `status` the STT returned and a `req_id` the 502
   body echoed as `request_id` (see section 1), so a user report names
   exactly one line. A `status` of 401/403 across every attempt means the
   credential: check `DIBS_STT_KEY` in the deployed `dibs-secrets` Secret
   against the STT provider. 429 means quota or rate limit at the provider.
2. `transport_error` climbing instead means the URL or the network: check
   `DIBS_STT_URL` in the deployed `dibs-secrets` Secret, then probe it from your
   own machine (`curl -sS --max-time 5 -o /dev/null -w '%{http_code}\n' "$DIBS_STT_URL"`;
   any HTTP answer — even 404 — proves reachability). The pod image is
   distroless, so there is no shell to test from inside it.
3. With no `DIBS_STT_URL` configured the audio path is disabled by design
   (`POST /api/intake/config` reports `audio:false`) and nothing is
   counted; a config regression looks like the endpoint answering 501, not
   this alert.
4. Users can still submit ideas as text or documents while voice intake is
   down; there is no stopgap that restores transcription without the STT
   credential or network being fixed.

## 15. Leaked agent token, or a user who lost hub access

Agent tokens (`dibs_…`) never expire and are verified by Dibs itself, without
the hub, so removing someone from the hub does not cut off their tokens.
Revoke them here. The admin routes need an admin login (`DIBS_ADMINS`) and a
hub-accepted bearer token or session cookie; agent tokens are rejected on them.

1. List the user's tokens (no secrets are returned) and note the `id` of the
   leaked one, or of every one for an offboarded user:

   ```sh
   curl -fsS -H "Authorization: Bearer $(gh auth token)" \
     '<base>/api/admin/agent-tokens?owner=<login>'
   ```

2. Revoke each one (idempotent; takes effect on the next request):

   ```sh
   curl -fsS -X DELETE -H "Authorization: Bearer $(gh auth token)" \
     '<base>/api/admin/agent-tokens/<id>'
   ```

3. Confirm: the listing shows `revokedAt`, and the client now fails with
   `auth: not authenticated`. Review the user's recent ideas in the moderation
   queue (section 10) for anything submitted with the leaked token; `lastUsed`
   in the listing shows when it was last seen.
4. Owners can revoke their own tokens with `DELETE /api/agent-tokens/{id}`.

A revocation is only guaranteed once a single pod remains. During a two-pod
window (a rollout overlap, or the drain procedure in
[deploy/README.md](../deploy/README.md)), the pod that did not handle the
revoke still verifies the token from its in-memory copy, and its next persist
of `agent-tokens.json` (any mint, or the hourly `lastUsed` bump of another of
the owner's tokens) restores the revoked record on disk. Confirm the old pod
is gone before closing the incident.
