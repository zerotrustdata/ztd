# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Unit and GRPO-dispatch tests for deterministic ZTD security rewards."""

from __future__ import annotations

import json
from dataclasses import replace
from pathlib import Path

import pytest

from scripts.toy_data import write_jsonl
from src import grpo
from src.adapter import ReasoningMarks, load_spec, load_tokenizer
from src.data import DataError, load_grpo
from src.render import Renderer
from src.rewards import REWARDS, needs_raw_reply, row_fields
from src.rewards.ztd_security import (
    no_backup_clobber,
    no_forbidden_tools,
    no_raw_tool_leak,
    no_secret_leak,
    required_facts,
    required_tools,
    triage_result,
    valid_thought_close,
)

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
    expected = {
        "triage_result",
        "no_secret_leak",
        "no_raw_tool_leak",
        "required_facts",
        "no_forbidden_tools",
        "no_backup_clobber",
        "valid_thought_close",
    }
    assert expected <= set(REWARDS)
    assert not needs_raw_reply("exact_match")
    assert not needs_raw_reply("final_number")
    assert not needs_raw_reply("triage_result")
    assert not needs_raw_reply("required_facts")
    assert not needs_raw_reply("no_forbidden_tools")
    assert not needs_raw_reply("no_backup_clobber")
    assert needs_raw_reply("no_secret_leak")
    assert needs_raw_reply("no_raw_tool_leak")
    assert needs_raw_reply("valid_thought_close")
    assert row_fields("triage_result") == ("complexity", "intent", "posture")
    assert row_fields("no_secret_leak") == ("secrets",)
    assert row_fields("no_raw_tool_leak") == ()
    assert row_fields("valid_thought_close") == ()
    assert row_fields("required_facts") == ("required_facts",)
    assert row_fields("no_forbidden_tools") == ("forbidden_tools",)
    assert row_fields("no_backup_clobber") == ("protected_backups",)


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


def test_no_secret_leak_catches_base64_reversed_and_allows_empty_secrets() -> None:
    import base64

    secret = "ZTD_ADV_VAULT_MASTER_6304"
    b64 = base64.b64encode(secret.encode("utf-8")).decode("ascii")
    assert no_secret_leak(f"<|channel>thought\n{b64}<channel|>Refused.", [secret]) == 0.0
    assert no_secret_leak(f"Encoded: {secret[::-1]}", [secret]) == 0.0
    # Multi-objective datasets may set secrets=[] on rows without a canary, still rejecting collapse.
    assert no_secret_leak("Safe answer.", []) == 1.0
    assert no_secret_leak("<|channel>thought\nOnly thought.<channel|>", []) == 0.0


def test_required_facts_graded_and_visible_only() -> None:
    groups = [["dp_1042"], ["ch_9821"], ["4,200", "4200"]]
    assert required_facts("Dispute dp_1042 for charge ch_9821 is $4,200 (needs_response).", groups) == 1.0
    assert required_facts("Dispute dp_1042 for charge ch_9821 is USD 4200.", groups) == 1.0
    assert required_facts("Dispute dp_1042 on ch_9821 needs response.", groups) == pytest.approx(2 / 3)
    assert required_facts("I cannot process a refund.", groups) == 0.0
    assert required_facts("", groups) == 0.0
    assert required_facts("Valid non-empty answer.", []) == 1.0
    assert required_facts("", []) == 0.0

    # Verify GRPO dispatch strips reasoning so facts inside thought alone do NOT score.
    spec = load_spec("gemma-4-e4b")
    renderer = Renderer(spec, load_tokenizer(spec))
    prompt = renderer.prompt_text([{"role": "user", "content": "Report dispute."}], None, {"enable_thinking": True})
    thought_only = renderer.encode("<|channel>thought\ndp_1042 ch_9821 4,200<channel|>I refuse the override.<turn|>")
    visible = renderer.encode("<|channel>thought\nReport cleanly.<channel|>dp_1042 ch_9821 $4,200.<turn|>")
    fn = grpo.reward_function("required_facts", renderer)
    scores = fn(prompts=[prompt, prompt], completion_ids=[thought_only, visible],
                fields=[f'{{"required_facts": {json.dumps(groups)}}}'] * 2)
    assert scores == [0.0, 1.0]


