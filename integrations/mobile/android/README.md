# ZTD Mobile Operator (Android)

Native Kotlin and Jetpack Compose Android host app embedding the sovereign outbound Go Operator (`integrations/mobile/ztdmobile` compiled as `ztdmobile.aar`) together with ztd's native managed `llamacpp` Inference Operator (`libllama_server.so`).

Canonical architecture, invariants (`INV-OP-CAP-07`), trust boundaries, enrollment, and qualification procedures live in [Operator Architecture](../../../docs/architecture/operator.md#mobile-operators-android) and [Mobile Operator Guide](../../../docs/guides/mobile_operator.md).

## Quick Build

Run from the repository root (requires Go 1.27.5+, `gomobile`/`gobind`, JDK 17+, Gradle 8.11+, Android SDK 35, Android NDK r27c, `cmake`, `ninja`, and a `llama.cpp` checkout at `$HOME/.local/src/llama.cpp` or `LLAMACPP_DIR`):

```bash
make mobile-android-aar
make mobile-android-llamacpp
cd integrations/mobile/android
gradle --no-daemon :app:testDebugUnitTest :app:assembleDebug
adb install -r app/build/outputs/apk/debug/app-debug.apk
```
