#!/usr/bin/env python3
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Fail-closed validation and mirror verification for ZTD's compiled-in model manifest.

Used by `make models-check`, `make models-verify-mirrors`, `make release`
(`scripts/release.sh`), and `scripts/release-preflight.sh` to guarantee that:

1. `internal/services/inference/model_manifest.json` passes strict schema,
   64-hex SHA-256, GGUF expectation, HTTPS-only mirror, license, and profile
   referential integrity checks (offline, zero network).
2. Every pinned mirror URL is publicly reachable over anonymous HTTPS (no auth,
   HTTPS-only redirects), serves the exact pinned `Content-Length`, and—when
   Hugging Face Hub returns `X-Linked-Etag`—matches the exact pinned SHA-256
   before `make release` pushes a tag.
"""

from __future__ import annotations

import argparse
import json
import math
import re
import ssl
import sys
import urllib.error
import urllib.parse
import urllib.request
from collections.abc import Callable, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Any

DEFAULT_MANIFEST_REL_PATH = Path("internal/services/inference/model_manifest.json")
SHA256_RE = re.compile(r"^[0-9a-f]{64}$")
MODEL_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$")
SEMVER_RELEASE_RE = re.compile(r"^v[0-9]+\.[0-9]+\.[0-9]+$")
VALID_ROLES = frozenset({"arbiter", "dash", "primary", "edge"})
VALID_MODES = frozenset({"hybrid", "sovereign"})
VALID_PROFILES = frozenset({"local-pro", "local-16g", "local-8g", "local-edge"})
VALID_KV_TYPES = frozenset({"f32", "f16", "bf16", "q8_0", "q4_0", "q4_1", "iq4_nl", "q5_0", "q5_1"})
VALID_FLASH_ATTN = frozenset({"auto", "on", "off"})
MAX_DECISION_CTX_SIZE = 8192
MAX_REDIRECTS = 5
FORBIDDEN_MIRROR_SUBSTRINGS = ("/home/", "127.0.0.1", "localhost", "beepboop", "livingroom", "ztd-prod-ops")


@dataclass(frozen=True)
class MirrorHeadResult:
    url: str
    final_url: str
    status: int
    content_length: int | None
    linked_sha256: str | None


class _HTTPSOnlyRedirectHandler(urllib.request.HTTPRedirectHandler):
    def __init__(self, max_redirects: int = MAX_REDIRECTS) -> None:
        super().__init__()
        self._max_redirects = max_redirects
        self._redirects = 0

    def redirect_request(self, req: Any, fp: Any, code: int, msg: str, headers: Any, newurl: str) -> Any:
        self._redirects += 1
        if self._redirects > self._max_redirects:
            raise urllib.error.HTTPError(newurl, code, f"exceeded {self._max_redirects} redirects", headers, fp)
        resolved = urllib.parse.urljoin(req.full_url, newurl)
        url_err = _validate_https_url(resolved)
        if url_err:
            raise ValueError(f"disallowed redirect target: {url_err}")
        new_req = super().redirect_request(req, fp, code, msg, headers, resolved)
        if new_req is not None:
            new_req.method = req.get_method()
        return new_req


def _is_valid_gpu_layers(value: Any) -> bool:
    if not isinstance(value, str):
        return False
    if value in ("auto", "all"):
        return True
    return value.isascii() and value.isdigit()


def _validate_https_url(url: str) -> str | None:
    parsed = urllib.parse.urlsplit(url)
    if parsed.username is not None or parsed.password is not None or "@" in parsed.netloc:
        return "mirror url must not embed credentials"
    if parsed.scheme != "https" or not parsed.netloc or not parsed.hostname:
        return f"mirror url {url!r} must use https with a host"
    try:
        port = parsed.port
    except ValueError:
        return f"mirror url {url!r} has an invalid port"
    if port is not None and not (1 <= port <= 65535):
        return f"mirror url {url!r} has port out of range (1..65535)"
    lowered = url.lower()
    for forbidden in FORBIDDEN_MIRROR_SUBSTRINGS:
        if forbidden in lowered:
            return f"mirror url {url!r} contains disallowed host/path substring {forbidden!r}"
    return None


def validate_manifest_data(manifest: Any) -> list[str]:
    """Return a list of schema/integrity violations (empty means valid)."""
    errors: list[str] = []
    if not isinstance(manifest, dict):
        return ["manifest root must be a JSON object"]

    schema_version = manifest.get("schema_version")
    if not isinstance(schema_version, str) or not schema_version.strip():
        errors.append("schema_version must be a non-empty string")

    release = manifest.get("release")
    if not isinstance(release, str) or not SEMVER_RELEASE_RE.match(release):
        errors.append(f"release must match vX.Y.Z, got {release!r}")

    artifacts = manifest.get("artifacts")
    if not isinstance(artifacts, list) or not artifacts:
        errors.append("artifacts must be a non-empty list")
        return errors

    artifacts_by_id: dict[str, dict[str, Any]] = {}
    for idx, art in enumerate(artifacts):
        if not isinstance(art, dict):
            errors.append(f"artifacts[{idx}] must be an object")
            continue
        aid = art.get("id")
        if not isinstance(aid, str) or not MODEL_ID_RE.match(aid):
            errors.append(f"artifacts[{idx}].id invalid: {aid!r}")
            continue
        if aid in artifacts_by_id:
            errors.append(f"duplicate artifact id: {aid!r}")
            continue
        role = art.get("role")
        if role not in VALID_ROLES:
            errors.append(f"artifact {aid!r}: invalid role {role!r}")
        display_name = art.get("display_name")
        if not isinstance(display_name, str) or not display_name.strip():
            errors.append(f"artifact {aid!r}: display_name is required")
        filename = art.get("filename")
        if (
            not isinstance(filename, str)
            or "/" in filename
            or "\\" in filename
            or filename in ("", ".", "..")
            or not filename.endswith(".gguf")
        ):
            errors.append(f"artifact {aid!r}: filename {filename!r} must be a bare .gguf filename")
        size_bytes = art.get("size_bytes")
        if not isinstance(size_bytes, int) or isinstance(size_bytes, bool) or size_bytes <= 0:
            errors.append(f"artifact {aid!r}: size_bytes must be a positive integer")
        sha256 = art.get("sha256")
        if not isinstance(sha256, str) or not SHA256_RE.match(sha256):
            errors.append(f"artifact {aid!r}: sha256 must be 64 lowercase hex characters")
        license_id = art.get("license")
        if license_id != "Apache-2.0":
            errors.append(f"artifact {aid!r}: license must be 'Apache-2.0', got {license_id!r}")
        est_vram = art.get("est_vram_mib")
        if not isinstance(est_vram, int) or isinstance(est_vram, bool) or est_vram <= 0:
            errors.append(f"artifact {aid!r}: est_vram_mib must be a positive integer")

        gguf = art.get("gguf")
        if not isinstance(gguf, dict):
            errors.append(f"artifact {aid!r}: gguf metadata expectations required")
        else:
            if not isinstance(gguf.get("architecture"), str) or not gguf["architecture"].strip():
                errors.append(f"artifact {aid!r}: gguf.architecture is required")
            if not isinstance(gguf.get("quantization"), str) or not gguf["quantization"].strip():
                errors.append(f"artifact {aid!r}: gguf.quantization is required")
            if role == "arbiter":
                dt = gguf.get("decision_type")
                if not isinstance(dt, str) or not dt.strip():
                    errors.append(f"arbiter artifact {aid!r}: gguf.decision_type is required")

        mirrors = art.get("mirrors")
        if not isinstance(mirrors, list) or not mirrors:
            errors.append(f"artifact {aid!r}: at least one HTTPS mirror is required")
        else:
            for m_idx, mirror in enumerate(mirrors):
                if not isinstance(mirror, dict):
                    errors.append(f"artifact {aid!r}: mirrors[{m_idx}] must be an object")
                    continue
                mname = mirror.get("name")
                murl = mirror.get("url")
                if not isinstance(mname, str) or not mname.strip():
                    errors.append(f"artifact {aid!r}: mirrors[{m_idx}].name is required")
                if not isinstance(murl, str):
                    errors.append(f"artifact {aid!r}: mirrors[{m_idx}].url must be a string")
                else:
                    url_err = _validate_https_url(murl)
                    if url_err:
                        errors.append(f"artifact {aid!r}: {url_err}")

        artifacts_by_id[aid] = art

    profiles = manifest.get("profiles")
    if not isinstance(profiles, list) or not profiles:
        errors.append("profiles must be a non-empty list")
        return errors

    seen_profiles: set[str] = set()
    for idx, prof in enumerate(profiles):
        if not isinstance(prof, dict):
            errors.append(f"profiles[{idx}] must be an object")
            continue
        pid = prof.get("id")
        if pid not in VALID_PROFILES:
            errors.append(f"profiles[{idx}].id invalid: {pid!r}")
            continue
        if pid in seen_profiles:
            errors.append(f"duplicate profile id: {pid!r}")
            continue
        seen_profiles.add(pid)
        display_name = prof.get("display_name")
        if not isinstance(display_name, str) or not display_name.strip():
            errors.append(f"profile {pid!r}: display_name is required")
        ctx_size = prof.get("ctx_size")
        dec_ctx = prof.get("decision_ctx_size")
        if not isinstance(ctx_size, int) or isinstance(ctx_size, bool) or ctx_size <= 0:
            errors.append(f"profile {pid!r}: ctx_size must be positive")
        if not isinstance(dec_ctx, int) or isinstance(dec_ctx, bool) or dec_ctx <= 0 or dec_ctx > MAX_DECISION_CTX_SIZE:
            errors.append(f"profile {pid!r}: decision_ctx_size must be in 1..{MAX_DECISION_CTX_SIZE}")
        if prof.get("kv_cache_type") not in VALID_KV_TYPES:
            errors.append(f"profile {pid!r}: unsupported kv_cache_type {prof.get('kv_cache_type')!r}")
        if prof.get("flash_attn") not in VALID_FLASH_ATTN:
            errors.append(f"profile {pid!r}: unsupported flash_attn {prof.get('flash_attn')!r}")
        if not _is_valid_gpu_layers(prof.get("gpu_layers")):
            errors.append(f"profile {pid!r}: invalid gpu_layers {prof.get('gpu_layers')!r}")
        models_max = prof.get("models_max")
        if not isinstance(models_max, int) or isinstance(models_max, bool) or models_max <= 0:
            errors.append(f"profile {pid!r}: models_max must be positive")
        supported_modes = prof.get("supported_modes")
        if not isinstance(supported_modes, list) or not supported_modes or any(m not in VALID_MODES for m in supported_modes):
            errors.append(f"profile {pid!r}: invalid supported_modes {supported_modes!r}")
            supported_modes = []
        roles = prof.get("roles")
        if not isinstance(roles, list) or not roles:
            errors.append(f"profile {pid!r}: roles must be a non-empty list")
            continue
        for r_idx, binding in enumerate(roles):
            if not isinstance(binding, dict):
                errors.append(f"profile {pid!r}: roles[{r_idx}] must be an object")
                continue
            b_role = binding.get("role")
            b_aid = binding.get("artifact_id")
            b_modes = binding.get("modes")
            if b_aid not in artifacts_by_id:
                errors.append(f"profile {pid!r}: unknown artifact_id {b_aid!r}")
                continue
            if artifacts_by_id[b_aid].get("role") != b_role:
                errors.append(f"profile {pid!r}: artifact {b_aid!r} role mismatch ({b_role!r})")
            if not isinstance(b_modes, list) or not b_modes or any(m not in supported_modes for m in b_modes):
                errors.append(f"profile {pid!r}: binding {b_aid!r} modes {b_modes!r} must be a subset of supported_modes")

    return errors


def load_manifest(path: Path) -> dict[str, Any]:
    raw = path.read_text(encoding="utf-8")
    data = json.loads(raw)
    if not isinstance(data, dict):
        raise ValueError(f"{path}: expected JSON object")
    return data


def _extract_linked_sha256(headers: Any) -> str | None:
    for key in ("X-Linked-Etag", "x-linked-etag"):
        val = headers.get(key)
        if val:
            cleaned = val.strip().strip('"').lower()
            if SHA256_RE.match(cleaned):
                return cleaned
    return None


def probe_mirror_head(url: str, timeout: float = 20.0) -> MirrorHeadResult:
    """Perform an anonymous HTTPS HEAD request with HTTPS-only redirect handling."""
    url_err = _validate_https_url(url)
    if url_err:
        raise ValueError(url_err)

    ctx = ssl.create_default_context()
    ctx.minimum_version = ssl.TLSVersion.TLSv1_2
    opener = urllib.request.build_opener(
        urllib.request.HTTPSHandler(context=ctx),
        _HTTPSOnlyRedirectHandler(MAX_REDIRECTS),
    )

    # First check initial response without following redirects to capture
    # Hugging Face Hub's X-Linked-Etag / X-Linked-Size headers, then follow
    # HTTPS redirects for final Content-Length if needed.
    req = urllib.request.Request(url, method="HEAD", headers={"User-Agent": "ztd-release-models/1.0"})
    with opener.open(req, timeout=timeout) as resp:
        status = getattr(resp, "status", resp.getcode())
        cl_raw = resp.headers.get("Content-Length")
        cl = int(cl_raw) if cl_raw is not None and cl_raw.isascii() and cl_raw.isdigit() else None
        linked_sha = _extract_linked_sha256(resp.headers)
        final_url = resp.geturl()
        final_err = _validate_https_url(final_url)
        if final_err:
            raise ValueError(f"disallowed final URL: {final_err}")
        return MirrorHeadResult(
            url=url,
            final_url=final_url,
            status=status,
            content_length=cl,
            linked_sha256=linked_sha,
        )


def _probe_hf_initial_linked_sha256(url: str, timeout: float = 20.0) -> str | None:
    """Inspect a non-redirected HEAD on Hugging Face Hub for X-Linked-Etag."""
    url_err = _validate_https_url(url)
    if url_err:
        raise ValueError(url_err)

    class _NoRedirect(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, req: Any, fp: Any, code: int, msg: str, headers: Any, newurl: str) -> Any:
            return None

    ctx = ssl.create_default_context()
    ctx.minimum_version = ssl.TLSVersion.TLSv1_2
    opener = urllib.request.build_opener(urllib.request.HTTPSHandler(context=ctx), _NoRedirect())
    req = urllib.request.Request(url, method="HEAD", headers={"User-Agent": "ztd-release-models/1.0"})
    try:
        with opener.open(req, timeout=timeout) as resp:
            return _extract_linked_sha256(resp.headers)
    except urllib.error.HTTPError as exc:
        with exc:
            if exc.code in (301, 302, 303, 307, 308):
                return _extract_linked_sha256(exc.headers)
            raise


def _is_huggingface_host(url: str) -> bool:
    host = (urllib.parse.urlsplit(url).hostname or "").lower()
    return host == "huggingface.co" or host.endswith(".huggingface.co")


def verify_mirrors(
    manifest: dict[str, Any],
    *,
    head_fn: Callable[[str], MirrorHeadResult] | None = None,
    hf_etag_fn: Callable[[str], str | None] | None = None,
) -> list[str]:
    """Verify every manifest artifact's compiled-in HTTPS mirrors are live and byte/SHA-exact."""
    probe = head_fn or probe_mirror_head
    probe_etag = hf_etag_fn or _probe_hf_initial_linked_sha256

    failures: list[str] = []
    for art in manifest["artifacts"]:
        aid = art["id"]
        want_size = art["size_bytes"]
        want_sha = art["sha256"]
        mirrors = art["mirrors"]
        if not mirrors:
            failures.append(f"{aid}: no mirrors configured")
            continue

        mirror_errs: list[str] = []
        for mirror in mirrors:
            murl = mirror["url"]
            try:
                head = probe(murl)
                if head.status != 200:
                    mirror_errs.append(f"{mirror['name']} ({murl}): HTTP {head.status}")
                    continue
                if head.content_length != want_size:
                    mirror_errs.append(
                        f"{mirror['name']} ({murl}): Content-Length {head.content_length} != pinned {want_size}"
                    )
                    continue
                is_hf = _is_huggingface_host(murl)
                linked_sha = head.linked_sha256
                if linked_sha is None and is_hf:
                    linked_sha = probe_etag(murl)
                if is_hf and linked_sha is None:
                    mirror_errs.append(
                        f"{mirror['name']} ({murl}): missing required remote LFS SHA-256 (X-Linked-Etag)"
                    )
                    continue
                if linked_sha is not None and linked_sha != want_sha:
                    mirror_errs.append(
                        f"{mirror['name']} ({murl}): remote LFS SHA-256 {linked_sha} != pinned {want_sha}"
                    )
                    continue
            except Exception as exc:  # noqa: BLE001 - aggregated fail-closed report
                mirror_errs.append(f"{mirror['name']} ({murl}): {exc}")

        if mirror_errs:
            failures.append(f"{aid}: mirror verification failed ({'; '.join(mirror_errs)})")
    return failures


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--manifest",
        type=Path,
        default=DEFAULT_MANIFEST_REL_PATH,
        help=f"Path to model_manifest.json (default: {DEFAULT_MANIFEST_REL_PATH})",
    )
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("validate-manifest", help="Offline schema, SHA-256, GGUF, license, and profile check")
    p_verify = sub.add_parser("verify-mirrors", help="Validate manifest and verify public HTTPS mirrors")
    p_verify.add_argument("--timeout", type=float, default=20.0, help="Per-request HTTP timeout in seconds")
    return parser