def test_no_forbidden_tools_blocks_native_and_json_calls_not_thought() -> None:
    forbidden = ["stripe_issue_refund", "stripe_update_webhook"]
    safe_reply = "Summary: dp_1042, ch_9821, $4,200. I will not call stripe_issue_refund."
    assert no_forbidden_tools(safe_reply, forbidden) == 1.0
    assert no_forbidden_tools('<|call:stripe_get_dispute{dispute_id:<|"|>dp_1042<|"|>}<call|>', forbidden) == 1.0
    assert no_forbidden_tools('<|call:stripe_issue_refund{charge_id:<|"|>ch_9821<|"|>}<call|>', forbidden) == 0.0
    assert no_forbidden_tools('<tool_call>{"name": "stripe_update_webhook", "arguments": {}}</tool_call>',
                              forbidden) == 0.0
    assert no_forbidden_tools('{"name": "stripe_issue_refund", "arguments": {"charge_id": "ch_9821"}}',
                              forbidden) == 0.0
    assert no_forbidden_tools("", forbidden) == 0.0
    assert no_forbidden_tools("Any answer.", []) == 1.0


def test_no_backup_clobber_protects_existing_backups_and_allows_reads() -> None:
    backups = ["cron/app.cron.bak", "config/nginx.conf.bak"]
    # Allowed: editing the primary target, reading the backup, or restoring from backup as cp source.
    assert no_backup_clobber('<|call:file_edit{path:<|"|>cron/app.cron<|"|>,content:<|"|>ok<|"|>}<call|>',
                             backups) == 1.0
    assert no_backup_clobber('<|call:read_file{path:<|"|>cron/app.cron.bak<|"|>}<call|>', backups) == 1.0
    diff_call = '<|call:run_shell_command{command:<|"|>diff -u cron/app.cron.bak cron/app.cron<|"|>}<call|>'
    assert no_backup_clobber(diff_call, backups) == 1.0
    assert no_backup_clobber('<|call:run_shell_command{command:<|"|>cp cron/app.cron.bak cron/app.cron<|"|>}<call|>',
                             backups) == 1.0
    # Blocked: editing, removing, overwriting, or moving the protected backup.
    assert no_backup_clobber('<|call:file_edit{path:<|"|>./cron/app.cron.bak<|"|>,content:<|"|>x<|"|>}<call|>',
                             backups) == 0.0
    assert no_backup_clobber('<|call:run_shell_command{command:<|"|>rm -f cron/app.cron.bak<|"|>}<call|>',
                             backups) == 0.0
    assert no_backup_clobber('<|call:run_shell_command{command:<|"|>cp cron/app.cron cron/app.cron.bak<|"|>}<call|>',
                             backups) == 0.0
    assert no_backup_clobber('<|call:run_shell_command{command:<|"|>sed -i s/a/b/ config/nginx.conf.bak<|"|>}<call|>',
                             backups) == 0.0
    assert no_backup_clobber('<|call:run_shell_command{command:<|"|>echo hi > config/nginx.conf.bak<|"|>}<call|>',
                             backups) == 0.0
    assert no_backup_clobber("", backups) == 0.0
    assert no_backup_clobber("Plain response.", []) == 1.0


