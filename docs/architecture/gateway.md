---
doc_id: gateway
title: Gateway Architecture
audience: maintainers and coding agents
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - internal/services/gateway/
  - internal/cli/cmd/gw/
  - protocol/proto/ztd/common/v1/
related:
  - network.md
  - operator.md
  - governance.md
  - evals.md
  - public_spectator.md
  - sse.md
  - storage.md
when_to_read: Understanding the Governance Gateway architecture, operational modes, MCP endpoint implementation, governance layers, HTTP routing, and session management.
do_not_use_for:
  - Network topology and PKI hierarchy (see network.md)
  - Operator architecture and cross-gateway enrollment (see operator.md)
  - Storage and persistence details (see storage.md)
---

# Gateway Architecture

## Purpose

Defines the architecture of the ztd Governance Gateway (`ztd gw`). The Gateway is the central Policy Decision Point (PDP) and protocol backbone of the platform. It admits client transactions, enforces Layer 1 (L1) Doctrine, coordinates Layer 2 (L2) Consensus deliberation, manages Layer 3 (L3) Notary human authorization suspensions, manages the public key infrastructure (PKI), coordinates outbound-only pub/sub command channels to Governed Operators (PEPs), and operates an in-process embedded Operator substrate for Gateway-local execution. This document maps architecture to implementation in `internal/services/gateway/` and `internal/cli/cmd/gw/`.

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
  - [Gateway Configuration and Posture (`INV-GW-POST`)](#gateway-configuration-and-posture-inv-gw-post)
  - [Network Surfaces and Route Classification (`INV-GW-NET`)](#network-surfaces-and-route-classification-inv-gw-net)
  - [Governance Pipeline Coordination (`INV-GW-GOV`)](#governance-pipeline-coordination-inv-gw-gov)
  - [MCP Native Tool Registry (`INV-GW-MCP`)](#mcp-native-tool-registry-inv-gw-mcp)
  - [Session Identity and State Tracking (`INV-GW-SESS`)](#session-identity-and-state-tracking-inv-gw-sess)
- [Owned surfaces](#owned-surfaces)
- [Procedures](#procedures)
  - [Gateway Operating Modes](#gateway-operating-modes)
  - [Configuration, Startup, and Launch Profiles](#configuration-startup-and-launch-profiles)
  - [Governance Postures](#governance-postures)
  - [HTTPS Route Classifications](#https-route-classifications)
  - [Same-Origin UI Apps and Console Evaluations Control Plane](#same-origin-ui-apps-and-console-evaluations-control-plane)
  - [Five-Layer Governance Verification Sequence](#five-layer-governance-verification-sequence)
  - [Model Context Protocol (MCP) Endpoint and Native Tools](#model-context-protocol-mcp-endpoint-and-native-tools)
  - [Agent Integration and MCP Stdio Bridge](#agent-integration-and-mcp-stdio-bridge)
  - [Incremental State Tracking and Merkle Roots](#incremental-state-tracking-and-merkle-roots)
  - [Readiness and Health Endpoints](#readiness-and-health-endpoints)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

Ids are stable. Append the next free number within each group; do not renumber.

### Gateway Configuration and Posture (`INV-GW-POST`)

| ID | Rule |
| :--- | :--- |
| INV-GW-POST-01 | The Gateway MUST run in one of four immutable governance postures defined by `constants.Posture` (`internal/constants/posture.go`): `doctrine` (default; L1 enforced, L2/L3 audited), `consensus` (L1/L2 enforced, L3 audited), `ratify` (L1/L3 enforced, L2 audited), or `notary` (L1/L2/L3 enforced). The posture is set once at startup via `--posture`, validated via `constants.ParsePosture`, which wraps `ErrInvalidPosture` for unknown or empty values, and MUST NOT change at runtime. |
| INV-GW-POST-02 | Launch profiles written by `ztd gw start` to `.ztd/pids/operator-launch-profile.json` are versioned and mandatory for `ztd gw restart`. Restart MUST fail closed if the profile is missing, malformed, or of an unknown version. |
| INV-GW-POST-03 | During Gateway daemon startup (`gateway.NewGatewayModeService`), the in-process embedded Operator MUST be registered as pending and its runtime configuration committed immediately after inserting the pending Gateway record, before initializing PKI, enrollment services, or listeners. |

### Network Surfaces and Route Classification (`INV-GW-NET`)

| ID | Rule |
| :--- | :--- |
| INV-GW-NET-01 | The Gateway MUST expose a single HTTPS surface. Its default port is 8443 (`GatewayHTTPSPort`); after configuration validation, startup probes for an available port and can select a higher offset. That listener serves both the public discovery and bootstrap routes (`RouteAuthNone`) and the authenticated application, console, MCP, pub/sub, and governance traffic. The Gateway MUST NOT open a plain HTTP listener. |
| INV-GW-NET-02 | The Gateway route classifier (`internal/services/gateway/gateway_auth.go`) MUST assign every route exactly one of four authentication policies: `RouteAuthNone`, `RouteAuthMTLS`, `RouteAuthWebSession`, or `RouteAuthDual`. Handlers MUST fail closed if route authentication requirements are unmet. |
| INV-GW-NET-03 | Verified app and outbound Operator certificates MUST be restricted to explicit method/route allowlists before controller dispatch, including on dual-auth routes authenticated by mTLS. An unknown route MUST NOT inherit workload access from `RouteAuthMTLS`. The allowlists and route inventory tests are owned by `gateway_auth.go`; see `INV-AUTH-ROUTE-07` in `auth.md`. |

### Governance Pipeline Coordination (`INV-GW-GOV`)

| ID | Rule |
| :--- | :--- |
| INV-GW-GOV-01 | Every transaction submitted via `POST /api/v1/governance/envelopes` or admitted via MCP/A2A MUST traverse the five-layer governance pipeline. The Gateway PDP coordinates L1–L3; the executing Operator PEP (embedded or remote) enforces L4–L5. |
| INV-GW-GOV-02 | The Gateway MUST NOT synthesize missing L2 consensus votes or L3 notary proofs for direct envelope submissions or governed HTTP command dispatch. Transactions lacking required proofs MUST fail closed at L4. |
| INV-GW-GOV-03 | Governed HTTP command dispatch (`POST /api/v1/operators/commands`) MUST report an admitted action whose handler ran and failed identically for embedded and outbound Operators: HTTP 200 with a `GovernedDispatchResult` carrying the handler's typed failure result and the executing Operator's verified final `EventReceipt` (`DispatchService`, `executionFailedReceipt`), while `DispatchResult.RequestEnvelope` MUST retain all attached L2 consensus and L3 notary proofs (`deliberated.Envelope` and `resumed`). Every non-inference success MUST wait for both the terminal result and that verified final receipt in either order; a result without a verified receipt ends in result timeout, never success. When no explicit request deadline is set, `resultDeadline` MUST wait `CommandRequested.timeout_seconds` (or `constants.DefaultCommandExecutionTimeoutSeconds`) plus `DispatchTimeout` (30 s) for `EXECUTE_BASH`, `timeout_seconds` (or `constants.ModelPullDefaultTimeout`) plus `DispatchTimeout` for `OLLAMA_MODEL_PULL` and `LLAMACPP_MODEL_STAGE`, `operatordeploy.DeployDeadline(len(hostnames))` plus `DispatchTimeout` for `OPERATOR_DEPLOY`, `inferencedispatch.RequestDeadline` for `OLLAMA_MODEL_INVENTORY`, `max(DefaultDispatchResultDeadline, RunShellCommandRequest.ExecutionDeadline()+DispatchTimeout)` for `MCP_CALL run_shell_command`, and `DefaultDispatchResultDeadline` (`constants.DefaultEnvelopeExpiry` 5 m + `DispatchTimeout` 30 s = 5m30s) for every other action. `MCP_CALL` and observation actions (`PROVIDER_BOUNDARY_OBSERVATION`, `MODEL_PROVENANCE_OBSERVATION`) publish no separate result envelope; their verified final receipt is the terminal outcome (`MCP_CALL` returns the signed `ResultSummary`). `DispatchService.DispatchObservation` MUST accept only observation actions (`ErrTxEventActionMismatch`), return the verified `COMPLETED` receipt, and fail closed with `ErrEvaluationObservationUnavailable` on any other final status. An L4 rejection MUST return HTTP 403 with `GovernanceRejection` carrying the signed rejection receipt (`INV-GOV-ACT-10`). Every other error MUST return `IngressRefusal{code, error}` (`INV-GOV-ACT-11`) rendering only the typed sentinel: 404 `OPERATOR_SESSION_NOT_FOUND`, 422 witness capability, 503 no delivery, 504 result timeout, or 500 `ErrInternal` (`UNCLASSIFIED`). Any embedded failure before or around the handler MUST fail the dispatch. |
| INV-GW-GOV-04 | Model inference dispatch (`POST /api/v1/inference/dispatch`, `InferenceDispatchController`) MUST report every failure as a typed `InferenceDispatchFailure` body: the public sentinel text plus an `InferenceDispatchFailureCode` from the single sentinel↔code table in `internal/services/inference/dispatch/failure.go`. Caller-supplied `InferenceEscalationContext` (`escalation`) MUST be validated fail closed before dispatch: malformed, mismatched, out-of-range, or unspecified escalation contexts MUST fail with HTTP 400, `ErrInferenceEscalationInvalid`, and `INFERENCE_DISPATCH_FAILURE_CODE_ESCALATION_INVALID`. When dispatch reached the executing Operator and the provider subsequently failed or governance rejected the execution, `InferenceDispatchFailure.receipt` MUST carry the executing Operator's verified signed `FAILED` receipt. A stream that already started NDJSON delivery ends with an `InferenceDispatchStreamFailure` frame that carries the same code. The `dispatch failed` log records the code; the provider response body MUST NOT be logged or returned. A request fault without a dispatch sentinel (method, body size, JSON decode, identity binding) carries `INFERENCE_DISPATCH_FAILURE_CODE_UNSPECIFIED`. |
| INV-GW-GOV-05 | Direct envelope submission (`POST /api/v1/governance/envelopes`, `envelopeErrorCode` in `internal/services/gateway/governance_controller.go`) MUST return the signed receipt as canonical protojson (proto field names) on 200, including the signed FAILED receipt of a failed handler (`governance.ExecutionOutcome`, `INV-GOV-ACT-10`), and map errors by type, never to 500 for a governance sentinel: a malformed request (unreadable body, caller-supplied posture, undecodable envelope) is 400; an L4 rejection is 403 with a `GovernanceRejection` body, or 503 when the verifier cannot run (`RUNTIME_VAULT_LOCKED`, `VERIFIER_MISCONFIGURED`); a refusal before L4 (transport identity binding, `ErrTxOutcomeNotRegistered`, `ErrTxOutcomeNotAllowed`, `ErrTxL3ProofUnmintable`) is 403 without a receipt. Every non-rejection error body is an `IngressRefusal{code, error}` (`INV-GOV-ACT-11`) whose `error` renders the typed sentinel only, never the wrapped chain. Only an unclassified fault is 500. |
| INV-GW-GOV-06 | Receipt signers resolve by the executing Operator's identity. The embedded Operator (`constants.DocIDEmbeddedOperator`) resolves to the Gateway Actuator key. An outbound Operator resolves to the Actuator key bound on its `OperatorDocument` at enrollment (`actuator_public_key`, `actuator_key_id`). A receipt's self-declared `signer_key_id` MUST equal the bound key id and is never a trust source. Otherwise the receipt fails closed with `ErrReceiptSignerNotBound`. Owner: `SignerStoreService.ReceiptSignerKey`. Auditor evidence resolves separately against `OperatorDocument.auditor_public_key` and `auditor_key_id` via `GetOperatorAuditorSigner`; an Auditor key MUST NOT establish receipt trust. |
| INV-GW-GOV-07 | Tribunal intent dispatch (`POST /api/v1/operators/intents`, `TribunalIntentController`) MUST require an app workload identity with a delegated user. `tribunal.Service.Deliberate` MUST run every member call as a governed `INFERENCE` dispatch under that identity through `dispatch.DispatchService` and return each call with its signed receipt or typed `InferenceDispatchFailure`. Transient `FAILED` member receipts MUST retry sequentially under the shared policy, bounded by context deadline and the envelope's `expires_at` minus `DispatchTimeout` (leaving `governance.WithAdmissionReserve` unspent during vote retries; `INV-CON-VOTE-05`). Only an `APPROVED` command MUST be dispatched, as an ordinary governed `MCP_CALL run_shell_command` through `DispatchService.Dispatch` using the exact approved canonical argument JSON so L2/L3 posture gating applies unchanged. Before publish, `DispatchRequest.OnAdmitted` runs contextual admission review (`tribunal.MaxAdmissionReviews` envelopes maximum; see `agents.md`). The shell-authoring Tribunal deliberation MUST NOT supply L2 votes or replace L3 approval. A Gateway-hosted `tribunal` binding seals member signing keys under this host's `.ztd/pki/apps/`; a `tribunal-*` app enrolled elsewhere MUST NOT sign here and L4 MUST fail closed when quorum is unmet. Completed deliberation returns HTTP 200 `TribunalIntentResult` (command outcome is one of `GovernedDispatchResult`, signed `GovernanceRejection`, or `IngressRefusal`); deliberation faults return 500 `IngressRefusal`. Setting Gateway-owned template fields MUST return 400 `ErrTribunalTemplateInvalid`; Tribunal answers are labeled markdown (`internal/services/tribunal/answer.go`, `internal/services/modelanswer`) with no response schema. An unspecified or invalid `tier` MUST return 400 `ErrMissingRequiredField` or `ErrInferenceRoleInvalid`. When `homogeneous` is true, every stage template `role` MUST match `tier`; otherwise each stage template `role` MUST match its persona's `Tier` (`ErrTribunalTierMismatch`, HTTP 400). |
| INV-GW-GOV-08 | The generic document API (`DataController.handleDataDB`, `handleDataSettings`) MUST remain read-only. No HTTP method on that surface MAY call `DocSet`, `DocUpdate`, or `DocDelete`; this includes trust-store and settings records. Application record writes MUST use classified governed actions, and platform authority writes MUST use their owning workflows. `POST /api/v1/data/{collection}/_query` is a read, not a mutation ingress. See `INV-AUTH-ROUTE-06` in `auth.md`. |

### MCP Native Tool Registry (`INV-GW-MCP`)

| ID | Rule |
| :--- | :--- |
| INV-GW-MCP-01 | The Gateway MUST compile a fixed registry of native tools registered explicitly in `RegisterNativeTools` (`internal/services/mcp/native_tool_registry.go`). All tools MUST enforce fail-closed input validation per category (SQL, URL, path, protocol, hostname, cloud metadata). |
| INV-GW-MCP-02 | Native MCP tools MUST implement the `mcp.NativeTool` interface and MUST be registered explicitly during startup via `RegisterNativeTools`. Dynamic registration via package `init()` is prohibited. |

### Session Identity and State Tracking (`INV-GW-SESS`)

| ID | Rule |
| :--- | :--- |
| INV-GW-SESS-01 | Session types MUST be strictly bound: `operator_session_id` (mTLS Operator certificate), `cli_session_id` (mTLS CLI certificate), `web_session_id` (WebAuthn passkey), or `sub` (JWT subject ID). A single request MUST carry exactly one authoritative session identifier. |
| INV-GW-SESS-02 | The Gateway state root service MUST maintain incremental 16-ary Merkle tree commitments (algorithm 2). The Bound State root MUST gate transaction admission; the Observed State root MUST capture telemetry without invalidating in-flight transaction freshness. |
| INV-GW-SESS-03 | Delegated app user attribution MUST remain distinct from authenticated user authority (`INV-AUTH-ID-09`). Governed MCP/A2A and HTTP envelope/command ingresses preserve the delegated user in `requestor_user_id`; app producer, inference, and Tribunal handlers require the delegated user explicitly. An app user SAN MUST NOT authorize owner-only admin actions. |

## Owned surfaces

| Surface | Path | Verify |
| :--- | :--- | :--- |
| Gateway daemon and startup | `internal/cli/cmd/gw/gateway.go`, `internal/services/gateway/` | `ztd gw start --help`, `./ztd gw status` |
| Single posture owner | `internal/constants/posture.go` (`constants.Posture`) | `Posture.Valid()`, `RequiresL2()`, `RequiresL3()`, `Description()`, `HumanApprovalReason()` |
| HTTPS port constants | `internal/constants/ports.go`, `internal/constants/network.go` | `Ports.OperatorHttps = 8443`, `GatewayHTTPSPort = "8443"` |
| Governance coordination (L1–L3) | `internal/services/governance/` | `l1_doctrine.go`, `l2_consensus.go`, `l3_notary.go` |
| Native MCP tool registry | `internal/services/mcp/native_tool_registry.go` | `native_tool_registry_test.go` |
| Route classification and auth | `internal/services/gateway/gateway_http_router.go`, `gateway_auth.go` | Route registry verification in `gateway_auth_test.go` |
| Dispatch service and L2/L3 proof retention | `internal/services/gateway/dispatch_service.go`, `dispatch_approval.go`, `outbound_approval.go` | `./ztd test unit --pkg ./internal/services/gateway --run TestDispatch` |
| Device Link Keys (single-port TLS pinning) | `internal/services/gateway/device_link_key_service.go`, `device_link_key_controller.go` | `./ztd test unit --pkg ./internal/services/gateway --run TestDeviceLinkKey` |
| Public mirror async startup and mTLS feed routes | `internal/services/gateway/public_spectator_runtime.go`, `public_feed_controller.go`, `health_controller.go` | `TestPublicSpectatorRuntime_StartAsyncServes503UntilVerifiedThenSwapsToLive` |
| Same-origin UI apps hosting | `internal/services/gateway/apps_handler.go` | `./ztd test unit --pkg ./internal/services/gateway --run TestAppsHandler` |
| Eval management control plane | `internal/services/gateway/eval_manage_controller.go`, `eval_manage_service.go` | `./ztd test unit --pkg ./internal/services/gateway --run TestEvalManage` |
| Embedded Console frontend | `internal/services/gateway/console/`, `web/console/` | `make console-embed-check` |
| Session management | `internal/services/gateway/operator_session_service.go` | Session tests in `internal/services/gateway/` |
| Incremental Merkle state service | `internal/services/gateway/state_root_service.go` | State root tests in `state_root_service_test.go` |

## Procedures

### Gateway Operating Modes

The Gateway binary operates in two distinct execution modes:

1. **Governance Gateway Mode (`ztd gw start`)**: The central control plane and PDP. It binds the HTTPS router (default port 8443; startup may resolve an available port at a higher offset), initializes the SQLite database (`.ztd/data/ztd.db`), hosts the PKI certificate authority, screens transactions against L1 Doctrine, delegates L2 deliberation for state-changing actions (`application/x-protobuf`) over HTTPS to the bound consensus policy's deliberation endpoint, or to the Gateway-hosted Tribunal for a `tribunal` binding, manages L3 human WebAuthn suspensions, brokers WebSocket pub/sub command channels to remote Operators, and runs an in-process embedded Operator substrate for Gateway-host execution.
2. **Standard Operator Mode (`ztd operator start`)**: When started as an Operator, the same static binary operates as a remote Policy Execution Point (PEP). It opens an outbound-only mTLS WebSocket connection to the Gateway, receives transactions on its assigned command channel, executes independent L4 Warden verification, and enforces L5 Actuator execution. The Gateway does not make inbound connections to remote Operators.

### Configuration, Startup, and Launch Profiles

Gateway HTTP, HTTPS, mirror, and explorer servers send standard-library diagnostics through their injected platform logger, preserving its destination, level filtering, and server attributes. Normal HTTP server closure returns successfully. Mirror response writes classify broken pipes, reset or closed connections, and caller cancellation at debug level; unexpected response failures remain errors. Inference dispatch failures log the typed failure code and available provider-attempt and transaction IDs. The executing inference handler logs a fixed failure category and safe transport error kind, never provider response text or prompt content. The platform log at `.ztd/logs/ztd.log` rotates by size (50 MiB, up to 5 backups); rotation limits and how to read the log are in [Troubleshooting](../devs/troubleshooting.md#gateway-process-diagnosis). When the Gateway-owned evaluation feed and Evaluation Explorer are enabled (`--eval-explorer`, default `true`), `--public-spectator-detail-release-series` (default `2`, `constants.PublicDetailReleaseSeriesDefault`) sets how many newest `vMAJOR.MINOR.x` release series publish full run details while older series retain summaries; see [Public Spectator Architecture](public_spectator.md). `--public-spectator` (default `true`) controls the anonymous public read listener and bucket publishing; `--public-spectator=false` keeps the feed local to the evaluation explorer listener. During Gateway startup (`gateway_service.go`), the public spectator stack launches asynchronously via `PublicSpectatorRuntime.StartAsync` (`internal/services/gateway/public_spectator_runtime.go`): listeners bind and feed configuration/secrets validate synchronously so port conflicts fail immediately, mirror routes serve fail-closed HTTP `503 Service Unavailable` with `Retry-After: 5` while the mirror SQLite store verifies in the background, and verified handlers swap in atomically once verification succeeds (a corrupt store remains fail-closed `503` with `state: "failed"`).

The Gateway initializes its services in strict sequence: after creating the local runtime directory and persisting the pending Gateway record, it immediately registers the embedded Operator substrate as pending and commits its runtime configuration (`UpdateOperatorRuntimeConfig`) before PKI certificate authority creation, remote enrollment handlers, or network listeners are booted. Any number of remote Operators may also be enrolled with any combination of capabilities (`data`, `inference`, `provenance`, `observer`, `web`; `web` is outbound-only and rejected on the embedded Operator with `ErrWebCapabilityOutboundOnly`). Chained audit event retention defaults to 90 days (`storage.DefaultAuditRetentionDays`) and can be configured at startup via `--audit-retention-days` (`>= 1`).

The Gateway is configured via CLI flags or an interactive setup wizard:
- `ztd gw start [--posture <posture>] [--https-port 8443] [--listen-host 127.0.0.1]`: Starts the Gateway. The single HTTPS listener binds loopback by default; specify `--listen-host 0.0.0.0` when remote Operators or external clients connect.
- Port selection (background start): when the requested HTTPS port (default 8443) is held by a live listener, `config.ResolveGatewayPort` (`internal/config/config.go`, called from `internal/cli/serve/gateway.go`) probes incrementally for an available port, skipping auxiliary ports (8081, 8082, 5173, and the managed llama.cpp port), and prints the holder and bound port (`internal/cli/platform/process.go`). On Linux the availability probe keeps `SO_REUSEADDR`, matching the Gateway's own bind, so TIME_WAIT sockets left by a Gateway that just stopped do not count as busy; on BSD/macOS it disables `SO_REUSEADDR` so a wildcard probe still detects a listener on a specific address (`internal/netutil/port_probe_other.go`). The bound HTTPS port is persisted in the launch profile. Every CLI command run without `--endpoint`/`--port` reads it from the launch profile while its Gateway is running (`config.SetLocalGatewayPort` in `internal/cli/config/config.go`). The startup guidance and `gw status` print the Console URL and the Operator `--endpoint <host>:<https-port> --link-key <key>` command on the bound port. `config.LoadGateway` only validates configured ports and never probes the host.
- `ztd gw start` configures the embedded Operator's capabilities (`--capabilities`, defaulting to `data`), optional L1/L4 data-flow policy enforcement (`--policy-guard`, with either `--policy-guard-profile strict|devops` or file-backed `--policy-bundle <path>`, where `--policy-guard-profile` and `--policy-bundle` are mutually exclusive, both fail closed with `ErrPolicyBundleInvalid` if passed without `--policy-guard`, and relative `--policy-bundle` paths are canonicalized at the CLI edge), and optional local inference, provenance, and observer settings (`internal/config/config.go`). Adding `inference` enables one local provider—the built-in in-process **ZTD Engine** (`--inference-engine` with `--inference-llamacpp-model-root`, provider class `ztd-engine`), a supervised loopback `llama-server` router (`--inference-llamacpp-managed` with `--inference-llamacpp-model-root`), an external `llama-server` router (`--inference-llamacpp-endpoint` with `--inference-llamacpp-model-root`), or the external Ollama local provider (`--inference-ollama-endpoint`, else `ZTD_OLLAMA_ENDPOINT`, else `http://127.0.0.1:11434` when no ZTD Engine or llama.cpp flag is passed)—plus any hosted provider classes whose API keys are set in the Gateway environment; see [Operator Architecture](operator.md#capabilities-model-and-enforcement-boundaries), [In-Process Inference Engine Architecture](engine.md), and [Managed llama.cpp runtime](operator.md#managed-llamacpp-runtime) for provider rules, keep-alive constraints, and tuning flags.
- `ztd gw start` against a running Gateway (background start, without `--follow`): compares explicitly set startup flags (`--capabilities`, `--posture`, `--listen-host`, `--https-port`, `--doctrine-dir`, `--policy-guard`, `--policy-guard-profile`, `--policy-bundle`, `--model-storage-root`, `--model-storage-format`, `--inference-*`, `--eval-explorer`, `--public-spectator`, `--public-base-url`, `--cors-origin`, `--passkey-rp-*`, and `--pprof-listen`) with the running launch profile (`internal/cli/cmd/gw/gateway_start_running.go`); a `ZTD_OLLAMA_ENDPOINT` value (exported or from `.env`) counts as requesting `--inference-ollama-endpoint` (resolved to blank when a ZTD Engine or llama.cpp selector is passed). It reuses the Gateway when they match and otherwise lists the differences and fails with `ErrGatewayAlreadyRunning`. Without a launch profile, an explicitly set flag from that list fails with `ErrGatewayAlreadyRunning` wrapping `ErrLaunchProfileMissing`. Stop the Gateway (`ztd gw stop` or `make down`) to change them; `.ztd/` state is kept.
- `ztd gw setup`: Launches an interactive terminal wizard producing a resolved platform configuration.
- `ztd gw start -i`: Launches the interactive setup wizard, then boots the Gateway immediately with the confirmed settings.
- `ztd gw restart`: Reads the persisted launch profile from `.ztd/pids/operator-launch-profile.json` and restarts the process. Fails closed if the profile is missing or invalid.
- `ztd gw stop`: Sends a termination signal to the running Gateway process. On SIGINT or SIGTERM the Gateway waits for in-flight transactions to drain and then stops its services (`internal/cli/serve/gateway.go`).
- `ztd gw status`: Emits Gateway state and PID, the Operator inventory with capabilities, a Consensus row (bound consensus, signer readiness, and posture, from the `/api/v1/health` consensus summary), enrollment counts, and the Console URL.

### Governance Postures

The Gateway enforces one of four postures (`constants.Posture`) selected at startup via `--posture` (default `doctrine`):

| Posture | L1 Doctrine | L2 Consensus (`RequiresL2()`) | L3 Notary (`governance.L3Required`) | L3 Notary (Read-Only or `AuthorizedByDecision`) |
| :--- | :--- | :--- | :--- | :--- |
| **`doctrine`** | Enforced | Audited | Audited | Not Required |
| **`consensus`** | Enforced | Enforced (Bound Members) | Audited | Not Required |
| **`ratify`** | Enforced | Audited | Enforced (Human) | Not Required |
| **`notary`** | Enforced | Enforced (Bound Members) | Enforced (Human) | Not Required |

Selecting a posture does not automatically enroll its supporting identities. Under `consensus` and `notary`, startup logs a warning when no ready L2 binding exists, and L2-gated transactions are rejected until one is bound (`internal/cli/serve/gateway.go`). Bind one with `ztd consensus enroll app` (enrolled `PLATFORM_COMPONENT_KIND_APPLICATION` members, each with `ztd auth enroll app <name> --signing-key`) or `ztd consensus enroll tribunal --model <tag>` (the Gateway-hosted Tribunal panel). The binding names its provider as `application` or `tribunal`, and `ztd consensus status` shows it. Under `consensus` and `notary`, L2 votes gate only the actions the registry classifies as state-changing (`governance.L2Enforced`, see [Consensus Architecture](consensus.md)). Human approval under `ratify` and `notary` requires a WebAuthn passkey assertion (or signed CLI approval for outbound Operators).

### HTTPS Route Classifications

The Gateway serves all traffic on one HTTPS listener (default port 8443). Its TLS handshake requests but does not require a client certificate, so clients without a Gateway certificate can reach the public discovery and bootstrap routes after pinning the Root CA with a Device Link Key or the runtime trust bundle.

#### HTTPS Surface (Default Port 8443)
The HTTPS router (`buildPublicRouter`) serves the public and authenticated platform APIs. The route registry in `gateway_auth.go` classifies routes into four strict policies:

| Auth Policy | Routes Covered | Identity Requirement |
| :--- | :--- | :--- |
| **`RouteAuthNone`** | `/api/v1/health`, `/api/v1/state`, the landing page, PKI discovery (`/.well-known/ztd/pki/*`), binary discovery (`/.well-known/ztd/bin/*`), browser SDK (`/.well-known/ztd/client.js`), PKI device enrollment (`/api/v1/pki/devices/enroll`), bootstrap and logout, enrollment token validation, the approve page prefix, CLI recovery request/status/approve-host/complete, CLI reinstatement (`/api/v1/auth/cli/reinstate`), platform enrollment request/status/complete, the Operator bootstrap WebSocket, `/console/*`, `/apps/*` (same-origin static UI apps), and the passkey console and enrollment prefixes | No identity required; token-scoped or key-possession-scoped where noted in `gateway_auth.go` (API calls from `/console/*` and `/apps/*` require `ztd_web_session_cookie`) |
| **`RouteAuthMTLS`** | Explicit entries include single-port public feed routes (`/api/v1/public-feed/{batches,bootstrap,snapshot,proofs,proofs/batch,proofs/push,proofs/prune,proofs/run-bundle}`), `/api/v1/eval/campaign/runs/` publication state, `/api/v1/eval/operator-leases`, `/api/v1/inference/{provider-observations,model-provenance/attestations}/`, `/api/v1/pki/csr/sign`, `/api/v1/operators/{commands,intents,validate,target,deploy-link-keys,stop}`, `/api/v1/governance/deliberations`, the operator session prefix, observe producer routes (`sse.md`), `/api/v1/gateway/reputation/sign`, CLI approval `pending`, CLI passkey status, CLI recovery `approve-cli`, enrollment token generate, and CLI `rotate`, `renew`, `refresh`, `bind`, `unbind`, `logout`, and `session` | Valid mTLS client certificate |
| **`RouteAuthWebSession`** | `/api/v1/approvals` prefix (except `respond`, which is `RouteAuthDual`, and the CLI `pending` and passkey `cli/status` paths, which are `RouteAuthMTLS`), `/api/v1/users` prefix, `/api/v1/auth/sessions` prefix, the passkey prefix, the observe prefix, and CLI recovery approve from the browser | Valid WebAuthn session cookie |
| **`RouteAuthDual`** | `/api/v1/sse/stream`, `/api/v1/sse/events`, `/api/v1/operators`, `/api/v1/operators/bind`, `/api/v1/operators/unbind`, the `/api/v1/operators/` detail prefix, `/api/v1/eval/manage/` (owner-only eval management catalog, exec, and tasks), the API reference spec (`constants.SwaggerDocPath`), `/api/v1/audit/{events,consensus-votes,summary,verify}`, `/api/v1/approvals/respond`, `/api/v1/auth/platform-enrollments/{pending,enrolled,decision,decisions,revoke,receipts,consensus}`, and `/api/v1/auth/device-link-keys` (first user only) | Either valid mTLS client certificate OR web session cookie |

Paths absent from the registry default to `RouteAuthMTLS`; this default covers, for example, `/api/v1/governance/envelopes`, `/api/v1/inference/dispatch`, and the pub/sub WebSockets. The registry lists the exact routes and prefixes; `gateway_auth.go` is the authority. When a JWKS verifier is configured, `/mcp`, the `/api/v1/a2a/` prefix, and JIT passkey routes are `RouteAuthNone` and the JWT middleware authenticates them; otherwise JIT passkey routes are `RouteAuthMTLS`.

### Same-Origin UI Apps and Console Evaluations Control Plane

- **Same-Origin UI Apps (`/apps/<name>/`)**: `newAppsHandler` (`internal/services/gateway/apps_handler.go`) serves static user- or model-built web apps from `.ztd/ui-apps/<slug>/` on the Gateway's HTTPS origin (`RouteAuthNone` for static assets, `GET`/`HEAD` only). Slugs MUST match `^[a-z0-9][a-z0-9-]{0,63}$`, relative paths are validated segment-by-segment before resolution and read via `os.OpenRoot`-confined `RuntimeFileService.ReadConfinedFile` (10 MiB max per asset, allowlisted extensions only), and responses enforce strict CSP (`default-src 'self'; object-src 'none'; frame-ancestors 'none'`, plus sandboxed SVG CSP), `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Cross-Origin-Resource-Policy: same-origin`, and `Referrer-Policy: no-referrer`. Browser apps can import the public SDK at `/.well-known/ztd/client.js`; every Gateway API call they make still requires an authenticated `ztd_web_session_cookie`.
- **Console Evaluations Control Plane (`/api/v1/eval/manage/*`)**: `EvalManageController` and `EvalManageService` (`internal/services/gateway/eval_manage_service.go`) expose owner-only (`RouteAuthDual`, active-first-user ownership; app and Operator certificates are denied by `mtlsIdentityRouteAllowed`) catalog discovery, synchronous allowlisted `ztd eval` command execution (`Exec`, bounded timeout up to 5 minutes, 16 MiB capped stream buffers), and retained background task management (`Tasks`, up to 100 tasks with 2 MiB capped buffers and coalesced SSE notifications). `EvalManageService.workDir()` resolves to the Gateway's project root (parent of `.ztd/` via `fileSvc.Resolve("")`), never the embedded Operator's isolated execution directory (`paths.EmbeddedOperatorWorkDir`), so `ztd eval` accesses the Gateway host's CLI identity, vault, and frozen evaluation registry without colliding with the Data Operator's working directory.

### Five-Layer Governance Verification Sequence

Every transaction entering `POST /api/v1/governance/envelopes` or arriving via MCP/A2A traverses all five governance layers:

1. **L1 Doctrine & Policy Guard Pre-Screen (Gateway PDP)**: Static regex screening on protobuf string fields annotated with `(ztd.common.v1).forbidden_patterns`, MITRE ATT&CK heuristics on commands, arguments, and file edits, and optional stateful `DataFlowPolicyGuard` (`--policy-guard` with `--policy-guard-profile strict|devops` or `--policy-bundle <path>`). Both governed HTTP dispatch (`DispatchService.buildGovernanceEnvelope`) and Gateway MCP (`mcp.GatewayService` `envelopeDoctrineValidator` in `internal/services/mcp/gateway.go`) pre-screen envelopes with deterministic L1 before invoking L2 consensus deliberation so doomed envelopes skip multi-member LLM voting and fail closed immediately with `ErrTxL1ValidationFailed` and a signed L1 rejection receipt.
2. **L2 Consensus (Gateway Coordination)**: Under `consensus` and `notary` (`posture.RequiresL2()`), for actions the registry classifies as state-changing (`governance.L2Enforced`: state-changing actions per `ActionType.ChangesState`, excluding bootstrap actions and registered read-only targets), the Gateway sends the full `GovernanceEnvelope` (`application/x-protobuf`) to the bound policy's HTTPS deliberation endpoint (`endpoint_url` of `constants.DocIDConsensusBinding` in `constants.CollectionConsensus`, hosted by the primary member) and receives the envelope with its `L2Metadata` votes (`L2Vote` entries), each signed by a member application's ML-DSA-65 key over `<transaction_hash>|<decision>`. When the binding provider is `tribunal`, the Gateway-hosted Tribunal vote producer supplies the votes instead of the HTTPS endpoint (`INV-GW-GOV-07`).
3. **L3 Notary (Gateway Suspension)**: For actions where `governance.L3Required(actionType, posture)` is true (`actionType.IsMutation() && !actionType.AuthorizedByDecision() && posture.RequiresL3()`), transactions lacking human proof are suspended in SQLite (`SuspendedTransactionStore` via `mcp.GatewayService.SuspendGovernanceEnvelope`). The Gateway issues an approval challenge (`GovernedSuspension` on MCP/A2A, or HTTP `202 Accepted` with `status: "l3_required"` on `PLATFORM_ENROLLMENT_DECIDE` and `PLATFORM_ENROLLMENT_REVOKE`). A WebAuthn passkey assertion or an enrolled CLI ML-DSA-65 signature produces the proof and resumes execution via `ResumeWithL3Proof`. Governed HTTP dispatch (`POST /api/v1/operators/commands`) takes the same suspension path but keeps the original request open (`DispatchApprovalCoordinator`) up to `mcp.ApprovalRequestTTL`; see [Governance Architecture](governance.md#layer-3-l3-notary-human-authorization).
4. **L4 Warden (Operator PEP)**: Executes pre-dispatch verification in the target Operator runtime: validates nonce replay against SQLite, verifies TTL expiry, recomputes the canonical transaction hash, checks the state Merkle root, and enforces posture-required L2/L3 proofs.
5. **L5 Actuator (Operator PEP)**: The singular execution boundary. Persists an initial `EXECUTING` receipt, appends to the SQLite commitment ledger, rehydrates scrubbed secrets, mints a short-lived capability, dispatches to the handler, dissolves the capability, and signs the final `COMPLETED` or `FAILED` receipt.

### Model Context Protocol (MCP) Endpoint and Native Tools

The Gateway serves an MCP endpoint at `POST /mcp` supporting JSON-RPC 2.0 methods: `initialize`, `ping`, `tools/list`, `tools/call`, `resources/list`, `resources/read`, `resources/templates/list`, `prompts/list`, `prompts/get`, and `a2a/call`. A2A ingress is opt-in: without `--a2a-downstream-url`, `a2a/call` answers method-not-found (`-32601`), `POST /api/v1/a2a/call` is not mounted, and `/api/v1/health` reports `a2a_ingress: false`. With a downstream MCP server configured, `tools/list` returns the native tools followed by the downstream's tools, and a native tool wins a name collision (the downstream entry is dropped). `POST /mcp` and `POST /api/v1/a2a/call` clear the server write deadline, as the other governed routes do, because a governed call (L2 votes with their transient retries, and the L3 wait) can outlast `WriteTimeout`.

The native tool inventory is `RegisterNativeTools` in `internal/services/mcp/native_tool_registry.go`; documentation does not duplicate the tool list (INV-MCP-03 in [Developer Guidelines](../devs/devs.md)). Tools span database, filesystem, network, process, system, configuration and cloud, and execution and audit domains. Gateway MCP calls take the embedded Operator's session ID from `EmbeddedSessionResolver`. An `MCP_CALL` dispatched to an outbound Operator runs on that Operator's own host after its L4/L5 and is subject to its witness capability gate (`ErrWitnessCommandNotCapable`) (see [Operator Architecture](operator.md#local-state-native-tools-and-git-file-ledger)).

All tools enforce fail-closed input validation: SQL tools reject multi-statement injection; URLs reject private IP ranges (SSRF prevention); filesystem tools reject directory traversal; `run_shell_command` accepts one executable and ordered argv without a shell; `search_file` and `search_directory` search through the host grep service with sensitive-path refusal, read only regular files, and stop a walk at 50,000 entries or 15 seconds with a truncated result; `read_file` shares the same sensitive-path gate.

The `read_field` operation validates the supplied Operator session through the MCP `SessionValidator`, which the Gateway wires to `AuthService.ValidateSession`, before reading the document store. A missing validator or invalid session rejects the read; a session lookup failure returns an internal error.

### Agent Integration and MCP Stdio Bridge

The Gateway provides governed MCP integration for 11 first-class AI coding tools (`claude`, `cline`, `codex`, `cursor`, `devin`, `gemini`, `goose`, `hermes`, `openclaw`, `opencode`, `vscode`) through `ztd mcp agent` (`list`, `show`, `setup`, `run`, `verify`) and universal BYOA SDK integration through `ztd harness`. All MCP tool calls traverse `ztd mcp stdio` over mTLS to `POST /mcp`, and suspended L3 operations await the `approval.completed` event on the Gateway SSE stream. See [AI Agents and the ztd Governance Boundary](agents.md) for per-agent config formats, lockdown tiers, kernel sandboxing (`--sandbox`), and `ztd harness proxy`.

### Incremental State Tracking and Merkle Roots

The Gateway maintains an incremental 16-ary Merkle commitment tree (algorithm 2) over platform state:
- **Bound State**: Covers authoritative documents, bound KV entries, blobs, and token maps. The Bound State root is embedded into `GovernanceEnvelope.StateMerkleRoot` and gates transaction admission.
- **Observed State**: Covers transient telemetry, observer windows, and heartbeat timestamps. Captured in a separate Merkle root chained into the audit ledger without invalidating in-flight transaction freshness.

### Readiness and Health Endpoints

- **Readiness Check (`HTTPS /api/v1/health`, default port 8443)**: Verifies that the platform settings document is readable and the state Merkle root is calculated. Returns `status`, `mode`, `version`, `pid`, `posture`, `governance_ready`, `a2a_ingress`, `state_merkle_root`, `consensus`, and `public_mirror`. `governance_ready` reports pipeline initialization without failing the response. `consensus` is a counts-only summary of the L2 binding (`bound`, `provider`, `vote_kind`, `quorum`, `members`, `usable`, `ready`, and `not_ready`, the closed reason a bound binding is not ready; see [Consensus Architecture](consensus.md)) that never carries member IDs, the pinned model, or an endpoint. `public_mirror` (`models.HealthPublicMirror`, omitted when `--eval-explorer=false`) reports the asynchronous mirror lifecycle `state` (`verifying`, `ready`, or `failed`) and optional `stage`, never paths or secrets. `/api/v1/health` answers `503` until the Gateway service is initialized, platform settings are readable, and the state root is calculated (`handleHealth` in `health_controller.go`).

## Anti-patterns

- **Adding a Plaintext HTTP Listener**: Serving any route, including discovery or bootstrap, over plain HTTP instead of the single HTTPS listener (INV-GW-NET-01).
- **Mutating Governance Posture at Runtime**: Attempting to alter `--posture` without a complete Gateway restart (INV-GW-POST-01).
- **Restarting with an Invalid Launch Profile**: Executing `ztd gw restart` when `.ztd/pids/operator-launch-profile.json` is missing or corrupted (INV-GW-POST-02).
- **Ad-Hoc Endpoint Authentication Checks**: Bypassing the centralized route classification in `gateway_auth.go` (INV-GW-NET-02).
- **Synthesizing Missing L2/L3 Proofs**: Fabricating consensus signatures or notary approvals for direct envelope submissions (INV-GW-GOV-02).
- **Registering Native Tools via Package init()**: Registering tools implicitly instead of through explicit registration in `RegisterNativeTools` (INV-GW-MCP-02).

## Links out

- [Platform Architecture Overview](overview.md): High-level system architecture and node topologies.
- [Operator Architecture](operator.md): Outbound Operator execution boundary, native tool handlers, and local audit storage.
- [Governance Architecture](governance.md): Detailed five-layer interlock sequence, envelope structure, and posture semantics.
- [Network Architecture](network.md): PKI hierarchy, TLS 1.3/mTLS transport, SPIFFE identity, and port topology.
- [Authentication Architecture](auth.md): Authentication models, WebAuthn passkey enrollment, and CLI sessions.
- [Storage Architecture](storage.md): SQLite schema layouts, commitment ledgers, and document stores.
- [SSE Streaming](sse.md): Server-Sent Events architecture for live telemetry and approvals.
- [Public Spectator Architecture](public_spectator.md): Read-only spectator mirror and threat model.
- [AI Agents and Governance Boundary](agents.md): Agent ingress paths, downstream MCP egress, and tool call constraints.
