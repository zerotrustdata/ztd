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
# shellcheck source=lib/scratch.sh
. "$ROOT/scripts/lib/scratch.sh"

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
	local only="${1:-${ONLY:-}}"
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
	[ -f "$stage_dir/$MANIFEST" ] || die "stage directory missing $MANIFEST: $stage_dir"
	[ -x "$ROOT/website/node_modules/.bin/wrangler" ] || die "wrangler not installed; run npm ci in website/"

	local storage=()
	if [ -n "${ZTD_R2_PERSIST_TO:-}" ]; then
		storage=(--local --persist-to "$ZTD_R2_PERSIST_TO")
	else
		[ -n "${CLOUDFLARE_API_TOKEN:-}" ] || die "CLOUDFLARE_API_TOKEN is not set"
		[ -n "${CLOUDFLARE_ACCOUNT_ID:-}" ] || die "CLOUDFLARE_ACCOUNT_ID is not set"
		storage=(--remote)
	fi

	local files=()
	local f
	for f in "$stage_dir"/*.mp4 "$stage_dir"/*.png; do
		[ -f "$f" ] && files+=("$f")
	done
	files+=("$stage_dir/$MANIFEST")

	local count=0
	for f in "${files[@]}"; do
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
