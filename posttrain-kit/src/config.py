# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Config files: strict YAML loading and the run config every stage shares.

Relative paths in a config are relative to the kit's root, not to the shell's directory.
"""

from __future__ import annotations

import math
import re
from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field, fields
from pathlib import Path
from typing import Any

import yaml

from src.rewards import REWARDS

ROOT = Path(__file__).resolve().parent.parent
STAGES = ("sft", "pref", "grpo")
BACKENDS = ("hf", "unsloth")
REPORTERS = ("none", "wandb")

# Preference losses, and the TRL arguments each one fixes.
LOSSES = {
    "dpo": (),
    "simpo": ("loss_type",),
    "smpo": ("loss_type", "alpha", "label_smoothing"),
    "orpo": ("loss_type", "cpo_alpha", "simpo_gamma", "alpha", "label_smoothing"),
}

# Trainer arguments the kit sets itself, and the run-config key that controls each.
OWNED = {
    "output_dir": "output_dir", "seed": "seed", "data_seed": "seed", "report_to": "report_to",
    "max_length": "data.max_length", "bf16": "the hardware", "fp16": "the hardware",
    "logging_nan_inf_filter": "the kit's NaN guard", "remove_unused_columns": "the stage trainer",
    "model_init_kwargs": "models.yaml", "push_to_hub": "local-only policy (uploads forbidden)",
    "log_completions_hub_repo": "local-only policy (uploads forbidden)",
    "optim": "optim", "optim_args": "optim", "weight_decay": "optim",
    "adam_beta1": "optim", "adam_beta2": "optim", "adam_epsilon": "optim", "reward_weights": "rewards",
}


class ConfigError(ValueError):
    """A config file is wrong. The message names the file and the key."""


class _Loader(yaml.SafeLoader):
    """SafeLoader that reads 1e-4 as a number (YAML 1.1 makes it a string) and rejects repeated keys."""

    def construct_mapping(self, node: yaml.MappingNode, deep: bool = False) -> dict[Any, Any]:
        keys = [self.construct_object(key, deep=True) for key, _ in node.value]
        repeated = {key for key in keys if keys.count(key) > 1}
        if repeated:
            raise ConfigError(f"{node.start_mark.name}: repeated key {sorted(repeated)}")
        return super().construct_mapping(node, deep)


_Loader.add_implicit_resolver(
    "tag:yaml.org,2002:float", re.compile(r"^[-+]?(\d+(\.\d*)?|\.\d+)[eE][-+]?\d+$"), list("-+.0123456789"))


def parse_yaml(text: str) -> Any:
    return yaml.load(text, Loader=_Loader)  # noqa: S506 - a SafeLoader subclass


def load_yaml(path: Path) -> dict[str, Any]:
    with path.open(encoding="utf-8") as handle:
        value = yaml.load(handle, Loader=_Loader)  # noqa: S506 - a SafeLoader subclass
    if not isinstance(value, dict):
        raise ConfigError(f"{path}: expected a mapping at the top level")
    return value


def build(cls: type, raw: Any, where: str) -> Any:
    """Make a config dataclass from a mapping. Unknown and missing keys are errors."""
    if not isinstance(raw, Mapping):
        raise ConfigError(f"{where}: expected a mapping")
    known = {f.name for f in fields(cls)}
    unknown = raw.keys() - known
    if unknown:
        raise ConfigError(f"{where}: unknown key {sorted(unknown)}; known: {', '.join(sorted(known))}")
    try:
        return cls(**raw)
    except TypeError as err:
        raise ConfigError(f"{where}: {err}") from err


def _number(where: str, value: Any, low: float, high: float = math.inf, *, integer: bool = False) -> None:
    kinds = int if integer else (int, float)
    if isinstance(value, bool) or not isinstance(value, kinds) or not math.isfinite(value) or not low <= value <= high:
        kind = "a whole number" if integer else "a number"
        raise ConfigError(f"{where}: must be {kind} from {low} to {high}, got {value!r}")


def _one_of(where: str, value: Any, allowed: Sequence[str]) -> None:
    if value not in allowed:
        raise ConfigError(f"{where}: must be one of {', '.join(allowed)}, got {value!r}")


@dataclass(frozen=True)
class LoraSettings:
    r: int = 16
    alpha: int = 32
    dropout: float = 0.0
    targets: str | None = None  # None or "all": model default; "mlp": text MLP layers only; or a regex


@dataclass(frozen=True)
class DataSettings:
    train: str
    eval: str | None = None
    max_length: int = 2048
    # Rows that cannot fit even one turn in max_length are dropped. More than this share is an error.
    max_dropped_fraction: float = 0.02
    # Applied when a row omits enable_thinking; a row's own boolean marker still takes precedence.
    default_enable_thinking: bool | None = None
    # Preference stage only: override every pair's weight to 1.0 instead of scaling by row weight.
    ignore_pair_weights: bool = False


@dataclass(frozen=True)
class RunConfig:
    stage: str
    model: str
    output_dir: str
    data: DataSettings
    model_path: str | None = None  # optional local HF directory (e.g. merged ztd-e4b-v11); keeps model's spec
    lora: LoraSettings | None = field(default_factory=LoraSettings)  # null: full fine-tuning
    init_adapter: str | None = None  # continue training this adapter, e.g. the SFT stage's
    loss: str | None = None  # pref stage only: a key of LOSSES
    thought_weight: float = 1.0  # pref stage only: relative weight on reasoning tokens in [0, 1]
    rewards: dict[str, float] | None = None  # grpo stage only: reward function name -> weight
    optim: str = "adamw"  # a file name in configs/optim/
    seed: int = 42
    backend: str = "hf"
    load_in_4bit: bool = False
    cuda_mem_fraction: float | None = None  # optional per-process CUDA memory cap in (0, 1)
    gate: str | None = None  # optional eval gate config path run after save_final
    report_to: str = "none"
    train: dict[str, Any] = field(default_factory=dict)  # passed to the TRL config class as is

    @property
    def output_path(self) -> Path:
        return ROOT / self.output_dir


def apply_override(raw: dict[str, Any], assignment: str) -> None:
    """Apply one `--set a.b=value`. The value is parsed as YAML."""
    key, separator, value = assignment.partition("=")
    if not separator or not key:
        raise ConfigError(f"--set {assignment!r}: expected key=value")
    *parents, leaf = key.split(".")
    for parent in parents:
        if raw.get(parent) is None:
            raw[parent] = {}
        raw = raw[parent]
        if not isinstance(raw, dict):
            raise ConfigError(f"--set {assignment!r}: {parent} is not a section")
    raw[leaf] = parse_yaml(value)


def load_run(path: Path, overrides: Sequence[str] = (), *, stage: str) -> RunConfig:
    raw = load_yaml(path)
    for assignment in overrides:
        apply_override(raw, assignment)
    where = path.name
    raw["data"] = build(DataSettings, raw.get("data"), f"{where}: data")
    if raw.get("lora", ...) not in (None, ...):
        raw["lora"] = build(LoraSettings, raw["lora"], f"{where}: lora")
    raw["train"] = raw.get("train") or {}
    run = build(RunConfig, raw, where)

    if run.stage != stage:
        raise ConfigError(f"{where}: stage is {run.stage!r}, but this is the {stage} command")
    _one_of(f"{where}: stage", run.stage, STAGES)
    _one_of(f"{where}: backend", run.backend, BACKENDS)
    _one_of(f"{where}: report_to", run.report_to, REPORTERS)
    _number(f"{where}: seed", run.seed, 0, 2**32 - 1, integer=True)
    _number(f"{where}: data.max_length", run.data.max_length, 2, integer=True)
    _number(f"{where}: data.max_dropped_fraction", run.data.max_dropped_fraction, 0, 1)
    if run.data.default_enable_thinking is not None and not isinstance(run.data.default_enable_thinking, bool):
        raise ConfigError(f"{where}: data.default_enable_thinking must be true, false or null")
    if not isinstance(run.data.ignore_pair_weights, bool):
        raise ConfigError(f"{where}: data.ignore_pair_weights must be true or false")
    if run.data.ignore_pair_weights and run.stage != "pref":
        raise ConfigError(f"{where}: data.ignore_pair_weights is only for the pref stage")
    if not isinstance(run.load_in_4bit, bool):
        raise ConfigError(f"{where}: load_in_4bit must be true or false")
    if run.cuda_mem_fraction is not None:
        _number(f"{where}: cuda_mem_fraction", run.cuda_mem_fraction, 0, 1)
        if not 0 < run.cuda_mem_fraction < 1:
            raise ConfigError(f"{where}: cuda_mem_fraction must be strictly between 0 and 1")
    if run.gate is not None and (not isinstance(run.gate, str) or not run.gate.strip()):
        raise ConfigError(f"{where}: gate must be a non-empty path or null")
    if run.model_path is not None and (not isinstance(run.model_path, str) or not run.model_path.strip()):
        raise ConfigError(f"{where}: model_path must be a non-empty local directory path or null")
    if run.lora:
        _number(f"{where}: lora.r", run.lora.r, 1, integer=True)
        _number(f"{where}: lora.alpha", run.lora.alpha, 1, integer=True)
        _number(f"{where}: lora.dropout", run.lora.dropout, 0, 0.99)
        if run.lora.targets is not None:
            if not isinstance(run.lora.targets, str) or not run.lora.targets.strip():
                raise ConfigError(f"{where}: lora.targets must be a non-empty string or null")
            if run.lora.targets not in ("all", "mlp"):
                try:
                    re.compile(run.lora.targets)
                except re.error as err:
                    raise ConfigError(f"{where}: lora.targets is not a valid regex: {err}") from err
    elif run.load_in_4bit or run.init_adapter:
        raise ConfigError(f"{where}: load_in_4bit and init_adapter need a lora section")
    if not isinstance(run.train, dict):
        raise ConfigError(f"{where}: train must be a mapping")
    for key in sorted(run.train.keys() & OWNED.keys()):
        raise ConfigError(f"{where}: train.{key} is set by {OWNED[key]}; remove it from train")
    _check_loss(where, run)
    _check_rewards(where, run)
    return run


def _check_loss(where: str, run: RunConfig) -> None:
    _number(f"{where}: thought_weight", run.thought_weight, 0, 1)
    if run.stage != "pref":
        if run.loss is not None:
            raise ConfigError(f"{where}: loss is only for the pref stage")
        if run.thought_weight != 1.0:
            raise ConfigError(f"{where}: thought_weight is only for the pref stage")
        return
    _one_of(f"{where}: loss", run.loss, tuple(LOSSES))
    if run.loss == "dpo" and run.thought_weight != 1.0:
        raise ConfigError(f"{where}: thought_weight != 1.0 is not supported for loss: dpo; use smpo or simpo")
    for key in sorted(run.train.keys() & set(LOSSES[run.loss])):
        raise ConfigError(f"{where}: train.{key} is fixed by loss: {run.loss}; remove it from train")


def _check_rewards(where: str, run: RunConfig) -> None:
    if run.stage != "grpo":
        if run.rewards is not None:
            raise ConfigError(f"{where}: rewards is only for the grpo stage")
        return
    if not isinstance(run.rewards, dict) or not run.rewards:
        raise ConfigError(f"{where}: rewards must map at least one reward function to its weight")
    for name, weight in run.rewards.items():
        _one_of(f"{where}: rewards", name, tuple(REWARDS))
        _number(f"{where}: rewards.{name}", weight, -math.inf)
