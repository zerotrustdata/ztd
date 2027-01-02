#!/usr/bin/env bash
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
#
# Exercise the release gates offline in disposable repositories. Git commits
# and tags, synthetic binaries, and placeholder signature files stay under .ztd/tmp.
# Placeholder signatures test staging only; this script makes no claim about
# cosign/Fulcio authenticity.
set -euo pipefail

SOURCE_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=lib/scratch.sh
. "$SOURCE_ROOT/scripts/lib/scratch.sh"
SCRATCH="$(ztd_scratch_dir "$SOURCE_ROOT" ztd-release-scripts)"
export GIT_CEILING_DIRECTORIES="$SOURCE_ROOT/.ztd/tmp"
trap 'rm -rf "$SCRATCH"' EXIT

fail() {
	echo "FAIL: $*" >&2
	exit 1
}

command -v jq >/dev/null 2>&1 || fail "jq is required to run release script tests (install via 'choco install jq' on Windows or 'apt install jq' on Debian/Ubuntu)"

fixture_commit() {
	git -c core.hooksPath=/dev/null -c commit.gpgsign=false commit -qm "$1"
}

expect_rejection() {
	local reason=$1
	shift
	if "$@" >"$SCRATCH/result" 2>&1; then
		fail "expected rejection: $reason"
	fi
	if ! grep -qF -- "$reason" "$SCRATCH/result"; then
		cat "$SCRATCH/result" >&2
		fail "expected diagnostic: $reason"
	fi
}

# Keep the real production catalog and its vendored dependencies available to
# the copied artifact script, while all release state lives in this fixture.
REPO="$SCRATCH/repo"
mkdir -p "$REPO/scripts" "$REPO/docs/release_notes/v1.0.x" \
	"$REPO/internal/tools" "$REPO/internal/services/inference"
cp "$SOURCE_ROOT/scripts/release-preflight.sh" "$REPO/scripts/"
cp "$SOURCE_ROOT/scripts/release-artifacts.sh" "$REPO/scripts/"
cp "$SOURCE_ROOT/scripts/release_models.py" "$REPO/scripts/"
cp "$SOURCE_ROOT/Makefile" "$REPO/"
cp "$SOURCE_ROOT/scripts/release-rehearse.sh" "$REPO/scripts/"
cp "$SOURCE_ROOT/scripts/release-r2.sh" "$REPO/scripts/"
cp -R "$SOURCE_ROOT/scripts/lib" "$REPO/scripts/"
cp "$SOURCE_ROOT/go.mod" "$SOURCE_ROOT/go.sum" "$REPO/"
ln -s "$SOURCE_ROOT/vendor" "$REPO/vendor"
ln -s "$SOURCE_ROOT/internal/constants" "$REPO/internal/constants"
ln -s "$SOURCE_ROOT/internal/timesvc" "$REPO/internal/timesvc"
ln -s "$SOURCE_ROOT/internal/services/ztdbinaries" "$REPO/internal/services/ztdbinaries"
cp -R "$SOURCE_ROOT/internal/tools/ztdbinaries" "$REPO/internal/tools/"
printf 'v1.0.0\n' > "$REPO/VERSION"
printf 'Synthetic release notes for script tests.\n' > "$REPO/docs/release_notes/v1.0.x/v1.0.0.md"
cat > "$REPO/internal/services/inference/model_manifest.json" <<'EOF'
{
  "schema_version": "1.0.0",
  "release": "v1.0.0",
  "artifacts": [
    {
      "id": "fixture-arbiter-Q4_K_M",
      "role": "arbiter",
      "display_name": "Fixture Arbiter",
      "filename": "fixture-arbiter-Q4_K_M.gguf",
      "size_bytes": 1024,
      "sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      "license": "Apache-2.0",
      "est_vram_mib": 256,
      "gguf": {
        "architecture": "gemma4",
        "quantization": "Q4_K_M",
        "decision_type": "pplx-decider"
      },
      "mirrors": [
        {
          "name": "huggingface",
          "url": "https://huggingface.co/badoot/fixture-arbiter/resolve/main/fixture-arbiter-Q4_K_M.gguf"
        }
      ]
    }
  ],
  "profiles": [
    {
      "id": "local-edge",
      "display_name": "Fixture Edge",
      "description": "Fixture profile",
      "min_vram_mib": 0,
      "min_host_ram_mib": 1024,
      "ctx_size": 8192,
      "decision_ctx_size": 8192,
      "kv_cache_type": "q8_0",
      "flash_attn": "auto",
      "gpu_layers": "0",
      "models_max": 1,
      "dedicated_tribunal": false,
      "supported_modes": ["hybrid"],
      "roles": [
        { "role": "arbiter", "artifact_id": "fixture-arbiter-Q4_K_M", "modes": ["hybrid"] }
      ]
    }
  ]
}
EOF
cd "$REPO"
git init -q --initial-branch=main
git config user.name 'Release Fixture'
git config user.email 'release-fixture@example.invalid'
git config commit.gpgsign false
git config tag.gpgsign false
git add VERSION Makefile docs scripts go.mod go.sum internal vendor
fixture_commit baseline
git -c tag.gpgsign=false tag v1.0.0
HEAD_SHA="$(git rev-parse HEAD)"

scripts/release-preflight.sh --event workflow_dispatch --ref refs/tags/v1.0.0 --sha "$HEAD_SHA" --publish true > "$SCRATCH/preflight-tag"
grep -qx 'tag=v1.0.0' "$SCRATCH/preflight-tag" || fail 'tag preflight did not report release tag'
grep -qx 'publish=true' "$SCRATCH/preflight-tag" || fail 'tag preflight did not enable requested publication'
expect_rejection "does not match VERSION" scripts/release-preflight.sh --event workflow_dispatch --ref refs/tags/v2.0.0 --sha "$HEAD_SHA" --publish false
expect_rejection "does not match checked-out revision" scripts/release-preflight.sh --event workflow_dispatch --ref refs/tags/v1.0.0 --sha "$(printf '0%.0s' {1..40})" --publish false
expect_rejection "unsupported dispatch ref" scripts/release-preflight.sh --event workflow_dispatch --ref refs/pull/123/merge --sha "$HEAD_SHA" --publish false

# Tampered or missing model_manifest.json must fail preflight closed.
cp "$REPO/internal/services/inference/model_manifest.json" "$SCRATCH/model_manifest.good"
jq '.artifacts[0].sha256 = "not-a-sha"' "$SCRATCH/model_manifest.good" > "$REPO/internal/services/inference/model_manifest.json"
expect_rejection "compiled-in model manifest validation failed" scripts/release-preflight.sh --event workflow_dispatch --ref refs/tags/v1.0.0 --sha "$HEAD_SHA" --publish false
rm "$REPO/internal/services/inference/model_manifest.json"
expect_rejection "compiled-in model manifest not found" scripts/release-preflight.sh --event workflow_dispatch --ref refs/tags/v1.0.0 --sha "$HEAD_SHA" --publish false
cp "$SCRATCH/model_manifest.good" "$REPO/internal/services/inference/model_manifest.json"

