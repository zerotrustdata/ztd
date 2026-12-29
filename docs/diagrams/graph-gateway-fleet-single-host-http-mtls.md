---
doc_id: diagram-gateway-fleet-topology
title: "Diagram: Gateway Fleet Host Topology"
audience: maintainers, architects, and coding agents
status: current
version: v1.19.0
last_updated: 2026-12-29
owners:
  - internal/services/gateway/
  - internal/services/network/
related:
  - docs/architecture/overview.md
  - docs/architecture/network.md
  - docs/architecture/operator.md
  - docs/architecture/gateway.md
when_to_read: Visualizing platform fleet network topologies, port allocations, mTLS boundaries, and outbound operator communication.
do_not_use_for:
  - Detailed internal gateway service layout (see graph-gateway-services.md)
  - Pre-dispatch verification sequence (see graph-operator-pipeline-l1-l5.md)
---

# Diagram: Gateway Fleet Host Topology

Depicts the standard fleet topology: a centralized Governance Gateway (Policy Decision Point, PDP) coordinating client ingress and one or more outbound Governed Operators (Policy Execution Points, PEP) deployed on sovereign host nodes.

```mermaid
graph TD
    subgraph Clients ["Clients — Ingress Boundaries"]
        MCP["MCP Agents & BYOA Harnesses<br/>(ztd mcp agent / stdio · ztd harness proxy)"]
        CLI["CLI / Enrolled App<br/>(Direct envelope / governed dispatch)"]
        Browser["Browser<br/>(Console SPA at /console/)"]
    end

    GW["Governance Gateway (PDP)<br/>Single HTTPS :8443 listener (PQ TLS 1.3 ML-KEM + ML-DSA-65)<br/>Device Link Key enrollment · PKI · L1 + PolicyGuard · L2–L3 · Pub/Sub Broker · SSE<br/>Optional local loopback listeners: :8081 ingest · :8082 mirror · :5173 explorer"]

    subgraph Fleet ["Sovereign Hosts — Outbound-Only PEP (Zero Inbound Ports)"]
        O1["Governed Operator · data<br/>HOST or WORKSPACE_ONLY · OS kernel sandbox<br/>cmd:&lt;operator_id&gt;:&lt;operator_session_id&gt;"]
        O2["Governed Operator · inference / observer / provenance<br/>ZTD Engine (--inference-engine) · llama.cpp · Ollama · Hosted"]
        D1[("Per-Operator Local Store (LFEA)<br/>SQLite events DB · Commitment Ledger · Git File Ledger")]
        D2[("Per-Operator Local Store (LFEA)<br/>SQLite events DB · Commitment Ledger · Prompt Cache")]
        O1 --- D1
        O2 --- D2
    end

    MCP -. "MCP / A2A · PQ mTLS by default, JWT when JWKS configured<br/>/mcp · /api/v1/a2a/call" .-> GW
    CLI -. "HTTPS :8443 · PQ TLS 1.3 · per-route auth" .-> GW
    Browser -. "HTTPS :8443 · PQ TLS 1.3 · WebAuthn session cookie" .-> GW

    GW -. "Operator-initiated PQ mTLS WebSocket<br/>/api/v1/pubsub/stream · publish cmd:*" .-> O1
    GW -. "Operator-initiated PQ mTLS WebSocket<br/>/api/v1/pubsub/stream" .-> O2
    O1 -. "Signed ML-DSA-65 receipts<br/>(best-effort mirror)" .-> GW
    O2 -. "Signed ML-DSA-65 receipts<br/>(best-effort mirror)" .-> GW
```

## Ingress Paths

| Path | Primary Client | Gateway Surface | Policy Execution Point (PEP) |
| :--- | :--- | :--- | :--- |
| **Gateway MCP / Harness / A2A** | AI coding agents (`ztd mcp agent`, `ztd mcp stdio`), OpenAI/Anthropic SDK agents (`ztd harness proxy`), A2A callers | `/mcp`, `/api/v1/a2a/call` | Embedded Operator substrate or bound outbound Operator (`cmd:` channel) |
| **Governed HTTP Dispatch** | Enrolled Applications, CLI (`ztd operator run`, `ztd eval`) | `POST /api/v1/operators/commands`, `POST /api/v1/operators/intents` | Embedded Operator substrate or outbound Operator (`cmd:` channel), per operator type |
| **Direct Envelope Ingress** | CLI, agent harness clients | `POST /api/v1/governance/envelopes` | Embedded Operator substrate (in-process) |
| **SSE Telemetry** | Browsers, CLI (`ztd tui`, `ztd eval`) | `GET /api/v1/sse/stream` | Telemetry stream only; not an execution path |

## Key Architectural Boundaries

- **Single-Port Post-Quantum HTTPS/mTLS (`:8443`)**: There is no plain-HTTP `:8080` bootstrap port. Discovery, health, CA bundle retrieval, Device Link Key (`--link-key`) enrollment, Console SPA, MCP/A2A, and Operator mTLS WebSockets share the single `:8443` listener enforcing TLS 1.3 with post-quantum ML-KEM key exchange and ML-DSA-65 certificates (`internal/certs/embed.go`).
- **Unified Binary, Distinct Modes**: A single static binary (`ztd`) runs as Gateway (`ztd gw start`) or Operator (`ztd operator start`). Gateway mode embeds an in-process Operator substrate for local execution; native host builds also link `llama.cpp` directly into the binary for `--inference-engine` (`ztd-engine`).
- **Listener Isolation**: Remote Operators (including ephemeral cloud sandboxes and `WORKSPACE_ONLY` mobile Operators) establish outbound post-quantum mTLS WebSocket connections to `/api/v1/pubsub/stream`. Operators expose no inbound listeners; `ztd operator start` has no listen flags.
- **Gateway Auxiliary Listeners**: Defaults from `ztd gw start --help`: `--listen-host` `127.0.0.1`; public spectator private ingest `127.0.0.1:8081` and public read mirror `127.0.0.1:8082` (bound unless `--public-spectator=false`); eval explorer `127.0.0.1:5173` (serves the feed's read routes); pprof disabled unless `--pprof-listen` is set. `PublicSpectatorRuntime.StartAsync` binds the spectator listeners immediately and returns HTTP `503` with `Retry-After: 5` while parallel store verification completes in the background.
- **Local-First Events Architecture (LFEA)**: Each Operator strictly owns its local SQLite `events` database, Commitment Ledger, and encrypted Git File Ledger under `.ztd/`. Receipts published back to the Gateway are best-effort projections and never override local state.