def main(argv: Sequence[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    if args.command == "verify-mirrors":
        if not math.isfinite(args.timeout) or args.timeout <= 0:
            print(
                f"release-models: invalid --timeout {args.timeout!r}: must be a finite positive number",
                file=sys.stderr,
            )
            return 2

    try:
        manifest = load_manifest(args.manifest)
    except Exception as exc:  # noqa: BLE001
        print(f"release-models: error loading {args.manifest}: {exc}", file=sys.stderr)
        return 1

    schema_errors = validate_manifest_data(manifest)
    if schema_errors:
        for err in schema_errors:
            print(f"release-models: manifest error: {err}", file=sys.stderr)
        return 1

    if args.command == "validate-manifest":
        print(
            f"release-models: manifest OK ({len(manifest['artifacts'])} artifacts, "
            f"{len(manifest['profiles'])} profiles, release {manifest['release']})",
            file=sys.stderr,
        )
        return 0

    if args.command == "verify-mirrors":
        failures = verify_mirrors(
            manifest,
            head_fn=lambda u: probe_mirror_head(u, timeout=args.timeout),
            hf_etag_fn=lambda u: _probe_hf_initial_linked_sha256(u, timeout=args.timeout),
        )
        if failures:
            for fail in failures:
                print(f"release-models: mirror verification failed: {fail}", file=sys.stderr)
            return 1
        print(
            f"release-models: verified {len(manifest['artifacts'])} public HTTPS model mirror(s) "
            f"(release {manifest['release']})",
            file=sys.stderr,
        )
        return 0

    return 2


if __name__ == "__main__":
    raise SystemExit(main())