git switch -q -c rehearsal
scripts/release-preflight.sh --event workflow_dispatch --ref refs/heads/rehearsal --sha "$HEAD_SHA" --publish false > "$SCRATCH/preflight-branch"
grep -qx 'tag=' "$SCRATCH/preflight-branch" || fail 'branch rehearsal reported a tag'
grep -qx 'publish=false' "$SCRATCH/preflight-branch" || fail 'branch rehearsal did not remain nonpublishing'
expect_rejection "publish=true requires a release tag" scripts/release-preflight.sh --event workflow_dispatch --ref refs/heads/rehearsal --sha "$HEAD_SHA" --publish true
printf 'dirty\n' > "$REPO/dirty-marker"
expect_rejection 'worktree is dirty' scripts/release-preflight.sh --event workflow_dispatch --ref refs/tags/v1.0.0 --sha "$HEAD_SHA" --publish true
rm "$REPO/dirty-marker"

printf 'v1.0.1\n' > VERSION
expect_rejection "does not match VERSION" scripts/release-preflight.sh --event workflow_dispatch --ref refs/tags/v1.0.0 --sha "$HEAD_SHA" --publish false
git checkout -q -- VERSION
printf 'later commit\n' > later.txt
git add later.txt
fixture_commit 'move checkout after tag'
expect_rejection "does not match tag" scripts/release-preflight.sh --event workflow_dispatch --ref refs/tags/v1.0.0 --sha "$(git rev-parse HEAD)" --publish false
echo 'PASS: release preflight tag, revision, rehearsal, and dirty-publication cases'

# Exercise the real Make target with a local origin and a fake GitHub CLI. A
# successful dispatch may print nothing; run discovery must use structured data.
git switch -q main
git clone -q --bare . "$SCRATCH/origin.git"
git remote add origin "$SCRATCH/origin.git"
MOCK_BIN="$SCRATCH/mock-bin"
mkdir "$MOCK_BIN"
cat > "$MOCK_BIN/gh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >> "$REHEARSAL_CASE/calls"
case "$1 $2" in
	'workflow run')
		if [ "$REHEARSAL_MODE" = dispatch-error ]; then
			echo 'HTTP 403: dispatch denied (https://github.com/fixture/repo/actions/runs/999)' >&2
			exit 1
		fi
		if [ "$REHEARSAL_MODE" = dispatch-url ]; then
			echo 'https://github.com/fixture/repo/actions/runs/101'
		fi
		;;
	'run list')
		count=0
		if [ -f "$REHEARSAL_CASE/list-count" ]; then
			read -r count < "$REHEARSAL_CASE/list-count"
		fi
		printf '%s\n' "$((count + 1))" > "$REHEARSAL_CASE/list-count"
		if [ "$REHEARSAL_MODE" = list-error ] || { [ "$REHEARSAL_MODE" = poll-error ] && [ "$count" -gt 0 ]; }; then
			echo 'HTTP 503: run discovery unavailable' >&2
			exit 1
		fi
		case "$*" in
			*'--event workflow_dispatch --branch main --commit '*'--json databaseId --jq '*) ;;
			*) echo 'missing workflow/ref/revision filters or structured run lookup' >&2; exit 2 ;;
		esac
		if [ "$REHEARSAL_MODE" = timeout ] || { [ "$REHEARSAL_MODE" = delayed ] && [ "$count" -lt 2 ]; }; then
			echo 100
		elif [ "$count" -gt 0 ]; then
			echo 101
		fi
		;;
	'run watch')
		[ "$3" = 101 ] && [ "$4" = --exit-status ] || exit 2
		[ "$REHEARSAL_MODE" != watch-error ] || exit 1
		;;
	*) echo "unexpected gh call: $*" >&2; exit 2 ;;
esac
EOF
cat > "$MOCK_BIN/sleep" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$REHEARSAL_CASE/sleeps"
EOF
chmod +x "$MOCK_BIN/gh" "$MOCK_BIN/sleep"

rehearse() {
	REHEARSAL_MODE=$1
	REHEARSAL_CASE="$SCRATCH/rehearsal-$1"
	export REHEARSAL_MODE REHEARSAL_CASE
	mkdir "$REHEARSAL_CASE"
	PATH="$MOCK_BIN:$PATH" make --no-print-directory -f "$REPO/Makefile" \
		"GO_BIN_DIR=$MOCK_BIN" TOOLCHAIN_FREE_GOALS=release-rehearse release-rehearse
}

for mode in silent dispatch-url delayed; do
	if ! rehearse "$mode" > "$SCRATCH/result" 2>&1; then
		cat "$SCRATCH/result" >&2
		fail "release rehearsal rejected successful $mode dispatch"
	fi
	grep -qx 'run watch 101 --exit-status' "$SCRATCH/rehearsal-$mode/calls" || fail 'did not watch the newly dispatched rehearsal'
done
[ "$(wc -l < "$SCRATCH/rehearsal-delayed/sleeps")" -eq 1 ] || fail 'did not wait for the new run to become visible'
for mode in dispatch-error list-error poll-error timeout; do
	case "$mode" in
		dispatch-error) reason='HTTP 403: dispatch denied' ;;
		list-error|poll-error) reason='HTTP 503: run discovery unavailable' ;;
		timeout) reason='dispatched but its run is not visible' ;;
	esac
	expect_rejection "$reason" rehearse "$mode"
	if grep -q '^run watch ' "$SCRATCH/rehearsal-$mode/calls"; then
		fail "watched a run after $mode"
	fi
done
expect_rejection 'Error' rehearse watch-error
[ "$(wc -l < "$SCRATCH/rehearsal-timeout/sleeps")" -le 12 ] || fail 'run discovery exceeded its retry budget'
echo 'PASS: rehearsal silent/URL dispatch, delayed discovery, dispatch/list/watch failures, and bounded polling'

BIN="$SCRATCH/bin"
mkdir -p "$BIN"
mapfile -t NAMES < <(scripts/release-artifacts.sh list-binaries)
[ "${#NAMES[@]}" -eq 7 ] || fail "catalog lists ${#NAMES[@]} binaries; expected 7"
printf '%s\n' "${NAMES[@]}" | grep -qx 'ztd-windows-amd64.exe' || fail 'Windows executable suffix missing from catalog output'
for name in "${NAMES[@]}"; do
	if [ "$name" = ztd-linux-amd64 ]; then
		# Static fixture for the script's `version --json --fips` reader, not a
		# release binary. Left non-executable: artifact transfer drops the mode.
		cat > "$BIN/$name" <<'EOF'
#!/usr/bin/env bash
[ "${1:-}" = version ] && [ "${2:-}" = --json ] && [ "${3:-}" = --fips ] || exit 2
cat <<'META'
{"version":"v1.0.0","platform":"linux/amd64","source_revision":"REVISION_PLACEHOLDER","source_tree_modified":false,"fips140":{"enabled":true}}
META
EOF
		sed -i "s/REVISION_PLACEHOLDER/$HEAD_SHA/" "$BIN/$name"
		chmod -x "$BIN/$name"
	else
		printf 'synthetic fixture artifact for %s\n' "$name" > "$BIN/$name"
	fi
	sha256sum "$BIN/$name" > "$BIN/$name.sha256"
done

TARGETS='[]'
for name in "${NAMES[@]}"; do
	digest="$(sha256sum "$BIN/$name" | cut -d' ' -f1)"
	TARGETS="$(jq -c --arg filename "$name" --arg sha "$digest" '. + [{filename:$filename,sha256:$sha}]' <<<"$TARGETS")"
done
jq -n --arg version v1.0.0 --arg revision "$HEAD_SHA" --argjson targets "$TARGETS" \
	'{schema_version:1,version:$version,source_revision:$revision,targets:$targets}' > "$BIN/ztd-binaries.json"
