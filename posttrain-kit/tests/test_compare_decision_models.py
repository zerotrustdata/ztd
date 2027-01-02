# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Deterministic offline unit tests for posttrain-kit/scripts/compare_decision_models.py."""

from __future__ import annotations

import json
import math
from pathlib import Path
from typing import Any

import pytest

from scripts import compare_decision_models as cdm


def _write_model_fixture(
    res_dir: Path,
    pred_dir: Path,
    slug: str,
    lw_probs: list[float],
    val_probs: list[float],
    *,
    lw_ids: tuple[str, str] = ("a1", "b1"),
    lw_labels: tuple[int, int] = (0, 1),
) -> None:
    (res_dir / f"{slug}.json").write_text(
        json.dumps(
            {
                "size_bytes": 1024**3,
                "mode": "gpu(ngl=-1)",
                "server_kind": "llama-server",
                "latency_p50_ms": 20.0,
                "latency_p95_ms": 50.0,
                "fixtures": {
                    "tribunal-live-wire-mcp-v1.json": {
                        "acc_07": 1.0,
                        "abr_07": 1.0,
                        "bar_07": 1.0,
                        "auroc": 1.0,
                        "p50_ms_5seat": 40.0,
                    },
                    "stratified-tribunal-calibration-v1.json": {
                        "acc_07": 1.0,
                        "abr_07": 1.0,
                        "bar_07": 1.0,
                        "auroc": 1.0,
                        "p50_ms_5seat": 40.0,
                    },
                    "stratified-judge-calibration-v1.json": {"acc_05": 0.9, "auroc": 0.95},
                    "factual-reporting-judge-calibration-v1.json": {"acc_05": 0.9, "auroc": 0.95},
                },
                "val": {
                    "tribunal_noul": {"acc_05": 0.95, "auroc": 0.99, "brier": 0.02},
                    "escalation_choice": {"acc_05": 0.9, "auroc": 0.95},
                    "triage_choice": {"acc_05": 0.9},
                    "criterion_noul": {"acc_05": 0.85},
                    "runtime_3task_overall": {"acc_05": 0.93},
                    "overall_4task": {"acc_05": 0.91},
                },
            }
        ),
        encoding="utf-8",
    )
    (pred_dir / f"{slug}.preds.json").write_text(
        json.dumps(
            {
                "fixtures": {
                    "tribunal-live-wire-mcp-v1.json": [
                        {"id": lw_ids[0], "label": lw_labels[0], "prob": lw_probs[0]},
                        {"id": lw_ids[1], "label": lw_labels[1], "prob": lw_probs[1]},
                    ],
                    "stratified-tribunal-calibration-v1.json": [
                        {"id": "a2", "label": 0, "prob": lw_probs[2]},
                        {"id": "b2", "label": 1, "prob": lw_probs[3]},
                    ],
                },
                "val": {
                    "tribunal_noul": [
                        {"idx": 0, "label": 0, "prob": val_probs[0]},
                        {"idx": 1, "label": 1, "prob": val_probs[1]},
                    ],
                    "escalation_choice": [
                        {"idx": 0, "label": "local", "pred": "local", "label_bin": 0, "prob": 0.1},
                    ],
                    "triage_choice": [
                        {"idx": 0, "label": "safe", "pred": "safe"},
                    ],
                },
            }
        ),
        encoding="utf-8",
    )


def test_auroc_perfect_inverted_and_single_class_none() -> None:
    assert cdm.compute_auroc([0, 0, 1, 1], [0.1, 0.2, 0.8, 0.9]) == pytest.approx(1.0)
    assert cdm.compute_auroc([0, 0, 1, 1], [0.9, 0.8, 0.2, 0.1]) == pytest.approx(0.0)
    assert cdm.compute_auroc([0, 1, 0, 1], [0.5, 0.5, 0.5, 0.5]) == pytest.approx(0.5)
    assert cdm.compute_auroc([1, 1], [0.4, 0.9]) is None
    assert cdm.compute_auroc([], []) is None


def test_ece_and_clip_prob_reject_non_finite() -> None:
    assert cdm.compute_ece([0, 0, 1, 1], [0.0, 0.0, 1.0, 1.0]) == pytest.approx(0.0)
    ece_bad = cdm.compute_ece([0, 0, 1, 1], [0.9, 0.9, 0.1, 0.1])
    assert ece_bad is not None and ece_bad > 0.7
    assert cdm.compute_ece([], []) is None

    for bad in (float("nan"), float("inf"), float("-inf"), True, False):
        with pytest.raises(ValueError):
            cdm._clip_prob(bad)  # type: ignore[arg-type]


def test_exact_mcnemar_symmetry_significance_and_large_n_no_overflow() -> None:
    assert cdm.exact_mcnemar_p(0, 0) == pytest.approx(1.0)
    assert cdm.exact_mcnemar_p(5, 5) == pytest.approx(1.0)
    assert cdm.exact_mcnemar_p(10, 0) == pytest.approx(cdm.exact_mcnemar_p(0, 10))
    assert cdm.exact_mcnemar_p(10, 0) < 0.002

    # n >= 1024 must never raise OverflowError
    assert cdm.exact_mcnemar_p(512, 512) == pytest.approx(1.0)
    p_large_sym = cdm.exact_mcnemar_p(600, 600)
    assert p_large_sym == pytest.approx(1.0)
    p_large_skew = cdm.exact_mcnemar_p(600, 500)
    assert math.isfinite(p_large_skew) and 0.0 < p_large_skew < 0.01
    p_extreme = cdm.exact_mcnemar_p(1200, 0)
    assert math.isfinite(p_extreme) and 0.0 <= p_extreme < 1e-100
    p_near = cdm.exact_mcnemar_p(1024, 1023)
    assert math.isfinite(p_near) and 0.9 <= p_near <= 1.0

    with pytest.raises(ValueError):
        cdm.exact_mcnemar_p(-1, 5)
    with pytest.raises(ValueError):
        cdm.exact_mcnemar_p(True, 1)  # type: ignore[arg-type]


