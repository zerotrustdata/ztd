// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { afterEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { DatasetClaimView } from '../src/views/DatasetClaimView';
import { fetchDatasetClaim, type DatasetClaimResult } from '../src/state/dataset-claim';
import type { DatasetClaim } from '../src/content/datasets';

const SESSION = 'cs_live_a1B2c3D4e5';
const CLAIM: DatasetClaim = {
  dataset_id: 'ztd-eval-evidence-2026-11-29',
  title: 'ztd evaluation evidence · November 2026',
  file_name: 'eval-export-20261129T224428Z.zip',
  bundle_bytes: 1_976_018_469,
  sha256: '6573460732290c7f332dd31d9031ad77079769c0ed5cc60d4e587e4006856868',
  key_fingerprint: '4dc5075241372d65',
  transfer_key: 'ABCD-EFGH-IJKL-MNOP',
  download_url: `/api/datasets/download?session_id=${SESSION}`,
};

function renderClaim(path: string, fetchClaim: (sessionId: string) => Promise<DatasetClaimResult>) {
  render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/datasets/claim" element={<DatasetClaimView fetchClaim={fetchClaim} />} />
      </Routes>
    </MemoryRouter>,
  );
}

/** The claim region once its heading reads `title`. Each state renders a new region, so look it up afresh. */
async function claimRegion(title: string) {
  await screen.findByRole('heading', { level: 1, name: title });
  return within(screen.getByRole('region', { name: 'Dataset purchase' }));
}

afterEach(() => {
  vi.restoreAllMocks();
});

describe('DatasetClaimView', () => {
  it('says it is confirming the payment while the claim is in flight', async () => {
    renderClaim(`/datasets/claim?session_id=${SESSION}`, () => new Promise<DatasetClaimResult>(() => undefined));
    const view = await claimRegion('Confirming your payment…');
    expect(screen.getByRole('region', { name: 'Dataset purchase' })).toHaveAttribute('aria-busy', 'true');
    expect(view.queryByRole('region', { name: 'Transfer key' })).not.toBeInTheDocument();
  });

  it('shows the transfer key, download, digest, and import commands once Stripe confirms the payment', async () => {
    const fetchClaim = vi.fn(async () => ({ kind: 'claimed', claim: CLAIM }) as const);
    renderClaim(`/datasets/claim?session_id=${SESSION}`, fetchClaim);
    const view = await claimRegion('Your dataset is ready.');

    expect(fetchClaim).toHaveBeenCalledWith(SESSION);
    expect(within(view.getByRole('region', { name: 'Transfer key' })).getByText(CLAIM.transfer_key)).toHaveClass('datasets-key');
    expect(view.getByText(/Fingerprint 4dc5075241372d65/)).toBeInTheDocument();
    expect(view.getByRole('link', { name: `Download ${CLAIM.file_name}` })).toHaveAttribute('href', CLAIM.download_url);
    expect(view.getByText(CLAIM.sha256)).toBeInTheDocument();
    expect(view.getByText('1.84 GiB (1,976,018,469 bytes)')).toBeInTheDocument();
    expect(view.getByLabelText('Commands to check the bundle digest')).toHaveTextContent(`sha256sum ${CLAIM.file_name}`);
    expect(view.getByLabelText('Commands to import the bundle')).toHaveTextContent(
      `ztd eval import ${CLAIM.file_name} --key-file ${CLAIM.dataset_id}.key`,
    );
  });

  it('copies the key, and says so when the clipboard refuses', async () => {
    const writeText = vi.fn().mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error('denied'));
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } });
    renderClaim(`/datasets/claim?session_id=${SESSION}`, async () => ({ kind: 'claimed', claim: CLAIM }));
    const view = await claimRegion('Your dataset is ready.');

    await act(async () => fireEvent.click(view.getByRole('button', { name: 'Copy key' })));
    expect(writeText).toHaveBeenCalledWith(CLAIM.transfer_key);
    expect(view.getByRole('button', { name: 'Copied' })).toBeInTheDocument();

    await act(async () => fireEvent.click(view.getByRole('button', { name: 'Copied' })));
    expect(view.getByRole('status')).toHaveTextContent('Copy failed: select the key and copy it.');
  });

  it('saves the key as the one-line file ztd eval import --key-file reads', async () => {
    const blobs: Blob[] = [];
    URL.createObjectURL = vi.fn((blob: Blob) => {
      blobs.push(blob);
      return 'blob:key';
    });
    URL.revokeObjectURL = vi.fn();
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
      expect(this.download).toBe(`${CLAIM.dataset_id}.key`);
      expect(this.href).toBe('blob:key');
    });
    renderClaim(`/datasets/claim?session_id=${SESSION}`, async () => ({ kind: 'claimed', claim: CLAIM }));
    const view = await claimRegion('Your dataset is ready.');

    fireEvent.click(view.getByRole('button', { name: 'Save key file' }));
    expect(click).toHaveBeenCalledTimes(1);
    expect(await blobs[0]!.text()).toBe(`${CLAIM.transfer_key}\n`);
  });

  it('explains a link without a valid session and never asks the API', async () => {
    const fetchClaim = vi.fn();
    renderClaim('/datasets/claim?session_id=nope', fetchClaim);
    const view = await claimRegion('This claim link is incomplete.');
    expect(view.getByRole('link', { name: 'Back to Datasets' })).toHaveAttribute('href', '/datasets');
    expect(fetchClaim).not.toHaveBeenCalled();
  });

  it('shows the API message for a payment Stripe has not confirmed, with a help link', async () => {
    renderClaim(`/datasets/claim?session_id=${SESSION}`, async () => ({
      kind: 'error',
      code: 'payment_processing',
      message: 'Stripe has not confirmed this payment yet.',
    }));
    const view = await claimRegion('Payment not confirmed yet.');
    expect(view.getByRole('alert')).toHaveTextContent('Stripe has not confirmed this payment yet.');
    expect(view.getByRole('link', { name: /^Email / })).toHaveAttribute('href', expect.stringContaining('Error%3A%20payment_processing'));
    expect(view.queryByRole('region', { name: 'Transfer key' })).not.toBeInTheDocument();
  });
});

