# Runbook: rolling back a Dibs release

Use this when errors, restarts, or a failing `/readyz` began right after a
rollout. Roll back first, diagnose afterwards.

## How releases reach the cluster

The `docker.yml` workflow publishes `ghcr.io/hivecommons/dibs` to `latest` plus
the full commit sha after CI is green on `main`. `deploy/deployment.yaml`
uses a `RollingUpdate` with `maxSurge: 1` and `maxUnavailable: 0`, so the old
pod keeps serving until the new one is Ready. A release that never becomes
Ready therefore stalls instead of taking Dibs down; a release that becomes
Ready and then misbehaves needs the rollback below.

When [automatic rollouts](../deploy/README.md#automatic-rollouts) are
enabled, the `dibs-autodeploy` job rolls back by itself when the new pod does
not become Ready or `/healthz` does not report the pinned sha: it sets the
image back to the one recorded in the
`dibs.hivecommons.dev/autodeploy-previous-image` annotation, marks the digest
in `dibs.hivecommons.dev/autodeploy-failed-image`, and opens or updates an
`auto-rollout` issue. A release that passes those checks and misbehaves later
needs the manual steps below.

The automatic rollback reverts the image only. Other `deploy/deployment.yaml`
changes from the failed release (limits, probes, env, volumes) stay applied. If
one of them caused the failure, the rollback does not finish either (the issue
or job log says the previous image did not finish rolling out), and the
unfinished rollout makes every later run skip new pins as `deployment not
steady`, without failing. Follow [Roll back](#3-roll-back) even though the old
pod is still serving.

For either case, **pause the job first**
(`kubectl -n dibs annotate deploy/dibs dibs.hivecommons.dev/autodeploy-pause=true --overwrite`)
so it cannot roll the bad pin forward again, then revert the pin in a PR.

Without automatic rollouts, release candidates are reviewed weekly and handed to an operator; see
[Weekly production image review](../deploy/README.md#weekly-production-image-review)
for the cadence and the handoff record (including the previous image/digest
to roll back to).

## 1. Confirm the rollout is the cause

```sh
kubectl -n dibs rollout status deploy/dibs --timeout=60s
kubectl -n dibs rollout history deploy/dibs
kubectl -n dibs get deploy/dibs -o jsonpath='{.spec.template.spec.containers[0].image}{"\n"}'
curl -fsS <base>/healthz   # reports the running `version`
```

Compare the start of the errors with the rollout time. If they do not line up,
return to [incident-response.md](incident-response.md).

## 2. Check for data changes first

If the release touched the store format (`ideas/`, `index.json`, notifications,
repo profiles), take a backup before rolling back, per
[data-recovery.md](data-recovery.md). Older code may fail to read newer files,
or, worse, read them and drop the fields it does not know when it writes them
back.

### Rolling back past idea moderation

Images built before `b55fda9`
([#797](https://github.com/hivecommons/dibs/pull/797)) know nothing about
moderation. While one runs:

- Public ideas are publicly listed whatever their moderation state, including
  `pending`, `flagged` and `rejected` ones.
- Any idea it rewrites loses `moderationState`, `contentRev` and `reviews`. A
  newer image reads a record with no state as `approved`, so after you roll
  forward a rejected idea can be approved, with no audit trail.
- Ideas created then have no state and are also read as `approved`, without
  review.

Images built before `697c52b`
([#791](https://github.com/hivecommons/dibs/pull/791)) also do not enforce the
`DIBS_RATE_*` budgets.

Fix forward if you can. If you must roll back past `b55fda9`, first take a
backup, extract it as in [data-recovery.md](data-recovery.md#take-a-backup)
(into `v/`), and list the ideas that are not approved:

```sh
grep -E '"moderationState": "(pending|flagged|rejected)"' v/ideas/*.json > not-approved.txt
```

After rolling forward, an admin (`DIBS_ADMINS`) compares that list with
`GET /api/admin/ideas?moderation=approved` and, for each idea on both, sends
`POST /api/admin/ideas/{id}/moderate` with `"to": "flagged"` and the
`contentRev` the listing reports. An `approved` idea cannot move directly to
`pending` or `rejected`: flag it first, then reject it if it was rejected.
Also review, and flag where needed, every idea whose `createdAt` or `updatedAt`
is later than the backup (the UTC time in `dibs-data-<TS>.tar`), whether or not
it is on the list. The old image does not return an edited idea to `pending`,
so an `approved` idea edited while it ran stays approved with unreviewed
content. The admin listing has no body; read it with `GET /api/ideas/{id}`.

## 3. Roll back

Preferred: return to the last good ReplicaSet. Name its revision; do not run a
bare `rollout undo`. After an automatic rollback (`kubectl set image`), the
revision before the current one is the failed release, so a bare `undo` would
deploy it again.

```sh
kubectl -n dibs rollout history deploy/dibs
# Inspect candidates until the image is the last known-good one and the rest of
# the template predates the bad release.
kubectl -n dibs rollout history deploy/dibs --revision=<n>
kubectl -n dibs rollout undo deploy/dibs --to-revision=<n>
# Only with automatic rollouts enabled: `undo` replaces the Deployment's
# annotations with the ones saved on the old ReplicaSet, which can drop the
# pause, so set it again before waiting on the rollout.
kubectl -n dibs annotate deploy/dibs dibs.hivecommons.dev/autodeploy-pause=true --overwrite
kubectl -n dibs rollout status deploy/dibs --timeout=120s
```

Neither `rollout undo` nor the automatic rollback touches the Ingress, which
the job applies together with the Deployment. If the bad release changed
`deploy/ingress.yaml`, apply the copy from the last good commit:

```sh
git show <good-commit>:deploy/ingress.yaml | kubectl apply -f -
```

Reverting the pin alone does not finish the recovery either: the job applies
the whole `main` copy of `deploy/deployment.yaml` and `deploy/ingress.yaml`,
and the pin-bump workflow rewrites only the image line, so the next bump
reapplies a bad probe, env, limit or Ingress rule that is still on `main`.
Revert or fix the offending manifest change on `main` before removing the
pause (step 5). A bad Ingress can go unnoticed after that, because the job
checks `/healthz` and `/readyz` through the in-cluster Service, not the
public host.

If the manifest uses `:latest`, `rollout undo` reverts only the pod template
and may pull the same moving tag again. Pin the last known-good commit sha
instead (find it from the previous `version` in `/healthz`, the release
history, or the green `main` commits):

```sh
kubectl -n dibs set image deploy/dibs dibs=ghcr.io/hivecommons/dibs:<good-sha>
kubectl -n dibs rollout status deploy/dibs --timeout=120s
```

Then make the pin durable: change `image:` in `deploy/deployment.yaml` to the
same sha in a PR, so the next `kubectl apply -f deploy/` does not undo it.

## 4. Verify recovery

- `kubectl -n dibs get pods -l app=dibs` shows one Ready pod with a stable
  restart count.
- `curl -fsS <base>/readyz` returns `ok`; `/healthz` reports the good version.
- The alerts that fired (see [incident-response.md](incident-response.md))
  resolve, and `metrics http` log lines show no sustained `status=5xx`.

## 5. Follow up

1. Open or update the tracking issue with the bad and good versions and times.
2. Hold further releases until a fix lands and passes CI; per
   [slo.md](slo.md), an exhausted error budget means release only fixes.
3. If data was written by the bad release, continue with
   [data-recovery.md](data-recovery.md).
4. Write a postmortem from [postmortem-template.md](postmortem-template.md)
   for any budget-consuming incident.
5. Resume automatic rollouts once `main` pins a good digest (the pin revert or
   the fix is merged) and any `deploy/deployment.yaml` or `deploy/ingress.yaml`
   change from the failed release is reverted or fixed on `main` — the next
   bump rewrites only the image line and reapplies the rest:
   `kubectl -n dibs annotate deploy/dibs dibs.hivecommons.dev/autodeploy-pause-`.
   Until then every later pin is skipped, security fixes included, and no
   alert fires.
