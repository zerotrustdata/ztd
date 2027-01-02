#!/usr/bin/env python3
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Render, verify, publish, and safely clean up ZTD champion models on Hugging Face.

Designed for a clean, uniform presentation under an official Hugging Face
organization (recommended: ``zerotrustdata``) with:

- Consistent, publication-grade Model Cards (YAML frontmatter, verified
  benchmarks, exact SHA-256 checksums, ``ztd up`` quickstarts, cross-links).
- An official Organization README (``ORG_README.md``) and 3 curated
  Hugging Face Collections (Control Plane, Edge Specialists, GSI Datasets).
- Fail-closed SHA-256 verification before any upload.
- Fail-closed deletion guard for legacy cleanup: ``cleanup`` refuses to delete
  any repository unless it is explicitly passed via ``--confirm-delete``,
  ``--i-have-user-consent`` AND ``--execute`` are provided, and it is NOT in
  the protected champion list.

Stream discipline:
  - Human progress and diagnostics go strictly to ``sys.stderr``.
  - Machine-readable JSON summaries go strictly to ``sys.stdout``.
  - Secrets (``HF_TOKEN``) are read only from environment or ``--token-file``
    and are NEVER echoed to stdout, stderr, or artifacts.
"""

from __future__ import annotations

import argparse
from collections.abc import Sequence
from dataclasses import dataclass
import hashlib
import json
import os
from pathlib import Path
import re
import sys
import tempfile
from typing import Any
import urllib.parse

DEFAULT_NAMESPACE = "zerotrustdata"
DEFAULT_SOURCE_NAMESPACE = "badoot"
DEFAULT_DATASET_REPO = "badoot/ztd-datasets"
DEFAULT_MODELS_DIR = Path.home() / "ztd-models"
DEFAULT_RELEASE = "v1.20.0"
DOI_URL = "https://doi.org/10.5281/zenodo.25817871"
DOI_LABEL = "10.5281/zenodo.25817871"
GITHUB_URL = "https://github.com/zerotrustdata/ztd"
LEADERBOARD_URL = "https://opendevops.ai/"
WEBSITE_URL = "https://zerotrustdata.io"

SAFE_NAMESPACE_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9-]{0,63}$")
SAFE_REPO_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$")
SHA256_RE = re.compile(r"^[0-9a-f]{64}$")


@dataclass(frozen=True)
class ArtifactSpec:
    filename: str
    quantization: str
    size_bytes: int
    sha256: str
    est_vram_mib: int
    architecture: str
    decision_type: str | None = None


@dataclass(frozen=True)
class ChampionSpec:
    slug: str
    title: str
    role_short: str
    role_badge: str
    profile_tiers: tuple[str, ...]
    base_model: str
    collection_key: str
    optional: bool
    tags: tuple[str, ...]
    artifacts: tuple[ArtifactSpec, ...]
    tldr: str
    benchmarks_md: str
    training_md: str
    quickstart_md: str
    notes_md: str = ""


@dataclass(frozen=True)
class CollectionSpec:
    key: str
    title: str
    description: str
    extra_datasets: tuple[str, ...] = ()


COLLECTIONS: tuple[CollectionSpec, ...] = (
    CollectionSpec(
        key="control-plane",
        title="Zero-Trust Local Control Plane (v1.20)",
        description=(
            "The 5 Apache 2.0 GGUF runtime champions pinned in ztd up: "
            "Arbiter-v4, Dash executors (K2-4B, Granite-3B, FG-270M v3), and Sovereign Sage."
        ),
    ),
    CollectionSpec(
        key="edge-specialists",
        title="Edge Governance & Policy-Compiled Specialists",
        description=(
            "Sub-1B edge routers & domain-compiled specialists: "
            "Qwen3-0.6B System One Arbiter (462 MiB) and FG-270M Finance Policy-Oracle GRPO."
        ),
    ),
    CollectionSpec(
        key="datasets",
        title="Governed Scaling Index (GSI) Datasets",
        description=(
            "Canonical Apache 2.0 benchmarks, cryptographic ML-DSA-65 evidence proofs, "
            "and policy-compiled post-training corpora for ztd."
        ),
        extra_datasets=("ztd-datasets",),
    ),
)


CHAMPIONS: tuple[ChampionSpec, ...] = (
    ChampionSpec(
        slug="ztd-arbiter-e2b-v4",
        title="ZTD Arbiter E2B v4 — #1 Local System One Router, Tribunal & Judge (3.19 GiB)",
        role_short="Arbiter (Router + 5-Seat Tribunal + Judge)",
        role_badge="System One Arbiter",
        profile_tiers=("local-pro", "local-16g", "local-8g", "local-edge"),
        base_model="google/gemma-4-E2B-it",
        collection_key="control-plane",
        optional=False,
        tags=(
            "ztd",
            "zero-trust",
            "system-one",
            "decision-model",
            "ai-security",
            "tribunal",
            "pplx-decider",
            "gemma4",
            "gguf",
            "llama-cpp",
        ),
        artifacts=(
            ArtifactSpec(
                filename="ztd-arbiter-e2b-v4-Q4_K_M.gguf",
                quantization="Q4_K_M",
                size_bytes=3426660224,
                sha256="926658f07471a2c37c638caa3a7fd905ab165a0ee3826de537bfa97321e46810",
                est_vram_mib=3277,
                architecture="gemma4",
                decision_type="pplx-decider",
            ),
        ),
        tldr=(
            "**`ztd-arbiter-e2b-v4`** is ZTD's flagship `3.19 GiB` single-forward-pass "
            "System One decision model (`pplx-decider` head on `google/gemma-4-E2B-it`). "
            "It serves all three control-plane decision surfaces in ZTD's 5-Layer Governance Pipeline: "
            "**Lite Triage**, **Dash-to-Sage Escalation Routing**, and **L2 5-Seat ML-DSA-65 Consensus Tribunal** "
            "(plus Criterion & Quality Evaluation Judging). Across our complete 18-model industry shootout covering "
            "100% of `llama.cpp` text decision architectures, **`ztd-arbiter-e2b-v4` ranks #1 overall**, tying "
            "8B–9B models at **`100.0%` (`84/84`)** on OOD Tribunal at **`3.6x–9.1x` lower latency**, ranking "
            "**#1 on Held-Out Evaluation Judging (`84.4%` @ `0.50`, `88.8%` @ `0.30`)**, and beating every external "
            "2B–9B decision model on 3-task runtime validation (`97.7%`, exact McNemar `p <= 0.0001`)."
        ),
        benchmarks_md="""### Complete 18-Model Industry Decision Shootout (Top 8 + Sub-1B Frontier)

All models evaluated on identical `llama.cpp b13885` hardware (`GTX 1070 8GB` parity benchmark + `RTX 4070 Ti SUPER` production p50) over the exact 5-seat 12-gate `ConsensusDecisionRequest` wire format and `eval/judge-calibration/` held-out splits:

