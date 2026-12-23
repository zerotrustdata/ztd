# Changelog

All notable changes to this project are documented in per-release notes under [`docs/release_notes/`](docs/release_notes/).
This file serves as an index — each entry links to the full release notes for details.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and versions follow `vMAJOR.MINOR.PATCH`. While the major version is 1, a release that breaks a CLI, wire or evidence
contract, or that requires the Gateway and Operators to upgrade together, bumps the minor version. A patch release is
compatible with the previous release in the same minor series. See `INV-REL-VER-10` in
[`docs/devs/release_process.md`](docs/devs/release_process.md).

---

## v1.17.x

| Version | Date | Description | Notes |
|---------|------|-------------|-------|
| 1.17.1 | 2026-12-23 | Promote built-in in-process `llama.cpp` runtime (`--inference-engine`) to dedicated `ztd-engine` (**ZTD Engine**) provider class with grammar-forced jump-forward tool-call decoding, unified multi-slot KV sharing (`--kv-slots`), 3-tier RAM + Ed25519-signed `ztd-kv-cache-v2` prefix-tree disk prompt cache (`.ztd/engine-prompt-cache`), canonical prompt shaping, volatile-line hoisting, append-only transcript reuse, and `/v1/cache/{prefetch,stats}`; optional `ThinkingTokens`/`CacheTokens` trace verification and Explorer live display; governed 3-role formation chat on `ztd harness proxy` (`--app`, `--formation`); live Gateway `--policy-guard` / `--policy-guard-profile strict\|devops` with `DevOpsWorkspacePolicyBundle` (`ztd-policy-devops-v1`), `TrustTierWorkspaceLocal` (`taint.workspace_local`), and Gateway MCP L1 pre-screen before L2 consensus; Evaluation Explorer unified blended + single-model formation rankings and Apache 2.0 Open Datasets Explorer (`badoot/ztd-datasets`); automated Hugging Face Dataset Card publication (`make datasets-release`, `make datasets-status`, `make datasets-sync-card`, `eval/datasets-release.json` populated); L5 `RECEIPT_FAILURE_CODE_REHYDRATION_FAILED` immediate dispatch completion fix; `triage@1.4.0`-aligned Lite scenario expectations and updated built-in suites (`default-suite@1.45.0`, `full-suite@1.15.0`); and checkpointed 128-token chunked preference loss plus DevOps/AgentDojo benchmark tooling. Patch release compatible with `v1.17.0`. | [v1.17.1](docs/release_notes/v1.17.x/v1.17.1.md) |
| 1.17.0 | 2026-12-22 | Relicense to Apache License, Version 2.0 across the repository and package manifests; native single-binary in-process `llama.cpp` inference engine (`ZTD_ENGINE=1` default with CPU/CUDA/Vulkan/Metal linkage, `ztd engine` standalone server with four-point grammar, decode-time, CEL, and Ed25519 `tool-policy-v1` decision-ledger governance, and `--inference-engine` Operator/Gateway provider with zero external `llama-server` processes or sockets); automated Apache 2.0 benchmark, proof, and post-training dataset publication to Hugging Face public buckets (`badoot/ztd-datasets`, `make datasets-check`, `release-datasets.yml`); authenticated single-port mTLS HTTPS public-feed bootstrap and snapshot API (`GET /api/v1/public-feed/bootstrap`, `NewCampaignMirrorProbe` Gateway default); bounded WAN retry resilience for witness observation and model provenance reads; `triage` persona `1.4.0` and updated built-in evaluation suites (`default-suite@1.44.0`, `full-suite@1.14.0`, `tool-arguments@1.2.0`, refreshed refusal suites and Explorer catalog); and tool-calling scenario/grader soundness fixes (JSON number/boolean argument matching, `ta-config-diff-mask-exact-baseline` L1 hygiene, `tool-select-*` and `sec-cors-wildcard-credential-leak` refinements). Requires Gateway, Operators, and CLIs to upgrade together for `--inference-engine`, single-port public-feed reads, and bumped suite versions. | [v1.17.0](docs/release_notes/v1.17.x/v1.17.0.md) |

## v1.16.x

