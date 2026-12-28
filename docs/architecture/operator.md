---
doc_id: operator
title: Operator Architecture
audience: maintainers and coding agents
status: current
version: v1.17.1
last_updated: 2026-12-22
owners:
  - internal/services/ztdo.go
  - internal/services/operatorcapability/
  - internal/cli/cmd/operator/
  - internal/cli/serve/
  - internal/services/operatordeploy/
  - internal/services/governance/
  - internal/services/execution/sandbox/
related:
  - gateway.md
  - governance.md
  - network.md
  - auth.md
  - storage.md
  - agents.md
  - evals.md
  - engine.md
  - model-provenance.md
when_to_read: Understanding the Governed Operator (PEP) architecture, outbound-only mTLS connections, L4 Warden verification, L5 Actuator execution boundary, multi-operator coexistence, and local-first audit persistence.
do_not_use_for:
  - Gateway PDP coordination and client ingress (see gateway.md)
  - Canonical five-layer governance pipeline mechanics (see governance.md)
  - Storage schemas and migration internals (see storage.md)
---

# Operator Architecture

## Purpose

Defines the architecture of the Governed Operator (`ztd operator`). The Operator is the sovereign Policy Execution Point (PEP) for its target host runtime. Started via `ztd operator start`, the Operator establishes an outbound-only mTLS connection to the Governance Gateway (PDP), receives canonical `GovernanceEnvelope` transactions over dedicated session channels, independently evaluates transactions through the Layer 4 (L4) Warden, executes accepted actions through the Layer 5 (L5) Actuator under single-action just-in-time capabilities, and persists authoritative local execution evidence under the Local-First Events Architecture (LFEA). Remote Operators expose no inbound listening ports reachable off-host, and they trust no incoming message without cryptographic verification. The only listener in an Operator's process tree is the optional [managed llama.cpp runtime](#managed-llamacpp-runtime) router, which is bound to loopback, gated by a key, and accepts no command, MCP, or A2A traffic.

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
  - [Connection and Network Boundary (`INV-OP-CONN`)](#connection-and-network-boundary-inv-op-conn)
  - [Capabilities and Witness Constraints (`INV-OP-CAP`)](#capabilities-and-witness-constraints-inv-op-cap)
  - [Coexistence and Fingerprinting (`INV-OP-FPR`)](#coexistence-and-fingerprinting-inv-op-fpr)
  - [Readiness (`INV-OP-READY`)](#readiness-inv-op-ready)
  - [Liveness and Staleness Derivation (`INV-OP-STALE`)](#liveness-and-staleness-derivation-inv-op-stale)
  - [L4 Warden Pre-Dispatch Gate (`INV-OP-WARD`)](#l4-warden-pre-dispatch-gate-inv-op-ward)
  - [L5 Actuator Execution Boundary (`INV-OP-ACT`)](#l5-actuator-execution-boundary-inv-op-act)
  - [Local-First Audit Storage (`INV-OP-STOR`)](#local-first-audit-storage-inv-op-stor)
- [Owned surfaces](#owned-surfaces)
- [Procedures](#procedures)
  - [Operator Types and Operating Modes](#operator-types-and-operating-modes)
  - [Staged Operator Deployment](#staged-operator-deployment-ztd-operator-deploy)
  - [Capabilities Model and Enforcement Boundaries](#capabilities-model-and-enforcement-boundaries)
    - [Managed llama.cpp runtime](#managed-llamacpp-runtime)
    - [Mobile Operators (Android)](#mobile-operators-android)
  - [Multi-Operator Coexistence and Composite Fingerprinting](#multi-operator-coexistence-and-composite-fingerprinting)
  - [Liveness, Heartbeats, and Staleness Derivation](#liveness-heartbeats-and-staleness-derivation)
  - [WebSocket Bootstrap Enrollment and In-Memory Lifecycle](#websocket-bootstrap-enrollment-and-in-memory-lifecycle)
  - [In-Band Certificate Renewal over mTLS Pub/Sub](#in-band-certificate-renewal-over-mtls-pubsub)
  - [Command Dispatch and Receipt Channels](#command-dispatch-and-receipt-channels)
  - [Five-Layer Execution Boundary (L4 Warden & L5 Actuator)](#five-layer-execution-boundary-l4-warden--l5-actuator)
  - [Local State, Native Tools, and Git File Ledger](#local-state-native-tools-and-git-file-ledger)
  - [Kernel Sandbox Confinement](#kernel-sandbox-confinement)
  - [Autochthon Subsystem](#autochthon-subsystem)
  - [Evidence, Scope, and Trust Limitations](#evidence-scope-and-trust-limitations)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

Ids are stable. Append the next free number within each group; do not renumber.

### Connection and Network Boundary (`INV-OP-CONN`)

| ID | Rule |
| :--- | :--- |
| INV-OP-CONN-01 | Outbound Operators MUST establish outbound-only TLS 1.3 mTLS connections to the Gateway and subscribe to session-specific command channels (`cmd:<operator_id>:<operator_session_id>`). Operators MUST NOT open inbound listening ports for management or execution. A managed llama.cpp router (see Managed llama.cpp runtime) is a loopback-only, key-gated inference sidecar and is not a management or execution listener. |
| INV-OP-CONN-02 | The Operator MUST NOT execute commands received over transport without independent cryptographic verification. Delivery from the Gateway does NOT constitute authorization. |

### Capabilities and Witness Constraints (`INV-OP-CAP`)

| ID | Rule |
| :--- | :--- |
| INV-OP-CAP-01 | Operator capabilities (`data`, `inference`, `provenance`, `observer`, `web`) MUST be declared at startup and enforced by membership. Operators without `data` (any combination of `inference`, `provenance`, `observer`, and `web`) MUST reject arbitrary command execution via `ValidateWitnessCommand` and generic governed native MCP tools via `ValidateWitnessNativeTool`, except `event_receipt_list` and `event_receipt_get` over their own Local-First Events Store (and `web_search`/`web_fetch` when holding `web`). Governed web tools (`web_search`, `web_fetch`) MUST require `web`: even `data`-only Operators MUST reject them. The executing Operator enforces these checks at its boundary; the Gateway refuses the same dispatch up front against `GetOperatorCapabilities` with `ErrWitnessCommandNotCapable` (HTTP 422, `INGRESS_REFUSAL_CODE_WITNESS_NOT_CAPABLE`) or `ErrWebCapabilityOutboundOnly` for embedded targets. Only `data` permits governed commands and generic native tools; `inference` and `web` do not. |
| INV-OP-CAP-02 | The Provenance capability MUST require `--model-storage-root` at configuration time and fails closed if missing. The Inference capability MUST run exactly one local model provider, which hosted providers join under `INV-OP-CAP-05` but do not replace. Setting `--inference-engine` selects the built-in in-process ZTD Engine (`ztd-engine`, `constants.InferenceProviderZTDEngine`), while `--inference-llamacpp-endpoint` or `--inference-llamacpp-managed` selects `llamacpp` (`constants.InferenceProviderLlamaCpp`); all three require `--inference-llamacpp-model-root`. `--inference-llamacpp-managed` requires the `inference` capability (`ErrInferenceLlamaCppManagedRequiresInference`); `--inference-engine` requires the `inference` capability (`ErrInferenceEngineRequiresInference`) and a native `-tags llamaengine` binary (`ErrInferenceEngineNotBuilt`). Combining any two local provider selectors fails with `ErrInferenceProviderConflict`. `--inference-llamacpp-server-bin` and `--inference-llamacpp-port` require `--inference-llamacpp-managed`; llama.cpp tuning flags require `--inference-llamacpp-managed` or `--inference-engine` (`--inference-engine` accepts `--inference-llamacpp-parallel <= 1`). Without a ZTD Engine or llama.cpp selector, the Inference capability MUST resolve its Ollama provider endpoint from `--inference-ollama-endpoint`, else `ZTD_OLLAMA_ENDPOINT`, else `http://127.0.0.1:11434`. `ZTD_OLLAMA_ENDPOINT` does not apply when ZTD Engine or llama.cpp is selected. Both `ztd-engine` and `llamacpp` accept keep-alive `-1` or `0`. |
| INV-OP-CAP-03 | Operator capabilities MUST default to `data` when unspecified. Outbound Operators MAY be configured with any valid capability combination (`data`, `inference`, `provenance`, `observer`, `web`), and any number of Operators across a Gateway MAY hold any combination of capabilities simultaneously. The Gateway embedded Operator MUST NOT carry `web` (`ErrWebCapabilityOutboundOnly`). Capability membership MUST be validated during enrollment (`RegisterOperator`) and runtime-config updates (`SetOperatorRuntimeConfig`). |
| INV-OP-CAP-04 | An Operator runtime lock (`operator.lock`) MUST prevent two processes from sharing one working directory (`--working-dir`). Startup MUST fail closed with `constants.ExitConfigError` if the lock cannot be acquired. Each runtime MUST map to a unique anchor (actuator key and local root); duplicate actuator key registrations from distinct runtimes MUST be rejected with `constants.ErrOperatorActuatorKeyInUse`, identifying both conflicting Operator IDs. |
| INV-OP-CAP-05 | Hosted provider classes are `gemini`, `anthropic`, `openai`, `baseten`, `nebius`, `openrouter`, `mistral`, and `meta` (`constants.HostedInferenceProviders`); local classes are `ollama`, `llamacpp`, and `ztd-engine` (`constants.LocalInferenceProviders`). A local class serves weights the deployment holds; a hosted class sends the request to the vendor's API, the weights stay with the vendor, and the vendor is outside the deployment's trust and data-custody boundary. An Inference Operator with the `inference` capability serves each hosted class whose API key is set in its process environment or `.env` when it starts: `gemini` (`GEMINI_API_KEY`), `anthropic` (`ANTHROPIC_API_KEY`), `openai` (`OPENAI_API_KEY`), `baseten` (`BASETEN_API_KEY`), `nebius` (`NEBIUS_API_KEY`), `openrouter` (`OPENROUTER_API_KEY`), `mistral` (`MISTRAL_API_KEY`), and `meta` (`MUSE_API_KEY`); with none set it serves only its local provider. Discovered classes are listed in that canonical order. An Operator without the `inference` capability ignores these keys. An empty key leaves its class unserved. A key that is whitespace-only, or that contains CR or LF, fails startup with `ErrInferenceHostedProviderKeyInvalid`; the error names the variable, never its value. Discovery makes no network call and only records which classes the Operator can serve. An outbound Operator reports its discovered classes in `OperatorRuntimeConfig.inference_hosted_providers` on every enrollment, and the owner's enrollment approval binds those classes to that Operator. The Gateway rejects hosted classes on an Operator without the `inference` capability, and rejects unknown classes or classes out of canonical order. The embedded Operator rediscovers its classes from the Gateway process environment on each `ztd gw start`. `NewHostedBackend` (`internal/services/inference/hosted_backend.go`) constructs raw HTTP clients via `newHostedProviderHTTP` (no vendor SDKs, redirects refused, no client-side retries): `GeminiBackend` (`gemini_backend.go`, fixed origin `https://generativelanguage.googleapis.com`, key in `x-goog-api-key` via `constants.HeaderGoogAPIKey`), `AnthropicBackend` (`anthropic_backend.go`, fixed origin `https://api.anthropic.com`, key in `x-api-key` via `constants.HeaderAnthropicAPIKey` and pinned `anthropic-version: 2026-10-21` via `constants.HeaderAnthropicVersion`), and `OpenAIBackend` (`openai_backend.go`, fixed origin `https://api.openai.com`, key in `Authorization: Bearer` via `constants.HeaderAuthorization`). `OpenAIBackend` also serves `meta` through the Meta Muse Responses API (`NewMetaBackend`, fixed origin `https://api.meta.ai`), and `HostedChatBackend` (`hosted_chat_completions.go`, key in `Authorization: Bearer`) serves `baseten` (`https://inference.baseten.co`), `nebius` (`https://api.tokenfactory.nebius.com`), `openrouter` (`https://openrouter.ai`), and `mistral` (`https://api.mistral.ai`). Origins come from `constants.HostedInferenceProviderOrigin` and are never configuration. The Gemini, Anthropic, and OpenAI clients fail closed with `ErrInferenceCapabilityUnsupported` on `ContextLimit` overrides and on sampling parameters the provider cannot apply (`Temperature`, `TopP`, `TopK`, and `Seed` on Anthropic; `Seed`, `StopSequences`, and `TopK` on OpenAI, plus provider-rejected `Temperature` or `TopP`). The Operator document advertises `inference_hosted_providers`, and `ztd gw status` shows a `hosted-providers` row under each Inference Operator that serves one or more hosted classes. The Gateway routes an `InferenceRequested` with a non-empty `provider_class` only to an Inference Operator whose runtime config lists that class: with none it fails with `ErrInferenceOperatorNotFound`, and a targeted session lacking the class fails with `ErrInferenceOperatorNotCapable`. An Operator given a class it does not serve, or an unknown class, fails with `ErrInferenceHostedNotAllowed`. A decision request carrying a provider class fails with `ErrInferenceDecisionUnsupported`. Hosted identity and provenance rules are in [Model Provenance](model-provenance.md#hosted-provider-provenance). |

| INV-OP-CAP-06 | The `web` capability (`OperatorCapabilityWeb`) is restricted to outbound Operators (`ErrWebCapabilityOutboundOnly`) and owns the read-only `web_search` (Tavily) and `web_fetch` (Firecrawl) native MCP tools (`internal/services/webegress/`). API keys (`api_key_tavily`, `api_key_firecrawl`) MUST be decrypted strictly from the Operator's sealed runtime keystore (sealed via `ztd vault set-secret`); environment variables and `.env` files MUST NOT be read at runtime, and a locked or missing credential fails closed. Every outbound query and URL MUST pass L1 doctrine screening (`validateWebToolCall`), public-URL SSRF validation (`ValidatePublicURL`), the active egress scrubber (`ErrWebEgressBlocked`), and a hard per-run budget cap (`--web-budget`, default 20, `ErrWebEgressBudgetExceeded`) before dispatch. Evaluation runs MAY bind a digest-verified frozen `web-replay.v1` fixture (`--web-replay-file`) that makes no live network calls and fails closed with `ErrWebReplayMiss` on uncached requests. Returned payloads carry `provider`, `query` or `url`, `retrieved_at`, `http_status`, `content_length`, and `content_sha256` computed over the scrubbed returned content stamped into the signed L5 `EventReceipt`. |
| INV-OP-CAP-07 | `OperatorRuntimeConfig.execution_profile` (`OperatorExecutionProfile`) bounds the data execution surface of an Operator: `HOST` (default when unspecified) allows full host-level actions permitted by declared capabilities, while `WORKSPACE_ONLY` MUST admit only workspace-confined file/audit actions and inference and MUST fail closed with `ErrOperatorWorkspaceOnlyActionDenied` (HTTP 422 on Gateway dispatch and L5 rejection at the Operator boundary) on `EXECUTE_BASH`, `OPERATOR_DEPLOY`, `PORT_CHECK`, `run_shell_command`, and host-admin native tools. Under `WORKSPACE_ONLY`, every file action and native file tool MUST resolve paths through `security.ConfinePathToWorkspace` against the configured workspace root, rejecting traversal, symlink escapes, and protected `.ztd` runtime paths with `ErrOperatorWorkspacePathEscaped`. On `PlatformAndroid` (`GOOS=android`), startup MUST fail closed unless an explicit non-empty `DeviceID` is supplied for fingerprinting (`ErrMobileDeviceIDRequired`) and an Android Keystore-backed `keyring.Keyring` is injected (`ErrAndroidKeyringRequired`). |

### Coexistence and Fingerprinting (`INV-OP-FPR`)

| ID | Rule |
| :--- | :--- |
| INV-OP-FPR-01 | Multiple Operators on a single host MUST be disambiguated by a composite SHA-256 `system_fingerprint` combining immutable host properties with `local_dir`, `account`, and the platform-default Operator HTTP port. Capabilities MUST NOT contribute to the fingerprint: they are owner-approved attributes of one runtime, and changing them re-enrolls the same Operator. |
| INV-OP-FPR-02 | Issuing an Operator whose `system_fingerprint` or Actuator key matches an existing non-terminated remote Operator under the same owner MUST supersede that document: the replacement is persisted first, then each prior non-terminated document for the owner and fingerprint or Actuator key is terminated and its session deactivated (`supersedeOperatorLeases` in `internal/services/pubsub/platform_enrollment_handlers.go`). A successful issuance leaves the replacement as the only non-terminated lease for that owner and identity. The same match exempts the prior lease from Actuator key claims, so a re-enrollment that adds or drops a capability replaces its prior lease. The persist-first order never leaves zero leases; a failure between the steps MAY leave a redundant lease, the issuance returns an error without credentials, and a retried issuance (which mints a new `operator_id`) supersedes it. The guarantee covers sequential issuance: the handler takes no lock across its persist and terminate steps. |

### Readiness (`INV-OP-READY`)

| ID | Rule |
| :--- | :--- |
| INV-OP-READY-01 | An enrolled remote Operator MUST be stored `offline`. The Gateway moves it to `active` only when the Operator's own authenticated pub/sub connection has its `cmd:<operator_id>:<operator_session_id>` subscription registered on the broker (`DocumentStoreService.OperatorCommandSubscribed`), and announces that single transition as `ztd.v1.operator.status.updated.active`. `active` therefore means ready to receive commands: a dispatch made after the event finds a subscriber. A stopped, terminated, or already active Operator is not changed by subscribing, and a connection whose certificate session differs from the channel's session cannot announce it. |
| INV-OP-READY-02 | After a disconnect or Gateway restart the stored status stays `active` until the Operator re-subscribes or reads as `stale`; a command dispatched in that window fails with 503 (`dispatch: command delivered to no operator subscribers`) and MUST NOT be retried by tests or by the Gateway. |

### Liveness and Staleness Derivation (`INV-OP-STALE`)

| ID | Rule |
| :--- | :--- |
| INV-OP-STALE-01 | Staleness MUST be derived on document read (`deriveOperatorStaleness`) and MUST NOT be persisted to storage. An active remote Operator silent for longer than twice its declared heartbeat interval (minimum 60s, maximum 10m) reads as `status: stale`. |
| INV-OP-STALE-02 | Heartbeats MUST update `last_heartbeat_at` as observed-tier telemetry without altering the bound state root. A heartbeat restores `stale` to `active`; it MUST NOT revive `stopped` or `terminated` Operators. The embedded Operator is exempt from staleness derivation. |

### L4 Warden Pre-Dispatch Gate (`INV-OP-WARD`)

| ID | Rule |
| :--- | :--- |
| INV-OP-WARD-01 | L4 Warden MUST lock nonces in memory (`trackInFlight`) and durably reserve them in SQLite (`ReplayStore`) prior to payload validation. Validation failures release that reservation, except an explicit human L3 denial (`ErrTxL3Denied`): its nonce stays spent so the denied transaction cannot later execute. |
| INV-OP-WARD-02 | L4 Warden MUST verify protocol version 2, recompute the canonical transaction hash (`GenerateMessageID`), verify hash equality against both `envelope.TransactionHash` and `envelope.Id`, validate state Merkle root, verify target execution identity (`ExecutesFor`), and enforce posture-required L2 consensus and L3 notary proofs. |

### L5 Actuator Execution Boundary (`INV-OP-ACT`)

| ID | Rule |
| :--- | :--- |
| INV-OP-ACT-01 | L5 Actuator MUST persist an initial `EXECUTING` receipt to local SQLite audit storage before invoking any execution handler. Signing or persistence failure MUST abort execution fail closed. |
| INV-OP-ACT-02 | When SQL audit is enabled, L5 Actuator MUST append a signed `CommitmentAttestation` to the SQLite commitment ledger in the same transaction as the `EXECUTING` receipt. |
| INV-OP-ACT-03 | L5 Actuator MUST mint a single-action capability bound to the transaction hash, action type, target resource, operator ID, and session before execution, and MUST dissolve the capability immediately upon handler return. |
| INV-OP-ACT-04 | L5 Actuator MUST finalize the receipt with status `COMPLETED` or `FAILED`, capture the local state root after execution, sign the receipt, and attach a signed `ReceiptPersistenceAttestation`. |
| INV-OP-ACT-05 | A transaction rejected by L4 verification MUST be recorded as a signed `FAILED` rejection receipt with `failure_code` `RECEIPT_FAILURE_CODE_GOVERNANCE_REJECTED` and a signed `rejection_code` naming the failed check. Verifiers MUST attribute the rejection from `rejection_code`, not `result_summary` (`INV-GOV-ACT-09`). |
| INV-OP-ACT-06 | The outbound Operator MUST load its Actuator key and export `pki/Actuator_pub.json` at startup, fatal on failure, and MUST present its Actuator public key in the bootstrap enrollment request (`PlatformOperatorCSRPayload.actuator_public_key`). The Gateway binds that key to the Operator document at enrollment. A presented key that differs from an already-bound non-empty key MUST be refused with `ErrOperatorActuatorKeyChanged`. Rotation is re-enrollment, which mints a new `operator_id` and a new binding. Malformed keys (non-hex, not `pqcrypto.PublicKeySize` / 1952 bytes) MUST be refused with `ErrOperatorActuatorKeyInvalid`. The enrolled key and the receipt-signing key MUST come from one store open: `StartOperator` opens the keystore and canonical database once, before enrollment, and `ZtdoService` MUST receive that database and never open its own. |
| INV-OP-ACT-07 | The runtime MUST export its Auditor public key to `pki/Auditor_pub.json` and present its Auditor identity during enrollment. The Gateway binds the public key and matching key ID on the Operator document, separately from the Actuator identity. Local reports and KSI signature checks MUST resolve Auditor and Actuator keys from explicit trust inputs rooted in the local keystore; they MUST NOT decode an evidence key ID as its own trust anchor. A local report MUST verify receipt and final-persistence signatures plus the signed commitment-stage transaction/hash linkage. Unknown signers fail verification. Both private keys remain in the same host keystore; this detects evidence/SQLite tampering within that boundary and does not protect against host-root or keystore compromise. |

### Local-First Audit Storage (`INV-OP-STOR`)

| ID | Rule |
| :--- | :--- |
| INV-OP-STOR-01 | Under LFEA, the Operator's local SQLite database (`.ztd/data/ztd.db`) and Git file ledger (`.ztd/data/ledger/`) are the authoritative execution records. Gateway receipt mirrors are best-effort projections. |
| INV-OP-STOR-02 | Operator private keys, CSRs, requester tokens, and issued certificates MUST be held in memory only during remote runtime execution; they MUST NOT be written to plaintext files in `.ztd/`. |
| INV-OP-STOR-03 | An outbound Operator's runtime tree is `--working-dir/.ztd/`, or the launch directory's `.ztd/` when the flag is omitted. `operator start` MUST refuse a runtime tree that holds a Gateway root CA (`GatewayRuntimeMarker`, `pki/root/root_ca.crt`), so an Operator never opens a Gateway's Local-First Events Store or vault. |
| INV-OP-STOR-04 | An Operator's runtime tree (`.ztd/`) MUST NOT reside inside the model storage root (`--model-storage-root`). `operator start` MUST refuse startup with `ErrOperatorModelStoreRuntime` if the resolved runtime tree is inside or equal to the model storage root, preserving the model store as a pure read-only witness and weight cache. |

## Owned surfaces

| Claim | Path | Verify |
| :--- | :--- | :--- |
| Operator CLI commands and process lifecycle | `internal/cli/cmd/operator/`, `internal/cli/serve/` | `make build && ./ztd operator --help` |
| Operator service implementation | `internal/services/ztdo.go` (`services.ZtdoService`) | `internal/services/ztdo_test.go`, `internal/services/ztdo_integration_test.go` |
| L4 Warden pre-dispatch pipeline | `internal/services/governance/l4_warden.go` | `internal/services/governance/l4_warden_test.go` |
| L5 Actuator execution boundary | `internal/services/governance/l5_actuator.go` | `internal/services/governance/l5_actuator_test.go` |
| Hosted inference provider clients | `internal/services/inference/hosted_backend.go`, `provider_http.go`, `hosted_response.go`, `gemini_backend.go`, `anthropic_backend.go`, `anthropic_messages.go`, `anthropic_stream.go`, `openai_backend.go`, `openai_responses.go`, `openai_stream.go`, `hosted_chat_completions.go` | `./ztd test unit --pkg ./internal/services/inference` |
| In-process native `llama.cpp` inference provider | `internal/services/inference/engine_backend.go`, `engine_loader_llama.go`, `engine_loader_stub.go` | `./ztd test unit --pkg ./internal/services/inference` |
| Governed web egress capability | `internal/services/webegress/` | `./ztd test unit --pkg ./internal/services/webegress` |
| Operator staging and deployment (`operator deploy`, `OPERATOR_DEPLOY`) | `internal/services/operatordeploy/`, `internal/services/pubsub/operator_deploy_service.go`, `internal/cli/cmd/operator/operator_deploy.go` | `internal/cli/cmd/operator/operator_deploy_events_test.go`, `internal/services/pubsub/operator_deploy_service_test.go` |
| Capability set and witness validation | `internal/constants/operator_capabilities.go`, `internal/services/operatorcapability/` | `internal/constants/operator_capabilities_test.go` |
| Operator fingerprint calculation | `internal/cli/serve/operator.go` | `operatorFingerprintOptions` unit tests |
| Certificate renewal service | `internal/cli/serve/operator_cert_renewal.go` | Integration tests in `internal/cli/serve/` |
| Git-backed file ledger | `internal/services/storage/ledger.go` | `internal/services/storage/ledger_test.go` |
| OS kernel sandbox and workspace snapshots | `internal/services/execution/sandbox/`, `internal/services/execution/execution.go`, `cmd/ztd/main.go` (`__ztd-sandbox-exec`) | `./ztd test unit --pkg ./internal/services/execution/sandbox`, `./ztd test unit --pkg ./internal/services/execution` |
| Autochthon autonomous service | `internal/services/autochthon/` | `internal/services/autochthon/autochthon_test.go` |
| Embeddable mobile Operator bridge (`WORKSPACE_ONLY` + `KeyringBridge`) | `mobile/ztdmobile/`, `internal/services/operatorcapability/execution_profile.go`, `internal/services/keystore/keystore_android.go` | `./ztd test unit --pkg ./mobile/ztdmobile`, `./ztd test integration --pkg ./mobile/ztdmobile` |
| Android native Operator host app | `mobile/android/`, `scripts/build-android-aar.sh`, `scripts/build-android-llamacpp.sh` | `make mobile-android-aar`, `make mobile-android-llamacpp` |

## Procedures

### Operator Types and Operating Modes

The platform supports two distinct Operator deployments:

1. **Remote Governed Operator (`operator_type: remote`)**: An outbound Operator process started via `ztd operator start`. It enrolls with the Gateway over WebSocket, runs with dedicated local state in `.ztd/`, maintains an in-memory mTLS identity, and executes tasks on target servers, virtual machines, or developer workstations.
2. **Embedded Operator (`operator_type: embedded`)**: An in-process substrate running inside the Gateway daemon (`ztd gw start`). Its capability set is configurable and defaults to `data`; pass `--capabilities data,inference` to enable embedded inference. It is the default Data Operator and is eligible for inference dispatch when configured with `inference` (an untargeted dispatch or campaign selection prefers an active embedded Inference Operator over other eligible Operators, `operatorcapability.PreferEmbedded`). It shares the Gateway's local runtime tree and executes tasks targeting the Gateway host itself from its disposable working directory `.ztd/operators/embedded-operator`, never the ztd project root. Every Operator heartbeat reports its configured execution directory (`WorkDir`) as `pwd`, not the host process cwd, so Data Operator binding sees where commands actually run.

Local deployment stop discovers Operator processes by executable name, startup arguments (`operator start`), owner, and working directory. The deployed executable must be named `ztd` (`ztd.exe` on Windows) so discovery can identify it. The recorded `operator.pid` file is deployment metadata only: stop never reads it as a signal target, and stop removes it after a stopped Operator exits. If discovery fails, stop returns an error and leaves the recorded PID untouched.

Signal atomicity is platform-specific:
- **Linux**: discovery opens a pidfd for each candidate before it inspects identity. TERM and KILL are sent through that pidfd, which refers to the process that was identified, so a PID reused after discovery cannot receive the signal.
- **Windows**: discovery opens a process handle for each candidate, and termination goes through that handle.
- **Darwin**: no pidfd exists. Discovery opens a kqueue exit watch before it verifies the executable and process start time, but the signal is a `kill(2)` by PID preceded by a non-blocking exit check. The kqueue watch cannot make that check-then-signal sequence atomic, so a PID reused between the check and the signal could receive the signal. This is a platform limitation.

### Staged Operator Deployment (`ztd operator deploy`)

`ztd operator deploy` stages Operator binaries and isolated runtimes on each target, either on this system (`--local`) or over SSH (`--hosts`). The binary is installed once per host and hard-linked into each Operator's directory under `--dest-dir`. With `--local` alone, the directories default to `.ztd/operators/op-NNNNN`, numbered by `--count` and `--start-index`. `--parallel` bounds concurrent staging and defaults to its maximum, 2048 (`operatordeploy.MaxParallel`). Staging runs on the shared bounded pool `fanout.Run` (`internal/pkg/fanout`). A repeated deployment replaces only the Operators it names. Capability flags and capability-specific settings use the same flags as `operator start`, and `--background` starts the staged Operators, which requires `--endpoint` or `--operator-endpoint`. Each started Operator's pending enrollment request is awaited for `constants.OperatorDeployEnrollTimeout` (30 seconds), and a missing timeout fails closed (`operatordeploy.AwaitStaged`).

Enrollment is not approved by default: each staged Operator waits for the owner's approval. `--approve` requires `--background` (each started Operator authenticates the Gateway via a minted Device Link Key). After every Operator is staged, the CLI approves the cohort as the authenticated owner in waves that keep a bounded number of Operators between approval and an established command subscription (`operatordeploy.ApprovalWindow`), refilled as Operators come online, and verifies that each Operator reached its command subscription.

The same staging runs as the governed `OPERATOR_DEPLOY` action (`ActionTypeOperatorDeploy`, `protocol/constants/status.json`), and the native `operator_deploy` tool (`constants.MCPToolOperatorDeploy`) reaches it through the governed path. Its lifecycle events are `ztd.v1.operator.deploy.requested`, `ztd.v1.operator.deploy.completed`, and `ztd.v1.operator.deploy.failed`. The executing Operator's command router passes the request to `OperatorDeployService.HandleDeployRequest` (`internal/services/pubsub/operator_deploy_service.go`), which validates the hostnames with `operatordeploy.ValidateHostnames`, stages and starts Operators in the background (with `--accept-unrecoverable`, because governed deploy launches detached workers without a terminal), and neither approves nor waits for enrollment. The service bounds its whole run by `operatordeploy.DeployDeadline(len(hostnames))`, which is `constants.OperatorDeployHostTimeout` (2 minutes) per host. The service takes its deploy settings from the runtime's own config (endpoint, reported HTTP/HTTPS ports, trust bundle) and the `data` capability, and fails closed without the runtime file service. When any target host is remote and the runtime's own endpoint is loopback or wildcard, it resolves a non-loopback Gateway endpoint from `PublicBaseURL` or `network.GetExternalInterfaceIP()` and fails closed with `ErrOperatorEndpointInvalid` if none exists or if the Gateway is listening only on loopback. `DefaultRemoteDeployClientFactory` resolves SSH targets through `~/.ssh/config` (merging matching blocks in file order and defaulting `User` to the current OS user). The Gateway waits for the result for `DeployDeadline(len(hostnames))` plus its dispatch margin (`resultDeadline` in `internal/services/gateway/dispatch_service.go`).

A governed localhost hostname (`local`, `localhost`, or `127.0.0.1`) stages under the executing runtime's `.ztd/operators/<deployment ID>`, using the directory from `operatordeploy.LocalOperatorsDir`, never the home directory. A remote host stages in the SSH user's home directory. Each host receives its own `operatordeploy.HostLaunch` aligned with its position in the host list; a misaligned or missing launch fails with `ErrOperatorDeployFailed` before any host is reached. Test-only local stand-ins are injected through `operatordeploy.LocalTargets`.

The `internal/services/operatordeploy/` package holds the staging, start, and watch logic that the CLI and the governed action share. `internal/cli/cmd/operator/operator_deploy.go` keeps flag validation and the approval step. Operator-facing usage is in [Connect an Operator to the Gateway](../guides/connect_operator_to_gateway.md).

### Capabilities Model and Enforcement Boundaries

Each Operator process declares its functional roles through startup flags. If `--capabilities` is omitted, the capability set defaults to `data`. Outbound Operators can be configured with any valid combination of capabilities (`data`, `inference`, `provenance`, `observer`, `web`), and any number of Operators across a Gateway can hold any combination of capabilities simultaneously. The `web` capability is outbound-only (`INV-OP-CAP-06`) and is rejected on the Gateway's embedded Operator (`ErrWebCapabilityOutboundOnly`).

Capability and runtime rules enforced by the Gateway:
- **Multi-Operator Capabilities**: Multiple Operators can hold `data`, `inference`, `provenance`, `observer`, `web`, or any mixture of them simultaneously. Explicit session or Operator ID targeting selects the requested capable Operator directly; untargeted selection prefers an active embedded Operator with the capability and otherwise resolves the single active capable Operator or reports ambiguity. The `observer` and `provenance` witnesses are the exception: the Gateway resolves them per local inference attempt from the executing inference Operator session. An Operator that holds `inference` and the witness capability witnesses its own attempts, so several such hosts run campaigns concurrently. Otherwise the witness is the single dedicated Operator (capability without `inference`), embedded first (`INV-PROV-TOPO-02`, `INV-EVAL-WIT-01`).
- **Runtime Lock & Anchor Uniqueness**: Operator startup acquires an exclusive runtime lock (`operator.lock`) in its working directory (`--working-dir`) to prevent multiple processes from running in the same directory. Each Operator runtime must map to a single cryptographic anchor; if an enrollment presents an actuator key matching another non-terminated Operator owned by a different principal, the Gateway rejects it with `constants.ErrOperatorActuatorKeyInUse`, identifying both conflicting Operator IDs and directing operators to use separate working directories or combine capabilities.
- **Command Shell**: A governed command line runs directly when it has no shell syntax. A line that needs shell processing runs in the platform shell. On Linux and macOS that is bash, or sh when bash is missing. On Windows it is PowerShell: `pwsh` when installed, otherwise Windows PowerShell 5.1 from `%SystemRoot%`. A Windows command whose first word is not an executable on `PATH`, such as a cmdlet or alias, also runs in PowerShell. A Windows Operator never falls back to bash, because `bash.exe` on a Windows `PATH` is usually the WSL launcher. It runs bash only when a request names it in the argv form. With no PowerShell found, the command fails with `ErrShellRequired`. PowerShell receives the script as `-EncodedCommand`, writes UTF-8, and exits with the failing native command's exit code.
- **WSL Gateway Discovery**: A Windows Operator started without `--endpoint` dials `localhost` over IPv4. When nothing answers there, it asks the default WSL distribution for its IPv4 addresses (`wsl.exe -e hostname -I`), because Windows forwards WSL `localhost` over IPv6 only. It uses the first address that accepts a connection on the Gateway HTTP port and logs the choice. An explicit `--endpoint` is never replaced. The Gateway must listen beyond loopback (`--listen-host 0.0.0.0`).

```bash
# Data Operator (default: general command and tool execution)
./ztd operator start --endpoint gateway.example --capabilities data

# Inference Operator (built-in ZTD Engine; in-process, no external daemon)
./ztd operator start --endpoint gateway.example --capabilities inference,provenance,observer \
  --inference-engine \
  --inference-llamacpp-model-root /srv/models \
  --model-storage-root /srv/models \
  --model-storage-format llamacpp \
  --inference-keep-alive -1

# Inference Operator (optional managed llama-server router; see --help for its flags)
./ztd operator start --endpoint gateway.example --capabilities inference \
  --inference-llamacpp-managed \
  --inference-llamacpp-model-root /srv/models \
  --inference-keep-alive 0

# Inference Operator (optional external llama-server backend)
./ztd operator start --endpoint gateway.example --capabilities inference \
  --inference-llamacpp-endpoint http://127.0.0.1:8080 \
  --inference-llamacpp-model-root /srv/models \
  --inference-keep-alive 0

# Inference Operator (optional external Ollama local provider)
./ztd operator start --endpoint gateway.example --capabilities inference \
  --inference-ollama-endpoint http://127.0.0.1:11434 \
  --inference-keep-alive -1

# Provenance Operator (storage-side model weight attestation witness; GGUF directory)
./ztd operator start --endpoint gateway.example --capabilities provenance \
  --model-storage-root /srv/models \
  --model-storage-format llamacpp \
  --provenance-operator-id prov-witness-01

# Observer Operator (host hardware telemetry sampling witness)
./ztd operator start --endpoint gateway.example --capabilities observer \
  --provider-boundary-observer-id obs-telemetry-01

# Web Operator (governed web_search / web_fetch with keystore-sealed API keys or frozen replay fixture)
./ztd vault set-secret api_key_tavily --working-dir ~/.ztd-web
./ztd vault set-secret api_key_firecrawl --working-dir ~/.ztd-web
./ztd operator start --endpoint gateway.example --link-key "$LINK_KEY" \
  --working-dir ~/.ztd-web --capabilities data,web --web-budget 20

# Multi-capability Operator (combined execution, ZTD Engine inference, and witness)
./ztd operator start --endpoint gateway.example --capabilities data,inference,provenance,observer \
  --inference-engine \
  --inference-llamacpp-model-root /srv/models \
  --model-storage-root /srv/models \
  --model-storage-format llamacpp \
  --inference-keep-alive -1 \
  --provenance-operator-id prov-witness-01
```

An Inference Operator runs one local provider and may add hosted providers beside it (`INV-OP-CAP-05`). The local provider (ZTD Engine, llama.cpp, or Ollama) is the primary deployment: its weights sit on a host the deployment controls, a Provenance Operator can hash them, and requests never leave the deployment's network. A hosted provider is an optional, separate trust boundary: the Operator sends prompts and context to the vendor's API, the vendor controls the weights, retention, and availability, and no weight provenance is possible ([Hosted Provider Provenance](model-provenance.md#hosted-provider-provenance)). The [Local Models Guide](../guides/local_models.md#verify-the-deployment-is-local-only) shows how to confirm that no hosted class is enabled. Each hosted class whose key is set when the Operator starts adds its client beside the local provider: `GeminiBackend` for `gemini`, `AnthropicBackend` for `anthropic`, `OpenAIBackend` for `openai` and `meta`, and `HostedChatBackend` for `baseten`, `nebius`, `openrouter`, and `mistral`, without replacing ZTD Engine, llama.cpp, or Ollama. Hosted providers read their keys from the process environment or `.env` (the variable for each class is listed in `INV-OP-CAP-05`). Each key is read once at startup and held only by its client. Each client uses raw HTTP (`newHostedProviderHTTP` in `internal/services/inference/provider_http.go`, with no vendor SDKs) and sends credentials only in request headers, never in URL query strings: `GeminiBackend` sends `x-goog-api-key`, `AnthropicBackend` sends `x-api-key` (with `anthropic-version: 2026-10-21`), and `OpenAIBackend` sends `Authorization: Bearer`. Under ZTD Engine or llama.cpp, `--inference-keep-alive` accepts `-1` or `0` only, and `ZTD_OLLAMA_ENDPOINT` is not read as the provider endpoint. Inference and governed model maintenance run on whichever provider the Operator selected. Under Ollama, `eval models pull` dispatches the typed `OLLAMA_MODEL_PULL` and `OLLAMA_MODEL_COPY` actions, served in process by `OllamaMaintenanceService`, and they fail closed with `ErrInferenceProviderOllamaRequired` under ZTD Engine or llama.cpp. Under a managed llama.cpp runtime or the built-in in-process engine (`--inference-engine`), it dispatches `LLAMACPP_MODEL_STAGE` instead, which stages pinned GGUF files (see [Managed llama.cpp runtime](#managed-llamacpp-runtime) and [In-Process Inference Engine Architecture](engine.md#in-process-operator-provider---inference-engine)). A pull or stage request carries its own timeout, which bounds the whole download through the handler context; the Gateway and the CLI wait that long plus their round-trip margins. A failed pull or stage publishes its typed result, and L5 signs a `FAILED` receipt. Every failed maintenance action carries an `error_type` set by `modelMaintenanceErrorType` in `internal/services/pubsub/ollama_maintenance_service.go`: the inference attempt failure class (for example `backend_unavailable`, `backend_timeout`, or `model_not_found`) when the cause is a classified inference failure, otherwise the logging error kind (for example `provider`, `timeout`, or `other`), with the class read first so `canceled` always means the class. On the dispatching side in `internal/services/evaluation/ollama_service.go`, every FAILED maintenance result matches `ErrEvaluationDispatchFailed` and `ErrActionExecutionFailed`, and an `error_type` naming an inference failure class also matches that class's sentinel through `AttemptFailureClass.Err()` (for example `ErrInferenceBackendUnavailable` or `ErrInferenceModelNotFound`), so callers use `errors.Is` instead of reading the Operator's error text. A logging error kind restores no inference sentinel.

Each hosted client rejects an origin other than its fixed API origin before sending credentials, refuses HTTP redirects (`httpclient.WithoutRedirects`), and performs no client-side retries. Retries of a transient failure are made by the calling runtime, never by the client: each retry arrives as a new attempt with the next `retry_count`, which the Operator classifies with `models.ClassifyRetry` as `INFERENCE_RETRY_CLASSIFICATION_INFRASTRUCTURE_PRE_RESULT` and signs in its own receipt. It rejects missing or whitespace-only keys and CR or LF anywhere in a key, including at its ends. The Gemini, Anthropic, and OpenAI clients fail closed with `ErrInferenceCapabilityUnsupported` on `ContextLimit` overrides and on unsupported sampling parameters (Anthropic rejects `Temperature`, `TopP`, `TopK`, and `Seed`; OpenAI rejects `Seed`, `StopSequences`, and `TopK` and maps provider-rejected `Temperature` or `TopP`; Gemini forwards `Temperature`, `TopP`, `TopK`, `Seed`, and up to 5 `StopSequences`). `GeminiBackend` streams `models/{model}:streamGenerateContent?alt=sse` and reports `inputTokenLimit` as `ContextWindow`. `AnthropicBackend` streams `POST /v1/messages`, defaults omitted `max_tokens` to the model's `max_tokens` from `GET /v1/models/{id}`, reports `max_input_tokens` as `ContextWindow`, requests adaptive thinking with `display: "omitted"`, fails closed on readable thinking text (`ErrInferenceProviderResponseInvalid`), and maps `thinking` and `redacted_thinking` blocks to and from `InferenceProviderReasoning`. `OpenAIBackend` streams `POST /v1/responses` with `store: false` and `include: ["reasoning.encrypted_content"]`, leaves `ContextWindow` unset (zero, as `/v1/models` exposes none), requires strictly increasing `sequence_number`, fails closed on any readable `summary` or `content` in a reasoning item (`ErrInferenceProviderResponseInvalid`), and maps encrypted reasoning items to and from `InferenceProviderReasoning`. Provider error messages, block reasons, and error text from progress delivery or provenance persistence are excluded from logs because they can expose execution content or runtime paths; failure logs carry attempt IDs and numeric codes or error kinds. A stream with contradictory finish events or token counts that overflow the signed result's total fails with `ErrInferenceProviderResponseInvalid`. OpenAI also rejects a reported `total_tokens` that differs from `input_tokens + output_tokens`; an omitted total is computed from those counts. Gemini rejects `cachedContentTokenCount` above `promptTokenCount`, which includes cached input. These checks run inside the provider client before returning a result to L5 for signing. Response formats are strict on those three clients (Anthropic `output_config.format`, OpenAI `text.format` with `strict: true`, Gemini `responseJsonSchema`), and every caller-supplied response schema uses the portable subset that `models.ValidatePortableResponseSchema` checks (`internal/models/inference_response_schema.go`). The checker rejects duplicate schema keys, non-string descriptions, and duplicate or type-inconsistent enum values. No platform answer path sets a response format; model answers are labeled markdown read by `internal/services/modelanswer` (`INV-TYPE-07`). Anthropic tools are sent with `strict: true`. OpenAI function tools are sent with `strict: false`, because OpenAI strict mode requires every property in `required` while native tool schemas declare optional arguments; tool-call arguments are validated against the typed tool contract at the governance boundary, as for every provider.

Hosted SSE framing, bounded raw-response capture, attempt-store recording, pinned served-model checks, and attestation assembly live in `internal/services/inference/hosted_response.go`. Capture retains the response tail after a decoding failure and records a digest and size only for HTTP 200 responses. Provider error bodies are excluded from attempt records. Clients perform no internal retries. A hosted attempt that the provider asks to retry later fails with `ErrInferenceBackendTransient` when the provider returns HTTP 429, 500, 502, 503, or 529, Anthropic `rate_limit_error`, `api_error`, or `overloaded_error`, or OpenAI `rate_limit_exceeded` or `server_error` (never `insufficient_quota`). Its signed `FAILED` receipt carries `RECEIPT_FAILURE_CODE_BACKEND_TRANSIENT`, the Gateway inference dispatch failure body carries `INFERENCE_DISPATCH_FAILURE_CODE_BACKEND_TRANSIENT`, and the attempt record's failure class is `backend_transient`. Authentication, permission, billing, and unreachable failures stay `ErrInferenceBackendUnavailable`. The campaign executor retries an agent turn or Interrogator call as a new provider attempt ([Evaluations](evals.md), `INV-EVAL-CAMP-63`). The hosted clients (`GeminiBackend`, `AnthropicBackend`, `OpenAIBackend`, `HostedChatBackend`) report timing measured by the Inference Operator at its egress boundary through the shared `newHostedTiming` helper in `hosted_response.go`; a hosted provider reports no internal timing. `time_to_first_token_ns` is the span from sending the request to the arrival of the first response part. `generation_duration_ns` and `total_duration_ns` both span from sending the request to the arrival of the last response byte (`providerResponseCapture.finalArrival`), including prompt processing and network transfer. The span starts at the request, not the first visible part, so reasoning the provider never streams stays inside the measured span. Hosted results carry no `load_duration_ns` or `prompt_eval_duration_ns`, and any reported timing has the source `INFERENCE_TIMING_SOURCE_PROVIDER`.

The conversation and response contracts include `InferenceProviderReasoning`, containing the issuing provider class and one canonical JSON item. The request handler accepts it only in an assistant turn addressed to the same hosted class, with a 256 KiB per-item bound and the existing 4 MiB request bound. This part is reserved for provider state without readable reasoning text; provider mappings must reject readable content before admitting an item. Scrubbing preserves the opaque item byte for byte, streaming preserves its position among text and tool calls, and the signed result digest covers it. Gemini continues to carry its thought signature on `InferenceToolCall.provider_signature`. Live and held eval continuation behavior is described in [Hosted Provider Models](evals.md#hosted-provider-models).

The llama.cpp backend sends the requested temperature explicitly, including zero, and serializes router model-load transitions (`loadSlot`) so concurrent generations wait for an in-flight load rather than issuing competing `POST /models/load` requests. A frozen GGUF digest is checked before and after both generation and System One decisions; its file-hash cache compares file ID, size, modification time, and filesystem change time, and caches only settled identities. Each completed, non-cached file hash is logged at Info as `Model file hashed` with `size_bytes` and `elapsed`, never with the path or model tag (`INV-STOR-LOG-01`), and `ListProviderModelInventory` logs one `Provider model inventory listed` line with `models`, `skipped`, and `elapsed`. A router model that does not resolve under the model root is counted as skipped and logged by error kind only, and the cache is in memory, so a restart re-hashes every file on the first inventory. These checks describe local files under the configured model root, not the provider's in-memory weights. Router inventory must contain an explicit model array with unique IDs and recognized statuses; missing or unknown state fails with `ErrInferenceProviderResponseInvalid` rather than proving models are absent. Provider error bodies are excluded from generation failure logs because they can echo prompt material. llama-server reports no reasoning-token usage, so the backend requests `timings_per_token` and measures `thinking_tokens` from the stream (`llamaCppThinkingCount`): tokens counted by the running `predicted_n` belong to the output streamed since the previous count, and are thinking tokens when that output was only `reasoning_content`. A generation without reasoning measures zero. Thinking tokens are unset when reasoning arrived without per-token counts or after the last count, or when usage is unreported. A running count that decreases, or a thinking count above `completion_tokens`, fails with `ErrInferenceProviderResponseInvalid`.

Witness constraints:
- Processes carrying only `provenance` or `observer` capabilities are witnesses. They reject arbitrary command dispatch via `ValidateWitnessCommand` and native MCP tools other than the event-receipt reads via `ValidateWitnessNativeTool`.
- Adding `data` permits governed command execution in the same process.
- Streamed inference progress is scrubbed at the source before publication. Text is released only at newline cuts that keep one non-blank line of lookahead, so a value a scrubber can match is complete before release. A PEM block is held from its BEGIN marker until its END line completes. Nothing is released on a timer or by size, so a stream that never emits a newline is held until its terminal event. The terminal `output_hash` is a SHA-256 over the deterministic protobuf encoding of the response parts and finish reason (`ComputeInferenceOutputHash`), and the terminal parts are exactly the concatenation of the released segments.

A generation's output is bounded by the context window the provider loaded the model with. Before each generation the backend loads the model and reads that window from the provider: Ollama receives a load-only `/api/chat` request (no messages, `done_reason` `load`) and reports the runner's `context_length` in `/api/ps`; llama-server loads through `POST /models/load` and reports `n_ctx` in `/props`. A model already resident with the requested `context_limit` is not reloaded and reports a zero load duration, so the attempt classifies `WARM`. An omitted or zero `max_tokens` runs until the model stops or fills that window, and a stated `max_tokens` larger than the window is the window. A provider that reports no window fails the generation with `ErrInferenceContextWindowUnavailable` before any prompt is sent. A model the provider lists but cannot load, such as a model file its runtime cannot read, fails with `ErrInferenceModelLoadFailed` (attempt class `model_load_failed`, `RECEIPT_FAILURE_CODE_MODEL_LOAD_FAILED`) before any prompt is sent: Ollama refuses the load-only request, or the llama-server router reports the model `unloaded` after `POST /models/load` because its worker exited. The window is recorded on the result as `InferenceResult.context_window`. A prompt larger than the window fails with `ErrInferenceContextOverflow` (attempt class `context_overflow`). It is never shortened to fit. Ollama chat requests send `truncate: false`. Without it, Ollama drops the oldest messages until the prompt fits and still answers. With it, Ollama refuses the prompt with HTTP 400, and the backend classifies that refusal as an overflow. A prompt that exactly fills the window fails the same way.

A second, separate stop ends a generation whose output degenerates into a loop. The backend watches the last 16 KiB of decoded text and thinking, in arrival order (`constants.InferenceRepetitionWindowBytes`). It re-examines that tail after every 256 bytes of new output (`InferenceRepetitionCheckIntervalBytes`), and stops once the output ends in either one span repeated back to back at least four times (`InferenceRepetitionMinRepeats`) over at least 4 KiB (`InferenceRepetitionMinSpanBytes`), or a short-period token loop (period at most 32 bytes, `InferenceRepetitionShortMaxPeriodBytes`) repeated back to back at least 64 times (`InferenceRepetitionShortMinRepeats`) over at least 384 bytes (`InferenceRepetitionShortMinSpanBytes`). On a stop it cancels the provider request, releases the scrubbed stream's held tail, and returns the output received so far with finish reason `repetition` (`constants.InferenceFinishReasonRepetition`). The raw bytes that arrived stay bound to the provider attempt. The provider reports no usage for the stopped generation, so the result is `usage_reported: false`. This stop bounds a loop, not output length: a generation that never repeats runs until it stops or fills its loaded window. How evaluation grades a stopped turn is `INV-EVAL-CAMP-53` in the [evaluation architecture](evals.md).

Bootstrap sends the active startup settings in `OperatorRuntimeConfig`, persisted on `OperatorDocument.runtime_config`. Along with endpoint, storage root, platform, and heartbeat settings, this contract records the inference keep-alive duration, the llama.cpp endpoint and model root when that provider is selected, the hosted provider classes the Operator serves (`inference_hosted_providers`), the provenance model storage format, and stable provenance and provider-boundary observer pseudonyms. `operator list` JSON, `operator show`, `gw status`, and the TUI operator details report these reported runtime settings. See the [generated Operator API reference](../../protocol/docs/reference/api/ztd/operator/v1/index.md#ztd-operator-v1-OperatorRuntimeConfig) for the canonical wire fields.

Decision inference is an opt-in Inference capability. Outbound Operators advertise explicit decision models (`--decision-model`); `--decision-only` excludes them from ordinary campaign chat selection. Hosted Jev remains disabled by default (`--allow-hosted-decision`). See [Decision Model Votes](consensus.md#decision-model-votes-opt-in) for backend configuration, vault credentials, and qualification limits.

#### Managed llama.cpp runtime

With `--inference-llamacpp-managed`, the Operator supervises a `llama-server` router as a child process (`LlamaCppServer`, `internal/services/inference/llamacpp_server.go`). The flags are `--inference-llamacpp-model-root`, `--inference-llamacpp-port` (default 11480), and `--inference-llamacpp-server-bin` (default `llama-server` on `PATH`). Run `./ztd operator start --help` for the full flag inventory. The same flags work for the Gateway's embedded Operator through `ztd gw start`.

Tuning flags `--inference-llamacpp-ctx-size`, `--inference-llamacpp-gpu-layers`, `--inference-llamacpp-parallel`, `--inference-llamacpp-device`, and `--inference-llamacpp-models-max` apply to `--inference-llamacpp-managed` (and, with `--inference-llamacpp-parallel <= 1`, to `--inference-engine`; see [In-Process Inference Engine Architecture](engine.md#in-process-operator-provider---inference-engine)). The Operator validates them as typed config (`LlamaCppTuning`) at load and passes them to the router only as `llama-server` argv, never as environment. The router forwards that argv to every model worker it spawns, so the tuning applies to each loaded model, except `--inference-llamacpp-models-max`, which the router consumes itself (`--models-max`) and never passes to a worker. `--inference-llamacpp-models-max` caps the number of models the router keeps loaded; models loaded side by side share the device, and `--fit` can shrink a later-loaded model's context window toward 4096, so `1` gives each model the whole device. A value of `0` or unset keeps the `llama-server` default of 4; a negative value is refused. An unset flag keeps the `llama-server` default, and the set values are reported in the Operator runtime config as `inference_llamacpp_tuning`.

- **Listener scope**: The router listens on `127.0.0.1` only, on the configured port. Each lifetime uses a fresh API key, and the Operator proves the router's identity before it sends any request. The router accepts no command, MCP, or A2A traffic, and nothing is reachable off-host. The Operator still opens no listener of its own and still connects to the Gateway outbound-only.
- **Environment**: The router inherits only `PATH` and, on Windows, `SYSTEMROOT` from the Operator; no secret, endpoint, test, or host `LLAMA_*` variable reaches it. The Operator pins `LLAMA_CACHE` and the temporary directory (`TMP` and `TEMP` on Windows, `TMPDIR` elsewhere) to private `cache/` and `tmp/` directories inside the router's scratch directory under the runtime `tmp/` (`llamaCppServerChildEnv`). They are recreated before every spawn and removed by `Close`. llama.cpp reads `LLAMA_CACHE` before `HF_HOME`, `XDG_CACHE_HOME`, `HOME`, `USERPROFILE`, and `LOCALAPPDATA`, so the router never derives its cache from the user profile and never lists models from a host Hugging Face cache. A router that cannot resolve or create such a directory is logged with `exit_cause` `environment` (`constants.LlamaCppExitEnvironment`). Model workers inherit the router's whole environment.
- **Model workers**: The router starts one model worker `llama-server` per loaded model, on a free loopback port, without a key, because upstream strips the key. ztd dials only the router, never a worker port, so worker ports are not on the governed path. Receipts cover only output from the verified router. A local process that finds a worker port can use a loaded model without the key.
- **Crash containment**: On Windows, a Job Object takes the whole process tree (router and workers) down if the Operator crashes. On Linux, a parent-death signal kills the router only, so model workers may outlive a crashed Operator and keep holding memory or VRAM. macOS has no parent-death signal, so the same exposure applies there. A clean stop (`Close`) reaps the whole tree on every OS.
- **Readiness**: Requests fail closed with `ErrInferenceBackendUnavailable` until the router is ready. A crashed router restarts with backoff (1 s, doubling to 1 min) on the same port and key. When the router dies, there is a short gap before the supervisor observes the exit. During that gap, a connection to a foreign server that took the port is possible only if that server also accepts the key.
- **System One**: The llama.cpp System One decision path sends no key, so under a managed router it fails closed with `ErrInferenceBackendUnavailable`.
- **Model staging**: `LLAMACPP_MODEL_STAGE` is handled by `LlamaCppMaintenanceService` (`internal/services/pubsub/llamacpp_maintenance_service.go`) as a governed L5 action. The request must pin a 40-hex commit SHA, and each file must carry its SHA-256 and size (`llamacpp.ValidateStageRequest`, checked at L4 decode and again in the handler). The Operator fetches `https://huggingface.co/<repo>/resolve/<revision>/<path>` with no credential headers and follows https redirects only, to any host, up to `constants.ModelStageMaxRedirects` (5), because the pinned digests carry the integrity. Each file streams into a hidden `.ztd-staging-<random>/` directory under the model root and is hashed while written. When every file verifies, the directory must resolve to exactly the pinned files and is renamed atomically to `<model_id>/`. A failed stage removes the staging directory, so the model root is unchanged. A model id that already holds exactly the pinned files is a no-op success, and any other content fails with `ErrModelStageTargetExists`. After promotion, the service checks the provider's model list. Under `--inference-engine`, models in the model root are discovered immediately with no restart (`router_restarted: false`). Under `--inference-llamacpp-managed`, if the router does not list the model, `LlamaCppServer.Restart` closes the dial gate, drains in-flight connections, and starts a new router, and the result reports `router_restarted`. Without `--inference-llamacpp-managed` or `--inference-engine`, every stage fails closed with `ErrModelStageManagedRuntimeRequired`.

#### Mobile Operators (Android)

Mobile devices embed the outbound Operator runtime (`services.ZtdoService`) in-process through the `gomobile`-compatible bridge in `mobile/ztdmobile/` (packaged as `ztdmobile.aar` into the native Kotlin and Jetpack Compose host app under `mobile/android/`). A mobile Operator always declares `OperatorExecutionProfile = WORKSPACE_ONLY` (`INV-OP-CAP-07`), separates `.ztd/` runtime state (`RuntimeBaseDir`) from the governed workspace (`WorkDir`) and GGUF model root (`INV-OP-STOR-04`), and seals its 32-byte master encryption key via an injected hardware-backed `AndroidKeyStore` `KeyringBridge` (`INV-STOR-ENC-01`). For on-device inference, the mobile Operator runs ztd's native `llamacpp` Inference Operator (`LlamaCppServer` and `LlamaCppBackend`): because Android 10+ W^X permits executing native ELF binaries only from `applicationInfo.nativeLibraryDir`, `make mobile-android-llamacpp` cross-compiles `llama-server` and its companion shared libraries into `mobile/android/app/src/main/jniLibs/<ABI>/libllama_server.so`, and `LlamaCppServer` supervises it on key-gated loopback `127.0.0.1` with `LD_LIBRARY_PATH` pinned to `filepath.Dir(bin)` (an external loopback endpoint is also supported). Build, enrollment, and qualification procedures live in [Mobile Operator Guide](../guides/mobile_operator.md).

### Multi-Operator Coexistence and Composite Fingerprinting

Multiple Operator instances can execute concurrently on a single host. Operators are disambiguated by three factors:
1. `local_dir`: The runtime working directory containing sovereign `.ztd/` state.
2. `account`: The operating system user running the process.
3. `port`: The platform-default Operator HTTP port included in the fingerprint.

Capabilities are not part of this identity. One working directory holds one Operator runtime (runtime lock and Actuator key), so restarting it with `--capabilities` added or removed re-enrolls the same Operator rather than creating a second one.

The canonical `system_fingerprint` is a SHA-256 hash combining immutable host attributes (`os`, `arch`, `cpu_count`, `machine_id`, `hostname`) with `local_dir`, `account`, and the platform-default Operator HTTP port. Re-enrolling an existing fingerprint or Actuator key persists the replacement Operator document first, then terminates each prior non-terminated document for that identity and deactivates its session. A failure between those steps leaves a redundant lease, and a retried enrollment supersedes it.

### Liveness, Heartbeats, and Staleness Derivation

- **Heartbeat Transmission**: Outbound Operators publish heartbeat frames every 30 seconds (configurable via `--heartbeat-interval 0-300`) to the Gateway pub/sub broker. Heartbeats are observed-tier telemetry that do not alter the Bound State Merkle root.
- **Requested Heartbeats**: Governed heartbeat requests dispatch through the `HEARTBEAT` action handler. Heartbeat result events are telemetry and are rejected on the command dispatch path.
- **Heartbeat Decoding**: The Gateway decodes binary heartbeat payloads first, using `protojson` for `intent_data` when payload bytes are absent. A nonempty result `operator_id` must match the envelope `operator_id`; a conflicting result is rejected before telemetry is stored.
- **Staleness Window**: Twice the declared interval (`constants.OperatorHeartbeatStaleMultiplier`), with a floor of 60 seconds and a ceiling of 10 minutes.
- **On-Read Derivation**: Staleness is computed dynamically during `DocGet`, `DocList`, or `DocQuery` calls via `deriveOperatorStaleness`. Silent Operators return `status: stale` without modifying persisted database rows.
- **Recovery**: Receiving a fresh heartbeat immediately restores derived status to `active`. Heartbeats cannot revive `stopped` or `terminated` Operators.

### WebSocket Bootstrap Enrollment and In-Memory Lifecycle

Startup order in `StartOperator`:
1. Opens the keystore and the canonical database (`ztd.db`) once, before enrollment.
2. Reads the Actuator and Auditor keys from that database's secret manager and derives their hex ML-DSA-65 public keys.
3. Enrolls, presenting both public identities in the bootstrap request.
4. Starts `ZtdoService` with the same open database. The service never opens a second one, and `ZtdoService.Stop` closes it.

`ztd operator start` executes a zero-disk credential enrollment:
1. Generates an Operator ML-DSA-65 key pair, its certificate signing request (CSR), and a requester token in process memory. Enrollment issues no CLI certificate or CLISession: an enrolled Operator holds no owner identity.
2. Connects to the Gateway bootstrap WebSocket at `wss://<host>:<https-port>/ws/operator/bootstrap` (default HTTPS port 8443). The TLS 1.3 handshake pins the Gateway Root CA from the required `--link-key` Device Link Key; `--trust-bundle` optionally supplies the CA to verify against. A missing key fails with `ErrDeviceLinkKeyRequired`, a reused key with `ErrDeviceLinkKeyConsumed`, and a key minted by another Gateway with `ErrDeviceLinkKeyCAMismatch`.
3. Sends a `request` frame with the Operator CSR, Actuator and Auditor public keys, token hash, system fingerprint, and runtime configuration.
4. On the Gateway's `created` frame, sends a `complete` frame carrying the Operator key's signature over the completion transcript (request ID, token hash, instance ID, Operator and Auditor key fingerprints) as proof of possession.
5. Awaits owner approval. Upon approval, the Gateway sends a `decision` frame, issues the Operator X.509 certificate, and replies with a `bundle` frame containing the certificate, SPIFFE identity, CA roots, and L2 consensus signer public keys.
6. The Operator validates the bundle and holds certificates in memory. No private keys or certificates are written to disk.

### Session Validation and L2 Trust Reconciliation

Before each command-channel subscription, including every reconnect, the Operator validates its certificate-bound session over the Gateway's mTLS HTTPS endpoint. The response carries the Gateway's current consensus trust snapshot. The Operator replaces its in-memory L2 trust only when the binding version advances; out-of-order older snapshots are ignored. The Operator repeats validation every 30 seconds while connected, and stops execution if a periodic validation or trust replacement fails. This bounds stale trust after a consensus unbind or rebind to the refresh interval plus request time; the Gateway does not push trust changes to an already-connected Operator.

### In-Band Certificate Renewal over mTLS Pub/Sub

Operator leaf certificates are valid for `OperatorLeafCertTTL` (default 7 days). The Gateway caps it at `constants.MaxWorkloadLeafCertTTL` (7 days): config validation (`ValidateOperatorLeafCertTTL`) fails Gateway startup with `ErrConfigLeafCertTTLInvalid` for any value that is not positive or exceeds the cap. See [auth.md](auth.md#mutual-tls-and-spiffe-identity-binding) and [network.md](network.md) (`INV-NET-PKI-03`). Two-thirds through the validity period, a scheduled timer in `OperatorCertRenewer` (`internal/cli/serve/operator_cert_renewal.go`), computed from the leaf's `NotBefore` and `NotAfter`, initiates in-band renewal:
1. Subscribes to `renewal:<operator_id>:<operator_session_id>` over the existing mTLS WebSocket connection.
2. Generates a new ML-DSA-65 key and CSR in memory and publishes a `request` frame.
3. The Gateway validates connection identity, verifies the active session, issues a renewed leaf certificate, and updates L2 signer trust.
4. The Operator swaps the in-memory certificate for future handshakes without interrupting established connections or writing to disk. The renewal response's L2 trust snapshot replaces held trust at the same or a newer binding version; once trust is bound, a missing, unversioned, or older snapshot fails the renewal and leaves held trust intact.

A failed attempt retries with backoff (starting at 1 second, doubling, capped at 1 minute) until it succeeds, the Gateway refuses the renewal (final for that identity), or the leaf expires. After a refusal or expiry, the Operator stops renewing and re-enrolls. The renewed leaf is signed with the Gateway's `OperatorLeafCertTTL`, so it has the same lifetime as the enrolled leaf.

### Command Dispatch and Receipt Channels

Communication between the Gateway and Operators uses dedicated, isolated WebSocket pub/sub channels:
- **Command Ingress**: `cmd:<operator_id>:<operator_session_id>`: Receives canonical `GovernanceEnvelope` transactions dispatched from the Gateway.
- **Receipt Egress**: `receipts:<operator_id>:<operator_session_id>`: Publishes signed `EventReceipt` objects back to the Gateway.
- **Heartbeat Channel**: Publishes periodic telemetry frames containing process metrics and timestamp proofs.

The native `sys_info` tool also reports host OS details. On Unix-like systems it reads the distribution name from `/etc/os-release` and kernel, uptime, and load averages from the host interfaces where available. On Windows it reads the product name and build from the registry (correcting Windows 10 labels for build 22000 and later), reports kernel version and uptime, and returns `unknown` for load average because Windows does not expose that metric through this collector. Unavailable or unreadable values are returned as `unknown`.

### Five-Layer Execution Boundary (L4 Warden & L5 Actuator)

The Operator owns the final two layers of the governance interlock:

#### L4 Warden Pre-Dispatch Pipeline
1. **In-Flight Lock**: Registers the transaction nonce in memory (`trackInFlight`) to eliminate race conditions.
2. **Durable Replay Reservation**: Confirms TTL expiration (`ExpiresAt`) and reserves the nonce in SQLite (`ReplayStore.ReserveNonce`).
3. **Stateless Verification**: Decodes the protobuf payload, validates target ownership (`ExecutesFor`), re-runs local L1 Doctrine checks, recomputes the SHA-256 transaction hash, and verifies dual equality (`transaction_hash == envelope.id == recomputed_hash`).
4. **State Merkle Root Verification**: Validates `envelope.StateMerkleRoot` against the admission snapshot in context.
5. **Posture Validation**: Evaluates posture-required L2 Consensus signatures and L3 Notary proofs from `envelope.Posture`. L2 is enforced only for actions the registry classifies as state-changing against the envelope's target (`governance.L2Enforced`); other envelopes have any L2 votes verified and recorded as audit evidence without gating execution. Missing or invalid proofs release the reserved nonce; an explicit human L3 denial keeps it spent.

#### L5 Actuator Execution Boundary
1. **Initial Receipt Logging**: Persists an `EXECUTING` status `EventReceipt` signed by the Operator's Actuator key.
2. **Commitment Append**: Appends a signed `CommitmentAttestation` to the hash-chained SQLite commitment ledger in the same `BEGIN IMMEDIATE` transaction as the `EXECUTING` receipt.
3. **Secret Rehydration**: Rehydrates scrubbed tokens in memory via local vault keys.
4. **JIT Capability Minting**: Mints a single-action capability bound to the transaction hash and attaches it to the execution context.
5. **Handler Dispatch**: Executes the typed action handler.
6. **Capability Dissolution**: Dissolves the capability immediately upon return.
7. **Final Attestation**: Captures the final state root, marks the receipt `COMPLETED` or `FAILED`, signs the receipt, and attaches a signed `ReceiptPersistenceAttestation`.
8. **Best-Effort Gateway Relay**: Mirrors the receipt to the Gateway `receipts:` channel on a best-effort basis.

A rejected transaction produces a rejection receipt instead of executing. The receipt is `FAILED` with `failure_code` `RECEIPT_FAILURE_CODE_GOVERNANCE_REJECTED`, and its signed `rejection_code` (`EventReceipt.rejection_code`, enum `GovernanceRejectionCode` in `protocol/proto/ztd/operator/v1/operator.proto`) names the verification check. Non-rejection receipts carry `GOVERNANCE_REJECTION_CODE_UNSPECIFIED`. Classification is defined in [Governance Architecture](governance.md) (`INV-GOV-ACT-09`). Every ingress returns this receipt to the caller as `GovernanceRejection` (`INV-GOV-ACT-10`); `ztd operator run` prints its transaction ID and rejection code. When a governed inference execution reaches the Operator and the provider subsequently fails after L5 execution has started, the Operator marks the receipt `FAILED` with status `EXECUTION_STATUS_FAILED`, signs it, and appends the commitment to its local ledger. The Gateway returns this signed `FAILED` receipt to the caller in `InferenceDispatchFailure.receipt` so the caller holds cryptographic proof of the failed execution.

### Local State, Native Tools, and Git File Ledger

- **State Directory (`.ztd/`)**: Contains SQLite database `data/ztd.db` (audit records, nonces, suspended transactions), encrypted vault storage (`vault/`), and Git file ledger (`data/ledger/`).
- **Git File Ledger**: A governed `FILE_EDIT` that mutates a file writes encrypted snapshots to the Git file ledger before and after the change, through the ledger's one write path (`BeginMutation`, then `CompleteMutation`); the pre-image is not committed again when it matches the file's latest snapshot. The ledger is the only pre-image store: the file-edit contract has no `create_backup` request field or `backup_path` result field (both numbers are reserved), and no handler writes a sibling copy on the host. A commit from before the sharded snapshot layout cannot be read, diffed, or restored (`ErrLedgerSnapshotPreLayout`); see [File Ledger](storage.md#file-ledger). `RESTORE_FILE` restores a file from a ledger commit under the same path policy. The model-facing governed action tools use these typed handlers, with history, diff, and restore scoped to the platform-bound Operator session. A diff requested by mutation ID must belong to that session (`ErrFileDiffOutsideSession`). File edit, directory listing, history, diff, and restore handlers return their canonical typed result in `result_summary`, which L5 scrubs and signs; consumers must decode that result rather than expect a command string.
- **Native Tools**: A verified `MCP_CALL` envelope runs a tool from the shared registry (`RegisterNativeTools`) on the Operator's own host, `mcp.NewOperatorNativeToolHandler`; the Operator never constructs `mcp.GatewayService`. `event_receipt_list` and `event_receipt_get` read the Operator's own Local-First Events Store, so their answers are authoritative for its receipts. Every other tool's result is scrubbed before it enters the signed receipt, and a missing egress scrubber fails the call closed. Witness-only Operators run only the event-receipt reads (INV-OP-CAP-01). L1 screens `run_shell_command` as the command line it executes, exactly as `EXECUTE_BASH`.
- **File Confinement**: Governed file operations cannot touch `.ztd/` runtime state except the controlled evaluation directory `.ztd/eval/targets/`. All I/O routes through `RuntimeFileService.OpenFileEditTarget`.
- **Unsupported Patches**: A file-edit request whose operation is outside the handled set (`read`, `write`, `replace`, `insert`, `delete`), including `patch`, fails with `ErrFileEditUnsupportedOperation`. The target is opened first, and for an existing file the pre-mutation ledger snapshot (`BeginMutation`) is taken before execution and never completed. The file is not modified and nothing else is written on the host. Protobuf field 12 (`patch_content`) remains in the wire contract and is not consumed by the file-edit handler.
- **Environment Scrubbing**: Command subprocesses never inherit the registry `secret` keys (`constants.SecretEnvVars`, from `protocol/constants/env_vars.json`), including keys loaded from `.env`. All other variables, including non-secret registry keys such as `ZTD_OLLAMA_ENDPOINT`, are inherited unchanged.
- **Model Store Isolation**: An Operator's runtime state (`.ztd/`) must never reside inside the model storage root (`--model-storage-root`). `operator start` validates this pre-flight via `refuseModelStoreRuntime` and fails closed with `ErrOperatorModelStoreRuntime` (INV-OP-STOR-04), preserving the provenance model store as a pure read-only witness.

### Kernel Sandbox Confinement

`internal/services/execution/sandbox/` provides OS-enforced process confinement for governed child commands (`ExecutionService.SetSandboxProfile` in `internal/services/execution/execution.go`) and external agent processes launched via `ztd mcp agent run --sandbox` ([AI Agents](agents.md#agent-launcher-architecture-and-tool-lockdown)) or `ExternalSUTDriver`:

- **Declarative Profile (`profile.go`)**: `SandboxProfile` declares `WorkspaceDir`, explicit read-only and read-write path allowlists, `DeniedPaths` (always excluding `<workspace>/.ztd/` runtime state and vault keys), `NetworkMode` (`NetworkNone`, `NetworkLoopback`, or `NetworkHost`), and resource limits (memory, CPU time, file size, process count).
- **Linux Enforcement (`landlock_seccomp_linux.go`)**: Unprivileged pure-Go re-exec helper (`__ztd-sandbox-exec` in `cmd/ztd/main.go`) applies `PR_SET_NO_NEW_PRIVS`, `setrlimit`, **Landlock LSM** filesystem rules (ABI v1–v4, probing highest kernel ABI at runtime with zero root and zero user-namespace dependency so Ubuntu AppArmor unprivileged-userns restrictions do not block confinement), and **Seccomp-BPF** syscall filters (`ptrace`, `mount`, `kexec_load`, `bpf`, `userfaultfd`, and `socket(AF_INET|AF_INET6)` under `NetworkNone` returning `EACCES`), then `execve`s the target binary.
- **macOS Enforcement (`sandbox_darwin.go`)**: Generates a scoped Seatbelt SBPL profile executed via `/usr/bin/sandbox-exec` restricting writes to `WorkspaceDir`, denying `.ztd/` reads/writes, and gating network sockets by `NetworkMode`. Other platforms fail closed unless explicitly disabled (`sandbox_other.go`).
- **Workspace Snapshot and Rollback (`snapshot.go`)**: `WorkspaceSnapshot` captures pre-execution file hashes and contents (excluding `.ztd/`) and restores bit-identical SHA-256 workspace state on rollback (`Rollback`).
- **Verified Linux 6.8 Kernel Escape Proofs** (`sandbox_linux_test.go`, `execution_sandbox_linux_test.go`): Verified on Linux 6.8 (Landlock ABI v4) that a confined process can read/write inside `WorkspaceDir`, is kernel-blocked (`EACCES`/`EPERM`) from writing outside `WorkspaceDir`, reading `<workspace>/.ztd/vault.key`, opening outbound TCP `socket(AF_INET, SOCK_STREAM)` under `NetworkNone`, or invoking `ptrace`, and restores bit-identical workspace digests via `WorkspaceSnapshot.Rollback`.

**Scope and Limitations**: Kernel sandbox confinement is opt-in per `ExecutionService` profile, `ztd mcp agent run --sandbox`, or `agent-harness.v1` manifest. On Linux kernels older than 5.13 (without Landlock LSM), filesystem confinement degrades or fails closed according to profile policy. OS sandboxing constrains untrusted user-space processes under the host kernel; it does not defend against a compromised host kernel or root-privileged host actors.

### Autochthon Subsystem

`ztd autochthon` is a separate subsystem, not an Operator mode. It is an isolated, autonomous runtime observer and forecaster operating without Gateway dependencies:
- **Operation**: Samples once per second: load, memory in use, the `TERM` environment variable, process count, and the UTC hour, weekday, and minute. The hour, weekday, and minute senses are inputs only. Linux and Darwin fill load, memory, and process count from that kernel's counters; a failed read, and every read on any other platform, is zero (`INV-AUTO-EVID-03`). Breeds a population of 16 fixed-topology networks (8 hidden units, direct input-to-output connections) by selection and mutation, with no gradient training. Each network predicts the next value of load, memory, TERM, and process count as a change from the current sample; the zero genome is persistence. The champion is the fittest genome over the last 128 samples, re-selected at each 32-sample episode boundary. Children are mutated copies of the top four genomes, with no crossover.
- **State Storage**: Persisted under `.ztd/autochthon/` (`run.lock`, `culture.bin`, and hash-chained `tally.jsonl`).
- **Independence**: Accepts no governance envelopes, opens no network listeners, and produces no `EventReceipt` records. `ztd autochthon status` verifies the tally hash chain from genesis without acquiring locks.

### Evidence, Scope, and Trust Limitations

- **Authoritative Record**: The local SQLite database and Git ledger on the executing host are the sole authoritative evidence of execution.
- **Isolation Scope**: The Operator governs only actions that traverse ztd ingress paths (MCP, A2A, HTTP dispatch, direct envelope, CLI `operator run`). Opt-in OS kernel sandboxing (`internal/services/execution/sandbox/`) confines launched subprocesses and external agent processes to workspace/network profiles, but ztd does not intercept independent ungoverned host processes or protect against a compromised host kernel.
- **Specification Parity**: Third-party implementations claiming protocol compatibility must reproduce canonical protojson parsing, hash calculation, replay tracking, L4/L5 verification, and signed receipt persistence.

## Anti-patterns

- **Opening Inbound Management Listeners on Operators**: Exposing inbound ports instead of maintaining outbound-only mTLS connections (INV-OP-CONN-01). The managed llama.cpp router is a loopback-only, key-gated inference sidecar, not a management listener.
- **Executing Unverified Commands**: Treating Gateway delivery as proof of authorization without running the L4 Warden (INV-OP-CONN-02).
- **Dispatching Commands to Witness Operators**: Sending commands or generic native MCP tools to Provenance or Observer Operators lacking the `data` or `inference` capability (INV-OP-CAP-01).
- **Persisting Private Keys to Disk**: Writing Operator private keys or enrollment certificates to unencrypted files in `.ztd/` (INV-OP-STOR-02).
- **Dangling Replay Nonce Reservations**: Failing to release a nonce after an ordinary L4 validation failure; explicit human L3 denial is the exception because its nonce remains spent (INV-OP-WARD-01).
- **Executing Actions Before Initial Receipt Persistence**: Invoking execution handlers before the initial `EXECUTING` receipt and commitment attestation are persisted (INV-OP-ACT-01).
- **Relying on Gateway Receipt Mirrors as Sovereign Truth**: Treating Gateway-replicated receipts as primary evidence instead of querying the Operator's local SQLite database (INV-OP-STOR-01).

## Links out

- [Platform Architecture Overview](overview.md): High-level system architecture and node topologies.
- [Gateway Architecture](gateway.md): Gateway Policy Decision Point responsibilities and route handling.
- [Governance Architecture](governance.md): Five-layer verification pipeline and posture enforcement rules.
- [Network Architecture](network.md): PKI hierarchy, TLS 1.3/mTLS transport, SPIFFE identity, and port topology.
- [Authentication Architecture](auth.md): Enrollment workflows, passkey authentication, and session models.
- [Storage Architecture](storage.md): SQLite schema layouts, commitment ledgers, and document stores.
- [AI Agents and Governance Boundary](agents.md): Agent integration patterns and tool interception.
- [Evaluations](evals.md): Evaluation suites, campaign orchestration, and witness verification.
- [In-Process Inference Engine Architecture](engine.md): Built-in `llama.cpp` provider (`--inference-engine`), standalone `ztd engine serve`, and single-binary GPU builds.
- [Model Provenance](model-provenance.md): Model weight attestation and supply-chain verification.
- [Run an Autochthon](../guides/autochthon.md): Guide to running, reading, and recovering Autochthon roots.
