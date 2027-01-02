// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import type { AssignmentResult, EvaluationSummary, LiveEvent, ModelRole, ModelSummary } from '../src/contract/types';
import { modelRecordKey, recordKey } from '../src/state/store';
import { isCampaignRunning, resolveActiveCampaigns } from '../src/views/campaign-activity';

function evaluation(overrides: Partial<EvaluationSummary> = {}): EvaluationSummary {
  const runId = overrides.run_id ?? 'eval-model-role-run';
  return {
    schema_version: '1.19.0',
    kind: 'evaluation_summary',
    dataset_id: overrides.dataset_id ?? `ds-live-${runId}`,
    quality_state: 'live_in_progress',
    observed_at: '2026-09-22T12:05:00Z',
    run_id: runId,
    campaign_id: 'eval-qwen',
    suite_id: 'default-suite',
    arm: 'homogeneous-model-role',
    evaluation_unit: 'model',
    model_role_mapping: {
      primary: 'qwen3-8b',
      assistant: 'qwen3-8b',
      lite: 'qwen3-8b',
    },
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
    ...overrides,
  };
}

function modelSummary(
  datasetId: string,
  variantId: string,
  role: ModelRole,
  providerClass?: string,
  overrides: Partial<ModelSummary> = {},
): ModelSummary {
  return {
    schema_version: '1.19.0',
    kind: 'model_summary',
    dataset_id: datasetId,
    quality_state: 'live_in_progress',
    observed_at: '2026-09-22T12:05:00Z',
    variant_id: variantId,
    display_name: overrides.display_name ?? variantId,
    role,
    backend_provider_class: providerClass,
    inventory_only: false,
    evaluation_coverage: 0.2,
    ...overrides,
  };
}

function liveEvent(overrides: Partial<LiveEvent> = {}): LiveEvent {
  const runId = overrides.run_id ?? 'eval-model-role-run';
  return {
    schema_version: '1.19.0',
    kind: 'stage_updated',
    dataset_id: overrides.dataset_id ?? `ds-live-${runId}`,
    quality_state: 'live_in_progress',
    observed_at: '2026-09-22T12:05:00Z',
    event_id: 'event-default',
    run_id: runId,
    lifecycle_status: 'running',
    completed: 6,
    total: 75,
    ...overrides,
  };
}

function toMaps(
  runs: EvaluationSummary[],
  models: ModelSummary[] = [],
  events: LiveEvent[] = [],
  assignments: AssignmentResult[] = [],
) {
  const evalMap = new Map(runs.map((run) => [recordKey(run.dataset_id, run.run_id), run]));
  const modelMap = new Map(models.map((m) => [modelRecordKey(m.dataset_id, m.variant_id, m.role), m]));
  const assignmentEventMap = new Map<string, LiveEvent[]>();
  for (const event of events) {
    if (!event.assignment_id) continue;
    const key = recordKey(event.dataset_id, event.assignment_id);
    const list = assignmentEventMap.get(key) ?? [];
    list.push(event);
    assignmentEventMap.set(key, list);
  }
  const assignmentMap = new Map(assignments.map((a) => [recordKey(a.dataset_id, a.assignment_id), a]));
  return { evalMap, modelMap, assignmentEventMap, assignmentMap };
}

