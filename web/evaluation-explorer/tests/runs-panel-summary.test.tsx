// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import type { CatalogSnapshot, EvaluationSummary, ModelSummary, SnapshotRecord } from '../src/contract/types';
import { evalStore } from '../src/state/store';
import { RunsPanel } from '../src/components/RunsPanel';

const datasetId = 'ds-formation-settled';
const runId = 'run-formation-settled';

const settledFormation: EvaluationSummary = {
  schema_version: '1.4.0',
  kind: 'evaluation_summary',
  dataset_id: datasetId,
  quality_state: 'exploratory_verified',
  observed_at: '2026-10-01T12:00:00Z',
  run_id: runId,
  campaign_id: 'settled-formation',
  suite_id: 'default-suite',
  arm: 'formation',
  evaluation_unit: 'system',
  lifecycle_state: 'completed',
  run_status: 'completed',
  assignment_total: 10,
  assignment_completed: 9,
  assignment_failed: 1,
  terminal_outcomes: { completed: 5, model_failed: 4, grader_failed: 0, invalid_evidence: 1, stopped: 0, provider_failed: 0, execution_failed: 0, escalated: 0 },
  started_at: '2026-10-01T10:00:00Z',
  ended_at: '2026-10-01T11:00:00Z',
  verifier_state: 'not_applicable',
  headline_metrics: {},
  model_role_mapping: { primary: 'model-primary', assistant: 'model-assistant', lite: 'model-lite' },
} as EvaluationSummary;

function roleSummary(
  role: 'primary' | 'assistant' | 'lite',
  variantId: string,
  outcomes: { completed: number; model_failed: number; invalid_evidence: number },
  passRate: number,
): ModelSummary {
  return {
    schema_version: '1.4.0',
    kind: 'model_summary',
    dataset_id: datasetId,
    quality_state: 'exploratory_verified',
    observed_at: '2026-10-01T12:00:00Z',
    variant_id: variantId,
    display_name: variantId,
    role,
    inventory_only: false,
    evaluation_coverage: 1,
    terminal_outcomes: { grader_failed: 0, stopped: 0, provider_failed: 0, execution_failed: 0, escalated: 0, ...outcomes },
    pass_rate: { estimate: passRate, lower: 0, upper: 1, denominator: outcomes.completed + outcomes.model_failed },
  } as ModelSummary;
}

const roleSummaries: ModelSummary[] = [
  roleSummary('primary', 'model-primary', { completed: 3, model_failed: 1, invalid_evidence: 0 }, 0.75),
  roleSummary('assistant', 'model-assistant', { completed: 1, model_failed: 3, invalid_evidence: 0 }, 0.25),
  roleSummary('lite', 'model-lite', { completed: 1, model_failed: 0, invalid_evidence: 1 }, 1),
];

// Assignment records that contradict the summaries: every primary assignment failed.
const contradictingAssignments: SnapshotRecord[] = ['a1', 'a2', 'a3', 'a4'].map((id) => ({
  schema_version: '1.4.0',
  kind: 'assignment_result',
  dataset_id: datasetId,
  quality_state: 'exploratory_verified',
  observed_at: '2026-10-01T12:00:00Z',
  assignment_id: id,
  run_id: runId,
  task_id: 'task-1',
  variant_id: 'model-primary',
  role: 'primary',
  repetition: 1,
  terminal_status: 'model_failed',
  metric_values: { pass: { value: 0 } },
}) as unknown as SnapshotRecord);

function renderRunsPanel() {
  return render(<MemoryRouter><RunsPanel /></MemoryRouter>);
}

