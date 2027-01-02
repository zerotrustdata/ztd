// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  JoinView,
  isChatEligible,
  isChatPayload,
  isJoinOperatorEntry,
  isLinkKeyCommandPayload,
  isLoopbackOrUnspecifiedHost,
  isOperatorsPayload,
  resolveGatewayEndpoint,
  type JoinOperatorEntry,
  type LinkKeyCommandPayload,
  type OperatorsPayload,
} from '../src/views/JoinView';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json; charset=utf-8' },
  });
}

function makeOperatorEntry(overrides: Partial<JoinOperatorEntry> = {}): JoinOperatorEntry {
  return {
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
    ...overrides,
  };
}

function makeOperatorsPayload(overrides: Partial<OperatorsPayload> = {}): OperatorsPayload {
  return {
    gateway_endpoint: 'enroll.opendevops.ai',
    passcode_required: false,
    synced_at: '2026-12-31T15:00:00Z',
    listings: [makeOperatorEntry()],
    ...overrides,
  };
}

function makeLinkKeyPayload(overrides: Partial<LinkKeyCommandPayload> = {}): LinkKeyCommandPayload {
  const futureIso = new Date(Date.now() + 300_000).toISOString();
  return {
    listing: makeOperatorEntry({
      id: 'listing-new-42',
      name: 'My RTX Node',
      model: 'SmolLM2-135M-Instruct-Q4_K_M',
      models_dir: '~/models',
      operator_id: undefined,
      operator: undefined,
      state: 'waiting',
    }),
    key_id: 'key-42',
    link_key: 'ztd_dlk_test_42',
    endpoint: 'enroll.opendevops.ai',
    expires_at: futureIso,
    ttl_seconds: 300,
    root_ca_fingerprint: 'sha256:abcdef0123456789',
    command:
      'ztd operator start -e enroll.opendevops.ai --capabilities inference --link-key ztd_dlk_test_42 --inference-engine --inference-llamacpp-model-root ~/models',
    owner_token: 'owner-secret-token-123',
    ...overrides,
  };
}

