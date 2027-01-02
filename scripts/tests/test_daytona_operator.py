# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0

"""Unit tests for scripts/daytona_operator.py (stdlib-only, no network)."""

from __future__ import annotations

import io
import os
import sys
import tempfile
import types
import unittest
from pathlib import Path
from unittest import mock

REPO_ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(REPO_ROOT / "scripts"))
import daytona_operator as mod


def _repo_scratch_dir() -> tempfile.TemporaryDirectory[str]:
    scratch = REPO_ROOT / ".ztd" / "tmp"
    scratch.mkdir(parents=True, exist_ok=True)
    return tempfile.TemporaryDirectory(dir=scratch)


class DaytonaOperatorUnitTests(unittest.TestCase):
    def test_parse_api_key_text_handles_env_file_and_raw_file(self) -> None:
        env_text = "# comment\nOTHER_KEY=abc\nDAYTONA_API_KEY=\"dtn_secret_123\"\n"
        self.assertEqual(mod.parse_api_key_text(env_text), "dtn_secret_123")
        self.assertEqual(mod.parse_api_key_text("export DAYTONA_API_KEY='dtn_exp_789'\n"), "dtn_exp_789")
        self.assertEqual(mod.parse_api_key_text("dtn_raw_456\n"), "dtn_raw_456")
        self.assertEqual(mod.parse_api_key_text("# empty\nOTHER=1\n"), "")

    def test_load_api_key_fails_closed_when_missing(self) -> None:
        with mock.patch.dict(os.environ, {}, clear=True):
            with self.assertRaises(mod.OperatorLauncherError):
                mod.load_api_key(None)

    def test_validate_endpoint_rejects_urls_and_shell_chars(self) -> None:
        self.assertEqual(mod.validate_endpoint("gateway.example.com"), "gateway.example.com")
        self.assertEqual(mod.validate_endpoint("gateway.example.com:1"), "gateway.example.com:1")
        self.assertEqual(mod.validate_endpoint("gateway.example.com:8443"), "gateway.example.com:8443")
        self.assertEqual(mod.validate_endpoint("gateway.example.com:65535"), "gateway.example.com:65535")
        for bad in (
            "",
            "https://gateway.example.com",
            "host;rm -rf /",
            "user@host",
            "gateway.example.com:0",
            "gateway.example.com:65536",
            "gateway.example.com:99999",
        ):
            with self.assertRaises(mod.OperatorUsageError, msg=f"expected rejection for {bad!r}"):
                mod.validate_endpoint(bad)

    def test_build_up_config_defaults_for_data_and_inference(self) -> None:
        with _repo_scratch_dir() as tmp:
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
        expected_trap = (
            "trap 'rm -f /root/.ztd-op/seal_ed25519 /root/.ztd-op/seal_ed25519.pub "
            "/root/.ztd-op/link.key /root/.ztd-op/provider.key' EXIT"
        )
        self.assertIn("set -eu", script)
        self.assertIn(expected_trap, script)
        self.assertLess(script.index("set -eu"), script.index(expected_trap))
        self.assertLess(script.index(expected_trap), script.index("ssh-keygen"))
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
        with _repo_scratch_dir() as tmp:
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
            "https://user:pass@example.com/model.gguf",
            "https://user@example.com/model.gguf",
            "https://@example.com/model.gguf",
            "https://:443/model.gguf",
            "https://example.com:99999/model.gguf",
        ):
            with self.assertRaises(mod.OperatorUsageError, msg=f"expected rejection for {bad!r}"):
                mod.validate_gguf_url(bad)

        with self.assertRaises(mod.OperatorUsageError) as ctx:
            mod.validate_gguf_url("https://secret_user:secret_pass@example.com/model.gguf")
        self.assertNotIn("secret_user", str(ctx.exception))
        self.assertNotIn("secret_pass", str(ctx.exception))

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

    def test_ztd_engine_backend_config_script_and_prereqs(self) -> None:
        with _repo_scratch_dir() as tmp:
            root = Path(tmp)
            prod_dir = root / "prod"
            prod_dir.mkdir()
            ztd_bin = root / "ztd"
            ztd_bin.write_bytes(b"bin")
            gguf = root / "SmolLM2-135M-Instruct-Q4_K_M.gguf"
            gguf.write_bytes(b"GGUF")

            parser = mod.build_parser()
            cpu_args = parser.parse_args(
                [
                    "up",
                    "--role",
                    "inference",
                    "--backend",
                    "ztd-engine",
                    "--gpu",
                    "0",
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
            cpu_cfg = mod.build_up_config(cpu_args)
            self.assertEqual(cpu_cfg.backend, "ztd-engine")
            self.assertEqual(cpu_cfg.image, mod.DEFAULT_ZTD_ENGINE_CPU_IMAGE)
            self.assertEqual(cpu_cfg.llamacpp_gpu_layers, "0")
            self.assertEqual(cpu_cfg.gguf_files, (gguf.resolve(),))

            gpu_args = parser.parse_args(
                [
                    "up",
                    "--role",
                    "inference",
                    "--backend",
                    "ztd-engine",
                    "--gpu",
                    "1",
                    "--endpoint",
                    "gateway.example.com",
                    "--prod-dir",
                    str(prod_dir),
                    "--ztd-bin",
                    str(ztd_bin),
                ]
            )
            gpu_cfg = mod.build_up_config(gpu_args)
            self.assertEqual(gpu_cfg.image, mod.DEFAULT_LLAMACPP_CUDA_IMAGE)
            self.assertEqual(gpu_cfg.llamacpp_gpu_layers, "all")

            bad_parallel = parser.parse_args(
                [
                    "up",
                    "--role",
                    "inference",
                    "--backend",
                    "ztd-engine",
                    "--gpu",
                    "0",
                    "--llamacpp-parallel",
                    "2",
                    "--endpoint",
                    "gateway.example.com",
                    "--prod-dir",
                    str(prod_dir),
                    "--ztd-bin",
                    str(ztd_bin),
                ]
            )
            with self.assertRaises(mod.OperatorUsageError):
                mod.build_up_config(bad_parallel)

            bad_pull = parser.parse_args(
                [
                    "up",
                    "--role",
                    "inference",
                    "--backend",
                    "ztd-engine",
                    "--gpu",
                    "0",
                    "--pull-model",
                    "gemma4:e2b",
                    "--endpoint",
                    "gateway.example.com",
                    "--prod-dir",
                    str(prod_dir),
                    "--ztd-bin",
                    str(ztd_bin),
                ]
            )
            with self.assertRaises(mod.OperatorUsageError):
                mod.build_up_config(bad_pull)

            bad_server_bin = parser.parse_args(
                [
                    "up",
                    "--role",
                    "inference",
                    "--backend",
                    "ztd-engine",
                    "--gpu",
                    "0",
                    "--llamacpp-server-bin",
                    "/usr/local/bin/llama-server",
                    "--endpoint",
                    "gateway.example.com",
                    "--prod-dir",
                    str(prod_dir),
                    "--ztd-bin",
                    str(ztd_bin),
                ]
            )
            with self.assertRaises(mod.OperatorUsageError):
                mod.build_up_config(bad_server_bin)

            bad_port = parser.parse_args(
                [
                    "up",
                    "--role",
                    "inference",
                    "--backend",
                    "ztd-engine",
                    "--gpu",
                    "0",
                    "--llamacpp-port",
                    "19999",
                    "--endpoint",
                    "gateway.example.com",
                    "--prod-dir",
                    str(prod_dir),
                    "--ztd-bin",
                    str(ztd_bin),
                ]
            )
            with self.assertRaises(mod.OperatorUsageError):
                mod.build_up_config(bad_port)

        script = mod.build_remote_operator_script(
            "gateway.example.com",
            "inference,provenance",
            role="inference",
            backend="ztd-engine",
            llamacpp_ctx_size=8192,
            llamacpp_gpu_layers="0",
            llamacpp_models_max=1,
        )
        self.assertIn("--inference-engine", script)
        self.assertIn("--inference-llamacpp-model-root /workspace/models", script)
        self.assertIn("--inference-llamacpp-ctx-size 8192", script)
        self.assertIn("--inference-llamacpp-gpu-layers 0", script)
        self.assertIn("--inference-llamacpp-device none", script)
        self.assertIn("--model-storage-format llamacpp", script)
        self.assertNotIn("--inference-llamacpp-managed", script)

        exec_calls: list[str] = []

        def fake_exec(cmd: str, timeout: int = 30) -> types.SimpleNamespace:
            exec_calls.append(cmd)
            return types.SimpleNamespace(exit_code=0, result="ok")

        fake_sandbox = types.SimpleNamespace(process=types.SimpleNamespace(exec=fake_exec))
        self.assertIsNone(mod.ensure_sandbox_prereqs(fake_sandbox, "inference", "ztd-engine"))
        self.assertEqual(len(exec_calls), 1)

    def test_stage_llamacpp_models_enforces_https_only_curl(self) -> None:
        exec_calls: list[str] = []

        def fake_exec(cmd: str, timeout: int = 30) -> types.SimpleNamespace:
            exec_calls.append(cmd)
            return types.SimpleNamespace(exit_code=0, result="")

        fake_sandbox = types.SimpleNamespace(
            id="sbx-dl",
            fs=types.SimpleNamespace(create_folder=mock.Mock(), upload_file=mock.Mock()),
            process=types.SimpleNamespace(exec=fake_exec),
        )
        mod.stage_llamacpp_models(fake_sandbox, (), ("https://huggingface.co/badoot/m.gguf",))
        self.assertEqual(len(exec_calls), 1)
        self.assertIn("--proto '=https'", exec_calls[0])
        self.assertIn("--proto-redir '=https'", exec_calls[0])
        self.assertIn("--connect-timeout 30", exec_calls[0])

    def test_build_up_config_hosted_provider_vm_and_key_loading(self) -> None:
        with _repo_scratch_dir() as tmp:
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
            self.assertIsNone(cfg.provider_key_file)
            self.assertEqual(cfg.fallback_provider_key_file, env_file.resolve())
            self.assertEqual(cfg.capabilities, "inference")
            self.assertEqual(cfg.gpu, 0)
            self.assertEqual(cfg.image, mod.DEFAULT_DATA_IMAGE)
            self.assertEqual(cfg.name_prefix, "ztd-hosted-meta")

            self.assertEqual(mod.load_provider_api_key("meta", env_file), ("MUSE_API_KEY", "meta_secret_1"))
            self.assertEqual(
                mod.load_provider_api_key("meta", None, fallback_env_file=env_file),
                ("MUSE_API_KEY", "meta_secret_1"),
            )
            self.assertEqual(
                mod.load_provider_api_key("nebius", None, fallback_env_file=env_file),
                ("NEBIUS_API_KEY", "neb_secret_2"),
            )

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
            with self.assertRaises(mod.OperatorUsageError):
                mod.build_up_config(missing_provider)

    def test_load_provider_api_key_never_leaks_raw_daytona_api_key_or_shadows_env(self) -> None:
        with _repo_scratch_dir() as tmp:
            root = Path(tmp)
            raw_daytona_key = root / "daytona.key"
            raw_daytona_key.write_text("dtn_raw_secret_must_not_leak\n", encoding="utf-8")

            daytona_only_env = root / "daytona.env"
            daytona_only_env.write_text("DAYTONA_API_KEY=dtn_env_only\n", encoding="utf-8")

            raw_provider_key = root / "meta.key"
            raw_provider_key.write_text("meta_raw_provider_secret\n", encoding="utf-8")

            wrong_provider_env = root / "other.env"
            wrong_provider_env.write_text("OTHER_KEY=not_meta\n", encoding="utf-8")

            self.assertEqual(
                mod.parse_env_key_text("dtn_raw_secret\n", ("MUSE_API_KEY",), allow_raw_fallback=False),
                "",
            )
            self.assertEqual(
                mod.parse_env_key_text("meta_raw_secret\n", ("MUSE_API_KEY",), allow_raw_fallback=True),
                "meta_raw_secret",
            )

            # Raw single-line --api-key-file must NEVER be used as a hosted provider key.
            with mock.patch.dict(os.environ, {}, clear=True):
                with self.assertRaises(mod.OperatorUsageError):
                    mod.load_provider_api_key("meta", None, fallback_env_file=raw_daytona_key)

            # Raw single-line --api-key-file falls back to os.environ when provider key is present there.
            with mock.patch.dict(os.environ, {"MUSE_API_KEY": "env_meta_secret"}, clear=True):
                self.assertEqual(
                    mod.load_provider_api_key("meta", None, fallback_env_file=raw_daytona_key),
                    ("MUSE_API_KEY", "env_meta_secret"),
                )
                # KEY=VALUE --api-key-file containing only DAYTONA_API_KEY does not shadow os.environ.
                self.assertEqual(
                    mod.load_provider_api_key("meta", None, fallback_env_file=daytona_only_env),
                    ("MUSE_API_KEY", "env_meta_secret"),
                )
                # Explicit --provider-key-file still fails closed if it does not contain the provider key.
                with self.assertRaises(mod.OperatorUsageError):
                    mod.load_provider_api_key("meta", wrong_provider_env)

            # Explicit raw single-line --provider-key-file is allowed.
            with mock.patch.dict(os.environ, {}, clear=True):
                self.assertEqual(
                    mod.load_provider_api_key("meta", raw_provider_key),
                    ("MUSE_API_KEY", "meta_raw_provider_secret"),
                )

    def test_pull_models_and_decision_models_reject_leading_dash_flags(self) -> None:
        with _repo_scratch_dir() as tmp:
            root = Path(tmp)
            prod_dir = root / "prod"
            prod_dir.mkdir()
            ztd_bin = root / "ztd"
            ztd_bin.write_bytes(b"bin")
            parser = mod.build_parser()

            for bad_model in ("--insecure", "-v", "gemma4;rm -rf /", ""):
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
                        f"--pull-model={bad_model}",
                    ]
                )
                with self.assertRaises(mod.OperatorUsageError, msg=f"expected rejection for pull-model {bad_model!r}"):
                    mod.build_up_config(args)

                dm_args = parser.parse_args(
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
                        f"--decision-model={bad_model}",
                    ]
                )
                with self.assertRaises(mod.OperatorUsageError, msg=f"expected rejection for decision-model {bad_model!r}"):
                    mod.build_up_config(dm_args)

            ok_args = parser.parse_args(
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
                    "hf.co/org/model-v1:Q4_K_M",
                ]
            )
            ok_cfg = mod.build_up_config(ok_args)
            self.assertEqual(ok_cfg.pull_models, ("hf.co/org/model-v1:Q4_K_M",))

    def test_ensure_sandbox_prereqs_fails_closed_when_ollama_missing(self) -> None:
        exec_calls: list[str] = []

        def fake_exec(cmd: str, timeout: int = 30) -> types.SimpleNamespace:
            exec_calls.append(cmd)
            if cmd == "command -v ollama":
                return types.SimpleNamespace(exit_code=1, result="")
            return types.SimpleNamespace(exit_code=0, result="ok")

        fake_sandbox = types.SimpleNamespace(
            process=types.SimpleNamespace(exec=fake_exec),
        )
        with self.assertRaises(mod.OperatorUsageError) as ctx:
            mod.ensure_sandbox_prereqs(fake_sandbox, "inference", "ollama")
        self.assertIn(mod.DEFAULT_INFERENCE_IMAGE, str(ctx.exception))
        self.assertEqual(len(exec_calls), 2)
        for cmd in exec_calls:
            self.assertNotIn("install.sh", cmd)
            self.assertNotIn("ollama.com", cmd)

    def test_provision_one_operator_cleans_up_sandbox_on_keyboard_interrupt_and_checks_provider(self) -> None:
        fake_daytona = types.ModuleType("daytona")
        fake_v0 = types.ModuleType("daytona.v0")
        fake_v0.CreateSandboxFromImageParams = lambda **kwargs: types.SimpleNamespace(**kwargs)  # type: ignore[attr-defined]
        fake_v0.GpuType = lambda val: val  # type: ignore[attr-defined]
        fake_v0.Resources = lambda **kwargs: types.SimpleNamespace(**kwargs)  # type: ignore[attr-defined]
        fake_v0.SessionExecuteRequest = lambda **kwargs: types.SimpleNamespace(**kwargs)  # type: ignore[attr-defined]

        with _repo_scratch_dir() as tmp:
            root = Path(tmp)
            prod_dir = root / "prod"
            prod_dir.mkdir()
            ztd_bin = root / "ztd"
            ztd_bin.write_bytes(b"bin")

            cfg = mod.UpConfig(
                role="inference",
                backend="ollama",
                hosted_provider=None,
                provider_key_file=None,
                fallback_provider_key_file=None,
                endpoint="gateway.example.com",
                prod_dir=prod_dir,
                ztd_bin=ztd_bin,
                count=1,
                capabilities="inference",
                name_prefix="ztd-inference",
                image=mod.DEFAULT_INFERENCE_IMAGE,
                cpu=4,
                memory_gib=16,
                disk_gib=10,
                gpu=1,
                gpu_type="RTX-4090",
                auto_stop_minutes=30,
                auto_delete_minutes=0,
                pull_models=("gemma4:e2b",),
                gguf_files=(),
                gguf_urls=(),
                llamacpp_server_bin=None,
                llamacpp_port=mod.DEFAULT_LLAMACPP_PORT,
                llamacpp_ctx_size=mod.DEFAULT_LLAMACPP_CTX_SIZE,
                llamacpp_gpu_layers="all",
                llamacpp_parallel=mod.DEFAULT_LLAMACPP_PARALLEL,
                llamacpp_models_max=mod.DEFAULT_LLAMACPP_MODELS_MAX,
                inference_keep_alive=mod.DEFAULT_INFERENCE_KEEP_ALIVE,
                decision_only=False,
                decision_models=(),
                allow_hosted_decision=False,
                auto_approve=False,
                wait_timeout_seconds=180,
                json_output=False,
            )

            fake_sandbox = types.SimpleNamespace(id="sbx-ctrlc")
            delete_mock = mock.Mock()
            create_mock = mock.Mock(return_value=fake_sandbox)
            fake_client = types.SimpleNamespace(
                v0=types.SimpleNamespace(create=create_mock, delete=delete_mock),
            )

            err_buf = io.StringIO()
            with (
                mock.patch.dict(sys.modules, {"daytona": fake_daytona, "daytona.v0": fake_v0}),
                mock.patch.object(mod, "ensure_sandbox_prereqs", side_effect=KeyboardInterrupt),
                mock.patch("sys.stderr", err_buf),
            ):
                with self.assertRaises(KeyboardInterrupt):
                    mod.provision_one_operator(fake_client, cfg, 0)
            delete_mock.assert_called_once_with(fake_sandbox, timeout=60)
            self.assertIn("interrupted", err_buf.getvalue())

            # Hosted role with missing hosted_provider raises OperatorUsageError (not AssertionError).
            bad_hosted_cfg = mod.UpConfig(**{**cfg.__dict__, "role": "hosted", "hosted_provider": None})
            create_mock.reset_mock()
            with mock.patch.dict(sys.modules, {"daytona": fake_daytona, "daytona.v0": fake_v0}):
                with self.assertRaises(mod.OperatorUsageError):
                    mod.provision_one_operator(fake_client, bad_hosted_cfg, 0)
            create_mock.assert_not_called()

    def test_main_exit_codes_for_usage_runtime_and_interrupt(self) -> None:
        with _repo_scratch_dir() as tmp:
            root = Path(tmp)
            prod_dir = root / "prod"
            prod_dir.mkdir()
            ztd_bin = root / "ztd"
            ztd_bin.write_bytes(b"bin")

            err = io.StringIO()
            with mock.patch("sys.stderr", err):
                rc_down = mod.main(["down"])
            self.assertEqual(rc_down, 2)

            err = io.StringIO()
            with mock.patch("sys.stderr", err):
                rc_bad_port = mod.main(
                    [
                        "up",
                        "--role",
                        "data",
                        "--endpoint",
                        "gateway.example.com:99999",
                        "--prod-dir",
                        str(prod_dir),
                        "--ztd-bin",
                        str(ztd_bin),
                    ]
                )
            self.assertEqual(rc_bad_port, 2)

            err = io.StringIO()
            with mock.patch.dict(os.environ, {}, clear=True), mock.patch("sys.stderr", err):
                rc_missing_key = mod.main(["list"])
            self.assertEqual(rc_missing_key, 2)

            err = io.StringIO()
            with (
                mock.patch.object(mod, "cmd_list", side_effect=mod.OperatorLauncherError("runtime failure")),
                mock.patch("sys.stderr", err),
            ):
                rc_runtime = mod.main(["list"])
            self.assertEqual(rc_runtime, 1)

            err = io.StringIO()
            with (
                mock.patch.object(mod, "cmd_list", side_effect=KeyboardInterrupt),
                mock.patch("sys.stderr", err),
            ):
                rc_interrupt = mod.main(["list"])
            self.assertEqual(rc_interrupt, 130)

    def test_build_keepalive_config_validation(self) -> None:
        with _repo_scratch_dir() as tmp:
            root = Path(tmp)
            prod_dir = root / "prod"
            prod_dir.mkdir()
            ztd_bin = root / "ztd"
            ztd_bin.write_bytes(b"bin")
            parser = mod.build_parser()

            # Requires --all or sandbox_ids
            with self.assertRaises(mod.OperatorUsageError):
                mod.build_keepalive_config(parser.parse_args(["keepalive"]))

            # --while-runs-active requires --endpoint
            with self.assertRaises(mod.OperatorUsageError):
                mod.build_keepalive_config(parser.parse_args(["keepalive", "--all", "--while-runs-active"]))

            # --endpoint requires --prod-dir
            with self.assertRaises(mod.OperatorUsageError):
                mod.build_keepalive_config(parser.parse_args(["keepalive", "--all", "--endpoint", "gateway.example.com"]))

            # Out-of-range interval rejected
            with self.assertRaises(mod.OperatorUsageError):
                mod.build_keepalive_config(parser.parse_args(["keepalive", "--all", "--interval", "5"]))

            cfg = mod.build_keepalive_config(
                parser.parse_args(
                    [
                        "keepalive",
                        "--all",
                        "--interval",
                        "120",
                        "--while-pid",
                        str(os.getpid()),
                        "--endpoint",
                        "gateway.example.com",
                        "--prod-dir",
                        str(prod_dir),
                        "--ztd-bin",
                        str(ztd_bin),
                        "--while-runs-active",
                        "--max-duration",
                        "3600",
                        "--once",
                        "--json",
                    ]
                )
            )
            self.assertTrue(cfg.all_managed)
            self.assertEqual(cfg.interval_seconds, 120)
            self.assertEqual(cfg.while_pid, os.getpid())
            self.assertEqual(cfg.endpoint, "gateway.example.com")
            self.assertTrue(cfg.while_runs_active)
            self.assertEqual(cfg.max_duration_seconds, 3600)
            self.assertTrue(cfg.once)
            self.assertTrue(cfg.json_output)

    def test_refresh_sandboxes_once_filters_stopped_inactive_and_idle_runs(self) -> None:
        with _repo_scratch_dir() as tmp:
            root = Path(tmp)
            prod_dir = root / "prod"
            prod_dir.mkdir()
            ztd_bin = root / "ztd"
            ztd_bin.write_bytes(b"bin")

            def make_sandbox(sid: str, state: str, managed: bool = True) -> types.SimpleNamespace:
                labels = {mod.MANAGED_LABEL_KEY: mod.MANAGED_LABEL_VALUE} if managed else {}
                return types.SimpleNamespace(
                    id=sid,
                    name=f"name-{sid}",
                    state=types.SimpleNamespace(value=state),
                    labels=labels,
                    refresh_activity=mock.Mock(),
                )

            sbx_active = make_sandbox("sbx-active-1", "started")
            sbx_stale = make_sandbox("sbx-stale-2", "started")
            sbx_stopped = make_sandbox("sbx-stopped-3", "stopped")
            sbx_unmanaged = make_sandbox("sbx-other-4", "started", managed=False)

            fake_client = types.SimpleNamespace(
                v0=types.SimpleNamespace(list=mock.Mock(return_value=[sbx_active, sbx_stale, sbx_stopped, sbx_unmanaged]))
            )

            cfg = mod.KeepaliveConfig(
                sandbox_ids=(),
                all_managed=True,
                interval_seconds=300,
                while_pid=None,
                endpoint="gateway.example.com",
                prod_dir=prod_dir,
                ztd_bin=ztd_bin,
                while_runs_active=True,
                max_duration_seconds=0,
                once=True,
                json_output=False,
            )

            # Case 1: active run exists -> refreshes ONLY sbx_active (not stale, stopped, or unmanaged)
            def fake_ztd_active(_bin: Path, _dir: Path, _ep: str, subargs: list[str], **_kw: object) -> str:
                if subargs[:2] == ["eval", "runs"]:
                    return '{"runs": [{"run_id": "r1", "status": "running"}]}'
                return '{"operators": [{"hostname": "sbx-active-1", "status": "active"}, {"hostname": "sbx-stale-2", "status": "stale"}]}'

            with mock.patch.object(mod, "run_ztd_cli", side_effect=fake_ztd_active):
                res = mod.refresh_sandboxes_once(fake_client, cfg)
            self.assertEqual(res.refreshed, ("sbx-active-1",))
            self.assertEqual(res.skipped_stopped, ("sbx-stopped-3",))
            self.assertEqual(res.skipped_inactive_operator, ("sbx-stale-2",))
            self.assertFalse(res.skipped_no_active_runs)
            self.assertEqual(res.errors, ())
            sbx_active.refresh_activity.assert_called_once_with(request_timeout=30.0)
            sbx_stale.refresh_activity.assert_not_called()
            sbx_stopped.refresh_activity.assert_not_called()
            sbx_unmanaged.refresh_activity.assert_not_called()

            # Case 2: no active eval runs -> skips all refreshes so Daytona auto-stop reclaims sandboxes
            sbx_active.refresh_activity.reset_mock()

            def fake_ztd_idle(_bin: Path, _dir: Path, _ep: str, subargs: list[str], **_kw: object) -> str:
                if subargs[:2] == ["eval", "runs"]:
                    return '{"runs": [{"run_id": "r1", "status": "verified"}, {"run_id": "r2", "status": "interrupted"}]}'
                raise AssertionError("operator list should not be queried when no active runs exist")

            with mock.patch.object(mod, "run_ztd_cli", side_effect=fake_ztd_idle):
                res_idle = mod.refresh_sandboxes_once(fake_client, cfg)
            self.assertTrue(res_idle.skipped_no_active_runs)
            self.assertEqual(res_idle.refreshed, ())
            sbx_active.refresh_activity.assert_not_called()

    def test_is_pid_alive_and_has_active_eval_runs(self) -> None:
        self.assertTrue(mod.is_pid_alive(os.getpid()))
        self.assertFalse(mod.is_pid_alive(0))
        with mock.patch("os.kill", side_effect=ProcessLookupError):
            self.assertFalse(mod.is_pid_alive(999999))
        with mock.patch("os.kill", side_effect=PermissionError):
            self.assertTrue(mod.is_pid_alive(1))

        self.assertTrue(mod.has_active_eval_runs({"runs": [{"status": "running"}]}))
        self.assertTrue(mod.has_active_eval_runs([{"status": "queued"}]))
        self.assertFalse(mod.has_active_eval_runs({"runs": [{"status": "verified"}, {"status": "verify_failed"}]}))
        self.assertFalse(mod.has_active_eval_runs({"runs": "invalid"}))

    def test_hosted_provider_xai_resolves_grok_and_xai_keys_and_exports_grok_api_key(self) -> None:
        with _repo_scratch_dir() as tmp:
            root = Path(tmp)
            prod_dir = root / "prod"
            prod_dir.mkdir()
            ztd_bin = root / "ztd"
            ztd_bin.write_bytes(b"bin")

            grok_env = root / "grok.env"
            grok_env.write_text("DAYTONA_API_KEY=dtn_1\nGROK_API_KEY=grok_secret_1\n", encoding="utf-8")
            xai_env = root / "xai.env"
            xai_env.write_text("DAYTONA_API_KEY=dtn_1\nXAI_API_KEY=xai_secret_2\n", encoding="utf-8")

            parser = mod.build_parser()
            args = parser.parse_args(
                [
                    "--api-key-file",
                    str(xai_env),
                    "up",
                    "--role",
                    "hosted",
                    "--provider",
                    "xai",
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
            self.assertEqual(cfg.hosted_provider, "xai")
            self.assertEqual(cfg.name_prefix, "ztd-hosted-xai")

            # Resolves GROK_API_KEY from file and env, exporting GROK_API_KEY.
            self.assertEqual(
                mod.load_provider_api_key("xai", None, fallback_env_file=grok_env),
                ("GROK_API_KEY", "grok_secret_1"),
            )
            # Resolves XAI_API_KEY alias from file and env, exporting GROK_API_KEY.
            self.assertEqual(
                mod.load_provider_api_key("xai", None, fallback_env_file=xai_env),
                ("GROK_API_KEY", "xai_secret_2"),
            )
            with mock.patch.dict(os.environ, {"GROK_API_KEY": "env_grok_secret"}, clear=True):
                self.assertEqual(mod.load_provider_api_key("xai", None), ("GROK_API_KEY", "env_grok_secret"))
            with mock.patch.dict(os.environ, {"XAI_API_KEY": "env_xai_secret"}, clear=True):
                self.assertEqual(mod.load_provider_api_key("xai", None), ("GROK_API_KEY", "env_xai_secret"))
            with mock.patch.dict(
                os.environ, {"GROK_API_KEY": "preferred_grok", "XAI_API_KEY": "fallback_xai"}, clear=True
            ):
                self.assertEqual(mod.load_provider_api_key("xai", None), ("GROK_API_KEY", "preferred_grok"))

            script = mod.build_remote_operator_script(
                "gateway.example.com",
                "inference",
                role="hosted",
                provider_env_var="GROK_API_KEY",
            )
            self.assertIn('GROK_API_KEY="$(cat /root/.ztd-op/provider.key)"', script)
            self.assertIn("export GROK_API_KEY", script)
            self.assertIn("rm -f /root/.ztd-op/provider.key", script)
            self.assertNotIn("xai_secret_2", script)
            self.assertNotIn("grok_secret_1", script)


if __name__ == "__main__":
    unittest.main()
