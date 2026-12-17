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
});
