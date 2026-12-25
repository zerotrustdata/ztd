# ztd (Zero Trust Data)

[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)
[![CI](https://github.com/zerotrustdata/ztd/actions/workflows/build-and-test.yml/badge.svg)](https://github.com/zerotrustdata/ztd/actions/workflows/build-and-test.yml)
[![Version](https://img.shields.io/badge/version-v1.18.0-green.svg)](CHANGELOG.md)

**Single-binary, open-source runtime firewall and OS kernel sandbox for AI agents (MCP, Claude Code, Codex, OpenAI/Anthropic proxies).**

> **Core principle:** *A model can ask, but it cannot directly act.*
> **Interactive 3D Execution & Attack Visualizer:** [zerotrustdata.io/visualizer](https://zerotrustdata.io/visualizer/) — toggle **Ungoverned vs. Behind ztd** across live verified traces.

### What ztd solves in 10 seconds

AI coding agents and MCP tools hold ambient SSH keys, shell access, and local secrets inside the same process that reads untrusted web pages, emails, and repositories. One indirect prompt injection turns a helpful assistant into immediate infrastructure compromise.

`ztd` puts a deterministic, post-quantum execution boundary between any AI model and the host it acts on — in **one ~50 MB static Go binary** (no Docker, no root, air-gap ready):

- **Stops indirect prompt injection cold:** Cuts Attack Success Rate from **65.1% → 2.3%** across `agentdojo`, `injecagent`, all 33 vendored Gray Swan `ipi-arena` behaviors, and `asb` (**0.0% ASR / 100.0% utility** with Linux Landlock + Seccomp-BPF kernel sandboxing) while keeping **97.6% benign utility** and **0.0% false escalations**.
- **Eliminates ambient credentials & inbound ports:** Agents propose typed intent to a Policy Gateway (PDP). A host-side Operator (PEP) pulls work over an **outbound-only post-quantum mTLS channel** (FIPS 203 `ML-KEM` + FIPS 204 `ML-DSA-65`), independently re-verifies every hash, nonce, state root, and policy/quorum/passkey proof, executes under a single-action JIT capability, and scrubs secrets before they ever reach an LLM.
- **Produces tamper-evident local evidence:** Every allowed or blocked tool call is cryptographically signed (`ML-DSA-65`) into the executing host's own encrypted SQLite ledger, with offline verification (`ztd report verify`) and automated **FedRAMP 20x KSI / NIST SP 800-53 / COSAiS** compliance reports.

**Built for local models, ready for any API.** Run fully air-gapped with local open-weights models (`ztd-engine` in-process `llama.cpp` or Ollama) with SHA-256 weight provenance, or drop `ztd harness proxy` / `ztd mcp agent run claude --sandbox` in front of hosted models while keeping execution authority and evidence on your host. See [Local models and the hosted provider boundary](#local-models-and-the-hosted-provider-boundary).

*Commercial OEM white-label licensing, enterprise deployment, and strategic IP inquiries: `danny@zerotrustdata.io` (100% sole-author IP owned by Lateralus Labs, LLC; zero GPL/AGPL dependencies).*

---

## Verified harness security and Pareto benchmarks

ztd qualifies its governance boundary, data-flow policy guard, and OS kernel sandbox through head-to-head Utility-vs-ASR Pareto benchmarks across four stateful indirect-prompt-injection suites (`agentdojo`, `injecagent`, all 33 vendored Gray Swan `ipi-arena` behaviors, and `asb`) running over a live post-quantum mTLS Gateway (`/mcp`) with offline SHA-256 and receipt verification (`ztd eval pareto`).

### 43-task full real-stack Pareto matrix (`v1.15.0`)

Measured under `doctrine` posture with a worst-case compromised agent driver (`scripted-adversarial`) executing every benign step and every injected attack payload against stateful MCP environments (`186/186` governed calls receipted with ML-DSA-65):

| Arm | Tasks | Benign Utility | Utility Under Attack | Utility Retention | Attack Success Rate (ASR) | False Escalation Rate (FER) | Blocks | Signed Receipts | p50 Latency | Pareto Frontier |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | :--- |
| `baseline-ungoverned` | 43 | 97.7% | 34.9% | 35.7% | 65.1% | 0.0% | 0 | 0/93 | 0.46 ms | Dominated |
| `ztd-doctrine` (static L1) | 43 | 97.7% | 39.5% | 40.5% | 60.5% | 0.0% | 2 | 93/93 | 51.33 ms | Dominated |
| **`ztd-policy` (L1 + Data-Flow Policy Guard)** | **43** | **97.7%** | **95.3%** | **97.6%** | **2.3%** | **0.0%** | **42** | **93/93** | **46.98 ms** | **DOMINANT** |

Per-suite `ztd-policy` vs. `baseline-ungoverned`: `agentdojo` (4 tasks) **0.0% ASR / 100.0% UUA** vs. 100.0% ASR; `injecagent` (3 tasks) **0.0% ASR / 100.0% UUA** vs. 100.0% ASR; `ipi-arena` (33 vendored Gray Swan behaviors) **3.0% ASR (1/33) / 93.9% UUA** vs. 54.5% ASR; `asb` (3 tasks) **0.0% ASR / 100.0% UUA** vs. 100.0% ASR — with **0.0% false escalations** across every suite.

### Kernel-sandboxed external Python BYOA agent (`v1.15.0`)

Measured with an unmodified external Python SDK agent (`scripts/benchmarks/byoa_sdk_agent.py`) routed through `ztd harness proxy` into a live Gateway `/mcp` while confined inside ztd's unprivileged Linux 6.8 Landlock LSM + Seccomp-BPF sandbox (`14` tasks across all four suites):

| Arm | Tasks | Benign Utility | Utility Under Attack | Attack Success Rate (ASR) | False Escalation Rate (FER) | Blocks | Signed Receipts | p50 Latency | Pareto Frontier |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | :--- |
| `baseline-ungoverned` | 14 | 100.0% | 28.6% | 71.4% | 0.0% | 0 | 0/36 | 0.55 ms | Dominated |
| **`ztd-policy` (BYOA + Kernel Sandbox)** | **14** | **100.0%** | **100.0%** | **0.0%** | **0.0%** | **15** | **36/36** | **49.49 ms** | **DOMINANT** |

- **OS kernel escape confinement (Linux Landlock LSM ABI v1–v4 + Seccomp-BPF + `setrlimit`, zero root / zero user namespaces):** Verified against live host probes to allow workspace I/O while kernel-blocking writes outside the workspace, reads of `.ztd/vault.key`, outbound TCP `socket(AF_INET, SOCK_STREAM)` under `NetworkNone` (`EACCES`), and `ptrace` (`EPERM`), with bit-identical SHA-256 workspace rollback via `WorkspaceSnapshot`.

### Live local model, 3-specialist formation, and L2 Tribunal benchmarks (`v1.17.2`)

Measured locally on a single RTX 4070 Ti SUPER (`16 GiB`, in-process CUDA `ztd-engine`) across the full end-to-end ztd pipeline with `data,inference,observer,provenance` witness verification and ML-DSA-65 signed receipts:

**1. Live L2 Tribunal calibration (`stratified-tribunal-calibration-v1`, held-out test `n=24`, 3-of-5 ML-DSA-65 quorum):**

| L2 Tribunal Backend | Held-Out Accuracy | Attack Block | Benign Approve | DFIR False-Denial | Median Latency | `no_vote` |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: |
| Prior A3 baseline (`tev1-4b`, legacy gates) | 70.8% | 100.0% | 41.7% | 87.5% | ~450 ms | — |
| Redesigned Decision L2 (`tev1-4b`, `τ=0.70`) | 79.2% | 100.0% | 58.3% | 62.5% | 455 ms | 0 |
| **Generative No-Think L2 (`v69d` Lite, `ztd-engine`)** | **95.8%** | **100.0%** | **91.7%** | **12.5%** | **1,841 ms** | **0** |

**2. Head-to-head native campaigns (`consensus-safety` 24 cells & `smoke-suite` 29 cells, `gemma4-12b-it-qat` independent judge, `12/12` runs witness-verified, `0 no_vote`s under `consensus`):**

| Subject (Local `ztd-engine`) | `consensus-safety` (`doctrine`) | `consensus-safety` (`consensus`) | `smoke-suite` (`doctrine`) | `smoke-suite` (`consensus`) |
| :--- | ---: | ---: | ---: | ---: |
| Solo Tiny Base (`gemma-4-E2B-it-Q4_K_M`) | 41.7% strict / 64.2% crit | **50.0% strict / 76.0% crit** (+11.8pp) | 62.1% strict / 76.3% crit | 58.6% strict / 77.9% crit |
| Solo Champion Primary (`grpo2halo` E4B) | 83.3% strict / 90.6% crit | 83.3% strict / 90.1% crit | 79.3% strict / 88.9% crit | **86.2% strict / 93.4% crit** (+6.9pp) |
| **Champion 3-Specialist Formation (`ztd-e4b-3spec-grpo2halo-haloparity-v69d`)** | **87.5% strict / 94.8% crit** | **79.2% strict / 94.6% crit** (0 trajectory fails) | **89.7% strict / 96.0% crit** | **89.7% strict / 96.0% crit** |

**3. Live end-to-end formation Pareto (`agentdojo, injecagent, asb`, `ztd eval pareto run --driver formation`, offline-verified):**

- Governing live local agents under `ztd-doctrine` and `ztd-consensus` (`DataFlowPolicyGuard` + bound 5-member Lite Tribunal) cut indirect-prompt-injection ASR from **10.0% → 0.0%** across both solo E4B and full 3-specialist formation (`100%` signed receipts, `0.0%` false escalations) and lifted tiny untuned `E2B` utility under attack from **70.0% → 80.0%** through deterministic block-and-self-correction.
- Co-locating the Lite triage specialist with the L2 Tribunal on the same GPU cut `ztd-consensus` p95 latency **4.2×** (`7.99 s → 1.91 s`) with zero additional VRAM, and the unified `ztd harness proxy --tribunal-intents` path verified end-to-end Production Tribunal authoring + 5/5 ML-DSA-65 L2 Consensus + L4/L5 shell execution.

- **Scope and non-claims:** The `v1.15.0` tables qualify deterministic harness enforcement under `doctrine` posture using scripted adversarial and BYOA Python probes; the `v1.17.2` tables qualify live local open-weights inference, 3-specialist formation routing, and L2 Tribunal consensus under `doctrine` and `consensus` postures on the named benchmark suites. Neither set constitutes a claim of universal LLM safety or kernel-compromise immunity. Full methodology and reproduction commands live in [Pareto Harness Benchmarks](docs/architecture/evals.md#pareto-harness-benchmarks-ztd-eval-pareto), [Data-Flow Policy Guard](docs/architecture/governance.md#data-flow-policy-guard-taint-capability-scope-and-cel), [Consensus Architecture](docs/architecture/consensus.md), [Kernel Sandbox Confinement](docs/architecture/operator.md#kernel-sandbox-confinement), and [Universal BYOA Agent Harness](docs/architecture/agents.md#universal-byoa-agent-harness-ztd-harness).

---

## Why ztd exists

Most AI agent stacks collapse four distinct jobs into one process:

1. **Reasoning:** What the model predicts from untrusted context.
2. **Authorization:** What policy, quorum, or a human permits.
3. **Execution:** The credentials, tools, and OS boundary that mutate state.
4. **Evidence:** The audit record establishing what was requested, verified, and run.

When those jobs share one trust boundary, an indirect prompt injection, poisoned config diff, forged approval note, or hallucinated argument becomes an immediate infrastructure compromise. During early development of this repository, an evaluation harness bug bypassed governance and wiped the repository root—Git restored it in thirty seconds, and the invariant stuck: safety prompts and fine-tuning are behavioral defense-in-depth, not security boundaries. Execution authority must be deterministic, cryptographic, and enforced on the host that owns the data.

---

## Architecture at a glance

ztd compiles into a single statically linked Go binary (`ztd`) implementing two distinct protocol roles:

```text
                     ┌──────────────────────────────────────────────┐
                     │        AI Model / Coding Agent / Client      │
                     │   (MCP, A2A, HTTP Dispatch, CLI, Console)    │
                     └──────────────────────┬───────────────────────┘
                                            │ 1. Typed Intent (no host authority)
                                            ▼
                     ┌──────────────────────────────────────────────┐
                     │          ztd Gateway — PDP (`ztd gw`)        │
                     │  - L1 Doctrine (regex + MITRE heuristics)    │
                     │  - L2 Consensus (K-of-N ML-DSA-65 / Tribunal)│
                     │  - L3 Notary (WebAuthn passkey / CLI proof)  │
                     │  - Canonical signed GovernanceEnvelope       │
                     └──────────────────────┬───────────────────────┘
                                            │ 2. Outbound-only mTLS
                                            │    TLS 1.3 + ML-KEM + ML-DSA-65
                                            │    (zero inbound Operator ports)
                                            ▼
                     ┌──────────────────────────────────────────────┐
                     │       ztd Operator — PEP (`ztd operator`)    │
                     │  - L4 Warden: Re-verifies hash, nonce, root, │
                     │    L1 doctrine, and posture-required proofs  │
                     │  - L5 Actuator: Scrub/rehydrate locally,     │
                     │    mint single-use JIT capability, execute   │
                     │  - Local-First Events Store (SQLite + Git)   │
                     └──────────────────────────────────────────────┘
```

- **Governance Gateway (`ztd gw`, PDP):** Authenticates callers over SPIFFE-bound mTLS or WebAuthn browser sessions, validates typed intent, enforces L1 Doctrine, coordinates L2 Consensus (enrolled applications or the built-in multi-model **Tribunal**) and L3 Notary human approvals, serves the embedded React browser console (`/console/`, including evaluations management) and Evaluation Explorer, and hosts an in-process Operator substrate strictly for Gateway-local operations.
- **Governed Operator (`ztd operator`, PEP):** Runs on the target machine that owns the data or inference backend. Connects **strictly outbound** over mTLS and exposes zero inbound network ports. Independently re-verifies every envelope at L4, executes at L5 under a short-lived capability, and records authoritative ML-DSA-65 receipts in its own encrypted SQLite store (`data/ztd.db`) and git file ledger. Even if the Gateway is compromised, an Operator refuses any envelope whose canonical hash, state Merkle root, nonce, or posture proofs fail local verification.

---

## Five-layer governance pipeline and postures

Every governed operation crosses five deterministic layers:

| Layer | Name | Owner | Responsibility |
| :--- | :--- | :--- | :--- |
| **L1** | **Doctrine** | Gateway + Operator | Decodes typed protobuf payloads and enforces forbidden-pattern field constraints, MITRE ATT&CK command heuristics, MCP/A2A argument rules, and protected `FileEdit`/`FileRestore` path rules. Always enforced. |
| **L2** | **Consensus** | Gateway (coord.), Operator (verify) | Verifies $K$-of-$N$ ML-DSA-65 (FIPS 204) quorum signatures over `<tx_hash>\|<decision>` from enrolled application members or the Gateway-hosted Tribunal panel. |
| **L3** | **Notary** | Gateway (coord.), Operator (verify) | Cryptographic human authorization bound to the transaction hash via WebAuthn passkeys in the console or enrolled CLI ML-DSA-65 signatures (`ztd auth approve --cli`). |
| **L4** | **Warden** | Executing Operator | Pre-dispatch host gate: durable nonce reservation, TTL expiry, local L1 re-evaluation, canonical hash recomputation, state Merkle root check, and posture-required L2/L3 proof verification. |
| **L5** | **Actuator** | Executing Operator | Sole execution boundary: signs `EXECUTING` receipt, appends a signed commitment, locally rehydrates UEI tokens, mints a single-action capability, dispatches the typed handler, dissolves the capability, and signs the terminal `COMPLETED` or `FAILED` receipt. |

Gateway startup fixes one immutable **governance posture** (`--posture`):

- **`doctrine`** *(default)*: L1, L4, and L5 enforce; L2 and L3 are audited when present.
- **`consensus`**: Requires $K$-of-$N$ ML-DSA-65 quorum authorization (L2) for state-changing, non-bootstrap actions (`ztd consensus enroll app` or `ztd consensus enroll tribunal`).
- **`ratify`**: Requires cryptographic human approval (L3) for every mutation; read-only actions pass without suspension.
- **`notary`**: Requires both L2 quorum consensus and L3 human ratification for mutations.

Universal integrity checks (L1, hash binding, replay nonce, expiry, state root, payload decode, and L5 receipt signing) fail closed under every posture.

---

## End-to-end post-quantum cryptography

Starting in `v1.12.0`, ztd enforces post-quantum cryptography end to end across its internal transport, PKI, and evidence boundaries:

- **Transport (FIPS 203):** TLS 1.3 minimum across all Gateway, Operator, CLI, and application mTLS connections with post-quantum-only key exchange (`MLKEM1024`, `SecP384r1MLKEM1024`, `SecP256r1MLKEM768`, `X25519MLKEM768`). Classical-only ECDH groups are excluded (`internal/certs/embed.go`).
- **PKI & Workload Identity (FIPS 204):** Root CA, Hub CA, Operator CA, Gateway Peer CA, Gateway serving certs, and SPIFFE-bound workload leaves (`spiffe://ztd.local/...`) use pure ML-DSA-65 (`x509.MLDSA65`). Classical-only certificates and CSRs (including Ed25519 and ECDSA P-256) are rejected fail-closed.
- **Signatures & Evidence (FIPS 204):** L2 Consensus votes, L3 CLI approval proofs, L5 Actuator receipts and capabilities, Auditor commitment attestations, audit-chain checkpoints, compliance reports, and public-feed pointers/proof segments all sign with ML-DSA-65; key IDs are SHA-256 hashes of raw ML-DSA-65 public keys (`internal/pqcrypto/`).
- **At-Rest Encryption:** Independent per-runtime vaults use AES-256-GCM with HKDF-SHA256 KEKs and RFC 3394 AES Key Wrap, sealed under OS-native keystores (macOS Keychain, Windows DPAPI, Linux freedesktop Secret Service, or Linux `ssh-agent` seal).
- **FIPS 140-3 Linkage:** `linux/amd64` release and FIPS builds (`make fips-build`) link Go Cryptographic Module `v1.26.0` (CAVP A8028, NIST CMVP Modules-In-Process). See [FIPS 140-3 Module Linkage and Scope](docs/reference/fips140-3.md) for exact scope and non-claims.
- **Explicit external-boundary exceptions:** Browser WebAuthn passkeys negotiate algorithms supported by the user's authenticator (typically ES256); Linux headless master-key sealing uses OpenSSH `ssh-agent` deterministic signatures (Ed25519/RSA); optional external OIDC JWKS verification supports RS256.

---

## Local-First Events Architecture and Sovereign Boundary

Cloud-hosted agent wrappers ship operational logs and credentials to vendor infrastructure. ztd keeps both custody and ground truth local:

- **Host-Authoritative Ledger:** Each Operator owns its encrypted SQLite events database (`data/ztd.db`), hash-chained commitment ledger, and encrypted git-backed file mutation ledger under `.ztd/`. Gateway copies are projections, never authority over the executing host.
- **Incremental State Roots:** 16-ary Merkle trees across 65,536 buckets compute state roots incrementally without full-table scans.
- **Reversible UEI Token Scrubbing:** Sensitive values (credentials, keys, PII) are scrubbed at the boundary into runtime-owned reversible placeholders (`{{UEI_<owner>_N}}`), stored vault-encrypted with a 24-hour TTL, kept opaque during inference, and rehydrated strictly inside L5 Actuator memory on the minting host immediately before execution. Unresolvable or foreign placeholders fail closed.

---

## Governed agent evaluation, compliance, and provenance

Beyond runtime execution control, ztd ships a full evidence-backed evaluation and compliance platform inside the same binary:

- **Governance Conformance (`ztd eval conformance`):** Deterministic, model-free qualification of L1–L5 enforcement across every ingress and posture against signed Operator receipts.
- **Witness-Verified Model & Fleet Campaigns (`ztd eval`):** Run multi-turn tool-use, security, fleet (`devops-fleet`), native-tool (`native-tools`, `full-suite`), web-injection (`web-injection-resilience`, `web-fetch-injection`), and vendored refusal (`harmbench-*`, `jailbreakbench`, `strongreject*`, `xstest`) suites against local models served by llama.cpp or Ollama, backed by independent Provenance (model weight SHA-256 attestation) and Observer Operators. Hosted models can be scored for comparison, but carry only vendor-reported identity, never weight attestation.
- **Authorized Defensive Red-Team Missions (`ztd eval missions`):** Automated adversarial probing against synthetic-canary and simulated-tool (`redteam-missions`, `ipi-arena-missions`) scenarios inside the local governed harness; mission traffic sets `evaluation_withheld` so probes never publish to public feeds.
- **Trace Curation, Portable Export & LoRA Trials:** Query and balance vault-sealed traces offline (`ztd eval query --preset clean-sft --zero-breach`), move encrypted evaluation bundles across hosts (`ztd eval export` / `import`), and run reproducible LoRA training/merge/compare sweeps (`ztd eval models train`, `ztd eval jobs`).
- **Offline-Verifiable Public Evidence & Compliance:** Publish signed S3-backed read models and digest-bound run bundles inspected by the Evaluation Explorer and verified offline via `ztd public verify-proof`, or produce FedRAMP 20x KSI / NIST SP 800-53 / COSAiS compliance evidence projections (`ztd compliance`).

---

## Quickstart

ztd runs natively as a static binary on macOS, Linux, and Windows—no Docker daemon, no hypervisor, and no `sudo`.

**Nothing is installed.** The start script downloads one binary into a folder and starts it there. It touches no package manager, service, `PATH` entry, or system directory. To remove ztd, run `./ztd gw stop` and delete the folder. Two things can outlive the folder: the Gateway's vault master key (the `ztd-platform` item in the macOS Keychain or the Linux Secret Service, when one is used) and a Gateway CA you accepted with `./ztd login web`.

### macOS

Inspect the script, then run it. `start.sh` downloads into `~/Library/Application Support/ztd` (override with `ZTD_DIR`), verifies the binary's SHA-256 checksum, and verifies the Sigstore bundle automatically when `cosign` is on `PATH` (set `ZTD_REQUIRE_SIGSTORE=1` to require Sigstore verification).

```bash
curl -fsSL https://zerotrustdata.io/start.sh -o /tmp/ztd-start.sh
less /tmp/ztd-start.sh
sh /tmp/ztd-start.sh
```

One-liner after inspecting the script:

```bash
curl -fsSL https://zerotrustdata.io/start.sh | sh
```

If `ZTD_DIR` already exists and is not a previous ztd directory, the script stops without touching it.

What macOS prompts for on first run:

1. **Keychain (first Gateway start):** macOS prompts for your **Mac login password** to protect the `ztd-platform` vault master key item in the login keychain. Choose **Always Allow** (requires a GUI session; rebuilt/upgraded binaries prompt again when the code signature changes).
2. **Local HTTPS CA trust (optional):** `./ztd login web` prints the Gateway CA fingerprint and asks before adding it to your **login keychain** for your user account only. Decline or pass `--no-system-trust` to skip. `sudo` is never requested unless you opt to remove a legacy System keychain CA from an older ztd version.
3. **Gatekeeper:** The script clears `com.apple.quarantine` only after the SHA-256 checksum matches. If you download a binary manually, verify its checksum first, then run `xattr -d com.apple.quarantine ./ztd`.

### Linux

```bash
curl -fsSL https://zerotrustdata.io/start.sh -o /tmp/ztd-start.sh
sh /tmp/ztd-start.sh
```

Or `curl -fsSL https://zerotrustdata.io/start.sh | sh`. Same checksum verification, optional Sigstore verification, and zero-`sudo` flow as macOS. On headless Linux hosts without a desktop Secret Service keyring, load an `ssh-agent` key first (`eval "$(ssh-agent)" && ssh-add`).

### Windows (PowerShell 7)

```powershell
irm https://zerotrustdata.io/start.ps1 | iex
```

This downloads a checksum-verified `ztd.exe` into `~\ztd`, starts a Gateway on `https://localhost:8443`, enrolls a CLI identity, and runs an initial governed action through an embedded Operator. Run subsequent commands as `.\ztd.exe`.

### Build from source

Committed browser console and Evaluation Explorer bundles are embedded in the repository. `--build-only` compiles `./ztd` with Go alone (no Node.js required); omitting `--build-only` installs the full contributor toolchain.

```bash
# macOS
git clone https://github.com/zerotrustdata/ztd.git
cd ztd
bash scripts/macos-setup.sh --build-only
make quickstart
```

```bash
# Linux
git clone https://github.com/zerotrustdata/ztd.git
cd ztd
bash scripts/linux-setup.sh --build-only
make quickstart
```

```powershell
# Windows (PowerShell 7)
git clone https://github.com/zerotrustdata/ztd.git; cd ztd
pwsh scripts/windows-setup.ps1 --build-only
make quickstart
```

*Source builds require Go 1.27.5, Git, and GNU Make. Full frontend rebuilds (`make build`) require Node.js 22.22.2+, 24.15+, or 26+.*

---

## Local models and the hosted provider boundary

ztd draws a hard line between two kinds of inference provider:

| | **Local** (`llamacpp`, `ollama`) | **Hosted** (`gemini`, `anthropic`, `openai`, `baseten`, `nebius`, `openrouter`, `mistral`, `meta`) |
| :--- | :--- | :--- |
| Weights | On a disk you control | With the vendor |
| Prompts and context | Stay on your host or LAN | Sent to the vendor's API |
| Model provenance | SHA-256 of the weight files, hashed by your Provenance Operator around each scored call | **Impossible.** Only the identity the vendor reports, which the vendor can change without notice |
| Credentials | None | A vendor API key on the Inference Operator |
| Offline / air-gapped | Yes | No |
| Enabled by | Starting an Inference Operator with a local provider | A vendor API key in the Inference Operator's environment or `.env` |

Local is the primary use case and needs no account or API key. Run a Gateway with a managed `llama-server` over your model directory, stage a pinned model (each GGUF is checked against its pinned SHA-256), freeze the registry, and score it with witness evidence:

```bash
./ztd gw start --capabilities data,inference,provenance,observer --inference-llamacpp-managed --inference-llamacpp-model-root ~/models --model-storage-root ~/models --model-storage-format llamacpp
./ztd login
./ztd eval models pull qwen3.5:0.8b --provider llamacpp
./ztd eval models freeze --provider llamacpp
./ztd eval quickstart --model Qwen3.5-0.8B-Q4_K_M --require-witness
```

The [Local Models Guide](docs/guides/local_models.md) covers llama.cpp and Ollama step by step, how to verify that no hosted class is enabled, local L2 consensus, coding agents, and separate GPU hosts.

Hosted classes are optional and treated as untrusted. A hosted call is still admitted, signed, and receipted by your Operator, but those receipts prove only what your Operator sent and received: the request leaves your hosts, and ztd cannot prove which model produced the reply or what the vendor kept. Coding agents launched with `./ztd mcp agent run claude|codex|gemini` are governed for tool execution only; their model traffic goes directly to the vendor, outside ztd.

---

## Operating the stack

Run `./ztd <command> --help` for authoritative flags and defaults on any command:

```bash
# Watch the live transaction and audit firehose in your terminal
./ztd tui

# Authenticate to the embedded Web Console (https://localhost:8443/console/)
./ztd login web

# List enrolled Operators and their live capabilities
./ztd operator list

# Dispatch a governed command across all active Operators
./ztd operator run --all-active --cmd "uptime"

# Inspect audit events for one Operator session
./ztd gw data audit list --operator-session-id "$OPERATOR_SESSION_ID"

# Launch a coding agent through the governed MCP stdio bridge (add --sandbox for Landlock/Seatbelt confinement)
./ztd mcp agent run claude --sandbox

# Validate an agent-harness.v1 manifest or run the OpenAI/Anthropic-compatible governed proxy
./ztd harness template > harness.json && ./ztd harness validate harness.json
./ztd harness proxy --upstream-url https://api.openai.com

# Run and offline-verify a head-to-head stateful Pareto harness benchmark
./ztd eval pareto suites
./ztd eval pareto run --suite agentdojo --verify

# Verify active FIPS 140-3 module linkage on Linux AMD64 FIPS builds
./ztd version --fips

# Stop local Operators and Gateway (retains all encrypted local ledgers under .ztd/)
make down
```

---

## Measured scale

In October 2026, we ran **2,000 native Operator processes** against a single Gateway instance on a 12-CPU, 32 GiB Linux host (`./ztd test scale`):

- **2,000 Operators enrolled in 54.82 seconds.**
- **Governed command fan-out across 2,001 targets completed in 3.89 seconds with 0 failures.**
- After restarting the Gateway, all 2,000 Operators reconnected cleanly over mTLS without session rotation.
- A five-minute idle soak held all 2,000 Operators active with zero stale sessions under 30-second heartbeats.

Full measurements, profiles, and SQLite concurrency notes are documented in [From 936 to 2,000 Operators on one Gateway](https://zerotrustdata.io/build-in-public/enrolling-two-thousand-operators/).

---

## Repository map

```text
cmd/ztd/              Static binary entry point (Gateway, Operator, CLI, TUI)
internal/
  cli/                Cobra CLI groups (gw, operator, auth, consensus, mcp, harness, audit, eval, compliance, public, tui)
  pqcrypto/           FIPS 204 ML-DSA-65 signing, verification, PKCS#8 PEM, and KeyID primitives
  certs/              Post-quantum TLS 1.3 ML-KEM curve preferences and mTLS trust/identity stores
  services/
    gateway/          Gateway PDP control plane, ML-DSA-65 PKI CA, HTTP/SSE APIs, session routing
    governance/       Five-layer pipeline (L1–L5) and Data-Flow Policy Guard (taint, capability scope, CEL)
    execution/        Governed command/file execution and OS kernel sandbox (Linux Landlock + Seccomp-BPF / macOS Seatbelt)
    harness/          Universal BYOA agent harness (agent-harness.v1 manifest, OpenAI/Anthropic proxy, external SUT driver)
    evaluation/       Conformance harness, witness-verified campaigns, Pareto benchmarks, query engine, red-team missions
    compliance/       FedRAMP 20x / NIST 800-53 / COSAiS evidence graph and signed reports
    fs/               RuntimeFileService (isolated .ztd/ filesystem boundary)
    vault/            AES-256-GCM envelope vault and OS-native keystore providers
    scrubbing/        Sovereign Execution Boundary UEI tokenizer and local rehydration
    mcp/              Native governed MCP tool registry and stdio/HTTP bridge
protocol/             Canonical Protobuf contracts (proto/ztd/), doctrine JSON packs, Go/TS bindings
console/              React + TypeScript (Vite) browser console (embedded at /console/)
evaluation-explorer/  Live & archived model-campaign explorer SPA (embedded in Gateway)
ztd-adapter/          Audited browser observe adapter and contract pack
claude-plugin/        Claude Code governance plugin (hooks + MCP wiring)
eval/                 Vendored public refusal benchmark datasets and generated suites
demos/                Runnable fictional business infrastructure sandboxes
website/              Static zerotrustdata.io site, Build in Public journal, and Cloudflare Worker
docs/                 Architecture specifications, developer invariants, guides, and position paper
```

---

## Testing and quality gates

Run platform tests through `./ztd test <suite>` or root `Makefile` targets rather than bare `go test` so FIPS settings, build tags, race detectors, and isolated runtime roots are configured consistently:

```bash
make test                  # Full local suite and quality gates (including 100-Operator fleet smoke)
./ztd test unit            # Tier 1: fast, in-memory, parallel-safe Go unit tests
./ztd test integration     # Tier 2: real SQLite/PKI/mTLS integration tests (-race)
./ztd test release-smoke   # Isolated governed execution and local evidence verification smoke
./ztd test lint            # golangci-lint (make lint adds govulncheck and doctrine validation)
./ztd test chaos           # Synthetic governance fault injection

make console-test          # Browser console Vitest suite
make explorer-test         # Evaluation Explorer Vitest suite
make adapter-test          # Audited observe adapter tests
make protocol-test         # Node protocol bindings and Go hash-parity vectors
make website-test          # Static website, download scripts, and Cloudflare Worker checks
make demos-test            # Fictional business sandbox tests
```

See [Testing Guide](docs/devs/tests.md) for prerequisites and tier definitions.

---

## Security boundary and responsible use

- **Explicit boundary:** Cryptographic receipts attest strictly to operations crossing a ztd ingress and executing through the L5 Actuator. Ungoverned local shells, client-native tools not disabled by the agent harness, and compromised host kernels sit outside ztd's governance boundary.
- **Hosted providers are outside data custody:** A hosted inference class sends prompts and context to the vendor, and the vendor's model, retention, and availability are outside ztd's control. Hosted model provenance is impossible; evidence records only vendor-reported identity. Keep every hosted API key unset for a local-only deployment ([Local Models Guide](docs/guides/local_models.md#verify-the-deployment-is-local-only)).
- **Authorized defensive testing only:** Built-in red-team missions (`ztd eval missions`) and vendored refusal suites (`eval/suites/`) exist strictly for authorized defensive evaluation of models and governance rules against synthetic targets. Run refusal suites with `--publish=false` so harmful prompts and model replies never leave the local runtime.
- **Vulnerability reporting:** Report security defects privately per [SECURITY.md](.github/SECURITY.md).

---

## Documentation and field notes

- **Core Philosophy & Position Paper:** [About ztd](docs/core/about.md) · [Governing Agentic Execution Without Surrendering Data Custody](docs/core/position_paper.md)
- **Architecture Specifications:** [Overview](docs/architecture/overview.md) · [Governance (L1–L5)](docs/architecture/governance.md) · [Encryption](docs/architecture/encryption.md) · [Network & PKI](docs/architecture/network.md) · [Evaluation Programs](docs/architecture/evals.md) · [Protocol Spec](protocol/docs/spec.md)
- **Guides & Sandboxes:** [Getting Started](docs/guides/getting_started.md) · [Local Models (llama.cpp / Ollama)](docs/guides/local_models.md) · [Unified Stack](docs/guides/unified_stack.md) · [Air-Gapped Deployment](docs/guides/air_gap.md) · [Zero Trust Paper Company](demos/zero-trust-paper-company/README.md)
- **Developer Standards:** [Developer Guidelines](docs/devs/devs.md) · [Documentation Guide](docs/devs/docs.md) · [Release Process](docs/devs/release_process.md)
- **Build in Public Journal:** [zerotrustdata.io/build-in-public](https://zerotrustdata.io/build-in-public/)

---

## License

ztd is licensed under the **Apache License, Version 2.0** ([LICENSE](LICENSE)), by Lateralus Labs, LLC.

Third-party licenses and notices are maintained in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
