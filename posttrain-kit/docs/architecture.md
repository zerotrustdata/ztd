# Architecture, defaults and pinned stack

`posttrain-kit` is a self-contained SFT -> preference -> GRPO -> Phase-0 eval gate toolkit inside the `ztd` monorepo (see [PLAN.md](../PLAN.md) and the [Post-Training Guide](../../docs/guides/post-training.md)). It runs from local code, local data and pinned open-weight models. No hosted LLM is called and no closed-model output is used as training data or target.

## Division of responsibility with `ztd`

| Concern | Owner | Entry point |
| :--- | :--- | :--- |
| Governed trace curation, surprise harvesting, SMPO export, holdout validation | `ztd` | `ztd eval missions`, `ztd eval query --format smpo`, `ztd eval query --surprises`, `ztd eval jobs check` |
| Declarative end-to-end training pipelines & standing-floor gating | `ztd` + `posttrain-kit` | `ztd eval jobs pipelines validate|run|status|list`, `configs/pipelines/*.yaml` |
| Compiled offline Policy Oracle for GRPO & drill verification | `ztd` + `posttrain-kit` | `ztd engine policy-eval-batch --serve-stdio`, `src/rewards/ztd_policy_oracle.py` |
| Policy-to-drill synthesis, GRPO & SFT dataset builders | `posttrain-kit` | `scripts/synthesize_policy_drills.py`, `scripts/export_ztd_grpo.py`, `scripts/build_primary_v3_grpo.py`, `scripts/build_functiongemma_v2_sft.py`, `scripts/build_functiongemma_v3_sft.py`, `scripts/build_functiongemma_v3_grpo.py` |
| SFT, SMPO/SimPO/DPO/ORPO, and online GRPO training | `posttrain-kit` | `src/sft.py`, `src/pref.py`, `src/grpo.py` |
| System One decision-head training (KD soft-label distillation & `exclude_tasks`), mining, teacher scoring & calibration | `posttrain-kit` | `src/decider.py`, `scripts/build_decider_dataset.py`, `scripts/mine_escalation_traces.py`, `scripts/score_decider_teacher.py`, `scripts/fit_gguf_temperature.py` |
| Arbiter GGUF export, production-parity auditing, cascade/jury analysis, model comparison & champion publishing | `posttrain-kit` | `scripts/export_arbiter_gguf.sh`, `scripts/audit_arbiter_gguf.py`, `scripts/analyze_cascade_and_jury.py`, `scripts/compare_decision_models.py`, `scripts/publish_hf_champions.py` |
| Fast pre-merge Phase-0 contamination & OOD regression gate | `posttrain-kit` | `eval/gate.py` (`make gate`) |
| Tensor-level LoRA merge, orthogonal souping, imatrix GGUF quant | `ztd` | `scripts/lora_merge.py` (consumes `runs/<stage>/final/` directly) |
| Witnessed multi-role benchmark evaluation & promotion | `ztd` | `ztd eval campaigns/runs`, `ztd eval runs compare --cross-model` |

## Module map

