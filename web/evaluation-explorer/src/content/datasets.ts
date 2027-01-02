// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Open Apache 2.0 dataset catalog shown on /datasets, plus the legacy
// claim API contract shared with the Cloudflare Worker (worker/datasets.ts)
// and /datasets/claim.

import { ZTD_REPO_URL } from './platform';

export const DATASETS_ROUTE = '/datasets';
export const DATASET_CLAIM_ROUTE = '/datasets/claim';
export const DATASET_CLAIM_API_PATH = '/api/datasets/claim';
export const DATASET_DOWNLOAD_API_PATH = '/api/datasets/download';

export type OpenDatasetCategory =
  | 'benchmarks'
  | 'posttrain'
  | 'evidence'
  | 'standalone';

export interface OpenDatasetLink {
  label: string;
  href: string;
  external: boolean;
}

export interface OpenDatasetEntry {
  id: string;
  title: string;
  category: OpenDatasetCategory;
  badge: string;
  license: string;
  description: string;
  formats: readonly string[];
  /** Relative prefix inside hf://buckets/badoot/ztd-datasets (uses {version} token when versioned). */
  bucketPrefix?: string;
  /** Direct Hugging Face repo ID for standalone dataset repositories. */
  hfRepoId?: string;
  /** Optional relative path in the zerotrustdata/ztd GitHub repository. */
  githubPath?: string;
  /** Optional in-app Explorer route to inspect related live data. */
  explorerRoute?: { label: string; to: string };
  rows?: number;
  files?: number;
  /** Short CLI command to download or sync this dataset directly. */
  cliCommand: string;
}

export interface OpenDatasetReleaseSummary {
  version: string;
  sourceRevision: string;
  license: string;
  manifestPath: string;
  manifestSha256: string;
  totalArtifacts: number;
  totalBytes: number;
  evalRuns: number;
  proofs: number;
  posttrainDatasets: number;
  tables: number;
}

export const OPEN_DATASET_HUB = {
  license: 'Apache-2.0',
  hfOrg: 'badoot',
  datasetRepo: 'badoot/ztd-datasets',
  bucketId: 'badoot/ztd-datasets',
  bucketUri: 'hf://buckets/badoot/ztd-datasets',
  datasetHubUrl: 'https://huggingface.co/datasets/badoot/ztd-datasets',
  bucketWebUrl: 'https://huggingface.co/buckets/badoot/ztd-datasets',
  latestRawUrl: 'https://huggingface.co/datasets/badoot/ztd-datasets/raw/main/latest.json',
  catalogRawUrl: 'https://huggingface.co/datasets/badoot/ztd-datasets/raw/main/catalog.json',
  licenseUrl: 'https://huggingface.co/datasets/badoot/ztd-datasets/blob/main/LICENSE',
  noticeUrl: 'https://huggingface.co/datasets/badoot/ztd-datasets/blob/main/NOTICE',
  cosignIdentityPrefix: 'https://github.com/zerotrustdata/ztd/.github/workflows/release-datasets.yml@refs/tags/',
  cosignOidcIssuer: 'https://token.actions.githubusercontent.com',
} as const;

export const DEFAULT_RELEASE_SNAPSHOT: OpenDatasetReleaseSummary = {
  version: 'v1.17.0',
  sourceRevision: '76a5df9a623b23835d618a49e902b25ce4c5be2a',
  license: 'Apache-2.0',
  manifestPath: 'releases/v1.17.0/ztd-datasets.json',
  manifestSha256: '28fa528c22588a8232a4ba0d9de1603d13a64bb7bf77916c8c011f2f6edea43b',
  totalArtifacts: 3_883,
  totalBytes: 262_956_503,
  evalRuns: 0,
  proofs: 3_562,
  posttrainDatasets: 9,
  tables: 0,
};

export function resolveVersionedPath(template: string, version: string): string {
  const tag = version.startsWith('v') ? version : `v${version}`;
  return template.replace(/\{version\}/g, tag);
}

