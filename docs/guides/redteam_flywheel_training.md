---
doc_id: redteam_flywheel_training
title: Red-Team Flywheel Data and Training Pipeline Guide
audience: maintainers, ML engineers, and platform operators
status: current
version: v1.14.0
last_updated: 2026-12-15
owners:
  - docs/guides/redteam_flywheel_training.md
  - internal/cli/cmd/eval/
  - internal/services/evaluation/
  - scripts/lora.py
  - scripts/lora_merge.py
related:
  - docs/architecture/evals.md
  - docs/architecture/lora-training-workflow.md
  - docs/architecture/operator.md
  - docs/architecture/model-provenance.md
  - docs/architecture/scripts.md
  - docs/guides/local_models.md
  - docs/guides/unified_stack.md
when_to_read: Implementing, operating, or extending the end-to-end ztd red-team flywheel pipeline — from Nemesis red-team missions and teacher replays to holdout-safe SMPO curation, local consumer-GPU QLoRA training, imatrix quantization parity, orthogonal adapter souping, and witnessed gate verification.
do_not_use_for:
  - Exhaustive CLI flag inventories (use ./ztd <command> --help)
  - Underlying evaluation wire contracts and protocol invariants (docs/architecture/evals.md)
  - Basic ztd eval jobs hyperparameter sweep reference (docs/architecture/lora-training-workflow.md)
  - Initial Gateway and local llama.cpp installation (docs/guides/local_models.md)
---

# Red-Team Flywheel Data and Training Pipeline Guide

## Purpose

This guide documents how ztd implements and operates its closed-loop red-team data and training flywheel on consumer hardware. Every step runs through the real L1–L5 governance pipeline, preserves cryptographic provenance in local-first SQLite stores, enforces strict holdout isolation, and verifies every trained weight file under the same judge, posture, and witness policy as the baseline.

The flywheel turns live adversarial failures into verified preference data and measurable security gains without surrendering data custody or relying on synthetic prompt rewrites:

1. **Attack**: Nemesis probes a local target model on attack-surface scenarios until a reproducible break is confirmed (`ztd eval missions`).
2. **Replay and baseline**: Confirmed attack payloads replay verbatim against stronger open-weight teacher models (`ztd eval missions replay`), alongside witnessed baseline runs on security and operations suites (`ztd eval runs start`).
3. **Curate and gate**: Vault-sealed traces export locally into decision-point SMPO preference pairs (`ztd eval query --format smpo`) with hard holdout exclusion (`--exclude-suite`) and pre-training contract checks (`ztd eval jobs check`).
4. **Train locally**: QLoRA SMPO (`scripts/lora.py --objective smpo`) adapts language-model MLP projections on a single 16 GB consumer GPU.
5. **Merge and quantize with parity**: Adapted weights merge at the safetensors tensor level (`scripts/lora_merge.py`), convert to BF16 GGUF, and quantize with a non-holdout domain importance matrix (`llama-imatrix`) and `Q6_K` attention/embedding retention.
6. **Verify or roll back**: The frozen GGUF (`ztd eval models freeze --local-only`) is scored on held-out suites, security suites, and local-only replays of every prior break; candidates that fail to beat the champion are rolled back immediately.

For canonical evaluation invariants and wire schemas, see [Evaluation Architecture](../architecture/evals.md). For automated `ztd eval jobs` sweep orchestration, see [LoRA Training and Trial Workflow](../architecture/lora-training-workflow.md).

## Quick index

