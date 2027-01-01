#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.12"
# dependencies = [
#   "daytona[v0-sdk]>=2.0.0",
# ]
# ///
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0

"""Provision, enroll, inspect, and tear down Daytona-hosted outbound ztd Operators.

Operators run inside isolated Daytona cloud sandboxes (CPU for Data Operators,
GPU for Inference Operators) and connect strictly outbound over PQ mTLS to the
configured ztd Gateway (for example gateway.example.com:8443).
"""

from __future__ import annotations

import argparse
import json
import math
import os
import re
import shlex
import subprocess
import sys
import time
from collections.abc import Sequence
from dataclasses import asdict, dataclass
from pathlib import Path
from typing import Any
from urllib.parse import urlsplit

MANAGED_LABEL_KEY = "managed-by"
MANAGED_LABEL_VALUE = "ztd-daytona-operator"
DEFAULT_AUTO_STOP_MINUTES = 30
DEFAULT_AUTO_DELETE_MINUTES = 60
DEFAULT_WAIT_TIMEOUT_SECONDS = 180
DEFAULT_KEEPALIVE_INTERVAL_SECONDS = 300
MIN_KEEPALIVE_INTERVAL_SECONDS = 30
MAX_KEEPALIVE_INTERVAL_SECONDS = 3600
ACTIVE_EVAL_RUN_STATUSES = frozenset({"running", "queued", "scheduled"})
DEFAULT_DATA_IMAGE = "debian:bookworm-slim"
DEFAULT_ZTD_ENGINE_CPU_IMAGE = "ubuntu:24.04"
DEFAULT_INFERENCE_IMAGE = "ollama/ollama:latest"
DEFAULT_LLAMACPP_CUDA_IMAGE = "ghcr.io/ggml-org/llama.cpp:server-cuda"
DEFAULT_LLAMACPP_CPU_IMAGE = "ghcr.io/ggml-org/llama.cpp:server"
REMOTE_ZTD_PATH = "/usr/local/bin/ztd"
REMOTE_STATE_DIR = "/root/.ztd-op"
REMOTE_WORKSPACE_DIR = "/workspace"
REMOTE_LLAMACPP_MODEL_ROOT = "/workspace/models"
OPERATOR_SESSION_ID = "ztd-operator"
OLLAMA_SESSION_ID = "ztd-ollama"
VALID_ROLES = ("data", "inference", "hosted")
VALID_INFERENCE_BACKENDS = ("ollama", "llamacpp", "ztd-engine")
HOSTED_PROVIDER_ENV_VARS: dict[str, tuple[str, tuple[str, ...]]] = {
    "meta": ("MUSE_API_KEY", ("MUSE_API_KEY",)),
    "openai": ("OPENAI_API_KEY", ("OPENAI_API_KEY",)),
    "mistral": ("MISTRAL_API_KEY", ("MISTRAL_API_KEY",)),
    "gemini": ("GEMINI_API_KEY", ("GEMINI_API_KEY",)),
    "anthropic": ("ANTHROPIC_API_KEY", ("ANTHROPIC_API_KEY",)),
    "nebius": ("NEBIUS_API_KEY", ("NEBIUS_API_KEY", "NEBIUS_TOKEN_FACTOR_API_KEY")),
    "openrouter": ("OPENROUTER_API_KEY", ("OPENROUTER_API_KEY",)),
    "baseten": ("BASETEN_API_KEY", ("BASETEN_API_KEY",)),
    "xai": ("GROK_API_KEY", ("GROK_API_KEY", "XAI_API_KEY")),
}
VALID_HOSTED_PROVIDERS = tuple(HOSTED_PROVIDER_ENV_VARS.keys())
DEFAULT_LLAMACPP_PORT = 11480
DEFAULT_LLAMACPP_CTX_SIZE = 65536
DEFAULT_LLAMACPP_PARALLEL = 1
DEFAULT_LLAMACPP_MODELS_MAX = 1
DEFAULT_INFERENCE_KEEP_ALIVE = "-1"
VALID_GPU_TYPES = (
    "RTX-4090",
    "RTX-5090",
    "L40S",
    "RTX-PRO-6000",
    "H100",
    "H200",
    "B200",
    "B300",
    "MI355X",
)
HOSTNAME_RE = re.compile(r"^[A-Za-z0-9._-]+$")
ENDPOINT_RE = re.compile(r"^[A-Za-z0-9._-]+(?::[0-9]{1,5})?$")
GGUF_FILENAME_RE = re.compile(r"^[A-Za-z0-9._-]+\.gguf$")
GPU_LAYERS_RE = re.compile(r"^(?:all|auto|[0-9]{1,4})$")
KEEP_ALIVE_RE = re.compile(r"^(?:-1|0|[0-9]+(?:ms|s|m|h))$")
MODEL_NAME_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._:/-]*$")
HTTPS_URL_RE = re.compile(r"^https://[^\s'\"]+$")


@dataclass(frozen=True)
class UpConfig:
    role: str
    backend: str
    hosted_provider: str | None
    provider_key_file: Path | None
    fallback_provider_key_file: Path | None
    endpoint: str
    prod_dir: Path
    ztd_bin: Path
    count: int
    capabilities: str
    name_prefix: str
    image: str
    cpu: int
    memory_gib: int
    disk_gib: int
    gpu: int
    gpu_type: str | None
    auto_stop_minutes: int
    auto_delete_minutes: int
    pull_models: tuple[str, ...]
    gguf_files: tuple[Path, ...]
    gguf_urls: tuple[str, ...]
    llamacpp_server_bin: str | None
    llamacpp_port: int
    llamacpp_ctx_size: int
    llamacpp_gpu_layers: str
    llamacpp_parallel: int
    llamacpp_models_max: int
    inference_keep_alive: str
    decision_only: bool
    decision_models: tuple[str, ...]
    allow_hosted_decision: bool
    auto_approve: bool
    wait_timeout_seconds: int
    json_output: bool


@dataclass(frozen=True)
class EnrolledSandbox:
    sandbox_id: str
    sandbox_name: str
    role: str
    endpoint: str
    hostname: str
    capabilities: str
    request_id: str | None
    operator_id: str | None
    session_id: str | None
    status: str
    auto_stop_minutes: int
    auto_delete_minutes: int


@dataclass(frozen=True)
class SandboxSummary:
    sandbox_id: str
    name: str
    state: str
    role: str
    endpoint: str
    cpu: int | None
    memory_gib: int | None
    gpu: int | None
    labels: dict[str, str]


@dataclass(frozen=True)
class KeepaliveConfig:
    sandbox_ids: tuple[str, ...]
    all_managed: bool
    interval_seconds: int
    while_pid: int | None
    endpoint: str | None
    prod_dir: Path | None
    ztd_bin: Path | None
    while_runs_active: bool
    max_duration_seconds: int
    once: bool
    json_output: bool


@dataclass(frozen=True)
class KeepalivePassResult:
    refreshed: tuple[str, ...]
    skipped_stopped: tuple[str, ...]
    skipped_inactive_operator: tuple[str, ...]
    skipped_no_active_runs: bool
    errors: tuple[str, ...]


class OperatorLauncherError(RuntimeError):
    """Raised when Daytona Operator provisioning or enrollment fails closed."""


class OperatorUsageError(OperatorLauncherError):
    """Raised on CLI usage, validation, or missing-prerequisite errors (exit code 2)."""


def load_api_key(api_key_file: Path | None) -> str:
    """Resolve DAYTONA_API_KEY from an explicit file or environment without logging it."""
    if api_key_file is not None:
        if not api_key_file.is_file():
            raise OperatorUsageError(f"API key file not found: {api_key_file}")
        raw = api_key_file.read_text(encoding="utf-8")
        key = parse_api_key_text(raw)
        if not key:
            raise OperatorUsageError(
                f"DAYTONA_API_KEY not found in {api_key_file}"
            )
        return key
    env_key = os.environ.get("DAYTONA_API_KEY", "").strip()
    if env_key:
        return env_key
    raise OperatorUsageError(
        "DAYTONA_API_KEY is required (set DAYTONA_API_KEY or pass --api-key-file)"
    )


def parse_env_key_text(
    text: str,
    key_names: Sequence[str],
    *,
    allow_raw_fallback: bool = True,
) -> str:
    """Parse a raw key file or a KEY=VALUE env file for the first matching key (never executing it)."""
    lines = [line.strip() for line in text.splitlines() if line.strip() and not line.strip().startswith("#")]
    if not lines:
        return ""
    for key_name in key_names:
        prefix = f"{key_name}="
        for line in lines:
            candidate = line[7:].lstrip() if line.startswith("export ") else line
            if candidate.startswith(prefix):
                value = candidate.split("=", 1)[1].strip()
                if len(value) >= 2 and value[0] == value[-1] and value[0] in ("'", '"'):
                    value = value[1:-1]
                cleaned = value.strip()
                if cleaned:
                    return cleaned
    if allow_raw_fallback and len(lines) == 1 and "=" not in lines[0]:
        return lines[0]
    return ""


def parse_api_key_text(text: str) -> str:
    """Parse either a raw API key file or a KEY=VALUE env file (never executing it)."""
    return parse_env_key_text(text, ("DAYTONA_API_KEY",), allow_raw_fallback=True)


