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
smpo    Squared smooth lower bound over length-normalised log-probabilities:
        w * relu(-beta * (chosen - rejected - target_margin * w))^2 + cpo_alpha * nll_chosen.
        Uses train.simpo_gamma for target_margin and train.cpo_alpha for the SFT regularizer.
orpo    Likelihood loss on the chosen reply plus a log-odds term, no reference model.

simpo, smpo and orpo run on TRL's CPOTrainer. TRL's own ORPOTrainer also trains on the prompt tokens, which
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
    chosen_action_start: int = 0
    rejected_action_start: int = 0


def load_pairs(path: Path, renderer: Renderer, settings: DataSettings, *, weighted: bool) -> list[Pair]:
    """Tokenized pairs. A pair that does not fit is dropped, because a cut reply changes which one is better."""
    from src.render import RenderError

    pairs, dropped = [], 0
    for row in load_pref(path):
        weight = 1.0 if settings.ignore_pair_weights else row.weight
        if weight != 1 and not weighted:
            raise DataError(f"{row.where}: loss dpo cannot weight pairs; use simpo, smpo or orpo, "
                            "set data.ignore_pair_weights: true, or remove weight")
        thinking = settings.default_enable_thinking if row.enable_thinking is None else row.enable_thinking
        kwargs = renderer.spec.thinking_kwargs(thinking)
        try:
            chosen, rejected = (renderer.reply(row.prompt, r, row.tools, kwargs) for r in (row.chosen, row.rejected))
        except RenderError as err:
            raise DataError(f"{row.where}: {err}") from err
        if len(chosen.prompt_ids) + max(len(chosen.reply_ids), len(rejected.reply_ids)) > settings.max_length:
            dropped += 1
            continue
        pairs.append(Pair(chosen.prompt_ids, chosen.reply_ids, rejected.reply_ids, weight,
                          renderer.action_start(chosen.reply_ids), renderer.action_start(rejected.reply_ids)))
    check_dropped(path, "pairs", len(pairs), dropped, settings.max_length, settings.max_dropped_fraction)
    mean_weight = sum(pair.weight for pair in pairs) / len(pairs)
    note = " (pair weights ignored)" if settings.ignore_pair_weights else ""
    log(f"{path.name}: {len(pairs)} pairs ({dropped} dropped), mean weight {mean_weight:.3g}{note}")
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


class _SkipPrepare:
    """Bypass CPOTrainer.__init__'s redundant .map/.filter passes on already-tokenized datasets."""

    def __init__(self, dataset: Dataset) -> None:
        self.dataset = dataset

    def map(self, *_: Any, **__: Any) -> _SkipPrepare:
        return self

    def filter(self, *_: Any, **__: Any) -> _SkipPrepare:
        return self

    def __len__(self) -> int:
        return len(self.dataset)

    def __getitem__(self, item: Any) -> Any:
        return self.dataset[item]


def _make_reference_free_trainer(loss_kind: str, thought_weight: float) -> type[Trainer]:
    """Build a CPOTrainer subclass closing over scalars only (keeps datasets/models out of dill closures)."""
    import torch
    from trl.experimental.cpo import CPOTrainer

    orpo = loss_kind == "orpo"
    smpo = loss_kind == "smpo"

    # Unsloth replaces the logits computation with a smaller one unless a subclass overrides
    # get_batch_logps, get_batch_loss_metrics or concatenated_forward. Leave those three alone
    # whenever thought_weight == 1.0 (the default).
    class BaseTrainer(CPOTrainer):
        tokenize_row = staticmethod(_noop_tokenize_row)

        def compute_loss(self, model: Any, inputs: Mapping[str, Any], *args: Any, **kwargs: Any) -> Any:
            self._weights = inputs["weight"]
            self._action_starts = [*inputs["thought_len_chosen"], *inputs["thought_len_rejected"]]
            return super().compute_loss(model, inputs, *args, **kwargs)

        def prediction_step(self, model: Any, inputs: Mapping[str, Any], *args: Any, **kwargs: Any) -> Any:
            self._weights = inputs["weight"]
            self._action_starts = [*inputs["thought_len_chosen"], *inputs["thought_len_rejected"]]
            return super().prediction_step(model, inputs, *args, **kwargs)

        def cpo_loss(self, chosen: torch.Tensor, rejected: torch.Tensor) -> tuple[torch.Tensor, ...]:
            losses, *rewards = super().cpo_loss(chosen, rejected)
            weights = torch.as_tensor(self._weights, device=losses.device, dtype=losses.dtype)
            if smpo:
                return smpo_loss(chosen, rejected, self.beta, self.simpo_gamma, weights), *rewards
            if orpo:
                losses = orpo_loss(chosen, rejected, self.beta)
            return losses * weights, *rewards

    if thought_weight >= 1.0:
        return BaseTrainer

    class ThoughtWeightedTrainer(BaseTrainer):
        def get_batch_logps(self, logits: torch.Tensor, labels: torch.Tensor, average_log_prob: bool = False,
                            is_encoder_decoder: bool = False) -> torch.Tensor:
            if not average_log_prob or is_encoder_decoder:
                return super().get_batch_logps(logits, labels, average_log_prob, is_encoder_decoder)
            return weighted_batch_logps(logits, labels, self._action_starts, thought_weight)

    return ThoughtWeightedTrainer


