---
doc_id: diagram-system-50k
title: "Diagram: System Overview 50,000-Foot View"
audience: maintainers, architects, and coding agents
status: current
version: v1.19.0
last_updated: 2026-12-29
owners:
  - cmd/ztd/
  - internal/services/gateway/
  - internal/services/engine/
  - internal/services/harness/
  - internal/services/
related:
  - docs/architecture/overview.md
  - docs/architecture/gateway.md
  - docs/architecture/operator.md
  - docs/architecture/network.md
  - docs/architecture/engine.md
when_to_read: Understanding the high-level architecture, single static binary dual-role model, and zoom series.
do_not_use_for:
  - Detailed service composition (see graph-gateway-services.md)
  - Detailed pre-dispatch verification (see graph-operator-pipeline-l1-l5.md)
---

# Diagram: System Overview 50,000-Foot View

Provides the comprehensive 50,000-foot view of the platform. The single static `ztd` binary deploys into two primary architectural roles:

- **Governance Gateway (Policy Decision Point, PDP)**: Coordinates incoming agent intent, L1 Doctrine and optional `DataFlowPolicyGuard`, L2 Consensus (5-seat Tribunal with optional in-process System One decision controller or an enrolled application), L3 Notary, post-quantum ML-DSA-65 PKI, WebSocket pub/sub brokering, SSE delivery, and async public spectator/Explorer hosting (`PublicSpectatorRuntime.StartAsync`). Sits directly on top of an embedded Operator substrate in the same process when running in Gateway mode.
- **Governed Operator (Policy Execution Point, PEP)**: The execution substrate beneath all operations. Enforces L4 Warden pre-dispatch verification and L5 Actuator execution boundaries (including unprivileged OS kernel sandbox confinement and optional built-in `ztd-engine` in-process inference with opt-in decode-time guards). Deploys embedded within the Gateway for local operations, or as an independent outbound-only Operator process on remote hosts (`HOST` or `WORKSPACE_ONLY` profile).

```mermaid
graph TD
    subgraph GatewayProcess ["Governance Gateway (PDP) — Single Static Binary, Gateway Mode"]
        direction TB

        subgraph GWStack ["Gateway Service Stack"]
            direction TB
            Surfaces["Protocol Surfaces<br/>Single HTTPS :8443 · PQ TLS 1.3 (ML-KEM + ML-DSA-65)<br/>Discovery · Device Link Keys · mTLS · Async Public Mirror (:8081/:8082/:5173)"]
            Services["Core Services<br/>ML-DSA-65 PKI · Auth · Registration · Passkeys"]
            Persistence["Persistence<br/>SQLite Stores · Events & Commitments · Merkle Roots · PublicMirrorStore"]
            Broker["Pub/Sub Broker<br/>PQ mTLS WebSocket Fan-out · cmd:* · receipts:* · renewal:*"]
            MCP["MCP / A2A Gateway<br/>/mcp · /api/v1/a2a/call (when downstream A2A is configured)"]
            Gov["Governance Surface<br/>L1 Doctrine + DataFlowPolicyGuard · L2 Consensus (Tribunal / System One or app) · Dispatch"]
            SSE["SSE Event Bridge<br/>Cursor Fetch /api/v1/sse/events · Live Stream /api/v1/sse/stream"]
        end

        subgraph OpSubstrate ["Operator Substrate (PEP) — Embedded"]
            direction TB
            Loopback["Loopback Pub/Sub Bridge"]
            L4["L4 Warden<br/>Re-validates L1 · State Root · L2 · L3"]
            L5["L5 Actuator<br/>JIT Capability · Kernel Sandbox · ZTD Engine · Signed Receipt"]
            Loopback --> L4 --> L5
        end

        Gov -- "ProcessEnvelope (synchronous, in-process)" --> L4
        Broker -- "Loopback publish" --> Loopback
        MCP -- "Envelope admission" --> Gov
    end

    subgraph RemoteHost ["Remote Host — Outbound Governed Operator (Zero Inbound Ports)"]
        direction TB
        RemoteOp["Governed Operator (PEP)<br/>Same Binary · operator start (HOST / WORKSPACE_ONLY)"]
        RemoteL4["L4 Warden<br/>Re-validates L1–L3 locally"]
        RemoteL5["L5 Actuator<br/>Kernel Sandbox · ZTD Engine / Decode Guard · Signed ML-DSA-65 Receipt"]
        RemoteLedger[("Local LFEA Store<br/>Events DB · Commitment Ledger · Encrypted Git File Ledger")]
        RemoteOp --> RemoteL4 --> RemoteL5 --> RemoteLedger
    end

    subgraph Clients ["Clients & Workloads"]
        Agent["AI Agents & Harnesses<br/>(ztd mcp agent / stdio · ztd harness proxy)"]
        BYO["CLI / BYO App<br/>(Envelope or Dispatch)"]
        Browser["Browser · Console (/console/)<br/>& Evaluation Explorer"]
    end

    Agent -. "PQ mTLS (or JWT when JWKS configured) · Streamable HTTP" .-> Surfaces
    BYO -. "PQ mTLS · HTTPS :8443" .-> Gov
    Browser -. "PQ TLS 1.3 HTTPS :8443 · WebAuthn Session" .-> Surfaces

    Broker -. "Outbound-only PQ mTLS WSS<br/>cmd:&lt;id&gt;:&lt;session&gt;" .-> RemoteOp
    RemoteOp -. "receipts:&lt;id&gt;:&lt;session&gt;<br/>Signed ML-DSA-65 EventReceipt" .-> Broker
```