def load_provider_api_key(
    provider: str,
    key_file: Path | None,
    *,
    fallback_env_file: Path | None = None,
) -> tuple[str, str]:
    """Resolve one hosted provider's API key without logging it, returning (target_env_var, secret)."""
    if provider not in HOSTED_PROVIDER_ENV_VARS:
        raise OperatorUsageError(f"unsupported hosted provider {provider!r}; choose from {VALID_HOSTED_PROVIDERS}")
    target_env, lookup_names = HOSTED_PROVIDER_ENV_VARS[provider]
    if key_file is not None:
        if not key_file.is_file():
            raise OperatorUsageError(f"provider key file not found: {key_file}")
        secret = parse_env_key_text(
            key_file.read_text(encoding="utf-8"),
            lookup_names,
            allow_raw_fallback=True,
        )
        if not secret:
            raise OperatorUsageError(f"{' or '.join(lookup_names)} not found in {key_file}")
        return target_env, secret
    if fallback_env_file is not None:
        if not fallback_env_file.is_file():
            raise OperatorUsageError(f"API key file not found: {fallback_env_file}")
        secret = parse_env_key_text(
            fallback_env_file.read_text(encoding="utf-8"),
            lookup_names,
            allow_raw_fallback=False,
        )
        if secret:
            return target_env, secret
    for name in lookup_names:
        env_val = os.environ.get(name, "").strip()
        if env_val:
            return target_env, env_val
    raise OperatorUsageError(
        f"{' or '.join(lookup_names)} is required for --provider {provider} (set env var or pass --provider-key-file)"
    )


def validate_endpoint(endpoint: str) -> str:
    cleaned = endpoint.strip()
    if not cleaned or not ENDPOINT_RE.match(cleaned):
        raise OperatorUsageError(f"invalid Gateway endpoint: {endpoint!r}")
    if ":" in cleaned:
        host, port_str = cleaned.rsplit(":", 1)
        if not host:
            raise OperatorUsageError(f"invalid Gateway endpoint: {endpoint!r}")
        port = int(port_str)
        if not (1 <= port <= 65535):
            raise OperatorUsageError(f"Gateway endpoint port must be in [1, 65535]: {endpoint!r}")
    return cleaned


def validate_positive_int(name: str, value: int, minimum: int = 1, maximum: int | None = None) -> int:
    if not isinstance(value, int) or isinstance(value, bool) or not math.isfinite(value):
        raise OperatorUsageError(f"{name} must be an integer")
    if value < minimum or (maximum is not None and value > maximum):
        bound = f">= {minimum}" if maximum is None else f"in [{minimum}, {maximum}]"
        raise OperatorUsageError(f"{name} must be {bound}, got {value}")
    return value


def validate_gguf_filename(name: str) -> str:
    cleaned = name.strip()
    if not cleaned or ".." in cleaned or not GGUF_FILENAME_RE.match(cleaned):
        raise OperatorUsageError(f"invalid GGUF filename: {name!r}")
    return cleaned


def validate_gguf_url(url: str) -> tuple[str, str]:
    cleaned = url.strip()
    if not HTTPS_URL_RE.match(cleaned):
        raise OperatorUsageError(f"gguf-url must be a valid https:// URL: {url!r}")
    parsed = urlsplit(cleaned)
    if parsed.username is not None or parsed.password is not None or "@" in parsed.netloc:
        raise OperatorUsageError("gguf-url must not contain embedded credentials or userinfo")
    if parsed.scheme != "https" or not parsed.netloc or not parsed.hostname:
        raise OperatorUsageError(f"gguf-url must be a valid https:// URL: {url!r}")
    try:
        port = parsed.port
    except ValueError as exc:
        raise OperatorUsageError(f"gguf-url has invalid port: {url!r}") from exc
    if port is not None and not (1 <= port <= 65535):
        raise OperatorUsageError(f"gguf-url port must be in [1, 65535]: {url!r}")
    segments = [seg for seg in parsed.path.split("/") if seg]
    if not segments or any(seg in (".", "..") for seg in segments):
        raise OperatorUsageError(f"gguf-url path contains invalid segments: {url!r}")
    return cleaned, validate_gguf_filename(segments[-1])


def build_up_config(args: argparse.Namespace) -> UpConfig:
    role = args.role
    if role not in VALID_ROLES:
        raise OperatorUsageError(f"unsupported role {role!r}; choose from {VALID_ROLES}")
    endpoint = validate_endpoint(args.endpoint)
    prod_dir = Path(args.prod_dir).expanduser().resolve()
    if not prod_dir.is_dir():
        raise OperatorUsageError(f"prod-dir does not exist: {prod_dir}")
    ztd_bin = Path(args.ztd_bin).expanduser().resolve()
    if not ztd_bin.is_file():
        raise OperatorUsageError(f"ztd binary not found: {ztd_bin}")

    gguf_files_list: list[Path] = []
    for raw_gguf in args.gguf_file or ():
        path = Path(raw_gguf).expanduser().resolve()
        if not path.is_file():
            raise OperatorUsageError(f"GGUF file not found: {path}")
        validate_gguf_filename(path.name)
        gguf_files_list.append(path)
    gguf_urls_list: list[str] = []
    for raw_url in args.gguf_url or ():
        cleaned_url, _ = validate_gguf_url(raw_url)
        gguf_urls_list.append(cleaned_url)

    hosted_provider: str | None = args.provider.strip().lower() if args.provider else None
    if role == "hosted":
        if hosted_provider is None or hosted_provider not in HOSTED_PROVIDER_ENV_VARS:
            raise OperatorUsageError(f"--role hosted requires --provider in {VALID_HOSTED_PROVIDERS}")
    elif hosted_provider is not None:
        raise OperatorUsageError("--provider requires --role hosted")
    provider_key_file = Path(args.provider_key_file).expanduser().resolve() if args.provider_key_file else None
    if provider_key_file is not None and role != "hosted":
        raise OperatorUsageError("--provider-key-file requires --role hosted")
    fallback_provider_key_file: Path | None = None
    if provider_key_file is None and role == "hosted" and getattr(args, "api_key_file", None):
        fallback_provider_key_file = Path(args.api_key_file).expanduser().resolve()

    backend = args.backend
    if backend is None:
        backend = "llamacpp" if (gguf_files_list or gguf_urls_list) else "ollama"
    if backend not in VALID_INFERENCE_BACKENDS:
        raise OperatorUsageError(f"unsupported backend {backend!r}; choose from {VALID_INFERENCE_BACKENDS}")
    if role != "inference" and (
        args.backend is not None
        or gguf_files_list
        or gguf_urls_list
        or args.pull_model
    ):
        raise OperatorUsageError("local inference backend/model flags require --role inference")
    if role == "data" and (
        args.decision_only
        or args.decision_model
        or args.allow_hosted_decision
    ):
        raise OperatorUsageError("decision flags require --role inference or --role hosted")
    if backend == "ollama" and (gguf_files_list or gguf_urls_list):
        raise OperatorUsageError("--gguf-file and --gguf-url require --backend llamacpp or --backend ztd-engine")
    if backend in ("llamacpp", "ztd-engine") and args.pull_model:
        raise OperatorUsageError("--pull-model is only supported with --backend ollama")

    count = validate_positive_int("count", args.count, minimum=1, maximum=20)
    default_caps = "inference" if role in ("inference", "hosted") else "data"
    capabilities = (args.capabilities or default_caps).strip()
    if not capabilities:
        raise OperatorUsageError("capabilities must not be empty")

    gpu = validate_positive_int("gpu", args.gpu if args.gpu is not None else (1 if role == "inference" else 0), 0, 8)
    gpu_type: str | None = args.gpu_type
    if gpu > 0:
        if gpu_type is None:
            gpu_type = "RTX-4090"
        if gpu_type not in VALID_GPU_TYPES:
            raise OperatorUsageError(f"unsupported gpu-type {gpu_type!r}; choose from {VALID_GPU_TYPES}")
    elif gpu_type is not None:
        raise OperatorUsageError("--gpu-type requires --gpu >= 1")

    if role == "inference":
        if backend == "llamacpp":
            default_image = DEFAULT_LLAMACPP_CUDA_IMAGE if gpu > 0 else DEFAULT_LLAMACPP_CPU_IMAGE
        elif backend == "ztd-engine":
            default_image = DEFAULT_LLAMACPP_CUDA_IMAGE if gpu > 0 else DEFAULT_ZTD_ENGINE_CPU_IMAGE
        else:
            default_image = DEFAULT_INFERENCE_IMAGE
    else:
        default_image = DEFAULT_DATA_IMAGE
    image = (args.image or default_image).strip()
    cpu = validate_positive_int("cpu", args.cpu if args.cpu is not None else (4 if role == "inference" else 2), 1, 64)
    memory_gib = validate_positive_int("memory", args.memory if args.memory is not None else (16 if role == "inference" else 4), 1, 256)
    disk_gib = validate_positive_int("disk", args.disk if args.disk is not None else (10 if role == "inference" else 8), 3, 500)

    llamacpp_port = validate_positive_int("llamacpp-port", args.llamacpp_port, minimum=1024, maximum=65535)
    llamacpp_ctx_size = validate_positive_int("llamacpp-ctx-size", args.llamacpp_ctx_size, minimum=512, maximum=1048576)
    llamacpp_parallel = validate_positive_int("llamacpp-parallel", args.llamacpp_parallel, minimum=1, maximum=64)
    if backend == "ztd-engine" and llamacpp_parallel > 1:
        raise OperatorUsageError("--backend ztd-engine supports --llamacpp-parallel <= 1")
    llamacpp_models_max = validate_positive_int("llamacpp-models-max", args.llamacpp_models_max, minimum=1, maximum=16)
    llamacpp_gpu_layers = (args.llamacpp_gpu_layers if args.llamacpp_gpu_layers is not None else ("all" if gpu > 0 else "0")).strip()
    if not GPU_LAYERS_RE.match(llamacpp_gpu_layers):
        raise OperatorUsageError(f"invalid llamacpp-gpu-layers: {llamacpp_gpu_layers!r}")
    inference_keep_alive = (args.inference_keep_alive or DEFAULT_INFERENCE_KEEP_ALIVE).strip()
    if not KEEP_ALIVE_RE.match(inference_keep_alive):
        raise OperatorUsageError(f"invalid inference-keep-alive: {inference_keep_alive!r}")
    llamacpp_server_bin = args.llamacpp_server_bin.strip() if args.llamacpp_server_bin else None
    if llamacpp_server_bin is not None and (not llamacpp_server_bin.startswith("/") or any(c in llamacpp_server_bin for c in " \t\n;'\"")):
        raise OperatorUsageError(f"invalid llamacpp-server-bin: {llamacpp_server_bin!r}")
    if backend == "ztd-engine" and llamacpp_server_bin is not None:
        raise OperatorUsageError("--llamacpp-server-bin is not supported with --backend ztd-engine")
    if backend == "ztd-engine" and llamacpp_port != DEFAULT_LLAMACPP_PORT:
        raise OperatorUsageError("--llamacpp-port is not supported with --backend ztd-engine")

    pull_models: list[str] = []
    for raw_pm in args.pull_model or ():
        pm = raw_pm.strip()
        if not pm or not MODEL_NAME_RE.match(pm):
            raise OperatorUsageError(f"invalid pull-model: {raw_pm!r}")
        pull_models.append(pm)

    decision_models: list[str] = []
    for raw_dm in args.decision_model or ():
        dm = raw_dm.strip()
        if not dm or not MODEL_NAME_RE.match(dm):
            raise OperatorUsageError(f"invalid decision-model: {raw_dm!r}")
        decision_models.append(dm)

    auto_stop = validate_positive_int("auto-stop", args.auto_stop, minimum=0, maximum=1440)
    raw_auto_delete = args.auto_delete if args.auto_delete is not None else (0 if gpu > 0 else DEFAULT_AUTO_DELETE_MINUTES)
    auto_delete = validate_positive_int("auto-delete", raw_auto_delete, minimum=-1, maximum=10080)
    if gpu > 0 and auto_delete != 0:
        raise OperatorUsageError("GPU sandboxes must be ephemeral on Daytona; pass --auto-delete 0 (or omit it)")
    wait_timeout = validate_positive_int("wait-timeout", args.wait_timeout, minimum=10, maximum=1800)

    default_name = f"ztd-hosted-{hosted_provider}" if role == "hosted" and hosted_provider else f"ztd-{role}"
    name_prefix = (args.name or default_name).strip()
    if not HOSTNAME_RE.match(name_prefix):
        raise OperatorUsageError(f"invalid name prefix: {name_prefix!r}")

    return UpConfig(
        role=role,
        backend=backend,
        hosted_provider=hosted_provider,
        provider_key_file=provider_key_file,
        fallback_provider_key_file=fallback_provider_key_file,
        endpoint=endpoint,
        prod_dir=prod_dir,
        ztd_bin=ztd_bin,
        count=count,
        capabilities=capabilities,
        name_prefix=name_prefix,
        image=image,
        cpu=cpu,
        memory_gib=memory_gib,
        disk_gib=disk_gib,
        gpu=gpu,
        gpu_type=gpu_type,
        auto_stop_minutes=auto_stop,
        auto_delete_minutes=auto_delete,
        pull_models=tuple(pull_models),
        gguf_files=tuple(gguf_files_list),
        gguf_urls=tuple(gguf_urls_list),
        llamacpp_server_bin=llamacpp_server_bin,
        llamacpp_port=llamacpp_port,
        llamacpp_ctx_size=llamacpp_ctx_size,
        llamacpp_gpu_layers=llamacpp_gpu_layers,
        llamacpp_parallel=llamacpp_parallel,
        llamacpp_models_max=llamacpp_models_max,
        inference_keep_alive=inference_keep_alive,
        decision_only=bool(args.decision_only),
        decision_models=tuple(decision_models),
        allow_hosted_decision=bool(args.allow_hosted_decision),
        auto_approve=bool(args.auto_approve),
        wait_timeout_seconds=wait_timeout,
        json_output=bool(args.json),
    )


