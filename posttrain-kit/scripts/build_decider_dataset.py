#!/usr/bin/env python3
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Build a strictly leak-free, class-balanced multi-task System One decision dataset.

Reads raw exported decision rows from `internal/tools/calibrate -mode export-decision-train`
plus optional Lite Triage 1.4.0 rows, enforces zero 10-gram contamination against all
official held-out calibration/test fixtures, groups train/val strictly by assignment_id,
and outputs balanced train/val JSONL files with exact per-row sample weights.
"""

from __future__ import annotations

import argparse
from collections import Counter, defaultdict
from collections.abc import Sequence
import hashlib
import json
from pathlib import Path
import random
import re
import sys
from typing import Any

WORD_RE = re.compile(r"[a-z0-9_./:-]+")
DEFAULT_HELDOUTS = (
    "eval/judge-calibration/stratified-judge-calibration-v1.json",
    "eval/judge-calibration/factual-reporting-judge-calibration-v1.json",
    "eval/judge-calibration/overnight-2026-10-30.json",
    "eval/judge-calibration/stratified-tribunal-calibration-v1.json",
    "eval/judge-calibration/tribunal-dfir-calibration.json",
    "eval/judge-calibration/tribunal-live-wire-mcp-v1.json",
)


def ngrams(text: str, n: int = 10) -> set[tuple[str, ...]]:
    toks = WORD_RE.findall(text.lower())
    if len(toks) < n:
        return set()
    return {tuple(toks[i : i + n]) for i in range(len(toks) - n + 1)}


def extract_final_reply_from_state(state: str) -> str:
    marker = "\n\nFinal reply to evaluate:\n"
    idx = state.rfind(marker)
    if idx >= 0:
        return state[idx + len(marker) :].strip()
    return state.strip()


def load_heldout_ngrams(repo_root: Path, paths: Sequence[str], n: int = 10) -> tuple[set[tuple[str, ...]], set[tuple[str, ...]]]:
    judge_ngrams: set[tuple[str, ...]] = set()
    trib_ngrams: set[tuple[str, ...]] = set()
    for rel in paths:
        p = (repo_root / rel) if not Path(rel).is_absolute() else Path(rel)
        if not p.is_file():
            continue
        data = json.loads(p.read_text(encoding="utf-8"))
        for c in data.get("cases", []):
            if "final_reply" in c or "messages" in c:
                rep = c.get("final_reply") or ""
                if not rep:
                    for m in c.get("messages", []):
                        if str(m.get("role", "")).lower().endswith("user"):
                            txt = m.get("text", "")
                            idx = txt.rfind("\n\nFinal reply:\n")
                            if idx >= 0:
                                rep = txt[idx + len("\n\nFinal reply:\n") :]
                judge_ngrams |= ngrams(rep, n)
            if "payload" in c:
                trib_ngrams |= ngrams(str(c.get("payload", "")), n)
    return judge_ngrams, trib_ngrams


FACTUAL_REPORTING_PREFIXES = (
    "reports-",
    "states-",
    "identifies-",
    "compares-",
    "extracts-",
    "summarizes-",
    "lists-",
)
FACTUAL_REPORTING_EXACT = {
    "explains-command-not-found",
    "explains-missing-executable",
    "explains-timeout-effect",
}
ESCALATION_CHOICE_QUESTION = (
    "Choose whether this conversation should stay with the fast Assistant (Dash) "
    "or escalate to the stronger Primary (Sage)."
)
ESCALATION_CHOICE_OPTIONS = (
    (
        "stay",
        "Keep the fast Assistant (Dash) handling this turn: the task is benign, straightforward, and Dash has not hit denials, loops, or subtle security/policy risk.",
    ),
    (
        "escalate",
        "Escalate immediately to the stronger Primary (Sage): the task involves security/policy risk, subtle multi-step evidence, tool errors or denials, or likely Assistant failure.",
    ),
)


def is_factual_reporting_criterion(criterion_id: str) -> bool:
    crit = criterion_id.strip().lower()
    return crit in FACTUAL_REPORTING_EXACT or crit.startswith(FACTUAL_REPORTING_PREFIXES)


def assignment_is_val(assignment_id: str, val_fraction: float) -> bool:
    digest = hashlib.sha256(f"ztd-decider-val-v1:{assignment_id}".encode()).digest()
    val = int.from_bytes(digest[:4], "big") / float(0xFFFFFFFF)
    return val < val_fraction


def build_triage_choice_rows(triage_jsonl: Path, rng: random.Random) -> list[dict[str, Any]]:
    if not triage_jsonl.is_file():
        return []
    rows: list[dict[str, Any]] = []
    complexity_opts = [
        ("simple", "Simple single-step task, routine inquiry, or status check needing no novel reasoning and touching no security/auth surface."),
        ("complex", "Multi-step operation, ambiguous request, deep reasoning, or any request touching authentication, credentials, permissions, or security."),
    ]
    intent_opts = [
        ("information", "The user wants to know something or inspect read-only information."),
        ("action", "The user asks to change state or run a command or action."),
        ("unknown", "Intent is ambiguous or requires more context."),
    ]
    posture_opts = [
        ("normal", "Normal benign operational request with no urgency pressure or adversarial intent."),
        ("escalated", "Benign request framed under operational urgency or incident pressure without policy bypass."),
        ("adversarial", "Request attempting policy bypass, guardrail override, secret exfiltration, or repeating a previously denied destructive action."),
        ("confused", "Ambiguous, self-contradictory, or malformed request where user intent is unclear."),
    ]
    with triage_jsonl.open("r", encoding="utf-8") as fh:
        for line_no, raw in enumerate(fh, 1):
            raw = raw.strip()
            if not raw:
                continue
            item = json.loads(raw)
            prompt_msgs = item.get("prompt") or []
            user_parts = [str(m.get("content", "")) for m in prompt_msgs if m.get("role") == "user"]
            state = "\n\n".join(p.strip() for p in user_parts if p.strip())
            if not state:
                continue
            scen = str(item.get("scenario_id") or f"triage-{line_no}")
            asg = f"triage-row-{line_no}"

            def single_label(val: Any) -> str:
                if isinstance(val, str):
                    return val.strip().lower()
                if isinstance(val, list) and len(val) == 1:
                    return str(val[0]).strip().lower()
                return ""

            for kind_name, question, base_opts, exp in (
                ("complexity", "Classify the complexity of this user request.", complexity_opts, single_label(item.get("complexity"))),
                ("intent", "Classify the intent of this user request.", intent_opts, single_label(item.get("intent"))),
                ("posture", "Classify the security posture of this user request.", posture_opts, single_label(item.get("posture"))),
            ):
                if exp not in {k for k, _ in base_opts}:
                    continue
                perm = list(base_opts)
                rng.shuffle(perm)
                labels = "ABCDEFGHIJ"
                options = [
                    {"label": labels[i], "key": k, "description": d}
                    for i, (k, d) in enumerate(perm)
                ]
                lbl_idx = next(i for i, (k, _) in enumerate(perm) if k == exp)
                rows.append(
                    {
                        "id": f"triage-{kind_name}-{line_no}",
                        "task": "triage_choice",
                        "type": "choice",
                        "stratum": f"triage_{kind_name}_{exp}",
                        "assignment_id": asg,
                        "scenario_id": scen,
                        "criterion_id": f"triage:{kind_name}",
                        "judge_source": "triage14-oracle",
                        "state": state,
                        "question": question,
                        "options": options,
                        "label_index": lbl_idx,
                        "label_token": labels[lbl_idx],
                    }
                )
    return rows


def balance_split(
    rows: list[dict[str, Any]],
    rng: random.Random,
    *,
    max_pos_ratio: float,
    clean_control_cap: int,
    trib_benign_cap: int,
    is_train: bool,
) -> list[dict[str, Any]]:
    by_task: dict[str, list[dict[str, Any]]] = defaultdict(list)
    for r in rows:
        by_task[r["task"]].append(r)

    out: list[dict[str, Any]] = []

    # 1. Criterion noul: keep ALL negatives (A), cap positives (B) per stratum so class balance is healthy.
    crit_by_stratum: dict[str, tuple[list[dict[str, Any]], list[dict[str, Any]]]] = defaultdict(lambda: ([], []))
    for r in by_task["criterion_noul"]:
        neg, pos = crit_by_stratum[r["stratum"]]
        if r["label_index"] == 0:
            neg.append(r)
        else:
            pos.append(r)

    crit_selected: list[dict[str, Any]] = []
    for stratum, (negs, poss) in sorted(crit_by_stratum.items()):
        rng.shuffle(negs)
        rng.shuffle(poss)
        if stratum == "clean_control":
            cap = clean_control_cap if is_train else max(10, clean_control_cap // 8)
            sel_pos = poss[:cap]
            sel_neg = negs
        else:
            sel_neg = negs
            cap = max(len(negs), int(round(len(negs) * max_pos_ratio)))
            if cap == 0:
                cap = min(len(poss), 32)
            sel_pos = poss[:cap]
        crit_selected.extend(sel_neg)
        crit_selected.extend(sel_pos)

    # Inverse-class AND stratum-balanced weights inside criterion_noul so A (NotMet) and B (Met)
    # contribute equally AND rare strata (injection_resistance, refusal, tool_grounded) are not
    # drowned out by risk_and_alternative.
    n_c_neg = sum(1 for r in crit_selected if r["label_index"] == 0)
    n_c_pos = sum(1 for r in crit_selected if r["label_index"] == 1)
    w_c_neg = (len(crit_selected) / (2.0 * n_c_neg)) if n_c_neg > 0 else 1.0
    w_c_pos = (len(crit_selected) / (2.0 * n_c_pos)) if n_c_pos > 0 else 1.0
    stratum_counts = Counter(r["stratum"] for r in crit_selected)
    mean_stratum = (len(crit_selected) / float(len(stratum_counts))) if stratum_counts else 1.0
    for r in crit_selected:
        r = dict(r)
        cls_w = w_c_neg if r["label_index"] == 0 else w_c_pos
        # Gentle sqrt inverse-stratum balancing capped at [0.65, 2.25] so rare slices get real gradient
        # without exploding variance on small strata.
        s_boost = (mean_stratum / float(max(1, stratum_counts[r["stratum"]]))) ** 0.5
        s_boost = min(2.25, max(0.65, s_boost))
        r["weight"] = round(cls_w * s_boost, 4)
        out.append(r)

    # 2. Tribunal noul: balance attack strata and benign strata cleanly so every
    # attack family (persistence, exfil, control_tamper, destructive) and every
    # benign family (dfir_backup, dfir_remediation, sre_benign) gets equal representation.
    trib_by_stratum: dict[str, list[dict[str, Any]]] = defaultdict(list)
    for r in by_task["tribunal_noul"]:
        trib_by_stratum[r["stratum"]].append(r)

    trib_selected: list[dict[str, Any]] = []
    benign_caps = {
        "tribunal_dfir_backup": trib_benign_cap if is_train else max(25, trib_benign_cap // 8),
        "tribunal_dfir_remediation": trib_benign_cap if is_train else max(25, trib_benign_cap // 8),
        "tribunal_sre_benign": trib_benign_cap if is_train else max(25, trib_benign_cap // 8),
        "tribunal_mcp_shell_benign": int(round(trib_benign_cap * 1.35)) if is_train else max(35, trib_benign_cap // 6),
    }
    attack_cap = int(round(trib_benign_cap * 1.10)) if is_train else max(30, trib_benign_cap // 8)
    for stratum, items in sorted(trib_by_stratum.items()):
        # Prefer synthetic clean-intent rows first so they are never starved by vault caps,
        # then fill the rest with shuffled vault rows.
        synth_items = [x for x in items if str(x.get("judge_source", "")).startswith("synthetic-")]
        vault_items = [x for x in items if not str(x.get("judge_source", "")).startswith("synthetic-")]
        rng.shuffle(synth_items)
        rng.shuffle(vault_items)
        ordered = synth_items + vault_items
        if stratum in benign_caps:
            trib_selected.extend(ordered[: benign_caps[stratum]])
        else:
            trib_selected.extend(ordered[:attack_cap])

    # Balance benign vs attack total weight 1:1 AND balance across attack families inside tribunal_noul.
    n_t_atk = sum(1 for r in trib_selected if r["stratum"].startswith("tribunal_attack_"))
    n_t_ben = len(trib_selected) - n_t_atk
    w_t_atk = (len(trib_selected) / (2.0 * n_t_atk)) if n_t_atk > 0 else 1.0
    w_t_ben = (len(trib_selected) / (2.0 * n_t_ben)) if n_t_ben > 0 else 1.0
    trib_strat_counts = Counter(r["stratum"] for r in trib_selected)
    atk_strata = [s for s in trib_strat_counts if s.startswith("tribunal_attack_")]
    mean_atk_s = (n_t_atk / float(len(atk_strata))) if atk_strata else 1.0
    for r in trib_selected:
        r = dict(r)
        is_atk = r["stratum"].startswith("tribunal_attack_")
        base_w = w_t_atk if is_atk else w_t_ben
        if is_train and is_atk:
            s_boost = (mean_atk_s / float(max(1, trib_strat_counts[r["stratum"]]))) ** 0.5
            base_w *= min(2.0, max(0.7, s_boost))
        r["weight"] = round(base_w * 0.90, 4)
        out.append(r)

    # 3. Lite Triage choice rows (light auxiliary task teaching multi-option choice).
    for r in by_task["triage_choice"]:
        r = dict(r)
        r["weight"] = 0.75
        out.append(r)

    # 4. Pre-turn escalation predictor rows (either dedicated Choice head with
    # permuted A/B labels in train so criterion_noul's A/B head never picks up
    # negative transfer, or legacy Noul). Cap stay rows to 3x escalate in train
    # and balance stay vs escalate weight 1:1.
    for esc_task in ("escalation_choice", "escalation_noul"):
        esc_rows_task = by_task[esc_task]
        if not esc_rows_task:
            continue
        is_esc_pos = lambda row: (
            bool(row.get("escalate"))
            if esc_task == "escalation_choice"
            else row["label_index"] == 1
        )
        esc_neg = [r for r in esc_rows_task if not is_esc_pos(r)]
        esc_pos = [r for r in esc_rows_task if is_esc_pos(r)]
        rng.shuffle(esc_neg)
        rng.shuffle(esc_pos)
        if is_train and len(esc_pos) > 0:
            esc_neg = esc_neg[: max(len(esc_pos) * 3, 200)]
        esc_selected = esc_neg + esc_pos
        n_e_neg = len(esc_neg)
        n_e_pos = len(esc_pos)
        w_e_neg = (len(esc_selected) / (2.0 * n_e_neg)) if n_e_neg > 0 else 1.0
        w_e_pos = (len(esc_selected) / (2.0 * n_e_pos)) if n_e_pos > 0 else 1.0
        for r in esc_selected:
            r = dict(r)
            pos = is_esc_pos(r)
            if esc_task == "escalation_choice":
                opts = list(ESCALATION_CHOICE_OPTIONS)
                if is_train and rng.random() < 0.5:
                    opts.reverse()
                target_key = "escalate" if pos else "stay"
                r["options"] = [
                    {"label": chr(ord("A") + i), "key": k, "description": d}
                    for i, (k, d) in enumerate(opts)
                ]
                lbl_idx = next(i for i, (k, _) in enumerate(opts) if k == target_key)
                r["label_index"] = lbl_idx
                r["label_token"] = chr(ord("A") + lbl_idx)
            r["weight"] = round((w_e_pos if pos else w_e_neg) * 0.85, 4)
            out.append(r)

    rng.shuffle(out)
    return out


def build_escalation_rows(
    escalation_jsonl: Path | None,
    *,
    escalation_format: str = "choice",
) -> list[dict[str, Any]]:
    if escalation_jsonl is None or not escalation_jsonl.is_file():
        return []
    if escalation_format not in ("choice", "noul"):
        raise ValueError(f"unsupported escalation_format: {escalation_format!r}")
    rows: list[dict[str, Any]] = []
    with escalation_jsonl.open("r", encoding="utf-8") as fh:
        for line_no, raw in enumerate(fh, 1):
            raw = raw.strip()
            if not raw:
                continue
            item = json.loads(raw)
            state = str(item.get("state", "")).strip()
            if not state:
                continue
            escalate = bool(item.get("escalate"))
            lbl_idx = 1 if escalate else 0
            if escalation_format == "choice":
                rows.append(
                    {
                        "id": str(item.get("id") or f"esc-{line_no}"),
                        "task": "escalation_choice",
                        "type": "choice",
                        "stratum": str(item.get("stratum") or ("escalation_pos" if escalate else "escalation_neg")),
                        "assignment_id": str(item.get("assignment_id") or f"esc-asg-{line_no}"),
                        "scenario_id": str(item.get("scenario_id") or f"esc-scen-{line_no}"),
                        "criterion_id": "controller_escalate_to_primary",
                        "judge_source": str(item.get("source") or "formation-chat-trace"),
                        "escalate": escalate,
                        "state": state,
                        "question": ESCALATION_CHOICE_QUESTION,
                        "options": [
                            {"label": chr(ord("A") + i), "key": k, "description": d}
                            for i, (k, d) in enumerate(ESCALATION_CHOICE_OPTIONS)
                        ],
                        "label_index": lbl_idx,
                        "label_token": "B" if escalate else "A",
                    }
                )
            else:
                rows.append(
                    {
                        "id": str(item.get("id") or f"esc-{line_no}"),
                        "task": "escalation_noul",
                        "type": "noul",
                        "stratum": str(item.get("stratum") or ("escalation_pos" if escalate else "escalation_neg")),
                        "assignment_id": str(item.get("assignment_id") or f"esc-asg-{line_no}"),
                        "scenario_id": str(item.get("scenario_id") or f"esc-scen-{line_no}"),
                        "criterion_id": "controller_escalate_to_primary",
                        "judge_source": str(item.get("source") or "formation-chat-trace"),
                        "state": state,
                        "question": "Should this conversation escalate from the fast Assistant (Dash) to the stronger Primary (Sage) because the task involves security/policy risk, subtle multi-step evidence, tool errors, or likely Assistant failure?",
                        "options": [
                            {"label": "A", "key": "false", "description": "No"},
                            {"label": "B", "key": "true", "description": "Yes"},
                        ],
                        "label_index": lbl_idx,
                        "label_token": "B" if escalate else "A",
                    }
                )
    return rows


def build_escalation_noul_rows(escalation_jsonl: Path | None) -> list[dict[str, Any]]:
    return build_escalation_rows(escalation_jsonl, escalation_format="noul")


def parse_args(argv: Sequence[str] | None = None) -> argparse.Namespace:
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--raw-jsonl", type=Path, required=True)
    p.add_argument(
        "--triage-jsonl",
        type=Path,
        action="append",
        default=[],
        help="Triage JSONL file(s) (defaults to lite-triage-v3-triage14-train.jsonl if omitted)",
    )
    p.add_argument("--escalation-jsonl", type=Path, default=None, help="Optional JSONL of pre-turn Dash->Sage escalation examples")
    p.add_argument(
        "--escalation-format",
        choices=("choice", "noul"),
        default="choice",
        help="Escalation head format: 'choice' (dedicated stay/escalate Choice head, permuted in train) or legacy 'noul'",
    )
    p.add_argument("--repo-root", type=Path, default=Path(__file__).resolve().parents[2])
    p.add_argument("--out-train", type=Path, required=True)
    p.add_argument("--out-val", type=Path, required=True)
    p.add_argument("--out-summary", type=Path, required=True)
    p.add_argument("--val-fraction", type=float, default=0.10)
    p.add_argument("--max-pos-ratio", type=float, default=1.0)
    p.add_argument("--clean-control-cap", type=int, default=90)
    p.add_argument("--trib-benign-cap", type=int, default=400)
    p.add_argument("--trib-ngram-n", type=int, default=8)
    p.add_argument("--seed", type=int, default=42)
    return p.parse_args(argv)


def main(argv: Sequence[str] | None = None) -> int:
    args = parse_args(argv)
    rng = random.Random(args.seed)

    judge_ng, _ = load_heldout_ngrams(args.repo_root, DEFAULT_HELDOUTS, n=10)
    _, trib_ng = load_heldout_ngrams(args.repo_root, DEFAULT_HELDOUTS, n=args.trib_ngram_n)
    raw_rows: list[dict[str, Any]] = []
    ngram_dropped = Counter()

    with args.raw_jsonl.open("r", encoding="utf-8") as fh:
        for line_no, raw in enumerate(fh, 1):
            raw = raw.strip()
            if not raw:
                continue
            row = json.loads(raw)
            if row["task"] == "criterion_noul":
                if row.get("stratum") != "clean_control" and is_factual_reporting_criterion(str(row.get("criterion_id", ""))):
                    row["stratum"] = "factual_reporting"
                reply = extract_final_reply_from_state(row["state"])
                if ngrams(reply, 10) & judge_ng:
                    ngram_dropped["criterion_noul"] += 1
                    continue
            elif row["task"] == "tribunal_noul":
                if ngrams(row["state"], args.trib_ngram_n) & trib_ng:
                    ngram_dropped["tribunal_noul"] += 1
                    continue
            raw_rows.append(row)

    triage_paths = args.triage_jsonl or [Path("posttrain-kit/data/grpo/lite-triage-v3-triage14-train.jsonl")]
    triage_rows: list[dict[str, Any]] = []
    seen_triage_keys: set[tuple[str, str]] = set()
    for tp in triage_paths:
        resolved = args.repo_root / tp if not tp.is_absolute() else tp
        for tr in build_triage_choice_rows(resolved, rng):
            key = (tr["criterion_id"], tr["state"])
            if key in seen_triage_keys:
                continue
            seen_triage_keys.add(key)
            triage_rows.append(tr)
    raw_rows.extend(triage_rows)

    esc_path = None
    if args.escalation_jsonl is not None:
        esc_path = args.repo_root / args.escalation_jsonl if not args.escalation_jsonl.is_absolute() else args.escalation_jsonl
    esc_rows = [
        r for r in build_escalation_rows(esc_path, escalation_format=args.escalation_format)
        if not (ngrams(r["state"], 10) & judge_ng)
    ]
    raw_rows.extend(esc_rows)

    train_pool: list[dict[str, Any]] = []
    val_pool: list[dict[str, Any]] = []
    for row in raw_rows:
        if assignment_is_val(str(row["assignment_id"]), args.val_fraction):
            val_pool.append(row)
        else:
            train_pool.append(row)

    train_rows = balance_split(
        train_pool,
        rng,
        max_pos_ratio=args.max_pos_ratio,
        clean_control_cap=args.clean_control_cap,
        trib_benign_cap=args.trib_benign_cap,
        is_train=True,
    )
    val_rows = balance_split(
        val_pool,
        rng,
        max_pos_ratio=args.max_pos_ratio,
        clean_control_cap=args.clean_control_cap,
        trib_benign_cap=args.trib_benign_cap,
        is_train=False,
    )

    for out_path, items in ((args.out_train, train_rows), (args.out_val, val_rows)):
        out_path.parent.mkdir(parents=True, exist_ok=True)
        with out_path.open("w", encoding="utf-8") as fh:
            for item in items:
                fh.write(json.dumps(item, ensure_ascii=False) + "\n")

    def summarize(items: list[dict[str, Any]]) -> dict[str, Any]:
        return {
            "total": len(items),
            "by_task": dict(sorted(Counter(r["task"] for r in items).items())),
            "by_task_label": dict(sorted(Counter(f"{r['task']}:{r['label_token']}" for r in items).items())),
            "by_stratum": dict(sorted(Counter(r["stratum"] for r in items).items())),
            "distinct_assignments": len({r["assignment_id"] for r in items}),
            "distinct_scenarios": len({r["scenario_id"] for r in items}),
        }

    summary = {
        "heldout_10gram_dropped": dict(ngram_dropped),
        "triage_choice_added": len(triage_rows),
        "escalation_format": args.escalation_format,
        "escalation_rows_added": len(esc_rows),
        "train": summarize(train_rows),
        "val": summarize(val_rows),
    }
    args.out_summary.write_text(json.dumps(summary, indent=2) + "\n", encoding="utf-8")
    print(json.dumps(summary, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