describe('fetchDatasetClaim', () => {
  const json = (status: number, body: unknown) =>
    new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json; charset=utf-8' } });

  it('asks the same-origin claim API without credentials or caching', async () => {
    const fetchImpl = vi.fn(async () => json(200, CLAIM));
    expect(await fetchDatasetClaim(SESSION, fetchImpl)).toEqual({ kind: 'claimed', claim: CLAIM });
    expect(fetchImpl).toHaveBeenCalledWith(`/api/datasets/claim?session_id=${SESSION}`, {
      cache: 'no-store',
      credentials: 'omit',
      headers: { Accept: 'application/json' },
    });
  });

  it('passes the API error through', async () => {
    const result = await fetchDatasetClaim(SESSION, async () => json(404, { error: 'session_not_found', message: 'No such checkout.' }));
    expect(result).toEqual({ kind: 'error', code: 'session_not_found', message: 'No such checkout.' });
  });

  it.each([
    ['the SPA fallback HTML of a host without the Worker', new Response('<!doctype html>', { headers: { 'Content-Type': 'text/html' } })],
    ['a claim without a key', json(200, { ...CLAIM, transfer_key: '' })],
    ['a download URL off the download route', json(200, { ...CLAIM, download_url: 'https://elsewhere.example/x' })],
    ['an unknown error code', json(500, { error: 'boom', message: 'x' })],
  ])('reads %s as service_unavailable', async (_name, response) => {
    const result = await fetchDatasetClaim(SESSION, async () => response);
    expect(result).toMatchObject({ kind: 'error', code: 'service_unavailable' });
  });

  it('reports a network failure', async () => {
    const result = await fetchDatasetClaim(SESSION, async () => {
      throw new TypeError('offline');
    });
    expect(result).toMatchObject({ kind: 'error', code: 'network' });
  });
});
