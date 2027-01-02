---
doc_id: unified_stack
title: Unified Stack Guide
audience: platform operators and evaluators
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - Makefile
  - docs/guides/
related:
  - docs/guides/getting_started.md
  - docs/guides/local_models.md
  - docs/guides/build_operator.md
  - docs/guides/connect_operator_to_gateway.md
  - docs/architecture/evals.md
  - docs/architecture/model-provenance.md
  - docs/architecture/console.md
  - docs/architecture/auth.md
when_to_read: Running the ztd platform end-to-end on one host, bootstrapping evaluation campaigns with witness Operators, or troubleshooting stack health.
do_not_use_for:
  - CLI flag inventory (use ./ztd <command> --help)
  - Evaluation execution details (docs/architecture/evals.md)
  - Authentication protocol details (docs/architecture/auth.md)
---

# Unified Stack Guide

Describes how to run the ztd platform on one host as processes of the `ztd` binary: the Gateway, a Data Operator, an Inference Operator, and witness Operators (Observer and Provenance) that enroll from the provider host. The Gateway serves the browser console. Also documents the Gateway and Operator startup workflows for built-in **ZTD Engine** (`--inference-engine`), optional external local providers (managed/external `llama-server` routers and Ollama), and optional hosted providers, along with the evaluation campaign topology used for governed model scoring.

Run all commands from the repository root unless noted otherwise.

## Purpose

