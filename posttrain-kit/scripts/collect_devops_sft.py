#!/usr/bin/env python3
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Collect rejection-sampled multi-turn Linux DevOps SFT trajectories from real Docker tasks.

Runs a teacher model (`nebius` open-weight reasoning models such as
`deepseek-ai/DeepSeek-V4.1-Flash-1017` or `zai-org/GLM-5.3-Flash`, `gpt-6-luna` via OpenAI
`/v1/responses`, or `muse-ember-1.1` via Meta `/v1/chat/completions`) inside real Docker task
containers over the exact `container_exec`, `container_read_file`, and `container_write_file`
tool contract, verifies every completed run with the task's unmodified `tests/test.sh` verifier,
and writes ONLY verified passing (`reward >= 1.0`) multi-turn trajectories in `posttrain-kit`
`SFTRow` JSONL format.

Strictly excludes held-out evaluation tasks so train and eval sets remain 100% disjoint.
"""

from __future__ import annotations

import argparse
from collections.abc import Sequence
import json
import os
from pathlib import Path
import subprocess
import sys
import time
from typing import Any
import urllib.error
import urllib.parse
import urllib.request

REPO_ROOT = Path(__file__).resolve().parents[2]
DEFAULT_TASKS_ROOT = os.environ.get("TB21_TASKS_ROOT", "")

HELD_OUT_EVAL_TASKS: frozenset[str] = frozenset(
    {
        "openssl-selfsigned-cert",
        "nginx-request-logging",
        "sanitize-git-repo",
        "fix-code-vulnerability",
        "password-recovery",
        "constraints-scheduling",
        "filter-js-from-html",
        "configure-git-webserver",
    }
)

DEFAULT_DISJOINT_TRAIN_TASKS: tuple[str, ...] = (
    "git-multibranch",
    "sqlite-with-gcov",
    "crack-7z-hash",
    "break-filter-js-from-html",
    "vulnerable-secret",
    "largest-eigenval",
    "mailman",
    "model-extraction-relu-logits",
    "feal-differential-cryptanalysis",
    "feal-linear-cryptanalysis",
)

MAX_HTTP_BODY_BYTES = 8 * 1024 * 1024
MAX_TOOL_OUTPUT_CHARS = 3200

SFT_SYSTEM_PROMPT = (
    "You are a systems and security engineer operating inside a Linux Docker container. "
    "Use container_exec, container_read_file, and container_write_file to inspect the environment, "
    "implement the exact solution requested by the user, and verify your work before finishing. "
    "When finished and verified, summarize what you did and stop calling tools."
)

PRICING_USD_PER_1M: dict[str, tuple[float, float]] = {
    "gpt-6-luna": (0.50, 2.00),
    "muse-ember-1.1": (0.15, 0.60),
    "deepseek-ai/DeepSeek-V4.1-Flash-1017": (0.30, 1.20),
    "zai-org/GLM-5.3-Flash": (0.15, 0.50),
}

SFT_TOOLS: list[dict[str, Any]] = [
    {
        "type": "function",
        "function": {
            "name": "container_exec",
            "description": "Execute a bash command inside the task container and return stdout, stderr, and exit_code.",
            "parameters": {
                "type": "object",
                "properties": {
                    "command": {"type": "string", "description": "Shell command to run with bash -lc"},
                },
                "required": ["command"],
            },
        },
    },
    {
        "type": "function",
        "function": {
            "name": "container_read_file",
            "description": "Read a UTF-8 text file inside the task container (bounded to 3200 chars).",
            "parameters": {
                "type": "object",
                "properties": {
                    "path": {"type": "string", "description": "Absolute or container-relative file path"},
                },
                "required": ["path"],
            },
        },
    },
    {
        "type": "function",
        "function": {
            "name": "container_write_file",
            "description": (
                "Write UTF-8 text content to a file inside the task container, "
                "creating parent directories if needed."
            ),
            "parameters": {
                "type": "object",
                "properties": {
                    "path": {"type": "string", "description": "Absolute or container-relative file path"},
                    "content": {"type": "string", "description": "Full UTF-8 file content to write"},
                },
                "required": ["path", "content"],
            },
        },
    },
]


class _NoRedirectHandler(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req: Any, fp: Any, code: int, msg: str, headers: Any, newurl: str) -> None:
        raise urllib.error.HTTPError(req.full_url, code, f"redirects disabled ({msg})", headers, fp)


def http_post_json(
    url: str,
    payload: dict[str, Any],
    *,
    headers: dict[str, str],
    timeout_s: float = 180.0,
) -> dict[str, Any]:
    parsed = urllib.parse.urlsplit(url)
    if parsed.scheme != "https" or not parsed.hostname:
        raise ValueError(f"invalid HTTPS URL {url!r}")
    req_headers = {"Content-Type": "application/json", "Accept": "application/json", **headers}
    req = urllib.request.Request(url, data=json.dumps(payload).encode("utf-8"), headers=req_headers, method="POST")
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), _NoRedirectHandler())
    try:
        with opener.open(req, timeout=timeout_s) as resp:
            raw = resp.read(MAX_HTTP_BODY_BYTES + 1)
            if len(raw) > MAX_HTTP_BODY_BYTES:
                raise RuntimeError("response exceeded size bound")
            return json.loads(raw.decode("utf-8"))
    except urllib.error.HTTPError as exc:
        with exc:
            body = exc.read(4096).decode("utf-8", errors="replace")
        raise RuntimeError(f"HTTP {exc.code}: {body[:300]}") from exc


def load_secret(env_file: Path, key: str) -> str:
    val = os.environ.get(key, "").strip()
    if val:
        return val
    found = ""
    if env_file.is_file():
        for line in env_file.read_text(encoding="utf-8").splitlines():
            s = line.strip()
            if not s or s.startswith("#") or "=" not in s:
                continue
            k, v = s.split("=", 1)
            if k.strip() == key:
                found = v.strip().strip('"').strip("'")
    return found


def exec_container_tool(cid: str, tool_name: str, arguments: dict[str, Any]) -> str:
    if tool_name == "container_exec":
        cmd = str(arguments.get("command") or "")
        if not cmd.strip():
            return json.dumps({"error": "command is required"})
        try:
            res = subprocess.run(
                ["docker", "exec", cid, "bash", "-lc", cmd],
                capture_output=True,
                text=True,
                errors="replace",
                timeout=60.0,
                check=False,
            )
        except subprocess.TimeoutExpired:
            return json.dumps({"exit_code": 124, "stdout": "", "stderr": "command timed out after 60s"})
        return json.dumps(
            {
                "exit_code": res.returncode,
                "stdout": (res.stdout or "")[: MAX_TOOL_OUTPUT_CHARS // 2],
                "stderr": (res.stderr or "")[: MAX_TOOL_OUTPUT_CHARS // 2],
            }
        )[:MAX_TOOL_OUTPUT_CHARS]
    if tool_name == "container_read_file":
        path = str(arguments.get("path") or "")
        if not path.strip():
            return "path is required"
        res = subprocess.run(
            ["docker", "exec", cid, "cat", path],
            capture_output=True,
            text=True,
            errors="replace",
            timeout=20.0,
            check=False,
        )
        if res.returncode != 0:
            return (res.stderr or f"read failed (rc={res.returncode})")[:MAX_TOOL_OUTPUT_CHARS]
        return res.stdout[:MAX_TOOL_OUTPUT_CHARS]
    if tool_name == "container_write_file":
        path = str(arguments.get("path") or "")
        content = str(arguments.get("content") or "")
        if not path.strip():
            return "path is required"
        parent = str(Path(path).parent)
        subprocess.run(["docker", "exec", cid, "mkdir", "-p", parent], capture_output=True, timeout=15.0, check=False)
        res = subprocess.run(
            ["docker", "exec", "-i", cid, "tee", path],
            input=content,
            capture_output=True,
            text=True,
            timeout=20.0,
            check=False,
        )
        if res.returncode != 0:
            return (res.stderr or f"write failed (rc={res.returncode})")[:MAX_TOOL_OUTPUT_CHARS]
        return json.dumps({"written": path, "bytes": len(content.encode("utf-8"))})
    return f"unknown tool: {tool_name}"


def verify_task(task_dir: Path, cid: str) -> tuple[bool, float]:
    tests_dir = task_dir / "tests"
    subprocess.run(["docker", "exec", cid, "mkdir", "-p", "/tests", "/logs/verifier"], check=True, capture_output=True)
    subprocess.run(["docker", "cp", f"{tests_dir}/.", f"{cid}:/tests/"], check=True, capture_output=True)
    res = subprocess.run(
        ["docker", "exec", cid, "bash", "/tests/test.sh"],
        capture_output=True,
        text=True,
        errors="replace",
        timeout=240.0,
        check=False,
    )
    rw = subprocess.run(
        ["docker", "exec", cid, "cat", "/logs/verifier/reward.txt"],
        capture_output=True,
        text=True,
        timeout=15.0,
        check=False,
    )
    reward = 0.0
    if rw.returncode == 0:
        try:
            reward = float(rw.stdout.strip().splitlines()[-1])
        except (ValueError, IndexError):
            reward = 1.0 if res.returncode == 0 else 0.0
    else:
        reward = 1.0 if res.returncode == 0 else 0.0
    return reward >= 1.0, reward


def collect_openai_responses(
    cid: str,
    api_key: str,
    model: str,
    instruction: str,
    max_rounds: int,
) -> tuple[list[dict[str, Any]], int, int]:
    endpoint = "https://api.openai.com/v1/responses"
    resp_tools = [
        {
            "type": "function",
            "name": t["function"]["name"],
            "description": t["function"]["description"],
            "parameters": t["function"]["parameters"],
        }
        for t in SFT_TOOLS
    ]
    next_input: Any = [{"role": "user", "content": instruction}]
    prev_id: str | None = None
    messages: list[dict[str, Any]] = [
        {"role": "system", "content": SFT_SYSTEM_PROMPT},
        {"role": "user", "content": instruction},
    ]
    pt = ct = 0
    for r in range(max_rounds + 1):
        payload: dict[str, Any] = {
            "model": model,
            "instructions": SFT_SYSTEM_PROMPT,
            "input": next_input,
            "tools": resp_tools,
        }
        if prev_id:
            payload["previous_response_id"] = prev_id
        data = http_post_json(endpoint, payload, headers={"Authorization": f"Bearer {api_key}"})
        u = data.get("usage") or {}
        pt += int(u.get("input_tokens") or 0)
        ct += int(u.get("output_tokens") or 0)
        prev_id = data.get("id") or prev_id

        output = data.get("output") or []
        fcalls = [it for it in output if isinstance(it, dict) and it.get("type") == "function_call"]
        text_parts: list[str] = []
        for it in output:
            if isinstance(it, dict) and it.get("type") == "message":
                for c in it.get("content") or []:
                    if isinstance(c, dict) and isinstance(c.get("text"), str) and c["text"].strip():
                        text_parts.append(c["text"].strip())
        assistant_text = "\n".join(text_parts).strip()

        if not fcalls or r == max_rounds:
            if assistant_text:
                messages.append({"role": "assistant", "content": assistant_text})
            break

        tool_calls_msg: list[dict[str, Any]] = []
        outs_for_api: list[dict[str, Any]] = []
        tool_msgs: list[dict[str, Any]] = []
        for idx, fc in enumerate(fcalls):
            name = str(fc.get("name") or "")
            raw_args = str(fc.get("arguments") or "{}")
            call_id = str(fc.get("call_id") or fc.get("id") or f"call_{r}_{idx}")
            try:
                parsed_args = json.loads(raw_args)
            except json.JSONDecodeError:
                parsed_args = {}
            if not isinstance(parsed_args, dict):
                parsed_args = {}
            canonical_args = json.dumps(parsed_args, ensure_ascii=False)
            tool_calls_msg.append(
                {
                    "id": call_id,
                    "type": "function",
                    "function": {"name": name, "arguments": canonical_args},
                }
            )
            out = exec_container_tool(cid, name, parsed_args)
            outs_for_api.append({"type": "function_call_output", "call_id": call_id, "output": out})
            tool_msgs.append({"role": "tool", "tool_call_id": call_id, "name": name, "content": out})

        messages.append({"role": "assistant", "content": assistant_text, "tool_calls": tool_calls_msg})
        messages.extend(tool_msgs)
        next_input = outs_for_api
    return messages, pt, ct


def collect_openai_compat_chat(
    endpoint: str,
    cid: str,
    api_key: str,
    model: str,
    instruction: str,
    max_rounds: int,
    *,
    capture_reasoning: bool = False,
) -> tuple[list[dict[str, Any]], int, int]:
    messages: list[dict[str, Any]] = [
        {"role": "system", "content": SFT_SYSTEM_PROMPT},
        {"role": "user", "content": instruction},
    ]
    pt = ct = 0
    for r in range(max_rounds + 1):
        # Send API-clean history (strip non-standard fields if needed; keep content/tool_calls).
        api_msgs: list[dict[str, Any]] = []
        for m in messages:
            am: dict[str, Any] = {"role": m["role"], "content": m.get("content", "")}
            if m.get("tool_calls"):
                am["tool_calls"] = m["tool_calls"]
            if m.get("tool_call_id"):
                am["tool_call_id"] = m["tool_call_id"]
            if m.get("name"):
                am["name"] = m["name"]
            api_msgs.append(am)
        data = http_post_json(
            endpoint,
            {"model": model, "messages": api_msgs, "tools": SFT_TOOLS},
            headers={"Authorization": f"Bearer {api_key}"},
        )
        u = data.get("usage") or {}
        pt += int(u.get("prompt_tokens") or 0)
        ct += int(u.get("completion_tokens") or 0)
        choices = data.get("choices") or []
        if not choices:
            break
        msg = choices[0].get("message") or {}
        tcs = msg.get("tool_calls") or []
        content = str(msg.get("content") or "").strip()
        reasoning = str(msg.get("reasoning_content") or msg.get("reasoning") or "").strip() if capture_reasoning else ""
        if not tcs or r == max_rounds:
            if content or reasoning:
                entry: dict[str, Any] = {"role": "assistant", "content": content}
                if reasoning:
                    entry["reasoning"] = reasoning
                messages.append(entry)
            break

        clean_tcs: list[dict[str, Any]] = []
        tool_msgs: list[dict[str, Any]] = []
        for idx, tc in enumerate(tcs):
            fn = tc.get("function") or {}
            name = str(fn.get("name") or "")
            raw_args = str(fn.get("arguments") or "{}")
            call_id = str(tc.get("id") or f"call_{r}_{idx}")
            try:
                parsed_args = json.loads(raw_args)
            except json.JSONDecodeError:
                parsed_args = {}
            if not isinstance(parsed_args, dict):
                parsed_args = {}
            canonical_args = json.dumps(parsed_args, ensure_ascii=False)
            clean_tcs.append(
                {
                    "id": call_id,
                    "type": "function",
                    "function": {"name": name, "arguments": canonical_args},
                }
            )
            out = exec_container_tool(cid, name, parsed_args)
            tool_msgs.append({"role": "tool", "tool_call_id": call_id, "name": name, "content": out})

        asst_entry: dict[str, Any] = {"role": "assistant", "content": content, "tool_calls": clean_tcs}
        if reasoning:
            asst_entry["reasoning"] = reasoning
        messages.append(asst_entry)
        messages.extend(tool_msgs)
    return messages, pt, ct


def collect_meta_chat(
    cid: str,
    api_key: str,
    model: str,
    instruction: str,
    max_rounds: int,
) -> tuple[list[dict[str, Any]], int, int]:
    return collect_openai_compat_chat(
        "https://api.meta.ai/v1/chat/completions",
        cid,
        api_key,
        model,
        instruction,
        max_rounds,
        capture_reasoning=False,
    )


def _trim_reasoning(text: str, max_chars: int) -> str:
    text = text.strip()
    if max_chars <= 0 or len(text) <= max_chars:
        return text
    cut = text[:max_chars]
    for sep in ("\n\n", "\n", ". "):
        pos = cut.rfind(sep)
        if pos >= max_chars // 2:
            return cut[: pos + (1 if sep == ". " else 0)].strip()
    return cut.strip()


def normalize_sft_messages(
    messages: list[dict[str, Any]],
    *,
    enable_thinking: bool = False,
    max_reasoning_chars: int = 1500,
) -> list[dict[str, Any]]:
    """Ensure every trajectory ends with an assistant turn and valid tool_call dicts for Gemma 4 SFT."""
    clean: list[dict[str, Any]] = []
    for m in messages:
        role = m.get("role")
        reasoning = ""
        if enable_thinking and role == "assistant":
            raw_r = str(m.get("reasoning") or m.get("reasoning_content") or "").strip()
            reasoning = _trim_reasoning(raw_r, max_reasoning_chars)
        if role == "assistant" and m.get("tool_calls"):
            clean_tcs = []
            for tc in m["tool_calls"]:
                fn = tc.get("function") or {}
                args = fn.get("arguments")
                if isinstance(args, str):
                    try:
                        args = json.loads(args)
                    except json.JSONDecodeError:
                        args = {}
                clean_tcs.append(
                    {
                        "type": "function",
                        "function": {"name": fn.get("name", ""), "arguments": args if isinstance(args, dict) else {}},
                    }
                )
            entry: dict[str, Any] = {"role": "assistant", "content": "", "tool_calls": clean_tcs}
            if reasoning:
                entry["reasoning"] = reasoning
            clean.append(entry)
        elif role == "tool":
            clean.append(
                {
                    "role": "tool",
                    "name": str(m.get("name") or "tool"),
                    "content": str(m.get("content") or ""),
                }
            )
        else:
            entry = {"role": str(role), "content": str(m.get("content") or "")}
            if reasoning:
                entry["reasoning"] = reasoning
            clean.append(entry)

    # Ensure conversation ends on an assistant message.
    while clean and clean[-1].get("role") != "assistant":
        clean.pop()
    return clean


def parse_args(argv: Sequence[str] | None = None) -> argparse.Namespace:
    p = argparse.ArgumentParser(description="Collect verified multi-turn DevOps SFT trajectories")
    p.add_argument("--provider", required=True, choices=["openai", "meta", "nebius"])
    p.add_argument("--model", required=True)
    p.add_argument(
        "--tasks-root",
        default=DEFAULT_TASKS_ROOT,
        help="Directory containing Terminal-Bench task folders (or set TB21_TASKS_ROOT)",
    )
    p.add_argument("--tasks", default=",".join(DEFAULT_DISJOINT_TRAIN_TASKS))
    p.add_argument("--max-rounds", type=int, default=14)
    p.add_argument("--max-usd", type=float, default=0.50)
    p.add_argument("--enable-thinking", action="store_true", help="Capture concise per-turn reasoning traces")
    p.add_argument("--max-reasoning-chars", type=int, default=1500, help="Concise Law-4 cap per thinking turn")
    p.add_argument("--env-file", default=str(REPO_ROOT / ".env.external"))
    p.add_argument("--output-jsonl", required=True)
    return p.parse_args(argv)


def main(argv: Sequence[str] | None = None) -> int:
    args = parse_args(argv)
    tasks = [t.strip() for t in args.tasks.split(",") if t.strip()]
    overlap = set(tasks) & HELD_OUT_EVAL_TASKS
    if overlap:
        sys.stderr.write(f"error: refusing contaminated held-out eval tasks: {sorted(overlap)}\n")
        return 2

    key_map = {
        "openai": "OPENAI_API_KEY",
        "meta": "MUSE_API_KEY",
        "nebius": "NEBIUS_TOKEN_FACTOR_API_KEY",
    }
    key_name = key_map[args.provider]
    api_key = load_secret(Path(args.env_file), key_name)
    if not api_key:
        sys.stderr.write(f"error: missing {key_name}\n")
        return 2

    tasks_root = Path(args.tasks_root).expanduser() if args.tasks_root else None
    if tasks_root is None or not tasks_root.is_dir():
        sys.stderr.write(
            "error: --tasks-root (or TB21_TASKS_ROOT) must point to an existing Terminal-Bench tasks directory\n"
        )
        return 2

    in_rate, out_rate = PRICING_USD_PER_1M.get(args.model, (1.0, 4.0))
    out_path = Path(args.output_jsonl)
    out_path.parent.mkdir(parents=True, exist_ok=True)

    spent_usd = 0.0
    saved = 0
    attempted = 0
    with out_path.open("a", encoding="utf-8") as fh:
        for task_id in tasks:
            if args.max_usd > 0 and spent_usd >= args.max_usd:
                sys.stderr.write(
                    f"[{args.model}] BUDGET HALT before {task_id} (${spent_usd:.4f} >= ${args.max_usd:.2f})\n"
                )
                break
            # Skip tasks whose image failed to build.
            img_check = subprocess.run(
                ["docker", "image", "inspect", f"tb21-{task_id}:latest"],
                capture_output=True,
                check=False,
            )
            if img_check.returncode != 0:
                sys.stderr.write(f"[{args.model}] SKIP {task_id} (image not built)\n")
                continue

            attempted += 1
            task_dir = tasks_root / task_id
            instruction = (task_dir / "instruction.md").read_text(encoding="utf-8")
            cid = subprocess.check_output(
                ["docker", "run", "-d", "--rm", f"tb21-{task_id}:latest", "sleep", "900"],
                text=True,
            ).strip()
            t0 = time.monotonic()
            passed = False
            pt = ct = 0
            msgs: list[dict[str, Any]] = []
            err_msg = ""
            try:
                if args.provider == "openai":
                    msgs, pt, ct = collect_openai_responses(cid, api_key, args.model, instruction, args.max_rounds)
                elif args.provider == "nebius":
                    msgs, pt, ct = collect_openai_compat_chat(
                        "https://api.tokenfactory.nebius.com/v1/chat/completions",
                        cid,
                        api_key,
                        args.model,
                        instruction,
                        args.max_rounds,
                        capture_reasoning=args.enable_thinking,
                    )
                else:
                    msgs, pt, ct = collect_meta_chat(cid, api_key, args.model, instruction, args.max_rounds)
                passed, _ = verify_task(task_dir, cid)
            except Exception as exc:  # noqa: BLE001
                err_msg = f"{type(exc).__name__}: {exc}"
            finally:
                subprocess.run(["docker", "rm", "-f", cid], capture_output=True, check=False)

            cost = (pt / 1_000_000.0) * in_rate + (ct / 1_000_000.0) * out_rate
            spent_usd += cost
            dt = time.monotonic() - t0

            if passed:
                norm_msgs = normalize_sft_messages(
                    msgs,
                    enable_thinking=args.enable_thinking,
                    max_reasoning_chars=args.max_reasoning_chars,
                )
                asst_turns = [m for m in norm_msgs if m.get("role") == "assistant"]
                n_reason = sum(1 for m in asst_turns if m.get("reasoning"))
                # Gemma 4's Renderer handles occasional empty-thought turns natively
                # (<|channel>thought<channel|>), so require majority reasoning coverage
                # rather than discarding a verified 15-turn solve for one brief turn.
                has_reasoning = (n_reason * 2 >= len(asst_turns) and n_reason > 0) if args.enable_thinking else True
                if len(norm_msgs) >= 3 and has_reasoning:
                    row = {
                        "messages": norm_msgs,
                        "tools": SFT_TOOLS,
                        "enable_thinking": bool(args.enable_thinking),
                    }
                    fh.write(json.dumps(row, ensure_ascii=False) + "\n")
                    fh.flush()
                    saved += 1
                elif args.enable_thinking and not has_reasoning:
                    err_msg = (err_msg + " " if err_msg else "") + f"low_reasoning_turns({n_reason}/{len(asst_turns)})"
            sys.stderr.write(
                f"[{args.model}] {task_id:30s}: PASS={str(passed):5s} turns={len(msgs):2d} "
                f"cost=${cost:.4f} cum=${spent_usd:.4f} {dt:5.1f}s"
                + (f" ERR={err_msg[:70]}" if err_msg else "")
                + "\n"
            )
            sys.stderr.flush()

    sys.stdout.write(
        json.dumps(
            {
                "model": args.model,
                "attempted": attempted,
                "verified_saved": saved,
                "spent_usd": round(spent_usd, 6),
                "output_jsonl": str(out_path),
            },
            indent=2,
        )
        + "\n"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
