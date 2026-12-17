#!/usr/bin/env bash
# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
#
# Cross-compiles llama.cpp's llama-server for Android using the Android NDK
# CMake toolchain and stages libllama_server.so (plus companion shared libraries)
# into mobile/android/app/src/main/jniLibs/<ANDROID_ABI>/ so Android 10+ W^X
# permits launching it from applicationInfo.nativeLibraryDir.
#
# Required:
#   LLAMACPP_DIR     Path to a local llama.cpp source checkout
#   ANDROID_NDK_HOME Path to Android NDK (or auto-detected under ANDROID_HOME/ndk)
#
# Optional:
#   ANDROID_ABI      Target ABI (default: arm64-v8a)
#   ANDROID_API      Minimum Android API level (default: 26)
#   LLAMACPP_VULKAN  Set to 1 to enable GGML Vulkan backend (default: 0)
#   BUILD_DIR        Out-of-tree CMake build dir (default: .ztd/tmp/llamacpp-android-<ABI>)
#   JNILIBS_DIR      Destination jniLibs dir (default: mobile/android/app/src/main/jniLibs/<ABI>)
#   JOBS             Parallel build jobs (default: nproc or 4)

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

ANDROID_ABI="${ANDROID_ABI:-arm64-v8a}"
ANDROID_API="${ANDROID_API:-26}"
LLAMACPP_VULKAN="${LLAMACPP_VULKAN:-0}"
BUILD_DIR="${BUILD_DIR:-$ROOT_DIR/.ztd/tmp/llamacpp-android-${ANDROID_ABI}}"
JNILIBS_DIR="${JNILIBS_DIR:-$ROOT_DIR/mobile/android/app/src/main/jniLibs/${ANDROID_ABI}}"
JOBS="${JOBS:-$(nproc 2>/dev/null || echo 4)}"

if [[ -z "${LLAMACPP_DIR:-}" && -f "$HOME/.local/src/llama.cpp/CMakeLists.txt" ]]; then
  LLAMACPP_DIR="$HOME/.local/src/llama.cpp"
fi
if [[ -z "${LLAMACPP_DIR:-}" || ! -f "$LLAMACPP_DIR/CMakeLists.txt" ]]; then
  echo "error: LLAMACPP_DIR must point to a local llama.cpp checkout containing CMakeLists.txt" >&2
  exit 1
fi

if ! command -v cmake >/dev/null 2>&1; then
  echo "error: cmake not found on PATH" >&2
  exit 1
fi

SDK_ROOT="${ANDROID_HOME:-${ANDROID_SDK_ROOT:-}}"
if [[ -z "$SDK_ROOT" && -d "$HOME/Android/Sdk" ]]; then
  SDK_ROOT="$HOME/Android/Sdk"
fi
if [[ -z "${ANDROID_NDK_HOME:-}" && -n "$SDK_ROOT" && -d "$SDK_ROOT/ndk" ]]; then
  LATEST_NDK="$(find "$SDK_ROOT/ndk" -mindepth 1 -maxdepth 1 -type d | sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1 || true)"
  if [[ -n "$LATEST_NDK" ]]; then
    export ANDROID_NDK_HOME="$LATEST_NDK"
  fi
fi

if [[ -z "${ANDROID_NDK_HOME:-}" || ! -f "$ANDROID_NDK_HOME/build/cmake/android.toolchain.cmake" ]]; then
  echo "error: ANDROID_NDK_HOME must point to an Android NDK with build/cmake/android.toolchain.cmake" >&2
  exit 1
fi

TOOLCHAIN="$ANDROID_NDK_HOME/build/cmake/android.toolchain.cmake"
CMAKE_ARGS=(
  -S "$LLAMACPP_DIR"
  -B "$BUILD_DIR"
  -DCMAKE_TOOLCHAIN_FILE="$TOOLCHAIN"
  -DANDROID_ABI="$ANDROID_ABI"
  -DANDROID_PLATFORM="android-${ANDROID_API}"
  -DANDROID_STL=c++_shared
  -DCMAKE_BUILD_TYPE=Release
  -DBUILD_SHARED_LIBS=ON
  -DLLAMA_BUILD_SERVER=ON
  -DLLAMA_BUILD_TESTS=OFF
  -DLLAMA_BUILD_EXAMPLES=OFF
  -DLLAMA_BUILD_TOOLS=ON
  -DLLAMA_CURL=OFF
  -DLLAMA_OPENSSL=OFF
  -DGGML_OPENMP=OFF
)

