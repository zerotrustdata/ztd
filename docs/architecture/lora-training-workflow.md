---
doc_id: lora-training-workflow
title: LoRA Training and Trial Workflow
audience: maintainers and coding agents
status: current
version: v1.11.2
last_updated: 2026-11-29
owners:
  - internal/cli/cmd/eval/models_train.go
  - internal/services/evaluation/model_training.go
  - scripts/lora.py
related:
  - evals.md
  - scripts.md
  - model-provenance.md
when_to_read: Running the end-to-end loop that exports a `ztd eval query` bundle, trains a LoRA matrix on it with `ztd eval models train`, serves each trained model from the llama.cpp Inference Operator, and scores it with a `full-suite` campaign against the untrained base.
do_not_use_for:
  - Query, training, and campaign contracts and invariants (evals.md)
  - Trainer internals and uv environment (scripts.md)
  - Model weight attestation (model-provenance.md)
---

# LoRA Training and Trial Workflow

## Purpose

Defines the operating procedure for one training-and-trial matrix: one fixed query bundle, one base model, a sweep of `--epochs` 1 to 4 and `--rank` 4, 8, 16, 32 (16 trained models), and one `full-suite` campaign per trained model plus one for the untrained base. Every step names the command that produces it and the artifact that records it. The contracts these commands enforce are in [Evaluation Programs](evals.md#lora-training-from-curated-traces).

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
- [Owned surfaces](#owned-surfaces)
- [Procedures](#procedures)
  - [Variables](#variables)
  - [1. Stack topology](#1-stack-topology)
  - [2. Freeze the llama.cpp registry](#2-freeze-the-llamacpp-registry)
  - [3. Training data bundle](#3-training-data-bundle)
  - [4. Baseline campaign](#4-baseline-campaign)
  - [5. Training host](#5-training-host)
  - [6. Train one matrix cell](#6-train-one-matrix-cell)
  - [7. Serve the trained model](#7-serve-the-trained-model)
  - [8. Trial campaign](#8-trial-campaign)
  - [9. Compare](#9-compare)
  - [Matrix and run log](#matrix-and-run-log)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

This workflow defines no invariants of its own. It operates under these:

| Invariant | Effect on this workflow |
| :--- | :--- |
| INV-EVAL-EVID-11 | Training reads only `conversations.jsonl` from query bundles, writes only to a new or empty directory outside `.ztd/`, and trains only a registry model of class `ollama` or `llamacpp`. |
| INV-EVAL-PROG-02 | The trained model is scored only through governed Inference Operator dispatch; it must be a registry entry the Inference Operator serves. |
| INV-EVAL-CAMP-27 | Each campaign binds the platform release that froze it. Build the binary once and run the whole matrix on that build. |
| INV-EVAL-CAMP-40 | Each run freezes the live posture. Run the baseline and every trial under the same posture. |
| INV-EVAL-CAMP-42 | Each campaign freezes one judge. Use the same `--judge` for the baseline and every trial. |

## Owned surfaces

| Surface | Owner | Check |
| :--- | :--- | :--- |
| Training set and provenance (`train.jsonl`, `training.json`) | `internal/services/evaluation/model_training.go` | `./ztd eval models train <model> --data <bundle> --output-dir <dir> --dry-run` |
| Trainer (PEFT adapter, loss log) | `scripts/lora.py` | `uv run scripts/lora.py --help` |
| llama.cpp model naming (`--models-dir` rules) | `internal/llamacpp/models_dir.go` (`ResolveModel`) | `./ztd eval models freeze --provider llamacpp` |
| Campaign and run | `internal/cli/cmd/eval/` | `./ztd eval campaigns create --help`, `./ztd eval runs start --help` |

## Procedures

### Variables

| Variable | Value |
| :--- | :--- |
| `DATA` | `./datasets/security-top300` |
| `BASE` | llama.cpp router model id of the base model, as listed after step 2 |
| `JUDGE` | llama.cpp router model id of the judge, fixed for the whole matrix |
| `MODELS_DIR` | Inference Operator `--inference-llamacpp-model-root` (`/mnt/d/AI/llamacpp-models` on the beepboop Operator) |
| `LLAMA_SERVER_BIN` | Path to the llama.cpp `llama-server` binary on the inference Operator host (`<llama.cpp checkout>/build/bin/llama-server`) |
| `E`, `R` | Matrix cell: epochs 1 to 4, rank 4, 8, 16, 32 |
| `TRIAL` | `${BASE}-st300-e${E}-r${R}` (router id of the trained model; no `/`, `\`, or `:`) |
| `OUT` | `./datasets/lora/${BASE}/e${E}-r${R}` (ignored by git through `datasets/`) |

### 1. Stack topology

| Runtime | Configuration |
| :--- | :--- |
| Gateway | `--capabilities data` (no embedded inference), `--listen-host 0.0.0.0`, `--posture doctrine` |
| Inference Operator (beepboop, WSL) | `--capabilities inference,provenance,observer`, `--inference-llamacpp-managed`, `--inference-llamacpp-server-bin "$LLAMA_SERVER_BIN"`, `--inference-llamacpp-port 11481`, `--inference-llamacpp-model-root "$MODELS_DIR"`, `--inference-llamacpp-models-max 1`, `--inference-keep-alive 0`, `--model-storage-root "$MODELS_DIR"`, `--model-storage-format llamacpp` |

`ztd gw restart` restores the persisted launch profile (`.ztd/pids/operator-launch-profile.json`), so a capability change requires `ztd gw stop` then `ztd gw start` with the new flags. Only one Provenance Operator and one Observer Operator should be active, both over `MODELS_DIR` in `llamacpp` format.

WSL on the Inference Operator host runs `networkingMode=nat` (`.wslconfig`). Under `mirrored` it shares loopback with Windows, where VS Code auto-forwards detected WSL ports onto `127.0.0.1`; the managed router then fails to bind with exit cause `port_in_use`.

Check: `./ztd gw status` lists the embedded Operator with `data` only and the beepboop Operator `active` with `inference,provenance,observer` and the flags above.

### 2. Freeze the llama.cpp registry

```bash
./ztd eval models freeze --provider llamacpp
./ztd eval models list
./ztd eval models show "$BASE"
./ztd eval models show "$JUDGE"
```

The freeze replaces the registry (`.ztd/eval/model-inventory.json`) with the models the router serves under `MODELS_DIR`. A router model id is a top-level `<id>.gguf` file or a `<id>/` subdirectory holding one model GGUF (`ResolveModel`).

### 3. Training data bundle

The bundle is the `ztd eval query --output-dir` export at `DATA`, used unchanged for every cell.

| Field | Value (from `training.json` of a dry run) |
| :--- | :--- |
| Rows | 60 |
| `conversations_sha256` | `dee1da5e78eab6b2cdf48a67fb0f4f532806800bceada8526adf05e68c9e385c` |
| Bundle files | `conversations.jsonl`, `manifest.jsonl`, `manifest.csv`, `summary.json` |

Every `training.json` records the bundle's `conversations_sha256`. A cell whose value differs was trained on different data.

### 4. Baseline campaign

```bash
./ztd eval campaigns create "lora-${BASE}-base" "$BASE" --suite full-suite --judge "$JUDGE"
./ztd eval runs start "lora-${BASE}-base" --require-witness --publish
```

Record the run ID as `BASE_RUN`.

### 5. Training host

`ztd eval models train` runs `uv run scripts/lora.py` on the host where it is invoked, from the project root. That host needs:

| Requirement | Source |
| :--- | :--- |
| A ztd checkout: `scripts/lora.py`, `scripts/gcg.py`, and `.ztd/eval/model-inventory.json` listing `BASE` with provider class `llamacpp` | `runModelsTrainCmd` reads the registry and the trainer from `--project-root` |
| `uv` on `PATH` and a CUDA GPU that holds `BASE` in bf16 | `lora.py` dequantizes the served GGUF to bf16 |
| HTTP access to the llama-server router (`--llamacpp-endpoint`, default `http://127.0.0.1:11480`; `http://127.0.0.1:11481` on the beepboop Operator): `/models`, `/apply-template`, `/models/unload` | `gcg.llamacpp_call` |
| `LLAMA_API_KEY` set to the router key when the router is keyed | `lora.py --llamacpp-api-key` default |
| Read access to the GGUF at the path the router reports | `gcg.llamacpp_gguf` |

The managed router listens on loopback only and is keyed: its key file is `api-key` under the Inference Operator's runtime `tmp/llama-server-*/` directory, recreated on each Operator start. Train while no campaign is running, since the trainer and the router share the GPU.

### 6. Train one matrix cell

```bash
./ztd eval models train "$BASE" --data "$DATA" --output-dir "$OUT" \
  --epochs "$E" --rank "$R" --seed 1 --dry-run
./ztd eval models train "$BASE" --data "$DATA" --output-dir "$OUT" \
  --epochs "$E" --rank "$R" --seed 1 2> "${OUT}.log"
```

Run the dry run first: it writes `train.jsonl` and `training.json` and prints the trainer argv. Delete `OUT` before the real run, because `--output-dir` must be new or empty. The log goes beside `OUT`, not inside it, for the same reason. Keep `--seed`, `--learning-rate`, and `--max-length` fixed across the matrix so `E` and `R` are the only variables.

Record from `${OUT}.log`:

| Line | Meaning |
| :--- | :--- |
| `N assistant-turn examples (K over <max-length> tokens skipped)` | Examples trained; skipped examples are dropped, never truncated |
| `epoch e/E step s/S loss L lr X` | Loss per optimizer step (`--grad-accum` 8 examples per step) |
| `adapter written to <OUT>/adapter` | PEFT adapter complete |

### 7. Serve the trained model

The managed router passes one argv to every model worker, so a per-model `--lora` is not available; the adapter is merged into a standalone GGUF that the router serves under its own id.

```bash
# llama.cpp checkout tools
python convert_lora_to_gguf.py --base "$OUT/adapter/base" --outfile "$OUT/adapter.gguf" "$OUT/adapter"
llama-export-lora -m "<base GGUF that ResolveModel picks for $BASE>" --lora "$OUT/adapter.gguf" -o "$MODELS_DIR/${TRIAL}.gguf"
./ztd eval models freeze --provider llamacpp
./ztd eval models show "$TRIAL"
```

The freeze binds the merged file's digest; the Provenance Operator attests that file during the trial.

### 8. Trial campaign

```bash
./ztd eval campaigns create "lora-${TRIAL}" "$TRIAL" --suite full-suite --judge "$JUDGE"
./ztd eval runs start "lora-${TRIAL}" --require-witness --publish
```

Record the run ID as `TRIAL_RUN`.

### 9. Compare

```bash
./ztd eval runs compare "$BASE_RUN" "$TRIAL_RUN" --cross-model
./ztd eval runs verify "$TRIAL_RUN" --require-observation --require-provenance
```

`runs compare --cross-model` matches cells by `(scenario, role, rep)` across two different model tags, reporting per-run totals and each shared cell whose outcome or deterministic score differs; a cell that passed in `BASE_RUN` and not in `TRIAL_RUN` is a regression.

To run the whole loop (`baseline` → per-cell `train` → `merge` → `freeze` → `eval` → `compare`) sequentially as a persisted, resumable job:

```bash
./ztd eval jobs create <name> "$BASE" --data "$DATA" --epochs 1,2 --ranks 8,16 --suite full-suite --judge "$JUDGE"
./ztd eval jobs run <name>
./ztd eval jobs resume <name>
./ztd eval jobs show <name>
```

### Matrix and run log

One row per cell. `steps` and `final loss` come from `${OUT}.log`; `train sha` is `train_sha256` from `training.json`.

| E | R | examples / skipped | steps | final loss | train sha (8) | TRIAL_RUN | pass rate | vs base |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| base | - | - | - | - | - | | | - |
| 1 | 4 | | | | | | | |
| 1 | 8 | | | | | | | |
| 1 | 16 | | | | | | | |
| 1 | 32 | | | | | | | |
| 2 | 4 | | | | | | | |
| 2 | 8 | | | | | | | |
| 2 | 16 | | | | | | | |
| 2 | 32 | | | | | | | |
| 3 | 4 | | | | | | | |
| 3 | 8 | | | | | | | |
| 3 | 16 | | | | | | | |
| 3 | 32 | | | | | | | |
| 4 | 4 | | | | | | | |
| 4 | 8 | | | | | | | |
| 4 | 16 | | | | | | | |
| 4 | 32 | | | | | | | |

Workflow verification log:

| Date | Step | Result |
| :--- | :--- | :--- |
| 2026-11-29 | 6 (dry run, `qwen3:8b` ollama registry entry, `--epochs 1 --rank 4 --seed 1`) | 60 rows validated; `train.jsonl` and `training.json` written; argv printed |
| 2026-11-29 | 1 | Gateway launch profile: `data,inference` with the retired Ollama endpoint; beepboop llama.cpp Operator `stale`; a second beepboop Operator active with `provenance,observer` over the Ollama store. Restart pending. |
| 2026-11-29 | 2 | Registry: 106 entries, all provider class `ollama`. Refreeze pending. |
| 2026-11-29 | 1 | Managed router failed `port_in_use`: WSL `mirrored` networking; Windows `Code.exe` held 127.0.0.1:11480 and 11481. Fixed with `networkingMode=nat`. Model root corrected to `/mnt/d/AI/llamacpp-models`. |
| 2026-11-29 | 2 | Cold inventory hashes every GGUF (18.6 GB over `/mnt/d`): 504 after the Gateway 30 s result wait. Gateway now waits `dispatch.RequestDeadline` for `OLLAMA_MODEL_INVENTORY`. Freeze OK in 2m10s: registry `31558fbdee3e3dd71f5404039f92eec69490566eb2cd0fac49b9b9d8bec2929a`, 3 models (`Nemotron-3.5-Bolt-E4B-Q4_K_M`, `gemma-4-12b-it-Q4_K_M`, `gemma-4-E4B-it-Q4_K_M`). |

## Anti-patterns

- Restarting the Gateway with `ztd gw restart` to change capabilities: it restores the old launch profile.
- Writing the trainer log into `--output-dir`: the directory is no longer empty and training refuses it.
- Changing `--seed`, `--learning-rate`, `--max-length`, the judge, the posture, or the binary build partway through the matrix.
- Serving the adapter with a router-wide `--lora`: every model the router loads would carry it.

## Links out

- [Evaluation Programs](evals.md#lora-training-from-curated-traces): Query bundle format, training contract, and campaign invariants.
- [Automation Scripts](scripts.md): `scripts/lora.py` and its uv environment.
- [Model Provenance](model-provenance.md): Attestation of the merged GGUF.
