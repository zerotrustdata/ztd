#!/usr/bin/env python3
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Fit a post-hoc Platt temperature strictly on the calibration split (split=='cal').

Reads a `calibrate -mode judge-live` observations JSONL file, converts raw noul
probabilities p = sigmoid(d) back to logit differences d = log(p/(1-p)) ONLY on
`split == "cal"` rows (never touching held-out `test`), finds T > 0 minimizing
binary NLL, and prints the JSON summary with before/after cal ECE and NLL.
"""

from __future__ import annotations

import argparse
from collections.abc import Sequence
import json
import math
from pathlib import Path
from typing import Any


def _clip(p: float, eps: float = 1e-6) -> float:
    return min(1.0 - eps, max(eps, p))


def _ece(probs: list[float], labels: list[int], bins: int = 10) -> float:
    buckets: list[list[tuple[float, int]]] = [[] for _ in range(bins)]
    for p, y in zip(probs, labels, strict=True):
        buckets[min(bins - 1, max(0, int(p * bins)))].append((p, y))
    n = float(len(probs))
    return sum((len(b) / n) * abs(sum(x[0] for x in b) / len(b) - sum(x[1] for x in b) / len(b)) for b in buckets if b)


def _nll(diffs: list[float], labels: list[int], temp: float) -> float:
    total = 0.0
    for d, y in zip(diffs, labels, strict=True):
        z = d / temp
        total += math.log1p(math.exp(-abs(z))) + (max(-z, 0.0) if y == 1 else max(z, 0.0))
    return total / float(len(diffs))


def fit_temperature(obs_path: Path) -> dict[str, Any]:
    diffs: list[float] = []
    labels: list[int] = []
    raw_probs: list[float] = []
    with obs_path.open("r", encoding="utf-8") as fh:
        for raw in fh:
            raw = raw.strip()
            if not raw:
                continue
            row = json.loads(raw)
            if row.get("split") != "cal" or row.get("failed"):
                continue
            p = _clip(float(row["probability"]))
            raw_probs.append(p)
            diffs.append(math.log(p / (1.0 - p)))
            labels.append(1 if row["expected"] else 0)
    if not diffs:
        raise ValueError(f"{obs_path}: no non-failed split=='cal' observations found")

    raw_nll = _nll(diffs, labels, 1.0)
    raw_ece = _ece(raw_probs, labels)

    best_t, best_nll = 1.0, raw_nll
    for i in range(20, 501, 5):
        t = i / 100.0
        v = _nll(diffs, labels, t)
        if v < best_nll:
            best_t, best_nll = t, v
    lo, hi = max(0.10, best_t - 0.10), best_t + 0.10
    for i in range(201):
        t = lo + (hi - lo) * (i / 200.0)
        v = _nll(diffs, labels, t)
        if v < best_nll:
            best_t, best_nll = t, v

    cal_probs = [1.0 / (1.0 + math.exp(-d / best_t)) for d in diffs]
    cal_ece = _ece(cal_probs, labels)
    return {
        "cal_n": len(diffs),
        "raw_nll": round(raw_nll, 5),
        "raw_ece": round(raw_ece, 4),
        "optimal_temp": round(best_t, 4),
        "cal_nll": round(best_nll, 5),
        "cal_ece": round(cal_ece, 4),
    }


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--observations", type=Path, required=True)
    args = parser.parse_args(argv)
    print(json.dumps(fit_temperature(args.observations), indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
