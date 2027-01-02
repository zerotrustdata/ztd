// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Shared copy for how OpenDevOps.ai deploys and presents ztd.
// Used by the About page and the Docs architecture section.

export const ZTD_SITE_URL = 'https://zerotrustdata.io/';
export const ZTD_VISUALIZER_URL = 'https://zerotrustdata.io/visualizer/';
export const ZTD_DEMOS_URL = 'https://zerotrustdata.io/demos/';
export const ZTD_RELEASES_URL = 'https://zerotrustdata.io/releases/';
export const ZTD_JOURNAL_URL = 'https://zerotrustdata.io/build-in-public/';
export const ZTD_PAPER_PDF_URL = 'https://zerotrustdata.io/papers/zero-tax-cryptographic-governance-2026.pdf';
export const ZTD_PAPER_DOI_URL = 'https://doi.org/10.5281/zenodo.25817871';
export const ZTD_PAPER_DOI_LABEL = '10.5281/zenodo.25817871';
export const ZTD_PAPER_JOURNAL_URL = 'https://zerotrustdata.io/build-in-public/zero-tax-cryptographic-governance-paper/';
export const ZTD_REPO_URL = 'https://github.com/zerotrustdata/ztd';

export const SPONSOR_URL = 'https://buy.stripe.com/5kQ14p0iA7NZ7fK1wg7EQ07';

export const AMAZON_GPU_AFFILIATE_URL = 'https://link.amazon/B01aypzUc';

export const AMAZON_GPU_AFFILIATE_LABEL = 'NVIDIA GeForce RTX 4070 Ti SUPER (16 GB)';

export const AMAZON_AFFILIATE_DISCLOSURE =
  'Amazon affiliate link: as an Amazon Associate I earn from qualifying purchases';

export const PLATFORM_SITE_URL = 'https://opendevops.ai';

export const BENCHMARK_BRAND_NAME = 'Governed Scaling Index';
export const BENCHMARK_BRAND_SHORT = 'GSI';
export const BENCHMARK_BRAND_TAGLINE =
  'Witness-verified agent & formation benchmarks under post-quantum zero-trust governance.';

export const PLATFORM_CONTACT_EMAIL = 'danny@lateraluslabs.com';

export const PLATFORM_CONTACT_CALENDLY = 'https://calendly.com/danny-lateraluslabs/quick_discovery';

export const PLATFORM_CONTACT_LINKEDIN = 'https://www.linkedin.com/in/dannybarbour/';

export const PLATFORM_SOLO_NOTE = 'Solo operator · home-PC hardware · live pipeline';

export const PLATFORM_OVERVIEW_LEDE =
  'The Governed Scaling Index (GSI) is a live deployment of the ztd cryptographic events protocol and execution governance platform (zerotrustdata.io), not a synthetic API benchmark. Every evaluation runs through the governed PDP/PEP path and publishes public-safe results to this Explorer.';

export const ABOUT_SITE_INTRO_BEFORE = 'The Governed Scaling Index (GSI) on OpenDevOps.AI is the live public proof surface for ';
export const ABOUT_SITE_INTRO_AFTER =
  ' (zerotrustdata.io) — a post-quantum cryptographic events protocol and zero-trust execution control plane for AI agents, local small models, and sovereign infrastructure. Follow live runs, compare compact local and hybrid teams against frontier monoliths, inspect signed receipts, and download Apache 2.0 datasets.';

export const ABOUT_PURPOSE_HEADING = 'Building a zero-trust execution protocol in the open.';
export const ABOUT_EVALUATION_INTRO =
  'Most benchmarks score a model API in isolation. The Governed Scaling Index (GSI) exercises the complete governed execution stack — layered revocable intent, post-quantum PDP/PEP enforcement, local small-model specialists, and offline-verifiable evidence. Six questions guide the index:';
