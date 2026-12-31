# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Hermetic unit tests for scripts/release_models.py."""

from __future__ import annotations

import copy
import email.message
import importlib.util
import io
import re
import shlex
import sys
import unittest
import urllib.error
import urllib.request
from pathlib import Path
from unittest import mock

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

    def test_validate_https_url_edge_cases(self) -> None:
        self.assertIsNone(release_models._validate_https_url("https://huggingface.co/badoot/model.gguf"))
        self.assertIsNone(release_models._validate_https_url("https://cdn-lfs.huggingface.co:443/badoot/model.gguf"))

        for bad in (
            "http://huggingface.co/badoot/model.gguf",
            "https://:443/x",
            "https:///path/only",
            "https://huggingface.co:0/x",
            "https://huggingface.co:65536/x",
            "https://huggingface.co:abc/x",
            "https://user:pass@huggingface.co/x",
            "https://user@huggingface.co/x",
            "https://@huggingface.co/x",
            "https://localhost/model.gguf",
            "https://127.0.0.1/model.gguf",
            "https://example.com/home/alice/model.gguf",
            "https://beepboop.internal/model.gguf",
        ):
            err = release_models._validate_https_url(bad)
            self.assertIsNotNone(err, f"expected rejection for {bad!r}")

        # Credentials must not be echoed in validation errors (INV-PY-SEC-03)
        cred_err = release_models._validate_https_url("https://secret_user:secret_pw@huggingface.co/x")
        self.assertIsNotNone(cred_err)
        self.assertNotIn("secret_user", cred_err or "")
        self.assertNotIn("secret_pw", cred_err or "")

    def test_https_only_redirect_handler_preserves_head_and_rejects_bad_targets(self) -> None:
        handler = release_models._HTTPSOnlyRedirectHandler(max_redirects=2)
        orig_req = urllib.request.Request(
            "https://huggingface.co/badoot/model.gguf",
            method="HEAD",
            headers={"User-Agent": "ztd-release-models/1.0"},
        )
        headers = email.message.Message()
        new_req = handler.redirect_request(
            orig_req,
            io.BytesIO(),
            302,
            "Found",
            headers,
            "https://cdn-lfs.huggingface.co/objects/abc",
        )
        self.assertIsNotNone(new_req)
        self.assertEqual(new_req.get_method(), "HEAD")
        self.assertEqual(new_req.full_url, "https://cdn-lfs.huggingface.co/objects/abc")

        for bad_target in (
            "http://cdn-lfs.huggingface.co/objects/abc",
            "https://127.0.0.1/secret",
            "https://localhost/secret",
            "https://user:pass@cdn-lfs.huggingface.co/objects/abc",
            "https://:443/x",
        ):
            h = release_models._HTTPSOnlyRedirectHandler(max_redirects=2)
            with self.assertRaises(ValueError, msg=f"expected rejection for redirect to {bad_target!r}"):
                h.redirect_request(orig_req, io.BytesIO(), 302, "Found", headers, bad_target)

    def test_probe_hf_initial_linked_sha256_fails_closed_and_closes_http_error(self) -> None:
        with self.assertRaises(ValueError):
            release_models._probe_hf_initial_linked_sha256("http://huggingface.co/badoot/m.gguf")

        sha = "a" * 64
        redirect_headers = email.message.Message()
        redirect_headers["X-Linked-Etag"] = f'"{sha}"'
        redirect_fp = io.BytesIO()
        redirect_err = urllib.error.HTTPError(
            "https://huggingface.co/badoot/m.gguf", 302, "Found", redirect_headers, redirect_fp
        )

        fake_opener = mock.Mock()
        fake_opener.open.side_effect = redirect_err
        with mock.patch("urllib.request.build_opener", return_value=fake_opener):
            got = release_models._probe_hf_initial_linked_sha256("https://huggingface.co/badoot/m.gguf")
        self.assertEqual(got, sha)
        self.assertTrue(redirect_fp.closed)

        not_found_fp = io.BytesIO()
        not_found_err = urllib.error.HTTPError(
            "https://huggingface.co/badoot/m.gguf", 404, "Not Found", email.message.Message(), not_found_fp
        )
        fake_opener.open.side_effect = not_found_err
        with mock.patch("urllib.request.build_opener", return_value=fake_opener):
            with self.assertRaises(urllib.error.HTTPError) as ctx:
                release_models._probe_hf_initial_linked_sha256("https://huggingface.co/badoot/m.gguf")
        self.assertEqual(ctx.exception.code, 404)
        self.assertTrue(not_found_fp.closed)

    def test_verify_mirrors_fails_closed_on_missing_hf_etag_and_checks_all_mirrors(self) -> None:
        base = release_models.load_manifest(MANIFEST_PATH)
        art = copy.deepcopy(base["artifacts"][0])
        art["mirrors"] = [
            {"name": "hf-primary", "url": "https://huggingface.co/badoot/a.gguf"},
            {"name": "hf-backup", "url": "https://cdn-lfs.huggingface.co/badoot/a.gguf"},
        ]
        manifest = {**base, "artifacts": [art]}

        # Missing X-Linked-Etag on HF mirror fails closed
        def missing_sha_head(url: str):
            return release_models.MirrorHeadResult(
                url=url, final_url=url, status=200, content_length=art["size_bytes"], linked_sha256=None
            )

        failures = release_models.verify_mirrors(manifest, head_fn=missing_sha_head, hf_etag_fn=lambda _: None)
        self.assertEqual(len(failures), 1)
        self.assertIn("missing required remote LFS SHA-256", failures[0])

        # Exact host check: evil-huggingface.co is NOT treated as huggingface.co
        self.assertTrue(release_models._is_huggingface_host("https://huggingface.co/a.gguf"))
        self.assertTrue(release_models._is_huggingface_host("https://cdn-lfs.huggingface.co/a.gguf"))
        self.assertFalse(release_models._is_huggingface_host("https://evil-huggingface.co/a.gguf"))

        # Must verify EVERY mirror (cannot break after first passing mirror)
        probed_urls: list[str] = []

        def first_ok_second_404(url: str):
            probed_urls.append(url)
            if "cdn-lfs" in url:
                return release_models.MirrorHeadResult(
                    url=url, final_url=url, status=404, content_length=0, linked_sha256=None
                )
            return release_models.MirrorHeadResult(
                url=url,
                final_url=url,
                status=200,
                content_length=art["size_bytes"],
                linked_sha256=art["sha256"],
            )

        all_mirror_failures = release_models.verify_mirrors(
            manifest, head_fn=first_ok_second_404, hf_etag_fn=lambda _: None
        )
        self.assertEqual(len(probed_urls), 2)
        self.assertEqual(len(all_mirror_failures), 1)
        self.assertIn("hf-backup", all_mirror_failures[0])
        self.assertIn("HTTP 404", all_mirror_failures[0])

    def test_validate_manifest_rejects_bool_ints_missing_profile_display_name_and_non_ascii_digits(self) -> None:
        base = release_models.load_manifest(MANIFEST_PATH)

        for field in ("ctx_size", "decision_ctx_size", "models_max"):
            bad = copy.deepcopy(base)
            bad["profiles"][0][field] = True
            errs = release_models.validate_manifest_data(bad)
            self.assertTrue(any(field in e for e in errs), f"expected bool rejection for profile.{field}")

        missing_dn = copy.deepcopy(base)
        missing_dn["profiles"][0]["display_name"] = "   "
        self.assertTrue(any("display_name" in e for e in release_models.validate_manifest_data(missing_dn)))

        non_ascii_layers = copy.deepcopy(base)
        non_ascii_layers["profiles"][0]["gpu_layers"] = "²"
        self.assertTrue(any("gpu_layers" in e for e in release_models.validate_manifest_data(non_ascii_layers)))

    def test_main_validates_timeout_and_writes_status_to_stderr(self) -> None:
        for bad_timeout in ("0", "-5", "nan", "inf", "-inf"):
            out_buf = io.StringIO()
            err_buf = io.StringIO()
            with mock.patch("sys.stdout", out_buf), mock.patch("sys.stderr", err_buf):
                rc = release_models.main(["--manifest", str(MANIFEST_PATH), "verify-mirrors", f"--timeout={bad_timeout}"])
            self.assertEqual(rc, 2, f"expected exit code 2 for --timeout={bad_timeout!r}")
            self.assertEqual(out_buf.getvalue(), "")
            self.assertIn("--timeout", err_buf.getvalue())

        out_buf = io.StringIO()
        err_buf = io.StringIO()
        with mock.patch("sys.stdout", out_buf), mock.patch("sys.stderr", err_buf):
            rc = release_models.main(["--manifest", str(MANIFEST_PATH), "validate-manifest"])
        self.assertEqual(rc, 0)
        self.assertEqual(out_buf.getvalue(), "")
        self.assertIn("manifest OK", err_buf.getvalue())

    def test_cross_language_flag_contract_invocations(self) -> None:
        """Verify Makefile, release.sh, and release-preflight.sh invoke release_models.py with valid flags (INV-PY-TEST-02)."""
        parser = release_models.build_parser()
        callers = (
            REPO_ROOT / "Makefile",
            REPO_ROOT / "scripts" / "release.sh",
            REPO_ROOT / "scripts" / "release-preflight.sh",
        )
        invocations_checked = 0
        pattern = re.compile(r"scripts/release_models\.py\s+([^\n|;&>]+)")
        for caller in callers:
            text = caller.read_text(encoding="utf-8")
            matches = pattern.findall(text)
            self.assertTrue(matches, f"{caller} should invoke scripts/release_models.py")
            for raw_args in matches:
                argv = shlex.split(raw_args.strip())
                parsed = parser.parse_args(argv)
                self.assertIn(parsed.command, ("validate-manifest", "verify-mirrors"))
                invocations_checked += 1
        self.assertGreaterEqual(invocations_checked, 5)


if __name__ == "__main__":
    unittest.main()