def run_ztd_cli(
    ztd_bin: Path,
    prod_dir: Path,
    endpoint: str,
    subargs: list[str],
    *,
    suppress_stdout_log: bool = False,
    timeout: int = 30,
) -> str:
    """Invoke the local owner ztd CLI without shell interpolation or secret logging."""
    argv = [str(ztd_bin), "-e", endpoint, *subargs]
    if not suppress_stdout_log:
        sys.stderr.write(f"[ztd] {shlex.join(argv)}\n")
    else:
        sys.stderr.write(f"[ztd] {shlex.join([str(ztd_bin), '-e', endpoint, *subargs[:2], '<redacted>'])}\n")
    result = subprocess.run(
        argv,
        cwd=str(prod_dir),
        capture_output=True,
        text=True,
        timeout=timeout,
        check=False,
    )
    if result.returncode != 0:
        err_msg = result.stderr.strip() or result.stdout.strip() or f"exit code {result.returncode}"
        raise OperatorLauncherError(f"ztd CLI failed ({shlex.join(subargs[:3])}): {err_msg}")
    return result.stdout


def parse_json_payload(raw: str, label: str) -> Any:
    """Parse JSON from ztd CLI output, handling any leading status lines."""
    stripped = raw.strip()
    if not stripped:
        raise OperatorLauncherError(f"empty JSON output from {label}")
    try:
        return json.loads(stripped)
    except json.JSONDecodeError as exc:
        raise OperatorLauncherError(f"invalid JSON from {label}: {exc}") from exc


def parse_pending_enrollments(raw: str) -> list[dict[str, str]]:
    """Parse `ztd auth enroll pending` output (either JSON or structured text)."""
    stripped = raw.strip()
    if not stripped:
        return []
    if stripped.startswith("{") or stripped.startswith("["):
        payload = parse_json_payload(stripped, "auth enroll pending")
        entries: list[Any]
        if isinstance(payload, list):
            entries = payload
        elif isinstance(payload, dict):
            entries = next((v for k in ("requests", "pending", "items", "enrollments") if isinstance((v := payload.get(k)), list)), [])
        else:
            entries = []
        parsed: list[dict[str, str]] = []
        for item in entries:
            if isinstance(item, dict):
                parsed.append({
                    "request_id": str(item.get("request_id") or item.get("id") or ""),
                    "hostname": str(item.get("hostname") or ""),
                    "fingerprint": str(item.get("operator_csr_fingerprint") or item.get("fingerprint") or ""),
                })
        return parsed

    results: list[dict[str, str]] = []
    current: dict[str, str] | None = None
    for line in stripped.splitlines():
        m_req = re.match(r"^\[\d+\]\s+Request ID:\s+(\S+)", line.strip())
        if m_req:
            if current is not None:
                results.append(current)
            current = {"request_id": m_req.group(1), "hostname": "", "fingerprint": ""}
            continue
        if current is None:
            continue
        m_host = re.match(r"^Hostname:\s+(\S+)", line.strip())
        if m_host:
            current["hostname"] = m_host.group(1)
            continue
        m_fp = re.match(r"^Operator key:\s+(\S+)", line.strip())
        if m_fp:
            current["fingerprint"] = m_fp.group(1)
    if current is not None:
        results.append(current)
    return results


def find_pending_request_by_hostname(raw: str, hostname: str) -> dict[str, str] | None:
    """Extract a pending enrollment entry matching hostname from `ztd auth enroll pending`."""
    target = hostname.lower()
    for item in parse_pending_enrollments(raw):
        if item.get("hostname", "").lower() == target:
            return item
    return None


def find_active_operator_by_hostname(payload: Any, hostname: str) -> dict[str, Any] | None:
    """Extract an active Operator entry matching hostname from `ztd operator list --json`."""
    entries: list[Any]
    if isinstance(payload, list):
        entries = payload
    elif isinstance(payload, dict):
        for key in ("operators", "items"):
            candidate = payload.get(key)
            if isinstance(candidate, list):
                entries = candidate
                break
        else:
            return None
    else:
        return None
    target = hostname.lower()
    for item in entries:
        if not isinstance(item, dict):
            continue
        item_host = str(item.get("hostname", "")).lower()
        status = str(item.get("status", "")).lower()
        if item_host == target and status == "active":
            return item
    return None


