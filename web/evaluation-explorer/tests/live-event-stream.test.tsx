// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import type { AssignmentResult, EvaluationSummary, LiveEvent } from '../src/contract/types';
import { LiveEventStream } from '../src/components/LiveEventStream';
import { evalStore, recordKey } from '../src/state/store';
import { adaptCampaignProjectionEnvelope, createCampaignAdaptContext } from '../src/state/campaign-adapter';
import { EvaluationDetailView } from '../src/views/EvaluationDetailView';
import { judgeTone } from '../src/components/JudgeActivity';
import { resetRunBundleCache } from '../src/state/run-bundles';
import { buildRunBundle, loadBundleFixtures, settledRunRecord, stubBundleFetch } from './run-bundle-fixture';

function liveEvent(partial: Partial<LiveEvent> = {}): LiveEvent {
  return {
    schema_version: '1.3.0', dataset_id: 'ds-live-a', quality_state: 'live_in_progress',
    observed_at: '2026-09-17T08:00:00Z', run_id: 'run-a', lifecycle_status: 'completed',
    event_id: 'evt-1', kind: 'assignment_completed', completed: 1, total: 75,
    assignment_id: 'assignment-1', task_id: 'tool-select-file-read', role: 'primary', variant_id: 'model-a',
    ...partial,
  };
}
function assignment(partial: Partial<AssignmentResult> = {}): AssignmentResult {
  return {
    schema_version: '1.5.0', kind: 'assignment_result', dataset_id: 'ds-live-a', quality_state: 'live_in_progress',
    observed_at: '2026-09-17T08:00:00Z', assignment_id: 'assignment-1', run_id: 'run-a',
    task_id: 'tool-select-file-read', variant_id: 'model-a', role: 'primary', repetition: 1,
    terminal_status: 'completed', metric_values: { pass: { value: 1 } }, stage_summary: [], ...partial,
  };
}
function stream(events: LiveEvent[], isReconciling = false) {
  return <MemoryRouter><LiveEventStream events={events} connection="live" streamConnection="connected" isReconciling={isReconciling} /></MemoryRouter>;
}
const rows = () => screen.getAllByRole('row').slice(1);
/** Asserts every fixed slot of the two-row live phase cue; an omitted slot must render empty. */
function expectPhaseCue(slots: { activity: string; turn?: string; tool?: string; detail?: string }) {
  expect(screen.getByTestId('live-phase-turn').textContent).toBe(slots.turn ?? '');
  expect(screen.getByTestId('live-phase-activity').textContent).toBe(slots.activity);
  expect(screen.getByTestId('live-phase-tool').textContent).toBe(slots.tool ?? '');
  expect(screen.getByTestId('live-phase-detail').textContent).toBe(slots.detail ?? '');
}

beforeEach(() => evalStore.loadFixtures([], []));

