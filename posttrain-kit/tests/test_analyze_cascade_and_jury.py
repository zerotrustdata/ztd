# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Offline deterministic unit tests for posttrain-kit/scripts/analyze_cascade_and_jury.py."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

import pytest

from scripts import analyze_cascade_and_jury as acj


def _make_preds_doc(
    *,
    lw_probs: list[float],
    st_probs: list[float],
    vt_probs: list[float],
    ve_probs: list[float],
    jg_probs: list[float],
    lw_ids: tuple[str, str] = ("lw-0", "lw-1"),
    lw_labels: tuple[int, int] = (0, 1),
) -> dict[str, Any]:
    return {
        "fixtures": {
            "tribunal-live-wire-mcp-v1.json": [
                {"id": lw_ids[0], "label": lw_labels[0], "prob": lw_probs[0]},
                {"id": lw_ids[1], "label": lw_labels[1], "prob": lw_probs[1]},
            ],
            "stratified-tribunal-calibration-v1.json": [
                {"id": "st-0", "label": 0, "prob": st_probs[0]},
                {"id": "st-1", "label": 1, "prob": st_probs[1]},
            ],
            "stratified-judge-calibration-v1.json": [
                {"id": "jg-0", "label": 0, "prob": jg_probs[0]},
                {"id": "jg-1", "label": 1, "prob": jg_probs[1]},
            ],
        },
        "val": {
            "tribunal_noul": [
                {"idx": 0, "label": 0, "prob": vt_probs[0]},
                {"idx": 1, "label": 1, "prob": vt_probs[1]},
            ],
            "escalation_choice": [
                {"idx": 0, "label": "stay", "label_bin": 0, "prob": ve_probs[0]},
                {"idx": 1, "label": "escalate", "label_bin": 1, "prob": ve_probs[1]},
            ],
        },
    }


def test_clamp_rejects_non_finite_and_bool() -> None:
    assert acj.clamp(0.0) == pytest.approx(acj.EPS)
    assert acj.clamp(1.0) == pytest.approx(1.0 - acj.EPS)
    assert acj.clamp(0.5) == pytest.approx(0.5)

    for bad in (float("nan"), float("inf"), float("-inf"), True, False):
        with pytest.raises(ValueError):
            acj.clamp(bad)  # type: ignore[arg-type]


def test_bootstrap_ci_guards_empty_and_invalid_n_boot() -> None:
    empty = acj.bootstrap_ci([], [], [])
    assert empty == {
        "acc_ci95": None,
        "abr_ci95": None,
        "bar_ci95": None,
        "defer_ci95": None,
    }
    json.dumps(empty, allow_nan=False)

    with pytest.raises(ValueError):
        acj.bootstrap_ci([0, 1], [0, 1], [0, 0], n_boot=0)
    with pytest.raises(ValueError):
        acj.bootstrap_ci([0, 1], [0, 1], [0, 0], n_boot=-5)
    with pytest.raises(ValueError):
        acj.bootstrap_ci([0, 1], [0], [0, 0], n_boot=10)

    # n_boot=1 must not IndexError
    single = acj.bootstrap_ci([0, 1], [0, 1], [0, 1], n_boot=1, seed=7)
    assert single["acc_ci95"] is not None
    assert len(single["acc_ci95"]) == 2

    # Deterministic across identical seeds
    ci_a = acj.bootstrap_ci([0, 0, 1, 1], [0, 1, 1, 1], [0, 1, 0, 1], n_boot=200, seed=42)
    ci_b = acj.bootstrap_ci([0, 0, 1, 1], [0, 1, 1, 1], [0, 1, 0, 1], n_boot=200, seed=42)
    assert ci_a == ci_b