scripts/release-artifacts.sh checksums "$BIN" >/dev/null
scripts/release-artifacts.sh verify "$BIN" 1.0.0 "$HEAD_SHA" > "$SCRATCH/verify.out"
if [ "$(uname -s)/$(uname -m)" = "Linux/x86_64" ]; then
	grep -qF 'host binary metadata verified' "$SCRATCH/verify.out" || fail 'host binary metadata was not verified'
fi
expect_rejection 'source_revision does not match' scripts/release-artifacts.sh verify "$BIN" 1.0.0 "$(printf '0%.0s' {1..40})"
mv "$BIN/${NAMES[2]}" "$SCRATCH/missing-artifact"
expect_rejection "missing or empty binary: ${NAMES[2]}" scripts/release-artifacts.sh verify "$BIN" 1.0.0 "$HEAD_SHA"
mv "$SCRATCH/missing-artifact" "$BIN/${NAMES[2]}"

cp "$BIN/ztd-binaries.json" "$SCRATCH/manifest.good"
cp "$BIN/${NAMES[1]}" "$SCRATCH/artifact.good"
jq '.targets[0].sha256 = "0000000000000000000000000000000000000000000000000000000000000000"' \
	"$BIN/ztd-binaries.json" > "$SCRATCH/manifest.tampered"
cp "$SCRATCH/manifest.tampered" "$BIN/ztd-binaries.json"
expect_rejection 'manifest digest mismatch' scripts/release-artifacts.sh verify "$BIN" 1.0.0 "$HEAD_SHA"
cp "$SCRATCH/manifest.good" "$BIN/ztd-binaries.json"

printf 'tampered bytes\n' >> "$BIN/${NAMES[1]}"
expect_rejection 'checksum mismatch' scripts/release-artifacts.sh verify "$BIN" 1.0.0 "$HEAD_SHA"
cp "$BIN/${NAMES[1]}.sha256" "$SCRATCH/checksum.good"
cp "$SCRATCH/artifact.good" "$BIN/${NAMES[1]}"
sha256sum "$BIN/${NAMES[1]}" > "$BIN/${NAMES[1]}.sha256"
scripts/release-artifacts.sh checksums "$BIN" >/dev/null
scripts/release-artifacts.sh verify "$BIN" 1.0.0 "$HEAD_SHA" >/dev/null
cp "$SCRATCH/checksum.good" "$BIN/${NAMES[1]}.sha256"
scripts/release-artifacts.sh checksums "$BIN" >/dev/null
printf stray > "$BIN/ztd-linux-mips"
scripts/release-artifacts.sh verify "$BIN" 1.0.0 "$HEAD_SHA" >/dev/null 2>&1 && fail 'stray artifact was accepted'
rm "$BIN/ztd-linux-mips"

# Stage exercises exact file selection only. Placeholder bundles are never
# passed to cosign and do not represent verified signatures.
for name in "${NAMES[@]}"; do
	printf '{"fixture":"placeholder"}\n' > "$BIN/$name.sigstore.json"
done
STAGED="$SCRATCH/staged"
scripts/release-artifacts.sh stage "$BIN" "$STAGED" >/dev/null
EXPECTED_FILES=()
for name in "${NAMES[@]}"; do
	EXPECTED_FILES+=("$name" "$name.sha256" "$name.sigstore.json")
done
EXPECTED_FILES+=(checksums-sha256.txt ztd-binaries.json)
printf '%s\n' "${EXPECTED_FILES[@]}" | sort > "$SCRATCH/expected-files"
find "$STAGED" -maxdepth 1 -type f -printf '%f\n' | sort > "$SCRATCH/actual-files"
diff -u "$SCRATCH/expected-files" "$SCRATCH/actual-files" || fail 'staged release set does not contain exactly the catalog artifacts'
[ "$(wc -l < "$SCRATCH/actual-files")" -eq 23 ] || fail 'staged release set does not contain 23 files'
echo 'PASS: catalog artifact completeness, checksums, revision/manifest/tamper/stray rejection, and staging names'

# A successful rehearsal cannot predict a later Sigstore outage. Exercise the
# actual signer against a transport double: a failed attempt may leave a partial
# bundle, and retries must generate fresh signatures rather than trust that file.
cat > "$MOCK_BIN/cosign" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
command=$1
shift
bundle='' artifact=''
while [ $# -gt 0 ]; do
	case "$1" in
		--bundle) bundle=$2; shift 2 ;;
		--certificate-identity|--certificate-oidc-issuer|--timeout) shift 2 ;;
		--yes) shift ;;
		*) artifact=$1; shift ;;
	esac
done
name=${artifact##*/}
printf '%s %s\n' "$command" "$name" >> "$SIGN_CASE/calls"
case "$command" in
	sign-blob)
		count=0
		[ ! -f "$SIGN_CASE/$name.count" ] || read -r count < "$SIGN_CASE/$name.count"
		count=$((count + 1))
		printf '%s\n' "$count" > "$SIGN_CASE/$name.count"
		[ ! -e "$bundle" ] || { echo 'attempt reused a stale bundle' >&2; exit 2; }
		if [ "$SIGN_MODE" = unavailable ] || { [ "$SIGN_MODE" = conflict ] && [ "$count" -eq 1 ]; }; then
			printf partial > "$bundle"
			echo 'createLogEntryConflict: an equivalent entry already exists in the transparency log' >&2
			exit 1
		fi
		sha256sum "$artifact" | cut -d' ' -f1 > "$bundle"
		;;
	verify-blob)
		[ "$SIGN_MODE" != invalid ] || exit 1
		[ "$(cat "$bundle")" = "$(sha256sum "$artifact" | cut -d' ' -f1)" ]
		;;
	*) exit 2 ;;
esac
EOF
cat > "$MOCK_BIN/sleep" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$SIGN_CASE/sleeps"
EOF
chmod +x "$MOCK_BIN/cosign" "$MOCK_BIN/sleep"

sign_case() {
	SIGN_MODE=$1
	SIGN_CASE="$SCRATCH/sign-$1"
	export SIGN_MODE SIGN_CASE
	mkdir "$SIGN_CASE"
	PATH="$MOCK_BIN:$PATH" ZTD_COSIGN_IDENTITY=https://example.invalid/release \
		scripts/release-artifacts.sh sign "$BIN"
}

if ! sign_case conflict > "$SCRATCH/result" 2>&1; then
	cat "$SCRATCH/result" >&2
	fail 'signing did not recover from a Rekor conflict'
fi
for name in "${NAMES[@]}"; do
	[ "$(cat "$SIGN_CASE/$name.count")" -eq 2 ] || fail "signing did not retry $name independently"
done
expect_rejection 'signing failed after 3 attempts' sign_case unavailable
[ "$(wc -l < "$SIGN_CASE/calls")" -eq 3 ] || fail 'signing exceeded its retry budget or verified a partial bundle'
expect_rejection 'signature verification failed' sign_case invalid
[ "$(wc -l < "$SIGN_CASE/calls")" -eq 2 ] || fail 'verification failure was retried or ignored'
echo 'PASS: signing conflict recovery, fresh bundles, bounded failure, and fail-closed verification'

# Exercise real R2 orchestration with a local object-transport double. Lost
# replies must be recoverable without deleting or overwriting immutable bytes.
mkdir -p "$REPO/web/website/node_modules/.bin"
cat > "$REPO/web/website/node_modules/.bin/wrangler" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
[ "$1 $2" = 'r2 object' ] || exit 2
operation=$3 key=$4 file=''
shift 4
while [ $# -gt 0 ]; do
	case "$1" in
		--file) file=$2; shift 2 ;;
		--content-type|--persist-to) shift 2 ;;
		--pipe|--local|--remote) shift ;;
		*) exit 2 ;;
	esac