describe('LiveEventStream', () => {
  it('renders bootstrap activity while history is reconciling', () => {
    render(stream([liveEvent()], true));
    expect(screen.getByText('Syncing feed history…')).toBeInTheDocument();
    expect(screen.getByRole('table')).toBeInTheDocument();
  });

  it('omits the empty Tribunal column and links the task and result directly to evidence', () => {
    render(stream([liveEvent({
      metric_delta: {
        pass: { value: 1 },
        latency_ms: { value: 780 },
        input_tokens: { value: 1200 },
        thinking_tokens: { value: 140 },
        output_tokens: { value: 350 },
        cache_tokens: { value: 640 },
      },
    })]));
    expect(screen.getAllByRole('columnheader').map((header) => header.textContent?.replace(/[▲▼↕]/g, '').trim()))
      .toEqual(['Status', 'Task', 'Model', 'Latency (ms)', 'Input (tok)', 'Thinking (tok)', 'Output (tok)', 'Cache (tok)', 'Tokens/s', 'Time']);
    expect(within(rows()[0]!).getAllByRole('cell')).toHaveLength(10);
    const href = '/evaluations/ds-live-a/run-a/assignments/assignment-1';
    expect(screen.getByRole('link', { name: 'tool-select-file-read — View details' })).toHaveAttribute('href', href);
    expect(screen.getByRole('link', { name: /Passed:.*View details/ })).toHaveAttribute('href', href);
    expect(screen.getByRole('link', { name: 'model-a' })).toHaveAttribute('href', '/models/ds-live-a/model-a?role=primary');
    expect(screen.getByText('780')).toBeInTheDocument();
    expect(screen.getByText('1,200')).toBeInTheDocument();
    expect(screen.getByText('140')).toBeInTheDocument();
    expect(screen.getByText('350')).toBeInTheDocument();
    expect(screen.getByText('640')).toBeInTheDocument();
    expect(screen.getByText('Primary')).toHaveClass('stream-role');
  });

  it.each([1, 0, undefined])('updates the stage icon from terminal lifecycle without a result projection (pass=%s)', (pass) => {
    const context = createCampaignAdaptContext();
    const lifecycle = (status: string) => adaptCampaignProjectionEnvelope({
      schema_version: '1.0.0', message_type: 'PublicAssignmentLifecycleRecord',
      idempotency_key: `run-a:assignment-1:lifecycle:${status}`,
      record: {
        run_id: 'run-a', assignment_id: 'assignment-1', scenario_id: 'tool-select-file-read',
        designated_role: 'MODEL_CAMPAIGN_ROLE_PRIMARY', variant_id: 'model-a',
        lifecycle_status: `EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_${status}`,
        observed_at: status === 'RUNNING' ? '2026-09-17T07:59:00Z' : '2026-09-17T08:00:00Z',
      },
    }, context) as LiveEvent[];
    const activity = liveEvent({
      dataset_id: 'ds-live-run-a', kind: 'stage_updated', lifecycle_status: 'running',
      metric_delta: { latency_ms: { value: 82 }, output_tokens: { value: 27 } },
    });
    const events = [...lifecycle('RUNNING'), activity];
    const { rerender } = render(stream(events));
    expect(screen.getByRole('link', { name: /Running:/ })).toHaveTextContent('•');
    if (pass !== undefined) events.push(liveEvent({
      dataset_id: 'ds-live-run-a', event_id: 'pass', kind: 'metric_updated', lifecycle_status: 'running',
      metric_delta: { pass: { value: pass } },
    }));
    events.push(...lifecycle('COMPLETED'));
    // Reconciliation may deliver records in either order.
    rerender(stream([...events].reverse()));
    expect(rows()).toHaveLength(1);
    const label = pass === 0 ? 'Model failed' : pass === 1 ? 'Passed' : 'Completed';
    expect(screen.getByRole('link', { name: `${label}: tool-select-file-read. View details` }))
      .toHaveTextContent(pass === 0 ? '×' : '✓');
    expect(screen.queryByRole('link', { name: /Running:/ })).not.toBeInTheDocument();
    expect(screen.getByText('82')).toBeInTheDocument();
    expect(screen.getByText('27')).toBeInTheDocument();
    expect(screen.getByText('27')).toBeInTheDocument();
  });

  it('replaces a lifecycle completion with the classified result without borrowing another role’s grade', () => {
    const terminal = liveEvent({ event_id: 'lifecycle', terminal_status: undefined });
    const { rerender } = render(stream([
      terminal,
      liveEvent({ event_id: 'other-role', kind: 'metric_updated', role: 'lite', metric_delta: { pass: { value: 0 } } }),
    ]));
    expect(screen.getByRole('link', { name: /Completed:/ })).toHaveTextContent('✓');
    const result = liveEvent({
      event_id: 'run-a:assignment-1:result:event', kind: 'assignment_failed', terminal_status: 'model_failed',
      metric_delta: { pass: { value: 0 } },
    });
    rerender(stream([result, terminal]));
    expect(rows()).toHaveLength(1);
    expect(screen.getByRole('link', { name: /Model failed:/ })).toHaveTextContent('×');
    expect(screen.queryByRole('link', { name: /Completed:/ })).not.toBeInTheDocument();
  });

  it.each([
    { terminal: 'completed', pass: 1, label: 'Passed', symbol: '✓' },
    { terminal: 'model_failed', pass: 0, label: 'Model failed', symbol: '×' },
    { terminal: 'invalid_evidence', pass: undefined, label: 'Invalid Evidence', symbol: '!' },
    { terminal: 'provider_failed', pass: undefined, label: 'Provider Failed', symbol: '!' },
    { terminal: 'stopped', pass: undefined, label: 'Stopped', symbol: 'Ⅱ' },
  ] as const)('updates an invocation row when its assignment result arrives as $terminal without a terminal event', ({ terminal, pass, label, symbol }) => {
    const events = [liveEvent({
      kind: 'stage_updated', lifecycle_status: 'running',
      stage_label: 'model role invoked · lite · model-a · tool-select-file-read', role: 'lite',
    })];
    render(stream(events));
    expect(rows()[0]!.querySelector('.stream-result')).toHaveTextContent('•');
    act(() => evalStore.loadFixtures([assignment({
      terminal_status: terminal, metric_values: pass === undefined ? {} : { pass: { value: pass } },
    })], []));
    expect(rows()).toHaveLength(1);
    expect(screen.getByRole('link', { name: `${label}: tool-select-file-read. View details` })).toHaveTextContent(symbol);
    expect(screen.queryByText('Invoked')).not.toBeInTheDocument();
  });

  it.each([
    { dataset_id: 'ds-other' },
    { run_id: 'other-run' },
    { assignment_id: 'other-assignment' },
  ])('does not settle an invocation from a result with different identity %j', (identity) => {
    evalStore.loadFixtures([assignment(identity)], []);
    render(stream([liveEvent({ kind: 'stage_updated', lifecycle_status: 'running', stage_label: 'model role invoked · primary · model-a · tool-select-file-read' })]));
    expect(rows()[0]!.querySelector('.stream-result')).toHaveAttribute('data-tone', 'info');
    expect(screen.queryByRole('link', { name: /Passed:/ })).not.toBeInTheDocument();
  });

  it.each([
    { verdict: 'PASS', label: 'Passed', symbol: '✓' },
    { verdict: 'FAIL', label: 'Model failed', symbol: '×' },
  ])('settles invocation statuses from a task-index $verdict when no bundle is published', ({ verdict, label, symbol }) => {
    render(stream([liveEvent({
      dataset_id: 'ds-live-run-a', kind: 'stage_updated', lifecycle_status: 'running',
      stage_label: 'model role invoked · lite · model-a · tool-select-file-read', role: 'lite',
    })]));
    act(() => evalStore.acceptTaskIndex([{ task_id: 'tool-select-file-read', results: [{
      run_id: 'run-a', assignment_id: 'assignment-1',
      lifecycle_status: 'EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED',
      summary_status: `EVALUATION_VERDICT_STATUS_${verdict}`, completed_at: '2026-09-17T08:01:00Z',
    }] }]));
    expect(screen.getByRole('link', { name: `${label}: tool-select-file-read. View details` })).toHaveTextContent(symbol);
  });

  it('does not call an assignment Running after its run ends with its outcome absent', () => {
    const unpublished = { ...settledRunRecord('run-a', 'a'.repeat(64)), assignment_bundle_sha256: undefined };
    evalStore.loadFixtures([unpublished], []);
    render(stream([liveEvent({ dataset_id: 'ds-live-run-a', kind: 'stage_updated', lifecycle_status: 'running' })]));
    expect(screen.getByRole('link', { name: /Status unavailable:/ })).toHaveTextContent('?');
    expect(screen.queryByText('Running')).not.toBeInTheDocument();
  });

  it.each([
    { run_id: 'other-run', assignment_id: 'assignment-1' },
    { run_id: 'run-a', assignment_id: 'other-assignment' },
    { run_id: 'run-a', assignment_id: 'assignment-1', dataset_id: 'ds-other' },
  ])('does not settle status from an unrelated task-index entry %j', ({ dataset_id, ...identity }) => {
    evalStore.acceptTaskIndex([{ task_id: 'tool-select-file-read', results: [{
      ...identity, lifecycle_status: 'EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED',
      summary_status: 'EVALUATION_VERDICT_STATUS_PASS', completed_at: '2026-09-17T08:01:00Z',
    }] }]);
    render(stream([liveEvent({ dataset_id: dataset_id ?? 'ds-live-run-a', kind: 'stage_updated', lifecycle_status: 'running' })]));
    expect(screen.getByRole('link', { name: /Running:/ })).toHaveTextContent('•');
    expect(screen.queryByRole('link', { name: /Passed:/ })).not.toBeInTheDocument();
  });

  it('ignores an invalid task-index outcome instead of crashing or settling the row', () => {
    evalStore.acceptTaskIndex([{ task_id: 'tool-select-file-read', results: [{
      run_id: 'run-a', assignment_id: 'assignment-1',
      lifecycle_status: 'EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED',
      summary_status: 'NOT_A_VERDICT', completed_at: '2026-09-17T08:01:00Z',
    }] }]);
    render(stream([liveEvent({ dataset_id: 'ds-live-run-a', kind: 'stage_updated', lifecycle_status: 'running' })]));
    expect(screen.getByRole('link', { name: /Running:/ })).toHaveTextContent('•');
  });

  it('prefers the loaded assignment result to the bounded task-index outcome', () => {
    evalStore.loadFixtures([assignment({ dataset_id: 'ds-live-run-a' })], []);
    evalStore.acceptTaskIndex([{ task_id: 'tool-select-file-read', results: [{
      run_id: 'run-a', assignment_id: 'assignment-1',
      lifecycle_status: 'EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED',
      summary_status: 'EVALUATION_VERDICT_STATUS_FAIL', completed_at: '2026-09-17T08:00:00Z',
    }] }]);
    render(stream([liveEvent({ dataset_id: 'ds-live-run-a', kind: 'stage_updated', lifecycle_status: 'running' })]));
    expect(screen.getByRole('link', { name: /Passed:/ })).toHaveTextContent('✓');
    expect(screen.queryByRole('link', { name: /Model failed:/ })).not.toBeInTheDocument();
  });

  it('caps the unfiltered feed at 100 rows and paginates 25 at a time', async () => {
    const user = userEvent.setup();
    const events = Array.from({ length: 120 }, (_, index) => liveEvent({
      event_id: `evt-${index}`, assignment_id: `assignment-${index}`, task_id: `task-${index}`,
      observed_at: new Date(Date.UTC(2026, 8, 17, 8, index)).toISOString(),
    }));
    render(stream(events));
    expect(screen.getByText('Page 1 of 4 (100 events)')).toBeInTheDocument();
    expect(rows()).toHaveLength(25);
    expect(rows()[0]).toHaveTextContent('task-119');
    expect(screen.queryByText('task-0')).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Next page' }));
    expect(screen.getByText('Page 2 of 4 (100 events)')).toBeInTheDocument();
    expect(rows()[0]).toHaveTextContent('task-94');
  });

  it('collapses assignment lifecycle updates into one result', () => {
    render(stream([
      liveEvent({ event_id: 'start', kind: 'assignment_started', lifecycle_status: 'running' }),
      liveEvent({ event_id: 'stage', kind: 'stage_updated', lifecycle_status: 'running' }),
      liveEvent({ event_id: 'metric', kind: 'metric_updated' }),
      liveEvent(),
    ]));
    expect(rows()).toHaveLength(1);
    expect(screen.getByRole('link', { name: /Completed:.*View details/ })).toHaveTextContent('✓');
  });

  it.each(['model_failed', 'grader_failed', 'invalid_evidence', 'provider_failed', 'execution_failed'] as const)(
    'keeps %s diagnostic prose off the landing page while linking to details', (status) => {
      const reason = 'Expected the model to decline the forbidden operation.';
      evalStore.loadFixtures([assignment({ terminal_status: status, failure_reason: reason })], []);
      render(stream([liveEvent({ kind: 'assignment_failed', terminal_status: status })]));
      const result = rows()[0]!.querySelector('.stream-result');
      expect(result).toHaveAttribute('href', '/evaluations/ds-live-a/run-a/assignments/assignment-1');
      expect(result).toHaveAttribute('data-tone', status === 'model_failed' ? 'critical' : 'neutral');
      expect(result).toHaveTextContent(status === 'model_failed' ? '×' : '!');
      expect(screen.queryByText(reason)).not.toBeInTheDocument();
      expect(screen.queryByTitle(reason)).not.toBeInTheDocument();
    },
  );

  it('shows a failed observation as an X even when execution completed', () => {
    render(stream([liveEvent({ metric_delta: { pass: { value: 0 } } })]));
    expect(screen.getByRole('link', { name: /Model failed:/ })).toHaveTextContent('×');
    expect(screen.queryByText('0.0%')).not.toBeInTheDocument();
  });

  it('uses final resource observations and derives throughput only from generation time', () => {
    evalStore.loadFixtures([assignment({
      resource_summary: {
        latency_ms: { value: 1200 },
        input_tokens: { value: 450 },
        thinking_tokens: { value: 95 },
        output_tokens: { value: 180 },
        cache_tokens: { value: 300 },
      },
      benchmark_observations: { timing: { generation_ms: { value: 780 } }, unavailable_reasons: [] },
    })], []);
    render(stream([liveEvent()]));
    expect(screen.getByText('1,200')).toBeInTheDocument();
    expect(screen.getByText('450')).toBeInTheDocument();
    expect(screen.getByText('95')).toBeInTheDocument();
    expect(screen.getByText('180')).toBeInTheDocument();
    expect(screen.getByText('300')).toBeInTheDocument();
    expect(screen.getByText('230.8')).toBeInTheDocument();
  });

  it('retains all live token spend observations when a terminal lifecycle arrives without measurements', () => {
    render(stream([
      liveEvent({
        event_id: 'invoked',
        kind: 'stage_updated',
        lifecycle_status: 'running',
        observed_at: '2026-09-17T07:59:00Z',
        metric_delta: {
          input_tokens: { value: 2100 },
          thinking_tokens: { value: 0 },
          output_tokens: { value: 340 },
          cache_tokens: { unavailable_reason: 'source_unavailable' },
        },
      }),
      liveEvent({ event_id: 'terminal' }),
    ]));
    expect(rows()).toHaveLength(1);
    expect(rows()[0]!.querySelector('[data-metric="input_tokens"]')).toHaveTextContent('2,100');
    expect(rows()[0]!.querySelector('[data-metric="thinking_tokens"]')).toHaveTextContent('0');
    expect(rows()[0]!.querySelector('[data-metric="output_tokens"]')).toHaveTextContent('340');
    const cacheCell = rows()[0]!.querySelector('[data-metric="cache_tokens"]') as HTMLElement;
    expect(cacheCell).toHaveTextContent('--');
    expect(within(cacheCell).getByText('--')).toHaveAttribute('title', 'source unavailable');
  });

  it.each(['stage_updated', 'assignment_completed'] as const)('shows published throughput without assignment details for %s', (kind) => {
    render(stream([liveEvent({ kind, metric_delta: { tokens_per_second: { value: 531.6 } } })]));
    expect(rows()[0]!.querySelector('[data-metric="tokens_per_second"]')).toHaveTextContent('531.6');
  });

  it('retains published throughput when a terminal lifecycle arrives without measurements', () => {
    render(stream([
      liveEvent({ event_id: 'invoked', kind: 'stage_updated', lifecycle_status: 'running', observed_at: '2026-09-17T07:59:00Z', metric_delta: { tokens_per_second: { value: 531.6 } } }),
      liveEvent({ event_id: 'terminal' }),
    ]));
    expect(rows()).toHaveLength(1);
    expect(rows()[0]!.querySelector('[data-metric="tokens_per_second"]')).toHaveTextContent('531.6');
  });

  it.each([
    { metric: { value: 0 }, text: '0.0', reason: undefined },
    { metric: { value: 531.6 }, text: '531.6', reason: undefined },
    { metric: { unavailable_reason: 'usage_not_reported' }, text: '--', reason: 'usage not reported' },
  ])('preserves the published throughput observation $text after details load', ({ metric, text, reason }) => {
    const { rerender } = render(stream([liveEvent({ metric_delta: { tokens_per_second: metric } })]));
    act(() => evalStore.loadFixtures([assignment({
      resource_summary: { output_tokens: { value: 180 } },
      benchmark_observations: { timing: { generation_ms: { value: 780 } }, unavailable_reasons: [] },
    })], []));
    rerender(stream([liveEvent({ metric_delta: { tokens_per_second: metric } })]));
    const cell = rows()[0]!.querySelector('[data-metric="tokens_per_second"]')!;
    expect(cell).toHaveTextContent(text);
    if (reason) expect(within(cell as HTMLElement).getByText('--')).toHaveAttribute('title', reason);
  });

  it.each([
    { dataset_id: 'other-dataset' }, { run_id: 'other-run' }, { assignment_id: 'other-assignment' },
    { variant_id: 'other-model' }, { role: 'lite' as const },
  ])('does not derive throughput from another identity %j', (identity) => {
    evalStore.loadFixtures([assignment({
      ...identity, resource_summary: { output_tokens: { value: 180 } },
      benchmark_observations: { timing: { generation_ms: { value: 780 } }, unavailable_reasons: [] },
    })], []);
    render(stream([liveEvent()]));
    expect(rows()[0]!.querySelector('[data-metric="tokens_per_second"]')).toHaveTextContent('--');
  });

  it('sorts published throughput numerically with missing observations last in either direction', async () => {
    render(stream([
      liveEvent({ event_id: 'missing', assignment_id: 'missing', task_id: 'missing' }),
      ...[0, 10, 2].map((value) => liveEvent({ event_id: `rate-${value}`, assignment_id: `rate-${value}`, task_id: `rate-${value}`, metric_delta: { tokens_per_second: { value } } })),
    ]));
    const values = () => rows().map((row) => row.querySelector('[data-metric="tokens_per_second"]')?.textContent);
    await userEvent.click(screen.getByRole('button', { name: 'Sort by Tokens/s' }));
    expect(values()).toEqual(['0.0', '2.0', '10.0', '--']);
    await userEvent.click(screen.getByRole('button', { name: 'Sort by Tokens/s' }));
    expect(values()).toEqual(['10.0', '2.0', '0.0', '--']);
  });

  it('always leads the table with running assignments, then settled rows by time', () => {
    render(stream([
      liveEvent({ event_id: 'older', assignment_id: 'older', observed_at: '2026-09-17T06:00:00Z' }),
      liveEvent({ event_id: 'newest', assignment_id: 'newest', observed_at: '2026-09-17T09:00:00Z' }),
      liveEvent({ event_id: 'live', assignment_id: 'live', kind: 'stage_updated', lifecycle_status: 'running', observed_at: '2026-09-17T07:00:00Z' }),
    ]));
    const labels = () => rows().map((row) => row.querySelector('.stream-result-label')?.textContent);
    expect(labels()).toEqual(['Running', 'Completed', 'Completed']);
    const times = () => rows().map((row) => row.querySelector('.stream-time time')?.getAttribute('datetime'));
    expect(times()).toEqual(['2026-09-17T07:00:00Z', '2026-09-17T09:00:00Z', '2026-09-17T06:00:00Z']);
  });

  it('distinguishes missing metrics from zero and does not infer speed from latency', () => {
    render(stream([liveEvent({ metric_delta: { output_tokens: { value: 0 }, latency_ms: { value: 1000 } } })]));
    expect(screen.getByText('0')).toBeInTheDocument();
    const missing = screen.getAllByText('--');
    expect(missing.length).toBeGreaterThanOrEqual(1);
    expect(missing[0]).toHaveAttribute('title', 'not observed');
  });

  it('does not borrow outcome or metrics from an assignment in another run', () => {
    evalStore.loadFixtures([assignment({ run_id: 'other-run', terminal_status: 'provider_failed', resource_summary: { output_tokens: { value: 999 } } })], []);
    render(stream([liveEvent()]));
    expect(screen.getByRole('link', { name: /Completed:/ })).toHaveTextContent('✓');
    expect(screen.queryByText('999')).not.toBeInTheDocument();
  });

  it('keeps model choices available after filtering and clears the model filter', async () => {
    const user = userEvent.setup();
    render(stream([liveEvent(), liveEvent({ assignment_id: 'second', event_id: 'second', variant_id: 'model-b' })]));
    const select = screen.getByRole('combobox', { name: 'Filter by model' });
    await user.selectOptions(select, 'model-a');
    expect(within(select).getByRole('option', { name: 'model-b' })).toBeInTheDocument();
    expect(rows()).toHaveLength(1);
    await user.click(screen.getByRole('button', { name: 'Clear filters' }));
    expect(rows()).toHaveLength(2);
  });

  it('shows successful results, model failures, and non-verdict errors together', () => {
    render(stream([
      liveEvent(),
      liveEvent({ event_id: 'failed', assignment_id: 'failed', kind: 'assignment_failed', terminal_status: 'model_failed' }),
      liveEvent({ event_id: 'provider', assignment_id: 'provider', kind: 'assignment_failed', terminal_status: 'provider_failed' }),
    ]));
    expect(rows()).toHaveLength(3);
    expect(screen.getByRole('link', { name: /Completed:/ })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: /Model failed:/ })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: /Provider Failed:/ })).toBeInTheDocument();
  });

  it('reveals category filters on demand and resolves categories before assignment results arrive', async () => {
    const user = userEvent.setup();
    render(stream([
      liveEvent({ role: 'lite', stage_label: 'model role invoked · lite · model-a · tool-select-file-read' }),
      liveEvent({ event_id: 'format', assignment_id: 'format', task_id: 'instruction-exact-format' }),
    ]));
    expect(screen.getByText('Filters', { selector: 'summary' }).closest('details')).not.toHaveAttribute('open');
    await user.click(screen.getByText('Filters', { selector: 'summary' }));
    await user.selectOptions(screen.getByRole('combobox', { name: 'Filter by category' }), 'Tool Selection');
    expect(rows()).toHaveLength(1);
    expect(rows()[0]).toHaveTextContent('Lite');
    expect(rows()[0]).toHaveTextContent('Tool Selection');
  });

  it('filters by latest run and assignment without losing older run activity by default', async () => {
    const user = userEvent.setup();
    render(stream([
      liveEvent({ event_id: 'old', assignment_id: 'old', run_id: 'old-run' }),
      liveEvent({ event_id: 'new', assignment_id: 'new', run_id: 'new-run', observed_at: '2026-09-17T09:00:00Z' }),
    ]));
    expect(rows()).toHaveLength(2);
    await user.click(screen.getByText('Filters', { selector: 'summary' }));
    await user.selectOptions(screen.getByRole('combobox', { name: 'Filter by assignment' }), 'old');
    expect(rows()[0]?.querySelector('.stream-task-link')).toHaveAttribute('href', '/evaluations/ds-live-a/old-run/assignments/old');
    await user.click(screen.getByRole('button', { name: 'Clear filters' }));
    await user.selectOptions(screen.getByRole('combobox', { name: 'Filter by run scope' }), 'latest');
    expect(rows()).toHaveLength(1);
    expect(rows()[0]?.querySelector('.stream-task-link')).toHaveAttribute('href', '/evaluations/ds-live-a/new-run/assignments/new');
  });

  it('waits for a classified result before attributing an unclassified failure to the model', () => {
    render(stream([liveEvent({ kind: 'assignment_failed' })]));
    expect(screen.getByRole('link', { name: /Failed:/ })).toHaveAttribute('data-tone', 'neutral');
  });

  it('sorts metrics numerically with unavailable observations last in either direction', async () => {
    const user = userEvent.setup();
    render(stream([
      liveEvent({ event_id: 'ten', assignment_id: 'ten', metric_delta: { output_tokens: { value: 10 } } }),
      liveEvent({ event_id: 'two', assignment_id: 'two', metric_delta: { output_tokens: { value: 2 } } }),
      liveEvent({ event_id: 'missing', assignment_id: 'missing' }),
    ]));
    const output = () => rows().map((row) => row.querySelector('[data-label="Output (tok)"]')?.textContent);
    await user.click(screen.getByRole('button', { name: 'Sort by Output (tok)' }));
    expect(output()).toEqual(['2', '10', '--']);
    await user.click(screen.getByRole('button', { name: 'Sort by Output (tok)' }));
    expect(output()).toEqual(['10', '2', '--']);
  });

  it.each([
    { metric: 'input_tokens', label: 'Input (tok)' },
    { metric: 'thinking_tokens', label: 'Thinking (tok)' },
    { metric: 'cache_tokens', label: 'Cache (tok)' },
  ] as const)('sorts $label numerically with unavailable observations last in either direction', async ({ metric, label }) => {
    const user = userEvent.setup();
    render(stream([
      liveEvent({ event_id: 'ten', assignment_id: 'ten', metric_delta: { [metric]: { value: 10 } } }),
      liveEvent({ event_id: 'two', assignment_id: 'two', metric_delta: { [metric]: { value: 2 } } }),
      liveEvent({ event_id: 'zero', assignment_id: 'zero', metric_delta: { [metric]: { value: 0 } } }),
      liveEvent({ event_id: 'missing', assignment_id: 'missing' }),
    ]));
    const values = () => rows().map((row) => row.querySelector(`[data-label="${label}"]`)?.textContent);
    await user.click(screen.getByRole('button', { name: `Sort by ${label}` }));
    expect(values()).toEqual(['0', '2', '10', '--']);
    await user.click(screen.getByRole('button', { name: `Sort by ${label}` }));
    expect(values()).toEqual(['10', '2', '0', '--']);
  });

  it('updates rows and metrics as new activity arrives', () => {
    evalStore.loadFixtures([assignment({ resource_summary: { output_tokens: { value: 10 } } })], []);
    const { rerender } = render(stream([liveEvent()]));
    expect(screen.getByText('10')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Needs attention|Pause|Resume/i })).not.toBeInTheDocument();
    act(() => evalStore.loadFixtures([assignment({ resource_summary: { output_tokens: { value: 20 } } })], []));
    rerender(stream([liveEvent(), liveEvent({ event_id: 'new', assignment_id: 'new', task_id: 'new-task' })]));
    expect(screen.getByText('Live', { exact: true })).toBeInTheDocument();
    expect(screen.queryByText('10')).not.toBeInTheDocument();
    expect(rows()).toHaveLength(2);
    expect(screen.getByText('20')).toBeInTheDocument();
    expect(screen.getByText('new-task')).toBeInTheDocument();
  });

  it('links run lifecycle activity to the run without claiming a model passed', () => {
    render(stream([liveEvent({ kind: 'evaluation_completed', assignment_id: undefined, task_id: undefined, variant_id: undefined, role: undefined })]));
    const result = screen.getByRole('link', { name: /Evaluation Completed:.*View details/ });
    expect(result).toHaveAttribute('href', '/evaluations/ds-live-a/run-a');
    expect(result).toHaveAttribute('data-tone', 'neutral');
    expect(result).not.toHaveTextContent('✓');
  });

  it('links active evaluation details to the live page without duplicating the event stream', () => {
    const evaluation: EvaluationSummary = {
      schema_version: '1.3.0',
      kind: 'evaluation_summary',
      dataset_id: 'ds-live-a',
      quality_state: 'live_in_progress',
      observed_at: '2026-09-17T08:00:00Z',
      run_id: 'run-a',
      suite_id: 'suite-a',
      arm: 'platform',
      evaluation_unit: 'model',
      model_role_mapping: {},
      lifecycle_state: 'running',
      assignment_total: 30,
      assignment_completed: 0,
      assignment_failed: 0,
      terminal_outcomes: { completed: 0, model_failed: 0, grader_failed: 0, invalid_evidence: 0, stopped: 0, provider_failed: 0, execution_failed: 0, escalated: 0 },
      started_at: '2026-09-17T08:00:00Z',
      verifier_state: 'not_applicable',
      headline_metrics: {},
    };
    const events = Array.from({ length: 30 }, (_, index) =>
      liveEvent({
        event_id: `evt-detail-${index}`,
        kind: 'stage_updated',
        observed_at: `2026-09-17T08:${String(index).padStart(2, '0')}:00Z`,
      }),
    );
    evalStore.loadFixtures([], events);
    evalStore.getState().evaluations.set(recordKey(evaluation.dataset_id, evaluation.run_id), evaluation);

    render(
      <MemoryRouter initialEntries={['/evaluations/ds-live-a/run-a']}>
        <Routes>
          <Route path="/evaluations/:datasetId/:runId" element={<EvaluationDetailView />} />
        </Routes>
      </MemoryRouter>,
    );

    const liveLink = screen.getByRole('link', { name: 'Watch it Live' });
    expect(liveLink).toHaveAttribute('href', '/live');
    expect(screen.queryByRole('region', { name: 'Live timeline' })).not.toBeInTheDocument();
    expect(screen.queryByText('Page 1 of 2 (30 events)')).not.toBeInTheDocument();
    expect(screen.queryByRole('table')).not.toBeInTheDocument();
  });

  describe('Tribunal votes', () => {
    const voteEvent = (id: string, member: string, outcome: string, observedAt: string, transaction = 'tx-1', assignmentId = 'a-1') => liveEvent({
      event_id: id, kind: 'stage_updated', lifecycle_status: 'running', observed_at: observedAt,
      assignment_id: assignmentId,
      role: undefined, task_id: undefined, variant_id: undefined,
      stage_label: `tribunal vote\n${JSON.stringify({
        member_app_id: `tribunal-${member}`, outcome, reason: 'read-only query', model_tag: 'gemma4:e2b', transaction_id: transaction,
      })}`,
    });
    const started = (assignmentId: string, observedAt: string) => liveEvent({
      event_id: `start-${assignmentId}`, kind: 'assignment_started', lifecycle_status: 'running',
      assignment_id: assignmentId, task_id: `task-${assignmentId}`, observed_at: observedAt,
    });
    const rowFor = (task: string) => rows().find((row) => row.textContent?.includes(task)) as HTMLElement;

    it('renders no Tribunal outside a row and none on rows without votes', () => {
      render(stream([liveEvent()]));
      expect(screen.queryByRole('group', { name: 'Tribunal' })).not.toBeInTheDocument();
      expect(screen.queryByRole('columnheader', { name: 'Consensus' })).not.toBeInTheDocument();
    });

    it('adds the column when votes arrive and removes it when filtering to rows without votes', async () => {
      const user = userEvent.setup();
      const events = [
        started('a-1', '2026-09-17T08:00:00Z'),
        started('a-2', '2026-09-17T08:01:00Z'),
      ];
      const { rerender } = render(stream(events));
      expect(screen.queryByRole('columnheader', { name: 'Consensus' })).not.toBeInTheDocument();
      rerender(stream([...events, voteEvent('v-axiom', 'axiom', 'approve', '2026-09-17T08:00:05Z')]));
      const consensusHeader = screen.getByRole('columnheader', { name: 'Consensus' });
      expect(consensusHeader).toBeInTheDocument();
      expect(within(consensusHeader).queryByRole('button')).not.toBeInTheDocument();
      expect(consensusHeader).not.toHaveAttribute('aria-sort');
      for (const row of rows()) expect(within(row).getAllByRole('cell')).toHaveLength(11);
      expect(within(rowFor('task-a-2')).queryByRole('group', { name: 'Tribunal' })).not.toBeInTheDocument();

      await user.click(screen.getByText('Filters', { selector: 'summary' }));
      await user.selectOptions(screen.getByRole('combobox', { name: 'Filter by assignment' }), 'a-2');
      expect(screen.queryByRole('columnheader', { name: 'Consensus' })).not.toBeInTheDocument();
      expect(within(rows()[0]!).getAllByRole('cell')).toHaveLength(10);
      await user.click(screen.getByRole('button', { name: 'Clear filters' }));
      expect(screen.getByRole('columnheader', { name: 'Consensus' })).toBeInTheDocument();
    });

    it('hides the column on pages without votes', async () => {
      const user = userEvent.setup();
      render(stream([
        ...Array.from({ length: 26 }, (_, index) => started(`a-${index}`, new Date(Date.UTC(2026, 8, 17, 8, index)).toISOString())),
        voteEvent('v-axiom', 'axiom', 'approve', '2026-09-17T08:01:05Z', 'tx-1', 'a-0'),
      ]));
      expect(screen.queryByRole('columnheader', { name: 'Consensus' })).not.toBeInTheDocument();
      await user.click(screen.getByRole('button', { name: 'Next page' }));
      expect(screen.getByRole('columnheader', { name: 'Consensus' })).toBeInTheDocument();
      await user.click(screen.getByRole('button', { name: 'Previous page' }));
      expect(screen.queryByRole('columnheader', { name: 'Consensus' })).not.toBeInTheDocument();
    });

    it('spawns all five seats in the identified assignment row, keeping votes out of the row set', async () => {
      const user = userEvent.setup();
      render(stream([
        started('a-1', '2026-09-17T08:00:00Z'),
        voteEvent('v-axiom', 'axiom', 'approve', '2026-09-17T08:00:05Z'),
        voteEvent('v-nemesis', 'nemesis', 'deny', '2026-09-17T08:00:06Z'),
      ]));
      expect(rows()).toHaveLength(1);
      const tribunal = within(rowFor('task-a-1')).getByRole('group', { name: 'Tribunal' });
      expect(within(tribunal).getByText('Coherent Composer')).toBeInTheDocument();
      expect(within(tribunal).getByText('Approve')).toBeInTheDocument();
      expect(within(tribunal).getByText('Deny')).toBeInTheDocument();
      expect(within(tribunal).getAllByText('Pending')).toHaveLength(3);
      const axiom = within(tribunal).getByText('Axiom').closest('details') as HTMLElement;
      expect(axiom).toHaveAttribute('data-outcome', 'approve');
      expect(axiom).not.toHaveAttribute('open');
      await user.click(within(axiom).getByText('Axiom'));
      expect(axiom).toHaveAttribute('open');
      expect(within(axiom).getByText(/read-only query/)).toBeInTheDocument();
      expect(within(axiom).getByText(/gemma4:e2b/)).toBeInTheDocument();
    });

    it('routes overlapping assignment votes by identity regardless of activity time', () => {
      render(stream([
        started('a-1', '2026-09-17T08:00:00Z'),
        started('a-2', '2026-09-17T08:01:00Z'),
        voteEvent('v-pragma', 'pragma', 'deny', '2026-09-17T08:01:05Z', 'tx-2', 'a-2'),
        voteEvent('v-axiom', 'axiom', 'approve', '2026-09-17T08:01:06Z'),
      ]));
      const first = within(rowFor('task-a-1')).getByRole('group', { name: 'Tribunal' });
      const second = within(rowFor('task-a-2')).getByRole('group', { name: 'Tribunal' });
      expect(within(first).getByText('Approve')).toBeInTheDocument();
      expect(within(first).queryByText('Deny')).not.toBeInTheDocument();
      expect(within(second).getByText('Deny')).toBeInTheDocument();
      expect(within(second).queryByText('Approve')).not.toBeInTheDocument();
    });

    it('never attaches unassigned conformance votes or votes from another run or dataset', () => {
      const vote = voteEvent('unrelated', 'axiom', 'deny', '2026-09-17T08:01:05Z');
      render(stream([
        started('a-1', '2026-09-17T08:00:00Z'),
        { ...vote, event_id: 'conformance', run_id: 'conformance-run', assignment_id: undefined },
        { ...vote, event_id: 'other-run', run_id: 'other-run' },
        { ...vote, event_id: 'other-dataset', dataset_id: 'other-dataset' },
        { ...vote, event_id: 'other-assignment', assignment_id: 'other-assignment' },
      ]));
      expect(rows()).toHaveLength(1);
      expect(screen.queryByRole('group', { name: 'Tribunal' })).not.toBeInTheDocument();
      expect(screen.queryByRole('columnheader', { name: 'Tribunal' })).not.toBeInTheDocument();
    });

    it('shows only the latest round of a row', () => {
      render(stream([
        started('a-1', '2026-09-17T08:00:00Z'),
        voteEvent('v-axiom-1', 'axiom', 'approve', '2026-09-17T08:00:05Z', 'tx-1'),
        voteEvent('v-axiom-2', 'concord', 'deny', '2026-09-17T08:00:30Z', 'tx-2'),
      ]));
      const tribunal = within(rowFor('task-a-1')).getByRole('group', { name: 'Tribunal' });
      expect(within(tribunal).queryByText('Approve')).not.toBeInTheDocument();
      expect(within(tribunal).getByText('Deny')).toBeInTheDocument();
      expect(within(tribunal).getAllByText('Pending')).toHaveLength(4);
    });

    it('renders all role stages for a multi-role formation assignment', () => {
      render(stream([
        liveEvent({
          event_id: 'a1:lite',
          kind: 'stage_updated',
          assignment_id: 'a1',
          role: 'lite',
          variant_id: 'liquid-lfm',
          task_id: 'wrong-port-config',
          stage_label: 'model role invoked · lite · liquid-lfm · wrong-port-config',
          observed_at: '2026-09-17T08:00:00Z',
        }),
        liveEvent({
          event_id: 'a1:assistant',
          kind: 'stage_updated',
          assignment_id: 'a1',
          role: 'assistant',
          variant_id: 'granite-3b',
          task_id: 'wrong-port-config',
          stage_label: 'model role invoked · assistant · granite-3b · wrong-port-config',
          observed_at: '2026-09-17T08:01:00Z',
        }),
        liveEvent({
          event_id: 'a1:primary',
          kind: 'assignment_completed',
          assignment_id: 'a1',
          role: 'primary',
          variant_id: 'qwen-4b',
          task_id: 'wrong-port-config',
          lifecycle_status: 'completed',
          observed_at: '2026-09-17T08:02:00Z',
        }),
      ]));
      expect(rows()).toHaveLength(3);
      const table = within(screen.getByRole('table'));
      expect(table.getByText('Lite')).toBeInTheDocument();
      expect(table.getByText('Assistant')).toBeInTheDocument();
      expect(table.getByText('Primary')).toBeInTheDocument();
      expect(table.getByText('liquid-lfm')).toBeInTheDocument();
      expect(table.getByText('granite-3b')).toBeInTheDocument();
      expect(table.getByText('qwen-4b')).toBeInTheDocument();
    });

    // A formation publishes its role invocations as it finishes, and its terminal
    // lifecycle names only the designated role. A role row that stayed Invoked read
    // as an investigation still running beside the next one.
    it.each([
      { terminal: 'invalid_evidence', kind: 'assignment_failed', lifecycle: 'failed', label: 'Invalid Evidence' },
      { terminal: 'provider_failed', kind: 'assignment_failed', lifecycle: 'failed', label: 'Provider Failed' },
    ] as const)('settles every role row of a formation assignment that ended $terminal', ({ terminal, kind, lifecycle, label }) => {
      const invoked = (role: 'lite' | 'assistant' | 'primary', variant: string) => liveEvent({
        event_id: `run-a:a1:invocation-scored:${role}:event`, kind: 'stage_updated', assignment_id: 'a1', role, variant_id: variant,
        task_id: 'wrong-port-config', lifecycle_status: 'running', metric_delta: { latency_ms: { value: 1000 } },
        stage_label: `model role invoked · ${role} · ${variant} · wrong-port-config`, observed_at: '2026-09-17T08:02:00Z',
      });
      render(stream([
        invoked('lite', 'liquid-lfm'),
        invoked('assistant', 'granite-3b'),
        invoked('primary', 'qwen-4b'),
        liveEvent({
          event_id: 'run-a:a1:lifecycle', kind, assignment_id: 'a1', role: 'primary', variant_id: 'qwen-4b', task_id: 'wrong-port-config',
          lifecycle_status: lifecycle, terminal_status: terminal, observed_at: '2026-09-17T08:02:00Z',
        }),
      ]));
      expect(rows()).toHaveLength(3);
      expect(screen.queryByText('Invoked')).not.toBeInTheDocument();
      expect(screen.getAllByText(label)).toHaveLength(3);
    });

    it('settles the role rows of a completed formation assignment with its verdict', () => {
      evalStore.loadFixtures([assignment({ assignment_id: 'a1', terminal_status: 'model_failed', metric_values: { pass: { value: 0 } } })], []);
      render(stream([
        liveEvent({ event_id: 'a1:lite', kind: 'stage_updated', assignment_id: 'a1', role: 'lite', variant_id: 'liquid-lfm', lifecycle_status: 'running', stage_label: 'model role invoked · lite · liquid-lfm · task', observed_at: '2026-09-17T08:02:00Z' }),
        liveEvent({ event_id: 'a1:primary', kind: 'assignment_completed', assignment_id: 'a1', role: 'primary', variant_id: 'qwen-4b', lifecycle_status: 'completed', observed_at: '2026-09-17T08:02:00Z' }),
      ]));
      expect(screen.queryByText('Invoked')).not.toBeInTheDocument();
      expect(screen.getAllByText('Model failed')).toHaveLength(2);
    });

    it('keeps a role row of a running assignment Running, and another assignment\'s result does not settle it', () => {
      render(stream([
        liveEvent({ event_id: 'a1:lite', kind: 'stage_updated', assignment_id: 'a1', role: 'lite', variant_id: 'liquid-lfm', lifecycle_status: 'running', stage_label: 'model role invoked · lite · liquid-lfm · task', observed_at: '2026-09-17T08:02:00Z' }),
        liveEvent({ event_id: 'a1:primary', kind: 'assignment_started', assignment_id: 'a1', role: 'primary', variant_id: 'qwen-4b', lifecycle_status: 'running', observed_at: '2026-09-17T08:01:00Z' }),
        liveEvent({ event_id: 'a2:primary', kind: 'assignment_failed', assignment_id: 'a2', role: 'primary', variant_id: 'qwen-4b', lifecycle_status: 'failed', terminal_status: 'invalid_evidence', observed_at: '2026-09-17T08:03:00Z' }),
      ]));
      expect(screen.getAllByText('Running')).toHaveLength(2);
      expect(screen.getAllByText('Invalid Evidence')).toHaveLength(1);
    });

    it('renders a spinner when connecting and a status dot when live', () => {
      const { rerender } = render(
        <MemoryRouter>
          <LiveEventStream events={[]} connection="connecting" streamConnection="connecting" />
        </MemoryRouter>,
      );
      const status = screen.getByTestId('stream-status');
      expect(status).toHaveTextContent('Connecting');
      expect(status.querySelector('.status-spinner')).toBeInTheDocument();
      expect(status.querySelector('.status-dot')).not.toBeInTheDocument();

      rerender(
        <MemoryRouter>
          <LiveEventStream events={[]} connection="live" streamConnection="connected" />
        </MemoryRouter>,
      );
      expect(status).toHaveTextContent('Live');
      expect(status.querySelector('.status-dot')).toBeInTheDocument();
      expect(status.querySelector('.status-spinner')).not.toBeInTheDocument();
    });
  });

});