```text
configs/
  models.yaml         Model adapter specs (repo, full SHA revision, stop tokens, template facts, LoRA regexes; covers Gemma 4, Qwen 3/3.5, Granite 4.2, `functiongemma-270m`, `k2-horizon-4b`, and more)
  optim/*.yaml        Optimizer configs (adamw, adamw_8bit, adamw_paged, muon)
  pipelines/*.yaml    Declarative `ztd-training-pipeline-v1` manifests consumed by `ztd eval jobs pipelines`
  templates/*.jinja   System One Jinja templates matching GGUF `tokenizer.chat_template.systemone`
  train/*.yaml        Stage configs (sft, pref, grpo, decider/controller, smoke-*, ztd-*)
  gate*.yaml          Phase-0 eval gate suites, tolerances, and contamination thresholds
src/
  adapter.py          Loads models.yaml (or local model_path), tokenizer, model; resolves LoRA targets;
                      offloads safe multimodal towers; verifies adapter target_modules on load
  render.py           Single source of truth for chat rendering, prefix-diff loss masking, reply extraction
                      (visible vs raw_reply_text), and model-agnostic thought/action splitting
  data.py             Strict JSONL loaders (SFTRow, PrefRow, GRPORow); fails closed with {path}:{line}
  config.py           YAML + --set key=value parser into frozen RunConfig dataclasses
  optim.py            Builds AdamW / bitsandbytes / Muon (LoRA-only) from configs/optim/*.yaml
  common.py           Seeds, CUDA TF32 + cuda_mem_fraction, checkpoint resume, fp32 trainable guard,
                      run.json provenance, final save, pinned full-FT reference args, end-of-run gate hook
  metrics.py          Appends step time, token throughput, peak VRAM to metrics.jsonl; stops on NaN/Inf loss
  serve.py            Manages local vLLM render/serve subprocess and no-proxy HTTP client
  sft.py pref.py grpo.py  Thin stage entry points over TRL SFTTrainer, CPOTrainer/DPOTrainer, GRPOTrainer
  decider.py          Single-position `logits_to_keep=1` System One decision-head trainer (`ztd-engine` parity,
                      soft-label KD via `teacher_probs`/`distill_alpha`/`distill_temperature`/`distill_alpha_by_task`,
                      and `exclude_tasks` filtering)
  rewards/            Pure deterministic rewards (`answers.py`, `ztd_security.py`) plus persistent Go Policy
                      Oracle client (`ztd_policy_oracle.py` over `ztd engine policy-eval-batch --serve-stdio`)
eval/
  contamination.py    Word n-gram overlap check across the full init_adapter run.json lineage
  engines.py          HFEngine (CPU/CUDA/4-bit) and VLLMEngine (base/LoRA/merged, prompt_logprobs verified)
  scoring.py          Flat JSONL scoring for SFT (loss), Pref (pair_accuracy, margin), GRPO (rewards, cut_off)
  gate.py             Baseline cache, regression diff, runs/.accepted/ pointer, exit codes 0 / 1 / 2
scripts/
  show_mask.py                  Visualizes rendered prefix-diff loss masks for a model and JSONL row
  sweep.py                      Runs reproducible optimizer/hyperparameter grids from configs/sweep.yaml
  toy_data.py                   Generates synthetic smoke datasets for CPU pipeline verification
  export_ztd_grpo.py            Exports curated ZTD traces into validated GRPO JSONL datasets
  synthesize_policy_drills.py   Cold-start policy-to-drill synthesizer reading `ztd-domain-pack-v1` packs and verifying drills via `ztd engine policy-eval-batch --serve-stdio`
  build_decider_dataset.py      Builds multi-task System One decision-head corpora
  mine_escalation_traces.py     Mines Dash->Sage escalation labels from sealed formation chat traces
  score_decider_teacher.py      Scores decider training rows via `/v1/systemone` and fits train-only Platt calibration for KD `teacher_probs`
  build_primary_v3_grpo.py      Builds zero-leakage receipt-verified GRPO drills for `ztd-primary-e4b-v3`
  build_functiongemma_v2_sft.py Builds zero-leakage tool-calling SFT datasets for `functiongemma-270m`
  build_functiongemma_v3_sft.py Builds zero-leakage multi-turn tool-use, IPI-immunity, and receipt-reconciliation SFT datasets for `functiongemma-270m-zero-trust-dash-v3`
  build_functiongemma_v3_grpo.py Builds balanced Policy-Oracle + IPI-immunity GRPO drills for `functiongemma-270m-zero-trust-dash-v3`
  fit_gguf_temperature.py       Fits post-quantization temperature calibration on GGUF decision logits
  export_arbiter_gguf.sh        RAM-safe multi-stage LoRA/HF-to-Q8_0 GGUF export stamped with `pplx-decider` and System One template metadata
  audit_arbiter_gguf.py         Production-parity audit of System One Arbiter GGUFs via `ztd engine serve` (`/v1/systemone`)
  analyze_cascade_and_jury.py   Offline Confident-Exit Cascade Pareto and Condorcet Heterogeneous Tiny-Decider Jury analysis
  compare_decision_models.py    Compares ZTD Policy-Compiled Arbiters against external decision models (calibration, bootstrap CIs, exact McNemar, Pareto)
  publish_hf_champions.py       Renders model cards, verifies SHA-256 digests, publishes champion GGUFs to Hugging Face, and guards legacy cleanup
```

## Stage chaining and provenance

Each LoRA stage writes `<output_dir>/run.json` (resolved config, optimizer options, repo + pinned revision, dataset SHA-256 hashes, package versions, and `init_adapter_sha256`), `metrics.jsonl`, and `final/`. Chaining uses `init_adapter: runs/<prev>/final` and requires the same `lora.r` and target modules.

- **No full-model chaining:** `init_adapter` requires a `lora` section. A full fine-tune (`lora: null`) always restarts from the base model in `models.yaml` (or `model_path`).
- **Local merged bases:** Set `model_path` (or `--set model_path=...`) to train against a local offline merged HF directory while retaining the `models.yaml` template/stop-token spec. Hub repos remain pinned to 40-char commit SHAs.

## Defaults rationale (summary)

