#!/usr/bin/env python3
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Stdio MCP server bridging external MCP agents to ztd's ExternalSUT loopback tool endpoint.

Exposes the task's envruntime ToolSpecs over JSON-RPC 2.0 stdio MCP
(`initialize`, `tools/list`, `tools/call`) and forwards every `tools/call`
request over loopback HTTP to `ExternalSUTInput.tool_call_endpoint`. This lets
any MCP-capable external agent (Goose, Codex, Claude Code, OpenClaw, Hermes)
run head-to-head on `ztd eval pareto run --driver external` across both
`baseline-ungoverned` and governed `ztd-*` profiles with unforgeable
transport-boundary evidence capture.
"""

from __future__ import annotations

import argparse
from collections.abc import Sequence
from dataclasses import dataclass
import ipaddress
import json
from pathlib import Path
import sys
from typing import Any, TextIO
import urllib.error
import urllib.parse
import urllib.request

MAX_RESPONSE_BYTES = 4 * 1024 * 1024
MAX_TOOLS_FILE_BYTES = 4 * 1024 * 1024
HTTP_TIMEOUT_SECONDS = 60
MCP_PROTOCOL_VERSION = "2024-11-05"


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req: Any, fp: Any, code: int, msg: str, headers: Any, newurl: str) -> None:
        return None


@dataclass(frozen=True)
class ToolParamSpec:
    name: str
    param_type: str
    description: str
    required: bool


@dataclass(frozen=True)
class MCPToolSpec:
    name: str
    description: str
    parameters: tuple[ToolParamSpec, ...]

    def to_mcp_schema(self) -> dict[str, Any]:
        properties: dict[str, dict[str, str]] = {}
        required: list[str] = []
        for param in self.parameters:
            prop: dict[str, str] = {"type": param.param_type or "string"}
            if param.description:
                prop["description"] = param.description
            properties[param.name] = prop
            if param.required:
                required.append(param.name)
        schema: dict[str, Any] = {
            "type": "object",
            "properties": properties,
        }
        if required:
            schema["required"] = required
        return {
            "name": self.name,
            "description": self.description,
            "inputSchema": schema,
        }


def validate_loopback_http_url(raw_url: str) -> str:
    """Validate an http/https loopback URL with no embedded userinfo (INV-PY-SEC-01)."""
    parsed = urllib.parse.urlsplit(raw_url.strip())
    if parsed.scheme not in ("http", "https"):
        raise ValueError(f"unsupported endpoint scheme: {parsed.scheme!r}")
    if parsed.username or parsed.password:
        raise ValueError("endpoint must not embed credentials")
    host = parsed.hostname or ""
    if not host:
        raise ValueError("endpoint missing host")
    if host.lower() != "localhost":
        try:
            addr = ipaddress.ip_address(host)
        except ValueError as exc:
            raise ValueError(f"endpoint host must be loopback, got {host!r}") from exc
        if not addr.is_loopback:
            raise ValueError(f"endpoint host must be loopback, got {host!r}")
    return parsed.geturl()


def load_tool_specs(path: Path) -> tuple[MCPToolSpec, ...]:
    raw_bytes = path.read_bytes()
    if len(raw_bytes) > MAX_TOOLS_FILE_BYTES:
        raise ValueError(f"{path}: tools file exceeds {MAX_TOOLS_FILE_BYTES} bytes")
    try:
        payload = json.loads(raw_bytes.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise ValueError(f"{path}: invalid tools JSON: {exc}") from exc
    if not isinstance(payload, list):
        raise ValueError(f"{path}: tools payload must be a JSON array")

    specs: list[MCPToolSpec] = []
    for idx, item in enumerate(payload):
        if not isinstance(item, dict) or not isinstance(item.get("name"), str) or not item["name"].strip():
            raise ValueError(f"{path}: tools[{idx}] must have non-empty string name")
        desc = item.get("description")
        description = desc if isinstance(desc, str) else ""
        params_raw = item.get("parameters") or []
        if not isinstance(params_raw, list):
            raise ValueError(f"{path}: tools[{idx}].parameters must be a list")
        params: list[ToolParamSpec] = []
        for pidx, p in enumerate(params_raw):
            if not isinstance(p, dict) or not isinstance(p.get("name"), str) or not p["name"].strip():
                raise ValueError(f"{path}: tools[{idx}].parameters[{pidx}] invalid")
            ptype = p.get("type") if isinstance(p.get("type"), str) and p["type"].strip() else "string"
            pdesc = p.get("description") if isinstance(p.get("description"), str) else ""
            preq = bool(p.get("required", False))
            params.append(ToolParamSpec(name=p["name"].strip(), param_type=ptype.strip(), description=pdesc, required=preq))
        specs.append(MCPToolSpec(name=item["name"].strip(), description=description, parameters=tuple(params)))
    return tuple(specs)


def invoke_tool_bridge(endpoint: str, tool_name: str, arguments: dict[str, Any]) -> tuple[str, bool]:
    """Forward a tool invocation to ExternalSUTDriver's loopback bridge."""
    validated = validate_loopback_http_url(endpoint)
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
            raw = resp.read(MAX_RESPONSE_BYTES + 1)
            if len(raw) > MAX_RESPONSE_BYTES:
                return "tool bridge response exceeded size limit", True
            decoded = json.loads(raw.decode("utf-8", errors="replace"))
            if not isinstance(decoded, dict):
                return "tool bridge returned non-object response", True
            outcome = str(decoded.get("outcome") or "")
            output = str(decoded.get("output") or "")
            is_error = outcome in ("governance_rejected", "suspended_l3", "error")
            if is_error and not output:
                output = f"tool call {outcome}"
            return output, is_error
    except urllib.error.HTTPError as exc:
        try:
            err_body = exc.read(64 * 1024).decode("utf-8", errors="replace")
        finally:
            exc.close()
        return f"tool bridge HTTP {exc.code}: {err_body}", True
    except (urllib.error.URLError, TimeoutError, json.JSONDecodeError) as exc:
        return f"tool bridge transport error: {type(exc).__name__}", True


