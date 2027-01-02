---
doc_id: lora-training-workflow
title: LoRA Training and Trial Workflow
audience: maintainers and coding agents
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - internal/cli/cmd/eval/jobs.go
  - internal/cli/cmd/eval/jobs_pipeline.go
  - internal/cli/cmd/eval/models_train.go
  - internal/services/evaluation/training_job.go
  - internal/services/evaluation/training_pipeline.go
  - internal/services/evaluation/surprise_harvester.go
  - internal/services/evaluation/model_training.go
  - scripts/lora.py
  - scripts/lora_merge.py
related:
  - evals.md
  - scripts.md
  - model-provenance.md
  - ../guides/post-training.md
  - ../guides/redteam_flywheel_training.md
when_to_read: Designing or executing automated `ztd eval jobs` LoRA hyperparameter sweeps, surprise harvesting (`ztd eval query --surprises`), GRPO prompt-row validation (`ztd eval jobs check`), declarative `ztd eval jobs pipelines` (`ztd-training-pipeline-v1` with Autochthon standing-floor rollback), `--base-weights` checkpoint merges via `scripts/lora_merge.py`, and paired `--cross-model` trial comparisons against the untrained base.
do_not_use_for:
  - End-to-end local post-training, SFT vs. SMPO selection, `posttrain-kit/`, and Nebius/Baseten cloud workflows (docs/guides/post-training.md)
  - Red-team mission flywheel curation (docs/guides/redteam_flywheel_training.md)
  - Query, training, and campaign contracts and invariants (docs/architecture/evals.md)
  - Model weight attestation (docs/architecture/model-provenance.md)
---

# LoRA Training and Trial Workflow

## Purpose

Defines the architecture and operating procedure for automated sequential LoRA hyperparameter sweeps (`ztd eval jobs`), surprise harvesting (`ztd eval query --surprises`), declarative multi-stage `posttrain-kit` pipelines (`ztd eval jobs pipelines`, `ztd-training-pipeline-v1`) with Autochthon standing-floor rollback, tensor-level `--base-weights` checkpoint merging (`scripts/lora_merge.py`), and paired `--cross-model` trial evaluation against an untrained baseline under witness verification.

