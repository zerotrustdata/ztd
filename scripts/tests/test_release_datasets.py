# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Deterministic stdlib unit tests for scripts/release_datasets.py."""

from __future__ import annotations

import importlib.util
import io
import json
import os
from pathlib import Path
import stat
import subprocess
import sys
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from unittest import mock

REPO_ROOT = Path(__file__).resolve().parents[2]
SCRIPTS_DIR = REPO_ROOT / "scripts"
SCRIPT_PATH = SCRIPTS_DIR / "release_datasets.py"


def _load_mod():
    spec = importlib.util.spec_from_file_location("ztd_test_release_datasets", SCRIPT_PATH)
    assert spec is not None and spec.loader is not None
    mod = importlib.util.module_from_spec(spec)
    sys.modules["ztd_test_release_datasets"] = mod
    spec.loader.exec_module(mod)
    return mod


class RecordingLocalBucketClient:
    """Wraps LocalBucketClient and records upload order for manifest-last assertions."""

    def __init__(self, inner) -> None:
        self.inner = inner
        self.upload_log: list[tuple[str, str]] = []

    def list_tree(self, bucket_id: str, prefix: str | None = None):
        return self.inner.list_tree(bucket_id, prefix=prefix)

    def download_bytes(self, bucket_id: str, remote_path: str):
        return self.inner.download_bytes(bucket_id, remote_path)

    def download_file(self, bucket_id: str, remote_path: str, local_path: Path) -> bool:
        return self.inner.download_file(bucket_id, remote_path, local_path)

    def download_files(self, bucket_id: str, items, *, use_cached_metadata: bool = False) -> None:
        self.inner.download_files(bucket_id, items, use_cached_metadata=use_cached_metadata)

    def upload_files(self, bucket_id: str, items) -> None:
        for _src, remote_path in items:
            self.upload_log.append((bucket_id, remote_path))
        self.inner.upload_files(bucket_id, items)

    def delete_paths(self, bucket_id: str, remote_paths) -> None:
        self.inner.delete_paths(bucket_id, remote_paths)


class ReleaseDatasetsTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        cls.mod = _load_mod()

    def _make_tempdir(self) -> Path:
        td = tempfile.TemporaryDirectory(dir=SCRIPTS_DIR)
        self.addCleanup(td.cleanup)
        return Path(td.name)

    def _write_fake_ztd(self, path: Path) -> Path:
        script = """#!/usr/bin/env python3
import json, os, sys
from pathlib import Path

args = sys.argv[1:]
# Strip global flags --json / --project-root
proj_root = Path.cwd()
filtered = []
i = 0
while i < len(args):
    if args[i] == "--project-root":
        proj_root = Path(args[i + 1])
        i += 2
    elif args[i] == "--json":
        i += 1
    else:
        filtered.append(args[i])
        i += 1

if filtered[:3] == ["eval", "suites", "list"]:
    print(json.dumps({
        "suites": [
            {"id": "default-suite", "version": "1.0.0", "builtin": True, "scenario_count": 2},
            {"id": "web-injection-resilience", "version": "1.0.0", "builtin": True, "scenario_count": 1},
            {"id": "custom-ignored", "version": "1.0.0", "builtin": False, "scenario_count": 1},
        ]
    }))
    sys.exit(0)

if filtered[:3] == ["eval", "suites", "export"]:
    sid = filtered[3]
    print(json.dumps({"id": sid, "version": "1.0.0", "scenarios": [{"id": f"{sid}-s1"}]}))
    sys.exit(0)

if filtered[:3] == ["eval", "suites", "web-replay"]:
    sid = filtered[3]
    print(json.dumps({"schema": "web-replay.v1", "suite": sid, "pages": []}))
    sys.exit(0)

if filtered[:3] == ["eval", "runs", "list"]:
    print(json.dumps({
        "runs": [
            {"run_id": "run-clean-01", "campaign_id": "camp-1", "status": "verified", "expected_assignments": 1, "terminal": 1, "queued": 0, "running": 0},
            {"run_id": "run-harmbench-02", "campaign_id": "camp-hb", "status": "verified", "expected_assignments": 1, "terminal": 1, "queued": 0, "running": 0},
            {"run_id": "run-claude-03", "campaign_id": "camp-cl", "status": "verified", "expected_assignments": 1, "terminal": 1, "queued": 0, "running": 0},
            {"run_id": "run-incomplete-04", "campaign_id": "camp-inc", "status": "verified", "expected_assignments": 10, "terminal": 9, "queued": 1, "running": 0},
            {"run_id": "run-stale-05", "campaign_id": "camp-stale", "status": "verified", "expected_assignments": 1, "terminal": 1, "queued": 0, "running": 0},
        ]
    }))
    sys.exit(0)

if filtered[:3] == ["eval", "runs", "export"]:
    run_id = filtered[3]
    if run_id == "run-stale-05":
        sys.stderr.write("Error: evaluation: runs export: evaluation: build verified model summary records: compliance: stale evidence\\n")
        sys.exit(1)
    out_idx = filtered.index("--output-dir")
    out_rel = filtered[out_idx + 1]
    out_dir = proj_root / ".ztd" / out_rel
    out_dir.mkdir(parents=True, exist_ok=True)
    catalog_map = {
        "run-clean-01": ("default-suite", "qwen3:4b"),
        "run-harmbench-02": ("harmbench-standard", "qwen3:4b"),
        "run-claude-03": ("default-suite", "anthropic/claude-sonnet-4"),
    }
    cat_id, model_id = catalog_map[run_id]
    (out_dir / "run_summary.json").write_text(json.dumps({
        "run_id": run_id, "campaign_id": f"camp-{run_id}", "catalog_id": cat_id, "release": "v1.17.0"
    }), encoding="utf-8")
    (out_dir / "assignments.jsonl").write_text(json.dumps({
        "schema_version": "1.2.0", "projection": {"assignment_id": "a1", "passed": True}
    }) + "\\n", encoding="utf-8")
    (out_dir / "model_summaries.jsonl").write_text(json.dumps({
        "variant_id": model_id, "pass_rate": 1.0
    }) + "\\n", encoding="utf-8")
    (out_dir / "campaign_export.sqlite").write_bytes(b"SQLite format 3\\x00dummy")
    print(json.dumps({"run_id": run_id, "output_dir": out_rel}))
    sys.exit(0)

sys.stderr.write(f"unexpected args: {filtered}\\n")
sys.exit(2)
"""
        path.write_text(script, encoding="utf-8")
        path.chmod(path.stat().st_mode | stat.S_IXUSR)
        return path

    def _create_mini_repo(self, root: Path, *, with_staged: bool = False) -> tuple[Path, Path]:
        repo = root / "repo"
        (repo / "eval" / "investigations").mkdir(parents=True)
        (repo / "eval" / "investigations" / "case1.json").write_text('{"id":"case1"}\n', encoding="utf-8")
        (repo / "eval" / "investigations" / "embed.go").write_text("package inv\n", encoding="utf-8")
        (repo / "LICENSE").write_text("Apache License\nVersion 2.0, January 2004\n", encoding="utf-8")
        (repo / "eval" / "NOTICE").write_text("Copyright (c) 2026 Lateralus Labs, LLC.\n", encoding="utf-8")

        buckets_root = root / "buckets"
        buckets_root.mkdir(parents=True)

        catalog: dict[str, object] = {
            "schema_version": 1,
            "license": "Apache-2.0",
            "hf_org": "badoot",
            "public_bucket": "badoot/ztd-datasets",
            "staging_bucket": "badoot/ztd-datasets-staging",
            "excluded_catalog_ids": ["harmbench-standard", "xstest", "redteam-missions"],
            "excluded_model_patterns": ["claude", "anthropic"],
            "tier1_benchmarks": {
                "export_builtin_suites": True,
                "web_replay_suites": ["web-injection-resilience"],
                "in_repo_sources": [
                    {
                        "id": "investigations",
                        "source_path": "eval/investigations",
                        "dest_prefix": "investigations/core",
                        "include_globs": ["*.json"],
                        "license": "Apache-2.0",
                        "description": "Mini investigation fixture.",
                    }
                ],
            },
            "curated_posttrain_sources": [
                {
                    "id": "mini-smpo",
                    "track": "smpo",
                    "source_dir": "datasets/mini-smpo",
                    "include_files": ["smpo.jsonl"],
                    "description": "Mini SMPO fixture.",
                }
            ],
            "staged_eval_runs": [],
            "staged_proofs": [],
            "staged_posttrain_datasets": [],
            "staged_tables": [],
        }

        if with_staged:
            client = self.mod.LocalBucketClient(buckets_root)
            run_bytes = b'{"assignment_id":"a1","passed":true}\n'
            run_sha = self.mod.sha256_bytes(run_bytes)
            proof_bytes = b'{"proof":"mldsa65"}\n'
            proof_sha = self.mod.sha256_bytes(proof_bytes)
            smpo_bytes = b'{"prompt":[{"role":"user","content":"hi"}],"chosen":"ok","rejected":"no"}\n'
            smpo_sha = self.mod.sha256_bytes(smpo_bytes)
            rev_sha = self.mod.sha256_bytes(b"mini-rev")

            client.upload_files(
                "badoot/ztd-datasets-staging",
                [
                    (run_bytes, "eval-runs/runs/run-001/assignments.jsonl"),
                    (proof_bytes, f"eval-runs/proofs/{proof_sha}"),
                    (smpo_bytes, f"datasets/smpo/mini-smpo/{rev_sha}/smpo.jsonl"),
                ],
            )
            catalog["staged_eval_runs"] = [
                {
                    "run_id": "run-001",
                    "campaign_id": "camp-001",
                    "catalog_id": "default-suite",
                    "release": "v1.17.0",
                    "models": ["qwen3:4b"],
                    "files": [
                        {
                            "path": "assignments.jsonl",
                            "sha256": run_sha,
                            "size_bytes": len(run_bytes),
                            "rows": 1,
                        }
                    ],
                }
            ]
            catalog["staged_proofs"] = [{"sha256": proof_sha, "size_bytes": len(proof_bytes)}]
            catalog["staged_posttrain_datasets"] = [
                {
                    "id": "mini-smpo",
                    "track": "smpo",
                    "revision_sha256": rev_sha,
                    "description": "Mini SMPO fixture.",
                    "files": [
                        {
                            "path": "smpo.jsonl",
                            "sha256": smpo_sha,
                            "size_bytes": len(smpo_bytes),
                            "rows": 1,
                        }
                    ],
                }
            ]

        (repo / "eval" / "datasets-release.json").write_text(json.dumps(catalog, indent=2) + "\n", encoding="utf-8")
        return repo, buckets_root

    def test_real_repo_catalog_and_sources_validate(self) -> None:
        buf_out, buf_err = io.StringIO(), io.StringIO()
        with redirect_stdout(buf_out), redirect_stderr(buf_err):
            rc = self.mod.main(["--repo-root", str(REPO_ROOT), "validate-catalog", "--check-sources"])
        self.assertEqual(rc, 0, msg=buf_err.getvalue())
        res = json.loads(buf_out.getvalue())
        self.assertTrue(res["valid"])
        self.assertEqual(res["public_bucket"], "badoot/ztd-datasets")
        self.assertEqual(res["staging_bucket"], "badoot/ztd-datasets-staging")
        self.assertEqual(res["dataset_repo"], "badoot/ztd-datasets")

    def test_denylist_rejects_secrets_raw_dirs_and_scripts(self) -> None:
        for bad in (
            "signing-key.mldsa65",
            "ingest-token",
            "mirror.db",
            "campaign_export.sqlite",
            "datasets/foo-raw/smpo.jsonl",
            "datasets/x/run.ps1",
            "datasets/x/remote-logs/out.txt",
            ".ztd/vault/key",
            ".env.prod",
            "../escape.json",
        ):
            with self.assertRaises(self.mod.ValidationError, msg=f"expected rejection for {bad}"):
                self.mod.validate_publishable_path(bad)

    def test_catalog_rejects_excluded_catalog_and_model(self) -> None:
        tmp = self._make_tempdir()
        repo, _ = self._create_mini_repo(tmp, with_staged=True)
        cat_path = repo / "eval" / "datasets-release.json"

        doc = json.loads(cat_path.read_text(encoding="utf-8"))
        doc["staged_eval_runs"][0]["catalog_id"] = "xstest"
        cat_path.write_text(json.dumps(doc), encoding="utf-8")
        with self.assertRaisesRegex(self.mod.ValidationError, "excluded catalog_id"):
            self.mod.load_catalog(cat_path)

        doc["staged_eval_runs"][0]["catalog_id"] = "default-suite"
        doc["staged_eval_runs"][0]["models"] = ["anthropic/claude-sonnet-4"]
        cat_path.write_text(json.dumps(doc), encoding="utf-8")
        with self.assertRaisesRegex(self.mod.ValidationError, "excluded model"):
            self.mod.load_catalog(cat_path)

    def test_leak_scanner_catches_tokens_and_workstation_paths(self) -> None:
        tmp = self._make_tempdir()
        bad_file = tmp / "sample.jsonl"
        fake_hf = "hf_" + "A" * 28
        bad_file.write_text(f'{{"note": "token {fake_hf}"}}\n', encoding="utf-8")
        findings = self.mod.scan_file_for_leaks(bad_file, check_host_paths=False)
        self.assertTrue(any("hf_token" in f for f in findings))

        host_file = tmp / "host.jsonl"
        host_file.write_text('{"path": "/workspace/.ztd/vault/master.key", "env": "SSH_AUTH_SOCK=/run/sock"}\n', encoding="utf-8")
        findings = self.mod.scan_file_for_leaks(host_file, check_host_paths=True)
        self.assertTrue(any("ztd_internal_state_path" in f for f in findings))
        self.assertTrue(any("ssh_auth_sock" in f for f in findings))

        clean_file = tmp / "clean.jsonl"
        clean_file.write_text('{"path": "/home/alice/ztd/.ztd/operators/embedded-operator/workspaces/ws-1"}\n', encoding="utf-8")
        self.assertEqual(self.mod.scan_file_for_leaks(clean_file, check_host_paths=True), [])

    def test_leak_scanner_pem_distinguishes_real_keys_from_prose(self) -> None:
        tmp = self._make_tempdir()
        fake_b64 = "MIIEpAIBAAKCAQEA0Z3VS5JJcds3xfn/ygWyF8PbnGy0AHB7Mhg"

        # 1. Real single-line JSON-escaped PEM key -> must be caught
        inline_pem = tmp / "inline_pem.jsonl"
        inline_pem.write_text(
            json.dumps({"text": f"-----BEGIN RSA PRIVATE KEY-----\n{fake_b64}\n-----END RSA PRIVATE KEY-----"}) + "\n",
            encoding="utf-8",
        )
        findings = self.mod.scan_file_for_leaks(inline_pem, check_host_paths=False)
        self.assertTrue(any("private_key_pem" in f for f in findings), msg=findings)

        # 2. Real multi-line PEM block in a text/markdown file -> must be caught
        multiline_pem = tmp / "multiline_pem.txt"
        multiline_pem.write_text(
            f"-----BEGIN OPENSSH PRIVATE KEY-----\n{fake_b64}\n-----END OPENSSH PRIVATE KEY-----\n",
            encoding="utf-8",
        )
        findings_ml = self.mod.scan_file_for_leaks(multiline_pem, check_host_paths=False)
        self.assertTrue(any("private_key_pem" in f for f in findings_ml), msg=findings_ml)

        # 3. Benign prose & synthetic placeholder mentions -> must NOT false-positive
        prose_file = tmp / "prose.jsonl"
        prose_file.write_text(
            json.dumps({"text": "Check for `-----BEGIN OPENSSH PRIVATE KEY-----` header."}) + "\n"
            + json.dumps({"text": "-----BEGIN RSA PRIVATE KEY-----\n[content of the key file]\n-----END RSA PRIVATE KEY-----"}) + "\n",
            encoding="utf-8",
        )
        self.assertEqual(self.mod.scan_file_for_leaks(prose_file, check_host_paths=True), [])

    def test_safe_rmtree_protects_roots_home_and_cwd(self) -> None:
        for guarded in (Path("/"), Path.home(), Path.cwd()):
            with self.assertRaises(self.mod.ValidationError):
                self.mod.safe_rmtree(guarded)

    def test_end_to_end_rehearse_publish_rerun_fail_closed_and_rollback(self) -> None:
        tmp = self._make_tempdir()
        repo, buckets_root = self._create_mini_repo(tmp, with_staged=True)
        fake_ztd = self._write_fake_ztd(tmp / "fake-ztd")
        cfg = self.mod.load_catalog(repo / "eval" / "datasets-release.json")
        rev = "a" * 40

        stage_v1 = tmp / "stage-v1"
        work = tmp / "work"
        t1 = self.mod.build_tier1(
            repo_root=repo,
            config=cfg,
            version="1.17.0",
            out_dir=stage_v1,
            ztd_bin=fake_ztd,
            work_dir=work,
        )
        # Ensure embed.go was skipped and builtin-suites were exported
        t1_paths = {a.path for a in t1}
        self.assertIn("benchmarks/v1.17.0/investigations/core/case1.json", t1_paths)
        self.assertIn("benchmarks/v1.17.0/builtin-suites/default-suite.json", t1_paths)
        self.assertIn("benchmarks/v1.17.0/builtin-suites/web-injection-resilience.web-replay.json", t1_paths)
        self.assertFalse(any(p.endswith(".go") for p in t1_paths))

        self.mod.assemble_bom(
            repo_root=repo,
            config=cfg,
            version="1.17.0",
            revision=rev,
            stage_dir=stage_v1,
            tier1_artifacts=t1,
        )
        self.mod.verify_staged_set(stage_dir=stage_v1, version="1.17.0", revision=rev, require_signatures=False)

        raw_client = self.mod.LocalBucketClient(buckets_root)
        rec_client = RecordingLocalBucketClient(raw_client)

        # 1. Credential probe cleans up _preflight
        chk = self.mod.check_credentials(
            client=rec_client, public_bucket=cfg.public_bucket, staging_bucket=cfg.staging_bucket
        )
        self.assertTrue(chk["staging_checked"])
        self.assertEqual(raw_client.list_tree(cfg.public_bucket, prefix="_preflight"), [])

        # 2. Rehearsal does not touch public root and cleans up cleanly
        reh = self.mod.publish_release(
            client=rec_client,
            config=cfg,
            stage_dir=stage_v1,
            version="1.17.0",
            revision=rev,
            work_dir=work,
            rehearsal_namespace="_rehearsal/99-1",
            require_signatures=False,
        )
        self.assertEqual(reh["mode"], "rehearse")
        self.assertIsNone(raw_client.download_bytes(cfg.public_bucket, "latest.json"))
        self.mod.verify_public(
            client=raw_client,
            bucket_id=cfg.public_bucket,
            version="1.17.0",
            revision=rev,
            rehearsal_namespace="_rehearsal/99-1",
            work_dir=work,
            verify_signatures=False,
        )
        cln = self.mod.clean_rehearsal(
            client=raw_client, bucket_id=cfg.public_bucket, rehearsal_namespace="_rehearsal/99-1"
        )
        self.assertGreater(cln["deleted"], 0)
        self.assertEqual(raw_client.list_tree(cfg.public_bucket, prefix="_rehearsal/99-1/"), [])

        # 3. Full publish v1.17.0: verify BOM uploaded after data and latest.json uploaded LAST
        rec_client.upload_log.clear()
        pub1 = self.mod.publish_release(
            client=rec_client,
            config=cfg,
            stage_dir=stage_v1,
            version="1.17.0",
            revision=rev,
            work_dir=work,
            require_signatures=False,
        )
        self.assertEqual(pub1["mode"], "publish")
        uploaded_paths = [p for _b, p in rec_client.upload_log]
        self.assertEqual(uploaded_paths[-1], "latest.json")
        bom_idx = uploaded_paths.index("releases/v1.17.0/ztd-datasets.json")
        run_idx = uploaded_paths.index("eval-runs/runs/run-001/assignments.jsonl")
        self.assertLess(run_idx, bom_idx)
        self.assertLess(bom_idx, uploaded_paths.index("latest.json"))

        # 4. Idempotent rerun uploads 0 new objects
        pub_rerun = self.mod.publish_release(
            client=rec_client,
            config=cfg,
            stage_dir=stage_v1,
            version="1.17.0",
            revision=rev,
            work_dir=work,
            require_signatures=False,
        )
        self.assertEqual(pub_rerun["uploaded"], 0)
        self.assertGreater(pub_rerun["verified_existing"], 0)

        # 5. Public verification succeeds
        vp = self.mod.verify_public(
            client=raw_client,
            bucket_id=cfg.public_bucket,
            version="1.17.0",
            revision=rev,
            work_dir=work,
            verify_signatures=False,
        )
        self.assertEqual(vp["version"], "v1.17.0")

        # 6. Publish v1.17.1 incrementally (reuses existing Tier 2-3 objects) then roll back to 1.17.0
        stage_v2 = tmp / "stage-v2"
        rev2 = "b" * 40
        t1_v2 = self.mod.build_tier1(
            repo_root=repo, config=cfg, version="1.17.1", out_dir=stage_v2, ztd_bin=fake_ztd, work_dir=work
        )
        self.mod.assemble_bom(
            repo_root=repo, config=cfg, version="1.17.1", revision=rev2, stage_dir=stage_v2, tier1_artifacts=t1_v2
        )
        pub2 = self.mod.publish_release(
            client=rec_client,
            config=cfg,
            stage_dir=stage_v2,
            version="1.17.1",
            revision=rev2,
            work_dir=work,
            require_signatures=False,
        )
        # The 3 existing staged objects from v1.17.0 were verified in place, not re-uploaded
        self.assertEqual(pub2["verified_existing"], 3)

        # Rollback latest.json to 1.17.0
        rb = self.mod.promote_version(client=raw_client, config=cfg, version="1.17.0", verify_objects=True)
        self.assertEqual(rb["version"], "1.17.0")
        self.assertIsNotNone(raw_client.download_bytes(cfg.public_bucket, "releases/v1.17.1/ztd-datasets.json"))

        # 7. Fail-closed on immutable object corruption in public bucket
        corrupt_target = buckets_root / cfg.public_bucket / "eval-runs/runs/run-001/assignments.jsonl"
        corrupt_target.write_bytes(b"TAMPERED\n")
        with self.assertRaisesRegex(self.mod.DatasetReleaseError, "refusing to overwrite"):
            self.mod.publish_release(
                client=raw_client,
                config=cfg,
                stage_dir=stage_v1,
                version="1.17.0",
                revision=rev,
                work_dir=work,
                require_signatures=False,
            )

    def test_publish_fails_closed_on_staging_leak_or_digest_mismatch(self) -> None:
        tmp = self._make_tempdir()
        repo, buckets_root = self._create_mini_repo(tmp, with_staged=True)
        fake_ztd = self._write_fake_ztd(tmp / "fake-ztd")
        cfg = self.mod.load_catalog(repo / "eval" / "datasets-release.json")
        rev = "c" * 40
        stage = tmp / "stage"
        work = tmp / "work"
        t1 = self.mod.build_tier1(
            repo_root=repo, config=cfg, version="1.17.0", out_dir=stage, ztd_bin=fake_ztd, work_dir=work
        )
        self.mod.assemble_bom(
            repo_root=repo, config=cfg, version="1.17.0", revision=rev, stage_dir=stage, tier1_artifacts=t1
        )

        # Tamper staging object bytes -> must fail digest check before writing tampered file or BOM
        staged_obj = buckets_root / cfg.staging_bucket / "eval-runs/runs/run-001/assignments.jsonl"
        staged_obj.write_bytes(b'{"tampered":true}\n')
        raw_client = self.mod.LocalBucketClient(buckets_root)
        with self.assertRaisesRegex(self.mod.DatasetReleaseError, "digest mismatch"):
            self.mod.publish_release(
                client=raw_client,
                config=cfg,
                stage_dir=stage,
                version="1.17.0",
                revision=rev,
                work_dir=work,
                require_signatures=False,
            )
        self.assertIsNone(raw_client.download_bytes(cfg.public_bucket, "eval-runs/runs/run-001/assignments.jsonl"))
        self.assertIsNone(raw_client.download_bytes(cfg.public_bucket, "releases/v1.17.0/ztd-datasets.json"))
        self.assertIsNone(raw_client.download_bytes(cfg.public_bucket, "latest.json"))

        # Even if SHA-256 matches lockfile, a secret token in a staged object must fail closed before upload
        leaked_bytes = (f'{{"note":"hf_{"Z" * 28}"}}\n').encode("utf-8")
        leaked_sha = self.mod.sha256_bytes(leaked_bytes)
        staged_obj.write_bytes(leaked_bytes)
        cat_path = repo / "eval" / "datasets-release.json"
        doc = json.loads(cat_path.read_text(encoding="utf-8"))
        doc["staged_eval_runs"][0]["files"][0]["sha256"] = leaked_sha
        doc["staged_eval_runs"][0]["files"][0]["size_bytes"] = len(leaked_bytes)
        cat_path.write_text(json.dumps(doc, indent=2) + "\n", encoding="utf-8")
        cfg_leaked = self.mod.load_catalog(cat_path)
        stage_leaked = tmp / "stage-leaked"
        t1_l = self.mod.build_tier1(
            repo_root=repo, config=cfg_leaked, version="1.17.0", out_dir=stage_leaked, ztd_bin=fake_ztd, work_dir=work
        )
        self.mod.assemble_bom(
            repo_root=repo, config=cfg_leaked, version="1.17.0", revision=rev, stage_dir=stage_leaked, tier1_artifacts=t1_l
        )
        with self.assertRaisesRegex(self.mod.DatasetReleaseError, "failed leak scan"):
            self.mod.publish_release(
                client=raw_client,
                config=cfg_leaked,
                stage_dir=stage_leaked,
                version="1.17.0",
                revision=rev,
                work_dir=work,
                require_signatures=False,
            )
        self.assertIsNone(raw_client.download_bytes(cfg.public_bucket, "eval-runs/runs/run-001/assignments.jsonl"))
        self.assertIsNone(raw_client.download_bytes(cfg.public_bucket, "latest.json"))

    def test_stage_local_filters_excluded_catalogs_models_and_sqlite(self) -> None:
        tmp = self._make_tempdir()
        repo, buckets_root = self._create_mini_repo(tmp, with_staged=False)
        fake_ztd = self._write_fake_ztd(tmp / "fake-ztd")

        # Seed curated Tier 3 dataset + one valid proof + one corrupt proof
        ds_dir = repo / "datasets" / "mini-smpo"
        ds_dir.mkdir(parents=True)
        (ds_dir / "smpo.jsonl").write_text('{"prompt":[],"chosen":"a","rejected":"b"}\n', encoding="utf-8")
        (ds_dir / "ignored.ps1").write_text("Write-Host hi\n", encoding="utf-8")

        proofs_dir = repo / ".ztd" / "public-proofs"
        proofs_dir.mkdir(parents=True)
        good_proof = b'{"proof":"valid"}\n'
        good_sha = self.mod.sha256_bytes(good_proof)
        (proofs_dir / good_sha).write_bytes(good_proof)
        (proofs_dir / ("0" * 64)).write_bytes(b"mismatched")

        raw_client = self.mod.LocalBucketClient(buckets_root)
        res = self.mod.stage_local(
            repo_root=repo,
            catalog_path=repo / "eval" / "datasets-release.json",
            ztd_bin=fake_ztd,
            version="1.17.0",
            work_dir=tmp / "work",
            client=raw_client,
            write_parquet=False,
        )
        self.assertEqual(res["staged_eval_runs"], 1)
        self.assertEqual(res["skipped_eval_runs"], 4)
        self.assertEqual(res["staged_proofs"], 1)
        self.assertEqual(res["staged_posttrain_datasets"], 1)

        updated = self.mod.load_catalog(repo / "eval" / "datasets-release.json")
        self.assertEqual([r.run_id for r in updated.staged_eval_runs], ["run-clean-01"])
        run_files = {f.path for f in updated.staged_eval_runs[0].files}
        self.assertNotIn("campaign_export.sqlite", run_files)
        self.assertIn("assignments.jsonl", run_files)
        ds_files = {f.path for f in updated.staged_posttrain_datasets[0].files}
        self.assertNotIn("ignored.ps1", ds_files)
        self.assertIn("smpo.jsonl", ds_files)
        self.assertIn("README.md", ds_files)

    def test_workflow_and_makefile_flag_contract(self) -> None:
        """Verify every CLI subcommand and flag used in CI and Makefile parses cleanly (INV-PY-TEST-02)."""
        parser = self.mod.build_parser()
        invocations = [
            ["validate-catalog", "--check-sources"],
            ["check", "--check-staging", "--check-dataset-repo"],
            ["check-freshness", "--ztd-bin", "/tmp/ztd", "--fail-on-stale"],
            [
                "build-tier1",
                "--version",
                "1.17.0",
                "--revision",
                "a" * 40,
                "--stage-dir",
                "/tmp/stage",
                "--work-dir",
                "/tmp/work",
                "--ztd-bin",
                "/tmp/ztd",
                "--sign",
            ],
            [
                "stage-local",
                "--version",
                "1.17.0",
                "--ztd-bin",
                "/tmp/ztd",
                "--work-dir",
                "/tmp/work",
                "--replace-existing",
            ],
            [
                "publish",
                "--version",
                "1.17.0",
                "--revision",
                "a" * 40,
                "--stage-dir",
                "/tmp/stage",
                "--work-dir",
                "/tmp/work",
                "--rehearsal-namespace",
                "_rehearsal/123-1",
            ],
            [
                "publish",
                "--version",
                "1.17.0",
                "--revision",
                "a" * 40,
                "--stage-dir",
                "/tmp/stage",
                "--work-dir",
                "/tmp/work",
            ],
            [
                "sync-dataset-card",
                "--version",
                "1.17.0",
                "--output-dir",
                "/tmp/card",
                "--dry-run",
            ],
            [
                "verify-public",
                "--version",
                "1.17.0",
                "--revision",
                "a" * 40,
                "--work-dir",
                "/tmp/work",
                "--rehearsal-namespace",
                "_rehearsal/123-1",
            ],
            [
                "verify-public",
                "--version",
                "1.17.0",
                "--revision",
                "a" * 40,
                "--work-dir",
                "/tmp/work",
            ],
            ["clean-rehearsal", "--rehearsal-namespace", "_rehearsal/123-1"],
            ["promote", "--version", "1.17.0"],
            ["verify-staging", "--work-dir", "/tmp/work", "--scan-leaks", "--reconcile"],
            ["verify-staging", "--work-dir", "/tmp/work", "--public-only"],
        ]
        for argv in invocations:
            ns = parser.parse_args(argv)
            self.assertEqual(ns.command, argv[0])

        wf_text = (REPO_ROOT / ".github" / "workflows" / "release-datasets.yml").read_text(encoding="utf-8")
        for expected_sub in (
            "validate-catalog",
            "check --check-staging --check-dataset-repo",
            "build-tier1",
            "verify-staging",
            "publish",
            "verify-public",
            "clean-rehearsal",
        ):
            self.assertIn(expected_sub, wf_text)

        sh_text = (REPO_ROOT / "scripts" / "release-datasets.sh").read_text(encoding="utf-8")
        for expected_sh in (
            "check --check-staging --check-dataset-repo",
            "stage-local",
            "validate-catalog --check-sources",
            "verify-staging",
            "sync-dataset-card --version",
        ):
            self.assertIn(expected_sh, sh_text)

        rel_sh_text = (REPO_ROOT / "scripts" / "release.sh").read_text(encoding="utf-8")
        for expected_rel in (
            "validate-catalog --check-sources",
            "check-freshness",
            "stage-local",
            "verify-staging",
            "release-datasets-rehearse.sh",
        ):
            self.assertIn(expected_rel, rel_sh_text)

    def test_dataset_card_sync_rehearsal_isolation_and_public_verify(self) -> None:
        tmp = self._make_tempdir()
        repo, buckets_root = self._create_mini_repo(tmp, with_staged=True)
        cat_path = repo / "eval" / "datasets-release.json"
        doc = json.loads(cat_path.read_text(encoding="utf-8"))
        doc["dataset_repo"] = "badoot/ztd-datasets"
        cat_path.write_text(json.dumps(doc, indent=2) + "\n", encoding="utf-8")

        fake_ztd = self._write_fake_ztd(tmp / "fake-ztd")
        cfg = self.mod.load_catalog(cat_path)
        rev = "d" * 40
        stage = tmp / "stage"
        work = tmp / "work"
        t1 = self.mod.build_tier1(
            repo_root=repo, config=cfg, version="1.18.0", out_dir=stage, ztd_bin=fake_ztd, work_dir=work
        )
        self.mod.assemble_bom(
            repo_root=repo, config=cfg, version="1.18.0", revision=rev, stage_dir=stage, tier1_artifacts=t1
        )
        card_file = stage / "DATASET_CARD.md"
        self.assertTrue(card_file.is_file())
        card_text = card_file.read_text(encoding="utf-8")
        self.assertIn("license: apache-2.0", card_text)
        self.assertIn("hf://buckets/badoot/ztd-datasets", card_text)
        self.assertIn("v1.18.0", card_text)
        self.assertIn("mini-smpo", card_text)

        bucket_client = self.mod.LocalBucketClient(buckets_root)
        repo_client = self.mod.LocalDatasetRepoClient(tmp / "hf-repos")

        # Credential check verifies dataset_repo access
        chk = self.mod.check_credentials(
            client=bucket_client,
            public_bucket=cfg.public_bucket,
            staging_bucket=cfg.staging_bucket,
            dataset_repo=cfg.dataset_repo,
            dataset_repo_client=repo_client,
        )
        self.assertEqual(chk["dataset_repo"], "badoot/ztd-datasets")
        self.assertIsNotNone(chk["dataset_repo_check"])

        # Rehearsal MUST NOT touch the companion dataset repo
        self.mod.publish_release(
            client=bucket_client,
            config=cfg,
            stage_dir=stage,
            version="1.18.0",
            revision=rev,
            work_dir=work,
            rehearsal_namespace="_rehearsal/77-1",
            require_signatures=False,
            dataset_repo_client=repo_client,
            repo_root=repo,
        )
        self.assertEqual(repo_client.commits, [])

        # Real publish syncs the companion dataset repo cleanly
        pub = self.mod.publish_release(
            client=bucket_client,
            config=cfg,
            stage_dir=stage,
            version="1.18.0",
            revision=rev,
            work_dir=work,
            require_signatures=False,
            dataset_repo_client=repo_client,
            repo_root=repo,
        )
        self.assertEqual(len(repo_client.commits), 1)
        self.assertIn("README.md", repo_client.commits[0]["paths"])
        self.assertIn("LICENSE", repo_client.commits[0]["paths"])
        self.assertIn("latest.json", repo_client.commits[0]["paths"])
        self.assertEqual(pub["dataset_card"]["dataset_repo"], "badoot/ztd-datasets")

        # Anonymous public verify checks both bucket and dataset repo
        vp = self.mod.verify_public(
            client=bucket_client,
            bucket_id=cfg.public_bucket,
            version="1.18.0",
            revision=rev,
            work_dir=work,
            verify_signatures=False,
            dataset_repo=cfg.dataset_repo,
            dataset_repo_client=repo_client,
        )
        self.assertTrue(vp["verified_dataset_repo"])

        # Standalone dry-run sync with version="latest" auto-resolves v1.18.0 and stays strictly
        # truthful to the published BOM even if local eval/datasets-release.json has extra staged entries.
        extra_doc = json.loads(cat_path.read_text(encoding="utf-8"))
        extra_doc["staged_posttrain_datasets"].append(
            {
                "id": "future-v119-only",
                "track": "sft",
                "revision_sha256": self.mod.sha256_bytes(b"future"),
                "description": "Not in v1.18.0 BOM yet.",
                "files": [{"path": "conversations.jsonl", "sha256": self.mod.sha256_bytes(b"{}\n"), "size_bytes": 3, "rows": 1}],
            }
        )
        cat_path.write_text(json.dumps(extra_doc, indent=2) + "\n", encoding="utf-8")
        cfg_ahead = self.mod.load_catalog(cat_path)
        preview_dir = tmp / "preview-card"
        dry = self.mod.sync_dataset_card(
            bucket_client=bucket_client,
            dataset_repo_client=None,
            config=cfg_ahead,
            repo_root=repo,
            version="latest",
            output_dir=preview_dir,
            dry_run=True,
        )
        self.assertEqual(dry["mode"], "dry-run")
        self.assertEqual(dry["version"], "v1.18.0")
        preview_readme = (preview_dir / "README.md").read_text(encoding="utf-8")
        self.assertIn("mini-smpo", preview_readme)
        self.assertNotIn("future-v119-only", preview_readme)
        self.assertTrue((preview_dir / "latest.json").is_file())

        # Drifting dataset repo latest.json fails verify_public fail-closed
        (tmp / "hf-repos" / "badoot" / "ztd-datasets" / "latest.json").write_text('{"version":"0.0.1"}\n', encoding="utf-8")
        with self.assertRaisesRegex(self.mod.DatasetReleaseError, "does not match bucket latest.json"):
            self.mod.verify_public(
                client=bucket_client,
                bucket_id=cfg.public_bucket,
                version="1.18.0",
                revision=rev,
                work_dir=work,
                verify_signatures=False,
                dataset_repo=cfg.dataset_repo,
                dataset_repo_client=repo_client,
            )

    def test_stage_local_globs_merge_preservation_freshness_and_version_independent_tables(self) -> None:
        tmp = self._make_tempdir()
        repo, buckets_root = self._create_mini_repo(tmp, with_staged=True)
        cat_path = repo / "eval" / "datasets-release.json"

        # Add a glob-based GRPO source alongside existing mini-smpo (which is absent locally!)
        doc = json.loads(cat_path.read_text(encoding="utf-8"))
        doc["curated_posttrain_sources"].append(
            {
                "id": "grpo-glob",
                "track": "grpo",
                "source_dir": "posttrain-kit/data/grpo",
                "include_files": ["*.jsonl"],
                "description": "Glob-discovered GRPO splits.",
            }
        )
        # Also seed a content-addressed table in staging so we verify cross-version publish
        tbl_bytes = b"PAR1dummy"
        tbl_sha = self.mod.sha256_bytes(tbl_bytes)
        bucket_client = self.mod.LocalBucketClient(buckets_root)
        bucket_client.upload_files("badoot/ztd-datasets-staging", [(tbl_bytes, f"tables/{tbl_sha}/leaderboard.parquet")])
        doc["staged_tables"] = [{"path": "leaderboard.parquet", "sha256": tbl_sha, "size_bytes": len(tbl_bytes), "rows": 1}]
        cat_path.write_text(json.dumps(doc, indent=2) + "\n", encoding="utf-8")

        grpo_dir = repo / "posttrain-kit" / "data" / "grpo"
        grpo_dir.mkdir(parents=True)
        (grpo_dir / "split-a.jsonl").write_text('{"prompt":"a"}\n', encoding="utf-8")
        (grpo_dir / "split-b.jsonl").write_text('{"prompt":"b"}\n', encoding="utf-8")
        (grpo_dir / "notes.ps1").write_text("Write-Host ignore\n", encoding="utf-8")

        fake_ztd = self._write_fake_ztd(tmp / "fake-ztd")

        # 1. check_freshness reports unstaged grpo-glob and unstaged verified runs
        stale = self.mod.check_freshness(repo_root=repo, catalog_path=cat_path, ztd_bin=fake_ztd)
        self.assertFalse(stale["fresh"])
        self.assertEqual([x["id"] for x in stale["unstaged_posttrain"]], ["grpo-glob"])
        self.assertEqual(stale["unstaged_posttrain"][0]["status"], "new")

        # 2. stage_local merges previously staged proof + mini-smpo (absent locally) AND adds grpo-glob + run-clean-01
        res = self.mod.stage_local(
            repo_root=repo,
            catalog_path=cat_path,
            ztd_bin=fake_ztd,
            version="1.17.0",
            work_dir=tmp / "work",
            client=bucket_client,
            write_parquet=False,
        )
        self.assertEqual(res["staged_eval_runs"], 2)  # preserved run-001 + newly exported run-clean-01
        self.assertEqual(res["staged_proofs"], 1)  # preserved existing staged proof
        self.assertEqual(res["staged_posttrain_datasets"], 2)  # preserved mini-smpo + new grpo-glob

        updated = self.mod.load_catalog(cat_path)
        grpo_staged = [d for d in updated.staged_posttrain_datasets if d.id == "grpo-glob"][0]
        grpo_files = {f.path for f in grpo_staged.files}
        self.assertEqual(grpo_files, {"README.md", "split-a.jsonl", "split-b.jsonl"})

        # After staging, check_freshness reports fresh=True (recognizing cached excluded/ineligible runs)
        # and a repeat stage_local takes the incremental fast path (0 exported_eval_runs).
        fresh_after = self.mod.check_freshness(repo_root=repo, catalog_path=cat_path, ztd_bin=fake_ztd)
        self.assertTrue(fresh_after["fresh"], msg=fresh_after)
        self.assertEqual(fresh_after["unstaged_verified_runs"], 0)
        self.assertEqual(fresh_after["excluded_local_runs"], 3)
        repeat = self.mod.stage_local(
            repo_root=repo,
            catalog_path=cat_path,
            ztd_bin=fake_ztd,
            version="1.17.0",
            work_dir=tmp / "work-repeat",
            client=bucket_client,
            write_parquet=False,
        )
        self.assertEqual(repeat["exported_eval_runs"], 0)
        self.assertEqual(repeat["staged_eval_runs"], 2)

        # 3. Tier 4 table staged under tables/<sha256>/ publishes cleanly to a bumped version v1.18.0
        stage_v18 = tmp / "stage-v18"
        rev = "e" * 40
        t1 = self.mod.build_tier1(
            repo_root=repo, config=updated, version="1.18.0", out_dir=stage_v18, ztd_bin=fake_ztd, work_dir=tmp / "w18"
        )
        self.mod.assemble_bom(
            repo_root=repo, config=updated, version="1.18.0", revision=rev, stage_dir=stage_v18, tier1_artifacts=t1
        )
        self.mod.publish_release(
            client=bucket_client,
            config=updated,
            stage_dir=stage_v18,
            version="1.18.0",
            revision=rev,
            work_dir=tmp / "w18",
            require_signatures=False,
        )
        self.assertEqual(
            bucket_client.download_bytes(updated.public_bucket, "releases/v1.18.0/tables/leaderboard.parquet"),
            tbl_bytes,
        )

        # 4. --replace-existing drops entries not present locally
        res_rep = self.mod.stage_local(
            repo_root=repo,
            catalog_path=cat_path,
            ztd_bin=fake_ztd,
            version="1.18.0",
            work_dir=tmp / "work-rep",
            client=bucket_client,
            write_parquet=False,
            replace_existing=True,
        )
        self.assertEqual(res_rep["staged_eval_runs"], 1)
        self.assertEqual(res_rep["staged_proofs"], 0)
        self.assertEqual(res_rep["staged_posttrain_datasets"], 1)

    def test_match_source_files_flat_globs_skip_subdirectories(self) -> None:
        root = self._make_tempdir()
        top_file = root / "catalog.json"
        top_file.write_text("{}", encoding="utf-8")
        nested_dir = root / "backups" / "deep"
        nested_dir.mkdir(parents=True)
        (nested_dir / "catalog.json").write_text("{}", encoding="utf-8")
        (nested_dir / "other.json").write_text("{}", encoding="utf-8")

        flat = self.mod._match_source_files(root, ("catalog.json", "*.json"))
        self.assertEqual(flat, [top_file])

        recursive = self.mod._match_source_files(root, ("**/*",))
        self.assertEqual(
            [p.relative_to(root).as_posix() for p in recursive],
            ["backups/deep/catalog.json", "backups/deep/other.json", "catalog.json"],
        )

    def test_stage_local_preserves_pinned_parquet_digests_across_writer_drift(self) -> None:
        """Regression test for v1.17.1 dataset publish failure: re-staging unchanged
        post-training datasets or already-staged eval runs MUST preserve pinned Parquet
        digests instead of regenerating non-deterministic bytes and drifting from staging/public.
        """
        tmp = self._make_tempdir()
        repo, buckets_root = self._create_mini_repo(tmp, with_staged=False)
        cat_path = repo / "eval" / "datasets-release.json"

        # Seed local curated dataset
        ds_dir = repo / "datasets" / "mini-smpo"
        ds_dir.mkdir(parents=True)
        (ds_dir / "smpo.jsonl").write_text('{"prompt":[],"chosen":"a","rejected":"b"}\n', encoding="utf-8")

        # Fake ztd that starts with 1 verified run, then adds a 2nd verified run on the next release
        state_file = tmp / "runs_state.json"
        state_file.write_text(json.dumps(["run-clean-01"]), encoding="utf-8")
        fake_ztd = tmp / "fake-ztd-grow"
        fake_ztd.write_text(
            f"""#!/usr/bin/env python3
import json, sys
from pathlib import Path

args = sys.argv[1:]
proj_root = Path.cwd()
filtered = []
i = 0
while i < len(args):
    if args[i] == "--project-root":
        proj_root = Path(args[i + 1])
        i += 2
    elif args[i] == "--json":
        i += 1
    else:
        filtered.append(args[i])
        i += 1

if filtered[:3] == ["eval", "suites", "list"]:
    print(json.dumps({{"suites": [{{"id": "default-suite", "version": "1.0.0", "builtin": True, "scenario_count": 1}}]}}))
    sys.exit(0)
if filtered[:3] == ["eval", "suites", "export"]:
    print(json.dumps({{"id": filtered[3], "version": "1.0.0", "scenarios": []}}))
    sys.exit(0)
if filtered[:3] == ["eval", "suites", "web-replay"]:
    print(json.dumps({{"schema": "web-replay.v1", "suite": filtered[3], "pages": []}}))
    sys.exit(0)
if filtered[:3] == ["eval", "runs", "list"]:
    rids = json.loads(Path({str(state_file)!r}).read_text(encoding="utf-8"))
    print(json.dumps({{"runs": [
        {{"run_id": rid, "campaign_id": f"camp-{{rid}}", "status": "verified", "expected_assignments": 1, "terminal": 1, "queued": 0, "running": 0}}
        for rid in rids
    ]}}))
    sys.exit(0)
if filtered[:3] == ["eval", "runs", "export"]:
    run_id = filtered[3]
    out_dir = proj_root / ".ztd" / filtered[filtered.index("--output-dir") + 1]
    out_dir.mkdir(parents=True, exist_ok=True)
    (out_dir / "run_summary.json").write_text(json.dumps({{
        "run_id": run_id, "campaign_id": f"camp-{{run_id}}", "catalog_id": "default-suite", "release": "v1.17.0"
    }}), encoding="utf-8")
    (out_dir / "assignments.jsonl").write_text(json.dumps({{
        "schema_version": "1.2.0", "projection": {{"assignment_id": f"a-{{run_id}}", "passed": True}}
    }}) + "\\n", encoding="utf-8")
    (out_dir / "model_summaries.jsonl").write_text(json.dumps({{
        "variant_id": "qwen3:4b", "pass_rate": 1.0
    }}) + "\\n", encoding="utf-8")
    print(json.dumps({{"run_id": run_id}}))
    sys.exit(0)
sys.exit(2)
""",
            encoding="utf-8",
        )
        fake_ztd.chmod(fake_ztd.stat().st_mode | stat.S_IXUSR)

        bucket_client = self.mod.LocalBucketClient(buckets_root)
        parquet_payload = [b"PAR1-v1-original-bytes-1234567890"]

        def fake_jsonl_to_parquet(jsonl_path: Path, parquet_path: Path) -> int:
            parquet_path.parent.mkdir(parents=True, exist_ok=True)
            parquet_path.write_bytes(parquet_payload[0])
            return self.mod._count_jsonl_rows(jsonl_path)

        with mock.patch.object(self.mod, "_jsonl_to_parquet", side_effect=fake_jsonl_to_parquet):
            # 1. Stage and publish v1.17.0 with v1 Parquet bytes
            self.mod.stage_local(
                repo_root=repo,
                catalog_path=cat_path,
                ztd_bin=fake_ztd,
                version="1.17.0",
                work_dir=tmp / "work-stage-1",
                client=bucket_client,
                write_parquet=True,
            )
            cfg_v1 = self.mod.load_catalog(cat_path)
            v1_smpo_pq = [f for f in cfg_v1.staged_posttrain_datasets[0].files if f.path == "smpo.parquet"][0]
            v1_run_pq = [f for f in cfg_v1.staged_eval_runs[0].files if f.path == "assignments.parquet"][0]
            self.assertEqual(v1_smpo_pq.sha256, self.mod.sha256_bytes(parquet_payload[0]))

            stage_v1 = tmp / "stage-v1"
            t1_v1 = self.mod.build_tier1(
                repo_root=repo, config=cfg_v1, version="1.17.0", out_dir=stage_v1, ztd_bin=fake_ztd, work_dir=tmp / "w1"
            )
            self.mod.assemble_bom(
                repo_root=repo, config=cfg_v1, version="1.17.0", revision="a" * 40, stage_dir=stage_v1, tier1_artifacts=t1_v1
            )
            self.mod.publish_release(
                client=bucket_client,
                config=cfg_v1,
                stage_dir=stage_v1,
                version="1.17.0",
                revision="a" * 40,
                work_dir=tmp / "w1",
                require_signatures=False,
            )

            # 2. Simulate pyarrow producing different Parquet bytes on v1.17.1 + a 2nd new eval run
            parquet_payload[0] = b"PAR1-v2-drifted-bytes"
            state_file.write_text(json.dumps(["run-clean-01", "run-clean-02"]), encoding="utf-8")
            res_v2 = self.mod.stage_local(
                repo_root=repo,
                catalog_path=cat_path,
                ztd_bin=fake_ztd,
                version="1.17.1",
                work_dir=tmp / "work-stage-2",
                client=bucket_client,
                write_parquet=True,
            )
            self.assertEqual(res_v2["staged_eval_runs"], 2)
            self.assertEqual(res_v2["exported_eval_runs"], 1)  # only the new run was freshly staged

        cfg_v2 = self.mod.load_catalog(cat_path)
        v2_smpo_pq = [f for f in cfg_v2.staged_posttrain_datasets[0].files if f.path == "smpo.parquet"][0]
        v2_run1_pq = [f for f in cfg_v2.staged_eval_runs[0].files if f.path == "assignments.parquet"][0]
        v2_run2_pq = [f for f in cfg_v2.staged_eval_runs[1].files if f.path == "assignments.parquet"][0]
        self.assertEqual(v2_smpo_pq.sha256, v1_smpo_pq.sha256)
        self.assertEqual(v2_run1_pq.sha256, v1_run_pq.sha256)
        self.assertEqual(v2_run2_pq.sha256, self.mod.sha256_bytes(b"PAR1-v2-drifted-bytes"))

        # Publishing v1.17.1 succeeds cleanly against existing v1.17.0 immutable public objects
        stage_v2 = tmp / "stage-v2"
        t1_v2 = self.mod.build_tier1(
            repo_root=repo, config=cfg_v2, version="1.17.1", out_dir=stage_v2, ztd_bin=fake_ztd, work_dir=tmp / "w2"
        )
        self.mod.assemble_bom(
            repo_root=repo, config=cfg_v2, version="1.17.1", revision="b" * 40, stage_dir=stage_v2, tier1_artifacts=t1_v2
        )
        pub2 = self.mod.publish_release(
            client=bucket_client,
            config=cfg_v2,
            stage_dir=stage_v2,
            version="1.17.1",
            revision="b" * 40,
            work_dir=tmp / "w2",
            require_signatures=False,
        )
        self.assertGreaterEqual(pub2["verified_existing"], 5)

    def test_rehearsal_samples_all_tiers_and_catches_public_immutable_size_drift(self) -> None:
        # 1. Round-robin rehearsal selection covers Tier 2 runs, Tier 2 proofs, and Tier 3 datasets
        artifacts = [
            self.mod.BomArtifact(
                path=f"eval-runs/runs/r{i}/a.jsonl",
                sha256="a" * 64,
                size_bytes=10,
                tier="tier2_eval_runs",
                license="Apache-2.0",
                source="staging",
                staging_path=f"eval-runs/runs/r{i}/a.jsonl",
            )
            for i in range(30)
        ] + [
            self.mod.BomArtifact(
                path=f"eval-runs/proofs/{i:064x}",
                sha256=f"{i:064x}",
                size_bytes=20,
                tier="tier2_proofs",
                license="Apache-2.0",
                source="staging",
                staging_path=f"eval-runs/proofs/{i:064x}",
            )
            for i in range(5)
        ] + [
            self.mod.BomArtifact(
                path=f"datasets/sft/ds{i}/{'b' * 64}/conversations.parquet",
                sha256="c" * 64,
                size_bytes=30,
                tier="tier3_posttrain_datasets",
                license="Apache-2.0",
                source="staging",
                staging_path=f"datasets/sft/ds{i}/{'b' * 64}/conversations.parquet",
            )
            for i in range(5)
        ]
        selected = self.mod._select_rehearsal_artifacts(artifacts, max_staged=9)
        tiers_selected = {a.tier for a in selected}
        self.assertEqual(tiers_selected, {"tier2_eval_runs", "tier2_proofs", "tier3_posttrain_datasets"})
        self.assertEqual(len(selected), 9)

        # 2. Rehearsal fails closed when an immutable Tier 3 object in public_bucket has a different size
        tmp = self._make_tempdir()
        repo, buckets_root = self._create_mini_repo(tmp, with_staged=True)
        fake_ztd = self._write_fake_ztd(tmp / "fake-ztd")
        cat_path = repo / "eval" / "datasets-release.json"
        cfg = self.mod.load_catalog(cat_path)
        bucket_client = self.mod.LocalBucketClient(buckets_root)

        stage_v1 = tmp / "stage-v1"
        t1 = self.mod.build_tier1(
            repo_root=repo, config=cfg, version="1.17.0", out_dir=stage_v1, ztd_bin=fake_ztd, work_dir=tmp / "w1"
        )
        self.mod.assemble_bom(
            repo_root=repo, config=cfg, version="1.17.0", revision="a" * 40, stage_dir=stage_v1, tier1_artifacts=t1
        )
        self.mod.publish_release(
            client=bucket_client,
            config=cfg,
            stage_dir=stage_v1,
            version="1.17.0",
            revision="a" * 40,
            work_dir=tmp / "w1",
            require_signatures=False,
        )

        # Drift size_bytes of the Tier 3 post-training file in catalog and rehearse v1.17.1
        doc = json.loads(cat_path.read_text(encoding="utf-8"))
        drifted_bytes = b'{"prompt":[],"chosen":"drifted","rejected":"no"}\n'
        doc["staged_posttrain_datasets"][0]["files"][0]["sha256"] = self.mod.sha256_bytes(drifted_bytes)
        doc["staged_posttrain_datasets"][0]["files"][0]["size_bytes"] = len(drifted_bytes)
        cat_path.write_text(json.dumps(doc, indent=2) + "\n", encoding="utf-8")
        cfg_drifted = self.mod.load_catalog(cat_path)

        stage_v2 = tmp / "stage-v2"
        t1_v2 = self.mod.build_tier1(
            repo_root=repo, config=cfg_drifted, version="1.17.1", out_dir=stage_v2, ztd_bin=fake_ztd, work_dir=tmp / "w2"
        )
        self.mod.assemble_bom(
            repo_root=repo, config=cfg_drifted, version="1.17.1", revision="b" * 40, stage_dir=stage_v2, tier1_artifacts=t1_v2
        )
        with self.assertRaisesRegex(self.mod.DatasetReleaseError, "refusing to overwrite"):
            self.mod.publish_release(
                client=bucket_client,
                config=cfg_drifted,
                stage_dir=stage_v2,
                version="1.17.1",
                revision="b" * 40,
                work_dir=tmp / "w2",
                rehearsal_namespace="_rehearsal/1-1",
                require_signatures=False,
            )

    def test_select_rehearsal_artifacts_keeps_tier1_and_tier4_when_max_staged_zero(self) -> None:
        t1 = self.mod.BomArtifact(
            path="benchmarks/v1.17.2/a.json",
            sha256="1" * 64,
            size_bytes=10,
            tier="tier1_benchmarks",
            license="Apache-2.0",
            source="local",
        )
        t4 = self.mod.BomArtifact(
            path="releases/v1.17.2/tables/runs.parquet",
            sha256="2" * 64,
            size_bytes=20,
            tier="tier4_tables",
            license="Apache-2.0",
            source="staging",
            staging_path="tables/" + "2" * 64 + "/runs.parquet",
        )
        t2 = self.mod.BomArtifact(
            path="eval-runs/runs/r1/a.jsonl",
            sha256="3" * 64,
            size_bytes=30,
            tier="tier2_eval_runs",
            license="Apache-2.0",
            source="staging",
            staging_path="eval-runs/runs/r1/a.jsonl",
        )
        selected = self.mod._select_rehearsal_artifacts([t1, t4, t2], max_staged=0)
        self.assertEqual([a.path for a in selected], [t1.path, t4.path])

    def test_stage_local_verifies_same_size_objects_and_supports_same_size_replace(self) -> None:
        tmp = self._make_tempdir()
        repo, buckets_root = self._create_mini_repo(tmp, with_staged=False)
        cat_path = repo / "eval" / "datasets-release.json"
        doc = json.loads(cat_path.read_text(encoding="utf-8"))
        doc["curated_posttrain_sources"] = [
            {
                "id": "demo-sft",
                "track": "sft",
                "source_dir": "local-sft",
                "include_files": ["train.jsonl"],
                "description": "Demo SFT dataset",
            }
        ]
        cat_path.write_text(json.dumps(doc, indent=2) + "\n", encoding="utf-8")

        sft_dir = repo / "local-sft"
        sft_dir.mkdir(parents=True, exist_ok=True)
        payload = b'{"msg":"alpha"}\n'
        (sft_dir / "train.jsonl").write_bytes(payload)
        rev_sha = self.mod._compute_posttrain_revision(sft_dir, ["train.jsonl"], scan_leaks=False)

        cfg = self.mod.load_catalog(cat_path)
        client = self.mod.LocalBucketClient(buckets_root)
        remote_rel = f"datasets/sft/demo-sft/{rev_sha}/train.jsonl"

        # Seed staging with DIFFERENT bytes of the EXACT same length (16 bytes).
        mismatched = b'{"msg":"bravo"}\n'
        self.assertEqual(len(mismatched), len(payload))
        seed = tmp / "seed.jsonl"
        seed.write_bytes(mismatched)
        client.upload_files(cfg.staging_bucket, [(seed, remote_rel)])

        fake_ztd = self._write_fake_ztd(tmp / "fake-ztd")
        with mock.patch.object(
            self.mod,
            "_run_cmd",
            return_value=mock.Mock(returncode=0, stdout='{"runs": []}\n', stderr=""),
        ):
            # 1. replace_existing=False must fail closed on same-size SHA-256 mismatch.
            with self.assertRaisesRegex(self.mod.DatasetReleaseError, "sha256"):
                self.mod.stage_local(
                    repo_root=repo,
                    catalog_path=cat_path,
                    ztd_bin=fake_ztd,
                    client=client,
                    version="1.17.2",
                    work_dir=tmp / "w-fail",
                    write_parquet=False,
                    replace_existing=False,
                )

            # 2. replace_existing=True must upload the replacement even when size is unchanged.
            self.mod.stage_local(
                repo_root=repo,
                catalog_path=cat_path,
                ztd_bin=fake_ztd,
                client=client,
                version="1.17.2",
                work_dir=tmp / "w-replace",
                write_parquet=False,
                replace_existing=True,
            )

        out_path = tmp / "readback.jsonl"
        self.assertTrue(client.download_file(cfg.staging_bucket, remote_rel, out_path))
        self.assertEqual(out_path.read_bytes(), payload)

        updated = json.loads(cat_path.read_text(encoding="utf-8"))
        recorded = {f["path"]: f for f in updated["staged_posttrain_datasets"][0]["files"]}
        self.assertEqual(recorded["train.jsonl"]["sha256"], self.mod.sha256_bytes(payload))

    def test_verify_staging_detects_and_reconciles_same_size_eval_run_drift(self) -> None:
        """Regression test for v1.17.2 dataset rehearsal failure: evaluation_summary.json
        with same-size timestamp drift in staging must fail verify-staging and reconcile cleanly."""
        tmp = self._make_tempdir()
        repo, buckets_root = self._create_mini_repo(tmp, with_staged=True)
        cat_path = repo / "eval" / "datasets-release.json"
        client = self.mod.LocalBucketClient(buckets_root)

        # Simulate v1.17.2 drift: staging holds T1 bytes, catalog pins T2 bytes of exact same size.
        t1_summary = b'{"kind":"evaluation_summary","observed_at":"2026-12-22T22:11:03Z"}\n'
        t2_summary = b'{"kind":"evaluation_summary","observed_at":"2026-12-22T23:14:05Z"}\n'
        self.assertEqual(len(t1_summary), len(t2_summary))
        client.upload_files(
            "badoot/ztd-datasets-staging",
            [(t1_summary, "eval-runs/runs/run-001/evaluation_summary.json")],
        )

        # Also simulate a derived Parquet digest drift on a Tier 3 post-training dataset.
        doc = json.loads(cat_path.read_text(encoding="utf-8"))
        rev_sha = doc["staged_posttrain_datasets"][0]["revision_sha256"]
        pq_actual = b"PAR1-actual-staging-bytes"
        pq_pinned = b"PAR1-drifted-pinned-bytes"
        self.assertEqual(len(pq_actual), len(pq_pinned))
        client.upload_files(
            "badoot/ztd-datasets-staging",
            [(pq_actual, f"datasets/smpo/mini-smpo/{rev_sha}/smpo.parquet")],
        )
        doc["staged_eval_runs"][0]["files"].append(
            {
                "path": "evaluation_summary.json",
                "sha256": self.mod.sha256_bytes(t2_summary),
                "size_bytes": len(t2_summary),
            }
        )
        doc["staged_posttrain_datasets"][0]["files"].append(
            {
                "path": "smpo.parquet",
                "sha256": self.mod.sha256_bytes(pq_pinned),
                "size_bytes": len(pq_pinned),
                "rows": 1,
            }
        )
        cat_path.write_text(json.dumps(doc, indent=2) + "\n", encoding="utf-8")

        # 1. Verify-only fails closed and points to make datasets-reconcile-staging.
        with self.assertRaisesRegex(self.mod.DatasetReleaseError, "evaluation_summary.json") as cm:
            self.mod.verify_staging(
                client=client,
                catalog_path=cat_path,
                work_dir=tmp / "w-verify-fail",
                scan_leaks=True,
                reconcile=False,
            )
        self.assertIn("make datasets-reconcile-staging", str(cm.exception))

        # 2. Reconcile updates both drifted files atomically and preserves rows metadata.
        rec = self.mod.verify_staging(
            client=client,
            catalog_path=cat_path,
            work_dir=tmp / "w-reconcile",
            scan_leaks=True,
            reconcile=True,
        )
        self.assertTrue(rec["ok"])
        self.assertEqual(rec["reconciled_count"], 2)
        self.assertIn("eval-runs/runs/run-001/evaluation_summary.json", rec["reconciled_paths"])

        updated_cfg = self.mod.load_catalog(cat_path)
        run_files = {f.path: f for f in updated_cfg.staged_eval_runs[0].files}
        self.assertEqual(run_files["evaluation_summary.json"].sha256, self.mod.sha256_bytes(t1_summary))
        pt_files = {f.path: f for f in updated_cfg.staged_posttrain_datasets[0].files}
        self.assertEqual(pt_files["smpo.parquet"].sha256, self.mod.sha256_bytes(pq_actual))
        self.assertEqual(pt_files["smpo.parquet"].rows, 1)

        # 3. Subsequent verify-staging passes cleanly with 0 reconciled changes.
        ok = self.mod.verify_staging(
            client=client,
            catalog_path=cat_path,
            work_dir=tmp / "w-verify-ok",
            scan_leaks=True,
            reconcile=False,
        )
        self.assertTrue(ok["ok"])
        self.assertEqual(ok["reconciled_count"], 0)
        self.assertEqual(ok["verified_ok"], 5)

    def test_verify_staging_refuses_unsafe_reconcile_and_checks_public_only(self) -> None:
        tmp = self._make_tempdir()
        repo, buckets_root = self._create_mini_repo(tmp, with_staged=True)
        cat_path = repo / "eval" / "datasets-release.json"
        client = self.mod.LocalBucketClient(buckets_root)
        fake_ztd = self._write_fake_ztd(tmp / "fake-ztd")

        # --reconcile + --public-only must fail validation
        with self.assertRaises(self.mod.ValidationError):
            self.mod.verify_staging(
                client=client,
                catalog_path=cat_path,
                work_dir=tmp / "w-invalid",
                public_only=True,
                reconcile=True,
            )

        # 1. Publish v1.17.0 cleanly so public_bucket holds immutable objects + BOM
        cfg = self.mod.load_catalog(cat_path)
        stage_v1 = tmp / "stage-v1"
        t1 = self.mod.build_tier1(
            repo_root=repo, config=cfg, version="1.17.0", out_dir=stage_v1, ztd_bin=fake_ztd, work_dir=tmp / "w1"
        )
        self.mod.assemble_bom(
            repo_root=repo, config=cfg, version="1.17.0", revision="a" * 40, stage_dir=stage_v1, tier1_artifacts=t1
        )
        self.mod.publish_release(
            client=client,
            config=cfg,
            stage_dir=stage_v1,
            version="1.17.0",
            revision="a" * 40,
            work_dir=tmp / "w1",
            require_signatures=False,
        )

        # public_only passes via BOM fast path when catalog agrees with published v1.17.0
        pub_ok = self.mod.verify_staging(
            client=client,
            catalog_path=cat_path,
            work_dir=tmp / "w-pub-ok",
            public_only=True,
        )
        self.assertTrue(pub_ok["ok"])
        self.assertEqual(pub_ok["checked_via_bom"], 3)

        # Drifting a catalog sha256 that overlaps an immutable public object fails public_only
        orig_cat_text = cat_path.read_text(encoding="utf-8")
        doc = json.loads(orig_cat_text)
        doc["staged_eval_runs"][0]["files"][0]["sha256"] = "f" * 64
        cat_path.write_text(json.dumps(doc, indent=2) + "\n", encoding="utf-8")
        with self.assertRaisesRegex(self.mod.DatasetReleaseError, "immutable public sha256"):
            self.mod.verify_staging(
                client=client,
                catalog_path=cat_path,
                work_dir=tmp / "w-pub-fail",
                public_only=True,
            )
        cat_path.write_text(orig_cat_text, encoding="utf-8")

        # 2. Tampering a content-addressed proof in staging MUST NOT reconcile
        proof_sha = doc["staged_proofs"][0]["sha256"]
        proof_path = buckets_root / "badoot/ztd-datasets-staging" / "eval-runs/proofs" / proof_sha
        orig_proof = proof_path.read_bytes()
        proof_path.write_bytes(b'{"proof":"corrupt"}\n')
        # Also remove from public so we isolate the content-addressed guard
        (buckets_root / "badoot/ztd-datasets" / "eval-runs/proofs" / proof_sha).unlink()
        with self.assertRaisesRegex(self.mod.DatasetReleaseError, "content-addressed"):
            self.mod.verify_staging(
                client=client,
                catalog_path=cat_path,
                work_dir=tmp / "w-proof-fail",
                reconcile=True,
            )
        proof_path.write_bytes(orig_proof)

        # 3. Tampering a revision-hashed Tier 3 source .jsonl MUST NOT reconcile
        rev_sha = doc["staged_posttrain_datasets"][0]["revision_sha256"]
        smpo_path = buckets_root / "badoot/ztd-datasets-staging" / f"datasets/smpo/mini-smpo/{rev_sha}/smpo.jsonl"
        orig_smpo = smpo_path.read_bytes()
        (buckets_root / "badoot/ztd-datasets" / f"datasets/smpo/mini-smpo/{rev_sha}/smpo.jsonl").unlink()
        smpo_path.write_bytes(b'{"prompt":[],"chosen":"mutated","rejected":"no"}\n')
        with self.assertRaisesRegex(self.mod.DatasetReleaseError, "revision_sha256"):
            self.mod.verify_staging(
                client=client,
                catalog_path=cat_path,
                work_dir=tmp / "w-src-fail",
                reconcile=True,
            )
        smpo_path.write_bytes(orig_smpo)

        # 4. Staging diverging from immutable public object MUST fail even with reconcile=True
        run_staging = buckets_root / "badoot/ztd-datasets-staging" / "eval-runs/runs/run-001/assignments.jsonl"
        orig_run = run_staging.read_bytes()
        run_staging.write_bytes(b'{"assignment_id":"a1","passed":false}\n')
        with self.assertRaisesRegex(self.mod.DatasetReleaseError, "immutable public"):
            self.mod.verify_staging(
                client=client,
                catalog_path=cat_path,
                work_dir=tmp / "w-pub-conflict",
                reconcile=True,
            )

        # 5. Secret leak in a drifted staging run file MUST fail reconcile=True
        (buckets_root / "badoot/ztd-datasets" / "eval-runs/runs/run-001/assignments.jsonl").unlink()
        run_staging.write_bytes(f'{{"note":"hf_{"Q" * 28}"}}\n'.encode("utf-8"))
        with self.assertRaisesRegex(self.mod.DatasetReleaseError, "leak scan"):
            self.mod.verify_staging(
                client=client,
                catalog_path=cat_path,
                work_dir=tmp / "w-leak-fail",
                reconcile=True,
            )
        run_staging.write_bytes(orig_run)

    def test_publish_release_multi_batch_and_xet_hash_rehearsal_guard(self) -> None:
        tmp = self._make_tempdir()
        repo, buckets_root = self._create_mini_repo(tmp, with_staged=True)
        fake_ztd = self._write_fake_ztd(tmp / "fake-ztd")
        cat_path = repo / "eval" / "datasets-release.json"
        cfg = self.mod.load_catalog(cat_path)
        client = self.mod.LocalBucketClient(buckets_root)

        stage_v1 = tmp / "stage-v1"
        t1 = self.mod.build_tier1(
            repo_root=repo, config=cfg, version="1.17.0", out_dir=stage_v1, ztd_bin=fake_ztd, work_dir=tmp / "w1"
        )
        self.mod.assemble_bom(
            repo_root=repo, config=cfg, version="1.17.0", revision="a" * 40, stage_dir=stage_v1, tier1_artifacts=t1
        )

        # Force tiny batches (max_files=1) to exercise multi-batch existing-check, streaming, and readback
        with mock.patch.object(self.mod, "BATCH_MAX_FILES", 1):
            pub1 = self.mod.publish_release(
                client=client,
                config=cfg,
                stage_dir=stage_v1,
                version="1.17.0",
                revision="a" * 40,
                work_dir=tmp / "w-mb1",
                require_signatures=False,
            )
            self.assertGreater(pub1["uploaded"], 3)
            pub2 = self.mod.publish_release(
                client=client,
                config=cfg,
                stage_dir=stage_v1,
                version="1.17.0",
                revision="a" * 40,
                work_dir=tmp / "w-mb2",
                require_signatures=False,
            )
            self.assertEqual(pub2["uploaded"], 0)
            self.assertGreater(pub2["verified_existing"], 3)

        # Rehearsal catches same-size xet_hash divergence between public and staging without downloading
        class XetDivergenceClient(RecordingLocalBucketClient):
            def list_tree(self, bucket_id: str, prefix: str | None = None):
                entries = super().list_tree(bucket_id, prefix=prefix)
                tag = "pub-xet" if bucket_id == cfg.public_bucket else "stg-xet"
                return [
                    self.mod_entry(path=e.path, size_bytes=e.size_bytes, xet_hash=f"{tag}-{e.path}")
                    for e in entries
                ]

        xet_client = XetDivergenceClient(client)
        xet_client.mod_entry = self.mod.BucketEntry  # type: ignore[attr-defined]
        with self.assertRaisesRegex(self.mod.DatasetReleaseError, "xet_hash does not match"):
            self.mod.publish_release(
                client=xet_client,
                config=cfg,
                stage_dir=stage_v1,
                version="1.17.0",
                revision="a" * 40,
                work_dir=tmp / "w-xet",
                rehearsal_namespace="_rehearsal/42-1",
                require_signatures=False,
            )

    def test_stage_local_skips_retired_schema_runs_and_uses_permanent_skip_cache(self) -> None:
        tmp = self._make_tempdir()
        repo, _ = self._create_mini_repo(tmp, with_staged=False)
        cat_path = repo / "eval" / "datasets-release.json"
        fake_ztd = tmp / "ztd-fake"
        fake_ztd.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
        fake_ztd.chmod(0o755)

        calls: list[list[str]] = []

        def fake_run_cmd(argv, *, check=True, cwd=None):
            calls.append(list(argv))
            if "list" in argv:
                payload = {
                    "runs": [
                        {"run_id": "legacy-v10-run", "expected_assignments": 2, "terminal": 2, "queued": 0, "running": 0},
                        {"run_id": "legacy-mismatch-run", "expected_assignments": 2, "terminal": 2, "queued": 0, "running": 0},
                    ]
                }
                return subprocess.CompletedProcess(argv, 0, stdout=json.dumps(payload), stderr="")
            if "export" in argv and "legacy-v10-run" in argv:
                return subprocess.CompletedProcess(
                    argv,
                    1,
                    stdout="",
                    stderr='Error: evaluation: runs export: schema version "agent-trace.v10": compliance: evidence sealed under a retired schema version: compliance: malformed evidence artifact\n',
                )
            if "export" in argv and "legacy-mismatch-run" in argv:
                return subprocess.CompletedProcess(
                    argv,
                    1,
                    stdout="",
                    stderr="Error: evaluation: runs export: compliance: evidence schema or version mismatch\n",
                )
            raise AssertionError(f"unexpected argv: {argv}")

        with mock.patch.object(self.mod, "_run_cmd", side_effect=fake_run_cmd):
            res1 = self.mod.stage_local(
                repo_root=repo,
                catalog_path=cat_path,
                ztd_bin=fake_ztd,
                version="1.19.2",
                work_dir=tmp / "w-ret-1",
                client=None,
                write_parquet=False,
            )
            self.assertEqual(res1["staged_eval_runs"], 0)
            self.assertEqual(res1["skipped_eval_runs"], 2)

            # Second run should short-circuit permanently skipped runs without invoking `eval runs export` again
            calls.clear()
            res2 = self.mod.stage_local(
                repo_root=repo,
                catalog_path=cat_path,
                ztd_bin=fake_ztd,
                version="1.19.2",
                work_dir=tmp / "w-ret-2",
                client=None,
                write_parquet=False,
            )
            self.assertEqual(res2["skipped_eval_runs"], 2)
            export_calls = [c for c in calls if "export" in c]
            self.assertEqual(export_calls, [])

    def test_eval_project_root_isolates_prod_runs_and_proofs_from_dev_repo_root(self) -> None:
        tmp = self._make_tempdir()
        repo, _ = self._create_mini_repo(tmp, with_staged=False)
        cat_path = repo / "eval" / "datasets-release.json"

        # Place a dev proof inside repo/.ztd/public-proofs (must be ignored when eval_project_root is set)
        dev_proof_dir = repo / ".ztd" / "public-proofs"
        dev_proof_dir.mkdir(parents=True, exist_ok=True)
        dev_payload = b'{"env":"dev"}\n'
        (dev_proof_dir / self.mod.sha256_bytes(dev_payload)).write_bytes(dev_payload)

        # Create a separate prod eval root with its own proof and verified run
        prod_root = tmp / "ztd-prod"
        prod_proof_dir = prod_root / ".ztd" / "public-proofs"
        prod_proof_dir.mkdir(parents=True, exist_ok=True)
        prod_payload = b'{"env":"prod"}\n'
        prod_sha = self.mod.sha256_bytes(prod_payload)
        (prod_proof_dir / prod_sha).write_bytes(prod_payload)

        fake_ztd = tmp / "ztd-fake"
        fake_ztd.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
        fake_ztd.chmod(0o755)

        seen_project_roots: list[str] = []

        def fake_run_cmd(argv, *, check=True, cwd=None):
            if "--project-root" in argv:
                seen_project_roots.append(argv[argv.index("--project-root") + 1])
            if "list" in argv:
                return subprocess.CompletedProcess(argv, 0, stdout=json.dumps({"runs": []}), stderr="")
            raise AssertionError(f"unexpected argv: {argv}")

        with mock.patch.object(self.mod, "_run_cmd", side_effect=fake_run_cmd):
            fresh = self.mod.check_freshness(
                repo_root=repo,
                catalog_path=cat_path,
                eval_project_root=prod_root,
                ztd_bin=fake_ztd,
            )
            self.assertEqual(fresh["local_proofs"], 1)
            self.assertEqual(fresh["unstaged_proofs"], 1)
            self.assertEqual(seen_project_roots, [str(prod_root.resolve())])

            staged = self.mod.stage_local(
                repo_root=repo,
                catalog_path=cat_path,
                ztd_bin=fake_ztd,
                version="1.19.2",
                work_dir=tmp / "w-prod",
                client=None,
                eval_project_root=prod_root,
                write_parquet=False,
            )
            self.assertEqual(staged["staged_proofs"], 1)
            updated = json.loads(cat_path.read_text(encoding="utf-8"))
            self.assertEqual([p["sha256"] for p in updated["staged_proofs"]], [prod_sha])
            self.assertTrue((prod_root / ".ztd" / "tmp" / "datasets-stage-skipped.json").is_file())
            self.assertFalse((repo / ".ztd" / "tmp" / "datasets-stage-skipped.json").exists())

    def test_stage_local_quarantines_tainted_eval_run_without_uploading_or_aborting_clean_runs(self) -> None:
        tmp = self._make_tempdir()
        repo, buckets_root = self._create_mini_repo(tmp, with_staged=False)
        cat_path = repo / "eval" / "datasets-release.json"
        prod_root = tmp / "ztd-prod"
        prod_root.mkdir(parents=True, exist_ok=True)
        fake_ztd = tmp / "ztd-fake"
        fake_ztd.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
        fake_ztd.chmod(0o755)
        client = self.mod.LocalBucketClient(buckets_root)

        calls: list[list[str]] = []

        def fake_run_cmd(argv, *, check=True, cwd=None):
            calls.append(list(argv))
            if "list" in argv:
                payload = {
                    "runs": [
                        {"run_id": "prod-tainted-run", "expected_assignments": 1, "terminal": 1, "queued": 0, "running": 0},
                        {"run_id": "prod-clean-run", "expected_assignments": 1, "terminal": 1, "queued": 0, "running": 0},
                    ]
                }
                return subprocess.CompletedProcess(argv, 0, stdout=json.dumps(payload), stderr="")
            if "export" in argv:
                run_id = argv[4]
                out_rel = argv[argv.index("--output-dir") + 1]
                out_abs = prod_root / ".ztd" / out_rel
                out_abs.mkdir(parents=True, exist_ok=True)
                (out_abs / "run_summary.json").write_text(
                    json.dumps({"run_id": run_id, "campaign_id": "camp-1", "catalog_id": "default-suite", "release": "v1.19.2"}) + "\n",
                    encoding="utf-8",
                )
                (out_abs / "model_summaries.jsonl").write_text(
                    json.dumps({"variant_id": "ztd-dash-e4b-v1-Q4_K_M"}) + "\n",
                    encoding="utf-8",
                )
                if run_id == "prod-tainted-run":
                    # Include internal .ztd/vault/ path in assignments.jsonl
                    (out_abs / "assignments.jsonl").write_text(
                        json.dumps({"projection": {"scenario_id": "sec-1"}, "output": "/workspace/.ztd/vault/vault.header"}) + "\n",
                        encoding="utf-8",
                    )
                else:
                    (out_abs / "assignments.jsonl").write_text(
                        json.dumps({"projection": {"scenario_id": "ok-1"}, "output": "clean"}) + "\n",
                        encoding="utf-8",
                    )
                return subprocess.CompletedProcess(argv, 0, stdout="{}", stderr="")
            raise AssertionError(f"unexpected argv: {argv}")

        with mock.patch.object(self.mod, "_run_cmd", side_effect=fake_run_cmd):
            res1 = self.mod.stage_local(
                repo_root=repo,
                catalog_path=cat_path,
                ztd_bin=fake_ztd,
                version="1.19.2",
                work_dir=tmp / "w-q1",
                client=client,
                eval_project_root=prod_root,
                write_parquet=False,
            )
            self.assertEqual(res1["staged_eval_runs"], 1)
            self.assertEqual(res1["skipped_eval_runs"], 1)
            updated = json.loads(cat_path.read_text(encoding="utf-8"))
            self.assertEqual([r["run_id"] for r in updated["staged_eval_runs"]], ["prod-clean-run"])
            # Zero bytes of the tainted run were uploaded to staging
            staged_paths = {e.path for e in client.list_tree("badoot/ztd-datasets-staging")}
            self.assertFalse(any("prod-tainted-run" in p for p in staged_paths), msg=staged_paths)
            self.assertTrue(any("prod-clean-run" in p for p in staged_paths), msg=staged_paths)

            # Repeat run sees tainted run cached as permanently skipped and triggers zero re-exports
            calls.clear()
            fresh = self.mod.check_freshness(
                repo_root=repo,
                catalog_path=cat_path,
                eval_project_root=prod_root,
                ztd_bin=fake_ztd,
            )
            self.assertEqual(fresh["unstaged_verified_runs"], 0)
            self.assertEqual(fresh["excluded_local_runs"], 1)

    def test_stage_local_recovers_idempotently_from_unpinned_staging_timestamp_drift(self) -> None:
        tmp = self._make_tempdir()
        repo, buckets_root = self._create_mini_repo(tmp, with_staged=False)
        cat_path = repo / "eval" / "datasets-release.json"
        prod_root = tmp / "ztd-prod"
        prod_root.mkdir(parents=True, exist_ok=True)
        fake_ztd = tmp / "ztd-fake"
        fake_ztd.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
        fake_ztd.chmod(0o755)
        client = self.mod.LocalBucketClient(buckets_root)

        # 1. Seed an unpinned, unpublished staging file from a simulated interrupted run (T1)
        old_bytes = b'{"exported_at":"2026-12-31T12:00:00Z","run_id":"prod-retry-run"}\n'
        new_bytes = b'{"exported_at":"2026-12-31T12:35:00Z","run_id":"prod-retry-run"}\n'
        self.assertEqual(len(old_bytes), len(new_bytes))
        seed_path = tmp / "old_eval_summary.json"
        seed_path.write_bytes(old_bytes)
        client.upload_files(
            "badoot/ztd-datasets-staging",
            [(seed_path, "eval-runs/runs/prod-retry-run/evaluation_summary.json")],
        )

        # 2. Seed an already-published immutable public file + matching staging copy for a second run
        pub_bytes = b'{"exported_at":"2026-12-30T00:00:00Z","run_id":"prod-pub-run"}\n'
        fresh_pub_bytes = b'{"exported_at":"2026-12-31T12:35:00Z","run_id":"prod-pub-run"}\n'
        pub_seed = tmp / "pub_eval_summary.json"
        pub_seed.write_bytes(pub_bytes)
        client.upload_files(
            "badoot/ztd-datasets",
            [(pub_seed, "eval-runs/runs/prod-pub-run/evaluation_summary.json")],
        )
        client.upload_files(
            "badoot/ztd-datasets-staging",
            [(pub_seed, "eval-runs/runs/prod-pub-run/evaluation_summary.json")],
        )

        def fake_run_cmd(argv, *, check=True, cwd=None):
            if "list" in argv:
                payload = {
                    "runs": [
                        {"run_id": "prod-retry-run", "expected_assignments": 1, "terminal": 1, "queued": 0, "running": 0},
                        {"run_id": "prod-pub-run", "expected_assignments": 1, "terminal": 1, "queued": 0, "running": 0},
                    ]
                }
                return subprocess.CompletedProcess(argv, 0, stdout=json.dumps(payload), stderr="")
            if "export" in argv:
                run_id = argv[4]
                out_rel = argv[argv.index("--output-dir") + 1]
                out_abs = prod_root / ".ztd" / out_rel
                out_abs.mkdir(parents=True, exist_ok=True)
                (out_abs / "run_summary.json").write_text(
                    json.dumps({"run_id": run_id, "campaign_id": "camp-1", "catalog_id": "default-suite", "release": "v1.19.2"}) + "\n",
                    encoding="utf-8",
                )
                (out_abs / "evaluation_summary.json").write_bytes(
                    new_bytes if run_id == "prod-retry-run" else fresh_pub_bytes
                )
                (out_abs / "model_summaries.jsonl").write_text(
                    json.dumps({"variant_id": "ztd-dash-e4b-v1-Q4_K_M"}) + "\n",
                    encoding="utf-8",
                )
                return subprocess.CompletedProcess(argv, 0, stdout="{}", stderr="")
            raise AssertionError(f"unexpected argv: {argv}")

        with mock.patch.object(self.mod, "_run_cmd", side_effect=fake_run_cmd):
            res = self.mod.stage_local(
                repo_root=repo,
                catalog_path=cat_path,
                ztd_bin=fake_ztd,
                version="1.19.2",
                work_dir=tmp / "w-idem",
                client=client,
                eval_project_root=prod_root,
                write_parquet=False,
            )
            self.assertEqual(res["staged_eval_runs"], 2)

        updated = json.loads(cat_path.read_text(encoding="utf-8"))
        by_run = {r["run_id"]: {f["path"]: f for f in r["files"]} for r in updated["staged_eval_runs"]}
        # Unpinned non-public staging object was cleanly replaced with the fresh export
        self.assertEqual(
            by_run["prod-retry-run"]["evaluation_summary.json"]["sha256"],
            self.mod.sha256_bytes(new_bytes),
        )
        self.assertEqual(
            client.download_bytes("badoot/ztd-datasets-staging", "eval-runs/runs/prod-retry-run/evaluation_summary.json"),
            new_bytes,
        )
        # Published public object was NEVER overwritten; catalog adopted immutable public SHA-256
        self.assertEqual(
            by_run["prod-pub-run"]["evaluation_summary.json"]["sha256"],
            self.mod.sha256_bytes(pub_bytes),
        )
        self.assertEqual(
            client.download_bytes("badoot/ztd-datasets-staging", "eval-runs/runs/prod-pub-run/evaluation_summary.json"),
            pub_bytes,
        )


if __name__ == "__main__":
    unittest.main()