if [[ "$LLAMACPP_VULKAN" == "1" ]]; then
  GLSLC_BIN="$(find "$ANDROID_NDK_HOME/shader-tools" -maxdepth 2 -type f -name 'glslc' 2>/dev/null | head -n 1 || true)"
  if [[ -n "$GLSLC_BIN" ]]; then
    GLSLC_DIR="$(dirname "$GLSLC_BIN")"
    export PATH="${GLSLC_DIR}:${PATH}"
  fi
  CMAKE_ARGS+=(-DGGML_VULKAN=ON)
else
  CMAKE_ARGS+=(-DGGML_VULKAN=OFF)
fi

if command -v ninja >/dev/null 2>&1; then
  CMAKE_ARGS+=(-G Ninja)
fi

echo "Configuring llama.cpp for Android ($ANDROID_ABI, API $ANDROID_API, vulkan=$LLAMACPP_VULKAN)..."
cmake "${CMAKE_ARGS[@]}"

echo "Building llama-server..."
cmake --build "$BUILD_DIR" --target llama-server --parallel "$JOBS"

SERVER_BIN="$(find "$BUILD_DIR/bin" -maxdepth 2 -type f -name 'llama-server' | head -n 1 || true)"
if [[ -z "$SERVER_BIN" || ! -f "$SERVER_BIN" ]]; then
  echo "error: llama-server executable not found under $BUILD_DIR/bin" >&2
  exit 1
fi

mkdir -p "$JNILIBS_DIR"
# Remove stale shared libraries so toggling backends (e.g. Vulkan on -> off)
# never leaves unused .so files in the APK.
rm -f "$JNILIBS_DIR"/lib*.so "$JNILIBS_DIR"/SHA256SUMS
install -m 0755 "$SERVER_BIN" "$JNILIBS_DIR/libllama_server.so"

# Copy companion shared libraries produced by the llama.cpp build.
while IFS= read -r -d '' lib; do
  install -m 0755 "$lib" "$JNILIBS_DIR/$(basename "$lib")"
done < <(find "$BUILD_DIR/bin" "$BUILD_DIR/src" "$BUILD_DIR/ggml" \( -type f -o -type l \) -name 'lib*.so' -print0 2>/dev/null)

# Copy libc++_shared.so from the NDK sysroot for the target ABI.
case "$ANDROID_ABI" in
  arm64-v8a)   TRIPLE="aarch64-linux-android" ;;
  armeabi-v7a) TRIPLE="arm-linux-androideabi" ;;
  x86_64)      TRIPLE="x86_64-linux-android" ;;
  x86)         TRIPLE="i686-linux-android" ;;
  *)           TRIPLE="" ;;
esac
if [[ -n "$TRIPLE" ]]; then
  CXX_SHARED="$(find "$ANDROID_NDK_HOME/toolchains/llvm/prebuilt" -path "*/sysroot/usr/lib/${TRIPLE}/libc++_shared.so" | head -n 1 || true)"
  if [[ -n "$CXX_SHARED" && -f "$CXX_SHARED" ]]; then
    install -m 0755 "$CXX_SHARED" "$JNILIBS_DIR/libc++_shared.so"
  fi
fi

LLVM_STRIP="$(find "$ANDROID_NDK_HOME/toolchains/llvm/prebuilt" -maxdepth 4 \( -type f -o -type l \) -name 'llvm-strip' | head -n 1 || true)"
if [[ -n "$LLVM_STRIP" && -x "$LLVM_STRIP" ]]; then
  for lib in "$JNILIBS_DIR"/lib*.so; do
    if [[ "$(basename "$lib")" == "libllama_server.so" ]]; then
      "$LLVM_STRIP" --strip-all "$lib" || true
    else
      "$LLVM_STRIP" --strip-unneeded "$lib" || true
    fi
  done
fi

(
  cd "$JNILIBS_DIR"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum lib*.so > SHA256SUMS
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 lib*.so > SHA256SUMS
  fi
)

echo "Staged Android llama-server native libraries into $JNILIBS_DIR:"
ls -lh "$JNILIBS_DIR"
