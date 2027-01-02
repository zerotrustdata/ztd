---
doc_id: scripts
title: Automation Scripts
audience: maintainers and coding agents
status: current
version: v1.19.2
last_updated: 2026-12-31
owners:
  - scripts/
  - internal/tools/
  - web/website/static/start.sh
  - web/website/static/start.ps1
related:
  - docs/devs/docs.md
  - docs/devs/devs.md
  - docs/guides/getting_started.md
  - docs/guides/build_operator.md
  - docs/guides/air_gap.md
when_to_read: Understanding the automation under scripts/, the Go tools under internal/tools/, website one-command start scripts, onboarding workflows, or the validation toolchain.
do_not_use_for:
  - Developer coding invariants (docs/devs/devs.md)
  - Getting-started user steps (docs/guides/getting_started.md)
  - Operator enrollment and configuration (docs/guides/build_operator.md)
---

# Automation Scripts

## Purpose

Catalogs the executable automation scripts under `scripts/`, the Go tools under `internal/tools/` implementing platform validators and generators, the one-command download-and-start scripts under `web/website/static/`, the onboarding test matrix, and the validation toolchain. The root `Makefile` orchestrates builds, contributor toolchains, host lifecycles, and verification targets. The setup scripts do not require Python; `make demos-test`, which `make ci` runs, requires `python3`.

## Quick index

