# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Optimizers: one file per choice in configs/optim/, picked by name in the run config."""

from __future__ import annotations

from dataclasses import dataclass
from typing import TYPE_CHECKING, Any

from src.config import ROOT, ConfigError, load_yaml

if TYPE_CHECKING:
    from transformers import Trainer

OPTIM_DIR = ROOT / "configs" / "optim"
ADAMW = {"adamw_torch", "adamw_torch_fused", "adamw_8bit", "paged_adamw_32bit", "paged_adamw_8bit"}
ADAMW_KEYS = {"weight_decay", "betas", "eps"}
MUON_KEYS = {"weight_decay", "momentum", "nesterov", "ns_steps", "adjust_lr_fn"}


@dataclass(frozen=True)
class OptimConfig:
    name: str
    optimizer: str
    options: dict[str, Any]

    def trainer_args(self) -> dict[str, Any]:
        """Arguments for the TRL config class. Muon is attached afterwards, by attach()."""
        if self.optimizer == "muon":
            return {"weight_decay": self.options["weight_decay"]}
        beta1, beta2 = self.options["betas"]
        return {"optim": self.optimizer, "weight_decay": self.options["weight_decay"],
                "adam_beta1": beta1, "adam_beta2": beta2, "adam_epsilon": self.options["eps"]}


def load_optim(name: str) -> OptimConfig:
    path = OPTIM_DIR / f"{name}.yaml"
    if not path.is_file():
        known = ", ".join(sorted(p.stem for p in OPTIM_DIR.glob("*.yaml")))
        raise ConfigError(f"optim: no optimizer {name!r}; known: {known}")
    options = load_yaml(path)
    optimizer = options.pop("optimizer", None)
    if optimizer == "muon":
        expected = MUON_KEYS
    elif optimizer in ADAMW:
        expected = ADAMW_KEYS
    else:
        raise ConfigError(f"{path.name}: optimizer must be muon or one of {', '.join(sorted(ADAMW))}")
    if options.keys() != expected:
        raise ConfigError(f"{path.name}: expected exactly the keys {', '.join(sorted(expected))}")
    return OptimConfig(name, optimizer, options)


def attach(trainer: Trainer, config: OptimConfig) -> None:
    """Give the trainer an optimizer that transformers has no name for. Call before train()."""
    if config.optimizer != "muon":
        return
    import torch
    wrong = [name for name, p in trainer.model.named_parameters()
             if p.requires_grad and (p.ndim != 2 or "lora_" not in name)]
    if wrong:
        raise ConfigError(
            f"optim muon is for LoRA matrices only, but {len(wrong)} other parameters are trainable "
            f"(first: {wrong[0]}). Use adamw; docs/optimizer.md explains why.")
    options = {key: value for key, value in config.options.items() if key != "weight_decay"}
    # The trainer builds its parameter groups itself and takes weight decay from its own arguments.
    trainer.optimizer_cls_and_kwargs = (torch.optim.Muon, {"lr": trainer.args.learning_rate, **options})
