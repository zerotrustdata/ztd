---
doc_id: troubleshooting
title: Troubleshooting Guide
audience: maintainers and coding agents
status: current
version: v1.19.0
last_updated: 2026-12-29
owners:
  - internal/cli/cmd/
  - internal/services/logging/
  - internal/services/gateway/
  - internal/services/auth/
  - internal/services/vault/
related:
  - docs/devs/devs.md
  - docs/devs/codemap.md
  - docs/devs/tests.md
  - docs/devs/docs.md
  - docs/devs/release_process.md
when_to_read: Diagnosing development, build, test, gateway startup, authentication, enrollment, or runtime errors.
do_not_use_for:
  - Platform coding standards and invariants (docs/devs/devs.md)
  - Full documentation catalog and writing rules (docs/devs/docs.md)
  - Release execution and compliance bundles (docs/devs/release_process.md)
  - Package and runtime ownership maps (docs/devs/codemap.md)
  - Test tiers and test execution (docs/devs/tests.md)
---

# Troubleshooting Guide

## Purpose

Diagnose and resolve common contributor setup, build, test, Gateway startup, authentication, vault, governance, and deployment failures across the ztd platform.

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
  - [Environment and binary (`INV-TROUBLE-ENV`)](#environment-and-binary-inv-trouble-env)
  - [Gateway startup and vault (`INV-TROUBLE-GW`)](#gateway-startup-and-vault-inv-trouble-gw)
  - [Authentication and trust (`INV-TROUBLE-AUTH`)](#authentication-and-trust-inv-trouble-auth)
  - [Operator connectivity and governance (`INV-TROUBLE-OP`)](#operator-connectivity-and-governance-inv-trouble-op)
- [Owned surfaces](#owned-surfaces)
- [Procedures](#procedures)
  - [Basic Health and Toolchain Triage](#basic-health-and-toolchain-triage)
  - [Build and Generation Triage](#build-and-generation-triage)
  - [Gateway Process Diagnosis](#gateway-process-diagnosis)
  - [Gateway CPU and Memory Profiling](#gateway-cpu-and-memory-profiling)
  - [Vault Validation and Key Recovery](#vault-validation-and-key-recovery)
  - [WSL Ollama Reachability](#wsl-ollama-reachability)
  - [Embedded Inference Startup Failures](#embedded-inference-startup-failures)
  - [Public Mirror Startup Verification (HTTP 503)](#public-mirror-startup-verification-http-503)
  - [Feed Drift](#feed-drift)
  - [Bucket Publication](#bucket-publication)
  - [Model Not Found in a Rollout](#model-not-found-in-a-rollout)
  - [Inference Context Overflow](#inference-context-overflow)
  - [Rollout Failure Classes and Record Repair](#rollout-failure-classes-and-record-repair)
  - [CLI Authentication and Session Recovery](#cli-authentication-and-session-recovery)
  - [Operator Connectivity and Enrollment Triage](#operator-connectivity-and-enrollment-triage)
  - [Governance Pipeline Diagnosis](#governance-pipeline-diagnosis)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

Ids are stable. Append the next free number in a topic. Do not renumber.

### Environment and binary (`INV-TROUBLE-ENV`)

| ID | Rule |
| :--- | :--- |
| INV-TROUBLE-ENV-01 | CLI commands MUST be run from the checkout root. Running from a subdirectory resolves a different `.ztd/` runtime tree. |
| INV-TROUBLE-ENV-02 | The Go toolchain MUST satisfy the `go` directive in `go.mod` (Go 1.27.5). |
| INV-TROUBLE-ENV-03 | A newly built binary MUST be produced with `make build`, which compiles `cmd/ztd` and places the runnable executable at `./ztd`. |
| INV-TROUBLE-ENV-04 | The root command loads `.env` from the working directory (`config.LoadEnvFile`) after its pre-run gates pass, so a refused command never sees it. When commands fail with an `.env` error, fix the file rather than the command: on Linux and macOS it MUST be a regular file owned by the user or root with mode `0600` or `0400` (`ErrEnvFileInvalid`, fix with `chmod 600 .env`), and every line MUST be `KEY=VALUE` (`ErrEnvFileMalformed`) naming a `secret` or `user_endpoint` key from `protocol/constants/env_vars.json` (`ErrEnvFileUnknownKey`). Platform configuration MUST go in command flags, never `.env`. |

### Gateway startup and vault (`INV-TROUBLE-GW`)

| ID | Rule |
| :--- | :--- |
| INV-TROUBLE-GW-01 | The Gateway requires an unlocked vault during startup. On first initialization, `.ztd/vault/vault.header` and the sealed key `.ztd/secrets/vault_key` are generated. Lost vault keys make data unrecoverable; MUST NOT overwrite or delete vault keys without explicit data disposal intent. |
| INV-TROUBLE-GW-02 | `gw restart` reads the launch profile at `.ztd/pids/operator-launch-profile.json`. If missing or invalid, `gw restart` fails closed; run `gw start` with the intended flags to write a new launch profile. |
| INV-TROUBLE-GW-03 | `gw clean` and `gw reset` are destructive commands that move the local `.ztd/` runtime tree aside to `.ztd-<MMDDHHMM>`; `gw reset` then starts a new Gateway without it. MUST NOT use either command to repair retained state. `make clean` removes build artifacts, harness and test temp directories, and the Go build cache; it does not reset Gateway runtime state. |
| INV-TROUBLE-GW-04 | `gw start` against a running Gateway succeeds only when every explicitly set startup flag (`--capabilities`, `--posture`, `--listen-host`, `--https-port`, `--model-storage-root`, `--model-storage-format`, `--inference-ollama-endpoint` or `ZTD_OLLAMA_ENDPOINT` when llama.cpp is not selected, `--inference-llamacpp-endpoint`, `--inference-llamacpp-model-root`, `--inference-llamacpp-managed`, `--inference-engine`, `--inference-llamacpp-server-bin`, `--inference-llamacpp-port`, `--inference-llamacpp-ctx-size`, `--inference-llamacpp-gpu-layers`, `--inference-llamacpp-parallel`, `--inference-llamacpp-device`, `--inference-llamacpp-models-max`, `--eval-explorer`, `--public-spectator`, `--public-base-url`, `--cors-origin`, `--passkey-rp-id`, `--passkey-rp-name`, `--passkey-rp-origin`, and `--pprof-listen`) matches the running launch profile. Otherwise it prints the differences and fails with `ErrGatewayAlreadyRunning`; stop the Gateway (`./ztd gw stop` or `make down`), then rerun the start command. Runtime state in `.ztd/` is kept. |
| INV-TROUBLE-GW-05 | On macOS a rebuilt or upgraded `ztd` MUST be approved once for the `ztd-platform` Keychain item. While the dialog is open the Gateway logs `[Keystore] Waiting for approval to read the master key from the OS key store`, and a background `gw start` prints the remedy and allows five minutes for approval in addition to its startup budget. The dialog wants the Mac login password, not a ztd account. Approve it and choose **Always Allow**. The dialog needs a GUI session. If approval or subsequent startup does not complete within that allowance, the start fails and includes the latest child diagnostic. |
| INV-TROUBLE-GW-06 | `gw start --pprof-listen` accepts only `localhost` or a loopback IP (`ErrProfilingListenAddress`); profiles expose command lines, heap contents, and goroutine stacks. Profiling is off when the flag is unset, and it is a startup flag covered by `INV-TROUBLE-GW-04`. |
| INV-TROUBLE-GW-07 | The public spectator mirror verifies `.ztd/public-mirror/mirror.db` and its proof files in parallel on every open via `PublicSpectatorRuntime.StartAsync`. While verification runs (`state: "verifying"`), spectator and Explorer endpoints fail closed with HTTP `503` and `Retry-After: 5`; a tampered or truncated store transitions to `state: "failed"` with `ErrPublicFeedMirrorStoreCorrupt`, keeps spectator endpoints failing closed with HTTP `503`, and MUST NOT be hand-edited back into shape. Restore `.ztd/public-mirror/` from backup. |
| INV-TROUBLE-GW-08 | The first `gw start` or `operator start` that creates a master key prints a recovery key once and stores it only after the operator retypes it. A start with no terminal fails with `ErrKeyStoreRecoveryRequired` unless `--accept-unrecoverable` is set. Losing the recovery key and the OS key store makes that runtime unrecoverable. `gw recover` and `operator recover` install a saved key and refuse to replace a different readable one. An ssh-agent seal whose sealing key is not loaded (`ErrKeyStoreSSHAgentKeyMissing`) is installed the same way; `gw start` names `gw recover` for that failure. `gw clean` and `gw reset` MUST NOT be used to repair a lost master key. |

Managed startup failures include the latest bounded child diagnostic from the current attempt and the full log location. Verification progress records preserve their stage, counts, and elapsed time in timeout diagnostics. See [Durable Mirror Store, Async Startup, and Multi-Core Verification](../architecture/public_spectator.md#durable-mirror-store-async-startup-and-multi-core-verification) for verification budgets and readiness behavior.

`gw restart` restores configuration using the current executable; it does not restore an earlier binary. If startup fails with the same certificate configuration, restart returns the failure without repeating the identical launch. If identity detection changed the certificate configuration, it can attempt to restore the previous configuration. A profile-write failure after a healthy start still stops the untracked process and attempts configuration restoration. The previous launch profile remains available after a failed restart.

### Authentication and trust (`INV-TROUBLE-AUTH`)

| ID | Rule |
| :--- | :--- |
| INV-TROUBLE-AUTH-01 | The canonical trust bundle path is `.ztd/pki/trust/ztdg-ca-bundle.pem`. Tests and tools MUST NOT use non-canonical bundle paths or mutate host PKI to fix test failures. |
| INV-TROUBLE-AUTH-02 | CLI sessions and certificates expire in 7 days; web sessions expire in 24 hours. Gateway client commands renew the CLI certificate in place at two-thirds of its lifetime, including during long-running commands, while the identity is valid and the Gateway is reachable. Local lifecycle and tooling commands, and `logout --local-only`, do not renew it. When a CLI certificate is valid but session expired, run `ztd auth refresh` rather than re-enrolling. A CLI certificate expired for at most 7 days is reinstated automatically by the next Gateway client command, by proof of possession of its keystore-sealed key, with no human approval. One expired longer (`CLI certificate expired`) is recovered with `ztd auth enroll user`. |
| INV-TROUBLE-AUTH-03 | Headless enrollment (`ztd login`, `ztd login cli`, alias `ztd login headless`, or `ztd auth enroll user --headless`) skips OS trust and passkey ceremony, producing an mTLS-capable CLI identity that does not support web Console sessions. |
| INV-TROUBLE-AUTH-04 | `ztd logout` ends every web and CLI session of the user on every machine and revokes their CLI certificates. A machine that was logged in elsewhere reports its certificate revoked, and `ztd auth refresh` cannot recover it. Run `ztd logout --local-only` to discard the stale local credentials, then `ztd login`. |

### Operator connectivity and governance (`INV-TROUBLE-OP`)

| ID | Rule |
| :--- | :--- |
| INV-TROUBLE-OP-01 | Outbound Operators connect strictly outbound over mTLS to the Gateway and expose NO inbound listening ports. Their pub/sub command channel is named `cmd:<operator_id>:<operator_session_id>` (Agent to Operator); it is a channel name, not a network address. To diagnose an unreachable Operator, check Gateway mTLS port reachability, local CA bundle integrity, and platform enrollment approval status. |
| INV-TROUBLE-OP-02 | Governance rejections at L1, L2, L3, or L4 fail closed. Diagnostic investigations MUST inspect error codes in event receipts (`ztd audit event-receipts`, `ztd audit events`, and `ztd audit votes --tx` for an L2 quorum rejection) and state roots before altering configuration or attempting re-execution. |
| INV-TROUBLE-OP-03 | `ztd operator start` and `ztd operator reset-identity` refuse a working directory whose runtime tree holds the Gateway root CA (`constants.GatewayRuntimeMarker`); `operator start` fails with `ErrOperatorGatewayRuntime`. Each executing runtime owns its own Local-First Events Store and state root, so an outbound Operator on the Gateway host MUST run with `--working-dir` set to a separate directory. |

## Owned surfaces

| Claim | Path | Verify |
| :--- | :--- | :--- |
| Go version requirement | `go.mod` | `go 1.27.5` |
| Platform build target | `Makefile`, `cmd/ztd` | `make build` |
| Gateway launch profile | `internal/cli/serve/launch_profile.go` | `.ztd/pids/operator-launch-profile.json` |
| Vault key path | `internal/constants/paths.go` | `SecretsDirname`/`SecretsFileVaultKey` (`secrets/vault_key`) |
| CA trust bundle | `internal/constants/paths.go` | `PkiDirname`/`PkiSubdirTrust`/`PkiFileGatewayBundle` (`pki/trust/ztdg-ca-bundle.pem`) |
| CLI session credentials | `internal/cli/config/config.go`, `internal/cli/auth/cli_key_store.go`, `internal/constants/paths.go` | `CredentialsFilename`, `CliCertFilename` (`.ztd/credentials`, `.ztd/cli.crt`) plus OS keyring / in-memory CLI session agent (or `.ztd/secrets/.cli_identity.sealed` with `--persist-cli-key`) |
| Operator enrollment identity files | `internal/cli/identityreset/reset.go` | `ztd operator reset-identity --help` |

## Procedures

### Basic Health and Toolchain Triage

```bash
pwd
ls README.md ztd Makefile VERSION
./ztd version
go version
```

### Build and Generation Triage

```bash
# Rebuild the root CLI binary
make build
chmod +x ztd

# Validate prerequisites for protocol regeneration
command -v go    # buf is installed by make proto-generate
command -v npm   # protocol/node bindings
make proto-generate
```

When building the native in-process engine on Windows (`ZTD_ENGINE=1`), Go `cgo` requires MinGW-w64 `gcc`/`g++` on `PATH` (for example WinLibs or MSYS2 UCRT64); `scripts/build-llamacpp.sh` automatically selects MinGW (`Ninja` or `MinGW Makefiles`) and prioritizes MinGW's directory ahead of Git's `mingw64/bin` so build helpers load matching `libstdc++-6.dll`. Under `ZTD_ENGINE_GPU=vulkan`, `Could NOT find Vulkan` means the LunarG Vulkan SDK (`VULKAN_SDK`) is not installed or not loaded into the active PowerShell session. See [Windows Native build instructions](../architecture/engine.md#windows-native-powershell-with-mingw-w64-and-vulkan-sdk).

### Gateway Process Diagnosis

```bash
# Check running Gateway status and logs
./ztd gw status
./ztd gw logs

# Run in the foreground with debug logging
./ztd gw stop
./ztd gw start --follow --log debug
```

`./ztd gw logs` prints `.ztd/logs/ztd.log`, the current file only. The Gateway rotates it by size ([internal/services/logging/log_rotation.go](../../internal/services/logging/log_rotation.go)). When a record would take the file past `constants.ZtdLogMaxBytes` (50 MiB), its content is copied into `ztd.log.1`, older backups shift up to `ztd.log.5` (`constants.ZtdLogMaxBackups`), the oldest is removed, and `ztd.log` is truncated in place, so a background Gateway's inherited stdout and stderr keep writing to the current file. Read earlier records from the backups. `./ztd gw logs --follow` continues from the start of the file after a rotation, and records written between its last read and the truncation are only in `ztd.log.1`. `./ztd gw start` also rotates `ztd.log` before it launches a background Gateway when the file is within `constants.ZtdLogStartHeadroomBytes` (4 MiB) of the threshold.

`./ztd gw status` prints a `Consensus` row that describes the bound L2 consensus and the posture the Gateway reports. Start the Gateway and each Operator against a new runtime root rather than one left by an earlier release: an existing `.ztd/data/ztd.db` is not migrated, because the `CREATE TABLE` statements are the whole schema (`INV-STOR-SCHEMA-01` in [Developer Guidelines](devs.md)).

### Gateway CPU and Memory Profiling

```bash
# Start the Gateway with the loopback pprof listener (mutex and block sampling are enabled with it)
./ztd gw stop
./ztd gw start --pprof-listen 127.0.0.1:6060   # plus your usual flags

# CPU: 30 s sample, interactive flame graph
go tool pprof -http=127.0.0.1:7070 'http://127.0.0.1:6060/debug/pprof/profile?seconds=30'

# Memory: live heap (inuse_space) and allocation churn (alloc_space)
go tool pprof -http=127.0.0.1:7071 http://127.0.0.1:6060/debug/pprof/heap
go tool pprof -sample_index=alloc_space -top http://127.0.0.1:6060/debug/pprof/allocs

# Goroutine leaks, lock contention, blocking
curl -s 'http://127.0.0.1:6060/debug/pprof/goroutine?debug=1' | head -60
go tool pprof -top http://127.0.0.1:6060/debug/pprof/mutex
go tool pprof -top http://127.0.0.1:6060/debug/pprof/block

# Scheduler/GC execution trace
mkdir -p .ztd/tmp/pprof
curl -so .ztd/tmp/pprof/gw.trace 'http://127.0.0.1:6060/debug/pprof/trace?seconds=5'
go tool trace .ztd/tmp/pprof/gw.trace
```

### Vault Validation and Key Recovery

```bash
# Validate existing vault header with stored vault key
./ztd vault unlock

# On Linux, rerun the original start command with your intended flags.
# An existing SSH seal is checked before a process is launched.
./ztd gw start
```

When the original sealing key is missing, `gw start`, `gw restart`, `operator start`, and any other CLI command that hits a locked ssh-agent seal (`eval`, `login`, `vault`, `audit`, `public`, `mcp`, etc.) print its SHA-256 fingerprint, the matching local key path when found, and exact copy-and-paste commands. Copy those commands into the same terminal. They include `ssh-add -t 24h` for that specific key, `eval "$(ssh-agent -s)"` if a new agent is needed, and a retry command preserving the invoked subcommand, explicit flags, and positional arguments. In a terminal, a reachable current agent can be loaded after a default-no confirmation; OpenSSH asks for the SSH key's passphrase, then ztd verifies that the existing seal decrypts before continuing (or retrying the command once). `--quiet` still shows recovery instructions. A restart that cannot unlock leaves the running Gateway alone.

If the key is not found under `~/.ssh`, compare public fingerprints:

```bash
ssh-add -l
for ztd_pub in "$HOME"/.ssh/*.pub; do
    [ -f "$ztd_pub" ] && ssh-keygen -lf "$ztd_pub"
done
```

Restore the original key pair or reconnect with agent forwarding from the machine holding that key. A newly generated SSH key cannot open an existing vault. Do not delete the seal or run `gw clean` or `gw reset` to repair retained data. The recovery flow and key lifetime are described in [Master Key and Keyring Providers](../architecture/encryption.md#master-key-and-keyring-providers).

If the OS key store itself is gone and you saved the recovery key printed at first start, install it from a terminal. The key is not echoed into the log:

```bash
./ztd gw recover
./ztd operator recover
```

Pass `--working-dir` when the operator runtime is not the current directory.

A key that does not open the sealed secrets is rejected and nothing is stored. A key store that already holds a different master key is left as it is. See [Recovery key](../architecture/encryption.md#recovery-key).

### WSL Ollama Reachability

The Gateway does not probe Ollama at startup. When an inference call from WSL fails with `inference: backend unavailable` (`constants.ErrInferenceBackendUnavailable`), check the configured Ollama endpoint. A nonloopback endpoint can be an intentionally remote provider; its address does not establish that it is the Windows host, that its address changes on restart, or how the provider binds its listener. Keep an intentional remote endpoint and restrict API access.

For Ollama on the same Windows host, Windows 11 22H2 or newer supports WSL mirrored networking so WSL can reach Windows loopback. Quit Ollama from the Windows tray. In PowerShell, set its user environment and open the WSL configuration:

```powershell
[Environment]::SetEnvironmentVariable('OLLAMA_HOST', '127.0.0.1:11434', 'User')
notepad "$env:USERPROFILE\.wslconfig"
```

Merge these settings into that file, preserving other settings:

```ini
[wsl2]
networkingMode=mirrored
```

Save, then run this in PowerShell. It stops all WSL sessions, including any running ztd Gateway:

```powershell
wsl --shutdown
```

Start Ollama again from the Windows Start menu and reopen WSL. Verify the API, then restart the Gateway with your intended flags and an explicit loopback endpoint; for example:

```bash
curl --fail --show-error http://127.0.0.1:11434/api/version
./ztd gw start --listen-host=0.0.0.0 --public-spectator --capabilities inference,data --posture consensus --inference-ollama-endpoint http://127.0.0.1:11434
```

The explicit endpoint overrides a remote `ZTD_OLLAMA_ENDPOINT` in `.env`; it does not edit that file. Alternatively, run Ollama inside WSL bound to loopback. See [Microsoft's WSL networking documentation](https://learn.microsoft.com/windows/wsl/networking) and [Ollama's FAQ](https://docs.ollama.com/faq).

### Embedded Inference Startup Failures

`ztd gw start` validates embedded inference flags in `config.LoadGateway` (`internal/config/config.go`). In background mode, the child process prints diagnostics into `.ztd/logs/ztd.log` and `gw start` surfaces the latest failure line with `ErrProcessStartFailed`.

| Sentinel | Cause | Action |
| :--- | :--- | :--- |
| `ErrInferenceProviderConflict` | More than one local provider selector was passed (`--inference-ollama-endpoint`, `--inference-llamacpp-endpoint`, `--inference-llamacpp-managed`, `--inference-engine`). | Select exactly one local engine or provider. When using `.env`, `ZTD_OLLAMA_ENDPOINT` does not conflict because it is ignored when `--inference-engine` or a llama.cpp selector is set; remove any explicit `--inference-ollama-endpoint`. |
| `ErrInferenceLlamaCppManagedRequiresInference` | `--inference-llamacpp-managed` was passed without `inference` in `--capabilities`. | Include `inference` in `--capabilities` (for example `--capabilities data,inference`). |
| `ErrInferenceEngineRequiresInference` | `--inference-engine` was passed without `inference` in `--capabilities`. | Include `inference` in `--capabilities` (for example `--capabilities data,inference`). |
| `ErrInferenceEngineNotBuilt` | `--inference-engine` or `ztd engine serve` was invoked on a binary compiled without `-tags llamaengine` (for example a cross-compiled target or `ZTD_ENGINE=0`). | Rebuild natively on the target host with `make build-go ZTD_ENGINE=1` (add `ZTD_ENGINE_GPU=cuda`, `vulkan`, or `metal` for GPU offload), or use `--inference-llamacpp-managed` with an external `llama-server`. |
| `ErrInferenceLlamaCppManagedFlagRequired` | `--inference-llamacpp-server-bin` or `--inference-llamacpp-port` was passed without `--inference-llamacpp-managed`, or a llama.cpp tuning flag was passed without `--inference-llamacpp-managed` or `--inference-engine`. | Pass `--inference-llamacpp-managed` for router-only flags, or pair tuning flags with `--inference-llamacpp-managed` or `--inference-engine` and `--inference-llamacpp-model-root`. |
| `ErrInferenceLlamaCppModelRootRequired` | `--inference-llamacpp-endpoint`, `--inference-llamacpp-managed`, or `--inference-engine` was passed with `inference` capability without `--inference-llamacpp-model-root`. | Pass `--inference-llamacpp-model-root <dir>` naming the GGUF models directory. |
| `ErrInferenceLlamaCppServerBinNotFound` | `llama-server` was not found on `PATH` or `--inference-llamacpp-server-bin` is missing, a directory, or non-executable. | Install `llama.cpp` on `PATH` or pass `--inference-llamacpp-server-bin <path>`. |
| `ErrInferenceLlamaCppPortInvalid` | `--inference-llamacpp-port` is outside `1..65535` or collides with the Gateway HTTP/HTTPS ports or auxiliary listeners (`8081`, `8082`, `5173`, `6060`). | Choose a free loopback port (default `11480`). |
| `ErrInferenceLlamaCppKeepAliveInvalid` | `--inference-keep-alive` on a llama.cpp provider was set to a value other than `-1` or `0`. | Omit `--inference-keep-alive` (defaults to `-1`) or pass `0`. |

### Public Mirror Startup Verification (HTTP 503)

`GatewayModeService.Start` starts the public spectator runtime asynchronously (`PublicSpectatorRuntime.StartAsync` in `internal/services/gateway/public_spectator_runtime.go`), binding the private ingest (`127.0.0.1:8081`), public mirror (`127.0.0.1:8082`), and Evaluation Explorer (`127.0.0.1:5173`) listeners immediately while verifying `.ztd/public-mirror/mirror.db` and proof artifacts in parallel across `publicMirrorVerifyWorkers`. This prevents large mirror stores from blocking Gateway `/api/v1/health` or Operator mTLS availability.

While verification runs, every bound spectator listener and `/api/v1/public-feed/*` endpoint returns HTTP `503 Service Unavailable` with `Retry-After: 5` and a JSON status payload (`{"state":"verifying","stage":"..."}`). The Gateway's `/health` endpoint reports the same state under `public_mirror`.

| Symptom | Cause | Action |
| :--- | :--- | :--- |
| HTTP `503` with `Retry-After: 5` and `public_mirror.state: "verifying"` | Background parallel verification of `.ztd/public-mirror/mirror.db` and proof segments is still in progress after Gateway start. | Wait for verification to complete; `PublicSpectatorRuntime` swaps atomically to live handlers once `state` reaches `"ready"`. Monitor progress via `./ztd gw status` or `./ztd gw logs`. |
| HTTP `503` without `Retry-After` and `public_mirror.state: "failed"` | Store or proof verification failed closed (commonly `ErrPublicFeedMirrorStoreCorrupt`). Non-mirror Gateway routes remain available, while spectator and publication routes stay unavailable. | Inspect `.ztd/logs/ztd.log` for the exact verification error and stage. Do not edit `.ztd/public-mirror/mirror.db` by hand (`INV-TROUBLE-GW-07`); stop the Gateway, restore `.ztd/public-mirror/` from backup (or re-seed from verified local evaluation runs via `./ztd public restore`), and restart. |

### Feed Drift

`ztd public status` lists a run in `feed_drift` when its stored verification report disagrees with the verifier state the public read model carries. A plain `ztd eval runs verify` stays local and causes this by design, and a publication failure during `--publish` is only a warning, so drift can recur.

| Local status | Feed `verifier_state` | Fix |
| --- | --- | --- |
| `verified` | `not_run` or `failed` | `./ztd eval runs publish <run> --force` |
| `verify_failed` | `passed` or `not_run` | Read the failure reasons with `./ztd eval runs verify <run>`, then publish with `./ztd eval runs publish <run> --force` |

A `verify_failed` run holding stored `INVALID_EVIDENCE` results from before v1.9.1 needs `./ztd eval runs repair <run> --regrade` and a new verify before it publishes.

`feed_drift_checked: false` means the comparison did not run. `feed_drift_error` gives the cause: a mirror that is not reachable at the origin in use, for which pass `--mirror-origin`, or a locked vault, which the [vault procedure](#vault-validation-and-key-recovery) covers.

### Bucket Publication

The bucket publisher logs each incomplete tick as `Public bucket publish incomplete`, with the error and the counts of pending deletes and purges. Each tick retries the sync and the journal. `./ztd public status` prints the `Bucket:` line, which gives the pointer revision, the sequence it names, how many sequences the bucket is behind the mirror, and the pending deletes and purges.

| Symptom | Cause | Action |
| --- | --- | --- |
| Log line `Public bucket publish incomplete` with `public-feed: bucket` errors | A bucket request or a listing failed, or a sync step failed. The pointer is not written, so the bucket keeps the last pointer. | Confirm the endpoint, the bucket name, and the API token scope. The tick retries on its own. Restart the Gateway after correcting the configuration. |
| `Bucket:` line shows a large sequence lag | The sync is blocked, or the head has not moved. A sync is due at once after a settle or withdrawal, and otherwise at most once a minute. | Read the log for the error. The lag clears when the next sync writes the pointer. |
| Pending purges stay above zero | A cache purge request failed, usually because the purge token lacks cache-purge rights for the zone. `ErrPublicBucketPurgeFailed` wraps the error. | Check the purge token and `--bucket-zone-id`. The journal keeps each URL until a purge succeeds. Do not delete the journal to clear the count. |
| Pending deletes stay above zero | A bucket delete failed. | Check the write token and the bucket name. The delete is retried each tick. |
| Feed drift on the bucket: `pointer.json` disagrees with the mirror | The bucket pointer lags the mirror, or a cached copy of `pointer.json` is serving an older revision. | Compare `revision` and `high_water_sequence` in `pointer.json` with the `Bucket:` line. Wait for one cache period (30 seconds for the pointer) before treating a difference as drift. |
| Log line `Public bucket publishing disabled` with a credentials error | The sealed bucket credentials are missing or cannot be read. `ErrPublicBucketCredentialsRequired` wraps the cause. The Gateway starts, and the mirror keeps serving. | Set the credentials again with `./ztd public config set --bucket-credentials-file <path or ->`, then restart the Gateway. Nothing else on the mirror changes. |

The bucket journal lives at `public-feed/bucket-journal.jsonl` under the runtime root. A journal that fails to parse fails closed with `ErrPublicBucketJournalCorrupt`. Preserve it while the cause is investigated, because it records the pending deletes and purges.

### Model Not Found in a Rollout

A run that stops with `the provider does not have the requested model` and a queue note of `provider_failure (model_not_found)` asked the provider for a served tag it does not hold. The results it already recorded cannot verify under strict provenance, so start a new run instead of resuming. Compare the registry and provider with `./ztd eval models diff`, then pull the model with `./ztd eval models pull` or correct the registry entry. A bare tag such as `llama3.2` resolves to `:latest`, so it is missing when only `llama3.2:3b` is installed.

### Inference Context Overflow

Chat requests fail closed with `constants.ErrInferenceContextOverflow` when the prompt exceeds or fills the model's loaded context window (configured context limit on ZTD Engine, `llama.cpp`, and hosted providers, or `num_ctx` on Ollama, which receives `truncate: false`), rather than silently dropping the oldest messages. The Gateway returns HTTP 422 (`Unprocessable Entity`) for inference dispatch, `EventReceipt` records `RECEIPT_FAILURE_CODE_CONTEXT_OVERFLOW`, and evaluation attempts record `context_overflow`. Reduce the prompt or tool-output size, or select a model or context-window configuration that fits the turn rather than retrying the same oversized request.

### Rollout Failure Classes and Record Repair

Each failed assignment in a rollout records one fixed `ExecutionFailureClass` (`internal/services/evaluation/campaign_execution_failure.go`); the classes are defined in [Evaluation Architecture](../architecture/evals.md) (`INV-EVAL-EVID-08`). Actionable failure classes call for targeted remediation rather than blind reruns:

- `publication_failed` (`ErrEvaluationPublicationFailed`): the run's results were persisted, but its public mirror publication failed. Publish the run with `./ztd eval runs publish <run>`; the results are not re-executed. This class applies only when every failure in the run is a publication failure; any other failure joined beside it keeps its own class.
- `key_store_unavailable`: the run could not unseal its CLI key or open its evidence vault (`ErrKeyStoreSSHAgentKeyMissing`, `ErrKeyStoreSSHAgentUnavailable`, `ErrKeyStoreLocked`, `ErrKeyStoreKeyNotFound`, `ErrKeyStoreSecretServiceDown`, or `ErrEvaluationEvidenceVaultRequired`), including an `ssh-agent` that no longer holds the sealing key. Restore the key store as described in [Vault Validation and Key Recovery](#vault-validation-and-key-recovery).
- `evidence_unavailable` (`ErrEvaluationObservationUnavailable`): provider-observation preflight found no deliverable Observer Operator for one of the run's Inference Operator sessions, or found several dedicated Observers and cannot pick one (Gateway HTTP 503), for example while an Observer Operator reconnects after a Gateway restart. An Inference Operator that holds `observer` witnesses itself; otherwise the session needs exactly one dedicated Observer. Verify the active witness with `./ztd operator list`, then start or resume the run; `ztd eval runs start` runs this preflight before creating a run when the campaign dispatches local models, while hosted-only campaigns do not require an Observer Operator.
- `invalid_input`: the campaign or formation failed validation before execution (such as `ErrEvaluationPlatformReleaseMismatch`, `ErrPersonaDigestMismatch`, `ErrFormationRegistryBinding`, `ErrFormationStackMismatch`, `ErrFormationInvalid`, or `ErrFormationAttestationRequired`), which `runs start` and `--dry-run` reject before running any step. Update modified checked-in suites with `./ztd eval suites update eval/suites/<id>.json` and create a new campaign for the active release rather than rerunning the stale one.

Pass `./ztd eval runs repair <run>` the `--projection` flag to reopen a terminal Gateway run projection that contradicts the local store, or `--regrade` to re-import terminal results from sealed agent traces; see `./ztd eval runs repair --help`.

### CLI Authentication and Session Recovery

CLI renewal preserves the CLI session and operator binding. A 412 (`ErrCLIRenewalStaleCertificate`) means the Gateway already replaced the local certificate, for example after a lost response; run the explicit `--rotate-cli` command below while the old certificate remains valid. Rotation revokes the session's certificates, so other processes holding them must reload or re-enroll. `ErrCLIRenewalUnavailable` means the Gateway lacks the renewal route: rebuild and restart the Gateway together with the CLI. See [CLI certificate renewal](../architecture/auth.md#cli-certificate-renewal) for the lifecycle and overlap contract.

A CLI certificate that expired within the last 7 days is reinstated by the next Gateway client command. The CLI proves possession of the expired certificate's key, which needs the keystore unlocked (for an ssh-agent seal, the sealing key loaded). `ErrCLIReinstateUnavailable` means the Gateway lacks the reinstatement route: rebuild and restart it. A refusal names its cause. `ErrCLIReinstateWindowElapsed`, a logged-out session (409), or a revoked certificate leaves human-approved recovery through `ztd auth enroll user`. See [CLI certificate reinstatement](../architecture/auth.md#cli-certificate-reinstatement).

```bash
# Refresh an expired CLI session with a valid certificate
./ztd auth refresh

# Reinstate a CLI certificate expired within 7 days (no approval); past that,
# start human-approved recovery
./ztd auth enroll user

# Force certificate rotation before expiry
./ztd auth enroll user --rotate-cli

# Headless login on a remote or non-browser server
./ztd login cli

# Local credentials are stale because the certificate was revoked elsewhere
./ztd logout --local-only
./ztd login
```

### Operator Connectivity and Enrollment Triage

```bash
# List Operators connected to the Gateway
./ztd operator list

# If an Operator fails to connect, verify mTLS reachability to the Gateway's resolved HTTPS port.
# The default is 8443; use the bound port from the Gateway startup guidance or launch profile.
nc -zv 127.0.0.1 8443
```

Run `./ztd operator show` with an operator ID or operator session ID from the `list` output to inspect status, heartbeat, and capabilities. When certificates or keys are corrupted, run `ztd operator reset-identity` with `--working-dir` set to the Operator's working directory and `--yes`; the command stops the local Operator and removes its enrollment identity.

### Governance Pipeline Diagnosis

```bash
# Query recent event receipts to identify rejection layers (L1-L4):
./ztd audit event-receipts

# List the most recent raw audit events:
./ztd audit events --limit 20
```

Filter receipts with `--session` set to the Operator session ID, or fetch one canonical receipt with `--tx-id`.

When an L2 quorum rejects a transaction, inspect the bound consensus and each member's recorded vote:

```bash
# Show the bound L2 consensus, signer readiness, and posture
./ztd consensus status

# Show every recorded L2 member vote on one governed transaction
./ztd audit votes --tx <tx-id>
```

Members are bound with `./ztd consensus enroll app <primary-app> <https-endpoint>` or `./ztd consensus enroll tribunal --model <tag>`; see `./ztd consensus enroll --help`. `./ztd consensus status` exits non-zero when the posture requires L2 (`consensus` or `notary`) and no consensus is bound.

When a bound consensus is not ready, `/health` (`consensus.not_ready`), `./ztd gw status` (`NOT READY: ...`), and `./ztd consensus status` (`Not ready` / `--json` `not_ready`) report one of four closed `constants.ConsensusNotReadyReason` values:

- `member_owner` (`ConsensusNotReadyMemberOwner`): a Tribunal member with a usable key has no enrolled owner (`ErrConsensusAppNotEnrolled`).
- `vote_operator` (`ConsensusNotReadyVoteOperator`): no active Inference Operator of the member owner serves the binding's model provider (hosted class or local provider), or a pinned decision Operator does not serve the decision vote (`ErrInferenceOperatorNotFound`, `ErrInferenceOperatorNotCapable`).
- `vote_operator_ambiguous` (`ConsensusNotReadyVoteOperatorAmbiguous`): more than one active Inference Operator serves the vote model and none is pinned (`ErrInferenceOperatorAmbiguous`).
- `signers` (`ConsensusNotReadySigners`): fewer members than the quorum have an enabled signer (and, for the Tribunal, a local sealed signing key on the Gateway host).

## Anti-patterns

- Running `./ztd` from outside the repository root, creating disjoint `.ztd/` state trees (`INV-TROUBLE-ENV-01`).
- Running `gw reset` or `gw clean` to fix transient errors when state must be retained (`INV-TROUBLE-GW-03`).
- Mutating OS trust or developer PKI state to bypass test failures (`INV-TROUBLE-AUTH-01`).
- Re-enrolling and wiping valid certificates when a simple `auth refresh` suffices (`INV-TROUBLE-AUTH-02`).
- Running `auth refresh` against a revoked certificate instead of clearing local credentials and logging in again (`INV-TROUBLE-AUTH-04`).
- Attempting to connect inbound to an outbound Operator, or configuring inbound firewall ports for an Operator (`INV-TROUBLE-OP-01`).
- Bypassing the L1–L5 pipeline when an envelope is rejected instead of diagnosing root causes from event receipts (`ztd audit event-receipts`, `INV-TROUBLE-OP-02`).
- Reusing a runtime root from an earlier release for the Gateway or an Operator, relying on a schema that is never migrated (`INV-STOR-SCHEMA-01` in [Developer Guidelines](devs.md)).

## Links out

- [Developer Guidelines](devs.md): coding invariants and repository standards.
- [Code Map](codemap.md): package and runtime ownership maps.
- [Testing Guide](tests.md): test tiers, fixtures, and CI scope.
- [Documentation Guide](docs.md): documentation audit, catalog, and formatting rules.
- [Release Process](release_process.md): versioning and release verification.
- [Getting Started](../guides/getting_started.md): platform onboarding and deployment procedures.
- [Glossary](../reference/glossary.md): canonical platform definitions and vocabulary.
