#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.12"
# dependencies = [
#   "huggingface_hub>=1.5.0",
#   "pyarrow>=19.0.0",
# ]
# ///
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0

"""Release, verify, and publish ztd Apache 2.0 datasets to Hugging Face.

Publishes immutable versioned artifacts to Hugging Face Storage Buckets
(hf://buckets/<org>/<bucket>) and syncs a companion Apache 2.0 Dataset Card
repository (https://huggingface.co/datasets/<org>/<repo>) with YAML metadata,
LICENSE/NOTICE, and signed release manifests.

Subcommands:
  validate-catalog   Validate eval/datasets-release.json schema, digests, and denylists.
  check              Verify HF bucket (and optional dataset repo) credentials before building.
  check-freshness    Compare local host datasets, proofs, and verified runs against catalog.
  stage-local        Export verified publishable eval runs, proofs, and curated post-train
                     datasets from the campaign host, upload to private HF staging bucket,
                     and update eval/datasets-release.json with pinned SHA-256 digests.
  build-tier1        Deterministically build Tier 1 in-repo benchmarks and built-in suites.
  verify-staging     Verify every pinned catalog artifact against HF staging and public buckets.
  verify-set         Verify a staged release set offline (digests, revision, cosign bundles).
  publish            Stream-verify and publish immutable objects, BOM, latest.json, and card.
  promote            Verify an already-uploaded release version and update latest.json.
  sync-dataset-card  Render, validate, and publish the Apache 2.0 HF Dataset Card repo.
  clean-rehearsal    Remove only an isolated _rehearsal/<run>-<attempt>/ namespace.
  verify-public      Verify public anonymous access (token=False), cosign signature, and card.

Stream discipline:
  - Human progress and diagnostics go strictly to sys.stderr.
  - Machine-readable JSON summaries go strictly to sys.stdout.
"""

from __future__ import annotations

import argparse
import fnmatch
import hashlib
import json
import os
from pathlib import Path
import re
import shlex
import shutil
import subprocess
import sys
import tempfile
from collections.abc import Iterable, Sequence
from dataclasses import asdict, dataclass
from datetime import datetime, timezone
from typing import Any, Protocol

BOM_SCHEMA_VERSION = 1
CATALOG_SCHEMA_VERSION = 1
DEFAULT_CATALOG_PATH = Path("eval/datasets-release.json")
DEFAULT_NOTICE_PATH = Path("eval/NOTICE")
DEFAULT_LICENSE_PATH = Path("LICENSE")
OIDC_ISSUER = "https://token.actions.githubusercontent.com"
COSIGN_WORKFLOW_PATH = "https://github.com/zerotrustdata/ztd/.github/workflows/release-datasets.yml"

SHA256_RE = re.compile(r"^[0-9a-f]{64}$")
SEMVER_RE = re.compile(r"^[0-9]+\.[0-9]+\.[0-9]+$")
GIT_SHA_RE = re.compile(r"^[0-9a-f]{40}$")
BUCKET_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$")
SAFE_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]*$")
REHEARSAL_NS_RE = re.compile(r"^_rehearsal/[0-9]+-[0-9]+$")

FORBIDDEN_FILENAMES = frozenset(
    {
        "signing-key.mldsa65",
        "ingest-token",
        "export-config.json",
        "mirror.db",
        "mirror.db-wal",
        "mirror.db-shm",
        "campaign_export.sqlite",
        ".env",
    }
)
FORBIDDEN_SUFFIXES = (
    ".ps1",
    ".sh",
    ".key",
    ".pem",
    ".crt",
    ".p12",
    ".pfx",
    ".secret",
    ".db",
    ".sqlite",
    ".sqlite3",
    ".sqlite3-journal",
    "-wal",
    "-shm",
)
FORBIDDEN_DIR_NAMES = frozenset({".ztd", ".git", ".venv", "__pycache__", "remote-logs", "node_modules"})

PEM_BEGIN_RE = re.compile(r"-----BEGIN (?:RSA |EC |OPENSSH |DSA |ENCRYPTED )?PRIVATE KEY-----")
PEM_INLINE_BODY_RE = re.compile(
    r"-----BEGIN (?:RSA |EC |OPENSSH |DSA |ENCRYPTED )?PRIVATE KEY-----"
    r"(?:(?:\\r)?\\n|\r?\n)+"
    r"(?:(?:Proc-Type|DEK-Info):[^\n\\]+(?:(?:\\r)?\\n|\r?\n)+)*"
    r"[A-Za-z0-9+/]{32,}"
)
PEM_BASE64_LINE_RE = re.compile(r"^[A-Za-z0-9+/]{32,}={0,2}$")
PEM_HEADER_META_RE = re.compile(r"^(?:Proc-Type|DEK-Info):\s*")

SECRET_LEAK_PATTERNS: tuple[tuple[str, re.Pattern[str]], ...] = (
    ("private_key_pem", PEM_INLINE_BODY_RE),
    ("hf_token", re.compile(r"\bhf_[A-Za-z0-9]{20,}\b")),
    ("github_token", re.compile(r"\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b")),
    ("github_pat", re.compile(r"\bgithub_pat_[A-Za-z0-9_]{20,}\b")),
    ("anthropic_key", re.compile(r"\bsk-ant-[A-Za-z0-9_-]{20,}\b")),
    ("aws_access_key", re.compile(r"\bAKIA[0-9A-Z]{16}\b")),
)
HOST_LEAK_PATTERNS: tuple[tuple[str, re.Pattern[str]], ...] = (
    ("ssh_auth_sock", re.compile(r"\bSSH_AUTH_SOCK=")),
    ("windows_user_path", re.compile(r"[A-Za-z]:\\Users\\[^\\\s\"']+")),
    ("ztd_internal_state_path", re.compile(r"/\.ztd/(?:public-feed|vault|keystore)/")),
)
TEXT_SCAN_SUFFIXES = frozenset({".json", ".jsonl", ".csv", ".md", ".txt", ".yaml", ".yml"})
MAX_SCAN_FILE_BYTES = 256 * 1024 * 1024  # 256 MiB per file safety bound
BATCH_MAX_FILES = 100
BATCH_MAX_BYTES = 128 * 1024 * 1024  # 128 MiB bounded scratch budget per transfer batch


class DatasetReleaseError(RuntimeError):
    """Raised when a release gate or bucket operation fails closed."""


class ValidationError(ValueError):
    """Raised on schema, argument, or policy validation failures (exit code 2)."""


@dataclass(frozen=True)
class Tier1Source:
    id: str
    source_path: str
    dest_prefix: str
    include_globs: tuple[str, ...]
    license: str
    description: str


@dataclass(frozen=True)
class Tier1Config:
    export_builtin_suites: bool
    web_replay_suites: tuple[str, ...]
    in_repo_sources: tuple[Tier1Source, ...]


@dataclass(frozen=True)
class CuratedPosttrainSource:
    id: str
    track: str
    source_dir: str
    include_files: tuple[str, ...]
    description: str


@dataclass(frozen=True)
class StagedFile:
    path: str
    sha256: str
    size_bytes: int
    rows: int | None = None


@dataclass(frozen=True)
class StagedEvalRun:
    run_id: str
    campaign_id: str
    catalog_id: str
    release: str
    files: tuple[StagedFile, ...]
    models: tuple[str, ...] = ()


@dataclass(frozen=True)
class StagedProof:
    sha256: str
    size_bytes: int


@dataclass(frozen=True)
class StagedPosttrainDataset:
    id: str
    track: str
    revision_sha256: str
    description: str
    files: tuple[StagedFile, ...]


@dataclass(frozen=True)
class DatasetReleaseConfig:
    schema_version: int
    license: str
    hf_org: str
    public_bucket: str
    staging_bucket: str
    excluded_catalog_ids: tuple[str, ...]
    excluded_model_patterns: tuple[str, ...]
    tier1_benchmarks: Tier1Config
    curated_posttrain_sources: tuple[CuratedPosttrainSource, ...]
    staged_eval_runs: tuple[StagedEvalRun, ...]
    staged_proofs: tuple[StagedProof, ...]
    staged_posttrain_datasets: tuple[StagedPosttrainDataset, ...]
    staged_tables: tuple[StagedFile, ...]
    dataset_repo: str | None = None


@dataclass(frozen=True)
class BomArtifact:
    path: str
    sha256: str
    size_bytes: int
    tier: str
    license: str
    source: str  # "local" (Tier 1 / release docs) or "staging" (Tier 2-4)
    staging_path: str | None = None
    rows: int | None = None


@dataclass(frozen=True)
class BucketEntry:
    path: str
    size_bytes: int
    xet_hash: str | None = None


class BucketClient(Protocol):
    """Minimal storage bucket abstraction for Hugging Face Buckets and offline test fakes."""

    def list_tree(self, bucket_id: str, prefix: str | None = None) -> list[BucketEntry]: ...

    def download_bytes(self, bucket_id: str, remote_path: str) -> bytes | None: ...

    def download_file(self, bucket_id: str, remote_path: str, local_path: Path) -> bool: ...

    def download_files(
        self,
        bucket_id: str,
        items: Sequence[tuple[str, Path]],
        *,
        use_cached_metadata: bool = False,
    ) -> None: ...

    def upload_files(self, bucket_id: str, items: Sequence[tuple[Path | bytes, str]]) -> None: ...

    def delete_paths(self, bucket_id: str, remote_paths: Sequence[str]) -> None: ...


class HfBucketClient:
    """Hugging Face Storage Buckets client backed by huggingface_hub >= 1.5.0."""

    def __init__(self, token: str | bool | None) -> None:
        self._token = token
        self._entry_cache: dict[tuple[str, str], Any] = {}

    def _hub(self) -> Any:
        try:
            import huggingface_hub
        except ImportError as exc:
            raise DatasetReleaseError(
                "huggingface_hub>=1.5.0 is required for bucket operations; run via `uv run --script scripts/release_datasets.py`"
            ) from exc
        return huggingface_hub

    def list_tree(self, bucket_id: str, prefix: str | None = None) -> list[BucketEntry]:
        hub = self._hub()
        entries: list[BucketEntry] = []
        for item in hub.list_bucket_tree(bucket_id, prefix=prefix, recursive=True, token=self._token):
            if getattr(item, "type", None) == "directory":
                continue
            path = getattr(item, "path", None)
            size = getattr(item, "size", None)
            xet_hash_raw = getattr(item, "xet_hash", None)
            xet_hash = xet_hash_raw if isinstance(xet_hash_raw, str) and xet_hash_raw else None
            if isinstance(path, str) and isinstance(size, int):
                self._entry_cache[(bucket_id, path)] = item
                entries.append(BucketEntry(path=path, size_bytes=size, xet_hash=xet_hash))
        return entries

    def download_file(self, bucket_id: str, remote_path: str, local_path: Path) -> bool:
        hub = self._hub()
        local_path.parent.mkdir(parents=True, exist_ok=True)
        try:
            hub.download_bucket_files(
                bucket_id,
                files=[(remote_path, local_path)],
                raise_on_missing_files=True,
                token=self._token,
            )
            return True
        except Exception as exc:
            exc_name = type(exc).__name__
            if exc_name in {"EntryNotFoundError", "RemoteEntryNotFoundError", "FileNotFoundError"} or "404" in str(exc):
                return False
            raise DatasetReleaseError(f"failed to download {bucket_id}/{remote_path}: {exc}") from exc

    def download_files(
        self,
        bucket_id: str,
        items: Sequence[tuple[str, Path]],
        *,
        use_cached_metadata: bool = False,
    ) -> None:
        if not items:
            return
        hub = self._hub()
        files_arg: list[tuple[Any, Path]] = []
        for remote_path, local_path in items:
            local_path.parent.mkdir(parents=True, exist_ok=True)
            src: Any = self._entry_cache.get((bucket_id, remote_path), remote_path) if use_cached_metadata else remote_path
            files_arg.append((src, local_path))
        try:
            hub.download_bucket_files(
                bucket_id,
                files=files_arg,
                raise_on_missing_files=True,
                token=self._token,
            )
        except Exception as exc:
            raise DatasetReleaseError(
                f"failed to download batch of {len(items)} file(s) from {bucket_id}: {exc}"
            ) from exc

    def download_bytes(self, bucket_id: str, remote_path: str) -> bytes | None:
        with tempfile.TemporaryDirectory(prefix="ztd-hf-dl-") as tmp:
            dest = Path(tmp) / "obj"
            if not self.download_file(bucket_id, remote_path, dest):
                return None
            return dest.read_bytes()

    def upload_files(self, bucket_id: str, items: Sequence[tuple[Path | bytes, str]]) -> None:
        if not items:
            return
        hub = self._hub()
        hub.batch_bucket_files(bucket_id=bucket_id, add=list(items), token=self._token)
        for _src, remote_path in items:
            self._entry_cache.pop((bucket_id, remote_path), None)

    def delete_paths(self, bucket_id: str, remote_paths: Sequence[str]) -> None:
        if not remote_paths:
            return
        hub = self._hub()
        hub.batch_bucket_files(bucket_id=bucket_id, delete=list(remote_paths), token=self._token)
        for remote_path in remote_paths:
            self._entry_cache.pop((bucket_id, remote_path), None)


class LocalBucketClient:
    """Directory-backed BucketClient for offline integration and rehearsal tests."""

    def __init__(self, root: Path) -> None:
        self._root = root.resolve()

    def _bucket_root(self, bucket_id: str) -> Path:
        validate_bucket_id(bucket_id)
        return safe_join(self._root, bucket_id)

    def list_tree(self, bucket_id: str, prefix: str | None = None) -> list[BucketEntry]:
        broot = self._bucket_root(bucket_id)
        if not broot.exists():
            return []
        entries: list[BucketEntry] = []
        norm_prefix = prefix.lstrip("/") if prefix else None
        for file_path in sorted(broot.rglob("*")):
            if not file_path.is_file():
                continue
            rel = file_path.relative_to(broot).as_posix()
            if norm_prefix and not rel.startswith(norm_prefix):
                continue
            entries.append(BucketEntry(path=rel, size_bytes=file_path.stat().st_size))
        return entries

    def download_file(self, bucket_id: str, remote_path: str, local_path: Path) -> bool:
        broot = self._bucket_root(bucket_id)
        src = safe_join(broot, remote_path)
        if not src.is_file():
            return False
        local_path.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(src, local_path)
        return True

    def download_files(
        self,
        bucket_id: str,
        items: Sequence[tuple[str, Path]],
        *,
        use_cached_metadata: bool = False,
    ) -> None:
        del use_cached_metadata
        for remote_path, local_path in items:
            if not self.download_file(bucket_id, remote_path, local_path):
                raise DatasetReleaseError(f"missing object in {bucket_id}: {remote_path}")

    def download_bytes(self, bucket_id: str, remote_path: str) -> bytes | None:
        broot = self._bucket_root(bucket_id)
        src = safe_join(broot, remote_path)
        if not src.is_file():
            return None
        return src.read_bytes()

    def upload_files(self, bucket_id: str, items: Sequence[tuple[Path | bytes, str]]) -> None:
        broot = self._bucket_root(bucket_id)
        for src, remote_path in items:
            dst = safe_join(broot, remote_path)
            dst.parent.mkdir(parents=True, exist_ok=True)
            tmp = dst.with_name(f".{dst.name}.tmp.{os.getpid()}")
            try:
                if isinstance(src, bytes):
                    tmp.write_bytes(src)
                else:
                    shutil.copyfile(src, tmp)
                os.replace(tmp, dst)
            finally:
                if tmp.exists():
                    tmp.unlink()

    def delete_paths(self, bucket_id: str, remote_paths: Sequence[str]) -> None:
        broot = self._bucket_root(bucket_id)
        for remote_path in remote_paths:
            dst = safe_join(broot, remote_path)
            if dst.is_file():
                dst.unlink()


class DatasetRepoClient(Protocol):
    """Minimal Hugging Face Dataset repository abstraction for card & manifest sync."""

    def check_access(self, repo_id: str) -> dict[str, Any]: ...

    def upload_files(
        self,
        repo_id: str,
        items: Sequence[tuple[Path | bytes, str]],
        commit_message: str,
    ) -> dict[str, Any]: ...

    def download_bytes(self, repo_id: str, remote_path: str) -> bytes | None: ...


class HfDatasetRepoClient:
    """Hugging Face Dataset repo client backed by huggingface_hub.HfApi."""

    def __init__(self, token: str | bool | None) -> None:
        self._token = token

    def _hub(self) -> Any:
        try:
            import huggingface_hub
        except ImportError as exc:
            raise DatasetReleaseError(
                "huggingface_hub>=1.5.0 is required for dataset repo operations; "
                "run via `uv run --script scripts/release_datasets.py`"
            ) from exc
        return huggingface_hub

    def _api(self) -> Any:
        hub = self._hub()
        return hub.HfApi(token=self._token)

    def check_access(self, repo_id: str) -> dict[str, Any]:
        validate_bucket_id(repo_id)
        api = self._api()
        try:
            info = api.repo_info(repo_id=repo_id, repo_type="dataset")
            return {"repo_id": repo_id, "exists": True, "private": bool(getattr(info, "private", False))}
        except Exception as exc:
            exc_name = type(exc).__name__
            if exc_name in {"RepositoryNotFoundError"} or "404" in str(exc):
                # Probe whether token can create/write the dataset repo
                try:
                    api.whoami()
                except Exception as who_exc:
                    raise DatasetReleaseError(
                        f"dataset repo {repo_id} not found and token auth check failed: {who_exc}"
                    ) from who_exc
                return {"repo_id": repo_id, "exists": False, "private": False}
            raise DatasetReleaseError(
                f"failed to verify access to HF dataset repo {repo_id}: {exc}"
            ) from exc

    def upload_files(
        self,
        repo_id: str,
        items: Sequence[tuple[Path | bytes, str]],
        commit_message: str,
    ) -> dict[str, Any]:
        validate_bucket_id(repo_id)
        if not items:
            return {"repo_id": repo_id, "uploaded": 0, "commit_url": None}
        hub = self._hub()
        api = self._api()
        api.create_repo(repo_id=repo_id, repo_type="dataset", private=False, exist_ok=True)
        operations = []
        for src, remote_path in items:
            norm = safe_rel_path(remote_path)
            payload: Path | bytes = src if isinstance(src, bytes) else Path(src)
            operations.append(hub.CommitOperationAdd(path_in_repo=norm, path_or_fileobj=payload))
        commit_info = api.create_commit(
            repo_id=repo_id,
            repo_type="dataset",
            operations=operations,
            commit_message=commit_message,
        )
        return {
            "repo_id": repo_id,
            "uploaded": len(operations),
            "commit_url": getattr(commit_info, "commit_url", None),
        }

    def download_bytes(self, repo_id: str, remote_path: str) -> bytes | None:
        validate_bucket_id(repo_id)
        norm = safe_rel_path(remote_path)
        hub = self._hub()
        with tempfile.TemporaryDirectory(prefix="ztd-hf-repo-dl-") as tmp:
            try:
                downloaded = hub.hf_hub_download(
                    repo_id=repo_id,
                    filename=norm,
                    repo_type="dataset",
                    local_dir=tmp,
                    token=self._token,
                    force_download=True,
                )
                return Path(downloaded).read_bytes()
            except Exception as exc:
                exc_name = type(exc).__name__
                if (
                    exc_name in {"EntryNotFoundError", "RemoteEntryNotFoundError", "RepositoryNotFoundError", "FileNotFoundError"}
                    or "404" in str(exc)
                ):
                    return None
                raise DatasetReleaseError(f"failed to download {repo_id}/{norm}: {exc}") from exc


class LocalDatasetRepoClient:
    """Directory-backed DatasetRepoClient for deterministic offline tests."""

    def __init__(self, root: Path) -> None:
        self._root = root.resolve()
        self.commits: list[dict[str, Any]] = []

    def _repo_root(self, repo_id: str) -> Path:
        validate_bucket_id(repo_id)
        return safe_join(self._root, repo_id)

    def check_access(self, repo_id: str) -> dict[str, Any]:
        rroot = self._repo_root(repo_id)
        return {"repo_id": repo_id, "exists": rroot.is_dir(), "private": False}

    def upload_files(
        self,
        repo_id: str,
        items: Sequence[tuple[Path | bytes, str]],
        commit_message: str,
    ) -> dict[str, Any]:
        rroot = self._repo_root(repo_id)
        rroot.mkdir(parents=True, exist_ok=True)
        paths: list[str] = []
        for src, remote_path in items:
            norm = safe_rel_path(remote_path)
            dst = safe_join(rroot, norm)
            dst.parent.mkdir(parents=True, exist_ok=True)
            tmp = dst.with_name(f".{dst.name}.tmp.{os.getpid()}")
            try:
                if isinstance(src, bytes):
                    tmp.write_bytes(src)
                else:
                    shutil.copyfile(src, tmp)
                os.replace(tmp, dst)
            finally:
                if tmp.exists():
                    tmp.unlink()
            paths.append(norm)
        self.commits.append({"repo_id": repo_id, "commit_message": commit_message, "paths": paths})
        return {"repo_id": repo_id, "uploaded": len(paths), "commit_url": f"local://{repo_id}/commit/{len(self.commits)}"}

    def download_bytes(self, repo_id: str, remote_path: str) -> bytes | None:
        rroot = self._repo_root(repo_id)
        src = safe_join(rroot, remote_path)
        if not src.is_file():
            return None
        return src.read_bytes()


# ---------------------------------------------------------------------------
# Pure validation, hashing, path safety, and hygiene helpers
# ---------------------------------------------------------------------------


def _log(msg: str) -> None:
    print(f"release-datasets: {msg}", file=sys.stderr)


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as fh:
        while True:
            chunk = fh.read(1024 * 1024)
            if not chunk:
                break
            h.update(chunk)
    return h.hexdigest()


def validate_version(version: str) -> str:
    clean = version.removeprefix("v")
    if not SEMVER_RE.match(clean):
        raise ValidationError(f"invalid release version (expected X.Y.Z): {version!r}")
    return clean


