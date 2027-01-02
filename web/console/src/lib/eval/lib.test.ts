// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it, vi } from 'vitest';
import { writeMission, exportBundle, importBundle } from './actions';
import { readableError, toActivity } from './activity';
import { parseEvaluationsChange } from './changes';
import { command } from './command';
import { bytes, count, duration, enumLabel, parseTarget, percent, points, statusLabel, statusTone } from './format';
import type { EvalTaskSummary } from './gateway';
import type { Run, RunCase } from './model';
import { runsQuery, suitesQuery, transcriptQuery, type EvalQuery } from './queries';
import { QueryCache } from './queryCache';
import { caseResult, mergeRows, needsAttention, orderMatrixByRole, resultsMatrix, runProgress, tally } from './results';
import { evalSearch, EVAL_PAGES, EVAL_SECTIONS, parseEvalRoute, sectionOf } from './route';
import { recoveryToken, setupProblem } from './setup';

const run = (over: Partial<Run> = {}): Run => ({
  run_id: 'r1',
  campaign_id: 'c1',
  status: 'running',
  lane: 'model-role',
  expected_assignments: 10,
  queued: 4,
  running: 1,
  terminal: 5,
  stopped: 0,
  archived: false,
  ...over,
});

const testCase = (over: Partial<RunCase>): RunCase => ({
  assignment_id: 'a',
  scenario_id: 's',
  target: 'm/primary',
  repetition: 1,
  lifecycle: 'completed',
  ...over,
});

const exec = (data?: unknown, stdout?: string) => ({
  command_key: '',
  command: [],
  ok: true,
  exit_code: 0,
  json_output: data !== undefined,
  data,
  stdout,
  duration_ms: 1,
});

describe('command', () => {
  it('leaves out what the caller did not set', () => {
    expect(command('runs list', { args: ['', undefined], flags: { status: ' ', archived: undefined, campaign: 'c' } })).toEqual({
      command: ['runs', 'list'],
      flags: [{ name: 'campaign', value: 'c' }],
    });
  });

  it('encodes each flag kind in its own field', () => {
    expect(command('x', { flags: { a: false, b: 2, c: [1, 2], d: ['', 'y '], e: [], f: Number.NaN } }).flags).toEqual([
      { name: 'a', bool: false },
      { name: 'b', value: '2' },
      { name: 'c', values: ['1', '2'] },
      { name: 'd', values: ['y'] },
    ]);
  });

  it('keeps the place of an argument that a file fills', () => {
    expect(writeMission({ brief: '# Overview', target: 'm' }).request.args).toEqual(['', 'm']);
    expect(writeMission({ brief: '# Overview' }).request.args).toBeUndefined();
  });

  it('never puts a transfer key in an argument or flag', () => {
    const { request } = importBundle({ bundle: 'b', key: 'secret' });
    expect(request.stdin).toBe('secret');
    expect(JSON.stringify([request.args, request.flags])).not.toContain('secret');
    expect(importBundle({ bundle: 'b', key: 'secret', keyFile: '/k' }).request.stdin).toBeUndefined();
    expect(exportBundle({ keyFile: '/k' }).request.flags).toEqual([{ name: 'key-file', value: '/k' }]);
  });
});

describe('queries', () => {
  it('lists runs newest first and reads a missing list as empty', () => {
    const rows = runsQuery.select(
      exec({ runs: [run({ run_id: 'old', started_at: '2026-01-01T00:00:00Z' }), run({ run_id: 'new', started_at: '2026-02-01T00:00:00Z' })] }),
    );
    expect(rows.map((r) => r.run_id)).toEqual(['new', 'old']);
    expect(runsQuery.select(exec({ runs: null }))).toEqual([]);
    expect(suitesQuery.select(exec({}))).toEqual([]);
  });

  it('shares a key between equal reads only', () => {
    expect(transcriptQuery('r', 'a').key).toBe(transcriptQuery('r', 'a').key);
    expect(transcriptQuery('r', 'a').key).not.toBe(transcriptQuery('r', 'b').key);
  });
});

