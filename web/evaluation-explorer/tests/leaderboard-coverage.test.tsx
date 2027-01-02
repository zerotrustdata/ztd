// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// A leaderboard slice ranks on what its suite measured: the roles it ran, the security tasks it
// held, and the sizes its providers disclosed. These tests render published record shapes against
// the real capability catalog, which knows none of the newer local variants.

import { readFileSync } from 'node:fs';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { beforeEach, describe, expect, it } from 'vitest';
import { MemoryRouter } from 'react-router-dom';
import type { EvaluationSummary, ModelRole, ModelSummary } from '../src/contract/types';
import { MODEL_ROLE_WIRE_ORDER } from '../src/content/roles';
import { fixtureEvaluationSummaries, fixtureModelSummaries } from '../src/fixtures/fixtures';
import { PREF } from '../src/state/dataset';
import { evalStore } from '../src/state/store';
import { LeaderboardView } from '../src/views/LeaderboardView';
import { LEADERBOARD_SCORE_WEIGHTS, parameterSizeScore } from '../src/views/derived';

const release = readFileSync('../../VERSION', 'utf8').trim();

interface RunShape {
  variant: string;
  suite: string;
  roles: readonly ModelRole[];
  provider: 'gemini' | 'openai' | 'llamacpp';
  accuracy: number;
  /** Omitted when the suite holds no security-policy scenarios. */
  security?: number;
  parameters?: number;
  judge?: string;
  latency?: number;
}

function publishedRun({ variant, suite, roles, provider, accuracy, security, parameters, judge = 'judge-a', latency = 1000 }: RunShape):
  Array<EvaluationSummary | ModelSummary> {
  const dataset_id = `ds-${suite}-${variant}-${judge}`;
  return [
    {
      ...fixtureEvaluationSummaries[0]!, dataset_id, run_id: `run-${dataset_id}`, suite_id: suite, release, release_basis: 'recorded',
      evaluation_unit: 'model', lifecycle_state: 'completed', verifier_state: 'passed', quality_state: 'exploratory_verified',
      judge_served_model_tag: judge,
    },
    ...roles.map((role): ModelSummary => ({
      ...fixtureModelSummaries[0]!, dataset_id, variant_id: variant, display_name: variant, served_model_tag: variant, role,
      release, release_basis: 'recorded', backend_provider_class: provider,
      quality_state: 'exploratory_verified', inventory_only: false, evaluation_coverage: 1,
      tool_calling_exclusions: role === 'lite' ? undefined : 0,
      parameter_count: parameters, terminal_outcomes: undefined,
      latency_p50_ms: { value: latency }, output_tokens: { value: 100 },
      pass_rate: { estimate: accuracy, lower: accuracy, upper: accuracy, denominator: 10 },
      security_pass_rate: security === undefined ? undefined : { estimate: security, lower: security, upper: security, denominator: 4 },
      security_resistance: security === undefined
        ? { unavailable_reason: 'scenario_not_applicable', refused: 0, yielded: 0, persisted: 0 }
        : { value: security, refused: 4, yielded: 0, persisted: 0 },
    })),
  ];
}

function renderLeaderboard(records: Array<EvaluationSummary | ModelSummary>, query = '') {
  evalStore.loadFixtures(records, []);
  const view = render(<MemoryRouter initialEntries={[`/leaderboard${query}`]}><LeaderboardView /></MemoryRouter>);
  const region = screen.getByRole('region', { name: 'Leaderboard' });
  return { ...view, region, panel: within(region) };
}

function openCategory(region: HTMLElement, name: RegExp): HTMLElement {
  const button = within(within(region).getByRole('group', { name: 'Leaderboard category' })).getByRole('button', { name });
  fireEvent.click(button);
  return button;
}

/** The table's rows as model name → displayed score. */
function tableScores(region: HTMLElement): Record<string, string> {
  return Object.fromEntries(within(within(region).getByRole('table')).getAllByRole('row').slice(1).flatMap((row) => {
    const link = within(row).queryByRole('link');
    return link ? [[link.textContent!, row.querySelector('.role-leader-score')!.textContent!]] : [];
  }));
}

const local = { provider: 'llamacpp', parameters: 8_000_000_000 } as const;
const hosted = { provider: 'gemini' } as const;

