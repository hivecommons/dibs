# Deploying Dibs at dibs.hivecommons.dev

Plain Kubernetes manifests — no helm. The existing production service is
updated through the reviewed pin and auto-rollout process below; merging a
pin is not a rollout by itself. The first pinned rollout
([#558](https://github.com/hivecommons/dibs/issues/558)) was completed on
2026-11-17 and its handoff is kept in [rollout-558.md](rollout-558.md) as a
record.

For a new installation, apply in order:

```sh
kubectl apply -f deploy/namespace.yaml
kubectl apply -f deploy/pvc.yaml
kubectl apply -f deploy/configmap.yaml
kubectl apply -f deploy/secret.yaml      # fill in real values first (see below)
kubectl apply -f deploy/deployment.yaml
kubectl apply -f deploy/pdb.yaml
kubectl apply -f deploy/service.yaml
kubectl apply -f deploy/ingress.yaml
kubectl apply -f deploy/legacy-redirect.yaml  # only where dibs.kubestellar.io redirects via the hub
```

`deploy/backup-pod.yaml` is the manual backup helper from
[data recovery](../runbooks/data-recovery.md), not part of the apply list.
Neither is `deploy/index-reset-job.yaml`, the one-off Job the
[drain procedure](#node-drains-and-voluntary-disruption) uses to rebuild
`ideas/index.json`.

## Prerequisites

1. **DNS**: a `dibs.hivecommons.dev` A/CNAME record pointing at the cluster's
   ingress load balancer (same target as `hive.hivecommons.dev`). The legacy
   `dibs.kubestellar.io` host is now a permanent redirect to
   `dibs.hivecommons.dev` (hivecommons/hive#5925, done).
2. **cert-manager** with a `letsencrypt` ClusterIssuer (the ingress requests
   the TLS cert via the `cert-manager.io/cluster-issuer` annotation; adjust
   the issuer name in `ingress.yaml` if yours differs).
3. **Image**: `ghcr.io/hivecommons/dibs` is published automatically by the
   `docker.yml` workflow on every push to `main` whose CI run is green (tags
   `latest` + commit sha). Production uses the reviewed immutable image-index
   digest in `deployment.yaml`; record its source sha and validation evidence
   when updating the pin. Never deploy `latest` to production.
4. **Hub session sharing**: Dibs authenticates by validating the hub's
   `hive_hub_user` session cookie, so Dibs and the hub must share a
   registrable domain — the hub scopes the cookie to `.hivecommons.dev`, and
   a browser will not send it to a host outside that scope. This is why Dibs
   is served at `dibs.hivecommons.dev` and why the legacy host is a redirect
   rather than serving the app (hivecommons/hive#5925).

## Weekly production image review

Until [automatic rollouts](#automatic-rollouts) are enabled, production
image updates are a reviewed, operator-executed handoff. Once enabled, the
review below happens on the bot pin-bump PR instead, and merging it is the
deployment decision.

- **Cadence:** review every Monday (UTC). Important fixes may be reviewed
  out of cycle.
- **Owner:** @clubanderson is the release-review coordinator and operator
  contact.
- **Deferral:** a review may defer deployment with a reason and the next
  review date. A deadline is not permission to deploy.
- **Where to record:** post each week's record on tracking issue
  [#567](https://github.com/hivecommons/dibs/issues/567), where the
  auto-rollout job also reports successful rollouts. Do not mark a field complete unless it has
  been verified; operator-only fields (running version, previous image,
  backup, rollout result) are confirmed by the operator.
- **Related work:** the one-time stale-production rollout was completed
  in [#558](https://github.com/hivecommons/dibs/issues/558).

### Candidate gates

1. Use an exact commit on `main` that is green for CI, for Go Security (a
   separate workflow, check it separately) and for Docker publication.
2. Resolve the published multi-architecture digest (`linux/amd64` and
   `linux/arm64`) and use the immutable
   `ghcr.io/hivecommons/dibs@sha256:...` reference as the production pin,
   recording its source commit. Never pin `:latest` or another floating tag.
3. Review the actual persistence changes between the running version and the
   candidate (not just commit titles) and assess rollback compatibility; see
   [data recovery](../runbooks/data-recovery.md).
4. Keep the previous deployed image/digest and a verified data backup before
   the operator proceeds, per
   [release rollback](../runbooks/release-rollback.md) and
   [data recovery](../runbooks/data-recovery.md).
5. Pin changes to `deploy/deployment.yaml` go through a normal reviewed PR
   with OWNERS review and CI; no automatic merges.

### Review / handoff record

```text
Review date (UTC) / coordinator:
Running version (/healthz) and previous image/digest:   (operator-confirmed)
Candidate commit:
Immutable digest (amd64 + arm64): ghcr.io/hivecommons/dibs@sha256:...
Evidence: CI / Go Security / Docker publication (links):
Persistence changes vs running version and rollback assessment:
Backup requirement / verified backup:                   (operator-confirmed)
Disposition: deploy | defer (reason, next review date):
Operator rollout result: /healthz expected version, /readyz, or rollback:
```

## Automatic rollouts

Every change flows: merge to `main` -> CI -> `docker.yml` publishes the image
-> `pin-bump.yml` opens or updates **one** bot PR (`bot/pin-bump`) repinning
`deployment.yaml` to that image's digest -> review + CI -> merge -> the
in-cluster `dibs-autodeploy` CronJob rolls it out.

**Pull-based, in-cluster.** No cluster credential lives in GitHub. The
CronJob (`deploy/autodeploy/`) reads the public repository and acts through
the `dibs-autodeploy` ServiceAccount, whose Role can only get/patch (and
watch, by name) the `dibs` Deployment and Ingress in this namespace. It
triggers on the **pinned digest on `main`**, not on every published image, so
the reviewed pin PR stays the release gate (a GitHub Actions deploy job with
OIDC would also need the cluster API reachable from GitHub and a
cluster-side trust for GitHub's issuer; this avoids both).

Each run (every 10 minutes, `concurrencyPolicy: Forbid`):

1. Resolves `main`, fetches `deploy/deployment.yaml` and `deploy/ingress.yaml`
   at that exact commit and validates them: one `ghcr.io/hivecommons/dibs@sha256:`
   pin with a `# main <full sha>` line above it, fixed kinds, names and
   namespace, no ServiceAccount or token on the app pod, ingress backends only
   `dibs`, and a server-side dry run.
2. Does nothing if the live image already matches, the Deployment is annotated
   `dibs.hivecommons.dev/autodeploy-pause=true`, it is scaled to zero or
   mid-rollout, or this digest already failed
   (`dibs.hivecommons.dev/autodeploy-failed-image`).
3. Backs up `/data` (read-only mount) to the `dibs-backups` volume, verifies
   every file's checksum against the tar, and keeps the newest
   `BACKUP_RETENTION_COUNT` (default 30) backups. A failed backup stops the run.
4. Records the previous image (`dibs.hivecommons.dev/autodeploy-previous-image`),
   applies both manifests, waits for `rollout status`, then requires `/healthz`
   to report the pinned sha and `/readyz` to return 200, three times in a row.
5. On failure, sets the image back to the previous one, verifies it,
   marks the digest failed, and opens or updates a single open issue
   labelled `auto-rollout` (needs the optional token below). On success it
   comments on [#567](https://github.com/hivecommons/dibs/issues/567) and
   closes any open `auto-rollout` issue.

Only `deployment.yaml` and `ingress.yaml` are applied. Changes to the
ConfigMap, Service, PVCs or Secrets are applied by hand before the pin PR
merges (the bot PR flags `deploy/` changes). Pin PRs also flag changes in
the persistence packages for the review in
[candidate gates](#candidate-gates).

Settings (CronJob env, all with defaults in `autodeploy.sh`):
`BACKUP_RETENTION_COUNT` (30), `REPORT_ISSUE` (567), `DRY_RUN` (false),
`ROLLOUT_TIMEOUT` (300s), `HEALTH_TIMEOUT_SECONDS` (180),
`HEALTH_INTERVAL_SECONDS` (10), `HEALTH_REQUIRED_SUCCESSES` (3),
`BACKUP_VOLATILE_FILES` (`repo-news.json rate-limits.json agent-tokens.json`:
a cache, the rate-limit counters, and the hashed agent credentials, which the
app rewrites often, so their checksums may change during the copy).

**Pin-bump PR checks.** `pin-bump.yml` opens and pushes the bot PR with a
GitHub App installation token when the repository secrets `GH_APP_ID` and
`GH_APP_PRIVATE_KEY` are both set; the App needs Contents and Pull requests
write on this repository. The PR then runs the required checks like any other
PR. Without those secrets it falls back to `GITHUB_TOKEN`. GitHub then holds
the PR's `pull_request` runs for approval (the actor is `github-actions[bot]`),
and runs dispatched on `bot/pin-bump` do not count toward the PR's required
checks ([#698](https://github.com/hivecommons/dibs/issues/698)). So the
workflow approves the held runs on the head it just pushed
(`hack/pin-bump-approve-runs.sh`), and its run fails if it cannot; a
maintainer then approves them from the PR's Checks tab. The App secrets remain
the preferred setup.

### Enable (after the first manual rollout is live)

The CronJob ships `suspend: true`. With the production context selected:

```sh
kubectl apply -f deploy/autodeploy/rbac.yaml -f deploy/autodeploy/pvc.yaml
kubectl -n dibs create configmap dibs-autodeploy-script \
  --from-file=autodeploy.sh=deploy/autodeploy/autodeploy.sh \
  --dry-run=client -o yaml | kubectl apply -f -
# Optional, for failure issues: a fine-grained token limited to
# hivecommons/dibs with Issues read/write only.
kubectl -n dibs create secret generic dibs-autodeploy-github --from-literal=GITHUB_TOKEN=<token>
kubectl apply -f deploy/autodeploy/cronjob.yaml          # still suspended

# One supervised run: the cluster is already at the pin, so it must log "in sync".
kubectl -n dibs create job --from=cronjob/dibs-autodeploy dibs-autodeploy-check
kubectl -n dibs wait --for=condition=complete job/dibs-autodeploy-check --timeout=300s
kubectl -n dibs logs job/dibs-autodeploy-check
kubectl -n dibs delete job dibs-autodeploy-check

kubectl -n dibs patch cronjob dibs-autodeploy -p '{"spec":{"suspend":false}}'
```

Re-run the `create configmap ... | kubectl apply` line whenever
`autodeploy.sh` changes on `main`. The job never updates itself.

### Pause, retry, disable

```sh
kubectl -n dibs annotate deploy/dibs dibs.hivecommons.dev/autodeploy-pause=true --overwrite   # pause
kubectl -n dibs annotate deploy/dibs dibs.hivecommons.dev/autodeploy-pause-                   # resume
kubectl -n dibs annotate deploy/dibs dibs.hivecommons.dev/autodeploy-failed-image-            # retry a failed pin
kubectl -n dibs patch cronjob dibs-autodeploy -p '{"spec":{"suspend":true}}'                  # disable
```

After an automatic rollback, `main` still pins the failed digest. Revert or
replace the pin in a PR. Until then the job skips that digest, but a manual
`kubectl apply -f deploy/deployment.yaml` would roll it out again.

## Node drains and voluntary disruption

`deploy/pdb.yaml` is a `PodDisruptionBudget` with `minAvailable: 1`. In the
steady state (one replica) it blocks every voluntary eviction — `kubectl
drain`, cluster upgrades, node replacement, node-autoscaler consolidation —
so routine maintenance cannot silently delete the only pod and take the
service to zero; `DibsDown` would fire only after the fact. The gap between
the rollout strategy (`maxUnavailable: 0`, which only covers rollouts) and
node maintenance is closed by making the drain go through the same
two-pod overlap a rollout performs — but the overlap is neither as brief
nor as safe as a rollout's.

A rollout terminates the old pod as soon as the new one is Ready. In the
drain procedure below, both pods serve traffic and write to `/data` from
step 2 (scale to 2) until the step-5 restart has completed — the whole
drain plus the restart itself: the restart is a RollingUpdate too
(`maxSurge: 1` / `maxUnavailable: 0`, [deployment.yaml](deployment.yaml)),
so its new pod loads the stores while the old one is still serving. Each
pod loads its JSON stores into memory at startup only and rewrites whole
files from its own copy, so during that window:

- an idea created on one pod is "not found" on the other, and the other
  pod's next index rewrite drops its row from `ideas/index.json` (the idea
  file itself survives and is re-adopted at the next start);
- concurrent changes to the same idea on the two pods (an offer on one, a
  decision or settlement on the other) overwrite each other: each pod
  read-modify-writes the whole idea file under its own in-process lock,
  and the last writer wins — no restart can repair the losing side;
- an idea made private on one pod stays public in the other pod's
  listings: it filters on its in-memory index row while reading the body
  from the file, and if it then rewrites `ideas/index.json` the row stays
  public on disk, because reconcile never corrects an existing row (the
  index rebuild in step 5 below repairs this one);
- writes to `notifications.json`, `repos.json`, `repo-news.json`,
  `repo-history.json` and `agent-tokens.json` from one pod can be
  overwritten by the other; the background syncs rebuild the hub- and
  GitHub-derived parts once the window closes, but not owner-edited
  registry fields or notifications (see the closing notes). For
  `agent-tokens.json` the dangerous direction is a revocation: a token
  revoked on one pod is still verified by the other, whose next persist
  of the file (any mint, or the hourly `lastUsed` bump of another of
  the owner's tokens) restores the revoked record on disk — a
  revocation is only guaranteed once a single pod remains
  (runbooks/incident-response.md, section 15);
- each pod counts per-ideator rate limits in its own memory and overwrites
  the other's `rate-limits.json`, so attempts made during the window may go
  uncounted; the budgets are correct again once one pod remains;
- a chunked voice recording can fail, because its session lives in one
  pod's memory and later chunks may reach the other pod.

Schedule the drain for a window with **no user traffic** — from step 2
until the step-5 rollout status succeeds, not just until step 4. Reads
count too: the first view of an idea's suggestions persists its match
caches and rewrites `ideas/index.json` (`GET /api/ideas/{id}/matches`;
later views rewrite it only when a repo's profile has changed), so
closing the window to mutations alone is not enough. The window is not
fully quiet even with no users: each pod's background hub-registry sync
persists `repos.json` from its own in-memory copy every 5 minutes, so
that file can still be cross-overwritten (see the closing notes for
what recovers). Or use the budgeted-outage alternative below, which
never runs two pods.

To drain a node running Dibs:

```sh
# 1. Pause auto-rollout: applying deployment.yaml mid-drain would reset
#    replicas to 1 (see "Automatic rollouts" above for what the annotation does).
kubectl -n dibs annotate deploy/dibs dibs.hivecommons.dev/autodeploy-pause=true --overwrite
# 2. Scale to 2 and wait until the second pod is Ready. The RWX volume lets
#    both pods mount /data at once — and both serve and write for the whole
#    window, unlike a rollout (see the data-loss notes above).
kubectl -n dibs scale deploy/dibs --replicas=2
kubectl -n dibs rollout status deploy/dibs --timeout=180s
# 3. Drain. The PDB now admits one eviction at a time; each replacement pod
#    must be Ready on another node before the next is evicted. The pod uses
#    an emptyDir for /tmp, so --delete-emptydir-data is needed.
kubectl drain <node> --ignore-daemonsets --delete-emptydir-data
# 4. Back to the single-replica steady state.
kubectl -n dibs scale deploy/dibs --replicas=1
kubectl -n dibs rollout status deploy/dibs --timeout=180s
# 5. Rebuild the index, then restart the surviving pod once. Deleting
#    ideas/index.json makes the restarting pod re-adopt every idea file,
#    which restores each idea's visibility from its file (a row left
#    public by the other pod is otherwise never corrected) and re-adopts
#    idea files whose index rows were dropped. The Dibs image is
#    distroless — no shell, no rm (runbooks/data-recovery.md notes the
#    same for tar) — so the deletion runs in deploy/index-reset-job.yaml,
#    a one-off busybox Job mounting the data claim writable, the
#    write-side sibling of backup-pod.yaml (same pinned image and
#    security context). Keep the window closed to user traffic until
#    the rollout status succeeds: the restart's new pod loads the
#    stores while the old one is still serving, and anything the old
#    pod persists — a mutation, or just a user viewing an idea's
#    suggestions — rewrites ideas/index.json from its stale memory.
#    The wait bails out on a failed or timed-out Job on purpose: the
#    restart must not run until the reset is confirmed complete, or the
#    visibility repair silently never happens. Then resume
#    auto-rollout.
kubectl -n dibs apply -f deploy/index-reset-job.yaml
kubectl -n dibs wait --for=condition=complete job/dibs-index-reset --timeout=120s \
  || { echo "index-reset job did not complete — not restarting; inspect it (kubectl -n dibs describe job dibs-index-reset) before re-running" >&2; exit 1; }
kubectl -n dibs delete job dibs-index-reset
kubectl -n dibs rollout restart deploy/dibs
kubectl -n dibs rollout status deploy/dibs --timeout=180s
kubectl -n dibs annotate deploy/dibs dibs.hivecommons.dev/autodeploy-pause-
```

Scale back down promptly: the JSON store is single-writer and
[rollout-558.md](rollout-558.md) rules out extra steady-state replicas for
it. The two-pod window is a handoff, not a locking mechanism: it needs
the no-traffic window stated above, and it does not close at step 4 —
the step-5 restart overlaps two pods the same way. The step-5 rebuild
re-adopts idea files whose index rows were dropped and restores each
idea's visibility from its file, but it cannot repair the losing side of
two concurrent changes to the same idea, owner-edited registry fields in
`repos.json` (accepting ideas, topics, appetite, ticker symbols), or
`notifications.json`.
The rest of the cross-overwritten stores recovers on its own once the
window closes: the hub sync re-merges the hub-sourced half of
`repos.json`, the history backfiller refetches `repo-history.json` from
GitHub, and the news generator regenerates `repo-news.json`.

If scaling to 2 is not possible and the maintenance must proceed, the
alternative is a deliberate, scheduled outage: temporarily patch the budget
to `minAvailable: 0`, drain, then restore the manifest:

```sh
kubectl -n dibs patch pdb dibs -p '{"spec":{"minAvailable":0}}'
# ... drain and maintain ...
kubectl apply -f deploy/pdb.yaml
```

Such an outage consumes the error budget ([slo.md](../runbooks/slo.md):
about 3.6 h per 30 days at 99.5%). Record the window and its length in the
tracking issue, and treat an overrun like any incident
([incident-response.md](../runbooks/incident-response.md)). Do not delete
the PDB to force a drain through.

## Environment variables

| Variable | Source | Default | Purpose |
| --- | --- | --- | --- |
| `DIBS_ADDR` | ConfigMap | `:8080` | Listen address |
| `DIBS_BASE_PATH` | ConfigMap | `/` | URL prefix (root on the subdomain) |
| `HUB_URL` | ConfigMap | `https://hive.hivecommons.dev` | Hub origin for auth + registry sync |
| `DIBS_METRICS_ADDR` | ConfigMap | unset (off); `:9090` in `configmap.yaml` | Internal Prometheus `/metrics` listener |
| `DATA_DIR` | ConfigMap | `/data` | JSON store root (backed by the PVC) |
| `DIBS_LLM_BASE_URL` | Secret (optional) | unset | litellm gateway; unset ⇒ deterministic fallback matcher |
| `DIBS_LLM_API_KEY` | Secret (optional) | unset | Gateway API key |
| `DIBS_LLM_MODEL` | Secret (optional) | `gpt-4o-mini` | Model name sent to the gateway; the gateway must route it (or an alias for it) |
| `DIBS_GITHUB_TOKEN` | Secret (optional) | unset | **Legacy mode only**: when set, Dibs opens the credited issue server-side on accept. Unset (default), the ideator files a prefilled GitHub issue themselves. Also authenticates the GitHub lookup that verifies a confirmed issue URL (anonymous otherwise) |
| `DIBS_ADMINS` | Secret (optional) | unset | Comma-separated, case-insensitive GitHub logins granted admin access (idea-moderation endpoints); unset ⇒ nobody can approve ideas, so every new idea stays `pending` (see the [moderation-queue runbook](../runbooks/incident-response.md#10-idea-moderation-queue)) |
| `DIBS_CLANKER_MARKERS` | ConfigMap (optional) | `hive: agent=,hivecommons-hive[bot],kubestellar-hive[bot]` | Comma-separated, case-insensitive markers matched against PR branch/labels/body/author to classify agent activity |
| `DIBS_RATE_CREATE_PER_HOUR` / `DIBS_RATE_CREATE_PER_DAY` | ConfigMap (optional) | `5` / `20` | Per-ideator budget for new ideas (web, API and MCP `submit_idea` combined), per rolling hour / 24 h; `0` = unlimited |
| `DIBS_RATE_INTAKE_PER_HOUR` / `DIBS_RATE_INTAKE_PER_DAY` | ConfigMap (optional) | `10` / `30` | Per-ideator budget for document/audio uploads and voice recordings, per rolling hour / 24 h; `0` = unlimited |
| `DIBS_RATE_REFINE_PER_HOUR` / `DIBS_RATE_REFINE_PER_DAY` | ConfigMap (optional) | `10` / `30` | Per-ideator budget for AI refinements, per rolling hour / 24 h; `0` = unlimited |
| `DIBS_RATE_EDIT_PER_HOUR` / `DIBS_RATE_EDIT_PER_DAY` | ConfigMap (optional) | `20` / `60` | Per-ideator budget for edits to an idea's title or body, per rolling hour / 24 h; `0` = unlimited |
| `DIBS_RATE_AGENT_TOKEN_PER_HOUR` / `DIBS_RATE_AGENT_TOKEN_PER_DAY` | ConfigMap (optional) | `10` / `30` | Per-ideator budget for agent tokens minted over `/api/agent-tokens`, per rolling hour / 24 h; revoking is never limited; `0` = unlimited |
| `DIBS_RATE_REGISTER_PER_HOUR` / `DIBS_RATE_REGISTER_PER_DAY` | ConfigMap (optional) | `3` / `10` | Per-ideator budget for repo self-registrations, per rolling hour / 24 h; `0` = unlimited |
| `DIBS_INTAKE_MAX_MB` | ConfigMap (optional) | `25` | Max upload size (MB) accepted for idea-intake file uploads (a non-positive or non-integer value is ignored with a warning log and `25` applies). `ingress.yaml` pins `nginx.ingress.kubernetes.io/proxy-body-size: "30m"` to stay above this cap; raise both together or ingress-nginx returns 413 first |
| `DIBS_INTAKE_EXTRACT_WORKER` | ConfigMap (optional) | _(on)_ | Set to `off` to extract uploaded documents in-process instead of in a memory-limited, time-limited child worker (not recommended) |
| `DIBS_STT_URL` | Secret (optional) | unset | Speech-to-text gateway; unset ⇒ voice/audio idea submission disabled |
| `DIBS_STT_KEY` | Secret (optional) | unset | API key for the STT gateway |
| `DIBS_STT_MODEL` | Secret (optional) | `whisper-1` | Model name sent to the STT gateway; the gateway must route it (or an alias for it) |
| `REPOS_SEED_FILE` | — (optional) | unset | Static repo-registry seed for dev/demo |

The legacy `IDEATE_*` names (the product's pre-rename prefix) are still
honored as fallbacks for every `DIBS_*` variable.

Create the secret with real values instead of applying the placeholder:

```sh
kubectl -n dibs create secret generic dibs-secrets \
  --from-literal=DIBS_LLM_BASE_URL=https://... \
  --from-literal=DIBS_LLM_API_KEY=sk-... \
  --from-literal=DIBS_GITHUB_TOKEN=ghp_...   # optional; legacy server-side issue creation
```

## Notes

- The container runs as non-root (distroless `nonroot`, uid 65532) with a
  read-only root filesystem; only `/data` (the PVC) and `/tmp` (an
  `emptyDir`, for in-progress voice recordings) are writable.
- Single replica: the JSON file store is single-writer by design. The PVC is
  `ReadWriteMany` (OCI FSS) so `RollingUpdate` (maxSurge=1, maxUnavailable=0)
  can overlap the old and new pods — rollouts are zero-downtime.
- Health/readiness: `GET /healthz` is a liveness-only check (process is up)
  returning `{"status":"ok","version":"<git sha>"}`. `GET /readyz` additionally
  verifies the `/data` store directory is accessible and writable, and that
  the store is not degraded by a failed rollback (which only a restart
  clears), returning 503 if not — this is what the readiness probe uses, so a pod is never
  routed traffic before (or after) its store dependency is usable.

## Metrics and alerts (optional)

Dibs serves bounded counters, histograms and gauges at `/metrics` (Prometheus
text format) on a separate internal listener, `DIBS_METRICS_ADDR` (`:9090`). The
Service exposes it as port `metrics`; the ingress only routes `http`, so the
endpoint is not reachable from the public host. Metrics:
`dibs_http_requests_total{method,route_group,status_class}`,
`dibs_http_request_duration_seconds{method,route_group,status_class}` (histogram, fixed buckets),
`dibs_background_job_runs_total{job,result}`,
`dibs_background_job_last_success_timestamp_seconds{job}`,
`dibs_match_llm_calls_total{op,outcome}`,
`dibs_intake_extraction_total{outcome}` (`ok`, `unparsable` for an unreadable document, `worker_error` for an extraction-worker failure),
`dibs_intake_transcription_total{outcome}` (`ok`, `upstream_error` for the speech-to-text service answering failure — an expired `DIBS_STT_KEY`, quota —, `transport_error` for failing to reach it, `unparsable` for a non-JSON 2xx body),
`dibs_notifications_total{kind,outcome}`,
`dibs_store_rollback_failures_total`,
`dibs_rate_limited_total{operation}`,
`dibs_moderation_queue_ideas{state}` (gauge, `state` is `flagged` or `pending`) and
`dibs_moderation_oldest_pending_timestamp_seconds` (gauge).

`dibs_notifications_total` counts in-app notification writes; `kind` is one
of the six feed kinds (`match`, `offer`, `accepted`, `declined`, `issue`,
`moderation`) and `outcome` is `ok` or `error`. An error outcome means the
notification was rolled back and the recipient never received it while the
request still succeeded — every series is emitted from process start (zero
when unseen), so `increase(dibs_notifications_total{outcome="error"}[10m])`
is the drop signal the `DibsNotificationsDropped` alert watches.

`dibs_store_rollback_failures_total` counts idea-file rollbacks after a
failed index write that could not restore the previous on-disk state
(issue #856). Each increment also marks the store degraded, so `/readyz`
fails until a restart reconciles memory with disk; the counter is emitted
from process start (zero when unseen), and
`increase(dibs_store_rollback_failures_total[10m])` is the signal the
`DibsStoreRollbackFailed` alert watches.

The two `dibs_moderation_*` gauges are read from the idea store on every
scrape, so they are right after a restart. Both are left out when the store
cannot be read, and the oldest-pending series is also left out when no idea is
pending, so a missing queue series means a failed read, not an empty queue.
The timestamp is the last change to the longest-untouched pending idea; an
edit or visibility change restarts that idea's clock.

`deploy/monitoring/` holds a `ServiceMonitor` and a `PrometheusRule`. They
need the Prometheus Operator CRDs and are deliberately not part of the apply
list above:

```sh
kubectl apply -f deploy/monitoring/
```

The ServiceMonitor endpoint sets `honorLabels: true` to preserve the `job`
label from `dibs_background_job_*` metrics, so background-job alerts and
dashboard panels retain job identity (without it, Prometheus would rewrite
the exporter's `job` label to `exported_job`).

A Grafana dashboard for the same metrics lives at
`docs/grafana/dibs-dashboard.json` (import it and pick your Prometheus data
source; no endpoint is baked in).
