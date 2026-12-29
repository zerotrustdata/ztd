---
doc_id: build_operator
title: Build and Run an Operator
audience: developers, deployers, independent implementations
status: current
version: v1.19.0
last_updated: 2026-12-29
owners:
  - docs/guides/
  - cmd/ztd
  - internal/cli/cmd/operator
  - internal/cli/cmd/gw
related:
  - docs/guides/connect_operator_to_gateway.md
  - docs/architecture/operator.md
  - docs/architecture/protocol.md
when_to_read: Building the reference Operator binary, starting a Gateway and Operator pair, configuring enrollment, understanding the public protocol surface, or implementing an independent Operator.
do_not_use_for:
  - Enrollment and day-two operations (docs/guides/connect_operator_to_gateway.md)
  - Complete service architecture and thread model (docs/architecture/operator.md)
  - Protocol library contents and package reference (docs/architecture/protocol.md)
---

# Build and Run an Operator

## Purpose

The Governed Operator is the host-side Policy Execution Point (PEP). It opens an outbound mTLS WebSocket connection to a ztd Gateway, subscribes to its identity- and session-scoped command channel, decodes canonical protojson `GovernanceEnvelope` transactions, re-runs L1 Doctrine, verifies universal transaction checks and posture-required L2 and L3 proofs in L4 Warden, and dispatches verified actions through L5 Actuator.

The reference Gateway and Operator compile into the same static `ztd` binary. `./ztd gw start` runs the Gateway Policy Decision Point (PDP). `./ztd operator start` runs the outbound Operator. The outbound Operator does not expose an MCP or A2A listener; the Gateway translates client requests into governed transactions and publishes them to the bound Operator.

## Quick index