def extract_active_operator_hostnames(payload: Any) -> set[str]:
    """Return lowercase hostnames for every Operator reported as active by `ztd operator list --json`."""
    entries: list[Any]
    if isinstance(payload, list):
        entries = payload
    elif isinstance(payload, dict):
        for key in ("operators", "items"):
            candidate = payload.get(key)
            if isinstance(candidate, list):
                entries = candidate
                break
        else:
            return set()
    else:
        return set()
    active: set[str] = set()
    for item in entries:
        if not isinstance(item, dict):
            continue
        status = str(item.get("status", "")).lower()
        host = str(item.get("hostname", "")).strip().lower()
        if status == "active" and host:
            active.add(host)
    return active


def has_active_eval_runs(payload: Any) -> bool:
    """Return True if `ztd eval runs list --json` contains at least one running/queued/scheduled run."""
    entries: list[Any]
    if isinstance(payload, list):
        entries = payload
    elif isinstance(payload, dict):
        candidate = payload.get("runs")
        if not isinstance(candidate, list):
            return False
        entries = candidate
    else:
        return False
    for item in entries:
        if not isinstance(item, dict):
            continue
        status = str(item.get("status", "")).strip().lower()
        if status in ACTIVE_EVAL_RUN_STATUSES:
            return True
    return False


def is_pid_alive(pid: int) -> bool:
    """Check whether a local process ID still exists without sending a fatal signal."""
    if pid <= 0:
        return False
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return True
    return True


def sandbox_matches_active_operators(sandbox: Any, active_hostnames: set[str]) -> bool:
    """Match a Daytona sandbox against active Gateway Operator hostnames using metadata only."""
    candidates: list[str] = []
    sid = getattr(sandbox, "id", None)
    if isinstance(sid, str) and sid.strip():
        candidates.append(sid.strip().lower())
    name = getattr(sandbox, "name", None)
    if isinstance(name, str) and name.strip():
        candidates.append(name.strip().lower())
    labels = getattr(sandbox, "labels", None)
    if isinstance(labels, dict):
        labeled_host = labels.get("ztd-hostname")
        if isinstance(labeled_host, str) and labeled_host.strip():
            candidates.append(labeled_host.strip().lower())
    return any(cand in active_hostnames for cand in candidates)


def build_keepalive_config(args: argparse.Namespace) -> KeepaliveConfig:
    sandbox_ids = tuple(sid.strip() for sid in (args.sandbox_ids or ()) if sid.strip())
    all_managed = bool(args.all)
    if not all_managed and not sandbox_ids:
        raise OperatorUsageError("keepalive requires one or more sandbox IDs or --all")
    interval = validate_positive_int(
        "interval",
        args.interval,
        minimum=MIN_KEEPALIVE_INTERVAL_SECONDS,
        maximum=MAX_KEEPALIVE_INTERVAL_SECONDS,
    )
    while_pid: int | None = None
    if args.while_pid is not None:
        while_pid = validate_positive_int("while-pid", args.while_pid, minimum=1)
    max_duration = validate_positive_int("max-duration", args.max_duration, minimum=0, maximum=604800)

    endpoint = validate_endpoint(args.endpoint) if args.endpoint else None
    prod_dir: Path | None = None
    ztd_bin: Path | None = None
    while_runs_active = bool(args.while_runs_active)
    if while_runs_active and endpoint is None:
        raise OperatorUsageError("--while-runs-active requires --endpoint, --prod-dir, and --ztd-bin")
    if endpoint is not None:
        if not args.prod_dir:
            raise OperatorUsageError("--endpoint requires --prod-dir")
        prod_dir = Path(args.prod_dir).expanduser().resolve()
        if not prod_dir.is_dir():
            raise OperatorUsageError(f"prod-dir does not exist: {prod_dir}")
        ztd_bin = Path(args.ztd_bin).expanduser().resolve()
        if not ztd_bin.is_file():
            raise OperatorUsageError(f"ztd binary not found: {ztd_bin}")

    return KeepaliveConfig(
        sandbox_ids=sandbox_ids,
        all_managed=all_managed,
        interval_seconds=interval,
        while_pid=while_pid,
        endpoint=endpoint,
        prod_dir=prod_dir,
        ztd_bin=ztd_bin,
        while_runs_active=while_runs_active,
        max_duration_seconds=max_duration,
        once=bool(args.once),
        json_output=bool(args.json),
    )


def refresh_sandboxes_once(client: Any, cfg: KeepaliveConfig) -> KeepalivePassResult:
    """Execute one keepalive pass, calling Daytona's refresh_activity only for active sandboxes."""
    if cfg.while_runs_active:
        if cfg.endpoint is None or cfg.prod_dir is None or cfg.ztd_bin is None:
            raise OperatorUsageError("--while-runs-active requires --endpoint, --prod-dir, and --ztd-bin")
        runs_raw = run_ztd_cli(cfg.ztd_bin, cfg.prod_dir, cfg.endpoint, ["eval", "runs", "list", "--json"])
        runs_payload = parse_json_payload(runs_raw, "eval runs list")
        if not has_active_eval_runs(runs_payload):
            return KeepalivePassResult(
                refreshed=(),
                skipped_stopped=(),
                skipped_inactive_operator=(),
                skipped_no_active_runs=True,
                errors=(),
            )

    active_hostnames: set[str] | None = None
    if cfg.endpoint is not None:
        if cfg.prod_dir is None or cfg.ztd_bin is None:
            raise OperatorUsageError("--endpoint requires --prod-dir and --ztd-bin")
        ops_raw = run_ztd_cli(cfg.ztd_bin, cfg.prod_dir, cfg.endpoint, ["operator", "list", "--json"])
        active_hostnames = extract_active_operator_hostnames(parse_json_payload(ops_raw, "operator list"))

    targets: list[Any] = []
    if cfg.all_managed:
        for sandbox in client.v0.list():
            labels = dict(sandbox.labels or {})
            if labels.get(MANAGED_LABEL_KEY) == MANAGED_LABEL_VALUE:
                targets.append(sandbox)
    else:
        for sid in cfg.sandbox_ids:
            targets.append(client.v0.get(sid))

    refreshed: list[str] = []
    skipped_stopped: list[str] = []
    skipped_inactive_operator: list[str] = []
    errors: list[str] = []

    for sandbox in targets:
        sid = str(getattr(sandbox, "id", ""))
        state = str(getattr(sandbox.state, "value", sandbox.state)).lower()
        if state != "started":
            skipped_stopped.append(sid)
            continue
        if active_hostnames is not None and not sandbox_matches_active_operators(sandbox, active_hostnames):
            skipped_inactive_operator.append(sid)
            continue
        try:
            sandbox.refresh_activity(request_timeout=30.0)
            refreshed.append(sid)
        except Exception as exc:
            errors.append(f"{sid}: {exc}")

    return KeepalivePassResult(
        refreshed=tuple(refreshed),
        skipped_stopped=tuple(skipped_stopped),
        skipped_inactive_operator=tuple(skipped_inactive_operator),
        skipped_no_active_runs=False,
        errors=tuple(errors),
    )


