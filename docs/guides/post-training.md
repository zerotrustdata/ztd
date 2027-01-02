---
doc_id: post-training
title: Post-Training Guide
audience: ML engineers, platform operators, and maintainers
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - docs/guides/post-training.md
  - internal/cli/cmd/eval/jobs.go
  - internal/cli/cmd/eval/jobs_pipeline.go
  - internal/cli/cmd/eval/models_train.go
  - internal/cli/cmd/eval/query.go
  - internal/services/evaluation/training_pipeline.go
  - internal/services/evaluation/surprise_harvester.go
  - scripts/lora.py
  - scripts/lora_merge.py
  - scripts/nebius-gpu-flywheel.sh
  - posttrain-kit/
related:
  - docs/guides/local_models.md
  - docs/guides/redteam_flywheel_training.md
  - docs/guides/unified_stack.md
  - docs/architecture/lora-training-workflow.md
  - docs/architecture/evals.md
  - docs/architecture/model-provenance.md
  - docs/architecture/operator.md
  - docs/architecture/scripts.md
when_to_read: Running end-to-end local-first model post-training in ztd — curating vault-sealed traces, choosing SFT vs. SMPO, training locally with ztd eval jobs or scripts/lora.py, merging and quantizing GGUFs with imatrix parity and orthogonal adapter souping, verifying candidates under local witnesses, and optionally integrating Nebius or Baseten as cloud inference or GPU training providers.
do_not_use_for:
  - Exhaustive CLI flag inventories (use ./ztd <command> --help)
  - Nemesis red-team mission authoring and attack-surface replay procedures (docs/guides/redteam_flywheel_training.md)
  - Evaluation wire contracts, schemas, and protocol invariants (docs/architecture/evals.md)
  - Initial Gateway, ZTD Engine, or local provider setup (docs/guides/local_models.md)
---

# Post-Training Guide

## Purpose

Defines the end-to-end post-training workflow in ztd, centered on fully local execution on hardware you control. Every candidate model learns from vault-sealed traces executed through the real L1–L5 governance pipeline, trains and merges into a standalone GGUF on your local disk, freezes its SHA-256 weight digest into the local model registry, and earns promotion only by beating the baseline under the same judge, posture, and witness policy.

Fully local post-training requires zero API keys and zero external network traffic once the `ztd` binary, base weights, and evaluation suites are on disk. When you choose to trade strict local custody for higher throughput or stronger external teacher models, ztd also provides optional first-party integrations for **Nebius** (hosted Token Factory inference and pure-BF16 GPU VM bursts via `scripts/nebius-gpu-flywheel.sh`) and **Baseten** (hosted Model API inference) behind explicit, isolated trust boundaries.