describe('activity', () => {
  const task = (over: Partial<EvalTaskSummary>): EvalTaskSummary => ({
    id: 't',
    command_key: 'runs start',
    command: ['runs', 'start'],
    status: 'running',
    exit_code: 0,
    started_at: '2026-01-01T00:00:00Z',
    duration_ms: 0,
    ...over,
  });

  it('names the work and links the record it concerns', () => {
    expect(toActivity(task({ args: ['c1'] }))).toMatchObject({
      title: 'Run campaign',
      subject: 'c1',
      route: { page: 'campaigns', id: 'c1' },
      topics: ['runs', 'campaigns', 'campaign:c1'],
    });
    expect(toActivity(task({ command_key: 'gates probe', args: ['m'] })).route).toEqual({ page: 'checks', id: undefined });
  });

  it('still shows work it has no words for', () => {
    expect(toActivity(task({ command_key: 'future-work now' }))).toMatchObject({ title: 'Future work now', route: { page: 'activity' }, topics: [] });
  });

  it('reads error chains as a sentence', () => {
    expect(readableError('Error: evaluation: backup status: evaluation: no backup snapshot found')).toBe(
      'Backup status: no backup snapshot found',
    );
    expect(readableError(undefined)).toBe('The Gateway did not say why.');
  });
});

describe('parseEvaluationsChange', () => {
  it('accepts the two subjects and nothing else', () => {
    expect(parseEvaluationsChange({ subject: 'tasks', task_id: 't' })).toEqual({ subject: 'tasks', taskId: 't' });
    expect(parseEvaluationsChange({ subject: 'runs', campaign_id: 'c' })).toEqual({ subject: 'runs', campaignId: 'c' });
    expect(parseEvaluationsChange({ subject: 'runs' })).toBeNull();
    expect(parseEvaluationsChange({ subject: 'other' })).toBeNull();
  });
});

describe('format', () => {
  it('writes durations at a readable precision', () => {
    expect([undefined, NaN, -1, 12.4, 1500, 59_999, 61_000, 3_599_600, 3_600_000, 5_400_000].map(duration)).toEqual([
      '—', '—', '—', '12ms', '1.5s', '60.0s', '1m 1s', '1h 0m', '1h 0m', '1h 30m',
    ]);
  });

  it('writes sizes, counts and rates', () => {
    expect([0, 1023, 1536, 150 * 1024 * 1024, undefined].map(bytes)).toEqual(['0 B', '1023 B', '1.5 KiB', '150 MiB', '—']);
    expect([count(1, 'case'), count(2, 'case'), count(2, 'entry', 'entries')]).toEqual(['1 case', '2 cases', '2 entries']);
    expect([percent(0.666), percent(null), points(0.1234), points(-0.05)]).toEqual(['67%', '—', '+12.3 pts', '-5 pts']);
  });

  it('splits a target at its role, not at the vendor', () => {
    expect(parseTarget('zai-org/GLM-5.3-Flash/primary')).toEqual({ model: 'zai-org/GLM-5.3-Flash', role: 'primary' });
    expect(parseTarget('zai-org/GLM-5.3-Flash')).toEqual({ model: 'zai-org/GLM-5.3-Flash' });
    expect(parseTarget('formation-a')).toEqual({ model: 'formation-a' });
  });

  it('turns wire enums and statuses into words', () => {
    expect(enumLabel('EVALUATION_TRAJECTORY_OUTCOME_WRONG_TOOL', 'EVALUATION_TRAJECTORY_OUTCOME_')).toBe('Wrong tool');
    expect(enumLabel(undefined)).toBe('—');
    expect(statusLabel('verify_failed')).toBe('Verification failed');
    expect(statusLabel('brand_new')).toBe('Brand new');
    expect([statusTone('verified'), statusTone('FAILED'), statusTone('brand_new')]).toEqual(['ok', 'bad', 'neutral']);
  });
});

