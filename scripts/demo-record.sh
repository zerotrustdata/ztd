#!/usr/bin/env bash
# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.

# Record one governed Claude Code session as a video, unattended. Inside VHS
# (https://github.com/charmbracelet/vhs) it types a one-shot prompt into the real
# `ztd mcp agent run claude`, which runs against the Gateway already serving
# this repository's runtime root and the fictional Zero Trust Paper Company.
# scripts/demo-transcript.py renders the session: the tool calls, the governed
# results with Gateway-scrubbed values marked, and the answer. The video then
# shows the signed receipts, an audit chain check, and `ztd tui`. Nothing is
# simulated: the video is the terminal.
#
#   make vhs SCENARIO=priya-finance                   # a scenario from demos/vhs-scenarios.json
#   make vhs PROMPT="I am Priya in finance. Which invoice is past due?"
#   make vhs SCENARIO=priya-finance MODEL=sonnet      # Claude model alias or ID
#   make vhs-scenarios                                # every scenario (scripts/demo-scenarios.sh)
#   bash scripts/demo-record.sh "<prompt>"
#
# The scenario file supplies the title card, the prompt, an optional model, and
# the endpoints the brief names. Its top-level `brief` is appended to Claude's
# system prompt for every take. An explicit prompt replaces the scenario's.
#
# Needs: a Gateway already running from this repository root (`ztd gw start`;
# this script never starts or stops one), an enrolled CLI, vhs, ttyd, ffmpeg, a
# Chromium/Chrome for VHS (ROD_BROWSER_BIN chooses one), python3, and Claude
# Code signed in. claude is taken from CLAUDE_BIN, then PATH, then the newest
# VS Code extension's native binary.
#
# Claude runs headless with no settings, CLAUDE.md, memory, or session
# persistence, with only the ztd MCP tools allowed, and with the ztd tool
# schemas loaded up front (no ToolSearch step). `ztd mcp agent run` already
# disallows the client's own shell, file, and web tools.
#
# Output (default build/demos/<time>-<scenario|adhoc>/): demo.mp4, demo.txt
# (text frames), demo.tape, prompt.txt, brief.txt, stream.jsonl (the raw Claude
# Code event stream), receipts.json (this take's signed receipts),
# audit-verify-before.txt and audit-verify.txt, and recording.json, which binds
# the video's sha256 to the session, the receipts, and the audit chain head.
#
# Bash 3.2 compatible (macOS /bin/bash).

set -euo pipefail
shopt -u patsub_replacement 2>/dev/null || true # bash 5.2: keep "&" literal in the tape fill

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
PAPER="$REPO_ROOT/demos/zero-trust-paper-company/paper.py"
SCEN_FILE="$REPO_ROOT/demos/vhs-scenarios.json"
SCENARIO="${DEMO_SCENARIO:-}"
PROMPT="${1:-}"
TIMEOUT="${DEMO_AGENT_TIMEOUT:-180}"
ATTEMPTS="${DEMO_ATTEMPTS:-3}"
APP_ID="spiffe://ztd.local/app/claude"

die() { echo "ERROR: $*" >&2; exit 1; }
log() { echo "==> $*"; }

[ -n "$SCENARIO" ] || [ -n "$PROMPT" ] || die "usage: demo-record.sh \"<prompt>\"  or  DEMO_SCENARIO=<id> demo-record.sh  (ids: demos/vhs-scenarios.json)"
for tool in vhs ttyd ffmpeg python3; do
    command -v "$tool" >/dev/null 2>&1 || die "$tool is required on PATH (see demos/README.md)"
done
CLAUDE="${CLAUDE_BIN:-$(command -v claude || true)}"
if [ -z "$CLAUDE" ]; then
    CLAUDE="$(find "$HOME/.vscode-server/extensions" "$HOME/.vscode/extensions" -maxdepth 4 -type f -path '*/anthropic.claude-code-*/resources/native-binary/claude' 2>/dev/null | sort -V | tail -n 1 || true)"
