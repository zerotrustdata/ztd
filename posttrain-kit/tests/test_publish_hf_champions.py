# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Deterministic offline tests for publish_hf_champions.py."""

from __future__ import annotations

from dataclasses import replace
import hashlib
import json
from pathlib import Path
import types
from typing import Any

import httpx
from huggingface_hub.errors import RepositoryNotFoundError
import pytest

from scripts import publish_hf_champions as pub


def _make_single_artifact_champion(filename: str, data: bytes, *, sha256: str | None = None, size_bytes: int | None = None) -> pub.ChampionSpec:
    digest = sha256 if sha256 is not None else hashlib.sha256(data).hexdigest()
    size = size_bytes if size_bytes is not None else len(data)
    base = pub.CHAMPIONS[0]
    art = pub.ArtifactSpec(
        filename=filename,
        quantization="Q4_K_M",
        size_bytes=size,
        sha256=digest,
        est_vram_mib=512,
        architecture="gemma4",
    )
    return replace(base, artifacts=(art,))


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


def test_rendered_cards_use_valid_ztd_cli_commands() -> None:
    cards = {c.slug: pub.render_model_card(c, namespace="zerotrustdata", release="v1.20.0") for c in pub.CHAMPIONS}

    pull_slugs = (
        "ztd-arbiter-e2b-v4",
        "functiongemma-270m-zero-trust-dash-v3",
        "ztd-dash-k2-4b-v1",
        "ztd-dash-granite42-3b-v1",
        "gemma4-e4b-zero-trust-sage-v1",
    )
    for slug in pull_slugs:
        assert "ztd models pull --model " in cards[slug], f"{slug} missing --model flag on ztd models pull"
        for line in cards[slug].splitlines():
            if line.strip().startswith("ztd models pull "):
                assert "--model " in line, f"{slug} has positional ztd models pull: {line}"

    arb_card = cards["ztd-arbiter-e2b-v4"]
    assert "ztd consensus enroll tribunal" in arb_card
    assert "--inference-operator <operator-id>" in arb_card

    for slug in ("qwen3-0.6b-zero-trust-arbiter-v1", "functiongemma-270m-zero-trust-finance-v1"):
        for line in cards[slug].splitlines():
            if line.strip().startswith("ztd engine serve "):
                assert "--policy <engine-policy.yaml>" in line, f"{slug} missing --policy on ztd engine serve: {line}"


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
    plan = json.loads((tmp_path / "COLLECTIONS_PLAN.json").read_text(encoding="utf-8"))
    assert [c["key"] for c in plan] == ["control-plane", "edge-specialists", "datasets"]
    for slug in payload["champions"]:
        card = (tmp_path / slug / "README.md").read_text(encoding="utf-8")
        assert f"zerotrustdata/{slug}" in card
    assert not list(tmp_path.rglob("*.tmp"))


def test_render_only_skips_empty_collections(tmp_path: Path, capsys: pytest.CaptureFixture[str]) -> None:
    rc = pub.main(
        [
            "render",
            "--namespace",
            "zerotrustdata",
            "--output-dir",
            str(tmp_path),
            "--only",
            "ztd-arbiter-e2b-v4",
        ]
    )
    assert rc == 0
    capsys.readouterr()
    plan = json.loads((tmp_path / "COLLECTIONS_PLAN.json").read_text(encoding="utf-8"))
    assert [c["key"] for c in plan] == ["control-plane"]
    assert plan[0]["models"] == ["zerotrustdata/ztd-arbiter-e2b-v4"]


