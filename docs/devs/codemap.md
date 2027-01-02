---
doc_id: codemap
title: ztd Code Map
audience: maintainers and coding agents
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - cmd/ztd/main.go
  - internal/cli/cmd/main.go
  - internal/cli/cmd/cli_renewal.go
  - internal/cli/auth/cli_renewal.go
  - internal/cli/auth/cli_renewal_loop.go
  - internal/cli/auth/tls.go
  - internal/cli/cmd/test/test.go
  - internal/cli/cmd/test/public_loop.go
  - internal/cli/cmd/test/release_smoke.go
  - internal/cli/cmd/test/release_smoke_evidence.go
  - internal/cli/cmd/eval/eval.go
  - internal/cli/cmd/eval/public_restore_cmd.go
  - internal/cli/cmd/public/public.go
  - internal/services/gateway/gateway_service.go
  - internal/services/gateway/gateway_http.go
  - internal/services/gateway/gateway_http_router.go
  - internal/services/gateway/gateway_auth.go
  - internal/services/gateway/gateway_db.go
  - internal/services/gateway/embedded/operator.go
  - internal/services/ztdo.go
  - internal/services/pubsub/mode_deps.go
  - internal/services/fs/file_service.go
  - internal/services/inference/model_manifest.json
  - internal/services/mcp/native_tool_registry.go
  - internal/constants/paths.go
  - scripts/release_models.py
  - scripts/build-sovereign-bundle.sh
  - protocol/buf.gen.yaml
  - protocol/node/buf.gen.yaml
  - Makefile
related:
  - docs/devs/devs.md
  - docs/devs/tests.md
  - docs/devs/docs.md
  - docs/devs/release_process.md
  - docs/devs/troubleshooting.md
  - docs/architecture/overview.md
  - docs/architecture/gateway.md
  - docs/architecture/operator.md
  - docs/architecture/governance.md
  - docs/architecture/engine.md
when_to_read: Finding which package owns a runtime mode, CLI group, protocol generator, persistence store, or test entry point.
do_not_use_for:
  - Coding invariants and error contracts (docs/devs/devs.md)
  - Test selection, fixtures, race, coverage, and CI (docs/devs/tests.md)
  - Documentation audit, catalog, and generation policy (docs/devs/docs.md)
  - Release preparation, signing, and publication (docs/devs/release_process.md)
  - Diagnostics, failure modes, and recovery procedures (docs/devs/troubleshooting.md)
  - Deployment and enrollment procedures (docs/guides/getting_started.md)
---

# ztd Code Map

## Purpose

