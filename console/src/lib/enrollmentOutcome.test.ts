// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { enrollmentOutcome, receiptReason } from './enrollmentOutcome';

const ID = '6a8057eb-3adc-4fe1-9d2d-cd3511166597';

// Receipts as the Gateway signed them when issuance failed for a first owner
// created in the browser (no organization on the user).
const created = { status: 'EXECUTION_STATUS_COMPLETED', resultSummary: `platform enrollment create request_id=${ID}`, executedAtUnixMs: '1' };
const decided = { status: 'EXECUTION_STATUS_COMPLETED', resultSummary: 'platform enrollment decide count=1 decision=approve', executedAtUnixMs: '2' };
const failed = (ms: number, why = 'organization_id required') => ({
  status: 'EXECUTION_STATUS_FAILED',
  resultSummary: `failed: platform enrollment: issue ${ID}: ${why}`,
  executedAtUnixMs: String(ms),
});

describe('enrollmentOutcome', () => {
  it('is still issuing after the decision alone', () => {
    expect(enrollmentOutcome(ID, [created, decided], [])).toEqual({ state: 'issuing' });
  });

  it('reports the newest issuance failure and how many there were', () => {
    expect(enrollmentOutcome(ID, [created, decided, failed(3, 'older'), failed(5)], [])).toEqual({
      state: 'failed',
      reason: 'organization_id required',
      attempts: 2,
    });
  });

  it('is enrolled once the request completes, even after failed attempts', () => {
    const enrolled = [{ request_id: ID, state: 'completed', completed_at: '2026-12-26T16:00:00Z' }];
    expect(enrollmentOutcome(ID, [created, failed(3)], enrolled)).toEqual({ state: 'enrolled', completedAt: '2026-12-26T16:00:00Z' });
    expect(enrollmentOutcome(ID, [], [{ request_id: 'other', state: 'completed' }])).toEqual({ state: 'issuing' });
  });

  it('keeps an unrecognized summary as it is', () => {
    expect(receiptReason('vault sealed', ID)).toBe('vault sealed');
    expect(receiptReason('', ID)).toBe('The Gateway did not say why.');
  });
});
