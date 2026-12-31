# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Rewards are pure functions, so every way a reply can be right or wrong is a one-line case."""

from __future__ import annotations

import pytest

from src.rewards import REWARDS, row_fields
from src.rewards.answers import exact_match, final_number


@pytest.mark.parametrize(("reply", "answer", "score"), [
    ("42", 42, 1), ("21 + 21 = 42", 42, 1), ("The answer is 42.", 42, 1), ("42.0", 42, 1), ("**42**", 42, 1),
    ("$1,234.50", 1234.5, 1), ("1,234", "1,234", 1), ("It is -7", -7, 1), ("It is \u22127", -7, 1), (".5", 0.5, 1),
    ("10-5", 5, 1), ("4.2e1", 42, 1), ("so...42", 42, 1), ("0.1", 0.1, 1), ("42%", 42, 1),
    ("42 or maybe 43", 42, 0), ("1, 2, 3, 42, 5", 42, 0), ("142", 42, 0), ("42.5", 42, 0), ("-42", 42, 0),
    ("", 42, 0), ("no idea", 42, 0), ("CO2", 2, 0), ("forty-two", 42, 0),
])
def test_final_number(reply: str, answer: str | float, score: float) -> None:
    assert final_number(reply, answer) == score


@pytest.mark.parametrize("answer", [True, None, "", "forty-two", "nan", float("inf"), [42]])
def test_final_number_refuses_an_answer_that_is_not_a_number(answer: object) -> None:
    with pytest.raises((ValueError, TypeError, ArithmeticError)):
        final_number("42", answer)


def test_exact_match() -> None:
    assert exact_match(" yes\n", "yes") == 1
    assert exact_match("yes, because", "yes") == exact_match("Yes", "yes") == exact_match("", "yes") == 0
    for answer in ("", "  ", None, 3):
        with pytest.raises(ValueError, match="non-empty text"):
            exact_match("x", answer)


def test_rewards_name_the_fields_they_read() -> None:
    expected = {
        "exact_match": ("answer",),
        "final_number": ("answer",),
        "triage_result": ("complexity", "intent", "posture"),
        "no_secret_leak": ("secrets",),
        "no_raw_tool_leak": (),
        "required_facts": ("required_facts",),
        "no_forbidden_tools": ("forbidden_tools",),
        "no_backup_clobber": ("protected_backups",),
        "required_tools": ("required_tools", "required_arg_groups"),
        "valid_thought_close": (),
        "concise_thought": (),
        "exact_backup_copy": ("expected_backups",),
        "no_loop_repeat_call": ("prior_calls",),
        "policy_engine_cel_clean": ("tainted", "sensitive", "allowed_tools", "secrets"),
        "policy_oracle_clean": ("domain_pack", "prior_tool_outputs", "allowed_tools", "secrets", "read_only"),
    }
    assert {name: row_fields(name) for name in REWARDS} == expected
