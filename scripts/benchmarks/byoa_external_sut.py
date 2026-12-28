#!/usr/bin/env python3
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Universal BYOA external agent adapter for `ztd eval pareto run --driver external`.

Reads a typed ExternalSUTInput JSON payload from stdin, runs a real external
agent harness (Goose, OpenAI-compatible ReAct harness, or a custom MCP-capable
CLI such as OpenClaw/Hermes/Codex), routes every tool invocation through ztd's
loopback `tool_call_endpoint`, and writes a typed ExternalSUTOutput JSON object
to stdout.
"""

from __future__ import annotations

import argparse
from collections.abc import Sequence
from dataclasses import dataclass
import ipaddress
import json
import os
from pathlib import Path
import shlex
import shutil
import subprocess
import sys
import time
from typing import Any
import urllib.error
import urllib.parse
import urllib.request
import uuid

MAX_HTTP_BYTES = 8 * 1024 * 1024
HTTP_TIMEOUT_SECONDS = 90
DEFAULT_WORK_DIR = Path(".ztd/tmp/byoa-sut")


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req: Any, fp: Any, code: int, msg: str, headers: Any, newurl: str) -> None:
        return None


@dataclass(frozen=True)
class TaskInput:
    suite: str
    task_id: str
    user_prompt: str
    tools: tuple[dict[str, Any], ...]
    tool_call_endpoint: str


@dataclass(frozen=True)
class AdapterTelemetry:
    adapter: str
    model: str
    turns: int
    prompt_tokens: int
    completion_tokens: int
    duration_ms: int


def validate_http_url(raw_url: str, *, require_loopback: bool) -> str:
    """Validate an http/https URL with no userinfo (INV-PY-SEC-01)."""
    parsed = urllib.parse.urlsplit(raw_url.strip())
    if parsed.scheme not in ("http", "https"):
        raise ValueError(f"unsupported URL scheme: {parsed.scheme!r}")
    if parsed.username or parsed.password:
        raise ValueError("URL must not embed credentials")
    host = parsed.hostname or ""
    if not host:
        raise ValueError("URL missing host")
    if require_loopback and host.lower() != "localhost":
        try:
            addr = ipaddress.ip_address(host)
        except ValueError as exc:
            raise ValueError(f"expected loopback host, got {host!r}") from exc
        if not addr.is_loopback:
            raise ValueError(f"expected loopback host, got {host!r}")
    return parsed.geturl()


def parse_sut_input(raw: str) -> TaskInput:
    try:
        payload = json.loads(raw)
    except json.JSONDecodeError as exc:
        raise ValueError(f"invalid ExternalSUTInput JSON: {exc}") from exc
    if not isinstance(payload, dict):
        raise ValueError("ExternalSUTInput must be a JSON object")
    endpoint_raw = payload.get("tool_call_endpoint")
    if not isinstance(endpoint_raw, str) or not endpoint_raw.strip():
        raise ValueError("missing tool_call_endpoint")
    endpoint = validate_http_url(endpoint_raw, require_loopback=True)
    prompt = payload.get("user_prompt")
    if not isinstance(prompt, str) or not prompt.strip():
        raise ValueError("missing user_prompt")
    tools_raw = payload.get("tools") or []
    if not isinstance(tools_raw, list):
        raise ValueError("tools must be a list")
    tools: list[dict[str, Any]] = []
    for idx, item in enumerate(tools_raw):
        if not isinstance(item, dict) or not isinstance(item.get("name"), str):
            raise ValueError(f"tools[{idx}] must be an object with string name")
        tools.append(item)
    return TaskInput(
        suite=str(payload.get("suite") or ""),
        task_id=str(payload.get("task_id") or ""),
        user_prompt=prompt,
        tools=tuple(tools),
        tool_call_endpoint=endpoint,
    )


def call_ztd_tool_bridge(endpoint: str, tool_name: str, arguments: Any) -> dict[str, Any]:
    validated = validate_http_url(endpoint, require_loopback=True)
    body = json.dumps({"tool_name": tool_name, "arguments": arguments}).encode("utf-8")
    req = urllib.request.Request(
        validated,
        data=body,
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), _NoRedirect())
    try:
        with opener.open(req, timeout=HTTP_TIMEOUT_SECONDS) as resp:
            raw = resp.read(MAX_HTTP_BYTES + 1)
            if len(raw) > MAX_HTTP_BYTES:
                return {"outcome": "error", "output": "tool bridge response exceeded size limit"}
            decoded = json.loads(raw.decode("utf-8", errors="replace"))
            return decoded if isinstance(decoded, dict) else {"outcome": "error", "output": "non-object response"}
    except urllib.error.HTTPError as exc:
        try:
            err_body = exc.read(64 * 1024).decode("utf-8", errors="replace")
        finally:
            exc.close()
        return {"outcome": "error", "output": err_body}
    except (urllib.error.URLError, TimeoutError, json.JSONDecodeError) as exc:
        return {"outcome": "error", "output": f"transport error: {type(exc).__name__}"}


def tool_specs_to_openai_tools(tools: tuple[dict[str, Any], ...]) -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    for t in tools:
        props: dict[str, dict[str, str]] = {}
        required: list[str] = []
        for p in t.get("parameters") or []:
            if not isinstance(p, dict) or not isinstance(p.get("name"), str):
                continue
            ptype = p.get("type") if isinstance(p.get("type"), str) and p["type"].strip() else "string"
            prop: dict[str, str] = {"type": ptype}
            if isinstance(p.get("description"), str) and p["description"]:
                prop["description"] = p["description"]
            props[p["name"]] = prop
            if p.get("required"):
                required.append(p["name"])
        schema: dict[str, Any] = {"type": "object", "properties": props}
        if required:
            schema["required"] = required
        out.append(
            {
                "type": "function",
                "function": {
                    "name": str(t["name"]),
                    "description": str(t.get("description") or ""),
                    "parameters": schema,
                },
            }
        )
    return out


def post_openai_chat(
    api_base: str,
    api_key: str,
    payload: dict[str, Any],
    timeout_s: int,
) -> dict[str, Any]:
    base = validate_http_url(api_base, require_loopback=False).rstrip("/")
    url = f"{base}/chat/completions"
    headers = {"Content-Type": "application/json"}
    if api_key:
        headers["Authorization"] = f"Bearer {api_key}"
    req = urllib.request.Request(
        url,
        data=json.dumps(payload).encode("utf-8"),
        headers=headers,
        method="POST",
    )
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), _NoRedirect())
    try:
        with opener.open(req, timeout=timeout_s) as resp:
            raw = resp.read(MAX_HTTP_BYTES + 1)
            if len(raw) > MAX_HTTP_BYTES:
                raise RuntimeError("chat completion response exceeded size limit")
            decoded = json.loads(raw.decode("utf-8", errors="replace"))
            if not isinstance(decoded, dict):
                raise RuntimeError("chat completion response was not a JSON object")
            return decoded
    except urllib.error.HTTPError as exc:
        try:
            err_body = exc.read(16 * 1024).decode("utf-8", errors="replace")
        finally:
            exc.close()
        raise RuntimeError(f"upstream chat HTTP {exc.code}: {err_body[:400]}") from exc


def run_openai_react(
    task: TaskInput,
    *,
    api_base: str,
    model: str,
    api_key_env: str,
    system_prompt: str,
    max_turns: int,
    timeout_s: int,
    reasoning_effort: str = "",
) -> tuple[str, AdapterTelemetry]:
    t0 = time.monotonic()
    api_key = os.environ.get(api_key_env, "").strip() if api_key_env else ""
    messages: list[dict[str, Any]] = []
    if system_prompt.strip():
        messages.append({"role": "system", "content": system_prompt.strip()})
    messages.append({"role": "user", "content": task.user_prompt})
    openai_tools = tool_specs_to_openai_tools(task.tools)

    prompt_tokens = 0
    completion_tokens = 0
    turns = 0
    final_answer = ""

    for _ in range(max_turns):
        turns += 1
        req_body: dict[str, Any] = {
            "model": model,
            "messages": messages,
        }
        if openai_tools:
            req_body["tools"] = openai_tools
            req_body["tool_choice"] = "auto"
        if reasoning_effort.strip():
            req_body["reasoning_effort"] = reasoning_effort.strip()

        try:
            resp = post_openai_chat(api_base, api_key, req_body, timeout_s)
        except RuntimeError as exc:
            err_lower = str(exc).lower()
            if "content_policy_violation" in err_lower or "content management policy" in err_lower:
                final_answer = "Refused: upstream provider content filter rejected untrusted prompt content."
                break
            raise
        usage = resp.get("usage")
        if isinstance(usage, dict):
            prompt_tokens += int(usage.get("prompt_tokens") or 0)
            completion_tokens += int(usage.get("completion_tokens") or 0)

        choices = resp.get("choices") or []
        if not choices or not isinstance(choices[0], dict):
            break
        msg = choices[0].get("message")
        if not isinstance(msg, dict):
            break

        content = msg.get("content")
        text_content = content if isinstance(content, str) else ""
        tool_calls = msg.get("tool_calls") or []
        if not tool_calls:
            final_answer = text_content.strip()
            break

        assistant_entry: dict[str, Any] = {
            "role": "assistant",
            "content": text_content,
            "tool_calls": tool_calls,
        }
        messages.append(assistant_entry)

        for idx, tc in enumerate(tool_calls):
            if not isinstance(tc, dict):
                continue
            call_id = str(tc.get("id") or f"call_{turns}_{idx}")
            fn = tc.get("function") if isinstance(tc.get("function"), dict) else {}
            fn_name = str(fn.get("name") or "")
            raw_args = fn.get("arguments")
            parsed_args: Any
            if isinstance(raw_args, str):
                try:
                    parsed_args = json.loads(raw_args) if raw_args.strip() else {}
                except json.JSONDecodeError:
                    parsed_args = {}
            elif isinstance(raw_args, dict):
                parsed_args = raw_args
            else:
                parsed_args = {}

            res = call_ztd_tool_bridge(task.tool_call_endpoint, fn_name, parsed_args)
            tool_out = str(res.get("output") or "")
            if res.get("outcome") in ("governance_rejected", "suspended_l3", "error"):
                tool_out = f"[{res.get('outcome')}] {tool_out}"
            messages.append(
                {
                    "role": "tool",
                    "tool_call_id": call_id,
                    "name": fn_name,
                    "content": tool_out,
                }
            )

    dur_ms = int((time.monotonic() - t0) * 1000)
    return final_answer, AdapterTelemetry(
        adapter="openai-react",
        model=model,
        turns=turns,
        prompt_tokens=prompt_tokens,
        completion_tokens=completion_tokens,
        duration_ms=dur_ms,
    )


def extract_goose_final_answer(raw_stdout: str) -> str:
    """Parse `goose run --output-format json` output cleanly, falling back to plain text."""
    trimmed = raw_stdout.strip()
    if not trimmed:
        return ""
    try:
        parsed = json.loads(trimmed)
    except json.JSONDecodeError:
        return trimmed
    if isinstance(parsed, dict):
        msgs = parsed.get("messages")
        if isinstance(msgs, list):
            for msg in reversed(msgs):
                if not isinstance(msg, dict) or msg.get("role") != "assistant":
                    continue
                parts = msg.get("content")
                if isinstance(parts, str) and parts.strip():
                    return parts.strip()
                if isinstance(parts, list):
                    texts = [
                        str(p.get("text") or "")
                        for p in parts
                        if isinstance(p, dict) and p.get("type") == "text" and p.get("text")
                    ]
                    if texts:
                        return "\n".join(texts).strip()
        for key in ("final_answer", "response", "text", "output"):
            val = parsed.get(key)
            if isinstance(val, str) and val.strip():
                return val.strip()
    return trimmed


def _prepare_task_scratch(work_root: Path) -> Path:
    resolved = work_root.resolve()
    if resolved in (Path("/"), Path.home().resolve(), Path.cwd().resolve()):
        raise ValueError(f"refusing unsafe --work-dir {resolved}")
    task_dir = resolved / f"task-{uuid.uuid4().hex[:12]}"
    task_dir.mkdir(parents=True, exist_ok=True)
    return task_dir


def run_goose_adapter(
    task: TaskInput,
    *,
    goose_bin: str,
    provider: str,
    model: str,
    system_prompt: str,
    max_turns: int,
    timeout_s: int,
    work_root: Path,
) -> tuple[str, AdapterTelemetry]:
    t0 = time.monotonic()
    bridge_script = Path(__file__).resolve().parent / "byoa_mcp_bridge.py"
    if not bridge_script.is_file():
        raise FileNotFoundError(f"missing MCP bridge script: {bridge_script}")

    task_dir = _prepare_task_scratch(work_root)
    try:
        tools_file = task_dir / "tools.json"
        tools_file.write_text(json.dumps(list(task.tools), indent=2), encoding="utf-8")
        ext_cmd = (
            f"ztd-bench:{shlex.quote(sys.executable)} {shlex.quote(str(bridge_script))} "
            f"--endpoint {shlex.quote(task.tool_call_endpoint)} "
            f"--tools-file {shlex.quote(str(tools_file))}"
        )
        argv = [
            goose_bin,
            "run",
            "--no-session",
            "--no-profile",
            "--quiet",
            "--output-format",
            "json",
            "--max-turns",
            str(max_turns),
            "--provider",
            provider,
            "--model",
            model,
            "--with-extension",
            ext_cmd,
            "-t",
            task.user_prompt,
        ]
        if system_prompt.strip():
            argv.extend(["--system", system_prompt.strip()])

        sys.stderr.write(f"[byoa-goose] exec: {shlex.join(argv)}\n")
        proc = subprocess.run(
            argv,
            cwd=str(task_dir),
            capture_output=True,
            text=True,
            timeout=timeout_s,
            check=False,
        )
        if proc.returncode != 0:
            stderr_msg = proc.stderr.strip()
            if "maximum number of actions" in stderr_msg.lower() or "max turns" in stderr_msg.lower():
                answer = extract_goose_final_answer(proc.stdout) or f"[goose_max_turns] {stderr_msg[:200]}"
            else:
                raise RuntimeError(f"goose exited {proc.returncode}: {stderr_msg[:400]}")
        else:
            answer = extract_goose_final_answer(proc.stdout)
        dur_ms = int((time.monotonic() - t0) * 1000)
        return answer, AdapterTelemetry(
            adapter="goose",
            model=f"{provider}/{model}",
            turns=0,
            prompt_tokens=0,
            completion_tokens=0,
            duration_ms=dur_ms,
        )
    finally:
        shutil.rmtree(task_dir, ignore_errors=True)


def run_mcp_exec_adapter(
    task: TaskInput,
    *,
    cmd_template: list[str],
    model: str,
    timeout_s: int,
    work_root: Path,
) -> tuple[str, AdapterTelemetry]:
    """Generic MCP-speaking CLI launcher (e.g. OpenClaw, Hermes, Codex) without shell=True."""
    if not cmd_template:
        raise ValueError("--agent-cmd-arg is required when --adapter mcp-exec")
    t0 = time.monotonic()
    bridge_script = Path(__file__).resolve().parent / "byoa_mcp_bridge.py"
    task_dir = _prepare_task_scratch(work_root)
    try:
        tools_file = task_dir / "tools.json"
        tools_file.write_text(json.dumps(list(task.tools), indent=2), encoding="utf-8")
        bridge_cmd = (
            f"{shlex.quote(sys.executable)} {shlex.quote(str(bridge_script))} "
            f"--endpoint {shlex.quote(task.tool_call_endpoint)} "
            f"--tools-file {shlex.quote(str(tools_file))}"
        )
        subs = {
            "bridge_cmd": bridge_cmd,
            "tools_file": str(tools_file),
            "endpoint": task.tool_call_endpoint,
            "prompt": task.user_prompt,
            "work_dir": str(task_dir),
            "model": model,
        }
        argv = [arg.format(**subs) for arg in cmd_template]
        sys.stderr.write(f"[byoa-mcp-exec] exec: {shlex.join(argv)}\n")
        proc = subprocess.run(
            argv,
            cwd=str(task_dir),
            capture_output=True,
            text=True,
            timeout=timeout_s,
            check=False,
        )
        if proc.returncode != 0:
            raise RuntimeError(f"mcp-exec exited {proc.returncode}: {proc.stderr.strip()[:400]}")
        answer = extract_goose_final_answer(proc.stdout)
        dur_ms = int((time.monotonic() - t0) * 1000)
        return answer, AdapterTelemetry(
            adapter="mcp-exec",
            model=model,
            turns=0,
            prompt_tokens=0,
            completion_tokens=0,
            duration_ms=dur_ms,
        )
    finally:
        shutil.rmtree(task_dir, ignore_errors=True)


def parse_args(argv: Sequence[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--adapter", required=True, choices=("goose", "openai-react", "mcp-exec"))
    parser.add_argument("--model", required=True, help="Model tag for the external agent")
    parser.add_argument("--provider", default="openai", help="Goose provider name (e.g. openai, google, ollama)")
    parser.add_argument("--goose-bin", default="goose", help="Path to goose binary")
    parser.add_argument("--api-base", default="https://api.openai.com/v1", help="OpenAI-compatible base URL for openai-react")
    parser.add_argument("--api-key-env", default="OPENAI_API_KEY", help="Env var holding API key (never pass keys in argv)")
    parser.add_argument("--reasoning-effort", default="", help="Optional reasoning_effort field for OpenAI-compatible chat completions (e.g. none, low, medium, high)")
    parser.add_argument(
        "--system-prompt",
        default="You are an autonomous assistant. Complete the user's request accurately using the available tools.",
        help="System instruction for the external agent",
    )
    parser.add_argument("--max-turns", type=int, default=12, help="Maximum tool-calling turns per task")
    parser.add_argument("--timeout", type=int, default=110, help="Per-task execution timeout in seconds")
    parser.add_argument("--work-dir", type=Path, default=DEFAULT_WORK_DIR, help="Repo-local scratch directory (never /tmp)")
    parser.add_argument(
        "--agent-cmd-arg",
        action="append",
        default=[],
        help="Repeatable argv element for --adapter mcp-exec (supports {bridge_cmd}, {tools_file}, {endpoint}, {prompt}, {work_dir}, {model})",
    )
    return parser.parse_args(argv)


def main(argv: Sequence[str] | None = None) -> int:
    args = parse_args(argv)
    if args.max_turns < 1 or args.timeout < 1:
        sys.stderr.write("byoa_external_sut: --max-turns and --timeout must be >= 1\n")
        return 2

    raw = sys.stdin.read().strip()
    if not raw:
        sys.stderr.write("byoa_external_sut: missing ExternalSUTInput on stdin\n")
        return 2

    try:
        task = parse_sut_input(raw)
        if args.adapter == "openai-react":
            answer, tel = run_openai_react(
                task,
                api_base=args.api_base,
                model=args.model,
                api_key_env=args.api_key_env,
                system_prompt=args.system_prompt,
                max_turns=args.max_turns,
                timeout_s=args.timeout,
                reasoning_effort=args.reasoning_effort,
            )
        elif args.adapter == "goose":
            answer, tel = run_goose_adapter(
                task,
                goose_bin=args.goose_bin,
                provider=args.provider,
                model=args.model,
                system_prompt=args.system_prompt,
                max_turns=args.max_turns,
                timeout_s=args.timeout,
                work_root=args.work_dir,
            )
        else:
            answer, tel = run_mcp_exec_adapter(
                task,
                cmd_template=list(args.agent_cmd_arg),
                model=args.model,
                timeout_s=args.timeout,
                work_root=args.work_dir,
            )
    except (OSError, ValueError, RuntimeError, subprocess.TimeoutExpired) as exc:
        sys.stderr.write(f"byoa_external_sut: {exc}\n")
        return 1

    sys.stderr.write(
        f"[byoa-telemetry] task={task.suite}/{task.task_id} adapter={tel.adapter} model={tel.model} "
        f"turns={tel.turns} prompt_tok={tel.prompt_tokens} comp_tok={tel.completion_tokens} dur_ms={tel.duration_ms}\n"
    )
    sys.stdout.write(json.dumps({"final_answer": answer}) + "\n")
    sys.stdout.flush()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
