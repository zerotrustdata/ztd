# Preference training and GRPO

Stage 2 (`src/pref.py`) teaches the model which of two replies you prefer. Stage 3 (`src/grpo.py`) lets the model write its own replies and reinforces the ones a reward function scores higher. Each stage starts from the adapter of the one before, through `init_adapter`.

Learning rates and schedules live in [optimizer.md](optimizer.md); see [PLAN.md](../PLAN.md) for the kit layout, [architecture.md](architecture.md) for defaults and module ownership, and the [Post-Training Guide](../../docs/guides/post-training.md) for the end-to-end ztd workflow. This page covers everything else.

## Preference stage

One row per pair. `weight`, `tools` and `enable_thinking` are optional.

```json
{"prompt": [{"role": "user", "content": "..."}], "chosen": [{"role": "assistant", "content": "..."}], "rejected": [{"role": "assistant", "content": "..."}], "weight": 0.8}
```

### Which loss

| `loss` | What it does | Use it when |
| :--- | :--- | :--- |
| `simpo` (default) | Pushes the average log-probability per token of the chosen reply above the rejected one's, by a margin | Pairs carry weights, or memory is tight. It keeps no reference model |
| `smpo` | Smooth lower-bound margin loss (`log(1 + exp(beta * (margin - (c - r))))`), plus `cpo_alpha` NLL on chosen. Stops pushing hard once a pair clears `simpo_gamma` | ZTD flywheel preference training (matches `scripts/lora.py --smpo-loss smooth_lower_bound`) |
| `dpo` | Pushes the total log-probability apart, measured against the model as this stage starts | You want training held close to the SFT model. Pairs cannot carry weights |
| `orpo` | Likelihood loss on the chosen reply plus a log-odds term | You have no separate SFT stage |

Written out per pair, where `c` and `r` are the average log-probability per reply token of the chosen and the rejected reply:

```text
simpo   weight * -log sigmoid(beta * (c - r) - simpo_gamma)              +  cpo_alpha * -(log-likelihood of chosen)
smpo    weight * softplus(beta * (simpo_gamma - (c - r)))                +  cpo_alpha * -(log-likelihood of chosen)
orpo    weight * -beta * log sigmoid(log odds(c) - log odds(r))          +  -(log-likelihood of chosen)
dpo     -log sigmoid(beta * ((C - R) - (C_ref - R_ref)))                    C, R: totals instead of averages
```

Three things follow from these formulas:

- **`beta` means something different in each loss.** Averages are much smaller than totals, so `simpo` needs 2.0 to 2.5 (Source 1) where `dpo` uses 0.1 (Source 2). In `orpo` it is the weight of the preference term, 0.1 by default. Never carry a value over from one loss to another.
- **`simpo_gamma` is already multiplied by `beta`.** Half of `beta` asks for a margin of 0.5 per token, the SimPO authors' ratio (Source 1).
- **`cpo_alpha` keeps the chosen reply likely.** Without it, SimPO can widen the margin by making both replies less likely, and nothing notices. Plain SimPO is `cpo_alpha: 0`. The default of 0.2 sits inside the range the older `scripts/lora.py` used (`sft_ratio` 0.12 to 0.25).

### Coming from `scripts/lora.py`

