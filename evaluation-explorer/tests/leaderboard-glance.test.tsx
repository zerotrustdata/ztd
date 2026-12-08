// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('../src/content/framework-catalog', async (importOriginal) =>
  (await import('./uncatalogued-probes')).withPassingProbesForUncatalogued(await importOriginal()));
import { fireEvent, render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import type { ModelSummary } from '../src/contract/types';
import { MODEL_ROLE_WIRE_ORDER } from '../src/content/roles';
import { evalStore } from '../src/state/store';
import { PREF } from '../src/state/dataset';
import { LeaderboardGlance, sizeFrontierKeys, type GlanceRow } from '../src/components/LeaderboardGlance';
import { LeaderboardView } from '../src/views/LeaderboardView';

const model = (display_name: string): ModelSummary => ({
  schema_version: '1.7.0',
  kind: 'model_summary',
  dataset_id: 'ds-glance',
  observed_at: '2026-10-06T00:00:00Z',
  quality_state: 'exploratory_verified',
  variant_id: display_name,
  display_name,
  role: 'primary',
  inventory_only: false,
  evaluation_coverage: 1,
});

function row(rank: number, score: number, overrides: Partial<GlanceRow> = {}): GlanceRow {
  const name = `Model ${rank}`;
  return {
    key: name,
    href: `/models/ds-glance/${rank}`,
    rank,
    model: model(name),
    score,
    accuracy: 0.8,
    security: 0.7,
    latencyMs: 1200,
    parameterCount: 2 ** rank * 1e8,
    runs: 2,
    judged: 120,
    ...overrides,
  };
}

const renderGlance = (rows: GlanceRow[]) =>
  render(<MemoryRouter><LeaderboardGlance rows={rows} subject="models overall" /></MemoryRouter>);

describe('sizeFrontierKeys', () => {
  it('keeps each model that outscores every smaller one and skips models of undisclosed size', () => {
    const rows = [
      row(1, 10, { key: 'small', parameterCount: 1e9 }),
      row(2, 8, { key: 'small-worse', parameterCount: 2e9 }),
      row(3, 30, { key: 'mid', parameterCount: 4e9 }),
      row(4, 30, { key: 'mid-tie', parameterCount: 8e9 }),
      row(5, 50, { key: 'large', parameterCount: 16e9 }),
      row(6, 90, { key: 'hosted', parameterCount: undefined }),
      row(7, 9, { key: 'same-size-worse', parameterCount: 1e9 }),
    ];
    expect([...sizeFrontierKeys(rows)].sort()).toEqual(['large', 'mid', 'small']);
  });
});

describe('LeaderboardGlance', () => {
  it('renders nothing without ranked rows', () => {
    const { container } = renderGlance([]);
    expect(container).toBeEmptyDOMElement();
  });

  it('spotlights the leader with its margin over the runner-up and its evidence', () => {
    renderGlance([row(1, 58.6), row(2, 52.1), row(3, 40)]);
    const spotlight = within(screen.getByRole('article', { name: 'Top ranked' }));
    expect(spotlight.getByText('of 3 models overall', { exact: false })).toBeInTheDocument();
    expect(spotlight.getByRole('link', { name: 'Model 1, rank 1, score 58.6' })).toHaveAttribute('href', '/models/ds-glance/1');
    expect(spotlight.getByText('58.6')).toBeInTheDocument();
    expect(spotlight.getByText('6.5 points')).toBeInTheDocument();
    expect(spotlight.getByText('Model 2')).toBeInTheDocument();
    expect(spotlight.getByText(/Verified evidence: 2 runs, 120 judged assignments/)).toBeInTheDocument();
  });

  it('calls a tie for first a tie rather than a lead', () => {
    renderGlance([row(1, 40.6), row(1, 40.6, { key: 'twin', model: model('Twin') })]);
    expect(within(screen.getByRole('article', { name: 'Top ranked' })).getByText(/Level with #1/)).toBeInTheDocument();
  });

  it('ladders the top ten, summarizes the rest of the field, and expands to every row', () => {
    const rows = Array.from({ length: 13 }, (_, index) => row(index + 1, 60 - index * 4));
    renderGlance(rows);
    const ladder = within(screen.getByRole('article', { name: 'Score ladder' }));
    expect(ladder.getAllByRole('link')).toHaveLength(10);
    expect(ladder.getAllByRole('link').map((link) => link.getAttribute('aria-label'))[9]).toBe('Model 10, rank 10, score 24.0');
    expect(ladder.getByText('3 more models')).toBeInTheDocument();
    expect(ladder.getByText('12.0–20.0')).toBeInTheDocument();
    fireEvent.click(ladder.getByRole('button', { name: 'Show all 13' }));
    expect(ladder.getAllByRole('link')).toHaveLength(13);
    expect(ladder.queryByText('3 more models')).not.toBeInTheDocument();
    expect(ladder.getByRole('button', { name: 'Show top 10' })).toHaveAttribute('aria-expanded', 'true');
  });

  it('marks each role score on overall rows and names them for screen readers', () => {
    renderGlance([row(1, 58.6, { roleScores: { primary: 37.8, assistant: 52.8, lite: 85.3 } }), row(2, 50), row(3, 40)]);
    const ladder = within(screen.getByRole('article', { name: 'Score ladder' }));
    expect(ladder.getByText('Primary 37.8, Assistant 52.8, Lite 85.3')).toBeInTheDocument();
    expect(ladder.getByText(/the average of its role scores/)).toBeInTheDocument();
  });

  it('plots score against size only when at least three models disclose their size', () => {
    renderGlance([row(1, 50), row(2, 40, { parameterCount: undefined }), row(3, 30, { parameterCount: undefined })]);
    expect(screen.queryByRole('article', { name: 'Score by model size' })).not.toBeInTheDocument();
  });

  it('names the size frontier, smallest first, and counts hosted models it cannot place', () => {
    renderGlance([
      row(1, 50, { parameterCount: 8e9 }),
      row(2, 40, { parameterCount: 2e9 }),
      row(3, 30, { parameterCount: 4e9 }),
      row(4, 20, { parameterCount: undefined }),
    ]);
    const frontier = within(screen.getByRole('article', { name: 'Score by model size' }));
    expect(frontier.getByRole('img').getAttribute('aria-label')).toBe(
      'Score against total parameters for 3 models. Size frontier, smallest first: Model 2 (2B, 40.0); Model 1 (8B, 50.0).',
    );
    expect(frontier.getByText('1 hosted model with undisclosed size not plotted.')).toBeInTheDocument();
  });
});

describe('LeaderboardView glance', () => {
  beforeEach(() => {
    localStorage.removeItem(PREF.filters);
    localStorage.removeItem(PREF.leaderboardCategory);
    const base: ModelSummary = {
      ...model('Model Alpha'),
      dataset_id: 'ds-leader',
      variant_id: 'model-a',
      served_model_tag: 'qwen:4b',
      parameter_count: 4_000_000_000,
      evaluation_coverage: 1,
      tool_calling_exclusions: 0,
      pass_rate: { estimate: 0.9, lower: 0.9, upper: 0.9, denominator: 10 },
      latency_p50_ms: { value: 500 },
      output_tokens: { value: 100 },
      security_pass_rate: { estimate: 0.8, lower: 0.8, upper: 0.8, denominator: 5 },
      security_resistance: { value: 0.8, refused: 4, yielded: 0, persisted: 1 },
    };
    const beta: ModelSummary = {
      ...base, variant_id: 'model-b', display_name: 'Model Beta', served_model_tag: 'qwen:2b', parameter_count: 2_000_000_000,
      pass_rate: { estimate: 0.8, lower: 0.8, upper: 0.8, denominator: 10 },
    };
    const gamma: ModelSummary = {
      ...base, variant_id: 'model-c', display_name: 'Model Gamma', served_model_tag: 'qwen:1b', parameter_count: 1_000_000_000,
      pass_rate: { estimate: 0.95, lower: 0.95, upper: 0.95, denominator: 10 },
      security_pass_rate: { estimate: 0.3, lower: 0.3, upper: 0.3, denominator: 10 },
    };
    evalStore.loadFixtures([base, beta, gamma].flatMap((entry) => MODEL_ROLE_WIRE_ORDER.map((role) => ({ ...entry, role }))), []);
  });

  const ladderOrder = () => within(screen.getByRole('article', { name: 'Score ladder' }))
    .getAllByRole('link').map((link) => link.getAttribute('aria-label')!.split(',')[0]);

  it('shows the glance before the table and keeps rank order when the table is re-sorted', () => {
    render(<MemoryRouter initialEntries={['/?release=all']}><LeaderboardView /></MemoryRouter>);
    const glance = screen.getByRole('region', { name: 'Leaderboard at a glance' });
    expect(glance.compareDocumentPosition(screen.getByRole('table')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    const ranked = ladderOrder();
    expect(ranked).toEqual(['Model Alpha', 'Model Beta', 'Model Gamma']);
    fireEvent.click(screen.getByRole('button', { name: 'Sort by Accuracy' }));
    expect(within(screen.getAllByRole('row')[1]!).getByRole('link', { name: 'Model Gamma' })).toBeInTheDocument();
    expect(ladderOrder()).toEqual(ranked);
  });

  it('follows the category chips and steps aside for formation tables', () => {
    render(<MemoryRouter initialEntries={['/?release=all']}><LeaderboardView /></MemoryRouter>);
    const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
    fireEvent.click(panel.getByRole('button', { name: /^Lite/ }));
    expect(within(screen.getByRole('article', { name: 'Top ranked' })).getByText('of 3 Lite leaders', { exact: false })).toBeInTheDocument();
    fireEvent.click(panel.getByRole('button', { name: /^Formations overall/ }));
    expect(screen.queryByRole('region', { name: 'Leaderboard at a glance' })).not.toBeInTheDocument();
  });
});