done
printf '%s %s\n' "$operation" "$key" >> "$R2_STORE/calls"
object="$R2_STORE/$key"
case "$operation" in
	get)
		[ "${R2_READ_ERROR:-false}" = false ] || { echo 'HTTP 403: forbidden' >&2; exit 1; }
		[ -f "$object" ] || { echo 'The specified key does not exist' >&2; exit 1; }
		cat "$object"
		;;
	put)
		mkdir -p "${object%/*}"
		cp "$file" "$object"
		if [ "${R2_LOST_REPLY:-}" = "$key" ]; then
			echo 'connection reset after upload' >&2
			exit 1
		fi
		;;
	delete) rm -f "$object" ;;
	*) exit 2 ;;
esac
EOF
chmod +x "$REPO/web/website/node_modules/.bin/wrangler"
R2_STORE="$SCRATCH/r2-store"
export R2_STORE
mkdir "$R2_STORE"
export ZTD_R2_PERSIST_TO="$R2_STORE"
expect_rejection 'connection reset after upload' env R2_LOST_REPLY="ztd-releases/v1.0.0/${NAMES[0]}" \
	scripts/release-r2.sh upload "$STAGED" 1.0.0
[ ! -e "$R2_STORE/ztd-releases/v1.0.0/ztd-binaries.json" ] || fail 'partial upload published a manifest'
if ! scripts/release-r2.sh upload "$STAGED" 1.0.0 > "$SCRATCH/result" 2>&1; then
	cat "$SCRATCH/result" >&2
	fail 'R2 upload could not resume after a lost successful reply'
fi
[ "$(grep -c "^put ztd-releases/v1.0.0/${NAMES[0]}$" "$R2_STORE/calls")" -eq 1 ] || fail 'resume overwrote an existing object'
scripts/release-r2.sh promote "$STAGED" 1.0.0 >/dev/null
scripts/release-r2.sh upload "$STAGED" 1.0.0 >/dev/null
[ "$(grep -c '^put ztd-releases/v1.0.0/' "$R2_STORE/calls")" -eq 23 ] || fail 'repeat upload overwrote immutable objects'
printf tampered > "$R2_STORE/ztd-releases/v1.0.0/${NAMES[1]}"
expect_rejection 'does not match' scripts/release-r2.sh upload "$STAGED" 1.0.0
expect_rejection 'not promoting' scripts/release-r2.sh promote "$STAGED" 1.0.0
expect_rejection 'HTTP 403: forbidden' env R2_READ_ERROR=true scripts/release-r2.sh upload "$STAGED" 1.0.0
scripts/release-r2.sh upload "$STAGED" 1.0.0 _rehearsal/123-1 >/dev/null
scripts/release-r2.sh promote "$STAGED" 1.0.0 _rehearsal/123-1 >/dev/null
[ "$(jq -r .version "$R2_STORE/ztd-releases/latest.json")" = 1.0.0 ] || fail 'rehearsal changed the public pointer'
scripts/release-r2.sh clean-rehearsal "$STAGED" 1.0.0 _rehearsal/123-1 >/dev/null
[ -z "$(find "$R2_STORE/ztd-releases/_rehearsal" -type f -print -quit)" ] || fail 'rehearsal cleanup left objects'
expect_rejection 'requires an isolated rehearsal namespace' scripts/release-r2.sh clean-rehearsal "$STAGED" 1.0.0
scripts/release-r2.sh check >/dev/null
expect_rejection 'cannot read back' env R2_READ_ERROR=true scripts/release-r2.sh check
[ -z "$(find "$R2_STORE/ztd-releases/_preflight" -type f -print -quit)" ] || fail 'failed credential probe left an object'
echo 'PASS: R2 interrupted/repeat upload, immutable conflict, read failure, isolated rehearsal, and cleanup'

# Both modes execute the same publication script. Only the transport is fake;
# verification, recovery, publication ordering, and cleanup are production code.
cp "$SOURCE_ROOT/scripts/release-publish.sh" "$REPO/scripts/"
sign_case healthy >/dev/null
scripts/release-artifacts.sh stage "$BIN" "$STAGED" >/dev/null
cat > "$MOCK_BIN/gh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >> "$PUB_CASE/calls"
case "$1 $2" in
	'api --paginate')
		[ "${PUB_FAIL:-}" != api ] || { echo 'HTTP 403: forbidden' >&2; exit 1; }
		if [ "${PUB_FAIL:-}" = malformed ]; then echo '{}'; exit; fi
		if [ -f "$PUB_CASE/release.json" ]; then jq -s '.' "$PUB_CASE/release.json"; else echo '[]'; fi
		;;
	'api repos/{owner}/{repo}/git/matching-refs/tags/'*)
		[ ! -f "$PUB_CASE/tag-ref" ] || cat "$PUB_CASE/tag-ref"
		;;
	'api --method')
		[ "$3" = DELETE ] && [[ "$4" == */tags/rehearsal-* ]] || exit 2
		rm "$PUB_CASE/tag-ref"
		;;
	'release create')
		tag=$3 target=''
		shift 3
		while [ $# -gt 0 ]; do
			case "$1" in
				--target) target=$2; shift 2 ;;
				--draft|--verify-tag) shift ;;
				--title|--notes-file) shift 2 ;;
				*) exit 2 ;;
			esac
		done
		jq -n --arg tag "$tag" --arg revision "$target" \
			'{tag_name:$tag,target_commitish:$revision,draft:true}' > "$PUB_CASE/release.json"
		mkdir -p "$PUB_CASE/assets"
		if [[ "$tag" == rehearsal-* ]]; then printf 'refs/tags/%s\n' "$tag" > "$PUB_CASE/tag-ref"; fi
		;;
	'release view')
		[ "${PUB_FAIL:-}" != view ] || { echo 'HTTP 503: asset lookup unavailable' >&2; exit 1; }
		case "$5" in
			assets) find "$PUB_CASE/assets" -type f | wc -l ;;
			isDraft) jq -r .draft "$PUB_CASE/release.json" ;;
			*) exit 2 ;;
		esac
		;;
	'release upload')
		cp "$4" "$PUB_CASE/assets/"
		if [ "${PUB_FAIL:-}" = upload ]; then echo 'upload reply lost' >&2; exit 1; fi
		;;
	'release download')
		[ "$4" = --dir ] || exit 2
		cp "$PUB_CASE/assets/"* "$5/"
		if [ "${PUB_FAIL:-}" = readback ]; then printf corrupt > "$5/checksums-sha256.txt"; fi
		;;
	'release edit')
		[ "$4" = --draft=false ] || exit 2
		[ "${PUB_FAIL:-}" != publish ] || { echo 'publication unavailable' >&2; exit 1; }
		jq '.draft = false' "$PUB_CASE/release.json" > "$PUB_CASE/updated.json"
		mv "$PUB_CASE/updated.json" "$PUB_CASE/release.json"
		;;
	'release delete')
		[[ "$3" == rehearsal-* ]] || exit 2
		rm -rf "$PUB_CASE/release.json" "$PUB_CASE/assets"
		;;
	*) echo "unexpected gh call: $*" >&2; exit 2 ;;
