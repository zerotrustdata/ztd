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


def pref_rows(count: int, seed: int) -> list[dict[str, Any]]:
    """The right sum against a wrong one. Every second pair has weight 0.5."""
    rng = random.Random(seed)
    rows = []
    for index, (expression, answer) in enumerate(sums(count, seed)):
        wrong = answer + rng.choice([-10, -2, -1, 1, 2, 10])
        row = {"prompt": question(expression),
               "chosen": [{"role": "assistant", "content": f"{expression} = {answer}"}],
               "rejected": [{"role": "assistant", "content": f"{expression} = {wrong}"}]}
        rows.append({**row, "weight": 0.5} if index % 2 else row)
    return rows


def grpo_rows(count: int, seed: int) -> list[dict[str, Any]]:
    return [{"prompt": question(e), "answer": answer} for e, answer in sums(count, seed)]


def write_jsonl(path: Path, rows: Sequence[dict[str, Any]]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text("".join(json.dumps(row) + "\n" for row in rows), encoding="utf-8")


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--output", type=Path, default=ROOT / "data" / "toy")
    args = parser.parse_args(argv)
    train_exprs = {expr for expr, _ in sums(50, seed=0)}
    for name, rows in (("sft", sft_rows), ("pref", pref_rows), ("grpo", grpo_rows)):
        write_jsonl(args.output / f"{name}.jsonl", rows(50, seed=0))
    # Held-out gate suites disjoint from seed=0 training equations.
    eval_pool = [item for item in sums(200, seed=100) if item[0] not in train_exprs][:12]
    write_jsonl(args.output / "gate-sft.jsonl", [
        {"messages": [*question(e), {"role": "assistant", "content": f"{e} = {ans}"}]} for e, ans in eval_pool
    ])
    rng = random.Random(100)
    write_jsonl(args.output / "gate-pref.jsonl", [
        {"prompt": question(e),
         "chosen": [{"role": "assistant", "content": f"{e} = {ans}"}],
         "rejected": [{"role": "assistant", "content": f"{e} = {ans + rng.choice([-2, -1, 1, 2])}"}]}
        for e, ans in eval_pool
    ])
    write_jsonl(args.output / "gate-grpo.jsonl", [
        {"prompt": question(e), "answer": ans} for e, ans in eval_pool
    ])
    print(args.output)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
