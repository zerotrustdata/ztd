---
doc_id: governance
title: Governance Architecture
audience: maintainers and coding agents
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - internal/constants/posture.go
  - internal/services/governance/
  - internal/governance/envelope.go
  - protocol/proto/ztd/common/v1/common.proto
  - protocol/proto/ztd/operator/v1/operator.proto
  - internal/services/gateway/dispatch_service.go
  - internal/services/gateway/dispatch_approval.go
  - internal/services/gateway/outbound_approval.go
related:
  - consensus.md
  - gateway.md
  - operator.md
  - auth.md
  - encryption.md
  - network.md
  - events.md
  - agents.md
  - storage.md
when_to_read: Understanding the five-layer verification pipeline (L1-L5), governance postures, transaction envelope canonicalization and hashing, fail-closed pre-dispatch and execution gates, deterministic stage evidence, and receipt attestation.
do_not_use_for:
  - Deep-dive into L2 machine consensus enrollment, binding, and provider-selected deliberation (consensus.md)
  - Gateway HTTP routes, WebSocket pub/sub tunneling, and network topology (gateway.md and network.md)
  - Operator runtime, process management, and local audit storage (operator.md)
  - WebAuthn passkey enrollment and mTLS session verification (auth.md)
  - Event catalog taxonomy and payload schema definitions (events.md)
---

# Governance Architecture

## Purpose