- [Purpose](#purpose)
- [Invariants](#invariants)
- [Owned surfaces](#owned-surfaces)
- [Procedures](#procedures)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

| ID | Rule |
| :--- | :--- |
| INV-BUILD-OP-01 | `make build` compiles the host platform into `bin/ztd-<os>-<arch>` and copies the binary to `./ztd`. Cross-platform builds use `make build-target GOOS=<os> GOARCH=<arch>`, `make build-linux`, `make build-darwin`, `make build-windows`, or `make build-all`. Standard `make build` refreshes and embeds the Console and Evaluation Explorer SPA assets (while `make build-go` builds from the committed embeds without Node), and binaries carry provenance stamps (version, build ID, build time, source revision, source tree hash, platform). |
| INV-BUILD-OP-02 | The `operator start` command accepts connection parameters (`--endpoint`, `--port`, `--link-key`, `--trust-bundle`) and capability flags (`--capabilities`). Unknown flags are rejected before startup. |
| INV-BUILD-OP-03 | Multiple Operators on the same host MUST use distinct working directories to prevent fingerprint collisions. They share a Gateway endpoint and expose no inbound ports. The Gateway differentiates instances by SHA-256 composite fingerprint. |
| INV-BUILD-OP-04 | The `.ztd/` runtime state tree is created by `CreateRuntimeTree` (`internal/services/fs/bootstrap.go`) and contains `pki/` (with its `root/`, `authorities/`, `issued/`, `trust/`, `revocation/`, `binaries/`, and `client/` subdirectories), `data/` (with `data/ledger/` and `data/ledger/files/`), `vault/`, `secrets/`, `logs/`, `pids/`, `bin/`, `public-feed/`, and `public-mirror/`. It never stores the Operator's enrollment identity on disk; credentials live only in process memory. Auto-initialization occurs on first `operator start`. |
| INV-BUILD-OP-05 | L1 Doctrine re-execution, L2/L3 posture verification, replay and expiry checks, transaction hash equality, and state-root binding MUST be performed in L4 Warden before L5 Actuator execution. L5 Actuator signs the event receipts. |

## Owned surfaces

| Claim | Path | Verify |
| :--- | :--- | :--- |
| Build targets and environment | `Makefile` | `make help` |
| Operator start command and flags | `internal/cli/cmd/operator/operator.go` | `./ztd operator start --help` |
| Gateway start command and flags | `internal/cli/cmd/gw/gateway.go` | `./ztd gw start --help` |
| Operator list/show/bind/run/stop commands | `internal/cli/cmd/operator/` | `./ztd operator --help` |
| Vault administration | `internal/cli/cmd/vault/` | `./ztd vault --help` |
| Go module (root module, includes `protocol/`) | `go.mod` | `go get github.com/zerotrustdata/ztd@v1.19.0` |

## Procedures

### Build the Reference Operator

#### Prerequisites

- **Go 1.27.5+**, declared in root `go.mod`.
- **Make** on Linux and macOS. Windows builds use the repository's PowerShell workflow and invoke Make.
- **Node.js 22.22.2+, 24.15+, or 26+ and npm**, required to build frontend embeds compiled by `make build`.

#### Build from Source

```bash
git clone https://github.com/zerotrustdata/ztd.git && cd ztd
make build
```

Native host builds default to `ZTD_ENGINE=1` (baking static `llama.cpp`, `libstdc++`, and `libgcc` into the single binary; set `ZTD_ENGINE_GPU=cpu|cuda|vulkan|metal` for GPU offload; see [In-Process Inference Engine Architecture](../architecture/engine.md)). Cross-compiled targets and `ZTD_ENGINE=0` builds set `CGO_ENABLED=0`. All builds use `netgo` and `osusergo` tags, strip symbols, and embed version metadata.

#### Build Targets

| Target | Result |
| :--- | :--- |
| `make build` | Builds for current OS/architecture into `bin/ztd-<os>-<arch>` and copies to `./ztd`. |
| `make build-target GOOS=<os> GOARCH=<arch>` | Builds one target named by `GOOS` and `GOARCH`. |
| `make build-all` | Builds Linux amd64/arm64/386, Windows amd64/arm64, and Darwin amd64/arm64 binaries with SHA-256 sidecars, checksums, and a `bin/ztd-binaries.json` manifest. |
| `make build-linux` | Builds Linux binaries and checksums. |
| `make build-windows` | Builds Windows binaries and checksums. |
| `make build-darwin` | Builds macOS binaries and checksums. |
| `make fips-build` | Builds `bin/ztd-fips-linux-amd64` with `GOFIPS140=v1.26.0` and copies it to `./ztd-fips`. |
| `make fips-verify` | Builds the FIPS variant and runs `ztd-fips version --fips` under `GODEBUG=fips140=only`. |

### Start the Reference Operator

#### Start a Gateway

The Operator requires a reachable Gateway for enrollment, pub/sub, and receipt publication:

```bash
./ztd gw start
```

#### Start and Enroll the Operator

On the Gateway host, mint a one-time Device Link Key. It pins the Operator's TLS 1.3 handshake to the Gateway Root CA and expires after 2 minutes by default (`--ttl`, 1s to 5m):

```bash
./ztd operator link-key
```

On the target host, set `GATEWAY_HOST` to the Gateway's host name or address and `LINK_KEY` to the minted `ztd_dlk_...` value, then start the Operator on the Gateway HTTPS endpoint:

```bash
GATEWAY_HOST=gateway.example.com
LINK_KEY=ztd_dlk_...
./ztd operator start --endpoint "$GATEWAY_HOST" --link-key "$LINK_KEY"
```

A new enrollment request consumes the key, and the Gateway rejects a consumed key; mint a fresh one to retry. Resuming the same pending request does not consume a second key.

Every start runs the owner-approved platform enrollment protocol over one bootstrap websocket to the Gateway. The Operator creates keys and certificate requests in memory, holds the socket, proves possession of both keys, and receives its certificate, trust bundle, session, posture, runtime limits, and L2 signer trust. The enrollment identity is held in process memory only and is never written to disk; `operator deploy` records only non-secret deployment progress (launch ID, phase, request ID, key fingerprints, and session ID). The L2 signer trust comes from the Gateway's bound consensus and reaches an Operator at enrollment or certificate renewal, so restart running Operators after `./ztd consensus enroll` to pick up a new binding.

The enrolled owner lists pending requests, sets `REQUEST_ID` to the request to approve, and approves it:

```bash
./ztd auth enroll pending
./ztd auth enroll approve "$REQUEST_ID" --yes
```

#### Operator Start Options

Run `./ztd operator start --help` for the complete flag set. The options below govern connection, identity pinning, runtime scope, and capabilities:

| Option | Behavior |
| :--- | :--- |
| `-e, --endpoint <host[:port]>` | Gateway host for the `wss://` bootstrap websocket and pub/sub, both on the Gateway HTTPS port. A port names that HTTPS port and must match `--gateway-https-port` when both are set. URL schemes are rejected. Default: `localhost`. |
| `--link-key <key>` | One-time Device Link Key minted by the owner with `ztd operator link-key` or the Console. Required for enrollment; it pins the Gateway Root CA during the TLS 1.3 handshake and admits the enrollment request. |
| `--trust-bundle <path>` | Explicit CA trust bundle, read-only. It overrides the bundle delivered at enrollment and pins Gateway identity. |
| `--working-dir <path>` | Sets command execution directory and `.ztd/` runtime root. Defaults to current directory. Start refuses a directory that holds a Gateway runtime or places the runtime tree inside `--model-storage-root` or `--inference-llamacpp-model-root`. |
| `--capabilities <list>` | Enables comma-separated set of `data`, `inference`, `provenance`, `observer`, `web` (`web` is outbound-only). Default: `data`. |

#### Running Multiple Operators on the Same System

1. **Distinct Directories**: Launch each Operator from its own directory (via `--working-dir`). Each instance maintains its own isolated `.ztd/` runtime tree.
2. **Connectivity**: Operators share the same Gateway endpoint and connect outbound. They bind no inbound ports.
3. **Capabilities**: Enable capabilities via `--capabilities`:
   - Inference and Provenance Operator (built-in **ZTD Engine**, recommended): `--capabilities inference,provenance --inference-engine --inference-llamacpp-model-root <models-dir> --model-storage-root <models-dir> --model-storage-format llamacpp`. Runs `llama.cpp` directly inside `ztd` with no external `llama-server` binary or loopback port and accepts `--inference-llamacpp-ctx-size`, `-gpu-layers`, `-device`, `-models-max`, and `--inference-engine-decode-guard`; requires a native host `ZTD_ENGINE=1` build (see [In-Process Inference Engine Architecture](../architecture/engine.md#in-process-operator-provider---inference-engine)).
   - Inference and Provenance Operator (optional managed `llama-server` router): `--capabilities inference,provenance --inference-llamacpp-managed --inference-llamacpp-model-root <models-dir> --model-storage-root <models-dir> --model-storage-format llamacpp`. Supervises a key-gated loopback `llama-server` router (default `127.0.0.1:11480`) and accepts `--inference-llamacpp-port`, `--inference-llamacpp-server-bin`, and router tuning flags; see [Managed llama.cpp runtime](../architecture/operator.md#managed-llamacpp-runtime).
   - Inference and Provenance Operator (optional external `llama-server` router): `--capabilities inference,provenance --inference-llamacpp-endpoint <url> --inference-llamacpp-model-root <models-dir> --model-storage-root <models-dir> --model-storage-format llamacpp`. `--inference-llamacpp-model-root` is required; `--inference-keep-alive` accepts `-1` or `0`.
   - Inference Operator (optional external Ollama local provider): `--capabilities inference --inference-ollama-endpoint <url>` (defaults to `ZTD_OLLAMA_ENDPOINT`, else `http://127.0.0.1:11434` when no ZTD Engine or llama.cpp flag is set; `--model-storage-format` defaults to `ollama`). Combining local provider selectors fails at startup.
   - Self-witnessing Inference Operator (one per host, any number of hosts): `--capabilities inference,provenance,observer --model-storage-root <models-dir>` plus the provider flags above. The host attests and observes its own attempts, so concurrent hosts need no shared witness (`INV-EVAL-WIT-01`).
   - Provenance Operator: `--capabilities provenance --model-storage-root <path>`
   - Observer Operator: `--capabilities observer --provider-boundary-observer-id <id>`
   - Web Operator (outbound-only): `--capabilities data,web` (with `api_key_tavily`/`api_key_firecrawl` sealed via `ztd vault set-secret`, or `--web-replay-file <fixture>`)
   - Data Operator: `--capabilities data`
4. **Composite Fingerprint**: The Operator automatically computes a SHA-256 composite `system_fingerprint` incorporating system properties, local directory, user account, and port to avoid collisions on the Gateway. Capabilities are not part of the fingerprint, so changing them re-enrolls the same Operator.

### Operate Remote Operators from the CLI

#### Discover Operators

List Operators, then set `OPERATOR_ID` to the ID or session ID of the Operator to inspect:

```bash
./ztd operator list
./ztd operator show "$OPERATOR_ID"
```

#### Bind the CLI session to Operators

Set `OPERATOR_SESSION_ID` to the Operator session to bind. Pass additional session IDs after the first to bind several at once (`./ztd operator bind <operator-session-id> [<operator-session-id>...]`):

```bash
./ztd operator bind "$OPERATOR_SESSION_ID"
./ztd operator bind list
./ztd operator bind unbind
```

#### Run a governed shell command on Operators

With `OPERATOR_SESSION_ID` set as above, run on one Operator, or on every active Operator:

```bash
./ztd operator run "$OPERATOR_SESSION_ID" --cmd 'echo hello from $(hostname)'
./ztd operator run --all-active --concurrency 64 --cmd 'uname -a' --json
```

#### Stop or revoke an Operator

Set `OPERATOR_SESSION_ID` to the Operator session to stop and `REQUEST_ID` to the enrollment request to revoke:

```bash
./ztd operator stop "$OPERATOR_SESSION_ID" --reason "maintenance"
./ztd auth enroll revoke "$REQUEST_ID" --reason "decommissioned" --yes
```

### Deployment Commands

`ztd operator gateway-preflight <gateway-host>` verifies that the Gateway HTTPS bootstrap websocket and mTLS listener (`:8443` by default, or `--gateway-https-port`) are reachable from the target host before enrollment.

`ztd operator cp <target>` copies the running `ztd` binary to a local file or directory. `ztd operator scp <user@host:path>` copies it to a remote host via `scp`.

`ztd operator deploy --local --count N --capabilities data --background --approve --endpoint <gateway-host>` deploys isolated Operators on this system under `.ztd/operators/` (pass `--dest-dir <dir>` to place them elsewhere). Replace `--local` with `--hosts <host[,host...]>` (optionally with `--dest-dir <dir>`, defaulting to `~`) and a non-loopback `--operator-endpoint <gateway-host>` for SSH deployment with `--background`; combining `--local` with `--hosts` requires `--dest-dir`. `--approve` requires `--background`.

## Anti-patterns

- Using `./ztd gw clean` on a host where `.ztd/` runtime state must be preserved (INV-BUILD-OP-04). The command stops all services, moves the runtime directory to `.ztd-<MMDDHHMM>`, and invalidates CLI credentials.
- Assuming protocol package schemas alone provide an Operator implementation without the required L1-L5 governance engine (INV-BUILD-OP-05).
- Running multiple Operators in the same working directory on one host.

## Links out

- [Connect Operator to Gateway](connect_operator_to_gateway.md) — Enrollment, connection, health checks, and fleet operations.
- [Operator Architecture](../architecture/operator.md) — Service stack, execution boundary, Local-First Events Store, and tool handlers.
- [Protocol Architecture](../architecture/protocol.md) — Protocol schemas, models, and constants.
- [Build Applications](build_apps.md) — Connect applications to the Gateway.