describe('resolveActiveCampaigns', () => {
  it('resolves provider, model, P/A/L badges, and lights up the active role', () => {
    const run = evaluation();
    const models = (['primary', 'assistant', 'lite'] as const).map((role) =>
      modelSummary(run.dataset_id, 'qwen3-8b', role, 'ollama', {
        evaluation_coverage: role === 'primary' ? 1 : 0.2,
        inventory_only: role === 'assistant',
      }),
    );
    const events = [
      liveEvent({
        event_id: 'event-primary-done',
        kind: 'assignment_completed',
        assignment_id: 'assignment-6',
        task_id: 'tool-selection-03',
        variant_id: 'qwen3-8b',
        role: 'primary',
        lifecycle_status: 'completed',
        observed_at: '2026-09-22T12:04:40Z',
      }),
      liveEvent({
        event_id: 'event-lite',
        kind: 'assignment_started',
        assignment_id: 'assignment-7',
        task_id: 'tool-selection-04',
        variant_id: 'qwen3-8b',
        role: 'lite',
        observed_at: '2026-09-22T12:05:00Z',
      }),
    ];
    const { evalMap, modelMap, assignmentEventMap, assignmentMap } = toMaps([run], models, events);
    const campaigns = resolveActiveCampaigns(evalMap, modelMap, events, assignmentEventMap, assignmentMap);

    expect(campaigns).toHaveLength(1);
    const [campaign] = campaigns;
    expect(campaign).toMatchObject({
      datasetId: run.dataset_id,
      runId: run.run_id,
      providerClass: 'ollama',
      providerSeries: 'local',
      providerLabel: 'Ollama',
      modelLabel: 'qwen3-8b',
      done: 6,
      total: 75,
      percent: 8,
      hasActiveRole: true,
    });
    expect(campaign!.roles.map((r) => ({ letter: r.letter, status: r.status }))).toEqual([
      { letter: 'P', status: 'completed' },
      { letter: 'A', status: 'idle' },
      { letter: 'L', status: 'active' },
    ]);
  });

  it('lights up multiple roles simultaneously when a campaign executes roles concurrently', () => {
    const run = evaluation({
      run_id: 'eval-gemini-concurrent',
      model_role_mapping: { primary: 'gemini-3-flash', assistant: 'gemini-3-flash', lite: 'gemini-3-flash' },
    });
    const models = (['primary', 'assistant', 'lite'] as const).map((role) =>
      modelSummary(run.dataset_id, 'gemini-3-flash', role, 'gemini'),
    );
    const events = [
      liveEvent({
        run_id: run.run_id,
        dataset_id: run.dataset_id,
        event_id: 'e-p',
        kind: 'assignment_started',
        assignment_id: 'a-1',
        task_id: 'task-p',
        variant_id: 'gemini-3-flash',
        role: 'primary',
      }),
      liveEvent({
        run_id: run.run_id,
        dataset_id: run.dataset_id,
        event_id: 'e-a',
        kind: 'assignment_started',
        assignment_id: 'a-2',
        task_id: 'task-a',
        variant_id: 'gemini-3-flash',
        role: 'assistant',
      }),
    ];
    const { evalMap, modelMap, assignmentEventMap, assignmentMap } = toMaps([run], models, events);
    const [campaign] = resolveActiveCampaigns(evalMap, modelMap, events, assignmentEventMap, assignmentMap);

    expect(campaign!.providerLabel).toBe('Gemini');
    expect(campaign!.providerSeries).toBe('gemini');
    expect(campaign!.roles.map((r) => [r.letter, r.status])).toEqual([
      ['P', 'active'],
      ['A', 'active'],
      ['L', 'idle'],
    ]);
  });

  it('marks unmapped roles as unassigned for primary-only runs', () => {
    const run = evaluation({
      run_id: 'eval-primary-only',
      model_role_mapping: {},
    });
    const events = [
      liveEvent({
        run_id: run.run_id,
        dataset_id: run.dataset_id,
        event_id: 'event-primary',
        assignment_id: 'assignment-7',
        task_id: 'tool-selection-04',
        variant_id: 'ministral-3-8b',
        role: 'primary',
        kind: 'assignment_started',
      }),
    ];
    const { evalMap, modelMap, assignmentEventMap, assignmentMap } = toMaps([run], [], events);
    const [campaign] = resolveActiveCampaigns(evalMap, modelMap, events, assignmentEventMap, assignmentMap);

    expect(campaign!.modelLabel).toBe('ministral-3-8b');
    expect(campaign!.roles.map((r) => [r.letter, r.status])).toEqual([
      ['P', 'active'],
      ['A', 'unassigned'],
      ['L', 'unassigned'],
    ]);
  });

  it('tracks 10+ concurrent multi-provider campaigns stably grouped by provider then model', () => {
    const specs: Array<{ provider: string; model: string; activeRole: ModelRole }> = [
      { provider: 'openai', model: 'gpt-5.4-mini', activeRole: 'primary' },
      { provider: 'openai', model: 'gpt-5.4-nano', activeRole: 'lite' },
      { provider: 'gemini', model: 'gemini-3-flash', activeRole: 'assistant' },
      { provider: 'gemini', model: 'gemini-3-pro', activeRole: 'primary' },
      { provider: 'anthropic', model: 'claude-sonnet-4-6', activeRole: 'primary' },
      { provider: 'anthropic', model: 'claude-haiku-4-5', activeRole: 'lite' },
      { provider: 'ollama', model: 'nemotron-3-5-bolt-e4b', activeRole: 'primary' },
      { provider: 'ollama', model: 'hf.co/unsloth/Qwen3.5-9B-GGUF:Q4_K_M', activeRole: 'assistant' },
      { provider: 'mistral', model: 'mistral-large-4', activeRole: 'primary' },
      { provider: 'nebius', model: 'deepseek-v4', activeRole: 'assistant' },
      { provider: 'ztd-engine', model: 'gemma-4-e4b', activeRole: 'lite' },
    ];

    const runs: EvaluationSummary[] = [];
    const models: ModelSummary[] = [];
    const events: LiveEvent[] = [];

    specs.forEach((spec, index) => {
      const runId = `run-${index}`;
      const run = evaluation({
        run_id: runId,
        model_role_mapping: { primary: spec.model, assistant: spec.model, lite: spec.model },
        assignment_total: 100,
        assignment_completed: (index + 1) * 5,
        assignment_failed: 0,
      });
      runs.push(run);
      for (const role of ['primary', 'assistant', 'lite'] as const) {
        models.push(modelSummary(run.dataset_id, spec.model, role, spec.provider));
      }
      events.push(
        liveEvent({
          run_id: runId,
          dataset_id: run.dataset_id,
          event_id: `start-${index}`,
          kind: 'assignment_started',
          assignment_id: `a-${index}`,
          variant_id: spec.model,
          role: spec.activeRole,
        }),
      );
    });

    const { evalMap, modelMap, assignmentEventMap, assignmentMap } = toMaps(runs, models, events);
    const campaigns = resolveActiveCampaigns(evalMap, modelMap, events, assignmentEventMap, assignmentMap);

    expect(campaigns).toHaveLength(11);
    expect(campaigns.map((c) => `${c.providerLabel}:${c.modelLabel}`)).toEqual([
      'Anthropic:claude-haiku-4-5',
      'Anthropic:claude-sonnet-4-6',
      'Gemini:gemini-3-flash',
      'Gemini:gemini-3-pro',
      'Mistral:mistral-large-4',
      'Nebius:deepseek-v4',
      'Ollama:nemotron-3-5-bolt-e4b',
      'Ollama:Qwen3.5-9B',
      'OpenAI:gpt-5.4-mini',
      'OpenAI:gpt-5.4-nano',
      'ZTD:gemma-4-e4b',
    ]);
    // Verify each campaign lit up the exact active role.
    const ztd = campaigns.find((c) => c.providerLabel === 'ZTD')!;
    expect(ztd.roles.find((r) => r.role === 'lite')?.status).toBe('active');
    expect(ztd.roles.find((r) => r.role === 'primary')?.status).toBe('idle');
  });

  it('excludes completed, interrupted, cancelled, paused, and native platform runs', () => {
    const running = evaluation({ run_id: 'r-live', run_status: 'running', lifecycle_state: 'queued', assignment_completed: 0, assignment_failed: 0 });
    const interrupted = evaluation({ run_id: 'r-interrupted', run_status: 'interrupted', lifecycle_state: 'running' });
    const cancelled = evaluation({ run_id: 'r-cancelled', run_status: 'cancelled', lifecycle_state: 'stopped' });
    const paused = evaluation({ run_id: 'r-paused', run_status: 'in_progress', lifecycle_state: 'running' });
    const completed = evaluation({ run_id: 'r-done', run_status: 'completed', lifecycle_state: 'completed' });
    const native = evaluation({ run_id: 'r-native', arm: 'platform', run_status: 'running', lifecycle_state: 'running' });

    const { evalMap, modelMap, assignmentEventMap, assignmentMap } = toMaps([
      running,
      interrupted,
      cancelled,
      paused,
      completed,
      native,
    ]);
    const campaigns = resolveActiveCampaigns(evalMap, modelMap, [], assignmentEventMap, assignmentMap);

    expect(campaigns.map((c) => c.runId)).toEqual(['r-live']);
    expect(isCampaignRunning(running, [], assignmentMap)).toBe(true);
    expect(isCampaignRunning(interrupted, [], assignmentMap)).toBe(false);
    expect(isCampaignRunning(paused, [], assignmentMap)).toBe(false);
    expect(isCampaignRunning(native, [], assignmentMap)).toBe(false);
  });

  it('keeps active role lit from assignmentEvents even when evicted from the live events tail', () => {
    const run = evaluation({ run_id: 'slow-local-run' });
    const startEvent = liveEvent({
      run_id: run.run_id,
      dataset_id: run.dataset_id,
      event_id: 'evicted-start',
      kind: 'assignment_started',
      assignment_id: 'slow-assignment',
      task_id: 'sec-rbac-check',
      variant_id: 'qwen3-8b',
      role: 'primary',
    });
    const { evalMap, modelMap, assignmentEventMap, assignmentMap } = toMaps([run], [], [startEvent]);
    // Pass empty live events tail to simulate ring-buffer eviction under heavy multi-campaign traffic.
    const [campaign] = resolveActiveCampaigns(evalMap, modelMap, [], assignmentEventMap, assignmentMap);

    expect(campaign!.roles.find((r) => r.role === 'primary')?.status).toBe('active');
    expect(campaign!.activeTaskId).toBe('sec-rbac-check');
  });

  it('labels multi-provider formations as Multi', () => {
    const run = evaluation({
      run_id: 'formation-run',
      evaluation_unit: 'system',
      stack_id: 'hybrid-trio',
      model_role_mapping: {
        primary: 'claude-opus-4-6',
        assistant: 'gemini-3-flash',
        lite: 'qwen3-4b',
      },
    });
    const models = [
      modelSummary(run.dataset_id, 'claude-opus-4-6', 'primary', 'anthropic'),
      modelSummary(run.dataset_id, 'gemini-3-flash', 'assistant', 'gemini'),
      modelSummary(run.dataset_id, 'qwen3-4b', 'lite', 'ollama'),
    ];
    const events = [
      liveEvent({
        run_id: run.run_id,
        dataset_id: run.dataset_id,
        event_id: 'e-form',
        kind: 'assignment_started',
        assignment_id: 'a-form',
        variant_id: 'gemini-3-flash',
        role: 'assistant',
      }),
    ];
    const { evalMap, modelMap, assignmentEventMap, assignmentMap } = toMaps([run], models, events);
    const [campaign] = resolveActiveCampaigns(evalMap, modelMap, events, assignmentEventMap, assignmentMap);

    expect(campaign).toMatchObject({
      isFormation: true,
      modelLabel: 'hybrid-trio',
      providerClass: 'multi',
      providerSeries: 'multi',
      providerLabel: 'Multi',
    });
    expect(campaign!.roles.map((r) => [r.letter, r.status])).toEqual([
      ['P', 'idle'],
      ['A', 'active'],
      ['L', 'idle'],
    ]);
  });
});