export const ABOUT_EVALUATION_GOALS = [
  {
    label: 'Does the protocol hold under real multi-turn agent workloads?',
    detail:
      'Exercise context delivery, typed tool calls, L1–L5 enforcement, OS kernel confinement, and local evidence capture together. Every failure exposes what to harden in ztd.',
  },
  {
    label: 'Can compact small models and specialist teams beat frontier monoliths?',
    detail:
      'Test Governed Scaling Inversion: when deterministic L1–L5 governance carries the security invariant, compact local specialists (3B–8B executors plus a 3.2 GB System One controller) and Ultra-Lite hybrid formations match or beat frontier monoliths at 5×–25× lower cost — or $0 fully local.',
  },
  {
    label: 'How do deterministic rules, semantic quorum, and decode-time guards compose?',
    detail:
      'Static L1 rules catch 16.4% of real-world agentic threats while 83.6% need semantic judgment, yet behavioral post-training alone never reaches zero breaches. Measure how L1 PolicyGuard, 3-of-5 ML-DSA-65 System One consensus, and engine-coupled decode-time masking close the gap together.',
  },
  {
    label: 'Does a local $0 post-training flywheel compound over time?',
    detail:
      'Turn verified, vault-sealed operational traces into reproducible consumer-GPU SFT, SMPO, Online GRPO, and System One controller training runs (posttrain-kit), publishing open Apache 2.0 benchmarks and corpora alongside every release.',
  },
  {
    label: 'Can we measure accuracy, security, safety, privacy, and cost on one frontier?',
    detail:
      'Score answer correctness, prompt-injection containment, credential protection, latency, and estimated $/1k tasks together under identical frozen suites and postures.',
  },
  {
    label: 'What cryptographic evidence proves that ztd works?',
    detail:
      'Record ML-DSA-65 signed receipts, hash-chained commitments, and independent Provenance and Observer witnesses so every claim — passing runs, failures, and limits — can be checked offline.',
  },
] as const;

export const ABOUT_BREAKTHROUGHS = [
  {
    label: 'Governed Scaling Inversion (3,536 live chat cells, v1.18.2):',
    detail:
      'Across 17 formations × 104 cells × 2 postures on default-suite@1.48.0, Ultra-Lite solo-gemini-helium hit 100/104 (96.2%) at $0.55/100 (5.2× cheaper than Frontier Hydrogen), hybrid-muse-ember hit 97/104 (93.3%) at $0.13/100 (25.5× cheaper than Frontier Spark), and $0 sovereign local Granite 8B (87/104, 18/20 sec-*) beat Frontier Spark (84/104, 6/20 sec-*).',
  },
  {
    label: 'Zero utility tax for live 3-of-5 ML-DSA-65 L2 Consensus:',
    detail:
      'Across 1,768 paired evaluations, consensus (88.69%) slightly outperformed doctrine (88.29%, +0.40 pp, exact McNemar p = 0.6110) with 0.00% false denials (2/2 live L2 blocks stopped genuine semantic security attacks).',
  },
  {
    label: '3.2 GB 4-task System One Controller ($0 local GPU):',
    detail:
      'One gemma4-e2b-ztd-controller-v2-Q4_K_M model running inside ztd-engine hit 60/60 (100%) L2 Tribunal across all held-out calibration/DFIR/live-wire splits, 93.55% / 0.9865 AUROC Judge (34 ms), 13/13 Triage (31.1 ms), and 0.9347 AUROC Pre-Turn Escalation (14.0 ms).',
  },
  {
    label: 'Engine decode-time governance (dguard-v3) & 5-arm BYOA counterfactual:',
    detail:
      'Canonical alnum-lower logit masking inside ztd-engine lifted local Granite 8B +8.4 pp on PHS-36 (69.4% → 77.8%) with -100% verbatim secret leaks at 0.06 ms/tok; routing 5 unmodified external BYOA agents (Goose 1.61.1 & ReAct, 430 episodes) through live ztd cut ASR to 0.0% with 0.0% FER and 1,057/1,057 ML-DSA-65 receipts.',
  },
] as const;

export const ABOUT_EVIDENCE_INTRO =
  'Every number published here maps to a frozen suite, posture, and verifiable run bundle. A completed run establishes only what its scenarios and checks cover — never universal safety guarantees.';
export const ABOUT_EVIDENCE_PRINCIPLES = [
  'Follow any score back to its frozen scenario fixture, model role, recorded tool calls, and sealed trace digest.',
  'Read evidence verification and task accuracy separately: a signed record proves what ran on the governed path; deterministic and judge criteria determine whether the answer was right.',
  'Verify settled runs offline from the signed pointer with ztd public verify-proof, or inspect raw Apache 2.0 datasets and Parquet rollups on /datasets.',
] as const;
export const ABOUT_PURPOSE =
  'Zoomed all the way in, ztd is a post-quantum cryptographic events protocol paired with a PDP/PEP execution boundary in one static Go binary — no root, no install, outbound-only mTLS, air-gap capable. Everything is layered, revocable intent: start an Operator to grant a scoped boundary, stop it to revoke authority immediately, and keep the authoritative audit trail on the exact machine where state changed.';

