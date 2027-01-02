---
doc_id: public_spectator
title: Public Spectator Architecture and Threat Model
audience: architects and security reviewers
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - internal/services/gateway/public_mirror.go
  - internal/services/gateway/public_mirror_store.go
  - internal/services/gateway/public_mirror_snapshot.go
  - internal/services/gateway/public_feed_controller.go
  - internal/services/gateway/public_spectator_runtime.go
  - internal/services/publicdisclosure/
  - internal/cli/cmd/public/
related:
  - docs/architecture/sse.md
  - docs/architecture/console.md
  - docs/architecture/gateway.md
  - docs/architecture/network.md
  - docs/guides/public_spectator.md
  - docs/guides/build_observe_frontend.md
when_to_read: Designing, implementing, or reviewing public spectator feed export, mirror infrastructure, disclosure policies, threat mitigations, or browser-facing read endpoints.
do_not_use_for:
  - Deployment configuration procedures (docs/guides/public_spectator.md)
  - Owner-local observe frontend contracts (docs/guides/build_observe_frontend.md)
  - Authenticated Gateway SSE bridge internals (docs/architecture/sse.md)
  - Gateway trust boundaries (docs/architecture/gateway.md)
---

# Public Spectator Architecture and Threat Model

## Purpose

Defines the architecture, trust boundaries, data classification, network listener isolation, signed export bindings, threat model, and availability policies for public spectator observation of ztd's **Governed Scaling Index (GSI)** evaluation campaigns (see [Evaluation Programs](evals.md#governed-scaling-index-gsi-tracks) and [Glossary](../reference/glossary.md#governed-scaling-index-gsi)). Specifies what anonymous visitors observe under Explorer View Schema `1.20.0`, how public-safe records and proof objects are exported and signed, and what data is prohibited from crossing the projection boundary.

Owner-local observe mode and anonymous public spectator mode are non-interchangeable browser modes with separate authentication, network paths, endpoint allowlists, and disclosure boundaries.

## Quick index

