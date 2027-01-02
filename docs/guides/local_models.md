---
doc_id: local_models
title: Local Models Guide
audience: new users running ztd with local open-weights models
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - docs/guides/local_models.md
  - internal/constants/inference.go
  - internal/services/inference/model_manifest.json
  - internal/cli/cmd/models/
  - internal/cli/cmd/up/
related:
  - docs/guides/getting_started.md
  - docs/guides/unified_stack.md
  - docs/guides/air_gap.md
  - docs/architecture/models.md
  - docs/architecture/operator.md
  - docs/architecture/engine.md
  - docs/architecture/model-provenance.md
  - docs/architecture/evals.md
when_to_read: Running ztd with built-in ZTD Engine or optional external local providers (llama-server, Ollama), verifying that no inference leaves your hosts, or deciding whether to add a hosted provider.
do_not_use_for:
  - CLI flag inventory (use ./ztd <command> --help)
  - Multi-host stacks and witness Operators on other hosts (docs/guides/unified_stack.md)
  - Hosted provider client internals (docs/architecture/operator.md)
---

# Local Models Guide

## Purpose

This is the primary way to run ztd: a Gateway, an Operator, and local open-weights models whose files you hold on hardware you control. Every governed inference runs on your hosts, every receipt is signed and stored on your hosts, and every model the platform scores is identified by the SHA-256 of weights on your disk.

**ZTD Engine** (`--inference-engine`, provider class `ztd-engine`) is ztd's built-in local inference engine. Native host builds compile `llama.cpp` directly into the single `ztd` binary — no external model daemon, no loopback socket, pinned Hugging Face GGUF staging verified against SHA-256, jump-forward tool-call decoding, unified KV slots, signed prefix-tree prompt caching, native in-process System One decision scoring, and opt-in decode-time guards (`--inference-engine-decode-guard`). For standalone OpenAI-compatible GGUF serving with grammar-enforced tool policy and signed `tool-policy-v1` decision logs, see [In-Process Inference Engine Architecture](../architecture/engine.md) (`./ztd engine --help`).

External local providers — a supervised or external `llama-server` router (`llamacpp`) and Ollama (`ollama`) — are also supported as optional local providers if you already run them.

