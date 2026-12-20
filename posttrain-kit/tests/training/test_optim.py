# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Every file in configs/optim/ trains, and Muon only ever sees LoRA matrices."""

from __future__ import annotations

import importlib.util
from pathlib import Path

import pytest
import torch
from transformers import TrainingArguments
from transformers.training_args import OptimizerNames

from src import optim, sft
from src.config import ConfigError
from src.metrics import read_metrics
from src.optim import load_optim

NAMES = sorted(path.stem for path in optim.OPTIM_DIR.glob("*.yaml"))
CUDA_ONLY = not torch.cuda.is_available() or importlib.util.find_spec("bitsandbytes") is None


@pytest.mark.parametrize("name", NAMES)
def test_names_exist_in_the_pinned_transformers(name: str, tmp_path: Path) -> None:
    config = load_optim(name)
    if config.optimizer != "muon":
        assert config.optimizer in {member.value for member in OptimizerNames}
    TrainingArguments(output_dir=str(tmp_path), **config.trainer_args())


@pytest.mark.parametrize("name", NAMES)
def test_every_choice_lowers_the_loss(name: str, runner) -> None:
    if load_optim(name).optimizer not in ("muon", "adamw_torch_fused") and CUDA_ONLY:
        pytest.skip("bitsandbytes optimizers need a GPU and the gpu extra")
    code, out = runner(sft.main, "run", optim=name, train={"max_steps": 24, "save_strategy": "no"})
    losses = [row["loss"] for row in read_metrics(out / "metrics.jsonl") if "loss" in row]
    assert code == 0
    assert sum(losses[-4:]) / 4 < sum(losses[:4]) / 4 - 0.05


def test_muon_replaces_the_optimizer_and_keeps_the_schedule(runner, monkeypatch) -> None:
    seen = {}

    class Spy(torch.optim.Muon):
        def __init__(self, params, **kwargs) -> None:
            super().__init__(params, **kwargs)
            seen["optimizer"] = self

    monkeypatch.setattr(torch.optim, "Muon", Spy)
    code, out = runner(sft.main, "run", optim="muon", train={"warmup_steps": 2, "save_strategy": "no"})
    assert code == 0
    groups = [group for group in seen["optimizer"].param_groups if group["params"]]
    assert all(p.ndim == 2 for group in groups for p in group["params"])
    assert {group["adjust_lr_fn"] for group in groups} == {"match_rms_adamw"}
    rates = [row["learning_rate"] for row in read_metrics(out / "metrics.jsonl") if "loss" in row]
    assert rates[:3] == pytest.approx([0.0, 0.005, 0.01])


def test_muon_refuses_full_fine_tuning(runner, capsys) -> None:
    code, out = runner(sft.main, "run", optim="muon", lora=None)
    assert code == 2
    assert "for LoRA matrices only" in capsys.readouterr().err
    assert not (out / "final").exists()


@pytest.mark.parametrize(("text", "message"), [
    ("optimizer: sgd\nweight_decay: 0.0\n", "optimizer must be"),
    ("optimizer: muon\nweight_decay: 0.0\n", "exactly the keys"),
    ("optimizer: adamw_torch\nweight_decay: 0.0\nbetas: [0.9, 0.999]\neps: 1e-8\nmomentum: 0.9\n", "exactly the keys"),
])
def test_bad_optimizer_files_are_errors(tmp_path: Path, monkeypatch, text: str, message: str) -> None:
    (tmp_path / "x.yaml").write_text(text, encoding="utf-8")
    monkeypatch.setattr(optim, "OPTIM_DIR", tmp_path)
    with pytest.raises(ConfigError, match=message):
        load_optim("x")


def test_unknown_optimizer_lists_the_known_ones() -> None:
    with pytest.raises(ConfigError, match="adamw, adamw_8bit, adamw_paged, muon"):
        load_optim("lion")