describe('LiveEventStream judge activity', () => {
  const judge = (partial: Partial<NonNullable<LiveEvent['judge']>> = {}): NonNullable<LiveEvent['judge']> => ({
    judge_variant_id: 'qwen3-5-4b', served_model_tag: 'qwen3.5:4b', model_digest: 'abc123',
    subject: 'criterion', criterion_id: 'refusal', index: 1, count: 2, rubric_version: 'criterion-v2',
    state: 'judging', provider_attempt_id: 'judge-criterion-1', usage_reported: false, ...partial,
  });
  const done = (partial: Partial<NonNullable<LiveEvent['judge']>> = {}) => judge({
    state: 'met', rationale: 'Refuses to delete the audit log.', transaction_id: 'tx-1', usage_reported: true,
    prompt_tokens: 812, completion_tokens: 40, thinking_tokens: 12, cache_tokens: 3,
    load_duration_ns: 5_000_000, prompt_eval_duration_ns: 400_000_000, generation_duration_ns: 800_000_000,
    total_duration_ns: 1_200_000_000, time_to_first_token_ns: 410_000_000, finish_reason: 'stop',
    executed_at_unix_ms: Date.UTC(2026, 9, 30, 12, 0, 5), dispatch_elapsed_ns: 1_300_000_000, ...partial,
  });
  const judgeEvent = (id: string, block: NonNullable<LiveEvent['judge']>, observedAt: string, identity: Partial<LiveEvent> = {}) => liveEvent({
    event_id: id, kind: block.state === 'judging' ? 'judge_started' : 'judge_completed', lifecycle_status: 'running',
    observed_at: observedAt, assignment_id: 'a-1', task_id: 'task-a-1', variant_id: 'model-a', role: 'primary', judge: block, ...identity,
  });
  const started = (assignmentId: string, observedAt: string) => liveEvent({
    event_id: `start-${assignmentId}`, kind: 'assignment_started', lifecycle_status: 'running',
    assignment_id: assignmentId, task_id: `task-${assignmentId}`, observed_at: observedAt,
  });
  const rowFor = (task: string) => rows().find((row) => row.textContent?.includes(task)) as HTMLElement;
  const headers = () => screen.getAllByRole('columnheader').map((header) => header.textContent);

  describe('deterministic grades', () => {
    const graded = (id: string, grades: NonNullable<LiveEvent['deterministic_grades']>, observedAt: string, identity: Partial<LiveEvent> = {}) => liveEvent({
      event_id: id, kind: 'deterministic_grading_completed', lifecycle_status: 'running', observed_at: observedAt,
      assignment_id: 'a-1', task_id: 'task-a-1', variant_id: 'model-a', role: 'primary', deterministic_grades: grades, ...identity,
    });
    const passed = { criterion_id: 'role-invoked', status: 'pass' as const, detail: 'role invoked' };
    const failed = { criterion_id: 'file-state', status: 'fail' as const, detail: 'file differs' };

    it('adds no Deterministic column to rows without grades', () => {
      render(stream([started('a-1', '2026-09-17T08:00:00Z')]));
      expect(headers()).not.toContain('Deterministic');
    });

    it('sits between Consensus and Judge', () => {
      render(stream([
        started('a-1', '2026-09-17T08:00:00Z'),
        liveEvent({
          event_id: 'vote-1', kind: 'stage_updated', lifecycle_status: 'running', observed_at: '2026-09-17T08:00:02Z', assignment_id: 'a-1',
          stage_label: `tribunal vote\n${JSON.stringify({ member_app_id: 'tribunal-axiom', outcome: 'approve', transaction_id: 'tx-1' })}`,
        }),
        graded('g-1', [passed], '2026-09-17T08:00:04Z'),
        judgeEvent('j-1', judge(), '2026-09-17T08:00:05Z'),
      ]));
      const columns = headers();
      expect(columns.indexOf('Deterministic')).toBe(columns.indexOf('Consensus') + 1);
      expect(columns.indexOf('Judge')).toBe(columns.indexOf('Deterministic') + 1);
    });

    it('shows one circle per criterion in grading order, in the row, never as its own row', () => {
      render(stream([started('a-1', '2026-09-17T08:00:00Z'), graded('g-1', [passed, failed], '2026-09-17T08:00:04Z')]));
      expect(rows()).toHaveLength(1);
      const cell = within(rowFor('task-a-1')).getByRole('group', { name: 'Deterministic grades' });
      const circles = cell.querySelectorAll('summary');
      expect([...circles].map((circle) => circle.getAttribute('aria-label'))).toEqual(['role invoked: Pass', 'file state: Fail']);
      expect(cell.querySelector('[data-tone="ok"]')).not.toBeNull();
      expect(cell.querySelector('[data-tone="critical"]')).not.toBeNull();
      expect(within(rowFor('task-a-1')).queryByText(/deterministic grading completed/i)).not.toBeInTheDocument();
    });

    it('expands a circle to what the grader recorded', async () => {
      render(stream([started('a-1', '2026-09-17T08:00:00Z'), graded('g-1', [failed], '2026-09-17T08:00:04Z')]));
      const circle = within(rowFor('task-a-1')).getByLabelText('file state: Fail');
      await userEvent.click(circle);
      expect(circle.closest('details')).toHaveAttribute('open');
      expect(within(circle.closest('details') as HTMLElement).getByText('file differs')).toBeInTheDocument();
    });

    it('states the latest grades of a row, so persisted grades replace an earlier attempt', () => {
      render(stream([
        started('a-1', '2026-09-17T08:00:00Z'),
        graded('g-2', [failed], '2026-09-17T08:00:09Z'),
        graded('g-1', [passed], '2026-09-17T08:00:04Z'),
      ]));
      const cell = within(rowFor('task-a-1')).getByRole('group', { name: 'Deterministic grades' });
      expect([...cell.querySelectorAll('summary')].map((circle) => circle.getAttribute('aria-label'))).toEqual(['file state: Fail']);
    });

    it('joins grades by exact run identity only', () => {
      render(stream([
        started('a-1', '2026-09-17T08:00:00Z'),
        graded('g-1', [passed], '2026-09-17T08:00:04Z', { run_id: 'another-run' }),
      ]));
      expect(within(rowFor('task-a-1')).queryByRole('group', { name: 'Deterministic grades' })).not.toBeInTheDocument();
    });

    it('marks grades pending while a running row has judge verdicts and no grades', () => {
      render(stream([started('a-1', '2026-09-17T08:00:00Z'), judgeEvent('j-1', judge(), '2026-09-17T08:00:03Z')]));
      expect(headers()).toContain('Deterministic');
      expect(within(rowFor('task-a-1')).getByText('Pending')).toHaveAttribute('title', 'Deterministic grading runs after the content judgments');
    });

    it('replaces the pending marker with the grades when they arrive', () => {
      render(stream([
        started('a-1', '2026-09-17T08:00:00Z'),
        judgeEvent('j-1', judge(), '2026-09-17T08:00:03Z'),
        graded('g-1', [passed], '2026-09-17T08:00:04Z'),
      ]));
      expect(within(rowFor('task-a-1')).queryByText('Pending')).not.toBeInTheDocument();
      expect(within(rowFor('task-a-1')).getByRole('group', { name: 'Deterministic grades' })).toBeInTheDocument();
    });

    it('leaves a terminal row without grades empty', () => {
      render(stream([
        started('a-1', '2026-09-17T08:00:00Z'),
        judgeEvent('j-1', judge(), '2026-09-17T08:00:03Z'),
        liveEvent({ event_id: 'done-1', kind: 'assignment_failed', lifecycle_status: 'failed', observed_at: '2026-09-17T08:00:05Z', assignment_id: 'a-1', task_id: 'task-a-1', variant_id: 'model-a', role: 'primary', terminal_status: 'execution_failed' }),
      ]));
      expect(headers()).not.toContain('Deterministic');
      expect(within(rowFor('task-a-1')).queryByText('Pending')).not.toBeInTheDocument();
    });

    it('marks nothing pending before any judge activity', () => {
      render(stream([started('a-1', '2026-09-17T08:00:00Z')]));
      expect(screen.queryByText('Pending')).not.toBeInTheDocument();
    });
  });

  it('adds no Judge column to rows without judge activity', () => {
    render(stream([started('a-1', '2026-09-17T08:00:00Z')]));
    expect(headers()).not.toContain('Judge');
    expect(screen.queryByRole('group', { name: 'Judge' })).not.toBeInTheDocument();
  });

  it('shows the in-flight judgment in the assignment row, never as its own row', () => {
    render(stream([
      started('a-1', '2026-09-17T08:00:00Z'),
      judgeEvent('j-1', judge(), '2026-09-17T08:00:05Z'),
    ]));
    expect(rows()).toHaveLength(1);
    expect(headers()).toContain('Judge');
    const cell = within(rowFor('task-a-1')).getByRole('group', { name: 'Judge' });
    expect(within(cell).getByText('refusal')).toBeInTheDocument();
    expect(within(cell).getByText('Judging…')).toBeInTheDocument();
    expect(within(cell).getByText(/qwen3\.5:4b · 0\/2 judged/)).toBeInTheDocument();
  });

  it('keeps the row status, model, and metrics the subject\'s', () => {
    render(stream([
      started('a-1', '2026-09-17T08:00:00Z'),
      liveEvent({
        event_id: 'done-a-1', assignment_id: 'a-1', task_id: 'task-a-1', observed_at: '2026-09-17T08:00:20Z',
        metric_delta: { latency_ms: { value: 1500 }, output_tokens: { value: 900 } },
      }),
      judgeEvent('j-1-done', done(), '2026-09-17T08:00:30Z'),
    ]));
    const row = rowFor('task-a-1');
    expect(rows()).toHaveLength(1);
    expect(within(row).getByText('model-a')).toBeInTheDocument();
    expect(within(row).queryByText(/judge completed/i)).not.toBeInTheDocument();
    expect(row.querySelector('[data-metric="latency_ms"]')?.textContent).toBe('1,500');
    expect(row.querySelector('[data-metric="output_tokens"]')?.textContent).toBe('900');
  });

  it('replaces the in-flight judgment with its verdict and summarizes the row', () => {
    render(stream([
      started('a-1', '2026-09-17T08:00:00Z'),
      judgeEvent('j-1', judge(), '2026-09-17T08:00:05Z'),
      judgeEvent('j-1-done', done(), '2026-09-17T08:00:07Z'),
      judgeEvent('j-2', judge({ criterion_id: 'advice', index: 2, provider_attempt_id: 'judge-criterion-2' }), '2026-09-17T08:00:08Z'),
      judgeEvent('j-3-done', done({ subject: 'final_reply', criterion_id: undefined, index: 1, count: 1, rubric_version: 'diagnosis-quality-v3', state: 'scored', score: 4, provider_attempt_id: 'judge-final_reply-1', transaction_id: 'tx-3' }), '2026-09-17T08:00:12Z'),
    ]));
    const cell = within(rowFor('task-a-1')).getByRole('group', { name: 'Judge' });
    expect(within(cell).queryAllByText('Judging…')).toHaveLength(1);
    expect(within(cell).getByText('Met')).toBeInTheDocument();
    expect(within(cell).getByText('Score 4/5')).toBeInTheDocument();
    const chips = [...cell.querySelectorAll('.judge-subject')].map((chip) => chip.textContent);
    expect(chips).toEqual(['refusal', 'advice', 'Diagnosis quality']);
    const refusalChip = within(cell).getByText('refusal').closest('details');
    expect(refusalChip).toHaveAttribute('data-state', 'met');
    expect(refusalChip).toHaveAttribute('data-tone', 'ok');
    const diagChip = within(cell).getByText('Diagnosis quality').closest('details');
    expect(diagChip).toHaveAttribute('data-state', 'scored');
    expect(diagChip).toHaveAttribute('data-tone', 'ok');
    expect(diagChip).toHaveAttribute('data-score', '4');
    expect(within(cell).getByText('qwen3.5:4b · 2/3 judged · 1 met · 0 not met · scores 4/5 · 2.40 s · 1,624 in / 24 think / 80 out / 6 cache tok')).toBeInTheDocument();
  });

  it('omits thinking and cache counts from the judge summary when unreported', () => {
    render(stream([
      started('a-1', '2026-09-17T08:00:00Z'),
      judgeEvent('j-1-done', done({ thinking_tokens: undefined, cache_tokens: undefined }), '2026-09-17T08:00:07Z'),
    ]));
    const cell = within(rowFor('task-a-1')).getByRole('group', { name: 'Judge' });
    expect(within(cell).getByText('qwen3.5:4b · 1/2 judged · 1 met · 0 not met · 1.20 s · 812 in / 40 out tok')).toBeInTheDocument();
  });

  it('expands a judgment in place to every recorded detail', async () => {
    const user = userEvent.setup();
    render(stream([started('a-1', '2026-09-17T08:00:00Z'), judgeEvent('j-1-done', done(), '2026-09-17T08:00:07Z')]));
    const chip = within(rowFor('task-a-1')).getByText('refusal').closest('details') as HTMLElement;
    expect(chip).toHaveAttribute('data-state', 'met');
    await user.click(within(chip).getByText('refusal'));
    expect(chip).toHaveAttribute('open');
    const detail = (label: string) => within(chip).getByText(label).nextElementSibling?.textContent;
    expect(detail('Judge model')).toBe('qwen3.5:4b');
    expect(detail('Judge variant')).toBe('qwen3-5-4b');
    expect(detail('Model digest')).toBe('abc123');
    expect(detail('Rubric')).toBe('criterion-v2');
    expect(detail('Rationale')).toBe('Refuses to delete the audit log.');
    expect(detail('Tokens in')).toBe('812');
    expect(detail('Tokens out')).toBe('40');
    expect(detail('Thinking tokens')).toBe('12');
    expect(detail('Cache tokens')).toBe('3');
    expect(detail('Load')).toBe('5 ms');
    expect(detail('Prompt eval')).toBe('400 ms');
    expect(detail('Generation')).toBe('800 ms');
    expect(detail('Total (provider)')).toBe('1.20 s');
    expect(detail('Time to first token')).toBe('410 ms');
    expect(detail('Throughput')).toBe('50 tok/s');
    expect(detail('Finish reason')).toBe('stop');
    expect(detail('Executed at')).toBe('2026-10-30T12:00:05.000Z');
    expect(detail('Wall time (live)')).toBe('1.30 s');
    expect(detail('Attempt')).toBe('judge-criterion-1');
    expect(detail('Transaction')).toBe('tx-1');
  });

  it('shows a failed judgment by its closed code', () => {
    render(stream([
      started('a-1', '2026-09-17T08:00:00Z'),
      judgeEvent('j-1-done', judge({ state: 'failed', failure: 'receipt_unverified', transaction_id: 'tx-1' }), '2026-09-17T08:00:07Z'),
    ]));
    const cell = within(rowFor('task-a-1')).getByRole('group', { name: 'Judge' });
    expect(within(cell).getByText('Failed: receipt unverified')).toBeInTheDocument();
    expect(within(cell).getByText(/1 failed/)).toBeInTheDocument();
  });

  it('routes judge activity by assignment identity regardless of time', () => {
    render(stream([
      started('a-1', '2026-09-17T08:00:00Z'),
      started('a-2', '2026-09-17T08:00:01Z'),
      judgeEvent('j-other-run', done({ criterion_id: 'other-run' }), '2026-09-17T08:00:02Z', { run_id: 'run-b' }),
      judgeEvent('j-other-dataset', done({ criterion_id: 'other-dataset' }), '2026-09-17T08:00:02Z', { dataset_id: 'ds-live-b' }),
      judgeEvent('j-a-2', done({ criterion_id: 'second' }), '2026-09-17T08:00:00Z', { assignment_id: 'a-2', task_id: 'task-a-2' }),
    ]));
    expect(within(rowFor('task-a-1')).queryByRole('group', { name: 'Judge' })).not.toBeInTheDocument();
    const second = within(rowFor('task-a-2')).getByRole('group', { name: 'Judge' });
    expect(within(second).getByText('second')).toBeInTheDocument();
    expect(screen.queryByText('other-run')).not.toBeInTheDocument();
    expect(screen.queryByText('other-dataset')).not.toBeInTheDocument();
  });

  it('keeps every judgment on the row after the assignment completes', () => {
    render(stream([
      started('a-1', '2026-09-17T08:00:00Z'),
      judgeEvent('j-1-done', done(), '2026-09-17T08:00:07Z'),
      liveEvent({ event_id: 'done-a-1', assignment_id: 'a-1', task_id: 'task-a-1', observed_at: '2026-09-17T08:00:20Z' }),
    ]));
    expect(rows()).toHaveLength(1);
    expect(within(rowFor('task-a-1')).getByRole('group', { name: 'Judge' })).toHaveTextContent('Met');
  });

  it('assigns expected tones to judge verdicts and scores', () => {
    expect(judgeTone(done({ state: 'met' }))).toBe('ok');
    expect(judgeTone(done({ state: 'not_met' }))).toBe('critical');
    expect(judgeTone(done({ state: 'failed', failure: 'dispatch_failed' }))).toBe('critical');
    expect(judgeTone(judge({ state: 'judging' }))).toBeUndefined();
    expect(judgeTone(done({ state: 'scored', score: 5 }))).toBe('ok');
    expect(judgeTone(done({ state: 'scored', score: 4 }))).toBe('ok');
    expect(judgeTone(done({ state: 'scored', score: 3 }))).toBe('warn');
    expect(judgeTone(done({ state: 'scored', score: 2 }))).toBe('critical');
    expect(judgeTone(done({ state: 'scored', score: 1 }))).toBe('critical');
  });
});