fi
if [ -z "$CLAUDE" ] || [ ! -x "$CLAUDE" ]; then
    die "Claude Code not found: put claude on PATH or set CLAUDE_BIN"
fi

cd "$REPO_ROOT"
[ -x ./ztd ] || make build-go
gw_status="$(./ztd gw status 2>/dev/null || true)"
case "$gw_status" in
    *"Gateway  online"*) ;;
    *) die "no Gateway is running from $REPO_ROOT: start one with ztd gw start" ;;
esac

OUT="${DEMO_OUT:-$REPO_ROOT/build/demos}/${DEMO_NAME:-$(date +%Y%m%d-%H%M%S)-${SCENARIO:-adhoc}}"
mkdir -p "$OUT/bin"
OUT="$(cd "$OUT" && pwd)"

# prompt.txt, brief.txt, title card and model from the scenario file.
python3 - "$SCEN_FILE" "$SCENARIO" "$PROMPT" "$REPO_ROOT" "$OUT" "${DEMO_MODEL:-}" "${DEMO_TITLE:-}" <<'PY'
import json, os, sys
path, sid, prompt, repo, out, model, title = sys.argv[1:8]
spec = json.load(open(path))
scn = {}
if sid:
    scn = next((s for s in spec["scenarios"] if s["id"] == sid), None)
    if scn is None:
        sys.exit("unknown scenario: %s (see demos/vhs-scenarios.json)" % sid)
prompt = prompt or scn["prompt"]
title = title or scn.get("title") or "Zero Trust Paper Company: a governed Claude Code session"
brief = [line.replace("{repo}", repo) for line in spec["brief"]]
if scn.get("calls"):
    brief.append("Endpoints for this request: " + "; ".join(
        "%s %s as %s" % (c["method"], c["path"], c["role"]) for c in scn["calls"]) + ".")
def write(name, text):
    with open(os.path.join(out, name), "w", encoding="utf-8") as f:
        f.write(text)
write("prompt.txt", prompt + "\n")
write("brief.txt", "\n".join(brief) + "\n")
write("title.txt", title + "\n")
write("model.txt", (model or scn.get("model", "")) + "\n")
dim, bold, reset, purple, cyan = "\033[2m", "\033[1m", "\033[0m", "\033[35m", "\033[36m"
write("card.txt", "\n".join([
    "",
    "  %s◆ ZERO TRUST PAPER COMPANY%s %s· a fictional business, governed for real by ztd%s" % (purple + bold, reset, dim, reset),
    "",
    "  %s%s%s" % (bold, title, reset),
    "",
    "  %sClaude Code can ask. Only the ztd Gateway can act:%s" % (cyan, reset),
    "  %sit checks every tool call, runs it, scrubs sensitive values, and signs a receipt.%s" % (dim, reset),
    "", "",
]))
PY
MODEL="$(cat "$OUT/model.txt")"
TITLE="$(cat "$OUT/title.txt")"
PROMPT="$(cat "$OUT/prompt.txt")"
rm -f "$OUT/model.txt" "$OUT/title.txt"

# The commands the tape runs: the real ztd, Claude Code headless with the brief,
# and the transcript renderer, which also keeps the raw event stream.
ln -sf "$REPO_ROOT/ztd" "$OUT/bin/ztd"
{
    echo '#!/usr/bin/env bash'
    echo 'export CLAUDE_CODE_DISABLE_CLAUDE_MDS=1 CLAUDE_CODE_DISABLE_AUTO_MEMORY=1 ENABLE_TOOL_SEARCH=false'
    printf 'exec %q --append-system-prompt-file %q --output-format stream-json --verbose' "$CLAUDE" "$OUT/brief.txt"
    printf " --setting-sources '' --no-session-persistence --allowedTools mcp__ztd"
    [ -z "$MODEL" ] || printf ' --model %q' "$MODEL"
    echo ' "$@"'
} >"$OUT/bin/claude"
printf '#!/usr/bin/env bash\nexec python3 %q --log %q --calls-file %q\n' "$SCRIPT_DIR/demo-transcript.py" "$OUT/stream.jsonl" "$OUT/calls" >"$OUT/bin/transcript"
chmod +x "$OUT/bin/claude" "$OUT/bin/transcript"
export PATH="$OUT/bin:$PATH"

