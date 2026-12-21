#!/usr/bin/env bash
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
#
# Builds ztd with the in-process inference engine (ztd engine serve): static
# llama.cpp libraries at a pinned commit, linked through cgo with
# -tags llamaengine. The default "make build" stays CGO_ENABLED=0.
#
# Optional environment variables:
#   LLAMACPP_DIR          llama.cpp checkout (default: .ztd/tmp/llama.cpp)
#   LLAMACPP_COMMIT       llama.cpp commit (default: pinned below)
#   LLAMACPP_CMAKE        extra CMake flags, e.g. "-DGGML_CUDA=ON" or "-DGGML_METAL=ON"
#   ENGINE_EXTRA_LDFLAGS  extra linker flags for GPU backends
#   OUT                   output binary (default: bin/ztd-engine-<os>-<arch>)
#   JOBS                  parallel build jobs (default: nproc or 4)

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

LLAMACPP_COMMIT="${LLAMACPP_COMMIT:-6a72ead8115d17ffe8d37bd32d49cd1135548f96}"
LLAMACPP_DIR="${LLAMACPP_DIR:-$ROOT_DIR/.ztd/tmp/llama.cpp}"
JOBS="${JOBS:-$(nproc 2>/dev/null || echo 4)}"
OUT="${OUT:-bin/ztd-engine-$(go env GOOS)-$(go env GOARCH)}"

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

BUILD_DIR="$LLAMACPP_DIR/build-ztd"
CMAKE_EXTRA=()
if [[ -n "${LLAMACPP_CMAKE:-}" ]]; then
  read -r -a CMAKE_EXTRA <<< "$LLAMACPP_CMAKE"
fi

cmake -S "$LLAMACPP_DIR" -B "$BUILD_DIR" \
  -DCMAKE_BUILD_TYPE=Release \
  -DBUILD_SHARED_LIBS=OFF \
  -DLLAMA_CURL=OFF \
  -DLLAMA_OPENSSL=OFF \
  -DLLAMA_BUILD_TESTS=OFF \
  -DLLAMA_BUILD_EXAMPLES=OFF \
  "${CMAKE_EXTRA[@]}"
cmake --build "$BUILD_DIR" -j "$JOBS" --target llama llama-common

export CGO_ENABLED=1
export CGO_CXXFLAGS="-I$LLAMACPP_DIR/include -I$LLAMACPP_DIR/ggml/include -I$LLAMACPP_DIR/common -I$LLAMACPP_DIR/vendor"
export CGO_LDFLAGS="-L$BUILD_DIR/src -L$BUILD_DIR/common -L$BUILD_DIR/ggml/src -L$BUILD_DIR/vendor/cpp-httplib ${ENGINE_EXTRA_LDFLAGS:-}"

mkdir -p "$(dirname "$OUT")"
go build -trimpath -tags llamaengine -o "$OUT" ./cmd/ztd
echo "built $OUT (llama.cpp $LLAMACPP_COMMIT)"