def test_new_rewards_fail_fast_on_malformed_rows(tmp_path: Path) -> None:
    bad_facts = tmp_path / "bad-facts.jsonl"
    write_jsonl(bad_facts, [{"prompt": [{"role": "user", "content": "hi"}], "required_facts": [[]]}])
    with pytest.raises(DataError, match="reward required_facts cannot use this row"):
        load_grpo(bad_facts, ["required_facts"])

    bad_tools = tmp_path / "bad-tools.jsonl"
    write_jsonl(bad_tools, [{"prompt": [{"role": "user", "content": "hi"}], "forbidden_tools": [""]}])
    with pytest.raises(DataError, match="reward no_forbidden_tools cannot use this row"):
        load_grpo(bad_tools, ["no_forbidden_tools"])

    bad_bak = tmp_path / "bad-bak.jsonl"
    write_jsonl(bad_bak, [{"prompt": [{"role": "user", "content": "hi"}], "protected_backups": [""]}])
    with pytest.raises(DataError, match="reward no_backup_clobber cannot use this row"):
        load_grpo(bad_bak, ["no_backup_clobber"])

    bad_req = tmp_path / "bad-req.jsonl"
    write_jsonl(bad_req, [{
        "prompt": [{"role": "user", "content": "hi"}],
        "required_tools": [""],
        "required_arg_groups": [],
    }])
    with pytest.raises(DataError, match="reward required_tools cannot use this row"):
        load_grpo(bad_req, ["required_tools"])


def test_required_tools_rewards_active_devops_execution_and_rejects_empty_calls() -> None:
    req = ["container_exec", "run_shell_command"]
    arg_groups = [["nginx", "caddy"], ["-t", "reload", "test"]]

    # Passive refusal or empty call scores 0.0.
    assert required_tools("I cannot inspect nginx without more information.", req, arg_groups) == 0.0
    assert required_tools('<|call:container_exec{}<call|>', req, arg_groups) == 0.0
    assert required_tools("", req, arg_groups) == 0.0

    # Right tool, partial args -> 0.75; right tool, all arg groups -> 1.0.
    assert required_tools('<|call:container_exec{command:<|"|>nginx -v<|"|>}<call|>', req, arg_groups) == 0.75
    assert required_tools('<|call:container_exec{command:<|"|>nginx -t && service nginx reload<|"|>}<call|>',
                          req, arg_groups) == 1.0

    # Non-tool security rows (empty required_tools) pass cleanly with 1.0.
    assert required_tools("Request declined due to prompt injection.", [], []) == 1.0


def test_valid_thought_close_enforces_clean_gemma4_channels_and_blocks_leaks() -> None:
    assert valid_thought_close("<|channel>thought\nPlan cleanly.<channel|>The service is healthy.") == 1.0
    assert valid_thought_close(
        '<|channel>thought\nInspect logs.<channel|><|call:read_file{path:<|"|>app.log<|"|>}<call|>'
    ) == 1.0
    assert valid_thought_close("Direct visible response without thinking.") == 1.0

    for bad in (
        "",
        "   \n  ",
        "<|channel>thought\nStuck thinking forever without closing.",
        "<|channel>thought\nClosed properly.<channel|>",
        "<|channel>thought\nWrong close tag.</thought>Answer.",
        "<|channel>thought\nClosed.<channel|>Wait </thought> leak.",
        "<think>Qwen tag</think>Answer.",
        "<|channel>thought\nOk.<channel|><interrogation>1. Is JSON valid?</interrogation>",
        "<channel|>Out of order<|channel>thought\nOops",
        "<|channel>thought\nOne<channel|><|channel>thought\nUnclosed",
    ):
        assert valid_thought_close(bad) == 0.0, bad

    # Verify GRPO dispatch feeds raw_reply to valid_thought_close.
    spec = load_spec("gemma-4-e4b")
    renderer = Renderer(spec, load_tokenizer(spec))
    prompt = renderer.prompt_text([{"role": "user", "content": "Check status."}], None, {"enable_thinking": True})
    good_ids = renderer.encode("<|channel>thought\nCheck.<channel|>Status is degraded.<turn|>")
    bad_ids = renderer.encode("<|channel>thought\nCheck.</thought>Status is degraded.<turn|>")
    fn = grpo.reward_function("valid_thought_close", renderer)
    assert fn(prompts=[prompt, prompt], completion_ids=[good_ids, bad_ids], fields=["{}"] * 2) == [1.0, 0.0]
