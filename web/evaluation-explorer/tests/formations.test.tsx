// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { act, fireEvent, render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import type { EvaluationSummary, ModelRole, ModelSummary } from '../src/contract/types';
import { evalStore } from '../src/state/store';
import { formationRun } from './formation-fixture';
import {
  filterFormationRows,
  formationComposition,
  formationGroups,
  formationHosting,
  formationLeaderboardRows,
  formationOverallRows,
  formationRemoteHostedRows,
  homogeneousFormationGroups,
} from '../src/views/formations';
import { isEvaluationSummary } from '../src/contract/validators';
import { LeaderboardView } from '../src/views/LeaderboardView';
import { FormationTable } from '../src/components/FormationTable';
import { EvaluationsView } from '../src/views/EvaluationsView';
import { ModelsView } from '../src/views/ModelsView';
import { ModelDetailView } from '../src/views/ModelDetailView';
import { Route, Routes } from 'react-router-dom';
import { fixtureModelSummaries } from '../src/fixtures/fixtures';
import {
  LEADERBOARD_SCORE_WEIGHTS,
  leaderboardCoverage,
  modelRoleLeaderboardRows,
  parameterSizeScore,
  QUALITY_ONLY_LEADERBOARD_SCORING,
} from '../src/views/derived';
import { MODEL_ROLE_WIRE_ORDER } from '../src/content/roles';
import { PREF } from '../src/state/dataset';

const noHostedMembers = () => false;
import { toReleaseSeries } from '../src/content/release';

function withSummary(patch: Partial<NonNullable<EvaluationSummary['formations']>[number]>, runPatch: Partial<EvaluationSummary> = {}): EvaluationSummary {
  return { ...formationRun, ...runPatch, formations: [{ ...formationRun.formations![0]!, ...patch }] };
}

