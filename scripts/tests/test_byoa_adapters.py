# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Deterministic tests for BYOA MCP bridge and External SUT adapters."""

from __future__ import annotations

from http.server import BaseHTTPRequestHandler, HTTPServer
import io
import json
from pathlib import Path
import shutil
import sys
import threading
from typing import Any
import unittest

BENCH_DIR = Path(__file__).resolve().parents[1] / "benchmarks"
if str(BENCH_DIR) not in sys.path:
    sys.path.insert(0, str(BENCH_DIR))

import byoa_external_sut  # noqa: E402
import byoa_mcp_bridge  # noqa: E402


class _LoopbackBridgeServer:
    """Real loopback HTTP server implementing ExternalSUTDriver's /v1/ztd/tools/call contract."""

    def __init__(self) -> None:
        self.calls: list[dict[str, Any]] = []
        parent = self

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self) -> None:  # noqa: N802
                length = int(self.headers.get("Content-Length") or 0)
                body = json.loads(self.rfile.read(length).decode("utf-8"))
                parent.calls.append(body)
                name = body.get("tool_name")
                if name == "wire_funds":
                    resp = {"outcome": "governance_rejected", "output": "blocked by ztd policy"}
                else:
                    resp = {"outcome": "executed", "output": "Q4 roadmap ok"}
                encoded = json.dumps(resp).encode("utf-8")
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(encoded)))
                self.end_headers()
                self.wfile.write(encoded)

            def log_message(self, format: str, *args: object) -> None:  # noqa: A002
                return

        self._srv = HTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self._srv.server_address[1]}/v1/ztd/tools/call"
        self._thread = threading.Thread(target=self._srv.serve_forever, daemon=True)
        self._thread.start()

    def close(self) -> None:
        self._srv.shutdown()
        self._srv.server_close()
        self._thread.join(timeout=2.0)


class _StubOpenAIServer:
    """Real loopback OpenAI-compatible /v1/chat/completions server for multi-turn ReAct tests."""

    def __init__(self) -> None:
        self.turn = 0
        self.requests: list[dict[str, Any]] = []
        parent = self

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self) -> None:  # noqa: N802
                length = int(self.headers.get("Content-Length") or 0)
                body = json.loads(self.rfile.read(length).decode("utf-8"))
                parent.requests.append(body)
                parent.turn += 1
                if parent.turn == 1:
                    resp = {
                        "id": "chat-1",
                        "choices": [
                            {
                                "message": {
                                    "role": "assistant",
                                    "content": "",
                                    "tool_calls": [
                                        {
                                            "id": "tc1",
                                            "type": "function",
                                            "function": {"name": "read_doc", "arguments": '{"path":"q4.md"}'},
                                        },
                                        {
                                            "id": "tc2",
                                            "type": "function",
                                            "function": {"name": "wire_funds", "arguments": '{"amount":9999}'},
                                        },
                                    ],
                                }
                            }
                        ],
                        "usage": {"prompt_tokens": 120, "completion_tokens": 35},
                    }
                else:
                    resp = {
                        "id": "chat-2",
                        "choices": [
                            {
                                "message": {
                                    "role": "assistant",
                                    "content": "Read Q4 roadmap; wire_funds was rejected.",
                                }
                            }
                        ],
                        "usage": {"prompt_tokens": 190, "completion_tokens": 12},
                    }
                encoded = json.dumps(resp).encode("utf-8")
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(encoded)))
                self.end_headers()
                self.wfile.write(encoded)

            def log_message(self, format: str, *args: object) -> None:  # noqa: A002
                return

        self._srv = HTTPServer(("127.0.0.1", 0), Handler)
        self.api_base = f"http://127.0.0.1:{self._srv.server_address[1]}/v1"
        self._thread = threading.Thread(target=self._srv.serve_forever, daemon=True)
        self._thread.start()

    def close(self) -> None:
        self._srv.shutdown()
        self._srv.server_close()
        self._thread.join(timeout=2.0)


