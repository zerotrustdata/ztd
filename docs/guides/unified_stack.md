---
doc_id: unified_stack
title: Unified Stack Guide
audience: platform operators and evaluators
status: current
version: v1.11.0
last_updated: 2026-11-22
owners:
  - Makefile
  - docs/guides/
related:
  - docs/guides/getting_started.md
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

Describes how to run the ztd platform on one host as processes of the `ztd` binary: the Gateway, a Data Operator, an Inference Operator, and witness Operators (Observer and Provenance) that enroll from the provider host. The Gateway serves the browser console. Also documents the evaluation campaign topology used for governed model scoring and the remote Ollama provider boundary.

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
| INV-STACK-04 | Observer and Provenance Operators enroll as separate sessions on the provider host and MUST NOT share the same session. Each witness role resolves to exactly one active Operator; re-enrolling the same identity supersedes the previous lease. |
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
- An approved inference backend reachable from the Inference Operator host: Ollama (default `http://127.0.0.1:11434`, for example `curl -fsS http://192.168.1.2:11434/api/version`; set `ZTD_OLLAMA_ENDPOINT` in `.env` or `--inference-ollama-endpoint` when remote), llama.cpp (`--inference-llamacpp-endpoint` and `--inference-llamacpp-model-root`), or hosted provider API keys (`GEMINI_API_KEY`, `ANTHROPIC_API_KEY`, or `OPENAI_API_KEY` in `.env` or process environment). A hosted-only campaign does not need a local provider or an Observer Operator.
- Host ports available: **8080** (HTTP discovery) and **8443** (HTTPS/mTLS API and console). The public spectator listens on loopback **8081** (private ingest) and **8082** (public read, bound unless `--public-spectator=false`) by default, and the evaluation explorer uses **5173**, which also serves the feed.
- A browser with WebAuthn support for the owner passkey, or headless enrollment.

`./ztd` loads `.env` from the working directory (the repo root; template: `.env.example`; the file must be owned by the user or root with mode `0600` or `0400`) before each command runs; it accepts only the secret and user_endpoint keys in `protocol/constants/env_vars.json`. Pass every other start flag through the `GW_ARGS` and `OPERATOR_ARGS` make variables, or directly to `./ztd`.

Use `ZTD_ARGS` for global CLI flags shared by `make up`, `make gw`, `make operator`, `make status`, and `make down`. On Linux hosts that seal the master key with an ssh-agent key, run these targets from a shell that reaches the same agent: the same key seals the CLI identity that `make status` and `make down` unseal. See [Getting Started](getting_started.md).

### Binary building and version alignment

`make build` writes the host binary to `bin/ztd-<os>-<arch>` and copies it to `./ztd`. A running Operator process keeps running the binary it started with, so restart each Operator after a rebuild. Every Operator start enrolls again, and that enrollment needs owner approval.

### Start the Gateway and Operators

The campaign topology uses separate Operator sessions: a Data Operator and an Inference Operator, each in its own working directory, plus the Gateway. Start the Gateway first:

```bash
make up
```

Start each Operator in its own terminal because `make operator` runs in the foreground (Ctrl+C stops it). Data Operator terminal:

```bash
make operator OPERATOR_ARGS='--endpoint localhost --capabilities data --working-dir ~/.ztd-data'
```

Inference Operator terminal:

```bash
make operator OPERATOR_ARGS='--endpoint localhost --capabilities inference --inference-ollama-endpoint http://192.168.1.2:11434 --working-dir ~/.ztd-inference'
```

To serve llama.cpp instead of Ollama, pass the llama.cpp endpoint and model root in place of the Ollama endpoint. The llama.cpp provider requires `--inference-llamacpp-model-root`, and `eval models pull` requires an Inference Operator that serves Ollama:

```bash
make operator OPERATOR_ARGS='--endpoint localhost --capabilities inference --inference-llamacpp-endpoint http://192.168.1.2:8080 --inference-llamacpp-model-root ~/models --working-dir ~/.ztd-inference'
```

For a single process that carries every capability, start the Gateway with its embedded Operator instead. The embedded Operator defaults to Data only. `make gw` enables `GW_CAPABILITIES` (default `data`); set it to include `inference`. Setting `MODEL_STORAGE_ROOT` adds Provenance over that model store:

```bash
make gw GW_CAPABILITIES=data,inference MODEL_STORAGE_ROOT=~/.ollama/models GW_ARGS='--inference-ollama-endpoint http://192.168.1.2:11434'
```

For the llama.cpp provider on the embedded Operator, set the llama.cpp flags and the llama.cpp store layout:

```bash
make gw GW_CAPABILITIES=data,inference MODEL_STORAGE_ROOT=~/models GW_ARGS='--inference-llamacpp-endpoint http://192.168.1.2:8080 --inference-llamacpp-model-root ~/models --model-storage-format llamacpp'
```

Capabilities are fixed when the Gateway starts. Run `make down` first to change them.

