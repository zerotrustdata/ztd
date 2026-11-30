// @vitest-environment node
// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { describe, expect, it, vi } from 'vitest';
import worker from '../worker/index';
import {
  handleDatasetsApi,
  parseByteRange,
  type ByteRange,
  type DatasetBucket,
  type DatasetObject,
  type DatasetsEnv,
  type FetchInit,
  type FetchLike,
} from '../worker/datasets';
import { DATASET_BUNDLES, type DatasetBundle } from '../src/content/datasets';

const BUNDLE: DatasetBundle = {
  ...DATASET_BUNDLES[0]!,
  id: 'test-bundle',
  fileName: 'eval-export-test.zip',
  bundleBytes: 10,
  checkout: { url: 'https://buy.stripe.com/test_link', paymentLinkId: 'plink_dataset' },
};
const CATALOG: readonly DatasetBundle[] = [BUNDLE];
const SESSION = 'cs_live_a1B2c3D4e5';
const KEY = 'ABCD-EFGH-IJKL-MNOP';
const CONTENT = new TextEncoder().encode('0123456789');
const ORIGIN = 'https://next.opendevops.ai';

function stripeSession(fields: Record<string, unknown> = {}): FetchLike {
  return vi.fn<FetchLike>(async () =>
    new Response(JSON.stringify({ status: 'complete', payment_status: 'paid', payment_link: 'plink_dataset', ...fields }), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    }),
  );
}

function stripeStatus(status: number): FetchLike {
  return vi.fn<FetchLike>(async () => new Response(JSON.stringify({ error: { type: 'invalid_request_error' } }), { status }));
}

function bucket(objects: Record<string, Uint8Array<ArrayBuffer>> = { [BUNDLE.fileName]: CONTENT }): DatasetBucket & { get: ReturnType<typeof vi.fn> } {
  const describeObject = (key: string, range?: ByteRange): DatasetObject | null => {
    const data = objects[key];
    if (!data) return null;
    const slice = range ? data.slice(range.offset, range.offset + range.length) : data;
    return { size: data.byteLength, httpEtag: '"etag-1"', body: new Blob([slice]).stream() };
  };
  return {
    head: vi.fn(async (key: string) => describeObject(key)),
    get: vi.fn(async (key: string, options?: { range?: ByteRange }) => describeObject(key, options?.range)),
  };
}

function env(overrides: Partial<DatasetsEnv> = {}): DatasetsEnv {
  return {
    STRIPE_SECRET_KEY: 'rk_live_restricted',
    DATASET_TRANSFER_KEYS: JSON.stringify({ [BUNDLE.id]: KEY }),
    DATASETS: bucket(),
    ...overrides,
  };
}

function request(path: string, init?: FetchInit): Request {
  return new Request(`${ORIGIN}${path}`, init);
}

async function call(path: string, options: { env?: DatasetsEnv; stripe?: FetchLike; init?: FetchInit } = {}) {
  return handleDatasetsApi(request(path, options.init), options.env ?? env(), options.stripe ?? stripeSession(), CATALOG);
}

