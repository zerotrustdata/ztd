// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ExchangeView } from './ExchangeView';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('ExchangeView', () => {
  it('renders live operators, executes governed playground chat, and mints a link-key command', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (url === '/api/exchange/listings' && (!init?.method || init.method === 'GET')) {
        return new Response(
          JSON.stringify({
            gateway_endpoint: 'enroll.opendevops.ai',
            passcode_required: false,
            synced_at: '2026-12-31T15:00:00Z',
            listings: [
              {
                id: 'listing-demo-1',
                name: 'Daytona SmolLM2 CPU',
                model: 'SmolLM2-135M-Instruct-Q4_K_M',
                capabilities: ['inference'],
                engine: 'ztd-engine',
                models_dir: '/workspace/models',
                operator_id: 'op-demo-1',
                created_at: '2026-12-31T14:00:00Z',
                updated_at: '2026-12-31T14:00:00Z',
                state: 'online',
                operator: {
                  operator_id: 'op-demo-1',
                  operator_session_id: 'sess-demo-1',
                  hostname: '41968b52-demo',
                  status: 'online',
                  capabilities: ['inference'],
                  engine: 'ztd-engine',
                  hardware: {
                    os: 'linux',
                    arch: 'amd64',
                    cpu_count: 4,
                    memory_mb: 8192,
                    cpu_percent: 5.2,
                    memory_used_mb: 1024,
                  },
                },
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }

      if (url === '/api/exchange/chat' && init?.method === 'POST') {
        return new Response(
          JSON.stringify({
            listing_id: 'listing-demo-1',
            model: 'SmolLM2-135M-Instruct-Q4_K_M',
            content: 'Hello from OpenDevOps Exchange!',
            finish_reason: 'stop',
            usage: { prompt_tokens: 10, completion_tokens: 6, total_tokens: 16 },
            latency_ms: 420,
            receipt: {
              transaction_id: 'tx-verified-abc',
              operator_id: 'op-demo-1',
              operator_session_id: 'sess-demo-1',
              output_hash: 'hash-verified-xyz',
              verified: true,
            },
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }

      if (url === '/api/exchange/listings' && init?.method === 'POST') {
        return new Response(
          JSON.stringify({
            listing: {
              id: 'listing-new-42',
              name: 'My RTX Node',
              model: 'SmolLM2-135M-Instruct-Q4_K_M',
              capabilities: ['inference'],
              engine: 'ztd-engine',
              models_dir: '~/models',
              created_at: '2026-12-31T15:00:00Z',
              updated_at: '2026-12-31T15:00:00Z',
              state: 'waiting',
            },
            key_id: 'key-42',
            link_key: 'ztd_dlk_test_42',
            endpoint: 'enroll.opendevops.ai',
            expires_at: '2026-12-31T15:05:00Z',
            ttl_seconds: 300,
            root_ca_fingerprint: 'abcdef',
            command:
              'ztd operator start -e enroll.opendevops.ai --capabilities inference --link-key ztd_dlk_test_42 --inference-engine --inference-llamacpp-model-root ~/models',
          }),
          { status: 201, headers: { 'Content-Type': 'application/json' } },
        );
      }

      return new Response('{}', { status: 404 });
    });

    render(<ExchangeView />);

    expect(await screen.findByText('Daytona SmolLM2 CPU')).toBeInTheDocument();
    expect(screen.getByText('Online & Verified')).toBeInTheDocument();

    // Send a prompt in the governed playground and verify L5 receipt rendering.
    const promptInput = screen.getByLabelText('Prompt');
    fireEvent.change(promptInput, { target: { value: 'Hello' } });
    fireEvent.click(screen.getByRole('button', { name: 'Send' }));

    expect(await screen.findByText('Hello from OpenDevOps Exchange!')).toBeInTheDocument();
    expect(screen.getByText('Verified L5 ML-DSA-65 Receipt')).toBeInTheDocument();
    expect(screen.getByText('tx-verified-abc')).toBeInTheDocument();

    // Switch to Connect Operator tab and mint a --link-key command.
    fireEvent.click(screen.getByRole('tab', { name: 'Connect Operator' }));
    fireEvent.change(screen.getByPlaceholderText('e.g. my-rtx4090-node'), { target: { value: 'My RTX Node' } });
    fireEvent.click(screen.getByRole('button', { name: 'Generate Connect Command' }));

    await waitFor(() => {
      expect(screen.getByText(/--link-key ztd_dlk_test_42/)).toBeInTheDocument();
    });
    expect(fetchMock).toHaveBeenCalled();
  });
});
