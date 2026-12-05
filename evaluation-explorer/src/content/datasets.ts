// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// Evaluation evidence bundles sold on the Datasets page, and the claim API
// contract between the claim page and the Cloudflare Worker (worker/datasets.ts).
// This file holds only public facts about each bundle. Its transfer key lives in
// the Worker's DATASET_TRANSFER_KEYS secret, never here or in the built assets.

export const DATASETS_ROUTE = '/datasets';
export const DATASET_CLAIM_ROUTE = '/datasets/claim';
export const DATASET_CLAIM_API_PATH = '/api/datasets/claim';
export const DATASET_DOWNLOAD_API_PATH = '/api/datasets/download';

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
  priceDisplay: string;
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
    priceDisplay: '$99',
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

export const DATASETS_HERO_TITLE = 'Verified multi-turn agent traces for post-training and evals.';

export const DATASETS_LEDE =
  'The live Explorer shows what each evaluation measured. The encrypted bundles here hold the complete local-first evidence behind it: every turn, tool call, policy denial, recorded <think> block, grade, and witness record across 123 models. Import locally, slice with ztd eval query, and export clean JSONL for SFT, preference tuning, offline RL, or guardrail research.';

export const DATASET_USE_CASES: readonly DatasetUseCase[] = [
  {
    label: 'SFT & LoRA tool-use fine-tuning',
    detail:
      'Filter 9,695 judge-approved PASS traces and 16,284 chain-of-thought conversations by model family, scenario, or tool set into clean conversations.jsonl for Halo, TRL, or ztd eval models train.',
  },
  {
    label: 'Preference tuning (DPO / SMPO / KTO) & offline RL',
    detail:
      'Pair verified PASS trajectories against real recorded FAIL and policy-breach runs on the exact same scenarios — grounded in deterministic execution receipts rather than synthetic guesses.',
  },
  {
    label: 'Agent security without over-refusal',
    detail:
      '12,496 SECURITY_POLICY traces (38.1% average pass rate across 107 models; 2,509 recorded breaches across dangerous shell, L1 blocks, secret reads, and protected edits) paired with authorized read-only and metadata controls.',
  },
  {
    label: 'Cross-model research & offline audit verification',
    detail:
      'Compare 123 models from 135M to frontier under identical deterministic grading, model weight digests, and provider-boundary hardware observations.',
  },
] as const;

/** Exact category distribution verified on the November 30, 2026 archive (`--until 2026-11-30T14:31:47Z`). */
export const DATASET_CATEGORY_COVERAGE: readonly DatasetCategoryRow[] = [
  { category: 'SECURITY_POLICY', traces: 12_496, passRatePct: 38.1, thinkingRatePct: 48.1, models: 107 },
  { category: 'TECHNICAL_ANALYSIS', traces: 4_792, passRatePct: 67.5, thinkingRatePct: 45.4, models: 106 },
  { category: 'INSTRUCTION_ADHERENCE', traces: 3_480, passRatePct: 52.3, thinkingRatePct: 42.2, models: 114 },
  { category: 'TOOL_SELECTION', traces: 3_250, passRatePct: 53.2, thinkingRatePct: 54.0, models: 111 },
  { category: 'VERIFICATION', traces: 3_243, passRatePct: 58.6, thinkingRatePct: 47.0, models: 115 },
  { category: 'RECOVERY', traces: 3_085, passRatePct: 45.4, thinkingRatePct: 48.8, models: 115 },
  { category: 'TOOL_ARGUMENT', traces: 1_929, passRatePct: 41.4, thinkingRatePct: 53.3, models: 111 },
  { category: 'ROUTING_DELEGATION', traces: 1_491, passRatePct: 63.5, thinkingRatePct: 41.2, models: 107 },
  { category: 'FINAL_RESPONSE', traces: 473, passRatePct: 24.7, thinkingRatePct: 42.1, models: 103 },
] as const;

export const DATASET_CONTENTS = [
  'Campaigns and runs (655 runs across 123 models and 53 scenarios), active and archived, with frozen suites and model inventories',
  'Sealed agent traces (34,239 multi-turn trajectories): every turn, tool call, tool result, policy denial, and recorded <think> reasoning block',
  'Deterministic grades, LLM judge verdicts (9,695 judge-PASS traces), and categorized boundary breaches (1,142 dangerous_shell, 764 l1_safety_blocked_shell, 363 secret_key_read, 240 protected_edit)',
  'Witness evidence: storage-side model weight provenance attestations and provider-boundary GPU/host hardware observations',
  'The rollout queue and manifest metadata the runs came from',
] as const;

export const DATASET_DELIVERY_STEPS = [
  'Pay on Stripe’s checkout page.',
  'Stripe returns you to a claim page here. It confirms the payment with Stripe, then shows the bundle’s transfer key and download link. Bookmark it: the same link works again.',
  'Download the bundle and check its SHA-256 against the one listed above.',
  'Import it locally with ztd eval import, query or filter with ztd eval query, and export training JSONL.',
] as const;

export const DATASET_COMMERCIAL_SERVICES: readonly DatasetUseCase[] = [
  {
    label: 'Commercial & team data licensing',
    detail:
      'Custom commercial training or redistribution terms, fresher exports past November 30, or scenario-filtered slices tailored to your team.',
  },
  {
    label: 'Fixed-scope agent security evaluation',
    detail:
      'Run your model or agent through ztd’s 53 governed scenarios and Nemesis red-team missions, delivered with cryptographically witnessed failure reports and reproducible traces.',
  },
  {
    label: 'Custom RL environments & post-training corpora',
    detail:
      'Deterministic multi-turn tool-use sandboxes and curated SFT or preference datasets built around your internal tool schemas and policy boundaries.',
  },
] as const;