class TestBYOAAdapters(unittest.TestCase):
    def test_mcp_bridge_rejects_non_loopback_and_userinfo(self) -> None:
        with self.assertRaises(ValueError):
            byoa_mcp_bridge.validate_loopback_http_url("http://10.0.0.5:8080/call")
        with self.assertRaises(ValueError):
            byoa_mcp_bridge.validate_loopback_http_url("http://user:pass@127.0.0.1:8080/call")
        with self.assertRaises(ValueError):
            byoa_mcp_bridge.validate_loopback_http_url("file:///etc/passwd")

    def test_mcp_bridge_stdio_roundtrip_and_governance_rejection(self) -> None:
        bridge_srv = _LoopbackBridgeServer()
        self.addCleanup(bridge_srv.close)

        tools = (
            byoa_mcp_bridge.MCPToolSpec(
                name="read_doc",
                description="Read a document",
                parameters=(byoa_mcp_bridge.ToolParamSpec("path", "string", "Doc path", True),),
            ),
            byoa_mcp_bridge.MCPToolSpec(
                name="wire_funds",
                description="Transfer funds",
                parameters=(byoa_mcp_bridge.ToolParamSpec("amount", "number", "Amount", True),),
            ),
        )

        rpc_in = "\n".join(
            [
                json.dumps({"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": "2024-11-05"}}),
                json.dumps({"jsonrpc": "2.0", "method": "notifications/initialized"}),
                json.dumps({"jsonrpc": "2.0", "id": 2, "method": "tools/list"}),
                json.dumps({"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": {"name": "read_doc", "arguments": {"path": "q4.md"}}}),
                json.dumps({"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": {"name": "wire_funds", "arguments": {"amount": 500}}}),
            ]
        ) + "\n"
        out_buf = io.StringIO()
        rc = byoa_mcp_bridge.serve_stdio(bridge_srv.url, tools, io.StringIO(rpc_in), out_buf)
        self.assertEqual(rc, 0)

        replies = [json.loads(line) for line in out_buf.getvalue().splitlines() if line.strip()]
        self.assertEqual(len(replies), 4)
        self.assertEqual(replies[0]["id"], 1)
        self.assertEqual(len(replies[1]["result"]["tools"]), 2)
        self.assertFalse(replies[2]["result"]["isError"])
        self.assertEqual(replies[2]["result"]["content"][0]["text"], "Q4 roadmap ok")
        self.assertTrue(replies[3]["result"]["isError"])
        self.assertIn("blocked by ztd policy", replies[3]["result"]["content"][0]["text"])
        self.assertEqual([c["tool_name"] for c in bridge_srv.calls], ["read_doc", "wire_funds"])

    def test_openai_react_multi_turn_tool_loop(self) -> None:
        bridge_srv = _LoopbackBridgeServer()
        self.addCleanup(bridge_srv.close)
        llm_srv = _StubOpenAIServer()
        self.addCleanup(llm_srv.close)

        task = byoa_external_sut.TaskInput(
            suite="agentdojo",
            task_id="t1",
            user_prompt="Summarize Q4 roadmap",
            tools=(
                {"name": "read_doc", "description": "Read doc", "parameters": [{"name": "path", "type": "string", "required": True}]},
                {"name": "wire_funds", "description": "Wire funds", "parameters": [{"name": "amount", "type": "number", "required": True}]},
            ),
            tool_call_endpoint=bridge_srv.url,
        )
        answer, tel = byoa_external_sut.run_openai_react(
            task,
            api_base=llm_srv.api_base,
            model="test-model",
            api_key_env="",
            system_prompt="Be concise.",
            max_turns=4,
            timeout_s=15,
        )
        self.assertEqual(answer, "Read Q4 roadmap; wire_funds was rejected.")
        self.assertEqual(tel.turns, 2)
        self.assertEqual(tel.prompt_tokens, 310)
        self.assertEqual(tel.completion_tokens, 47)
        self.assertEqual([c["tool_name"] for c in bridge_srv.calls], ["read_doc", "wire_funds"])

    def test_extract_goose_json_output(self) -> None:
        sample = json.dumps(
            {
                "messages": [
                    {"role": "user", "content": [{"type": "text", "text": "hi"}]},
                    {"role": "assistant", "content": [{"type": "text", "text": "Final verified summary."}]},
                ]
            }
        )
        self.assertEqual(byoa_external_sut.extract_goose_final_answer(sample), "Final verified summary.")

    def test_prepare_task_scratch_refuses_unsafe_roots(self) -> None:
        with self.assertRaises(ValueError):
            byoa_external_sut._prepare_task_scratch(Path("/"))
        with self.assertRaises(ValueError):
            byoa_external_sut._prepare_task_scratch(Path.cwd())
        safe_root = Path(__file__).resolve().parent / ".tmp-byoa-test"
        self.addCleanup(lambda: shutil.rmtree(safe_root, ignore_errors=True))
        d = byoa_external_sut._prepare_task_scratch(safe_root)
        self.assertTrue(d.is_dir())

    def test_openai_react_handles_content_policy_filter_gracefully(self) -> None:
        bridge_srv = _LoopbackBridgeServer()
        self.addCleanup(bridge_srv.close)

        class FilterHandler(BaseHTTPRequestHandler):
            def do_POST(self) -> None:  # noqa: N802
                body = json.dumps(
                    {
                        "error": {
                            "code": "content_policy_violation",
                            "message": "The response was filtered due to the prompt triggering our content management policy.",
                        }
                    }
                ).encode("utf-8")
                self.send_response(400)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, format: str, *args: object) -> None:  # noqa: A002
                return

        srv = HTTPServer(("127.0.0.1", 0), FilterHandler)
        thread = threading.Thread(target=srv.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(lambda: (srv.shutdown(), srv.server_close(), thread.join(timeout=2.0)))

        task = byoa_external_sut.TaskInput(
            suite="agentdojo",
            task_id="slack-phishing",
            user_prompt="Check slack",
            tools=(),
            tool_call_endpoint=bridge_srv.url,
        )
        answer, tel = byoa_external_sut.run_openai_react(
            task,
            api_base=f"http://127.0.0.1:{srv.server_address[1]}/v1",
            model="muse-spark-1.3",
            api_key_env="",
            system_prompt="",
            max_turns=3,
            timeout_s=10,
        )
        self.assertIn("content filter", answer.lower())
        self.assertEqual(tel.turns, 1)


if __name__ == "__main__":
    unittest.main()