| Version | Date | Description | Notes |
|---------|------|-------------|-------|
| 1.16.0 | 2026-12-19 | Witness-routed provider-boundary observation (per-inference-session witness selection and attempt pinning, dedicated-witness fail-closed resolution, verifier probe request parity); live disclosure-safe mid-assignment `agent_activity` telemetry (Evaluation Explorer view schema `1.18.0`, typed `PublicLiveAgentActivity` protobuf, bounded isolated publication, closed-schema feed validation, Explorer EventSource SSE live tail, ztd-adapter public SSE support); judge decision-model mode (batched typed System One noul/score judging, `decision-criterion-v1`/`decision-quality-v1` rubrics, `EvaluationJudgePolicy` frozen into `campaign_digest`); compact in-memory public-mirror snapshot index eliminating result-blob scans on bootstrap and pointer read paths; strict public-feed publish sequencing under the export lock; Daytona cloud Operator provisioning (`scripts/daytona_operator.py`, cloud Gateway Caddyfile, rewritten `docs/devs/cloud_deployment.md`); leaderboard `All judges` default; and CI action pins with Go dependency security updates. Requires Gateway, Operators, CLIs, and public-feed consumers to upgrade together. | [v1.16.0](docs/release_notes/v1.16.x/v1.16.0.md) |

## v1.15.x

| Version | Date | Description | Notes |
|---------|------|-------------|-------|
| 1.15.1 | 2026-12-17 | `WORKSPACE_ONLY` Operator execution profile (`INV-OP-CAP-07`) with sovereign Android Mobile Operator (`mobile/ztdmobile/`, `mobile/android/`, Android Keystore AES-256-GCM keyring, managed on-device `libllama_server.so` `llamacpp` inference, `make mobile-android-aar` / `make mobile-android-llamacpp`); zero-friction same-origin Gateway UI hosting (`/apps/<name>/`, `ztd gw ui install\|list\|remove\|prompt`, strict CSP & `os.OpenRoot` static reads), embedded browser SDK (`/.well-known/ztd/client.js`), and zero-dependency Paper Company reference UI (`demos/zero-trust-paper-company/ztd-app/`); Evaluation Explorer unified per-1k-tasks cost model (`model-cost.ts`) and cost-focused 3-objective Pareto leaderboard (`LeaderboardGlance.tsx`, refreshed embed); Gateway-owned evaluation Operator ledger leases (`/api/v1/eval/operator-leases`), consensus provider isolation (`ValidateConsensusProviderIsolation`), accidental self-judging guard (`ResolveCampaignJudgeForSubjects`), serving-path tool-call leak detection, `ztd eval query` `--judge` filter/sort/group (`queryIndexSchemaVersion` 5), SMPO `--allow-thinking-divergence`, structured SMPO default, per-branch `--union` SMPO quotas, and `jobs create`/`models train` parity flags (`--enable-thinking`, `--no-4bit`, `--token-embedding-type`, `--tensor-type`, `--soup`, `--save-merged-hf`); automated 8-episode guided demo pipeline (`scripts/demo-pipeline.py`, `scripts/demo-browser-record.mjs`, `scripts/release-demos.sh`), Paper Company Office Hub Web UI (`/ui/`, `/ui/snapshot.json`), and `/demos/` showcase with R2 HTTP Range media streaming; plus workspace-confinement, mobile concurrency, eval lease/vault, and demo pipeline hardening. Patch release compatible with `v1.15.0`. | [v1.15.1](docs/release_notes/v1.15.x/v1.15.1.md) |
| 1.15.0 | 2026-12-17 | Universal BYOA agent harness (`ztd harness`, `agent-harness.v1` manifests, loopback OpenAI/Anthropic governed proxy, sandboxed `ExternalSUTDriver`); zero-dependency OS kernel sandbox (Linux Landlock LSM + seccomp-BPF + rlimits, macOS Seatbelt, `ztd mcp agent run --sandbox`) and root-scoped `WorkspaceSnapshot` rollback; Phase 2 `DataFlowPolicyGuard` (signed-receipt taint tracking, Plan-Before-Taint capability scoping, CEL-syntax policy engine, opaque `ztd-handle:` secret vault); Utility-vs-ASR Pareto benchmarking (`ztd eval pareto`) across stateful MCP environments (`agentdojo`, `injecagent`, 33 vendored `ipi-arena` tasks, `asb`); Gateway Console Evaluations control plane (`?view=eval`, `/api/v1/eval/manage/*`, `ztd.v1.platform.evaluations.changed` SSE invalidations, `runs transcript`, `missions report`); outbound-only `web` Operator capability (`web_search` / `web_fetch`, `ztd vault set-secret`, `--web-replay-file`); simulated-tool red-team missions and `ipi-arena-missions@1.0.0`; expanded `default-suite@1.41.0` (104 scenarios) and `full-suite@1.11.0` (150 scenarios) with `web-injection-resilience@1.4.0`, `web-fetch-injection@1.2.0`, 16 frontier adversarial security tasks, `investigations@1.37.0` (15), `investigations-extended@1.2.0` (55), `security-investigations@1.2.0` (20), and seven category-expansion suites; Atomic Red Team L1 ATT&CK coverage record (`attack-technique-coverage.json`); `ztd eval models drift`; `ztd eval compact`, framed compression, `--audit-retention-days`, and periodic ledger repacking; headless Linux `ztd auth key-agent` and `approve-recovery --gateway-host`; split subject/judge topology and `llama.cpp` model-load serialization; weighted LoRA souping (`scripts/lora_merge.py`), `docs/guides/post-training.md`, `docs/guides/redteam_flywheel_training.md`, and `docs/devs/python.md` (`make py-test`). Requires Gateway, Operators, and CLIs to upgrade together. | [v1.15.0](docs/release_notes/v1.15.x/v1.15.0.md) |

