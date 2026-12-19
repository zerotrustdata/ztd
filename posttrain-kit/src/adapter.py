# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""The model adapter: everything that differs between base models, read from configs/models.yaml."""

from __future__ import annotations

import re
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

import yaml
from transformers import AutoTokenizer, PreTrainedTokenizerBase

ROOT = Path(__file__).resolve().parent.parent
MODELS_FILE = ROOT / "configs" / "models.yaml"
FEATURES = frozenset({"system", "tools", "parallel_tools", "reasoning"})


class ConfigError(ValueError):
    """A config file is wrong. The message names the file and the key."""


@dataclass(frozen=True)
class EmptyReasoning:
    after: str
    close: str


@dataclass(frozen=True)
class ModelSpec:
    name: str
    repo: str
    revision: str
    end_of_turn: tuple[str, ...]
    supports: frozenset[str]
    template_kwargs: dict[str, Any] = field(default_factory=dict)
    thinking_switch: str | None = None
    empty_reasoning: EmptyReasoning | None = None
    lora_targets: str = "all-linear"
    serve_args: tuple[str, ...] = ()
    weights: bool = True

    def thinking_kwargs(self, enabled: bool | None) -> dict[str, Any]:
        """Template kwargs for a row's enable_thinking. Models without the switch ignore it."""
        return {} if enabled is None or self.thinking_switch is None else {self.thinking_switch: enabled}


def load_specs(path: Path = MODELS_FILE) -> dict[str, ModelSpec]:
    with path.open(encoding="utf-8") as handle:
        raw = yaml.safe_load(handle)
    specs = {}
    for name, entry in raw["models"].items():
        entry = dict(entry)
        where = f"{path.name}: {name}"
        if not re.fullmatch(r"[0-9a-f]{40}", str(entry.get("revision", ""))):
            raise ConfigError(f"{where}: revision must be a full 40-character commit SHA")
        if not entry.get("end_of_turn"):
            raise ConfigError(f"{where}: end_of_turn is empty")
        unknown = set(entry.get("supports", ())) - FEATURES
        if unknown:
            raise ConfigError(f"{where}: unknown feature in supports: {sorted(unknown)}")
        if entry.get("empty_reasoning"):
            entry["empty_reasoning"] = EmptyReasoning(**entry["empty_reasoning"])
        entry["end_of_turn"] = tuple(entry["end_of_turn"])
        entry["supports"] = frozenset(entry.get("supports", ()))
        entry["serve_args"] = tuple(entry.get("serve_args", ()))
        try:
            specs[name] = ModelSpec(name=name, **entry)
        except TypeError as err:
            raise ConfigError(f"{where}: {err}") from err
    return specs


def load_spec(name: str, path: Path = MODELS_FILE) -> ModelSpec:
    specs = load_specs(path)
    if name not in specs:
        raise ConfigError(f"{path.name}: no model {name!r}; known: {', '.join(specs)}")
    return specs[name]


def load_tokenizer(spec: ModelSpec) -> PreTrainedTokenizerBase:
    """The model's own tokenizer at the pinned revision, loaded the way `--tokenizer-mode hf` does.

    Without mistral_format=False, Mistral repos switch to mistral-common whenever that package is
    installed, and the IDs would depend on the environment.
    """
    tokenizer = AutoTokenizer.from_pretrained(spec.repo, revision=spec.revision, mistral_format=False)
    if not tokenizer.chat_template:
        raise ConfigError(f"{spec.name}: {spec.repo} ships no chat template")
    if tokenizer.pad_token_id is None:
        # Padding is excluded by the attention mask and by -100 labels, so sharing EOS is harmless.
        tokenizer.pad_token = tokenizer.eos_token
    return tokenizer
