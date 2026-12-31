#!/usr/bin/env bash
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
#
# Single-command dataset release workflow (`make datasets-release`):
#   1. Preflight HF credentials (public bucket, staging bucket, companion dataset repo).
#   2. Incrementally stage new/updated local verified runs, proofs, curated post-training
#      datasets, and Parquet rollups to hf://buckets/badoot/ztd-datasets-staging and
#      update eval/datasets-release.json (set SKIP_STAGE=1 to skip staging).
#   3. Validate eval/datasets-release.json and Tier 1 in-repo sources fail-closed.
#   4. Verify every pinned SHA-256 in eval/datasets-release.json against both
#      badoot/ztd-datasets-staging and immutable badoot/ztd-datasets (set
#      RECONCILE_STAGING=1 to reconcile drifted non-content-addressed digests).
#   5. Sync the Apache 2.0 Hugging Face Dataset Card + signed release manifests to
#      https://huggingface.co/datasets/badoot/ztd-datasets for the live promoted release
#      (set DATASET_VERSION=X.Y.Z to override `latest`).
#   6. Optionally rehearse the GitHub Actions publication pipeline when REHEARSE=1.
#
# Note: Public bucket promotion of a NEW vX.Y.Z release always happens through
# GitHub Actions (`make release` pushing tag vX.Y.Z) so releases carry keyless
# Sigstore Cosign OIDC signatures bound to the tagged workflow ref.

set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

if [ -z "${HF_DATASETS_PUBLISH_TOKEN:-}" ] && [ -z "${HF_TOKEN:-}" ]; then
	echo "Error: set HF_DATASETS_PUBLISH_TOKEN or HF_TOKEN before running make datasets-release." >&2
	echo "Required fine-grained scopes:" >&2
	echo "  - Write: badoot/ztd-datasets (Storage Bucket)" >&2
	echo "  - Write: badoot/ztd-datasets (Dataset Repo)" >&2
	echo "  - Read/Write: badoot/ztd-datasets-staging (Storage Bucket; Write for stage-local)" >&2
	exit 2
fi

VERSION="$(sed 's/^v//' VERSION | tr -d '\n\r')"
CARD_VERSION="${DATASET_VERSION:-latest}"

echo "=== 1/5 Preflight Hugging Face bucket & dataset repo credentials ===" >&2
uv run --script scripts/release_datasets.py check --check-staging --check-dataset-repo >&2

if [ "${SKIP_STAGE:-0}" != "1" ]; then
	echo "=== 2/5 Stage prod verified runs, proofs, post-training datasets, and Parquet tables ===" >&2
	if [ ! -x "$ROOT/ztd" ]; then
		echo "Error: $ROOT/ztd binary not found; run via 'make datasets-release' (which builds ztd)." >&2
		exit 1
	fi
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
		echo "Set DATASET_EVAL_ROOT=/path/to/ztd-prod (auto-detected when ../ztd-prod/.ztd/data/eval exists), or ALLOW_DEV_DATASET_ROOT=1 to explicitly stage from repo root." >&2
		exit 1
	fi
	STAGE_ARGS=(
		stage-local
		--version "$VERSION"
		--ztd-bin "$ROOT/ztd"
		--work-dir "$ROOT/.ztd/tmp/datasets-stage-local"
	)
	if [ -n "$EVAL_ROOT" ]; then
		STAGE_ARGS+=(--eval-project-root "$EVAL_ROOT")
	fi
	if [ "${REPLACE_EXISTING:-0}" = "1" ]; then
		STAGE_ARGS+=(--replace-existing)
	fi
	uv run --script scripts/release_datasets.py "${STAGE_ARGS[@]}" >&2
else
	echo "=== 2/5 Skipping local staging (SKIP_STAGE=1) ===" >&2
fi

echo "=== 3/5 Validate dataset release catalog and Tier 1 sources ===" >&2
CATALOG_JSON="$(python3 -B scripts/release_datasets.py validate-catalog --check-sources)"
echo "$CATALOG_JSON" >&2

echo "=== 4/5 Verify pinned digests against HF staging and immutable public buckets ===" >&2
VERIFY_ARGS=(
	verify-staging
	--scan-leaks
	--work-dir "$ROOT/.ztd/tmp/datasets-verify-staging"
)
if [ "${RECONCILE_STAGING:-0}" = "1" ]; then
	VERIFY_ARGS+=(--reconcile)
fi
VERIFY_JSON="$(uv run --script scripts/release_datasets.py "${VERIFY_ARGS[@]}")"
echo "$VERIFY_JSON" >&2

echo "=== 5/5 Sync Apache 2.0 Hugging Face Dataset Card (${CARD_VERSION}) ===" >&2
CARD_JSON="$(uv run --script scripts/release_datasets.py sync-dataset-card --version "$CARD_VERSION")"
echo "$CARD_JSON" >&2

if [ "${REHEARSE:-0}" = "1" ]; then
	echo "=== Rehearsing GitHub Actions dataset release workflow ===" >&2
	bash scripts/release-datasets-rehearse.sh
fi

BRANCH="$(git rev-parse --abbrev-ref HEAD)"
CATALOG_DIRTY=false
if [ -n "$(git status --porcelain -- eval/datasets-release.json)" ]; then
	CATALOG_DIRTY=true
fi

echo ""
echo "Dataset release prep & card sync complete:"
echo "  - Public Bucket:  https://huggingface.co/buckets/badoot/ztd-datasets"
echo "  - Dataset Card:   https://huggingface.co/datasets/badoot/ztd-datasets"
if [ "$CATALOG_DIRTY" = true ] || [ "$BRANCH" != "main" ]; then
	echo ""
	echo "Next step to publish the newly staged corpus as a Cosign-signed release:"
	echo "  1. Commit eval/datasets-release.json (and release changes) and merge PR to main."
	echo "  2. On main, run: make release"
	echo "     (Pushing tag vX.Y.Z triggers release-datasets.yml to publish + sign + update the Dataset Card.)"
else
	echo ""
	echo "Next step (on clean main):"
	echo "  - Run 'make release-datasets-rehearse' (optional) and 'make release' to tag and publish."
fi
