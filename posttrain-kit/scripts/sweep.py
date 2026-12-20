# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Compare settings on a small fixed subset and write a markdown report.

    python -m scripts.sweep --config configs/sweep.yaml

Every trial is a normal `python -m src.sft` run in a fresh process, so it measures the code that will do
the real training, and no trial inherits memory or random state from the one before. Trials run one at a
time, because they share the GPU and their speed is part of the result.
"""

from __future__ import annotations

import argparse
import itertools
import json
import random
import shutil
import statistics
import subprocess
import sys
from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from src.common import file_sha256, log
from src.config import ROOT, ConfigError, build, load_run, load_yaml
from src.optim import load_optim

CURVE_POINTS = 6


@dataclass(frozen=True)
class Subset:
    train_rows: int
    eval_rows: int
    seed: int


@dataclass(frozen=True)
class SweepConfig:
    run: str
    output_dir: str
    subset: Subset
    grid: dict[str, list[Any]]
    set: dict[str, Any] = field(default_factory=dict)


@dataclass(frozen=True)
class Trial:
    number: int
    settings: dict[str, Any]
    rows: list[dict[str, Any]]  # metrics.jsonl; empty when the trial failed
    error: str | None = None

    def series(self, key: str) -> list[float]:
        return [row[key] for row in self.rows if key in row and "loss" in row]

    @property
    def eval_loss(self) -> float:
        return next(row["eval_loss"] for row in reversed(self.rows) if "eval_loss" in row)


def load_sweep(path: Path) -> SweepConfig:
    raw = load_yaml(path)
    raw["subset"] = build(Subset, raw.get("subset"), f"{path.name}: subset")
    sweep = build(SweepConfig, raw, path.name)
    if not isinstance(sweep.grid, dict) or not sweep.grid or \
            not all(isinstance(values, list) and values for values in sweep.grid.values()):
        raise ConfigError(f"{path.name}: grid must map config keys to non-empty lists")
    return sweep


def write_subset(source: Path, out: Path, subset: Subset) -> None:
    """The same rows for the same seed, whatever the trial."""
    lines = [line for line in source.read_text(encoding="utf-8").splitlines() if line.strip()]
    wanted = subset.train_rows + subset.eval_rows
    if min(subset.train_rows, subset.eval_rows) < 1 or len(lines) < wanted:
        raise ConfigError(f"subset: {wanted} rows wanted (at least 1 of each kind), {source} has {len(lines)}")
    picked = random.Random(subset.seed).sample(lines, wanted)
    for name, rows in (("train", picked[:subset.train_rows]), ("eval", picked[subset.train_rows:])):
        (out / f"{name}.jsonl").write_text("\n".join(rows) + "\n", encoding="utf-8")


def overrides(settings: Mapping[str, Any]) -> list[str]:
    return [f"{key}={json.dumps(value)}" for key, value in settings.items()]


def run_trial(number: int, sweep: SweepConfig, settings: dict[str, Any], out: Path) -> Trial:
    trial_dir = out / f"{number:02d}"
    fixed = {**sweep.set, "data.train": str(out / "train.jsonl"), "data.eval": str(out / "eval.jsonl"),
             "output_dir": str(trial_dir), "gate": None, "train.disable_tqdm": True}
    # In order and without progress bars, so that the last line of a failed trial is its error.
    command = [sys.executable, "-u", "-m", "src.sft", "--config", str(ROOT / sweep.run)]
    for item in overrides({**fixed, **settings}):
        command += ["--set", item]
    output = out / f"{number:02d}.txt"
    with output.open("w", encoding="utf-8") as handle:
        code = subprocess.run(command, cwd=ROOT, stdout=handle, stderr=subprocess.STDOUT, check=False).returncode
    shutil.rmtree(trial_dir / "final", ignore_errors=True)  # only the metrics matter
    if code != 0:
        lines = [line for line in output.read_text(encoding="utf-8", errors="replace").splitlines() if line.strip()]
        return Trial(number, settings, [], f"exit code {code}: {lines[-1] if lines else 'no output'}")
    from src.metrics import read_metrics

    return Trial(number, settings, read_metrics(trial_dir / "metrics.jsonl"))


def _number(value: float | None, digits: int = 4) -> str:
    return "-" if value is None else f"{value:.{digits}f}"


def _table(header: Sequence[str], rows: Sequence[Sequence[str]]) -> list[str]:
    return ["| " + " | ".join(cells) + " |" for cells in (header, ["---"] * len(header), *rows)]


def _segments(values: Sequence[float], count: int) -> list[float]:
    """Mean of each of `count` equal stretches of the curve."""
    edges = [round(i * len(values) / count) for i in range(count + 1)]
    return [statistics.fmean(values[a:b]) for a, b in itertools.pairwise(edges) if b > a]


def edge_warnings(best: Trial, grid: Mapping[str, Sequence[Any]]) -> list[str]:
    """A best value at the end of its range says nothing about where the optimum is."""
    notes = []
    for key, values in grid.items():
        numbers = all(isinstance(v, (int, float)) and not isinstance(v, bool) for v in values)
        # 0 is a real lower end, not an arbitrary cut-off.
        if numbers and len(values) > 2 and best.settings[key] in (min(values), max(values)) and best.settings[key] != 0:
            notes.append(f"The best `{key}` is at the edge of its range. Widen the range and run again.")
    return notes


def report(sweep: SweepConfig, trials: Sequence[Trial], facts: Sequence[str]) -> str:
    keys = list(sweep.grid)
    done = sorted((t for t in trials if t.error is None), key=lambda t: t.eval_loss)
    lines = ["# Sweep report", "", *(f"- {fact}" for fact in facts), ""]
    if done:
        best = ", ".join(f"`{key}: {done[0].settings[key]}`" for key in keys)
        lines += [f"**Lowest held-out loss: trial {done[0].number}** ({best}).", ""]
        lines += [f"{note}\n" for note in edge_warnings(done[0], sweep.grid)]
    lines += ["Sorted by held-out loss. One seed per row, so treat small gaps as ties.", ""]
    table, curves = [], []
    for trial in done:
        loss, norm = trial.series("loss"), trial.series("grad_norm")
        speed, vram = trial.series("tokens_per_second"), trial.series("peak_vram_gb")
        settings = [str(trial.number), *(str(trial.settings[key]) for key in keys)]
        segments = _segments(loss, CURVE_POINTS)
        table.append([*settings, _number(trial.eval_loss), _number(segments[-1] if segments else None),
                      _number(statistics.median(norm) if norm else None, 2), _number(max(norm, default=None), 2),
                      # The first step includes warm-up work such as compiling kernels.
                      _number(statistics.median(speed[1:] or speed) if speed else None, 0),
                      _number(max(vram, default=None), 1)])
        curves.append([*settings, *(_number(value) for value in segments)])
    lines += _table(["trial", *keys, "eval loss", "train loss (end)", "grad norm (median)", "grad norm (max)",
                     "tokens/s", "peak VRAM (GB)"], table)
    lines += ["", "## Training loss curves", "",
              f"Mean of each of up to {CURVE_POINTS} equal stretches of the run. Every step is in `NN/metrics.jsonl`.",
              ""]
    width = max((len(row) for row in curves), default=len(keys) + 1) - len(keys) - 1
    lines += _table(["trial", *keys, *(str(i + 1) for i in range(width))], curves)
    failed = [t for t in trials if t.error is not None]
    if failed:
        lines += ["", "## Failed trials", ""]
        lines += [f"- {t.number} ({', '.join(overrides(t.settings))}): {t.error}" for t in failed]
    return "\n".join(lines) + "\n"


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--config", type=Path, default=ROOT / "configs" / "sweep.yaml")
    args = parser.parse_args(argv)
    try:
        sweep = load_sweep(args.config)
        grid = [dict(zip(sweep.grid, values, strict=True)) for values in itertools.product(*sweep.grid.values())]
        # Check every combination before spending an hour on the first ones.
        runs = [load_run(ROOT / sweep.run, overrides({**sweep.set, **settings}), stage="sft") for settings in grid]
        for run in runs:
            load_optim(run.optim)
        out = ROOT / sweep.output_dir
        if out.exists() and any(out.iterdir()):
            raise ConfigError(f"{out} is not empty; delete it or change output_dir")
        out.mkdir(parents=True, exist_ok=True)
        write_subset(ROOT / runs[0].data.train, out, sweep.subset)
    except (ConfigError, OSError) as err:
        log(f"error: {err}")
        return 2

    facts = [f"Model `{runs[0].model}`, run `{sweep.run}`, {len(grid)} trials",
             "Fixed overrides: " + (", ".join(f"`{item}`" for item in overrides(sweep.set)) or "none"),
             f"Subset of `{runs[0].data.train}` (subset seed {sweep.subset.seed}): "
             f"{sweep.subset.train_rows} training rows (sha256 `{file_sha256(out / 'train.jsonl')[:12]}`), "
             f"{sweep.subset.eval_rows} held-out rows (`{file_sha256(out / 'eval.jsonl')[:12]}`)"]
    trials = []
    for number, settings in enumerate(grid, 1):
        log(f"trial {number}/{len(grid)}: {', '.join(overrides(settings))}")
        trials.append(run_trial(number, sweep, settings, out))
        log(f"  {trials[-1].error or f'held-out loss {_number(trials[-1].eval_loss)}'}")
        # Rewritten after every trial, so an interrupted sweep still leaves a report.
        (out / "report.md").write_text(report(sweep, trials, facts), encoding="utf-8")
    print(out / "report.md")
    return 1 if any(trial.error for trial in trials) else 0


if __name__ == "__main__":
    raise SystemExit(main())
