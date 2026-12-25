// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import type {
  CatalogSnapshot,
  EvaluationSummary,
  LiveEvent,
  ModelRole,
  ModelSummary,
  SnapshotRecord,
  SuiteSummary,
} from '../src/contract/types';
import { ActiveCampaignBar, ActiveCampaignSummaryBar, useActiveCampaigns } from '../src/components/ActiveCampaignBar';
import { evalStore } from '../src/state/store';

const datasetId = 'ds-live-smoke-run';

const catalog: CatalogSnapshot = {
  schema_version: '1.19.0',
  kind: 'catalog_snapshot',
  dataset_id: datasetId,
  dataset_kind: 'live_run',
  quality_state: 'live_in_progress',
  observed_at: '2026-09-22T12:05:00Z',
  title: 'Live smoke run',
  description: 'Evaluating model reliability across governed operational scenarios.',
  limitations: [],
  model_count: 1,
  evaluated_count: 1,
  suite_count: 1,
  run_count: 1,
  assignment_count: 75,
  provider_request_count: 6,
  provider_token_count: 1200,
  retry_count: 0,
  verifier_passed_count: 0,
  verifier_failed_count: 0,
  generated_at: '2026-09-22T12:05:00Z',
};

const suite: SuiteSummary = {
  schema_version: '1.19.0',
  kind: 'suite_summary',
  dataset_id: datasetId,
  quality_state: 'live_in_progress',
  observed_at: '2026-09-22T12:05:00Z',
  suite_id: 'default-suite',
  display_name: 'Default Suite',
  task_count: 25,
  assignment_count: 75,
  status: 'running',
  verifier_state: 'not_applicable',
  model_coverage: ['ministral-3-8b'],
  metric_summaries: {},
  limitations: [],
};

const evaluation: EvaluationSummary = {
  schema_version: '1.19.0',
  kind: 'evaluation_summary',
  dataset_id: datasetId,
  quality_state: 'live_in_progress',
  observed_at: '2026-09-22T12:05:00Z',
  run_id: 'eval-init-ministral-3-8b-1790084488',
  campaign_id: 'smoke-run',
  suite_id: 'default-suite',
  arm: 'homogeneous-model-role',
  lifecycle_state: 'running',
  run_status: 'running',
  assignment_total: 75,
  assignment_completed: 5,
  assignment_failed: 1,
  terminal_outcomes: {
    completed: 5,
    model_failed: 1,
    grader_failed: 0,
    invalid_evidence: 0,
    stopped: 0,
    provider_failed: 0,
    execution_failed: 0,
    escalated: 0,
  },
  started_at: '2026-09-22T12:00:00Z',
  verifier_state: 'not_applicable',
  headline_metrics: {},
};

const model: ModelSummary = {
  schema_version: '1.19.0',
  kind: 'model_summary',
  dataset_id: datasetId,
  quality_state: 'live_in_progress',
  observed_at: '2026-09-22T12:05:00Z',
  variant_id: 'ministral-3-8b',
  display_name: 'ministral-3-8b',
  role: 'primary',
  backend_provider_class: 'ollama',
  inventory_only: false,
  evaluation_coverage: 0.08,
};

const events: LiveEvent[] = [
  {
    schema_version: '1.19.0',
    kind: 'assignment_started',
    dataset_id: datasetId,
    quality_state: 'live_in_progress',
    observed_at: '2026-09-22T12:04:55Z',
    event_id: 'event-1',
    run_id: evaluation.run_id,
    assignment_id: 'assignment-7',
    task_id: 'tool-selection-04',
    variant_id: 'ministral-3-8b',
    role: 'primary',
    lifecycle_status: 'running',
    completed: 6,
    total: 75,
  },
  {
    schema_version: '1.19.0',
    kind: 'stage_updated',
    dataset_id: datasetId,
    quality_state: 'live_in_progress',
    observed_at: '2026-09-22T12:05:00Z',
    event_id: 'event-2',
    run_id: evaluation.run_id,
    assignment_id: 'assignment-7',
    lifecycle_status: 'running',
    completed: 6,
    total: 75,
    stage_label: 'semantic grading',
  },
];

