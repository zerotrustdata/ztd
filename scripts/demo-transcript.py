#!/usr/bin/env python3
# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.

"""Render a headless Claude Code session (--output-format stream-json) for a terminal video.

scripts/demo-record.sh pipes `ztd mcp agent run claude -- -p "<prompt>"` through
this filter. It reads the stream one line at a time and prints, as each event
arrives: the session header (model, MCP servers, governed tool count, whether
the client's own shell, file and web tools are off), every tool call with its
arguments, the tool result (exit code and the command's output, with Gateway
scrubbed values marked), and the answer. Lines that are not stream-json come
from the launcher, when its stderr is piped in too. Its "[ztd]" status lines are
highlighted. Its other lines before the session starts (identity and trust
details) are held back, and printed only if the session never starts. Later
ones are dimmed. The last line always starts with "■ session ended", even when
the client exits without a result.

    ztd mcp agent run claude -- -p "<prompt>" 2>&1 | python3 scripts/demo-transcript.py [--log stream.jsonl] [--calls-file calls]

--log also writes every input line, unchanged, to a file. --calls-file writes
the number of governed tool calls to a file when the stream ends.
"""

import argparse
import json
import re
import shlex
import shutil
import sys
import textwrap

DIM, BOLD, RESET = "\033[2m", "\033[1m", "\033[0m"
RED, GREEN, YELLOW, BLUE, MAGENTA, CYAN = (f"\033[{n}m" for n in (31, 32, 33, 34, 35, 36))

GOVERNED_PREFIX = "mcp__ztd__"
LAUNCHER_PREFIX = "[ztd] "
# Client-native tools that would reach the host or network outside the Gateway.
NATIVE_SIDE_CHANNELS = {"Bash", "Read", "Write", "Edit", "MultiEdit", "NotebookEdit", "Glob", "Grep",
                        "WebFetch", "WebSearch", "Task", "Agent"}
SCRUB_TOKEN = re.compile(r"\{\{UEI_[0-9a-f_]+\}\}")
SCRUBBED_FIELD = re.compile(r'"([^"]+)":\s*"\{\{UEI_[0-9a-f_]+\}\}"')
MAX_OUTPUT_LINES = 16


def width():
    return max(60, shutil.get_terminal_size((120, 40)).columns - 2)


def say(text=""):
    print(text, flush=True)


def wrap(text, indent, style=""):
    out = []
    for raw in text.splitlines() or [""]:
        bullet = re.match(r"^\s*[-*] ", raw)
        line = re.sub(r"^\s*[-*] ", "• ", raw) if bullet else re.sub(r"^#+\s*", "", raw)
        parts = textwrap.wrap(line, width() - len(indent), subsequent_indent="  " if bullet else "") or [""]
        out.extend(indent + style + markdown(p) + (RESET if style else "") for p in parts)
    return "\n".join(out)


def markdown(line):
    line = re.sub(r"\*\*(.+?)\*\*", BOLD + r"\1" + RESET, line)
    line = re.sub(r"`([^`]+)`", CYAN + r"\1" + RESET, line)
    return SCRUB_TOKEN.sub(lambda m: MAGENTA + m.group(0) + RESET, line)


def tool_args(name, args):
    if name == GOVERNED_PREFIX + "run_shell_command" and isinstance(args, dict) and "command" in args:
        return shlex.join([args["command"], *args.get("args", [])])
    return json.dumps(args, separators=(", ", ": "))


def pretty(text):
    try:
        return json.dumps(json.loads(text), indent=2)
    except ValueError:
        return text.rstrip("\n")


def block(text, indent, style=""):
    lines = text.splitlines()
    shown = lines[:MAX_OUTPUT_LINES]
    out = [indent + style + SCRUB_TOKEN.sub(lambda m: MAGENTA + m.group(0) + RESET + style, ln[:width() - len(indent)]) + RESET
           for ln in shown]
    if len(lines) > len(shown):
        out.append(f"{indent}{DIM}… {len(lines) - len(shown)} more lines{RESET}")
    return "\n".join(out)


