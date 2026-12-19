# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Rewards that compare a reply with a known answer."""

from __future__ import annotations

import re
from decimal import Decimal

# A minus sign counts only when it does not follow a digit or letter, so "10-5" ends in 5.
# Digits inside a word, like the 2 in CO2, are not numbers.
_NUMBER = re.compile(
    r"(?<!\w)(?<!\d\.)[-\u2212]?(?:(?:\d{1,3}(?:,\d{3})+|\d+)(?:\.\d+)?|(?<!\.)\.\d+)(?:[eE][-+]?\d{1,3})?(?!\d)")


def exact_match(reply: str, answer: str) -> float:
    """1 when the whole reply is the answer, ignoring surrounding whitespace."""
    if not isinstance(answer, str) or not answer.strip():
        raise ValueError("answer must be non-empty text")
    return float(reply.strip() == answer.strip())


def final_number(reply: str, answer: str | int | float) -> float:
    """1 when the last number in the reply equals the answer. 1,234 and 1234.0 are the same number."""
    if isinstance(answer, bool):
        raise ValueError("answer must be a number")
    expected = Decimal(str(answer).replace(",", ""))
    if not expected.is_finite():
        raise ValueError("answer must be a finite number")
    found = _NUMBER.findall(reply)
    return float(bool(found) and _decimal(found[-1]) == expected)


def _decimal(text: str) -> Decimal:
    return Decimal(text.replace(",", "").replace("\u2212", "-"))