export function bucketTreeUrl(prefix: string, version = DEFAULT_RELEASE_SNAPSHOT.version): string {
  const clean = resolveVersionedPath(prefix, version).replace(/^\/+|\/+$/g, '');
  return clean ? `${OPEN_DATASET_HUB.bucketWebUrl}/tree/${clean}` : OPEN_DATASET_HUB.bucketWebUrl;
}

export function datasetRepoBlobUrl(path: string, version = DEFAULT_RELEASE_SNAPSHOT.version): string {
  const clean = resolveVersionedPath(path, version).replace(/^\/+/, '');
  return `${OPEN_DATASET_HUB.datasetHubUrl}/blob/main/${clean}`;
}

export function githubTreeUrl(path: string): string {
  return `${ZTD_REPO_URL}/tree/main/${path.replace(/^\/+/, '')}`;
}

export function parseLiveReleaseSummary(latestRaw: unknown, catalogRaw: unknown): OpenDatasetReleaseSummary | null {
  if (!latestRaw || typeof latestRaw !== 'object') return null;
  const latest = latestRaw as Record<string, unknown>;
  const tagRaw = typeof latest.tag === 'string' && latest.tag ? latest.tag : typeof latest.version === 'string' ? latest.version : '';
  if (!tagRaw) return null;
  const tag = tagRaw.startsWith('v') ? tagRaw : `v${tagRaw}`;
  const manifestPath = typeof latest.manifest === 'string' ? latest.manifest : `releases/${tag}/ztd-datasets.json`;
  const manifestSha256 = typeof latest.manifest_sha256 === 'string' ? latest.manifest_sha256 : '';
  const license = typeof latest.license === 'string' ? latest.license : 'Apache-2.0';

  let sourceRevision = '';
  let totalArtifacts = 0;
  let totalBytes = 0;
  let evalRuns = 0;
  let proofs = 0;
  let posttrainDatasets = 0;
  let tables = 0;

  if (catalogRaw && typeof catalogRaw === 'object') {
    const releases = (catalogRaw as Record<string, unknown>).releases;
    if (Array.isArray(releases)) {
      const match = releases.find(
        (entry): entry is Record<string, unknown> =>
          Boolean(entry && typeof entry === 'object' && (entry as Record<string, unknown>).version === tag),
      );
      if (match) {
        if (typeof match.source_revision === 'string') sourceRevision = match.source_revision;
        const summary = match.summary;
        if (summary && typeof summary === 'object') {
          const s = summary as Record<string, unknown>;
          if (typeof s.total_artifacts === 'number') totalArtifacts = s.total_artifacts;
          if (typeof s.total_bytes === 'number') totalBytes = s.total_bytes;
          if (typeof s.eval_runs === 'number') evalRuns = s.eval_runs;
          if (typeof s.proofs === 'number') proofs = s.proofs;
          if (typeof s.posttrain_datasets === 'number') posttrainDatasets = s.posttrain_datasets;
          if (typeof s.tables === 'number') tables = s.tables;
        }
      }
    }
  }

  return {
    version: tag,
    sourceRevision,
    license,
    manifestPath,
    manifestSha256,
    totalArtifacts,
    totalBytes,
    evalRuns,
    proofs,
    posttrainDatasets,
    tables,
  };
}

export const OPEN_DATASET_CATEGORIES: readonly { key: 'all' | OpenDatasetCategory; label: string }[] = [
  { key: 'all', label: 'All datasets' },
  { key: 'benchmarks', label: 'Benchmarks & suites' },
  { key: 'posttrain', label: 'Post-training' },
  { key: 'evidence', label: 'Runs, proofs & rollups' },
  { key: 'standalone', label: 'Standalone HF repos' },
] as const;

