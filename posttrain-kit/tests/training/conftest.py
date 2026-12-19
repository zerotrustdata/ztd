# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""A two-layer model with SmolLM2's tokenizer, so a real training run takes seconds on a CPU."""

from __future__ import annotations

from collections.abc import Callable
from dataclasses import dataclass, replace
from pathlib import Path
from typing import Any

import pytest
import torch
import yaml
from transformers import LlamaConfig, LlamaForCausalLM

from scripts.toy_data import sft_rows, write_jsonl
from src import adapter
from src.adapter import ModelSpec, load_specs, load_tokenizer
from src.render import Renderer

TINY = "tiny"


@pytest.fixture(scope="session")
def tiny_spec(tmp_path_factory: pytest.TempPathFactory) -> ModelSpec:
    real = load_specs()["smollm2-135m"]
    path = tmp_path_factory.mktemp("tiny-model")
    tokenizer = load_tokenizer(real)
    torch.manual_seed(0)
    # The default init of 0.02 makes every token about equally likely, and the frozen output layer so small
    # that LoRA could never change that.
    LlamaForCausalLM(LlamaConfig(
        initializer_range=0.2,
        vocab_size=len(tokenizer), hidden_size=32, intermediate_size=64, num_hidden_layers=2, num_attention_heads=2,
        pad_token_id=tokenizer.pad_token_id, bos_token_id=tokenizer.bos_token_id, eos_token_id=tokenizer.eos_token_id,
    )).save_pretrained(path)
    tokenizer.save_pretrained(path)
    return replace(real, name=TINY, repo=str(path))


@pytest.fixture
def renderer(tiny_spec: ModelSpec) -> Renderer:
    return Renderer(tiny_spec, load_tokenizer(tiny_spec))


@dataclass(frozen=True)
class Runner:
    """Runs a stage in this process, on the tiny model, in a temporary directory."""

    root: Path
    base: dict[str, Any]

    def config(self, name: str, **changes: Any) -> Path:
        raw = {**self.base, "output_dir": str(self.root / name), **changes}
        raw["train"] = {**self.base["train"], **changes.get("train", {})}
        path = self.root / f"{name}.yaml"
        path.write_text(yaml.safe_dump(raw), encoding="utf-8")
        return path

    def __call__(self, main: Callable[[list[str]], int], name: str, *flags: str, **changes: Any) -> tuple[int, Path]:
        return main(["--config", str(self.config(name, **changes)), *flags]), self.root / name


@pytest.fixture
def runner(tmp_path: Path, tiny_spec: ModelSpec, monkeypatch: pytest.MonkeyPatch) -> Runner:
    monkeypatch.setattr(adapter, "load_spec", lambda name: {TINY: tiny_spec}[name])
    write_jsonl(tmp_path / "sft.jsonl", sft_rows(24, seed=0))
    return Runner(tmp_path, {
        "stage": "sft", "model": TINY, "data": {"train": str(tmp_path / "sft.jsonl"), "max_length": 256},
        "lora": {"r": 4, "alpha": 8},
        "train": {"max_steps": 6, "per_device_train_batch_size": 4, "learning_rate": 0.01, "logging_steps": 1,
                  "save_steps": 3, "gradient_checkpointing": False, "disable_tqdm": True},
    })