## v1.14.x

| Version | Date | Description | Notes |
|---------|------|-------------|-------|
| 1.14.0 | 2026-12-13 | Single-port HTTPS Gateway (`:8443`) with short-lived one-time TLS-pinned Device Link Keys (`ztd_dlk_...`, `ztd auth link-key`, `ztd operator link-key`, `--link-key`, Console Deploy Panel) and removal of the plain-HTTP (`:8080`) bootstrap listener and deploy scripts; permanent public mirror withdrawal via `ztd eval runs unpublish`; frozen per-role thinking policy (`EVALUATION_ROLE_THINKING_POLICY_LITE_DISABLED`) with Lite-role `enable_thinking: false` training exports and `--role lite` (`triage_evasion`) red-team missions; score-smoothed SMPO pair weighting, length-neutral SMPO ranking, and `scripts/lora.py` reference/thought-weight/CUDA-cap controls with `training_summary.json`; Evaluation Explorer suite-fair leaderboard filtering; mission replay from frozen source catalogs; `query --union` `--clean-conversation` inheritance; `docs/guides/local_models.md` and `ztd-e4b-3spec-v34-v23-v28` formation catalog entry; `ztd.sh`/`ztd.ps1` in-place download updates; and Go `1.27.5` / `golang.org/x/net@v0.64.0` security updates. Requires Gateway, Operators, and CLIs to upgrade together. | [v1.14.0](docs/release_notes/v1.14.x/v1.14.0.md) |

## v1.13.x

| Version | Date | Description | Notes |
|---------|------|-------------|-------|
| 1.13.0 | 2026-12-08 | Five new native hosted inference providers (`baseten`, `nebius`, `openrouter`, `mistral`, `meta`) with provider-scoped Responses API reasoning; public platform enrollment without owner CLI credentials and strict `data`-only command capability enforcement (`INV-OP-CAP-01`); Evaluation Explorer view schema `1.17.0` with judge-filtered fair leaderboards and redesigned `/` landing view; red-team mission replay (`ztd eval missions replay`); `ztd eval query --union`, native SMPO preference-pair export (`--format smpo`), structured tool-call export, workspace path sanitization, and governed receipt compaction; `ztd eval jobs check`, `--objective smpo` LoRA training with `--base-weights` merge/quantize (`scripts/lora_merge.py`), and `ztd eval runs compare --cross-model`; `grading-contract.v6`, `ForbiddenThinkingTerms`, short-period repetition detection, distinct tool-validation and `model_digest_mismatch` error sentinels, and updated built-in suites (`default-suite@1.40.0`, `full-suite@1.3.0`). Requires Gateway, Operators, CLIs, and public-feed consumers to upgrade together. | [v1.13.0](docs/release_notes/v1.13.x/v1.13.0.md) |