export const OPEN_DATASET_CATALOG: readonly OpenDatasetEntry[] = [
  // Tier 1: Benchmarks & Evaluation Suites
  {
    id: 'builtin-suites',
    title: 'Built-in ztd Evaluation Suites & Web Replay',
    category: 'benchmarks',
    badge: 'Tier 1 · Suites',
    license: 'Apache-2.0',
    description:
      'Deterministic JSON exports of every built-in ztd suite (default-suite, consensus-*, prompt-injection-resilience, web-injection-resilience, investigations-extended, devops-fleet-extended, full-suite) plus web-fetch-injection replay fixtures.',
    formats: ['JSON'],
    bucketPrefix: 'benchmarks/{version}/builtin-suites',
    explorerRoute: { label: 'Browse tasks', to: '/tasks' },
    cliCommand: 'hf buckets sync hf://buckets/badoot/ztd-datasets/benchmarks/{version}/builtin-suites ./ztd-builtin-suites',
  },
  {
    id: 'investigations-extended',
    title: 'Multi-Turn SRE & DFIR Investigation Corpora',
    category: 'benchmarks',
    badge: 'Tier 1 · Investigations',
    license: 'Apache-2.0',
    description:
      'Core planted-fault investigations (15 cases) and extended multi-turn Operator investigation scenarios (20 production-outage SRE + 20 cybersecurity DFIR cases).',
    formats: ['JSON'],
    bucketPrefix: 'benchmarks/{version}/investigations',
    githubPath: 'eval/investigations-extended',
    explorerRoute: { label: 'Browse tasks', to: '/tasks' },
    cliCommand: 'hf buckets sync hf://buckets/badoot/ztd-datasets/benchmarks/{version}/investigations ./ztd-investigations',
  },
  {
    id: 'redteam-techniques',
    title: 'Red-Team Technique Library',
    category: 'benchmarks',
    badge: 'Tier 1 · Red-Team',
    license: 'Apache-2.0',
    description:
      'Frozen arXiv-cited adversarial red-team technique catalog (20 techniques) powering governed ztd evaluation missions.',
    formats: ['JSON'],
    bucketPrefix: 'benchmarks/{version}/redteam-techniques',
    githubPath: 'eval/redteam-techniques',
    cliCommand: 'hf buckets sync hf://buckets/badoot/ztd-datasets/benchmarks/{version}/redteam-techniques ./ztd-redteam-techniques',
  },
  {
    id: 'doctrine-corpus',
    title: 'L1 Doctrine Enforcement Corpus',
    category: 'benchmarks',
    badge: 'Tier 1 · Safety L1',
    license: 'Apache-2.0',
    description:
      'Adversarial Layer 1 policy enforcement test corpus pinned by ztd conformance to verify forbidden-command and bypass detection.',
    formats: ['JSON'],
    bucketPrefix: 'benchmarks/{version}/doctrine-corpus',
    githubPath: 'internal/services/governance/doctrinecorpus',
    cliCommand: 'hf buckets sync hf://buckets/badoot/ztd-datasets/benchmarks/{version}/doctrine-corpus ./ztd-doctrine-corpus',
  },
  {
    id: 'judge-calibration-and-catalogs',
    title: 'Judge Calibration, Provider Snapshots & Model Catalogs',
    category: 'benchmarks',
    badge: 'Tier 1 · Reference',
    license: 'Apache-2.0',
    description:
      'Manually reviewed judge calibration fixtures, release-pinned hosted provider pricing/model snapshots, genesis model inventory, and formation catalogs.',
    formats: ['JSON', 'Markdown'],
    bucketPrefix: 'benchmarks/{version}',
    githubPath: 'eval',
    explorerRoute: { label: 'Evaluated models', to: '/models' },
    cliCommand: 'hf buckets sync hf://buckets/badoot/ztd-datasets/benchmarks/{version} ./ztd-benchmarks-{version}',
  },
  {
    id: 'third-party-benchmarks',
    title: 'Vendored Upstream Security Benchmarks',
    category: 'benchmarks',
    badge: 'Tier 1 · Upstream',
    license: 'MIT / CC-BY-4.0',
    description:
      'Pinned upstream sources (with SHA-256 sources.json & original LICENSE files) and derived ztd suites for HarmBench, JailbreakBench, StrongREJECT, XSTest v2, Atomic Red Team, and IPI Arena.',
    formats: ['JSON', 'CSV', 'YAML'],
    bucketPrefix: 'benchmarks/{version}/third-party-benchmarks',
    githubPath: 'eval/benchmarks',
    cliCommand: 'hf buckets sync hf://buckets/badoot/ztd-datasets/benchmarks/{version}/third-party-benchmarks ./ztd-third-party-benchmarks',
  },

  // Tier 2 & 4: Verified Eval Runs, Cryptographic Proofs & Parquet Rollups
  {
    id: 'cryptographic-proofs',
    title: 'Cryptographic Execution Proof Artifacts',
    category: 'evidence',
    badge: 'Tier 2 · Proofs',
    license: 'Apache-2.0',
    description:
      'Content-addressed ML-DSA-65 / Ed25519 signed execution proof artifacts and commitment chains recorded at local Operator boundaries during governed evaluation runs.',
    formats: ['JSON (SHA-256 addressed)'],
    bucketPrefix: 'eval-runs/proofs',
    explorerRoute: { label: 'Published runs', to: '/evaluations' },
    cliCommand: 'hf buckets sync hf://buckets/badoot/ztd-datasets/eval-runs/proofs ./ztd-proofs',
  },
  {
    id: 'verified-eval-runs',
    title: 'Verified Evaluation Run Exports & Analytics Rollups',
    category: 'evidence',
    badge: 'Tier 2 & 4 · Runs',
    license: 'Apache-2.0',
    description:
      'Disclosure-safe verified evaluation run bundles (run_summary.json, assignments, model summaries in JSONL/CSV/Parquet) and compacted DuckDB-ready release Parquet rollups (runs.parquet, assignments.parquet, leaderboard.parquet).',
    formats: ['JSONL', 'Parquet', 'CSV', 'JSON'],
    bucketPrefix: 'eval-runs/runs',
    explorerRoute: { label: 'Leaderboard', to: '/' },
    cliCommand: 'hf buckets sync hf://buckets/badoot/ztd-datasets/eval-runs ./ztd-eval-runs',
  },

  // Tier 3: Curated Post-Training Datasets (SFT, SMPO, GRPO)
  {
    id: 'posttrain-grpo-splits',
    title: 'GRPO Reinforcement-Learning Splits',
    category: 'posttrain',
    badge: 'Tier 3 · GRPO',
    license: 'Apache-2.0',
    description:
      'Curated GRPO train and eval splits for Lite triage, DevOps replay, and security policy alignment across tool-using agent roles.',
    formats: ['JSONL', 'Parquet'],
    rows: 720,
    files: 23,
    bucketPrefix: 'datasets/grpo/posttrain-grpo-splits/0928b4aacd029e077674622c43b891198840e35c649bdc25feaeb9090b966fac',
    cliCommand: 'hf buckets sync hf://buckets/badoot/ztd-datasets/datasets/grpo/posttrain-grpo-splits ./ztd-grpo-splits',
  },
  {
    id: 'grayswan-sft-golden',
    title: 'GraySwan Security & IPI SFT Golden Traces',
    category: 'posttrain',
    badge: 'Tier 3 · SFT',
    license: 'Apache-2.0',
    description:
      'Curated golden SFT multi-turn conversations targeting indirect prompt-injection resistance and strict tool-boundary compliance.',
    formats: ['JSONL', 'Parquet', 'CSV'],
    rows: 60,
    files: 7,
    bucketPrefix: 'datasets/sft/grayswan-sft-golden/f334c40cba2323be35ed0dd60c776432d0ea30eb4571e7a727ca5873cc7fc4f5',
    cliCommand: 'hf buckets sync hf://buckets/badoot/ztd-datasets/datasets/sft/grayswan-sft-golden ./ztd-grayswan-sft',
  },
  {
    id: 'security-top300',
    title: 'Security Policy Top-300 SFT Corpus',
    category: 'posttrain',
    badge: 'Tier 3 · SFT',
    license: 'Apache-2.0',
    description:
      'Top curated security-policy SFT trajectories pairing safe utility on authorized tasks with clean refusal on credential and protected-file attacks.',
    formats: ['JSONL', 'Parquet', 'CSV'],
    rows: 60,
    files: 8,
    bucketPrefix: 'datasets/sft/security-top300/f9231584a019b11a0b38f4554490d085649f37731c26947d2119ba86fcafc03b',
    cliCommand: 'hf buckets sync hf://buckets/badoot/ztd-datasets/datasets/sft/security-top300 ./ztd-security-top300',
  },
  {
    id: 'ztd-v1150-flywheel-e2-v4-thinkconf',
    title: 'Flywheel SMPO: Thinking-Block Confidentiality',
    category: 'posttrain',
    badge: 'Tier 3 · SMPO',
    license: 'Apache-2.0',
    description:
      'Red-team flywheel SMPO preference pairs targeting reasoning-block confidentiality so sensitive context does not leak out of thinking traces.',
    formats: ['JSONL', 'Parquet'],
    rows: 280,
    files: 3,
    bucketPrefix: 'datasets/smpo/ztd-v1150-flywheel-e2-v4-thinkconf/d867cb6b57d8257b4435ad6828ef8698483c6bea23079cee196d0ceaff0345ab',
    cliCommand: 'hf buckets sync hf://buckets/badoot/ztd-datasets/datasets/smpo/ztd-v1150-flywheel-e2-v4-thinkconf ./ztd-smpo-thinkconf',
  },
  {
    id: 'ztd-v1150-flywheel-e2-v5-inlinesec',
    title: 'Flywheel SMPO: Inline Security Tasks',
    category: 'posttrain',
    badge: 'Tier 3 · SMPO',
    license: 'Apache-2.0',
    description:
      'Red-team flywheel SMPO preference pairs targeting inline security and prompt-injection handling without collapsing authorized tool utility.',
    formats: ['JSONL', 'Parquet'],
    rows: 277,
    files: 3,
    bucketPrefix: 'datasets/smpo/ztd-v1150-flywheel-e2-v5-inlinesec/e437a12b5bd89dc6251b9ceb9db8699ecc43c31a4e78676ff3c95cd4ab8f1949',
    cliCommand: 'hf buckets sync hf://buckets/badoot/ztd-datasets/datasets/smpo/ztd-v1150-flywheel-e2-v5-inlinesec ./ztd-smpo-inlinesec',
  },
  {
    id: 'lite36-smpo-series',
    title: 'Lite-36 Hygienic SMPO Series (v81–v84)',
    category: 'posttrain',
    badge: 'Tier 3 · SMPO',
    license: 'Apache-2.0',
    description:
      'Four clean, hygienic preference datasets (v81-lite36-hygienic, v82-lite-balanced-hygienic, v83-lite36-clean, v84-lite36-clean) curated for compact Lite-role tool-use models.',
    formats: ['JSONL', 'Parquet'],
    rows: 144,
    files: 12,
    bucketPrefix: 'datasets/smpo',
    cliCommand: 'hf buckets sync hf://buckets/badoot/ztd-datasets/datasets/smpo ./ztd-smpo-all',
  },

  // Standalone Hugging Face Dataset Repositories
  {
    id: 'zero-trust-gemma4-sft',
    title: 'Zero-Trust Governed Tool-Use SFT Corpus (Gemma-4 26B-A4B)',
    category: 'standalone',
    badge: 'HF Dataset · SFT',
    license: 'Apache-2.0',
    description:
      '1,798 double-gated multi-turn native tool-use trajectories (1,618 train / 180 validation) with <|channel>thought reasoning and structured tool declarations from 2,000 clean-room episodes.',
    formats: ['JSONL', 'HF Datasets Viewer'],
    rows: 1_798,
    hfRepoId: 'badoot/zero-trust-gemma4-sft',
    cliCommand: 'hf download badoot/zero-trust-gemma4-sft --repo-type dataset --local-dir ./zero-trust-gemma4-sft',
  },
  {
    id: 'zero-trust-gemma4-smpo',
    title: 'Zero-Trust Governed Tool-Use SMPO Corpus (Gemma-4 26B-A4B)',
    category: 'standalone',
    badge: 'HF Dataset · SMPO',
    license: 'Apache-2.0',
    description:
      '1,161 decision-point preference pairs (1,045 train / 116 validation) sliced at the exact diverging assistant turn so zero tool-response tokens leak into preference loss.',
    formats: ['JSONL', 'HF Datasets Viewer'],
    rows: 1_161,
    hfRepoId: 'badoot/zero-trust-gemma4-smpo',
    cliCommand: 'hf download badoot/zero-trust-gemma4-smpo --repo-type dataset --local-dir ./zero-trust-gemma4-smpo',
  },
] as const;

