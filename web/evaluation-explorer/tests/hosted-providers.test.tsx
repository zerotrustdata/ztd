// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from 'node:fs';
import { beforeEach, describe, expect, it } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import type {
  AssignmentResult,
  EvaluationSummary,
  LiveJudgeActivity,
  ModelSummary,
  SnapshotRecord,
} from '../src/contract/types';
import { VIEW_SCHEMA_VERSION } from '../src/contract/types';
import {
  HOSTED_NO_TELEMETRY_LABEL,
  HOSTED_PROVIDER_CLASSES,
  LOCAL_PROVIDER_CLASSES,
  formatProviderClassLabel,
  formatTelemetryUnavailableReason,
  isHostedProviderClass,
  isLocalProviderClass,
} from '../src/content/provider';
import { resolveModelProfile } from '../src/content/framework-catalog';
import { fixtureEvaluationSummaries, fixtureModelSummaries } from '../src/fixtures/fixtures';
import { evalStore } from '../src/state/store';
import { PREF } from '../src/state/dataset';
import { ModelsView } from '../src/views/ModelsView';
import { ModelDetailView } from '../src/views/ModelDetailView';
import { AssignmentDetailView } from '../src/views/AssignmentDetailView';
import { EvaluationDetailView } from '../src/views/EvaluationDetailView';
import { JudgeActivity } from '../src/components/JudgeActivity';
import { RoleLeadersPanel } from '../src/components/RoleLeadersPanel';
import { formationRun } from './formation-fixture';
import { LeaderboardView } from '../src/views/LeaderboardView';
import {
  defaultLeaderboardRelease,
  modelCombinedOverallLeaderboardRows,
  modelRemoteHostedLeaderboardRows,
  modelRoleLeaderboardRows,
  modelSelfHostedLeaderboardRows,
} from '../src/views/derived';

const DATASET_ID = 'ds-live-hosted-run';
const RUN_ID = 'hosted-run';
const ASSIGNMENT_ID = 'hosted-assign-1';

function makeHostedModel(overrides: Partial<ModelSummary> = {}): ModelSummary {
  const base = fixtureModelSummaries[0]!;
  return {
    ...base,
    schema_version: VIEW_SCHEMA_VERSION,
    dataset_id: DATASET_ID,
    quality_state: 'exploratory_verified',
    variant_id: 'gemini-3-6-flash',
    display_name: 'Gemini 3.6 Flash',
    served_model_tag: 'gemini-3.6-flash',
    model_family: 'gemini',
    model_format: 'hosted',
    backend_provider_class: 'gemini',
    parameter_count: undefined,
    parameter_count_source: undefined,
    quantization_weight_class: undefined,
    artifact_size_bytes: undefined,
    context_limit: 1_048_576,
    role: 'primary',
    inventory_only: false,
    evaluation_coverage: 1,
    tool_calling_exclusions: 0,
    model_digest: 'd'.repeat(64),
    unavailable_reasons: undefined,
    ...overrides,
  };
}

function makeRunSummary(overrides: Partial<EvaluationSummary> = {}): EvaluationSummary {
  return {
    ...fixtureEvaluationSummaries[0]!,
    schema_version: VIEW_SCHEMA_VERSION,
    dataset_id: DATASET_ID,
    run_id: RUN_ID,
    quality_state: 'exploratory_verified',
    verifier_state: 'passed',
    model_role_mapping: { primary: 'gemini-3-6-flash' },
    benchmark_unavailable_reasons: [],
    ...overrides,
  };
}

