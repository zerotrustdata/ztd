---
doc_id: diagram-system-overview-lr
title: "Diagram: System Overview Flowchart"
audience: maintainers, architects, and coding agents
status: current
version: v1.19.0
last_updated: 2026-12-29
owners:
  - internal/services/governance/
  - internal/services/gateway/
  - internal/services/execution/
  - internal/services/harness/
  - internal/services/engine/
  - internal/services/
related:
  - docs/architecture/overview.md
  - docs/architecture/governance.md
  - docs/architecture/gateway.md
  - docs/architecture/operator.md
  - docs/architecture/engine.md
  - docs/architecture/agents.md
when_to_read: Visualizing end-to-end execution flow from client intent to local execution boundary.
do_not_use_for:
  - Detailed state machine transitions (see graph-operator-lifecycle.md)
  - Network and port topology (see graph-gateway-fleet-single-host-http-mtls.md)
---

# Diagram: System Overview Flowchart

Traces governed intent from a client through Gateway admission (L1–L3 coordination), Operator pre-dispatch verification (L4 Warden), L5 Actuator execution, local audit evidence commitment, and target runtime execution.

```mermaid
flowchart LR
    Client["Human · AI Agent · ztd harness proxy · Enrolled App"]
    Gateway["Governance Gateway (ztdg)<br/>Single HTTPS :8443 (PQ TLS 1.3 ML-KEM + ML-DSA-65)<br/>Identity binding · Envelope admission · L1 Doctrine + DataFlowPolicyGuard<br/>L2 Consensus (Tribunal / System One or bound app) · L3 Notary"]
    Operator["Governed Operator (ztdo)<br/>Embedded or Outbound (HOST / WORKSPACE_ONLY)"]
    L4Warden["L4 Warden<br/>Nonce · Hash · Expiry · State Root<br/>Local L1 · Posture-required L2/L3"]
    L5Actuator["L5 Actuator<br/>EXECUTING receipt · Commitment · UEI rehydrate<br/>JIT capability · OS kernel sandbox · Dispatch · Final receipt"]
    EventsStore["Local-First Events Store (events)<br/>Commitment Ledger · Encrypted Git File Ledger"]
    Target["Target Runtime<br/>(Host OS · ZTD Engine / Providers · Downstream MCP/A2A)"]

    Client --> Gateway
    Gateway -->|"Outbound PQ mTLS · cmd:* channel"| Operator
    Operator --> L4Warden
    L4Warden --> L5Actuator
    L5Actuator --> EventsStore
    L5Actuator --> Target
    Target --> L5Actuator
    L5Actuator --> EventsStore
    L5Actuator -.->|"Signed ML-DSA-65 receipt mirror (best-effort)"| Gateway
    Gateway -.-> Client
```

## Ingress Surfaces

The Gateway receives governed work through distinct authenticated ingress paths on its single post-quantum HTTPS `:8443` listener:

- **MCP, Harness Proxy, and A2A**: Ingress requests (`tools/call`, `resources/read`, `prompts/get`, `a2a/call`) — including external coding agents configured via `ztd mcp agent` / `ztd mcp stdio` and OpenAI/Anthropic SDK agents routed through `ztd harness proxy` — are normalized into canonical `GovernanceEnvelope` messages by the MCP gateway layer (`internal/services/mcp/gateway.go`). Under `consensus` and `notary`, the Gateway coordinates L2 consensus votes on state-change actions. Under `ratify` and `notary`, it suspends mutations for L3 human approval. Read-only and observation actions get no L2 vote round.
- **Governed HTTP Dispatch & Tribunal Intents**: Authenticated callers submit an `event_type` and serialized payload to `POST /api/v1/operators/commands` (`internal/services/gateway/dispatch_service.go`), or plain-language intents to `POST /api/v1/operators/intents`. The Gateway wraps the command into a `GovernanceEnvelope`, runs L1 Doctrine (and `DataFlowPolicyGuard` when `--policy-guard` is enabled), and dispatches it to the target Operator session.
- **Direct Envelope Ingress**: Authorized CLI or application workload identities submit pre-formed protojson envelopes to `POST /api/v1/governance/envelopes`.

## Verification and Execution

1. **L4 Warden Pre-Dispatch Gate**:
   - Durably reserves transaction nonces in SQLite (replay protection).
   - Validates envelope TTL expiry and decodes typed action payloads.
   - Re-runs L1 Doctrine heuristics locally at the execution site (including `FileEdit`/`FileRestore` protected-path doctrine).
   - Recomputes and verifies the deterministic transaction hash (`Envelope.TransactionHash` and `Envelope.Id`).
   - Verifies the state Merkle root against the local current state root, or against a state root carried in the verification context when one is present.
   - Validates required L2 Consensus ML-DSA-65 quorum signatures (state-change actions only, `governance.L2Enforced`) and L3 Notary human proofs (WebAuthn passkey assertions or enrolled CLI ML-DSA-65 certificate signatures, `governance.L3Required`) according to the active posture.
2. **L5 Actuator Execution Boundary**:
   - Signs and persists the initial `EXECUTING` `EventReceipt` (ML-DSA-65).
   - Appends a signed `CommitmentAttestation` to the local SQLite commitment ledger.
   - Rehydrates its own scrubbed `{{UEI_<owner>_N}}` tokens in place via `ScrubbingService`.
   - Mints a JIT capability bound to the transaction hash and to the verified envelope expiry.
   - Dispatches the command to the registered execution handler (applying unprivileged OS kernel confinement via Linux Landlock LSM + Seccomp-BPF + `setrlimit` or macOS Seatbelt where configured, encrypted Git File Ledger bracketing for file mutations, and optional in-process ZTD Engine `--inference-engine` with opt-in `--inference-engine-decode-guard` for local inference).
   - Dissolves the capability after the handler returns.
   - Scrubs handler output into the signed result summary (fixed text when no scrubber is active) and signs the final `COMPLETED` or `FAILED` `EventReceipt`.
   - Persists the final receipt as the current event receipt on the local `events` chain, then publishes it to `receipts:<operator-id>:<operator-session-id>` as a best-effort mirror. Local storage remains strictly authoritative.