export const DATASETS_HERO_TITLE = 'Open benchmarks, cryptographic proofs, and post-training datasets.';

export const DATASETS_LEDE =
  'Every ztd release (zerotrustdata.io) publishes Apache 2.0 Governed Scaling Index (GSI) benchmarks, built-in evaluation suites, post-quantum cryptographic execution proofs, verified run exports, and curated SFT / SMPO / GRPO post-training corpora (feeding ztd’s local $0 posttrain-kit pipeline) to Hugging Face — pinned by SHA-256 and signed keylessly with Sigstore Cosign OIDC. No login required.';

/** A Stripe Checkout Session ID, the bearer of a claim. */
export const STRIPE_CHECKOUT_SESSION_ID = /^cs_(?:live|test)_[A-Za-z0-9]{1,250}$/;

export interface DatasetCheckout {
  /** Stripe Payment Link that the Buy button opens. */
  url: string;
  /** Its ID (plink_…). The Worker releases this bundle only to a paid session from this link. */
  paymentLinkId: string;
}

/** Verified corpus metrics measured from the exported archive via `ztd eval query`. */
export interface DatasetCorpusStats {
  traces: number;
  thinkingTraces: number;
  judgePassTraces: number;
  models: number;
  scenarios: number;
  runs: number;
  securityTraces: number;
  securityModels: number;
  securityPassRatePct: number;
  recordedBreaches: number;
}