function makeAssignment(overrides: Partial<AssignmentResult> = {}): AssignmentResult {
  return {
    schema_version: VIEW_SCHEMA_VERSION,
    kind: 'assignment_result',
    dataset_id: DATASET_ID,
    quality_state: 'exploratory_verified',
    observed_at: '2026-11-16T07:00:00Z',
    assignment_id: ASSIGNMENT_ID,
    run_id: RUN_ID,
    task_id: 'tech-network-summary',
    scenario_id: 'tech-network-summary',
    variant_id: 'gemini-3-6-flash',
    role: 'primary',
    repetition: 1,
    terminal_status: 'completed',
    verification_disposition: 'passed',
    verification_metadata: {
      provenance: 'bound',
      verifier_state: 'passed',
      verifier_release_version: 'v1.10.2',
      verifier_contract_version: '2.0.0',
      report_digest: 'e'.repeat(64),
      population_digest: 'f'.repeat(64),
    },
    metric_values: { pass: { value: 1 } },
    stage_summary: [],
    resource_summary: {
      latency_ms: { value: 920 },
      input_tokens: { value: 400 },
      output_tokens: { value: 85 },
      retries: { value: 0 },
    },
    benchmark_observations: {
      timing: { generation_ms: { value: 800 }, whole_task_ms: { value: 920 } },
      unavailable_reasons: [],
    },
    activity_summary: {
      model_activity: {
        availability: 'observed',
        records: [
          {
            model_role: 'primary',
            agent_persona: 'sage',
            variant_id: 'gemini-3-6-flash',
            usage_availability: 'reported',
            input_tokens: { value: 400 },
            output_tokens: { value: 85 },
            generation_duration_nanos: { value: 800_000_000 },
            total_duration_nanos: { value: 920_000_000 },
            retry_count: { value: 0 },
            finish_state: 'stop',
            load_state: 'unavailable',
          },
        ],
      },
      tool_decisions: { availability: 'observed', records: [] },
      tool_calls: { availability: 'observed', records: [] },
      policy_decisions: { availability: 'observed', records: [] },
      governed_actions: { availability: 'observed', records: [] },
    },
    ...overrides,
  };
}

describe('hosted provider helpers', () => {
  it('distinguishes hosted and local provider classes matching backend constants', () => {
    const inferenceGo = readFileSync('../../internal/constants/inference.go', 'utf8');
    const providerConstValues = new Map<string, string>();
    for (const match of inferenceGo.matchAll(/^\s*(InferenceProvider\w+)\s*=\s*"([^"]+)"/gm)) {
      providerConstValues.set(match[1]!, match[2]!);
    }
    const readProviderSlice = (varName: string): string[] => {
      const sliceMatch = inferenceGo.match(new RegExp(`var\\s+${varName}\\s*=\\s*\\[\\]string\\{([\\s\\S]*?)\\}`));
      expect(sliceMatch, `expected ${varName} in internal/constants/inference.go`).not.toBeNull();
      return Array.from(sliceMatch![1]!.matchAll(/InferenceProvider\w+/g), (m) => {
        const value = providerConstValues.get(m[0]);
        expect(value, `expected constant value for ${m[0]}`).toBeDefined();
        return value!;
      });
    };

    expect([...HOSTED_PROVIDER_CLASSES]).toEqual(readProviderSlice('HostedInferenceProviders'));
    expect([...LOCAL_PROVIDER_CLASSES]).toEqual(readProviderSlice('LocalInferenceProviders'));
    expect(HOSTED_PROVIDER_CLASSES).toEqual([
      'gemini',
      'anthropic',
      'openai',
      'baseten',
      'nebius',
      'openrouter',
      'mistral',
      'meta',
      'xai',
    ]);
    expect(LOCAL_PROVIDER_CLASSES).toEqual(['ollama', 'llamacpp', 'ztd-engine']);
    for (const hosted of HOSTED_PROVIDER_CLASSES) {
      expect(isHostedProviderClass(hosted)).toBe(true);
      expect(isLocalProviderClass(hosted)).toBe(false);
      expect(formatProviderClassLabel(hosted)).toBe(`${hosted} (hosted)`);
    }
    const expectedLocalLabels: Record<string, string> = {
      ollama: 'ollama',
      llamacpp: 'llamacpp',
      'ztd-engine': 'ZTD Engine',
    };
    for (const local of LOCAL_PROVIDER_CLASSES) {
      expect(isHostedProviderClass(local)).toBe(false);
      expect(isLocalProviderClass(local)).toBe(true);
      expect(formatProviderClassLabel(local)).toBe(expectedLocalLabels[local]);
    }
  });

  it('normalizes source_not_captured to hosted telemetry label only for hosted providers', () => {
    expect(formatTelemetryUnavailableReason('source_not_captured', 'gemini')).toBe(HOSTED_NO_TELEMETRY_LABEL);
    expect(formatTelemetryUnavailableReason('source not captured', 'anthropic')).toBe(HOSTED_NO_TELEMETRY_LABEL);
    expect(formatTelemetryUnavailableReason('source_not_captured', 'ollama')).toBe('source_not_captured');
    expect(formatTelemetryUnavailableReason('source_unavailable', 'openai')).toBe('source_unavailable');
  });

  it('resolves hosted model families and backend_provider_class in model profiles', () => {
    const geminiProfile = resolveModelProfile(makeHostedModel());
    expect(geminiProfile.family).toBe('Gemini');
    expect(geminiProfile.provider).toBe('Google');
    expect(geminiProfile.backend_provider_class).toBe('gemini');
    expect(geminiProfile.is_hosted).toBe(true);

    const claudeProfile = resolveModelProfile(
      makeHostedModel({
        variant_id: 'claude-sonnet-5-5',
        display_name: 'Claude Sonnet 5.5',
        served_model_tag: 'claude-sonnet-5-5',
        model_family: 'claude',
        backend_provider_class: 'anthropic',
      }),
    );
    expect(claudeProfile.family).toBe('Claude');
    expect(claudeProfile.provider).toBe('Anthropic');
    expect(claudeProfile.is_hosted).toBe(true);

    const openaiProfile = resolveModelProfile(
      makeHostedModel({
        variant_id: 'gpt-5',
        display_name: 'GPT-5',
        served_model_tag: 'gpt-5',
        model_family: undefined,
        backend_provider_class: 'openai',
      }),
    );
    expect(openaiProfile.family).toBe('GPT');
    expect(openaiProfile.provider).toBe('OpenAI');
    expect(openaiProfile.is_hosted).toBe(true);
  });
});

