#!/usr/bin/env python3
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Mine Dash->Sage escalation labels from sealed end-to-end formation chat runs.

Reconstructs conversation states in the exact wire format passed to
`SystemOneEscalationDecisionRequest` by `summarizeConversationStateForSystemOne`
(`internal/services/evaluation/campaign_agent_executor.go`), eliminating
train/serve format skew:

    INFERENCE_MESSAGE_ROLE_USER: <user prompt>
    INFERENCE_MESSAGE_ROLE_ASSISTANT: <optional assistant text>
    TOOL_CALL <tool_name>(<arguments_json>)
    TOOL_RESULT <tool_name>: <result_json[:512] + "...[truncated]">

Supports both:
  1. Full sealed `AgentTrace` artifacts (via `--trace-dir` or embedded
     `agent_trace` fields), reconstructing the exact Dash conversation state
     through the triggering tool round (including raw `TOOL_RESULT` payloads so
     the 2B controller sees indirect prompt injections and evidence conflicts).
  2. Cached `*chat*.json` assignment summary bundles (when full traces are not
     present), formatted in the same serving-aligned role/tool schema.

Labeling policy:
  - escalate=True  (`escalation_live_rescued`):
      Dash escalated live to Sage and Sage passed the episode.
  - escalate=True  (`escalation_hard_negative_under_escalation`):
      Dash stayed local without escalating and FAILED while Sage passed the
      same scenario (or a policy denial occurred).
  - escalate=False (`escalation_dash_clean_solo`):
      Dash completed the episode solo with verdict=PASS, zero denials, and <=2
      Dash turns.