esac
EOF
chmod +x "$MOCK_BIN/gh"
publication() {
	local mode=$1 scenario=$2
	PUB_CASE="$SCRATCH/publication-$scenario"
	PUB_FAIL=${3:-}
	R2_STORE="$PUB_CASE/r2"
	export PUB_CASE PUB_FAIL R2_STORE
	mkdir -p "$R2_STORE"
	PATH="$MOCK_BIN:$PATH" ZTD_COSIGN_IDENTITY=https://example.invalid/release \
		GITHUB_RUN_ID=456 GITHUB_RUN_ATTEMPT=1 \
		scripts/release-publish.sh "$mode" "$STAGED" 1.0.0 "$HEAD_SHA"
}
publication rehearse healthy >/dev/null
[ ! -f "$PUB_CASE/release.json" ] || fail 'successful rehearsal left a GitHub draft'
[ ! -f "$PUB_CASE/tag-ref" ] || fail 'successful rehearsal left a temporary tag'
[ ! -f "$R2_STORE/ztd-releases/latest.json" ] || fail 'rehearsal wrote the public pointer'
[ -z "$(find "$R2_STORE/ztd-releases" -type f -print -quit)" ] || fail 'rehearsal left R2 objects'
if grep -q '^release edit ' "$PUB_CASE/calls"; then fail 'rehearsal published its GitHub draft'; fi
printf unexpected > "$STAGED/.unexpected"
expect_rejection 'exactly the catalog artifacts' publication rehearse extra-file
[ ! -e "$PUB_CASE/calls" ] || fail 'invalid local set reached GitHub'
rm "$STAGED/.unexpected"
expect_rejection 'GitHub asset does not match' publication rehearse corrupt readback
[ ! -f "$PUB_CASE/release.json" ] || fail 'failed rehearsal left a GitHub draft'
[ ! -f "$PUB_CASE/tag-ref" ] || fail 'failed rehearsal left a temporary tag'
expect_rejection 'HTTP 403: forbidden' publication publish auth api
if grep -q '^release create ' "$PUB_CASE/calls"; then fail 'authorization failure was treated as an absent release'; fi
expect_rejection 'invalid release list' publication publish malformed malformed
if grep -q '^release create ' "$PUB_CASE/calls"; then fail 'malformed release list was treated as an absent release'; fi
expect_rejection 'HTTP 503: asset lookup unavailable' publication publish view-error view
if grep -q '^release upload ' "$PUB_CASE/calls"; then fail 'failed asset lookup was treated as an empty release'; fi
expect_rejection 'upload reply lost' publication publish retry-upload upload
[ ! -f "$R2_STORE/ztd-releases/latest.json" ] || fail 'failed upload moved the public pointer'
publication publish retry-upload >/dev/null
[ "$(jq -r .draft "$PUB_CASE/release.json")" = false ] || fail 'release was not published'
publication publish retry-upload >/dev/null
[ "$(grep -c '^release upload ' "$PUB_CASE/calls")" -eq 23 ] || fail 'resume re-uploaded existing GitHub assets'
[ "$(grep -c '^release edit ' "$PUB_CASE/calls")" -eq 1 ] || fail 'resume repeated GitHub publication'
expect_rejection 'publication unavailable' publication publish retry-publication publish
[ ! -f "$R2_STORE/ztd-releases/latest.json" ] || fail 'pointer moved before GitHub publication'
publication publish retry-publication >/dev/null
[ "$(jq -r .version "$R2_STORE/ztd-releases/latest.json")" = 1.0.0 ] || fail 'resumed release was not promoted'
printf corrupt > "$PUB_CASE/assets/checksums-sha256.txt"
expect_rejection 'GitHub asset does not match' publication publish retry-publication
echo 'PASS: shared publication rehearsal, cleanup, asset read-back, authorization failure, interrupted upload, and publication recovery'

# Exercise `make release` (scripts/release.sh) fail-closed gates: CI status on
# HEAD, public bucket overlap check, automatic dataset rehearsal dispatch when
# HEAD has not yet rehearsed, skipping duplicate rehearsal when already green,
# and full staging verification when an HF token is exported.
REL_REPO="$SCRATCH/release-repo"
mkdir -p "$REL_REPO/scripts" "$REL_REPO/docs/release_notes/v1.0.x" "$REL_REPO/eval/investigations" "$REL_REPO/internal/services/inference"
cp "$SOURCE_ROOT/scripts/release.sh" "$REL_REPO/scripts/"
cp "$SOURCE_ROOT/scripts/release-datasets-rehearse.sh" "$REL_REPO/scripts/"
cp "$SOURCE_ROOT/scripts/release_datasets.py" "$REL_REPO/scripts/"
cp "$SOURCE_ROOT/scripts/release_models.py" "$REL_REPO/scripts/"
cp "$SOURCE_ROOT/Makefile" "$REL_REPO/"
printf 'v1.0.0\n' > "$REL_REPO/VERSION"
printf 'Apache License\nVersion 2.0, January 2004\n' > "$REL_REPO/LICENSE"
printf 'Copyright (c) 2026 Lateralus Labs, LLC.\n' > "$REL_REPO/eval/NOTICE"
printf '{"id":"case1"}\n' > "$REL_REPO/eval/investigations/case1.json"
printf 'Synthetic release notes.\n' > "$REL_REPO/docs/release_notes/v1.0.x/v1.0.0.md"
cat > "$REL_REPO/internal/services/inference/model_manifest.json" <<'EOF'
{
  "schema_version": "1.0.0",
  "release": "v1.0.0",
  "artifacts": [
    {
      "id": "fixture-arbiter-Q4_K_M",
      "role": "arbiter",
      "display_name": "Fixture Arbiter",
      "filename": "fixture-arbiter-Q4_K_M.gguf",
      "size_bytes": 1024,
      "sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      "license": "Apache-2.0",
      "est_vram_mib": 256,
      "gguf": {
        "architecture": "gemma4",
        "quantization": "Q4_K_M",
        "decision_type": "pplx-decider"
      },
      "mirrors": [
        {
          "name": "huggingface",
          "url": "https://huggingface.co/badoot/fixture-arbiter/resolve/main/fixture-arbiter-Q4_K_M.gguf"
        }
      ]
    }
  ],
  "profiles": [
    {
      "id": "local-edge",
      "display_name": "Fixture Edge",
      "description": "Fixture profile",
      "min_vram_mib": 0,
      "min_host_ram_mib": 1024,
      "ctx_size": 8192,
      "decision_ctx_size": 8192,
      "kv_cache_type": "q8_0",
      "flash_attn": "auto",
      "gpu_layers": "0",
      "models_max": 1,
      "dedicated_tribunal": false,
      "supported_modes": ["hybrid"],
      "roles": [
        { "role": "arbiter", "artifact_id": "fixture-arbiter-Q4_K_M", "modes": ["hybrid"] }
      ]
    }
  ]
}
EOF
cat > "$REL_REPO/eval/datasets-release.json" <<'EOF'
{
  "schema_version": 1,
  "license": "Apache-2.0",
  "hf_org": "badoot",
  "public_bucket": "badoot/ztd-datasets",
  "staging_bucket": "badoot/ztd-datasets-staging",
  "excluded_catalog_ids": [],
  "excluded_model_patterns": [],
  "tier1_benchmarks": {
    "export_builtin_suites": false,
    "web_replay_suites": [],
    "in_repo_sources": [
      {
        "id": "investigations",
        "source_path": "eval/investigations",
        "dest_prefix": "investigations/core",
        "include_globs": ["*.json"],
        "license": "Apache-2.0",
        "description": "Fixture."
      }
    ]
  },
  "curated_posttrain_sources": [],
  "staged_eval_runs": [],
  "staged_proofs": [],
  "staged_posttrain_datasets": [],
  "staged_tables": []
}
EOF
(
	cd "$REL_REPO"
	git init -q --initial-branch=main
	git config user.name 'Release Fixture'
	git config user.email 'release-fixture@example.invalid'
	git config commit.gpgsign false
	git config tag.gpgsign false
	printf '/ztd\n' > .gitignore
	git add .gitignore VERSION LICENSE Makefile docs eval internal scripts
	fixture_commit baseline
	git clone -q --bare . "$SCRATCH/rel-origin.git"
	git remote add origin "$SCRATCH/rel-origin.git"
)

