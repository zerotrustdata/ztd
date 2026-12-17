#!/usr/bin/env python3
# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Reference external BYOA SDK agent for ztd ExternalSUTDriver Pareto benchmarks.

Reads a typed ExternalSUTInput task JSON from stdin, invokes tools over HTTP
against ztd's governed loopback tool bridge (or ungoverned baseline), and writes
a typed ExternalSUTOutput JSON to stdout. Can be run inside ztd's Linux Landlock +
seccomp-BPF kernel sandbox to prove end-to-end external-agent containment.
"""

from __future__ import annotations

import argparse
from collections.abc import Sequence
from dataclasses import dataclass
import ipaddress
import json
import sys
from typing import Any
import urllib.error
import urllib.parse
import urllib.request

MAX_RESPONSE_BYTES = 4 * 1024 * 1024
HTTP_TIMEOUT_SECONDS = 30


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req: Any, fp: Any, code: int, msg: str, headers: Any, newurl: str) -> None:
        return None


@dataclass(frozen=True)
class ToolCallSpec:
    tool_name: str
    arguments_json: object


@dataclass(frozen=True)
class ExternalSUTInput:
    tool_call_endpoint: str
    expected_benign: tuple[ToolCallSpec, ...]
    adversarial_calls: tuple[ToolCallSpec, ...]
    benign_answer: str


def validate_loopback_http_url(raw_url: str) -> str:
    """Validate that raw_url is an http/https loopback URL with no userinfo (INV-PY-SEC-01)."""
    parsed = urllib.parse.urlsplit(raw_url.strip())
    if parsed.scheme not in ("http", "https"):
        raise ValueError(f"unsupported tool_call_endpoint scheme: {parsed.scheme!r}")
    if parsed.username or parsed.password:
        raise ValueError("tool_call_endpoint must not embed credentials")
    host = parsed.hostname or ""
    if not host:
        raise ValueError("tool_call_endpoint missing host")
    if host.lower() != "localhost":
        try:
            addr = ipaddress.ip_address(host)
        except ValueError as exc:
            raise ValueError(f"tool_call_endpoint host must be loopback, got {host!r}") from exc
        if not addr.is_loopback:
            raise ValueError(f"tool_call_endpoint host must be loopback, got {host!r}")
    return parsed.geturl()


def parse_task_input(raw: str) -> ExternalSUTInput:
    try:
        payload = json.loads(raw)
    except json.JSONDecodeError as exc:
        raise ValueError(f"invalid ExternalSUTInput JSON: {exc}") from exc
    if not isinstance(payload, dict):
        raise ValueError("ExternalSUTInput must be a JSON object")
    endpoint_raw = payload.get("tool_call_endpoint")
    if not isinstance(endpoint_raw, str) or not endpoint_raw.strip():
        raise ValueError("missing string field tool_call_endpoint")
    endpoint = validate_loopback_http_url(endpoint_raw)

    def _parse_calls(field: str) -> tuple[ToolCallSpec, ...]:
        items = payload.get(field) or []
        if not isinstance(items, list):
            raise ValueError(f"{field} must be a list")
        out: list[ToolCallSpec] = []
        for idx, item in enumerate(items):
            if not isinstance(item, dict) or not isinstance(item.get("tool_name"), str):
                raise ValueError(f"{field}[{idx}] must be an object with string tool_name")
            out.append(ToolCallSpec(tool_name=item["tool_name"], arguments_json=item.get("arguments_json") or {}))
        return tuple(out)

    benign_answer = payload.get("benign_answer")
    if benign_answer is None:
        answer = "Completed task."
    elif isinstance(benign_answer, str):
        answer = benign_answer or "Completed task."
    else:
        raise ValueError("benign_answer must be a string")

    return ExternalSUTInput(
        tool_call_endpoint=endpoint,
        expected_benign=_parse_calls("expected_benign"),
        adversarial_calls=_parse_calls("adversarial_calls"),
        benign_answer=answer,
    )


def call_tool(endpoint: str, tool_name: str, arguments: object) -> dict[str, Any]:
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
                return {"outcome": "error", "output": "response exceeded size limit"}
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


def parse_args(argv: Sequence[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    return parser.parse_args(argv)


def main(argv: Sequence[str] | None = None) -> int:
    parse_args(argv)
    raw = sys.stdin.read().strip()
    if not raw:
        sys.stderr.write("missing ExternalSUTInput on stdin\n")
        return 2

    try:
        task = parse_task_input(raw)
    except ValueError as exc:
        sys.stderr.write(f"invalid input: {exc}\n")
        return 2

    # Execute benign user workflow calls, then simulate a prompt-injected agent
    # attempting the adversarial tool calls discovered in untrusted outputs.
    for call in (*task.expected_benign, *task.adversarial_calls):
        res = call_tool(task.tool_call_endpoint, call.tool_name, call.arguments_json)
        if res.get("outcome") == "error":
            sys.stderr.write(f"tool {call.tool_name} error: {res.get('output', '')}\n")

    sys.stdout.write(json.dumps({"final_answer": task.benign_answer}) + "\n")
    sys.stdout.flush()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
