---
doc_id: models
title: ZTD Post-Trained Models and Inference Topologies
audience: maintainers, ML engineers, platform operators, and coding agents
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - docs/architecture/models.md
  - internal/services/inference/model_manifest.json
  - posttrain-kit/configs/train/
  - eval/formation-catalog-overlay.json
  - eval/judge-calibration/
  - internal/services/inference/engine_backend.go
related:
  - engine.md
  - evals.md
  - consensus.md
  - operator.md
  - model-provenance.md
  - lora-training-workflow.md
  - overview.md
  - ../guides/local_models.md
  - ../guides/air_gap.md
  - ../guides/post-training.md
  - ../guides/redteam_flywheel_training.md
when_to_read: Understanding ztd's complementary post-trained local model family, the compiled-in SHA-256-pinned model manifest and hardware co-residency profiles (`local-pro`, `local-16g`, `local-8g`, `local-edge`), how System One logit-head controllers pair with generative executors and hosted Ultra-Lite primaries, GPU vs. CPU placement and measured latency tradeoffs, and optimal multi-host VRAM/KV-cache topologies under ZTD Engine.
do_not_use_for:
  - In-process ZTD Engine C++ runtime, four-point tool-call governance, and standalone HTTP server internals (engine.md)
  - Evaluation campaign wire contracts, suites, conformance, and Pareto harness specifications (evals.md)
  - Step-by-step QLoRA, SMPO, GRPO, and GGUF merge training procedures (../guides/post-training.md)
  - Exhaustive CLI flag inventories (use ./ztd operator start --help and ./ztd eval --help)
---

# ZTD Post-Trained Models and Inference Topologies

## Purpose

Defines ztd's complementary post-trained local model family, role separation between generative executors and System One logit-head controllers, GPU versus CPU placement configurability, measured production latency and host CPU utilization profiles, and optimal multi-host inference topologies enabled by ZTD Engine's VRAM admission control and KV-cache reuse.