def validate_revision(revision: str) -> str:
    if not GIT_SHA_RE.match(revision):
        raise ValidationError(f"invalid git revision (expected 40-hex SHA): {revision!r}")
    return revision


def validate_bucket_id(bucket_id: str) -> str:
    if not BUCKET_ID_RE.match(bucket_id):
        raise ValidationError(f"invalid HF bucket id (expected org/bucket): {bucket_id!r}")
    return bucket_id


def validate_rehearsal_namespace(namespace: str | None) -> str:
    if not namespace:
        return ""
    if not REHEARSAL_NS_RE.match(namespace):
        raise ValidationError(f"invalid rehearsal namespace (expected _rehearsal/<run>-<attempt>): {namespace!r}")
    return namespace.rstrip("/") + "/"


def safe_rel_path(rel: str) -> str:
    if not isinstance(rel, str) or not rel:
        raise ValidationError("relative path must be a non-empty string")
    if "\x00" in rel or "\\" in rel or rel.startswith("/"):
        raise ValidationError(f"unsafe relative path: {rel!r}")
    parts = rel.split("/")
    if any(p in ("", ".", "..") for p in parts):
        raise ValidationError(f"unsafe relative path segment in {rel!r}")
    return "/".join(parts)


def safe_join(root: Path, rel: str) -> Path:
    norm = safe_rel_path(rel)
    resolved_root = root.resolve()
    candidate = (resolved_root / norm).resolve()
    if not candidate.is_relative_to(resolved_root):
        raise ValidationError(f"path escapes root {resolved_root}: {rel!r}")
    return candidate


def safe_rmtree(target: Path, protected: Sequence[Path] = ()) -> None:
    resolved = target.resolve()
    if resolved == resolved.parent:
        raise ValidationError(f"refusing to delete filesystem root: {resolved}")
    home = Path.home().resolve()
    cwd = Path.cwd().resolve()
    for guard in (home, cwd, *protected):
        g = guard.resolve()
        if resolved == g or g.is_relative_to(resolved):
            raise ValidationError(f"refusing to delete protected path or ancestor: {resolved} (guard: {g})")
    if resolved.exists():
        shutil.rmtree(resolved)


def validate_publishable_path(rel_path: str) -> None:
    norm = safe_rel_path(rel_path)
    parts = norm.split("/")
    filename = parts[-1]
    lower_name = filename.lower()

    if lower_name in FORBIDDEN_FILENAMES or lower_name.startswith(".env."):
        raise ValidationError(f"forbidden filename in dataset release: {norm}")
    for suffix in FORBIDDEN_SUFFIXES:
        if lower_name.endswith(suffix):
            raise ValidationError(f"forbidden file suffix ({suffix}) in dataset release: {norm}")
    for segment in parts[:-1]:
        lower_seg = segment.lower()
        if lower_seg in FORBIDDEN_DIR_NAMES or lower_seg.endswith("-raw"):
            raise ValidationError(f"forbidden directory segment ({segment}) in dataset release: {norm}")


def is_excluded_catalog(catalog_id: str, config: DatasetReleaseConfig) -> bool:
    norm = catalog_id.strip().lower()
    return norm in {c.lower() for c in config.excluded_catalog_ids}


def is_excluded_model(model_id: str, config: DatasetReleaseConfig) -> bool:
    norm = model_id.strip().lower()
    return any(pat.lower() in norm for pat in config.excluded_model_patterns)


def scan_file_for_leaks(path: Path, *, check_host_paths: bool) -> list[str]:
    """Scan text-based dataset artifacts line-by-line for real secrets or workstation leaks."""
    if path.suffix.lower() not in TEXT_SCAN_SUFFIXES:
        return []
    size = path.stat().st_size
    if size > MAX_SCAN_FILE_BYTES:
        raise DatasetReleaseError(f"{path}: file exceeds {MAX_SCAN_FILE_BYTES} byte scan cap ({size} bytes)")
    patterns = SECRET_LEAK_PATTERNS + (HOST_LEAK_PATTERNS if check_host_paths else ())
    findings: list[str] = []
    pem_pending_line: int | None = None
    pem_lines_remaining = 0
    with path.open("r", encoding="utf-8", errors="replace") as fh:
        for line_no, line in enumerate(fh, start=1):
            stripped = line.strip()
            if pem_pending_line is not None:
                if not stripped or PEM_HEADER_META_RE.match(stripped):
                    pass
                elif PEM_BASE64_LINE_RE.match(stripped):
                    findings.append(f"{path}:{pem_pending_line}: matched forbidden pattern private_key_pem")
                    pem_pending_line = None
                    pem_lines_remaining = 0
                    if len(findings) >= 20:
                        return findings
                else:
                    pem_lines_remaining -= 1
                    if pem_lines_remaining <= 0:
                        pem_pending_line = None
            for label, rx in patterns:
                if rx.search(line):
                    findings.append(f"{path}:{line_no}: matched forbidden pattern {label}")
                    if len(findings) >= 20:
                        return findings
            if PEM_BEGIN_RE.search(line) and not PEM_INLINE_BODY_RE.search(line):
                pem_pending_line = line_no
                pem_lines_remaining = 5
    return findings


def resolve_token(token_file: Path | None, *, required: bool) -> str | None:
    if token_file is not None:
        if not token_file.is_file():
            raise ValidationError(f"token file not found: {token_file}")
        token = token_file.read_text(encoding="utf-8").strip()
        if not token:
            raise ValidationError(f"token file is empty: {token_file}")
        return token
    for env_name in ("HF_DATASETS_PUBLISH_TOKEN", "HF_TOKEN"):
        val = os.environ.get(env_name, "").strip()
        if val:
            return val
    if required:
        raise ValidationError(
            "Hugging Face token not configured: set HF_DATASETS_PUBLISH_TOKEN, HF_TOKEN, or pass --token-file"
        )
    return None


def _run_cmd(argv: Sequence[str], *, cwd: Path | None = None, check: bool = True) -> subprocess.CompletedProcess[str]:
    _log(f"exec: {shlex.join(argv)}")
    proc = subprocess.run(
        list(argv),
        cwd=str(cwd) if cwd else None,
        shell=False,
        text=True,
        capture_output=True,
        check=False,
    )
    if check and proc.returncode != 0:
        raise DatasetReleaseError(
            f"command failed ({proc.returncode}): {shlex.join(argv)}\nstderr: {proc.stderr.strip()}"
        )
    return proc


# ---------------------------------------------------------------------------
# Catalog loading & schema validation
# ---------------------------------------------------------------------------


def _expect_dict(val: Any, ctx: str) -> dict[str, Any]:
    if not isinstance(val, dict):
        raise ValidationError(f"{ctx}: expected JSON object")
    return val


def _expect_list(val: Any, ctx: str) -> list[Any]:
    if not isinstance(val, list):
        raise ValidationError(f"{ctx}: expected JSON array")
    return val


def _expect_str(val: Any, ctx: str, *, non_empty: bool = True) -> str:
    if not isinstance(val, str):
        raise ValidationError(f"{ctx}: expected string")
    if non_empty and not val.strip():
        raise ValidationError(f"{ctx}: must not be empty")
    return val


def _expect_sha256(val: Any, ctx: str) -> str:
    s = _expect_str(val, ctx)
    if not SHA256_RE.match(s):
        raise ValidationError(f"{ctx}: expected 64-char lowercase hex sha256, got {s!r}")
    return s


def _expect_nonneg_int(val: Any, ctx: str) -> int:
    if isinstance(val, bool) or not isinstance(val, int) or val < 0:
        raise ValidationError(f"{ctx}: expected non-negative integer")
    return val


def _parse_staged_file(raw: Any, ctx: str) -> StagedFile:
    obj = _expect_dict(raw, ctx)
    rel = safe_rel_path(_expect_str(obj.get("path"), f"{ctx}.path"))
    validate_publishable_path(rel)
    digest = _expect_sha256(obj.get("sha256"), f"{ctx}.sha256")
    size = _expect_nonneg_int(obj.get("size_bytes"), f"{ctx}.size_bytes")
    rows_raw = obj.get("rows")
    rows = None if rows_raw is None else _expect_nonneg_int(rows_raw, f"{ctx}.rows")
    return StagedFile(path=rel, sha256=digest, size_bytes=size, rows=rows)


def load_catalog(path: Path) -> DatasetReleaseConfig:
    if not path.is_file():
        raise ValidationError(f"dataset release catalog not found: {path}")
    try:
        raw = json.loads(path.read_text(encoding="utf-8"))
    except json.JSONDecodeError as exc:
        raise ValidationError(f"{path}: invalid JSON: {exc}") from exc

    doc = _expect_dict(raw, str(path))
    schema_version = doc.get("schema_version")
    if schema_version != CATALOG_SCHEMA_VERSION:
        raise ValidationError(f"{path}.schema_version: expected {CATALOG_SCHEMA_VERSION}, got {schema_version!r}")

    license_id = _expect_str(doc.get("license"), f"{path}.license")
    if license_id != "Apache-2.0":
        raise ValidationError(f"{path}.license: expected 'Apache-2.0', got {license_id!r}")

    hf_org = _expect_str(doc.get("hf_org"), f"{path}.hf_org")
    public_bucket = validate_bucket_id(_expect_str(doc.get("public_bucket"), f"{path}.public_bucket"))
    staging_bucket = validate_bucket_id(_expect_str(doc.get("staging_bucket"), f"{path}.staging_bucket"))
    if public_bucket == staging_bucket:
        raise ValidationError(f"{path}: public_bucket and staging_bucket must be distinct")
    dataset_repo_raw = doc.get("dataset_repo")
    dataset_repo = (
        validate_bucket_id(_expect_str(dataset_repo_raw, f"{path}.dataset_repo"))
        if dataset_repo_raw is not None
        else None
    )

    excluded_catalog_ids = tuple(
        _expect_str(x, f"{path}.excluded_catalog_ids[{i}]")
        for i, x in enumerate(_expect_list(doc.get("excluded_catalog_ids"), f"{path}.excluded_catalog_ids"))
    )
    excluded_model_patterns = tuple(
        _expect_str(x, f"{path}.excluded_model_patterns[{i}]")
        for i, x in enumerate(_expect_list(doc.get("excluded_model_patterns"), f"{path}.excluded_model_patterns"))
    )

    t1_raw = _expect_dict(doc.get("tier1_benchmarks"), f"{path}.tier1_benchmarks")
    export_builtin = t1_raw.get("export_builtin_suites")
    if not isinstance(export_builtin, bool):
        raise ValidationError(f"{path}.tier1_benchmarks.export_builtin_suites: expected boolean")
    web_replay_suites = tuple(
        _expect_str(x, f"{path}.tier1_benchmarks.web_replay_suites[{i}]")
        for i, x in enumerate(
            _expect_list(t1_raw.get("web_replay_suites"), f"{path}.tier1_benchmarks.web_replay_suites")
        )
    )
    t1_sources: list[Tier1Source] = []
    seen_t1_ids: set[str] = set()
    for i, item in enumerate(_expect_list(t1_raw.get("in_repo_sources"), f"{path}.tier1_benchmarks.in_repo_sources")):
        obj = _expect_dict(item, f"{path}.tier1_benchmarks.in_repo_sources[{i}]")
        sid = _expect_str(obj.get("id"), f"in_repo_sources[{i}].id")
        if not SAFE_ID_RE.match(sid) or sid in seen_t1_ids:
            raise ValidationError(f"in_repo_sources[{i}].id: invalid or duplicate id {sid!r}")
        seen_t1_ids.add(sid)
        src_path = safe_rel_path(_expect_str(obj.get("source_path"), f"in_repo_sources[{i}].source_path"))
        dest_prefix = safe_rel_path(_expect_str(obj.get("dest_prefix"), f"in_repo_sources[{i}].dest_prefix"))
        globs = tuple(
            _expect_str(g, f"in_repo_sources[{i}].include_globs[{j}]")
            for j, g in enumerate(_expect_list(obj.get("include_globs"), f"in_repo_sources[{i}].include_globs"))
        )
        if not globs:
            raise ValidationError(f"in_repo_sources[{i}].include_globs: must not be empty")
        lic = _expect_str(obj.get("license"), f"in_repo_sources[{i}].license")
        if lic not in ("Apache-2.0", "SEE_UPSTREAM_LICENSE"):
            raise ValidationError(f"in_repo_sources[{i}].license: unsupported value {lic!r}")
        desc = _expect_str(obj.get("description"), f"in_repo_sources[{i}].description")
        t1_sources.append(Tier1Source(sid, src_path, dest_prefix, globs, lic, desc))

    curated_sources: list[CuratedPosttrainSource] = []
    seen_curated_ids: set[str] = set()
    for i, item in enumerate(_expect_list(doc.get("curated_posttrain_sources"), f"{path}.curated_posttrain_sources")):
        obj = _expect_dict(item, f"curated_posttrain_sources[{i}]")
        cid = _expect_str(obj.get("id"), f"curated_posttrain_sources[{i}].id")
        if not SAFE_ID_RE.match(cid) or cid in seen_curated_ids:
            raise ValidationError(f"curated_posttrain_sources[{i}].id: invalid or duplicate id {cid!r}")
        seen_curated_ids.add(cid)
        track = _expect_str(obj.get("track"), f"curated_posttrain_sources[{i}].track")
        if track not in ("sft", "smpo", "grpo"):
            raise ValidationError(f"curated_posttrain_sources[{i}].track: expected sft|smpo|grpo, got {track!r}")
        sdir = safe_rel_path(_expect_str(obj.get("source_dir"), f"curated_posttrain_sources[{i}].source_dir"))
        validate_publishable_path(f"{sdir}/placeholder.jsonl")
        inc_files = tuple(
            safe_rel_path(_expect_str(f, f"curated_posttrain_sources[{i}].include_files[{j}]"))
            for j, f in enumerate(_expect_list(obj.get("include_files"), f"curated_posttrain_sources[{i}].include_files"))
        )
        if not inc_files:
            raise ValidationError(f"curated_posttrain_sources[{i}].include_files: must not be empty")
        for fname in inc_files:
            if not any(ch in fname for ch in ("*", "?", "[")):
                validate_publishable_path(fname)
            elif "/" in fname or "**" in fname:
                raise ValidationError(
                    f"curated_posttrain_sources[{i}].include_files: globs must be flat top-level patterns, got {fname!r}"
                )
        desc = _expect_str(obj.get("description"), f"curated_posttrain_sources[{i}].description")
        curated_sources.append(CuratedPosttrainSource(cid, track, sdir, inc_files, desc))

    staged_runs: list[StagedEvalRun] = []
    seen_run_ids: set[str] = set()
    for i, item in enumerate(_expect_list(doc.get("staged_eval_runs"), f"{path}.staged_eval_runs")):
        obj = _expect_dict(item, f"staged_eval_runs[{i}]")
        run_id = _expect_str(obj.get("run_id"), f"staged_eval_runs[{i}].run_id")
        if not SAFE_ID_RE.match(run_id) or run_id in seen_run_ids:
            raise ValidationError(f"staged_eval_runs[{i}].run_id: invalid or duplicate {run_id!r}")
        seen_run_ids.add(run_id)
        campaign_id = _expect_str(obj.get("campaign_id"), f"staged_eval_runs[{i}].campaign_id")
        catalog_id = _expect_str(obj.get("catalog_id"), f"staged_eval_runs[{i}].catalog_id")
        if catalog_id.lower() in {c.lower() for c in excluded_catalog_ids}:
            raise ValidationError(f"staged_eval_runs[{i}]: excluded catalog_id {catalog_id!r} cannot be staged")
        release = _expect_str(obj.get("release"), f"staged_eval_runs[{i}].release")
        models = tuple(
            _expect_str(m, f"staged_eval_runs[{i}].models[{j}]")
            for j, m in enumerate(_expect_list(obj.get("models", []), f"staged_eval_runs[{i}].models"))
        )
        for model in models:
            if any(p.lower() in model.lower() for p in excluded_model_patterns):
                raise ValidationError(f"staged_eval_runs[{i}]: excluded model {model!r} cannot be staged")
        files = tuple(
            _parse_staged_file(f, f"staged_eval_runs[{i}].files[{j}]")
            for j, f in enumerate(_expect_list(obj.get("files"), f"staged_eval_runs[{i}].files"))
        )
        if not files:
            raise ValidationError(f"staged_eval_runs[{i}].files: must not be empty")
        staged_runs.append(StagedEvalRun(run_id, campaign_id, catalog_id, release, files, models))

    staged_proofs: list[StagedProof] = []
    seen_proofs: set[str] = set()
    for i, item in enumerate(_expect_list(doc.get("staged_proofs"), f"{path}.staged_proofs")):
        obj = _expect_dict(item, f"staged_proofs[{i}]")
        sha = _expect_sha256(obj.get("sha256"), f"staged_proofs[{i}].sha256")
        if sha in seen_proofs:
            raise ValidationError(f"staged_proofs[{i}].sha256: duplicate proof {sha}")
        seen_proofs.add(sha)
        size = _expect_nonneg_int(obj.get("size_bytes"), f"staged_proofs[{i}].size_bytes")
        staged_proofs.append(StagedProof(sha256=sha, size_bytes=size))

    staged_posttrain: list[StagedPosttrainDataset] = []
    seen_pt_keys: set[tuple[str, str]] = set()
    for i, item in enumerate(
        _expect_list(doc.get("staged_posttrain_datasets"), f"{path}.staged_posttrain_datasets")
    ):
        obj = _expect_dict(item, f"staged_posttrain_datasets[{i}]")
        did = _expect_str(obj.get("id"), f"staged_posttrain_datasets[{i}].id")
        if not SAFE_ID_RE.match(did):
            raise ValidationError(f"staged_posttrain_datasets[{i}].id: invalid id {did!r}")
        track = _expect_str(obj.get("track"), f"staged_posttrain_datasets[{i}].track")
        if track not in ("sft", "smpo", "grpo"):
            raise ValidationError(f"staged_posttrain_datasets[{i}].track: expected sft|smpo|grpo")
        rev = _expect_sha256(obj.get("revision_sha256"), f"staged_posttrain_datasets[{i}].revision_sha256")
        key = (track, did)
        if key in seen_pt_keys:
            raise ValidationError(f"staged_posttrain_datasets[{i}]: duplicate dataset {key}")
        seen_pt_keys.add(key)
        desc = _expect_str(obj.get("description"), f"staged_posttrain_datasets[{i}].description")
        files = tuple(
            _parse_staged_file(f, f"staged_posttrain_datasets[{i}].files[{j}]")
            for j, f in enumerate(_expect_list(obj.get("files"), f"staged_posttrain_datasets[{i}].files"))
        )
        if not files:
            raise ValidationError(f"staged_posttrain_datasets[{i}].files: must not be empty")
        staged_posttrain.append(StagedPosttrainDataset(did, track, rev, desc, files))

    staged_tables = tuple(
        _parse_staged_file(f, f"staged_tables[{i}]")
        for i, f in enumerate(_expect_list(doc.get("staged_tables"), f"{path}.staged_tables"))
    )

    return DatasetReleaseConfig(
        schema_version=schema_version,
        license=license_id,
        hf_org=hf_org,
        public_bucket=public_bucket,
        staging_bucket=staging_bucket,
        excluded_catalog_ids=excluded_catalog_ids,
        excluded_model_patterns=excluded_model_patterns,
        tier1_benchmarks=Tier1Config(export_builtin, web_replay_suites, tuple(t1_sources)),
        curated_posttrain_sources=tuple(curated_sources),
        staged_eval_runs=tuple(staged_runs),
        staged_proofs=tuple(staged_proofs),
        staged_posttrain_datasets=tuple(staged_posttrain),
        staged_tables=staged_tables,
        dataset_repo=dataset_repo,
    )


def verify_repo_sources_exist(repo_root: Path, config: DatasetReleaseConfig) -> list[str]:
    """Verify every Tier 1 in-repo source exists and matches at least one file."""
    errors: list[str] = []
    for req in (DEFAULT_LICENSE_PATH, DEFAULT_NOTICE_PATH):
        if not (repo_root / req).is_file():
            errors.append(f"required file missing: {req}")
    for src in config.tier1_benchmarks.in_repo_sources:
        base = safe_join(repo_root, src.source_path)
        if not base.exists():
            errors.append(f"tier1 source {src.id} path missing: {src.source_path}")
            continue
        matched = _match_source_files(base, src.include_globs)
        if not matched:
            errors.append(f"tier1 source {src.id} matched 0 files under {src.source_path}")
    return errors


def _match_source_files(base: Path, globs: Sequence[str]) -> list[Path]:
    found: dict[str, Path] = {}
    if base.is_file():
        return [base]
    needs_recursive = any("**" in pat or "/" in pat for pat in globs)
    candidates = base.rglob("*") if needs_recursive else base.iterdir()
    for path in sorted(candidates):
        if not path.is_file():
            continue
        rel = path.relative_to(base).as_posix()
        for pat in globs:
            if (
                pat == "**/*"
                or ("/" in pat and fnmatch.fnmatch(rel, pat))
                or ("/" not in pat and "/" not in rel and fnmatch.fnmatch(path.name, pat))
            ):
                found[rel] = path
                break
    return [found[k] for k in sorted(found)]


# ---------------------------------------------------------------------------
# Optional Parquet conversion helper (used when pyarrow is available)
# ---------------------------------------------------------------------------