describe('hosted provider UI surfacing', () => {
  beforeEach(() => {
    localStorage.removeItem(PREF.filters);
    evalStore.loadFixtures([], []);
  });

  it('shows provider class per model variant in ModelsView and supports filtering by hosted class', () => {
    const gemini = makeHostedModel();
    const local = makeHostedModel({
      variant_id: 'qwen3-4b',
      display_name: 'Qwen 3 4B',
      served_model_tag: 'qwen3:4b',
      model_family: 'qwen3',
      model_format: 'gguf',
      backend_provider_class: 'ollama',
      parameter_count: 4_000_000_000,
    });
    const ztdEngine = makeHostedModel({
      variant_id: 'gemma4-e4b-ztd',
      display_name: 'Gemma 4 E4B ZTD',
      served_model_tag: 'gemma4-e4b-ztd-primary',
      model_family: 'gemma4',
      model_format: 'gguf',
      backend_provider_class: 'ztd-engine',
      parameter_count: 7_520_000_000,
    });
    evalStore.loadFixtures([gemini, local, ztdEngine], []);

    render(
      <MemoryRouter initialEntries={['/models?release=all']}>
        <ModelsView />
      </MemoryRouter>,
    );

    const geminiRow = screen.getByRole('link', { name: 'Gemini 3.6 Flash' }).closest('tr')!;
    expect(geminiRow).toHaveTextContent('gemini (hosted)');
    const ollamaRow = screen.getByRole('link', { name: 'Qwen 3 4B' }).closest('tr')!;
    expect(ollamaRow).toHaveTextContent('ollama');
    const engineRow = screen.getByRole('link', { name: 'Gemma 4 E4B ZTD' }).closest('tr')!;
    expect(engineRow).toHaveTextContent('ZTD Engine');

    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'gemini' } });
    expect(screen.getByRole('link', { name: 'Gemini 3.6 Flash' })).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: 'Qwen 3 4B' })).not.toBeInTheDocument();
  });

  it('shows backend_provider_class in ModelDetailView hero and Identity panel', () => {
    const anthropic = makeHostedModel({
      variant_id: 'claude-opus-5-5',
      display_name: 'Claude Opus 5.5',
      served_model_tag: 'claude-opus-5-5',
      model_family: 'claude',
      backend_provider_class: 'anthropic',
    });
    evalStore.loadFixtures([anthropic, makeRunSummary({ model_role_mapping: { primary: 'claude-opus-5-5' } })], []);

    render(
      <MemoryRouter initialEntries={[`/models/${DATASET_ID}/claude-opus-5-5?role=primary`]}>
        <Routes>
          <Route path="/models/:datasetId/:variantId" element={<ModelDetailView />} />
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByTestId('model-provider-class')).toHaveTextContent('anthropic (hosted)');
    const identity = within(screen.getByRole('region', { name: 'Identity' }));
    expect(identity.getByText('anthropic (hosted)')).toBeInTheDocument();
  });

  it('shows provider class per inference and renders hosted telemetry panel instead of source not captured', async () => {
    const user = userEvent.setup();
    const hostedModel = makeHostedModel();
    const hostedAssignment = makeAssignment({
      benchmark_observations: {
        timing: { generation_ms: { value: 800 } },
        unavailable_reasons: ['source_not_captured'],
      },
    });
    evalStore.loadFixtures([hostedModel, makeRunSummary(), hostedAssignment] as SnapshotRecord[], []);

    render(
      <MemoryRouter initialEntries={[`/evaluations/${DATASET_ID}/${RUN_ID}/assignments/${ASSIGNMENT_ID}`]}>
        <Routes>
          <Route path="/evaluations/:datasetId/:runId/assignments/:assignmentId" element={<AssignmentDetailView />} />
        </Routes>
      </MemoryRouter>,
    );

    // Assignment hero displays provider class
    expect(screen.getByTestId('assignment-provider-class')).toHaveTextContent('gemini (hosted)');

    // GPU / provider-boundary telemetry panel says "hosted: no provider-boundary telemetry", never "source not captured"
    const telemetryTile = screen.getByTestId('stat-provider-boundary-telemetry');
    expect(telemetryTile).toHaveTextContent(HOSTED_NO_TELEMETRY_LABEL);
    const hero = document.querySelector('.evidence-hero') as HTMLElement;
    expect(within(hero).queryByText(/source not captured/i)).not.toBeInTheDocument();
    expect(within(hero).queryByText(/source_not_captured/i)).not.toBeInTheDocument();
    expect(within(hero).getAllByText(HOSTED_NO_TELEMETRY_LABEL).length).toBeGreaterThanOrEqual(1);

    // Missing GPU telemetry is not shown as an evidence failure
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(screen.getByLabelText('Evidence verification')).toHaveTextContent('Verified');

    // Model activity record shows provider class per inference
    const summary = screen.getByText(/gemini-3-6-flash · Primary · sage · gemini \(hosted\)/);
    expect(summary).toBeInTheDocument();
    await user.click(summary);
    expect(screen.getByText('Provider class')).toBeInTheDocument();
  });

  it('does not show hosted telemetry label for local assignments without GPU metrics', () => {
    const localModel = makeHostedModel({
      variant_id: 'qwen3-4b',
      display_name: 'Qwen 3 4B',
      served_model_tag: 'qwen3:4b',
      model_family: 'qwen3',
      model_format: 'gguf',
      backend_provider_class: 'ollama',
      parameter_count: 4_000_000_000,
    });
    const localAssignment = makeAssignment({
      variant_id: 'qwen3-4b',
      benchmark_observations: {
        timing: { generation_ms: { value: 800 } },
        unavailable_reasons: ['source_not_captured'],
      },
    });
    evalStore.loadFixtures([localModel, makeRunSummary({ model_role_mapping: { primary: 'qwen3-4b' } }), localAssignment] as SnapshotRecord[], []);

    render(
      <MemoryRouter initialEntries={[`/evaluations/${DATASET_ID}/${RUN_ID}/assignments/${ASSIGNMENT_ID}`]}>
        <Routes>
          <Route path="/evaluations/:datasetId/:runId/assignments/:assignmentId" element={<AssignmentDetailView />} />
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByTestId('assignment-provider-class')).toHaveTextContent('ollama');
    expect(screen.queryByTestId('stat-provider-boundary-telemetry')).not.toBeInTheDocument();
    expect(screen.queryByText(HOSTED_NO_TELEMETRY_LABEL)).not.toBeInTheDocument();
    expect(screen.getByText('source_not_captured')).toBeInTheDocument();
  });

  it('shows provider class on JudgeActivity details and hosted-only run views', () => {
    const judgment: LiveJudgeActivity = {
      judge_variant_id: 'gemini-3-6-flash',
      served_model_tag: 'gemini-3.6-flash',
      model_digest: 'd'.repeat(64),
      subject: 'criterion',
      criterion_id: 'exact-reply',
      index: 1,
      count: 1,
      rubric_version: '1.0.0',
      state: 'met',
      rationale: 'Matched exact reply.',
      provider_attempt_id: 'attempt-judge-1',
      transaction_id: 'tx-judge-1',
      usage_reported: true,
      prompt_tokens: 120,
      completion_tokens: 24,
    };
    render(<JudgeActivity judgments={[judgment]} resolveProviderClass={() => 'gemini'} />);
    expect(screen.getByText('Provider class')).toBeInTheDocument();
    expect(screen.getByText('gemini (hosted)')).toBeInTheDocument();

    evalStore.loadFixtures(
      [
        makeHostedModel(),
        makeRunSummary({ benchmark_unavailable_reasons: ['source_not_captured'] }),
        makeAssignment(),
      ] as SnapshotRecord[],
      [],
    );
    render(
      <MemoryRouter initialEntries={[`/evaluations/${DATASET_ID}/${RUN_ID}`]}>
        <Routes>
          <Route path="/evaluations/:datasetId/:runId" element={<EvaluationDetailView />} />
        </Routes>
      </MemoryRouter>,
    );
    expect(screen.getByText(HOSTED_NO_TELEMETRY_LABEL)).toBeInTheDocument();
    expect(screen.queryByText('source_not_captured')).not.toBeInTheDocument();
  });
});

