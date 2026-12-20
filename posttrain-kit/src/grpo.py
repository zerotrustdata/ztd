# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Stage 3: GRPO against the reward functions in src/rewards/. Read docs/rl.md before trusting a run.

    python -m src.grpo --config configs/train/grpo.yaml [--set key=value] [--resume]
"""

from __future__ import annotations

import json
import math
from collections.abc import Callable, Sequence
from pathlib import Path
from typing import TYPE_CHECKING, Any

from src.common import Stage, log, reference_args, run_stage, trl_config
from src.config import ROOT, ConfigError, DataSettings
from src.data import DataError, check_dropped, load_grpo
from src.rewards import REWARDS, needs_raw_reply, row_fields

if TYPE_CHECKING:
    from datasets import Dataset
    from transformers import Trainer

    from src.render import Renderer


def grpo_dataset(path: Path, renderer: Renderer, settings: DataSettings, rewards: Sequence[str],
                 max_completion_length: int) -> Dataset:
    """Rendered prompts, and each row's reward fields as JSON so that Arrow cannot change their types."""
    from datasets import Dataset

    from src.render import RenderError

    kept, dropped = [], 0
    for row in load_grpo(path, rewards):
        thinking = settings.default_enable_thinking if row.enable_thinking is None else row.enable_thinking
        try:
            prompt = renderer.prompt_text(row.prompt, row.tools, renderer.spec.thinking_kwargs(thinking))
        except RenderError as err:
            raise DataError(f"{row.where}: {err}") from err
        if len(renderer.encode(prompt)) + max_completion_length > settings.max_length:
            dropped += 1
            continue
        kept.append({"prompt": prompt, "fields": json.dumps(row.fields)})
    check_dropped(path, f"prompts plus max_completion_length {max_completion_length}", len(kept), dropped,
                  settings.max_length, settings.max_dropped_fraction)
    log(f"{path.name}: {len(kept)} prompts ({dropped} dropped)")
    return Dataset.from_list(kept)


def reward_function(name: str, renderer: Renderer) -> Callable[..., list[float]]:
    """The TRL form of one reward: a batch of token IDs in, one score per reply out."""
    reward, names = REWARDS[name], row_fields(name)
    extract = renderer.raw_reply_text if needs_raw_reply(name) else renderer.reply_text

    def score(prompts: list[str], completion_ids: list[list[int]], fields: list[str], **_: Any) -> list[float]:
        scores = []
        for prompt, ids, row in zip(prompts, completion_ids, map(json.loads, fields), strict=True):
            scores.append(reward(extract(prompt, ids), **{key: row[key] for key in names}))
        return scores

    score.__name__ = name  # TRL names the logged metric after the function
    return score


def build(stage: Stage) -> Trainer:
    from trl import GRPOConfig, GRPOTrainer

    run, renderer = stage.run, stage.renderer

    class Trainer(GRPOTrainer):
        def _tokenize_prompts(self, prompts: list[str]) -> tuple[list[list[int]], None, dict[str, Any]]:
            # TRL would add special tokens to text the template has already finished.
            return [renderer.encode(prompt) for prompt in prompts], None, {}

    names = list(run.rewards)
    # GRPOConfig has no max_length. The kit applies data.max_length to prompt plus completion itself.
    args = trl_config(GRPOConfig, {**{k: v for k, v in stage.args.items() if k != "max_length"},
                                   "reward_weights": [float(run.rewards[name]) for name in names],
                                   **reference_args(stage)})
    if isinstance(args.beta, bool) or not math.isfinite(args.beta) or args.beta < 0:
        raise ConfigError(f"train.beta must be a non-negative number, got {args.beta!r}")
    if isinstance(args.temperature, bool) or not math.isfinite(args.temperature) or args.temperature <= 0:
        raise ConfigError(f"train.temperature must be a positive number, got {args.temperature!r}")
    if isinstance(args.max_completion_length, bool) or not isinstance(args.max_completion_length, int) or \
            args.max_completion_length < 1:
        raise ConfigError(f"train.max_completion_length must be at least 1, got {args.max_completion_length!r}")

    def load(path: str | None) -> Dataset | None:
        return grpo_dataset(ROOT / path, renderer, run.data, names, args.max_completion_length) if path else None

    # TRL stops generation on these, and only adds the template's end of turn itself for chat-format prompts.
    stage.model.generation_config.eos_token_id = sorted(renderer.stop_ids)
    return Trainer(model=stage.model, args=args, processing_class=renderer.tokenizer,
                   reward_funcs=[reward_function(name, renderer) for name in names],
                   train_dataset=load(run.data.train), eval_dataset=load(run.data.eval))


def main(argv: Sequence[str] | None = None) -> int:
    return run_stage("grpo", build, argv)


if __name__ == "__main__":
    raise SystemExit(main())
