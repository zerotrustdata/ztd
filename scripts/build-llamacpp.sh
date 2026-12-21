#!/usr/bin/env bash
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
#
# Builds and caches the static llama.cpp libraries linked directly into the
# single ztd binary. Skips CMake when the cached build matches the pinned
# commit, CMake flags, and host OS/arch.
#
# Optional environment variables:
#   LLAMACPP_DIR     llama.cpp checkout (default: .ztd/tmp/llama.cpp)
#   LLAMACPP_COMMIT  llama.cpp commit (default: pinned below)
#   LLAMACPP_CMAKE   extra CMake flags, e.g. "-DGGML_CUDA=ON" or "-DGGML_METAL=ON"
#   JOBS             parallel build jobs (default: nproc or 4)

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

LLAMACPP_COMMIT="${LLAMACPP_COMMIT:-6a72ead8115d17ffe8d37bd32d49cd1135548f96}"
LLAMACPP_DIR="${LLAMACPP_DIR:-$ROOT_DIR/.ztd/tmp/llama.cpp}"
BUILD_DIR="$LLAMACPP_DIR/build-ztd"
STAMP_FILE="$BUILD_DIR/.ztd-stamp"
JOBS="${JOBS:-$(nproc 2>/dev/null || sysctl -n hw.ncpu 2>/dev/null || echo 4)}"

TARGET_ID="$(go env GOOS)/$(go env GOARCH)"
WANT_STAMP="${LLAMACPP_COMMIT}|${TARGET_ID}|openmp=off|${LLAMACPP_CMAKE:-}"

REQUIRED_ARCHIVES=(
  "$BUILD_DIR/common/libllama-common.a"
  "$BUILD_DIR/common/libllama-common-base.a"
  "$BUILD_DIR/vendor/cpp-httplib/libcpp-httplib.a"
  "$BUILD_DIR/src/libllama.a"
  "$BUILD_DIR/ggml/src/libggml.a"
  "$BUILD_DIR/ggml/src/libggml-cpu.a"
  "$BUILD_DIR/ggml/src/libggml-base.a"
)

cache_ready() {
  [[ -f "$STAMP_FILE" ]] || return 1
  [[ "$(cat "$STAMP_FILE")" == "$WANT_STAMP" ]] || return 1
  for a in "${REQUIRED_ARCHIVES[@]}"; do
    [[ -s "$a" ]] || return 1
  done
  return 0
}

if cache_ready; then
  exit 0
fi

echo "Building static llama.cpp libraries ($LLAMACPP_COMMIT, $TARGET_ID)..."
mkdir -p "$(dirname "$LLAMACPP_DIR")"
if [[ ! -f "$LLAMACPP_DIR/CMakeLists.txt" ]]; then
  git clone --filter=blob:none https://github.com/ggml-org/llama.cpp "$LLAMACPP_DIR"
fi
if ! git -C "$LLAMACPP_DIR" cat-file -e "${LLAMACPP_COMMIT}^{commit}" 2>/dev/null; then
  git -C "$LLAMACPP_DIR" fetch --quiet origin "$LLAMACPP_COMMIT"
fi
git -C "$LLAMACPP_DIR" checkout --quiet "$LLAMACPP_COMMIT"

ACTUAL_COMMIT="$(git -C "$LLAMACPP_DIR" rev-parse HEAD)"
if [[ "$ACTUAL_COMMIT" != "$LLAMACPP_COMMIT" ]]; then
  echo "error: expected llama.cpp commit $LLAMACPP_COMMIT, got $ACTUAL_COMMIT" >&2
  exit 1
fi

CMAKE_EXTRA=()
if [[ -n "${LLAMACPP_CMAKE:-}" ]]; then
  read -r -a CMAKE_EXTRA <<< "$LLAMACPP_CMAKE"
fi

# GGML_OPENMP=OFF avoids a dynamic libgomp dependency; shim.cpp already
# attaches ggml's native CPU threadpool (common_threadpools).
cmake -S "$LLAMACPP_DIR" -B "$BUILD_DIR" \
  -DCMAKE_BUILD_TYPE=Release \
  -DBUILD_SHARED_LIBS=OFF \
  -DGGML_OPENMP=OFF \
  -DLLAMA_CURL=OFF \
  -DLLAMA_OPENSSL=OFF \
  -DLLAMA_BUILD_TESTS=OFF \
  -DLLAMA_BUILD_EXAMPLES=OFF \
  "${CMAKE_EXTRA[@]}"
cmake --build "$BUILD_DIR" -j "$JOBS" --target llama llama-common

for a in "${REQUIRED_ARCHIVES[@]}"; do
  if [[ ! -s "$a" ]]; then
    echo "error: expected static archive missing: $a" >&2
    exit 1
  fi
done

printf '%s\n' "$WANT_STAMP" > "$STAMP_FILE"
echo "llama.cpp static libraries ready in $BUILD_DIR"
