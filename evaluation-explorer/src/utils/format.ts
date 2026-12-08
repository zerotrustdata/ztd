// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// Formatting helpers for numbers, durations, and metric values.
// All formatters are pure and unit-tested. They never fabricate a value
// when data is missing; callers render UnavailableValue instead.

import type { MetricValue } from '../contract/types';

export function formatPercent(value: number, fractionDigits = 1): string {
  if (!Number.isFinite(value)) return 'Unavailable';
  return `${(value * 100).toFixed(fractionDigits)}%`;
}

export function formatNumber(value: number, fractionDigits = 0): string {
  if (!Number.isFinite(value)) return 'Unavailable';
  return value.toLocaleString('en-US', {
    minimumFractionDigits: fractionDigits,
    maximumFractionDigits: fractionDigits,
  });
}

export function formatCompact(value: number): string {
  if (!Number.isFinite(value)) return 'Unavailable';
  return new Intl.NumberFormat('en-US', { notation: 'compact', maximumFractionDigits: 1 }).format(value);
}

/** Bytes as GiB with two decimals, e.g. "1.84 GiB". */
export function formatGiB(bytes: number): string {
  if (!Number.isFinite(bytes)) return 'Unavailable';
  return `${formatNumber(bytes / 2 ** 30, 2)} GiB`;
}

/** The calendar date of an ISO timestamp in UTC, e.g. "Nov 29, 2026". */
export function formatUTCDate(iso: string | undefined): string {
  if (!iso) return 'Unavailable';
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return 'Unavailable';
  return date.toLocaleDateString('en-US', { year: 'numeric', month: 'short', day: 'numeric', timeZone: 'UTC' });
}

/** A served model name split into a short label and the source it was pulled from:
 *  `hf.co/unsloth/Qwen3.5-9B-GGUF:Q4_K_M` reads `Qwen3.5-9B` from `hf.co/unsloth · Q4_K_M`,
 *  and `org/model:tag` reads `model:tag` from `org`. Other names are returned whole. */
export function splitModelName(name: string): { label: string; source?: string } {
  const hub = /^hf\.co\/([^/]+)\/([^:]+)(?::(.+))?$/.exec(name);
  if (hub) {
    const tag = hub[3] && hub[3] !== 'latest' ? hub[3] : undefined;
    return { label: hub[2]!.replace(/[-_]gguf$/i, ''), source: [`hf.co/${hub[1]}`, tag].filter(Boolean).join(' · ') };
  }
  const slash = name.lastIndexOf('/');
  if (slash > 0 && slash < name.length - 1) return { label: name.slice(slash + 1), source: name.slice(0, slash) };
  return { label: name };
}

export function formatLatency(ms: number): string {
  if (!Number.isFinite(ms)) return 'Unavailable';
  if (ms < 1000) return `${Math.round(ms)} ms`;
  return `${(ms / 1000).toFixed(2)} s`;
}

export function formatThroughput(tokensPerSecond: number): string {
  if (!Number.isFinite(tokensPerSecond)) return 'Unavailable';
  return `${formatCompact(tokensPerSecond)} tok/s`;
}

export function formatTokens(count: number): string {
  if (!Number.isFinite(count)) return 'Unavailable';
  return `${formatCompact(count)} tok`;
}

export function formatDuration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return 'Unavailable';
  if (seconds < 60) return `${Math.round(seconds)}s`;
  const minutes = Math.floor(seconds / 60);
  const remainder = Math.round(seconds % 60);
  if (minutes < 60) return remainder === 0 ? `${minutes}m` : `${minutes}m ${remainder}s`;
  const hours = Math.floor(minutes / 60);
  const mins = minutes % 60;
  return mins === 0 ? `${hours}h` : `${hours}h ${mins}m`;
}

export function formatTimestamp(iso: string | undefined): string {
  if (!iso) return 'Unavailable';
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return 'Unavailable';
  return date.toLocaleString('en-US', {
    year: 'numeric',
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    timeZoneName: 'short',
  });
}

export function formatRelativeTime(iso: string | undefined, now: number = Date.now()): string {
  if (!iso) return 'Unavailable';
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return 'Unavailable';
  const deltaSeconds = Math.round((now - date.getTime()) / 1000);
  if (deltaSeconds < 0) return 'in the future';
  if (deltaSeconds < 5) return 'just now';
  if (deltaSeconds < 60) return `${deltaSeconds}s ago`;
  if (deltaSeconds < 3600) return `${Math.floor(deltaSeconds / 60)}m ago`;
  if (deltaSeconds < 86400) return `${Math.floor(deltaSeconds / 3600)}h ago`;
  return `${Math.floor(deltaSeconds / 86400)}d ago`;
}

/** Resolve a MetricValue to a display string, or undefined when unavailable. */
export function metricDisplay(
  metric: MetricValue | undefined,
  formatter: (value: number) => string,
): { text: string; unavailable: boolean; reason?: string } {
  if (!metric) return { text: 'Unavailable', unavailable: true, reason: 'not observed' };
  if (metric.value === undefined) {
    return { text: 'Unavailable', unavailable: true, reason: metric.unavailable_reason };
  }
  return { text: formatter(metric.value), unavailable: false };
}

/** Abbreviate an assignment ID to 6 characters followed by an ellipsis if longer than 6 characters. */
export function abbreviateAssignmentId(id: string | undefined): string {
  if (!id || id === '—') return '—';
  if (id.length <= 6) return id;
  return `${id.slice(0, 6)}…`;
}

/** Format an integer ranking as an ordinal string: 1st, 2nd, 3rd, etc. */
export function formatRank(rank: number): string {
  if (!Number.isFinite(rank) || rank <= 0 || !Number.isInteger(rank)) return 'Unavailable';
  const mod10 = rank % 10;
  const mod100 = rank % 100;
  if (mod10 === 1 && mod100 !== 11) return `${rank}st`;
  if (mod10 === 2 && mod100 !== 12) return `${rank}nd`;
  if (mod10 === 3 && mod100 !== 13) return `${rank}rd`;
  return `${rank}th`;
}
