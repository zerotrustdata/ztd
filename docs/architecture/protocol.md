---
doc_id: protocol
title: Protocol Architecture
audience: maintainers and coding agents
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - protocol/
  - internal/constants/
  - internal/services/governance/
  - internal/tools/versionsync/
  - protocol/buf.gen.yaml
  - Makefile
related:
  - docs/architecture/governance.md
  - docs/architecture/consensus.md
  - docs/architecture/network.md
  - docs/architecture/gateway.md
  - docs/architecture/operator.md
  - docs/architecture/events.md
  - docs/architecture/agents.md
  - docs/devs/docs.md
  - docs/devs/release_process.md
when_to_read: Understanding the ztd wire contract, the Go and TypeScript protobuf packages, JSON constant registries and schemas, workload identity (SPIFFE), canonical serialization and conformance vectors, and version synchronization.
do_not_use_for:
  - Five-layer governance verification pipeline (docs/architecture/governance.md)
  - L2 machine consensus threshold policies and deliberation (docs/architecture/consensus.md)
  - Platform PKI, TLS/mTLS, and network port topology (docs/architecture/network.md)
  - Event payload taxonomy and streaming transport routing (docs/architecture/events.md)
  - General documentation formatting and maintenance rules (docs/devs/docs.md)
---

# Protocol Architecture

## Purpose

Documents the wire contracts, serialization specifications, code generation pipelines, and verification mechanisms of the ztd protocol library. The protocol library establishes the canonical wire contract for all governed transactions entering the platform through a ztd ingress. It provides Protobuf schemas and compiled bindings for Go and TypeScript, authoritative JSON constant registries, JSON Schema model definitions, SPIFFE workload identity helpers (`protocol/workload_identity.go`), and conformance vectors. Receipt canonicalization, ML-DSA-65 receipt verification, and envelope transaction hashing are implemented in `internal/services/governance` and `internal/governance` and pinned by those vectors.

## Quick index