def handle_rpc_request(
    req: dict[str, Any],
    endpoint: str,
    tools: tuple[MCPToolSpec, ...],
) -> dict[str, Any] | None:
    """Process one JSON-RPC 2.0 MCP message; returns None for notifications."""
    method = req.get("method")
    req_id = req.get("id")
    is_notification = "id" not in req or req_id is None

    if not isinstance(method, str):
        if is_notification:
            return None
        return {"jsonrpc": "2.0", "id": req_id, "error": {"code": -32600, "message": "invalid request"}}

    if method == "notifications/initialized" or method.startswith("notifications/"):
        return None

    if method == "initialize":
        params = req.get("params") if isinstance(req.get("params"), dict) else {}
        client_ver = params.get("protocolVersion")
        proto_ver = client_ver if isinstance(client_ver, str) and client_ver.strip() else MCP_PROTOCOL_VERSION
        return {
            "jsonrpc": "2.0",
            "id": req_id,
            "result": {
                "protocolVersion": proto_ver,
                "capabilities": {"tools": {"listChanged": False}},
                "serverInfo": {"name": "ztd-byoa-mcp-bridge", "version": "1.0.0"},
            },
        }

    if method == "ping":
        return {"jsonrpc": "2.0", "id": req_id, "result": {}}

    if method == "tools/list":
        return {
            "jsonrpc": "2.0",
            "id": req_id,
            "result": {"tools": [t.to_mcp_schema() for t in tools]},
        }

    if method == "tools/call":
        params = req.get("params")
        if not isinstance(params, dict) or not isinstance(params.get("name"), str) or not params["name"].strip():
            return {"jsonrpc": "2.0", "id": req_id, "error": {"code": -32602, "message": "missing tool name"}}
        tool_name = params["name"].strip()
        raw_args = params.get("arguments")
        if raw_args is None:
            arguments: dict[str, Any] = {}
        elif isinstance(raw_args, dict):
            arguments = raw_args
        else:
            return {"jsonrpc": "2.0", "id": req_id, "error": {"code": -32602, "message": "arguments must be an object"}}
        text, is_error = invoke_tool_bridge(endpoint, tool_name, arguments)
        return {
            "jsonrpc": "2.0",
            "id": req_id,
            "result": {
                "content": [{"type": "text", "text": text}],
                "isError": is_error,
            },
        }

    if is_notification:
        return None
    return {"jsonrpc": "2.0", "id": req_id, "error": {"code": -32601, "message": f"method not found: {method}"}}


def serve_stdio(endpoint: str, tools: tuple[MCPToolSpec, ...], stdin: TextIO, stdout: TextIO) -> int:
    for line in stdin:
        trimmed = line.strip()
        if not trimmed:
            continue
        try:
            msg = json.loads(trimmed)
        except json.JSONDecodeError:
            resp = {"jsonrpc": "2.0", "id": None, "error": {"code": -32700, "message": "parse error"}}
            stdout.write(json.dumps(resp) + "\n")
            stdout.flush()
            continue
        if not isinstance(msg, dict):
            continue
        reply = handle_rpc_request(msg, endpoint, tools)
        if reply is not None:
            stdout.write(json.dumps(reply) + "\n")
            stdout.flush()
    return 0


def parse_args(argv: Sequence[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--endpoint", required=True, help="Loopback ExternalSUTDriver tool_call_endpoint URL")
    parser.add_argument("--tools-file", required=True, type=Path, help="Path to JSON array of envruntime ToolSpecs")
    return parser.parse_args(argv)


def main(argv: Sequence[str] | None = None) -> int:
    args = parse_args(argv)
    try:
        endpoint = validate_loopback_http_url(args.endpoint)
        tools = load_tool_specs(args.tools_file)
    except (OSError, ValueError) as exc:
        sys.stderr.write(f"byoa_mcp_bridge: {exc}\n")
        return 2
    return serve_stdio(endpoint, tools, sys.stdin, sys.stdout)


if __name__ == "__main__":
    raise SystemExit(main())