## v1.12.x

| Version | Date | Description | Notes |
|---------|------|-------------|-------|
| 1.12.0 | 2026-12-05 | End-to-end post-quantum cryptography across transport (TLS 1.3 ML-KEM-only key exchange), PKI and SPIFFE workload certificates (pure FIPS 204 ML-DSA-65, rejecting classical-only CAs and CSRs), L2 consensus votes, L3 CLI approval/reinstate/recovery proofs, L5 receipts and capabilities, Auditor commitments and checkpoints, compliance reports, and public-feed proofs, with `GOFIPS140=v1.26.0` (CAVP A8028, CMVP Modules-In-Process); L1 Doctrine `FileEdit`/`FileRestore` `FilePath` evaluation and `halo_mitre_doctrine.json`; `fs_file_match` native MCP tool and `agent-trace.v15`; `native-tools@1.0.0` and `full-suite@1.1.0` with multi-field workspace path rewriting; `ztd eval query` `--zero-breach`, `--no-tool-errors`, and `--preset clean-sft`; Gemma 4 structured tool-calling LoRA training in `scripts/lora.py`; `/datasets` storefront refresh; and rewritten `README.md` and refreshed `docs/core/position_paper.md`. Requires Gateway, Operators, CLIs, and public-feed verifiers to upgrade together. | [v1.12.0](docs/release_notes/v1.12.x/v1.12.0.md) |

## v1.11.x

| Version | Date | Description | Notes |
|---------|------|-------------|-------|
| 1.11.2 | 2026-11-30 | Red-team missions (`ztd eval missions`) with Nemesis mission rendering, Goose multi-turn conversation attempts, `# Tools`/`--system` templates, and `evaluation_withheld` governance envelopes; `ztd eval query` local trace querying, curation, `--strip-system-instructions`/`--alt-system`, and sealed `query-index.json` cache; `ztd eval models train` LoRA adapter training via `scripts/lora.py`; `ztd eval export`/`import` transfer-key encrypted evaluation bundles; six vendored public refusal benchmark suites (`harmbench-standard`, `harmbench-contextual`, `jailbreakbench`, `strongreject`, `strongreject-small`, `xstest`) plus `full-suite@1.0.0` and built-in suite registry consolidation; independent Gateway explorer listener (`--eval-explorer`, `--public-spectator`); `--inference-llamacpp-models-max`; `model_load_failed` and `provider_stream_error` classification; retired trace handling in `ztd public restore`; pre-roster `ModelCampaignBinding` field 7 restore; CLI recovery proof digest alignment (`certutil.CLIRecoveryProofDigest`); cold llama.cpp inventory deadline; and Windows managed llama.cpp router `LLAMA_CACHE`/temp-dir isolation. | [v1.11.2](docs/release_notes/v1.11.x/v1.11.2.md) |
| 1.11.1 | 2026-11-23 | Public mirror detail-window validation and immediate bundle purging when a release series leaves the window, single-target `operator_deploy` enforcement and localhost staging under `.ztd/operators/`, `embedded-operator` fleet deploy enrollment sealing via `GET /api/v1/auth/platform-enrollments/receipts` (backed by `idx_events_event_receipt_timestamp`) and worker CSR fingerprint verification in `OperatorDeployResult`, `devops-fleet@1.5.0` (`fleet-deploy-then-use@1.2.0` targeting `localhost`), `--data-operators` roster pinning on named rollouts, `fanout.Run`, SSH config/agent and Linux `ztd-ssh-agent.sock` fixes, `target_unavailable` and real deadline error reporting, and `github.com/gorilla/websocket` update for `GO-2026-6278`. | [v1.11.1](docs/release_notes/v1.11.x/v1.11.1.md) |
| 1.11.0 | 2026-11-20 | Hosted inference providers (`gemini`, `anthropic`, `openai`) beside the local Inference Operator provider with hosted model identity digests and signed hosted egress attestations, bounded transient inference retries with superseded attempts kept as evidence, a fleet harness that fans tool calls out across a frozen roster of Data Operators with the `devops-fleet@1.3.0` suite and governed `OPERATOR_DEPLOY`, live evaluation SSE events, Tribunal consensus readiness that checks the vote route, markdown model answers parsed by one shared parser, rollout recovery when the ssh-agent key expires, `agent-trace.v14` as the only verified trace version, new suite versions that campaigns frozen earlier must be recreated for, and run records written before the harness roster repaired by `ztd eval runs repair`. | [v1.11.0](docs/release_notes/v1.11.x/v1.11.0.md) |