def test_cleanup_refuses_protected_champions_and_wrong_namespace() -> None:
    with pytest.raises(ValueError, match="protected champion"):
        pub.validate_cleanup_targets(["badoot/ztd-arbiter-e2b-v4"], allowed_namespace="badoot")
    with pytest.raises(ValueError, match="protected champion"):
        pub.validate_cleanup_targets(["badoot/ztd-datasets"], allowed_namespace="badoot")
    with pytest.raises(ValueError, match="protected champion"):
        pub.validate_cleanup_targets(["badoot/ZTD-Arbiter-E2B-V4"], allowed_namespace="badoot")
    with pytest.raises(ValueError, match="protected champion"):
        pub.validate_cleanup_targets(["badoot/ZTD-Datasets"], allowed_namespace="badoot")
    with pytest.raises(ValueError, match="protected champion"):
        pub.validate_cleanup_targets(["Badoot/FunctionGemma-270M-Zero-Trust-Dash-V3"], allowed_namespace="badoot")
    with pytest.raises(ValueError, match="owner"):
        pub.validate_cleanup_targets(["other/legacy-model"], allowed_namespace="badoot")

    ok = pub.validate_cleanup_targets(
        ["badoot/ztd-primary-e4b-v2", "Badoot/ZTD-Primary-E4B-V2", "badoot/ztd-dash-e4b-v1"],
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


def test_verify_local_artifacts_checks_presence_size_sha256_and_traversal(tmp_path: Path) -> None:
    models_dir = tmp_path / "models"
    models_dir.mkdir()
    good_bytes = b"verified-gguf-payload"
    good_file = models_dir / "champion.gguf"
    good_file.write_bytes(good_bytes)

    good_spec = _make_single_artifact_champion("champion.gguf", good_bytes)
    verified = pub.verify_local_artifacts([good_spec], models_dir, verify_sha256=True)
    assert len(verified) == 1
    assert verified[0]["verified"] is True
    assert verified[0]["size_bytes"] == len(good_bytes)

    missing_spec = _make_single_artifact_champion("missing.gguf", good_bytes)
    with pytest.raises(FileNotFoundError, match="missing local champion GGUF"):
        pub.verify_local_artifacts([missing_spec], models_dir)

    size_mismatch_spec = _make_single_artifact_champion("champion.gguf", good_bytes, size_bytes=len(good_bytes) + 1)
    with pytest.raises(ValueError, match="size mismatch"):
        pub.verify_local_artifacts([size_mismatch_spec], models_dir)

    wrong_sha_spec = _make_single_artifact_champion("champion.gguf", good_bytes, sha256="0" * 64)
    with pytest.raises(ValueError, match="SHA-256 mismatch"):
        pub.verify_local_artifacts([wrong_sha_spec], models_dir)

    outside_file = tmp_path / "outside.gguf"
    outside_file.write_bytes(good_bytes)
    traversal_spec = _make_single_artifact_champion("../outside.gguf", good_bytes)
    with pytest.raises(ValueError, match="escapes models_dir"):
        pub.verify_local_artifacts([traversal_spec], models_dir)


def test_resolve_token_and_missing_returns_exit_2(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    monkeypatch.delenv("HF_TOKEN", raising=False)
    with pytest.raises(ValueError, match="HF_TOKEN"):
        pub._resolve_token(None)

    rc = pub.main(["audit", "--source-namespace", "badoot", "--target-namespace", "zerotrustdata"])
    assert rc == 2
    assert "HF_TOKEN" in capsys.readouterr().err

    empty_tok = tmp_path / "empty.tok"
    empty_tok.write_text("   \n", encoding="utf-8")
    with pytest.raises(ValueError, match="empty token file"):
        pub._resolve_token(empty_tok)

    tok_file = tmp_path / "hf.tok"
    tok_file.write_text("hf_secret_from_file\n", encoding="utf-8")
    assert pub._resolve_token(tok_file) == "hf_secret_from_file"

    monkeypatch.setenv("HF_TOKEN", "hf_secret_from_env")
    assert pub._resolve_token(None) == "hf_secret_from_env"


def test_select_champions_filters_and_rejects_unknown() -> None:
    assert len(pub.select_champions()) == 7
    core = pub.select_champions(include_optional=False)
    assert len(core) == 6
    assert all(not c.optional for c in core)

    subset = pub.select_champions(only=["ztd-arbiter-e2b-v4", "ztd-dash-k2-4b-v1"])
    assert [c.slug for c in subset] == ["ztd-arbiter-e2b-v4", "ztd-dash-k2-4b-v1"]

    with pytest.raises(ValueError, match="unknown champion slug"):
        pub.select_champions(only=["does-not-exist"])


def test_cmd_publish_dry_run_and_pre_dry_run_validation(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    monkeypatch.delenv("HF_TOKEN", raising=False)
    monkeypatch.delenv("HF_ENDPOINT", raising=False)
    lic = tmp_path / "LICENSE"
    lic.write_text("Apache-2.0\n", encoding="utf-8")

    rc = pub.main(
        [
            "publish",
            "--namespace",
            "zerotrustdata",
            "--license-file",
            str(lic),
            "--cards-only",
            "--dry-run",
        ]
    )
    assert rc == 0
    captured = capsys.readouterr()
    payload = json.loads(captured.out)
    assert payload["status"] == "dry_run"
    assert len(payload["champions"]) == 7
    assert "DRY-RUN" in captured.err

    # Invalid dataset_repo must fail BEFORE --dry-run returns.
    rc_bad_ds = pub.main(
        [
            "publish",
            "--namespace",
            "zerotrustdata",
            "--dataset-repo",
            "invalid-no-slash",
            "--license-file",
            str(lic),
            "--cards-only",
            "--dry-run",
        ]
    )
    assert rc_bad_ds == 2
    assert "invalid dataset_repo" in capsys.readouterr().err

    # Invalid HF_ENDPOINT values fail fast with exit 2.
    for bad_endpoint in (
        "http://huggingface.co",
        "https://",
        "https://user:pass@huggingface.co",
        "file:///etc/passwd",
    ):
        monkeypatch.setenv("HF_ENDPOINT", bad_endpoint)
        rc_bad_ep = pub.main(
            [
                "publish",
                "--namespace",
                "zerotrustdata",
                "--license-file",
                str(lic),
                "--cards-only",
                "--dry-run",
            ]
        )
        assert rc_bad_ep == 2, f"expected exit 2 for HF_ENDPOINT={bad_endpoint!r}"
        capsys.readouterr()

    monkeypatch.setenv("HF_ENDPOINT", "https://hf.example.com")
    assert pub._validate_hf_endpoint_env() == "https://hf.example.com"


def test_extract_whoami_owners_defensive_checks() -> None:
    assert pub._extract_whoami_owners({"name": "alice", "orgs": [{"name": "zerotrustdata"}, "bad", {"name": 123}]}) == (
        "alice",
        ["zerotrustdata"],
    )
    assert pub._extract_whoami_owners({"name": "alice", "orgs": None}) == ("alice", [])
    with pytest.raises(RuntimeError, match="whoami"):
        pub._extract_whoami_owners(["not-a-dict"])
    with pytest.raises(RuntimeError, match="orgs"):
        pub._extract_whoami_owners({"name": "alice", "orgs": "not-a-list"})


def test_publish_collection_sync_narrow_not_found_and_skip_empty(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    monkeypatch.setenv("HF_TOKEN", "hf_test_token")
    monkeypatch.delenv("HF_ENDPOINT", raising=False)
    lic = tmp_path / "LICENSE"
    lic.write_text("Apache-2.0\n", encoding="utf-8")

    def _make_fake_hf_module(
        *,
        dataset_info_exc: Exception | None = None,
        add_item_exc: Exception | None = None,
    ) -> tuple[Any, dict[str, Any]]:
        calls: dict[str, Any] = {"created_collections": [], "added_items": []}

        class FakeHfApi:
            def __init__(self, *, token: str) -> None:
                self.token = token

            def whoami(self) -> dict[str, Any]:
                return {"name": "tester", "orgs": [{"name": "zerotrustdata"}]}

            def create_repo(self, **kwargs: Any) -> None:
                return None

            def upload_file(self, **kwargs: Any) -> None:
                return None

            def list_collections(self, *, owner: str) -> list[Any]:
                return []

            def create_collection(self, *, title: str, **kwargs: Any) -> Any:
                calls["created_collections"].append(title)
                return types.SimpleNamespace(slug=f"slug-{len(calls['created_collections'])}")

            def dataset_info(self, ds_id: str) -> Any:
                if dataset_info_exc is not None:
                    raise dataset_info_exc
                return {"id": ds_id}

            def add_collection_item(self, *, collection_slug: str, item_id: str, item_type: str, **kwargs: Any) -> None:
                if add_item_exc is not None and item_type == "dataset":
                    raise add_item_exc
                calls["added_items"].append((collection_slug, item_type, item_id))

        return FakeHfApi, calls

    # 1. --only filters out empty collections (only control-plane created, not edge-specialists or datasets).
    fake_api_cls, calls = _make_fake_hf_module()
    monkeypatch.setattr("huggingface_hub.HfApi", fake_api_cls)
    rc = pub.main(
        [
            "publish",
            "--namespace",
            "zerotrustdata",
            "--license-file",
            str(lic),
            "--cards-only",
            "--only",
            "ztd-arbiter-e2b-v4",
        ]
    )
    assert rc == 0
    capsys.readouterr()
    assert calls["created_collections"] == [pub.COLLECTIONS[0].title]

    # 2. Missing dataset (RepositoryNotFoundError) is tolerated; other collections still sync.
    req = httpx.Request("GET", "https://huggingface.co/api/datasets/badoot/ztd-datasets")
    not_found = RepositoryNotFoundError("not found", response=httpx.Response(404, request=req))
    fake_api_cls, calls = _make_fake_hf_module(dataset_info_exc=not_found)
    monkeypatch.setattr("huggingface_hub.HfApi", fake_api_cls)
    rc = pub.main(["publish", "--namespace", "zerotrustdata", "--license-file", str(lic), "--cards-only"])
    assert rc == 0
    captured = capsys.readouterr()
    assert "not yet present" in captured.err
    assert all(item_type != "dataset" for _, item_type, _ in calls["added_items"])

    # 3. Non-404 error from dataset_info propagates fail-closed (exit 1).
    fake_api_cls, _ = _make_fake_hf_module(dataset_info_exc=RuntimeError("503 upstream failure"))
    monkeypatch.setattr("huggingface_hub.HfApi", fake_api_cls)
    rc = pub.main(["publish", "--namespace", "zerotrustdata", "--license-file", str(lic), "--cards-only"])
    assert rc == 1
    assert "503 upstream failure" in capsys.readouterr().err

    # 4. Error from add_collection_item propagates fail-closed (exit 1).
    fake_api_cls, _ = _make_fake_hf_module(add_item_exc=RuntimeError("collection write forbidden"))
    monkeypatch.setattr("huggingface_hub.HfApi", fake_api_cls)
    rc = pub.main(["publish", "--namespace", "zerotrustdata", "--license-file", str(lic), "--cards-only"])
    assert rc == 1
    assert "collection write forbidden" in capsys.readouterr().err