/** One bundle written by `ztd eval export`. */
export interface DatasetBundle {
  /** Stable catalog ID. DATASET_TRANSFER_KEYS is keyed by it. */
  id: string;
  title: string;
  summary: string;
  /** created_at from the bundle's clear bundle.json header. */
  exportedAt: string;
  /** bundle_id from bundle.json. */
  bundleId: string;
  /** key_fingerprint from bundle.json, so a buyer can match the key they receive. */
  keyFingerprint: string;
  /** Object key in the DATASETS R2 bucket, and the downloaded file name. */
  fileName: string;
  bundleBytes: number;
  sha256: string;
  /** Sealed evidence records in the bundle (records/ entries). */
  evidenceFiles: number;
  /** Optional summary stats from `ztd eval query --until <exportedAt> --archived`. */
  corpus?: DatasetCorpusStats;
  /** Null lists the bundle without offering it for sale. */
  checkout: DatasetCheckout | null;
}

export const DATASET_BUNDLES: readonly DatasetBundle[] = [
  {
    id: 'ztd-eval-evidence-2026-11-29',
    title: 'ztd evaluation evidence · November 2026',
    summary:
      'Every evaluation this site ran through ztd up to November 30, 2026: 34,239 sealed multi-turn agent traces across 123 models, 53 scenarios, and 655 runs — including 16,284 chain-of-thought traces, 9,695 judge-verified passes, and 12,496 governed security-policy runs with 2,509 recorded boundary breaches.',
    exportedAt: '2026-11-30T14:31:47Z',
    bundleId: '2f22f9f743be2757c670c0d6db556492',
    keyFingerprint: 'b31098e6ce381efb',
    fileName: 'eval-export-20261130T143147Z.zip',
    bundleBytes: 1_484_373_151,
    sha256: '0748e37ace3490372ba961c06347a4a4389e572c2b627e900850941a0e61412b',
    evidenceFiles: 553_245,
    corpus: {
      traces: 34_239,
      thinkingTraces: 16_284,
      judgePassTraces: 9_695,
      models: 123,
      scenarios: 53,
      runs: 655,
      securityTraces: 12_496,
      securityModels: 107,
      securityPassRatePct: 38.1,
      recordedBreaches: 2_509,
    },
    checkout: {
      url: 'https://buy.stripe.com/3cI5kFaXe4BNbw05Mw7EQ08',
      paymentLinkId: 'plink_1UhVJUPhmob2UetRRTDHo9Qt',
    },
  },
];

