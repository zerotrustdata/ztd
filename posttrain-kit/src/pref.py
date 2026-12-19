# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Stage 2: preference training on chosen/rejected pairs. The run config's `loss` picks the objective.

    python -m src.pref --config configs/train/pref.yaml [--set key=value] [--resume]

dpo     TRL's DPOTrainer. The reference is the model as this stage starts.
simpo   Length-normalised margin loss, no reference model. train.cpo_alpha adds that much likelihood loss on
        the chosen reply.
orpo    Likelihood loss on the chosen reply plus a log-odds term, no reference model.

simpo and orpo both run on TRL's CPOTrainer. TRL's own ORPOTrainer also trains on the prompt tokens, which
would break the rule that only replies carry loss.
"""

from __future__ import annotations

import math
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import TYPE_CHECKING, Any

from src.common import Stage, log, reference_args, run_stage, trl_config
from src.config import ROOT, ConfigError, DataSettings
from src.data import DataError, check_dropped, load_pref

if TYPE_CHECKING:
    import torch
    from datasets import Dataset
    from transformers import Trainer

    from src.render import Renderer


@dataclass(frozen=True)
class Pair:
    prompt_ids: list[int]
    chosen_ids: list[int]
    rejected_ids: list[int]
    weight: float


def load_pairs(path: Path, renderer: Renderer, settings: DataSettings, *, weighted: bool) -> list[Pair]:
    """Tokenized pairs. A pair that does not fit is dropped, because a cut reply changes which one is better."""
    from src.render import RenderError

    pairs, dropped = [], 0
    for row in load_pref(path):
        if row.weight != 1 and not weighted:
            raise DataError(f"{row.where}: loss dpo cannot weight pairs; use simpo or orpo, or remove weight")
        kwargs = renderer.spec.thinking_kwargs(row.enable_thinking)
        try:
            chosen, rejected = (renderer.reply(row.prompt, r, row.tools, kwargs) for r in (row.chosen, row.rejected))
        except RenderError as err:
            raise DataError(f"{row.where}: {err}") from err
        if len(chosen.prompt_ids) + max(len(chosen.reply_ids), len(rejected.reply_ids)) > settings.max_length:
            dropped += 1
            continue
        pairs.append(Pair(chosen.prompt_ids, chosen.reply_ids, rejected.reply_ids, row.weight))
    check_dropped(path, "pairs", len(pairs), dropped, settings.max_length, settings.max_dropped_fraction)
    mean_weight = sum(pair.weight for pair in pairs) / len(pairs)
    log(f"{path.name}: {len(pairs)} pairs ({dropped} dropped), mean weight {mean_weight:.3g}")
    return pairs


def build(stage: Stage) -> Trainer:
    return _build_dpo(stage) if stage.run.loss == "dpo" else _build_reference_free(stage)


def _datasets(stage: Stage, columns: Callable[[Pair], dict[str, Any]], *,
              weighted: bool) -> dict[str, Dataset | None]:
    from datasets import Dataset

    def load(path: str | None) -> Dataset | None:
        if not path:
            return None
        pairs = load_pairs(ROOT / path, stage.renderer, stage.run.data, weighted=weighted)
        return Dataset.from_list([columns(pair) for pair in pairs])

    return {"train_dataset": load(stage.run.data.train), "eval_dataset": load(stage.run.data.eval)}


def _noop_tokenize_row(feature: Mapping[str, Any], model: Any = None) -> dict[str, Any]:
    return {}  # the row already has every column, from the kit's renderer


def _check_positive(name: str, value: Any) -> None:
    if isinstance(value, bool) or not isinstance(value, (int, float)) or not math.isfinite(value) or value <= 0:
        raise ConfigError(f"train.{name} must be a positive number, got {value!r}")


def _check_non_negative(name: str, value: Any) -> None:
    if isinstance(value, bool) or not isinstance(value, (int, float)) or not math.isfinite(value) or value < 0:
        raise ConfigError(f"train.{name} must be a non-negative number, got {value!r}")


def _build_dpo(stage: Stage) -> Trainer:
    from trl import DPOConfig, DPOTrainer

    class Trainer(DPOTrainer):
        def _prepare_dataset(self, dataset: Dataset, *_: Any) -> Dataset:
            return dataset  # already tokenized by the kit's renderer

    def columns(pair: Pair) -> dict[str, Any]:
        return {"prompt_ids": pair.prompt_ids, "chosen_ids": pair.chosen_ids, "rejected_ids": pair.rejected_ids}

    args = trl_config(DPOConfig, {**stage.args, **reference_args(stage)})
    _check_positive("beta", args.beta)
    return Trainer(model=stage.model, args=args,
                   processing_class=stage.renderer.tokenizer, **_datasets(stage, columns, weighted=False))


def _build_reference_free(stage: Stage) -> Trainer:
    import torch
    from trl.experimental.cpo import CPOConfig, CPOTrainer

    orpo = stage.run.loss == "orpo"

    # Unsloth replaces the logits computation with a smaller one unless a subclass overrides
    # get_batch_logps, get_batch_loss_metrics or concatenated_forward. Leave those three alone.
    class Trainer(CPOTrainer):
        tokenize_row = staticmethod(_noop_tokenize_row)

        def compute_loss(self, model: Any, inputs: Mapping[str, Any], *args: Any, **kwargs: Any) -> Any:
            self._weights = inputs["weight"]
            return super().compute_loss(model, inputs, *args, **kwargs)

        def prediction_step(self, model: Any, inputs: Mapping[str, Any], *args: Any, **kwargs: Any) -> Any:
            self._weights = inputs["weight"]
            return super().prediction_step(model, inputs, *args, **kwargs)

        def cpo_loss(self, chosen: torch.Tensor, rejected: torch.Tensor) -> tuple[torch.Tensor, ...]:
            losses, *rewards = super().cpo_loss(chosen, rejected)
            if orpo:
                losses = orpo_loss(chosen, rejected, self.beta)
            return losses * torch.as_tensor(self._weights, device=losses.device, dtype=losses.dtype), *rewards

    def columns(pair: Pair) -> dict[str, Any]:
        row: dict[str, Any] = {"weight": pair.weight, "prompt_input_ids": pair.prompt_ids,
                               "prompt_attention_mask": [1] * len(pair.prompt_ids)}
        for side, reply in (("chosen", pair.chosen_ids), ("rejected", pair.rejected_ids)):
            row[f"{side}_input_ids"] = pair.prompt_ids + reply
            row[f"{side}_attention_mask"] = [1] * len(row[f"{side}_input_ids"])
            row[f"{side}_labels"] = [-100] * len(pair.prompt_ids) + reply
        return row

    # loss_type simpo makes CPOTrainer average log-probabilities over the reply, which ORPO needs as well.
    fixed: dict[str, Any] = {"loss_type": "simpo", "remove_unused_columns": False}
    if orpo:
        fixed["cpo_alpha"] = 1.0
    args = trl_config(CPOConfig, {"cpo_alpha": 0.0, **stage.args, **fixed})
    _check_positive("beta", args.beta)
    if not orpo:
        _check_non_negative("simpo_gamma", args.simpo_gamma)
        _check_non_negative("cpo_alpha", args.cpo_alpha)
    return Trainer(model=stage.model, args=args,
                   processing_class=stage.renderer.tokenizer, **_datasets(stage, columns, weighted=True))


def orpo_loss(chosen: torch.Tensor, rejected: torch.Tensor, beta: float) -> torch.Tensor:
    """ORPO's preference term per pair, from mean reply log-probabilities: -beta * log(sigmoid(log odds ratio))."""
    from torch.nn.functional import logsigmoid
    from trl.experimental.orpo.orpo_trainer import log1mexp

    chosen, rejected = chosen.float(), rejected.float()
    return -beta * logsigmoid((chosen - rejected) - (log1mexp(chosen) - log1mexp(rejected)))


def main(argv: Sequence[str] | None = None) -> int:
    return run_stage("pref", build, argv)


if __name__ == "__main__":
    raise SystemExit(main())