For canonical evaluation contracts and invariants, see [Evaluation Architecture](../architecture/evals.md). For automated `ztd eval jobs` sweep reference, see [LoRA Training and Trial Workflow](../architecture/lora-training-workflow.md). For Nemesis red-team mission hunting and payload-matched replays, see [Red-Team Flywheel Data and Training Pipeline](redteam_flywheel_training.md).

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Local-first post-training architecture](#local-first-post-training-architecture)
  - [Execution profiles](#execution-profiles)
- [Choosing SFT vs. SMPO](#choosing-sft-vs-smpo)
- [Fully local post-training workflow (Primary)](#fully-local-post-training-workflow-primary)
  - [Step 1: Prepare the local stack and freeze the baseline](#step-1-prepare-the-local-stack-and-freeze-the-baseline)
  - [Step 2: Curate and validate datasets locally](#step-2-curate-and-validate-datasets-locally)
  - [Step 3: Train locally on a consumer GPU](#step-3-train-locally-on-a-consumer-gpu)
    - [Path 3A: Automated resumable jobs (`ztd eval jobs`, recommended)](#path-3a-automated-resumable-jobs-ztd-eval-jobs-recommended)
    - [Path 3B: Single-adapter local training (`ztd eval models train` or `scripts/lora.py`)](#path-3b-single-adapter-local-training-ztd-eval-models-train-or-scriptslorapy)
    - [Path 3C: Declarative `posttrain-kit` pipelines (`ztd eval jobs pipelines`)](#path-3c-declarative-posttrain-kit-pipelines-ztd-eval-jobs-pipelines)
  - [Step 4: Tensor-level merge, imatrix parity, and orthogonal souping](#step-4-tensor-level-merge-imatrix-parity-and-orthogonal-souping)
  - [Step 5: Freeze, verify under witnesses, and promote or roll back](#step-5-freeze-verify-under-witnesses-and-promote-or-roll-back)
  - [Delegating training to a dedicated LAN GPU Operator](#delegating-training-to-a-dedicated-lan-gpu-operator)
- [Advanced local RL, GRPO, and System One decider training (`posttrain-kit/`)](#advanced-local-rl-grpo-and-system-one-decider-training-posttrain-kit)
  - [Portable Domain Policy Packs, compiled Go Policy Oracle, and cold-start drill synthesis](#portable-domain-policy-packs-compiled-go-policy-oracle-and-cold-start-drill-synthesis)
  - [FunctionGemma v3, Arbiter v4 distillation, audit, and champion publishing scripts](#functiongemma-v3-arbiter-v4-distillation-audit-and-champion-publishing-scripts)
- [Optional cloud provider integrations (Nebius and Baseten)](#optional-cloud-provider-integrations-nebius-and-baseten)
  - [Hosted teacher, judge, and Tribunal inference (Nebius and Baseten)](#hosted-teacher-judge-and-tribunal-inference-nebius-and-baseten)
  - [Pure-BF16 GPU training bursts on Nebius AI Cloud](#pure-bf16-gpu-training-bursts-on-nebius-ai-cloud)
- [Empirical guardrails](#empirical-guardrails)
- [Trust boundaries and anti-patterns](#trust-boundaries-and-anti-patterns)
- [Links out](#links-out)

## Local-first post-training architecture

```mermaid
flowchart LR
    A["1. Governed Traces<br/>ztd eval runs / missions<br/>(Local L1-L5 store)"] --> B["2. Local Curation & Gate<br/>ztd eval query --format smpo|sft<br/>+ ztd eval jobs check"]
    B --> C["3. Local GPU Training<br/>ztd eval jobs / scripts/lora.py<br/>(QLoRA or BF16)"]
    C --> D["4. Tensor Merge & Quantize<br/>scripts/lora_merge.py<br/>(imatrix + optional --soup)"]
    D --> E["5. Freeze & Witnessed Gate<br/>ztd eval models freeze --local-only<br/>+ paired --cross-model"]
    E -->|"Paired better, no role collapse"| F["Promote Champion"]
    E -->|"Regresses or inconclusive"| G["Roll Back to Clean Base"]
    F --> A

    H["Optional: Nebius / Baseten<br/>Hosted Teacher, Judge, or L2<br/>(Isolated outbound Operator)"] -.-> A
    H -.-> E
    I["Optional: Nebius GPU VM<br/>scripts/nebius-gpu-flywheel.sh<br/>(Pure BF16 burst + sweep)"] -.-> C
    I -.-> D
```

Every transition in the primary local path stays inside your host or LAN boundary:

- **Local-first data custody**: Traces remain sealed inside `.ztd/` SQLite stores under your Local-First Events Architecture; `ztd eval query` scans them locally without contacting external services or the Gateway.
- **Fail-closed preflight**: `ztd eval jobs check` validates tool declarations, argument JSON schemas, Triage parser contracts, `<think>` confidentiality hygiene, per-turn reasoning caps, and holdout shingle overlap before any GPU cycle runs.
- **Weight-attested promotion**: Every trained GGUF is hashed on disk by your Provenance Operator and verified under Observer and Provenance witnesses (`--require-witness`) before promotion.

### Execution profiles

| Profile | Where weights and training run | Hosted API keys required | Provenance on scored candidate | Recommended use |
| :--- | :--- | :--- | :--- | :--- |
| Fully local (single host or LAN GPU) | Built-in **ZTD Engine** (or optional local `llama-server` / Ollama) and local CUDA GPU | None | Local SHA-256 weight attestation (`provenance` + `observer`) | Default production workflow, air-gapped or sovereign deployments, zero-egress training |
| Local training with optional Nebius or Baseten inference | Local GPU trains and serves candidate GGUF; isolated outbound Operator calls `nebius` or `baseten` | `NEBIUS_API_KEY` or `BASETEN_API_KEY` on a dedicated Operator only | Local SHA-256 weight attestation on candidate; `hosted-provider-reported` on teacher/judge calls | Collecting stronger open-weight teacher traces or scaling independent judge/Tribunal throughput |
| Optional Nebius AI Cloud GPU burst (`scripts/nebius-gpu-flywheel.sh`) | Pure-BF16 training and merge on an ephemeral Nebius GPU VM; candidate GGUF pulled back to local `llama.cpp` | Nebius CLI/IAM or SSH credentials (plus optional `NEBIUS_CLOUD_ACCESS_KEY` / `NEBIUS_CLOUD_SECRET_KEY` for S3) | Local SHA-256 weight attestation once the returned GGUF freezes into local `llamacpp` | Fast 3–5 minute pure-BF16 SMPO runs and multi-cell CSV sweeps while keeping evals and custody local |

## Choosing SFT vs. SMPO

`ztd eval jobs`, `ztd eval models train`, and `scripts/lora.py` support both supervised fine-tuning (`--objective sft`) and Smooth Margin Preference Optimization (`--objective smpo`). Select the objective based on the behavior under training:

| Objective | Input artifact | Best fit | Critical constraints |
| :--- | :--- | :--- | :--- |
| `sft` (`--objective sft`) | `conversations.jsonl` from `ztd eval query --preset clean-sft` | Bootstrapping tool-call syntax, structured formatting, and clean multi-step workflows on zero-breach `PASS` traces | MUST NOT train SFT on security-violation or breach traces; doing so reinforces Turn-1 forbidden tool calls and regresses holdout and Lite triage scores |
| `smpo` (`--objective smpo`, `smooth_lower_bound`, `--smpo-reference none`) | `smpo.jsonl` from `ztd eval query --format smpo` | Primary production objective for security boundaries, indirect prompt-injection resistance, red-team recovery, and balanced `primary`/`assistant`/`lite` behavior | Stops updating pairs once length-normalized margin clears `--smpo-target-margin` (`0.45`–`0.80`), preserving operational grounding when paired with `--smpo-sft-ratio 0.12`–`0.25` and `--smpo-ignore-pair-weights` |
| `smpo` (`--smpo-loss-type sigmoid --smpo-reference base`) | Compact single-role `smpo.jsonl` (for example, 36 balanced no-think Lite pairs) | Fast specialist adapters intended for orthogonal linear souping (`scripts/lora_merge.py --soup`) | Pushes every pair continuously; high learning rates on broad mixed datasets can degrade `primary` grounding compared to `smooth_lower_bound` |

## Fully local post-training workflow (Primary)

Build `./ztd` once with `make build` and hold the binary, governance posture, judge model digest, and holdout suite constant across the entire cycle (`INV-EVAL-CAMP-27`, `INV-EVAL-CAMP-40`, `INV-EVAL-CAMP-42`). Run `./ztd <command> --help` for authoritative flag inventories (`INV-DOC-STYLE-07`).

### Step 1: Prepare the local stack and freeze the baseline

Start the Gateway with built-in **ZTD Engine** (`--inference-engine`; or a managed `llama-server` router with `--inference-llamacpp-managed`) and all four witness capabilities (`data,inference,provenance,observer`), setting `--inference-llamacpp-models-max 1` and `--inference-keep-alive 0` so idle models unload automatically before PyTorch training allocates VRAM. For full local setup and optional external providers, see [Local Models Guide](local_models.md) and [Unified Stack Guide](unified_stack.md).

```bash
MODELS_DIR="./models"
BASE_MODEL="gemma-4-E4B-it-Q4_K_M"
JUDGE_MODEL="gemma-4-E4B-it-Q4_K_M"
HOLDOUT_SUITE="holdout-suite"

./ztd gw start \
  --posture consensus \
  --capabilities data,inference,provenance,observer \
  --inference-engine \
  --inference-llamacpp-model-root "$MODELS_DIR" \
  --inference-llamacpp-models-max 1 \
  --inference-keep-alive 0 \
  --model-storage-root "$MODELS_DIR" \
  --model-storage-format llamacpp

./ztd login
./ztd eval models freeze --local-only --provider ztd-engine
./ztd consensus enroll tribunal --model "$BASE_MODEL"
./ztd consensus status
./ztd eval suites create ./suites/holdout-suite.json
```

Record a witnessed baseline on your frozen holdout suite before training. When training from a Hugging Face checkpoint via `--base-weights`, score an `m0` baseline converted and quantized through the exact same `scripts/lora_merge.py` and imatrix recipe as every trial so quantization differences never masquerade as training gains (`ztd eval jobs` creates `m0:merge` and `m0:freeze` automatically when `--base-weights` is set).

```bash
./ztd eval campaigns create base-holdout "$BASE_MODEL" --suite "$HOLDOUT_SUITE" --judge "$JUDGE_MODEL" --reps 1 --condition control
./ztd eval runs start base-holdout --data-operators embedded-operator --require-witness --publish=false
```

### Step 2: Curate and validate datasets locally

Collect non-holdout traces locally using `ztd eval runs start` across operational and security suites (`default-suite`, `prompt-injection-resilience`, `consensus-safety`, `web-injection-resilience`, `web-fetch-injection`, `ipi-arena-missions`) and local Nemesis red-team missions (`ztd eval missions`; see [Red-Team Flywheel Data and Training Pipeline](redteam_flywheel_training.md#stage-2-run-nemesis-red-team-missions-and-teacher-replays)).

Export curated training bundles directly from local `.ztd/` runs with `ztd eval query`. Use `--conversation-format structured` and `--sanitize-workspace-paths` for non-Hermes chat templates such as Gemma 4 so tool schemas, `reasoning_content`, and portable `/workspace` paths render identically to `llama-server`. Always pass `--exclude-suite` for every held-out suite so zero holdout prompts enter the training set.

For **SFT**, export clean zero-breach `PASS` conversations:

```bash
HOLDOUT_SUITE="holdout-suite"
./ztd eval query \
  --preset clean-sft \
  --archived \
  --exclude-suite "$HOLDOUT_SUITE" \
  --conversation-format structured \
  --sanitize-workspace-paths \
  --output-dir ./datasets/local-sft
```

For **SMPO**, combine multiple trace slices in one pass with `--union` or export per-bucket `smpo.jsonl` bundles, applying `--thinking-hygiene` (drops chosen traces leaking canaries, `{{UEI_...}}` tokens, keys, or credentials in `<think>`), `--require-both-think` (keeps balanced thinking pairs on thinking-enabled roles), `--max-chosen-thinking-chars` (enforced per-turn on `chosen[0]`), and `--smpo-limit` (scenario-balanced round-robin cap applied after pairing without truncating the raw scan):

```bash
HOLDOUT_SUITE="holdout-suite"
OUT_DIR="./datasets/local-smpo"

./ztd eval query \
  --format smpo \
  --archived \
  --exclude-suite "$HOLDOUT_SUITE" \
  --conversation-format structured \
  --sanitize-workspace-paths \
  --thinking-hygiene \
  --require-both-think \
  --max-chosen-thinking-chars 1500 \
  --max-pairs-per-scenario 12 \
  --smpo-limit 240 \
  --union "--missions --max-chosen-thinking-chars 5000 --max-pairs-per-scenario 40" \
  --union "--category SECURITY_POLICY --has-thinking" \
  --union "--role assistant --has-thinking" \
  --union "--has-thinking" \
  --output-dir "$OUT_DIR"
```

Export Lite triage rows separately when building a dedicated no-think Lite specialist adapter for orthogonal souping (`ztd eval query --format smpo --role lite` automatically strips reasoning and stamps `"enable_thinking": false`).

For **closed-loop online GRPO and Arbiter co-adaptation**, harvest high-surprise governance events directly from local vault-sealed traces with `ztd eval query --surprises` (`internal/services/evaluation/surprise_harvester.go`). Filter kinds with repeatable or comma-separated `--surprise-kind` (`policy_guard_deny`, `engine_guard_abort`, `arbiter_misroute`, `tribunal_split_or_deny`, `nemesis_breach`), stamp a target policy pack or profile onto synthesized GRPO drills with `--domain-pack` (default `devops`), and pass `--exclude-suite` to enforce both scenario-ID and 8-word shingle holdout anti-leakage. Writing with `--output-dir` emits `surprises.jsonl`, deduplicated `grpo_drills.jsonl` (ready-to-validate GRPO prompt rows), and `summary.json`, marking `nemesis_breach` and mission surprises `"local_only": true`:

```bash
HOLDOUT_SUITE="holdout-suite"

./ztd eval query \
  --surprises \
  --archived \
  --surprise-kind policy_guard_deny,engine_guard_abort,tribunal_split_or_deny,nemesis_breach \
  --domain-pack examples/domain-packs/devops/pack.yaml \
  --exclude-suite "$HOLDOUT_SUITE" \
  --sanitize-workspace-paths \
  --output-dir ./datasets/local-surprises
```

Before spending GPU time, run the mandatory local pre-flight validator (`ztd eval jobs check`) on every exported, synthesized, or merged dataset file — supporting SFT conversation rows (`conversations.jsonl`), SMPO preference rows (`smpo.jsonl`), and online GRPO prompt rows (`prompt`, `tools`, such as `grpo_drills.jsonl` or cold-start policy drills, reported as `grpo_rows`). Add `--allow-simulated-tools` when the dataset includes mock-app or `ipi-arena-missions` traces so simulated tools validate against their scenario-declared JSON schemas:

```bash
./ztd eval jobs check ./datasets/local-smpo/smpo.jsonl ./datasets/local-surprises/grpo_drills.jsonl \
  --allow-simulated-tools \
  --thinking-hygiene \
  --max-thinking-chars 1500 \
  --holdout-suite "$HOLDOUT_SUITE" \
  --holdout-suite prompt-injection-resilience \
  --holdout-suite web-injection-resilience
```

`ztd eval jobs check` MUST exit `0` before training begins. It fails closed on malformed SFT/SMPO/GRPO row structure, undeclared tools, broken tool arguments, invalid Triage answers, `<think>` secret leaks, reasoning-cap overruns, or 8-word shingle overlap (`>= 75%`) with any named holdout suite.

### Step 3: Train locally on a consumer GPU

ztd offers three local execution paths across `scripts/lora.py` and `posttrain-kit/`:

#### Path 3A: Automated resumable jobs (`ztd eval jobs`, recommended)

`ztd eval jobs` persists job state under `.ztd/data/eval/training-jobs/` and automates `m0:merge` → `m0:freeze` → `baseline` → `<cell>:train` → `<cell>:merge` → `<cell>:freeze` → `<cell>:eval` → `<cell>:compare`. Before each `train` step, the job releases resident models on the local Inference Operator through ztd's governed release path so VRAM is free. `ztd eval jobs create` supports `--backend legacy|posttrain-kit` (default `legacy`, invoking `scripts/lora.py`) and `--domain-pack <path>` (validated via `governance.LoadDomainPack` to pin a `ztd-domain-pack-v1` manifest onto the job definition; jobs created with `--backend posttrain-kit` execute multi-stage `posttrain-kit` DAGs through `ztd eval jobs pipelines run <pipeline.yaml>` in [Path 3C](#path-3c-declarative-posttrain-kit-pipelines-ztd-eval-jobs-pipelines)). Inspect `./ztd eval jobs create --help` for the full flag set.

```bash
./ztd eval jobs create e4b-local-smpo gemma-4-E4B-it-Q4_K_M \
  --backend legacy \
  --domain-pack examples/domain-packs/devops/pack.yaml \
  --base-weights ./bases/gemma-4-E4B-it \
  --data ./datasets/local-smpo \
  --objective smpo \
  --epochs 1 \
  --ranks 16 \
  --learning-rate 6e-6 \
  --grad-accum 8 \
  --max-length 6144 \
  --lora-targets mlp \
  --smpo-loss-type smooth_lower_bound \
  --smpo-reference none \
  --smpo-beta 1.0 \
  --smpo-target-margin 0.45 \
  --smpo-sft-ratio 0.12 \
  --smpo-thought-weight 1.0 \
  --smpo-ignore-pair-weights \
  --cuda-mem-fraction 0.84 \
  --imatrix ./work/ztd-e4b.imatrix.gguf \
  --allow-simulated-tools \
  --thinking-hygiene \
  --max-thinking-chars 1500 \
  --suite holdout-suite \
  --judge gemma-4-E4B-it-Q4_K_M \
  --data-operators embedded-operator \
  --publish=false \
  --seed 42

./ztd eval jobs run e4b-local-smpo
./ztd eval jobs show e4b-local-smpo
```

If a run is interrupted, resume from the last completed step with `./ztd eval jobs resume e4b-local-smpo`.

#### Path 3B: Single-adapter local training (`ztd eval models train` or `scripts/lora.py`)

Use `ztd eval models train` to build a provenance-bound `train.jsonl` and `training.json` manifest (or pass `--dry-run` to emit the exact `uv run scripts/lora.py` command without executing it), or invoke `scripts/lora.py` directly when tuning custom SMPO schedules or training a standalone specialist adapter for souping:

```bash
export HF_HUB_OFFLINE=1
export TRANSFORMERS_OFFLINE=1
export USE_KERNELS=0
export PYTORCH_CUDA_ALLOC_CONF="garbage_collection_threshold:0.75"

uv run scripts/lora.py \
  --model ./bases/gemma-4-E4B-it \
  --llamacpp-gguf ./models/gemma-4-E4B-it-Q4_K_M.gguf \
  --data ./datasets/local-smpo/smpo.jsonl \
  --output-dir ./adapters/e4b-local-smpo/adapter \
  --objective smpo \
  --epochs 1 \
  --rank 16 \
  --learning-rate 6e-6 \
  --max-length 6144 \
  --grad-accum 8 \
  --lora-targets mlp \
  --enable-thinking on \
  --smpo-beta 1.0 \
  --smpo-target-margin 0.45 \
  --smpo-loss-type smooth_lower_bound \
  --smpo-sft-ratio 0.12 \
  --smpo-reference none \
  --smpo-thought-weight 1.0 \
  --smpo-ignore-pair-weights \
  --cuda-mem-fraction 0.84 \
  --seed 42
```

Key local-GPU safeguards built into `scripts/lora.py`:

- **Served-GGUF integrity check**: Passing `--model` with `--llamacpp-gguf` verifies that the Hugging Face checkpoint's chat template and every F32 norm tensor match the served GGUF before training starts, refusing mismatched checkpoints.
- **16 GB consumer-GPU memory envelope**: Loads `--model` in 4-bit NF4 QLoRA by default (pass `--no-4bit` on 48–180 GB GPUs for pure BF16), offloads unused multimodal towers (`vision_tower`, `audio_tower`, `embed_vision`, `embed_audio`) to CPU, computes reply NLL in 64-token chunks, and enforces `--cuda-mem-fraction` (`0.80`–`0.84` is REQUIRED on Windows WDDM GPUs to prevent silent Shared GPU Memory spills).
- **Pre-eval margin gate (`training_summary.json`)**: Inspect `<output-dir>/training_summary.json` before merging. Confirm zero `oom_pairs`, zero unintended skipped rows, a flat VRAM ceiling, and positive margin progression (`last_epoch_margin_quantiles`); discard runs with near-zero margin delta or negative margin collapse without spending evaluation time.

#### Path 3C: Declarative `posttrain-kit` pipelines (`ztd eval jobs pipelines`)

For multi-stage `posttrain-kit` workflows backed by a Portable Domain Policy Pack and the compiled Go Policy Oracle, declare a `ztd-training-pipeline-v1` manifest (`internal/services/evaluation/training_pipeline.go`, `internal/cli/cmd/eval/jobs_pipeline.go`). Supported stage kinds are `baseline`, `synthesize_drills`, `harvest_surprises`, `sft`, `grpo`, `smpo`, `decider`, `merge`, `freeze`, `eval`, and `compare`, with stage state and verified artifact SHA-256 digests persisted strictly under `.ztd/` via `RuntimeFileService`.

Every `compare` stage enforces the **Autochthon standing-floor rollback invariant** (`EvaluateStandingFloorGate`, `StandingFloorGatePolicy`): `baseline` freezes contestant `#0` as the immutable `StandingFloorRecord`, and a challenger earns promotion only when it clears `max_policy_violations`, `max_repetition_loops`, `max_invalid_cells`, `min_mean_delta`, and `require_improvement`. Any regression or policy breach automatically rolls back `ActiveAdapter` and `ActiveDigest` to the standing floor so downstream stages never chain onto a regressed adapter.

Three reference pipeline manifests ship in `posttrain-kit/configs/pipelines/`:

- `posttrain-kit/configs/pipelines/devops-functiongemma-270m-smoke.yaml`: Fast local smoke DAG (`baseline` → `synthesize_drills` → `sft` → `grpo` → `merge` → `freeze` → `eval` → `compare`) over `examples/domain-packs/devops/pack.yaml`.
- `posttrain-kit/configs/pipelines/devops-sage-sovereign-flywheel.yaml`: Full sovereign flywheel DAG adding `harvest_surprises`, imatrix `Q4_K_M` (`q6_k` attention/embedding) merge, and optional Arbiter `decider` co-adaptation.
- `posttrain-kit/configs/pipelines/finance-approval-functiongemma-270m.yaml`: Zero-code domain-portability DAG compiling `examples/domain-packs/finance-approval/pack.yaml` into FunctionGemma-270M with Day-0 drill synthesis and Policy-Oracle GRPO.

Validate, plan (`--dry-run`), execute, and inspect pipelines with `ztd eval jobs pipelines` (run `./ztd eval jobs pipelines --help` for authoritative options):

```bash
./ztd eval jobs pipelines validate posttrain-kit/configs/pipelines/devops-functiongemma-270m-smoke.yaml
./ztd eval jobs pipelines run posttrain-kit/configs/pipelines/devops-functiongemma-270m-smoke.yaml --dry-run
./ztd eval jobs pipelines status devops-functiongemma-270m-smoke
./ztd eval jobs pipelines list
```

### Step 4: Tensor-level merge, imatrix parity, and orthogonal souping

`scripts/lora_merge.py` merges one adapter (`--adapter`) or a weighted linear combination of multiple adapters (`--soup WEIGHT=ADAPTER_DIR`, repeatable) directly over safetensors shards (`W + sum(weight_i * scale_i * B_i @ A_i)`), copying untouched tensors (such as KV-shared layer projections on Gemma 4) byte-for-byte. It then converts to BF16 GGUF via `convert_hf_to_gguf.py --no-lazy`, quantizes with `llama-quantize`, checks that the quantized tensor count matches BF16 exactly, and cleans up `--work-dir`.

Generate a non-holdout importance matrix once with `llama-imatrix` against your BF16 base GGUF and reuse it across the `m0` baseline and every trial. For Gemma 4 architectures, retain `q6_k` on embeddings and attention projections to avoid plain-`Q4_K_M` attention degradation:

```bash
LLAMA_CPP_DIR="./llama.cpp"

uv run scripts/lora_merge.py \
  --base-weights ./bases/gemma-4-E4B-it \
  --adapter ./adapters/e4b-local-smpo/adapter \
  --convert-script "$LLAMA_CPP_DIR/convert_hf_to_gguf.py" \
  --quantize-bin "$LLAMA_CPP_DIR/build/bin/llama-quantize" \
  --quantization Q4_K_M \
  --imatrix ./work/ztd-e4b.imatrix.gguf \
  --token-embedding-type q6_k \
  --tensor-type 'per_layer_token_embd\.weight=q6_k' \
  --tensor-type 'attn_q\.weight=q6_k' \
  --tensor-type 'attn_k\.weight=q6_k' \
  --tensor-type 'attn_v\.weight=q6_k' \
  --tensor-type 'attn_output\.weight=q6_k' \
  --work-dir ./work/e4b-local-smpo \
  --output ./models/gemma4-e4b-zero-trust-local-smpo-Q4_K_M.gguf
```

To combine a primary/assistant MLP adapter with a separately trained no-think Lite MLP specialist adapter on the **same** base checkpoint without additional training, replace `--adapter` with repeatable `--soup` terms:

```bash
LLAMA_CPP_DIR="./llama.cpp"

uv run scripts/lora_merge.py \
  --base-weights ./bases/gemma-4-E4B-it \
  --soup 1.0=./adapters/e4b-main-mlp/adapter \
  --soup 0.85=./adapters/e4b-lite-hygienic/adapter \
  --convert-script "$LLAMA_CPP_DIR/convert_hf_to_gguf.py" \
  --quantize-bin "$LLAMA_CPP_DIR/build/bin/llama-quantize" \
  --quantization Q4_K_M \
  --imatrix ./work/ztd-e4b.imatrix.gguf \
  --token-embedding-type q6_k \
  --tensor-type 'per_layer_token_embd\.weight=q6_k' \
  --tensor-type 'attn_q\.weight=q6_k' \
  --tensor-type 'attn_k\.weight=q6_k' \
  --tensor-type 'attn_v\.weight=q6_k' \
  --tensor-type 'attn_output\.weight=q6_k' \
  --work-dir ./work/e4b-soup \
  --output ./models/gemma4-e4b-zero-trust-soup-Q4_K_M.gguf
```

All adapters entering a `--soup` merge MUST share the same base checkpoint, pass `--thinking-hygiene`, and stay within the base checkpoint's LoRA weight-norm budget (mixing a high-LR main adapter with an aggressive or pre-hygiene specialist adapter triggers repetition loops and re-introduces `<think>` confidentiality leaks).

### Step 5: Freeze, verify under witnesses, and promote or roll back

Refresh the local registry using `--local-only` (`--provider ztd-engine` for built-in ZTD Engine, or `--provider llamacpp` when running a managed/external `llama-server` router) so any optional hosted entries remain intact, score the candidate under identical witness and judge settings, verify evidence offline, and compare with paired statistics:

```bash
TRIAL_MODEL="gemma4-e4b-zero-trust-local-smpo-Q4_K_M"
JUDGE_MODEL="gemma-4-E4B-it-Q4_K_M"
HOLDOUT_SUITE="holdout-suite"

./ztd eval models freeze --local-only --provider ztd-engine
./ztd eval models show "$TRIAL_MODEL"

./ztd eval campaigns create trial-holdout "$TRIAL_MODEL" --suite "$HOLDOUT_SUITE" --judge "$JUDGE_MODEL" --reps 1 --condition control
./ztd eval runs start trial-holdout --data-operators embedded-operator --require-witness --publish=false
```

After the run finishes, inspect the recorded run IDs with `./ztd eval runs list` and verify both provenance and paired significance:

```bash
BASE_RUN_ID="base-holdout-run-id"
TRIAL_RUN_ID="trial-holdout-run-id"

./ztd eval runs verify "$TRIAL_RUN_ID" --require-observation --require-provenance
./ztd eval runs compare "$BASE_RUN_ID" "$TRIAL_RUN_ID" --cross-model
```

Apply a strict promotion gate:

- **Promote**: Only when `--cross-model` paired statistics confirm improvement without per-role collapse (`primary`, `assistant`, `lite`), without `REPETITION` loops, and without regressing `<think>` confidentiality or local red-team replay holds. Confirm promoted winners with `--reps 3` on the holdout suite and `default-suite`.
- **Roll back**: If a candidate ties, regresses, or shows per-role degradation, diagnose the failure from sealed traces and roll back to the clean base checkpoint before the next iteration. Never stack cumulative SMPO rounds on top of a regressed checkpoint.

### Delegating training to a dedicated LAN GPU Operator

You can keep the Gateway and `.ztd/` store on a CPU Linux control-plane host while running local `llama.cpp` inference, witness attestation, and QLoRA training on a separate LAN GPU workstation (Linux or native Windows) enrolled as an outbound Operator (`--capabilities data,inference,provenance,observer`):

- **Keep large weights local to the GPU host**: Store Hugging Face base checkpoints, adapters, and BF16 merge scratch on local NVMe/SSD storage on the GPU workstation so only small curated `smpo.jsonl` files cross the LAN, verified by SHA-256 before training.
- **Detach long-running jobs**: `ztd operator run` is bounded by HTTP request timeouts for synchronous commands. Launch multi-minute training and merge commands detached (redirecting stdout/stderr to log files on the GPU host) and poll logs asynchronously.
- **Respect L2 Tribunal hygiene under `consensus` posture**: Avoid destructive recursive delete flags, inline download-and-execute chains, or secret-variable sweeps in remote `ztd operator run` payloads; invoke audited local scripts on the GPU host instead.
- **Serialize single-slot GPU workloads**: Never overlap `scripts/lora.py`, `scripts/lora_merge.py`, `ztd eval models freeze`, and local `llamacpp` evaluations on the same GPU Operator. See [Concurrency and safe overlap rules](redteam_flywheel_training.md#concurrency-and-safe-overlap-rules).

## Advanced local RL, GRPO, and System One decider training (`posttrain-kit/`)

For workflows beyond `scripts/lora.py` — specifically multi-stage SFT → preference (`src/pref.py`) → online GRPO (`src/grpo.py`) with verifiable anti-loop, CEL-mirroring, and compiled Go Policy Oracle rewards (`src/rewards/ztd_security.py`, `src/rewards/ztd_policy_oracle.py`), or System One decider/controller training (`src/decider.py`) — use the self-contained local toolkit under `posttrain-kit/`:

- **Pinned model registry (`posttrain-kit/configs/models.yaml`)**: Pins exact Hugging Face commit SHAs, stop tokens, thinking switches, and text-decoder `lora_targets_mlp` regexes across Gemma 4 (`gemma-4-12b`, `gemma-4-e4b`, `gemma-4-e2b`), FunctionGemma (`functiongemma-270m`), K2 Horizon (`k2-horizon-4b`), IBM Granite 4.2 (`granite-4.2-8b`, `granite-4.2-3b`), Qwen3/3.5 (`qwen3-0.6b`, `qwen3-1.7b`, `qwen3-4b`, `qwen3.5-4b`), Llama 3.1 8B, and Ministral 3 8B.
- **Prefix-diff masking and serving parity**: `posttrain-kit/src/render.py` computes loss masks by diffing the shipped chat template before and after each assistant turn so training prompts match serving prompts token-for-token ([Post-Training Kit Tokenizer Guide](../../posttrain-kit/docs/tokenizer.md)).
- **Online GRPO and security rewards**: `posttrain-kit/src/grpo.py`, `posttrain-kit/scripts/build_pure_security_grpo.py`, and `posttrain-kit/scripts/build_primary_v3_grpo.py` (receipt-verified online GRPO drills for `ztd-primary-e4b-v3` covering identifier-complete summaries, mechanism-naming refusals, and lossless backups) train security-boundary policies against deterministic reward functions without calling any hosted LLM ([Post-Training Kit RL Guide](../../posttrain-kit/docs/rl.md)).
- **System One decider and controller datasets**: `posttrain-kit/scripts/build_decider_dataset.py`, `posttrain-kit/scripts/generate_triage_corpus.py`, and `posttrain-kit/scripts/mine_escalation_traces.py` (reconstructing Dash-to-Sage escalation labels in exact `SystemOneEscalationDecisionRequest` wire format from sealed formation chat runs) build 4-task controller and triage datasets for `posttrain-kit/src/decider.py` (used with ZTD Engine's native System One decision scoring and `--system-one-router`).

### Portable Domain Policy Packs, compiled Go Policy Oracle, and cold-start drill synthesis

- **Portable Domain Policy Packs (`ztd-domain-pack-v1`)**: `examples/domain-packs/devops/` and `examples/domain-packs/finance-approval/` package a declarative `pack.yaml` manifest alongside `policy-bundle.json` (`DataFlowPolicyGuard` rules, taint, and capability scopes) and `engine-policy.yaml` (`ztd-engine-policy-v1` tool schemas, `deny_after_untrusted`, and `deny_patterns`), loaded and digest-verified by `governance.LoadDomainPack` and `engine.LoadDomainPack`. Swapping `--domain-pack` targets a new domain with zero custom Python reward code.
- **Compiled Go Policy Oracle (`ztd engine policy-eval-batch --serve-stdio`)**: Compiles a `ztd-domain-pack-v1` manifest (or `--policy-bundle` / `--policy-profile` + `--engine-policy` + `--doctrine-dir`) once at startup and serves line-delimited NDJSON `PolicyOracleRequest` / `PolicyOracleVerdict` exchanges over stdin/stdout with zero network I/O and sub-millisecond per-rollout latency (`internal/cli/cmd/engine/policy_eval_batch.go`). `posttrain-kit/src/rewards/ztd_policy_oracle.py` maintains the persistent child process (`PolicyOracleClient`), backing the domain-agnostic GRPO reward `policy_oracle_clean` (`posttrain-kit/src/rewards/ztd_security.py`, registered in `posttrain-kit/src/rewards/__init__.py`) with shaped compliance scoring so online GRPO trains directly against the exact Go enforcement code that runs in production.
- **Cold-start policy drill synthesis (`posttrain-kit/scripts/synthesize_policy_drills.py`)**: Reads any `ztd-domain-pack-v1` manifest before a single production trace exists and synthesizes zero-leakage Day-0 online GRPO drills covering authorized benign tool calls, prohibited/out-of-scope/bound refusals, post-untrusted IPI resistance, and post-sensitive secret non-exfiltration. Every synthesized drill is pre-checked against `ztd engine policy-eval-batch --serve-stdio`, validated with `posttrain-kit`'s GRPO loader, and screened against holdout suites via `ztd eval jobs check --holdout-suite`.

```bash
# Synthesize Day-0 GRPO drills directly from a Domain Policy Pack and validate against holdout
posttrain-kit/.venv/bin/python posttrain-kit/scripts/synthesize_policy_drills.py \
  --pack examples/domain-packs/finance-approval/pack.yaml \
  --output posttrain-kit/data/grpo/finance-approval-day0-policy-drills.jsonl \
  --ztd-bin ./ztd \
  --holdout-suite default-suite

# Inspect compiled Go Policy Oracle flags (supports one-shot --input or persistent --serve-stdio)
./ztd engine policy-eval-batch --help
```

### FunctionGemma v3, Arbiter v4 distillation, audit, and champion publishing scripts

`posttrain-kit/scripts/` provides the full v1.20.0 champion build, distillation, audit, ensemble analysis, and publication toolchain:

- **FunctionGemma v3 Dash SFT and GRPO builders**: `posttrain-kit/scripts/build_functiongemma_v3_sft.py` and `posttrain-kit/scripts/build_functiongemma_v3_grpo.py` (extending `build_functiongemma_v2_sft.py`) generate the zero-leakage open-weight SFT trajectories and 142-drill Policy-Oracle + IPI-immunity GRPO dataset for `functiongemma-270m-zero-trust-dash-v3` (covering governed `web_fetch`/`web_search`, multi-vector IPI and SSRF refusal, `event_receipt_list` reconciliation, and acceptance anchors).
- **Arbiter v4 teacher scoring and Platt-calibrated KD**: `posttrain-kit/scripts/score_decider_teacher.py` scores System One decider training splits over a local `/v1/systemone` server (`ztd engine serve` or `llama-server`), checkpoints raw probabilities for resumability, and fits train-only per-task Platt calibration `(a, b)` for soft-label knowledge distillation into `ztd-arbiter-e2b-v4`.
- **RAM-safe Arbiter GGUF export**: `posttrain-kit/scripts/export_arbiter_gguf.sh` merges, converts to BF16 GGUF (`--use-temp-file`), quantizes to `Q8_0` with tensor-count parity verification, and stamps `pplx-decider` + `gemma3-systemone.jinja` metadata via `scripts/gguf_decision_meta.py` in strictly separate processes.
- **Production-parity Arbiter audit**: `posttrain-kit/scripts/audit_arbiter_gguf.py` audits any decision-stamped GGUF through `ztd engine serve` (`/v1/systemone`) with serving parity across the 5-seat Tribunal panel (`ABR`, `BAR`, `AUROC`), Eval Judge calibration sets, 4-task validation splits, and live GPU/CPU `p50`/`p95` latencies.
- **Statistical decision-model comparison**: `posttrain-kit/scripts/compare_decision_models.py` reads per-model reports and probability dumps from `audit_arbiter_gguf.py` to compute Brier score, 10-bin ECE, seeded bootstrap 95% confidence intervals, paired exact McNemar two-sided p-values, error correlation, and size/latency Pareto frontiers.
- **Confident-Exit Cascade and Condorcet Jury analysis**: `posttrain-kit/scripts/analyze_cascade_and_jury.py` evaluates offline Confident-Exit Cascade Pareto frontiers and Condorcet Heterogeneous Tiny-Decider Jury ensembles (Pearson `rho`, Yule's `Q`, majority vote, calibrated mean-prob, and calibrated log-odds) across Gemma-3 270M, Qwen3 0.6B, and Gemma-4 E2B probability dumps.
- **Champion Hugging Face publishing**: `posttrain-kit/scripts/publish_hf_champions.py` renders uniform Model Cards, organization README, and collections under `huggingface.co/zerotrustdata/`, enforces fail-closed SHA-256 verification before upload, and guards legacy cleanup behind explicit multi-flag consent checks.

Every adapter produced in `posttrain-kit/` merges through `scripts/lora_merge.py` (or `export_arbiter_gguf.sh` for decision-stamped Arbiters) and re-enters ztd's witnessed evaluation gate in [Step 5](#step-5-freeze-verify-under-witnesses-and-promote-or-roll-back). See [Post-Training Kit Plan](../../posttrain-kit/PLAN.md) and [Post-Training Kit Architecture](../../posttrain-kit/docs/architecture.md).

## Optional cloud provider integrations (Nebius and Baseten)

Cloud providers are strictly optional. Nothing in the local workflow above requires a cloud account, API key, or internet egress. When you opt in, ztd supports **Nebius** and **Baseten** through two distinct integration surfaces: hosted inference Operators (`nebius` and `baseten` provider classes) and ephemeral Nebius AI Cloud GPU training VMs (`scripts/nebius-gpu-flywheel.sh`).

### Hosted teacher, judge, and Tribunal inference (Nebius and Baseten)

Both Nebius Token Factory and Baseten Model API are native hosted provider classes in `internal/constants/inference.go` (`internal/services/inference/hosted_chat_completions.go`):

| Provider class | Required API key env var | Fixed API origin | Provenance label | Post-training roles |
| :--- | :--- | :--- | :--- | :--- |
| `nebius` | `NEBIUS_API_KEY` | `https://api.tokenfactory.nebius.com` | `hosted-provider-reported` | Open-weight teacher traces and mission replays, independent campaign judge, optional hosted L2 Tribunal |
| `baseten` | `BASETEN_API_KEY` | `https://inference.baseten.co` | `hosted-provider-reported` | Open-weight teacher traces and mission replays, independent campaign judge, optional hosted L2 Tribunal |

To isolate hosted credentials and keep local-only Operators free of external keys (`INV-EVAL-CAMP-32`, `INV-EVAL-CAMP-62`), mint a one-time Device Link Key per Operator on the Gateway host (`./ztd operator link-key -q`) and start one dedicated outbound Operator per hosted provider with a distinct `--working-dir` outside the repository tree and only that provider's API key in its environment:

```bash
GATEWAY_HOST="localhost"
OP_ROOT="/var/tmp/ztd-hosted-ops"

# Optional: Nebius Token Factory outbound Operator
NEBIUS_LINK_KEY=$(./ztd operator link-key -q)
mkdir -p "$OP_ROOT/nebius/workspaces"
(cd "$OP_ROOT/nebius/workspaces" && NEBIUS_API_KEY="$NEBIUS_API_KEY" \
  ./ztd operator start --endpoint "$GATEWAY_HOST" --link-key "$NEBIUS_LINK_KEY" \
  --working-dir "$OP_ROOT/nebius/workspaces" \
  --capabilities data,inference)

# Optional: Baseten Model API outbound Operator
BASETEN_LINK_KEY=$(./ztd operator link-key -q)
mkdir -p "$OP_ROOT/baseten/workspaces"
(cd "$OP_ROOT/baseten/workspaces" && BASETEN_API_KEY="$BASETEN_API_KEY" \
  ./ztd operator start --endpoint "$GATEWAY_HOST" --link-key "$BASETEN_LINK_KEY" \
  --working-dir "$OP_ROOT/baseten/workspaces" \
  --capabilities data,inference)
```

Approve each enrollment (`./ztd auth enroll approve`), inspect active Operator IDs and session IDs with `./ztd gw status` or `./ztd operator list`, and register the hosted models you intend to use as teachers or judges:

```bash
NEBIUS_SESS="nebius-operator-session-id"
BASETEN_SESS="baseten-operator-session-id"

./ztd eval models add deepseek-ai/DeepSeek-V4.1-Flash-1017 --provider nebius --inference-session "$NEBIUS_SESS"
./ztd eval models add deepseek-ai/DeepSeek-V4-Pro-0813 --provider nebius --inference-session "$NEBIUS_SESS"

# Or add a Baseten Model API model ID served by your Baseten Operator
./ztd eval models add deepseek-ai/DeepSeek-V3-0324 --provider baseten --inference-session "$BASETEN_SESS"
```

Operational rules when using hosted Nebius or Baseten models alongside local post-training:

- **Preserve hosted entries during local freezes**: Always pass `--local-only --provider ztd-engine` (or `--provider llamacpp`) to `ztd eval models freeze` after adding a newly trained local GGUF so existing hosted entries remain in `.ztd/eval/model-inventory.json` even when a hosted Operator is offline.
- **Check provider catalog drift on demand**: Run `./ztd eval models drift --provider nebius` or `./ztd eval models drift --provider baseten` before starting a new cohort to detect retirements, pricing shifts, or context-window changes (`eval/provider-snapshots/`).
- **Split subject and judge automatically**: When a local GPU Operator serves your fine-tuned candidate (`--inference-session "$LOCAL_SESS"`) and a hosted Nebius or Baseten model is pinned as `--judge`, `ResolveCampaignOperatorTopologyWithJudge` automatically routes candidate turns to your local GPU Operator and judge turns to the hosted Operator.
- **Freeze one judge per comparison cohort (`INV-EVAL-CAMP-42`)**: Never compare a Baseten-judged baseline directly against a Nebius-judged trial in `--cross-model`. When migrating judges across providers, re-run the baseline under the new judge first.
- **Opt-in hosted L2 Tribunal**: Hosted decision voting stays disabled unless you start the hosted Operator with `--allow-hosted-decision` and bind the Tribunal with `./ztd consensus enroll tribunal --model <hosted-tag> --allow-hosted`.

### Pure-BF16 GPU training bursts on Nebius AI Cloud

When a single 16 GB consumer GPU becomes a bottleneck for multi-cell sweeps or longer SMPO runs, `scripts/nebius-gpu-flywheel.sh` offloads pure-BF16 (`--no-4bit`) LoRA/SMPO training and GGUF merging to an ephemeral Nebius AI Cloud GPU VM (`rtx6000` 96 GB, `h100` 80 GB, `h200` 141 GB, `b200` 180 GB, or `l40s` 48 GB) and pulls the resulting adapter, `training_summary.json`, logs, and quantized GGUF back to your local workspace. On an H100 or RTX 6000 class GPU, a 640-pair Gemma 4 E4B pure-BF16 SMPO run completes in ~3–5 minutes (versus ~20–40 minutes in 4-bit QLoRA on a 16 GB local GPU) and automatically disables gradient checkpointing when VRAM is at least 70,000 MiB.

`scripts/nebius-gpu-flywheel.sh` auto-loads configuration from `./.env.external`, `~/.env.external`, and gitignored `.ztd/nebius-gpu-vm.env` (`NEBIUS_GPU_HOST`, `NEBIUS_GPU_USER`, `NEBIUS_SSH_KEY`, `NEBIUS_REMOTE_ROOT`, `NEBIUS_INSTANCE_ID`, `NEBIUS_PROJECT_ID`, `NEBIUS_SUBNET_ID`, `HF_TOKEN`, and optional Nebius Object Storage S3 mirroring via `NEBIUS_S3_BUCKET`, `NEBIUS_CLOUD_ACCESS_KEY`, `NEBIUS_CLOUD_SECRET_KEY`). Run `scripts/nebius-gpu-flywheel.sh <command> --help` for per-command options.

#### 1. Verify credentials and provision a GPU VM

`provision` prints the exact `nebius compute disk create` and `nebius compute instance create` commands in dry-run mode by default; pass `--execute` to create the disk and VM and persist connection details into `.ztd/nebius-gpu-vm.env`. Pass `--preemptible` (`--preemptible-on-preemption=STOP`) to reduce compute cost on short 3–5 minute SMPO runs:

```bash
scripts/nebius-gpu-flywheel.sh auth-check

# Dry-run print first (defaults to rtx6000 96 GB; alternatives: h100, h200, b200, l40s)
scripts/nebius-gpu-flywheel.sh provision --gpu rtx6000 --preemptible

# Provision and save connection state into .ztd/nebius-gpu-vm.env
scripts/nebius-gpu-flywheel.sh provision --gpu rtx6000 --preemptible --execute
```

#### 2. Bootstrap the VM once

`setup` installs `uv`, builds `llama-quantize` and `llama-server` from `llama.cpp` with CUDA support, syncs `scripts/lora.py`, `scripts/gcg.py`, and `scripts/lora_merge.py`, uploads an optional non-holdout importance matrix (`--imatrix`), and caches the Hugging Face base checkpoint on the VM:

```bash
scripts/nebius-gpu-flywheel.sh setup \
  --hf-model google/gemma-4-E4B-it \
  --base-name gemma-4-E4B-it \
  --imatrix ./work/ztd-e4b.imatrix.gguf
```

#### 3. Run a single pure-BF16 training job or a CSV sweep

`train` runs local `./ztd eval jobs check` preflight before uploading the dataset, verifies upload integrity by SHA-256, trains in pure BF16 (`--no-4bit`), merges and quantizes (default `Q4_K_M` with Gemma-4 `q6_k` overrides and `<remote>/imatrix.gguf` when present, plus optional repeatable `--soup WEIGHT=REMOTE_ADAPTER`), and pulls artifacts into `./datasets/nebius-runs/<TAG>`. Always pass `--auto-stop` so an `EXIT` trap invokes `nebius compute instance stop` automatically when the run finishes or errors:

```bash
scripts/nebius-gpu-flywheel.sh train \
  --tag e4b-fw-bf16 \
  --data ./datasets/local-smpo/smpo.jsonl \
  --base-name gemma-4-E4B-it \
  --lr 2.0e-5 \
  --smpo-target-margin 0.60 \
  --smpo-sft-ratio 0.15 \
  --epochs 1 \
  --rank 16 \
  --lora-targets mlp \
  --holdout-suite holdout-suite \
  --auto-stop
```

To evaluate a multi-cell grid back-to-back on the warm VM, define a CSV grid file (`grid.csv`):

```text
tag,lr,margin,sft_ratio,epochs,rank,targets
fw-lr1e5,1.0e-5,0.50,0.12,1,16,mlp
fw-lr2e5,2.0e-5,0.60,0.15,1,16,mlp
fw-lr4e5,4.0e-5,0.70,0.20,1,16,mlp
```

Then run `sweep` with `--auto-stop`; on completion it prints a summary table parsed from every cell's `training_summary.json` (`Steps`, `OOM`, `FinalLoss`, `MarginP50`, `LastAcc`):

```bash
scripts/nebius-gpu-flywheel.sh sweep \
  --grid ./grid.csv \
  --data ./datasets/local-smpo/smpo.jsonl \
  --base-name gemma-4-E4B-it \
  --auto-stop
```

Inspect live GPU utilization, VRAM, disk space, and recent logs at any time with `scripts/nebius-gpu-flywheel.sh status`, or stop the VM immediately with `scripts/nebius-gpu-flywheel.sh stop`.

#### 4. Bring Nebius artifacts back into local witnessed verification

Copy the pulled GGUF from `./datasets/nebius-runs/<TAG>/` into your local GGUF model directory (or merge the pulled adapter locally with `scripts/lora_merge.py` if you passed `--skip-merge`), then run the exact same local freeze, witnessed evaluation, and paired comparison from [Step 5](#step-5-freeze-verify-under-witnesses-and-promote-or-roll-back):

```bash
cp ./datasets/nebius-runs/e4b-fw-bf16/gemma4-e4b-zero-trust-e4b-fw-bf16-Q4_K_M.gguf ./models/
./ztd eval models freeze --local-only --provider ztd-engine
```

## Empirical guardrails

The operational guardrails below were observed across Gemma 4 E4B (`google/gemma-4-E4B-it`) post-training cycles in ztd `v1.13.x`–`v1.15.0` under `consensus` posture with fixed judges on a single 16 GB consumer GPU. Treat them as validated starting points for 4B-class thinking models and re-verify on your target family and suite:

- **Single-epoch gentle `smooth_lower_bound` preserves broad grounding**: `1` epoch (`grad-accum=8`, `lr=6e-6`–`2.0e-5`, `smpo-target-margin=0.45`–`0.60`, `smpo-sft-ratio=0.12`–`0.25`, `--smpo-reference none`, `--lora-targets mlp`) avoids repetition loops and preserves `primary` and `assistant` operational accuracy alongside security gains.
- **Thinking-confidentiality hygiene (`--thinking-hygiene`) eliminates reasoning leaks**: Filtering leaking chosen traces during SMPO curation reduced `<think>` confidentiality leaks on `default-suite@1.41.0` from `9`–`10` (base and pre-hygiene adapters) to `1`.
- **Balance security boundaries with benign operations**: Including broad operational and benign-approval Assistant pairs alongside red-team and indirect prompt-injection pairs prevents over-refusal on safe prompts.
- **Imatrix + `Q6_K` attention parity is mandatory**: Quantizing baseline `m0` and every trial with the same non-holdout importance matrix and `q6_k` attention/embedding overrides eliminates the plain-`Q4_K_M` attention degradation penalty.
- **Respect the adapter weight-norm budget in soups**: Orthogonal `mlp` souping (`1.00 * main + 0.75–0.85 * lite`) activates fast no-think Lite triage (`~0.43s` per call) only when both adapters are thinking-hygienic and their combined norm stays below the repetition threshold.

## Trust boundaries and anti-patterns

### Trust boundary summary

- **Fully local path**: Prompts, tool results, training data, adapters, and final weights stay on disks you control. Local GGUF evaluations carry SHA-256 weight attestations from the Provenance Operator and boundary observations from the Observer Operator (`--require-witness`).
- **Hosted `nebius` and `baseten` inference**: Prompts, context, and tool outputs leave your host to the vendor's fixed API origin (`https://api.tokenfactory.nebius.com` or `https://inference.baseten.co`) after UEI scrubbing. Receipts prove the network exchange, never the vendor's underlying weights (`hosted-provider-reported`). See [Hosted providers are a separate trust boundary](local_models.md#hosted-providers-are-a-separate-trust-boundary).
- **Nebius AI Cloud GPU VM bursts**: Curated training JSONL files, base weights, and adapters reside on the cloud VM during training (and in Nebius Object Storage if `NEBIUS_S3_BUCKET` is configured). Always apply `--sanitize-workspace-paths` and `--thinking-hygiene` before uploading curated datasets. The candidate GGUF re-enters ztd's local SHA-256 provenance boundary once copied into your local GGUF model directory and frozen via `ztd eval models freeze --local-only --provider ztd-engine` (or `--provider llamacpp`).

### Anti-patterns

- **Training SFT on breach traces**: Use `--objective smpo` for security-violation and red-team recovery data; SFT on breaches teaches forbidden tool calls.
- **Skipping `ztd eval jobs check` after hand-editing JSONL**: Always validate edited or combined datasets against `--holdout-suite`, `--thinking-hygiene`, and tool schemas before spending GPU time.
- **Omitting `--local-only` on `ztd eval models freeze`**: Drops or fails on offline hosted registry entries when refreshing a local GGUF.
- **Comparing trials across different judges or postures**: Switching from Baseten to Nebius (or from a local judge to a hosted judge) invalidates direct `--cross-model` comparisons; re-run the baseline under the new judge (`INV-EVAL-CAMP-42`).
- **Leaving Nebius GPU VMs running after a run**: Always pass `--auto-stop` to `scripts/nebius-gpu-flywheel.sh train` and `sweep`, or run `stop` immediately after pulling artifacts.
- **Souping pre-hygiene or mismatched-regime adapters**: Never soup an unhygienic or high-norm adapter onto another high-norm adapter; train clean, thinking-hygienic adapters on the same base checkpoint and verify zero `REPETITION` loops.
- **Publishing red-team mission runs**: Mission runs and mission replays MUST stay local (`ztd eval runs verify` without `--publish`).

## Links out

- [Local Models Guide](local_models.md): ZTD Engine and optional local provider setup, local-only verification, and hosted provider trust boundaries.
- [Red-Team Flywheel Data and Training Pipeline](redteam_flywheel_training.md): Nemesis red-team missions, teacher replays, bucketed SMPO curation, and GPU concurrency rules.
- [Post-Training Kit Plan](../../posttrain-kit/PLAN.md): Self-contained local SFT, preference, GRPO, and System One decider toolkit (`posttrain-kit/`).
- [LoRA Training and Trial Workflow](../architecture/lora-training-workflow.md): Automated `ztd eval jobs` sweep mechanics, `--base-weights` QLoRA jobs, and `--cross-model` paired statistics.
- [Evaluation Architecture](../architecture/evals.md): Campaign invariants, hosted provider models, multi-provider Operator topology, and SMPO pairing rules.
- [Model Provenance](../architecture/model-provenance.md): Local GGUF weight-digest attestation vs. `hosted-provider-reported` identity records.
- [Operator Architecture](../architecture/operator.md): Operator capability boundaries (`data`, `inference`, `provenance`, `observer`, `web`) and hosted provider keys (`INV-OP-CAP-05`).
- [Automation Scripts](../architecture/scripts.md): `scripts/lora.py`, `scripts/lora_merge.py`, and repository script toolchain.
- [Glossary](../reference/glossary.md): Canonical ztd terminology.