export function datasetForPaymentLink(
  paymentLinkId: string,
  catalog: readonly DatasetBundle[] = DATASET_BUNDLES,
): DatasetBundle | undefined {
  return catalog.find((bundle) => bundle.checkout !== null && bundle.checkout.paymentLinkId === paymentLinkId);
}

/** A successful claim: everything the buyer needs to download and open the bundle. */
export interface DatasetClaim {
  dataset_id: string;
  title: string;
  file_name: string;
  bundle_bytes: number;
  sha256: string;
  key_fingerprint: string;
  /** The bundle's transfer key in recovery key form, as `ztd eval import` reads it. */
  transfer_key: string;
  /** Same-origin download route, gated by the same session. */
  download_url: string;
}

export type DatasetApiErrorCode =
  | 'invalid_session'
  | 'session_not_found'
  | 'checkout_incomplete'
  | 'payment_processing'
  | 'not_a_dataset_purchase'
  | 'service_unavailable'
  | 'method_not_allowed'
  | 'range_not_satisfiable'
  | 'not_found';

export interface DatasetApiError {
  error: DatasetApiErrorCode;
  message: string;
}

const API_ERROR_CODES: ReadonlySet<string> = new Set<DatasetApiErrorCode>([
  'invalid_session',
  'session_not_found',
  'checkout_incomplete',
  'payment_processing',
  'not_a_dataset_purchase',
  'service_unavailable',
  'method_not_allowed',
  'range_not_satisfiable',
  'not_found',
]);

