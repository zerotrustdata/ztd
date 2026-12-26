// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// What runs and their cases add up to: progress, pass rates and the results
// matrix.

import { parseTarget } from './format';
import type { Run, RunCase, RunStatus } from './model';

export interface Progress {
  done: number;
  total: number;
  /** 0–100. */
  percent: number;
}

export function runProgress(run: Pick<Run, 'terminal' | 'stopped' | 'expected_assignments'>): Progress {
  const done = run.terminal + run.stopped;
  const total = run.expected_assignments;
  return { done, total, percent: total > 0 ? Math.min(100, Math.round((done / total) * 100)) : 0 };
}

const UNFINISHED: ReadonlySet<RunStatus> = new Set(['initialized', 'interrupted']);

export const isRunning = (run: Pick<Run, 'status'>) => run.status === 'running';
/** The run stopped before every case finished and can be picked up again. */
export const canContinue = (run: Pick<Run, 'status'>) => UNFINISHED.has(run.status);
export const canVerify = (run: Pick<Run, 'status'>) => run.status === 'completed' || run.status === 'verify_failed';

/** Unarchived runs the user has to do something about. */
export function needsAttention(runs: readonly Run[]): Run[] {
  return runs.filter((r) => !r.archived && (r.status === 'verify_failed' || r.status === 'interrupted'));
}

export type CaseResult = 'pass' | 'fail' | 'unscored' | 'running' | 'queued';

const ACTIVE_LIFECYCLES: Record<string, CaseResult> = { queued: 'queued', running: 'running' };

/** A finished case without a pass or fail verdict counts as unscored, never as a failure. */
export function caseResult(c: Pick<RunCase, 'lifecycle' | 'verdict'>): CaseResult {
  const active = ACTIVE_LIFECYCLES[c.lifecycle.toLowerCase()];
  if (active) return active;
  const verdict = c.verdict?.toLowerCase();
  return verdict === 'pass' || verdict === 'fail' ? verdict : 'unscored';
}

export interface Tally extends Record<CaseResult, number> {
  total: number;
  /** Passed over scored cases, or undefined before any case is scored. */
  passRate?: number;
}

export function tally(cases: readonly RunCase[]): Tally {
  const t: Tally = { pass: 0, fail: 0, unscored: 0, running: 0, queued: 0, total: cases.length };
  for (const c of cases) t[caseResult(c)] += 1;
  const scored = t.pass + t.fail;
  if (scored > 0) t.passRate = t.pass / scored;
  return t;
}

export interface MatrixRow {
  scenario: string;
  /** One entry per matrix target, in order; empty where the target was not run on the scenario. */
  cells: RunCase[][];
}

export interface Matrix {
  targets: { target: string; tally: Tally }[];
  rows: MatrixRow[];
}

/** Scenarios against targets. Scenarios with the most failures come first. */
export function resultsMatrix(cases: readonly RunCase[]): Matrix {
  const byTarget = new Map<string, RunCase[]>();
  const byScenario = new Map<string, Map<string, RunCase[]>>();
  for (const c of cases) {
    push(byTarget, c.target, c);
    let row = byScenario.get(c.scenario_id);
    if (!row) byScenario.set(c.scenario_id, (row = new Map()));
    push(row, c.target, c);
  }
  const targets = [...byTarget.keys()].sort();
  const failures = (row: MatrixRow) => row.cells.flat().filter((c) => caseResult(c) === 'fail').length;
  const rows = [...byScenario].map(([scenario, cells]): MatrixRow => ({
    scenario,
    cells: targets.map((t) => (cells.get(t) ?? []).sort((a, b) => a.repetition - b.repetition)),
  }));
  rows.sort((a, b) => failures(b) - failures(a) || a.scenario.localeCompare(b.scenario));
  return { targets: targets.map((target) => ({ target, tally: tally(byTarget.get(target) ?? []) })), rows };
}

const ROLE_ORDER = ['primary', 'assistant', 'lite'];

/** Orders matrix target columns by model, then by role as campaigns name them: primary, assistant, lite. */
export function orderMatrixByRole(m: Matrix): Matrix {
  const rank = (target: string) => {
    const { model, role } = parseTarget(target);
    const r = role ? ROLE_ORDER.indexOf(role) : -1;
    return [model, r < 0 ? ROLE_ORDER.length : r] as const;
  };
  const order = m.targets
    .map((t, i) => ({ i, k: rank(t.target) }))
    .sort((a, b) => a.k[0].localeCompare(b.k[0]) || a.k[1] - b.k[1])
    .map((x) => x.i);
  return {
    targets: order.map((i) => m.targets[i]!),
    rows: m.rows.map((row) => ({ ...row, cells: order.map((i) => row.cells[i]!) })),
  };
}

function push<K, V>(map: Map<K, V[]>, key: K, value: V): void {
  const held = map.get(key);
  if (held) held.push(value);
  else map.set(key, [value]);
}

/** Changes whenever anything a run page shows about a run changes. */
export function runSignature(r: Run): string {
  return [r.status, r.queued, r.running, r.terminal, r.stopped, r.archived].join('|');
}

/** Replaces rows by key, puts new ones first and keeps the others. */
export function mergeRows<T>(rows: readonly T[], updates: readonly T[], key: (row: T) => string): readonly T[] {
  if (updates.length === 0) return rows;
  const incoming = new Map(updates.map((u) => [key(u), u]));
  const merged = rows.map((r) => {
    const next = incoming.get(key(r));
    if (next) incoming.delete(key(r));
    return next ?? r;
  });
  return [...incoming.values(), ...merged];
}