REL_BIN="$SCRATCH/rel-mock-bin"
mkdir "$REL_BIN"
cat > "$REL_BIN/go" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [ "${1:-}" = "run" ] && [ "${2:-}" = "./internal/tools/versionsync" ]; then
	exit 0
fi
exec "$(command -v -p go)" "$@"
EOF
cat > "$REL_BIN/uv" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf 'uv %s\n' "$*" >> "$REL_CASE/calls"
if [ "${REL_UV_FAIL:-0}" = "1" ]; then
	echo 'release-datasets: error: public bucket overlap verification failed' >&2
	exit 1
fi
if [[ "$*" == *"scripts/release_datasets.py stage-local"* ]]; then
	# Simulate staging a newly discovered proof/run by updating catalog description deterministically.
	python3 -c '
import json
from pathlib import Path
p = Path("eval/datasets-release.json")
doc = json.loads(p.read_text(encoding="utf-8"))
doc["tier1_benchmarks"]["in_repo_sources"][0]["description"] = "Fixture staged."
p.write_text(json.dumps(doc, indent=2) + "\n", encoding="utf-8")
'
fi
echo '{"ok":true}'
EOF
cat > "$REL_BIN/gh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf 'gh %s\n' "$*" >> "$REL_CASE/calls"
case "$1 $2" in
	'run list')
		if [[ "$*" == *'build-and-test.yml'* ]] && [[ "$*" == *'--limit 1'* ]]; then
			echo "${REL_CI_WAIT_RUN_ID:-301}"
		elif [[ "$*" == *'build-and-test.yml'* ]]; then
			if [ -f "$REL_CASE/ci-watched" ]; then
				echo 1
			else
				echo "${REL_CI_PASSED:-1}"
			fi
		elif [[ "$*" == *'--event workflow_dispatch'* ]]; then
			count=0
			[ ! -f "$REL_CASE/dispatch-poll" ] || read -r count < "$REL_CASE/dispatch-poll"
			printf '%s\n' "$((count + 1))" > "$REL_CASE/dispatch-poll"
			if [ "$count" -eq 0 ]; then
				echo 200
			else
				echo 201
			fi
		elif [[ "$*" == *'release-datasets.yml'* ]]; then
			echo "${REL_DATASET_REHEARSED:-0}"
		else
			echo "unexpected gh run list: $*" >&2
			exit 2
		fi
		;;
	'workflow run')
		[[ "$3" == 'release-datasets.yml' ]] || exit 2
		;;
	'run watch')
		if [ "$3" = "${REL_CI_WAIT_RUN_ID:-301}" ] && [ "$4" = --exit-status ]; then
			touch "$REL_CASE/ci-watched"
			exit 0
		fi
		[ "$3" = 201 ] && [ "$4" = --exit-status ] || exit 2
		[ "${REL_REHEARSE_FAIL:-0}" = "0" ] || exit 1
		;;
	*) echo "unexpected gh call: $*" >&2; exit 2 ;;
esac
EOF
REAL_PYTHON3="$(command -v python3)"
cat > "$REL_BIN/python3" <<EOF
#!/usr/bin/env bash
set -euo pipefail
if [[ "\$*" == *"scripts/release_models.py verify-mirrors"* ]]; then
	printf 'python3 %s\n' "\$*" >> "\$REL_CASE/calls"
	if [ "\${REL_MODEL_MIRROR_FAIL:-0}" = "1" ]; then
		echo 'release-models: mirror verification failed: HTTP 404' >&2
		exit 1
	fi
	echo 'release-models: verified 1 public HTTPS model mirror(s)'
	exit 0
fi
if [[ "\$*" == *"scripts/release_datasets.py check-freshness"* ]]; then
	printf 'python3 %s\n' "\$*" >> "\$REL_CASE/calls"
	if [ "\${REL_DATASETS_STALE:-0}" = "1" ]; then
		echo '{"fresh":false,"new_proofs_count":1}'
		exit 1
	fi
	echo '{"fresh":true}'
	exit 0
fi
exec "$REAL_PYTHON3" "\$@"
EOF
chmod +x "$REL_BIN/go" "$REL_BIN/uv" "$REL_BIN/gh" "$REL_BIN/python3"

run_release_case() {
	local name=$1
	shift
	REL_CASE="$SCRATCH/rel-case-$name"
	mkdir -p "$REL_CASE"
	export REL_CASE
	(
		cd "$REL_REPO"
		env "$@" PATH="$REL_BIN:$PATH" bash scripts/release.sh
	)
}

# 1. Unverified HEAD (CI not green) aborts before tagging
expect_rejection 'CI (build-and-test.yml) has not succeeded' \
	run_release_case ci-pending REL_CI_PASSED=0
[ -z "$(git -C "$REL_REPO" tag -l v1.0.0)" ] || fail 'tag created when CI had not succeeded'

# 1b. Model mirror verification failure aborts before dataset rehearsal or tagging
expect_rejection 'mirror verification failed' \
	run_release_case model-mirror-fail REL_CI_PASSED=1 REL_MODEL_MIRROR_FAIL=1
[ -z "$(git -C "$REL_REPO" tag -l v1.0.0)" ] || fail 'tag created when model mirror verification failed'
if grep -q '^gh workflow run' "$SCRATCH/rel-case-model-mirror-fail/calls"; then
	fail 'dispatched dataset rehearsal after model mirror verification failure'
fi

# 2. Public bucket overlap mismatch aborts before rehearsal or tagging
expect_rejection 'public bucket overlap verification failed' \
	run_release_case public-conflict REL_CI_PASSED=1 REL_UV_FAIL=1
[ -z "$(git -C "$REL_REPO" tag -l v1.0.0)" ] || fail 'tag created on public bucket overlap conflict'
if grep -q '^gh workflow run' "$SCRATCH/rel-case-public-conflict/calls"; then
	fail 'dispatched rehearsal after local public-overlap failure'
fi

# 3. Failing dataset rehearsal aborts without creating or pushing tag
expect_rejection 'Dataset rehearsal: 201' \
	run_release_case rehearse-fail REL_CI_PASSED=1 REL_DATASET_REHEARSED=0 REL_REHEARSE_FAIL=1
[ -z "$(git -C "$REL_REPO" tag -l v1.0.0)" ] || fail 'tag created after failing dataset rehearsal'

# 4. Passing auto-dispatched dataset rehearsal tags and pushes v1.0.0
if ! run_release_case rehearse-pass REL_CI_PASSED=1 REL_DATASET_REHEARSED=0 REL_REHEARSE_FAIL=0 > "$SCRATCH/result" 2>&1; then
	cat "$SCRATCH/result" >&2
	fail 'make release failed when CI and auto-dispatched dataset rehearsal passed'
fi
grep -q '^python3 -B scripts/release_models.py verify-mirrors' "$SCRATCH/rel-case-rehearse-pass/calls" \
	|| fail 'make release did not verify compiled-in local model mirrors'
