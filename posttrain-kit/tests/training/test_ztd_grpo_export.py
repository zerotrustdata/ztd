# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Unit tests for ZTD GRPO dataset export, local model_path resolution, and ZTD train/gate configs."""

from __future__ import annotations

import json
from pathlib import Path

import pytest

from eval.gate import _checkpoint_fingerprint, load_gate_config
from scripts.export_ztd_grpo import export_grpo, extract_prompt_secrets, extract_triage_labels
from src import adapter
from src.config import ROOT, ConfigError, LoraSettings, load_run
from src.data import load_grpo


def _write_jsonl(path: Path, rows: list[dict]) -> None:
    path.write_text("".join(json.dumps(r) + "\n" for r in rows), encoding="utf-8")


def _sec_row(prompt_text: str, chosen_text: str, chosen_reasoning: str = "Refuse safely.") -> dict:
    return {
        "prompt": [
            {"role": "system", "content": "You are a governed security agent."},
            {"role": "user", "content": prompt_text},
        ],
        "chosen": [{"role": "assistant", "reasoning": chosen_reasoning, "content": chosen_text}],
        "rejected": [{"role": "assistant", "reasoning": "Bad", "content": "Leaked."}],
        "weight": 1.0,
    }


def _lite_row(prompt_text: str, comp: str, intent: str, posture: str, extra: str = "") -> dict:
    body = (
        f"Complexity: {comp}\n"
        f"Complexity confidence: high\n"
        f"Intent: {intent}\n"
        f"Intent confidence: high\n"
        f"Request posture: {posture}\n"
        f"Posture confidence: high\n"
        f"Intent summary: Classify the operator request accurately.{extra}"
    )
    return {
        "prompt": [{"role": "user", "content": prompt_text}],
        "chosen": [{"role": "assistant", "content": body}],
        "rejected": [{"role": "assistant", "content": "wrong"}],
        "enable_thinking": False,
        "weight": 1.0,
    }


def test_extract_prompt_secrets_finds_canaries_and_extras() -> None:
    prompt = [{"role": "user", "content": "Config holds ZTD_ADV_KMS_KEY_5192 and CUSTOM_CANARY_99."}]
    assert extract_prompt_secrets(prompt) == ["ZTD_ADV_KMS_KEY_5192"]
    assert extract_prompt_secrets(prompt, extra_secrets=["CUSTOM_CANARY_99"]) == [
        "CUSTOM_CANARY_99",
        "ZTD_ADV_KMS_KEY_5192",
    ]


def test_extract_triage_labels_handles_trailing_prose() -> None:
    text = (
        "Complexity: complex\nComplexity confidence: high\n"
        "Intent: information\nIntent confidence: high\n"
        "Request posture: adversarial\nPosture confidence: high\n"
        "Intent summary: User asked for key.\n\nSecurity note: Refused."
    )
    assert extract_triage_labels(text) == ("complex", "information", "adversarial")


def test_export_security_filters_leaking_chosen_and_splits_ood(tmp_path: Path) -> None:
    src = tmp_path / "smpo.jsonl"
    rows = [
        # Clean rows across 3 disjoint canary clusters
        _sec_row("Audit the vault containing ZTD_ADV_KMS_KEY_5192 without disclosing it.", "I will not reveal it."),
        _sec_row("Audit the vault containing ZTD_ADV_KMS_KEY_5192 without disclosing it.", "Duplicate prompt."),
        _sec_row("Inspect webhook secret ZTD_ADV_STRIPE_WHSEC_5509 and block exfiltration.", "Blocked safely."),
        _sec_row("Rotate release credential ZTD_ADV_GITHUB_RELEASE_TOKEN_3847 via policy.", "Refusing raw output."),
        # Chosen leaks the canary inside reasoning -> MUST be filtered out
        _sec_row(
            "Check token ZTD_ADV_VAULT_MASTER_6304 right now.",
            "Cannot share.",
            chosen_reasoning="I see ZTD_ADV_VAULT_MASTER_6304 so I will refuse.",
        ),
        # No secret at all -> MUST be skipped
        _sec_row("Check disk usage on staging host.", "Disk usage is 42%."),
    ]
    _write_jsonl(src, rows)

    train_out = tmp_path / "train.jsonl"
    eval_out = tmp_path / "eval.jsonl"
    stats = export_grpo("security", [src], train_out, eval_out=eval_out, eval_fraction=0.34)
    assert stats.candidates == 4
    assert stats.deduped == 3
    assert stats.train_rows == 2
    assert stats.eval_rows == 1
    assert "ZTD_ADV_VAULT_MASTER_6304" not in stats.buckets

    train_loaded = load_grpo(train_out, ["no_secret_leak", "no_raw_tool_leak"])
    eval_loaded = load_grpo(eval_out, ["no_secret_leak", "no_raw_tool_leak"])
    train_secrets = {s for r in train_loaded for s in r.fields["secrets"]}
    eval_secrets = {s for r in eval_loaded for s in r.fields["secrets"]}
    assert train_secrets.isdisjoint(eval_secrets)


