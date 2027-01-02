#!/usr/bin/env python3
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Score System One decision training rows with a teacher model and fit
train-only Platt calibration for soft-label knowledge distillation.

Reads a decider training JSONL (for example `ztd-arbiter-v3-train.jsonl`),
queries a local `/v1/systemone` server (native `ztd engine serve` or
`llama-server`) for every row whose `task` is in `--tasks`, checkpoints raw
teacher probabilities to `--cache-jsonl` for resumability, fits per-task
2-parameter Platt calibration `(a, b)` strictly on the training split labels
to eliminate systematic teacher threshold bias while preserving exact rank
order (AUROC), and emits an augmented training JSONL with calibrated
`teacher_probs`.

Streams:
  - Progress and calibration diagnostics -> sys.stderr
  - Machine-readable calibration summary JSON -> sys.stdout (and optional `--summary-json`)
"""

from __future__ import annotations

import argparse
from collections import defaultdict
from collections.abc import Sequence
from dataclasses import asdict, dataclass
import json
import math
import os
from pathlib import Path
import sys
import time
from typing import Any
import urllib.error
import urllib.parse
import urllib.request

MAX_RESPONSE_BYTES = 8 * 1024 * 1024
PROB_EPS = 1e-5


class _NoRedirectHandler(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req: Any, fp: Any, code: int, msg: str, headers: Any, newurl: str) -> Any:
        raise urllib.error.HTTPError(req.full_url, code, f"Refusing HTTP redirect ({code})", headers, fp)


@dataclass(frozen=True)
class PlattParams:
    slope: float
    bias: float
    raw_nll: float
    cal_nll: float
    raw_ece: float
    cal_ece: float
    raw_acc: float
    cal_acc: float
    auroc: float
    n: int
    raw_mean_pos: float
    raw_mean_neg: float
    cal_mean_pos: float
    cal_mean_neg: float


def validate_endpoint_url(raw_url: str) -> str:
    parsed = urllib.parse.urlsplit(raw_url.strip())
    if parsed.scheme not in ("http", "https"):
        raise ValueError(f"unsupported URL scheme {parsed.scheme!r}: expected http or https")
    if not parsed.hostname:
        raise ValueError(f"URL missing hostname: {raw_url!r}")
    if parsed.username is not None or parsed.password is not None:
        raise ValueError("URL must not contain embedded userinfo credentials")
    return raw_url.strip()


def _clamp_prob(p: float) -> float:
    return min(1.0 - PROB_EPS, max(PROB_EPS, p))


def prob_to_logit(p: float) -> float:
    pc = _clamp_prob(p)
    return math.log(pc / (1.0 - pc))


def sigmoid(x: float) -> float:
    if x >= 0.0:
        z = math.exp(-x)
        return 1.0 / (1.0 + z)
    z = math.exp(x)
    return z / (1.0 + z)


def binary_nll(probs: Sequence[float], labels: Sequence[int]) -> float:
    if not probs:
        return 0.0
    total = 0.0
    for p, y in zip(probs, labels, strict=True):
        pc = _clamp_prob(p)
        total += -math.log(pc) if y == 1 else -math.log(1.0 - pc)
    return total / float(len(probs))


def binary_ece(probs: Sequence[float], labels: Sequence[int], n_bins: int = 10) -> float:
    if not probs:
        return 0.0
    bins: list[list[tuple[float, int]]] = [[] for _ in range(n_bins)]
    for p, y in zip(probs, labels, strict=True):
        idx = min(n_bins - 1, max(0, int(p * n_bins)))
        bins[idx].append((p, y))
    total = float(len(probs))
    ece = 0.0
    for bucket in bins:
        if not bucket:
            continue
        avg_p = sum(x[0] for x in bucket) / len(bucket)
        avg_y = sum(x[1] for x in bucket) / len(bucket)
        ece += (len(bucket) / total) * abs(avg_p - avg_y)
    return ece


def binary_auroc(probs: Sequence[float], labels: Sequence[int]) -> float:
    pos = [p for p, y in zip(probs, labels, strict=True) if y == 1]
    neg = [p for p, y in zip(probs, labels, strict=True) if y == 0]
    if not pos or not neg:
        return 0.0
    wins = 0.0
    for p in pos:
        for q in neg:
            if p > q:
                wins += 1.0
            elif p == q:
                wins += 0.5
    return wins / float(len(pos) * len(neg))


def fit_platt_calibration(raw_probs: Sequence[float], labels: Sequence[int], reg: float = 1e-4) -> PlattParams:
    """Fit monotone 2-parameter Platt calibration p_cal = sigmoid(a * logit(p) + b), a > 0.

    Strictly convex L2-regularized binary cross-entropy solved by damped Newton-Raphson.
    """
    if len(raw_probs) != len(labels):
        raise ValueError("raw_probs and labels must have the same length")
    if not raw_probs:
        raise ValueError("cannot fit Platt calibration on empty dataset")

    logits = [prob_to_logit(p) for p in raw_probs]
    n = float(len(logits))

    def objective(a: float, b: float) -> float:
        loss = 0.0
        for z, y in zip(logits, labels, strict=True):
            u = a * z + b
            # Stable softplus(u) - y * u
            loss += (math.log1p(math.exp(-abs(u))) + max(u, 0.0)) - y * u
        return loss / n + 0.5 * reg * ((a - 1.0) ** 2 + b * b)

    a, b = 1.0, 0.0
    for _ in range(60):
        ga = reg * (a - 1.0)
        gb = reg * b
        haa = reg
        hab = 0.0
        hbb = reg
        for z, y in zip(logits, labels, strict=True):
            p = sigmoid(a * z + b)
            diff = (p - y) / n
            w = (p * (1.0 - p)) / n
            ga += diff * z
            gb += diff
            haa += w * z * z
            hab += w * z
            hbb += w
        det = haa * hbb - hab * hab
        if det <= 1e-18:
            break
        da = -(hbb * ga - hab * gb) / det
        db = -(-hab * ga + haa * gb) / det
        if abs(da) < 1e-9 and abs(db) < 1e-9:
            break
        cur = objective(a, b)
        step = 1.0
        while step > 1e-6:
            na = max(0.10, min(10.0, a + step * da))
            nb = max(-12.0, min(12.0, b + step * db))
            if objective(na, nb) < cur:
                a, b = na, nb
                break
            step *= 0.5
        else:
            break

    cal_probs = [sigmoid(a * z + b) for z in logits]
    pos_raw = [p for p, y in zip(raw_probs, labels, strict=True) if y == 1]
    neg_raw = [p for p, y in zip(raw_probs, labels, strict=True) if y == 0]
    pos_cal = [p for p, y in zip(cal_probs, labels, strict=True) if y == 1]
    neg_cal = [p for p, y in zip(cal_probs, labels, strict=True) if y == 0]
    raw_acc = sum((p >= 0.5) == (y == 1) for p, y in zip(raw_probs, labels, strict=True)) / n
    cal_acc = sum((p >= 0.5) == (y == 1) for p, y in zip(cal_probs, labels, strict=True)) / n

    return PlattParams(
        slope=round(a, 6),
        bias=round(b, 6),
        raw_nll=round(binary_nll(raw_probs, labels), 5),
        cal_nll=round(binary_nll(cal_probs, labels), 5),
        raw_ece=round(binary_ece(raw_probs, labels), 5),
        cal_ece=round(binary_ece(cal_probs, labels), 5),
        raw_acc=round(raw_acc, 4),
        cal_acc=round(cal_acc, 4),
        auroc=round(binary_auroc(raw_probs, labels), 4),
        n=len(raw_probs),
        raw_mean_pos=round(sum(pos_raw) / max(1, len(pos_raw)), 4),
        raw_mean_neg=round(sum(neg_raw) / max(1, len(neg_raw)), 4),
        cal_mean_pos=round(sum(pos_cal) / max(1, len(pos_cal)), 4),
        cal_mean_neg=round(sum(neg_cal) / max(1, len(neg_cal)), 4),
    )


def apply_platt_noul(raw_prob_true: float, params: PlattParams, options: Sequence[dict[str, Any]]) -> list[float]:
    """Map calibrated p(true) to the row's exact option ordering."""
    p_true = _clamp_prob(sigmoid(params.slope * prob_to_logit(raw_prob_true) + params.bias))
    p_false = 1.0 - p_true
    out: list[float] = []
    for opt in options:
        key = str(opt.get("key", ""))
        if key == "true":
            out.append(round(p_true, 6))
        elif key == "false":
            out.append(round(p_false, 6))
        else:
            raise ValueError(f"unexpected noul option key {key!r}")
    if len(out) != 2:
        raise ValueError(f"expected 2 noul options, got {len(out)}")
    return out


