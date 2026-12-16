// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// Pure evaluation management helpers (INV-CONSOLE-DEV-02).

import type {
  EvalCommandCatalog,
  EvalCommandSpec,
  EvalFlagInput,
  EvalFlagSpec,
  EvalInlineFile,
  EvalRunRow,
} from './evalTypes';

export interface PositionalArgSlot {
  name: string;
  required: boolean;
  variadic: boolean;
}

/**
 * Extracts positional argument slots from a Cobra `Use` string, e.g.:
 *   "create <campaign> [model-selector]" -> [{name: "campaign", required: true, variadic: false}, ...]
 *   "trace <run> [assignment...]"        -> [{name: "run", ...}, {name: "assignment", required: false, variadic: true}]
 */
export function parsePositionalArgs(use: string): PositionalArgSlot[] {
  const tokens = use.trim().split(/\s+/).slice(1);
  const slots: PositionalArgSlot[] = [];
  for (const raw of tokens) {
    if (raw === '[flags]') continue;
    const reqMatch = /^<([^>]+)>$/.exec(raw);
    if (reqMatch?.[1]) {
      const inner = reqMatch[1];
      const variadic = inner.endsWith('...');
      slots.push({ name: variadic ? inner.slice(0, -3) : inner, required: true, variadic });
      continue;
    }
    const optMatch = /^\[([^\]]+)\]$/.exec(raw);
    if (optMatch?.[1]) {
      let inner = optMatch[1];
      // Handle forms like "[<run>]" or "[<target-model>]" or "[file.jsonl...]"
      const variadic = inner.endsWith('...');
      if (variadic) inner = inner.slice(0, -3);
      inner = inner.replace(/^<|>$/g, '');
      if (inner.endsWith('...')) inner = inner.slice(0, -3);
      slots.push({ name: inner, required: false, variadic });
    }
  }
  return slots;
}

export type FlagFormState = Record<string, string | boolean | string[]>;

/** Converts UI flag form state into strictly typed EvalFlagInput[] omitting untouched defaults. */
export function buildFlagInputs(
  flags: readonly EvalFlagSpec[] | undefined,
  state: FlagFormState,
): EvalFlagInput[] {
  if (!flags || flags.length === 0) return [];
  const out: EvalFlagInput[] = [];
  for (const spec of flags) {
    const val = state[spec.name];
    if (val === undefined) continue;
    if (spec.type === 'bool') {
      if (typeof val !== 'boolean') continue;
      const defaultBool = spec.default === 'true';
      if (val === defaultBool) continue;
      out.push({ name: spec.name, bool: val });
      continue;
    }
    if (spec.type === 'strings' || spec.type === 'ints') {
      const list = Array.isArray(val)
        ? val.map((v) => v.trim()).filter(Boolean)
        : String(val)
            .split(/\r?\n|,/)
            .map((v) => v.trim())
            .filter(Boolean);
      if (list.length === 0) continue;
      out.push({ name: spec.name, values: list });
      continue;
    }
    const str = String(val).trim();
    if (!str) continue;
    if (spec.default !== undefined && spec.default !== '' && str === spec.default) continue;
    out.push({ name: spec.name, value: str });
  }
  return out;
}

function shellQuote(arg: string): string {
  if (/^[a-zA-Z0-9._/:=@+-]+$/.test(arg)) return arg;
  return `'${arg.replace(/'/g, "'\\''")}'`;
}

/** Builds a readable `ztd eval ...` CLI preview for display in the console. */
export function formatCliPreview(
  spec: EvalCommandSpec,
  args: readonly string[],
  flags: readonly EvalFlagInput[],
  jsonOutput: boolean,
  inlineFiles: readonly EvalInlineFile[] = [],
): string {
  const parts = ['ztd', 'eval', ...spec.path];
  if (jsonOutput && spec.json_supported) parts.push('--json');

  const inlineByFlag = new Map<string, string>();
  const inlineByArg = new Map<number, string>();
  for (const f of inlineFiles) {
    if (f.target.startsWith('flag:')) inlineByFlag.set(f.target.slice(5), f.name || '<inline>');
    else if (f.target.startsWith('arg:')) {
      const idx = Number.parseInt(f.target.slice(4), 10);
      if (!Number.isNaN(idx)) inlineByArg.set(idx, f.name || '<inline>');
    }
  }

  for (const f of flags) {
    if (inlineByFlag.has(f.name)) continue;
    if (f.bool !== undefined) {
      parts.push(f.bool ? `--${f.name}` : `--${f.name}=false`);
    } else if (f.values && f.values.length > 0) {
      for (const v of f.values) parts.push(`--${f.name}`, shellQuote(v));
    } else if (f.value !== undefined && f.value !== '') {
      parts.push(`--${f.name}`, shellQuote(f.value));
    }
  }

  for (const [flagName, fileName] of inlineByFlag.entries()) {
    parts.push(`--${flagName}`, shellQuote(fileName));
  }

  const finalArgs = [...args];
  for (const [idx, fileName] of inlineByArg.entries()) {
    while (finalArgs.length <= idx) finalArgs.push('');
    finalArgs[idx] = fileName;
  }
  for (const a of finalArgs) {
    const t = a.trim();
    if (t) parts.push(shellQuote(t));
  }
  return parts.join(' ');
}