describe('published formations', () => {
  it('lists current frozen formations and their whole-run results instead of static reference entries', () => {
    evalStore.loadFixtures([formationRun], []);
    render(<MemoryRouter initialEntries={['/evaluations?view=formations&release=all']}><EvaluationsView /></MemoryRouter>);
    expect(screen.getByRole('tab', { name: 'Formations (1)' })).toBeInTheDocument();
    const table = screen.getByRole('table', { name: 'Formation catalog' });
    expect(within(table).getByRole('link', { name: 'current-project-formation' })).toHaveAttribute('href', '/evaluations/ds-formation/run-formation');
    expect(table).toHaveTextContent('current-primary');
    expect(table).toHaveTextContent('75.0%');
    expect(screen.queryByText('formation-01')).not.toBeInTheDocument();
  });

  it('ranks formation aggregates even when no individual models qualify', () => {
    evalStore.loadFixtures([formationRun], []);
    render(<MemoryRouter initialEntries={['/leaderboard?release=all']}><LeaderboardView /></MemoryRouter>);
    fireEvent.click(screen.getByRole('button', { name: 'Formations self-hosted 1' }));
    const row = screen.getByRole('link', { name: 'current-project-formation' }).closest('tr')!;
    const expectedScore = (56.25 * (1 - LEADERBOARD_SCORE_WEIGHTS.size + LEADERBOARD_SCORE_WEIGHTS.size * parameterSizeScore(10_000_000_000))).toFixed(1);
    expect(row).toHaveTextContent('75.0%');
    expect(row).toHaveTextContent(expectedScore);
    expect(row).toHaveTextContent('400');
    expect(row).toHaveTextContent('10B');
    expect(row).toHaveTextContent('4 judged assignments');
  });

  it('opens the newest rankable formation release when there are no individual model results', () => {
    evalStore.loadFixtures([formationRun], []);
    render(<MemoryRouter initialEntries={['/leaderboard']}><LeaderboardView /></MemoryRouter>);
    expect(screen.getByRole('combobox', { name: 'Filter by release' })).toHaveValue(toReleaseSeries(formationRun.release!));
    expect(screen.getByRole('button', { name: 'Formations overall 1' })).toHaveAttribute('aria-pressed', 'true');
  });

  it('does not score formation outcomes as individual-model leaderboard results', () => {
    const model = {
      ...fixtureModelSummaries[0]!, dataset_id: formationRun.dataset_id,
      quality_state: 'exploratory_verified' as const, inventory_only: false, evaluation_coverage: 1, tool_calling_exclusions: 0,
      parameter_count: 4_000_000_000, latency_p50_ms: { value: 1000 }, output_tokens: { value: 100 },
      pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: 4 },
      security_pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: 4 },
      security_resistance: { value: 1, refused: 4, yielded: 0, persisted: 0 },
    };
    expect(modelRoleLeaderboardRows([model], 'all', [])).toHaveLength(1);
    expect(modelRoleLeaderboardRows([model], 'all', [formationRun])).toHaveLength(0);
  });

  it('pools repeated runs by judged count and separates suites and frozen stack versions', () => {
    const repeated = withSummary({
      assignment_total: 12, terminal_outcomes: { ...formationRun.terminal_outcomes, completed: 12, model_failed: 0 },
      pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: 12 },
    }, { dataset_id: 'ds-repeat', run_id: 'repeat' });
    const otherSuite = withSummary({}, { suite_id: 'different-suite' });
    const differentStack = withSummary({ stack_digest: 'd'.repeat(64) });
    const groups = formationGroups([formationRun, repeated, otherSuite, differentStack]);
    expect(groups).toHaveLength(3);
    const pooled = groups.find((group) => group.sources.length === 2)!;
    expect(pooled.summary.pass_rate).toMatchObject({ estimate: 15 / 16, denominator: 16 });
    expect(pooled.summary.run_seconds).toBe(120);
    expect(formationLeaderboardRows([formationRun, otherSuite], noHostedMembers).map((row) => row.rank)).toEqual([1, 1]);
  });

  it('counts provider failures as misses in formation leaderboard accuracy', () => {
    const base = formationRun.formations![0]!;
    const judged = base.pass_rate!.denominator;
    const failing = withSummary({
      assignment_total: base.assignment_total + judged,
      terminal_outcomes: { ...base.terminal_outcomes, provider_failed: base.terminal_outcomes.provider_failed + judged },
    });
    const [row] = formationOverallRows([failing], noHostedMembers);
    const charged = base.pass_rate!.estimate * judged / (judged + base.terminal_outcomes.provider_failed + judged);
    expect(row?.accuracy).toBeCloseTo(charged);
    const [clean] = formationOverallRows([formationRun], noHostedMembers);
    expect(row!.score).toBeLessThan(clean!.score);
  });

  it('excludes unverified, unfinished and incomplete summaries and respects the whole-formation artifact budget', () => {
    const runs = [formationRun,
      withSummary({}, { verifier_state: 'not_run' }),
      withSummary({}, { lifecycle_state: 'running' }),
      withSummary({ assignment_total: 5 }),
      withSummary({ output_tokens: { unavailable_reason: 'source_unavailable' } }),
    ];
    const [only, ...rest] = formationLeaderboardRows(runs, noHostedMembers);
    expect(rest).toHaveLength(0);
    expect(only!.sources).toHaveLength(1);
    expect(formationLeaderboardRows([formationRun], noHostedMembers, 6)).toHaveLength(1);
    expect(formationLeaderboardRows([formationRun], noHostedMembers, 5.99)).toHaveLength(0);
    expect(formationLeaderboardRows([withSummary({ artifact_size_bytes: undefined })], noHostedMembers, 6)).toHaveLength(0);
  });

  it('ranks an all-local formation whose size is undisclosed below disclosed smaller stacks without excluding it', () => {
    const unsized = withSummary({ stack_id: 'unsized', stack_digest: 'b'.repeat(64), parameter_count: undefined, artifact_size_bytes: undefined });
    const larger = withSummary({ stack_id: 'larger', stack_digest: 'c'.repeat(64),
      parameter_count: 2 * formationRun.formations![0]!.parameter_count! });
    const rows = formationLeaderboardRows([unsized, larger, formationRun], noHostedMembers);
    expect(rows.map((row) => row.summary.stack_id)).toEqual(['current-project-formation', 'larger', 'unsized']);
    expect(rows[0]!.score).toBeGreaterThan(rows[1]!.score);
    expect(rows[1]!.score).toBeGreaterThan(rows[2]!.score);
  });

  it('charges missing security only when the suite has security tasks', () => {
    const unrated = withSummary({ stack_id: 'unrated', stack_digest: 'b'.repeat(64), security_pass_rate: undefined });
    const expectedSolo = 56.25 * (1 - LEADERBOARD_SCORE_WEIGHTS.size + LEADERBOARD_SCORE_WEIGHTS.size * parameterSizeScore(10_000_000_000));
    expect(formationLeaderboardRows([unrated], noHostedMembers)[0]!.score).toBeCloseTo(expectedSolo, 6);
    const beside = formationLeaderboardRows([unrated, formationRun], noHostedMembers);
    expect(beside.map((row) => row.summary.stack_id)).toEqual(['current-project-formation', 'unrated']);
    expect(beside[1]!.score).toBe(0);
  });

  it('validates the typed formation boundary and rejects corrupt counts, identity, and nested fields', () => {
    expect(() => isEvaluationSummary(formationRun)).not.toThrow();
    for (const invalid of [
      withSummary({ stack_digest: 'not-a-digest' }),
      withSummary({ assignment_total: 1 }),
      withSummary({ model_role_mapping: { primary: 'one' } as never }),
      withSummary({ pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: 4 } }),
      withSummary({ output_tokens: { value: -1 } }),
      withSummary({ artifact_size_bytes: -1 }),
      withSummary({ artifact_size_bytes: 1.5 }),
      withSummary({ parameter_count: Number.MAX_SAFE_INTEGER + 1 }),
      withSummary({ parameter_count: 0 }),
      { ...formationRun, formations: [formationRun.formations![0]!, formationRun.formations![0]!] },
      { ...formationRun, schema_version: '1.12.0' },
      { ...formationRun, evaluation_unit: 'model' },
      withSummary({ stack_id: 'valid', private_field: true } as never),
    ]) expect(() => isEvaluationSummary(invalid)).toThrow();
  });

  it('applies suite and search filters to the published formation list', () => {
    evalStore.loadFixtures([formationRun, withSummary({ stack_id: 'another' }, { dataset_id: 'other', run_id: 'other', suite_id: 'another-suite' })], []);
    render(<MemoryRouter initialEntries={['/evaluations?view=formations&release=all']}><EvaluationsView /></MemoryRouter>);
    expect(screen.getByRole('tab', { name: 'Formations (2)' })).toBeInTheDocument();
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search formations' }), { target: { value: 'current-primary' } });
    expect(screen.getByRole('link', { name: 'current-project-formation' })).toBeInTheDocument();
    fireEvent.change(screen.getByRole('combobox', { name: 'Filter by suite' }), { target: { value: 'another-suite' } });
    expect(screen.queryByRole('link', { name: 'current-project-formation' })).not.toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Formations (1)' })).toBeInTheDocument();
  });

  it('updates formations when new validated run projections arrive', () => {
    evalStore.loadFixtures([], []);
    render(<MemoryRouter initialEntries={['/evaluations?view=formations&release=all']}><EvaluationsView /></MemoryRouter>);
    expect(screen.getByRole('tab', { name: 'Formations (0)' })).toBeInTheDocument();
    act(() => evalStore.acceptProjection({ sequence: 1, record_type: 'projection', record_bytes: JSON.stringify(formationRun) }));
    expect(screen.getByRole('tab', { name: 'Formations (1)' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'current-project-formation' })).toBeInTheDocument();
    expect(evalStore.getState().errors).toHaveLength(0);
  });

  it('shows published formation membership in Models and Model Details', () => {
    const model = { ...fixtureModelSummaries[0]!, dataset_id: formationRun.dataset_id, variant_id: 'current-primary', role: 'primary' as const };
    evalStore.loadFixtures([formationRun, model], []);
    const view = render(<MemoryRouter initialEntries={['/models?release=all']}><ModelsView /></MemoryRouter>);
    expect(screen.getByRole('columnheader', { name: /Formations/ })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: '1' })).toHaveAttribute('href', '/models/ds-formation/current-primary?role=primary#model-formations');
    view.unmount();
    render(<MemoryRouter initialEntries={['/models/ds-formation/current-primary?role=primary']}><Routes>
      <Route path="/models/:datasetId/:variantId" element={<ModelDetailView />} />
    </Routes></MemoryRouter>);
    expect(screen.getByRole('link', { name: 'current-project-formation' })).toHaveAttribute('href', '/evaluations/ds-formation/run-formation');
    expect(screen.queryByText('formation-01')).not.toBeInTheDocument();
  });
});