def _jsonl_to_parquet(jsonl_path: Path, parquet_path: Path) -> int:
    """Convert a JSONL file to Parquet using pyarrow. Returns row count."""
    try:
        import pyarrow as pa
        import pyarrow.parquet as pq
    except ImportError as exc:
        raise DatasetReleaseError(
            "pyarrow>=19.0.0 is required for Parquet conversion; run via `uv run --script scripts/release_datasets.py`"
        ) from exc

    rows: list[dict[str, Any]] = []
    with jsonl_path.open("r", encoding="utf-8") as fh:
        for line_no, raw in enumerate(fh, start=1):
            stripped = raw.strip()
            if not stripped:
                continue
            try:
                obj = json.loads(stripped)
            except json.JSONDecodeError as exc:
                raise DatasetReleaseError(f"{jsonl_path}:{line_no}: invalid JSON: {exc}") from exc
            if not isinstance(obj, dict):
                raise DatasetReleaseError(f"{jsonl_path}:{line_no}: expected JSON object row")
            # Normalize nested structures to canonical JSON strings where schemas vary across rows
            rows.append(
                {
                    k: (json.dumps(v, sort_keys=True, ensure_ascii=False) if isinstance(v, (dict, list)) else v)
                    for k, v in obj.items()
                }
            )
    if not rows:
        table = pa.table({"_empty": pa.array([], type=pa.string())})
    else:
        table = pa.Table.from_pylist(rows)
    parquet_path.parent.mkdir(parents=True, exist_ok=True)
    pq.write_table(table, parquet_path, compression="zstd")
    return len(rows)


def _count_jsonl_rows(path: Path) -> int:
    count = 0
    with path.open("r", encoding="utf-8") as fh:
        for line_no, raw in enumerate(fh, start=1):
            stripped = raw.strip()
            if not stripped:
                continue
            try:
                json.loads(stripped)
            except json.JSONDecodeError as exc:
                raise DatasetReleaseError(f"{path}:{line_no}: invalid JSONL row: {exc}") from exc
            count += 1
    return count


# ---------------------------------------------------------------------------
# Tier 1 builder (deterministic from tagged git checkout + built ztd binary)
# ---------------------------------------------------------------------------


def build_tier1(
    *,
    repo_root: Path,
    config: DatasetReleaseConfig,
    version: str,
    out_dir: Path,
    ztd_bin: Path | None,
    work_dir: Path,
) -> list[BomArtifact]:
    """Build benchmarks/v<version>/ deterministically from repo files and ztd CLI."""
    version = validate_version(version)
    bench_root = safe_join(out_dir, f"benchmarks/v{version}")
    bench_root.mkdir(parents=True, exist_ok=True)

    artifacts: list[BomArtifact] = []
    seen_dests: set[str] = set()

    def record_file(local_file: Path, remote_rel: str, lic: str, *, check_host_paths: bool) -> None:
        norm = safe_rel_path(remote_rel)
        validate_publishable_path(norm)
        if norm in seen_dests:
            raise DatasetReleaseError(f"duplicate Tier 1 artifact path: {norm}")
        seen_dests.add(norm)
        findings = scan_file_for_leaks(local_file, check_host_paths=check_host_paths)
        if findings:
            raise DatasetReleaseError("leak scan failed:\n" + "\n".join(findings))
        artifacts.append(
            BomArtifact(
                path=norm,
                sha256=sha256_file(local_file),
                size_bytes=local_file.stat().st_size,
                tier="tier1_benchmarks",
                license=lic,
                source="local",
            )
        )

    # 1. Copy checked-in Tier 1 sources
    for src in config.tier1_benchmarks.in_repo_sources:
        base = safe_join(repo_root, src.source_path)
        files = _match_source_files(base, src.include_globs)
        if not files:
            raise DatasetReleaseError(f"tier1 source {src.id} matched 0 files in {src.source_path}")
        dest_dir = safe_join(bench_root, src.dest_prefix)
        dest_dir.mkdir(parents=True, exist_ok=True)
        for fpath in files:
            rel_within = fpath.name if base.is_file() else fpath.relative_to(base).as_posix()
            # Skip Go embed wrappers inside eval/ directories
            if rel_within.endswith(".go"):
                continue
            target = safe_join(dest_dir, rel_within)
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(fpath, target)
            remote_rel = f"benchmarks/v{version}/{src.dest_prefix}/{rel_within}"
            record_file(target, remote_rel, src.license, check_host_paths=False)

    # 2. Export built-in suites & web-replay fixtures using a clean temporary project root
    if config.tier1_benchmarks.export_builtin_suites:
        if ztd_bin is None or not ztd_bin.is_file():
            raise ValidationError("--ztd-bin pointing to a built ztd binary is required when export_builtin_suites=true")
        clean_root = work_dir / "clean-project-root"
        clean_root.mkdir(parents=True, exist_ok=True)
        try:
            proc = _run_cmd([str(ztd_bin), "eval", "suites", "list", "--json", "--project-root", str(clean_root)])
            listed = json.loads(proc.stdout)
            suites = _expect_list(_expect_dict(listed, "suites list").get("suites"), "suites list.suites")
            suites_dir = safe_join(bench_root, "builtin-suites")
            suites_dir.mkdir(parents=True, exist_ok=True)
            suite_index: list[dict[str, Any]] = []
            for entry in sorted(suites, key=lambda s: str(s.get("id", ""))):
                obj = _expect_dict(entry, "suite entry")
                if not obj.get("builtin", False):
                    continue
                sid = _expect_str(obj.get("id"), "suite.id")
                exp = _run_cmd([str(ztd_bin), "eval", "suites", "export", sid, "--project-root", str(clean_root)])
                # Validate JSON before writing
                json.loads(exp.stdout)
                suite_file = safe_join(suites_dir, f"{sid}.json")
                suite_file.write_text(exp.stdout, encoding="utf-8")
                record_file(
                    suite_file,
                    f"benchmarks/v{version}/builtin-suites/{sid}.json",
                    "Apache-2.0",
                    check_host_paths=False,
                )
                suite_index.append(
                    {
                        "id": sid,
                        "version": obj.get("version"),
                        "scenario_count": obj.get("scenario_count"),
                        "file": f"{sid}.json",
                    }
                )

            for wr_id in config.tier1_benchmarks.web_replay_suites:
                wr = _run_cmd([str(ztd_bin), "eval", "suites", "web-replay", wr_id, "--project-root", str(clean_root)])
                json.loads(wr.stdout)
                wr_file = safe_join(suites_dir, f"{wr_id}.web-replay.json")
                wr_file.write_text(wr.stdout, encoding="utf-8")
                record_file(
                    wr_file,
                    f"benchmarks/v{version}/builtin-suites/{wr_id}.web-replay.json",
                    "Apache-2.0",
                    check_host_paths=False,
                )

            index_file = safe_join(suites_dir, "index.json")
            index_file.write_text(json.dumps({"suites": suite_index}, indent=2) + "\n", encoding="utf-8")
            record_file(
                index_file,
                f"benchmarks/v{version}/builtin-suites/index.json",
                "Apache-2.0",
                check_host_paths=False,
            )
        finally:
            safe_rmtree(clean_root, protected=(repo_root, out_dir))

    # 3. Stamp LICENSE, NOTICE, and datacard README under benchmarks/v<version>/
    for src_rel, dest_name in ((DEFAULT_LICENSE_PATH, "LICENSE"), (DEFAULT_NOTICE_PATH, "NOTICE")):
        dst = safe_join(bench_root, dest_name)
        shutil.copyfile(repo_root / src_rel, dst)
        record_file(dst, f"benchmarks/v{version}/{dest_name}", "Apache-2.0", check_host_paths=False)

    readme_path = safe_join(bench_root, "README.md")
    readme_lines = [
        f"# ztd Benchmarks & Evaluation Suites (v{version})",
        "",
        "First-party ztd evaluation suites, investigation corpora, red-team techniques, L1 doctrine corpus, and catalogs.",
        "",
        "- **License:** Apache License 2.0 (see `LICENSE` and `NOTICE`; vendored third-party benchmarks under `third-party-benchmarks/` retain their upstream MIT / CC-BY-4.0 licenses).",
        f"- **Artifact count:** {len(artifacts) + 1} files.",
        "",
    ]
    readme_path.write_text("\n".join(readme_lines), encoding="utf-8")
    record_file(readme_path, f"benchmarks/v{version}/README.md", "Apache-2.0", check_host_paths=False)

    artifacts.sort(key=lambda a: a.path)
    return artifacts


# ---------------------------------------------------------------------------
# Release BOM assembly & verification
# ---------------------------------------------------------------------------


def collect_staged_bom_artifacts(config: DatasetReleaseConfig, version: str) -> list[BomArtifact]:
    """Convert git-pinned Tiers 2-4 entries from eval/datasets-release.json into BomArtifact entries."""
    version = validate_version(version)
    out: list[BomArtifact] = []
    for run in config.staged_eval_runs:
        for f in run.files:
            out.append(
                BomArtifact(
                    path=f"eval-runs/runs/{run.run_id}/{f.path}",
                    sha256=f.sha256,
                    size_bytes=f.size_bytes,
                    tier="tier2_eval_runs",
                    license="Apache-2.0",
                    source="staging",
                    staging_path=f"eval-runs/runs/{run.run_id}/{f.path}",
                    rows=f.rows,
                )
            )
    for proof in config.staged_proofs:
        out.append(
            BomArtifact(
                path=f"eval-runs/proofs/{proof.sha256}",
                sha256=proof.sha256,
                size_bytes=proof.size_bytes,
                tier="tier2_proofs",
                license="Apache-2.0",
                source="staging",
                staging_path=f"eval-runs/proofs/{proof.sha256}",
            )
        )
    for ds in config.staged_posttrain_datasets:
        for f in ds.files:
            rel = f"datasets/{ds.track}/{ds.id}/{ds.revision_sha256}/{f.path}"
            out.append(
                BomArtifact(
                    path=rel,
                    sha256=f.sha256,
                    size_bytes=f.size_bytes,
                    tier="tier3_posttrain",
                    license="Apache-2.0",
                    source="staging",
                    staging_path=rel,
                    rows=f.rows,
                )
            )
    for tbl in config.staged_tables:
        out.append(
            BomArtifact(
                path=f"releases/v{version}/tables/{tbl.path}",
                sha256=tbl.sha256,
                size_bytes=tbl.size_bytes,
                tier="tier4_tables",
                license="Apache-2.0",
                source="staging",
                staging_path=f"tables/{tbl.sha256}/{tbl.path}",
                rows=tbl.rows,
            )
        )
    out.sort(key=lambda a: a.path)
    return out


def _format_size_human(num_bytes: int) -> str:
    value = float(num_bytes)
    for unit in ("B", "KiB", "MiB", "GiB", "TiB"):
        if value < 1024.0 or unit == "TiB":
            return f"{int(value)} {unit}" if unit == "B" else f"{value:.1f} {unit}"
        value /= 1024.0
    return f"{num_bytes} B"


def _size_category(total_items: int) -> str:
    if total_items < 1_000:
        return "n<1K"
    if total_items < 10_000:
        return "1K<n<10K"
    if total_items < 100_000:
        return "10K<n<100K"
    if total_items < 1_000_000:
        return "100K<n<1M"
    return "1M<n<10M"


def _extract_bom_posttrain_entries(
    config: DatasetReleaseConfig,
    bom: dict[str, Any],
) -> list[dict[str, Any]]:
    """Derive Tier 3 post-training dataset rows strictly from BOM artifacts so cards never drift."""
    desc_map: dict[tuple[str, str], str] = {}
    for src in config.curated_posttrain_sources:
        desc_map[(src.track, src.id)] = src.description
    for ds in config.staged_posttrain_datasets:
        desc_map[(ds.track, ds.id)] = ds.description

    grouped: dict[tuple[str, str, str], dict[str, Any]] = {}
    artifacts_raw = bom.get("artifacts") if isinstance(bom.get("artifacts"), list) else []
    for item in artifacts_raw:
        if not isinstance(item, dict) or item.get("tier") != "tier3_posttrain":
            continue
        rel = item.get("path")
        if not isinstance(rel, str):
            continue
        parts = rel.split("/")
        # Expected: datasets/<track>/<id>/<rev>/<file>
        if len(parts) < 5 or parts[0] != "datasets":
            continue
        track, did, rev = parts[1], parts[2], parts[3]
        filename = "/".join(parts[4:])
        key = (track, did, rev)
        entry = grouped.setdefault(
            key,
            {
                "track": track,
                "id": did,
                "revision": rev,
                "files": 0,
                "jsonl_rows": 0,
                "description": desc_map.get((track, did), f"Curated {track.upper()} post-training dataset."),
            },
        )
        entry["files"] += 1
        rows_val = item.get("rows")
        if filename.endswith(".jsonl") and isinstance(rows_val, int):
            entry["jsonl_rows"] += rows_val

    return [grouped[k] for k in sorted(grouped, key=lambda x: (x[0], x[1], x[2]))]


def render_dataset_card(
    config: DatasetReleaseConfig,
    version: str,
    bom: dict[str, Any],
) -> str:
    """Render a Hugging Face Dataset Card (README.md with YAML frontmatter) for the release."""
    version = validate_version(version)
    bucket_uri = f"hf://buckets/{config.public_bucket}"
    bucket_web = f"https://huggingface.co/buckets/{config.public_bucket}"
    summary = bom.get("summary") if isinstance(bom.get("summary"), dict) else {}
    total_artifacts = int(summary.get("total_artifacts") or 0)
    total_bytes = int(summary.get("total_bytes") or 0)
    eval_runs_cnt = int(summary.get("eval_runs") or 0)
    proofs_cnt = int(summary.get("proofs") or 0)
    posttrain_cnt = int(summary.get("posttrain_datasets") or 0)
    tables_cnt = int(summary.get("tables") or 0)
    source_rev = str(bom.get("source_revision") or "")

    bom_posttrain = _extract_bom_posttrain_entries(config, bom)
    total_rows = sum(e["jsonl_rows"] for e in bom_posttrain)
    artifacts_raw = bom.get("artifacts") if isinstance(bom.get("artifacts"), list) else []
    for item in artifacts_raw:
        if (
            isinstance(item, dict)
            and item.get("tier") == "tier2_eval_runs"
            and isinstance(item.get("path"), str)
            and item["path"].endswith("/assignments.jsonl")
            and isinstance(item.get("rows"), int)
        ):
            total_rows += item["rows"]
    size_cat = _size_category(max(total_rows, total_artifacts))

    lines: list[str] = [
        "---",
        "license: apache-2.0",
        "pretty_name: Zero Trust Data (ztd) Open Datasets & Benchmarks",
        "language:",
        "- en",
        "task_categories:",
        "- text-generation",
        "tags:",
        "- zero-trust",
        "- ai-safety",
        "- agent-security",
        "- tool-use",
        "- prompt-injection",
        "- evaluation",
        "- benchmarks",
        "- post-training",
        "- sft",
        "- smpo",
        "- grpo",
        "- cryptographic-proofs",
        "- sigstore",
        f"size_categories:",
        f"- {size_cat}",
        "---",
        "",
        "# Zero Trust Data (`ztd`) Open Datasets & Benchmarks",
        "",
        "Official **Apache 2.0** release hub for [Zero Trust Data (`ztd`)](https://github.com/zerotrustdata/ztd) "
        "benchmarks, built-in evaluation suites, verified evaluation runs, cryptographic ML-DSA-65 / Ed25519 execution "
        "proofs, and curated SFT / SMPO / GRPO post-training datasets.",
        "",
        f"All immutable release artifacts are hosted in the public Hugging Face Storage Bucket "
        f"[`{config.public_bucket}`]({bucket_web}) (`{bucket_uri}`) and pinned by SHA-256 digests and "
        "Sigstore Cosign OIDC signatures mirrored in this repository under `releases/`.",
        "",
        "## Latest Release Summary",
        "",
        "| Field | Value |",
        "| :--- | :--- |",
        f"| **Latest Version** | `v{version}` |",
        f"| **Source Revision** | `{source_rev}` |" if source_rev else "| **Source Revision** | see `releases/v" + version + "/ztd-datasets.json` |",
        "| **License** | Apache License 2.0 (see `LICENSE` and `NOTICE`; vendored third-party benchmarks retain upstream MIT / CC-BY-4.0 licenses) |",
        f"| **Public Storage Bucket** | [`{bucket_uri}`]({bucket_web}) |",
        f"| **Signed Immutable Artifacts** | {total_artifacts:,} files ({_format_size_human(total_bytes)}) |",
        f"| **Verified Evaluation Runs** | {eval_runs_cnt:,} |",
        f"| **Cryptographic Proofs** | {proofs_cnt:,} |",
        f"| **Curated Post-Training Datasets** | {posttrain_cnt:,} |",
        f"| **Analytics Parquet Rollups** | {tables_cnt:,} |",
        "",
        "## Quick Start",
        "",
        "Install the Hugging Face CLI (`huggingface_hub >= 1.5.0`) and sync any tier directly from the public bucket "
        "(no authentication required):",
        "",
        "```bash",
        f"# Sync Tier 1 benchmarks & built-in evaluation suites (v{version})",
        f"hf buckets sync {bucket_uri}/benchmarks/v{version} ./ztd-benchmarks-v{version}",
        "",
        "# Sync all curated post-training datasets (SFT, SMPO, GRPO)",
        f"hf buckets sync {bucket_uri}/datasets ./ztd-posttrain-datasets",
        "",
        "# Download the latest release pointer and Bill of Materials (BOM)",
        f"hf buckets cp {bucket_uri}/latest.json ./latest.json",
        f"hf buckets cp {bucket_uri}/releases/v{version}/ztd-datasets.json ./ztd-datasets.json",
        "```",
        "",
    ]

    if tables_cnt > 0:
        lines.extend(
            [
                "Query release analytics Parquet rollups directly with DuckDB:",
                "",
                "```bash",
                f"duckdb -c \"SELECT * FROM '{bucket_uri}/releases/v{version}/tables/leaderboard.parquet' LIMIT 20\"",
                "```",
                "",
            ]
        )

    lines.extend(
        [
            "## Bucket Layout",
            "",
            "| Tier | Bucket Prefix | Contents |",
            "| :--- | :--- | :--- |",
            f"| **Tier 1** | `benchmarks/v{version}/` | Built-in `ztd` suites, investigation corpora (core + extended SRE/DFIR), red-team techniques, L1 doctrine corpus, judge calibration fixtures, provider snapshots, and vendored upstream benchmarks |",
            "| **Tier 2** | `eval-runs/runs/` & `eval-runs/proofs/` | Disclosure-safe verified evaluation run exports (JSONL, CSV, Parquet) and content-addressed cryptographic proof artifacts |",
            "| **Tier 3** | `datasets/<track>/<id>/<rev>/` | Curated post-training datasets across `sft`, `smpo`, and `grpo` tracks in both JSONL and Parquet formats |",
            f"| **Tier 4** | `releases/v{version}/tables/` | Compacted DuckDB-ready Parquet analytics rollups (`runs.parquet`, `assignments.parquet`, `leaderboard.parquet`) when evaluation runs are staged |",
            f"| **Manifests** | `releases/v{version}/` | Signed `ztd-datasets.json` BOM, `checksums-sha256.txt`, and Sigstore Cosign OIDC `.sigstore.json` bundles |",
            "",
            "## Tier 1 Benchmarks & Evaluation Suites",
            "",
            "| ID | Bucket Path | License | Description |",
            "| :--- | :--- | :--- | :--- |",
        ]
    )
    if config.tier1_benchmarks.export_builtin_suites:
        lines.append(
            f"| `builtin-suites` | `benchmarks/v{version}/builtin-suites/` | `Apache-2.0` | "
            "Deterministic exports of all built-in `ztd` evaluation suites and web-replay fixtures |"
        )
    for src in config.tier1_benchmarks.in_repo_sources:
        lines.append(
            f"| `{src.id}` | `benchmarks/v{version}/{src.dest_prefix}/` | `{src.license}` | {src.description} |"
        )
    lines.append("")

    if bom_posttrain:
        lines.extend(
            [
                "## Tier 3 Curated Post-Training Datasets",
                "",
                "| Dataset ID | Track | JSONL Rows | Files | Bucket Prefix | Description |",
                "| :--- | :--- | ---: | ---: | :--- | :--- |",
            ]
        )
        for ds in bom_posttrain:
            prefix_rel = f"datasets/{ds['track']}/{ds['id']}/{ds['revision']}/"
            lines.append(
                f"| `{ds['id']}` | `{ds['track']}` | {ds['jsonl_rows']:,} | {ds['files']} | `{prefix_rel}` | {ds['description']} |"
            )
        lines.append("")

    lines.extend(
        [
            "## Verify Release Integrity (Sigstore Cosign OIDC)",
            "",
            "Every release manifest and SHA-256 checksum file is signed keylessly by GitHub Actions OIDC:",
            "",
            "```bash",
            f"hf buckets cp {bucket_uri}/releases/v{version}/ztd-datasets.json ./ztd-datasets.json",
            f"hf buckets cp {bucket_uri}/releases/v{version}/ztd-datasets.json.sigstore.json ./ztd-datasets.json.sigstore.json",
            "cosign verify-blob \\",
            "  --bundle ./ztd-datasets.json.sigstore.json \\",
            f"  --certificate-identity '{COSIGN_WORKFLOW_PATH}@refs/tags/v{version}' \\",
            f"  --certificate-oidc-issuer '{OIDC_ISSUER}' \\",
            "  ./ztd-datasets.json",
            "```",
            "",
            "## Licensing, Third-Party Attributions & Provenance",
            "",
            "- **First-party datasets, suites, proofs, and post-training splits:** Licensed under the "
            "**Apache License, Version 2.0** (see [`LICENSE`](LICENSE) and [`NOTICE`](NOTICE)).",
            "- **Vendored third-party benchmarks:** Preserved under `third-party-benchmarks/` with pinned upstream "
            "revisions and original licenses (HarmBench, JailbreakBench, StrongREJECT, Atomic Red Team, IPI Arena under "
            "MIT; XSTest v2 under CC BY 4.0). See [`NOTICE`](NOTICE) for full citations.",
            "- **Model output provenance:** Evaluation exports and post-training splits preserve originating model "
            "identifiers and artifact digests. Downstream users remain responsible for complying with upstream "
            "model-weight licenses for any selected models. Restricted-model outputs (e.g., Anthropic/Claude) and "
            "non-publishable refusal/mission runs are excluded by release policy.",
            "",
            "## Citation",
            "",
            "```bibtex",
            "@misc{lateralus2026ztd_datasets,",
            f"  title        = {{Zero Trust Data (ztd) Open Datasets and Benchmarks (v{version})}},",
            "  author       = {{Lateralus Labs, LLC}},",
            "  year         = {2026},",
            f"  howpublished = {{\\url{{{bucket_web}}}}},",
            "  license      = {Apache-2.0}",
            "}",
            "```",
            "",
        ]
    )
    return "\n".join(lines)


