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
#   ZTD_ENGINE_GPU   GPU backend: auto-detected GPU (metal/cuda/vulkan, else cpu), or explicit cpu|cuda|vulkan|metal
#   LLAMACPP_CMAKE   extra CMake flags, e.g. "-DGGML_CUDA=ON" or "-DGGML_METAL=ON"
#   JOBS             parallel build jobs (default: nproc or 4)

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

LLAMACPP_COMMIT="${LLAMACPP_COMMIT:-6a72ead8115d17ffe8d37bd32d49cd1135548f96}"
LLAMACPP_DIR="${LLAMACPP_DIR:-$ROOT_DIR/.ztd/tmp/llama.cpp}"
TARGET_OS="$(go env GOOS)"
TARGET_ID="${TARGET_OS}/$(go env GOARCH)"

if [[ -z "${ZTD_ENGINE_GPU:-}" || "${ZTD_ENGINE_GPU:-}" == "auto" ]]; then
  case "$TARGET_OS" in
    darwin)
      ZTD_ENGINE_GPU="metal"
      ;;
    linux)
      if command -v nvcc >/dev/null 2>&1 || [[ -x /usr/local/cuda/bin/nvcc ]]; then
        ZTD_ENGINE_GPU="cuda"
      elif command -v glslc >/dev/null 2>&1 && ldconfig -p 2>/dev/null | grep -q libvulkan.so; then
        ZTD_ENGINE_GPU="vulkan"
      else
        ZTD_ENGINE_GPU="cpu"
      fi
      ;;
    windows)
      if [[ -n "${VULKAN_SDK:-}" ]]; then
        ZTD_ENGINE_GPU="vulkan"
      else
        ZTD_ENGINE_GPU="cpu"
      fi
      ;;
    *)
      ZTD_ENGINE_GPU="cpu"
      ;;
  esac
fi

if [[ "$ZTD_ENGINE_GPU" == "cuda" ]] && ! command -v nvcc >/dev/null 2>&1 && [[ -x /usr/local/cuda/bin/nvcc ]]; then
  export PATH="/usr/local/cuda/bin:$PATH"
fi

BUILD_DIR="$LLAMACPP_DIR/build-ztd"
STAMP_FILE="$BUILD_DIR/.ztd-stamp"
JOBS="${JOBS:-$(nproc 2>/dev/null || sysctl -n hw.ncpu 2>/dev/null || echo 4)}"

WANT_STAMP="${LLAMACPP_COMMIT}|${TARGET_ID}|openmp=off|blas=off|gpu=${ZTD_ENGINE_GPU}|${LLAMACPP_CMAKE:-}"

REQUIRED_ARCHIVES=(
  "$BUILD_DIR/common/libllama-common.a"
  "$BUILD_DIR/common/libllama-common-base.a"
  "$BUILD_DIR/vendor/cpp-httplib/libcpp-httplib.a"
  "$BUILD_DIR/src/libllama.a"
  "$BUILD_DIR/ggml/src/libggml.a"
  "$BUILD_DIR/ggml/src/libggml-cpu.a"
  "$BUILD_DIR/ggml/src/libggml-base.a"
)

GPU_CMAKE=()
case "$ZTD_ENGINE_GPU" in
  cpu)
    GPU_CMAKE+=(-DGGML_METAL=OFF -DGGML_CUDA=OFF -DGGML_VULKAN=OFF)
    ;;
  cuda)
    GPU_CMAKE+=(-DGGML_METAL=OFF -DGGML_CUDA=ON -DGGML_CUDA_NCCL=OFF -DGGML_VULKAN=OFF)
    REQUIRED_ARCHIVES+=("$BUILD_DIR/ggml/src/ggml-cuda/libggml-cuda.a")
    ;;
  vulkan)
    GPU_CMAKE+=(-DGGML_METAL=OFF -DGGML_CUDA=OFF -DGGML_VULKAN=ON)
    REQUIRED_ARCHIVES+=(
      "$BUILD_DIR/ggml/src/ggml-vulkan/libggml-vulkan.a"
      "$BUILD_DIR/vk-shaderc/lib/Release/libshaderc_combined.a"
    )
    ;;
  metal)
    GPU_CMAKE+=(-DGGML_METAL=ON -DGGML_CUDA=OFF -DGGML_VULKAN=OFF)
    REQUIRED_ARCHIVES+=("$BUILD_DIR/ggml/src/ggml-metal/libggml-metal.a")
    ;;
  *)
    echo "error: unsupported ZTD_ENGINE_GPU='$ZTD_ENGINE_GPU' (expected cpu, cuda, vulkan, or metal)" >&2
    exit 1
    ;;
esac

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

echo "Building static llama.cpp libraries ($LLAMACPP_COMMIT, $TARGET_ID, gpu=$ZTD_ENGINE_GPU)..."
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