describe('RunsPanel run figures from summaries', () => {
  beforeEach(() => {
    evalStore.loadFixtures([], []);
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('renders the settled formation figures and total pass rate from run and model summaries with no assignments loaded', () => {
    evalStore.loadFixtures([settledFormation, ...roleSummaries] as SnapshotRecord[], []);
    expect(evalStore.getState().assignments.size).toBe(0);

    renderRunsPanel();
    const panel = within(screen.getByRole('region', { name: 'Runs' }));
    expect(panel.getByText(/Formation: 5 passed · 4 failed · 1 no verdict/)).toBeInTheDocument();
    expect(panel.getByText('56%')).toBeInTheDocument();
    expect(panel.getByText('75%')).toBeInTheDocument();
    expect(panel.getByText('25%')).toBeInTheDocument();
    expect(panel.getByText('100%')).toBeInTheDocument();
    expect(panel.getByRole('progressbar', { name: 'Primary outcomes' })).toHaveAttribute(
      'aria-valuetext', '3 passed, 1 failed, 0 no verdict, 0 remaining',
    );
    expect(panel.getByRole('progressbar', { name: 'Assistant outcomes' })).toHaveAttribute(
      'aria-valuetext', '1 passed, 3 failed, 0 no verdict, 0 remaining',
    );
  });

  it('ignores assignment records held in the store and renders the summary figures', () => {
    evalStore.loadFixtures([settledFormation, ...roleSummaries, ...contradictingAssignments] as SnapshotRecord[], []);

    renderRunsPanel();
    const panel = within(screen.getByRole('region', { name: 'Runs' }));
    expect(panel.getByText('75%')).toBeInTheDocument();
    expect(panel.getByRole('progressbar', { name: 'Primary outcomes' })).toHaveAttribute(
      'aria-valuetext', '3 passed, 1 failed, 0 no verdict, 0 remaining',
    );
  });

  it('shows total %, compacts started/runtime into one row, omits Verification pending, and keeps card order stationary on live updates', () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-25T12:49:00Z'));

    const catalogFor = (id: string, generatedAt: string): CatalogSnapshot => ({
      schema_version: '1.19.0',
      kind: 'catalog_snapshot',
      dataset_id: id,
      dataset_kind: 'live_run',
      quality_state: 'live_in_progress',
      observed_at: generatedAt,
      generated_at: generatedAt,
      title: id,
      description: '',
      limitations: [],
      model_count: 1,
      evaluated_count: 1,
      suite_count: 1,
      run_count: 1,
      assignment_count: 200,
      provider_request_count: 98,
      provider_token_count: 0,
      retry_count: 0,
      verifier_passed_count: 0,
      verifier_failed_count: 0,
    });

    const headlineFor = (passed: number, terminal: number): EvaluationSummary['headline_metrics'] => ({
      pass_rate: { value: passed / terminal, unit: 'ratio', observed_count: terminal, eligible_count: terminal, unavailable_count: 0 },
      latency_p50_ms: { unavailable_reason: 'no_scored_calls', unit: 'milliseconds', observed_count: 0, eligible_count: 0, unavailable_count: 0 },
      output_throughput_p50_tokens_per_second: { unavailable_reason: 'no_scored_calls', unit: 'tokens_per_second', observed_count: 0, eligible_count: 0, unavailable_count: 0 },
    });

    const newerRun: EvaluationSummary = {
      ...settledFormation,
      schema_version: '1.19.0',
      dataset_id: 'ds-live-newer',
      run_id: 'run-newer',
      campaign_id: 'campaign-newer',
      quality_state: 'live_in_progress',
      lifecycle_state: 'running',
      run_status: 'running',
      verifier_state: 'not_run',
      assignment_total: 200,
      assignment_completed: 71,
      assignment_failed: 27,
      terminal_outcomes: { completed: 71, model_failed: 27, grader_failed: 0, invalid_evidence: 0, stopped: 0, provider_failed: 0, execution_failed: 0, escalated: 0 },
      started_at: '2026-12-25T12:17:00Z',
      ended_at: undefined,
      observed_at: '2026-12-25T12:48:00Z',
      run_seconds: 1683,
      headline_metrics: headlineFor(71, 98),
      model_role_mapping: { primary: 'bonsai-2-2b' },
    };

    const olderRun: EvaluationSummary = {
      ...newerRun,
      dataset_id: 'ds-live-older',
      run_id: 'run-older',
      campaign_id: 'campaign-older',
      assignment_completed: 107,
      assignment_failed: 17,
      terminal_outcomes: { completed: 107, model_failed: 17, grader_failed: 0, invalid_evidence: 0, stopped: 0, provider_failed: 0, execution_failed: 0, escalated: 0 },
      started_at: '2026-12-25T12:16:00Z',
      observed_at: '2026-12-25T12:47:00Z',
      run_seconds: 1668,
      headline_metrics: headlineFor(107, 124),
      model_role_mapping: { primary: 'nemotron-3.5' },
    };

    evalStore.loadFixtures([
      catalogFor('ds-live-newer', '2026-12-25T12:48:00Z'),
      catalogFor('ds-live-older', '2026-12-25T12:47:00Z'),
      newerRun,
      olderRun,
    ] as SnapshotRecord[], []);

    renderRunsPanel();
    const list = screen.getByRole('list', { name: 'Recent runs' });
    const getCardIds = () =>
      Array.from(list.querySelectorAll(':scope > li')).map((item) => item.querySelector('.campaign-evidence-meta a')?.textContent);

    expect(getCardIds()).toEqual(['run-newer', 'run-older']);

    const [firstCard, secondCard] = Array.from(list.querySelectorAll(':scope > li')) as HTMLElement[];
    expect(within(firstCard!).getByText('72%')).toBeInTheDocument();
    expect(within(secondCard!).getByText('86%')).toBeInTheDocument();
    expect(within(list).queryByText('Verification pending')).not.toBeInTheDocument();

    const timesRow = firstCard!.querySelector('.campaign-evidence-times') as HTMLElement;
    expect(timesRow).not.toBeNull();
    expect(timesRow.textContent).toContain('(32m ago)');
    expect(timesRow.textContent).not.toContain('Started ');
    expect(timesRow.textContent).toContain('Run 28m 3s');
    expect(timesRow.textContent).not.toContain('Run time ');

    // An update arrives for the older-started run with a newer catalog generated_at and eval observed_at.
    // Its card must stay in place (index 1) and update its total % in place without swapping order.
    const updatedOlderRun: EvaluationSummary = {
      ...olderRun,
      observed_at: '2026-12-25T12:49:00Z',
      assignment_completed: 110,
      assignment_failed: 17,
      terminal_outcomes: { ...olderRun.terminal_outcomes, completed: 110 },
      headline_metrics: headlineFor(110, 127),
    };
    act(() => {
      evalStore.acceptProjection({
        sequence: 1,
        record_type: 'projection',
        record_bytes: JSON.stringify(catalogFor('ds-live-older', '2026-12-25T12:49:00Z')),
      });
      evalStore.acceptProjection({
        sequence: 2,
        record_type: 'projection',
        record_bytes: JSON.stringify(updatedOlderRun),
      });
    });

    expect(evalStore.getState().errors).toEqual([]);
    expect(getCardIds()).toEqual(['run-newer', 'run-older']);
    const cardsAfter = Array.from(list.querySelectorAll(':scope > li')) as HTMLElement[];
    expect(cardsAfter[1]).toBe(secondCard);
    expect(within(cardsAfter[1]!).getByText('87%')).toBeInTheDocument();
  });

  it('renders clean release tags without provenance suffixes, keeps posture badge separated, and omits boilerplate verification text', () => {
    const runningConsensus: EvaluationSummary = {
      ...settledFormation,
      schema_version: '1.19.0',
      dataset_id: 'ds-consensus-live',
      run_id: 'v1181-phs3-lr-e2b-base-1798310847',
      campaign_id: 'v1181-phs3-lr-e2b-base',
      suite_id: 'primary-high-signal',
      evaluation_unit: 'model',
      lifecycle_state: 'running',
      run_status: 'running',
      verifier_state: 'not_run',
      governance_posture: 'consensus',
      release: 'v1.18.0',
      release_basis: 'recorded',
      started_at: '2026-12-26T18:47:00Z',
      ended_at: undefined,
      observed_at: '2026-12-26T18:49:00Z',
      model_role_mapping: { primary: 'gemma-4-E2B-it-Q4_K_M' },
    };
    const unknownReleaseSettled: EvaluationSummary = {
      ...settledFormation,
      dataset_id: 'ds-unknown-release',
      run_id: 'run-unknown-release',
      suite_id: 'default-suite',
      evaluation_unit: 'model',
      lifecycle_state: 'completed',
      run_status: 'completed',
      verifier_state: 'not_applicable',
      release: undefined,
      release_basis: undefined,
      started_at: '2026-12-26T17:00:00Z',
      model_role_mapping: { primary: 'qwen-4b' },
    };
    const failedVerification: EvaluationSummary = {
      ...unknownReleaseSettled,
      dataset_id: 'ds-verify-failed',
      run_id: 'run-verify-failed',
      verifier_state: 'failed',
      started_at: '2026-12-26T16:00:00Z',
    };

    evalStore.loadFixtures([runningConsensus, unknownReleaseSettled, failedVerification] as SnapshotRecord[], []);
    renderRunsPanel();

    const list = screen.getByRole('list', { name: 'Recent runs' });
    const [consensusCard, unknownCard, verifyFailedCard] = Array.from(list.querySelectorAll(':scope > li')) as HTMLElement[];

    // Release shows clean version tag with provenance in tooltip only.
    const releaseEl = within(consensusCard!).getByText('v1.18.0');
    expect(releaseEl).toHaveAttribute('title', 'v1.18.0 (recorded)');
    expect(consensusCard!.textContent).not.toContain('(recorded)');
    expect(consensusCard!.textContent).not.toContain('(asserted)');

    // Posture badge renders cleanly inside submeta without separator dot text.
    const postureBadge = within(consensusCard!).getByText('Consensus');
    expect(postureBadge).toHaveClass('posture-badge', 'is-consensus');
    expect(postureBadge.closest('.campaign-evidence-submeta')).not.toBeNull();

    // Unknown release and boilerplate verification labels are omitted.
    expect(unknownCard!.textContent).not.toContain('Unknown release');
    expect(unknownCard!.textContent).not.toContain('Verification not applicable');
    expect(unknownCard!.textContent).not.toContain('Verification not run');

    // Genuine verification failures remain surfaced when run status doesn't already say verify_failed.
    expect(within(verifyFailedCard!).getByText('Verify failed')).toHaveClass('campaign-verification-failed');
  });

  it('keeps running runs at the top in start order, inserts new runs at the top, and moves runs down on completion without reshuffling on verification', () => {
    const makeRun = (
      dataset: string,
      id: string,
      status: EvaluationSummary['run_status'],
      startedAt: string,
      observedAt: string,
    ): EvaluationSummary => ({
      ...settledFormation,
      schema_version: '1.19.0',
      dataset_id: dataset,
      run_id: id,
      campaign_id: id,
      evaluation_unit: 'model',
      run_status: status,
      lifecycle_state: status === 'running' ? 'running' : 'completed',
      quality_state: status === 'verified' ? 'exploratory_verified' : 'live_in_progress',
      verifier_state: status === 'verified' ? 'passed' : 'not_run',
      verification_metadata: status === 'verified'
        ? {
            provenance: 'bound',
            verifier_state: 'passed',
            verifier_release_version: 'v1.18.1',
            verifier_contract_version: '1.19.0',
            report_digest: 'a'.repeat(64),
            population_digest: 'b'.repeat(64),
            verified_at: observedAt,
          }
        : undefined,
      started_at: startedAt,
      ended_at: status === 'running' ? undefined : observedAt,
      observed_at: observedAt,
      headline_metrics: {
        pass_rate: { value: 0.5, unit: 'ratio', observed_count: 10, eligible_count: 10, unavailable_count: 0 },
        latency_p50_ms: { unavailable_reason: 'no_scored_calls', unit: 'milliseconds', observed_count: 0, eligible_count: 0, unavailable_count: 0 },
        output_throughput_p50_tokens_per_second: { unavailable_reason: 'no_scored_calls', unit: 'tokens_per_second', observed_count: 0, eligible_count: 0, unavailable_count: 0 },
      },
      model_role_mapping: { primary: `model-${id}` },
    });

    const r1 = makeRun('ds-r1', 'run-1', 'running', '2026-12-27T07:50:00Z', '2026-12-27T08:20:00Z');
    const v1 = makeRun('ds-v1', 'run-v1', 'verified', '2026-12-27T08:10:00Z', '2026-12-27T08:21:00Z');
    const r2 = makeRun('ds-r2', 'run-2', 'running', '2026-12-27T08:25:00Z', '2026-12-27T08:26:00Z');

    evalStore.loadFixtures([r1, v1, r2] as SnapshotRecord[], []);
    renderRunsPanel();

    const list = screen.getByRole('list', { name: 'Recent runs' });
    const getCardIds = () =>
      Array.from(list.querySelectorAll(':scope > li')).map((item) => item.querySelector('.campaign-evidence-meta a')?.textContent);

    // Running runs stay above verified runs, each group newest-started first.
    expect(getCardIds()).toEqual(['run-2', 'run-1', 'run-v1']);

    // Starting a new run puts it at the top; existing cards shift down without reordering.
    const r3 = makeRun('ds-r3', 'run-3', 'running', '2026-12-27T08:30:00Z', '2026-12-27T08:30:05Z');
    act(() => {
      evalStore.acceptProjection({
        sequence: 1,
        record_type: 'projection',
        record_bytes: JSON.stringify(r3),
      });
    });
    expect(getCardIds()).toEqual(['run-3', 'run-2', 'run-1', 'run-v1']);

    // A live progress update on the older running run (run-1) does not move it ahead of newer running runs.
    act(() => {
      evalStore.acceptProjection({
        sequence: 2,
        record_type: 'projection',
        record_bytes: JSON.stringify({ ...r1, observed_at: '2026-12-27T08:35:00Z', assignment_completed: 8 }),
      });
    });
    expect(getCardIds()).toEqual(['run-3', 'run-2', 'run-1', 'run-v1']);

    // When run-2 completes, it moves down below all running runs (above older-started run-v1).
    const r2Completed = makeRun('ds-r2', 'run-2', 'completed', '2026-12-27T08:25:00Z', '2026-12-27T08:36:00Z');
    act(() => {
      evalStore.acceptProjection({
        sequence: 3,
        record_type: 'projection',
        record_bytes: JSON.stringify(r2Completed),
      });
    });
    expect(getCardIds()).toEqual(['run-3', 'run-1', 'run-2', 'run-v1']);

    // When run-2 subsequently transitions from completed to verified, its position does not change again.
    const r2Verified = makeRun('ds-r2', 'run-2', 'verified', '2026-12-27T08:25:00Z', '2026-12-27T08:37:00Z');
    act(() => {
      evalStore.acceptProjection({
        sequence: 4,
        record_type: 'projection',
        record_bytes: JSON.stringify(r2Verified),
      });
    });
    expect(getCardIds()).toEqual(['run-3', 'run-1', 'run-2', 'run-v1']);

    // When run-3 completes, it moves below run-1 and above run-2 (preserving start order among settled runs).
    const r3Verified = makeRun('ds-r3', 'run-3', 'verified', '2026-12-27T08:30:00Z', '2026-12-27T08:38:00Z');
    act(() => {
      evalStore.acceptProjection({
        sequence: 5,
        record_type: 'projection',
        record_bytes: JSON.stringify(r3Verified),
      });
    });
    expect(evalStore.getState().errors).toEqual([]);
    expect(getCardIds()).toEqual(['run-1', 'run-3', 'run-2', 'run-v1']);
  });
});
