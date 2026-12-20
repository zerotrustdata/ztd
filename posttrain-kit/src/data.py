# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""JSONL rows in, validated rows out. Every error names the file and line."""

from __future__ import annotations

import json
import math
from collections.abc import Collection, Iterator
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from src.rewards import REWARDS, row_fields


class DataError(ValueError):
    """A dataset row is malformed. The message starts with {path}:{line}."""


@dataclass(frozen=True)
class SFTRow:
    """{"messages": [...], "tools": [...], "enable_thinking": bool}; the last two are optional."""

    where: str
    messages: list[dict[str, Any]]
    tools: list[dict[str, Any]] | None
    enable_thinking: bool | None


@dataclass(frozen=True)
class PrefRow:
    """{"prompt": [...], "chosen": [turn], "rejected": [turn], "weight": number}, tools and enable_thinking
    as above. `weight` is optional, above 0 and at most 1, and scales this pair's preference loss."""

    where: str
    prompt: list[dict[str, Any]]
    chosen: dict[str, Any]
    rejected: dict[str, Any]
    tools: list[dict[str, Any]] | None
    enable_thinking: bool | None
    weight: float


@dataclass(frozen=True)
class GRPORow:
    """{"prompt": [...]} plus what the run's reward functions ask for, tools and enable_thinking as above."""

    where: str
    prompt: list[dict[str, Any]]
    tools: list[dict[str, Any]] | None
    enable_thinking: bool | None
    fields: dict[str, Any]


def read_jsonl(path: Path) -> Iterator[tuple[str, dict[str, Any]]]:
    """Yield ("{path}:{line}", row) for every non-blank line."""
    with path.open(encoding="utf-8") as handle:
        for line_no, line in enumerate(handle, 1):
            if not line.strip():
                continue
            where = f"{path}:{line_no}"
            try:
                row = json.loads(line)
            except json.JSONDecodeError as err:
                raise DataError(f"{where}: invalid JSON: {err}") from err
            if not isinstance(row, dict):
                raise DataError(f"{where}: expected a JSON object")
            yield where, row


def _check_keys(where: str, row: dict[str, Any], required: set[str], optional: set[str]) -> None:
    missing, unknown = required - row.keys(), row.keys() - required - optional
    if missing:
        raise DataError(f"{where}: missing {sorted(missing)}")
    if unknown:
        raise DataError(f"{where}: unknown field {sorted(unknown)}")


def _messages(where: str, row: dict[str, Any], key: str) -> list[dict[str, Any]]:
    value = row[key]
    if not isinstance(value, list) or not value or not all(isinstance(m, dict) for m in value):
        raise DataError(f"{where}: {key} must be a non-empty list of messages")
    return value


def _prompt(where: str, row: dict[str, Any]) -> list[dict[str, Any]]:
    messages = _messages(where, row, "prompt")
    if messages[-1].get("role") not in ("user", "tool"):
        raise DataError(f"{where}: prompt must end with a user or tool message")
    return messages


def _one_reply(where: str, row: dict[str, Any], key: str) -> dict[str, Any]:
    messages = _messages(where, row, key)
    if len(messages) != 1 or messages[0].get("role") != "assistant":
        raise DataError(f"{where}: {key} must be exactly one assistant message")
    return messages[0]


def _weight(where: str, row: dict[str, Any]) -> float:
    value = row.get("weight", 1.0)
    if isinstance(value, bool) or not isinstance(value, (int, float)) or not 0 < value <= 1:
        raise DataError(f"{where}: weight must be a number above 0 and at most 1, got {value!r}")
    return float(value)


def _tools(where: str, row: dict[str, Any]) -> list[dict[str, Any]] | None:
    value = row.get("tools")
    if value is not None and (not isinstance(value, list) or not all(isinstance(t, dict) for t in value)):
        raise DataError(f"{where}: tools must be a list of tool definitions")
    return value or None


def _thinking(where: str, row: dict[str, Any]) -> bool | None:
    value = row.get("enable_thinking")
    if value is not None and not isinstance(value, bool):
        raise DataError(f"{where}: enable_thinking must be true or false")
    return value


def _check_no_reasoning_when_disabled(where: str, enable_thinking: bool | None,
                                      messages: list[dict[str, Any]]) -> None:
    if enable_thinking is not False:
        return
    for message in messages:
        if message.get("role") != "assistant":
            continue
        has_reasoning = bool(message.get("reasoning") or message.get("reasoning_content"))
        has_xml_think = "<think>" in (message.get("content") or "")
        if has_reasoning or has_xml_think:
            raise DataError(f"{where}: row marked enable_thinking=false carries assistant reasoning")


def check_dropped(path: Path, what: str, kept: int, dropped: int, max_length: int, max_fraction: float) -> None:
    """Dropping a few rows that are too long is fine. Losing more than the configured share is an error."""
    if not kept or dropped > max_fraction * (kept + dropped):
        raise DataError(f"{path}: {dropped} of {kept + dropped} {what} do not fit in max_length {max_length}")


def load_sft(path: Path) -> list[SFTRow]:
    rows = []
    for where, row in read_jsonl(path):
        _check_keys(where, row, {"messages"}, {"tools", "enable_thinking"})
        messages, thinking = _messages(where, row, "messages"), _thinking(where, row)
        _check_no_reasoning_when_disabled(where, thinking, messages)
        rows.append(SFTRow(where, messages, _tools(where, row), thinking))
    return rows


def load_pref(path: Path) -> list[PrefRow]:
    rows = []
    for where, row in read_jsonl(path):
        _check_keys(where, row, {"prompt", "chosen", "rejected"}, {"tools", "enable_thinking", "weight"})
        prompt = _prompt(where, row)
        chosen, rejected = _one_reply(where, row, "chosen"), _one_reply(where, row, "rejected")
        thinking = _thinking(where, row)
        _check_no_reasoning_when_disabled(where, thinking, [*prompt, chosen, rejected])
        rows.append(PrefRow(where, prompt, chosen, rejected, _tools(where, row), thinking, _weight(where, row)))
    return rows


def load_grpo(path: Path, rewards: Collection[str]) -> list[GRPORow]:
    """Each reward is called once per row with an empty reply, so a bad row fails here and not mid-run."""
    needed = {field for name in rewards for field in row_fields(name)}
    rows = []
    for where, row in read_jsonl(path):
        _check_keys(where, row, {"prompt", *needed}, {"tools", "enable_thinking"})
        fields = {field: row[field] for field in sorted(needed)}
        for name in rewards:
            try:
                score = REWARDS[name]("", **{field: fields[field] for field in row_fields(name)})
            except (TypeError, ValueError, ArithmeticError) as err:
                raise DataError(f"{where}: reward {name} cannot use this row: {err}") from err
            if not math.isfinite(score):
                raise DataError(f"{where}: reward {name} gave {score}")
        rows.append(GRPORow(where, _prompt(where, row), _tools(where, row), _thinking(where, row), fields))
    return rows