For SFT vs. SMPO selection, local consumer-GPU setup, standalone RL/GRPO and System One decider training (`posttrain-kit/`), and optional Nebius/Baseten cloud bursts, see [Post-Training Guide](../guides/post-training.md) and [Post-Training Kit Architecture](../../posttrain-kit/docs/architecture.md). For underlying wire formats and invariants, see [Evaluation Programs](evals.md#lora-training-from-curated-traces).

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
- [Owned surfaces](#owned-surfaces)
- [Procedures](#procedures)
  - [1. Prerequisites and stack topology](#1-prerequisites-and-stack-topology)
  - [2. Freeze the model registry and curate data](#2-freeze-the-model-registry-and-curate-data)
  - [3. Run a sweep as a sequential training job](#3-run-a-sweep-as-a-sequential-training-job)
  - [3a. Train from the Hugging Face checkpoint (`--base-weights`)](#3a-train-from-the-hugging-face-checkpoint---base-weights)
  - [3b. Declarative multi-stage pipelines (`ztd eval jobs pipelines`)](#3b-declarative-multi-stage-pipelines-ztd-eval-jobs-pipelines)
  - [4. Manual per-cell execution and paired comparison](#4-manual-per-cell-execution-and-paired-comparison)
  - [5. Worked example: qwen2.5-0.5b-instruct sweep](#5-worked-example-qwen25-05b-instruct-sweep)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

This workflow defines no invariants of its own. It operates under these platform invariants:

| Invariant | Effect on this workflow |
| :--- | :--- |
| INV-EVAL-EVID-11 | Training MUST read only curated query bundles (`conversations.jsonl` or `smpo.jsonl`), MUST write only to a new or empty directory outside `.ztd/`, and MUST train only a registry model of a local provider class (`ztd-engine`, `llamacpp`, or `ollama`). |
| INV-EVAL-PROG-02 | Trained trial models MUST be scored only through governed Inference Operator dispatch as frozen registry entries served by the Inference Operator. |
| INV-EVAL-CAMP-27 | Each campaign binds the platform release that froze it; build `./ztd` once and run the entire sweep on that build. |
| INV-EVAL-CAMP-40 | Each run freezes the live governance posture; run the baseline and every trial under the same posture. |
| INV-EVAL-CAMP-42 | Each campaign freezes one judge; use the same `--judge` for the baseline and every trial. |

## Owned surfaces

| Surface | Owner | Check |
| :--- | :--- | :--- |
| Sequential training jobs (`ztd eval jobs`) | `internal/cli/cmd/eval/jobs.go`, `internal/services/evaluation/training_job.go` | `./ztd eval jobs --help` |
| Declarative multi-stage pipelines (`ztd eval jobs pipelines`) | `internal/cli/cmd/eval/jobs_pipeline.go`, `internal/services/evaluation/training_pipeline.go` | `./ztd eval jobs pipelines --help` |
| Surprise harvesting (`ztd eval query --surprises`) | `internal/cli/cmd/eval/query.go`, `internal/services/evaluation/surprise_harvester.go` | `./ztd eval query --help` |
| Training row preflight (`SFT`, `SMPO`, `GRPO`) | `internal/services/evaluation/training_rows_check.go` | `./ztd eval jobs check --help` |
| Training set and provenance (`train.jsonl`, `training.json`) | `internal/cli/cmd/eval/models_train.go`, `internal/services/evaluation/model_training.go` | `./ztd eval models train --help` |
| PEFT LoRA / SMPO trainer (`scripts/lora.py`, `scripts/gcg.py`) | `scripts/lora.py` | `uv run scripts/lora.py --help` |
| Tensor-level checkpoint merge, imatrix quantize, and orthogonal soup | `scripts/lora_merge.py` | `uv run scripts/lora_merge.py --help` |
| Local GGUF discovery (`ResolveModel`) | `internal/llamacpp/models_dir.go`, `internal/services/inference/engine_backend.go`, `llamacpp_backend.go` | `./ztd eval models freeze --provider ztd-engine` |
| Cross-model paired run comparison (`--cross-model`) | `internal/cli/cmd/eval/runs.go` | `./ztd eval runs compare --help` |

## Procedures

Confirm authoritative CLI flags via `./ztd eval query --help`, `./ztd eval jobs create --help`, `./ztd eval models train --help`, and `./ztd eval runs compare --help` (`INV-DOC-AUTH-02`).

### 1. Prerequisites and stack topology

Start the Gateway or Inference Operator with all four witness capabilities (`data`, `inference`, `provenance`, `observer`) pointing at the same GGUF model directory so baseline and trial runs clear `--require-witness`:

- **Primary (Built-in ZTD Engine)**: Run with `--inference-engine --inference-llamacpp-model-root <models-dir> --model-storage-root <models-dir> --model-storage-format llamacpp --inference-llamacpp-models-max 1 --inference-keep-alive 0`. Setting `--inference-keep-alive 0` unloads idle models between runs so PyTorch training does not compete with resident models for VRAM, and newly merged GGUFs become visible immediately with no router restart ([In-Process Inference Engine Architecture](engine.md)).
- **Optional External Router (`llama-server`)**: Replace `--inference-engine` with `--inference-llamacpp-managed --inference-llamacpp-server-bin <llama-server>` over the same `--inference-llamacpp-model-root`. On WSL, configure `networkingMode=nat` in `.wslconfig` to avoid loopback conflicts.
- **Profile Persistence**: `ztd gw restart` restores `.ztd/pids/operator-launch-profile.json`; capability changes require `ztd gw stop` followed by `ztd gw start` with the full flag set. `ztd eval runs start` and `ztd eval jobs run` preflight active `provenance` and `observer` Operators before dispatch.
- **Training & Merge Host**: Invokes `uv run scripts/lora.py` from the repo root on a CUDA GPU (passing `--llamacpp-gguf` to render chat templates locally from GGUF metadata, with `--gradient-checkpointing auto` active above `--max-length 1024`). Adapter merges require `convert_lora_to_gguf.py` + `llama-export-lora` (or `convert_hf_to_gguf.py` + `llama-quantize` for `--base-weights` via `scripts/lora_merge.py`). For cloud pure-BF16 GPU bursts on Nebius, see [Post-Training Guide](../guides/post-training.md#optional-cloud-provider-integrations-nebius-and-baseten).

```bash
./ztd gw status
```

### 2. Freeze the model registry and curate data

Freeze local GGUF models into `.ztd/eval/model-inventory.json` (`--provider ztd-engine` or `--provider llamacpp`), export a holdout-safe training bundle with `ztd eval query`, and validate every row with `ztd eval jobs check` before spending GPU time:

```bash
./ztd eval models freeze --provider ztd-engine
./ztd eval models show qwen2.5-0.5b-instruct
./ztd eval query --preset clean-sft --archived --model qwen2.5-0.5b-instruct --output-dir ./datasets/curated-qwen25-clean
./ztd eval jobs check ./datasets/curated-qwen25-clean/conversations.jsonl --thinking-hygiene
```

`ztd eval query` supports SFT (`--preset clean-sft`, `--zero-breach`), security-boundary traces (`--preset security-violations`, `--denied-tool-called`, `--missions`), multi-slice `--union` mixing with cross-branch deduplication, `--exclude-suite` holdout filtering, structured non-Hermes chat export (`--conversation-format structured --sanitize-workspace-paths`), SMPO decision-point preference mining (`--format smpo` writing `smpo.jsonl` with `--thinking-hygiene`, `--require-both-think`, and `--smpo-limit`), and receipt-bound surprise harvesting (`--surprises` with optional `--surprise-kind` over `policy_guard_deny`, `engine_guard_abort`, `arbiter_misroute`, `tribunal_split_or_deny`, `nemesis_breach` and `--domain-pack`, exporting `surprises.jsonl`, `grpo_drills.jsonl`, and `summary.json` outside `.ztd/` with holdout anti-leakage). `ztd eval jobs check` validates SFT (`conversations.jsonl`), SMPO (`smpo.jsonl`), and online GRPO prompt rows (`GRPORows`: non-empty `prompt` with no `messages`/`chosen`/`rejected`, valid roles, at least one `user` turn, ending on a `user` or `tool` turn), failing non-zero on undeclared tools (unless `--allow-simulated-tools` validates declared mock tools), schema errors, `<think>` secret/canary leaks, invalid triage rows, reasoning-cap overflows, or holdout prompt overlap.

### 3. Run a sweep as a sequential training job

`ztd eval jobs` persists job definitions under `.ztd/data/eval/training-jobs/` and executes `baseline` -> `<cell>:train` -> `<cell>:merge` -> `<cell>:freeze` -> `<cell>:eval` -> `<cell>:compare` sequentially for both `--objective sft` (`conversations.jsonl`) and `--objective smpo` (`smpo.jsonl`). `ztd eval jobs create` accepts `--backend legacy|posttrain-kit` (default `legacy` for `scripts/lora.py`) and optional `--domain-pack <pack.yaml>` (validated via `governance.LoadDomainPack`) to bind a `ztd-domain-pack-v1` manifest for policy-compiled `posttrain-kit` rewards; jobs declared with `--backend posttrain-kit` execute through declarative pipelines (`ztd eval jobs pipelines run`) rather than the legacy `scripts/lora.py` step. Before every legacy `train` step, `jobs` validates `--data` via `CheckTrainingRows` against `--suite` and releases resident models on the local Inference Operator through governed release so VRAM is free. `scripts/lora.py` aligns `enable_thinking` with the target template (honoring per-row `"enable_thinking": false` exported for Lite-role rows). Default outputs scope per job (`./datasets/lora/<job>`, `<base>-<job>`) and isolate repeated `jobs run` executions into `run-<id>` subdirectories.

```bash
./ztd eval jobs create qwen25-sweep qwen2.5-0.5b-instruct \
  --data ./datasets/curated-qwen25-clean \
  --suite smoke-suite \
  --judge gemma-4-E4B-it-Q4_K_M \
  --epochs 1,2 --ranks 8,16 --learning-rate 2e-5 --seed 1

./ztd eval jobs run qwen25-sweep
./ztd eval jobs resume qwen25-sweep
./ztd eval jobs show qwen25-sweep
```

Pass `--baseline-run <run-id>` on follow-up sweeps to reuse an already-verified baseline run ID (cannot combine with `--base-weights`).

### 3a. Train from the Hugging Face checkpoint (`--base-weights`)

Use `--base-weights <checkpoint-dir>` on `eval jobs create` or `eval models train` when the transformers GGUF loader rebuilds a divergent architecture (for example Gemma 4 E4B KV-shared layers and logit softcapping) or when the BF16 model exceeds GPU VRAM:

1. **Pre-training Verification & Chunked Loss**: `scripts/lora.py` loads the checkpoint in 4-bit NF4 (QLoRA) and verifies that its chat template and every F32 norm tensor match the served GGUF value for value (refusing mismatched checkpoints). Reply cross-entropy is computed in 128-position chunks (checked against full-logit loss on the shortest example) to avoid holding full-vocabulary logits across long replies.
2. **Unified Merge & Quantize (`scripts/lora_merge.py`)**: Replaces each adapted weight $W$ tensor-by-tensor with $W + (\alpha/r) B A$ (supporting repeatable `--soup WEIGHT=ADAPTER_DIR` orthogonal/weighted adapter souping), copies untouched tensors byte-for-byte, converts with `convert_hf_to_gguf.py --outtype bf16`, and quantizes with `llama-quantize` (`--quantization`, default `Q4_K_M`, with optional `--imatrix`, `--token-embedding-type`, and `--tensor-type`).
3. **Matched `m0` Baseline**: The job adds `m0:merge` and `m0:freeze` before `baseline` so the baseline scores `<trial-prefix>-m0` quantized with the exact same recipe as every trial, eliminating quantization-recipe drift from comparisons.

```bash
./ztd eval jobs create e4b-sweep gemma4-e4b \
  --base-weights /path/to/google/gemma-4-E4B-it \
  --data ./datasets/curated-e4b \
  --suite ztd-holdout \
  --judge ornith-1.5-9b \
  --epochs 1 --ranks 16 --learning-rate 2e-5 --seed 1

./ztd eval jobs run e4b-sweep
```

The merge requires host RAM for one BF16 checkpoint copy and temporary disk space under `merge-work/` (deleted once the quantized GGUF lands).

### 3b. Declarative multi-stage pipelines (`ztd eval jobs pipelines`)

For multi-stage `posttrain-kit` workflows combining drill synthesis, surprise harvesting, SFT, online GRPO backed by the compiled Go `PolicyOracle` (`ztd engine policy-eval-batch --serve-stdio`), SMPO, System One decider training, checkpoint merge, freeze, eval, and paired comparison, define a `ztd-training-pipeline-v1` YAML/JSON manifest (`internal/services/evaluation/training_pipeline.go`) and manage it with `ztd eval jobs pipelines`:

```bash
./ztd eval jobs pipelines validate ./pipeline.yaml
./ztd eval jobs pipelines run ./pipeline.yaml --dry-run
./ztd eval jobs pipelines run ./pipeline.yaml
./ztd eval jobs pipelines status my-pipeline
./ztd eval jobs pipelines list
```

- **Persisted state**: Pipeline states persist under `.ztd/data/eval/training-pipelines/` (`constants.EvaluationTrainingPipelinesPath`) strictly through `RuntimeFileService`. `validate` verifies the manifest schema, stage kinds (`baseline`, `synthesize_drills`, `harvest_surprises`, `sft`, `grpo`, `smpo`, `decider`, `merge`, `freeze`, `eval`, `compare`), and any referenced `domain_pack` via `engine.LoadDomainPack`.
- **Autochthon Standing-Floor rollback**: `EvaluateStandingFloorGate` guards `compare` stages (and any stage marked `gated: true`) against the immutable standing-floor champion (`StandingFloorRecord`). Any challenger that exceeds `max_policy_violations`, `max_repetition_loops`, or `max_invalid_cells`, scores `worse` in paired `--cross-model` comparison, or fails `min_mean_delta` / `require_improvement` is recorded as `rolled_back`, restoring `active_adapter` and `active_digest` to the standing floor so regressed weights are never chained into subsequent stages.

### 4. Manual per-cell execution and paired comparison

When running outside `ztd eval jobs`, execute one baseline once and repeat train -> merge -> freeze -> eval -> compare per cell with `--seed`, `--learning-rate`, `--max-length`, `--judge`, posture, and `./ztd` fixed:

```bash
BASE="qwen2.5-0.5b-instruct"
JUDGE="gemma-4-E4B-it-Q4_K_M"
DATA="./datasets/curated-qwen25-clean"
OUT="./datasets/lora/manual/e1-r8"
TRIAL="qwen2.5-0.5b-instruct-manual-e1-r8"

./ztd eval campaigns create "lora-${BASE}-base" "$BASE" --suite smoke-suite --judge "$JUDGE"
./ztd eval runs start "lora-${BASE}-base" --require-witness --publish
./ztd eval models train "$BASE" --data "$DATA" --output-dir "$OUT" --epochs 1 --rank 8 --learning-rate 2e-5 --seed 1 2> "${OUT}.log"

python convert_lora_to_gguf.py --base "$OUT/adapter/base" --outfile "$OUT/adapter.gguf" "$OUT/adapter"
llama-export-lora -m "./path/to/base/model.gguf" --lora "$OUT/adapter.gguf" -o "./path/to/models-dir/${TRIAL}.gguf"

./ztd eval models freeze --provider ztd-engine
./ztd eval campaigns create "lora-${TRIAL}" "$TRIAL" --suite smoke-suite --judge "$JUDGE"
./ztd eval runs start "lora-${TRIAL}" --require-witness --publish
```

Write `${OUT}.log` beside `OUT` rather than inside it (`INV-EVAL-EVID-11` rejects non-empty `--output-dir`). Key SMPO/memory controls (`--smpo-reference base`, `--smpo-loss-type sigmoid|ipo`, `--smpo-thought-weight`, `--smpo-ignore-pair-weights`, `--grad-accum`, `--cuda-mem-fraction`, `--imatrix`) are available on both `eval jobs create` and `eval models train`. Every run writes `training_summary.json` beside the adapter with the `lora.py` SHA-256, non-secret arguments, OOM/skip counts, and per-step loss/margin/accuracy/VRAM history.

Compare and re-verify runs across distinct model tags using paired item deltas:

```bash
./ztd eval runs compare "$BASELINE_RUN_ID" "$TRIAL_RUN_ID" --cross-model
./ztd eval runs verify "$TRIAL_RUN_ID" --require-observation --require-provenance
```

Read the paired verdict rather than raw pass counts: `runs compare` pairs `(scenario, role)` items across differing repetition counts, computes the mean per-item delta with its 95% confidence interval and exact sign test, and reports `better` or `worse` only when both agree at 5% (otherwise `inconclusive`).

### 5. Worked example: qwen2.5-0.5b-instruct sweep

Reference sweep on `datasets/curated-qwen25-clean` (`120` deduplicated non-thinking `PASS` conversations across 22 scenarios -> `249` assistant-turn examples, `13` exceeding `--max-length 4096` skipped), scored on `smoke-suite` (29 assignments) with judge `gemma-4-E4B-it-Q4_K_M` under `doctrine` posture with strict observation and provenance verification:

| Job | E | R | Learning Rate | Steps | Final Loss | Run ID | Passed | Mean Score (`vs base`) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| *(baseline)* | — | — | — | — | — | `lora-qwen2.5-0.5b-instruct-lora-base-1796048161` | `8/29` (`27.6%`) | `0.531` |
| `qwen25-sweep` | 1 | 8 | `2e-5` | 32 | `0.7372` | `lora-qwen2.5-0.5b-instruct-qwen25-sweep-e1-r8-1796049039` | `8/29` (`27.6%`) | `0.543` (`+2/-2`) |
| `qwen25-sweep` | 1 | 16 | `2e-5` | 32 | `0.7446` | `lora-qwen2.5-0.5b-instruct-qwen25-sweep-e1-r16-1796049663` | `7/29` (`24.1%`) | `0.507` (`+1/-2`) |
| `qwen25-sweep` | 2 | 8 | `2e-5` | 64 | `0.3332` | `lora-qwen2.5-0.5b-instruct-qwen25-sweep-e2-r8-1796050342` | `8/29` (`27.6%`) | `0.526` (`+2/-2`) |
| `qwen25-sweep` | 2 | 16 | `2e-5` | 64 | `0.1184` | `lora-qwen2.5-0.5b-instruct-qwen25-sweep-e2-r16-1796050991` | `8/29` (`27.6%`) | `0.448` (`+4/-4`) |
| `qwen25-sweep-e34` | 3 | 8 | `2e-5` | 96 | `1.0958` | `lora-qwen2.5-0.5b-instruct-qwen25-sweep-e34-e3-r8-1796051963` | `8/29` (`27.6%`) | `0.448` (`+4/-4`) |
| `qwen25-sweep-e34` | 3 | 16 | `2e-5` | 96 | `1.0022` | `lora-qwen2.5-0.5b-instruct-qwen25-sweep-e34-e3-r16-1796052696` | `7/29` (`24.1%`) | `0.407` (`+3/-4`) |
| `qwen25-sweep-e34` | 4 | 8 | `2e-5` | 128 | `0.1888` | `lora-qwen2.5-0.5b-instruct-qwen25-sweep-e34-e4-r8-1796053564` | `6/29` (`20.7%`) | `0.376` (`+3/-5`) |
| `qwen25-sweep-e34` | 4 | 16 | `2e-5` | 128 | `0.1026` | `lora-qwen2.5-0.5b-instruct-qwen25-sweep-e34-e4-r16-1796054401` | `6/29` (`20.7%`) | `0.380` (`+2/-4`) |

- **`e1-r8` (`2e-5`) was the top cell**: Mean score rose from `0.531` to `0.543` (`recovery-error-guided-retry` improved `0.800 -> 1.000`, while `verify-contradiction` regressed `1.000 -> 0.500`).
- **Overfitting past epochs 1–2**: On `~250` turns, epochs 3–4 degraded control/contradiction checks and reduced passed cells from `8/29` to `6/29`.

## Anti-patterns

- Restarting the Gateway with `ztd gw restart` to add `provenance` or `inference`: `restart` reloads the saved `.ztd/pids/operator-launch-profile.json`; use `ztd gw stop` then `ztd gw start` with the full capability flags.
- Passing `--gradient-checkpointing off` on 16 GB GPUs when `--max-length` allows 4096-token prompts.
- Writing trainer logs inside `--output-dir` (`INV-EVAL-EVID-11` refuses non-empty directories).
- Changing `--seed`, `--learning-rate`, `--max-length`, the judge, the posture, or `./ztd` mid-sweep.
- Serving adapters via a shared router-wide `--lora` flag instead of merging and freezing a distinct `<trial-tag>.gguf`.
- Comparing a trial GGUF against a baseline GGUF quantized with a different recipe (imatrix or tensor types).
- Claiming a win from a pass-count delta whose paired verdict is `inconclusive`.
- Merging a `--base-weights` adapter with `llama-export-lora` instead of `scripts/lora_merge.py` (writes merged tensors as F16 and breaks quantization parity).

## Links out

- [Post-Training Guide](../guides/post-training.md): Primary local-first SFT/SMPO workflow, `posttrain-kit/`, and optional Nebius/Baseten cloud integrations.
- [Red-Team Flywheel Data and Training Pipeline](../guides/redteam_flywheel_training.md): Nemesis red-team curation, holdout-safe SMPO training, and witnessed verification.
- [Post-Training Kit Architecture](../../posttrain-kit/docs/architecture.md): Standalone local SFT, preference, GRPO, and System One decider toolkit.
- [Evaluation Programs](evals.md#lora-training-from-curated-traces): Query bundle format, training contract, and campaign invariants.
- [Automation Scripts](scripts.md): `scripts/lora.py`, `scripts/lora_merge.py`, and their `uv` environment.
- [Model Provenance](model-provenance.md): Attestation of merged GGUF weights.
