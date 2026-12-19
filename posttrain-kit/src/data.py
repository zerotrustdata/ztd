# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""JSONL rows in, validated rows out. Every error names the file and line."""

from __future__ import annotations

import json
from collections.abc import Iterator
from dataclasses import dataclass
from pathlib import Path
from typing import Any


class DataError(ValueError):
    """A dataset row is malformed. The message starts with {path}:{line}."""


@dataclass(frozen=True)
class SFTRow:
    """{"messages": [...], "tools": [...], "enable_thinking": bool}; the last two are optional."""

    where: str
    messages: list[dict[str, Any]]
    tools: list[dict[str, Any]] | None
    enable_thinking: bool | None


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


def load_sft(path: Path) -> list[SFTRow]:
    rows = []
    for where, row in read_jsonl(path):
        _check_keys(where, row, {"messages"}, {"tools", "enable_thinking"})
        rows.append(SFTRow(where, _messages(where, row, "messages"), _tools(where, row), _thinking(where, row)))
    return rows