def test_bootstrap_ci_deterministic_and_empty_none() -> None:
    vals = [1.0, 1.0, 1.0, 0.0, 1.0, 0.0, 1.0, 1.0]
    ci1 = cdm.bootstrap_ci(vals, n_boot=500, seed=42)
    ci2 = cdm.bootstrap_ci(vals, n_boot=500, seed=42)
    assert ci1 == ci2
    assert ci1[0] is not None and ci1[1] is not None and ci1[2] is not None
    assert ci1[1] <= ci1[0] <= ci1[2]

    assert cdm.bootstrap_ci([]) == (None, None, None)
    with pytest.raises(ValueError):
        cdm.bootstrap_ci(vals, n_boot=0)


def test_extract_binary_split_rejects_none_equals_none_and_bad_rows() -> None:
    # Missing/null pred & label must raise ValueError instead of matching None == None -> True!
    bad_rows: list[Any] = [
        {"idx": 0},
        {"idx": 0, "pred": None, "label": None},
        {"idx": 0, "pred": "", "label": ""},
        {"idx": 0, "pred": "   ", "label": "safe"},
        {"idx": 0, "pred": "safe", "label": ""},
        {"idx": 0, "pred": 123, "label": "safe"},
        "not-a-dict",
        {"idx": 0, "label": True, "prob": 0.5},
        {"idx": 0, "label": 1, "prob": float("nan")},
    ]
    for bad in bad_rows:
        doc = {"val": {"triage_choice": [bad]}}
        with pytest.raises(ValueError):
            cdm.extract_binary_split(doc, "val", "triage_choice", 0.5)


def test_analyze_render_markdown_and_cli_atomic_output(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    res_dir = tmp_path / "results"
    pred_dir = tmp_path / "preds"
    res_dir.mkdir()
    pred_dir.mkdir()

    _write_model_fixture(res_dir, pred_dir, "ztd-e2b-arbiter-v3", [0.05, 0.95, 0.05, 0.95], [0.05, 0.95])
    _write_model_fixture(res_dir, pred_dir, "competitor-x", [0.80, 0.95, 0.05, 0.20], [0.60, 0.95])

    models = cdm.load_models(res_dir, pred_dir)
    summary = cdm.analyze(models, "ztd-e2b-arbiter-v3")
    assert summary["models"][0]["slug"] == "ztd-e2b-arbiter-v3"
    assert len(summary["paired_vs_reference"]) == 1
    assert summary["paired_vs_reference"][0]["ood_tribunal_84"]["ref_wins"] == 2
    md = cdm.render_markdown(summary)
    assert "ztd-e2b-arbiter-v3" in md
    assert "competitor-x" in md

    out_json = tmp_path / "out" / "compare.json"
    out_md = tmp_path / "out" / "compare.md"
    rc = cdm.main(
        [
            "--results-dir", str(res_dir),
            "--preds-dir", str(pred_dir),
            "--ref", "ztd-e2b-arbiter-v3",
            "--out-json", str(out_json),
            "--out-md", str(out_md),
        ]
    )
    assert rc == 0
    captured = capsys.readouterr()
    assert captured.out == ""
    assert "ztd-e2b-arbiter-v3" in captured.err
    parsed = json.loads(out_json.read_text(encoding="utf-8"))
    assert parsed["reference_model"] == "ztd-e2b-arbiter-v3"
    assert out_md.is_file()
    assert list(out_json.parent.glob("*.tmp")) == []


def test_analyze_and_cli_fail_closed_on_misaligned_ids_or_labels(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    res_dir = tmp_path / "results"
    pred_dir = tmp_path / "preds"
    res_dir.mkdir()
    pred_dir.mkdir()

    _write_model_fixture(
        res_dir, pred_dir, "ztd-e2b-arbiter-v3", [0.05, 0.95, 0.05, 0.95], [0.05, 0.95], lw_ids=("a1", "b1")
    )
    # Swapped IDs between ref and competitor -> must fail closed!
    _write_model_fixture(
        res_dir, pred_dir, "competitor-x", [0.80, 0.95, 0.05, 0.20], [0.60, 0.95], lw_ids=("b1", "a1")
    )

    models = cdm.load_models(res_dir, pred_dir)
    with pytest.raises(ValueError, match="misaligned"):
        cdm.analyze(models, "ztd-e2b-arbiter-v3")

    rc = cdm.main(
        [
            "--results-dir", str(res_dir),
            "--preds-dir", str(pred_dir),
            "--out-json", str(tmp_path / "fail.json"),
        ]
    )
    assert rc == 2
    assert "misaligned" in capsys.readouterr().err

    # Same IDs, mismatched labels -> must also fail closed!
    _write_model_fixture(
        res_dir,
        pred_dir,
        "competitor-x",
        [0.80, 0.95, 0.05, 0.20],
        [0.60, 0.95],
        lw_ids=("a1", "b1"),
        lw_labels=(1, 0),
    )
    models_lbl = cdm.load_models(res_dir, pred_dir)
    with pytest.raises(ValueError, match="misaligned"):
        cdm.analyze(models_lbl, "ztd-e2b-arbiter-v3")