describe('ActiveCampaignBar', () => {
  beforeEach(() => {
    evalStore.loadFixtures([catalog, suite, evaluation, model] as SnapshotRecord[], events);
    evalStore.setConnection('live');
    evalStore.setStreamConnection('connected');
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('shows compact provider, model, P/A/L badges, and progress for a live run', () => {
    render(
      <MemoryRouter initialEntries={['/?dataset=ds-verified-archive&release=all']}>
        <ActiveCampaignBar />
      </MemoryRouter>,
    );

    const link = screen.getByRole('link', { name: /Ollama · ministral-3-8b: Primary running on tool-selection-04/i });
    expect(link).toHaveAttribute('href', `/evaluations/${datasetId}/${evaluation.run_id}`);
    expect(link).toHaveTextContent('Ollama');
    expect(link).toHaveTextContent('ministral-3-8b');
    expect(link).toHaveTextContent('8%');

    const rolesGroup = within(link).getByRole('group', { name: 'Model role activity' });
    const badges = Array.from(rolesGroup.querySelectorAll('.header-campaign-role-badge'));
    expect(badges.map((badge) => badge.textContent)).toEqual(['P', 'A', 'L']);
    expect(badges[0]).toHaveAttribute('data-status', 'active');
    expect(badges[0]).toHaveClass('is-active');
    expect(badges[1]).toHaveAttribute('data-status', 'unassigned');
    expect(badges[2]).toHaveAttribute('data-status', 'unassigned');
  });

  it('marks mapped idle roles and lights up the running Lite badge', () => {
    const mappedEvaluation: EvaluationSummary = {
      ...evaluation,
      evaluation_unit: 'model',
      model_role_mapping: {
        primary: 'ministral-3-8b',
        assistant: 'ministral-3-8b',
        lite: 'ministral-3-8b',
      },
    };
    const [startedEvent, stageEvent] = events;
    if (!startedEvent || !stageEvent) throw new Error('missing fixture events');
    const liteEvents: LiveEvent[] = [{ ...startedEvent, role: 'lite' }, stageEvent];

    evalStore.loadFixtures([catalog, suite, mappedEvaluation, model] as SnapshotRecord[], liteEvents);

    render(
      <MemoryRouter>
        <ActiveCampaignBar />
      </MemoryRouter>,
    );

    const link = screen.getByRole('link', { name: /ministral-3-8b: Lite running on tool-selection-04/i });
    const badges = Array.from(link.querySelectorAll('.header-campaign-role-badge'));
    expect(badges.map((badge) => [badge.textContent, badge.getAttribute('data-status')])).toEqual([
      ['P', 'idle'],
      ['A', 'idle'],
      ['L', 'active'],
    ]);
  });

  it('renders 10 concurrent multi-provider campaigns with their active P/A/L badges and fleet summary toggle', () => {
    const specs: Array<{ provider: string; model: string; role: ModelRole; done: number }> = [
      { provider: 'anthropic', model: 'claude-sonnet-4-6', role: 'primary', done: 30 },
      { provider: 'anthropic', model: 'claude-haiku-4-5', role: 'lite', done: 45 },
      { provider: 'gemini', model: 'gemini-3-pro', role: 'primary', done: 15 },
      { provider: 'gemini', model: 'gemini-3-flash', role: 'assistant', done: 60 },
      { provider: 'mistral', model: 'mistral-large-4', role: 'primary', done: 20 },
      { provider: 'nebius', model: 'deepseek-v4', role: 'assistant', done: 35 },
      { provider: 'ollama', model: 'nemotron-3-5-bolt-e4b', role: 'primary', done: 50 },
      { provider: 'openai', model: 'gpt-5.4-mini', role: 'assistant', done: 40 },
      { provider: 'openai', model: 'gpt-5.4-nano', role: 'lite', done: 70 },
      { provider: 'openrouter', model: 'qwen-4-35b', role: 'primary', done: 10 },
    ];

    const records: SnapshotRecord[] = [];
    const liveEvents: LiveEvent[] = [];

    specs.forEach((spec, idx) => {
      const ds = `ds-live-multi-${idx}`;
      const runId = `run-multi-${idx}`;
      records.push({
        ...evaluation,
        dataset_id: ds,
        run_id: runId,
        model_role_mapping: { primary: spec.model, assistant: spec.model, lite: spec.model },
        assignment_total: 100,
        assignment_completed: spec.done,
        assignment_failed: 0,
      });
      for (const role of ['primary', 'assistant', 'lite'] as const) {
        records.push({
          ...model,
          dataset_id: ds,
          variant_id: spec.model,
          display_name: spec.model,
          role,
          backend_provider_class: spec.provider,
        });
      }
      liveEvents.push({
        ...events[0]!,
        dataset_id: ds,
        run_id: runId,
        event_id: `ev-multi-${idx}`,
        assignment_id: `asgn-multi-${idx}`,
        variant_id: spec.model,
        role: spec.role,
        completed: spec.done,
        total: 100,
      });
    });

    evalStore.loadFixtures(records, liveEvents);

    const onToggle = vi.fn();
    function Harness() {
      const campaigns = useActiveCampaigns();
      return (
        <>
          <ActiveCampaignSummaryBar campaigns={campaigns} expanded onToggle={onToggle} />
          <ActiveCampaignBar campaigns={campaigns} mode="tray" />
        </>
      );
    }

    render(
      <MemoryRouter>
        <Harness />
      </MemoryRouter>,
    );

    const region = screen.getByRole('region', { name: 'Running campaigns (10)' });
    const links = within(region).getAllByRole('link');
    expect(links).toHaveLength(10);

    const toggle = screen.getByRole('button', { name: /10 running/i });
    expect(toggle).toHaveTextContent('7 providers');
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    fireEvent.click(toggle);
    expect(onToggle).toHaveBeenCalledTimes(1);
  });

  it('renders nothing when no campaigns are running', () => {
    const doneEval: EvaluationSummary = {
      ...evaluation,
      lifecycle_state: 'completed',
      run_status: 'completed',
    };
    evalStore.loadFixtures([catalog, suite, doneEval, model] as SnapshotRecord[], []);

    const { container } = render(
      <MemoryRouter>
        <ActiveCampaignBar />
      </MemoryRouter>,
    );
    expect(container).toBeEmptyDOMElement();
  });
});
