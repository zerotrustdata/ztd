---
doc_id: public_spectator
title: Public Spectator Operations Guide
audience: platform operators, release managers, publication reviewers
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - docs/guides/public_spectator.md
  - internal/cli/cmd/public/
  - internal/services/gateway/public_spectator_runtime.go
  - internal/services/gateway/public_mirror.go
related:
  - docs/architecture/public_spectator.md
  - docs/guides/unified_stack.md
  - docs/guides/cloudflare_tunnel.md
  - docs/guides/build_observe_frontend.md
when_to_read: Operating, configuring, verifying, or publishing the gateway-owned public spectator feed, public mirror, and evaluation explorer.
do_not_use_for:
  - Owner-authenticated observe frontend operations (docs/guides/build_observe_frontend.md)
  - Public spectator threat modeling and protocol specification (docs/architecture/public_spectator.md)
  - Private Gateway lifecycle and clustering (docs/guides/build_gateway.md)
---

# Public Spectator Operations Guide

This guide covers the Gateway-owned anonymous public mirror and evaluation explorer serving the **Governed Scaling Index (GSI)** (see [Evaluation Programs](../architecture/evals.md#governed-scaling-index-gsi-tracks) and [Public Spectator Architecture](../architecture/public_spectator.md)). It is separate from the passkey-authenticated owner-local observe frontend connected with `./ztd gw connect <origin>`; see [Generator-Neutral Builder Guide](./build_observe_frontend.md) and [Build a ztd-Compatible Frontend](./build_frontend.md).

## Runtime boundaries

The Gateway-owned evaluation feed runs inside the Gateway process when started with `--eval-explorer` (default `true`). One in-process `PublicSpectatorRuntime` owns:

- **Private ingest** (`--public-spectator-private-listen`, default `127.0.0.1:8081`): authenticated publisher ingest, proof ingest, replacement-key registration.
- **Public read** (`--public-spectator-public-listen`, default `127.0.0.1:8082`): anonymous bootstrap, snapshot, history, unbuffered live SSE (`GET /stream` with `since_id` / `Last-Event-ID` bounded replay and 15-second keepalives), and the public layout (`pointer.json`, read models, run bundles, scenario fixtures, history pages, live objects). This listener is bound only when `--public-spectator` is true (default). When fronted by a TLS reverse proxy (such as Caddy on `:443`), configure zero response buffering (for example `flush_interval -1` in Caddy; see `examples/deploy/cloud_gateway/Caddyfile.example`) so live SSE frames flush immediately.
- **Evaluation explorer** (`--eval-explorer-listen`, default `127.0.0.1:5173`): dedicated explorer listener that serves the Explorer SPA and the same anonymous read routes, so the Explorer reads its feed from the listener that served it. It runs whenever `--eval-explorer` is true (default). The public read listener also serves the explorer assets (`GET` and `HEAD`), so the public origin hosts the explorer.

`--public-spectator` (default `true`) controls the public read listener and bucket publishing. `--public-spectator=false` binds no `8082` listener and starts no bucket publisher; the feed store, private ingest on `8081`, the publisher, and the explorer listener on `5173` still run, so the local explorer works without the public mirror. `--eval-explorer=false` starts no feed listener at all (no `8081`, `8082`, or `5173`), and `--public-spectator` then has no effect.

- **Asynchronous startup verification (`StartAsync` + fail-closed `503`)**: On Gateway start, `PublicSpectatorRuntime.StartAsync` binds the configured listeners and validates feed configuration and sealed secrets synchronously so port or config errors fail immediately, then runs parallel mirror-store verification in the background without blocking the primary Gateway control plane (`:8443`). Until verification succeeds, mirror routes answer fail-closed HTTP `503` and swap atomically to the verified handlers upon completion. Monitor readiness via `GET /api/v1/health` (`public_mirror` status) or `./ztd gw status`.
- **Schemas and detail window (`--public-spectator-detail-release-series`, default `2`, at least `1`)**: Explorer view records use View Schema `1.20.0` (adding optional `evaluation_summary.formations[].escalations` and `assignment_result.escalations` carried on campaign result envelope `1.3.0`, plus optional `prompt_eval_duration_ns` prefill timing on live agent and judge activity alongside formation chat live `agent_activity` purposes `"turn"`, `"interrogation"`, `"triage"`, and `"escalation"`), and the compiled read model uses schema `2.1.0`. The detail window controls how many of the newest release series (`vMAJOR.MINOR.x`) the read model publishes in full (`detail_release_series`). Runs outside those series or with an unknown release stay summary-only (`catalog_snapshot`, `evaluation_summary`, `model_summary`, and `suite_summary`) so the Leaderboard, Models, and Runs views still include them, while their results leave `task_index` and the layout omits their run bundles (`runs/`). The mirror store and signed proof log retain every accepted row and artifact; see [Public Spectator Architecture](../architecture/public_spectator.md#data-classification-and-projection-inv-spec-data). Run `./ztd gw start --help` for the full Gateway spectator flag set.

Publisher configuration, signing key, ingest token, outbox state, and bucket journal/credentials live under `.ztd/public-feed/`. The publisher's signed proof log and artifacts live under `.ztd/public-proofs/`, with its delivery checkpoint in `.ztd/proof-mirror-sync.json`. Together these form one feed generation. If generation state exists without publisher configuration, startup fails closed with `ErrPublicFeedOrphanedGeneration` instead of adopting that state. The mirror database and content-addressed proof artifacts live under `.ztd/public-mirror/`. Listeners bind loopback by default. Only CIDRs passed to `--public-spectator-trusted-proxy-cidr` are trusted to supply `CF-Connecting-IP`.

Restarting the Gateway preserves mirror state and publisher outbox state.

Campaign publication from the host CLI uses mTLS with the host CLI certificate and `POST /api/v1/public-feed/batches`.

For an existing run, use verified catch-up after the verification report is persisted. Set the shell variable `RUN_ID` to the ID of the run to publish, then run:

```bash
./ztd eval runs publish "$RUN_ID"
```

During catch-up, the publication coordinator checks the Gateway-owned dataset with one authenticated single-port snapshot query (`GET /api/v1/public-feed/snapshot?dataset=...`, or `GET /snapshot?dataset=...` when `--mirror-origin` is set); a withdrawn dataset reads as absent. If the dataset is absent while host publication idempotency still lists records, it clears stale state and republishes the canonical run. Use `--force` after a Gateway mirror volume wipe. It clears host publication idempotency and republishes all projections.

To republish every run that is not archived, run:

```bash
./ztd eval runs publish --all
```

`--all` clears each run's host publication idempotency first, as `--force` does, so runs already published are published again. A run a live process holds is skipped, because that process publishes it, and so is an unpublished run. A run that fails to publish does not stop the others; the command lists each failure and exits with an error.

To withdraw a published run from the public mirror and keep its evidence, run:

```bash
./ztd eval runs unpublish "$RUN_ID"
```

The Gateway withdraws the run's dataset from anonymous mirror reads and prunes its proof artifacts; signed batches are not rewritten. Unpublishing is permanent: the run is marked in its own directory, and every publish path refuses it afterwards, including `--force` and `--all`. A running run must be cancelled first.

> [!NOTE]
> When the mirror's in-memory snapshot index is warm, dataset withdrawals (`eval runs unpublish`, `eval runs delete`, `eval campaigns delete`) prune the withdrawn dataset in memory and invalidate cached layout read models immediately without a full SQLite rescan. On a cold mirror (for example immediately after a Gateway restart before the first `/pointer.json` or `/bootstrap` read completes), avoid issuing withdrawals during heavy concurrent publication so the initial cold seed converges quickly.

The mirror is a visibility boundary, not a Policy Decision Point or Policy Execution Point. The executing Operator retains authoritative local execution evidence in its Local-First Events Store.

## Start a fresh source chain

Use an explicit source transition when archiving current public datasets to start an independent publication generation. Set the shell variable `NEW_SOURCE_ID` to the new public source pseudonym before running:

```bash
./ztd gw stop
./ztd public source transition --source-id "$NEW_SOURCE_ID" --yes
./ztd gw start
```

The transition preserves the mirror store and archives current publisher configuration, key, token, outbox, snapshot, and local proofs under `.ztd/public-feed-archive/generations/<old-source-id>/`. The command creates a fresh source identity with a new signing key and ingest token. The first new batch starts at sequence 1 with the zero predecessor hash.

## Verify listener separation

The private listener accepts authenticated publisher operations. Requests without the ingest token fail authentication. The public listener does not register mutation routes, returning HTTP 404 for mutation attempts:

```bash
curl -o /dev/null -sS -w '%{http_code}\n' -X POST http://127.0.0.1:8082/ingest
curl -o /dev/null -sS -w '%{http_code}\n' -X POST http://127.0.0.1:8082/keys/register
curl -o /dev/null -sS -w '%{http_code}\n' -X POST http://127.0.0.1:8082/proof-ingest
```

Read the layout on the public listener. The objects are the same ones the bucket serves. Set the shell variable `PUBLIC_ORIGIN` to `http://127.0.0.1:8082` for a local mirror, `http://127.0.0.1:5173` for a local Gateway's explorer listener (which serves the same routes with or without the public mirror), or to the bucket's public origin:

```bash
curl -fsS "${PUBLIC_ORIGIN}/pointer.json" | jq '{schema_version, revision, read_model_sha256, high_water_sequence, active}'
curl -fsS "${PUBLIC_ORIGIN}/live/status.json" | jq '{active_runs, tail: (.tail | length)}'
curl -sS -m 5 -i "${PUBLIC_ORIGIN}/stream?since_id=0" | head -n 20
```

Read the immutable read model (schema `2.1.0`) named by one captured pointer. Its digest covers decoded JSON; run-bundle digests cover the stored gzip bytes. `runs/${BUNDLE}.jsonl.gz` is served for runs whose release series appears in `detail_release_series`; a summary-only run still carries `assignment_bundle_sha256` in its `evaluation_summary`, so a bundle captured while it was in the detail window remains verifiable. Set `RUN_ID` to the settled run to verify and obtain `trusted-keys.json` through a trusted channel before verification:

```bash
curl -fsS "${PUBLIC_ORIGIN}/pointer.json" > pointer.json
MODEL=$(jq -r .read_model_sha256 pointer.json)
curl -fsS --compressed "${PUBLIC_ORIGIN}/read-model/${MODEL}.json.gz" > read-model.json
BUNDLE=$(jq -r --arg run "$RUN_ID" '.recent_projections[] | select(.kind == "evaluation_summary" and .run_id == $run) | .assignment_bundle_sha256' read-model.json)
curl -fsS "${PUBLIC_ORIGIN}/runs/${BUNDLE}.jsonl.gz" > run.jsonl.gz
./ztd public verify-proof --pointer pointer.json --read-model read-model.json --bundle run.jsonl.gz --run "$RUN_ID" --key-registry trusted-keys.json
```

Run bundles and frozen scenario fixtures are the only public artifact bodies. Delivered private traces and audit databases are verified offline with `./ztd public verify-agent-trace --trace <file>` and under the [canonical offline verification procedure](../architecture/public_spectator.md#offline-proof-verification), which covers `--artifacts` and `verify-assignment`. Run `./ztd public --help` for the full set of `ztd public` commands.

The listener retains `/bootstrap`, `/snapshot`, `/history`, and unbuffered `/stream` (SSE) for live Explorer and CLI consumers. The removed anonymous proof routes return 404; [External acceptance](#external-acceptance) lists them. The authenticated private proof transport remains unchanged. Public clients omit credentials.

## Publish the layout to a bucket

The bucket publisher copies the mirror's layout to an S3-compatible bucket served from a custom domain. The layout and each object's cache header are described in [Bucket Layout](../architecture/public_spectator.md#bucket-layout). The production bucket serves `feed.opendevops.ai`.

Set up the bucket in the Cloudflare account that owns the zone:

1. Create an R2 bucket. Add `feed.opendevops.ai` as its custom domain. The domain must be in the same account as the zone.
2. Add a Cache Rule for `feed.opendevops.ai` that honors origin `Cache-Control`. The layout's cache headers are listed in [Bucket Layout](../architecture/public_spectator.md#bucket-layout), and the reason the rule is required is in [Limits and Retention](../architecture/public_spectator.md#limits-and-retention).
3. Leave the bucket without a CORS policy. Add a Response Header Transform Rule for `feed.opendevops.ai` that sets `Access-Control-Allow-Origin: *`. The mirror listener sends the same header on its anonymous read routes. Do not combine the rule with a bucket CORS policy: R2 echoes the request origin, and the rule then adds a second value, which browsers reject.
4. Create an API token limited to object read and write on this bucket. The publisher uses it for uploads, deletes, and listings.
5. Create a second API token limited to cache purge for this zone. The publisher uses it for purges.

The bucket holds one feed source. The first sync—and any sync after a new release series enters the detail window—deletes the run bundles and scenario fixtures that the mirror's selected active set does not list (including bundles of summary-only runs outside `detail_release_series`), as described in [Bucket Layout](../architecture/public_spectator.md#bucket-layout) and [Limits and Retention](../architecture/public_spectator.md#limits-and-retention).

Write the credentials to a JSON file with `access_key_id`, `secret_access_key` (from step 4), and `purge_token` (from step 5). Set the shell variable `ACCOUNT_ID` to the Cloudflare account ID and `ZONE_ID` to the zone ID. Then set the bucket on the publisher configuration:

```bash
./ztd public config set \
  --bucket-name opendevops-feed \
  --bucket-endpoint "https://${ACCOUNT_ID}.r2.cloudflarestorage.com" \
  --bucket-public-origin https://feed.opendevops.ai \
  --bucket-zone-id "$ZONE_ID" \
  --bucket-credentials-file ~/.config/ztd/feed-bucket.json
```

`--bucket-credentials-file` accepts a path or `-` for stdin. The credentials are sealed beside the ingest token and do not enter the export configuration. Run `./ztd public config set --help` for the full flag set.

`--bucket-remove` turns publication to the bucket off. Sealed credentials remain on disk. A configuration with no bucket fields does not publish to a bucket. Bucket publishing also requires `--public-spectator` (default `true`); with `--public-spectator=false` the Gateway starts no bucket publisher. A mirror hosted at a separate address is refused with an error when a bucket is configured, because the publisher must read the mirror it is colocated with.

The Gateway reads the configuration at start, so restart it to apply a change:

```bash
./ztd gw stop
./ztd gw start --public-spectator
```

Missing or unreadable sealed credentials are logged as `Public bucket publishing disabled`, with the cause. The mirror keeps serving. Publication resumes when the credentials are set again with `--bucket-credentials-file` and the Gateway restarts.

On the first sync, the publisher uploads the selected run bundles and scenario fixtures, then history pages, the read model, and the pointer. An interrupted upload resumes from the bucket's listing. Check the state with:

```bash
./ztd public status
```

The status output has a `Bucket:` line. It shows the pointer revision, the sequence the pointer names, how many sequences the bucket is behind the mirror, and the pending deletes and purges.

## Create the Cloudflare tunnel

The tunnel origin is the read-only public listener (`8082`), never the private listener (`8081`) and never the Gateway console (`8443`). The tunnel serves the listener routes and the Explorer that the Gateway embeds. The bucket domain serves the layout. Both read the same objects.

```bash
./ztd gw tunnel create --name opendevops-feed --hostname opendevops.ai --service http://127.0.0.1:8082
./ztd gw tunnel run --name opendevops-feed
```

Start the Gateway with `--public-base-url https://opendevops.ai` so the embedded explorer points at the public origin.

## Publish to a remote Cloud Gateway

When the Gateway runs on a cloud VM — either with loopback `:8082` behind a local TLS reverse proxy on `:443` (recommended, keeping `:8082` closed externally) or with direct mirror ingress (`--public-spectator-public-listen 0.0.0.0:8082 --public-spectator-allow-container-bind`; see [Cloud VM Deployment Guide](../devs/cloud_deployment.md)) — publish, restore, and inspect status from an isolated local production directory with `-e / --endpoint`. All publication writes and mirror presence/bootstrap reads go over the Gateway's single-port HTTPS/mTLS API by default; pass `--mirror-origin "$PUBLIC_MIRROR_ORIGIN"` only if you want reads to hit an external public mirror origin directly. Set `GATEWAY_HOST` first:

```bash
./ztd -e "$GATEWAY_HOST" public restore --queue
./ztd -e "$GATEWAY_HOST" eval runs publish --all
./ztd -e "$GATEWAY_HOST" public status
```

When set, `--mirror-origin` is the public read origin, never the private ingest listener (`127.0.0.1:8081`). Writes still reach the Gateway over its authenticated API; `--mirror-origin` overrides only presence and status reads.

## External acceptance

After starting the tunnel, verify HTTPS, CORS, cache headers, rate limiting, `pointer.json` and its read model, live status, a run bundle under `runs/`, and a scenario fixture under `fixtures/` from an external client. The feed host answers CORS with one header on `pointer.json`:

```bash
curl -sSI https://feed.opendevops.ai/pointer.json | grep -i '^access-control-allow-origin'
```

The command prints one line, `access-control-allow-origin: *`. Two lines mean a bucket CORS policy and the Transform Rule both add the header.

The removed proof routes (`/proof-catalog`, `/proof-head`, `/proof-head.json`, `/proof-segments`, and paths under `proofs/`, `proof-catalog/`, `proof-meta/`, and `proof-segments/`) return 404 on the public origin. On the static Explorer site, `public/_redirects` sends each of these paths with a 301 to the same path on `feed.opendevops.ai`, where the bucket answers 404. The site's single-page fallback would otherwise answer them with `index.html`. The site's redirect rules are described in the [Evaluation Explorer Runbook](../../web/evaluation-explorer/RUNBOOK.md). Check that `pointer.json` carries `Cache-Control: public, max-age=30` and that a read model carries the immutable header.

Confirm that mutation requests (`POST`) to `/ingest`, `/keys/register`, `/proof-ingest`, and any other non-read path return 404 on the public origin. `npm run health` in `web/evaluation-explorer/` runs these POST checks and the removed-route checks against `ZTD_FEED_ORIGIN` (default `http://127.0.0.1:5173`), and checks private ingest auth on `ZTD_PRIVATE_ORIGIN` (default `http://127.0.0.1:8081`). The public origin serves only the anonymous read allowlist and explorer assets. Any other `GET` outside that allowlist returns the explorer `index.html` (HTTP 200), not an API response, so Gateway management, MCP, A2A, approval, and audit paths are not reachable there.

Scan public responses and proof bytes for credentials, private endpoints, machine paths, SPIFFE identities, raw prompts, or model outputs before publication.

## Manual record publish (advanced)

`ztd public publish`, `ztd public push`, `ztd public status`, `ztd public repair-outbox`, and `ztd public restore` manage host publisher state and Gateway mirror reconciliation (run `./ztd public --help` for all subcommands, including `init`, `rotate-key`, `verify-proof`, `verify-assignment`, and `verify-agent-trace`). Set the shell variable `RECORDS_FILE` to the JSONL file of records to publish:

```bash
./ztd public publish "$RECORDS_FILE"
./ztd public push
./ztd public status
./ztd public restore --queue
```

`public status` also compares each run's stored verification report with the verifier state the read model publishes, and lists disagreements in `feed_drift`, with a warning per run on stderr. `feed_drift_checked` is `false`, with the cause in `feed_drift_error` and a warning, when the stored reports or the read model behind the comparison cannot be read. Pass `--mirror-origin` when the public mirror is not at the default origin. See [Feed Drift](../devs/troubleshooting.md#feed-drift) to clear a reported run.

`public publish` durably appends records before transmission. `public push` retries outbox delivery and pushes the proof package. When publication is Gateway-owned (no host publisher configuration and a healthy Gateway), `public push` prints that the Gateway-owned public mirror is already synchronized and does nothing. `public restore --queue` republishes completed, passing verified runs from the campaign queue to the mirror. Runs sealed under an earlier agent trace schema (below `agent-trace.v14`) no longer verify, so they are skipped and counted as retired rather than failed, and they do not set the command's failure exit. `public restore --queue --force` republishes those runs too, publishing each retired trace exactly as sealed once its evidence digest checks out.

## Links out

- [Public Spectator Architecture and Threat Model](../architecture/public_spectator.md) — Mirror threat model and outbox mechanics.
- [Unified Stack Guide](unified_stack.md) — Host-native evaluation stack.
- [Generator-Neutral Builder Guide](build_observe_frontend.md) — Observe frontend builder specification.
- [Cloudflare Tunnel Integration](cloudflare_tunnel.md) — Cloudflare tunnel configuration.