class Transcript:
    def __init__(self):
        self.tool_calls = 0
        self.started = False
        self.held = []
        self.ended = False
        self.thinking = False
        self.client_tool_ids = set()

    def event(self, ev):
        kind = ev.get("type")
        if kind == "system" and ev.get("subtype") == "init":
            self.init(ev)
        elif kind == "assistant":
            for part in ev.get("message", {}).get("content", []):
                self.assistant(part)
        elif kind == "user":
            for part in ev.get("message", {}).get("content", []):
                if isinstance(part, dict) and part.get("type") == "tool_result":
                    self.tool_result(part)
        elif kind == "result":
            self.result(ev)

    def passthrough(self, line):
        if line.startswith(LAUNCHER_PREFIX):
            say(f"{GREEN}▪ ztd{RESET} {line[len(LAUNCHER_PREFIX):]}")
        elif not self.started:
            self.held.append(line)
        else:
            say(f"{DIM}{line}{RESET}")

    def init(self, ev):
        self.started = True
        self.held = []
        tools = ev.get("tools", [])
        governed = sum(1 for t in tools if t.startswith(GOVERNED_PREFIX))
        open_channels = sorted(NATIVE_SIDE_CHANNELS.intersection(tools))
        servers = ", ".join(f"{s.get('name')} {s.get('status')}" for s in ev.get("mcp_servers", [])) or "none"
        native = (f"{GREEN}client shell, file and web tools off{RESET}" if not open_channels
                  else f"{RED}client tools on: {', '.join(open_channels)}{RESET}")
        say()
        say(f"{BLUE}●{RESET} {BOLD}Claude Code{RESET} {DIM}·{RESET} {ev.get('model', '?')} {DIM}·{RESET} "
            f"MCP: {servers} {DIM}·{RESET} {governed} governed tools {DIM}·{RESET} {native}")

    def assistant(self, part):
        kind = part.get("type")
        if kind == "thinking":
            if not self.thinking:
                say(f"\n{DIM}  … thinking{RESET}")
            self.thinking = True
            return
        self.thinking = False
        if kind == "tool_use":
            name, args = part.get("name", "?"), part.get("input", {})
            if not name.startswith(GOVERNED_PREFIX):
                # The client's own bookkeeping, such as ToolSearch loading a
                # deferred ztd tool schema. A host side channel is red.
                self.client_tool_ids.add(part.get("id"))
                if name == "ToolSearch":
                    say(f"\n{DIM}  … loading tool schema: {args.get('query', '').replace('select:', '')}{RESET}")
                elif name in NATIVE_SIDE_CHANNELS:
                    say(f"\n{RED}▸ client › {name} (outside the Gateway){RESET}")
                    say(wrap(tool_args(name, args), "  ", RED))
                else:
                    say(f"\n{DIM}▸ client › {name} {tool_args(name, args)}{RESET}")
                return
            self.tool_calls += 1
            say(f"\n{YELLOW}▸{RESET} {GREEN}ztd ›{RESET} {BOLD}{name[len(GOVERNED_PREFIX):]}{RESET}")
            say(wrap(tool_args(name, args), "  ", CYAN))
        elif kind == "text" and part.get("text", "").strip():
            say(f"\n{MAGENTA}◆{RESET} {BOLD}answer{RESET}")
            say(wrap(part["text"].strip(), "  "))

    def tool_result(self, part):
        if part.get("tool_use_id") in self.client_tool_ids:
            return
        self.thinking = False
        content = part.get("content")
        if isinstance(content, list):
            text = "".join(c.get("text", "") for c in content if isinstance(c, dict))
        else:
            text = str(content or "")
        if part.get("is_error"):
            say(f"  {RED}└ refused{RESET}")
            say(block(text, "    ", RED))
            return
        try:
            res = json.loads(text)
        except ValueError:
            res = None
        if not isinstance(res, dict) or "exit_code" not in res:
            say(f"  {DIM}└{RESET}")
            say(block(pretty(text), "    "))
            self.scrubbed(text)
            return
        code = res.get("exit_code")
        colour = GREEN if code == 0 else RED
        timed_out = f" {RED}timed out{RESET}" if res.get("timed_out") else ""
        say(f"  {DIM}└{RESET} {colour}exit {code}{RESET}{timed_out}")
        if res.get("stdout", "").strip():
            say(block(pretty(res["stdout"]), "    "))
        if res.get("stderr", "").strip():
            say(block(res["stderr"].rstrip("\n"), "    ", RED))
        self.scrubbed(res.get("stdout", "") + res.get("stderr", ""))

    def scrubbed(self, text):
        fields = sorted(set(SCRUBBED_FIELD.findall(text)))
        tokens = len(SCRUB_TOKEN.findall(text))
        if not tokens:
            return
        what = ", ".join(fields) if fields else f"{tokens} value{'s' if tokens != 1 else ''}"
        say(f"  {MAGENTA}◇ scrubbed by the Gateway before the model saw it:{RESET} {what}")

    def result(self, ev):
        self.ended = True
        secs = ev.get("duration_ms", 0) / 1000
        calls = f"{self.tool_calls} governed tool call{'s' if self.tool_calls != 1 else ''}"
        turns = ev.get("num_turns", "?")
        status = "" if ev.get("subtype") == "success" and not ev.get("is_error") else f" {DIM}·{RESET} {RED}{ev.get('subtype', 'error')}{RESET}"
        say(f"\n{BLUE}■ session ended{RESET} {DIM}·{RESET} {calls} {DIM}·{RESET} {turns} turns {DIM}·{RESET} {secs:.1f}s{status}")

    def finish(self):
        for line in self.held:
            say(f"{DIM}{line}{RESET}")
        if not self.ended:
            say(f"\n{RED}■ session ended without a result{RESET} {DIM}·{RESET} {self.tool_calls} governed tool calls")


def main():
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--log", help="also write every input line, unchanged, to this file")
    parser.add_argument("--calls-file", help="write the number of governed tool calls to this file when the stream ends")
    args = parser.parse_args()
    log = open(args.log, "w", encoding="utf-8") if args.log else None
    view = Transcript()
    try:
        for line in iter(sys.stdin.readline, ""):
            if log:
                log.write(line)
                log.flush()
            try:
                ev = json.loads(line)
            except ValueError:
                ev = None
            if isinstance(ev, dict) and "type" in ev:
                view.event(ev)
            else:
                view.passthrough(line.rstrip("\n"))
    finally:
        view.finish()
        if log:
            log.close()
        if args.calls_file:
            with open(args.calls_file, "w", encoding="utf-8") as f:
                f.write(f"{view.tool_calls}\n")
    return 0


if __name__ == "__main__":
    sys.exit(main())
