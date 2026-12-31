#!/usr/bin/env bash
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
#
# Maintainer release entrypoint (`make release`).
# Verifies branch, origin sync, version sync, release notes, offline catalog
# checks, green CI on HEAD, and dataset staging/rehearsal readiness BEFORE
# creating and pushing tag v<VERSION>.

set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

VERSION="$(sed 's/^v//' VERSION | tr -d '\n\r')"
if [[ ! "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
	echo "Error: VERSION must be X.Y.Z, got '$VERSION'." >&2
	exit 1
fi

TAG="v${VERSION}"
MAJOR_MINOR="$(echo "$VERSION" | cut -d. -f1-2)"
NOTES_FILE="docs/release_notes/v${MAJOR_MINOR}.x/v${VERSION}.md"

echo "=== release: $TAG ==="

if [ "$(git rev-parse --abbrev-ref HEAD)" != "main" ]; then
	echo "Error: make release runs on main only." >&2
	exit 1
fi

git fetch -q origin main --tags
HEAD_SHA="$(git rev-parse HEAD)"
if [ "$HEAD_SHA" != "$(git rev-parse origin/main)" ]; then
	echo "Error: HEAD is not origin/main. Push or pull so the release commit is on origin/main, then retry." >&2
	exit 1
fi

go run ./internal/tools/versionsync -write

if [ -n "$(git status --porcelain)" ]; then
	echo "Error: working tree is dirty after version sync." >&2
	echo "Version declarations were out of sync with VERSION. Commit synced files, push, merge PR, then retry." >&2
	exit 1
fi

if [ ! -f "$NOTES_FILE" ]; then
	echo "Error: release notes file $NOTES_FILE not found." >&2
	exit 1
fi

python3 -B scripts/release_datasets.py validate-catalog --check-sources >/dev/null
python3 -B scripts/release_models.py validate-manifest >/dev/null

if git rev-parse -q --verify "refs/tags/$TAG" >/dev/null; then
	echo "Error: tag $TAG already exists." >&2
	exit 1
fi

if [ "${SKIP_CI_CHECK:-0}" != "1" ]; then
	if ! command -v gh >/dev/null 2>&1; then
		echo "Error: gh CLI is required to verify CI status on HEAD (or set SKIP_CI_CHECK=1)." >&2
		exit 1
	fi
	ci_passed="$(gh run list --workflow build-and-test.yml --branch main --commit "$HEAD_SHA" \
		--status completed --json conclusion --jq '[.[] | select(.conclusion == "success")] | length')"
	if [ "${ci_passed:-0}" -lt 1 ]; then
		echo "Error: CI (build-and-test.yml) has not succeeded on HEAD (${HEAD_SHA:0:8})." >&2
		echo "Wait for CI on main to pass (or merge via PR) before tagging, or set SKIP_CI_CHECK=1 to override." >&2
		exit 1
	fi
	echo "CI (build-and-test.yml) passed on HEAD (${HEAD_SHA:0:8})."
fi

if [ "${SKIP_MODEL_MIRROR_CHECK:-0}" != "1" ]; then
	echo "Verifying all compiled-in local model mirrors over anonymous HTTPS..."
	python3 -B scripts/release_models.py verify-mirrors >/dev/null
	echo "All compiled-in local model mirrors verified."
fi

if [ "${SKIP_DATASET_REHEARSE:-0}" != "1" ]; then
	if command -v uv >/dev/null 2>&1; then
		if [ -n "${HF_DATASETS_PUBLISH_TOKEN:-}" ] || [ -n "${HF_TOKEN:-}" ]; then
			echo "Verifying all pinned dataset digests against HF staging and public buckets..."
			uv run --script scripts/release_datasets.py verify-staging \
				--scan-leaks \
				--work-dir "$ROOT/.ztd/tmp/datasets-verify-staging" >/dev/null
		else
			echo "Verifying dataset catalog compatibility with public HF bucket..."
			uv run --script scripts/release_datasets.py verify-staging \
				--public-only \
				--work-dir "$ROOT/.ztd/tmp/datasets-verify-public" >/dev/null
		fi
	fi

	if ! command -v gh >/dev/null 2>&1; then
		echo "Error: gh CLI is required to verify dataset release rehearsal on HEAD (or set SKIP_DATASET_REHEARSE=1)." >&2
		exit 1
	fi
	dataset_rehearsed="$(gh run list --workflow release-datasets.yml --branch main --commit "$HEAD_SHA" \
		--status completed --json conclusion --jq '[.[] | select(.conclusion == "success")] | length')"
	if [ "${dataset_rehearsed:-0}" -ge 1 ]; then
		echo "Dataset release rehearsal already passed on HEAD (${HEAD_SHA:0:8})."
	else
		echo "No passing dataset rehearsal found on HEAD (${HEAD_SHA:0:8}); running release-datasets-rehearse..."
		bash "$ROOT/scripts/release-datasets-rehearse.sh"
	fi
fi

echo "Tagging $TAG..."
git tag "$TAG" && git push origin "$TAG"

echo ""
echo "Tag $TAG pushed."
echo "The GitHub Actions workflows will create the release and upload assets."
echo "Monitor binaries: gh run list --workflow release-binary.yml --branch $TAG, then gh run watch <id> --exit-status"
echo "Monitor datasets: gh run list --workflow release-datasets.yml --branch $TAG, then gh run watch <id> --exit-status"