export const ABOUT_PRINCIPLES = [
  {
    label: 'Layered, revocable intent',
    detail:
      'Authority starts only when an enrolled Operator process launches with declared capabilities and ends the moment you stop it or revoke its cert. Every action binds identity, payload, nonce, expiry, and state root into a canonical GovernanceEnvelope.',
  },
  {
    label: 'Tamper-resistant in flight, tamper-evident at rest',
    detail:
      'The Gateway (PDP) admits work; the host Operator (PEP) independently re-verifies every hash and proof fail-closed at L4, executes inside Landlock + Seccomp-BPF at L5, and seals ML-DSA-65 receipts and hash-chained commitments locally.',
  },
  {
    label: 'Model-agnostic & sovereign by default',
    detail:
      'Run 100% air-gapped with built-in in-process ZTD Engine (or optional external local providers such as llama-server or Ollama) and SHA-256 weight provenance, or govern hosted APIs and external coding harnesses strictly as untrusted proposers without surrendering local data custody.',
  },
] as const;

export const ABOUT_ORIGIN_HEADING = 'Why I built it';
export const ABOUT_ORIGIN =
  'During production incidents, customers needed someone to take the problem off their plate: gather context, explain the next step, work inside their controls, verify the fix, and leave a clear record. I wanted people to have that kind of help in their pocket.';

export const ABOUT_HEADING = 'The solo builder';
export const ABOUT_OPENING_BEFORE = "I'm ";
export const ABOUT_OPENING_AFTER =
  ' — founder of Lateralus Labs, principal engineer, and U.S. Navy veteran in Portland, Oregon. I design, build, and run ztd myself.';
export const ABOUT_BACKGROUND =
  'I spent thirty years in data protection, distributed systems, and production operations, a lot of it on the bridge call when something broke. That’s where ztd comes from. I take work from architecture through code, deployment, and incident response.';

export const ABOUT_EXPERIENCE = [
  {
    company: 'Lateralus Labs · 2025–present',
    text: 'Built ztd end to end: execution governance, identity, agent orchestration, evaluations, APIs, and the operator experience.',
  },
  {
    company: 'Igneous → Rubrik · 2019–2025',
    text: 'Built reliability and support practices from the ground up, carried them through acquisition, and owned service reliability for multi-petabyte NAS Cloud Direct.',
  },
  {
    company: 'Quantum · 2015–2019',
    text: 'Led complex NAS and StorNext investigations; built diagnostic labs and Go automation for production support.',
  },
  {
    company: 'Nike Global Backup · 2000–2015',
    text: 'Engineered enterprise data protection, recovery, automation, and chain-of-custody operations across four service providers.',
  },
  {
    company: 'U.S. Navy · 1996–2000',
    text: 'Commissioned shipboard IT aboard USS Bataan and led UNIX, database, and help-desk operations.',
  },
] as const;

export const ABOUT_AVAILABILITY_HEADING = 'Let’s work together';
export const ABOUT_PORTFOLIO =
  'This site doubles as my portfolio. Everything here, the passing runs and the broken ones, is open to inspection. If you’re working on the same problem, I’d like to hear from you.';
export const ABOUT_AVAILABILITY =
  'Reach out about ztd licensing, consulting, contract engagements, or full-time W-2 roles.';
export const ABOUT_AVAILABILITY_DETAIL =
  'I can help with AI security and agentic systems, platform engineering and SRE, or distributed data infrastructure — from an ambiguous problem through implementation and production ownership.';

export const ZTD_CORE_DOCS = {
  about: `${ZTD_REPO_URL}/blob/main/docs/core/about.md`,
  position: `${ZTD_REPO_URL}/blob/main/docs/core/position_paper.md`,
} as const;

export const WORKSTATION_SPECS = [
  { label: 'CPU', value: 'Intel Core i9-13900K' },
  { label: 'Memory', value: '64 GB RAM' },
  { label: 'GPU', value: 'NVIDIA GeForce RTX 4070 Ti SUPER · 16 GB VRAM' },
  { label: 'Runtime', value: 'Linux host binary · ZTD Engine, llama.cpp, Ollama, and governed hosted inference' },
] as const;

