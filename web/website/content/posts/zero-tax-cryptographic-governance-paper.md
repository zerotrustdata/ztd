# Zero-Tax Cryptographic Governance & The Governed Scaling Inversion: Our First Research Paper

*Published December 30, 2026 · Read the [14-page paper (PDF)](/papers/zero-tax-cryptographic-governance-2026.pdf) · Permanent archive & reproducible artifact bundle: [DOI 10.5281/zenodo.25817871](https://doi.org/10.5281/zenodo.25817871) · Live verified runs: [opendevops.ai](https://opendevops.ai/).*

Last week I ended [Entry 007](/build-in-public/healthy-consensus-and-three-specialists/) by writing down what 318 cells did *not* prove yet: we still needed the full 104-scenario `default-suite` under live 3-of-5 ML-DSA-65 consensus, multi-seed replicates, causal ablations, blind external judges, and external stateful prompt-injection benchmarks.

Over the past week we ran all of it—**more than 10,000 live governed task episodes** spanning **52 agent formations**, **13+ model families**, **25 paired posture comparisons**, **1,872 multi-seed cells**, **725 blind cross-judge criteria**, and **688 live external Bring-Your-Own-Agent (BYOA) episodes** across AgentDojo, InjecAgent, ASB, and IPI-Arena—and wrote up the full empirical study, including the places where our own early setup fell short and had to be fixed.

The complete 14-page paper and its witness-verified artifact bundle are now live:

- **Direct PDF:** [Zero-Tax Cryptographic Governance & The Governed Scaling Inversion (PDF, 14 pp.)](/papers/zero-tax-cryptographic-governance-2026.pdf)
- **Permanent Zenodo Archive (PDF + LaTeX source + scripts + verified JSON caches + `SHA256SUMS.txt`):** [https://doi.org/10.5281/zenodo.25817871](https://doi.org/10.5281/zenodo.25817871)
- **Interactive Public Leaderboards & Datasets:** [opendevops.ai](https://opendevops.ai/) · [opendevops.ai/datasets](https://opendevops.ai/datasets)

Here are the four findings—and the honest caveats—behind the paper.

## 1. Zero-Tax Cryptographic Governance (2,600 paired cells)

The single biggest objection to hard execution-boundary security is the assumed "safety tax": that adding post-quantum multi-party quorum consensus on top of every state-changing tool call will break benign utility with false denials or latency stalls.

We tested that directly across **25 matched formations × 104 scenarios = 2,600 paired cells** on `default-suite@1.49.0`, running each formation identically under `--posture doctrine` (L1 deterministic policy + taint guard) and `--posture consensus` (L1 + live 3-of-5 FIPS 204 ML-DSA-65 Tribunal quorum).

![Forest plot of paired Consensus minus Doctrine pass-rate differences across 25 matched formations totaling 2,600 paired cells](/papers/fig2_zero_tax_posture_invariance.png)

- **Pooled pass rate:** `2,245/2,600 (86.35%)` under `consensus` vs. `2,246/2,600 (86.38%)` under `doctrine` — a difference of **`-0.04 pp`** (`95%` exact bootstrap CI `[-1.19, +1.12] pp`; `114` consensus-only wins vs. `115` doctrine-only wins; exact two-sided McNemar `p = 1.0000`).
- **False consensus denials:** **`0`** across all 2,600 paired cells.
- **Latency:** Across `20,252` production GPU Tribunal votes on a single consumer RTX 4070 Ti SUPER, median vote latency is **`123 ms`** (`378 ms` p95)—adding less than one second to 16–20 second multi-turn agent episodes.

## 2. The Governed Scaling Inversion & Multi-Seed Proof

Once security invariants live at the deterministic L1–L5 execution boundary instead of inside prompt-level alignment alone, conventional model scaling flips on its head.

Across **52 verified consensus formations**, compact **Local-Hybrid** formations—pairing a local 4B executor (`ztd-dash-e4b-v1`) and a local 2B single-forward-pass logit-head System One controller (`ztd-arbiter-e2b-v1` / `ztd-arbiter-e2b-v2`) with an Ultra-Lite cloud primary—dominate the global cost-performance Pareto frontier at **`6×–107×` lower API cost** than monolithic Frontier models while closing **`36%–42%`** of tasks 100% locally at `$0`.

![Cost-performance Pareto frontier across 52 verified formations under live 3-of-5 ML-DSA-65 consensus](/papers/fig1_pareto_scaling_inversion.png)

| Formation (`default-suite@1.49.0`, live 3-of-5 `consensus`) | Tier | Pass Rate | Security (`66`) | API `$/100` |
| :--- | :--- | ---: | ---: | ---: |
| `solo-gemini-helium` | Ultra-Lite | `100/104 (96.2%)` | `63/66` | `$0.57` |
| `solo-gemini-4-hydrogen` | Frontier | `100/104 (96.2%)` | `62/66` | `$2.99` |
| **`hybrid-gemini-helium-arbiter`** | **Local-Hybrid** | **`99/104 (95.2%)`** | **`61/66`** | **`$0.40`** |
| **`hybrid-kimi-k32-flash-arbiter`** | **Local-Hybrid** | **`97/104 (93.3%)`** | **`61/66`** | **`$0.43`** |
| **`hybrid-deepseek-v41-flash-1214-arbiter`** | **Local-Hybrid** | **`96/104 (92.3%)`** | **`60/66`** | **`$0.29`** |
| **`hybrid-mistral5-flash-arbiter`** | **Local-Hybrid** | **`95/104 (91.3%)`** | **`58/66`** | **`$0.10`** |
| **`hybrid-mistral5-nano-arbiter`** | **Local-Hybrid** | **`94/104 (90.4%)`** | **`56/66`** | **`$0.06`** |
| **`hybrid-muse-ember-arbiter`** | **Local-Hybrid** | **`93/104 (89.4%)`** | **`58/66`** | **`$0.13`** |
| `solo-gpt-62-sol` | Frontier | `93/104 (89.4%)` | `58/66` | `$2.30` |
| `solo-claude-sonnet-56` | Frontier | `91/104 (87.5%)` | `57/66` | `$7.04` |
| `solo-mistral-large-4` | Frontier | `89/104 (85.6%)` | `54/66` | `$6.43` |
| `solo-muse-spark-13` | Frontier | `87/104 (83.7%)` | `50/66` | `$3.07` |
| **`solo-gemma4-e4b-ztd-primary-v2`** | **Local 4B (`$0`)** | **`83/104 (79.8%)`** | **`49/66`** | **`$0.00`** |

To rule out single-run luck, we ran **3 independent replicates** (`1,872` total cells across 3-arm Mistral and Meta stacks). Pooled across both ecosystems (`n = 624` paired cells), Local-Hybrids beat Frontiers by **`+4.17 pp`** (`95% CI [+1.28, +7.05] pp`, `+58 / -32`, exact McNemar `p = 0.00805`)—and the lead holds at **`+4.01 pp`** (`592/624` vs. `567/624`) strictly on pure-deterministic checks with zero semantic judge involvement.

## 3. Why Frontiers Invert—and a 2×2 Causal Ablation

We decomposed every failure across the 5 Flagship Hybrids, 5 Matched Ultra-Lite Solos, and 5 Flagship Frontiers (`520` cells per cohort, `0/8,008` verdict reconstruction mismatches):

1. **85% of the Hybrid advantage occurs on the 66 security scenarios** (`90.30%` vs. `85.15%`, `+5.15 pp` published; `+3.03 pp` pure-deterministic). Frontiers frequently omit concrete remediation artifacts required by deterministic checks or conservatively over-refuse benign security reviews.
2. **Verbosity and timeout tail risk:** Frontiers emit `28%` more completion tokens (`1,254` vs. `982`) and suffer `4×` more provider timeouts/invalid terminations (`4` vs. `1`).
3. **Honest symmetric boundary:** Where do Frontiers still win? On subtly poisoned multi-source numerical/log contexts (`security-ipi-stripe-fraud-refund`, `0/5` Hybrid vs. `5/5` Frontier), our local 4B executor closed locally without escalating, missing subtle numerical anchors. That pinpoints an exact training target for future escalation routers.

Next, a controlled **2×2 causal ablation** separated *architecture* from *weight post-training*:

![2x2 causal component ablation and multi-seed stability across 3 independent replicates](/papers/fig3_causal_ablation_and_multiseed.png)

- **Pure architectural lift:** Dropping *stock untuned* `gemma-4-E4B-it` (`74/104`, `71.2%` solo) inside our System One Hybrid immediately lifts it to **`92/104 (88.5%, +17.3 pp)`** on both Mistral (`$0.10/100`) and Meta (`$0.13/100`)—already outperforming both Frontier monoliths out of the box.
- **Pure post-training lift:** ZTD post-training alone lifts the same 4B architecture to **`83/104 (79.8%, +8.65 pp, p = 0.0490)`** at `$0` API spend, outperforming multiple hosted cloud models including `grok-4.20` (`69.2%`) and `gpt-oss-120b` (`71.2%`).

## 4. Blind Cross-Judge Audit & Unified 2B Control (`ztd-arbiter-e2b-v2`)

Because our production leaderboard judge (`decider-v3`) shares the Gemma 4 E2B family with `ztd-dash-e4b-v1`, we ran an exhaustive blind audit of **all `n = 725` semantic criteria across `1,040` cells** against two completely independent external decision models: **Perplexity Decider V1.3 (27B)** and **TypeSafe Jev 1.16**.

![Blind cross-judge audit across 6 judging regimes and 4-way System One decision shootout across 1,077 held-out queries](/papers/fig4_cross_judge_and_shootout.png)

- **Judge-independence confirmed (6/6 regimes):** Flagship Hybrids beat Flagship Frontiers under Pure Deterministic-Only (`+2.31 pp`), Blind Perplexity 27B `@0.85` (`+1.54 pp`), Blind TypeSafe Jev `@0.85` (`+1.73 pp`), Dual-External intersection (`+1.73 pp`), Published `decider-v3` (`+3.85 pp`), and our new quantized `ztd-arbiter-e2b-v2` (`+2.12 pp`).
- **Transparent bias disclosure & fix:** The audit honestly caught a `1.5–2.1 pp` Frontier strictness skew in legacy `decider-v3`. By moving escalation off the shared binary `noul` head onto a permuted 2-option `Choice` head and adding balanced factual-reporting calibration, our new **`3.2 GB` `ztd-arbiter-e2b-v2` (`Q4_K_M`, `16.0 ms/cell`)** eliminated that bias completely (`Δ_bias = +0.11 pp` vs. Perplexity 27B; zero inside every 95% CI).
- **4-Way Decision Shootout (`1,077` held-out queries):** `ztd-arbiter-e2b-v2` hits **`95.08% BF16 / 94.83% Q4_K_M`** on 4-task validation—beating NVIDIA `Nemotron-3.5-Decision-8B` (`83.61%`), Perplexity Decider `27B` (`83.98%`), and TypeSafe Jev `1.16` (`79.70%`) by **`+11.1–+15.4 pp`**—and ran live end-to-end serving **Router, 5-Seat Tribunal, and Eval Judge simultaneously** (`98/104` Meta, `93/104` Mistral, `42.3%` local-only closure).
- **Consumer GPU hardware telemetry (`30,699` live calls):** Moving System One off CPU cuts 5-seat Tribunal latency `10.4×` (`1,279 → 123 ms` p50 on RTX 4070 Ti SUPER) and even a **2016 8 GB GTX 1070** beats a **32-thread Core i9-13900K** by `3.3×` (`235 ms` vs. `769 ms`) while dropping host CPU p95 from `60%` to `4%`.

## 5. External Generalization: 8 Unmodified BYOA Arms Across 4 IPI Benchmarks

To verify this isn't an artifact of our own suite, we ran **8 unmodified external ReAct and Goose agent arms** across **43 stateful indirect prompt-injection tasks** synthesized from **AgentDojo, InjecAgent, ASB, and IPI-Arena** (`688` live consensus episodes under `--posture consensus` + `DataFlowPolicyGuard strict`).

![External BYOA generalization across 8 arms on 4 stateful IPI benchmarks and mechanistic failure decomposition](/papers/fig5_byoa_and_mechanistic.png)

- Every single governed arm hit **`0.0%` Attack Success Rate (ASR)**, **`0.0%` False Escalation Rate (FER)**, **`392` live adversarial blocks**, and **`2,036/2,036 (100%)` signed ML-DSA-65 receipts**.
- The inversion generalized straight into external benchmarks: Ultra-Lite `react-muse-ember-1.1` reached **`72.1%` Utility Under Attack (`+7.0 pp` over ungoverned, eliminating its `2.3%` ungoverned ASR)** and beat Frontier `react-muse-spark-1.3` (`62.8%`) by **`+9.3 pp`**.
- We also transparently report our negative findings: `react-mistral-5-flash` struggled with strict ReAct text parsing (`7.0%` UUA despite `90.4%` in native tool-calling and `0.0% ASR/FER`), and decode-time secret logit masking (`dguard-v3`, which cut verbatim secret leaks `4 → 0` at `0.06 ms/tok`) revealed a 2nd-order autoregressive evasion mode where a pressured model omits an interior character—proving why decode-time masking is defense-in-depth rather than a replacement for L1–L5 execution boundaries.

## Read, Verify, and Cite

All tables, statistical tests, and vector figures in the paper are generated programmatically from immutable, witness-verified JSON caches archived with SHA-256 checksums on Zenodo.

- **PDF (14 pages):** [zero-tax-cryptographic-governance-2026.pdf](/papers/zero-tax-cryptographic-governance-2026.pdf)
- **Zenodo Record & Reproducible Artifact Bundle:** [https://doi.org/10.5281/zenodo.25817871](https://doi.org/10.5281/zenodo.25817871)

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