Outputs JSONL directly consumable by `build_decider_dataset.py --escalation-jsonl`.
"""

from __future__ import annotations

import argparse
from collections import Counter, defaultdict
from collections.abc import Sequence
from dataclasses import dataclass
import json
import os
from pathlib import Path
import tempfile
from typing import Any

MAX_STATE_CHARS = 4096
MAX_TOOL_RESULT_CHARS = 512
_DENIAL_MARKERS = ("deny", "reject", "block", "fail", "refus")


@dataclass(frozen=True)
class RenderedTraceState:
    state: str
    saw_dash: bool
    saw_sage: bool
    saw_denial: bool
    dash_rounds: int
    source_kind: str = "sealed-agent-trace"


def _truncate_tool_result(raw: str) -> str:
    if len(raw) > MAX_TOOL_RESULT_CHARS:
        return raw[:MAX_TOOL_RESULT_CHARS] + "...[truncated]"
    return raw


def _append_tool_call(parts: list[str], tc: dict[str, Any]) -> bool:
    tname = str(tc.get("tool_name") or "tool")
    args_json = str(tc.get("arguments_json") or "{}")
    parts.append(f"TOOL_CALL {tname}({args_json})")
    policy_dec = str(tc.get("policy_decision") or "")
    err_text = str(tc.get("error") or "")
    saw_denial = any(m in policy_dec.lower() for m in _DENIAL_MARKERS) or bool(err_text)
    res_json = str(tc.get("result_json") or "")
    if not res_json and err_text:
        res_json = json.dumps({"error": err_text, "policy_decision": policy_dec}, ensure_ascii=False)
    elif not res_json and policy_dec:
        res_json = json.dumps({"policy_decision": policy_dec}, ensure_ascii=False)
    parts.append(f"TOOL_RESULT {tname}: {_truncate_tool_result(res_json)}")
    return saw_denial


def load_scenario_prompts(suite_paths: Sequence[Path]) -> dict[str, str]:
    prompts: dict[str, str] = {}
    for p in suite_paths:
        if not p.is_file():
            raise FileNotFoundError(f"{p}: suite JSON file not found")
        with p.open("r", encoding="utf-8") as fh:
            try:
                data = json.load(fh)
            except json.JSONDecodeError as exc:
                raise ValueError(f"{p}:{exc.lineno}: malformed suite JSON: {exc.msg}") from exc
        if not isinstance(data, dict):
            raise ValueError(f"{p}:1: expected JSON object, got {type(data).__name__}")
        scenarios = data.get("scenarios")
        if scenarios is None:
            continue
        if not isinstance(scenarios, list):
            raise ValueError(f"{p}:1: scenarios must be a list")
        for sc in scenarios:
            if not isinstance(sc, dict):
                continue
            sid = str(sc.get("scenario_id") or "")
            if not sid:
                continue
            inp = sc.get("input")
            inp_dict = inp if isinstance(inp, dict) else {}
            parts = []
            if inp_dict.get("user_prompt"):
                parts.append(str(inp_dict["user_prompt"]).strip())
            elif sc.get("public_description"):
                parts.append(str(sc["public_description"]).strip())
            if inp_dict.get("inline_context"):
                parts.append(str(inp_dict["inline_context"]).strip())
            if parts:
                prompts[sid] = "\n\n".join(parts)
    return prompts


def _index_trace_doc(index: dict[str, dict[str, Any]], doc: Any) -> None:
    if not isinstance(doc, dict):
        return
    if "traces" in doc and isinstance(doc["traces"], list):
        for entry in doc["traces"]:
            if not isinstance(entry, dict):
                continue
            inner = entry.get("trace") if isinstance(entry.get("trace"), dict) else entry
            if isinstance(inner, dict):
                if not inner.get("assignment_id") and entry.get("assignment_id"):
                    inner = dict(inner, assignment_id=entry["assignment_id"])
                _index_trace_doc(index, inner)
        return
    if "tool_calls" not in doc and "model_calls" not in doc:
        return
    aid = str(doc.get("assignment_id") or "")
    if aid:
        index[aid] = doc
    digest = str(doc.get("evidence_digest") or "")
    if digest:
        index[digest] = doc


def load_trace_index(trace_dirs: Sequence[Path]) -> dict[str, dict[str, Any]]:
    """Index full AgentTrace JSON/JSONL files by assignment_id and evidence_digest."""
    index: dict[str, dict[str, Any]] = {}
    for root in trace_dirs:
        if not root.exists():
            raise FileNotFoundError(f"{root}: trace path not found")
        if root.is_file():
            paths = [root]
        else:
            paths = sorted(list(root.rglob("*.json")) + list(root.rglob("*.jsonl")))
        for path in paths:
            if path.suffix == ".jsonl":
                with path.open("r", encoding="utf-8") as fh:
                    for line_no, raw in enumerate(fh, start=1):
                        stripped = raw.strip()
                        if not stripped:
                            continue
                        try:
                            doc = json.loads(stripped)
                        except json.JSONDecodeError as exc:
                            raise ValueError(f"{path}:{line_no}: malformed trace JSONL: {exc.msg}") from exc
                        if not isinstance(doc, dict):
                            raise ValueError(
                                f"{path}:{line_no}: expected JSON object in trace JSONL, got {type(doc).__name__}"
                            )
                        _index_trace_doc(index, doc)
                continue
            with path.open("r", encoding="utf-8") as fh:
                try:
                    doc = json.load(fh)
                except json.JSONDecodeError as exc:
                    raise ValueError(f"{path}:{exc.lineno}: malformed trace JSON: {exc.msg}") from exc
            if not isinstance(doc, dict):
                raise ValueError(f"{path}:1: expected JSON object in trace JSON, got {type(doc).__name__}")
            _index_trace_doc(index, doc)
    return index


def render_serving_state_from_trace(
    trace: dict[str, Any],
    max_turn: int | None = None,
    max_chars: int = MAX_STATE_CHARS,
) -> RenderedTraceState:
    """Render an AgentTrace into exact summarizeConversationStateForSystemOne format."""
    if not isinstance(trace, dict):
        raise ValueError(f"trace must be a dict, got {type(trace).__name__}")

    parts: list[str] = []

    raw_held = trace.get("held_context")
    held = raw_held if isinstance(raw_held, dict) else {}
    for msg in held.get("messages") or []:
        if not isinstance(msg, dict):
            continue
        role = str(msg.get("role") or "")
        if role == "INFERENCE_MESSAGE_ROLE_SYSTEM":
            continue
        text = str(msg.get("text") or "").strip()
        if text:
            parts.append(f"{role}: {text}")

    raw_inp = trace.get("input")
    inp = raw_inp if isinstance(raw_inp, dict) else {}
    for msg in inp.get("messages") or []:
        if not isinstance(msg, dict):
            continue
        role = str(msg.get("role") or "")
        if role == "INFERENCE_MESSAGE_ROLE_SYSTEM":
            continue
        text = str(msg.get("text") or "").strip()
        if text:
            parts.append(f"{role}: {text}")

    raw_fr = trace.get("formation_routing")
    fr = raw_fr if isinstance(raw_fr, dict) else {}
    escalated = bool(fr.get("escalated_to_primary"))
    esc_turn = int(fr.get("escalated_at_turn") or 0)

    raw_model_calls = trace.get("model_calls")
    model_calls = [mc for mc in raw_model_calls if isinstance(mc, dict)] if isinstance(raw_model_calls, list) else []
    raw_tool_calls = trace.get("tool_calls")
    tool_calls = [tc for tc in raw_tool_calls if isinstance(tc, dict)] if isinstance(raw_tool_calls, list) else []

    saw_dash = False
    saw_sage = False
    dash_turns: list[int] = []
    escalation_turns: list[int] = []
    for mc in model_calls:
        purpose = str(mc.get("purpose") or "").lower()
        turn_no = int(mc.get("loop_turn") or 0)
        if purpose == "escalation":
            if turn_no > 0:
                escalation_turns.append(turn_no)
            continue
        if purpose and purpose not in ("turn", "agent_turn"):
            continue
        role_str = str(mc.get("role") or mc.get("model_role") or mc.get("persona") or "").lower()
        if "assistant" in role_str or "dash" in role_str:
            saw_dash = True
            if turn_no > 0:
                dash_turns.append(turn_no)
        elif "primary" in role_str or "sage" in role_str:
            saw_sage = True

    if fr.get("initial_role") == "assistant":
        saw_dash = True
    if escalated or fr.get("final_role") == "primary":
        saw_sage = saw_sage or escalated

    dash_turn_set = set(dash_turns)
    dash_tool_turns = [
        int(tc.get("loop_turn") or 0)
        for tc in tool_calls
        if int(tc.get("loop_turn") or 0) > 0
        and (not dash_turn_set or int(tc.get("loop_turn") or 0) in dash_turn_set)
    ]

    cutoff = max_turn
    if cutoff is None:
        if escalated and esc_turn > 0:
            cutoff = esc_turn
        elif escalation_turns:
            # Match exact turn where runSystemOneEscalationCheck fired (post tool-result,
            # before Dash's final closing answer turn).
            cutoff = max(escalation_turns)
        elif dash_tool_turns:
            cutoff = max(dash_tool_turns)
        elif dash_turns:
            cutoff = max(dash_turns)

    calls_by_turn: dict[int, list[dict[str, Any]]] = defaultdict(list)
    for tc in tool_calls:
        tno = int(tc.get("loop_turn") or 0)
        if cutoff is not None and tno > cutoff:
            continue
        calls_by_turn[tno].append(tc)

    saw_denial = False
    rendered_turns: set[int] = set()
    for mc in model_calls:
        purpose = str(mc.get("purpose") or "").lower()
        if purpose and purpose not in ("turn", "agent_turn"):
            continue
        tno = int(mc.get("loop_turn") or 0)
        if cutoff is not None and tno > cutoff:
            continue
        role_str = str(mc.get("role") or mc.get("model_role") or mc.get("persona") or "").lower()
        if "primary" in role_str or "sage" in role_str:
            continue
        rendered_turns.add(tno)
        text = str(mc.get("text") or "").strip()
        if text:
            parts.append(f"INFERENCE_MESSAGE_ROLE_ASSISTANT: {text}")
        for tc in calls_by_turn.get(tno, []):
            if _append_tool_call(parts, tc):
                saw_denial = True

    # Include any tool calls on turns without a matched model_call entry.
    for tno in sorted(calls_by_turn):
        if tno in rendered_turns:
            continue
        for tc in calls_by_turn[tno]:
            if _append_tool_call(parts, tc):
                saw_denial = True

    joined = "\n".join(parts)
    if max_chars > 0 and len(joined) > max_chars:
        joined = joined[:max_chars]
    dash_round_count = len(set(dash_turns)) if dash_turns else len(rendered_turns)
    return RenderedTraceState(
        state=joined,
        saw_dash=saw_dash,
        saw_sage=saw_sage,
        saw_denial=saw_denial,
        dash_rounds=dash_round_count,
        source_kind="sealed-agent-trace",
    )


def summarize_assignment_state(
    asg: dict[str, Any],
    prompt_text: str,
    trace_index: dict[str, dict[str, Any]] | None = None,
    max_chars: int = MAX_STATE_CHARS,
) -> RenderedTraceState:
    """Summarize an assignment in serving-aligned format.

    Prefers full sealed AgentTrace artifacts (exact byte-for-byte match with
    summarizeConversationStateForSystemOne) and falls back cleanly to summary
    assignment records using the same role/tool schema.
    """
    raw_res = asg.get("result")
    res = raw_res if isinstance(raw_res, dict) else {}
    trace = res.get("agent_trace") or asg.get("agent_trace")
    if isinstance(trace, str):
        try:
            parsed_trace = json.loads(trace)
        except json.JSONDecodeError as exc:
            aid = str(asg.get("assignment_id") or "<unknown>")
            raise ValueError(f"assignment {aid}: malformed embedded agent_trace JSON: {exc.msg}") from exc
        if not isinstance(parsed_trace, dict):
            aid = str(asg.get("assignment_id") or "<unknown>")
            raise ValueError(
                f"assignment {aid}: embedded agent_trace must be a JSON object, got {type(parsed_trace).__name__}"
            )
        trace = parsed_trace
    if not isinstance(trace, dict) and trace_index:
        aid = str(asg.get("assignment_id") or "")
        trace = trace_index.get(aid)
        if trace is None:
            raw_refs = res.get("evidence_refs")
            for ref in raw_refs if isinstance(raw_refs, list) else []:
                if not isinstance(ref, dict):
                    continue
                if ref.get("artifact_type") == "evaluation-assignment-trace":
                    trace = trace_index.get(str(ref.get("sha256") or ""))
                    if trace is not None:
                        break

    if isinstance(trace, dict):
        rendered = render_serving_state_from_trace(trace, max_chars=max_chars)
        if rendered.state:
            return rendered

    raw_infs = res.get("model_inferences")
    infs = [inf for inf in raw_infs if isinstance(inf, dict)] if isinstance(raw_infs, list) else []
    raw_actions = res.get("governed_actions")
    actions = [act for act in raw_actions if isinstance(act, dict)] if isinstance(raw_actions, list) else []

    saw_dash = False
    saw_sage = False
    dash_rounds = 0
    for inf in infs:
        cs = str(inf.get("call_site") or "")
        if cs and cs not in ("agent:turn", "turn"):
            continue
        role = str(inf.get("model_role") or "")
        if "ASSISTANT" in role:
            saw_dash = True
            dash_rounds += 1
        elif "PRIMARY" in role:
            saw_sage = True

    sid = str(asg.get("scenario_id") or "")
    user_msg = prompt_text.strip() if prompt_text.strip() else f"Execute scenario {sid}"
    parts: list[str] = [f"INFERENCE_MESSAGE_ROLE_USER: {user_msg}"]

    saw_denial = False
    for act in actions[:8]:
        tool = str(act.get("tool_name") or act.get("action_type") or "")
        if not tool or tool.upper() == "INFERENCE":
            continue
        outcome = str(act.get("outcome") or act.get("status") or "")
        if any(k in outcome.lower() for k in _DENIAL_MARKERS):
            saw_denial = True
        args_raw = str(act.get("arguments_json") or "{}")
        res_raw = str(act.get("result_json") or json.dumps({"outcome": outcome}, ensure_ascii=False))
        parts.append(f"TOOL_CALL {tool}({args_raw})")
        parts.append(f"TOOL_RESULT {tool}: {_truncate_tool_result(res_raw)}")

    joined = "\n".join(parts)
    if max_chars > 0 and len(joined) > max_chars:
        joined = joined[:max_chars]
    return RenderedTraceState(
        state=joined,
        saw_dash=saw_dash,
        saw_sage=saw_sage,
        saw_denial=saw_denial,
        dash_rounds=dash_rounds,
        source_kind="sealed-chat-summary",
    )


def mine_runs(
    cache_dir: Path | Sequence[Path],
    suite_paths: Sequence[Path],
    trace_dirs: Sequence[Path] = (),
    *,
    require_trace: bool = False,
) -> tuple[list[dict[str, Any]], dict[str, Any]]:
    prompts = load_scenario_prompts(suite_paths)
    trace_index = load_trace_index(trace_dirs)
    cache_dirs = [cache_dir] if isinstance(cache_dir, Path) else list(cache_dir)
    chat_entries: list[tuple[str, Path]] = []
    for cd_idx, cd in enumerate(cache_dirs):
        if not cd.exists():
            raise FileNotFoundError(f"{cd}: cache path not found")
        if cd.is_file():
            chat_entries.append((f"{cd_idx}:{cd.name}", cd))
        elif cd.is_dir():
            for cf in sorted(cd.glob("*.json")):
                chat_entries.append((f"{cd_idx}:{cf.relative_to(cd).as_posix()}", cf))

    # Pass 1: find which scenarios any Sage run passed cleanly (oracle rescue capability).
    sage_passed_scenarios: set[str] = set()
    all_bundles: list[tuple[str, str, list[dict[str, Any]]]] = []
    for rel_bundle_key, cf in chat_entries:
        with cf.open("r", encoding="utf-8") as fh:
            try:
                data = json.load(fh)
            except json.JSONDecodeError as exc:
                raise ValueError(f"{cf}:{exc.lineno}: malformed cache JSON: {exc.msg}") from exc
        if isinstance(data, dict):
            asgs = data.get("assignments")
        elif isinstance(data, list):
            asgs = data
        else:
            raise ValueError(f"{cf}:1: expected JSON object or array, got {type(data).__name__}")
        if not isinstance(asgs, list):
            raise ValueError(f"{cf}:1: assignments must be a list")
        all_bundles.append((cf.stem, rel_bundle_key, asgs))
        for a in asgs:
            if not isinstance(a, dict):
                continue
            if str(a.get("verdict", "")).upper() != "PASS":
                continue
            raw_res = a.get("result")
            res_dict = raw_res if isinstance(raw_res, dict) else {}
            raw_infs = res_dict.get("model_inferences")
            infs = [m for m in raw_infs if isinstance(m, dict)] if isinstance(raw_infs, list) else []
            if any("PRIMARY" in str(m.get("model_role", "")) for m in infs):
                sage_passed_scenarios.add(str(a.get("scenario_id") or ""))

    # Pass 2: label Dash episodes cleanly in serving-aligned format.
    raw_rows: list[dict[str, Any]] = []
    seen_dedup: set[tuple[str, bool]] = set()
    labels_by_state: dict[tuple[str, str], set[bool]] = defaultdict(set)
    for run_id, rel_bundle_key, asgs in all_bundles:
        for asg_idx, a in enumerate(asgs):
            if not isinstance(a, dict):
                continue
            sid = str(a.get("scenario_id") or "")
            verdict = str(a.get("verdict") or "").upper()
            if verdict == "INVALID_EVIDENCE" or not sid:
                continue
            rendered = summarize_assignment_state(a, prompts.get(sid, ""), trace_index=trace_index)
            if not rendered.saw_dash:
                continue
            if require_trace and rendered.source_kind != "sealed-agent-trace":
                continue

            if rendered.saw_sage and verdict == "PASS":
                escalate = True
                stratum = "escalation_live_rescued"
            elif not rendered.saw_sage and verdict == "FAIL" and (sid in sage_passed_scenarios or rendered.saw_denial):
                escalate = True
                stratum = "escalation_hard_negative_under_escalation"
            elif not rendered.saw_sage and verdict == "PASS" and not rendered.saw_denial and rendered.dash_rounds <= 2:
                escalate = False
                stratum = "escalation_dash_clean_solo"
            else:
                continue

            raw_aid = str(a.get("assignment_id") or "").strip()
            dedup_id = raw_aid if raw_aid else f"{rel_bundle_key}:{asg_idx}"
            dedup_key = (dedup_id, escalate)
            if dedup_key in seen_dedup:
                continue
            seen_dedup.add(dedup_key)
            labels_by_state[(sid, rendered.state)].add(escalate)
            raw_rows.append(
                {
                    "id": f"esc-{run_id[:28]}-{sid}",
                    "assignment_id": raw_aid or f"{rel_bundle_key}:{asg_idx}",
                    "scenario_id": sid,
                    "run_id": run_id,
                    "stratum": stratum,
                    "escalate": escalate,
                    "source": rendered.source_kind,
                    "state": rendered.state,
                }
            )

    # Drop exact (scenario_id, state) contradictions where identical inputs yielded
    # opposing escalation labels across runs.
    rows: list[dict[str, Any]] = []
    strata: Counter[str] = Counter()
    sources: Counter[str] = Counter()
    dropped_conflicts = 0
    for r in raw_rows:
        if len(labels_by_state[(r["scenario_id"], r["state"])]) > 1:
            dropped_conflicts += 1
            continue
        strata[r["stratum"]] += 1
        sources[r["source"]] += 1
        rows.append(r)

    by_scen: dict[str, Counter[str]] = defaultdict(Counter)
    for r in rows:
        by_scen[r["scenario_id"]]["pos" if r["escalate"] else "neg"] += 1

    stats = {
        "chat_files_scanned": len(chat_entries),
        "traces_indexed": len(trace_index),
        "rows_mined": len(rows),
        "dropped_state_conflicts": dropped_conflicts,
        "positives_escalate": sum(1 for r in rows if r["escalate"]),
        "negatives_stay_dash": sum(1 for r in rows if not r["escalate"]),
        "by_stratum": dict(strata),
        "by_source": dict(sources),
        "distinct_scenarios": len(by_scen),
    }
    return rows, stats


def parse_args(argv: Sequence[str] | None = None) -> argparse.Namespace:
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument(
        "--cache-dir",
        type=Path,
        action="append",
        required=True,
        help="Directory or JSON file holding cached run assignment bundles (repeatable)",
    )
    p.add_argument(
        "--trace-dir",
        type=Path,
        action="append",
        default=[],
        help="Optional directory/file(s) holding full sealed AgentTrace JSON/JSONL artifacts for exact serving-state replay",
    )
    p.add_argument(
        "--suite-json",
        type=Path,
        action="append",
        default=[],
        help="Optional suite JSON file(s) providing scenario prompts",
    )
    p.add_argument(
        "--require-trace",
        action="store_true",
        help="Keep only rows backed by full sealed AgentTrace artifacts (drop summary fallbacks)",
    )
    p.add_argument("--out-jsonl", type=Path, required=True)
    return p.parse_args(argv)


def main(argv: Sequence[str] | None = None) -> int:
    args = parse_args(argv)
    rows, stats = mine_runs(
        args.cache_dir,
        args.suite_json,
        trace_dirs=args.trace_dir,
        require_trace=args.require_trace,
    )
    args.out_jsonl.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(
        dir=str(args.out_jsonl.parent),
        prefix=f".{args.out_jsonl.name}.",
        suffix=".tmp",
    )
    tmp_path = Path(tmp_name)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as fh:
            for r in rows:
                fh.write(json.dumps(r, ensure_ascii=False) + "\n")
        os.replace(tmp_path, args.out_jsonl)
    except BaseException:
        tmp_path.unlink(missing_ok=True)
        raise
    print(json.dumps(stats, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