# On Windows, Go cgo links MinGW-w64 .a archives (not MSVC .lib). Select
# MinGW GCC automatically, place its bin directory ahead of Git's mingw64/bin
# so helper tools (vulkan-shaders-gen.exe) load the matching libstdc++-6.dll,
# expose Windows 10 APIs (CreateFile2 for cpp-httplib), and cap Release to -O2
# to avoid a GCC 16.2 RTL reload ICE on SPIRV-Tools-opt.
PLATFORM_CMAKE=()
CMAKE_BIN="$(command -v cmake)"
if [[ "$TARGET_OS" == "windows" ]]; then
  # Resolve official CMake (native Windows Schannel TLS) before prepending
  # MinGW's bin dir, because WinLibs ships its own cmake.exe built with GnuTLS
  # and no default CA bundle. If only WinLibs cmake is present, point it at
  # Git for Windows' Mozilla CA bundle when available.
  if [[ -x "/c/Program Files/CMake/bin/cmake.exe" ]]; then
    CMAKE_BIN="/c/Program Files/CMake/bin/cmake.exe"
  elif [[ -z "${CMAKE_TLS_CAINFO:-}" && -f "/mingw64/etc/ssl/certs/ca-bundle.crt" ]]; then
    CMAKE_TLS_CAINFO="$(cygpath -m /mingw64/etc/ssl/certs/ca-bundle.crt 2>/dev/null || echo /mingw64/etc/ssl/certs/ca-bundle.crt)"
    export CMAKE_TLS_CAINFO
  fi
  GCC_BIN="$(command -v gcc || true)"
  if [[ -n "$GCC_BIN" ]]; then
    GCC_DIR="$(dirname "$GCC_BIN")"
    export PATH="$GCC_DIR:$PATH"
  fi
  if [[ "$ZTD_ENGINE_GPU" == "vulkan" && -n "${VULKAN_SDK:-}" ]]; then
    VULKAN_BIN="$(cygpath -u "$VULKAN_SDK" 2>/dev/null || echo "$VULKAN_SDK")/Bin"
    if [[ -d "$VULKAN_BIN" ]]; then
      export PATH="$VULKAN_BIN:$PATH"
    fi
  fi
  if [[ -z "${CMAKE_GENERATOR:-}" ]]; then
    if command -v ninja >/dev/null 2>&1; then
      export CMAKE_GENERATOR="Ninja"
    else
      export CMAKE_GENERATOR="MinGW Makefiles"
    fi
  fi
  PLATFORM_CMAKE+=(
    -DCMAKE_C_COMPILER=gcc
    -DCMAKE_CXX_COMPILER=g++
    -DCMAKE_CXX_FLAGS=-D_WIN32_WINNT=0x0A00
    -DCMAKE_CXX_FLAGS_RELEASE=-O2
  )
fi

# Clean CMake cache when backend configuration changes so stale GPU flags do not linger.
if [[ -f "$BUILD_DIR/CMakeCache.txt" ]] && [[ ! -f "$STAMP_FILE" || "$(cat "$STAMP_FILE")" != "$WANT_STAMP" ]]; then
  rm -rf "$BUILD_DIR"
fi

# GGML_OPENMP=OFF avoids a dynamic libgomp dependency; shim.cpp already
# attaches ggml's native CPU threadpool (common_threadpools). GGML_BLAS=OFF
# prevents macOS CMake from enabling Apple BLAS (a separate libggml-blas.a
# archive not linked by cgo).
"$CMAKE_BIN" -S "$LLAMACPP_DIR" -B "$BUILD_DIR" \
  -DCMAKE_BUILD_TYPE=Release \
  -DBUILD_SHARED_LIBS=OFF \
  -DGGML_OPENMP=OFF \
  -DGGML_BLAS=OFF \
  -DLLAMA_CURL=OFF \
  -DLLAMA_OPENSSL=OFF \
  -DLLAMA_BUILD_TESTS=OFF \
  -DLLAMA_BUILD_EXAMPLES=OFF \
  ${PLATFORM_CMAKE[@]+"${PLATFORM_CMAKE[@]}"} \
  ${GPU_CMAKE[@]+"${GPU_CMAKE[@]}"} \
  ${CMAKE_EXTRA[@]+"${CMAKE_EXTRA[@]}"}
"$CMAKE_BIN" --build "$BUILD_DIR" -j "$JOBS" --target llama llama-common

# ggml/CMakeLists.txt clears CMAKE_STATIC_LIBRARY_PREFIX on WIN32, producing
# ggml.a, ggml-cpu.a, ggml-base.a, ggml-vulkan.a, and shaderc_combined.a
# without a "lib" prefix. MinGW ld (and Go cgo's -l flag allowlist) expect
# lib<name>.a, so mirror each unprefixed ggml archive to lib<name>.a.
if [[ "$TARGET_OS" == "windows" ]]; then
  for a in "${REQUIRED_ARCHIVES[@]}"; do
    base="$(basename "$a")"
    if [[ ! -s "$a" && "$base" == lib*.a ]]; then
      unprefixed="$(dirname "$a")/${base#lib}"
      if [[ -s "$unprefixed" ]]; then
        cp -f "$unprefixed" "$a"
      fi
    fi
  done
fi

for a in "${REQUIRED_ARCHIVES[@]}"; do
  if [[ ! -s "$a" ]]; then
    echo "error: expected static archive missing: $a" >&2
    exit 1
  fi
done

printf '%s\n' "$WANT_STAMP" > "$STAMP_FILE"
echo "llama.cpp static libraries ready in $BUILD_DIR"
