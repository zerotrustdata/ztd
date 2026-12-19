# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Reward functions for GRPO, by the name a run config uses.

A reward is a pure function of one reply and fields of its dataset row:

    def my_reward(reply: str, answer: str) -> float

`reply` is what the user would read: no reasoning, no end-of-turn token, and empty when the reply was cut
off while reasoning. Every other parameter is a required field of the row, matched by name. Raise
ValueError or TypeError when a row's field is unusable; the loader reports it with the file and line.

To add one: write it, list it in REWARDS, test it in tests/rewards/, then read docs/rl.md on how models game
rewards.
"""

from __future__ import annotations

import inspect
from collections.abc import Callable

from src.rewards.answers import exact_match, final_number

REWARDS: dict[str, Callable[..., float]] = {"exact_match": exact_match, "final_number": final_number}


def row_fields(name: str) -> tuple[str, ...]:
    """The dataset fields a reward reads: every parameter after the reply."""
    return tuple(inspect.signature(REWARDS[name]).parameters)[1:]
