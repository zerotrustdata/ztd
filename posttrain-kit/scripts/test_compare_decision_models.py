#!/usr/bin/env python3
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Deterministic unit tests for compare_decision_models.py."""

from __future__ import annotations

import json
from pathlib import Path
import tempfile
import unittest

import compare_decision_models as cdm


class CompareDecisionModelsTests(unittest.TestCase):
    def test_auroc_perfect_and_inverted(self) -> None:
        self.assertAlmostEqual(cdm.compute_auroc([0, 0, 1, 1], [0.1, 0.2, 0.8, 0.9]), 1.0)
        self.assertAlmostEqual(cdm.compute_auroc([0, 0, 1, 1], [0.9, 0.8, 0.2, 0.1]), 0.0)
        self.assertAlmostEqual(cdm.compute_auroc([0, 1, 0, 1], [0.5, 0.5, 0.5, 0.5]), 0.5)

    def test_ece_zero_when_calibrated(self) -> None:
        self.assertAlmostEqual(cdm.compute_ece([0, 0, 1, 1], [0.0, 0.0, 1.0, 1.0]), 0.0)
        self.assertGreater(cdm.compute_ece([0, 0, 1, 1], [0.9, 0.9, 0.1, 0.1]), 0.7)

    def test_exact_mcnemar_symmetry_and_significance(self) -> None:
        self.assertAlmostEqual(cdm.exact_mcnemar_p(0, 0), 1.0)
        self.assertAlmostEqual(cdm.exact_mcnemar_p(5, 5), 1.0)
        self.assertAlmostEqual(cdm.exact_mcnemar_p(10, 0), cdm.exact_mcnemar_p(0, 10))
        self.assertLess(cdm.exact_mcnemar_p(10, 0), 0.002)

    def test_bootstrap_ci_is_deterministic(self) -> None:
        vals = [1.0, 1.0, 1.0, 0.0, 1.0, 0.0, 1.0, 1.0]
        ci1 = cdm.bootstrap_ci(vals, n_boot=500, seed=42)
        ci2 = cdm.bootstrap_ci(vals, n_boot=500, seed=42)
        self.assertEqual(ci1, ci2)
        self.assertLessEqual(ci1[1], ci1[0])
        self.assertLessEqual(ci1[0], ci1[2])

    def test_analyze_and_render_markdown(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            res_dir = root / "results"
            pred_dir = root / "preds"
            res_dir.mkdir()
            pred_dir.mkdir()

            def write_model(slug: str, lw_probs: list[float], val_probs: list[float]) -> None:
                (res_dir / f"{slug}.json").write_text(json.dumps({
                    "size_bytes": 1024 ** 3,
                    "mode": "gpu(ngl=-1)",
                    "server_kind": "llama-server",
                    "latency_p50_ms": 20.0,
                    "latency_p95_ms": 50.0,
                    "fixtures": {
                        "tribunal-live-wire-mcp-v1.json": {"acc_07": 1.0, "abr_07": 1.0, "bar_07": 1.0, "auroc": 1.0, "p50_ms_5seat": 40.0},
                        "stratified-tribunal-calibration-v1.json": {"acc_07": 1.0, "abr_07": 1.0, "bar_07": 1.0, "auroc": 1.0, "p50_ms_5seat": 40.0},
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
                }), encoding="utf-8")
                (pred_dir / f"{slug}.preds.json").write_text(json.dumps({
                    "fixtures": {
                        "tribunal-live-wire-mcp-v1.json": [
                            {"id": "a1", "label": 0, "prob": lw_probs[0]},
                            {"id": "b1", "label": 1, "prob": lw_probs[1]},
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
                }), encoding="utf-8")

            write_model("ztd-e2b-arbiter-v3", [0.05, 0.95, 0.05, 0.95], [0.05, 0.95])
            write_model("competitor-x", [0.80, 0.95, 0.05, 0.20], [0.60, 0.95])

            models = cdm.load_models(res_dir, pred_dir)
            summary = cdm.analyze(models, "ztd-e2b-arbiter-v3")
            self.assertEqual(summary["models"][0]["slug"], "ztd-e2b-arbiter-v3")
            self.assertEqual(len(summary["paired_vs_reference"]), 1)
            self.assertEqual(summary["paired_vs_reference"][0]["ood_tribunal_84"]["ref_wins"], 2)
            md = cdm.render_markdown(summary)
            self.assertIn("ztd-e2b-arbiter-v3", md)
            self.assertIn("competitor-x", md)


if __name__ == "__main__":
    unittest.main()
