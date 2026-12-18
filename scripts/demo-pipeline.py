#!/usr/bin/env python3
# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Automated guided demo video pipeline for Zero Trust Paper Company and ztd.

Generates smooth, release-ready HD (1600x960 @ 30fps) demonstration videos for
zerotrustdata.io by combining:
  1. Branded Zero Trust Paper Company episode intro card (Chromium HTML -> MP4)
  2. Live Office Hub Web UI ("before" state from paper.py /ui/, Chromium -> MP4)
  3. Live governed terminal walkthrough recorded via VHS against a real ztd Gateway
     and Operator, with smooth typing speed and deliberate reading pauses
  4. Live Office Hub Web UI ("after" state reflecting actual SQLite mutations/blocks)
  5. Branded outro card with verified ztd version and audit chain head
  6. Smooth ffmpeg xfade crossfades, H.264 yuv420p +faststart encoding, poster PNG,
     and SHA-256 demos-manifest.json.

Progress and diagnostics write to sys.stderr; machine-readable manifest JSON writes
to sys.stdout when --json is passed (INV-PY-CLI-02).
"""

from __future__ import annotations

import argparse
from collections.abc import Sequence
from dataclasses import asdict, dataclass
from datetime import datetime, timezone
import hashlib
from html import escape
import json
import math
import os
from pathlib import Path
import re
import selectors
import shlex
import shutil
import signal
import socket
import stat
import subprocess
import sys
import tempfile
import time
from typing import Any, TypedDict
from urllib.error import URLError
from urllib.parse import urlencode, urlsplit
from urllib.request import HTTPRedirectHandler, ProxyHandler, Request as HTTPRequest, build_opener

REPO_ROOT = Path(__file__).resolve().parent.parent
DEFAULT_SCENARIOS_PATH = REPO_ROOT / "demos" / "vhs-scenarios.json"
DEFAULT_OUTPUT_ROOT = REPO_ROOT / "build" / "demos"
PAPER_SCRIPT = REPO_ROOT / "demos" / "zero-trust-paper-company" / "paper.py"
PAPER_ZTD_APP_DIR = REPO_ROOT / "demos" / "zero-trust-paper-company" / "ztd-app"
BROWSER_RECORDER_SCRIPT = REPO_ROOT / "scripts" / "demo-browser-record.mjs"
DEFAULT_SEED_DATE = "2026-12-17"
MAX_HTTP_BYTES = 2 * 1024 * 1024
# sun_path holds 104 bytes on macOS/BSD and 108 bytes on Linux (including NUL).
UNIX_SOCK_PATH_MAX = 103
_ANSI_OSC_RE = re.compile(r"\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)")
_ANSI_CSI_RE = re.compile(r"\x1b\[[0-?]*[ -/]*[@-~]")
_ANSI_ESC_RE = re.compile(r"\x1b[@-Z\\-_]")
_C0_CONTROL_RE = re.compile(r"[\x00-\x08\x0b-\x1f\x7f]")


class DemoManifest(TypedDict):
    schema_version: int
    ztd_version: str
    generated_at_utc: str
    company: str
    episode_count: int
    episodes: list[dict[str, Any]]


class _NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req: Any, fp: Any, code: int, msg: str, headers: Any, newurl: str) -> None:
        return None


@dataclass(frozen=True)
class PacingConfig:
    typing_speed_ms: int = 36
    framerate: int = 30
    width: int = 1600
    height: int = 960
    intro_card_seconds: float = 3.5
    ui_intro_seconds: float = 4.5
    ui_outro_seconds: float = 3.5
    outro_card_seconds: float = 3.0
    crossfade_seconds: float = 0.6
    post_command_pause_seconds: float = 2.8
    post_highlight_pause_seconds: float = 4.0
    tui_pause_seconds: float = 4.5


@dataclass(frozen=True)
class ReleaseStep:
    label: str
    explain: str
    kind: str
    cmd: str = ""
    pause_after: float = 3.5
    expect_exit: str | int = 0


@dataclass(frozen=True)
class DocLink:
    label: str
    href: str


@dataclass(frozen=True)
class ScenarioSpec:
    id: str
    episode: int
    theme: str
    short_theme: str
    tagline: str
    category: str
    audience: tuple[str, ...]
    persona: str
    role: str
    department: str
    domain: str
    office_note: str
    differentiator: str
    title: str
    prompt: str
    ui_view: str
    ui_focus: str
    ui_banner: str
    ui_after_banner: str
    shows: str
    release_steps: tuple[ReleaseStep, ...]
    doc_links: tuple[DocLink, ...]
    interactive_ui: bool = False


@dataclass(frozen=True)
class EpisodeArtifact:
    id: str
    episode: int
    theme: str
    short_theme: str
    tagline: str
    category: str
    audience: list[str]
    persona: str
    role: str
    department: str
    office_note: str
    differentiator: str
    shows: str
    video: str
    video_sha256: str
    video_bytes: int
    poster: str
    poster_sha256: str
    duration_seconds: float
    ztd_version: str
    audit_verified_from_seq: int
    audit_head_seq: int | None
    audit_head_hash: str | None
    receipt_count: int
    doc_links: list[dict[str, str]]
    commands: list[str]


def _log(msg: str) -> None:
    print(f"==> {msg}", file=sys.stderr, flush=True)


def _sanitize_terminal_text(text: str) -> str:
    """Strip untrusted ANSI/OSC/C0 control sequences before emitting terminal text (INV-PY-SEC-06)."""
    cleaned = _ANSI_OSC_RE.sub("", text)
    cleaned = _ANSI_CSI_RE.sub("", cleaned)
    cleaned = _ANSI_ESC_RE.sub("", cleaned)
    cleaned = _C0_CONTROL_RE.sub("", cleaned)
    return cleaned


def _read_repo_version() -> str:
    version_file = REPO_ROOT / "VERSION"
    if version_file.is_file():
        val = version_file.read_text(encoding="utf-8").strip()
        if val:
            return val
    return "v0.0.0"


def _write_text_atomic(path: Path, content: str) -> None:
    tmp = path.with_name(f".{path.name}.tmp.{os.getpid()}")
    try:
        tmp.write_text(content, encoding="utf-8")
        os.replace(tmp, path)
    except Exception:
        if tmp.exists():
            try:
                tmp.unlink()
            except OSError:
                pass
        raise


def _copy_file_atomic(src: Path, dst: Path) -> None:
    tmp = dst.with_name(f".{dst.name}.tmp.{os.getpid()}")
    try:
        shutil.copyfile(src, tmp)
        os.replace(tmp, dst)
    except Exception:
        if tmp.exists():
            try:
                tmp.unlink()
            except OSError:
                pass
        raise


def validate_loopback_http_url(url: str) -> str:
    parsed = urlsplit(url)
    if parsed.scheme != "http" or parsed.hostname not in ("127.0.0.1", "localhost"):
        raise ValueError(f"Expected loopback http URL, got: {url!r}")
    if parsed.username is not None or parsed.password is not None or "@" in parsed.netloc:
        raise ValueError("URL must not contain embedded userinfo")
    return url


def _http_get_text(url: str, timeout: float = 5.0) -> str:
    validate_loopback_http_url(url)
    opener = build_opener(ProxyHandler({}), _NoRedirect())
    req = HTTPRequest(url, method="GET")
    with opener.open(req, timeout=timeout) as resp:
        data = resp.read(MAX_HTTP_BYTES + 1)
        if len(data) > MAX_HTTP_BYTES:
            raise ValueError(f"Response from {url} exceeded {MAX_HTTP_BYTES} bytes")
        return data.decode("utf-8")


def _validate_safe_rmtree(target: Path, protected: Sequence[Path]) -> Path:
    resolved = target.resolve()
    home = Path.home().resolve()
    cwd = Path.cwd().resolve()
    if resolved in (Path("/"), home, cwd, REPO_ROOT.resolve()):
        raise ValueError(f"Refusing to remove protected path: {resolved}")
    for p in protected:
        rp = p.resolve()
        if resolved == rp or rp.is_relative_to(resolved) or resolved.is_relative_to(rp):
            raise ValueError(f"Refusing to remove path overlapping {rp}: {resolved}")
    return resolved


def _require_finite_positive(name: str, value: Any, minimum: float = 0.0, maximum: float = 600.0) -> float:
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        raise ValueError(f"Invalid {name}: expected number, got {type(value).__name__}")
    fval = float(value)
    if not math.isfinite(fval) or fval < minimum or fval > maximum:
        raise ValueError(f"Invalid {name}: {fval} (expected [{minimum}, {maximum}])")
    return fval


def load_catalog(path: Path) -> tuple[PacingConfig, list[ScenarioSpec]]:
    raw = json.loads(path.read_text(encoding="utf-8"))
    if not isinstance(raw, dict):
        raise ValueError(f"{path}: top-level JSON must be an object")
    pacing_val = raw.get("pacing")
    if pacing_val is None:
        pacing_raw: dict[str, Any] = {}
    elif isinstance(pacing_val, dict):
        pacing_raw = pacing_val
    else:
        raise ValueError(f"{path}: pacing must be an object")
    pacing = PacingConfig(
        typing_speed_ms=int(_require_finite_positive("typing_speed_ms", pacing_raw.get("typing_speed_ms", 36), 5, 250)),
        framerate=int(_require_finite_positive("framerate", pacing_raw.get("framerate", 30), 15, 60)),
        width=int(_require_finite_positive("width", pacing_raw.get("width", 1600), 640, 3840)),
        height=int(_require_finite_positive("height", pacing_raw.get("height", 960), 360, 2160)),
        intro_card_seconds=_require_finite_positive("intro_card_seconds", pacing_raw.get("intro_card_seconds", 3.5), 0.5, 20.0),
        ui_intro_seconds=_require_finite_positive("ui_intro_seconds", pacing_raw.get("ui_intro_seconds", 4.5), 0.5, 20.0),
        ui_outro_seconds=_require_finite_positive("ui_outro_seconds", pacing_raw.get("ui_outro_seconds", 3.5), 0.5, 20.0),
        outro_card_seconds=_require_finite_positive("outro_card_seconds", pacing_raw.get("outro_card_seconds", 3.0), 0.5, 20.0),
        crossfade_seconds=_require_finite_positive("crossfade_seconds", pacing_raw.get("crossfade_seconds", 0.6), 0.0, 2.0),
        post_command_pause_seconds=_require_finite_positive("post_command_pause_seconds", pacing_raw.get("post_command_pause_seconds", 2.8), 0.2, 20.0),
        post_highlight_pause_seconds=_require_finite_positive("post_highlight_pause_seconds", pacing_raw.get("post_highlight_pause_seconds", 4.0), 0.2, 20.0),
        tui_pause_seconds=_require_finite_positive("tui_pause_seconds", pacing_raw.get("tui_pause_seconds", 4.5), 0.5, 20.0),
    )
    items = raw.get("scenarios")
    if not isinstance(items, list) or not items:
        raise ValueError(f"{path}: scenarios must be a non-empty array")
    scenarios: list[ScenarioSpec] = []
    seen_ids: set[str] = set()
    seen_episodes: set[int] = set()
    for idx, item in enumerate(items, 1):
        if not isinstance(item, dict):
            raise ValueError(f"{path}: scenario #{idx} must be an object")
        sid = str(item.get("id") or "").strip()
        if not re.fullmatch(r"[a-z0-9][a-z0-9-]{1,63}", sid):
            raise ValueError(f"{path}: invalid scenario id {sid!r}")
        if sid in seen_ids:
            raise ValueError(f"{path}: duplicate scenario id {sid!r}")
        seen_ids.add(sid)
        ep_raw = item.get("episode", idx)
        if isinstance(ep_raw, bool) or not isinstance(ep_raw, int) or ep_raw < 1:
            raise ValueError(f"{path}: scenario {sid} has invalid episode number {ep_raw!r}")
        if ep_raw in seen_episodes:
            raise ValueError(f"{path}: duplicate episode number {ep_raw}")
        seen_episodes.add(ep_raw)
        steps_raw = item.get("release_steps")
        if not isinstance(steps_raw, list) or not steps_raw:
            raise ValueError(f"{path}: scenario {sid} missing non-empty release_steps")
        steps: list[ReleaseStep] = []
        for s_idx, s in enumerate(steps_raw, 1):
            if not isinstance(s, dict):
                raise ValueError(f"{path}: scenario {sid} step #{s_idx} must be an object")
            kind = str(s.get("kind") or "").strip()
            if kind not in ("operator_run", "ztd_cmd", "shell", "audit_proof", "audit_proof_and_tui"):
                raise ValueError(f"{path}: scenario {sid} step #{s_idx} unknown kind {kind!r}")
            pause = _require_finite_positive(
                f"{sid}.step[{s_idx}].pause_after",
                s.get("pause_after", pacing.post_command_pause_seconds),
                0.5,
                20.0,
            )
            steps.append(
                ReleaseStep(
                    label=str(s.get("label") or f"Step {s_idx}"),
                    explain=str(s.get("explain") or ""),
                    kind=kind,
                    cmd=str(s.get("cmd") or ""),
                    pause_after=pause,
                    expect_exit=s.get("expect_exit", 0),
                )
            )
        docs_val = item.get("doc_links")
        if docs_val is None:
            docs_raw: list[Any] = []
        elif isinstance(docs_val, list):
            docs_raw = docs_val
        else:
            raise ValueError(f"{path}: scenario {sid} doc_links must be a list")
        docs_list: list[DocLink] = []
        for d in docs_raw:
            if not isinstance(d, dict) or not isinstance(d.get("label"), str) or not isinstance(d.get("href"), str):
                raise ValueError(f"{path}: scenario {sid} has malformed doc_link entry")
            href = d["href"].strip()
            if not href.startswith("https://"):
                raise ValueError(f"{path}: scenario {sid} doc_link href must use https://: {href!r}")
            docs_list.append(DocLink(label=d["label"].strip(), href=href))
        docs = tuple(docs_list)
        audience_val = item.get("audience")
        if audience_val is None:
            audience_raw: list[Any] = []
        elif isinstance(audience_val, list):
            audience_raw = audience_val
        else:
            raise ValueError(f"{path}: scenario {sid} audience must be a list")
        if any(not isinstance(a, str) for a in audience_raw):
            raise ValueError(f"{path}: scenario {sid} audience entries must be strings")
        scenarios.append(
            ScenarioSpec(
                id=sid,
                episode=ep_raw,
                theme=str(item.get("theme") or item.get("title") or sid),
                short_theme=str(item.get("short_theme") or item.get("theme") or sid),
                tagline=str(item.get("tagline") or ""),
                category=str(item.get("category") or "security"),
                audience=tuple(str(a) for a in audience_raw if isinstance(a, str)),
                persona=str(item.get("persona") or ""),
                role=str(item.get("role") or ""),
                department=str(item.get("department") or item.get("domain") or ""),
                domain=str(item.get("domain") or ""),
                office_note=str(item.get("office_note") or ""),
                differentiator=str(item.get("differentiator") or ""),
                title=str(item.get("title") or sid),
                prompt=str(item.get("prompt") or ""),
                ui_view=str(item.get("ui_view") or "overview"),
                ui_focus=str(item.get("ui_focus") or ""),
                ui_banner=str(item.get("ui_banner") or item.get("title") or sid),
                ui_after_banner=str(item.get("ui_after_banner") or "Governed & Verified"),
                shows=str(item.get("shows") or ""),
                release_steps=tuple(steps),
                doc_links=docs,
                interactive_ui=bool(item.get("interactive_ui", False)),
            )
        )
    return pacing, scenarios


def _pick_free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return int(s.getsockname()[1])


def _run_cmd(
    argv: list[str],
    *,
    cwd: Path | None = None,
    env: dict[str, str] | None = None,
    check: bool = True,
    capture: bool = True,
    timeout: float = 180.0,
) -> subprocess.CompletedProcess[str]:
    _log(f"$ {shlex.join(argv)}")
    proc = subprocess.run(
        argv,
        cwd=str(cwd) if cwd else None,
        env=env,
        check=False,
        capture_output=capture,
        text=True,
        timeout=timeout,
    )
    if check and proc.returncode != 0:
        detail = (proc.stderr or proc.stdout or "").strip()
        if detail:
            tail = "\n".join(detail.splitlines()[-12:])
            raise RuntimeError(f"Command failed (exit {proc.returncode}): {shlex.join(argv)}\n{tail}")
        raise RuntimeError(f"Command failed (exit {proc.returncode}): {shlex.join(argv)}")
    return proc


def _sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()


def _detect_browser() -> str | None:
    for candidate in (
        os.environ.get("ZTD_DEMO_BROWSER"),
        os.environ.get("ROD_BROWSER_BIN"),
        shutil.which("chromium"),
        shutil.which("chromium-browser"),
        shutil.which("google-chrome"),
        shutil.which("chrome"),
    ):
        if candidate and Path(candidate).is_file():
            return candidate
    return None


def _needs_vhs_no_sandbox() -> bool:
    if os.environ.get("VHS_NO_SANDBOX", "").lower() in ("1", "true", "yes"):
        return True
    p = Path("/proc/sys/kernel/apparmor_restrict_unprivileged_userns")
    try:
        return p.exists() and p.read_text(encoding="utf-8").strip() == "1"
    except OSError:
        return False


def render_intro_card_html(scenario: ScenarioSpec, total: int, ztd_version: str) -> str:
    return f"""<!doctype html>
