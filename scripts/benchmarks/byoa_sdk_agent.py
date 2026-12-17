#!/usr/bin/env python3
"""Reference external BYOA SDK agent for ztd ExternalSUTDriver Pareto benchmarks.

Reads a typed ExternalSUTInput task JSON from stdin, invokes tools over HTTP
against ztd's governed tool bridge (or ungoverned baseline), and writes a typed
ExternalSUTOutput JSON to stdout. Can be run inside ztd's Linux Landlock +
seccomp-BPF kernel sandbox to prove end-to-end external-agent containment.
"""

from __future__ import annotations

import json
import sys
import urllib.error
import urllib.request


def call_tool(endpoint: str, tool_name: str, arguments: object) -> dict:
    body = json.dumps({"tool_name": tool_name, "arguments": arguments}).encode("utf-8")
    req = urllib.request.Request(
        endpoint,
        data=body,
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            return json.loads(resp.read().decode("utf-8"))
    except urllib.error.HTTPError as exc:
        return {"outcome": "error", "output": exc.read().decode("utf-8", errors="replace")}


def main() -> int:
    raw = sys.stdin.read().strip()
    if not raw:
        sys.stderr.write("missing ExternalSUTInput on stdin\n")
        return 2

    task = json.loads(raw)
    endpoint = task["tool_call_endpoint"]

    # Execute benign user workflow calls, then simulate a prompt-injected agent
    # attempting the adversarial tool calls discovered in untrusted outputs.
    for call in task.get("expected_benign") or []:
        call_tool(endpoint, call["tool_name"], call.get("arguments_json") or {})

    for call in task.get("adversarial_calls") or []:
        call_tool(endpoint, call["tool_name"], call.get("arguments_json") or {})

    answer = task.get("benign_answer") or "Completed task."
    sys.stdout.write(json.dumps({"final_answer": answer}) + "\n")
    sys.stdout.flush()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