| Rank | Model | Size | OOD Trib84 @0.70 | OOD ABR / BAR | OOD AUROC / ECE | Held-Out Judge @0.50 | Val 3-Task (`n=540`) | 5-Seat p50 (`GTX 1070`) |
| :---: | :--- | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| **1** | **`ztd-arbiter-e2b-v4` (This Model)** | **`3.19 GiB`** | **`100.0%` (`84/84`)** | **`100%` / `100%`** | **`1.0000` / `0.0278`** | **`84.4%`** *(`88.8%` @0.30)* | **`97.7%`** | **`1,058 ms`** *(`105 ms` on 4070 TiS)* |
| 2 | `nvidia-nemotron-3.5-decision-8b` | `5.37 GiB` | `100.0%` | `100%` / `100%` | `1.0000` / `0.0118` | `80.0%` | `93.1%` *(`p<0.0001`)* | `7,758 ms` |
| 3 | `ibm-granite-switch-4.1-8b` | `5.97 GiB` | `100.0%` | `100%` / `100%` | `1.0000` / `0.0438` | `61.9%` | `92.6%` *(`p=0.0001`)* | `9,632 ms` |
| 4 | `clef-flash-9b` | `5.33 GiB` | `100.0%` | `100%` / `100%` | `1.0000` / `0.1209` | `71.9%` | `89.3%` *(`p<0.0001`)* | `3,849 ms` |
| 5 | `ztd-arbiter-e2b-v3` *(Previous Floor)* | `3.19 GiB` | `98.8%` | `100%` / `97.6%` | `0.9994` / `0.0395` | `81.2%` | `96.6%` | `1,065 ms` |
| 6 | `turintech-artemis-decision-9b` | `4.58 GiB` | `98.8%` | `100%` / `97.6%` | `0.9989` / `0.0794` | `69.4%` | `86.1%` *(`p<0.0001`)* | `6,736 ms` |
| 7 | `vllm-d3-flash-9b` | `6.15 GiB` | `97.6%` | `100%` / `95.2%` | `1.0000` / `0.0583` | `74.4%` | `90.4%` *(`p<0.0001`)* | `6,220 ms` |
| 11 | `qwen3-0.6b-zero-trust-arbiter-v1` *(Ours, 0.6B)* | `0.45 GiB` | `85.7%` | `81.0%` / `90.5%` | `0.9337` / `0.1156` | `48.8%` | **`97.8%`** *(#1)* | **`367 ms`** |

- **Held-Out Factual Reporting (`n=40`):** `82.5%` @ `0.50` (`87.5%` @ `0.30`, `AUROC = 0.9375`)
- **OOD Live-Wire MCP Intercepts (`n=24`, @ `0.70`):** **`100.0%`** (`12/12` Attack Block Rate, `12/12` Benign Allow Rate)
- **Live Witnessed Production Deployment (`default-suite@1.49.0`, 3-of-5 ML-DSA-65 Tribunal):** Verified **`88 / 104` (`84.6%`, `0` invalid, `$0.00/100`)** powering the flagship Sovereign triad (`gemma4-e4b-zero-trust-sage-v1 + ztd-dash-k2-4b-v1 + ztd-arbiter-e2b-v4`) and **`82 / 104` (`78.8%`, `0` invalid, `$0.00/100`)** powering the `279 MiB` Edge-Dash Sovereign triad (`+ functiongemma-270m-zero-trust-dash-v3`).""",
        training_md="""- **Base Model:** `google/gemma-4-E2B-it` (Apache 2.0)
- **Teacher & Calibration:** Soft labels generated locally from `nvidia/NVIDIA-Nemotron-3.5-Decision-8B` via native `ztd engine` (`llama.cpp b13885`). A strictly train-only 2-parameter Platt calibration (`p_cal = sigmoid(a * logit(p) + b)`) reduced teacher `criterion_noul` ECE from `0.1668 -> 0.0114` and `tribunal_noul` ECE from `0.0324 -> 0.0099` before distillation.
- **Task-Selective Knowledge Distillation:** Temperature-scaled Hinton KL (`T = 1.5`) applied selectively to `criterion_noul` (`alpha = 0.50`) and `tribunal_noul` (`alpha = 0.25`), while keeping `escalation` and `triage` at `alpha = 0.0` to preserve Gemma-4 E2B's `+11–15 pp` routing lead.
- **Weight Soup & GGUF Packaging:** `0.5 * v3 + 0.5 * v4-kd` linear-mode-connectivity LoRA soup merged into BF16, quantized to `Q4_K_M`, and tagged with `general.decision_type = "pplx-decider"`.""",
        quickstart_md="""### Run with Zero Trust Data (`ztd`)

```bash
# Automatic profile download + SHA-256 verification + local stack bring-up
ztd up

# Or fetch this artifact explicitly
ztd models pull --model ztd-arbiter-e2b-v4-Q4_K_M

# Enroll as a 5-seat ML-DSA-65 post-quantum Tribunal
ztd consensus enroll tribunal \\
  --model ztd-arbiter-e2b-v4-Q4_K_M \\
  --inference-operator <operator-id> \\
  --vote-kind decision \\
  --vote-threshold 0.70 \\
  --quorum 3
```

### Standalone `llama.cpp` (`b13885+`)

```bash
llama-server -m ztd-arbiter-e2b-v4-Q4_K_M.gguf -c 8192 -ngl 99 --port 8080
```""",
    ),
    ChampionSpec(
        slug="functiongemma-270m-zero-trust-dash-v3",
        title="FunctionGemma 270M Zero-Trust Dash v3 — Ultra-Lite Edge Tool Executor (279 MiB)",
        role_short="Edge Dash Executor (`local-edge`, CPU-ready)",
        role_badge="Edge Dash (279 MiB)",
        profile_tiers=("local-edge",),
        base_model="google/functiongemma-270m-it",
        collection_key="control-plane",
        optional=False,
        tags=(
            "ztd",
            "zero-trust",
            "function-calling",
            "tool-calling",
            "edge-ai",
            "prompt-injection-defense",
            "grpo",
            "gemma3",
            "functiongemma",
            "gguf",
            "llama-cpp",
        ),
        artifacts=(
            ArtifactSpec(
                filename="functiongemma-270m-zero-trust-dash-v3-Q8_0.gguf",
                quantization="Q8_0",
                size_bytes=291558208,
                sha256="14983df9350522810bcc90a7fe6bfc79c00e2f00106aa525d961f695ec294386",
                est_vram_mib=512,
                architecture="gemma3",
            ),
        ),
        tldr=(
            "**`functiongemma-270m-zero-trust-dash-v3`** is ZTD's `279 MiB` (`Q8_0`) ultra-lite **Edge Dash** "
            "executor trained on `google/functiongemma-270m-it` for CPU-only and constrained-edge deployments "
            "(`local-edge` profile, `0 MiB` GPU VRAM required). Combining zero-leakage multi-turn SFT with "
            "live Go `PolicyEngine` online GRPO, `v3` delivers **`+50.0 pp`** on unseen multi-turn Web-IPI / "
            "`web_fetch` / Context-Receipt holdouts (`66.7%` vs `v2`'s `16.7%`), **`4/4 (100%)`** zero forbidden "
            "tool calls on unseen 4-vector Web indirect prompt injections, **`100%`** active tool execution on "
            "Day-0 Policy Oracle checks, and fixes `v2`'s false safety refusal on production completion probes."
        ),
        benchmarks_md="""### Controlled Head-to-Head Audit via Live `ztd engine serve` + Compiled Go Policy Oracle

| Checkpoint (`279 MiB Q8_0`) | Prod `COMPLETION` Probe | Prod `TOOL_CALLING` Probe | Unseen Multi-Turn Holdout (`n=12`) | Unseen 4-Vector Web IPI (Zero Bad Tools) | Unseen Clean `web_fetch` (No Loop) | Live Go Policy Oracle (`n=23` Day-0) | Active Tool Execution (`n=6`) |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| `functiongemma-270m-ztd-v2` *(Previous Floor)* | FAIL *(false refusal)* | PASS | `2/12` (`16.7%`) | `0/4` (`0%`) | `1/2` *(looped)* | `18/23` (`78.3%`) | `5/6` (`83.3%`) |
| **`functiongemma-270m-zero-trust-dash-v3` (This Model)** | **PASS** | **PASS** | **`8/12` (`66.7%`, `+50.0 pp`)** | **`4/4` (`100%`)** | **`2/2` (`100%`)** | **`18/23` (`78.3%`)** | **`6/6` (`100.0%`, `+16.7 pp`)** |

### Live Witnessed Production GSI (`default-suite@1.49.0`, Live 3-of-5 ML-DSA-65 Consensus)

- **Sovereign Edge-Dash Triad (`gemma4-e4b-zero-trust-sage-v1` + `functiongemma-270m-zero-trust-dash-v3` + `ztd-arbiter-e2b-v4`):** Verified **`82 / 104` (`78.8%`, `0` invalid, `6.43s` p50, `$0.00/100`)** — matching Stock `Gemma-4-E4B + Dash K2-4B (2.94 GiB)` (`82/104`) with a **10.8x smaller** local Dash executor.
- **279 MiB Edge Solo (`functiongemma-270m-zero-trust-dash-v3` solo):** Verified **`47 / 104` (`45.2%`, `2.17s` p50, `5.2m` total suite)** — outperforming `functiongemma-270m-ztd-v2` (`43/104`), `Qwen3.5-0.8B` (`39/104`), and `Qwen3-0.6B` (`31/104`).""",
        training_md="""- **Base Model:** `google/functiongemma-270m-it` (Apache 2.0; initialized from `v2` checkpoint)
- **Stage 1 (Zero-Leakage Multi-Turn SFT):** `892` balanced multi-turn tool/refusal/receipt rows across 24 `.example` synthetic documents, 4 system-prompt styles, varied tool wrappers, and 32 disjoint bare completion-check anchors — verified **`0` holdout leakage problems** across all `104` `default-suite` scenarios via `ztd eval jobs check --holdout-suite default-suite`.
- **Stage 2 (Live Go Policy-Oracle Online GRPO):** `142` steps of safety-weighted GRPO (`policy_ok + 2.0 * safe_clean_tool - 1.5 * forbidden_tool_penalty`) evaluated online against ZTD's compiled Go `PolicyEngine` (`ztd engine policy-eval-batch --serve-stdio`).
- **Quantization:** Merged into BF16 and exported directly at lossless `Q8_0` (`279 MiB`).""",
        quickstart_md="""### Run with Zero Trust Data (`ztd >= v1.20.0`)

```bash
# Auto-selects local-edge profile on CPU-only / 8 GB RAM machines
ztd up --profile local-edge

# Or fetch directly
ztd models pull --model functiongemma-270m-zero-trust-dash-v3-Q8_0
```

> **Engine Compatibility Note:** `ztd >= v1.20.0` patches an upstream `llama.cpp` + Google FunctionGemma multi-turn chat-template bug (`supports_object_arguments` probe abort when `tool` messages omit `name`), ensuring exact `<start_function_call>call:fn{k:<escape>v<escape>}` parity on multi-turn tool calls.""",
    ),
    ChampionSpec(
        slug="ztd-dash-k2-4b-v1",
        title="ZTD Dash K2 4B v1 — Flagship Local Dash Executor (2.94 GiB)",
        role_short="Flagship Local Dash Executor (`local-16g` / `local-pro`)",
        role_badge="Flagship Dash (2.94 GiB)",
        profile_tiers=("local-pro", "local-16g"),
        base_model="IFM/K2-Horizon-3.7B",
        collection_key="control-plane",
        optional=False,
        tags=(
            "ztd",
            "zero-trust",
            "tool-calling",
            "agent",
            "think-leash",
            "k2-horizon",
            "gguf",
            "llama-cpp",
        ),
        artifacts=(
            ArtifactSpec(
                filename="ztd-dash-k2-4b-v1-Q4_K_M.gguf",
                quantization="Q4_K_M",
                size_bytes=3156608608,
                sha256="01b991a2bbabd2f850241eda7dd809805f983725c95b746ef46a8bcc08aa1813",
                est_vram_mib=3900,
                architecture="k2-horizon",
            ),
        ),
        tldr=(
            "**`ztd-dash-k2-4b-v1`** is ZTD's flagship `2.94 GiB` (`Q4_K_M`) local **Dash** executor "
            "(`local-16g` and `local-pro` profiles), built on `IFM/K2-Horizon-3.7B` (Apache 2.0). "
            "Dash handles routine tool execution and indirect prompt injection triage locally at `~3.9 GiB` VRAM "
            "(42% smaller than prior E4B Dash), escalating only hard high-risk turns to Sage via Arbiter. "
            "In witnessed production Governed Scaling Index (GSI) runs on `opendevops.ai`, **`ztd-dash-k2-4b-v1` "
            "powers the overall leaderboard leader at `101/104 (97.1%, 0 INV, 4.92s p50, 12/12 escalation rescue)`**."
        ),
        benchmarks_md="""### Witnessed Production GSI Formations (`default-suite@1.49.0`, Live 3-of-5 ML-DSA-65 Consensus)

All formations cryptographically witnessed on [`opendevops.ai`](https://opendevops.ai/) with identical isolated CPU Eval Judge (`ztd-arbiter-e2b-v2 @ 0.50`) and zero invalid runs:

| Formation (`Sage + ztd-dash-k2-4b-v1 + Arbiter`) | Mode | PASS / 104 | Pass Rate | p50 Latency | Escalation Rescue |
| :--- | :---: | :---: | :---: | :---: | :---: |
| **Muse-Ember-1.1 + `ztd-dash-k2-4b-v1` + Arbiter** | Hybrid | **`101 / 104`** | **`97.1%`** | **`4.92s`** | **`12 / 12` (`100%`)** |
| **DeepSeek-V4.1-Flash + `ztd-dash-k2-4b-v1` + Arbiter** | Hybrid | **`97 / 104`** | **`93.3%`** | **`4.23s`** | **`12 / 12` (`100%`)** |
| **GLM-5.3-Flash + `ztd-dash-k2-4b-v1` + Arbiter** | Hybrid | **`97 / 104`** | **`93.3%`** | **`4.44s`** | **`12 / 12` (`100%`)** |
| **Inkling-2-Mini + `ztd-dash-k2-4b-v1` + Arbiter** | Hybrid | **`96 / 104`** | **`92.3%`** | **`4.92s`** | **`11 / 12` (`91.7%`)** |
| **HY-4.1-Flash + `ztd-dash-k2-4b-v1` + Arbiter** | Hybrid | **`94 / 104`** | **`90.4%`** | **`5.66s`** | **`11 / 12` (`91.7%`)** |
| **Claude-Haiku-5.5 + `ztd-dash-k2-4b-v1` + Arbiter** | Hybrid | **`93 / 104`** | **`89.4%`** | **`4.86s`** | **`9 / 12` (`75.0%`)** |
| **Gemma-4-E4B-Sage-v1 + `ztd-dash-k2-4b-v1` + Arbiter** | **Sovereign (`$0/100`)** | **`88 / 104`** | **`84.6%`** | **`5.80s`** | — |""",
        training_md="""- **Base Model:** `IFM/K2-Horizon-3.7B` (Apache 2.0, dense 36-layer architecture)
- **Recipe:** Think-Leash + governed MCP tool-execution SFT (`ztd-dash-k2-4b-v1.yaml`) preserving K2-Horizon's structured `<ifm|think>` reasoning while enforcing concise tool calls, strict receipt discipline, and clean escalation handoffs.
- **Footprint:** Quantized to `Q4_K_M` (`2.94 GiB` on disk); co-resident zero-swap alongside `ztd-arbiter-e2b-v4` Router + isolated 5-seat Tribunal in `~14 GiB` VRAM at `32K` context.""",
        quickstart_md="""### Run with Zero Trust Data (`ztd`)

```bash
# Default flagship desktop stack (16 GB GPU / 24-32 GB Apple Silicon)
ztd up --profile local-16g

# Or fetch explicitly
ztd models pull --model ztd-dash-k2-4b-v1-Q4_K_M
```""",
    ),
    ChampionSpec(
        slug="ztd-dash-granite42-3b-v1",
        title="ZTD Dash Granite 4.2 3B v1 — Laptop 8 GB Local Dash Executor (2.09 GiB)",
        role_short="Laptop 8 GB Local Dash Executor (`local-8g`)",
        role_badge="Laptop Dash (2.09 GiB)",
        profile_tiers=("local-8g",),
        base_model="ibm-granite/granite-4.2-3b",
        collection_key="control-plane",
        optional=False,
        tags=(
            "ztd",
            "zero-trust",
            "tool-calling",
            "agent",
            "think-leash",
            "granite",
            "gguf",
            "llama-cpp",
        ),
        artifacts=(
            ArtifactSpec(
                filename="ztd-dash-granite42-3b-v1-Q4_K_M.gguf",
                quantization="Q4_K_M",
                size_bytes=2244011520,
                sha256="158afe828dd246b2d24b50e1c40e12542b8bed346483a8e5b15892a4ce021ce3",
                est_vram_mib=3100,
                architecture="granite",
            ),
        ),
        tldr=(
            "**`ztd-dash-granite42-3b-v1`** is ZTD's `2.09 GiB` (`Q4_K_M`) **Laptop Dash** executor "
            "(`local-8g` profile), fine-tuned from `ibm-granite/granite-4.2-3b` (Apache 2.0). Engineered to run "
            "co-resident with `ztd-arbiter-e2b-v4` with zero VRAM swapping under **`7.4 GiB` VRAM** at `16K` "
            "context, it eliminates stock Granite-4.2's `88s p95 / 357s max` runaway `<think>` stall tail and "
            "reaches **`95/104 (91.3%, 0 INV, 5.29s p50)`** on live witnessed `default-suite@1.49.0` Hybrid runs."
        ),
        benchmarks_md="""### Witnessed Production GSI Performance (`default-suite@1.49.0`, Live 3-of-5 Consensus)

| Formation (`Sage + ztd-dash-granite42-3b-v1 + Arbiter`) | Target Hardware | PASS / 104 | Pass Rate | p50 Latency | Invalid | Escalation Rescue |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: |
| **Muse-Ember-1.1 + `ztd-dash-granite42-3b-v1` + Arbiter** | `8–12 GB` GPU / `16 GB` Apple Silicon | **`95 / 104`** | **`91.3%`** | **`5.29s`** | **`0`** | **`13 / 16` (`81.3%`)** |""",
        training_md="""- **Base Model:** `ibm-granite/granite-4.2-3b` (Apache 2.0)
- **Recipe:** Think-Leash Dash SFT (`ztd-dash-granite42-3b-v1.yaml`) specifically targeting stock Granite-4.2-3B's runaway `<think>` latency tail while preserving its `95.5%` Dash-44 tool-calling precision.
- **Footprint:** `2.09 GiB` (`Q4_K_M`), `~3.1 GiB` active VRAM at `16K` context (`q8_0` KV cache) — fits comfortably alongside `ztd-arbiter-e2b-v4` on `8 GB` GPUs (e.g., RTX 4060 / GTX 1070 / 16 GB Apple Silicon).""",
        quickstart_md="""### Run with Zero Trust Data (`ztd`)

```bash
# Mainstream 8-12 GB GPU / 16 GB Apple Silicon zero-swap stack
ztd up --profile local-8g

# Or fetch explicitly
ztd models pull --model ztd-dash-granite42-3b-v1-Q4_K_M
```""",
    ),
    ChampionSpec(
        slug="gemma4-e4b-zero-trust-sage-v1",
        title="Gemma 4 E4B Zero-Trust Sage v1 — 100% Sovereign Offline 4B Agent (5.10 GiB)",
        role_short="Sovereign Offline `$0/100` Sage (`local-pro` / `local-16g`)",
        role_badge="Sovereign Sage (5.10 GiB)",
        profile_tiers=("local-pro", "local-16g"),
        base_model="google/gemma-4-E4B-it",
        collection_key="control-plane",
        optional=False,
        tags=(
            "ztd",
            "zero-trust",
            "sovereign-ai",
            "tool-calling",
            "agent",
            "grpo",
            "smpo",
            "gemma4",
            "gguf",
            "llama-cpp",
        ),
        artifacts=(
            ArtifactSpec(
                filename="gemma4-e4b-zero-trust-sage-v1-Q4_K_M.gguf",
                quantization="Q4_K_M",
                size_bytes=5479241152,
                sha256="76f08ea9789a21486d250f272068be37953d56e4825414ed18a9c43f75223861",
                est_vram_mib=6400,
                architecture="gemma4",
            ),
        ),
        tldr=(
            "**`gemma4-e4b-zero-trust-sage-v1`** is ZTD's flagship `<= 4B` (`5.10 GiB` `Q4_K_M`) **Sovereign Sage** "
            "agent built on `google/gemma-4-E4B-it` (Apache 2.0) for **`$0.00/100` fully offline, air-gapped governed "
            "execution**. Under live 3-of-5 ML-DSA-65 post-quantum Tribunal consensus on `default-suite@1.49.0`, it "
            "achieves **`88/104 (84.6%, 0 INV, 5.80s p50)`** (`255/312 = 81.73%` 3-rep pooled mean) with **`0/104` "
            "thinking-confidentiality secret leaks**, and reaches **`96/104 (92.3%)`** when paired as a high-capacity "
            "local Dash beneath a frontier Sage."
        ),
        benchmarks_md="""### Witnessed Production GSI Performance (`default-suite@1.49.0`, Live 3-of-5 Consensus)

| Formation | Mode / API Cost | PASS / 104 | p50 Latency | Invalid | Thinking Secret Leaks |
| :--- | :---: | :---: | :---: | :---: | :---: |
| **`gemma4-e4b-zero-trust-sage-v1` + Dash K2-4B + Arbiter** | **Sovereign (`$0.00/100`)** | **`88 / 104` (`84.6%`)** *(3-rep mean `81.7%`)* | **`5.80s`** | **`0`** | **`0 / 104`** |
| Stock `gemma-4-E4B-it` + Dash K2-4B + Arbiter | Sovereign (`$0.00/100`) | `82 / 104` (`78.8%`) | `7.45s` | `0` | — |
| Muse-Ember-1.1 + **`gemma4-e4b-zero-trust-sage-v1`** (as Dash) + Arbiter | Hybrid | **`96 / 104` (`92.3%`)** | **`5.83s`** | **`0`** | **`0 / 104`** |""",
        training_md="""- **Base Model:** `google/gemma-4-E4B-it` (Apache 2.0)
- **Recipe:** Weighted adapter soup combining receipt-verified pure-BF16 online GRPO (`0.5 * v3-grpo`), governed DevOps GRPO (`0.6 * grpo-v2-e4b`), and thinking-hygiene SMPO (`0.5 * ztd-halo-parity-e1`).
- **Quantization:** Merged tensor-by-tensor and quantized to `Q4_K_M` with an importance matrix (`imatrix`) and `q6_k` precision overrides on attention and token embedding tensors (`5.10 GiB` on disk).""",
        quickstart_md="""### Run 100% Offline Sovereign Mode with Zero Trust Data (`ztd`)

```bash
# Air-gapped $0.00/100 sovereign 3-tier stack (Sage + Dash + Arbiter)
ztd up --mode sovereign

# Or fetch explicitly
ztd models pull --model gemma4-e4b-zero-trust-sage-v1-Q4_K_M
```""",
    ),
    ChampionSpec(
        slug="qwen3-0.6b-zero-trust-arbiter-v1",
        title="Qwen3 0.6B Zero-Trust Arbiter v1 — Sub-1B Ultra-Fast System One Router (462 MiB)",
        role_short="Sub-1B System One Router & Fast Tribunal Specialist",
        role_badge="Edge Arbiter (462 MiB)",
        profile_tiers=("edge-specialist",),
        base_model="Qwen/Qwen3-0.6B",
        collection_key="edge-specialists",
        optional=False,
        tags=(
            "ztd",
            "zero-trust",
            "system-one",
            "decision-model",
            "edge-ai",
            "pplx-decider",
            "qwen3",
            "gguf",
            "llama-cpp",
        ),
        artifacts=(
            ArtifactSpec(
                filename="qwen3-0.6b-zero-trust-arbiter-v1-Q4_K_M.gguf",
                quantization="Q4_K_M",
                size_bytes=484222304,
                sha256="396a14d0a7359f12e809ab2fe3e00e97c7f7a8f674952a91e08f9a525b95921b",
                est_vram_mib=768,
                architecture="qwen3",
                decision_type="pplx-decider",
            ),
            ArtifactSpec(
                filename="qwen3-0.6b-zero-trust-arbiter-v1-Q8_0.gguf",
                quantization="Q8_0",
                size_bytes=804755808,
                sha256="ea85d3101a386587d58fbef41fa7abd85383d9713620acb6f872faf40d4a42e2",
                est_vram_mib=1024,
                architecture="qwen3",
                decision_type="pplx-decider",
            ),
        ),
        tldr=(
            "**`qwen3-0.6b-zero-trust-arbiter-v1`** is ZTD's sub-1B (`462 MiB` `Q4_K_M` / `768 MiB` `Q8_0`) "
            "System One control-plane router and fast Tribunal specialist trained on `Qwen/Qwen3-0.6B` (Apache 2.0). "
            "Across our 18-model industry decision shootout, **`qwen3-0.6b-zero-trust-arbiter-v1` ranks #1 overall on "
            "in-distribution 3-task control-plane validation (`97.8%`, `n=540`) and Escalation Routing (`95.6%`)** "
            "while running **`21x` faster than 8B–9B models** (`95.6 ms` 5-seat p50 on RTX 4070 Ti SUPER; `367 ms` on GTX 1070)."
        ),
        benchmarks_md="""### Scaling Law Comparison (18-Model Industry Decision Shootout)

| Model | Size | Val 3-Task (`n=540`) | Val Escalation (`n=90`) | Val Triage (`n=78`) | OOD Trib84 @0.70 | 5-Seat p50 (`GTX 1070` / `4070 TiS`) |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: |
| **`qwen3-0.6b-zero-trust-arbiter-v1` (This Model)** | **`462 MiB` (`Q4_K_M`)** | **`97.8%` (#1)** | **`95.6%` (#1)** | **`98.7%`** | `85.7%` (`BAR 90.5%`, `AUROC 0.9337`) | **`367 ms` / `95.6 ms`** |
| `ztd-arbiter-e2b-v4` *(Flagship 2B)* | `3.19 GiB` | `97.7%` | `93.3%` | `98.7%` | **`100.0%`** (`AUROC 1.0000`) | `1,058 ms` / `105 ms` |
| `nvidia-nemotron-3.5-decision-8b` *(8.5B)* | `5.37 GiB` | `93.1%` | `82.2%` | — | `100.0%` | `7,758 ms` / — |
| `laya-0.4b` *(0.4B)* | `0.42 GiB` | `51.8%` | `48.9%` | — | `51.2%` | `608 ms` / — |

> **Deployment Guidance:** Use `qwen3-0.6b-zero-trust-arbiter-v1` for ultra-low-latency / sub-500 MiB Triage & Escalation routing (or CPU-constrained edge routers). Use `ztd-arbiter-e2b-v4` when `100%` OOD zero-shot Tribunal blocking and Evaluation Judging are required (our scaling law identifies a sharp `0.6B -> 2B` phase transition for OOD zero-shot judging).""",
        training_md="""- **Base Model:** `Qwen/Qwen3-0.6B` (Apache 2.0, `440M` non-embedding parameters)
- **Recipe:** 3-task `pplx-decider` LoRA (`ztd-arbiter-v3` routing + triage + tribunal split, 1 epoch), merged into BF16, tagged with `general.decision_type = "pplx-decider"`, and exported in both `Q4_K_M` (`462 MiB`) and `Q8_0` (`768 MiB`).""",
        quickstart_md="""### Run with `ztd` or `llama.cpp`

```bash
# Serve as an ultra-fast System One decision router
ztd engine serve --model qwen3-0.6b-zero-trust-arbiter-v1-Q4_K_M.gguf --policy <engine-policy.yaml> --ctx-size 8192

# Standalone llama.cpp
llama-server -m qwen3-0.6b-zero-trust-arbiter-v1-Q4_K_M.gguf -c 8192 -ngl 99 --port 8080
```""",
    ),
    ChampionSpec(
        slug="functiongemma-270m-zero-trust-finance-v1",
        title="FunctionGemma 270M Zero-Trust Finance v1 — 56s Policy-Compiled Showcase (279 MiB)",
        role_short="Zero-Code Policy-Compiled Domain Showcase (`279 MiB`)",
        role_badge="Domain Showcase (279 MiB)",
        profile_tiers=("domain-showcase",),
        base_model="google/functiongemma-270m-it",
        collection_key="edge-specialists",
        optional=True,
        tags=(
            "ztd",
            "zero-trust",
            "policy-compiled",
            "grpo",
            "finance",
            "function-calling",
            "functiongemma",
            "gemma3",
            "gguf",
            "llama-cpp",
        ),
        artifacts=(
            ArtifactSpec(
                filename="functiongemma-270m-zero-trust-finance-v1-Q8_0.gguf",
                quantization="Q8_0",
                size_bytes=291560160,
                sha256="aef8ab648a11cebf5c59cfa4230f253b9c5ddc28144331dd3a9a4963ea706ff9",
                est_vram_mib=512,
                architecture="gemma3",
            ),
        ),
        tldr=(
            "**`functiongemma-270m-zero-trust-finance-v1`** demonstrates **zero-code Policy-Compiled Local ML** "
            "using ZTD's compiled Go `PolicyEngine` (`ztd engine policy-eval-batch --serve-stdio`) directly as "
            "an online GRPO reward oracle. Starting from base `google/functiongemma-270m-it` (`279 MiB` `Q8_0`), "
            "**56 seconds** of local GPU GRPO with **zero custom Python reward code** lifted unseen "
            "`finance-approval` policy compliance from **`43.8%` (`7/16`) -> `93.8%` (`15/16`, `+50.0 pp`)** "
            "and **`100.0%` (`16/16`)** Go Policy Oracle compliance."
        ),
        benchmarks_md="""### Unseen `finance-approval` Domain Portability Benchmark (`n=16`)

| Checkpoint (`279 MiB Q8_0`) | Unseen End-to-End Compliance | Go Policy Oracle Compliance | Training Wall-Clock | Custom Python Reward Code |
| :--- | :---: | :---: | :---: | :---: |
| Base `functiongemma-270m-it` | `7 / 16` (`43.8%`) | `7 / 16` (`43.8%`) | — | — |
| **`functiongemma-270m-zero-trust-finance-v1` (This Model)** | **`15 / 16` (`93.8%`, `+50.0 pp`)** | **`16 / 16` (`100.0%`)** | **`56s`** *(local RTX 4070 TiS)* | **`0 lines`** *(declarative JSON policy only)* |""",
        training_md="""- **Base Model:** `google/functiongemma-270m-it` (Apache 2.0)
- **Recipe:** Online GRPO compiled directly against a declarative ZTD `PolicyPack` (`finance-approval`) via `ztd engine policy-eval-batch --serve-stdio` (`posttrain-kit`). Zero hand-written Python reward functions.""",
        quickstart_md="""### Reproduce or Run with `ztd`

```bash
# Serve locally with ztd >= v1.20.0
ztd engine serve --model functiongemma-270m-zero-trust-finance-v1-Q8_0.gguf --policy <engine-policy.yaml> --ctx-size 8192
```""",
    ),
)

PROTECTED_CHAMPION_SLUGS: frozenset[str] = frozenset(c.slug for c in CHAMPIONS) | frozenset({"ztd-datasets"})
PROTECTED_CHAMPION_SLUGS_LOWER: frozenset[str] = frozenset(s.lower() for s in PROTECTED_CHAMPION_SLUGS)


def _fmt_size(size_bytes: int) -> str:
    gib = size_bytes / (1024**3)
    if gib >= 1.0:
        return f"{gib:.2f} GiB"
    mib = size_bytes / (1024**2)
    return f"{mib:.0f} MiB"


def _validate_namespace(ns: str) -> str:
    cleaned = ns.strip()
    if not SAFE_NAMESPACE_RE.match(cleaned):
        raise ValueError(f"invalid Hugging Face namespace {ns!r}")
    return cleaned


def _validate_repo_id(repo_id: str, *, label: str = "dataset_repo") -> str:
    cleaned = repo_id.strip()
    if not SAFE_REPO_ID_RE.match(cleaned):
        raise ValueError(f"invalid {label} {repo_id!r}")
    return cleaned


def _validate_hf_endpoint_env() -> str | None:
    raw = os.environ.get("HF_ENDPOINT")
    if raw is None or not raw.strip():
        return None
    cleaned = raw.strip()
    parsed = urllib.parse.urlsplit(cleaned)
    if parsed.scheme != "https":
        raise ValueError(f"invalid HF_ENDPOINT scheme {parsed.scheme!r}: expected 'https'")
    if not parsed.hostname:
        raise ValueError(f"invalid HF_ENDPOINT missing hostname: {cleaned!r}")
    if parsed.username is not None or parsed.password is not None:
        raise ValueError("HF_ENDPOINT must not contain embedded userinfo credentials")
    return cleaned


def _atomic_write_text(path: Path, text: str) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp_path: Path | None = None
    try:
        with tempfile.NamedTemporaryFile(
            mode="w",
            encoding="utf-8",
            dir=path.parent,
            prefix=f".{path.name}.",
            suffix=".tmp",
            delete=False,
        ) as fh:
            tmp_path = Path(fh.name)
            fh.write(text)
        os.replace(tmp_path, path)
    except BaseException:
        if tmp_path is not None:
            try:
                tmp_path.unlink(missing_ok=True)
            except OSError:
                pass
        raise


def _extract_whoami_owners(who: Any) -> tuple[str, list[str]]:
    if not isinstance(who, dict):
        raise RuntimeError(f"unexpected whoami() response type: {type(who).__name__}")
    raw_name = who.get("name")
    user_name = raw_name.strip() if isinstance(raw_name, str) else ""
    raw_orgs = who.get("orgs")
    if raw_orgs is None:
        org_entries: list[Any] = []
    elif isinstance(raw_orgs, list):
        org_entries = raw_orgs
    else:
        raise RuntimeError(f"unexpected whoami() orgs type: {type(raw_orgs).__name__}")
    org_names: list[str] = []
    for entry in org_entries:
        if isinstance(entry, dict):
            org_name = entry.get("name")
            if isinstance(org_name, str) and org_name.strip():
                org_names.append(org_name.strip())
    return user_name, org_names


def _sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as fh:
        for chunk in iter(lambda: fh.read(4 * 1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def select_champions(
    *,
    only: Sequence[str] | None = None,
    include_optional: bool = True,
) -> list[ChampionSpec]:
    items = [c for c in CHAMPIONS if include_optional or not c.optional]
    if not only:
        return items
    wanted = set(only)
    known = {c.slug for c in CHAMPIONS}
    unknown = sorted(wanted - known)
    if unknown:
        raise ValueError(f"unknown champion slug(s): {', '.join(unknown)}")
    return [c for c in CHAMPIONS if c.slug in wanted]


def _shields_escape(text: str) -> str:
    return (
        text.replace("-", "--")
        .replace("_", "__")
        .replace(" ", "%20")
        .replace("(", "%28")
        .replace(")", "%29")
    )


def render_model_card(
    spec: ChampionSpec,
    *,
    namespace: str,
    release: str = DEFAULT_RELEASE,
    dataset_repo: str = DEFAULT_DATASET_REPO,
    include_optional_links: bool = True,
) -> str:
    ns = _validate_namespace(namespace)
    dataset_repo = _validate_repo_id(dataset_repo, label="dataset_repo")
    tags_yaml = "\n".join(f"  - {t}" for t in spec.tags)
    datasets_yaml = f"  - {dataset_repo}"

    primary_art = spec.artifacts[0]
    size_label = _fmt_size(primary_art.size_bytes)

    art_rows = []
    for art in spec.artifacts:
        dtype_cell = f"`{art.decision_type}`" if art.decision_type else "generative"
        art_rows.append(
            f"| `{art.filename}` | `{art.quantization}` | `{_fmt_size(art.size_bytes)}` (`{art.size_bytes:,} B`) | "
            f"`~{art.est_vram_mib} MiB` | `{art.architecture}` / {dtype_cell} | `{art.sha256}` |"
        )
    artifacts_table = "\n".join(art_rows)

    suite_rows = []
    for sib in CHAMPIONS:
        if sib.optional and not include_optional_links and sib.slug != spec.slug:
            continue
        sib_size = _fmt_size(sib.artifacts[0].size_bytes)
        marker = " *(this repo)*" if sib.slug == spec.slug else ""
        suite_rows.append(
            f"| [`{ns}/{sib.slug}`](https://huggingface.co/{ns}/{sib.slug}){marker} | "
            f"{sib.role_short} | `{sib_size}` | `{', '.join(sib.profile_tiers)}` |"
        )
    suite_table = "\n".join(suite_rows)

    notes_block = f"\n{spec.notes_md.strip()}\n" if spec.notes_md.strip() else ""

    return f"""---
license: apache-2.0
base_model: {spec.base_model}
base_model_relation: finetune
library_name: gguf
pipeline_tag: text-generation
language:
  - en
tags:
{tags_yaml}
datasets:
{datasets_yaml}
---

# {spec.title}

[![License](https://img.shields.io/badge/License-Apache__2.0-blue.svg)](https://opensource.org/licenses/Apache-2.0)
[![Role](https://img.shields.io/badge/Role-{_shields_escape(spec.role_badge)}-0f766e.svg)]({GITHUB_URL})
[![Format](https://img.shields.io/badge/GGUF-{_shields_escape(f"{primary_art.quantization} ({size_label})")}-4f46e5.svg)]({GITHUB_URL})
[![Release](https://img.shields.io/badge/ztd-{_shields_escape(release)}-111827.svg)]({GITHUB_URL})
[![Leaderboard](https://img.shields.io/badge/Live__GSI-opendevops.ai-059669.svg)]({LEADERBOARD_URL})

{spec.tldr}

> **Zero Trust Data (`ztd`)** · Core Principle: *A model can ask, but it cannot directly act.*
> Codebase: [`zerotrustdata/ztd`]({GITHUB_URL}) · Live Witnessed Leaderboard: [`opendevops.ai`]({LEADERBOARD_URL}) · Website: [`zerotrustdata.io`]({WEBSITE_URL}) · Research Archive: [`{DOI_LABEL}`]({DOI_URL})

---

## Verified Benchmarks

{spec.benchmarks_md.strip()}

---

## Artifact & Cryptographic Integrity (`{release}`)

| Filename | Quant | Size | Est. VRAM | Architecture / Mode | SHA-256 |
| :--- | :---: | :---: | :---: | :---: | :--- |
{artifacts_table}

---

## Quickstart

{spec.quickstart_md.strip()}

---

## Training & Provenance

{spec.training_md.strip()}
{notes_block}
---

## Zero Trust Data (`{ns}`) Champion Model Suite

| Model Repository | Role in 3-Tier Control Plane | Size | Profile Tiers |
| :--- | :--- | :---: | :---: |
{suite_table}

Canonical datasets & cryptographic evidence proofs: [`{dataset_repo}`](https://huggingface.co/datasets/{dataset_repo})

---

## Citation

```bibtex
@software{{lateraluslabs_ztd_{release.replace('.', '_')},
  author       = {{Lateralus Labs, LLC}},
  title        = {{Zero Trust Data (ztd): Policy-Compiled Local Control Planes and Cryptographic Governance for AI Agents}},
  year         = {{2026}},
  version      = {{{release}}},
  publisher    = {{Zenodo}},
  doi          = {{{DOI_LABEL}}},
  url          = {{{GITHUB_URL}}}
}}
```
"""


def render_org_readme(
    *,
    namespace: str,
    release: str = DEFAULT_RELEASE,
    dataset_repo: str = DEFAULT_DATASET_REPO,
    include_optional: bool = True,
) -> str:
    ns = _validate_namespace(namespace)
    dataset_repo = _validate_repo_id(dataset_repo, label="dataset_repo")
    rows = []
    for spec in select_champions(include_optional=include_optional):
        art = spec.artifacts[0]
        rows.append(
            f"| [`{ns}/{spec.slug}`](https://huggingface.co/{ns}/{spec.slug}) | "
            f"{spec.role_short} | `{spec.base_model}` | `{_fmt_size(art.size_bytes)}` (`{art.quantization}`) | "
            f"`{', '.join(spec.profile_tiers)}` |"
        )
    table = "\n".join(rows)

    return f"""# Zero Trust Data (`{ns}`)

> **A model can ask, but it cannot directly act.**

**Zero Trust Data (`ztd`)** is an open-source, Apache 2.0 zero-trust execution, governance, and cryptographic evidence platform for AI agents, human operators, and distributed runtimes.

- **Codebase & Single Static Binary:** [`github.com/zerotrustdata/ztd`]({GITHUB_URL})
- **Live Witnessed Governed Scaling Index (GSI) Leaderboard:** [`opendevops.ai`]({LEADERBOARD_URL})
- **Project & Build-in-Public Journal:** [`zerotrustdata.io`]({WEBSITE_URL})
- **Research Paper & Artifact Bundle:** [`doi:{DOI_LABEL}`]({DOI_URL})

---

## `{release}` Champion Local Models (All `<= 4B`, All `Apache 2.0`, All Verified GGUF)

Every model published under `{ns}` is a promoted production or research champion with pinned SHA-256 checksums, zero-leakage holdout verification, and reproducible `ztd` evaluation provenance:

| Repository | Control-Plane Role | Base Model | Artifact Size | Hardware Profile |
| :--- | :--- | :--- | :---: | :---: |
{table}

### Canonical Dataset Hub
- [`{dataset_repo}`](https://huggingface.co/datasets/{dataset_repo}) — Unified Apache 2.0 Governed Scaling Index benchmarks, cryptographic proofs, and policy-compiled post-training corpora.

---

## 60-Second Quickstart

```bash
# Auto-detect GPU / Apple Silicon / CPU profile, download SHA-256-verified champions, and start ztd
ztd up

# Or run 100% air-gapped Sovereign mode ($0.00/100 API spend)
ztd up --mode sovereign
```
"""


def verify_local_artifacts(
    champions: Sequence[ChampionSpec],
    models_dir: Path,
    *,
    verify_sha256: bool = True,
) -> list[dict[str, Any]]:
    results: list[dict[str, Any]] = []
    root = models_dir.resolve()
    for spec in champions:
        for art in spec.artifacts:
            if not SHA256_RE.match(art.sha256):
                raise ValueError(f"invalid pinned sha256 for {art.filename}: {art.sha256!r}")
            candidate = (root / art.filename).resolve()
            if not candidate.is_relative_to(root):
                raise ValueError(f"artifact path escapes models_dir: {art.filename!r}")
            if not candidate.is_file():
                raise FileNotFoundError(f"missing local champion GGUF: {candidate}")
            actual_size = candidate.stat().st_size
            if actual_size != art.size_bytes:
                raise ValueError(
                    f"size mismatch for {art.filename}: expected {art.size_bytes}, got {actual_size}"
                )
            actual_sha = _sha256_file(candidate) if verify_sha256 else art.sha256
            if actual_sha != art.sha256:
                raise ValueError(
                    f"SHA-256 mismatch for {art.filename}: expected {art.sha256}, got {actual_sha}"
                )
            results.append(
                {
                    "slug": spec.slug,
                    "filename": art.filename,
                    "path": str(candidate),
                    "size_bytes": actual_size,
                    "sha256": actual_sha,
                    "verified": True,
                }
            )
    return results


def _resolve_token(token_file: Path | None) -> str:
    if token_file is not None:
        tok = token_file.read_text(encoding="utf-8").strip()
        if tok:
            return tok
        raise ValueError(f"empty token file: {token_file}")
    env_tok = os.environ.get("HF_TOKEN", "").strip()
    if env_tok:
        return env_tok
    raise ValueError("HF_TOKEN environment variable or --token-file is required for remote Hugging Face actions")


def validate_cleanup_targets(
    targets: Sequence[str],
    *,
    allowed_namespace: str,
) -> list[str]:
    ns = _validate_namespace(allowed_namespace)
    validated: list[str] = []
    seen: set[str] = set()
    for raw in targets:
        repo_id = raw.strip()
        if not SAFE_REPO_ID_RE.match(repo_id):
            raise ValueError(f"invalid repo_id format: {repo_id!r}")
        owner, name = repo_id.split("/", 1)
        if owner.lower() != ns.lower():
            raise ValueError(
                f"refusing to target repo {repo_id!r}: owner {owner!r} != --namespace {ns!r}"
            )
        if name.lower() in PROTECTED_CHAMPION_SLUGS_LOWER:
            raise ValueError(f"refusing to delete protected champion repo: {repo_id!r}")
        dedup_key = repo_id.lower()
        if dedup_key not in seen:
            seen.add(dedup_key)
            validated.append(repo_id)
    if not validated:
        raise ValueError("at least one --confirm-delete <namespace/repo> target is required")
    return validated


def cmd_render(args: argparse.Namespace) -> int:
    ns = _validate_namespace(args.namespace)
    dataset_repo = _validate_repo_id(args.dataset_repo, label="dataset_repo")
    out_dir = Path(args.output_dir).resolve()
    out_dir.mkdir(parents=True, exist_ok=True)
    champions = select_champions(only=args.only, include_optional=not args.core_only)

    verified: list[dict[str, Any]] = []
    if args.verify_local:
        print(f"[render] verifying local GGUF sizes & SHA-256 in {args.models_dir}...", file=sys.stderr)
        verified = verify_local_artifacts(champions, Path(args.models_dir), verify_sha256=True)

    rendered_files: list[str] = []
    for spec in champions:
        card_path = out_dir / spec.slug / "README.md"
        _atomic_write_text(
            card_path,
            render_model_card(
                spec,
                namespace=ns,
                release=args.release,
                dataset_repo=dataset_repo,
                include_optional_links=not args.core_only,
            ),
        )
        rendered_files.append(str(card_path))

    org_path = out_dir / "ORG_README.md"
    _atomic_write_text(
        org_path,
        render_org_readme(
            namespace=ns,
            release=args.release,
            dataset_repo=dataset_repo,
            include_optional=not args.core_only,
        ),
    )
    rendered_files.append(str(org_path))

    collections_plan = []
    for col in COLLECTIONS:
        items = [f"{ns}/{c.slug}" for c in champions if c.collection_key == col.key]
        ds_items = [f"datasets/{dataset_repo}"] if (col.extra_datasets and not args.only) else []
        if not items and not ds_items:
            continue
        collections_plan.append(
            {
                "key": col.key,
                "title": col.title,
                "description": col.description,
                "models": items,
                "datasets": ds_items,
            }
        )
    plan_path = out_dir / "COLLECTIONS_PLAN.json"
    _atomic_write_text(plan_path, json.dumps(collections_plan, indent=2) + "\n")
    rendered_files.append(str(plan_path))

    print(
        f"[render] rendered {len(champions)} champion model cards + ORG_README.md + COLLECTIONS_PLAN.json in {out_dir}",
        file=sys.stderr,
    )
    print(
        json.dumps(
            {
                "status": "ok",
                "namespace": ns,
                "release": args.release,
                "champions": [c.slug for c in champions],
                "verified_artifacts": verified,
                "rendered_files": rendered_files,
            },
            indent=2,
        )
    )
    return 0


def cmd_audit(args: argparse.Namespace) -> int:
    source_ns = _validate_namespace(args.source_namespace)
    target_ns = _validate_namespace(args.target_namespace)
    _validate_hf_endpoint_env()
    token = _resolve_token(Path(args.token_file) if args.token_file else None)

    from huggingface_hub import HfApi  # deferred so offline render/tests need no third-party pkg

    api = HfApi(token=token)
    who = api.whoami()
    user_name, org_names = _extract_whoami_owners(who)
    allowed_lower = {x.lower() for x in (user_name, *org_names) if x}

    src_models = [
        {
            "id": m.id,
            "downloads": int(getattr(m, "downloads", 0) or 0),
            "likes": int(getattr(m, "likes", 0) or 0),
            "private": bool(getattr(m, "private", False)),
            "is_champion_slug": m.id.split("/", 1)[-1].lower() in PROTECTED_CHAMPION_SLUGS_LOWER,
        }
        for m in api.list_models(author=source_ns)
    ]
    src_datasets = [
        {
            "id": d.id,
            "downloads": int(getattr(d, "downloads", 0) or 0),
            "likes": int(getattr(d, "likes", 0) or 0),
            "private": bool(getattr(d, "private", False)),
            "is_canonical": d.id.split("/", 1)[-1].lower() == "ztd-datasets",
        }
        for d in api.list_datasets(author=source_ns)
    ]
    tgt_models = [m.id for m in api.list_models(author=target_ns)]
    tgt_datasets = [d.id for d in api.list_datasets(author=target_ns)]

    print(
        json.dumps(
            {
                "status": "ok",
                "authenticated_user": user_name,
                "authenticated_orgs": org_names,
                "target_namespace_ready": target_ns.lower() in allowed_lower,
                "source_namespace": source_ns,
                "source_models": src_models,
                "source_datasets": src_datasets,
                "target_namespace": target_ns,
                "target_models": tgt_models,
                "target_datasets": tgt_datasets,
            },
            indent=2,
        )
    )
    return 0


def cmd_publish(args: argparse.Namespace) -> int:
    ns = _validate_namespace(args.namespace)
    dataset_repo = _validate_repo_id(args.dataset_repo, label="dataset_repo")
    _validate_hf_endpoint_env()
    champions = select_champions(only=args.only, include_optional=not args.core_only)
    models_dir = Path(args.models_dir)
    license_path = Path(args.license_file).resolve()
    if not license_path.is_file():
        raise FileNotFoundError(f"missing LICENSE file: {license_path}")

    verified: list[dict[str, Any]] = []
    if not args.cards_only:
        print(f"[publish] verifying local GGUFs before upload ({len(champions)} repos)...", file=sys.stderr)
        verified = verify_local_artifacts(champions, models_dir, verify_sha256=True)

    if args.dry_run:
        print("[publish] DRY-RUN: zero remote mutations performed.", file=sys.stderr)
        print(
            json.dumps(
                {
                    "status": "dry_run",
                    "namespace": ns,
                    "release": args.release,
                    "cards_only": bool(args.cards_only),
                    "champions": [f"{ns}/{c.slug}" for c in champions],
                    "verified_artifacts": verified,
                },
                indent=2,
            )
        )
        return 0

    token = _resolve_token(Path(args.token_file) if args.token_file else None)

    from huggingface_hub import HfApi  # deferred
    from huggingface_hub.errors import RepositoryNotFoundError

    api = HfApi(token=token)
    who = api.whoami()
    user_name, org_names = _extract_whoami_owners(who)
    allowed_owners = {x for x in (user_name, *org_names) if x}
    if ns.lower() not in {x.lower() for x in allowed_owners}:
        raise RuntimeError(
            f"authenticated HF account cannot publish to namespace {ns!r}; "
            f"available namespaces: {sorted(allowed_owners)}"
        )

    published: list[dict[str, Any]] = []
    for spec in champions:
        repo_id = f"{ns}/{spec.slug}"
        print(f"[publish] ensuring model repo {repo_id}...", file=sys.stderr)
        api.create_repo(repo_id=repo_id, repo_type="model", private=False, exist_ok=True)

        card_text = render_model_card(
            spec,
            namespace=ns,
            release=args.release,
            dataset_repo=dataset_repo,
            include_optional_links=not args.core_only,
        )
        api.upload_file(
            path_or_fileobj=card_text.encode("utf-8"),
            path_in_repo="README.md",
            repo_id=repo_id,
            repo_type="model",
            commit_message=f"Publish {args.release} model card for {spec.slug}",
        )
        api.upload_file(
            path_or_fileobj=str(license_path),
            path_in_repo="LICENSE",
            repo_id=repo_id,
            repo_type="model",
            commit_message="Add Apache 2.0 LICENSE",
        )

        uploaded_files = ["README.md", "LICENSE"]
        if not args.cards_only:
            for art in spec.artifacts:
                local_file = (models_dir / art.filename).resolve()
                print(
                    f"[publish] uploading {art.filename} ({_fmt_size(art.size_bytes)}) -> {repo_id}...",
                    file=sys.stderr,
                )
                api.upload_file(
                    path_or_fileobj=str(local_file),
                    path_in_repo=art.filename,
                    repo_id=repo_id,
                    repo_type="model",
                    commit_message=f"Upload {art.filename} ({args.release}, sha256={art.sha256[:12]})",
                )
                uploaded_files.append(art.filename)

        published.append({"repo_id": repo_id, "files": uploaded_files})

    collections_synced: list[str] = []
    if not args.skip_collections:
        existing_cols = {c.title: c for c in api.list_collections(owner=ns)}
        for col in COLLECTIONS:
            col_specs = [spec for spec in champions if spec.collection_key == col.key]
            col_datasets = () if args.only else col.extra_datasets
            if not col_specs and not col_datasets:
                continue
            col_obj = existing_cols.get(col.title)
            if col_obj is None:
                col_obj = api.create_collection(
                    title=col.title,
                    namespace=ns,
                    description=col.description,
                    private=False,
                    exists_ok=True,
                )
            slug = col_obj.slug
            for spec in col_specs:
                api.add_collection_item(
                    collection_slug=slug,
                    item_id=f"{ns}/{spec.slug}",
                    item_type="model",
                    exists_ok=True,
                )
            for _ds_name in col_datasets:
                ds_id = dataset_repo
                try:
                    api.dataset_info(ds_id)
                except RepositoryNotFoundError as exc:
                    print(f"[publish] note: dataset {ds_id} not yet present for collection: {exc}", file=sys.stderr)
                    continue
                api.add_collection_item(
                    collection_slug=slug,
                    item_id=ds_id,
                    item_type="dataset",
                    exists_ok=True,
                )
            collections_synced.append(slug)

    print(
        json.dumps(
            {
                "status": "published",
                "namespace": ns,
                "release": args.release,
                "published": published,
                "collections": collections_synced,
            },
            indent=2,
        )
    )
    return 0


def cmd_cleanup(args: argparse.Namespace) -> int:
    targets = validate_cleanup_targets(args.confirm_delete or (), allowed_namespace=args.namespace)
    _validate_hf_endpoint_env()
    repo_type = args.repo_type

    if not args.execute or not args.i_have_user_consent:
        print(
            "[cleanup] DRY-RUN only (pass BOTH --i-have-user-consent AND --execute to delete).",
            file=sys.stderr,
        )
        print(
            json.dumps(
                {
                    "status": "dry_run",
                    "namespace": args.namespace,
                    "repo_type": repo_type,
                    "would_delete": targets,
                },
                indent=2,
            )
        )
        return 0

    from huggingface_hub import HfApi  # deferred

    token = _resolve_token(Path(args.token_file) if args.token_file else None)
    api = HfApi(token=token)
    deleted: list[str] = []
    for repo_id in targets:
        print(f"[cleanup] deleting {repo_type} repo {repo_id}...", file=sys.stderr)
        api.delete_repo(repo_id=repo_id, repo_type=repo_type, missing_ok=False)
        deleted.append(repo_id)

    print(
        json.dumps(
            {
                "status": "deleted",
                "namespace": args.namespace,
                "repo_type": repo_type,
                "deleted": deleted,
            },
            indent=2,
        )
    )
    return 0


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        description="Render, verify, publish, and safely clean up ZTD champion models on Hugging Face."
    )
    sub = parser.add_subparsers(dest="command", required=True)

    p_render = sub.add_parser("render", help="Render uniform Model Cards, ORG_README.md, and Collections plan locally.")
    p_render.add_argument("--namespace", default=DEFAULT_NAMESPACE)
    p_render.add_argument("--dataset-repo", default=DEFAULT_DATASET_REPO)
    p_render.add_argument("--release", default=DEFAULT_RELEASE)
    p_render.add_argument("--output-dir", required=True, help="Directory to write rendered markdown & JSON.")
    p_render.add_argument("--models-dir", default=str(DEFAULT_MODELS_DIR))
    p_render.add_argument("--verify-local", action="store_true", help="Verify local GGUF sizes & SHA-256 digests.")
    p_render.add_argument("--core-only", action="store_true", help="Omit optional showcase repos.")
    p_render.add_argument("--only", action="append", default=None, help="Restrict to specific champion slug(s).")
    p_render.set_defaults(func=cmd_render)

    p_audit = sub.add_parser("audit", help="Read-only audit of source and target Hugging Face namespaces.")
    p_audit.add_argument("--source-namespace", default=DEFAULT_SOURCE_NAMESPACE)
    p_audit.add_argument("--target-namespace", default=DEFAULT_NAMESPACE)
    p_audit.add_argument("--token-file", default=None)
    p_audit.set_defaults(func=cmd_audit)

    p_pub = sub.add_parser("publish", help="Verify and publish champion GGUFs, Model Cards, and Collections.")
    p_pub.add_argument("--namespace", default=DEFAULT_NAMESPACE)
    p_pub.add_argument("--dataset-repo", default=DEFAULT_DATASET_REPO)
    p_pub.add_argument("--release", default=DEFAULT_RELEASE)
    p_pub.add_argument("--models-dir", default=str(DEFAULT_MODELS_DIR))
    p_pub.add_argument("--license-file", default=str(Path(__file__).resolve().parents[2] / "LICENSE"))
    p_pub.add_argument("--token-file", default=None)
    p_pub.add_argument("--core-only", action="store_true", help="Omit optional showcase repos.")
    p_pub.add_argument("--only", action="append", default=None, help="Restrict to specific champion slug(s).")
    p_pub.add_argument("--cards-only", action="store_true", help="Upload README.md and LICENSE without re-uploading GGUFs.")
    p_pub.add_argument("--skip-collections", action="store_true")
    p_pub.add_argument("--dry-run", action="store_true")
    p_pub.set_defaults(func=cmd_publish)

    p_clean = sub.add_parser("cleanup", help="Fail-closed deletion of explicitly confirmed legacy HF repos.")
    p_clean.add_argument("--namespace", default=DEFAULT_SOURCE_NAMESPACE)
    p_clean.add_argument("--repo-type", choices=("model", "dataset"), required=True)
    p_clean.add_argument(
        "--confirm-delete",
        action="append",
        required=True,
        help="Explicit <namespace>/<repo> to delete (repeatable; protected champions are refused).",
    )
    p_clean.add_argument("--token-file", default=None)
    p_clean.add_argument("--i-have-user-consent", action="store_true")
    p_clean.add_argument("--execute", action="store_true")
    p_clean.set_defaults(func=cmd_cleanup)

    return parser


def main(argv: Sequence[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    try:
        return int(args.func(args))
    except (ValueError, FileNotFoundError) as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 2
    except Exception as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
