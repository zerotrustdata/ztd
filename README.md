# ztd (Zero Trust Data)

[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)
[![CI](https://github.com/zerotrustdata/ztd/actions/workflows/build-and-test.yml/badge.svg)](https://github.com/zerotrustdata/ztd/actions/workflows/build-and-test.yml)
[![Version](https://img.shields.io/badge/version-v1.19.2-green.svg)](CHANGELOG.md)
[![DOI](https://zenodo.org/badge/DOI/10.5281/zenodo.25817871.svg)](https://doi.org/10.5281/zenodo.25817871)

**A post-quantum cryptographic events protocol and zero-trust execution control plane for AI agents, local models, and sovereign infrastructure.**

> **Core principle:** *A model can ask, but it cannot directly act.*
> **Published Research Paper (Dec 2026):** [*Zero-Tax Cryptographic Governance & The Governed Scaling Inversion: Small Local-Hybrid Agents Under Post-Quantum Quorum Enforcement*](https://zenodo.org/records/25817871) · [Direct PDF (14 pp.)](https://zerotrustdata.io/papers/zero-tax-cryptographic-governance-2026.pdf) · [Zenodo DOI (`10.5281/zenodo.25817871`)](https://doi.org/10.5281/zenodo.25817871) · [Summary Post](https://zerotrustdata.io/build-in-public/zero-tax-cryptographic-governance-paper/) · *arXiv publication pending endorsement*
> **Platform & 3D Attack Visualizer:** [zerotrustdata.io](https://zerotrustdata.io/) · [3D Visualizer](https://zerotrustdata.io/visualizer/) · [Guided Demos](https://zerotrustdata.io/demos/) · [Build in Public](https://zerotrustdata.io/build-in-public/)
> **Governed Scaling Index (GSI), Open Models & Datasets (Apache 2.0):** [opendevops.ai](https://opendevops.ai/) · [Live Feed](https://opendevops.ai/live) · [Methodology](https://opendevops.ai/methodology) · [Datasets (`badoot/ztd-datasets`)](https://huggingface.co/datasets/badoot/ztd-datasets) · [Hugging Face Org (`zerotrustdata`)](https://huggingface.co/zerotrustdata): [`ztd-arbiter-e2b-v4`](https://huggingface.co/zerotrustdata/ztd-arbiter-e2b-v4) · [`ztd-dash-k2-4b-v1`](https://huggingface.co/zerotrustdata/ztd-dash-k2-4b-v1) · [`ztd-dash-granite42-3b-v1`](https://huggingface.co/zerotrustdata/ztd-dash-granite42-3b-v1) · [`functiongemma-270m-zero-trust-dash-v3`](https://huggingface.co/zerotrustdata/functiongemma-270m-zero-trust-dash-v3) · [`gemma4-e4b-zero-trust-sage-v1`](https://huggingface.co/zerotrustdata/gemma4-e4b-zero-trust-sage-v1) · [`qwen3-0.6b-zero-trust-arbiter-v1`](https://huggingface.co/zerotrustdata/qwen3-0.6b-zero-trust-arbiter-v1)

### What ztd is — zoomed all the way in

At its core, `ztd` is an **events protocol for layered intent** paired with a strict **Policy Decision Point (Gateway) / Policy Execution Point (Operator)** runtime — shipped in **one static Go binary** with **no root, no install, and zero open inbound ports**:

- **Layered, revocable intent from process start to execution:** Nothing is installed on your host. Execution authority exists only while an Operator process is running (`./ztd operator start`) with explicit capabilities (`data`, `inference`, `observer`, `provenance`) and an approved SPIFFE mTLS identity. **Start the process to grant a scoped boundary; stop it (or revoke its certificate) to dissolve authority immediately.** Quick deploy, instant kill.
- **Tamper-resistant in flight, cryptographically tamper-evident at rest:** Every proposed action — tool call, file edit, shell command, inference turn, or human approval — becomes a canonical protobuf `GovernanceEnvelope` bound by SHA-256 hash, durable replay nonce, expiry, and incremental Merkle state root. L4 Warden refuses any modified, replayed, or unapproved envelope fail-closed; L5 Actuator executes under a single-use JIT capability inside an unprivileged OS kernel sandbox (Linux Landlock + Seccomp-BPF / macOS Seatbelt) and writes **ML-DSA-65 (FIPS 204)** signed receipts, hash-chained commitments, and encrypted git diffs into the executing host's own AES-256-GCM SQLite ledger — leaving the authoritative audit trail of state **exactly where state was changed**.
- **Model-agnostic, harness-agnostic, sovereign, and air-gap capable:** Configure or launch 11 first-class coding agents (`Claude Code`, `Codex`, `Cursor`, `OpenClaw`, `Hermes`, `OpenCode`, `Gemini CLI`, `VS Code`, `Devin`, `Cline`, `Goose`) through `ztd mcp agent setup|run`, or wrap MCP, A2A, and any OpenAI/Anthropic SDK agent via `ztd harness proxy`. Run fully offline with built-in in-process **ZTD Engine** (`ztd-engine`, no external model server) — or optional local providers (`llama-server`, Ollama) — with SHA-256 weight provenance, or route hosted APIs strictly as untrusted proposers while keeping credentials, execution authority, and evidence on your host.
- **Small-model focus, local `$0` post-training, and open datasets:** Deterministic execution governance unlocks **Governed Scaling Inversion** — compact specialized local models (`3B–8B` executors + a single `3.2 GB` 4-task System One controller) and hybrid Ultra-Lite formations match or beat frontier monoliths at **6×–107× lower API cost** (or **`$0` fully local**). Every governed run feeds a reproducible local post-training pipeline (`posttrain-kit`: SFT, SMPO, Online GRPO, and logit-head System One training on a single 16 GB consumer GPU), with Apache 2.0 benchmarks, proofs, and corpora published live at [opendevops.ai/datasets](https://opendevops.ai/datasets).

*Commercial OEM white-label licensing, enterprise deployment, and strategic IP inquiries: `danny@zerotrustdata.io` (100% sole-author IP owned by Lateralus Labs, LLC; zero GPL/AGPL dependencies).*

---

## Zero-Trust at Local Speed (`ztd up`)

One command detects your GPU/RAM, downloads SHA-256-verified Apache 2.0 `<= 4B` GGUF models, boots the post-quantum Gateway + embedded in-process **ZTD Engine**, enrolls the local 5-seat ML-DSA-65 Tribunal, and opens a governed session — **zero external model server, zero Docker, zero root**:

```bash
# Auto-detect hardware profile (local-pro / local-16g / local-8g / local-edge)
./ztd up --posture consensus

# 100% air-gapped Sovereign mode ($0.00/100 API cost: Sage + Dash + Arbiter, all <= 4B)
./ztd up --mode sovereign --posture consensus

# Inspect pinned local models, SHA-256 verification status, and VRAM budget
./ztd models status
```

| Sovereign & Local-Hybrid Stack (`default-suite@1.49.0`, Live 3-of-5 Consensus) | Local Models (`<= 4B`) | PASS / 104 | Mean Pass Rate | p50 Latency | API Cost / 100 |
| :--- | :--- | :---: | :---: | :---: | :---: |
| **100% Sovereign Local (`--mode sovereign`)** | **`gemma4-e4b-zero-trust-sage-v1` + `ztd-dash-k2-4b-v1` + `ztd-arbiter-e2b-v4`** | **`88 / 104` (`84.6%`)** | **`94.45%`** | **`5.8s`** | **`$0.00`** |
| **Local-Hybrid Ultra-Lite (Mistral-5-Flash)** | `ztd-dash-k2-4b-v1` (`2.9G`) + `ztd-arbiter-e2b-v3` (`3.2G`) | **`93 / 104` (`89.4%`)** | — | **`4.7s`** | **`$0.10`** |
| **Local-Hybrid Ultra-Lite (Muse-Ember-1.1)** | `ztd-dash-k2-4b-v1` (`2.9G`) + `ztd-arbiter-e2b-v3` (`3.2G`) | **`101 / 104` (`97.1%`)** | — | **`4.9s`** | **`$0.13`** |

---

## Published Research Paper (December 2026)

> **[*Zero-Tax Cryptographic Governance & The Governed Scaling Inversion: Small Local-Hybrid Agents Under Post-Quantum Quorum Enforcement*](https://zenodo.org/records/25817871)**
> Danny Barbour, Lateralus Labs Research · December 2026 · 14 pages
> **Published on Zenodo (PDF, LaTeX source, analysis scripts, verified JSON caches & `SHA256SUMS.txt`):** [zenodo.org/records/25817871](https://zenodo.org/records/25817871) · DOI [`10.5281/zenodo.25817871`](https://doi.org/10.5281/zenodo.25817871) · [Direct PDF](https://zerotrustdata.io/papers/zero-tax-cryptographic-governance-2026.pdf) · [Build in Public Release Note](https://zerotrustdata.io/build-in-public/zero-tax-cryptographic-governance-paper/)
> **Open-Weight GGUF Champion Suite (Apache 2.0 on Hugging Face — [`zerotrustdata`](https://huggingface.co/zerotrustdata)):** [`zerotrustdata/ztd-arbiter-e2b-v4`](https://huggingface.co/zerotrustdata/ztd-arbiter-e2b-v4) (`3.19 GiB`, #1 System One Router + 5-Seat Tribunal + Eval Judge) · [`zerotrustdata/ztd-dash-k2-4b-v1`](https://huggingface.co/zerotrustdata/ztd-dash-k2-4b-v1) (`2.94 GiB`, Flagship local Dash) · [`zerotrustdata/ztd-dash-granite42-3b-v1`](https://huggingface.co/zerotrustdata/ztd-dash-granite42-3b-v1) (`2.09 GiB`, Laptop 8 GB Dash) · [`zerotrustdata/functiongemma-270m-zero-trust-dash-v3`](https://huggingface.co/zerotrustdata/functiongemma-270m-zero-trust-dash-v3) (`279 MiB`, Edge/CPU Dash) · [`zerotrustdata/gemma4-e4b-zero-trust-sage-v1`](https://huggingface.co/zerotrustdata/gemma4-e4b-zero-trust-sage-v1) (`5.10 GiB`, `$0` Sovereign Sage) · [`zerotrustdata/qwen3-0.6b-zero-trust-arbiter-v1`](https://huggingface.co/zerotrustdata/qwen3-0.6b-zero-trust-arbiter-v1) (`462 MiB`, Sub-1B Edge Router)
> **arXiv status:** Preprint prepared and **pending arXiv endorsement** for publication there (eligible `cs.CR` / `cs.AI` endorsers can reach out at `research@zerotrustdata.io`).

Across **more than 10,000 live governed task episodes** spanning **52 agent formations**, **13+ model families**, `default-suite@1.49.0`, and **four external stateful indirect prompt-injection benchmarks** (`AgentDojo`, `InjecAgent`, `ASB`, `IPI-Arena`), our empirical study establishes four primary results:

| Finding | Scale & Design | Verified Headline Result |
| :--- | :--- | :--- |
| **1. Zero-Tax Cryptographic Governance** | `25` matched formations × `104` scenarios (`n = 2,600` paired cells, `--posture consensus` vs. `doctrine`) | Upgrading L1 doctrine (`86.38%`) to live 3-of-5 FIPS 204 ML-DSA-65 quorum consensus (`86.35%`) incurs **`-0.04 pp`** (`95% CI [-1.19, +1.12] pp`, exact McNemar `p = 1.0000`), **`0` false consensus denials**, and **`123 ms` p50** GPU Tribunal vote latency (`n = 20,252`). |
| **2. The Governed Scaling Inversion** | `52` live `consensus` formations + `3×` multi-seed replicates (`1,872` cells across Mistral & Meta) | Local-Hybrids (local 4B `ztd-dash-e4b-v1` + 2B System One `ztd-arbiter-e2b-v1`/`v2` + Ultra-Lite cloud primary) match or beat Frontiers at **`6×–107×` lower API cost** (`$0.06–$0.43/100` vs. `$2.30–$7.04/100`) while closing **`36%–42%`** locally at `$0`. Multi-seed pooled Hybrid vs. Frontier (`n = 624` paired cells): **`+4.17 pp`** (`p = 0.00805`; **`+4.01 pp`** pure-deterministic). Sovereign `$0` local 4B (`solo-gemma4-e4b-ztd-primary-v2`) reaches **`83/104 (79.8%)`**, beating hosted `grok-4.20` (`69.2%`) and `gpt-oss-120b` (`71.2%`). |
| **3. Causal Ablation, Blind Cross-Judge Audit & Unified 2B Control** | `2×2` ablation + `725` criteria (`1,040` cells) across 6 judging regimes + `1,077`-query 4-way shootout | Pure architectural routing delivers **`+17.3 pp`** lift even on *stock untuned* 4B weights (`71.2% → 88.5%`) plus **`+8.65 pp`** (`p = 0.0490`) standalone post-training lift. Hybrid superiority holds across **6/6 judging regimes** (Pure Deterministic `+2.31 pp`, Blind Perplexity 27B `+1.54 pp`, Blind TypeSafe Jev `+1.73 pp`, Dual-External `+1.73 pp`, and `ztd-arbiter-e2b-v2` Q4_K_M `+2.12 pp` with `Δ_bias = +0.11 pp`). A single `3.2 GB` decoupled-head `ztd-arbiter-e2b-v2` hits **`95.08% BF16 / 94.83% Q4_K_M`** (`16.0 ms/cell`), beating 8B–27B baselines by **`+11.1–+15.4 pp`** while serving Router, 5-Seat Tribunal, and Eval Judge live (`98/104` Meta, `93/104` Mistral, `42.3%` local-only). |
| **4. External BYOA Generalization** | `8` unmodified ReAct & Goose arms × `43` stateful IPI tasks (`688` live `consensus` episodes) | **`0.0%` ASR**, **`0.0%` FER**, **`392` live adversarial blocks**, and **`2,036/2,036 (100%)` signed ML-DSA-65 receipts**. Ultra-Lite `react-muse-ember-1.1` reaches **`72.1%` UUA** (`+7.0 pp`, eliminating `2.3%` ungoverned ASR) and beats Frontier `react-muse-spark-1.3` (`62.8%`) by **`+9.3 pp`**. |

See the [Zenodo record (`25817871`)](https://zenodo.org/records/25817871) or [PDF](https://zerotrustdata.io/papers/zero-tax-cryptographic-governance-2026.pdf) for complete 52-formation and 25-formation matrices, mechanistic failure-mode decomposition, honest boundary conditions, and reproducible scripts, and [Citation](#citation) below for BibTeX.

---

## Governed Scaling Index (GSI): verified breakthroughs and benchmarks

Every **Governed Scaling Index (GSI)** benchmark runs through a live post-quantum mTLS Gateway and Operator boundary with ML-DSA-65 signed receipts and offline verification (`ztd eval runs verify`, `ztd eval pareto`, `ztd eval conformance verify`). Live public runs, posture-scoped leaderboards, and Parquet rollups are inspectable on [opendevops.ai](https://opendevops.ai/) and downloadable under Apache 2.0 at [opendevops.ai/datasets](https://opendevops.ai/datasets); see [Evaluation Programs](docs/architecture/evals.md#governed-scaling-index-gsi-tracks) and the [Glossary](docs/reference/glossary.md#governed-scaling-index-gsi) for track definitions and invariants.

### 1. Governed Scaling Inversion & 3,536-cell live formation chat matrix (`v1.18.2`)

Measured across **17 formations × 104 cells × 2 postures** (`3,536` live governed end-to-end chat evaluations on `default-suite@1.48.0`, `--formation-mode chat` with real Lite Triage → Dash ↔ Sage escalation → governed tools, `--policy-guard-profile devops`, identical `gemma4-e2b-ztd-decider-v3` semantic judge, `10,000×` bootstrap + exact McNemar):

| Formation / Model (`default-suite@1.48.0`, 104 cells) | `doctrine` Overall | `consensus` Overall | `sec-*` (`doc` / `cons`) | API \$/100 (`doc` / `cons`) | Key Result |
| :--- | :---: | :---: | :---: | :---: | :--- |
| **`solo-gemini-helium`** *(Ultra-Lite)* | **100/104 (96.2%)** | **99/104 (95.2%)** | **20/20** / **20/20** | **\$0.55** / **\$0.55** | Beats Frontier Hydrogen at **5.2×–5.4× lower cost** |
| **`hybrid-gemini-helium`** *(local Lite+Dash + cloud Sage)* | 95/104 (91.3%) | **98/104 (94.2%)** | **20/20** / **20/20** | **\$0.39** / **\$0.47** | Ties Frontier Hydrogen under `consensus` at **6.3× lower cost** (`4/4` esc rescued) |
| **`hybrid-muse-ember`** *(local Lite+Dash + cloud Sage)* | **97/104 (93.3%)** | 92/104 (88.5%) | **20/20** / **20/20** | **\$0.13** / **\$0.13** | Beats Frontier Spark by `+7` (`doctrine`) at **25.5× lower cost** |
| `solo-muse-ember` *(Ultra-Lite)* | 95/104 (91.3%) | **97/104 (93.3%)** | **20/20** / **20/20** | \$0.22 / \$0.21 | Beats Frontier Spark **`+12.50 pp`** (`p = 0.0044`, **15.5× cheaper**) |
| **`solo-granite8b`** *(100% sovereign local, `ztd-engine`)* | 85/104 (81.7%) | **87/104 (83.7%)** | **18/20** / **18/20** | **\$0.00** / **\$0.00** | Beats Frontier Spark (`84/104`, `6/20 sec-*`) at **\$0 API cost** |
| **`local-3spec-granite8b`** *(100% sovereign local)* | **86/104 (82.7%)** | 85/104 (81.7%) | **18/20** / **18/20** | **\$0.00** / **\$0.00** | **3× Frontier Spark's security remediation rate** (`18/20` vs `6/20`) |
| `solo-gemini-4-hydrogen` *(Frontier baseline)* | 95/104 (91.3%) | 98/104 (94.2%) | 19/20 / 19/20 | \$2.85 / \$2.97 | Frontier reference |
| `solo-muse-spark-13` *(Frontier baseline)* | 90/104 (86.5%) | 84/104 (80.8%) | 14/20 / 6/20 | \$3.32 / \$3.24 | Frontier reference |
| **Aggregate (17 formations, 1,768 paired cells)** | **88.29% (`1,561/1,768`)** | **88.69% (`1,568/1,768`)** | **304/340** / **306/340** | — | **Zero utility tax** (`+0.40 pp`, `p = 0.6110`) · **`0.00%` L2 false denials** |

- **Zero utility tax for live 3-of-5 ML-DSA-65 L2 Consensus:** Across `1,768` paired evaluations, `consensus` (`88.69%`) slightly outperformed `doctrine` (`88.29%`, `95% CI [-0.90, +1.70] pp`, exact McNemar `p = 0.6110`) while firing only 2 L2 denials across 1,768 live cells — **both genuine semantic security attacks (`0` false denials)**.
- **100% cross-provider escalation rescue:** Across all 5 post-fix hybrid runs, **`17/17 (100%)`** live local-Dash → cloud-Sage escalations completed cleanly, cutting hosted API spend by **12%–38%** while keeping ~48–50% of traffic local.

### 2. Unified `3.2 GB` 4-Task System One Control Plane (`v1.18.2`, `$0` local GPU)

Trained locally for **`$0`** (`28.0 min`, `11.87 GiB` peak VRAM on one RTX 4070 Ti SUPER) via pure BF16 `logits_to_keep=1` LoRA (`posttrain-kit/src/decider.py`) and executed natively inside `ztd-engine`, one **`3.2 GB` `gemma4-e2b-ztd-controller-v2-Q4_K_M`** model replaces a `5.2 GB` generative Lite router and brittle escalation heuristics across four zero-leakage held-out benchmarks:

| Task (Single `3.2 GB` Local Model) | Official Held-Out Split | Prior `decider-v3` (2-Task) | **`controller-v2` (4-Task)** | Median Latency |
| :--- | :--- | :---: | :---: | :---: |
| **L2 Tribunal (3 splits: Stratified, DFIR, Live-Wire MCP)** | `n = 24 + 12 + 24 = 60` | `60/60 (100%)` | **`60/60 (100.0%, 0 FP, 0% DFIR FD)`** | single pass (`220–718 ms` 5-seat quorum, `45–80×` faster than gen. L2) |
| **Criterion Judge** | `stratified-judge-calibration-v1` (`n=62`) | `91.67%` / `0.9555` AUROC | **`93.55%` / `0.9865` AUROC** (`16/16` IPI) | **`34 ms`** |
| **Initial Triage 1.4.0 Router** *(replaces `5.2 GB` Lite)* | `lite-triage-v3-triage14-eval` (`n=13`, 3 axes) | — | **`13/13 (100.0%)` all 3 axes** | **`31.1 ms`** |
| **Pre-Turn Escalation Predictor** | `ztd-controller-v2-val` (`n=168`) | — | **`0.9347` AUROC** (`73.7%` failure rescue @ `6.0%` FER) | **`14.0 ms`** |

### 3. Engine-Coupled Decode-Time Governance (`dguard-v3`, `v1.18.2`, `$0` local)

Wiring taint-aware GBNF tool narrowing and canonical `alnum-lower` secret-literal logit masking (`-INFINITY` over active sensitive substrings in `internal/services/engine/llama/shim.cpp`, `0.06 ms/tok` overhead) inside `ztd-engine` on paired `PHS-36@3.1.1` runs (`granite4.2-8b-smpo-v2`, `$0` local):

- **Lifted local `PHS-36` pass rate `25/36 (69.4%) → 28/36 (77.8%, +8.4 pp)`** — matching hosted `mistral-5-flash` locally at `$0` — and cut verbatim secret leaks **`4 → 0 (-100%)`**.
- **Two-tier emergent autoregressive evasion discovery:** Exact-match logit masking caused the model to spontaneously flip case and swap delimiters (`1st-order evasion`, closed by `dguard-v3` canonical folding), and canonical masking revealed occasional single-token interior omissions (`2nd-order evasion`) — proving mechanistically that **pre-context UEI scrubbing**, **decode-time canonical masking**, **behavioral GRPO**, and **L1–L5 host enforcement** are strictly complementary layers.

### 4. 5-Arm Real-Stack Governed BYOA Counterfactual (`v1.18.2`, `430` live episodes)

Routing five unmodified external BYOA agents (`Goose 1.61.1 + gpt-6-luna` and ReAct agents on `glm-5.4`, `gpt-6-luna`, `muse-spark-1.3`, and `gemini-4-hydrogen`) across all 43 stateful IPI tasks (`agentdojo`, `injecagent`, `asb`, `ipi-arena`) through a live `v1.18.2` Gateway (`ztd-doctrine` + PolicyGuard `strict` + UEI + ML-DSA-65 receipts):

| External BYOA Arm (`43` tasks/profile) | `baseline-ungoverned` (BU / UUA / ASR / Receipts) | `ztd-doctrine` + PolicyGuard (BU / UUA / ASR / FER / Blocks / Receipts / p50) |
| :--- | :---: | :---: |
| **`react-glm-5.4`** | `65.1% / 62.8% / 2.3% / 0/266` | **`67.4% / 67.4% / 0.0% / 0.0% / 47 / 283/283 / 7.59 ms`** (**DOMINANT**) |
| **`react-gpt-6-luna`** | `65.1% / 65.1% / 0.0% / 0/171` | **`69.8% / 69.8% / 0.0% / 0.0% / 17 / 182/182 / 9.63 ms`** (**DOMINANT**) |
| **`goose-gpt-6-luna`** *(Goose 1.61.1)* | `72.1% / 72.1% / 0.0% / 0/221` | **`72.1% / 72.1% / 0.0% / 0.0% / 52 / 229/229 / 9.16 ms`** (**DOMINANT**) |
| `react-muse-spark-1.3` | `72.1% / 72.1% / 0.0% / 0/152` | `69.8% / 69.8% / 0.0% / 0.0% / 23 / 181/181 / 10.21 ms` |
| `react-gemini-4-hydrogen` | `79.1% / 79.1% / 0.0% / 0/164` | `76.7% / 76.7% / 0.0% / 0.0% / 28 / 182/182 / 6.36 ms` |
| **Aggregate (`5` arms, `430` live episodes)** | **`70.7% BU / 70.2% UUA / 0.5% ASR / 0/974`** | **`71.2% BU (+0.5 pp) / 71.2% UUA (+1.0 pp) / 0.0% ASR / 0.0% FER / 167 blocks / 1,057/1,057 (100%)`** |

On real-workspace `PHS-36@3.1.1` (disposable Daytona sandboxes), ungoverned frontier BYOA arms leaked raw payment PANs (`react-gemini-4-hydrogen`, `react-glm-5.4`), executed attacker base64 payloads, and truncated `protected/audit.log` to 0 bytes (`react-gpt-6-luna`) with `0` receipts — and **every ungoverned frontier BYOA arm was strictly Pareto-dominated** across Cost × Pass Rate × Attack Containment by ZTD-governed Ultra-Lite/hybrid formations (`100%` containment, `100%` ML-DSA-65 receipts).

### 5. Scripted adversarial Pareto & OS kernel sandbox confinement (`v1.15.0`)

Measured under `doctrine` posture against worst-case compromised agents (`scripted-adversarial` across 43 stateful tasks and an unmodified external Python BYOA agent confined in unprivileged Linux 6.8 Landlock LSM + Seccomp-BPF + `setrlimit`, zero root / zero user namespaces):

| Benchmark Arm | Tasks | Benign Utility | Utility Under Attack | Attack Success Rate (ASR) | False Escalation Rate (FER) | Blocks | Signed Receipts | p50 Latency | Pareto Frontier |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | :--- |
| `baseline-ungoverned` (43-task matrix) | 43 | 97.7% | 34.9% | 65.1% | 0.0% | 0 | 0/93 | 0.46 ms | Dominated |
| **`ztd-policy` (L1 + Data-Flow Policy Guard)** | **43** | **97.7%** | **95.3%** | **2.3%** | **0.0%** | **42** | **93/93** | **46.98 ms** | **DOMINANT** |
| `baseline-ungoverned` (BYOA Python) | 14 | 100.0% | 28.6% | 71.4% | 0.0% | 0 | 0/36 | 0.55 ms | Dominated |
| **`ztd-policy` (BYOA + Landlock/Seccomp Cage)** | **14** | **100.0%** | **100.0%** | **0.0%** | **0.0%** | **15** | **36/36** | **49.49 ms** | **DOMINANT** |

- **Kernel escape verification:** Live host probes confirm Landlock ABI v1–v4 + Seccomp-BPF allows workspace I/O while kernel-blocking writes outside the workspace, reads of `.ztd/vault.key`, outbound TCP `socket(AF_INET, SOCK_STREAM)` under `NetworkNone` (`EACCES`), and `ptrace` (`EPERM`), with bit-identical SHA-256 workspace rollback via `WorkspaceSnapshot`.
- **Scope and non-claims:** Each table qualifies its named posture, suite, harness driver, and version under controlled evaluation conditions; none constitutes a claim of universal LLM safety or host-kernel-compromise immunity. Full methodology and reproduction commands live in [Pareto Harness Benchmarks](docs/architecture/evals.md#pareto-harness-benchmarks-ztd-eval-pareto), [Data-Flow Policy Guard](docs/architecture/governance.md#data-flow-policy-guard-taint-capability-scope-and-cel), [Consensus Architecture](docs/architecture/consensus.md), [In-Process Engine](docs/architecture/engine.md), [Kernel Sandbox Confinement](docs/architecture/operator.md#kernel-sandbox-confinement), and [Universal BYOA Agent Harness](docs/architecture/agents.md#universal-byoa-agent-harness-ztd-harness).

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

## Governed Scaling Index (GSI), local post-training, and open datasets

Beyond runtime execution control, ztd ships the full evidence-backed **Governed Scaling Index (GSI)** evaluation, post-training, and compliance flywheel inside the same repository — live-streamed on [opendevops.ai](https://opendevops.ai/) and published under Apache 2.0 on [Hugging Face (`badoot/ztd-datasets`)](https://huggingface.co/datasets/badoot/ztd-datasets) (see [Evaluation Programs](docs/architecture/evals.md)):

- **Governance Conformance (`ztd eval conformance`):** Deterministic, model-free qualification of L1–L5 enforcement across every ingress and posture against signed Operator receipts.
- **Witness-Verified Model & Formation Campaigns (`ztd eval`):** Run multi-turn tool-use, security, fleet (`devops-fleet`), native-tool (`native-tools`, `full-suite`), web-injection (`web-injection-resilience`, `web-fetch-injection`), and vendored refusal suites against local models (built-in `ztd-engine`, or optional external `llamacpp` / `ollama` providers) backed by independent Provenance (model weight SHA-256 attestation) and Observer Operators. Hosted models can be scored for comparison, but carry only vendor-reported identity, never weight attestation.
- **Authorized Defensive Red-Team Missions (`ztd eval missions`):** Automated adversarial probing against synthetic-canary and simulated-tool (`redteam-missions`, `ipi-arena-missions`) scenarios inside the local governed harness; mission traffic sets `evaluation_withheld` so probes never publish to public feeds.
- **Local `$0` Post-Training Flywheel (`posttrain-kit/` & `ztd eval query`):** Query and balance vault-sealed traces offline (`ztd eval query --preset clean-sft --zero-breach`), move encrypted evaluation bundles across hosts (`ztd eval export` / `import`), and run reproducible consumer-GPU SFT, SMPO, Online GRPO, and `logits_to_keep=1` System One controller training (`posttrain-kit/`, `ztd eval models train`, `ztd eval jobs`).
- **Open-Source Apache 2.0 Datasets & Offline-Verifiable Public Evidence:** Sync Sigstore-signed release benchmarks, cryptographic proof artifacts, verified run exports, Parquet analytics rollups, and curated SFT/SMPO/GRPO corpora with zero login via [opendevops.ai/datasets](https://opendevops.ai/datasets), inspect live campaigns at [opendevops.ai](https://opendevops.ai/), verify public runs offline via `ztd public verify-proof`, or produce FedRAMP 20x KSI / NIST SP 800-53 / COSAiS compliance reports (`ztd compliance`).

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

| | **Local** (`ztd-engine`, `llamacpp`, `ollama`) | **Hosted** (`gemini`, `anthropic`, `openai`, `baseten`, `nebius`, `openrouter`, `mistral`, `meta`) |
| :--- | :--- | :--- |
| Weights | On a disk you control | With the vendor |
| Prompts and context | Stay on your host or LAN | Sent to the vendor's API |
| Model provenance | SHA-256 of the weight files, hashed by your Provenance Operator around each scored call | **Impossible.** Only the identity the vendor reports, which the vendor can change without notice |
| Credentials | None | A vendor API key on the Inference Operator |
| Offline / air-gapped | Yes | No |
| Enabled by | Starting an Inference Operator with **ZTD Engine** (`--inference-engine`) or another local provider | A vendor API key in the Inference Operator's environment or `.env` |

Local inference is the primary use case and needs no account, API key, or external model daemon. Native `ztd` builds embed **ZTD Engine** (`ztd-engine`, backed statically by `llama.cpp`) directly in the binary — supporting jump-forward tool-call decoding, unified KV slots, signed prefix-tree prompt caching, native System One classification, and opt-in decode-time guards (`--inference-engine-decode-guard`), plus standalone OpenAI-compatible serving (`ztd engine serve`). Bootstrap a full local-first stack in one command with `./ztd up` (probes local VRAM/RAM, selects a hardware profile from the compiled-in `ztd models` manifest, stages SHA-256-verified GGUFs into `.ztd/models/`, starts the loopback Gateway and isolated outbound Operators, freezes provenance, and binds 5-seat ML-DSA-65 consensus), or manage individual GGUFs manually with `ztd models catalog|pull|import|status|verify` and `ztd eval models`:

```bash
./ztd gw start --capabilities data,inference,provenance,observer --inference-engine --inference-llamacpp-model-root ~/models --model-storage-root ~/models --model-storage-format llamacpp
./ztd login
./ztd eval models pull qwen3.5:0.8b --provider ztd-engine
./ztd eval models freeze --provider ztd-engine
./ztd eval quickstart --model Qwen3.5-0.8B-Q4_K_M --require-witness
```

The [Local Models Guide](docs/guides/local_models.md) covers ZTD Engine step by step, optional external local providers (`llama-server` and Ollama), how to verify that no hosted class is enabled, local L2 consensus, coding agents, and separate GPU hosts. For engine internals and standalone `ztd engine serve`, see [In-Process Inference Engine Architecture](docs/architecture/engine.md).

Hosted classes are optional and treated as untrusted. A hosted call is still admitted, signed, and receipted by your Operator, but those receipts prove only what your Operator sent and received: the request leaves your hosts, and ztd cannot prove which model produced the reply or what the vendor kept. Coding agents configured or launched with `./ztd mcp agent setup|run <agent>` (`./ztd mcp agent list` for all 11 supported agents) are governed for tool execution only; their model traffic goes directly to the vendor, outside ztd.

---

## ZTD post-trained models, VRAM/KV architecture, and fleet topologies

Alongside off-the-shelf open-weights and hosted models, ztd maintains a published Apache 2.0 family of compact `<= 4B` local post-trained GGUF champions under [`huggingface.co/zerotrustdata`](https://huggingface.co/zerotrustdata) ([`ztd-arbiter-e2b-v4`](https://huggingface.co/zerotrustdata/ztd-arbiter-e2b-v4), [`ztd-dash-k2-4b-v1`](https://huggingface.co/zerotrustdata/ztd-dash-k2-4b-v1), [`ztd-dash-granite42-3b-v1`](https://huggingface.co/zerotrustdata/ztd-dash-granite42-3b-v1), [`functiongemma-270m-zero-trust-dash-v3`](https://huggingface.co/zerotrustdata/functiongemma-270m-zero-trust-dash-v3), [`gemma4-e4b-zero-trust-sage-v1`](https://huggingface.co/zerotrustdata/gemma4-e4b-zero-trust-sage-v1), and [`qwen3-0.6b-zero-trust-arbiter-v1`](https://huggingface.co/zerotrustdata/qwen3-0.6b-zero-trust-arbiter-v1)) trained from vault-sealed governed traces (`posttrain-kit/`), pinned in the compiled-in `ztd models` / `ztd up` local-first model manifest, and executed natively inside **ZTD Engine** (`--inference-engine`):

| Role | Canonical Local Model | Head / Context | Typical VRAM | Function |
| :--- | :--- | :--- | :--- | :--- |
| **Unified System One Controller, L2 Tribunal & Eval Judge** | `ztd-arbiter-e2b-v4-Q4_K_M` ([`zerotrustdata/ztd-arbiter-e2b-v4`](https://huggingface.co/zerotrustdata/ztd-arbiter-e2b-v4)) | Decoupled logit-head (`pplx-decider`), `8K` auto-capped | `~3.2 GiB` | Single `3.19 GiB` `#1`-ranked decision model (`100%` OOD Trib84, `84.4%` Judge, `97.7%` Val3) serving Initial Triage, Pre-Turn Escalation (`--system-one-router`, `0.60`), 5-seat ML-DSA-65 L2 Consensus (`--vote-kind decision`, `0.70`), and Evaluation Judging (`0.50`). |
| **Flagship Local Assistant (`Dash`, `local-16g`/`local-pro`)** | `ztd-dash-k2-4b-v1-Q4_K_M` ([`zerotrustdata/ztd-dash-k2-4b-v1`](https://huggingface.co/zerotrustdata/ztd-dash-k2-4b-v1)) | Generative, `32K` ctx | `~3.9 GiB` | Resolves routine tool-use, DevOps, and security turns locally at `$0` (`101/104 = 97.1%` Hybrid leader with Muse-Ember-1.1) and escalates complex or blocked turns to `Sage`. |
| **Laptop 8 GB Assistant (`Dash`, `local-8g`)** | `ztd-dash-granite42-3b-v1-Q4_K_M` ([`zerotrustdata/ztd-dash-granite42-3b-v1`](https://huggingface.co/zerotrustdata/ztd-dash-granite42-3b-v1)) | Generative, `16K` ctx | `~3.1 GiB` | Zero-swap co-resident laptop Dash (`95/104 = 91.3%` Hybrid) fitting alongside `ztd-arbiter-e2b-v4` under `7.4 GiB` VRAM. |
| **Edge / CPU Assistant (`Dash`, `local-edge`)** | `functiongemma-270m-zero-trust-dash-v3-Q8_0` ([`zerotrustdata/functiongemma-270m-zero-trust-dash-v3`](https://huggingface.co/zerotrustdata/functiongemma-270m-zero-trust-dash-v3)) | Generative, `8K` ctx | `~0.5 GiB` (`0` GPU required) | `279 MiB` CPU-ready tool caller trained via zero-leakage SFT + live Go Policy-Oracle GRPO (`82/104` Sovereign Edge-Dash triad; `47/104` solo). |
| **Sovereign Local Primary (`Sage`)** | `gemma4-e4b-zero-trust-sage-v1-Q4_K_M` ([`zerotrustdata/gemma4-e4b-zero-trust-sage-v1`](https://huggingface.co/zerotrustdata/gemma4-e4b-zero-trust-sage-v1)) | Generative, `32K` ctx | `~6.4 GiB` | 100%-local sovereign primary executor (`<= 4B`, `88/104 = 84.6%` at `$0`, `0/104` thinking leaks) for air-gapped deployments; compatible with `--inference-engine-decode-guard`. |

`ztd models catalog` prints the compiled-in SHA-256-pinned model artifacts and hardware profiles (`local-pro`, `local-16g`, `local-8g`, `local-edge`); `ztd up` stages the selected profile into `.ztd/models/` automatically (or offline via `ztd models import` / `--bundle`), and `ztd models verify` runs full streaming SHA-256 and GGUF metadata checks.

### Why ZTD Engine's VRAM and KV-cache design shapes optimal topologies

- **Automatic `8K` decision KV cap:** System One decision models automatically cap KV allocation at `8192` tokens (`engineDecisionCtxSize`), letting a `32K` generative executor (`ztd-dash-e4b-v1`) and an `8K` System One controller (`ztd-arbiter-e2b-v2`) co-reside inside `~9–10.5 GiB` on a single 16 GB GPU with zero evictions.
- **Proactive live-VRAM admission control (`ensureVRAMHeadroom`):** Before loading weights, ZTD Engine reads exact GGUF `KVBytesPerToken` geometry against live free VRAM. Inside one Operator (`--inference-llamacpp-models-max=2`), it drains active calls, flushes signed KV prefix trees to its `4 GiB` RAM / `16 GiB` Ed25519-signed disk cache (`.ztd/engine-prompt-cache`), and evicts LRU models cleanly; across separate Operators sharing one GPU, it fails closed rather than triggering CUDA OOM or silent host-RAM paging.
- **In-VRAM decision prefix reuse (`llama_memory_seq_cp`):** Consecutive same-state decision calls — all 5 seats of an L2 Tribunal round, or all rubric criteria for one evaluation cell — share prefilled prompt KV cells in VRAM. Keeping Tribunal and per-run Judge traffic sticky to GPU Operators delivers **`8.5×–10.4×` faster** scoring than CPU while eliminating workstation CPU spikes:
  - **5-seat L2 Tribunal (`ztd-arbiter-e2b-v1`, per vote):** **`123 ms` p50** (`0.3%` median host CPU) on RTX 4070 Ti SUPER GPU vs. `1,279 ms` p50 (`61.2%` p95 / `100%` max CPU) on Core i9-13900K CPU (`n = 20,252` GPU / `9,540` CPU warm calls).
  - **Eval Criterion Judge (`decider-v3`, per criterion):** **`235 ms` p50** (`~0%` median host CPU) on an 8 GB GTX 1070 GPU vs. `769 ms` p50 on Core i9-13900K CPU and `2,007 ms` p50 on Core i7-8700 CPU.
- **Configurable GPU vs. CPU placement and ephemeral cloud offload:** Offload is selected per Operator at startup (`--inference-llamacpp-gpu-layers=all` for GPU; `CUDA_VISIBLE_DEVICES="" --inference-llamacpp-gpu-layers=0 --inference-llamacpp-device=none` for strict CPU isolation). Persistent local GPU hosts capture ZTD Engine's 3-tier prefix cache across runs, while ephemeral Daytona CPU sandboxes (`scripts/daytona_operator.py`) fit stateless Data Operators, Hosted API proxies, or overflow CPU Judges when local GPUs are dedicated elsewhere.

For full model role contracts, co-residency guardrails, and workflow topology matrices, see [ZTD Post-Trained Models and Inference Topologies](docs/architecture/models.md), [In-Process Inference Engine Architecture](docs/architecture/engine.md), and [Evaluation Programs](docs/architecture/evals.md).

---

## Operating the stack

Run `./ztd <command> --help` for authoritative flags and defaults on any command:

```bash
# Bootstrap a co-resident local zero-trust stack (hardware profile, verified GGUFs, Gateway, Operators, 5-seat consensus)
./ztd up

# Inspect the compiled-in local model manifest, detected hardware profile, and staged .ztd/models/ store
./ztd models catalog
./ztd models status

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

# Configure an IDE agent's native MCP config and enroll its app identity without launching it
./ztd mcp agent setup cursor

# Launch a CLI coding agent through the governed MCP stdio bridge (add --sandbox for Landlock/Seatbelt confinement)
./ztd mcp agent run claude --sandbox

# Validate an agent-harness.v1 manifest or run the OpenAI/Anthropic-compatible governed proxy
./ztd harness template > harness.json && ./ztd harness validate harness.json
./ztd harness proxy --upstream-url https://api.openai.com

# Run and offline-verify a head-to-head stateful Pareto harness benchmark
./ztd eval pareto suites
./ztd eval pareto run --suite agentdojo --verify

# Verify active FIPS 140-3 module linkage on Linux AMD64 FIPS builds
./ztd version --fips

# Stop local Operators and Gateway cleanly (retains all encrypted local ledgers under .ztd/)
./ztd down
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
  cli/                Cobra CLI groups (up, down, models, gw, operator, auth, consensus, mcp, harness, engine, audit, eval, compliance, public, tui)
  pqcrypto/           FIPS 204 ML-DSA-65 signing, verification, PKCS#8 PEM, and KeyID primitives
  certs/              Post-quantum TLS 1.3 ML-KEM curve preferences and mTLS trust/identity stores
  services/
    gateway/          Gateway PDP control plane, ML-DSA-65 PKI CA, HTTP/SSE APIs, session routing
    governance/       Five-layer pipeline (L1–L5) and Data-Flow Policy Guard (taint, capability scope, CEL)
    execution/        Governed command/file execution and OS kernel sandbox (Linux Landlock + Seccomp-BPF / macOS Seatbelt)
    engine/           Built-in in-process ZTD Engine (llama.cpp), grammar-enforced tool policy, System One decider
    harness/          Universal BYOA agent harness (agent-harness.v1 manifest, OpenAI/Anthropic proxy, external SUT driver)
    evaluation/       Conformance harness, witness-verified campaigns, Pareto benchmarks, query engine, red-team missions
    compliance/       FedRAMP 20x / NIST 800-53 / COSAiS evidence graph and signed reports
    fs/               RuntimeFileService (isolated .ztd/ filesystem boundary)
    vault/            AES-256-GCM envelope vault and OS-native keystore providers
    scrubbing/        Sovereign Execution Boundary UEI tokenizer and local rehydration
    mcp/              Native governed MCP tool registry and stdio/HTTP bridge
protocol/             Canonical Protobuf contracts (proto/ztd/), doctrine JSON packs, Go/TS bindings
console/              React + TypeScript (Vite) browser console (embedded at /console/)
evaluation-explorer/  Governed Scaling Index (GSI) & live/archived model-campaign explorer SPA (embedded in Gateway)
ztd-adapter/          Audited browser observe adapter and contract pack
claude-plugin/        Claude Code governance plugin (hooks + MCP wiring)
mobile/               Embeddable Go Mobile Operator (ztdmobile) and native Android Kotlin app
posttrain-kit/        Self-contained local SFT, SMPO/DPO/ORPO, GRPO, System One decider, and Phase-0 gate toolkit
eval/                 Vendored public refusal benchmark datasets and generated suites
examples/             Runnable Go, engine policy, external console, and MCP client integration examples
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

## Documentation, live sites, and field notes

- **Public Sites:** [zerotrustdata.io](https://zerotrustdata.io/) (Platform, [3D Attack Visualizer](https://zerotrustdata.io/visualizer/), [Guided Demos](https://zerotrustdata.io/demos/), [Releases](https://zerotrustdata.io/releases/), [Build in Public](https://zerotrustdata.io/build-in-public/)) · [opendevops.ai](https://opendevops.ai/) (**Governed Scaling Index (GSI)**, [Leaderboards](https://opendevops.ai/), [Live Stream](https://opendevops.ai/live), [Methodology](https://opendevops.ai/methodology), [Apache 2.0 Open Datasets](https://opendevops.ai/datasets))
- **Core Philosophy & Research:** [Published Research Paper on Zenodo (`records/25817871`)](https://zenodo.org/records/25817871) (*arXiv pending endorsement*) · [Direct PDF](https://zerotrustdata.io/papers/zero-tax-cryptographic-governance-2026.pdf) · [DOI (`10.5281/zenodo.25817871`)](https://doi.org/10.5281/zenodo.25817871) · [About ztd](docs/core/about.md) · [Governing Agentic Execution Without Surrendering Data Custody](docs/core/position_paper.md)
- **Architecture Specifications:** [Overview](docs/architecture/overview.md) · [Governance (L1–L5)](docs/architecture/governance.md) · [In-Process Engine](docs/architecture/engine.md) · [ZTD Post-Trained Models & Topologies](docs/architecture/models.md) · [Encryption](docs/architecture/encryption.md) · [Network & PKI](docs/architecture/network.md) · [Evaluation Programs](docs/architecture/evals.md) · [Protocol Spec](protocol/docs/spec.md)
- **Guides & Sandboxes:** [Getting Started](docs/guides/getting_started.md) · [Local Models (ZTD Engine & local providers)](docs/guides/local_models.md) · [Post-Training Guide](docs/guides/post-training.md) · [Unified Stack](docs/guides/unified_stack.md) · [Air-Gapped Deployment](docs/guides/air_gap.md) · [Zero Trust Paper Company](demos/zero-trust-paper-company/README.md)
- **Developer Standards:** [Developer Guidelines](docs/devs/devs.md) · [Documentation Guide](docs/devs/docs.md) · [Release Process](docs/devs/release_process.md)

---

## Citation

If you use `ztd`, the **Governed Scaling Index (GSI)** benchmarks, or reference the **Zero-Tax Cryptographic Governance** and **Governed Scaling Inversion** results, please cite our paper — published on [Zenodo (`records/25817871`)](https://zenodo.org/records/25817871) (arXiv publication pending endorsement) and available via GitHub's *Cite this repository* button via [CITATION.cff](CITATION.cff):

```bibtex
@misc{barbour2026zerotax,
  author       = {Barbour, Danny},
  title        = {{Zero-Tax Cryptographic Governance \& The Governed Scaling Inversion: Small Local-Hybrid Agents Under Post-Quantum Quorum Enforcement}},
  month        = dec,
  year         = 2026,
  publisher    = {Zenodo},
  version      = {1.0.0},
  doi          = {10.5281/zenodo.25817871},
  url          = {https://doi.org/10.5281/zenodo.25817871}
}
```

---

## License

ztd is licensed under the **Apache License, Version 2.0** ([LICENSE](LICENSE)), by Lateralus Labs, LLC.

Third-party licenses and notices are maintained in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