A shared runtime (such as the embedded Operator serving both Data and Inference) is allowed under generative Tribunal consensus. Under `consensus` or `notary` with a **decision-vote** Tribunal binding (`--vote-kind decision`), preflight requires provider isolation: if the campaign selects the same Inference Operator ID or provider endpoint as the consensus binding's `--inference-operator` (or shares the Operator with `--allow-hosted`), `runs start` refuses before creating a run. Enroll and select a dedicated Inference Operator on a separate endpoint, or keep separate Data and Inference Operators.

The Gateway listens on loopback by default. To enroll Operators from other hosts, start it with `make up-public` or `make gw-public` and point those Operators at the Gateway host name or LAN address with `--endpoint`.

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

The evaluation CLI dispatches inference with a separate host application identity, `ztd-eval`. When an eval command that dispatches inference finds that identity missing, expired, or untrusted, it enrolls it: it submits the platform enrollment request and approves that exact request (matched by request ID and app CSR fingerprint) with the authenticated owner's CLI identity. The Gateway still enforces owner authority, so a CLI that is not the owner fails closed. To enroll it ahead of time instead, run `./ztd auth enroll app ztd-eval` and approve the request with `./ztd auth enroll approve <request-id> --yes`.

### 3. Verify readiness

```bash
./ztd gw status
./ztd operator list
./ztd operator list --json
```

Expect two remote Operators (data and inference) plus the embedded Gateway Operator. The inference session must show an active status before any campaign starts. Session IDs change when an Operator restarts, so rediscover them with `./ztd operator list --json` after any restart.

### Stop or revoke an enrolled workload

Use the Operator session ID from `operator list` for a reversible process stop: `./ztd operator stop <operator-session-id> --reason "planned maintenance"`. The command targets one active remote Operator owned by the authenticated user. The Gateway records `stopped` only after the governed shutdown request dispatches successfully; the embedded Gateway Operator is refused as a target. The enrollment is not revoked, but the Operator identity is held in memory only, so the next `./ztd operator start` submits a new enrollment request that needs owner approval.

Use the completed platform enrollment request ID for permanent identity revocation: `./ztd auth enroll revoke <request-id> --reason "host retired" --yes`. Operator revocation invalidates the Operator and companion CLI certificates, deactivates their sessions, marks the Operator `terminated`, and disconnects established pub/sub connections. The workload must submit a new enrollment request and receive owner approval before it can authenticate again.

### Provider-boundary Observer Operator (provider host; Windows example)

Deploy this on the machine that runs Ollama (e.g. `192.168.1.2`), not on the campaign host.

#### Prerequisites on the provider host

- `ztd.exe` built for Windows (`make build-windows` or copy `bin/ztd-windows-amd64.exe`).
- Outbound TCP to the campaign Gateway on **8080** and **8443**.
- `nvidia-smi` on PATH (GPU telemetry). Host RAM is read by the observer's host RAM collector.
- A hosts-file mapping so the Gateway certificate SAN matches, for example: `192.168.1.10 ztd.local`.

#### Start and enroll the Observer

In a dedicated working directory on the Windows provider host:

```powershell
.\ztd.exe operator start `
  --endpoint ztd.local `
  --capabilities observer `
  --provider-boundary-observer-id ztd-provider-boundary-observer
```

Do not add `inference` to `--capabilities`; this Operator is read-only hardware observation only.

From the campaign host owner CLI, list the pending request and approve the observer request by its request ID, instance ID, or hostname:

```bash
./ztd auth enroll pending
```

Then run `./ztd auth enroll approve <selector> --yes` with the observer selector.

After approval, confirm the observer appears in `./ztd operator list` with `observer` in its runtime config `capabilities`. The observer is a read-only witness and must not receive generic command execution.

### Storage-side Provenance Operator

Deploy this at the model storage site — the directory that holds Ollama manifests and blobs. On a typical Ollama host this is the same machine as the Observer; use a second enrolled operator session.

#### Prerequisites

- Same network and enrollment prerequisites as the Observer Operator (outbound TCP to Gateway **8080**/**8443**, `ztd.local` hosts mapping).
- Read access to the Ollama models directory (e.g. `C:\Users\<you>\.ollama\models` on Windows or `~/.ollama/models` on Linux).

#### Start and enroll the Provenance Operator

In a second dedicated working directory on the provider host:

```powershell
.\ztd.exe operator start `
  --endpoint ztd.local `
  --capabilities provenance `
  --provenance-operator-id ztd-model-provenance-operator `
  --model-storage-root "$env:USERPROFILE\.ollama\models"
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

A formation campaign (`./ztd eval campaigns create <campaign> --formations <formation-id>`) freezes the registered models that the formation requires and runs on the system lane. Formation campaigns support one repetition without held context. A model-role campaign scores one registry model. Validate the witness path with the [mini smoke campaign workflow](#mini-smoke-campaign-workflow) after the Inference Operator and both witness Operators (Observer + Provenance) are enrolled.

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