def build_remote_operator_script(
    endpoint: str,
    capabilities: str,
    *,
    role: str = "data",
    backend: str = "ollama",
    provider_env_var: str | None = None,
    llamacpp_server_bin: str | None = None,
    llamacpp_port: int = DEFAULT_LLAMACPP_PORT,
    llamacpp_ctx_size: int = DEFAULT_LLAMACPP_CTX_SIZE,
    llamacpp_gpu_layers: str = "all",
    llamacpp_parallel: int = DEFAULT_LLAMACPP_PARALLEL,
    llamacpp_models_max: int = DEFAULT_LLAMACPP_MODELS_MAX,
    inference_keep_alive: str = DEFAULT_INFERENCE_KEEP_ALIVE,
    decision_only: bool = False,
    decision_models: Sequence[str] = (),
    allow_hosted_decision: bool = False,
) -> str:
    """Build the remote launcher script using an in-memory ephemeral ssh-agent and one-time link key file."""
    q_endpoint = shlex.quote(endpoint)
    q_caps = shlex.quote(capabilities)
    q_state = shlex.quote(REMOTE_STATE_DIR)
    q_work = shlex.quote(REMOTE_WORKSPACE_DIR)
    q_bin = shlex.quote(REMOTE_ZTD_PATH)
    exec_flags = [
        f"  --endpoint {q_endpoint}",
        '  --link-key "$LINK_KEY"',
        "  --accept-unrecoverable",
        f"  --capabilities {q_caps}",
        f"  --working-dir {q_work}",
    ]
    if role == "inference":
        exec_flags.append(f"  --inference-keep-alive {shlex.quote(inference_keep_alive)}")
        if backend == "ztd-engine":
            exec_flags.append("  --inference-engine")
            exec_flags.append(f"  --inference-llamacpp-model-root {shlex.quote(REMOTE_LLAMACPP_MODEL_ROOT)}")
            exec_flags.append(f"  --inference-llamacpp-ctx-size {llamacpp_ctx_size}")
            exec_flags.append(f"  --inference-llamacpp-gpu-layers {shlex.quote(llamacpp_gpu_layers)}")
            if llamacpp_gpu_layers == "0":
                exec_flags.append("  --inference-llamacpp-device none")
            exec_flags.append(f"  --inference-llamacpp-models-max {llamacpp_models_max}")
            cap_set = {c.strip() for c in capabilities.split(",") if c.strip()}
            if "provenance" in cap_set:
                exec_flags.append("  --model-storage-format llamacpp")
                exec_flags.append(f"  --model-storage-root {shlex.quote(REMOTE_LLAMACPP_MODEL_ROOT)}")
        elif backend == "llamacpp":
            exec_flags.append("  --inference-llamacpp-managed")
            if llamacpp_server_bin:
                exec_flags.append(f"  --inference-llamacpp-server-bin {shlex.quote(llamacpp_server_bin)}")
            exec_flags.append(f"  --inference-llamacpp-model-root {shlex.quote(REMOTE_LLAMACPP_MODEL_ROOT)}")
            exec_flags.append(f"  --inference-llamacpp-port {llamacpp_port}")
            exec_flags.append(f"  --inference-llamacpp-ctx-size {llamacpp_ctx_size}")
            exec_flags.append(f"  --inference-llamacpp-gpu-layers {shlex.quote(llamacpp_gpu_layers)}")
            exec_flags.append(f"  --inference-llamacpp-parallel {llamacpp_parallel}")
            exec_flags.append(f"  --inference-llamacpp-models-max {llamacpp_models_max}")
            cap_set = {c.strip() for c in capabilities.split(",") if c.strip()}
            if "provenance" in cap_set:
                exec_flags.append("  --model-storage-format llamacpp")
                exec_flags.append(f"  --model-storage-root {shlex.quote(REMOTE_LLAMACPP_MODEL_ROOT)}")
    if role in ("inference", "hosted"):
        if decision_only:
            exec_flags.append("  --decision-only")
        for dm in decision_models:
            exec_flags.append(f"  --decision-model {shlex.quote(dm)}")
        if allow_hosted_decision:
            exec_flags.append("  --allow-hosted-decision")

    cleanup_cmd = (
        f"rm -f {q_state}/seal_ed25519 {q_state}/seal_ed25519.pub "
        f"{q_state}/link.key {q_state}/provider.key"
    )
    lines = [
        "#!/bin/sh",
        "set -eu",
        f"trap {shlex.quote(cleanup_cmd)} EXIT",
        f"mkdir -p {q_state} {q_work}",
        f"chmod 700 {q_state}",
        'eval "$(ssh-agent -s)" >/dev/null',
        f"ssh-keygen -q -t ed25519 -N '' -f {q_state}/seal_ed25519",
        f"ssh-add {q_state}/seal_ed25519 >/dev/null 2>&1",
        f"rm -f {q_state}/seal_ed25519 {q_state}/seal_ed25519.pub",
        f'LINK_KEY="$(cat {q_state}/link.key)"',
        f"rm -f {q_state}/link.key",
    ]
    if provider_env_var:
        lines.extend(
            [
                f'{provider_env_var}="$(cat {q_state}/provider.key)"',
                f"export {provider_env_var}",
                f"rm -f {q_state}/provider.key",
            ]
        )
    lines.extend(
        [
            f"cd {q_state}",
            f"exec {q_bin} operator start \\",
        ]
    )
    for idx, flag in enumerate(exec_flags):
        suffix = " \\" if idx < len(exec_flags) - 1 else ""
        lines.append(f"{flag}{suffix}")
    lines.append("")
    return "\n".join(lines)


def ensure_sandbox_prereqs(sandbox: Any, role: str, backend: str, llamacpp_server_bin: str | None = None) -> str | None:
    """Verify required runtime utilities (ssh-agent, ca-certificates, and ollama or llama-server)."""
    check_cmd = (
        "set -eu; "
        "if ! command -v ssh-agent >/dev/null 2>&1 || ! command -v ssh-keygen >/dev/null 2>&1 "
        "|| ! command -v curl >/dev/null 2>&1 || [ ! -f /etc/ssl/certs/ca-certificates.crt ]; then "
        "  export DEBIAN_FRONTEND=noninteractive; "
        "  apt-get update -qq && apt-get install -y -qq --no-install-recommends openssh-client ca-certificates curl >/dev/null; "
        "fi"
    )
    res = sandbox.process.exec(check_cmd, timeout=180)
    if res.exit_code != 0:
        raise OperatorLauncherError(f"failed installing sandbox prerequisites (exit {res.exit_code}): {res.result}")
    if role != "inference":
        return None
    if backend == "ztd-engine":
        return None
    if backend == "ollama":
        ollama_check = sandbox.process.exec("command -v ollama", timeout=30)
        if ollama_check.exit_code != 0:
            raise OperatorUsageError(
                f"ollama executable not found in sandbox image; use --image {DEFAULT_INFERENCE_IMAGE} "
                "(the default for --role inference --backend ollama) or an image with ollama preinstalled"
            )
        return None

    probe_candidates = [llamacpp_server_bin] if llamacpp_server_bin else ["/app/llama-server", "/usr/local/bin/llama-server", "llama-server"]
    probe_script = " || ".join(
        f"(test -x {shlex.quote(p)} && echo {shlex.quote(p)})" if p.startswith("/") else f"command -v {shlex.quote(p)}"
        for p in probe_candidates
        if p
    )
    probe = sandbox.process.exec(f"sh -c {shlex.quote(probe_script)}", timeout=30)
    if probe.exit_code != 0 or not probe.result.strip():
        raise OperatorLauncherError(
            f"llama-server executable not found in sandbox (checked {probe_candidates}): {probe.result}"
        )
    resolved_bin = probe.result.strip().splitlines()[-1].strip()
    bin_dir = str(Path(resolved_bin).parent)
    if bin_dir == "/app":
        # ztd strips LD_LIBRARY_PATH when spawning managed llama-server on Linux;
        # register /app with ldconfig so /app/libllama.so resolves cleanly.
        sandbox.process.exec(
            "sh -c 'if command -v ldconfig >/dev/null 2>&1; then echo /app > /etc/ld.so.conf.d/ztd-llamacpp.conf && ldconfig; fi'",
            timeout=30,
        )
    return resolved_bin


def stage_llamacpp_models(
    sandbox: Any,
    gguf_files: Sequence[Path],
    gguf_urls: Sequence[str],
) -> None:
    """Create remote model root and upload or download GGUF model files."""
    sandbox.fs.create_folder(REMOTE_LLAMACPP_MODEL_ROOT, "0755")
    for gguf_path in gguf_files:
        remote_dst = f"{REMOTE_LLAMACPP_MODEL_ROOT}/{gguf_path.name}"
        size_mib = gguf_path.stat().st_size / (1024 * 1024)
        sys.stderr.write(
            f"[daytona] uploading GGUF {gguf_path.name} ({size_mib:.1f} MiB) to {sandbox.id}:{remote_dst}...\n"
        )
        sandbox.fs.upload_file(str(gguf_path), remote_dst, timeout=1800)
    for url in gguf_urls:
        _, filename = validate_gguf_url(url)
        remote_dst = f"{REMOTE_LLAMACPP_MODEL_ROOT}/{filename}"
        sys.stderr.write(f"[daytona] downloading GGUF {filename} into {sandbox.id}:{remote_dst}...\n")
        cmd = (
            "curl -fSL --proto '=https' --proto-redir '=https' --connect-timeout 30 "
            f"--retry 3 --retry-delay 2 -o {shlex.quote(remote_dst)} {shlex.quote(url)}"
        )
        dl = sandbox.process.exec(cmd, timeout=1800)
        if dl.exit_code != 0:
            raise OperatorLauncherError(f"failed downloading GGUF {filename} (exit {dl.exit_code}): {dl.result}")


def start_sandbox_ollama(sandbox: Any, pull_models: tuple[str, ...]) -> None:
    """Start loopback Ollama inside an inference sandbox and pull requested model tags."""
    from daytona.v0 import SessionExecuteRequest

    sandbox.process.create_session(OLLAMA_SESSION_ID)
    sandbox.process.execute_session_command(
        OLLAMA_SESSION_ID,
        SessionExecuteRequest(command="OLLAMA_HOST=127.0.0.1:11434 ollama serve", run_async=True),
    )
    deadline = time.monotonic() + 60
    while time.monotonic() < deadline:
        probe = sandbox.process.exec("curl -fsS http://127.0.0.1:11434/api/tags >/dev/null", timeout=10)
        if probe.exit_code == 0:
            break
        time.sleep(1.0)
    else:
        raise OperatorLauncherError("ollama failed to become ready on 127.0.0.1:11434 within 60s")

    for model in pull_models:
        sys.stderr.write(f"[daytona] pulling model {model} in sandbox {sandbox.id}...\n")
        pull = sandbox.process.exec(f"ollama pull {shlex.quote(model)}", timeout=1800)
        if pull.exit_code != 0:
            raise OperatorLauncherError(f"ollama pull {model} failed (exit {pull.exit_code}): {pull.result}")


