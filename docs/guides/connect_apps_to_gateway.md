---
doc_id: connect_apps_to_gateway
title: Connect Apps to Gateway
audience: application developers and system integrators
status: current
version: v1.19.0
last_updated: 2026-12-29
owners:
  - docs/guides/connect_apps_to_gateway.md
  - internal/services/gateway/
related:
  - docs/guides/build_apps.md
  - docs/guides/connect_frontend_to_gateway.md
  - docs/architecture/agents.md
  - docs/architecture/protocol.md
when_to_read: Connecting applications, SDKs, agent frameworks, or data pipelines to the ztd Gateway across MCP, A2A, HTTP dispatch, and document store APIs.
do_not_use_for:
  - Frontend browser integration and WebAuthn (docs/guides/connect_frontend_to_gateway.md)
  - Operator enrollment and deployment (docs/guides/connect_operator_to_gateway.md)
  - Full protocol wire specifications (protocol/docs/spec.md)
---

# Connect Apps to ztd Gateway

## Overview

The ztd Gateway serves as the central Policy Decision Point (PDP) for governed AI-agent mutations, while the executing Operator independently re-verifies envelopes and enforces L4/L5 execution boundaries. Clients connect via multiple protocol surfaces: MCP (Model Context Protocol), A2A (Agent-to-Agent), direct governance envelopes, the read-only document store API, governed HTTP dispatch (`POST /api/v1/operators/commands` for CLI mTLS sessions), audit ingest (`POST /api/v1/audit/records` for CLI mTLS sessions), and WebSocket pub/sub (`wss://<gateway>:8443/api/v1/pubsub/stream` for Operator and CLI mTLS sessions).

For architectural patterns and state models, see [Build Applications](./build_apps.md). For trust boundaries and ingress analysis, see [AI Agents and the ztd Governance Boundary](../architecture/agents.md).

### Prerequisites

- A running Gateway instance (`./ztd gw start` or `make up`).
- Enrolled CLI or application credentials with trust in the Gateway CA bundle at `.ztd/pki/trust/ztdg-ca-bundle.pem`.
- Enrolled identities held by `ztd`. The Gateway issues certificates but never possesses client private keys, and the client keys that `ztd` generates are sealed (see the note under Connectivity Methods).

By default the Gateway binds to `127.0.0.1` (`--listen-host`) and serves HTTPS on port 8443 (`--https-port`); it has no plain-HTTP listener. When the default port is already in use, startup selects a nearby free port (`ResolveGatewayPort` in `internal/config/config.go`).

---

## Gateway Surfaces and Ports

The Gateway exposes one protocol surface:

| Surface | Port (default) | Purpose |
| :--- | :--- | :--- |
| **HTTPS Surface** | 8443 (`--https-port`) | Health, PKI discovery, binary downloads, bootstrap, CLI recovery, platform enrollment, and API routes for governance, MCP/A2A, document store, and WebSocket pub/sub. Each route has an auth mode (public, mTLS, web session, dual, or JWT) |

The TLS handshake requests but does not require a client certificate; the auth mode for each route is set by the route classification in `internal/services/gateway/gateway_auth.go`. Unclassified routes default to mTLS.

---

## Connectivity Methods

> **Identity keys are sealed.** The CLI key, each app key, and the pending enrollment state under `.ztd/` are sealed under the keystore master key (the OS keyring, or an ssh-agent). External processes, `curl`, and SDKs cannot read them. `ztd` unseals them in process: use `ztd` commands for Gateway requests, and put `ztd mcp stdio` (add `--app <name>` for an app identity) in front of any MCP client. A missing or locked master key fails closed, and a plaintext key file at a sealed path is refused with `ErrIdentityFilePlaintext`. See `docs/architecture/encryption.md` (`INV-ENC-STORE-06`).
>
> The HTTP sections below document the wire contract as method, path, and body. Routes that require mTLS, including the governance, audit, document store, and dispatch routes, authenticate with a client certificate chained to the Gateway CA bundle (`.ztd/pki/trust/ztdg-ca-bundle.pem`); the private key for that certificate must be held by the client process that makes the call. The Gateway classifies each HTTPS route by auth mode, and unclassified routes default to mTLS. When JWKS is configured, the MCP and A2A endpoints authenticate with JWT instead.

### 1. Model Context Protocol (MCP)

The Gateway exposes a streamable HTTP MCP endpoint at `/mcp`.

MCP clients connect through the stdio bridge, which holds the mTLS session and unseals the identity in process. Configure and enroll supported agents (`claude`, `cline`, `codex`, `cursor`, `devin`, `gemini`, `goose`, `hermes`, `openclaw`, `opencode`, `vscode`) with `./ztd mcp agent setup <agent>`, verify lockdown with `./ztd mcp agent verify <agent>`, print the client configuration with `./ztd mcp agent show <agent>`, or add it by hand:

```json
{
  "mcpServers": {
    "ztd-native": {
      "command": "/path/to/ztd",
      "args": ["mcp", "stdio"]
    }
  }
}
```

For an enrolled application identity, append `"--app", "etl-service"` to `args`. The bridge carries MCP requests to the `/mcp` endpoint; a tool call body is:

```json
{
  "jsonrpc": "2.0",
  "method": "tools/call",
  "params": {
    "name": "run_shell_command",
    "arguments": { "command": "ls", "args": ["-la"] }
  },
  "id": 1
}
```

`run_shell_command` takes one executable in `command` and its argv as separate strings in `args`. A `command` string containing spaces is rejected with the argv form to send instead, and shell-injection patterns are rejected. The executable is launched directly, except that a file starting with `#!` or a command not found on `PATH` runs through `sh -c`. Do not rely on pipes, redirects, globs, or substitutions.

#### Downstream MCP Egress

Configure downstream MCP servers when starting the Gateway:

**Subprocess Downstream (stdio):**
```bash
./ztd gw start \
  --mcp-downstream-cmd npx \
  --mcp-downstream-args '-y,@modelcontextprotocol/server-filesystem,/var/data'
```

**HTTP Downstream:**
```bash
./ztd gw start \
  --mcp-downstream-url http://localhost:3000
```

`--mcp-downstream-cmd` and `--mcp-downstream-url` are mutually exclusive. Downstream tool output is scrubbed before it leaves the Gateway, and each downstream call is recorded in the Gateway's Local-First Events Store.

#### Governed SDK Proxy (`ztd harness proxy`)

Unmodified OpenAI and Anthropic SDK agents (LangGraph, CrewAI, AutoGen, custom loops) can connect to a loopback governed proxy started with `./ztd harness proxy` (`--app <name>` with either an upstream provider URL or `--formation` for Gateway-routed formation inference). The proxy intercepts emitted `tool_calls` / `tool_use` blocks and routes each call through Gateway `/mcp` with full L1–L5 governance and optional `--policy-guard`. See [Universal BYOA Agent Harness](../architecture/agents.md#universal-byoa-agent-harness-ztd-harness) and `./ztd harness proxy --help`.

---

### 2. Agent-to-Agent (A2A)

The Gateway accepts JSON-RPC 2.0 skill invocations as `POST /api/v1/a2a/call` over mTLS with `Content-Type: application/json`:

```json
{
  "jsonrpc": "2.0",
  "method": "a2a/call",
  "params": {
    "skill_name": "data.process",
    "payload": { "input": "payload-data" }
  },
  "id": 1
}
```

---

### 3. Governed Operator HTTP Dispatch

CLI-authenticated clients dispatch host operations through `POST /api/v1/operators/commands` over mTLS, authenticating with the enrolled CLI certificate, `X-ZTD-CLI-Session-ID` header, and `Content-Type: application/json` (application and Operator certificates are rejected with HTTP 403 by the mTLS identity route allowlist):

```json
{
  "target_operator_session_id": "<operator-session-id>",
  "event_type": "ztd.v1.operator.filesystem.read.requested",
  "payload": "<base64-encoded-payload-bytes>"
}
```

For an interactive equivalent from the CLI, run a governed command with `./ztd operator run <operator-session-id> --cmd "<command>"`.

---

### 4. Direct Governance Envelope

Clients with enrolled CLI or application mTLS identities submit canonical protojson `GovernanceEnvelope` transactions directly as `POST /api/v1/governance/envelopes` over mTLS with `Content-Type: application/json` (Operator certificates are rejected by the mTLS identity route allowlist, and caller-supplied `posture` values are rejected). Application certificates may submit platform document writes (`DOCUMENT_UPDATE` or `DOCUMENT_DELETE`) or Operator-bound envelopes whose `acting_app_id` and `requestor_user_id` match the certificate SANs. The request body is the complete envelope JSON (see [Build Applications](build_apps.md) for construction).

---

### 5. WebSocket Pub/Sub

The Gateway provides mTLS-authenticated real-time pub/sub at `wss://<gateway>:8443/api/v1/pubsub/stream` for Operator and CLI mTLS identities (application certificates are rejected by the mTLS identity route allowlist). The wire format is binary protobuf messages of type `ztd.pubsub.v1.PubSubMessage`.

Canonical channels include:
- `cmd:<operator_id>:<operator_session_id>`: Gateway-to-Operator governed envelope delivery.
- `results:<operator_id>:<operator_session_id>`: Operator execution results.
- `receipts:<operator_id>:<operator_session_id>`: Operator receipts, processed by the Gateway.
- `heartbeat:<operator_id>:<operator_session_id>`: Operator liveness telemetry.

---

### 6. Document Store API

Read documents with `GET /api/v1/data/{collection}/{id}` and query them with `POST /api/v1/data/{collection}/_query`. `GET /api/v1/data/settings` reads platform settings. From the CLI:

```bash
# List a collection, or read one document
./ztd gw data store --collection settings
./ztd gw data store --collection settings --document-id platform_settings
```

The query endpoint is `POST /api/v1/data/{collection}/_query` over mTLS with `Content-Type: application/json`:

```json
{
  "filters": [
    { "field": "status", "op": "==", "value": "open" }
  ],
  "limit": 10
}
```

The data API is read-only. Direct document writes (`POST`, `PUT`, `PATCH`, `DELETE`) and settings writes return HTTP 405 for every collection and authenticated identity. The query endpoint's `POST` remains a read. Submit application record changes through classified governed actions; platform authority records such as users, signers, revocations, and settings use their owning enrollment and management workflows and cannot be written through the generic data API. See [Authentication Architecture](../architecture/auth.md#route-classification-inv-auth-route) for the admission invariant.

---

## Application Enrollment

Enroll an application workload using owner-approved platform enrollment:

```bash
./ztd auth enroll app etl-service
```

This generates an ML-DSA-65 private key and CSR locally, then submits an enrollment request to the Gateway. From the Gateway working directory the request trusts the local Gateway CA bundle. A remote workload without that bundle passes `--link-key <key>`, a one-time Device Link Key the owner mints with `./ztd auth link-key`, `./ztd operator link-key`, or the Console Deploy panel; the key pins the Gateway Root CA during the TLS 1.3 handshake, and only its Root CA fingerprint (not the secret) is kept for resuming a pending request. A reused key fails with `ErrDeviceLinkKeyConsumed` and clears the pending request; mint a new key and run enrollment again. Under `doctrine` and `consensus`, an authenticated owner approves inline. Under `ratify` and `notary`, approval requires a passkey at the printed URL. Without an owner CLI identity, the command prints the approval command. The platform owner runs it with the request ID that enrollment printed (shown here as `REQUEST_ID`):

```bash
./ztd auth enroll approve "$REQUEST_ID" --yes
```

Upon approval, the certificate carrying `spiffe://ztd.local/app/etl-service` is stored and an `AppPolicy` is registered. The application's private key stays sealed under the keystore master key; use it through `./ztd mcp stdio --app etl-service` or other `ztd` commands.

### Consensus Members

A consensus member is an enrolled application bound into the Gateway's K-of-N consensus set. Enroll each member with `./ztd auth enroll app <name> --signing-key`, then bind the set with `./ztd consensus enroll app <primary-app> <https-endpoint>` (repeating `--member-app` for every member and passing `--quorum` when there are multiple members), or bind the Gateway-hosted Tribunal panel with `./ztd consensus enroll tribunal --model <tag>`. Clear a bound consensus with `./ztd consensus unbind`. Binding and unbinding are owner-only, traverse governance, and require passkey approval under `ratify` and `notary`. See [Consensus Architecture](../architecture/consensus.md) and `./ztd consensus --help`.

---

## Out-of-Band (OOB) Approval Flow

In `ratify` and `notary` postures, operations requiring human authorization without valid L3 proof are suspended for human approval:

1. Client submits request; Gateway stores transaction in suspended state.
2. Gateway returns an approval URL built from its public base URL and `/api/v1/approve/{tx_hash}`. Opening it redirects to the console at `/console/#approve=<tx_hash>`.
3. User completes WebAuthn passkey assertion in the browser, or approves/denies from an enrolled CLI with `./ztd auth approve <tx_hash> --cli` (or `--deny`).
4. Gateway attaches L3 proof and resumes execution.
5. The approval response carries the resulting signed `EventReceipt`.

---

## Event Receipts

An [Event Receipt](../reference/glossary.md#event-receipt) is the signed evidence for a governed request event. Audit events include receipt stages and other recorded facts; the event-receipt queries select the current signed receipt for each transaction.

List audit events for an operator session with `./ztd gw data audit list --operator-session-id <session-id>`, or aggregate them by type with `./ztd gw data audit summary`. Query one application's records with `--app`, which matches the exact `acting_app_id`, the application's SPIFFE URI (`spiffe://ztd.local/app/<name>`):

```bash
./ztd audit events --app spiffe://ztd.local/app/etl-service
./ztd audit summary --app spiffe://ztd.local/app/etl-service
```

Over HTTP, event receipts are served by `GET /api/v1/audit/event-receipts` (CLI or application mTLS) with an `operator_session_id` or `acting_app_id` query parameter, and exported as JSON by `GET /api/v1/audit/event-receipts/export` (CLI mTLS), which accepts `since`, `acting_app_id`, `operator_session_id`, and `limit` parameters. The list response uses the `event_receipts` key. Every recorded L2 member vote on one transaction is served by `GET /api/v1/audit/consensus-votes?tx_id=<id>` (WebSession or CLI mTLS), oldest first. From the CLI, `./ztd audit votes --tx <transaction-id>` shows the same votes. To write the event receipts to CSV, run `./ztd report all`, which writes `event_receipts.csv` under a timestamped reports directory.

---

## Next Steps

- [Build Applications](build_apps.md) — Application design, envelope serialization, and verification patterns.
- [Connect Frontend to Gateway](connect_frontend_to_gateway.md) — Connect browser frontends with WebAuthn passkeys.
- [Connect Operator to Gateway](connect_operator_to_gateway.md) — Operator enrollment and fleet operations.
- [MCP Specification](../../protocol/docs/mcp.md) — Protocol wire contract for Model Context Protocol.
- [A2A Specification](../../protocol/docs/a2a.md) — Protocol wire contract for Agent-to-Agent communication.