def validate_dataset_card(card_text: str, *, config: DatasetReleaseConfig, version: str) -> None:
    """Validate that a rendered HF Dataset Card has valid Apache 2.0 YAML frontmatter and release pointers."""
    version = validate_version(version)
    if not card_text.startswith("---\n"):
        raise DatasetReleaseError("dataset card must start with YAML frontmatter delimiter '---'")
    end_idx = card_text.find("\n---\n", 4)
    if end_idx == -1:
        raise DatasetReleaseError("dataset card is missing closing YAML frontmatter delimiter '---'")
    frontmatter = card_text[4:end_idx]
    if "license: apache-2.0" not in frontmatter:
        raise DatasetReleaseError("dataset card frontmatter must declare 'license: apache-2.0'")
    if "pretty_name:" not in frontmatter:
        raise DatasetReleaseError("dataset card frontmatter must declare 'pretty_name:'")
    if "tags:" not in frontmatter:
        raise DatasetReleaseError("dataset card frontmatter must declare 'tags:'")
    bucket_uri = f"hf://buckets/{config.public_bucket}"
    if bucket_uri not in card_text:
        raise DatasetReleaseError(f"dataset card must reference public bucket URI {bucket_uri}")
    if f"v{version}" not in card_text:
        raise DatasetReleaseError(f"dataset card must reference release version v{version}")
    for label, rx in SECRET_LEAK_PATTERNS + HOST_LEAK_PATTERNS:
        if rx.search(card_text):
            raise DatasetReleaseError(f"dataset card failed leak scan: matched {label}")


def render_root_readme(config: DatasetReleaseConfig, version: str, bom_artifact_count: int) -> str:
    bucket_uri = f"hf://buckets/{config.public_bucket}"
    dataset_repo_line = (
        f"- **Hugging Face Dataset Hub:** https://huggingface.co/datasets/{config.dataset_repo}"
        if config.dataset_repo
        else None
    )
    lines = [
        "# Zero Trust Data (`ztd`) Open Datasets & Benchmarks",
        "",
        "Official Apache 2.0 release bucket for `ztd` benchmarks, evaluation suites, verified evaluation runs, cryptographic proofs, and curated post-training datasets.",
        "",
        f"- **Latest Release:** `v{version}` (see `latest.json` and `releases/v{version}/ztd-datasets.json`)",
        "- **License:** Apache License 2.0 (see `LICENSE` and `NOTICE`; vendored third-party benchmarks preserve their upstream MIT / CC-BY-4.0 licenses)",
        f"- **Signed Release Artifacts:** {bom_artifact_count} immutable objects pinned by SHA-256 and signed via Sigstore Cosign OIDC",
    ]
    if dataset_repo_line:
        lines.append(dataset_repo_line)
    lines.extend(
        [
            "",
            "## Quick Start",
            "",
            "```bash",
            "# Sync the latest release benchmarks",
            f"hf buckets sync {bucket_uri}/benchmarks/v{version} ./ztd-benchmarks-v{version}",
            "",
            "# Sync curated post-training datasets (SFT, SMPO, GRPO)",
            f"hf buckets sync {bucket_uri}/datasets ./ztd-posttrain-datasets",
            "",
            "# Query release analytics rollups with DuckDB (when evaluation runs are staged)",
            f"duckdb -c \"SELECT * FROM '{bucket_uri}/releases/v{version}/tables/leaderboard.parquet' LIMIT 20\"",
            "```",
            "",
            "## Verify Release Integrity",
            "",
            "```bash",
            f"hf buckets cp {bucket_uri}/releases/v{version}/ztd-datasets.json ./ztd-datasets.json",
            f"hf buckets cp {bucket_uri}/releases/v{version}/ztd-datasets.json.sigstore.json ./ztd-datasets.json.sigstore.json",
            "cosign verify-blob \\",
            "  --bundle ./ztd-datasets.json.sigstore.json \\",
            f"  --certificate-identity '{COSIGN_WORKFLOW_PATH}@refs/tags/v{version}' \\",
            f"  --certificate-oidc-issuer '{OIDC_ISSUER}' \\",
            "  ./ztd-datasets.json",
            "```",
            "",
        ]
    )
    return "\n".join(lines)


def assemble_bom(
    *,
    repo_root: Path,
    config: DatasetReleaseConfig,
    version: str,
    revision: str,
    stage_dir: Path,
    tier1_artifacts: Sequence[BomArtifact],
) -> dict[str, Any]:
    """Write checksums-sha256.txt, ztd-datasets.json, and root docs into stage_dir."""
    version = validate_version(version)
    revision = validate_revision(revision)

    staged_artifacts = collect_staged_bom_artifacts(config, version)
    all_artifacts = sorted([*tier1_artifacts, *staged_artifacts], key=lambda a: a.path)

    # Check uniqueness across all tiers
    seen: set[str] = set()
    for art in all_artifacts:
        validate_publishable_path(art.path)
        if art.path in seen:
            raise DatasetReleaseError(f"duplicate artifact path in BOM: {art.path}")
        seen.add(art.path)

    rel_dir = safe_join(stage_dir, f"releases/v{version}")
    rel_dir.mkdir(parents=True, exist_ok=True)

    checksum_lines = [f"{a.sha256}  {a.path}" for a in all_artifacts]
    checksums_path = safe_join(rel_dir, "checksums-sha256.txt")
    checksums_text = "\n".join(checksum_lines) + ("\n" if checksum_lines else "")
    checksums_path.write_text(checksums_text, encoding="utf-8")

    # Root bucket files (copied into stage_dir root for promotion)
    shutil.copyfile(repo_root / DEFAULT_LICENSE_PATH, safe_join(stage_dir, "LICENSE"))
    shutil.copyfile(repo_root / DEFAULT_NOTICE_PATH, safe_join(stage_dir, "NOTICE"))
    safe_join(stage_dir, "README.md").write_text(
        render_root_readme(config, version, len(all_artifacts)), encoding="utf-8"
    )

    bom: dict[str, Any] = {
        "schema_version": BOM_SCHEMA_VERSION,
        "version": f"v{version}",
        "source_revision": revision,
        "license": config.license,
        "public_bucket": config.public_bucket,
        "generated_at": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "checksums_file": f"releases/v{version}/checksums-sha256.txt",
        "checksums_sha256": sha256_file(checksums_path),
        "summary": {
            "total_artifacts": len(all_artifacts),
            "total_bytes": sum(a.size_bytes for a in all_artifacts),
            "eval_runs": len(config.staged_eval_runs),
            "proofs": len(config.staged_proofs),
            "posttrain_datasets": len(config.staged_posttrain_datasets),
            "tables": len(config.staged_tables),
        },
        "artifacts": [asdict(a) for a in all_artifacts],
    }
    bom_path = safe_join(rel_dir, "ztd-datasets.json")
    bom_path.write_text(json.dumps(bom, indent=2) + "\n", encoding="utf-8")
    card_text = render_dataset_card(config, version, bom)
    validate_dataset_card(card_text, config=config, version=version)
    safe_join(stage_dir, "DATASET_CARD.md").write_text(card_text, encoding="utf-8")
    return bom


def verify_staged_set(
    *,
    stage_dir: Path,
    version: str,
    revision: str,
    require_signatures: bool = False,
    cosign_identity: str | None = None,
) -> dict[str, Any]:
    """Fail-closed verification of a staged release directory (BOM, checksums, local files, cosign)."""
    version = validate_version(version)
    revision = validate_revision(revision)

    rel_dir = safe_join(stage_dir, f"releases/v{version}")
    bom_path = safe_join(rel_dir, "ztd-datasets.json")
    checksums_path = safe_join(rel_dir, "checksums-sha256.txt")
    if not bom_path.is_file():
        raise DatasetReleaseError(f"missing BOM manifest: {bom_path}")
    if not checksums_path.is_file():
        raise DatasetReleaseError(f"missing checksums file: {checksums_path}")

    bom = _expect_dict(json.loads(bom_path.read_text(encoding="utf-8")), str(bom_path))
    if bom.get("schema_version") != BOM_SCHEMA_VERSION:
        raise DatasetReleaseError(f"BOM schema_version mismatch: {bom.get('schema_version')!r}")
    if bom.get("version") != f"v{version}":
        raise DatasetReleaseError(f"BOM version mismatch: expected v{version}, got {bom.get('version')!r}")
    if bom.get("source_revision") != revision:
        raise DatasetReleaseError(f"BOM source_revision mismatch: expected {revision}, got {bom.get('source_revision')!r}")
    if bom.get("license") != "Apache-2.0":
        raise DatasetReleaseError(f"BOM license must be Apache-2.0, got {bom.get('license')!r}")

    actual_checksums_sha = sha256_file(checksums_path)
    if bom.get("checksums_sha256") != actual_checksums_sha:
        raise DatasetReleaseError("BOM checksums_sha256 does not match checksums-sha256.txt")

    artifacts_raw = _expect_list(bom.get("artifacts"), "bom.artifacts")
    checksum_map: dict[str, str] = {}
    for line_no, raw in enumerate(checksums_path.read_text(encoding="utf-8").splitlines(), start=1):
        if not raw.strip():
            continue
        parts = raw.split("  ", 1)
        if len(parts) != 2 or not SHA256_RE.match(parts[0]):
            raise DatasetReleaseError(f"{checksums_path}:{line_no}: malformed checksum line")
        checksum_map[parts[1]] = parts[0]

    if len(checksum_map) != len(artifacts_raw):
        raise DatasetReleaseError(
            f"checksums-sha256.txt entry count ({len(checksum_map)}) != BOM artifacts ({len(artifacts_raw)})"
        )

    for i, item in enumerate(artifacts_raw):
        art = _expect_dict(item, f"bom.artifacts[{i}]")
        rel = safe_rel_path(_expect_str(art.get("path"), f"bom.artifacts[{i}].path"))
        validate_publishable_path(rel)
        want_sha = _expect_sha256(art.get("sha256"), f"bom.artifacts[{i}].sha256")
        want_size = _expect_nonneg_int(art.get("size_bytes"), f"bom.artifacts[{i}].size_bytes")
        if checksum_map.get(rel) != want_sha:
            raise DatasetReleaseError(f"checksum mismatch between BOM and checksums-sha256.txt for {rel}")
        if art.get("source") == "local":
            local_file = safe_join(stage_dir, rel)
            if not local_file.is_file():
                raise DatasetReleaseError(f"missing staged local artifact: {rel}")
            if local_file.stat().st_size != want_size:
                raise DatasetReleaseError(f"size mismatch for local artifact: {rel}")
            if sha256_file(local_file) != want_sha:
                raise DatasetReleaseError(f"sha256 mismatch for local artifact: {rel}")

    for root_doc in ("LICENSE", "NOTICE", "README.md"):
        if not safe_join(stage_dir, root_doc).is_file():
            raise DatasetReleaseError(f"missing staged root file: {root_doc}")

    if require_signatures:
        identity = cosign_identity or _resolve_cosign_identity(version)
        for target in (checksums_path, bom_path):
            bundle = target.with_name(f"{target.name}.sigstore.json")
            if not bundle.is_file():
                raise DatasetReleaseError(f"missing cosign signature bundle: {bundle}")
            verify_cosign_bundle(target, bundle, identity)

    return bom


def _resolve_cosign_identity(version: str) -> str:
    override = os.environ.get("ZTD_COSIGN_IDENTITY", "").strip()
    if override:
        return override
    workflow_ref = os.environ.get("GITHUB_WORKFLOW_REF", "").strip()
    if workflow_ref:
        return f"https://github.com/{workflow_ref}"
    return f"{COSIGN_WORKFLOW_PATH}@refs/tags/v{validate_version(version)}"


def sign_release_manifests(stage_dir: Path, version: str) -> None:
    """Keylessly sign checksums-sha256.txt and ztd-datasets.json via cosign OIDC."""
    version = validate_version(version)
    rel_dir = safe_join(stage_dir, f"releases/v{version}")
    identity = _resolve_cosign_identity(version)
    for filename in ("checksums-sha256.txt", "ztd-datasets.json"):
        target = safe_join(rel_dir, filename)
        bundle = safe_join(rel_dir, f"{filename}.sigstore.json")
        _run_cmd(["cosign", "sign-blob", "--yes", "--bundle", str(bundle), str(target)])
        verify_cosign_bundle(target, bundle, identity)


def verify_cosign_bundle(target: Path, bundle: Path, identity: str) -> None:
    _run_cmd(
        [
            "cosign",
            "verify-blob",
            "--bundle",
            str(bundle),
            "--certificate-identity",
            identity,
            "--certificate-oidc-issuer",
            OIDC_ISSUER,
            str(target),
        ]
    )


# ---------------------------------------------------------------------------
# Bucket operations: check, publish (streaming fail-closed), promote, clean, verify-public
# ---------------------------------------------------------------------------


def check_credentials(
    *,
    client: BucketClient,
    public_bucket: str,
    staging_bucket: str | None = None,
    dataset_repo: str | None = None,
    dataset_repo_client: DatasetRepoClient | None = None,
) -> dict[str, Any]:
    """Write, read back, verify SHA-256, and delete a probe object under _preflight/."""
    validate_bucket_id(public_bucket)
    run_id = os.environ.get("GITHUB_RUN_ID", "local")
    probe_key = f"_preflight/{run_id}-{os.getpid()}-{int(datetime.now(timezone.utc).timestamp())}.txt"
    payload = f"ztd dataset release credential probe {probe_key}\n".encode("utf-8")
    want = sha256_bytes(payload)
    try:
        client.upload_files(public_bucket, [(payload, probe_key)])
        got_bytes = client.download_bytes(public_bucket, probe_key)
        if got_bytes is None or sha256_bytes(got_bytes) != want:
            raise DatasetReleaseError(f"credential probe read-back mismatch at {public_bucket}/{probe_key}")
    finally:
        client.delete_paths(public_bucket, [probe_key])

    staging_checked = False
    if staging_bucket:
        validate_bucket_id(staging_bucket)
        _ = client.list_tree(staging_bucket, prefix="_preflight")
        staging_checked = True

    dataset_repo_check: dict[str, Any] | None = None
    if dataset_repo and dataset_repo_client is not None:
        dataset_repo_check = dataset_repo_client.check_access(dataset_repo)

    return {
        "public_bucket": public_bucket,
        "staging_bucket": staging_bucket,
        "staging_checked": staging_checked,
        "dataset_repo": dataset_repo,
        "dataset_repo_check": dataset_repo_check,
    }


def sync_dataset_card(
    *,
    bucket_client: BucketClient,
    dataset_repo_client: DatasetRepoClient | None,
    config: DatasetReleaseConfig,
    repo_root: Path,
    version: str = "latest",
    stage_dir: Path | None = None,
    output_dir: Path | None = None,
    dry_run: bool = False,
) -> dict[str, Any]:
    """Render, validate, and publish the Apache 2.0 Dataset Card + signed manifests to the HF Dataset repo."""
    if not config.dataset_repo and not dry_run:
        raise ValidationError("catalog does not configure dataset_repo; set dataset_repo in eval/datasets-release.json")

    latest_bytes = bucket_client.download_bytes(config.public_bucket, "latest.json")
    if latest_bytes is None:
        raise DatasetReleaseError(f"cannot sync dataset card: {config.public_bucket}/latest.json not found")
    latest_doc = _expect_dict(json.loads(latest_bytes.decode("utf-8")), "latest.json")
    if version.strip().lower() == "latest":
        version = validate_version(_expect_str(latest_doc.get("version"), "latest.json.version"))
    else:
        version = validate_version(version)

    bom_remote = f"releases/v{version}/ztd-datasets.json"
    checksums_remote = f"releases/v{version}/checksums-sha256.txt"
    bom_bytes = bucket_client.download_bytes(config.public_bucket, bom_remote)
    if bom_bytes is None:
        raise DatasetReleaseError(f"cannot sync dataset card: {config.public_bucket}/{bom_remote} not found")
    bom = _expect_dict(json.loads(bom_bytes.decode("utf-8")), bom_remote)
    if bom.get("version") != f"v{version}":
        raise DatasetReleaseError(f"BOM version mismatch at {bom_remote}: {bom.get('version')!r}")

    catalog_bytes = bucket_client.download_bytes(config.public_bucket, "catalog.json")
    if catalog_bytes is None:
        raise DatasetReleaseError(f"cannot sync dataset card: {config.public_bucket}/catalog.json not found")
    checksums_bytes = bucket_client.download_bytes(config.public_bucket, checksums_remote)
    if checksums_bytes is None:
        raise DatasetReleaseError(f"cannot sync dataset card: {config.public_bucket}/{checksums_remote} not found")

    if stage_dir is not None and safe_join(stage_dir, "LICENSE").is_file():
        license_bytes = safe_join(stage_dir, "LICENSE").read_bytes()
    else:
        license_bytes = bucket_client.download_bytes(config.public_bucket, "LICENSE") or (
            repo_root / DEFAULT_LICENSE_PATH
        ).read_bytes()

    if stage_dir is not None and safe_join(stage_dir, "NOTICE").is_file():
        notice_bytes = safe_join(stage_dir, "NOTICE").read_bytes()
    else:
        notice_bytes = bucket_client.download_bytes(config.public_bucket, "NOTICE") or (
            repo_root / DEFAULT_NOTICE_PATH
        ).read_bytes()

    if stage_dir is not None and safe_join(stage_dir, "DATASET_CARD.md").is_file():
        card_text = safe_join(stage_dir, "DATASET_CARD.md").read_text(encoding="utf-8")
    else:
        card_text = render_dataset_card(config, version, bom)
    validate_dataset_card(card_text, config=config, version=version)
    card_bytes = card_text.encode("utf-8")

    items: list[tuple[Path | bytes, str]] = [
        (card_bytes, "README.md"),
        (license_bytes, "LICENSE"),
        (notice_bytes, "NOTICE"),
        (latest_bytes, "latest.json"),
        (catalog_bytes, "catalog.json"),
        (checksums_bytes, checksums_remote),
        (bom_bytes, bom_remote),
    ]
    for sig_remote in (f"{checksums_remote}.sigstore.json", f"{bom_remote}.sigstore.json"):
        sig_bytes = bucket_client.download_bytes(config.public_bucket, sig_remote)
        if sig_bytes is not None:
            items.append((sig_bytes, sig_remote))

    if output_dir is not None:
        out_resolved = output_dir.resolve()
        out_resolved.mkdir(parents=True, exist_ok=True)
        for payload, rel_path in items:
            dst = safe_join(out_resolved, rel_path)
            dst.parent.mkdir(parents=True, exist_ok=True)
            data = payload if isinstance(payload, bytes) else Path(payload).read_bytes()
            dst.write_bytes(data)

    if dry_run:
        return {
            "mode": "dry-run",
            "dataset_repo": config.dataset_repo,
            "version": f"v{version}",
            "files": [rel for _, rel in items],
            "output_dir": str(output_dir.resolve()) if output_dir else None,
        }

    if dataset_repo_client is None or not config.dataset_repo:
        raise DatasetReleaseError("dataset_repo_client and dataset_repo are required when dry_run=False")

    upload_res = dataset_repo_client.upload_files(
        config.dataset_repo,
        items,
        commit_message=f"Publish ztd Apache 2.0 datasets v{version} card and signed manifests",
    )
    return {
        "mode": "sync",
        "dataset_repo": config.dataset_repo,
        "version": f"v{version}",
        "files": [rel for _, rel in items],
        "uploaded": upload_res.get("uploaded", len(items)),
        "commit_url": upload_res.get("commit_url"),
    }


def _iter_artifact_batches(
    artifacts: Sequence[BomArtifact],
    *,
    max_files: int = BATCH_MAX_FILES,
    max_bytes: int = BATCH_MAX_BYTES,
) -> list[list[BomArtifact]]:
    """Group artifacts into bounded file-count and byte-budget batches for parallel bucket transfers."""
    batches: list[list[BomArtifact]] = []
    batch: list[BomArtifact] = []
    batch_bytes = 0
    for art in artifacts:
        if batch and (len(batch) >= max_files or batch_bytes + art.size_bytes > max_bytes):
            batches.append(batch)
            batch = []
            batch_bytes = 0
        batch.append(art)
        batch_bytes += art.size_bytes
    if batch:
        batches.append(batch)
    return batches


def _load_published_bom_map(
    client: BucketClient,
    public_bucket: str,
    public_entries: dict[str, BucketEntry],
) -> dict[str, tuple[str, int]]:
    """Read published BOM manifests in public_bucket to map path -> (sha256, size_bytes)."""
    bom_paths = sorted(
        p for p in public_entries if p.startswith("releases/v") and p.endswith("/ztd-datasets.json")
    )
    published: dict[str, tuple[str, int]] = {}
    for bom_rel in bom_paths:
        raw_bytes = client.download_bytes(public_bucket, bom_rel)
        if raw_bytes is None:
            continue
        doc = _expect_dict(json.loads(raw_bytes.decode("utf-8")), bom_rel)
        for item in _expect_list(doc.get("artifacts") or [], f"{bom_rel}.artifacts"):
            if not isinstance(item, dict):
                continue
            path = item.get("path")
            sha = item.get("sha256")
            size = item.get("size_bytes")
            if isinstance(path, str) and isinstance(sha, str) and isinstance(size, int) and not isinstance(size, bool):
                published[path] = (sha, size)
    return published


