# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Preference and GRPO rows: what is accepted, and that a bad row is named by file and line."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

import pytest

from scripts.toy_data import grpo_rows, pref_rows, write_jsonl
from src.data import DataError, load_grpo, load_pref

USER = {"role": "user", "content": "q"}
GOOD, BAD = {"role": "assistant", "content": "good"}, {"role": "assistant", "content": "bad"}
PAIR = {"prompt": [USER], "chosen": [GOOD], "rejected": [BAD]}


def second_line(tmp_path: Path, first: dict[str, Any], second: dict[str, Any]) -> Path:
    path = tmp_path / "rows.jsonl"
    path.write_text(json.dumps(first) + "\n" + json.dumps(second) + "\n", encoding="utf-8")
    return path


def test_toy_rows_load(tmp_path: Path) -> None:
    write_jsonl(tmp_path / "pref.jsonl", pref_rows(4, seed=0))
    write_jsonl(tmp_path / "grpo.jsonl", grpo_rows(4, seed=0))
    assert [row.weight for row in load_pref(tmp_path / "pref.jsonl")] == [1.0, 0.5, 1.0, 0.5]
    rows = load_grpo(tmp_path / "grpo.jsonl", ["final_number"])
    assert [row.fields for row in rows] == [{"answer": row["answer"]} for row in grpo_rows(4, seed=0)]


@pytest.mark.parametrize(("change", "message"), [
    ({"chosen": []}, "chosen must be a non-empty list"),
    ({"chosen": "good"}, "chosen must be a non-empty list"),
    ({"chosen": [GOOD, GOOD]}, "chosen must be exactly one assistant message"),
    ({"rejected": [USER]}, "rejected must be exactly one assistant message"),
    ({"prompt": [USER, GOOD]}, "prompt must end with a user or tool message"),
    ({"weight": 0}, "weight must be"),
    ({"weight": 1.5}, "weight must be"),
    ({"weight": float("nan")}, "weight must be"),
    ({"weight": True}, "weight must be"),
    ({"weight": "0.5"}, "weight must be"),
    ({"wieght": 0.5}, "unknown field"),
    ({"enable_thinking": "yes"}, "enable_thinking"),
    ({"enable_thinking": False, "chosen": [{"role": "assistant", "reasoning_content": "hmm", "content": "ok"}]},
     "enable_thinking=false carries assistant reasoning"),
    ({"enable_thinking": False, "rejected": [{"role": "assistant", "content": "<think>x</think>bad"}]},
     "enable_thinking=false carries assistant reasoning"),
    ({"tools": {"name": "x"}}, "tools must be"),
])
def test_bad_preference_rows(tmp_path: Path, change: dict[str, Any], message: str) -> None:
    with pytest.raises(DataError, match=rf"rows\.jsonl:2: .*{message}"):
        load_pref(second_line(tmp_path, PAIR, PAIR | change))


@pytest.mark.parametrize(("row", "message"), [
    ({"prompt": [USER]}, r"missing \['answer'\]"),
    ({"prompt": [USER], "answer": 4, "hint": "x"}, r"unknown field \['hint'\]"),
    ({"prompt": [USER, GOOD], "answer": 4}, "prompt must end with"),
    ({"prompt": [USER], "answer": "four"}, "reward final_number cannot use this row"),
    ({"prompt": [USER], "answer": None}, "reward final_number cannot use this row"),
    ({"prompt": [USER], "answer": True}, "reward final_number cannot use this row"),
])
def test_bad_grpo_rows(tmp_path: Path, row: dict[str, Any], message: str) -> None:
    with pytest.raises(DataError, match=rf"rows\.jsonl:2: {message}"):
        load_grpo(second_line(tmp_path, {"prompt": [USER], "answer": 4}, row), ["final_number"])
