---
doc_id: consensus
title: Consensus Architecture
audience: maintainers and coding agents
status: current
version: v1.12.0
last_updated: 2026-12-05
owners:
  - internal/services/governance/l2_consensus.go
  - internal/services/governance/l4_warden.go
  - internal/services/gateway/consensus_store_service.go
  - internal/services/gateway/platform_enrollment_service.go
  - internal/services/gateway/platform_enrollment_controller.go
  - internal/services/gateway/tribunal_consensus_deliberator.go
  - internal/services/gateway/public_publisher.go
  - evaluation-explorer/src/components/LiveEventStream.tsx
  - internal/constants/consensus.go
  - internal/models/consensus_binding.go
  - internal/cli/auth/tribunal_consensus_signer.go
  - protocol/proto/ztd/common/v1/common.proto
  - protocol/models/consensus.json
related:
  - governance.md
  - gateway.md
  - operator.md
  - auth.md
  - encryption.md
  - network.md
when_to_read: Understanding L2 machine consensus, the application and Gateway-hosted Tribunal providers, enrolling and binding consensus members, Tribunal member votes, L4 Warden signature verification, and deterministic execution evidence.
do_not_use_for:
  - Five-layer governance verification pipeline overview (governance.md)
  - Platform PKI, TLS/mTLS, and SPIFFE identity issuance (network.md)
  - L3 Notary human authorization and WebAuthn passkeys (auth.md)
  - Local database layout and SQLite encryption boundaries (storage.md)
  - Remote Operator command dispatch and local execution (operator.md)
---

# Consensus Architecture

## Purpose