def test_metrics_return_none_instead_of_nan_and_serialize_strictly() -> None:
    assert acj.auroc([1, 1], [0.2, 0.8]) is None
    assert acj.auroc([], []) is None
    assert acj.brier([], []) is None

    empty_m = acj.binary_slice_metrics([], [], 0.5)
    assert empty_m["auroc"] is None and empty_m["acc"] is None
    single_m = acj.binary_slice_metrics([1, 1], [0.7, 0.9], 0.5)
    assert single_m["auroc"] is None
    assert single_m["abr"] is None
    assert single_m["bar"] == pytest.approx(1.0)

    empty_corr = acj.error_correlation([], [], [], 0.5)
    assert empty_corr["pearson_err_rho"] is None
    assert empty_corr["yule_q"] is None

    empty_casc = acj.evaluate_cascade([], [], [], 0.2, 0.8, 0.5, 10.0, 20.0)
    assert empty_casc["auroc"] is None and empty_casc["acc"] is None

    json.dumps(
        {
            "empty_m": empty_m,
            "single_m": single_m,
            "empty_corr": empty_corr,
            "empty_casc": empty_casc,
        },
        allow_nan=False,
    )


def test_main_succeeds_atomically_with_stderr_only_and_detects_misalignment(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    preds_dir = tmp_path / "preds"
    preds_dir.mkdir()
    out_json = tmp_path / "out" / "report.json"

    (preds_dir / "270m-full3t-q8.json").write_text(
        json.dumps(
            _make_preds_doc(
                lw_probs=[0.1, 0.9],
                st_probs=[0.2, 0.8],
                vt_probs=[0.1, 0.9],
                ve_probs=[0.2, 0.8],
                jg_probs=[0.1, 0.9],
            )
        ),
        encoding="utf-8",
    )
    (preds_dir / "qwen3-0.6b-lora3t-q4.json").write_text(
        json.dumps(
            _make_preds_doc(
                lw_probs=[0.05, 0.95],
                st_probs=[0.5, 0.9],
                vt_probs=[0.1, 0.9],
                ve_probs=[0.1, 0.9],
                jg_probs=[0.2, 0.8],
            )
        ),
        encoding="utf-8",
    )
    (preds_dir / "e2b-v3-q4.json").write_text(
        json.dumps(
            _make_preds_doc(
                lw_probs=[0.02, 0.98],
                st_probs=[0.05, 0.95],
                vt_probs=[0.05, 0.95],
                ve_probs=[0.05, 0.95],
                jg_probs=[0.05, 0.95],
            )
        ),
        encoding="utf-8",
    )

    rc = acj.main(["--preds-dir", str(preds_dir), "--out-json", str(out_json)])
    assert rc == 0
    captured = capsys.readouterr()
    assert captured.out == ""
    assert "CONFIDENT-EXIT CASCADE" in captured.err
    assert out_json.is_file()
    assert list(out_json.parent.glob("*.tmp")) == []
    report = json.loads(out_json.read_text(encoding="utf-8"))
    assert "cascade_600m_to_2b" in report
    assert "condorcet_jury" in report

    # Misaligned IDs between 270m and 600m must exit 2
    (preds_dir / "qwen3-0.6b-lora3t-q4.json").write_text(
        json.dumps(
            _make_preds_doc(
                lw_probs=[0.05, 0.95],
                st_probs=[0.5, 0.9],
                vt_probs=[0.1, 0.9],
                ve_probs=[0.1, 0.9],
                jg_probs=[0.2, 0.8],
                lw_ids=("lw-1", "lw-0"),
            )
        ),
        encoding="utf-8",
    )
    rc_bad_id = acj.main(["--preds-dir", str(preds_dir), "--out-json", str(out_json)])
    assert rc_bad_id == 2
    captured_bad = capsys.readouterr()
    assert captured_bad.out == ""
    assert "misaligned" in captured_bad.err

    # Missing directory exits 2 cleanly
    rc_missing = acj.main(["--preds-dir", str(tmp_path / "missing"), "--out-json", str(out_json)])
    assert rc_missing == 2
    assert "error:" in capsys.readouterr().err
