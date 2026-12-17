// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// Builds Gateway eval requests. Used by queries.ts and actions.ts only.

import type { EvalCommandRequest, EvalFlagInput, EvalInlineFile } from './gateway';

export type FlagValue = string | number | boolean | readonly (string | number)[] | undefined;

export interface CommandOptions {
  args?: readonly (string | undefined)[];
  flags?: Record<string, FlagValue>;
  files?: readonly EvalInlineFile[];
  stdin?: string;
  timeoutSeconds?: number;
}

/** Encodes one flag, or nothing when the caller left it unset so the Gateway's own default applies. */
function flagInput(name: string, value: FlagValue): EvalFlagInput | null {
  if (value === undefined) return null;
  if (typeof value === 'boolean') return { name, bool: value };
  if (typeof value === 'number') return Number.isFinite(value) ? { name, value: String(value) } : null;
  if (typeof value === 'string') {
    const text = value.trim();
    return text ? { name, value: text } : null;
  }
  const values = value.map((v) => String(v).trim()).filter(Boolean);
  return values.length > 0 ? { name, values } : null;
}

export function command(path: string, opts: CommandOptions = {}): EvalCommandRequest {
  const req: EvalCommandRequest = { command: path.split(' ') };

  const args = (opts.args ?? []).map((a) => (a ?? '').trim());
  while (args.length > 0 && args[args.length - 1] === '') args.pop();
  if (args.length > 0) req.args = args;

  const flags = Object.entries(opts.flags ?? {})
    .map(([name, value]) => flagInput(name, value))
    .filter((f): f is EvalFlagInput => f !== null);
  if (flags.length > 0) req.flags = flags;

  if (opts.files && opts.files.length > 0) req.inline_files = [...opts.files];
  if (opts.stdin !== undefined) req.stdin = opts.stdin;
  if (opts.timeoutSeconds !== undefined) req.timeout_seconds = opts.timeoutSeconds;
  return req;
}

export function commandKey(req: EvalCommandRequest): string {
  return req.command.join(' ');
}