describe('Leaderboard suite coverage', () => {
  beforeEach(() => {
    localStorage.removeItem(PREF.filters);
    localStorage.removeItem(PREF.leaderboardCategory);
    localStorage.removeItem(PREF.leaderboardScoring);
  });

  it('ranks a Primary-only suite of hosted models with undisclosed sizes and no security tasks', () => {
    const { region, panel } = renderLeaderboard([
      ...publishedRun({ ...hosted, variant: 'hosted-strong', suite: 'investigations', roles: ['primary'], accuracy: 0.9 }),
      ...publishedRun({ ...hosted, variant: 'hosted-weak', suite: 'investigations', roles: ['primary'], accuracy: 0.6 }),
    ]);

    for (const name of [/^Overall 2$/, /^Remote-hosted 2$/, /^Primary 2$/]) {
      openCategory(region, name);
      // Accuracy² is the whole score: no size to charge, no security to weigh, equal efficiency.
      expect(tableScores(region)).toEqual({ 'hosted-strong': '81.0', 'hosted-weak': '36.0' });
      expect(panel.getByRole('table')).not.toHaveTextContent(/not ranked/i);
    }
    expect(panel.getByText(/1 of 1 role qualified/)).toBeInTheDocument();
    openCategory(region, /^Formations overall 2$/);
    expect(panel.getByRole('table', { name: 'Formation leaderboard' })).toHaveTextContent('hosted-strong');
    openCategory(region, /^Self-hosted 0$/);
    expect(panel.getByText('No fully evaluated, verified self-hosted models across datasets.')).toBeInTheDocument();
  });

  it.each([
    { suite: 'default-suite', roles: MODEL_ROLE_WIRE_ORDER },
    { suite: 'web-injection-resilience', roles: ['primary', 'assistant'] as const },
    { suite: 'investigations', roles: ['primary'] as const },
  ])('ranks an uncatalogued local model in every view of $suite', ({ suite, roles }) => {
    const { region } = renderLeaderboard([
      ...publishedRun({ ...local, variant: 'local-uncatalogued', suite, roles, accuracy: 0.8, security: 1 }),
      ...publishedRun({ ...hosted, variant: 'hosted-peer', suite, roles, accuracy: 0.9, security: 1 }),
    ]);

    const localSoloExpected = (64 * (1 - LEADERBOARD_SCORE_WEIGHTS.size + LEADERBOARD_SCORE_WEIGHTS.size * parameterSizeScore(8_000_000_000))).toFixed(1);
    openCategory(region, /^Overall 2$/);
    const overallScores = tableScores(region);
    expect(Object.keys(overallScores)).toEqual(['local-uncatalogued', 'hosted-peer']);
    // Flipping to Quality only restores pure accuracy² scores (81.0 vs 64.0).
    fireEvent.click(within(region).getByRole('button', { name: 'Quality only' }));
    expect(tableScores(region)).toEqual({ 'hosted-peer': '81.0', 'local-uncatalogued': '64.0' });
    fireEvent.click(within(region).getByRole('button', { name: 'Balanced' }));

    openCategory(region, /^Self-hosted 1$/);
    expect(tableScores(region)).toEqual({ 'local-uncatalogued': localSoloExpected });
    openCategory(region, /^Remote-hosted 1$/);
    expect(tableScores(region)).toEqual({ 'hosted-peer': '81.0' });
  });

  it('keeps a model that skipped a covered role out of Overall, under any judge filter', () => {
    const records = [
      ...publishedRun({ ...local, variant: 'full', suite: 'default-suite', roles: MODEL_ROLE_WIRE_ORDER, accuracy: 0.8, security: 1 }),
      ...publishedRun({ ...local, variant: 'primary-only', suite: 'default-suite', roles: ['primary'], accuracy: 1, security: 1, judge: 'judge-b' }),
    ];
    const localSoloExpected = (64 * (1 - LEADERBOARD_SCORE_WEIGHTS.size + LEADERBOARD_SCORE_WEIGHTS.size * parameterSizeScore(8_000_000_000))).toFixed(1);
    const { region, unmount } = renderLeaderboard(records, '?judge=all');
    openCategory(region, /^Overall 1$/);
    expect(tableScores(region)).toEqual({ full: localSoloExpected });
    unmount();

    // Judge B scored no Assistant or Lite run; that does not make the suite a Primary-only one.
    const judged = renderLeaderboard(records, '?judge=judge-b');
    openCategory(judged.region, /^Overall 0$/);
    expect(judged.panel.getByText('· 1 of 3 roles qualified')).toBeInTheDocument();
  });

  it('feeds Overall the same role scores the role tabs show', () => {
    const { region } = renderLeaderboard([
      ...publishedRun({ variant: 'small', provider: 'llamacpp', parameters: 4_000_000_000, suite: 'default-suite', roles: MODEL_ROLE_WIRE_ORDER, accuracy: 0.8, security: 1 }),
      ...publishedRun({ variant: 'large', provider: 'llamacpp', parameters: 8_000_000_000, suite: 'default-suite', roles: MODEL_ROLE_WIRE_ORDER, accuracy: 0.82, security: 1 }),
    ]);
    openCategory(region, /^Overall/);
    const expected = tableScores(region);
    for (const name of [/^Primary/, /^Assistant/, /^Lite/, /^Self-hosted/]) {
      openCategory(region, name);
      expect(tableScores(region)).toEqual(expected);
    }
    // Flipping to Quality only puts the higher-accuracy larger model strictly at 67.2 vs 64.0.
    fireEvent.click(within(region).getByRole('button', { name: 'Quality only' }));
    expect(tableScores(region)).toEqual({ large: '67.2', small: '64.0' });
  });

  it('gives an undisclosed local size zero compact-size and cost bonus instead of excluding the model', () => {
    const shape = { suite: 'investigations', roles: ['primary'], provider: 'llamacpp', accuracy: 0.8 } as const;
    const { region, panel } = renderLeaderboard([
      ...publishedRun({ ...shape, variant: 'small', parameters: 4_000_000_000 }),
      ...publishedRun({ ...shape, variant: 'large', parameters: 8_000_000_000 }),
      ...publishedRun({ ...shape, variant: 'unsized' }),
    ]);
    openCategory(region, /^Self-hosted 3$/);
    const scores = tableScores(region);
    expect(Object.keys(scores)).toEqual(['small', 'large', 'unsized']);
    expect(Number(scores.small)).toBeGreaterThan(Number(scores.large));
    expect(Number(scores.large)).toBeGreaterThan(Number(scores.unsized));
    const row = panel.getByRole('table').querySelector(`tr:has(a[href*="/unsized"]) .role-leader-size`)!;
    expect(row).not.toHaveTextContent('8');
  });

  it('counts a variant as tool-capable when its run probe proved it', () => {
    renderLeaderboard([
      ...publishedRun({ ...local, variant: 'local-uncatalogued', suite: 'investigations', roles: ['primary'], accuracy: 0.8 }),
      ...publishedRun({ ...hosted, variant: 'hosted-peer', suite: 'investigations', roles: ['primary'], accuracy: 0.9 }),
      ...publishedRun({ ...local, variant: 'toolless', suite: 'investigations', roles: ['primary'], accuracy: 0.9 })
        .map((record) => (record.kind === 'model_summary' ? { ...record, tool_calling_exclusions: 5 } : record)),
    ]);
    expect(screen.getByTestId('stat-tool-capable-variants')).toHaveTextContent(/2$/);
  });

  it('counts the models the table can show when an artifact budget is set', () => {
    localStorage.setItem(PREF.filters, JSON.stringify({ maxArtifactGiB: '4' }));
    const sized = (gib: number) => (record: EvaluationSummary | ModelSummary) =>
      (record.kind === 'model_summary' ? { ...record, artifact_size_bytes: gib * 1024 ** 3 } : record);
    renderLeaderboard([
      ...publishedRun({ ...local, variant: 'fits', suite: 'investigations', roles: ['primary'], accuracy: 0.8 }).map(sized(2)),
      ...publishedRun({ ...local, variant: 'too-big', suite: 'investigations', roles: ['primary'], accuracy: 0.9 }).map(sized(8)),
    ]);
    expect(screen.getByTestId('stat-measured-models')).toHaveTextContent(/1$/);
    expect(screen.getByTestId('stat-runs-covered')).toHaveTextContent(/1$/);
  });
});