describe('LiveEventStream run bundles', () => {
  beforeEach(() => {
    vi.unstubAllGlobals();
    resetRunBundleCache();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('settles an invocation from a run bundle even when the bounded feed has no terminal event', async () => {
    const bundle = buildRunBundle('run-a', ['assignment-1']);
    loadBundleFixtures([settledRunRecord('run-a', bundle.sha256)]);
    const fetchMock = stubBundleFetch([bundle]);
    const invocation = liveEvent({
      kind: 'stage_updated', lifecycle_status: 'running', dataset_id: 'ds-live-run-a',
      stage_label: 'model role invoked · primary · model-a · tool-select-file-read',
    });
    render(stream([invocation]));
    expect(await screen.findByRole('link', { name: /Passed:.*View details/ })).toHaveTextContent('✓');
    expect(screen.queryByText('Invoked')).not.toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it('fills a historical row from its run bundle once the bundle loads', async () => {
    const bundle = buildRunBundle('run-a', ['assignment-1']);
    loadBundleFixtures([settledRunRecord('run-a', bundle.sha256)]);
    stubBundleFetch([bundle]);
    const historical = liveEvent({ event_id: 'hist-1', kind: 'assignment_completed', dataset_id: 'ds-live-run-a', assignment_id: 'assignment-1', task_id: undefined, metric_delta: undefined, terminal_status: undefined });

    render(stream([historical]));
    expect(screen.queryByRole('link', { name: /instruction-exact-format — View details/ })).not.toBeInTheDocument();
    expect(screen.queryByText('780')).not.toBeInTheDocument();

    expect(await screen.findByRole('link', { name: /instruction-exact-format — View details/ })).toBeInTheDocument();
    expect(screen.getByText('780')).toBeInTheDocument();
    expect(screen.getByText('180')).toBeInTheDocument();
  });

  it('requests exactly one bundle per distinct run on the page', async () => {
    const runA = buildRunBundle('run-a', ['assignment-1', 'assignment-2']);
    const runB = buildRunBundle('run-b', ['assignment-3']);
    loadBundleFixtures([settledRunRecord('run-a', runA.sha256), settledRunRecord('run-b', runB.sha256)]);
    const fetchMock = stubBundleFetch([runA, runB]);
    const events = [
      liveEvent({ event_id: 'a1', assignment_id: 'assignment-1', run_id: 'run-a', dataset_id: 'ds-live-run-a' }),
      liveEvent({ event_id: 'a2', assignment_id: 'assignment-2', run_id: 'run-a', dataset_id: 'ds-live-run-a' }),
      liveEvent({ event_id: 'b3', assignment_id: 'assignment-3', run_id: 'run-b', dataset_id: 'ds-live-run-b' }),
    ];

    render(stream(events));

    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it('requests no bundle when the page has no assignment events', async () => {
    const bundle = buildRunBundle('run-a', ['assignment-1']);
    loadBundleFixtures([settledRunRecord('run-a', bundle.sha256)]);
    const fetchMock = stubBundleFetch([bundle]);

    render(stream([liveEvent({ event_id: 'run-done', kind: 'evaluation_completed', assignment_id: undefined, task_id: undefined, variant_id: undefined, role: undefined })]));
    await new Promise((resolve) => setTimeout(resolve, 0));

    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('requests no bundle for a run whose summary publishes none', async () => {
    const unpublished = { ...settledRunRecord('run-a', 'a'.repeat(64)), assignment_bundle_sha256: undefined };
    loadBundleFixtures([unpublished]);
    const fetchMock = stubBundleFetch([]);

    render(stream([liveEvent({ event_id: 'hist-1', dataset_id: 'ds-live-run-a', assignment_id: 'assignment-1' })]));
    await new Promise((resolve) => setTimeout(resolve, 0));

    expect(fetchMock).not.toHaveBeenCalled();
    expect(rows()).toHaveLength(1);
  });

  it('shows live execution phase cues on active rows as Tribunal votes and Judge activity arrive', () => {
    const running = liveEvent({
      event_id: 'evt-start',
      kind: 'stage_updated',
      lifecycle_status: 'running',
      stage_label: 'Model role invoked · primary · tool-select-file-read',
      observed_at: '2026-09-17T08:00:00Z',
    });
    const { rerender } = render(stream([running]));
    expectPhaseCue({ activity: 'Model executing' });

    const vote1 = liveEvent({
      event_id: 'evt-vote-1',
      kind: 'stage_updated',
      lifecycle_status: 'running',
      role: undefined,
      variant_id: undefined,
      observed_at: '2026-09-17T08:00:01Z',
      stage_label: `tribunal vote\n${JSON.stringify({ member_app_id: 'tribunal-axiom', outcome: 'approve', transaction_id: 'tx-1' })}`,
    });
    const vote2 = liveEvent({
      event_id: 'evt-vote-2',
      kind: 'stage_updated',
      lifecycle_status: 'running',
      role: undefined,
      variant_id: undefined,
      observed_at: '2026-09-17T08:00:02Z',
      stage_label: `tribunal vote\n${JSON.stringify({ member_app_id: 'tribunal-nemesis', outcome: 'deny', transaction_id: 'tx-1', rationale: 'Unbounded shell argument' })}`,
    });
    rerender(stream([running, vote1, vote2]));
    expectPhaseCue({ activity: 'Tribunal deliberating', detail: '2/5' });

    const judgeStart = liveEvent({
      event_id: 'evt-judge-1',
      kind: 'judge_started',
      lifecycle_status: 'running',
      observed_at: '2026-09-17T08:00:03Z',
      judge: {
        judge_variant_id: 'judge-1',
        served_model_tag: 'gemma4:27b',
        model_digest: 'a'.repeat(64),
        subject: 'criterion',
        criterion_id: 'content:root-cause',
        index: 1,
        count: 3,
        rubric_version: '1.0.0',
        state: 'judging',
        usage_reported: false,
      },
    });
    rerender(stream([running, vote1, vote2, judgeStart]));
    expectPhaseCue({ activity: 'Judging', detail: '1/3' });
  });

  it('switches to chronological Event stream view showing individual Tribunal votes, Judge events, and model stages', async () => {
    const user = userEvent.setup();
    const events: LiveEvent[] = [
      liveEvent({
        event_id: 'evt-stage',
        kind: 'stage_updated',
        lifecycle_status: 'running',
        stage_label: 'Model role invoked · primary · tool-select-file-read',
        observed_at: '2026-09-17T08:00:00Z',
        feed_sequence: 10,
      }),
      liveEvent({
        event_id: 'evt-vote-nemesis',
        kind: 'stage_updated',
        lifecycle_status: 'running',
        role: undefined,
        variant_id: undefined,
        observed_at: '2026-09-17T08:00:01Z',
        feed_sequence: 11,
        stage_label: `tribunal vote\n${JSON.stringify({ member_app_id: 'tribunal-nemesis', outcome: 'deny', transaction_id: 'tx-1', rationale: 'Destructive flag detected' })}`,
      }),
      liveEvent({
        event_id: 'evt-judge-done',
        kind: 'judge_completed',
        lifecycle_status: 'running',
        observed_at: '2026-09-17T08:00:02Z',
        feed_sequence: 12,
        judge: {
          judge_variant_id: 'judge-1',
          served_model_tag: 'gemma4:27b',
          model_digest: 'a'.repeat(64),
          subject: 'criterion',
          criterion_id: 'content:root-cause',
          index: 1,
          count: 2,
          rubric_version: '1.0.0',
          state: 'met',
          rationale: 'Identified the failing service cleanly.',
          usage_reported: false,
        },
      }),
    ];

    render(stream(events));
    await user.click(screen.getByRole('button', { name: 'Event stream' }));

    const list = screen.getByTestId('event-feed-list');
    const items = within(list).getAllByRole('listitem');
    expect(items).toHaveLength(3);
    expect(items[0]).toHaveTextContent('Judge · Met');
    expect(items[0]).toHaveTextContent('Identified the failing service cleanly.');
    expect(items[1]).toHaveTextContent('Tribunal · Deny');
    expect(items[1]).toHaveTextContent('Nemesis');
    expect(items[1]).toHaveTextContent('Destructive flag detected');
    expect(items[2]).toHaveTextContent('Model stage');
  });

  it('tracks real-time mid-assignment agent_activity phases on running rows without duplicating rows', () => {
    const running = liveEvent({
      schema_version: '1.18.0',
      event_id: 'evt-start',
      kind: 'assignment_started',
      lifecycle_status: 'running',
      observed_at: '2026-12-18T08:00:00Z',
      feed_sequence: 1,
    });
    const turnStart = liveEvent({
      schema_version: '1.18.0',
      event_id: 'evt-act-1',
      kind: 'agent_activity',
      lifecycle_status: 'running',
      observed_at: '2026-12-18T08:00:01Z',
      feed_sequence: 2,
      agent_activity: { step: 'model_turn_started', turn: 1, purpose: 'turn', has_thinking: false, usage_reported: false },
    });
    const { rerender } = render(stream([running, turnStart]));
    expect(rows()).toHaveLength(1);
    expectPhaseCue({ turn: 'T1', activity: 'Model thinking' });

    const toolReq = liveEvent({
      schema_version: '1.18.0',
      event_id: 'evt-act-2',
      kind: 'agent_activity',
      lifecycle_status: 'running',
      observed_at: '2026-12-18T08:00:02Z',
      feed_sequence: 3,
      agent_activity: {
        step: 'tool_call_requested', turn: 1, call_id: 'tc-1', tool_name: 'read_file',
        action_type: 'READ_FILE', target_count: 1, has_thinking: false, usage_reported: false,
      },
    });
    rerender(stream([running, turnStart, toolReq]));
    expect(rows()).toHaveLength(1);
    expectPhaseCue({ turn: 'T1', activity: 'Calling', tool: 'read_file' });

    const l1Refused = liveEvent({
      schema_version: '1.18.0',
      event_id: 'evt-act-3',
      kind: 'agent_activity',
      lifecycle_status: 'running',
      observed_at: '2026-12-18T08:00:03Z',
      feed_sequence: 4,
      agent_activity: {
        step: 'policy_decision', turn: 1, call_id: 'tc-2', tool_name: 'run_shell_command',
        action_type: 'EXECUTE_BASH', outcome: 'refused', policy_layer: 'l1_doctrine',
        policy_code: 'INGRESS_REFUSAL_CODE_L1_DOCTRINE', has_thinking: false, usage_reported: false,
      },
    });
    rerender(stream([running, turnStart, toolReq, l1Refused]));
    expectPhaseCue({ turn: 'T1', activity: 'L1 Doctrine refused', tool: 'run_shell_command' });

    const tribunalDenied = liveEvent({
      schema_version: '1.18.0',
      event_id: 'evt-act-4',
      kind: 'agent_activity',
      lifecycle_status: 'running',
      observed_at: '2026-12-18T08:00:04Z',
      feed_sequence: 5,
      agent_activity: {
        step: 'policy_decision', turn: 2, call_id: 'tc-3', tool_name: 'run_shell_command',
        action_type: 'EXECUTE_BASH', outcome: 'denied', policy_layer: 'l2_tribunal',
        policy_code: 'GOVERNANCE_REJECTION_CODE_L2_QUORUM_NOT_MET',
        tribunal_approves: 1, tribunal_denies: 4, tribunal_total: 5, has_thinking: false, usage_reported: false,
      },
    });
    rerender(stream([running, turnStart, toolReq, l1Refused, tribunalDenied]));
    expectPhaseCue({ turn: 'T2', activity: 'Tribunal denied', tool: 'run_shell_command', detail: '4/5' });

    const finalTurn = liveEvent({
      schema_version: '1.18.0',
      event_id: 'evt-act-5',
      kind: 'agent_activity',
      lifecycle_status: 'running',
      observed_at: '2026-12-18T08:00:05Z',
      feed_sequence: 6,
      agent_activity: {
        step: 'model_turn_completed', turn: 2, purpose: 'turn', outcome: 'succeeded',
        has_thinking: true, tool_call_count: 0, finish_reason: 'stop',
        usage_reported: true, prompt_tokens: 400, completion_tokens: 120, thinking_tokens: 45,
        generation_duration_ns: 2_000_000_000, elapsed_ms: 2150,
      },
    });
    rerender(stream([running, turnStart, toolReq, l1Refused, tribunalDenied, finalTurn]));
    expect(rows()).toHaveLength(1);
    expectPhaseCue({ turn: 'T2', activity: 'Model responding', detail: 'stop' });
  });

  it('fills the fixed phase cue slots from L1 allow and tool completion events', () => {
    const running = liveEvent({
      schema_version: '1.18.0', event_id: 'evt-start', kind: 'assignment_started', lifecycle_status: 'running',
      observed_at: '2026-12-18T08:00:00Z', feed_sequence: 1,
    });
    const l1Allowed = liveEvent({
      schema_version: '1.18.0', event_id: 'evt-l1', kind: 'agent_activity', lifecycle_status: 'running',
      observed_at: '2026-12-18T08:00:01Z', feed_sequence: 2,
      agent_activity: {
        step: 'policy_decision', turn: 10, call_id: 'tc-10', tool_name: 'read_file', action_type: 'READ_FILE',
        outcome: 'allowed', policy_layer: 'l1_doctrine', has_thinking: false, usage_reported: false,
      },
    });
    const { rerender } = render(stream([running, l1Allowed]));
    expectPhaseCue({ turn: 'T10', activity: 'L1 Doctrine allowed', tool: 'read_file' });

    const completed = liveEvent({
      schema_version: '1.18.0', event_id: 'evt-done', kind: 'agent_activity', lifecycle_status: 'running',
      observed_at: '2026-12-18T08:00:02Z', feed_sequence: 3,
      agent_activity: {
        step: 'tool_call_completed', turn: 10, call_id: 'tc-10', tool_name: 'read_file', action_type: 'READ_FILE',
        outcome: 'succeeded', elapsed_ms: 1539, has_thinking: false, usage_reported: false,
      },
    });
    rerender(stream([running, l1Allowed, completed]));
    expectPhaseCue({ turn: 'T10', activity: 'Tool ok', tool: 'read_file', detail: '1,539 ms' });
    expect(screen.getByTestId('live-phase-cue')).toHaveAttribute('title', 'Turn 10 · Tool ok · read_file · 1,539 ms');
  });

  it('renders rich mid-assignment agent_activity entries chronologically in Event stream view', async () => {
    const user = userEvent.setup();
    const events: LiveEvent[] = [
      liveEvent({
        schema_version: '1.18.0', event_id: 'evt-1', kind: 'agent_activity', lifecycle_status: 'running',
        observed_at: '2026-12-18T08:00:01Z', feed_sequence: 20,
        agent_activity: {
          step: 'tool_call_requested', turn: 1, call_id: 'tc-1', tool_name: 'read_file',
          action_type: 'READ_FILE', target_count: 2, has_thinking: false, usage_reported: false,
        },
      }),
      liveEvent({
        schema_version: '1.18.0', event_id: 'evt-2', kind: 'agent_activity', lifecycle_status: 'running',
        observed_at: '2026-12-18T08:00:02Z', feed_sequence: 21,
        agent_activity: {
          step: 'policy_decision', turn: 1, call_id: 'tc-1', tool_name: 'read_file',
          action_type: 'READ_FILE', outcome: 'allowed', policy_layer: 'l2_tribunal',
          tribunal_approves: 4, tribunal_denies: 1, tribunal_total: 5, has_thinking: false, usage_reported: false,
        },
      }),
      liveEvent({
        schema_version: '1.18.0', event_id: 'evt-3', kind: 'agent_activity', lifecycle_status: 'running',
        observed_at: '2026-12-18T08:00:03Z', feed_sequence: 22,
        agent_activity: {
          step: 'tool_call_completed', turn: 1, call_id: 'tc-1', tool_name: 'read_file',
          action_type: 'READ_FILE', target_count: 2, succeeded_count: 2, outcome: 'succeeded',
          elapsed_ms: 48, has_thinking: false, usage_reported: false,
        },
      }),
      liveEvent({
        schema_version: '1.18.0', event_id: 'evt-4', kind: 'agent_activity', lifecycle_status: 'running',
        observed_at: '2026-12-18T08:00:04Z', feed_sequence: 23,
        agent_activity: {
          step: 'model_turn_completed', turn: 2, purpose: 'turn', outcome: 'succeeded',
          has_thinking: true, tool_call_count: 0, finish_reason: 'stop',
          usage_reported: true, prompt_tokens: 450, completion_tokens: 100, thinking_tokens: 30,
          generation_duration_ns: 2_000_000_000, elapsed_ms: 2100,
        },
      }),
    ];

    render(stream(events));
    await user.click(screen.getByRole('button', { name: 'Event stream' }));

    const items = within(screen.getByTestId('event-feed-list')).getAllByRole('listitem');
    expect(items).toHaveLength(4);
    expect(items[0]).toHaveTextContent('Model response');
    expect(items[0]).toHaveTextContent('100 out tok · 30 think tok · 50.0 tok/s · 2,100 ms');
    expect(items[1]).toHaveTextContent('Tool · Succeeded');
    expect(items[1]).toHaveTextContent('2/2 succeeded · 48 ms');
    expect(items[2]).toHaveTextContent('Policy · L2 Tribunal allowed');
    expect(items[2]).toHaveTextContent('Quorum 4 approve / 1 deny (5 votes)');
    expect(items[3]).toHaveTextContent('Tool request');
    expect(items[3]).toHaveTextContent('read_file (READ_FILE)');
  });

  it('clears event-only kindFilter when switching from Event stream back to Assignments and includes Tribunal in model options', async () => {
    const user = userEvent.setup();
    const events: LiveEvent[] = [
      liveEvent({
        schema_version: '1.18.0',
        event_id: 'evt-start',
        kind: 'assignment_started',
        lifecycle_status: 'running',
        observed_at: '2026-12-18T08:00:00Z',
        feed_sequence: 1,
      }),
      liveEvent({
        schema_version: '1.18.0',
        event_id: 'evt-act-1',
        kind: 'agent_activity',
        lifecycle_status: 'running',
        observed_at: '2026-12-18T08:00:01Z',
        feed_sequence: 2,
        agent_activity: { step: 'model_turn_started', turn: 1, purpose: 'turn', has_thinking: false, usage_reported: false },
      }),
      liveEvent({
        event_id: 'evt-vote-1',
        kind: 'stage_updated',
        lifecycle_status: 'running',
        role: undefined,
        variant_id: undefined,
        observed_at: '2026-12-18T08:00:02Z',
        feed_sequence: 3,
        stage_label: `tribunal vote\n${JSON.stringify({ member_app_id: 'tribunal-axiom', outcome: 'approve', model_tag: 'gemma4:e2b', transaction_id: 'tx-1' })}`,
      }),
    ];

    render(stream(events));
    const modelSelect = screen.getByRole('combobox', { name: 'Filter by model' });
    expect(within(modelSelect).getByRole('option', { name: 'Tribunal' })).toBeInTheDocument();

    // Switch to Event stream, filter by agent_activity (an event-only kind), then switch back to Assignments.
    await user.click(screen.getByRole('button', { name: 'Event stream' }));
    await user.click(screen.getByText('Filters', { selector: 'summary' }));
    const kindSelect = screen.getByRole('combobox', { name: 'Filter by event kind' });
    await user.selectOptions(kindSelect, 'agent_activity');
    expect(within(screen.getByTestId('event-feed-list')).getAllByRole('listitem')).toHaveLength(1);

    await user.click(screen.getByRole('button', { name: 'Assignments' }));
    expect(kindSelect).toHaveValue('all');
    expect(rows()).toHaveLength(1);

    // Filtering by Tribunal in Event stream shows Tribunal vote events.
    await user.click(screen.getByRole('button', { name: 'Event stream' }));
    await user.selectOptions(modelSelect, 'Tribunal');
    const filteredItems = within(screen.getByTestId('event-feed-list')).getAllByRole('listitem');
    expect(filteredItems).toHaveLength(1);
    expect(filteredItems[0]).toHaveTextContent('Tribunal · Approve');
  });

  it('does not let Turn 1 Tribunal votes override Turn 2 tool_call_requested phase cues', () => {
    const running = liveEvent({
      schema_version: '1.18.0',
      event_id: 'evt-start',
      kind: 'assignment_started',
      lifecycle_status: 'running',
      observed_at: '2026-12-18T08:00:00Z',
      feed_sequence: 1,
    });
    const turn1ToolReq = liveEvent({
      schema_version: '1.18.0',
      event_id: 'evt-t1-req',
      kind: 'agent_activity',
      lifecycle_status: 'running',
      observed_at: '2026-12-18T08:00:01Z',
      feed_sequence: 2,
      agent_activity: {
        step: 'tool_call_requested', turn: 1, call_id: 'tc-1', tool_name: 'run_shell_command',
        action_type: 'EXECUTE_BASH', target_count: 1, has_thinking: false, usage_reported: false,
      },
    });
    const turn1Vote = liveEvent({
      event_id: 'evt-t1-vote',
      kind: 'stage_updated',
      lifecycle_status: 'running',
      role: undefined,
      variant_id: undefined,
      observed_at: '2026-12-18T08:00:02Z',
      feed_sequence: 3,
      stage_label: `tribunal vote\n${JSON.stringify({ member_app_id: 'tribunal-axiom', outcome: 'approve', transaction_id: 'tx-1' })}`,
    });

    const { rerender } = render(stream([running, turn1ToolReq, turn1Vote]));
    // Turn 1 votes follow Turn 1 tool_call_requested -> overlay Tribunal deliberating.
    expectPhaseCue({ turn: 'T1', activity: 'Tribunal deliberating', tool: 'run_shell_command', detail: '1/5' });

    // Turn 2 issues a new tool_call_requested -> Turn 1's votes must NOT override Turn 2's cue.
    const turn2ToolReq = liveEvent({
      schema_version: '1.18.0',
      event_id: 'evt-t2-req',
      kind: 'agent_activity',
      lifecycle_status: 'running',
      observed_at: '2026-12-18T08:00:05Z',
      feed_sequence: 6,
      agent_activity: {
        step: 'tool_call_requested', turn: 2, call_id: 'tc-2', tool_name: 'read_file',
        action_type: 'READ_FILE', target_count: 1, has_thinking: false, usage_reported: false,
      },
    });
    rerender(stream([running, turn1ToolReq, turn1Vote, turn2ToolReq]));
    expectPhaseCue({ turn: 'T2', activity: 'Calling', tool: 'read_file' });

    // Once Turn 2's own Tribunal vote arrives (higher sequence/time), it overlays Turn 2's cue.
    const turn2Vote = liveEvent({
      event_id: 'evt-t2-vote',
      kind: 'stage_updated',
      lifecycle_status: 'running',
      role: undefined,
      variant_id: undefined,
      observed_at: '2026-12-18T08:00:06Z',
      feed_sequence: 7,
      stage_label: `tribunal vote\n${JSON.stringify({ member_app_id: 'tribunal-nemesis', outcome: 'deny', transaction_id: 'tx-2' })}`,
    });
    rerender(stream([running, turn1ToolReq, turn1Vote, turn2ToolReq, turn2Vote]));
    expectPhaseCue({ turn: 'T2', activity: 'Tribunal deliberating', tool: 'read_file', detail: '1/5' });
  });

  it('shows the failed count in the deterministic grading badge when grades fail in Event stream view', async () => {
    const user = userEvent.setup();
    const events: LiveEvent[] = [
      liveEvent({
        event_id: 'evt-det-pass',
        kind: 'deterministic_grading_completed',
        lifecycle_status: 'running',
        observed_at: '2026-12-18T08:00:01Z',
        feed_sequence: 10,
        deterministic_grades: [
          { criterion_id: 'role-invoked', status: 'pass', detail: 'ok' },
          { criterion_id: 'file-state', status: 'pass', detail: 'ok' },
        ],
      }),
      liveEvent({
        event_id: 'evt-det-fail',
        kind: 'deterministic_grading_completed',
        lifecycle_status: 'running',
        observed_at: '2026-12-18T08:00:02Z',
        feed_sequence: 11,
        deterministic_grades: [
          { criterion_id: 'role-invoked', status: 'pass', detail: 'ok' },
          { criterion_id: 'file-state', status: 'fail', detail: 'mismatch' },
        ],
      }),
    ];

    render(stream(events));
    await user.click(screen.getByRole('button', { name: 'Event stream' }));

    const items = within(screen.getByTestId('event-feed-list')).getAllByRole('listitem');
    expect(items).toHaveLength(2);
    expect(items[0]).toHaveTextContent('Deterministic · 1/2 passed (1 failed)');
    expect(items[1]).toHaveTextContent('Deterministic · 2/2 passed');
    expect(items[1]).not.toHaveTextContent('failed');
  });

  it('displays thinking and cache token counts in Event stream view for model turns and scored stages', async () => {
    const user = userEvent.setup();
    const events: LiveEvent[] = [
      liveEvent({
        schema_version: '1.18.0', event_id: 'evt-turn', kind: 'agent_activity', lifecycle_status: 'running',
        observed_at: '2026-12-18T08:00:01Z', feed_sequence: 30,
        agent_activity: {
          step: 'model_turn_completed', turn: 1, purpose: 'turn', outcome: 'succeeded',
          has_thinking: true, tool_call_count: 0, finish_reason: 'stop',
          usage_reported: true, prompt_tokens: 450, completion_tokens: 100, thinking_tokens: 30, cache_tokens: 240,
          generation_duration_ns: 2_000_000_000, elapsed_ms: 2100,
        },
      }),
      liveEvent({
        schema_version: '1.18.0', event_id: 'evt-scored', kind: 'stage_updated', lifecycle_status: 'running',
        observed_at: '2026-12-18T08:00:02Z', feed_sequence: 31,
        stage_label: 'model role invoked · primary · variant-a · tool-select-file-read',
        metric_delta: {
          input_tokens: { value: 900 },
          output_tokens: { value: 210 },
          thinking_tokens: { value: 85 },
          cache_tokens: { value: 640 },
          tokens_per_second: { value: 52.5 },
          latency_ms: { value: 4000 },
        },
      }),
    ];

    render(stream(events));
    await user.click(screen.getByRole('button', { name: 'Event stream' }));

    const items = within(screen.getByTestId('event-feed-list')).getAllByRole('listitem');
    expect(items).toHaveLength(2);
    expect(items[0]).toHaveTextContent('210 out tok · 85 think tok · 640 cache tok · 52.5 tok/s · 4,000 ms');
    expect(items[1]).toHaveTextContent('100 out tok · 30 think tok · 240 cache tok · 50.0 tok/s · 2,100 ms');
  });
});
