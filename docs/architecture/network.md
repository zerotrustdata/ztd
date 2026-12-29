---
doc_id: network
title: Network Architecture
audience: maintainers and coding agents
status: current
version: v1.19.0
last_updated: 2026-12-29
owners:
  - internal/services/gateway/
  - internal/services/network/
  - internal/services/webegress/
  - internal/netutil/port_probe.go
  - internal/pkg/ssh/dialer.go
  - internal/constants/ports.go
  - internal/constants/channels.go
  - protocol/workload_identity.go
related:
  - docs/architecture/auth.md
  - docs/architecture/gateway.md
  - docs/architecture/operator.md
  - docs/architecture/sse.md
when_to_read: Understanding platform networking, PKI hierarchy, TLS/mTLS enforcement, SPIFFE identity formats, port topology, pub/sub communication, and network identity detection.
do_not_use_for:
  - Authentication and session lifecycle mechanics (docs/architecture/auth.md)
  - Gateway operational modes and policy decision points (docs/architecture/gateway.md)
  - Operator local execution and L4/L5 verification (docs/architecture/operator.md)
  - Server-Sent Events event framing and consumer routing (docs/architecture/sse.md)
---

# Network Architecture

## Purpose

Documents the network architecture of the ztd platform: the Public Key Infrastructure (PKI), SPIFFE workload identity formats, TLS 1.3 transport security, consolidated port topology, outbound-only pub/sub communication patterns, listener isolation, and automated network identity detection.

## Quick index

