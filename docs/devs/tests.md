---
doc_id: tests
title: Testing Guide
audience: maintainers and coding agents
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - internal/cli/cmd/test/
  - internal/testutil/
  - Makefile
  - test/e2e/
  - test/fixtures/
related:
  - docs/devs/devs.md
  - docs/devs/codemap.md
  - docs/devs/docs.md
  - docs/devs/release_process.md
  - docs/devs/troubleshooting.md
when_to_read: Running tests, writing regression tests, adding fixtures, or updating test workflows.
do_not_use_for:
  - Coding standards and general invariants (docs/devs/devs.md)
  - Documentation audit and generation workflow (docs/devs/docs.md)
  - Release procedure and compliance bundles (docs/devs/release_process.md)
  - Diagnostic triage and recovery (docs/devs/troubleshooting.md)
  - Package and runtime ownership maps (docs/devs/codemap.md)
---

# Testing Guide

## Purpose

Defines the four-tier test model, execution entry points, fixture lifecycle, specialized test harnesses, and testing invariants for the ztd Go platform, Console, and protocol packages.

The platform enforces a four-tier test architecture:
- **Tier 1 (Unit)**: Fast, in-memory, hermetic unit tests that execute without a running platform, external databases, or network listeners. Parallel across packages.
- **Tier 2 (In-Process Integration)**: In-process integration tests exercising real local SQLite databases, local PKI generation, pub/sub, and the in-process Gateway with race detection on non-Windows hosts. Banned from calling `t.Parallel()`.
- **Tier 3 (Live Platform E2E)**: End-to-end tests exercising deployed service boundaries, including steady-state platform verification, multi-Operator scale, and stateful enrollment topologies.
- **Tier 4 (External-Service Integration)**: Tests calling live external LLM providers or remote cloud services. These require dedicated opt-in targets and credentials and do not run in default CI. The repository has no general `ztd test` Tier 4 command. The dedicated live-provider gate is `ztd test eval-loop --live-ollama-endpoint <url> --live-model <name>`; other Tier 4 tests use the owning package's documented target.

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
  - [Test execution (`INV-TEST-RUN`)](#test-execution-inv-test-run)
  - [Test structure and isolation (`INV-TEST-ISO`)](#test-structure-and-isolation-inv-test-iso)
  - [Fixture lifecycle (`INV-TEST-FIX`)](#fixture-lifecycle-inv-test-fix)
- [Owned surfaces](#owned-surfaces)
- [Procedures](#procedures)
  - [Run the Full Suite](#run-the-full-suite)
  - [Run Test Tiers](#run-test-tiers)
  - [Run Specialized Test Harnesses](#run-specialized-test-harnesses)
  - [Cross-Component Test Execution](#cross-component-test-execution)
  - [Onboarding Script Tests](#onboarding-script-tests)
  - [Add a Hermetic Command Test](#add-a-hermetic-command-test)
  - [Native Windows Tests](#native-windows-tests)
  - [Diagnose Slow Tests](#diagnose-slow-tests)
  - [Qualify Operator Deployment](#qualify-operator-deployment)
  - [Run the Release Smoke](#run-the-release-smoke)
  - [Profile Integration Tests](#profile-integration-tests)
  - [Scale-Test Cohorts](#scale-test-cohorts)
  - [Write a behavior test](#write-a-behavior-test)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

Ids are stable. Append the next free number in a topic. Do not renumber.

### Test execution (`INV-TEST-RUN`)

| ID | Rule |
| :--- | :--- |
| INV-TEST-RUN-01 | Platform suites MUST run through `./ztd test ...` or root Makefile targets. MUST NOT invoke `go test` directly for platform suites (protocol package targets are the exception). |
| INV-TEST-RUN-02 | Tier 1 tests MUST stay independent of a running platform, network, or external databases. |
| INV-TEST-RUN-03 | Tier 2 and Tier 3 tests MUST exercise real local or deployed boundaries. MUST NOT mock internal services, database clients, or cross-component communication in those tiers. |
| INV-TEST-RUN-04 | Integration (Tier 2) and E2E (Tier 3) tests MUST NOT call `t.Parallel()`. |
| INV-TEST-RUN-05 | Tier 4 tests requiring external network access, live LLM endpoints, or cloud credentials MUST be isolated behind a dedicated gate and executed through an explicit target. Tiers 1 through 3 MUST NOT depend on external APIs or credentials. |

### Test structure and isolation (`INV-TEST-ISO`)

| ID | Rule |
| :--- | :--- |
| INV-TEST-ISO-01 | Tests MUST be table-driven where applicable and MUST use descriptive names stating the exact behavior verified. MUST NOT use generic test names like `TestCoverage`, `TestMisc`, or `TestEdgeCases`. |
| INV-TEST-ISO-02 | Tests MUST use `testutil.TempDir(t)` for isolated runtime roots and pass resulting base directories to `fs.NewRuntimeFileService` and `paths.InitWithBase`. MUST NOT append `.ztd` manually. |
| INV-TEST-ISO-03 | Tests MUST NOT change the working directory to align runtime state. A working-directory change is permitted only for behavior requiring directory discovery (e.g. functions that call `os.Getwd`, Swagger source discovery), and MUST restore the original directory. Use `t.Chdir` or `cmdtest.ChdirTemp(t)` (`internal/cli/cmd/cmdtest/chdir.go`), which restore it on cleanup; a bare `os.Chdir` MUST register its own `t.Cleanup`. Tests that change directory MUST NOT call `t.Parallel()`. |
| INV-TEST-ISO-04 | Tests MUST use typed constants from `internal/constants/` for statuses, paths, reason strings, and permissions instead of ad hoc string literals. |
| INV-TEST-ISO-05 | Tests discovering user configuration MUST isolate both `HOME` and `USERPROFILE` with `t.Setenv`; Go's `os.UserHomeDir` reads `USERPROFILE` on Windows. Browser approval tests MUST inject browser openers so automated suites do not launch real browsers. |
| INV-TEST-ISO-06 | `ztd test` runners MUST start test, smoke, and scale child processes without the registry `secret` and `user_endpoint` keys (`config.WithoutUserEnv`), so the developer's `.env` and shell credentials never reach a test process. Tests needing one of these keys MUST set it with `t.Setenv`. |
| INV-TEST-ISO-07 | A test MUST assert an observable result of the production function under test: a returned value, a typed error (`require.ErrorIs` / `assert.ErrorIs`), a persisted row, or a published message. MUST NOT pass by ignoring that function's error, by asserting only that the call did not panic, or by comparing a value to itself. A compile-time interface check MUST be a package-level `var _ Interface = Impl{}` assignment, not a `Test` function. |

### Fixture lifecycle (`INV-TEST-FIX`)

| ID | Rule |
| :--- | :--- |
| INV-TEST-FIX-01 | `NewGatewayFixture` registers its own teardown via `t.Cleanup`. Callers MUST NOT close databases, stop the Gateway, or close downstream servers a second time. |
| INV-TEST-FIX-02 | Temporary credentials and fixture resources MUST register cleanup with `t.Cleanup`. Setup helpers MUST NOT use helper-local `defer` statements that run before test bodies. |
| INV-TEST-FIX-03 | Tests MUST provide explicit cancellation contexts and join background goroutines before test completion. |
| INV-TEST-FIX-04 | Fixtures MUST construct only the dependencies and population needed to verify the test's boundary. Store-only tests MUST use real local stores without constructing unrelated Gateway, PKI, or transport services. Shared fixtures MUST NOT expand automatically to an entire production catalog; full-catalog and scale behavior MUST have dedicated tests. |

## Owned surfaces

| Claim | Path | Verify |
| :--- | :--- | :--- |
| Test tiers and CLI commands | `internal/cli/cmd/test/test.go` | `./ztd test --help` |
| Chaos testing harness and summary | `internal/tools/chaos/`, `internal/cli/cmd/test/chaos.go` | `./ztd test chaos --help`, `./ztd test summary` |
| Public loop qualification harness | `internal/cli/cmd/test/public_loop.go` | `./ztd test public-loop --help` |
| Bucket publisher, journal, and bucket client | `internal/services/gateway/public_bucket_publisher_integration_test.go`, `public_bucket_publisher_test.go`, `public_bucket_config_test.go` | `./ztd test integration --pkg ./internal/services/gateway --run 'TestBucketPublisher_|TestBucketJournal_|TestPublicBucket'` |
| Bucket S3 fixture | `internal/services/gateway/public_bucket_s3_fixture_test.go` | Used only by the bucket tests above. It is an in-process S3-compatible endpoint and a Cloudflare purge endpoint. It replaces the external bucket and API, and nothing else. |
| Public layout objects | `internal/services/gateway/public_mirror_layout_integration_test.go` | `./ztd test integration --pkg ./internal/services/gateway --run 'TestPublicMirrorLayout_'` |
| Public layout qualification | `internal/cli/cmd/test/public_loop.go` (`verifyPublicLoopLayout`, `verifyPublicLoopProofHead`, `verifyPublicLoopProofRouteAbsent`) | `./ztd test public-loop --help`. The loop reads `pointer.json`, checks that the read model it names hashes to `read_model_sha256`, and checks the `live/status.json` schema version. After the final mirror restart it reads the private, ingest-token-authenticated `GET /proof-root` and requires its source, segment index, proof root, and artifact count to match the pushed signed proof segment. It also requires the public listener to return 404 for the accepted proof artifact's `/proofs/<artifact-id>` URL. |
| Operator fleet scale qualification | `internal/cli/cmd/test/scale.go`, `test/e2e/operator_fleet_e2e_test.go` | `./ztd test scale --help`, `make test-scale` |
| Makefile platform test targets and coverage exclusions | `Makefile` (`TEST_PKGS`, `COVERAGE_EXCLUDE_PKGS`) | `make test`, `make test-unit`, `make test-engine-llama`, `make test-integration`, `make test-enrollment-burst`, `make test-operator-burst`, `make test-coverage`, `make test-cross-enrollment`, `make test-scale`, `make test-airgap` |
| Platform CI scope | `.github/workflows/build-and-test.yml`, `.github/workflows/build-and-test-fips.yml` | Workflow job steps and `Makefile` CI targets |
| Cross-component test targets | `Makefile`, `web/console/`, `protocol/` | `make console-test`, `make ci-protocol` |
| Onboarding script tests | `scripts/test-onboarding.sh`, `scripts/onboarding/` | `make test-onboarding`, `make test-onboarding-docker` |
| Integration Gateway fixture | `test/fixtures/gateway_fixture.go` | `NewGatewayFixture` |
| Gateway-local client identity | `test/fixtures/cli_identity.go` | `BootstrapCLIIdentity` and `CreateCLIMTLSClient` |
| Production eval stack | `test/fixtures/eval_stack.go`, `test/fixtures/scripted_ollama.go` | `NewEvalStack`, `TestEvalStackUsesDistinctOutboundOperatorRoots`, `TestRunsExecute_RealStack` |
| File service test isolation | `internal/testutil/paths.go`, `internal/services/fs/file_service.go` | `testutil.TempDir` |
| Socket test tags and serial boundary tests | `internal/testutil/test_tiers_test.go` | `TestTestTiers_ListenersRequireIntegrationAndBoundaryTestsStaySerial` |
| Cross-platform port probes | `internal/netutil/port_probe_windows.go`, `internal/netutil/port_probe_windows_integration_test.go`, `internal/netutil/port_probe_other_integration_test.go` | `TestTCPPortProbe_BindsWithoutAcceptingConnectionsAndReleasesPort`, `TestTCPPortProbe_RejectsIPv4AndIPv6LoopbackConflicts`, `TestTCPPortProbe_RejectsWildcardAndLoopbackConflictsAndReleasesPort` |
| Cross-process evaluation loop qualification | `internal/cli/cmd/test/eval_loop_e2e_test.go` | `./ztd test eval-loop --help` |
| Cross-process conformance loop qualification | `internal/cli/cmd/test/conformance_loop.go`, `internal/cli/cmd/test/conformance_loop_e2e_test.go` | `./ztd test conformance-loop --help` |
| Isolated governed release smoke | `internal/cli/cmd/test/release_smoke.go`, `internal/cli/cmd/test/release_smoke_test.go` | `./ztd test release-smoke --help` |
| Process-tree containment (Tier 2) | `internal/proctree/tree_integration_test.go`, `internal/proctree/tree_unix_integration_test.go`, `internal/proctree/tree_linux_integration_test.go`, `internal/proctree/tree_windows_integration_test.go` | `./ztd test integration --pkg ./internal/proctree`. Covers tree kill reaching grandchildren, `Release` leaving the tree running, `Terminate` signalling the group, Linux parent-death signal, and Windows Job Object containment. |
| Managed llama.cpp server supervision (Tier 1 and Tier 2) | `internal/services/inference/llamacpp_server_test.go` (Tier 1), `internal/services/inference/llamacpp_server_integration_test.go`, `internal/services/inference/llamacpp_server_linux_integration_test.go`, `internal/services/inference/llamacpp_server_windows_integration_test.go`, `internal/services/inference/main_integration_test.go` | `./ztd test integration --pkg ./internal/services/inference --run 'TestLlamaCppServer'` (Tier 1 tests run under `./ztd test unit`). Covers readiness gating, fail-closed requests before ready, foreign listeners on the port, crash restart, child environment and argv secrecy, `Close` leaving no process tree, and log content. The `_windows_integration_test.go` owner-crash test runs natively on Windows (`./ztd.exe test integration --pkg ./internal/services/inference --run 'TestLlamaCppServer_OwnerCrashTakesTheWholeTreeWithIt'`). The Linux owner-crash test lives in `llamacpp_server_linux_integration_test.go`. Its `TestMain` (`main_integration_test.go`, integration build only, because the fake binds a listener) calls `llamaserver.IfRequested()` first, so the test binary acts as the fake `llama-server` when the supervisor starts it with `llama-server` arguments. |
| Governed llama.cpp model staging (Tier 1 and Tier 2) | `internal/services/governance/payload_decode_test.go` (Tier 1), `internal/services/pubsub/llamacpp_maintenance_service_test.go` (Tier 1), `internal/services/pubsub/llamacpp_maintenance_service_integration_test.go`, `internal/services/pubsub/main_integration_test.go`, `internal/services/inference/llamacpp_server_integration_test.go` (`TestLlamaCppServer_Restart*`), `internal/services/evaluation/model_pull_catalog_test.go`, `internal/services/evaluation/model_pull_test.go`, `internal/cli/cmd/eval/models_pull_test.go` | `./ztd test integration --pkg ./internal/services/pubsub --run TestLlamaCppMaintenanceService` and `./ztd test unit --pkg ./internal/services/evaluation --run 'TestModelPullCatalog|TestPull'`. An in-process TLS fake hub redirects each resolve request to a second TLS host, and the managed fake router (`llamaserver.Control.ListModelsDir`) lists only the models present when it started, so a stage must restart it. Covers verified staging, digest mismatch and http redirect leaving the model root byte-identical, the restart, a taken model id, no managed runtime, and the governed path through L4 and L5. `TestModelPullCatalog_EveryGGUFEntryIsPinned` requires every catalog GGUF entry to pin a commit, model id, and file digests. |
| Managed llama.cpp runtime lifecycle (Tier 2) | `internal/services/ztdo_lifecycle_test.go`, `internal/services/gateway/gateway_service_managed_inference_test.go`, `internal/services/main_integration_test.go`, `internal/services/gateway/main_integration_test.go`, `internal/services/inference/inferencetest/llamaserver/managed.go` | `./ztd test integration --pkg ./internal/services --run 'TestZtdoService_.*Server'` and `./ztd test integration --pkg ./internal/services/gateway --run 'TestGateway.*Managed'`. Covers a failed outbound `Start` leaving no router or worker process and freeing the port, `Stop` leaving no process, the Gateway build spawning nothing until `Start`, Gateway `Stop` leaving no process, and the embedded Operator reporting its managed runtime config. `llamaserver.NewManaged` builds a model root, the fake binary, and a free port that is never the managed default, and its cleanup kills every recorded router and worker. Each package's `TestMain` (integration build only) calls `llamaserver.IfRequested()` first. |
| Native in-process llama.cpp engine, Domain Policy Packs, CLI, decode-time guard, and Operator provider (Tier 1) | `internal/services/governance/domain_pack_test.go`, `internal/services/engine/{policy,decision,jumpforward,prompt,promptcache,guard_server,domain_pack,policy_oracle}_test.go`, `internal/services/engine/llama/{chat_templates,deny_literals,nemotron_decision,reasoning_budget}_test.go`, `internal/cli/cmd/engine/{engine,policy_eval_batch,serve_stub}_test.go`, `internal/services/inference/engine_backend_test.go`, `internal/config/inference_config_engine_test.go` | `./ztd test unit --pkg ./internal/services/governance --run 'TestLoadPolicyBundle\|TestLoadDomainPack'`, `./ztd test unit --pkg ./internal/services/engine/...`, `./ztd test unit --pkg ./internal/cli/cmd/engine`, `make test-engine-llama`, `./ztd test unit --pkg ./internal/services/inference --run TestEngineBackend`, and `./ztd test unit --pkg ./internal/config --run 'TestLoadInferenceEngineConfig\|TestLoadGateway_InferenceEngine'`. Covers strict `ztd-engine-policy-v1` parsing and schema closing, portable `ztd-domain-pack-v1` validation and digest pinning (`validate-pack`), offline multi-layer `PolicyOracle` parity and stdio batch framing (`policy-eval-batch`), taint tracking, decode-time partial aborts, canonical `alnum-lower` secret-literal masking (`deny_literals_test.go`), chat template rendering (`chat_templates_test.go`), decode-time `--reasoning-budget-tokens` thought-channel closure (`reasoning_budget_test.go`), `nvidia-nemotron-decision` payload parity and opt-in GGUF scoring (`nemotron_decision_test.go`), CEL emission gating, Ed25519 `tool-policy-v1` hash-chained ledgers, non-loopback refusal, signed `ztd-kv-cache-v2` prefix-tree and RAM-tier prompt caching (including `kv_config` binding, `tools`-segment policy scoping, Gemma 4 SWA `min_pos` bounds, child-before-parent eviction, and parent-tamper cascade deletion), canonical prompt shaping, volatile-line hoisting, append-only transcript matching, `/v1/systemone`, `/v1/cache/prefetch`, and `/v1/cache/stats` typed routes, KV/cache CLI flag validation, LRU residency eviction (`ModelsMax`), keep-alive unload, repetition stops, and config validation. |
| Declarative post-training pipelines and surprise harvesting (Tier 1) | `internal/services/evaluation/{surprise_harvester,training_pipeline,training_rows_check}_test.go`, `internal/cli/cmd/eval/jobs_pipeline_test.go`, `posttrain-kit/tests/` | `./ztd test unit --pkg ./internal/services/evaluation --run 'TestSurpriseHarvester\|TestTrainingPipeline\|TestEvaluateStandingFloorGate\|TestBuildPosttrainKitCommand\|TestCheckTrainingRows'`, `./ztd test unit --pkg ./internal/cli/cmd/eval --run 'TestJobsPipeline\|TestCLIPipeline\|TestFileOrLabelDigest\|TestSanitizedPipelineEnv\|TestRunTrainingTrainStep'`, and `make -C posttrain-kit test-fast`. Covers deterministic extraction across all five surprise kinds with holdout exclusion and shingle anti-leakage, `ztd-training-pipeline-v1` manifest validation and Autochthon Standing-Floor rollback gates, training-row schema/thinking-hygiene/holdout checks, Policy Oracle `ZTD_BIN` wiring and secret-stripped child environments, and `posttrain-kit` Python flag-contract, reward, decider, and policy-drill tests. |
| Protocol escalation provenance and hosted xAI (Tier 1) | `internal/models/inference_escalation_test.go`, `internal/services/evaluation/campaign_formation_summary_test.go`, `internal/services/gateway/inference_dispatch_controller_test.go`, `internal/services/inference/hosted_chat_completions_test.go`, `web/evaluation-explorer/tests/{derived,live-event-wire,contract-conformance}.test.ts` | `./ztd test unit --pkg ./internal/models --run TestValidateInferenceEscalation`, `./ztd test unit --pkg ./internal/services/evaluation --run TestFormationSummary`, `./ztd test unit --pkg ./internal/services/gateway --run TestInferenceDispatchController_EscalationContextCommittedAndValidated`, `./ztd test unit --pkg ./internal/services/inference --run TestHostedChatBackend_XAI`, and `make explorer-test`. Covers typed inference escalation context validation and Gateway dispatch commitment, formation chat escalation summary aggregation, hosted `xai` (`GROK_API_KEY`) inventory/generation/additive reasoning token usage, and Evaluation Explorer derived metrics, live event wire, and contract conformance checks. |
| Formation chat and System One routing (Tier 1) | `internal/services/evaluation/campaign_formation_chat_test.go`, `internal/services/agentpersona/{formation_routing,systemone_routing}_test.go`, `internal/services/harness/formation_chat_test.go` | `./ztd test unit --pkg ./internal/services/agentpersona`, `./ztd test unit --pkg ./internal/services/harness --run TestFormationChat`, and `./ztd test unit --pkg ./internal/services/evaluation --run TestFormationChat`. Covers Lite Triage routing, Dash-to-Sage escalation, System One single-pass decision routing, and multi-role formation chat execution and telemetry. |
| Parallel async public mirror verification (Tier 2) | `internal/services/gateway/public_spectator_runtime_integration_test.go`, `internal/services/gateway/public_mirror_verification_integration_test.go` | `./ztd test integration --pkg ./internal/services/gateway --run 'TestPublicSpectatorRuntime_StartAsync\|TestPublicMirror.*Verif'`. Verifies that `StartAsync` serves HTTP `503` with `Retry-After: 5` across all bound spectator listeners until parallel mirror-store verification finishes, then swaps atomically to live handlers, and stays fail-closed on corrupt stores. |
| Multi-agent MCP configuration, setup, and lockdown verification (Tier 1 and Tier 2) | `internal/cli/agent/{config,registry,session,verify}_test.go`, `internal/cli/cmd/mcp/{agent_setup,mcp_prepare_launch,mcp_config_output,mcp_agent_proxy}_test.go`, `internal/cli/cmd/mcp/mcp_agent_proxy_integration_test.go` | `./ztd test unit --pkg ./internal/cli/agent ./internal/cli/cmd/mcp` and `./ztd test integration --pkg ./internal/cli/cmd/mcp --run TestMCPAgent`. Covers native JSON/YAML/TOML config generation and merging across all 11 supported agents, `ztd mcp agent setup`/`verify`/`show`/`run` launch preparation, and tool-lockdown verification hooks. |
| Single-port public-feed probes and witness read retries (Tier 1 and Tier 2) | `internal/cli/cmd/gwremote/{gateway_publication,gateway_model_provenance,gateway_provider_observation_unit}_test.go`, `internal/cli/cmd/gwremote/gateway_publication_integration_test.go`, `internal/services/gateway/public_feed_controller_integration_test.go` | `./ztd test unit --pkg ./internal/cli/cmd/gwremote` and `./ztd test integration --pkg ./internal/cli/cmd/gwremote --run TestGatewaySinglePortHTTPS`. Covers mTLS `GET /api/v1/public-feed/bootstrap` and dataset-filtered `GET /api/v1/public-feed/snapshot` reads without plain-HTTP mirror ports, plus bounded WAN retry and non-retryable 4xx/cancellation handling for witness observation and model provenance reads. |
| Apache 2.0 dataset release catalog and Python script suites | `scripts/tests/test_release_datasets.py`, `scripts/tests/test_scripts.py`, `scripts/tests/test_daytona_operator.py`, `scripts/tests/test_byoa_adapters.py`, `scripts/tests/test_gguf_decision_meta.py`, `scripts/tests/test_lora_smpo.py`, `scripts/tests/test_phs36_byoa_bench.py`, `examples/demos/zero-trust-paper-company/tests/` | `make datasets-check` and `make py-test`. Validates `eval/datasets-release.json` schema, SHA-256 digests, Apache 2.0 licenses, denylists, Tier 1 sources, and stdlib `unittest` coverage for Python automation, GGUF decision-metadata injection, BYOA/PHS-36 benchmark drivers, and demo services. |
| Local model manifest, hardware profiles, local model store, and `ztd up` / `ztd models` (Tier 1 and Tier 2) | `internal/services/inference/{model_manifest,hardware_profile,local_model_store}*_test.go`, `internal/cli/cmd/up/*_test.go`, `internal/cli/cmd/models/*_test.go` | `./ztd test unit --pkg ./internal/services/inference --run 'TestModelManifest\|TestHardwareProfile\|TestLocalModelStore'`, `./ztd test integration --pkg ./internal/services/inference --run TestLocalModelStore`, `./ztd test unit --pkg ./internal/cli/cmd/models ./internal/cli/cmd/up`, and `./ztd test integration --pkg ./internal/cli/cmd/up`. Covers compiled-in manifest integrity, VRAM/RAM profile selection, verified GGUF pull/import/prune, offline sovereign bundle import, and zero-config stack planning and lifecycle. |
| Compiled-in model manifest Python tests | `scripts/tests/test_release_models.py` | `make models-check` and `make py-test`. Validates offline fail-closed `internal/services/inference/model_manifest.json` schema, SHA-256, license, HTTPS-only mirror, redirect, and `X-Linked-Etag` mirror-probe logic. |
| Linux container and VM cgroup system telemetry (Tier 1) | `internal/services/system/system_utils_linux_test.go` | `./ztd test unit --pkg ./internal/services/system`. Covers cgroup v2 path resolution via `/proc/self/cgroup` (subtracting reclaimable `inactive_file`), cgroup v1 CPU/memory quota parsing, and unlimited sentinel filtering. |
| Native Exchange server and Evaluation Explorer Join view | `examples/exchange-server/server*_test.go`, `web/evaluation-explorer/tests/join-view.test.tsx` | `./ztd test unit --pkg ./examples/exchange-server`, `./ztd test integration --pkg ./examples/exchange-server`, and `make explorer-test`. Covers listing persistence, per-listing `owner_token` verification, scoped Device Link Key minting, rate limiting, CSRF `Content-Type` enforcement, L5 receipt verification, and `/join` UI rendering. |
| Judge and Tribunal calibration fixtures and harness | `internal/services/evaluation/judge/calibration*_test.go`, `internal/tools/calibrate/{main,export_decision_train}_test.go`, `eval/judge-calibration/stratified-*.json` | `./ztd test unit --pkg ./internal/services/evaluation/judge ./internal/tools/calibrate`. Validates split-aware metrics, band optimization, Tribunal shared-threshold sweeps, decision training-set export, JSONL parsing, path scrubbing, and live dispatcher error paths. |
| Execution cancel kills the process tree (Windows) | `internal/services/execution/process_windows_integration_test.go` | `./ztd test integration --pkg ./internal/services/execution --run '^TestExecutionService_WindowsCancelKillsProcessTree$'` |
| Live Tier 4 evaluation loop | `internal/cli/cmd/test/eval_loop_live_e2e_test.go` | `./ztd test eval-loop --live-ollama-endpoint <url> --live-model <name>` |
| Live E2E suite | `test/e2e/` | `./ztd test e2e` |
| Completion transcript wire contract | `internal/services/gateway/platform_enrollment_validation_test.go` | `TestPlatformEnrollmentCompletionTranscriptGoldenVector` |

Gateway-local MCP/A2A tests use `BootstrapCLIIdentity` to enroll the owner through the real bootstrap endpoint and bind the CLISession to the certless embedded Operator that executes those calls. `EnrollClientIdentity` enrolls a remote Operator and its CLI identity; that remote Operator remains offline until it subscribes to its command channel. Enrollment persists its session synchronously and MUST NOT be tested by waiting for active command readiness.

Evaluation integration tests that execute assignments MUST use `fixtures.NewEvalStack`. It starts the production Gateway and separate outbound Data and Inference Operators with independent runtime roots and keyrings; only the Ollama provider is scripted. `EvalStackOptions.DataOperators` sets the size of the Data fleet, which is the harness roster a run addresses. `EvalStack.Fleet` lists every Data Operator in launch order with `Fleet[0]` as `Data`, and `EvalStack.FleetHosts` holds their host directories in the same order. `EvalStackOptions.DeployTargetHostname` configures an additional local deploy target (`EvalStack.DeployHost`) whose `StartFunc` launches and enrolls an in-process Data Operator against the Gateway without SSH so `operator_deploy` tests exercise real enrollment approval, `RosterDeployJoiner`, and mid-run roster growth. `OperatorWireWitness` records the enrolled certificates presented over mTLS. `ClientIdentity.InstallCLIRuntime` installs the bootstrap owner's certificate, sealed key, trust bundle and credentials into the test's CLI runtime. Tests MUST keep the production harness client, authentication loader, application enroller, binding client and campaign executor factories. Store-only tests use local campaign-controller records without a Gateway. Lifecycle tests consume the real CLI SSE stream; execution delays gate the scripted provider reply and keep the production executor factory. A scripted reply whose content depends on the run, such as a tool call naming an absolute workspace path from the roster, uses `OllamaReply.Respond`, which receives the decoded provider-bound request; tests MUST NOT pre-compute those values. Fleet tests may use model-authored relative paths, which resolve inside each target's workspace, and MUST verify the resulting per-target execution or file state. Publication tests enable the real Gateway-owned public mirror through `EvalStackOptions.EnablePublicSpectator`. Eval stack tests are Tier 2 tests under the `integration` build tag, run by `make test-integration` and `make test-coverage`; there is no separate target.

For ratify and notary, the stack's owner answers the existing transaction-approval notifications through the mTLS pending-list and signed CLI approval HTTP routes. The app enroller still submits its own enrollment decision and waits for L3; the fixture does not replace the proof or resume handler. Approval responders, including the cross-process loop's CLI responder, reconcile concurrently so a Tribunal admission review can obtain its own governed inference approval while the parent command's approval waits for that review. Cleanup cancels and joins all responder workers. Notary uses the fixture's real ML-DSA-65 consensus application. `ApprovalReceipts` exposes the returned receipts for assertions. `OwnerConsole.DenyToolTransactions(tool)` makes the owner sign a denial for one tool's transactions through the same route; enrollment and agent-turn inference are L3 transactions under ratify and stay approved. `EvalStackOptions.Provenance` adds a Provenance Operator over a real Ollama model store whose digest the scripted provider serves, so attestation windows come from the production path. These are in-process Tier 2 runtimes using the real network transport, not separate OS processes or live model evidence. Component fixtures own teardown through `t.Cleanup`; callers MUST NOT stop them again.

## Procedures

### Run the Full Suite

`make test` runs the full suite that does not require reconfiguring your current Gateway. It formats Go sources first, then sequences the groups below, a 100-Operator fleet smoke, and the Docker onboarding matrix, including under `make -j`. Failures stop the aggregate and return nonzero. Tests that use the current Gateway or a selected live provider are explicit targets.

The full suite requires a Linux host, a running Docker daemon, the development tools checked by `make dev-check`, Python 3, and Playwright Chromium with its system dependencies. The existing isolated deployment lifecycle needs port 8443 free and refuses to stop an existing Gateway. Install workspace dependencies with `make dev-node`, and install Chromium with `cd web/evaluation-explorer && npx playwright install --with-deps chromium`. Missing prerequisites fail their owning gate.

| Target | Scope |
| :--- | :--- |
| `test-quality` | `fmt`, Go lint, vulnerability checks, doctrine validation, license headers, version sync, constants/models-check/catalog/benchmark-suite/notices drift, frontend/protocol typechecks (`tsc --noEmit`) and Oxlint (`oxlint --deny-warnings` for `console-lint` and `explorer-lint`), adapter contract pack, frontend embeds, and website bundle validation |
| `test-platform` | All Go packages under unit and integration settings, coverage threshold, all enrollment burst variants, uninstrumented Operator transport burst, vendored build, and external Go import |
| `test-components` | Console, explorer, adapter, Node protocol, website, demo, and Claude plugin tests; explorer browser tests against development and production bundles; Go hash parity |
| `test-scripts` | Release scripts, commit hygiene, and hermetic onboarding tests |
| `test-process` | Cross-process eval under ratify/notary, conformance under all four postures, governed release smoke, and Linux Operator deployment lifecycle |
| `test-scale` | Fleet fan-out/soak and Gateway restart recovery with 100 real Operators by default |
| `test-onboarding-docker` | Fresh-host build/rerun/quickstart/contributor/release-smoke scenarios across the Docker distro matrix in the full suite |

The fleet smoke defaults to 100 Operators. `SCALE_COUNT` overrides that cohort for both `make test` and `make test-scale`; for example, `make test-scale SCALE_COUNT=1000` selects a larger qualification run. The separate in-process Operator transport smoke also uses 100 Operators. `make test-enrollment-burst` selects the timing, session-validation, and deployment-event variants, each using 1,000 enrollment requests against an isolated test Gateway.

`make test-e2e` warns that it uses and mutates your current Gateway, then delegates to `./ztd test e2e`. Select a topology with `E2E_RUN` and additional test flags with `E2E_ARGS`. Prepare the required Operator/enrollment state before running the selection. `make test-cross-enrollment` selects the cross-enrollment tests against a prepared topology.

`make test-e2e-reset E2E_POSTURE=doctrine` warns, invokes `./ztd gw clean` with its existing destructive confirmation and evidence-backup offer, starts the Gateway with the selected posture, logs in headlessly, and runs Gateway health and owner-authentication E2E tests. Override `E2E_RUN` to choose another selection. Declining the confirmation stops the target before cleanup or startup. The reset creates a new trust domain. Tests requiring additional Operators or enrollment state use `test-e2e` after that topology is prepared. The target does not pass a force flag or add another confirmation mechanism.

`make test-eval-live` requires `LIVE_OLLAMA_ENDPOINT` and `LIVE_MODEL` and runs the Tier 4 provider qualification under ratify and notary. The existing eval-loop, conformance-loop, release-smoke, and scale runners own isolated Gateways, so their posture changes and cleanup stay within their own runtimes and remain in `make test`.

`make test-onboarding-smoke` names the fresh-checkout contributor setup and release smoke, intended for a disposable host. It refuses an existing runtime or `.env`; the Docker onboarding matrix covers the contributor and release-smoke scenarios in the full suite.

`make test-agent-smoke` (`scripts/agent-governed-smoke.sh`, excluded from `make test`) runs a local-model governed agent smoke (CPU, Ollama or llama.cpp) by starting a Gateway and driving Goose through governed MCP execution.

### Run Test Tiers

```bash
# Tier 1: Fast unit tests (no network or databases, parallel across packages)
./ztd test unit
make test-unit

# Narrow Tier 1 by package pattern or test name
./ztd test unit --pkg ./internal/cli/cmd/test --run TestTestUnitCmd

# Tier 1 (cgo llama.cpp engine): chat templates, PEG parsers, reasoning budget, Nemotron decision
make test-engine-llama

# Tier 2: In-process integration tests (local SQLite, PKI, pub/sub, race detector)
./ztd test integration
make test-integration

# Narrow Tier 2 by package pattern or test name
./ztd test integration --pkg ./internal/cli/cmd/gw --run TestGatewayConnect

# Show individual test names and durations while diagnosing a slow package
./ztd test integration -v --pkg ./internal/services/gateway

# Tier 3: Live platform E2E (against an already-running stack)
./ztd test e2e

# Tier 3: Specific scenario tests against a running stack
./ztd test e2e --run TestPlatformEnrollment_PendingDiscovery
./ztd test e2e --run TestCrossEnrollment
make test-cross-enrollment

# Enforce coverage threshold (75% minimum, atomic mode across integration suite)
./ztd test coverage
make test-coverage

# Narrow coverage run by package or verbosity
./ztd test coverage --pkg ./internal/services/auth --verbose

# Go lint only; Make also runs repository security and doctrine checks
./ztd test lint
# Full Makefile lint target: govulncheck, doctrine validation, temp-path check, golangci-lint
make lint
```

Unfiltered unit and integration commands delegate to `make test-unit` and `make test-integration`, so they share the Makefile package set and test settings. Supplying `--pkg` or `--run` invokes `go test` directly for the requested selection. `TEST_PKGS` is every Go package in the module, and `make test` and `make ci` run the same set; no package with tests is skipped locally. `COVERAGE_EXCLUDE_PKGS` in the root Makefile only removes packages from the coverage profile. Coverage runs write raw and filtered profiles to `build/coverage/coverage.out` and `build/coverage/coverage_filtered.out`, and JUnit/test artifacts write to `build/test-results/` (both cleaned by `make clean`).

Integration and coverage runs allow 30 minutes per package, including the real evaluation stacks. Individual tests SHOULD still use bounded contexts for their own operations and cleanup.

### Run Specialized Test Harnesses

For the Tier 4 live-provider gate, the endpoint URL and model name are passed only through `--live-ollama-endpoint` and `--live-model`; the commands below read them from shell variables named `LIVE_OLLAMA_ENDPOINT` and `LIVE_MODEL` that you set yourself. `ztd` does not read those variables.

```bash
# Run chaos testing: fire synthetic governance events directly in-process
./ztd test chaos --count 100

# View results of the most recent chaos run in the test vault database
./ztd test summary

# Run provider-free public feed qualification loop
./ztd test public-loop --candidate candidate.json --output evidence.json

# Run cross-process evaluation loop qualification (real Gateway, Data and Inference processes under ratify and notary)
./ztd test eval-loop
./ztd test eval-loop --posture ratify
./ztd test eval-loop --posture notary

# Run cross-process conformance loop qualification (every posture by default)
./ztd test conformance-loop
./ztd test conformance-loop --posture ratify

# Tier 4 live-provider gate (explicit only; the provider is reached through the governed Inference Operator)
./ztd test eval-loop --live-ollama-endpoint "$LIVE_OLLAMA_ENDPOINT" --live-model "$LIVE_MODEL"
./ztd test eval-loop --live-ollama-endpoint "$LIVE_OLLAMA_ENDPOINT" --live-model "$LIVE_MODEL" --posture ratify
./ztd test eval-loop --live-ollama-endpoint "$LIVE_OLLAMA_ENDPOINT" --live-model "$LIVE_MODEL" --posture notary

# Verify air-gapped vendored compilation without network access
make test-airgap

# Operator fleet scale qualification (isolated Gateway, N real Operator processes)
./ztd test scale --count 100
make test-scale SCALE_COUNT=1000 SCALE_ARGS='--soak 10m --fan-out-concurrency 64,all --root .local.dev/scale/run-1'
```

`./ztd test eval-loop` qualifies the full cross-process evaluation pipeline against live OS processes under both `ratify` and `notary` governance postures. The runner starts isolated Gateway, Data Operator, and Inference Operator processes under distinct `.ztd/` roots via `RuntimeFileService`, deploys them via `ztd operator deploy --approve`, handles L3 human authorizations through an event-driven `ztd auth approve --cli` responder driven entirely by the Gateway's SSE stream (`ztd.v1.platform.approvals.changed`), exercises real ML-DSA-65 K-of-N consensus deliberation under `notary`, and verifies authoritative local event receipts directly from each Operator's own SQLite store (LFEA). The runner executes the repository-root `./ztd` binary, so run `make build` first. Before the campaigns run, the scripted gate freezes the scripted provider's inventory with `ztd eval models freeze` against the isolated Gateway; the freeze replaces the Gateway's model registry that the campaigns bind. The frozen digest of the scripted model MUST equal the digest the scripted provider serves, and a mismatch fails the run.

`./ztd test conformance-loop` qualifies `ztd eval conformance run` against live OS processes under each selected posture (`doctrine`, `consensus`, `ratify`, and `notary` by default). For each posture the runner starts an isolated Gateway with A2A ingress, enrolls the CLI owner, binds the real consensus application under `consensus` and `notary`, deploys a dedicated Data Operator, and drives `ztd mcp stdio` as an agent's MCP client does. It runs the conformance suite once against the Data Operator and once against the embedded Operator. Each run MUST return one PASS verdict for every applicable case and a PASS suite verdict, and `ztd eval conformance verify` MUST reproduce the run's verdicts offline. Under `ratify` and `notary` the runs are attended: the CLI owner follows the Gateway's SSE stream and answers each suspended case through the approval flow. An unattended mutation stays suspended, an attended-approve case is approved with `ztd auth approve --cli`, and an attended-deny case is denied with `ztd auth approve --deny`. A suspension the catalogue does not predict fails the run, as does a predicted suspension that never arrives. The audit chain of both Operator sessions, read through the stdio bridge with `event_receipt_list`, MUST advance with completed receipts. Both runtimes' `report all` evidence MUST verify. The runner executes the repository-root `./ztd` binary, so run `make build` first. Evidence and private command logs remain under `.ztd/operators/`.

`./ztd test eval-loop --live-ollama-endpoint <url> --live-model <name>` is the dedicated Tier 4 gate under `INV-TEST-RUN-05`. It builds with the `e2e,live` tags, runs `TestEvalLoopLive` under a default timeout of 40m per selected posture (each posture's run takes what remains of that deadline, less the cleanup margin), and replaces only the provider: the endpoint is reached only through the governed Inference Operator, and no provider is scripted. Each posture freezes the provider's real model digest with `ztd eval models freeze` and runs one Tribunal campaign. The gate proves the loop and its evidence, not model quality, so a FAIL verdict passes. A subtest that fails has its run root under `.ztd/operators/` deleted; a passing run root is kept.

`./ztd test chaos` generates synthetic governance events (60% `GOOD_ACTOR` safe `FS_LIST`, 20% `PROMPT_INJECTION` forbidden `EXECUTE_BASH` rejected at L1, 10% `MITM` corrupted transaction hash, 10% `FILE_MUTATION` `FILE_EDIT` carrying an L3 proof) directly in-process through `L4Warden` and `L5Actuator`, bypassing network and TLS layers. Results persist to SQLite databases under `.ztd/test-vault/<timestamp>-chaos-test/`. Each `FILE_MUTATION` edits an ordinary file under `.ztd/operators/<timestamp>-chaos-test/` through `BeginMutation`/`CompleteMutation`, because the test vault is protected runtime state; with `--data-dir`, the edits land in that directory, which must not be protected. The run fails with `ErrChaosOutcomeMismatch` when any category's actual count differs from its generated count. `./ztd test summary` reads only the most recent `*-chaos-test` run in the test vault directory, not every run.

`./ztd test scale` runs fleet scale tests in an isolated Gateway listening on reserved ephemeral ports, avoiding conflicts with running production Gateways. The runner:
1. Starts a doctrine Gateway in `<root>/run` with the evaluation feed disabled (`--eval-explorer=false`).
2. Deploys `--count` Operators via `operator deploy`.
3. Runs `TestOperatorFleet_HoldsUnderFanOut`: enrollment, heartbeats, idle soak, and governed fan-out.
4. Runs `TestOperatorFleet_RecoversAfterGatewayRestart`: restart recovery, heartbeat resume, and fan-out verification.
5. Performs complete cleanup: stops the run's Operators and Gateway, retaining logs and metrics under `<root>/out`.

### Cross-Component Test Execution

The frontend targets need their npm dependencies. On a fresh clone, run `make dev-node` to install dependencies for `protocol/node`, `web/console`, `web/evaluation-explorer`, `web/ztd-adapter`, and `web/website`.

```bash
# Console (TypeScript): Vitest unit and component tests
make console-test

# Console: typechecking (tsc --noEmit), Oxlint (oxlint --deny-warnings), and embedded asset verification
make console-lint
make console-embed-check

# Evaluation explorer (TypeScript): Vitest unit and component tests, typechecking, and Oxlint
make explorer-test
make explorer-lint

# Protocol: Go parity test and Node TypeScript checks
make ci-protocol

# Full local CI pipeline across all components (stages run in sequence)
make ci
```

`make ci` refreshes generated artifacts as it runs. GitHub Actions separately checks generated-file freshness. The local gate includes Linux standard and FIPS binary checks, Windows cross-compilation, the standard unit and integration suites with coverage, enrollment bursts, downstream Go imports, and the frontend, protocol, website, and script checks.

`ci-onboarding`, included in `make ci`, requires a running Docker daemon. It runs `test-onboarding-docker` across Ubuntu, Debian, Fedora, and Arch for build-only setup, a fresh-terminal rerun, and quickstart. A separate Ubuntu container runs build-only setup followed by contributor setup, notice and env-file checks, governed release smoke, and the real three-Operator deployment lifecycle. GitHub Actions does not run the Docker onboarding matrix; it runs locally only. This gives setup and process tests disposable hosts without changing the contributor's toolchain or occupying their Gateway ports. Missing Docker fails the gate. Logs and evidence remain under `.local.dev/onboarding/`.

Automatic CI runs the full Go unit suite once, on Linux, plus the Linux keystore integration package, a three-Operator CLI lifecycle smoke, and `release-automation` (`make test-release-scripts`, `make datasets-check`, and `make py-test`). The `onboarding-macos` and `onboarding-windows` jobs in `.github/workflows/build-and-test.yml` run native setup and smoke checks, with tests selected for macOS Keychain and Windows DPAPI/process behavior. They do not repeat the full platform suites. The `explorer-browser-tests` job in the same workflow installs Playwright Chromium and runs the `make explorer-e2e` suite through npm against the development bundle; `make explorer-e2e-production` runs locally only. The FIPS workflow builds the binary, checks approved mode and enforcement, and verifies static linking; it does not repeat the unit or integration suites.

Full integration and enrollment burst timing tests run locally through the existing Makefile targets. To run them in GitHub Actions, manually dispatch the `CI` workflow with `full_integration` enabled; the separate Linux job has a 90-minute budget. Pull requests and pushes do not run that job. Live-provider E2E and fleet scale qualification remain explicit targets.

### Onboarding Script Tests

```bash
make test-onboarding          # offline setup-library and quickstart tests (scripts/test-onboarding.sh)
make test-onboarding-docker   # replays working tree on fresh distro hosts (scripts/onboarding/run-matrix.sh)
```

### Add a Hermetic Command Test

1. Use `cmdtest.NewCmdTestEnv(t)` from `internal/cli/cmd/cmdtest/` to obtain an isolated `RuntimeFileService` and matching configuration.
2. Inject `cmdtest.ConfigLoaderFor(cfg)`, client factories, and file-service factories into the command constructor under test.
3. For file-service error paths, add a test case in `internal/cli/cmd/<group>/factory_error_<group>_test.go` using `cmdtest.FailingFileSvcFactory(errFactory)` to verify that `constants.ErrFileServiceInit` is wrapped and downstream calls are skipped.

Hermetic command tests use isolated file fixtures. `testutil.TempDir` returns a fresh absolute directory under the repository's `.ztd/tmp/` (INV-FS-11), removed by `t.Cleanup`; `t.TempDir` and `os.TempDir` are rejected by the `forbidigo` lint. Everything under `.ztd/tmp/` is protected runtime state to `security.IsProtectedRuntimePath`, so tests that treat the directory as an Operator root agents may edit (`FILE_EDIT`, `RESTORE_FILE`, `OpenFileEditTarget`) use `testutil.OperatorDir(t)`, which lives under `.ztd/operators/`. Pass base directories directly to runtime file services.

### Native Windows Tests

Run root Makefile targets from PowerShell with Git for Windows Bash and GNU Make. Windows omits `-race` (`TEST_RACE`). File mode assertions use `testutil.FileMode`. `testutil.Symlink` skips fixtures only when Windows denies symlink privileges.

Isolate `HOME`, `USERPROFILE`, `APPDATA`, and `LOCALAPPDATA` with `t.Setenv` before constructing commands or services. Port probes use `netutil.CheckTCPPortAvailable`, which binds wildcard sockets without listening, avoiding Windows firewall prompts.

The `onboarding-windows` job in `.github/workflows/build-and-test.yml` runs the process-tree suite with `./ztd.exe test integration --pkg ./internal/proctree` and the Windows execution tests with `./ztd.exe test integration --pkg ./internal/services/execution --run '^TestExecutionService_Windows'`, both in the step "Windows DPAPI keystore and process tests".

### Diagnose Slow Tests

Use `-v` with `./ztd test integration` to stream individual test names and durations from `go test` while packages execute.

`TestPublicMirror_ScalingIntegration` compares ingest into mirrors retaining 500 and 5,000 batches and proof artifacts. It enforces bounded allocation, equal row-mutation counts, and bounded database growth; p95 latency ratios are diagnostic because shared-runner scheduling, filesystem sync, and race instrumentation affect elapsed time. The fixture uses one persistent SQLite connection so `total_changes()` counts every ingest transaction, and requires successful WAL checkpoints before comparing disk sizes. Run it with `./ztd test integration -v --pkg ./internal/services/gateway --run '^TestPublicMirror_ScalingIntegration$'`.

`file_history_scaling_integration_test.go` in `internal/services/storage` asserts the file history work bound without measuring elapsed time. `TestFileHistory_ReadsOnlyTheFilesOwnCommits` deletes every commit object that is not one of the file's mutation commits or their parents and first proves that a full walk now fails, so any lookup that reaches the rest of the session fails with a missing object. `TestFileMutationsBySnapshotQuery_StaysOnTheIndex` fixes the query plan under `ANALYZE` statistics that favor the wrong join order. Run them with `./ztd test integration -v --pkg ./internal/services/storage --run '^(TestFileHistory_|TestFileMutationsBySnapshotQuery_)'`.

`ledger_write_cost_test.go` in `internal/services/storage` asserts the ledger write bound by counting the loose git objects a mutation adds, without measuring elapsed time. A creation and an edit with an unchanged pre-image each add one commit; an edit adds one commit, one blob, and a fixed number of trees whose total size stays under a fixed byte budget whether the session holds 16 or 512 snapshots; a mutation writes nothing to the repository's working tree or index. `ledger_prelayout_test.go` builds commits at the flat pre-layout snapshot path and asserts that reads, diffs, and restores of them fail with `ErrLedgerSnapshotPreLayout`, that the old trail is kept unchanged after the upgrade, and that the next edit of such a file succeeds. Both are Tier 1 tests: run them with `./ztd test unit --pkg ./internal/services/storage --run '^(TestLedgerWriteCost_|TestLedgerPreLayout_)'`.

The enrollment burst deadline contract (`TestPlatformEnrollmentBurst`) runs only without race or coverage instrumentation; execute with `make test-enrollment-burst`. The Operator transport smoke (`TestOperatorTransportBoundary_BurstDeliversEveryCommittedIdentity`) enrolls 100 in-process Operators; run with `make test-operator-burst`.

### Qualify Operator Deployment

`TestHandleInternalSSEStream_FirstFlushCanDeliverDeploymentAnnouncements` proves listeners exist before HTTP 200, write deadlines are cleared, announcements arrive once, and cancellation unregisters listeners.

On Linux, `make test-operator-deploy` starts a fresh doctrine Gateway and invokes `TestOperatorDeploy_LocalLifecycle` through `ztd test e2e`. When another Gateway occupies the default ports, select an unused port with `OPERATOR_DEPLOY_ARGS='--https-port 18443'`. The runner checks that port before starting and passes them to enrollment and the E2E scenario; it preserves other Gateways.

### Run the Release Smoke

Build `ztd` with `make build`, then run `./ztd test release-smoke`; the runner's options, scenarios, PASS gating checks, and retained artifacts are documented in [Host-Native Headless UX Smoke Test](../guides/ux_smoke_test.md).

### Profile Integration Tests

Use `./ztd test integration -v --pkg <pkg> --run <regexp>` to stream individual test names and durations (see Diagnose Slow Tests). Use `testing/synctest` for self-contained timer, timeout, and channel synchronization tests. MUST NOT wrap `testing/synctest` around real network listeners or subprocesses.

### Scale-Test Cohorts

`./ztd test scale` configures fleet scenario inputs (`ZTD_E2E_RUNTIME_ROOT`, `ZTD_E2E_GATEWAY_HTTPS_PORT`, `ZTD_E2E_FLEET_*` except `ZTD_E2E_FLEET_SESSIONS`) and removes `ZTD_E2E_FLEET_SESSIONS` from the inherited environment, so the runner never selects a session cohort. `TestOperatorFleet_HoldsUnderFanOut` accepts `ZTD_E2E_FLEET_SESSIONS` (comma-separated session UUIDs matching `ZTD_E2E_FLEET_SIZE`). When specified, registry health checks and CLI fan-out target exactly those remote sessions.

### Write a behavior test

Tier 1 tests are table-driven when one function has several inputs. Each case uses `t.Run` with a name that states the behavior. `require` stops the test when the next line would be meaningless (construction, I/O, a sentinel that must hold). `assert` checks the remaining observations so one failure does not hide the next. The repository standard is `github.com/stretchr/testify`; MUST NOT add a second assertion library. Reach for the standard `testing` helpers when the assertion is a single `t.Fatal`.

Helpers that take `*testing.T` or `testing.TB` call `t.Helper()` before any other test API. Shared constructors for real stores, vaults, and ledgers live in `internal/services/storage/storagetest` and `internal/testutil`. A new fixture extends those packages. It does not copy a constructor into the test file, and it does not replace the production type with a fake of that same type.

Tests that perform I/O take `testutil.Context(t)` (or `testutil.ContextWithTimeout` when the budget is not 30 seconds). The context is cancelled when the test returns. `t.Cleanup` owns teardown. `testutil.TempDir` and `testutil.OperatorDir` own scratch directories. `t.Parallel` MUST be used only in Tier 1.

Log output is asserted through `testutil.NewBufferLogger`. A call that only logs is not proven by `assert.NotPanics`.

Golden files belong in a package `testdata/` directory when the assertion is a stable byte-for-byte contract. MUST NOT add a golden file for a value the test can check with a typed field.

## Anti-patterns

- Calling `t.Parallel()` in Tier 2 or Tier 3 tests (`INV-TEST-RUN-04`).
- Invoking `go test` directly for platform suites instead of `./ztd test` or `make` (`INV-TEST-RUN-01`).
- Mocking databases or internal services in integration suites (`INV-TEST-RUN-03`).
- Calling external network APIs or requiring live credentials during Tier 1, 2, or 3 test execution (`INV-TEST-RUN-02`, `INV-TEST-RUN-05`).
- Calling `os.Chdir` without restoring the original directory via `t.Cleanup` (`INV-TEST-ISO-03`).
- Double-closing resources managed by `NewGatewayFixture` (`INV-TEST-FIX-01`).
- Leaving temporary directories or background goroutines unjoined when writing integration tests (`INV-TEST-FIX-02`, `INV-TEST-FIX-03`).
- Asserting a panic on production code paths instead of verifying typed returned errors with `assert.ErrorIs` against `internal/constants/errors.go` (`INV-CODE-06`, `INV-ERR-01`).
- Ignoring the error returned by the function under test, or treating "it did not panic" as the assertion (`INV-TEST-ISO-07`).
- Round-tripping a plain struct through `encoding/json` and calling that a test of a store or service (`INV-TEST-ISO-07`).
- Dressing a compile-time interface check up as a `Test` function (`INV-TEST-ISO-07`).

## Links out

- [Developer Guidelines](devs.md): coding invariants and repository standards.
- [Code Map](codemap.md): package and runtime ownership maps.
- [Documentation Guide](docs.md): documentation audit, catalog, and formatting standards.
- [Release Process](release_process.md): native evaluation acceptance and release verification.
- [Troubleshooting Guide](troubleshooting.md): diagnostics and recovery procedures.
- [Console Architecture & Development](../architecture/console.md#running-tests): Vitest, typecheck, Oxlint, and embed checks.