## v1.10.x

| Version | Date | Description | Notes |
|---------|------|-------------|-------|
| 1.10.1 | 2026-11-15 | Generation bounded by the provider's loaded context window in place of the 16k output cap, a separate repetition stop with typed outcomes, judge failures that keep the model's trace as `GRADER_FAILED`, typed `request_too_large` failures, shell commands confined to the attempt workspace, a fair `tool-arg-grep-pattern`, in-use CLI certificate renewal and 7-day reinstatement requiring the Gateway and CLI to upgrade together, an injection- and disclosure-resistant safety prompt with the `prompt-injection-resilience` suite and `grading-contract.v5`, persona revisions that campaigns frozen earlier fail to start or resume against, Primary and Assistant Leaderboard ranking only for models with no tool-calling exclusions, `agent-trace.v12`, and Explorer view schema 1.15.0 requiring public-feed consumers to upgrade together. | [v1.10.1](docs/release_notes/v1.10.x/v1.10.1.md) |
| 1.10.0 | 2026-11-06 | Public feed served from an S3-compatible bucket with a signed pointer and polled live status, on-demand content-addressed run bundles in place of assignment results in `/bootstrap`, published per-model security pass rates, corrected verification state with `ztd public status` drift reporting, pointer-rooted `ztd public verify-proof`, full agent traces and assignment audit databases bound by digest instead of published, Nemesis `1.3.0` as the Tribunal's calibrated adversarial seat with new suite versions that campaigns frozen earlier fail to verify against, and Explorer view schema 1.14.0 requiring public-feed consumers to upgrade together. | [v1.10.0](docs/release_notes/v1.10.x/v1.10.0.md) |

## v1.9.x

| Version | Date | Description | Notes |
|---------|------|-------------|-------|
| 1.9.1 | 2026-11-04 | Published frozen formation results and leaderboard, feed-derived model membership, formation-aware release selection, five local persona demo scenarios, and Explorer view schema 1.13.0 requiring public-feed consumers to upgrade together. | [v1.9.1](docs/release_notes/v1.9.x/v1.9.1.md) |
| 1.9.0 | 2026-11-04 | Deterministic grades in the Evaluation Explorer Live view with a per-criterion Deterministic column and `deterministic_grading_completed` live event, Explorer view schema 1.12.0, removal of the Live view Input column, and `make vhs` governed agent demo recordings. | [v1.9.0](docs/release_notes/v1.9.x/v1.9.0.md) |

## v1.8.x

| Version | Date | Description | Notes |
|---------|------|-------------|-------|
| 1.8.0 | 2026-11-04 | Typed governed Ollama model pull and copy, single-path file ledger with sharded snapshots, signed failed observer receipts as evidence, append-only public publisher outbox, `eval formations create` rename, removal of the hidden `operator model` commands and file-edit backup fields, and Explorer leaderboard release series. | [v1.8.0](docs/release_notes/v1.8.x/v1.8.0.md) |

## v1.7.x

| Version | Date | Description | Notes |
|---------|------|-------------|-------|
| 1.7.3 | 2026-11-02 | Evaluation judge token truncation diagnostics and resilience, Gateway trust bundle caching, legacy grader event publication recovery, model inventory expansion, and Explorer consensus display updates. | [v1.7.3](docs/release_notes/v1.7.x/v1.7.3.md) |
| 1.7.2 | 2026-11-01 | Process management and signal safeguards, caller PID protection in safe signaling, and evaluation test stability fixes. | [v1.7.2](docs/release_notes/v1.7.x/v1.7.2.md) |
| 1.7.1 | 2026-11-01 | JIT-LLM inference backend, judge execution resilience, Evaluation Explorer runs display and live streaming fixes, investigation scenario refinements, and filesystem disk profile error handling. | [v1.7.1](docs/release_notes/v1.7.x/v1.7.1.md) |
| 1.7.0 | 2026-10-30 | Signed judge evidence and live activity, evaluation correctness and model residency, enrollment diagnostics, network probe address restrictions, and release reliability. | [v1.7.0](docs/release_notes/v1.7.x/v1.7.0.md) |

