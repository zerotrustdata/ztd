# Swapping or adding a base model

All model-specific behavior lives in `configs/models.yaml`, read only by `src/adapter.py` and `src/render.py`.
No training stage or eval module branches on model names.

## 1. Pick an immutable revision

Never pin a branch (`main`). Resolve the exact 40-character Hugging Face commit SHA of a BF16/FP16
checkpoint (avoid FP8-only repos such as non-BF16 Ministral 3, which cannot be trained).

## 2. Add the entry to `configs/models.yaml`

Copy the closest existing entry (for example `gemma-4-e4b` for a thinking/VLM model, or `qwen3-4b` for a
text-only thinking model) and fill in:

```yaml
models:
  my-model-4b:
    repo: org/My-Model-4B-Instruct
    revision: 0123456789abcdef0123456789abcdef01234567
    end_of_turn: ["<|im_end|>"]
    supports: [system, tools, parallel_tools, reasoning]
    thinking_switch: enable_thinking              # omit if template has no thinking toggle
    reasoning: {open: "<think>", close: "</think>"} # omit if no reasoning channel
    auto_class: causal-lm                         # or image-text-to-text for VLM wrappers
    lora_targets: all-linear                      # use a decoder-only regex for VLMs
    lora_targets_mlp: '.*layers\.\d+\.mlp\.(gate|up|down)_proj$'
    serve_args: [--enable-auto-tool-choice, --tool-call-parser, hermes]
    # trust_remote_code: true       # opt-in for pinned-SHA models loading via HF auto_map (e.g. k2-horizon-4b)
    # require_reasoning_field: true # opt-in when chat template requires a reasoning field on every assistant turn
```

Checklist for the fields:

- **`end_of_turn`**: Every token that closes an assistant turn (and tool-call turn if different). The last trained token must be in this list, and generation stops on all of them.
- **`auto_class` & `lora_targets`**: If `transformers` only loads the checkpoint via `AutoModelForImageTextToText` (e.g. Gemma 4, Ministral 3), set `auto_class: image-text-to-text` and use a regex for `lora_targets` and `lora_targets_mlp` so vision/audio towers never receive LoRA adapters. Never match `lm_head` (TRL GRPO rejects it).
- **`supports`**: List only capabilities the shipped chat template renders faithfully without dropping text or rewriting the prompt prefix.
- **`trust_remote_code`**: Optional opt-in boolean (default `false`), validated as a boolean in `src/adapter.py` and propagated through `ModelSpec.pretrained_kwargs`, `src/serve.py` (`--trust-remote-code`), and `eval/engines.py`. Enable it only for checkpoints pinned to an immutable 40-character commit SHA whose architecture or tokenizer requires Hugging Face `auto_map` code (for example `k2-horizon-4b`).
- **`require_reasoning_field`**: Optional opt-in boolean (default `false`), validated in `src/adapter.py` and applied in `src/render.py` when a model's chat template requires an explicit reasoning field on every assistant turn. When enabled, `src/render.py` injects empty `reasoning` and `reasoning_content` strings (`""`) on assistant turns that carry no reasoning (used by `k2-horizon-4b` to match `llama.cpp`'s `k2-horizon` parser).

## 3. Generate goldens and verify tokenization + serving parity

Run from `posttrain-kit/` (on CPU; add `VLLM_TARGET_DEVICE=cpu` for the serving test):

```bash
# 1. Generate golden token fixtures for the new model and inspect the diff
make golden

# 2. Verify masks, special tokens, round-trips, truncation, and padding (CPU, fast)
.venv/bin/python -m pytest -q tests/tokenization/ -m "not serving"

# 3. Verify byte-for-byte prompt token parity against vLLM's real chat renderer
VLLM_TARGET_DEVICE=cpu .venv/bin/python -m pytest -q tests/tokenization/test_serving_parity.py -k my-model-4b
```

*(Note: step 3 uses `vllm launch render` on CPU and requires the `render` extra from `make setup-cpu`; it has
been verified in Milestone 1 and should always be run for every newly added model template.)*

Inspect a real rendered mask visually on one of your training rows:

```bash
make mask MODEL=my-model-4b DATA=data/sft/train.jsonl ROW=0
```

Confirm that green (trained) tokens cover only assistant replies plus one `end_of_turn` token, and that no
system, user, or tool-result text is trained.

## 4. Run smoke + Phase-0 gate, then train

First verify the full pipeline on CPU with `smollm2-135m` if you also changed code:

```bash
make smoke
make gate RUN=runs/smoke/grpo GATE=configs/gate-smoke.yaml
```

Then point your training config at `model: my-model-4b` (or override via `--set model=my-model-4b`).

### Training against a local offline merged HF base (`model_path`)

To train on a locally merged checkpoint (for example, a prior ZTD base on `beepboop`) without uploading to
Hugging Face, keep `model:` set to the matching architecture entry in `configs/models.yaml` and pass
`model_path`:

```bash
.venv/bin/python -m src.pref \
  --config configs/train/ztd-pref-gemma4-e4b.yaml \
  --set model_path=/path/to/local-merged-hf-base
```

`eval/gate.py` hashes local base config/weight files separately so its baseline cache never collides with
the Hub base.

## 5. GPU confirmation (required before production training)

Commands in steps 3–4 verify tokenization and contracts on CPU. Before committing to a long run on a new
model, run a short 10–20 step GPU check (local 16 GB or Nebius BF16) to confirm:

- `lora_targets` / `lora_targets_mlp` match the expected number of trainable parameters.
- Peak VRAM fits your target budget (`cuda_mem_fraction: 0.80..0.82` on 16 GB WDDM).
- `make gate` passes with `0` contamination and `cut_off` near `0`.