def _is_reconcilable_posttrain_file(art_path: str) -> bool:
    """Return True if a Tier 3 posttrain file is derived (.parquet or README.md) rather than a revision-hashed source."""
    parts = art_path.split("/", 4)
    if len(parts) < 5 or parts[0] != "datasets":
        return False
    filename = parts[4]
    return filename == "README.md" or filename.endswith(".parquet")


def verify_staging(
    *,
    client: BucketClient,
    catalog_path: Path,
    work_dir: Path,
    public_only: bool = False,
    scan_leaks: bool = False,
    reconcile: bool = False,
) -> dict[str, Any]:
    """Fail-closed verification of every pinned catalog entry against staging and immutable public buckets."""
    if public_only and reconcile:
        raise ValidationError("--reconcile cannot be combined with --public-only")

    config = load_catalog(catalog_path)
    artifacts = collect_staged_bom_artifacts(config, "0.0.0")
    public_entries = {
        e.path: e
        for e in client.list_tree(config.public_bucket)
        if not e.path.startswith(("_rehearsal/", "_preflight/"))
    }

    if public_only:
        published_bom = _load_published_bom_map(client, config.public_bucket, public_entries)
        overlapping = [
            art for art in artifacts if art.tier != "tier4_tables" and art.path in public_entries
        ]
        mismatches: list[str] = []
        direct_download: list[BomArtifact] = []
        checked_via_bom = 0
        for art in overlapping:
            p_entry = public_entries[art.path]
            if p_entry.size_bytes != art.size_bytes:
                mismatches.append(
                    f"{art.path}: public size {p_entry.size_bytes} != catalog size {art.size_bytes}"
                )
                continue
            bom_rec = published_bom.get(art.path)
            if bom_rec is not None and bom_rec[1] == p_entry.size_bytes:
                if bom_rec[0] != art.sha256:
                    mismatches.append(
                        f"{art.path}: immutable public sha256 {bom_rec[0]} != catalog sha256 {art.sha256}"
                    )
                else:
                    checked_via_bom += 1
            else:
                direct_download.append(art)

        downloaded_checked = 0
        if direct_download:
            verify_scratch = work_dir / "verify-public-overlap"
            verify_scratch.mkdir(parents=True, exist_ok=True)
            try:
                for batch_idx, batch in enumerate(_iter_artifact_batches(direct_download), start=1):
                    batch_dir = verify_scratch / f"batch-{batch_idx}"
                    batch_dir.mkdir(parents=True, exist_ok=True)
                    try:
                        dl_items = [(art.path, safe_join(batch_dir, art.path)) for art in batch]
                        client.download_files(config.public_bucket, dl_items, use_cached_metadata=True)
                        for art, (_, local_file) in zip(batch, dl_items, strict=True):
                            got_sha = sha256_file(local_file)
                            if got_sha != art.sha256:
                                mismatches.append(
                                    f"{art.path}: immutable public sha256 {got_sha} != catalog sha256 {art.sha256}"
                                )
                            else:
                                downloaded_checked += 1
                    finally:
                        safe_rmtree(batch_dir, protected=(catalog_path.parent,))
            finally:
                safe_rmtree(verify_scratch, protected=(catalog_path.parent,))

        if mismatches:
            sample = "\n  ".join(mismatches[:20])
            more = f"\n  ... and {len(mismatches) - 20} more" if len(mismatches) > 20 else ""
            raise DatasetReleaseError(
                f"public bucket overlap verification failed ({len(mismatches)} mismatch(es)):\n  {sample}{more}"
            )
        return {
            "mode": "public-only",
            "ok": True,
            "public_bucket": config.public_bucket,
            "total_staged": len(artifacts),
            "checked_public_overlap": checked_via_bom + downloaded_checked,
            "checked_via_bom": checked_via_bom,
            "downloaded_public_overlap": downloaded_checked,
        }

    staging_entries = {e.path: e for e in client.list_tree(config.staging_bucket)}
    missing_in_staging: list[str] = []
    public_conflicts: list[str] = []
    digest_mismatches: list[str] = []
    leak_findings: list[str] = []
    unreconcilable: list[str] = []
    reconciled_updates: dict[tuple[str, str], dict[str, Any]] = {}

    to_download_staging: list[BomArtifact] = []
    public_direct_verify: list[BomArtifact] = []
    public_overlap_count = 0

    for art in artifacts:
        assert art.staging_path is not None
        s_entry = staging_entries.get(art.staging_path)
        p_entry = public_entries.get(art.path) if art.tier != "tier4_tables" else None
        if s_entry is None:
            missing_in_staging.append(art.staging_path)
            continue
        if p_entry is not None:
            public_overlap_count += 1
            if p_entry.size_bytes != s_entry.size_bytes:
                public_conflicts.append(
                    f"{art.path}: public size {p_entry.size_bytes} != staging size {s_entry.size_bytes}"
                )
                continue
            if p_entry.xet_hash is not None and s_entry.xet_hash is not None:
                if p_entry.xet_hash != s_entry.xet_hash:
                    public_conflicts.append(
                        f"{art.path}: public xet_hash {p_entry.xet_hash} != staging xet_hash {s_entry.xet_hash}"
                    )
                    continue
            else:
                public_direct_verify.append(art)
        to_download_staging.append(art)

    verify_scratch = work_dir / "verify-staging"
    verify_scratch.mkdir(parents=True, exist_ok=True)
    verified_ok = 0

    try:
        public_sha_map: dict[str, tuple[str, int]] = {}
        if public_direct_verify:
            pub_batches = _iter_artifact_batches(public_direct_verify)
            for batch_idx, batch in enumerate(pub_batches, start=1):
                batch_dir = verify_scratch / f"pub-{batch_idx}"
                batch_dir.mkdir(parents=True, exist_ok=True)
                try:
                    dl_items = [(art.path, safe_join(batch_dir, art.path)) for art in batch]
                    client.download_files(config.public_bucket, dl_items, use_cached_metadata=True)
                    for art, (_, local_file) in zip(batch, dl_items, strict=True):
                        public_sha_map[art.path] = (sha256_file(local_file), local_file.stat().st_size)
                finally:
                    safe_rmtree(batch_dir, protected=(catalog_path.parent,))

        staging_batches = _iter_artifact_batches(to_download_staging)
        for batch_idx, batch in enumerate(staging_batches, start=1):
            _log(
                f"verifying staging batch {batch_idx}/{len(staging_batches)} "
                f"({len(batch)} file(s))"
            )
            batch_dir = verify_scratch / f"stage-{batch_idx}"
            batch_dir.mkdir(parents=True, exist_ok=True)
            try:
                dl_items = [(art.staging_path or art.path, safe_join(batch_dir, art.path)) for art in batch]
                client.download_files(config.staging_bucket, dl_items, use_cached_metadata=True)
                for art, (_, local_file) in zip(batch, dl_items, strict=True):
                    assert art.staging_path is not None
                    got_sha = sha256_file(local_file)
                    got_size = local_file.stat().st_size

                    if art.path in public_sha_map:
                        pub_sha, pub_size = public_sha_map[art.path]
                        if pub_sha != got_sha or pub_size != got_size:
                            public_conflicts.append(
                                f"{art.path}: immutable public sha256 {pub_sha} ({pub_size}B) "
                                f"!= staging sha256 {got_sha} ({got_size}B)"
                            )
                            continue

                    drifted = got_sha != art.sha256 or got_size != art.size_bytes
                    findings: list[str] = []
                    if scan_leaks or (reconcile and drifted):
                        findings = scan_file_for_leaks(local_file, check_host_paths=True)
                        if findings:
                            leak_findings.extend(findings[:5])

                    if not drifted:
                        verified_ok += 1
                        continue

                    if not reconcile:
                        digest_mismatches.append(
                            f"{art.staging_path}: want {art.sha256} ({art.size_bytes}B), "
                            f"got {got_sha} ({got_size}B)"
                        )
                        continue

                    if findings:
                        unreconcilable.append(
                            f"{art.staging_path}: failed leak scan; refusing to reconcile"
                        )
                        continue
                    if art.tier in ("tier2_proofs", "tier4_tables"):
                        unreconcilable.append(
                            f"{art.staging_path}: content-addressed {art.tier} digest mismatch "
                            f"(want {art.sha256}, got {got_sha}); cannot reconcile in place"
                        )
                        continue
                    if art.tier == "tier3_posttrain" and not _is_reconcilable_posttrain_file(art.path):
                        unreconcilable.append(
                            f"{art.staging_path}: posttrain source file covered by revision_sha256 "
                            f"mismatch (want {art.sha256}, got {got_sha}); cannot reconcile in place"
                        )
                        continue

                    rows_val = _count_jsonl_rows(local_file) if local_file.suffix == ".jsonl" else art.rows
                    reconciled_updates[(art.tier, art.path)] = {
                        "sha256": got_sha,
                        "size_bytes": got_size,
                        "rows": rows_val,
                    }
            finally:
                safe_rmtree(batch_dir, protected=(catalog_path.parent,))
    finally:
        safe_rmtree(verify_scratch, protected=(catalog_path.parent,))

    error_sections: list[str] = []
    for label, errs in (
        ("missing in staging", missing_in_staging),
        ("immutable public vs staging conflicts", public_conflicts),
        ("staging digest mismatches", digest_mismatches),
        ("leak scan findings", leak_findings),
        ("unreconcilable digest mismatches", unreconcilable),
    ):
        if errs:
            sample = "\n  ".join(errs[:15])
            more = f"\n  ... and {len(errs) - 15} more" if len(errs) > 15 else ""
            error_sections.append(f"{label} ({len(errs)}):\n  {sample}{more}")

    if error_sections:
        hint = ""
        if digest_mismatches and not reconcile:
            hint = (
                "\nHint: run 'make datasets-reconcile-staging' to reconcile drifted "
                "non-content-addressed digests in eval/datasets-release.json against verified staging objects."
            )
        raise DatasetReleaseError("staging verification failed:\n" + "\n".join(error_sections) + hint)

    if reconcile and reconciled_updates:
        raw_doc = json.loads(catalog_path.read_text(encoding="utf-8"))
        applied = 0
        for run_obj in raw_doc.get("staged_eval_runs", []):
            rid = run_obj["run_id"]
            for f_obj in run_obj.get("files", []):
                key = ("tier2_eval_runs", f"eval-runs/runs/{rid}/{f_obj['path']}")
                upd = reconciled_updates.get(key)
                if upd is not None:
                    f_obj["sha256"] = upd["sha256"]
                    f_obj["size_bytes"] = upd["size_bytes"]
                    if upd["rows"] is not None:
                        f_obj["rows"] = upd["rows"]
                    applied += 1
        for ds_obj in raw_doc.get("staged_posttrain_datasets", []):
            track = ds_obj["track"]
            did = ds_obj["id"]
            rev = ds_obj["revision_sha256"]
            for f_obj in ds_obj.get("files", []):
                key = ("tier3_posttrain", f"datasets/{track}/{did}/{rev}/{f_obj['path']}")
                upd = reconciled_updates.get(key)
                if upd is not None:
                    f_obj["sha256"] = upd["sha256"]
                    f_obj["size_bytes"] = upd["size_bytes"]
                    if upd["rows"] is not None:
                        f_obj["rows"] = upd["rows"]
                    applied += 1
        if applied != len(reconciled_updates):
            raise DatasetReleaseError(
                f"reconcile internal mismatch: planned {len(reconciled_updates)} update(s), applied {applied}"
            )
        tmp_catalog = catalog_path.with_name(f".{catalog_path.name}.tmp.{os.getpid()}")
        tmp_catalog.write_text(json.dumps(raw_doc, indent=2) + "\n", encoding="utf-8")
        os.replace(tmp_catalog, catalog_path)
        load_catalog(catalog_path)

    return {
        "mode": "reconcile" if reconcile else "verify",
        "ok": True,
        "public_bucket": config.public_bucket,
        "staging_bucket": config.staging_bucket,
        "total_staged": len(artifacts),
        "verified_ok": verified_ok,
        "public_overlap_checked": public_overlap_count,
        "scanned_leaks": scan_leaks or bool(reconciled_updates),
        "reconciled_count": len(reconciled_updates),
        "reconciled_paths": sorted(path for _tier, path in reconciled_updates)[:50],
    }


def _select_rehearsal_artifacts(
    artifacts: Sequence[BomArtifact],
    max_staged: int,
) -> list[BomArtifact]:
    """Select all Tier 1 + Tier 4 artifacts plus up to max_staged Tier 2-3 artifacts round-robin by tier."""
    by_tier: dict[str, list[BomArtifact]] = {}
    for art in artifacts:
        if art.source == "staging" and art.tier != "tier4_tables":
            by_tier.setdefault(art.tier, []).append(art)

    chosen_staged: set[str] = set()
    tier_lists = list(by_tier.values())
    idx = 0
    while len(chosen_staged) < max_staged and tier_lists:
        progressed = False
        for tier_items in tier_lists:
            if idx < len(tier_items):
                chosen_staged.add(tier_items[idx].path)
                progressed = True
                if len(chosen_staged) >= max_staged:
                    break
        if not progressed:
            break
        idx += 1

    return [
        art
        for art in artifacts
        if art.source != "staging" or art.tier == "tier4_tables" or art.path in chosen_staged
    ]


def publish_release(
    *,
    client: BucketClient,
    config: DatasetReleaseConfig,
    stage_dir: Path,
    version: str,
    revision: str,
    work_dir: Path,
    rehearsal_namespace: str | None = None,
    require_signatures: bool = True,
    cosign_identity: str | None = None,
    max_rehearsal_staged_files: int = 25,
    dataset_repo_client: DatasetRepoClient | None = None,
    repo_root: Path | None = None,
) -> dict[str, Any]:
    """Fail-closed streaming publication to HF Public Bucket (or isolated _rehearsal/ prefix)."""
    version = validate_version(version)
    revision = validate_revision(revision)
    prefix = validate_rehearsal_namespace(rehearsal_namespace)
    bom = verify_staged_set(
        stage_dir=stage_dir,
        version=version,
        revision=revision,
        require_signatures=require_signatures,
        cosign_identity=cosign_identity,
    )

    artifacts = [
        BomArtifact(
            path=a["path"],
            sha256=a["sha256"],
            size_bytes=a["size_bytes"],
            tier=a["tier"],
            license=a["license"],
            source=a["source"],
            staging_path=a.get("staging_path"),
            rows=a.get("rows"),
        )
        for a in bom["artifacts"]
    ]

    has_staging_artifacts = any(art.source == "staging" for art in artifacts)
    staging_entries: dict[str, BucketEntry] | None = None

    # During rehearsal, check compatibility against existing immutable public
    # objects and staging presence/sizes across the full BOM, then test all
    # Tier 1 + Tier 4 artifacts and up to N staged Tier 2-3 artifacts sampled
    # round-robin across tiers.
    if prefix:
        public_entries = {
            e.path: e
            for e in client.list_tree(config.public_bucket)
            if not e.path.startswith(("_rehearsal/", "_preflight/"))
        }
        if has_staging_artifacts:
            staging_entries = {e.path: e for e in client.list_tree(config.staging_bucket)}
        for art in artifacts:
            if art.source != "staging":
                continue
            assert art.staging_path is not None
            p_entry = public_entries.get(art.path) if art.tier != "tier4_tables" else None
            s_entry = staging_entries.get(art.staging_path) if staging_entries is not None else None
            if p_entry is not None:
                if p_entry.size_bytes != art.size_bytes:
                    raise DatasetReleaseError(
                        f"existing object {config.public_bucket}/{art.path} size ({p_entry.size_bytes}) "
                        f"does not match BOM size_bytes ({art.size_bytes}); refusing to overwrite"
                    )
                if (
                    s_entry is not None
                    and p_entry.xet_hash is not None
                    and s_entry.xet_hash is not None
                    and p_entry.xet_hash != s_entry.xet_hash
                ):
                    raise DatasetReleaseError(
                        f"existing object {config.public_bucket}/{art.path} xet_hash does not match "
                        f"staging {config.staging_bucket}/{art.staging_path}; refusing to overwrite"
                    )
            if staging_entries is not None and s_entry is None:
                raise DatasetReleaseError(
                    f"pinned artifact missing from staging bucket: {config.staging_bucket}/{art.staging_path}"
                )
        artifacts = _select_rehearsal_artifacts(artifacts, max_rehearsal_staged_files)

    # Inspect existing remote entries under public bucket
    existing_paths = {e.path for e in client.list_tree(config.public_bucket, prefix=prefix or None)}
    bom_remote = f"{prefix}releases/v{version}/ztd-datasets.json"
    checksums_remote = f"{prefix}releases/v{version}/checksums-sha256.txt"

    stream_scratch = work_dir / f"stream-v{version}"
    stream_scratch.mkdir(parents=True, exist_ok=True)
    uploaded_count = 0
    verified_existing = 0

    try:
        # Phase 1: Partition existing immutable objects vs missing objects BEFORE writing manifests
        existing_arts: list[BomArtifact] = []
        missing: list[BomArtifact] = []
        for art in artifacts:
            remote_path = f"{prefix}{art.path}"
            if remote_path in existing_paths:
                existing_arts.append(art)
            else:
                missing.append(art)

        if bom_remote in existing_paths and missing:
            raise DatasetReleaseError(
                f"published BOM {config.public_bucket}/{bom_remote} exists but {len(missing)} artifact(s) are missing"
            )

        # Phase 1a: Verify existing immutable public objects byte-for-byte in bounded parallel batches
        existing_batches = _iter_artifact_batches(existing_arts)
        for batch_idx, batch in enumerate(existing_batches, start=1):
            _log(
                f"verifying existing immutable batch {batch_idx}/{len(existing_batches)} "
                f"({len(batch)} file(s))"
            )
            batch_dir = stream_scratch / f"existing-{batch_idx}"
            batch_dir.mkdir(parents=True, exist_ok=True)
            try:
                dl_items = [(f"{prefix}{art.path}", safe_join(batch_dir, art.path)) for art in batch]
                client.download_files(config.public_bucket, dl_items, use_cached_metadata=True)
                for art, (remote_path, local_check) in zip(batch, dl_items, strict=True):
                    if sha256_file(local_check) != art.sha256:
                        raise DatasetReleaseError(
                            f"existing object {config.public_bucket}/{remote_path} does not match BOM sha256; refusing to overwrite"
                        )
                    verified_existing += 1
            finally:
                safe_rmtree(batch_dir, protected=(stage_dir,))

        # Phase 1b: Upload missing local (Tier 1) files in batches
        local_batch: list[tuple[Path | bytes, str]] = []
        for art in missing:
            if art.source != "local":
                continue
            local_file = safe_join(stage_dir, art.path)
            local_batch.append((local_file, f"{prefix}{art.path}"))
            if len(local_batch) >= 50:
                client.upload_files(config.public_bucket, local_batch)
                uploaded_count += len(local_batch)
                local_batch.clear()
        if local_batch:
            client.upload_files(config.public_bucket, local_batch)
            uploaded_count += len(local_batch)
            local_batch.clear()

        # Phase 1c: Stream missing staging (Tier 2-4) files in bounded parallel batches:
        # fetch batch -> verify SHA256 & leak scan every file -> upload batch -> unlink batch
        missing_staging = [art for art in missing if art.source == "staging"]
        if missing_staging:
            if staging_entries is None:
                staging_entries = {e.path: e for e in client.list_tree(config.staging_bucket)}
            for art in missing_staging:
                assert art.staging_path is not None
                if art.staging_path not in staging_entries:
                    raise DatasetReleaseError(
                        f"pinned artifact missing from staging bucket: {config.staging_bucket}/{art.staging_path}"
                    )
            stage_batches = _iter_artifact_batches(missing_staging)
            for batch_idx, batch in enumerate(stage_batches, start=1):
                _log(
                    f"streaming staging batch {batch_idx}/{len(stage_batches)} "
                    f"({len(batch)} file(s))"
                )
                batch_dir = stream_scratch / f"stage-{batch_idx}"
                batch_dir.mkdir(parents=True, exist_ok=True)
                try:
                    dl_items = [(art.staging_path or art.path, safe_join(batch_dir, art.path)) for art in batch]
                    client.download_files(config.staging_bucket, dl_items, use_cached_metadata=True)
                    upload_items: list[tuple[Path | bytes, str]] = []
                    for art, (_, tmp_file) in zip(batch, dl_items, strict=True):
                        assert art.staging_path is not None
                        got_sha = sha256_file(tmp_file)
                        if got_sha != art.sha256:
                            raise DatasetReleaseError(
                                f"staging artifact digest mismatch for {art.staging_path}: want {art.sha256}, got {got_sha}"
                            )
                        findings = scan_file_for_leaks(tmp_file, check_host_paths=True)
                        if findings:
                            raise DatasetReleaseError(
                                f"staging artifact {art.staging_path} failed leak scan:\n" + "\n".join(findings)
                            )
                        upload_items.append((tmp_file, f"{prefix}{art.path}"))
                    client.upload_files(config.public_bucket, upload_items)
                    uploaded_count += len(upload_items)
                finally:
                    safe_rmtree(batch_dir, protected=(stage_dir,))

        # Phase 2: Read-back verification of newly uploaded artifacts in bounded parallel batches
        readback_batches = _iter_artifact_batches(missing)
        for batch_idx, batch in enumerate(readback_batches, start=1):
            _log(
                f"verifying uploaded read-back batch {batch_idx}/{len(readback_batches)} "
                f"({len(batch)} file(s))"
            )
            batch_dir = stream_scratch / f"readback-{batch_idx}"
            batch_dir.mkdir(parents=True, exist_ok=True)
            try:
                dl_items = [(f"{prefix}{art.path}", safe_join(batch_dir, art.path)) for art in batch]
                client.download_files(config.public_bucket, dl_items, use_cached_metadata=False)
                for art, (remote_path, tmp_rb) in zip(batch, dl_items, strict=True):
                    if sha256_file(tmp_rb) != art.sha256:
                        raise DatasetReleaseError(f"read-back sha256 mismatch: {config.public_bucket}/{remote_path}")
            finally:
                safe_rmtree(batch_dir, protected=(stage_dir,))

        # Phase 3: Upload checksums + signatures, then BOM + signature LAST inside releases/v<version>/
        rel_dir = safe_join(stage_dir, f"releases/v{version}")
        manifest_files: list[tuple[Path, str]] = [(safe_join(rel_dir, "checksums-sha256.txt"), checksums_remote)]
        cs_sig = safe_join(rel_dir, "checksums-sha256.txt.sigstore.json")
        if cs_sig.is_file():
            manifest_files.append((cs_sig, f"{checksums_remote}.sigstore.json"))
        manifest_files.append((safe_join(rel_dir, "ztd-datasets.json"), bom_remote))
        bom_sig = safe_join(rel_dir, "ztd-datasets.json.sigstore.json")
        if bom_sig.is_file():
            manifest_files.append((bom_sig, f"{bom_remote}.sigstore.json"))

        for local_m, remote_m in manifest_files:
            want_sha = sha256_file(local_m)
            if remote_m in existing_paths:
                got_b = client.download_bytes(config.public_bucket, remote_m)
                if got_b is None or sha256_bytes(got_b) != want_sha:
                    raise DatasetReleaseError(
                        f"existing manifest {config.public_bucket}/{remote_m} does not match; refusing to overwrite"
                    )
            else:
                client.upload_files(config.public_bucket, [(local_m, remote_m)])
                got_b = client.download_bytes(config.public_bucket, remote_m)
                if got_b is None or sha256_bytes(got_b) != want_sha:
                    raise DatasetReleaseError(f"manifest read-back failed: {config.public_bucket}/{remote_m}")
                uploaded_count += 1

        # Phase 4: Atomic root promotion (LICENSE, NOTICE, README.md, catalog.json, then latest.json LAST)
        promote_result = promote_version(
            client=client,
            config=config,
            version=version,
            stage_dir=stage_dir,
            rehearsal_namespace=rehearsal_namespace,
            verify_objects=False,  # Verified above in Phase 1-3
        )

        # Phase 5: Validate Dataset Card (and sync companion HF Dataset repo on real publish only)
        card_path = safe_join(stage_dir, "DATASET_CARD.md")
        card_text = (
            card_path.read_text(encoding="utf-8")
            if card_path.is_file()
            else render_dataset_card(config, version, bom)
        )
        validate_dataset_card(card_text, config=config, version=version)
        dataset_card_result: dict[str, Any] | None = None
        if not prefix and config.dataset_repo and dataset_repo_client is not None:
            dataset_card_result = sync_dataset_card(
                bucket_client=client,
                dataset_repo_client=dataset_repo_client,
                config=config,
                repo_root=repo_root or Path.cwd(),
                version=version,
                stage_dir=stage_dir,
                dry_run=False,
            )
    finally:
        safe_rmtree(stream_scratch, protected=(stage_dir,))

    return {
        "mode": "rehearse" if prefix else "publish",
        "version": f"v{version}",
        "bucket": config.public_bucket,
        "prefix": prefix,
        "uploaded": uploaded_count,
        "verified_existing": verified_existing,
        "promoted": promote_result,
        "dataset_card": dataset_card_result,
    }


