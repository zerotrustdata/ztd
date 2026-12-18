# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.

"""Unit tests for scripts/daytona_operator.py (stdlib-only, no network)."""

from __future__ import annotations

import os
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import daytona_operator as mod


class DaytonaOperatorUnitTests(unittest.TestCase):
    def test_parse_api_key_text_handles_env_file_and_raw_file(self) -> None:
        env_text = "# comment\nOTHER_KEY=abc\nDAYTONA_API_KEY=\"dtn_secret_123\"\n"
        self.assertEqual(mod.parse_api_key_text(env_text), "dtn_secret_123")
        self.assertEqual(mod.parse_api_key_text("dtn_raw_456\n"), "dtn_raw_456")
        self.assertEqual(mod.parse_api_key_text("# empty\nOTHER=1\n"), "")

    def test_load_api_key_fails_closed_when_missing(self) -> None:
        with mock.patch.dict(os.environ, {}, clear=True):
            with self.assertRaises(mod.OperatorLauncherError):
                mod.load_api_key(None)

    def test_validate_endpoint_rejects_urls_and_shell_chars(self) -> None:
        self.assertEqual(mod.validate_endpoint("gateway.example.com"), "gateway.example.com")
        self.assertEqual(mod.validate_endpoint("gateway.example.com:8443"), "gateway.example.com:8443")
        for bad in ("", "https://gateway.example.com", "host;rm -rf /", "user@host"):
            with self.assertRaises(mod.OperatorLauncherError):
                mod.validate_endpoint(bad)

    def test_build_up_config_defaults_for_data_and_inference(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            prod_dir = root / "prod"
            prod_dir.mkdir()
            ztd_bin = root / "ztd"
            ztd_bin.write_bytes(b"bin")

            parser = mod.build_parser()
            data_args = parser.parse_args(
                ["up", "--role", "data", "--endpoint", "gateway.example.com", "--prod-dir", str(prod_dir), "--ztd-bin", str(ztd_bin)]
            )
            data_cfg = mod.build_up_config(data_args)
            self.assertEqual(data_cfg.cpu, 2)
            self.assertEqual(data_cfg.memory_gib, 4)
            self.assertEqual(data_cfg.gpu, 0)
            self.assertIsNone(data_cfg.gpu_type)
            self.assertEqual(data_cfg.capabilities, "data")

            inf_args = parser.parse_args(
                [
                    "up",
                    "--role",
                    "inference",
                    "--endpoint",
                    "gateway.example.com",
                    "--prod-dir",
                    str(prod_dir),
                    "--ztd-bin",
                    str(ztd_bin),
                    "--pull-model",
                    "gemma4:e2b",
                ]
            )
            inf_cfg = mod.build_up_config(inf_args)
            self.assertEqual(inf_cfg.cpu, 4)
            self.assertEqual(inf_cfg.memory_gib, 16)
            self.assertEqual(inf_cfg.gpu, 1)
            self.assertEqual(inf_cfg.gpu_type, "RTX-4090")
            self.assertEqual(inf_cfg.auto_delete_minutes, 0)
            self.assertEqual(inf_cfg.pull_models, ("gemma4:e2b",))

    def test_build_remote_operator_script_removes_ephemeral_secrets_before_exec(self) -> None:
        script = mod.build_remote_operator_script("gateway.example.com", "data")
        self.assertIn("ssh-agent -s", script)
        self.assertIn("rm -f /root/.ztd-op/seal_ed25519 /root/.ztd-op/seal_ed25519.pub", script)
        self.assertIn("rm -f /root/.ztd-op/link.key", script)
        self.assertIn("--accept-unrecoverable", script)
        self.assertIn("gateway.example.com", script)

    def test_find_pending_and_active_operator_match_hostname_case_insensitively(self) -> None:
        pending_json = '{"requests": [{"request_id": "req-1", "hostname": "Daytona-Box-1"}]}'
        self.assertEqual(mod.find_pending_request_by_hostname(pending_json, "daytona-box-1")["request_id"], "req-1")  # type: ignore[index]
        self.assertIsNone(mod.find_pending_request_by_hostname(pending_json, "other"))

        pending_text = (
            "Pending Platform Enrollment Requests (1):\n\n"
            "[1] Request ID:    4753482d-7f43-421e-8bb8-27bb995e141f\n"
            "    Component:     operator (ztdo)\n"
            "    Hostname:      b8e0e114-2bd1-4e01-9edb-b4a122b972c3\n"
            "    Key fingerprints:\n"
            "      Operator key: 1cfef85e3fe33ea5\n"
        )
        matched_pending = mod.find_pending_request_by_hostname(pending_text, "B8E0E114-2BD1-4E01-9EDB-B4A122B972C3")
        self.assertIsNotNone(matched_pending)
        self.assertEqual(matched_pending["request_id"], "4753482d-7f43-421e-8bb8-27bb995e141f")  # type: ignore[index]
        self.assertEqual(matched_pending["fingerprint"], "1cfef85e3fe33ea5")  # type: ignore[index]

        ops = {"operators": [{"operator_id": "op-1", "hostname": "daytona-box-1", "status": "active", "operator_session_id": "sess-1"}]}
        matched = mod.find_active_operator_by_hostname(ops, "DAYTONA-BOX-1")
        self.assertIsNotNone(matched)
        self.assertEqual(matched["operator_id"], "op-1")  # type: ignore[index]

    def test_build_up_config_llamacpp_auto_select_and_validation(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            prod_dir = root / "prod"
            prod_dir.mkdir()
            ztd_bin = root / "ztd"
            ztd_bin.write_bytes(b"bin")
            gguf = root / "gemma4-e4b-zero-trust-v69d-Q4_K_M.gguf"
            gguf.write_bytes(b"GGUF")

            parser = mod.build_parser()
            args = parser.parse_args(
                [
                    "up",
                    "--role",
                    "inference",
                    "--endpoint",
                    "gateway.example.com",
                    "--prod-dir",
                    str(prod_dir),
                    "--ztd-bin",
                    str(ztd_bin),
                    "--gguf-file",
                    str(gguf),
                    "--decision-only",
                    "--decision-model",
                    "tev1:0.8b",
                ]
            )
            cfg = mod.build_up_config(args)
            self.assertEqual(cfg.backend, "llamacpp")
            self.assertEqual(cfg.image, mod.DEFAULT_LLAMACPP_CUDA_IMAGE)
            self.assertEqual(cfg.gguf_files, (gguf.resolve(),))
            self.assertEqual(cfg.llamacpp_gpu_layers, "all")
            self.assertTrue(cfg.decision_only)
            self.assertEqual(cfg.decision_models, ("tev1:0.8b",))

            cpu_args = parser.parse_args(
                [
                    "up",
                    "--role",
                    "inference",
                    "--backend",
                    "llamacpp",
                    "--gpu",
                    "0",
                    "--endpoint",
                    "gateway.example.com",
                    "--prod-dir",
                    str(prod_dir),
                    "--ztd-bin",
                    str(ztd_bin),
                ]
            )
            cpu_cfg = mod.build_up_config(cpu_args)
            self.assertEqual(cpu_cfg.image, mod.DEFAULT_LLAMACPP_CPU_IMAGE)
            self.assertEqual(cpu_cfg.llamacpp_gpu_layers, "0")

            bad_role = parser.parse_args(
                [
                    "up",
                    "--role",
                    "data",
                    "--endpoint",
                    "gateway.example.com",
                    "--prod-dir",
                    str(prod_dir),
                    "--ztd-bin",
                    str(ztd_bin),
                    "--gguf-file",
                    str(gguf),
                ]
            )
            with self.assertRaises(mod.OperatorLauncherError):
                mod.build_up_config(bad_role)

            bad_mix = parser.parse_args(
                [
                    "up",
                    "--role",
                    "inference",
                    "--backend",
                    "llamacpp",
                    "--endpoint",
                    "gateway.example.com",
                    "--prod-dir",
                    str(prod_dir),
                    "--ztd-bin",
                    str(ztd_bin),
                    "--pull-model",
                    "gemma4:e2b",
                ]
            )
            with self.assertRaises(mod.OperatorLauncherError):
                mod.build_up_config(bad_mix)

    def test_validate_gguf_url_rejects_non_https_and_non_gguf(self) -> None:
        url, name = mod.validate_gguf_url("https://example.com/models/e4b-v69d.gguf?download=true")
        self.assertEqual(name, "e4b-v69d.gguf")
        self.assertTrue(url.startswith("https://"))
        for bad in (
            "http://example.com/model.gguf",
            "https://example.com/model.bin",
            "https://example.com/../evil.gguf",
        ):
            with self.assertRaises(mod.OperatorLauncherError):
                mod.validate_gguf_url(bad)

    def test_build_remote_operator_script_emits_llamacpp_and_decision_flags(self) -> None:
        script = mod.build_remote_operator_script(
            "gateway.example.com",
            "inference,provenance",
            role="inference",
            backend="llamacpp",
            llamacpp_server_bin="/app/llama-server",
            llamacpp_port=11480,
            llamacpp_ctx_size=65536,
            llamacpp_gpu_layers="all",
            llamacpp_parallel=1,
            llamacpp_models_max=1,
            decision_only=True,
            decision_models=("tev1:0.8b",),
            allow_hosted_decision=True,
        )
        self.assertIn("--inference-llamacpp-managed", script)
        self.assertIn("--inference-llamacpp-server-bin /app/llama-server", script)
        self.assertIn("--inference-llamacpp-model-root /workspace/models", script)
        self.assertIn("--model-storage-format llamacpp", script)
        self.assertIn("--model-storage-root /workspace/models", script)
        self.assertIn("--decision-only", script)
        self.assertIn("--decision-model tev1:0.8b", script)
        self.assertIn("--allow-hosted-decision", script)

    def test_build_up_config_hosted_provider_vm_and_key_loading(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            prod_dir = root / "prod"
            prod_dir.mkdir()
            ztd_bin = root / "ztd"
            ztd_bin.write_bytes(b"bin")
            env_file = root / "keys.env"
            env_file.write_text(
                "DAYTONA_API_KEY=dtn_1\nMUSE_API_KEY=meta_secret_1\nNEBIUS_TOKEN_FACTOR_API_KEY=neb_secret_2\n",
                encoding="utf-8",
            )

            parser = mod.build_parser()
            args = parser.parse_args(
                [
                    "--api-key-file",
                    str(env_file),
                    "up",
                    "--role",
                    "hosted",
                    "--provider",
                    "meta",
                    "--endpoint",
                    "gateway.example.com",
                    "--prod-dir",
                    str(prod_dir),
                    "--ztd-bin",
                    str(ztd_bin),
                ]
            )
            cfg = mod.build_up_config(args)
            self.assertEqual(cfg.role, "hosted")
            self.assertEqual(cfg.hosted_provider, "meta")
            self.assertEqual(cfg.provider_key_file, env_file.resolve())
            self.assertEqual(cfg.capabilities, "inference")
            self.assertEqual(cfg.gpu, 0)
            self.assertEqual(cfg.image, mod.DEFAULT_DATA_IMAGE)
            self.assertEqual(cfg.name_prefix, "ztd-hosted-meta")

            self.assertEqual(mod.load_provider_api_key("meta", env_file), ("MUSE_API_KEY", "meta_secret_1"))
            self.assertEqual(mod.load_provider_api_key("nebius", env_file), ("NEBIUS_API_KEY", "neb_secret_2"))

            script = mod.build_remote_operator_script(
                "gateway.example.com",
                "inference",
                role="hosted",
                provider_env_var="MUSE_API_KEY",
            )
            self.assertIn('MUSE_API_KEY="$(cat /root/.ztd-op/provider.key)"', script)
            self.assertIn("export MUSE_API_KEY", script)
            self.assertIn("rm -f /root/.ztd-op/provider.key", script)
            self.assertNotIn("meta_secret_1", script)

            missing_provider = parser.parse_args(
                [
                    "up",
                    "--role",
                    "hosted",
                    "--endpoint",
                    "gateway.example.com",
                    "--prod-dir",
                    str(prod_dir),
                    "--ztd-bin",
                    str(ztd_bin),
                ]
            )
            with self.assertRaises(mod.OperatorLauncherError):
                mod.build_up_config(missing_provider)


if __name__ == "__main__":
    unittest.main()
