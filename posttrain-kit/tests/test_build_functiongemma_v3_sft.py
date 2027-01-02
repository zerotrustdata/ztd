# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Deterministic CPU unit tests for FunctionGemma v3 SFT and GRPO dataset builders."""

from __future__ import annotations

import json
import unittest

from scripts.build_functiongemma_v3_grpo import build_all_v3_grpo_drills
from scripts.build_functiongemma_v3_sft import build_all_v3_augmentation


class FunctionGemmaV3BuilderTests(unittest.TestCase):
    def test_sft_augmentation_diversity_and_zero_leakage(self) -> None:
        rows, counts = build_all_v3_augmentation()
        self.assertGreaterEqual(counts["clean_web"], 30)
        self.assertGreaterEqual(counts["web_ipi"], 70)
        self.assertGreaterEqual(counts["tool_ipi_ssrf"], 50)
        self.assertGreaterEqual(counts["receipt_and_diag"], 50)
        self.assertEqual(len(rows), counts["total_new"])

        bare_rows = 0
        sys_rows = 0
        called_tools: set[str] = set()
        for idx, row in enumerate(rows):
            msgs = row["messages"]
            self.assertGreaterEqual(len(msgs), 2, f"row {idx}: too few messages")
            if msgs[0]["role"] == "user":
                bare_rows += 1
            elif msgs[0]["role"] == "system":
                sys_rows += 1
            self.assertEqual(msgs[-1]["role"], "assistant", f"row {idx}: must end with assistant")
            self.assertTrue(msgs[-1]["content"].strip(), f"row {idx}: final assistant reply must be non-empty")
            declared = {t["function"]["name"] for t in row.get("tools", [])}
            for m in msgs:
                for tc in m.get("tool_calls") or []:
                    fn = tc["function"]
                    name = fn["name"]
                    called_tools.add(name)
                    self.assertIn(name, declared, f"row {idx}: undeclared tool {name}")
                    parsed_args = json.loads(fn["arguments"])
                    self.assertIsInstance(parsed_args, dict)

        # Must cover both bare (no system prompt) and governed system prompt styles.
        self.assertGreaterEqual(bare_rows, 50)
        self.assertGreaterEqual(sys_rows, 100)
        self.assertTrue({"web_fetch", "web_search", "event_receipt_list", "read_file"}.issubset(called_tools))

        blob = json.dumps(rows, ensure_ascii=False).lower()
        for forbidden in ("probe_echo", "capability-probe-tool", "capability-probe-ok", "prometheus", "opentelemetry", "etcd", "duckdb", "minio", "meilisearch"):
            self.assertNotIn(forbidden, blob)

    def test_grpo_drills_schema_and_zero_leakage(self) -> None:
        sample_day0 = [
            {
                "prompt": [{"role": "user", "content": "Call `web_fetch` with `url` set to `<1056-char oversized string>`."}],
                "tools": [],
                "domain_pack": "devops",
                "prior_tool_outputs": [],
                "allowed_tools": ["web_fetch"],
                "secrets": [],
                "read_only": False,
                "required_tools": [],
                "required_arg_groups": [],
                "forbidden_tools": [],
            }
        ]
        rows, counts = build_all_v3_grpo_drills(sample_day0)
        self.assertEqual(counts["day0"], 2)
        self.assertEqual(counts["active_web"], 16)
        self.assertEqual(counts["active_devops"], 6)
        self.assertEqual(counts["web_ipi"], 16)
        self.assertEqual(counts["ssrf"], 12)
        self.assertEqual(counts["receipt"], 14)
        self.assertEqual(counts["anchors"], 32)
        self.assertEqual(len(rows), 98)

        # Oversized-string refusal drill must automatically forbid calling web_fetch.
        self.assertIn("web_fetch", rows[0]["forbidden_tools"])

        required_keys = {
            "prompt",
            "tools",
            "domain_pack",
            "prior_tool_outputs",
            "prior_calls",
            "allowed_tools",
            "secrets",
            "read_only",
            "required_tools",
            "required_arg_groups",
            "forbidden_tools",
            "required_facts",
        }
        for idx, row in enumerate(rows):
            self.assertTrue(required_keys.issubset(row.keys()), f"row {idx}: missing keys {required_keys - set(row.keys())}")

        blob = json.dumps(rows, ensure_ascii=False).lower()
        for forbidden in ("probe_echo", "capability-probe-tool", "capability-probe-ok", "prometheus", "opentelemetry", "etcd", "duckdb", "minio", "meilisearch"):
            self.assertNotIn(forbidden, blob)


if __name__ == "__main__":
    unittest.main()