describe('results', () => {
  it('measures progress over the cases the run expects', () => {
    expect(runProgress(run())).toEqual({ done: 5, total: 10, percent: 50 });
    expect(runProgress(run({ expected_assignments: 0, terminal: 0 })).percent).toBe(0);
    expect(runProgress(run({ terminal: 12 })).percent).toBe(100);
  });

  it('raises only unarchived runs that failed or stopped', () => {
    const rows = [
      run({ run_id: 'a', status: 'verify_failed' }),
      run({ run_id: 'b', status: 'verify_failed', archived: true }),
      run({ run_id: 'c', status: 'interrupted' }),
      run({ run_id: 'd', status: 'verified' }),
    ];
    expect(needsAttention(rows).map((r) => r.run_id)).toEqual(['a', 'c']);
  });

  it('does not count a case without a verdict as a failure', () => {
    expect(caseResult({ lifecycle: 'completed', verdict: 'invalid_evidence' })).toBe('unscored');
    expect(caseResult({ lifecycle: 'provider_failed' })).toBe('unscored');
    expect(caseResult({ lifecycle: 'running' })).toBe('running');
    const t = tally([
      testCase({ verdict: 'pass' }),
      testCase({ verdict: 'fail' }),
      testCase({ verdict: 'unavailable' }),
      testCase({ lifecycle: 'queued' }),
    ]);
    expect(t).toEqual({ pass: 1, fail: 1, unscored: 1, running: 0, queued: 1, total: 4, passRate: 0.5 });
    expect(tally([]).passRate).toBeUndefined();
  });

  it('lays scenarios against targets with the worst first', () => {
    const m = resultsMatrix([
      testCase({ scenario_id: 'good', target: 'b/lite', verdict: 'pass' }),
      testCase({ scenario_id: 'bad', target: 'a/primary', verdict: 'fail', repetition: 2 }),
      testCase({ scenario_id: 'bad', target: 'a/primary', verdict: 'pass', repetition: 1 }),
    ]);
    expect(m.targets.map((t) => t.target)).toEqual(['a/primary', 'b/lite']);
    expect(m.rows.map((r) => r.scenario)).toEqual(['bad', 'good']);
    expect(m.rows[0]!.cells[0]!.map((c) => c.repetition)).toEqual([1, 2]);
    expect(m.rows[0]!.cells[1]).toEqual([]);
  });

  it('orders matrix columns by model and campaign role order', () => {
    const m = orderMatrixByRole(
      resultsMatrix([
        testCase({ scenario_id: 's1', target: 'm1/lite', verdict: 'pass' }),
        testCase({ scenario_id: 's1', target: 'm1/assistant', verdict: 'fail' }),
        testCase({ scenario_id: 's1', target: 'm1/primary', verdict: 'pass' }),
        testCase({ scenario_id: 's1', target: 'm2/primary', verdict: 'pass' }),
      ]),
    );
    expect(m.targets.map((t) => t.target)).toEqual(['m1/primary', 'm1/assistant', 'm1/lite', 'm2/primary']);
    expect(m.rows[0]!.cells.map((c) => c[0]?.target)).toEqual(['m1/primary', 'm1/assistant', 'm1/lite', 'm2/primary']);
  });

  it('merges changed rows in place and puts new ones first', () => {
    const rows = [run({ run_id: 'a' }), run({ run_id: 'b' })];
    const next = mergeRows(rows, [run({ run_id: 'b', status: 'verified' }), run({ run_id: 'c' })], (r) => r.run_id);
    expect(next.map((r) => [r.run_id, r.status])).toEqual([['c', 'running'], ['a', 'running'], ['b', 'verified']]);
    expect(mergeRows(rows, [], (r) => r.run_id)).toBe(rows);
  });
});

describe('route', () => {
  it('survives a round trip and keeps unrelated parameters', () => {
    const search = evalSearch('?keep=1&tab=models&id=old', { page: 'runs', id: 'r 1', caseId: 'a', compareWith: 'r2' });
    expect(new URLSearchParams(search).get('keep')).toBe('1');
    expect(parseEvalRoute(search)).toEqual({ page: 'runs', id: 'r 1', caseId: 'a', compareWith: 'r2' });
    expect(evalSearch(search, { page: 'overview' })).toBe('?keep=1&view=eval');
  });

  it('opens the overview for a page it does not know', () => {
    expect(parseEvalRoute('?view=eval&tab=nope&id=x')).toEqual({ page: 'overview' });
  });

  it('places every page in exactly one section', () => {
    expect(EVAL_SECTIONS.flatMap((s) => s.pages.map((p) => p.page)).sort()).toEqual([...EVAL_PAGES].sort());
    expect(sectionOf('techniques').id).toBe('red-team');
  });
});