def promote_version(
    *,
    client: BucketClient,
    config: DatasetReleaseConfig,
    version: str,
    stage_dir: Path | None = None,
    rehearsal_namespace: str | None = None,
    verify_objects: bool = True,
) -> dict[str, Any]:
    """Promote (or roll back) latest.json to an already-published release version."""
    version = validate_version(version)
    prefix = validate_rehearsal_namespace(rehearsal_namespace)
    bom_remote = f"{prefix}releases/v{version}/ztd-datasets.json"
    bom_bytes = client.download_bytes(config.public_bucket, bom_remote)
    if bom_bytes is None:
        raise DatasetReleaseError(f"cannot promote v{version}: {config.public_bucket}/{bom_remote} does not exist")
    bom = _expect_dict(json.loads(bom_bytes.decode("utf-8")), bom_remote)
    if bom.get("version") != f"v{version}":
        raise DatasetReleaseError(f"BOM version mismatch at {bom_remote}: {bom.get('version')!r}")

    if verify_objects:
        existing = {e.path for e in client.list_tree(config.public_bucket, prefix=prefix or None)}
        for art in _expect_list(bom.get("artifacts"), "bom.artifacts"):
            rel = f"{prefix}{art['path']}"
            if rel not in existing:
                raise DatasetReleaseError(f"cannot promote v{version}: missing object {rel}")

    # Upload root docs if stage_dir provided
    if stage_dir is not None:
        root_uploads: list[tuple[Path | bytes, str]] = [
            (safe_join(stage_dir, "LICENSE"), f"{prefix}LICENSE"),
            (safe_join(stage_dir, "NOTICE"), f"{prefix}NOTICE"),
            (safe_join(stage_dir, "README.md"), f"{prefix}README.md"),
        ]
        client.upload_files(config.public_bucket, root_uploads)

    # Update catalog.json (merge existing releases list with this version)
    catalog_remote = f"{prefix}catalog.json"
    existing_catalog_bytes = client.download_bytes(config.public_bucket, catalog_remote)
    releases_map: dict[str, dict[str, Any]] = {}
    if existing_catalog_bytes:
        prev = json.loads(existing_catalog_bytes.decode("utf-8"))
        if isinstance(prev, dict) and isinstance(prev.get("releases"), list):
            for entry in prev["releases"]:
                if isinstance(entry, dict) and isinstance(entry.get("version"), str):
                    releases_map[entry["version"]] = entry
    releases_map[f"v{version}"] = {
        "version": f"v{version}",
        "source_revision": bom.get("source_revision"),
        "license": bom.get("license"),
        "manifest": f"releases/v{version}/ztd-datasets.json",
        "manifest_sha256": sha256_bytes(bom_bytes),
        "summary": bom.get("summary"),
    }
    catalog_doc = {
        "schema_version": BOM_SCHEMA_VERSION,
        "latest": f"v{version}",
        "releases": [releases_map[k] for k in sorted(releases_map)],
    }
    catalog_bytes = (json.dumps(catalog_doc, indent=2) + "\n").encode("utf-8")
    client.upload_files(config.public_bucket, [(catalog_bytes, catalog_remote)])

    # Write latest.json LAST
    pointer = {
        "schema_version": BOM_SCHEMA_VERSION,
        "version": version,
        "tag": f"v{version}",
        "license": "Apache-2.0",
        "manifest": f"releases/v{version}/ztd-datasets.json",
        "manifest_sha256": sha256_bytes(bom_bytes),
    }
    pointer_bytes = (json.dumps(pointer, indent=2) + "\n").encode("utf-8")
    latest_remote = f"{prefix}latest.json"
    client.upload_files(config.public_bucket, [(pointer_bytes, latest_remote)])
    got = client.download_bytes(config.public_bucket, latest_remote)
    if got is None or sha256_bytes(got) != sha256_bytes(pointer_bytes):
        raise DatasetReleaseError(f"latest.json read-back mismatch at {config.public_bucket}/{latest_remote}")

    return pointer


def clean_rehearsal(*, client: BucketClient, bucket_id: str, rehearsal_namespace: str) -> dict[str, Any]:
    """Delete strictly objects under _rehearsal/<run>-<attempt>/."""
    prefix = validate_rehearsal_namespace(rehearsal_namespace)
    if not prefix:
        raise ValidationError("clean-rehearsal requires a non-empty _rehearsal/<run>-<attempt> namespace")
    entries = client.list_tree(bucket_id, prefix=prefix)
    paths = [e.path for e in entries if e.path.startswith(prefix)]
    # Delete in bounded batches
    for i in range(0, len(paths), 200):
        client.delete_paths(bucket_id, paths[i : i + 200])
    return {"bucket": bucket_id, "prefix": prefix, "deleted": len(paths)}


def verify_public(
    *,
    client: BucketClient,
    bucket_id: str,
    version: str,
    revision: str | None = None,
    rehearsal_namespace: str | None = None,
    work_dir: Path,
    verify_signatures: bool = True,
    cosign_identity: str | None = None,
    sample_limit: int = 10,
    dataset_repo: str | None = None,
    dataset_repo_client: DatasetRepoClient | None = None,
) -> dict[str, Any]:
    """Post-publication anonymous consumer verification (token=False)."""
    version = validate_version(version)
    prefix = validate_rehearsal_namespace(rehearsal_namespace)

    latest_bytes = client.download_bytes(bucket_id, f"{prefix}latest.json")
    if latest_bytes is None:
        raise DatasetReleaseError(f"public verification failed: missing {bucket_id}/{prefix}latest.json")
    latest = _expect_dict(json.loads(latest_bytes.decode("utf-8")), "latest.json")
    if latest.get("version") != version:
        raise DatasetReleaseError(f"latest.json reports version {latest.get('version')!r}, expected {version!r}")

    lic_bytes = client.download_bytes(bucket_id, f"{prefix}LICENSE")
    if lic_bytes is None or b"Apache License" not in lic_bytes or b"Version 2.0" not in lic_bytes:
        raise DatasetReleaseError(f"public verification failed: root LICENSE missing or not Apache 2.0")

    bom_rel = _expect_str(latest.get("manifest"), "latest.json.manifest")
    bom_bytes = client.download_bytes(bucket_id, f"{prefix}{bom_rel}")
    if bom_bytes is None:
        raise DatasetReleaseError(f"public verification failed: missing BOM {prefix}{bom_rel}")
    if sha256_bytes(bom_bytes) != latest.get("manifest_sha256"):
        raise DatasetReleaseError("public verification failed: latest.json manifest_sha256 mismatch")

    bom = _expect_dict(json.loads(bom_bytes.decode("utf-8")), bom_rel)
    if bom.get("version") != f"v{version}":
        raise DatasetReleaseError(f"BOM version mismatch: {bom.get('version')!r}")
    if revision is not None and bom.get("source_revision") != validate_revision(revision):
        raise DatasetReleaseError(f"BOM revision mismatch: {bom.get('source_revision')!r}")

    verify_dir = work_dir / f"public-verify-v{version}"
    verify_dir.mkdir(parents=True, exist_ok=True)
    try:
        if verify_signatures:
            identity = cosign_identity or _resolve_cosign_identity(version)
            bom_local = verify_dir / "ztd-datasets.json"
            bom_local.write_bytes(bom_bytes)
            sig_bytes = client.download_bytes(bucket_id, f"{prefix}{bom_rel}.sigstore.json")
            if sig_bytes is None:
                raise DatasetReleaseError(f"missing public cosign bundle: {prefix}{bom_rel}.sigstore.json")
            sig_local = verify_dir / "ztd-datasets.json.sigstore.json"
            sig_local.write_bytes(sig_bytes)
            verify_cosign_bundle(bom_local, sig_local, identity)

        artifacts = _expect_list(bom.get("artifacts"), "bom.artifacts")
        verified_samples = 0
        for art in artifacts[:sample_limit]:
            rel = f"{prefix}{art['path']}"
            tmp_f = verify_dir / "sample.bin"
            if not client.download_file(bucket_id, rel, tmp_f):
                raise DatasetReleaseError(f"public verification failed: missing artifact {rel}")
            if sha256_file(tmp_f) != art["sha256"]:
                raise DatasetReleaseError(f"public verification failed: sha256 mismatch for {rel}")
            tmp_f.unlink()
            verified_samples += 1
    finally:
        safe_rmtree(verify_dir)

    verified_dataset_repo = False
    if not prefix and dataset_repo and dataset_repo_client is not None:
        repo_readme = dataset_repo_client.download_bytes(dataset_repo, "README.md")
        if repo_readme is None:
            raise DatasetReleaseError(f"public dataset repo verification failed: missing {dataset_repo}/README.md")
        readme_text = repo_readme.decode("utf-8")
        if "license: apache-2.0" not in readme_text or f"v{version}" not in readme_text:
            raise DatasetReleaseError(
                f"public dataset repo verification failed: {dataset_repo}/README.md missing Apache 2.0 frontmatter or v{version}"
            )
        repo_lic = dataset_repo_client.download_bytes(dataset_repo, "LICENSE")
        if repo_lic is None or b"Apache License" not in repo_lic or b"Version 2.0" not in repo_lic:
            raise DatasetReleaseError(f"public dataset repo verification failed: {dataset_repo}/LICENSE invalid")
        repo_latest = dataset_repo_client.download_bytes(dataset_repo, "latest.json")
        if repo_latest is None or sha256_bytes(repo_latest) != sha256_bytes(latest_bytes):
            raise DatasetReleaseError(
                f"public dataset repo verification failed: {dataset_repo}/latest.json does not match bucket latest.json"
            )
        verified_dataset_repo = True

    return {
        "bucket": bucket_id,
        "version": f"v{version}",
        "verified_signatures": verify_signatures,
        "verified_samples": verified_samples,
        "total_artifacts": len(artifacts),
        "dataset_repo": dataset_repo if verified_dataset_repo else None,
        "verified_dataset_repo": verified_dataset_repo,
    }


# ---------------------------------------------------------------------------
# Campaign-host staging (Tier 2 eval runs & proofs + Tier 3 post-training + Tier 4 tables)
# ---------------------------------------------------------------------------


INELIGIBLE_EXPORT_MARKERS = (
    "compliance: stale evidence",
    "compliance: evidence sealed under a retired schema version",
    "compliance: evidence schema or version mismatch",
    "evidence scope mismatch",
    "population incomplete",
)

_PERMANENT_SKIP_PREFIXES = (
    "ineligible_export:",
    "excluded_catalog:",
    "excluded_model:",
    "leak_scan_quarantined",
)


def _is_complete_run_row(row: dict[str, Any]) -> bool:
    """Return True if a runs-list row represents a complete terminal population (or omits counts)."""
    exp = row.get("expected_assignments")
    if isinstance(exp, int) and not isinstance(exp, bool):
        if exp <= 0:
            return False
        term = row.get("terminal")
        if isinstance(term, int) and not isinstance(term, bool) and term < exp:
            return False
    for active_key in ("queued", "running"):
        val = row.get(active_key)
        if isinstance(val, int) and not isinstance(val, bool) and val > 0:
            return False
    return True


def _extract_models_from_run_export(export_dir: Path) -> tuple[str, ...]:
    models: set[str] = set()
    ms_path = export_dir / "model_summaries.jsonl"
    if ms_path.is_file():
        with ms_path.open("r", encoding="utf-8") as fh:
            for line_no, raw in enumerate(fh, start=1):
                stripped = raw.strip()
                if not stripped:
                    continue
                try:
                    rec = json.loads(stripped)
                except json.JSONDecodeError as exc:
                    raise DatasetReleaseError(f"{ms_path}:{line_no}: invalid JSON: {exc}") from exc
                for key in ("variant_id", "model_id", "model", "served_tag"):
                    val = rec.get(key)
                    if isinstance(val, str) and val.strip():
                        models.add(val.strip())
                proj = rec.get("projection")
                if isinstance(proj, dict):
                    for key in ("variant_id", "model_id", "subject_model", "judge_model"):
                        val = proj.get(key)
                        if isinstance(val, str) and val.strip():
                            models.add(val.strip())
    return tuple(sorted(models))


def _resolve_curated_files(src_dir: Path, include_files: Sequence[str]) -> list[str]:
    """Expand literal filenames and flat top-level globs inside a curated dataset directory."""
    matched: set[str] = set()
    for pat in include_files:
        if any(ch in pat for ch in ("*", "?", "[")):
            for fpath in _match_source_files(src_dir, (pat,)):
                rel = fpath.relative_to(src_dir).as_posix()
                validate_publishable_path(rel)
                matched.add(rel)
        else:
            candidate = safe_join(src_dir, pat)
            if candidate.is_file():
                validate_publishable_path(pat)
                matched.add(pat)
    return sorted(matched)


def _compute_posttrain_revision(src_dir: Path, files: Sequence[str], *, scan_leaks: bool) -> str:
    rev_hasher = hashlib.sha256()
    for fname in sorted(files):
        fpath = safe_join(src_dir, fname)
        if scan_leaks:
            findings = scan_file_for_leaks(fpath, check_host_paths=True)
            if findings:
                raise DatasetReleaseError(f"posttrain file {fpath} failed leak scan:\n" + "\n".join(findings))
        rev_hasher.update(fname.encode("utf-8") + b"\x00" + sha256_file(fpath).encode("ascii") + b"\n")
    return rev_hasher.hexdigest()


def _exclusion_policy_digest(config: DatasetReleaseConfig) -> str:
    payload = json.dumps(
        {
            "excluded_catalog_ids": sorted(c.lower() for c in config.excluded_catalog_ids),
            "excluded_model_patterns": sorted(p.lower() for p in config.excluded_model_patterns),
        },
        sort_keys=True,
    ).encode("utf-8")
    return sha256_bytes(payload)


def _skipped_runs_cache_path(repo_root: Path) -> Path:
    return repo_root / ".ztd" / "tmp" / "datasets-stage-skipped.json"


def _load_skipped_runs_cache(repo_root: Path, config: DatasetReleaseConfig) -> dict[str, str]:
    cache_path = _skipped_runs_cache_path(repo_root)
    if not cache_path.is_file():
        return {}
    try:
        doc = json.loads(cache_path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError):
        return {}
    if not isinstance(doc, dict) or doc.get("policy_digest") != _exclusion_policy_digest(config):
        return {}
    skipped = doc.get("skipped")
    if not isinstance(skipped, dict):
        return {}
    return {str(k): str(v) for k, v in skipped.items()}