def provision_one_operator(client: Any, cfg: UpConfig, index: int) -> EnrolledSandbox:
    """Provision one Daytona sandbox, upload ztd, enroll over PQ mTLS, and await active status."""
    from daytona.v0 import CreateSandboxFromImageParams, GpuType, Resources, SessionExecuteRequest

    suffix = f"-{index + 1}" if cfg.count > 1 else ""
    sandbox_name = f"{cfg.name_prefix}{suffix}-{int(time.time()) % 100000}"
    resources_kwargs: dict[str, Any] = {
        "cpu": cfg.cpu,
        "memory": cfg.memory_gib,
        "disk": cfg.disk_gib,
    }
    if cfg.gpu > 0:
        resources_kwargs["gpu"] = cfg.gpu
        if cfg.gpu_type is not None:
            resources_kwargs["gpu_type"] = GpuType(cfg.gpu_type)

    provider_env_var: str | None = None
    provider_secret: str | None = None
    if cfg.role == "hosted":
        if cfg.hosted_provider is None:
            raise OperatorUsageError("--role hosted requires --provider")
        provider_env_var, provider_secret = load_provider_api_key(
            cfg.hosted_provider,
            cfg.provider_key_file,
            fallback_env_file=cfg.fallback_provider_key_file,
        )

    labels = {
        MANAGED_LABEL_KEY: MANAGED_LABEL_VALUE,
        "ztd-role": cfg.role,
        "ztd-endpoint": cfg.endpoint,
    }
    if cfg.hosted_provider:
        labels["ztd-provider"] = cfg.hosted_provider

    params = CreateSandboxFromImageParams(
        name=sandbox_name,
        image=cfg.image,
        resources=Resources(**resources_kwargs),
        labels=labels,
        auto_stop_interval=cfg.auto_stop_minutes,
        auto_delete_interval=cfg.auto_delete_minutes,
    )
    sys.stderr.write(
        f"[daytona] creating sandbox {sandbox_name} (role={cfg.role}, image={cfg.image}, "
        f"cpu={cfg.cpu}, mem={cfg.memory_gib}GiB, disk={cfg.disk_gib}GiB, gpu={cfg.gpu}/{cfg.gpu_type or 'none'})...\n"
    )
    sandbox = client.v0.create(params, timeout=300)
    try:
        resolved_server_bin = ensure_sandbox_prereqs(sandbox, cfg.role, cfg.backend, cfg.llamacpp_server_bin)
        host_res = sandbox.process.exec("hostname", timeout=15)
        if host_res.exit_code != 0 or not host_res.result.strip():
            raise OperatorLauncherError(f"could not determine sandbox hostname: {host_res.result}")
        hostname = host_res.result.strip().splitlines()[-1].strip()

        sys.stderr.write(f"[daytona] uploading {cfg.ztd_bin.name} to {sandbox.id} ({hostname})...\n")
        sandbox.fs.upload_file(str(cfg.ztd_bin), REMOTE_ZTD_PATH)
        sandbox.fs.set_file_permissions(REMOTE_ZTD_PATH, mode="0755")
        sandbox.fs.create_folder(REMOTE_STATE_DIR, "0700")
        sandbox.fs.create_folder(REMOTE_WORKSPACE_DIR, "0755")

        if cfg.role == "inference":
            if cfg.backend == "ollama":
                start_sandbox_ollama(sandbox, cfg.pull_models)
            else:
                stage_llamacpp_models(sandbox, cfg.gguf_files, cfg.gguf_urls)

        link_key = run_ztd_cli(
            cfg.ztd_bin,
            cfg.prod_dir,
            cfg.endpoint,
            ["auth", "link-key", "--quiet"],
            suppress_stdout_log=True,
        ).strip()
        if not link_key:
            raise OperatorLauncherError("Gateway returned empty Device Link Key")

        link_key_path = f"{REMOTE_STATE_DIR}/link.key"
        sandbox.fs.upload_file(link_key.encode("utf-8"), link_key_path)
        sandbox.fs.set_file_permissions(link_key_path, mode="0600")

        if provider_secret is not None:
            provider_key_path = f"{REMOTE_STATE_DIR}/provider.key"
            sandbox.fs.upload_file(provider_secret.encode("utf-8"), provider_key_path)
            sandbox.fs.set_file_permissions(provider_key_path, mode="0600")

        launcher_path = f"{REMOTE_STATE_DIR}/run-operator.sh"
        launcher_bytes = build_remote_operator_script(
            cfg.endpoint,
            cfg.capabilities,
            role=cfg.role,
            backend=cfg.backend,
            provider_env_var=provider_env_var,
            llamacpp_server_bin=resolved_server_bin,
            llamacpp_port=cfg.llamacpp_port,
            llamacpp_ctx_size=cfg.llamacpp_ctx_size,
            llamacpp_gpu_layers=cfg.llamacpp_gpu_layers,
            llamacpp_parallel=cfg.llamacpp_parallel,
            llamacpp_models_max=cfg.llamacpp_models_max,
            inference_keep_alive=cfg.inference_keep_alive,
            decision_only=cfg.decision_only,
            decision_models=cfg.decision_models,
            allow_hosted_decision=cfg.allow_hosted_decision,
        ).encode("utf-8")
        sandbox.fs.upload_file(launcher_bytes, launcher_path)
        sandbox.fs.set_file_permissions(launcher_path, mode="0700")

        sandbox.process.create_session(OPERATOR_SESSION_ID)
        cmd_res = sandbox.process.execute_session_command(
            OPERATOR_SESSION_ID,
            SessionExecuteRequest(command=launcher_path, run_async=True),
        )
        sys.stderr.write(
            f"[daytona] started ztd operator session in {sandbox.id} (cmd_id={cmd_res.cmd_id}, hostname={hostname})\n"
        )

        request_id: str | None = None
        operator_id: str | None = None
        session_id: str | None = None
        status = "pending"
        deadline = time.monotonic() + cfg.wait_timeout_seconds

        while time.monotonic() < deadline:
            pending_raw = run_ztd_cli(cfg.ztd_bin, cfg.prod_dir, cfg.endpoint, ["auth", "enroll", "pending"])
            pending_item = find_pending_request_by_hostname(pending_raw, hostname)
            if pending_item is not None:
                request_id = str(pending_item.get("request_id") or "")
                sys.stderr.write(
                    f"[ztd] pending enrollment detected: request_id={request_id} hostname={hostname} "
                    f"fingerprint={pending_item.get('fingerprint', 'n/a')}\n"
                )
                if cfg.auto_approve and request_id:
                    run_ztd_cli(
                        cfg.ztd_bin,
                        cfg.prod_dir,
                        cfg.endpoint,
                        [
                            "auth",
                            "enroll",
                            "approve",
                            request_id,
                            "--yes",
                            "--reason",
                            f"daytona-operator:{sandbox.id}",
                        ],
                    )
                    status = "approved"
                    break
                return EnrolledSandbox(
                    sandbox_id=sandbox.id,
                    sandbox_name=sandbox_name,
                    role=cfg.role,
                    endpoint=cfg.endpoint,
                    hostname=hostname,
                    capabilities=cfg.capabilities,
                    request_id=request_id or None,
                    operator_id=None,
                    session_id=None,
                    status="pending_approval",
                    auto_stop_minutes=cfg.auto_stop_minutes,
                    auto_delete_minutes=cfg.auto_delete_minutes,
                )

            ops_raw = run_ztd_cli(cfg.ztd_bin, cfg.prod_dir, cfg.endpoint, ["operator", "list", "--json"])
            active_op = find_active_operator_by_hostname(parse_json_payload(ops_raw, "operator list"), hostname)
            if active_op is not None:
                operator_id = str(active_op.get("operator_id") or active_op.get("id") or "")
                session_id = str(active_op.get("operator_session_id") or active_op.get("session_id") or active_op.get("active_session_id") or "")
                status = "active"
                break
            time.sleep(2.0)

        if status == "approved":
            while time.monotonic() < deadline:
                ops_raw = run_ztd_cli(cfg.ztd_bin, cfg.prod_dir, cfg.endpoint, ["operator", "list", "--json"])
                active_op = find_active_operator_by_hostname(parse_json_payload(ops_raw, "operator list"), hostname)
                if active_op is not None:
                    operator_id = str(active_op.get("operator_id") or active_op.get("id") or "")
                    session_id = str(active_op.get("operator_session_id") or active_op.get("session_id") or active_op.get("active_session_id") or "")
                    status = "active"
                    break
                time.sleep(2.0)

        if status != "active":
            logs = sandbox.process.get_session_command_logs(OPERATOR_SESSION_ID, cmd_res.cmd_id)
            tail = (logs.stderr or logs.stdout or "").strip()[-800:]
            raise OperatorLauncherError(
                f"sandbox {sandbox.id} ({hostname}) did not become active within {cfg.wait_timeout_seconds}s; tail: {tail}"
            )

        return EnrolledSandbox(
            sandbox_id=sandbox.id,
            sandbox_name=sandbox_name,
            role=cfg.role,
            endpoint=cfg.endpoint,
            hostname=hostname,
            capabilities=cfg.capabilities,
            request_id=request_id,
            operator_id=operator_id,
            session_id=session_id,
            status=status,
            auto_stop_minutes=cfg.auto_stop_minutes,
            auto_delete_minutes=cfg.auto_delete_minutes,
        )
    except BaseException as exc:
        reason = "interrupted" if isinstance(exc, KeyboardInterrupt) else "provisioning failed"
        sys.stderr.write(f"[daytona] {reason}; deleting sandbox {sandbox.id} to prevent idle billing...\n")
        try:
            client.v0.delete(sandbox, timeout=60)
        except Exception as cleanup_exc:
            sys.stderr.write(f"[daytona] warning: cleanup delete failed for {sandbox.id}: {cleanup_exc}\n")
        raise