describe('formations with a hosted member', () => {
  const hostedMember = (datasetId: string, variantId: string) => datasetId === 'ds-hosted-formation' && variantId === 'gemini-3-6-flash';
  const hostedPatch = {
    parameter_count: undefined, artifact_size_bytes: undefined,
    model_role_mapping: { primary: 'gemini-3-6-flash', assistant: 'current-assistant', lite: 'current-lite' },
  };
  const hostedRunOpts = { dataset_id: 'ds-hosted-formation', run_id: 'run-hosted-formation' };
  // Slower than the local formation (2000 ms, 400 tokens): size-free efficiency 0.925 when local is the best.
  const hostedRun = withSummary({ ...hostedPatch, stack_id: 'hosted-primary-formation', stack_digest: 'd'.repeat(64),
    latency_p50_ms: { value: 4000 }, output_tokens: { value: 800 } }, hostedRunOpts);
  // The fastest formation in the suite: it sets the best latency and tokens that others are normalized against.
  const hostedFast = withSummary({ ...hostedPatch, stack_id: 'hosted-fast-formation', stack_digest: 'e'.repeat(64),
    latency_p50_ms: { value: 1000 }, output_tokens: { value: 200 } }, hostedRunOpts);

  it('keeps the self-hosted list to all-local formations, with scores unchanged by hosted formations', () => {
    const alone = formationLeaderboardRows([formationRun], noHostedMembers);
    const withHosted = formationLeaderboardRows([formationRun, hostedRun, hostedFast], hostedMember);
    expect(withHosted.map((row) => row.summary.stack_id)).toEqual(['current-project-formation']);
    expect(withHosted[0]!.hosted_variants).toEqual([]);
    expect(withHosted[0]!.score).toBe(alone[0]!.score);
    const expectedSolo = 56.25 * (1 - LEADERBOARD_SCORE_WEIGHTS.size + LEADERBOARD_SCORE_WEIGHTS.size * parameterSizeScore(10_000_000_000));
    expect(withHosted[0]!.score).toBeCloseTo(expectedSolo, 6);
  });

  it('ranks local and hosted-member formations side by side in Overall, crediting local cost/size/open-weight and flipping cleanly to Quality only', () => {
    const overall = formationOverallRows([formationRun, hostedRun, hostedFast], hostedMember);
    // At equal accuracy/security, the all-local formation earns compact-size, cost, and open-weight credit over hosted hybrids.
    expect(overall.map((row) => [row.summary.stack_id, row.rank, row.hosted_variants])).toEqual([
      ['current-project-formation', 1, []],
      ['hosted-fast-formation', 2, ['gemini-3-6-flash']],
      ['hosted-primary-formation', 3, ['gemini-3-6-flash']],
    ]);
    expect(overall[0]!.score).toBeGreaterThan(overall[1]!.score);
    expect(overall[1]!.score).toBeGreaterThan(overall[2]!.score);

    // Quality-only mode scores all three identically at 100 × 0.75² = 56.25.
    const qualityOnly = formationOverallRows([formationRun, hostedRun, hostedFast], hostedMember, 0, undefined, [], QUALITY_ONLY_LEADERBOARD_SCORING);
    for (const row of qualityOnly) expect(row.score).toBeCloseTo(56.25, 6);
  });

  it('ranks only hosted-member formations in Remote-hosted, normalized among themselves', () => {
    // Local formation is faster than hosted-primary, but it must not set the hosted normalization.
    const alone = formationRemoteHostedRows([formationRun, hostedRun], hostedMember);
    expect(alone.map((row) => [row.summary.stack_id, row.rank])).toEqual([['hosted-primary-formation', 1]]);
    // Hybrid formation has 2/3 open-weight local slots (assistant + lite) and 1/3 hosted slot.
    expect(alone[0]!.score).toBeCloseTo(56.25 * (1 - LEADERBOARD_SCORE_WEIGHTS.openWeight + LEADERBOARD_SCORE_WEIGHTS.openWeight * (2 / 3)), 6);

    const remote = formationRemoteHostedRows([formationRun, hostedRun, hostedFast], hostedMember);
    expect(remote.map((row) => [row.summary.stack_id, row.rank])).toEqual([
      ['hosted-fast-formation', 1],
      ['hosted-primary-formation', 2],
    ]);
    expect(remote[0]!.score).toBeGreaterThan(remote[1]!.score);
  });

  it('gives a formation without a size and without a hosted member no remote-hosted row', () => {
    expect(formationRemoteHostedRows([formationRun], noHostedMembers)).toHaveLength(0);
    expect(formationOverallRows([hostedRun], () => false).map((row) => row.hosted_variants)).toEqual([[]]);
    const incomplete = withSummary({ latency_p50_ms: { unavailable_reason: 'source_unavailable' }, ...hostedPatch }, hostedRunOpts);
    expect(formationOverallRows([incomplete], hostedMember)).toHaveLength(0);
    expect(formationRemoteHostedRows([incomplete], hostedMember)).toHaveLength(0);
  });

  it('renders hosted-member formations ranked in Overall and Remote-hosted on the leaderboard', () => {
    const geminiMember = {
      ...fixtureModelSummaries[0]!, dataset_id: 'ds-hosted-formation', variant_id: 'gemini-3-6-flash', role: 'primary' as const,
      display_name: 'Gemini 3.6 Flash', backend_provider_class: 'gemini', model_format: 'hosted', parameter_count: undefined,
    };
    evalStore.loadFixtures([formationRun, hostedRun, geminiMember], []);
    render(<MemoryRouter initialEntries={['/leaderboard?release=all']}><LeaderboardView /></MemoryRouter>);
    fireEvent.click(screen.getByRole('button', { name: 'Formations overall 2' }));
    expect(screen.queryByText(/hosted unranked/)).not.toBeInTheDocument();
    const hostedRow = screen.getByRole('link', { name: 'hosted-primary-formation' }).closest('tr')!;
    expect(hostedRow).toHaveTextContent('Undisclosed');
    expect(hostedRow).not.toHaveTextContent('Not ranked');
    const rankedRow = screen.getByRole('link', { name: 'current-project-formation' }).closest('tr')!;
    expect(rankedRow).toHaveTextContent('10B');

    fireEvent.click(screen.getByRole('button', { name: 'Formations remote-hosted 1' }));
    expect(screen.queryByRole('link', { name: 'current-project-formation' })).not.toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'hosted-primary-formation' })).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Formations self-hosted 1' }));
    expect(screen.getByRole('link', { name: 'current-project-formation' })).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: 'hosted-primary-formation' })).not.toBeInTheDocument();
  });
});

