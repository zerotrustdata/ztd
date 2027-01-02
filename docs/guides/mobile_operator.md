---
doc_id: mobile_operator
title: Mobile Operator Guide (Android)
audience: platform operators, mobile developers, and evaluators
status: current
version: v1.19.0
last_updated: 2026-12-29
owners:
  - docs/guides/mobile_operator.md
  - integrations/mobile/ztdmobile/
  - integrations/mobile/android/
  - Makefile
related:
  - docs/architecture/operator.md
  - docs/guides/connect_operator_to_gateway.md
  - docs/guides/build_operator.md
  - docs/guides/local_models.md
when_to_read: Building, enrolling, and qualifying the embeddable Go Operator (`integrations/mobile/ztdmobile`) and native Android Kotlin app (`integrations/mobile/android`) with `WORKSPACE_ONLY` data tools and on-device managed `llama.cpp` inference.
do_not_use_for:
  - Desktop or server Operator deployment (docs/guides/connect_operator_to_gateway.md)
  - Full Operator capability invariants and architecture (docs/architecture/operator.md)
  - Host ZTD Engine in-process inference setup (docs/guides/local_models.md)
---

# Mobile Operator Guide (Android)

Run a sovereign, outbound-only ztd Operator on an Android device that executes workspace-confined `data` tools and ztd's native managed `llamacpp` `inference` runtime for a remote ztd Gateway. Canonical architecture and invariants live in [Operator Architecture](../architecture/operator.md#mobile-operators-android) (`INV-OP-CAP-07`).

## Quick index

