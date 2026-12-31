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
#     [--output bin/ztd-sovereign-<version>-<os>-<arch>-<profile>.tar.gz]

set -euo pipefail

die() {
	echo "build-sovereign-bundle: $*" >&2
	exit 1
}

need() {
	command -v "$1" >/dev/null 2>&1 || die "required tool not found: $1"
}

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

# shellcheck source=lib/scratch.sh
. "$ROOT/scripts/lib/scratch.sh"

PROFILE="local-16g"
MODE="hybrid"
MODELS_DIR=".ztd/models"
BINARY="./ztd"
OUTPUT=""

while [ $# -gt 0 ]; do
	case "$1" in
	--profile)
		PROFILE="${2:-}"
		shift 2
		;;
	--mode)
		MODE="${2:-}"
		shift 2
		;;
	--models-dir)
		MODELS_DIR="${2:-}"
		shift 2
		;;
	--binary)
		BINARY="${2:-}"
		shift 2
		;;
	--output)
		OUTPUT="${2:-}"
		shift 2
		;;
	-h | --help)
		sed -n '4,22p' "$0"
		exit 0
		;;
	*)
		die "unknown argument: $1"
		;;
	esac
done

need python3
need tar
need gzip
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

python3 - "$CATALOG_JSON" "$PROFILE" "$MODE" "$MODELS_DIR" "$BUNDLE_ROOT" "$VERSION" "$HOST_OS" "$HOST_ARCH" "$BIN_NAME" <<'PY'
import hashlib
import json
import os
import shutil
import sys
from pathlib import Path

catalog_path, profile_id, mode, models_dir, bundle_root, version, host_os, host_arch, bin_name = sys.argv[1:]

with open(catalog_path, "r", encoding="utf-8") as fh:
    manifest = json.load(fh)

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
PY

mkdir -p "$(dirname "$OUTPUT")"
tar -C "$BUNDLE_ROOT" -cf - . | gzip -n -1 >"$OUTPUT"

if command -v sha256sum >/dev/null 2>&1; then
	(cd "$(dirname "$OUTPUT")" && sha256sum "$(basename "$OUTPUT")" >"$(basename "$OUTPUT").sha256")
else
	(cd "$(dirname "$OUTPUT")" && shasum -a 256 "$(basename "$OUTPUT")" >"$(basename "$OUTPUT").sha256")
fi

echo "Sovereign bundle created: $OUTPUT"
echo "Checksum written: ${OUTPUT}.sha256"
