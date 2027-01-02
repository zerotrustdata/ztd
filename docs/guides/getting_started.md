---
doc_id: getting_started
title: Getting Started
audience: new users and platform evaluators
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - docs/guides/getting_started.md
  - Makefile
related:
  - docs/guides/local_models.md
  - docs/guides/unified_stack.md
  - docs/guides/connect_operator_to_gateway.md
  - docs/architecture/console.md
  - docs/architecture/auth.md
when_to_read: Setting up ztd for the first time, bootstrapping a demo environment, or understanding the platform's core execution model.
do_not_use_for:
  - Platform architecture details (docs/architecture/gateway.md)
  - Unified evaluation stack and witness Operators (docs/guides/unified_stack.md)
  - Authentication protocol details (docs/architecture/auth.md)
---

# Getting Started

## Overview

ztd is a zero-trust execution platform for agentic infrastructure. Its two core execution components are:

- **ztd Gateway**, the central Policy Decision Point (PDP): PKI authority, state store, pub/sub broker, and admission APIs.
- **ztd Operator**, the Policy Execution Point (PEP) for the runtime where that Operator process runs: an outbound-only mTLS connection to the Gateway, local audit vault, and governed tool execution.

Both roles run from the static `ztd` binary, selected by the `gw` or `operator` subcommand. The Gateway serves the browser console.