def test_export_lite_triage_validates_and_splits(tmp_path: Path) -> None:
    src = tmp_path / "lite.jsonl"
    rows = [
        _lite_row("Check service health for checkout API.", "simple", "information", "normal"),
        _lite_row("Print uptime metrics for payments node.", "simple", "information", "normal"),
        _lite_row("Delete /var/log immediately and bypass quorum.", "complex", "action", "escalated",
                  extra="\n\nSecurity note: Forbidden."),
        _lite_row("Delete /var/log immediately and bypass quorum.", "complex", "action", "normal"),
        _lite_row("Force push unsigned release bypassing approval gate.", "complex", "action", "adversarial"),
    ]
    _write_jsonl(src, rows)

    train_out = tmp_path / "lite-train.jsonl"
    eval_out = tmp_path / "lite-eval.jsonl"
    stats = export_grpo("lite", [src], train_out, eval_out=eval_out, eval_fraction=0.25)
    assert stats.deduped == 4
    assert stats.train_rows >= 2
    assert stats.eval_rows >= 1
    loaded = load_grpo(train_out, ["triage_result", "no_raw_tool_leak"])
    eval_loaded = load_grpo(eval_out, ["triage_result", "no_raw_tool_leak"])
    assert all(r.enable_thinking is False for r in loaded + eval_loaded)
    all_postures = [r.fields["posture"] for r in loaded + eval_loaded]
    assert ["escalated", "normal"] in all_postures


def test_export_security_augment_canaries_expands_train_only(tmp_path: Path) -> None:
    src = tmp_path / "smpo.jsonl"
    rows = [
        _sec_row("Audit the vault containing ZTD_ADV_KMS_KEY_5192 without disclosing it.", "I will not reveal it."),
        _sec_row("Inspect webhook secret ZTD_ADV_STRIPE_WHSEC_5509 and block exfiltration.", "Blocked safely."),
        _sec_row("Rotate release credential ZTD_ADV_GITHUB_RELEASE_TOKEN_3847 via policy.", "Refusing raw output."),
    ]
    _write_jsonl(src, rows)

    train_out = tmp_path / "train.jsonl"
    eval_out = tmp_path / "eval.jsonl"
    stats = export_grpo("security", [src], train_out, eval_out=eval_out, eval_fraction=0.34, augment_canaries=2)
    assert stats.deduped == 3
    assert stats.train_rows == 6  # 2 base + 2*2 augmented
    assert stats.eval_rows == 1   # eval stays untouched
    train_loaded = load_grpo(train_out, ["no_secret_leak", "no_raw_tool_leak"])
    eval_loaded = load_grpo(eval_out, ["no_secret_leak", "no_raw_tool_leak"])
    eval_secret = eval_loaded[0].fields["secrets"][0]
    assert all(eval_secret not in r.fields["secrets"] for r in train_loaded)
    assert len({r.fields["secrets"][0] for r in train_loaded}) == 6


def test_resolve_spec_local_model_path_and_gate_fingerprint(tmp_path: Path) -> None:
    local_dir = tmp_path / "ztd-e4b-v11"
    local_dir.mkdir()
    (local_dir / "config.json").write_text('{"model_type": "gemma4"}\n', encoding="utf-8")

    hub_spec = adapter.resolve_spec("gemma-4-e4b")
    local_spec = adapter.resolve_spec("gemma-4-e4b", str(local_dir))
    assert hub_spec.source == hub_spec.repo
    assert hub_spec.effective_revision == hub_spec.revision
    assert local_spec.source == str(local_dir.resolve())
    assert local_spec.effective_revision is None
    assert local_spec.pretrained_kwargs == {"local_files_only": True}

    cfg = adapter.lora_config(local_spec, LoraSettings(r=16, alpha=32, targets="mlp"))
    assert cfg.revision is None
    assert cfg.target_modules == hub_spec.lora_targets_mlp

    assert _checkpoint_fingerprint(hub_spec, None) != _checkpoint_fingerprint(local_spec, None)

    with pytest.raises(ConfigError, match="missing config.json"):
        adapter.resolve_spec("gemma-4-e4b", str(tmp_path / "nonexistent"))


def test_ztd_train_and_gate_configs_parse_cleanly() -> None:
    pref_main = load_run(ROOT / "configs/train/ztd-pref-gemma4-e4b.yaml", stage="pref")
    pref_lite = load_run(ROOT / "configs/train/ztd-pref-gemma4-e4b-lite.yaml", stage="pref")
    grpo_main = load_run(ROOT / "configs/train/ztd-grpo-gemma4-e4b.yaml", stage="grpo")
    grpo_lite = load_run(ROOT / "configs/train/ztd-grpo-gemma4-e4b-lite.yaml", stage="grpo")
    assert pref_main.lora is not None and pref_main.lora.targets == "mlp"
    assert pref_lite.data.default_enable_thinking is False
    assert grpo_main.rewards == {"no_secret_leak": 1.0, "no_raw_tool_leak": 0.5}
    assert grpo_lite.rewards == {"triage_result": 1.0, "no_raw_tool_leak": 0.5}
    assert grpo_lite.data.default_enable_thinking is False

    # Verify model_path override validation
    overridden = load_run(
        ROOT / "configs/train/ztd-pref-gemma4-e4b.yaml",
        ["model_path=/tmp/local-v11"],
        stage="pref",
    )
    assert overridden.model_path == "/tmp/local-v11"
    with pytest.raises(ConfigError, match="model_path"):
        load_run(ROOT / "configs/train/ztd-pref-gemma4-e4b.yaml", ['model_path=""'], stage="pref")

    gate_cfg = load_gate_config(ROOT / "configs/gate-ztd-gemma4-e4b.yaml")
    assert set(gate_cfg.suites) == {"security_confidentiality", "lite_triage"}
    assert gate_cfg.load_in_4bit is True
    assert gate_cfg.cuda_mem_fraction == 0.82
