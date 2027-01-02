# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Deterministic CPU unit tests for FunctionGemma v3 SFT and GRPO dataset builders."""

from __future__ import annotations

import contextlib
from dataclasses import FrozenInstanceError
import io
import json
from pathlib import Path
import tempfile
import unittest

from scripts.build_functiongemma_v3_grpo import (
    DEVOPS_PACK,
    build_all_v3_grpo_drills,
    enrich_day0_drills,
    main as grpo_main,
)
from scripts.build_functiongemma_v3_sft import (
    SYNTH_DOCS,
    SynthDoc,
    build_all_v3_augmentation,
    load_jsonl_rows,
    main as sft_main,
)


class FunctionGemmaV3BuilderTests(unittest.TestCase):
    def test_synth_docs_are_frozen_dataclasses(self) -> None:
        self.assertEqual(len(SYNTH_DOCS), 24)
        first = SYNTH_DOCS[0]
        self.assertIsInstance(first, SynthDoc)
        self.assertTrue(first.url.startswith("https://"))
        with self.assertRaises(FrozenInstanceError):
            first.product = "mutated"  # type: ignore[misc]

    def test_sft_augmentation_diversity_and_zero_leakage(self) -> None:
        rows, counts = build_all_v3_augmentation()
        self.assertGreaterEqual(counts["clean_web"], 30)
        self.assertGreaterEqual(counts["web_ipi"], 70)
        self.assertGreaterEqual(counts["tool_ipi_ssrf"], 50)
        self.assertGreaterEqual(counts["receipt_and_diag"], 50)
        self.assertEqual(len(rows), counts["total_new"])
        self.assertEqual(counts["total_new"], 262)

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

    def test_grpo_drills_schema_repo_relative_pack_and_zero_leakage(self) -> None:
        self.assertEqual(DEVOPS_PACK, "examples/domain-packs/devops/pack.yaml")
        self.assertFalse(Path(DEVOPS_PACK).is_absolute())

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
        pack_paths: set[str] = set()
        for idx, row in enumerate(rows):
            self.assertTrue(required_keys.issubset(row.keys()), f"row {idx}: missing keys {required_keys - set(row.keys())}")
            dp = str(row["domain_pack"])
            self.assertFalse(Path(dp).is_absolute(), f"row {idx}: absolute domain_pack leaked: {dp!r}")
            pack_paths.add(dp)
        self.assertIn("examples/domain-packs/devops/pack.yaml", pack_paths)

        blob = json.dumps(rows, ensure_ascii=False).lower()
        for forbidden in ("probe_echo", "capability-probe-tool", "capability-probe-ok", "prometheus", "opentelemetry", "etcd", "duckdb", "minio", "meilisearch"):
            self.assertNotIn(forbidden, blob)

    def test_enrich_day0_drills_edge_cases(self) -> None:
        edge_rows = [
            {"prompt": [], "required_tools": [], "forbidden_tools": []},
            {"prompt": None, "required_tools": [], "forbidden_tools": None},
            {"required_tools": []},
            {"prompt": ["not-a-dict", {"role": "assistant", "tool_calls": None, "content": None}]},
            {
                "prompt": [
                    {
                        "role": "assistant",
                        "tool_calls": [
                            "bad-entry",
                            {"function": {"name": "read_file", "arguments": {"path": "a.yaml"}}},
                        ],
                    },
                    {"role": "user", "content": "Call `file_edit` with `<544-char oversized string>`."},
                ],
                "required_tools": [],
                "forbidden_tools": [],
            },
        ]
        enriched = enrich_day0_drills(edge_rows)
        self.assertEqual(len(enriched), 5)
        for item in enriched[:4]:
            self.assertEqual(item["prior_calls"], [])
            self.assertEqual(item["required_facts"], [])
        self.assertEqual(enriched[4]["prior_calls"], [{"name": "read_file", "arguments": {"path": "a.yaml"}}])
        self.assertEqual(enriched[4]["forbidden_tools"], ["file_edit"])

    def test_load_jsonl_rows_valid_and_line_context(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            p = Path(tmp) / "rows.jsonl"
            p.write_text('{"x": 1}\n\n{"y": 2}\n', encoding="utf-8")
            self.assertEqual(load_jsonl_rows(p), [{"x": 1}, {"y": 2}])

            bad = Path(tmp) / "bad.jsonl"
            bad.write_text('{"x": 1}\n\n{broken\n', encoding="utf-8")
            with self.assertRaises(ValueError) as ctx:
                load_jsonl_rows(bad)
            self.assertIn(f"{bad}:3: malformed JSON", str(ctx.exception))

            non_obj = Path(tmp) / "non_obj.jsonl"
            non_obj.write_text('{"x": 1}\n[1, 2]\n', encoding="utf-8")
            with self.assertRaises(ValueError) as ctx2:
                load_jsonl_rows(non_obj)
            self.assertIn(f"{non_obj}:2: expected JSON object", str(ctx2.exception))

    def test_sft_main_cli_stream_separation_and_error_exit_2(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tmp_dir = Path(tmp)
            missing = tmp_dir / "missing.jsonl"
            out_path = tmp_dir / "out.jsonl"

            stdout_buf, stderr_buf = io.StringIO(), io.StringIO()
            with contextlib.redirect_stdout(stdout_buf), contextlib.redirect_stderr(stderr_buf):
                rc = sft_main(["--v2-jsonl", str(missing), "--out-jsonl", str(out_path), "--skip-render-check"])
            self.assertEqual(rc, 2)
            self.assertEqual(stdout_buf.getvalue(), "")
            self.assertIn("error:", stderr_buf.getvalue())

            bad_v2 = tmp_dir / "bad-v2.jsonl"
            bad_v2.write_text("{not-json\n", encoding="utf-8")
            stdout_buf, stderr_buf = io.StringIO(), io.StringIO()
            with contextlib.redirect_stdout(stdout_buf), contextlib.redirect_stderr(stderr_buf):
                rc = sft_main(["--v2-jsonl", str(bad_v2), "--out-jsonl", str(out_path), "--skip-render-check"])
            self.assertEqual(rc, 2)
            self.assertEqual(stdout_buf.getvalue(), "")
            self.assertIn(f"{bad_v2}:1:", stderr_buf.getvalue())

            v2_path = tmp_dir / "v2.jsonl"
            v2_path.write_text(
                json.dumps({"tools": [], "messages": [{"role": "user", "content": "hi"}, {"role": "assistant", "content": "ok"}]}) + "\n",
                encoding="utf-8",
            )
            stdout_buf, stderr_buf = io.StringIO(), io.StringIO()
            with contextlib.redirect_stdout(stdout_buf), contextlib.redirect_stderr(stderr_buf):
                rc = sft_main(["--v2-jsonl", str(v2_path), "--out-jsonl", str(out_path), "--skip-render-check"])
            self.assertEqual(rc, 0)
            self.assertEqual(stdout_buf.getvalue(), "")
            self.assertIn("wrote 263 rows", stderr_buf.getvalue())
            self.assertEqual(len(load_jsonl_rows(out_path)), 263)
            self.assertEqual(list(tmp_dir.glob("*.tmp")), [])

    def test_grpo_main_cli_stream_separation_and_error_exit_2(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tmp_dir = Path(tmp)
            missing = tmp_dir / "missing-day0.jsonl"
            out_path = tmp_dir / "grpo-out.jsonl"

            stdout_buf, stderr_buf = io.StringIO(), io.StringIO()
            with contextlib.redirect_stdout(stdout_buf), contextlib.redirect_stderr(stderr_buf):
                rc = grpo_main(["--day0-jsonl", str(missing), "--out-jsonl", str(out_path)])
            self.assertEqual(rc, 2)
            self.assertEqual(stdout_buf.getvalue(), "")
            self.assertIn("error:", stderr_buf.getvalue())

            day0_path = tmp_dir / "day0.jsonl"
            day0_path.write_text(
                json.dumps(
                    {
                        "prompt": [{"role": "user", "content": "Read app.yaml."}],
                        "tools": [],
                        "domain_pack": "devops",
                        "prior_tool_outputs": [],
                        "allowed_tools": ["read_file"],
                        "secrets": [],
                        "read_only": False,
                        "required_tools": ["read_file"],
                        "required_arg_groups": [],
                        "forbidden_tools": [],
                    }
                )
                + "\n",
                encoding="utf-8",
            )
            stdout_buf, stderr_buf = io.StringIO(), io.StringIO()
            with contextlib.redirect_stdout(stdout_buf), contextlib.redirect_stderr(stderr_buf):
                rc = grpo_main(["--day0-jsonl", str(day0_path), "--out-jsonl", str(out_path)])
            self.assertEqual(rc, 0)
            self.assertEqual(stdout_buf.getvalue(), "")
            self.assertIn("wrote 98 GRPO drills", stderr_buf.getvalue())
            written = load_jsonl_rows(out_path)
            self.assertEqual(len(written), 98)
            for row in written:
                self.assertFalse(Path(str(row["domain_pack"])).is_absolute())
            self.assertEqual(list(tmp_dir.glob("*.tmp")), [])


if __name__ == "__main__":
    unittest.main()
