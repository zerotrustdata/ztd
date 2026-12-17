# ZTD Mobile Operator (Android)

Native Kotlin + Jetpack Compose Android app embedding the sovereign outbound Go Operator (`mobile/ztdmobile`) with hardware-backed Android Keystore master-key sealing, strictly workspace-confined `data` tools (`WORKSPACE_ONLY` execution profile), and on-device `llama.cpp` inference.

## Prerequisites

- Go 1.27.5+ and `gomobile` (`go install golang.org/x/mobile/cmd/gomobile@latest && gomobile init`)
- Android SDK (API 35) and Android NDK (`ANDROID_HOME` and `ANDROID_NDK_HOME`)
- JDK 17+ and Gradle 8.11+ (or Android Studio)
- Optional (for managed on-device inference): local `llama.cpp` checkout + `cmake`

## Build Steps

Run from the repository root:

```bash
# 1. Build the Go Operator AAR into mobile/android/app/libs/ztdmobile.aar
make mobile-android-aar
# For emulator + device builds:
# ANDROID_TARGETS=android/arm64,android/amd64 make mobile-android-aar

# 2. (Optional) Cross-compile llama-server into mobile/android/app/src/main/jniLibs/arm64-v8a/
LLAMACPP_DIR=/path/to/llama.cpp make mobile-android-llamacpp
# Enable Vulkan GPU acceleration:
# LLAMACPP_DIR=/path/to/llama.cpp LLAMACPP_VULKAN=1 make mobile-android-llamacpp

# 3. Build & install the Android APK (or open mobile/android/ in Android Studio)
cd mobile/android
gradle :app:testDebugUnitTest :app:assembleDebug
```

## Security & Directory Layout

- `filesDir/keystore/master_key.enc`: 32-byte ZTD master key wrapped by an `AndroidKeyStore` AES-256-GCM key (StrongBox preferred, TEE fallback).
- `filesDir/runtime/.ztd/`: Local-First Events Architecture SQLite audit DB, Git file ledger, and sealed runtime secrets.
- `filesDir/workspace/`: Governed workspace directory; file tools cannot escape this root or access `.ztd/`.
- `filesDir/models/`: GGUF weights root (strictly outside `.ztd/` per `INV-OP-STOR-04`).
- Outbound-only mTLS to the remote ztd Gateway; cleartext HTTP is disabled globally except `127.0.0.1` for the key-gated loopback `llama-server`.
