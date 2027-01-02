# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Deterministic offline tests for publish_hf_champions.py."""

from __future__ import annotations

import json
from pathlib import Path
import sys

import pytest

SCRIPTS_DIR = Path(__file__).resolve().parents[1] / "scripts"
if str(SCRIPTS_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPTS_DIR))

import publish_hf_champions as pub  # noqa: E402


def test_all_champions_have_valid_sha256_and_unique_slugs() -> None:
    slugs = [c.slug for c in pub.CHAMPIONS]
    assert len(slugs) == len(set(slugs))
    assert len(pub.CHAMPIONS) == 7
    for c in pub.CHAMPIONS:
        assert c.artifacts
        for a in c.artifacts:
            assert pub.SHA256_RE.match(a.sha256), f"invalid sha256 on {a.filename}"
            assert a.size_bytes > 0
    for col in pub.COLLECTIONS:
        assert len(col.description) <= 150, f"collection description too long: {col.key}"


def test_render_model_card_contains_yaml_and_checksums() -> None:
    arb = next(c for c in pub.CHAMPIONS if c.slug == "ztd-arbiter-e2b-v4")
    md = pub.render_model_card(arb, namespace="zerotrustdata", release="v1.20.0")
    assert md.startswith("---\nlicense: apache-2.0\n")
    assert "base_model: google/gemma-4-E2B-it" in md
    assert "library_name: gguf" in md
    assert "badoot/ztd-datasets" in md
    assert arb.artifacts[0].sha256 in md
    assert "100.0%" in md


def test_render_cli_outputs_cards_and_org_readme(tmp_path: Path, capsys: pytest.CaptureFixture[str]) -> None:
    rc = pub.main(
        [
            "render",
            "--namespace",
            "zerotrustdata",
            "--output-dir",
            str(tmp_path),
        ]
    )
    assert rc == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["status"] == "ok"
    assert len(payload["champions"]) == 7
    assert (tmp_path / "ORG_README.md").is_file()
    assert (tmp_path / "COLLECTIONS_PLAN.json").is_file()
    for slug in payload["champions"]:
        card = (tmp_path / slug / "README.md").read_text(encoding="utf-8")
        assert f"zerotrustdata/{slug}" in card


def test_cleanup_refuses_protected_champions_and_wrong_namespace() -> None:
    with pytest.raises(ValueError, match="protected champion"):
        pub.validate_cleanup_targets(["badoot/ztd-arbiter-e2b-v4"], allowed_namespace="badoot")
    with pytest.raises(ValueError, match="protected champion"):
        pub.validate_cleanup_targets(["badoot/ztd-datasets"], allowed_namespace="badoot")
    with pytest.raises(ValueError, match="owner"):
        pub.validate_cleanup_targets(["other/legacy-model"], allowed_namespace="badoot")

    ok = pub.validate_cleanup_targets(
        ["badoot/ztd-primary-e4b-v2", "badoot/ztd-dash-e4b-v1"],
        allowed_namespace="badoot",
    )
    assert ok == ["badoot/ztd-primary-e4b-v2", "badoot/ztd-dash-e4b-v1"]


def test_cleanup_cli_defaults_to_dry_run(capsys: pytest.CaptureFixture[str]) -> None:
    rc = pub.main(
        [
            "cleanup",
            "--namespace",
            "badoot",
            "--repo-type",
            "model",
            "--confirm-delete",
            "badoot/ztd-primary-e4b-v2",
        ]
    )
    assert rc == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["status"] == "dry_run"
    assert payload["would_delete"] == ["badoot/ztd-primary-e4b-v2"]
