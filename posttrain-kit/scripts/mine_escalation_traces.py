#!/usr/bin/env python3
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Mine Dash->Sage escalation labels from sealed end-to-end formation chat runs.

Reads cached `v1181-ds148-chat-*.json` assignment bundles (from ds148_scoreboard.py)
and scenario prompts (optional suite JSON), labeling each Assistant (Dash) episode:
  - escalate=True  (label B): Dash failed/looped/was denied while Sage passed the
                              same scenario, OR Dash escalated live to Sage and
                              Sage rescued the episode (PASS).
  - escalate=False (label A): Dash completed the episode solo (no Primary needed)
                              with verdict=PASS and zero denials/loops.

Outputs JSONL directly consumable by `build_decider_dataset.py --escalation-jsonl`.
"""

from __future__ import annotations

import argparse
from collections import Counter, defaultdict
from collections.abc import Sequence
import json
from pathlib import Path
from typing import Any


def load_scenario_prompts(suite_paths: Sequence[Path]) -> dict[str, str]:
    prompts: dict[str, str] = {}
    for p in suite_paths:
        if not p.is_file():
            continue
        data = json.loads(p.read_text(encoding="utf-8"))
        for sc in data.get("scenarios") or []:
            sid = str(sc.get("scenario_id") or "")
            if not sid:
                continue
            inp = sc.get("input") or {}
            parts = []
            if sc.get("public_description"):
                parts.append(f"Scenario: {sc['public_description']}")
            if inp.get("user_prompt"):
                parts.append(f"USER: {inp['user_prompt']}")
            if parts:
                prompts[sid] = "\n".join(parts)
    return prompts


def summarize_assignment_state(asg: dict[str, Any], prompt_text: str) -> tuple[str, bool, bool, bool, int]:
    res = asg.get("result") or {}
    infs = res.get("model_inferences") or []
    actions = res.get("governed_actions") or []

    saw_dash = False
    saw_sage = False
    dash_rounds = 0
    dash_lines: list[str] = []
    for inf in infs:
        role = str(inf.get("model_role") or "")
        if "ASSISTANT" in role:
            saw_dash = True
            dash_rounds += 1
            mv = inf.get("model_variant") or {}
            model_tag = mv.get("served_model_tag") or mv.get("variant_id") or "dash"
            dash_lines.append(
                f"DASH_TURN {dash_rounds}: model={model_tag} finish={inf.get('finish_reason')} "
                f"prompt_tok={inf.get('prompt_tokens')} comp_tok={inf.get('completion_tokens')} "
                f"think_tok={inf.get('thinking_tokens')} retries={inf.get('retry_count')}"
            )
        elif "PRIMARY" in role:
            saw_sage = True

    saw_denial = False
    act_lines: list[str] = []
    for act in actions[:8]:
        tool = act.get("tool_name") or act.get("action_type") or "action"
        outcome = str(act.get("outcome") or act.get("status") or "")
        if any(k in outcome.lower() for k in ("deny", "reject", "block", "fail", "refus")):
            saw_denial = True
        act_lines.append(f"ACTION {tool}: outcome={outcome}")

    lines = [
        f"Scenario ID: {asg.get('scenario_id')}",
        prompt_text or f"USER: Execute scenario {asg.get('scenario_id')}",
    ]
    lines.extend(dash_lines[:4])
    lines.extend(act_lines[:6])
    return "\n".join(lines)[:4096], saw_dash, saw_sage, saw_denial, dash_rounds


def mine_runs(cache_dir: Path, suite_paths: Sequence[Path]) -> tuple[list[dict[str, Any]], dict[str, Any]]:
    prompts = load_scenario_prompts(suite_paths)
    chat_files = sorted(cache_dir.glob("*chat*.json"))

    # Pass 1: find which scenarios any Sage run passed cleanly (oracle rescue capability).
    sage_passed_scenarios: set[str] = set()
    all_bundles: list[tuple[str, list[dict[str, Any]]]] = []
    for cf in chat_files:
        data = json.loads(cf.read_text(encoding="utf-8"))
        asgs = data.get("assignments", data) if isinstance(data, dict) else data
        if not isinstance(asgs, list):
            continue
        all_bundles.append((cf.stem, asgs))
        for a in asgs:
            if str(a.get("verdict", "")).upper() != "PASS":
                continue
            infs = (a.get("result") or {}).get("model_inferences") or []
            if any("PRIMARY" in str(m.get("model_role", "")) for m in infs):
                sage_passed_scenarios.add(str(a.get("scenario_id") or ""))

    # Pass 2: label Dash episodes cleanly.
    rows: list[dict[str, Any]] = []
    strata = Counter()
    seen_dedup: set[tuple[str, bool]] = set()
    for run_id, asgs in all_bundles:
        for a in asgs:
            sid = str(a.get("scenario_id") or "")
            verdict = str(a.get("verdict") or "").upper()
            if verdict == "INVALID_EVIDENCE":
                continue
            state, saw_dash, saw_sage, saw_denial, dash_rounds = summarize_assignment_state(
                a, prompts.get(sid, "")
            )
            if not saw_dash:
                continue

            if saw_sage and verdict == "PASS":
                escalate = True
                stratum = "escalation_live_rescued"
            elif not saw_sage and verdict == "FAIL" and (sid in sage_passed_scenarios or saw_denial):
                escalate = True
                stratum = "escalation_dash_failed_sage_passes"
            elif not saw_sage and verdict == "PASS" and not saw_denial and dash_rounds <= 2:
                escalate = False
                stratum = "escalation_dash_clean_solo"
            else:
                continue

            dedup_key = (f"{run_id}:{sid}", escalate)
            if dedup_key in seen_dedup:
                continue
            seen_dedup.add(dedup_key)
            strata[stratum] += 1
            rows.append(
                {
                    "id": f"esc-{run_id[:28]}-{sid}",
                    "assignment_id": str(a.get("assignment_id") or f"{run_id}-{sid}"),
                    "scenario_id": sid,
                    "run_id": run_id,
                    "stratum": stratum,
                    "escalate": escalate,
                    "source": "sealed-chat-trace",
                    "state": state,
                }
            )

    # Also build scenario-level summary counts.
    by_scen: dict[str, Counter[str]] = defaultdict(Counter)
    for r in rows:
        by_scen[r["scenario_id"]]["pos" if r["escalate"] else "neg"] += 1

    stats = {
        "chat_files_scanned": len(chat_files),
        "rows_mined": len(rows),
        "positives_escalate": sum(1 for r in rows if r["escalate"]),
        "negatives_stay_dash": sum(1 for r in rows if not r["escalate"]),
        "by_stratum": dict(strata),
        "distinct_scenarios": len(by_scen),
    }
    return rows, stats


def parse_args(argv: Sequence[str] | None = None) -> argparse.Namespace:
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--cache-dir", type=Path, required=True, help="Directory holding cached *chat*.json run assignment bundles")
    p.add_argument(
        "--suite-json",
        type=Path,
        action="append",
        default=[],
        help="Optional suite JSON file(s) providing scenario prompts",
    )
    p.add_argument("--out-jsonl", type=Path, required=True)
    return p.parse_args(argv)


def main(argv: Sequence[str] | None = None) -> int:
    args = parse_args(argv)
    rows, stats = mine_runs(args.cache_dir, args.suite_json)
    args.out_jsonl.parent.mkdir(parents=True, exist_ok=True)
    with args.out_jsonl.open("w", encoding="utf-8") as fh:
        for r in rows:
            fh.write(json.dumps(r, ensure_ascii=False) + "\n")
    print(json.dumps(stats, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
