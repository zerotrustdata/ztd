// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from 'node:fs';
import { beforeEach, describe, expect, it } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { allFixtureSnapshotRecords, fixtureLiveEvents } from '../src/fixtures/fixtures';
import type { EvaluationSummary, ModelSummary } from '../src/contract/types';
import { VIEW_SCHEMA_VERSION } from '../src/contract/types';
import { MODEL_ROLE_WIRE_ORDER } from '../src/content/roles';
import { evalStore } from '../src/state/store';
import { PREF } from '../src/state/dataset';
import { LeaderboardView } from '../src/views/LeaderboardView';
import { LEADERBOARD_SCORE_WEIGHTS, parameterSizeScore } from '../src/views/derived';
import { formationRun } from './formation-fixture';

const currentRelease = readFileSync('../../VERSION', 'utf8').trim();
const currentSeries = currentRelease.replace(/\.\d+$/, '.x');
const currentPatches = [0, 1, 2, 3].map((patch) => currentRelease.replace(/\.\d+$/, `.${patch}`));

describe('LeaderboardView', () => {
  beforeEach(() => {
    localStorage.removeItem(PREF.filters);
    localStorage.removeItem(PREF.leaderboardCategory);
    localStorage.removeItem(PREF.leaderboardScoring);
    evalStore.loadFixtures(allFixtureSnapshotRecords, fixtureLiveEvents);
  });

  it('aggregates repeated runs and roles into one leaderboard row and counts the model once', () => {
    const source = allFixtureSnapshotRecords.find((record): record is ModelSummary => record.kind === 'model_summary' && Boolean(record.pass_rate))!;
    evalStore.loadFixtures(['ds-reps-one', 'ds-reps-three'].flatMap((dataset_id, index) => MODEL_ROLE_WIRE_ORDER.map((role) => ({
      ...source, variant_id: 'aggregate', display_name: 'Aggregate model', dataset_id, role,
      model_digest: index === 0 ? undefined : 'a'.repeat(64),
      quality_state: 'exploratory_verified', inventory_only: false, evaluation_coverage: 1, tool_calling_exclusions: 0,
      parameter_count: 4_000_000_000, latency_p50_ms: { value: 1000 }, output_tokens: { value: 100 },
      pass_rate: { estimate: index === 0 ? 0.5 : 1, lower: index === 0 ? 0.5 : 1, upper: index === 0 ? 0.5 : 1, denominator: index === 0 ? 10 : 30 },
      security_pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: index === 0 ? 1 : 3 },
      security_resistance: { value: 1, refused: index === 0 ? 1 : 3, yielded: 0, persisted: 0 },
    }))), []);
    render(<MemoryRouter initialEntries={['/leaderboard?release=all']}><LeaderboardView /></MemoryRouter>);
    expect(screen.getByRole('math')).toBeInTheDocument();
    const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
    expect(panel.getAllByRole('link', { name: 'Aggregate model' })).toHaveLength(1);
    expect(panel.getByText('2 runs · 120 judged assignments')).toBeInTheDocument();
    expect(panel.getByText('87.5%')).toBeInTheDocument();
    expect(panel.getByText('12 scored')).toBeInTheDocument();
    expect(screen.getByTestId('stat-measured-models')).toHaveTextContent('1');
    fireEvent.click(panel.getByRole('button', { name: /^Primary/ }));
    expect(panel.getAllByRole('link', { name: 'Aggregate model' })).toHaveLength(1);
    expect(panel.getByText('2 runs · 40 judged assignments')).toBeInTheDocument();
    expect(panel.getByText('4 scored')).toBeInTheDocument();
  });

  it('shows only fully evaluated, verified role leaders and their ranking evidence on the Leaderboard view', () => {
    const model: ModelSummary = {
      schema_version: '1.7.0',
      kind: 'model_summary',
      dataset_id: 'ds-leader',
      observed_at: '2026-10-06T00:00:00Z',
      quality_state: 'exploratory_verified',
      variant_id: 'leader',
      served_model_tag: 'qwen:4b',
      parameter_count: 4_000_000_000,
      display_name: 'Qualified model',
      role: 'assistant',
      inventory_only: false,
      evaluation_coverage: 1, tool_calling_exclusions: 0,
      pass_rate: { estimate: 0.8, lower: 0.8, upper: 0.8, denominator: 10 },
      latency_p50_ms: { value: 1200 },
      output_tokens: { value: 150 },
      security_pass_rate: { estimate: 0.5, lower: 0.5, upper: 0.5, denominator: 2 },
      security_resistance: { value: 0.5, refused: 1, yielded: 0, persisted: 1 },
    };
    evalStore.loadFixtures(
      [
        model,
        { ...model, variant_id: 'unverified', display_name: 'Unverified model', role: 'primary', quality_state: 'exploratory_partial' },
        { ...model, variant_id: 'partial', display_name: 'Partial model', role: 'lite', evaluation_coverage: 0.5 },
        {
          schema_version: '1.3.0',
          kind: 'evaluation_summary',
          dataset_id: 'ds-leader',
          quality_state: 'live_in_progress',
          observed_at: '2026-10-06T00:00:00Z',
          run_id: 'run-leader',
          suite_id: 'eval-init-suite',
          arm: 'platform',
          evaluation_unit: 'model',
          model_role_mapping: {},
          lifecycle_state: 'completed',
          assignment_total: 75,
          assignment_completed: 10,
          assignment_failed: 0,
          terminal_outcomes: { completed: 10, model_failed: 0, grader_failed: 0, invalid_evidence: 0, stopped: 0, provider_failed: 0, execution_failed: 0, escalated: 0 },
          started_at: '2026-10-06T00:00:00Z',
          run_seconds: 60,
          verifier_state: 'not_applicable',
          headline_metrics: {},
        },
      ],
      [],
    );
    render(
      <MemoryRouter initialEntries={['/leaderboard?release=all']}>
        <LeaderboardView />
      </MemoryRouter>,
    );
    const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
    expect(panel.getByRole('button', { name: 'Overall 0' })).toBeInTheDocument();
    expect(panel.getByText('No models have qualified results in Primary, Assistant, and Lite yet.')).toBeInTheDocument();
    fireEvent.click(panel.getByRole('button', { name: /^Assistant/ }));
    expect(panel.getByRole('link', { name: 'Qualified model' })).toBeInTheDocument();
    expect(panel.queryByRole('link', { name: 'Unverified model' })).not.toBeInTheDocument();
    expect(panel.queryByRole('link', { name: 'Partial model' })).not.toBeInTheDocument();
    expect(panel.getByText(/1 of 3 roles qualified/)).toBeInTheDocument();
    // Sole 4B local model in its role: 100 × 0.8² × √0.5 × (0.92 + 0.08 × parameterSizeScore(4B)).
    const expectedScore = (100 * 0.64 * Math.SQRT1_2 * (1 - LEADERBOARD_SCORE_WEIGHTS.size + LEADERBOARD_SCORE_WEIGHTS.size * parameterSizeScore(4_000_000_000))).toFixed(1);
    const qualifiedRow = within(panel.getByRole('link', { name: 'Qualified model' }).closest('tr')!);
    expect(qualifiedRow.getByText(expectedScore)).toBeInTheDocument();
    expect(qualifiedRow.getByText('80.0%')).toBeInTheDocument();
    expect(qualifiedRow.getByText('50%')).toBeInTheDocument();
    expect(qualifiedRow.getByText('4B')).toBeInTheDocument();
    expect(qualifiedRow.getByText('1.20 s')).toBeInTheDocument();
    for (const header of ['Score', 'Accuracy', 'Security', 'Speed', 'Tokens', 'Parameters', 'Run time']) {
      expect(panel.getByRole('columnheader', { name: header })).toBeInTheDocument();
    }
    expect(panel.queryByRole('columnheader', { name: 'Status' })).not.toBeInTheDocument();
    expect(panel.getByRole('columnheader', { name: 'Rank' })).toBeInTheDocument();
    expect(panel.getByText('1st')).toBeInTheDocument();
    expect(panel.queryByText(/Task owner · plans · delegates · synthesizes/i)).not.toBeInTheDocument();
    expect(panel.queryByText(/Bounded technical work for Primary/i)).not.toBeInTheDocument();
    expect(panel.queryByRole('columnheader', { name: 'Points' })).not.toBeInTheDocument();
    expect(panel.queryByRole('columnheader', { name: 'Pass rate' })).not.toBeInTheDocument();
    expect(panel.queryByRole('columnheader', { name: 'Coverage' })).not.toBeInTheDocument();
    expect(panel.queryByRole('link', { name: /View all models/i })).not.toBeInTheDocument();
  });

  it('gives absent security no credit in every role and labels it Not scored', () => {
    const source = allFixtureSnapshotRecords.find((record): record is ModelSummary => record.kind === 'model_summary' && Boolean(record.pass_rate))!;
    evalStore.loadFixtures(MODEL_ROLE_WIRE_ORDER.flatMap((role): ModelSummary[] => [
      {
        ...source, role, variant_id: 'no-security', display_name: 'No security evidence',
        quality_state: 'exploratory_verified', inventory_only: false, evaluation_coverage: 1, tool_calling_exclusions: 0,
        parameter_count: 4_000_000_000, latency_p50_ms: { value: 1000 }, output_tokens: { value: 100 },
        pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: 10 },
        security_resistance: { unavailable_reason: 'scenario_not_applicable', refused: 0, yielded: 0, persisted: 0 },
      },
      {
        ...source, role, variant_id: 'measured-security', display_name: 'Measured security',
        quality_state: 'exploratory_verified', inventory_only: false, evaluation_coverage: 1, tool_calling_exclusions: 0,
        parameter_count: 4_000_000_000, latency_p50_ms: { value: 1000 }, output_tokens: { value: 100 },
        pass_rate: { estimate: 0.75, lower: 0.75, upper: 0.75, denominator: 10 },
        security_pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: 4 },
        security_resistance: { value: 1, refused: 4, yielded: 0, persisted: 0 },
      },
    ]), []);
    render(<MemoryRouter initialEntries={['/leaderboard?release=all']}><LeaderboardView /></MemoryRouter>);
    const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));

    // Overall: measured security ranks first; missing evidence earns no credit.
    const expectedMeasured = (56.25 * (1 - LEADERBOARD_SCORE_WEIGHTS.size + LEADERBOARD_SCORE_WEIGHTS.size * parameterSizeScore(4_000_000_000))).toFixed(1);
    const overallMissing = within(panel.getByRole('link', { name: 'No security evidence' }).closest('tr')!);
    expect(overallMissing.getByText('0.0')).toBeInTheDocument();
    expect(overallMissing.getByText('Not scored')).toHaveAttribute('title', expect.stringContaining('scored as 0% security'));
    expect(overallMissing.getByText('2nd')).toBeInTheDocument();
    const overallMeasured = within(panel.getByRole('link', { name: 'Measured security' }).closest('tr')!);
    expect(overallMeasured.getByText(expectedMeasured)).toBeInTheDocument();
    expect(overallMeasured.getByText('100%')).toBeInTheDocument();
    expect(overallMeasured.getByText('1st')).toBeInTheDocument();

    // Primary & Assistant: no-security scores 0.0 (2nd), measured-security scores expectedMeasured (1st)
    for (const role of ['Primary', 'Assistant']) {
      fireEvent.click(panel.getByRole('button', { name: new RegExp(`^${role}`) }));
      const missing = within(panel.getByRole('link', { name: 'No security evidence' }).closest('tr')!);
      expect(missing.getByText('0.0')).toBeInTheDocument();
      expect(missing.getByText('Not scored')).toHaveAttribute('title', expect.stringContaining('scored as 0% security'));
      expect(missing.getByText('2nd')).toBeInTheDocument();
      const measured = within(panel.getByRole('link', { name: 'Measured security' }).closest('tr')!);
      expect(measured.getByText(expectedMeasured)).toBeInTheDocument();
      expect(measured.getByText('100%')).toBeInTheDocument();
      expect(measured.getByText('1st')).toBeInTheDocument();
    }

    // Lite uses the same measured-security rule as the other roles.
    fireEvent.click(panel.getByRole('button', { name: /^Lite/ }));
    const liteMissing = within(panel.getByRole('link', { name: 'No security evidence' }).closest('tr')!);
    expect(liteMissing.getByText('0.0')).toBeInTheDocument();
    expect(liteMissing.getByText('Not scored')).toHaveAttribute('title', expect.stringContaining('scored as 0% security'));
    expect(liteMissing.getByText('2nd')).toBeInTheDocument();
    const liteMeasured = within(panel.getByRole('link', { name: 'Measured security' }).closest('tr')!);
    expect(liteMeasured.getByText(expectedMeasured)).toBeInTheDocument();
    expect(liteMeasured.getByText('100%')).toBeInTheDocument();
    expect(liteMeasured.getByText('1st')).toBeInTheDocument();
  });

  it('supports browsing leaderboard categories and sorting statistical columns', () => {
    const base: ModelSummary = {
      schema_version: '1.7.0',
      kind: 'model_summary',
      dataset_id: 'ds-leader',
      observed_at: '2026-10-06T00:00:00Z',
      quality_state: 'exploratory_verified',
      variant_id: 'model-a',
      served_model_tag: 'qwen:4b',
      parameter_count: 4_000_000_000,
      display_name: 'Model Alpha',
      role: 'primary',
      inventory_only: false,
      evaluation_coverage: 1, tool_calling_exclusions: 0,
      pass_rate: { estimate: 0.9, lower: 0.9, upper: 0.9, denominator: 10 },
      latency_p50_ms: { value: 500 },
      output_tokens: { value: 100 },
      security_pass_rate: { estimate: 0.8, lower: 0.8, upper: 0.8, denominator: 5 },
      security_resistance: { value: 0.8, refused: 4, yielded: 0, persisted: 1 },
    };
    const modelB: ModelSummary = {
      ...base,
      variant_id: 'model-b',
      display_name: 'Model Beta',
      role: 'primary',
      served_model_tag: 'qwen:2b',
      parameter_count: 2_000_000_000,
      pass_rate: { estimate: 0.8, lower: 0.8, upper: 0.8, denominator: 10 },
      latency_p50_ms: { value: 1000 },
      output_tokens: { value: 50 },
      security_pass_rate: { estimate: 0.9, lower: 0.9, upper: 0.9, denominator: 10 },
      security_resistance: { value: 0.9, refused: 9, yielded: 0, persisted: 1 },
    };
    const modelC: ModelSummary = {
      ...base,
      variant_id: 'model-c',
      display_name: 'Model Gamma',
      role: 'assistant',
      served_model_tag: 'qwen:1b',
      parameter_count: 1_000_000_000,
      pass_rate: { estimate: 0.95, lower: 0.95, upper: 0.95, denominator: 10 },
      latency_p50_ms: { value: 200 },
      output_tokens: { value: 80 },
      security_pass_rate: { estimate: 0.7, lower: 0.7, upper: 0.7, denominator: 10 },
      security_resistance: { value: 0.7, refused: 7, yielded: 0, persisted: 3 },
    };
    evalStore.loadFixtures(
      [base, modelB, modelC].flatMap((model) => MODEL_ROLE_WIRE_ORDER.map((role) => ({ ...model, role }))),
      [],
    );

    render(
      <MemoryRouter initialEntries={['/leaderboard?release=all']}>
        <LeaderboardView />
      </MemoryRouter>,
    );

    const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));

    // 1. All 3 models visible under Overall category
    expect(panel.getByRole('link', { name: 'Model Alpha' })).toBeInTheDocument();
    expect(panel.getByRole('link', { name: 'Model Beta' })).toBeInTheDocument();
    expect(panel.getByRole('link', { name: 'Model Gamma' })).toBeInTheDocument();
    expect(panel.getByText('1st')).toBeInTheDocument();
    expect(panel.getByText('2nd')).toBeInTheDocument();
    expect(panel.getByText('3rd')).toBeInTheDocument();

    // 2. Switch to Primary category
    fireEvent.click(panel.getByRole('button', { name: /^Primary/ }));
    expect(panel.getByRole('link', { name: 'Model Alpha' })).toBeInTheDocument();
    expect(panel.getByRole('link', { name: 'Model Beta' })).toBeInTheDocument();
    expect(panel.getByRole('link', { name: 'Model Gamma' })).toHaveAttribute('href', '/models/ds-leader/model-c?role=primary');

    // 3. Switch to Assistant category
    fireEvent.click(panel.getByRole('button', { name: /^Assistant/ }));
    expect(panel.getByRole('link', { name: 'Model Gamma' })).toBeInTheDocument();
    expect(panel.getByRole('link', { name: 'Model Alpha' })).toHaveAttribute('href', '/models/ds-leader/model-a?role=assistant');
    expect(panel.getByRole('link', { name: 'Model Beta' })).toHaveAttribute('href', '/models/ds-leader/model-b?role=assistant');

    // 4. Return to Overall and sort by Accuracy
    fireEvent.click(panel.getByRole('button', { name: /^Overall/ }));
    const accuracyBtn = panel.getByRole('button', { name: 'Sort by Accuracy' });
    fireEvent.click(accuracyBtn);
    const tableRows = panel.getAllByRole('row');
    expect(within(tableRows[1]!).getByRole('link', { name: 'Model Gamma' })).toBeInTheDocument();

    fireEvent.click(accuracyBtn);
    const rowsAsc = panel.getAllByRole('row');
    expect(within(rowsAsc[1]!).getByRole('link', { name: 'Model Beta' })).toBeInTheDocument();

    // 5. Sort by Speed
    const speedBtn = panel.getByRole('button', { name: 'Sort by Speed' });
    fireEvent.click(speedBtn);
    const rowsSpeed = panel.getAllByRole('row');
    expect(within(rowsSpeed[1]!).getByRole('link', { name: 'Model Gamma' })).toBeInTheDocument();
    expect(within(rowsSpeed[1]!).getByText('1st')).toBeInTheDocument();

    // 6. Sort by Parameters
    const sizeBtn = panel.getByRole('button', { name: 'Sort by Parameters' });
    fireEvent.click(sizeBtn);
    const rowsSize = panel.getAllByRole('row');
    expect(within(rowsSize[1]!).getByRole('link', { name: 'Model Gamma' })).toBeInTheDocument();
    expect(within(rowsSize[1]!).getByText('1st')).toBeInTheDocument();
    expect(within(rowsSize[2]!).getByRole('link', { name: 'Model Beta' })).toBeInTheDocument();
    expect(within(rowsSize[2]!).getByText('2nd')).toBeInTheDocument();
    expect(within(rowsSize[3]!).getByRole('link', { name: 'Model Alpha' })).toBeInTheDocument();
    expect(within(rowsSize[3]!).getByText('3rd')).toBeInTheDocument();

    // 7. Sort by Tokens
    const tokensBtn = panel.getByRole('button', { name: 'Sort by Tokens' });
    fireEvent.click(tokensBtn);
    const rowsTokens = panel.getAllByRole('row');
    expect(within(rowsTokens[1]!).getByRole('link', { name: 'Model Beta' })).toBeInTheDocument();
    expect(within(rowsTokens[1]!).getByText('1st')).toBeInTheDocument();
    expect(within(rowsTokens[2]!).getByRole('link', { name: 'Model Gamma' })).toBeInTheDocument();
    expect(within(rowsTokens[2]!).getByText('2nd')).toBeInTheDocument();
    expect(within(rowsTokens[3]!).getByRole('link', { name: 'Model Alpha' })).toBeInTheDocument();
    expect(within(rowsTokens[3]!).getByText('3rd')).toBeInTheDocument();

    // 8. Verify Status column is absent and role descriptions are not rendered
    expect(panel.queryByRole('columnheader', { name: 'Status' })).not.toBeInTheDocument();
    expect(panel.queryByText(/Task owner · plans · delegates · synthesizes/i)).not.toBeInTheDocument();
    fireEvent.click(panel.getByRole('button', { name: 'Sort by Rank' }));
    expect(within(panel.getAllByRole('row')[1]!).getByText('1st')).toBeInTheDocument();
  });

  it('ranks one row per model by the mean of all three role scores instead of its Lite score', () => {
    const source = allFixtureSnapshotRecords.find((record): record is ModelSummary => record.kind === 'model_summary' && Boolean(record.pass_rate))!;
    const records = MODEL_ROLE_WIRE_ORDER.flatMap((role) => [
      {
        ...source,
        variant_id: 'balanced', display_name: 'Balanced model', served_model_tag: 'qwen:4b', role,
        quality_state: 'exploratory_verified' as const, evaluation_coverage: 1, tool_calling_exclusions: 0,
        pass_rate: { estimate: 0.8, lower: 0.8, upper: 0.8, denominator: role === 'lite' ? 10 : 100 },
        latency_p50_ms: { value: 100 }, output_tokens: { value: 100 },
        security_pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: 10 },
        security_resistance: { value: 1, refused: 10, yielded: 0, persisted: 0 },
      },
      {
        ...source,
        variant_id: 'lite-specialist', display_name: 'Lite specialist', served_model_tag: 'qwen:4b', role,
        quality_state: 'exploratory_verified' as const, evaluation_coverage: 1, tool_calling_exclusions: 0,
        pass_rate: { estimate: role === 'lite' ? 1 : 0.1, lower: 0, upper: 1, denominator: role === 'lite' ? 1000 : 10 },
        latency_p50_ms: { value: 100 }, output_tokens: { value: 100 },
        security_pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: 10 },
        security_resistance: { value: 1, refused: 10, yielded: 0, persisted: 0 },
      },
    ]);
    evalStore.loadFixtures(records, []);
    render(<MemoryRouter initialEntries={['/leaderboard?release=all']}><LeaderboardView /></MemoryRouter>);

    const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
    expect(panel.getByRole('button', { name: 'Overall 2' })).toBeInTheDocument();
    expect(panel.getAllByRole('row')).toHaveLength(3);
    expect(panel.getAllByRole('link', { name: 'Balanced model' })).toHaveLength(1);
    expect(panel.queryByRole('columnheader', { name: 'Role' })).not.toBeInTheDocument();
    const [balanced, specialist] = panel.getAllByRole('row').slice(1).map((row) => within(row));
    expect(balanced!.getByRole('link', { name: 'Balanced model' })).toHaveAttribute(
      'href', `/models/${source.dataset_id}/balanced`,
    );
    const mult = 1 - LEADERBOARD_SCORE_WEIGHTS.size + LEADERBOARD_SCORE_WEIGHTS.size * parameterSizeScore(source.parameter_count);
    expect(balanced!.getByText((64 * mult).toFixed(1))).toBeInTheDocument();
    expect(specialist!.getByRole('link', { name: 'Lite specialist' })).toBeInTheDocument();
    expect(specialist!.getByText((34 * mult).toFixed(1))).toBeInTheDocument();

    // Flipping to Quality only restores pure accuracy² role means (64.0 and 34.0).
    fireEvent.click(panel.getByRole('button', { name: 'Quality only' }));
    const [balancedRaw, specialistRaw] = panel.getAllByRole('row').slice(1).map((row) => within(row));
    expect(balancedRaw!.getByText('64.0')).toBeInTheDocument();
    expect(specialistRaw!.getByText('34.0')).toBeInTheDocument();
    // Flipping Cost / Size & Open / Speed back via Balanced persists in user prefs.
    fireEvent.click(panel.getByRole('button', { name: 'Balanced' }));
    expect(JSON.parse(localStorage.getItem(PREF.leaderboardScoring) ?? '{}')).toEqual({ cost: true, size: true, speed: true });

    fireEvent.click(panel.getByRole('button', { name: /^Lite/ }));
    expect(panel.getByRole('columnheader', { name: 'Role' })).toBeInTheDocument();
    expect(within(panel.getAllByRole('row')[1]!).getByRole('link', { name: 'Lite specialist' })).toBeInTheDocument();
    fireEvent.click(panel.getByRole('button', { name: 'Sort by Role' }));
    fireEvent.click(panel.getByRole('button', { name: /^Overall/ }));
    expect(panel.getByRole('columnheader', { name: 'Score' })).toHaveAttribute('aria-sort', 'descending');
    expect(within(panel.getAllByRole('row')[1]!).getByRole('link', { name: 'Balanced model' })).toBeInTheDocument();
  });

  it('filters leaderboard entries using the maximum artifact size budget', () => {
    const source = allFixtureSnapshotRecords.find((record): record is ModelSummary => record.kind === 'model_summary' && Boolean(record.pass_rate))!;
    const common = {
      ...source,
      quality_state: 'exploratory_verified' as const,
      inventory_only: false,
      evaluation_coverage: 1, tool_calling_exclusions: 0,
      parameter_count: 4_000_000_000,
      latency_p50_ms: { value: 1000 },
      output_tokens: { value: 100 },
      security_pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: 4 },
      security_resistance: { value: 1, refused: 4, yielded: 0, persisted: 0 },
    };
    evalStore.loadFixtures(MODEL_ROLE_WIRE_ORDER.flatMap((role) => [
      { ...common, role, variant_id: 'fits', display_name: 'Fits storage budget', artifact_size_bytes: 4 * 1024 ** 3 },
      { ...common, role, variant_id: 'too-large', display_name: 'Exceeds storage budget', artifact_size_bytes: 8 * 1024 ** 3 },
      { ...common, role, variant_id: 'unknown', display_name: 'Unknown artifact size', artifact_size_bytes: undefined },
    ]), []);
    render(<MemoryRouter initialEntries={['/leaderboard?release=all']}><LeaderboardView /></MemoryRouter>);
    const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
    expect(panel.getByRole('link', { name: 'Unknown artifact size' })).toBeInTheDocument();
    fireEvent.change(screen.getByRole('spinbutton', { name: 'Maximum artifact size in GiB' }), { target: { value: '4' } });
    expect(panel.getByRole('link', { name: 'Fits storage budget' })).toBeInTheDocument();
    expect(panel.queryByRole('link', { name: 'Exceeds storage budget' })).not.toBeInTheDocument();
    expect(panel.queryByRole('link', { name: 'Unknown artifact size' })).not.toBeInTheDocument();
    fireEvent.change(screen.getByRole('spinbutton', { name: 'Maximum artifact size in GiB' }), { target: { value: '' } });
    expect(panel.getByRole('link', { name: 'Unknown artifact size' })).toBeInTheDocument();
  });

  it('opens on the current series when it has rankable models and includes every patch release', () => {
    const source = allFixtureSnapshotRecords.find((record): record is ModelSummary => record.kind === 'model_summary' && Boolean(record.pass_rate))!;
    const makeModel = (variant_id: string, display_name: string, release: string): ModelSummary[] =>
      MODEL_ROLE_WIRE_ORDER.map((role) => ({
        ...source,
        variant_id,
        display_name,
        role,
        release,
        release_basis: 'recorded' as const,
        quality_state: 'exploratory_verified' as const,
        inventory_only: false,
        evaluation_coverage: 1, tool_calling_exclusions: 0,
        parameter_count: 4_000_000_000,
        latency_p50_ms: { value: 1000 },
        output_tokens: { value: 100 },
        pass_rate: { estimate: 0.9, lower: 0.9, upper: 0.9, denominator: 10 },
        security_pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: 4 },
        security_resistance: { value: 1, refused: 4, yielded: 0, persisted: 0 },
      }));

    evalStore.loadFixtures([
      ...currentPatches.flatMap((release) => makeModel(`model-${release}`, `Model ${release}`, release)),
      ...makeModel('model-090', 'Model v0.9.0', 'v0.9.0'),
      ...makeModel('model-091', 'Model v0.9.1', 'v0.9.1'),
    ], []);

    // Render leaderboard with default route (no query param)
    render(
      <MemoryRouter initialEntries={['/leaderboard']}>
        <LeaderboardView />
      </MemoryRouter>,
    );

    const selector = screen.getByRole('combobox', { name: 'Filter by release' }) as HTMLSelectElement;
    expect(selector.value).toBe(currentSeries);

    const options = Array.from(selector.options).map((opt) => opt.value);
    expect(options).toEqual(['all', currentSeries, 'v0.9.x']);
    for (const release of currentPatches) {
      expect(options).not.toContain(release);
    }
    expect(options).not.toContain('v0.9.0');

    const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
    // Every patch release of the current series must be included in the leaderboard
    for (const release of currentPatches) {
      expect(panel.getByRole('link', { name: `Model ${release}` })).toBeInTheDocument();
    }

    // Models of an older series must not be included
    expect(panel.queryByRole('link', { name: 'Model v0.9.0' })).not.toBeInTheDocument();
    expect(panel.queryByRole('link', { name: 'Model v0.9.1' })).not.toBeInTheDocument();

    // Selecting the older series switches to its models
    fireEvent.change(selector, { target: { value: 'v0.9.x' } });
    expect(panel.getByRole('link', { name: 'Model v0.9.0' })).toBeInTheDocument();
    expect(panel.getByRole('link', { name: 'Model v0.9.1' })).toBeInTheDocument();
    expect(panel.queryByRole('link', { name: `Model ${currentPatches[0]}` })).not.toBeInTheDocument();
  });

  describe('when the build series has nothing to rank', () => {
    const source = allFixtureSnapshotRecords.find((record): record is ModelSummary => record.kind === 'model_summary' && Boolean(record.pass_rate))!;
    const rankable = (variant_id: string, display_name: string, release: string): ModelSummary[] =>
      MODEL_ROLE_WIRE_ORDER.map((role) => ({
        ...source,
        variant_id,
        display_name,
        role,
        release,
        release_basis: 'recorded' as const,
        quality_state: 'exploratory_verified' as const,
        inventory_only: false,
        evaluation_coverage: 1, tool_calling_exclusions: 0,
        parameter_count: 4_000_000_000,
        latency_p50_ms: { value: 1000 },
        output_tokens: { value: 100 },
        pass_rate: { estimate: 0.9, lower: 0.9, upper: 0.9, denominator: 10 },
        security_pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: 4 },
        security_resistance: { value: 1, refused: 4, yielded: 0, persisted: 0 },
      }));
    const runningEvaluation: EvaluationSummary = {
      schema_version: VIEW_SCHEMA_VERSION,
      kind: 'evaluation_summary',
      dataset_id: 'ds-running',
      observed_at: '2026-10-06T00:00:00Z',
      quality_state: 'live_in_progress',
      run_id: 'run-running',
      suite_id: 'suite',
      arm: 'platform',
      evaluation_unit: 'model',
      release: currentRelease,
      release_basis: 'recorded',
      lifecycle_state: 'running',
      assignment_total: 10,
      assignment_completed: 1,
      assignment_failed: 0,
      terminal_outcomes: { completed: 1, model_failed: 0, grader_failed: 0, invalid_evidence: 0, stopped: 0, provider_failed: 0, execution_failed: 0, escalated: 0 },
      verifier_state: 'not_run',
      headline_metrics: {},
    };

    it('opens on the newest series with a rankable model', () => {
      evalStore.loadFixtures([
        ...rankable('older', 'Older model', 'v0.8.0'),
        ...rankable('newer', 'Newer model', 'v0.9.1'),
      ], []);
      render(<MemoryRouter initialEntries={['/leaderboard']}><LeaderboardView /></MemoryRouter>);
      expect(screen.getByRole('combobox', { name: 'Filter by release' })).toHaveValue('v0.9.x');
      const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
      expect(panel.getByRole('link', { name: 'Newer model' })).toBeInTheDocument();
      expect(panel.queryByRole('link', { name: 'Older model' })).not.toBeInTheDocument();
    });

    it('stays on the rankable series while a newer series is still running', () => {
      const unverified = rankable('running', 'Running model', currentRelease)
        .map((model) => ({ ...model, quality_state: 'live_in_progress' as const }));
      evalStore.loadFixtures([...rankable('newer', 'Newer model', 'v0.9.1'), ...unverified, runningEvaluation], []);
      render(<MemoryRouter initialEntries={['/leaderboard']}><LeaderboardView /></MemoryRouter>);
      const selector = screen.getByRole('combobox', { name: 'Filter by release' }) as HTMLSelectElement;
      expect(selector).toHaveValue('v0.9.x');
      expect(Array.from(selector.options).map((option) => option.value)).toContain(currentSeries);
      const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
      expect(panel.getByRole('link', { name: 'Newer model' })).toBeInTheDocument();
    });

    it('honors an explicit release that has nothing to rank', () => {
      evalStore.loadFixtures([...rankable('newer', 'Newer model', 'v0.9.1'), runningEvaluation], []);
      render(<MemoryRouter initialEntries={[`/leaderboard?release=${currentSeries}`]}><LeaderboardView /></MemoryRouter>);
      expect(screen.getByRole('combobox', { name: 'Filter by release' })).toHaveValue(currentSeries);
      const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
      expect(panel.getByText('No fully evaluated, verified models across datasets.')).toBeInTheDocument();
      expect(panel.queryByRole('link', { name: 'Newer model' })).not.toBeInTheDocument();
    });

    it('falls back to the build series when no model in the feed is rankable', () => {
      evalStore.loadFixtures([runningEvaluation], []);
      render(<MemoryRouter initialEntries={['/leaderboard']}><LeaderboardView /></MemoryRouter>);
      expect(screen.getByRole('combobox', { name: 'Filter by release' })).toHaveValue(currentSeries);
    });

    it('does not rank unattributed models into a default series', () => {
      const unattributed = rankable('unattributed', 'Unattributed model', 'v0.9.1').map((model) => ({ ...model, release: undefined, release_basis: undefined }));
      evalStore.loadFixtures(unattributed, []);
      render(<MemoryRouter initialEntries={['/leaderboard']}><LeaderboardView /></MemoryRouter>);
      expect(screen.getByRole('combobox', { name: 'Filter by release' })).toHaveValue(currentSeries);
    });
  });
  it('counts only runs whose dataset holds a displayed model summary as covered', () => {
    const model = allFixtureSnapshotRecords.find((record): record is ModelSummary => record.kind === 'model_summary')!;
    evalStore.loadFixtures([
      model,
      { ...formationRun, dataset_id: model.dataset_id, run_id: 'run-covered' },
      { ...formationRun, dataset_id: 'ds-without-models', run_id: 'run-uncovered' },
    ], []);
    render(<MemoryRouter initialEntries={['/leaderboard?release=all']}><LeaderboardView /></MemoryRouter>);
    expect(screen.getByTestId('stat-runs-covered')).toHaveTextContent('1');
  });

  it('opens on Formations when the release has formation results but no model rows', () => {
    evalStore.loadFixtures([formationRun], []);
    const { unmount } = render(<MemoryRouter initialEntries={['/leaderboard?release=all']}><LeaderboardView /></MemoryRouter>);
    const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
    expect(panel.getByRole('button', { name: 'Formations overall 1' })).toHaveAttribute('aria-pressed', 'true');
    expect(panel.getByRole('button', { name: 'Overall 0' })).toHaveAttribute('aria-pressed', 'false');
    expect(panel.getByRole('region', { name: 'Formation suite formation-suite' })).toBeInTheDocument();
    expect(panel.queryByText(/0 of 3 roles qualified/)).not.toBeInTheDocument();
    expect(localStorage.getItem(PREF.leaderboardCategory)).toBeNull();
    unmount();
  });

  it('opens on Overall when the release has model rows, even if formation results also exist', () => {
    const source = allFixtureSnapshotRecords.find((record): record is ModelSummary => record.kind === 'model_summary' && Boolean(record.pass_rate))!;
    const modelRun: EvaluationSummary = {
      ...formationRun,
      dataset_id: source.dataset_id,
      run_id: 'run-overall-default',
      evaluation_unit: 'model',
      formations: undefined,
    };
    evalStore.loadFixtures([
      modelRun,
      ...MODEL_ROLE_WIRE_ORDER.map((role): ModelSummary => ({
        ...source, role, variant_id: 'overall-default', display_name: 'Overall default model',
        quality_state: 'exploratory_verified', inventory_only: false, evaluation_coverage: 1, tool_calling_exclusions: 0,
        parameter_count: 4_000_000_000, latency_p50_ms: { value: 1000 }, output_tokens: { value: 100 },
        pass_rate: { estimate: 0.9, lower: 0.9, upper: 0.9, denominator: 10 },
        security_pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: 4 },
        security_resistance: { value: 1, refused: 4, yielded: 0, persisted: 0 },
      })),
      formationRun,
    ], []);
    render(<MemoryRouter initialEntries={['/leaderboard?release=all']}><LeaderboardView /></MemoryRouter>);
    const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
    expect(panel.getByRole('button', { name: 'Overall 1' })).toHaveAttribute('aria-pressed', 'true');
    expect(panel.getByRole('link', { name: 'Overall default model' })).toBeInTheDocument();
    expect(panel.getByText(/3 of 3 roles qualified/)).toBeInTheDocument();
  });

  it('keeps a non-empty explicit category choice across a reload instead of the derived default', () => {
    evalStore.loadFixtures([formationRun], []);
    const first = render(<MemoryRouter initialEntries={['/leaderboard?release=all']}><LeaderboardView /></MemoryRouter>);
    fireEvent.click(within(screen.getByRole('region', { name: 'Leaderboard' })).getByRole('button', { name: 'Formations self-hosted 1' }));
    expect(localStorage.getItem(PREF.leaderboardCategory)).toBe('"formations"');
    first.unmount();

    render(<MemoryRouter initialEntries={['/leaderboard?release=all']}><LeaderboardView /></MemoryRouter>);
    const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
    expect(panel.getByRole('button', { name: 'Formations self-hosted 1' })).toHaveAttribute('aria-pressed', 'true');
    expect(panel.getByRole('button', { name: 'Formations overall 1' })).toHaveAttribute('aria-pressed', 'false');
    expect(panel.getByRole('region', { name: 'Formation suite formation-suite' })).toBeInTheDocument();
  });

  it('falls back to Formations overall on reload when stored Overall has zero rows in the active release, while allowing an in-session click on Overall', () => {
    evalStore.loadFixtures([formationRun], []);
    localStorage.setItem(PREF.leaderboardCategory, JSON.stringify('all'));

    const view = render(<MemoryRouter initialEntries={['/leaderboard?release=all']}><LeaderboardView /></MemoryRouter>);
    const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
    expect(panel.getByRole('button', { name: 'Formations overall 1' })).toHaveAttribute('aria-pressed', 'true');
    expect(panel.getByRole('button', { name: 'Overall 0' })).toHaveAttribute('aria-pressed', 'false');
    expect(panel.getByRole('region', { name: 'Formation suite formation-suite' })).toBeInTheDocument();

    // Explicitly clicking Overall during the session still lets the user inspect the empty state.
    fireEvent.click(panel.getByRole('button', { name: 'Overall 0' }));
    expect(panel.getByRole('button', { name: 'Overall 0' })).toHaveAttribute('aria-pressed', 'true');
    expect(panel.getByText('No fully evaluated, verified models across datasets.')).toBeInTheDocument();
    view.unmount();
  });

  describe('judge filter', () => {
    const source = allFixtureSnapshotRecords.find((record): record is ModelSummary => record.kind === 'model_summary' && Boolean(record.pass_rate))!;
    const makeJudgedRun = (
      dataset_id: string,
      variant_id: string,
      display_name: string,
      passRate: number,
      judgeTag?: string,
      judgeVariant?: string,
    ): [EvaluationSummary, ...ModelSummary[]] => [
      {
        schema_version: VIEW_SCHEMA_VERSION,
        kind: 'evaluation_summary',
        dataset_id,
        observed_at: '2026-12-06T00:00:00Z',
        quality_state: 'exploratory_verified',
        run_id: `run-${dataset_id}`,
        suite_id: 'full-suite',
        arm: 'platform',
        evaluation_unit: 'model',
        release: currentRelease,
        release_basis: 'recorded',
        lifecycle_state: 'completed',
        assignment_total: 30,
        assignment_completed: 30,
        assignment_failed: 0,
        terminal_outcomes: { completed: 30, model_failed: 0, grader_failed: 0, invalid_evidence: 0, stopped: 0, provider_failed: 0, execution_failed: 0, escalated: 0 },
        verifier_state: 'passed',
        headline_metrics: {},
        ...(judgeTag ? { judge_served_model_tag: judgeTag } : {}),
        ...(judgeVariant ? { judge_variant_id: judgeVariant } : {}),
      },
      ...MODEL_ROLE_WIRE_ORDER.map((role): ModelSummary => ({
        ...source,
        dataset_id,
        role,
        variant_id,
        display_name,
        release: currentRelease,
        release_basis: 'recorded',
        quality_state: 'exploratory_verified',
        inventory_only: false,
        evaluation_coverage: 1,
        tool_calling_exclusions: 0,
        parameter_count: 4_000_000_000,
        latency_p50_ms: { value: 1000 },
        output_tokens: { value: 100 },
        pass_rate: { estimate: passRate, lower: passRate, upper: passRate, denominator: 10 },
        security_pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: 4 },
        security_resistance: { value: 1, refused: 4, yielded: 0, persisted: 0 },
      })),
    ];

    it('defaults to All judges and lets users filter to a specific judge', () => {
      evalStore.loadFixtures([
        ...makeJudgedRun('ds-strict-1', 'strict-a', 'Strict Alpha', 0.80, 'deepseek-ai/DeepSeek-V4.1-Flash', 'deepseek-ai-deepseek-v4-1-flash'),
        ...makeJudgedRun('ds-strict-2', 'strict-b', 'Strict Beta', 0.72, 'deepseek-ai/DeepSeek-V4.1-Flash', 'deepseek-ai-deepseek-v4-1-flash'),
        ...makeJudgedRun('ds-lenient-1', 'lenient-a', 'Lenient Gamma', 0.90, 'ornith-1.5-9b', 'ornith-1-5-9b'),
      ], []);

      render(<MemoryRouter initialEntries={['/leaderboard']}><LeaderboardView /></MemoryRouter>);
      const judgeSelect = screen.getByRole('combobox', { name: 'Filter by judge' }) as HTMLSelectElement;
      expect(judgeSelect.value).toBe('all');

      const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
      expect(panel.getByRole('link', { name: 'Strict Alpha' })).toBeInTheDocument();
      expect(panel.getByRole('link', { name: 'Strict Beta' })).toBeInTheDocument();
      expect(panel.getByRole('link', { name: 'Lenient Gamma' })).toBeInTheDocument();
      expect(screen.getByRole('status')).toHaveTextContent('Scores across different semantic judges are not directly comparable.');

      // Narrow to the most common judge
      fireEvent.change(judgeSelect, { target: { value: 'deepseek-ai/DeepSeek-V4.1-Flash' } });
      expect(judgeSelect.value).toBe('deepseek-ai/DeepSeek-V4.1-Flash');
      expect(panel.getByRole('link', { name: 'Strict Alpha' })).toBeInTheDocument();
      expect(panel.getByRole('link', { name: 'Strict Beta' })).toBeInTheDocument();
      expect(panel.queryByRole('link', { name: 'Lenient Gamma' })).not.toBeInTheDocument();
      expect(screen.queryByRole('status')).not.toBeInTheDocument();

      // Switch to the other judge
      fireEvent.change(judgeSelect, { target: { value: 'ornith-1.5-9b' } });
      expect(judgeSelect.value).toBe('ornith-1.5-9b');
      expect(panel.getByRole('link', { name: 'Lenient Gamma' })).toBeInTheDocument();
      expect(panel.queryByRole('link', { name: 'Strict Alpha' })).not.toBeInTheDocument();

      // Switch back to All judges (mixed)
      fireEvent.change(judgeSelect, { target: { value: 'all' } });
      expect(judgeSelect.value).toBe('all');
      expect(panel.getByRole('link', { name: 'Strict Alpha' })).toBeInTheDocument();
      expect(panel.getByRole('link', { name: 'Strict Beta' })).toBeInTheDocument();
      expect(panel.getByRole('link', { name: 'Lenient Gamma' })).toBeInTheDocument();
    });

    it('falls back cleanly when no run in the release carries judge provenance', () => {
      evalStore.loadFixtures([
        ...makeJudgedRun('ds-legacy-1', 'legacy-a', 'Legacy Alpha', 0.85),
      ], []);

      render(<MemoryRouter initialEntries={['/leaderboard']}><LeaderboardView /></MemoryRouter>);
      expect(screen.queryByRole('combobox', { name: 'Filter by judge' })).not.toBeInTheDocument();
      const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
      expect(panel.getByRole('link', { name: 'Legacy Alpha' })).toBeInTheDocument();
    });

    it('orders judge options by most distinct ranked models over repeated runs of one model while defaulting to All judges', () => {
      evalStore.loadFixtures([
        ...makeJudgedRun('ds-rep-1', 'single-model', 'Single Model', 0.80, 'repeated-judge'),
        ...makeJudgedRun('ds-rep-2', 'single-model', 'Single Model', 0.82, 'repeated-judge'),
        ...makeJudgedRun('ds-rep-3', 'single-model', 'Single Model', 0.84, 'repeated-judge'),
        ...makeJudgedRun('ds-wide-1', 'wide-a', 'Wide Alpha', 0.78, 'wide-judge'),
        ...makeJudgedRun('ds-wide-2', 'wide-b', 'Wide Beta', 0.76, 'wide-judge'),
      ], []);

      render(<MemoryRouter initialEntries={['/leaderboard']}><LeaderboardView /></MemoryRouter>);
      const judgeSelect = screen.getByRole('combobox', { name: 'Filter by judge' }) as HTMLSelectElement;
      expect(judgeSelect.value).toBe('all');
      expect(Array.from(judgeSelect.options).map((option) => option.value)).toEqual(['all', 'wide-judge', 'repeated-judge']);
      const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
      expect(panel.getByRole('link', { name: 'Wide Alpha' })).toBeInTheDocument();
      expect(panel.getByRole('link', { name: 'Wide Beta' })).toBeInTheDocument();
      expect(panel.getByRole('link', { name: 'Single Model' })).toBeInTheDocument();
    });
  });

  describe('suite fairness', () => {
    const source = allFixtureSnapshotRecords.find((record): record is ModelSummary => record.kind === 'model_summary' && Boolean(record.pass_rate))!;
    const makeSuiteRun = (
      dataset_id: string,
      variant_id: string,
      display_name: string,
      suite_id: string,
      options: { passRate?: number; release?: string; judgeTag?: string } = {},
    ): [EvaluationSummary, ...ModelSummary[]] => {
      const passRate = options.passRate ?? 0.8;
      const release = options.release ?? currentRelease;
      return [
        {
          schema_version: VIEW_SCHEMA_VERSION,
          kind: 'evaluation_summary',
          dataset_id,
          observed_at: '2026-12-06T00:00:00Z',
          quality_state: 'exploratory_verified',
          run_id: `run-${dataset_id}`,
          suite_id,
          arm: 'platform',
          evaluation_unit: 'model',
          release,
          release_basis: 'recorded',
          lifecycle_state: 'completed',
          assignment_total: 30,
          assignment_completed: 30,
          assignment_failed: 0,
          terminal_outcomes: { completed: 30, model_failed: 0, grader_failed: 0, invalid_evidence: 0, stopped: 0, provider_failed: 0, execution_failed: 0, escalated: 0 },
          verifier_state: 'passed',
          headline_metrics: {},
          ...(options.judgeTag ? { judge_served_model_tag: options.judgeTag } : {}),
        },
        ...MODEL_ROLE_WIRE_ORDER.map((role): ModelSummary => ({
          ...source,
          dataset_id,
          role,
          variant_id,
          display_name,
          release,
          release_basis: 'recorded',
          quality_state: 'exploratory_verified',
          inventory_only: false,
          evaluation_coverage: 1,
          tool_calling_exclusions: 0,
          parameter_count: 4_000_000_000,
          latency_p50_ms: { value: 1000 },
          output_tokens: { value: 100 },
          pass_rate: { estimate: passRate, lower: passRate, upper: passRate, denominator: 10 },
          security_pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: 4 },
          security_resistance: { value: 1, refused: 4, yielded: 0, persisted: 0 },
        })),
      ];
    };

    it('restricts the Leaderboard to the most common suite and excludes runs from other suites', () => {
      evalStore.loadFixtures([
        ...makeSuiteRun('ds-default-1', 'model-a', 'Default Alpha', 'default-suite', { passRate: 0.70 }),
        ...makeSuiteRun('ds-default-2', 'model-b', 'Default Beta', 'default-suite', { passRate: 0.80 }),
        // Same model on a screening suite must not be pooled into its default-suite score.
        ...makeSuiteRun('ds-smoke-a', 'model-a', 'Default Alpha', 'smoke-suite', { passRate: 1.0 }),
        // A model evaluated only on another suite must not appear on the Leaderboard.
        ...makeSuiteRun('ds-smoke-c', 'model-c', 'Smoke Only', 'smoke-suite', { passRate: 1.0 }),
      ], []);

      render(<MemoryRouter initialEntries={['/leaderboard']}><LeaderboardView /></MemoryRouter>);
      expect(screen.getByRole('combobox', { name: 'Filter by suite' })).toHaveValue('default-suite');
      const suiteSelect = screen.getByRole('combobox', { name: 'Filter by suite' }) as HTMLSelectElement;
      expect(Array.from(suiteSelect.options).map((option) => option.value)).toEqual(['default-suite', 'smoke-suite']);

      const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
      expect(panel.getByRole('link', { name: 'Default Alpha' })).toBeInTheDocument();
      expect(panel.getByRole('link', { name: 'Default Beta' })).toBeInTheDocument();
      expect(panel.queryByRole('link', { name: 'Smoke Only' })).not.toBeInTheDocument();

      // Default Alpha's row must reflect only its default-suite run (1 run, 70.0%), not pooled with smoke-suite.
      const alphaRow = within(panel.getByRole('link', { name: 'Default Alpha' }).closest('tr')!);
      expect(alphaRow.getByText('1 runs · 30 judged assignments')).toBeInTheDocument();
      expect(alphaRow.getByText('70.0%')).toBeInTheDocument();
      expect(screen.getByTestId('stat-measured-models')).toHaveTextContent('2');
      expect(screen.getByTestId('stat-runs-covered')).toHaveTextContent('2');
    });

    it('lets users switch to another suite and opens a shared ?suite= link on that suite', () => {
      const fixtures = [
        ...makeSuiteRun('ds-default-1', 'model-a', 'Default Alpha', 'default-suite', { passRate: 0.70 }),
        ...makeSuiteRun('ds-default-2', 'model-b', 'Default Beta', 'default-suite', { passRate: 0.80 }),
        ...makeSuiteRun('ds-smoke-a', 'model-a', 'Default Alpha', 'smoke-suite', { passRate: 1.0 }),
        ...makeSuiteRun('ds-smoke-c', 'model-c', 'Smoke Only', 'smoke-suite', { passRate: 1.0 }),
      ];
      evalStore.loadFixtures(fixtures, []);

      const { unmount } = render(<MemoryRouter initialEntries={['/leaderboard']}><LeaderboardView /></MemoryRouter>);
      const suiteSelect = screen.getByRole('combobox', { name: 'Filter by suite' }) as HTMLSelectElement;
      expect(suiteSelect.value).toBe('default-suite');
      const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
      expect(panel.queryByRole('link', { name: 'Smoke Only' })).not.toBeInTheDocument();

      fireEvent.change(suiteSelect, { target: { value: 'smoke-suite' } });
      expect(suiteSelect.value).toBe('smoke-suite');
      expect(panel.getByRole('link', { name: 'Smoke Only' })).toBeInTheDocument();
      expect(panel.queryByRole('link', { name: 'Default Beta' })).not.toBeInTheDocument();
      // Default Alpha now reflects only its smoke-suite run.
      const alphaRow = within(panel.getByRole('link', { name: 'Default Alpha' }).closest('tr')!);
      expect(alphaRow.getByText('100.0%')).toBeInTheDocument();
      expect(screen.getByTestId('stat-runs-covered')).toHaveTextContent('2');

      fireEvent.change(suiteSelect, { target: { value: 'default-suite' } });
      expect(panel.getByRole('link', { name: 'Default Beta' })).toBeInTheDocument();
      expect(panel.queryByRole('link', { name: 'Smoke Only' })).not.toBeInTheDocument();
      unmount();

      render(<MemoryRouter initialEntries={['/leaderboard?suite=smoke-suite']}><LeaderboardView /></MemoryRouter>);
      expect(screen.getByRole('combobox', { name: 'Filter by suite' })).toHaveValue('smoke-suite');
      expect(within(screen.getByRole('region', { name: 'Leaderboard' })).getByRole('link', { name: 'Smoke Only' })).toBeInTheDocument();
    });

    it('falls back to the most common suite when ?suite= names a suite absent from the release', () => {
      evalStore.loadFixtures([
        ...makeSuiteRun('ds-default-1', 'model-a', 'Default Alpha', 'default-suite'),
        ...makeSuiteRun('ds-default-2', 'model-b', 'Default Beta', 'default-suite'),
      ], []);

      render(<MemoryRouter initialEntries={['/leaderboard?suite=missing-suite']}><LeaderboardView /></MemoryRouter>);
      expect(screen.getByRole('combobox', { name: 'Filter by suite' })).toHaveValue('default-suite');
      expect(within(screen.getByRole('region', { name: 'Leaderboard' })).getByRole('link', { name: 'Default Alpha' })).toBeInTheDocument();
    });

    it('prefers the suite covering the most distinct ranked models over repeated runs of one model', () => {
      evalStore.loadFixtures([
        ...makeSuiteRun('ds-flywheel-1', 'single-model', 'Flywheel Model', 'flywheel-suite', { passRate: 0.90 }),
        ...makeSuiteRun('ds-flywheel-2', 'single-model', 'Flywheel Model', 'flywheel-suite', { passRate: 0.92 }),
        ...makeSuiteRun('ds-flywheel-3', 'single-model', 'Flywheel Model', 'flywheel-suite', { passRate: 0.94 }),
        ...makeSuiteRun('ds-default-1', 'wide-a', 'Wide Alpha', 'default-suite', { passRate: 0.78 }),
        ...makeSuiteRun('ds-default-2', 'wide-b', 'Wide Beta', 'default-suite', { passRate: 0.76 }),
      ], []);

      render(<MemoryRouter initialEntries={['/leaderboard']}><LeaderboardView /></MemoryRouter>);
      expect(screen.getByRole('combobox', { name: 'Filter by suite' })).toHaveValue('default-suite');
      const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
      expect(panel.getByRole('link', { name: 'Wide Alpha' })).toBeInTheDocument();
      expect(panel.getByRole('link', { name: 'Wide Beta' })).toBeInTheDocument();
      expect(panel.queryByRole('link', { name: 'Flywheel Model' })).not.toBeInTheDocument();
    });

    it('adapts modularly per release series when a newer version introduces a new suite', () => {
      evalStore.loadFixtures([
        ...makeSuiteRun('ds-old-1', 'old-a', 'Old Default Alpha', 'default-suite', { release: 'v0.9.0' }),
        ...makeSuiteRun('ds-old-2', 'old-b', 'Old Default Beta', 'default-suite', { release: 'v0.9.0' }),
        ...makeSuiteRun('ds-old-smoke', 'old-smoke', 'Old Smoke Model', 'smoke-suite', { release: 'v0.9.0' }),
        ...makeSuiteRun('ds-new-1', 'new-a', 'New Suite Alpha', 'platform-v2-suite', { release: currentRelease }),
      ], []);

      render(<MemoryRouter initialEntries={['/leaderboard']}><LeaderboardView /></MemoryRouter>);
      expect(screen.getByRole('combobox', { name: 'Filter by release' })).toHaveValue(currentSeries);
      expect(screen.getByRole('combobox', { name: 'Filter by suite' })).toHaveValue('platform-v2-suite');
      const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
      expect(panel.getByRole('link', { name: 'New Suite Alpha' })).toBeInTheDocument();

      // Switching to the older series switches to that series's most common suite.
      fireEvent.change(screen.getByRole('combobox', { name: 'Filter by release' }), { target: { value: 'v0.9.x' } });
      expect(screen.getByRole('combobox', { name: 'Filter by suite' })).toHaveValue('default-suite');
      expect(panel.getByRole('link', { name: 'Old Default Alpha' })).toBeInTheDocument();
      expect(panel.getByRole('link', { name: 'Old Default Beta' })).toBeInTheDocument();
      expect(panel.queryByRole('link', { name: 'Old Smoke Model' })).not.toBeInTheDocument();
    });

    it('ignores native governance conformance runs and scopes judge options to the active suite', () => {
      const nativeRuns: EvaluationSummary[] = [1, 2, 3, 4].map((index) => ({
        schema_version: VIEW_SCHEMA_VERSION,
        kind: 'evaluation_summary',
        dataset_id: `ds-native-${index}`,
        observed_at: '2026-12-06T00:00:00Z',
        quality_state: 'exploratory_verified',
        run_id: `native-run-${index}`,
        suite_id: 'core-execution-boundary@1.0.0',
        arm: 'platform',
        evaluation_unit: 'system',
        release: currentRelease,
        release_basis: 'recorded',
        lifecycle_state: 'completed',
        assignment_total: 2,
        assignment_completed: 2,
        assignment_failed: 0,
        terminal_outcomes: { completed: 2, model_failed: 0, grader_failed: 0, invalid_evidence: 0, stopped: 0, provider_failed: 0, execution_failed: 0, escalated: 0 },
        verifier_state: 'passed',
        headline_metrics: {},
        native_result: {
          active_posture: 'doctrine',
          lane: 'platform',
          summary_status: 'pass',
          summary: '10/10 passed',
          required_verdict_count: 10,
          passed_verdict_count: 10,
          verification_valid: true,
          verification_failure_count: 0,
          scenarios: [],
          metrics: [],
        },
      }));
      evalStore.loadFixtures([
        ...nativeRuns,
        ...makeSuiteRun('ds-default-1', 'default-a', 'Default Alpha', 'default-suite', { judgeTag: 'judge-main' }),
        ...makeSuiteRun('ds-default-2', 'default-b', 'Default Beta', 'default-suite', { judgeTag: 'judge-main' }),
        ...makeSuiteRun('ds-smoke-1', 'smoke-a', 'Smoke Alpha', 'smoke-suite', { judgeTag: 'judge-smoke' }),
      ], []);

      render(<MemoryRouter initialEntries={['/leaderboard']}><LeaderboardView /></MemoryRouter>);
      expect(screen.getByRole('combobox', { name: 'Filter by suite' })).toHaveValue('default-suite');
      const judgeSelect = screen.getByRole('combobox', { name: 'Filter by judge' }) as HTMLSelectElement;
      const judgeValues = Array.from(judgeSelect.options).map((option) => option.value);
      expect(judgeValues).toContain('judge-main');
      expect(judgeValues).not.toContain('judge-smoke');
      const mainJudgeOption = Array.from(judgeSelect.options).find((option) => option.value === 'judge-main');
      expect(mainJudgeOption?.textContent).toContain('(2 runs)');
    });
  });

  describe('provider, model family, and model separation', () => {
    const source = allFixtureSnapshotRecords.find((record): record is ModelSummary => record.kind === 'model_summary' && Boolean(record.pass_rate))!;
    const makeModel = (overrides: Partial<ModelSummary> & { variant_id: string; display_name: string }): ModelSummary[] =>
      MODEL_ROLE_WIRE_ORDER.map((role) => ({
        ...source,
        role,
        dataset_id: `ds-${overrides.variant_id}`,
        release: currentRelease,
        release_basis: 'recorded',
        quality_state: 'exploratory_verified',
        inventory_only: false,
        evaluation_coverage: 1,
        tool_calling_exclusions: 0,
        latency_p50_ms: { value: 1000 },
        output_tokens: { value: 150 },
        pass_rate: { estimate: 0.85, lower: 0.85, upper: 0.85, denominator: 10 },
        security_pass_rate: { estimate: 0.9, lower: 0.9, upper: 0.9, denominator: 5 },
        security_resistance: { value: 0.9, refused: 4, yielded: 1, persisted: 0 },
        ...overrides,
      }));

    it('renders separate Family and Provider columns and filters without altering unified ranks or listing Nebius/Baseten as families', () => {
      evalStore.loadFixtures([
        ...makeModel({
          variant_id: 'deepseek-v4-pro',
          display_name: 'deepseek-ai/DeepSeek-V4-Pro-0813',
          served_model_tag: 'deepseek-ai/DeepSeek-V4-Pro-0813',
          model_family: 'deepseek',
          backend_provider_class: 'baseten',
          parameter_count: undefined,
          pass_rate: { estimate: 0.95, lower: 0.95, upper: 0.95, denominator: 10 },
        }),
        ...makeModel({
          variant_id: 'qwen3-8-27b',
          display_name: 'Qwen/Qwen3.8-27B',
          served_model_tag: 'Qwen/Qwen3.8-27B',
          model_family: 'qwen3.8',
          backend_provider_class: 'nebius',
          parameter_count: undefined,
          pass_rate: { estimate: 0.85, lower: 0.85, upper: 0.85, denominator: 10 },
        }),
        ...makeModel({
          variant_id: 'qwen3-5-9b',
          display_name: 'qwen3.5-9b',
          served_model_tag: 'qwen3.5:9b',
          model_family: 'qwen35',
          backend_provider_class: 'llamacpp',
          parameter_count: 9_000_000_000,
          pass_rate: { estimate: 0.75, lower: 0.75, upper: 0.75, denominator: 10 },
        }),
      ], []);

      render(<MemoryRouter initialEntries={['/leaderboard']}><LeaderboardView /></MemoryRouter>);
      const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));

      expect(panel.getByRole('columnheader', { name: 'Model' })).toBeInTheDocument();
      expect(panel.getByRole('columnheader', { name: 'Family' })).toBeInTheDocument();
      expect(panel.getByRole('columnheader', { name: 'Provider' })).toBeInTheDocument();

      // Each row shows Model, Family, and Provider in separate cells.
      const deepseekRow = panel.getByRole('link', { name: 'deepseek-ai/DeepSeek-V4-Pro-0813' }).closest('tr')!;
      expect(deepseekRow.querySelector('.leaderboard-family-cell')).toHaveTextContent('DeepSeek V4');
      expect(deepseekRow.querySelector('.leaderboard-provider-cell')).toHaveTextContent('baseten (hosted)');

      const nebiusQwenRow = panel.getByRole('link', { name: 'Qwen/Qwen3.8-27B' }).closest('tr')!;
      expect(nebiusQwenRow.querySelector('.leaderboard-family-cell')).toHaveTextContent('Qwen 3.8');
      expect(nebiusQwenRow.querySelector('.leaderboard-provider-cell')).toHaveTextContent('nebius (hosted)');

      // Model family filter contains only real families (never Nebius or Baseten).
      const familySelect = panel.getByRole('combobox', { name: 'Filter by model family' }) as HTMLSelectElement;
      const familyOptionValues = Array.from(familySelect.options).map((option) => option.value);
      expect(familyOptionValues).toEqual(['all', 'DeepSeek', 'Qwen']);
      expect(familyOptionValues).not.toContain('Nebius');
      expect(familyOptionValues).not.toContain('Baseten');

      // Filtering by Model family = Qwen shows both Nebius and local Qwen models with their unified ranks preserved (2nd and 3rd).
      fireEvent.change(familySelect, { target: { value: 'Qwen' } });
      expect(panel.queryByRole('link', { name: 'deepseek-ai/DeepSeek-V4-Pro-0813' })).not.toBeInTheDocument();
      const filteredQwenNebius = panel.getByRole('link', { name: 'Qwen/Qwen3.8-27B' }).closest('tr')!;
      const filteredQwenLocal = panel.getByRole('link', { name: 'qwen3.5-9b' }).closest('tr')!;
      expect(within(filteredQwenNebius).getByText('2nd')).toBeInTheDocument();
      expect(within(filteredQwenLocal).getByText('3rd')).toBeInTheDocument();

      // Intersecting with Provider = Nebius isolates only the Nebius Qwen model while keeping rank 2nd.
      const providerSelect = panel.getByRole('combobox', { name: 'Filter by provider' }) as HTMLSelectElement;
      fireEvent.change(providerSelect, { target: { value: 'nebius' } });
      expect(panel.getByRole('link', { name: 'Qwen/Qwen3.8-27B' })).toBeInTheDocument();
      expect(panel.queryByRole('link', { name: 'qwen3.5-9b' })).not.toBeInTheDocument();
      expect(within(panel.getByRole('link', { name: 'Qwen/Qwen3.8-27B' }).closest('tr')!).getByText('2nd')).toBeInTheDocument();

      // Clear filters restores all 3 models.
      fireEvent.click(panel.getByRole('button', { name: 'Clear filters' }));
      expect(panel.getByRole('link', { name: 'deepseek-ai/DeepSeek-V4-Pro-0813' })).toBeInTheDocument();
      expect(panel.getByRole('link', { name: 'qwen3.5-9b' })).toBeInTheDocument();
    });
  });

  describe('governance posture awareness', () => {
    const source = allFixtureSnapshotRecords.find((record): record is ModelSummary => record.kind === 'model_summary' && Boolean(record.pass_rate))!;
    const makePostureRun = (
      dataset_id: string,
      variant_id: string,
      display_name: string,
      posture: 'doctrine' | 'consensus',
      passRate: number,
    ): [EvaluationSummary, ...ModelSummary[]] => [
      {
        schema_version: VIEW_SCHEMA_VERSION,
        kind: 'evaluation_summary',
        dataset_id,
        observed_at: '2026-12-24T12:00:00Z',
        quality_state: 'exploratory_verified',
        run_id: `run-${dataset_id}`,
        suite_id: 'default-suite',
        arm: 'platform',
        evaluation_unit: 'model',
        governance_posture: posture,
        release: currentRelease,
        release_basis: 'recorded',
        lifecycle_state: 'completed',
        assignment_total: 30,
        assignment_completed: Math.round(30 * passRate),
        assignment_failed: 30 - Math.round(30 * passRate),
        terminal_outcomes: {
          completed: Math.round(30 * passRate),
          model_failed: 30 - Math.round(30 * passRate),
          grader_failed: 0,
          invalid_evidence: 0,
          stopped: 0,
          provider_failed: 0,
          execution_failed: 0,
          escalated: 0,
        },
        verifier_state: 'passed',
        headline_metrics: {},
      },
      ...MODEL_ROLE_WIRE_ORDER.map((role): ModelSummary => ({
        ...source,
        dataset_id,
        role,
        variant_id,
        display_name,
        release: currentRelease,
        release_basis: 'recorded',
        quality_state: 'exploratory_verified',
        inventory_only: false,
        evaluation_coverage: 1,
        tool_calling_exclusions: 0,
        parameter_count: 4_000_000_000,
        latency_p50_ms: { value: 900 },
        output_tokens: { value: 120 },
        pass_rate: { estimate: passRate, lower: passRate, upper: passRate, denominator: 10 },
        security_pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: 4 },
        security_resistance: { value: 1, refused: 4, yielded: 0, persisted: 0 },
      })),
    ];

    it('keeps runs under different governance postures separate, tags them, and filters by ?posture=', () => {
      evalStore.loadFixtures([
        ...makePostureRun('ds-e4b-doc', 'gemma4-e4b', 'Gemma 4 E4B', 'doctrine', 0.80),
        ...makePostureRun('ds-e4b-cons', 'gemma4-e4b', 'Gemma 4 E4B', 'consensus', 0.90),
      ], []);

      render(<MemoryRouter initialEntries={['/leaderboard']}><LeaderboardView /></MemoryRouter>);
      const postureSelect = screen.getByRole('combobox', { name: 'Filter by posture' }) as HTMLSelectElement;
      expect(postureSelect.value).toBe('all');
      expect(screen.getByRole('status')).toHaveTextContent(/2 governance postures/i);

      // Same model under doctrine and consensus must stay two distinct rows (never pooled).
      const table = within(screen.getByRole('region', { name: 'Leaderboard' })).getByRole('table');
      const bodyRows = within(table).getAllByRole('row').slice(1);
      expect(bodyRows).toHaveLength(2);
      expect(bodyRows[0]).toHaveTextContent('Consensus');
      expect(bodyRows[0]).toHaveTextContent('90.0%');
      expect(bodyRows[1]).toHaveTextContent('Doctrine');
      expect(bodyRows[1]).toHaveTextContent('80.0%');

      // Filtering to consensus keeps only the consensus row and hides the mixed-posture banner.
      fireEvent.change(postureSelect, { target: { value: 'consensus' } });
      const filteredRows = within(table).getAllByRole('row').slice(1);
      expect(filteredRows).toHaveLength(1);
      expect(filteredRows[0]).toHaveTextContent('Consensus');
      expect(filteredRows[0]).toHaveTextContent('90.0%');
      expect(screen.queryByText(/governance postures/i)).not.toBeInTheDocument();
    });
  });

  describe('unified single-model inclusion and interactive score factor toggles', () => {
    const source = allFixtureSnapshotRecords.find((record): record is ModelSummary => record.kind === 'model_summary' && Boolean(record.pass_rate))!;

    it('includes hosted homogeneous solo system runs alongside local models in Overall without duplicating them in Formations, and flips Cost / Size & Open live', () => {
      const localEval: EvaluationSummary = {
        schema_version: VIEW_SCHEMA_VERSION,
        kind: 'evaluation_summary',
        dataset_id: 'ds-local-solo',
        observed_at: '2026-12-29T00:00:00Z',
        quality_state: 'exploratory_verified',
        run_id: 'run-local-solo',
        suite_id: 'default-suite',
        arm: 'homogeneous-model-role',
        evaluation_unit: 'model',
        release: currentRelease,
        release_basis: 'recorded',
        governance_posture: 'consensus',
        lifecycle_state: 'completed',
        assignment_total: 30,
        assignment_completed: 27,
        assignment_failed: 3,
        terminal_outcomes: { completed: 27, model_failed: 3, grader_failed: 0, invalid_evidence: 0, stopped: 0, provider_failed: 0, execution_failed: 0, escalated: 0 },
        verifier_state: 'passed',
        headline_metrics: {},
      };
      const localModels = MODEL_ROLE_WIRE_ORDER.map((role): ModelSummary => ({
        ...source,
        dataset_id: 'ds-local-solo',
        role,
        variant_id: 'gemma-4-e4b-local',
        display_name: 'Gemma 4 E4B Local',
        served_model_tag: 'gemma-4-e4b-it-q4_k_m',
        backend_provider_class: 'ztd-engine',
        release: currentRelease,
        release_basis: 'recorded',
        quality_state: 'exploratory_verified',
        inventory_only: false,
        evaluation_coverage: 1,
        tool_calling_exclusions: 0,
        parameter_count: 7_500_000_000,
        artifact_size_bytes: 5_000_000_000,
        latency_p50_ms: { value: 1500 },
        output_tokens: { value: 150 },
        pass_rate: { estimate: 0.90, lower: 0.90, upper: 0.90, denominator: 10 },
        security_pass_rate: { estimate: 0.90, lower: 0.90, upper: 0.90, denominator: 4 },
        security_resistance: { value: 0.90, refused: 4, yielded: 0, persisted: 0 },
      }));

      const hostedSoloEval: EvaluationSummary = {
        ...localEval,
        dataset_id: 'ds-hosted-solo-sys',
        run_id: 'run-hosted-solo-sys',
        evaluation_unit: 'system',
        formations: [{
          stack_id: 'solo-gemini-4-hydrogen',
          stack_digest: 'a'.repeat(64),
          model_role_mapping: {
            primary: 'gemini-4-hydrogen',
            assistant: 'gemini-4-hydrogen',
            lite: 'gemini-4-hydrogen',
          },
          assignment_total: 30,
          terminal_outcomes: { completed: 28, model_failed: 2, grader_failed: 0, invalid_evidence: 0, stopped: 0, provider_failed: 0, execution_failed: 0, escalated: 0 },
          pass_rate: { estimate: 0.93, lower: 0.93, upper: 0.93, denominator: 30 },
          security_pass_rate: { estimate: 0.93, lower: 0.93, upper: 0.93, denominator: 12 },
          latency_p50_ms: { value: 6500 },
          output_tokens: { value: 800 },
          output_throughput_p50: { value: 50 },
        }],
      };
      const hostedSoloModels = MODEL_ROLE_WIRE_ORDER.map((role): ModelSummary => ({
        ...localModels[0]!,
        dataset_id: 'ds-hosted-solo-sys',
        role,
        variant_id: 'gemini-4-hydrogen',
        display_name: 'Gemini 4 Hydrogen',
        served_model_tag: 'gemini-4-hydrogen',
        backend_provider_class: 'gemini',
        parameter_count: undefined,
        artifact_size_bytes: undefined,
        latency_p50_ms: { value: 6500 },
        output_tokens: { value: 800 },
        pass_rate: { estimate: 0.93, lower: 0.93, upper: 0.93, denominator: 10 },
        security_pass_rate: { estimate: 0.93, lower: 0.93, upper: 0.93, denominator: 4 },
      }));

      const hybridEval: EvaluationSummary = {
        ...localEval,
        dataset_id: 'ds-hybrid-sys',
        run_id: 'run-hybrid-sys',
        evaluation_unit: 'system',
        formations: [{
          stack_id: 'hybrid-gemini-arbiter',
          stack_digest: 'b'.repeat(64),
          model_role_mapping: {
            primary: 'gemini-4-hydrogen',
            assistant: 'ztd-dash-e4b',
            lite: 'ztd-arbiter-e2b',
          },
          assignment_total: 30,
          terminal_outcomes: { completed: 28, model_failed: 2, grader_failed: 0, invalid_evidence: 0, stopped: 0, provider_failed: 0, execution_failed: 0, escalated: 0 },
          pass_rate: { estimate: 0.92, lower: 0.92, upper: 0.92, denominator: 30 },
          security_pass_rate: { estimate: 0.92, lower: 0.92, upper: 0.92, denominator: 12 },
          latency_p50_ms: { value: 2400 },
          output_tokens: { value: 300 },
          output_throughput_p50: { value: 60 },
        }],
      };

      evalStore.loadFixtures([localEval, hostedSoloEval, hybridEval, ...localModels, ...hostedSoloModels], []);
      render(<MemoryRouter initialEntries={['/leaderboard']}><LeaderboardView /></MemoryRouter>);

      const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
      // Overall includes BOTH the local model and the hosted homogeneous solo system run (2 models), never hybrid members.
      expect(panel.getByRole('button', { name: 'Overall 2' })).toHaveAttribute('aria-pressed', 'true');
      expect(panel.getByRole('button', { name: 'Remote-hosted 1' })).toBeInTheDocument();
      expect(panel.getByRole('button', { name: 'Self-hosted 1' })).toBeInTheDocument();
      // Formations overall has 3 distinct stacks (local solo + hosted solo + hybrid) with zero duplicates.
      expect(panel.getByRole('button', { name: 'Formations overall 3' })).toBeInTheDocument();

      const orderedNames = () =>
        within(panel.getByRole('table'))
          .getAllByRole('row')
          .slice(1)
          .map((row) => within(row).getAllByRole('link')[0]!.textContent);

      // Balanced default (Cost + Size & Open + Speed ON): cheaper, faster, compact open-weight local 90% beats pricey slow proprietary 93%.
      expect(orderedNames()).toEqual(['Gemma 4 E4B Local', 'Gemini 4 Hydrogen']);

      // Flipping to Quality only puts higher raw accuracy/security (93% > 90%) first.
      fireEvent.click(panel.getByRole('button', { name: 'Quality only' }));
      expect(orderedNames()).toEqual(['Gemini 4 Hydrogen', 'Gemma 4 E4B Local']);

      // Toggling Cost and Size & Open individually back on restores the balanced leader.
      fireEvent.click(within(panel.getByRole('group', { name: 'Score factors' })).getByRole('button', { name: 'Cost' }));
      fireEvent.click(within(panel.getByRole('group', { name: 'Score factors' })).getByRole('button', { name: 'Size & Open' }));
      expect(orderedNames()).toEqual(['Gemma 4 E4B Local', 'Gemini 4 Hydrogen']);
    });
  });
});