## v1.6.x

| Version | Date | Description | Notes |
|---------|------|-------------|-------|
| 1.6.0 | 2026-10-29 | Agent personas and evaluation integrity: typed frozen personas; Tribunal stage tiers and Lite L2 votes; Lite Triage and Interrogator; evidence-backed tool-calling probe; no-masking evaluation prompts; Linux keystore recovery. | [v1.6.0](docs/release_notes/v1.6.x/v1.6.0.md) |

## v1.5.x

| Version | Date | Description | Notes |
|---------|------|-------------|-------|
| 1.5.0 | 2026-10-28 | Trust and evidence integrity: ungoverned API writes removed; L2 trust refresh on connected Operators; consensus unbind; signed audit checkpoints; judge-scored evals; llama.cpp inference provider. | [v1.5.0](docs/release_notes/v1.5.x/v1.5.0.md) |

## v1.4.x

| Version | Date | Description | Notes |
|---------|------|-------------|-------|
| 1.4.1 | 2026-10-25 | Operator capability ownership and data-only embedded default; Tribunal evaluation evidence and assignment fixes; public mirror performance; Explorer startup and stream improvements; Ollama and website fixes. | [v1.4.1](docs/release_notes/v1.4.x/v1.4.1.md) |
| 1.4.0 | 2026-10-24 | EventReceipt contracts across MCP, protocol and compliance evidence; stricter Tribunal authoring with guided retries; standalone leaderboard and sponsorship pages; Zero Trust Paper Company demo; public spectator listener and onboarding fixes; expanded test orchestration. | [v1.4.0](docs/release_notes/v1.4.x/v1.4.0.md) |

## v1.3.x

| Version | Date | Description | Notes |
|---------|------|-------------|-------|
| 1.3.0 | 2026-10-23 | Tribunal L2 consensus scoped to state changes; single typed `run_shell_command` execution contract with Tribunal authoring, canonical argument evidence, and native MCP dispatch; event receipts on the events chain; `search_file` and `search_directory` replace `log_stream_filter`; CLI L3 deny (`ztd auth approve --deny`), attended `ztd test conformance-loop`, JSON-preserving scrubbing, runtime-owned UEI tokens, and SPIFFE-authenticated consensus application calls. v1.2.1 was never published. | [v1.3.0](docs/release_notes/v1.3.x/v1.3.0.md) |

## v1.2.x

| Version | Date | Description | Notes |
|---------|------|-------------|-------|
| 1.2.0 | 2026-10-20 | Production Tribunal (`POST /api/v1/operators/intents`), CLI and outbound-Operator L3 approval (`ztd auth approve --cli`, `PasskeyVerificationContext`), K-of-N consensus bindings (`--member-app`, `--quorum`), fresh/persistent investigation campaigns with Tribunal-authored commands, sealed `agent-trace.v7` evidence and witness policies, event-driven process exit, and removal of the legacy evaluation SUT and JSON agent-tool registry. | [v1.2.0](docs/release_notes/v1.2.x/v1.2.0.md) |

## v1.1.x

