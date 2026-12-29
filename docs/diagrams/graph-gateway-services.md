---
doc_id: diagram-gateway-services
title: "Diagram: Gateway Service Stack"
audience: maintainers, architects, and coding agents
status: current
version: v1.19.0
last_updated: 2026-12-29
owners:
  - internal/services/gateway/
  - internal/cli/serve/gateway.go
related:
  - docs/architecture/overview.md
  - docs/architecture/gateway.md
  - docs/architecture/operator.md
  - docs/architecture/governance.md
when_to_read: Understanding Gateway internal architecture, dependency graphs, protocol routers, and in-process operator substrate layering.
do_not_use_for:
  - Remote operator lifecycle state machine (see graph-operator-lifecycle.md)
  - Full platform 50k ft overview (see graph-system-50k.md)
---

# Diagram: Gateway Service Stack

Depicts the internal service architecture of the Governance Gateway (`GatewayModeService` in `internal/services/gateway/gateway_service.go`) running in Gateway mode. The Gateway acts as the Policy Decision Point (PDP), coordinating L1–L3 governance layers, platform PKI, routing, pub/sub brokering, and SSE delivery, layered on top of an embedded Operator substrate (PEP) that handles L4 verification and L5 execution.

```mermaid
graph TD
    subgraph GatewayServices ["Gateway Service Stack (PDP) — Coordinates L1–L3"]
        direction TB

        subgraph Edge ["1 — Protocol Surfaces"]
            direction LR
            HTTPS["HTTPS :8443 (single PQ TLS 1.3 listener)<br/>ML-KEM + ML-DSA-65 · CA discovery · Health · Link-key enrollment<br/>mTLS · Web session · Dual auth · Console SPA (/console/)"]
            Spectator["PublicSpectatorRuntime (StartAsync)<br/>:8081 ingest · :8082 mirror · :5173 explorer<br/>HTTP 503 + Retry-After until parallel verify completes"]
        end

        subgraph Core ["2 — Core Services"]
            direction LR
            PKI["Root CA / PKI (ML-DSA-65)<br/>CSR enrollment · SPIFFE SANs · DeviceLinkKeyService"]
            Auth["Auth Middleware<br/>Route classification (RouteAuthRegistry)"]
            Reg["Registration Service<br/>Operator slots · Session binding"]
            Passkey["Passkey Handler<br/>WebAuthn assertions & L3"]
        end

        subgraph AppLayer ["3 — Application Layer"]
            direction LR
            subgraph MCP ["MCP / A2A Gateway"]
                MCPEndpoint["Unified MCP Endpoint<br/>/mcp · JSON-RPC dispatch"]
                A2A["A2A Endpoint<br/>/api/v1/a2a/call"]
                MCPGW["MCP Gateway<br/>Envelope normalization · L1 scan"]
            end
            subgraph Governance ["Governance Surface"]
                EnvelopeRx["Envelope Reception<br/>POST /api/v1/governance/envelopes"]
                Dispatch["Operator & Inference Dispatch<br/>L1 Doctrine + DataFlowPolicyGuard<br/>/operators/commands · /inference/dispatch"]
                Consensus["Consensus Service<br/>L2 ML-DSA-65 votes (Tribunal / System One or bound app)"]
            end
            subgraph Delivery ["Delivery, Observation & Mirror"]
                SSE["SSE Event Bridge<br/>Cursor Fetch · Live Stream"]
                Observe["Observe, Eval & Mirror<br/>Read projections · Producer ingest · PublicBucketPublisher"]
            end
        end

        subgraph Broker ["4 — Pub/Sub Broker"]
            WSSHandler["WebSocket Handler (PQ mTLS)<br/>cmd:* · results:* · heartbeat:* · receipts:* · renewal:*"]
        end

        subgraph Data ["5 — Persistence Layer"]
            direction LR
            DocStore["Document Store<br/>JSON CRUD · Collection/ID"]
            KVStore["KV Store<br/>TTL-aware ephemeral state"]
            BlobStore["Blob Store<br/>Binary attachments"]
            SSEStore["SSE Event Store<br/>Append · cursor backfill"]
            AuditDB["Local-First Events Store & Git Ledger<br/>Chained events · Commitments · Encrypted snapshots"]
            StateRoot["State Root Service<br/>Merkle root tracking"]
            MirrorDB["PublicMirrorStore<br/>mirror.db + content-addressed proofs"]
        end

        HTTPS --> PKI
        HTTPS --> Auth
        Reg --> DocStore
        Spectator --> MirrorDB

        Dispatch --> Consensus
        MCPEndpoint --> MCPGW
        A2A --> MCPGW

        Dispatch -- "Remote operator (cmd publish)" --> WSSHandler
        SSE --> SSEStore
        Observe --> DocStore
        Observe --> MirrorDB

        DocStore -- "dirty trigger" --> StateRoot
        KVStore -- "dirty trigger" --> StateRoot
        BlobStore -- "dirty trigger" --> StateRoot
    end

    subgraph OperatorSubstrate ["Operator Substrate (PEP) — Owns L4–L5"]
        direction TB
        LoopbackBridge["InProcessPubSubClient<br/>(broker cmd delivery)"]
        Warden_Entry["OperatorPubSubService<br/>ProcessEnvelope (in-process)"]
        Warden["L4 Warden<br/>Pre-dispatch verification"]
        Actuator["L5 Actuator<br/>OS kernel sandbox · CapabilityHandlers<br/>(data · ZTD Engine / llama.cpp · observer · provenance)"]
        LoopbackBridge --> Warden_Entry
        Warden_Entry --> Warden --> Actuator
    end

    EnvelopeRx -- "ProcessEnvelope (direct)" --> Warden_Entry
    MCPGW -- "Gateway-local (direct)" --> Warden_Entry
    MCPGW -- "Resume outbound suspension" --> Dispatch
    Dispatch -- "Embedded operator (direct)" --> Warden_Entry
    WSSHandler -- "Loopback publish" --> LoopbackBridge
    Actuator -- "EventReceipt + Ledger" --> AuditDB
```