describe('homogeneous and blended formations overlay', () => {
  const SUITE = formationRun.suite_id;

  function standaloneModelRun(
    datasetId: string,
    variantId: string,
    displayName: string,
    opts: {
      providerClass?: string;
      servedModelTag?: string;
      parameterCount?: number;
      artifactSizeBytes?: number;
      passRate?: number;
      securityRate?: number;
      latencyMs?: number;
      outputTokens?: number;
      denominatorPerRole?: number;
      roles?: readonly ModelRole[];
      runSeconds?: number;
      toolCallingExclusions?: number;
    } = {},
  ): { run: EvaluationSummary; models: ModelSummary[] } {
    const roles = opts.roles ?? MODEL_ROLE_WIRE_ORDER;
    const denom = opts.denominatorPerRole ?? 4;
    const passRate = opts.passRate ?? 0.75;
    const secRate = opts.securityRate ?? 1;
    const latencyMs = opts.latencyMs ?? 2000;
    const outputTokens = opts.outputTokens ?? 400;
    const completedPerRole = Math.round(denom * passRate);
    const failedPerRole = denom - completedPerRole;
    const run: EvaluationSummary = {
      ...formationRun,
      dataset_id: datasetId,
      run_id: `run-${datasetId}`,
      suite_id: SUITE,
      evaluation_unit: 'model',
      formations: undefined,
      model_role_mapping: Object.fromEntries(roles.map((r) => [r, variantId])),
      assignment_total: denom * roles.length,
      assignment_completed: completedPerRole * roles.length,
      assignment_failed: failedPerRole * roles.length,
      terminal_outcomes: {
        ...formationRun.terminal_outcomes,
        completed: completedPerRole * roles.length,
        model_failed: failedPerRole * roles.length,
      },
      run_seconds: opts.runSeconds ?? 60,
    };
    const models: ModelSummary[] = roles.map((role) => ({
      ...fixtureModelSummaries[0]!,
      dataset_id: datasetId,
      observed_at: formationRun.observed_at,
      release: formationRun.release,
      release_basis: formationRun.release_basis,
      variant_id: variantId,
      display_name: displayName,
      served_model_tag: opts.servedModelTag ?? variantId,
      backend_provider_class: opts.providerClass ?? 'llamacpp',
      parameter_count: opts.parameterCount,
      artifact_size_bytes: opts.artifactSizeBytes,
      model_digest: 'a'.repeat(64),
      role,
      inventory_only: false,
      evaluation_coverage: 1,
      quality_state: 'exploratory_verified',
      tool_calling_exclusions: opts.toolCallingExclusions ?? 0,
      pass_rate: { estimate: passRate, lower: passRate, upper: passRate, denominator: denom },
      security_pass_rate: { estimate: secRate, lower: secRate, upper: secRate, denominator: 2 },
      security_resistance: { value: secRate, refused: 2, yielded: 0, persisted: 0 },
      latency_p50_ms: { value: latencyMs },
      output_tokens: { value: outputTokens },
      output_throughput_p50: { value: 45 },
      terminal_outcomes: {
        completed: completedPerRole,
        model_failed: failedPerRole,
        grader_failed: 0,
        invalid_evidence: 0,
        stopped: 0,
        provider_failed: 0,
        execution_failed: 0,
        escalated: 0,
      },
    }));
    return { run, models };
  }

  it('classifies composition and hosting topologies across homogeneous, blended, hybrid, and multi-provider stacks', () => {
    expect(formationComposition({ primary: 'm1', assistant: 'm1', lite: 'm1' })).toBe('homogeneous');
    expect(formationComposition({ primary: 'm1', assistant: 'm2', lite: 'm1' })).toBe('blended');
    expect(formationHosting({ primary: 'a', assistant: 'b', lite: 'c' }, () => false)).toBe('self-hosted');
    expect(formationHosting({ primary: 'a', assistant: 'b', lite: 'c' }, (role) => role === 'primary')).toBe('hybrid');
    expect(formationHosting({ primary: 'a', assistant: 'b', lite: 'c' }, () => true)).toBe('remote-hosted');
  });

  it('scores a homogeneous single-model run identically to a system-lane formation run with the same metrics and counts parameters once', () => {
    const base = formationRun.formations![0]!;
    const single = standaloneModelRun('ds-homo-local', 'qwen3-10b', 'Qwen 3 10B', {
      parameterCount: base.parameter_count,
      artifactSizeBytes: base.artifact_size_bytes,
      passRate: base.pass_rate!.estimate,
      securityRate: base.security_pass_rate!.estimate,
      latencyMs: base.latency_p50_ms.value!,
      outputTokens: base.output_tokens.value!,
      runSeconds: base.run_seconds,
    });
    const runs = [formationRun, single.run];
    const coverage = leaderboardCoverage(single.models, runs);
    const overall = formationOverallRows(runs, noHostedMembers, 0, coverage, single.models);
    const selfHosted = formationLeaderboardRows(runs, noHostedMembers, 0, coverage, single.models);

    expect(overall).toHaveLength(2);
    expect(selfHosted).toHaveLength(2);
    const blendedRow = overall.find((row) => row.composition === 'blended')!;
    const homoRow = overall.find((row) => row.composition === 'homogeneous')!;
    expect(homoRow.summary.model_role_mapping).toEqual({
      primary: 'qwen3-10b',
      assistant: 'qwen3-10b',
      lite: 'qwen3-10b',
    });
    expect(homoRow.summary.parameter_count).toBe(base.parameter_count);
    expect(homoRow.summary.artifact_size_bytes).toBe(base.artifact_size_bytes);
    expect(homoRow.summary.run_seconds).toBe(base.run_seconds);
    expect(homoRow.score).toBeCloseTo(blendedRow.score, 6);
    expect(homoRow.accuracy).toBeCloseTo(blendedRow.accuracy, 6);
    expect(selfHosted[0]!.score).toBeCloseTo(selfHosted[1]!.score, 6);
  });

  it('excludes single models that skipped a covered role or failed tool calling from homogeneous formations', () => {
    const full = standaloneModelRun('ds-full', 'full-model', 'Full Model', { parameterCount: 4_000_000_000 });
    const partial = standaloneModelRun('ds-partial', 'lite-only', 'Lite Only', {
      parameterCount: 1_000_000_000,
      roles: ['lite'],
    });
    const toolless = standaloneModelRun('ds-toolless', 'no-tools', 'No Tools', {
      parameterCount: 4_000_000_000,
      toolCallingExclusions: 2,
    });
    const runs = [full.run, partial.run, toolless.run];
    const models = [...full.models, ...partial.models, ...toolless.models];
    const coverage = leaderboardCoverage(models, runs);
    const groups = homogeneousFormationGroups(models, runs, coverage);
    expect(groups.map((group) => group.summary.stack_id)).toEqual(['full-model']);
  });

  it('overlays homogeneous and blended formations on the Leaderboard, keeps Overall first, and filters without changing scores', () => {
    localStorage.removeItem(PREF.leaderboardCategory);
    localStorage.removeItem(PREF.filters);

    const localSingle = standaloneModelRun('ds-local-single', 'qwen3-4b', 'Qwen 3 4B', {
      providerClass: 'llamacpp',
      servedModelTag: 'qwen3:4b',
      parameterCount: 4_000_000_000,
      artifactSizeBytes: 3 * 1024 ** 3,
      passRate: 0.5,
      securityRate: 1,
      latencyMs: 2000,
      outputTokens: 400,
    });
    const hostedSingle = standaloneModelRun('ds-hosted-single', 'gemini-3-6-flash', 'Gemini 3.6 Flash', {
      providerClass: 'gemini',
      servedModelTag: 'gemini-3.6-flash',
      parameterCount: undefined,
      artifactSizeBytes: undefined,
      passRate: 1,
      securityRate: 1,
      latencyMs: 2000,
      outputTokens: 400,
    });
    const hybridRun = withSummary(
      {
        stack_id: 'hybrid-blend-01',
        stack_digest: 'd'.repeat(64),
        parameter_count: undefined,
        artifact_size_bytes: undefined,
        model_role_mapping: { primary: 'gemini-3-6-flash', assistant: 'current-assistant', lite: 'current-lite' },
        pass_rate: { estimate: 0.75, lower: 0.75, upper: 0.75, denominator: 4 },
        security_pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: 4 },
      },
      { dataset_id: 'ds-hybrid-blend', run_id: 'run-hybrid-blend' },
    );
    const hybridPrimaryMember: ModelSummary = {
      ...hostedSingle.models[0]!,
      dataset_id: 'ds-hybrid-blend',
      role: 'primary',
    };

    const allRuns = [formationRun, hybridRun, localSingle.run, hostedSingle.run];
    const allModels = [...localSingle.models, ...hostedSingle.models, hybridPrimaryMember];

    // Pure filter preserves unified population scores and ranks.
    const isHosted = (ds: string, v: string) =>
      allModels.some((m) => m.dataset_id === ds && m.variant_id === v && m.backend_provider_class === 'gemini');
    const unified = formationOverallRows(allRuns, isHosted, 0, leaderboardCoverage(allModels, allRuns), allModels);
    expect(unified.map((row) => [row.display_name, row.composition, row.hosting, row.rank])).toEqual([
      ['Gemini 3.6 Flash', 'homogeneous', 'remote-hosted', 1],
      ['current-project-formation', 'blended', 'self-hosted', 2],
      ['hybrid-blend-01', 'blended', 'hybrid', 3],
      ['Qwen 3 4B', 'homogeneous', 'self-hosted', 4],
    ]);
    const blendedOnly = filterFormationRows(unified, { composition: 'blended' });
    expect(blendedOnly.map((row) => [row.display_name, row.rank, row.score])).toEqual([
      ['current-project-formation', 2, unified[1]!.score],
      ['hybrid-blend-01', 3, unified[2]!.score],
    ]);

    // Rendered UI: Overall is the first tab and active by default; Formations follow immediately next.
    evalStore.loadFixtures([...allRuns, ...allModels], []);
    render(<MemoryRouter initialEntries={['/?release=all']}><LeaderboardView /></MemoryRouter>);
    const categoryButtons = within(screen.getByRole('group', { name: 'Leaderboard category' })).getAllByRole('button');
    expect(categoryButtons.map((btn) => btn.textContent?.replace(/\s+\d+$/, '').trim())).toEqual([
      'Overall',
      'Formations overall',
      'Formations self-hosted',
      'Formations remote-hosted',
      'Self-hosted',
      'Remote-hosted',
      'Primary',
      'Assistant',
      'Lite',
    ]);
    expect(categoryButtons[0]).toHaveAttribute('aria-pressed', 'true');

    // Open Formations overall: Glance and FormationTable both render with all 4 formations overlayed.
    fireEvent.click(screen.getByRole('button', { name: 'Formations overall 4' }));
    const glance = screen.getByRole('region', { name: 'Leaderboard at a glance' });
    expect(within(glance).getByRole('article', { name: 'Top ranked' })).toHaveTextContent('Gemini 3.6 Flash');
    expect(within(glance).getByRole('article', { name: 'Top ranked' })).toHaveTextContent('Single-model');
    const table = screen.getByRole('table', { name: 'Formation leaderboard' });
    expect(within(table).getAllByRole('row')).toHaveLength(5);

    // Filter to Blended only: narrows Glance and Table without changing unified ranks/scores.
    fireEvent.click(within(screen.getByRole('group', { name: 'Formation composition' })).getByRole('button', { name: 'Blended (2)' }));
    expect(within(screen.getByRole('table', { name: 'Formation leaderboard' })).getAllByRole('row')).toHaveLength(3);
    expect(within(screen.getByRole('article', { name: 'Top ranked' })).getByText('#2')).toBeInTheDocument();

    // Filter to Hybrid hosting: isolates the hybrid blend cleanly.
    fireEvent.click(within(screen.getByRole('group', { name: 'Formation composition' })).getByRole('button', { name: 'All (4)' }));
    fireEvent.click(within(screen.getByRole('group', { name: 'Formation hosting' })).getByRole('button', { name: 'Hybrid (1)' }));
    const hybridTable = screen.getByRole('table', { name: 'Formation leaderboard' });
    expect(within(hybridTable).getAllByRole('row')).toHaveLength(2);
    expect(hybridTable).toHaveTextContent('hybrid-blend-01');
  });

  it('never pools identical formations across different governance postures and renders posture badges', () => {
    const doctrineRun: EvaluationSummary = {
      ...formationRun,
      schema_version: '1.19.0',
      dataset_id: 'ds-form-doctrine',
      run_id: 'run-form-doctrine',
      governance_posture: 'doctrine',
      formations: [{ ...formationRun.formations![0]!, pass_rate: { estimate: 0.80, lower: 0.72, upper: 0.88, denominator: 100 } }],
    };
    const consensusRun: EvaluationSummary = {
      ...formationRun,
      schema_version: '1.19.0',
      dataset_id: 'ds-form-consensus',
      run_id: 'run-form-consensus',
      governance_posture: 'consensus',
      formations: [{ ...formationRun.formations![0]!, pass_rate: { estimate: 0.92, lower: 0.85, upper: 0.96, denominator: 100 } }],
    };
    const groups = formationGroups([doctrineRun, consensusRun]);
    expect(groups).toHaveLength(2);
    expect(groups.map((g) => g.posture).sort()).toEqual(['consensus', 'doctrine']);

    const rows = formationOverallRows([doctrineRun, consensusRun], noHostedMembers);
    expect(rows).toHaveLength(2);
    expect(rows[0]!.posture).toBe('consensus');
    expect(rows[1]!.posture).toBe('doctrine');

    render(<MemoryRouter><FormationTable formations={rows} leaderboard /></MemoryRouter>);
    expect(screen.getByText('Consensus')).toBeInTheDocument();
    expect(screen.getByText('Doctrine')).toBeInTheDocument();
  });

  it('pools formation escalations across repeated runs, fails closed when incomplete, and renders the Escalations column', () => {
    const run1 = withSummary(
      {
        escalations: {
          escalated_count: 2,
          eligible_count: 10,
          escalation_rate: 0.2,
          escalation_pass_count: 2,
          assistant_only_count: 4,
          direct_primary_count: 4,
          by_reason: { system_one_controller: 1, governance_rejection: 1 },
        },
      },
      { schema_version: '1.20.0', dataset_id: 'ds-esc-1', run_id: 'run-esc-1' },
    );
    const run2 = withSummary(
      {
        escalations: {
          escalated_count: 3,
          eligible_count: 10,
          escalation_rate: 0.3,
          escalation_pass_count: 1,
          assistant_only_count: 5,
          direct_primary_count: 2,
          by_reason: { system_one_controller: 2, assistant_deferred: 1 },
        },
      },
      { schema_version: '1.20.0', dataset_id: 'ds-esc-2', run_id: 'run-esc-2' },
    );
    const pooled = formationGroups([run1, run2]);
    expect(pooled).toHaveLength(1);
    expect(pooled[0]!.summary.escalations).toEqual({
      escalated_count: 5,
      eligible_count: 20,
      escalation_rate: 0.25,
      escalation_pass_count: 3,
      assistant_only_count: 9,
      direct_primary_count: 6,
      by_reason: {
        system_one_controller: 3,
        governance_rejection: 1,
        assistant_deferred: 1,
      },
    });

    // If any contributing run lacks escalations, pooled escalations fails closed to undefined.
    const missingEsc = withSummary({ escalations: undefined }, { dataset_id: 'ds-esc-3', run_id: 'run-esc-3' });
    const partialPooled = formationGroups([run1, missingEsc]);
    expect(partialPooled).toHaveLength(1);
    expect(partialPooled[0]!.summary.escalations).toBeUndefined();

    // Render FormationTable with both a formation carrying escalations and one without.
    const noEscFormation = withSummary(
      { stack_id: 'no-esc-formation', stack_digest: 'e'.repeat(64), escalations: undefined },
      { dataset_id: 'ds-no-esc', run_id: 'run-no-esc' },
    );
    const rows = formationOverallRows([run1, run2, noEscFormation], noHostedMembers);
    render(<MemoryRouter><FormationTable formations={rows} leaderboard /></MemoryRouter>);
    expect(screen.getByRole('columnheader', { name: /Escalations/ })).toBeInTheDocument();
    const escRow = screen.getByRole('link', { name: 'current-project-formation' }).closest('tr')!;
    expect(escRow).toHaveTextContent('5/20 (25.0%)');
    expect(escRow).toHaveTextContent('45% local · 3/5 rescued');
    const escCell = within(escRow).getByText('5/20 (25.0%)').closest('[title]')!;
    expect(escCell.getAttribute('title')).toContain('system one controller: 3');
    expect(escCell.getAttribute('title')).toContain('governance rejection: 1');
    expect(escCell.getAttribute('title')).toContain('assistant deferred: 1');

    const noEscRow = screen.getByRole('link', { name: 'no-esc-formation' }).closest('tr')!;
    expect(noEscRow).not.toHaveTextContent('% local');
  });
});