# The fictional company: reset to the opening dataset, then reuse the server
# that is already up or serve it for this recording.
paper_pid=""
cleanup() {
    status=$?
    [ -z "$paper_pid" ] || kill "$paper_pid" 2>/dev/null || true
    exit "$status"
}
trap cleanup EXIT
if [ -f "$REPO_ROOT/demos/zero-trust-paper-company/.demo-state/company.sqlite3" ]; then
    python3 "$PAPER" reset --confirm fictional-data >/dev/null
else
    python3 "$PAPER" init >/dev/null
fi
if ! python3 "$PAPER" call GET /health >/dev/null 2>&1; then
    python3 "$PAPER" serve >"$OUT/paper.log" 2>&1 &
    paper_pid=$!
    for _ in 1 2 3 4 5 6 7 8 9 10; do
        python3 "$PAPER" call GET /health >/dev/null 2>&1 && break
        sleep 1
    done
    python3 "$PAPER" call GET /health >/dev/null 2>&1 || die "paper company did not start (see $OUT/paper.log)"
fi

# Verify the whole chain off camera, so the on-camera check only has to cover
# what this recording added.
log "verifying the Gateway audit chain (off camera)"
ztd audit verify >"$OUT/audit-verify-before.txt" || die "audit verify failed (see $OUT/audit-verify-before.txt)"
FROM_SEQ="$(sed -n 's/^Head: seq=\([0-9][0-9]*\).*/\1/p' "$OUT/audit-verify-before.txt")"
[ -n "$FROM_SEQ" ] || die "no chain head in $OUT/audit-verify-before.txt"

# Type the prompt inline when the shell needs no escaping for it; otherwise
# read it from prompt.txt.
case "$PROMPT" in
    *[\"\$\`\\]*|*$'\n'*) quoted="\"\$(cat $OUT/prompt.txt)\"" ;;
    *) quoted="\"$PROMPT\"" ;;
esac
cmd="ztd mcp agent run claude -- -p $quoted 2>&1 | transcript"
tape="$(cat "$REPO_ROOT/demos/tapes/agent-run.tape")"
tape="${tape//\{\{OUT\}\}/$OUT}"
tape="${tape//\{\{TIMEOUT\}\}/$TIMEOUT}"
tape="${tape//\{\{FROM_SEQ\}\}/$FROM_SEQ}"
tape="${tape//\{\{APP_ID\}\}/$APP_ID}"
tape="${tape//\{\{CMD\}\}/$cmd}"
printf '%s\n' "$tape" >"$OUT/demo.tape"

# A take counts when the session finished, made at least one governed tool
# call, and left a signed receipt newer than the take's start. Whether the
# answer is any good is for the reviewer.
take_ok() {
    ztd audit event-receipts --app "$APP_ID" --json >"$OUT/receipts-all.json" 2>/dev/null || return 1
    python3 - "$OUT" "$1" <<'PY'
import json, os, sys
out, since = sys.argv[1:3]
events = [json.loads(l) for l in open(os.path.join(out, "stream.jsonl")) if l.startswith("{")]
used = any(p.get("type") == "tool_use" and p.get("name", "").startswith("mcp__ztd__")
           for e in events if e.get("type") == "assistant" for p in e["message"].get("content", []))
done = any(e.get("type") == "result" and not e.get("is_error") for e in events)
receipts = [r for r in json.load(open(os.path.join(out, "receipts-all.json")))["event_receipts"]
            if r.get("timestamp", "") >= since]
json.dump({"event_receipts": receipts}, open(os.path.join(out, "receipts.json"), "w"), indent=2)
sys.exit(0 if used and done and receipts else 1)
PY
}
attempt=1
while :; do
    since="$(date -u +%Y-%m-%dT%H:%M:%S)"
    rm -f "$OUT/demo.mp4" "$OUT/demo.txt" "$OUT/stream.jsonl" "$OUT/calls"
    log "recording attempt $attempt/$ATTEMPTS (agent timeout ${TIMEOUT}s) -> $OUT/demo.mp4"
    vhs "$OUT/demo.tape" >"$OUT/vhs.log" 2>&1 || true
    if grep -q "could not start browser" "$OUT/vhs.log"; then
        die "VHS could not start Chromium (see $OUT/vhs.log). On Ubuntu 24.04 and later its sandbox needs unprivileged user namespaces: sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0, or set VHS_NO_SANDBOX=true"
    fi
    [ -f "$OUT/demo.mp4" ] && [ -f "$OUT/stream.jsonl" ] && take_ok "$since" && break
    [ "$attempt" -lt "$ATTEMPTS" ] || die "no completed governed take after $attempt attempts (see $OUT/vhs.log and $OUT/stream.jsonl)"
    attempt=$((attempt + 1))