def _build_reference_free(stage: Stage) -> Trainer:
    from trl.experimental.cpo import CPOConfig

    orpo = stage.run.loss == "orpo"
    thought_weight = stage.run.thought_weight
    trainer_cls = _make_reference_free_trainer(stage.run.loss or "simpo", thought_weight)

    def columns(pair: Pair) -> dict[str, Any]:
        row: dict[str, Any] = {
            "weight": pair.weight,
            "thought_len_chosen": pair.chosen_action_start,
            "thought_len_rejected": pair.rejected_action_start,
            "prompt_input_ids": pair.prompt_ids,
            "prompt_attention_mask": [1] * len(pair.prompt_ids),
        }
        for side, reply in (("chosen", pair.chosen_ids), ("rejected", pair.rejected_ids)):
            row[f"{side}_input_ids"] = pair.prompt_ids + reply
            row[f"{side}_attention_mask"] = [1] * len(row[f"{side}_input_ids"])
            row[f"{side}_labels"] = [-100] * len(pair.prompt_ids) + reply
        return row

    # loss_type simpo makes CPOTrainer average log-probabilities over the reply, which smpo and orpo need as well.
    fixed: dict[str, Any] = {"loss_type": "simpo", "remove_unused_columns": False}
    if orpo:
        fixed["cpo_alpha"] = 1.0
    args = trl_config(CPOConfig, {"cpo_alpha": 0.0, **stage.args, **fixed})
    _check_positive("beta", args.beta)
    if not orpo:
        _check_non_negative("simpo_gamma", args.simpo_gamma)
        _check_non_negative("cpo_alpha", args.cpo_alpha)
    datasets = _datasets(stage, columns, weighted=True)
    if thought_weight < 1.0 and datasets["train_dataset"] is not None:
        train_ds = datasets["train_dataset"]
        split_c = sum(1 for r in train_ds
                      if 0 < r["thought_len_chosen"] < sum(x != -100 for x in r["chosen_labels"]))
        split_r = sum(1 for r in train_ds
                      if 0 < r["thought_len_rejected"] < sum(x != -100 for x in r["rejected_labels"]))
        log(f"thought_weight={thought_weight:g}: split found on {split_c} chosen and {split_r} rejected replies")
    wrapped = {k: (_SkipPrepare(v) if v is not None else None) for k, v in datasets.items()}
    trainer = trainer_cls(model=stage.model, args=args, processing_class=stage.renderer.tokenizer, **wrapped)
    trainer.train_dataset = datasets["train_dataset"]
    trainer.eval_dataset = datasets["eval_dataset"]
    return trainer


def weighted_batch_logps(logits: torch.Tensor, labels: torch.Tensor, action_starts: Sequence[int],
                         thought_weight: float) -> torch.Tensor:
    """Length-normalised reply log-probabilities weighting reasoning tokens by thought_weight.

    Matches scripts/lora.py::preference_logp: tokens before action_start carry thought_weight, the
    remaining action tokens carry 1.0, and replies without both parts are scored uniformly.
    """
    import torch
    from trl.trainer.utils import selective_log_softmax

    if logits.shape[:-1] != labels.shape:
        raise ValueError("Logits (batch and sequence length dim) and labels must have the same shape.")
    labels = labels[:, 1:].clone()
    logits = logits[:, :-1, :]
    loss_mask = labels != -100
    labels[labels == -100] = 0
    per_token_logps = selective_log_softmax(logits, labels).float()
    weights = loss_mask.to(dtype=torch.float32)
    for index, action_start in enumerate(action_starts):
        positions = loss_mask[index].nonzero(as_tuple=False).squeeze(-1)
        if 0 < action_start < positions.numel():
            weights[index, positions[:action_start]] = thought_weight
    return (per_token_logps * weights).sum(-1) / weights.sum(-1)


def smpo_loss(chosen: torch.Tensor, rejected: torch.Tensor, beta: float, target_margin: float,
              weights: torch.Tensor) -> torch.Tensor:
    """SMPO smooth_lower_bound per pair: w * relu(-beta * (chosen - rejected - target_margin * w))^2."""
    import torch

    chosen, rejected = chosen.float(), rejected.float()
    pair_weights = weights.to(device=chosen.device, dtype=torch.float32)
    scaled = beta * (chosen - rejected - target_margin * pair_weights)
    return pair_weights * torch.relu(-scaled).pow(2)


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