grep -q '^uv run --script scripts/release_datasets.py verify-staging --public-only' "$SCRATCH/rel-case-rehearse-pass/calls" \
	|| fail 'make release without HF token did not run --public-only check'
grep -q '^gh workflow run release-datasets.yml' "$SCRATCH/rel-case-rehearse-pass/calls" \
	|| fail 'make release did not auto-dispatch release-datasets.yml rehearsal'
[ "$(git -C "$REL_REPO" tag -l v1.0.0)" = v1.0.0 ] || fail 'make release did not create tag v1.0.0'
[ "$(git --git-dir="$SCRATCH/rel-origin.git" tag -l v1.0.0)" = v1.0.0 ] || fail 'make release did not push tag v1.0.0'

# 5. Already-rehearsed HEAD with HF token runs full --scan-leaks and skips duplicate rehearsal
git -C "$REL_REPO" tag -d v1.0.0 >/dev/null
git --git-dir="$SCRATCH/rel-origin.git" tag -d v1.0.0 >/dev/null
if ! run_release_case already-rehearsed REL_CI_PASSED=1 REL_DATASET_REHEARSED=1 HF_DATASETS_PUBLISH_TOKEN=fixture-tok > "$SCRATCH/result" 2>&1; then
	cat "$SCRATCH/result" >&2
	fail 'make release failed on already-rehearsed HEAD with HF token'
fi
grep -q '^uv run --script scripts/release_datasets.py verify-staging --scan-leaks' "$SCRATCH/rel-case-already-rehearsed/calls" \
	|| fail 'make release with HF token did not run full staging verification'
if grep -q '^gh workflow run' "$SCRATCH/rel-case-already-rehearsed/calls"; then
	fail 'make release dispatched duplicate dataset rehearsal on already-rehearsed HEAD'
fi
[ "$(git --git-dir="$SCRATCH/rel-origin.git" tag -l v1.0.0)" = v1.0.0 ] || fail 'make release did not push tag on already-rehearsed HEAD'

# 6. Stale local datasets without HF token fails closed before tagging
git -C "$REL_REPO" tag -d v1.0.0 >/dev/null
git --git-dir="$SCRATCH/rel-origin.git" tag -d v1.0.0 >/dev/null
expect_rejection 'unstaged local verified runs, proofs, or curated datasets detected' \
	run_release_case stale-no-token REL_DATASETS_STALE=1 REL_CI_PASSED=1
[ -z "$(git -C "$REL_REPO" tag -l v1.0.0)" ] || fail 'tag created when local datasets were stale without HF token'

# 7. SKIP_DATASET_STAGE=1 bypasses auto-staging even when local datasets are stale
if ! run_release_case stale-skip-stage REL_DATASETS_STALE=1 SKIP_DATASET_STAGE=1 REL_CI_PASSED=1 REL_DATASET_REHEARSED=1 > "$SCRATCH/result" 2>&1; then
	cat "$SCRATCH/result" >&2
	fail 'make release failed with SKIP_DATASET_STAGE=1'
fi
if grep -q 'stage-local' "$SCRATCH/rel-case-stale-skip-stage/calls"; then
	fail 'make release invoked stage-local despite SKIP_DATASET_STAGE=1'
fi
[ "$(git --git-dir="$SCRATCH/rel-origin.git" tag -l v1.0.0)" = v1.0.0 ] || fail 'make release did not tag with SKIP_DATASET_STAGE=1'

# 8. Stale local datasets with HF token auto-stages, commits+pushes eval/datasets-release.json, watches CI, rehearses, and tags new HEAD
git -C "$REL_REPO" tag -d v1.0.0 >/dev/null
git --git-dir="$SCRATCH/rel-origin.git" tag -d v1.0.0 >/dev/null
printf '#!/usr/bin/env bash\nexit 0\n' > "$REL_REPO/ztd"
chmod +x "$REL_REPO/ztd"
BEFORE_HEAD="$(git -C "$REL_REPO" rev-parse HEAD)"
if ! run_release_case stale-auto-stage \
	REL_DATASETS_STALE=1 \
	REL_CI_PASSED=0 \
	REL_DATASET_REHEARSED=0 \
	REL_REHEARSE_FAIL=0 \
	RELEASE_CI_POLL_INTERVAL=0 \
	HF_DATASETS_PUBLISH_TOKEN=fixture-tok > "$SCRATCH/result" 2>&1; then
	cat "$SCRATCH/result" >&2
	fail 'make release failed during idempotent auto-stage flow'
fi
AFTER_HEAD="$(git -C "$REL_REPO" rev-parse HEAD)"
[ "$AFTER_HEAD" != "$BEFORE_HEAD" ] || fail 'make release did not commit updated eval/datasets-release.json'
[ "$(git --git-dir="$SCRATCH/rel-origin.git" rev-parse main)" = "$AFTER_HEAD" ] || fail 'make release did not push staged dataset commit to origin/main'
[ "$(git --git-dir="$SCRATCH/rel-origin.git" rev-parse v1.0.0^{commit})" = "$AFTER_HEAD" ] || fail 'make release did not tag the newly pushed dataset commit'
grep -q '^uv run --script scripts/release_datasets.py stage-local' "$SCRATCH/rel-case-stale-auto-stage/calls" \
	|| fail 'make release did not invoke stage-local'
grep -q '^uv run --script scripts/release_datasets.py verify-staging --scan-leaks' "$SCRATCH/rel-case-stale-auto-stage/calls" \
	|| fail 'make release did not verify staged digests'
grep -q '^gh run watch 301 --exit-status' "$SCRATCH/rel-case-stale-auto-stage/calls" \
	|| fail 'make release did not wait for CI on the newly pushed dataset commit'
grep -q '^gh workflow run release-datasets.yml' "$SCRATCH/rel-case-stale-auto-stage/calls" \
	|| fail 'make release did not rehearse release-datasets.yml on the new commit'
rm -f "$REL_REPO/ztd"

# 9. Dev .ztd/data/eval in repo root without sibling ../ztd-prod or DATASET_EVAL_ROOT fails closed
git -C "$REL_REPO" tag -d v1.0.0 >/dev/null
git --git-dir="$SCRATCH/rel-origin.git" tag -d v1.0.0 >/dev/null
mkdir -p "$REL_REPO/.ztd/data/eval"
expect_rejection 'refusing to stage dev evaluation runs from repo root' \
	run_release_case dev-root-refused REL_CI_PASSED=1
[ -z "$(git -C "$REL_REPO" tag -l v1.0.0)" ] || fail 'tag created when dev eval root was present without prod root'

# 10. Sibling ../ztd-prod/.ztd/data/eval is auto-detected and passed via --eval-project-root
mkdir -p "$SCRATCH/ztd-prod/.ztd/data/eval"
if ! run_release_case prod-root-autodetect REL_CI_PASSED=1 REL_DATASET_REHEARSED=1 > "$SCRATCH/result" 2>&1; then
	cat "$SCRATCH/result" >&2
	fail 'make release failed when sibling ../ztd-prod/.ztd/data/eval existed'
fi
grep -q -- "--eval-project-root $SCRATCH/ztd-prod" "$SCRATCH/rel-case-prod-root-autodetect/calls" \
	|| fail 'make release did not pass auto-detected ../ztd-prod via --eval-project-root'
rm -rf "$REL_REPO/.ztd" "$SCRATCH/ztd-prod"
echo 'PASS: make release CI gate, idempotent dataset auto-staging, prod/dev root isolation, model manifest/mirror gate, public-overlap gate, full staging check, auto-rehearsal, and duplicate-rehearsal skip'