Hosted providers (Gemini, Anthropic, OpenAI, and others) are a separate, optional path with a weaker trust model. They are covered in [Hosted providers are a separate trust boundary](#hosted-providers-are-a-separate-trust-boundary) at the end of this guide. Nothing in the local path below needs an API key or an internet connection after the binary and model files are on disk.

## Quick index

- [Local and hosted at a glance](#local-and-hosted-at-a-glance)
- [Prerequisites](#prerequisites)
- [Zero-config local stack and pinned model store (`ztd up` and `ztd models`)](#zero-config-local-stack-and-pinned-model-store-ztd-up-and-ztd-models)
- [Path A: ZTD Engine (built-in, recommended)](#path-a-ztd-engine-built-in-recommended)
- [Optional external local providers (llama-server and Ollama)](#optional-external-local-providers-llama-server-and-ollama)
- [Run your first governed evaluation](#run-your-first-governed-evaluation)
- [Verify the deployment is local-only](#verify-the-deployment-is-local-only)
- [Use a local model for L2 consensus](#use-a-local-model-for-l2-consensus)
- [Coding agents and local models](#coding-agents-and-local-models)
- [Move inference to its own host](#move-inference-to-its-own-host)
- [Hosted providers are a separate trust boundary](#hosted-providers-are-a-separate-trust-boundary)
- [Links out](#links-out)

## Local and hosted at a glance

ztd has two kinds of inference provider class (`internal/constants/inference.go`):

| | Local (`ztd-engine`, `llamacpp`, `ollama`) | Hosted (`gemini`, `anthropic`, `openai`, `baseten`, `nebius`, `openrouter`, `mistral`, `meta`, `xai`) |
| :--- | :--- | :--- |
| Where the weights are | On a disk you control | With the vendor |
| Where prompts and context go | In-process (`ztd-engine`) or your local provider on your host or LAN | The vendor's API, over the internet |
| Model provenance | SHA-256 of the weight files, hashed by your Provenance Operator before and after each scored call | None possible. Only the identity the vendor reports, which the vendor controls |
| Who can change the model | You, by changing files | The vendor, at any time, without notice |
| Credentials | None | A vendor API key held by the Inference Operator |
| Works offline or air-gapped | Yes | No |
| Enabled | When you start an Inference Operator with ZTD Engine (`--inference-engine`) or an optional local provider | Only when a vendor API key is present in the Inference Operator's environment or `.env` at startup |

In both cases, the governed call itself goes through the L1–L5 pipeline and gets signed receipts. The difference is what those receipts can prove. A local receipt binds the output to weights you hashed. A hosted receipt binds the output only to what the vendor returned.

## Prerequisites

- The `ztd` binary, from the [Quick Start](getting_started.md#quick-start) script or a source build. Run every command below from the directory that holds it.
- **For ZTD Engine (recommended):** a native host `ztd` build (`ZTD_ENGINE=1`, default) — no separate model server binary is required. See [Single-Binary Build and Linkage](../architecture/engine.md#single-binary-build-and-linkage) for CUDA, Vulkan, and Metal GPU builds.
- **For optional external local providers:** either a `llama-server` build with router mode (`--models-dir`) on `PATH` / `--inference-llamacpp-server-bin` for `llamacpp`, or a running Ollama server (default `http://127.0.0.1:11434`) for `ollama`.
- Disk space for the models you plan to stage. The small models in the examples are under 1 GB each.
- No `GEMINI_API_KEY`, `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `BASETEN_API_KEY`, `NEBIUS_API_KEY`, `OPENROUTER_API_KEY`, `MISTRAL_API_KEY`, `MUSE_API_KEY`, or `GROK_API_KEY` in your shell or in `.env`. Any one of them enables that hosted class on the Inference Operator that starts with it. See [Verify the deployment is local-only](#verify-the-deployment-is-local-only).

## Zero-config local stack and pinned model store (`ztd up` and `ztd models`)

Native `ztd` binaries embed a SHA-256-pinned model manifest (`internal/services/inference/model_manifest.json`) mirroring verified Apache 2.0 GGUF artifacts from `huggingface.co/zerotrustdata/` (`ztd-arbiter-e2b-v4`, `gemma4-e4b-zero-trust-sage-v1`, `functiongemma-270m-zero-trust-dash-v3`, `ztd-dash-k2-4b-v1`, and `ztd-dash-granite42-3b-v1`) across four zero-swap hardware co-residency profiles: `local-pro` (24 GB+ VRAM), `local-16g` (16 GB VRAM), `local-8g` (8–12 GB VRAM), and `local-edge` (CPU-only, 8 GB+ host RAM). See [Compiled-In Sovereign Bundle Manifest and Hardware Profiles](../architecture/models.md#compiled-in-sovereign-bundle-manifest-and-hardware-profiles) for pinned artifact digests and VRAM budgets.

Manage the local `.ztd/models/` store directly with `ztd models` (`catalog`, `status`, `pull`, `verify`, `import`, `prune`; run `./ztd models --help` for authoritative options):

```bash
./ztd models catalog      # print compiled-in pinned GGUF artifacts and hardware profiles
./ztd models status       # detect GPU VRAM / host RAM profile and inspect .ztd/models/
./ztd models pull         # download, resume, and SHA-256-verify required profile models
./ztd models verify       # run full streaming SHA-256 and GGUF metadata verification
./ztd models prune        # remove superseded or untracked files from .ztd/models/
```

Start the co-resident local Gateway, isolated outbound local Operators (`local-data`, `local-engine`, and dedicated `local-tribunal` on `local-pro` / `local-16g`), frozen model provenance, and 5-seat ML-DSA-65 consensus in one command with `ztd up` (pass `--policy-guard-profile strict|devops` or `--policy-bundle <path>` to enable Phase 2 `DataFlowPolicyGuard` on the Gateway; run `./ztd up --help` for full options):

```bash
# Default hybrid mode (local Dash / functiongemma-270m-zero-trust-dash-v3 + ztd-arbiter-e2b-v4 Router and 5-seat Tribunal from huggingface.co/zerotrustdata/)
./ztd up --mode hybrid

# 100% sovereign mode (adds local Sage gemma4-e4b-zero-trust-sage-v1 on local-pro / local-16g with zero external inference)
./ztd up --mode sovereign

# Graceful shutdown (preserves .ztd/ state and .ztd/models/)
./ztd down
```

For air-gapped hosts, import verified weights offline with `./ztd models import --bundle <path>` or launch directly with `./ztd up --offline --bundle <path>` (see [Air-Gapped Deployment](air_gap.md#build-and-import-a-sovereign-offline-bundle)).

## Path A: ZTD Engine (built-in, recommended)

`--inference-engine` runs **ZTD Engine** (`ztd-engine`) directly inside the `ztd` process — with no external `llama-server` binary or loopback port. It loads GGUF files from one model directory, provides jump-forward tool-call decoding, unified KV slots, a signed prefix-tree prompt cache under `.ztd/engine-prompt-cache`, native in-process System One decision scoring, and opt-in decode-time guards (`--inference-engine-decode-guard` on outbound Operators).

### 1. Pick a model directory

Choose one directory for GGUF files, for example `~/models`. ztd stages models into it, ZTD Engine serves directly from it, and the Provenance capability hashes the files in it. Pass the same path as both `--inference-llamacpp-model-root` and `--model-storage-root`.

### 2. Start the Gateway with ZTD Engine and provenance

```bash
./ztd gw start --capabilities data,inference,provenance,observer --inference-engine --inference-llamacpp-model-root ~/models --model-storage-root ~/models --model-storage-format llamacpp
```

This one process runs the Gateway and an embedded Operator with four capabilities:

- `data`: governed commands and file edits on this host.
- `inference`: governed model calls inside in-process ZTD Engine.
- `provenance`: hashes GGUF files in `~/models` around each scored call.
- `observer`: records what crossed the provider boundary.

Tuning flags (context size, GPU layers, devices, models kept loaded) are covered in [In-Process Inference Engine Architecture](../architecture/engine.md) and [Unified Stack Guide](unified_stack.md#start-the-gateway-and-operators). Run `./ztd gw start --help` for the full flag set. Capabilities are fixed at startup; run `./ztd gw stop` before starting with different flags.

### 3. Sign in

```bash
./ztd login
```

This creates a headless CLI identity for the Gateway owner. `./ztd login web` adds a browser passkey for the console at `https://localhost:8443/console/`.

### 4. Stage a pinned model

```bash
./ztd eval models pull qwen3.5:0.8b --provider ztd-engine
```

Under ZTD Engine (and managed `llama-server`), `eval models pull` reads `eval/model-pull-catalog.json`, downloads only catalog entries that carry a pinned Hugging Face revision and file SHA-256, verifies each file against its pin, and stages it into the model root under its GGUF model ID. This entry is staged as `Qwen3.5-0.8B-Q4_K_M`. Entries without a pin are skipped with the reason `no pinned GGUF for llama.cpp staging`. Use `--dry-run` to see the plan, or `--max-params 4b` or `--family` to select several models. The download is itself a governed action (`LLAMACPP_MODEL_STAGE`) with a signed receipt.

You can also copy GGUF files you already trust into `~/models` yourself; ZTD Engine serves each file by its name without the `.gguf` suffix.

### 5. Freeze the model registry

```bash
./ztd eval models freeze --provider ztd-engine
```

The freeze asks the Inference Operator what it serves and binds each model to the SHA-256 digest of its weight files. Campaigns, the quickstart, and L2 consensus all refer to models in this registry, so a model whose files change after the freeze no longer matches.

Continue with [Run your first governed evaluation](#run-your-first-governed-evaluation), using `--model Qwen3.5-0.8B-Q4_K_M`.

## Optional external local providers (`llama-server` and Ollama)

If you already operate an external local inference server, an Inference Operator can connect to one local provider instead of `--inference-engine`. One Inference Operator serves exactly one local provider; combining provider selectors fails at startup (`ErrInferenceProviderConflict`).

### Managed or external `llama-server` (`llamacpp`)

To supervise a key-gated loopback `llama-server` router (default port `11480`) over the same GGUF model directory:

```bash
./ztd gw start --capabilities data,inference,provenance,observer --inference-llamacpp-managed --inference-llamacpp-model-root ~/models --model-storage-root ~/models --model-storage-format llamacpp
./ztd login
./ztd eval models pull qwen3.5:0.8b --provider llamacpp
./ztd eval models freeze --provider llamacpp
```

To target an already-running `llama-server --models-dir` router instead, pass `--inference-llamacpp-endpoint <url>` beside `--inference-llamacpp-model-root ~/models`.

### Ollama (`ollama`)

If you already run Ollama as a local provider, point the embedded Inference Operator at it and give the Provenance capability Ollama's model store:

```bash
./ztd gw start --capabilities data,inference,provenance,observer --inference-ollama-endpoint http://127.0.0.1:11434 --model-storage-root ~/.ollama/models
```

When no `--inference-engine` or llama.cpp flag is passed, `--inference-ollama-endpoint` defaults to `ZTD_OLLAMA_ENDPOINT` from `.env`, else `http://127.0.0.1:11434`, and `--model-storage-format` defaults to `ollama`. On Linux, an Ollama system service usually keeps its store under `/usr/share/ollama/.ollama/models`; pass the directory your Ollama actually uses.

Then sign in, pull, and freeze:

```bash
./ztd login
./ztd eval models pull granite4:1b-h --provider ollama
./ztd eval models freeze --provider ollama
```

Under Ollama, `eval models pull` is a governed `OLLAMA_MODEL_PULL` from the Ollama library or Hugging Face, followed by the catalog alias. Unlike ZTD Engine and managed `llama-server`, Ollama pulls are not checked against a catalog-pinned SHA-256, so the manifest digest recorded by the freeze is your first fixed reference for the model.

## Run your first governed evaluation

```bash
./ztd eval quickstart --model Qwen3.5-0.8B-Q4_K_M --require-witness
```

If you are using the Ollama provider, pass a frozen tag from your registry (or omit `--model` to use the default `granite4:1b-h`).

The quickstart freezes a one-scenario campaign, dispatches the model through the Inference Operator with signed receipts, grades the answer deterministically, and verifies the run offline. `--require-witness` makes the run fail unless the Provenance and Observer evidence is present, which proves that the scored output came from the weights hashed on your disk. Nothing is published unless you pass `--publish`.

After that, try a governed command on this host and read its local evidence:

```bash
./ztd operator run --all-active --cmd 'echo hello from ztd'
./ztd gw status
./ztd tui
```

Full campaigns, formations, and suites are in [Evaluation Programs](../architecture/evals.md).

## Verify the deployment is local-only

Check these on every Inference Operator:

1. `./ztd gw status` shows no `hosted-providers` row. That row appears under an Inference Operator only when it serves one or more hosted classes.
2. The inference flag rows name a loopback or LAN endpoint (or the managed router), never a vendor host.
3. `./ztd eval models freeze --provider ztd-engine` (or `--provider llamacpp` / `--provider ollama`) lists only local models, and `./ztd eval models list` holds no hosted entries.
4. The environment and `.env` of each Inference Operator hold none of the hosted API keys listed in [Prerequisites](#prerequisites). For the embedded Operator, that is the Gateway's environment, read on each `./ztd gw start`.

When these hold, a request that names a hosted class fails closed: the Gateway finds no Inference Operator serving it (`ErrInferenceOperatorNotFound`), and an Operator handed a class it does not serve refuses it (`ErrInferenceHostedNotAllowed`).

For a host with no internet access at all, use the [Air-Gapped Deployment](air_gap.md#stage-local-models-for-the-air-gap) guide: stage GGUF files on a connected machine, carry them across with their SHA-256 digests, and copy them into the model directory.

## Use a local model for L2 consensus

Under the `consensus` and `notary` postures, L2 needs a bound consensus. The built-in Tribunal can vote with a local model from your frozen registry (including native in-process System One decision models in ZTD Engine):

```bash
./ztd gw start --posture consensus --capabilities data,inference,provenance,observer --inference-engine --inference-llamacpp-model-root ~/models --model-storage-root ~/models --model-storage-format llamacpp
./ztd consensus enroll tribunal --model Qwen3.5-0.8B-Q4_K_M
```

Posture is fixed at startup, so stop a running Gateway first. Hosted decision voting stays off unless you pass `--allow-hosted` to `consensus enroll tribunal`; an Operator refuses hosted decision requests unless it starts with `--allow-hosted-decision`. See [Consensus](../architecture/consensus.md).

## Coding agents and local models

`./ztd mcp agent run <agent>` puts an agent's tool calls behind the governance pipeline. It does not route the agent's own model calls through ztd. The agent's harness sends prompts and context to whatever model provider it is configured for, outside the ztd boundary.

For a fully local agent, point the agent at standalone `ztd engine serve` (loopback OpenAI-compatible `/v1/chat/completions` with grammar-enforced tool policy and signed `tool-policy-v1` decision logs; see [Serve a Local GGUF Model](../architecture/engine.md#serve-a-local-gguf-model)), or at an external local provider such as Ollama. For example, Goose against a local provider with no vendor account:

```bash
./ztd mcp agent run goose -- --provider ollama --model qwen2.5:0.5b -t "Call run_shell_command: command echo, args [\"hello\"]"
```

In this mode, Goose's tool calls traverse Gateway L1–L5 governance and are receipted; its model calls stay on your host (governed at the decode/tool-emission boundary when served by `ztd engine serve`, or direct when calling an external local provider). The managed `llama-server` router is key-gated and reserved for the Inference Operator, so agents cannot use it.

`claude`, `codex`, and `gemini` send their model traffic to Anthropic, OpenAI, and Google respectively. Running them under ztd governs what they execute, not what they send to their vendor.

## Move inference to its own host

To run inference on a GPU host separate from the Gateway, start the Gateway with a reachable listener (`make gw-public` or `make up-public`), mint a one-time Device Link Key on the Gateway host (`./ztd operator link-key`), and start an outbound Inference Operator on the GPU host with `--inference-engine` and `--link-key` (native host GPU build; see [Build and Start a Governed Operator with the Native Engine](../architecture/engine.md#build-and-start-a-governed-operator-with-the-native-engine)):

```bash
GATEWAY_HOST=gateway.example.com
LINK_KEY=ztd_dlk_...
./ztd operator start -e "$GATEWAY_HOST" --link-key "$LINK_KEY" --capabilities inference,provenance,observer --inference-engine --inference-llamacpp-model-root ~/models --model-storage-root ~/models --model-storage-format llamacpp
```

If that GPU host runs an external local provider instead, swap `--inference-engine` for `--inference-llamacpp-managed` (or `--inference-llamacpp-endpoint` / `--inference-ollama-endpoint`). Approve its enrollment on the Gateway host with `./ztd auth enroll approve`. The Operator connects outbound only; ZTD Engine opens no listener at all, and a managed router stays on the GPU host's loopback. The same local-only checks apply to that Operator's environment. Witness topologies with separate Observer and Provenance Operators are in [Unified Stack Guide](unified_stack.md).

## Hosted providers are a separate trust boundary

Hosted classes exist for comparison and for users who accept a vendor in their trust boundary. They are never required, and the local path above never uses them.

When an Inference Operator starts with a hosted API key, it adds that vendor's client beside its local provider (`INV-OP-CAP-05` in [Operator Architecture](../architecture/operator.md#capabilities-model-and-enforcement-boundaries)). A hosted call is still admitted, signed, and receipted by your Operator, but treat the vendor as untrusted:

- **Your data leaves your hosts.** Prompts, conversation context, and tool results are sent to the vendor's API. UEI scrubbing replaces recognized sensitive values with placeholders before the request leaves the Operator; everything else is sent as written. The vendor's retention and use of that data is governed by your agreement with the vendor, not by ztd.
- **Model provenance is impossible.** The weights never reach a host ztd can read, so no Provenance Operator hashes them. The evidence records only the model identity the vendor reports, and the vendor can change the model behind a name without notice. See [Hosted Provider Provenance](../architecture/model-provenance.md#hosted-provider-provenance).
- **Receipts prove the exchange, not the model.** A hosted receipt binds what your Operator sent and what it received. It cannot prove which model produced the reply or what the vendor did with the request.
- **Availability is the vendor's.** A hosted class fails when the vendor is unreachable, rate-limited, or out of quota, and it never works offline.
- **The key is a credential on your Operator.** Each key is read once at startup and sent only to its class's fixed API origin, which is not configurable.

To enable a hosted class, set its key in the Inference Operator's environment or `.env` and restart that Operator; to remove it, delete the key and restart. Keep hosted classes on a separate Inference Operator from your local models if you want the boundary visible in `gw status`. Hosted model registration, freezing, and scoring are in [Hosted Provider Models](../architecture/evals.md#hosted-provider-models).

## Links out

- [Getting Started](getting_started.md): install, quickstart, and first governed command.
- [Unified Stack Guide](unified_stack.md): ZTD Engine, external local provider startup workflows, tuning, and witness Operators.
- [Air-Gapped Deployment](air_gap.md): running without network access.
- [Operator Architecture](../architecture/operator.md): Inference capability rules and the managed llama.cpp runtime.
- [In-Process Inference Engine Architecture](../architecture/engine.md): Built-in ZTD Engine (`--inference-engine`), decode-time guards, System One decision scoring, standalone `ztd engine serve`, and Ed25519 decision ledgers.
- [ZTD Post-Trained Models and Inference Topologies](../architecture/models.md): Published benchmarked formations, compiled-in SHA-256 model manifest, hardware co-residency profiles (`local-pro`, `local-16g`, `local-8g`, `local-edge`), and multi-host VRAM topologies.
- [Model Provenance Architecture](../architecture/model-provenance.md): local weight attestation and hosted identity records.
- [Evaluation Programs](../architecture/evals.md): campaigns, suites, and the quickstart.