describe('dataset claim API', () => {
  it('releases the transfer key and a session-gated download URL for a paid session', async () => {
    const stripe = stripeSession();
    const response = await call(`/api/datasets/claim?session_id=${SESSION}`, { stripe });
    expect(response.status).toBe(200);
    expect(response.headers.get('Cache-Control')).toBe('no-store');
    expect(await response.json()).toEqual({
      dataset_id: BUNDLE.id,
      title: BUNDLE.title,
      file_name: BUNDLE.fileName,
      bundle_bytes: BUNDLE.bundleBytes,
      sha256: BUNDLE.sha256,
      key_fingerprint: BUNDLE.keyFingerprint,
      transfer_key: KEY,
      download_url: `/api/datasets/download?session_id=${SESSION}`,
    });
    expect(stripe).toHaveBeenCalledWith(`https://api.stripe.com/v1/checkout/sessions/${SESSION}`, {
      headers: { Authorization: 'Bearer rk_live_restricted' },
    });
  });

  it('accepts a session that a full discount made free', async () => {
    const response = await call(`/api/datasets/claim?session_id=${SESSION}`, {
      stripe: stripeSession({ payment_status: 'no_payment_required' }),
    });
    expect(response.status).toBe(200);
  });

  it.each([
    ['missing', '/api/datasets/claim'],
    ['not a checkout session', '/api/datasets/claim?session_id=pi_123'],
    ['path characters', '/api/datasets/claim?session_id=cs_live_abc%2F..%2Fx'],
  ])('refuses a %s session ID without calling Stripe', async (_name, path) => {
    const stripe = stripeSession();
    const response = await call(path, { stripe });
    expect(response.status).toBe(400);
    expect(await response.json()).toMatchObject({ error: 'invalid_session' });
    expect(stripe).not.toHaveBeenCalled();
  });

  it.each([
    ['an open checkout', { status: 'open', payment_status: 'unpaid' }, 402, 'checkout_incomplete'],
    ['an expired checkout', { status: 'expired', payment_status: 'unpaid' }, 402, 'checkout_incomplete'],
    ['a payment still processing', { payment_status: 'unpaid' }, 402, 'payment_processing'],
    ['another Payment Link', { payment_link: 'plink_sponsor' }, 404, 'not_a_dataset_purchase'],
    ['no Payment Link', { payment_link: null }, 404, 'not_a_dataset_purchase'],
  ])('refuses %s', async (_name, fields, status, code) => {
    const response = await call(`/api/datasets/claim?session_id=${SESSION}`, { stripe: stripeSession(fields) });
    expect(response.status).toBe(status);
    const body = (await response.json()) as { error: string; message: string };
    expect(body.error).toBe(code);
    expect(body.message).not.toContain(KEY);
  });

  it('reports a session Stripe does not know', async () => {
    const response = await call(`/api/datasets/claim?session_id=${SESSION}`, { stripe: stripeStatus(404) });
    expect(response.status).toBe(404);
    expect(await response.json()).toMatchObject({ error: 'session_not_found' });
  });

  it.each([
    ['no Stripe key', { STRIPE_SECRET_KEY: undefined }, stripeSession()],
    ['a rejected Stripe key', {}, stripeStatus(401)],
    ['a Stripe outage', {}, stripeStatus(500)],
    ['no transfer keys', { DATASET_TRANSFER_KEYS: undefined }, stripeSession()],
    ['transfer keys that are not JSON', { DATASET_TRANSFER_KEYS: 'not json' }, stripeSession()],
    ['no key for this dataset', { DATASET_TRANSFER_KEYS: JSON.stringify({ other: KEY }) }, stripeSession()],
    ['a blank key', { DATASET_TRANSFER_KEYS: JSON.stringify({ [BUNDLE.id]: '  ' }) }, stripeSession()],
  ])('answers 503 for %s', async (_name, overrides, stripe) => {
    const error = vi.spyOn(console, 'error').mockImplementation(() => undefined);
    const response = await call(`/api/datasets/claim?session_id=${SESSION}`, { env: env(overrides), stripe });
    expect(response.status).toBe(503);
    expect(await response.json()).toMatchObject({ error: 'service_unavailable' });
    expect(error).toHaveBeenCalled();
    error.mockRestore();
  });

  it('answers 503 when Stripe cannot be reached', async () => {
    const error = vi.spyOn(console, 'error').mockImplementation(() => undefined);
    const stripe = vi.fn<FetchLike>(async () => {
      throw new TypeError('network');
    });
    const response = await call(`/api/datasets/claim?session_id=${SESSION}`, { stripe });
    expect(response.status).toBe(503);
    error.mockRestore();
  });

  it('allows only GET', async () => {
    const response = await call(`/api/datasets/claim?session_id=${SESSION}`, { init: { method: 'POST' } });
    expect(response.status).toBe(405);
    expect(response.headers.get('Allow')).toBe('GET');
  });

  it('answers 404 for other API paths', async () => {
    const response = await call('/api/datasets/other');
    expect(response.status).toBe(404);
    expect(await response.json()).toMatchObject({ error: 'not_found' });
  });
});

