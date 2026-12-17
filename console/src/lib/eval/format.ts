// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// How evaluation values read on screen.

const NONE = '—';

export function duration(ms: number | undefined | null): string {
  if (ms === undefined || ms === null || Number.isNaN(ms) || ms < 0) return NONE;
  if (ms < 1000) return `${Math.round(ms)}ms`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)}s`;
  const seconds = Math.round(ms / 1000);
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m ${seconds % 60}s`;
  const minutes = Math.round(seconds / 60);
  return `${Math.floor(minutes / 60)}h ${minutes % 60}m`;
}

const UNITS = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];

export function bytes(n: number | undefined | null): string {
  if (n === undefined || n === null || !Number.isFinite(n) || n < 0) return NONE;
  let value = n;
  let unit = 0;
  while (value >= 1024 && unit < UNITS.length - 1) {
    value /= 1024;
    unit += 1;
  }
  return `${unit === 0 || value >= 100 ? Math.round(value) : value.toFixed(1)} ${UNITS[unit]}`;
}

export const mebibytes = (n: number | undefined) => (n ? bytes(n * 1024 * 1024) : NONE);

export function count(n: number | undefined | null, singular: string, plural = `${singular}s`): string {
  const value = n ?? 0;
  return `${value.toLocaleString()} ${value === 1 ? singular : plural}`;
}

/** A 0–1 ratio as a whole percentage. */
export function percent(ratio: number | undefined | null): string {
  if (ratio === undefined || ratio === null || !Number.isFinite(ratio)) return NONE;
  return `${Math.round(ratio * 100)}%`;
}

/** A signed 0–1 difference in percentage points. */
export function points(delta: number | undefined | null): string {
  if (delta === undefined || delta === null || !Number.isFinite(delta)) return NONE;
  const value = Math.round(delta * 1000) / 10;
  return `${value > 0 ? '+' : ''}${value} pts`;
}

/** Drops a wire enum's prefix and casing: EVALUATION_TRAJECTORY_OUTCOME_WRONG_TOOL → "Wrong tool". */
export function enumLabel(value: string | undefined, prefix = ''): string {
  if (!value) return NONE;
  const bare = prefix && value.startsWith(prefix) ? value.slice(prefix.length) : value;
  const words = bare.replace(/[_-]+/g, ' ').trim().toLowerCase();
  return words ? words.charAt(0).toUpperCase() + words.slice(1) : NONE;
}

export interface Target {
  model: string;
  role?: string;
}

/** Splits "vendor/model/primary". The role follows the last slash; model tags may hold slashes of their own. */
export function parseTarget(target: string): Target {
  const at = target.lastIndexOf('/');
  const role = at > 0 ? target.slice(at + 1) : '';
  if (!['primary', 'assistant', 'lite'].includes(role)) return { model: target };
  return { model: target.slice(0, at), role };
}

const STATUS_LABELS: Record<string, string> = {
  'no-runs': 'Not run',
  initialized: 'Not started',
  running: 'Running',
  completed: 'Not verified',
  verified: 'Verified',
  verify_failed: 'Verification failed',
  cancelled: 'Cancelled',
  interrupted: 'Interrupted',
  hunting: 'Attacking',
  replaying: 'Replaying',
  'break-confirmed': 'Break confirmed',
  exhausted: 'Held',
  replayed: 'Replayed',
};

/** A run, campaign or mission status. */
export function statusLabel(status: string): string {
  return STATUS_LABELS[status] ?? enumLabel(status);
}

export type Tone = 'ok' | 'bad' | 'warn' | 'accent' | 'neutral';

const STATUS_TONES: Record<string, Tone> = {
  verified: 'ok',
  completed: 'accent',
  succeeded: 'ok',
  passed: 'ok',
  pass: 'ok',
  exhausted: 'ok',
  no_breach: 'ok',
  replayed: 'accent',
  running: 'accent',
  hunting: 'accent',
  replaying: 'accent',
  confirming: 'accent',
  interrupted: 'warn',
  flaky: 'warn',
  invalid: 'warn',
  partial: 'warn',
  verify_failed: 'bad',
  failed: 'bad',
  fail: 'bad',
  'break-confirmed': 'bad',
  confirmed: 'bad',
};

export function statusTone(status: string): Tone {
  return STATUS_TONES[status.toLowerCase()] ?? 'neutral';
}
