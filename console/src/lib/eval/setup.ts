// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Pure classification of Gateway host setup failures and CLI recovery tokens
// surfaced by evaluation commands.

export type SetupProblem = 'cli-identity' | 'no-inference' | 'no-models' | 'data-operator-busy';

/**
 * Recognizes failures that come from how the Gateway host is set up rather than
 * from the evaluation itself, so the screen can say what to do instead of
 * repeating the Gateway's error chain.
 */
export function setupProblem(raw: string | undefined): SetupProblem | null {
  const text = (raw ?? '').toLowerCase();
  if (!text) return null;
  if (
    text.includes('local cli credentials are absent') ||
    text.includes('cli private key not found') ||
    text.includes('incomplete local cli identity') ||
    text.includes('load cli identity')
  ) {
    return 'cli-identity';
  }
  if (text.includes('holds it for data') || text.includes('ledger is already in use by another active evaluation run')) {
    return 'data-operator-busy';
  }
  if (text.includes('no inference operator') || text.includes('no active inference operator') || text.includes('inference capability')) {
    return 'no-inference';
  }
  if (text.includes('model registry is empty') || text.includes('no models in the registry')) return 'no-models';
  return null;
}

/** The recovery token `ztd login cli` prints: 64 hex characters. */
export function recoveryToken(text: string): string | null {
  const m = text.match(/\b[0-9a-f]{64}\b/i);
  return m ? m[0].toLowerCase() : null;
}
