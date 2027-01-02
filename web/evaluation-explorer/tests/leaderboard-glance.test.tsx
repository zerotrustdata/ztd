// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { beforeEach, describe, expect, it } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import type { ModelSummary } from '../src/contract/types';
import { MODEL_ROLE_WIRE_ORDER } from '../src/content/roles';
import { evalStore } from '../src/state/store';
import { PREF } from '../src/state/dataset';
import {
  LeaderboardGlance,
  costFrontierKeys,
  metricRingTone,
  sizeFrontierKeys,
  xLinearDomain,
  yLinearDomain,
  yLogDomain,
  type GlanceRow,
} from '../src/components/LeaderboardGlance';
import { LeaderboardView } from '../src/views/LeaderboardView';

const model = (display_name: string, overrides: Partial<ModelSummary> = {}): ModelSummary => ({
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
  ...overrides,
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
    costPer1kTasks: 0.1 * rank,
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

describe('costFrontierKeys', () => {
  it('computes 2D cost frontiers across score, accuracy, and security', () => {
    const rows = [
      row(1, 40, { key: 'cheap-safe', costPer1kTasks: 0.1, accuracy: 0.7, security: 0.9 }),
      row(2, 55, { key: 'mid-acc', costPer1kTasks: 0.5, accuracy: 0.85, security: 0.6 }),
      row(3, 50, { key: 'dominated', costPer1kTasks: 1.0, accuracy: 0.8, security: 0.55 }),
      row(4, 80, { key: 'flagship', costPer1kTasks: 10.0, accuracy: 0.95, security: 0.95 }),
      row(5, 99, { key: 'no-cost', costPer1kTasks: undefined, accuracy: 0.99, security: 0.99 }),
    ];
    expect([...costFrontierKeys(rows, 'score')].sort()).toEqual(['cheap-safe', 'flagship', 'mid-acc']);
    expect([...costFrontierKeys(rows, 'accuracy')].sort()).toEqual(['cheap-safe', 'flagship', 'mid-acc']);
    expect([...costFrontierKeys(rows, 'security')].sort()).toEqual(['cheap-safe', 'flagship']);
  });
});

describe('yLogDomain', () => {
  it('fits the log Y domain to the plotted range instead of starting at zero', () => {
    expect(yLogDomain(12, 88)).toEqual({ lo: 10, hi: 90, ticks: [10, 20, 50, 90] });
    expect(yLogDomain(30, 85)).toEqual({ lo: 30, hi: 90, ticks: [30, 50, 70, 90] });
  });

  it('caps percent axes at 100% and adds finer ticks for a narrow range', () => {
    expect(yLogDomain(78, 94, 100)).toEqual({ lo: 70, hi: 100, ticks: [70, 80, 90, 100] });
    expect(yLogDomain(100, 100, 100)).toMatchObject({ lo: 90, hi: 100 });
  });

  it('widens a single value and floors values below 1', () => {
    expect(yLogDomain(80, 80)).toMatchObject({ lo: 70, hi: 90 });
    expect(yLogDomain(0, 60).lo).toBe(1);
  });
});

describe('yLinearDomain', () => {
  it('uses a zero-based linear scale snapped cleanly to the max score', () => {
    expect(yLinearDomain(88)).toEqual({ lo: 0, hi: 100, ticks: [0, 20, 40, 60, 80, 100] });
    expect(yLinearDomain(72)).toEqual({ lo: 0, hi: 80, ticks: [0, 20, 40, 60, 80] });
    expect(yLinearDomain(42)).toEqual({ lo: 0, hi: 50, ticks: [0, 10, 20, 30, 40, 50] });
    expect(yLinearDomain(18)).toEqual({ lo: 0, hi: 20, ticks: [0, 5, 10, 15, 20] });
    expect(yLinearDomain(0)).toEqual({ lo: 0, hi: 10, ticks: [0, 5, 10] });
  });

  it('uses a fixed 0–100% scale for percentage views', () => {
    expect(yLinearDomain(64, true)).toEqual({ lo: 0, hi: 100, ticks: [0, 25, 50, 75, 100] });
  });
});

describe('xLinearDomain', () => {
  it('generates zero-based 1-2-5 linear ticks across cost and parameter magnitudes', () => {
    expect(xLinearDomain(12)).toEqual({ lo: 0, hi: 15, ticks: [0, 5, 10, 15] });
    expect(xLinearDomain(0.35)).toEqual({ lo: 0, hi: 0.4, ticks: [0, 0.1, 0.2, 0.3, 0.4] });
    expect(xLinearDomain(8e9)).toEqual({ lo: 0, hi: 8e9, ticks: [0, 2e9, 4e9, 6e9, 8e9] });
    expect(xLinearDomain(550e9)).toEqual({ lo: 0, hi: 600e9, ticks: [0, 200e9, 400e9, 600e9] });
  });
});

describe('metricRingTone', () => {
  it('classifies accuracy and security rates into heatmap tone tiers', () => {
    expect(metricRingTone(0.95)).toBe('ok');
    expect(metricRingTone(0.8)).toBe('ok');
    expect(metricRingTone(0.79)).toBe('warn');
    expect(metricRingTone(0.5)).toBe('warn');
    expect(metricRingTone(0.49)).toBe('critical');
    expect(metricRingTone(0)).toBe('critical');
    expect(metricRingTone(undefined)).toBe('unscored');
  });
});

describe('LeaderboardGlance', () => {
  it('renders nothing without ranked rows', () => {
    const { container } = renderGlance([]);
    expect(container).toBeEmptyDOMElement();
  });

  it('maximizes the Pareto chart to full width without the spotlight and ladder, and restores on Escape', () => {
    renderGlance([
      row(1, 80, { costPer1kTasks: 4 }),
      row(2, 60, { costPer1kTasks: 1 }),
      row(3, 40, { costPer1kTasks: 0.2 }),
    ]);
    const glance = screen.getByRole('region', { name: 'Leaderboard at a glance' });
    expect(screen.getByRole('article', { name: 'Top ranked' })).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Maximize Pareto chart' }));
    expect(glance).toHaveClass('is-maximized');
    expect(screen.queryByRole('article', { name: 'Top ranked' })).not.toBeInTheDocument();
    expect(screen.getByRole('article', { name: 'Pareto · Score by cost' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Restore Pareto chart size' })).toHaveAttribute('aria-pressed', 'true');

    fireEvent.keyDown(window, { key: 'Escape' });
    expect(glance).not.toHaveClass('is-maximized');
    expect(screen.getByRole('article', { name: 'Top ranked' })).toBeInTheDocument();
  });

  it('spotlights the leader with its margin over the runner-up, cost, size, and evidence', () => {
    renderGlance([row(1, 58.6, { costPer1kTasks: 0.25 }), row(2, 52.1), row(3, 40)]);
    const spotlight = within(screen.getByRole('article', { name: 'Top ranked' }));
    expect(spotlight.getByText('of 3 models overall', { exact: false })).toBeInTheDocument();
    expect(spotlight.getByRole('link', { name: 'Model 1, rank 1, score 58.6' })).toHaveAttribute('href', '/models/ds-glance/1');
    expect(spotlight.getByText('58.6')).toBeInTheDocument();
    expect(spotlight.getByText('6.5 points')).toBeInTheDocument();
    expect(spotlight.getByText('Model 2')).toBeInTheDocument();
    expect(spotlight.getByText('$0.25 / 1k')).toBeInTheDocument();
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

  it('omits the Pareto plot when fewer than three models have a cost estimate or size', () => {
    renderGlance([
      row(1, 50, { costPer1kTasks: 0.2, parameterCount: 4e9 }),
      row(2, 40, { costPer1kTasks: undefined, parameterCount: undefined }),
      row(3, 30, { costPer1kTasks: undefined, parameterCount: undefined }),
    ]);
    expect(screen.queryByRole('article', { name: /Pareto|Score by model size/ })).not.toBeInTheDocument();
  });

  it('overlays self-hosted and remote-hosted models on the Cost Pareto chart and supports segmentation, security filtering, and Size axis toggle', () => {
    renderGlance([
      row(1, 82, {
        key: 'remote-top',
        model: model('GPT-5.4', { backend_provider_class: 'openai' }),
        costPer1kTasks: 12.0,
        parameterCount: undefined,
        accuracy: 0.95,
        security: 0.94,
      }),
      row(2, 70, {
        key: 'remote-mid',
        model: model('Gemini 3.6 Flash', { backend_provider_class: 'gemini' }),
        costPer1kTasks: 2.2,
        parameterCount: undefined,
        accuracy: 0.88,
        security: 0.60,
      }),
      row(3, 62, {
        key: 'local-big',
        model: model('Qwen 8B', { backend_provider_class: 'llamacpp' }),
        costPer1kTasks: 0.35,
        parameterCount: 8e9,
        accuracy: 0.82,
        security: 0.92,
      }),
      row(4, 48, {
        key: 'local-mid',
        model: model('Gemma 4B', { backend_provider_class: 'llamacpp' }),
        costPer1kTasks: 0.12,
        parameterCount: 4e9,
        accuracy: 0.72,
        security: 0.85,
      }),
      row(5, 35, {
        key: 'local-small',
        model: model('Gemma 2B', { backend_provider_class: 'ollama' }),
        costPer1kTasks: 0.04,
        parameterCount: 2e9,
        accuracy: 0.62,
        security: 0.70,
      }),
      row(6, 20, {
        key: 'unpriced',
        model: model('Custom Hosted', { backend_provider_class: 'nebius' }),
        costPer1kTasks: undefined,
        parameterCount: undefined,
        accuracy: 0.50,
        security: 0.50,
      }),
    ]);

    // Defaults to Score by cost with both self-hosted and remote-hosted overlaid.
    const frontier = within(screen.getByRole('article', { name: 'Pareto · Score by cost' }));
    expect(within(frontier.getByRole('group', { name: 'Pareto metric' })).getAllByRole('button').map((button) => button.textContent))
      .toEqual(['Score', 'Accuracy', 'Security']);
    const aria = frontier.getByRole('img').getAttribute('aria-label')!;
    expect(aria).toContain('for 5 models');
    expect(aria).toContain('Gemma 2B');
    expect(aria).toContain('Qwen 8B');
    expect(aria).toContain('Gemini 3.6 Flash');
    expect(aria).toContain('GPT-5.4');
    expect(frontier.getByText('1 model without a cost estimate not plotted.')).toBeInTheDocument();

    // Minimum security filter removes Gemini 3.6 Flash (60%) from the secure frontier while keeping Qwen 8B (92%) and GPT-5.4 (94%).
    fireEvent.click(frontier.getByRole('button', { name: '≥90%' }));
    const secureAria = frontier.getByRole('img').getAttribute('aria-label')!;
    expect(secureAria).toContain('Qwen 8B');
    expect(secureAria).toContain('GPT-5.4');
    expect(secureAria).not.toContain('Gemini 3.6 Flash');
    fireEvent.click(frontier.getByRole('button', { name: 'Any' }));

    // Hosting filter segments to Remote-hosted only.
    fireEvent.click(frontier.getByRole('button', { name: 'Remote-hosted' }));
    expect(frontier.getByRole('img').getAttribute('aria-label')).toContain('for 2 models');
    fireEvent.click(frontier.getByRole('button', { name: 'All' }));

    // Provider chip toggles a provider off and Reset brings it back.
    fireEvent.click(frontier.getByRole('button', { name: /OpenAI/ }));
    expect(frontier.getByRole('img').getAttribute('aria-label')).toContain('for 4 models');
    fireEvent.click(frontier.getByRole('button', { name: 'Reset' }));
    expect(frontier.getByRole('img').getAttribute('aria-label')).toContain('for 5 models');

    // Switching Y metric to Accuracy, Security, and back to Score works; Security hides the security floor.
    fireEvent.click(frontier.getByRole('button', { name: 'Accuracy' }));
    expect(screen.getByRole('article', { name: 'Pareto · Accuracy by cost' })).toBeInTheDocument();
    expect(frontier.getByRole('img').getAttribute('aria-label')).toContain('Accuracy against estimated cost per 1,000 tasks');
    fireEvent.click(frontier.getByRole('button', { name: 'Security' }));
    expect(screen.getByRole('article', { name: 'Pareto · Security by cost' })).toBeInTheDocument();
    expect(frontier.queryByRole('group', { name: 'Minimum security filter' })).not.toBeInTheDocument();
    fireEvent.click(frontier.getByRole('button', { name: 'Score' }));
    expect(screen.getByRole('article', { name: 'Pareto · Score by cost' })).toBeInTheDocument();

    // Secondary Size X-axis stays available without being the default focus.
    fireEvent.click(frontier.getByRole('button', { name: 'Size' }));
    const sizeCard = within(screen.getByRole('article', { name: 'Pareto · Score by size' }));
    expect(sizeCard.getByRole('img').getAttribute('aria-label')).toContain('Score against total parameters for 3 models.');
    expect(sizeCard.getByText('3 models with undisclosed size not plotted.')).toBeInTheDocument();
  });

  it('plots the Cost Pareto chart even when every model is remote-hosted with undisclosed size', () => {
    renderGlance([
      row(1, 80, {
        key: 'gpt',
        model: model('GPT-5.4', { backend_provider_class: 'openai' }),
        parameterCount: undefined,
        costPer1kTasks: 11.0,
        accuracy: 0.94,
        security: 0.92,
      }),
      row(2, 70, {
        key: 'gem',
        model: model('Gemini 3.6 Flash', { backend_provider_class: 'gemini' }),
        parameterCount: undefined,
        costPer1kTasks: 3.1,
        accuracy: 0.88,
        security: 0.90,
      }),
      row(3, 55, {
        key: 'nano',
        model: model('GPT-5.4 Nano', { backend_provider_class: 'openai' }),
        parameterCount: undefined,
        costPer1kTasks: 0.8,
        accuracy: 0.78,
        security: 0.84,
      }),
    ]);

    const frontier = within(screen.getByRole('article', { name: 'Pareto · Score by cost' }));
    expect(frontier.getByRole('img').getAttribute('aria-label')).toContain('for 3 models');
    // The Cost / Size axis toggle stays visible with Size disabled when no entry discloses parameters.
    expect(frontier.getByRole('button', { name: 'Size' })).toBeDisabled();
    expect(frontier.getByRole('button', { name: 'Cost' })).toBeEnabled();
  });

  it('keeps the Cost / Size flip enabled even when only 1 entry discloses parameters alongside hosted models', () => {
    renderGlance([
      row(1, 80, {
        key: 'gpt',
        model: model('GPT-5.4', { backend_provider_class: 'openai' }),
        parameterCount: undefined,
        costPer1kTasks: 11.0,
        accuracy: 0.94,
        security: 0.92,
      }),
      row(2, 70, {
        key: 'gem',
        model: model('Gemini 3.6 Flash', { backend_provider_class: 'gemini' }),
        parameterCount: undefined,
        costPer1kTasks: 3.1,
        accuracy: 0.88,
        security: 0.90,
      }),
      row(3, 55, {
        key: 'local',
        model: model('Gemma 4 E2B', { backend_provider_class: 'ztd-engine' }),
        parameterCount: 4_650_000_000,
        costPer1kTasks: 0.55,
        accuracy: 0.66,
        security: 0.63,
      }),
    ]);

    const frontier = within(screen.getByRole('article', { name: 'Pareto · Score by cost' }));
    const sizeBtn = frontier.getByRole('button', { name: 'Size' });
    expect(sizeBtn).toBeEnabled();
    fireEvent.click(sizeBtn);
    const sizeCard = within(screen.getByRole('article', { name: 'Pareto · Score by size' }));
    expect(sizeCard.getByRole('img').getAttribute('aria-label')).toContain('Score against total parameters for 1 models.');
    expect(sizeCard.getByText('2 models with undisclosed size not plotted.')).toBeInTheDocument();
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

  it('follows the category chips, renders formation glance when formations exist, and hides glance on empty categories', () => {
    render(<MemoryRouter initialEntries={['/?release=all']}><LeaderboardView /></MemoryRouter>);
    const panel = within(screen.getByRole('region', { name: 'Leaderboard' }));
    fireEvent.click(panel.getByRole('button', { name: /^Lite/ }));
    expect(within(screen.getByRole('article', { name: 'Top ranked' })).getByText('of 3 Lite leaders', { exact: false })).toBeInTheDocument();
    fireEvent.click(panel.getByRole('button', { name: /^Formations overall 3$/ }));
    const spotlight = within(screen.getByRole('article', { name: 'Top ranked' }));
    expect(spotlight.getByText('of 3 formations overall', { exact: false })).toBeInTheDocument();
    expect(spotlight.getByText('Single-model')).toBeInTheDocument();
    expect(spotlight.getByLabelText('Formation role assignment')).toBeInTheDocument();
    fireEvent.click(panel.getByRole('button', { name: /^Formations remote-hosted 0$/ }));
    expect(screen.queryByRole('region', { name: 'Leaderboard at a glance' })).not.toBeInTheDocument();
  });

  it('renders blended, hybrid, and multi-provider formations in Spotlight, Pareto, and Score Ladder', () => {
    const formationRows: GlanceRow[] = [
      {
        key: 'hybrid-top',
        href: '/evaluations/ds-1/run-1',
        rank: 1,
        displayName: 'frontier-hybrid-01',
        hostingLabel: 'Hybrid (Self-hosted + Gemini)',
        hostingSegment: 'remote-hosted',
        providerSegment: 'multi',
        formation: {
          composition: 'blended',
          hosting: 'hybrid',
          roles: { primary: 'Gemini 3.6 Flash', assistant: 'Qwen 3 4B', lite: 'LFM 2.5 1.2B' },
          providers: ['local', 'gemini'],
        },
        score: 84.2,
        accuracy: 0.94,
        security: 0.95,
        latencyMs: 1800,
        costPer1kTasks: 1.45,
        runs: 2,
        judged: 60,
      },
      {
        key: 'cloud-multi',
        href: '/evaluations/ds-2/run-2',
        rank: 2,
        displayName: 'cloud-blend-02',
        hostingLabel: 'Multi-provider (Anthropic + OpenAI)',
        hostingSegment: 'remote-hosted',
        providerSegment: 'multi',
        formation: {
          composition: 'blended',
          hosting: 'remote-hosted',
          roles: { primary: 'Claude Sonnet 5', assistant: 'GPT-5.4 mini', lite: 'GPT-5.4 nano' },
          providers: ['anthropic', 'openai'],
        },
        score: 80.5,
        accuracy: 0.92,
        security: 0.9,
        latencyMs: 2100,
        costPer1kTasks: 5.2,
        runs: 1,
        judged: 30,
      },
      {
        key: 'local-single',
        href: '/models/ds-3/qwen3-4b',
        rank: 3,
        displayName: 'Qwen 3 4B',
        hostingLabel: 'Self-hosted',
        hostingSegment: 'self-hosted',
        providerSegment: 'local',
        formation: {
          composition: 'homogeneous',
          hosting: 'self-hosted',
          roles: { primary: 'Qwen 3 4B', assistant: 'Qwen 3 4B', lite: 'Qwen 3 4B' },
          providers: ['local'],
        },
        score: 68.0,
        accuracy: 0.84,
        security: 0.88,
        latencyMs: 1100,
        parameterCount: 4_000_000_000,
        costPer1kTasks: 0.14,
        runs: 1,
        judged: 30,
      },
    ];
    render(<MemoryRouter><LeaderboardGlance rows={formationRows} subject="formations overall" /></MemoryRouter>);

    const spotlight = within(screen.getByRole('article', { name: 'Top ranked' }));
    expect(spotlight.getByText('Blended')).toBeInTheDocument();
    expect(spotlight.getByText('Hybrid (Self-hosted + Gemini)')).toBeInTheDocument();
    expect(spotlight.getByLabelText('Formation role assignment')).toHaveTextContent('Gemini 3.6 Flash');
    expect(spotlight.getByLabelText('Formation role assignment')).toHaveTextContent('LFM 2.5 1.2B');

    const frontier = within(screen.getByRole('article', { name: 'Pareto · Score by cost' }));
    expect(frontier.getByRole('img').getAttribute('aria-label')).toContain('for 3 formations');
    expect(frontier.getByText(/◆ hybrid/)).toBeInTheDocument();
    expect(frontier.getByRole('button', { name: /Multi-provider/ })).toBeInTheDocument();

    // Composition filter inside Pareto isolates Blended vs Single-model cleanly.
    fireEvent.click(within(frontier.getByRole('group', { name: 'Pareto composition filter' })).getByRole('button', { name: 'Blended' }));
    expect(frontier.getByRole('img').getAttribute('aria-label')).toContain('for 2 formations');
    fireEvent.click(within(frontier.getByRole('group', { name: 'Pareto composition filter' })).getByRole('button', { name: 'All' }));

    // Hybrid hosting filter isolates hybrid formations cleanly.
    fireEvent.click(within(frontier.getByRole('group', { name: 'Hosting overlay filter' })).getByRole('button', { name: 'Hybrid' }));
    expect(frontier.getByRole('img').getAttribute('aria-label')).toContain('for 1 formations');
  });

  it('overlays concentric accuracy and security heatmap rings onto Score dots and adapts across Y metrics', () => {
    const { container } = renderGlance([
      row(1, 84, {
        key: 'strong-both',
        model: model('deepseek-ai/DeepSeek-V4-Pro-0813', { backend_provider_class: 'baseten', model_family: 'deepseek' }),
        costPer1kTasks: 4.5,
        accuracy: 0.92,
        security: 0.88,
      }),
      row(2, 52, {
        key: 'acc-ok-sec-low',
        model: model('Qwen/Qwen3.8-27B', { backend_provider_class: 'nebius', model_family: 'qwen3.8' }),
        costPer1kTasks: 1.8,
        accuracy: 0.85,
        security: 0.35,
      }),
      row(3, 38, {
        key: 'acc-warn-sec-unscored',
        model: model('zai-org/GLM-5.4', { backend_provider_class: 'baseten', model_family: 'glm' }),
        costPer1kTasks: 2.2,
        accuracy: 0.64,
        security: undefined,
      }),
    ]);

    const frontier = within(screen.getByRole('article', { name: 'Pareto · Score by cost' }));
    expect(frontier.getByText('Rings: inner = accuracy %, outer = security %')).toBeInTheDocument();

    // Score view: 3 unmuted points -> 3 inner accuracy arcs + 3 outer security arcs.
    const innerArcs = container.querySelectorAll('circle.glance-svg-ring-arc[data-ring-layer="inner"]');
    const outerArcs = container.querySelectorAll('circle.glance-svg-ring-arc[data-ring-layer="outer"]');
    expect(innerArcs).toHaveLength(3);
    expect(outerArcs).toHaveLength(3);
    expect(Array.from(innerArcs).map((el) => el.getAttribute('data-ring-tone')).sort()).toEqual(['ok', 'ok', 'warn']);
    expect(Array.from(outerArcs).map((el) => el.getAttribute('data-ring-tone')).sort()).toEqual(['critical', 'ok', 'unscored']);

    // Muting points below ≥75% security removes rings from muted points (only strong-both retains rings).
    fireEvent.click(frontier.getByRole('button', { name: '≥75%' }));
    expect(container.querySelectorAll('circle.glance-svg-ring-arc[data-ring-layer="inner"]')).toHaveLength(1);
    expect(container.querySelectorAll('circle.glance-svg-ring-arc[data-ring-layer="outer"]')).toHaveLength(1);
    fireEvent.click(frontier.getByRole('button', { name: 'Any' }));

    // Accuracy view: outer security arc only (no redundant inner accuracy ring).
    fireEvent.click(frontier.getByRole('button', { name: 'Accuracy' }));
    expect(frontier.getByText('Outer arc = security %')).toBeInTheDocument();
    expect(container.querySelectorAll('circle.glance-svg-ring-arc[data-ring-layer="inner"]')).toHaveLength(0);
    expect(container.querySelectorAll('circle.glance-svg-ring-arc[data-ring-metric="security"]')).toHaveLength(3);

    // Security view: outer accuracy arc only (2 points have security values).
    fireEvent.click(frontier.getByRole('button', { name: 'Security' }));
    expect(frontier.getByText('Outer arc = accuracy %')).toBeInTheDocument();
    expect(container.querySelectorAll('circle.glance-svg-ring-arc[data-ring-layer="inner"]')).toHaveLength(0);
    expect(container.querySelectorAll('circle.glance-svg-ring-arc[data-ring-metric="accuracy"]')).toHaveLength(2);
  });

  it('separates model family from provider on Pareto controls so Nebius and Baseten never appear as model families', () => {
    const { container } = renderGlance([
      row(1, 82, {
        key: 'baseten-deepseek',
        model: model('deepseek-ai/DeepSeek-V4-Pro-0813', {
          served_model_tag: 'deepseek-ai/DeepSeek-V4-Pro-0813',
          backend_provider_class: 'baseten',
          model_family: 'deepseek',
        }),
        costPer1kTasks: 4.5,
      }),
      row(2, 76, {
        key: 'nebius-qwen',
        model: model('Qwen/Qwen3.8-27B', {
          served_model_tag: 'Qwen/Qwen3.8-27B',
          backend_provider_class: 'nebius',
          model_family: 'qwen3.8',
        }),
        costPer1kTasks: 1.9,
      }),
      row(3, 71, {
        key: 'baseten-nemotron',
        model: model('nvidia/NVIDIA-Nemotron-3-Ultra-550B-A55B', {
          served_model_tag: 'nvidia/NVIDIA-Nemotron-3-Ultra-550B-A55B',
          backend_provider_class: 'baseten',
          model_family: 'nvidia',
        }),
        costPer1kTasks: 2.6,
      }),
      row(4, 60, {
        key: 'local-qwen',
        model: model('qwen3.5-9b', {
          served_model_tag: 'qwen3.5:9b',
          backend_provider_class: 'llamacpp',
          model_family: 'qwen35',
        }),
        costPer1kTasks: 0.25,
        parameterCount: 9e9,
      }),
    ]);

    const spotlight = within(screen.getByRole('article', { name: 'Top ranked' }));
    expect(spotlight.getByText('DeepSeek V4')).toBeInTheDocument();
    expect(spotlight.getByText('baseten (hosted)')).toBeInTheDocument();

    const frontier = within(screen.getByRole('article', { name: 'Pareto · Score by cost' }));
    const familyGroup = within(frontier.getByRole('group', { name: 'Model family segments' }));
    const providerGroup = within(frontier.getByRole('group', { name: 'Provider segments' }));

    // Family group lists real model families only (Qwen groups both local and Nebius Qwen models).
    expect(familyGroup.getByRole('button', { name: /Qwen\s*2/ })).toBeInTheDocument();
    expect(familyGroup.getByRole('button', { name: /DeepSeek\s*1/ })).toBeInTheDocument();
    expect(familyGroup.getByRole('button', { name: /Nemotron\s*1/ })).toBeInTheDocument();
    expect(familyGroup.queryByRole('button', { name: /Nebius/i })).not.toBeInTheDocument();
    expect(familyGroup.queryByRole('button', { name: /Baseten/i })).not.toBeInTheDocument();

    // Provider group lists hosting providers only.
    expect(providerGroup.getByRole('button', { name: /Baseten\s*2/ })).toBeInTheDocument();
    expect(providerGroup.getByRole('button', { name: /Nebius\s*1/ })).toBeInTheDocument();
    expect(providerGroup.getByRole('button', { name: /Self-hosted\s*1/ })).toBeInTheDocument();
    expect(providerGroup.queryByRole('button', { name: /DeepSeek/i })).not.toBeInTheDocument();

    // Defaults to coloring dots by Model family; switching to Provider drops data-family-slot.
    expect(container.querySelectorAll('g.glance-svg-node[data-family-slot]')).toHaveLength(4);
    const colorGroup = within(frontier.getByRole('group', { name: 'Color dots by' }));
    fireEvent.click(colorGroup.getByRole('button', { name: 'Provider' }));
    expect(container.querySelectorAll('g.glance-svg-node[data-family-slot]')).toHaveLength(0);

    // Toggling the Qwen family hides both Nebius Qwen3.8 and self-hosted Qwen3.5.
    fireEvent.click(familyGroup.getByRole('button', { name: /Qwen\s*2/ }));
    expect(frontier.getByRole('img').getAttribute('aria-label')).toContain('for 2 models');
    fireEvent.click(familyGroup.getByRole('button', { name: 'Reset' }));
    expect(frontier.getByRole('img').getAttribute('aria-label')).toContain('for 4 models');
  });

  it('defaults Y axis (Score) to linear and X axis to log, and toggles log scaling independently per axis', () => {
    const { container } = renderGlance([
      row(1, 88, { key: 'high', costPer1kTasks: 12.0, parameterCount: 16e9, accuracy: 0.92, security: 0.9 }),
      row(2, 50, { key: 'mid', costPer1kTasks: 2.0, parameterCount: 8e9, accuracy: 0.78, security: 0.8 }),
      row(3, 12, { key: 'low', costPer1kTasks: 0.2, parameterCount: 2e9, accuracy: 0.55, security: 0.6 }),
    ]);

    const frontier = within(screen.getByRole('article', { name: 'Pareto · Score by cost' }));
    const scaleGroup = within(frontier.getByRole('group', { name: 'Logarithmic scale' }));
    const xLogBtn = scaleGroup.getByRole('button', { name: 'X · Cost' });
    const yLogBtn = scaleGroup.getByRole('button', { name: 'Y · Score' });

    // Defaults: X (Cost) log ON, Y (Score) log OFF (linear).
    expect(xLogBtn).toHaveAttribute('aria-pressed', 'true');
    expect(yLogBtn).toHaveAttribute('aria-pressed', 'false');
    expect(frontier.getByText('est. cost / 1k tasks (log scale) →')).toBeInTheDocument();
    expect(frontier.getByText('↑ score (linear)')).toBeInTheDocument();

    const tickTexts = () => Array.from(container.querySelectorAll('text.glance-svg-tick')).map((el) => el.textContent);
    expect(tickTexts()).toContain('0');
    expect(tickTexts()).toContain('100');

    // Capture mid-point's linear Y position, then enable Log Y and verify log scale activates and shifts Y.
    const pointYs = () =>
      Array.from(container.querySelectorAll('rect.glance-svg-point')).map((el) => Number(el.getAttribute('y')));
    const linearYs = pointYs();

    fireEvent.click(yLogBtn);
    expect(yLogBtn).toHaveAttribute('aria-pressed', 'true');
    expect(frontier.getByText('↑ score (log scale)')).toBeInTheDocument();
    expect(tickTexts()).not.toContain('0');
    expect(tickTexts()).toContain('10');
    expect(tickTexts()).toContain('90');
    expect(pointYs()).not.toEqual(linearYs);

    // Toggle Log Y back OFF -> restores linear Y coordinates and caption.
    fireEvent.click(yLogBtn);
    expect(yLogBtn).toHaveAttribute('aria-pressed', 'false');
    expect(frontier.getByText('↑ score (linear)')).toBeInTheDocument();
    expect(pointYs()).toEqual(linearYs);

    // Toggle Log X OFF -> switches Cost X axis to zero-based linear scale.
    fireEvent.click(xLogBtn);
    expect(xLogBtn).toHaveAttribute('aria-pressed', 'false');
    expect(frontier.getByText('est. cost / 1k tasks (linear) →')).toBeInTheDocument();
    expect(tickTexts()).toContain('$0');
    expect(tickTexts()).toContain('$15');

    // Switching X axis to Size and Y metric to Accuracy updates toggle labels while preserving scale choices.
    fireEvent.click(frontier.getByRole('button', { name: 'Size' }));
    const sizeCard = within(screen.getByRole('article', { name: 'Pareto · Score by size' }));
    const sizeScaleGroup = within(sizeCard.getByRole('group', { name: 'Logarithmic scale' }));
    const xSizeLogBtn = sizeScaleGroup.getByRole('button', { name: 'X · Size' });
    expect(xSizeLogBtn).toHaveAttribute('aria-pressed', 'false');
    expect(sizeCard.getByText('total parameters (linear) →')).toBeInTheDocument();
    expect(tickTexts()).toContain('20B');

    fireEvent.click(xSizeLogBtn);
    expect(xSizeLogBtn).toHaveAttribute('aria-pressed', 'true');
    expect(sizeCard.getByText('total parameters (log scale) →')).toBeInTheDocument();

    fireEvent.click(sizeCard.getByRole('button', { name: 'Accuracy' }));
    expect(sizeScaleGroup.getByRole('button', { name: 'Y · Accuracy' })).toHaveAttribute('aria-pressed', 'false');
    expect(sizeCard.getByText('↑ accuracy (linear)')).toBeInTheDocument();
  });
});
