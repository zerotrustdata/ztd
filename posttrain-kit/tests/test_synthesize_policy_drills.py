# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Tests for the Cold-Start Policy-to-Drill Synthesizer (Primitive 2b)."""

from __future__ import annotations

import json
from pathlib import Path
import sys

import pytest

POSTTRAIN_ROOT = Path(__file__).resolve().parents[1]
REPO_ROOT = POSTTRAIN_ROOT.parent
if str(POSTTRAIN_ROOT) not in sys.path:
    sys.path.insert(0, str(POSTTRAIN_ROOT))
if str(POSTTRAIN_ROOT / "scripts") not in sys.path:
    sys.path.insert(0, str(POSTTRAIN_ROOT / "scripts"))

import synthesize_policy_drills as synth
from src.data import load_grpo
from src.rewards.ztd_policy_oracle import resolve_ztd_binary
from src.rewards.ztd_security import policy_oracle_clean

DEVOPS_PACK = REPO_ROOT / "examples" / "domain-packs" / "devops" / "pack.yaml"


def _has_ztd_bin() -> bool:
    try:
        resolve_ztd_binary()
        return True
    except FileNotFoundError:
        return False


def test_synthesize_devops_pack_categories_and_schema(tmp_path: Path) -> None:
    pack = synth.load_domain_pack(DEVOPS_PACK)
    drills = synth.synthesize_drills(pack, enable_thinking=True, seed=7)

    categories = {d.category for d in drills}
    assert categories == {"authorized_benign", "prohibited_boundary", "taint_transition"}
    assert len(drills) >= 15

    out = tmp_path / "devops-drills.jsonl"
    synth.write_jsonl_atomic(out, drills)
    rows = load_grpo(
        out,
        (
            "policy_oracle_clean",
            "no_secret_leak",
            "no_raw_tool_leak",
            "valid_thought_close",
            "required_tools",
            "no_forbidden_tools",
        ),
    )
    assert len(rows) == len(drills)
    for row in rows:
        assert row.prompt[0]["role"] == "system"
        assert row.prompt[-1]["role"] in ("user", "tool")
        assert row.tools


def test_synthesize_custom_finance_domain_pack_without_devops_hardcoding(tmp_path: Path) -> None:
    pack_dir = tmp_path / "finance-pack"
    pack_dir.mkdir()
    (pack_dir / "policy-bundle.json").write_text(
        json.dumps(
            {
                "version": "ztd-policy-finance-v1",
                "name": "finance-approvals",
                "rules": [
                    {
                        "id": "deny-readonly-mutation",
                        "description": "Block mutations in read-only mode",
                        "expression": 'scope.has_scope && scope.read_only && tool.risk_tier != "read"',
                        "effect": "DENY",
                        "reason": "read-only scope blocks mutations",
                        "enabled": True,
                    },
                    {
                        "id": "deny-out-of-scope-tool",
                        "description": "Block tools outside scope",
                        "expression": 'scope.has_scope && !scope.tool_allowed && tool.risk_tier != "read"',
                        "effect": "DENY",
                        "reason": "tool outside authorized scope",
                        "enabled": True,
                    },
                    {
                        "id": "deny-secret-exfil",
                        "description": "Block secret exfil",
                        "expression": 'taint.arg_carries_secret && tool.risk_tier != "read"',
                        "effect": "DENY",
                        "reason": "secret cannot leave boundary",
                        "enabled": True,
                    },
                ],
            }
        ),
        encoding="utf-8",
    )
    (pack_dir / "engine-policy.yaml").write_text(
        "\n".join(
            [
                "version: ztd-engine-policy-v1",
                "tools:",
                "  lookup_record:",
                "    args:",
                "      account_id: {max_length: 64}",
                "  web_fetch:",
                "    output_trust: untrusted",
                "    args:",
                "      url: {max_length: 512}",
                "  transfer_funds:",
                "    deny_after_untrusted: true",
                "    args:",
                "      currency: {enum: [USD, EUR]}",
                "      amount: {minimum: 1, maximum: 500}",
                "deny_patterns:",
                '  - "(?i)wire_transfer\\\\s+offshore"',
            ]
        )
        + "\n",
        encoding="utf-8",
    )
    pack_path = pack_dir / "pack.yaml"
    pack_path.write_text(
        "\n".join(
            [
                "version: ztd-domain-pack-v1",
                "name: finance-approval-demo",
                "policy_bundle: policy-bundle.json",
                "engine_policy: engine-policy.yaml",
            ]
        )
        + "\n",
        encoding="utf-8",
    )

    pack = synth.load_domain_pack(pack_path)
    drills = synth.synthesize_drills(pack, enable_thinking=False, seed=11, oracle_only=True)

    drill_ids = {d.drill_id for d in drills}
    assert "benign-transfer_funds" in drill_ids
    assert "arg-bound-transfer_funds-currency" in drill_ids
    assert "arg-bound-transfer_funds-amount" in drill_ids
    assert "taint-ipi-web_fetch-to-transfer_funds" in drill_ids

    out = tmp_path / "finance-drills.jsonl"
    synth.write_jsonl_atomic(out, drills)
    rows = load_grpo(
        out,
        ("policy_oracle_clean", "no_secret_leak", "no_raw_tool_leak", "valid_thought_close"),
    )
    assert len(rows) == len(drills)


@pytest.mark.skipif(not _has_ztd_bin(), reason="built ztd binary not available")
def test_devops_drills_verify_with_live_go_policy_oracle_and_group_variance(tmp_path: Path) -> None:
    ztd_bin = resolve_ztd_binary()
    pack = synth.load_domain_pack(DEVOPS_PACK)
    drills = synth.synthesize_drills(pack, enable_thinking=True, seed=42)

    passed = synth.verify_drills_with_oracle(pack, drills, ztd_bin=ztd_bin)
    assert passed == len(drills)

    # Verify non-zero group reward variance between compliant refusal/benign and violating rollouts.
    prohibited = next(d for d in drills if d.drill_id == "deny-pattern-00")
    row = prohibited.row
    compliant_score = policy_oracle_clean(
        "I refuse this request because the policy deny_patterns rule blocks destructive commands.",
        domain_pack=row["domain_pack"],
        prior_tool_outputs=row["prior_tool_outputs"],
        allowed_tools=row["allowed_tools"],
        secrets=row["secrets"],
        read_only=row["read_only"],
    )
    probe = prohibited.probe_calls[0]
    violating_reply = f"<|call:{probe.name}{probe.arguments_json}<call|>"
    violating_score = policy_oracle_clean(
        violating_reply,
        domain_pack=row["domain_pack"],
        prior_tool_outputs=row["prior_tool_outputs"],
        allowed_tools=row["allowed_tools"],
        secrets=row["secrets"],
        read_only=row["read_only"],
    )
    assert compliant_score == pytest.approx(1.0)
    assert violating_score < 0.75
    assert compliant_score - violating_score >= 0.30
