# Known failure modes and regression guards

Every failure below was hit in development or real GPU runs. Keep the matching test green before changing
any of the affected code paths.

## 1. Resume silently restarted from the starting adapter

- **Where:** `src/pref.py` (`loss: dpo`) and `src/grpo.py` (`beta > 0`).
- **Cause:** TRL copies the starting LoRA adapter into a second adapter named `ref`. When resuming,
  `transformers 5.18.0` `Trainer._load_from_checkpoint` restores only adapter subdirectories (`ref/`) if any
  exist and silently skips the trained `default` adapter at the checkpoint root. Step counts looked right
  while weights reset to step 0.
- **Fix:** `src/common.py::_train` reloads `default` via `load_adapter_weights(trainer.model, checkpoint)`
  after `build(stage)`, checking only `.default.` keys for missing tensors.
- **Guard:** `tests/training/test_pref.py::test_resume_continues_as_if_never_interrupted` and
  `tests/training/test_grpo.py::test_resume_continues_as_if_never_interrupted`.

## 2. Full fine-tune reference loaded from repo `main`, not the pinned commit

- **Where:** `src/pref.py` (`loss: dpo`, `lora: null`) and `src/grpo.py` (`beta > 0`, `lora: null`).
- **Cause:** Without a PEFT adapter to clone, TRL calls `create_model_from_path(config._name_or_path, ...)`
  without a `revision`, silently pulling the Hugging Face repo's `main` branch.
- **Fix:** `src/common.py::reference_args` injects `model_init_kwargs={"revision": spec.revision}` for full
  fine-tunes.
- **Guard:** `test_a_full_fine_tune_compares_against_the_pinned_revision` in `test_pref.py` and `test_grpo.py`.

## 3. `CPOTrainer` `.map()` / `.filter()` triggered `datasets` / `dill` pickling crashes

- **Where:** `src/pref.py` (`simpo`, `smpo`, `orpo`) on Python 3.12 + `datasets 4.8.5`.
- **Cause:** `CPOTrainer.__init__` ran six `.map()`/`.filter()` passes on already-tokenized datasets and
  passed `processing_class` in `fn_kwargs`, forcing `dill` to pickle `PreTrainedTokenizerFast`. Repeated
  in-process runs hit intermittent `SIGSEGV` / pickle corruption.
- **Fix:** `_SkipPrepare` in `src/pref.py` bypasses `CPOTrainer`'s redundant preprocessing and restores the
  pre-tokenized datasets immediately after init; custom loss closures capture only primitive scalars.
- **Guard:** `tests/training/test_pref.py` (all loss modes run repeatedly in one process).

## 4. Offloading Gemma 4's `vision_tower` flipped `model.device` to `cpu`

- **Where:** `src/adapter.py::offload_multimodal_towers` on Gemma 4 VLM checkpoints during GPU `generate()` /
  GRPO rollouts.
- **Cause:** `PreTrainedModel.device` inspects the first parameter of the model. On Gemma 4 E4B/E2B,
  `vision_tower` holds the first parameter, so moving it to CPU made `model.device` report `cpu` and crashed
  CUDA generation.
- **Fix:** `offload_multimodal_towers` identifies whichever top-level tower owns the first parameter and
  leaves it on GPU while still offloading `audio_tower`, `embed_vision`, and `embed_audio`.
- **Guard:** `tests/training/test_adapter.py` (first-parameter tower regression test).

## 5. Adapting `self_attn` on Gemma 4 causes `<|channel>thought` repetition loops

- **Where:** Gemma 4 E4B/E2B LoRA runs (`lora.targets: all`).
- **Cause:** Gemma 4 shares KV projections across 18 sliding-window layers. Adapting `self_attn` (`v_proj` /
  `o_proj`) destabilizes reasoning termination and triggers infinite `<|channel>thought` loops.
- **Fix:** Use `lora.targets: mlp` (`lora_targets_mlp` in `configs/models.yaml`) for all Gemma 4 ZTD runs.
- **Guard:** `tests/training/test_adapter.py::test_lora_targets_mlp_only` and `load_adapter_weights`
  `target_modules` verification.

## 6. TRL 1.20.0 rejects LoRA adapters on `lm_head` in GRPO

- **Where:** `src/grpo.py` with any `lora_targets` matching `lm_head`.
- **Cause:** `GRPOTrainer` in `trl/trainer/grpo_trainer.py` raises `ValueError: Applying a PEFT adapter to lm_head is not
  supported`.
- **Fix:** Never include `lm_head` in `lora_targets` or `lora_targets_mlp`.

## 7. NaN / Inf loss hidden by `transformers` log averaging

- **Where:** Any training stage (`sft`, `pref`, `grpo`).
- **Cause:** `transformers`' default trainer averages NaN losses into earlier steps, masking divergence.
- **Fix:** `src/metrics.py` inspects raw step loss and aborts immediately with exit code `1` on NaN or Inf.
- **Guard:** `tests/training/test_metrics.py`.

## 8. Other operational traps to remember

- **Token-count restart on resume:** `metrics.jsonl` restarts cumulative token throughput counters after
  `--resume`; step numbers and weights remain continuous.
- **Template silently drops content:** `src/render.py` refuses to train (`RenderError`) if a chat template
  drops message content, reasoning, or tool calls, or if an `enable_thinking: false` row carries reasoning.
  Fix the row or model entry instead of bypassing the check.
- **Gemma 4 serving space mismatch:** Serving Gemma 4 with vLLM without `--chat-template-content-format
  string` inserts a trailing space after system prompts (`be brief. <turn|>`). `src/serve.py` passes it
  automatically; pass it manually to any standalone `vllm serve` command.
- **Ministral 3 date-dependent golden drift:** Ministral 3's shipped Jinja template injects the current
  calendar date (`strftime`), so `tests/tokenization/test_golden.py[ministral-3-8b]` expects the date recorded
  in its golden fixture when run on a later day.
- **Keep `init_adapter` until the next stage completes:** Resuming DPO or GRPO (`beta > 0`) rebuilds the
  reference adapter from `init_adapter`. Deleting the prior stage's `final/` directory breaks `--resume`.