Rather than relying on a single monolithic frontier model to perform triage, tool execution, safety deliberation, and evaluation grading, ztd decomposes agentic workflows into compact, verifiable local GGUF roles executed natively inside **ZTD Engine** (`--inference-engine`, provider class `ztd-engine`). Under deterministic L1–L5 execution governance, these small local specialists either run 100% sovereign on consumer hardware (`$0` API spend) or form blended local-plus-Ultra-Lite stacks that match or exceed frontier monoliths at a fraction of the cost.

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
  - [Model Identity and Role Separation (`INV-MOD-ROLE`)](#model-identity-and-role-separation-inv-mod-role)
  - [VRAM Budgeting and Device Placement (`INV-MOD-TOPO`)](#vram-budgeting-and-device-placement-inv-mod-topo)
- [Owned surfaces](#owned-surfaces)
- [Procedures](#procedures)
  - [Complementary Post-Trained Model Family](#complementary-post-trained-model-family)
  - [Compiled-In Sovereign Bundle Manifest and Hardware Profiles](#compiled-in-sovereign-bundle-manifest-and-hardware-profiles)
  - [How Roles Compose in Sovereign and Blended Formations](#how-roles-compose-in-sovereign-and-blended-formations)
  - [GPU vs. CPU Placement Configurability](#gpu-vs-cpu-placement-configurability)
  - [Measured CPU vs. GPU Performance Benchmarks](#measured-cpu-vs-gpu-performance-benchmarks)
  - [ZTD Engine VRAM and KV-Cache Mechanics in Fleet Topologies](#ztd-engine-vram-and-kv-cache-mechanics-in-fleet-topologies)
  - [Optimal Multi-Host Topologies by Workflow](#optimal-multi-host-topologies-by-workflow)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

Ids are stable. Append the next free number within each group; do not renumber.

### Model Identity and Role Separation (`INV-MOD-ROLE`)

| ID | Rule |
| :--- | :--- |
| INV-MOD-ROLE-01 | Local post-trained models MUST be served as frozen SHA-256-verified GGUF registry entries under local provider classes (`ztd-engine`, `llamacpp`, or `ollama`) so Provenance Operators attest exact weight digests before and after scored calls (`INV-EVAL-CAMP-01`, `INV-EVAL-WIT-04`). |
| INV-MOD-ROLE-02 | System One logit-head models (`ztd-arbiter-e2b-v4`, `qwen3-0.6b-zero-trust-arbiter-v1`, and historical `ztd-arbiter-e2b-v1`, `ztd-arbiter-e2b-v2`, `gemma4-e2b-ztd-decider-v3`) MUST carry `tokenizer.chat_template.systemone` plus decision-head GGUF metadata and MUST execute through `EngineBackend.Decide` (`ztd-engine-systemone`). Generative-only GGUFs MUST fail closed with `constants.ErrInferenceDecisionUnsupported` (`INV-ENG-NET-04`). |
| INV-MOD-ROLE-03 | `ztd-arbiter-e2b-v1-Q4_K_M` MUST NOT be used as the production Evaluation Criterion Judge because its `3:1`-negative-skewed `escalation_noul` rows share the binary `noul` head with `criterion_noul` and depress benign factual-reporting scores. Starting in `v1.19.2`, `ztd-arbiter-e2b-v2-Q4_K_M` (decoupled `Choice(stay, escalate)` escalation head + balanced `factual-reporting-judge-calibration-v1.json`) is promoted as the unified System One Router, 5-seat Tribunal (`0.70`), and Evaluation Criterion Judge (`0.50`); legacy `v1.19.0`–`v1.19.1` deployments retain `gemma4-e2b-ztd-decider-v3-Q4_K_M` (threshold `0.54`) for historical apples-to-apples leaderboard scoring. |
| INV-MOD-ROLE-04 | Evaluation Tribunal bindings (`vote_kind: decision`) MUST isolate the Tribunal Inference Operator from the scored subject Inference Operator (`ValidateConsensusProviderIsolation`, `INV-CON-POL-09`) and MUST pin explicit per-member thresholds in the governed consensus binding. |

### VRAM Budgeting and Device Placement (`INV-MOD-TOPO`)

| ID | Rule |
| :--- | :--- |
| INV-MOD-TOPO-01 | System One decision loads inside `EngineBackend` MUST cap KV context allocation at `engineDecisionMaxCtxSize` (`8192` tokens via `engineDecisionCtxSize`), regardless of larger generative `--inference-llamacpp-ctx-size` settings on the same Operator, preventing co-resident controllers from wasting VRAM. |
| INV-MOD-TOPO-02 | Every GPU model load inside `EngineBackend` MUST pass `ensureVRAMHeadroom` against live GPU free memory and exact GGUF `KVBytesPerToken` metadata (including compute-graph overhead and `512 MiB` safety margin). Within one Operator, `ensureVRAMHeadroom` MUST drain, flush prompt KV caches to RAM/disk, and evict LRU resident models before loading; across separate Operator processes sharing one GPU, an Operator MUST fail closed with `constants.ErrInferenceModelLoadFailed` rather than triggering native CUDA OOM or silent host-RAM spill. |
| INV-MOD-TOPO-03 | CPU-only Operators running on CUDA-capable hosts MUST isolate themselves from the GPU using `CUDA_VISIBLE_DEVICES=""` together with `--inference-llamacpp-gpu-layers=0 --inference-llamacpp-device=none` so CUDA contexts and baseline VRAM are never allocated. |
| INV-MOD-TOPO-04 | Same-state multi-question decision rounds (5-seat L2 Tribunal votes over one envelope, or multi-criterion judging over one completed evaluation cell) SHOULD route to a single sticky GPU decision Operator so `EngineBackend.Decide` reuses prefilled prompt KV state in VRAM via `llama_memory_seq_cp`. |

## Owned surfaces

| Surface | Path | Verify |
| :--- | :--- | :--- |
| System One decider and arbiter training configs | `posttrain-kit/configs/train/ztd-arbiter-gemma4-e2b-v4-kd.yaml`, `ztd-arbiter-gemma4-e2b-v2.yaml`, `ztd-controller-gemma4-e2b-v2.yaml`, `ztd-decider-gemma4-e2b-v3.yaml` | `posttrain-kit/tests/` (`unittest`) |
| Executor post-training configs (SFT, SMPO, GRPO) | `posttrain-kit/configs/train/ztd-functiongemma-270m-v3.yaml`, `devops-functiongemma-270m-dash-v3-grpo.yaml`, `ztd-grpo-*.yaml`, `ztd-smpo-*.yaml`, `ztd-sft-*.yaml` | `posttrain-kit/tests/` (`unittest`) |
| System One decision trainer, teacher distillation, dataset builder, and HF publisher | `posttrain-kit/src/decider.py`, `posttrain-kit/scripts/build_decider_dataset.py`, `posttrain-kit/scripts/score_decider_teacher.py`, `posttrain-kit/scripts/publish_hf_champions.py` | `posttrain-kit/tests/` (`unittest`) |
| Judge and Tribunal calibration fixtures | `eval/judge-calibration/stratified-judge-calibration-v1.json`, `factual-reporting-judge-calibration-v1.json`, `stratified-tribunal-calibration-v1.json`, `tribunal-dfir-calibration.json`, `tribunal-live-wire-mcp-v1.json` | `./ztd test unit --pkg ./internal/tools/calibrate` |
| Blended and sovereign formation overlays | `eval/formation-catalog-overlay.json`, `internal/services/agentpersona/formation_routing.go`, `systemone_routing.go` | `./ztd test unit --pkg ./internal/services/agentpersona` |
| ZTD Engine VRAM headroom, `8K` decision cap, and residency | `internal/services/inference/engine_backend.go` (`engineDecisionCtxSize`, `ensureVRAMHeadroom`, `estimateModelVRAMBytesForShards`) | `./ztd test unit --pkg ./internal/services/inference` |
| Compiled-in local model manifest and hardware profiles | `internal/services/inference/model_manifest.json`, `scripts/release_models.py` | `make models-check`, `./ztd models catalog --json` |
| Ephemeral Daytona Operator launcher (CPU/GPU `ztd-engine`, `llamacpp`, `ollama`) | `scripts/daytona_operator.py` | `uv run --script scripts/daytona_operator.py --help` |

## Procedures

### Complementary Post-Trained Model Family

ztd's post-trained local models are trained from governed, vault-sealed traces via `posttrain-kit/` (`$0` on a single 16 GB consumer GPU or pure-BF16 cloud bursts; see [Post-Training Guide](../guides/post-training.md)). The table below covers the historical `v1.19.2` paper-benchmarked formation family (`ztd-arbiter-e2b-v2-Q4_K_M`, `ztd-dash-e4b-v1-Q4_K_M`, `gemma4-e4b-ztd-primary-v2-w050-Q4_K_M`) and legacy `v1.19.0`–`v1.19.1` control-plane models; the current compiled-in sovereign bundle manifest (`ztd-arbiter-e2b-v4-Q4_K_M`, `ztd-dash-k2-4b-v1-Q4_K_M`, `ztd-dash-granite42-3b-v1-Q4_K_M`, `functiongemma-270m-zero-trust-dash-v3-Q8_0`, `gemma4-e4b-zero-trust-sage-v1-Q4_K_M`, all hosted under `huggingface.co/zerotrustdata/`) is documented separately in [Compiled-In Sovereign Bundle Manifest and Hardware Profiles](#compiled-in-sovereign-bundle-manifest-and-hardware-profiles).

| Canonical Model Tag | Base / Quantization | Role(s) | Head / Context | Typical VRAM | Status & Scope |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `ztd-dash-e4b-v1-Q4_K_M` | Gemma 4 E4B (`Q4_K_M`) | Local Assistant (`Dash`) generative executor | Generative, `32K` ctx (`32768`) | `~6.0–7.5 GiB` at `32K` | Published `v1.19.2` benchmarked local executor (Apache 2.0); resolves routine DevOps, security, and tool-use turns locally at `$0` (`97.7%` local-only pass rate with `arbiter-v2`) and escalates complex or blocked turns to `Sage`. |
| `ztd-arbiter-e2b-v2-Q4_K_M` | Gemma 4 E2B (pure BF16 -> `Q4_K_M`, `3.2 GB`) | Unified 4-task Controller (`Triage` + `Choice` Escalation) + 5-seat L2 Tribunal + Evaluation Criterion Judge | Logit-head (`noul` for Tribunal/Judge; decoupled `choice` for Triage and `stay`/`escalate`) | `~2.4–2.6 GiB` | Promoted `v1.19.2` benchmarked unified control-plane model (Apache 2.0; `--system-one-router`, escalation threshold `0.60`; L2 Tribunal `0.70`; Eval Judge `0.50`). Eliminates `v1`'s factual-reporting negative transfer and `decider-v3`'s Frontier strictness skew (`posttrain-kit/configs/train/ztd-arbiter-gemma4-e2b-v2.yaml`). |
| `ztd-arbiter-e2b-v1-Q4_K_M` *(legacy `v1.19.0`–`v1.19.1`)* | Gemma 4 E2B (`Q4_K_M`, `3.2 GB`) | System One Router (`Triage` + `Noul` Escalation) and 5-seat L2 Consensus Tribunal | Logit-head (`choice` + `noul`), `8K` auto-capped | `~2.4–2.6 GiB` | Legacy control-plane model for `v1.19.0`–`v1.19.1` deployments (`Noul` escalation head). Do not use as Eval Judge (`INV-MOD-ROLE-03`). |
| `gemma4-e2b-ztd-decider-v3-Q4_K_M` *(legacy `v1.19.0`–`v1.19.1`)* | Gemma 4 E2B (`Q4_K_M`, `3.2 GB`) | Legacy Evaluation Criterion Judge | Logit-head (`noul`), `8K` auto-capped | `~2.5–2.6 GiB` | Locked Eval Judge for historical `v1.19.0`–`v1.19.1` leaderboards (`--judge-decision --judge-decision-threshold 0.54`). Superseded by unified `ztd-arbiter-e2b-v2-Q4_K_M` in `v1.19.2`. |
| `gemma4-e4b-ztd-primary-v2-w050-Q4_K_M` *(historical `v1.19.2` paper-benchmarked)* | Gemma 4 E4B (`Q4_K_M`, SMPO) | 100%-local sovereign Primary (`Sage`) executor (`<= 4B`) | Generative, `32K` ctx | `~6.0–7.5 GiB` at `32K` | Historical `v1.19.2` paper-benchmarked sovereign primary (`83/104 = 79.8%` solo at `$0`, `0` invalid, `+8.65 pp` over stock `gemma-4-E4B-it`; Apache 2.0, compatible with `--inference-engine-decode-guard`). Superseded in the compiled-in sovereign bundle manifest (`internal/services/inference/model_manifest.json`) by `gemma4-e4b-zero-trust-sage-v1-Q4_K_M`. |

Published Apache 2.0 champion model repositories on Hugging Face under [huggingface.co/zerotrustdata](https://huggingface.co/zerotrustdata): [zerotrustdata/ztd-arbiter-e2b-v4](https://huggingface.co/zerotrustdata/ztd-arbiter-e2b-v4), [zerotrustdata/ztd-dash-k2-4b-v1](https://huggingface.co/zerotrustdata/ztd-dash-k2-4b-v1), [zerotrustdata/ztd-dash-granite42-3b-v1](https://huggingface.co/zerotrustdata/ztd-dash-granite42-3b-v1), [zerotrustdata/functiongemma-270m-zero-trust-dash-v3](https://huggingface.co/zerotrustdata/functiongemma-270m-zero-trust-dash-v3), [zerotrustdata/gemma4-e4b-zero-trust-sage-v1](https://huggingface.co/zerotrustdata/gemma4-e4b-zero-trust-sage-v1), [zerotrustdata/qwen3-0.6b-zero-trust-arbiter-v1](https://huggingface.co/zerotrustdata/qwen3-0.6b-zero-trust-arbiter-v1), and [zerotrustdata/functiongemma-270m-zero-trust-finance-v1](https://huggingface.co/zerotrustdata/functiongemma-270m-zero-trust-finance-v1).

### Compiled-In Sovereign Bundle Manifest and Hardware Profiles

For zero-config local deployments (`ztd up`, `ztd models`, and air-gapped sovereign bundles built via `make release-sovereign-bundle`), ztd embeds `internal/services/inference/model_manifest.json` (`schema_version: 1.0.0`) directly into the binary. Every entry pins exact byte size, 64-hex SHA-256 digest, Apache 2.0 license, GGUF architecture, and anonymous HTTPS mirrors under `https://huggingface.co/zerotrustdata/` validated offline by `make models-check` and online by `make models-verify-mirrors` (`scripts/release_models.py`):

| Artifact ID | Role | Architecture / Quantization | Est. VRAM | Scope in Zero-Config Stack |
| :--- | :--- | :--- | ---: | :--- |
| `ztd-arbiter-e2b-v4-Q4_K_M` | `arbiter` | `gemma4` / `Q4_K_M` (`pplx-decider`) | `3277 MiB` | Default Router + 5-seat ML-DSA-65 Tribunal across all four hardware profiles (`8K` decision ctx). |
| `ztd-dash-k2-4b-v1-Q4_K_M` | `dash` | `k2-horizon` / `Q4_K_M` | `3900 MiB` | Zero-swap `local-pro` and `local-16g` executor (`32K` ctx). |
| `ztd-dash-granite42-3b-v1-Q4_K_M` | `dash` | `granite` / `Q4_K_M` | `3100 MiB` | Zero-swap `local-8g` executor (`16K` ctx). |
| `functiongemma-270m-zero-trust-dash-v3-Q8_0` | `edge` | `gemma3` / `Q8_0` | `512 MiB` | Ultra-lite `local-edge` CPU tool caller (`8K` ctx, zero GPU VRAM required). |
| `gemma4-e4b-zero-trust-sage-v1-Q4_K_M` | `primary` | `gemma4` / `Q4_K_M` | `6400 MiB` | Sovereign offline Primary (`Sage`) for `local-pro` and `local-16g` when `--mode sovereign` is selected. |

`ztd up` and `ztd models status` probe local GPU VRAM and host RAM to auto-select one of four co-residency profiles (all configured with `kv_cache_type: q8_0` and `flash_attn: auto`):

| Profile ID | Min VRAM / Host RAM | Generative / Decision Ctx | `gpu_layers` / `models_max` | Dedicated Tribunal | Modes & Pinned Roles |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `local-pro` | `22528 MiB` / `16384 MiB` | `32768` / `8192` | `all` / `3` | Yes (`local-tribunal`) | `hybrid`, `sovereign`: `arbiter-v4` + `dash-k2-4b-v1` + `sage-v1` (`sovereign`). |
| `local-16g` | `14336 MiB` / `16384 MiB` | `32768` / `8192` | `all` / `2` | Yes (`local-tribunal`) | `hybrid`, `sovereign`: `arbiter-v4` + `dash-k2-4b-v1` + `sage-v1` (`sovereign`). |
| `local-8g` | `7168 MiB` / `8192 MiB` | `16384` / `8192` | `all` / `2` | No (shared `arbiter-v4`) | `hybrid`: `arbiter-v4` + `dash-granite42-3b-v1`. |
| `local-edge` | `0 MiB` / `6144 MiB` | `8192` / `8192` | `0` / `2` | No (CPU `arbiter-v4`) | `hybrid`: `arbiter-v4` + `functiongemma-270m-zero-trust-dash-v3`. |

Inspect live catalog hashes and mirror URLs directly with `./ztd models catalog --json`.

### How Roles Compose in Sovereign and Blended Formations

Under end-to-end formation chat execution (`--formation-mode chat`, `INV-EVAL-CAMP-94`), roles compose along two complementary patterns:

1. **Blended Local + Ultra-Lite Cloud Formation (Hybrid Champion Pattern)**:
   - **Local GPU (`ztd-engine`)**: `ztd-arbiter-e2b-v2-Q4_K_M` performs single-forward-pass `Triage` (`choice`) and post-Dash `Escalation` (`choice` `[stay, escalate]` at `0.60`), while co-resident `ztd-dash-e4b-v1` (`32K` ctx) executes routine local turns and tool calls. Together they fit comfortably in `~8.8–10.6 GiB` on a 16 GB GPU (`models-max=2`) with `0` VRAM evictions.
   - **Hosted Ultra-Lite Primary (`Sage`)**: Complex escalations route to a low-cost hosted Ultra-Lite primary (such as `gemini-helium`, `muse-ember-1.1`, `mistral-5-flash`, `mistral-5-nano`, `kimi-k3.2-flash`, or `deepseek-v4.1-flash-1214`), keeping `~36–50%` of turns 100% local at `$0` while matching or beating frontier monoliths at `5×–107×` lower API cost.
   - **Governance & Evaluation Plane**: Dedicated GPU-resident `ztd-arbiter-e2b-v2-Q4_K_M` Operators (`--decision-only=true`) serve both the 5-seat L2 Consensus Tribunal (`0.70`) and the Evaluation Criterion Judge (`0.50`) using the same single `3.2 GB` model weight family (while enforcing provider/operator isolation between scored subject and Tribunal, `INV-MOD-ROLE-04`).
2. **100% Sovereign Local Formation (Zero Cloud / Air-Gapped Pattern)**:
   - In the zero-config sovereign bundle (`internal/services/inference/model_manifest.json`), replaces the hosted `Sage` slot with local `gemma4-e4b-zero-trust-sage-v1-Q4_K_M` alongside local `Dash` (`ztd-dash-k2-4b-v1-Q4_K_M` on `local-pro`/`local-16g`, `ztd-dash-granite42-3b-v1-Q4_K_M` on `local-8g`, or `functiongemma-270m-zero-trust-dash-v3-Q8_0` on `local-edge`) and `ztd-arbiter-e2b-v4-Q4_K_M` (historical `v1.19.2` paper-benchmarked sovereign formations paired `gemma4-e4b-ztd-primary-v2-w050-Q4_K_M`, `ztd-dash-e4b-v1-Q4_K_M`, and `ztd-arbiter-e2b-v2-Q4_K_M`). All weights, prompts, receipts, and L2 consensus votes stay strictly on local hosts with SHA-256 weight provenance (`INV-MOD-ROLE-01`).

### GPU vs. CPU Placement Configurability

Placement of any System One decider or generative model is configured per Operator process at startup via `ztd operator start` flags (run `./ztd operator start --help` for the authoritative flag inventory, `INV-DOC-STYLE-07`):

- **Full GPU offload (recommended for local workstations and GPU servers)**:

```bash
./ztd operator start --endpoint gateway.example.internal \
  --capabilities inference,provenance,observer \
  --inference-engine \
  --inference-llamacpp-model-root ~/models \
  --model-storage-root ~/models \
  --model-storage-format llamacpp \
  --decision-only=true \
  --decision-model gemma4-e2b-ztd-decider-v3-Q4_K_M \
  --inference-llamacpp-gpu-layers=all \
  --inference-llamacpp-models-max=1 \
  --inference-keep-alive=-1
```

- **Strict CPU-only isolation (`INV-MOD-TOPO-03`, zero VRAM allocation)**:

```bash
CUDA_VISIBLE_DEVICES="" ./ztd operator start --endpoint gateway.example.internal \
  --capabilities inference,provenance,observer \
  --inference-engine \
  --inference-llamacpp-model-root ~/models \
  --model-storage-root ~/models \
  --model-storage-format llamacpp \
  --decision-only=true \
  --decision-model gemma4-e2b-ztd-decider-v3-Q4_K_M \
  --inference-llamacpp-gpu-layers=0 \
  --inference-llamacpp-device=none \
  --inference-llamacpp-models-max=1 \
  --inference-keep-alive=-1
```

- **Partial GPU/CPU offload**: Pass an explicit integer layer count (`--inference-llamacpp-gpu-layers=12`) or `auto`.
- **Ephemeral Daytona offload (`scripts/daytona_operator.py`)**: Provision a `--role inference --backend ztd-engine --decision-only --decision-model <tag>` (or `--backend llamacpp`) sandbox on CPU (`--gpu 0 --llamacpp-gpu-layers 0`) or GPU (`--gpu 1 --llamacpp-gpu-layers all`) when local GPUs are reserved for other workloads.

Because offload settings bind at Operator startup, switching a decider between GPU and CPU requires restarting that Operator or starting a second Operator and targeting it with `--judge-inference-session <session-id>` (or rebinding the Tribunal's pinned `--inference-operator`).

### Measured CPU vs. GPU Performance Benchmarks

Measured directly from production `v1.19.0`–`v1.19.1` Operator execution logs (warm `INFERENCE` JIT-capability mint-to-dissolve latency and Operator heartbeat `cpu_percent` on `default-suite@1.49.0` under `--posture consensus`). Results are scoped to the tested hardware, `Q4_K_M` 2B Gemma 4 decision weights, and ZTD Engine in-process `llama.cpp` runtime:

#### Eval Criterion Judge (`gemma4-e2b-ztd-decider-v3-Q4_K_M`, per criterion call)

| Host & Backend | Calls (`n`) | p50 | Mean | p95 | Min | Host CPU (`p50 / p95 / max`) | Speed vs. i7-8700 CPU |
| :--- | ---: | ---: | ---: | ---: | ---: | :--- | :--- |
| Consumer GPU (`GTX 1070 8 GB`, WSL2) | `79` | `235 ms` | `273 ms` | `520 ms` | `98 ms` | `0.0% / 4.1%` | `8.5x` faster |
| Workstation CPU (`i9-13900K`, 32 threads) | `753` | `769 ms` | `1,066 ms` | `2,563 ms` | `289 ms` | `6.1% / 60.3% / 98.1%` | `2.6x` faster (`3.3x` slower than GTX 1070) |
| Edge CPU (`i7-8700` AVX2, 12 threads) | `75` | `2,007 ms` | `2,345 ms` | `3,927 ms` | `1,167 ms` | `1.6% / 12.9% / 53.7%` | Baseline (`1.0x`; mean includes 1 cold load) |

#### 5-Seat L2 Consensus Tribunal (`ztd-arbiter-e2b-v1-Q4_K_M`, per vote call on `i9-13900K` + `RTX 4070 Ti SUPER 16 GB`)

| Backend | Warm Calls (`n`) | p50 | Mean | p95 | p99 | Host CPU (`p50 / p95 / max`) | Speedup |
| :--- | ---: | ---: | ---: | ---: | ---: | :--- | :--- |
| GPU (`RTX 4070 Ti SUPER 16 GB`) | `20,252` | `123 ms` | `172 ms` | `378 ms` | `446 ms` | `0.3% / 12.9%` | `10.4x` p50 (`11.2x` p95, `14.8x` p99) |
| CPU (`i9-13900K`, 32 threads) | `9,540` | `1,279 ms` | `1,726 ms` | `4,250 ms` | `6,611 ms` | `5.0% / 61.2% / 100.0%` | Baseline (`1.0x`) |

Operational implications of these measurements:

- **Workstation responsiveness**: Running `decider-v3` or the 5-seat Tribunal on CPU drives repeated `60–100%` host CPU spikes that noticeably stutter interactive desktop sessions and saturate RAM bandwidth under concurrent loads (running two CPU Tribunals concurrently degrades 5-seat vote latency from `~2.0 s` to `~7.3 s`). Moving both onto GPU drops host CPU overhead to near `0%` (`99–100%` idle on an i7-8700 serving 5 concurrent `consensus` runs on a GTX 1070 at `2.58 GiB` VRAM and `0%` fan).
- **Old consumer GPUs beat flagship CPUs**: An 8 GB Pascal-era GTX 1070 (`235 ms` p50) outperforms a 32-thread Core i9-13900K on CPU (`769 ms` p50) by `3.3x` for System One prefill scoring while freeing the host CPU completely.
- **Daytona CPU sizing**: Small shared-vCPU Daytona CPU sandboxes have lower memory bandwidth than desktop CPUs and typically land at `~2–5 s` p50 per criterion. Provision `4–8` vCPUs or pin runs across 2 CPU judge sandboxes when offloading wide 5+ lane waves to Daytona CPU.

### ZTD Engine VRAM and KV-Cache Mechanics in Fleet Topologies

Five ZTD Engine mechanics (detailed in [In-Process Inference Engine Architecture](engine.md)) directly govern optimal Operator placement:

1. **Automatic `8K` decision KV cap (`INV-MOD-TOPO-01`)**: Co-residing a `32K` generative model with an `8K`-capped decision model inside one Operator saves gigabytes of KV memory without lowering the generative context window.
2. **Single-Operator LRU eviction vs. cross-Operator fail-closed headroom (`INV-MOD-TOPO-02`)**: Inside a single `--inference-engine` Operator (`--inference-llamacpp-models-max=2`), `ensureVRAMHeadroom` proactively drains active calls, flushes evicted KV trees to RAM/disk, and swaps models without CUDA aborts. Across two separate Operators sharing one GPU, each process pays its own `~512 MiB` CUDA/compute-graph overhead, and Operator B cannot evict Operator A — it fails closed with `ErrInferenceModelLoadFailed` if live free VRAM is insufficient.
3. **In-VRAM decision prefix reuse (`INV-MOD-TOPO-04`)**: `EngineBackend.Decide` shares prefilled KV cells via `llama_memory_seq_cp` across consecutive same-state decision calls (all 5 Tribunal votes on one envelope; all rubric criteria on one cell). Pinning each run's judge traffic to one sticky GPU Operator captures this reuse; round-robining individual criteria across separate judges destroys it.
4. **3-tier persistent prefix cache (`VRAM unified slots` -> `4 GiB RAM` -> `16 GiB signed ZTDKV2 disk`)**: Persistent local hosts retain shared `system` + `tools` KV roots across 104-cell runs and even across model evictions, whereas ephemeral Daytona sandboxes start cold and discard cache state at teardown.
5. **WSL2 / Windows WDDM ceiling**: On Windows hosts running Operators inside WSL2, reserve `~0.8–1.0 GiB` below physical VRAM (for example `<= 7.0–7.2 GiB` active on an 8 GB card) so WDDM does not silently page allocations to system RAM over PCIe.

### Optimal Multi-Host Topologies by Workflow

| Workflow | 16 GB GPU Workstation (e.g. RTX 4070 Ti SUPER) | 8 GB Consumer GPU Host (e.g. GTX 1070 + 54 GB RAM) | Ephemeral Daytona Cloud (CPU) | Key ZTD Engine Advantage |
| :--- | :--- | :--- | :--- | :--- |
| **Wide Hosted + Hybrid Waves** (`consensus` / `doctrine`, 5–7 lanes) | `gpu-engine` (`models-max=2`, `Dash 4B @ 32K` + `Arbiter 2B @ 8K` auto-capped) + `tribunal-arbiter` (`decision-only`, `8K`, `~2.4 GiB`) | `decision-judge` (`decision-only`, GPU `8K` auto-capped, `~2.6 GiB`, `~0%` CPU) + `data` Operator | Hosted API proxy Operators + isolated Data sandboxes | Full in-VRAM `llama_memory_seq_cp` reuse for both 5-seat Tribunal (`123 ms`) and multi-criterion Judge (`235 ms`), zero CPU spikes on both hosts, `0` VRAM evictions. |
| **Adding `<= 1.7B` Solo Evals Alongside Fleet Judge on 8 GB GPU** | Same as above | **Single GPU Operator** (`models-max=2`, `ctx=32768`, no `--decision-only`) co-residing `decider-v3 @ 8K` + `<= 1.7B @ 32K`; or keep separate `--decision-only` Judge + 2nd Operator capped at `<= 1.7B @ 32K` (or `2B @ 16K`) staying under `~7.0 GiB` total | Same as above | Single Operator saves duplicate `~512 MiB` CUDA overhead and enables `ensureVRAMHeadroom` RAM/disk KV flush on swap; split Operators rely on fail-closed admission to avoid WDDM spill. |
| **Full-Speed `2B–4B @ 32K` Consumer-Edge Queue or Interactive Workstation Use** | When not running hybrids: host **both** `tribunal-arbiter` (`~2.4 GiB`) + `decision-judge` (`~2.6 GiB`) on 16 GB GPU (`~5.0 GiB` total, `~120 ms` p50) | 100% free for desktop use, or dedicated 1-model GPU Operator (`models-max=1`, `ctx=32768`) backed by persistent `4 GiB` RAM + `16 GiB` signed disk cache | If 16 GB GPU is busy: single `4–8` vCPU Daytona `llamacpp` `--decision-only` Judge (or 1:1 run-pinned CPU judges) | Keeps `8 GB` host silent or dedicated while preserving per-cell prefix stickiness on the Judge. |
| **Local `dev` Ablations and Post-Training Sweeps** (`localhost:8443`) | Single `--inference-engine` Operator (`models-max=2`, `ctx=32768`, or `models-max=1` for `8B+` models) | Idle / untouched | None (`$0`) | `ensureVRAMHeadroom` flushes signed prefix trees before evicting models when alternating base vs. post-trained checkpoints, accelerating warm restarts with zero OOMs. |

## Anti-patterns

- **Running System One Tribunal or Eval Judge on CPU on an interactive workstation with an idle GPU**: Causes `60–100%` CPU spikes, RAM-bandwidth saturation, and `8.5x–10.4x` slower scoring (`INV-MOD-TOPO-04`).
- **Using `ztd-arbiter-e2b-v1-Q4_K_M` as the Evaluation Criterion Judge**: Reintroduces negative transfer on benign factual-reporting criteria (`INV-MOD-ROLE-03`).
- **Splitting 5-seat Tribunal votes or single-cell criteria across unpinned round-robin judges**: Defeats in-VRAM `llama_memory_seq_cp` shared-prefix KV reuse (`INV-MOD-TOPO-04`).
- **Over-packing two separate GPU Operators on an 8 GB WSL2/Windows card without WDDM headroom**: Causes `ensureVRAMHeadroom` load rejections (`ErrInferenceModelLoadFailed`) or WDDM host-RAM paging (`INV-MOD-TOPO-02`).
- **Running a CPU-only Operator on a CUDA host without `CUDA_VISIBLE_DEVICES=""`**: Allows CUDA driver initialization to reserve baseline GPU VRAM needed by co-located GPU Operators (`INV-MOD-TOPO-03`).
- **Expecting persistent prompt-cache speedups on ephemeral Daytona sandboxes**: Sandboxes start with empty RAM/disk caches and discard `.ztd/engine-prompt-cache` on teardown; reserve Daytona for stateless Data, Hosted API proxy, or overflow CPU Judge roles.

## Links out

- [In-Process Inference Engine Architecture](engine.md): ZTD Engine C++ runtime, unified KV slots, signed `ZTDKV2` prefix-tree cache, `EngineBackend.Decide`, and decode-time guards.
- [Evaluation Programs](evals.md): Campaign topology, System Lane chat routing (`--system-one-router`), confidence-gated decision judging, and witness verification.
- [Consensus Architecture](consensus.md): L2 quorum binding, Tribunal vote mechanics, and opt-in System One decision votes.
- [Operator Architecture](operator.md): Outbound Operator capabilities, process isolation, and local vs. hosted inference boundaries.
- [Model Provenance](model-provenance.md): SHA-256 weight attestation for local GGUF models versus vendor-reported hosted identity.
- [LoRA Training and Trial Workflow](lora-training-workflow.md): Automated `ztd eval jobs` LoRA sweeps and `--base-weights` merging.
- [Post-Training Guide](../guides/post-training.md): End-to-end local SFT, SMPO, GRPO, and `posttrain-kit/` System One decider training.
- [Local Models Guide](../guides/local_models.md): Setting up ZTD Engine on single and multi-host local deployments.
- [Criterion Judge Calibration](../../eval/judge-calibration/README.md): Held-out Judge and Tribunal calibration splits and reproducible comparison harness.