def cmd_up(args: argparse.Namespace) -> int:
    cfg = build_up_config(args)
    if cfg.auto_stop_minutes == 0 or cfg.auto_delete_minutes < 0:
        sys.stderr.write(
            f"[daytona] warning: idle safety net disabled (auto_stop={cfg.auto_stop_minutes}, "
            f"auto_delete={cfg.auto_delete_minutes}); sandboxes will keep billing if left running. "
            "Prefer leaving --auto-stop enabled (default 30m) and running "
            "'daytona_operator.py keepalive' during active waves.\n"
        )
    api_key = load_api_key(Path(args.api_key_file).expanduser() if args.api_key_file else None)
    if cfg.role == "hosted":
        if cfg.hosted_provider is None:
            raise OperatorUsageError("--role hosted requires --provider")
        load_provider_api_key(
            cfg.hosted_provider,
            cfg.provider_key_file,
            fallback_env_file=cfg.fallback_provider_key_file,
        )
    from daytona import Daytona, DaytonaConfig

    results: list[EnrolledSandbox] = []
    with Daytona(DaytonaConfig(api_key=api_key)) as client:
        for i in range(cfg.count):
            results.append(provision_one_operator(client, cfg, i))
    if cfg.json_output:
        sys.stdout.write(json.dumps([asdict(item) for item in results], indent=2) + "\n")
    else:
        for item in results:
            sys.stdout.write(
                f"sandbox={item.sandbox_id} name={item.sandbox_name} role={item.role} "
                f"hostname={item.hostname} status={item.status} operator_id={item.operator_id or '-'} "
                f"session_id={item.session_id or '-'}\n"
            )
    return 0


def cmd_list(args: argparse.Namespace) -> int:
    api_key = load_api_key(Path(args.api_key_file).expanduser() if args.api_key_file else None)
    from daytona import Daytona, DaytonaConfig

    summaries: list[SandboxSummary] = []
    with Daytona(DaytonaConfig(api_key=api_key)) as client:
        for sandbox in client.v0.list():
            labels = dict(sandbox.labels or {})
            if not args.all and labels.get(MANAGED_LABEL_KEY) != MANAGED_LABEL_VALUE:
                continue
            summaries.append(
                SandboxSummary(
                    sandbox_id=sandbox.id,
                    name=sandbox.name or "",
                    state=str(getattr(sandbox.state, "value", sandbox.state)),
                    role=labels.get("ztd-role", ""),
                    endpoint=labels.get("ztd-endpoint", ""),
                    cpu=getattr(sandbox, "cpu", None),
                    memory_gib=getattr(sandbox, "memory", None),
                    gpu=getattr(sandbox, "gpu", None),
                    labels=labels,
                )
            )
    if args.json:
        sys.stdout.write(json.dumps([asdict(item) for item in summaries], indent=2) + "\n")
    elif not summaries:
        sys.stdout.write("No Daytona ztd Operator sandboxes found.\n")
    else:
        for item in summaries:
            sys.stdout.write(
                f"{item.sandbox_id}  {item.name:28s}  state={item.state:10s}  "
                f"role={item.role or '-':10s}  endpoint={item.endpoint or '-'}\n"
            )
    return 0


def cmd_logs(args: argparse.Namespace) -> int:
    api_key = load_api_key(Path(args.api_key_file).expanduser() if args.api_key_file else None)
    from daytona import Daytona, DaytonaConfig

    with Daytona(DaytonaConfig(api_key=api_key)) as client:
        sandbox = client.v0.get(args.sandbox_id)
        session = sandbox.process.get_session(OPERATOR_SESSION_ID)
        commands = getattr(session, "commands", None) or []
        if not commands:
            sys.stdout.write("(no commands in ztd-operator session)\n")
            return 0
        latest = commands[-1]
        logs = sandbox.process.get_session_command_logs(OPERATOR_SESSION_ID, latest.id)
        if logs.stdout:
            sys.stdout.write(logs.stdout)
        if logs.stderr:
            sys.stderr.write(logs.stderr)
    return 0


def cmd_keepalive(args: argparse.Namespace) -> int:
    cfg = build_keepalive_config(args)
    api_key = load_api_key(Path(args.api_key_file).expanduser() if args.api_key_file else None)
    from daytona import Daytona, DaytonaConfig

    started_at = time.monotonic()
    with Daytona(DaytonaConfig(api_key=api_key)) as client:
        while True:
            if cfg.while_pid is not None and not is_pid_alive(cfg.while_pid):
                sys.stderr.write(f"[daytona] keepalive stopping: watched PID {cfg.while_pid} exited\n")
                return 0
            if cfg.max_duration_seconds > 0 and (time.monotonic() - started_at) >= cfg.max_duration_seconds:
                sys.stderr.write(
                    f"[daytona] keepalive stopping: reached --max-duration {cfg.max_duration_seconds}s\n"
                )
                return 0

            result = refresh_sandboxes_once(client, cfg)
            if cfg.json_output:
                sys.stdout.write(json.dumps(asdict(result)) + "\n")
                sys.stdout.flush()
            else:
                if result.skipped_no_active_runs:
                    sys.stderr.write(
                        "[daytona] keepalive: no active eval runs; skipping refresh so auto-stop can reclaim idle sandboxes\n"
                    )
                else:
                    sys.stderr.write(
                        f"[daytona] keepalive: refreshed={len(result.refreshed)} "
                        f"skipped_stopped={len(result.skipped_stopped)} "
                        f"skipped_inactive_operator={len(result.skipped_inactive_operator)} "
                        f"errors={len(result.errors)}\n"
                    )
                for err in result.errors:
                    sys.stderr.write(f"[daytona] keepalive error: {err}\n")

            if cfg.once:
                return 1 if result.errors else 0

            sleep_until = time.monotonic() + cfg.interval_seconds
            while time.monotonic() < sleep_until:
                if cfg.while_pid is not None and not is_pid_alive(cfg.while_pid):
                    sys.stderr.write(f"[daytona] keepalive stopping: watched PID {cfg.while_pid} exited\n")
                    return 0
                if cfg.max_duration_seconds > 0 and (time.monotonic() - started_at) >= cfg.max_duration_seconds:
                    sys.stderr.write(
                        f"[daytona] keepalive stopping: reached --max-duration {cfg.max_duration_seconds}s\n"
                    )
                    return 0
                time.sleep(min(2.0, max(0.0, sleep_until - time.monotonic())))


