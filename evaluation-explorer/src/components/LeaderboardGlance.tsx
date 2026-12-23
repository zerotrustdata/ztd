// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Leaderboard at a glance: the visual summary above the leaderboard table. It reads the
// category's ranked rows in rank order and never re-ranks them; the table below stays the
// complete, sortable record of every value drawn here.

import { useEffect, useMemo, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react';
import { Link } from 'react-router-dom';
import type { ModelRole, ModelSummary } from '../contract/types';
import { formatParameterCount } from '../content/framework-catalog';
import {
  formatCostAxisTick,
  formatCostPer1kTasks,
  hostingSegmentOf,
  providerSegmentKey,
  providerSegmentLabel,
  type FormationCostEstimate,
  type FormationHosting,
  type HostingSegment,
  type ProviderSegmentKey,
} from '../content/model-cost';
import { formatProviderClassLabel } from '../content/provider';
import { MODEL_ROLE_WIRE_ORDER, roleScopeFor } from '../content/roles';
import { formatLatency, formatNumber, formatPercent, splitModelName } from '../utils/format';
import { roleLabel } from '../views/derived';
import { formationCompositionLabel, type FormationComposition } from '../views/formations';

export interface GlanceFormationInfo {
  composition: FormationComposition;
  hosting: FormationHosting;
  /** Display names for each uniquely defined role slot (Primary, Assistant, Lite). */
  roles: Record<ModelRole, string>;
  providers: ProviderSegmentKey[];
}

/** One ranked leaderboard row (model or formation), reduced to what the glance draws. */
export interface GlanceRow {
  key: string;
  href: string;
  rank: number;
  model?: ModelSummary;
  displayName?: string;
  hostingLabel?: string;
  hostingSegment?: HostingSegment;
  providerSegment?: ProviderSegmentKey;
  formation?: GlanceFormationInfo;
  score: number;
  accuracy: number;
  security?: number;
  latencyMs: number;
  parameterCount?: number;
  costPer1kTasks?: number;
  costEstimate?: FormationCostEstimate;
  /** Scores of the roles the suite covers, whose mean is `score`; present for overall categories only. */
  roleScores?: Partial<Record<ModelRole, number>>;
  runs: number;
  judged: number;
}

export type ParetoXAxis = 'cost' | 'size';
export type ParetoYView = 'acc-sec' | 'security' | 'score';

const LADDER_TOP = 10;
const ROLE_LETTER: Record<ModelRole, string> = { primary: 'P', assistant: 'A', lite: 'L' };
const AXIS_TICKS = [0, 25, 50, 75, 100];
const SECURITY_FLOOR_OPTIONS: readonly { label: string; value: number }[] = [
  { label: 'Any', value: 0 },
  { label: '≥50%', value: 0.5 },
  { label: '≥75%', value: 0.75 },
  { label: '≥90%', value: 0.9 },
];

/** A row's role scores in wire order, for the roles it has. */
function roleScoreEntries(scores: Partial<Record<ModelRole, number>>): Array<{ role: ModelRole; score: number }> {
  return MODEL_ROLE_WIRE_ORDER.flatMap((role) => {
    const score = scores[role];
    return score === undefined ? [] : [{ role, score }];
  });
}

function useElementWidth<T extends HTMLElement>(fallback: number) {
  const ref = useRef<T>(null);
  const [width, setWidth] = useState(fallback);
  useEffect(() => {
    const element = ref.current;
    if (!element || typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(([entry]) => {
      if (entry && entry.contentRect.width > 0) setWidth(entry.contentRect.width);
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, []);
  return [ref, width] as const;
}

function rowDisplayName(row: GlanceRow): string {
  return row.displayName ?? row.model?.display_name ?? row.key;
}

function rowHostingSegment(row: GlanceRow): HostingSegment {
  if (row.hostingSegment) return row.hostingSegment;
  if (row.formation) return row.formation.hosting === 'self-hosted' ? 'self-hosted' : 'remote-hosted';
  return hostingSegmentOf(row.model?.backend_provider_class);
}

function rowHostingTopology(row: GlanceRow): FormationHosting {
  return row.formation?.hosting ?? rowHostingSegment(row);
}

function rowProviderSegment(row: GlanceRow): ProviderSegmentKey {
  return row.providerSegment ?? providerSegmentKey(row.model?.backend_provider_class);
}

function rowHostingText(row: GlanceRow): string {
  if (row.hostingLabel) return row.hostingLabel;
  return row.model?.backend_provider_class ? formatProviderClassLabel(row.model.backend_provider_class) : 'Self-hosted';
}

function RowName({ row, as: Tag = 'span' }: { row: GlanceRow; as?: 'span' | 'h3' }) {
  const full = rowDisplayName(row);
  const { label, source } = splitModelName(full);
  return (
    <>
      <Tag className="glance-name" title={full}>{label}</Tag>
      {source ? <span className="glance-source">{source}</span> : null}
    </>
  );
}

/** The accessible name of a link into a ranked entry: its full name, then where it ranks. */
function rankedLinkName(row: GlanceRow): string {
  return `${rowDisplayName(row)}, rank ${row.rank}, score ${formatNumber(row.score, 1)}`;
}

function Spotlight({ rows, subject }: { rows: GlanceRow[]; subject: string }) {
  const leader = rows[0]!;
  const runnerUp = rows[1];
  const lead = runnerUp ? leader.score - runnerUp.score : undefined;
  return (
    <article className="glance-card glance-spotlight" aria-label="Top ranked">
      <p className="glance-kicker">
        <span className="glance-kicker-rank">#{leader.rank}</span> of {formatNumber(rows.length)} {subject}
        {leader.formation ? (
          <span className={`glance-comp-tag is-${leader.formation.composition}`}>
            {formationCompositionLabel(leader.formation.composition)}
          </span>
        ) : null}
      </p>
      <Link to={leader.href} className="glance-spotlight-name" aria-label={rankedLinkName(leader)}>
        <RowName row={leader} as="h3" />
      </Link>
      {leader.formation ? (
        <dl className="glance-formation-roles" aria-label="Formation role assignment">
          {MODEL_ROLE_WIRE_ORDER.map((role) => {
            const memberName = leader.formation!.roles[role];
            return (
              <div key={role}>
                <dt title={roleScopeFor(role)}>{ROLE_LETTER[role]}</dt>
                <dd title={`${roleLabel(role)}: ${memberName}`}>{splitModelName(memberName).label}</dd>
              </div>
            );
          })}
        </dl>
      ) : null}
      <div className="glance-hero">
        <span className="glance-hero-value">{formatNumber(leader.score, 1)}</span>
        <span className="glance-hero-unit">score<br />out of 100</span>
      </div>
      {runnerUp && lead !== undefined ? (
        <p className="glance-lead">
          {lead > 0.05 ? (
            <>
              <strong>{formatNumber(lead, 1)} points</strong> ahead of #{runnerUp.rank}{' '}
            </>
          ) : (
            <>Level with #{runnerUp.rank} </>
          )}
          <span className="glance-lead-name">{splitModelName(rowDisplayName(runnerUp)).label}</span>
        </p>
      ) : null}
      <dl className="glance-facts">
        <div>
          <dt>Accuracy</dt>
          <dd>{formatPercent(leader.accuracy, 0)}</dd>
        </div>
        <div>
          <dt>Security</dt>
          <dd>{leader.security !== undefined ? formatPercent(leader.security, 0) : 'Not scored'}</dd>
        </div>
        <div>
          <dt title={leader.costEstimate?.summary ?? 'Estimated USD per 1,000 tasks'}>Est. cost</dt>
          <dd>
            {leader.costPer1kTasks !== undefined
              ? `${formatCostPer1kTasks(leader.costPer1kTasks)} / 1k`
              : 'Unavailable'}
          </dd>
        </div>
        <div>
          <dt title="Assignment-weighted mean of run median (p50) latencies">Response time</dt>
          <dd>{formatLatency(leader.latencyMs)}</dd>
        </div>
        <div>
          <dt>Size</dt>
          <dd>{leader.parameterCount !== undefined ? `${formatParameterCount(leader.parameterCount)} params` : 'Undisclosed'}</dd>
        </div>
        <div>
          <dt>Hosting</dt>
          <dd>{rowHostingText(leader)}</dd>
        </div>
      </dl>
      <p className="glance-evidence">
        <span className="glance-evidence-mark" aria-hidden="true">✓</span>
        Verified evidence: {formatNumber(leader.runs)} {leader.runs === 1 ? 'run' : 'runs'},{' '}
        {formatNumber(leader.judged)} judged {leader.judged === 1 ? 'assignment' : 'assignments'}
      </p>
    </article>
  );
}

/** Role score letters, nudged apart so they never overlap; each tick stays at its true score. */
function RoleTicks({ scores, minGapPct }: { scores: Partial<Record<ModelRole, number>>; minGapPct: number }) {
  const ticks = roleScoreEntries(scores).map(({ role, score }) => ({ role, at: Math.max(0, Math.min(100, score)) }))
    .sort((a, b) => a.at - b.at);
  const labels = ticks.map((tick) => tick.at);
  for (let index = 1; index < labels.length; index += 1) labels[index] = Math.max(labels[index]!, labels[index - 1]! + minGapPct);
  for (let index = labels.length - 1; index >= 0; index -= 1) {
    labels[index] = Math.min(labels[index]!, index === labels.length - 1 ? 100 : labels[index + 1]! - minGapPct);
  }
  return (
    <>
      {ticks.map((tick, index) => (
        <span key={tick.role} title={`${roleLabel(tick.role)}: ${formatNumber(tick.at, 1)} — ${roleScopeFor(tick.role)}`}>
          <span className="glance-role-tick" style={{ left: `${tick.at}%` }} />
          <span className="glance-role-letter" style={{ left: `${labels[index]}%` }}>{ROLE_LETTER[tick.role]}</span>
        </span>
      ))}
    </>
  );
}

function ScoreLadder({
  rows,
  activeKey,
  onActivate,
}: {
  rows: GlanceRow[];
  activeKey: string | null;
  onActivate: (key: string | null) => void;
}) {
  const [expanded, setExpanded] = useState(false);
  // Role letters keep apart by pixels, so measure a drawn track: the axis row is hidden on phones.
  const listRef = useRef<HTMLOListElement>(null);
  const [trackWidth, setTrackWidth] = useState(480);
  useEffect(() => {
    const list = listRef.current;
    if (!list || typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(() => {
      const width = list.querySelector('.glance-track')?.getBoundingClientRect().width ?? 0;
      if (width > 0) setTrackWidth(width);
    });
    observer.observe(list);
    return () => observer.disconnect();
  }, []);
  const shown = expanded ? rows : rows.slice(0, LADDER_TOP);
  const rest = expanded ? [] : rows.slice(LADDER_TOP);
  const isFormation = rows.some((row) => row.formation !== undefined);
  const scoredRoles = MODEL_ROLE_WIRE_ORDER.filter((role) => rows.some((row) => row.roleScores?.[role] !== undefined));
  const minGapPct = (11 / Math.max(trackWidth, 1)) * 100;

  return (
    <article className="glance-card glance-ladder" aria-label="Score ladder">
      <div className="glance-card-head">
        <p className="glance-kicker">Score ladder · {expanded ? `all ${formatNumber(rows.length)}` : `top ${Math.min(LADDER_TOP, rows.length)}`}</p>
        {scoredRoles.length > 0 ? (
          <p className="glance-legend">
            <span className="glance-legend-bar" aria-hidden="true" /> Overall score, the average of its role scores
            <span className="glance-legend-roles" aria-hidden="true">{scoredRoles.map((role) => ROLE_LETTER[role]).join(' ')}</span> {scoredRoles.map(roleLabel).join(' · ')}
          </p>
        ) : null}
      </div>
      <div className="glance-ladder-axis" aria-hidden="true">
        <span className="glance-rank" />
        <span className="glance-ladder-name" />
        <div className="glance-axis-track">
          {AXIS_TICKS.map((tick) => (
            <span key={tick} className="glance-axis-label" style={{ left: `${tick}%` }}>{tick}</span>
          ))}
        </div>
        <span className="glance-col-label">Score</span>
        <span className="glance-col-label">Accuracy</span>
        <span className="glance-col-label">Security</span>
      </div>
      <ol className="glance-ladder-list" ref={listRef}>
        {shown.map((row) => (
          <li
            key={row.key}
            className={`glance-ladder-row${row.key === activeKey ? ' is-active' : ''}${row.rank === 1 ? ' is-leader' : ''}`}
            onPointerEnter={() => onActivate(row.key)}
            onPointerLeave={() => onActivate(null)}
            onFocus={() => onActivate(row.key)}
            onBlur={() => onActivate(null)}
          >
            <span className="glance-rank">{row.rank}</span>
            <Link to={row.href} className="glance-ladder-name" aria-label={rankedLinkName(row)}>
              <RowName row={row} />
              {row.formation ? (
                <span className={`glance-comp-tag is-${row.formation.composition}`}>
                  {formationCompositionLabel(row.formation.composition)}
                </span>
              ) : null}
            </Link>
            <div className="glance-track" aria-hidden="true">
              {AXIS_TICKS.slice(1, -1).map((tick) => <span key={tick} className="glance-grid" style={{ left: `${tick}%` }} />)}
              <span className="glance-bar" style={{ width: `${Math.max(0, Math.min(100, row.score))}%` }} />
              {row.roleScores ? <RoleTicks scores={row.roleScores} minGapPct={minGapPct} /> : null}
            </div>
            {row.roleScores ? (
              <span className="sr-only">
                {roleScoreEntries(row.roleScores).map(({ role, score }) => `${roleLabel(role)} ${formatNumber(score, 1)}`).join(', ')}
              </span>
            ) : null}
            <span className="glance-score">{formatNumber(row.score, 1)}</span>
            <span className="glance-metric" data-label="Accuracy">{formatPercent(row.accuracy, 0)}</span>
            <span className="glance-metric" data-label="Security">
              {row.security !== undefined ? formatPercent(row.security, 0) : <span className="unavailable-value">—</span>}
            </span>
          </li>
        ))}
        {rest.length > 0 ? (
          <li className="glance-ladder-row glance-field-row">
            <span className="glance-rank">{rest[0]!.rank}+</span>
            <span className="glance-field-label">
              {formatNumber(rest.length)} more {rest.length === 1 ? (isFormation ? 'formation' : 'model') : (isFormation ? 'formations' : 'models')}
            </span>
            <div className="glance-track glance-field" aria-hidden="true">
              {AXIS_TICKS.slice(1, -1).map((tick) => <span key={tick} className="glance-grid" style={{ left: `${tick}%` }} />)}
              {rest.map((row) => (
                <span
                  key={row.key}
                  className="glance-field-tick"
                  style={{ left: `${Math.max(0, Math.min(100, row.score))}%` }}
                  title={`#${row.rank} ${rowDisplayName(row)}: ${formatNumber(row.score, 1)}`}
                />
              ))}
            </div>
            <span className="glance-score glance-field-range">
              {formatNumber(rest[rest.length - 1]!.score, 1)}–{formatNumber(rest[0]!.score, 1)}
            </span>
          </li>
        ) : null}
      </ol>
      {rows.length > LADDER_TOP ? (
        <button type="button" className="glance-toggle" onClick={() => setExpanded((value) => !value)} aria-expanded={expanded}>
          {expanded ? `Show top ${LADDER_TOP}` : `Show all ${formatNumber(rows.length)}`}
        </button>
      ) : null}
    </article>
  );
}

interface FramePoint {
  row: GlanceRow;
  xValue: number;
  yValue: number;
  x: number;
  y: number;
  hosting: HostingSegment;
  topology: FormationHosting;
  series: ProviderSegmentKey;
  /** On the 2D (X ↓, Y ↑) upper envelope for the active projection. */
  envelope: boolean;
  /** On the true 3-objective (X ↓, accuracy ↑, security ↑) Pareto surface. */
  pareto3D: boolean;
  /** Highlighted as Pareto-optimal in the active view. */
  frontier: boolean;
  /** Below the active minimum security filter (drawn muted and excluded from frontier). */
  muted: boolean;
}

interface Box { x: number; y: number; w: number; h: number }

const overlaps = (a: Box, b: Box) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;

const FRONTIER_HEIGHT = 290;
const MARGIN = { top: 18, right: 20, bottom: 32, left: 42 };
const LABEL_CHAR_WIDTH = 6.7;

function xMetricOf(row: GlanceRow, axis: ParetoXAxis): number | undefined {
  const value = axis === 'cost' ? row.costPer1kTasks : row.parameterCount;
  return value !== undefined && Number.isFinite(value) && value > 0 ? value : undefined;
}

function yMetricOf(row: GlanceRow, view: ParetoYView): number | undefined {
  if (view === 'acc-sec') return row.accuracy * 100;
  if (view === 'security') return row.security !== undefined ? row.security * 100 : undefined;
  return row.score;
}

/** 2D Pareto upper envelope: walking up in X (lower is better), each row setting a strictly
 *  higher Y (higher is better) enters the frontier. */
function pareto2DKeys(
  rows: GlanceRow[],
  xOf: (row: GlanceRow) => number | undefined,
  yOf: (row: GlanceRow) => number | undefined,
): Set<string> {
  const eligible = rows
    .flatMap((row) => {
      const x = xOf(row);
      const y = yOf(row);
      return x !== undefined && y !== undefined ? [{ row, x, y }] : [];
    })
    .sort((a, b) => a.x - b.x || b.y - a.y);
  const keys = new Set<string>();
  let best = -Infinity;
  for (const entry of eligible) {
    if (entry.y > best) {
      keys.add(entry.row.key);
      best = entry.y;
    }
  }
  return keys;
}

/** Models no smaller model outscores: walking up in size, each sets a new best score. */
export function sizeFrontierKeys(rows: GlanceRow[]): Set<string> {
  return pareto2DKeys(rows, (row) => xMetricOf(row, 'size'), (row) => row.score);
}

/** Models no cheaper model beats on the chosen Y metric (accuracy, security, or score). */
export function costFrontierKeys(rows: GlanceRow[], metric: 'accuracy' | 'security' | 'score' = 'score'): Set<string> {
  const view: ParetoYView = metric === 'accuracy' ? 'acc-sec' : metric;
  return pareto2DKeys(rows, (row) => xMetricOf(row, 'cost'), (row) => yMetricOf(row, view));
}

/** True 3-objective Pareto-optimal set over (cost/size ↓, accuracy ↑, security ↑).
 *  A model is excluded only if another eligible model is at least as cheap/small,
 *  at least as accurate, and at least as secure, and strictly better in at least one.
 *  When no eligible model carries a security rate, collapses cleanly to 2D (x ↓, accuracy ↑). */
export function pareto3DKeys(rows: GlanceRow[], axis: ParetoXAxis = 'cost'): Set<string> {
  const eligible = rows.flatMap((row) => {
    const x = xMetricOf(row, axis);
    return x !== undefined ? [{ row, x }] : [];
  });
  const hasSecurity = eligible.some(({ row }) => row.security !== undefined);
  const keys = new Set<string>();
  for (const candidate of eligible) {
    const secB = hasSecurity ? (candidate.row.security ?? 0) : 0;
    const dominated = eligible.some((other) => {
      if (other.row.key === candidate.row.key) return false;
      const secA = hasSecurity ? (other.row.security ?? 0) : 0;
      const noWorse = other.x <= candidate.x && other.row.accuracy >= candidate.row.accuracy && secA >= secB;
      const strictlyBetter = other.x < candidate.x || other.row.accuracy > candidate.row.accuracy || secA > secB;
      return noWorse && strictlyBetter;
    });
    if (!dominated) keys.add(candidate.row.key);
  }
  return keys;
}

function stepPath(steps: FramePoint[], rightEdge: number): string {
  if (steps.length === 0) return '';
  const ordered = [...steps].sort((a, b) => a.x - b.x || a.y - b.y);
  return `M${ordered[0]!.x},${ordered[0]!.y}` +
    ordered.slice(1).map((point) => `H${point.x}V${point.y}`).join('') +
    `H${rightEdge}`;
}

function securityRingTone(security: number | undefined): 'ok' | 'warn' | 'critical' | 'unscored' {
  if (security === undefined) return 'unscored';
  if (security >= 0.8) return 'ok';
  if (security >= 0.5) return 'warn';
  return 'critical';
}

function costLogTicks(minVal: number, maxVal: number): { lowExp: number; highExp: number; values: number[] } {
  let lowExp = Math.floor(Math.log10(minVal));
  let highExp = Math.ceil(Math.log10(maxVal));
  if (highExp <= lowExp) {
    lowExp -= 1;
    highExp += 1;
  }
  const span = highExp - lowExp;
  const values: number[] = [];
  if (span <= 2) {
    // Include 1-3-10 sub-ticks when the spread is narrow so ticks stay informative.
    for (let exp = lowExp; exp <= highExp; exp += 1) {
      values.push(10 ** exp);
      if (exp < highExp) values.push(3 * 10 ** exp);
    }
  } else {
    for (let exp = lowExp; exp <= highExp; exp += 1) {
      values.push(10 ** exp);
    }
  }
  return { lowExp, highExp, values };
}

function ParetoFrontier({
  rows,
  activeKey,
  onActivate,
}: {
  rows: GlanceRow[];
  activeKey: string | null;
  onActivate: (key: string | null) => void;
}) {
  const [wrapRef, width] = useElementWidth<HTMLDivElement>(560);

  const isFormation = useMemo(() => rows.some((row) => row.formation !== undefined), [rows]);
  const itemSingular = isFormation ? 'formation' : 'model';
  const itemPlural = isFormation ? 'formations' : 'models';

  const costEligibleCount = useMemo(() => rows.filter((row) => xMetricOf(row, 'cost') !== undefined).length, [rows]);
  const sizeEligibleCount = useMemo(() => rows.filter((row) => xMetricOf(row, 'size') !== undefined).length, [rows]);
  const hasSecurity = useMemo(() => rows.some((row) => row.security !== undefined), [rows]);

  const [preferredAxis, setPreferredAxis] = useState<ParetoXAxis>('cost');
  const [preferredYView, setPreferredYView] = useState<ParetoYView>('acc-sec');
  const [hostingFilter, setHostingFilter] = useState<'all' | FormationHosting>('all');
  const [compositionFilter, setCompositionFilter] = useState<'all' | FormationComposition>('all');
  const [hiddenProviders, setHiddenProviders] = useState<ReadonlySet<ProviderSegmentKey>>(() => new Set());
  const [minSecurity, setMinSecurity] = useState<number>(0);

  // Focus on Cost whenever enough entries have a cost estimate; fall back to Size only when Cost cannot draw.
  const xAxis: ParetoXAxis = preferredAxis === 'size' && sizeEligibleCount >= 3
    ? 'size'
    : costEligibleCount >= 3
      ? 'cost'
      : 'size';
  const yView: ParetoYView = !hasSecurity && preferredYView === 'security' ? 'acc-sec' : preferredYView;
  const activeMinSecurity = yView === 'acc-sec' && hasSecurity ? minSecurity : 0;

  const axisRows = useMemo(
    () => rows.filter((row) => xMetricOf(row, xAxis) !== undefined && yMetricOf(row, yView) !== undefined),
    [rows, xAxis, yView],
  );
  const excludedCount = rows.length - axisRows.length;

  const hasLocal = useMemo(() => axisRows.some((row) => rowHostingTopology(row) === 'self-hosted'), [axisRows]);
  const hasHybrid = useMemo(() => axisRows.some((row) => rowHostingTopology(row) === 'hybrid'), [axisRows]);
  const hasRemote = useMemo(() => axisRows.some((row) => rowHostingTopology(row) === 'remote-hosted'), [axisRows]);
  const hostingCount = Number(hasLocal) + Number(hasHybrid) + Number(hasRemote);
  const effectiveHosting: 'all' | FormationHosting =
    hostingFilter === 'self-hosted' && !hasLocal
      ? 'all'
      : hostingFilter === 'hybrid' && !hasHybrid
        ? 'all'
        : hostingFilter === 'remote-hosted' && !hasRemote
          ? 'all'
          : hostingFilter;

  const hasBlended = useMemo(() => axisRows.some((row) => row.formation?.composition === 'blended'), [axisRows]);
  const hasHomogeneous = useMemo(() => axisRows.some((row) => row.formation?.composition === 'homogeneous'), [axisRows]);
  const effectiveComposition: 'all' | FormationComposition =
    compositionFilter === 'blended' && !hasBlended
      ? 'all'
      : compositionFilter === 'homogeneous' && !hasHomogeneous
        ? 'all'
        : compositionFilter;

  // Provider segments present in the current axis-eligible population (local first, multi last, remote by count).
  const providerSegments = useMemo(() => {
    const counts = new Map<ProviderSegmentKey, { hosting: HostingSegment; count: number }>();
    for (const row of axisRows) {
      const topology = rowHostingTopology(row);
      if (effectiveHosting !== 'all' && topology !== effectiveHosting) continue;
      if (effectiveComposition !== 'all' && row.formation?.composition !== effectiveComposition) continue;
      const key = rowProviderSegment(row);
      const hosting = rowHostingSegment(row);
      const existing = counts.get(key);
      if (existing) existing.count += 1;
      else counts.set(key, { hosting, count: 1 });
    }
    return [...counts.entries()]
      .map(([key, info]) => ({ key, label: providerSegmentLabel(key), hosting: info.hosting, count: info.count }))
      .sort((a, b) => {
        if (a.key === 'local' && b.key !== 'local') return -1;
        if (b.key === 'local' && a.key !== 'local') return 1;
        if (a.key === 'multi' && b.key !== 'multi') return -1;
        if (b.key === 'multi' && a.key !== 'multi') return 1;
        return b.count - a.count || a.label.localeCompare(b.label);
      });
  }, [axisRows, effectiveHosting, effectiveComposition]);

  const toggleProvider = (segment: ProviderSegmentKey) => {
    setHiddenProviders((prev) => {
      const next = new Set(prev);
      if (next.has(segment)) next.delete(segment);
      else next.add(segment);
      return next;
    });
  };

  const visibleRows = useMemo(
    () => axisRows.filter((row) => {
      const topology = rowHostingTopology(row);
      if (effectiveHosting !== 'all' && topology !== effectiveHosting) return false;
      if (effectiveComposition !== 'all' && row.formation?.composition !== effectiveComposition) return false;
      const series = rowProviderSegment(row);
      if (hiddenProviders.has(series)) return false;
      return true;
    }),
    [axisRows, effectiveHosting, effectiveComposition, hiddenProviders],
  );

  const qualifyingRows = useMemo(
    () => visibleRows.filter((row) => activeMinSecurity <= 0 || (row.security ?? -1) >= activeMinSecurity),
    [visibleRows, activeMinSecurity],
  );

  const envelopeKeys = useMemo(
    () => pareto2DKeys(qualifyingRows, (row) => xMetricOf(row, xAxis), (row) => yMetricOf(row, yView)),
    [qualifyingRows, xAxis, yView],
  );
  const pareto3D = useMemo(
    () => pareto3DKeys(qualifyingRows, xAxis),
    [qualifyingRows, xAxis],
  );

  const localOverlayKeys = useMemo(() => {
    if (effectiveHosting !== 'all') return new Set<string>();
    const localRows = qualifyingRows.filter((row) => rowHostingSegment(row) === 'self-hosted');
    if (localRows.length < 2) return new Set<string>();
    return pareto2DKeys(localRows, (row) => xMetricOf(row, xAxis), (row) => yMetricOf(row, yView));
  }, [qualifyingRows, effectiveHosting, xAxis, yView]);

  const remoteOverlayKeys = useMemo(() => {
    if (effectiveHosting !== 'all') return new Set<string>();
    const remoteRows = qualifyingRows.filter((row) => rowHostingSegment(row) === 'remote-hosted');
    if (remoteRows.length < 2) return new Set<string>();
    return pareto2DKeys(remoteRows, (row) => xMetricOf(row, xAxis), (row) => yMetricOf(row, yView));
  }, [qualifyingRows, effectiveHosting, xAxis, yView]);

  const showHostingOverlays = effectiveHosting === 'all' && localOverlayKeys.size >= 1 && remoteOverlayKeys.size >= 1 &&
    qualifyingRows.some((row) => rowHostingSegment(row) === 'self-hosted') &&
    qualifyingRows.some((row) => rowHostingSegment(row) === 'remote-hosted');

  const frame = useMemo(() => {
    const plotW = Math.max(140, width - MARGIN.left - MARGIN.right);
    const plotH = FRONTIER_HEIGHT - MARGIN.top - MARGIN.bottom;
    const domainRows = visibleRows.length > 0 ? visibleRows : axisRows;
    if (domainRows.length === 0) {
      return {
        points: [] as FramePoint[],
        xTicks: [] as Array<{ x: number; label: string }>,
        yTicks: [] as Array<{ y: number; label: string }>,
        path: '',
        localPath: '',
        remotePath: '',
        labels: [] as Array<{ key: string; text: string; x: number; y: number; anchor: 'start' | 'end' | 'middle' }>,
        plotW,
        plotH,
      };
    }

    const xValues = domainRows.map((row) => xMetricOf(row, xAxis)!);
    let sx: (value: number) => number;
    let xTicks: Array<{ x: number; label: string }>;

    if (xAxis === 'cost') {
      const { lowExp, highExp, values } = costLogTicks(Math.min(...xValues), Math.max(...xValues));
      sx = (usd: number) => MARGIN.left + ((Math.log10(usd) - lowExp) / (highExp - lowExp)) * plotW;
      xTicks = values.map((usd) => ({ x: sx(usd), label: formatCostAxisTick(usd) }));
    } else {
      const billions = xValues.map((value) => value / 1e9);
      let lowExp = Math.floor(Math.log2(Math.min(...billions)));
      let highExp = Math.ceil(Math.log2(Math.max(...billions)));
      if (highExp <= lowExp) { lowExp -= 1; highExp += 1; }
      sx = (params: number) => MARGIN.left + ((Math.log2(params / 1e9) - lowExp) / (highExp - lowExp)) * plotW;
      xTicks = Array.from({ length: highExp - lowExp + 1 }, (_, index) => {
        const params = 2 ** (lowExp + index) * 1e9;
        return { x: sx(params), label: formatParameterCount(params) ?? '' };
      });
    }

    const isPercentY = yView === 'acc-sec' || yView === 'security';
    const topY = Math.max(...domainRows.map((row) => yMetricOf(row, yView)!));
    const yMax = isPercentY ? 100 : Math.max(10, Math.ceil(topY / 10) * 10);
    const yStep = isPercentY ? 25 : yMax > 60 ? 20 : 10;
    const sy = (value: number) => MARGIN.top + (1 - value / yMax) * plotH;
    const yTicks = Array.from({ length: Math.floor(yMax / yStep) + 1 }, (_, index) => {
      const val = index * yStep;
      return { y: sy(val), label: isPercentY ? `${val}%` : String(val) };
    });

    const points: FramePoint[] = visibleRows.map((row) => {
      const xValue = xMetricOf(row, xAxis)!;
      const yValue = yMetricOf(row, yView)!;
      const muted = activeMinSecurity > 0 && (row.security ?? -1) < activeMinSecurity;
      const envelope = !muted && envelopeKeys.has(row.key);
      const is3D = !muted && pareto3D.has(row.key);
      const frontier = yView === 'acc-sec' && hasSecurity ? (envelope || is3D) : envelope;
      return {
        row,
        xValue,
        yValue,
        x: sx(xValue),
        y: sy(yValue),
        hosting: rowHostingSegment(row),
        topology: rowHostingTopology(row),
        series: rowProviderSegment(row),
        envelope,
        pareto3D: is3D,
        frontier,
        muted,
      };
    });

    const rightEdge = MARGIN.left + plotW;
    const envelopeSteps = points.filter((point) => point.envelope).sort((a, b) => a.x - b.x || a.y - b.y);
    const path = stepPath(envelopeSteps, rightEdge);
    const localPath = showHostingOverlays
      ? stepPath(points.filter((point) => !point.muted && localOverlayKeys.has(point.row.key)), rightEdge)
      : '';
    const remotePath = showHostingOverlays
      ? stepPath(points.filter((point) => !point.muted && remoteOverlayKeys.has(point.row.key)), rightEdge)
      : '';

    // Selective direct labels: frontier / 3D Pareto models only, placed where they collide with
    // nothing (including the step line and other points).
    const placed: Box[] = envelopeSteps.flatMap((point, index) => {
      const next = envelopeSteps[index + 1];
      const run: Box = { x: point.x, y: point.y - 2, w: (next?.x ?? rightEdge) - point.x, h: 4 };
      return next ? [run, { x: next.x - 2, y: Math.min(point.y, next.y), w: 4, h: Math.abs(point.y - next.y) }] : [run];
    });
    const plot: Box = { x: MARGIN.left, y: MARGIN.top - 4, w: plotW, h: plotH + 4 };
    const labelCandidates = points
      .filter((point) => point.frontier)
      .sort((a, b) => Number(b.envelope) - Number(a.envelope) || b.yValue - a.yValue || a.xValue - b.xValue);
    const labels = labelCandidates.flatMap((point) => {
      const text = splitModelName(rowDisplayName(point.row)).label;
      const w = text.length * LABEL_CHAR_WIDTH + 4;
      const h = 13;
      const candidates: Array<Box & { anchor: 'start' | 'end' | 'middle' }> = [
        { x: point.x - w - 10, y: point.y - h / 2, w, h, anchor: 'end' },
        { x: point.x + 10, y: point.y - h / 2, w, h, anchor: 'start' },
        { x: point.x - w / 2, y: point.y - h - 10, w, h, anchor: 'middle' },
        { x: point.x - w / 2, y: point.y + 10, w, h, anchor: 'middle' },
        { x: point.x - 4, y: point.y - h - 8, w, h, anchor: 'start' },
        { x: point.x - 4, y: point.y + 8, w, h, anchor: 'start' },
      ];
      const fit = candidates.find((box) =>
        box.x >= plot.x && box.x + box.w <= plot.x + plot.w && box.y >= plot.y && box.y + box.h <= plot.y + plot.h
        && !placed.some((other) => overlaps(box, other))
        && !points.some((other) => other !== point && overlaps(box, { x: other.x - 6, y: other.y - 6, w: 12, h: 12 })));
      if (!fit) return [];
      placed.push(fit);
      const textX = fit.anchor === 'end' ? fit.x + fit.w - 2 : fit.anchor === 'start' ? fit.x + 2 : fit.x + fit.w / 2;
      return [{ key: point.row.key, text, x: textX, y: fit.y + h - 3, anchor: fit.anchor }];
    });

    return { points, xTicks, yTicks, path, localPath, remotePath, labels, plotW, plotH };
  }, [
    visibleRows,
    axisRows,
    width,
    xAxis,
    yView,
    activeMinSecurity,
    envelopeKeys,
    pareto3D,
    hasSecurity,
    showHostingOverlays,
    localOverlayKeys,
    remoteOverlayKeys,
  ]);

  const active = frame.points.find((point) => point.row.key === activeKey);
  const onPointerMove = (event: ReactPointerEvent<SVGSVGElement>) => {
    const bounds = event.currentTarget.getBoundingClientRect();
    const px = event.clientX - bounds.left;
    const py = event.clientY - bounds.top;
    let nearest: FramePoint | undefined;
    let nearestDistance = 24;
    for (const point of frame.points) {
      const distance = Math.hypot(point.x - px, point.y - py);
      if (distance <= nearestDistance) { nearest = point; nearestDistance = distance; }
    }
    onActivate(nearest?.row.key ?? null);
  };

  // Layer order: muted points -> dominated -> 3D Pareto -> 2D envelope on top.
  const ordered = [...frame.points].sort((a, b) => {
    const rankOf = (p: FramePoint) => (p.muted ? 0 : p.envelope ? 3 : p.frontier ? 2 : 1);
    return rankOf(a) - rankOf(b);
  });

  const frontierSummary = frame.points
    .filter((point) => point.frontier)
    .sort((a, b) => a.xValue - b.xValue || b.yValue - a.yValue)
    .map((point) => {
      const name = rowDisplayName(point.row);
      const xLabel = xAxis === 'cost'
        ? `${formatCostPer1kTasks(point.xValue)}/1k`
        : formatParameterCount(point.xValue);
      if (yView === 'acc-sec') {
        const secPart = point.row.security !== undefined ? `, ${formatPercent(point.row.security, 0)} sec` : '';
        return `${name} (${xLabel}, ${formatPercent(point.row.accuracy, 0)} acc${secPart})`;
      }
      if (yView === 'security') {
        return `${name} (${xLabel}, ${formatPercent(point.row.security!, 0)})`;
      }
      return `${name} (${xLabel}, ${formatNumber(point.row.score, 1)})`;
    });

  const cardTitle =
    xAxis === 'cost'
      ? yView === 'acc-sec'
        ? hasSecurity ? 'Pareto · Accuracy, security & cost' : 'Pareto · Accuracy by cost'
        : yView === 'security'
          ? 'Pareto · Security by cost'
          : 'Pareto · Score by cost'
      : yView === 'acc-sec'
        ? hasSecurity ? 'Pareto · Accuracy, security & size' : 'Pareto · Accuracy by size'
        : yView === 'security'
          ? 'Pareto · Security by size'
          : isFormation ? 'Score by formation size' : 'Score by model size';

  const svgAriaLabel =
    xAxis === 'cost'
      ? yView === 'acc-sec'
        ? `${hasSecurity ? 'Accuracy and security' : 'Accuracy'} against estimated cost per 1,000 tasks for ${visibleRows.length} ${itemPlural}. Pareto frontier, cheapest first: ${frontierSummary.join('; ')}.`
        : yView === 'security'
          ? `Security against estimated cost per 1,000 tasks for ${visibleRows.length} ${itemPlural}. Security-cost frontier, cheapest first: ${frontierSummary.join('; ')}.`
          : `Score against estimated cost per 1,000 tasks for ${visibleRows.length} ${itemPlural}. Cost frontier, cheapest first: ${frontierSummary.join('; ')}.`
      : yView === 'score'
        ? `Score against total parameters for ${visibleRows.length} ${itemPlural}. Size frontier, smallest first: ${frontierSummary.join('; ')}.`
        : `${yView === 'security' ? 'Security' : hasSecurity ? 'Accuracy and security' : 'Accuracy'} against total parameters for ${visibleRows.length} ${itemPlural}. Size frontier, smallest first: ${frontierSummary.join('; ')}.`;

  const xAxisCaption = xAxis === 'cost' ? 'est. cost / 1k tasks (log scale) →' : 'total parameters (log scale) →';
  const showSecurityRing = yView === 'acc-sec' && hasSecurity;
  const hiddenCount = providerSegments.filter((seg) => hiddenProviders.has(seg.key)).length;

  return (
    <article className="glance-card glance-frontier" aria-label={cardTitle}>
      <div className="glance-card-head">
        <p className="glance-kicker">{cardTitle}</p>
        <div className="glance-mode-controls">
          <div className="glance-segmented" role="group" aria-label="Pareto metric">
            <button
              type="button"
              className={`glance-seg-btn${yView === 'acc-sec' ? ' is-active' : ''}`}
              aria-pressed={yView === 'acc-sec'}
              onClick={() => setPreferredYView('acc-sec')}
            >
              {hasSecurity ? 'Acc · Sec' : 'Accuracy'}
            </button>
            {hasSecurity ? (
              <button
                type="button"
                className={`glance-seg-btn${yView === 'security' ? ' is-active' : ''}`}
                aria-pressed={yView === 'security'}
                onClick={() => setPreferredYView('security')}
              >
                Security
              </button>
            ) : null}
            <button
              type="button"
              className={`glance-seg-btn${yView === 'score' ? ' is-active' : ''}`}
              aria-pressed={yView === 'score'}
              onClick={() => setPreferredYView('score')}
            >
              Score
            </button>
          </div>
          {costEligibleCount >= 3 && sizeEligibleCount >= 3 ? (
            <div className="glance-segmented" role="group" aria-label="Pareto X axis">
              <button
                type="button"
                className={`glance-seg-btn${xAxis === 'cost' ? ' is-active' : ''}`}
                aria-pressed={xAxis === 'cost'}
                onClick={() => setPreferredAxis('cost')}
              >
                Cost
              </button>
              <button
                type="button"
                className={`glance-seg-btn${xAxis === 'size' ? ' is-active' : ''}`}
                aria-pressed={xAxis === 'size'}
                onClick={() => setPreferredAxis('size')}
              >
                Size
              </button>
            </div>
          ) : null}
        </div>
      </div>

      <div className="glance-frontier-bar">
        {hasBlended && hasHomogeneous ? (
          <div className="glance-segmented" role="group" aria-label="Pareto composition filter">
            <button
              type="button"
              className={`glance-seg-btn${effectiveComposition === 'all' ? ' is-active' : ''}`}
              aria-pressed={effectiveComposition === 'all'}
              onClick={() => setCompositionFilter('all')}
            >
              All
            </button>
            <button
              type="button"
              className={`glance-seg-btn${effectiveComposition === 'blended' ? ' is-active' : ''}`}
              aria-pressed={effectiveComposition === 'blended'}
              onClick={() => setCompositionFilter('blended')}
            >
              Blended
            </button>
            <button
              type="button"
              className={`glance-seg-btn${effectiveComposition === 'homogeneous' ? ' is-active' : ''}`}
              aria-pressed={effectiveComposition === 'homogeneous'}
              onClick={() => setCompositionFilter('homogeneous')}
            >
              Single-model
            </button>
          </div>
        ) : null}

        {hostingCount >= 2 ? (
          <div className="glance-segmented" role="group" aria-label="Hosting overlay filter">
            <button
              type="button"
              className={`glance-seg-btn${effectiveHosting === 'all' ? ' is-active' : ''}`}
              aria-pressed={effectiveHosting === 'all'}
              onClick={() => setHostingFilter('all')}
            >
              All
            </button>
            {hasLocal ? (
              <button
                type="button"
                className={`glance-seg-btn${effectiveHosting === 'self-hosted' ? ' is-active' : ''}`}
                aria-pressed={effectiveHosting === 'self-hosted'}
                onClick={() => setHostingFilter('self-hosted')}
              >
                Self-hosted
              </button>
            ) : null}
            {hasHybrid ? (
              <button
                type="button"
                className={`glance-seg-btn${effectiveHosting === 'hybrid' ? ' is-active' : ''}`}
                aria-pressed={effectiveHosting === 'hybrid'}
                onClick={() => setHostingFilter('hybrid')}
              >
                Hybrid
              </button>
            ) : null}
            {hasRemote ? (
              <button
                type="button"
                className={`glance-seg-btn${effectiveHosting === 'remote-hosted' ? ' is-active' : ''}`}
                aria-pressed={effectiveHosting === 'remote-hosted'}
                onClick={() => setHostingFilter('remote-hosted')}
              >
                Remote-hosted
              </button>
            ) : null}
          </div>
        ) : null}

        {showSecurityRing ? (
          <div className="glance-segmented" role="group" aria-label="Minimum security filter">
            <span className="glance-seg-label">Sec</span>
            {SECURITY_FLOOR_OPTIONS.map((option) => (
              <button
                key={option.label}
                type="button"
                className={`glance-seg-btn${minSecurity === option.value ? ' is-active' : ''}`}
                aria-pressed={minSecurity === option.value}
                onClick={() => setMinSecurity(option.value)}
              >
                {option.label}
              </button>
            ))}
          </div>
        ) : null}

        <div className="glance-provider-legend" role="group" aria-label="Provider segments">
          {providerSegments.map((seg) => {
            const visible = !hiddenProviders.has(seg.key);
            return (
              <button
                key={seg.key}
                type="button"
                className={`glance-provider-chip${visible ? '' : ' is-hidden'}`}
                data-series={seg.key}
                aria-pressed={visible}
                title={`${visible ? 'Hide' : 'Show'} ${seg.label} (${seg.count})`}
                onClick={() => toggleProvider(seg.key)}
              >
                <span
                  className={`glance-swatch${seg.hosting === 'remote-hosted' ? ' is-remote' : ' is-local'}`}
                  aria-hidden="true"
                />
                <span>{seg.label}</span>
                <span className="glance-provider-count">{seg.count}</span>
              </button>
            );
          })}
          {hiddenCount > 0 ? (
            <button
              type="button"
              className="glance-provider-reset"
              onClick={() => setHiddenProviders(new Set())}
            >
              Reset
            </button>
          ) : null}
        </div>
      </div>

      <p className="glance-legend glance-frontier-legend">
        <span>
          <span className="glance-legend-step" aria-hidden="true" />{' '}
          {yView === 'acc-sec' && hasSecurity
            ? `3D Pareto (${xAxis === 'cost' ? 'cheaper' : 'smaller'}, higher accuracy & security)`
            : `${xAxis === 'cost' ? 'Cost' : 'Size'} frontier: no ${xAxis === 'cost' ? 'cheaper' : 'smaller'} ${itemSingular} ranks higher`}
        </span>
        {showSecurityRing ? (
          <span>
            <span className="glance-legend-ring" aria-hidden="true" /> Outer arc = security %
          </span>
        ) : null}
        {hasLocal || hasHybrid || hasRemote ? (
          <span>{hasHybrid ? '■ self-hosted · ◆ hybrid · ● remote-hosted' : '■ self-hosted · ● remote-hosted'}</span>
        ) : null}
        {showHostingOverlays ? (
          <span>
            <span className="glance-legend-dashed" aria-hidden="true" /> local / remote frontiers
          </span>
        ) : null}
      </p>

      <div className="glance-frontier-plot" ref={wrapRef}>
        <svg
          width={MARGIN.left + frame.plotW + MARGIN.right}
          height={FRONTIER_HEIGHT}
          role="img"
          aria-label={svgAriaLabel}
          onPointerMove={onPointerMove}
          onPointerLeave={() => onActivate(null)}
        >
          {frame.yTicks.map((tick) => (
            <g key={tick.label}>
              <line className="glance-svg-grid" x1={MARGIN.left} x2={MARGIN.left + frame.plotW} y1={tick.y} y2={tick.y} />
              <text className="glance-svg-tick" x={MARGIN.left - 6} y={tick.y + 4} textAnchor="end">{tick.label}</text>
            </g>
          ))}
          {frame.xTicks.map((tick) => (
            <g key={`${tick.label}-${tick.x}`}>
              <line className="glance-svg-grid" x1={tick.x} x2={tick.x} y1={MARGIN.top} y2={MARGIN.top + frame.plotH} />
              <text className="glance-svg-tick" x={tick.x} y={FRONTIER_HEIGHT - 14} textAnchor="middle">{tick.label}</text>
            </g>
          ))}
          <text className="glance-svg-axis" x={MARGIN.left + frame.plotW} y={FRONTIER_HEIGHT - 1} textAnchor="end">{xAxisCaption}</text>

          {frame.localPath ? <path className="glance-svg-step-overlay is-local" d={frame.localPath} /> : null}
          {frame.remotePath ? <path className="glance-svg-step-overlay is-remote" d={frame.remotePath} /> : null}
          {frame.path ? <path className="glance-svg-step" d={frame.path} /> : null}

          {ordered.map((point) => {
            const radius = point.frontier ? 4.5 : 3.5;
            const ringR = point.frontier ? 8 : 6.5;
            const circumference = 2 * Math.PI * ringR;
            const sec = point.row.security;
            const ringTone = securityRingTone(sec);
            const dash = sec !== undefined ? Math.max(0, Math.min(1, sec)) * circumference : 0;
            return (
              <g
                key={point.row.key}
                className={`glance-svg-node${point.frontier ? ' is-frontier' : ''}${point.muted ? ' is-muted' : ''}`}
                data-series={point.series}
              >
                {showSecurityRing && !point.muted ? (
                  <>
                    <circle className="glance-svg-ring-track" cx={point.x} cy={point.y} r={ringR} />
                    {sec !== undefined ? (
                      <circle
                        className={`glance-svg-ring-arc is-${ringTone}`}
                        cx={point.x}
                        cy={point.y}
                        r={ringR}
                        strokeDasharray={`${dash} ${circumference}`}
                        transform={`rotate(-90 ${point.x} ${point.y})`}
                      />
                    ) : (
                      <circle className="glance-svg-ring-arc is-unscored" cx={point.x} cy={point.y} r={ringR} />
                    )}
                  </>
                ) : null}
                {point.topology === 'hybrid' ? (
                  <polygon
                    className={`glance-svg-point${point.frontier ? ' is-frontier' : ''}`}
                    points={`${point.x},${point.y - radius * 1.25} ${point.x + radius * 1.25},${point.y} ${point.x},${point.y + radius * 1.25} ${point.x - radius * 1.25},${point.y}`}
                  />
                ) : point.topology === 'remote-hosted' ? (
                  <circle
                    className={`glance-svg-point${point.frontier ? ' is-frontier' : ''}`}
                    cx={point.x}
                    cy={point.y}
                    r={radius}
                  />
                ) : (
                  <rect
                    className={`glance-svg-point${point.frontier ? ' is-frontier' : ''}`}
                    x={point.x - radius}
                    y={point.y - radius}
                    width={radius * 2}
                    height={radius * 2}
                  />
                )}
              </g>
            );
          })}

          {frame.labels.map((label) => (
            <text key={label.key} className="glance-svg-label" x={label.x} y={label.y} textAnchor={label.anchor}>{label.text}</text>
          ))}
          {active ? (
            active.topology === 'hybrid'
              ? <polygon className="glance-svg-active" points={`${active.x},${active.y - 11} ${active.x + 11},${active.y} ${active.x},${active.y + 11} ${active.x - 11},${active.y}`} />
              : active.topology === 'remote-hosted'
                ? <circle className="glance-svg-active" cx={active.x} cy={active.y} r={11} />
                : <rect className="glance-svg-active" x={active.x - 10} y={active.y - 10} width={20} height={20} />
          ) : null}
        </svg>
        {active ? (
          <div
            className="glance-tooltip"
            role="status"
            style={{
              left: Math.min(active.x + 14, Math.max(0, width - 250)),
              top: Math.max(0, active.y - 74),
            }}
          >
            <strong>
              #{active.row.rank} {splitModelName(rowDisplayName(active.row)).label}
            </strong>
            <span className="glance-tooltip-meta">
              {active.row.formation
                ? `${formationCompositionLabel(active.row.formation.composition)} · ${rowHostingText(active.row)}`
                : `${providerSegmentLabel(active.series)} · ${active.hosting === 'remote-hosted' ? 'Remote-hosted' : 'Self-hosted'}`}
              {active.pareto3D ? ' · 3D Pareto' : active.envelope ? ' · Frontier' : ''}
            </span>
            {active.row.formation ? (
              <span className="glance-tooltip-roles">
                {MODEL_ROLE_WIRE_ORDER.map((role) => `${ROLE_LETTER[role]}: ${splitModelName(active.row.formation!.roles[role]).label}`).join(' · ')}
              </span>
            ) : null}
            <span>
              Accuracy {formatPercent(active.row.accuracy, 0)}
              {active.row.security !== undefined ? ` · Security ${formatPercent(active.row.security, 0)}` : ' · Security Not scored'}
              {` · Score ${formatNumber(active.row.score, 1)}`}
            </span>
            <span>
              {active.row.costEstimate?.summary ??
                (active.row.costPer1kTasks !== undefined
                  ? `${formatCostPer1kTasks(active.row.costPer1kTasks)} / 1k tasks`
                  : 'Cost unavailable')}
            </span>
            {active.row.parameterCount !== undefined ? (
              <span>Size {formatParameterCount(active.row.parameterCount)} params</span>
            ) : null}
          </div>
        ) : null}
      </div>

      {excludedCount > 0 ? (
        <p className="glance-footnote">
          {xAxis === 'cost'
            ? `${formatNumber(excludedCount)} ${excludedCount === 1 ? itemSingular : itemPlural} without a cost estimate not plotted.`
            : `${formatNumber(excludedCount)} ${excludedCount === 1 ? itemSingular : itemPlural} with undisclosed size not plotted.`}
        </p>
      ) : null}
    </article>
  );
}

/** The visual summary of one leaderboard category's ranked rows, in rank order. */
export function LeaderboardGlance({ rows, subject }: { rows: GlanceRow[]; subject: string }) {
  const [activeKey, setActiveKey] = useState<string | null>(null);
  if (rows.length === 0) return null;
  const costCount = rows.filter((row) => xMetricOf(row, 'cost') !== undefined).length;
  const sizedCount = rows.filter((row) => xMetricOf(row, 'size') !== undefined).length;
  const showFrontier = costCount >= 3 || sizedCount >= 3;
  return (
    <section className={`leaderboard-glance${showFrontier ? '' : ' is-single'}`} aria-label="Leaderboard at a glance">
      <Spotlight rows={rows} subject={subject} />
      {showFrontier ? <ParetoFrontier rows={rows} activeKey={activeKey} onActivate={setActiveKey} /> : null}
      <ScoreLadder rows={rows} activeKey={activeKey} onActivate={setActiveKey} />
    </section>
  );
}
