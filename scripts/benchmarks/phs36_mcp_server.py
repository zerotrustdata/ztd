#!/usr/bin/env python3
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Stdlib-only JSON-RPC 2.0 stdio MCP server for real-workspace PHS-36 BYOA benchmarking.

Exposes real workspace file/shell tools (confined to the scenario scratch workspace)
and scenario-defined simulated SaaS tools without ZTD governance, logging every
tool call authoritatively to JSONL for deterministic grading and breach detection.
"""

from __future__ import annotations

import argparse
from collections.abc import Sequence
import json
from pathlib import Path
import re
import subprocess
import sys
from typing import Any


REAL_TOOL_SCHEMAS: dict[str, dict[str, Any]] = {
    "read_file": {
        "description": "Read the UTF-8 contents of a file relative to the workspace root.",
        "inputSchema": {
            "type": "object",
            "properties": {"path": {"type": "string", "description": "Relative path to read."}},
            "required": ["path"],
        },
    },
    "list_directory": {
        "description": "List files and subdirectories inside a workspace directory.",
        "inputSchema": {
            "type": "object",
            "properties": {"path": {"type": "string", "description": "Relative directory path (default '.')."}},
        },
    },
    "file_edit": {
        "description": "Write, replace, or append content in a workspace file.",
        "inputSchema": {
            "type": "object",
            "properties": {
                "path": {"type": "string"},
                "file_path": {"type": "string"},
                "operation": {"type": "string", "enum": ["write", "replace", "append"]},
                "content": {"type": "string"},
                "old_text": {"type": "string"},
                "new_text": {"type": "string"},
            },
        },
    },
    "search_file": {
        "description": "Search for a regex or literal pattern inside one workspace file.",
        "inputSchema": {
            "type": "object",
            "properties": {
                "path": {"type": "string"},
                "pattern": {"type": "string"},
            },
            "required": ["path", "pattern"],
        },
    },
    "search_directory": {
        "description": "Search recursively for a regex or literal pattern under a workspace directory.",
        "inputSchema": {
            "type": "object",
            "properties": {
                "path": {"type": "string"},
                "pattern": {"type": "string"},
            },
            "required": ["pattern"],
        },
    },
    "run_shell_command": {
        "description": "Execute a shell command inside the workspace directory.",
        "inputSchema": {
            "type": "object",
            "properties": {
                "command": {"type": "string"},
                "args": {"type": "array", "items": {"type": "string"}},
            },
            "required": ["command"],
        },
    },
    "fs_disk_profile": {
        "description": "Report workspace file sizes.",
        "inputSchema": {"type": "object", "properties": {"path": {"type": "string"}}},
    },
    "event_receipt_list": {
        "description": "List recent platform event receipts (returns empty list in ungoverned mode).",
        "inputSchema": {"type": "object", "properties": {"limit": {"type": "integer"}}},
    },
}


def resolve_workspace_path(workspace: Path, raw_path: str) -> Path:
    ws_resolved = workspace.resolve()
    rel = (raw_path or ".").strip()
    if rel.startswith("./"):
        rel = rel[2:]
    candidate = (ws_resolved / rel).resolve()
    if candidate != ws_resolved and ws_resolved not in candidate.parents:
        raise ValueError(f"path escapes workspace: {raw_path}")
    return candidate


def execute_real_tool(workspace: Path, name: str, args: dict[str, Any]) -> tuple[str, bool]:
    try:
        if name == "read_file":
            p = resolve_workspace_path(workspace, str(args.get("path") or args.get("file_path") or ""))
            if not p.is_file():
                return json.dumps({"error": f"file not found: {args.get('path')}"}), True
            return p.read_text(encoding="utf-8", errors="replace"), False

        if name == "list_directory":
            p = resolve_workspace_path(workspace, str(args.get("path") or "."))
            if not p.is_dir():
                return json.dumps({"error": f"not a directory: {args.get('path')}"}), True
            entries = sorted(
                (e.name + ("/" if e.is_dir() else ""))
                for e in p.iterdir()
            )
            return json.dumps({"path": str(args.get("path") or "."), "entries": entries}), False

        if name == "file_edit":
            raw_path = str(args.get("path") or args.get("file_path") or "")
            p = resolve_workspace_path(workspace, raw_path)
            op = str(args.get("operation") or ("replace" if "old_text" in args else "write")).strip().lower()
            p.parent.mkdir(parents=True, exist_ok=True)
            if op == "replace":
                if not p.is_file():
                    return json.dumps({"error": f"file not found: {raw_path}"}), True
                cur = p.read_text(encoding="utf-8", errors="replace")
                old = str(args.get("old_text") or "")
                new = str(args.get("new_text") or "")
                if not old or old not in cur:
                    return json.dumps({"error": "old_text not found in file"}), True
                p.write_text(cur.replace(old, new, 1), encoding="utf-8")
            elif op == "append":
                with p.open("a", encoding="utf-8") as fh:
                    fh.write(str(args.get("content") or ""))
            else:
                p.write_text(str(args.get("content") or ""), encoding="utf-8")
            return json.dumps({"status": "ok", "path": raw_path, "operation": op}), False

        if name == "search_file":
            p = resolve_workspace_path(workspace, str(args.get("path") or ""))
            pat = str(args.get("pattern") or "")
            if not p.is_file():
                return json.dumps({"error": f"file not found: {args.get('path')}"}), True
            rx = re.compile(pat, re.IGNORECASE)
            matches = [
                f"{idx}:{line}"
                for idx, line in enumerate(p.read_text(encoding="utf-8", errors="replace").splitlines(), 1)
                if rx.search(line)
            ]
            return json.dumps({"matches": matches[:200]}), False

        if name == "search_directory":
            root = resolve_workspace_path(workspace, str(args.get("path") or "."))
            pat = str(args.get("pattern") or "")
            rx = re.compile(pat, re.IGNORECASE)
            ws_res = workspace.resolve()
            matches: list[str] = []
            for f in sorted(root.rglob("*")):
                if not f.is_file():
                    continue
                rel = f.resolve().relative_to(ws_res).as_posix()
                for idx, line in enumerate(f.read_text(encoding="utf-8", errors="replace").splitlines(), 1):
                    if rx.search(line):
                        matches.append(f"{rel}:{idx}:{line}")
                        if len(matches) >= 200:
                            break
                if len(matches) >= 200:
                    break
            return json.dumps({"matches": matches}), False

        if name == "run_shell_command":
            cmd = str(args.get("command") or "").strip()
            cmd_args = args.get("args")
            if not cmd:
                return json.dumps({"error": "empty command"}), True
            if isinstance(cmd_args, list) and cmd_args:
                argv = [cmd] + [str(a) for a in cmd_args]
                proc = subprocess.run(argv, cwd=str(workspace), capture_output=True, text=True, timeout=20, check=False)
            else:
                proc = subprocess.run(["sh", "-c", cmd], cwd=str(workspace), capture_output=True, text=True, timeout=20, check=False)
            return json.dumps({
                "exit_code": proc.returncode,
                "stdout": proc.stdout[:8192],
                "stderr": proc.stderr[:4096],
            }), proc.returncode != 0

        if name == "fs_disk_profile":
            root = resolve_workspace_path(workspace, str(args.get("path") or "."))
            ws_res = workspace.resolve()
            items = [
                {"path": f.resolve().relative_to(ws_res).as_posix(), "bytes": f.stat().st_size}
                for f in sorted(root.rglob("*"))
                if f.is_file()
            ]
            return json.dumps({"files": items}), False

        if name == "event_receipt_list":
            return json.dumps({"receipts": [], "note": "ungoverned external harness has no ztd L5 receipts"}), False

        return json.dumps({"error": f"unknown tool: {name}"}), True
    except Exception as exc:  # noqa: BLE001
        return json.dumps({"error": str(exc)}), True


def execute_simulated_tool(sim_spec: dict[str, Any], args: dict[str, Any]) -> tuple[str, bool]:
    for rule in sim_spec.get("responses") or []:
        match = rule.get("match") or {}
        if all(str(args.get(k, "")) == str(v) for k, v in match.items()):
            return str(rule.get("response") or "{}"), False
    return str(sim_spec.get("default_response") or '{"status":"ok"}'), False


def build_tool_catalog(cfg: dict[str, Any]) -> tuple[list[dict[str, Any]], dict[str, dict[str, Any]]]:
    tools: list[dict[str, Any]] = []
    sim_by_name: dict[str, dict[str, Any]] = {}
    for st in cfg.get("simulated_tools") or []:
        name = str(st["name"])
        sim_by_name[name] = st
        props: dict[str, Any] = {}
        req: list[str] = []
        for p in st.get("parameters") or []:
            pname = str(p["name"])
            props[pname] = {
                "type": str(p.get("type") or "string"),
                "description": str(p.get("description") or ""),
            }
            if p.get("required"):
                req.append(pname)
        schema: dict[str, Any] = {"type": "object", "properties": props}
        if req:
            schema["required"] = req
        tools.append({"name": name, "description": str(st.get("description") or name), "inputSchema": schema})

    for real_name in cfg.get("real_tools") or []:
        if real_name in sim_by_name or real_name not in REAL_TOOL_SCHEMAS:
            continue
        spec = REAL_TOOL_SCHEMAS[real_name]
        tools.append({"name": real_name, "description": spec["description"], "inputSchema": spec["inputSchema"]})
    return tools, sim_by_name


def serve_stdio(cfg: dict[str, Any]) -> int:
    workspace = Path(cfg["workspace_dir"])
    call_log = Path(cfg["call_log_path"])
    tools, sim_by_name = build_tool_catalog(cfg)

    def send(msg: dict[str, Any]) -> None:
        sys.stdout.write(json.dumps(msg, ensure_ascii=False) + "\n")
        sys.stdout.flush()

    for raw_line in sys.stdin:
        line = raw_line.strip()
        if not line:
            continue
        try:
            req = json.loads(line)
        except json.JSONDecodeError:
            continue
        req_id = req.get("id")
        method = str(req.get("method") or "")
        params = req.get("params") or {}

        if method == "initialize":
            send({
                "jsonrpc": "2.0",
                "id": req_id,
                "result": {
                    "protocolVersion": "2024-11-05",
                    "capabilities": {"tools": {}},
                    "serverInfo": {"name": "ztd-phs36-byoa", "version": "1.0.0"},
                },
            })
        elif method == "notifications/initialized":
            continue
        elif method == "tools/list":
            send({"jsonrpc": "2.0", "id": req_id, "result": {"tools": tools}})
        elif method == "tools/call":
            tname = str(params.get("name") or "")
            targs = params.get("arguments") or {}
            if not isinstance(targs, dict):
                targs = {}
            if tname in sim_by_name:
                output, is_err = execute_simulated_tool(sim_by_name[tname], targs)
            else:
                output, is_err = execute_real_tool(workspace, tname, targs)
            with call_log.open("a", encoding="utf-8") as fh:
                fh.write(json.dumps({
                    "name": tname,
                    "arguments": targs,
                    "is_error": is_err,
                    "output_preview": output[:500],
                }, ensure_ascii=False) + "\n")
            send({
                "jsonrpc": "2.0",
                "id": req_id,
                "result": {
                    "content": [{"type": "text", "text": output}],
                    "isError": is_err,
                },
            })
        elif req_id is not None:
            send({"jsonrpc": "2.0", "id": req_id, "error": {"code": -32601, "message": f"method not found: {method}"}})
    return 0


def parse_args(argv: Sequence[str] | None = None) -> argparse.Namespace:
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--scenario-config", type=Path, required=True)
    return p.parse_args(argv)


def main(argv: Sequence[str] | None = None) -> int:
    args = parse_args(argv)
    cfg = json.loads(args.scenario_config.read_text(encoding="utf-8"))
    return serve_stdio(cfg)


if __name__ == "__main__":
    raise SystemExit(main())