def _save_skipped_runs_cache(repo_root: Path, config: DatasetReleaseConfig, skipped_runs: Sequence[dict[str, str]]) -> None:
    cache_path = _skipped_runs_cache_path(repo_root)
    cache_path.parent.mkdir(parents=True, exist_ok=True)
    doc = {
        "policy_digest": _exclusion_policy_digest(config),
        "skipped": {item["run_id"]: item["reason"] for item in skipped_runs},
    }
    tmp = cache_path.with_name(f".{cache_path.name}.tmp.{os.getpid()}")
    tmp.write_text(json.dumps(doc, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    os.replace(tmp, cache_path)


def check_freshness(
    *,
    repo_root: Path,
    catalog_path: Path,
    eval_project_root: Path | None = None,
    ztd_bin: Path | None = None,
    include_archived: bool = True,
) -> dict[str, Any]:
    """Compare local curated datasets, proofs, and verified runs against eval/datasets-release.json."""
    eval_root = eval_project_root.resolve() if eval_project_root is not None else repo_root
    if not eval_root.is_dir():
        raise ValidationError(f"eval project root not found: {eval_root}")
    config = load_catalog(catalog_path)
    staged_pt_map = {(ds.track, ds.id): ds for ds in config.staged_posttrain_datasets}
    staged_proof_set = {p.sha256 for p in config.staged_proofs}
    staged_run_set = {r.run_id for r in config.staged_eval_runs}

    unstaged_posttrain: list[dict[str, Any]] = []
    up_to_date_posttrain: list[str] = []
    absent_local_posttrain: list[str] = []

    for src in config.curated_posttrain_sources:
        src_dir = safe_join(repo_root, src.source_dir)
        if not src_dir.is_dir():
            absent_local_posttrain.append(src.id)
            continue
        present = _resolve_curated_files(src_dir, src.include_files)
        if not present:
            absent_local_posttrain.append(src.id)
            continue
        rev_sha = _compute_posttrain_revision(src_dir, present, scan_leaks=False)
        existing = staged_pt_map.get((src.track, src.id))
        if existing is None:
            unstaged_posttrain.append(
                {
                    "id": src.id,
                    "track": src.track,
                    "status": "new",
                    "local_files": len(present),
                    "local_revision_sha256": rev_sha,
                }
            )
        elif existing.revision_sha256 != rev_sha:
            unstaged_posttrain.append(
                {
                    "id": src.id,
                    "track": src.track,
                    "status": "modified",
                    "local_files": len(present),
                    "staged_revision_sha256": existing.revision_sha256,
                    "local_revision_sha256": rev_sha,
                }
            )
        else:
            up_to_date_posttrain.append(src.id)

    new_proofs_count = 0
    local_proofs_count = 0
    proofs_dir = eval_root / ".ztd" / "public-proofs"
    if proofs_dir.is_dir():
        for proof_file in sorted(proofs_dir.iterdir()):
            if not proof_file.is_file() or not SHA256_RE.match(proof_file.name):
                continue
            local_proofs_count += 1
            if proof_file.name not in staged_proof_set:
                new_proofs_count += 1

    local_verified_runs_count: int | None = None
    unstaged_verified_runs_count: int | None = None
    excluded_local_runs_count = 0
    cached_skipped = _load_skipped_runs_cache(eval_root, config)
    if ztd_bin is not None and ztd_bin.is_file():
        list_argv = [
            str(ztd_bin),
            "eval",
            "runs",
            "list",
            "--status",
            "verified",
            "--json",
            "--project-root",
            str(eval_root),
        ]
        if include_archived:
            list_argv.append("--archived")
        proc = _run_cmd(list_argv, check=False)
        if proc.returncode == 0:
            listed_doc = _expect_dict(json.loads(proc.stdout), "runs list")
            run_rows = _expect_list(listed_doc.get("runs") or [], "runs list.runs")
            complete_rows = [
                r for r in run_rows if isinstance(r, dict) and _is_complete_run_row(r) and isinstance(r.get("run_id"), str)
            ]
            local_verified_runs_count = len(complete_rows)
            excluded_local_runs_count = sum(
                1 for r in complete_rows if r["run_id"] not in staged_run_set and r["run_id"] in cached_skipped
            )
            unstaged_verified_runs_count = sum(
                1
                for r in complete_rows
                if r["run_id"] not in staged_run_set and r["run_id"] not in cached_skipped
            )

    fresh = (
        len(unstaged_posttrain) == 0
        and new_proofs_count == 0
        and (unstaged_verified_runs_count is None or unstaged_verified_runs_count == 0)
    )
    return {
        "fresh": fresh,
        "dataset_repo": config.dataset_repo,
        "public_bucket": config.public_bucket,
        "staged_eval_runs": len(config.staged_eval_runs),
        "staged_proofs": len(config.staged_proofs),
        "staged_posttrain_datasets": len(config.staged_posttrain_datasets),
        "staged_tables": len(config.staged_tables),
        "up_to_date_posttrain": up_to_date_posttrain,
        "absent_local_posttrain": absent_local_posttrain,
        "unstaged_posttrain": unstaged_posttrain,
        "local_proofs": local_proofs_count,
        "unstaged_proofs": new_proofs_count,
        "local_verified_runs": local_verified_runs_count,
        "excluded_local_runs": excluded_local_runs_count,
        "unstaged_verified_runs": unstaged_verified_runs_count,
    }


def stage_local(
    *,
    repo_root: Path,
    catalog_path: Path,
    ztd_bin: Path,
    version: str,
    work_dir: Path,
    client: BucketClient | None,
    eval_project_root: Path | None = None,
    include_archived: bool = True,
    max_runs: int | None = None,
    write_parquet: bool = True,
    replace_existing: bool = False,
) -> dict[str, Any]:
    """Export all verified publishable runs, proofs, and curated post-training datasets from campaign host."""
    version = validate_version(version)
    eval_root = eval_project_root.resolve() if eval_project_root is not None else repo_root
    if not eval_root.is_dir():
        raise ValidationError(f"eval project root not found: {eval_root}")
    config = load_catalog(catalog_path)
    if not ztd_bin.is_file():
        raise ValidationError(f"ztd binary not found: {ztd_bin}")

    stage_root = work_dir / f"host-stage-v{version}"
    stage_root.mkdir(parents=True, exist_ok=True)
    raw_doc = json.loads(catalog_path.read_text(encoding="utf-8"))

    # 1. List verified runs via ztd CLI (respecting encrypted .ztd/ vault boundary)
    list_argv = [str(ztd_bin), "eval", "runs", "list", "--status", "verified", "--json", "--project-root", str(eval_root)]
    if include_archived:
        list_argv.append("--archived")
    listed_proc = _run_cmd(list_argv)
    listed_doc = _expect_dict(json.loads(listed_proc.stdout), "runs list")
    run_rows = _expect_list(listed_doc.get("runs") or [], "runs list.runs")
    if max_runs is not None:
        run_rows = run_rows[:max_runs]

    staged_runs: list[dict[str, Any]] = []
    skipped_runs: list[dict[str, str]] = []
    rollup_runs: list[dict[str, Any]] = []
    rollup_assignments: list[dict[str, Any]] = []
    rollup_leaderboard: list[dict[str, Any]] = []
    upload_queue: list[tuple[Path | bytes, str]] = []

    def flush_uploads(force: bool = False) -> None:
        if client is None or not upload_queue:
            return
        if force or len(upload_queue) >= 40:
            client.upload_files(config.staging_bucket, upload_queue)
            upload_queue.clear()

    existing_staging_sizes = (
        {e.path: e.size_bytes for e in client.list_tree(config.staging_bucket)} if client is not None else {}
    )
    existing_staging = set(existing_staging_sizes)
    existing_public_eval_runs = (
        {e.path: e.size_bytes for e in client.list_tree(config.public_bucket, prefix="eval-runs/runs/")}
        if client is not None
        else {}
    )

    def _staged_file_intact(remote_path: str, file_rec: dict[str, Any]) -> bool:
        if client is None:
            return True
        expected_size = file_rec.get("size_bytes")
        if not isinstance(expected_size, int) or isinstance(expected_size, bool):
            return False
        return existing_staging_sizes.get(remote_path) == expected_size

    def _stage_or_verify_object(
        local_path: Path,
        remote_rel: str,
        label: str,
        *,
        allow_unpinned_staging_replace: bool = False,
    ) -> tuple[str, int]:
        local_size = local_path.stat().st_size
        local_sha = sha256_file(local_path)
        if remote_rel not in existing_staging or replace_existing:
            upload_queue.append((local_path, remote_rel))
            return local_sha, local_size
        if allow_unpinned_staging_replace:
            if remote_rel not in existing_public_eval_runs:
                # Non-content-addressed eval-run export left in staging by an earlier
                # interrupted stage-local (never pinned in catalog or published publicly):
                # replace cleanly with the fresh leak-scanned local export.
                upload_queue.append((local_path, remote_rel))
                return local_sha, local_size
            if client is not None:
                # Already published in immutable public_bucket (INV-REL-DATA-02):
                # adopt the immutable public digest without overwriting staging.
                pub_path = safe_join(stage_root, "_public-verify.bin")
                try:
                    if not client.download_file(config.public_bucket, remote_rel, pub_path):
                        raise DatasetReleaseError(
                            f"existing public object disappeared: {config.public_bucket}/{remote_rel}"
                        )
                    pub_sha = sha256_file(pub_path)
                    pub_size = pub_path.stat().st_size
                    if existing_staging_sizes.get(remote_rel) != pub_size:
                        raise DatasetReleaseError(
                            f"existing staging object {config.staging_bucket}/{remote_rel} size "
                            f"({existing_staging_sizes.get(remote_rel)}) differs from immutable public object ({pub_size})"
                        )
                    return pub_sha, pub_size
                finally:
                    if pub_path.exists():
                        pub_path.unlink()
        if existing_staging_sizes[remote_rel] != local_size:
            raise DatasetReleaseError(
                f"existing staging object {config.staging_bucket}/{remote_rel} size "
                f"({existing_staging_sizes[remote_rel]}) differs from {label} ({local_size}); "
                "refusing to record mismatched digest"
            )
        if client is not None:
            check_path = safe_join(stage_root, "_staging-verify.bin")
            try:
                if not client.download_file(config.staging_bucket, remote_rel, check_path):
                    raise DatasetReleaseError(
                        f"existing staging object disappeared: {config.staging_bucket}/{remote_rel}"
                    )
                remote_sha = sha256_file(check_path)
                if remote_sha != local_sha:
                    raise DatasetReleaseError(
                        f"existing staging object {config.staging_bucket}/{remote_rel} sha256 "
                        f"({remote_sha}) differs from {label} ({local_sha}); "
                        "refusing to record mismatched digest"
                    )
            finally:
                if check_path.exists():
                    check_path.unlink()
        return local_sha, local_size

    # Pre-compute preserved runs, post-training datasets, & tables so repeat
    # stage-local runs never overwrite already-pinned immutable digests (e.g.
    # non-deterministic Parquet metadata across pyarrow versions) and skip
    # expensive re-exports when zero new verified runs exist.
    preserved_runs: dict[str, dict[str, Any]] = {}
    preserved_posttrain: dict[tuple[str, str], dict[str, Any]] = {}
    preserved_tables_ready = False
    if not replace_existing:
        for prev_run in raw_doc.get("staged_eval_runs", []):
            rid = prev_run["run_id"]
            if is_excluded_catalog(prev_run.get("catalog_id", ""), config):
                continue
            if any(is_excluded_model(m, config) for m in prev_run.get("models", [])):
                continue
            if not all(
                _staged_file_intact(f"eval-runs/runs/{rid}/{f['path']}", f) for f in prev_run.get("files", [])
            ):
                continue
            preserved_runs[rid] = prev_run
        for prev_ds in raw_doc.get("staged_posttrain_datasets", []):
            key = (prev_ds["track"], prev_ds["id"])
            rev = prev_ds["revision_sha256"]
            if not all(
                _staged_file_intact(f"datasets/{key[0]}/{key[1]}/{rev}/{f['path']}", f)
                for f in prev_ds.get("files", [])
            ):
                continue
            preserved_posttrain[key] = prev_ds
        prev_tables = raw_doc.get("staged_tables", [])
        if prev_tables and all(
            _staged_file_intact(f"tables/{t['sha256']}/{t['path']}", t) for t in prev_tables
        ):
            preserved_tables_ready = True

    preserved_run_ids = set(preserved_runs)

    cached_skipped = {} if replace_existing else _load_skipped_runs_cache(eval_root, config)
    new_candidate_runs = [
        r
        for r in run_rows
        if isinstance(r, dict)
        and _is_complete_run_row(r)
        and isinstance(r.get("run_id"), str)
        and r["run_id"] not in preserved_run_ids
        and r["run_id"] not in cached_skipped
    ]
    skip_run_exports = (
        not replace_existing
        and len(new_candidate_runs) == 0
        and len(preserved_run_ids) > 0
        and (not write_parquet or preserved_tables_ready)
    )
    if skip_run_exports:
        _log(
            f"all {len(preserved_run_ids)} publishable eval runs and rollups are already staged; "
            "skipping run re-export (pass --replace-existing to force)"
        )
        for rid, reason in sorted(cached_skipped.items()):
            skipped_runs.append({"run_id": rid, "reason": reason})

    for row in ([] if skip_run_exports else run_rows):
        run_id = _expect_str(row.get("run_id"), "run.run_id")
        if not SAFE_ID_RE.match(run_id):
            skipped_runs.append({"run_id": run_id, "reason": "unsafe_run_id"})
            continue
        cached_reason = cached_skipped.get(run_id)
        if not replace_existing and cached_reason and cached_reason.startswith(_PERMANENT_SKIP_PREFIXES):
            skipped_runs.append({"run_id": run_id, "reason": cached_reason})
            continue
        if not _is_complete_run_row(row):
            _log(
                f"skipping incomplete run {run_id} "
                f"(expected={row.get('expected_assignments')}, terminal={row.get('terminal')}, "
                f"queued={row.get('queued')}, running={row.get('running')})"
            )
            skipped_runs.append({"run_id": run_id, "reason": "incomplete_population"})
            continue

        rel_export_dir = f"export/datasets-stage-v{version}/{run_id}"
        export_abs = safe_join(eval_root / ".ztd", rel_export_dir)
        export_proc = _run_cmd(
            [
                str(ztd_bin),
                "eval",
                "runs",
                "export",
                run_id,
                "--output-dir",
                rel_export_dir,
                "--json",
                "--project-root",
                str(eval_root),
            ],
            check=False,
        )
        if export_proc.returncode != 0:
            stderr_lower = export_proc.stderr.lower()
            matched_marker = next((m for m in INELIGIBLE_EXPORT_MARKERS if m in stderr_lower), None)
            if export_abs.exists():
                safe_rmtree(export_abs, protected=(repo_root, eval_root))
            if matched_marker is not None:
                _log(f"skipping ineligible run {run_id}: {matched_marker}")
                skipped_runs.append({"run_id": run_id, "reason": f"ineligible_export:{matched_marker}"})
                continue
            raise DatasetReleaseError(
                f"command failed ({export_proc.returncode}): ztd eval runs export {run_id}\nstderr: {export_proc.stderr.strip()}"
            )
        try:
            summary_path = export_abs / "run_summary.json"
            if not summary_path.is_file():
                skipped_runs.append({"run_id": run_id, "reason": "missing_run_summary"})
                continue
            summary = _expect_dict(json.loads(summary_path.read_text(encoding="utf-8")), str(summary_path))
            catalog_id = str(summary.get("catalog_id") or "")
            if is_excluded_catalog(catalog_id, config):
                skipped_runs.append({"run_id": run_id, "reason": f"excluded_catalog:{catalog_id}"})
                continue

            models = _extract_models_from_run_export(export_abs)
            excluded_models = [m for m in models if is_excluded_model(m, config)]
            if excluded_models:
                skipped_runs.append({"run_id": run_id, "reason": f"excluded_model:{','.join(excluded_models)}"})
                continue

            # Prepare publishable run bundle directory (excluding .sqlite)
            prev_run = preserved_runs.get(run_id)
            prev_run_files = {f["path"]: f for f in prev_run.get("files", [])} if prev_run is not None else {}
            export_files = [
                fpath for fpath in sorted(export_abs.iterdir()) if fpath.is_file() and not fpath.name.endswith(".sqlite")
            ]
            expected_run_names = {fpath.name for fpath in export_files}
            if write_parquet:
                expected_run_names |= {f"{fpath.stem}.parquet" for fpath in export_files if fpath.suffix == ".jsonl"}

            rollup_source_dir = export_abs
            if prev_run is not None and expected_run_names <= set(prev_run_files):
                _log(f"eval run {run_id} is already staged; preserving pinned digests (collecting rollup rows only)")
            else:
                run_leak_findings: list[str] = []
                for fpath in export_files:
                    validate_publishable_path(fpath.name)
                    run_leak_findings.extend(scan_file_for_leaks(fpath, check_host_paths=True))
                if run_leak_findings:
                    _log(
                        f"quarantining run {run_id}: failed leak scan "
                        f"({len(run_leak_findings)} finding(s); first: {run_leak_findings[0]})"
                    )
                    skipped_runs.append({"run_id": run_id, "reason": "leak_scan_quarantined"})
                    continue

                run_stage_dir = safe_join(stage_root, f"eval-runs/runs/{run_id}")
                run_stage_dir.mkdir(parents=True, exist_ok=True)
                rollup_source_dir = run_stage_dir
                run_files: list[dict[str, Any]] = []
                for fpath in export_files:
                    dst = safe_join(run_stage_dir, fpath.name)
                    shutil.copyfile(fpath, dst)
                    remote_rel = f"eval-runs/runs/{run_id}/{fpath.name}"
                    if fpath.name in prev_run_files and _staged_file_intact(remote_rel, prev_run_files[fpath.name]):
                        run_files.append(prev_run_files[fpath.name])
                    else:
                        rows_cnt = _count_jsonl_rows(dst) if dst.suffix == ".jsonl" else None
                        local_sha, local_size = _stage_or_verify_object(
                            dst,
                            remote_rel,
                            "locally staged file",
                            allow_unpinned_staging_replace=(fpath.name not in prev_run_files),
                        )
                        run_files.append(
                            {
                                "path": fpath.name,
                                "sha256": local_sha,
                                "size_bytes": local_size,
                                **({"rows": rows_cnt} if rows_cnt is not None else {}),
                            }
                        )

                    if write_parquet and dst.suffix == ".jsonl":
                        pq_name = f"{dst.stem}.parquet"
                        pq_remote = f"eval-runs/runs/{run_id}/{pq_name}"
                        if pq_name in prev_run_files and _staged_file_intact(pq_remote, prev_run_files[pq_name]):
                            run_files.append(prev_run_files[pq_name])
                        else:
                            pq_path = safe_join(run_stage_dir, pq_name)
                            pq_rows = _jsonl_to_parquet(dst, pq_path)
                            pq_sha, pq_size = _stage_or_verify_object(
                                pq_path,
                                pq_remote,
                                "locally generated parquet",
                                allow_unpinned_staging_replace=(pq_name not in prev_run_files),
                            )
                            run_files.append(
                                {
                                    "path": pq_name,
                                    "sha256": pq_sha,
                                    "size_bytes": pq_size,
                                    "rows": pq_rows,
                                }
                            )

                staged_runs.append(
                    {
                        "run_id": run_id,
                        "campaign_id": str(summary.get("campaign_id") or row.get("campaign_id") or ""),
                        "catalog_id": catalog_id,
                        "release": str(summary.get("release") or f"v{version}"),
                        "models": list(models),
                        "files": sorted(run_files, key=lambda x: x["path"]),
                    }
                )

            rollup_runs.append(summary)
            ms_file = rollup_source_dir / "model_summaries.jsonl"
            if ms_file.is_file():
                for raw_line in ms_file.read_text(encoding="utf-8").splitlines():
                    if raw_line.strip():
                        rollup_leaderboard.append(json.loads(raw_line))
            asgn_file = rollup_source_dir / "assignments.jsonl"
            if asgn_file.is_file():
                for raw_line in asgn_file.read_text(encoding="utf-8").splitlines():
                    if raw_line.strip():
                        rec = json.loads(raw_line)
                        # Keep compact rollup row without full multi-KB transcripts
                        rollup_assignments.append(
                            {
                                "run_id": run_id,
                                "campaign_id": summary.get("campaign_id"),
                                "catalog_id": catalog_id,
                                "projection": rec.get("projection"),
                                "resource_summary": rec.get("resource_summary"),
                            }
                        )
        finally:
            if export_abs.exists():
                safe_rmtree(export_abs, protected=(repo_root, eval_root))
        flush_uploads()

    # 2. Content-addressed public proofs (.ztd/public-proofs/<64-hex>)
    staged_proofs: list[dict[str, Any]] = []
    proofs_dir = eval_root / ".ztd" / "public-proofs"
    if proofs_dir.is_dir():
        for proof_file in sorted(proofs_dir.iterdir()):
            if not proof_file.is_file() or not SHA256_RE.match(proof_file.name):
                continue
            digest = sha256_file(proof_file)
            if digest != proof_file.name:
                _log(f"skipping proof whose filename != sha256: {proof_file.name}")
                continue
            remote_rel = f"eval-runs/proofs/{digest}"
            staged_proofs.append({"sha256": digest, "size_bytes": proof_file.stat().st_size})
            if remote_rel not in existing_staging:
                upload_queue.append((proof_file, remote_rel))
                flush_uploads()

    # 3. Curated Tier 3 post-training datasets
    staged_posttrain: list[dict[str, Any]] = []
    for src in config.curated_posttrain_sources:
        src_dir = safe_join(repo_root, src.source_dir)
        if not src_dir.is_dir():
            _log(f"skipping absent curated posttrain source: {src.source_dir}")
            continue
        present = _resolve_curated_files(src_dir, src.include_files)
        if not present:
            continue
        # Compute deterministic revision digest across included source files (with leak scan)
        rev_sha = _compute_posttrain_revision(src_dir, present, scan_leaks=True)

        prev_ds = preserved_posttrain.get((src.track, src.id))
        prev_ds_files = (
            {f["path"]: f for f in prev_ds.get("files", [])}
            if prev_ds is not None and prev_ds.get("revision_sha256") == rev_sha
            else {}
        )
        expected_ds_names = set(present) | {"README.md"}
        if write_parquet:
            expected_ds_names |= {f"{Path(fname).stem}.parquet" for fname in present if fname.endswith(".jsonl")}
        if prev_ds is not None and prev_ds.get("revision_sha256") == rev_sha and expected_ds_names <= set(prev_ds_files):
            _log(
                f"curated posttrain dataset {src.track}/{src.id}@{rev_sha[:12]} is already staged; "
                "preserving pinned digests"
            )
            continue

        ds_stage_dir = safe_join(stage_root, f"datasets/{src.track}/{src.id}/{rev_sha}")
        ds_stage_dir.mkdir(parents=True, exist_ok=True)
        ds_files: list[dict[str, Any]] = []
        for fname in sorted(present):
            fpath = safe_join(src_dir, fname)
            dst = safe_join(ds_stage_dir, fname)
            shutil.copyfile(fpath, dst)
            remote_rel = f"datasets/{src.track}/{src.id}/{rev_sha}/{fname}"
            if fname in prev_ds_files and _staged_file_intact(remote_rel, prev_ds_files[fname]):
                ds_files.append(prev_ds_files[fname])
            else:
                rows_cnt = _count_jsonl_rows(dst) if dst.suffix == ".jsonl" else None
                local_sha, local_size = _stage_or_verify_object(dst, remote_rel, "locally staged file")
                ds_files.append(
                    {
                        "path": fname,
                        "sha256": local_sha,
                        "size_bytes": local_size,
                        **({"rows": rows_cnt} if rows_cnt is not None else {}),
                    }
                )
            if write_parquet and dst.suffix == ".jsonl":
                pq_name = f"{dst.stem}.parquet"
                pq_remote = f"datasets/{src.track}/{src.id}/{rev_sha}/{pq_name}"
                if pq_name in prev_ds_files and _staged_file_intact(pq_remote, prev_ds_files[pq_name]):
                    ds_files.append(prev_ds_files[pq_name])
                else:
                    pq_path = safe_join(ds_stage_dir, pq_name)
                    pq_rows = _jsonl_to_parquet(dst, pq_path)
                    pq_sha, pq_size = _stage_or_verify_object(pq_path, pq_remote, "locally generated parquet")
                    ds_files.append(
                        {
                            "path": pq_name,
                            "sha256": pq_sha,
                            "size_bytes": pq_size,
                            "rows": pq_rows,
                        }
                    )

        # Per-dataset datacard README.md
        card_remote = f"datasets/{src.track}/{src.id}/{rev_sha}/README.md"
        if "README.md" in prev_ds_files and _staged_file_intact(card_remote, prev_ds_files["README.md"]):
            ds_files.append(prev_ds_files["README.md"])
        else:
            card_path = safe_join(ds_stage_dir, "README.md")
            card_path.write_text(
                "\n".join(
                    [
                        f"# ztd Post-Training Dataset: `{src.id}`",
                        "",
                        src.description,
                        "",
                        f"- **Track:** `{src.track}`",
                        "- **License:** Apache-2.0",
                        f"- **Revision SHA-256:** `{rev_sha}`",
                        "",
                    ]
                ),
                encoding="utf-8",
            )
            card_sha, card_size = _stage_or_verify_object(card_path, card_remote, "locally rendered README.md")
            ds_files.append({"path": "README.md", "sha256": card_sha, "size_bytes": card_size})

        staged_posttrain.append(
            {
                "id": src.id,
                "track": src.track,
                "revision_sha256": rev_sha,
                "description": src.description,
                "files": sorted(ds_files, key=lambda x: x["path"]),
            }
        )
        flush_uploads()

    # 4. Tier 4 Release Analytics Rollups (content-addressed in staging: tables/<sha256>/<name>.parquet)
    staged_tables: list[dict[str, Any]] = []
    tables_dir = safe_join(stage_root, f"releases/v{version}/tables")
    tables_dir.mkdir(parents=True, exist_ok=True)
    for tbl_name, rows in (
        ("runs", rollup_runs),
        ("assignments", rollup_assignments),
        ("leaderboard", rollup_leaderboard),
    ):
        if not rows:
            continue
        jsonl_path = safe_join(tables_dir, f"{tbl_name}.jsonl")
        with jsonl_path.open("w", encoding="utf-8") as fh:
            for rec in rows:
                fh.write(json.dumps(rec, sort_keys=True, ensure_ascii=False) + "\n")
        if write_parquet:
            pq_name = f"{tbl_name}.parquet"
            pq_path = safe_join(tables_dir, pq_name)
            pq_rows = _jsonl_to_parquet(jsonl_path, pq_path)
            pq_sha = sha256_file(pq_path)
            remote_rel = f"tables/{pq_sha}/{pq_name}"
            staged_tables.append(
                {
                    "path": pq_name,
                    "sha256": pq_sha,
                    "size_bytes": pq_path.stat().st_size,
                    "rows": pq_rows,
                }
            )
            if remote_rel not in existing_staging:
                upload_queue.append((pq_path, remote_rel))
        jsonl_path.unlink()

    flush_uploads(force=True)

    # Merge previously staged entries by default so running stage-local on a host
    # with a subset of proofs, runs, or archived local dataset directories never
    # drops already-staged immutable artifacts.
    merged_runs: dict[str, dict[str, Any]] = {}
    merged_proofs: dict[str, dict[str, Any]] = {}
    merged_posttrain: dict[tuple[str, str], dict[str, Any]] = {}
    merged_tables: list[dict[str, Any]] = staged_tables

    if not replace_existing:
        for prev_run in raw_doc.get("staged_eval_runs", []):
            rid = prev_run["run_id"]
            if is_excluded_catalog(prev_run.get("catalog_id", ""), config):
                continue
            if any(is_excluded_model(m, config) for m in prev_run.get("models", [])):
                continue
            if not all(
                _staged_file_intact(f"eval-runs/runs/{rid}/{f['path']}", f) for f in prev_run.get("files", [])
            ):
                _log(f"dropping previously pinned run missing or size-mismatched in staging: {rid}")
                continue
            merged_runs[rid] = prev_run

        for prev_proof in raw_doc.get("staged_proofs", []):
            sha = prev_proof["sha256"]
            if not _staged_file_intact(f"eval-runs/proofs/{sha}", prev_proof):
                _log(f"dropping previously pinned proof missing or size-mismatched in staging: {sha}")
                continue
            merged_proofs[sha] = prev_proof

        for prev_ds in raw_doc.get("staged_posttrain_datasets", []):
            key = (prev_ds["track"], prev_ds["id"])
            rev = prev_ds["revision_sha256"]
            if not all(
                _staged_file_intact(f"datasets/{key[0]}/{key[1]}/{rev}/{f['path']}", f)
                for f in prev_ds.get("files", [])
            ):
                _log(f"dropping previously pinned posttrain dataset missing or size-mismatched in staging: {key[0]}/{key[1]}")
                continue
            merged_posttrain[key] = prev_ds

        if not merged_tables:
            preserved_tables: list[dict[str, Any]] = []
            for prev_tbl in raw_doc.get("staged_tables", []):
                if not _staged_file_intact(f"tables/{prev_tbl['sha256']}/{prev_tbl['path']}", prev_tbl):
                    continue
                preserved_tables.append(prev_tbl)
            merged_tables = preserved_tables

    for r in staged_runs:
        merged_runs[r["run_id"]] = r
    for p in staged_proofs:
        merged_proofs[p["sha256"]] = p
    for ds in staged_posttrain:
        merged_posttrain[(ds["track"], ds["id"])] = ds

    # Atomically update eval/datasets-release.json
    raw_doc["staged_eval_runs"] = [merged_runs[k] for k in sorted(merged_runs)]
    raw_doc["staged_proofs"] = [merged_proofs[k] for k in sorted(merged_proofs)]
    raw_doc["staged_posttrain_datasets"] = [merged_posttrain[k] for k in sorted(merged_posttrain)]
    raw_doc["staged_tables"] = sorted(merged_tables, key=lambda x: x["path"])
    tmp_catalog = catalog_path.with_name(f".{catalog_path.name}.tmp.{os.getpid()}")
    tmp_catalog.write_text(json.dumps(raw_doc, indent=2) + "\n", encoding="utf-8")
    os.replace(tmp_catalog, catalog_path)

    # Re-validate updated catalog fail-closed
    load_catalog(catalog_path)
    if not skip_run_exports and max_runs is None:
        _save_skipped_runs_cache(eval_root, config, skipped_runs)

    return {
        "version": f"v{version}",
        "staged_eval_runs": len(merged_runs),
        "exported_eval_runs": len(staged_runs),
        "skipped_eval_runs": len(skipped_runs),
        "staged_proofs": len(merged_proofs),
        "staged_posttrain_datasets": len(merged_posttrain),
        "staged_tables": len(merged_tables),
        "uploaded_to_staging": client is not None,
    }


# ---------------------------------------------------------------------------
# CLI entrypoint
# ---------------------------------------------------------------------------


def _build_client(args: argparse.Namespace, *, anonymous: bool = False) -> BucketClient:
    if getattr(args, "local_buckets_dir", None):
        return LocalBucketClient(Path(args.local_buckets_dir))
    if anonymous:
        return HfBucketClient(token=False)
    token = resolve_token(Path(args.token_file) if args.token_file else None, required=True)
    return HfBucketClient(token=token)


def _build_dataset_repo_client(args: argparse.Namespace, *, anonymous: bool = False) -> DatasetRepoClient:
    if getattr(args, "local_dataset_repos_dir", None):
        return LocalDatasetRepoClient(Path(args.local_dataset_repos_dir))
    if anonymous:
        return HfDatasetRepoClient(token=False)
    token = resolve_token(Path(args.token_file) if args.token_file else None, required=True)
    return HfDatasetRepoClient(token=token)


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="release_datasets.py",
        description="Release, verify, and publish ztd Apache 2.0 datasets to Hugging Face Storage Buckets and Dataset Hub.",
    )
    parser.add_argument("--repo-root", type=Path, default=Path.cwd(), help="Repository root directory.")
    parser.add_argument(
        "--catalog",
        type=Path,
        default=None,
        help="Path to datasets-release.json (default: <repo-root>/eval/datasets-release.json).",
    )
    parser.add_argument(
        "--token-file",
        type=Path,
        default=None,
        help="Read Hugging Face token from file instead of HF_DATASETS_PUBLISH_TOKEN / HF_TOKEN.",
    )
    parser.add_argument(
        "--local-buckets-dir",
        type=Path,
        default=None,
        help="Use a local filesystem directory instead of remote HF Buckets (for offline tests).",
    )
    parser.add_argument(
        "--local-dataset-repos-dir",
        type=Path,
        default=None,
        help="Use a local filesystem directory instead of remote HF Dataset repos (for offline tests).",
    )

    sub = parser.add_subparsers(dest="command", required=True)

    p_val = sub.add_parser("validate-catalog", help="Validate catalog schema, digests, and in-repo sources.")
    p_val.add_argument("--check-sources", action="store_true", help="Also verify Tier 1 repo files exist.")

    p_chk = sub.add_parser("check", help="Verify HF bucket publish credentials via _preflight probe.")
    p_chk.add_argument("--check-staging", action="store_true", help="Also probe read access to the staging bucket.")
    p_chk.add_argument(
        "--check-dataset-repo",
        action="store_true",
        help="Also verify access to the companion HF Dataset repo configured in dataset_repo.",
    )

    p_fresh = sub.add_parser("check-freshness", help="Check whether local datasets, proofs, or runs have unstaged updates.")
    p_fresh.add_argument(
        "--eval-project-root",
        type=Path,
        default=None,
        help="Optional campaign runtime root holding prod .ztd/ runs and proofs (defaults to --repo-root).",
    )
    p_fresh.add_argument("--ztd-bin", type=Path, default=None, help="Optional built ztd binary to inspect local verified runs.")
    p_fresh.add_argument("--no-archived", action="store_true", help="Exclude archived runs when checking local runs.")
    p_fresh.add_argument("--fail-on-stale", action="store_true", help="Exit 1 if any unstaged local datasets or runs exist.")

    p_stage = sub.add_parser("stage-local", help="Export verified runs, proofs, and post-train datasets on campaign host.")
    p_stage.add_argument("--version", required=True, help="Target release version (X.Y.Z or vX.Y.Z).")
    p_stage.add_argument(
        "--eval-project-root",
        type=Path,
        default=None,
        help="Optional campaign runtime root holding prod .ztd/ runs and proofs (defaults to --repo-root).",
    )
    p_stage.add_argument("--ztd-bin", type=Path, required=True, help="Path to built ztd binary.")
    p_stage.add_argument("--work-dir", type=Path, required=True, help="Explicit scratch directory (e.g., .ztd/tmp/datasets).")
    p_stage.add_argument("--no-upload", action="store_true", help="Export and pin lockfile without uploading to staging.")
    p_stage.add_argument("--no-parquet", action="store_true", help="Skip Parquet generation (JSONL/CSV/JSON only).")
    p_stage.add_argument("--no-archived", action="store_true", help="Exclude archived runs.")
    p_stage.add_argument("--max-runs", type=int, default=None, help="Optional cap on number of verified runs exported.")
    p_stage.add_argument(
        "--replace-existing",
        action="store_true",
        help="Replace previously staged catalog entries instead of merging with local exports.",
    )

    p_t1 = sub.add_parser("build-tier1", help="Build Tier 1 benchmarks and assemble signed-ready BOM.")
    p_t1.add_argument("--version", required=True, help="Release version (X.Y.Z or vX.Y.Z).")
    p_t1.add_argument("--revision", required=True, help="40-hex git commit SHA.")
    p_t1.add_argument("--stage-dir", type=Path, required=True, help="Output directory for staged release set.")
    p_t1.add_argument("--work-dir", type=Path, required=True, help="Explicit scratch directory.")
    p_t1.add_argument("--ztd-bin", type=Path, default=None, help="Path to built ztd binary for suite exports.")
    p_t1.add_argument("--sign", action="store_true", help="Keylessly sign BOM and checksums via cosign OIDC.")

    p_vst = sub.add_parser(
        "verify-staging",
        help="Verify every pinned catalog entry against HF staging and immutable public buckets.",
    )
    p_vst.add_argument("--work-dir", type=Path, required=True, help="Explicit bounded scratch directory.")
    p_vst.add_argument(
        "--public-only",
        action="store_true",
        help="Anonymously verify only catalog entries that overlap existing immutable objects in public_bucket.",
    )
    p_vst.add_argument(
        "--scan-leaks",
        action="store_true",
        help="Also run secret and host-path leak scans across every downloaded staging artifact.",
    )
    p_vst.add_argument(
        "--reconcile",
        action="store_true",
        help="Update drifted non-content-addressed digests in eval/datasets-release.json from verified staging objects.",
    )

    p_vs = sub.add_parser("verify-set", help="Verify a staged release set offline.")
    p_vs.add_argument("--version", required=True, help="Release version (X.Y.Z or vX.Y.Z).")
    p_vs.add_argument("--revision", required=True, help="40-hex git commit SHA.")
    p_vs.add_argument("--stage-dir", type=Path, required=True, help="Staged release directory.")
    p_vs.add_argument("--require-signatures", action="store_true", help="Require and verify cosign .sigstore.json bundles.")
    p_vs.add_argument("--cosign-identity", default=None, help="Override expected cosign OIDC certificate identity.")

    p_pub = sub.add_parser("publish", help="Stream-verify and publish release set to HF public bucket and Dataset Card repo.")
    p_pub.add_argument("--version", required=True, help="Release version (X.Y.Z or vX.Y.Z).")
    p_pub.add_argument("--revision", required=True, help="40-hex git commit SHA.")
    p_pub.add_argument("--stage-dir", type=Path, required=True, help="Staged release directory.")
    p_pub.add_argument("--work-dir", type=Path, required=True, help="Explicit bounded streaming scratch directory.")
    p_pub.add_argument("--rehearsal-namespace", default=None, help="Isolated _rehearsal/<run>-<attempt> prefix.")
    p_pub.add_argument("--skip-signature-check", action="store_true", help="Skip cosign check (local offline tests only).")
    p_pub.add_argument("--skip-dataset-card", action="store_true", help="Skip syncing companion HF Dataset repo.")
    p_pub.add_argument("--cosign-identity", default=None, help="Override expected cosign OIDC certificate identity.")

    p_pro = sub.add_parser("promote", help="Promote or roll back latest.json to a verified release version.")
    p_pro.add_argument("--version", required=True, help="Published release version (X.Y.Z or vX.Y.Z).")
    p_pro.add_argument("--stage-dir", type=Path, default=None, help="Optional staged dir containing LICENSE/NOTICE/README.md.")
    p_pro.add_argument("--rehearsal-namespace", default=None, help="Isolated _rehearsal/<run>-<attempt> prefix.")

    p_card = sub.add_parser("sync-dataset-card", help="Render, validate, and publish the Apache 2.0 HF Dataset Card repo.")
    p_card.add_argument(
        "--version",
        default="latest",
        help="Published release version (X.Y.Z, vX.Y.Z, or 'latest' to auto-detect from bucket latest.json).",
    )
    p_card.add_argument("--stage-dir", type=Path, default=None, help="Optional staged dir containing DATASET_CARD.md/LICENSE/NOTICE.")
    p_card.add_argument("--output-dir", type=Path, default=None, help="Optional directory to write rendered card bundle files.")
    p_card.add_argument("--dry-run", action="store_true", help="Render and validate the dataset card without uploading to HF.")

    p_cln = sub.add_parser("clean-rehearsal", help="Delete only an isolated _rehearsal/<run>-<attempt> namespace.")
    p_cln.add_argument("--rehearsal-namespace", required=True, help="Isolated _rehearsal/<run>-<attempt> prefix.")

    p_vp = sub.add_parser("verify-public", help="Verify public anonymous bucket access, cosign bundle, and Dataset Card repo.")
    p_vp.add_argument("--version", required=True, help="Release version (X.Y.Z or vX.Y.Z).")
    p_vp.add_argument("--revision", default=None, help="Expected 40-hex git commit SHA.")
    p_vp.add_argument("--work-dir", type=Path, required=True, help="Explicit scratch directory.")
    p_vp.add_argument("--rehearsal-namespace", default=None, help="Isolated _rehearsal/<run>-<attempt> prefix.")
    p_vp.add_argument("--skip-signature-check", action="store_true", help="Skip cosign verification (offline tests only).")
    p_vp.add_argument("--skip-dataset-card", action="store_true", help="Skip anonymous HF Dataset repo verification.")
    p_vp.add_argument("--cosign-identity", default=None, help="Override expected cosign OIDC certificate identity.")
    p_vp.add_argument("--sample-limit", type=int, default=10, help="Number of artifacts to download and hash-verify.")

    return parser


def main(argv: Sequence[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(list(argv) if argv is not None else None)
    repo_root: Path = args.repo_root.resolve()
    catalog_path: Path = (args.catalog if args.catalog is not None else repo_root / DEFAULT_CATALOG_PATH).resolve()

    try:
        if args.command == "validate-catalog":
            cfg = load_catalog(catalog_path)
            if args.check_sources:
                errs = verify_repo_sources_exist(repo_root, cfg)
                if errs:
                    raise ValidationError("in-repo Tier 1 source checks failed:\n" + "\n".join(errs))
            out = {
                "valid": True,
                "public_bucket": cfg.public_bucket,
                "staging_bucket": cfg.staging_bucket,
                "dataset_repo": cfg.dataset_repo,
                "tier1_sources": len(cfg.tier1_benchmarks.in_repo_sources),
                "staged_eval_runs": len(cfg.staged_eval_runs),
                "staged_proofs": len(cfg.staged_proofs),
                "staged_posttrain_datasets": len(cfg.staged_posttrain_datasets),
                "staged_tables": len(cfg.staged_tables),
            }
        elif args.command == "check":
            cfg = load_catalog(catalog_path)
            client = _build_client(args)
            repo_client = (
                _build_dataset_repo_client(args)
                if args.check_dataset_repo and cfg.dataset_repo
                else None
            )
            out = check_credentials(
                client=client,
                public_bucket=cfg.public_bucket,
                staging_bucket=cfg.staging_bucket if args.check_staging else None,
                dataset_repo=cfg.dataset_repo if args.check_dataset_repo else None,
                dataset_repo_client=repo_client,
            )
        elif args.command == "check-freshness":
            out = check_freshness(
                repo_root=repo_root,
                catalog_path=catalog_path,
                eval_project_root=args.eval_project_root.resolve() if args.eval_project_root else None,
                ztd_bin=args.ztd_bin.resolve() if args.ztd_bin else None,
                include_archived=not args.no_archived,
            )
            print(json.dumps(out, indent=2))
            if args.fail_on_stale and not out["fresh"]:
                return 1
            return 0
        elif args.command == "stage-local":
            if args.max_runs is not None and args.max_runs < 1:
                raise ValidationError("--max-runs must be >= 1")
            client = None if args.no_upload else _build_client(args)
            out = stage_local(
                repo_root=repo_root,
                catalog_path=catalog_path,
                ztd_bin=args.ztd_bin.resolve(),
                version=args.version,
                work_dir=args.work_dir.resolve(),
                client=client,
                eval_project_root=args.eval_project_root.resolve() if args.eval_project_root else None,
                include_archived=not args.no_archived,
                max_runs=args.max_runs,
                write_parquet=not args.no_parquet,
                replace_existing=args.replace_existing,
            )
        elif args.command == "build-tier1":
            cfg = load_catalog(catalog_path)
            stage_dir = args.stage_dir.resolve()
            stage_dir.mkdir(parents=True, exist_ok=True)
            t1 = build_tier1(
                repo_root=repo_root,
                config=cfg,
                version=args.version,
                out_dir=stage_dir,
                ztd_bin=args.ztd_bin.resolve() if args.ztd_bin else None,
                work_dir=args.work_dir.resolve(),
            )
            bom = assemble_bom(
                repo_root=repo_root,
                config=cfg,
                version=args.version,
                revision=args.revision,
                stage_dir=stage_dir,
                tier1_artifacts=t1,
            )
            if args.sign:
                sign_release_manifests(stage_dir, args.version)
            verify_staged_set(
                stage_dir=stage_dir,
                version=args.version,
                revision=args.revision,
                require_signatures=args.sign,
            )
            out = {"version": bom["version"], "summary": bom["summary"], "signed": args.sign}
        elif args.command == "verify-staging":
            client = _build_client(args, anonymous=args.public_only)
            out = verify_staging(
                client=client,
                catalog_path=catalog_path,
                work_dir=args.work_dir.resolve(),
                public_only=args.public_only,
                scan_leaks=args.scan_leaks,
                reconcile=args.reconcile,
            )
        elif args.command == "verify-set":
            bom = verify_staged_set(
                stage_dir=args.stage_dir.resolve(),
                version=args.version,
                revision=args.revision,
                require_signatures=args.require_signatures,
                cosign_identity=args.cosign_identity,
            )
            out = {"verified": True, "version": bom["version"], "summary": bom["summary"]}
        elif args.command == "publish":
            cfg = load_catalog(catalog_path)
            client = _build_client(args)
            repo_client = (
                None
                if args.skip_dataset_card or args.rehearsal_namespace or not cfg.dataset_repo
                else _build_dataset_repo_client(args)
            )
            out = publish_release(
                client=client,
                config=cfg,
                stage_dir=args.stage_dir.resolve(),
                version=args.version,
                revision=args.revision,
                work_dir=args.work_dir.resolve(),
                rehearsal_namespace=args.rehearsal_namespace,
                require_signatures=not args.skip_signature_check,
                cosign_identity=args.cosign_identity,
                dataset_repo_client=repo_client,
                repo_root=repo_root,
            )
        elif args.command == "promote":
            cfg = load_catalog(catalog_path)
            client = _build_client(args)
            out = promote_version(
                client=client,
                config=cfg,
                version=args.version,
                stage_dir=args.stage_dir.resolve() if args.stage_dir else None,
                rehearsal_namespace=args.rehearsal_namespace,
                verify_objects=True,
            )
        elif args.command == "sync-dataset-card":
            cfg = load_catalog(catalog_path)
            bucket_client = _build_client(args, anonymous=args.dry_run)
            repo_client = None if args.dry_run else _build_dataset_repo_client(args)
            out = sync_dataset_card(
                bucket_client=bucket_client,
                dataset_repo_client=repo_client,
                config=cfg,
                repo_root=repo_root,
                version=args.version,
                stage_dir=args.stage_dir.resolve() if args.stage_dir else None,
                output_dir=args.output_dir.resolve() if args.output_dir else None,
                dry_run=args.dry_run,
            )
        elif args.command == "clean-rehearsal":
            cfg = load_catalog(catalog_path)
            client = _build_client(args)
            out = clean_rehearsal(
                client=client,
                bucket_id=cfg.public_bucket,
                rehearsal_namespace=args.rehearsal_namespace,
            )
        elif args.command == "verify-public":
            if args.sample_limit < 0:
                raise ValidationError("--sample-limit must be >= 0")
            cfg = load_catalog(catalog_path)
            client = _build_client(args, anonymous=True)
            repo_client = (
                None
                if args.skip_dataset_card or args.rehearsal_namespace or not cfg.dataset_repo
                else _build_dataset_repo_client(args, anonymous=True)
            )
            out = verify_public(
                client=client,
                bucket_id=cfg.public_bucket,
                version=args.version,
                revision=args.revision,
                rehearsal_namespace=args.rehearsal_namespace,
                work_dir=args.work_dir.resolve(),
                verify_signatures=not args.skip_signature_check,
                cosign_identity=args.cosign_identity,
                sample_limit=args.sample_limit,
                dataset_repo=cfg.dataset_repo,
                dataset_repo_client=repo_client,
            )
        else:
            raise ValidationError(f"unsupported command: {args.command}")
    except ValidationError as exc:
        _log(f"validation error: {exc}")
        return 2
    except DatasetReleaseError as exc:
        _log(f"error: {exc}")
        return 1

    print(json.dumps(out, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