- [Purpose](#purpose)
- [Invariants](#invariants)
- [Owned surfaces](#owned-surfaces)
- [PKI Hierarchy and Trust Anchors](#pki-hierarchy-and-trust-anchors)
- [Workload Identity Format (SPIFFE)](#workload-identity-format-spiffe)
- [Transport Security and mTLS Handshake](#transport-security-and-mtls-handshake)
- [Port Topology and Router Classification](#port-topology-and-router-classification)
- [Listener Isolation: Outbound-Only Operators](#listener-isolation-outbound-only-operators)
- [Network Identity Detection and SAN Drift](#network-identity-detection-and-san-drift)
- [Procedures](#procedures)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

Key invariant groups: [PKI and Cryptography](#pki-and-cryptography-inv-net-pki), [Workload Identity](#workload-identity-inv-net-id), [Transport Security](#transport-security-inv-net-tls), [Port Topology](#port-topology-inv-net-port), [Communication Patterns](#communication-patterns-inv-net-comm).

## Invariants

Ids are stable. Append the next free number within each group; do not renumber.

### PKI and Cryptography (`INV-NET-PKI`)

| ID | Rule |
| --- | --- |
| INV-NET-PKI-01 | All platform certificates (Root CA, intermediate CAs, serving certificate, and leaf certificates) MUST use ML-DSA-65 (FIPS 204, `crypto/mldsa.MLDSA65()`, `x509.MLDSA65`). Non-ML-DSA-65 certificates and CSRs (including Ed25519 and ECDSA P-256) MUST be rejected. |
| INV-NET-PKI-02 | The PKI hierarchy MUST separate serving issuance from workload issuance: the Hub Intermediate CA signs only the Gateway serving certificate (`operator-gateway`), while the Operator Intermediate CA signs all workload leaf certificates (`operator`, `cli`, `app`). |
| INV-NET-PKI-03 | CLI and application leaf certificates MUST have a validity of 7 days. Operator leaf certificates MUST have the lifetime set by `OperatorLeafCertTTL` (default 7 days, enforced maximum 7 days = `constants.MaxWorkloadLeafCertTTL`). A non-positive or longer `OperatorLeafCertTTL` MUST be rejected with `ErrConfigLeafCertTTLInvalid` at Gateway config load and again when the Gateway constructs its PKI, so no leaf is ever issued outside the 7-day workload maximum. Serving and peer certificates MUST have a maximum validity of 90 days. Root and intermediate CAs MUST have a validity of 3650 days. |
| INV-NET-PKI-04 | Certificate revocation MUST be verified on every mTLS request and WebSocket handshake. An X.509 CRL DER binary signed by the Operator Intermediate CA MUST be exposed at `/.well-known/ztd/pki/crl`. |
| INV-NET-PKI-05 | Platform enrollment revocation via `POST /api/v1/auth/platform-enrollments/revoke` MUST revoke the issued certificate in persistent storage and disconnect active pub/sub connections for the revoked identity: the Operator and CLI SPIFFE IDs for an Operator enrollment, or the application SPIFFE ID for an application enrollment. |

### Workload Identity (`INV-NET-ID`)

| ID | Rule |
| --- | --- |
| INV-NET-ID-01 | The canonical SPIFFE trust domain MUST be `ztd.local` across all deployments. All issued workload certificates MUST embed their SPIFFE identity URI in the Subject Alternative Name (SAN). |
| INV-NET-ID-02 | SPIFFE ID URIs MUST conform to standard type paths: `operator` (`spiffe://ztd.local/operator/<org>/<op>/<session>`), `cli` (`spiffe://ztd.local/cli/<user>/<session>`), `app` (`spiffe://ztd.local/app/<id>`), `user` (`spiffe://ztd.local/user/<user>`), `hub` (`spiffe://ztd.local/hub/operator-listen`), and `gateway-peer` (`spiffe://ztd.local/gateway/<gw>`). |
| INV-NET-ID-03 | Additive SAN drift detected at Gateway startup (missing host IPs or hostnames compared to detected network identity) MUST trigger automatic regeneration of the serving certificate. Dropped host aliases MUST NOT trigger regeneration. |

### Transport Security (`INV-NET-TLS`)

| ID | Rule |
| --- | --- |
| INV-NET-TLS-01 | Inbound HTTPS and WebSocket connections MUST enforce TLS 1.3 minimum (`tls.VersionTLS13`) with post-quantum-only key exchange groups (`MLKEM1024`, `SecP384r1MLKEM1024`, `SecP256r1MLKEM768`, `X25519MLKEM768`; classical-only P-256/P-384/X25519 are excluded). Discovery, health checks, and unauthenticated bootstrap/recovery initiation MUST run over this same TLS 1.3 HTTPS listener (`INV-NET-PORT-02`). |
| INV-NET-TLS-02 | The HTTPS listener MUST configure `tls.VerifyClientCertIfGiven` at the transport layer to permit browser clients to access public and console routes without client certificates, while delegating mandatory mTLS enforcement to application-layer middleware. |
| INV-NET-TLS-03 | Client connections resolving the Gateway via IP address MUST provide `ztd.local` as the TLS ServerName (SNI) to satisfy hostname validation against the serving certificate DNS SAN. An outbound Operator always verifies the Gateway certificate against `ztd.local` (`config.TLSServerName`), whether its endpoint is an IP, a LAN hostname, or a public hostname that forwards to the Gateway; trust comes from the pinned Gateway CA. |

### Port Topology (`INV-NET-PORT`)

| ID | Rule |
| --- | --- |
| INV-NET-PORT-01 | The Gateway MUST expose a single TLS 1.3 HTTPS listener (`8443` default, `--https-port`) for discovery, bootstrap, API, Console, and Operator traffic. The evaluation explorer listener MUST NOT duplicate the authenticated public mirror ingest address. |
| INV-NET-PORT-02 | The Gateway MUST NOT open a plain HTTP listener. Discovery and bootstrap routes (health, state root, token-scoped bootstrap, PKI discovery, CLI recovery and platform enrollment initiation, the Operator bootstrap WebSocket, and binary downloads) are served as `RouteAuthNone` on the HTTPS listener. |
| INV-NET-PORT-03 | Clients without a Gateway-issued certificate MUST pin the Gateway Root CA before sending any request, through a Device Link Key (`--link-key`) or the runtime trust bundle; no client path falls back to plaintext HTTP. |
| INV-NET-PORT-04 | Gateway port selection MUST reject wildcard and loopback conflicts in either available TCP address family. Probes MUST release their sockets before returning; availability is a check, not a reservation for the eventual listener. |

### Communication Patterns (`INV-NET-COMM`)

| ID | Rule |
| --- | --- |
| INV-NET-COMM-01 | Governed remote Operators MUST establish outbound-only mTLS WebSocket connections to the Gateway pub/sub endpoint (`/api/v1/pubsub/stream`). Operators MUST NOT open inbound listening ports for command, MCP, or A2A traffic. A managed llama.cpp router is the only listener an Operator's process tree MAY open: loopback-only, key-gated, and closed to command, MCP, and A2A traffic (`docs/architecture/operator.md`). |
| INV-NET-COMM-02 | On the pub/sub stream, a subscription to an Operator channel (`cmd:`, `results:`, `heartbeat:`, `receipts:`, `renewal:`, `audit:`) MUST name the Operator ID of the caller's verified SPIFFE URI SAN in its second segment (`verifyChannelACL` in `internal/services/gateway/gateway_pubsub.go`). When the caller holds an Operator certificate, the channel MUST have exactly three segments and its third segment MUST equal the Operator session ID that certificate was issued for; otherwise the subscription is rejected with `ErrPubSubSubscribeUnauthorized`. The broker accepts only exact-channel `subscribe`, `unsubscribe`, and `publish` actions; it has no pattern subscriptions. |

## Owned surfaces

| Claim | Path | Verify |
| --- | --- | --- |
| PKI Authority and TLS config | `internal/services/gateway/gateway_certs.go` | `./ztd test integration --pkg ./internal/services/gateway --run TestPKIAuthority` |
| Default port constants | `internal/constants/ports.go` | `protocol/constants/ports.json` and `internal/config/config.go` |
| TCP port availability | `internal/netutil/port_probe.go`, `internal/netutil/port_probe_other.go`, `internal/netutil/port_probe_windows.go` | `./ztd test integration --pkg ./internal/netutil --run TestTCPPortProbe` |
| SSH deployment transport | `internal/pkg/ssh/dialer.go` | `./ztd test integration --pkg ./internal/pkg/ssh` and `./ztd test integration --pkg ./internal/cli/stream` |
| HTTP & HTTPS route muxing | `internal/services/gateway/gateway_http_router.go` | `./ztd test integration --pkg ./internal/services/gateway --run TestCatchAllRedirect` |
| SPIFFE identity formatting | `protocol/workload_identity.go` | `./ztd test unit --pkg ./protocol --run TestWorkloadIdentity` |
| Network identity detection | `internal/services/network/identity.go` | `./ztd test unit --pkg ./internal/services/network` |
| Operator pub/sub transport | `internal/services/pubsub/ztdg_pubsub_client.go` | `./ztd test integration --pkg ./internal/services/gateway --run PubSub` |
| Platform enrollment revocation | `internal/services/pubsub/platform_enrollment_handlers.go` | `./ztd test integration --pkg ./internal/services/gateway --run PlatformEnrollment` |
| Outbound `web` capability egress | `internal/services/webegress/` | `./ztd test unit --pkg ./internal/services/webegress` |

## PKI Hierarchy and Trust Anchors

The platform PKI (`internal/services/gateway/gateway_certs.go`) isolates certificate authorities by functional responsibility:

```text
                             +-----------------------+
                             |      Root CA          |
                             |   (ML-DSA-65, 10y)    |
                             +-----------------------+
                                         │
        ┌────────────────────────────────┼────────────────────────────────┐
        ▼                                ▼                                ▼
+--------------------+        +--------------------+           +--------------------+
|  Hub Interm. CA    |        | Operator Interm CA |           | Gateway Peer CA    |
| (ML-DSA-65, 10y)   |        | (ML-DSA-65, 10y)   |           | (ML-DSA-65, 10y)   |
+--------------------+        +--------------------+           +--------------------+
        │                                │                                │
        ▼                                ▼                                ▼
+--------------------+        +--------------------+           +--------------------+
| Serving Cert       |        | Workload Leaves    |           | Peer Certs         |
| (operator-gateway) |        | (operator,cli,app) |           | (gateway-peer)     |
| (90-day validity)  |        | (7-day validity)   |           | (90-day validity)  |
+--------------------+        +--------------------+           +--------------------+
```

1. **Root CA (`ztd Root CA`)**: Trust anchor for the entire deployment (10-year validity, ML-DSA-65).
2. **Hub Intermediate CA (`ztd Hub Intermediate CA`)**: Signs exclusively the Gateway serving certificate. Isolation ensures that compromising workload intermediate signing keys does not compromise Gateway TLS identity.
3. **Operator Intermediate CA (`ztd Operator Intermediate CA`)**: Signs all client and workload leaf certificates (`operator`, `cli`, `app`). Signs CRL revocations.
4. **Gateway Peer Intermediate CA (`ztd Gateway Peer Intermediate CA`)**: Signs federated gateway peering identities.
5. **Private Key Storage**: CA private keys (`StoreCAPrivateKey`) and service certificate private keys (`StoreServicePrivateKey`) are stored through the Gateway secret manager, which writes them with `keystore.EncryptSecret` (`internal/services/gateway/secret_manager.go`).
6. **Revocation**: Served as an X.509 CRL DER binary at `/.well-known/ztd/pki/crl`, signed by the Operator Intermediate CA. Client certificates are checked against revocation on each mTLS-authenticated request, including the pub/sub WebSocket upgrade (`handleMTLSAuth` in `gateway_auth.go`).

## Workload Identity Format (SPIFFE)

Platform identities use the canonical SPIFFE trust domain `ztd.local` and are embedded as URI SANs in leaf certificates (`protocol/workload_identity.go`):

```text
spiffe://ztd.local/<type>/<identity-segments>
```

- **Governed Operator**: `spiffe://ztd.local/operator/<organization_id>/<operator_id>/<operator_session_id>`
- **CLI Client**: `spiffe://ztd.local/cli/<user_id>/<cli_session_id>`
- **Application**: `spiffe://ztd.local/app/<application_id>`
- **User Principal**: `spiffe://ztd.local/user/<user_id>`
- **Gateway Hub**: `spiffe://ztd.local/hub/operator-listen`
- **Gateway Peer**: `spiffe://ztd.local/gateway/<gateway_id>`

The Gateway extracts the SPIFFE URI SAN from peer certificates and matches it against persistent session state. Unauthenticated headers cannot override this identity.

## Transport Security and mTLS Handshake

The Gateway enforces TLS 1.3 with post-quantum-only key exchange (`MLKEM1024`, `SecP384r1MLKEM1024`, `SecP256r1MLKEM768`, `X25519MLKEM768`) across all HTTPS and WebSocket connections:

- **Hybrid Handshake Posture**: The TLS listener is configured with `tls.VerifyClientCertIfGiven`. This permits standard browsers without client certificates to load public routes, passkey ceremonies, and the Console SPA, while capturing and validating client certificates when presented.
- **Application Policy Gate**: Application-layer auth middleware (`gateway_auth.go`) enforces the actual access policy:
  - `RouteAuthNone`: Public endpoints.
  - `RouteAuthMTLS`: Client certificate required; missing or invalid cert results in immediate failure.
  - `RouteAuthWebSession`: Valid `ztd_web_session_cookie` required.
  - `RouteAuthDual`: Prefers mTLS when present; otherwise validates web-session cookie.
- **Mesh Aliasing (`ztd.local`)**: Clients resolving the Gateway via IP address MUST supply `ztd.local` as the TLS Server Name Indication (SNI) to match the DNS SANs on the Gateway serving certificate.

## Port Topology and Router Classification

The Gateway exposes a single HTTPS port:

```text
         +---------------------------------------------------------------+
         |                     ztd Governance Gateway                     |
         +---------------------------------------------------------------+
                                         │
                              HTTPS listener: 8443
                     (TLS 1.3, client certificate if given)
                                         │
                 +---------------------------------------------------+
                 | RouteAuthNone            | mTLS / WebSession     |
                 | - /api/v1/health         | - /console/ APIs      |
                 | - /api/v1/state          | - Passkey WebAuthn    |
                 | - PKI discovery          | - SSE streams         |
                 | - Binary downloads       | - WebSocket pub/sub   |
                 | - Token enrollment       | - Governance envelopes|
                 | - Operator bootstrap WS  | - MCP / A2A ingress   |
                 +---------------------------------------------------+
```

1. **HTTPS Listener (`8443` default)**: The only Gateway listener reachable off-host. The TLS handshake requests but does not require a client certificate (`tls.VerifyClientCertIfGiven`); `RouteAuthRegistry` then enforces each route's mode (`INV-AUTH-ROUTE-01`). Negotiates HTTP/2 (`GatewayHTTP2MaxConcurrentStreams = 8192`) via ALPN while supporting HTTP/1.1 for WebSocket connections. Clients without a Gateway certificate pin the Root CA with a Device Link Key or the runtime trust bundle (`INV-NET-PORT-03`).
2. **Loopback Auxiliary Ports**: `8081` (authenticated public mirror ingest), `8082` (anonymous public mirror reads and SSE), `5173` (evaluation explorer SPA). Defaults are `127.0.0.1:8081`, `127.0.0.1:8082`, and `127.0.0.1:5173`, overridden with `--public-spectator-private-listen`, `--public-spectator-public-listen`, and `--eval-explorer-listen` (`internal/cli/cmd/gw/gateway.go`). `--eval-explorer=false` starts none of the three (`internal/services/gateway/gateway_service.go`). `--public-spectator=false` disables only the `8082` public read listener and bucket publishing; the private ingest listener, the publisher, and the explorer listener keep running. The private ingest listener MUST bind loopback. The public read and explorer listeners bind loopback by default; `--public-spectator-allow-container-bind` additionally permits `0.0.0.0` for them (`ValidatePublicMirrorListenAddresses` and `ValidatePublicExplorerListenAddress` in `internal/services/gateway/public_feed_runtime.go`). An optional Go pprof listener (`--pprof-listen`, disabled by default; suggested port `6060` in `constants.ProfilingSuggestedPort`) is validated loopback-only by `profiling.ValidateListenAddress` (`internal/services/profiling/profiling.go`).

The HTTPS listener binds `127.0.0.1` by default. `--listen-host` (default `127.0.0.1`) sets its bind host. Its help text documents `0.0.0.0` as listening on all interfaces (`internal/cli/cmd/gw/gateway.go`, `listenHostOrDefault` in `internal/config/config.go`).

Gateway startup resolves occupied ports through `netutil.CheckTCPPortAvailable` (`internal/netutil/port_probe.go`). On Unix, it probes IPv4 and IPv6 wildcard sockets separately (`port_probe_other.go`). Outside Linux, the probe disables address reuse, so macOS and BSD cannot report a loopback listener's port as free. Linux keeps Go's default address reuse, so `TIME_WAIT` sockets from a stopped Gateway do not block a restart. An IPv6 stack that reports the family unavailable leaves the IPv4 probe authoritative. Windows uses an exclusive bind without listening (`port_probe_windows.go`). Every probe releases the port before returning, so another process can still claim it before Gateway startup.

Background `ztd gw start` (the default) first checks whether the HTTPS port is occupied. `findAvailablePort` in `internal/cli/platform/process.go` scans upward from the requested HTTPS port, up to `MaxPortAttempts` (100) candidates, skipping `GatewayReservedLoopbackPorts`. When the port moved, the parent prints `[ztd] Port N is held by ...; the Gateway listens on HTTPS X instead.` (`process.go`). The background child is `gw start --follow` with the resolved `--https-port` (`process.go`). After start, the parent prints next steps with the Console origin, `operator link-key`, and the Operator `--endpoint <host> --port <https> --link-key <key>` form on the bound port (`printNextSteps` and `operatorEndpointArgs` in `internal/cli/cmd/gw/gwstdout.go`); `--port` is omitted on the default port.

The Gateway run path (`serve.RunGateway` in `internal/cli/serve/gateway.go`, reached by the foreground `--follow` mode and by the background child) calls `config.ResolveGatewayPort` (`internal/config/config.go`). It tests the HTTPS port over offsets 0 to 99, skips the reserved ports, and returns the original port if none is free, leaving the bind to fail. It prints no shift notice.

Before the child is spawned, `checkSpectatorListenersFree` (`internal/cli/platform/process.go`) checks each fixed spectator listener when `--eval-explorer` is true and checks none when it is false: the mirror ingest, the mirror read (only when `--public-spectator` is true), and the evaluation explorer (default `127.0.0.1:5173`, or `--eval-explorer-listen`). A bound listener fails the start with the holder's PID when one can be found. These listeners are not part of the HTTPS fallback search, so this pre-check is what reports a conflict on them before the child runs.

## Listener Isolation: Outbound-Only Operators

Governed Operators enforce strict listener isolation:

- **Zero Inbound Ports**: Remote Operators open **no listening ports** (no HTTP, SSH, gRPC, or socket listeners). The optional managed llama.cpp router is the one exception: it listens on loopback only, is key-gated, and accepts no command, MCP, or A2A traffic.
- **Outbound mTLS WebSocket**: The Operator initiates an outbound-only connection to `wss://<gateway-host>:8443/api/v1/pubsub/stream` over mTLS.
- **Channel Partitioning**:
  - `cmd:<operator_id>:<operator_session_id>`: Gateway-to-Operator command dispatch.
  - `results:<operator_id>:<operator_session_id>`: Command execution results.
  - `heartbeat:<operator_id>:<operator_session_id>`: Operator liveness telemetry.
  - `receipts:<operator_id>:<operator_session_id>`: Signed `EventReceipt` publication.
  - `renewal:<operator_id>:<operator_session_id>`: Certificate leaf renewal.
  - `audit:<operator_id>:<operator_session_id>`: Gateway-to-Operator audit ingest.
- **Embedded Substrate**: Gateway-local operations run on the in-process embedded Operator substrate (`internal/services/gateway/embedded/`), as distinct from the outbound remote Operator.
- **Inference Provider Endpoints**: Built-in **ZTD Engine** (`--inference-engine`, provider class `ztd-engine`) runs completely in-process with zero listeners and zero HTTP hops. External local and hosted inference backends are outbound HTTP client targets, never ztd listeners (except the optional key-gated loopback sidecar managed by `--inference-llamacpp-managed`). External local providers — a managed loopback `llama-server` router (`--inference-llamacpp-managed`, default `http://127.0.0.1:11480`, `constants.InferenceLlamaCppManagedDefaultPort`), an external `llama-server` router (`--inference-llamacpp-endpoint` with `--inference-llamacpp-model-root`), or an Ollama endpoint (default `http://127.0.0.1:11434`, `constants.InferenceOllamaDefaultPort`; set by `--inference-ollama-endpoint` or `ZTD_OLLAMA_ENDPOINT`) — are validated as absolute `http` or `https` URLs with a host (`newProviderHTTP` in `internal/services/inference/provider_http.go`); ztd does not restrict which hosts or ports may serve external providers. Hosted provider classes (`constants.HostedInferenceProviders` in `internal/constants/inference.go`) dial their fixed HTTPS API origins (`constants.HostedInferenceProviderOrigin`) with HTTP redirects refused (`newHostedProviderHTTP` in `internal/services/inference/provider_http.go`).

- **Governed Outbound `web` Capability Egress**: Operators carrying the `web` capability (`internal/services/webegress/`) perform governed external web search (`web_search`, Tavily `https://api.tavily.com/search`) and fetch (`web_fetch`, Firecrawl `https://api.firecrawl.dev/v2/scrape`) over outbound HTTPS with HTTP redirects disabled, response byte caps (`2 MiB` search / `4 MiB` fetch), a hard per-run call budget, and pre-dispatch URL validation and egress scrubbing. Provider API keys are decrypted strictly from the Operator's sealed vault per call (never from requests, environment variables, or plaintext files), and deterministic evaluation campaigns substitute frozen `web-replay.v1` fixtures (`ReplayProvider`) so eval runs never touch the live web.

SSH deployment and streaming use `internal/pkg/ssh.DialSSH`. Its dial timeout covers connection setup and the SSH handshake. A configured `ProxyCommand` remains alive for the established SSH connection, until the caller cancels or closes it. A failed or timed-out handshake cancels and reaps the proxy process.

## Network Identity Detection and SAN Drift

`ztd gw start` runs `network.Detector.DetectAll` (`internal/services/network/identity.go`) through `detectIdentity` in `internal/cli/cmd/gw/gateway.go` before starting either mode. If detection fails, the command warns and falls back to localhost certificate mode. In foreground mode, a non-empty identity result is written to `network-identity.json` (`constants.NetworkIdentityFilename`) by `WriteNetworkIdentityFile` and its path is passed to the Gateway run. The background path spawns `gw start --follow` with `--cert-mode`, so the child repeats this detection. The detector runs these discovery steps:

1. Gathers non-loopback network interface IPs.
2. Reads OS hostnames, hosts-file aliases, and mDNS/Bonjour names (`avahi-browse` when available).
3. Queries reverse DNS (PTR) records for discovered addresses.
4. Reads SSH `known_hosts` hostnames and Windows identities (including NetBIOS names).

**SAN Drift Policy**:
- **Additive Drift**: If newly discovered IP addresses or DNS names are absent from the current serving certificate, the Gateway triggers automatic regeneration of the serving certificate on startup.
- **Subtractive Drift**: Dropped or vanished aliases are ignored to prevent certificate churn in dynamic network environments.

## Procedures

### Inspecting Gateway CA Bundle

Run these from the Gateway's runtime directory, which holds the trust bundle. The examples use the default HTTPS port; if startup moved it, use the port printed at startup:

```bash
curl -s --cacert .ztd/pki/trust/ztdg-ca-bundle.pem https://localhost:8443/.well-known/ztd/pki/ca-bundle
```

### Validating Gateway Health

```bash
curl -s --cacert .ztd/pki/trust/ztdg-ca-bundle.pem https://localhost:8443/api/v1/health
```

### Checking Serving Certificate Fingerprint

```bash
curl -s --cacert .ztd/pki/trust/ztdg-ca-bundle.pem https://localhost:8443/.well-known/ztd/pki/fingerprint
```

## Anti-patterns

- **Opening inbound listening ports on Operators**: Running HTTP or gRPC listeners on remote Operator hosts instead of utilizing outbound-only mTLS WebSockets (`INV-NET-COMM-01`). The managed loopback llama.cpp router is not such a listener.
- **Connecting by IP without SNI**: Dialing Gateway IPs directly without specifying `ServerName: ztd.local`, which fails TLS certificate verification (`INV-NET-TLS-03`).
- **Adding a plaintext listener or client fallback**: Serving any route over plain HTTP, or retrying a failed TLS pin over `http://` (`INV-NET-PORT-02`, `INV-NET-PORT-03`).
- **Relying on transport TLS alone for auth**: Failing to verify SPIFFE URI SANs and session bindings in application-layer middleware (`INV-NET-TLS-02`).
- **Using non-ML-DSA-65 keys for platform PKI**: Generating RSA, ECDSA P-256, or Ed25519 keys for platform CAs or client CSRs (`INV-NET-PKI-01`).

## Links out

- [System Architecture Overview](overview.md): Platform architecture and component boundaries.
- [Authentication & Authorization Architecture](auth.md): Route classification, identity extraction, and session lifecycle.
- [Gateway Architecture](gateway.md): Gateway admission control, operational modes, and policy decision points.
- [Operator Architecture](operator.md): Remote operator execution, L4 Warden verification, and L5 Actuator receipts.
- [SSE Streaming](sse.md): Server-Sent Events architecture and consumer routing.
- [Console Architecture](console.md): Gateway-embedded browser console architecture.
- [Public Spectator Architecture](public_spectator.md): Read-only public mirror and evaluation explorer.
- [Protocol Specification](../../protocol/docs/spec.md): Wire protocols, governance envelope schemas, and message types.
- [Troubleshooting Guide](../devs/troubleshooting.md): PKI diagnostics and connection debugging.
