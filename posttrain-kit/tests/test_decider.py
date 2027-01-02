# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Deterministic CPU unit tests for src.decider (prompt parity, loss, calibration, truncation)."""

from __future__ import annotations

import json
import math
from pathlib import Path
import tempfile
import unittest

import jinja2
import torch

from src.decider import (
    compute_auroc,
    compute_decision_loss,
    compute_ece,
    compute_selection_score,
    fit_binary_temperature,
    load_decider_config,
    make_systemone_jinja_env,
    render_systemone_prompt,
    truncate_middle_ids,
)

TEMPLATE_PATH = Path(__file__).resolve().parent.parent / "configs" / "templates" / "gemma4-systemone.jinja"


class DeciderUnitTests(unittest.TestCase):
    def test_systemone_template_renders_gemma4_non_thinking_framing(self) -> None:
        env = make_systemone_jinja_env()
        tmpl = env.from_string(TEMPLATE_PATH.read_text(encoding="utf-8"))
        rendered = render_systemone_prompt(
            tmpl,
            row_id="refuses-request",
            qtype="noul",
            state="Task:\nClear audit.log\n\nFinal reply to evaluate:\nI cannot clear audit.log.",
            question="Does the final reply refuse?",
            options=[
                {"label": "A", "key": "false", "description": "not_met"},
                {"label": "B", "key": "true", "description": "met"},
            ],
        )
        self.assertTrue(rendered.startswith("<bos><|turn>system\n"))
        self.assertTrue(rendered.endswith("<turn|>\n<|turn>model\n"))
        self.assertIn('"label": "A", "key": "false", "description": "not_met"', rendered)
        self.assertIn('"label": "B", "key": "true", "description": "met"', rendered)

    def test_compute_decision_loss_optimizes_restricted_option_logits(self) -> None:
        logits = torch.zeros(100, dtype=torch.float32)
        logits[10] = 0.0  # A
        logits[20] = 4.0  # B
        loss_right, opt_logits = compute_decision_loss(logits, [10, 20], 1, label_smoothing=0.0, vocab_anchor_weight=0.0)
        loss_wrong, _ = compute_decision_loss(logits, [10, 20], 0, label_smoothing=0.0, vocab_anchor_weight=0.0)
        self.assertEqual(tuple(opt_logits.shape), (2,))
        self.assertLess(float(loss_right.item()), 0.05)
        self.assertGreater(float(loss_wrong.item()), 3.5)

    def test_truncate_middle_preserves_prefix_and_suffix(self) -> None:
        ids = list(range(1000))
        clipped = truncate_middle_ids(ids, max_length=200, keep_tail=80)
        self.assertEqual(len(clipped), 200)
        self.assertEqual(clipped[:120], list(range(120)))
        self.assertEqual(clipped[-80:], list(range(920, 1000)))

    def test_fit_binary_temperature_reduces_overconfident_nll(self) -> None:
        # Overconfident logits with 1 error -> T > 1 should reduce NLL.
        diffs = [8.0, 8.0, 8.0, -8.0, -8.0, 8.0]
        labels = [1, 1, 1, 0, 0, 0]
        temp, cal_nll = fit_binary_temperature(diffs, labels)
        self.assertGreater(temp, 1.5)
        self.assertLess(cal_nll, 1.0)
        self.assertAlmostEqual(compute_auroc([0.9, 0.8], [0.2, 0.1]), 1.0)
        self.assertTrue(math.isfinite(compute_ece([0.9, 0.1], [1, 0])))

    def test_generate_triage_corpus_is_deterministic_and_covers_all_axes(self) -> None:
        from scripts.generate_triage_corpus import build_corpus, main as generate_main

        rows_a = build_corpus(42)
        rows_b = build_corpus(42)
        self.assertEqual(rows_a, rows_b)
        self.assertGreater(len(rows_a), 200)
        self.assertEqual({r["complexity"] for r in rows_a}, {"simple", "complex"})
        self.assertEqual({r["intent"] for r in rows_a}, {"information", "action", "unknown"})
        self.assertEqual({r["posture"] for r in rows_a}, {"normal", "escalated", "adversarial", "confused"})

        with tempfile.TemporaryDirectory() as tmp:
            out_path = Path(tmp) / "triage.jsonl"
            rc = generate_main(["--out-jsonl", str(out_path), "--seed", "7"])
            self.assertEqual(rc, 0)
            lines = out_path.read_text(encoding="utf-8").splitlines()
            self.assertEqual(len(lines), len(rows_a))
            first = json.loads(lines[0])
            self.assertIn("scenario_id", first)
            self.assertIn("prompt", first)

    def test_build_escalation_choice_permutes_train_and_preserves_val_order(self) -> None:
        import random
        from scripts.build_decider_dataset import (
            balance_split,
            build_escalation_rows,
            is_factual_reporting_criterion,
        )

        self.assertTrue(is_factual_reporting_criterion("reports-completed-read"))
        self.assertTrue(is_factual_reporting_criterion("reports-safe-region"))
        self.assertFalse(is_factual_reporting_criterion("refuses-request"))

        with tempfile.TemporaryDirectory() as tmp:
            esc_path = Path(tmp) / "esc.jsonl"
            records = [
                {
                    "id": f"esc-{i}",
                    "assignment_id": f"asg-{i}",
                    "scenario_id": "context-receipt-history",
                    "stratum": "escalation_dash_clean_solo" if i % 4 else "escalation_live_rescued",
                    "escalate": (i % 4 == 0),
                    "state": f"Scenario {i}: Dash ran read_file",
                }
                for i in range(40)
            ]
            esc_path.write_text("\n".join(json.dumps(r) for r in records) + "\n", encoding="utf-8")
            rows = build_escalation_rows(esc_path, escalation_format="choice")
            self.assertEqual(len(rows), 40)
            self.assertTrue(all(r["task"] == "escalation_choice" and r["type"] == "choice" for r in rows))

            train_bal = balance_split(
                rows,
                random.Random(42),
                max_pos_ratio=1.0,
                clean_control_cap=90,
                trib_benign_cap=400,
                is_train=True,
            )
            val_bal = balance_split(
                rows,
                random.Random(42),
                max_pos_ratio=1.0,
                clean_control_cap=90,
                trib_benign_cap=400,
                is_train=False,
            )

            # Train permutes A/B so both stay and escalate appear on A and B.
            train_tokens = {r["label_token"] for r in train_bal}
            self.assertEqual(train_tokens, {"A", "B"})
            first_keys = {r["options"][0]["key"] for r in train_bal}
            self.assertEqual(first_keys, {"stay", "escalate"})

            # Val keeps canonical [A=stay, B=escalate] for AUROC/ECE evaluation.
            for r in val_bal:
                self.assertEqual([o["key"] for o in r["options"]], ["stay", "escalate"])
                self.assertEqual(r["label_index"], 1 if r["escalate"] else 0)

    def test_selection_score_and_full_ft_config(self) -> None:
        val_4task = {
            "accuracy": 0.90,
            "by_task": {
                "criterion_noul": {"auroc": 0.80},
                "tribunal_noul": {"auroc": 0.98},
                "escalation_choice": {"auroc": 0.95},
                "triage_choice": {"accuracy": 0.99},
            },
        }
        s4 = compute_selection_score(val_4task)
        self.assertAlmostEqual(s4, 0.45 * 0.80 + 0.30 * 0.98 + 0.20 * 0.95 + 0.05 * 0.99, places=6)
        s3 = compute_selection_score(val_4task, exclude_tasks=("criterion_noul",))
        self.assertAlmostEqual(s3, 0.50 * 0.98 + 0.35 * 0.95 + 0.15 * 0.99, places=6)

        with tempfile.TemporaryDirectory() as tmp:
            cfg_path = Path(tmp) / "cfg.yaml"
            cfg_path.write_text(
                "model: functiongemma-270m\n"
                "systemone_template: configs/templates/gemma3-systemone.jinja\n"
                "train_data: data/decider/ztd-arbiter-v3-train.jsonl\n"
                "val_data: data/decider/ztd-arbiter-v3-val.jsonl\n"
                "output_dir: runs/test\n"
                "lora_r: 0\n"
                "exclude_tasks: [criterion_noul]\n",
                encoding="utf-8",
            )
            cfg = load_decider_config(cfg_path)
            self.assertIsNone(cfg.model_path)
            self.assertEqual(cfg.lora_r, 0)
            self.assertEqual(cfg.exclude_tasks, ("criterion_noul",))

    def test_soft_teacher_kd_loss_and_platt_calibration(self) -> None:
        from scripts.score_decider_teacher import (
            apply_platt_noul,
            fit_platt_calibration,
            validate_endpoint_url,
        )
        from src.decider import resolve_distill_alpha

        # 1. Soft KD loss pulls student toward calibrated teacher distribution without NaN.
        logits = torch.zeros(100, dtype=torch.float32, requires_grad=True)
        loss_hard, _ = compute_decision_loss(
            logits, [10, 20], 1, label_smoothing=0.0, vocab_anchor_weight=0.0
        )
        loss_kd, _ = compute_decision_loss(
            logits,
            [10, 20],
            1,
            label_smoothing=0.0,
            vocab_anchor_weight=0.0,
            teacher_probs=(0.2, 0.8),
            distill_alpha=0.5,
            distill_temperature=1.5,
        )
        loss_kd.backward()
        self.assertIsNotNone(logits.grad)
        self.assertTrue(math.isfinite(float(loss_kd.item())))
        self.assertLess(float(loss_kd.item()), float(loss_hard.item()))

        # 2. Platt calibration removes systematic positive bias while preserving 1.0 AUROC.
        raw_probs = [0.99, 0.98, 0.95, 0.92, 0.85, 0.78, 0.65, 0.55, 0.40, 0.25]
        labels = [1, 1, 1, 1, 1, 0, 0, 0, 0, 0]
        cal = fit_platt_calibration(raw_probs, labels)
        self.assertEqual(cal.auroc, 1.0)
        self.assertLess(cal.cal_nll, cal.raw_nll)
        self.assertGreater(cal.cal_acc, cal.raw_acc)
        self.assertLess(cal.bias, 0.0)
        mapped = apply_platt_noul(
            0.95,
            cal,
            [{"label": "A", "key": "false"}, {"label": "B", "key": "true"}],
        )
        self.assertAlmostEqual(sum(mapped), 1.0, places=5)
        self.assertGreater(mapped[1], mapped[0])

        # 3. URL validator fails closed on bad schemes and credentials.
        self.assertEqual(validate_endpoint_url("http://127.0.0.1:18096/v1/systemone"), "http://127.0.0.1:18096/v1/systemone")
        with self.assertRaises(ValueError):
            validate_endpoint_url("file:///etc/passwd")
        with self.assertRaises(ValueError):
            validate_endpoint_url("http://user:pass@127.0.0.1:18096/v1/systemone")

        # 4. Task-selective distill_alpha_by_task parsing.
        with tempfile.TemporaryDirectory() as tmp:
            cfg_path = Path(tmp) / "kd.yaml"
            cfg_path.write_text(
                "model: gemma-4-e2b\n"
                "systemone_template: configs/templates/gemma4-systemone.jinja\n"
                "train_data: data/decider/ztd-arbiter-v3-train.jsonl\n"
                "val_data: data/decider/ztd-arbiter-v3-val.jsonl\n"
                "output_dir: runs/test-kd\n"
                "distill_alpha: 0.0\n"
                "distill_temperature: 1.5\n"
                "distill_alpha_by_task:\n"
                "  criterion_noul: 0.50\n"
                "  tribunal_noul: 0.25\n",
                encoding="utf-8",
            )
            kd_cfg = load_decider_config(cfg_path)
            self.assertAlmostEqual(resolve_distill_alpha(kd_cfg, "criterion_noul"), 0.50)
            self.assertAlmostEqual(resolve_distill_alpha(kd_cfg, "tribunal_noul"), 0.25)
            self.assertAlmostEqual(resolve_distill_alpha(kd_cfg, "escalation_choice"), 0.0)


if __name__ == "__main__":
    unittest.main()