describe('dataset download API', () => {
  const path = `/api/datasets/download?session_id=${SESSION}`;

  it('streams the whole bundle as an attachment', async () => {
    const response = await call(path);
    expect(response.status).toBe(200);
    expect(response.headers.get('Content-Type')).toBe('application/zip');
    expect(response.headers.get('Content-Disposition')).toBe(`attachment; filename="${BUNDLE.fileName}"`);
    expect(response.headers.get('Content-Length')).toBe('10');
    expect(response.headers.get('Accept-Ranges')).toBe('bytes');
    expect(response.headers.get('ETag')).toBe('"etag-1"');
    expect(response.headers.get('Cache-Control')).toBe('private, no-store');
    expect(new Uint8Array(await response.arrayBuffer())).toEqual(CONTENT);
  });

  it('serves a byte range so an interrupted download can resume', async () => {
    const datasets = bucket();
    const response = await call(path, { env: env({ DATASETS: datasets }), init: { headers: { Range: 'bytes=4-' } } });
    expect(response.status).toBe(206);
    expect(response.headers.get('Content-Range')).toBe('bytes 4-9/10');
    expect(response.headers.get('Content-Length')).toBe('6');
    expect(await response.text()).toBe('456789');
    expect(datasets.get).toHaveBeenCalledWith(BUNDLE.fileName, { range: { offset: 4, length: 6 } });
  });

  it('serves the whole bundle when If-Range names another version', async () => {
    const response = await call(path, { init: { headers: { Range: 'bytes=4-', 'If-Range': '"etag-0"' } } });
    expect(response.status).toBe(200);
    expect(await response.text()).toBe('0123456789');
  });

  it('answers 416 for a range past the end', async () => {
    const response = await call(path, { init: { headers: { Range: 'bytes=10-' } } });
    expect(response.status).toBe(416);
    expect(response.headers.get('Content-Range')).toBe('bytes */10');
  });

  it('answers HEAD with headers only and no object read', async () => {
    const datasets = bucket();
    const response = await call(path, { env: env({ DATASETS: datasets }), init: { method: 'HEAD' } });
    expect(response.status).toBe(200);
    expect(response.headers.get('Content-Length')).toBe('10');
    expect(datasets.get).not.toHaveBeenCalled();
  });

  it('checks the payment before touching the bucket', async () => {
    const datasets = bucket();
    const response = await call(path, { env: env({ DATASETS: datasets }), stripe: stripeSession({ payment_status: 'unpaid' }) });
    expect(response.status).toBe(402);
    expect(datasets.head).not.toHaveBeenCalled();
  });

  it('does not need the transfer key secret', async () => {
    const response = await call(path, { env: env({ DATASET_TRANSFER_KEYS: undefined }) });
    expect(response.status).toBe(200);
  });

  it.each([
    ['no bucket binding', { DATASETS: undefined }],
    ['no object for the bundle', { DATASETS: bucket({}) }],
  ])('answers 503 for %s', async (_name, overrides) => {
    const error = vi.spyOn(console, 'error').mockImplementation(() => undefined);
    const response = await call(path, { env: env(overrides) });
    expect(response.status).toBe(503);
    error.mockRestore();
  });

  it('allows only GET and HEAD', async () => {
    const response = await call(path, { init: { method: 'DELETE' } });
    expect(response.status).toBe(405);
    expect(response.headers.get('Allow')).toBe('GET, HEAD');
  });
});

describe('parseByteRange', () => {
  it.each([
    [null, null],
    ['bytes=0-4', { offset: 0, length: 5 }],
    ['bytes=5-', { offset: 5, length: 5 }],
    ['bytes=8-100', { offset: 8, length: 2 }],
    ['bytes=-3', { offset: 7, length: 3 }],
    ['bytes=-30', { offset: 0, length: 10 }],
    ['bytes=10-', 'unsatisfiable'],
    ['bytes=-0', 'unsatisfiable'],
    ['bytes=5-2', null],
    ['bytes=0-1,4-5', null],
    ['items=0-1', null],
    ['bytes=-', null],
  ] as const)('%s against 10 bytes is %j', (header, expected) => {
    expect(parseByteRange(header, 10)).toEqual(expected);
  });

  it('cannot satisfy any range of an empty object', () => {
    expect(parseByteRange('bytes=0-', 0)).toBe('unsatisfiable');
    expect(parseByteRange('bytes=-1', 0)).toBe('unsatisfiable');
  });
});

describe('explorer worker entry', () => {
  it('serves non-API paths from the static assets', async () => {
    const assets = { fetch: vi.fn(async () => new Response('index')) };
    const response = await worker.fetch(request('/datasets/claim?session_id=x'), { ...env(), ASSETS: assets });
    expect(await response.text()).toBe('index');
    expect(assets.fetch).toHaveBeenCalledTimes(1);
  });
});
