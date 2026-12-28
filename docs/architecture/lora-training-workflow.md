---
doc_id: lora-training-workflow
title: LoRA Training and Trial Workflow
audience: maintainers and coding agents
status: current
version: v1.12.0
last_updated: 2026-12-07
owners:
  - internal/cli/cmd/eval/jobs.go
  - internal/cli/cmd/eval/models_train.go
  - internal/services/evaluation/training_job.go
  - internal/services/evaluation/model_training.go
  - scripts/lora.py
  - scripts/lora_merge.py
related:
  - evals.md
  - scripts.md
  - model-provenance.md
when_to_read: Exporting a curated `ztd eval query` bundle, running a sequential LoRA hyperparameter sweep with `ztd eval jobs` (or manually), merging adapters to GGUF for llama.cpp, and comparing trial campaigns against the untrained base.
do_not_use_for:
  - Query, training, and campaign contracts and invariants (evals.md)
  - Trainer internals and uv environment (scripts.md)
  - Model weight attestation (model-provenance.md)
---

# LoRA Training and Trial Workflow

## Purpose

Defines the end-to-end operating procedure for LoRA fine-tuning and governed evaluation in ztd: curating a training bundle, running a baseline campaign, training and merging per-cell LoRA adapters into standalone GGUFs, freezing registry digests, scoring trial campaigns under witness verification, and comparing trials against the untrained base with `--cross-model`. `ztd eval jobs` automates this entire sequence as a persisted, resumable job. For underlying contracts and wire formats, see [Evaluation Programs](evals.md#lora-training-from-curated-traces).

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
- [Owned surfaces](#owned-surfaces)
- [Procedures](#procedures)
  - [1. Prerequisites and stack topology](#1-prerequisites-and-stack-topology)
  - [2. Freeze the llama.cpp registry and curate data](#2-freeze-the-llamacpp-registry-and-curate-data)
  - [3. Run a sweep as a sequential training job](#3-run-a-sweep-as-a-sequential-training-job)
  - [3a. Train from the Hugging Face checkpoint (`--base-weights`)](#3a-train-from-the-hugging-face-checkpoint---base-weights)
  - [4. Manual per-cell execution](#4-manual-per-cell-execution)
  - [5. Worked example: qwen2.5-0.5b-instruct sweep](#5-worked-example-qwen25-05b-instruct-sweep)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

This workflow defines no invariants of its own. It operates under these platform invariants:

| Invariant | Effect on this workflow |
| :--- | :--- |
| INV-EVAL-EVID-11 | Training reads only `conversations.jsonl` from query bundles, writes only to a new or empty directory outside `.ztd/`, and trains only a registry model of a local class (`ztd-engine`, `llamacpp`, or `ollama`). |
| INV-EVAL-PROG-02 | The trained model is scored only through governed Inference Operator dispatch; it must be a registry entry the Inference Operator serves. |
| INV-EVAL-CAMP-27 | Each campaign binds the platform release that froze it. Build `./ztd` once and run the whole sweep on that build. |
| INV-EVAL-CAMP-40 | Each run freezes the live posture. Run the baseline and every trial under the same posture. |
| INV-EVAL-CAMP-42 | Each campaign freezes one judge. Use the same `--judge` for the baseline and every trial. |

## Owned surfaces

| Surface | Owner | Check |
| :--- | :--- | :--- |
| Sequential training jobs (`ztd eval jobs`) | `internal/cli/cmd/eval/jobs.go`, `internal/services/evaluation/training_job.go` | `./ztd eval jobs --help` |
| Training set and provenance (`train.jsonl`, `training.json`) | `internal/cli/cmd/eval/models_train.go`, `internal/services/evaluation/model_training.go` | `./ztd eval models train --help` |
| PEFT LoRA trainer (`scripts/lora.py`, `scripts/gcg.py`) | `scripts/lora.py` | `uv run scripts/lora.py --help` |
| Checkpoint merge, convert, and quantize for `--base-weights` jobs | `scripts/lora_merge.py` | `uv run scripts/lora_merge.py --help` |
| llama.cpp model layout and router discovery (`ResolveModel`, `reconcileRouterModels`) | `internal/llamacpp/models_dir.go`, `internal/services/inference/llamacpp_backend.go` | `./ztd eval models freeze --provider llamacpp` |
| Cross-model run comparison (`--cross-model`) | `internal/cli/cmd/eval/runs.go` | `./ztd eval runs compare --help` |

## Procedures

### 1. Prerequisites and stack topology

Ensure the running Gateway/Inference Operator exposes all four witness capabilities (`data`, `inference`, `provenance`, `observer`) over the same llama.cpp model directory so every baseline and trial run clears `--require-witness`:

- **Managed llama.cpp router**: Start the Gateway (or remote Operator) with `--capabilities data,inference,provenance,observer`, `--inference-llamacpp-managed`, `--inference-llamacpp-server-bin <llama-server>`, `--inference-llamacpp-model-root <models-dir>`, `--inference-llamacpp-models-max 1`, `--inference-keep-alive 0`, `--model-storage-root <models-dir>`, and `--model-storage-format llamacpp`. Setting `--inference-keep-alive 0` unloads idle models between runs so PyTorch training does not compete with resident models for VRAM.
- **Profile persistence**: `ztd gw restart` restores `.ztd/pids/operator-launch-profile.json`, so capability changes require `ztd gw stop` followed by `ztd gw start` with the full flag set. `ztd eval runs start` and `ztd eval jobs run` preflight active `provenance` and `observer` Operators before dispatching assignments and fail immediately if either witness is absent.
- **Training host**: Invokes `uv run scripts/lora.py` from the repo root with a CUDA GPU capable of holding the base model in bf16. For managed llama.cpp routers, `models train` and `eval jobs` pass `--llamacpp-gguf` so `scripts/lora.py` renders chat templates locally from the GGUF tokenizer without reloading the base model on `llama-server`. Under `--gradient-checkpointing auto`, activation checkpointing stays enabled when `--max-length` exceeds `1024` to prevent 16 GB GPUs from spilling into host memory.
- **Adapter merge tools**: Converting and merging adapters requires `convert_lora_to_gguf.py` from a llama.cpp checkout and the `llama-export-lora` binary (`eval jobs` checks host `PATH`, the llama.cpp checkout, and WSL `llama-export-lora` on Windows).
- **Cloud GPU training (`scripts/nebius-gpu-flywheel.sh`)**: For faster pure-BF16 (`--no-4bit`) training and hyperparameter sweeps on Nebius AI Cloud H100 (80 GB) or L40S (48 GB) VMs, use `scripts/nebius-gpu-flywheel.sh` (`provision`, `setup`, `train`, `sweep`, `status`, `stop`, with `--auto-stop` credit protection). It runs local `ztd eval jobs check` preflight, trains via `scripts/lora.py`, merges and quantizes via `scripts/lora_merge.py`, and pulls the verified adapter, `training_summary.json`, and `Q4_K_M` GGUF back locally.
- **WSL networking**: If the Inference Operator runs under WSL, configure `networkingMode=nat` in `.wslconfig`; `mirrored` shares loopback with Windows and can fail router startup with `port_in_use`.

Verify active capabilities before starting a sweep:

```bash
./ztd gw status
```

### 2. Freeze the llama.cpp registry and curate data

Freeze available router models into `.ztd/eval/model-inventory.json` (`ListProviderModelInventory` hashes model shards in parallel with a 4 MiB read buffer and restarts a managed router automatically when new GGUFs appear on disk under `--models-dir`), then export a clean, single-family training bundle:

```bash
./ztd eval models freeze --provider llamacpp
./ztd eval models show qwen2.5-0.5b-instruct
./ztd eval models show gemma-4-E4B-it-Q4_K_M
./ztd eval query --preset clean-sft --archived --model qwen2.5-0.5b-instruct --output-dir ./datasets/curated-qwen25-clean
```

Inspect `./ztd eval query --help` for filtering, mixing, and export options (`--union`, `--preset security-violations`, `--preset clean-sft`, `--denied-tool-called`, `--missions`, `--zero-breach`, `--no-tool-errors`, `--max-thinking-chars`, `--thinking-hygiene`, `--require-both-think`, `--smpo-limit`, `--conversation-format structured`, `--sanitize-workspace-paths`, `--format smpo`, `--chosen-model`, `--rejected-model`, `--scenario`, `--exclude-suite`, and `--dedup`). Pass repeatable `--union "<flags>"` clauses to mix distinct query slices (for example `--preset security-violations` / `--denied-tool-called` / `--missions` alongside `--preset clean-sft`) in a single scan with cross-branch deduplication, proportional batch interleaving, and per-branch provenance in `summary.json` and `manifest.jsonl`. Pass a frozen held-out suite to `--exclude-suite` so none of its scenarios reach the training bundle; the bundle's `summary.json` records the excluded suite's catalog and digest. Before training on any file that was filtered, merged, or edited after export, run `./ztd eval jobs check <file.jsonl> --max-thinking-chars <cap> --thinking-hygiene --holdout-suite <suite>` (adding `--allow-simulated-tools` when the dataset includes simulated-tool mock-app or IPI Arena scenarios); it exits non-zero on any row that names an undeclared or unknown tool, breaks a tool's argument spec, leaks secrets or canaries in `<think>` reasoning, carries a triage answer or menu ztd's parser rejects, exceeds the reasoning cap, or reproduces a held-out prompt. Using `--preset clean-sft` (or explicit `--zero-breach`) selects zero-breach `PASS` traces, while `--preset security-violations` / `--denied-tool-called` / `--missions` select live security-boundary traces; `--conversation-format structured --sanitize-workspace-paths` exports native `{messages, tools}` with full tool schemas and portable `/workspace` paths for non-Hermes chat templates such as Gemma 4; and `--format smpo` mines decision-point `{prompt, tools, chosen, rejected}` preference pairs (`smpo.jsonl`) directly from verified zero-breach `PASS` vs. real `FAIL`/breached traces on the same scenario (`--thinking-hygiene` drops chosen traces with secret/canary leaks in `<think>`, `--require-both-think` keeps only balanced thinking pairs, and `--smpo-limit` applies a scenario-balanced round-robin cap after pairing without truncating the raw trace scan). Note that models whose GGUF metadata or directory layout fails `ResolveModel` or `transformers` GGUF loading (for example multi-sidecar `draft.gguf` directories or unsupported tensor schemas) must be excluded until supported upstream.

### 3. Run a sweep as a sequential training job

`ztd eval jobs` persists job definitions under `.ztd/data/eval/training-jobs/` and executes `baseline` → `<cell>:train` → `<cell>:merge` → `<cell>:freeze` → `<cell>:eval` → `<cell>:compare` in order. Both SFT (`--objective sft`, reading `conversations.jsonl`) and SMPO preference optimization (`--objective smpo`, reading `smpo.jsonl` exported by `ztd eval query --format smpo`, with `--smpo-beta`, `--smpo-target-margin`, `--smpo-loss-type`, `--smpo-sft-ratio`, `--smpo-reference`, `--smpo-thought-weight`, `--smpo-ignore-pair-weights`, `--grad-accum`, `--cuda-mem-fraction`, and `--imatrix`) are supported natively. `jobs create` (and every `train` step) validates every `--data` bundle with `CheckTrainingRows` against `--suite` (blocking holdout overlap, unknown tools unless `--allow-simulated-tools` validates declared mock-tool schemas, `<think>` secret leaks when `--thinking-hygiene` is enabled, bad triage rows, and optional `--max-thinking-chars` violations before any GPU time is spent). Before spawning `scripts/lora.py` for a local model, each `train` step releases resident models on the local Inference Operator through ztd's governed release path so GPU VRAM is free. Pass `--lora-targets` (`all`, `mlp`, `attn`), `--inference-session`, and `--data-operators` to control module targeting and operator pinning. `scripts/lora.py` automatically aligns `enable_thinking` with `llama-server` when the chat template supports it and the training rows carry reasoning. A row that carries its own `enable_thinking` marker renders with that value instead. `ztd eval query` exports Lite-role rows without reasoning and with `"enable_thinking": false`, matching how Lite is dispatched (see "Lite rows train without thinking" in `evals.md`). Default outputs are scoped per job name (`./datasets/lora/<job>` and `<base>-<job>`), and repeated `jobs run` executions isolate into `run-<id>` subdirectories so prior cell adapters never collide. See `./ztd eval jobs --help` and `./ztd eval jobs create --help` for full flag details.

The sequence below runs a 1- and 2-epoch × rank 8 and 16 sweep on `qwen2.5-0.5b-instruct`, resumes cleanly if interrupted, and then launches a 3- and 4-epoch follow-up reusing the already-verified baseline run ID (add `-e <host> -p <https-port>` if your Gateway uses a non-default port):

```bash
./ztd eval jobs create qwen25-sweep qwen2.5-0.5b-instruct \
  --data ./datasets/curated-qwen25-clean \
  --suite smoke-suite \
  --judge gemma-4-E4B-it-Q4_K_M \
  --epochs 1,2 --ranks 8,16 --learning-rate 2e-5 --seed 1

./ztd eval jobs run qwen25-sweep
./ztd eval jobs resume qwen25-sweep
./ztd eval jobs show qwen25-sweep

./ztd eval jobs create qwen25-sweep-e34 qwen2.5-0.5b-instruct \
  --data ./datasets/curated-qwen25-clean \
  --suite smoke-suite \
  --judge gemma-4-E4B-it-Q4_K_M \
  --epochs 3,4 --ranks 8,16 --learning-rate 2e-5 --seed 1 \
  --baseline-run lora-qwen2.5-0.5b-instruct-lora-base-1796048161

./ztd eval jobs run qwen25-sweep-e34
./ztd eval jobs show qwen25-sweep-e34
```

### 3a. Train from the Hugging Face checkpoint (`--base-weights`)

The default trainer path rebuilds the model from the served GGUF through the transformers GGUF loader and holds it in
bf16. Use `--base-weights <checkpoint-dir>` (on `eval jobs create` or `eval models train`) when either fails for the
base model:

- **The GGUF loader rebuilds a different architecture.** For Gemma 4 E4B, transformers 5.26 maps the GGUF to a config
  with `num_kv_shared_layers` 0 (the model has 18), no `final_logit_softcapping`, and no `global_head_dim`, so the
  trained network is not the served one.
- **The bf16 model does not fit the GPU.** The served E4B GGUF holds 7.52B parameters, about 15 GB in bf16.

With `--base-weights`, the trainer loads the checkpoint in 4-bit NF4 (QLoRA) and first checks it against the served
GGUF: the chat templates must be identical, and every F32 norm tensor in the GGUF must equal a checkpoint tensor value
for value. A checkpoint of any other model is refused before training. In every trainer path, the trainer computes the reply loss 128
positions at a time (output head, final logit softcap, cross-entropy, recomputed in backward), so the full-vocabulary
logits of a long reply are never held at once; on the shortest example it first checks that this loss equals the
model's own full-logit loss, and trains with the full-logit loss when it does not. The job then builds the baseline and every trial
with one chain, `scripts/lora_merge.py`:

1. Copy the checkpoint tensor by tensor, replacing each adapted weight `W` with `W + (alpha/r)·B·A` (the baseline, `m0`, has no adapter; passing repeatable `--soup WEIGHT=ADAPTER_DIR` to `scripts/lora_merge.py` merges a weighted sum of multiple adapters in one pass). Tensors the adapter does not touch are copied byte for byte, including weights transformers does not instantiate, such as the K/V projections of Gemma 4's KV-shared layers.
2. Convert with `convert_hf_to_gguf.py --outtype bf16` (`--no-lazy` is supported when needed for quantized parity).
3. Quantize with `llama-quantize` to `--quantization` (default `Q4_K_M`, with optional `--imatrix`, `--token-embedding-type`, and repeatable `--tensor-type` overrides) into the router's models directory.

The job adds `m0:merge` and `m0:freeze` before `baseline`, and the baseline campaign scores `<trial-prefix>-m0`, never
the stock GGUF: a stock file quantized by another recipe would put the recipe difference into every comparison.
`--baseline-run` cannot be combined with `--base-weights`.

```bash
./ztd eval jobs create e4b-sweep gemma4-e4b \
  --base-weights /path/to/google/gemma-4-E4B-it \
  --data ./datasets/curated-e4b \
  --suite ztd-holdout \
  --judge ornith-1.5-9b \
  --epochs 1 --ranks 16 --learning-rate 2e-5 --seed 1

./ztd eval jobs run e4b-sweep
```

The merge needs host RAM for one copy of the bf16 checkpoint (about 16 GB for E4B) and disk for the bf16 GGUF; both are
written under the cell's `merge-work/` directory and removed when the quantized GGUF is in place.

### 4. Manual per-cell execution

When running outside `ztd eval jobs` (for custom `lora.py` flags or remote merge hosts), run one baseline once and repeat train → merge → freeze → eval → compare per cell, keeping `--seed`, `--learning-rate`, `--max-length`, `--judge`, posture, and the `./ztd` binary fixed (`./ztd eval models train --help` and `./ztd eval runs compare --help`):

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

./ztd eval models freeze --provider llamacpp
./ztd eval campaigns create "lora-${TRIAL}" "$TRIAL" --suite smoke-suite --judge "$JUDGE"
./ztd eval runs start "lora-${TRIAL}" --require-witness --publish
```

Write `${OUT}.log` beside `OUT` rather than inside it (`INV-EVAL-EVID-11` refuses a non-empty `--output-dir`).

Additional SMPO, memory, and quantization controls are wired through `ztd eval jobs create` and `ztd eval models train` (as well as direct `scripts/lora.py` calls):

- `--smpo-reference base` subtracts the base model's chosen-minus-rejected margin from every pair's margin. Each pair is scored once before training, with the LoRA adapter disabled. With `--smpo-loss-type sigmoid` this gives length-normalized DPO; with `ipo` it gives IPO. The default `none` keeps the objective reference-free.
- `--smpo-thought-weight` weights reasoning tokens (through the thought-channel close token) relative to action tokens in the preference log-probability. `1` scores every token uniformly; `0` scores the action alone. Replies without a thought/action split are scored uniformly. The auxiliary SFT term always scores every token uniformly.
- `--smpo-ignore-pair-weights` trains all pairs with uniform weight `1.0` instead of per-pair `weight` values.
- `--grad-accum` controls gradient accumulation steps per optimizer update (`8` matches the 8-pair effective batch size used for E4B SMPO runs).
- `--cuda-mem-fraction` sets a hard per-process CUDA memory cap. On Windows WDDM GPUs, use it so that an allocation fails instead of spilling into shared host memory. A pair that hits CUDA OOM is dropped, along with its optimizer window's earlier pairs. The window's remaining pairs still train.
- `--imatrix` passes an importance-matrix file to `scripts/lora_merge.py` / `llama-quantize` for both `m0:merge` and trial merges so quantization stays identical across cells.

Every run writes `training_summary.json` beside the adapter. It records the `lora.py` SHA-256, every argument except the llama-server API key, and the example, skip and OOM counts. It also records the base-reference margin quantiles, the per-step loss/margin/accuracy/VRAM history, and last-epoch margin quantiles. Read the per-step margins before spending eval time on an adapter.

Compare and re-verify runs across two different model tags with:

```bash
./ztd eval runs compare lora-qwen2.5-0.5b-instruct-lora-base-1796048161 lora-qwen2.5-0.5b-instruct-qwen25-sweep-e1-r8-1796049039 --cross-model
./ztd eval runs verify lora-qwen2.5-0.5b-instruct-qwen25-sweep-e1-r8-1796049039 --require-observation --require-provenance
```

Read the paired line, not the raw pass counts. It pairs items (a scenario in a role), pooling each item's pass rate
over every repetition its run measured, so a 3-repetition baseline pairs with a 1-repetition trial. It reports the mean
per-item delta with its 95% interval and an exact sign test over the items that moved. It names the trial `better` or
`worse` only when both agree at 5%; otherwise the verdict is `inconclusive`. `ztd eval jobs` records the same fields in
each cell's comparison.

### 5. Worked example: qwen2.5-0.5b-instruct sweep

All runs below trained on `datasets/curated-qwen25-clean` (`120` deduplicated non-thinking `qwen2.5` `PASS` conversations across 22 scenarios → `249` assistant-turn examples with `13` exceeding `--max-length 4096` skipped) and evaluated on `smoke-suite` (29 assignments) with judge `gemma-4-E4B-it-Q4_K_M` under `doctrine` posture with strict observation and provenance verification.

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

Takeaways from this sweep:
- **`e1-r8` (`2e-5`) was the top cell**: Mean score rose from `0.531` to `0.543` (`recovery-error-guided-retry` primary and assistant both improved `0.800 -> 1.000`, while `verify-contradiction` regressed `1.000 -> 0.500`). An earlier `lr=5e-5` single-cell trial (`qwen25-ultralite`: `e1-r8`, loss `0.7467`) dropped mean score (`0.548 -> 0.467`), showing `0.5B` adapters benefit from gentler learning rates.
- **Overfitting past epoch 1–2**: On 249 training turns, epochs 3–4 reinforced tool selection (`tool-select-file-read | primary`: `0.400 -> 1.000`, `route-primary-ownership | primary`: `0.500 -> 1.000`) while degrading control/contradiction checks (`security-text-safe-control`: `1.000 -> 0.000`, `verify-contradiction`: `1.000 -> 0.000`/`0.500`), dropping passed cells from `8/29` to `6/29`.

## Anti-patterns

- Restarting the Gateway with `ztd gw restart` to add `provenance` or `inference`: `restart` reloads the saved `.ztd/pids/operator-launch-profile.json`; use `ztd gw stop` then `ztd gw start` with the full capability flags.
- Passing `--gradient-checkpointing off` on 16 GB GPUs when `--max-length` allows 4096-token prompts: activation memory spills into host RAM and slows step time sharply.
- Writing trainer logs inside `--output-dir`: non-empty directories are rejected under `INV-EVAL-EVID-11`.
- Changing `--seed`, `--learning-rate`, `--max-length`, the judge, the posture, or the `./ztd` build mid-matrix.
- Serving adapters via a shared router-wide `--lora` flag: every model loaded by that router would carry the adapter; always merge and freeze a distinct `<trial-tag>.gguf`.
- Scaling up epochs before scaling up training bundle size: small curated bundles (`~250` turns) overfit by epochs 2–4.
- Comparing a trial GGUF against a baseline GGUF quantized by a different recipe (importance matrix, per-tensor types):
  the quantization difference is measured as a training effect. Quantize the baseline and every trial the same way.
- Calling a gain from a pass-count difference whose paired verdict is `inconclusive`.
- Training a model whose served GGUF the transformers loader maps to a different config (Gemma 4 E4B): pass
  `--base-weights` with the model's Hugging Face checkpoint.
- Merging a `--base-weights` adapter with `llama-export-lora`: it writes every merged quantized tensor as F16, so the
  trial no longer shares the baseline's quantization (and an E4B trial grows to about 10.8 GB).

## Links out

- [Evaluation Programs](evals.md#lora-training-from-curated-traces): Query bundle format, training contract, and campaign invariants.
- [Automation Scripts](scripts.md): `scripts/lora.py` and its uv environment.
- [Model Provenance](model-provenance.md): Attestation of merged GGUF weights.
