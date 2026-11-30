// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import {
  DATASET_CLAIM_API_PATH,
  isDatasetApiError,
  isDatasetClaim,
  type DatasetApiErrorCode,
  type DatasetClaim,
} from '../content/datasets';

export type DatasetClaimResult =
  | { kind: 'claimed'; claim: DatasetClaim }
  | { kind: 'error'; code: DatasetApiErrorCode | 'network'; message: string };

const SERVICE_UNAVAILABLE: DatasetClaimResult = {
  kind: 'error',
  code: 'service_unavailable',
  message:
    'This site did not answer the claim. Your purchase is recorded: reload this page later, or email with this page’s link.',
};

/**
 * Asks the same-origin claim API for the dataset a Stripe Checkout Session
 * paid for. A host without the claim Worker (the Gateway-embedded Explorer)
 * answers with the SPA's HTML, which reads as service_unavailable.
 */
export async function fetchDatasetClaim(sessionId: string, fetchImpl: typeof fetch = fetch): Promise<DatasetClaimResult> {
  let response: Response;
  try {
    response = await fetchImpl(`${DATASET_CLAIM_API_PATH}?session_id=${encodeURIComponent(sessionId)}`, {
      cache: 'no-store',
      credentials: 'omit',
      headers: { Accept: 'application/json' },
    });
  } catch {
    return {
      kind: 'error',
      code: 'network',
      message: 'The claim could not be reached. Check your connection and reload this page.',
    };
  }
  if (!(response.headers.get('Content-Type') ?? '').includes('application/json')) return SERVICE_UNAVAILABLE;
  let body: unknown;
  try {
    body = await response.json();
  } catch {
    return SERVICE_UNAVAILABLE;
  }
  if (response.ok) return isDatasetClaim(body) ? { kind: 'claimed', claim: body } : SERVICE_UNAVAILABLE;
  if (isDatasetApiError(body)) return { kind: 'error', code: body.error, message: body.message };
  return SERVICE_UNAVAILABLE;
}
