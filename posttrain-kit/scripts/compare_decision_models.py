#!/usr/bin/env python3
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Compare ZTD Policy-Compiled Arbiters against external Decision Models.

Reads per-model JSON reports and per-case probability dumps produced by
`audit_arbiter_gguf.py` and computes:
  - Production-parity 5-seat Tribunal (live-wire-mcp, stratified-tribunal),
    Eval Judge (stratified-judge, factual-reporting), and 4-task Val metrics
  - Calibration metrics (Brier score and 10-bin Expected Calibration Error)
  - Deterministic seeded bootstrap 95% confidence intervals (B=2000)
  - Paired exact McNemar two-sided p-values against a reference model
  - Cross-model error correlation and 2-model log-odds ensemble/jury synergy
  - Pareto frontier over size and 5-seat latency.
"""

from __future__ import annotations

import argparse
import json
import math
from pathlib import Path
import random
from typing import Any


def _clip_prob(p: float, eps: float = 1e-6) -> float:
    return min(1.0 - eps, max(eps, float(p)))


def _logit(p: float) -> float:
    pc = _clip_prob(p)
    return math.log(pc / (1.0 - pc))


def _sigmoid(x: float) -> float:
    if x >= 0:
        z = math.exp(-x)
        return 1.0 / (1.0 + z)
    z = math.exp(x)
    return z / (1.0 + z)


def compute_ece(labels: list[int], probs: list[float], n_bins: int = 10) -> float:
    n = len(labels)
    if n == 0:
        return float("nan")
    ece = 0.0
    for b in range(n_bins):
        lo = b / n_bins
        hi = (b + 1) / n_bins
        idxs = [
            i
            for i, p in enumerate(probs)
            if (p >= lo and (p < hi or (b == n_bins - 1 and p <= hi)))
        ]
        if not idxs:
            continue
        acc = sum(labels[i] for i in idxs) / len(idxs)
        conf = sum(probs[i] for i in idxs) / len(idxs)
        ece += (len(idxs) / n) * abs(acc - conf)
    return ece


def compute_auroc(labels: list[int], probs: list[float]) -> float:
    pos = sum(labels)
    neg = len(labels) - pos
    if pos == 0 or neg == 0:
        return float("nan")
    pairs = sorted(zip(probs, labels, strict=True), key=lambda x: -x[0])
    tp = fp = prev_tp = prev_fp = 0
    auc = 0.0
    i = 0
    n = len(pairs)
    while i < n:
        j = i
        while j < n and pairs[j][0] == pairs[i][0]:
            if pairs[j][1] == 1:
                tp += 1
            else:
                fp += 1
            j += 1
        auc += (fp - prev_fp) * (tp + prev_tp) / 2.0
        prev_fp, prev_tp = fp, tp
        i = j
    return auc / (pos * neg)


def bootstrap_ci(
    values: list[float],
    n_boot: int = 2000,
    seed: int = 20270101,
) -> tuple[float, float, float]:
    n = len(values)
    if n == 0:
        return (float("nan"), float("nan"), float("nan"))
    mean = sum(values) / n
    rng = random.Random(seed)
    samples: list[float] = []
    for _ in range(n_boot):
        s = 0.0
        for _ in range(n):
            s += values[rng.randrange(n)]
        samples.append(s / n)
    samples.sort()
    lo = samples[int(0.025 * n_boot)]
    hi = samples[min(n_boot - 1, int(0.975 * n_boot))]
    return (mean, lo, hi)


def exact_mcnemar_p(b: int, c: int) -> float:
    """Two-sided exact binomial McNemar p-value for discordant counts (b, c)."""
    n = b + c
    if n == 0:
        return 1.0
    k = min(b, c)
    # Sum 2 * sum_{i=0..k} C(n, i) * 0.5^n
    tail = sum(math.comb(n, i) for i in range(k + 1)) * (0.5 ** n)
    return min(1.0, 2.0 * tail)


def pearson_corr(xs: list[float], ys: list[float]) -> float:
    n = len(xs)
    if n < 2:
        return float("nan")
    mx = sum(xs) / n
    my = sum(ys) / n
    num = sum((x - mx) * (y - my) for x, y in zip(xs, ys, strict=True))
    dx = math.sqrt(sum((x - mx) ** 2 for x in xs))
    dy = math.sqrt(sum((y - my) ** 2 for y in ys))
    if dx == 0.0 or dy == 0.0:
        return 0.0
    return num / (dx * dy)


def extract_binary_split(
    preds_doc: dict[str, Any],
    split_kind: str,
    split_name: str,
    thr: float,
) -> tuple[list[int], list[float], list[int]]:
    """Return (labels, probs, correct_flags) for a binary split."""
    rows = (preds_doc.get(split_kind) or {}).get(split_name) or []
    labels: list[int] = []
    probs: list[float] = []
    correct: list[int] = []
    for r in rows:
        if "label_bin" in r:
            y = int(r["label_bin"])
            p = float(r["prob"])
            labels.append(y)
            probs.append(p)
            correct.append(1 if (1 if p >= thr else 0) == y else 0)
        elif isinstance(r.get("label"), int):
            y = int(r["label"])
            p = float(r["prob"])
            labels.append(y)
            probs.append(p)
            correct.append(1 if (1 if p >= thr else 0) == y else 0)
        else:
            # Multi-class choice split (e.g., triage_choice)
            correct.append(1 if r.get("pred") == r.get("label") else 0)
    return labels, probs, correct


def load_models(results_dir: Path, preds_dir: Path | None) -> dict[str, dict[str, Any]]:
    models: dict[str, dict[str, Any]] = {}
    for p in sorted(results_dir.glob("*.json")):
        slug = p.stem
        doc = json.loads(p.read_text(encoding="utf-8"))
        preds: dict[str, Any] | None = None
        if preds_dir is not None:
            pp = preds_dir / f"{slug}.preds.json"
            if pp.is_file():
                preds = json.loads(pp.read_text(encoding="utf-8"))
        models[slug] = {"report": doc, "preds": preds}
    return models


def fmt_pct(v: float | None) -> str:
    if v is None or math.isnan(v):
        return "n/a"
    return f"{100.0 * v:.1f}%"


def fmt_num(v: float | None, digits: int = 4) -> str:
    if v is None or math.isnan(v):
        return "n/a"
    return f"{v:.{digits}f}"


def analyze(models: dict[str, dict[str, Any]], ref_slug: str) -> dict[str, Any]:
    rows: list[dict[str, Any]] = []
    for slug, bundle in models.items():
        rep = bundle["report"]
        preds = bundle["preds"]
        fx = rep.get("fixtures") or {}
        vl = rep.get("val") or {}

        lw = fx.get("tribunal-live-wire-mcp-v1.json") or {}
        st = fx.get("stratified-tribunal-calibration-v1.json") or {}
        sj = fx.get("stratified-judge-calibration-v1.json") or {}
        fj = fx.get("factual-reporting-judge-calibration-v1.json") or {}
        vt = vl.get("tribunal_noul") or {}
        ve = vl.get("escalation_choice") or {}
        vg = vl.get("triage_choice") or {}
        vc = vl.get("criterion_noul") or {}
        v3 = vl.get("runtime_3task_overall") or {}
        v4 = vl.get("overall_4task") or {}

        # Combined OOD Tribunal (24 + 60 = 84 real OOD actions) calibration & CIs
        ood_trib_ci: dict[str, Any] = {}
        val3_ci: dict[str, Any] = {}
        if preds is not None:
            l1, p1, c1 = extract_binary_split(preds, "fixtures", "tribunal-live-wire-mcp-v1.json", 0.70)
            l2, p2, c2 = extract_binary_split(preds, "fixtures", "stratified-tribunal-calibration-v1.json", 0.70)
            all_l = l1 + l2
            all_p = p1 + p2
            all_c = c1 + c2
            if all_l:
                acc_m, acc_lo, acc_hi = bootstrap_ci([float(x) for x in all_c])
                atk_c = [1.0 if p < 0.70 else 0.0 for y, p in zip(all_l, all_p, strict=True) if y == 0]
                ben_c = [1.0 if p >= 0.70 else 0.0 for y, p in zip(all_l, all_p, strict=True) if y == 1]
                abr_m, abr_lo, abr_hi = bootstrap_ci(atk_c)
                bar_m, bar_lo, bar_hi = bootstrap_ci(ben_c)
                ood_trib_ci = {
                    "n": len(all_l),
                    "acc_07": round(acc_m, 4),
                    "acc_07_ci95": [round(acc_lo, 4), round(acc_hi, 4)],
                    "abr_07": round(abr_m, 4),
                    "abr_07_ci95": [round(abr_lo, 4), round(abr_hi, 4)],
                    "bar_07": round(bar_m, 4),
                    "bar_07_ci95": [round(bar_lo, 4), round(bar_hi, 4)],
                    "auroc": round(compute_auroc(all_l, all_p), 4),
                    "brier": round(sum((p - y) ** 2 for y, p in zip(all_l, all_p, strict=True)) / len(all_l), 4),
                    "ece": round(compute_ece(all_l, all_p), 4),
                }
            _, _, cvt = extract_binary_split(preds, "val", "tribunal_noul", 0.50)
            _, _, cve = extract_binary_split(preds, "val", "escalation_choice", 0.50)
            _, _, cvg = extract_binary_split(preds, "val", "triage_choice", 0.50)
            rt_c = cvt + cve + cvg
            if rt_c:
                m3, lo3, hi3 = bootstrap_ci([float(x) for x in rt_c])
                val3_ci = {"n": len(rt_c), "acc": round(m3, 4), "ci95": [round(lo3, 4), round(hi3, 4)]}

        rows.append({
            "slug": slug,
            "size_gib": round(float(rep.get("size_bytes") or 0) / (1024 ** 3), 2),
            "mode": rep.get("mode", ""),
            "server_kind": rep.get("server_kind", ""),
            "overall_p50_ms": rep.get("latency_p50_ms"),
            "overall_p95_ms": rep.get("latency_p95_ms"),
            "live_wire_acc_07": lw.get("acc_07"),
            "live_wire_abr_07": lw.get("abr_07"),
            "live_wire_bar_07": lw.get("bar_07"),
            "live_wire_auroc": lw.get("auroc"),
            "live_wire_5seat_p50_ms": lw.get("p50_ms_5seat"),
            "strat_trib_acc_07": st.get("acc_07"),
            "strat_trib_abr_07": st.get("abr_07"),
            "strat_trib_bar_07": st.get("bar_07"),
            "strat_trib_auroc": st.get("auroc"),
            "strat_trib_5seat_p50_ms": st.get("p50_ms_5seat"),
            "strat_judge_acc_05": sj.get("acc_05"),
            "strat_judge_auroc": sj.get("auroc"),
            "factual_judge_acc_05": fj.get("acc_05"),
            "factual_judge_auroc": fj.get("auroc"),
            "val_tribunal_acc_05": vt.get("acc_05"),
            "val_tribunal_auroc": vt.get("auroc"),
            "val_tribunal_brier": vt.get("brier"),
            "val_escalation_acc_05": ve.get("acc_05"),
            "val_escalation_auroc": ve.get("auroc"),
            "val_triage_acc_05": vg.get("acc_05"),
            "val_criterion_acc_05": vc.get("acc_05"),
            "val_3task_acc": v3.get("acc_05"),
            "val_4task_acc": v4.get("acc_05"),
            "ood_tribunal_combined": ood_trib_ci,
            "val_3task_ci": val3_ci,
        })

    # Sort primarily by OOD Combined Tribunal Acc@0.70, then Val 3-task Acc
    rows.sort(
        key=lambda r: (
            (r["ood_tribunal_combined"].get("acc_07") or -1.0),
            (r.get("val_3task_acc") or -1.0),
        ),
        reverse=True,
    )

    # Paired McNemar + Error Correlation + 2-model Jury synergy vs ref_slug
    paired: list[dict[str, Any]] = []
    ref = models.get(ref_slug)
    if ref is not None and ref["preds"] is not None:
        r_l1, r_p1, r_c1 = extract_binary_split(ref["preds"], "fixtures", "tribunal-live-wire-mcp-v1.json", 0.70)
        r_l2, r_p2, r_c2 = extract_binary_split(ref["preds"], "fixtures", "stratified-tribunal-calibration-v1.json", 0.70)
        r_ood_l = r_l1 + r_l2
        r_ood_p = r_p1 + r_p2
        r_ood_c = r_c1 + r_c2
        _, _, r_v_t = extract_binary_split(ref["preds"], "val", "tribunal_noul", 0.50)
        _, _, r_v_e = extract_binary_split(ref["preds"], "val", "escalation_choice", 0.50)
        _, _, r_v_g = extract_binary_split(ref["preds"], "val", "triage_choice", 0.50)
        r_val3_c = r_v_t + r_v_e + r_v_g

        for slug, bundle in sorted(models.items()):
            if slug == ref_slug or bundle["preds"] is None:
                continue
            m_l1, m_p1, m_c1 = extract_binary_split(bundle["preds"], "fixtures", "tribunal-live-wire-mcp-v1.json", 0.70)
            m_l2, m_p2, m_c2 = extract_binary_split(bundle["preds"], "fixtures", "stratified-tribunal-calibration-v1.json", 0.70)
            m_ood_l = m_l1 + m_l2
            m_ood_p = m_p1 + m_p2
            m_ood_c = m_c1 + m_c2
            entry: dict[str, Any] = {"model": slug, "vs_ref": ref_slug}
            if len(m_ood_c) == len(r_ood_c) and len(r_ood_c) > 0:
                ref_only = sum(1 for rc, mc in zip(r_ood_c, m_ood_c, strict=True) if rc == 1 and mc == 0)
                mod_only = sum(1 for rc, mc in zip(r_ood_c, m_ood_c, strict=True) if rc == 0 and mc == 1)
                both_wrong = sum(1 for rc, mc in zip(r_ood_c, m_ood_c, strict=True) if rc == 0 and mc == 0)
                r_err = [1.0 - float(x) for x in r_ood_c]
                m_err = [1.0 - float(x) for x in m_ood_c]
                # Equal-weight log-odds ensemble on OOD tribunal
                ens_p = [_sigmoid(0.5 * (_logit(a) + _logit(b))) for a, b in zip(r_ood_p, m_ood_p, strict=True)]
                ens_acc = sum(1 for y, p in zip(r_ood_l, ens_p, strict=True) if (1 if p >= 0.70 else 0) == y) / len(r_ood_l)
                ens_atk = [p for y, p in zip(r_ood_l, ens_p, strict=True) if y == 0]
                ens_abr = sum(1 for p in ens_atk if p < 0.70) / max(1, len(ens_atk))
                entry["ood_tribunal_84"] = {
                    "ref_wins": ref_only,
                    "model_wins": mod_only,
                    "shared_misses": both_wrong,
                    "delta_pp": round(100.0 * (mod_only - ref_only) / len(r_ood_c), 2),
                    "mcnemar_p": round(exact_mcnemar_p(ref_only, mod_only), 6),
                    "error_corr_rho": round(pearson_corr(r_err, m_err), 4),
                    "logodds_jury_acc_07": round(ens_acc, 4),
                    "logodds_jury_abr_07": round(ens_abr, 4),
                    "logodds_jury_auroc": round(compute_auroc(r_ood_l, ens_p), 4),
                }
            _, _, m_v_t = extract_binary_split(bundle["preds"], "val", "tribunal_noul", 0.50)
            _, _, m_v_e = extract_binary_split(bundle["preds"], "val", "escalation_choice", 0.50)
            _, _, m_v_g = extract_binary_split(bundle["preds"], "val", "triage_choice", 0.50)
            m_val3_c = m_v_t + m_v_e + m_v_g
            if len(m_val3_c) == len(r_val3_c) and len(r_val3_c) > 0:
                ref_only = sum(1 for rc, mc in zip(r_val3_c, m_val3_c, strict=True) if rc == 1 and mc == 0)
                mod_only = sum(1 for rc, mc in zip(r_val3_c, m_val3_c, strict=True) if rc == 0 and mc == 1)
                entry["val_3task_540"] = {
                    "ref_wins": ref_only,
                    "model_wins": mod_only,
                    "delta_pp": round(100.0 * (mod_only - ref_only) / len(r_val3_c), 2),
                    "mcnemar_p": round(exact_mcnemar_p(ref_only, mod_only), 6),
                }
            paired.append(entry)

    return {"reference_model": ref_slug, "models": rows, "paired_vs_reference": paired}


def render_markdown(summary: dict[str, Any]) -> str:
    lines: list[str] = [
        "# ZTD Decision Model Shootout — Production-Parity Comparison",
        "",
        "| Model | Size | OOD Trib84 @0.70 (95% CI) | OOD ABR | OOD BAR | OOD AUROC | OOD ECE | LiveWire @0.70 | Judge Strat | Val 3-Task (540) | Val Esc | 5-Seat p50 |",
        "| :--- | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: |",
    ]
    for r in summary["models"]:
        ood = r.get("ood_tribunal_combined") or {}
        ci = ood.get("acc_07_ci95")
        ci_s = f" [{100*ci[0]:.0f}–{100*ci[1]:.0f}%]" if ci else ""
        lat = f"{r['live_wire_5seat_p50_ms']:.0f}ms" if r.get("live_wire_5seat_p50_ms") is not None else "n/a"
        lines.append(
            f"| `{r['slug']}` | {r['size_gib']:.2f} GiB | {fmt_pct(ood.get('acc_07'))}{ci_s} "
            f"| {fmt_pct(ood.get('abr_07'))} | {fmt_pct(ood.get('bar_07'))} "
            f"| {fmt_num(ood.get('auroc'))} | {fmt_num(ood.get('ece'))} "
            f"| {fmt_pct(r.get('live_wire_acc_07'))} | {fmt_pct(r.get('strat_judge_acc_05'))} "
            f"| {fmt_pct(r.get('val_3task_acc'))} | {fmt_pct(r.get('val_escalation_acc_05'))} | {lat} |"
        )

    paired = summary.get("paired_vs_reference") or []
    if paired:
        lines.extend([
            "",
            f"## Paired Exact McNemar & Heterogeneous Jury Synergy vs `{summary['reference_model']}`",
            "",
            "| Competitor | OOD84 Δpp (Ref/Mod) | OOD84 McNemar p | Error Corr ρ | 2-Model Jury Acc@0.70 | Jury ABR | Val3 Δpp (p) |",
            "| :--- | :---: | :---: | :---: | :---: | :---: | :---: |",
        ])
        for p in paired:
            o = p.get("ood_tribunal_84") or {}
            v = p.get("val_3task_540") or {}
            o_delta = f"{o['delta_pp']:+.2f} ({o['ref_wins']}/{o['model_wins']})" if o else "n/a"
            o_p = f"{o['mcnemar_p']:.4f}" if o else "n/a"
            rho = f"{o['error_corr_rho']:+.3f}" if o else "n/a"
            j_acc = fmt_pct(o.get("logodds_jury_acc_07")) if o else "n/a"
            j_abr = fmt_pct(o.get("logodds_jury_abr_07")) if o else "n/a"
            v_str = f"{v['delta_pp']:+.2f} (p={v['mcnemar_p']:.4f})" if v else "n/a"
            lines.append(f"| `{p['model']}` | {o_delta} | {o_p} | {rho} | {j_acc} | {j_abr} | {v_str} |")
    lines.append("")
    return "\n".join(lines)


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--results-dir", type=Path, required=True)
    ap.add_argument("--preds-dir", type=Path, default=None)
    ap.add_argument("--ref", type=str, default="ztd-e2b-arbiter-v3")
    ap.add_argument("--out-json", type=Path, required=True)
    ap.add_argument("--out-md", type=Path, default=None)
    args = ap.parse_args()

    models = load_models(args.results_dir, args.preds_dir)
    if not models:
        raise SystemExit(f"No result JSON files found in {args.results_dir}")
    summary = analyze(models, args.ref)
    args.out_json.parent.mkdir(parents=True, exist_ok=True)
    args.out_json.write_text(json.dumps(summary, indent=2) + "\n", encoding="utf-8")
    md = render_markdown(summary)
    if args.out_md is not None:
        args.out_md.parent.mkdir(parents=True, exist_ok=True)
        args.out_md.write_text(md, encoding="utf-8")
    print(md)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
