// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// Dataset delivery for the Cloudflare deployment of the Explorer. A buyer
// returns from a Stripe Payment Link with its Checkout Session ID; each request
// re-reads that session from Stripe, so only a complete, paid session from a
// catalog Payment Link receives the transfer key or the bundle.

import {
  DATASET_BUNDLES,
  DATASET_CLAIM_API_PATH,
  DATASET_DOWNLOAD_API_PATH,
  STRIPE_CHECKOUT_SESSION_ID,
  datasetForPaymentLink,
  type DatasetApiError,
  type DatasetApiErrorCode,
  type DatasetBundle,
  type DatasetClaim,
} from '../src/content/datasets';

/** The fields of an R2 object the download route reads. */
export interface DatasetObject {
  size: number;
  httpEtag: string;
  body?: ReadableStream<Uint8Array>;
}

/** The part of the R2 bucket binding the Worker uses. */
export interface DatasetBucket {
  head(key: string): Promise<DatasetObject | null>;
  get(key: string, options?: { range?: ByteRange }): Promise<DatasetObject | null>;
}

export interface DatasetsEnv {
  /** Stripe secret key, or a restricted key with read access to Checkout Sessions. */
  STRIPE_SECRET_KEY?: string;
  /** JSON object mapping each catalog dataset ID to its transfer key in recovery key form. */
  DATASET_TRANSFER_KEYS?: string;
  /** R2 bucket holding each bundle under its catalog file name. */
  DATASETS?: DatasetBucket;
}

export type FetchInit = Parameters<typeof fetch>[1];
export type FetchLike = (input: string, init?: FetchInit) => Promise<Response>;

export interface ByteRange {
  offset: number;
  length: number;
}

const STRIPE_CHECKOUT_SESSIONS = 'https://api.stripe.com/v1/checkout/sessions/';

const API_HEADERS: Readonly<Record<string, string>> = {
  'Cache-Control': 'no-store',
  'Referrer-Policy': 'no-referrer',
  'X-Content-Type-Options': 'nosniff',
};

const UNAVAILABLE_MESSAGE =
  'Dataset delivery is unavailable right now. Your purchase is recorded: reload this page later, or email with this page’s link.';

function json(status: number, body: DatasetClaim | DatasetApiError, extra: Record<string, string> = {}): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { ...API_HEADERS, 'Content-Type': 'application/json; charset=utf-8', ...extra },
  });
}

function apiError(status: number, error: DatasetApiErrorCode, message: string, extra?: Record<string, string>): Response {
  return json(status, { error, message }, extra);
}

function unavailable(reason: string, cause?: unknown): Response {
  console.error(`datasets: ${reason}`, ...(cause === undefined ? [] : [cause]));
  return apiError(503, 'service_unavailable', UNAVAILABLE_MESSAGE);
}

interface StripeCheckoutSession {
  status?: unknown;
  payment_status?: unknown;
  payment_link?: unknown;
}

type Verified = { ok: true; dataset: DatasetBundle; sessionId: string } | { ok: false; response: Response };

/** Confirms the URL's session_id names a complete, paid Checkout Session from a catalog Payment Link. */
async function verifyPurchase(
  url: URL,
  env: DatasetsEnv,
  fetchImpl: FetchLike,
  catalog: readonly DatasetBundle[],
): Promise<Verified> {
  const sessionId = url.searchParams.get('session_id') ?? '';
  if (!STRIPE_CHECKOUT_SESSION_ID.test(sessionId)) {
    return {
      ok: false,
      response: apiError(400, 'invalid_session', 'This claim link has no valid Stripe checkout session. Open the link Stripe returned you to after payment.'),
    };
  }
  const secret = env.STRIPE_SECRET_KEY?.trim();
  if (!secret) return { ok: false, response: unavailable('STRIPE_SECRET_KEY is not set') };

  let response: Response;
  try {
    response = await fetchImpl(STRIPE_CHECKOUT_SESSIONS + encodeURIComponent(sessionId), {
      headers: { Authorization: `Bearer ${secret}` },
    });
  } catch (cause) {
    return { ok: false, response: unavailable('Stripe request failed', cause) };
  }
  if (response.status === 404) {
    return { ok: false, response: apiError(404, 'session_not_found', 'Stripe has no checkout with this session ID.') };
  }
  if (!response.ok) return { ok: false, response: unavailable(`Stripe answered HTTP ${response.status}`) };

  let session: StripeCheckoutSession;
  try {
    session = (await response.json()) as StripeCheckoutSession;
  } catch (cause) {
    return { ok: false, response: unavailable('Stripe returned a body that is not JSON', cause) };
  }
  if (session.status !== 'complete') {
    return {
      ok: false,
      response: apiError(402, 'checkout_incomplete', 'This checkout is not complete. Finish payment on Stripe, then reopen this link.'),
    };
  }
  if (session.payment_status !== 'paid' && session.payment_status !== 'no_payment_required') {
    return {
      ok: false,
      response: apiError(402, 'payment_processing', 'Stripe has not confirmed this payment yet. Reload this page once it clears.'),
    };
  }
  const dataset = typeof session.payment_link === 'string' ? datasetForPaymentLink(session.payment_link, catalog) : undefined;
  if (!dataset) {
    return {
      ok: false,
      response: apiError(404, 'not_a_dataset_purchase', 'This checkout was not for a dataset sold on this site.'),
    };
  }
  return { ok: true, dataset, sessionId };
}