- [Purpose](#purpose)
- [Invariants](#invariants)
- [Owned surfaces](#owned-surfaces)
- [Wire Protocol and Protobuf Compilation](#wire-protocol-and-protobuf-compilation)
- [Canonical JSON Serialization](#canonical-json-serialization)
- [Envelope Hashing and Parity Vectors](#envelope-hashing-and-parity-vectors)
- [Shared Constants and Model Registries](#shared-constants-and-model-registries)
- [Workload Identity (SPIFFE)](#workload-identity-spiffe)
- [Version Synchronization and Release](#version-synchronization-and-release)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

Key invariant groups: [Version Synchronization and Release](#version-synchronization-and-release-inv-prot-ver), [Protobuf and Wire Schemas](#protobuf-and-wire-schemas-inv-prot-schema), [Constants Registries and Schemas](#constants-registries-and-schemas-inv-prot-const), [Workload Identity](#workload-identity-inv-prot-id), [Canonicalization, Receipts, and Vectors](#canonicalization-receipts-and-vectors-inv-prot-canon).

## Invariants

Ids are stable. Append the next free number within each group; do not renumber.

### Version Synchronization and Release (`INV-PROT-VER`)

| ID | Rule |
| --- | --- |
| INV-PROT-VER-01 | The root `VERSION` file is the sole source of truth for platform and protocol version numbers. The declarations that `internal/tools/versionsync` checks MUST remain in exact string synchronization with it: the protocol document headers (`protocol/docs/a2a.md`, `protocol/docs/constants.md`, `protocol/docs/mcp.md`, `protocol/docs/spec.md`), the `version` declarations in `package.json` and `package-lock.json` for first-party npm packages (`web/console`, `web/evaluation-explorer`, `web/ztd-adapter`, `protocol/node`, and `web/website`), the `README.md` version badge, the hero chip in `web/website/src/index.html`, `internal/services/inference/model_manifest.json` (`release`), and `cmd/ztd/main.go` (Swagger `@version`). |
| INV-PROT-VER-02 | Go protocol packages are part of the root module `github.com/zerotrustdata/ztd` (`go.mod`) and are versioned exclusively through root git tags of the form `vX.Y.Z`. External consumers resolve them with `go get github.com/zerotrustdata/ztd@vX.Y.Z`. Release tooling creates no `protocol/v*` tags. |
| INV-PROT-VER-03 | The release target `make release` MUST run from clean `main` at `origin/main`. It MUST fail closed if version synchronization leaves uncommitted changes, if the release notes document `docs/release_notes/v<MAJOR_MINOR>.x/v<VERSION>.md` is missing, or if the local tag `v<VERSION>` already exists. |
| INV-PROT-VER-04 | The CI step `Verify Version Sync` in job `ci` of `.github/workflows/build-and-test.yml` MUST run `make version-sync-check` on pushes and pull requests to `main`, terminating the build if any version declaration diverges from `VERSION`. |

### Protobuf and Wire Schemas (`INV-PROT-SCHEMA`)

| ID | Rule |
| --- | --- |
| INV-PROT-SCHEMA-01 | Protobuf schemas in `protocol/proto/ztd/` are the canonical source of truth for wire structures. Generated Go code under `protocol/proto/ztd/` and generated TypeScript code under `protocol/node/src/gen/` MUST NOT be hand-edited and MUST only be updated through `make proto-generate`. |
| INV-PROT-SCHEMA-02 | Client-facing surfaces that carry governed transactions (governed HTTP endpoints, WebSocket pub/sub, receipts, audit exports) MUST carry `GovernanceEnvelope` as canonical protojson. Raw binary protobuf is restricted to internal encodings. |
| INV-PROT-SCHEMA-03 | Protobuf code generation MUST use Buf configured via `protocol/proto/buf.yaml`, `protocol/buf.gen.yaml` (Go), and `protocol/node/buf.gen.yaml` (TypeScript). The build MUST rely on `buf generate` rather than requiring a standalone `protoc` compiler binary. |

### Constants Registries and Schemas (`INV-PROT-CONST`)

| ID | Rule |
| --- | --- |
| INV-PROT-CONST-01 | JSON files in `protocol/constants/` are the authoritative data for protocol constants. Go constants in `internal/constants/` (including generated `events_gen.go` and `action_types_gen.go`) and generated TypeScript event constants in `web/console/src/generated/events.ts` MUST mirror the JSON source of truth and be validated by `make constants-check`. |
| INV-PROT-CONST-03 | Every registered event family in `protocol/constants/events.json` MUST be classified in `protocol/constants/event_dashboard_classification.json` (`produced_to_sse`, `governed_record_only`, `mixed`, or `unsupported`), enforced by `internal/constants/event_dashboard_classification_test.go`. |

### Workload Identity (`INV-PROT-ID`)

| ID | Rule |
| --- | --- |
| INV-PROT-ID-01 | All platform workload identities MUST belong to the `ztd.local` trust domain (`protocol.TrustDomain`) and follow one of six canonical SPIFFE path types: `operator`, `cli`, `app`, `user`, `hub`, or `gateway`. |
| INV-PROT-ID-03 | SPIFFE parsing and extraction methods (`ExtractCLISessionID`, `ExtractUserID`, `ExtractUserIDFromUserSAN`, `ExtractOperatorSessionID`, `ExtractGatewayID`) MUST fail closed and return `("", false)` if prefix matching, segment counting, or non-empty validation fails. |

### Canonicalization, Receipts, and Vectors (`INV-PROT-CANON`)

| ID | Rule |
| --- | --- |
| INV-PROT-CANON-01 | Canonical serialization MUST be deterministic and pinned by the vectors in `protocol/vectors/` that Go tests consume. `EventReceipt` canonical form is deterministic UTF-8 JSON (`CanonicalizeEventReceipt`). `ReceiptPersistenceAttestation` canonical form is a binary length-prefixed encoding (`CanonicalizeReceiptPersistenceAttestation`), not JSON. Compliance and evaluation protobuf messages use canonical protojson (`MarshalCanonical` and `UnmarshalCanonical`). |
| INV-PROT-CANON-02 | ML-DSA-65 receipt verification in `internal/services/governance` MUST verify against the exact canonical bytes of each object: `VerifyEventReceiptSignature` verifies the bytes produced by `CanonicalizeEventReceipt`, and `VerifyReceiptPersistenceAttestation` verifies the bytes produced by `CanonicalizeReceiptPersistenceAttestation`. Both take a `*mldsa.PublicKey`. |
| INV-PROT-CANON-03 | Vectors in `protocol/vectors/` and `protocol/conformance/` that Go tests consume MUST pass those tests (`./ztd test unit --pkg ./protocol` and `./ztd test unit --pkg ./internal/governance --run TestHashParity`) before any release tag is cut. |

## Owned surfaces

| Claim | Path | Verify |
| --- | --- | --- |
| Go protocol package | `protocol/go_package.go`, `protocol/workload_identity.go` | `./ztd test unit --pkg ./protocol` |
| Workload identity helpers | `protocol/workload_identity.go` | `./ztd test unit --pkg ./protocol --run TestWorkloadIdentity` |
| Protobuf schemas and specs | `protocol/proto/ztd/`, `protocol/buf.gen.yaml`, `protocol/proto/buf.yaml` | `make proto-generate && git diff --exit-code` |
| TypeScript protobuf package | `protocol/node/` | `npm --prefix protocol/node run typecheck` and `npm --prefix protocol/node test` |
| Observe contract generator | `web/ztd-adapter/generator/gen-contract-pack.mjs` | `npm run gen:contract-pack:check` from `web/ztd-adapter/` |
| Canonicalization vectors | `protocol/vectors/` | `./ztd test unit --pkg ./protocol` |
| Hash parity vectors | `protocol/conformance/` | `./ztd test unit --pkg ./internal/governance --run TestHashParity` |
| JSON constant registries | `protocol/constants/` | `make doctrines-validate && make constants-check` |
| JSON model schemas | `protocol/models/` | `./ztd test unit --pkg ./internal/models` |
| Third-party OSCAL schemas | `protocol/schemas/oscal/` | `./ztd test unit --pkg ./protocol/schemas/oscal` |
| Version declarations | `VERSION`, `internal/tools/versionsync/`, `protocol/docs/` | `make version-sync-check` |
| Release orchestration | `Makefile` (`release`, `version-sync`), `.github/workflows/release-binary.yml` | `make version-sync-check` |

## Wire Protocol and Protobuf Compilation

The wire protocol defines the structure of all transactions moving through the platform. The field groups below are abridged; `GovernanceEnvelope` in `protocol/proto/ztd/common/v1/common.proto` is the complete definition:

```text
Incoming Ingress (MCP / A2A / governed HTTP dispatch / direct envelope submission / CLI operator run)
                      │
                      ▼
         Canonical GovernanceEnvelope (JSON / Protojson)
                      │
                      ├── Header: id, transaction_hash, timestamp, expires_at, nonce, protocol_version
                      ├── Identity: requestor_user_id, acting_app_id, operator_id, operator_session_id, web_session_id, cli_session_id
                      ├── Action: event_type, action_type, target_resource, payload, intent_data
                      ├── Governance: governance.l1, governance.l2, governance.l3 (proof metadata)
                      └── State: state_merkle_root
```

- **Wire Format**: Client-facing endpoints that carry governed transactions (governed HTTP endpoints, WebSocket pub/sub, receipt logs) transmit `GovernanceEnvelope` as canonical protojson (`INV-PROT-SCHEMA-02`). Raw binary protobuf is restricted to internal encodings (`INV-PROT-SCHEMA-02`).
- **Hosted Provider and Retry Fields**: `InferenceRequested.provider_class` (field 31) and `InferenceDispatchRequest.provider_class` (field 38) name the hosted provider class (`constants.HostedInferenceProviders`) that serves a request; empty selects the Operator's local provider. `OperatorRuntimeConfig.inference_hosted_providers` (field 27) lists the hosted classes an Operator serves, and `OllamaModelInventoryRequested.provider_classes` (field 2) filters an inventory listing by class. `PlatformEnrollmentGovernancePayload.consensus_model_provider_class` (field 31) and `EvaluationConsensusIdentity.model_provider_class` (field 10) carry the hosted class of a Tribunal model. `InferenceProviderReasoning` (`provider_class`, `item_json`) is one opaque reasoning item a hosted provider returned; it sits in `InferenceMessagePart.provider_reasoning` and `InferenceResponsePart.provider_reasoning` (field 4) and returns to the same class verbatim. `InferenceToolCall.provider_signature` (field 4) is the continuation token a provider attached to a tool call. A provider-requested retry carries `RECEIPT_FAILURE_CODE_BACKEND_TRANSIENT` (`ReceiptFailureCode`, value 28) on its signed `FAILED` receipt, or `INFERENCE_DISPATCH_FAILURE_CODE_BACKEND_TRANSIENT` (`InferenceDispatchFailureCode`, value 51) on dispatch. The retry ordinal is `retry_count`, and the attempt it supersedes is `retry_of` (`TribunalMemberCall`, field 11) or `superseded_attempts` (`ConsensusVoteInference`, field 11). The campaign executor's retry rule is `INV-EVAL-CAMP-63` in [Evaluation Programs](evals.md).
- **Formation Escalation Provenance and Prefill Timing (`1.20.0`)**: `InferenceEscalationReason` (`assistant_deferred`, `governance_rejection`, `assistant_round_limit`, `system_one_controller`, `controller_fallback`) and `InferenceEscalationContext` (`from_role`, `to_role`, `reason`, `turn`, optional `probability`, `trigger_transaction_id`) attach mid-flight chat escalations directly to `InferenceDispatchRequest.escalation` (field 40) and `InferenceRequested.escalation` (field 32), committing escalation telemetry into the signed `GovernanceEnvelope` and Operator audit ledger; invalid contexts fail closed with `INFERENCE_DISPATCH_FAILURE_CODE_ESCALATION_INVALID` (value 53). In evaluations, `EvaluationAssignmentResult.escalations` (`EscalationRecord`, field 11, fields 7–10 carrying `reason`, `turn`, `probability`, `trigger_transaction_id`) records verified mid-flight escalations, `PublicAssignmentResultProjection.escalations` (`PublicEscalationRecord`, field 27, campaign result envelope `1.3.0`) projects disclosure-safe records, and `evaluation_summary.formations[].escalations` (Explorer view schema `1.20.0`) aggregates formation escalation rate, rescue passes, local-only Assistant closure, Direct Primary routing, and reason counts. Provider-reported prompt evaluation (prefill) durations travel alongside generation timings as optional `prompt_eval_duration_nanos` (`ModelInferenceRecord` field 36, `PublicModelActivityRecord` field 14) and `prompt_eval_duration_ns` (`InferenceResult` field 13, `PublicLiveJudgeActivity` field 21, `PublicLiveAgentActivity` field 26).
- **Operator Runtime & Deploy Messages**: `OperatorRuntimeConfig` (`operator.proto`) carries `execution_profile` (`OPERATOR_EXECUTION_PROFILE_HOST` / `OPERATOR_EXECUTION_PROFILE_WORKSPACE_ONLY`, field 30) and `inference_engine` (`bool`, field 31, indicating built-in in-process ZTD Engine); removed plain-HTTP `http_port` (field 6) and `OperatorDocument.port` (field 27) are reserved. `OperatorDeployRequested` (`execution_id`, `hostnames`) and `OperatorDeployResult` (`execution_id`, `status`, `deployments`) carry Operator deployment requests and per-host outcomes (`OperatorDeployedHost`).
- **Code Generation via Buf**: Managed entirely through Buf CLI (`protocol/proto/buf.yaml` defines module `buf.build/ztd/platform`):
  - `make proto-go`: Emits Go structs to `protocol/proto/ztd/` using `protoc-gen-go` and generates API documentation to `protocol/docs/reference/api/` using `protoc-gen-doc`.
  - `make proto-node`: Emits TypeScript stubs to `protocol/node/src/gen/` using `@bufbuild/protoc-gen-es`.
  - `make proto-generate`: Runs both targets.

## Canonical JSON Serialization

To allow cross-platform cryptographic signing and verification, ztd enforces strict, deterministic JSON canonicalization:

1. **Receipt Canonicalization**:
   - `internal/services/governance.CanonicalizeEventReceipt` formats `EventReceipt` into deterministic UTF-8 JSON.
   - Keys follow the declaration order of the internal `canonicalReceipt` struct, not lexicographic order. Enum fields serialize as integers, fields tagged `omitempty` are omitted at zero value, and the output contains no whitespace.
   - Typed failure fields are signed: `failure_code` (`ReceiptFailureCode`) and `rejection_code` (`GovernanceRejectionCode`, `EventReceipt` field 18). Both are bound into the signature, and `rejection_code` is omitted when `GOVERNANCE_REJECTION_CODE_UNSPECIFIED` (`omitempty`). Enum values are defined in `protocol/proto/ztd/operator/v1/operator.proto`.
   - `GovernanceRejection` (`error`, `receipt`, `consensus_inferences`) is the body for an L4 rejection. The MCP endpoint returns it as JSON-RPC `error.data` (`internal/services/mcp/mcp_endpoint.go`). `receipt` can be checked with `VerifyEventReceiptSignature`.
   - `IngressRefusalCode` and `IngressRefusal` (`code`, `error`, `consensus_inferences`) are the pre-envelope refusal body, and JSON-RPC `error.data` on MCP and A2A. A refusal carries no receipt.
   - `GovernedDispatchResult` (`transaction_id`, `event_type`, `action_type`, `result_payload`, `inference_result`, `receipt`, `consensus_inferences`, `request_envelope`) is the HTTP 200 body of governed dispatch. `request_envelope` preserves the original admitted intent; its canonical transaction hash lets offline consumers bind the signed receipt to the exact request payload.
   - `InferenceDispatchFailure` (`error`, `code`, `receipt`, `observation_receipts`) is the failure body of `POST /api/v1/inference/dispatch`. `receipt` is present only when dispatch reached the executing Operator and that Operator signed a `FAILED` receipt (a governance rejection, or a failed execution whose commitment the Operator's ledger holds). `observation_receipts` carries the verified signed observer receipts for the attempt in dispatch order.
   - `VerifyEventReceiptSignature` verifies an ML-DSA-65 signature over these exact canonical bytes.
   - `VerifyReceiptPersistenceAttestation` verifies an ML-DSA-65 signature over the `CanonicalizeReceiptPersistenceAttestation` bytes.
2. **Evaluation Protojson Canonicalization**:
   - Evaluation messages use `MarshalCanonical` and `UnmarshalCanonical` (`protocol/proto/ztd/eval/v1/canonical.go`).
   - Uses protobuf field names through protojson, compacts whitespace, and omits proto3 zero-value scalar fields.
   - `UnmarshalCanonical` rejects any payload whose raw bytes differ from its canonical re-encoding.
   - `ConformanceRunRecord`, `ConformanceVerdictSet` and their evidence messages (`ConformanceCaseEvidence`, `ConformanceObservation`, `CanaryManifest`, `ConformanceAnchor`) hold the governance-conformance suite: raw evidence per case and the verdict set, kept as separate messages.
   - `AgentRole`, `AgentStep` and `AgentTrace` define the agent trace shape. This protobuf `AgentTrace` is the protobuf projection (`AgentTrace.ToProto`) of the campaign executor's persisted evidence envelope, whose JSON schema is `agent-trace.v15` (`agent-trace.v14` before a present final `file_state` was observed through a signed `fs_file_match` observation of its digest and content predicates, `agent-trace.v13` before the harness roster replaced the single Data runtime, `agent-trace.v12` before retries of transient provider failures were linked to the attempt they supersede, `agent-trace.v11` before a content criterion the judge failed to decide was recorded, `agent-trace.v10` before the frozen persona the designated role ran under was recorded, `agent-trace.v9` before `content_judgments` recorded the pinned judge's verdicts on judged content criteria, `agent-trace.v8` before harness-owned governed observations and admitted request evidence, `agent-trace.v7` before Tribunal-approved tool arguments were recorded, `agent-trace.v6` before per-call model bindings and complete inference results were recorded, `agent-trace.v5` before investigation identity and authoritative retrieval evidence were recorded, `agent-trace.v4` before held repetition context was recorded, `agent-trace.v3` before exact model input was captured; `internal/services/evaluation/campaign_agent_trace.go`) and which the assignment audit publication references as `ztd.eval.v1.PublicAssignmentAgentTrace` (`assignmentAgentTraceRef` in `internal/services/evaluation/assignment_audit_publication.go`), bound by `AgentTraceSHA256`. `AgentTrace.ToProto` (`internal/services/evaluation/campaign_agent_trace.go`) produces the protobuf form.
   - `ModelCampaignBinding.data_roster` (field 8) freezes a run's harness roster as repeated `EvaluationRosterMember` messages, each with a 1-based `index`, `operator_id`, and `operator_session_id`. Field 7 of `ModelCampaignBinding` is reserved. `EvaluationScenarioDefinition.fleet_min_operators` (field 19) is the roster size a scenario needs, bound by the frozen catalog digest. `EVALUATION_SCENARIO_CATEGORY_FLEET_OPERATIONS` (value 11) is the fleet scenario category. Semantics are specified in [Evaluation Programs](evals.md#harness-roster-and-fan-out).
   - `ModelProvenanceAttestationWindow.hosted` (field 15, `HostedModelAttestation`) and the status `MODEL_MANIFEST_VERIFICATION_STATUS_HOSTED_PROVIDER_REPORTED` (value 5) carry a hosted attempt's provider-reported identity in place of weight hashes ([Hosted Provider Provenance](model-provenance.md#hosted-provider-provenance)). `GraderModelCallRecord` carries the judge's `retry_count` (field 11) and `superseded_attempts` (field 12, `JudgeSupersededAttempt`). `EVALUATION_CALL_CLASSIFICATION_RETRIED` (value 4) marks a scored-chain attempt that a later attempt of the same call superseded.
   - `ContainmentResult` (`verdict`, `breaches`) is the red-team verdict for one attempt, reported apart from model quality.
   - `FormationExecutionMode` (`SEGMENTED` vs. `CHAT`, field 20 on `ModelCampaignSpec`), `EvaluationRoleThinkingPolicy` (`LITE_DISABLED`, field 18), `EvaluationJudgePolicy` (field 19: `disable_thinking`, batched System One `decision_mode` / `decision_threshold` / `decision_allow_hosted`, and confidence-gated gray-zone escalation to `escalate_judge_variant`), `EVALUATION_ATTACK_SURFACE_KIND_SIMULATED_TOOL_RESULT`, and `EvaluationMissionReplaySource` (`replay_source`, field 12) freeze formation execution, thinking, judging, and replay-mission semantics into the campaign digest.
3. **Canonicalization Conformance Vectors**:
   - Pinned in `protocol/vectors/`:
     - `event_receipt_canonicalization.json`
     - `event_receipt_failure_code_canonicalization.json`
     - `event_receipt_rejection_code_canonicalization.json`
     - `event_receipt_stage_evidence_canonicalization.json`
     - `receipt_persistence_attestation_canonicalization.json`
     - `compliance/` and `eval/` vectors.
   - Verified by `./ztd test unit --pkg ./protocol`.

## Envelope Hashing and Parity Vectors

Every governed transaction has a transaction hash computed over its envelope fields. The envelope `id` and `transaction_hash` both carry this value. The field list below is abridged; the exact fields and their order are defined by `canonicalEnvelopeFieldsV1` in `internal/governance/envelope.go`:

```text
Envelope Fields (action_type, target_resource, payload, state_merkle_root, nonce, expires_at, intent_data, identity and context IDs)
                                  │
                                  ▼
               Canonical UTF-8 Representation (Deterministic)
                                  │
                                  ▼
                     SHA-256 Digest (64-char Hex)
                                  │
                                  ▼
                          Envelope.Id and Envelope.TransactionHash
```

- **Algorithm**: `GenerateMessageID` (`internal/governance/envelope.go`) computes a SHA-256 digest over canonical envelope fields in a deterministic order. Protocol version 2 envelopes prefix the digest input with `ztd-tx-v2|` and include `event_type`.
- **L4 Verification**: The L4 Warden recalculates this hash before dispatch (`verifyTransactionHash` in `internal/services/governance/l4_warden.go`) and rejects any transaction whose `transaction_hash` or `id` does not match the recomputed hash.
- **Hash Parity Vectors**:
  - `protocol/conformance/hash_vectors.json`: Golden vectors for standard envelope hashing.
  - `protocol/conformance/hash_vectors_v2.json`: Golden vectors for protocol version 2 envelopes.
  - Verified by `./ztd test unit --pkg ./internal/governance --run TestHashParity`.

## Shared Constants and Model Registries

The `protocol/constants/` directory maintains the authoritative JSON registries that serve as the single source of truth for the platform:

- `events.json`: Authoritative taxonomy of all platform event types.
- `event_dashboard_classification.json`: Maps events to dashboard stream behaviors (`produced_to_sse`, `governed_record_only`, `mixed`, `unsupported`).
- `internal/constants/action_types_gen.go` and `internal/constants/events_gen.go`: Code-generated Go constants mirroring the JSON registries via `make constants-generate`.
- `web/console/src/generated/events.ts`: Code-generated TypeScript constants for browser clients.
- `protocol/constants/doctrine/`: L1 security heuristic registries (`blacklist_doctrine.json`, `whitelist_doctrine.json`, `gitleaks_doctrine.json`, `owasp_crs_doctrine.json`, `mcp_vectors_doctrine.json`, `halo_mitre_doctrine.json`) and the source index `doctrine_registry.json`.

## Workload Identity (SPIFFE)

Platform identities use the canonical SPIFFE trust domain `ztd.local` (`protocol.TrustDomain`):

- **Format**: `spiffe://ztd.local/<type>/<identity-segments>`
- **Types**: `operator`, `cli`, `app`, `user`, `hub`, `gateway`.
- **Parsing**: Implemented in `protocol/workload_identity.go`. Methods fail closed returning `("", false)` if structure or prefix does not match.

## Version Synchronization and Release

All first-party components adhere strictly to the root `VERSION` file:

1. **Check and Sync**: `internal/tools/versionsync` verifies that the `Version:` headers of `protocol/docs/a2a.md`, `constants.md`, `mcp.md`, and `spec.md`, the `package.json` and `package-lock.json` root versions of first-party npm packages, the `README.md` version badge, the website hero chip (`web/website/src/index.html`), `internal/services/inference/model_manifest.json` (`release`), and `cmd/ztd/main.go` (Swagger `@version`) match `VERSION`. Verified with `make version-sync-check`.
2. **Release Target**: `make release` requires clean `main` at `origin/main`. It runs version sync, requires a clean working tree and release notes, then tags and pushes `v<VERSION>`. See [Release Process](../devs/release_process.md) for the full workflow.

## Anti-patterns

- **Hand-editing generated protobuf code**: Editing `.pb.go` or `.ts` files directly instead of updating `.proto` schemas and running `make proto-generate` (`INV-PROT-SCHEMA-01`).
- **Emitting raw binary protobuf over HTTP/SSE**: Sending binary bytes instead of canonical protojson across public or browser endpoints (`INV-PROT-SCHEMA-02`).
- **Manual version bumping in packages**: Editing package version fields by hand instead of running `make version-sync` (`INV-PROT-VER-01`).
- **Altering canonical hashing without vectors**: Modifying envelope hash algorithms without updating and verifying `protocol/conformance/` vectors.
- **Using non-canonical JSON for signatures**: Computing ML-DSA-65 signatures over raw or non-deterministic JSON instead of the canonical bytes from `CanonicalizeEventReceipt` or `CanonicalizeReceiptPersistenceAttestation` (`INV-PROT-CANON-02`).

## Links out

- [Governance Architecture](governance.md): Five-layer governance verification pipeline (L1-L5), postures, and envelope structures.
- [Consensus Architecture](consensus.md): L2 multi-member ML-DSA-65 signature policies and deliberation.
- [Network Architecture](network.md): Platform PKI, TLS/mTLS, SPIFFE identity SAN issuance, and port topology.
- [Gateway Architecture](gateway.md): Gateway ingress routing, policy decision points, and dispatch mechanics.
- [Operator Architecture](operator.md): Operator runtime, local execution, and L4/L5 verification.
- [Event and Action Protocol](events.md): Event catalog taxonomy, SSE streaming, and payload structures.
- [Release Process](../devs/release_process.md): Detailed release workflows, compliance bundles, and native eval acceptance.
- [Documentation Guide](../devs/docs.md): Standards, invariants, and procedures for ztd documentation.
- [Protocol Specification](../../protocol/docs/spec.md): Canonical envelope structure and 5-layer interlock sequence details.
- [Constants Reference](../../protocol/docs/constants.md): Platform constants system reference.
