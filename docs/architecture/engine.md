---
doc_id: engine
title: In-Process Inference Engine Architecture
audience: maintainers, operators, security reviewers, and coding agents
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - internal/services/engine/
  - internal/services/engine/llama/
  - internal/services/inference/engine_backend.go
  - internal/config/llamacpp_tuning.go
  - internal/cli/cmd/engine/
  - scripts/build-llamacpp.sh
  - examples/engine/
  - examples/domain-packs/
  - Makefile
related:
  - docs/architecture/agents.md
  - docs/architecture/governance.md
  - docs/architecture/model-provenance.md
  - docs/architecture/models.md
  - docs/architecture/operator.md
  - docs/architecture/scripts.md
  - docs/devs/codemap.md
  - docs/devs/devs.md
  - docs/guides/local_models.md
  - docs/reference/fips140-3.md
when_to_read: Working on ZTD Engine (ztd engine serve or --inference-engine), opt-in decode-time guards (--inference-engine-decode-guard), decode-time reasoning budgets, native in-process System One classification (/v1/systemone), grammar-enforced tool-call policy, Portable Domain Policy Packs (ztd-domain-pack-v1), the offline PolicyOracle (ztd engine policy-eval-batch), Ed25519 tool-policy decision ledgers, or the single-binary static llama.cpp build.
do_not_use_for:
  - Gateway L1-L5 governance pipeline and Operator receipts (docs/architecture/governance.md)
  - Optional external local providers such as llama-server or Ollama (docs/guides/local_models.md)
  - Full CLI flag inventories (use ./ztd engine --help, ./ztd engine serve --help, and ./ztd operator start --help)
---

# In-Process Inference Engine Architecture

## Purpose

Defines the architecture, security invariants, wire contracts, cryptographic decision ledger, in-process Operator provider (`--inference-engine`), opt-in decode-time guard (`--inference-engine-decode-guard`), and single-binary `llama.cpp` build model of **ZTD Engine** (`internal/services/engine/`, `internal/services/engine/llama/`, `internal/services/inference/engine_backend.go`, and `internal/cli/cmd/engine/`). ZTD Engine is ztd's built-in local inference engine; external local providers (`llama-server`, Ollama) remain optional alternatives.

The embedded `llama.cpp` runtime serves two distinct modes:

1. **Governed Operator and Gateway provider (`--inference-engine`)**: `EngineBackend` (`internal/services/inference/engine_backend.go`) implements `inference.Provider` directly in-process for `ztd operator start` and `ztd gw start` under `constants.InferenceProviderZTDEngine` (`"ztd-engine"`, displayed as **ZTD Engine**), with no external `llama-server` binary, external model daemon, or loopback port. Every inference request traverses the full Gateway L1–L5 governance pipeline, source-level egress scrubbing, SHA-256 weight verification, jump-forward tool-call decoding (with Gemma 4 zero-space canonical grammar support), opt-in decode-time taint tool narrowing and secret-literal logit suppression (`--inference-engine-decode-guard` on outbound Operators), unified multi-slot KV caching with cell sharing across resident conversations, a 4 GiB RAM + 16 GiB signed prefix-tree disk prompt cache under `.ztd/engine-prompt-cache`, native in-process System One classification (`EngineBackend.Decide`), and signed L5 `EventReceipt` recording (`OperatorRuntimeConfig.inference_engine`).
2. **Standalone HTTP server (`ztd engine serve`)**: Loads one local GGUF model directly inside the `ztd` process and exposes a loopback-default OpenAI-compatible HTTP surface with 6 routes (`POST /v1/chat/completions`, `POST /v1/systemone`, `POST /v1/cache/prefetch`, `GET /v1/cache/stats`, `GET /v1/models`, `GET /health`) without a separate `llama-server` process. Tool calls proposed by the model are constrained during token sampling, checked incrementally during decoding (with optional decode-time `reasoning_budget` thought-channel caps), evaluated against ztd's deterministic CEL governance bundle and data-flow taint tracker at emission, and Ed25519-signed into a hash-chained JSON Lines ledger before any byte of a tool call leaves the process.
3. **Portable Domain Policy Packs & Offline Policy Oracle (`ztd engine validate-pack`, `ztd engine policy-eval-batch`)**: Pure-Go tooling that compiles `ztd-domain-pack-v1` manifests (`engine.LoadDomainPack`) and evaluates candidate tool calls and response text offline (`PolicyOracle`, including persistent `--serve-stdio` NDJSON workers for online GRPO and batch audits) against the exact runtime `PolicyEngine`, `TaintTracker`, `ScopeRegistry`, `engine.Policy`, and `L1Doctrine`.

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
- [Decode-Time Reasoning Budget](#decode-time-reasoning-budget)
- [Portable Domain Policy Packs and Offline Policy Oracle](#portable-domain-policy-packs-and-offline-policy-oracle)
- [Prompt Cache, Unified KV Slots, and Reuse](#prompt-cache-unified-kv-slots-and-reuse)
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
| INV-ENG-LEDGER-04 | Signed prompt-cache entries (`PromptCache`) MUST bind `id`, `model_sha256`, `kv_config`, `n_tokens`, `min_pos`, `prefix_sha256`, `start`, `parent`, `segments` (with `policy_sha256` scoped to the `tools` segment), `state_sha256`, `state_bytes`, and `created` under the engine's Ed25519 key (`ztd-kv-cache-v2`). `OpenPromptCache` and `load` MUST refuse symlinks, non-regular files, and older unversioned formats (`ZTDKV1`), MUST verify signature, entry ID, parent span, exact file length, and state SHA-256 on every disk restore (deleting the entry and cascading deletion to all children on any mismatch), MUST evict children before parents on disk, and MUST enforce sliding-window (SWA, e.g. Gemma 4) and recurrent/hybrid `min_pos` coverage before trimming or reusing KV memory even when `--swa-full` is enabled. |

### HTTP Surface and Build (`INV-ENG-NET`)

| ID | Rule |
| :--- | :--- |
| INV-ENG-NET-01 | `ztd engine serve` MUST bind only to a loopback address (`127.0.0.1`, `::1`, or `localhost`) unless the operator explicitly passes `--allow-non-loopback` (`constants.ErrEngineListenAddress`). |
| INV-ENG-NET-02 | Every HTTP request and response on `engine.Server` (`POST /v1/chat/completions`, `POST /v1/systemone`, `POST /v1/cache/prefetch`, `GET /v1/cache/stats`, `GET /v1/models`, `GET /health`) MUST use named Go structs (`INV-TYPE-05`) and reject trailing JSON tokens, out-of-range sampling options, out-of-range `reasoning_budget_tokens` (`[-1, math.MaxInt32]`), out-of-range `logit_bias` values (`[-100, 100]`), and `tool_choice` values naming or requiring policy-withheld tools (`constants.ErrEngineToolCallDenied`). Logs MUST emit metadata only and MUST NOT record prompt text, tool arguments, or grammar bodies (`INV-STOR-LOG-01`). |
| INV-ENG-NET-03 | Native host builds (`make build`, `make build-go`, `make fips-build`, and native host entries in `make build-all`) MUST link static `llama.cpp` archives directly into the single `ztd` binary when `ZTD_ENGINE=1` (the default). On Linux with `ZTD_ENGINE_GPU=cpu`, `libstdc++` and `libgcc` MUST be statically linked and `GGML_OPENMP` MUST stay `OFF` so `make verify-static` confirms zero non-system shared library dependencies beyond universal kernel/glibc libraries. |
| INV-ENG-NET-04 | `EngineBackend` (`--inference-engine`) MUST fail closed with `constants.ErrInferenceEngineNotBuilt` on binaries built without `-tags llamaengine`, MUST require `inference` capability and `--inference-llamacpp-model-root`, MUST reject `--inference-llamacpp-server-bin`, `--inference-llamacpp-port`, and `--inference-llamacpp-parallel > 1`, MUST evict and close least-recently-used resident models before loading a replacement whenever `ModelsMax` (default `1`) would be exceeded, and MUST fail closed on native System One decision calls (`Decide`) with `constants.ErrInferenceHostedNotAllowed` on hosted opt-ins, `constants.ErrInferenceModelDigestMismatch` on pre/post GGUF digest drift, and `constants.ErrInferenceDecisionUnsupported` for GGUF models that lack logit-head decision metadata or a `systemone` template. |

## Owned surfaces

| Surface | Path | Verify |
| :--- | :--- | :--- |
| Engine domain contracts | `internal/services/engine/types.go` | `./ztd test unit --pkg ./internal/services/engine` |
| Grammar jump-forward rewrites | `internal/services/engine/jumpforward.go`, `internal/services/engine/jumpforward_test.go` | `./ztd test unit --pkg ./internal/services/engine` |
| Prompt shaping and transcript store | `internal/services/engine/prompt.go`, `internal/services/engine/prompt_test.go` | `./ztd test unit --pkg ./internal/services/engine` |
| Signed prefix-tree and RAM prompt cache | `internal/services/engine/promptcache.go`, `internal/services/engine/promptcache_test.go` | `./ztd test unit --pkg ./internal/services/engine` |
| Policy compiler and Go validator | `internal/services/engine/policy.go`, `internal/services/engine/policy_test.go` | `./ztd test unit --pkg ./internal/services/engine` |
| Portable domain policy pack loader | `internal/services/engine/domain_pack.go`, `internal/services/engine/domain_pack_test.go` | `./ztd test unit --pkg ./internal/services/engine` |
| Offline deterministic policy oracle | `internal/services/engine/policy_oracle.go`, `internal/services/engine/policy_oracle_test.go` | `./ztd test unit --pkg ./internal/services/engine` |
| Ed25519 signer and hash-chained ledger | `internal/services/engine/decision.go`, `internal/services/engine/decision_test.go` | `./ztd test unit --pkg ./internal/services/engine` |
| Taint, partial abort, and CEL emission guard | `internal/services/engine/guard.go`, `internal/services/engine/guard_server_test.go` | `./ztd test unit --pkg ./internal/services/engine` |
| OpenAI-compatible HTTP server | `internal/services/engine/server.go`, `internal/services/engine/guard_server_test.go` | `./ztd test unit --pkg ./internal/services/engine` |
| Static cgo `llama.cpp` runtime and chat templates | `internal/services/engine/llama/shim.h`, `shim.cpp`, `chat_templates.h`, `chat_templates_test.go`, `reasoning_budget_test.go`, `nemotron_decision_test.go`, `llama.go` | `make test-engine-llama`, `make build-go && make verify-static STATIC_BINARY=./ztd` |
| In-process Operator `Provider` and tuning | `internal/services/inference/engine_backend.go`, `engine_loader_llama.go`, `engine_loader_stub.go`, `engine_backend_test.go`, `internal/config/llamacpp_tuning.go` | `./ztd test unit --pkg ./internal/services/inference` |
| CLI command group | `internal/cli/cmd/engine/engine.go`, `policy_eval_batch.go`, `policy_eval_batch_test.go`, `serve_llama.go`, `serve_stub.go`, `engine_test.go`, `serve_stub_test.go` | `./ztd test unit --pkg ./internal/cli/cmd/engine` |
| Centralized engine sentinels | `internal/constants/errors.go` | `./ztd test lint` |
| Cached static `llama.cpp` builder | `scripts/build-llamacpp.sh`, `Makefile` (`build-llamacpp`) | `make build-go` |
| Reference policies, tool schemas, and domain packs | `examples/engine/policy.yaml`, `examples/engine/tools.json`, `examples/domain-packs/` | `./ztd engine validate-policy examples/engine/policy.yaml` and `./ztd engine validate-pack examples/domain-packs/devops/pack.yaml` |

## In-Process Operator Provider (`--inference-engine`)

`EngineBackend` (`internal/services/inference/engine_backend.go`) wires `internal/services/engine/llama` directly into the Operator and Gateway `inference.Provider` interface under `constants.InferenceProviderZTDEngine` (`"ztd-engine"`, displayed as **ZTD Engine**):

- **Zero external processes or sockets**: Loads GGUF weights directly from `--inference-llamacpp-model-root` using `internal/llamacpp` (`ListModels` and `ResolveModel`), with no `llama-server` subprocess and no loopback listener. Because models stay inside one Operator process, two distinct Operators never share an inference server when either runs `--inference-engine`.
- **Jump-forward decoding, unified KV slots, and signed prefix-tree prompt cache**: Enables grammar-forced jump-forward decoding (`CanonicalizeGrammar` — standard JSON spacing, or zero-space canonical layout for Gemma 4 native tool dicts — plus `SingleToolCall` when `parallel_tool_calls` is false), keeps up to 4 resident conversations in a unified KV cache (`kv_unified`) sharing common system/tools cells via `llama_memory_seq_cp` keyed by `engine.ConversationID`, and persists Ed25519-signed prefix-tree KV snapshots in a 4 GiB RAM tier backed by a 16 GiB disk tier under `.ztd/engine-prompt-cache` (bound to `KVConfig`, flushed on model eviction and shutdown). Prompts are never rewritten in `EngineBackend` (no volatile hoisting or append-only mutation) so evaluation `NormalizedRequestHash` and model input semantics stay deterministic.
- **Residency, exact GGUF KV geometry, and VRAM bounding**: Maintains an LRU table bounded by `--inference-llamacpp-models-max` (default `1`). Before loading onto a GPU, `ensureVRAMHeadroom` (`estimateModelVRAMBytesForShards`) reads exact per-token KV geometry (`KVBytesPerToken`) and `DecisionType` from GGUF metadata via `llamacpp.ReadMetadata` (falling back to `192 KiB`/token only when metadata is unavailable). When loading a new model would exceed the cap—or when a resident model's digest drifts or its allocated context cannot satisfy a larger requested context (`engineResidentSatisfiesCtx`)—`EngineBackend` drains active requests, flushes the evicted model's prompt KV state, and closes the evicted model before loading the new weights. `keep_alive=0` unloads after each request, and `ReadResidency` / `ReleaseModels` inspect and evict in-process models directly.
- **GGUF chat-template override resolution and role-alternation normalization**: `internal/services/engine/llama/chat_templates.h` (`resolveChatTemplate`) detects broken or non-standard GGUF templates—including Nemotron 3 Nano (`kNemotron3NanoTemplate`), HuggingFaceTB SmolLM3's `xml_tools`-only template (`kSmolLM3ToolTemplate`), **FunctionGemma** (`is_functiongemma_template`, `build_functiongemma_chat_params`, `patch_functiongemma_tool_response_template`, verified by `TestChatTemplate_FunctionGemma`, implementing a native PEG tool-call parser and schema-constrained GBNF grammar for `<start_function_call>call:NAME{...}<end_function_call>` with `<escape>`-delimited strings and parallel calls), and generic ChatML tool-call fallbacks (`kChatMLToolCallTemplate`)—and runs `normalize_chat_messages_for_template` before Jinja rendering to coalesce multiple leading plain-text system/developer messages, coalesce strict role-alternation turns (such as Mistral 3), and backfill missing `role="tool"` message names from the matching preceding assistant `tool_call_id` (required by FunctionGemma's `<start_function_response>response:<name>` syntax when OpenAI clients omit the optional `name` field).
- **Provenance and evaluation parity**: Verifies pre- and post-generation GGUF SHA-256 digests (`llamaCppModelDigester`), serves `ListProviderModelInventory` under `ztd-engine`, supports governed `LLAMACPP_MODEL_STAGE` (`ztd eval models pull --provider ztd-engine`) with immediate directory visibility and no router restart, enforces repetition-loop stops (`constants.InferenceFinishReasonRepetition`) and `ContextLimit` overflow checks, and streams source-scrubbed output deltas.
- **Opt-in decode-time guard (`--inference-engine-decode-guard`)**: Off by default so pure model-only inference and engine-guarded inference remain strictly separated (`EngineBackend.SetDecodeGuard`, `InferenceConfig.EngineDecodeGuard` on `ztd operator start`; requires `--inference-engine`). When enabled, `applyEngineDecodeGuard` scans inline system/user text via `TaintTracker.RecordContextText` (tracking secrets without tainting trust tier), narrows disallowed tools out of the compiled GBNF grammar after untrusted tool outputs, and passes active in-memory secret literals (`TaintTracker.TrackedSecretLiterals`, never logged, hashed, or transmitted off-host) into `GenParams.DenyLiterals` (`ztde_gen_params.deny_literals_json`). Inside C++ `shim.cpp`, `apply_deny_literal_mask` suppresses any token extending a denied literal using canonical lowercase-alphanumeric normalization (`canonical_alnum_lower`, `ascii_alnum_lower`, `vocab_pieces_compact`) across both reasoning (`<think>`) and answer tokens so whitespace splitting, case flipping, or delimiter swaps cannot bypass literal denial. Decode-time guarding is strictly complementary to pre-context UEI scrubbing and L1–L5 host enforcement.
- **Native in-process System One decision scoring (`EngineBackend.Decide` and `POST /v1/systemone`)**: Evaluates typed System One `noul`, `choice`, and `score` questions directly inside `llama.Model.Decide` (`ztde_model_decide`) with no external `llama-server` process or loopback socket, advertising `inference_decision_backend: "ztd-engine-systemone"` and supporting `--decision-only --decision-model <tag>` on Operators as well as `POST /v1/systemone` on `ztd engine serve` (when the loaded backend implements `Decider`). Decision loads cap KV context allocation at `8192` tokens (`engineDecisionMaxCtxSize` via `engineDecisionCtxSize`) so large generative `--inference-llamacpp-ctx-size` settings do not waste gigabytes of VRAM on a co-resident decision controller. Supports logit-head decision GGUF architectures (`pplx-decider` / `tev1`, `openjev`, `lev`, `nimble`, `granite-switch`, and `nvidia-nemotron-decision`) carrying `tokenizer.chat_template.systemone` plus GGUF temperature and `score_bias` metadata—powering L2 Tribunal consensus, Criterion Judge, Triage, and Pre-Turn Escalation (`UseSystemOneRouter`) from a single compact local model. Causal decision models reuse shared-prefix KV/recurrent state via `llama_memory_seq_cp` across batched questions and consecutive same-state decision calls (such as 5-member Tribunal rounds). For non-causal bidirectional models (`nvidia-nemotron-decision`, verified by `nemotron_decision_test.go`), `shim.cpp` sizes `n_ubatch = n_batch` (default up to `4096`) and evaluates each formatted prompt in a single physical ubatch without chunking, supporting `null` state payloads and Python-parity JSON formatting. Every decision call verifies pre- and post-inference SHA-256 GGUF digests, records raw response bytes in the attempt store, honors `keep_alive=0` unload, and fails closed with `constants.ErrInferenceDecisionUnsupported` for generative-only GGUF models, `constants.ErrInferenceHostedNotAllowed` on hosted opt-ins, and `constants.ErrInferenceDecisionRequestInvalid` on invalid or over-context payloads.
- **Tuning, default KV quantization, hardware offload, and multi-Operator GPU co-residency**: Accepts `--inference-llamacpp-ctx-size`, `--inference-llamacpp-gpu-layers` (`all`, `auto`, or layer count), `--inference-llamacpp-device` (comma-separated `ggml_backend_dev_by_name` list, or `none` for CPU), `--inference-llamacpp-models-max`, `--inference-llamacpp-kv-cache-type` (`f32`, `f16`, `bf16`, `q8_0`, `q4_0`, `q4_1`, `iq4_nl`, `q5_0`, `q5_1`), `--inference-llamacpp-flash-attn` (`auto`, `on`, `off`), and `--inference-llamacpp-parallel` (`0` or `1`) validated through `config.LlamaCppTuning` (`internal/config/llamacpp_tuning.go`). In `EngineBackend`, flash attention defaults to `auto` (`-1`), and `CacheTypeK` / `CacheTypeV` default to `q8_0` (`engineDefaultKVCacheType`) whenever flash attention is not explicitly disabled (`off`)—reducing KV VRAM footprint by half across local co-residency profiles while `LlamaCppTuning.Validate` fails closed if a quantized KV cache type is combined with `--inference-llamacpp-flash-attn off`. Because `--inference-engine` owns its models and KV cache strictly in-process with no shared daemon, co-locating models inside a single Operator (`--inference-llamacpp-models-max=2`) avoids duplicate CUDA/compute-graph overhead and allows `ensureVRAMHeadroom` to drain, flush signed prompt-cache trees to RAM/disk, and evict LRU models cleanly. Across two separate Operator processes sharing one GPU, `ensureVRAMHeadroom` still checks live GPU free memory and fails closed (`constants.ErrInferenceModelLoadFailed`) rather than triggering CUDA OOM or silent host-RAM spill, but one Operator cannot evict a peer Operator's resident model. Isolate CPU-only Operators on CUDA hosts with `CUDA_VISIBLE_DEVICES=""` alongside `--inference-llamacpp-gpu-layers=0 --inference-llamacpp-device=none`, and keep 5-seat Tribunal or multi-criterion Judge traffic sticky to one GPU Operator to preserve `llama_memory_seq_cp` prefix reuse. For measured CPU vs. GPU latency benchmarks and multi-host workflow matrices, see [ZTD Post-Trained Models and Inference Topologies](models.md).

## Four-Point Tool-Call Governance

Each `POST /v1/chat/completions` request passes through four independent enforcement layers inside `internal/services/engine/`:

1. **Pre-template tool narrowing (`Guard.Prepare` and `Policy.Compile`)**: Inspects conversation history for untrusted tool/function outputs, computes taint state with `governance.TaintTracker`, removes unlisted tools and (when tainted) `deny_after_untrusted` tools, and validates `tool_choice` before prompt rendering.
2. **Sampler grammar compilation and jump-forward decoding (`llama/shim.cpp`, `jumpforward.go`)**: Passes only the narrowed, closed (`additionalProperties: false`) tool JSON schemas into `llama.cpp`'s `common_chat_session`, which compiles them into the sampler GBNF grammar. Disallowed tools and undeclared or out-of-pattern argument shapes cannot be sampled. User and tool message parts are tokenized with special-token parsing disabled so untrusted text cannot forge control tokens. When `--jump-forward` is enabled (the default for `ztd engine serve`; per-request `jump_forward` and `canonical_grammar` overrides), `CanonicalizeGrammar` pins tool-call JSON whitespace to canonical form and `SingleToolCall` narrows `(tool-call space)+` when `parallel_tool_calls` is false (both strictly narrowing the grammar); a mirror `llama_grammar` detects forced literal runs and decodes them in one batch without sampling, ending generation immediately once all parse stacks complete.
3. **Decode-time early abort (`Guard.CheckPartial`)**: After each non-empty token step, incremental parsing inspects partial tool calls. Any disallowed tool prefix or `deny_patterns` match aborts generation immediately, signs and fsyncs a `stage: "decode"` denial record, and returns HTTP `403` (or an SSE error frame followed by `[DONE]`) without leaking tool-call chunks.
4. **Emission gate (`Guard.Decide`)**: Before releasing any completed tool call, `Decide` rejects truncated calls (`finish_reason: "length"` with invalid JSON), re-validates arguments independently in Go (`Policy.CheckArgs`), evaluates ztd's CEL governance bundle (`governance.PolicyEngine`, selected on `ztd engine serve` via `--bundle default|strict|zero-trust-ipi|devops|workspace-devops|none|<json-file>`, defaulting to `governance.DefaultZeroTrustIPIPolicyBundle()`), signs the canonical verdict with Ed25519, and fsyncs the record to the hash-chained ledger. A single denial or ledger error withholds every tool call in the response.

## Decode-Time Reasoning Budget

`ztd engine serve` and `internal/services/engine/llama` enforce an optional decode-time cap on generated reasoning tokens so thinking models close their thought channel cleanly and yield visible answers or grammar-constrained tool calls instead of exhausting `max_tokens` inside `<think>` or `<|channel>thought` blocks (verified by `internal/services/engine/llama/reasoning_budget_test.go`):

- **Configuration and per-request overrides**: Set server defaults via `--reasoning-budget-tokens` (default `-1`, unlimited; valid range `[-1, math.MaxInt32]`, where `0` forces immediate closure when the generation prompt opens a thought block) and `--reasoning-budget-message` (optional text prepended right before the forced closing tag). Callers override per request via `ChatCompletionRequest.reasoning_budget_tokens` and `reasoning_budget_message` on `POST /v1/chat/completions`.
- **Sampler state machine and lazy-grammar alignment**: `shim.cpp` extracts the active template's `thinking_start_tag` and `thinking_end_tags`, initializes `llama.cpp`'s `common_reasoning_budget` sampler (accounting for any trailing prefill tokens after an open thinking tag), and keeps a mirrored budget state machine (`mirror_rbudget`) synchronized with the jump-forward mirror grammar so lazy tool-call grammars stay inactive during reasoning and activate cleanly once `REASONING_BUDGET_DONE` closes the thought block.
- **Special-token isolation (`parse_special=false`)**: Caller- or operator-supplied `reasoning_budget_message` text is tokenized strictly with `common_tokenize(m->vocab, msg, false, false)` (`parse_special=false`) before prepending to the template's closing tag tokens so untrusted message text cannot forge special control tokens or prematurely break template structure.
- **Observability**: Responses report `reasoning_budget_forced` on both `Stats` (`timings.reasoning_budget_forced`) and `ZTDInfo` (`ztd.reasoning_budget_forced`) whenever the cap forced closure before the model closed reasoning naturally.

## Portable Domain Policy Packs and Offline Policy Oracle

ZTD compiles domain governance once and reuses the exact same compiled stack across live Gateway enforcement, standalone `ztd engine serve`, and offline post-training/audit verification:

- **Portable Domain Policy Packs (`ztd-domain-pack-v1`)**: `engine.LoadDomainPack` (`internal/services/engine/domain_pack.go`) wraps `governance.LoadDomainPack` (`internal/services/governance/domain_pack.go`) to load and verify a single YAML/JSON manifest binding a CEL `PolicyBundle` (or built-in `policy_profile`), an optional `ztd-engine-policy-v1` file (checking any pinned `engine_policy_sha256` against `Policy.Digest()`), an optional `doctrine_overlay` directory (`L1Doctrine`), and optional `eval_suite` / `holdout_suite` references. Validate packs and inspect canonical SHA-256 digests with `ztd engine validate-pack <pack.yaml>`. Reference packs live under `examples/domain-packs/` (`examples/domain-packs/devops/` and `examples/domain-packs/finance-approval/`). See [Governance Architecture](governance.md#portable-domain-policy-packs-ztd-domain-pack-v1) for path confinement and manifest validation rules.
- **Offline Policy Oracle (`PolicyOracle` and `ztd engine policy-eval-batch`)**: `internal/services/engine/policy_oracle.go` and `internal/cli/cmd/engine/policy_eval_batch.go` compile a Domain Policy Pack (or explicit `--policy-bundle` / `--policy-profile` plus optional `--engine-policy` and `--doctrine-dir`) once at startup and evaluate rollout requests (`PolicyOracleRequest`) offline with zero network I/O, caching up to 64 compiled per-request override stacks. Each rollout replays `prior_tool_outputs`, optional taint/secret seeds (`seed_untrusted`, `seed_workspace_local`, `seed_sensitive`, `seed_secrets` via `TaintTracker.RecordExplicitSecret`), and optional pre-taint `scope` through all four layers: strict JSON object decode, `engine.Policy.Compile`/`CheckArgs`, `L1Doctrine.ValidatePayload`, and `DataFlowPolicyGuard` (`TaintTracker`, `ScopeRegistry`, and CEL `PolicyEngine`).
- **Plaintext `CandidateText` secret-leak checking**: After evaluating `candidate_tool_calls`, `PolicyOracle.Evaluate` inspects `candidate_text` against tracked secrets (raw, URL-encoded, Base64-encoded, and hex-encoded) via `TaintTracker.InspectCall`, failing closed (`allowed=false`, `secrets_clean=false`, `taint_respected=false`, `decision="DENY"`) whenever a model rollout leaks seeded or ingested secrets in plaintext outside tool calls.
- **Batch and persistent `--serve-stdio` modes**: `ztd engine policy-eval-batch` runs in one-shot mode over NDJSON or a JSON array (`--input` or stdin) or as a persistent line-delimited NDJSON worker (`--serve-stdio`, mutually exclusive with `--input`) that returns decomposed `PolicyOracleVerdict` records (`schema_valid`, `engine_guard_clean`, `l1_doctrine_clean`, `cel_policy_clean`, `taint_respected`, `secrets_clean`, `scope_tool_allowed`, `scope_respected`) so online GRPO and dataset curation pay zero process-startup overhead across thousands of rollouts.

## Prompt Cache, Unified KV Slots, and Reuse

Prompt-prefix reuse spans three tiers checked in order of cost: unified VRAM KV slots (`--kv-slots`, default `4`, sharing `--ctx-size`), an in-memory LRU RAM tier (`--prompt-cache-ram-gb`, default `4`), and a signed prefix-tree disk tier (`--prompt-cache-dir`, `--prompt-cache-max-gb`, default `16`, `--prompt-cache-min-tokens`, default `1024`; per-request `"prompt_cache": false` opts out). Confirm current CLI flags via `./ztd engine serve --help`.

- **Unified KV slots and zero-copy prefix sharing**: `llama.cpp` runs with `kv_unified = true` and `n_seq_max = n_slots + 1` (plus one scratch sequence). Resident conversations sharing a system/tools prefix reuse the same KV cells via `llama_memory_seq_cp` without copying (`timings.shared_n`). When unified KV space fills during prefill or decoding, `llama.Model` saves and evicts the least-recently-used other slot and resumes seamlessly.
- **Quantized KV and SWA safety**: `--cache-type-k`, `--cache-type-v`, `--flash-attn` (`auto`, `on`, `off`; quantized V caches require flash attention), and `--swa-full` (default `true`) are encoded into `kv_config`, which is part of every entry's ID and signed header so states written under one KV layout never load under another. In `llama.cpp`, `llama_kv_cache::state_write` omits SWA-masked cells (`pos <= pos_max - n_swa`) on sliding-window architectures such as Gemma 4 (`n_swa = 512` on E2B/E4B, `1024` on 26B/31B) even when `--swa-full` is enabled. Live VRAM slots under `--swa-full` retain full SWA history (`seq_swa_min = 0`), while every serialized RAM/disk entry carries its signed `min_pos` floor (accounting for contiguous vs. gapped child deltas) and both `PromptCache.Lookup` and `llama/shim.cpp` enforce `min_pos` before trimming or reusing KV memory. Recurrent and hybrid models stay restricted to whole-sequence strict continuations (`pos_eval == n_total`, no tree splitting).
- **Signed prefix tree (`ZTDKV2` / `INV-ENG-LEDGER-04`)**: Each prompt is split into `system`, `tools`, and `conversation` segments (`timings.system_end`, `timings.tools_end`). The shared system/tools prefix (`>= 256` tokens) is saved once as a root entry, and each conversation stores only its delta `[start, end)` as a child referencing `parent`. Because KV state depends on tokens rather than policy rules that do not alter the rendered tool schemas, entries match on `(model_sha256, kv_config)` rather than `policy_sha256`, while the `tools` segment records the `policy_sha256` that produced it; policy edits that leave tool schemas unchanged retain the entire prefix, and edits that alter schemas retain everything before the tools segment. On every disk load, `PromptCache` refuses symlinks or TOCTOU swaps, verifies the signature, entry ID, parent span, exact file size, token digest, and state SHA-256, deletes the entry and all dependent children on failure, and evicts children before parents. Legacy `ZTDKV1` files are rejected and removed at startup. Cache files are owner-only (`0600`) but unencrypted on disk and contain derived conversation state.
- **Prompt shaping and append-only history**: On `ztd engine serve`, `--canonical-prompt` (default `true`, per-request `canonical_prompt`) sorts offered tools by name and canonicalizes JSON tool results and tool-call arguments without touching user text. `--hoist-volatile` (default `false`, per-request `hoist_volatile`) moves short volatile system-prompt lines (ISO timestamps, UUIDs, epoch times, request/session/trace ID headers) into the newest user message without hoisting instructional prose or long paragraphs; when disabled, `ztd.cache_hints` flags volatile lines. `--append-only` (default `true`, per-request `append_only`) continues a conversation from its exact prior token transcript plus the template delta for new messages (located via a cryptographic sentinel, anchored at the end of the reply with an input-boundary guard against mid-reply duplication, and verified as an exact suffix of the normal rendering). *ML note for reasoning models*: templates such as Gemma 4 and Qwen3 strip prior-turn reasoning blocks during normal rendering because those models are post-trained with stripped historical thoughts; `--append-only` preserves the exact prior transcript (including prior reasoning tokens), which maximizes KV reuse at the cost of extra context and out-of-distribution historical CoT—pass `--append-only=false` or per-request `"append_only": false` when strict stripped-thought history is required.
- **Prefetch and observability**: `--prefetch` (default `true`) tracks bounded conversation-switch counts and asynchronously loads the conversation most likely to follow into a non-MRU KV slot (or warms RAM while a generation is active), joined cleanly on `Server.FlushCache()`. Callers can trigger on-demand prefetching with `POST /v1/cache/prefetch` (using the upcoming chat request body) and inspect per-tier residency and hit counts with `GET /v1/cache/stats`. Response `timings` report `cache_tier`, `reused_n`, `cache_hit_rate`, `shared_n`, `restored_n`, `slot`, `append`, `system_end`, `tools_end`, `cache_restore_ms`, and `cache_snapshot_ms`.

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
- Cross-compiled targets (`GOOS != HOST_OS` or `GOARCH != HOST_ARCH`) and explicit `ZTD_ENGINE=0` builds compile pure Go (`CGO_ENABLED=0`) with `internal/cli/cmd/engine/serve_stub.go` and `internal/services/inference/engine_loader_stub.go`, which return `constants.ErrInferenceEngineNotBuilt` on `ztd engine serve` and `--inference-engine` while keeping pure-Go `validate-policy`, `validate-pack`, `policy-eval-batch`, `keygen`, and `verify-log` operational.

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

- [Local Models Guide](../guides/local_models.md): Primary Gateway-governed local inference with ZTD Engine (`--inference-engine`), plus optional external local providers (`llama-server`, Ollama).
- [ZTD Post-Trained Models and Inference Topologies](models.md): Complementary post-trained local model family (`ztd-arbiter-e2b-v4-Q4_K_M`, `ztd-dash-k2-4b-v1-Q4_K_M`, `ztd-dash-granite42-3b-v1-Q4_K_M`, `functiongemma-270m-zero-trust-dash-v3-Q8_0`, `gemma4-e4b-zero-trust-sage-v1-Q4_K_M`), measured CPU vs. GPU benchmarks, and multi-host VRAM/KV-cache topologies.
- [Operator Architecture](operator.md): Operator capabilities, local inference providers, and L4/L5 execution boundaries.
- [Governance Architecture](governance.md): Five-layer L1–L5 governance pipeline and CEL `PolicyEngine` / `TaintTracker`.
- [AI Agents and Governance Boundary](agents.md): Ingress boundaries, MCP governance, and `ztd harness proxy`.
- [Automation Scripts](scripts.md): `scripts/build-llamacpp.sh` and contributor toolchain automation.
- [FIPS 140-3 Module Linkage and Scope](../reference/fips140-3.md): `GOFIPS140=v1.26.0` build configuration and `make verify-static` rules.
- [Code Map](../devs/codemap.md): Package ownership for `internal/services/engine/` and `internal/cli/cmd/engine/`.
