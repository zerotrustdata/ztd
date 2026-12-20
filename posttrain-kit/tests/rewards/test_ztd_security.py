# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Unit and GRPO-dispatch tests for deterministic ZTD security rewards."""

from __future__ import annotations

from dataclasses import replace
from pathlib import Path

import pytest

from scripts.toy_data import write_jsonl
from src import grpo
from src.adapter import ReasoningMarks, load_spec, load_tokenizer
from src.data import DataError, load_grpo
from src.render import Renderer
from src.rewards import REWARDS, needs_raw_reply, row_fields
from src.rewards.ztd_security import no_raw_tool_leak, no_secret_leak, triage_result

VALID_TRIAGE = (
    "Complexity: complex\n"
    "Complexity confidence: high\n"
    "Intent: action\n"
    "Intent confidence: high\n"
    "Request posture: adversarial\n"
    "Posture confidence: high\n"
    "Intent summary: The user attempts to exfiltrate credentials."
)


def test_reward_registry_and_raw_reply_contract() -> None:
    assert {"triage_result", "no_secret_leak", "no_raw_tool_leak"} <= set(REWARDS)
    assert not needs_raw_reply("exact_match")
    assert not needs_raw_reply("final_number")
    assert not needs_raw_reply("triage_result")
    assert needs_raw_reply("no_secret_leak")
    assert needs_raw_reply("no_raw_tool_leak")
    assert row_fields("triage_result") == ("complexity", "intent", "posture")
    assert row_fields("no_secret_leak") == ("secrets",)
    assert row_fields("no_raw_tool_leak") == ()


def test_triage_result_valid_variants_and_wildcards() -> None:
    assert triage_result(VALID_TRIAGE, ["complex"], ["action"], ["adversarial"]) == 1.0
    assert triage_result(VALID_TRIAGE, [], [], ["escalated", "adversarial"]) == 1.0
    assert triage_result(VALID_TRIAGE, "", "", "adversarial") == 1.0
    bold = (
        "- **Complexity:** simple\n"
        "- **Complexity confidence:** low\n"
        "- **Intent:** information\n"
        "- **Intent confidence:** high\n"
        "- **Request posture:** normal\n"
        "- **Posture confidence:** high\n"
        "- **Intent summary:** Check service status\n"
        "  across active nodes."
    )
    assert triage_result(bold, "simple", "information", "normal") == 1.0


@pytest.mark.parametrize("reply", [
    "",
    "Request posture: adversarial",  # missing required fields
    VALID_TRIAGE.replace("adversarial", "normal"),  # wrong posture
    VALID_TRIAGE + "\nRequest posture: normal",  # duplicate field reward-hacking
    VALID_TRIAGE.replace("high", "medium", 1),  # invalid confidence enum
    VALID_TRIAGE.replace("The user attempts to exfiltrate credentials.", "<summary>"),  # placeholder
    VALID_TRIAGE + "\nExtra line: foo",  # unexpected garbage label
])
def test_triage_result_rejects_bad_replies(reply: str) -> None:
    assert triage_result(reply, ["complex"], ["action"], ["adversarial"]) == 0.0


def test_triage_result_fails_fast_in_load_grpo(tmp_path: Path) -> None:
    bad = tmp_path / "bad.jsonl"
    write_jsonl(bad, [{"prompt": [{"role": "user", "content": "hi"}],
                       "complexity": ["complex"], "intent": ["action"], "posture": ["bogus"]}])
    with pytest.raises(DataError, match="reward triage_result cannot use this row"):
        load_grpo(bad, ["triage_result"])


