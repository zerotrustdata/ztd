# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Hermetic unit tests for scripts/release_models.py."""

from __future__ import annotations

import copy
import importlib.util
import sys
import unittest
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[2]
SCRIPT_PATH = REPO_ROOT / "scripts" / "release_models.py"
MANIFEST_PATH = REPO_ROOT / "internal" / "services" / "inference" / "model_manifest.json"


def _load_module():
    spec = importlib.util.spec_from_file_location("release_models", SCRIPT_PATH)
    assert spec is not None and spec.loader is not None
    mod = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = mod
    spec.loader.exec_module(mod)
    return mod


release_models = _load_module()


class ReleaseModelsTest(unittest.TestCase):
    def test_checked_in_manifest_validates_cleanly(self) -> None:
        manifest = release_models.load_manifest(MANIFEST_PATH)
        errors = release_models.validate_manifest_data(manifest)
        self.assertEqual(errors, [])

    def test_validate_manifest_rejects_bad_pins_and_insecure_mirrors(self) -> None:
        base = release_models.load_manifest(MANIFEST_PATH)

        bad_sha = copy.deepcopy(base)
        bad_sha["artifacts"][0]["sha256"] = "not-a-sha"
        self.assertTrue(any("sha256" in e for e in release_models.validate_manifest_data(bad_sha)))

        bad_http = copy.deepcopy(base)
        bad_http["artifacts"][0]["mirrors"][0]["url"] = "http://huggingface.co/badoot/a.gguf"
        self.assertTrue(any("https" in e for e in release_models.validate_manifest_data(bad_http)))

        bad_license = copy.deepcopy(base)
        bad_license["artifacts"][0]["license"] = "Proprietary"
        self.assertTrue(any("Apache-2.0" in e for e in release_models.validate_manifest_data(bad_license)))

        bad_arbiter = copy.deepcopy(base)
        bad_arbiter["artifacts"][0]["gguf"].pop("decision_type", None)
        self.assertTrue(any("decision_type" in e for e in release_models.validate_manifest_data(bad_arbiter)))

        bad_profile_ref = copy.deepcopy(base)
        bad_profile_ref["profiles"][0]["roles"][0]["artifact_id"] = "missing-id"
        self.assertTrue(any("unknown artifact_id" in e for e in release_models.validate_manifest_data(bad_profile_ref)))

    def test_verify_mirrors_checks_status_size_and_lfs_sha256(self) -> None:
        manifest = release_models.load_manifest(MANIFEST_PATH)

        def ok_head(url: str):
            art = next(a for a in manifest["artifacts"] if a["mirrors"][0]["url"] == url)
            return release_models.MirrorHeadResult(
                url=url,
                final_url=url,
                status=200,
                content_length=art["size_bytes"],
                linked_sha256=art["sha256"],
            )

        self.assertEqual(release_models.verify_mirrors(manifest, head_fn=ok_head, hf_etag_fn=lambda _: None), [])

        # Size mismatch fails closed
        def bad_size_head(url: str):
            res = ok_head(url)
            return release_models.MirrorHeadResult(
                url=res.url,
                final_url=res.final_url,
                status=200,
                content_length=(res.content_length or 0) - 1,
                linked_sha256=res.linked_sha256,
            )

        size_failures = release_models.verify_mirrors(manifest, head_fn=bad_size_head, hf_etag_fn=lambda _: None)
        self.assertEqual(len(size_failures), len(manifest["artifacts"]))
        self.assertTrue(all("Content-Length" in f for f in size_failures))

        # Remote LFS SHA-256 mismatch fails closed
        def bad_sha_head(url: str):
            res = ok_head(url)
            return release_models.MirrorHeadResult(
                url=res.url,
                final_url=res.final_url,
                status=200,
                content_length=res.content_length,
                linked_sha256="0" * 64,
            )

        sha_failures = release_models.verify_mirrors(manifest, head_fn=bad_sha_head, hf_etag_fn=lambda _: None)
        self.assertEqual(len(sha_failures), len(manifest["artifacts"]))
        self.assertTrue(all("remote LFS SHA-256" in f for f in sha_failures))

        # HTTP 404 fails closed
        def not_found_head(url: str):
            return release_models.MirrorHeadResult(
                url=url, final_url=url, status=404, content_length=0, linked_sha256=None
            )

        nf_failures = release_models.verify_mirrors(manifest, head_fn=not_found_head, hf_etag_fn=lambda _: None)
        self.assertEqual(len(nf_failures), len(manifest["artifacts"]))
        self.assertTrue(all("HTTP 404" in f for f in nf_failures))


if __name__ == "__main__":
    unittest.main()