This guide covers the unified evaluation stack on one host: how to start it, enroll Operator sessions, run campaigns, and observe execution. It assumes familiarity with the ztd platform's governance model. For a quick start, see [Getting Started](getting_started.md). For the flag inventory, run `./ztd gw start --help` and `./ztd operator start --help`.

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
- [Owned surfaces](#owned-surfaces)
- [Procedures](#procedures)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

| ID | Rule |
| :--- | :--- |
| INV-STACK-01 | The host stack runs as processes of the `ztd` binary on the Gateway host: `make up` or `./ztd gw start` for the Gateway, and `make operator` or `./ztd operator start` for each outbound Operator. Each Operator MUST run in its own working directory; `./ztd operator start` refuses a working directory that holds a Gateway runtime. |
| INV-STACK-02 | Operator health is determined by the Gateway registry (`./ztd operator list`), not by process existence. An Operator that has not enrolled or whose heartbeat is `stale` is not ready. |
| INV-STACK-03 | The Inference Operator MUST enroll with `--capabilities inference` before any scored campaign run starts. Run preparation fails when no active Operator has the inference capability. |
| INV-STACK-04 | A local inference host is witnessed either by itself or by dedicated witnesses. An Inference Operator enrolled with `--capabilities inference,provenance,observer` witnesses its own attempts, and any number of such hosts run campaigns at once. Otherwise the Observer and Provenance Operators enroll as separate dedicated sessions (without `inference`), and each witness role resolves to exactly one active dedicated Operator. Re-enrolling the same identity supersedes the previous lease. |
| INV-STACK-05 | Campaign identity (campaign ID and registry digest) travels on each governed inference dispatch from the campaign controller. `./ztd operator start` takes no campaign flag, so the Inference Operator has no startup campaign binding. |

## Owned surfaces

| Claim | Path | Verify |
| :--- | :--- | :--- |
| Host lifecycle targets (`up`, `gw`, `operator`, `status`, `down`) | `Makefile` | `make help` |
| Gateway start flags, including embedded Operator capabilities and public spectator listeners | `internal/cli/cmd/gw` | `./ztd gw start --help` |
| Operator start flags, including inference, provenance, and observer settings | `internal/cli/cmd/operator` | `./ztd operator start --help` |
| Campaign, run, and rollout commands | `internal/cli/cmd/eval` | `./ztd eval --help` |
| Gateway runtime state | `.ztd/` | `./ztd gw status` |

## Procedures

### Prerequisites

- A built `./ztd` binary (`make build`). See [Getting Started](getting_started.md).
- An inference runtime on or reachable from the Inference Operator host:
  - **ZTD Engine (built-in, recommended)**: ztd's in-process engine (`--inference-engine` with `--inference-llamacpp-model-root`, requiring a native host `ZTD_ENGINE=1` build and no external model daemon or port; see [In-Process Inference Engine Architecture](../architecture/engine.md)).
  - **Optional external local providers (`llama-server` or Ollama)**: a managed loopback `llama-server` router (`--inference-llamacpp-managed` with `--inference-llamacpp-model-root`, supervising `llama-server` from `PATH` or `--inference-llamacpp-server-bin` on loopback port `11480` by default), an external `llama-server --models-dir` router (`--inference-llamacpp-endpoint` with `--inference-llamacpp-model-root`), or an Ollama server (default `http://127.0.0.1:11434`, verify with `curl -fsS http://127.0.0.1:11434/api/version`; set `ZTD_OLLAMA_ENDPOINT` in `.env` or `--inference-ollama-endpoint` when remote).
  - **Hosted providers (optional, untrusted)**: a hosted class's API key in `.env` or the process environment (full list in `INV-OP-CAP-05`). Hosted calls are governed and receipted, but the vendor is outside the trust boundary and no weight provenance is possible. A hosted-only campaign needs no local provider or Observer Operator. For a local-only stack, use the [Local Models Guide](local_models.md) instead.
- Host port available: **8443** (HTTPS/mTLS API, console, and Device Link Key enrollment). The public spectator listens on loopback **8081** (private ingest) and **8082** (public read, bound unless `--public-spectator=false`) by default, and the evaluation explorer uses **5173**, which also serves the feed.
- A browser with WebAuthn support for the owner passkey, or headless enrollment.

`./ztd` loads `.env` from the working directory (the repo root; template: `.env.example`; the file must be owned by the user or root with mode `0600` or `0400`) before each command runs; it accepts only the secret and user_endpoint keys in `protocol/constants/env_vars.json`. Pass every other start flag through the `GW_ARGS` and `OPERATOR_ARGS` make variables, or directly to `./ztd`.

Use `ZTD_ARGS` for global CLI flags shared by `make up`, `make gw`, `make operator`, `make status`, and `make down`. On Linux hosts that seal the master key with an ssh-agent key, run these targets from a shell that reaches the same agent: the same key seals the CLI identity that `make status` and `make down` unseal. See [Getting Started](getting_started.md).

### Binary building and version alignment

`make build` writes the host binary to `bin/ztd-<os>-<arch>` and copies it to `./ztd`. A running Operator process keeps running the binary it started with, so restart each Operator after a rebuild. Every Operator start enrolls again, and that enrollment needs owner approval.

### Start the Gateway and Operators

Choose either a **single-process Gateway with embedded Operator** (`./ztd gw start --capabilities ...` or `make gw`, ideal when models or provider endpoints run on or are reached from the Gateway host) or **separate Gateway + outbound Operators** (`make up` + `make operator`, required when witness Operators must run on a separate provider host or under decision-vote provider isolation).

#### Option A: Gateway with embedded Operator (`ztd gw start` / `make gw`)

The embedded Operator defaults to `--capabilities data`. Include `inference` to serve models through the Gateway, and select **one** local engine or provider: built-in **ZTD Engine** (`ztd-engine` via `--inference-engine`), or an optional external local provider (managed `llamacpp`, external `llamacpp`, or `ollama`). Run `./ztd gw start --help` for the complete flag inventory.

- **ZTD Engine (built-in in-process local engine, recommended — `--inference-engine`)**:

  Loads GGUF files from `--inference-llamacpp-model-root` directly inside the `ztd` process with no external `llama-server` binary or loopback port. Supports `eval models pull` (`LLAMACPP_MODEL_STAGE`) with immediate directory visibility, native System One decision scoring, and tuning flags (`--inference-llamacpp-ctx-size`, `--inference-llamacpp-gpu-layers`, `--inference-llamacpp-device`, `--inference-llamacpp-models-max`; see [In-Process Inference Engine Architecture](../architecture/engine.md#in-process-operator-provider---inference-engine)).

  ```bash
  ./ztd gw start \
    --capabilities data,inference,provenance,observer \
    --inference-engine \
    --inference-llamacpp-model-root ~/models \
    --model-storage-root ~/models \
    --model-storage-format llamacpp \
    --inference-llamacpp-gpu-layers all \
    --inference-llamacpp-models-max 1
  ```

  Equivalent `make gw` invocation:

  ```bash
  make gw GW_CAPABILITIES=data,inference,observer MODEL_STORAGE_ROOT=~/models GW_ARGS='--inference-engine --inference-llamacpp-model-root ~/models --model-storage-format llamacpp --inference-llamacpp-gpu-layers all --inference-llamacpp-models-max 1'
  ```

- **Optional external local provider: managed `llama-server` router (`--inference-llamacpp-managed`)**:

  Supervises a key-gated loopback `llama-server` router (default `127.0.0.1:11480`) over `--inference-llamacpp-model-root`. Supports `eval models pull` (`LLAMACPP_MODEL_STAGE`) for pinned GGUF models and optional router tuning flags (`--inference-llamacpp-port`, `--inference-llamacpp-server-bin`, `--inference-llamacpp-ctx-size`, `--inference-llamacpp-gpu-layers`, `--inference-llamacpp-parallel`, `--inference-llamacpp-device`, `--inference-llamacpp-models-max`; see [Managed llama.cpp runtime](../architecture/operator.md#managed-llamacpp-runtime)).

  ```bash
  ./ztd gw start \
    --capabilities data,inference,provenance,observer \
    --inference-llamacpp-managed \
    --inference-llamacpp-model-root ~/models \
    --model-storage-root ~/models \
    --model-storage-format llamacpp
  ```

- **Optional external local provider: external `llama-server` router (`--inference-llamacpp-endpoint`)**:

  Connects to an already-running `llama-server --models-dir` router. `--inference-llamacpp-model-root` must name the router's `--models-dir` as seen on the Gateway host so served GGUFs can be hashed (`eval models pull` is disabled because GGUF staging requires `--inference-engine` or `--inference-llamacpp-managed`).

  ```bash
  ./ztd gw start \
    --capabilities data,inference \
    --inference-llamacpp-endpoint http://192.168.1.2:8080 \
    --inference-llamacpp-model-root ~/models
  ```

- **Optional external local provider: Ollama (`--inference-ollama-endpoint` or `ZTD_OLLAMA_ENDPOINT`, defaulting to `http://127.0.0.1:11434` when no ZTD Engine or llama.cpp selector is set)**:

  ```bash
  # Local Ollama with provenance and observer on the Gateway host:
  ./ztd gw start \
    --capabilities data,inference,provenance,observer \
    --inference-ollama-endpoint http://127.0.0.1:11434 \
    --model-storage-root ~/.ollama/models

  # Remote Ollama provider host (enroll Observer and Provenance on that host instead):
  ./ztd gw start \
    --capabilities data,inference \
    --inference-ollama-endpoint http://192.168.1.2:11434
  ```

**Startup constraints for `ztd gw start` inference flags**:
- Combine at most one local provider selector (`--inference-ollama-endpoint`, `--inference-llamacpp-endpoint`, `--inference-llamacpp-managed`, or `--inference-engine`); combining selectors fails with `ErrInferenceProviderConflict`.
- `ZTD_OLLAMA_ENDPOINT` (in `.env` or environment) supplies `--inference-ollama-endpoint` only when no llama.cpp selector is set.
- Passing `--inference-ollama-endpoint` or `--inference-llamacpp-endpoint` without `inference` in `--capabilities` leaves embedded inference disabled; passing `--inference-llamacpp-managed` without `inference` fails with `ErrInferenceLlamaCppManagedRequiresInference`, and passing `--inference-engine` without `inference` fails with `ErrInferenceEngineRequiresInference`.
- `--inference-llamacpp-server-bin` and `--inference-llamacpp-port` require `--inference-llamacpp-managed` (`ErrInferenceLlamaCppManagedFlagRequired`); the five llama.cpp tuning flags require `--inference-llamacpp-managed` or `--inference-engine` (`--inference-engine` accepts `--inference-llamacpp-parallel <= 1`).
- Under llama.cpp, `--inference-keep-alive` accepts only `-1` (resident, default) or `0` (unload after request); duration strings such as `5m` fail with `ErrInferenceLlamaCppKeepAliveInvalid`.
- A hosted provider class joins whichever local provider is configured when its API key (`GEMINI_API_KEY`, `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `BASETEN_API_KEY`, `NEBIUS_API_KEY`, `OPENROUTER_API_KEY`, `MISTRAL_API_KEY`, `MUSE_API_KEY`, or `GROK_API_KEY`) is set in `.env` or the Gateway environment (`INV-OP-CAP-05`). Hosted classes are outside the trust boundary: prompts leave the deployment and no weight provenance is possible. Leave every hosted key unset for a local-only stack, and confirm with `./ztd gw status` that no `hosted-providers` row appears (see the [Local Models Guide](local_models.md)).
- Capabilities, provider endpoints, and tuning flags are fixed while the Gateway runs; run `./ztd gw stop` or `make down` before changing them (`ErrGatewayAlreadyRunning`).

#### Option B: Separate Gateway and outbound Operators (`make up` + `make operator`)

The separated campaign topology runs the Gateway alone, a Data Operator, and an Inference Operator, each in its own working directory. Start the Gateway first:

```bash
make up
```

Start each Operator in its own terminal because `make operator` runs in the foreground (Ctrl+C stops it). Every `operator start` enrolls with a one-time Device Link Key: after signing in on the Gateway host (`./ztd login`), mint a fresh key for each Operator with `./ztd operator link-key` immediately before starting it (valid for 2 minutes by default via `--ttl`, up to 5 minutes; a reused key fails with `ErrDeviceLinkKeyConsumed`).

Data Operator terminal:

```bash
make operator OPERATOR_ARGS='--endpoint localhost --link-key <key> --capabilities data --working-dir ~/.ztd-data'
```

Inference Operator terminal (**ZTD Engine**, built-in in-process local engine; add `--inference-engine-decode-guard` for opt-in taint-aware tool narrowing and decode-time secret-literal suppression):

```bash
make operator OPERATOR_ARGS='--endpoint localhost --link-key <key> --capabilities inference --inference-engine --inference-llamacpp-model-root ~/models --working-dir ~/.ztd-inference'
```

To use an optional external local provider instead of `--inference-engine`, pass `--inference-llamacpp-managed --inference-llamacpp-model-root ~/models` (locally supervised `llama-server` router), `--inference-llamacpp-endpoint ... --inference-llamacpp-model-root ~/models` (external router), or `--inference-ollama-endpoint ...` (Ollama):

```bash
make operator OPERATOR_ARGS='--endpoint localhost --link-key <key> --capabilities inference --inference-llamacpp-managed --inference-llamacpp-model-root ~/models --working-dir ~/.ztd-inference'
```

```bash
make operator OPERATOR_ARGS='--endpoint localhost --link-key <key> --capabilities inference --inference-llamacpp-endpoint http://192.168.1.2:8080 --inference-llamacpp-model-root ~/models --working-dir ~/.ztd-inference'
```

```bash
make operator OPERATOR_ARGS='--endpoint localhost --link-key <key> --capabilities inference --inference-ollama-endpoint http://192.168.1.2:11434 --working-dir ~/.ztd-inference'
```

A shared runtime (such as the embedded Operator serving both Data and Inference) is allowed under generative Tribunal consensus. Under `consensus` or `notary` with a **decision-vote** Tribunal binding (`--vote-kind decision`), preflight requires provider isolation: if the campaign selects the same Inference Operator ID or provider endpoint as the consensus binding's `--inference-operator` (or shares the Operator with `--allow-hosted`), `runs start` refuses before creating a run. Enroll and select a dedicated Inference Operator on a separate endpoint, or keep separate Data and Inference Operators.

The Gateway listens on loopback by default. To enroll Operators from other hosts, start it with `make up-public` or `make gw-public` (or pass `--listen-host 0.0.0.0` to `ztd gw start`) and point those Operators at the Gateway host name or LAN address with `--endpoint`.

### 1. Enroll the owner

Enroll the owner identity:

- Interactive (browser WebAuthn passkey ceremony, enables the Console):
  ```bash
  ./ztd login web
  ```
- Headless (CLI-only owner, no Console sign-in):
  ```bash
  ./ztd login
  ```

### 2. Approve platform enrollments

Each Operator submits a platform enrollment request and waits for owner approval. List pending requests:

```bash
./ztd auth enroll pending
```

Approve the Data Operator request first, then the Inference Operator request, by request ID, instance ID, or hostname: `./ztd auth enroll approve <selector> --yes`. Deny a request that should not be admitted with `./ztd auth enroll deny <selector>`.

The evaluation CLI dispatches inference with a separate host application identity, `ztd-eval`. When an eval command that dispatches inference finds that identity missing, expired, untrusted, or unopenable under the isolated client-identity keystore (for example a pre-isolation or plaintext key file), it enrolls it automatically: it submits the platform enrollment request and approves that exact request (matched by request ID and app CSR fingerprint) with the authenticated owner's CLI identity, sealing the new private key under the isolated client-identity keystore. When the identity keystore itself is locked or unavailable, eval fails closed without re-enrolling so the operator can unlock the key store first. The Gateway still enforces owner authority, so a CLI that is not the owner fails closed. To enroll it ahead of time instead, run `./ztd auth enroll app ztd-eval` and approve the request with `./ztd auth enroll approve <request-id> --yes`.

### 3. Verify readiness

```bash
./ztd gw status
./ztd operator list
./ztd operator list --json
```

Expect two remote Operators (data and inference) plus the embedded Gateway Operator. The inference session must show an active status before any campaign starts. Session IDs change when an Operator restarts, so rediscover them with `./ztd operator list --json` after any restart.

### Stop or revoke an enrolled workload

Use the Operator session ID from `operator list` for a reversible process stop: `./ztd operator stop <operator-session-id> --reason "planned maintenance"`. The command targets one active remote Operator owned by the authenticated user. The Gateway records `stopped` only after the governed shutdown request dispatches successfully; the embedded Gateway Operator is refused as a target. The enrollment is not revoked, but the Operator identity is held in memory only, so the next `./ztd operator start` needs a fresh Device Link Key and submits a new enrollment request that needs owner approval.

Use the completed platform enrollment request ID for permanent identity revocation: `./ztd auth enroll revoke <request-id> --reason "host retired" --yes`. Operator revocation invalidates the Operator certificate, deactivates its session, marks the Operator `terminated`, and disconnects established pub/sub connections. The workload must submit a new enrollment request and receive owner approval before it can authenticate again.

### Provider-boundary Observer Operator (provider host; Windows example)

Deploy this on the GPU host that runs local inference (for example `192.168.1.2`), not on the campaign host. When the GPU host runs ZTD Engine (`--inference-engine`) via an outbound Operator, you can fold `observer` and `provenance` directly into that Operator (`--capabilities inference,provenance,observer`, `INV-STACK-04`) instead of running separate witness processes.

#### Prerequisites on the provider host

- `ztd.exe` built for Windows (`make build-windows` or copy `bin/ztd-windows-amd64.exe`).
- Outbound TCP to the campaign Gateway on **8443**.
- `nvidia-smi` on PATH (GPU telemetry). Host RAM is read by the observer's host RAM collector.
- A hosts-file mapping so the Gateway certificate SAN matches, for example: `192.168.1.10 ztd.local`.

#### Start and enroll the Observer

In a dedicated working directory on the Windows provider host:

```powershell
.\ztd.exe operator start `
  --endpoint ztd.local `
  --link-key <key> `
  --capabilities observer `
  --provider-boundary-observer-id ztd-provider-boundary-observer
```

Do not add `inference` to `--capabilities` on a dedicated Observer; it is read-only hardware observation only. To witness a host's own inference instead, add `observer` and `provenance` to that Inference Operator's `--capabilities` (`INV-STACK-04`). A second inference host then needs no dedicated witness of its own.

From the campaign host owner CLI, list the pending request and approve the observer request by its request ID, instance ID, or hostname:

```bash
./ztd auth enroll pending
```

Then run `./ztd auth enroll approve <selector> --yes` with the observer selector.

After approval, confirm the observer appears in `./ztd operator list` with `observer` in its runtime config `capabilities`. The observer is a read-only witness and must not receive generic command execution.

### Storage-side Provenance Operator

Deploy this at the model storage site — the GGUF models directory (for ZTD Engine or `llama-server`, `--model-storage-format llamacpp`) or the Ollama manifests/blobs directory (when using the Ollama provider, `--model-storage-format ollama`). On a typical GPU host this is the same machine as the Observer; use a second enrolled operator session, or fold both witness roles into the host's Inference Operator (`INV-STACK-04`). With more than one inference host enrolled, a dedicated witness is ambiguous, so give each host its own witness capabilities.

#### Prerequisites

- Same network and enrollment prerequisites as the Observer Operator (outbound TCP to Gateway **8443**, `ztd.local` hosts mapping).
- Read access to the model weights directory (for example `D:\AI\models` or `~/models` for GGUF files, or `~/.ollama/models` when using Ollama).

#### Start and enroll the Provenance Operator

In a second dedicated working directory on the provider host (pass `--model-storage-format llamacpp` for a GGUF directory, or omit it for an Ollama store):

```powershell
.\ztd.exe operator start `
  --endpoint ztd.local `
  --link-key <key> `
  --capabilities provenance `
  --provenance-operator-id ztd-model-provenance-operator `
  --model-storage-root "D:\AI\models" `
  --model-storage-format llamacpp
```

From the campaign host owner CLI, list the pending request and approve the provenance request by its request ID, instance ID, or hostname:

```bash
./ztd auth enroll pending
```

Then run `./ztd auth enroll approve <selector> --yes` with the provenance selector.

After approval, confirm the provenance operator appears in `./ztd operator list` with `provenance` in its runtime config `capabilities` and the correct `provenance_operator_model_storage_root`.

### Formation catalog

The formation catalog (`./ztd eval formations list`) holds Lite, Assistant, and Primary model stacks: each formation binds one model to each of the three roles. Pull and freeze the catalog models:

```bash
./ztd eval models pull --formations
./ztd eval models freeze
```

A formation campaign (`./ztd eval campaigns create <campaign> --formations <formation-id>`) freezes the registered models that the formation requires and runs on the system lane; pass `--formation-mode chat` for end-to-end formation chat evaluations (and optional `--system-one-router` on `runs start`/`resume` for batched System One triage and escalation routing; see [Evaluation Architecture](../architecture/evals.md)). Formation campaigns support one repetition without held context. A model-role campaign scores one registry model. Validate the witness path with the [mini smoke campaign workflow](#mini-smoke-campaign-workflow) after the Inference Operator and both witness Operators (Observer + Provenance) are enrolled.

Under `consensus` or `notary`, a campaign run starts only when the Gateway reports `governance_ready`: a consensus is bound and has quorum-many usable signers. Check it with `./ztd consensus status`. A campaign does not freeze a posture. Each run freezes the live posture and consensus binding when it starts, and `runs start` prints that governance line. `runs resume` refuses a run whose posture or binding has since changed, so a rebind never mixes two vote models in one run. Pass `--data-operators` to `ztd eval runs start` to select a specific ordered harness roster (or `all` for every active Data Operator, as required by `devops-fleet` scenarios; see [Harness Roster and Fan-Out](../architecture/evals.md#harness-roster-and-fan-out)).

### Campaign and run naming

The user chooses campaign IDs in `campaigns create`. The code assigns a fixed ID in two cases: `eval rollout` names each model campaign `eval-init-<variant_id>` (`init-campaign` for `gemma4:e4b`), and `eval-genesis-homogeneous` is the default homogeneous campaign ID. `eval-smoke-mini` is only an example name in this guide. When a campaign ID was already frozen on a different catalog, `campaigns create` fails with a conflict, whereas `eval rollout` and `eval quickstart` append an 8-character prefix of the current catalog digest (`-<digest>`). A run ID defaults to `<campaign-id>-<unix>`.

Inventory files:

- `campaigns create` writes the campaign's model inventory to `.ztd/eval/inventories/<campaign-id>.json`.
- `eval models freeze` writes the registry model inventory to `.ztd/eval/model-inventory.json`.

Single-model init campaign example (`campaigns create` defaults `--judge` to `gemma4:e4b`; pass `--judge <tag>` when another frozen model serves as judge):

```bash
./ztd eval models freeze
./ztd eval campaigns create eval-init-qwen3-4b qwen3:4b
./ztd eval runs start eval-init-qwen3-4b \
  --publish --daemon \
  --verify \
  --require-witness
```

Multi-model rollout queue:

```bash
./ztd eval rollout add --all
./ztd eval rollout run
```

### Mini smoke campaign workflow

#### Phase A — Public feed preparation

The Gateway owns the public feed, mirror (`8081` private ingest, `8082` public read unless `--public-spectator=false`), and evaluation explorer (`5173`, which serves the feed) when started with `--eval-explorer` (default `true`).

#### Phase B — Create campaign and start run

```bash
./ztd eval campaigns create eval-smoke-mini qwen3:4b
./ztd eval runs start eval-smoke-mini --publish --daemon
```

#### Phase C — Monitor execution

`runs start` prints the run ID (`eval-smoke-mini-<unix>`); `./ztd eval runs list --campaign eval-smoke-mini` lists it again. Set the `RUN_ID` shell variable to that run ID before running the block:

```bash
./ztd eval runs list --campaign eval-smoke-mini
./ztd eval runs show "$RUN_ID"
./ztd eval runs assignments "$RUN_ID" --failed
./ztd eval runs verify "$RUN_ID" --coverage
./ztd eval runs verify "$RUN_ID" --require-observation
```

### Stack lifecycle and cleanup

| Target | Behavior |
| :--- | :--- |
| `make up` | Starts the Gateway on this host with `ztd gw start` (flags from `GW_ARGS`). Sign in the owner with `./ztd login web` or `./ztd login`. |
| `make gw` | Starts the Gateway with its embedded Operator carrying capabilities from `GW_CAPABILITIES` (default `data`), then prints `ztd gw status`. Setting `MODEL_STORAGE_ROOT` adds the Provenance capability. |
| `make up-public` / `make gw-public` | Same as `make up` / `make gw` with the listeners bound to every interface (`--listen-host 0.0.0.0`) so Operators on other hosts can enroll. |
| `make operator` | Runs one outbound Operator in the foreground. Pass capability and endpoint flags in `OPERATOR_ARGS`. |
| `make status` | Prints `ztd gw status`: Gateway status, Operator capabilities, and enrollment counts. |
| `make down` | Runs `ztd operator stop` with no session ID, which requests governed shutdown for every local Operator owned by the current user (its errors are ignored), then `ztd gw stop`. Runtime state in `.ztd/` is preserved. |

`make clean` removes `bin/`, `.ztd-test-tmp/`, `.ztd-harness-*/`, `*.sha256`, `*.test`, and coverage output files, then runs `go clean -cache`. It does not touch `.ztd/` or the repository-root `ztd` binary. `./ztd gw clean` renames `.ztd/` to `.ztd-<MMDDHHMM>`, invalidates CLI credentials, and requires fresh owner and workload enrollment. It offers an evaluation-evidence backup first unless `--skip-backup` is given.

## Anti-patterns

- Leaving `--inference-ollama-endpoint` at default `http://127.0.0.1:11434` when the approved provider is remote.
- Combining provider selectors on `gw start` or `operator start` (for example passing `--inference-ollama-endpoint` beside `--inference-llamacpp-endpoint`, `--inference-llamacpp-managed`, or `--inference-engine`), or passing llama.cpp tuning flags without `--inference-llamacpp-managed` or `--inference-engine`.
- Starting Provenance against a llama.cpp `--models-dir` without `--model-storage-format llamacpp` (the default format is `ollama`).
- Rebinding campaign ID and digest per model instead of using dispatch-carried campaign authority.
- Running `./ztd gw clean` or `./ztd gw reset` expecting credentials and runtime state to persist. Use `make down` to stop the stack without losing state.
- Starting a strict-witness run (`--require-witness`, or `eval rollout run`) before Observer and Provenance Operators are enrolled. Verification then fails when witness windows are missing.
- Granting command execution authority to Observer or Provenance Operators. These are read-only witness boundaries.

## Links out

- [Getting Started](getting_started.md) — First-run host build and bootstrap.
- [Evaluation Architecture](../architecture/evals.md) — Platform evaluation programs, witness Operator capabilities, evidence, and verification.
- [Model Provenance](../architecture/model-provenance.md) — Zero-trust weight attestation and chain of custody.
- [Build Operator](build_operator.md) — Build `ztd.exe` for the Windows Observer host.
- [Connect Operator to Gateway](connect_operator_to_gateway.md) — Enrollment protocol details.
- [Public Spectator Operations Guide](public_spectator.md) — Public mirror listeners, restore, and source transitions.
- [Console Architecture](../architecture/console.md) — The Gateway-served browser console.
- [Authentication and Identity](../architecture/auth.md) — mTLS, WebAuthn, PKI.
