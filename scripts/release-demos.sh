#!/usr/bin/env bash
# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
#
# Record and publish release-cycle guided demo videos to Cloudflare R2
# under v<version>/demos/ (served by website/worker.js at /demos/media/
# and /v/<version>/demos/).
#
#   record <stage-dir> [ONLY="id ..."]
#   upload <stage-dir> <version>
#
# Remote R2 upload uses CLOUDFLARE_API_TOKEN and CLOUDFLARE_ACCOUNT_ID.
# ZTD_R2_PERSIST_TO=<dir> targets wrangler local storage for offline tests.

set -euo pipefail

BUCKET="ztd-releases"
MANIFEST="demos-manifest.json"

die() {
	echo "release-demos: $*" >&2
	exit 1
}

ROOT="$(cd "$(dirname "$0")/.." && pwd)"

content_type_for() {
	case "$1" in
		*.mp4) echo "video/mp4" ;;
		*.png) echo "image/png" ;;
		*.json) echo "application/json; charset=utf-8" ;;
		*) echo "application/octet-stream" ;;
	esac
}

cmd_record() {
	local stage_dir=$1
	shift || true
	local only="${*:-${ONLY:-}}"
	local args=(
		python3 "$ROOT/scripts/demo-pipeline.py"
		--gateway "${GATEWAY:-isolated}"
		--stage-dir "$stage_dir"
	)
	if [ -n "$only" ]; then
		args+=(--only "$only")
	fi
	if [ "${SKIP_UI:-0}" = "1" ]; then
		args+=(--skip-ui)
	fi
	"${args[@]}"
}

cmd_upload() {
	local stage_dir=$1
	local version=$2
	[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || die "invalid release version: $version"
	[ -d "$stage_dir" ] || die "stage directory not found: $stage_dir"
	stage_dir="$(cd "$stage_dir" && pwd)"
	[ -f "$stage_dir/$MANIFEST" ] || die "stage directory missing $MANIFEST: $stage_dir"
	[ -x "$ROOT/website/node_modules/.bin/wrangler" ] || die "wrangler not installed; run npm ci in website/"

	local storage=()
	if [ -n "${ZTD_R2_PERSIST_TO:-}" ]; then
		mkdir -p "$ZTD_R2_PERSIST_TO"
		local persist_abs
		persist_abs="$(cd "$ZTD_R2_PERSIST_TO" && pwd)"
		storage=(--local --persist-to "$persist_abs")
	else
		[ -n "${CLOUDFLARE_API_TOKEN:-}" ] || die "CLOUDFLARE_API_TOKEN is not set"
		[ -n "${CLOUDFLARE_ACCOUNT_ID:-}" ] || die "CLOUDFLARE_ACCOUNT_ID is not set"
		storage=(--remote)
	fi

	# Validate demos-manifest.json completeness, safe filenames, and SHA-256
	# digests before uploading anything. Upload strictly the manifest-listed
	# media assets followed by demos-manifest.json last.
	local manifest_files=()
	local rel
	while IFS= read -r rel; do
		[ -n "$rel" ] && manifest_files+=("$stage_dir/$rel")
	done < <(
		python3 - "$stage_dir" "$MANIFEST" <<'PY'
import hashlib, json, os, re, sys
from pathlib import Path

stage = Path(sys.argv[1]).resolve()
manifest_path = stage / sys.argv[2]
data = json.loads(manifest_path.read_text(encoding="utf-8"))
if not isinstance(data, dict):
    sys.exit("manifest root must be a JSON object")
episodes = data.get("episodes")
if not isinstance(episodes, list) or len(episodes) < 1:
    sys.exit("manifest must list at least one episode")
media_re = re.compile(r"^[a-z0-9][a-z0-9-]{0,63}\.(mp4|png)$")
seen = set()
ordered = []
for ep in episodes:
    if not isinstance(ep, dict):
        sys.exit("manifest episode entry must be an object")
    for field, digest_field in (("video", "video_sha256"), ("poster", "poster_sha256")):
        name = ep.get(field)
        if not isinstance(name, str) or not media_re.match(name):
            sys.exit(f"invalid manifest media filename for {field}: {name!r}")
        target = (stage / name).resolve()
        if not target.is_relative_to(stage) or not target.is_file():
            sys.exit(f"manifest media file missing: {name}")
        expected_sha = ep.get(digest_field)
        if isinstance(expected_sha, str) and expected_sha:
            actual_sha = hashlib.sha256(target.read_bytes()).hexdigest()
            if actual_sha != expected_sha:
                sys.exit(f"sha256 mismatch for {name}: expected {expected_sha}, got {actual_sha}")
        if name not in seen:
            seen.add(name)
            ordered.append(name)
for name in ordered:
    print(name)
PY
	)
	[ "${#manifest_files[@]}" -gt 0 ] || die "manifest listed no media files"
	manifest_files+=("$stage_dir/$MANIFEST")

	local count=0
	local f
	for f in "${manifest_files[@]}"; do
		local base key ctype
		base="$(basename "$f")"
		key="v${version}/demos/${base}"
		ctype="$(content_type_for "$base")"
		(cd "$ROOT/website" && node_modules/.bin/wrangler r2 object put "$BUCKET/$key" --file "$f" --content-type "$ctype" "${storage[@]}" >/dev/null)
		count=$((count + 1))
	done
	echo "uploaded $count demo asset(s) to $BUCKET/v${version}/demos/"
}

usage() {
	cat >&2 <<'EOF'
usage: release-demos.sh <subcommand> [args]
  record <stage-dir> [only-ids]
  upload <stage-dir> <version>
EOF
	exit 2
}

main() {
	local sub=${1:-}
	[ -n "$sub" ] || usage
	shift
	case "$sub" in
		record)
			[ $# -ge 1 ] || usage
			cmd_record "$@"
			;;
		upload)
			[ $# -eq 2 ] || usage
			cmd_upload "$1" "$2"
			;;
		*) usage ;;
	esac
}

main "$@"