Details live in [tokenizer.md](tokenizer.md), [optimizer.md](optimizer.md), and [rl.md](rl.md). Key kit-wide defaults:

| Area | Default | Why |
| --- | --- | --- |
| Loss masking | Prefix-diff on shipped template | Guarantees training prompts match serving prompts without editing Jinja templates |
| LoRA rank & scaling | `r: 16`, `alpha: 32`, `dropout: 0.0` | Fits 4-bit E4B on 16 GB; holding `alpha=32` stabilizes LR across ranks |
| Gemma 4 LoRA targets | `lora.targets: mlp` | Adapting `self_attn` on Gemma 4's KV-shared sliding-window layers triggers thought loops |
| Trainable precision | Always fp32 (`keep_trainable_fp32`) | Prevents bf16 rounding from zeroing out 5e-6..3e-5 preference/GRPO updates |
| Optimizer | `adamw`, `weight_decay: 0`, clip `1.0` | LoRA state is ~279 MB at r=16; LR and data dominate optimizer choice |
| ZTD preference loss | `loss: smpo`, `simpo_gamma: 0.60`, `cpo_alpha: 0.15`, `ignore_pair_weights: true` | Matches `scripts/lora.py` `smooth_lower_bound`; prevents score-smoothing from starving ops gradients |
| Online GRPO | `num_generations: 8`, `temperature: 1.0`, `loss_type: dapo`, `beta: 0.01..0.025` | Balances group variance on 1 GPU; small KL anchor prevents drift without killing exploration |
| 16 GB WDDM safety | `load_in_4bit: true`, `cuda_mem_fraction: 0.80..0.82` | Keeps peak VRAM below Windows WDDM shared-RAM spill (~9.4 GiB for 4-bit `HFEngine`) |

## Pinned stack and version conflicts

Locked in `uv.lock` with mutually exclusive extras (`cpu`, `render`, `gpu`, `verl`):

| Package | Pinned | Constraint / Conflict |
| --- | --- | --- |
| `torch` | `2.14.0` | Capped `< 2.15` by Unsloth |
| `transformers` | `5.18.0` | Capped `<= 5.18.0` by Unsloth and `< 5.19` by `verl` |
| `trl` | `1.20.0` | Matches `transformers 5.18.0`; `GRPOTrainer` rejects LoRA on `lm_head` |
| `peft` | `0.22.0` | Used for adapter creation, loading, and `target_modules` verification |
| `vllm` | `0.33.0` | `verl`'s own extra expects `vllm 0.34.0` — **`verl` + `vllm 0.33.0` is untested** |
| `unsloth` | `2026.12.13` | `gpu` extra only; fused loss active when `thought_weight == 1.0` |
| `bitsandbytes` | `0.51.0` | `gpu` extra only (`adamw_8bit`, `adamw_paged`, 4-bit loading) |
| `datasets` | `4.8.5` | Requires `_SkipPrepare` in `src/pref.py` to avoid `dill` tokenizer pickling crashes |

`vllm launch render` (CPU serving parity tests) requires `VLLM_TARGET_DEVICE=cpu`.

## Verification matrix (what has been run vs. not run)

| Command / Feature | Status | Notes |
| --- | --- | --- |
| `make test-fast` (`pytest -q -m "not serving"`) | **Run & passing** | CPU box (4 GB `MemoryMax`); 722+ tests pass; 2 bitsandbytes tests skip on CPU |
| `make smoke && make gate RUN=runs/smoke/grpo GATE=configs/gate-smoke.yaml` | **Run & passing** | CPU box (6 GB `MemoryMax`); SFT -> Pref -> GRPO + 3-stage lineage gate verified |
| `pytest -m serving` (`vllm launch render` parity) | **Run in M1** | Not re-run after M3/M4 additions; run before cutting a new model template |
| `src.pref` & `src.grpo` (`backend: hf`, `load_in_4bit: false`) on Gemma 4 E4B | **Run & passing** | Nebius RTX PRO 6000 (96 GB) and H200 (141 GB) BF16 bursts |
| `eval.gate` (`HFEngine`, `load_in_4bit: true`, `cuda_mem_fraction: 0.82`) | **Run & passing** | Nebius RTX PRO 6000: peaks at 9.17 GiB alloc / 9.40 GiB reserved |
| `make setup-gpu`, `backend: unsloth`, `adamw_8bit`/`adamw_paged` | **Not yet run** | Requires local 16 GB Linux/WSL2 GPU box |
| `eval.gate` with `engine: vllm`, GRPO with `use_vllm: true`, `verl` extra | **Not yet run** | Request payloads verified against vLLM 0.33.0 schemas; live GPU execution pending |
