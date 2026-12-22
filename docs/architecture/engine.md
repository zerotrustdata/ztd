---
doc_id: engine
title: In-Process Inference Engine Architecture
audience: maintainers, operators, security reviewers, and coding agents
status: current
version: v1.17.0
last_updated: 2026-12-22
owners:
  - internal/services/engine/
  - internal/services/engine/llama/
  - internal/services/inference/engine_backend.go
  - internal/cli/cmd/engine/
  - scripts/build-llamacpp.sh
  - examples/engine/
  - Makefile
related:
  - docs/architecture/agents.md
  - docs/architecture/governance.md
  - docs/architecture/model-provenance.md
  - docs/architecture/operator.md
  - docs/architecture/scripts.md
  - docs/devs/codemap.md
  - docs/devs/devs.md
  - docs/guides/local_models.md
  - docs/reference/fips140-3.md
when_to_read: Working on ztd engine serve, the in-process Operator inference provider (--inference-engine), grammar-enforced tool-call policy, decode-time aborts, Ed25519 tool-policy decision ledgers, or the single-binary static llama.cpp build.
do_not_use_for:
  - Gateway L1-L5 governance pipeline and Operator receipts (docs/architecture/governance.md)
  - External llama-server or Ollama Inference Operators (docs/guides/local_models.md)
  - Full CLI flag inventories (use ./ztd engine --help, ./ztd engine serve --help, and ./ztd operator start --help)
---

# In-Process Inference Engine Architecture

## Purpose

Defines the architecture, security invariants, wire contracts, cryptographic decision ledger, in-process Operator provider (`--inference-engine`), and single-binary `llama.cpp` build model of ztd's embedded inference engine (`internal/services/engine/`, `internal/services/engine/llama/`, `internal/services/inference/engine_backend.go`, and `internal/cli/cmd/engine/`).

The embedded `llama.cpp` runtime serves two distinct modes:

1. **Governed Operator and Gateway provider (`--inference-engine`)**: `EngineBackend` (`internal/services/inference/engine_backend.go`) implements `inference.Provider` directly in-process for `ztd operator start` and `ztd gw start` under `constants.InferenceProviderZTDEngine` (`"ztd-engine"`, displayed as **ZTD Engine**), with no external `llama-server` binary or loopback port. Every inference request traverses the full Gateway L1–L5 governance pipeline, source-level egress scrubbing, SHA-256 weight verification, jump-forward tool-call decoding (with Gemma 4 zero-space canonical grammar support), signed on-disk prompt caching under `.ztd/engine-prompt-cache`, and signed L5 `EventReceipt` recording (`OperatorRuntimeConfig.inference_engine`).
2. **Standalone HTTP server (`ztd engine serve`)**: Loads one local GGUF model directly inside the `ztd` process and exposes a loopback-default OpenAI-compatible HTTP surface (`/v1/chat/completions`, `/v1/models`, `/health`) without a separate `llama-server` process. Tool calls proposed by the model are constrained during token sampling, checked incrementally during decoding, evaluated against ztd's deterministic CEL governance bundle and data-flow taint tracker at emission, and Ed25519-signed into a hash-chained JSON Lines ledger before any byte of a tool call leaves the process.

