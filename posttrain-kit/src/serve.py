# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Start and stop a local vLLM server, and talk to it."""

from __future__ import annotations

import json
import os
import signal
import socket
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from collections.abc import Iterator, Mapping, Sequence
from contextlib import contextmanager
from pathlib import Path
from typing import IO, Any

from src.adapter import ModelSpec

HOST = "127.0.0.1"
MAX_RESPONSE_BYTES = 64 * 1024 * 1024
START_TIMEOUT_S = 900.0


class ServerError(RuntimeError):
    """The server did not start, stopped, or refused a request."""


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args: Any, **kwargs: Any) -> None:
        return None


# No proxies and no redirects: this client only ever talks to the server started here.
_OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}), _NoRedirect)


def _validate_url(url: str) -> None:
    parsed = urllib.parse.urlsplit(url)
    if parsed.scheme not in ("http", "https") or not parsed.hostname or parsed.username or parsed.password:
        raise ServerError(f"refused URL {url!r}: expected http(s) with a host and no userinfo")


def request(url: str, payload: Mapping[str, Any] | None = None, timeout: float = 600.0) -> Any:
    """GET, or POST `payload` as JSON. Returns the decoded JSON body, or None for an empty one."""
    _validate_url(url)
    data = None if payload is None else json.dumps(payload).encode("utf-8")
    req = urllib.request.Request(url, data=data, headers={"Content-Type": "application/json"})
    try:
        with _OPENER.open(req, timeout=timeout) as response:
            body = response.read(MAX_RESPONSE_BYTES + 1)
    except urllib.error.HTTPError as err:
        with err:
            detail = err.read(4096).decode("utf-8", "replace")
        raise ServerError(f"{url}: HTTP {err.code}: {detail}") from err
    except (urllib.error.URLError, TimeoutError, ConnectionError) as err:
        raise ServerError(f"{url}: {err}") from err
    if len(body) > MAX_RESPONSE_BYTES:
        raise ServerError(f"{url}: response larger than {MAX_RESPONSE_BYTES} bytes")
    if not body.strip():
        return None
    try:
        return json.loads(body)
    except json.JSONDecodeError as err:
        raise ServerError(f"{url}: invalid JSON response: {err}") from err


def _free_port() -> int:
    with socket.socket() as sock:
        sock.bind((HOST, 0))
        return sock.getsockname()[1]


def _tail(log: IO[bytes], size: int = 3000) -> str:
    log.seek(0, os.SEEK_END)
    log.seek(max(0, log.tell() - size))
    return log.read().decode("utf-8", "replace")


@contextmanager
def vllm_server(spec: ModelSpec, log_path: Path, *, model: str | None = None, render_only: bool = False,
                extra_args: Sequence[str] = ()) -> Iterator[str]:
    """Run vLLM for `spec` and yield its base URL.

    `model` overrides the weights to serve (a merged checkpoint); the tokenizer and template still come
    from the pinned base repo. `render_only` starts the GPU-less `vllm launch render` server, which has
    the real request path up to the point where the engine would receive token IDs.
    """
    port = _free_port()
    command = [str(Path(sys.executable).with_name("vllm"))]
    command += ["launch", "render"] if render_only else ["serve"]
    # "string": vLLM otherwise guesses from the template and may hand it lists of text parts, which Gemma 4
    # renders with an extra space after the system text.
    command += [model or spec.source, "--tokenizer-mode", "hf", "--chat-template-content-format", "string",
                "--served-model-name", spec.name]
    if model is None:
        if spec.effective_revision is not None:
            command += ["--revision", spec.effective_revision]
    else:
        command += ["--tokenizer", spec.source]
        if spec.effective_revision is not None:
            command += ["--tokenizer-revision", spec.effective_revision]
    command += ["--host", HOST, "--port", str(port), *spec.serve_args, *extra_args]
    env = {**os.environ, "VLLM_NO_USAGE_STATS": "1", "DO_NOT_TRACK": "1", "HF_HUB_DISABLE_TELEMETRY": "1"}
    if render_only:
        env["VLLM_TARGET_DEVICE"] = "cpu"
    log_path.parent.mkdir(parents=True, exist_ok=True)
    with log_path.open("w+b") as log:
        process = subprocess.Popen(command, stdout=log, stderr=subprocess.STDOUT, env=env, start_new_session=True)
        try:
            _wait_until_healthy(process, f"http://{HOST}:{port}/health", log)
            yield f"http://{HOST}:{port}"
        finally:
            _stop(process)


def _wait_until_healthy(process: subprocess.Popen[bytes], url: str, log: IO[bytes]) -> None:
    deadline = time.monotonic() + START_TIMEOUT_S
    while time.monotonic() < deadline:
        if process.poll() is not None:
            raise ServerError(f"vLLM exited with code {process.returncode}:\n{_tail(log)}")
        try:
            request(url, timeout=2.0)
            return
        except ServerError:
            time.sleep(0.5)
    raise ServerError(f"vLLM was not healthy after {START_TIMEOUT_S:.0f} s:\n{_tail(log)}")


def _stop(process: subprocess.Popen[bytes]) -> None:
    """Stop the whole process group: vLLM starts workers of its own."""
    for sig, timeout in ((signal.SIGTERM, 30.0), (signal.SIGKILL, 10.0)):
        try:
            os.killpg(process.pid, sig)
        except ProcessLookupError:
            pass
        try:
            process.wait(timeout)
            return
        except subprocess.TimeoutExpired:
            continue
