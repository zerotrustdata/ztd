#!/usr/bin/env bash
# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
#
# Cross-compiles mobile/ztdmobile into an Android AAR (ztdmobile.aar) using
# gomobile bind and writes a SHA-256 sidecar checksum.
#
# Environment overrides:
#   ANDROID_TARGETS  Comma-separated gomobile targets (default: android/arm64)
#   ANDROID_API      Minimum Android API level (default: 26)
#   OUT_AAR          Output AAR path (default: mobile/android/app/libs/ztdmobile.aar)
#   BUILD_TAGS       Go build tags (default: netgo,osusergo)

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

ANDROID_TARGETS="${ANDROID_TARGETS:-android/arm64}"
ANDROID_API="${ANDROID_API:-26}"
OUT_AAR="${OUT_AAR:-$ROOT_DIR/mobile/android/app/libs/ztdmobile.aar}"
BUILD_TAGS="${BUILD_TAGS:-netgo,osusergo}"

if ! command -v go >/dev/null 2>&1; then
  echo "error: go toolchain not found on PATH" >&2
  exit 1
fi

if ! command -v gomobile >/dev/null 2>&1; then
  echo "error: gomobile not found on PATH" >&2
  echo "install with: go install golang.org/x/mobile/cmd/gomobile@latest && gomobile init" >&2
  exit 1
fi

SDK_ROOT="${ANDROID_HOME:-${ANDROID_SDK_ROOT:-}}"
if [[ -z "$SDK_ROOT" && -d "$HOME/Android/Sdk" ]]; then
  SDK_ROOT="$HOME/Android/Sdk"
fi
if [[ -z "$SDK_ROOT" || ! -d "$SDK_ROOT" ]]; then
  echo "error: ANDROID_HOME (or ANDROID_SDK_ROOT) must point to an installed Android SDK" >&2
  exit 1
fi
export ANDROID_HOME="$SDK_ROOT"

if [[ -z "${JAVA_HOME:-}" && -x "$HOME/.local/opt/jdk-17/bin/javac" ]]; then
  export JAVA_HOME="$HOME/.local/opt/jdk-17"
  export PATH="$JAVA_HOME/bin:$PATH"
fi

if [[ -z "${ANDROID_NDK_HOME:-}" ]]; then
  if [[ -d "$SDK_ROOT/ndk" ]]; then
    LATEST_NDK="$(find "$SDK_ROOT/ndk" -mindepth 1 -maxdepth 1 -type d | sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1 || true)"
    if [[ -n "$LATEST_NDK" ]]; then
      export ANDROID_NDK_HOME="$LATEST_NDK"
    fi
  fi
fi

if [[ -z "${ANDROID_NDK_HOME:-}" || ! -d "$ANDROID_NDK_HOME" ]]; then
  echo "error: ANDROID_NDK_HOME not set and no NDK found under $SDK_ROOT/ndk" >&2
  exit 1
fi

mkdir -p "$(dirname "$OUT_AAR")"

echo "Building ztdmobile Android AAR..."
echo "  targets:     $ANDROID_TARGETS"
echo "  androidapi:  $ANDROID_API"
echo "  ndk:         $ANDROID_NDK_HOME"
echo "  output:      $OUT_AAR"

# gomobile internally runs `go list -m -json all`, which Go refuses under
# default -mod=vendor when a vendor/ directory exists.
case " ${GOFLAGS:-} " in
  *" -mod="*) ;;
  *) export GOFLAGS="${GOFLAGS:+$GOFLAGS }-mod=readonly" ;;
esac

gomobile bind \
  -v \
  -trimpath \
  -target="$ANDROID_TARGETS" \
  -androidapi="$ANDROID_API" \
  -tags="$BUILD_TAGS" \
  -ldflags="-s -w" \
  -o "$OUT_AAR" \
  ./mobile/ztdmobile

(
  cd "$(dirname "$OUT_AAR")"
  BASENAME="$(basename "$OUT_AAR")"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$BASENAME" > "${BASENAME}.sha256"
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$BASENAME" > "${BASENAME}.sha256"
  else
    echo "error: neither sha256sum nor shasum found on PATH" >&2
    exit 1
  fi
)

echo "Built $OUT_AAR and ${OUT_AAR}.sha256"