**Governance boundary (`INV-BOUND-02` in [Developer Guidelines](../devs/devs.md)):** Standalone `ztd engine serve` governs which tool calls leave the inference server and writes local Ed25519-signed decision records; it does NOT construct a protobuf `GovernanceEnvelope`, does NOT run Gateway L2 consensus or L3 human notary approval, and does NOT govern tool execution on the client. Downstream execution governance still requires routing tool calls through a ztd Gateway ingress (`POST /mcp`, `ztd mcp stdio`, or `ztd harness proxy`). By contrast, `--inference-engine` runs inside an enrolled Operator's L4/L5 boundary under the Gateway's active governance posture.

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
  - [Policy and Grammar Enforcement (`INV-ENG-POL`)](#policy-and-grammar-enforcement-inv-eng-pol)
  - [Decode and Emission Gating (`INV-ENG-GATE`)](#decode-and-emission-gating-inv-eng-gate)
  - [Decision Signing and Ledger (`INV-ENG-LEDGER`)](#decision-signing-and-ledger-inv-eng-ledger)
  - [HTTP Surface and Build (`INV-ENG-NET`)](#http-surface-and-build-inv-eng-net)
- [Owned surfaces](#owned-surfaces)
- [In-Process Operator Provider (`--inference-engine`)](#in-process-operator-provider---inference-engine)
- [Four-Point Tool-Call Governance](#four-point-tool-call-governance)
- [Signed On-Disk Prompt Cache](#signed-on-disk-prompt-cache)
- [Decision Protocol and Ledger](#decision-protocol-and-ledger)
- [Single-Binary Build and Linkage](#single-binary-build-and-linkage)
- [Procedures](#procedures)
  - [Build and Start a Governed Operator with the Native Engine](#build-and-start-a-governed-operator-with-the-native-engine)
  - [Validate a Policy and Generate a Signing Key](#validate-a-policy-and-generate-a-signing-key)
  - [Serve a Local GGUF Model](#serve-a-local-gguf-model)
  - [Verify a Decision Ledger Offline](#verify-a-decision-ledger-offline)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

Ids are stable. Append the next free number in a topic. Do not renumber.

### Policy and Grammar Enforcement (`INV-ENG-POL`)

| ID | Rule |
| :--- | :--- |
| INV-ENG-POL-01 | Engine policies MUST declare `version: ztd-engine-policy-v1` and parse strictly (`KnownFields(true)` and single-document YAML/JSON). Unknown fields, trailing documents, unanchored patterns (`^...$`), mixed `pattern` and `max_length`, mixed string and numeric bounds, non-finite or inverted numeric ranges, contradictory enums, empty deny patterns, and invalid regexes MUST fail closed with `constants.ErrEnginePolicyInvalid`. |
| INV-ENG-POL-02 | `Policy.Compile` MUST narrow offered tools strictly to the policy allowlist before prompt rendering and grammar compilation, MUST withhold `deny_after_untrusted` tools whenever untrusted tool output is present in the conversation, MUST reject duplicate offered tool names, MUST close `additionalProperties: false`, and MUST reject JSON Schema bypass keywords (`$ref`, `anyOf`, `oneOf`, `allOf`, `not`, `patternProperties`, `dependencies`, `dependentSchemas`, `if`, `then`, `else`). |
| INV-ENG-POL-03 | `Policy.CheckArgs` MUST re-validate every completed tool call independently in Go: tool allowlist membership, presence and non-nullity of every `required` property, closed property set, strict runtime type matching (`string` for string constraints, finite `float64` for numeric constraints), enum/pattern/length/range checks, and `deny_patterns` over both raw JSON text and decoded string values. |

### Decode and Emission Gating (`INV-ENG-GATE`)

| ID | Rule |
| :--- | :--- |
| INV-ENG-GATE-01 | `Guard.Prepare` MUST inspect both `role: "tool"` and legacy `role: "function"` messages. Unattributable tool results (missing or unmatched `tool_call_id`) and outputs from tools outside the engine policy MUST fail closed to `governance.TrustTierExternalUntrusted`. Policy `output_trust: trusted` MUST NOT downgrade `governance.TrustTierSensitiveSecret`. |
| INV-ENG-GATE-02 | Streaming responses (`stream: true`) MUST NOT emit partial `tool_calls` deltas during decoding. Tool calls MUST be held until every call in the final assistant message passes emission validation, CEL bundle evaluation, Ed25519 signing, and ledger fsync. |
| INV-ENG-GATE-03 | `Guard.CheckPartial` MUST inspect partial tool calls on every non-empty decode step and abort generation immediately when the partial tool name cannot prefix any allowed tool or when partial argument text matches a deny pattern. |
| INV-ENG-GATE-04 | CEL governance bundle verdicts (`governance.PolicyEngine.Evaluate`) MUST fail closed on evaluation errors and on any verdict other than `governance.PolicyDecisionAllow` (including `REQUIRE_L2` and `REQUIRE_L3`, which cannot be collected inside a decode loop). |

### Decision Signing and Ledger (`INV-ENG-LEDGER`)

| ID | Rule |
| :--- | :--- |
| INV-ENG-LEDGER-01 | Decision signatures MUST sign the domain-separated `tool-policy-v1` payload (`tool-policy-v1\n<hex sha256 of compact request body>\n<decision>\n<reason>`) with Ed25519. Each request MUST include a fresh cryptographic random nonce from `crypto/rand`; entropy failure MUST fail closed. |
| INV-ENG-LEDGER-02 | Key creation and loading MUST stay separate (`INV-CODE-12`): `LoadSigner` MUST be strictly read-only and refuse symlinks or non-regular files; `CreateSignerFile` MUST create owner-only (`constants.PermFilePrivate`) key files atomically with `O_CREATE|O_EXCL` and MUST NOT overwrite an existing key. |
| INV-ENG-LEDGER-03 | `OpenLedger` MUST refuse symlinks, non-regular files, empty lines, sequence gaps, broken `prev` links, hash mismatches, or request SHA-256 mismatches (`constants.ErrEngineLedgerBroken`). Every decision MUST be written and `fsync`ed before the tool call is released; a ledger write or sync failure MUST block release. |
| INV-ENG-LEDGER-04 | Signed prompt-cache entries (`PromptCache`) MUST bind `model_sha256`, `policy_sha256`, `n_tokens`, `min_pos`, `prefix_sha256`, `state_sha256`, `state_bytes`, and `created` under the engine's Ed25519 key (`ztd-kv-cache-v1`), refuse symlinks or non-regular files (`OpenPromptCache` and `load`), verify signature, header continuity, exact file length, and state SHA-256 on every restore (deleting and recomputing on any mismatch), and enforce sliding-window (SWA, e.g. Gemma 4) and recurrent/hybrid `min_pos` coverage before trimming or reusing KV memory. |

### HTTP Surface and Build (`INV-ENG-NET`)

| ID | Rule |
| :--- | :--- |
| INV-ENG-NET-01 | `ztd engine serve` MUST bind only to a loopback address (`127.0.0.1`, `::1`, or `localhost`) unless the operator explicitly passes `--allow-non-loopback` (`constants.ErrEngineListenAddress`). |
| INV-ENG-NET-02 | Every HTTP request and response on `engine.Server` MUST use named Go structs (`INV-TYPE-05`) and reject trailing JSON tokens, out-of-range sampling options, out-of-range `logit_bias` values (`[-100, 100]`), and `tool_choice` values naming or requiring policy-withheld tools (`constants.ErrEngineToolCallDenied`). Logs MUST emit metadata only and MUST NOT record prompt text, tool arguments, or grammar bodies (`INV-STOR-LOG-01`). |
| INV-ENG-NET-03 | Native host builds (`make build`, `make build-go`, `make fips-build`, and native host entries in `make build-all`) MUST link static `llama.cpp` archives directly into the single `ztd` binary when `ZTD_ENGINE=1` (the default). On Linux with `ZTD_ENGINE_GPU=cpu`, `libstdc++` and `libgcc` MUST be statically linked and `GGML_OPENMP` MUST stay `OFF` so `make verify-static` confirms zero non-system shared library dependencies beyond universal kernel/glibc libraries. |
| INV-ENG-NET-04 | `EngineBackend` (`--inference-engine`) MUST fail closed with `constants.ErrInferenceEngineNotBuilt` on binaries built without `-tags llamaengine`, MUST require `inference` capability and `--inference-llamacpp-model-root`, MUST reject `--inference-llamacpp-server-bin`, `--inference-llamacpp-port`, and `--inference-llamacpp-parallel > 1`, and MUST evict and close least-recently-used resident models before loading a replacement whenever `ModelsMax` (default `1`) would be exceeded. |

## Owned surfaces

| Surface | Path | Verify |
| :--- | :--- | :--- |
| Engine domain contracts | `internal/services/engine/types.go` | `./ztd test unit --pkg ./internal/services/engine` |
| Grammar jump-forward rewrites | `internal/services/engine/jumpforward.go`, `internal/services/engine/jumpforward_test.go` | `./ztd test unit --pkg ./internal/services/engine` |
| Signed on-disk prompt cache | `internal/services/engine/promptcache.go`, `internal/services/engine/promptcache_test.go` | `./ztd test unit --pkg ./internal/services/engine` |
| Policy compiler and Go validator | `internal/services/engine/policy.go`, `internal/services/engine/policy_test.go` | `./ztd test unit --pkg ./internal/services/engine` |
| Ed25519 signer and hash-chained ledger | `internal/services/engine/decision.go`, `internal/services/engine/decision_test.go` | `./ztd test unit --pkg ./internal/services/engine` |
| Taint, partial abort, and CEL emission guard | `internal/services/engine/guard.go`, `internal/services/engine/guard_server_test.go` | `./ztd test unit --pkg ./internal/services/engine` |
| OpenAI-compatible HTTP server | `internal/services/engine/server.go`, `internal/services/engine/guard_server_test.go` | `./ztd test unit --pkg ./internal/services/engine` |
| Static cgo `llama.cpp` runtime | `internal/services/engine/llama/shim.h`, `shim.cpp`, `llama.go` | `make build-go && make verify-static STATIC_BINARY=./ztd` |
| In-process Operator `Provider` | `internal/services/inference/engine_backend.go`, `engine_loader_llama.go`, `engine_loader_stub.go`, `engine_backend_test.go` | `./ztd test unit --pkg ./internal/services/inference` |
| CLI command group | `internal/cli/cmd/engine/engine.go`, `serve_llama.go`, `serve_stub.go`, `engine_test.go`, `serve_stub_test.go` | `./ztd test unit --pkg ./internal/cli/cmd/engine` |
| Centralized engine sentinels | `internal/constants/errors.go` | `./ztd test lint` |
| Cached static `llama.cpp` builder | `scripts/build-llamacpp.sh`, `Makefile` (`build-llamacpp`) | `make build-go` |
| Reference policy and tool schema | `examples/engine/policy.yaml`, `examples/engine/tools.json` | `./ztd engine validate-policy examples/engine/policy.yaml` |

## In-Process Operator Provider (`--inference-engine`)

`EngineBackend` (`internal/services/inference/engine_backend.go`) wires `internal/services/engine/llama` directly into the Operator and Gateway `inference.Provider` interface under `constants.InferenceProviderZTDEngine` (`"ztd-engine"`, displayed as **ZTD Engine**):

- **Zero external processes or sockets**: Loads GGUF weights directly from `--inference-llamacpp-model-root` using `internal/llamacpp` (`ListModels` and `ResolveModel`), with no `llama-server` subprocess and no loopback listener. Because models stay inside one Operator process, two distinct Operators never share an inference server when either runs `--inference-engine`.
- **Jump-forward decoding and signed prompt cache**: Enables grammar-forced jump-forward decoding (`CanonicalizeGrammar` — standard JSON spacing, or zero-space canonical layout for Gemma 4 native tool dicts — plus `SingleToolCall` when `parallel_tool_calls` is false) and persists Ed25519-signed prompt KV snapshots under `.ztd/engine-prompt-cache` (16 GiB LRU cap, 1024-token minimum, flushed on model eviction and shutdown).
- **Residency and VRAM bounding**: Maintains an LRU table bounded by `--inference-llamacpp-models-max` (default `1`). When loading a new model would exceed the cap, `EngineBackend` drains active requests, flushes the evicted model's prompt KV state, and closes the evicted model before loading the new weights. `keep_alive=0` unloads after each request, and `ReadResidency` / `ReleaseModels` inspect and evict in-process models directly.
- **Provenance and evaluation parity**: Verifies pre- and post-generation GGUF SHA-256 digests (`llamaCppModelDigester`), serves `ListProviderModelInventory` under `ztd-engine`, supports governed `LLAMACPP_MODEL_STAGE` (`ztd eval models pull --provider ztd-engine`) with immediate directory visibility and no router restart, enforces repetition-loop stops (`constants.InferenceFinishReasonRepetition`) and `ContextLimit` overflow checks, and streams source-scrubbed output deltas.
- **Tuning and hardware offload**: Accepts `--inference-llamacpp-ctx-size`, `--inference-llamacpp-gpu-layers` (`all`, `auto`, or layer count), `--inference-llamacpp-device` (comma-separated `ggml_backend_dev_by_name` list, or `none` for CPU), `--inference-llamacpp-models-max`, and `--inference-llamacpp-parallel` (`0` or `1`). System One decision calls fail closed with `constants.ErrInferenceDecisionUnsupported`.

## Four-Point Tool-Call Governance

Each `POST /v1/chat/completions` request passes through four independent enforcement layers inside `internal/services/engine/`:

1. **Pre-template tool narrowing (`Guard.Prepare` and `Policy.Compile`)**: Inspects conversation history for untrusted tool/function outputs, computes taint state with `governance.TaintTracker`, removes unlisted tools and (when tainted) `deny_after_untrusted` tools, and validates `tool_choice` before prompt rendering.
2. **Sampler grammar compilation and jump-forward decoding (`llama/shim.cpp`, `jumpforward.go`)**: Passes only the narrowed, closed (`additionalProperties: false`) tool JSON schemas into `llama.cpp`'s `common_chat_session`, which compiles them into the sampler GBNF grammar. Disallowed tools and undeclared or out-of-pattern argument shapes cannot be sampled. User and tool message parts are tokenized with special-token parsing disabled so untrusted text cannot forge control tokens. When `--jump-forward` is enabled (the default for `ztd engine serve`; per-request `jump_forward` and `canonical_grammar` overrides), `CanonicalizeGrammar` pins tool-call JSON whitespace to canonical form and `SingleToolCall` narrows `(tool-call space)+` when `parallel_tool_calls` is false (both strictly narrowing the grammar); a mirror `llama_grammar` detects forced literal runs and decodes them in one batch without sampling, ending generation immediately once all parse stacks complete.
3. **Decode-time early abort (`Guard.CheckPartial`)**: After each non-empty token step, incremental parsing inspects partial tool calls. Any disallowed tool prefix or `deny_patterns` match aborts generation immediately, signs and fsyncs a `stage: "decode"` denial record, and returns HTTP `403` (or an SSE error frame followed by `[DONE]`) without leaking tool-call chunks.
4. **Emission gate (`Guard.Decide`)**: Before releasing any completed tool call, `Decide` rejects truncated calls (`finish_reason: "length"` with invalid JSON), re-validates arguments independently in Go (`Policy.CheckArgs`), evaluates ztd's CEL governance bundle (`governance.PolicyEngine`, defaulting to `governance.DefaultZeroTrustIPIPolicyBundle()`), signs the canonical verdict with Ed25519, and fsyncs the record to the hash-chained ledger. A single denial or ledger error withholds every tool call in the response.

## Signed On-Disk Prompt Cache

Optional on `ztd engine serve` via `--prompt-cache-dir` (bounded by `--prompt-cache-max-gb`, default `16`, and `--prompt-cache-min-tokens`, default `1024`; per-request `"prompt_cache": false` opts out):

- **Cryptographic integrity (`INV-ENG-LEDGER-04`)**: Because a KV snapshot is trusted model state below the text layer, every `.kvc` entry signs `ztd-kv-cache-v1` over `model_sha256`, `policy_sha256`, `n_tokens`, `min_pos`, `prefix_sha256`, `state_sha256`, `state_bytes`, and `created` with the engine's Ed25519 key. On every restore, `PromptCache` refuses symlinks or TOCTOU swaps and verifies the header, signature, exact file size, token digest, and state SHA-256 before passing bytes to `llama.cpp`; any failure removes the file and falls back to clean prefill.
- **Gemma 4 SWA and recurrent/hybrid prefix safety**: `llama.cpp`'s `llama_kv_cache::state_write` drops SWA-masked cells on sliding-window architectures such as Gemma 4 (`n_swa = 512` on E2B/E4B, `1024` on 26B/31B), so a serialized snapshot of `n_total` tokens only retains SWA positions `[max(0, n_total - n_swa), n_total - 1]`. Both `PromptCache.Lookup` (using the signed `min_pos`) and `llama/shim.cpp` (`ztde_gen_memory_prefix`, `ztde_gen_restore`, `ztde_gen_prefill`) verify that `min_pos <= max(0, pos_eval - n_swa + 1)` before trimming or reusing KV memory—preventing silent SWA window corruption when multi-turn thinking templates strip prior reasoning blocks—and restrict recurrent/hybrid models to strict continuations (`pos_eval == n_total`).
- **Persistence and observability**: Snapshots are written asynchronously (`O_CREATE|O_EXCL`, `0600`, `fsync`, atomic rename) after prefill when at least 256 new prompt tokens are decoded, when switching conversations, and on graceful shutdown (`Server.FlushCache`), with LRU eviction enforced on writes and on startup. Response `timings` report `restored_n`, `cache_restore_ms`, and `cache_snapshot_ms`. Cache files are owner-only (`0600`) but unencrypted on disk and contain derived conversation state.

## Decision Protocol and Ledger

`internal/services/engine/decision.go` implements the `tool-policy-v1` decision record and signature format:

- **Request commitment**: Each `DecisionRequest` carries `version` (`"1"`), `nonce`, `time`, `request_id`, `endpoint`, `model`, `model_digest` (SHA-256 of the loaded GGUF file), `tool_call`, `tools_offered`, `policy_digest`, `bundle_digest`, `grammar_sha256`, `tainted`, `stage`, and `signals`. The request is compacted to canonical JSON before computing `request_sha256`.
- **Signature payload**: `tool-policy-v1\n<hex sha256 of compact request body>\n<decision>\n<reason>`, signed with Ed25519 and base64-encoded.
- **Public key formats**: `ParsePublicKey` and `ztd engine verify-log --public-key` accept both standard base64 32-byte Ed25519 public keys and OpenSSH `ssh-ed25519 ...` authorized-key lines, enabling one verifier to check both `ztd engine` decision logs and external `tool-policy-v1` logs.
- **Hash chain**: Each JSON Lines `Record` commits `seq`, `time`, `prev` (64 zeros for record 1, previous record's `hash` thereafter), `request_sha256`, `request`, `decision`, `reason`, `signature`, `error`, and `hash` (SHA-256 of the record with `hash` cleared). `OpenLedger` verifies the full chain on startup and refuses to start on any tamper or truncation.

## Single-Binary Build and Linkage

Native host builds (`make build`, `make build-go`, `make fips-build`, and matching host targets in `make build-all`) default to `ZTD_ENGINE=1` and bake `llama.cpp` directly into the single `ztd` executable:

- `scripts/build-llamacpp.sh` checks out the pinned `llama.cpp` commit under `.ztd/tmp/llama.cpp`, compiles static archives (`libllama`, `libllama-common`, `libllama-common-base`, `libcpp-httplib`, `libggml`, `libggml-cpu`, `libggml-base`) with `-DBUILD_SHARED_LIBS=OFF -DGGML_OPENMP=OFF`, and writes `.ztd/tmp/llama.cpp/build-ztd/.ztd-stamp`. Matching stamps skip CMake on subsequent builds.
- On Linux, `Makefile` links `-Wl,-Bstatic -lstdc++ -lgcc_eh -Wl,-Bdynamic` with `-extldflags '-static-libgcc'`. The resulting `./ztd` and `./ztd-fips` binaries carry zero third-party or compiler-runtime shared libraries (`ldd` reports only `linux-vdso.so.1`, `libc.so.6`, `libm.so.6`, and `ld-linux`).
- Optional GPU acceleration flags pass through `ZTD_ENGINE_GPU=cpu|cuda|vulkan|metal` (default `cpu`) or raw `LLAMACPP_CMAKE` and `ENGINE_EXTRA_LDFLAGS`.
- Cross-compiled targets (`GOOS != HOST_OS` or `GOARCH != HOST_ARCH`) and explicit `ZTD_ENGINE=0` builds compile pure Go (`CGO_ENABLED=0`) with `internal/cli/cmd/engine/serve_stub.go` and `internal/services/inference/engine_loader_stub.go`, which return `constants.ErrInferenceEngineNotBuilt` on `ztd engine serve` and `--inference-engine` while keeping `validate-policy`, `keygen`, and `verify-log` operational.

| Platform | `ZTD_ENGINE_GPU` | Required toolchain | Notes |
| :--- | :--- | :--- | :--- |
| Linux / WSL2 (CPU) | `cpu` (default) | `gcc`/`g++`, `cmake`, `make` | Static `libstdc++`/`libgcc`; passes `make verify-static`. |
| Linux / WSL2 (NVIDIA) | `cuda` | `gcc`/`g++`, `cmake`, NVIDIA CUDA Toolkit (`nvcc`) | Links `libggml-cuda.a` plus CUDA libs from `CUDA_LIB_DIR` (default `/usr/local/cuda/lib64`). Recommended for NVIDIA GPUs on Linux and WSL2. |
| Windows Native (GPU) | `vulkan` | MinGW-w64 `gcc`/`g++` (e.g. WinLibs or MSYS2 UCRT64), `cmake`, LunarG Vulkan SDK (`VULKAN_SDK`) | Go `cgo` on Windows requires MinGW `.a` archives and cannot link MSVC `.lib` files (`nvcc` on Windows requires MSVC). `scripts/build-llamacpp.sh` automatically selects MinGW (`Ninja` or `MinGW Makefiles`), prioritizes MinGW `gcc`'s directory on `PATH`, sets `-D_WIN32_WINNT=0x0A00` and `-O2`, and `Makefile` links `libshaderc_combined.a`, `$VULKAN_SDK/Lib`, and `ws2_32`. |
| macOS (Apple Silicon) | `metal` | Xcode Command Line Tools, `cmake` | Links `libggml-metal.a` with `-framework Metal -framework MetalKit`. |

## Procedures

Confirm current subcommands and flags with `./ztd engine --help`, `./ztd engine <subcommand> --help`, and `./ztd operator start --help` (`INV-DOC-AUTH-02`).

### Build and Start a Governed Operator with the Native Engine

Build natively on the target host with the matching compute backend, then start the Operator with `--inference-engine` (set `-e` to the Gateway host or IP):

#### Linux or WSL2 (NVIDIA CUDA)

```bash
make build-go ZTD_ENGINE=1 ZTD_ENGINE_GPU=cuda CUDA_LIB_DIR=/usr/local/cuda/lib64
./ztd operator start -e 127.0.0.1 --capabilities data,inference,provenance,observer --inference-engine --inference-llamacpp-model-root ~/models --model-storage-root ~/models --model-storage-format llamacpp --inference-llamacpp-ctx-size 65536 --inference-llamacpp-gpu-layers all --inference-llamacpp-models-max 1 --inference-keep-alive -1
```

#### Windows Native (PowerShell with MinGW-w64 and Vulkan SDK)

Install prerequisites if missing (`winget install KhronosGroup.VulkanSDK` and `winget install BrechtSanders.WinLibs.POSIX.UCRT`), open a fresh PowerShell window so `VULKAN_SDK` and MinGW `gcc`/`g++` are on `PATH`, and build:

```powershell
make build-go ZTD_ENGINE=1 ZTD_ENGINE_GPU=vulkan
.\ztd.exe operator start -e 127.0.0.1 --capabilities data,inference,provenance,observer --inference-engine --inference-llamacpp-model-root D:\AI\llamacpp-models --model-storage-root D:\AI\llamacpp-models --model-storage-format llamacpp --inference-llamacpp-ctx-size 65536 --inference-llamacpp-gpu-layers all --inference-llamacpp-models-max 1 --inference-keep-alive -1
```

If you installed the Vulkan SDK in the same PowerShell session without reopening the terminal, load `$env:VULKAN_SDK = [Environment]::GetEnvironmentVariable('VULKAN_SDK', 'Machine')` first. `scripts/build-llamacpp.sh` automatically selects MinGW (`Ninja` or `MinGW Makefiles`), prioritizes MinGW's runtime DLLs ahead of Git's `mingw64\bin`, defines `-D_WIN32_WINNT=0x0A00`, and compiles `Release` at `-O2`.

#### macOS (Apple Silicon Metal)

```bash
make build-go ZTD_ENGINE=1 ZTD_ENGINE_GPU=metal
./ztd operator start -e 127.0.0.1 --capabilities data,inference,provenance,observer --inference-engine --inference-llamacpp-model-root ~/models --model-storage-root ~/models --model-storage-format llamacpp --inference-llamacpp-ctx-size 65536 --inference-llamacpp-gpu-layers all --inference-llamacpp-models-max 1 --inference-keep-alive -1
```

### Validate a Policy and Generate a Signing Key

```bash
./ztd engine validate-policy examples/engine/policy.yaml
./ztd engine keygen ztd-engine-ed25519.key
```

### Serve a Local GGUF Model

```bash
./ztd engine serve --model /path/to/model.gguf --policy examples/engine/policy.yaml --signing-key ztd-engine-ed25519.key --decision-log ztd-engine-decisions.jsonl
```

### Verify a Decision Ledger Offline

```bash
./ztd engine verify-log ztd-engine-decisions.jsonl --public-key "<base64-or-ssh-ed25519-public-key>"
```

## Anti-patterns

- Treating `ztd engine serve` as a replacement for Gateway L1–L5 execution governance, L2 consensus, or L3 human approvals (`INV-BOUND-02`, `INV-DOC-AUTH-04`).
- Passing `--allow-non-loopback` on an untrusted network without an external authenticating proxy (`INV-ENG-NET-01`).
- Using a `LoadOrCreate*` helper that hides key generation inside a read function (`INV-ENG-LEDGER-02`, `INV-CODE-12`).
- Linking dynamic `libllama`, `libggml`, `libstdc++`, or `libgomp` into shipped Linux binaries (`INV-ENG-NET-03`).
- Logging prompt text, tool call arguments, or compiled grammar bodies in engine logs (`INV-ENG-NET-02`, `INV-STOR-LOG-01`).

## Links out

- [Local Models Guide](../guides/local_models.md): Primary Gateway-governed local inference with `--inference-engine`, managed `llama-server`, or Ollama.
- [Operator Architecture](operator.md): Operator capabilities, local inference providers, and L4/L5 execution boundaries.
- [Governance Architecture](governance.md): Five-layer L1–L5 governance pipeline and CEL `PolicyEngine` / `TaintTracker`.
- [AI Agents and Governance Boundary](agents.md): Ingress boundaries, MCP governance, and `ztd harness proxy`.
- [Automation Scripts](scripts.md): `scripts/build-llamacpp.sh` and contributor toolchain automation.
- [FIPS 140-3 Module Linkage and Scope](../reference/fips140-3.md): `GOFIPS140=v1.26.0` build configuration and `make verify-static` rules.
- [Code Map](../devs/codemap.md): Package ownership for `internal/services/engine/` and `internal/cli/cmd/engine/`.
