# Tokenizers, chat templates and loss masks

All conversation-to-token work happens in `src/render.py`. Training, eval and the tests use it; nothing
else builds a prompt. Tokenizers are never trained or modified.

## How a conversation becomes a training example

For each assistant turn the renderer runs the model's own chat template twice:

1. `prompt`: the messages before the turn, with `add_generation_prompt=True`. This is what vLLM feeds
   the model when it asks for that turn.
2. `full`: the same messages plus the turn.

The reply is `full` with `prompt` removed. Prompt and reply are encoded separately, and loss falls on
the reply only, up to and including its end-of-turn token.

Encoding them separately matters. Qwen3.5 opens the reply with `<think>\n`, and when a turn has no
reasoning the full text reads `<think>\n\n</think>`. Encoded in one piece, `\n\n` becomes a single
token that the server never produces at that point, because it encoded the prompt on its own.

Several turns share one sequence while each prompt continues the tokens before it. Qwen3, Qwen3.5 and
Gemma 4 remove earlier reasoning from the history, so their later turns may start a new sequence. That
costs some repeated tokens and keeps every turn behind a prompt the server would really send.

### What raises an error

| Error | Cause and fix |
| --- | --- |
| `the template does not support …` | The row needs a feature missing from `supports` in `configs/models.yaml`. Use another model or drop the row. |
| `has reasoning, so enable_thinking must be set to true` | The prompt would not ask for reasoning. Set `enable_thinking: true` on the row or in `template_kwargs`. |
| `the template dropped or changed the content/reasoning` | The template silently removed training text. |
| `the template rewrites the prompt once the reply is added` | The prompt is not a prefix of the full text. This template cannot be trained on faithfully. |
| `reply has no end-of-turn token` | `end_of_turn` is wrong for this model, or the template does not close the turn. |
| `contains the control token … as text` | Message text spells out a control token such as `<\|im_end\|>`. It would become a real control token. |

### Truncation and padding

`truncate` drops whole turns from the end until the sequence fits. It never cuts inside a turn, and it
returns nothing when the first turn does not fit. Training pads on the right with label -100.
Generation needs left padding; vLLM does not pad at all.

## What the tests check

Run `make test`. Every test runs for every model in `configs/models.yaml`.

| File | Checks |
| --- | --- |
| `test_serving_parity.py` | Starts `vllm launch render`, sends each prompt to `/v1/chat/completions/render`, and compares token IDs. This is vLLM's real request path, stopping where the engine would start. |
| `test_masks.py` | Trained spans hold the assistant text, end in exactly one end-of-turn token, and contain no system, user or tool text; everything else is masked; truncation never splits a turn. |
| `test_special_tokens.py` | Text and special tokens round-trip; BOS is not doubled; the server stops on every `end_of_turn` token; padding carries no loss. |
| `test_golden.py` | Token IDs and spans equal the stored files. |

To look at a mask yourself:

```bash
.venv/bin/python -m scripts.show_mask --model qwen3-4b --data rows.jsonl --row 0
```

Trained text is green. `--plain` marks it with `[[ ]]` instead, and `--ids` prints every token ID.

## When a golden test fails

The message shows the first token that differs. The cause is one of:

- **The revision in `models.yaml` changed.** Read the new template's diff on Hugging Face. If the change
  is wanted, run `make golden` and review the diff. Adapters trained under the old template should be
  evaluated again before use.
- **transformers or tokenizers was upgraded.** The same files now encode differently. Treat this as a
  bug until the parity test passes on the new versions too.
- **`src/render.py` changed.** Confirm the new tokens are the intended ones.

Never run `make golden` just to turn a test green.

## Serve with `--chat-template-content-format string`

vLLM guesses from the template whether message content should be a string or a list of text parts.
For Gemma 4 it guesses a list, and that branch of the template adds a space after the system text:
`be brief. <turn|>` instead of `be brief.<turn|>`. Training on strings and serving with the guess gives
every Gemma prompt with a system message different tokens. `src/serve.py` always passes the flag, and the parity
test failed without it. Pass the same flag to any vLLM server you start by hand.

## Ministral 3: the BF16 repo and a warning to ignore

`models.yaml` points at `Ministral-3-8B-Instruct-2512-BF16`. The main repo holds FP8 weights, which cannot be
trained. Both encode every golden conversation to the same token IDs.

Loading this tokenizer, transformers 5.18.0 warns about an "incorrect regex pattern" and suggests
`fix_mistral_regex=True`. Do not set it. Without the flag the IDs already match Mistral's own tekken tokenizer
and vLLM.

## Models that were tried and left out

- **Mistral-7B-Instruct-v0.3**: its template moves the system prompt into the last user turn and drops
  it when the last message is from the assistant, so the prompt is not a prefix of the full text.
- **DeepSeek-R1-0528-Qwen3-8B**: transformers 5.18.0 loads its tokenizer with the wrong class and
  loses spaces (`Be brief.` decodes to `ebrief.`). The round-trip test catches this.
- **DeepSeek-V3.1 tool calls**: the shipped template joins tool arguments as a string, and vLLM passes
  them as an object, so the server rejects tool-call history. The model stays in the list without `tools`.

## TRL's training templates are not used

TRL ships edited `*_training.jinja` templates with `{% generation %}` markers so it can compute masks. An
edited template can render differently from the one the server uses, which is the mismatch this
suite exists to prevent. The prefix diff needs no edits.

## If a model lacks a special token you need

First look for an unused reserved token (Llama 3.1 has `<|reserved_special_token_N|>`, Gemma has
`<unusedN>`). Using one needs no resize. Add a token only if there is none.

This is not enabled anywhere in the kit. The smallest procedure, with the pinned versions:

```python
added = tokenizer.add_special_tokens(
    {"extra_special_tokens": ["<|my_token|>"]}, replace_extra_special_tokens=False)
if len(tokenizer) > model.get_input_embeddings().weight.shape[0]:
    model.resize_token_embeddings(len(tokenizer), pad_to_multiple_of=64)
ids = tokenizer.convert_tokens_to_ids(["<|my_token|>"])
config = LoraConfig(..., trainable_token_indices=ids, ensure_weight_tying=True)
```

`replace_extra_special_tokens` defaults to `True`, which would unflag the model's existing extra tokens.
Many models pad the embedding matrix beyond the vocabulary, so a resize is often not needed.
`ensure_weight_tying` is for models that share input and output embeddings; for the others the output
row needs training as well.

Risks:

- The new row is untrained. Without `trainable_token_indices` a LoRA run never learns it.
- The adapter only works with the modified tokenizer. Save both together, and serve the merged
  checkpoint with that tokenizer instead of the pinned base one (`src/serve.py` uses the base one).
- A resize changes tensor shapes, so adapters, quantized files and GGUF conversions made from the original
  base no longer fit.
- The template must emit the token, so the golden files and parity checks have to be redone.
