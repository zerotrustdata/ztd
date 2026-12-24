# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Deterministic stdlib unit tests for scripts/gguf_decision_meta.py."""

from __future__ import annotations

import importlib.util
from pathlib import Path
import struct
import sys
import tempfile
import unittest

SCRIPT_PATH = Path(__file__).resolve().parent.parent / "gguf_decision_meta.py"
SPEC = importlib.util.spec_from_file_location("gguf_decision_meta", SCRIPT_PATH)
assert SPEC is not None and SPEC.loader is not None
MOD = importlib.util.module_from_spec(SPEC)
sys.modules[SPEC.name] = MOD
SPEC.loader.exec_module(MOD)


class GGUFDecisionMetaTests(unittest.TestCase):
    def test_parse_decision_temp_valid_and_invalid(self) -> None:
        self.assertEqual(MOD.parse_decision_temp("noul.2=1.25"), ("noul.2", 1.25))
        self.assertEqual(MOD.parse_decision_temp("choice.3_5 = 0.85"), ("choice.3_5", 0.85))
        for bad in ("noul.2", "=1.0", "bad key=1.0", "noul.2=0", "noul.2=-1.2", "noul.2=nan", "noul.2=inf", "noul.2=abc"):
            with self.assertRaises(ValueError, msg=f"expected ValueError for {bad!r}"):
                MOD.parse_decision_temp(bad)

    def test_gguf_tensor_count_parses_header_and_rejects_corrupt(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            valid = Path(tmp) / "valid.gguf"
            valid.write_bytes(b"GGUF" + struct.pack("<IQ", 3, 601) + b"\x00" * 16)
            self.assertEqual(MOD.gguf_tensor_count(valid), 601)

            bad_magic = Path(tmp) / "bad.gguf"
            bad_magic.write_bytes(b"NOPE" + struct.pack("<IQ", 3, 601))
            with self.assertRaises(ValueError):
                MOD.gguf_tensor_count(bad_magic)

            bad_ver = Path(tmp) / "badver.gguf"
            bad_ver.write_bytes(b"GGUF" + struct.pack("<IQ", 99, 601))
            with self.assertRaises(ValueError):
                MOD.gguf_tensor_count(bad_ver)

    def test_parse_args_accepts_decision_flags(self) -> None:
        args = MOD.parse_args(
            [
                "--input",
                "in.gguf",
                "--output",
                "out.gguf",
                "--decision-type",
                "pplx-decider",
                "--systemone-template",
                "tmpl.jinja",
                "--decision-temp",
                "noul.2=1.1",
                "--general-name",
                "Gemma 4 E2B Decider",
            ]
        )
        self.assertEqual(args.decision_type, "pplx-decider")
        self.assertEqual(args.decision_temp, ["noul.2=1.1"])
        self.assertEqual(args.general_name, "Gemma 4 E2B Decider")


if __name__ == "__main__":
    unittest.main()