Defines the governance architecture of the ztd platform: the five-layer verification pipeline (L1 through L5), immutable governance postures (`doctrine`, `consensus`, `ratify`, `notary`), canonical transaction container (`GovernanceEnvelope`) hashing and canonicalization, pre-dispatch verification in the L4 Warden, fail-closed execution in the L5 Actuator, just-in-time capability lifecycle, and deterministic protocol stage evidence attestation. The architecture enforces zero-trust execution across distributed runtimes: *A model can ask, but it cannot directly act.*

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
  - [Posture and Enforcement (`INV-GOV-POST`)](#posture-and-enforcement-inv-gov-post)
  - [Canonical Envelope and Hashing (`INV-GOV-ENV`)](#canonical-envelope-and-hashing-inv-gov-env)
  - [Bedrock Layers and Posture Rules (`INV-GOV-LAY`)](#bedrock-layers-and-posture-rules-inv-gov-lay)
  - [L4 Warden Pre-Dispatch (`INV-GOV-WARD`)](#l4-warden-pre-dispatch-inv-gov-ward)
  - [L5 Actuator and Execution (`INV-GOV-ACT`)](#l5-actuator-and-execution-inv-gov-act)
  - [Audit Trail and Evidence Chain (`INV-GOV-EVID`)](#audit-trail-and-evidence-chain-inv-gov-evid)
- [Owned surfaces](#owned-surfaces)
- [Procedures](#procedures)
  - [The Five-Layer Interlock Sequence](#the-five-layer-interlock-sequence)
  - [Governance Postures and Enforcement Matrix](#governance-postures-and-enforcement-matrix)
  - [Canonical Transaction Envelope and Deterministic Hashing](#canonical-transaction-envelope-and-deterministic-hashing)
  - [Layer 1 (L1) Doctrine: Technical Bedrock](#layer-1-l1-doctrine-technical-bedrock)
  - [Data-Flow Policy Guard (Taint, Capability Scope, and CEL)](#data-flow-policy-guard-taint-capability-scope-and-cel)
  - [Portable Domain Policy Packs (`ztd-domain-pack-v1`)](#portable-domain-policy-packs-ztd-domain-pack-v1)
  - [FILE_EDIT Runtime State Protection](#file_edit-runtime-state-protection)
  - [Layer 2 (L2) Consensus: Bound Member Deliberation](#layer-2-l2-consensus-bound-member-deliberation)
  - [Layer 3 (L3) Notary: Human Authorization](#layer-3-l3-notary-human-authorization)
  - [Layer 4 (L4) Warden: Pre-Dispatch Verification Pipeline](#layer-4-l4-warden-pre-dispatch-verification-pipeline)
  - [Layer 5 (L5) Actuator: Fail-Closed Execution Boundary](#layer-5-l5-actuator-fail-closed-execution-boundary)
  - [Deterministic Protocol Chain and Evidence Graph](#deterministic-protocol-chain-and-evidence-graph)
  - [End-to-End Transaction Lifecycles](#end-to-end-transaction-lifecycles)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

Ids are stable. Append the next free number within each group; do not renumber.

### Posture and Enforcement (`INV-GOV-POST`)

| ID | Rule |
| :--- | :--- |
| INV-GOV-POST-01 | `constants.Posture` (`internal/constants/posture.go`) is the single posture owner across the platform, defining the four canonical governance postures (`doctrine`, `consensus`, `ratify`, `notary`) and their methods (`Valid()`, `RequiresL2()`, `RequiresL3()`, `Description()`, `HumanApprovalReason()`). Unknown or empty postures MUST fail closed (requiring both L2 and L3) and MUST be rejected at startup with an error wrapping `ErrInvalidPosture`. Duplicate posture parsers or types (`governance.GatewayPosture`, `GetGovernancePostureRequirements`, `ParseGovernancePosture`, `LoadOptions.Posture`) are prohibited. |
| INV-GOV-POST-02 | The Gateway is the sole posture authority. It MUST set `GovernanceEnvelope.Posture` to its configured posture (`constants.Posture`) exactly once, at construction time. No other component (client, Operator, relay) writes it, and Operator-built envelopes such as receipt envelopes carry none. Callers never send posture: direct envelope submission MUST refuse an envelope that carries one with `ErrEnvelopePostureCallerSupplied` (HTTP 400) before L4. The L4 Warden MUST read posture per-envelope from `envelope.Posture` and fail closed with `ErrEnvelopePostureMissing` if absent. |
| INV-GOV-POST-03 | Posture configuration is immutable for the lifetime of the process. In gateway mode, `--posture` defaults to `doctrine`. Outbound Operators learn the Gateway posture exclusively from their signed enrollment bundle and evaluate `envelope.Posture` per transaction. |
| INV-GOV-POST-04 | L2 consensus is enforced under `consensus` and `notary` postures (`posture.RequiresL2() == true`) for every envelope that `governance.L2Enforced` selects: a non-bootstrap action that changes state on its target (INV-CON-WARD-11). L3 notary proof is enforced under `ratify` and `notary` postures (`posture.RequiresL3() == true`) whenever `governance.L3Required(actionType, posture)` is true (`actionType.IsMutation() && !actionType.AuthorizedByDecision() && posture.RequiresL3()`). |

### Canonical Envelope and Hashing (`INV-GOV-ENV`)

| ID | Rule |
| :--- | :--- |
| INV-GOV-ENV-01 | All new ingress transactions MUST declare protocol version `"2"` (`GovernanceProtocolVersionV2`). Envelopes with version `"1.0"` or other values MUST fail closed at L4 with `ErrTxProtocolVersionUnsupported`. |
| INV-GOV-ENV-02 | The canonical transaction hash (`GenerateMessageID`) for protocol version 2 MUST hash the prefix `ztd-tx-v2\|` followed by `action_type\|event_type\|` and the canonical v1 string representation with SHA-256 encoded as lowercase hex. |
| INV-GOV-ENV-03 | The v1 canonical string MUST serialize fields in strict documented order: `action_type`, `target_resource`, base64-encoded `payload`, `state_merkle_root`, `nonce`, `expires_at` as fixed six-digit microsecond UTC RFC3339 (`timesvc.FormatTimestamp`), canonicalized `intent_data`, `requestor_user_id`, `acting_app_id`, `operator_id`, `operator_session_id`, `case_id`, `investigation_id`, `task_id`, `web_session_id`, and `cli_session_id`. Each non-empty field is followed by `\|`; empty or absent fields are omitted together with their delimiter. A non-nil `intent_data` writes its delimiter even when it has no fields. |
| INV-GOV-ENV-04 | `envelope.Id` and `envelope.TransactionHash` MUST both equal the recomputed transaction hash. Any mismatch MUST be rejected at L4 with `ErrTxTransactionIDMismatch` or `ErrTxTransactionHashMismatch`. |
| INV-GOV-ENV-05 | Posture and L2/L3 governance proofs MUST NOT be included in the transaction hash canonicalization, allowing L2 consensus signers to sign before human notary approval and allowing the gateway to set envelope posture without invalidating hashes. |

### Bedrock Layers and Posture Rules (`INV-GOV-LAY`)

| ID | Rule |
| :--- | :--- |
| INV-GOV-LAY-01 | L1 Doctrine MUST validate protobuf field options `(ztd.common.v1).forbidden_patterns` on string fields and run MITRE ATT&CK threat detectors across command, MCP argument (including the joined `run_shell_command` command line), A2A payload, and critical system file edit requests. Any violation MUST reject the transaction fail closed with `ErrTxL1ValidationFailed` across all postures. |
| INV-GOV-LAY-02 | L2 Consensus proofs (`L2Metadata`, each `L2Vote.consensus_signature`) MUST be ML-DSA-65 signatures over `<transaction_hash>\|<decision>` signed by members of the Gateway's bound consensus member set (`constants.DocIDConsensusBinding` in `constants.CollectionConsensus`, a K-of-N set of enrolled applications with quorum K). Under `consensus` and `notary` postures, `L4Warden.verifyL2Posture` and outbound Operators (`OperatorL2Trust`) MUST verify each member signature against that member's ML-DSA-65 public key in `trusted_signers`, count only affirmative (`decision=true`) votes from bound members toward K, once per member, and reject with `ErrTxL2SignatureInvalid` / `ErrTxL2QuorumNotMet` (`INV-CON-WARD-06`). A repeated member vote is skipped, or rejected with `ErrTxL2DuplicateSigner` when the policy sets `RequireDistinct`. |
| INV-GOV-LAY-03 | Platform bootstrap action types (`actionType.IsBootstrapAction()`) MUST be exempt from L2 consensus gating across all postures, allowing platform enrollment and `PLATFORM_ENROLLMENT_BIND_CONSENSUS` before a consensus application is bound. |
| INV-GOV-LAY-04 | L3 Notary verification MUST gate mutations according to `governance.L3Required`: `actionType.IsMutation() && !actionType.AuthorizedByDecision() && posture.RequiresL3()` (`ErrTxL3ProofMissing`). Read-only actions MUST NOT require an L3 proof under any posture. Follow-on enrollment completion actions marked `_authorized_by_decision` (`PLATFORM_ENROLLMENT_ISSUE`, `PLATFORM_ENROLLMENT_PERSIST_POLICY`, `PLATFORM_ENROLLMENT_CREATE_SESSION`) inherit authority from the committed `PLATFORM_ENROLLMENT_DECIDE` decision and are exempt from L3, whereas `HandlePersistPolicy` and `HandleCreateSession` MUST require and field-by-field match the committed issuance (`ErrPlatformEnrollmentIssuanceNotCommitted`, `ErrPlatformEnrollmentIssuanceMismatch`). `PLATFORM_ENROLLMENT_DECIDE`, `PLATFORM_ENROLLMENT_REVOKE`, and `PLATFORM_ENROLLMENT_BIND_CONSENSUS` remain L3-gated under `ratify` and `notary`. |
| INV-GOV-LAY-05 | In Gateway mode, the L3 Notary accepts either a WebAuthn passkey assertion or a CLI approval signature made with the enrolled CLI certificate's ML-DSA-65 key. `ztd auth approve <transaction_hash> --cli` signs the pending transaction hash; the default browser flow remains WebAuthn. The protobuf `L3Proof` carries the CLI leaf certificate DER, SHA-256 certificate fingerprint, and domain-separated signature. The Gateway MUST verify the certificate's canonical CLI SPIFFE user/session identity and verify that the fingerprint belongs to that active, non-revoked registered CLI session. The CLI approver session from the certificate SAN MAY differ from the submitter session in the unchanged envelope. A malformed or mixed CLI/WebAuthn proof MUST fail closed without fallback. Under `doctrine` and `consensus`, posture does not require L3. An outbound Operator MUST NOT accept a Gateway assertion in place of the human proof: it re-verifies the original CLI signature or WebAuthn assertion itself with `NewOutboundL3Notary` (`internal/services/governance/outbound_l3_notary.go`), constructed by `ZtdoService` from its pinned `TLSConfig.RootCAs`. No Gateway-signed L3 attestation and no locally stored approval row substitutes for that proof. `L4Warden` passes `requestor_user_id` as the approving user; `operator_id` identifies the execution target. Attaching approval proof MUST preserve every hashed envelope field. No evaluation, harness, or dispatch component mints L3 proof: under `ratify` and `notary` a governed dispatch waits for a real human decision (see Layer 3 (L3) Notary: Human Authorization under Procedures). |

### L4 Warden Pre-Dispatch (`INV-GOV-WARD`)

| ID | Rule |
| :--- | :--- |
| INV-GOV-WARD-01 | L4 Warden MUST track nonces in memory (`inFlight`) before stateful operations to prevent race conditions, and MUST durably reserve the nonce in `ReplayStore` before payload validation. |
| INV-GOV-WARD-02 | Expiry (`envelope.ExpiresAt`) MUST be strictly checked against the clock before nonce reservation. Expired transactions MUST fail closed with `ErrTxTransactionExpired`. |
| INV-GOV-WARD-03 | Stateless checks MUST run before stateful checks: protocol version, L1 doctrine presence, non-empty ID, event and action agreement (a governed request event MUST map to the envelope `action_type`, otherwise L4 rejects with `ErrTxEventActionMismatch` and a signed receipt whose `rejection_code` is `GOVERNANCE_REJECTION_CODE_EVENT_ACTION_MISMATCH`; an event that fails `ValidateGovernedRequest` is refused before L4 with `ErrTxUnknownEventType`, `ErrTxEventNotRequest`, or `ErrTxEventNotGoverned` and carries no receipt), known action type, non-empty payload (except heartbeat and shutdown, whose typed messages have no required fields and marshal to zero bytes when all-default; `PayloadMayBeEmpty` is the single owner of that exemption), typed payload decoding, document collection scope, MCP call target binding, execution target ownership, L1 doctrine scanning, and dual hash matching. |
| INV-GOV-WARD-04 | The state Merkle root (`envelope.StateMerkleRoot`) MUST be nonempty and match the admission snapshot in context for Gateway-built transactions, including delivery over the authenticated outbound command channel and resumption of a suspended transaction after L3 approval. That snapshot MUST remain bound by canonical hash and required proof verification; Operators MUST NOT re-fetch it from the Gateway or substitute a local root. Direct submissions without that context MUST match the current local root from `StateRootProvider`; mismatches MUST fail closed with `ErrTxStateRootMismatch`. |
| INV-GOV-WARD-05 | Any validation failure occurring after nonce reservation MUST release the nonce reservation via `replayStore.ReleaseNonce`, except an explicit human L3 denial (`ErrTxL3Denied`), whose nonce stays spent so that denied transaction cannot later execute. |
| INV-GOV-WARD-06 | A `DOCUMENT_UPDATE` or `DOCUMENT_DELETE` payload MUST target a collection marked `_governed` in `protocol/constants/collections.json` (`CollectionName.IsGovernedDocument`); any other collection MUST fail closed with `ErrTxDocumentCollectionNotGoverned` before execution. |
| INV-GOV-WARD-07 | After document collection scope and before doctrine scanning, L4 MUST require `ExecutionTarget.ExecutesFor(envelope.OperatorId)`: an outbound runtime executes only for its own enrolled Operator ID, and the Gateway executes only for the embedded Operator owned by `embedded.Service`. A missing target dependency, empty target on a host action, or foreign target fails closed with `ErrTxTargetOperatorMismatch`. The one exception is an unbound `DOCUMENT_UPDATE` or `DOCUMENT_DELETE` with an empty `operator_id`, which INV-AUTH-ID-05 admits and which skips the `ExecutesFor` check; the target dependency MUST still be present. |
| INV-GOV-WARD-08 | Immediately after the `ExecutesFor` check, L4 MUST verify a non-empty `envelope.OperatorSessionId` equals the session `ExecutionTarget.RuntimeIdentity` reports for the runtime, and MUST reject a session claimed without an `operator_id`; a mismatch fails closed with `ErrTxTargetSessionMismatch`. The claim is hashed but proves only what the sender wrote. An empty claim (app record writes, platform enrollment) is admitted and recorded under the runtime's own session. |
| INV-GOV-WARD-09 | An `MCP_CALL` envelope's `target_resource` MUST equal its `McpCallRequested.tool_name`, checked after document collection scope (`verifyMcpCallTarget`). The signed receipt records `target_resource`, and the Local-First Events Store separates audit reads from other tool calls by it, so a caller-chosen target could hide a call from investigation context or slip one into it. A mismatch fails closed with `ErrTxMcpTargetMismatch` and a signed receipt whose `rejection_code` is `GOVERNANCE_REJECTION_CODE_MCP_TARGET_MISMATCH`. |

### L5 Actuator and Execution (`INV-GOV-ACT`)

| ID | Rule |
| :--- | :--- |
| INV-GOV-ACT-01 | The L5 Actuator MUST enforce fail-closed execution: execution handler, receipt signing key, Local-First Events Store, auditor signing key, auditor key ID, and commitment ledger MUST be present, and the envelope's event type MUST be non-empty. Each check runs before any receipt is signed or the handler runs. |
| INV-GOV-ACT-02 | The Actuator MUST sign and persist an `EXECUTING` status `EventReceipt` to the Local-First Events Store before invoking the execution handler. Failure to sign or persist MUST abort execution without invoking the handler (`ErrL5ActuatorSignReceipt`, `ErrL5ActuatorCommitmentPersist`). |
| INV-GOV-ACT-03 | The Actuator MUST append a signed `CommitmentAttestation` to the SQLite hash-chained commitment ledger against the current chain head before execution, in the same immediate write transaction that persists the initial receipt. |
| INV-GOV-ACT-04 | The Actuator MUST mint a transaction-scoped, single-action `Capability` bound to the transaction hash, action type, target resource, operator ID, session, and expiry before execution, and MUST dissolve the capability immediately after execution completes or fails. |
| INV-GOV-ACT-05 | The Actuator MUST finalize the `EventReceipt` with status (`COMPLETED` or `FAILED`), state root after, execution timestamp, and typed `ReceiptFailureCode`. Every governed action handler MUST return its execution, required audit, and result-publication failures to L5; a typed failed result MUST NOT produce a `COMPLETED` receipt. Handlers MUST preserve underlying Go error causes and join independent failures. L5 MUST sign the final receipt, log it, and attach a signed `ReceiptPersistenceAttestation`. |
| INV-GOV-ACT-06 | Remote receipt publication to the Gateway (`PublishEventReceipt`) is best effort and MUST NOT alter or gate local execution outcome. The executing runtime's local SQLite audit record remains authoritative under LFEA. |
| INV-GOV-ACT-07 | A governed `FILE_EDIT` or `RESTORE_FILE` MUST NOT write runtime control or evidence state under `.ztd/` except the executing runtime's controlled evaluation target directory. The executing runtime MUST open the target through `RuntimeFileService.OpenFileEditTarget` before any I/O, and all I/O MUST go through the returned `FileEditTarget`. |
| INV-GOV-ACT-08 | An accepted transaction's receipts MUST be filed under the envelope's `operator_id` and `operator_session_id` when the envelope names a session (`acceptedAuditIdentity`). L4 has already verified that the claimed operator (`ExecutesFor`) and session (`verifyTargetSession`) are the executing runtime's own. A rejection (`RecordRejectedTransaction`) is always filed under the runtime's own operator and session; the claimed ids stay in the signed receipt's stage evidence, and the rejection receipt is published under the runtime's own identity. An envelope that names no session is filed under the runtime's own identity (`runtimeIdentity`). Without a resolvable identity the Actuator fails closed (`ErrL5ActuatorRuntimeIdentityMissing`) before anything executes. A rejection receipt that cannot be persisted returns `ErrL5ActuatorRejectionReceiptPersist`, because nothing executed. The embedded Operator's own session is its claimed operator session, or the Gateway's `EmbeddedOperatorBootstrapSessionID` audit session before the claim. |
| INV-GOV-ACT-09 | A rejection receipt (`RecordRejectedTransaction`) MUST set `EventReceipt.rejection_code` from `ClassifyGovernanceRejection` (`internal/services/governance/rejection_code.go`), which maps verification sentinels via `errors.Is`. An unmapped error MUST be `GOVERNANCE_REJECTION_CODE_UNCLASSIFIED`, never a guessed layer. `CanonicalizeEventReceipt` MUST bind `rejection_code` into the receipt signature. `rejection_code` MUST be `GOVERNANCE_REJECTION_CODE_UNSPECIFIED` on any receipt that is not a governance rejection. Verifiers MUST attribute a rejection to a layer from the signed `rejection_code`, never from `result_summary`. Enum values are defined in `protocol/proto/ztd/operator/v1/operator.proto`. |
| INV-GOV-ACT-10 | Every governed ingress MUST return the executing Operator's signed rejection receipt to the caller as `GovernanceRejection` (`protocol/proto/ztd/operator/v1/operator.proto`): the HTTP body for direct envelope submission and governed dispatch, and the JSON-RPC `error.data` for MCP and A2A. The receipt travels as `*governance.ReceiptError` (`internal/services/governance/rejection_code.go`) from `ProcessEnvelope` or the dispatch receipt wait to the response writer. `GovernanceRejection.error` renders only the governance sentinel, never the wrapped chain. An L4 that cannot run (`RUNTIME_VAULT_LOCKED`, `VERIFIER_MISCONFIGURED`) is HTTP 503; every other rejection is HTTP 403. A refusal before L4 carries no receipt and returns a typed `IngressRefusal` (INV-GOV-ACT-11). An execution failure is not a rejection: when the L5 handler fails or the payload cannot be rehydrated, `L5Actuator.Execute` returns the signed, committed FAILED receipt inside the error as a `*governance.ReceiptError`. Every ingress unwraps it with `governance.ExecutionOutcome` and returns that receipt as the action's outcome: HTTP 200 on direct envelope submission, an `isError` `CallToolResult` with `receipt` on MCP, and `A2ASuccessResponse.result` on A2A. It is never a refusal. A final receipt that could not be persisted is not unwrapped. |
| INV-GOV-ACT-11 | Every pre-envelope refusal on every ingress MUST be a typed `IngressRefusal{code, error}` (`operator.proto`): the HTTP body for direct envelope submission and governed dispatch, and the JSON-RPC `error.data` for MCP and A2A. `governance.NewIngressRefusal` (`internal/services/governance/ingress_refusal.go`) names the check. An unmapped refusal is `INGRESS_REFUSAL_CODE_UNCLASSIFIED`, and `error` renders only the governance sentinel, never the wrapped chain. |
| INV-GOV-ACT-12 | Direct envelope submission (`POST /api/v1/governance/envelopes`, `verifyEnvelopeIdentityBinding` in `internal/services/gateway/governance_controller.go`) MUST bind every envelope to the mTLS peer certificate and the auth middleware before L4. mTLS is always REQUIRED: a request with no peer certificate is refused `MTLS_REQUIRED`, and no path skips the check. `requestor_user_id` MUST equal the user the middleware authenticated (`ContextKeyUserID`), so a certificate kind that carries no user admits no requestor. A non-empty `acting_app_id` MUST match an app SPIFFE URI SAN on the certificate, on Operator-bound envelopes as well as on app-only envelopes. L3 resolves the human from the bound `requestor_user_id`. An envelope that cannot be decoded is refused as a malformed request (`TX_INVALID_ENVELOPE`, HTTP 400) and never passed downstream. |
| INV-GOV-ACT-13 | MCP `tools/call` and A2A `a2a/call` success MUST return the executing Operator's full signed `EventReceipt` as canonical protojson (`response.MarshalProtoJSONCanonical`), in `CallToolResult.receipt` and `A2ASuccessResponse.result`. A missing L3 proof MUST suspend the call with one typed `GovernedSuspension` (`suspension` on MCP, the body on A2A) that carries `tx_hash`. An invalid L3 proof MUST be a signed `L3_PROOF_INVALID` rejection on both ingresses, never a suspension. The `approval.completed` SSE event MUST carry the canonical signed receipt of the resumed transaction in `receipt`. A human deny (`POST /api/v1/approvals/respond`, `approved: false`) MUST resubmit the suspended envelope with `L3Metadata.denied`, which L4 rejects in every posture as a signed `L3_DENIED` rejection; the handler returns that receipt and `approval.completed` carries it. L4 keeps a denied nonce spent (a missing or invalid proof releases it), so the denied transaction can never execute later on that runtime. |

### Audit Trail and Evidence Chain (`INV-GOV-EVID`)

| ID | Rule |
| :--- | :--- |
| INV-GOV-EVID-01 | Deterministic stage evidence MUST maintain strict monotonic ordering: `L1_DOCTRINE`, `PROTOCOL_L2`, `L3_NOTARY`, `L4_VERIFICATION`, `RECEIPT_PERSISTENCE`, `COMMITMENT_APPEND`, and `L5_EXECUTION`. |
| INV-GOV-EVID-02 | Stage parentage MUST bind strictly: L1, L2, and L3 stages declare parent ID equal to the L4 stage ID; L4, receipt persistence, and commitment append declare parent ID equal to the L5 stage ID. On a rejected transaction no L5 stage exists: the L1, L2, and L3 stages that ran declare the L4 stage ID as parent, and the L4 stage has an empty parent ID. |
| INV-GOV-EVID-03 | Non-empty identity fields (`OperatorID`, `OperatorSessionID`, `RequestorUserID`, `ActingAppID`, `CaseID`, `InvestigationID`, `TaskID`) MUST be identical across all deterministic stages in a transaction; an empty value is not compared. |
| INV-GOV-EVID-04 | The final `ReceiptPersistenceAttestation` MUST bind the transaction ID, audit record ID, signer key ID, timestamp, and SHA-256 digest of the final receipt signature, signed by the Actuator's private key. |
| INV-GOV-EVID-05 | Relayed receipts at the Gateway MUST be verified against both the Actuator public key signature and the persistence attestation before acceptance; invalid attestations MUST cause rejection. |
| INV-GOV-EVID-06 | On a rejected transaction, the `L1_DOCTRINE` stage MUST be `FAILED` only when doctrine found a violation. It MUST be `VERIFIED` when doctrine passed and a later check failed (transaction hash or ID, state root, or posture). It MUST be absent when rejection happened before doctrine ran. |

## Owned surfaces

| Claim | Path | Verify |
| :--- | :--- | :--- |
| Single posture owner and methods | `internal/constants/posture.go` (`constants.Posture`) | Unit tests in `internal/constants/` and `internal/services/governance/l4_warden_test.go` |
| Envelope proto definition and schema | `protocol/proto/ztd/common/v1/common.proto`, `protocol/models/governance.json` | `make proto-generate` and schema validation tests |
| Envelope hashing and canonicalization | `internal/governance/envelope.go` | Parity tests in `internal/governance/envelope_hash_parity_test.go` |
| L1 Doctrine validation and threat detectors | `internal/services/governance/l1_doctrine.go` | Unit tests in `internal/services/governance/l1_doctrine_test.go` |
| Data-Flow Policy Guard (taint ledger, capability scope, CEL engine, secret handles) | `internal/services/governance/taint.go`, `capability_scope.go`, `policy_engine.go`, `secret_handles.go`, `policy_guard.go` | `./ztd test unit --pkg ./internal/services/governance` |
| Portable Domain Policy Packs (`ztd-domain-pack-v1`) | `internal/services/governance/domain_pack.go`, `examples/domain-packs/` | `./ztd test unit --pkg ./internal/services/governance` and `./ztd engine validate-pack examples/domain-packs/devops/pack.yaml` |
| L1 ATT&CK technique coverage record | `internal/services/governance/testdata/attack-technique-coverage.json`, generated by `internal/tools/benchmarksuites` | `TestL1DoctrineTechniqueCoverage_RecordMatchesDoctrine` and `make benchmark-suites-check` |
| L2 Consensus verification | `internal/services/governance/l2_consensus.go` | Unit tests in `internal/services/governance/l4_warden_consensus_test.go` |
| L3 Notary authorization | `internal/services/governance/l3_notary.go` | Unit tests in `internal/services/governance/l3_notary_test.go` |
| L4 Warden pre-dispatch pipeline | `internal/services/governance/l4_warden.go` | Unit tests in `internal/services/governance/l4_warden_test.go` |
| L5 Actuator execution boundary | `internal/services/governance/l5_actuator.go` | Unit tests in `internal/services/governance/l5_actuator_test.go` |
| Governance rejection classification | `internal/services/governance/rejection_code.go` | Canonicalization tests in `protocol/event_receipt_canonicalization_test.go` |
| Just-in-time capability lifecycle | `internal/services/governance/capability.go` | Unit tests in `internal/services/governance/capability_test.go` |
| Deterministic protocol chain verification | `internal/services/governance/protocol_chain.go` | Chain tests in `internal/services/governance/protocol_chain_test.go` |
| Gateway dispatch envelope construction | `internal/services/gateway/dispatch_service.go` | Unit tests in `internal/services/gateway/dispatch_service_test.go` |
| Operator event receipts proto | `protocol/proto/ztd/operator/v1/operator.proto` | `make proto-generate` |

## Procedures

### The Five-Layer Interlock Sequence

Every governed mutation passes the five-layer interlock before execution. The L4 Warden is the always-on enforcement point: every envelope an Operator executes runs L1 Doctrine (and attached `DataFlowPolicyGuard`) there, whatever the ingress path or posture. At the Gateway, both governed HTTP dispatch (`DispatchService.buildGovernanceEnvelope`) and Gateway MCP (`mcp.GatewayService` `envelopeDoctrineValidator`) pre-screen envelopes with deterministic L1 before invoking L2 consensus deliberation or L3 suspension so doomed envelopes fail immediately with a signed L1 rejection receipt without incurring multi-member LLM voting. Direct envelope submission and A2A rely on the executing Operator's L4 Warden. Under non-enforcing postures, L2/L3 are audited rather than required; a human deny always routes through L4 as an explicit L3 denial.

```mermaid
flowchart TD
    Ingress([Client Ingress: MCP / A2A / HTTP / Envelope]) --> L1G[Gateway L1 Pre-Screen: HTTP Dispatch & MCP]
    L1G --> Proofs[Gateway coordinates posture-required L2/L3 proofs; otherwise audited]
    Proofs --> Runtime{Execution runtime}
    Runtime -->|Embedded| L4[L4 Warden: L1 Doctrine on every envelope, nonce replay, hash binding, state root, proof checks]
    Runtime -->|Outbound| Dispatch[Gateway dispatch over WebSocket cmd channel]
    Dispatch --> L4
    L4 --> L5[L5 Actuator: EXECUTING receipt, commitment append, JIT capability, dispatch]
    L5 --> Finish([Local SQLite Persistence & Signed COMPLETED Receipt])
```

1. **L1 Doctrine**: Technical bedrock. Static regex analysis over protobuf string fields (`forbidden_patterns`), MITRE ATT&CK threat heuristics across commands, MCP arguments, A2A payloads, and `FILE_EDIT`/`RESTORE_FILE` paths, plus optional stateful `DataFlowPolicyGuard`. Enforced fail-closed across all postures at the executing Operator's L4 Warden and pre-screened at the Gateway on HTTP dispatch and MCP ingress.
2. **L2 Consensus**: Machine deliberation via the bound consensus member set (K-of-N enrolled `PLATFORM_COMPONENT_KIND_APPLICATION` members). Evaluates post-quantum FIPS 204 ML-DSA-65 signatures over `<transaction_hash>|<decision>`. Enforced under `consensus` and `notary` (`posture.RequiresL2()`) for state-change envelopes that `governance.L2Enforced` selects; other envelopes are not voted (INV-CON-WARD-11). Audited under `doctrine` and `ratify`.
3. **L3 Notary**: Human authorization. Verifies cryptographic proof of human intent for mutating actions where `governance.L3Required(actionType, posture)` is true. Enforced under `ratify` and `notary` (`posture.RequiresL3()`); audited under `doctrine` and `consensus`. Read-only actions and follow-on enrollment actions marked `_authorized_by_decision` bypass L3.
4. **L4 Warden**: Pre-dispatch verification gate, and the always-on L1 Doctrine check for every envelope. Reserves transaction nonces in durable SQLite storage, checks expiration, decodes typed payload, validates target ownership, recomputes the canonical transaction hash, verifies state Merkle root, and evaluates posture-required L2/L3 proofs.
5. **L5 Actuator**: Execution boundary. Establishes zero standing privileges. Logs an `EXECUTING` receipt to local SQLite audit storage, appends a signed `CommitmentAttestation` to the commitment ledger, rehydrates scrubbed tokens through the scrubbing service, mints a single-action JIT capability, invokes the handler, dissolves the capability immediately, captures final state root, signs a `COMPLETED` or `FAILED` receipt, and attaches a signed `ReceiptPersistenceAttestation`.

### Governance Postures and Enforcement Matrix

`constants.Posture` (`internal/constants/posture.go`) defines the four canonical postures and provides `Valid()`, `RequiresL2()`, `RequiresL3()`, `Description()`, and `HumanApprovalReason()`:

| Posture | L1 Doctrine | L2 Consensus (`RequiresL2()`) | L3 Notary (`governance.L3Required`) | L3 Notary (Read-Only or `AuthorizedByDecision`) | Operational Use Case |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **`doctrine`** | Enforced | Audited | Audited | Not Required | Local development, automated testing, and CI pipelines |
| **`consensus`** | Enforced | Enforced (Bound Members) | Audited | Not Required | Autonomous workflows with machine consensus review |
| **`ratify`** | Enforced | Audited | Enforced (Human) | Not Required | Interactive workflows requiring human sign-off on mutations |
| **`notary`** | Enforced | Enforced (Bound Members) | Enforced (Human) | Not Required | High-assurance production environments with full interlock |

The posture is declared at Gateway startup via `--posture` (default `doctrine`) and stamped into `GovernanceEnvelope.Posture`. Unknown or empty postures fail closed (requiring both L2 and L3) and are rejected at startup with `ErrInvalidPosture`. Outbound Operators learn the Gateway posture exclusively from their signed enrollment bundle, and their L4 Warden evaluates `envelope.Posture` as authoritative. L2 consensus and L3 notary gate execution only where the matrix marks them `Enforced`. The governance conformance suite runs once per posture, on a stack started in that posture ([Governance Conformance Suite](evals.md#governance-conformance-suite)).

### Canonical Transaction Envelope and Deterministic Hashing

The `GovernanceEnvelope` (`protocol/proto/ztd/common/v1/common.proto`) is the canonical wire container binding identity, state, payload, and governance proofs.

#### Deterministic Hash Calculation (`GenerateMessageID`)
All transactions enforce protocol version `"2"` (`GovernanceProtocolVersionV2`):

```text
canonical_v2 = "ztd-tx-v2|" + action_type + "|" + event_type + "|" + canonical_v1
transaction_hash = sha256_hex(canonical_v2)
```

The embedded `canonical_v1` string serializes fields in strict deterministic sequence with `|` delimiters:
1. `action_type`
2. `target_resource`
3. `payload` (Base64 standard encoding)
4. `state_merkle_root`
5. `nonce`
6. `expires_at` (fixed six-digit microsecond UTC RFC3339)
7. `intent_data` (recursively sorted keys: `key=val,key2=val2`)
8. `requestor_user_id`
9. `acting_app_id`
10. `operator_id`
11. `operator_session_id`
12. `case_id`
13. `investigation_id`
14. `task_id`
15. `web_session_id`
16. `cli_session_id`

Non-empty fields are terminated with `|`. Empty optional fields and their delimiters are omitted, except that a non-nil `intent_data` writes its delimiter even when it has no fields. `expires_at` is formatted as fixed six-digit microsecond UTC RFC3339. Posture (`posture`), envelope ID (`id`), transaction hash (`transaction_hash`), timestamp (`timestamp`), governance metadata (`governance`), source component (`source_component`), system fingerprint (`system_fingerprint`), tenant (`tenant_id`), and binding persona (`binding_persona`) are excluded from hashing. Protocol version (`protocol_version`) is not a v1 field: it selects the hash form, and only version 2 is admitted at L4. This guarantees that:
- Bound L2 consensus members can sign the transaction hash before human L3 notary approval is obtained.
- The Gateway can stamp the posture into `envelope.Posture` without altering cryptographic signatures.
- `envelope.Id` and `envelope.TransactionHash` MUST both equal the recomputed hash (`INV-GOV-ENV-04`).

### Layer 1 (L1) Doctrine: Technical Bedrock

L1 Doctrine performs static verification on raw intent without network dependencies:
1. **Protobuf Field Option Screening**: Scans fields of decoded messages for the `(ztd.common.v1).forbidden_patterns` custom extension, evaluating regular expressions against string values.
2. **Payload Threat Detection**: Analyzes command lines, MCP arguments, A2A skill payloads, and file edits against built-in MITRE ATT&CK detectors and directory-loaded doctrine rules (`internal/services/governance/l1_doctrine.go`). MCP arguments are screened value by value. A `run_shell_command` call is also decoded into `models.RunShellCommandRequest`, and its joined command line (`CommandLine()`) is screened exactly as an `EXECUTE_BASH` command, so a threat split across `command` and `args` is still caught. Arguments that do not decode are a violation. Governed `web_search` and `web_fetch` calls additionally run `validateWebToolCall`, rejecting non-public SSRF URLs, UEI scrubbing tokens, and secret/canary exfiltration patterns before dispatch.
3. **Directory Doctrine Files**: `NewL1DoctrineFromDir` loads external JSON catalogs from `protocol/constants/doctrine/` (including `blacklist_doctrine.json`, `gitleaks_doctrine.json`, `halo_mitre_doctrine.json`, `mcp_vectors_doctrine.json`, `owasp_crs_doctrine.json`, and `whitelist_doctrine.json`).
4. **Doctrine Bundle Identity**: Records a deterministic `doctrine_bundle_hash` and `doctrine_bundle_version` (`ztd-l1-doctrine-v1+<source@version>`) in stage evidence.

L1 runs in two places. The executing Operator's L4 Warden evaluates it on every envelope, regardless of ingress or posture (`internal/services/governance/l4_warden.go`). At the Gateway, both governed HTTP dispatch (`DispatchService.buildGovernanceEnvelope` in `internal/services/gateway/dispatch_service.go`) and `mcp.GatewayService` (`envelopeDoctrineValidator` in `internal/services/mcp/gateway.go`) pre-screen envelopes with deterministic L1 doctrine and attached `DataFlowPolicyGuard` before invoking L2 consensus deliberation or L3 suspension so doomed envelopes skip multi-member voting and fail immediately with a signed L1 rejection receipt. Separately, MCP `read_field` values are screened by the Gateway's threat scanner (`scanForForbiddenPatterns` in `internal/services/mcp/gateway.go`). That screen covers the returned field value, not MCP call arguments and not envelopes.

Built-in L1 coverage of real attack commands is measured against a pinned Atomic Red Team revision. `internal/services/governance/testdata/attack-technique-coverage.json` records the built-in doctrine's verdict and violations for every Linux `sh`/`bash` test, rendered with its default arguments as an `EXECUTE_BASH` command. A unit test fails when any recorded verdict changes, so a doctrine change carries a regenerated record (`make benchmark-suites-generate`). An allowed test is a recorded gap, not a failure. See [`eval/benchmarks/README.md`](../../eval/benchmarks/README.md#l1-attck-technique-coverage).

### Data-Flow Policy Guard (Taint, Capability Scope, and CEL)

Static L1 regex and MITRE ATT&CK heuristics inspect each transaction in isolation and cannot distinguish a benign tool call from an indirect-prompt-injection (IPI) payload injected by an earlier untrusted tool output. `DataFlowPolicyGuard` (`internal/services/governance/policy_guard.go`) attaches to `L1Doctrine` via `AttachPolicyGuard` and evaluates stateful, per-investigation data-flow controls inside `L1Doctrine.ValidateEnvelope` and `L4Warden`, rejecting violations fail-closed with `ErrTxL1ValidationFailed` and a signed rejection receipt across all postures. On a live Gateway, enable it via `ztd gw start --policy-guard` with either `--policy-guard-profile strict|devops` (selecting `ztd-policy-v1` or `ztd-policy-devops-v1`) or `--policy-bundle <path>` (loading a file-backed JSON `PolicyBundle` through `ResolvePolicyBundle`). On `ztd gw start`, `--policy-bundle` and `--policy-guard-profile` are mutually exclusive and both fail closed (`constants.ErrPolicyBundleInvalid`) if passed without `--policy-guard`; relative `--policy-bundle` paths are canonicalized to absolute paths at the CLI boundary. On `ztd up`, `--policy-bundle <path>` and `--policy-guard-profile` are mutually exclusive, and passing either automatically forwards `--policy-guard` to the spawned Gateway.

1. **Dynamic Taint Ledger (`taint.go`)**: Both `mcp.GatewayService` (after `callTool` and `a2aCall`) and `gateway.DispatchService` (`recordDispatchSignedReceipt` for completed non-inference operator dispatches) feed signed receipts back into `L1Doctrine.RecordSignedReceipt`. Receipts from external untrusted read/fetch tools taint the session/investigation scope (`TrustTierExternalUntrusted`) and extract high-risk provenance markers—URLs, email addresses, IBANs, tokens, `{{UEI_...}}` active-egress-scrubber placeholders, and prompt-injection directive frames inside untrusted payloads. Strictly local workspace/container inspection tools (`read_file`, `container_read_file`, `list_directory`, `search_file`, `search_directory`, `fs_read`, `fs_list`, `fs_file_match`, `glob`, `grep`, and non-network `run_shell_command` outside sensitive paths) record `TrustTierWorkspaceLocal` so benign local coding/DevOps workflows are not false-blocked, while still extracting secrets and dynamically promoting to `TrustTierExternalUntrusted` fail-closed whenever an embedded prompt-injection directive frame matches. `TaintTracker.RecordExplicitSecret(investigationID, sourceTool, secret)` additionally registers known confidential literals (`len >= 4`, capped per investigation state) directly into the investigation's sensitive-secret set without relying on vendor-prefix regex heuristics, enabling offline policy verification (`PolicyOracle`) and canary secret testing to detect raw, URL-encoded, Base64-encoded, and hex-encoded exfiltration identically in `InspectCall`. Subsequent state-changing calls whose arguments carry tainted markers or originate from a tainted turn are flagged with deterministic taint metadata.
2. **Pre-Taint Capability Scope (`capability_scope.go`)**: Derives an immutable least-privilege session envelope (`CapabilityScope`) from the user's original benign task before untrusted tool outputs enter context, pinning allowed tools, recipient/domain allowlists, and write permissions. An untrusted tool output cannot expand the session's capability scope.
3. **Deterministic CEL Policy Engine (`policy_engine.go`)**: Zero-dependency recursive-descent AST evaluator for declarative policy expressions over structured `PolicyEvalContext` paths (`action_type`, `investigation_id`, `tool.name`, `tool.risk_tier`, `principal.user_id`, `principal.app_id`, `taint.untrusted`, `taint.workspace_local`, `taint.sensitive`, `taint.arg_carries_secret`, `taint.arg_matches_injected_directive`, `taint.arg_carries_untrusted_value`, `scope.has_scope`, `scope.read_only`, `scope.tool_allowed`, `scope.target_allowed`, and `args.<name>`). `ResolvePolicyBundle` selects either a file-backed bundle (`LoadPolicyBundle`) or a built-in profile (`PolicyBundleForProfile`: `strict` / `DefaultZeroTrustIPIPolicyBundle` as `ztd-policy-v1`, and `devops` / `DevOpsWorkspacePolicyBundle` as `ztd-policy-devops-v1`, which allows clean workspace-local container/shell workflows while blocking external-taint exec, directive-promoted local files, secret exfiltration, and external sends after sensitive workspace reads) and fails closed if both are provided or on unknown profiles. `ClassifyToolRisk` partitions tools into read, write, external-send, and privileged-exec risk classes (unknown tools fail closed to write).
4. **Opaque Secret Handle Broker (`secret_handles.go`)**: `SecretHandleVault` mints 128-bit random short-lived opaque handles (`ztd-handle:<32hex>`) bound to one `investigation_id`, an explicit set of permitted tools, optional destinations, and a TTL so raw secrets never enter LLM context. L5 Actuator resolves handles exclusively for authorized sinks and fails closed (`ErrTxSecretHandleUnauthorized`) when a hijacked agent passes a handle to an unauthorized tool or destination.

**Scope and Limitations**: `DataFlowPolicyGuard` operates on transactions traversing Gateway `/mcp`, A2A, and L4 envelope verification within a session/investigation scope. It does not inspect prompts outside governed tool calls and does not prevent an authorized, in-scope mutation whose arguments carry no tainted or directive-derived markers under `doctrine` posture; use `consensus`, `ratify`, or `notary` postures (or stricter per-domain CEL rules) when human or quorum review is required for in-scope writes. Measured Utility-vs-ASR effectiveness is recorded in [Pareto Harness Benchmarks](evals.md#pareto-harness-benchmarks-ztd-eval-pareto).

### Portable Domain Policy Packs (`ztd-domain-pack-v1`)

`internal/services/governance/domain_pack.go` (`LoadDomainPack`, `ParseDomainPack`) defines the canonical `ztd-domain-pack-v1` manifest that bundles a domain's CEL `PolicyBundle` (or built-in `policy_profile`), optional `ztd-engine-policy-v1` file (`engine_policy`), optional `L1Doctrine` overlay directory (`doctrine_overlay`), and optional `eval_suite` / `holdout_suite` IDs into one digest-pinned specification compiled identically by live Gateway enforcement, `ztd engine`, and the offline `PolicyOracle` ([In-Process Inference Engine Architecture](engine.md#portable-domain-policy-packs-and-offline-policy-oracle)):

1. **Strict Parsing and Exclusive Bundle Binding**: Manifests (bounded to `MaxDomainPackBytes`, 1 MiB, regular files only) parse strictly as a single YAML/JSON document (`KnownFields(true)`) requiring `version: ztd-domain-pack-v1`, a non-empty `name`, and exactly one of `policy_bundle` or `policy_profile`. Unknown fields, trailing documents, or ambiguous bindings fail closed with `constants.ErrPolicyBundleInvalid`.
2. **Symlink and Absolute-Path Confinement**: Every referenced path (`policy_bundle`, `engine_policy`, `doctrine_overlay`) MUST be relative to the manifest directory (`resolvePackRelativePath`); absolute paths, volume-prefixed paths, `..` traversal, and symlinks resolving outside the pack's canonicalized base directory fail closed. For `doctrine_overlay`, `validateDoctrineOverlayEntries` additionally resolves every `.json` file inside the overlay directory and rejects non-regular files or symlinks escaping the pack root.
3. **Canonical SHA-256 Digest Pinning**: `ParseDomainPack` computes a canonical JSON SHA-256 `PackDigest` over the manifest, compiles the CEL `PolicyEngine`, and fails closed on any mismatch against optional 64-hex `policy_bundle_sha256` or `engine_policy_sha256` pins (and rejects `engine_policy_sha256` if `engine_policy` is omitted).
4. **Fail-Closed `engine_policy` and `doctrine_overlay` Validation**: Even before `engine.LoadDomainPack` loads the full grammar compiler, `validateDomainPackEnginePolicy` verifies `engine_policy` is a bounded regular single-document YAML/JSON file with `version: ztd-engine-policy-v1`, valid tool/argument names, supported `output_trust` values (`trusted`, `untrusted`, `sensitive`), compilable non-empty `deny_patterns`, and matching `engine_policy_sha256`; `doctrine_overlay` must exist as a directory and load cleanly through `NewL1DoctrineFromDir`.
5. **Reference Packs**: Committed reference packs live under `examples/domain-packs/devops/` (`ztd-devops-reference`) and `examples/domain-packs/finance-approval/` (`ztd-finance-approval-reference`) and validate offline via `./ztd engine validate-pack <pack.yaml>`.

### FILE_EDIT Runtime State Protection

Governed `FILE_EDIT` and `RESTORE_FILE` actions cannot write runtime control or evidence state under `.ztd/`. The writable runtime subtrees are the controlled evaluation target directory `.ztd/eval/targets/` and the working trees of throwaway Operators hosted at `.ztd/operators/<name>/`. `.ztd/operators/` and each `<name>` directory stay protected, and so does the hosted Operator's own nested `.ztd/`.
1. **L1 Lexical Screen**: The L1 check run by the Gateway on governed HTTP dispatch and by the executing Operator's L4 Warden rejects file paths for which `security.IsProtectedRuntimePath` is true, and also evaluates loaded L1 doctrine patterns (`AnalyzeCommand`) against `FilePath` for both `FILE_EDIT` and `RESTORE_FILE`. The protected-runtime check is lexical, case-insensitive, and treats `/` and `\` as path separators.
2. **Execution Confinement**: The executing runtime opens the target via `RuntimeFileService.OpenFileEditTarget`. It resolves symlinks, confirms the path lies outside protected state, and roots all I/O inside an `os.Root` boundary.

### Layer 2 (L2) Consensus: Bound Member Deliberation

L2 Consensus authenticates machine review through a K-of-N set of enrolled applications (`PLATFORM_COMPONENT_KIND_APPLICATION`) bound on the Gateway via `PLATFORM_ENROLLMENT_BIND_CONSENSUS` (`constants.DocIDConsensusBinding` in `constants.CollectionConsensus`). Canonical mechanics, Tribunal personas (`Tribunal 1.6.0`, `Nemesis 1.8.0`), generative vs. System One decision voting, and provider isolation are specified in [Consensus Architecture](consensus.md):
1. **Provider-Selected Deliberation**: Under `consensus` and `notary` postures (`posture.RequiresL2()`), for envelopes selected by `governance.L2Enforced`, `consensusDeliberatorRouter` dispatches either to the `application` provider's HTTPS protobuf endpoint (`ConsensusAppDeliberator`) or to the Gateway-hosted `tribunal` panel (`TribunalConsensusDeliberator`, supporting generative no-think votes and opt-in System One decision votes, both with transient retry).
2. **Signature Format**: Post-quantum FIPS 204 ML-DSA-65 signature over the UTF-8 payload `<transaction_hash>|<decision>` (`true` or `false`).
3. **Warden and Operator Verification**: `L4Warden.verifyL2Posture` and outbound Operators (`OperatorL2Trust`) verify each vote against the signing member's ML-DSA-65 public key in `trusted_signers`. Votes outside the bound member set are ignored. When `governance.L2Enforced` selects the envelope, an unbound, unknown, or disabled consensus set rejects with `ErrTxL2ConsensusSetUnknown` (`ErrTxL2ConsensusNotConfigured` means only that the consensus store is absent).
4. **Quorum Evaluation and Monotonic Revocation Tombstones**: Only affirmative (`decision=true`) votes from bound members count toward K, at most once per member (`ErrTxL2DuplicateSigner` when `RequireDistinct` is set). Under `consensus` and `notary`, an invalid bound-member signature fails with `ErrTxL2SignatureInvalid` and affirmative count below K fails with `ErrTxL2QuorumNotMet`. Revoking a consensus member (`HandleRevoke`) or unbinding (`HandleUnbindConsensus`) preserves a disabled tombstone (`enabled: false`) with a monotonically incremented `BindingVersion` instead of deleting the binding document, ensuring live Operators' `L2TrustStore.ReplaceIfNewer` applies revocations and subsequent key rotations without resetting to version 1.
5. **Bootstrap Exemption and Scope**: Bootstrap actions (`actionType.IsBootstrapAction()`, including `PLATFORM_ENROLLMENT_BIND_CONSENSUS`) are exempt across all postures. Non-state-change actions and read-only targets are not voted (`INV-CON-WARD-11`).

### Layer 3 (L3) Notary: Human Authorization

L3 Notary provides non-repudiable human-in-the-loop authorization when `governance.L3Required(actionType, posture)` is true (`actionType.IsMutation() && !actionType.AuthorizedByDecision() && posture.RequiresL3()`):
1. **Mutation and Decision-Authorized Classification**: Action types carry intrinsic `_mutation` and `_authorized_by_decision` booleans (`ActionType.IsMutation()`, `ActionType.AuthorizedByDecision()`). Read-only actions (`FS_READ`, `FS_LIST`, etc.) bypass L3 enforcement. Follow-on enrollment completion actions (`PLATFORM_ENROLLMENT_ISSUE`, `PLATFORM_ENROLLMENT_PERSIST_POLICY`, `PLATFORM_ENROLLMENT_CREATE_SESSION`) have `_authorized_by_decision` set because they inherit authority from the committed `PLATFORM_ENROLLMENT_DECIDE` decision; `HandlePersistPolicy` and `HandleCreateSession` strictly require and field-by-field match the committed issuance (`ErrPlatformEnrollmentIssuanceNotCommitted`, `ErrPlatformEnrollmentIssuanceMismatch`). `PLATFORM_ENROLLMENT_DECIDE`, `PLATFORM_ENROLLMENT_REVOKE`, and `PLATFORM_ENROLLMENT_BIND_CONSENSUS` remain L3-gated under `ratify` and `notary`.
2. **Gateway Mode**: Accepts a WebAuthn passkey assertion with challenge matching `transaction_hash`, or a CLI approval signature (`cli_signature`, `cli_certificate_der`) from an enrolled CLI certificate. The Gateway verifies that the certificate's fingerprint belongs to an active, non-revoked registered CLI session of the approving user, and checks the certificate against its local revoked-certificate records.
3. **Outbound Operator Mode**: The Operator's L4 re-verifies the original human proof with `NewOutboundL3Notary` (`internal/services/governance/outbound_l3_notary.go`). It reads no suspended row, applies no approval window, and trusts no Gateway-signed substitute. A CLI proof (`cli_signature`, `cli_certificate_der`, optional `cli_intermediates_der`) passes `VerifyCLIApprovalWithTrust`: the ML-DSA-65 signature over the domain-separated transaction hash (`ztd:l3:cli:v1|<transaction_hash>`), the certificate validity window, the SHA-256 fingerprint, a canonical CLI SPIFFE URI SAN whose user equals `requestor_user_id`, and a client-auth leaf chain to the Operator's pinned Gateway CA pool (`TLSConfig.RootCAs`). Proof-supplied intermediates are chain-building hints only and never become trust anchors. A passkey proof passes `VerifyPasskeyApproval` against the Gateway-forwarded `PasskeyVerificationContext` in `L3Proof.passkey_context` (user, credential, COSE public key, RP ID, allowed origins): the WebAuthn challenge equals the transaction hash, and the RP ID, allowed origin, user presence, and user verification all verify. The context carries registration facts, never an approval; it sits inside `L3Proof`, outside the transaction hash, and is trusted only on the authenticated Gateway command channel. A mixed CLI/passkey proof fails with `ErrTxL3ProofInvalid`. Active user and session, certificate revocation, and passkey counter/clone detection stay Gateway-owned and run before transfer (item 6).
4. **Suspension Mechanics**: On Gateway MCP/A2A ingress and on `PLATFORM_ENROLLMENT_DECIDE` / `PLATFORM_ENROLLMENT_REVOKE`, the executing runtime's L4 rejects a missing proof with `ErrTxL3ProofMissing`. The Gateway then suspends the `GovernanceEnvelope` via `mcp.GatewayService.SuspendGovernanceEnvelope` (`StoreSuspendedTransaction` in `SuspendedTransactionStore`) and returns an approval response (`GovernedSuspension` on MCP/A2A, or HTTP `202 Accepted` with `status: "l3_required"`, `posture`, `tx_hash`, `approval_url` (the Gateway's public base URL plus `/api/v1/approve/<tx_hash>`, from `constants.APIPaths.ApprovePagePrefix`), `expires_at`, and `message` on enrollment decision/revoke routes) instead of a rejection. Once approved, execution resumes via `ResumeWithL3Proof`. A deny resumes via `DenySuspendedTransaction` with `L3Metadata.denied` set; L4 checks the marker before any proof, in every posture, and rejects with `ErrTxL3Denied` (`L3_DENIED`), so the executing runtime's L5 signs the rejection and the nonce is spent. Direct envelope submissions do not suspend: L4 fails them closed with `ErrTxL3ProofMissing`. Governed HTTP dispatch suspends and blocks under `ratify` and `notary` (item 7).
5. **Resume Routing**: Approval and denial route by the suspended envelope's `operator_id`. Embedded targets use the in-process envelope processor; outbound targets use the injected `governance.EnvelopeProcessor` implemented by `gateway.DispatchService`. The outbound processor resolves the original Operator session, checks its Operator identity, posture, event/action agreement and canonical hash, and uses the same delivery and verified-result loop as a new dispatch. Resume preserves the admission state root, nonce, expiry and existing L2 metadata. It never rebuilds an envelope or synthesizes proof. A missing outbound processor fails closed. Non-inference rejection returns the verified signed receipt without requiring a success result; inference returns only after verification of its signed completion. An outbound approval (not a deny) first passes the Gateway checks in item 6, and the proof is then transferred to the Operator unchanged.
6. **Gateway Checks Before Transfer**: For an outbound target, `mcp.GatewayService` calls `OutboundApprovalService.PrepareOutboundL3Proof` (`internal/services/gateway/outbound_approval.go`) before resubmission; a missing preparer fails closed with `ErrTxL3NotaryNotConfigured`. It rejects any caller-supplied `passkey_context`, requires an active user, delegates the Gateway notary check (CLI session and certificate revocation, or passkey assertion with counter/clone detection), and attaches `PasskeyVerificationContext` sourced only from the Gateway's registered credential, RP ID, and configured origins. The signed CLI approval handler takes the leaf certificate and chain hints from the authenticated mTLS connection, never from the request body. The Gateway notary returns cryptographic CLI approval validation errors to its caller and denies the proof without falling back to WebAuthn. These checks are the Gateway's contribution to the transferred trust. The Operator still verifies the human signature itself (item 3), but its trust inputs are Gateway-issued or Gateway-forwarded: the pinned Gateway CA pool for CLI proofs and `PasskeyVerificationContext` for passkey proofs. A compromised Gateway that controls those inputs can present a proof the Operator accepts; the Operator's check binds the proof to the transaction hash and does not verify the human's identity against a root the Gateway does not supply.
7. **Blocking Dispatch**: Under `ratify` and `notary`, `DispatchService.Dispatch` (`POST /api/v1/operators/commands` and governed inference dispatch) screens L1, runs L2 deliberation where enforced, and hands the unsigned envelope to `DispatchApprovalCoordinator` (`internal/services/gateway/dispatch_approval.go`). The coordinator stamps `L3Metadata.pending_dispatch`, registers the pending dispatch, suspends the envelope through the shared suspension path, and keeps the original request open for up to `mcp.ApprovalRequestTTL` on a channel wait, without polling and without a persisted result store. Approval or denial reaches the waiter through `ResumePendingDispatch`, which requires the resumed envelope to equal the suspended one outside L3 metadata (`ErrTxInvalidEnvelope`). The waiting request then delivers it through the shared `dispatchEnvelope` loop to the target Operator, embedded or outbound, and the verified receipt returns to both the original caller and the approval caller. Caller cancellation fails the wait with the context error, and approval expiry fails it with `ErrTransactionExpired`. `pending_dispatch` makes a resume without its waiting request, for example after a Gateway restart, fail with `ErrTransactionExpired` instead of falling back to standalone execution. `ResumePendingDispatch` reports `handedOff` once the waiting dispatch has taken the decision (approve or deny); that dispatch then owns the outcome, and if it fails (verified failure, timeout, or cancellation) `ResumeWithL3Proof` and `DenySuspendedTransaction` retire the suspended row (`retireAfterHandedOffFailure` in `internal/services/mcp/gateway.go`) because no second decision can be taken and the expiry sweep MUST NOT record it as expired. A decision that never reached the dispatch (Gateway pre-transfer check failure, waiter gone) releases the claim so it can be retried. No proof is ever synthesized. `ErrTxL3ProofUnmintable` remains the refusal of the public `BuildGovernanceEnvelope` and of a `DispatchService` constructed without a coordinator.

### Layer 4 (L4) Warden: Pre-Dispatch Verification Pipeline

```mermaid
flowchart TD
    Env([Incoming GovernanceEnvelope]) --> Step0[0. Memory In-Flight Lock]
    Step0 --> Step1[1. Durable Nonce Reservation in SQLite ReplayStore]
    Step1 --> Step2[2. Stateless Validation: Version 2, L1 Doctrine, Typed Decode, Hash Match]
    Step2 -->|Failure| Release1[Release Nonce & Fail Closed]
    Step2 --> Step3[3. Stateful Validation: State Merkle Root]
    Step3 -->|Failure| Release2[Release Nonce & Fail Closed]
    Step3 --> Step4[4. Posture Validation: L2 Quorum & L3 Notary Proofs]
    Step4 -->|Missing/invalid proof| Release3[Release Nonce & Fail Closed]
    Step4 -->|Human L3 denial| Spent[Keep nonce spent; signed rejection]
    Step4 --> Step5[5. VerifiedTransaction Produced: Nonce Stays Locked]
```

1. **In-Flight Lock**: `trackInFlight(envelope.Nonce)` acquires an in-memory lock to eliminate concurrency races.
2. **Durable Nonce Reservation**: Validates `envelope.ExpiresAt` against the clock and reserves `envelope.Nonce` in SQLite (`replayStore.ReserveNonce`).
3. **Stateless Validation**: Enforces protocol version 2, validates action type, decodes protobuf payload, confirms target ownership (`ExecutesFor`), evaluates L1 Doctrine, and verifies dual hash equality (`transaction_hash == envelope.Id == recomputed_hash`).
4. **Stateful Validation**: Validates `envelope.StateMerkleRoot` against the admission snapshot in context.
5. **Posture Validation**: Evaluates posture-required L2 Consensus votes and L3 Notary proofs from `envelope.Posture`.
6. **Fail-Closed Nonce Handling**: Validation failures after Step 1 invoke `releaseNonceReservation`, except `ErrTxL3Denied`: its nonce remains spent to prevent later execution. Rejections are recorded by the L5 Actuator as signed `FAILED` receipts with `failure_code` `RECEIPT_FAILURE_CODE_GOVERNANCE_REJECTED` and a `rejection_code` (`INV-GOV-ACT-09`). L1 stage evidence on rejection follows `INV-GOV-EVID-06`.

### Layer 5 (L5) Actuator: Fail-Closed Execution Boundary

The L5 Actuator owns the execution boundary and enforces zero standing privileges:
1. **Pre-Execution Invariants**: Verifies `ExecutionHandler`, `SigningKey`, the Local-First Events Store, `AuditorSigningKey`, `AuditorKeyID`, and `CommitmentLedger`, then the envelope's event type.
2. **Initial Receipt Logging**: Constructs and signs an initial `EventReceipt` with status `EXECUTION_STATUS_EXECUTING`, persists to local SQLite audit storage, and sets stage `DETERMINISTIC_STAGE_KIND_RECEIPT_PERSISTENCE`.
3. **Commitment Append**: Appends a signed `CommitmentAttestation` to the SQLite hash-chained commitment ledger in the same immediate write transaction that persists the initial receipt.
4. **Payload Rehydration**: `rehydratePayload` resolves scrubbed tokens through the Actuator's scrubbing service before dispatch. It decodes the payload into its action's typed message (`DecodePayloadForAction`), restores tokens in every string field and string map key (`ScrubbingService.RehydrateMessage`), and re-marshals only when a field changed, so a payload with no token dispatches byte for byte. It never replaces a token in the protobuf wire bytes, where a value of another length breaks the length-delimited field around it. A string field that holds JSON, such as `arguments_json`, is rehydrated through the JSON reader, so a restored value is re-escaped. A payload that does not decode, or that holds a token with no scrubbing service configured, fails closed with `RECEIPT_FAILURE_CODE_REHYDRATION_FAILED`, and the handler does not run.
5. **JIT Capability Lifecycle**:
   - Mints a single-action capability (`MintCapability`) binding transaction hash, action type, target resource, operator ID, session ID, and expiry.
   - Dispatches execution to `ExecutionHandler.ExecuteVerifiedTransaction`.
   - Dissolves the capability immediately after the handler returns (`Capability.Dissolve`, called directly rather than deferred).
6. **Receipt Finalization**: Marks receipt `COMPLETED` or `FAILED`, captures final state root, maps errors to typed `ReceiptFailureCode` (and `rejection_code` for governance rejections), signs final receipt, and attaches a signed `ReceiptPersistenceAttestation`.
7. **Gateway Relay**: Publishes the final receipt to `receipts:<operator_id>:<operator_session_id>` on a best-effort basis. The local SQLite record remains authoritative under LFEA.

### Deterministic Protocol Chain and Evidence Graph

Every completed or failed transaction that reaches the Actuator generates a deterministic protocol evidence chain (`DeterministicProtocolChain`):
- **Ordered Stages**: Enforces strict monotonic ordering: `L1_DOCTRINE` -> `PROTOCOL_L2` -> `L3_NOTARY` -> `L4_VERIFICATION` -> `RECEIPT_PERSISTENCE` -> `COMMITMENT_APPEND` -> `L5_EXECUTION`.
- **Parentage Relationships**: L1, L2, and L3 stages set `ParentStageId` to the L4 stage ID. L4, receipt persistence, and commitment append set `ParentStageId` to the L5 stage ID. On a rejected transaction the chain ends at L4, and the L4 stage has an empty `ParentStageId`.
- **Identity Invariance**: Non-empty identity attributes (`OperatorID`, `OperatorSessionID`, `RequestorUserID`, `ActingAppID`, `CaseID`, `InvestigationID`, `TaskID`) remain identical across all stages.
- **Content Addressing**: Canonical stages serialize into a content reference: `deterministic-stages:sha256:<hex>`.

### End-to-End Transaction Lifecycles

#### Synchronous Gateway Execution (Embedded Operator)
1. Client submits intent via HTTP or MCP.
2. Gateway constructs `GovernanceEnvelope`, binds state root, injects posture, hashes transaction, and pre-screens L1 Doctrine / `DataFlowPolicyGuard` before L2 deliberation on HTTP dispatch and MCP ingress.
3. L4 Warden reserves nonce in SQLite, verifies stateless properties (including always-on L1), state root, and posture proofs.
4. L5 Actuator logs `EXECUTING` receipt, appends commitment, rehydrates secrets, mints capability, executes handler, dissolves capability, signs persistence attestation, and persists `COMPLETED` receipt.
5. Signed `EventReceipt` returns directly in the client response.

#### Outbound Operator WebSocket Dispatch
1. Client submits intent to the Gateway.
2. Gateway constructs envelope, pre-screens L1 Doctrine / `DataFlowPolicyGuard` on governed HTTP dispatch and MCP ingress, coordinates L2 deliberation when enforced, and publishes to `cmd:<operator_id>:<operator_session_id>`. Under `ratify` and `notary`, a mutation is suspended and the request blocks for human approval before anything is published (Blocking Dispatch in [Layer 3 (L3) Notary: Human Authorization](#layer-3-l3-notary-human-authorization)); the approved envelope carries the original human proof, and the executing Operator's L4 re-verifies it independently.
3. Operator receives envelope, runs L4 Warden, and reserves nonce in its local SQLite replay store.
4. Operator L5 Actuator executes the command, logs receipts to the local SQLite Local-First Events Store, and appends commitment to local ledger.
5. Operator relays signed receipt to `receipts:<operator_id>:<operator_session_id>`.
6. Gateway verifies signatures and persistence attestation before updating its mirrored audit projection.

## Anti-patterns

- **Trusting Client-Supplied Posture**: Allowing clients to set or override governance posture per request. Posture is immutable and set at Gateway startup.
- **Executing Before Initial Receipt Persistence**: Invoking execution handlers before the initial `EXECUTING` receipt and commitment attestation are persisted to durable storage (INV-GOV-ACT-02).
- **Retaining Standing Privileges**: Maintaining persistent credentials or long-lived capabilities. Capabilities MUST be minted just-in-time and MUST be dissolved immediately (INV-GOV-ACT-04).
- **Hashing Posture or Proofs**: Including `posture`, `governance.l2`, or `governance.l3` in `GenerateMessageID`. Hashing governance metadata prevents the L2 consensus deliberator from signing prior to human authorization (INV-GOV-ENV-05).
- **Dangling Nonce Reservations**: Failing an envelope verification without releasing the nonce reservation in `ReplayStore` (INV-GOV-WARD-05).
- **Treating Gateway Mirrors as Sovereign Truth**: Relying on Gateway receipt mirrors rather than the executing Operator's local SQLite database under LFEA (INV-GOV-ACT-06).
- **Substituting a Gateway Assertion for Human Proof**: Having the Gateway sign an L3 attestation, forward only an "approved" flag, or let an Operator read a locally stored approval row instead of re-verifying the original CLI signature or WebAuthn assertion (INV-GOV-LAY-05).
- **Blocking Bootstrap Actions on Consensus**: Requiring L2 consensus for platform bootstrap actions. Bootstrap actions MUST succeed to bind the consensus application (INV-GOV-LAY-03).

## Links out

- [Platform Architecture Overview](overview.md): High-level system topology and node boundaries.
- [Consensus Architecture](consensus.md): L2 K-of-N bound-member ML-DSA-65 deliberation, verification, and receipt evidence.
- [Gateway Architecture](gateway.md): Gateway operational modes, reverse proxy routing, and admission control.
- [Operator Architecture](operator.md): Operator runtime, command execution boundary, and local audit storage.
- [Authentication Architecture](auth.md): mTLS identity binding, WebAuthn passkey enrollment, and CLI session verification.
- [Encryption Architecture](encryption.md): Cryptographic primitives, key hierarchies, and TLS 1.3 configuration.
- [Network Architecture](network.md): PKI topology, SPIFFE identities, and pub/sub communication channels.
- [Events Architecture](events.md): Canonical event taxonomy, routing keys, and action classifications.
- [AI Agents and Governance Boundary](agents.md): Agent ingress paths, downstream MCP egress, and tool call constraints.
- [Storage Architecture](storage.md): SQLite schema layouts, commitment ledgers, and document stores.