- [How the Mobile Operator Runs](#how-the-mobile-operator-runs)
- [Trust Boundary, Identity, and Limitations](#trust-boundary-identity-and-limitations)
- [Prerequisites](#prerequisites)
- [Build and Install](#build-and-install)
- [Enroll With a Remote Gateway](#enroll-with-a-remote-gateway)
- [Qualification Checklist](#qualification-checklist)
- [Links out](#links-out)

## How the Mobile Operator Runs

- **Same Go Operator core**: `integrations/mobile/ztdmobile/` embeds `services.ZtdoService` (`L4Warden`, `L5Actuator`, egress scrubbing, Local-First Events Store, Git file ledger, and `LlamaCppBackend` / `LlamaCppServer`) into `integrations/mobile/android/app/libs/ztdmobile.aar` (`libgojni.so`).
- **Native managed `llamacpp` inference**: The mobile Operator uses ztd's own managed `llamacpp` Inference Operator (`LlamaCppServer` + `LlamaCppBackend`). Because Android 10+ W^X permits executing native ELF binaries only from `applicationInfo.nativeLibraryDir`, `make mobile-android-llamacpp` cross-compiles `llama.cpp`'s `llama-server` and companion shared libraries (`libllama.so`, `libllama-common.so`, `libllama-server-impl.so`, `libggml*.so`, `libmtmd.so`, `libc++_shared.so`), strips them with NDK `llvm-strip`, and stages `libllama_server.so` into `integrations/mobile/android/app/src/main/jniLibs/<ABI>/`. At runtime, `LlamaCppServer` launches `libllama_server.so` on key-gated loopback `127.0.0.1` with `LD_LIBRARY_PATH` pinned to `nativeLibraryDir`. An external loopback endpoint mode is also available when a separate local `llama-server` is already running.
- **Governed workspace `data` execution**: Mobile Operators always register with `OperatorExecutionProfile = WORKSPACE_ONLY` (`INV-OP-CAP-07`). Both Gateway dispatch (HTTP 422 up front) and the executing Operator (L5 boundary) admit only workspace-confined file/audit tools and fail closed on `EXECUTE_BASH`, `OPERATOR_DEPLOY`, `PORT_CHECK`, `run_shell_command`, and host-admin native tools.

## Trust Boundary, Identity, and Limitations

- **Governance posture and ingress**: Every mutation and inference request arrives from the remote Gateway as a canonical `GovernanceEnvelope` over outbound-only TLS 1.3 mTLS WebSocket (`INV-OP-CONN-01`). The mobile Operator enforces the posture carried by each envelope (`doctrine`, `consensus`, `ratify`, or `notary`) identically to host Operators. Cleartext HTTP is blocked globally in `integrations/mobile/android/app/src/main/res/xml/network_security_config.xml` except `127.0.0.1` and `localhost` for the key-gated local `llama-server`, and both the Android UI and Go `ztdmobile` runtime enforce loopback-only endpoints for external `llama-server` mode.
- **Identity and key custody**: Enrollment requires a Gateway-minted one-time Device Link Key (`./ztd operator link-key`) and explicit owner approval (`./ztd auth enroll approve`). `DeviceIdentityStore` persists an app-scoped `device_id` (`android-<uuid>`) so distinct devices never collide on `system_fingerprint` (`INV-OP-FPR-01`). `AndroidKeystoreKeyring` wraps the 32-byte ZTD master encryption key with an `AndroidKeyStore` AES-256-GCM key (StrongBox preferred, TEE fallback) stored atomically as versioned ciphertext in `filesDir/keystore/master_key.enc`; cloud backup and device-to-device transfer are disabled (`android:allowBackup="false"`, `android:dataExtractionRules="@xml/data_extraction_rules"`), and Operator mTLS keys stay in process memory (`INV-OP-STOR-02`).
- **Directory separation (`INV-OP-STOR-03`, `INV-OP-STOR-04`)**:
  - `filesDir/runtime/.ztd/` holds the Local-First Events Store (`ztd.db`), Git file ledger, and sealed secrets (`RuntimeBaseDir`).
  - `filesDir/workspace/` holds user-imported files visible to governed workspace tools (`WorkDir`); `security.ConfinePathToWorkspace` rejects traversal, symlink escapes, and `.ztd/` access.
  - `filesDir/models/` holds local `.gguf` model weights outside `.ztd/`.
- **Explicit limitations**: Governance covers only files explicitly imported into `filesDir/workspace/` and actions traversing the ztd Gateway ingress; files outside the app workspace and client-side Android apps remain outside the governance boundary (`INV-BOUND-02`). Local SQLite and keystore integrity detects tampering inside the app boundary and does not protect against a rooted or OS-compromised Android device (`INV-OP-ACT-07`). Long on-device inference runs are bounded by device RAM and thermal throttling (monitored in `OperatorForegroundService`).

## Prerequisites

- Go 1.27.5+ (`go.mod` `INV-ENV-01`) with `gomobile` and `gobind` (`go install golang.org/x/mobile/cmd/gomobile@latest && go install golang.org/x/mobile/cmd/gobind@latest && gomobile init`; `golang.org/x/mobile/cmd/gobind` is recorded as a `tool` dependency in `go.mod`).
- JDK 17+ (`javac` required by `gomobile bind` and Gradle) and Gradle 8.11+.
- Android SDK (API 35, `platform-tools`, `platforms;android-35`, `build-tools;35.0.0`) and Android NDK (`ndk;27.2.12479018`).
- `cmake`, `ninja`, and a local `llama.cpp` checkout (`git clone --depth 1 https://github.com/ggml-org/llama.cpp.git "$HOME/.local/src/llama.cpp"`) for managed on-device `llama-server`.
- A remote ztd Gateway reachable from the mobile device (`./ztd gw start --listen-host 0.0.0.0`; inspect flags via `./ztd gw start --help`).

`scripts/build-android-aar.sh` and `scripts/build-android-llamacpp.sh` auto-detect `$HOME/Android/Sdk`, `$HOME/.local/opt/jdk-17`, and `$HOME/.local/src/llama.cpp` when `ANDROID_HOME`, `JAVA_HOME`, or `LLAMACPP_DIR` are unset, and `build-android-aar.sh` sets `GOFLAGS="-mod=readonly"` so `gomobile bind` resolves modules cleanly in this vendored repository.

## Build and Install

Run from the repository root:

```bash
# 1. Build the Go Operator AAR (integrations/mobile/android/app/libs/ztdmobile.aar)
make mobile-android-aar

# 2. Cross-compile and strip llama-server for arm64-v8a into integrations/mobile/android/app/src/main/jniLibs/arm64-v8a/
make mobile-android-llamacpp
```

Optional overrides:

```bash
# Include x86_64 alongside arm64 for Android Emulator testing
ANDROID_TARGETS=android/arm64,android/amd64 make mobile-android-aar

# Build llama-server from a custom checkout or with Vulkan GPU acceleration
LLAMACPP_DIR="$HOME/.local/src/llama.cpp" LLAMACPP_VULKAN=1 make mobile-android-llamacpp
```

Build the Android APK, run Kotlin JVM unit tests, and install to a USB-connected `arm64-v8a` device:

```bash
cd integrations/mobile/android
gradle --no-daemon :app:testDebugUnitTest :app:assembleDebug
adb install -r app/build/outputs/apk/debug/app-debug.apk
```

## Enroll With a Remote Gateway

1. Start the Gateway on a LAN or tunnel interface reachable from the mobile device (confirm flags with `./ztd gw start --help` and see [Connect Operator to Gateway](connect_operator_to_gateway.md)).
2. Mint a short-lived one-time Device Link Key on the Gateway host (confirm flags with `./ztd operator link-key --help`):

```bash
./ztd operator link-key
```

3. On the Android device, open **ZTD Operator**:
   - In the **Storage** tab, import one or more `.gguf` models into `filesDir/models/` and any files you want accessible in `filesDir/workspace/`.
   - In the **Connect** tab, enter the Gateway host (IP or hostname, no URL scheme), HTTPS port (`8443` default), the Device Link Key, optional pinned Gateway CA PEM, and capabilities (`Workspace Data`, `On-Device Inference` with `Managed libllama_server.so`).
   - Tap **Enroll & Start Operator**. `OperatorForegroundService` starts with a persistent notification.
4. Approve the pending Operator enrollment on the Gateway host (or in the Gateway Console; confirm flags with `./ztd auth enroll --help`):

```bash
./ztd auth enroll pending
./ztd auth enroll approve
```

5. Verify the Operator reports `active` in the **Dashboard** tab and appears in `./ztd operator list` with `execution_profile: WORKSPACE_ONLY`.

## Qualification Checklist

### Host Go Qualification (Real In-Process Gateway Fixture)

Run Tier 1 unit tests, Tier 2 real-Gateway integration tests, and `android/arm64` compilation check:

```bash
./ztd test unit --pkg ./integrations/mobile/ztdmobile
./ztd test integration --pkg ./integrations/mobile/ztdmobile
CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -tags netgo,osusergo -o /dev/null ./integrations/mobile/ztdmobile
```

### Real Android Device Qualification

1. **Governed workspace tools**: Dispatch `read_file`, `list_directory`, and `file_edit` targeting a file inside `filesDir/workspace/`; confirm `COMPLETED` signed L5 receipts and inspect edits in the **Storage** tab.
2. **Fail-closed shell and host refusal**: Dispatch `EXECUTE_BASH` (`./ztd operator run`) and `run_shell_command` against the mobile Operator session; confirm immediate Gateway HTTP 422 refusal (`ErrOperatorWorkspaceOnlyActionDenied`).
3. **Fail-closed workspace confinement**: Dispatch `read_file` targeting `../runtime/.ztd/data/ztd.db` or `/etc/hosts`; confirm a signed `FAILED` receipt with zero leaked content.
4. **On-device managed `llamacpp` inference**: Dispatch a governed inference request targeting the mobile Operator session and an imported GGUF model; confirm `libllama_server.so` serves the completion on key-gated `127.0.0.1` and L5 signs a `COMPLETED` receipt.
5. **Network handoff and local audit inspection**: Switch between Wi-Fi and cellular; confirm `OperatorForegroundService` transitions `reconnecting` to `active` and the **Audit** tab displays the local LFEA chain head and recent event metadata.

## Links out

- [Operator Architecture: Mobile Operators (Android)](../architecture/operator.md#mobile-operators-android) — Canonical `WORKSPACE_ONLY` invariants (`INV-OP-CAP-07`), directory isolation, and lifecycle model.
- [Connect Operator to Gateway](connect_operator_to_gateway.md) — Gateway listener requirements, Device Link Keys, and owner enrollment approval.
- [Build and Run an Operator](build_operator.md) — Host Operator build targets and capabilities.
- [Android Mobile Operator README](../../integrations/mobile/android/README.md) — Quick-start build instructions for the Android Gradle project.
