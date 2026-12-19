# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""metrics.jsonl: one line per log event, written locally whatever report_to says."""

from __future__ import annotations

import json
import math
import time
from pathlib import Path
from typing import Any

import torch
from transformers import TrainerCallback, TrainerControl, TrainerState, TrainingArguments

from src.common import TrainingStopped


class MetricsLog(TrainerCallback):
    """Adds step speed, token throughput and peak VRAM to what the trainer logs. Stops a diverged run."""

    def __init__(self, path: Path) -> None:
        self.path = path
        self._step_started = 0.0
        self._seconds = 0.0
        self._steps = 0
        self._tokens_before = 0.0
        self._tokens_offset = 0.0

    def on_train_begin(self, args: TrainingArguments, state: TrainerState, control: TrainerControl,
                       **kwargs: Any) -> None:
        if torch.cuda.is_available():
            torch.cuda.reset_peak_memory_stats()
        if not self.path.exists():
            return
        # Resuming: forget what was logged after the checkpoint, because those steps run again.
        rows = [row for row in read_metrics(self.path) if row["step"] <= state.global_step]
        self._tokens_before = max((row.get("num_tokens", 0.0) for row in rows), default=0.0)
        # TRL counts GRPO tokens in the checkpointed state, but SFT and DPO tokens from zero again.
        grpo_counted = bool(state.num_input_tokens_seen) and args.include_num_input_tokens_seen in (False, "no", None)
        self._tokens_offset = 0.0 if grpo_counted else self._tokens_before
        self.path.write_text("".join(json.dumps(row) + "\n" for row in rows), encoding="utf-8")

    def on_step_begin(self, args: TrainingArguments, state: TrainerState, control: TrainerControl,
                      **kwargs: Any) -> None:
        self._step_started = time.perf_counter()

    def on_step_end(self, args: TrainingArguments, state: TrainerState, control: TrainerControl,
                    **kwargs: Any) -> None:
        self._seconds += time.perf_counter() - self._step_started
        self._steps += 1

    def on_log(self, args: TrainingArguments, state: TrainerState, control: TrainerControl,
               logs: dict[str, Any] | None = None, **kwargs: Any) -> None:
        row: dict[str, Any] = {"step": state.global_step, **(logs or {})}
        if "num_tokens" in row:
            row["num_tokens"] += self._tokens_offset
        if "loss" in row and self._steps:
            row["seconds_per_step"] = self._seconds / self._steps
            if "num_tokens" in row and self._seconds > 0:
                row["tokens_per_second"] = (row["num_tokens"] - self._tokens_before) / self._seconds
                self._tokens_before = row["num_tokens"]
            self._seconds, self._steps = 0.0, 0
        if torch.cuda.is_available():
            row["peak_vram_gb"] = torch.cuda.max_memory_reserved() / 2**30
        with self.path.open("a", encoding="utf-8") as handle:
            handle.write(json.dumps(row) + "\n")
        for key in ("loss", "grad_norm", "eval_loss"):
            value = row.get(key)
            if value is not None and not math.isfinite(value):
                raise TrainingStopped(f"{key} is {value} at step {state.global_step}. The learning rate is "
                                      "probably too high; otherwise look at the rows in that batch.")


def read_metrics(path: Path) -> list[dict[str, Any]]:
    return [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines() if line.strip()]