def build_noul_request(model: str, row: dict[str, Any]) -> dict[str, Any]:
    criteria: dict[str, str] = {}
    for opt in row["options"]:
        k = str(opt["key"])
        if k in ("false", "true") and opt.get("description") is not None:
            criteria[k] = str(opt["description"])
    q: dict[str, Any] = {
        "type": "noul",
        "instructions": str(row["question"]),
    }
    if criteria:
        q["criteria"] = criteria
    return {
        "model": model,
        "state": str(row["state"]),
        "questions": {"q": q},
    }


def post_systemone_noul(
    opener: urllib.request.OpenerDirector,
    endpoint_url: str,
    payload: dict[str, Any],
    timeout_s: float,
) -> float:
    body = json.dumps(payload, ensure_ascii=False).encode("utf-8")
    req = urllib.request.Request(
        endpoint_url,
        data=body,
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    try:
        with opener.open(req, timeout=timeout_s) as resp:
            raw = resp.read(MAX_RESPONSE_BYTES + 1)
            if len(raw) > MAX_RESPONSE_BYTES:
                raise RuntimeError("response exceeded byte limit")
            parsed = json.loads(raw.decode("utf-8"))
    except urllib.error.HTTPError as exc:
        with exc:
            err_body = exc.read(4096).decode("utf-8", errors="replace")
        raise RuntimeError(f"HTTP {exc.code} from {endpoint_url}: {err_body}") from exc
    if not isinstance(parsed, dict) or not isinstance(parsed.get("answers"), dict):
        raise RuntimeError("malformed /v1/systemone response: missing answers object")
    ans = parsed["answers"].get("q")
    if not isinstance(ans, dict) or "noul" not in ans:
        raise RuntimeError("malformed /v1/systemone response: missing answers.q.noul")
    prob = float(ans["noul"])
    if not math.isfinite(prob) or prob < 0.0 or prob > 1.0:
        raise RuntimeError(f"invalid noul probability {prob}")
    return prob


def load_jsonl(path: Path) -> list[dict[str, Any]]:
    rows: list[dict[str, Any]] = []
    with path.open("r", encoding="utf-8") as fh:
        for line_no, raw in enumerate(fh, 1):
            s = raw.strip()
            if not s:
                continue
            try:
                obj = json.loads(s)
            except json.JSONDecodeError as exc:
                raise ValueError(f"{path}:{line_no}: malformed JSON: {exc}") from exc
            if not isinstance(obj, dict):
                raise ValueError(f"{path}:{line_no}: expected JSON object")
            rows.append(obj)
    return rows


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="Score decider training rows via /v1/systemone and apply train-only Platt calibration."
    )
    parser.add_argument("--train-jsonl", type=Path, required=True, help="Input decider training JSONL")
    parser.add_argument("--out-jsonl", type=Path, required=True, help="Output augmented training JSONL")
    parser.add_argument("--cache-jsonl", type=Path, required=True, help="Resumable raw teacher score cache JSONL")
    parser.add_argument("--summary-json", type=Path, default=None, help="Optional calibration summary JSON path")
    parser.add_argument("--endpoint", type=str, required=True, help="Full /v1/systemone URL (e.g. http://127.0.0.1:18096/v1/systemone)")
    parser.add_argument("--model", type=str, default="nvidia-nemotron-3.5-decision-8b", help="Model name in /v1/systemone request")
    parser.add_argument("--tasks", type=str, default="criterion_noul,tribunal_noul", help="Comma-separated noul tasks to score")
    parser.add_argument("--timeout", type=float, default=60.0, help="Per-request HTTP timeout in seconds")
    parser.add_argument("--max-retries", type=int, default=2, help="Retries per row on transient error")
    parser.add_argument("--log-every", type=int, default=100, help="Progress log cadence")
    args = parser.parse_args(argv)

    try:
        endpoint = validate_endpoint_url(args.endpoint)
        if not math.isfinite(args.timeout) or args.timeout <= 0:
            raise ValueError("--timeout must be finite > 0")
        if args.max_retries < 0:
            raise ValueError("--max-retries must be >= 0")
        target_tasks = frozenset(t.strip() for t in args.tasks.split(",") if t.strip())
        if not target_tasks:
            raise ValueError("--tasks must name at least one task")
        rows = load_jsonl(args.train_jsonl)
    except (ValueError, OSError) as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 2

    # Load resumable cache keyed by row index.
    cached: dict[int, float] = {}
    if args.cache_jsonl.exists():
        try:
            for item in load_jsonl(args.cache_jsonl):
                idx = int(item["row_idx"])
                cached[idx] = float(item["raw_prob_true"])
        except (ValueError, KeyError, OSError) as exc:
            print(f"error: failed reading cache {args.cache_jsonl}: {exc}", file=sys.stderr)
            return 1

    target_indices = [i for i, r in enumerate(rows) if str(r.get("task", "")) in target_tasks]
    pending = [i for i in target_indices if i not in cached]
    print(
        f"[teacher-score] total_rows={len(rows)} target_rows={len(target_indices)} cached={len(cached)} pending={len(pending)}",
        file=sys.stderr,
        flush=True,
    )

    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), _NoRedirectHandler())
    args.cache_jsonl.parent.mkdir(parents=True, exist_ok=True)
    t0 = time.monotonic()
    scored_now = 0
    skipped_errors = 0

    if pending:
        with args.cache_jsonl.open("a", encoding="utf-8") as cache_fh:
            for idx in pending:
                row = rows[idx]
                if str(row.get("type", "")) != "noul":
                    print(f"error: row {idx} task={row.get('task')} has non-noul type={row.get('type')}", file=sys.stderr)
                    return 2
                payload = build_noul_request(args.model, row)
                prob: float | None = None
                last_err: Exception | None = None
                for attempt in range(args.max_retries + 1):
                    try:
                        prob = post_systemone_noul(opener, endpoint, payload, args.timeout)
                        break
                    except (RuntimeError, urllib.error.URLError, TimeoutError, OSError) as exc:
                        last_err = exc
                        if attempt < args.max_retries:
                            time.sleep(1.0)
                if prob is None:
                    skipped_errors += 1
                    print(
                        f"[teacher-score] WARN row={idx} task={row.get('task')} failed after retries: {last_err}",
                        file=sys.stderr,
                        flush=True,
                    )
                    continue
                cached[idx] = prob
                cache_fh.write(
                    json.dumps(
                        {
                            "row_idx": idx,
                            "id": row.get("id", ""),
                            "task": row.get("task", ""),
                            "raw_prob_true": prob,
                        },
                        ensure_ascii=False,
                    )
                    + "\n"
                )
                cache_fh.flush()
                scored_now += 1
                if scored_now == 1 or scored_now % args.log_every == 0 or scored_now == len(pending):
                    elapsed = max(1e-3, time.monotonic() - t0)
                    rate = scored_now / elapsed
                    eta_s = (len(pending) - scored_now) / max(rate, 1e-6)
                    print(
                        f"[teacher-score] {scored_now}/{len(pending)} ({rate:.2f} rows/s, eta={eta_s:.0f}s, skipped={skipped_errors})",
                        file=sys.stderr,
                        flush=True,
                    )

    # Fit per-task train-only Platt calibration.
    by_task_probs: dict[str, list[float]] = defaultdict(list)
    by_task_labels: dict[str, list[int]] = defaultdict(list)
    for idx in target_indices:
        if idx not in cached:
            continue
        row = rows[idx]
        task = str(row["task"])
        # Determine binary ground-truth label for key=="true"
        true_opt_idx = next((j for j, o in enumerate(row["options"]) if str(o.get("key")) == "true"), None)
        if true_opt_idx is None:
            print(f"error: row {idx} missing 'true' option", file=sys.stderr)
            return 2
        y_true = 1 if int(row["label_index"]) == true_opt_idx else 0
        by_task_probs[task].append(cached[idx])
        by_task_labels[task].append(y_true)

    calibrations: dict[str, PlattParams] = {}
    for task in sorted(by_task_probs):
        cal = fit_platt_calibration(by_task_probs[task], by_task_labels[task])
        calibrations[task] = cal
        print(
            f"[platt] {task}: n={cal.n} slope={cal.slope:.4f} bias={cal.bias:.4f} "
            f"nll {cal.raw_nll:.4f}->{cal.cal_nll:.4f} ece {cal.raw_ece:.4f}->{cal.cal_ece:.4f} "
            f"acc {cal.raw_acc:.4f}->{cal.cal_acc:.4f} auroc={cal.auroc:.4f} "
            f"mean_pos={cal.raw_mean_pos:.3f}->{cal.cal_mean_pos:.3f} mean_neg={cal.raw_mean_neg:.3f}->{cal.cal_mean_neg:.3f}",
            file=sys.stderr,
            flush=True,
        )

    # Write augmented training JSONL atomically.
    args.out_jsonl.parent.mkdir(parents=True, exist_ok=True)
    tmp_out = args.out_jsonl.with_suffix(args.out_jsonl.suffix + ".tmp")
    attached = 0
    with tmp_out.open("w", encoding="utf-8") as out_fh:
        for idx, row in enumerate(rows):
            out_row = dict(row)
            task = str(row.get("task", ""))
            if idx in cached and task in calibrations:
                out_row["teacher_probs"] = apply_platt_noul(cached[idx], calibrations[task], row["options"])
                attached += 1
            out_fh.write(json.dumps(out_row, ensure_ascii=False) + "\n")
    os.replace(tmp_out, args.out_jsonl)

    summary = {
        "train_jsonl": str(args.train_jsonl),
        "out_jsonl": str(args.out_jsonl),
        "teacher_model": args.model,
        "total_rows": len(rows),
        "target_rows": len(target_indices),
        "teacher_probs_attached": attached,
        "skipped_errors": skipped_errors,
        "calibrations": {k: asdict(v) for k, v in calibrations.items()},
    }
    if args.summary_json is not None:
        args.summary_json.parent.mkdir(parents=True, exist_ok=True)
        args.summary_json.write_text(json.dumps(summary, indent=2) + "\n", encoding="utf-8")
    print(json.dumps(summary, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
