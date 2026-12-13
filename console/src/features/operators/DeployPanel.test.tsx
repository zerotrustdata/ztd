// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ToastProvider } from '../../state/toast';
import { DeployPanel } from './DeployPanel';

function stubFetch(status: number, payload: unknown) {
  const calls: { method: string; path: string }[] = [];
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: string, init: RequestInit = {}) => {
      calls.push({ method: init.method ?? 'GET', path: new URL(input, 'https://gw.test').pathname });
      return new Response(JSON.stringify(payload), { status, headers: { 'Content-Type': 'application/json' } });
    }),
  );
  return calls;
}

function renderPanel() {
  return render(
    <ToastProvider>
      <DeployPanel />
    </ToastProvider>,
  );
}

describe('DeployPanel', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it('mints a Device Link Key and adds it to the start command', async () => {
    const calls = stubFetch(201, {
      key: 'ztd_dlk_minted',
      key_id: 'k1',
      expires_at: '2026-12-12T10:02:00Z',
      ttl_seconds: 120,
      root_ca_fingerprint: 'ab',
      keys: [],
    });
    renderPanel();
    expect(screen.queryByText(/--link-key/)).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'Generate Device Link Key' }));

    expect(await screen.findByText('ztd_dlk_minted')).toBeTruthy();
    expect(screen.getByText(/operator start -e .* --link-key ztd_dlk_minted$/)).toBeTruthy();
    expect(screen.getByText(/Single use\..*\(120s TTL\)/)).toBeTruthy();
    expect(calls).toEqual([{ method: 'POST', path: '/api/v1/auth/device-link-keys' }]);
  });

  it('reports a refused mint without showing a key', async () => {
    stubFetch(403, { error: 'platform enrollment decision is invalid' });
    renderPanel();

    fireEvent.click(screen.getByRole('button', { name: 'Generate Device Link Key' }));

    expect(await screen.findByText('platform enrollment decision is invalid')).toBeTruthy();
    expect(screen.queryByText(/--link-key/)).toBeNull();
  });
});
