# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""The sweep compares like with like, and its report does not oversell the result."""

from __future__ import annotations

import json
from pathlib import Path

import pytest

from scripts import sweep
from scripts.sweep import Subset, SweepConfig, Trial, edge_warnings, load_sweep, report, write_subset
from scripts.toy_data import sft_rows, write_jsonl
from src.config import ConfigError

GRID = {"optim": ["adamw", "muon"], "train.learning_rate": [1e-4, 2e-4, 4e-4], "train.warmup_steps": [0, 0.1]}


def trial(number: int, eval_loss: float, rate: float = 2e-4, optim: str = "adamw", warmup: float = 0) -> Trial:
    rows = [{"step": i, "loss": 2.0 - i / 10, "grad_norm": 1.0, "tokens_per_second": 100.0} for i in range(1, 13)]
    return Trial(number, {"optim": optim, "train.learning_rate": rate, "train.warmup_steps": warmup},
                 [*rows, {"step": 12, "eval_loss": eval_loss}])


def test_shipped_sweep_config_is_valid() -> None:
    config = load_sweep(sweep.ROOT / "configs" / "sweep.yaml")
    assert set(config.grid) == set(GRID)


def test_subset_is_fixed_and_disjoint(tmp_path: Path) -> None:
    write_jsonl(tmp_path / "all.jsonl", sft_rows(40, seed=0))
    picks = []
    for seed in (0, 0, 1):
        write_subset(tmp_path / "all.jsonl", tmp_path, Subset(20, 10, seed))
        picks.append([(tmp_path / f"{name}.jsonl").read_text().splitlines() for name in ("train", "eval")])
    assert picks[0] == picks[1] != picks[2]
    train, held_out = picks[0]
    assert (len(train), len(held_out)) == (20, 10) and not set(train) & set(held_out)
    with pytest.raises(ConfigError, match="has 40"):
        write_subset(tmp_path / "all.jsonl", tmp_path, Subset(40, 1, 0))


def test_report_ranks_by_held_out_loss_and_lists_failures() -> None:
    config = SweepConfig("run.yaml", "out", Subset(1, 1, 0), GRID)
    failed = Trial(3, {"optim": "muon", "train.learning_rate": 4e-4, "train.warmup_steps": 0}, [], "exit code 1: boom")
    text = report(config, [trial(1, 0.9), trial(2, 0.5, optim="muon"), failed], ["fact"])
    assert "Lowest held-out loss: trial 2" in text
    assert text.index("| 2 | muon") < text.index("| 1 | adamw")
    assert "- 3 (optim=\"muon\", train.learning_rate=0.0004, train.warmup_steps=0): exit code 1: boom" in text
    assert "1.8500 | 1.6500 | 1.4500 | 1.2500 | 1.0500 | 0.8500" in text


def test_best_value_at_the_edge_is_flagged() -> None:
    assert not edge_warnings(trial(1, 0.5), GRID)
    warning, = edge_warnings(trial(1, 0.5, rate=4e-4, warmup=0.1), GRID)
    assert "train.learning_rate" in warning


def test_a_failed_trial_does_not_stop_the_sweep(tmp_path: Path, monkeypatch, capsys) -> None:
    write_jsonl(tmp_path / "all.jsonl", sft_rows(12, seed=0))
    (tmp_path / "run.yaml").write_text(json.dumps(
        {"stage": "sft", "model": "m", "output_dir": "x", "data": {"train": str(tmp_path / "all.jsonl")}}))
    (tmp_path / "sweep.yaml").write_text(json.dumps(
        {"run": str(tmp_path / "run.yaml"), "output_dir": str(tmp_path / "out"),
         "subset": {"train_rows": 8, "eval_rows": 4, "seed": 0}, "grid": {"train.learning_rate": [1, 2, 3]}}))

    def fake(number, config, settings, out):
        return Trial(number, settings, [], "boom") if number == 2 else trial(number, 0.5)

    monkeypatch.setattr(sweep, "run_trial", fake)
    monkeypatch.setattr(sweep, "report", lambda config, trials, facts: f"{len(trials)} trials")
    assert sweep.main(["--config", str(tmp_path / "sweep.yaml")]) == 1
    assert capsys.readouterr().out.strip() == str(tmp_path / "out" / "report.md")
    assert (tmp_path / "out" / "report.md").read_text() == "3 trials"
    assert sweep.main(["--config", str(tmp_path / "sweep.yaml")]) == 2  # never overwrites a sweep


def test_a_bad_grid_value_is_caught_before_the_first_trial(tmp_path: Path, monkeypatch, capsys) -> None:
    (tmp_path / "run.yaml").write_text(json.dumps(
        {"stage": "sft", "model": "m", "output_dir": "x", "data": {"train": "t"}}))
    (tmp_path / "sweep.yaml").write_text(json.dumps(
        {"run": str(tmp_path / "run.yaml"), "output_dir": str(tmp_path / "out"),
         "subset": {"train_rows": 8, "eval_rows": 4, "seed": 0}, "grid": {"lora.r": [8, 0]}}))
    monkeypatch.setattr(sweep, "run_trial", lambda *a: pytest.fail("a trial started"))
    assert sweep.main(["--config", str(tmp_path / "sweep.yaml")]) == 2
    assert "lora.r" in capsys.readouterr().err
    (tmp_path / "sweep-optim.yaml").write_text(json.dumps(
        {"run": str(tmp_path / "run.yaml"), "output_dir": str(tmp_path / "out2"),
         "subset": {"train_rows": 8, "eval_rows": 4, "seed": 0}, "grid": {"optim": ["adamw", "lion"]}}))
    assert sweep.main(["--config", str(tmp_path / "sweep-optim.yaml")]) == 2
    assert "no optimizer 'lion'" in capsys.readouterr().err