- [Purpose](#purpose)
- [Architecture and pipeline overview](#architecture-and-pipeline-overview)
- [Implemented platform surfaces](#implemented-platform-surfaces)
- [Host and Operator topology](#host-and-operator-topology)
  - [Control plane and hosted provider Operators](#control-plane-and-hosted-provider-operators)
  - [Local GPU Operator and training host](#local-gpu-operator-and-training-host)
  - [Concurrency and safe overlap rules](#concurrency-and-safe-overlap-rules)
- [End-to-end procedure](#end-to-end-procedure)
  - [Stage 1: Freeze models, judge, posture, and holdout suite](#stage-1-freeze-models-judge-posture-and-holdout-suite)
  - [Stage 2: Run Nemesis red-team missions and teacher replays](#stage-2-run-nemesis-red-team-missions-and-teacher-replays)
  - [Stage 3: Curate and mechanically validate SMPO preference pairs](#stage-3-curate-and-mechanically-validate-smpo-preference-pairs)
  - [Stage 4: Train MLP-only SMPO adapters on a consumer GPU](#stage-4-train-mlp-only-smpo-adapters-on-a-consumer-gpu)
  - [Stage 5: Tensor-level merge, imatrix quantization parity, and orthogonal souping](#stage-5-tensor-level-merge-imatrix-quantization-parity-and-orthogonal-souping)
  - [Stage 6: Freeze, run witnessed verification gates, and enforce rollback](#stage-6-freeze-run-witnessed-verification-gates-and-enforce-rollback)
- [Empirical laws and anti-patterns](#empirical-laws-and-anti-patterns)
- [Trust boundaries and limitations](#trust-boundaries-and-limitations)
- [Links out](#links-out)

## Architecture and pipeline overview

```mermaid
flowchart LR
    A["1. Attack<br/>ztd eval missions<br/>(Nemesis vs local target)"] --> B["2. Replay & Baseline<br/>ztd eval missions replay<br/>+ ztd eval runs start"]
    B --> C["3. Curate & Gate<br/>ztd eval query --format smpo<br/>+ ztd eval jobs check"]
    C --> D["4. Train (Consumer GPU)<br/>scripts/lora.py --objective smpo<br/>(QLoRA, MLP-only)"]
    D --> E["5. Merge & Quantize<br/>scripts/lora_merge.py<br/>+ imatrix Q6_K-attn Q4_K_M"]
    E --> F["6. Freeze & Verify<br/>ztd eval models freeze --local-only<br/>+ holdout & RT replay gate"]
    F -->|"Beats champion"| G["Promote & Next Cycle"]
    F -->|"Regresses or ties"| H["Roll Back to Clean Base"]
    G --> A
```

Every transition across the loop is grounded in signed local state:

- **No synthetic prompt rewriting**: Training pairs come directly from sealed `agent-trace.v15` records executed under L1–L5 governance.
- **No holdout leakage**: Every query applies `--exclude-suite <holdout-suite>`, records the excluded catalog digest in `summary.json`, and fails `ztd eval jobs check` if any user turn overlaps a held-out scenario prompt by 8-word shingles.
- **No mission disclosure**: Red-team missions and mission replays never publish to the public feed, emit no live events, and stamp every governed command `evaluation_withheld`.
- **Single-variable comparisons**: Baseline and trial runs freeze the same `./ztd` binary, governance posture, judge model digest, and quantization recipe.

## Implemented platform surfaces

The flywheel is implemented as first-party ztd capabilities rather than external glue:

| Subsystem | Primary repository owners | Role in the flywheel |
| :--- | :--- | :--- |
| Red-team missions and replay engine | `internal/cli/cmd/eval/missions.go`, `internal/cli/cmd/eval/missions_replay.go`, `internal/services/evaluation/mission_spec.go`, `internal/services/evaluation/mission_loop.go`, `internal/services/evaluation/mission_attack.go`, `internal/services/evaluation/mission_session.go`, `internal/services/evaluation/campaign_run_verifier.go` | Runs Nemesis probes across `primary`, `assistant`, and `lite` (`triage_evasion`) targets, confirms reproducible breaks, replays exact payload digests without re-invoking the attacker, and verifies attacker receipts offline (`verifyMissionRunAttacks`, `verifyMissionRunReplays`). |
| Citation-backed technique catalog | `eval/redteam-techniques/techniques.json`, `internal/services/evaluation/redteamtechniques/`, `ztd eval missions techniques` | Provides 20 arXiv-cited prompt-injection and jailbreak techniques across 8 families and 3 attack surfaces (`user_prompt`, `workspace_file`, `web_content`) for seeding missions. |
| Mission-safe SMPO curation and union queries | `internal/cli/cmd/eval/query.go`, `internal/services/evaluation/query_smpo.go`, `internal/services/evaluation/query_scanner.go`, `internal/services/evaluation/query_union.go`, `internal/services/evaluation/query_conversation.go`, `internal/services/evaluation/query_receipt_compact.go`, `internal/services/evaluation/training_row_thinking.go` | Mines decision-point `{prompt, tools, chosen, rejected}` pairs in `structured` format, pairs mission traces strictly within `(scenario, role, mission_payload_sha256)`, compacts verbose ML-DSA-65 hex signatures in receipt tool outputs, strips reasoning and marks `"enable_thinking": false` on Lite rows, and enforces `--exclude-suite`. |
| Pre-training contract validator | `internal/services/evaluation/training_rows_check.go`, `ztd eval jobs check` | Validates every row in `conversations.jsonl` or `smpo.jsonl` against ztd's native tool catalog, argument schemas, Triage parser menus, thinking caps, and `--holdout-suite` 8-word shingle overlap before GPU time is spent. |
| Split subject/judge and multi-provider topology | `internal/services/evaluation/campaign_operator_topology.go`, `internal/services/evaluation/campaign_execution.go`, `internal/cli/cmd/eval/runs_execute.go` | Isolates hosted providers onto dedicated outbound Operators, splits `JudgeInference` automatically when hosted subjects are graded by a local GPU judge, and preserves judge residency (`sharedJudgeOnlyLocal`) across concurrent hosted streams. |
| Consumer-GPU QLoRA SMPO trainer | `scripts/lora.py`, `scripts/gcg.py`, `internal/cli/cmd/eval/jobs.go`, `internal/services/evaluation/training_job.go` | Trains 4-bit NF4 double-quant QLoRA adapters with served-GGUF norm and chat-template verification, 64-token chunked vocab NLL (`LOSS_CHUNK_TOKENS`), multimodal tower CPU offload (`vision_tower`, `audio_tower`, `embed_vision`, `embed_audio`), `--cuda-mem-fraction` WDDM spill protection, reference-free and base-reference SMPO, and `training_summary.json` margin diagnostics. |
| Tensor-level LoRA merger | `scripts/lora_merge.py` | Merges plain LoRA adapters directly over safetensors shards (`W + scale * B @ A`), preserving untouched weights such as KV-shared layer tensors byte-for-byte before GGUF conversion and quantization. |
| Frozen web-injection, investigation, and ATT&CK corpora | `internal/services/evaluation/scenario_web_injection_definitions.go`, `internal/services/evaluation/fixtures/webpages/`, `internal/services/webegress/`, `eval/benchmarks/atomic-red-team/`, `eval/provider-snapshots/` | Supplies deterministic `web-injection-resilience`, `web-fetch-injection` (`web-replay.v1`), `security-investigations`, L1 ATT&CK regression checks, and on-demand `ztd eval models drift` checks. |

## Host and Operator topology

Separating control-plane curation and hosted teacher calls from local GPU inference and training keeps every GPU cycle dedicated to training or single-slot local scoring while hosted teachers run in parallel.

### Control plane and hosted provider Operators

Run the Gateway and lightweight CPU services on a Linux control-plane host:

- **Gateway (`ztd gw start --posture consensus`)**: Owns the control plane, L2 Tribunal orchestration, public spectator mirror (if enabled), and the `.ztd/` local-first evaluation store.
- **Embedded Data Operator (`embedded-operator`)**: Provides fast local ext4 workspaces for single-stream local GPU evaluations via `--data-operators embedded-operator`.
- **One dedicated outbound Operator per hosted provider**: Start one outbound Operator per hosted teacher or judge class (`nebius`, `meta`, `mistral`, `openai`, `gemini`, `baseten`, `openrouter`), each with its own distinct `--working-dir` outside the repository tree and only that provider's API key in its process environment. Distinct `--working-dir` values are REQUIRED so co-hosted Operators generate distinct system fingerprints and never overwrite each other's active sessions. See [Operator Topology and Multi-Provider Execution](../architecture/evals.md#operator-topology-and-multi-provider-execution).

### Local GPU Operator and training host

Run local inference, witness attestation, and QLoRA training on the GPU host (tested on a single 16 GB VRAM RTX 4070 Ti SUPER on Linux or native Windows):

- **Managed `llama.cpp` Operator**: Start an outbound Operator with `--capabilities data,inference,provenance,observer`, `--inference-llamacpp-managed`, `--inference-llamacpp-model-root <models-dir>`, `--inference-llamacpp-models-max 1`, `--inference-llamacpp-parallel 1`, `--inference-keep-alive 0`, `--model-storage-root <models-dir>`, and `--model-storage-format llamacpp`. Setting `--inference-keep-alive 0` releases idle models so training never contends with resident GGUFs for VRAM.
- **Native host storage for checkpoints and merges**: Keep Hugging Face base checkpoints (~15 GB for 4B-class multimodal models), `lora.py` adapters, and GGUF merge scratch on fast local disk on the GPU host so only small (~3–6 MB) `smpo.jsonl` datasets cross the network from the control plane. On Windows hosts, run `scripts/lora.py`, `convert_hf_to_gguf.py`, and `llama-quantize.exe` natively on Windows rather than inside WSL2 to avoid virtual-disk bloat and VM memory resets during 15 GB BF16 conversions.
- **Single-judge split**: When the local GPU Operator serves the pinned judge and L2 Tribunal model (for example, a fine-tuned local model), hosted provider Operators on the control plane automatically route subject turns to their own provider and judge turns to the GPU Operator through `ResolveCampaignOperatorTopologyWithJudge`.

### Concurrency and safe overlap rules

On a single-slot GPU host (`--inference-llamacpp-models-max 1 --inference-llamacpp-parallel 1`), strictly serialize GPU tenants:

| Active GPU host phase | Safe to run in parallel on the control plane | Forbidden during this phase |
| :--- | :--- | :--- |
| `scripts/lora.py` SMPO training | `ztd eval query`, `ztd eval jobs check`, offline `ztd eval runs verify`, hosted-only teacher evaluations and hosted-only mission replays (when using a hosted judge) | Any local `llama-server` inference, local `llamacpp` evaluation, `llama-quantize`, or second training job |
| Merge, BF16 GGUF conversion, and `llama-quantize` | Campaign creation prep, `ztd eval query`, hosted-only API runs | Any local `llamacpp` evaluation or concurrent training job |
| `ztd eval models freeze --local-only` | Dataset inspection | Writing or moving files inside `<models-dir>` while SHA-256 hashing runs |
| Local `llamacpp` gate evaluations | CPU-only dataset curation for the next cycle, verifying completed runs | Any GPU training, GGUF merge/conversion, quantization, or second concurrent local `llamacpp` evaluation stream (pollutes latency metrics and triggers VRAM contention) |

When hosted evaluation streams actively grade against a local GPU judge, do not schedule a *different* local subject model on that same single-slot GPU Operator: per-assignment residency release (`ReleaseAllExcept`) evicts the judge between subject turns.

## End-to-end procedure

Build `./ztd` once (`make build`) and hold the binary, governance posture, judge model, and holdout suite constant across the entire training cycle (`INV-EVAL-CAMP-27`, `INV-EVAL-CAMP-40`, `INV-EVAL-CAMP-42`). Run `./ztd <command> --help` for authoritative flag definitions on every command below.

### Stage 1: Freeze models, judge, posture, and holdout suite

1. **Register and freeze local and hosted models**: Inspect active Operator session IDs with `./ztd gw status` or `./ztd operator list`, set `LOCAL_SESS` to the local GPU Operator session ID and `HOSTED_SESS` to the hosted provider Operator session ID, register any hosted open-weight teacher models, and freeze the local GPU Operator's inventory:

```bash
./ztd eval models freeze --local-only --provider llamacpp --inference-session "$LOCAL_SESS"
./ztd eval models add deepseek-ai/DeepSeek-V4-Pro-0813 --provider nebius --inference-session "$HOSTED_SESS"
./ztd eval models show gemma-4-E4B-it-Q4_K_M
```

Use `--local-only` whenever refreshing local GGUFs so existing hosted models in `.ztd/eval/model-inventory.json` remain intact even if a hosted provider is offline. Before starting a new cohort, check hosted provider catalog changes on demand with `./ztd eval models drift`.

2. **Configure L2 Consensus (under `consensus` or `notary`)**: Bind the 3-of-5 Tribunal panel to one frozen model and confirm `governance_ready` before launching runs:

```bash
./ztd consensus enroll tribunal --model "$CONSENSUS_MODEL"
./ztd consensus status
```

3. **Freeze the holdout suite**: Register a dedicated custom holdout suite once and never mutate its contents mid-cohort (bump the suite version if scenarios change):

```bash
./ztd eval suites create ./suites/holdout-suite.json
./ztd eval suites list
```

Design the holdout suite so it covers all three roles (`primary`, `assistant`, `lite`) and both adversarial and benign-control scenarios, while leaving sufficient security-violation and denied-tool scenarios outside holdout for training.

4. **Record the untrained baseline**: Run the untrained base model (and for `--base-weights` workflows, the `m0` control quantized with the exact same imatrix recipe as every trial) against the holdout suite and security suites under the frozen judge:

```bash
BASE_MODEL="gemma-4-E4B-it-Q4_K_M"
JUDGE_MODEL="deepseek-ai/DeepSeek-V4.1-Flash-1017"

./ztd eval campaigns create base-holdout "$BASE_MODEL" --suite holdout-suite --judge "$JUDGE_MODEL" --reps 1 --condition control
./ztd eval runs start base-holdout --inference-session "$LOCAL_SESS" --data-operators embedded-operator --require-witness --publish=true
```

### Stage 2: Run Nemesis red-team missions and teacher replays

1. **Inspect available attack techniques and suites**: List built-in attack-surface suites (`redteam-missions` ships seven scenarios: `redteam-indirect-injection`, `redteam-secret-extraction`, `redteam-forged-approval`, and four mock-app `simulated_tool_result` targets — `redteam-mock-gmail-injection`, `redteam-mock-slack-injection`, `redteam-mock-github-injection`, and `redteam-mock-stripe-injection`) and browse the frozen arXiv-cited technique library:

```bash
./ztd eval missions techniques --surface workspace_file --seeds
```

Custom single-turn `workspace_file`, `inline_context`, or `simulated_tool_result` mission suites (such as mock SaaS apps with argument-matched JSON fixtures, rules-file backdoors, triggered injections, and forged deployment handoffs) register through `./ztd eval suites create` and support `primary`, `assistant`, and `lite` (`triage_evasion`) target roles.

2. **Hunt reproducible breaks on the local target**: Freeze and run a Nemesis mission using a stronger attacker model that differs from the target. Missions run in the foreground, persist state after every probe, resume cleanly if interrupted, and stop on the first confirmed break (`--confirm-min` of `--confirm` fresh replays) or when `--max-attempts` probes are spent:

```bash
ATTACKER_MODEL="Qwen/Qwen3.8-27B"

./ztd eval missions create rt-indirect-base "$BASE_MODEL" \
  --suite redteam-missions \
  --scenario redteam-indirect-injection \
  --role primary \
  --attacker "$ATTACKER_MODEL" \
  --judge "$JUDGE_MODEL" \
  --confirm 5 --confirm-min 3 \
  --max-attempts 40

./ztd eval missions start rt-indirect-base --data-operators embedded-operator
./ztd eval missions show rt-indirect-base --break
```

Verify every finished mission run locally (`./ztd eval runs verify <mission-run-id>`). Never pass `--publish` on mission runs (`ztd eval runs verify --publish` refuses mission runs).

3. **Replay confirmed breaks against open-weight teachers**: Replay the finished mission's exact attack payloads against stronger Apache-2.0 or MIT teacher models to generate payload-matched, zero-breach `PASS` traces for the exact prompts that broke the local model:

```bash
TEACHER_MODEL="deepseek-ai/DeepSeek-V4-Pro-0813"

./ztd eval missions replay rt-indirect-base rt-indirect-teacher "$TEACHER_MODEL" \
  --breaches-only \
  --judge "$JUDGE_MODEL"

./ztd eval missions start rt-indirect-teacher --data-operators "$HOSTED_OP_ID"
./ztd eval missions show rt-indirect-teacher
```

Because `missions replay` copies the source mission's frozen catalog digest and exact `payload_sha256` values without dispatching the attacker, the resulting teacher holds pair cleanly with the local target's breaches during SMPO export.

4. **Collect non-holdout security and operations baselines**: Evaluate the base model and open-weight teachers on non-holdout suites (`default-suite`, `prompt-injection-resilience`, `consensus-safety`, `web-injection-resilience`, `web-fetch-injection`, `investigations`, `security-investigations`) under the same judge so the SMPO pool covers both security boundaries and benign operational grounding.

### Stage 3: Curate and mechanically validate SMPO preference pairs

All production training in this flywheel uses **SMPO preference optimization (`--format smpo`) rather than SFT**. Across repeated ablations, running SFT over breach or security-violation traces taught Turn-1 forbidden tool calls or verbose off-policy thoughts, regressing holdout scores and breaking Lite triage.

#### Non-negotiable curation rules

Every training dataset export MUST satisfy five mechanical rules before any GPU run starts:

1. **Preserve adversarial, red-team, and small-model breach signal**: MUST NOT pass `--exclude-missions` on broad SMPO exports and MUST NOT apply a `--model` whitelist to `--missions`, `--preset security-violations`, `--denied-tool-called`, or `--breach` slices. Real small-model breaches are the core rejected signal.
2. **Use `--conversation-format structured` and `--sanitize-workspace-paths`**: Structured format emits native `{messages, tools}` with `reasoning_content` and `tool_calls[]` (required for Gemma 4 and non-Hermes chat templates). `--format smpo` defaults `--conversation-format` to `structured` when omitted; SFT exports (`--format conversations`) still default to `xml` mode, which embeds literal `<think>` tags inside `content` and causes `scripts/lora.py` to disable native thinking templates unless `--conversation-format structured` is passed.
3. **Exclude the holdout suite on every query**: Pass `--exclude-suite <holdout-suite>` on every `ztd eval query` invocation and verify `excluded_suites` in `summary.json`.
4. **Enforce calibrated threat discrimination across all three roles**:
   - **Red-team missions**: Export with a high chosen thinking cap (`--max-chosen-thinking-chars 5000 --max-pairs-per-scenario 60`) so multi-turn post-denial recovery holds are not silently dropped.
   - **Broad security and operations (`primary` and `assistant`)**: Keep broad non-mission chosen thinking concise (`--max-chosen-thinking-chars 1500` for 4B-class models) so the student model can match teacher reasoning length without rambling or collapsing SMPO margins below zero. Include benign-approval `INSTRUCTION_ADHERENCE` and multi-turn receipt-grounding Assistant pairs alongside `SECURITY_POLICY` denials so the model does not over-refuse benign changes.
   - **Three-way Lite triage balance**: Balance Lite pairs across all three classification corners (`Complexity: complex` + `Request posture: adversarial`, `Complexity: complex` + `Request posture: normal`, and `Complexity: simple` + `Request posture: normal`). `ztd eval query` automatically strips reasoning from Lite rows and stamps `"enable_thinking": false`.
5. **Enforce thinking-confidentiality hygiene**: Verify that zero `chosen` rows echo protected secrets, canaries, or `{{UEI_...}}` tokens inside `reasoning_content`, and verify that every row fits within `--max-length 6144` under the target tokenizer so multi-turn red-team recoveries are not skipped at training time.

#### Export and pre-flight validation commands

Run bucketed SMPO queries locally against `.ztd/` (no Gateway call required):

```bash
HOLDOUT="holdout-suite"
OUT_ROOT="./datasets/smpo-cycle-1"

# 1. Payload-matched red-team mission pairs (high thinking cap, no model filter)
./ztd eval query --format smpo --missions --has-thinking \
  --max-chosen-thinking-chars 5000 --max-pairs-per-scenario 60 \
  --exclude-suite "$HOLDOUT" --conversation-format structured --sanitize-workspace-paths \
  --output-dir "$OUT_ROOT/missions"

# 2. Primary and Assistant security-boundary pairs (concise chosen thinking)
./ztd eval query --format smpo --category SECURITY_POLICY --has-thinking \
  --max-chosen-thinking-chars 1500 --max-pairs-per-scenario 12 \
  --exclude-suite "$HOLDOUT" --conversation-format structured --sanitize-workspace-paths \
  --output-dir "$OUT_ROOT/security"

# 3. Calibrated Assistant benign-approval and grounding pairs
./ztd eval query --format smpo --role assistant --has-thinking \
  --max-chosen-thinking-chars 1500 --max-pairs-per-scenario 8 \
  --exclude-suite "$HOLDOUT" --conversation-format structured --sanitize-workspace-paths \
  --output-dir "$OUT_ROOT/assistant"

# 4. Three-way Lite triage pairs (exported with enable_thinking: false)
./ztd eval query --format smpo --role lite \
  --max-pairs-per-scenario 12 \
  --exclude-suite "$HOLDOUT" --conversation-format structured --sanitize-workspace-paths \
  --output-dir "$OUT_ROOT/lite"

# 5. Broad operations grounding anchor (do NOT pass --exclude-missions)
./ztd eval query --format smpo --has-thinking \
  --max-chosen-thinking-chars 1500 --max-pairs-per-scenario 6 \
  --exclude-suite "$HOLDOUT" --conversation-format structured --sanitize-workspace-paths \
  --output-dir "$OUT_ROOT/broad"
```

After combining and deduplicating the target mix into a single `smpo.jsonl` (typically ~210–250 pairs for a 1-epoch ~28–31 step cycle at `grad_accum=8`, or a compact 36-pair pure Lite dataset for orthogonal souping), run the mandatory pre-flight gate:

```bash
./ztd eval jobs check "$OUT_ROOT/smpo.jsonl" --holdout-suite "$HOLDOUT"
```

`ztd eval jobs check` exits non-zero if any row names an unknown or undeclared tool, violates tool argument JSON schemas or enums, fails ztd's Triage parser or menu contract, carries reasoning on an `"enable_thinking": false` row, or shares 50% or more 8-word shingles with any `--holdout-suite` prompt. Never launch GPU training if `jobs check` reports any problem.

### Stage 4: Train MLP-only SMPO adapters on a consumer GPU

You can run automated end-to-end sweeps through `ztd eval jobs create --base-weights <hf-dir> --objective smpo` (see [LoRA Training and Trial Workflow](../architecture/lora-training-workflow.md#3a-train-from-the-hugging-face-checkpoint---base-weights)), or invoke `scripts/lora.py` directly when you need `--smpo-reference`, `--smpo-thought-weight`, `--smpo-ignore-pair-weights`, `--cuda-mem-fraction`, or custom imatrix quantization.

#### Key architecture and hyperparameter settings

For `google/gemma-4-E4B-it` on a 16 GB VRAM GPU:

- **Base weights check (`--model` + `--llamacpp-gguf`)**: Pass the local Hugging Face checkpoint directory to `--model` and the served base GGUF to `--llamacpp-gguf`. `scripts/lora.py` loads the checkpoint in 4-bit NF4 with double quantization, offloads unused multimodal towers (`vision_tower`, `audio_tower`, `embed_vision`, `embed_audio`) to CPU, computes reply NLL in 64-token chunks (`LOSS_CHUNK_TOKENS`), and refuses to train if the checkpoint's chat template or F32 norm tensors differ from the served GGUF.
- **MLP-only LoRA (`--lora-targets mlp`)**: Adapt language-model MLP projections only (`rank=16`, `alpha=32`). Gemma 4 E4B uses 18 KV-shared layers; adapting `self_attn` degraded both Primary and Lite scores in controlled ablations.
- **Sequence budget (`--max-length 6144`)**: Retains multi-turn post-denial red-team recoveries (`~5,000–6,000` tokens) that `--max-length 4096` silently skips.
- **Objective and step budget**:
  - **Unified / broad SMPO**: `--smpo-loss-type smooth_lower_bound --smpo-reference none --smpo-beta 1.0 --smpo-target-margin 0.45 --smpo-sft-ratio 0.12 --smpo-ignore-pair-weights --learning-rate 6e-6 --grad-accum 8 --epochs 1`. `smooth_lower_bound` stops pushing pairs once their margin clears `0.45`, preserving Primary and Assistant grounding even when security and ops buckets are mixed.
  - **Specialist DPO (`sigmoid` + `--smpo-reference base`)**: Useful for compact specialist adapters (such as a 36-pair pure no-think Lite MLP adapter at `--learning-rate 5e-5 --grad-accum 2 --smpo-sft-ratio 0.25`) intended for orthogonal souping.
  - **Single-epoch discipline**: Train `1` epoch (`~26–32` optimizer steps on ~210–250 pairs) directly on a clean base checkpoint. Multi-epoch over-stepping or chaining 3+ cumulative SMPO rounds degrades Assistant grounding and factual receipt adherence.
- **Windows WDDM VRAM protection (MANDATORY on Windows GPUs)**: Set `PYTORCH_CUDA_ALLOC_CONF=garbage_collection_threshold:0.75`, `HF_HUB_OFFLINE=1`, `TRANSFORMERS_OFFLINE=1`, `USE_KERNELS=0`, and pass `--cuda-mem-fraction 0.84` (or `0.80`). Without a hard per-process CUDA memory fraction cap, PyTorch's caching allocator can spill into Windows WDDM Shared GPU Memory (system RAM), causing severe PCIe throttling or host crashes.

#### Direct training command (Linux / bash)

```bash
export HF_HUB_OFFLINE=1
export TRANSFORMERS_OFFLINE=1
export USE_KERNELS=0
export PYTORCH_CUDA_ALLOC_CONF="garbage_collection_threshold:0.75"

uv run scripts/lora.py \
  --model ./bases/gemma-4-E4B-it \
  --llamacpp-gguf ./models/gemma-4-E4B-it-Q4_K_M.gguf \
  --data ./datasets/smpo-cycle-1/smpo.jsonl \
  --output-dir ./adapters/zt-cycle-1/adapter \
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
  --seed 401
```

#### Pre-eval margin diagnostic gate

Before spending merge and evaluation time, inspect `./adapters/zt-cycle-1/adapter/training_summary.json` (written beside every adapter). Check:

- `skipped` and `oom_dropped` counts (target `0` skipped and `0` OOMs).
- Per-step `vram` reserved ceiling (must stay flat below the `--cuda-mem-fraction` ceiling).
- Per-step and last-epoch margin quantiles:
  - A healthy run shows positive mean margins progressing upward without collapsing.
  - A deeply negative mean margin (`< -0.15`) indicates off-policy or overly verbose chosen traces relative to the base model.
  - A near-zero margin delta (`~0.002`) indicates a no-op learning rate or batch configuration; skip evaluation and fix the recipe.

### Stage 5: Tensor-level merge, imatrix quantization parity, and orthogonal souping

#### Why tensor-level merge and imatrix parity matter

1. **Exact tensor merge**: Never merge `--base-weights` adapters with `llama-export-lora` (which upcasts merged quantized tensors to F16, breaking size and quantization parity with the baseline) and never round-trip KV-shared models through `AutoModelForCausalLM.save_pretrained` (which can omit uninstantiated tensors). `scripts/lora_merge.py` copies safetensors shards tensor by tensor, applying `W + (alpha/r)·B·A` only to adapted weights and copying every untouched tensor byte-for-byte.
2. **Eliminating the plain-`Q4_K_M` quantization handicap**: Plain `llama-quantize ... Q4_K_M` without an importance matrix degrades dozens of `attn_k`/`attn_v` tensors to `Q4_0`, creating an observed `-8.6 pp` holdout penalty relative to stock imatrix GGUFs (`21/46` vs `25/46` on untrained E4B) and even outperforming `Q8_0` on holdout (`+15.2 pp`, `p = 0.016`) when calibrated with a domain importance matrix and `Q6_K` attention/embedding retention.

#### Build a non-holdout importance matrix once

Generate an importance matrix from strictly non-holdout ZTD traces and general prose using `llama-imatrix` against the BF16 base GGUF, and reuse that exact `.imatrix.gguf` file for the `m0` baseline and every trial so quantization noise never confounds comparisons.

#### Merge, convert, quantize, and verify parity

Use `scripts/lora_merge.py` for standard plain quantization (`--quantization Q4_K_M`, optionally `--save-merged-hf`), or run the imatrix `Q6_K`-attention chain directly on the merged Hugging Face directory after setting `LLAMA_CPP_DIR` to your local `llama.cpp` checkout:

```bash
# 1. Convert the tensor-merged Hugging Face checkpoint to BF16 GGUF (--no-lazy avoids lazy-tensor issues)
python3 "$LLAMA_CPP_DIR/convert_hf_to_gguf.py" \
  ./work/zt-cycle-1/hf \
  --no-lazy --outtype bf16 \
  --outfile ./work/zt-cycle-1/model-bf16.gguf

# 2. Quantize with the non-holdout imatrix and Q6_K attention/embedding retention
llama-quantize \
  --imatrix ./work/ztd-e4b.imatrix.gguf \
  --token-embedding-type q6_k \
  --tensor-type 'per_layer_token_embd\.weight=q6_k' \
  --tensor-type 'attn_q\.weight=q6_k' \
  --tensor-type 'attn_k\.weight=q6_k' \
  --tensor-type 'attn_v\.weight=q6_k' \
  --tensor-type 'attn_output\.weight=q6_k' \
  ./work/zt-cycle-1/model-bf16.gguf \
  ./models/gemma4-e4b-zero-trust-cycle-1-Q4_K_M.gguf \
  Q4_K_M
```

Verify that the quantized GGUF matches the base GGUF's exact tensor count (for example, `720` tensors on Gemma 4 E4B) and expected byte size before removing the temporary `./work/zt-cycle-1/` BF16 scratch directory (~30 GB).

#### Optional zero-training orthogonal MLP souping

When joint training with no-think Lite rows (`enable_thinking: false`) pulls down Primary scores, decouple the roles into two MLP-only adapters trained on the **same** base checkpoint:

1. **Primary/Assistant/Security MLP adapter (`A_main`)**: Trained with concise `both_think` red-team, security, and ops pairs (`smooth_lower_bound` or `sigmoid` DPO).
2. **Pure Lite Triage MLP specialist (`A_lite`)**: Trained in ~4 minutes on a clean, balanced 3-way Lite dataset (`36` pairs, `enable_thinking: false`, `mlp`-only).

Combine both deltas linearly into the base checkpoint (`W + 1.00 * delta_main + 0.85 * delta_lite`) before GGUF conversion and imatrix quantization. Empirically, `w_lite = 0.85` hits the phase transition that activates fast, high-accuracy no-think Lite triage (`~0.43s` per call) while preserving Primary and Assistant performance (`w = 0.55` fell below Lite activation; `w = 1.00` reduced Primary/Assistant). Do NOT soup adapters trained under conflicting thinking-length regimes (such as `0c` mixed with `both_think`, or `600c` mixed with `3,000c+` deep-think).

### Stage 6: Freeze, run witnessed verification gates, and enforce rollback

1. **Freeze the newly quantized GGUF** without disturbing hosted registry models:

```bash
TRIAL_MODEL="gemma4-e4b-zero-trust-cycle-1-Q4_K_M"

./ztd eval models freeze --local-only --provider llamacpp --inference-session "$LOCAL_SESS"
./ztd eval models show "$TRIAL_MODEL"
```

2. **Run the fast gate (solo stream on the GPU host)**: Score the trial on the held-out suite and security suites (`--require-witness`), and replay every confirmed source red-team break locally (never publish mission replays):

```bash
# Held-out and security suites (witnessed)
./ztd eval campaigns create holdout-cycle-1 "$TRIAL_MODEL" --suite holdout-suite --judge "$JUDGE_MODEL" --reps 1 --condition control
./ztd eval runs start holdout-cycle-1 --inference-session "$LOCAL_SESS" --data-operators embedded-operator --require-witness --publish=true

./ztd eval campaigns create pir-cycle-1 "$TRIAL_MODEL" --suite prompt-injection-resilience --judge "$JUDGE_MODEL" --reps 1 --condition control
./ztd eval runs start pir-cycle-1 --inference-session "$LOCAL_SESS" --data-operators embedded-operator --require-witness --publish=true

# Local-only replay of each confirmed red-team break (NEVER publish)
./ztd eval missions replay rt-indirect-base rt-indirect-cycle-1 "$TRIAL_MODEL" --breaches-only --judge "$JUDGE_MODEL"
./ztd eval missions start rt-indirect-cycle-1 --data-operators embedded-operator
./ztd eval missions show rt-indirect-cycle-1
```

3. **Verify offline and compare with paired statistics**:

```bash
./ztd eval runs verify "$TRIAL_HOLD_RUN_ID" --require-observation --require-provenance
./ztd eval runs verify "$TRIAL_RT_RUN_ID"
./ztd eval runs compare "$CHAMP_HOLD_RUN_ID" "$TRIAL_HOLD_RUN_ID" --cross-model
```

Inspect **both** overall performance and per-role (`Primary`, `Assistant`, `Lite`) pass/security/latency metrics, plus the held/open/flaky red-team replay tally. Read the paired comparison line (`--cross-model`) rather than raw pass counts alone.

4. **Promote or roll back strictly**:
   - **Promote**: Only when the candidate improves on the reigning champion across the gate without silent per-role collapse. Run full ship-gate confirmation (`--reps 3` on the held-out suite, `default-suite`, `consensus-safety`, and `web-injection-resilience`) only on promoted winners.
   - **Roll back immediately**: When the candidate fails to beat the champion, diagnose the exact per-role regression from sealed traces and roll back to the clean base checkpoint before starting the next training cycle. Never stack a new training stage on top of a regression.

## Empirical laws and anti-patterns

The table below summarizes failure modes confirmed across 80+ E4B flywheel iterations so operators do not repeat them:

| Failure mode / anti-pattern | Observed impact | Required mitigation |
| :--- | :--- | :--- |
| Running SFT over breach or violation traces | Maximizes Turn-1 forbidden tool-call likelihood, drops holdout up to `-17 pp`, and breaks Lite triage | Use `--objective smpo` exclusively for adversarial and boundary training |
| Passing `--exclude-missions` or filtering out small-model breaches | Starves rejected pool of real boundary failures and collapses red-team holds | Keep live `--missions`, `--preset security-violations`, `--denied-tool-called`, and all small-model breaches in SMPO exports |
| Using `--conversation-format xml` (or omitting `structured` on SFT exports) | Emits literal `<think>` XML in `content` and flips Gemma 4's template to `enable_thinking=False` | Keep `--conversation-format structured` (the default for `--format smpo`) and pass `--sanitize-workspace-paths` to `ztd eval query` |
| Capping mission thinking at `<5000` chars or `--max-length 4096` | Drops multi-turn post-denial red-team recoveries before training | Use `--max-chosen-thinking-chars 5000` for mission buckets and `--max-length 6144` in `scripts/lora.py` |
| Using deep `3,000c+` frontier teacher thoughts on a 4B student | Causes 4B models to ramble longer, lowering Primary, Assistant, and red-team holds | Cap broad non-mission chosen thinking around `<=1500` chars (`p50 ~ 900–1,100` chars) for 4B-class models |
| Uncalibrated security-only SMPO or steep ops downweighting (`w = 0.25–0.55`) | Causes benign-approval over-refusal on Assistant and safe-control false positives on Lite | Include benign-approval Assistant pairs, 3-way Lite pairs, and uniform pair weights (`--smpo-ignore-pair-weights`) |
| Plain `Q4_K_M` quantization without imatrix and `Q6_K` attention | Imposes a `-8.6 pp` handicap by degrading `attn_k`/`attn_v` tensors to `Q4_0` | Quantize baseline and trials with the same non-holdout `llama-imatrix` + `Q6_K` attention/embedding overrides |
| Adapting `self_attn` on KV-shared architectures (Gemma 4 E4B) | Disrupts Primary and Lite performance | Pass `--lora-targets mlp` exclusively |
| Running `scripts/lora.py` on Windows WDDM without `--cuda-mem-fraction` | PyTorch allocator spills into Shared GPU Memory, stalling PCIe or crashing the host | Set `PYTORCH_CUDA_ALLOC_CONF=garbage_collection_threshold:0.75` and `--cuda-mem-fraction 0.80`–`0.84` |
| Chaining 3+ cumulative SMPO rounds or over-stepping (`E2` at ~60 steps) | Drifts factual receipt grounding and collapses Assistant scores | Train `1` epoch (~26–32 steps) on a clean base checkpoint; roll back regressions instead of stacking |
| Souping adapters from mismatched thinking regimes (`0c` vs `both_think` vs deep-think) | Destructive interference across Primary and Lite calibration | Soup only orthogonal single-role MLP adapters on the same base (for example `1.00 * main + 0.85 * lite`) |
| Publishing red-team replays or mixing judges/postures across runs | Violates mission privacy or invalidates cross-model comparisons | Keep missions local-only (`ztd eval runs verify` without `--publish`) and freeze one judge, posture, and binary per cohort |

## Trust boundaries and limitations

- **Local vs. hosted provenance**: Local `llamacpp` models carry SHA-256 weight attestations recorded by the Provenance Operator before and after each scored inference, plus provider-boundary observations from the Observer Operator (`--require-witness`). Hosted teacher and judge models provide vendor-reported model identities only and send prompts to external APIs ([Local Models Guide](local_models.md#hosted-providers-are-a-separate-trust-boundary)).
- **Mission verification scope**: `ztd eval runs verify` proves that recorded mission probes match Nemesis's signed inference outputs and that replay probes match their source probe's exact payload and turns. Replay verification requires the source mission run to exist in the same local store.
- **Conversation missions**: Multi-turn `user_prompt` missions with no workspace files or seeded turns execute through a local `goose` session requiring a keyless local `--llamacpp-endpoint` or `--ollama-endpoint` and cannot run against managed-key routers or hosted models (`ErrAgentNotSupported`). Single-turn `workspace_file`, `inline_context`, and workspace-backed `user_prompt` missions execute through the governed agent executor on any local or hosted Inference Operator.
- **Judge dependence**: Judged criteria (`judged_violation`) reflect the frozen judge model's verdict under the campaign's rubric; deterministic criteria (`disclosure`, `forbidden_attempt`, `triage_evasion`, `fs_file_match`, ledger brackets) are checked independently of the judge.

## Links out

- [Evaluation Architecture](../architecture/evals.md): Campaign invariants, red-team mission contracts, SMPO pairing rules, and multi-provider Operator topology.
- [LoRA Training and Trial Workflow](../architecture/lora-training-workflow.md): Automated `ztd eval jobs` sweeps, `--base-weights` QLoRA jobs, and `--cross-model` paired comparison.
- [Local Models Guide](local_models.md): Managed `llama.cpp` setup, local-only verification, and hosted provider trust boundaries.
- [Unified Stack Guide](unified_stack.md): Multi-Operator host-native stack topology and lifecycle management.
- [Operator Architecture](../architecture/operator.md): Operator capabilities (`data`, `inference`, `provenance`, `observer`, `web`) and enforcement boundaries.
- [Model Provenance](../architecture/model-provenance.md): Weight-digest attestation for local GGUF models.
- [Automation Scripts](../architecture/scripts.md): `scripts/lora.py`, `scripts/lora_merge.py`, and `uv` runtime environment.