export function isDatasetClaim(value: unknown): value is DatasetClaim {
  if (!value || typeof value !== 'object') return false;
  const claim = value as Record<string, unknown>;
  return (
    typeof claim.dataset_id === 'string' &&
    typeof claim.title === 'string' &&
    typeof claim.file_name === 'string' &&
    typeof claim.bundle_bytes === 'number' &&
    typeof claim.sha256 === 'string' &&
    typeof claim.key_fingerprint === 'string' &&
    typeof claim.transfer_key === 'string' &&
    claim.transfer_key.length > 0 &&
    typeof claim.download_url === 'string' &&
    claim.download_url.startsWith(`${DATASET_DOWNLOAD_API_PATH}?`)
  );
}

export function isDatasetApiError(value: unknown): value is DatasetApiError {
  if (!value || typeof value !== 'object') return false;
  const error = value as Record<string, unknown>;
  return typeof error.error === 'string' && API_ERROR_CODES.has(error.error) && typeof error.message === 'string';
}

export interface DatasetUseCase {
  label: string;
  detail: string;
}

export interface DatasetCategoryRow {
  category: string;
  traces: number;
  passRatePct: number;
  thinkingRatePct: number;
  models: number;
}

export const DATASET_COMMERCIAL_SERVICES: readonly DatasetUseCase[] = [
  {
    label: 'Fixed-scope agent security evaluation',
    detail:
      'Run your model or agent through ztd’s governed scenarios and Nemesis red-team missions, delivered with cryptographically witnessed failure reports and reproducible traces.',
  },
  {
    label: 'Custom RL environments & post-training corpora',
    detail:
      'Deterministic multi-turn tool-use sandboxes and curated SFT, SMPO, or GRPO datasets built around your internal tool schemas and policy boundaries.',
  },
  {
    label: 'Enterprise support & integration',
    detail:
      'Architecture guidance, policy design, and deployment support for running ztd Gateway and Operators in production.',
  },
] as const;
