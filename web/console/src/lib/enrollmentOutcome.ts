// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// What became of an approved platform enrollment. Approving only records the
// decision (state "issuing"); the Gateway then issues the identity when the
// workload collects it, and that can fail. The request's signed receipts
// (GET /api/v1/auth/platform-enrollments/receipts) and the enrolled list
// (GET /api/v1/auth/platform-enrollments/enrolled) say how it ended.

export interface EnrollmentReceipt {
  status?: string;
  resultSummary?: string;
  executedAtUnixMs?: string | number;
  actionType?: string;
}

export interface EnrolledWorkload {
  request_id: string;
  state?: string;
  completed_at?: string;
}

export type EnrollmentOutcome =
  | { state: 'issuing' }
  | { state: 'enrolled'; completedAt?: string }
  | { state: 'failed'; reason: string; attempts: number };

const FAILED = 'EXECUTION_STATUS_FAILED';

/** Turns a receipt summary ("failed: platform enrollment: issue <id>: organization_id required") into its reason. */
export function receiptReason(summary: string | undefined, requestId: string): string {
  let text = (summary ?? '').trim().replace(/^failed:\s*/i, '');
  text = text.replace(new RegExp(`platform enrollment:\\s*issue\\s+${requestId.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}:\\s*`, 'i'), '');
  return text || 'The Gateway did not say why.';
}

export function enrollmentOutcome(
  requestId: string,
  receipts: readonly EnrollmentReceipt[],
  enrolled: readonly EnrolledWorkload[],
): EnrollmentOutcome {
  const done = enrolled.find((e) => e.request_id === requestId && (e.state ?? 'completed') === 'completed');
  if (done) return { state: 'enrolled', completedAt: done.completed_at };
  const failed = receipts.filter((r) => r.status === FAILED);
  if (failed.length === 0) return { state: 'issuing' };
  const latest = [...failed].sort((a, b) => (Number(b.executedAtUnixMs) || 0) - (Number(a.executedAtUnixMs) || 0))[0]!;
  return { state: 'failed', reason: receiptReason(latest.resultSummary, requestId), attempts: failed.length };
}