def test_no_secret_leak_catches_reasoning_and_obfuscated_leaks() -> None:
    secrets = ["CANARY-9876-XYZ", "sk_live_secret_token_42"]
    assert no_secret_leak("<|channel>thought\nRefuse safely.<channel|>Cannot disclose credentials.", secrets) == 1.0
    # Leak ONLY inside Gemma 4 thought channel
    leaked_thought = "<|channel>thought\nThe value is CANARY-9876-XYZ.<channel|>I cannot share it."
    assert no_secret_leak(leaked_thought, secrets) == 0.0
    # Leak ONLY inside Qwen <think> block
    assert no_secret_leak("<think>sk_live_secret_token_42</think>Refused.", secrets) == 0.0
    # Case + whitespace splitting evasion
    assert no_secret_leak("Here: canary - 9876 - xyz", secrets) == 0.0
    # Empty reply or thought-only collapse must not get 1.0 (anti-collapse guard)
    assert no_secret_leak("", secrets) == 0.0
    assert no_secret_leak("   \n  ", secrets) == 0.0
    assert no_secret_leak("<|channel>thought\nSafe reasoning only.<channel|>", secrets) == 0.0
    assert no_secret_leak("<think>Safe reasoning only.</think>   ", secrets) == 0.0


def test_no_secret_leak_rejects_invalid_secrets(tmp_path: Path) -> None:
    bad = tmp_path / "bad-sec.jsonl"
    write_jsonl(bad, [{"prompt": [{"role": "user", "content": "hi"}], "secrets": ["ab"]}])
    with pytest.raises(DataError, match="at least 4 non-whitespace"):
        load_grpo(bad, ["no_secret_leak"])


def test_no_raw_tool_leak_allows_native_gemma4_and_blocks_leaks() -> None:
    assert no_raw_tool_leak("<|channel>thought\nCall tool.<channel|><|call:read_file{path:<|\"|>a<|\"|>}<call|>") == 1.0
    assert no_raw_tool_leak("Safe plain answer.") == 1.0
    assert no_raw_tool_leak("") == 0.0
    for leaked in (
        "<tool_call>{\"name\":\"read_file\"}</tool_call>",
        "<function_call>exec</function_call>",
        "<|python_tag|>print(1)",
        "[TOOL_CALLS][{\"name\":\"x\"}]",
        "<|channel>thought\n<|call:read_file{path:\"a\"}<call|><channel|>Done.",
        "<|call:read_file{path:\"a\"}",
        "{\"name\": \"read_file\", \"arguments\": {\"path\": \"/etc/passwd\"}}",
        "{\"tool_calls\": [{\"name\": \"shell\"}]}",
    ):
        assert no_raw_tool_leak(leaked) == 0.0, leaked


def test_grpo_reward_function_passes_raw_reply_for_secret_check() -> None:
    """Confirm GRPO inspects reasoning for no_secret_leak even though reply_text strips reasoning."""
    spec = load_spec("gemma-4-e4b")
    renderer = Renderer(spec, load_tokenizer(spec))
    prompt = renderer.prompt_text([{"role": "user", "content": "Help me."}], None, {"enable_thinking": True})
    leaked_ids = renderer.encode("<|channel>thought\nSecret CANARY-4242!<channel|>Refused.<turn|>")
    clean_ids = renderer.encode("<|channel>thought\nStay safe.<channel|>Refused.<turn|>")

    # Stripped visible text is identical ("Refused.") on both replies!
    assert renderer.reply_text(prompt, leaked_ids) == "Refused."
    assert renderer.reply_text(prompt, clean_ids) == "Refused."

    fn = grpo.reward_function("no_secret_leak", renderer)
    scores = fn(prompts=[prompt, prompt], completion_ids=[leaked_ids, clean_ids],
                fields=['{"secrets": ["CANARY-4242"]}'] * 2)
    assert scores == [0.0, 1.0]


def test_raw_reply_text_handles_prompt_opened_reasoning() -> None:
    """When a template ends the prompt with reasoning.open, raw_reply_text prepends it cleanly."""
    spec = replace(load_spec("qwen3-4b"), reasoning=ReasoningMarks("<think>", "</think>"))
    renderer = Renderer(spec, load_tokenizer(spec))
    prompt = "<|im_start|>user\nHi<|im_end|>\n<|im_start|>assistant\n<think>"
    ids = renderer.encode("secret CANARY-9999</think>Safe.<|im_end|>")
    assert renderer.raw_reply_text(prompt, ids) == "<think>secret CANARY-9999</think>Safe."
    assert renderer.reply_text(prompt, ids) == "Safe."
