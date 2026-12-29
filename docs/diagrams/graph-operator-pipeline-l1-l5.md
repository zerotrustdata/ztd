---
doc_id: diagram-operator-pipeline-l1-l5
title: "Diagram: Operator L1–L5 Governance Pipeline"
audience: maintainers, architects, and coding agents
status: current
version: v1.19.0
last_updated: 2026-12-29
owners:
  - internal/services/governance/
  - internal/services/governance/l4_warden.go
  - internal/services/governance/l5_actuator.go
  - internal/services/execution/sandbox/
related:
  - docs/architecture/overview.md
  - docs/architecture/governance.md
  - docs/architecture/operator.md
  - docs/architecture/protocol.md
when_to_read: Understanding the five-layer verification interlock, L4 Warden verification sequence, and L5 Actuator execution boundary.
do_not_use_for:
  - Operator network lifecycle (see graph-operator-lifecycle.md)
  - Fleet network topology (see graph-gateway-fleet-single-host-http-mtls.md)
---

# Diagram: Operator L1–L5 Governance Pipeline

Depicts the Policy Execution Point (PEP) pipeline executed by the host-side Operator. Every incoming transaction must pass the strict pre-dispatch checks of L4 Warden before entering the L5 Actuator execution boundary.

```mermaid
graph TD
    Start["GovernanceEnvelope<br/>(Incoming Transaction)"]

    Warden["L4 Warden<br/>Pre-Dispatch Verification<br/>Vault · Expiry · Nonce Reservation (Replay) · Action Type & Payload<br/>L1 Doctrine (+ DataFlowPolicyGuard on Gateway) · Transaction Hash<br/>State Root · L2 Consensus (ML-DSA-65) · L3 Notary"]

    subgraph L5Actuator ["L5 Actuator: Sole Execution Boundary"]
        direction TB
        PreReceipt["Sign EXECUTING EventReceipt<br/>(ML-DSA-65, fail-closed)"]
        Commit["Append CommitmentAttestation<br/>(SQLite chain head)"]
        Rehydrate["Rehydrate Scrubbed Payload<br/>(ScrubbingService lookup)"]
        Cap["Mint JIT Capability<br/>(bound to transaction and target)"]
        Exec["Dispatch via ExecutionHandler<br/>(OS kernel sandbox · Git File Ledger · ZTD Engine / Providers · MCP/A2A)"]
        Dissolve["Dissolve Capability"]
        Receipt["Sign Final EventReceipt<br/>(COMPLETED or FAILED, ML-DSA-65)"]
        AuditLog["Persist Event Receipt on events chain +<br/>ReceiptPersistenceAttestation"]

        PreReceipt --> Commit --> Rehydrate --> Cap --> Exec --> Dissolve --> Receipt --> AuditLog
    end

    Start --> Warden
    Warden -- "VerifiedTransaction" --> PreReceipt
    Warden -- "Fail Closed<br/>(typed sentinel error)" --> BlockAudit["Signed FAILED rejection EventReceipt<br/>persisted on events chain; handler never runs"]
    AuditLog --> Publish["Best-effort publish to<br/>receipts:&lt;id&gt;:&lt;session&gt;"]
    BlockAudit --> Publish
    Publish --> Done["Recorded, Signed, Audited"]
```

## L4 Warden Verification Sequence

The L4 Warden (`internal/services/governance/l4_warden.go`) orchestrates pre-dispatch checks in a deterministic, fail-closed sequence. If any step fails, execution halts immediately:

1. **Vault, Expiry & Replay Prevention**: Refuses dispatch when the runtime vault is locked or absent, rejects a missing or expired `ExpiresAt`, and reserves the nonce in the replay store before any later verification. A nonce already in flight is rejected.
2. **Structure, Action Type & Payload Decoding**: Checks the protocol version and required identifiers, validates the action type against the known action types, and decodes the typed payload. Action-specific target checks and execution-profile gates (`HOST` vs `WORKSPACE_ONLY`) also apply here.
3. **L1 Doctrine & PolicyGuard Screening**: Evaluates doctrine over the decoded payload on the executing runtime, independent of any earlier Gateway screening (including `FileEdit`/`FileRestore` protected-path doctrine). Outbound Operators construct doctrine with `NewL1Doctrine` (hardcoded detectors and proto forbidden patterns). The Gateway service constructs it with `NewL1DoctrineFromDir`, adding file-based catalogs from its doctrine directory and attaching `DataFlowPolicyGuard` (`governance.NewDataFlowPolicyGuardForProfile`) when `--policy-guard` is enabled.
4. **Transaction Hash Integrity**: Recomputes the canonical transaction hash and verifies exact equality with both `envelope.TransactionHash` and `envelope.Id`.
5. **State Root Verification**: Requires `envelope.StateMerkleRoot` and compares it with the bound-state root. Gateway-built transactions compare against the admission snapshot carried in context. Direct submissions compare against the local state root provider.
6. **L2 Consensus Quorum**: Under `consensus` and `notary` postures, for state-change actions only, excluding bootstrap actions (`governance.L2Enforced`), verifies that affirmative K-of-N ML-DSA-65 votes over `<tx_hash>|<decision>` meet the policy quorum.
7. **L3 Notary Human Authorization**: Under `ratify` and `notary` postures, for mutations only, excluding actions that carry out an already committed owner decision (`governance.L3Required`), verifies the L3 proof over the transaction hash. It accepts a WebAuthn passkey approval or an enrolled CLI ML-DSA-65 signature approval. A human deny (`L3.Denied`) ends the transaction in every posture.

## Governance Posture Gating

The active posture (`--posture`) configured at Gateway startup determines enforcement behavior:

| Posture | L1 Doctrine | L2 Consensus | L3 Notary | L4 Warden & L5 Actuator |
| :--- | :--- | :--- | :--- | :--- |
| **`doctrine`** | **Enforced** | Audited | Audited | **Enforced** |
| **`consensus`** | **Enforced** | **Enforced** (state changes) | Audited | **Enforced** |
| **`ratify`** | **Enforced** | Audited | **Enforced** (Mutations) | **Enforced** |
| **`notary`** | **Enforced** | **Enforced** (state changes) | **Enforced** (Mutations) | **Enforced** |

Universal checks (hash integrity, replay nonce, expiry, Merkle state root, and payload decode) are unconditionally enforced across all postures.

## L5 Actuator Execution Boundary

The L5 Actuator (`internal/services/governance/l5_actuator.go`) is the sole entity authorized to mutate system state:

1. **Pre-Execution Signing**: Generates and signs the initial `EXECUTING` `EventReceipt` using the local Actuator ML-DSA-65 signing key.
2. **Commitment Attestation**: Appends a signed attestation to the SQLite chain head.
3. **Payload Rehydration**: Resolves the runtime's own reversible `{{UEI_<owner>_N}}` tokens to unredacted plaintext through `ScrubbingService`. An `INFERENCE` payload keeps another runtime's tokens opaque. Fails closed: an own token that cannot be resolved, a foreign token in any other action, or any token when no `ScrubbingService` is configured, skips dispatch and finalizes a signed `FAILED` receipt.
4. **Just-In-Time (JIT) Capability**: Mints an ephemeral capability (`MintCapability`) scoped to the transaction hash, action type, target resource, operator, and session.
5. **Execution Dispatch**: Invokes the `ExecutionHandler`, which routes the verified action type to its registered handler: shell and file operations (with unprivileged OS kernel confinement via Linux Landlock LSM + Seccomp-BPF + `setrlimit` or macOS Seatbelt and encrypted Git File Ledger pre/post snapshots), governed inference (in-process ZTD Engine `--inference-engine` with optional `--inference-engine-decode-guard`, managed `llama-server`, Ollama, or hosted provider class), or MCP/A2A calls.
6. **Capability Dissolution**: Dissolves the capability as soon as the handler returns.
7. **Final Receipt Signing**: Scrubs the outbound result summary and signs the final `COMPLETED` or `FAILED` `EventReceipt`.
8. **Persistence & Mirroring**: Persists the signed receipt and its `ReceiptPersistenceAttestation` as the current event receipt on the local `events` chain, then publishes a best-effort copy to `receipts:<operator-id>:<operator-session-id>`.
