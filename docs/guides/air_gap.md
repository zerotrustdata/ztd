---
doc_id: air_gap
title: Air-Gapped Deployment
audience: platform operators and infrastructure teams
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - docs/guides/air_gap.md
  - Makefile
  - go.mod
  - scripts/build-sovereign-bundle.sh
  - internal/services/inference/model_manifest.json
related:
  - docs/guides/local_models.md
  - docs/guides/unified_stack.md
  - docs/guides/connect_operator_to_gateway.md
  - docs/architecture/models.md
  - docs/architecture/network.md
  - docs/architecture/encryption.md
when_to_read: Deploying ztd inside a network-isolated environment; staging binaries and protocol libraries for offline transfer.
do_not_use_for:
  - Runtime encryption and vault mechanics (docs/architecture/encryption.md)
  - Network identity, PKI, and TLS configuration (docs/architecture/network.md)
  - Operator enrollment and cross-gateway connectivity (docs/guides/connect_operator_to_gateway.md)
---

# Air-Gapped Deployment

## Purpose

Documents how to stage ztd for deployment in network-isolated environments using native binaries or source builds. Covers media transfer, offline build procedures, CLI user enrollment, and air-gap verification.

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
- [Owned surfaces](#owned-surfaces)
- [Procedures](#procedures)
  - [Supported deployment forms](#supported-deployment-forms)
  - [Runtime network behavior in air-gap](#runtime-network-behavior-in-air-gap)
  - [Local assets and persistence](#local-assets-and-persistence)
  - [Prepare a native binary](#prepare-a-native-binary)
  - [Build and import a sovereign offline bundle](#build-and-import-a-sovereign-offline-bundle)
  - [Stage local models for the air gap](#stage-local-models-for-the-air-gap)
  - [Verification and isolation checklist](#verification-and-isolation-checklist)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

### Isolation Properties (`INV-AIR-ISO`)

| ID | Rule |
| :--- | :--- |
| INV-AIR-ISO-01 | Air-gap isolation is an infrastructure property enforced by host, firewall, and network controls. The CLI has no `--air-gap` switch. |
| INV-AIR-ISO-02 | The JWT/JWKS verifier is enabled only when `Gateway.JWKSURL` (`internal/config/config.go`) is non-empty. The shipped `ztd gw start` does not set it: the production serve path (`internal/cli/serve/gateway.go`) does not pass it, and no CLI flag or environment variable exposes it. Every other optional integration (MCP/A2A proxies, consensus, LLM providers) MUST use an approved internal endpoint or remain unset. Public endpoints MUST NOT be configured inside the air gap. |
| INV-AIR-ISO-03 | Governance admits tools only when invoked through a governed ingress and executed by the L5 Actuator (`INV-ARCH-INGR-01` in `docs/architecture/overview.md`). Client-native tools, direct shell execution, and external MCP servers run outside the governance boundary, so network policy alone MUST control their reachability to DNS, HTTP, SSH, and cloud metadata endpoints. |

### Build and Transfer (`INV-AIR-BUILD`)

| ID | Rule |
| :--- | :--- |
| INV-AIR-BUILD-01 | Native binary builds MUST use `GOTOOLCHAIN=local GOFLAGS=-mod=vendor` to ensure the checked-in vendor tree provides all dependencies. Go 1.27.5 MUST already be installed; automatic toolchain downloading is prohibited. |
| INV-AIR-BUILD-02 | A source archive MUST include the committed Gateway frontend embeds under `internal/services/gateway/console/static/` and `internal/services/gateway/explorer/static/`. `ZTD_ENGINE=0 make build-go` compiles those embeds into a pure-Go (`CGO_ENABLED=0`) `./ztd` without Node.js or a C++ `llama.cpp` checkout (`ZTD_ENGINE=1` builds link static `llama.cpp` via `build-llamacpp` for built-in ZTD Engine inference; `make build` refreshes embeds with `npm`). |
| INV-AIR-BUILD-03 | `make test-airgap` verifies vendor tree presence and a vendored Go build, but does NOT verify runtime egress blocking or endpoint configuration. |

### Runtime Behavior (`INV-AIR-RUNTIME`)

| ID | Rule |
| :--- | :--- |
| INV-AIR-RUNTIME-01 | The Gateway listens on a single HTTPS port, default 8443 (health, CA discovery, binary downloads, Device Link Key enrollment, authenticated APIs, console, WebSocket pub/sub). A background `gw start` selects the next free port when the default is busy. There is no plain-HTTP listener. |
| INV-AIR-RUNTIME-02 | The Operator opens no inbound service port. It initiates an outbound-only mTLS WebSocket connection to the Gateway's pub/sub endpoint. |
| INV-AIR-RUNTIME-03 | The platform does not send telemetry or error reports to any hosted service. Operational events, SSE events, and audit records remain host-local. |
| INV-AIR-RUNTIME-04 | Gateway and Operator each maintain separate `.ztd/` runtime trees on their respective hosts. Operator state is local and authoritative to that host. |

## Owned surfaces

| Claim | Path | Verify |
| :--- | :--- | :--- |
| Makefile air-gap target | `Makefile` | `make test-airgap` |
| Go vendor build support | `go.mod`, `vendor/` | `go build -mod=vendor ./...` |
| Gateway port default | `internal/constants/ports.go` | HTTPS 8443 |
| Port registry entries | `protocol/constants/ports.json` | Lists the HTTPS 8443 value |
| Sovereign offline bundle packager | `scripts/build-sovereign-bundle.sh`, `Makefile` (`release-sovereign-bundle`) | `make release-sovereign-bundle` |
| Compiled-in local model manifest | `internal/services/inference/model_manifest.json` | `make models-check`, `./ztd models catalog --json` |

## Procedures

### Supported deployment forms

1. **Native binary**: Transfer a prebuilt static `ztd` binary and its `.sha256` checksum sidecar for the target OS and architecture. No runtime compiler or toolchain is required on the target host.
2. **Offline source build**: Transfer the complete source tree including `vendor/`, the committed evaluation-explorer and console embeds, and a build host with Go 1.27.5 pre-installed.

### Runtime network behavior in air-gap

The Gateway exposes one network-facing port, HTTPS 8443. It binds to `127.0.0.1` by default; `--listen-host` sets the bind address for hosts that reach the Gateway over the air-gapped network. It serves health checks, CA bundle discovery, binary downloads, Device Link Key CLI recovery and enrollment, authenticated APIs, the embedded browser console, WebAuthn ceremonies, governance envelopes, MCP/A2A ingress, WebSocket pub/sub, SSE, and audit services.

The `--eval-explorer` flag (default `true`) starts the loopback feed listeners: `127.0.0.1:8081` (authenticated ingest), `127.0.0.1:8082` (anonymous reads, bound only when `--public-spectator` is true), and `127.0.0.1:5173` (explorer); pass `--eval-explorer=false` to start none of them. `--public-spectator=false` binds no `127.0.0.1:8082` listener and starts no bucket publisher, while the feed store, private ingest, publisher, and explorer listener still run. Private ingest stays loopback-only; `--public-spectator-allow-container-bind` lets the public read and explorer listeners bind `0.0.0.0` in a container or direct VM deployment.

The Operator connects outbound to port 8443 and exposes no inbound ports. All communication between Gateway, Operator, and CLI stays within the air-gapped network perimeter, using FIPS 203 ML-KEM TLS 1.3 and FIPS 204 ML-DSA-65 PKI and receipts with zero external CA or OCSP dependencies. Remote Operators enroll over `:8443` with a one-time Device Link Key minted on the Gateway (`./ztd operator link-key`), pinning the Gateway Root CA during the TLS 1.3 handshake.

### Local assets and persistence

The Gateway browser console is embedded in the binary and served locally without external CDN requests. Runtime state is stored under `.ztd/`:

- `data/`: SQLite database `ztd.db` (state, replay nonces, execution records).
- `data/ledger/`: Encrypted Git-backed ledger repositories.
- `pki/`: Root CA, intermediate CAs, issued certificates, and trust bundles.
- `secrets/`: Keystore secrets, including the vault key (`vault_key`), and the bootstrap digest.
- `vault/`: Vault header (`vault.header`) with the wrapped data-encryption key metadata.
- `logs/`, `pids/`: Operational runtime state.

The Gateway schema (`internal/services/gateway/db/schema.sql`) contains only `CREATE TABLE IF NOT EXISTS` statements and no `ALTER` or `DROP` statements, so an existing `ztd.db` keeps its current tables and is not migrated. Start the Gateway and every Operator from a new runtime root.

### Prepare a native binary

Run on a connected build host from the repository root (or run `make build-go` on an offline build host without Node.js using the committed embeds):

```bash
# Verify the checked-in vendor tree
GOTOOLCHAIN=local GOFLAGS=-mod=vendor make test-airgap

# Build for the host from committed embeds without Node.js (pure Go, no llama.cpp C++ build)
GOTOOLCHAIN=local GOFLAGS=-mod=vendor ZTD_ENGINE=0 make build-go

# Build for the host with built-in ZTD Engine using a staged local llama.cpp source tree
GOTOOLCHAIN=local GOFLAGS=-mod=vendor LLAMACPP_DIR=/path/to/llama.cpp make build-go

# Build for the connected host (refreshes frontend embeds via npm)
GOTOOLCHAIN=local GOFLAGS=-mod=vendor make build

# Or build for all supported platforms (refreshes frontend embeds via npm)
GOTOOLCHAIN=local GOFLAGS=-mod=vendor make build-all
```

Transfer artifacts through the approved media-transfer process:

```bash
cd bin
sha256sum -c ztd-linux-amd64.sha256
install -m 0755 ztd-linux-amd64 /usr/local/bin/ztd
```

Start the Gateway:

```bash
ztd gw start --cert-mode localhost
ztd auth enroll user
```

For headless systems without a browser (`ztd login` is equivalent to `ztd auth enroll user --headless`):

```bash
ztd login
```

The headless identity is mTLS-only and cannot authenticate to the console. On an already-bootstrapped Gateway, another enrolled CLI approves a recovery request with `ztd auth approve-recovery <token>`, or the Gateway host approves it locally with `ztd auth approve-recovery <token> --gateway-host`.

### Build and import a sovereign offline bundle

For repeatable zero-config air-gapped deployments using the compiled-in SHA-256-pinned model catalog (`internal/services/inference/model_manifest.json`), stage and pack a deterministic sovereign bundle on a connected build host:

```bash
# Stage required GGUF weights into .ztd/models/ and verify digests on the connected host
./ztd models pull --profile local-16g --mode sovereign
./ztd models verify

# Build deterministic .tar.gz bundle + .sha256 sidecar (./ztd + models/ + bundle-manifest.json + SHA256SUMS)
make release-sovereign-bundle PROFILE=local-16g MODE=sovereign
```

`make release-sovereign-bundle` invokes `scripts/build-sovereign-bundle.sh`, reading `./ztd --json models catalog`, verifying every required GGUF file's byte size and SHA-256 digest on disk, and writing `bin/ztd-sovereign-<version>-<os>-<arch>-<profile>-<mode>.tar.gz` plus its `.sha256` sidecar (supported profiles: `local-pro`, `local-16g`, `local-8g`, `local-edge`; modes: `hybrid`, `sovereign`).

Transfer the bundle archive and `.sha256` sidecar across the air gap, verify the archive checksum, and either import verified models into `.ztd/models/` or bootstrap the entire local stack strictly offline (never opening outbound download sockets):

```bash
sha256sum -c ztd-sovereign-v1.20.0-linux-amd64-local-16g-sovereign.tar.gz.sha256

# Option 1: Import and SHA-256-verify models offline into .ztd/models/
./ztd models import --bundle ./ztd-sovereign-v1.20.0-linux-amd64-local-16g-sovereign.tar.gz

# Option 2: Import and start the co-resident local stack strictly offline in one command
./ztd up --offline --bundle ./ztd-sovereign-v1.20.0-linux-amd64-local-16g-sovereign.tar.gz --mode sovereign
```

Run `./ztd models import --help` and `./ztd up --help` for authoritative flags (`INV-DOC-STYLE-07`).

### Stage local models for the air gap

Inference inside the air gap uses a local engine or provider only: built-in **ZTD Engine** (`--inference-engine`, recommended) or an optional external local provider (`llama-server` or Ollama). Hosted provider classes need internet access to a vendor API and cannot run here; see [Local Models Guide](local_models.md#hosted-providers-are-a-separate-trust-boundary).

On a connected host running a Gateway with ZTD Engine ([Local Models Guide](local_models.md#path-a-ztd-engine-built-in-recommended)), stage the models you need. Each file is downloaded from its pinned Hugging Face revision and checked against its pinned SHA-256:

```bash
./ztd eval models pull qwen3.5:0.8b --provider ztd-engine
```

Record a digest for each staged GGUF file in the model root, transfer the files and digests through the approved media-transfer process, and check them on the target before copying them into its model root:

```bash
sha256sum *.gguf > models.sha256
sha256sum -c models.sha256
```

Start the target Gateway or Inference Operator with `--inference-engine` and the same model root and storage format flags, then bind the registry to the files on disk:

```bash
ztd eval models freeze --provider ztd-engine
```

### Verification and isolation checklist

Run `make test-airgap` in the staged source tree before transfer to verify:
1. `vendor/` directory exists.
2. `go build -mod=vendor ./...` succeeds.

On the air-gapped target host:
- Block outbound internet traffic at host firewall and network perimeter.
- Do not configure any endpoint outside the air gap (INV-AIR-ISO-02).
- Point consensus application endpoints at internal `https://` hosts. `ValidateConsensusEndpoint` (`internal/models/consensus_endpoint.go`) rejects any other scheme, empty host, userinfo, or fragment.
- For Tribunal consensus (`./ztd consensus enroll tribunal --model <tag>`), bind a local registry model tag. A hosted registry model sends scrubbed vote prompts to its provider, so an air-gapped Gateway binds a local model. Hosted Jev access is disabled by default, so leave it off; the bind command rejects hosted Jev use unless `--allow-hosted` is given. With no hosted API key set (`GEMINI_API_KEY`, `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `BASETEN_API_KEY`, `NEBIUS_API_KEY`, `OPENROUTER_API_KEY`, `MISTRAL_API_KEY`, `MUSE_API_KEY`, or `GROK_API_KEY`) on any Inference Operator, no hosted class is available; `./ztd gw status` then shows no `hosted-providers` row.
- Restrict permissions on `.ztd/` (directory mode 0700, sensitive files 0600).

## Anti-patterns

- Using `GOTOOLCHAIN=auto` during offline builds (INV-AIR-BUILD-01).
- Configuring public internet endpoints inside an isolated environment (INV-AIR-ISO-02).
- Relying on `make test-airgap` to prove runtime network isolation; firewall rules must be verified separately (INV-AIR-BUILD-03).
- Sharing `.ztd/` runtime directories between Gateway and Operator instances (INV-AIR-RUNTIME-04).

## Links out

- [Local Models Guide](local_models.md) — ZTD Engine and optional local provider setup, local-only verification, and the hosted provider boundary.
- [Unified Stack Guide](unified_stack.md) — Host-native stack lifecycle and evaluation topology.
- [Connect Operator to Gateway](connect_operator_to_gateway.md) — Operator enrollment and connectivity.
- [Network Architecture](../architecture/network.md) — PKI hierarchy, TLS boundaries, and port topology.
- [Encryption Architecture](../architecture/encryption.md) — Vault mechanics and key derivation.