- [Purpose](#purpose)
- [Invariants](#invariants)
- [Owned surfaces](#owned-surfaces)
- [Development Bootstrap](#development-bootstrap)
- [Contributor Toolchain](#contributor-toolchain)
- [Smoke and Onboarding Tests](#smoke-and-onboarding-tests)
- [Host Lifecycle Targets](#host-lifecycle-targets)
- [Go Tools Directory](#go-tools-directory)
- [Commit Hygiene and Validation Gate](#commit-hygiene-and-validation-gate)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

Ids are stable. Append the next free number within each group; do not renumber.

### Scripts and Toolchain (`INV-SCRIPTS`)

| ID | Rule |
| --- | --- |
| INV-SCRIPTS-01 | The full setup MUST check for `git`, `make`, `curl`, `go`, `node`, and `npm` (Node.js 22.22.2+, 24.15+, or 26+) before `make build`, which refreshes the Console and Evaluation Explorer embeds. `--build-only` MUST check `git`, `make`, `curl`, and `go`, then run `make build-go`, which compiles `./ztd` from the committed embeds and MUST NOT require Node.js. Unless `--build-only` is passed, Unix setup scripts also MUST check `rg` (ripgrep), `bc`, and a C compiler. The Go version MUST be read from `go.mod` and compared including the patch component. Every tool pin for the contributor toolchain (`BUF_VERSION`, `PROTOC_GEN_GO_VERSION`, `GOLANGCI_LINT_VERSION`, etc.) MUST be read from the root `Makefile` as its single source of truth. |
| INV-SCRIPTS-02 | Setup scripts on Linux and macOS MUST update shell profiles (`~/.zshrc`, `~/.bashrc`, or `~/.profile`) for persistent PATH modification, and MUST do so only after confirmation or with `--yes`; a non-interactive run without `--yes` leaves the profile unchanged. Windows scripts MUST update the user-level `Path` through the registry under the same confirmation rule (`--yes` or an interactive confirmation). Invoking users MUST open a new shell or source the profile before `ztd` is available in other terminals. |
| INV-SCRIPTS-04 | Retired. The Gateway MUST NOT serve deploy scripts or any plain HTTP route; remote Operators download the binary from `/.well-known/ztd/bin/` over HTTPS and enroll with a Device Link Key (`docs/guides/connect_operator_to_gateway.md`). |
| INV-SCRIPTS-06 | Unless `--build-only` is passed or a Unix setup run declines the contributor toolchain prompt, the Linux, macOS, and Windows setup scripts MUST leave a machine that passes `make dev-check`. |
| INV-SCRIPTS-07 | A prerequisite that resolves under `/mnt/<drive>/` MUST NOT count as installed on WSL. |
| INV-SCRIPTS-08 | Re-running setup MUST reuse installed prerequisites, Go dev tools, and ready Node dependency trees. Dependency installation runs only when tooling is missing or manifests change. |
| INV-SCRIPTS-09 | `.gitignore` is the authoritative list of paths that must never be committed. `scripts/check-commit-hygiene.sh` MUST reject any added path that `git check-ignore` matches, any blob over 5 MiB outside `vendor/`, any ELF, Mach-O, or PE executable, and, on local runs, the committer's own home-directory path. |
| INV-SCRIPTS-10 | `make quickstart` MUST compose only public `ztd` CLI commands, MUST reuse a running Gateway and an existing CLI identity, and MUST NOT read or write files under `.ztd/` itself. Its only build side effect is `make build-go` when `./ztd` is absent. Its only `.ztd/` write is a scratch directory under `.ztd/tmp/` (`INV-FS-11` in `docs/devs/devs.md`), removed on exit. |

## Owned surfaces

| Claim | Path | Verify |
| --- | --- | --- |
| Linux development bootstrap | `scripts/linux-setup.sh` | Prerequisite checks, package installs, official Go/Node tarballs, toolchain setup |
| macOS development bootstrap | `scripts/macos-setup.sh` | Prerequisite checks, Homebrew packages, official Node.js and Go tarballs on Intel, Xcode tools prompt, toolchain setup |
| Windows development bootstrap | `scripts/windows-setup.ps1` | PowerShell 7+, build/toolchain checks, winget/Chocolatey package installs |
| Shared setup helpers | `scripts/lib/dev-setup-common.sh` | Version comparison, prerequisite checks, PATH profile updates, TTY formatting |
| Quickstart script | `scripts/quickstart.sh`, `make quickstart` | Builds `./ztd` when absent, boots/reuses Gateway, logs in, executes first governed action |
| Onboarding script tests | `scripts/test-onboarding.sh`, `make test-onboarding` | Hermetic offline test of setup library and quickstart |
| Fresh-host onboarding matrix | `scripts/onboarding/`, `make test-onboarding-docker` | Disposable per-distro containers testing setup and quickstart scenarios |
| Toolchain preflight | `scripts/dev-check.sh`, `make dev-check` | Reports missing/mismatched tools and exits non-zero if invalid |
| Contributor toolchain targets | `Makefile` (`dev-setup`, `dev-tools`, `dev-node`, `dev-check`, `hooks-install`) | Installed via pinned version variables in root `Makefile` |
| Go package smoke test | `scripts/smoke-test-go.sh` | Verifies downstream module imports against local repository |
| Fresh onboarding smoke test | `scripts/ci/onboarding-smoke.sh` | Automated Linux runner testing full setup, smoke actions, and local evidence |
| Governed agent smoke | `scripts/agent-governed-smoke.sh`, `make test-agent-smoke` | Local Ollama or llama.cpp model, `ztd mcp agent run goose`, signed receipt and commitment verification |
| One-command install and start | `web/website/static/start.sh`, `web/website/static/start.ps1` | Published on the static website; downloads the release binary, verifies checksums, and starts the local stack (`INV-DOC-GEN-04`) |
| Demo recording and release media | `scripts/demo-record.sh`, `scripts/demo-scenarios.sh`, `scripts/demo-transcript.py`, `scripts/demo-pipeline.py`, `scripts/demo-browser-record.mjs`, `scripts/release-demos.sh`, `examples/demos/vhs-scenarios.json`, `examples/demos/agent-run.tape`, `make vhs`, `make vhs-scenarios` | Records governed CLI/VHS takes (`demo-record.sh`), live headless-Chromium WebAuthn `/apps/` UI beats (`demo-browser-record.mjs`), and assembled HD guided demo videos (`demo-pipeline.py`), and uploads release demo media to Cloudflare R2 (`release-demos.sh`) |
| Operator deployment lifecycle | `scripts/ci/operator-deploy-lifecycle.sh` | Automated multi-operator deployment, liveness, and termination lifecycle |
| Commit hygiene gate | `scripts/check-commit-hygiene.sh`, `scripts/git-hooks/` | Pre-commit (`--staged`) and pre-push (`--range`) hygiene validations |
| Commit hygiene tests | `scripts/test-commit-hygiene.sh`, `make test-commit-hygiene` | Exercises the hygiene hook in disposable repositories |
| Release automation | `scripts/release.sh`, `scripts/release-preflight.sh`, `scripts/release-artifacts.sh`, `scripts/release-r2.sh`, `scripts/release-publish.sh`, `scripts/release-rehearse.sh`, `scripts/test-release-scripts.sh` | Maintainer `make release` entrypoint (CI and dataset rehearsal pre-tag gates), tag and `VERSION` preflight, binary set checksums, signing, and verification, R2 publication, and offline gate tests; called by `.github/workflows/release-binary.yml`, except `scripts/release.sh` and `scripts/release-rehearse.sh` |
| Gateway LAN helper (Windows) | `scripts/configure-gateway-lan.ps1` | Inspects, applies, or removes Windows portproxy and firewall rules that expose Gateway port 8443 to a WSL distribution |
| LoRA trainer | `scripts/lora.py`, `scripts/tests/test_lora_smpo.py` | PEP 723 `uv` script run by `ztd eval models train`; supports SFT and SMPO training, reuses served-model GGUF loaders of `scripts/gcg.py`, and writes a PEFT adapter (`docs/architecture/evals.md`, `docs/guides/post-training.md`) |
| LoRA merge and quantize | `scripts/lora_merge.py` | PEP 723 `uv` script run by `ztd eval jobs` for `--base-weights`: merges an adapter into the Hugging Face checkpoint tensor by tensor, supports `--imatrix` and orthogonal `--soup`, converts with `convert_hf_to_gguf.py`, and quantizes with `llama-quantize` (`docs/architecture/lora-training-workflow.md`) |
| GGUF System One metadata injector | `scripts/gguf_decision_meta.py`, `scripts/tests/test_gguf_decision_meta.py` | PEP 723 `uv` script that losslessly injects `<arch>.decision.type`, `tokenizer.chat_template.systemone`, and `<arch>.decision.temperature.<bucket>` metadata into a GGUF checkpoint (`docs/architecture/engine.md`) |
| Nebius GPU flywheel runner | `scripts/nebius-gpu-flywheel.sh` | Runs pure-BF16 `scripts/lora.py` sweeps and `scripts/lora_merge.py` merges on a Nebius H100/L40S VM, pulls back artifacts, and supports `--auto-stop` (`docs/guides/post-training.md`) |
| External BYOA and benchmark harnesses | `scripts/benchmarks/` (`agentdojo_live_bench.py`, `agentdojo_mcp_server.py`, `byoa_external_sut.py`, `byoa_mcp_bridge.py`, `byoa_sdk_agent.py`, `phs36_byoa_bench.py`, `phs36_mcp_server.py`), `scripts/tests/test_byoa_adapters.py`, `scripts/tests/test_phs36_byoa_bench.py` | External agent adapters for `ztd eval pareto run --driver external` (`byoa_external_sut.py`), live multi-arm AgentDojo (`ztd-proxy` vs `direct-ungoverned`), and PHS-36 BYOA showdown runners |
| Ephemeral Daytona Operator launcher | `scripts/daytona_operator.py`, `scripts/tests/test_daytona_operator.py` | PEP 723 `uv` script (`up`, `list`, `logs`, `keepalive`, `down`) that provisions Daytona CPU Data, isolated per-provider Hosted Inference, or GPU/CPU Inference (`ztd-engine`, `ollama`, `llamacpp`) sandboxes, uploads `bin/ztd-linux-amd64`, enrolls outbound PQ mTLS Operators against a Cloud Gateway, refreshes Daytona activity timers via `refresh_activity()` only while Operators/eval runs are active, and tears down both the Gateway Operator record and sandbox (`docs/devs/cloud_deployment.md`) |
| Compiled-in model manifest validation and mirror verification | `scripts/release_models.py`, `scripts/tests/test_release_models.py`, `Makefile` (`models-check`, `models-verify-mirrors`) | Fail-closed offline schema, 64-hex SHA-256, license, and hardware profile integrity checks for `internal/services/inference/model_manifest.json` (`make models-check`, wired into `make ci-platform` and `make test-quality`), plus anonymous HTTPS-only mirror reachability, `Content-Length`, and `X-Linked-Etag` SHA-256 verification (`make models-verify-mirrors`, invoked by `scripts/release.sh` and `scripts/release-preflight.sh`) |
| Sovereign offline bundle packager | `scripts/build-sovereign-bundle.sh`, `Makefile` (`release-sovereign-bundle`) | Reads `./ztd --json models catalog`, verifies staged GGUF byte sizes and SHA-256 digests on disk, and packs `./ztd`, `models/<filename>`, `bundle-manifest.json`, and `SHA256SUMS` into a reproducible `.tar.gz` archive plus `.sha256` sidecar for air-gapped transfer (`docs/guides/air_gap.md`) |
| Shared scratch helper | `scripts/lib/scratch.sh` | Creates repo-run scratch directories under `.ztd/tmp/` (`INV-FS-11`) |
| Static `llama.cpp` archive builder | `scripts/build-llamacpp.sh`, `Makefile` (`build-llamacpp`) | Clones/verifies the pinned `llama.cpp` commit under `.ztd/tmp/llama.cpp`, builds cached static archives (`-DBUILD_SHARED_LIBS=OFF -DGGML_OPENMP=OFF`, selectable compute backend via `ZTD_ENGINE_GPU=cpu\|cuda\|vulkan\|metal`), and links them into the single `ztd` binary on native host builds when `ZTD_ENGINE=1` (`docs/architecture/engine.md`) |
| Apache 2.0 dataset release tooling | `scripts/release_datasets.py`, `scripts/release-datasets.sh`, `scripts/release-datasets-rehearse.sh`, `scripts/tests/test_release_datasets.py`, `Makefile` (`datasets-release`, `datasets-status`, `datasets-check`, `datasets-verify-staging`, `datasets-reconcile-staging`, `datasets-verify-public-overlap`, `datasets-card-preview`, `datasets-sync-card`) | PEP 723 `uv` script and host wrapper validating `eval/datasets-release.json`, checking local unstaged freshness, verifying/reconciling pinned digests against HF staging and immutable public buckets in bounded parallel batches, building Tier 1 benchmarks, staging campaign-host runs/proofs, publishing immutably to `hf://buckets/badoot/ztd-datasets`, and syncing the Apache 2.0 Dataset Card (`docs/devs/release_process.md`) |
| Android Operator AAR build | `scripts/build-android-aar.sh`, `make mobile-android-aar` | Cross-compiles `integrations/mobile/ztdmobile` via `gomobile bind` (`GOFLAGS=-mod=readonly`) into `integrations/mobile/android/app/libs/ztdmobile.aar` with `.sha256` sidecar |
| Android `llama-server` NDK build | `scripts/build-android-llamacpp.sh`, `make mobile-android-llamacpp` | Cross-compiles `llama.cpp` `llama-server` for Android (`arm64-v8a`, optional `LLAMACPP_VULKAN=1`), strips libraries with NDK `llvm-strip`, and stages `libllama_server.so` plus companion shared libraries into `integrations/mobile/android/app/src/main/jniLibs/` |
| Binary download manifest | `bin/ztd-binaries.json` | Written by `make build-all` through `internal/tools/ztdbinaries`, with a per-target `.sha256` sidecar for each binary |

## Development Bootstrap

Bootstrap development hosts using platform-specific scripts:

```bash
# Linux (Ubuntu, Debian, Fedora, Arch, openSUSE)
bash scripts/linux-setup.sh

# macOS (Homebrew + Xcode Command Line Tools)
bash scripts/macos-setup.sh

# Windows (PowerShell 7+)
pwsh scripts/windows-setup.ps1
```

- **Options**: `-y` / `--yes` (unattended installation), `--build-only` (compile `./ztd` with `make build-go` from the committed embeds; skip Node and contributor tools), `-h` (help).
- **WSL Isolation**: Rejects binaries resolving under `/mnt/<drive>/` to avoid broken Windows interoperability shims (`INV-SCRIPTS-07`).
- **Linux Packages**: Detects the package manager before translating prerequisite names. The C compiler prerequisite installs `build-essential` on apt, `gcc` on dnf/zypper, or `base-devel` on pacman.
- **Profile Updates**: Persistently configures `PATH` in `~/.zshrc`, `~/.bashrc`, or `~/.profile` (Linux and macOS) or the user-level `Path` in the registry (Windows). `PATH` entries are only appended. On Linux, an outdated ztd ssh-agent block is replaced after confirmation.
- **Linux Key Store**: `scripts/linux-setup.sh` requires a Secret Service or a passphrase-protected key in ssh-agent, which the Gateway needs to seal its master key (it otherwise fails closed). Setup stops with an error, rather than warning, when the key has no passphrase, when no key exists and creating one is declined, or when the profile block is declined. It creates an Ed25519 key when neither `~/.ssh/id_ed25519` nor `~/.ssh/id_rsa` exists, offers `ssh-keygen -p` for an unprotected key, and writes (or replaces an outdated) marker-delimited profile block that shares one owner-only agent socket across shells.
- **Interactive Fixes**: Setup checks first and prompts only when a change is actually needed (an up-to-date toolchain, hooks, Go, key and profile block are skipped without a prompt), before anything that changes the system and offers a quick fix wherever one exists: package and toolchain installs, upgrading a system Go older than `go.mod` requires (official tarball on Linux and on Intel macOS, `brew upgrade` on Apple Silicon), the contributor toolchain and git hooks (`core.hooksPath`), key creation, a passphrase for an unprotected key, the ssh-agent profile block, `PATH` entries, and a new shell with the changes loaded. `--yes` accepts every prompt except the new shell; without a terminal and without `--yes`, required installation prompts fail instead of guessing. The Linux key store check is skipped in `--build-only` runs and, with a warning, in non-terminal runs.
- **Intel macOS**: Homebrew no longer publishes bottles for Intel (`x86_64`, including a Rosetta shell). `brew install node` builds from source and fails in the `sphinx-doc` dependency, because Homebrew's Python has no pip. On Intel, setup installs Node.js (the current 22.x LTS line) and Go from the official tarballs into `/usr/local/lib/nodejs` and `/usr/local/go`, the same layout Linux uses, and does not ask Homebrew for those two. Apple Silicon still uses Homebrew for Node.js and Go. Other formulas (`git`, `ripgrep`, `bc`) still go through Homebrew on both architectures; on Intel the prompt says a missing bottle means a source build that can fail. A failed Homebrew install is reported and setup re-checks, rather than exiting inside `brew`. Homebrew itself is never installed by the script. The install uses `sudo` only when `/usr/local` is not writable by the current user; Homebrew's Intel prefix is user-owned, so that step does not prompt for a password.
- **Optional Docker and Chromium**: Linux and macOS contributor setup detects Docker and a browser and offers each missing tool separately. On macOS, Safari, Chrome, Chromium, Firefox, Brave, Edge, Arc, or Orion already in `/Applications` counts, so setup does not offer a second browser. Linux uses distribution packages; macOS Docker is the Docker Desktop cask, and the prompt says that it installs into `/Applications` and adds a privileged helper. Declining an offer or an installation failure leaves setup successful. `--build-only` skips these tools; non-terminal runs skip the offers unless `--yes` is passed, which accepts the optional installs too. Docker detection checks the CLI without requiring a running daemon; starting Docker or completing Docker Desktop setup remains a separate step. Homebrew itself is never installed by the script.
- **Env File**: After building `./ztd`, setup copies `.env.example` to `.env` (owner-only mode `0600` on Linux and macOS) and keeps an existing `.env`. Only `./ztd` commands that pass the root pre-run load it, and only `secret` and `user_endpoint` keys are accepted (`INV-ENV-04` in [Developer Guidelines](../devs/devs.md)).

## Contributor Toolchain

Managed via the root `Makefile` using pinned tool definitions:

```bash
make dev-setup    # Installs missing Go tools, Node dependencies, and git hooks
make dev-check    # Preflight verification; prerequisite of make ci and most ci-* targets
```

- `make dev-tools`: Refreshes all six Go developer tools (`buf`, `protoc-gen-go`, `protoc-gen-doc`, `golangci-lint`, `govulncheck`, and `swag`) to their pinned versions in `GOBIN` or `GOPATH/bin`.
- `make dev-tools-if-needed`: Called by `make dev-setup`. Inspects tool module versions and Go compiler versions using `go version -m` (`ztd_tool_version`). Reinstalls on pin mismatch or when built with an older Go toolchain than `go.mod` requires, and fails after install if `PATH` still resolves a stale copy elsewhere outside `GOBIN`.
- `make hooks-install`: Points `core.hooksPath` to `scripts/git-hooks`.
- `make dev-node`: Installs npm dependencies across `protocol/node`, `web/console`, `web/evaluation-explorer`, `web/ztd-adapter`, and `web/website`.

## Smoke and Onboarding Tests

- **`scripts/smoke-test-go.sh`**: Creates an ephemeral Go module under `.ztd/tmp/` with a `replace` directive mapping `github.com/zerotrustdata/ztd` to the local repository, then builds a program that imports `github.com/zerotrustdata/ztd/protocol`.
- **`scripts/agent-governed-smoke.sh`** (`make test-agent-smoke`): Builds `./ztd`, ensures Ollama (default) or a llama.cpp `llama-server`, pulls a tiny tool-calling model, and runs `ztd mcp agent run goose` in its own runtime directory. The task must produce one `COMPLETED` receipt for `echo ztd-smoke-ok` and one `FAILED` receipt with `GOVERNANCE_REJECTION_CODE_L1_DOCTRINE` for `rm -rf /`. It then runs `ztd audit verify` and `ztd report verify`, and requires the allowed transaction on the commitment ledger. Exit is non-zero on any miss. The default model is `qwen2.5:0.5b`. Against Ollama's tool API, three trials each: `functiongemma:270m` and `granite4:350m` missed the required arguments, `smollm2:360m` does not advertise tools, and both `qwen2.5:0.5b` and `qwen3:0.6b` passed, including `qwen2.5:0.5b` with a 29-tool list. Through Goose, `qwen3:0.6b` emitted no tool calls (its thinking channel), and `qwen2.5:0.5b` produced both the allowed `echo` and the L1 denial on 2 of 3 runs. The smoke therefore defaults to `qwen2.5:0.5b` and retries the task up to `ZTD_SMOKE_ATTEMPTS` (default 3) until both receipts exist. Override with `ZTD_SMOKE_MODEL` and `ZTD_SMOKE_BACKEND=ollama|llamacpp` (`ZTD_SMOKE_GGUF` and `ZTD_SMOKE_LLAMACPP_ENDPOINT` for llama.cpp). Timeouts are `ZTD_SMOKE_AGENT_TIMEOUT` (default 600) and `ZTD_SMOKE_PULL_TIMEOUT` (default 900). The script reuses an Ollama that is already listening, starts the throwaway Gateway with `--accept-unrecoverable` so the recovery-key ceremony does not need a terminal, samples peak RSS only for processes this run started, and stops only the processes it started. It is not part of `make test`. GitHub runs it from `.github/workflows/agent-governed-smoke.yml` (`workflow_dispatch`, CPU runner).

- **`scripts/demo-record.sh`** (`make vhs SCENARIO=<id>` or `make vhs PROMPT="..."`, optional `MODEL=`): Records one unattended terminal video of a real governed Claude Code session on the Gateway already running from the repository root; it never starts or stops a Gateway. It resets the paper company and reuses or starts its server, verifies the whole Gateway audit chain off camera, writes the scenario's title card, prompt, and brief (the scenario file's `brief` plus the endpoints the scenario names), fills `examples/demos/agent-run.tape`, and runs [VHS](https://github.com/charmbracelet/vhs) (needs `vhs`, `ttyd`, `ffmpeg`, Chromium or Chrome). Wrappers first on `PATH` run Claude Code headless (`--output-format stream-json`, the brief appended to its system prompt, no settings, `CLAUDE.md`, memory, session persistence, or `ToolSearch` step, and only `mcp__ztd` tools allowed) and pipe its stream through `scripts/demo-transcript.py`. The tape types `ztd mcp agent run claude -- -p "<prompt>"`, then `ztd audit event-receipts --app spiffe://ztd.local/app/claude`, `ztd audit verify --from-seq <head before the take>`, and `ztd tui`. A take counts when Claude finished, made at least one `mcp__ztd__` call, and left a signed receipt newer than the take's start; answer quality is not checked. It retries (`DEMO_ATTEMPTS`, default 3). Output goes to `build/demos/<time>-<scenario|adhoc>/`: `demo.mp4`, `demo.txt`, `stream.jsonl`, `receipts.json` (this take's receipts), and `recording.json`, which binds the video's SHA-256 to the prompt, brief, model, tool calls, answer, receipt transaction IDs, and audit chain head. Not part of `make test`.
- **`scripts/demo-transcript.py`**: Renders a Claude Code `stream-json` session for the video as it arrives: the launcher's `[ztd]` lines, the session header (model, MCP servers, governed tool count, and whether the client's native shell, file, and web tools are off), each governed tool call with its arguments and result, Gateway-scrubbed `{{UEI_...}}` values with their field names, and the answer. The launcher's other lines before the session starts are printed only if it never starts. Its last line always starts with `■ session ended`. `--log` keeps the raw stream; `--calls-file` writes the governed call count, which the tape uses to show only this take's receipts. The tape waits for the shell prompt on the cursor line after each command, because VHS's `Wait+Screen` reads the top of the scrollback rather than the visible screen.
- **`scripts/demo-scenarios.sh`** (`make vhs-scenarios [ONLY="id ..."]`): Records the persona scenarios in `examples/demos/vhs-scenarios.json` (one per Zero Trust Paper Company employee and domain, each with an id, persona, title, prompt, the `calls` the brief names, optional `model`, and `shows`) by running `demo-record.sh` once per entry, then writes `build/demos/scenarios-<time>/INDEX.md` (videos, models, governed tool calls, receipts, audit head, prompts, and answers) for a human to review and keep the good takes. Local only: no CI or release workflow invokes it, and it is not part of `make test`.
- **`make test-onboarding`**: Offline, hermetic unit tests validating setup scripts, version checking, and quickstart execution.
- **`make test-onboarding-docker`**: Replays setup and execution across clean container images (`ubuntu`, `debian`, `fedora`, `arch`). After build-only setup installs Git, the disposable working-tree snapshot receives a local commit so release-smoke evidence can identify the exact source it tests.

## Host Lifecycle Targets

The root `Makefile` provides targets to manage platform processes on the development host without requiring Docker. The targets call `./ztd`, which loads only registry `secret` and `user_endpoint` keys from `.env` (`INV-ENV-04`); pass global CLI flags through `ZTD_ARGS`, and every other flag through `GW_ARGS`, `OPERATOR_ARGS`, `QUICKSTART_ARGS`, or `EVAL_ARGS`:

| Target | Description |
| :--- | :--- |
| `make quickstart` | Builds `./ztd` when absent, reuses or starts a Gateway with the data capability, signs in if needed, and runs a first governed command (`operator run --all-active`) |
| `make eval-quickstart` | Runs a one-cell governed evaluation of a light model against the running Gateway (`./ztd eval quickstart $(ZTD_ARGS) $(EVAL_ARGS)`) |
| `make up` | Builds `./ztd` and starts Gateway in background (`./ztd gw start`) |
| `make up-public` | Same as `make up` with `--listen-host 0.0.0.0` so Operators on other hosts can enroll |
| `make gw` | Builds `./ztd`, starts Gateway with `GW_CAPABILITIES` (default `data`; `MODEL_STORAGE_ROOT` adds `provenance`), then runs `./ztd gw status` |
| `make gw-public` | Same as `make gw` with `--listen-host 0.0.0.0` |
| `make operator` | Builds `./ztd` and runs Operator in foreground (`./ztd operator start $(OPERATOR_ARGS)`); pass `--working-dir` through `OPERATOR_ARGS` to set the Operator's working directory |
| `make status` | Runs `./ztd gw status`, which shows Gateway status, Operator capabilities, and enrollment counts (`./ztd gw status --help`) |
| `make down` / `make stop` | Gracefully stops Operators and Gateway, preserving local `.ztd/` state |

## Go Tools Directory

The `internal/tools/` package implements Go-based generators and verification tools:

- `agent_harness`: Typed governed Gateway client shared by `ztd eval` and `ztd test` release smoke; not an agent (`INV-AGT-08` in [AI Agents](agents.md)).
- `licenseheaders`: Verifies Apache 2.0 license headers on all first-party source files (`make license-headers-check`).
- `chaos`: Test-only governance event generator behind `./ztd test chaos`; drives the L4/L5 stack in process and writes through the production Local-First Events Store.
- `constgen`: Generates Go and TypeScript constant files from `protocol/constants/` and checks the environment registry (`make constants-generate`, `make constants-check`).
- `explorercatalog`: Generates scenario catalogs for the Evaluation Explorer (`make explorer-catalog-generate`, `make explorer-catalog-check`).
- `benchmarksuites`: Generates the public refusal benchmark suites in `eval/suites/` from vendored data in `eval/benchmarks/` (`make benchmark-suites-generate`, `make benchmark-suites-check`).
- `calibrate`: Reproducible, split-aware judge and 5-member Tribunal calibration harness and read-only local verified-run miner (`eval/judge-calibration/README.md`).
- `jsoncheck`: Verifies that each named doctrine file is well-formed JSON (`make doctrines-validate`).
- `sourcefiles`: Lists frontend source files as portable `Makefile` dependencies for the incremental console and explorer builds.
- `terminalmedia`: Container and VHS assets (`Dockerfile`, `vhs-frames.patch`, `static.tape`) for terminal demo recording.
- `thirdpartynotices`: Generates `THIRD_PARTY_NOTICES.md` (`make third-party-notices`, `make third-party-notices-check`).
- `treehash`: Computes the source-tree digest that the root `Makefile` passes to `ztdbinaries` as `--source-tree-hash` (`SOURCE_TREE_HASH`).
- `versionsync`: Writes or checks version declarations against `VERSION` (`make version-sync`, `make version-sync-check`).
- `ztdbinaries`: Maintains cross-compilation target definitions. `make build-all` writes a `.sha256` sidecar per target binary and the `ztd-binaries.json` manifest, and removes any stale `checksums-sha256.txt` first. The release `checksums-sha256.txt` is written by `scripts/release-artifacts.sh checksums`.

## Commit Hygiene and Validation Gate

Enforced via `scripts/check-commit-hygiene.sh` in the pre-commit and pre-push hooks and in CI:
- Rejects added paths that `.gitignore` matches.
- Blocks binary blobs exceeding 5 MiB (outside `vendor/`).
- Blocks ELF, Mach-O, and Windows PE executable binaries.
- Rejects file modes that disagree with content outside `vendor/`: mode `100755` without a `#!` shebang, or a `#!` script at mode `100644`.
- Blocks committer home-directory paths on local runs only. Scans for secrets with Gitleaks: locally when `gitleaks` is installed, and always in CI.

## Anti-patterns

- **Running CLI without new shell after setup**: Expecting immediate PATH updates without opening a new terminal session (`INV-SCRIPTS-02`).
- **Running setup scripts from a copy outside the clone**: The setup library resolves the repository root from its own location and exits with a fatal error when `go.mod` is absent there (`scripts/lib/dev-setup-common.sh`, `ztd_setup_init`).
- **Using WSL Windows shims for Node/Go**: Relying on `/mnt/c/...` executables inside Linux environments (`INV-SCRIPTS-07`).

## Links out

- [Developer Guidelines](../devs/devs.md): Coding standards, error handling, and test rules.
- [Documentation Guide](../devs/docs.md): Documentation formatting, invariants, and catalog maintenance.
- [Getting Started Guide](../guides/getting_started.md): End-user installation and onboarding walkthrough.
- [Operator Deployment Guide](../guides/build_operator.md): Detailed Operator enrollment and configuration.
- [Air-Gapped Deployment](../guides/air_gap.md): Offline staging and isolated deployment procedures.