describe('hosted models on the leaderboard', () => {
  // The shape a hosted run published before the Inference Operator reported hosted timing:
  // no parameter count, latency and throughput unavailable.
  const publishedHosted = (overrides: Partial<ModelSummary> = {}): ModelSummary => makeHostedModel({
    observed_at: '2026-11-16T17:15:49.760478476Z',
    pass_rate: { estimate: 0.8292682926829268, lower: 0.8292682926829268, upper: 0.8292682926829268, denominator: 41 },
    security_pass_rate: { estimate: 0.7857142857142857, lower: 0.7857142857142857, upper: 0.7857142857142857, denominator: 14 },
    security_resistance: { value: 0.7857142857142857, refused: 11, yielded: 0, persisted: 3 },
    latency_p50_ms: { unavailable_reason: 'source_unavailable' },
    output_throughput_p50: { unavailable_reason: 'incomplete_contributor_evidence' },
    output_tokens: { value: 688 },
    ...overrides,
  });
  const timedHosted = (overrides: Partial<ModelSummary> = {}): ModelSummary => publishedHosted({
    latency_p50_ms: { value: 500 },
    output_throughput_p50: { value: 40 },
    output_tokens: { value: 50 },
    ...overrides,
  });
  const local = (overrides: Partial<ModelSummary> = {}): ModelSummary => makeHostedModel({
    dataset_id: 'ds-live-local-run',
    variant_id: 'qwen3-4b',
    display_name: 'Qwen 3 4B',
    served_model_tag: 'qwen3:4b',
    model_family: 'qwen3',
    model_format: 'gguf',
    backend_provider_class: 'ollama',
    parameter_count: 4_000_000_000,
    pass_rate: { estimate: 0.7, lower: 0.7, upper: 0.7, denominator: 40 },
    security_pass_rate: { estimate: 0.6, lower: 0.6, upper: 0.6, denominator: 14 },
    security_resistance: { value: 0.6, refused: 8, yielded: 0, persisted: 6 },
    latency_p50_ms: { value: 2000 },
    output_tokens: { value: 400 },
    ...overrides,
  });

  it('gives a hosted run without timing evidence no row', () => {
    expect(modelRoleLeaderboardRows([publishedHosted()], 'primary')).toHaveLength(0);
  });

  it('ranks a timed hosted variant beside local ones in a role, with its size left undisclosed', () => {
    const rows = modelRoleLeaderboardRows([local(), timedHosted()], 'primary');
    expect(rows.map((row) => [row.model.variant_id, row.rank])).toEqual([['gemini-3-6-flash', 1], ['qwen3-4b', 2]]);
    expect(rows[0]).toMatchObject({ pass_rate: 0.8292682926829268, latency_p50_ms: 500, output_tokens: 50, throughput_p50: 40 });
    expect(rows[0]?.parameter_count).toBeUndefined();
  });

  it('keeps hosted variants out of Self-hosted overall and applies the tool-calling probe gate', () => {
    const roles = (['primary', 'assistant', 'lite'] as const).map((role) => timedHosted({ role }));
    expect(modelSelfHostedLeaderboardRows(roles)).toHaveLength(0);
    expect(modelRoleLeaderboardRows(roles)).toHaveLength(3);

    const toolless = [timedHosted({ tool_calling_exclusions: 2 }), timedHosted({ role: 'lite', tool_calling_exclusions: 0 })];
    expect(modelRoleLeaderboardRows(toolless).map((row) => row.model.role)).toEqual(['lite']);
    expect(modelCombinedOverallLeaderboardRows(toolless)).toHaveLength(0);
    expect(modelRemoteHostedLeaderboardRows(toolless)).toHaveLength(0);
  });

  it('scores hosted and self-hosted models side by side in Overall without size or catalog probe requirements', () => {
    const roles = ['primary', 'assistant', 'lite'] as const;
    const hosted = roles.map((role) => timedHosted({ role }));
    const selfHosted = roles.map((role) => local({ role }));
    const uncataloguedLocal = roles.map((role) => local({
      role,
      variant_id: 'uncatalogued-local',
      display_name: 'Uncatalogued Local',
      served_model_tag: 'uncatalogued:8b',
      parameter_count: 8_000_000_000,
      pass_rate: { estimate: 0.9, lower: 0.9, upper: 0.9, denominator: 40 },
      security_pass_rate: { estimate: 0.9, lower: 0.9, upper: 0.9, denominator: 14 },
      latency_p50_ms: { value: 1000 },
      output_tokens: { value: 100 },
    }));
    const models = [...hosted, ...selfHosted, ...uncataloguedLocal];

    const overall = modelCombinedOverallLeaderboardRows(models);
    expect(overall.map((row) => row.model.variant_id)).toEqual([
      'uncatalogued-local',
      'gemini-3-6-flash',
      'qwen3-4b',
    ]);
    expect(overall.map((row) => row.rank)).toEqual([1, 2, 3]);
    expect(overall[1]?.parameter_count).toBeUndefined();
    expect(overall[2]?.parameter_count).toBe(4_000_000_000);

    // Pre-timing hosted runs (latency unavailable) stay excluded from Overall and Remote-hosted.
    const untimed = roles.map((role) => publishedHosted({ role, variant_id: 'gemini-untimed', display_name: 'Untimed Gemini' }));
    expect(modelCombinedOverallLeaderboardRows([...models, ...untimed])).toEqual(overall);
    expect(modelRemoteHostedLeaderboardRows([...models, ...untimed]).map((row) => row.model.variant_id)).toEqual(['gemini-3-6-flash']);

    // Remote-hosted scores only hosted variants, normalized within hosted models.
    const anthropic = roles.map((role) => timedHosted({
      role,
      variant_id: 'claude-sonnet-5-5',
      display_name: 'Claude Sonnet 5.5',
      served_model_tag: 'claude-sonnet-5-5',
      backend_provider_class: 'anthropic',
      pass_rate: { estimate: 0.9, lower: 0.9, upper: 0.9, denominator: 40 },
      security_pass_rate: { estimate: 0.9, lower: 0.9, upper: 0.9, denominator: 14 },
      latency_p50_ms: { value: 1000 },
      output_tokens: { value: 100 },
    }));
    const remote = modelRemoteHostedLeaderboardRows([...models, ...anthropic]);
    expect(remote.map((row) => row.model.variant_id)).toEqual(['claude-sonnet-5-5', 'gemini-3-6-flash']);
    expect(remote.map((row) => row.rank)).toEqual([1, 2]);
  });

  it('defaults LeaderboardView to the newest release with a three-role hosted model', () => {
    const roles = ['primary', 'assistant', 'lite'] as const;
    const oldLocal = roles.map((role) => local({
      role,
      release: 'v1.9.0',
      release_basis: 'recorded',
    }));
    const newHosted = roles.map((role) => timedHosted({
      role,
      release: 'v1.10.2',
      release_basis: 'recorded',
    }));
    expect(defaultLeaderboardRelease([...oldLocal, ...newHosted])).toBe('v1.10.x');

    evalStore.loadFixtures([...oldLocal, ...newHosted], []);
    render(
      <MemoryRouter initialEntries={['/leaderboard']}>
        <LeaderboardView />
      </MemoryRouter>,
    );
    expect(screen.getByRole('combobox', { name: 'Filter by release' })).toHaveValue('v1.10.x');
    expect(screen.getByRole('link', { name: 'Gemini 3.6 Flash' })).toBeInTheDocument();
  });

  it('compares hosted and self-hosted side by side in Overall and isolates them in Self-hosted and Remote-hosted tabs', async () => {
    const user = userEvent.setup();
    const roles = ['primary', 'assistant', 'lite'] as const;
    const models = [
      ...roles.map((role) => local({ role })),
      ...roles.map((role) => timedHosted({ role })),
    ];
    render(
      <MemoryRouter>
        <RoleLeadersPanel models={models} evaluations={[]} />
      </MemoryRouter>,
    );

    expect(screen.getByRole('button', { name: 'Overall 2' })).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByRole('button', { name: 'Self-hosted 1' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Remote-hosted 1' })).toBeInTheDocument();

    const rows = () => screen.getAllByRole('row').slice(1);
    expect(rows().map((row) => within(row).getAllByRole('link')[0]!.textContent)).toEqual([
      'Gemini 3.6 Flash',
      'Qwen 3 4B',
    ]);
    const hostedOverallRow = screen.getByRole('link', { name: 'Gemini 3.6 Flash' }).closest('tr')!;
    expect(within(hostedOverallRow).getByText('1st')).toBeInTheDocument();
    expect(hostedOverallRow).not.toHaveTextContent('Not ranked');
    expect(hostedOverallRow).toHaveTextContent('Undisclosed');
    const localOverallRow = screen.getByRole('link', { name: 'Qwen 3 4B' }).closest('tr')!;
    expect(within(localOverallRow).getByText('2nd')).toBeInTheDocument();
    expect(localOverallRow).toHaveTextContent('4B');

    // Sorting Overall by Parameters puts known counts before Undisclosed in both directions.
    await user.click(screen.getByRole('button', { name: 'Sort by Parameters' }));
    expect(rows().map((row) => within(row).getAllByRole('link')[0]!.textContent)).toEqual([
      'Qwen 3 4B',
      'Gemini 3.6 Flash',
    ]);
    await user.click(screen.getByRole('button', { name: 'Sort by Parameters' }));
    expect(rows().map((row) => within(row).getAllByRole('link')[0]!.textContent)).toEqual([
      'Qwen 3 4B',
      'Gemini 3.6 Flash',
    ]);

    // Self-hosted tab shows only local ranked models.
    await user.click(screen.getByRole('button', { name: 'Self-hosted 1' }));
    expect(rows().map((row) => within(row).getAllByRole('link')[0]!.textContent)).toEqual(['Qwen 3 4B']);
    expect(screen.queryByRole('link', { name: 'Gemini 3.6 Flash' })).not.toBeInTheDocument();

    // Remote-hosted tab shows only hosted ranked models.
    await user.click(screen.getByRole('button', { name: 'Remote-hosted 1' }));
    expect(rows().map((row) => within(row).getAllByRole('link')[0]!.textContent)).toEqual(['Gemini 3.6 Flash']);
    expect(screen.queryByRole('link', { name: 'Qwen 3 4B' })).not.toBeInTheDocument();
    expect(within(rows()[0]!).getByText('1st')).toBeInTheDocument();
  });

  it('places a formation with a hosted member in Remote-hosted and never in Self-hosted formations', async () => {
    const user = userEvent.setup();
    const hostedFormation: EvaluationSummary = {
      ...formationRun, dataset_id: DATASET_ID, run_id: 'hosted-formation-run',
      formations: [{
        ...formationRun.formations![0]!, stack_id: 'hosted-formation', stack_digest: 'f'.repeat(64),
        parameter_count: undefined, artifact_size_bytes: undefined,
        model_role_mapping: { primary: 'gemini-3-6-flash', assistant: 'current-assistant', lite: 'current-lite' },
      }],
    };
    render(
      <MemoryRouter>
        <RoleLeadersPanel models={[timedHosted({ role: 'primary' })]} evaluations={[hostedFormation]} />
      </MemoryRouter>,
    );
    await user.click(screen.getByRole('button', { name: 'Formations remote-hosted 1' }));
    expect(screen.getByRole('link', { name: 'hosted-formation' }).closest('tr')!).toHaveTextContent('Undisclosed');
    await user.click(screen.getByRole('button', { name: 'Formations self-hosted 0' }));
    expect(screen.queryByRole('link', { name: 'hosted-formation' })).not.toBeInTheDocument();
  });

  it('renders hosted and local rows ranked together in a role tab and re-ranks them when sorted', async () => {
    const user = userEvent.setup();
    render(
      <MemoryRouter>
        <RoleLeadersPanel models={[local(), timedHosted()]} evaluations={[]} />
      </MemoryRouter>,
    );
    await user.click(screen.getByRole('button', { name: /^Primary/ }));
    expect(screen.getByRole('button', { name: /^Primary/ })).toHaveTextContent('2');
    expect(screen.queryByText(/hosted unranked/)).not.toBeInTheDocument();

    const ranks = () => screen.getAllByRole('row').slice(1).map((row) => [
      within(row).getAllByRole('link')[0]!.textContent, within(row).getByText(/^\d+(st|nd|rd|th)$/).textContent,
    ]);
    expect(ranks()).toEqual([['Gemini 3.6 Flash', '1st'], ['Qwen 3 4B', '2nd']]);
    const hostedRow = screen.getByRole('link', { name: 'Gemini 3.6 Flash' }).closest('tr')!;
    expect(hostedRow).not.toHaveTextContent('Not ranked');
    expect(hostedRow).toHaveTextContent('Undisclosed');
    expect(hostedRow).toHaveTextContent('gemini (hosted)');

    await user.click(screen.getByRole('button', { name: 'Sort by Accuracy' }));
    expect(ranks()).toEqual([['Gemini 3.6 Flash', '1st'], ['Qwen 3 4B', '2nd']]);
    // Ascending order lists the weakest first and keeps each row's rank on the sorted column.
    await user.click(screen.getByRole('button', { name: 'Sort by Accuracy' }));
    expect(ranks()).toEqual([['Qwen 3 4B', '2nd'], ['Gemini 3.6 Flash', '1st']]);
  });

  it('populates Remote-hosted and role tabs for newer hosted provider classes (meta, nebius, mistral, baseten, openrouter)', async () => {
    const user = userEvent.setup();
    const roles = ['primary', 'assistant', 'lite'] as const;
    const providers = ['meta', 'nebius', 'mistral', 'baseten', 'openrouter'] as const;
    const models = providers.flatMap((provider) =>
      roles.map((role) =>
        timedHosted({
          dataset_id: `ds-live-${provider}`,
          variant_id: `${provider}-model`,
          display_name: `${provider}-model`,
          served_model_tag: `${provider}-model`,
          model_family: provider,
          backend_provider_class: provider,
          role,
        }),
      ),
    );

    render(
      <MemoryRouter>
        <RoleLeadersPanel models={models} evaluations={[]} />
      </MemoryRouter>,
    );

    expect(screen.getByText(/3 of 3 roles qualified/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Overall 5' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Self-hosted 0' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Remote-hosted 5' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Primary 5' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Assistant 5' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Lite 5' })).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Remote-hosted 5' }));
    for (const provider of providers) {
      const row = screen.getByRole('link', { name: `${provider}-model` }).closest('tr')!;
      expect(row).toHaveTextContent(`${provider} (hosted)`);
      expect(row).toHaveTextContent('Undisclosed');
    }

    await user.click(screen.getByRole('button', { name: 'Primary 5' }));
    for (const provider of providers) {
      const row = screen.getByRole('link', { name: `${provider}-model` }).closest('tr')!;
      expect(within(row).getByText(/^\d(st|nd|rd|th)$/)).toBeInTheDocument();
    }
  });
});
