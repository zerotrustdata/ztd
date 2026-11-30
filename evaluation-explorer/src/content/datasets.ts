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
  priceDisplay: string;
  /** Null lists the bundle without offering it for sale. */
  checkout: DatasetCheckout | null;
}

export const DATASET_BUNDLES: readonly DatasetBundle[] = [
  {
    id: 'ztd-eval-evidence-2026-11-29',
    title: 'ztd evaluation evidence · November 2026',
    summary:
      'Every evaluation this site has run through ztd up to November 29, 2026, exported from the evaluation backups: campaigns, runs, sealed agent traces, grades, and witness evidence, active and archived.',
    exportedAt: '2026-11-29T22:44:28Z',
    bundleId: '9bf8cc5bf43066d29e7c5da9c785f8ee',
    keyFingerprint: '4dc5075241372d65',
    fileName: 'eval-export-20261129T224428Z.zip',
    bundleBytes: 1_976_018_469,
    sha256: '6573460732290c7f332dd31d9031ad77079769c0ed5cc60d4e587e4006856868',
    evidenceFiles: 790_073,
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

export const DATASETS_HERO_TITLE = 'The evidence behind every eval.';

export const DATASETS_LEDE =
  'The public feed shows what each evaluation measured. The bundles here hold everything it recorded: each model turn, tool call, grade, and witness record, sealed by ztd. Import a bundle into your own ztd runtime, query it, and export the conversations you want as training data.';

export const DATASET_CONTENTS = [
  'Campaigns and runs, active and archived, with the suites, scenarios, and model inventory they froze',
  'Sealed agent traces: every turn, tool call, tool result, and the reasoning a model recorded',
  'Deterministic grades and judge verdicts for each assignment',
  'Witness evidence: model provenance attestations and provider-boundary hardware observations',
  'The rollout queue the runs came from',
] as const;

export const DATASET_DELIVERY_STEPS = [
  'Pay on Stripe’s checkout page.',
  'Stripe returns you to a claim page here. It confirms the payment with Stripe, then shows the bundle’s transfer key and download link. Bookmark it: the same link works again.',
  'Download the bundle and check its SHA-256 against the one listed above.',
  'Import it with ztd eval import, then query it with ztd eval query.',
] as const;
