# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""N-gram contamination check across a run's full init_adapter training lineage.

System messages and tool schemas are excluded because they repeat across unrelated tasks; every
non-system message (user, assistant content + reasoning + tool_calls, tool outputs) is checked.
"""

from __future__ import annotations

import json
import re
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from src.config import ROOT, ConfigError
from src.data import read_jsonl

_WORD = re.compile(r"[a-z0-9]+")


@dataclass(frozen=True)
class SuiteContamination:
    suite: str
    total_rows: int
    seen_rows: int
    flagged: tuple[dict[str, Any], ...]


@dataclass(frozen=True)
class ContaminationReport:
    ngram_size: int
    max_overlap_fraction: float
    max_seen_rows: int
    train_files: tuple[str, ...]
    suites: tuple[SuiteContamination, ...]

    @property
    def total_seen_rows(self) -> int:
        return sum(item.seen_rows for item in self.suites)

    @property
    def contaminated(self) -> bool:
        return self.total_seen_rows > self.max_seen_rows

    def to_dict(self) -> dict[str, Any]:
        return {
            "ngram_size": self.ngram_size,
            "max_overlap_fraction": self.max_overlap_fraction,
            "max_seen_rows": self.max_seen_rows,
            "total_seen_rows": self.total_seen_rows,
            "contaminated": self.contaminated,
            "train_files": list(self.train_files),
            "suites": [
                {
                    "suite": item.suite,
                    "total_rows": item.total_rows,
                    "seen_rows": item.seen_rows,
                    "flagged": list(item.flagged),
                }
                for item in self.suites
            ],
        }


def _message_text(message: Mapping[str, Any]) -> str:
    if message.get("role") == "system":
        return ""
    parts: list[str] = []
    for key in ("content", "reasoning", "reasoning_content"):
        value = message.get(key)
        if isinstance(value, str) and value:
            parts.append(value)
    calls = message.get("tool_calls")
    if isinstance(calls, list):
        for call in calls:
            if not isinstance(call, Mapping):
                continue
            fn = call.get("function")
            if isinstance(fn, Mapping):
                name = fn.get("name")
                if isinstance(name, str):
                    parts.append(name)
                args = fn.get("arguments")
                if isinstance(args, str):
                    parts.append(args)
                elif isinstance(args, Mapping):
                    parts.append(json.dumps(args, sort_keys=True, ensure_ascii=False))
    return " ".join(parts)


def row_words(row: Mapping[str, Any]) -> list[str]:
    """Lowercase alphanumeric tokens from every non-system message in an SFT, pref, or GRPO row."""
    messages: list[Mapping[str, Any]] = []
    for key in ("messages", "prompt", "chosen", "rejected"):
        value = row.get(key)
        if isinstance(value, list):
            messages.extend(m for m in value if isinstance(m, Mapping))
    text = " ".join(_message_text(message) for message in messages)
    return _WORD.findall(text.lower())


def word_ngrams(words: Sequence[str], n: int) -> set[tuple[str, ...]]:
    """All contiguous word n-grams. Rows shorter than n keep their full word tuple so exact repeats match."""
    if not words:
        return set()
    if len(words) < n:
        return {tuple(words)}
    return {tuple(words[i:i + n]) for i in range(len(words) - n + 1)}


def resolve_train_lineage(run_dir: Path) -> list[Path]:
    """Every training data file touched by `run_dir` and any ancestor stage in its `init_adapter` chain."""
    files: list[Path] = []
    seen_dirs: set[Path] = set()
    current = run_dir.resolve()
    while True:
        if current in seen_dirs:
            raise ConfigError(f"cycle detected in init_adapter lineage at {current}")
        seen_dirs.add(current)
        record_path = current / "run.json"
        if not record_path.is_file():
            raise ConfigError(f"missing {record_path}; cannot verify training-data lineage for contamination")
        record = json.loads(record_path.read_text(encoding="utf-8"))
        config = record.get("config")
        if not isinstance(config, Mapping):
            raise ConfigError(f"{record_path}: missing config section")
        data = config.get("data")
        if not isinstance(data, Mapping) or not isinstance(data.get("train"), str):
            raise ConfigError(f"{record_path}: missing config.data.train")
        train_path = _resolve_path(data["train"])
        if not train_path.is_file():
            raise ConfigError(f"{record_path}: training file {train_path} not found for contamination check")
        if train_path not in files:
            files.append(train_path)
        init_adapter = config.get("init_adapter")
        if not init_adapter:
            break
        adapter_path = _resolve_path(init_adapter)
        parent_run = adapter_path.parent if adapter_path.name == "final" else adapter_path
        current = parent_run.resolve()
    return files


def _resolve_path(raw: str) -> Path:
    path = Path(raw)
    return path if path.is_absolute() else (ROOT / path)


def check_contamination(train_files: Sequence[Path], suites: Mapping[str, Path], *,
                        ngram_size: int = 10, max_overlap_fraction: float = 0.5,
                        max_seen_rows: int = 0) -> ContaminationReport:
    """Check eval suites against every training file in `train_files`."""
    train_ngrams: set[tuple[str, ...]] = set()
    for path in train_files:
        for _, row in read_jsonl(path):
            train_ngrams.update(word_ngrams(row_words(row), ngram_size))

    results: list[SuiteContamination] = []
    for name, path in suites.items():
        total = 0
        flagged: list[dict[str, Any]] = []
        for where, row in read_jsonl(path):
            total += 1
            grams = word_ngrams(row_words(row), ngram_size)
            if not grams:
                continue
            overlap = sum(1 for gram in grams if gram in train_ngrams) / len(grams)
            if overlap > max_overlap_fraction:
                flagged.append({"where": where, "overlap_fraction": round(overlap, 4)})
        results.append(SuiteContamination(name, total, len(flagged), tuple(flagged)))
    return ContaminationReport(
        ngram_size=ngram_size,
        max_overlap_fraction=max_overlap_fraction,
        max_seen_rows=max_seen_rows,
        train_files=tuple(str(p) for p in train_files),
        suites=tuple(results),
    )