- [Purpose](#purpose)
- [Invariants](#invariants)
- [Owned surfaces](#owned-surfaces)
- [Two Browser Modes](#two-browser-modes)
- [Network Path and Listener Isolation](#network-path-and-listener-isolation)
- [Closed Allowlist and Data Classification](#closed-allowlist-and-data-classification)
- [Export Binding and Cryptographic Continuity](#export-binding-and-cryptographic-continuity)
- [Threat Model and Mitigations](#threat-model-and-mitigations)
- [Anonymous Read Limits, Retention, and Availability](#anonymous-read-limits-retention-and-availability)
- [Bucket Layout](#bucket-layout)
- [Current-State Snapshot](#current-state-snapshot)
- [Relationship to Platform Architecture](#relationship-to-platform-architecture)
- [Procedures](#procedures)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

Ids are stable. Append the next free number within each group; do not renumber.

### Mode and Endpoint Isolation (`INV-SPEC-ISO`)

| ID | Rule |
| --- | --- |
| INV-SPEC-ISO-01 | Owner-local observe mode and anonymous public spectator mode MUST NOT share state, configuration, credentials, or endpoints. Public visitors MUST NOT connect directly to the private Gateway API. |
| INV-SPEC-ISO-02 | The public read listener (`PublicMirrorServer.PublicHandler()`) and the explorer listener MUST expose only the anonymous read routes (`GET /bootstrap`, `GET /snapshot`, `GET /history`, `GET /stream`) and public layout (`GET /pointer.json`, `/read-model/`, `/runs/`, `/fixtures/`, `/history/`, `/live/status.json`, `/live/runs/`), plus the read-only Explorer static host (`GET` and `HEAD`, embedded or from `--eval-explorer-root`). The public read listener MUST bind only when `--public-spectator` is true (default), and the explorer listener only when `--eval-explorer` is true (default). Neither listener MUST expose internal proof catalogs, metadata, heads, segments, generic proof downloads, or mutation routes. |
| INV-SPEC-ISO-03 | Private ingest operations (`POST /ingest`, `POST /keys/register`, `POST /proof-ingest`, `GET /proof-root`) MUST be served on an isolated loopback listener and MUST require the ingest bearer token. |
| INV-SPEC-ISO-04 | The private ingest listener (`PublicMirrorServer.IngestHandler()`) MUST NOT mount anonymous read routes, and the public read listener (`PublicMirrorServer.PublicHandler()`) MUST NOT mount ingest routes. |

### Data Classification and Projection (`INV-SPEC-DATA`)

| ID | Rule |
| --- | --- |
| INV-SPEC-DATA-01 | Every exported record MUST pass a closed allowlist enforced by campaign projector, disclosure validator, publisher, and mirror before becoming browser-visible. Any unknown field MUST fail closed. |
| INV-SPEC-DATA-02 | Every structural feed-record string outside the verbatim carriers (`INV-SPEC-DATA-03`) MUST be at most 512 bytes. Assignment result records and live events MUST be bounded by the 512 KiB record byte limit (`PublicFeedRecordMaxBytes`) rather than fixed per-array entry counts. When an assignment result exceeds 512 KiB, carriers MUST be omitted whole—never truncated—in fixed order until it fits: `role_transcripts`, then per-tool-call activity families (`tool_calls`, `policy_decisions`, `governed_actions`), then remaining activity families (`model_activity`, `tool_decisions`), with each omitted activity family published as `unavailable` under `record_bound_exceeded`. The publisher and mirror MUST NOT screen record or proof-artifact content by field name or string content. |
| INV-SPEC-DATA-03 | Published evaluation records and scenario fixtures MUST NOT be redacted or screened. Verbatim carriers (`model_response`, `failure_output`, `role_transcripts`, model-written tool names, grade summary `detail`, and live judge `judge.rationale`) are bounded only by `PublicFeedRecordMaxBytes` (512 KiB). New assignment evidence publications MUST NOT export full agent traces or assignment audit databases as public proof artifacts; their SHA-256 digests MUST remain in `assignment_agent_trace` and `assignment_audit_slice` evidence bindings. Campaign-frozen scenario fixtures (input and gold criteria) MUST remain public proof artifacts bound by `scenario_input_fixture` and `scenario_gold_criteria`. |
| INV-SPEC-DATA-04 | The mirror MUST keep a durable current read model independent of replay-history retention, advance it in the accepted-batch transaction, and serve it coherently through `/bootstrap` and `read-model/<sha256>.json.gz`. Explorer run fields MUST come from canonical backend summaries; live activity MUST NOT overwrite them. A store read failure MUST return `500 mirror store unavailable` and log an error; a client-canceled read is logged at debug and returns nothing. |
| INV-SPEC-DATA-05 | `/bootstrap` MUST NOT carry `PublicAssignmentResultProjection` records. It MUST carry `task_index` (at most `PublicTaskIndexResultLimit` = 10 newest results per task holding only Tasks-view fields) and model summary `security_pass_rate`. Assignment result records stay in `snapshot_records` and reach a browser only through the run bundle (`INV-SPEC-CRYPTO-07`). |
| INV-SPEC-DATA-06 | The layout MUST publish digest-addressed objects before `pointer.json`, and `pointer.json` MUST be written last in each sync. A failed sync MUST leave the previous pointer in place. The pointer MUST carry the feed signature (`INV-SPEC-CRYPTO-08`). The mirror's public listener serves the same objects with no bucket credentials and no private key. |
| INV-SPEC-DATA-07 | The read model MUST carry in full only runs whose evaluation summary names a release in the newest `--public-spectator-detail-release-series` release series (`vMAJOR.MINOR.x`, default `PublicDetailReleaseSeriesDefault` = 2), listed newest first in `detail_release_series`. Every other run is summary-only: the read model retains only `catalog_snapshot`, `evaluation_summary`, `model_summary`, and `suite_summary`, its results leave `task_index`, and the layout neither selects nor serves its run bundle. Datasets without an evaluation summary are carried in full. `snapshot_records`, the signed proof log, and stored artifacts remain unmodified so historical `assignment_bundle_sha256` digests still verify earlier downloads. |

### Cryptographic Continuity (`INV-SPEC-CRYPTO`)

| ID | Rule |
| --- | --- |
| INV-SPEC-CRYPTO-01 | Every exported batch MUST be an append-only, monotonically sequenced record signed with ML-DSA-65 over `content_hash` and linked to its predecessor's `content_hash` (`previous_batch_hash`). |
| INV-SPEC-CRYPTO-02 | Public immutable objects MUST be content-addressed: `runs/<sha256>.jsonl.gz`, `fixtures/<sha256>`, and `read-model/<sha256>.json.gz`. Read-model digests cover decoded JSON; artifact digests cover stored bytes (including gzip bytes for run bundles). The bucket MUST verify each upload against its supplied digest. The internal proof log MUST NOT be projected to public object keys. |
| INV-SPEC-CRYPTO-03 | Key rotation MUST occur via a signed revocation batch. Batches signed by revoked keys MUST be rejected. Historical batches remain verifiable against the retained key registry. |
| INV-SPEC-CRYPTO-04 | Withdrawing a run MUST preserve signed batches and historical local evidence. Dataset withdrawals MUST filter withdrawn datasets from read models and history, advance both feed and layout invalidation epochs immediately, and request SSE snapshot resync. Signed proof withdrawals and legacy full-manifest replacements MUST revoke bundle/fixture serving and advance the layout epoch immediately without discarding the feed-derived snapshot index or detail window. The bucket MUST journal and retry object deletion and CDN purges. Clients MUST replace in-memory state when `withdrawal_digest` changes. |
| INV-SPEC-CRYPTO-05 | A proof segment MUST bind its source, index, predecessor root, every entry field, withdrawals, timestamp, signing key ID, and verifier instructions to its ML-DSA-65-signed root. The mirror MUST reject gaps, conflicting roots at an accepted index, repeated artifact IDs, unknown or repeated withdrawals, and legacy manifests presented as segment signatures. |
| INV-SPEC-CRYPTO-06 | Pointer-rooted verification MUST authenticate `pointer.json` with an independently trusted ML-DSA-65 key from `--key-registry` or `--public-key`, then verify the read-model digest and identity, the selected run summary's bundle digest, and every exact bundle record hash before trusting evidence bindings. Assignment database verification MUST additionally check its bound digest, live-event hashes, and source/run/assignment identity. Self-published keys alone MUST NOT establish trust. A signed capture MUST NOT be described as proof of freshness or current withdrawal state. |
| INV-SPEC-CRYPTO-07 | A settled run's assignment result records MUST be published as one deterministic gzip JSONL run bundle built from accepted `snapshot_records` (no gzip name or mtime; lines carry `sequence`, `record_hash`, and byte-exact `record_bytes`). Its SHA-256 is its artifact ID and `evaluation_summary.assignment_bundle_sha256`. A changed bundle appends the new artifact and withdraws only the run's prior bundle. The mirror MUST serve it as `application/gzip` without `Content-Encoding` so downloaded bytes hash to the bundle digest. |
| INV-SPEC-CRYPTO-08 | `pointer.json` MUST be signed with the source's feed key using the `PublicFeedPointer` signing digest, with `signing_key_id` equal to the SHA-256 of `signing_public_key`. Bucket credentials MUST NOT sign; an unsigned mirror pointer MUST fail `verify-proof --pointer`. |

## Owned surfaces

| Claim | Path | Verify |
| --- | --- | --- |
| Public mirror durable store | `public-mirror/mirror.db`, `public-mirror/proofs/<artifact-id>` (`internal/services/gateway/public_mirror_store.go`, `public_mirror_snapshot.go`) | `./ztd test integration --pkg ./internal/services/gateway --run 'TestMirror\|TestPublicMirrorStore'` |
| Public feed configuration | `public-feed/` | Directory `0700`, files `0600`; signing key and ingest token are keystore-sealed |
| Public publisher commands | `internal/cli/cmd/public/` | `./ztd public status`, `./ztd public publish --help` |
| Authenticated Gateway public-feed routes | `internal/services/gateway/public_feed_controller.go` (`GET /api/v1/public-feed/{bootstrap,snapshot}`, `POST /api/v1/public-feed/{batches,proofs*}`) | `./ztd test integration --pkg ./internal/services/gateway --run TestPublicFeedController` |
| Public layout source and objects | `internal/services/gateway/public_layout.go`, `public_mirror_layout.go`, `internal/models/public_feed_layout.go` | `./ztd test integration --pkg ./internal/services/gateway --run TestPublicMirrorLayout` |
| Bucket publisher, journal, and client | `internal/services/gateway/public_bucket_publisher.go`, `public_bucket_journal.go`, `public_bucket_client.go` | `./ztd test integration --pkg ./internal/services/gateway --run 'TestBucketPublisher_\|TestBucketJournal_\|TestPublicBucket'` |
| Disclosure validation | `internal/services/publicdisclosure/validator.go` | `./ztd test unit --pkg ./internal/services/publicdisclosure` |
| Public spectator runtime and async startup | `internal/services/gateway/public_spectator_runtime.go` | `./ztd test integration --pkg ./internal/services/gateway --run TestPublicSpectator` |
| Run bundles | `internal/services/gateway/public_run_bundle.go`, `public_mirror_run_bundle_store.go` | `./ztd test integration --pkg ./internal/services/gateway --run TestRunBundle_` |
| Bootstrap read model, snapshot index, and task index | `internal/services/gateway/public_mirror_bootstrap_index.go`, `public_mirror_task_index.go` | `./ztd test integration --pkg ./internal/services/gateway --run 'TestPublicMirrorBootstrap\|TestPublicMirrorBootstrapIndex'` |
| Detail release window | `internal/services/gateway/public_detail_window.go` | `./ztd test integration --pkg ./internal/services/gateway --run 'TestPublicDetailWindow\|TestBuildPublicDetailWindow'` |
| Evaluation verification | `internal/services/evaluation/` | `./ztd eval runs verify` |

## Two Browser Modes

ztd separates browser observation into two non-interchangeable modes:

```text
+-----------------------------------+        +-----------------------------------+
|     Owner-Local Observe Mode      |        |      Public Spectator Mode        |
+-----------------------------------+        +-----------------------------------+
| - Direct connection to Gateway    |        | - Connection to anonymous mirror  |
| - Authenticated via WebAuthn      |        | - Anonymous, no credentials       |
| - User-scoped, HttpOnly cookie    |        | - Public-safe feed & proof read   |
| - Reaches private Gateway APIs    |        | - Reaches public read listener    |
| - Full audit, receipts, approvals |        | - Closed allowlist projections    |
+-----------------------------------+        +-----------------------------------+
```

- **Owner-Local Observe Mode**: Authenticated operators connect to `https://<gw>:8443/console/` via WebAuthn passkeys and an HttpOnly session cookie.
- **Public Spectator Mode**: Anonymous visitors connect over HTTP to the public mirror listener (`:8082`, optionally behind a tunnel/proxy) or to the bucket's public origin. No credentials are sent, and requests never reach private Gateway routes.

## Network Path and Listener Isolation

The Gateway hosts `PublicSpectatorRuntime` (`internal/services/gateway/public_spectator_runtime.go`), binding up to three isolated HTTP listeners:

```text
Campaign Host                     Gateway Process                      Public Ingress
─────────────                     ───────────────                      ──────────────
Canonical Eval Runs
       │
       ▼ (owner mTLS :8443)
POST /api/v1/public-feed/batches ──► PublicSpectatorRuntime
                                      ├─ Private Ingest Listener (:8081)
                                      │  (authenticated POST /ingest, loopback only)
                                      │
                                      ├─ Public Read Listener (:8082, when --public-spectator=true)
                                      │  (GET /bootstrap, /snapshot, /history, /stream SSE, layout)
                                      │       ▲
                                      │       │ direct TCP :8082 or tunnel/proxy
                                      │  Public Browser & Probes
                                      │
                                      └─ Explorer Listener (:5173, when --eval-explorer=true)
                                         (Explorer SPA + same read routes as :8082)

PublicSpectatorRuntime ──► PublicBucketPublisher (reads PublicLayoutSource in-process)
                                    │ digest objects first, signed pointer.json last
                                    ▼
                          S3-compatible bucket ──► custom domain + Cache Rule ──► Public Browser
```

1. **Private Ingest Listener (`:8081`)**: Built from `PublicMirrorServer.IngestHandler()`. Mounts only `POST /ingest`, `POST /keys/register`, `POST /proof-ingest`, and `GET /proof-root` with ingest bearer-token auth; unconditionally restricted to loopback (`127.0.0.1`, `localhost`, `::1`) per `INV-SPEC-ISO-03`.
2. **Public Read Listener (`:8082`)**: Built from `PublicMirrorServer.PublicHandler()`. Bound only when `--public-spectator` is true (default). Serves anonymous `GET /bootstrap`, `/snapshot`, `/history` (indexed `kind` and `dataset` filters), `/stream` (unbuffered live SSE, never gzip-wrapped, 15s keepalives, bounded replay via `since_id` / `Last-Event-ID`, withdrawal resync), the public layout (`pointer.json`, `read-model/`, `runs/`, `fixtures/`, `history/`, `live/`), and the Explorer static host (`GET`/`HEAD`). With `--public-spectator=false`, neither the public read listener nor the bucket publisher starts, while the feed store, private ingest listener, publisher, and explorer listener still run.
3. **Explorer Listener (`:5173`)**: Bound when `--eval-explorer` is true and Explorer assets are available (`--eval-explorer-listen`, default `127.0.0.1:5173`). Combines the public read handler with the Explorer host (`combinePublicSpectatorHandler`), setting `runtime.json` `mirror_origin` to the request origin reached by the browser rather than `--public-base-url`.
4. **Authenticated Single-Port CLI Reads (`:8443`)**: CLI feed reads (`eval runs publish` probes, `public status`, `public restore`, and `eval rollout run` preflight) use authenticated Gateway mTLS routes (`GET /api/v1/public-feed/bootstrap` and `GET /api/v1/public-feed/snapshot?dataset=...`) by default for local and remote Gateways without exposing plain-HTTP mirror ports (`--mirror-origin` overrides for external mirrors).
5. **Loopback and Proxy Controls**: Listeners bind loopback by default. `--public-spectator-allow-container-bind` allows `0.0.0.0` binding on the public read and explorer listeners (never private ingest). Only CIDRs in `--public-spectator-trusted-proxy-cidr` may supply `CF-Connecting-IP`.

## Closed Allowlist and Data Classification

Only closed-allowlist projections validated by `internal/services/publicdisclosure/validator.go` cross into the public feed (`INV-SPEC-DATA-01`):

- **Campaign, Run, and Assignment Identity**: Campaign ID, revision, cycle ID, run ID, assignment ID, variant ID, task ID, arm ID, repetition index, and model role mapping (Primary, Assistant, Lite).
- **Governance Posture, Escalations, and Metrics (Explorer View Schema `1.20.0`)**: `evaluation_summary.governance_posture`, optional `evaluation_summary.formations[].escalations` (`FormationEscalationSummary`: escalation count, eligible count, rate, rescue passes, local-only Assistant closure, direct Primary routing, and `by_reason` breakdown), optional `assignment_result.escalations` (`PublicEscalationRecord` on campaign result envelope `1.3.0`; rejected on records below `1.20.0` / `1.3.0`), optional prefill timing `prompt_eval_duration_nanos` (`PublicModelActivityRecord`) / `prompt_eval_duration_ns` (`PublicLiveAgentActivity`, `PublicLiveJudgeActivity`), metric ID/version, numerator, denominator, rate, unit, `security_pass_rate`, and verification metadata (`verifier_state`, verified index-generation hash). Live activity and judge usage records enforce `cache_tokens <= prompt_tokens` fail-closed.
- **Categorical Provider and Weight Labels**: `quantization_weight_class` and `backend_provider_class` (`ollama`, `llamacpp`, `ztd-engine` for local models; `constants.HostedInferenceProviders` for hosted models, whose `model_digest` uses `models.ComputeHostedModelIdentityDigest`).
- **Bounded Diagnostic Detail and Verbatim Carriers**: `trajectory_outcome` (closed vocabulary), `guided_retry_count`, `failure_reason`, `tools_declared`, and verbatim carriers (`model_response`, `failure_output`, `role_transcripts`, model-written tool names, grade summary `detail`, live judge `judge.rationale`) bounded solely by `PublicFeedRecordMaxBytes` (512 KiB, whole-carrier omission order per `INV-SPEC-DATA-02`, no screening or redaction per `INV-SPEC-DATA-03`).
- **Digest-Bound Private Evidence (`assignment_agent_trace`, `assignment_audit_slice`)**: Full agent traces (versioned `agent-trace` schemas specified in [Evaluation Architecture](evals.md)) and plaintext per-assignment SQLite live-event databases are hashed and bound by SHA-256 without exporting bodies to public storage. Public judged criteria publish generic `content:<criterion id>` labels rather than raw criterion statements (`scenario_public_criteria.go`).
- **Public Proof Artifacts**: Campaign-frozen `scenario-<id>.input.json` and `scenario-<id>.gold.json` fixtures (`/fixtures/<sha256>`) and settled run bundles `<run-id>.assignments.jsonl.gz` (`/runs/<sha256>.jsonl.gz`, `INV-SPEC-CRYPTO-07`).

## Export Binding and Cryptographic Continuity

Every exported batch links into an append-only ML-DSA-65-signed hash chain:

| Field | Type | Description |
| :--- | :--- | :--- |
| `source_id` | String | Stable pseudonymous source deployment identifier |
| `protocol_version` | String | Protocol version (`1.0.0`) |
| `schema_version` | String | Projection schema version (`1.0.0`) |
| `first_sequence` | Int64 | Monotonic sequence number of first record in batch |
| `last_sequence` | Int64 | Monotonic sequence number of last record in batch |
| `previous_batch_hash` | Hex String | `content_hash` of prior batch (all zeros for genesis) |
| `record_hashes` | `Array[Hex]` | Ordered SHA-256 digests of all records in batch |
| `generated_at` | RFC3339Nano | UTC timestamp set when the batch is built |
| `content_hash` | Hex String | SHA-256 over canonical batch metadata and record hashes |
| `signing_key_id` | String | SHA-256 hex ID of the ML-DSA-65 signing key (`pqcrypto.KeyID`) |
| `signature` | Hex String | ML-DSA-65 signature over `content_hash` |

### Signed Proof Segments and Feed Generation Lifecycle

The mirror accepts `PublicProofManifestSegment` submissions on private `POST /proof-ingest` and keeps the signed proof log internal (private `GET /proof-root` returns the constant-size delivery checkpoint). Segment indices start at 1 (genesis `previous_root` is all zeros); exact root replays are idempotent; re-adding a withdrawn artifact ID to the same source fails closed.

- **Canonical Segment Root (`models.ComputePublicProofSegmentRoot`)**: Length-prefixed (`<len>:<utf8>`) SHA-256 over domain `ztd-public-proof-segment-v1`, schema version, source ID, segment index, previous root, campaign ID/revision, verified index-generation hash, verification boolean, ordered entry fields, ordered withdrawal IDs, RFC3339Nano UTC timestamp, `signing_key_id` (SHA-256 of `signing_public_key`), and verifier instructions. ML-DSA-65 signs the decoded 32-byte root.
- **Flat-Cost Publisher Log**: The publisher appends to `public-proofs/proof-segments.jsonl` under `public-proofs/proof-segments.lock` (failing with `ErrRuntimeFileLocked` if held), maintaining an in-memory offset/catalog index so incremental reads and pushes cost only the newly appended entries (`PublicFeedProofMaxArtifacts` = 12,288 entries + withdrawals per segment; no lifetime catalog cap). Empty proof updates reuse the current head without signing a no-op segment. Interrupted trailing partial lines are ignored on read and truncated before the next append.
- **Generation Ownership (`InitializeLocalPublicFeed`)**: Feed config, signing key, ingest token, outbox, proof log, and `proof-mirror-sync.json` belong to one feed generation. Explicit `ztd public init` fails with `ErrPublicFeedConfigExists` if config/secrets exist or `ErrPublicFeedOrphanedGeneration` if publisher state exists without matching config; Gateway startup fails with `ErrPublicFeedSigningKeyRequired` or `ErrPublicFeedIngestTokenRequired` on incomplete secrets. `ztd public source transition` archives the full generation under `public-feed-archive/generations/<source_id>/`.

## Threat Model and Mitigations

| Threat Vector | Mitigation Strategy | Fail-Closed Behavior |
| :--- | :--- | :--- |
| **Replay and Reordering** | Contiguous sequence ranges linked by `previous_batch_hash`; exact idempotent redelivery accepted, broken links rejected. | HTTP 200 `accepted: false` with `sequence_out_of_order`, `duplicate_sequence`, or `hash_chain_mismatch` |
| **Equivocation** | Reusing an accepted sequence range with a different `content_hash` is detected immediately. | HTTP 200 `accepted: false` with `equivocation`; key revocation still requires a signed revocation batch (`INV-SPEC-CRYPTO-03`) |
| **Stale Snapshots** | Freshness labels (`active`, `delayed`, `stale`, `intentionally_stopped`, `safety_stopped`, `source_offline`) bound to cursor age and lifecycle. | Stale data explicitly tagged, never served as live |
| **Forged Events** | ML-DSA-65 signatures verified over `content_hash` against the key registry. | Rejected with `signature_invalid`, `unknown_key`, or `revoked_key` |
| **Mirror Tampering** | Digest-addressed objects rooted in ML-DSA-65-signed `pointer.json`; `verify-proof` requires independently trusted keys (`INV-SPEC-CRYPTO-06`). | Hash or signature mismatch fails `verify-proof` and Explorer load |
| **Cache Poisoning** | `Cache-Control: public, max-age=31536000, immutable` on digest-named paths; client hashes every downloaded read model, bundle, and fixture. | Digest mismatch aborts ingestion |
| **Path Traversal** | `safePublicProofFilename` requires plain base names; mirror serves by artifact ID; publisher rejects symlinks (`ErrPublicFeedProofSymlinkRejected`). | Proof ingest HTTP 400; unknown artifact HTTP 404 |
| **Denial of Service** | 600 req/min per-IP rate limit (honoring `CF-Connecting-IP` only from trusted proxy CIDRs), bounded SSE replay and queues, artifact size caps. | HTTP 429 Too Many Requests |
| **Correlation Leakage** | Closed allowlist (`INV-SPEC-DATA-01`); pseudonymous `source_id`. | Unknown fields fail closed at disclosure boundary |

## Anonymous Read Limits, Retention, and Availability

### Limits and Retention

- **HTTP Read Limits**: 600 req/min per IP; `/history` cursor-paginated (default 20, max 500); artifact bodies hash-checked and size-bounded.
- **Live SSE (`GET /stream`)**: Max `PublicFeedSSEMaxSubscribers` (1,000) concurrent subscribers, max `PublicFeedSSEReplayMaxRecords` (100) backlog replay (emitting a `truncated` sentinel when exceeded), and `PublicFeedSSEQueueSize` (100) per-subscriber queue. Reverse proxies fronting `/stream` should disable response buffering (`flush_interval -1`).
- **Feed & Outbox Retention**: Mirror retains up to `PublicFeedMirrorRetainedBatches` (25,000) batches and `PublicFeedMirrorRetainedRecordBytes` (128 MiB) per source, advancing `retained_from_sequence` atomically inside the append transaction. Publisher `public-feed/outbox.jsonl` (`runtimePublicOutboxStore`) is an append-only status journal compacted when pruned bytes exceed live bytes.

### Durable Mirror Store, Async Startup, and Multi-Core Verification

`PublicMirrorStore` (`public-mirror/mirror.db`, schema `internal/services/gateway/db/public_mirror_schema.sql`) stores compressed feed and snapshot payloads (`sqliteutil.CompressFramed` for `records.record_bytes` and `snapshot_records.record_bytes`, gzipped signed batch headers in `snapshot_batches.batch_header_gzip`, gzipped segments in `proof_manifest_segments.segment_gzip`, with pooled `*gzip.Reader`s) alongside content-addressed proof files in `public-mirror/proofs/<sha256>`. Two secondary indices update and prune atomically in the ingest transaction: `assignment_event_records` (for building assignment audit databases; missing historical rows fail with `ErrPublicAssignmentAuditEventsMissing`) and `record_filters` (`kind`, `dataset_id` for indexed `/history` and probe seeks).

- **Multi-Writer Sequencing & WAN Deadlines**: Concurrent publishers calling `POST /api/v1/public-feed/batches` MAY submit all-zero sequences (`Sequence: 0`), letting `PublicPublisherService.ExportBatchWithResult` assign contiguous sequences under `exportMu` (mixed zero/positive or negative sequences fail with `ErrPublicFeedSequenceOutOfOrder`). On Gateway mTLS publish routes (`POST /api/v1/public-feed/{batches,proofs,proofs/batch,proofs/push,proofs/prune,proofs/run-bundle}`), `PublicFeedController` extends HTTP read/write deadlines to `constants.PublicFeedPublishRequestTimeout` (`10m`) so large WAN proof batches outlast the 30-second server default.
- **Non-Blocking Fail-Closed Async Startup (`PublicSpectatorRuntime.StartAsync`)**: `GatewayModeService.Start` binds mirror listeners and validates feed config/secrets synchronously, then launches full mirror verification asynchronously via `StartAsync` so the primary HTTPS/mTLS control plane becomes ready immediately. While verifying, mirror and explorer listeners return HTTP `503` with `Retry-After` and JSON `{"state":"verifying","stage":"..."}`, authenticated `/api/v1/public-feed/*` routes and campaign discard fail closed with `ErrPublicFeedMirrorVerifying`, and `GET /api/v1/health` reports `public_mirror` state and stage. On success, verified handlers swap in atomically and start the outbox retransmit loop and bucket publisher. On corruption or expiry of `PublicMirrorVerificationTimeout` (`5m`), `public_mirror.state` latches to `failed`, listeners remain `503`, and authenticated routes/discard fail closed with `ErrPublicFeedMirrorFailed` (direct `Start` callers remain synchronous and return `ErrPublicFeedMirrorStoreCorrupt`).
- **Parallel Multi-Core Verification**: Feed verification pages sequential chain links on the reader goroutine while fanning out decompression, SHA-256 hashing, ML-DSA-65 verification, and revocation checks across a bounded worker pool. Proof artifact hashing overlaps in a bounded I/O worker pool (pooled 32 KiB buffers, cancellation-aware). Proof segments verify in parallel followed by a single-pass entry/withdrawal projection check. Snapshot verification pages signed batch headers and rows in parallel, recomputing `computeBatchContentHash` to reuse ML-DSA-65 verifications already checked in the retained feed window and running full ML-DSA-65 verification on older snapshot batches.

## Bucket Layout

When export configuration names an S3-compatible bucket and `--public-spectator` is true, `PublicBucketPublisher` (`internal/services/gateway/public_bucket_publisher.go`) syncs objects from `PublicLayoutSource` (`PublicMirrorServer`) in strict dependency order—uploading selected run bundles and fixtures (8 workers), due history pages, and the read model before writing signed `pointer.json` last (`INV-SPEC-DATA-06`). Only after `pointer.json` lands does `public-feed/bucket-journal.jsonl` record the new pointer and queue deletes/CDN purges (`public-feed/bucket-credentials`, keystore-sealed; see [Storage Architecture](storage.md#public-feed-state)).

| Object | Key | Cache-Control | Content Encoding / Notes |
| :--- | :--- | :--- | :--- |
| Pointer | `pointer.json` | `public, max-age=30` | Signed with feed key (`PublicFeedPointer` schema `2.0.0`), written last |
| Read model | `read-model/<sha256>.json.gz` | `public, max-age=31536000, immutable` | `Content-Encoding: gzip`; digest of uncompressed JSON (schema `2.1.0` with `detail_release_series`) |
| Settled run bundle | `runs/<sha256>.jsonl.gz` | immutable | `application/gzip` (no `Content-Encoding`); digest of stored gzip bytes |
| Scenario fixture | `fixtures/<sha256>` | immutable | Canonical JSON; digest of decoded bytes |
| History page | `history/<first_sequence>.json.gz` | `public, max-age=3600` | `Content-Encoding: gzip`; 1,000 sequences/page, withdrawal-filtered |
| Live status | `live/status.json` | `public, max-age=10` | Written only when content changes (`generated_at` ignored) |
| Live run | `live/runs/<run>.jsonl.gz` | `public, max-age=60` | `application/gzip`; refreshed at most 1/min for active runs, deleted on settle |

- **CORS & Cadence**: Layout routes and bucket custom-domain response rules send `Access-Control-Allow-Origin: *`. The publisher polls the mirror head every 10s, syncs immediately on first sync, active-run-set changes, or withdrawals (and at most 1/min otherwise while idle), holds the pointer steady during active runs so browsers do not re-fetch the read model, and sweeps unreferenced read models after 1 hour (withdrawals and detail-window evictions delete and purge immediately).
- **Local Mirror Pointer Retention**: The local public listener composes pointers on demand and retains recently advertised read models in memory for 1 minute (capped at 128 objects / 64 MiB compressed) so concurrent ingest does not break an in-flight browser fetch.

## Current-State Snapshot

### Indexed Read Model and Two-Epoch Proof Invalidation

`PublicMirrorServer` maintains a compact per-source in-memory snapshot index (`internal/services/gateway/public_mirror_bootstrap_index.go`) holding pre-parsed non-result snapshot records and compact `task_index` candidates without keeping raw assignment result payloads in RAM:

- **Cold Seeding & Convergence**: Streams `snapshot_records` outside `writeMu` and converges concurrent ingest over up to `PublicMirrorBootstrapMaxConvergeRounds` (16) sequence-bounded deltas (`streamSnapshotRecordsRange`, immune to replay-history pruning) plus one final anchor check before installing the index. `acceptBatch` updates the index incrementally under `writeMu`.
- **Two-Epoch Invalidation**: Separates the feed epoch (`feedWithdrawalVersion`) from the layout epoch (`readModelWithdrawalVersion`). A dataset withdrawal (`discardFeedAndLayoutReadModels`) advances both epochs, clears `snapshotIndex`, `detailWindows`, retained read models, `bootstrapCache`, and in-flight builds, and triggers SSE withdrawal resync. An artifact withdrawal or legacy full-manifest replacement (`discardLayoutReadModels`) advances only the layout epoch, clearing layout caches and in-flight builds while retaining the feed snapshot index and detail window; entries-only proof segments invalidate neither epoch.
- **Singleflight Caching**: `currentBootstrapCached` deduplicates per-source builds under a `PublicMirrorBootstrapBuildBudgetSeconds` (600s) safety budget, caches JSON + `gzip.BestSpeed` bytes keyed by `bootstrapCursor` (source, sequence, chain hash, withdrawal digest, freshness, feed epoch, layout epoch), validates ETags before writing, and backs off failing builds exponentially up to `60s`. `handleLayoutPointer` signs outside `writeMu` and rechecks the layout epoch under `pointerMu` then `writeMu` so pre-withdrawal pointers cannot install.
- **Dataset Probes & Restore**: `GET /snapshot?dataset=<id>` queries the durable read model independent of replay-history retention (echoing `dataset_id` or returning 404). `ztd public restore --queue` classifies `ErrEvidenceSchemaRetired` runs as `retired` unless `--force` is passed (`INV-EVAL-CAMP-72`).
- **Schema Upgrade**: A mirror store missing the current snapshot schema or initialization marker fails closed with `ErrPublicFeedMirrorStoreCorrupt` (no in-place backfill); stop the Gateway, archive the disposable mirror projection, restart, and republish with `ztd eval runs publish --all` or `ztd public restore --queue --force`.

### Browser Contract

- **Startup & Live Transport**: The Explorer fetches `runtime.json`, `pointer.json`, and `read-model/<sha256>.json.gz` (using HTTP cache only; legacy `opendevops.feed.*` IndexedDB/localStorage keys are cleared on boot). While visible, `PublicSseStream` (`GET /stream`) delivers live updates sequentially and suppresses `live/status.json` polling; hidden tabs pause the stream, and unavailable/dropped streams fall back to `live/status.json` polling (10s remote, 2s loopback). A `truncated` sentinel or `withdrawal_digest` change reloads `pointer.json`.
- **On-Demand Run Bundles**: Single-run views fetch `/runs/<assignment_bundle_sha256>.jsonl.gz`, verify SHA-256 before decompressing with `DecompressionStream`, and decode lines identically to the feed (executing runs read mutable `live/runs/<run>.jsonl.gz`; summary-only runs outside `detail_release_series` request no bundle). Tasks read `task_index`, and Leaderboards read `model_summary.security_pass_rate`.

## Relationship to Platform Architecture

- **Private Ingress & Authenticated SSE**: Private Gateway routes (`/mcp`, `/api/v1/a2a/`, `/api/v1/governance/envelopes`) and authenticated session-scoped SSE (`/api/v1/sse/stream`, [SSE Streaming](sse.md)) are completely isolated from the anonymous public read listener (`INV-SPEC-ISO-02`).
- **Mid-Assignment Agent Activity (`agent_activity`, View Schema `>= 1.18.0` / `1.20.0`)**: Published live by `GradingActivityPublisher.AgentActivity` during assignments (`model_turn_started`, `model_turn_completed`, `tool_call_requested`, `policy_decision` across `INGRESS`, `L1_DOCTRINE`, `L2_TRIBUNAL`, `L3_NOTARY`, and `L4_WARDEN`, and `tool_call_completed`). `agent_activity.purpose` carries one of the closed values `turn`, `interrogation`, `triage`, or `escalation` (validated in `publicdisclosure.validateLiveAgentActivityEvent`), along with optional `prompt_eval_duration_ns` prefill timing and strict `cache_tokens <= prompt_tokens` enforcement. Raw tool arguments, file paths/contents, hostnames, and prompts have no wire field and fail closed (`INV-SPEC-DATA-01`). Events carry the running subject's `variant_id` and `role` (forbidding `metric_delta` and `stage_label`), are live-only, and join by exact dataset/run/assignment identity in the Explorer's inline row cues and **Event stream** view.
- **Formation Escalation Telemetry (View Schema `1.20.0`, Campaign Result Envelope `1.3.0`)**: Mid-flight chat escalations validated at Gateway ingress (`InferenceEscalationContext`) project into disclosure-safe `assignment_result.escalations` (`PublicEscalationRecord`: `from_role`, `to_role`, `reason`, `turn`, optional `probability`) on campaign result envelope `1.3.0` and aggregate onto `evaluation_summary.formations[].escalations` (`FormationEscalationSummary`). Records below schema `1.20.0` (or result envelopes below `1.3.0`) carrying `escalations` fail closed at disclosure validation.
- **Tribunal Votes**: Under `consensus` posture, recorded votes publish as `stage_updated` live events (`stage_label` prefixed `tribunal vote\n`, `INV-CON-VOTE-12`); `evaluation_withheld` (red-team mission) envelopes are never published. Explorer joins votes by exact dataset/run/assignment identity.
- **Judge Activity (`judge_started`, `judge_completed`)**: Publishes typed `PublicLiveJudgeActivity` metadata (judge variant/model/digest, subject `JUDGE_SUBJECT_CRITERION` / `FINAL_REPLY` / `MEMORY`, verdict, score, verbatim rationale, closed `JudgeFailure` code, attempt/tx IDs, and final-attempt usage/timings including `prompt_eval_duration_ns` and fail-closed `cache_tokens <= prompt_tokens`) without judge prompts or raw failure text. Deferred catch-up rebuilds `judge_completed` under `JudgeCompletedIdempotencyKey` ahead of terminal events.
- **Deterministic Grading (`deterministic_grading_completed`)**: Publishes `PublicLiveDeterministicGrade` entries (`criterion`, `status`, `detail`) in grading order immediately after trace grading and rebuilds idempotently on deferred catch-up (`DeterministicGradingIdempotencyKey`).
- **Evaluation Store**: Native evaluation runs persist under `.ztd/data/eval/runs/`; sealed traces and audit databases remain local and digest-bound (`INV-SPEC-DATA-03`).

## Procedures

Confirm current CLI flags via `./ztd public --help` and `./ztd public <subcommand> --help` (`INV-DOC-AUTH-02`).

### Publishing, Status, and Key Rotation

```bash
# Publish campaign records via Gateway route
./ztd public publish /path/to/public_records.jsonl

# Inspect public mirror status (reports feed_drift_checked / feed_drift_error on drift check failure)
./ztd public status

# Generate new ML-DSA-65 key pair and emit signed revocation
./ztd public rotate-key
```

`./ztd test public-loop --candidate <file> --output <file>` runs provider-free qualification covering mirror outages, restart verification, key rotation, private proof-head matching, and public listener isolation ([Testing Guide](../devs/tests.md)).

### Offline Proof Verification

Verify public evidence offline against an independently obtained trusted ML-DSA-65 key registry (`--key-registry` or `--public-key`; self-published keys alone are never trusted per `INV-SPEC-CRYPTO-06`). Keep `runs/<sha256>.jsonl.gz` raw gzip bytes unmodified; download JSON fixtures with content decoding (`curl --compressed`).

```bash
# Verify signed pointer, read model, and settled run bundle (add --artifacts ./delivered for agreement-delivered private files)
./ztd public verify-proof --pointer pointer.json --read-model read-model.json.gz --bundle run.jsonl.gz --run "$RUN_ID" --key-registry trusted-keys.json

# Verify an agreement-delivered plaintext assignment SQLite audit database
./ztd public verify-assignment --db assignment.db --pointer pointer.json --read-model read-model.json.gz --bundle run.jsonl.gz --run "$RUN_ID" --key-registry trusted-keys.json

# Verify an agreement-delivered assignment agent trace (digest, receipt signatures, sentinel brackets)
./ztd public verify-agent-trace --trace assignment-trace.json
```

Explicit offline exports of the internal proof log remain verifiable via `./ztd public verify-proof --segments` with a trusted key.

## Anti-patterns

- **Conflating observe modes**: Using public mirror endpoints for owner-local control, or vice versa (`INV-SPEC-ISO-01`).
- **Redacting or summarizing published evaluation text**: Screening or truncating verbatim model responses, tool results, or grader details instead of enforcing whole-carrier bounds (`INV-SPEC-DATA-02`, `INV-SPEC-DATA-03`).
- **Free text in structural fields**: Placing prose inside structural identifiers or labels instead of verbatim carriers (`INV-SPEC-DATA-02`).
- **Direct public exposure of Gateway**: Pointing external tunnels at Gateway port `8443` instead of the public mirror listener (`8082`).
- **Treating mirror uptime as proof validity**: Relying on mirror availability rather than verifying signed pointers and bundles offline (`INV-SPEC-CRYPTO-06`).

## Links out

- [SSE Streaming](sse.md): Authenticated Gateway event publication and session-scoped delivery.
- [Console Architecture](console.md): Owner-local browser interface and runtime boundaries.
- [Network Architecture](network.md): PKI, mTLS, and listener isolation.
- [Gateway Architecture](gateway.md): Gateway services, protocol surfaces, and trust boundaries.
- [Evaluation Architecture](evals.md): Model campaign evidence, `agent-trace` schemas, witness capabilities, and verification.
- [Model Provenance](model-provenance.md): Storage-side weight attestation and chain-of-custody for scored inference.
- [Public Spectator Guide](../guides/public_spectator.md): Operational setup, bucket sync, and deployment procedures.
- [Troubleshooting Guide](../devs/troubleshooting.md): Feed drift diagnostics and recovery.