export const ZTD_ARCHITECTURE_DOCS = {
  overview: 'https://github.com/zerotrustdata/ztd/blob/main/docs/architecture/overview.md',
  governance: 'https://github.com/zerotrustdata/ztd/blob/main/docs/architecture/governance.md',
  operator: 'https://github.com/zerotrustdata/ztd/blob/main/docs/architecture/operator.md',
  evals: 'https://github.com/zerotrustdata/ztd/blob/main/docs/architecture/evals.md',
  glossary: 'https://github.com/zerotrustdata/ztd/blob/main/docs/reference/glossary.md#governed-scaling-index-gsi',
} as const;

export const ZTD_DIFFERENTIATORS_LEDE =
  'Most benchmarks score a model API in isolation. The Governed Scaling Index (GSI) scores the full governed execution path — cryptographic proofs, host-bound operators, and the same governed inference path a production workload would traverse.';

export const ZTD_DIFFERENTIATORS = [
  {
    headline: 'Proof, not promises',
    detail:
      'Every governed mutation is a typed, signed, state-bound GovernanceEnvelope. The Gateway admits it; the Operator independently re-verifies hash, nonce, expiry, and posture proofs before any side effect. Signed receipts and content-addressed evidence land in report.json and verification.json — reproducible offline with ztd eval runs verify, not trust in this browser.',
  },
  {
    headline: 'Five-layer fail-closed governance',
    detail:
      'L1 Doctrine through L5 Actuator form one pipeline: policy admission, consensus and notary gates when required, local Warden verification, and a single Actuator execution boundary. Required proofs fail closed; optional layers remain auditable evidence.',
  },
  {
    headline: 'Outbound-only, no-install operators',
    detail:
      'Remote Operators and Observers are the same static ztd binary — no package install, no inbound management port, no root required. Each session dials out over mTLS, pulls work from the Gateway, and records authoritative evidence in the directory where it was started.',
  },
  {
    headline: 'Independent witnesses, not self-report',
    detail:
      'Scored campaigns enroll separate remote sessions for data execution, governed inference, and provider-boundary observation. The Observer samples GPU and host telemetry at the inference boundary without prompt access or mutation authority — the executor cannot attest its own hardware usage.',
  },
] as const;

/** The complete package every model candidate is measured against. */
export const ZTD_MEASURED_TOGETHER = [
  'A frozen scenario catalog of case inputs, each scored against one registry model in its designated Lite, Assistant, or Primary role',
  'A bounded tool-calling agent loop: every turn is a governed Inference Operator dispatch and every tool call a governed Data Operator action',
  'Governed inference dispatch through the Inference Operator (ZTD Engine, llama.cpp, Ollama, or enrolled hosted providers) — never a direct provider API shortcut',
  'Provenance attestation of model weights and provider-boundary hardware observation around each inference',
  'Deterministic pass/fail, a sealed agent trace with signed receipts, and timing when observed',
  'Signed campaign evidence with explicit verified, incomplete, legacy, live, and failed quality states',
] as const;

export const ZTD_CAMPAIGN_OPERATORS = [
  {
    role: 'Gateway (ztdg)',
    wire: 'PDP',
    detail: 'Admits envelopes, enforces L1–L3, routes inference work to bound Operator sessions, coordinates provider-boundary observation and model provenance attestation.',
  },
  {
    role: 'Inference Operator',
    wire: 'ztdo',
    detail: 'Sole scored path to approved local (ZTD Engine, llama.cpp, Ollama) or enrolled hosted inference providers — L4/L5 inference PEP.',
  },
  {
    role: 'Provenance Operator',
    wire: 'ztdo',
    detail: 'Independent storage-side model weight attestor — hashes manifests and blobs at the model storage site and binds digest evidence to inference attempts.',
  },
  {
    role: 'Observer Operator',
    wire: 'ztdo',
    detail: 'Read-only provider-boundary witness on the GPU host — binds hardware samples to inference attempts without mutation authority.',
  },
  {
    role: 'Data Operator',
    wire: 'ztdo',
    detail: 'Governed host boundary bound to each campaign run for filesystem and process actions.',
  },
] as const;
