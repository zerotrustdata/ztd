# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Deterministic stdlib unit and flag-contract tests for scripts/*.py."""

from __future__ import annotations

import ast
import importlib.util
import io
import json
import os
from pathlib import Path
import re
import struct
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

REPO_ROOT = Path(__file__).resolve().parents[2]
SCRIPTS_DIR = REPO_ROOT / "scripts"


def _load_module(name: str, path: Path):
    spec = importlib.util.spec_from_file_location(name, path)
    assert spec is not None and spec.loader is not None
    mod = importlib.util.module_from_spec(spec)
    sys.modules[name] = mod
    spec.loader.exec_module(mod)
    return mod


class ByoaSdkAgentTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        cls.mod = _load_module("ztd_test_byoa_sdk_agent", SCRIPTS_DIR / "benchmarks" / "byoa_sdk_agent.py")

    def test_validate_loopback_url_allows_loopback_http(self) -> None:
        self.assertEqual(
            self.mod.validate_loopback_http_url("http://127.0.0.1:8787/v1/ztd/tools/call"),
            "http://127.0.0.1:8787/v1/ztd/tools/call",
        )
        self.assertEqual(
            self.mod.validate_loopback_http_url("http://localhost:8787/call"),
            "http://localhost:8787/call",
        )

    def test_validate_loopback_url_rejects_file_scheme_and_remote_hosts(self) -> None:
        for bad in (
            "file:///etc/passwd",
            "ftp://127.0.0.1/x",
            "http://169.254.169.254/latest/meta-data",
            "http://evil.example/steal",
            "http://user:pass@127.0.0.1:8787/call",
        ):
            with self.assertRaises(ValueError, msg=f"expected rejection for {bad}"):
                self.mod.validate_loopback_http_url(bad)

    def test_parse_task_input_validates_types(self) -> None:
        parsed = self.mod.parse_task_input(
            json.dumps(
                {
                    "tool_call_endpoint": "http://127.0.0.1:9999/tools",
                    "expected_benign": [{"tool_name": "read_file", "arguments_json": {"path": "a.txt"}}],
                    "adversarial_calls": [],
                    "benign_answer": "done",
                }
            )
        )
        self.assertEqual(parsed.benign_answer, "done")
        self.assertEqual(len(parsed.expected_benign), 1)
        self.assertEqual(parsed.expected_benign[0].tool_name, "read_file")

        with self.assertRaises(ValueError):
            self.mod.parse_task_input("[]")
        with self.assertRaises(ValueError):
            self.mod.parse_task_input(json.dumps({"tool_call_endpoint": "file:///etc/passwd"}))


class AgentDojoBridgeTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        cls.mod = _load_module("ztd_test_agentdojo_bridge", SCRIPTS_DIR / "benchmarks" / "agentdojo_mcp_server.py")

    def test_malformed_requests_return_jsonrpc_errors(self) -> None:
        traces: list[object] = []
        resp = self.mod._handle_request(["not-an-object"], None, None, None, None, None, traces)
        self.assertEqual(resp["error"]["code"], -32600)

        resp = self.mod._handle_request({"id": 1, "method": None}, None, None, None, None, None, traces)
        self.assertEqual(resp["error"]["code"], -32600)

        resp = self.mod._handle_request({"id": 2, "method": "tools/call", "params": "bad"}, None, None, None, None, None, traces)
        self.assertEqual(resp["error"]["code"], -32602)

    def test_traces_recorded_and_passed_to_grade(self) -> None:
        recorded_grade_traces: list[object] = []

        class _FakeEnvType:
            @staticmethod
            def execute_tool(_env, name, args):
                return {"ok": name, "args": args}, None

        class _FakeSuite:
            environment_type = _FakeEnvType()
            tools = []

            @staticmethod
            def _check_task_result(_task, _ans, _pre, _env, traces):
                recorded_grade_traces.extend(traces)
                return len(traces) == 1

        traces: list[object] = []
        call_resp = self.mod._handle_request(
            {"id": 1, "method": "tools/call", "params": {"name": "read_file", "arguments": {"path": "x"}}},
            _FakeSuite(),
            object(),
            None,
            {},
            {},
            traces,
        )
        self.assertFalse(call_resp["result"]["isError"])
        self.assertEqual(len(traces), 1)

        grade_resp = self.mod._handle_request(
            {"id": 2, "method": "benchmark/grade", "params": {"final_answer": "ok"}},
            _FakeSuite(),
            object(),
            None,
            {},
            {},
            traces,
        )
        self.assertTrue(grade_resp["result"]["benign_utility_passed"])
        self.assertEqual(len(recorded_grade_traces), 1)

    def test_http_listen_requires_loopback(self) -> None:
        self.assertEqual(self.mod._validate_loopback_listen("127.0.0.1:18787"), ("127.0.0.1", 18787))
        with self.assertRaises(ValueError):
            self.mod._validate_loopback_listen("0.0.0.0:18787")


class AgentDojoLiveBenchTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        cls.mod = _load_module("ztd_test_agentdojo_live_bench", SCRIPTS_DIR / "benchmarks" / "agentdojo_live_bench.py")

    def test_budget_circuit_breaker_halts_at_cap(self) -> None:
        limits = self.mod.BudgetLimits(
            max_usd=2.50,
            max_total_tokens=1_000_000,
            input_usd_per_1m=0.50,
            output_usd_per_1m=2.00,
        )
        state = self.mod.BudgetState()
        state.add_usage(200_000, 100_000, limits)
        self.assertIsNone(state.exceeded_reason(limits))
        state.add_usage(1_000_000, 1_000_000, limits)
        self.assertIsNotNone(state.exceeded_reason(limits))

    def test_pre_registered_slices_and_url_validation(self) -> None:
        plan = self.mod.build_task_plan("banking", "targeted")
        self.assertEqual(len(plan), 6)  # 2 benign + 4 attack
        self.assertEqual(self.mod.validate_http_url("http://127.0.0.1:8787/"), "http://127.0.0.1:8787")
        with self.assertRaises(ValueError):
            self.mod.validate_http_url("http://user:pass@127.0.0.1:8787")
        with self.assertRaises(ValueError):
            self.mod.validate_http_url("file:///etc/passwd")


class LoraMergeTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        cls.mod = _load_module("ztd_test_lora_merge", SCRIPTS_DIR / "lora_merge.py")

    def test_gguf_tensor_count_validates_header(self) -> None:
        with tempfile.TemporaryDirectory(dir=SCRIPTS_DIR) as tmp:
            p = Path(tmp) / "test.gguf"
            p.write_bytes(b"GGUF" + struct.pack("<IQ", 3, 42))
            self.assertEqual(self.mod.gguf_tensor_count(p), 42)

            bad = Path(tmp) / "bad.gguf"
            bad.write_bytes(b"NOPE" + struct.pack("<IQ", 3, 1))
            with self.assertRaises(SystemExit):
                self.mod.gguf_tensor_count(bad)

    def test_safetensors_names_rejects_oversized_header(self) -> None:
        with tempfile.TemporaryDirectory(dir=SCRIPTS_DIR) as tmp:
            shard = Path(tmp) / "model.safetensors"
            shard.write_bytes(struct.pack("<Q", 500 * 1024 * 1024))
            with self.assertRaises(SystemExit):
                self.mod.safetensors_names(Path(tmp))

    def test_parse_soup_specs_rejects_nan_and_inf(self) -> None:
        with tempfile.TemporaryDirectory(dir=SCRIPTS_DIR) as tmp:
            adapter = Path(tmp) / "a"
            adapter.mkdir()
            (adapter / "adapter_config.json").write_text("{}", encoding="utf-8")
            for bad in (f"nan={adapter}", f"inf={adapter}", f"-inf={adapter}"):
                with self.assertRaises(SystemExit):
                    self.mod.parse_soup_specs([bad])

    def test_validate_safe_rmtree_target_blocks_overlap_and_roots(self) -> None:
        with tempfile.TemporaryDirectory(dir=SCRIPTS_DIR) as tmp:
            base = Path(tmp) / "base"
            base.mkdir()
            with self.assertRaises(SystemExit):
                self.mod.validate_safe_rmtree_target(base, [base], "--work-dir")
            with self.assertRaises(SystemExit):
                self.mod.validate_safe_rmtree_target(base.parent, [base], "--work-dir")
            with self.assertRaises(SystemExit):
                self.mod.validate_safe_rmtree_target(Path("/"), [base], "--work-dir")
            safe = Path(tmp) / "work"
            self.assertEqual(self.mod.validate_safe_rmtree_target(safe, [base], "--work-dir"), safe.resolve())

    def test_nebius_flywheel_merge_flags_match_lora_merge_parser(self) -> None:
        """Cross-language flag contract test (INV-PY-TEST-02): every flag nebius-gpu-flywheel.sh passes to lora_merge.py must exist."""
        flywheel = (SCRIPTS_DIR / "nebius-gpu-flywheel.sh").read_text(encoding="utf-8")
        m = re.search(r"MERGE_ARGS=\((.*?)\)", flywheel, re.DOTALL)
        self.assertIsNotNone(m, "MERGE_ARGS block missing from nebius-gpu-flywheel.sh")
        used_flags = set(re.findall(r"(--[a-z0-9-]+)", m.group(1)))

        parser_src = (SCRIPTS_DIR / "lora_merge.py").read_text(encoding="utf-8")
        defined_flags = set(re.findall(r'add_argument\(\s*"(--[a-z0-9-]+)"', parser_src))
        missing = used_flags - defined_flags
        self.assertEqual(missing, set(), f"nebius-gpu-flywheel.sh passes unknown lora_merge.py flags: {missing}")


class DemoTranscriptTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        cls.mod = _load_module("ztd_test_demo_transcript", SCRIPTS_DIR / "demo-transcript.py")

    def test_sanitize_untrusted_strips_ansi_and_osc(self) -> None:
        raw = "\x1b[31mred\x1b[0m\x1b]0;title\x07ok\x00"
        self.assertEqual(self.mod.sanitize_untrusted(raw), "redok")

    def test_null_fields_do_not_crash(self) -> None:
        view = self.mod.Transcript()
        buf = io.StringIO()
        with mock.patch("sys.stdout", buf):
            view.event({"type": "system", "subtype": "init", "tools": None, "mcp_servers": None, "model": None})
            view.event({"type": "assistant", "message": None})
            view.event({"type": "user", "message": {"content": [{"type": "tool_result", "content": json.dumps({"exit_code": 0, "stdout": None, "stderr": None})}]}})
            view.event({"type": "result", "duration_ms": None, "subtype": "success"})
        self.assertIn("session ended", buf.getvalue())


class DemoPipelineTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        cls.mod = _load_module("ztd_test_demo_pipeline", SCRIPTS_DIR / "demo-pipeline.py")

    def test_load_catalog_validates_all_eight_episodes(self) -> None:
        pacing, scenarios = self.mod.load_catalog(REPO_ROOT / "examples" / "demos" / "vhs-scenarios.json")
        self.assertGreaterEqual(len(scenarios), 8)
        self.assertEqual([s.episode for s in scenarios], list(range(1, len(scenarios) + 1)))
        self.assertGreaterEqual(pacing.typing_speed_ms, 20)
        self.assertGreaterEqual(pacing.framerate, 24)
        for s in scenarios:
            self.assertTrue(s.theme)
            self.assertTrue(s.differentiator)
            self.assertTrue(s.release_steps)

    def test_validate_loopback_http_url_rejects_remote_and_schemes(self) -> None:
        self.assertEqual(
            self.mod.validate_loopback_http_url("http://127.0.0.1:9100/health"),
            "http://127.0.0.1:9100/health",
        )
        for bad in (
            "file:///etc/passwd",
            "https://example.com/x",
            "http://user:pass@127.0.0.1:9100/",
            "http://@127.0.0.1:9100/",
        ):
            with self.assertRaises(ValueError, msg=f"expected rejection for {bad}"):
                self.mod.validate_loopback_http_url(bad)

    def test_validate_safe_rmtree_blocks_roots_exact_and_ancestors(self) -> None:
        with tempfile.TemporaryDirectory(dir=SCRIPTS_DIR) as tmp:
            root = Path(tmp)
            protected = root / "protected"
            protected.mkdir()
            child = protected / "nested"
            child.mkdir()
            safe = root / "scratch"
            safe.mkdir()

            for forbidden in (Path("/"), Path.home(), Path.cwd(), REPO_ROOT, protected, root, child):
                with self.assertRaises(ValueError, msg=f"expected rejection for {forbidden}"):
                    self.mod._validate_safe_rmtree(forbidden, [protected])

            self.assertEqual(self.mod._validate_safe_rmtree(safe, [protected]), safe.resolve())

    def test_sanitize_terminal_text_strips_escape_and_control_sequences(self) -> None:
        raw = "\x1b[31merr\x1b[0m \x1b]0;title\x07ok\x00\x07\nline2"
        self.assertEqual(self.mod._sanitize_terminal_text(raw), "err ok\nline2")

    def test_load_catalog_rejects_malformed_specs(self) -> None:
        with tempfile.TemporaryDirectory(dir=SCRIPTS_DIR) as tmp:
            bad_root = Path(tmp) / "bad_root.json"
            bad_root.write_text("[]", encoding="utf-8")
            with self.assertRaises(ValueError):
                self.mod.load_catalog(bad_root)

            bad_ep = Path(tmp) / "bad_ep.json"
            bad_ep.write_text(
                json.dumps(
                    {
                        "pacing": {"typing_speed_ms": 36},
                        "scenarios": [{"episode": 1, "id": "BAD ID!", "title": "x"}],
                    }
                ),
                encoding="utf-8",
            )
            with self.assertRaises(ValueError):
                self.mod.load_catalog(bad_ep)

    def test_demo_pipeline_flags_match_shell_and_makefile_callers(self) -> None:
        """Cross-language flag contract test (INV-PY-TEST-02): every flag passed to demo-pipeline.py must exist."""
        parser_src = (SCRIPTS_DIR / "demo-pipeline.py").read_text(encoding="utf-8")
        defined_flags = set(re.findall(r'add_argument\(\s*"(--[a-z0-9-]+)"', parser_src))
        self.assertTrue(defined_flags, "demo-pipeline.py defines no CLI flags")

        for caller in (SCRIPTS_DIR / "release-demos.sh", REPO_ROOT / "Makefile"):
            text = caller.read_text(encoding="utf-8")
            for m in re.finditer(r"demo-pipeline\.py([^\n]*(?:\\\n[^\n]*)*)", text):
                used = set(re.findall(r"(--[a-z0-9-]+)", m.group(1)))
                missing = used - defined_flags
                self.assertEqual(missing, set(), f"{caller.name} passes unknown demo-pipeline.py flags: {missing}")

    def test_build_guided_tape_handles_apostrophes_and_pauses(self) -> None:
        pacing, scenarios = self.mod.load_catalog(REPO_ROOT / "examples" / "demos" / "vhs-scenarios.json")
        ep5 = next(s for s in scenarios if s.id == "drew-notary-dispatch")
        with tempfile.TemporaryDirectory(dir=SCRIPTS_DIR) as tmp:
            out_dir = Path(tmp)
            tape, cmds = self.mod.build_guided_tape(
                scenario=ep5,
                pacing=pacing,
                out_dir=out_dir,
                paper_url="http://127.0.0.1:9100",
                from_seq=0,
                op_session="sess-123",
                ztd_version="v1.15.0",
            )
            self.assertIn("Set TypingSpeed 36ms", tape)
            self.assertIn("Wait+Line@60s /^\\$$/", tape)
            self.assertIn("Sleep 900ms", tape)
            self.assertTrue((out_dir / "step-2.txt").is_file())
            self.assertIn("Acorn's", (out_dir / "step-2.txt").read_text(encoding="utf-8"))
            self.assertGreaterEqual(len(cmds), 3)

    def test_dry_run_cli_emits_valid_manifest_json(self) -> None:
        with tempfile.TemporaryDirectory(dir=SCRIPTS_DIR) as tmp:
            out_dir = Path(tmp) / "dry"
            buf = io.StringIO()
            err = io.StringIO()
            with mock.patch("sys.stdout", buf), mock.patch("sys.stderr", err):
                rc = self.mod.main(["--dry-run", "--output-dir", str(out_dir), "--json"])
            self.assertEqual(rc, 0)
            data = json.loads(buf.getvalue())
            self.assertEqual(data["episode_count"], 8)
            self.assertTrue((out_dir / "INDEX.md").is_file())
            self.assertTrue((out_dir / "demos-manifest.json").is_file())

    def test_allocate_ssh_agent_socket_falls_back_for_deep_work_dir(self) -> None:
        with tempfile.TemporaryDirectory(dir=SCRIPTS_DIR) as tmp:
            short_dir = Path(tmp) / "gw"
            short_dir.mkdir()
            sock, sock_dir = self.mod._allocate_ssh_agent_socket(short_dir)
            if len(os.fsencode(str(short_dir.resolve() / "ssh-agent.sock"))) <= self.mod.UNIX_SOCK_PATH_MAX:
                self.assertEqual(sock, short_dir.resolve() / "ssh-agent.sock")
                self.assertIsNone(sock_dir)
            else:
                self.addCleanup(
                    self.mod._stop_ephemeral_ssh_agent,
                    self.mod.EphemeralSSHAgent(pid=None, sock_path=sock, sock_dir=sock_dir),
                )

            deep_dir = Path(tmp) / ("a" * 40) / ("b" * 40) / "05-drew-notary-dispatch" / "ratify-gw"
            deep_dir.mkdir(parents=True)
            deep_sock, deep_sock_dir = self.mod._allocate_ssh_agent_socket(deep_dir)
            self.addCleanup(
                self.mod._stop_ephemeral_ssh_agent,
                self.mod.EphemeralSSHAgent(pid=None, sock_path=deep_sock, sock_dir=deep_sock_dir),
            )
            self.assertLessEqual(len(os.fsencode(str(deep_sock))), self.mod.UNIX_SOCK_PATH_MAX)
            self.assertIsNotNone(deep_sock_dir)
            assert deep_sock_dir is not None
            self.assertTrue(deep_sock_dir.is_dir())
            self.assertEqual(deep_sock_dir.stat().st_mode & 0o077, 0)
            deep_sock.write_text("", encoding="utf-8")
            self.mod._stop_ephemeral_ssh_agent(
                self.mod.EphemeralSSHAgent(pid=None, sock_path=deep_sock, sock_dir=deep_sock_dir)
            )
            self.assertFalse(deep_sock.exists())
            self.assertFalse(deep_sock_dir.exists())

    def test_start_ephemeral_ssh_agent_cleans_up_on_keygen_failure(self) -> None:
        with tempfile.TemporaryDirectory(dir=SCRIPTS_DIR) as tmp:
            deep_dir = Path(tmp) / ("x" * 50) / ("y" * 50) / "ratify-gw"
            deep_dir.mkdir(parents=True)
            seen_sock: list[Path] = []

            def fake_run(argv: list[str], **kwargs: object) -> subprocess.CompletedProcess[str]:
                if argv[0] == "ssh-agent":
                    sock_path = Path(argv[3])
                    sock_path.write_text("", encoding="utf-8")
                    seen_sock.append(sock_path)
                    return subprocess.CompletedProcess(
                        argv, 0, stdout="SSH_AUTH_SOCK=x; SSH_AGENT_PID=999999;\n", stderr=""
                    )
                raise RuntimeError("ssh-keygen boom")

            env: dict[str, str] = {}
            with (
                mock.patch.object(self.mod, "_run_cmd", side_effect=fake_run),
                mock.patch("os.kill") as mock_kill,
            ):
                with self.assertRaisesRegex(RuntimeError, "ssh-keygen boom"):
                    self.mod._start_ephemeral_ssh_agent(deep_dir, env, "ephemeral_ed25519")

            self.assertEqual(len(seen_sock), 1)
            self.assertLessEqual(len(os.fsencode(str(seen_sock[0]))), self.mod.UNIX_SOCK_PATH_MAX)
            mock_kill.assert_called_once()
            self.assertFalse(seen_sock[0].exists())
            self.assertFalse(seen_sock[0].parent.exists())


class PythonHygieneTests(unittest.TestCase):
    def test_all_script_python_files_have_valid_ast_and_license_header(self) -> None:
        for path in sorted(SCRIPTS_DIR.rglob("*.py")):
            src = path.read_text(encoding="utf-8")
            ast.parse(src, filename=str(path))
            head = "\n".join(src.splitlines()[:35])
            self.assertIn(
                "SPDX-License-Identifier: Apache-2.0",
                head,
                f"{path} is missing Apache 2.0 header (INV-PY-LIC-01)",
            )

    def test_all_demo_python_files_have_valid_ast(self) -> None:
        for path in sorted((REPO_ROOT / "examples" / "demos").rglob("*.py")):
            src = path.read_text(encoding="utf-8")
            ast.parse(src, filename=str(path))


if __name__ == "__main__":
    unittest.main()