Defines package and runtime ownership for the ztd repository. The current working tree is the authoritative source of truth. Command names and flags resolve from `./ztd <command> --help`. This file provides structural mapping; coding rules, test mechanics, documentation audit policies, and release procedures remain in their canonical documents.

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
  - [Ownership (`INV-MAP`)](#ownership-inv-map)
  - [Mode separation (`INV-MODE`)](#mode-separation-inv-mode)
  - [Package placement (`INV-PKG`)](#package-placement-inv-pkg)
  - [Protocol generators (`INV-PROTO`)](#protocol-generators-inv-proto)
  - [Test commands (`INV-TESTMAP`)](#test-commands-inv-testmap)
- [Owned surfaces](#owned-surfaces)
  - [Repository structure](#repository-structure)
  - [Assignable code surfaces and agent boundaries](#assignable-code-surfaces-and-agent-boundaries)
  - [Process entry](#process-entry)
  - [CLI packages](#cli-packages)
  - [Runtime modes](#runtime-modes)
  - [Governance flow](#governance-flow)
  - [Gateway HTTP boundary](#gateway-http-boundary)
  - [Persistence](#persistence)
  - [Internal services](#internal-services)
  - [Protocol packages](#protocol-packages)
  - [Native tools](#native-tools)
  - [Compliance and reporting](#compliance-and-reporting)
  - [Other product components](#other-product-components)
  - [Test map](#test-map)
  - [Build and validation](#build-and-validation)
- [Procedures](#procedures)
  - [Find an owner](#find-an-owner)
  - [Identify and assign an agent work boundary](#identify-and-assign-an-agent-work-boundary)
  - [Confirm the Cobra inventory](#confirm-the-cobra-inventory)
  - [Confirm a runtime mode](#confirm-a-runtime-mode)
  - [Confirm a generator before editing output](#confirm-a-generator-before-editing-output)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

Ids are stable. Append the next free number in a topic. Do not renumber.

### Ownership (`INV-MAP`)

| ID | Rule |
| :--- | :--- |
| INV-MAP-01 | Package and runtime ownership MUST be maintained in this file. Coding invariants MUST stay in `docs/devs/devs.md`. Test selection, fixtures, race, coverage, and CI MUST stay in `docs/devs/tests.md`. Documentation audit, catalog, and generation policy MUST stay in `docs/devs/docs.md`. Release procedure MUST stay in `docs/devs/release_process.md`. Diagnostics and recovery MUST stay in `docs/devs/troubleshooting.md`. This file MUST NOT duplicate those topics. |
| INV-MAP-02 | A mapped owner MUST be a repository-relative path that exists in the tree. A claim the tree no longer supports MUST be removed in the same change. CLI flags MUST be read from `./ztd <command> --help` (`INV-ENV-03`). |
| INV-MAP-03 | Repository surfaces MUST be partitioned into discrete, non-overlapping assignable domains for agent delegation and CI/CD lifecycle management. An agent assigned to an explicit surface MUST NOT modify files outside its assigned boundary. Overlapping file modifications between concurrent agents or tasks are prohibited to prevent merge conflicts, inconsistent state, and cache thrashing. |

### Mode separation (`INV-MODE`)

| ID | Rule |
| :--- | :--- |
| INV-MODE-01 | Gateway HTTP and control-plane ownership MUST stay on `gateway.GatewayModeService` in `internal/services/gateway/`. The in-process Operator substrate MUST stay on `embedded.Service` in `internal/services/gateway/embedded/`. The outbound Operator runtime MUST stay on `services.ZtdoService` in `internal/services/ztdo.go`, started from `internal/cli/serve/operator.go`. These three owners MUST NOT be described as one runtime. Construction constraints on `ZtdoService` are `INV-BOUND-04`. |
| INV-MODE-02 | `embedded.Service` MUST own pending registration (`RegisterPending`), claim (`Claim`), deterministic document id `constants.DocIDEmbeddedOperator` (`embedded-operator`), same-user idempotence, and `constants.ErrEmbeddedOperatorClaimed`. HTTP routing for that substrate MUST stay in `internal/services/gateway/operator_controller.go`. Web-session bind MUST stay on `RegistrationService`. |

### Package placement (`INV-PKG`)

| ID | Rule |
| :--- | :--- |
| INV-PKG-01 | A Cobra group package name MUST match its directory. When that name would collide with an existing import, the package MUST be the directory plus `cmd`: `authcmd`, `autochthoncmd`, `compliancecmd`, `consensuscmd`, `modelscmd`, `operatorcmd`, `testcmd`, `tuicmd`, `vaultcmd`. Where a new group lives is governed by `INV-CLI-01`. |
| INV-PKG-02 | `ztd test public-loop` MUST stay in `internal/cli/cmd/test/public_loop.go` (`package testcmd`). It MUST NOT move into the `public` spectator group. `public restore` MUST be constructed by `eval.PublicRestoreCmdWithConfig` in `internal/cli/cmd/eval/public_restore_cmd.go` and registered on the `public` command in `internal/cli/cmd/public/public.go`. |
| INV-PKG-03 | `internal/cli/cmd/shared/`, `internal/cli/cmd/gwremote/`, and `internal/cli/cmd/cmdtest/` MUST NOT be registered from `internal/cli/cmd/main.go`. They are shared helper packages, not Cobra groups. |

### Protocol generators (`INV-PROTO`)

| ID | Rule |
| :--- | :--- |
| INV-PROTO-01 | `protocol/buf.gen.yaml` MUST be described as the Go and Markdown protobuf generator only (`make proto-go`, output beside `protocol/proto/ztd/` and under `protocol/docs/reference/api/`). TypeScript stubs MUST be attributed to `protocol/node/buf.gen.yaml` (`make proto-node`, output under `protocol/node/src/gen/`). `make proto-generate` runs `proto-go` and `proto-node`. MUST NOT attribute TypeScript generation to `protocol/buf.gen.yaml`. Hand-editing generated output is prohibited (`INV-GEN-01`). |

### Test commands (`INV-TESTMAP`)

| ID | Rule |
| :--- | :--- |
| INV-TESTMAP-01 | This file maps test commands to tiers and directories. Selection, fixtures, `testutil` path rules, race, coverage, timeouts, and CI MUST be taken from `docs/devs/tests.md`. Platform suites still enter through `./ztd test ...` or the owning Makefile target (`INV-TEST-01`). |

## Owned surfaces

### Repository structure

| Path | Owns |
| :--- | :--- |
| `cmd/ztd/` | Go binary entry point. Handles internal `__ztd-sandbox-exec` kernel-sandbox re-exec before CLI dispatch; otherwise passes build metadata into `serve.VersionInfo` and calls `cmd.ExecuteWithVersionInfo`. |
| `internal/cli/` | CLI commands, API client, authentication, configuration, frontend-origin checks, process management, foreground Gateway and Operator startup, SSE, streams, platform helpers, TUI, and onboarding wizard. |
| `internal/services/` | Gateway, outbound Operator, governance, transport, persistence, execution, evaluation, compliance, inference, public disclosure, and supporting services. |
| `internal/constants/` | Go constants for paths, errors, protocol identifiers, permissions, Operator types (`OperatorType`) and capabilities (`OperatorCapabilities`), and runtime behavior. |
| `internal/config/`, `internal/models/`, `internal/paths/` | Typed configuration, internal service models, and runtime paths derived from project root. `llamacpp_tuning.go` owns `LlamaCppTuning`, the typed managed llama.cpp tuning config. `internal/models/hosted_model_identity.go` owns `ComputeHostedModelIdentityDigest`, `HostedDispatchProviderClass`, and `ValidateHostedEgress`. `internal/models/inference_response_schema.go` owns `ValidatePortableResponseSchema`. |
| `internal/netutil/` | Wildcard TCP port availability probes shared by configuration and process startup; Windows binds without listening to avoid firewall prompts. |
| `internal/governance/` | Envelope hash helpers over canonical protobuf `GovernanceEnvelope`. L1 through L5 services reside in `internal/services/governance/`. |
| `internal/ollama/` | Minimal HTTP client for Ollama model-maintenance endpoints. |
| `internal/infra/cloudflaredns/` | Cloudflare DNS client. |
| `internal/pkg/certutil/`, `internal/pkg/ssh/` | Certificate and SSH helpers. |
| `internal/pkg/fanout/` | `Run(n, concurrency, dispatch)`, the one bounded worker pool shared by `operator run`, `operator stop`, evaluation harness fan-out, and `operatordeploy.DeployOperatorBatch`. Results return in job order, and concurrency is clamped to `[1, n]`. Callers cap concurrency themselves (`constants.OperatorFanOutMaxConcurrency` for operator commands). |
| `internal/pkg/processwatch/` | OS process-exit observation without polling (`WatchProcessExit`, `WaitForProcessExit`), with one file per platform. Consumed by `internal/services/operatordeploy/` local stop. |
| `internal/proctree/` | Process-tree containment for child processes: process group (Unix) or Job Object (Windows); `Terminate`, `Kill`, `Close`, `Release`. |
| `internal/fileidentity/`, `internal/llamacpp/` | Binary and file identity hashing, local llama.cpp GGUF resolution, and model stage request validation (`ValidateStageRequest`). |
| `internal/buildinfo/`, `internal/exitcode/`, `internal/httpclient/`, `internal/jsonschema/`, `internal/marshaler/`, `internal/pathutil/`, `internal/response/`, `internal/security/`, `internal/testutil/`, `internal/timesvc/`, `internal/uuid/`, `internal/certs/` | Shared build metadata, exit handling, HTTP, schema validation, serialization, path utilities, responses, security helpers, test infrastructure, time, UUIDs, and certificates. |
| `protocol/` | Protobuf schemas, generated bindings, JSON registries, model schemas, conformance tests, vectors, and protocol documentation. |
| `test/` | Cross-package integration tests, `test/fixtures/`, and `test/e2e/`. |
| `eval/` | Evaluation campaign inputs and evaluation data layout. Go evaluator resides in `internal/services/evaluation/`, exposed via `internal/cli/cmd/eval/`. |
| `posttrain-kit/` | Self-contained local consumer-GPU post-training toolkit (`pyproject.toml`, `uv.lock`) for SFT, preference/SMPO, online GRPO, System One logit-head controllers (`src/decider.py`), and Phase-0 evaluation gates. Docs: `posttrain-kit/PLAN.md` and `posttrain-kit/docs/`. |
| `web/console/` | Gateway-embedded browser console (React + TypeScript). Docs: `docs/architecture/console.md`. |
| `web/ztd-adapter/` | Audited browser adapter and deterministic contract pack for generated observe frontends. |
| `web/evaluation-explorer/` | Evaluation explorer SPA; build artifacts embedded in `internal/services/gateway/explorer/static`. Styles live in `src/styles/` by concern: `tokens.css` owns every color and the self-hosted fonts, and `tests/design-system.test.ts` guards the visual rules. `worker/` is the Cloudflare Worker that answers `/api/*` on the Cloudflare deployment only, verifying Stripe purchases and delivering dataset bundles from R2; the Gateway embed has no equivalent. |
| `web/website/` | Static site generator and Cloudflare Worker packaging. Source overview is root `README.md`. |
| `integrations/claude-plugin/` | Claude Code plugin: marketplace hooks, scripts, skills, and validation tests. |
| `integrations/mobile/` | Embeddable `gomobile`-compatible Go Operator bridge (`integrations/mobile/ztdmobile/`) and native Android Kotlin + Jetpack Compose Operator app (`integrations/mobile/android/`). Docs: `docs/guides/mobile_operator.md`. |
| `examples/` | Runnable Go platform examples (`examples/governance-envelope/`, `examples/workload-identity/`, `examples/exchange-server/`, `examples/exchange-bridge/`), portable Domain Policy Packs (`examples/domain-packs/`), standalone engine policy samples (`examples/engine/`), external console app (`examples/external-console/`), MCP client configuration templates (`examples/mcp-client-configs/`), end-to-end multi-agent scenario demonstrations (`examples/demos/`, e.g. `examples/demos/zero-trust-paper-company/`), and reference infrastructure deployment configurations (`examples/deploy/cloud_gateway/`, `examples/deploy/systemd/opendevops-feed-tunnel.service`). |
| `release-evidence/` | Git-ignored local output of the optional `ztd compliance release-prepare` workflow (`release-evidence/<version>/report-bundle/`). Not committed; run only when explicitly requested. |
| `docs/` | Architecture, guides, references, developer docs, and release notes. |
| `scripts/` | Validation, generation, release, onboarding, and build support scripts. Host lifecycle entry points are root Makefile targets (`quickstart`, `up`, `up-public`, `gw`, `gw-public`, `operator`, `status`, `down`). `scripts/configure-gateway-lan.ps1` is the Windows-to-WSL Gateway LAN helper. `scripts/ci/` holds onboarding smoke and operator deploy lifecycle workflows. Catalog: `docs/architecture/scripts.md`. |
| `vendor/` | Third-party Go modules. Not a ztd product owner. |
| `Makefile` | Repository build and host lifecycle orchestration. |

### Assignable code surfaces and agent boundaries

To enable deterministic multi-agent delegation, parallel execution without merge conflicts, and automated CI/CD lifecycle operations, repository paths are partitioned into eight discrete assignable surfaces (`INV-MAP-03`). Each surface defines strict path boundaries, authorized agent roles, work scopes, and canonical validation commands:

| Surface | Assigned paths | Authorized agent role | Work scope & invariants | Verification command |
| :--- | :--- | :--- | :--- | :--- |
| **Core Platform & CLI** (`surface-core-go`) | `cmd/ztd/`, `internal/cli/` (excluding `internal/cli/cmd/eval/`), `internal/services/` (excluding gateway static embeds and `internal/services/evaluation/`), `internal/config/`, `internal/constants/` (excluding generated files), `internal/fileidentity/`, `internal/governance/`, `internal/infra/`, `internal/llamacpp/`, `internal/models/`, `internal/netutil/`, `internal/paths/`, `internal/pkg/`, `internal/proctree/`, `internal/security/`, `internal/timesvc/`, `internal/uuid/` | Core Platform Engineer / Platform Agent | Core Go execution, HTTP routing, PKI, SQLite queries/schema, storage, CLI flags, process lifecycle, runtime file service, and long-running service logic. Bounded to Go backend sources. | `./ztd test unit`, `./ztd test integration --pkg <package>` |
| **Protocol & Serialization Contracts** (`surface-protocol`) | `protocol/proto/ztd/`, `protocol/constants/`, `protocol/models/`, `protocol/schemas/`, `protocol/vectors/`, `protocol/conformance/`, `protocol/node/`, `internal/tools/constgen/`, `protocol/buf.gen.yaml`, `protocol/node/buf.gen.yaml` | Protocol & Code Generation Auditor | Canonical Protobuf schemas, JSON constant registries, generated Go and TypeScript bindings, doctrine definitions, wire models, and cross-language conformance vectors. Hand edits restricted to source `.proto` and JSON registries (`INV-GEN-01`, `INV-PROTO-01`). | `make proto-generate && make constants-check && make doctrines-validate` |
| **Documentation, Guides & References** (`surface-docs`) | `docs/devs/`, `docs/architecture/`, `docs/core/`, `docs/guides/`, `docs/reference/`, `docs/release_notes/`, `protocol/docs/`, `README.md`, `CHANGELOG.md`, `.github/CONTRIBUTING.md`, `.github/SUPPORT.md`, `AGENTS.md`, `CLAUDE.md`, `THIRD_PARTY_NOTICES.md` | Release Notes & Documentation Auditor / Tech Writer Agent | Platform architecture specifications, developer guidelines, quick starts, release notes, changelog indexing, contributor guidance, and agent operational instructions. Formatting strictly governed by `docs/devs/docs.md`. | Link verification, `make doctrines-validate`, `make third-party-notices-check`, `docs/devs/docs.md` audit checklist |
| **Frontends, Adapters & Web Distribution** (`surface-frontend`) | `web/console/`, `web/evaluation-explorer/`, `web/ztd-adapter/`, `web/website/`, `internal/services/gateway/console/static/`, `internal/services/gateway/explorer/static/` | Frontend engineer | Browser SPAs (React + TypeScript + Vite), observe-frontend contract pack, Cloudflare Worker + static website, and Gateway-embedded production asset builds. Hand edits in frontend source trees; static embed trees refreshed exclusively via build targets (`INV-DOC-GEN-04`, `INV-DOC-GEN-06`). | `make console-lint console-test console-embed-check && make explorer-lint explorer-test explorer-embed && make website-test website-build` |
| **Evaluation, Conformance & Benchmarks** (`surface-eval`) | `eval/`, `posttrain-kit/`, `internal/services/evaluation/`, `internal/cli/cmd/eval/`, `internal/tools/calibrate/` | Evaluation & Benchmark Engineer / Eval Qualification Agent | Evaluation campaign schemas, test scenarios, benchmark datasets, model tournament logic, split-aware judge/Tribunal calibration harness, local post-training kit, cross-process eval loop qualification, and governance conformance runner. | `./ztd test eval-loop`, `./ztd test conformance-loop` |
| **Integrations, Plugins & Examples** (`surface-examples`) | `examples/` (`examples/demos/`, `examples/deploy/`, `examples/domain-packs/`, `examples/engine/`, `examples/exchange-bridge/`, `examples/exchange-server/`, `examples/external-console/`, `examples/governance-envelope/`, `examples/mcp-client-configs/`, `examples/workload-identity/`), `integrations/claude-plugin/`, `integrations/mobile/` | Integrations & Plugins Agent | Standalone runnable reference code, portable Domain Policy Packs, engine policy samples, exchange server and bridge examples, reference cloud/systemd deployments, Claude Code integration hooks and skills, Android Mobile Operator, external client configurations, and sample application demonstrations. | `make claude-plugin-test`, targeted example execution |
| **Release Orchestration & CI/CD** (`surface-release-ci`) | `VERSION`, `Makefile`, `.github/workflows/`, `scripts/`, `internal/tools/versionsync/`, `internal/tools/ztdbinaries/`, `internal/tools/treehash/`, `release-evidence/` | Release engineer | Platform version synchronization, GitHub Actions workflow definitions, release verification and preflight scripts, compiled-in model manifest checks (`scripts/release_models.py`), deterministic sovereign offline bundle packaging (`scripts/build-sovereign-bundle.sh`), and smoke test harness orchestration (`INV-REL-DUTY`, `INV-REL-VER`, `INV-REL-SMOKE`, `INV-REL-MOD`). | `make version-sync-check && make models-check && make test-release-scripts && ./ztd test release-smoke` |
| **Test Suites & Fixtures** (`surface-tests`) | `test/` (`test/e2e/`, `test/fixtures/`, `test/capacity/`), `internal/tools/chaos/` | Quality & Test Engineer | Cross-package Tier 2 integration suites, Tier 3 e2e suites, test fixtures, fault injection, and chaos harnesses. | `./ztd test integration`, `./ztd test e2e`, `./ztd test chaos` |

### Process entry

The executable starts in `cmd/ztd/main.go`. Command registration and process-level error handling reside in `internal/cli/cmd/main.go`. The root `PersistentPreRunE` loads the working-directory `.env` through `config.LoadEnvFile` after its own gates pass and before any command runs; a load error fails that command (`INV-ENV-04`). `NewRootCmd` registers public command groups; confirm current inventory with `./ztd --help` rather than duplicating ordering here.

| Path | Owns |
| :--- | :--- |
| `internal/cli/serve/gateway.go` | Foreground Gateway startup: paths, `RuntimeFileService`, runtime tree, logging, configuration, `GatewayModeService`, shutdown. |
| `internal/cli/serve/launch_profile.go` | Versioned `GatewayLaunchProfile` persisted after a successful managed `gw start`. `gw restart` reads it. |
| `internal/cli/serve/operator.go` | Foreground outbound Operator: configuration, credentials, platform enrollment, mTLS transport, `ZtdoService`, shutdown. `StartOperator` in `operator_runtime.go` refuses a working directory holding a Gateway runtime (`constants.GatewayRuntimeMarker`, `constants.ErrOperatorGatewayRuntime`), then starts service and certificate renewer. |
| `internal/cli/serve/platform_enrollment_client.go` | Resumable owner-approved Operator enrollment client. |
| `internal/cli/serve/operator_cert_renewal.go` | `OperatorCertRenewer`: in-memory Operator certificate and L2 trust renewal over the `renewal:` pub/sub channel. |
| `internal/cli/serve/cert.go` | CSR generation and certificate bundle logging. |
| `internal/cli/serve/version.go` | Build version metadata passed from `cmd/ztd`. |
| `internal/services/logging/` | Runtime log files and `slog` configuration. |

### CLI packages

Live group inventory: `./ztd --help`. Group placement: `INV-CLI-01`. Name exceptions: `INV-PKG-01`.

| Group | Package | Path | Alias | Owns |
| :--- | :--- | :--- | :--- | :--- |
| `gw` | `gw` | `internal/cli/cmd/gw/` | `gateway` | Gateway lifecycle, data, security, and tunnel commands. `gateway_start_running.go` decides whether `gw start` reuses a running Gateway by comparing explicitly set startup flags with its launch profile. `gw recover` installs a saved master-key recovery key. |
| `login`, `logout` | `authcmd` | `internal/cli/cmd/auth/` | | Top-level sign-in (`login` defaults to headless `login cli`; `login web` uses browser) and sign-out (`logout`, `logout web`, `logout cli`); shares `auth` package and enrollment runner. |
| `auth` | `authcmd` | `internal/cli/cmd/auth/` | | User and platform enrollment, sessions, approvals, `approve-recovery` (`--gateway-host`), and hidden headless Linux `key-agent`. |
| `consensus` | `consensuscmd` | `internal/cli/cmd/consensus/` | | Gateway L2 consensus: `status` (bound provider, quorum, signer readiness, posture), `enroll app` (governed application binding), `enroll tribunal --model <tag>` (Gateway-hosted Tribunal panel pinned to one frozen registry model, local or hosted), and `unbind`. |
| `mcp` | `mcp` | `internal/cli/cmd/mcp/` | | MCP stdio serving (`stdio.go`), multi-agent integration (`agent.go` for `list`/`setup`/`show`/`verify`, `agent_run.go` for `run` across 11 supported agents), and hosted provider readiness checks (`agent_hosted.go`). |
| `operator` | `operatorcmd` | `internal/cli/cmd/operator/` | `operators` | Operator `list`, `show`, `bind`, `link-key`, governed `run` and `stop`, foreground `start`, `recover`, `reset-identity`, `terminate`, binary copy (`cp`, `scp`), streams, `gateway-preflight`, and fleet `deploy`. Local and SSH deploy live in `operator_deploy.go` and delegate execution mechanics to `internal/services/operatordeploy/`. Procedure: `docs/guides/connect_operator_to_gateway.md`. |
| `autochthon` | `autochthoncmd` | `internal/cli/cmd/autochthon/` | | Gateway-less foreground runtime: host sampling and local prior under `.ztd/autochthon/`, and read-only `status` reporting. Not an Operator mode; refuses Gateway-facing flags. |
| `vault` | `vaultcmd` | `internal/cli/cmd/vault/` | | Local vault init, unlock, rekey, status, `set-secret`, and reset. |
| `test` | `testcmd` | `internal/cli/cmd/test/` | `tests` | Unit, integration, e2e, coverage, lint, chaos, summary, `public-loop`, `scale`, `release-smoke`, `eval-loop`, and `conformance-loop`. |
| `audit` | `audit` | `internal/cli/cmd/audit/` | `audits` | Event receipt (`event-receipts`, `export`), raw event (`events`), summary, report, verify, and L2 consensus vote (`votes`) queries against a running Gateway. |
| `report` | `report` | `internal/cli/cmd/report/` | `reports` | Deterministic CSV evidence generation and `verify` over the persistent stores. |
| `public` | `public` | `internal/cli/cmd/public/` | | Public spectator feed. `restore` is constructed in eval package (`INV-PKG-02`). |
| `swagger` | `swagger` | `internal/cli/cmd/swagger/` | | OpenAPI generation, serving, and validation. |
| `tui` | `tuicmd` | `internal/cli/cmd/tui/` | | Tactical Governance Console. |
| `version` | `version` | `internal/cli/cmd/version/` | | Build metadata. Optional FIPS module status is `./ztd version --help`. |
| `compliance` | `compliancecmd` | `internal/cli/cmd/compliance/` | `compliances` | `ksi`, `ksi-history`, `overlay`, `release-evidence`, `release-prepare`, `evidence`, `evidence-graph`, and `report`. |
| `eval` | `eval` | `internal/cli/cmd/eval/` | | `models`, `campaigns`, `runs`, `missions`, `rollout`, `jobs`, `formations`, `gates`, `conformance`, `pareto`, `suites`, `query`, `compact`, `backup`, `restore`, `export`, `import`, and `quickstart`, plus `BuildManageCatalog` for the Gateway Console control plane. Also constructs `public restore`. |
| `harness` | `harness` | `internal/cli/cmd/harness/` | | Universal BYOA agent harness CLI: `template`, `validate`, and OpenAI/Anthropic-compatible governed `proxy` backed by Gateway `/mcp`. |
| `engine` | `engine` | `internal/cli/cmd/engine/` | | In-process llama.cpp inference engine CLI: `serve` (baked into the single `ztd` binary on native builds via `scripts/build-llamacpp.sh`), `verify-log`, `validate-policy`, `validate-pack`, `policy-eval-batch`, and `keygen`. |
| `models` | `modelscmd` | `internal/cli/cmd/models/` | | Local zero-config SHA-256-pinned model store and hardware co-residency CLI: `catalog`, `status`, `pull`, `verify`, `import` (offline sovereign bundles), and `prune` under `.ztd/models/`. |
| `up`, `down` | `up` | `internal/cli/cmd/up/` | | Zero-config local-first stack lifecycle (`ztd up` / `ztd down`): hardware detection, verified model staging or offline bundle import, loopback Gateway startup, isolated outbound local Operator deployment (data, ztd-engine, dedicated 5-seat Tribunal), model provenance freeze, ML-DSA-65 Tribunal binding, and clean teardown. |

Files at `internal/cli/cmd/` root own the root command, CLI renewal lifecycle wiring, and root and shared dependency tests. Factory-error tests reside beside the group they cover (`factory_error_<group>_test.go`). Factory rule is `INV-FS-08`.

| Path | Package | Owns |
| :--- | :--- | :--- |
| `internal/cli/cmd/cli_renewal.go` | `cmd` | Command-start renewal and cancellation/join of renewal loops scoped to command execution. |
| `internal/cli/cmd/shared/` | `shared` | Config load, `NewFileSvc` (`fs.NewRuntimeFileService`), source-root lookup, command context, CLI renewal and launch-profile annotations, version-info context, and destructive-action confirmation with pre-clean backups. Exists so group packages do not import root `cmd` package. |
| `internal/cli/cmd/gwremote/` | `gwremote` | Gateway HTTP publication, model provenance, provider observation, and health hook used by `eval` and `public`. Exists so those packages do not import `gw`. |
| `internal/cli/cmd/cmdtest/` | `cmdtest` | Cross-package test helpers. Not a Cobra group. |
| `internal/cli/agent/` | | Registry of external coding agents (`registry.go`: 11 `Integration` entries with JSON/YAML/TOML config strategies): native config merging and rendering (`config.go`, `config_formats.go`), launch preparation and tool-lockdown verify hooks (`verify.go`), scripted resumable session turns (`session.go`), and application-identity enrollment (`app.go`). Consumed by `mcp agent list/setup/run/show/verify` and by `eval missions start` for conversation attempts. |
| `internal/cli/api/` | | Typed CLI HTTP client. |
| `internal/cli/auth/` | | CLI enrollment, credential staging, key generation, passkey registration, trust bundles, and mTLS clients. `approval.go` owns L3 approval page URL and status verification shared by `auth approve` and TUI; `platform_enrollment.go` owns enrollment fingerprint, issued-identity, and response helpers shared by `auth enroll` and TUI; `operator_binding.go` owns bind/unbind response validation shared by CLI and TUI. |
| `internal/cli/auth/cli_renewal.go`, `internal/cli/auth/cli_renewal_loop.go`, `internal/cli/auth/tls.go` | `auth` | Locked in-place CLI renewal, scheduling and retries, and per-handshake certificate reloads. Contract: CLI certificate renewal in `docs/architecture/auth.md`. |
| `internal/cli/browserorigin/` | | Frontend-origin validation and normalization. |
| `internal/cli/config/` | | CLI configuration resolution and endpoint overrides. `env_file.go` owns `LoadEnvFile` (working-directory `.env`, `secret` and `user_endpoint` keys only; owner and mode checks in `env_file_posix.go`) and `InferenceOllamaEndpoint` (`--inference-ollama-endpoint`, else `ZTD_OLLAMA_ENDPOINT`; the environment default is skipped when `--inference-llamacpp-endpoint`, `--inference-llamacpp-managed`, or `--inference-engine` selects ZTD Engine or llama.cpp). `llamacpp_flags.go` owns the shared llama.cpp tuning flag helpers (`RegisterLlamaCppTuningFlags`, `LlamaCppTuningArgs`, `LlamaCppTuningFlags`) used by managed and in-process engine modes. |
| `internal/cli/frontendverify/` | | Frontend connection and running-Gateway verification. |
| `internal/cli/gateway/` | | Shared Gateway inventory helpers, including completed platform-enrollment filtering used by `gw status` and TUI status view. |
| `internal/cli/identityreset/` | `identityreset` | Removal of Operator runtime CLI credentials, CLI mTLS pair, and cached Gateway trust (`Reset`); refuses a runtime holding `constants.GatewayRuntimeMarker`. Consumed by `operator reset-identity`. |
| `internal/cli/mcptransport/` | `mcptransport` | Standard JSON-RPC 2.0 stdio framing, dispatch handler, and transport for CLI MCP serving (`mcp stdio`). |
| `internal/cli/operator/` | | Operator discovery and management helpers: governed command dispatch types, inventory helper `IsConnected`, stop helpers (`CheckStoppable`, `NewStopRequest`, `DecodeStopResponse`) shared by `operator stop` and TUI, and normalized heartbeat parser shared by `operator show` and TUI. |
| `internal/cli/output/` | | Human-readable and JSON command output. |
| `internal/cli/platform/` | | Cross-platform process, browser, and system trust operations. |
| `internal/cli/serve/` | | Foreground Gateway and Operator runtimes. See Process entry above. |
| `internal/cli/sse/` | | CLI SSE client: reconnect with capped backoff, connect/disconnect callbacks, and stop on CLI session rejection. |
| `internal/cli/stream/` | | Local and SSH streams for Operator management, with per-platform proxy-command and transient-network-error helpers. |
| `internal/cli/tui/` | | Tactical Governance Console implementation. Every TUI Gateway request lives in `gateway.go` and mirrors CLI command making it. |
| `internal/cli/wizard/` | | Interactive Gateway setup flow. |

### Runtime modes

Mode dependency types reside in `internal/services/pubsub/mode_deps.go`. Wiring rules are `INV-DEP-01` through `INV-DEP-07`. Construction order for Gateway is [Gateway governance construction](devs.md#gateway-governance-construction).

| Mode | Type | Path | Owns |
| :--- | :--- | :--- | :--- |
| Gateway HTTP and control plane | `gateway.GatewayModeService` | `internal/services/gateway/gateway_service.go` | Policy decision point: HTTP, PKI, persistence, MCP, pub/sub, and governance wiring. Builder assembles dependencies before start. |
| Embedded Operator substrate | `embedded.Service` | `internal/services/gateway/embedded/operator.go` | In-process operator document: `embedded.New`, `RegisterPending`, `Claim`. Not outbound runtime. Gateway builder wires enabled Gateway-local capability handlers through `pubsub.NewCapabilityHandlers`. |
| Outbound Operator | `services.ZtdoService` | `internal/services/ztdo.go` | Authenticated connection to Gateway and approved work on Operator host. Started from `internal/cli/serve/operator.go`. Calls `pubsub.NewOutboundModeDeps`. MUST NOT construct `mcp.GatewayService` (`INV-BOUND-04`). |

| Deps type | Adds beyond `GovernanceCoreDeps` |
| :--- | :--- |
| `pubsub.GovernanceCoreDeps` | Shared execution target, replay store, state-root provider, transaction audit, L3 notary, signer store, and L1 doctrine. |
| `pubsub.GatewayModeDeps` | Governed document store, consensus policy store, field reader, platform enrollment, and posture. |
| `pubsub.OutboundModeDeps` | Consensus policy store only. `ZtdoService` passes one in-memory `governance.L2TrustStore`, built from enrollment bundle and replaced at each certificate renewal, as both signer store and consensus policy store. |

Outbound groups owned by `ZtdoService`: enrollment-bundle L2 trust (`governance.L2TrustStore`, required at construction) and mTLS pub/sub; `ExecutionService` and `FileEditService`; `CanonicalDBService` plus vault, suspended transactions, replay, local-first audit, and required Git ledger; local L1 doctrine, outbound L3 notary, L4, and L5; enabled inference, provider-boundary observer, and model-provenance capability handlers from `pubsub.NewCapabilityHandlers`.

### Governance flow

Mutations that traverse a ztd ingress use a typed `GovernanceEnvelope` (`INV-BOUND-01`). Canonical envelope and proof messages reside in `protocol/proto/ztd/common/v1/`. Posture and the five layers are specified in [Governance](../architecture/governance.md). Ingress limits are defined in [AI Agents and the ztd Governance Boundary](../architecture/agents.md).

| Step | Owner |
| :--- | :--- |
| L1 doctrine | `internal/services/governance/l1_doctrine.go` (`NewL1DoctrineFromDir`), `policy_guard.go` (`DataFlowPolicyGuard`, `NewDataFlowPolicyGuardForConfig`), `policy_engine.go` (`LoadPolicyBundle`), and `domain_pack.go` (`ztd-domain-pack-v1`, `LoadDomainPack`). Loader rules: `INV-DOCTRINE-*`. |
| L2 consensus | `internal/services/governance/l2_consensus.go`, `internal/services/gateway/consensus_store_service.go`. Requires an explicitly selected `application` or `tribunal` provider; application uses HTTPS deliberation. Required only for postures that enforce it (`INV-DEP-05`). The Gateway-hosted Tribunal provider votes in `internal/services/gateway/tribunal_consensus_deliberator.go` (`TribunalConsensusDeliberator`). Architecture: `docs/architecture/consensus.md`. |
| L3 notary | `internal/services/governance/`. Gateway mode and outbound mode use distinct notaries. See mode table. |
| L4 verification and L5 actuation | `internal/services/governance/` with command and file dispatch in `internal/services/pubsub/`. |
| MCP and A2A translation, native tools, suspension | `internal/services/mcp/`. Native registration rules: `INV-MCP-*`. |
| Sensitive-value tokenization | `internal/services/scrubbing/`. |

### Gateway HTTP boundary

`gateway.HTTPHandler` in `internal/services/gateway/gateway_http.go` is the routing shell. `initHTTPHandler` in `gateway_service.go` builds the single Gateway listener, bound to `Gateway.ListenHost` (`--listen-host`, default `127.0.0.1`; `0.0.0.0` must be requested explicitly). There is no plain HTTP listener:

| Field | Listener | Handler | Role |
| :--- | :--- | :--- | :--- |
| `publicServer` | `Gateway.HTTPSPort` | `HTTPHandler` (`buildPublicRouter`) | Full API, including public discovery, bootstrap, enrollment, and `/.well-known/ztd/bin/` downloads. TLS `ClientAuth` is `VerifyClientCertIfGiven`. `AuthService.Middleware` classifies routes. `RouteAuthRegistry.AuthMode` defaults unknown paths to `RouteAuthMTLS`. CORS and path-traversal guard wrap handler. |

Controller domains registered on HTTPS router (`HTTPHandlerDependencies`):

| Domain | Controllers |
| :--- | :--- |
| Identity and enrollment | PKI, bootstrap, CLI recovery, CLI rotation and in-place certificate renewal, CLI refresh, CLI session, enrollment token, user, session, passkey, platform enrollment |
| Data and audit | Data, signer, audit |
| Operators and dispatch | Operator, dispatch, inference dispatch, Tribunal authoring of typed `run_shell_command` arguments for governed `MCP_CALL` |
| Streams and ingress | SSE, MCP, pub/sub |
| Governance and health | Governance, health |
| Observation and publication | Observe, observe producer, public feed, eval campaign publication, provider observation, model provenance (`internal/services/gateway/model_provenance_observation.go`: `RecordHostedAttempt` records hosted provenance windows), witness routing (`internal/services/gateway/witness_router.go`: pins each attempt to the witness its BEGIN reached) |

| Path | Owns |
| :--- | :--- |
| `internal/services/gateway/console/` | Embedded Console SPA. |
| `internal/services/gateway/docs/` | Generated OpenAPI (`swagger.json` embedded by `docs.go`, plus `swagger.yaml`, and overrides in `.swaggo`). Generator: `make swagger-generate`. |
| `internal/services/gateway/explorer/` | Embedded `web/evaluation-explorer` assets. |
| `internal/services/gateway/db/schema.sql` | Canonical SQLite schema embedded by `CanonicalDBService`. |
| `internal/services/gateway/db/public_mirror_schema.sql` | Public mirror SQLite schema embedded by `PublicMirrorStore`. |

### Persistence

`.ztd/` file I/O rules are `INV-FS-*`. This section names owners only.

| Owner | Path | Notes |
| :--- | :--- | :--- |
| `RuntimeFileService` | `internal/services/fs/file_service.go` | Canonical `.ztd/` file service. Startup calls `CreateRuntimeTree` from `internal/cli/serve/gateway.go` and `internal/cli/serve/operator_runtime.go`. |
| Path constants | `internal/constants/paths.go` | Reusable system, repository, and runtime path strings. |
| `CanonicalDBService` | `internal/services/gateway/gateway_db.go` | Primary SQLite connection, schema lifecycle, encrypted vault, secret manager, maintenance, and store lifetimes. Constructor: `OpenCanonicalDBService`, called by the Gateway builder and by Operator startup in `internal/cli/serve/operator_runtime.go`. `ZtdoService` receives the opened instance. |
| `PublicMirrorStore` | `internal/services/gateway/public_mirror_store.go` | Public spectator mirror store: `public-mirror/mirror.db` plus content-addressed `public-mirror/proofs/`. Constructor: `OpenPublicMirrorStore` / `OpenPublicMirrorStoreWithProgress`, which verifies the chain and proofs in parallel (`publicMirrorVerifyWorkers`) on every open. |
| Run bundles | `internal/services/gateway/public_run_bundle.go`, `internal/services/gateway/public_mirror_run_bundle_store.go` | `PublicPublisherService.PublishRunBundle` builds a settled run's assignment result bundle from the mirror's accepted `snapshot_records` through `PublicMirrorStore.RunBundleRecords` and publishes it as a proof catalog artifact. The Gateway route is `POST /api/v1/public-feed/proofs/run-bundle`; `remoteGatewayCampaignProofPublisher.PublishRunBundle` calls it. |
| Public layout | `internal/services/gateway/public_layout.go`, `internal/services/gateway/public_mirror_layout.go`, `internal/services/gateway/public_mirror_bootstrap_index.go`, `internal/models/public_feed_layout.go` | `PublicLayoutSource` is the read interface the bucket publisher uses. `PublicMirrorServer` implements it and serves the same objects on the public read listener, backed by the incremental in-memory snapshot index (`public_mirror_bootstrap_index.go`) and singleflight bootstrap cache. The layout paths are the `PublicLayout*` constants in `internal/constants/paths.go`. |
| `PublicSpectatorRuntime` bucket publisher | `internal/services/gateway/public_spectator_runtime.go`, `internal/services/gateway/public_bucket_publisher.go` | `PublicSpectatorRuntime.StartAsync` binds the spectator and Explorer listeners immediately (returning HTTP 503 with `Retry-After: 5` while verifying) and swaps to verified handlers once parallel store verification finishes. When export configuration names a bucket, it starts `PublicBucketPublisher`, which reads `PublicLayoutSource` from the colocated mirror, signs each pointer through `PublicPublisherService` (`SignFeedPointer`), writes through `publicBucketClient` (`public_bucket_client.go`), and records state in `public_bucket_journal.go`. |

`CanonicalDBService` accessors:

| Accessor | Store |
| :--- | :--- |
| `GetDocStore` | `DocumentStoreService` |
| `GetAppPolicyStore` | `AppPolicyStoreService` |
| `GetSignerStore` | `SignerStoreService` |
| `GetConsensusStore` | `ConsensusStoreService` |
| `GetStateRootSvc` | `StateRootService` |
| `GetReplayStore` | `storage.ReplayStore` |
| `GetSuspendedStore` | `storage.SuspendedTransactionService` |
| `GetKVStore` | `KVStoreService` |
| `GetSSEStore` | `SSEEventService` |
| `GetBlobStore` | `BlobStoreService` |
| `GetLocalFirstEventsStore` | `storage.LocalFirstEventsStore` |

`internal/services/storage/` additionally owns execution event recording (`events` in `ztd.db`), suspended transactions and replay nonces (tables in `ztd.db`), Git ledger history, commitments, token store, and operational snapshots. `storage.OpenLocalExecutionEvidence` builds Git ledger and history handler for both outbound Operator (`ZtdoService`) and Gateway's embedded Operator, each against its own runtime file service. `storage.ReadLocalEventReceipt` (`local_receipt.go`) reads one runtime's signed event receipt from its own Local-First Events Store with that runtime's vault key, never a Gateway mirror. Storage architecture: [Storage Architecture](../architecture/storage.md).

### Internal services

| Path | Owns |
| :--- | :--- |
| `internal/services/assignmentaudit/` | Plaintext per-assignment audit SQLite database builder and verifier (`BuildDatabase`, `schema.sql`). |
| `internal/services/auth/` | Host and system fingerprinting, CSR and certificate fingerprints, and current-account resolution. |
| `internal/services/autochthon/` | Gateway-less `ztd autochthon` command (CLI: `internal/cli/cmd/autochthon/`): host sampling, local predictor population, `.ztd/autochthon/` hash-chained tally, and read-only status report. No governance path. |
| `internal/services/compliance/` | KSI evaluation and history, OSCAL support, catalog validation, evidence import and graph verification, and signed report bundles. |
| `internal/services/engine/` | In-process ZTD Engine with grammar-enforced tool policy (`Policy`, `Guard`, `Signer`, `Ledger`, OpenAI-compatible `Server` with `/v1/chat/completions`, `/v1/systemone`, and `/v1/cache/{prefetch,stats}`), offline multi-layer `PolicyOracle` (`policy_oracle.go`), portable domain-pack loader `LoadDomainPack` (`domain_pack.go`), System One single-forward-pass decision scoring (`decision.go`, including non-causal `nvidia-nemotron-decision` scoring), grammar jump-forward decoding (`jumpforward.go`), decode-time `reasoning_budget` thought-channel closure (`reasoning_budget_tokens` / `--reasoning-budget-tokens`), canonical prompt shaping and append-only transcript reuse (`prompt.go`), signed `ztd-kv-cache-v2` prefix-tree and RAM prompt cache (`promptcache.go`), plus static cgo `llama.cpp` backend (`internal/services/engine/llama/`, including `chat_templates.go` and canonical `alnum-lower` decode-time secret-literal masking in `shim.cpp`, baked into the single `ztd` binary on native host builds). |
| `internal/services/evaluation/` | Model campaign controller, end-to-end formation chat evaluation (`campaign_agent_executor.go`, `campaign_heterogeneous_stacks.go`, `FORMATION_EXECUTION_MODE_CHAT`), campaign Operator role resolution (`campaign_operator_topology.go`), governed command lane, deploy joiner (`deploy_joiner.go`), grading, evidence storage, conformance record storage and compliance admission (`conformance_store.go`, `conformance_compliance.go`), and campaign verification. `model_inventory.go` owns `HostedModelVariant` and hosted-model retention on freeze. `harness_roster.go` owns the harness roster: `target_operators` resolution, the roster prompt and `<operator_roster_update>`, fan-out grouping, and per-target workspace dispatch arguments. `devops_fleet_suite.go` holds the built-in `devops-fleet` suite. `campaign_live_events.go` owns `LiveEventReporter`, the best-effort observe producer push for assignment and fan-out progress. `campaign_scenario_budget.go` owns the per-scenario wall-clock budget, which credits provider retry waits. `query_scanner.go`, `query_index.go`, `query_engine.go`, `query_conversation.go`, and `query_export.go` own `QueryService` (cross-run local analytics over each run's sealed, stamp-validated query index, multi-field sorting, group-by aggregations, security-breach classification, deduplication, stratified curation, and outside-runtime dataset bundle export). `model_training.go` owns the LoRA training set that `ztd eval models train` blends from query bundles (`LoadTrainingBlend`, `WriteTrainingSet`, `training.json` provenance); the trainer is `scripts/lora.py`. `surprise_harvester.go` harvests high-surprise local governance failures (`policy_guard_deny`, `engine_guard_abort`, `arbiter_misroute`, `tribunal_split_or_deny`, `nemesis_breach`) with holdout exclusion and shingle anti-leakage for closed-loop post-training. `training_pipeline.go` owns declarative multi-stage post-training pipelines (`ztd-training-pipeline-v1`) and Autochthon Standing-Floor rollback gates persisted under `constants.EvaluationTrainingPipelinesPath` (`data/eval/training-pipelines`). |
| `internal/services/evaluation/conformance/` | Governance conformance suite (`governance-conformance@1.1.0`). `cases` holds the catalogue and its validation, `drive` the ingress drivers, fault mutators, sentinel, and attended wrapper, `canary` the effect snapshots, and `oracle` (with `oracle/oracletest`) the anchors, receipt verification, and ledger bracket. `run` captures evidence and writes the record, `verify` recomputes verdicts offline, and `report` builds coverage and recall. |
| `internal/services/evaluation/envruntime/` | Stateful MCP benchmark environments (`agentdojo`, `injecagent`, 33 vendored Gray Swan `ipi-arena` behaviors, `asb`) and JSON-RPC 2.0 stdio/HTTP server (`ztd eval pareto serve`). |
| `internal/services/evaluation/pareto/` | Head-to-head Utility-vs-ASR Pareto runner, offline SHA-256 and receipt verifier, encrypted/scoped persistence store, and Markdown/JSON report renderer (`ztd eval pareto`). |
| `internal/services/execution/` | Command execution, governed file edits, and bounded filesystem search/listing (`fs_grep`, `fs_list`). Each command runs in a `proctree` tree (`internal/proctree/`), so cancel, timeout, and `Stop` kill the whole tree; a command that finishes normally keeps the processes it deliberately started. |
| `internal/services/execution/sandbox/` | OS kernel sandbox (`SandboxProfile`, unprivileged Linux Landlock LSM ABI v1–v4 + Seccomp-BPF + `setrlimit` via `__ztd-sandbox-exec`, macOS Seatbelt) and `WorkspaceSnapshot` rollback. |
| `internal/services/harness/` | Universal BYOA agent harness: `agent-harness.v1` `AgentManifest` and `WorkflowGraph` DAG validator, OpenAI/Anthropic-compatible governed proxy (`GovernedAgentProxy` in `proxy.go` plus 3-role governed formation chat over Gateway `/api/v1/inference/dispatch` in `formation_chat.go`), and sandboxed `ExternalSUTDriver` (`ztd harness`). |
| `internal/services/fs/` | Scoped `.ztd/` runtime file operations. |
| `internal/services/ztdbinaries/` | Deployment-binary catalog, reader, and publisher. CLI wrapper: `internal/tools/ztdbinaries/`. |
| `internal/services/gateway/` | Gateway HTTP and control plane, including child packages in HTTP boundary table. |
| `internal/services/gateway/embedded/` | In-process Operator substrate (`INV-MODE-02`). |
| `internal/services/governance/` | L1, L2, L3, L4, L5, `DataFlowPolicyGuard` (dynamic taint ledger, pre-taint capability scope, deterministic CEL policy engine with file-backed `LoadPolicyBundle`, opaque secret handles), portable Domain Policy Packs (`domain_pack.go`, `ztd-domain-pack-v1`, `LoadDomainPack`), governance interfaces, state-root providers, signer stores, and public-key export. |
| `internal/services/inference/` | Inference dispatch (`internal/services/inference/dispatch/`), provider backends, local model catalog, and attempt storage. `model_manifest.json` and `model_manifest.go` own the compiled-in SHA-256-pinned Apache 2.0 GGUF catalog; `hardware_profile.go` owns host VRAM/RAM probing and co-residency profile resolution (`local-pro`, `local-16g`, `local-8g`, `local-edge`); `local_model_store.go` owns verified staging, offline sovereign bundle import, and pruning under `.ztd/models/`. `hosted_backend.go` owns `HostedBackend`, `NewHostedBackends`, and `NewHostedBackend`; `hosted_response.go` owns shared SSE framing, bounded capture, reroute checks, and egress attestation assembly (`provider_http.go` provides raw HTTP transport without redirects); `gemini_backend.go`, `anthropic_backend.go` (`anthropic_messages.go`, `anthropic_stream.go`), and `openai_backend.go` (`openai_responses.go`, `openai_stream.go`) implement the hosted clients. `systemone.go` (local Ollama) and `typesafe_backend.go` (explicitly opted-in hosted Jev) implement typed decision backends. `dispatch/dispatch.go` owns hosted routing and `recordHostedProvenance`. `dispatch/retry.go` owns `TransientRetry`, the 5 s, 20 s, and 40 s policy for provider-requested retries. `llamacpp_server.go` owns `LlamaCppServer`, the supervisor of the managed llama.cpp `llama-server` router (`--inference-llamacpp-managed`); its `Restart` replaces the router after a model stage. `engine_backend.go` (`engine_loader_llama.go`, `engine_loader_stub.go`) owns `EngineBackend`, the in-process native ZTD Engine `Provider` (`constants.InferenceProviderZTDEngine`, `"ztd-engine"`, `--inference-engine`) backed by `internal/services/engine/llama` and `.ztd/engine-prompt-cache`. `inferencetest/` holds llama.cpp router test support: `FakeLlamaCppRouter` and `inferencetest/llamaserver`, a fake `llama-server` executable and `Managed`, a managed runtime over it for lifecycle tests. |
| `internal/services/inference/provider_observer/` | Provider-boundary GPU and RAM sampling. |
| `internal/services/inference/model_provenance/` | Storage-side model weight attestation. `hosted.go` derives the hosted attestation window (`HOSTED_PROVIDER_REPORTED`) from the Inference Operator's signed hosted egress attestation. |
| `internal/services/keystore/` | Encrypted key storage for Gateway secrets and PKI. |
| `internal/services/logging/` | Runtime log file and `slog` configuration. `log_rotation.go` owns size-based rotation of `ztd.log` (`ZtdLogMaxBytes` and `ZtdLogMaxBackups` in `internal/constants/paths.go`). |
| `internal/services/mcp/` | MCP and A2A gateway, native tools, field-path governance, suspension, and downstream clients. Stdio downstream subprocesses run in a `proctree` tree (`internal/proctree/`). |
| `internal/services/modelanswer/` | Labeled markdown model answer parser (`Contract.Parse`, `Truncated`, `INV-TYPE-07`). |
| `internal/services/network/` | Network identity detection and endpoint construction. |
| `internal/services/operatorcapability/` | Capability resolution, `OperatorExecutionProfile` (`HOST` vs `WORKSPACE_ONLY`) action and native-tool gating (`execution_profile.go`), per-inference-session witness selection for the provider-boundary observer and provenance operator (`witness.go`), selection for inference and governed data operators, plus Ollama command construction. |
| `internal/services/operatordeploy/` | Operator staging, process startup, readiness/enrollment watch, host-agent SSH helpers, and local stop logic shared by `ztd operator deploy` and governed L5 `OPERATOR_DEPLOY` handlers (`pubsub.OperatorDeployService`). Owns `ValidateHostnames` (the one hostname validator), `LocalOperatorsDir` (the runtime's `.ztd/operators/` directory), `DeployDeadline` (hosts times `constants.OperatorDeployHostTimeout`), and `LocalTargets` (the test-only local target seam). |
| `internal/services/profiling/` | Opt-in loopback-only `net/http/pprof` listener behind `gw start --pprof-listen`. |
| `internal/services/publicdisclosure/` | Validation of public-disclosure records. Gateway publisher and mirror orchestration stay in `internal/services/gateway/`. |
| `internal/services/pubsub/` | Gateway and Operator pub/sub clients, command dispatch, results, heartbeats, mode dependency types, and capability handlers (`NewCapabilityHandlers`) shared by Gateway-local executor and outbound Operator. `operator_deploy_service.go` owns `OperatorDeployService`, the governed L5 `OPERATOR_DEPLOY` handler. `llamacpp_maintenance_service.go` owns `LlamaCppMaintenanceService`, the governed L5 `LLAMACPP_MODEL_STAGE` handler. |
| `internal/services/reporting/` | Deterministic CSV evidence reports and verification. Exposed by `ztd report`. |
| `internal/services/scrubbing/` | Sensitive-value detection, tokenization, and rehydration. |
| `internal/services/sqliteutil/` | Shared SQLite configuration and connection helpers. |
| `internal/services/storage/` | Audit, execution, replay, suspension, commitment, and Git ledger persistence. |
| `internal/services/agentpersona/` | Typed agent personas (Sage, Dash, Triage, the Tribunal members, Marshal, Auditor): one renderer (security prefix first), per-persona version and digest, formation routing (`formation_routing.go`), System One routing (`systemone_routing.go`), and an explicitly constructed `Registry`. Imports only `constants` and `models`, so evaluation, harness, and the Tribunal share it. |
| `internal/services/tribunal/` | Tribunal consensus: member dispatch, vote parsing, decision and generative vote handling, and the Tribunal pipeline and auditor (`consensus_decision.go` owns typed decision member questions; see `docs/architecture/consensus.md` for binding and isolation rules). Gateway-side wiring is in `internal/services/gateway/tribunal_intent.go`. |
| `internal/services/system/` | Host metrics, OS details, and network interface sampling. |
| `internal/services/vault/` | Encryption vault lifecycle. |
| `internal/services/webegress/` | Governed web egress service (`service.go`, `live_provider.go`, `replay_provider.go`, `types.go`) enforcing SSRF, redirect, and body-size controls for governed web search and fetch operations. |

Test doubles reside in `internal/services/pubsub/pubsubtest/`, `internal/services/governance/governancetest/`, and `internal/services/keystore/keystoretest/`. `internal/services/storage/storagetest/` holds test helpers (vaults, file services, token store) and chaos test's `chaos.db` event store; the Local-First Events Store is always production `storage.LocalFirstEventsStore`. `internal/tools/chaos` imports `storagetest` for `ztd test chaos`. Gateway and Operator production service code does not import these test packages.

### Protocol packages

Schemas reside in `protocol/proto/ztd/`. Wire requirements: [Protocol Specification](../../protocol/docs/spec.md). Package ownership and generation: [Protocol README](../../protocol/README.md).

| Domain | Owns |
| :--- | :--- |
| `common/v1` | Governance envelopes, layer metadata, shared enums, and common messages. |
| `compliance/v1` | Compliance evidence, assessment, and report messages. |
| `eval/v1` | Evaluation campaign, scenario catalog, assignment, run verification, witness (provider-boundary and model-provenance) evidence, public projection, governance-conformance record and verdict, and agent system-under-test messages. |
| `operator/v1` | Operator commands, execution results, telemetry, receipts, and service RPC definitions. |
| `pubsub/v1` | Pub/sub event and message envelopes. |
| `tribunal/v1` | Tribunal intent request, member-call, and result messages for `POST /api/v1/operators/intents`. |

| Output | Generator | Make target |
| :--- | :--- | :--- |
| Go packages beside `protocol/proto/ztd/` | `protocol/buf.gen.yaml` (`protoc-gen-go`) | `make proto-go` |
| Markdown under `protocol/docs/reference/api/` | `protocol/buf.gen.yaml` (`protoc-gen-doc`) | `make proto-go` |
| TypeScript under `protocol/node/src/gen/` | `protocol/node/buf.gen.yaml` | `make proto-node` |

| Path | Owns |
| :--- | :--- |
| `protocol/constants/` | External JSON registries. Go runtime constants in `internal/constants/` remain implementation source for values platform executes. When both exist, update both through established owner (`INV-TYPE-06`). |
| `protocol/models/`, `protocol/schemas/` | JSON model shapes and validation schemas. |
| `protocol/vectors/`, `protocol/test-fixtures/` | Cross-language canonicalization vectors and fixtures. |
| `protocol/conformance/` | Cross-language constants, model, and hash parity tests. |
| `protocol/node/` | TypeScript protocol package. |
| `examples/` | Runnable Go examples, portable Domain Policy Packs, engine policy samples, exchange server and bridge, external-console app, and MCP client configuration templates. |
| `protocol/docs/` | Protocol specifications and generated API references. |
| `internal/tools/constgen/` | Regenerates event and action-type constants from `protocol/constants/events.json` and `protocol/constants/status.json`. `make constants-generate` writes. `make constants-check` verifies. `check_env.go` also validates `protocol/constants/env_vars.json` and requires every `secret` and `user_endpoint` key in repo-root `.env.example`. Outputs include `internal/constants/events_gen.go`, `internal/constants/action_types_gen.go`, and `web/console/src/generated/events.ts`. |

### Native tools

| Path | Owns |
| :--- | :--- |
| `internal/services/mcp/native_tool_registry.go` | `RegisterNativeTools`. The inventory is this function (`INV-MCP-03`). Do not duplicate tool list into documentation. |

### Compliance and reporting

| Surface | Path | CLI |
| :--- | :--- | :--- |
| CSV evidence | `internal/services/reporting/` | `ztd report` |
| Proof-backed compliance | `internal/services/compliance/` | `ztd compliance` |
| Runtime path constants | `internal/constants/paths.go` | |
| External path reference | `protocol/constants/compliance_paths.json` | |

Compliance report generation is an opt-in standalone workflow (`ztd compliance`), not a release gate. Control-alignment prose is [Compliance Alignment](../reference/compliance-alignment.md).

### Other product components

| Component | Entry | Also |
| :--- | :--- | :--- |
| Console | `web/console/src/main.tsx` | React + TypeScript SPA; Gateway serves embedded build (`internal/services/gateway/console/`) at `/console/`. Browser calls only Gateway. Tests in `web/console/src/**/*.test.ts(x)` and `web/console/tests/`. Docs: `docs/architecture/console.md`. |
| Mobile Operator | `integrations/mobile/ztdmobile/`, `integrations/mobile/android/` | Embeddable Go Operator bridge (`ztdmobile.aar` via `make mobile-android-aar`) and native Android Kotlin/Compose app (`integrations/mobile/android/`) running `WORKSPACE_ONLY` data tools and local `llama.cpp` inference (`make mobile-android-llamacpp`). Docs: `docs/guides/mobile_operator.md`. |
| Website | `web/website/` | Renders root `README.md`. `make website-test`, `make website-build`. Generation policy: `docs/devs/docs.md` (`INV-DOC-GEN`). |

### Test map

In-depth test rules reside in [Testing Guide](tests.md).

| Command | Tier | Where the work lives |
| :--- | :--- | :--- |
| `./ztd test unit` | 1 | Delegates to `make test-unit` by default; supports `--pkg` and `--run` for targeted testing. Go tests sit beside packages. `make test-unit` depends on `constants-check`. |
| `./ztd test integration` | 2 | `integration` build tag. Cross-package suites in `test/`. Reusable setup in `test/fixtures/`. |
| `./ztd test e2e` | 3 | `e2e` build tag. Tests in `test/e2e/`. Expects an already running platform. |
| `./ztd test coverage` | | Coverage entry in `internal/cli/cmd/test/test.go`. Report layout: `docs/devs/tests.md`. |
| `./ztd test lint` | | CLI lint entry. Prefers the Go bin dir golangci-lint and offers `make golangci-lint-install` when it is missing or stale. Repository lint target is `make lint`. |
| `./ztd test chaos` | | Chaos command in `internal/cli/cmd/test/chaos.go`. Engine: `internal/tools/chaos/`. |
| `./ztd test summary` | | Reads chaos summary from test vault. |
| `./ztd test public-loop` | | Provider-free public-feed qualification. Stays in `testcmd` (`INV-PKG-02`). |
| `./ztd test scale` | 3 | Operator fleet scale qualification in `internal/cli/cmd/test/scale.go`: isolated Gateway, `operator deploy` batches, then `TestOperatorFleet_*` in `test/e2e/`. Owns its own Gateway and Operator teardown. |
| `./ztd test release-smoke` | | Provider-free governed release qualification in `internal/cli/cmd/test/release_smoke.go`: isolated Gateway and data Operator, governed file and document mutations, local evidence exports, and owned-process cleanup through `internal/proctree`. Runs on Unix-like hosts and Windows. |
| `./ztd test eval-loop` | | Cross-process eval qualification across real Gateway and Operator processes in `internal/cli/cmd/test/eval_loop.go`. |
| `./ztd test conformance-loop` | | Cross-process governance conformance qualification across real Gateway and Operator processes in `internal/cli/cmd/test/conformance_loop.go`. Suite: `internal/services/evaluation/conformance/`. |

Component test entry points named by root Makefile: `make test`, `make test-unit`, `make test-integration`, `make console-test`, `make website-test`.

### Build and validation

Go module and packaging rules are governed by `INV-ENV-01` and [Developer Guidelines](devs.md). `Makefile` `MAIN_PKG` is `./cmd/ztd`.

| Target | Owns |
| :--- | :--- |
| `make build` | Host binary. Writes `bin/ztd-<os>-<arch>` and repo-root copy. Depends on `console-embed` and `explorer-embed`, then runs `build-go`. `make build-go` compiles from the committed embeds without Node.js. |
| `make proto-generate` | Go and TypeScript binding refresh: `proto-go` and `proto-node` (`INV-PROTO-01`). |
| `make constants-generate`, `make constants-check` | `internal/tools/constgen` write and verify. |
| `make explorer-catalog-generate`, `make explorer-catalog-check` | `web/evaluation-explorer/src/content/scenario-catalog.generated.ts` generation and verification via `internal/tools/explorercatalog`. |
| `make benchmark-suites-generate`, `make benchmark-suites-check` | `eval/suites/` public refusal benchmark suite generation and verification via `internal/tools/benchmarksuites` from `eval/benchmarks/`. |
| `make lint` | `vulncheck`, `doctrines-validate`, a guard that rejects empty-dir `os.MkdirTemp` and `os.CreateTemp` calls under `cmd`, `internal`, and `test` (`INV-FS-11`), then `golangci-lint run`. |
| `make test`, `make test-unit`, `make test-integration` | Platform tiers. `make test` sequences `test-quality`, `test-platform`, `test-components`, `test-scripts`, `test-process`, `test-scale`, and `test-onboarding-docker`. |
| `make test-engine-llama` | Builds the static `llama.cpp` C++ library (`build-llamacpp`) and runs the cgo engine unit tests (`-tags llamaengine`) in `internal/services/engine/llama` and `internal/cli/cmd/engine` (chat templates, PEG tool-call parsers, `reasoning_budget`, and System One decision scoring). |
| `make console-test`, `make website-test` | Console and website checks. |
| `make fips-build`, `make fips-verify` | Pinned Linux AMD64 FIPS variant. Reference: `docs/reference/fips140-3.md`. |
| `make doctrines-validate` | Doctrine JSON under `protocol/constants/doctrine/`. |
| `make models-check`, `make models-verify-mirrors` | Offline validation (`INV-REL-MOD-01`) and anonymous HTTPS mirror `Content-Length`/LFS SHA-256 verification (`INV-REL-MOD-02`) of `internal/services/inference/model_manifest.json` via `scripts/release_models.py`. |
| `make release-sovereign-bundle` | Deterministic air-gapped sovereign offline bundle (`.tar.gz` + `.sha256`) packing `./ztd`, verified profile GGUFs, `bundle-manifest.json`, and `SHA256SUMS` via `scripts/build-sovereign-bundle.sh`. |
| `make swagger-generate` | Gateway OpenAPI from Swagger annotations. |

The Go tools under `internal/tools/` are catalogued in [Automation Scripts](../architecture/scripts.md#go-tools-directory).

## Procedures

### Find an owner

1. Start with the table in [Owned surfaces](#owned-surfaces). Open the repository-relative path in the corresponding row.
2. If the question is a coding rule, consult [Developer Guidelines](devs.md). If it concerns test execution or fixtures, consult [Testing Guide](tests.md). If it concerns failure triage, consult [Troubleshooting Guide](troubleshooting.md).
3. Confirm CLI flags with `./ztd <command> --help` before documenting (`INV-MAP-02`).

### Identify and assign an agent work boundary

1. When orchestrating multi-agent tasks or CI/CD pipelines, identify the target assignable surface from [Assignable code surfaces and agent boundaries](#assignable-code-surfaces-and-agent-boundaries).
2. Constrain the subagent's role, instructions, and workspace path boundaries strictly to that surface. Subagents MUST be instructed not to inspect or mutate files outside their assigned scope (`INV-MAP-03`).
3. Run the surface's canonical verification command upon subagent completion before accepting deliverables into the coordinating agent's context.

### Confirm the Cobra inventory

1. From repository root:

```bash
./ztd --help
```

2. Compare group list with `rootCmd.AddCommand` in `internal/cli/cmd/main.go` and with [CLI packages](#cli-packages).
3. A new group is a package under `internal/cli/cmd/<group>/` (`INV-CLI-01`). Apply `INV-PKG-01` when directory name collides with an existing import. Do not register `shared`, `gwremote`, or `cmdtest` (`INV-PKG-03`).

### Confirm a runtime mode

1. Gateway HTTP, embedded substrate, and outbound Operator are three distinct owners (`INV-MODE-01`).
2. Embedded claim and pending registration reside in `internal/services/gateway/embedded/`. The HTTP shell resides in `operator_controller.go` (`INV-MODE-02`).
3. Outbound startup resides in `internal/cli/serve/operator.go` into `ZtdoService`. Dependency fields follow the mode table.

### Confirm a generator before editing output

1. Protobuf language outputs use the generator table (`INV-PROTO-01`). Refresh with:

```bash
make proto-generate
```

2. Event and action-type constants:

```bash
make constants-check
```

Write them with `make constants-generate` when registry changes require it.

3. Gateway OpenAPI:

```bash
make swagger-generate
```

4. Hand-editing generated protobuf, constgen, or OpenAPI output is strictly prohibited (`INV-GEN-01`).

## Anti-patterns

- Assigning an agent a monolithic or uncoordinated task spanning overlapping assignable surfaces, or allowing subagents to mutate files outside their assigned boundary (`INV-MAP-03`).
- Pasting a coding, filesystem, dependency-construction, or native-tool essay that already has an ID in [Developer Guidelines](devs.md) (`INV-MAP-01`, `INV-MCP-03`).
- Copying the `RegisterNativeTools` list into this file or another document (`INV-MCP-03`).
- Calling `ZtdoService` the embedded substrate, or moving the embedded document owner out of `internal/services/gateway/embedded/` (`INV-MODE-01`, `INV-MODE-02`).
- Registering `shared`, `gwremote`, or `cmdtest` as a Cobra group (`INV-PKG-03`).
- Moving `ztd test public-loop` into `internal/cli/cmd/public/`, or constructing `public restore` anywhere except `eval.PublicRestoreCmdWithConfig` (`INV-PKG-02`).
- Attributing TypeScript protobuf generation to `protocol/buf.gen.yaml` (`INV-PROTO-01`).
- Maintaining a duplicate flag dump in place of directing readers to `./ztd <command> --help` (`INV-ENV-03`).

## Links out

- [Developer Guidelines](devs.md): coding invariants. CLI group placement is `INV-CLI-01`. Gateway construction is [Gateway governance construction](devs.md#gateway-governance-construction).
- [Testing Guide](tests.md): tiers, fixtures, selection, race, coverage, and CI.
- [Documentation Guide](docs.md): audit, catalog, style, generation, and format standards.
- [Release Process](release_process.md): versioning, release smoke, signing, and publication.
- [Troubleshooting Guide](troubleshooting.md): diagnostics and recovery procedures.
- [Architecture Overview](../architecture/overview.md), [Gateway Architecture](../architecture/gateway.md), [Operator Architecture](../architecture/operator.md), [Governance Architecture](../architecture/governance.md), [Consensus Architecture](../architecture/consensus.md), [Storage Architecture](../architecture/storage.md), [Protocol Architecture](../architecture/protocol.md).
- [AI Agents and the ztd Governance Boundary](../architecture/agents.md): ingress limits.
- [Protocol README](../../protocol/README.md) and [Protocol Specification](../../protocol/docs/spec.md).
- [Getting Started](../guides/getting_started.md): deployment and enrollment.
- [Console Architecture & Development](../architecture/console.md): embedded frontend architecture.