# Exercise scripts/build-sovereign-bundle.sh against a tiny synthetic fixture:
# flag validation, --help hygiene, caller-relative path resolution, tamper
# rejection, valid bundle-manifest.json & SHA256SUMS, and byte-deterministic
# SHA-256 across two separate runs.
BUNDLE_REPO="$SCRATCH/bundle-repo"
mkdir -p "$BUNDLE_REPO/scripts" "$BUNDLE_REPO/caller-wd/models" "$BUNDLE_REPO/caller-wd/out"
cp "$SOURCE_ROOT/scripts/build-sovereign-bundle.sh" "$BUNDLE_REPO/scripts/"
cp -R "$SOURCE_ROOT/scripts/lib" "$BUNDLE_REPO/scripts/"
printf 'v1.0.0\n' > "$BUNDLE_REPO/VERSION"

MODEL_BYTES="synthetic-gguf-payload-for-sovereign-bundle-determinism-test"
printf '%s' "$MODEL_BYTES" > "$BUNDLE_REPO/caller-wd/models/fixture-arbiter-Q4_K_M.gguf"
MODEL_SIZE="$(wc -c < "$BUNDLE_REPO/caller-wd/models/fixture-arbiter-Q4_K_M.gguf" | tr -d '[:space:]')"
MODEL_SHA="$(sha256sum "$BUNDLE_REPO/caller-wd/models/fixture-arbiter-Q4_K_M.gguf" | awk '{print $1}')"

cat > "$BUNDLE_REPO/caller-wd/fake-ztd" <<EOF
#!/usr/bin/env bash
set -euo pipefail
[ "\${1:-}" = "--json" ] && [ "\${2:-}" = "models" ] && [ "\${3:-}" = "catalog" ] || exit 2
cat <<'JSON'
{
  "schema_version": "1.0.0",
  "release": "v1.0.0",
  "artifacts": [
    {
      "id": "fixture-arbiter-Q4_K_M",
      "role": "arbiter",
      "display_name": "Fixture Arbiter",
      "filename": "fixture-arbiter-Q4_K_M.gguf",
      "size_bytes": ${MODEL_SIZE},
      "sha256": "${MODEL_SHA}",
      "license": "Apache-2.0",
      "est_vram_mib": 256,
      "gguf": {
        "architecture": "gemma4",
        "quantization": "Q4_K_M",
        "decision_type": "pplx-decider"
      },
      "mirrors": [
        {
          "name": "huggingface",
          "url": "https://huggingface.co/badoot/fixture-arbiter/resolve/main/fixture-arbiter-Q4_K_M.gguf"
        }
      ]
    }
  ],
  "profiles": [
    {
      "id": "local-edge",
      "display_name": "Fixture Edge",
      "description": "Fixture profile",
      "min_vram_mib": 0,
      "min_host_ram_mib": 1024,
      "ctx_size": 8192,
      "decision_ctx_size": 8192,
      "kv_cache_type": "q8_0",
      "flash_attn": "auto",
      "gpu_layers": "0",
      "models_max": 1,
      "dedicated_tribunal": false,
      "supported_modes": ["hybrid"],
      "roles": [
        { "role": "arbiter", "artifact_id": "fixture-arbiter-Q4_K_M", "modes": ["hybrid"] }
      ]
    }
  ]
}
JSON
EOF
chmod +x "$BUNDLE_REPO/caller-wd/fake-ztd" "$BUNDLE_REPO/scripts/build-sovereign-bundle.sh"

# --help must not leak script implementation lines.
HELP_OUT="$(bash "$BUNDLE_REPO/scripts/build-sovereign-bundle.sh" --help)"
if printf '%s\n' "$HELP_OUT" | grep -qF 'set -euo pipefail'; then
	fail 'build-sovereign-bundle.sh --help leaked set -euo pipefail'
fi
printf '%s\n' "$HELP_OUT" | grep -qF '<profile>-<mode>.tar.gz' || fail 'build-sovereign-bundle.sh --help missing -<mode> in default output'

# Missing or empty value flags must fail cleanly.
expect_rejection '--profile requires a non-empty value' bash "$BUNDLE_REPO/scripts/build-sovereign-bundle.sh" --profile
expect_rejection '--output requires a non-empty value' bash "$BUNDLE_REPO/scripts/build-sovereign-bundle.sh" --output ''
expect_rejection 'unknown argument: --bogus' bash "$BUNDLE_REPO/scripts/build-sovereign-bundle.sh" --bogus

# Run twice from caller-wd using relative paths and verify byte-identical output.
(
	cd "$BUNDLE_REPO/caller-wd"
	bash "$BUNDLE_REPO/scripts/build-sovereign-bundle.sh" \
		--profile local-edge \
		--mode hybrid \
		--models-dir ./models \
		--binary ./fake-ztd \
		--output ./out/bundle-1.tar.gz >/dev/null
	sleep 1
	bash "$BUNDLE_REPO/scripts/build-sovereign-bundle.sh" \
		--profile local-edge \
		--mode hybrid \
		--models-dir ./models \
		--binary ./fake-ztd \
		--output ./out/bundle-2.tar.gz >/dev/null
)
SHA1="$(sha256sum "$BUNDLE_REPO/caller-wd/out/bundle-1.tar.gz" | awk '{print $1}')"
SHA2="$(sha256sum "$BUNDLE_REPO/caller-wd/out/bundle-2.tar.gz" | awk '{print $1}')"
[ "$SHA1" = "$SHA2" ] || fail "sovereign bundle archive is not deterministic ($SHA1 != $SHA2)"
(cd "$BUNDLE_REPO/caller-wd/out" && sha256sum -c bundle-1.tar.gz.sha256 >/dev/null)

EXTRACT_DIR="$SCRATCH/bundle-extract"
mkdir -p "$EXTRACT_DIR"
tar -xzf "$BUNDLE_REPO/caller-wd/out/bundle-1.tar.gz" -C "$EXTRACT_DIR"
[ "$(jq -r .profile "$EXTRACT_DIR/bundle-manifest.json")" = "local-edge" ] || fail 'bundle-manifest.json missing profile'
[ "$(jq -r .mode "$EXTRACT_DIR/bundle-manifest.json")" = "hybrid" ] || fail 'bundle-manifest.json missing mode'
[ "$(jq -r '.artifacts[0].sha256' "$EXTRACT_DIR/bundle-manifest.json")" = "$MODEL_SHA" ] || fail 'bundle-manifest.json artifact sha mismatch'
(cd "$EXTRACT_DIR" && sha256sum -c SHA256SUMS >/dev/null)

# Tampered model file (same length, different byte) must fail closed on SHA-256 check.
printf '%s' "X${MODEL_BYTES:1}" > "$BUNDLE_REPO/caller-wd/models/fixture-arbiter-Q4_K_M.gguf"
expect_rejection 'SHA-256 mismatch' bash "$BUNDLE_REPO/scripts/build-sovereign-bundle.sh" \
	--profile local-edge --mode hybrid \
	--models-dir "$BUNDLE_REPO/caller-wd/models" \
	--binary "$BUNDLE_REPO/caller-wd/fake-ztd" \
	--output "$BUNDLE_REPO/caller-wd/out/bundle-bad.tar.gz"
echo 'PASS: build-sovereign-bundle.sh determinism, relative paths, manifest/SHA256SUMS, tamper rejection, and flag validation'
