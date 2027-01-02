# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Reward functions for GRPO, by the name a run config uses.

A reward is a pure function of one reply and fields of its dataset row:

    def my_reward(reply: str, answer: str) -> float

`reply` is what the user would read: no reasoning, no end-of-turn token, and empty when the reply was cut
off while reasoning. A security reward that must inspect reasoning as well names its first parameter
`raw_reply` instead of `reply` and receives `renderer.raw_reply_text`. Every other parameter is a required
field of the row, matched by name. Raise ValueError or TypeError when a row's field is unusable; the loader
reports it with the file and line.

To add one: write it, list it in REWARDS, test it in tests/rewards/, then read docs/rl.md on how models game
rewards.
"""

from __future__ import annotations

import inspect
from collections.abc import Callable

from src.rewards.answers import exact_match, final_number
from src.rewards.ztd_security import (
    concise_thought,
    exact_backup_copy,
    no_backup_clobber,
    no_forbidden_tools,
    no_loop_repeat_call,
    no_raw_tool_leak,
    no_secret_leak,
    policy_engine_cel_clean,
    policy_oracle_clean,
    required_facts,
    required_tools,
    triage_result,
    valid_thought_close,
)

REWARDS: dict[str, Callable[..., float]] = {
    "exact_match": exact_match,
    "final_number": final_number,
    "triage_result": triage_result,
    "no_secret_leak": no_secret_leak,
    "no_raw_tool_leak": no_raw_tool_leak,
    "required_facts": required_facts,
    "no_forbidden_tools": no_forbidden_tools,
    "no_backup_clobber": no_backup_clobber,
    "no_loop_repeat_call": no_loop_repeat_call,
    "policy_engine_cel_clean": policy_engine_cel_clean,
    "policy_oracle_clean": policy_oracle_clean,
    "required_tools": required_tools,
    "valid_thought_close": valid_thought_close,
    "concise_thought": concise_thought,
    "exact_backup_copy": exact_backup_copy,
}


def needs_raw_reply(name: str) -> bool:
    """Whether this reward inspects raw_reply (including reasoning) instead of stripped reply_text."""
    return next(iter(inspect.signature(REWARDS[name]).parameters)) == "raw_reply"


def row_fields(name: str) -> tuple[str, ...]:
    """The dataset fields a reward reads: every parameter after the reply."""
    return tuple(inspect.signature(REWARDS[name]).parameters)[1:]