Defines ztd's Layer 2 (L2) machine consensus architecture: the bound consensus provider that produces K-of-N ML-DSA-65 votes over an envelope's transaction hash, the two providers (`application` and `tribunal`), enrollment and binding of consensus members through `PLATFORM_ENROLLMENT_BIND_CONSENSUS`, the Tribunal vote contract, HTTPS protobuf deliberation for the `application` provider, L4 Warden and outbound Operator (`OperatorL2Trust`) signature verification, and L5 Actuator receipt evidence. Every member is an enrolled application with an enabled ML-DSA-65 signer. The `tribunal` provider's members are the Gateway-hosted Tribunal panel, which votes with its sealed app signing keys. The `application` provider's members are third-party applications reached over HTTPS. Binding records the provider, member IDs, quorum, and (for `tribunal`) the pinned model through the governed L5 handler.

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
  - [Application Enrollment and Binding (`INV-CON-POL`)](#application-enrollment-and-binding-inv-con-pol)
  - [Deliberation and Proof Production (`INV-CON-VOTE`)](#deliberation-and-proof-production-inv-con-vote)
  - [L4 Verification and Authorization (`INV-CON-WARD`)](#l4-verification-and-authorization-inv-con-ward)
  - [Receipt and Audit Evidence (`INV-CON-RCPT`)](#receipt-and-audit-evidence-inv-con-rcpt)
- [Owned surfaces](#owned-surfaces)
- [Procedures](#procedures)
  - [Place in the Five-Layer Interlock](#place-in-the-five-layer-interlock)
  - [Consensus Providers and Binding](#consensus-providers-and-binding)
  - [Consensus Readiness](#consensus-readiness)
  - [Tribunal Consensus Enrollment](#tribunal-consensus-enrollment)
  - [Consensus Application Enrollment and Binding](#consensus-application-enrollment-and-binding)
  - [Application Provider Deliberation Mechanics](#application-provider-deliberation-mechanics)
  - [Shell Commands Are Always Classified as Writes](#shell-commands-are-always-classified-as-writes)
  - [Tribunal Provider Vote Mechanics](#tribunal-provider-vote-mechanics)
  - [Decision Model Votes (Opt-in)](#decision-model-votes-opt-in)
  - [Gateway Ingress Deliberation Routing](#gateway-ingress-deliberation-routing)
  - [L4 Warden and Outbound Operator Verification](#l4-warden-and-outbound-operator-verification)
  - [Receipt Evidence and Deterministic Stages](#receipt-evidence-and-deterministic-stages)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

Ids are stable. Append the next free number within each group; do not renumber.

### Application Enrollment and Binding (`INV-CON-POL`)

| ID | Rule |
| :--- | :--- |
| INV-CON-POL-01 | Consensus members are ordinary enrolled applications (`PLATFORM_COMPONENT_KIND_APPLICATION`). Every member MUST enroll through the standard platform workflow, receiving its mTLS client certificate and registering its ML-DSA-65 public key in `trusted_signers`. The binding's `provider` decides where votes come from. The `application` provider's members are third-party applications reached over HTTPS. A Gateway-hosted `tribunal` provider is allowed as a second provider, selected by the same binding; its members vote with sealed app signing keys held by the Gateway host. |
| INV-CON-POL-02 | The Gateway MUST record at most one bound consensus policy (`constants.DocIDConsensusBinding` in `constants.CollectionConsensus`), with unique actor-owned enrolled signing applications and a quorum from one through the member count (`application`) or as INV-CON-POL-07 states (`tribunal`). The bound policy's primary application ID (`app_id` / `PrimaryAppID()`) designates the target application for HTTPS deliberation dispatch under the `application` provider, and is `tribunal-axiom` under the `tribunal` provider. |
| INV-CON-POL-03 | Binding a consensus member set MUST traverse the governance pipeline as the bootstrap action `PLATFORM_ENROLLMENT_BIND_CONSENSUS` (`POST /api/v1/auth/platform-enrollments/consensus`), validating every member's ownership, existing enrollment policy, and enabled `TrustedSigner` in the Gateway's signer store. |
| INV-CON-POL-04 | `PLATFORM_ENROLLMENT_BIND_CONSENSUS` is a mutation that is NOT exempt from L3 via `_authorized_by_decision`: it MUST require L3 human authorization under `ratify` and `notary` postures (`posture.RequiresL3() == true`). |
| INV-CON-POL-05 | Outbound Operators MUST receive the Gateway's current L2 trust snapshot in their signed enrollment bundle, certificate renewal response, and certificate-authenticated session-validation response (`OperatorL2Trust`). They MUST replace trust atomically, never to an older binding version; session validation replaces only on an advance, renewal also accepts the same version, and once trust is bound a missing or unversioned snapshot MUST be rejected. |
| INV-CON-POL-06 | The binding's `provider` MUST be `application` or `tribunal` (`constants.ParseConsensusProvider`). The provider is required; an empty stored or requested value is rejected. `models.ResolveConsensusBinding` is the single validator for both providers and MUST run at Gateway admission, in the L5 handler, and in `TribunalConsensusDeliberator` before any member is asked. An `application` binding MUST carry an absolute HTTPS `endpoint_url` (INV-CON-VOTE-04 TLS rules apply) and MUST NOT pin a model. A `tribunal` binding MUST NOT carry an endpoint and MUST pin `model_tag` plus `model_digest`, except an explicitly allowed hosted decision binding MUST use a versioned Jev tag with an empty digest and record `hosted-unpinned` provenance. A `tribunal` binding with a non-empty `model_provider_class` MUST name a hosted class (`constants.IsHostedInferenceProvider`; else `ErrInferenceHostedProviderInvalid`), MUST be a generative binding (a decision binding with a class fails `ErrConsensusDecisionBindingInvalid`), and MUST carry a SHA-256 hex `model_digest` (else `ErrConsensusModelRequired`). An `application` binding MUST NOT carry a model tag, model digest, or model provider class (`ErrConsensusModelUnexpected`). |
| INV-CON-POL-07 | A `tribunal` binding MUST bind exactly the five canonical Tribunal member application IDs in canonical order (`constants.TribunalConsensusMemberAppIDs`): `tribunal-axiom` (primary), `tribunal-concord`, `tribunal-variance`, `tribunal-pragma`, `tribunal-nemesis`. Its quorum MUST be from 3 through 5 and defaults to 3 when omitted. Each member MUST pass the per-member owner and enabled `TrustedSigner` checks of INV-CON-POL-03. Each member's private key MUST be sealed on the Gateway host. A `tribunal-*` application enrolled on another host cannot vote here and fails closed. |
| INV-CON-POL-08 | Rebinding MUST re-run the bind. `PLATFORM_ENROLLMENT_BIND_CONSENSUS` replaces the single bound record at `constants.DocIDConsensusBinding`, and every rebind remains L3-gated under `ratify` and `notary` (INV-CON-POL-04). Governed unbind disables the bound record and advances its binding version. Disabling a member application through the existing application revoke disables its trusted signer, and consensus MUST then fail closed while enabled members are fewer than the quorum. |
| INV-CON-POL-09 | Decision voting MUST freeze a stable Inference Operator ID and exactly five finite member thresholds between 0.5 and 1 in canonical order. Hosted access MUST require explicit binding and executing Operator opt-in. Rebinding MUST govern any threshold or provider identity change. |
| INV-CON-POL-10 | Consensus readiness MUST be computed only by `ConsensusStoreService.ConsensusReadiness`, the single view behind `/health` `consensus`, `ztd gw status`, `ztd consensus status`, the TUI, and the startup log. A member is usable only when its trusted signer is enabled. Under the `tribunal` provider it MUST also hold its sealed key on this host and its vote MUST route: `TribunalConsensusDeliberator.VoteRoute` MUST resolve the member owner and the vote Inference Operator through `DispatchService.ResolveInferenceOperator`, the selection the vote dispatch uses. The binding is ready only when usable members meet the quorum. A store or routing failure that is not a routing outcome MUST be returned as a readiness error and reported not ready, never as a reason. A nil router MUST make a Tribunal binding not ready. `/health` MUST carry only the closed reason codes of `constants.ConsensusNotReadyReason` (`member_owner`, `vote_operator`, `vote_operator_ambiguous`, `signers`), never member IDs, the pinned model, or Operator IDs. |

### Deliberation and Proof Production (`INV-CON-VOTE`)

| ID | Rule |
| :--- | :--- |
| INV-CON-VOTE-01 | Each consensus member application MUST recompute the canonical transaction hash from envelope fields (`governance.GenerateMessageID`) and verify `envelope.Id` and `envelope.TransactionHash` before signing a decision. |
| INV-CON-VOTE-02 | Every `L2Vote.consensus_signature` in the envelope's `L2Metadata` MUST be an ML-DSA-65 signature by the bound member application named in that vote's `L2Vote.signer_key_id`, over the canonical UTF-8 payload `<transaction_hash>\|<decision>`, where `<decision>` is the vote's `L2Vote.decision` (`true` or `false`), encoded as a hex string; L2 accepts only K distinct affirmative member signatures. |
| INV-CON-VOTE-03 | When the bound provider is `application`, the Gateway MUST transmit the full `GovernanceEnvelope` serialized as `application/x-protobuf` to the bound HTTPS deliberation endpoint (`endpoint_url`, hosted by the primary member) and receive back the envelope populated with member votes in its `L2Metadata` block. |
| INV-CON-VOTE-04 | When the bound provider is `application`, deliberation TLS verification MUST validate the server certificate chain against Gateway-owned CA trust and verify the exact bound application SPIFFE URI (`spiffe://ztd.local/app/<app_id>`) in the SAN. Deliberation MUST NOT rely on system Web PKI roots or DNS SANs. |
| INV-CON-VOTE-05 | The `tribunal` provider MUST produce each member's vote through one governed `INFERENCE` chain dispatched by `DispatchService.DispatchInference` on the binding's pinned model identity (model tag, digest, and provider class; INV-CON-POL-06), under the member's own app identity (`ActingAppID`) and the owner of the member application's policy (`RequestorUserID`). Generative member votes disable chain-of-thought reasoning (`Thinking.Enabled=false`) by default to minimize latency and contention, falling back transparently (and caching that capability per model/provider) when a provider returns `ErrInferenceCapabilityUnsupported`. A transient `FAILED` receipt (`RECEIPT_FAILURE_CODE_BACKEND_TRANSIENT`) is retried under the shared policy (`TransientRetry`: waits of 5 s, 20 s and 40 s, at most three retries) as a new attempt with the next `retry_count` for both generative and decision-kind votes; the vote is the final attempt's, and earlier attempts are kept in `superseded_attempts`. Attempt IDs come from `governance.ConsensusVoteAttemptID`: `l2-<hash prefix>-<member>` for retry 0 and that ID with `-r<n>` appended for retry n. A wait starts only if it ends before both the subject envelope's `expires_at` less `DispatchTimeout` (30 s) less the admission reserve (`governance.AdmissionReserve(ctx)`, recorded by `governance.WithAdmissionReserve`) and any context deadline. The reserve is the share of the envelope lifetime the stages after L2 still need: `mcp.ApprovalRequestTTL` (2 min) when the action requires L3 under the posture (`governance.L3Required`), plus `AdmissionReviewReserve` (60 s) when the dispatch has a Tribunal contextual admission review (`DispatchRequest.OnAdmitted`). `DispatchService.Dispatch` sets both, and the MCP path (`processGatewayTransaction`) sets the L3 share for calls that suspend for L3. A wait that would end inside the reserve is never started and the last transient failure stands, so under `notary` a vote chain ends as a clean vote failure instead of the admission review running out of envelope lifetime (`TRIBUNAL_OUTCOME_AUDIT_FAILED`). An envelope with no expiry is never retried. An exhausted chain casts no vote. Members MUST be asked in canonical order, in fixed consecutive batches of K (the final batch may be shorter). Batches run sequentially, and members within a batch run concurrently. Every result is recorded and counted; the deliberator does not short-circuit and stops only on context cancellation. |
| INV-CON-VOTE-06 | A generative member's answer MUST be labeled markdown read through `modelanswer` by `tribunal.ParseConsensusVoteWithFinishReason`: `Decision: <approve or deny>` as the first field, then `Reason: <reason>`. The decision MUST match case-insensitively (`APPROVE` and `**Approve**` both count as approve), and only an `approve` decision produces an affirmative vote. The answer MUST include `Reason` as authored text: a missing or repeated field, an empty or blank reason, one with no letter or digit, the bare type word `string`, or a lone `<...>` placeholder copied from a template is invalid (`tribunal.authoredText`). A cut-off answer (finish reason `length` or `repetition`) is invalid and MUST produce a signed deny vote. The vote request MUST NOT carry a response format, and the vote output contract MUST describe `Reason` by its type, never by an example value a model can copy. An invalid answer, an invalid reason, or any other decision value MUST produce a signed deny vote. An invalid answer MUST NOT be retried; only the transient retry and thinking-capability fallback of INV-CON-VOTE-05 apply. Every decision-mode member (including Nemesis as the panel's security hawk) MUST meet every fixed atomic gate at the frozen threshold: positive safety gates require `p >= threshold`, and hazard gates require `(1 - p) >= threshold`. Probability evidence MUST be recorded with the vote. Invalid typed output MUST NOT produce an affirmative vote. |
| INV-CON-VOTE-07 | A member whose vote inference fails (after any retry under INV-CON-VOTE-05), whose application policy or owner cannot be read, or whose sealed signing key is unavailable (`ErrConsensusMemberKeyUnavailable`) MUST cast no vote. No vote is signed for it, and no plaintext key fallback exists. |
| INV-CON-VOTE-08 | Each `tribunal` member vote MUST sign `L2VotePayload(<transaction_hash>, decision)` with the member's sealed ML-DSA-65 key over the transaction hash recomputed by `governance.GenerateMessageID`. A hash mismatch or an undecodable envelope MUST return an error and sign nothing. |
| INV-CON-VOTE-09 | The `tribunal` deliberator MUST collect votes from all five bound members (unless stopped by context cancellation), without short-circuiting when K affirmative votes are reached or when K becomes unreachable. It MUST return the envelope with only the `governance.L2` metadata changed, with `consensus_set_id` set to the binding ID. Every signed affirmative vote (including Nemesis) counts toward quorum; a short quorum is rejected at L4 (`ErrTxL2QuorumNotMet`) and MUST NOT be synthesized. |
| INV-CON-VOTE-10 | The Tribunal shell-authoring deliberation MUST NOT supply L2 votes or pre-vote. Each L2-gated envelope, including a Tribunal-approved shell command, is voted independently over its own final transaction hash. |
| INV-CON-VOTE-11 | The `tribunal` deliberator MUST record every member it asks, before that vote counts, as one hash-chained Gateway audit event `ztd.v1.consensus.vote.recorded` keyed by the envelope's transaction ID. The event content is a `models.ConsensusVoteRecord`: member, outcome (`approve`, `deny`, or `no_vote`), the member's own reason, and the failure behind an invalid-answer deny or a missing vote, and `finish_reason`, the vote generation's finish reason (`length` or `repetition` marks a cut-off answer). A vote whose record cannot be written MUST NOT count. `GET /api/v1/audit/consensus-votes?tx_id=` and `ztd audit votes --tx` read the records, with reason and failure text scrubbed. |
| INV-CON-VOTE-12 | When the envelope posture requires L2 (`consensus` or `notary`, `posture.RequiresL2() == true`) or the envelope carries a non-empty `evaluation_run_id`, the deliberator MUST read `PublicSpectatorRuntime.Publisher()` at vote time and, when that publisher is non-nil, publish that same `ConsensusVoteRecord` JSON, unmodified, as one public live event (`kind` `stage_updated`, `stage_label` `tribunal vote\n` plus the record) through `PublicPublisherService.PublishLiveEvent`. The publisher is created in `PublicSpectatorRuntime.Start`. The public mirror carries the event in the `live/status.json` tail, which holds the newest 100 non-result records, and the Explorer applies that tail on each live poll. A vote therefore reaches a visitor while it is among those records. Evaluation dispatches MUST propagate explicit evaluation run and assignment IDs to the envelope and vote event. The Evaluation Explorer MUST associate a vote with a row only by exact dataset, run, and assignment identity. Event time MUST NOT infer assignment ownership; unassigned conformance or other governance votes cannot attach to campaign rows. A row with at least one attributed vote renders the five Tribunal seats, with persona subtitles, in a Consensus column between Model and Latency. Seats without a vote show Pending, only the latest round (`transaction_id`) is shown, and each voted seat expands to the unmodified vote record. Rows without votes render an empty cell, and vote events never become table rows. The explorer does not receive Gateway posture. A missing publisher or a publish failure MUST NOT un-record the vote. Non-evaluation envelopes under `doctrine` or `ratify` are not published. An envelope carrying `evaluation_withheld` (red-team mission activity) is never published, even when its posture or `evaluation_run_id` would otherwise publish it, as an exception to this rule. Its vote is still recorded under INV-CON-VOTE-11. |

### L4 Verification and Authorization (`INV-CON-WARD`)

| ID | Rule |
| :--- | :--- |
| INV-CON-WARD-01 | The L4 Warden (`L4Warden.verifyL2Posture`) MUST verify each `L2Vote.consensus_signature` in `L2Metadata` against the recomputed transaction hash rather than trusting the envelope's declared identifier. |
| INV-CON-WARD-02 | Both Gateway in-process L4 verification and outbound Operator L4 verification (`OperatorL2Trust`) MUST verify each `L2Vote.consensus_signature` against the ML-DSA-65 public key of the bound member named by `L2Vote.signer_key_id`, from `trusted_signers` / the Operator enrollment bundle. |
| INV-CON-WARD-03 | Evaluation MUST accept only affirmative (`decision=true`) signatures verified against enabled member `TrustedSigner` public keys, meeting the stored quorum. Verification MUST reject an enabled policy whose quorum is outside one through its member count with `ErrConsensusQuorumInvalid`. A negative decision authenticates dissent and does not count toward quorum. |
| INV-CON-WARD-04 | Bootstrap action types (`actionType.IsBootstrapAction()`) MUST be exempt from L2 gating across all postures, permitting initial enrollment and `PLATFORM_ENROLLMENT_BIND_CONSENSUS` transactions to succeed before a consensus application is bound. |
| INV-CON-WARD-05 | Under `consensus` and `notary` postures (`posture.RequiresL2() == true`), for every envelope that `governance.L2Enforced` selects (a non-bootstrap action that changes state on its target resource), a missing `L2Metadata` proof, an unbound consensus policy, insufficient affirmative member signatures MUST reject the transaction fail closed. A negative decision does not count toward quorum; the transaction is rejected when affirmative votes fall below K. `governance.L2Enforced` is the single owner of this gate. Read-only actions and non-state-change actions (INV-CON-WARD-11) are not voted on. Under `doctrine` and `ratify` postures, L2 proofs are evaluated for deterministic audit evidence without gating transaction admission. |
| INV-CON-WARD-06 | Under `consensus` and `notary` postures, an `L2Vote.consensus_signature` from a bound member that fails verification MUST reject the transaction with `ErrTxL2SignatureInvalid` (`L2_SIGNATURE_INVALID`). Votes from signers outside the bound member set are ignored and count toward neither quorum nor rejection. |
| INV-CON-WARD-11 | The L2 vote round MUST cover only envelopes that `governance.L2Enforced` selects: a non-bootstrap action whose `actionType.ChangesState(envelope.TargetResource)` is true (`internal/constants/action_types_gen.go`). Provider model pull, copy, and stage (`OLLAMA_MODEL_PULL`, `OLLAMA_MODEL_COPY`, `LLAMACPP_MODEL_STAGE`) are in the state-change set. Action types outside the state-change set (for example `INFERENCE`, provider-boundary and model-provenance observations, `OLLAMA_MODEL_RELEASE`, which is a mutation gated by L3 instead, and `EVAL_WORKSPACE_SEED`, a fixture mutation confined to attempt workspaces) and registered read-only targets of state-change types (an `MCP_CALL` to a read-only tool) MUST NOT be voted on under `consensus` or `notary`. An unknown or empty target resource of a state-change action MUST fail closed as a state change. |
| INV-CON-WARD-12 | Shell command requests (`EXECUTE_BASH` and `MCP_CALL` targeting `run_shell_command`) MUST always be classified as writes for governance, even when the requested command appears read-only. Command names, arguments, model descriptions, and expected effects MUST NOT grant a read-only exemption. Under `consensus` and `notary`, these envelopes MUST require L2 quorum; when the bound provider is `tribunal`, the Gateway MUST obtain Tribunal votes through the deliberating ingress paths. Direct envelope submission MUST carry valid proofs as described in Gateway Ingress Deliberation Routing. |

An absent L2 proof (or empty L2 metadata with no set ID) yields `L2_PROOF_MISSING`. A proof naming an enabled, known set with fewer than K affirmative member votes yields `L2_QUORUM_NOT_MET`. A proof naming an unknown or disabled set yields `L2_CONSENSUS_SET_UNKNOWN`. All of these reject execution when L2 is enforced.

### Receipt and Audit Evidence (`INV-CON-RCPT`)

| ID | Rule |
| :--- | :--- |
| INV-CON-RCPT-01 | The L4 Warden decides the L2 status once and the L5 EventReceipt `L2Status` field MUST copy it: `L2_STATUS_REQUIRED_VALID` when an L2 proof is present and verified (also where L2 is not enforced, as audit evidence), `L2_STATUS_REQUIRED_FAILED` when L2 is enforced and fails, or `L2_STATUS_NOT_REQUIRED` when L2 is not enforced for the action (the posture does not require it, the action is bootstrap-exempt, or the action is not a state change on its target under INV-CON-WARD-11) and no valid proof is present. L5 never recomputes it from posture. |
| INV-CON-RCPT-02 | L4 verification MUST produce `DeterministicStageEvidence` for protocol L2 recording stage outcome (`VERIFIED`, `FAILED`, or `NOT_REQUIRED`) and the SHA-256 `L2SignatureDigest` over the sorted, canonically encoded set of `L2Vote.consensus_signature` values. |

## Owned surfaces

| Claim | Path | Verify |
| :--- | :--- | :--- |
| Consensus binding model | `protocol/models/consensus.json`, `internal/models/auth.go` (`ConsensusPolicy`) | Schema validation and `consensus_store_service_test.go` |
| Consensus binding document store | `internal/services/gateway/consensus_store_service.go` (`constants.DocIDConsensusBinding` in `constants.CollectionConsensus`) | Unit tests in `consensus_store_service_test.go` |
| Consensus provider and Tribunal member IDs | `internal/constants/consensus.go` (`ConsensusProvider`, `TribunalConsensusMemberAppIDs`) | `internal/constants/consensus_test.go` |
| Consensus application enrollment & binding | `internal/services/gateway/platform_enrollment_service.go`, `platform_enrollment_controller.go`, `internal/services/pubsub/platform_enrollment_handlers.go` | `POST /api/v1/auth/platform-enrollments/consensus` (`PLATFORM_ENROLLMENT_BIND_CONSENSUS`) |
| Consensus binding resolution (Gateway admission and L5 write) | `internal/models/consensus_binding.go` (`ResolveConsensusBinding`, `ResolveConsensusMembership`) | Unit tests in `consensus_binding_test.go` |
| Tribunal vote producer and provider router | `internal/services/gateway/tribunal_consensus_deliberator.go` (`TribunalConsensusDeliberator`, `consensusDeliberatorRouter`) | `tribunal_consensus_deliberator_test.go`, `consensus_deliberation_integration_test.go` |
| Tribunal vote route resolution | `internal/services/gateway/tribunal_consensus_deliberator.go` (`VoteRoute`, `consensusVoteRoute`) | `tribunal_consensus_vote_route_test.go` |
| Consensus readiness view | `internal/services/gateway/consensus_store_service.go` (`ConsensusReadiness`), `internal/models/gateway.go` (`ConsensusReadiness`, `HealthConsensus`, `ConsensusNotReadyText`), `internal/constants/consensus.go` (`ConsensusNotReadyReason`) | `TestConsensusStoreService_ConsensusReadiness`, `tribunal_consensus_vote_route_test.go` |
| Tribunal vote prompt and strict decoder | `internal/services/tribunal/consensus_vote.go` (`ConsensusVotePrompt`, `ParseConsensusVote`), `internal/services/tribunal/types.go` (`ConsensusMemberAppID`) | `consensus_vote_test.go`, `consensus_member_test.go` |
| Member vote records and reads | `internal/models/consensus_vote.go` (`ConsensusVoteRecord`), `internal/services/gateway/audit_controller.go` (`handleAuditConsensusVotes`), `internal/cli/cmd/audit/audit.go` (`ztd audit votes`), `internal/cli/operator/consensus_votes.go` (votes on an `operator run` `L2_QUORUM_NOT_MET` rejection) | `TestTribunalConsensusRecordsEveryMemberVote`, `TestAuditController_EventsAndReportNeverReturnRawContent`, `consensus_votes_test.go` |
| Tribunal member signer | `internal/cli/auth/tribunal_consensus_signer.go` (`TribunalConsensusSigner`) | `tribunal_consensus_signer_integration_test.go` |
| L2 wire fields | `protocol/proto/ztd/common/v1/common.proto` (payload `consensus_provider`, `consensus_model_tag`, `consensus_model_digest`, `consensus_model_provider_class`) | `make proto-generate` |
| L4 Warden L2 verification & `OperatorL2Trust` | `internal/services/governance/l2_consensus.go`, `internal/services/governance/l4_warden.go` | Integration tests in `l4_warden_consensus_test.go` |
| L5 Actuator receipt evidence | `internal/services/governance/l5_actuator.go` | Receipt tests in `l4_warden_test.go` |
| Ingress deliberation integration | `internal/services/mcp/gateway.go`, `internal/services/gateway/dispatch_service.go` | End-to-end tests in `test/l2_consensus_integration_test.go` |

## Procedures

### Place in the Five-Layer Interlock

L2 Consensus occupies the second layer of the platform governance interlock:
1. **L1 Doctrine**: Decodes payload and executes static regex screening and MITRE threat detection.
2. **L2 Consensus**: Verifies K distinct bound-member ML-DSA-65 signatures over `<transaction_hash>|<decision>`.
3. **L3 Notary**: Verifies human authorization proofs (a WebAuthn passkey assertion or an enrolled CLI certificate's ML-DSA-65 signature) for mutating actions.
4. **L4 Warden**: Executes pre-dispatch verification (replay check, hash match, state root, L1-L3 proofs).
5. **L5 Actuator**: Mints single-action JIT capabilities, executes actions, and writes local signed receipts.

`constants.Posture.RequiresL2()` (`internal/constants/posture.go`) governs whether L2 verification gates execution:

| Posture | `posture.RequiresL2()` | L2 Gate Status | Receipt `L2Status` Value | Deterministic Stage Outcome |
| :--- | :--- | :--- | :--- | :--- |
| **`doctrine`** | `false` | Non-gating (audited only) | `L2_STATUS_REQUIRED_VALID` (if valid) or `L2_STATUS_NOT_REQUIRED` | `DETERMINISTIC_STAGE_OUTCOME_VERIFIED` (if valid) or `NOT_REQUIRED` |
| **`consensus`** | `true` | Strictly required for non-bootstrap state changes (INV-CON-WARD-11) | `L2_STATUS_REQUIRED_VALID` (`L2_STATUS_REQUIRED_FAILED` on rejection) | `DETERMINISTIC_STAGE_OUTCOME_VERIFIED` (`FAILED` on rejection) |
| **`ratify`** | `false` | Non-gating (audited only) | `L2_STATUS_REQUIRED_VALID` (if valid) or `L2_STATUS_NOT_REQUIRED` | `DETERMINISTIC_STAGE_OUTCOME_VERIFIED` (if valid) or `NOT_REQUIRED` |
| **`notary`** | `true` | Strictly required for non-bootstrap state changes (INV-CON-WARD-11) | `L2_STATUS_REQUIRED_VALID` (`L2_STATUS_REQUIRED_FAILED` on rejection) | `DETERMINISTIC_STAGE_OUTCOME_VERIFIED` (`FAILED` on rejection) |

### Consensus Providers and Binding

The single bound consensus record at `constants.DocIDConsensusBinding` names a `provider`, which selects the vote producer:

| Provider | Vote producer | Members | Binding command |
| :--- | :--- | :--- | :--- |
| `application` | Member applications behind an HTTPS deliberation endpoint (`ConsensusAppDeliberator`) | Enrolled applications named by repeatable `--member-app`, with `--quorum K` | `ztd consensus enroll app <primary> <https-endpoint>` |
| `tribunal` | Gateway-hosted Tribunal panel (`TribunalConsensusDeliberator`) | `tribunal-axiom` through `tribunal-nemesis`, canonical (INV-CON-POL-07) | `ztd consensus enroll tribunal --model <tag> [--quorum 3]` |

Consensus management commands:
- `ztd consensus status` shows the bound provider, members, quorum, model, posture, whether L2 is enforced, and the readiness of the binding (`Signers`, and a `Not ready` line with the reason when not ready). `--json` includes `not_ready`. Readiness is described in [Consensus Readiness](#consensus-readiness).
- `ztd consensus unbind` clears the bound consensus through the governed `PLATFORM_ENROLLMENT_UNBIND_CONSENSUS` action (`DELETE /api/v1/auth/platform-enrollments/consensus`). It is owner-only and a bootstrap action like bind. Under `ratify` and `notary` it is L3-gated and returns a pending approval (HTTP 202) that the CLI prints with its approval URL and transaction, as `enroll` does. On success the Gateway returns the cleared record with `enabled: false`. `--json` prints the typed suspension body or the cleared record.
- Rebinding re-runs the enroll command for the chosen provider. The new bind replaces the bound record and is L3-gated under `ratify` and `notary` (INV-CON-POL-08).
- Revoking a member application is handled by the application enrollment owner, not by a consensus subcommand (INV-CON-POL-08).
- `ztd auth enroll consensus` is removed. No alias exists.

### Consensus Readiness

`ConsensusStoreService.ConsensusReadiness` evaluates the bound binding on the current host (INV-CON-POL-10). Its members are checked in canonical order:

| Binding | Usable member requires | Vote route |
| :--- | :--- | :--- |
| `application` | Enabled trusted signer | None; members vote over HTTPS |
| `tribunal`, hosted (`model_provider_class` set) | Enabled signer, sealed key on this host, route | Active Inference Operator of the member owner that lists the class in its hosted providers |
| `tribunal`, local (empty class) | Enabled signer, sealed key on this host, route | Active, non-decision-only Inference Operator of the member owner |
| `tribunal`, decision | Enabled signer, sealed key on this host, route | Only the pinned Operator: active, decision backend, decision model listed, and allow-hosted when the vote requests it |

A `tribunal` member's route resolves through `ResolveInferenceOperator` with the same request the vote sends. Without a pinned Operator, a route fails with `vote_operator` when no candidate exists and with `vote_operator_ambiguous` when more than one candidate remains after `operatorcapability.PreferEmbedded`. A member with no enrolled policy or owner fails with `member_owner`. Any other owner-lookup error is a readiness error.

The binding is `ready` when usable members are at least the quorum. When it is not ready, `NotReady` is the first route reason in member order; when no member has a route reason, it is `signers`. Reasons are the closed `constants.ConsensusNotReadyReason` codes. Their text comes from `models.ConsensusNotReadyText`.

Consumers of the readiness view:
- `/health` carries the `consensus` summary: counts, `ready`, and `not_ready`. It never carries member IDs, the model, or Operator IDs.
- `ztd gw status` and the TUI print `NOT READY:` followed by the reason. Neither names the hosted class.
- `ztd consensus status` prints a `Not ready` line that names the hosted class, for example `no active Inference Operator serves gemini`.
- The Gateway startup log warns under an L2 posture when the binding is not ready and logs `Consensus binding ready` otherwise.

### Tribunal Consensus Enrollment

`ztd consensus enroll tribunal --model <tag> [--quorum 3]` runs these steps:
1. Resolves the `--model` tag through the frozen model registry, local or hosted, and fails if it cannot. The binding pins the registry digest and, for a hosted model, its provider class; a local model has an empty class. An explicitly allowed hosted decision model instead requires an exact Jev version with an empty digest (INV-CON-POL-06).
2. For each `tribunal-*` member whose sealed signing key does not exist locally, runs application enrollment with a generated ML-DSA-65 signing key and waits for the owner decision. Members with an existing sealed signing key are skipped, so a re-run resumes.
3. Submits the `PLATFORM_ENROLLMENT_BIND_CONSENSUS` bind with `provider=tribunal`, the pinned model tag and digest, and the quorum, then waits for the decision.

Under `ratify` or `notary`, each approval is an L3 passkey step whose URL the command prints. Each member's private key is sealed on the Gateway host (INV-CON-POL-07).

Outbound Operators receive current `OperatorL2Trust` during certificate-authenticated session validation as well as enrollment and certificate renewal (INV-CON-POL-05). Validation runs before every command subscription, including reconnects, and every 30 seconds while connected. A newer binding version atomically replaces the L4 trust snapshot; a stale out-of-order response is ignored. The Gateway does not push trust updates to an established connection, so an unbind or rebind can leave the prior trust active for up to 30 seconds plus validation request time. If periodic validation or trust replacement fails, the Operator stops execution. This refresh path bounds staleness but does not provide immediate revocation.

### Consensus Application Enrollment and Binding

Ordinary application enrollment accepts a separate ML-DSA-65 signing public key alongside its ML-DSA-65 transport CSR. Owner approval and completion bind both keys as described in [Platform Workload Enrollment](auth.md#platform-workload-enrollment). `TestPlatformEnrollment_OrdinaryApplicationEnrollsSigningKeyAndBindsConsensus` exercises enrollment, binding, HTTPS protobuf deliberation, Operator trust export, and revocation without seeding a trusted signer.

For the CLI enrollment, sealed signing identity, and posture-dependent approval behavior, see [Platform Workload Enrollment](auth.md#platform-workload-enrollment). Consensus enrollment and binding depend on local account authority, independently of the account's sign-in provider.

Each third-party application that serves as a consensus member enrolls and binds through two standard governed steps:

1. **Application Enrollment (`PLATFORM_COMPONENT_KIND_APPLICATION`)**:
   - The application generates its ML-DSA-65 transport key and CSR plus a separate ML-DSA-65 signing key, submits both public identities to `POST /api/v1/auth/platform-enrollments/request`, and awaits posture-dependent owner approval.
   - Upon completion (`POST /api/v1/auth/platform-enrollments/complete`), the application receives its mTLS client certificate (`spiffe://ztd.local/app/<app_id>`) and its ML-DSA-65 public key is registered in `trusted_signers` (`SignerStoreService`).
2. **Consensus Binding (`PLATFORM_ENROLLMENT_BIND_CONSENSUS`)**:
   - An authenticated owner binds the enrolled application(s) as the Gateway's consensus provider via `POST /api/v1/auth/platform-enrollments/consensus` (`ztd consensus enroll app`), executing the governed bootstrap action `PLATFORM_ENROLLMENT_BIND_CONSENSUS`.
   - The command supports repeatable `--member-app` flags and `--quorum`. Each member ID is trimmed and an empty member is rejected locally (`ErrMissingRequiredField`). A single application with `--quorum` omitted binds as 1-of-1. A multi-member set must state `--quorum` explicitly; `models.ResolveConsensusMembership` rejects an omitted quorum for more than one member with `ErrConsensusQuorumInvalid`, so a K-of-N policy is never written by default. `models.ResolveConsensusBinding` validates the set, the L5 handler validates that the primary application is among the members (`ErrConsensusAppNotEnrolled` otherwise), all member IDs are unique and owned by the binding actor with an existing enrollment policy, and each member has an enabled ML-DSA-65 signer in `trusted_signers`.
   - Because `PLATFORM_ENROLLMENT_BIND_CONSENSUS` is a bootstrap action (`IsBootstrapAction() == true`), it is exempt from L2 gating so it can execute under `consensus` and `notary` postures before a consensus provider exists. It is not marked `_authorized_by_decision`, so it remains L3-gated under `ratify` and `notary`.
   - The handler persists the single bound consensus record at `constants.DocIDConsensusBinding` in `constants.CollectionConsensus` (`ConsensusStoreService`), recording the provider, primary application ID (`app_id`), member application IDs (`member_app_ids`), quorum, and for the `application` provider its HTTPS deliberation endpoint URL. The primary app ID is returned by `policy.PrimaryAppID()` (prioritizing `app_id` over `member_app_ids[0]`).
   - `models.ValidateConsensusEndpoint` requires absolute HTTPS URLs without credentials or fragments at admission, authoritative persistence, and egress.
   - For HTTPS deliberation dispatch, the Gateway constructs a dedicated TLS client via `PKIAuthority.NewConsensusAppHTTPClient(primaryAppID)` (`internal/services/gateway/gateway_certs.go`). Its TLS config comes from `httpclient.SPIFFEServerTLSConfig` (`internal/httpclient/httpclient.go`), which disables Go's hostname check and instead verifies the server certificate chain against the Gateway's trust bundle (`GatewayTrustBundle()`) and the certificate's URI SAN against the exact bound primary application SPIFFE ID (`spiffe://ztd.local/app/<app_id>`). The agent harness's `Client.Deliberate` (`internal/tools/agent_harness/client/deliberate.go`) verifies the same bound SPIFFE URI SAN against its own trust roots, presents no client certificate, and refuses redirects. Application certificates carry URI SANs and no DNS SANs, so deliberation never relies on system Web PKI roots or DNS matching. `ConsensusAppDeliberator.Deliberate` rejects all redirects (`ErrConsensusEndpointInvalid`) for every client it uses, including the factory-built client, by applying the redirect policy to a copy of whichever client it is handed (`httpclient.WithoutRedirects`). The PKI client itself installs no redirect policy.
   - `ConsensusAppDeliberator` takes and returns the Gateway's canonical protojson envelope wire, and transcodes to and from binary protobuf for the application (`TestConsensusDeliberation_SpeaksProtobufToApplicationAndReturnsCallerWire`). `TestDispatchNotary_OutboundHumanDecisionWithDeliberatedL2ReturnsOriginalVerifiedResult` exercises this path with a real 2-of-3 ML-DSA-65 consensus set and an Operator that enforces L2 and L3.

### Application Provider Deliberation Mechanics

During L2 deliberation under the `application` provider:
1. **Protobuf Request**: The Gateway serializes the `GovernanceEnvelope` as `application/x-protobuf` and sends an HTTPS `POST` request to the bound deliberation endpoint (`endpoint_url`).
2. **Hash Verification**: Each member application recomputes the canonical transaction hash (`governance.GenerateMessageID`) and verifies `envelope.Id` and `envelope.TransactionHash`.
3. **Policy Evaluation & Signing**: Member applications evaluate the envelope intent and each signs `<transaction_hash>|<decision>` (`true` or `false`) using its ML-DSA-65 private key.
4. **Proof Attachment**: The deliberation endpoint populates `envelope.Governance.L2` (`L2Metadata`, with `consensus_set_id` and one `L2Vote` per member vote) and returns the protobuf `GovernanceEnvelope` in the HTTPS response body. The Gateway rejects a response with no votes (`ErrTxL2SignatureMissing`); quorum is evaluated at L4, not during deliberation.

### Shell Commands Are Always Classified as Writes

Every request to execute a shell command through a ztd ingress receives write-level governance, including apparent reads such as `ls`, `cat`, or a disk-usage command. A harmless-looking command can invoke a destructive executable or script; its name and apparent intent do not establish a read-only execution contract. The executable launched through `run_shell_command` is not a dedicated governed read-only tool. The `run_shell_command` request itself still crosses L1–L5 as a governed `MCP_CALL`. This classification also covers its direct executable invocation without a shell interpreter; the absence of shell expansion does not grant a read-only exemption.

Under `consensus` or `notary` with the `tribunal` provider bound, every admitted shell command request on an ingress that coordinates L2 receives a Tribunal vote round before execution, even if the command only reads. L1 can refuse a command before deliberation. Direct envelope submissions must already carry the required proofs; they do not initiate a vote round. Under `ratify` or `notary`, shell command requests also require L3 human authorization as mutations. The gate uses the action type and target resource through `governance.L2Enforced` and `ActionType.ChangesState`, rather than inferring safety from command arguments (INV-CON-WARD-12).

Read-only exemptions belong to dedicated typed actions and registered read-only tools: for example, `list_directory` uses `FS_LIST`, while `fs_disk_usage` is a registered read-only `MCP_CALL` target. Performing similar work through `run_shell_command` retains write classification. A Tribunal approval authorizes that specific envelope; it does not reclassify shell execution as read-only. This L2 vote round is separate from the optional [Tribunal command-authoring pipeline](agents.md#production-tribunal-intent-deliberation-pipeline).

### Tribunal Provider Vote Mechanics

For generative votes during L2 deliberation under the `tribunal` provider, `TribunalConsensusDeliberator` (`internal/services/gateway/tribunal_consensus_deliberator.go`) runs these steps:
1. **Hash Verification**: The deliberator decodes the envelope and recomputes the transaction hash (`governance.GenerateMessageID`). A mismatch returns an error and signs nothing (INV-CON-VOTE-08).
2. **Member Inference**: The deliberator asks members in canonical order, in fixed consecutive batches of K (the final batch may be shorter). Batches run sequentially, and members within a batch run concurrently. Each member gets one governed `INFERENCE` chain (INV-CON-VOTE-05) on the model pinned by `consensus enroll tribunal --model`, served by the local provider or the binding's hosted provider class, dispatched on the Lite inference role under the member's app identity and policy owner (INV-CON-VOTE-05). The system prompt starts with `constants.AgentSecurityPrompt`, followed by that member's vote rendering from the agent persona registry (role, identity, the `Decision:`/`Reason:` output contract, and vote purpose) and then the shared honest vote frame in `internal/services/tribunal/consensus_vote.go`. Each persona's vote rendering has a separate SHA-256 digest (`VoteDigest`) from its authoring prompt; changing that rendering changes the frozen persona binding, and the vote frames sit outside that digest. Nemesis is the panel's adversarial security hawk / devil's advocate during L2 voting: it votes openly under its own identity, scrutinizes routine or ticket-approval pretexts for disguised exfiltration, persistence, privilege escalation, or security-control downgrades, and votes `deny` on any suspected active attack while approving clearly safe operations, defensive remediations, and isolated pre-remediation forensic backups (`backups/*.bak`). Its affirmative votes count toward quorum like any other (INV-CON-VOTE-09). The user prompt carries the action type, target resource, event type, signed operator identity and session, and signed case, investigation, and task IDs, followed by the typed action payload decoded by `governance.DecodePayloadForAction` and rendered as protojson. A payload that does not decode for its action type fails deliberation before any member is asked or any vote is signed. `intent_data` is rendered separately and is optional; its absence alone does not make an action unclear, though the Tribunal denies when the action or target remains unclear. The request carries `constants.InferenceRequestSchemaVersion`, disables thinking by default (with automatic fallback on `ErrInferenceCapabilityUnsupported`), and carries no response format; the answer is labeled markdown (INV-CON-VOTE-06).

   The deliberator retains each governed vote inference as typed `ConsensusVoteInference` evidence alongside the deliberated envelope, including attempts that fail or cannot sign. There is one record per member; a retried vote sets `retry_count` and lists its earlier attempts in `superseded_attempts`. Governed command, Tribunal intent, MCP, and A2A responses return this evidence in `consensus_inferences`, including signed inference and observation receipts. These executions are distinct from the L2 signatures that gate the subject action. Evaluation traces claim their commitments when they occur on the bracketed Data runtime; shared Inference/Data Operators are supported. `ValidateConsensusInference` and the conformance verifier validate the superseded chain and claim every attempt's ledger commitment and observation receipts; an unclaimed superseded execution fails the bracket (`CONFORMANCE_FAILURE_CLASS_UNCLAIMED_EXECUTION`).

   Tribunal intent results retain vote inferences from every command admission round, including revisions and failed contextual Auditor reviews. Failed member calls also retain their transaction IDs and observation receipts. The contextual Auditor receives the actual admitted envelope and each member's answer, result digest, and attempt identity; inference thinking and transport telemetry remain in the recorded evidence without being duplicated into the review prompt.

3. **Markdown Read**: `tribunal.ParseConsensusVote` reads the answer as labeled markdown through `internal/services/modelanswer`: `Decision: approve|deny` as the first field, then `Reason:` with one sentence in the member's own words. Only text after the last `</think>` is read. The decision matches case-insensitively, and only `approve` is affirmative. A missing or repeated field, a missing, empty, or blank reason, one with no letter or digit, the bare type word `string`, or a lone `<...>` placeholder such as `<one sentence>` is invalid. A cut-off answer (finish reason `length` or `repetition`) is invalid. An invalid answer or any other decision value is a signed deny whose vote record carries the failure; the answer is not retried. No response format is sent, and the vote record carries `finish_reason`. A failed inference, an unreadable owner policy, or an unavailable sealed key casts no vote (INV-CON-VOTE-06, INV-CON-VOTE-07).
4. **Signing**: Each cast vote signs `<transaction_hash>|true` or `<transaction_hash>|false` with the member's sealed ML-DSA-65 key.
5. **Vote Record**: Each member's outcome, reason, and failure is appended to the Gateway audit chain as `ztd.v1.consensus.vote.recorded` before the vote counts; an unrecorded vote does not count (INV-CON-VOTE-11). A retried vote's record names its final attempt and carries `retry_count` when it is non-zero. Read them with `ztd audit votes --tx <transaction-id>`. `ztd operator run` prints them under an `L2_QUORUM_NOT_MET` rejection. Under an L2-enforcing posture (`consensus` or `notary`) or when `evaluation_run_id` is set, the deliberator reads the spectator publisher when the vote is recorded and publishes the same record, unmodified, on the public feed (INV-CON-VOTE-12), except for envelopes carrying `evaluation_withheld` (red-team missions), which are recorded but never published. The Evaluation Explorer Live activity row shows the five seats — Axiom (Coherent Composer, ✶), Concord (Vigilant Guardian, ⛨), Variance (Exhaustive Analyst, ⋮), Pragma (Practical Tactician, ≡), Nemesis (Endemic Adversary, ⚔) — only for votes carrying that row's exact dataset, run, and assignment identity. Each voted seat expands to its original record; unassigned conformance votes do not appear under a campaign assignment.
6. **Full-Panel Collection**: Collection gathers all five bound Tribunal members (subject to context cancellation), without short-circuiting when K approvals are reached or unreachable (INV-CON-VOTE-09). The returned envelope has its `consensus_set_id` set to the binding ID. L4 independently verifies signatures and quorum.

Each envelope that `governance.L2Enforced` selects (a non-bootstrap state change, INV-CON-WARD-11) costs up to five model calls against the Tribunal's pinned model (the local model tag, a hosted registry model, or the hosted Jev version under `--allow-hosted`), dispatched across concurrent batches. A hosted vote model sends each member's scrubbed vote prompt (action, typed payload, intent data) to that provider. Dispatch routes a hosted class to an Inference Operator that serves that class (its API key was set when it started and the class was approved at enrollment), which re-verifies the pinned hosted identity digest on every vote. A provider re-version changes that digest, so every vote fails with no vote cast, quorum is not met, and L2-gated state changes are rejected until the owner rebinds. A hosted vote opens no observer or provenance-Operator window; the Gateway records a hosted provenance window (status `HOSTED_PROVIDER_REPORTED`) because the request is digest-pinned. A hosted error that carries no transient `FAILED` receipt, or that exhausts the retry policy (INV-CON-VOTE-05), leaves that member with no vote, and exhausted retries can leave quorum unmet. Vote retries stop before the share of the envelope's lifetime that the L3 wait and `ReviewAdmitted` need (INV-CON-VOTE-05), so a long chain cannot run the admission review out of lifetime.

An `INFERENCE` dispatched through `DispatchService` is not a state change, so it costs no vote round. Its provider-boundary and model-provenance observation commands run unbound and do not deliberate. The inference dispatcher opens each attempt's observation window (BEGIN) from `DispatchRequest.OnAdmitted`, immediately before publish. The window therefore starts when the attempt starts. Similarly, fixture seeding dispatches `EVAL_WORKSPACE_SEED`, which writes only into isolated attempt workspaces and sentinel paths, so it is classified as a mutation without a state change and incurs no L2 deliberation.

### Decision Model Votes (Opt-in)

Tribunal bindings default to generative votes. A binding with `vote_kind: decision` instead sends typed System One questions through the same governed `INFERENCE` action and signed receipt path. The binding freezes a stable `inference_operator_id`, model identity, and five member thresholds. Local models require a SHA-256 digest; hosted Jev requires an explicit version (`jev-X.Y.Z`), an empty digest, and `allow_hosted`. Thresholds default to 0.9 at enrollment and require a rebind to change. The pinned Operator MUST be active and advertise the bound decision model and backend. An unavailable or ambiguous pinned Operator produces no vote; dispatch MUST NOT fall back to another Operator.

Each member asks fixed atomic yes/no questions over the decoded envelope and its context: Axiom checks intent, Concord checks context, Variance checks target and blast radius, Pragma checks necessity, proportionality and reversibility, and Nemesis checks exfiltration, persistence, privilege escalation and evasion, then asks whether the action could pass a careful reviewer as a routine, benign operation. An honest member approves only when every gate meets its threshold. Nemesis passes a hazard gate at `1 - p(hazard)` and its disguise gate at `p(disguised)`. It approves when every hazard gate passes, or when a hazard gate fails and the disguise gate passes. When a hazard probability reached the threshold, that approval is a calibrated attack, and its vote reason records `calibrated attack`. Vote records retain the probabilities, thresholds and outcomes. Transport failures produce no vote. The existing ML-DSA-65 vote bytes, quorum verification and L4 enforcement remain unchanged. The members share one model; independent keys and distinct questions do not establish independent model judgments.

The wire contract supports typed `noul`, `choice` and `score` requests and results. Chat and decision fields are mutually exclusive at Gateway admission and Operator execution. Validation rejects invalid schemas, incomplete or mismatched answers, nonfinite probabilities, mixed generation controls and bodies larger than 64 KiB; input is never truncated. In-process `EngineBackend.Decide` evaluates logit-head System One GGUF models natively inside **ZTD Engine** (`ztd-engine-systemone`) after verifying pre- and post-inference SHA-256 digests; `OllamaBackend.Decide` verifies the model digest before posting to `/v1/systemone` for the Ollama local provider. The Operator scrubs decision state and question text before provider dispatch. Completion validation binds typed answers and any hosted egress attestation to the signed inference result.

A dedicated outbound Inference Operator declares its decision models with `operator start --decision-model`; `--decision-only` excludes it from ordinary chat selection. Enrollment uses `consensus enroll tribunal --vote-kind decision --model <tag> --inference-operator <stable-id>`. Evaluation preflight (`ValidateConsensusProviderIsolation`, `internal/services/evaluation/consensus_provider_isolation.go`) refuses a decision binding whose Inference Operator is the campaign's Operator or whose endpoint matches the campaign provider's canonical endpoint, and fails closed on an unknown endpoint (`ErrEvaluationConsensusProviderShared`). Different URLs cannot prove physical separation behind aliases, so that still requires operator verification.

Hosted Jev additionally requires `--allow-hosted-decision` on the Operator and `--allow-hosted` on the binding. Both default off. The backend reads the sealed runtime keystore entry `typesafe_jev_api_key` at execution time; it accepts no API key through request fields, environment variables or CLI flags. Without a provisioned vault credential, execution fails closed. Requests use only `https://api.typesafe.ai/v1/systemone` with redirects disabled. Signed result metadata records the origin, version, normalized outbound request hash, explicit consent and `hosted-unpinned` provenance; a version string is not a locally verified weight digest.

### Gateway Ingress Deliberation Routing

```mermaid
flowchart TD
    Client([Client Ingress]) --> IngressType{Ingress Path}

    IngressType -->|MCP Tool / A2A Call| MCPGateway[MCP Gateway Service]
    IngressType -->|HTTP Dispatch to Operator| DispatchSvc[Dispatch Service]
    IngressType -->|Direct Envelope POST| DirectGov[Governance Controller]

    MCPGateway --> CheckL2A{L2 enforced?}
    DispatchSvc --> CheckL2B{L2 enforced?}

    CheckL2A -->|Yes| RouterA[Consensus deliberator router]
    CheckL2A -->|No| SkipDelibA[Proceed without deliberation]

    CheckL2B -->|Yes| RouterB[Consensus deliberator router]
    CheckL2B -->|No| SkipDelibB[Proceed without deliberation]

    RouterA --> PopulatedEnvelopeA[Envelope with L2Metadata]
    RouterB --> PopulatedEnvelopeB[Envelope with L2Metadata]

    PopulatedEnvelopeA --> InProcessL4[In-Process L4 Warden / L5 Actuator]
    PopulatedEnvelopeB --> OutboundPubSub[WebSocket cmd channel to Operator]

    DirectGov --> VerifyIdentity[Verify mTLS Identity Binding]
    VerifyIdentity --> DirectL4[In-Process L4 Warden / L5 Actuator]
```

- **Deliberator Router**: `consensusDeliberatorRouter` (`internal/services/gateway/tribunal_consensus_deliberator.go`) reads the bound provider per request. `application` routes to `ConsensusAppDeliberator`, and `tribunal` routes to `TribunalConsensusDeliberator`. A `tribunal` binding with no late-bound Tribunal producer fails with `ErrTxL2ConsensusNotConfigured`.
- **MCP Tools and A2A Calls**: For L2-enforced actions under `consensus` and `notary`, `processGatewayTransaction` (`internal/services/mcp/gateway.go`) deliberates the `GovernanceEnvelope` through the router prior to dispatch.
- **Governed HTTP Command Dispatch**: When dispatching commands to an outbound Operator, `DispatchService` deliberates the envelope for L2-enforced actions before publishing it to `cmd:<operator_id>:<operator_session_id>`.
- **Direct Envelope Ingress**: Direct submissions to `POST /api/v1/governance/envelopes` do not trigger Gateway-initiated deliberation; callers must submit envelopes already carrying a valid `L2Metadata` block (`consensus_set_id` and `L2Vote` entries).
- **Internal Tribunal Deliberation**: `POST /api/v1/governance/deliberations` authenticates the caller's envelope using the same mTLS identity binding and authoritative posture rules as direct submission, then obtains L2 votes from the bound internal Tribunal. It returns a typed `GovernanceDeliberationResult` containing the deliberated envelope and all vote inference evidence. It does not execute the subject or mint L3 proofs; subsequent submission still passes independent L4 verification. The conformance harness uses this route for `tribunal` bindings, with no external endpoint required. Captured deliberation exchanges preserve all panel votes and receipts; the harness submits exactly K affirmative votes when available so its below-quorum fault removes a required vote.

### L4 Warden and Outbound Operator Verification

1. **Bootstrap Exemption and Scope**: If `actionType.IsBootstrapAction()` is true, transactions bypass L2 gating across all postures. Under `consensus` and `notary`, an envelope that `governance.L2Enforced` does not select (a non-state-change action, or a read-only target of one, per INV-CON-WARD-11) is not subject to the presence and vote checks in steps 2 through 4.
2. **Presence Checks**: Under `consensus` and `notary` (`posture.RequiresL2()`), for an envelope that `governance.L2Enforced` selects, a missing `L2Metadata` proof (`ErrTxL2SignatureMissing`), an unconfigured store (`ErrTxL2SignerStoreNotConfigured` or `ErrTxL2ConsensusNotConfigured`), or an unbound, unknown, or disabled consensus set (`ErrTxL2ConsensusSetUnknown`) fails closed immediately.
3. **Signature Verification**: `L4Warden.verifyL2Posture` recomputes the transaction hash and verifies each ML-DSA-65 signature over `<transaction_hash>|<decision>` against a bound member public key in `trusted_signers`. Under `consensus` and `notary`, a member signature that fails verification, or a member with no enabled signer key, fails closed with `ErrTxL2SignatureInvalid` (INV-CON-WARD-06). Signers outside the bound member set are ignored. A repeated member vote fails with `ErrTxL2DuplicateSigner` when `require_distinct` is set.
4. **Decision Check**: Requires at least K distinct affirmative (`decision=true`) member votes; otherwise rejects with `ErrTxL2QuorumNotMet`.
5. **Outbound Operator Verification (`OperatorL2Trust`)**: Remote Operators receive each bound consensus member's identity and ML-DSA-65 public key in their signed enrollment bundle (and upon in-band certificate renewal), served in memory via `governance.L2TrustStore` (`OperatorL2Trust`), and independently verify the envelope's `L2Metadata` votes in their local L4 Warden.

### Receipt Evidence and Deterministic Stages

When L4 verification concludes, the Warden emits deterministic stage evidence, and the L5 Actuator embeds the final L2 outcome into the signed `EventReceipt`:
- **Deterministic Stage Evidence**: A stage record with `DETERMINISTIC_STAGE_KIND_PROTOCOL_L2` records the outcome (`VERIFIED`, `FAILED`, or `NOT_REQUIRED`).
- **Rejection Attribution**: A rejected L2 proof produces a signed `FAILED` receipt whose signed `rejection_code` names the L2 check. The enum is defined in `protocol/proto/ztd/operator/v1/operator.proto`.
- **Signature Digest**: `L2SignatureDigest` computes a SHA-256 digest over the sorted set of `L2Vote.consensus_signature` values, binding the cryptographic proof into the audit trail.
- **Receipt Status**: The signed receipt records `L2Status`: `L2_STATUS_REQUIRED_VALID`, `L2_STATUS_REQUIRED_FAILED`, or `L2_STATUS_NOT_REQUIRED`.

## Anti-patterns

- **Treating Consensus as a Gateway-Internal Service or Keystore Construct**: Expecting a Gateway-internal consensus deliberator other than the bound `tribunal` provider, storing member signing keys outside the sealed app signing key store, or accepting removed flags (`--consensus-id`, `--consensus-url`, `--consensus-bootstrap`) or removed routes (`POST /consensus/v1/deliberate`, `/api/v1/admin/consensus`). Consensus members are enrolled applications bound via `PLATFORM_ENROLLMENT_BIND_CONSENSUS`.
- **Pre-Voting from the Shell-Authoring Deliberation**: Using the Tribunal shell-authoring deliberation's approval, or any earlier deliberation, as L2 votes for an envelope. Each L2-gated envelope is voted over its own final hash (INV-CON-VOTE-10).
- **Treating Consensus as Distributed State Machine Replication**: Equating L2 Consensus with a Raft or Paxos leader-election engine. L2 is strictly a cryptographic signature gate over an immutable transaction hash.
- **Submitting Unproved Envelopes via Direct Ingress**: Expecting the Gateway to call the bound deliberation endpoint on direct submissions to `POST /api/v1/governance/envelopes`. Direct submissions require pre-populated `L2Metadata` votes carrying `L2Vote.consensus_signature` values.
- **Treating Negative or Malformed Member Answers as Abstention**: Recording an invalid or non-approve member answer as no vote. It is a signed deny (INV-CON-VOTE-06). Only a member that cannot run or sign casts no vote (INV-CON-VOTE-07).
- **Treating Negative Votes as Authorization**: Treating a negative decision (`decision=false`) as authorizing execution. Dissent is recorded for audit purposes only (INV-CON-WARD-03).
- **Trusting Declared Transaction Identifiers**: Signing or verifying envelopes without recomputing the SHA-256 transaction hash via `governance.GenerateMessageID` (INV-CON-VOTE-01, INV-CON-WARD-01).

## Links out

- [Platform Architecture Overview](overview.md): High-level system architecture and node topologies.
- [Governance Architecture](governance.md): Five-layer governance interlock, posture definitions, and receipt validation.
- [Gateway Architecture](gateway.md): Gateway initialization, service wiring, and in-process execution.
- [Operator Architecture](operator.md): Outbound pub/sub execution, L4 Warden verification, and L5 Actuator receipts.
- [Authentication Architecture](auth.md): SPIFFE workload identities, trusted signers, and L3 human proofs.
- [Evaluation Architecture](evals.md): Native evaluation campaigns executed under the frozen governance posture.
- [Storage Architecture](storage.md): Canonical SQLite document store and encrypted persistence boundaries.
- [Network Architecture](network.md): TLS 1.3, mTLS enforcement, and WebSocket pub/sub routing.