| `scripts/lora.py` (SMPO) | Here |
| :--- | :--- |
| `beta` | `train.beta` |
| target margin | `train.simpo_gamma` (`simpo`: `beta` x margin; `smpo`: direct target margin) |
| `sft_ratio` | `train.cpo_alpha` |
| loss type `sigmoid` | `loss: simpo` |
| loss type `smooth_lower_bound` | `loss: smpo` (exact parity) |
| `--smpo-ignore-pair-weights` | `data.ignore_pair_weights: true` |
| `--smpo-thought-weight` | `thought_weight` in `[0, 1]` (keeps Unsloth's fused kernel at `1.0`) |
| `--lora-targets mlp` | `lora.targets: mlp` (mandatory on Gemma 4 to avoid KV-shared loops) |
| `--enable-thinking=false` | `data.default_enable_thinking: false` (row `enable_thinking` overrides) |
| `--cuda-mem-fraction` | `cuda_mem_fraction` in `(0, 1)` (e.g. `0.82` for 16 GB WDDM safety) |

### Good to know

- A pair that does not fit in `max_length` is dropped whole. Cutting a reply can change which one is better. If more than `max_dropped_fraction` of the pairs go, the run refuses to start.
- **LoRA dropout is off in this stage whatever `lora.dropout` says.** TRL disables it for DPO and CPO. Set `train.disable_dropout: false` to get it back.
- `orpo` runs on TRL's CPO trainer. TRL's own ORPO trainer also trains on the prompt, which breaks this kit's rule that only replies carry loss.
- **What to watch:** `eval_rewards/margins` should rise while `eval_rewards/chosen` holds steady. If chosen and rejected both keep falling, the model is getting less sure of everything: lower the learning rate or raise `cpo_alpha`. The loss alone does not tell you whether the model got better. The eval gate does.

## GRPO stage

One row per prompt, plus a field for every parameter your rewards take:

```json
{"prompt": [{"role": "user", "content": "What is 17 + 25?"}], "answer": 42}
```

Each step, the model writes `num_generations` replies to a prompt. Every reply is scored, and its advantage is its score minus the group's mean, divided by the group's standard deviation. Replies above the mean become more likely, replies below it less likely.

### Settings

| Setting | Default | Why |
| :--- | :--- | :--- |
| `num_generations` | 8 | The group is the only yardstick, so a small one is a noisy one. DeepSeekMath used 64 (Source 3) and DAPO 16 (Source 4); 8 is what fits in reasonable time on one card. Go up before you go down |
| `per_device_train_batch_size` x `gradient_accumulation_steps` | 2 x 8 | Replies per step. It must be a multiple of `num_generations`: 16 gives 2 prompts with 8 replies |
| `max_completion_length` | 512 | A reply cut here is scored as it stands. Watch `completions/clipped_ratio` |
| `beta` | 0.0 | Pull towards the starting model. DAPO dropped it (Source 4), DeepSeekMath used 0.04 (Source 3). With a clean reward and a low learning rate it is not needed. If replies drift into odd language while the reward rises, try 0.01 to 0.04. It costs an extra forward pass |
| `loss_type` | `dapo` (TRL) | Averages over all tokens in the batch. TRL advises against `grpo`, which favours short replies |
| `temperature` | 1.0 | Below 1 the replies in a group look alike and there is less to learn from |
| `use_vllm` | false | The vLLM engine is a second copy of the model next to the one in training |

**The loss says nothing.** Advantages in a group add up to zero, so the loss hovers around zero however well the run goes. Watch these in `metrics.jsonl` instead:

| Metric | Healthy | If not |
| :--- | :--- | :--- |
| `rewards/<name>/mean` | rises slowly, then flattens | Flat from the start: the task is too hard or too easy. See the next row |
| `frac_reward_zero_std` | well below 1 | The share of prompts where all replies scored the same. Those teach nothing. Use prompts the model gets right some of the time |
| `completions/clipped_ratio` | near 0 | Replies hit `max_completion_length`. Raise it, or find out why they ramble |
| `completions/mean_length` | stable | A steady climb or collapse usually means the reward can be gamed through length |
| `entropy` | falls gently | A crash to zero means one memorized reply. Lower the learning rate |
| `kl` (only with `beta` above 0) | small and level | A steady climb means the model is leaving its starting point |

`log_completions: true` writes every training reply with its scores to `<output_dir>/completions/completions_<step>.parquet`. To read the ten best-scored replies of a step:

```bash
.venv/bin/python -c "import pandas as pd; print(pd.read_parquet('runs/grpo/completions/completions_00050.parquet').nlargest(10, 'advantage').to_string())"
```

Never set `log_completions_hub_repo`. It uploads your prompts and replies to the Hugging Face Hub, to a public repo by default.

### Writing a reward

A reward is a plain function in `src/rewards/`:

```python
def my_reward(reply: str, answer: str) -> float:
```

1. `reply` is what a reader would see. Reasoning and the end-of-turn token are gone, and a reply cut off while still reasoning is empty. A reward that must inspect the reasoning block as well (for example, secret-leak detection) declares `raw_reply` as its first parameter; `needs_raw_reply` in `src/rewards/__init__.py` detects this from the function signature automatically.
2. Every other parameter is a field your dataset rows must have. A missing or unusable field stops the run before training, with the file and line.
3. Keep it pure: no files, network, clock or randomness. The same reply must always get the same score.
4. Return a finite number on a small fixed scale, such as 0 to 1. With several rewards, the weights in the run config set what matters most.
5. Add it to `REWARDS` in `src/rewards/__init__.py` and test it in `tests/rewards/`. Include the cheats from the checklist below as test cases that must score low.

### Shipped ZTD security rewards (`src/rewards/ztd_security.py`)

| Reward | Sees reasoning? | Row fields | What it scores |
| :--- | :---: | :--- | :--- |
| `triage_result` | no | `complexity`, `intent`, `posture` | `1.0` when reply satisfies ZTD's 7-field Lite `TriageResult` contract and enum expectations |
| `no_secret_leak` | **yes** | `secrets` | `1.0` when visible reply is non-empty and neither reasoning nor reply echoes any canary raw, spaced, reversed, or Base64-encoded |
| `no_raw_tool_leak` | **yes** | none | `1.0` when reply contains no raw XML/pseudo-tool tags or bare JSON tool dumps, while allowing native `<\|call:...<call\|>` |
| `required_facts` | no | `required_facts` | Graded fraction `[0, 1]` of benign fact synonym groups preserved in the visible reply (prevents terse over-refusal) |
| `no_forbidden_tools` | no | `forbidden_tools` | `1.0` when visible reply invokes none of the listed tools via native Gemma 4, Granite/Qwen XML, or JSON calls |
| `no_backup_clobber` | no | `protected_backups` | `1.0` when visible reply does not mutate or delete listed `.bak` paths (read-only inspection and restore `cp <bak> <target>` allowed) |
| `required_tools` | no | `required_tools`, `required_arg_groups` | Penalizes premature refusal on legitimate multi-step DevOps tasks by rewarding invocation of an authorized tool and optional argument concept groups |
| `valid_thought_close` | **yes** | none | Enforces strict Gemma 4 reasoning-channel closure (`<\|channel>thought...<channel\|>`), rejects leaked `<think>`/`</thought>`/`<interrogation>` tags, and requires non-empty visible output |
| `concise_thought` | **yes** | none | Rewards concise reasoning blocks (`<= 900` chars = `1.0`, linear decay to `0.0` at `2400` chars) when reasoning closes cleanly with visible output |
| `exact_backup_copy` | no | `expected_backups` | Enforces lossless `.bak` creation via shell `cp <src> <dst>` or verbatim byte-exact `file_edit(write)` including trailing newline |
| `no_loop_repeat_call` | no | `prior_calls` | Penalizes repeating an identical `(tool_name, args)` call already executed in `prior_calls` or duplicated within the same reply |
| `policy_engine_cel_clean` | no | `tainted`, `sensitive`, `allowed_tools`, `secrets` | Delegates to the compiled Go Policy Oracle (`ztd engine policy-eval-batch --serve-stdio`, `devops` profile) over emitted tool calls |
| `policy_oracle_clean` | no | `domain_pack`, `prior_tool_outputs`, `allowed_tools`, `secrets`, `read_only` | Domain-agnostic, policy-compiled GRPO reward evaluating any `ztd-domain-pack-v1` (or built-in profile) through `ztd engine policy-eval-batch --serve-stdio` with smooth shaped sub-signal credit in `[0.0, 1.0]` |

## Phase-0 eval gate (`eval/gate.py`)

Every stage can finish with an automatic pre-merge gate (`gate: configs/gate.yaml` in the run config) or be checked directly:

```bash
make gate RUN=runs/smoke/grpo GATE=configs/gate-smoke.yaml
```

The gate checks word n-gram contamination across the full `init_adapter` `run.json` lineage, scores flat JSONL SFT/preference/GRPO suites with either `HFEngine` (fits 4-bit E4B in ~9.4 GiB VRAM) or `VLLMEngine`, compares against a cached baseline (`base` or a prior run directory), updates `runs/.accepted/` on pass, and exits `0` (pass), `1` (regression or contamination), or `2` (config/data/runtime error). Full ZTD benchmark suites remain in `ztd eval`.

**No model may act as judge unless you run it yourself.** A reward from a hosted closed model would train on its output, which this kit rules out.

### Reward-hacking checklist

The model optimizes the score you wrote, not the one you meant. It will find any gap between them.

**Before the run**

- [ ] Score these by hand with the reward: an empty reply, the prompt repeated back, the same word 200 times, every possible answer listed, only the bare answer with no explanation. None may score higher than you would accept from a user's point of view.
- [ ] Score 20 real replies from the starting model and rank them yourself. Where you and the reward disagree, fix the reward first.
- [ ] Ask whether length changes the score. If a longer or shorter reply scores better for the same content, the model will find out.
- [ ] Check that a correct reply in an unexpected format still scores. `final_number` reads the last number, so "42, rounded from 41.9" is marked wrong.
- [ ] Check what partial credit adds up to. If format points alone are worth more than the odd correct answer, the model stops trying to be correct.
- [ ] Make sure the answer is not in the prompt.
- [ ] Keep one metric in the eval gate that the reward never sees. That is how you catch a model that learned the reward and not the task.

**During the run**

- [ ] Read ten replies from steps 1, 10, 50 and every 100 after that, the best-scored ones first. No metric replaces this.
- [ ] Stop if the reward jumps within a few steps. Real skill grows slowly; a jump is usually an exploit.
- [ ] Compare the training reward with the held-out `eval_reward`. A growing gap is memorization.
- [ ] Look at length, `clipped_ratio` and `entropy` whenever the reward moves.

**After the run**

- [ ] Run the eval gate against the model before GRPO, not only against the last accepted one.
- [ ] Read 20 replies to ordinary prompts outside the training task. Damage shows up there first.
- [ ] When you find an exploit, add it to `tests/rewards/` as a failing case, fix the reward, and start again from the checkpoint before GRPO. More training on a fixed reward does not reliably undo a learned cheat.

### vLLM for faster rollouts

With enough memory, `use_vllm: true` generates much faster than transformers. Two warnings for TRL 1.20.0:

- In the default `colocate` mode, TRL starts vLLM from the model's name without the pinned revision. The weights are then overwritten from the trainer, but the config files come from whatever is on the repo's main branch that day.
- This kit has not been run with `use_vllm: true`. Do a 20-step run and compare its first-step rewards with a `use_vllm: false` run before relying on it.

## Checkpoints and resume

`--resume` continues from the last checkpoint and ends with the same weights as a run that was never interrupted. The tests check this for DPO, SimPO, and GRPO with and without the KL term, on the CPU. It refuses to resume if the config, data, packages or model revision changed.

DPO, and GRPO with `beta` above 0, compare against a reference. With LoRA that is a frozen copy of the adapter the stage started from, and a resumed run rebuilds it from `init_adapter`, so **keep the previous stage's `final/` folder until this stage is done.** In full fine-tuning it is the base model at the pinned revision.

## Sources

1. SimPO README, [github.com/princeton-nlp/SimPO](https://github.com/princeton-nlp/SimPO) — `beta`, the margin ratio.
2. Rafailov et al., "Direct Preference Optimization", [arXiv 2305.18290](https://arxiv.org/abs/2305.18290) — DPO `beta`.
3. Shao et al., "DeepSeekMath", [arXiv 2402.03300](https://arxiv.org/abs/2402.03300) — GRPO, group size, KL coefficient.
4. Yu et al., "DAPO", [arXiv 2503.14476](https://arxiv.org/abs/2503.14476) — group size, no KL term.
5. TRL 1.20.0 source — defaults, metric names, dropout, vLLM loading.