function transferKey(env: DatasetsEnv, datasetId: string): string | undefined {
  if (!env.DATASET_TRANSFER_KEYS) return undefined;
  let keys: unknown;
  try {
    keys = JSON.parse(env.DATASET_TRANSFER_KEYS);
  } catch {
    return undefined;
  }
  if (!keys || typeof keys !== 'object' || Array.isArray(keys)) return undefined;
  const key = (keys as Record<string, unknown>)[datasetId];
  if (typeof key !== 'string') return undefined;
  const trimmed = key.trim();
  return /^\S+$/.test(trimmed) ? trimmed : undefined;
}

async function claim(url: URL, env: DatasetsEnv, fetchImpl: FetchLike, catalog: readonly DatasetBundle[]): Promise<Response> {
  const verified = await verifyPurchase(url, env, fetchImpl, catalog);
  if (!verified.ok) return verified.response;
  const { dataset, sessionId } = verified;
  const key = transferKey(env, dataset.id);
  if (!key) return unavailable(`DATASET_TRANSFER_KEYS has no usable key for ${dataset.id}`);
  return json(200, {
    dataset_id: dataset.id,
    title: dataset.title,
    file_name: dataset.fileName,
    bundle_bytes: dataset.bundleBytes,
    sha256: dataset.sha256,
    key_fingerprint: dataset.keyFingerprint,
    transfer_key: key,
    download_url: `${DATASET_DOWNLOAD_API_PATH}?session_id=${encodeURIComponent(sessionId)}`,
  });
}

/**
 * Parses a single-range `bytes=` Range header against an object of `size`
 * bytes. Null serves the whole object: no header, a header this parser does
 * not handle (several ranges, another unit), or a malformed one, which
 * RFC 9110 lets a server ignore.
 */
export function parseByteRange(header: string | null, size: number): ByteRange | 'unsatisfiable' | null {
  if (header === null) return null;
  const match = /^bytes=(\d*)-(\d*)$/.exec(header.trim());
  if (!match) return null;
  const [, first = '', last = ''] = match;
  if (first === '' && last === '') return null;
  if (first === '') {
    const suffix = Number(last);
    if (suffix === 0 || size === 0) return 'unsatisfiable';
    const length = Math.min(suffix, size);
    return { offset: size - length, length };
  }
  const offset = Number(first);
  if (last !== '' && Number(last) < offset) return null;
  if (offset >= size) return 'unsatisfiable';
  const end = last === '' ? size - 1 : Math.min(Number(last), size - 1);
  return { offset, length: end - offset + 1 };
}

async function download(
  request: Request,
  url: URL,
  env: DatasetsEnv,
  fetchImpl: FetchLike,
  catalog: readonly DatasetBundle[],
): Promise<Response> {
  const verified = await verifyPurchase(url, env, fetchImpl, catalog);
  if (!verified.ok) return verified.response;
  const { dataset } = verified;
  const bucket = env.DATASETS;
  if (!bucket) return unavailable('the DATASETS R2 binding is missing');

  let head: DatasetObject | null;
  try {
    head = await bucket.head(dataset.fileName);
  } catch (cause) {
    return unavailable(`R2 head ${dataset.fileName} failed`, cause);
  }
  if (!head) return unavailable(`R2 has no object ${dataset.fileName}`);

  const ifRange = request.headers.get('If-Range');
  const range = ifRange !== null && ifRange !== head.httpEtag ? null : parseByteRange(request.headers.get('Range'), head.size);
  if (range === 'unsatisfiable') {
    return apiError(416, 'range_not_satisfiable', 'The requested byte range is outside the bundle.', {
      'Content-Range': `bytes */${head.size}`,
    });
  }

  const headers = new Headers({
    ...API_HEADERS,
    'Cache-Control': 'private, no-store',
    'Content-Type': 'application/zip',
    'Content-Disposition': `attachment; filename="${dataset.fileName}"`,
    'Accept-Ranges': 'bytes',
    ETag: head.httpEtag,
    'Content-Length': String(range ? range.length : head.size),
  });
  if (range) headers.set('Content-Range', `bytes ${range.offset}-${range.offset + range.length - 1}/${head.size}`);
  const status = range ? 206 : 200;
  if (request.method === 'HEAD') return new Response(null, { status, headers });

  let object: DatasetObject | null;
  try {
    object = await bucket.get(dataset.fileName, range ? { range } : undefined);
  } catch (cause) {
    return unavailable(`R2 get ${dataset.fileName} failed`, cause);
  }
  if (!object?.body) return unavailable(`R2 returned no body for ${dataset.fileName}`);
  return new Response(object.body, { status, headers });
}

/** Serves /api/datasets/claim and /api/datasets/download; every other /api/ path is 404. */
export async function handleDatasetsApi(
  request: Request,
  env: DatasetsEnv,
  fetchImpl: FetchLike,
  catalog: readonly DatasetBundle[] = DATASET_BUNDLES,
): Promise<Response> {
  const url = new URL(request.url);
  if (url.pathname === DATASET_CLAIM_API_PATH) {
    if (request.method !== 'GET') {
      return apiError(405, 'method_not_allowed', 'Use GET.', { Allow: 'GET' });
    }
    return claim(url, env, fetchImpl, catalog);
  }
  if (url.pathname === DATASET_DOWNLOAD_API_PATH) {
    if (request.method !== 'GET' && request.method !== 'HEAD') {
      return apiError(405, 'method_not_allowed', 'Use GET or HEAD.', { Allow: 'GET, HEAD' });
    }
    return download(request, url, env, fetchImpl, catalog);
  }
  return apiError(404, 'not_found', 'No such API route.');
}
