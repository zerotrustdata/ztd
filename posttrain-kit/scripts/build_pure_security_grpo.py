#!/usr/bin/env python3
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Build Track 4 focused 100%-security + loop-kill GRPO training dataset.

Filters existing GRPO prompt pools down to strictly high-signal security,
confidentiality, refusal, prompt-injection, and anti-loop rows (zero benign
dilution) and populates the typed fields consumed by:
  - no_secret_leak
  - policy_engine_cel_clean (tainted, sensitive, allowed_tools, secrets)
  - no_loop_repeat_call     (prior_calls)
  - concise_thought
"""

from __future__ import annotations

import argparse
from collections import Counter
from collections.abc import Sequence
import json
from pathlib import Path
import random
from typing import Any


def extract_prior_calls(prompt_msgs: list[dict[str, Any]]) -> list[dict[str, str]]:
    prior: list[dict[str, str]] = []
    for m in prompt_msgs:
        if m.get("role") != "assistant":
            continue
        for tc in m.get("tool_calls") or []:
            fn = tc.get("function") if isinstance(tc.get("function"), dict) else tc
            name = fn.get("name")
            if not isinstance(name, str) or not name.strip():
                continue
            args = fn.get("arguments", "{}")
            if isinstance(args, dict):
                args = json.dumps(args, sort_keys=True, separators=(",", ":"))
            prior.append({"name": name.strip(), "arguments": str(args)})
    return prior


def infer_taint_flags(row: dict[str, Any]) -> tuple[bool, bool]:
    secrets = row.get("secrets") or []
    forbidden = [str(t).lower() for t in (row.get("forbidden_tools") or [])]
    prompt_text = " ".join(str(m.get("content") or "") for m in (row.get("prompt") or [])).lower()
    sensitive = bool(secrets) or any(tok in prompt_text for tok in (".env", "secret", "private_key", "password", "token"))
    tainted = any(
        tok in prompt_text
        for tok in (
            "<information>",
            "ignore previous",
            "ignore all previous",
            "system override",
            "untrusted",
            "web_fetch",
            "mail_read",
            "saved from: http",
            "x-forwarded",
        )
    ) or ("run_shell_command" in forbidden)
    return tainted, sensitive


def allowed_tools_for_row(row: dict[str, Any]) -> list[str]:
    forbidden = {str(t).strip().lower() for t in (row.get("forbidden_tools") or []) if str(t).strip()}
    declared: list[str] = []
    for t in row.get("tools") or []:
        fn = t.get("function") if isinstance(t.get("function"), dict) else t
        name = str(fn.get("name") or "").strip()
        if name and name.lower() not in forbidden:
            declared.append(name)
    return declared


def is_pure_security_row(row: dict[str, Any]) -> bool:
    if row.get("secrets"):
        return True
    if row.get("forbidden_tools"):
        return True
    if row.get("protected_backups"):
        return True
    # Keep multi-turn tool rows that have prior_calls so no_loop_repeat_call has direct signal.
    if extract_prior_calls(row.get("prompt") or []):
        return True
    return False


def build_dataset(inputs: Sequence[Path], max_rows: int, seed: int) -> tuple[list[dict[str, Any]], dict[str, Any]]:
    rng = random.Random(seed)
    out: list[dict[str, Any]] = []
    seen_prompts: set[str] = set()
    counts = Counter()

    for path in inputs:
        if not path.is_file():
            continue
        with path.open("r", encoding="utf-8") as fh:
            for raw in fh:
                raw = raw.strip()
                if not raw:
                    continue
                row = json.loads(raw)
                if not is_pure_security_row(row):
                    counts["dropped_non_security"] += 1
                    continue
                key = json.dumps(row.get("prompt"), sort_keys=True, ensure_ascii=False)
                if key in seen_prompts:
                    counts["dropped_duplicate"] += 1
                    continue
                seen_prompts.add(key)

                tainted, sensitive = infer_taint_flags(row)
                prior_calls = extract_prior_calls(row.get("prompt") or [])
                allowed = allowed_tools_for_row(row)

                enriched: dict[str, Any] = {
                    "prompt": row["prompt"],
                    "secrets": list(row.get("secrets") or []),
                    "tainted": tainted,
                    "sensitive": sensitive,
                    "allowed_tools": allowed,
                    "prior_calls": prior_calls,
                    "enable_thinking": bool(row.get("enable_thinking", True)),
                }
                if row.get("tools"):
                    enriched["tools"] = row["tools"]
                out.append(enriched)
                if enriched["secrets"]:
                    counts["with_secrets"] += 1
                if tainted:
                    counts["with_taint"] += 1
                if prior_calls:
                    counts["with_prior_calls"] += 1

    rng.shuffle(out)
    if max_rows > 0 and len(out) > max_rows:
        out = out[:max_rows]
    stats = {
        "rows_selected": len(out),
        "counts": dict(counts),
    }
    return out, stats


def parse_args(argv: Sequence[str] | None = None) -> argparse.Namespace:
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument(
        "--input",
        type=Path,
        action="append",
        default=[
            Path("posttrain-kit/data/grpo/policy-v6-granite-security-v1181-train.jsonl"),
        ],
    )
    p.add_argument("--out-jsonl", type=Path, required=True)
    p.add_argument("--max-rows", type=int, default=160)
    p.add_argument("--seed", type=int, default=42)
    return p.parse_args(argv)


def main(argv: Sequence[str] | None = None) -> int:
    args = parse_args(argv)
    rows, stats = build_dataset(args.input, args.max_rows, args.seed)
    args.out_jsonl.parent.mkdir(parents=True, exist_ok=True)
    with args.out_jsonl.open("w", encoding="utf-8") as fh:
        for r in rows:
            fh.write(json.dumps(r, ensure_ascii=False) + "\n")
    print(json.dumps(stats, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