## Service Stack Composition

The Gateway coordinates policy decisions through five structured tiers:

1. **Protocol Surfaces**:
   - A single post-quantum TLS 1.3 (`ML-KEM` + `ML-DSA-65`) HTTPS listener on port `8443` serves health, CA discovery, Device Link Key enrollment, authenticated APIs, the Console SPA (`/console/`), passkey challenges, WebSocket pub/sub streams, and mTLS endpoints. There is no plain-HTTP bootstrap listener.
   - `PublicSpectatorRuntime.StartAsync` binds the auxiliary loopback spectator listeners (`127.0.0.1:8081` ingest, `127.0.0.1:8082` mirror, `127.0.0.1:5173` Explorer) immediately and serves HTTP `503` with `Retry-After: 5` while `PublicMirrorStore` verifies its chain and proofs in parallel in the background.
2. **Core Security Services**:
   - `PKIAuthority`: Manages ML-DSA-65 Root, Hub, Operator, and Peer CAs, signing CSRs with SPIFFE URI SANs under `ztd.local`; `DeviceLinkKeyService` mints short-lived, one-time CA-fingerprint-pinned enrollment keys (`ztd_dlk_*`).
   - `AuthService.Middleware`: Evaluates routes against `RouteAuthRegistry` (`RouteAuthNone`, `RouteAuthMTLS`, `RouteAuthWebSession`, `RouteAuthDual`).
   - `PasskeyService`: Executes passkey (WebAuthn) registration and assertion ceremonies and brokers L3 proofs.
3. **Application Ingress**:
   - MCP and A2A calls (including `ztd mcp stdio` and `ztd harness proxy`) are normalized into typed `GovernanceEnvelope` messages by the MCP gateway service.
   - L1 Doctrine (with optional `DataFlowPolicyGuard` when `--policy-guard` is enabled) screens payloads before L2/L3 coordination.
   - The Consensus Service routes L2 ML-DSA-65 votes to the bound consensus provider: the Gateway-hosted 5-seat Tribunal panel (`tribunal`, supporting generative or single-pass System One decision models) or an enrolled application (`application`). Only state-change actions receive an L2 vote round.
   - `DispatchApprovalCoordinator` and `mcp.EnvelopeSuspender` hold transactions suspended pending an L3 proof.
4. **Pub/Sub Brokering**:
   - Coordinates outbound post-quantum mTLS WebSocket connections from remote Operators across the `cmd:`, `results:`, `heartbeat:`, `receipts:`, and `renewal:` channel prefixes.
5. **Operator Substrate**:
   - The Gateway process embeds an in-process Operator substrate with enabled capability handlers (`pubsub.NewCapabilityHandlers`, including optional in-process ZTD Engine `--inference-engine` or managed `llama-server`). Gateway-local envelopes call `OperatorPubSubService.ProcessEnvelope` directly, which runs the L4 Warden and L5 Actuator in-process. Broker `cmd:` traffic reaches the embedded Operator through `InProcessPubSubClient` rather than a network socket.