## Architecture Zoom Series

This diagram anchors the platform architecture zoom series:

1. **50k ft (This Document)**: Platform overview, dual-role single binary model, and Gateway/Operator relationship.
2. **Fleet Topology** ([graph-gateway-fleet-single-host-http-mtls.md](./graph-gateway-fleet-single-host-http-mtls.md)): Network port assignments, post-quantum mTLS boundaries, and remote host deployments.
3. **Gateway Services** ([graph-gateway-services.md](./graph-gateway-services.md)): Internal Gateway service layers, dependency graphs, protocol endpoints, async public spectator runtime, and in-process substrate layering.
4. **Operator Pipeline** ([graph-operator-pipeline-l1-l5.md](./graph-operator-pipeline-l1-l5.md)): Detailed five-layer governance interlock, L4 Warden verification, and L5 Actuator execution.
5. **Operator Lifecycle** ([graph-operator-lifecycle.md](./graph-operator-lifecycle.md)): State machine covering Device Link Key enrollment, connection, binding, liveness tracking, and termination.

## Key Architectural Invariants

- **Single Binary Architecture**: The single static binary (`ztd`) runs as Gateway (`ztd gw start --posture <posture>`), Operator (`ztd operator start`), standalone engine (`ztd engine serve`), or BYOA proxy (`ztd harness proxy`), with native host builds linking `llama.cpp` directly into the binary for `--inference-engine`.
- **Single-Port Post-Quantum Transport**: All Gateway traffic shares HTTPS `:8443` with TLS 1.3 ML-KEM key exchange and ML-DSA-65 certificates; there is no plain-HTTP bootstrap port.
- **Layered Substrate**: The Gateway is not an isolated service; it is an administrative service stack layered directly over the in-process Operator substrate. Embedded Operator commands run in-process through the Loopback Pub/Sub Bridge (`pubsub.NewInProcessPubSubClient`) and do not traverse network sockets.
- **Listener Isolation**: Remote Operators open **no inbound listening ports**, connecting strictly outbound to the Gateway via post-quantum mTLS WebSockets.
- **Session-Scoped Channels**: Work is multiplexed across channels addressed by operator and operator session identity (`cmd:<id>:<session>`, `receipts:<id>:<session>`).
- **Local-First Events Architecture (LFEA)**: Each executing Operator is authoritative for its local events database, Commitment Ledger, and encrypted Git File Ledger. Gateway receipt copies are best-effort projections, never the source of truth.
