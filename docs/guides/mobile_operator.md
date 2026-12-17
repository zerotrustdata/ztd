# Mobile Operator Guide (Android)

Run a sovereign, outbound-only ztd Operator on an Android device that executes workspace-confined `data` tools and on-device `llama.cpp` `inference` for a remote ztd Gateway. Canonical architecture and invariants live in [Operator Architecture](../architecture/operator.md).

## Trust Boundary and Security Model

- **Outbound-only mTLS (`INV-OP-CONN-01`)**: The Android app opens zero off-host listening ports. It dials the remote Gateway over TLS 1.3 mTLS WebSocket and exposes only an optional loopback (`127.0.0.1`), per-start key-gated `llama-server` router. Cleartext HTTP is disabled globally in `mobile/android/app/src/main/res/xml/network_security_config.xml` except `127.0.0.1` / `localhost`.
- **Hardware-backed key sealing (`INV-STOR-ENC-01`, `INV-OP-STOR-02`)**: `AndroidKeystoreKeyring` wraps the 32-byte ZTD master encryption key with an `AndroidKeyStore` AES-256-GCM key (StrongBox preferred, TEE fallback) and stores only versioned ciphertext in `filesDir/keystore/master_key.enc`. Cloud backup is disabled (`android:allowBackup="false"`). Operator mTLS private keys and certificates remain strictly in Go process memory.
- **`WORKSPACE_ONLY` execution profile (`INV-OP-CAP-07`)**: Mobile Operators register with `OperatorExecutionProfile = WORKSPACE_ONLY`. Both the Gateway (up-front HTTP 422 refusal) and the Operator (L5 boundary) admit only workspace-confined file/audit operations (`read_file`, `file_edit`, `list_directory`, `search_file`, `search_directory`, `file_history`, `file_diff`, `restore_file`, `fs_file_checksum`, `fs_file_match`, `fs_disk_usage`, `event_receipt_list`, `event_receipt_get`, and typed file/inference actions) and fail closed on `EXECUTE_BASH`, `OPERATOR_DEPLOY`, `PORT_CHECK`, `run_shell_command`, and host-admin tools.
- **Directory isolation (`INV-OP-STOR-03`, `INV-OP-STOR-04`)**:
  - `filesDir/runtime/.ztd/` holds the Local-First Events Store (`ztd.db`), Git file ledger, and sealed secrets (`RuntimeBaseDir`).
  - `filesDir/workspace/` holds user-imported files visible to governed workspace tools (`WorkDir`); `security.ConfinePathToWorkspace` blocks parent traversal, symlink escapes, and `.ztd/` access.
  - `filesDir/models/` holds local `.gguf` weights strictly outside `.ztd/`.
- **Device identity (`INV-OP-FPR-01`)**: `DeviceIdentityStore` persists a stable app-scoped `device_id` (`android-<uuid>`) so distinct phones whose OS reports `localhost` never collide on `system_fingerprint`.

## Prerequisites

- Go 1.27.5+ and `gomobile` (`go install golang.org/x/mobile/cmd/gomobile@latest && gomobile init`)
- Android SDK (API 35) and Android NDK (`ANDROID_HOME` and `ANDROID_NDK_HOME`)
- JDK 17+ and Gradle 8.11+ (or Android Studio)
- Optional (for managed on-device `llama.cpp` inference): local `llama.cpp` source checkout and `cmake`
- A reachable remote ztd Gateway listening on a non-loopback interface (`--listen-host 0.0.0.0`, see [Connect Operator to Gateway](connect_operator_to_gateway.md))

## Build Artifacts

Run these commands from the repository root:

```bash
# 1. Cross-compile mobile/ztdmobile into mobile/android/app/libs/ztdmobile.aar
make mobile-android-aar

# Optional: include x86_64 alongside arm64 for Android Emulator testing
ANDROID_TARGETS=android/arm64,android/amd64 make mobile-android-aar

# 2. Optional: cross-compile llama-server into mobile/android/app/src/main/jniLibs/arm64-v8a/
LLAMACPP_DIR=/path/to/llama.cpp make mobile-android-llamacpp

# Optional: enable Vulkan GPU acceleration on supported Android GPUs
LLAMACPP_DIR=/path/to/llama.cpp LLAMACPP_VULKAN=1 make mobile-android-llamacpp
```

Then build and install the Android APK from `mobile/android/`:

```bash
cd mobile/android
gradle :app:testDebugUnitTest :app:assembleDebug
```

## Enroll With a Remote Gateway

1. On the Gateway host, ensure the Gateway listens on a LAN or tunnel interface reachable from the mobile device (`./ztd gw start --listen-host 0.0.0.0 --posture <posture>`). Confirm flags with `./ztd gw start --help`.
2. Mint a single-use Device Link Key for the mobile device:

```bash
./ztd auth link-key create --max-uses 1
```

3. On the Android device, open **ZTD Operator**:
   - In the **Storage** tab, import one or more `.gguf` models (if enabling local inference) and any files you want accessible inside the governed workspace.
   - In the **Connect** tab, enter the Gateway host (IP or DNS name, no URL scheme), HTTPS port, Device Link Key, optional pinned Gateway CA PEM, and desired capabilities (`Workspace Data`, `On-Device Inference`).
   - Tap **Enroll & Start Operator**. The app starts `OperatorForegroundService` with a persistent status notification.
4. On the Gateway host (or in the Gateway Console), approve the pending Operator enrollment request:

```bash
./ztd auth enroll list
./ztd auth enroll approve <request-id>
```

5. Confirm the mobile Operator transitions to `active` in the **Dashboard** tab and appears in `./ztd operator list` with `execution_profile: WORKSPACE_ONLY`.

## Qualification Checklist

### Automated Go Core Qualification (Host Linux/macOS/Windows)

Before installing on hardware, run the Tier 1 and Tier 2 suites against the real in-process Gateway fixture:

```bash
./ztd test unit --pkg ./mobile/ztdmobile
./ztd test integration --pkg ./mobile/ztdmobile
CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -tags netgo,osusergo -o /dev/null ./mobile/ztdmobile
```

### Real Device End-to-End Qualification

1. **Governed workspace tools**: Dispatch `read_file`, `list_directory`, and `file_edit` targeting a file inside `filesDir/workspace/`; confirm `COMPLETED` signed L5 receipts and verify edits on-device in the **Storage** tab.
2. **Fail-closed shell & host refusal**: Dispatch `EXECUTE_BASH` (`ztd operator run`) and `run_shell_command` against the mobile Operator session; confirm immediate Gateway HTTP 422 refusal (`ErrOperatorWorkspaceOnlyActionDenied`).
3. **Fail-closed workspace confinement**: Dispatch `read_file` targeting `../runtime/.ztd/data/ztd.db` or `/etc/hosts`; confirm fail-closed `FAILED` receipt with zero leaked content.
4. **On-device `llama.cpp` inference**: Dispatch a governed inference request targeting the mobile Operator session and an imported GGUF model; verify the response and signed L5 receipt.
5. **Background & network resilience**: Switch the device from Wi-Fi to cellular (or toggle airplane mode briefly); confirm `OperatorForegroundService` remains alive, transitions `reconnecting` -> `active`, and records events in the **Audit** tab (`AuditSummaryJSON`).