function getHeader(headers: HeadersInit | undefined, name: string): string | null {
  if (!headers) return null;
  const h = new Headers(headers);
  return h.get(name);
}

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe('JoinView', () => {
  it('defaults to Join Gateway, loads connected Operators, switches Playground cards, and handles empty state', async () => {
    const first = makeOperatorEntry({ id: 'listing-1', name: 'Alpha Node', model: 'Model-A' });
    const second = makeOperatorEntry({
      id: 'listing-2',
      name: 'Beta Node',
      model: 'Model-B',
      operator_id: 'op-demo-2',
      operator: {
        operator_id: 'op-demo-2',
        operator_session_id: 'sess-demo-2',
        hostname: 'beta-host',
        status: 'online',
        capabilities: ['inference'],
        hardware: {
          os: 'linux',
          arch: 'arm64',
          cpu_count: 8,
          memory_mb: 16384,
          cpu_percent: 12.5,
          memory_used_mb: 4096,
        },
      },
    });

    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      jsonResponse(makeOperatorsPayload({ listings: [first, second] })),
    );

    const { unmount } = render(<JoinView />);

    // Defaults to the Join Gateway tab with Join-oriented verbiage
    expect(screen.getByRole('heading', { level: 1, name: 'Join This ztd Gateway' })).toBeInTheDocument();
    expect(screen.getByText(/Connect a ztd Operator to/i)).toHaveTextContent(
      /Connect a ztd Operator to enroll\.opendevops\.ai over outbound post-quantum mTLS/i,
    );
    expect(screen.getByRole('tab', { name: 'Join Gateway' })).toHaveAttribute('aria-selected', 'true');
    const operatorsTab = await screen.findByRole('tab', { name: 'Operators & Playground (2 online)' });

    // Verify fetch security headers/options
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/exchange/listings',
      expect.objectContaining({
        credentials: 'omit',
        cache: 'no-store',
      }),
    );

    // Valid synced_at renders a semantic <time> element
    const timeEl = document.querySelector('time[datetime="2026-12-31T15:00:00Z"]');
    expect(timeEl).not.toBeNull();

    // Switch to Operators & Playground tab
    fireEvent.click(operatorsTab);

    expect(await screen.findByRole('heading', { level: 3, name: 'Alpha Node' })).toBeInTheDocument();
    expect(screen.getByRole('heading', { level: 3, name: 'Beta Node' })).toBeInTheDocument();

    // PanelSection header signals are actually rendered in non-collapsed sections
    const operatorsSection = screen.getByRole('region', { name: 'Connected Operators' });
    expect(within(operatorsSection).getByRole('button', { name: '+ Join Gateway' })).toBeInTheDocument();

    const playgroundSection = screen.getByRole('region', { name: 'Governed Inference Playground' });
    expect(within(playgroundSection).getByText('Alpha Node', { selector: '.join-status-badge' })).toBeInTheDocument();
    expect(within(playgroundSection).getByText('L1–L5 Governed Dispatch → L5 Signed Receipt')).toBeInTheDocument();
    expect(screen.queryByText(/3-of-5 Tribunal/i)).not.toBeInTheDocument();

    // Switch card selection to Beta Node
    const openButtons = screen.getAllByRole('button', { name: 'Open Playground' });
    expect(openButtons).toHaveLength(1);
    const selectedBtn = screen.getByRole('button', { name: 'Selected in Playground' });
    expect(selectedBtn).toHaveAttribute('aria-pressed', 'true');

    fireEvent.click(openButtons[0]!);
    expect(within(playgroundSection).getByText('Beta Node', { selector: '.join-status-badge' })).toBeInTheDocument();
    expect(screen.getByPlaceholderText('Ask Model-B anything…')).toBeInTheDocument();

    unmount();

    // Empty state
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      jsonResponse(makeOperatorsPayload({ listings: [], synced_at: 'not-a-date' })),
    );
    render(<JoinView />);
    fireEvent.click(screen.getByRole('tab', { name: /Operators & Playground/i }));
    expect(await screen.findByText('No Operators connected yet.')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Connect the first Operator' })).toBeInTheDocument();
    // Invalid synced_at does not render NaN / Invalid Date
    expect(document.querySelector('time')).toBeNull();
  });

  it('handles non-JSON / HTML 200 fallback cleanly without SyntaxError and pauses aggressive polling', async () => {
    vi.useFakeTimers();
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response('<!doctype html><html><body>SPA fallback</body></html>', {
        status: 200,
        headers: { 'Content-Type': 'text/html; charset=utf-8' },
      }),
    );

    render(<JoinView />);

    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    const alert = screen.getByRole('alert');
    expect(alert).toHaveTextContent(/Gateway join service not available on this host/i);
    expect(alert.textContent).not.toMatch(/SyntaxError|Unexpected token/i);
    expect(fetchMock).toHaveBeenCalledTimes(1);

    // Aggressive 5s polling is paused after HTML 200 fallback
    await act(async () => {
      await vi.advanceTimersByTimeAsync(15_000);
    });
    expect(fetchMock).toHaveBeenCalledTimes(1);

    // Clicking Retry triggers a fresh check
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it('rejects malformed JSON payloads safely via runtime validators without crashing React', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      jsonResponse({
        gateway_endpoint: 'enroll.opendevops.ai',
        passcode_required: false,
        listings: [
          {
            id: 'broken-1',
            name: 'Malformed Node',
            capabilities: 'not-an-array',
            state: 'online',
          },
        ],
      }),
    );

    render(<JoinView />);

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent(/unexpected operators payload/i);

    // Direct runtime validator assertions
    expect(isOperatorsPayload(null)).toBe(false);
    expect(isJoinOperatorEntry({ id: '', state: 'online' })).toBe(false);
    expect(isLinkKeyCommandPayload({ listing: makeOperatorEntry(), key_id: 'k' })).toBe(false);
    expect(isChatPayload({ listing_id: '1', content: 'hi', usage: { total_tokens: 'bad' } })).toBe(false);
  });

  it('enforces passcode_required validation and submits passcode cleanly', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (url === '/api/exchange/listings' && (!init?.method || init.method === 'GET')) {
        return jsonResponse(makeOperatorsPayload({ passcode_required: true, listings: [] }));
      }
      if (url === '/api/exchange/listings' && init?.method === 'POST') {
        return jsonResponse(makeLinkKeyPayload(), 201);
      }
      return jsonResponse({ error: 'Not found' }, 404);
    });

    render(<JoinView />);

    const passcodeInput = await screen.findByPlaceholderText('Enter join passcode');
    const submitBtn = screen.getByRole('button', { name: 'Generate Join Command' });
    const nameInput = screen.getByPlaceholderText('e.g. my-rtx4090-node');

    // Whitespace-only name or missing passcode keeps submit disabled
    fireEvent.change(nameInput, { target: { value: '   ' } });
    expect(submitBtn).toBeDisabled();

    fireEvent.change(nameInput, { target: { value: 'My RTX Node' } });
    expect(submitBtn).toBeDisabled();

    fireEvent.change(passcodeInput, { target: { value: '   ' } });
    expect(submitBtn).toBeDisabled();

    // Valid passcode enables submit
    fireEvent.change(passcodeInput, { target: { value: '  secret-pass  ' } });
    expect(submitBtn).toBeEnabled();

    fireEvent.click(submitBtn);

    await waitFor(() => {
      expect(screen.getByText(/--link-key ztd_dlk_test_42/)).toBeInTheDocument();
    });

    const postCall = fetchMock.mock.calls.find(
      ([u, init]) => u === '/api/exchange/listings' && init?.method === 'POST',
    );
    expect(postCall).toBeDefined();
    expect(JSON.parse(String(postCall?.[1]?.body))).toMatchObject({
      name: 'My RTX Node',
      passcode: 'secret-pass',
    });
  });

  it('captures owner_token in memory only, displays root_ca_fingerprint and Step 2/3 signals, and sends X-Exchange-Owner-Token on Regenerate', async () => {
    const firstPayload = makeLinkKeyPayload({
      key_id: 'key-1',
      link_key: 'ztd_dlk_first',
      root_ca_fingerprint: 'sha256:1122334455667788',
      owner_token: 'tok-ephemeral-xyz',
      command: 'ztd operator start -e enroll.opendevops.ai --link-key ztd_dlk_first',
    });
    const regeneratedPayload = makeLinkKeyPayload({
      key_id: 'key-2',
      link_key: 'ztd_dlk_second',
      root_ca_fingerprint: 'sha256:1122334455667788',
      owner_token: undefined, // Server omits owner_token on regenerate; UI must preserve it
      command: 'ztd operator start -e enroll.opendevops.ai --link-key ztd_dlk_second',
    });
    const thirdPayload = makeLinkKeyPayload({
      key_id: 'key-3',
      link_key: 'ztd_dlk_third',
      root_ca_fingerprint: 'sha256:1122334455667788',
      owner_token: undefined,
      command: 'ztd operator start -e enroll.opendevops.ai --link-key ztd_dlk_third',
    });

    let regenCount = 0;
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (url === '/api/exchange/listings' && (!init?.method || init.method === 'GET')) {
        return jsonResponse(makeOperatorsPayload({ listings: [] }));
      }
      if (url === '/api/exchange/listings' && init?.method === 'POST') {
        return jsonResponse(firstPayload, 201);
      }
      if (url === '/api/exchange/listings/listing-new-42/link-key' && init?.method === 'POST') {
        regenCount += 1;
        return jsonResponse(regenCount === 1 ? regeneratedPayload : thirdPayload, 200);
      }
      return jsonResponse({ error: 'Not found' }, 404);
    });

    render(<JoinView />);
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith('/api/exchange/listings', expect.anything());
    });

    // Engine helper note updates with selection
    expect(screen.getByText('Single binary, zero external daemon')).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText(/Inference engine/i), { target: { value: 'ollama' } });
    expect(screen.getByText('Uses local http://127.0.0.1:11434')).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText(/Inference engine/i), { target: { value: 'ztd-engine' } });

    fireEvent.change(screen.getByPlaceholderText('e.g. my-rtx4090-node'), { target: { value: 'My RTX Node' } });
    fireEvent.click(screen.getByRole('button', { name: 'Generate Join Command' }));

    expect(await screen.findByText(/--link-key ztd_dlk_first/)).toBeInTheDocument();

    // Verify POST /api/exchange/listings options and headers
    const createCall = fetchMock.mock.calls.find(
      ([u, init]) => u === '/api/exchange/listings' && init?.method === 'POST',
    );
    expect(createCall?.[1]).toMatchObject({
      method: 'POST',
      credentials: 'omit',
      cache: 'no-store',
    });
    expect(getHeader(createCall?.[1]?.headers, 'Content-Type')).toBe('application/json');

    // owner_token must NEVER be stored in localStorage or sessionStorage
    expect(localStorage.length).toBe(0);
    expect(sessionStorage.length).toBe(0);

    // Root CA fingerprint and Step 2/Step 3 PanelSection signals are rendered
    expect(screen.getByText('sha256:1122334455667788')).toBeInTheDocument();
    const step2 = screen.getByRole('region', { name: /Step 2/ });
    expect(within(step2).getByText(/Key TTL:/)).toBeInTheDocument();
    const step3 = screen.getByRole('region', { name: /Step 3/ });
    expect(within(step3).getByText('Waiting for Operator')).toBeInTheDocument();

    // Release link uses rel="noopener noreferrer"
    const releaseLink = within(step2).getByRole('link', { name: /github\.com\/zerotrustdata\/ztd\/releases/i });
    expect(releaseLink).toHaveAttribute('rel', 'noopener noreferrer');

    // First Regenerate sends X-Exchange-Owner-Token
    fireEvent.click(screen.getByRole('button', { name: 'Regenerate Link Key' }));
    expect(await screen.findByText(/--link-key ztd_dlk_second/)).toBeInTheDocument();

    // Second Regenerate STILL sends preserved X-Exchange-Owner-Token even though first regen omitted it
    fireEvent.click(screen.getByRole('button', { name: 'Regenerate Link Key' }));
    expect(await screen.findByText(/--link-key ztd_dlk_third/)).toBeInTheDocument();

    const regenCalls = fetchMock.mock.calls.filter(
      ([u, init]) => u === '/api/exchange/listings/listing-new-42/link-key' && init?.method === 'POST',
    );
    expect(regenCalls).toHaveLength(2);
    for (const [, init] of regenCalls) {
      expect(init).toMatchObject({ credentials: 'omit', cache: 'no-store' });
      expect(getHeader(init?.headers, 'X-Exchange-Owner-Token')).toBe('tok-ephemeral-xyz');
    }
  });

  it('prevents non-inference online operators from being selected for Playground chat', async () => {
    const observerOnly = makeOperatorEntry({
      id: 'listing-observer',
      name: 'Witness Observer Node',
      capabilities: ['observer', 'provenance'],
      state: 'online',
      operator: {
        operator_id: 'op-observer',
        operator_session_id: 'sess-obs',
        hostname: 'obs-host',
        status: 'online',
        capabilities: ['observer', 'provenance'],
        hardware: {
          os: 'linux',
          arch: 'amd64',
          cpu_count: 2,
          memory_mb: 4096,
          cpu_percent: 1.0,
          memory_used_mb: 512,
        },
      },
    });

    expect(isChatEligible(observerOnly)).toBe(false);

    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      jsonResponse(makeOperatorsPayload({ listings: [observerOnly] })),
    );

    render(<JoinView />);
    fireEvent.click(await screen.findByRole('tab', { name: 'Operators & Playground (1 online)' }));

    expect(await screen.findByText('Witness Observer Node')).toBeInTheDocument();
    const cardButton = screen.getByRole('button', { name: 'No inference capability' });
    expect(cardButton).toBeDisabled();
    expect(cardButton).toHaveAttribute('aria-pressed', 'false');

    // Playground must NOT render chat form or select the observer-only entry
    expect(screen.queryByLabelText('Prompt')).not.toBeInTheDocument();
    const playgroundSection = screen.getByRole('region', { name: 'Governed Inference Playground' });
    expect(within(playgroundSection).getByText(/inference-capable Operator/i)).toBeInTheDocument();
  });

  it('sends multi-turn chat, filters empty assistant replies from wire history, and rolls back failed turns', async () => {
    let chatCallNum = 0;
    const chatBodies: { listing_id: string; messages: { role: string; content: string }[] }[] = [];

    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (url === '/api/exchange/listings') {
        return jsonResponse(makeOperatorsPayload());
      }
      if (url === '/api/exchange/chat' && init?.method === 'POST') {
        chatCallNum += 1;
        chatBodies.push(JSON.parse(String(init.body)));

        if (chatCallNum === 1) {
          // Turn 1: normal reply
          return jsonResponse({
            listing_id: 'listing-demo-1',
            model: 'SmolLM2-135M-Instruct-Q4_K_M',
            content: 'Hello from Gateway!',
            finish_reason: 'stop',
            usage: { prompt_tokens: 10, completion_tokens: 4, total_tokens: 14 },
            latency_ms: 120,
            receipt: {
              transaction_id: 'tx-1',
              operator_id: 'op-demo-1',
              operator_session_id: 'sess-demo-1',
              output_hash: 'hash-1',
              verified: true,
            },
          });
        }
        if (chatCallNum === 2) {
          // Turn 2: whitespace-only assistant reply (must be filtered out on turn 3)
          return jsonResponse({
            listing_id: 'listing-demo-1',
            model: 'SmolLM2-135M-Instruct-Q4_K_M',
            content: '   ',
            finish_reason: 'stop',
            usage: { prompt_tokens: 12, completion_tokens: 0, total_tokens: 12 },
            latency_ms: 95,
            receipt: {
              transaction_id: 'tx-2',
              operator_id: 'op-demo-1',
              operator_session_id: 'sess-demo-1',
              output_hash: 'hash-2',
              verified: true,
            },
          });
        }
        if (chatCallNum === 3) {
          // Turn 3: succeeds after empty assistant turn
          return jsonResponse({
            listing_id: 'listing-demo-1',
            model: 'SmolLM2-135M-Instruct-Q4_K_M',
            content: 'Third turn reply.',
            finish_reason: 'stop',
            usage: { prompt_tokens: 18, completion_tokens: 3, total_tokens: 21 },
            latency_ms: 110,
            receipt: {
              transaction_id: 'tx-3',
              operator_id: 'op-demo-1',
              operator_session_id: 'sess-demo-1',
              output_hash: 'hash-3',
              verified: true,
            },
          });
        }
        // Turn 4: fails with 502 error
        return jsonResponse({ error: 'Operator temporarily busy' }, 502);
      }
      return jsonResponse({ error: 'Not found' }, 404);
    });

    render(<JoinView />);
    fireEvent.click(await screen.findByRole('tab', { name: 'Operators & Playground (1 online)' }));
    expect(await screen.findByRole('heading', { level: 3, name: 'Daytona SmolLM2 CPU' })).toBeInTheDocument();

    const promptInput = screen.getByLabelText('Prompt');
    const sendBtn = screen.getByRole('button', { name: 'Send' });

    // Turn 1
    fireEvent.change(promptInput, { target: { value: 'First question' } });
    fireEvent.click(sendBtn);
    expect(await screen.findByText('Hello from Gateway!')).toBeInTheDocument();
    expect(screen.getByText('Verified L5 ML-DSA-65 Receipt')).toBeInTheDocument();

    // Turn 2 (empty assistant reply)
    fireEvent.change(promptInput, { target: { value: 'Second question' } });
    fireEvent.click(sendBtn);
    expect(await screen.findByText('tx-2')).toBeInTheDocument();

    // Turn 3 — verify empty assistant reply was filtered out of wireMessages
    fireEvent.change(promptInput, { target: { value: 'Third question' } });
    fireEvent.click(sendBtn);
    expect(await screen.findByText('Third turn reply.')).toBeInTheDocument();

    expect(chatBodies[2]?.messages).toEqual([
      { role: 'system', content: 'Be clear and concise.' },
      { role: 'user', content: 'First question' },
      { role: 'assistant', content: 'Hello from Gateway!' },
      { role: 'user', content: 'Second question' },
      { role: 'user', content: 'Third question' },
    ]);

    // Turn 4 — fails: rolls back failed user turn and restores prompt
    fireEvent.change(promptInput, { target: { value: 'Will fail prompt' } });
    fireEvent.click(sendBtn);

    expect(await screen.findByRole('alert')).toHaveTextContent('Operator temporarily busy');
    expect(screen.queryByText('Will fail prompt')).not.toBeInTheDocument();
    expect(promptInput).toHaveValue('Will fail prompt');

    const chatCalls = fetchMock.mock.calls.filter(([u]) => u === '/api/exchange/chat');
    for (const [, init] of chatCalls) {
      expect(init).toMatchObject({ credentials: 'omit', cache: 'no-store' });
    }
  });

  it('supports WAI-ARIA tab keyboard navigation, Step 3 enrollment state transitions, and role="status" copy feedback', async () => {
    vi.useFakeTimers();

    const entryId = 'listing-states';
    let pollStep = 0;
    let currentEntry: JoinOperatorEntry | null = null;
    const states: JoinOperatorEntry[] = [
      makeOperatorEntry({
        id: entryId,
        name: 'State Tracker Node',
        state: 'pending_approval',
        operator: undefined,
        pending: {
          request_id: 'req-99',
          hostname: 'gpu-box-01',
          capabilities: ['inference'],
          expires_at: new Date(Date.now() + 300_000).toISOString(),
          approve_command: 'ztd auth enroll approve req-99 --yes',
        },
      }),
      makeOperatorEntry({ id: entryId, name: 'State Tracker Node', state: 'stale', operator: undefined }),
      makeOperatorEntry({ id: entryId, name: 'State Tracker Node', state: 'offline', operator: undefined }),
      makeOperatorEntry({ id: entryId, name: 'State Tracker Node', state: 'stopped', operator: undefined }),
      makeOperatorEntry({ id: entryId, name: 'State Tracker Node', state: 'online' }),
    ];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (url === '/api/exchange/listings' && (!init?.method || init.method === 'GET')) {
        return jsonResponse(makeOperatorsPayload({ listings: currentEntry ? [currentEntry] : [] }));
      }
      if (url === '/api/exchange/listings' && init?.method === 'POST') {
        currentEntry = makeOperatorEntry({ id: entryId, name: 'State Tracker Node', state: 'waiting', operator: undefined });
        return jsonResponse(
          makeLinkKeyPayload({
            listing: currentEntry,
          }),
          201,
        );
      }
      if (url === `/api/exchange/listings/${entryId}`) {
        const next = states[Math.min(pollStep, states.length - 1)]!;
        pollStep += 1;
        currentEntry = next;
        return jsonResponse(next);
      }
      return jsonResponse({ error: 'Not found' }, 404);
    });

    // Mock clipboard failure first to verify accessible error feedback
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: vi.fn().mockRejectedValueOnce(new Error('denied')).mockResolvedValue(undefined) },
    });

    render(<JoinView />);
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    const joinTab = screen.getByRole('tab', { name: 'Join Gateway' });
    const operatorsTab = screen.getByRole('tab', { name: /Operators & Playground/i });
    expect(joinTab).toHaveAttribute('aria-controls', 'join-panel-connect');
    expect(operatorsTab).toHaveAttribute('aria-controls', 'join-panel-operators');

    // Keyboard navigation: ArrowRight -> Operators, Home -> Join, End -> Operators, ArrowLeft -> Join
    fireEvent.keyDown(joinTab, { key: 'ArrowRight' });
    expect(operatorsTab).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByRole('tabpanel', { name: /Operators & Playground/i })).toBeInTheDocument();

    fireEvent.keyDown(operatorsTab, { key: 'Home' });
    expect(joinTab).toHaveAttribute('aria-selected', 'true');

    fireEvent.keyDown(joinTab, { key: 'End' });
    expect(operatorsTab).toHaveAttribute('aria-selected', 'true');

    fireEvent.keyDown(operatorsTab, { key: 'ArrowLeft' });
    expect(joinTab).toHaveAttribute('aria-selected', 'true');

    // Mint command
    fireEvent.change(screen.getByPlaceholderText('e.g. my-rtx4090-node'), { target: { value: 'State Tracker Node' } });
    fireEvent.click(screen.getByRole('button', { name: 'Generate Join Command' }));
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    // Clipboard failure shows status message
    fireEvent.click(screen.getByRole('button', { name: 'Copy Command' }));
    await act(async () => {
      await Promise.resolve();
    });
    expect(screen.getByRole('status')).toHaveTextContent(/Clipboard copy failed/i);

    // Clipboard success announces copied
    fireEvent.click(screen.getByRole('button', { name: 'Copy failed' }));
    await act(async () => {
      await Promise.resolve();
    });
    expect(screen.getByRole('status')).toHaveTextContent('Copied to clipboard.');

    // Advance 3s enrollment poll through pending_approval -> stale -> offline -> stopped -> online
    const expectedTexts = [
      /ztd auth enroll approve req-99 --yes/,
      /Heartbeat Stale/i,
      /Operator Offline/i,
      /Operator Stopped/i,
      /Online & Verified!/i,
    ];
    for (const pattern of expectedTexts) {
      await act(async () => {
        await vi.advanceTimersByTimeAsync(3000);
      });
      expect(screen.getByText(pattern)).toBeInTheDocument();
    }

    // Once online, enrollment polling stops
    const callsAfterOnline = pollStep;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(9000);
    });
    expect(pollStep).toBe(callsAfterOnline);

    // Clicking Open in Playground switches to Operators & Playground with the joined Operator selected
    fireEvent.click(screen.getByRole('button', { name: 'Open in Playground →' }));
    expect(operatorsTab).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByRole('heading', { level: 3, name: 'State Tracker Node' })).toBeInTheDocument();
  });

  it('clears chatError when switching to another Playground operator', async () => {
    const first = makeOperatorEntry({ id: 'listing-1', name: 'Alpha Node', model: 'Model-A' });
    const second = makeOperatorEntry({ id: 'listing-2', name: 'Beta Node', model: 'Model-B' });

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (url === '/api/exchange/listings') {
        return jsonResponse(makeOperatorsPayload({ listings: [first, second] }));
      }
      if (url === '/api/exchange/chat' && init?.method === 'POST') {
        return jsonResponse({ error: 'Alpha inference timed out' }, 504);
      }
      return jsonResponse({ error: 'Not found' }, 404);
    });

    render(<JoinView />);
    fireEvent.click(await screen.findByRole('tab', { name: 'Operators & Playground (2 online)' }));
    expect(await screen.findByRole('heading', { level: 3, name: 'Alpha Node' })).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText('Prompt'), { target: { value: 'Trigger error' } });
    fireEvent.click(screen.getByRole('button', { name: 'Send' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('Alpha inference timed out');

    fireEvent.click(screen.getByRole('button', { name: 'Open Playground' }));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('prevents cross-operator Playground error/prompt leakage during in-flight operator switches and only truncates operator IDs over 12 chars', async () => {
    const alpha = makeOperatorEntry({
      id: 'listing-1',
      name: 'Alpha Node',
      model: 'Model-A',
      operator_id: 'op-short-9',
      operator: {
        ...makeOperatorEntry().operator!,
        operator_id: 'op-short-9',
      },
    });
    const beta = makeOperatorEntry({
      id: 'listing-2',
      name: 'Beta Node',
      model: 'Model-B',
      operator_id: 'op-1234567890abcdef',
      operator: {
        ...makeOperatorEntry().operator!,
        operator_id: 'op-1234567890abcdef',
      },
    });

    let rejectAlpha!: (res: Response) => void;
    let resolveAlphaSecond!: (res: Response) => void;
    let chatCall = 0;

    vi.spyOn(globalThis, 'fetch').mockImplementation((input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (url === '/api/exchange/listings') {
        return Promise.resolve(jsonResponse(makeOperatorsPayload({ listings: [alpha, beta] })));
      }
      if (url === '/api/exchange/chat' && init?.method === 'POST') {
        chatCall += 1;
        if (chatCall === 1) {
          return new Promise<Response>((resolve) => {
            rejectAlpha = resolve;
          });
        }
        return new Promise<Response>((resolve) => {
          resolveAlphaSecond = resolve;
        });
      }
      return Promise.resolve(jsonResponse({ error: 'Not found' }, 404));
    });

    render(<JoinView />);
    fireEvent.click(await screen.findByRole('tab', { name: 'Operators & Playground (2 online)' }));
    expect(await screen.findByRole('heading', { level: 3, name: 'Alpha Node' })).toBeInTheDocument();

    // Operator ID truncation: <= 12 chars gets no ellipsis; > 12 chars gets 12 chars + ellipsis.
    expect(screen.getByText('op-short-9')).toBeInTheDocument();
    expect(screen.queryByText('op-short-9…')).not.toBeInTheDocument();
    expect(screen.getByText('op-123456789…')).toBeInTheDocument();

    // Send a prompt on Alpha and switch to Beta while Alpha's request is in-flight.
    fireEvent.change(screen.getByLabelText('Prompt'), { target: { value: 'Alpha slow prompt' } });
    fireEvent.click(screen.getByRole('button', { name: 'Send' }));
    expect(screen.getByLabelText('Prompt')).toBeDisabled();

    fireEvent.click(screen.getByRole('button', { name: 'Open Playground' }));
    expect(screen.getByPlaceholderText('Ask Model-B anything…')).toBeEnabled();

    // Alpha's request fails while Beta is active: Beta must NOT receive Alpha's error or prompt.
    await act(async () => {
      rejectAlpha(jsonResponse({ error: 'Alpha backend error' }, 502));
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(screen.getByLabelText('Prompt')).toHaveValue('');

    // Switch back to Alpha: failed user turn was rolled back cleanly.
    fireEvent.click(screen.getByRole('button', { name: 'Open Playground' }));
    expect(screen.getByPlaceholderText('Ask Model-A anything…')).toBeInTheDocument();
    expect(screen.queryByText('Alpha slow prompt')).not.toBeInTheDocument();

    // Now send on Alpha, switch to Beta, and let Alpha succeed in the background.
    fireEvent.change(screen.getByLabelText('Prompt'), { target: { value: 'Alpha bg prompt' } });
    fireEvent.click(screen.getByRole('button', { name: 'Send' }));
    fireEvent.click(screen.getByRole('button', { name: 'Open Playground' }));
    expect(screen.getByPlaceholderText('Ask Model-B anything…')).toBeEnabled();

    await act(async () => {
      resolveAlphaSecond(
        jsonResponse({
          listing_id: 'listing-1',
          model: 'Model-A',
          content: 'Alpha completed reply',
          finish_reason: 'stop',
          usage: { prompt_tokens: 5, completion_tokens: 3, total_tokens: 8 },
          latency_ms: 80,
          receipt: {
            transaction_id: 'tx-bg',
            operator_id: 'op-short-9',
            operator_session_id: 'sess-demo-1',
            output_hash: 'hash-bg',
            verified: true,
          },
        }),
      );
      await Promise.resolve();
      await Promise.resolve();
    });

    // Beta conversation stays empty; switching back to Alpha displays Alpha's reply.
    expect(screen.queryByText('Alpha completed reply')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Open Playground' }));
    expect(screen.getByText('Alpha completed reply')).toBeInTheDocument();
  });

  it('aborts in-flight fetches and clears timers cleanly on unmount', async () => {
    vi.useFakeTimers();
    const signals: AbortSignal[] = [];

    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation((_input, init) => {
      if (init?.signal) {
        signals.push(init.signal);
      }
      return new Promise<Response>((_resolve, reject) => {
        init?.signal?.addEventListener('abort', () => {
          reject(new DOMException('Aborted', 'AbortError'));
        });
      });
    });

    const { unmount } = render(<JoinView />);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(signals).toHaveLength(1);
    expect(signals[0]?.aborted).toBe(false);

    unmount();

    expect(signals[0]?.aborted).toBe(true);

    // Advancing timers after unmount must not trigger any further fetches
    await act(async () => {
      await vi.advanceTimersByTimeAsync(20_000);
    });
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it('refuses loopback gateway endpoints on public origins while keeping custom and local-dev endpoints', () => {
    expect(isLoopbackOrUnspecifiedHost('127.0.0.1')).toBe(true);
    expect(isLoopbackOrUnspecifiedHost('127.0.0.1:8443')).toBe(true);
    expect(isLoopbackOrUnspecifiedHost('https://127.0.0.1:8443')).toBe(true);
    expect(isLoopbackOrUnspecifiedHost('localhost')).toBe(true);
    expect(isLoopbackOrUnspecifiedHost('[::1]:8443')).toBe(true);
    expect(isLoopbackOrUnspecifiedHost('0.0.0.0')).toBe(true);
    expect(isLoopbackOrUnspecifiedHost('enroll.opendevops.ai')).toBe(false);

    expect(resolveGatewayEndpoint('127.0.0.1', 'opendevops.ai')).toBe('enroll.opendevops.ai');
    expect(resolveGatewayEndpoint('127.0.0.1:8443', 'next.opendevops.ai')).toBe('enroll.opendevops.ai');
    expect(resolveGatewayEndpoint('localhost', 'opendevops.ai')).toBe('enroll.opendevops.ai');
    expect(resolveGatewayEndpoint('[::1]:8443', 'opendevops.ai')).toBe('enroll.opendevops.ai');
    expect(resolveGatewayEndpoint('', 'opendevops.ai')).toBe('enroll.opendevops.ai');
    expect(resolveGatewayEndpoint('gw.example.com', 'opendevops.ai')).toBe('gw.example.com');
    expect(resolveGatewayEndpoint('127.0.0.1', 'localhost')).toBe('127.0.0.1');
  });
});