export interface ParsedTable {
  headers: string[];
  rows: Record<string, string>[];
}

/**
 * Parses Go `text/tabwriter` whitespace-aligned tabular stdout (e.g. `missions list`
 * or `missions techniques`) into headers and keyed row objects.
 */
export function parseTableOutput(stdout: string | undefined): ParsedTable {
  if (!stdout) return { headers: [], rows: [] };
  const lines = stdout
    .split(/\r?\n/)
    .map((l) => l.trimEnd())
    .filter((l) => l.trim().length > 0);
  if (lines.length < 2) return { headers: [], rows: [] };

  const headerLine = lines[0] ?? '';
  const headers = headerLine
    .trim()
    .split(/\s{2,}|\t+/)
    .map((h) => h.trim())
    .filter(Boolean);
  if (headers.length < 2) return { headers: [], rows: [] };

  const rows: Record<string, string>[] = [];
  for (let i = 1; i < lines.length; i++) {
    const line = (lines[i] ?? '').trim();
    if (!line || /^[-=+\s]+$/.test(line)) continue;
    const cols = line.split(/\s{2,}|\t+/).map((c) => c.trim());
    const row: Record<string, string> = {};
    headers.forEach((h, idx) => {
      row[h] = cols[idx] ?? '';
    });
    rows.push(row);
  }
  return { headers, rows };
}

export function findCommand(catalog: EvalCommandCatalog | null, key: string): EvalCommandSpec | undefined {
  if (!catalog) return undefined;
  for (const g of catalog.groups) {
    const match = g.commands.find((c) => c.key === key);
    if (match) return match;
  }
  return undefined;
}

export function filterCommands(
  catalog: EvalCommandCatalog | null,
  query: string,
  groupFilter: string,
): EvalCommandSpec[] {
  if (!catalog) return [];
  const q = query.trim().toLowerCase();
  const out: EvalCommandSpec[] = [];
  for (const g of catalog.groups) {
    if (groupFilter && groupFilter !== 'all' && g.name !== groupFilter) continue;
    for (const c of g.commands) {
      if (!q) {
        out.push(c);
        continue;
      }
      const haystack = `${c.key} ${c.short} ${c.use} ${(c.flags ?? []).map((f) => f.name).join(' ')}`.toLowerCase();
      if (haystack.includes(q)) out.push(c);
    }
  }
  return out;
}

export function formatDurationMS(ms: number | undefined): string {
  if (ms === undefined || Number.isNaN(ms) || ms < 0) return '—';
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const secs = ms / 1000;
  if (secs < 60) return `${secs.toFixed(1)}s`;
  const mins = Math.floor(secs / 60);
  const remSecs = Math.round(secs % 60);
  if (mins < 60) return `${mins}m ${remSecs}s`;
  const hours = Math.floor(mins / 60);
  const remMins = mins % 60;
  return `${hours}h ${remMins}m`;
}

export function formatJSONPretty(value: unknown): string {
  if (value === undefined) return '';
  if (typeof value === 'string') return value;
  try {
    return JSON.stringify(value, null, 2);
  } catch {
    return String(value);
  }
}

export function summarizeRunProgress(run: EvalRunRow): { done: number; total: number; percent: number } {
  const total = Math.max(0, run.expected_assignments || 0);
  const done = Math.max(0, (run.terminal || 0) + (run.stopped || 0));
  const percent = total > 0 ? Math.min(100, Math.round((done / total) * 100)) : 0;
  return { done, total, percent };
}
