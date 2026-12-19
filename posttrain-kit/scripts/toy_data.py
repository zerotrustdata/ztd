# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Write the toy datasets that smoke runs and tests use. Everything is computed here, no model involved.

    python -m scripts.toy_data --output data/toy
"""

from __future__ import annotations

import argparse
import json
import random
from collections.abc import Sequence
from pathlib import Path
from typing import Any

from src.config import ROOT

SYSTEM = "You are a calculator. Answer with the equation only."


def sums(count: int, seed: int) -> list[tuple[str, int]]:
    """Distinct problems as (expression, answer)."""
    rng = random.Random(seed)
    problems: dict[str, int] = {}
    while len(problems) < count:
        a, b = rng.randint(10, 99), rng.randint(10, 99)
        problems[f"{a} + {b}"] = a + b
    return list(problems.items())


def question(expression: str) -> list[dict[str, str]]:
    return [{"role": "system", "content": SYSTEM}, {"role": "user", "content": f"What is {expression}?"}]


def sft_rows(count: int, seed: int) -> list[dict[str, Any]]:
    return [{"messages": [*question(e), {"role": "assistant", "content": f"{e} = {answer}"}]}
            for e, answer in sums(count, seed)]


def write_jsonl(path: Path, rows: Sequence[dict[str, Any]]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text("".join(json.dumps(row) + "\n" for row in rows), encoding="utf-8")


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--output", type=Path, default=ROOT / "data" / "toy")
    args = parser.parse_args(argv)
    write_jsonl(args.output / "sft.jsonl", sft_rows(50, seed=0))
    print(args.output)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
