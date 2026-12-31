#!/usr/bin/env bash
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
#
# Single-command, idempotent maintainer release entrypoint (`make release`).
# Verifies branch, origin sync, version sync, release notes, offline catalog
# checks, automatically stages any new local verified campaigns/proofs/datasets
# (committing and pushing eval/datasets-release.json and waiting for CI),
# verifies compiled-in model mirrors, verifies dataset staging/rehearsal
# readiness, and creates + pushes tag v<VERSION>.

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

STAGING_VERIFIED=0
WAIT_FOR_CI=0

if [ "${SKIP_DATASET_STAGE:-0}" != "1" ] && [ "${SKIP_DATASET_REHEARSE:-0}" != "1" ]; then
	EVAL_ROOT="${DATASET_EVAL_ROOT:-}"
	if [ -z "$EVAL_ROOT" ] && [ -d "$ROOT/../ztd-prod/.ztd/data/eval" ]; then
		EVAL_ROOT="$(cd "$ROOT/.." && pwd)/ztd-prod"
	fi
	if [ -n "$EVAL_ROOT" ]; then
		if [ ! -d "$EVAL_ROOT" ]; then
			echo "Error: DATASET_EVAL_ROOT directory not found: $EVAL_ROOT" >&2
			exit 1
		fi
		echo "Using prod dataset eval root: $EVAL_ROOT" >&2
	elif [ -d "$ROOT/.ztd/data/eval" ] && [ "${ALLOW_DEV_DATASET_ROOT:-0}" != "1" ]; then
		echo "Error: refusing to stage dev evaluation runs from repo root ($ROOT/.ztd/data/eval)." >&2
		echo "Set DATASET_EVAL_ROOT=/path/to/ztd-prod (auto-detected when ../ztd-prod/.ztd/data/eval exists), or set SKIP_DATASET_STAGE=1 (or ALLOW_DEV_DATASET_ROOT=1 to explicitly stage from repo root)." >&2
		exit 1
	fi

	if [ ! -x "$ROOT/ztd" ] && [ -f "$ROOT/go.mod" ]; then
		echo "Building ztd binary to inspect local verified campaigns..."
		make build-go >/dev/null
	fi
	FRESH_ARGS=(check-freshness --fail-on-stale)
	if [ -n "$EVAL_ROOT" ]; then
		FRESH_ARGS+=(--eval-project-root "$EVAL_ROOT")
	fi
	if [ -x "$ROOT/ztd" ]; then
		FRESH_ARGS+=(--ztd-bin "$ROOT/ztd")
	fi
	if python3 -B scripts/release_datasets.py "${FRESH_ARGS[@]}" >/dev/null 2>&1; then
		echo "Prod datasets, proofs, and verified runs are already staged."
	else
		if [ -z "${HF_DATASETS_PUBLISH_TOKEN:-}" ] && [ -z "${HF_TOKEN:-}" ]; then
			echo "Error: unstaged local verified runs, proofs, or curated datasets detected, but neither HF_DATASETS_PUBLISH_TOKEN nor HF_TOKEN is set." >&2
			echo "Export HF_DATASETS_PUBLISH_TOKEN (or HF_TOKEN) so make release can stage them automatically, or set SKIP_DATASET_STAGE=1 to release without staging local updates." >&2
			exit 1
		fi
		if ! command -v uv >/dev/null 2>&1; then
			echo "Error: uv is required to stage new local datasets automatically (or set SKIP_DATASET_STAGE=1)." >&2
			exit 1
		fi
		if [ ! -x "$ROOT/ztd" ]; then
			echo "Error: $ROOT/ztd binary is required to stage local datasets." >&2
			exit 1
		fi
		echo "Unstaged prod campaigns/proofs/datasets detected; staging incrementally to HF staging bucket..."
		STAGE_ARGS=(
			stage-local
			--version "$VERSION"
			--ztd-bin "$ROOT/ztd"
			--work-dir "$ROOT/.ztd/tmp/datasets-stage-local"
		)
		if [ -n "$EVAL_ROOT" ]; then
			STAGE_ARGS+=(--eval-project-root "$EVAL_ROOT")
		fi
		uv run --script scripts/release_datasets.py "${STAGE_ARGS[@]}" >&2
		python3 -B scripts/release_datasets.py validate-catalog --check-sources >/dev/null
		echo "Verifying all pinned dataset digests against HF staging and public buckets..."
		uv run --script scripts/release_datasets.py verify-staging \
			--scan-leaks \
			--work-dir "$ROOT/.ztd/tmp/datasets-verify-staging" >/dev/null
		STAGING_VERIFIED=1
		if [ -n "$(git status --porcelain -- eval/datasets-release.json)" ]; then
			echo "Committing and pushing updated eval/datasets-release.json to origin/main..."
			git add eval/datasets-release.json
			git commit --only eval/datasets-release.json -m "chore(datasets): stage verified corpus for ${TAG}"
			if [ -n "$(git status --porcelain)" ]; then
				echo "Error: working tree is still dirty after committing eval/datasets-release.json." >&2
				exit 1
			fi
			git push origin main
			HEAD_SHA="$(git rev-parse HEAD)"
			WAIT_FOR_CI=1
		fi
	fi
fi

if [ "${SKIP_CI_CHECK:-0}" != "1" ]; then
	if ! command -v gh >/dev/null 2>&1; then
		echo "Error: gh CLI is required to verify CI status on HEAD (or set SKIP_CI_CHECK=1)." >&2
		exit 1
	fi
	ci_passed="$(gh run list --workflow build-and-test.yml --branch main --commit "$HEAD_SHA" \
		--status completed --json conclusion --jq '[.[] | select(.conclusion == "success")] | length')"
	if [ "${ci_passed:-0}" -lt 1 ] && [ "$WAIT_FOR_CI" = "1" ]; then
		echo "Waiting for CI (build-and-test.yml) on staged dataset commit (${HEAD_SHA:0:8})..."
		ci_run_id=""
		poll_attempts="${RELEASE_CI_POLL_ATTEMPTS:-30}"
		poll_interval="${RELEASE_CI_POLL_INTERVAL:-2}"
		for ((i = 1; i <= poll_attempts; i++)); do
			ci_run_id="$(gh run list --workflow build-and-test.yml --branch main --commit "$HEAD_SHA" \
				--limit 1 --json databaseId --jq '.[0].databaseId // ""')"
			if [ -n "$ci_run_id" ]; then
				break
			fi
			sleep "$poll_interval"
		done
		if [ -z "$ci_run_id" ]; then
			echo "Error: timed out waiting for CI (build-and-test.yml) to start on HEAD (${HEAD_SHA:0:8})." >&2
			exit 1
		fi
		echo "Watching CI run: $ci_run_id"
		gh run watch "$ci_run_id" --exit-status
		ci_passed="$(gh run list --workflow build-and-test.yml --branch main --commit "$HEAD_SHA" \
			--status completed --json conclusion --jq '[.[] | select(.conclusion == "success")] | length')"
	fi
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
	if [ "$STAGING_VERIFIED" != "1" ] && command -v uv >/dev/null 2>&1; then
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