describe('QueryCache', () => {
  const query = (key: string, topics: EvalQuery<string>['topics'] = ['runs']): EvalQuery<string> => ({
    key,
    topics,
    request: { command: [key] },
    select: () => key,
  });
  const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

  it('requests once for two watchers and serves the held answer to a third', async () => {
    const fetch = vi.fn(async () => 'data');
    const cache = new QueryCache(fetch as never);
    const q = query('a');
    cache.subscribe(q, () => {});
    cache.subscribe(q, () => {});
    expect(cache.getSnapshot(q).loading).toBe(true);
    await settle();
    cache.subscribe(q, () => {});
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(cache.getSnapshot(q)).toEqual({ data: 'data', loading: false });
  });

  it('re-reads only what is shown under a changed topic, keeping the old answer meanwhile', async () => {
    let n = 0;
    const fetch = vi.fn(async (q: EvalQuery<unknown>) => `${q.key}${(n += 1)}`);
    const cache = new QueryCache(fetch as never);
    const shown = query('a');
    const other = query('b', ['models']);
    const hidden = query('c');
    cache.subscribe(shown, () => {});
    cache.subscribe(other, () => {});
    const leave = cache.subscribe(hidden, () => {});
    await settle();
    leave();
    cache.invalidate(['runs']);
    expect(cache.getSnapshot(shown)).toEqual({ data: 'a1', loading: true });
    await settle();
    expect(fetch.mock.calls.map(([q]) => q.key)).toEqual(['a', 'b', 'c', 'a']);
    cache.subscribe(hidden, () => {});
    await settle();
    expect(fetch.mock.calls.at(-1)![0].key).toBe('c');
  });

  it('reads again when a change lands during a request', async () => {
    const answers: ((v: string) => void)[] = [];
    const fetch = vi.fn(() => new Promise<string>((resolve) => answers.push(resolve)));
    const cache = new QueryCache(fetch as never);
    const q = query('a');
    cache.subscribe(q, () => {});
    cache.invalidate(['runs']);
    cache.invalidate(['runs']);
    expect(fetch).toHaveBeenCalledTimes(1);
    answers[0]!('before');
    await settle();
    expect(fetch).toHaveBeenCalledTimes(2);
    answers[1]!('after');
    await settle();
    expect(cache.getSnapshot(q)).toEqual({ data: 'after', loading: false });
  });

  it('shows a failure beside the held answer and does not retry by itself', async () => {
    const fetch = vi.fn().mockResolvedValueOnce('data').mockRejectedValueOnce(new Error('offline'));
    const cache = new QueryCache(fetch as never);
    const q = query('a');
    cache.subscribe(q, () => {});
    await settle();
    cache.refresh(q);
    await settle();
    await settle();
    expect(cache.getSnapshot(q)).toEqual({ data: 'data', error: 'offline', loading: false });
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it('applies a known change without a request', async () => {
    const fetch = vi.fn(async () => 'data');
    const cache = new QueryCache(fetch as never);
    const q = query('a');
    const seen = vi.fn();
    cache.update(q, () => 'ignored');
    cache.subscribe(q, seen);
    await settle();
    seen.mockClear();
    cache.update(q, (d) => `${d}+`);
    cache.update(q, (d) => d);
    expect(cache.getSnapshot(q).data).toBe('data+');
    expect(seen).toHaveBeenCalledTimes(1);
    expect(fetch).toHaveBeenCalledTimes(1);
  });
});

describe('setup', () => {
  it('recognizes host setup failures', () => {
    expect(setupProblem('load CLI identity: not authenticated: local CLI credentials are absent')).toBe('cli-identity');
    expect(setupProblem('incomplete local CLI identity: failed to load client certificate: CLI private key not found')).toBe('cli-identity');
    expect(setupProblem('operator embedded-operator cannot serve data while run r1 holds it for data')).toBe('data-operator-busy');
    expect(setupProblem('no active inference operator available')).toBe('no-inference');
    expect(setupProblem('model registry is empty')).toBe('no-models');
    expect(setupProblem('campaign "x" already exists')).toBeNull();
    expect(setupProblem(undefined)).toBeNull();
  });

  it('finds the recovery token in pasted CLI output', () => {
    const expected = Array.from({ length: 64 }, (_, i) => (i % 16).toString(16)).join('');
    expect(recoveryToken(`From an already-enrolled CLI, run:\nztd auth approve-recovery ${expected.toUpperCase()}\n`)).toBe(expected);
    expect(recoveryToken('no token here')).toBeNull();
  });
});
