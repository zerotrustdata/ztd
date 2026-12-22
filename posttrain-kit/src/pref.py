# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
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


def _chunked_lm_head_parts(model: Any) -> tuple[Any, Any, float | None] | None:
    """Return (backbone, lm_head, logit_softcap) if model is a standard CausalLM supporting chunked head."""
    base = model.get_base_model() if hasattr(model, "get_base_model") else model
    backbone = getattr(base, "model", None)
    lm_head = getattr(base, "lm_head", None)
    if backbone is None or lm_head is None:
        return None
    cfg = getattr(base, "config", None)
    text_cfg = cfg.get_text_config() if cfg is not None and hasattr(cfg, "get_text_config") else cfg
    softcap = getattr(text_cfg, "final_logit_softcapping", None)
    return backbone, lm_head, softcap


def _make_reference_free_trainer(loss_kind: str, thought_weight: float, *,
                                 use_unsloth: bool) -> type[Trainer]:
    """Build a CPOTrainer subclass closing over scalars only (keeps datasets/models out of dill closures)."""
    import torch
    from trl.experimental.cpo import CPOTrainer

    orpo = loss_kind == "orpo"
    smpo = loss_kind == "smpo"

    # Unsloth replaces the logits computation with a smaller one unless a subclass overrides
    # get_batch_logps, get_batch_loss_metrics or concatenated_forward. Leave those three alone
    # whenever use_unsloth and thought_weight == 1.0.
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

    class SplitForwardMixin:
        """HF-backend memory saver: score chosen and rejected separately and slice lm_head to reply tokens."""

        def _score_side(self, model: Any, input_ids: torch.Tensor, attention_mask: torch.Tensor,
                        labels: torch.Tensor, action_starts: Sequence[int], *,
                        compute_nll: bool) -> tuple[torch.Tensor, torch.Tensor, torch.Tensor | None, torch.Tensor | None]:
            from torch.utils.checkpoint import checkpoint
            from trl.trainer.utils import selective_log_softmax

            parts = None if self.aux_loss_enabled else _chunked_lm_head_parts(model)
            valid = (labels != -100).nonzero(as_tuple=False)
            start = max(0, int(valid[:, 1].min().item()) - 1) if valid.numel() > 0 else 0
            tail_labels = labels[:, start:] if start > 0 else labels
            shift_labels = tail_labels[:, 1:].clone()
            loss_mask = shift_labels != -100
            shift_labels[~loss_mask] = 0

            if parts is not None:
                backbone, lm_head, softcap = parts
                backbone_out = backbone(
                    input_ids=input_ids, attention_mask=attention_mask, use_cache=False, return_dict=True)
                # Hidden states at positions [start .. L-2] predict shift_labels at [start+1 .. L-1].
                h_reply = backbone_out.last_hidden_state[:, start:-1, :]
                shift_labels = shift_labels.to(h_reply.device)
                loss_mask = loss_mask.to(h_reply.device)

                def _chunk_logp(h_chunk: torch.Tensor, lbl_chunk: torch.Tensor) -> torch.Tensor:
                    z = lm_head(h_chunk)
                    if softcap is not None:
                        z = torch.tanh(z / softcap) * softcap
                    return selective_log_softmax(z, lbl_chunk)

                chunk_size = 128
                seq_len = h_reply.shape[1]
                chunks = []
                logit_sum = torch.tensor(0.0, device=h_reply.device)
                for i in range(0, seq_len, chunk_size):
                    hc = h_reply[:, i:i + chunk_size, :]
                    lc = shift_labels[:, i:i + chunk_size]
                    if torch.is_grad_enabled() and hc.requires_grad:
                        chunks.append(checkpoint(_chunk_logp, hc, lc, use_reentrant=False))
                    else:
                        chunks.append(_chunk_logp(hc, lc))
                per_token_logps = torch.cat(chunks, dim=1) if len(chunks) > 1 else chunks[0]
                logits_mean = logit_sum
                aux = None
            else:
                kwargs: dict[str, Any] = {"use_cache": False}
                if self.aux_loss_enabled:
                    kwargs["output_router_logits"] = True
                outputs = model(input_ids, attention_mask=attention_mask, **kwargs)
                logits = outputs.logits[:, start:, :] if start > 0 else outputs.logits
                logits_mean = logits.detach().mean()
                shift_logits = logits[:, :-1, :]
                shift_labels = shift_labels.to(shift_logits.device)
                loss_mask = loss_mask.to(shift_logits.device)
                per_token_logps = selective_log_softmax(shift_logits, shift_labels)
                aux = outputs.aux_loss if self.aux_loss_enabled else None

            nll = None
            if compute_nll:
                nll = -(per_token_logps * loss_mask).sum() / loss_mask.sum().clamp_min(1)
            if thought_weight < 1.0 and self.loss_type in ("ipo", "simpo"):
                weights = loss_mask.to(dtype=torch.float32)
                for index, action_start in enumerate(action_starts):
                    positions = loss_mask[index].nonzero(as_tuple=False).squeeze(-1)
                    if 0 < action_start < positions.numel():
                        weights[index, positions[:action_start]] = thought_weight
                logps = (per_token_logps.float() * weights).sum(-1) / weights.sum(-1)
            elif self.loss_type in ("ipo", "simpo"):
                logps = (per_token_logps * loss_mask).sum(-1) / loss_mask.sum(-1)
            else:
                logps = (per_token_logps * loss_mask).sum(-1)
            return logps, logits_mean, nll, aux

        def concatenated_forward(self, model: Any, batch: dict[str, Any]) -> tuple[Any, ...]:
            if self.is_encoder_decoder:
                return super().concatenated_forward(model, batch)
            device = self.accelerator.device
            len_chosen = batch["chosen_labels"].shape[0]
            c_starts = self._action_starts[:len_chosen]
            r_starts = self._action_starts[len_chosen:]
            c_logps, c_logits, nll, c_aux = self._score_side(
                model, batch["chosen_input_ids"].to(device), batch["chosen_attention_mask"].to(device),
                batch["chosen_labels"].to(device), c_starts, compute_nll=self.cpo_alpha != 0)
            r_logps, r_logits, _, r_aux = self._score_side(
                model, batch["rejected_input_ids"].to(device), batch["rejected_attention_mask"].to(device),
                batch["rejected_labels"].to(device), r_starts, compute_nll=False)
            nll_loss = torch.tensor(0.0, device=device) if nll is None else nll
            if self.aux_loss_enabled:
                return (c_logps, r_logps, c_logits, r_logits, nll_loss, (c_aux + r_aux) * 0.5)
            return (c_logps, r_logps, c_logits, r_logits, nll_loss)

        def training_step(self, model: Any, inputs: dict[str, Any],
                          num_items_in_batch: Any = None) -> torch.Tensor:
            """Two-pass exact split backward: frees chosen activations before running rejected backward."""
            if self.is_encoder_decoder or self.aux_loss_enabled or self.args.n_gpu > 1:
                return super().training_step(model, inputs, num_items_in_batch)
            model.train()
            if hasattr(self.optimizer, "train") and callable(self.optimizer.train):
                self.optimizer.train()
            inputs = self._prepare_inputs(inputs)
            self._weights = inputs["weight"]
            self._action_starts = [*inputs["thought_len_chosen"], *inputs["thought_len_rejected"]]
            device = self.accelerator.device
            len_chosen = inputs["chosen_labels"].shape[0]
            c_starts = self._action_starts[:len_chosen]
            r_starts = self._action_starts[len_chosen:]
            scale = 1.0 / self.current_gradient_accumulation_steps

            c_ids = inputs["chosen_input_ids"].to(device)
            c_mask = inputs["chosen_attention_mask"].to(device)
            c_lbl = inputs["chosen_labels"].to(device)
            r_ids = inputs["rejected_input_ids"].to(device)
            r_mask = inputs["rejected_attention_mask"].to(device)
            r_lbl = inputs["rejected_labels"].to(device)

            with torch.no_grad(), self.compute_loss_context_manager():
                r_val, r_logits, _, _ = self._score_side(model, r_ids, r_mask, r_lbl, r_starts, compute_nll=False)

            with self.compute_loss_context_manager():
                c_logps, c_logits, nll, _ = self._score_side(
                    model, c_ids, c_mask, c_lbl, c_starts, compute_nll=self.cpo_alpha != 0)
                losses_c, chosen_rewards, rejected_rewards = self.cpo_loss(c_logps, r_val)
                nll_loss = torch.tensor(0.0, device=device) if nll is None else nll
                loss_c = losses_c.mean() + self.cpo_alpha * nll_loss
                loss_report = loss_c.detach()
                c_val = c_logps.detach()
                c_rew = chosen_rewards.detach()
                r_rew = rejected_rewards.detach()
                nll_val = nll_loss.detach()
                need_rejected_grad = (not smpo) or bool((losses_c.detach() > 0).any().item())
            self.accelerator.backward(loss_c * scale)
            del c_logps, nll, nll_loss, losses_c, loss_c, chosen_rewards, rejected_rewards

            if need_rejected_grad:
                with self.compute_loss_context_manager():
                    r_logps, _, _, _ = self._score_side(model, r_ids, r_mask, r_lbl, r_starts, compute_nll=False)
                    losses_r, _, _ = self.cpo_loss(c_val, r_logps)
                    loss_r = losses_r.mean()
                self.accelerator.backward(loss_r * scale)
                del r_logps, losses_r, loss_r

            reward_acc = (c_rew > r_rew).float()
            self.store_metrics({
                "rewards/chosen": self.accelerator.gather_for_metrics(c_rew).mean().item(),
                "rewards/rejected": self.accelerator.gather_for_metrics(r_rew).mean().item(),
                "rewards/accuracies": self.accelerator.gather_for_metrics(reward_acc).mean().item(),
                "rewards/margins": self.accelerator.gather_for_metrics(c_rew - r_rew).mean().item(),
                "logps/rejected": self.accelerator.gather_for_metrics(r_val).mean().item(),
                "logps/chosen": self.accelerator.gather_for_metrics(c_val).mean().item(),
                "logits/rejected": self.accelerator.gather_for_metrics(r_logits).mean().item(),
                "logits/chosen": self.accelerator.gather_for_metrics(c_logits).mean().item(),
                "nll_loss": self.accelerator.gather_for_metrics(nll_val).mean().item(),
            }, train_eval="train")
            return loss_report * scale

    if not use_unsloth:
        class HFSplitTrainer(SplitForwardMixin, BaseTrainer):
            pass

        return HFSplitTrainer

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
    trainer_cls = _make_reference_free_trainer(
        stage.run.loss or "simpo", thought_weight, use_unsloth=stage.run.backend == "unsloth")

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
