// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { afterEach, describe, expect, it, vi } from 'vitest';
import { setApiBaseUrl } from '../lib/api';
import { createZtdClient } from './client';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('createZtdClient', () => {
  afterEach(() => {
    setApiBaseUrl('');
    vi.restoreAllMocks();
  });

  it('defaults to same-origin paths and rejects invalid baseUrl values', () => {
    const client = createZtdClient();
    expect(client.baseUrl).toBe('');

    expect(() => createZtdClient({ baseUrl: 'javascript:alert(1)' })).toThrow(/https or http/);
    expect(() => createZtdClient({ baseUrl: 'https://user:pass@localhost:8443' })).toThrow(/credentials/);
    expect(() => createZtdClient({ baseUrl: 'not-a-url' })).toThrow(/Invalid ztd Gateway baseUrl/);
  });

  it('calls Gateway audit, operator, and approval routes with credentials included', async () => {
    const calls: Array<{ url: string; init?: RequestInit }> = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      calls.push({ url, init });
      if (url.endsWith('/api/v1/operators')) return jsonResponse({ operators: [{ operator_id: 'embedded-operator', status: 'active' }] });
      if (url.endsWith('/api/v1/approvals')) {
        return jsonResponse({ transactions: [{ transaction_hash: 'tx-1', tool_name: 'run_shell_command' }] });
      }
      if (url.includes('/api/v1/audit/verify')) return jsonResponse({ valid: true, head_seq: 7 });
      if (url.endsWith('/api/v1/users/me')) return jsonResponse({ error: 'unauthorized' }, 401);
      return jsonResponse({});
    });

    const client = createZtdClient({ baseUrl: 'https://localhost:8443/' });
    expect(client.baseUrl).toBe('https://localhost:8443');

    expect(await client.me()).toBeNull();
    const ops = await client.operators();
    expect(ops).toHaveLength(1);
    expect(await client.approvals()).toEqual([{ transaction_hash: 'tx-1', tool_name: 'run_shell_command' }]);
    const verify = await client.auditVerify(0);
    expect(verify.valid).toBe(true);

    expect(calls.map((c) => c.url)).toEqual([
      'https://localhost:8443/api/v1/users/me',
      'https://localhost:8443/api/v1/operators',
      'https://localhost:8443/api/v1/approvals',
      'https://localhost:8443/api/v1/audit/verify?from_seq=0',
    ]);
    for (const c of calls) {
      expect(c.init?.credentials).toBe('include');
    }
  });

  it('isolates baseUrl per client instance without clobbering sibling clients', async () => {
    const urls: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      urls.push(typeof input === 'string' ? input : input.toString());
      return jsonResponse({ ok: true });
    });

    const a = createZtdClient({ baseUrl: 'https://gw-a.example:8443/' });
    const b = createZtdClient({ baseUrl: 'https://gw-b.example:9443' });
    const sameOrigin = createZtdClient();

    await a.health();
    await b.bootstrapStatus();
    await sameOrigin.auditSummary();

    expect(urls).toEqual([
      'https://gw-a.example:8443/api/v1/health',
      'https://gw-b.example:9443/api/v1/auth/bootstrap/status',
      '/api/v1/audit/summary',
    ]);
  });

  it('encodes audit query params, consensus votes tx_id, operator bindings, deny, logout, and session 401', async () => {
    const requests: Array<{ url: string; method: string; body?: string }> = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      requests.push({
        url,
        method: init?.method ?? 'GET',
        body: typeof init?.body === 'string' ? init.body : undefined,
      });
      if (url.endsWith('/api/v1/auth/sessions/me')) {
        return jsonResponse({ error: 'unauthorized' }, 401);
      }
      return jsonResponse({ ok: true });
    });

    const client = createZtdClient({ baseUrl: 'https://localhost:8443' });

    expect(await client.session()).toBeNull();
    await client.bindOperators(['op-1', 'op-2']);
    await client.unbindOperators(['op-1']);
    await client.deny('tx-deny-1');
    await client.auditEvents({ limit: 10, offset: 5, operatorSessionId: 'sess-1', actingAppId: 'app-1' });
    await client.auditConsensusVotes('tx/with space');
    await expect(client.auditConsensusVotes('   ')).rejects.toThrow(/txId is required/);
    await client.logout();

    expect(requests).toEqual([
      { url: 'https://localhost:8443/api/v1/auth/sessions/me', method: 'GET', body: undefined },
      { url: 'https://localhost:8443/api/v1/operators/bind', method: 'POST', body: JSON.stringify({ operator_ids: ['op-1', 'op-2'] }) },
      { url: 'https://localhost:8443/api/v1/operators/unbind', method: 'POST', body: JSON.stringify({ operator_ids: ['op-1'] }) },
      { url: 'https://localhost:8443/api/v1/approvals/respond', method: 'POST', body: JSON.stringify({ approval_id: 'tx-deny-1', approved: false }) },
      {
        url: 'https://localhost:8443/api/v1/audit/events?limit=10&offset=5&operator_session_id=sess-1&acting_app_id=app-1',
        method: 'GET',
        body: undefined,
      },
      { url: 'https://localhost:8443/api/v1/audit/consensus-votes?tx_id=tx%2Fwith%20space', method: 'GET', body: undefined },
      { url: 'https://localhost:8443/api/v1/auth/logout', method: 'POST', body: JSON.stringify({}) },
    ]);
  });

  it('isolates throwing onUnauthorized listeners so remaining listeners still run', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({ error: 'expired' }, 401));
    const client = createZtdClient();
    const second = vi.fn();
    const unsub1 = client.onUnauthorized(() => {
      throw new Error('listener boom');
    });
    const unsub2 = client.onUnauthorized(second);
    try {
      await expect(client.operators()).rejects.toThrow();
      expect(second).toHaveBeenCalledTimes(1);
    } finally {
      unsub1();
      unsub2();
    }
  });
});