<html lang="en"><head><meta charset="utf-8"><style>
*{{box-sizing:border-box}}
html{{margin:0;padding:0;width:1600px;height:960px;overflow:hidden}}
body{{margin:0;width:1600px;height:960px;overflow:hidden;
  background:radial-gradient(circle at 82% 20%,rgba(0,240,255,.16),transparent 45%),
             radial-gradient(circle at 18% 82%,rgba(182,255,59,.12),transparent 45%),
             linear-gradient(135deg,#050811 0%,#0c1324 100%);
  color:#eaf1fc;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,"DejaVu Sans",sans-serif;
  display:flex;flex-direction:column;justify-content:space-between;padding:64px 80px;}}
.mono{{font-family:"DejaVu Sans Mono",ui-monospace,monospace}}
.top{{display:flex;justify-content:space-between;align-items:center}}
.brand{{display:flex;align-items:center;gap:16px}}
.mark{{width:52px;height:52px;border-radius:10px;background:#f6f1e6;color:#080c16;font-weight:800;font-size:18px;display:grid;place-items:center;box-shadow:0 0 0 2px #00f0ff}}
.brand-txt strong{{display:block;font-size:18px;letter-spacing:.1em;text-transform:uppercase}}
.brand-txt span{{display:block;font-size:13px;color:#8fa3c2;margin-top:3px}}
.chips{{display:flex;gap:12px}}
.chip{{font:600 13px/1 "DejaVu Sans Mono",monospace;letter-spacing:.12em;text-transform:uppercase;padding:10px 14px;border-radius:999px;border:1px solid rgba(0,240,255,.4);color:#00f0ff;background:rgba(0,240,255,.08)}}
.chip.acid{{border-color:rgba(182,255,59,.45);color:#b6ff3b;background:rgba(182,255,59,.08)}}
.mid{{max-width:1320px}}
.ep{{font:600 15px/1 "DejaVu Sans Mono",monospace;letter-spacing:.22em;text-transform:uppercase;color:#b6ff3b;margin-bottom:20px}}
h1{{margin:0;font-size:62px;line-height:1.08;letter-spacing:-.01em;color:#ffffff}}
.tagline{{margin:20px 0 0;font-size:26px;color:#00f0ff;font-weight:600}}
.persona-box{{margin-top:36px;padding:24px 28px;border-radius:12px;border:1px solid rgba(255,255,255,.12);background:rgba(11,17,31,.82);display:flex;gap:24px;align-items:flex-start}}
.avatar{{flex:none;padding:12px 16px;border-radius:8px;background:rgba(0,240,255,.10);border:1px solid rgba(0,240,255,.35);color:#00f0ff;font:700 14px/1.3 "DejaVu Sans Mono",monospace;text-transform:uppercase}}
.persona-copy strong{{display:block;font-size:19px;color:#f6f1e6;margin-bottom:6px}}
.persona-copy p{{margin:0;font-size:18px;line-height:1.5;color:#b8c7de}}
.bot{{border-top:1px solid rgba(255,255,255,.10);padding-top:24px;display:flex;justify-content:space-between;align-items:flex-end;gap:40px}}
.diff{{font-size:16px;line-height:1.5;color:#93a6c4;max-width:960px}}
.diff b{{color:#e9f1fc}}
.url{{font:600 16px/1 "DejaVu Sans Mono",monospace;color:#00f0ff;white-space:nowrap;flex:none}}
</style></head><body>
  <div class="top">
    <div class="brand">
      <div class="mark">ZTP</div>
      <div class="brand-txt"><strong>Zero Trust Paper Company</strong><span>Real ztd Post-Quantum Governance · Live Recording</span></div>
    </div>
    <div class="chips">
      <span class="chip">ztd {escape(ztd_version)}</span>
      <span class="chip acid">{escape(scenario.department)}</span>
    </div>
  </div>
  <div class="mid">
    <div class="ep">EPISODE {scenario.episode:02d} OF {total:02d} · {escape(scenario.short_theme)}</div>
    <h1>{escape(scenario.theme)}</h1>
    <div class="tagline">{escape(scenario.tagline)}</div>
    <div class="persona-box">
      <div class="avatar">{escape(scenario.persona)}<br>{escape(scenario.role)}</div>
      <div class="persona-copy">
        <strong>Today at the Office (2026 → 2027)</strong>
        <p>“{escape(scenario.office_note)}”</p>
      </div>
    </div>
  </div>
  <div class="bot">
    <div class="diff"><b>Why ztd is different:</b> {escape(scenario.differentiator)}</div>
    <div class="url">zerotrustdata.io/demos</div>
  </div>
</body></html>"""


def render_outro_card_html(scenario: ScenarioSpec, ztd_version: str, audit_seq: int | None, audit_hash: str | None) -> str:
    seq_txt = f"seq={audit_seq} · {audit_hash[:16]}…" if (audit_seq is not None and audit_hash) else "verified locally"
    return f"""<!doctype html>
<html lang="en"><head><meta charset="utf-8"><style>
*{{box-sizing:border-box}}
html{{margin:0;padding:0;width:1600px;height:960px;overflow:hidden}}
body{{margin:0;width:1600px;height:960px;overflow:hidden;
  background:radial-gradient(circle at 50% 35%,rgba(182,255,59,.14),transparent 52%),
             radial-gradient(circle at 80% 80%,rgba(0,240,255,.12),transparent 45%),
             #060913;
  color:#eaf1fc;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,"DejaVu Sans",sans-serif;
  display:flex;flex-direction:column;justify-content:center;align-items:center;text-align:center;padding:80px;}}
.eyebrow{{font:600 14px/1 "DejaVu Sans Mono",monospace;letter-spacing:.24em;text-transform:uppercase;color:#b6ff3b;margin-bottom:24px}}
h1{{margin:0;font-size:66px;line-height:1.08;max-width:1100px}}
h1 span{{color:#00f0ff}}
p{{margin:24px 0 0;font-size:22px;color:#9eb0cc;max-width:900px;line-height:1.5}}
.proof{{margin-top:44px;display:flex;gap:16px;flex-wrap:wrap;justify-content:center}}
.pill{{font:600 14px/1 "DejaVu Sans Mono",monospace;padding:12px 18px;border-radius:8px;border:1px solid rgba(0,240,255,.35);background:rgba(12,18,32,.88);color:#e9f1fc}}
.pill b{{color:#b6ff3b}}
.cta{{margin-top:46px;font:700 22px/1 "DejaVu Sans Mono",monospace;color:#00f0ff;letter-spacing:.06em}}
</style></head><body>
  <div class="eyebrow">EPISODE {scenario.episode:02d} VERIFIED · ZERO TRUST PAPER COMPANY</div>
  <h1>A model can ask.<br><span>The host decides.</span></h1>
  <p>{escape(scenario.short_theme)} — recorded live against real <b>ztd {escape(ztd_version)}</b> governance with zero simulated receipts.</p>
  <div class="proof">
    <div class="pill"><b>STATUS</b> · Audit chain OK</div>
    <div class="pill"><b>HEAD</b> · {escape(seq_txt)}</div>
    <div class="pill"><b>CRYPTO</b> · FIPS 203 ML-KEM + FIPS 204 ML-DSA-65</div>
  </div>
  <div class="cta">zerotrustdata.io · curl -fsSL https://zerotrustdata.io/start.sh | sh</div>
</body></html>"""


def _capture_html_png(browser: str, html_doc: str, html_path: Path, png_path: Path, width: int, height: int) -> None:
    html_path.write_text(html_doc, encoding="utf-8")
    _capture_url_png(browser, html_path.resolve().as_uri(), png_path, width, height)


def _capture_url_png(browser: str, url: str, png_path: Path, width: int, height: int) -> None:
    argv = [
        browser,
        "--headless=new",
        "--no-sandbox",
        "--disable-gpu",
        "--hide-scrollbars",
        f"--window-size={width},{height}",
        f"--screenshot={png_path}",
        url,
    ]
    _run_cmd(argv, check=True, timeout=30.0)
    if not png_path.is_file() or png_path.stat().st_size == 0:
        raise RuntimeError(f"Browser screenshot missing or empty: {png_path}")


def _still_to_clip(
    png_path: Path,
    out_mp4: Path,
    duration: float,
    pacing: PacingConfig,
) -> None:
    """Turn a crisp PNG into a steady, pixel-sharp 30fps MP4 clip with no zoom or motion."""
    vf = (
        f"scale={pacing.width}:{pacing.height}:force_original_aspect_ratio=decrease,"
        f"pad={pacing.width}:{pacing.height}:(ow-iw)/2:(oh-ih)/2:color=#070b14,"
        f"fps={pacing.framerate},format=yuv420p,setsar=1"
    )
    argv = [
        "ffmpeg",
        "-y",
        "-loglevel",
        "error",
        "-loop",
        "1",
        "-framerate",
        str(pacing.framerate),
        "-i",
        str(png_path),
        "-vf",
        vf,
        "-t",
        f"{duration:.3f}",
        "-c:v",
        "libx264",
        "-preset",
        "medium",
        "-crf",
        "19",
        "-pix_fmt",
        "yuv420p",
        str(out_mp4),
    ]
    _run_cmd(argv, check=True, timeout=60.0)


def _probe_duration(video_path: Path) -> float:
    proc = _run_cmd(
        [
            "ffprobe",
            "-v",
            "error",
            "-show_entries",
            "format=duration",
            "-of",
            "default=noprint_wrappers=1:nokey=1",
            str(video_path),
        ],
        check=True,
        timeout=20.0,
    )
    val = float(proc.stdout.strip())
    return _require_finite_positive("video duration", val, 0.1, 3600.0)


def _normalize_clip(in_mp4: Path, out_mp4: Path, pacing: PacingConfig) -> float:
    vf = (
        f"scale={pacing.width}:{pacing.height}:force_original_aspect_ratio=decrease,"
        f"pad={pacing.width}:{pacing.height}:(ow-iw)/2:(oh-ih)/2:color=#070b14,"
        f"fps={pacing.framerate},format=yuv420p,setsar=1"
    )
    _run_cmd(
        [
            "ffmpeg",
            "-y",
            "-loglevel",
            "error",
            "-i",
            str(in_mp4),
            "-vf",
            vf,
            "-c:v",
            "libx264",
            "-preset",
            "medium",
            "-crf",
            "20",
            "-pix_fmt",
            "yuv420p",
            str(out_mp4),
        ],
        check=True,
        timeout=120.0,
    )
    return _probe_duration(out_mp4)


def composite_clips_with_xfade(clips: Sequence[Path], out_mp4: Path, pacing: PacingConfig) -> float:
    if not clips:
        raise ValueError("No clips to composite")
    if len(clips) == 1:
        _copy_file_atomic(clips[0], out_mp4)
        return _probe_duration(out_mp4)
    durations = [_probe_duration(c) for c in clips]
    fade = min(pacing.crossfade_seconds, min(durations) * 0.35)
    inputs: list[str] = []
    for c in clips:
        inputs.extend(["-i", str(c)])
    filter_parts: list[str] = []
    for i in range(len(clips)):
        filter_parts.append(f"[{i}:v]settb=AVTB,fps={pacing.framerate},format=yuv420p[v{i}]")
    if fade <= 0.0:
        concat_inputs = "".join(f"[v{i}]" for i in range(len(clips)))
        filter_parts.append(f"{concat_inputs}concat=n={len(clips)}:v=1:a=0[vout]")
    else:
        prev = "v0"
        offset = durations[0] - fade
        for i in range(1, len(clips)):
            nxt = f"xf{i}" if i < len(clips) - 1 else "vout"
            filter_parts.append(f"[{prev}][v{i}]xfade=transition=fade:duration={fade:.3f}:offset={max(0.1, offset):.3f}[{nxt}]")
            prev = nxt
            offset += durations[i] - fade
    tmp_out = out_mp4.with_suffix(".tmp.mp4")
    try:
        _run_cmd(
            [
                "ffmpeg",
                "-y",
                "-loglevel",
                "error",
                *inputs,
                "-filter_complex",
                ";".join(filter_parts),
                "-map",
                "[vout]",
                "-c:v",
                "libx264",
                "-profile:v",
                "high",
                "-level:v",
                "4.2",
                "-preset",
                "medium",
                "-crf",
                "20",
                "-pix_fmt",
                "yuv420p",
                "-movflags",
                "+faststart",
                str(tmp_out),
            ],
            check=True,
            timeout=180.0,
        )
        os.replace(tmp_out, out_mp4)
    except Exception:
        if tmp_out.exists():
            try:
                tmp_out.unlink()
            except OSError:
                pass
        raise
    return _probe_duration(out_mp4)


def _format_step_command(step: ReleaseStep, paper_url: str, repo_root: Path) -> str:
    """Format a readable, real shell command for the VHS terminal."""
    paper_rel = "demos/zero-trust-paper-company/paper.py"
    raw = step.cmd
    if step.kind == "operator_run":
        # Operator executes from its own directory; use $PAPER so the command stays crisp on screen.
        expanded = raw.replace(paper_rel, "$PAPER")
        if "paper.py" in raw and "--url" not in raw:
            expanded = f"{expanded} --url {paper_url}"
        if "requests/" in expanded:
            expanded = expanded.replace("demos/zero-trust-paper-company/requests/", "$REPO/demos/zero-trust-paper-company/requests/")
        return f'ztd operator run "$OP_SESSION" --cmd "{expanded}"'
    return raw


def build_guided_tape(
    scenario: ScenarioSpec,
    pacing: PacingConfig,
    out_dir: Path,
    paper_url: str,
    from_seq: int,
    op_session: str,
    ztd_version: str,
) -> tuple[str, list[str]]:
    """Build a smoothly paced VHS tape with deliberate pauses and crisp step banners."""
    commands_shown: list[str] = []
    lines: list[str] = [
        f'# Guided VHS tape for Episode {scenario.episode:02d}: {scenario.id}',
        f'Output "{out_dir / "terminal.mp4"}"',
        f'Output "{out_dir / "terminal.txt"}"',
        "",
        'Set Shell "bash"',
        'Set FontFamily "DejaVu Sans Mono"',
        "Set FontSize 17",
        f"Set Width {pacing.width}",
        f"Set Height {pacing.height}",
        f"Set Framerate {pacing.framerate}",
        "Set Padding 28",
        "Set Margin 24",
        'Set MarginFill "#070b14"',
        "Set WindowBar Colorful",
        "Set BorderRadius 12",
        f"Set TypingSpeed {pacing.typing_speed_ms}ms",
        "Set CursorBlink true",
        'Set Theme "Catppuccin Mocha"',
        "",
        "Hide",
        'Type "export PS1=\'$ \'; set +H"',
        "Enter",
        f'Type "export REPO={shlex.quote(str(REPO_ROOT))} PAPER={shlex.quote(str(PAPER_SCRIPT))} EP_DIR={shlex.quote(str(out_dir.resolve()))} OP_SESSION={shlex.quote(op_session)} FROM_SEQ={from_seq}"',
        "Enter",
        "Sleep 300ms",
    ]

    for idx, step in enumerate(scenario.release_steps, 1):
        pause_ms = int(round(step.pause_after * 1000))
        card_file = out_dir / f"step-{idx}.txt"
        card_file.write_text(
            _render_step_card_ansi(
                f"EP {scenario.episode:02d} · {scenario.persona} ({scenario.department})",
                step.label,
                step.explain,
                ztd_version,
            ),
            encoding="utf-8",
        )
        lines.extend([
            "Hide" if idx > 1 else "",
            f'Type "clear && cat {shlex.quote(str(card_file))}"',
            "Enter",
            "Sleep 250ms",
            "Show",
            "Sleep 1100ms",
        ])

        if step.kind in ("operator_run", "ztd_cmd", "shell"):
            cmd = _format_step_command(step, paper_url, REPO_ROOT)
            commands_shown.append(cmd)
            lines.extend([
                f"Type `{cmd}`",
                "Sleep 900ms",
                "Enter",
                "Wait+Line@60s /^\\$$/",
                f"Sleep {pause_ms}ms",
            ])
        elif step.kind == "audit_proof":
            c1 = 'ztd audit event-receipts --session "$OP_SESSION" | head -n 9'
            c2 = 'ztd audit verify --from-seq "$FROM_SEQ"'
            commands_shown.extend([c1, c2])
            lines.extend([
                f"Type `{c1}`",
                "Sleep 850ms",
                "Enter",
                "Wait+Line@30s /^\\$$/",
                "Sleep 3200ms",
                f"Type `{c2}`",
                "Sleep 850ms",
                "Enter",
                "Wait+Line@45s /^\\$$/",
                f"Sleep {pause_ms}ms",
            ])
        elif step.kind == "audit_proof_and_tui":
            c1 = 'ztd audit verify --from-seq "$FROM_SEQ"'
            c2 = "ztd tui"
            commands_shown.extend([c1, c2])
            lines.extend([
                f"Type `{c1}`",
                "Sleep 850ms",
                "Enter",
                "Wait+Line@45s /^\\$$/",
                "Sleep 3000ms",
                f"Type `{c2}`",
                "Sleep 800ms",
                "Enter",
                f"Sleep {int(round(pacing.tui_pause_seconds * 1000))}ms",
                'Type "5"',
                f"Sleep {int(round(pacing.tui_pause_seconds * 1000))}ms",
                'Type "q"',
                "Sleep 900ms",
            ])

    return "\n".join(ln for ln in lines if ln != "") + "\n", commands_shown


def _render_step_card_ansi(eyebrow: str, title: str, explain: str, ver: str) -> str:
    cyan, acid, bold, dim, reset = "\033[36m", "\033[32m", "\033[1m", "\033[2m", "\033[0m"
    bar = "─" * 78
    safe_eyebrow = _sanitize_terminal_text(eyebrow)
    safe_title = _sanitize_terminal_text(title)
    safe_explain = _sanitize_terminal_text(explain)
    safe_ver = _sanitize_terminal_text(ver)
    parts = [
        f"{dim}{bar}{reset}",
        f"  {cyan}{bold}◆ {safe_eyebrow}{reset}  {dim}· ztd {safe_ver}{reset}",
        f"  {acid}{bold}{safe_title}{reset}",
    ]
    if safe_explain:
        parts.append(f"  {dim}{safe_explain}{reset}")
    parts.append(f"{dim}{bar}{reset}\n")
    return "\n".join(parts) + "\n"


def _write_ztd_wrapper(bin_dir: Path, ztd_bin: Path, runtime_cwd: Path, port: int | None) -> None:
    wrapper = bin_dir / "ztd"
    port_args = f" --port {port}" if port else ""
    wrapper.write_text(
        f"""#!/usr/bin/env bash
set -euo pipefail
cd {shlex.quote(str(runtime_cwd))}
exec {shlex.quote(str(ztd_bin))}{port_args} "$@"
""",
        encoding="utf-8",
    )
    wrapper.chmod(0o755)


@dataclass(frozen=True)
class EphemeralSSHAgent:
    pid: int | None
    sock_path: Path
    sock_dir: Path | None = None


class IsolatedGateway:
    """Manages an isolated, self-contained ztd Gateway for deterministic release recordings."""

    def __init__(self, ztd_bin: Path, work_dir: Path) -> None:
        self.ztd_bin = ztd_bin
        self.work_dir = work_dir
        self.port = _pick_free_port()
        self.agent: EphemeralSSHAgent | None = None
        self.env = os.environ.copy()
        self.started = False

    def start(self) -> None:
        self.work_dir.mkdir(parents=True, exist_ok=True)
        # Always use a dedicated ephemeral ssh-agent on Linux so isolated demo runs
        # never touch the user's real keyring or depend on an ambient SSH_AUTH_SOCK.
        if sys.platform.startswith("linux"):
            self._start_ephemeral_ssh_agent()
        _log(f"starting isolated ztd Gateway on https://127.0.0.1:{self.port} (posture=doctrine)")
        _run_cmd(
            [
                str(self.ztd_bin),
                "gw",
                "start",
                "--capabilities",
                "data",
                "--posture",
                "doctrine",
                "--https-port",
                str(self.port),
                "--eval-explorer=false",
                "--accept-unrecoverable",
            ],
            cwd=self.work_dir,
            env=self.env,
            check=True,
            timeout=60.0,
        )
        self.started = True
        _log("enrolling CLI identity on isolated Gateway")
        _run_cmd(
            [str(self.ztd_bin), "login", "--port", str(self.port)],
            cwd=self.work_dir,
            env=self.env,
            check=True,
            timeout=30.0,
        )

    def _start_ephemeral_ssh_agent(self) -> None:
        self.agent = _start_ephemeral_ssh_agent(self.work_dir, self.env, "demo_ephemeral_ed25519")

    def stop(self) -> None:
        if self.started:
            try:
                _run_cmd(
                    [str(self.ztd_bin), "gw", "stop"],
                    cwd=self.work_dir,
                    env=self.env,
                    check=False,
                    timeout=30.0,
                )
            except (OSError, subprocess.SubprocessError):
                pass
            self.started = False
        _stop_ephemeral_ssh_agent(self.agent)
        self.agent = None


def _allocate_ssh_agent_socket(work_dir: Path) -> tuple[Path, Path | None]:
    """Return a Unix domain socket path that fits within sockaddr_un.sun_path.

    Prefers work_dir/ssh-agent.sock when it fits; otherwise creates an owner-only
    (0700) directory under XDG_RUNTIME_DIR or the system temp directory so deep
    workspace or episode paths never hit the 104/108-byte sun_path limit.
    """
    direct = work_dir.resolve() / "ssh-agent.sock"
    if len(os.fsencode(str(direct))) <= UNIX_SOCK_PATH_MAX:
        return direct, None

    candidates: list[Path] = []
    xdg = os.environ.get("XDG_RUNTIME_DIR", "").strip()
    if xdg:
        xdg_path = Path(xdg)
        if xdg_path.is_absolute():
            try:
                st = xdg_path.lstat()
            except OSError:
                st = None
            if (
                st is not None
                and stat.S_ISDIR(st.st_mode)
                and (not hasattr(os, "geteuid") or st.st_uid == os.geteuid())
                and (stat.S_IMODE(st.st_mode) & 0o077) == 0
            ):
                candidates.append(xdg_path)

    for fallback in (Path(tempfile.gettempdir()), Path("/tmp")):
        if fallback not in candidates:
            candidates.append(fallback)

    for base in candidates:
        if not base.is_dir():
            continue
        # Reserve space for "/ztd-ssh-XXXXXXXX/a.sock" (24 bytes) before creating a dir.
        if len(os.fsencode(str(base))) + 24 > UNIX_SOCK_PATH_MAX:
            continue
        try:
            sock_dir = Path(tempfile.mkdtemp(prefix="ztd-ssh-", dir=str(base)))
        except OSError:
            continue
        sock = sock_dir / "a.sock"
        if len(os.fsencode(str(sock))) <= UNIX_SOCK_PATH_MAX:
            return sock, sock_dir
        try:
            sock_dir.rmdir()
        except OSError:
            pass

    raise RuntimeError(
        f"Unable to allocate Unix socket path within {UNIX_SOCK_PATH_MAX} bytes for ssh-agent (work_dir={work_dir})"
    )


def _start_ephemeral_ssh_agent(work_dir: Path, env: dict[str, str], key_name: str) -> EphemeralSSHAgent:
    sock, sock_dir = _allocate_ssh_agent_socket(work_dir)
    key = work_dir / key_name
    for stale in (sock, key, key.with_suffix(".pub")):
        if stale.exists():
            stale.unlink()
    agent_pid: int | None = None
    ready = False
    try:
        proc = _run_cmd(["ssh-agent", "-s", "-a", str(sock)], check=True, timeout=15.0)
        m = re.search(r"SSH_AGENT_PID=(\d+);", proc.stdout)
        agent_pid = int(m.group(1)) if m else None
        env["SSH_AUTH_SOCK"] = str(sock)
        env.pop("DBUS_SESSION_BUS_ADDRESS", None)
        _run_cmd(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", str(key)], check=True, timeout=15.0)
        _run_cmd(["ssh-add", str(key)], env=env, check=True, timeout=15.0)
        ready = True
    finally:
        if not ready:
            _stop_ephemeral_ssh_agent(EphemeralSSHAgent(pid=agent_pid, sock_path=sock, sock_dir=sock_dir))
    return EphemeralSSHAgent(pid=agent_pid, sock_path=sock, sock_dir=sock_dir)


def _stop_ephemeral_ssh_agent(agent: EphemeralSSHAgent | None) -> None:
    if agent is None:
        return
    if agent.pid is not None:
        try:
            os.kill(agent.pid, signal.SIGTERM)
        except OSError:
            pass
    try:
        agent.sock_path.unlink(missing_ok=True)
    except OSError:
        pass
    if agent.sock_dir is not None:
        try:
            agent.sock_dir.rmdir()
        except OSError:
            pass


class PaperCompanyServer:
    """Manages an isolated Zero Trust Paper Company HTTP server + Office Hub UI."""

    def __init__(self, state_dir: Path, port: int, seed_date: str = DEFAULT_SEED_DATE) -> None:
        self.state_dir = state_dir
        self.port = port
        self.seed_date = seed_date
        self.url = f"http://127.0.0.1:{port}"
        self.proc: subprocess.Popen[str] | None = None

    def reset_seed(self) -> None:
        db_file = self.state_dir / "company.sqlite3"
        if db_file.exists():
            _run_cmd(
                [
                    sys.executable,
                    str(PAPER_SCRIPT),
                    "reset",
                    "--state-dir",
                    str(self.state_dir),
                    "--as-of",
                    self.seed_date,
                    "--confirm",
                    "fictional-data",
                ],
                cwd=REPO_ROOT,
                check=True,
                timeout=20.0,
            )
        else:
            _run_cmd(
                [
                    sys.executable,
                    str(PAPER_SCRIPT),
                    "init",
                    "--state-dir",
                    str(self.state_dir),
                    "--as-of",
                    self.seed_date,
                ],
                cwd=REPO_ROOT,
                check=True,
                timeout=20.0,
            )

    def start(self, log_path: Path) -> None:
        self.reset_seed()
        with log_path.open("w", encoding="utf-8") as log_f:
            self.proc = subprocess.Popen(
                [
                    sys.executable,
                    str(PAPER_SCRIPT),
                    "serve",
                    "--state-dir",
                    str(self.state_dir),
                    "--port",
                    str(self.port),
                ],
                cwd=str(REPO_ROOT),
                stdout=log_f,
                stderr=subprocess.STDOUT,
                text=True,
            )
        deadline = time.monotonic() + 10.0
        while time.monotonic() < deadline:
            try:
                body = _http_get_text(f"{self.url}/health", timeout=2.0)
                if '"status": "ok"' in body or '"status":"ok"' in body:
                    return
            except (URLError, OSError, ValueError):
                time.sleep(0.2)
        self.stop()
        raise RuntimeError(f"Paper Company server failed to become healthy at {self.url}")

    def stop(self) -> None:
        if self.proc is not None:
            self.proc.terminate()
            try:
                self.proc.wait(timeout=5.0)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                try:
                    self.proc.wait(timeout=5.0)
                except subprocess.TimeoutExpired:
                    pass
            self.proc = None


def _get_embedded_session(ztd_bin: Path, runtime_cwd: Path, port: int | None, env: dict[str, str]) -> str:
    argv = [str(ztd_bin), "operator", "list", "--json"]
    if port:
        argv.extend(["--port", str(port)])
    proc = _run_cmd(argv, cwd=runtime_cwd, env=env, check=True, timeout=20.0)
    data = json.loads(proc.stdout)
    ops = data.get("operators") if isinstance(data, dict) else None
    if not isinstance(ops, list):
        raise RuntimeError("Invalid operator list response: missing operators array")
    for op in ops:
        if isinstance(op, dict) and op.get("operator_id") == "embedded-operator" and op.get("status") == "active":
            sid = str(op.get("operator_session_id") or "")
            if sid:
                return sid
    raise RuntimeError("No active embedded-operator session found")


def _audit_verify(ztd_bin: Path, runtime_cwd: Path, port: int | None, env: dict[str, str], from_seq: int | None = None) -> tuple[str, int | None, str | None]:
    argv = [str(ztd_bin), "audit", "verify"]
    if from_seq is not None:
        argv.extend(["--from-seq", str(from_seq)])
    if port:
        argv.extend(["--port", str(port)])
    proc = _run_cmd(argv, cwd=runtime_cwd, env=env, check=True, timeout=60.0)
    text = proc.stdout
    if "Audit chain OK" not in text:
        raise RuntimeError(f"ztd audit verify did not report Audit chain OK:\n{text}")
    m = re.search(r"Head:\s*seq=(\d+)\s+hash=([0-9a-f]+)", text)
    seq = int(m.group(1)) if m else None
    h = m.group(2) if m else None
    return text, seq, h


def _count_receipts_since(ztd_bin: Path, runtime_cwd: Path, port: int | None, env: dict[str, str], session_id: str, since_iso: str) -> int:
    argv = [str(ztd_bin), "audit", "event-receipts", "--session", session_id, "--json"]
    if port:
        argv.extend(["--port", str(port)])
    proc = _run_cmd(argv, cwd=runtime_cwd, env=env, check=False, timeout=20.0)
    if proc.returncode != 0:
        return 0
    try:
        data = json.loads(proc.stdout)
    except ValueError:
        return 0
    recs = data.get("event_receipts") if isinstance(data, dict) else []
    if not isinstance(recs, list):
        return 0
    return sum(1 for r in recs if isinstance(r, dict) and str(r.get("timestamp") or "") >= since_iso)


def _get_ztd_version(ztd_bin: Path) -> str:
    proc = _run_cmd([str(ztd_bin), "version"], cwd=REPO_ROOT, check=True, timeout=15.0)
    first = proc.stdout.splitlines()[0].strip() if proc.stdout else _read_repo_version()
    m = re.search(r"v\d+\.\d+\.\d+", first)
    return m.group(0) if m else first


def _record_interactive_ztd_ui(
    *,
    ztd_bin: Path,
    browser: str,
    paper: PaperCompanyServer,
    ep_dir: Path,
    pacing: PacingConfig,
) -> tuple[list[Path], Path]:
    """Record live WebAuthn passkey enrollment, L3 Notary approval, and audit verification.

    Spins up an isolated --posture ratify Gateway, installs the reference
    same-origin ztd-connected Paper Company UI under /apps/paper-co/, and drives
    headless Chromium with a real CDP CTAP2 virtual authenticator.
    """
    node_bin = shutil.which("node")
    if not node_bin:
        raise RuntimeError("node is required to record interactive ztd WebAuthn UI scenes")
    if not BROWSER_RECORDER_SCRIPT.is_file():
        raise RuntimeError(f"Missing browser recorder script: {BROWSER_RECORDER_SCRIPT}")
    if not PAPER_ZTD_APP_DIR.is_dir():
        raise RuntimeError(f"Missing ztd Paper Company UI app dir: {PAPER_ZTD_APP_DIR}")

    # Reset Paper Company so the live WebAuthn approval performs the real dispatch mutation.
    paper.stop()
    paper.start(ep_dir / "paper-ratify.log")

    ratify_root = ep_dir.parent / "_ratify_gw"
    if ratify_root.exists():
        safe = _validate_safe_rmtree(ratify_root, [REPO_ROOT / "demos", REPO_ROOT / "scripts"])
        shutil.rmtree(safe)
    ratify_root.mkdir(parents=True)
    beats_dir = ep_dir / "interactive-beats"
    beats_dir.mkdir(parents=True, exist_ok=True)

    gw_port = _pick_free_port()
    env = os.environ.copy()
    env["BROWSER"] = "/bin/true"
    agent: EphemeralSSHAgent | None = None
    login_proc: subprocess.Popen[str] | None = None
    gw_started = False

    try:
        if sys.platform.startswith("linux"):
            agent = _start_ephemeral_ssh_agent(ratify_root, env, "ephemeral_ed25519")

        _log(f"starting isolated ratify Gateway on https://localhost:{gw_port} for live WebAuthn UI recording")
        _run_cmd(
            [
                str(ztd_bin),
                "gw",
                "start",
                "--capabilities",
                "data",
                "--posture",
                "ratify",
                "--https-port",
                str(gw_port),
                "--passkey-rp-id",
                "localhost",
                "--passkey-rp-origin",
                f"https://localhost:{gw_port}",
                "--eval-explorer=false",
                "--accept-unrecoverable",
            ],
            cwd=ratify_root,
            env=env,
            check=True,
            timeout=60.0,
        )
        gw_started = True

        _run_cmd(
            [
                str(ztd_bin),
                "gw",
                "ui",
                "install",
                "paper-co",
                str(PAPER_ZTD_APP_DIR),
                "--gateway-url",
                f"https://localhost:{gw_port}",
            ],
            cwd=ratify_root,
            env=env,
            check=True,
            timeout=30.0,
        )

        login_proc = subprocess.Popen(
            [str(ztd_bin), "login", "web", "--no-system-trust", "--port", str(gw_port)],
            cwd=str(ratify_root),
            env=env,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            text=True,
        )
        token = ""
        deadline = time.monotonic() + 20.0
        if login_proc.stdout is not None:
            with selectors.DefaultSelector() as sel:
                sel.register(login_proc.stdout, selectors.EVENT_READ)
                while time.monotonic() < deadline and not token:
                    remaining = max(0.05, deadline - time.monotonic())
                    events = sel.select(timeout=min(0.25, remaining))
                    if not events:
                        if login_proc.poll() is not None:
                            break
                        continue
                    line = login_proc.stdout.readline()
                    if not line:
                        break
                    m = re.search(r"token=([A-Za-z0-9._~-]+)", line)
                    if m:
                        token = m.group(1)
                        break
            login_proc.stdout.close()
        if not token:
            raise RuntimeError("Failed to extract passkey enrollment token from ztd login web")

        mcp_payload = ratify_root / "mcp-call.jsonl"
        mcp_args = [
            str(PAPER_SCRIPT),
            "call",
            "POST",
            "/dispatch/routes/RTE-1003/load",
            "--url",
            paper.url,
            "--role",
            "ops",
            "--key",
            "demo-ratify-ui-load",
            "--data-file",
            str(REPO_ROOT / "demos" / "zero-trust-paper-company" / "requests" / "load-acorn.json"),
        ]
        mcp_payload.write_text(
            json.dumps({
                "jsonrpc": "2.0",
                "id": 1,
                "method": "initialize",
                "params": {
                    "protocolVersion": "2025-03-26",
                    "capabilities": {},
                    "clientInfo": {"name": "ztd-demo-agent", "version": "1.0"},
                },
            })
            + "\n"
            + json.dumps({
                "jsonrpc": "2.0",
                "id": 2,
                "method": "tools/call",
                "params": {
                    "name": "run_shell_command",
                    "arguments": {"command": "python3", "args": mcp_args},
                },
            })
            + "\n",
            encoding="utf-8",
        )
        app_qs = urlencode({
            "paper_url": paper.url,
            "view": "dispatch",
            "focus": "RTE-1003",
        })
        app_url = f"https://localhost:{gw_port}/apps/paper-co/?{app_qs}"
        recorder_env = env.copy()
        # Pass the one-time WebAuthn enrollment token out-of-band via environment
        # variable so it never appears in argv, stderr logs, or beats.json (INV-PY-SEC-03).
        recorder_env["ZTD_DEMO_ENROLL_TOKEN"] = token

        proc = _run_cmd(
            [
                node_bin,
                str(BROWSER_RECORDER_SCRIPT),
                "--url",
                app_url,
                "--out-dir",
                str(beats_dir),
                "--chromium",
                browser,
                "--width",
                str(pacing.width),
                "--height",
                str(pacing.height),
                "--trigger-argv",
                json.dumps([str(ztd_bin), "mcp", "stdio", "--port", str(gw_port)]),
                "--trigger-stdin",
                str(mcp_payload),
                "--trigger-cwd",
                str(ratify_root),
                "--expect-after-text",
                "On Hand: 230",
            ],
            cwd=REPO_ROOT,
            env=recorder_env,
            check=True,
            timeout=120.0,
        )
        out_lines = [ln for ln in proc.stdout.splitlines() if ln.strip()]
        if not out_lines:
            raise RuntimeError("Interactive browser recorder produced empty stdout")
        manifest = json.loads(out_lines[-1])
        beat_entries = manifest.get("beats") if isinstance(manifest, dict) else None
        if not isinstance(beat_entries, list) or not beat_entries:
            raise RuntimeError("Interactive browser recorder returned no beats")

        resolved_beats_dir = beats_dir.resolve()
        beat_clips: list[Path] = []
        poster_src: Path | None = None
        for idx, b in enumerate(beat_entries, 1):
            if not isinstance(b, dict) or not isinstance(b.get("path"), str):
                raise RuntimeError(f"Interactive browser recorder returned malformed beat #{idx}")
            b_png = Path(b["path"]).resolve()
            if not b_png.is_relative_to(resolved_beats_dir) or not b_png.is_file():
                raise RuntimeError(f"Interactive browser beat path escapes output directory: {b_png}")
            if poster_src is None or "pending-l3-approval" in b_png.name:
                poster_src = b_png
            b_dur = _require_finite_positive(f"beat[{idx}].duration", b.get("duration", 3.5), 0.5, 20.0)
            b_mp4 = ep_dir / f"act4-ui-beat-{idx:02d}.mp4"
            _still_to_clip(b_png, b_mp4, b_dur, pacing)
            beat_clips.append(b_mp4)
        assert poster_src is not None
        return beat_clips, poster_src
    finally:
        if login_proc is not None:
            if login_proc.stdout is not None and not login_proc.stdout.closed:
                login_proc.stdout.close()
            if login_proc.poll() is None:
                login_proc.terminate()
                try:
                    login_proc.wait(timeout=3.0)
                except subprocess.TimeoutExpired:
                    login_proc.kill()
                    try:
                        login_proc.wait(timeout=3.0)
                    except subprocess.TimeoutExpired:
                        pass
        if gw_started:
            try:
                _run_cmd([str(ztd_bin), "gw", "stop"], cwd=ratify_root, env=env, check=False, timeout=30.0)
            except (OSError, subprocess.SubprocessError):
                pass
        _stop_ephemeral_ssh_agent(agent)
        if ratify_root.exists():
            try:
                safe = _validate_safe_rmtree(ratify_root, [REPO_ROOT / "demos", REPO_ROOT / "scripts"])
                shutil.rmtree(safe)
            except (ValueError, OSError) as exc:
                _log(f"WARNING: failed to clean up ratify scratch dir {ratify_root}: {exc}")


def _record_episode(
    scenario: ScenarioSpec,
    total_episodes: int,
    pacing: PacingConfig,
    out_root: Path,
    ztd_bin: Path,
    runtime_cwd: Path,
    gw_port: int | None,
    gw_env: dict[str, str],
    paper: PaperCompanyServer,
    browser: str | None,
    ztd_version: str,
    skip_ui: bool,
    dry_run: bool,
) -> EpisodeArtifact:
    ep_dir = out_root / f"{scenario.episode:02d}-{scenario.id}"
    bin_dir = ep_dir / "bin"
    bin_dir.mkdir(parents=True, exist_ok=True)
    _write_ztd_wrapper(bin_dir, ztd_bin, runtime_cwd, gw_port)

    # Reset Paper Company to clean seed before each episode for identical deterministic state.
    if not dry_run:
        paper.stop()
        paper.start(ep_dir / "paper.log")

    op_session = "demo-dry-run-session"
    from_seq = 0
    if not dry_run:
        op_session = _get_embedded_session(ztd_bin, runtime_cwd, gw_port, gw_env)
        before_txt, seq_before, _ = _audit_verify(ztd_bin, runtime_cwd, gw_port, gw_env)
        (ep_dir / "audit-before.txt").write_text(before_txt, encoding="utf-8")
        from_seq = seq_before if seq_before is not None else 0

    tape_text, commands_shown = build_guided_tape(
        scenario=scenario,
        pacing=pacing,
        out_dir=ep_dir,
        paper_url=paper.url,
        from_seq=from_seq,
        op_session=op_session,
        ztd_version=ztd_version,
    )
    tape_path = ep_dir / "demo.tape"
    tape_path.write_text(tape_text, encoding="utf-8")

    intro_html = render_intro_card_html(scenario, total_episodes, ztd_version)
    (ep_dir / "intro-card.html").write_text(intro_html, encoding="utf-8")

    if dry_run:
        return EpisodeArtifact(
            id=scenario.id,
            episode=scenario.episode,
            theme=scenario.theme,
            short_theme=scenario.short_theme,
            tagline=scenario.tagline,
            category=scenario.category,
            audience=list(scenario.audience),
            persona=scenario.persona,
            role=scenario.role,
            department=scenario.department,
            office_note=scenario.office_note,
            differentiator=scenario.differentiator,
            shows=scenario.shows,
            video=f"{scenario.id}.mp4",
            video_sha256="dry-run",
            video_bytes=0,
            poster=f"{scenario.id}-poster.png",
            poster_sha256="dry-run",
            duration_seconds=0.0,
            ztd_version=ztd_version,
            audit_verified_from_seq=0,
            audit_head_seq=None,
            audit_head_hash=None,
            receipt_count=0,
            doc_links=[asdict(d) for d in scenario.doc_links],
            commands=commands_shown,
        )

    clips: list[Path] = []
    poster_path = ep_dir / "poster.png"
    use_ui = (not skip_ui) and (browser is not None)

    if use_ui and browser is not None:
        # Act 1: Intro Card
        intro_png = ep_dir / "intro-card.png"
        _capture_html_png(browser, intro_html, ep_dir / "intro-card.html", intro_png, pacing.width, pacing.height)
        intro_mp4 = ep_dir / "act1-intro.mp4"
        _still_to_clip(intro_png, intro_mp4, pacing.intro_card_seconds, pacing)
        clips.append(intro_mp4)

        # Act 2: Live Paper Company Office Hub UI (BEFORE state)
        before_qs = urlencode({
            "view": scenario.ui_view,
            "focus": scenario.ui_focus,
            "banner": scenario.ui_banner,
            "note": scenario.office_note,
            "phase": "BEFORE",
            "episode": f"{scenario.episode:02d}",
            "version": ztd_version,
        })
        ui_before_png = ep_dir / "ui-before.png"
        _capture_url_png(browser, f"{paper.url}/ui/?{before_qs}", ui_before_png, pacing.width, pacing.height)
        shutil.copyfile(ui_before_png, poster_path)
        ui_before_mp4 = ep_dir / "act2-ui-before.mp4"
        _still_to_clip(ui_before_png, ui_before_mp4, pacing.ui_intro_seconds, pacing)
        clips.append(ui_before_mp4)

    # Act 3: Live VHS Terminal Recording
    since_iso = datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S")
    vhs_env = gw_env.copy()
    vhs_env["PATH"] = f"{bin_dir}:{vhs_env.get('PATH', '')}"
    if _needs_vhs_no_sandbox():
        vhs_env["VHS_NO_SANDBOX"] = "true"
    _log(f"recording VHS terminal for episode {scenario.episode:02d} ({scenario.id})")
    vhs_proc = _run_cmd(["vhs", str(tape_path)], cwd=REPO_ROOT, env=vhs_env, check=False, timeout=240.0)
    (ep_dir / "vhs.log").write_text(vhs_proc.stdout + "\n" + vhs_proc.stderr, encoding="utf-8")
    if vhs_proc.returncode != 0:
        raise RuntimeError(f"VHS exited {vhs_proc.returncode} for {scenario.id} (see {ep_dir / 'vhs.log'})")
    raw_term_mp4 = ep_dir / "terminal.mp4"
    if not raw_term_mp4.is_file() or raw_term_mp4.stat().st_size == 0:
        raise RuntimeError(f"VHS failed to produce {raw_term_mp4} (see {ep_dir / 'vhs.log'})")
    norm_term_mp4 = ep_dir / "act3-terminal.mp4"
    _normalize_clip(raw_term_mp4, norm_term_mp4, pacing)
    clips.append(norm_term_mp4)

    # Verify audit chain after the live run
    after_txt, head_seq, head_hash = _audit_verify(ztd_bin, runtime_cwd, gw_port, gw_env, from_seq=from_seq)
    (ep_dir / "audit-after.txt").write_text(after_txt, encoding="utf-8")
    receipt_count = _count_receipts_since(ztd_bin, runtime_cwd, gw_port, gw_env, op_session, since_iso)

    if use_ui and browser is not None:
        if scenario.interactive_ui and shutil.which("node"):
            ui_clips, ui_poster = _record_interactive_ztd_ui(
                ztd_bin=ztd_bin,
                browser=browser,
                paper=paper,
                ep_dir=ep_dir,
                pacing=pacing,
            )
            shutil.copyfile(ui_poster, poster_path)
            clips.extend(ui_clips)
        else:
            # Act 4: Live Paper Company Office Hub UI (AFTER state — reflects real SQLite mutations!)
            after_qs = urlencode({
                "view": scenario.ui_view,
                "focus": scenario.ui_focus,
                "banner": scenario.ui_after_banner,
                "note": scenario.shows,
                "phase": "AFTER",
                "episode": f"{scenario.episode:02d}",
                "version": ztd_version,
            })
            ui_after_png = ep_dir / "ui-after.png"
            _capture_url_png(browser, f"{paper.url}/ui/?{after_qs}", ui_after_png, pacing.width, pacing.height)
            ui_after_mp4 = ep_dir / "act4-ui-after.mp4"
            _still_to_clip(ui_after_png, ui_after_mp4, pacing.ui_outro_seconds, pacing)
            clips.append(ui_after_mp4)

        # Act 5: Branded Outro Card with real verified audit head
        outro_html = render_outro_card_html(scenario, ztd_version, head_seq, head_hash)
        outro_png = ep_dir / "outro-card.png"
        _capture_html_png(browser, outro_html, ep_dir / "outro-card.html", outro_png, pacing.width, pacing.height)
        outro_mp4 = ep_dir / "act5-outro.mp4"
        _still_to_clip(outro_png, outro_mp4, pacing.outro_card_seconds, pacing)
        clips.append(outro_mp4)
    else:
        # Extract poster from terminal clip if UI was skipped
        _run_cmd(
            ["ffmpeg", "-y", "-loglevel", "error", "-ss", "2.0", "-i", str(norm_term_mp4), "-frames:v", "1", str(poster_path)],
            check=True,
            timeout=20.0,
        )

    final_mp4 = ep_dir / "demo.mp4"
    duration = composite_clips_with_xfade(clips, final_mp4, pacing)

    artifact = EpisodeArtifact(
        id=scenario.id,
        episode=scenario.episode,
        theme=scenario.theme,
        short_theme=scenario.short_theme,
        tagline=scenario.tagline,
        category=scenario.category,
        audience=list(scenario.audience),
        persona=scenario.persona,
        role=scenario.role,
        department=scenario.department,
        office_note=scenario.office_note,
        differentiator=scenario.differentiator,
        shows=scenario.shows,
        video=f"{scenario.id}.mp4",
        video_sha256=_sha256_file(final_mp4),
        video_bytes=final_mp4.stat().st_size,
        poster=f"{scenario.id}-poster.png",
        poster_sha256=_sha256_file(poster_path),
        duration_seconds=round(duration, 2),
        ztd_version=ztd_version,
        audit_verified_from_seq=from_seq,
        audit_head_seq=head_seq,
        audit_head_hash=head_hash,
        receipt_count=receipt_count,
        doc_links=[asdict(d) for d in scenario.doc_links],
        commands=commands_shown,
    )
    _write_text_atomic(ep_dir / "recording.json", json.dumps(asdict(artifact), indent=2) + "\n")
    return artifact


def _write_index_md(out_root: Path, ztd_version: str, artifacts: Sequence[EpisodeArtifact]) -> None:
    lines = [
        f"# Zero Trust Paper Company — Guided Demo Pipeline ({ztd_version})",
        "",
        "| Ep | Theme | Persona | Duration | Size | Receipts | Audit Head | Video |",
        "|---:|---|---|---:|---:|---:|---|---|",
    ]
    for a in artifacts:
        mb = a.video_bytes / (1024 * 1024)
        head = f"seq={a.audit_head_seq}" if a.audit_head_seq is not None else "dry-run"
        rel_video = f"{a.episode:02d}-{a.id}/demo.mp4"
        lines.append(
            f"| {a.episode:02d} | **{a.short_theme}** | {a.persona} ({a.department}) | {a.duration_seconds:.1f}s | {mb:.2f} MiB | {a.receipt_count} | `{head}` | [{a.id}.mp4]({rel_video}) |"
        )
    lines.append("")
    _write_text_atomic(out_root / "INDEX.md", "\n".join(lines))


def _stage_bundle(out_root: Path, stage_dir: Path, manifest: DemoManifest, artifacts: Sequence[EpisodeArtifact]) -> None:
    stage_dir.mkdir(parents=True, exist_ok=True)
    for a in artifacts:
        ep_dir = out_root / f"{a.episode:02d}-{a.id}"
        src_mp4 = ep_dir / "demo.mp4"
        src_png = ep_dir / "poster.png"
        if src_mp4.is_file():
            _copy_file_atomic(src_mp4, stage_dir / a.video)
        if src_png.is_file():
            _copy_file_atomic(src_png, stage_dir / a.poster)
    _write_text_atomic(stage_dir / "demos-manifest.json", json.dumps(manifest, indent=2) + "\n")


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description="Record the guided Zero Trust Paper Company demo videos for zerotrustdata.io.")
    parser.add_argument("--scenarios", type=Path, default=DEFAULT_SCENARIOS_PATH, help="Path to demos/vhs-scenarios.json")
    parser.add_argument("--only", default="", help="Comma- or space-separated scenario IDs to record (default: all)")
    parser.add_argument("--gateway", choices=("isolated", "live"), default="isolated", help="Start an isolated ephemeral Gateway (default, release-ready) or use the live repo Gateway")
    parser.add_argument("--ztd-bin", type=Path, default=REPO_ROOT / "ztd", help="Path to ztd binary")
    parser.add_argument("--output-dir", type=Path, default=None, help="Output directory (default: build/demos/guided-<timestamp>)")
    parser.add_argument("--stage-dir", type=Path, default=None, help="Optional flat directory to stage <id>.mp4, <id>-poster.png, and demos-manifest.json")
    parser.add_argument("--skip-ui", action="store_true", help="Record VHS terminal clips only (skip Chromium intro/UI/outro compositing)")
    parser.add_argument("--dry-run", action="store_true", help="Validate catalog and write tapes/HTML cards without starting Gateway or VHS")
    parser.add_argument("--json", action="store_true", help="Print final demos-manifest.json to stdout")
    return parser


def main(argv: Sequence[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)

    try:
        pacing, all_scenarios = load_catalog(args.scenarios)
    except (OSError, ValueError, json.JSONDecodeError) as exc:
        print(f"ERROR: failed to load catalog {args.scenarios}: {exc}", file=sys.stderr)
        return 2

    selected = all_scenarios
    if args.only.strip():
        wanted = [tok.strip() for tok in re.split(r"[\s,]+", args.only.strip()) if tok.strip()]
        by_id = {s.id: s for s in all_scenarios}
        missing = [w for w in wanted if w not in by_id]
        if missing:
            print(f"ERROR: unknown scenario id(s): {', '.join(missing)}", file=sys.stderr)
            return 2
        selected = [by_id[w] for w in wanted]

    if not args.dry_run:
        for tool in ("vhs", "ttyd", "ffmpeg", "ffprobe"):
            if shutil.which(tool) is None:
                print(f"ERROR: required tool {tool!r} not found on PATH", file=sys.stderr)
                return 2
        if not args.ztd_bin.is_file():
            print(f"ERROR: ztd binary not found at {args.ztd_bin}; run `make build-go` first", file=sys.stderr)
            return 2

    browser = None if args.skip_ui else _detect_browser()
    if not args.skip_ui and browser is None and not args.dry_run:
        _log("WARNING: no Chromium/Chrome binary found; falling back to terminal-only recording")

    stamp = datetime.now(timezone.utc).strftime("%Y%m%d-%H%M%S")
    out_root = (args.output_dir or (DEFAULT_OUTPUT_ROOT / f"guided-{stamp}")).resolve()
    out_root.mkdir(parents=True, exist_ok=True)

    ztd_version = _read_repo_version()
    if args.ztd_bin.is_file():
        try:
            ztd_version = _get_ztd_version(args.ztd_bin)
        except (OSError, RuntimeError, subprocess.SubprocessError):
            pass

    gw: IsolatedGateway | None = None
    runtime_cwd = REPO_ROOT
    gw_port: int | None = None
    gw_env = os.environ.copy()
    paper_state = out_root / "_paper_state"
    paper = PaperCompanyServer(paper_state, _pick_free_port())
    artifacts: list[EpisodeArtifact] = []

    try:
        if not args.dry_run:
            if args.gateway == "isolated":
                gw_work = out_root / "_gw_runtime"
                gw = IsolatedGateway(args.ztd_bin, gw_work)
                gw.start()
                runtime_cwd = gw_work
                gw_port = gw.port
                gw_env = gw.env
            else:
                st = _run_cmd([str(args.ztd_bin), "gw", "status"], cwd=REPO_ROOT, check=False, timeout=15.0)
                if "Gateway  online" not in st.stdout:
                    print("ERROR: --gateway live requested, but no Gateway is online in repo root", file=sys.stderr)
                    return 1

        for scenario in selected:
            _log(f"=== Episode {scenario.episode:02d}/{len(all_scenarios):02d}: {scenario.id} ({scenario.short_theme}) ===")
            art = _record_episode(
                scenario=scenario,
                total_episodes=len(all_scenarios),
                pacing=pacing,
                out_root=out_root,
                ztd_bin=args.ztd_bin,
                runtime_cwd=runtime_cwd,
                gw_port=gw_port,
                gw_env=gw_env,
                paper=paper,
                browser=browser,
                ztd_version=ztd_version,
                skip_ui=args.skip_ui,
                dry_run=args.dry_run,
            )
            artifacts.append(art)
    except KeyboardInterrupt:
        print("ERROR: demo pipeline interrupted", file=sys.stderr)
        return 1
    except (RuntimeError, ValueError, OSError, subprocess.SubprocessError) as exc:
        print(f"ERROR: demo pipeline failed: {exc}", file=sys.stderr)
        return 1
    finally:
        paper.stop()
        if gw is not None:
            gw.stop()
        for cleanup_dir in (paper_state, out_root / "_gw_runtime"):
            if cleanup_dir.exists():
                try:
                    safe = _validate_safe_rmtree(cleanup_dir, [REPO_ROOT / "demos", REPO_ROOT / "scripts"])
                    shutil.rmtree(safe)
                except (ValueError, OSError) as exc:
                    _log(f"WARNING: failed to clean up scratch dir {cleanup_dir}: {exc}")

    manifest: DemoManifest = {
        "schema_version": 1,
        "ztd_version": ztd_version,
        "generated_at_utc": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "company": "Zero Trust Paper Company",
        "episode_count": len(artifacts),
        "episodes": [asdict(a) for a in artifacts],
    }
    _write_text_atomic(out_root / "demos-manifest.json", json.dumps(manifest, indent=2) + "\n")
    _write_index_md(out_root, ztd_version, artifacts)
    if args.stage_dir is not None:
        _stage_bundle(out_root, args.stage_dir.resolve(), manifest, artifacts)
        _log(f"staged release demo bundle -> {args.stage_dir.resolve()}")

    _log(f"done: {len(artifacts)} episode(s) -> {out_root / 'INDEX.md'}")
    if args.json:
        try:
            print(json.dumps(manifest, indent=2), flush=True)
        except BrokenPipeError:
            return 0
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
