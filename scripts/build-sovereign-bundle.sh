#!/usr/bin/env bash
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
#
# Deterministic air-gapped sovereign bundle packager for ztd.
#
# Reads the authoritative SHA-256-pinned model manifest from `./ztd models
# catalog --json`, verifies every required GGUF on disk against its compiled-in
# byte size and SHA-256 digest, and packs `./ztd` + `models/<filename>` +
# `bundle-manifest.json` + `SHA256SUMS` into a reproducible `.tar.gz` archive
# (plus a sidecar `.sha256` checksum).
#
# Usage:
#   scripts/build-sovereign-bundle.sh \
#     [--profile local-16g|local-8g|local-pro|local-edge] \
#     [--mode hybrid|sovereign] \
#     [--models-dir .ztd/models] \
#     [--binary ./ztd] \
#     [--output bin/ztd-sovereign-<version>-<os>-<arch>-<profile>-<mode>.tar.gz]

set -euo pipefail

die() {
	echo "build-sovereign-bundle: $*" >&2
	exit 1
}

need() {
	command -v "$1" >/dev/null 2>&1 || die "required tool not found: $1"
}

CALLER_PWD="$PWD"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"

resolve_caller_path() {
	case "$1" in
	/* | [A-Za-z]:/* | [A-Za-z]:\\*)
		printf '%s\n' "$1"
		;;
	*)
		printf '%s/%s\n' "$CALLER_PWD" "$1"
		;;
	esac
}

cd "$ROOT"

# shellcheck source=lib/scratch.sh
. "$ROOT/scripts/lib/scratch.sh"

PROFILE="local-16g"
MODE="hybrid"
MODELS_DIR="$ROOT/.ztd/models"
BINARY="$ROOT/ztd"
OUTPUT=""

while [ $# -gt 0 ]; do
	case "$1" in
	--profile)
		[ $# -ge 2 ] && [ -n "$2" ] || die "$1 requires a non-empty value"
		PROFILE="$2"
		shift 2
		;;
	--mode)
		[ $# -ge 2 ] && [ -n "$2" ] || die "$1 requires a non-empty value"
		MODE="$2"
		shift 2
		;;
	--models-dir)
		[ $# -ge 2 ] && [ -n "$2" ] || die "$1 requires a non-empty value"
		MODELS_DIR="$(resolve_caller_path "$2")"
		shift 2
		;;
	--binary)
		[ $# -ge 2 ] && [ -n "$2" ] || die "$1 requires a non-empty value"
		BINARY="$(resolve_caller_path "$2")"
		shift 2
		;;
	--output)
		[ $# -ge 2 ] && [ -n "$2" ] || die "$1 requires a non-empty value"
		OUTPUT="$(resolve_caller_path "$2")"
		shift 2
		;;
	-h | --help)
		sed -n '4,19p' "$0"
		exit 0
		;;
	*)
		die "unknown argument: $1"
		;;
	esac
done

need python3
need go
if ! command -v sha256sum >/dev/null 2>&1 && ! command -v shasum >/dev/null 2>&1; then
	die "required tool not found: sha256sum or shasum"
fi
[ -x "$BINARY" ] || die "ztd binary not found or not executable: $BINARY (run 'make build' first)"
[ -d "$MODELS_DIR" ] || die "models directory not found: $MODELS_DIR"

VERSION="$(tr -d '[:space:]' <"$ROOT/VERSION")"
HOST_OS="$(go env GOOS)"
HOST_ARCH="$(go env GOARCH)"
if [ -z "$OUTPUT" ]; then
	OUTPUT="$ROOT/bin/ztd-sovereign-${VERSION}-${HOST_OS}-${HOST_ARCH}-${PROFILE}-${MODE}.tar.gz"
fi

STAGE_DIR="$(ztd_scratch_dir "$ROOT" "sovereign-bundle")"
cleanup() {
	rm -rf "$STAGE_DIR"
}
trap cleanup EXIT

CATALOG_JSON="$STAGE_DIR/catalog.json"
"$BINARY" --json models catalog >"$CATALOG_JSON" || die "failed to read compiled-in model catalog from $BINARY"

BUNDLE_ROOT="$STAGE_DIR/bundle"
mkdir -p "$BUNDLE_ROOT/models"

BIN_NAME="ztd"
if [ "$HOST_OS" = "windows" ]; then
	BIN_NAME="ztd.exe"
fi
cp "$BINARY" "$BUNDLE_ROOT/$BIN_NAME"
chmod 755 "$BUNDLE_ROOT/$BIN_NAME"

python3 - "$CATALOG_JSON" "$PROFILE" "$MODE" "$MODELS_DIR" "$BUNDLE_ROOT" "$VERSION" "$HOST_OS" "$HOST_ARCH" "$BIN_NAME" "$OUTPUT" <<'PY'
import gzip
import hashlib
import json
import os
import shutil
import sys
import tarfile
import tempfile
from pathlib import Path

catalog_path, profile_id, mode, models_dir, bundle_root, version, host_os, host_arch, bin_name, output_path = sys.argv[1:]

with open(catalog_path, "r", encoding="utf-8") as fh:
    manifest = json.load(fh)

manifest_release = manifest.get("release")
if manifest_release != version:
    raise SystemExit(
        f"binary model catalog release {manifest_release!r} does not match VERSION {version!r}"
    )

profiles = {p["id"]: p for p in manifest["profiles"]}
if profile_id not in profiles:
    raise SystemExit(f"unknown profile {profile_id!r}; expected one of {sorted(profiles)}")
profile = profiles[profile_id]
if mode not in profile["supported_modes"]:
    raise SystemExit(f"profile {profile_id!r} does not support mode {mode!r} (supported: {profile['supported_modes']})")

artifacts_by_id = {a["id"]: a for a in manifest["artifacts"]}
selected = []
seen = set()
for binding in profile["roles"]:
    if mode not in binding["modes"]:
        continue
    aid = binding["artifact_id"]
    if aid in seen:
        continue
    seen.add(aid)
    selected.append(artifacts_by_id[aid])

if not selected:
    raise SystemExit(f"profile {profile_id!r} mode {mode!r} resolved no artifacts")

def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(4 * 1024 * 1024), b""):
            h.update(chunk)
    return h.hexdigest()

models_root = Path(models_dir)
bundle_path = Path(bundle_root)
checksum_lines = []

bin_path = bundle_path / bin_name
bin_sha = sha256_file(bin_path)
checksum_lines.append(f"{bin_sha}  {bin_name}")

bundle_artifacts = []
for art in selected:
    fname = art["filename"]
    candidates = [
        models_root / art["id"] / fname,
        models_root / fname,
    ]
    src = next((c for c in candidates if c.is_file()), None)
    if src is None:
        raise SystemExit(f"missing model file {fname!r} under {models_root} (checked {[str(c) for c in candidates]})")
    size = src.stat().st_size
    if size != art["size_bytes"]:
        raise SystemExit(f"size mismatch for {src}: got {size}, want {art['size_bytes']}")
    digest = sha256_file(src)
    if digest != art["sha256"]:
        raise SystemExit(f"SHA-256 mismatch for {src}: got {digest}, want {art['sha256']}")
    dst = bundle_path / "models" / fname
    shutil.copy2(src, dst)
    checksum_lines.append(f"{digest}  models/{fname}")
    bundle_artifacts.append({
        "id": art["id"],
        "role": art["role"],
        "filename": fname,
        "path": f"models/{fname}",
        "size_bytes": size,
        "sha256": digest,
        "license": art["license"],
    })
    print(f"[VERIFIED] {art['id']} ({size} bytes, sha256={digest[:12]}...)")

bundle_manifest = {
    "schema_version": "1.0.0",
    "version": version,
    "os": host_os,
    "arch": host_arch,
    "profile": profile_id,
    "mode": mode,
    "binary": {
        "name": bin_name,
        "size_bytes": bin_path.stat().st_size,
        "sha256": bin_sha,
    },
    "artifacts": bundle_artifacts,
}
manifest_file = bundle_path / "bundle-manifest.json"
manifest_file.write_text(json.dumps(bundle_manifest, indent=2) + "\n", encoding="utf-8")
checksum_lines.append(f"{sha256_file(manifest_file)}  bundle-manifest.json")

(bundle_path / "SHA256SUMS").write_text("\n".join(checksum_lines) + "\n", encoding="utf-8")

out_path = Path(output_path)
out_path.parent.mkdir(parents=True, exist_ok=True)
fd, tmp_name = tempfile.mkstemp(dir=str(out_path.parent), prefix=f".{out_path.name}.", suffix=".tmp")
tmp_path = Path(tmp_name)
try:
    with os.fdopen(fd, "wb") as raw_fh:
        with gzip.GzipFile(filename="", mode="wb", compresslevel=1, fileobj=raw_fh, mtime=0) as gz_fh:
            with tarfile.open(fileobj=gz_fh, mode="w", format=tarfile.PAX_FORMAT) as tf:
                entries = sorted(
                    bundle_path.rglob("*"),
                    key=lambda p: p.relative_to(bundle_path).as_posix(),
                )
                for entry in entries:
                    rel_posix = entry.relative_to(bundle_path).as_posix()
                    ti = tf.gettarinfo(str(entry), arcname=rel_posix)
                    ti.mtime = 0
                    ti.uid = 0
                    ti.gid = 0
                    ti.uname = ""
                    ti.gname = ""
                    ti.pax_headers = {}
                    if entry.is_dir():
                        ti.mode = 0o755
                        tf.addfile(ti)
                    elif entry.is_file():
                        ti.mode = 0o755 if rel_posix == bin_name else 0o644
                        with entry.open("rb") as src_fh:
                            tf.addfile(ti, src_fh)
    os.chmod(tmp_path, 0o644)
    os.replace(tmp_path, out_path)
except BaseException:
    tmp_path.unlink(missing_ok=True)
    raise
PY

if command -v sha256sum >/dev/null 2>&1; then
	(cd "$(dirname "$OUTPUT")" && sha256sum "$(basename "$OUTPUT")" >"$(basename "$OUTPUT").sha256")
else
	(cd "$(dirname "$OUTPUT")" && shasum -a 256 "$(basename "$OUTPUT")" >"$(basename "$OUTPUT").sha256")
fi

echo "Sovereign bundle created: $OUTPUT"
echo "Checksum written: ${OUTPUT}.sha256"