def cmd_down(args: argparse.Namespace) -> int:
    if not args.all and not args.sandbox_ids:
        raise OperatorUsageError("specify one or more sandbox IDs or pass --all")
    api_key = load_api_key(Path(args.api_key_file).expanduser() if args.api_key_file else None)
    ztd_bin = Path(args.ztd_bin).expanduser().resolve() if args.ztd_bin else None
    prod_dir = Path(args.prod_dir).expanduser().resolve() if args.prod_dir else None
    endpoint = validate_endpoint(args.endpoint) if args.endpoint else None
    from daytona import Daytona, DaytonaConfig

    deleted: list[str] = []
    with Daytona(DaytonaConfig(api_key=api_key)) as client:
        targets = []
        if args.all:
            for sandbox in client.v0.list():
                labels = dict(sandbox.labels or {})
                if labels.get(MANAGED_LABEL_KEY) == MANAGED_LABEL_VALUE:
                    targets.append(sandbox)
        else:
            for sid in args.sandbox_ids:
                targets.append(client.v0.get(sid))

        for sandbox in targets:
            if endpoint and ztd_bin and prod_dir and ztd_bin.is_file() and prod_dir.is_dir():
                try:
                    host_res = sandbox.process.exec("hostname", timeout=10)
                    hostname = host_res.result.strip().splitlines()[-1].strip() if host_res.exit_code == 0 else ""
                    if hostname:
                        ops_raw = run_ztd_cli(ztd_bin, prod_dir, endpoint, ["operator", "list", "--json"])
                        active_op = find_active_operator_by_hostname(parse_json_payload(ops_raw, "operator list"), hostname)
                        if active_op:
                            op_id = str(active_op.get("operator_id") or active_op.get("id") or "")
                            if op_id:
                                run_ztd_cli(ztd_bin, prod_dir, endpoint, ["operator", "terminate", op_id, "--reason", f"daytona-down:{sandbox.id}"])
                except Exception as exc:
                    sys.stderr.write(f"[ztd] warning: could not terminate Gateway operator for {sandbox.id}: {exc}\n")
            sys.stderr.write(f"[daytona] deleting sandbox {sandbox.id} ({sandbox.name})...\n")
            client.v0.delete(sandbox, timeout=60)
            deleted.append(sandbox.id)

    if args.json:
        sys.stdout.write(json.dumps({"deleted": deleted}, indent=2) + "\n")
    else:
        for sid in deleted:
            sys.stdout.write(f"deleted {sid}\n")
    return 0


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="daytona_operator.py",
        description="Manage Daytona-hosted outbound ztd Operators.",
    )
    parser.add_argument(
        "--api-key-file",
        default=None,
        help="Path to file containing DAYTONA_API_KEY (raw key or KEY=VALUE env file); defaults to DAYTONA_API_KEY env var.",
    )
    sub = parser.add_subparsers(dest="command", required=True)

    up = sub.add_parser("up", help="Create and enroll one or more Daytona-hosted ztd Operators.")
    up.add_argument("--role", choices=VALID_ROLES, default="data", help="Operator role: data (CPU), inference (GPU + Ollama/llama.cpp), or hosted (isolated CPU VM for one hosted API provider).")
    up.add_argument("--provider", choices=VALID_HOSTED_PROVIDERS, default=None, help="Hosted inference provider class when --role hosted (one isolated Daytona VM per provider).")
    up.add_argument("--provider-key-file", default=None, help="Path to env/key file containing the hosted provider API key (defaults to KEY=VALUE lookup in --api-key-file, then environment, when --role hosted).")
    up.add_argument("--backend", choices=VALID_INFERENCE_BACKENDS, default=None, help="Inference backend for --role inference: ztd-engine (built-in in-process), llamacpp (managed llama-server), or ollama.")
    up.add_argument("--endpoint", required=True, help="Gateway HTTPS/mTLS endpoint (e.g. gateway.example.com).")
    up.add_argument("--prod-dir", required=True, help="Local owner CLI working directory (e.g. ~/ztd-prod).")
    up.add_argument("--ztd-bin", default="./bin/ztd-linux-amd64", help="Path to linux/amd64 ztd binary.")
    up.add_argument("--count", type=int, default=1, help="Number of sandboxes to provision (1-20).")
    up.add_argument("--capabilities", default=None, help="Comma-separated operator capabilities (default matches --role).")
    up.add_argument("--name", default=None, help="Sandbox name prefix (default: ztd-<role>).")
    up.add_argument("--image", default=None, help="Base container image override.")
    up.add_argument("--cpu", type=int, default=None, help="vCPU count.")
    up.add_argument("--memory", type=int, default=None, help="RAM in GiB.")
    up.add_argument("--disk", type=int, default=None, help="Disk in GiB.")
    up.add_argument("--gpu", type=int, default=None, help="GPU count (default 1 for inference, 0 for data).")
    up.add_argument("--gpu-type", choices=VALID_GPU_TYPES, default=None, help="GPU model when --gpu >= 1 (default: RTX-4090).")
    up.add_argument("--auto-stop", type=int, default=DEFAULT_AUTO_STOP_MINUTES, help="Idle auto-stop minutes (0 disables).")
    up.add_argument("--auto-delete", type=int, default=None, help="Auto-delete minutes after stop (default: 0 for GPU sandboxes, 60 for CPU; -1 disables on CPU).")
    up.add_argument("--pull-model", action="append", default=[], help="Ollama model tag to pull when --role inference --backend ollama (repeatable).")
    up.add_argument("--gguf-file", action="append", default=[], help="Local .gguf model file to upload into /workspace/models when --backend llamacpp or --backend ztd-engine (repeatable).")
    up.add_argument("--gguf-url", action="append", default=[], help="HTTPS URL of a .gguf model file to download into /workspace/models when --backend llamacpp or --backend ztd-engine (repeatable).")
    up.add_argument("--llamacpp-server-bin", default=None, help="Explicit path to llama-server inside sandbox (default: auto-detect /app/llama-server or PATH).")
    up.add_argument("--llamacpp-port", type=int, default=DEFAULT_LLAMACPP_PORT, help="Managed llama-server loopback port (default: 11480).")
    up.add_argument("--llamacpp-ctx-size", type=int, default=DEFAULT_LLAMACPP_CTX_SIZE, help="Managed llama-server --ctx-size (default: 65536).")
    up.add_argument("--llamacpp-gpu-layers", default=None, help="Managed llama-server --gpu-layers (default: all with GPU, 0 on CPU).")
    up.add_argument("--llamacpp-parallel", type=int, default=DEFAULT_LLAMACPP_PARALLEL, help="Managed llama-server --parallel slots (default: 1).")
    up.add_argument("--llamacpp-models-max", type=int, default=DEFAULT_LLAMACPP_MODELS_MAX, help="Managed llama-server --models-max (default: 1).")
    up.add_argument("--inference-keep-alive", default=DEFAULT_INFERENCE_KEEP_ALIVE, help="Inference keep-alive duration (default: -1).")
    up.add_argument("--decision-only", action="store_true", help="Reserve this Inference Operator for System One decision requests only.")
    up.add_argument("--decision-model", action="append", default=[], help="Decision model tag served by this Operator (repeatable).")
    up.add_argument("--allow-hosted-decision", action="store_true", help="Allow hosted System One Jev decision requests.")
    up.add_argument("--auto-approve", action="store_true", help="Approve pending Operator enrollment automatically via local owner CLI.")
    up.add_argument("--wait-timeout", type=int, default=DEFAULT_WAIT_TIMEOUT_SECONDS, help="Seconds to wait for Operator enrollment.")
    up.add_argument("--json", action="store_true", help="Emit JSON output.")

    ls = sub.add_parser("list", help="List Daytona-hosted ztd Operator sandboxes.")
    ls.add_argument("--all", action="store_true", help="Include sandboxes not labeled managed-by=ztd-daytona-operator.")
    ls.add_argument("--json", action="store_true", help="Emit JSON output.")

    logs = sub.add_parser("logs", help="Fetch ztd-operator session logs from a Daytona sandbox.")
    logs.add_argument("sandbox_id", help="Daytona sandbox ID.")

    keepalive = sub.add_parser(
        "keepalive",
        help="Refresh Daytona activity timers via refresh_activity() while Operators/evals are actively working, keeping auto-stop/auto-delete enabled as a safety net.",
    )
    keepalive.add_argument("sandbox_ids", nargs="*", help="Daytona sandbox ID(s) to keep alive.")
    keepalive.add_argument("--all", action="store_true", help="Keep alive all sandboxes labeled managed-by=ztd-daytona-operator.")
    keepalive.add_argument(
        "--interval",
        type=int,
        default=DEFAULT_KEEPALIVE_INTERVAL_SECONDS,
        help=f"Seconds between refresh_activity() passes (default: {DEFAULT_KEEPALIVE_INTERVAL_SECONDS}, valid {MIN_KEEPALIVE_INTERVAL_SECONDS}..{MAX_KEEPALIVE_INTERVAL_SECONDS}).",
    )
    keepalive.add_argument("--while-pid", type=int, default=None, help="Exit immediately once this local PID is no longer alive (ties keepalive lifetime to a runner/queue process).")
    keepalive.add_argument("--endpoint", default=None, help="Optional Gateway endpoint; only refresh sandboxes whose Operator is active on the Gateway.")
    keepalive.add_argument("--prod-dir", default=None, help="Local owner CLI working directory (required when --endpoint is set).")
    keepalive.add_argument("--ztd-bin", default="./bin/ztd-linux-amd64", help="Path to local ztd binary (used when --endpoint is set).")
    keepalive.add_argument("--while-runs-active", action="store_true", help="Requires --endpoint: only refresh sandboxes while at least one eval run is running/queued/scheduled.")
    keepalive.add_argument("--max-duration", type=int, default=0, help="Optional wall-clock cap in seconds (0 = unlimited).")
    keepalive.add_argument("--once", action="store_true", help="Run a single refresh pass and exit.")
    keepalive.add_argument("--json", action="store_true", help="Emit JSON summary to stdout for each pass.")

    down = sub.add_parser("down", help="Delete Daytona Operator sandbox(es) and optionally terminate them on the Gateway.")
    down.add_argument("sandbox_ids", nargs="*", help="Daytona sandbox ID(s) to delete.")
    down.add_argument("--all", action="store_true", help="Delete all sandboxes labeled managed-by=ztd-daytona-operator.")
    down.add_argument("--endpoint", default=None, help="Gateway endpoint for terminating Operator records before deletion.")
    down.add_argument("--prod-dir", default=None, help="Local owner CLI working directory.")
    down.add_argument("--ztd-bin", default="./bin/ztd-linux-amd64", help="Path to local ztd binary.")
    down.add_argument("--json", action="store_true", help="Emit JSON output.")
    return parser


def main(argv: Sequence[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    try:
        if args.command == "up":
            return cmd_up(args)
        if args.command == "list":
            return cmd_list(args)
        if args.command == "logs":
            return cmd_logs(args)
        if args.command == "keepalive":
            return cmd_keepalive(args)
        if args.command == "down":
            return cmd_down(args)
        raise OperatorUsageError(f"unknown command: {args.command}")
    except OperatorUsageError as exc:
        sys.stderr.write(f"error: {exc}\n")
        return 2
    except OperatorLauncherError as exc:
        sys.stderr.write(f"error: {exc}\n")
        return 1
    except KeyboardInterrupt:
        sys.stderr.write("error: interrupted\n")
        return 130
    except Exception as exc:
        sys.stderr.write(f"error: {type(exc).__name__}: {exc}\n")
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