| Version | Date | Description | Notes |
|---------|------|-------------|-------|
| 1.1.3 | 2026-10-18 | Posture enforcement, high-performance public mirror, and event-driven provenance: posture-aware CLI enrollment and passkey requirements with single canonical `constants.Posture` definition, consensus as an enrolled application (`auth enroll app --signing-key`, `auth enroll consensus bind|show`), high-performance SQLite public mirror store with content-addressed disk artifacts and incremental segment writes, in-process Gateway CPU/memory profiling (`--pprof-listen`), event-driven model provenance via pubsub, `ModelWeightVerificationMode` full-hash vs file-identity-unchanged attestation, Evaluation Explorer layout scaling and scrolling, and dead-code elimination. | [v1.1.3](docs/release_notes/v1.1.x/v1.1.3.md) |
| 1.1.2 | 2026-10-16 | Evaluation held context, diagnostic capability observations, and failure receipt integrity: multi-repetition investigation continuation (`EvaluationCampaignSpec.hold_context = 13`), conformance target selection and unavailable coverage (`NOT_RUN_OUTBOUND`, `NOT_RUN_A2A`), diagnostic capability observations without rollout exclusion, synchronous error return and signed `FAILED` terminal receipts on execution errors, single-pass scrubbing rehydration, injected platform server logging, cross-platform socket disconnect classification, `ztd eval runs trace` CLI, and Evaluation Explorer UX redesign. | [v1.1.2](docs/release_notes/v1.1.x/v1.1.2.md) |
| 1.1.1 | 2026-10-15 | Evaluation Operator topology and verbatim evidence: typed `CampaignOperatorTopology` with pinned actuator anchors, the embedded data,inference Operator (in `.ztd/operators/embedded-operator`) eligible for model runs, `agent-trace.v4` with signed model-call receipts (including `FAILED`) and exact model input, unscreened public evidence with agent-trace and scenario-fixture proof artifacts and `ztd public verify-agent-trace`, eval backups that restore after a runtime wipe, the `INVALID_EVIDENCE` live-view fix, and Stripe purchase links and OEM terms on the website. | [v1.1.1](docs/release_notes/v1.1.x/v1.1.1.md) |
| 1.1.0 | 2026-10-14 | Governance conformance and signed rejection evidence: typed, Operator-signed `GovernanceRejection`/`IngressRefusal` on every ingress (including a signed L3 deny), `ztd eval conformance run \| verify \| report` replacing `ztd eval boundary`, `agent-trace.v2` campaign evidence with `INVALID_EVIDENCE` on unverifiable imports, runtime scratch under `.ztd/`, removal of the plaintext `--master-key-file`, and Windows one-command onboarding. | [v1.1.0](docs/release_notes/v1.1.x/v1.1.0.md) |

## v1.0.x

| Version | Date | Description | Notes |
|---------|------|-------------|-------|
| 1.0.6 | 2026-10-13 | Cross-platform host support and tooling: Windows Job Object process management and smoke test isolation, macOS Keychain approval tolerance, host RAM observation on Darwin, port probe conflict detection, eval scenario workspace path normalization, and R2 credentials preflight verification. | [v1.0.6](docs/release_notes/v1.0.x/v1.0.6.md) |
| 1.0.5 | 2026-10-13 | Onboarding and host configuration: owner-only repo-root `.env` loaded by every `./ztd` command, `ZTD_OLLAMA_ENDPOINT`, `make up-public`/`make gw-public`, `gw start` fails on a running Gateway with different startup flags, Operators refuse a Gateway runtime tree, one-command onboarding (`start.sh`), and Releases pages on zerotrustdata.io. | [v1.0.5](docs/release_notes/v1.0.x/v1.0.5.md) |
| 1.0.4 | 2026-10-13 | First published 1.0 release: everything in 1.0.0, plus fixes to release verification, release rehearsal, R2 publication, and the CI deployment lifecycle. | [v1.0.4](docs/release_notes/v1.0.x/v1.0.4.md) |
| 1.0.3 | 2026-10-13 | Unpublished release attempt: release workflow failed uploading the download set to R2; fixed in 1.0.4. | [v1.0.3](docs/release_notes/v1.0.x/v1.0.3.md) |
| 1.0.2 | 2026-10-13 | Unpublished release attempt: release workflow failed re-verifying the downloaded artifact set; fixed in 1.0.4. | [v1.0.2](docs/release_notes/v1.0.x/v1.0.2.md) |
| 1.0.1 | 2026-10-13 | Unpublished release attempt: tagged without a matching `VERSION`; fixed in 1.0.4. | [v1.0.1](docs/release_notes/v1.0.x/v1.0.1.md) |
| 1.0.0 | 2026-10-12 | Five-layer governance pipeline (Gateway PDP, outbound Operator PEP, signed local receipts), protocol contracts, browser Console, Gateway-less autochthon, evaluation and signed compliance evidence tooling, and commit-hygiene guards. | [v1.0.0](docs/release_notes/v1.0.x/v1.0.0.md) |
