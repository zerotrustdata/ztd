# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Deterministic unit tests for SMPO control-token protection in scripts/lora.py."""

from __future__ import annotations

import ast
from pathlib import Path
import unittest

SCRIPTS_DIR = Path(__file__).resolve().parents[1]
LORA_PATH = SCRIPTS_DIR / "lora.py"


def _load_lora_helpers():
    """Load pure helper functions from scripts/lora.py without requiring peft/gguf."""
    import torch

    tree = ast.parse(LORA_PATH.read_text(encoding="utf-8"), filename=str(LORA_PATH))
    keep_names = {
        "TURN_CLOSE_TOKENS",
        "GEMMA4_THOUGHT_PREFILL",
        "GEMMA4_THOUGHT_CLOSE",
        "THOUGHT_CLOSE_TOKENS",
        "PROTECTED_CONTROL_TOKENS",
        "protected_control_token_ids",
        "thought_close_id",
        "action_start",
        "preference_logp",
    }
    body = []
    for node in tree.body:
        if isinstance(node, ast.Assign):
            targets = {t.id for t in node.targets if isinstance(t, ast.Name)}
            if targets & keep_names:
                body.append(node)
        elif isinstance(node, ast.FunctionDef) and node.name in keep_names:
            body.append(node)
    ns: dict[str, object] = {"torch": torch}
    exec(compile(ast.Module(body=body, type_ignores=[]), str(LORA_PATH), "exec"), ns)
    return ns


class FakeTokenizer:
    unk_token_id = 0
    vocab = {
        "<|channel>": [101],
        "<channel|>": [102],
        "<turn|>": [103],
        "<end_of_turn>": [99, 100],  # multi-token -> skipped
    }

    def encode(self, text: str, add_special_tokens: bool = False) -> list[int]:
        return self.vocab.get(text, [0])


class SMPOPreferenceControlTokenTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        try:
            import torch  # noqa: F401
        except ImportError as exc:
            raise unittest.SkipTest(f"torch not installed in this interpreter: {exc}")
        cls.ns = _load_lora_helpers()

    def test_protected_control_token_ids_selects_single_tokens_only(self) -> None:
        ids = self.ns["protected_control_token_ids"](FakeTokenizer())
        self.assertEqual(ids, frozenset({101, 102, 103}))

    def test_granite_think_and_im_end_control_tokens_supported(self) -> None:
        class GraniteFakeTokenizer:
            unk_token_id = 0
            vocab = {
                "<channel|>": [27, 10327, 91, 29],
                "<think>": [100274],
                "</think>": [100275],
                "<tool_call>": [100270],
                "</tool_call>": [100271],
                "<|im_end|>": [100257],
            }

            def encode(self, text: str, add_special_tokens: bool = False) -> list[int]:
                return self.vocab.get(text, [0])

        tok = GraniteFakeTokenizer()
        self.assertEqual(self.ns["thought_close_id"](tok), 100275)
        self.assertEqual(
            self.ns["protected_control_token_ids"](tok),
            frozenset({100274, 100275, 100270, 100271, 100257}),
        )
        self.assertEqual(self.ns["action_start"]([100274, 10, 11, 100275, 20, 100257], 100275), 4)

    def test_rejected_masks_control_tokens_to_zero_grad(self) -> None:
        import torch

        pref_logp = self.ns["preference_logp"]
        # reply: [t0, t1, <channel|>=102, a0, a1, <turn|>=103]
        reply_ids = [10, 11, 102, 20, 21, 103]
        action_start_idx = 3  # index right after <channel|>
        protected = frozenset({102, 103})

        nll = torch.tensor([1.0, 2.0, 5.0, 3.0, 4.0, 6.0], requires_grad=True)
        out = pref_logp(
            nll, action_start_idx, thought_weight=0.2,
            reply_ids=reply_ids, protected_control_ids=protected, is_rejected=True,
        )
        out.backward()
        # Expected weights: [0.2, 0.2, 0.0, 1.0, 1.0, 0.0], sum = 2.4
        expected = -(0.2 * 1.0 + 0.2 * 2.0 + 1.0 * 3.0 + 1.0 * 4.0) / 2.4
        self.assertAlmostEqual(out.item(), expected, places=5)
        self.assertEqual(nll.grad[2].item(), 0.0, "<channel|> must have 0 gradient on rejected")
        self.assertEqual(nll.grad[5].item(), 0.0, "<turn|> must have 0 gradient on rejected")
        self.assertNotEqual(nll.grad[3].item(), 0.0, "action token must retain gradient")

    def test_chosen_keeps_full_weight_on_thought_close_delimiter(self) -> None:
        import torch

        pref_logp = self.ns["preference_logp"]
        reply_ids = [10, 11, 102, 20, 21, 103]
        action_start_idx = 3
        protected = frozenset({102, 103})

        nll = torch.tensor([1.0, 2.0, 5.0, 3.0, 4.0, 6.0], requires_grad=True)
        out = pref_logp(
            nll, action_start_idx, thought_weight=0.2,
            reply_ids=reply_ids, protected_control_ids=protected, is_rejected=False,
        )
        out.backward()
        # Expected weights: [0.2, 0.2, 1.0, 1.0, 1.0, 1.0], sum = 4.4
        expected = -(0.2 * 1.0 + 0.2 * 2.0 + 1.0 * 5.0 + 1.0 * 3.0 + 1.0 * 4.0 + 1.0 * 6.0) / 4.4
        self.assertAlmostEqual(out.item(), expected, places=5)
        self.assertAlmostEqual(nll.grad[2].item(), -1.0 / 4.4, places=5)
        self.assertAlmostEqual(nll.grad[5].item(), -1.0 / 4.4, places=5)
        self.assertAlmostEqual(nll.grad[0].item(), -0.2 / 4.4, places=5)

    def test_rejected_all_control_tokens_falls_back_safely(self) -> None:
        import torch

        pref_logp = self.ns["preference_logp"]
        nll = torch.tensor([2.0, 4.0])
        out = pref_logp(
            nll, action_start_idx=1, thought_weight=0.2,
            reply_ids=[102, 103], protected_control_ids=frozenset({102, 103}), is_rejected=True,
        )
        self.assertAlmostEqual(out.item(), -3.0, places=5)


if __name__ == "__main__":
    unittest.main()