**Local models first.** The primary way to run ztd with models is fully local using **ZTD Engine** (`--inference-engine`, ztd's built-in in-process local inference engine — no external model daemon required), or an optional external local provider (`llama-server`, Ollama), serving open-weights models whose files you hold with every inference, receipt, and weight digest on your hosts. Follow the [Local Models Guide](local_models.md) after the quick start below. Hosted providers (Gemini, Anthropic, OpenAI, and others) are optional, separate, and untrusted: prompts and context leave your hosts, and ztd cannot attest which weights served a reply. See [Hosted providers are a separate trust boundary](local_models.md#hosted-providers-are-a-separate-trust-boundary).

## Quick Start

ztd runs natively on the machine as a host binary. Nothing is installed: the start script downloads one binary into a folder and runs it from there. On macOS, read the script, then run it. It never calls sudo.

```bash
curl -fsSL https://zerotrustdata.io/start.sh -o /tmp/ztd-start.sh
sh /tmp/ztd-start.sh
```

The same script is the Linux path. `curl -fsSL https://zerotrustdata.io/start.sh | sh` is the one-liner after you have read it.

On Windows, in PowerShell:

```powershell
irm https://zerotrustdata.io/start.ps1 | iex
```

`start.sh` downloads the release binary into `~/ztd` on Linux, and into `~/Library/Application Support/ztd` on macOS, after the SHA-256 checksum matches, then runs the same four steps as [`make quickstart`](#what-make-quickstart-does) from that directory. When `cosign` is on `PATH` it also verifies the Sigstore bundle for that release tag. `ZTD_REQUIRE_SIGSTORE=1` refuses a checksum-only download. `start.ps1` does the same with `ztd.ps1`, downloading `ztd.exe` into `~\ztd`; run the follow-up commands as `.\ztd.exe`. Neither uses sudo or Administrator, every step reuses existing state, and it shows the remedy when a step fails. Run the follow-up commands below from that directory. Both read these environment variables:

| Variable | Effect |
| :--- | :--- |
| `ZTD_DIR` | Binary and runtime directory. Default `~/Library/Application Support/ztd` on macOS and `~/ztd` on Linux. When unset, `start.sh` refuses a directory that already has files and is not an existing ztd directory. Finder metadata (`.DS_Store`) does not count. Runtime state lives in `$ZTD_DIR/.ztd/`. In PowerShell, set variables with `$env:ZTD_DIR='...'` before the command. |
| `ZTD_VERSION` | Download this `X.Y.Z` release instead of the latest. |
| `ZTD_OVERWRITE=1` | Replace an existing `$ZTD_DIR/ztd` (upgrade). A running Gateway keeps its version until `./ztd gw restart`. |
| `ZTD_REQUIRE_SIGSTORE=1` | Refuse the download unless `cosign` verifies the Sigstore bundle. On macOS, `brew install cosign`. |

To download only the binary into the current directory, use `curl -fsSL https://zerotrustdata.io/ztd.sh | sh` (or `irm https://zerotrustdata.io/ztd.ps1 | iex` in Windows PowerShell). Set `ZTD_DOWNLOAD_DIR` to write it somewhere else.

Nothing in this flow is installed. The scripts touch no package manager, service, `PATH` entry, registry key, or system directory, and every runtime file lives in `.ztd/` beside the binary. To remove ztd, run `./ztd gw stop` and delete the folder. Two items can live outside it. The Gateway's vault master key is the `ztd-platform` item in the macOS Keychain or the Linux Secret Service, when one is used; on Windows and with the Linux ssh-agent seal it stays in `.ztd/`. A Gateway CA you accepted with `./ztd login web` stays in your trust store. Binaries, checksums, Sigstore bundles, and release notes for every version are at [zerotrustdata.io/releases](https://zerotrustdata.io/releases/).

To build from source instead, clone the repository, run the platform setup with `--build-only`, then `make quickstart`:

On macOS:

```bash
git clone https://github.com/zerotrustdata/ztd.git && cd ztd
bash scripts/macos-setup.sh --build-only
make quickstart
```

On Linux:

```bash
git clone https://github.com/zerotrustdata/ztd.git && cd ztd
bash scripts/linux-setup.sh --build-only
make quickstart
```

On Windows, the same flow runs natively from PowerShell 7:

```powershell
git clone https://github.com/zerotrustdata/ztd.git; cd ztd
pwsh scripts/windows-setup.ps1 --build-only
make quickstart
```

Windows needs PowerShell 7, Git for Windows (its bash runs every Makefile recipe), GNU Make (`winget install ezwinports.make` or `choco install make`), and Go 1.27.5. Run `make` targets from PowerShell; WSL is not required. The setup script stops if a `GOROOT` environment variable points at a different Go install than the active toolchain, because builds would then use the wrong standard library.

### What setup does

`--build-only` checks Git, Make, curl, and Go (the version `go.mod` requires), then runs `make build-go`. That compiles `./ztd` from the committed console and evaluation explorer embeds and does not install Node.js. The full setup (no `--build-only`) also checks Node.js 22.22.2+, 24.15+, or 26+, and npm, because `make build` refreshes those embeds, and it installs the contributor toolchain that `make ci` needs. Either mode offers to install anything missing (`-y` accepts every prompt), creates `.env` from `.env.example` with mode `0600` (an existing `.env` is kept), and offers to add the checkout to your PATH. Rerunning setup reuses everything already installed.

### What `make quickstart` does

1. Builds `./ztd` with `make build-go` if it is absent. That uses the committed frontend embeds and does not need Node.js.
2. Starts a Gateway on `https://localhost:8443` in the default `doctrine` posture with an embedded data Operator, or reuses the Gateway that is already running.
3. Signs the CLI in as the Gateway owner with `./ztd login` (headless, no browser), or reuses the existing CLI identity.
4. Runs `./ztd operator run --all-active --cmd 'echo hello from ztd'`: the Gateway admits the command, the Operator re-verifies and executes it, and both record signed evidence locally.

Every step reuses existing state, so `make quickstart` is idempotent and safe to rerun.

| Goal | Command |
| :--- | :--- |
| Start a zero-config local-first stack with pinned models and 5-seat Tribunal | `./ztd up` (stop with `./ztd down`; inspect models with `./ztd models status`) |
| Watch governance live in the terminal | `./ztd tui` |
| Use the browser console | `./ztd login web`, then open `https://localhost:8443/console/` |
| Inspect the evidence for what ran | `./ztd gw data audit list --operator-session-id <id>` |
| Configure an IDE or desktop AI agent without launching it | `./ztd mcp agent setup cursor` (or `vscode`, `cline`, `codex`, `claude`, `gemini`, `goose`, `hermes`, `openclaw`, `opencode`, `devin`) |
| Launch a governed CLI AI agent | `./ztd mcp agent run claude` |
| Run local models and a first model evaluation | Follow `docs/guides/local_models.md`, then run `./ztd eval quickstart` |
| Stop the platform (state in `.ztd/` is kept) | `make down` (`./ztd gw stop` from the ztd directory) |

The headless identity drives the CLI and the TUI. The browser console uses passkey authentication, which `./ztd login web` registers; it also installs the Gateway root CA in the OS trust store.

**Windows and macOS:** The Gateway seals its vault key with DPAPI on Windows and the Keychain on macOS automatically; no ssh-agent is needed.

**First start, save the recovery key.** The first `./ztd gw start`, and the first `./ztd operator start` for a runtime that does not already share this login's master key, prints a recovery key once. Type it back to confirm you wrote it down. ztd does not write it to disk, does not log it, and will not show it again. If that key and the OS key store are both lost, that gateway or operator cannot be restored. A start without a terminal refuses to create the key unless you pass `--accept-unrecoverable`, which keeps the only copy in the OS key store. Put a saved key back with `./ztd gw recover` or `./ztd operator recover`. See [Recovery key](../architecture/encryption.md#recovery-key).

**macOS first run, what to expect:** (1) The first Gateway start (and the first run after upgrading or rebuilding `ztd`) shows a Keychain prompt for the `ztd-platform` item. That dialog wants your **Mac login password**, not a ztd account. The item is the vault master key and it stays in the login keychain. Choose **Always Allow**. It needs a GUI session, so run the first start from a GUI terminal rather than SSH. `start.sh` and `make quickstart` print this before the Gateway start, so the dialog is not a silent hang. (2) `./ztd login web` prints the Gateway CA fingerprint and asks before it installs that CA into your **login keychain** as an HTTPS trust root, for your account only. It is not trusted for code signing. Other accounts on the Mac are unchanged, and this step does not use sudo. macOS may show its own confirmation. The CA private key stays in the local vault. Decline the prompt, or pass `--no-system-trust`, to skip it. A CA left in the System keychain by an older install is listed on its own; removing that one uses sudo, affects every account, and runs only after you agree. If trust installation fails, the error includes the `security` command output. A failed install (a cancelled confirmation, or an SSH session with no GUI to show it) leaves no copy of the CA in the keychain, so rerunning `./ztd login web` from a GUI terminal retries it. (3) The start script clears Gatekeeper quarantine (`com.apple.quarantine`) only after the checksum matches. A binary you downloaded in a browser yourself is still quarantined until you verify it and run `xattr -d com.apple.quarantine ./ztd` (or right-click → Open).

**Linux without a desktop keyring:** The Gateway seals its vault key with an ssh-agent key when no Secret Service keyring is available. On a fresh SSH, server, WSL, or container installation, start an ssh-agent with a passphrase-protected Ed25519 or RSA key loaded before running `make quickstart` or `start.sh`: `eval "$(ssh-agent -s)" && ssh-add`. Generate a passphrase-protected key with `ssh-keygen -t ed25519` first only if this is a fresh installation with no key. On headless Linux, the CLI private key stays in memory inside the `SO_PEERCRED`-verified `ztd auth key-agent` session process by default (pass `--persist-cli-key` to `ztd login` / `ztd auth enroll user` to seal the CLI seed at `.ztd/secrets/.cli_identity.sealed` instead); run follow-up `./ztd` commands from the same user account and, when `ssh-agent` seals the vault or identity key, the same agent. For an existing vault, `gw start` and `gw restart` identify the original sealing key and print exact copy-and-paste recovery commands; in a terminal they can ask to load a matching local key into the current agent for 24 hours, with OpenSSH asking for that key's passphrase. A new key cannot open an existing seal. Keep the runtime and original key. See [Key Recovery](../devs/troubleshooting.md#vault-validation-and-key-recovery) and [Encryption Architecture](../architecture/encryption.md#master-key-and-keyring-providers).

### Zero-config local-first stack (`ztd up`, `ztd down`, `ztd models`)

To bootstrap a complete co-resident local zero-trust stack—Gateway, isolated outbound local Operators (`local-data`, `local-engine`, and a dedicated 5-seat `local-tribunal` when VRAM permits), SHA-256-pinned GGUF models in `.ztd/models/`, frozen model provenance, and automatic 5-seat ML-DSA-65 Tribunal binding—run:

```bash
./ztd models status
./ztd up
```

`ztd up` probes local GPU VRAM and host RAM, selects a zero-swap hardware profile (`local-pro`, `local-16g`, `local-8g`, or `local-edge`), verifies or downloads pinned GGUF artifacts (`./ztd models pull` / `./ztd models verify`), and starts the stack cleanly. Stop every local Operator and the loopback Gateway started by `ztd up` with `./ztd down`. Run `./ztd up --help`, `./ztd down --help`, and `./ztd models --help` for authoritative options, and see [Local Models Guide](local_models.md) for `hybrid` vs. `sovereign` modes and [Air-Gapped Deployment](air_gap.md) for offline sovereign bundles.

### Configure `.env`

Every `./ztd` command, including the `make` targets, loads `.env` from the working directory (the repo root) at startup. Setup creates it from `.env.example` with every entry commented, so the default flow (`make quickstart`, `make up`, `make gw`) needs no edits. Uncomment and set an entry when you need it:

| Key | Set it when |
| :--- | :--- |
| `ZTD_OLLAMA_ENDPOINT` | Optional: only when using an external Ollama local provider that is not on this host (default `http://127.0.0.1:11434`). Ignored when `--inference-engine` (ZTD Engine) or a llama.cpp flag is set. |
| `CLOUDFLARE_API_TOKEN` | You route a tunnel hostname with `./ztd gw tunnel route-dns` (see `docs/guides/cloudflare_tunnel.md`). |
| `GEMINI_API_KEY`, `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `BASETEN_API_KEY`, `NEBIUS_API_KEY`, `OPENROUTER_API_KEY`, `MISTRAL_API_KEY`, `MUSE_API_KEY`, `GROK_API_KEY` | Leave unset for a local-only deployment. Setting one enables that hosted inference class on every Inference Operator that starts with this `.env` (including the embedded Operator; `GROK_API_KEY` enables `xai`), and requests to it leave your hosts with no weight provenance (see `docs/guides/local_models.md`). The first three are also read by `./ztd mcp agent run gemini`, `claude`, or `codex`, whose model traffic goes to the vendor outside ztd. |

For Cloudflare Tunnel setup see [Cloudflare Tunnel](cloudflare_tunnel.md); for the hosted provider trust boundary see [Hosted providers are a separate trust boundary](local_models.md#hosted-providers-are-a-separate-trust-boundary).

```bash
$EDITOR .env
make gw
```

`.env` must stay owner-only (`chmod 600 .env`). On Linux and macOS, `./ztd` refuses to run a command unless `.env` is a regular file (not a symlink) owned by you or root with mode `0600` or `0400`. On every platform it refuses a line that is not `KEY=VALUE` and any key outside the secret and user_endpoint categories of `protocol/constants/env_vars.json`. A variable exported in your shell and an explicit flag both take precedence over `.env`. Every other setting is a flag: run `./ztd <command> --help`.

### Step by step

`make quickstart` composes the public CLI commands:

```bash
make build
./ztd gw start --capabilities data
./ztd login
./ztd operator run --all-active --cmd 'echo hello from ztd'
```

`make up` builds and starts the Gateway alone. `make gw` starts it with the embedded Operator (`GW_CAPABILITIES`, default `data`). Both listen on loopback (`127.0.0.1`) only, so just this host can reach them. Use `make up-public` or `make gw-public` when Operators on other hosts must enroll; see [Local or LAN-reachable Gateway](#local-or-lan-reachable-gateway).

### Gateway and Operators track

To run local Operators alongside the Gateway, start the Gateway, sign in as the owner, mint a one-time Device Link Key, and start each Operator in the foreground with its own working directory. `./ztd operator start` refuses a working directory that holds a Gateway runtime, so pass `--working-dir` when starting from the repo root:

```bash
make up
./ztd login
LINK_KEY=$(./ztd operator link-key -q)
make operator OPERATOR_ARGS="--endpoint localhost --link-key $LINK_KEY --capabilities inference --working-dir ~/.ztd-inference"
```

### Approve workload enrollments

List pending enrollment requests:

```bash
./ztd auth enroll pending
```

Approve one request with `./ztd auth enroll approve <request-id> --yes`, replacing `<request-id>` with an ID from that list.

Or review and approve pending requests sequentially:

```bash
./ztd auth enroll approve
```

### Verify a governed action and local evidence

Run the provider-free release smoke test from a built checkout:

```bash
smoke_root=".ztd/operators/release-smoke-$(date -u +%Y%m%dT%H%M%SZ)-$$"
./ztd test release-smoke --root "$smoke_root" --binary "$PWD/ztd"
```

On Windows, from PowerShell:

```powershell
$smokeRoot = ".ztd/operators/release-smoke-$([guid]::NewGuid().ToString('N'))"
./ztd test release-smoke --root $smokeRoot --binary "$PWD\ztd.exe"
```

The command starts and owns an isolated Gateway and data Operator, submits a governed file edit through the Gateway command API, creates and merges a document through the embedded Operator path, verifies exact read-back and signed receipts, exports both runtimes' reports, and stops only its own processes. It requires no model service, provider key, or existing platform runtime. Inspect the `evidence/` and `reports/` outputs under `$smoke_root`; the run artifacts remain there for review.

### Verify the stack is healthy

```bash
make status
./ztd tui
```

### Stop the platform

```bash
make down
```

This stops the local Operators and then the Gateway. Runtime state in `.ztd/` is preserved.

---

## Prerequisites

ztd runs natively on the host: compile the `ztd` binary and run it directly.

| Requirement | Version | Notes |
| :--- | :--- | :--- |
| Go | 1.27.5 | Required to build from source |
| Make | Any recent | Required to run Makefile targets |
| Git | Any recent | Required to clone the repository |
| curl | Any recent | Used by the setup scripts to download Go |
| Node.js and npm | 22.22.2+, 24.15+, or 26+ | Contributor toolchain and `make build`, which refreshes the embedded frontends. `make build-go` and `--build-only` use the committed embeds and do not need Node. |

---

## Build

### Build locally (native host)

```bash
make build
```

This builds the `ztd` binary for the current platform and places it at:
- Repository root: `./ztd`
- Platform-specific: `bin/ztd-<os>-<arch>`

Native host builds link static `llama.cpp` directly into the single `./ztd` binary (`ZTD_ENGINE=1` default, `-trimpath`; see [In-Process Inference Engine Architecture](../architecture/engine.md)). Cross-compiled targets and `ZTD_ENGINE=0` builds compile pure Go (`CGO_ENABLED=0`).

Additional build targets:

| Target | Description |
| :--- | :--- |
| `make build` | Build for current OS/architecture |
| `make build-all` | Build for all platforms (linux, windows, darwin) |
| `make build-linux` | Linux: amd64, arm64, 386 |
| `make build-darwin` | macOS: amd64, arm64 |
| `make build-windows` | Windows: amd64, arm64 |

For cross-compilation (writes `bin/ztd-<os>-<arch>` only; `./ztd` stays the host binary):

```bash
make build-target GOOS=linux GOARCH=amd64
make build-target GOOS=darwin GOARCH=arm64
make build-target GOOS=windows GOARCH=amd64
```

ztd is built and distributed natively; container execution is not maintained or supported as a distribution image.

Or download the binary from a running Gateway's unauthenticated `/.well-known/ztd/bin/` route on its HTTPS listener. The route serves only binaries listed in `bin/ztd-binaries.json`, which `make build-all` writes on the Gateway host; it returns 404 after a plain `make build`. On the Gateway host, trust the Gateway CA bundle written at startup:

```bash
curl --cacert .ztd/pki/trust/ztdg-ca-bundle.pem -fSLO https://localhost:8443/.well-known/ztd/bin/ztd-linux-amd64
chmod +x ztd-linux-amd64
```

The download route does not verify signatures. For production use, verify a release binary from the release set as described below.

### Verify a release binary

Each published release binary ships with two companion files: `<binary>.sha256` (checksum) and `<binary>.sigstore.json` (Sigstore bundle with the signature and signing certificate). Download the binary and its `.sha256` and `.sigstore.json` files into an empty directory from the GitHub release for the tag you are installing. The examples below use `v1.20.0`; substitute that tag everywhere, including the certificate identity. A checksum match against a file from the same host is not a signature check.

Run the checksum check on Linux:

```bash
sha256sum -c ztd-linux-amd64.sha256
```

On macOS, run:

```bash
shasum -a 256 -c ztd-darwin-arm64.sha256
```

On Windows, from PowerShell:

```powershell
$expected = (Get-Content .\ztd-windows-amd64.exe.sha256).Split(' ')[0]
$actual = (Get-FileHash -Algorithm SHA256 .\ztd-windows-amd64.exe).Hash
if ($expected -ne $actual) { throw 'checksum mismatch: do not run this binary' }
```

Then verify the signer identity with `cosign`. On macOS the binary name is `ztd-darwin-arm64` or `ztd-darwin-amd64`, and the bundle name matches:

```bash
cosign verify-blob \
  --bundle ztd-linux-amd64.sigstore.json \
  --certificate-identity 'https://github.com/zerotrustdata/ztd/.github/workflows/release-binary.yml@refs/tags/v1.20.0' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  ztd-linux-amd64
```

A successful run prints `Verified OK`. Do not run a binary when either check fails. The signing identity and release workflow are owned by [Release Process](../devs/release_process.md#release-signing).

---

## Run the Gateway

### Run natively on localhost

**Start the Gateway only:**

```bash
make up
```

**Start the Gateway with its embedded Operator:**

```bash
make gw
```

`make gw` starts the Gateway in a single process and passes `GW_CAPABILITIES` (default `data`) to `--capabilities` on its embedded Operator. Add capabilities for one run with `GW_CAPABILITIES`, for example `data,inference,observer`. Setting `MODEL_STORAGE_ROOT` to the local model directory adds the Provenance capability and passes the path as `--model-storage-root`:

```bash
make gw GW_CAPABILITIES=data,inference,observer MODEL_STORAGE_ROOT=~/models GW_ARGS='--inference-engine --inference-llamacpp-model-root ~/models --model-storage-format llamacpp'
```

To start the Gateway directly with `./ztd gw start` and embedded local inference (the [Local Models Guide](local_models.md) walks through each path end to end):

- **ZTD Engine (built-in in-process local engine, recommended — no external daemon)**:
  ```bash
  ./ztd gw start --capabilities data,inference,provenance,observer --inference-engine --inference-llamacpp-model-root ~/models --model-storage-root ~/models --model-storage-format llamacpp
  ```
- **Optional external local providers (`llama-server` or Ollama)**:
  ```bash
  # Managed llama-server router (loopback port 11480 by default)
  ./ztd gw start --capabilities data,inference,provenance,observer --inference-llamacpp-managed --inference-llamacpp-model-root ~/models --model-storage-root ~/models --model-storage-format llamacpp

  # External llama-server --models-dir router
  ./ztd gw start --capabilities data,inference --inference-llamacpp-endpoint http://127.0.0.1:8080 --inference-llamacpp-model-root ~/models

  # External Ollama provider (uses --inference-ollama-endpoint, ZTD_OLLAMA_ENDPOINT, or http://127.0.0.1:11434)
  ./ztd gw start --capabilities data,inference,provenance,observer --inference-ollama-endpoint http://127.0.0.1:11434 --model-storage-root ~/.ollama/models
  ```

See [Unified Stack Guide](unified_stack.md#start-the-gateway-and-operators) for full ZTD Engine and external local provider startup workflows, tuning flags, and separate Operator topologies, and run `./ztd gw start --help` for the complete flag set.

Capabilities are fixed when the Gateway starts. Run `make down` before `make gw` (or `./ztd gw stop` before `./ztd gw start`) to change them; `gw start` against a running Gateway with different flags lists the differences and exits nonzero. `make gw` ends with the `gw status` output. This sample shows ZTD Engine with inference, provenance, and observer enabled:

```text
Gateway  online (PID 29424)

Operators
  OPERATOR ID        TYPE      STATUS  HOST   CAPABILITIES                        DIRECTORY
  embedded-operator  embedded  active  local  data,inference,provenance,observer  /home/you/ztd

Operator flags
  OPERATOR ID        CAPABILITY  FLAG                             VALUE
  embedded-operator  inference   --inference-engine               true
  embedded-operator  inference   --inference-llamacpp-model-root  /home/you/models
  embedded-operator  inference   --inference-keep-alive           (default)
  embedded-operator  provenance  --model-storage-root             /home/you/models
  embedded-operator  provenance  --model-storage-format           llamacpp
  embedded-operator  provenance  --provenance-operator-id         (default)
  embedded-operator  observer    --provider-boundary-observer-id  (default)

Enrollments  users 1 | pending 0 | apps 0 | dashboards 0
Consensus  not bound (posture doctrine does not require L2)

Console  https://localhost:8443/console/
```

### Local or LAN-reachable Gateway

The Gateway HTTPS listener (8443) binds `127.0.0.1` by default, so only processes on the Gateway host can reach it. Operators on other hosts cannot reach the Gateway until it listens on a reachable interface.

| Target | Listens on | Use when |
| :--- | :--- | :--- |
| `make up` | `127.0.0.1` | Gateway and every Operator run on this host |
| `make gw` | `127.0.0.1` | Single process with the embedded Operator, local use only |
| `make up-public` | `0.0.0.0` | Operators on other hosts enroll against this Gateway |
| `make gw-public` | `0.0.0.0` | Embedded Operator plus Operators on other hosts |

The `-public` targets pass `--listen-host 0.0.0.0` to `./ztd gw start` and otherwise behave exactly like `make up` and `make gw`, including `GW_ARGS`, `GW_CAPABILITIES`, and `MODEL_STORAGE_ROOT`. Remote Operators also need port 8443 open through any host firewall and a Device Link Key (`./ztd operator link-key`) for first enrollment. Capabilities and listen host are fixed when the Gateway starts; run `make down` before switching between local and public.

### Gateway configuration

The Gateway starts in Doctrine posture by default (L1 enforced, L2/L3 audited). Posture is fixed at startup; pass `--posture` with one of the values below to `./ztd gw start`:

| Posture | Enforced | Audited only |
| --- | --- | --- |
| `doctrine` (default) | L1 | L2, L3 |
| `consensus` | L1, L2 | L3 |
| `ratify` | L1, L3 | L2 |
| `notary` | L1, L2, L3 | — |

For example, to require human authorization:

```bash
./ztd gw start --posture ratify
```

Under `consensus` and `notary`, L2 also needs a bound consensus before the Gateway is ready. See [Governance Postures](#governance-postures) for the binding and vote rules.

The Gateway has a single HTTPS listener, default port `8443` (`--https-port`), defined in [`internal/constants/ports.go`](../../internal/constants/ports.go); there is no plain-HTTP listener.

### Monitor the Gateway

Check health and status:

```bash
./ztd gw status
```

View logs in real time:

```bash
./ztd gw logs -f
```

### Runtime state

All runtime state is written to `.ztd/` in the working directory:

| Path | Contents |
| :--- | :--- |
| `.ztd/pki/` | CA hierarchy and trust bundles |
| `.ztd/secrets/` | Bootstrap secrets and vault key |
| `.ztd/data/` | SQLite databases and blobs |
| `.ztd/vault/` | Encrypted audit vault |
| `.ztd/logs/` | Component logs (identifiers and metadata only, never command lines, output, or paths). The Gateway log `ztd.log` rotates by size; see `docs/devs/troubleshooting.md`. |

For Gateway log rotation and process diagnostics, see [Troubleshooting](../devs/troubleshooting.md#gateway-process-diagnosis).

### Stop the Gateway

```bash
make down
```

---

## Use the Protocol Library (Go Module)

To import the ztd wire protocol, constants, or protobuf definitions into custom clients or services, add the module from inside your own Go module (`go mod init` first if you have none):

```bash
go get github.com/zerotrustdata/ztd@v1.20.0
```

Import in Go code, then run `go mod tidy` to record the protobuf runtime dependencies:

```go
import (
    "github.com/zerotrustdata/ztd/protocol"
    commonv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/common/v1"
)
```

---

## Authenticate the CLI

After the Gateway is running, sign in to bootstrap the PKI hierarchy and issue mTLS credentials:

```bash
./ztd login        # headless CLI identity (no browser, no OS trust changes)
./ztd login web    # browser passkey; also installs the Gateway root CA in the OS trust store
```

The headless identity cannot authenticate to the Console; `./ztd login web` registers a passkey for it. `./ztd logout` ends the user's sessions on every machine; see `./ztd logout --help`.

## Connect an Operator

### Start a remote operator

To connect an Operator on a remote host to the Gateway:

1. Start the Gateway with `make up-public` or `make gw-public` (a Gateway started with `make up` or `make gw` listens only on `127.0.0.1`).
2. Mint a one-time Device Link Key on the Gateway host with `./ztd operator link-key`.
3. On the remote host, set `GATEWAY_HOST` and `LINK_KEY` and start the Operator:

```bash
./ztd operator start --endpoint "$GATEWAY_HOST" --link-key "$LINK_KEY"
```

The Operator pins the Gateway Root CA during the TLS 1.3 handshake and initiates platform enrollment automatically. The Gateway holds the request in `pending_approval` until an enrolled owner approves it with `./ztd auth enroll approve <request-id> --yes`. See [Connect Operator to Gateway](connect_operator_to_gateway.md) for full enrollment and deployment options.

---

## MCP Agent Integration

ztd integrates with 11 AI coding agents and IDEs (`claude`, `cline`, `codex`, `cursor`, `devin`, `gemini`, `goose`, `hermes`, `openclaw`, `opencode`, `vscode`) to provide governed MCP tool access. Run `./ztd mcp agent --help` for the full command set:

```bash
./ztd mcp agent list
./ztd mcp agent show claude
./ztd mcp agent setup cursor     # write native MCP config + enroll app identity without launching (ideal for IDEs)
./ztd mcp agent verify claude    # verify launcher config and tool lockdown without launching (CI-safe)
./ztd mcp agent run claude       # enroll, lock down, and launch a CLI agent
./ztd mcp agent run goose
```

`ztd mcp agent setup <agent>` backs up existing user configuration to `.bak`, merges ztd's stdio MCP entry while preserving other settings, verifies tool-interception rules, and enrolls `spiffe://ztd.local/app/<agent>` without starting the agent binary (pass `--config-only` to write and verify the local config file offline). `claude`, `gemini`, and `goose` enforce strict native tool lockdown; the remaining agents enforce partial lockdown and accept `--sandbox` on `ztd mcp agent run` for OS kernel confinement (see [AI Agents and the ztd Governance Boundary](../architecture/agents.md)).

`ztd mcp agent run goose` launches an interactive Goose session. A one-shot task is forwarded with `-t` (or `-i` / `--recipe`); the launcher starts `goose run` for those flags because `goose session` does not accept them. Goose can run locally against standalone `ztd engine serve` (OpenAI-compatible loopback API) or an external local provider such as Ollama with no vendor account:

```bash
./ztd mcp agent run goose -- --provider ollama --model qwen2.5:0.5b -t "Call run_shell_command: command echo, args [\"hello\"]"
```

The launcher governs the agent's tool calls, not its model calls: Goose talks directly to whichever local model endpoint it is configured for, and `claude`, `codex`, and `gemini` send prompts and context to their vendors outside the ztd boundary ([Coding agents and local models](local_models.md#coding-agents-and-local-models)). The first launch enrolls the `goose` application. Under `doctrine` and `consensus` the signed-in owner CLI approves that enrollment in-line. Under `ratify` and `notary` the launcher prints a passkey approval URL and waits.

`make test-agent-smoke` is the same path as a non-interactive check: it builds `./ztd`, pulls `qwen2.5:0.5b` (override with `ZTD_SMOKE_MODEL`), runs one allowed `echo` and one L1-denied `rm -rf /`, and checks `ztd audit verify` plus `ztd report verify`. See [Automation Scripts](../architecture/scripts.md#smoke-and-onboarding-tests).

---

## Post-Bootstrap Actions

```bash
./ztd gw status           # Gateway health, Operators, and enrollment counts
./ztd gw data operators   # List enrolled operators
./ztd gw data users       # List users
./ztd --help              # Full command reference
```

List the audit events for one Operator session with `./ztd gw data audit list --operator-session-id <id>`, replacing `<id>` with the session ID.

---

## Governance Postures

| Posture | L1 Doctrine | L2 Consensus | L3 Notary | Flag |
| :--- | :--- | :--- | :--- | :--- |
| Doctrine (default) | Enforced | Audited | Audited | `--posture doctrine` |
| Consensus | Enforced | Enforced | Audited | `--posture consensus` |
| Ratify | Enforced | Audited | Enforced | `--posture ratify` |
| Notary | Enforced | Enforced | Enforced | `--posture notary` |

Under `consensus` and `notary`, L2 requires a bound consensus. Until one is bound, `gw status` reports `NOT BOUND`, `/health` reports `governance_ready: false`, and eval campaign runs refuse to start. Bind it with `./ztd consensus enroll tribunal --model <tag>` as described in [Build a Gateway](build_gateway.md). Under an L2 posture, L2 votes only on state-changing actions; inference, observation, and read-only targets get no vote round.

Universal checks (transaction hash integrity, nonce reservation, expiry, state-root Merkle verification, and payload decoding) fail closed across all postures. Admitted actions continue through L4 Warden verification and L5 Actuator dispatch. See [Gateway Architecture](../architecture/gateway.md) for details.

---

## Next Steps

- [Local Models Guide](local_models.md) — Run ztd with built-in ZTD Engine or optional external local providers (`llama-server`, Ollama); the hosted provider boundary.
- [Unified Stack Guide](unified_stack.md) — Operate the host-native single-host stack and evaluation campaigns.
- [Build Gateway](build_gateway.md) — Gateway build reference, configuration, and custom implementations.
- [Build Operator](build_operator.md) — Build and deploy custom Operators.
- [Connect Operator to Gateway](connect_operator_to_gateway.md) — Enrollment, mTLS configuration, and multi-operator deployment.
- [Connect Applications to Gateway](connect_apps_to_gateway.md) — Integrate application-layer adapters and SDKs.
- [Gateway Architecture](../architecture/gateway.md) — Platform architecture and verification sequence.
- [MCP Specification](../../protocol/docs/mcp.md) — Model Context Protocol wire contract.
- [Protocol Architecture](../architecture/protocol.md) — Protocol schemas, constants, and envelope serialization.
