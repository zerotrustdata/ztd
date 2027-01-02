# Plan

A post-training kit you own outright: SFT, then a preference stage, then GRPO, then an eval gate. Everything runs from local code, local data and pinned open-weight models. No hosted LLM is called at any point, and no closed-model output is used as training data or as a target. See [docs/architecture.md](docs/architecture.md) for module ownership and defaults, and the [Post-Training Guide](../docs/guides/post-training.md) for the end-to-end ztd workflow.

Primary local targets include Gemma 4 E4B/E2B (plus pinned open-weight bases such as `functiongemma-270m` and `k2-horizon-4b`) with LoRA on one RTX 4070 Ti SUPER (16 GB). Changing the base model means adding one entry to `configs/models.yaml`.

## Layout

```text
pyproject.toml, uv.lock   pinned stack; extras: cpu | render | gpu | verl
Makefile                  setup, test, golden, smoke, sweep, gate
configs/
  models.yaml             the adapter data: repo, revision, stop tokens, template facts, serve flags
  optim/*.yaml            one file per optimizer; a run picks one by name
  pipelines/*.yaml        declarative ztd-training-pipeline-v1 manifests for `ztd eval jobs pipelines`
  templates/*.jinja       System One Jinja templates matching GGUF `tokenizer.chat_template.systemone`
  train/*.yaml            one file per run (sft, pref, grpo, decider/controller, smoke-*, ztd-*)
  sweep.yaml              the grid scripts/sweep.py runs
  gate.yaml               suites, tracked metrics, allowed regressions
src/
  adapter.py              loads a models.yaml entry, its tokenizer and its model
  render.py               the only code that turns conversations into token IDs and loss masks
  data.py                 JSONL in, validated rows out
  config.py               YAML in, checked run config out; --set overrides
  optim.py                configs/optim/*.yaml to an optimizer
  serve.py                starts and stops vLLM; a small HTTP client
  common.py               what the stages share: seeds, resume, trainer arguments, final save
  metrics.py              metrics.jsonl; stops a run whose loss is not a number
  sft.py pref.py grpo.py  one stage each, thin wrappers over TRL
  decider.py              single-position `logits_to_keep=1` System One decision-head trainer (with KD & `exclude_tasks`)
  rewards/                pure deterministic rewards (`answers.py`, `ztd_security.py`) plus persistent Go Policy Oracle client (`ztd_policy_oracle.py`)
eval/                     suites, metrics, contamination check, gate
scripts/                  show_mask.py, sweep.py, toy_data.py, export_ztd_grpo.py, build_decider_dataset.py,
                          mine_escalation_traces.py, build_primary_v3_grpo.py, build_functiongemma_v2_sft.py,
                          build_functiongemma_v3_sft.py, build_functiongemma_v3_grpo.py, synthesize_policy_drills.py,
                          fit_gguf_temperature.py, score_decider_teacher.py, audit_arbiter_gguf.py,
                          export_arbiter_gguf.sh, analyze_cascade_and_jury.py, compare_decision_models.py,
                          publish_hf_champions.py (plus domain/corpus builders: build_devops_replay.py,
                          build_pure_security_grpo.py, collect_devops_sft.py, generate_triage_corpus.py,
                          generate_tribunal_corpus.py)
tests/                    tokenization/ (milestone 1), training/ (milestones 2 and 3), rewards/ (milestone 3),
                          eval/ (milestone 4), and top-level unit suites `tests/test_*.py` (including
                          `test_compare_decision_models.py`, `test_decider.py`, `test_synthesize_policy_drills.py`,
                          `test_audit_arbiter_gguf.py`, `test_analyze_cascade_and_jury.py`,
                          `test_build_functiongemma_v3_sft.py`, `test_mine_escalation_traces.py`,
                          `test_pipeline_flag_contracts.py`, `test_publish_hf_champions.py`,
                          `test_score_decider_teacher.py`)
docs/                     architecture, tokenizer, optimizer, rl, failure modes, swap runbook
```

## Milestones and what each one has to prove

| # | Deliverable | Proven by |
| --- | --- | --- |
| 1 | Tokenizer and template suite | For every model in `models.yaml`: the prompt in front of each trained turn equals the token IDs vLLM's own chat endpoint produces; masks cover assistant tokens plus end-of-turn and nothing else; special tokens round-trip; no doubled BOS or EOS; truncation drops whole turns; padding never enters the loss; golden files catch any change in token IDs |
| 2 | Optimizer playbook and sweep | Each optimizer config builds and steps; the sweep is reproducible with a fixed seed and writes a markdown report |
| 3 | SFT, preference, GRPO | `make smoke` runs about 20 steps per stage on 50 examples; resume reproduces an uninterrupted run; reward functions are unit-tested |
| 4 | Eval gate | `make gate` exits non-zero on a regression beyond its threshold or on train/eval overlap; every training run ends by calling it |
| 5 | Docs | Every command in the docs has been run, or is listed as not run |

## Decisions already made

- **Masks come from a prefix diff, not from edited templates.** Render the history with the generation prompt, render it again with the assistant turn added, and train on the difference. This uses each model's shipped template unchanged, so training and serving see the same text.
- **One example per exact serving prompt.** Some templates rewrite history (Qwen3 and Gemma 4 drop earlier reasoning). When the next prompt is not a continuation of the current example, a new example starts, so no turn is ever trained behind a prompt the server would not send.
- **Fail loudly.** A template that drops content, reasoning or a tool call raises an error instead of training on what is left.
- **Plain YAML and TRL trainers.** No Hydra, no trainer subclasses unless a stage needs one.
- **Versions are limited by Unsloth and verl.** Their caps hold transformers at 5.18.0 and vLLM at 0.33.0. [docs/architecture.md](docs/architecture.md) records the conflicts.

## Where things run

The development box has no GPU. Tokenizer tests, unit tests, the CPU smoke run and the parity check against `vllm launch render` run there. Unsloth, bitsandbytes optimizers, vLLM generation, VRAM figures and the real Gemma 4 E4B run need the 4070 Ti SUPER under Linux or WSL2; each milestone lists what still has to be run there.