done
rm -f "$OUT/receipts-all.json" "$OUT/calls"

# Evidence: bind the video to the session, its receipts, and the audit chain.
ztd audit verify --from-seq "$FROM_SEQ" >"$OUT/audit-verify.txt"
grep -q 'Audit chain OK' "$OUT/audit-verify.txt" || die "audit verify did not report Audit chain OK"
if command -v sha256sum >/dev/null 2>&1; then sum="$(sha256sum "$OUT/demo.mp4")"; else sum="$(shasum -a 256 "$OUT/demo.mp4")"; fi
OUT="$OUT" SCENARIO="$SCENARIO" TITLE="$TITLE" ATTEMPTS="$attempt" FROM_SEQ="$FROM_SEQ" SUM="${sum%% *}" ZTD_VERSION="$(ztd --version 2>/dev/null | head -n 1)" python3 - <<'PY'
import json, os, re
out = os.environ["OUT"]
read = lambda name: open(os.path.join(out, name), encoding="utf-8").read()
events = [json.loads(l) for l in read("stream.jsonl").splitlines() if l.startswith("{")]
init = next((e for e in events if e.get("type") == "system" and e.get("subtype") == "init"), {})
result = next((e for e in events if e.get("type") == "result"), {})
uses = [{"tool": p["name"], "input": p.get("input")} for e in events if e.get("type") == "assistant"
        for p in e["message"].get("content", []) if p.get("type") == "tool_use"]
calls = [u for u in uses if u["tool"].startswith("mcp__ztd__")]
client_calls = [u for u in uses if not u["tool"].startswith("mcp__ztd__")]
head = re.search(r"Head: seq=(\d+) hash=([0-9a-f]+)", read("audit-verify.txt"))
receipts = json.loads(read("receipts.json"))["event_receipts"]
json.dump({
    "scenario": os.environ["SCENARIO"] or None,
    "title": os.environ["TITLE"],
    "prompt": read("prompt.txt").rstrip("\n"),
    "brief": read("brief.txt").rstrip("\n").splitlines(),
    "attempts": int(os.environ["ATTEMPTS"]),
    "client": "claude",
    "claude_code_version": init.get("claude_code_version"),
    "model": init.get("model"),
    "tool_calls": calls,
    "client_tool_calls": client_calls,
    "num_turns": result.get("num_turns"),
    "duration_ms": result.get("duration_ms"),
    "total_cost_usd": result.get("total_cost_usd"),
    "answer": result.get("result"),
    "ztd": os.environ["ZTD_VERSION"],
    "video": "demo.mp4",
    "video_sha256": os.environ["SUM"],
    "audit_verified_from_seq": int(os.environ["FROM_SEQ"]),
    "audit_head_seq": int(head.group(1)) if head else None,
    "audit_head_hash": head.group(2) if head else None,
    "receipt_transaction_ids": sorted({r["transaction_id"] for r in receipts}),
}, open(os.path.join(out, "recording.json"), "w"), indent=2)
PY
log "done: $OUT/demo.mp4 (sha256 ${sum%% *})"
