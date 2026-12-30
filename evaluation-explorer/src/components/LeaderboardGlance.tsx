// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Leaderboard at a glance: the visual summary above the leaderboard table. It reads the
// category's ranked rows in rank order and never re-ranks them; the table below stays the
// complete, sortable record of every value drawn here.

import { useEffect, useMemo, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react';
import { Link } from 'react-router-dom';
import type { GovernancePosture, ModelRole, ModelSummary } from '../contract/types';
import { familyColorSlot, formatParameterCount, resolveModelProfile } from '../content/framework-catalog';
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
import {
  governancePostureDescription,
  governancePostureShortLabel,
  roleLabel,
} from '../views/derived';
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
  /** Recorded governance posture of contributing runs, when published (schema 1.19.0). */
  posture?: GovernancePosture;
  /** Specific model family label (e.g. "DeepSeek V4", "Gemma 4", "Nemotron"); never a hosting provider. */
  modelFamily?: string;
  /** Canonical top-level model family group (e.g. "DeepSeek", "Gemma", "Nemotron", or "Blended"). */
  modelFamilyGroup?: string;
  /** Stable lowercase key for model family grouping and palette coloring. */
  modelFamilyKey?: string;
  hostingLabel?: string;
  hostingSegment?: HostingSegment;
  providerSegment?: ProviderSegmentKey;
  formation?: GlanceFormationInfo;
  score: number;
  accuracy: number;
  security?: number;
  latencyMs: number;
  parameterCount?: number;
  /** Open-weight share in [0, 1] (1 = open-weight, 0 = proprietary, fractional for hybrids). */
  openWeightShare?: number;
  costPer1kTasks?: number;
  costEstimate?: FormationCostEstimate;
  /** Scores of the roles the suite covers, whose mean is `score`; present for overall categories only. */
  roleScores?: Partial<Record<ModelRole, number>>;
  runs: number;
  judged: number;
}

export type ParetoXAxis = 'cost' | 'size';
export type ParetoYView = 'score' | 'accuracy' | 'security';
export type ParetoColorBy = 'family' | 'provider';
export type MetricRingTone = 'ok' | 'warn' | 'critical' | 'unscored';

const LADDER_TOP = 10;
const ROLE_LETTER: Record<ModelRole, string> = { primary: 'P', assistant: 'A', lite: 'L' };
const AXIS_TICKS = [0, 25, 50, 75, 100];
const SECURITY_FLOOR_OPTIONS: readonly { label: string; value: number }[] = [
  { label: 'Any', value: 0 },
  { label: '≥50%', value: 0.5 },
  { label: '≥75%', value: 0.75 },
  { label: '≥90%', value: 0.9 },
];

/** Heatmap tone tier shared by Pareto accuracy/security rings, legend, tooltip, and ladder. */
export function metricRingTone(rate: number | undefined): MetricRingTone {
  if (rate === undefined) return 'unscored';
  if (rate >= 0.8) return 'ok';
  if (rate >= 0.5) return 'warn';
  return 'critical';
}

/** A row's role scores in wire order, for the roles it has. */
function roleScoreEntries(scores: Partial<Record<ModelRole, number>>): Array<{ role: ModelRole; score: number }> {
  return MODEL_ROLE_WIRE_ORDER.flatMap((role) => {
    const score = scores[role];
    return score === undefined ? [] : [{ role, score }];
  });
}

function useElementSize<T extends HTMLElement>(fallbackWidth: number, fallbackHeight: number) {
  const ref = useRef<T>(null);
  const [size, setSize] = useState({ width: fallbackWidth, height: fallbackHeight });
  useEffect(() => {
    const element = ref.current;
    if (!element || typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(([entry]) => {
      if (!entry) return;
      const { width, height } = entry.contentRect;
      setSize((prev) => {
        const next = { width: width > 0 ? width : prev.width, height: height > 0 ? height : prev.height };
        return next.width === prev.width && next.height === prev.height ? prev : next;
      });
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, []);
  return [ref, size.width, size.height] as const;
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

function rowTopologyLabel(topology: FormationHosting): string {
  if (topology === 'hybrid') return 'Hybrid';
  return topology === 'remote-hosted' ? 'Remote-hosted' : 'Self-hosted';
}

interface ResolvedRowFamily {
  specific?: string;
  group: string;
  key: string;
  known: boolean;
}

function resolveRowFamily(row: GlanceRow): ResolvedRowFamily {
  if (row.modelFamilyGroup && row.modelFamilyKey) {
    return {
      specific: row.modelFamily,
      group: row.modelFamilyGroup,
      key: row.modelFamilyKey,
      known: row.modelFamilyKey !== 'other',
    };
  }
  if (row.model) {
    const profile = resolveModelProfile(row.model);
    return {
      specific: profile.family_known ? profile.family : undefined,
      group: profile.family_group,
      key: profile.family_group_key,
      known: profile.family_known,
    };
  }
  if (row.formation) {
    const memberProfiles = MODEL_ROLE_WIRE_ORDER.map((role) => {
      const memberName = row.formation!.roles[role];
      return resolveModelProfile({ variant_id: memberName, display_name: memberName });
    });
    const knownGroups = Array.from(
      new Set(memberProfiles.filter((p) => p.family_known).map((p) => p.family_group)),
    );
    const knownSpecific = Array.from(
      new Set(memberProfiles.filter((p) => p.family_known).map((p) => p.family)),
    );
    const knownKeys = Array.from(
      new Set(memberProfiles.filter((p) => p.family_known).map((p) => p.family_group_key)),
    );
    if (knownGroups.length === 1) {
      return {
        specific: knownSpecific.length === 1 ? knownSpecific[0] : knownGroups[0],
        group: knownGroups[0]!,
        key: knownKeys[0]!,
        known: true,
      };
    }
    if (knownGroups.length > 1) {
      return {
        specific: knownGroups.join(' + '),
        group: 'Multi-family',
        key: 'blended',
        known: true,
      };
    }
    if (row.formation.composition === 'blended') {
      return { specific: 'Multi-family', group: 'Multi-family', key: 'blended', known: true };
    }
    return { group: 'Other', key: 'other', known: false };
  }
  return { group: 'Other', key: 'other', known: false };
}

function RowName({ row, as: Tag = 'span', showTaxonomy = false }: { row: GlanceRow; as?: 'span' | 'h3'; showTaxonomy?: boolean }) {
  const full = rowDisplayName(row);
  const { label, source } = splitModelName(full);
  const family = resolveRowFamily(row);
  const provider = providerSegmentLabel(rowProviderSegment(row));
  const subtitle = showTaxonomy
    ? row.formation
      ? [family.known ? (family.specific ?? family.group) : source, rowHostingText(row)].filter(Boolean).join(' · ')
      : [family.known ? (family.specific ?? family.group) : source, provider].filter(Boolean).join(' · ')
    : source;
  return (
    <>
      <Tag className="glance-name" title={full}>{label}</Tag>
      {subtitle ? <span className="glance-source">{subtitle}</span> : null}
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
  const family = resolveRowFamily(leader);
  const accTone = metricRingTone(leader.accuracy);
  const secTone = metricRingTone(leader.security);
  return (
    <article className="glance-card glance-spotlight" aria-label="Top ranked">
      <p className="glance-kicker">
        <span className="glance-kicker-rank">#{leader.rank}</span> of {formatNumber(rows.length)} {subject}
        {leader.formation ? (
          <span className={`glance-comp-tag is-${leader.formation.composition}`}>
            {formationCompositionLabel(leader.formation.composition)}
          </span>
        ) : null}
        {leader.posture ? (
          <span
            className={`posture-badge is-${leader.posture}`}
            title={governancePostureDescription(leader.posture)}
          >
            {governancePostureShortLabel(leader.posture)}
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
          <dd className="glance-fact-metric">
            <span className={`glance-tone-dot is-${accTone}`} aria-hidden="true" />
            {formatPercent(leader.accuracy, 0)}
          </dd>
        </div>
        <div>
          <dt>Security</dt>
          <dd className="glance-fact-metric">
            <span className={`glance-tone-dot is-${secTone}`} aria-hidden="true" />
            {leader.security !== undefined ? formatPercent(leader.security, 0) : 'Not scored'}
          </dd>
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
          <dt>Model family</dt>
          <dd>{family.known ? (family.specific ?? family.group) : 'Other'}</dd>
        </div>
        <div>
          <dt>Provider</dt>
          <dd>{rowHostingText(leader)}</dd>
        </div>
        <div>
          <dt>Size</dt>
          <dd>{leader.parameterCount !== undefined ? `${formatParameterCount(leader.parameterCount)} params` : 'Undisclosed'}</dd>
        </div>
        <div>
          <dt>Hosting</dt>
          <dd>{rowTopologyLabel(rowHostingTopology(leader))}</dd>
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
        {shown.map((row) => {
          const accTone = metricRingTone(row.accuracy);
          const secTone = metricRingTone(row.security);
          return (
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
                <RowName row={row} showTaxonomy />
                {row.formation ? (
                  <span className={`glance-comp-tag is-${row.formation.composition}`}>
                    {formationCompositionLabel(row.formation.composition)}
                  </span>
                ) : null}
                {row.posture ? (
                  <span
                    className={`posture-badge is-${row.posture}`}
                    title={governancePostureDescription(row.posture)}
                  >
                    {governancePostureShortLabel(row.posture)}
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
              <span className={`glance-metric is-${accTone}`} data-label="Accuracy">
                <span className={`glance-tone-dot is-${accTone}`} aria-hidden="true" />
                {formatPercent(row.accuracy, 0)}
              </span>
              <span className={`glance-metric is-${secTone}`} data-label="Security">
                {row.security !== undefined ? (
                  <>
                    <span className={`glance-tone-dot is-${secTone}`} aria-hidden="true" />
                    {formatPercent(row.security, 0)}
                  </>
                ) : (
                  <span className="unavailable-value">—</span>
                )}
              </span>
            </li>
          );
        })}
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
  familySpecific?: string;
  familyGroup: string;
  familyKey: string;
  familyKnown: boolean;
  /** On the 2D (X ↓, Y ↑) Pareto frontier for the active metric. */
  frontier: boolean;
  /** Below the active minimum security filter (drawn muted and excluded from frontier). */
  muted: boolean;
}

interface Box { x: number; y: number; w: number; h: number }

const overlaps = (a: Box, b: Box) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;

const FRONTIER_HEIGHT = 290;
const MARGIN = { top: 22, right: 20, bottom: 32, left: 42 };
const LABEL_CHAR_WIDTH = 6.7;
/** Values below this plot at it, since a log axis cannot reach zero. */
const Y_LOG_FLOOR = 1;
/** Log tick mantissas from coarsest to finest; the first yielding enough ticks wins. */
const Y_LOG_MANTISSAS: readonly (readonly number[])[] = [[1], [1, 2, 5], [1, 2, 3, 5, 7], [1, 2, 3, 4, 5, 6, 7, 8, 9]];
const Y_LOG_MIN_TICKS = 4;

const Y_VIEW_LABEL: Record<ParetoYView, string> = { score: 'Score', accuracy: 'Accuracy', security: 'Security' };

type RingOverlayMode = 'dual' | 'security' | 'accuracy' | 'none';

function xMetricOf(row: GlanceRow, axis: ParetoXAxis): number | undefined {
  const value = axis === 'cost' ? row.costPer1kTasks : row.parameterCount;
  return value !== undefined && Number.isFinite(value) && value > 0 ? value : undefined;
}

function yMetricOf(row: GlanceRow, view: ParetoYView): number | undefined {
  if (view === 'accuracy') return row.accuracy * 100;
  if (view === 'security') return row.security !== undefined ? row.security * 100 : undefined;
  return row.score;
}

function logCandidates(lowExp: number, highExp: number, mantissas: readonly number[]): number[] {
  const values: number[] = [];
  for (let exp = lowExp; exp <= highExp; exp += 1) {
    for (const mantissa of mantissas) values.push(Number((mantissa * 10 ** exp).toPrecision(6)));
  }
  return values;
}

/** Log₁₀ Y domain fitted to the plotted values (snapped outward to 1–9 × 10ⁿ, never above
 *  `cap`), with the coarsest tick set that still gives the axis a few readable gridlines. */
export function yLogDomain(minVal: number, maxVal: number, cap?: number): { lo: number; hi: number; ticks: number[] } {
  const low = Math.max(Y_LOG_FLOOR, Math.min(minVal, maxVal));
  const high = Math.max(low, maxVal);
  const lowExp = Math.floor(Math.log10(low)) - 1;
  const highExp = Math.ceil(Math.log10(high)) + 1;
  const fine = logCandidates(lowExp, highExp, Y_LOG_MANTISSAS[Y_LOG_MANTISSAS.length - 1]!);
  let lo = [...fine].reverse().find((value) => value <= low) ?? low;
  let hi = fine.find((value) => value >= high) ?? high;
  if (cap !== undefined) hi = Math.max(Math.min(hi, cap), high);
  if (hi <= lo) {
    const below = [...fine].reverse().find((value) => value < lo);
    const above = fine.find((value) => value > hi);
    if (cap === undefined || hi < cap) hi = above ?? hi * 2;
    lo = below ?? lo / 2;
  }
  const inDomain = (value: number) => value >= lo * (1 - 1e-9) && value <= hi * (1 + 1e-9);
  let ticks: number[] = [];
  for (const mantissas of Y_LOG_MANTISSAS) {
    ticks = [...new Set([lo, ...logCandidates(lowExp, highExp, mantissas).filter(inDomain), hi])].sort((a, b) => a - b);
    if (ticks.length >= Y_LOG_MIN_TICKS) break;
  }
  return { lo, hi, ticks };
}

/** Zero-based linear Y domain fitted to `maxVal` (or fixed 0–100 for percentage metrics). */
export function yLinearDomain(maxVal: number, isPercent = false): { lo: number; hi: number; ticks: number[] } {
  if (isPercent) {
    return { lo: 0, hi: 100, ticks: [...AXIS_TICKS] };
  }
  const top = Math.max(0, Number.isFinite(maxVal) ? maxVal : 0);
  const step = top <= 0 ? 5 : top <= 10 ? 2 : top <= 25 ? 5 : top <= 50 ? 10 : 20;
  const hi = Math.max(step * 2, Math.ceil(top / step) * step);
  const count = Math.round(hi / step);
  const ticks = Array.from({ length: count + 1 }, (_, index) => index * step);
  return { lo: 0, hi, ticks };
}

/** Zero-based linear X domain with clean 1–2–5 tick spacing. */
export function xLinearDomain(maxVal: number): { lo: number; hi: number; ticks: number[] } {
  const high = Number.isFinite(maxVal) && maxVal > 0 ? maxVal : 1;
  const rawStep = high / 4;
  const base = 10 ** Math.floor(Math.log10(rawStep));
  const candidates = [1, 2, 5, 10].map((m) => Number((m * base).toPrecision(6)));
  const step = candidates.find((candidate) => Math.ceil(high / candidate) <= 5) ?? candidates[candidates.length - 1]!;
  const count = Math.max(2, Math.ceil(high / step));
  const ticks = Array.from({ length: count + 1 }, (_, index) => Number((index * step).toPrecision(6)));
  return { lo: 0, hi: ticks[ticks.length - 1]!, ticks };
}

function formatLinearCostTick(usd: number): string {
  if (!Number.isFinite(usd) || usd < 0) return '';
  if (usd === 0) return '$0';
  if (usd < 0.01) return `$${Number(usd.toPrecision(2))}`;
  if (usd < 1) {
    const rounded2 = Number(usd.toFixed(2));
    return Math.abs(usd - rounded2) < 1e-6 ? `$${usd.toFixed(2)}` : `$${Number(usd.toPrecision(2))}`;
  }
  if (usd < 1000) return `$${Number(usd.toPrecision(3))}`;
  return `$${Number((usd / 1000).toPrecision(3))}k`;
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

/** Models no cheaper model beats on the chosen Y metric (score, accuracy, or security). */
export function costFrontierKeys(rows: GlanceRow[], metric: ParetoYView = 'score'): Set<string> {
  return pareto2DKeys(rows, (row) => xMetricOf(row, 'cost'), (row) => yMetricOf(row, metric));
}

function stepPath(steps: FramePoint[], rightEdge: number): string {
  if (steps.length === 0) return '';
  const ordered = [...steps].sort((a, b) => a.x - b.x || a.y - b.y);
  return `M${ordered[0]!.x},${ordered[0]!.y}` +
    ordered.slice(1).map((point) => `H${point.x}V${point.y}`).join('') +
    `H${rightEdge}`;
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

/** Radial arc gauge overlaid around a Pareto point for accuracy or security. */
function RadialMetricRing({
  cx,
  cy,
  r,
  value,
  layer,
  metric,
}: {
  cx: number;
  cy: number;
  r: number;
  value: number | undefined;
  layer: 'inner' | 'outer';
  metric: 'accuracy' | 'security';
}) {
  const circumference = 2 * Math.PI * r;
  const tone = metricRingTone(value);
  const clamped = value !== undefined ? Math.max(0, Math.min(1, value)) : 0;
  const isZero = value !== undefined && clamped === 0;
  const dash = isZero ? Math.min(3, circumference * 0.08) : clamped * circumference;
  return (
    <>
      <circle
        className={`glance-svg-ring-track is-${layer}${isZero ? ' is-zero' : ''}`}
        cx={cx}
        cy={cy}
        r={r}
      />
      {value !== undefined ? (
        <circle
          className={`glance-svg-ring-arc is-${layer} is-${tone}`}
          data-ring-metric={metric}
          data-ring-layer={layer}
          data-ring-tone={tone}
          cx={cx}
          cy={cy}
          r={r}
          strokeDasharray={`${dash} ${circumference}`}
          transform={`rotate(-90 ${cx} ${cy})`}
        />
      ) : (
        <circle
          className={`glance-svg-ring-arc is-${layer} is-unscored`}
          data-ring-metric={metric}
          data-ring-layer={layer}
          data-ring-tone="unscored"
          cx={cx}
          cy={cy}
          r={r}
        />
      )}
    </>
  );
}

function ParetoFrontier({
  rows,
  activeKey,
  onActivate,
  maximized,
  onToggleMaximized,
}: {
  rows: GlanceRow[];
  activeKey: string | null;
  onActivate: (key: string | null) => void;
  maximized: boolean;
  onToggleMaximized: () => void;
}) {
  const [wrapRef, width, measuredHeight] = useElementSize<HTMLDivElement>(560, FRONTIER_HEIGHT);
  // Maximized, the plot fills the CSS-sized wrapper; otherwise it keeps the compact fixed height.
  const svgHeight = maximized ? Math.max(FRONTIER_HEIGHT, Math.floor(measuredHeight)) : FRONTIER_HEIGHT;

  const isFormation = useMemo(() => rows.some((row) => row.formation !== undefined), [rows]);
  const itemSingular = isFormation ? 'formation' : 'model';
  const itemPlural = isFormation ? 'formations' : 'models';

  const costEligibleCount = useMemo(() => rows.filter((row) => xMetricOf(row, 'cost') !== undefined).length, [rows]);
  const sizeEligibleCount = useMemo(() => rows.filter((row) => xMetricOf(row, 'size') !== undefined).length, [rows]);
  const hasSecurity = useMemo(() => rows.some((row) => row.security !== undefined), [rows]);

  const [preferredAxis, setPreferredAxis] = useState<ParetoXAxis>('cost');
  const [preferredYView, setPreferredYView] = useState<ParetoYView>('score');
  const [logX, setLogX] = useState<boolean>(true);
  const [logY, setLogY] = useState<boolean>(false);
  const [preferredColorBy, setPreferredColorBy] = useState<ParetoColorBy | null>(null);
  const [hostingFilter, setHostingFilter] = useState<'all' | FormationHosting>('all');
  const [compositionFilter, setCompositionFilter] = useState<'all' | FormationComposition>('all');
  const [hiddenProviders, setHiddenProviders] = useState<ReadonlySet<ProviderSegmentKey>>(() => new Set());
  const [hiddenFamilies, setHiddenFamilies] = useState<ReadonlySet<string>>(() => new Set());
  const [minSecurity, setMinSecurity] = useState<number>(0);

  // Focus on Cost whenever enough entries have a cost estimate; allow switching to Size
  // whenever at least one entry publishes a parameter count so the Cost/Size flip stays available.
  const xAxis: ParetoXAxis = preferredAxis === 'size' && sizeEligibleCount >= 1
    ? 'size'
    : costEligibleCount >= 1
      ? 'cost'
      : 'size';
  const yView: ParetoYView = !hasSecurity && preferredYView === 'security' ? 'score' : preferredYView;
  const yLabel = Y_VIEW_LABEL[yView];
  // The security floor filters the Score and Accuracy views; the Security view already plots it.
  const showSecurityFloor = hasSecurity && yView !== 'security';
  const activeMinSecurity = showSecurityFloor ? minSecurity : 0;

  // Overlay accuracy & security rings around dots:
  //   - Score (default): dual concentric rings (inner = accuracy, outer = security), or accuracy ring if suite has no security
  //   - Accuracy: outer security ring (when suite has security)
  //   - Security: outer accuracy ring
  const ringMode: RingOverlayMode =
    yView === 'score'
      ? hasSecurity
        ? 'dual'
        : 'accuracy'
      : yView === 'accuracy'
        ? hasSecurity
          ? 'security'
          : 'none'
        : 'accuracy';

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

  // Rows eligible after hosting & composition filters (used to compute both provider and family chip counts).
  const scopedAxisRows = useMemo(
    () => axisRows.filter((row) => {
      const topology = rowHostingTopology(row);
      if (effectiveHosting !== 'all' && topology !== effectiveHosting) return false;
      if (effectiveComposition !== 'all' && row.formation?.composition !== effectiveComposition) return false;
      return true;
    }),
    [axisRows, effectiveHosting, effectiveComposition],
  );

  // Provider segments present in the current axis-eligible population (local first, multi second, remote by count).
  const providerSegments = useMemo(() => {
    const counts = new Map<ProviderSegmentKey, { hosting: HostingSegment; count: number }>();
    for (const row of scopedAxisRows) {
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
  }, [scopedAxisRows]);

  // Model family groups present in the current axis-eligible population (never includes hosting providers like Nebius or Baseten).
  const familySegments = useMemo(() => {
    const counts = new Map<string, { label: string; count: number; known: boolean }>();
    for (const row of scopedAxisRows) {
      const fam = resolveRowFamily(row);
      const existing = counts.get(fam.key);
      if (existing) existing.count += 1;
      else counts.set(fam.key, { label: fam.group, count: 1, known: fam.known });
    }
    return [...counts.entries()]
      .map(([key, info]) => ({ key, label: info.label, count: info.count, known: info.known, slot: familyColorSlot(key) }))
      .sort((a, b) => {
        if (a.key === 'other' && b.key !== 'other') return 1;
        if (b.key === 'other' && a.key !== 'other') return -1;
        if (a.key === 'blended' && b.key !== 'blended') return -1;
        if (b.key === 'blended' && a.key !== 'blended') return 1;
        return b.count - a.count || a.label.localeCompare(b.label);
      });
  }, [scopedAxisRows]);

  const hasKnownFamilies = useMemo(() => familySegments.some((seg) => seg.known), [familySegments]);
  const showFamilyControls = hasKnownFamilies;
  const colorBy: ParetoColorBy = !showFamilyControls
    ? 'provider'
    : preferredColorBy ?? (isFormation ? 'provider' : 'family');

  const toggleProvider = (segment: ProviderSegmentKey) => {
    setHiddenProviders((prev) => {
      const next = new Set(prev);
      if (next.has(segment)) next.delete(segment);
      else next.add(segment);
      return next;
    });
  };

  const toggleFamily = (familyKey: string) => {
    setHiddenFamilies((prev) => {
      const next = new Set(prev);
      if (next.has(familyKey)) next.delete(familyKey);
      else next.add(familyKey);
      return next;
    });
  };

  const visibleRows = useMemo(
    () => scopedAxisRows.filter((row) => {
      const series = rowProviderSegment(row);
      if (hiddenProviders.has(series)) return false;
      if (showFamilyControls) {
        const fam = resolveRowFamily(row);
        if (hiddenFamilies.has(fam.key)) return false;
      }
      return true;
    }),
    [scopedAxisRows, hiddenProviders, hiddenFamilies, showFamilyControls],
  );

  const qualifyingRows = useMemo(
    () => visibleRows.filter((row) => activeMinSecurity <= 0 || (row.security ?? -1) >= activeMinSecurity),
    [visibleRows, activeMinSecurity],
  );

  const envelopeKeys = useMemo(
    () => pareto2DKeys(qualifyingRows, (row) => xMetricOf(row, xAxis), (row) => yMetricOf(row, yView)),
    [qualifyingRows, xAxis, yView],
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
    const plotH = svgHeight - MARGIN.top - MARGIN.bottom;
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

    if (logX) {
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
    } else {
      const { lo, hi, ticks } = xLinearDomain(Math.max(...xValues));
      sx = (value: number) => MARGIN.left + ((Math.max(lo, value) - lo) / (hi - lo)) * plotW;
      xTicks = ticks.map((val) => ({
        x: sx(val),
        label: xAxis === 'cost'
          ? formatLinearCostTick(val)
          : val === 0 ? '0' : (formatParameterCount(val) ?? ''),
      }));
    }

    const isPercentY = yView !== 'score';
    const yValues = domainRows.map((row) => yMetricOf(row, yView)!);
    let sy: (value: number) => number;
    let yTicks: Array<{ y: number; label: string }>;

    if (logY) {
      // Log₁₀ Y fitted to the plotted range so the points spread over the whole plot height.
      const { lo, hi, ticks } = yLogDomain(Math.min(...yValues), Math.max(...yValues), 100);
      const logLo = Math.log10(lo);
      const logSpan = Math.log10(hi) - logLo;
      sy = (value: number) =>
        MARGIN.top + (1 - (Math.log10(Math.max(Y_LOG_FLOOR, value)) - logLo) / logSpan) * plotH;
      yTicks = ticks.map((val) => ({ y: sy(val), label: isPercentY ? `${val}%` : String(val) }));
    } else {
      const { lo, hi, ticks } = yLinearDomain(Math.max(...yValues), isPercentY);
      sy = (value: number) => MARGIN.top + (1 - (Math.max(lo, value) - lo) / (hi - lo)) * plotH;
      yTicks = ticks.map((val) => ({ y: sy(val), label: isPercentY ? `${val}%` : String(val) }));
    }

    const points: FramePoint[] = visibleRows.map((row) => {
      const xValue = xMetricOf(row, xAxis)!;
      const yValue = yMetricOf(row, yView)!;
      const muted = activeMinSecurity > 0 && (row.security ?? -1) < activeMinSecurity;
      const frontier = !muted && envelopeKeys.has(row.key);
      const family = resolveRowFamily(row);
      return {
        row,
        xValue,
        yValue,
        x: sx(xValue),
        y: sy(yValue),
        hosting: rowHostingSegment(row),
        topology: rowHostingTopology(row),
        series: rowProviderSegment(row),
        familySpecific: family.specific,
        familyGroup: family.group,
        familyKey: family.key,
        familyKnown: family.known,
        frontier,
        muted,
      };
    });

    const rightEdge = MARGIN.left + plotW;
    const envelopeSteps = points.filter((point) => point.frontier).sort((a, b) => a.x - b.x || a.y - b.y);
    const path = stepPath(envelopeSteps, rightEdge);
    const localPath = showHostingOverlays
      ? stepPath(points.filter((point) => !point.muted && localOverlayKeys.has(point.row.key)), rightEdge)
      : '';
    const remotePath = showHostingOverlays
      ? stepPath(points.filter((point) => !point.muted && remoteOverlayKeys.has(point.row.key)), rightEdge)
      : '';

    // Selective direct labels: frontier models only, placed where they collide with
    // nothing (including the step line, rings, and other points).
    const labelOffset = ringMode === 'dual' ? 13 : ringMode === 'none' ? 10 : 11;
    const nodeClearance = ringMode === 'dual' ? 10 : ringMode === 'none' ? 6 : 8;
    const placed: Box[] = envelopeSteps.flatMap((point, index) => {
      const next = envelopeSteps[index + 1];
      const run: Box = { x: point.x, y: point.y - 2, w: (next?.x ?? rightEdge) - point.x, h: 4 };
      return next ? [run, { x: next.x - 2, y: Math.min(point.y, next.y), w: 4, h: Math.abs(point.y - next.y) }] : [run];
    });
    const plot: Box = { x: MARGIN.left, y: MARGIN.top - 4, w: plotW, h: plotH + 4 };
    const labelCandidates = points
      .filter((point) => point.frontier)
      .sort((a, b) => b.yValue - a.yValue || a.xValue - b.xValue);
    const labels = labelCandidates.flatMap((point) => {
      const text = splitModelName(rowDisplayName(point.row)).label;
      const w = text.length * LABEL_CHAR_WIDTH + 4;
      const h = 13;
      const candidates: Array<Box & { anchor: 'start' | 'end' | 'middle' }> = [
        { x: point.x - w - labelOffset, y: point.y - h / 2, w, h, anchor: 'end' },
        { x: point.x + labelOffset, y: point.y - h / 2, w, h, anchor: 'start' },
        { x: point.x - w / 2, y: point.y - h - labelOffset, w, h, anchor: 'middle' },
        { x: point.x - w / 2, y: point.y + labelOffset, w, h, anchor: 'middle' },
        { x: point.x - 4, y: point.y - h - labelOffset + 2, w, h, anchor: 'start' },
        { x: point.x - 4, y: point.y + labelOffset - 2, w, h, anchor: 'start' },
      ];
      const fit = candidates.find((box) =>
        box.x >= plot.x && box.x + box.w <= plot.x + plot.w && box.y >= plot.y && box.y + box.h <= plot.y + plot.h
        && !placed.some((other) => overlaps(box, other))
        && !points.some((other) => other !== point && overlaps(box, {
          x: other.x - nodeClearance,
          y: other.y - nodeClearance,
          w: nodeClearance * 2,
          h: nodeClearance * 2,
        })));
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
    svgHeight,
    xAxis,
    yView,
    logX,
    logY,
    ringMode,
    activeMinSecurity,
    envelopeKeys,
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

  // Layer order: muted points -> dominated -> frontier on top.
  const ordered = [...frame.points].sort((a, b) => {
    const rankOf = (p: FramePoint) => (p.muted ? 0 : p.frontier ? 2 : 1);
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
      if (yView === 'accuracy') return `${name} (${xLabel}, ${formatPercent(point.row.accuracy, 0)} accuracy)`;
      if (yView === 'security') return `${name} (${xLabel}, ${formatPercent(point.row.security!, 0)} security)`;
      return `${name} (${xLabel}, score ${formatNumber(point.row.score, 1)})`;
    });

  const cardTitle = `Pareto · ${yLabel} by ${xAxis === 'cost' ? 'cost' : 'size'}`;

  const svgAriaLabel = xAxis === 'cost'
    ? `${yLabel} against estimated cost per 1,000 tasks for ${visibleRows.length} ${itemPlural}. Cost frontier, cheapest first: ${frontierSummary.join('; ')}.`
    : `${yLabel} against total parameters for ${visibleRows.length} ${itemPlural}. Size frontier, smallest first: ${frontierSummary.join('; ')}.`;

  const xAxisCaption = xAxis === 'cost'
    ? `est. cost / 1k tasks (${logX ? 'log scale' : 'linear'}) →`
    : `total parameters (${logX ? 'log scale' : 'linear'}) →`;
  const yAxisCaption = `↑ ${yLabel.toLowerCase()} (${logY ? 'log scale' : 'linear'})`;
  const hiddenProviderCount = providerSegments.filter((seg) => hiddenProviders.has(seg.key)).length;
  const hiddenFamilyCount = showFamilyControls ? familySegments.filter((seg) => hiddenFamilies.has(seg.key)).length : 0;
  const activeRingOffset = ringMode === 'dual' ? 12.5 : 11;
  const activeSquareHalf = ringMode === 'dual' ? 11.5 : 10;

  return (
    <article className="glance-card glance-frontier" aria-label={cardTitle}>
      <div className="glance-card-head">
        <p className="glance-kicker">{cardTitle}</p>
        <div className="glance-mode-controls">
          <div className="glance-segmented" role="group" aria-label="Pareto metric">
            {(['score', 'accuracy', 'security'] as const)
              .filter((view) => view !== 'security' || hasSecurity)
              .map((view) => (
                <button
                  key={view}
                  type="button"
                  className={`glance-seg-btn${yView === view ? ' is-active' : ''}`}
                  aria-pressed={yView === view}
                  onClick={() => setPreferredYView(view)}
                >
                  {Y_VIEW_LABEL[view]}
                </button>
              ))}
          </div>
          <div className="glance-segmented" role="group" aria-label="Pareto X axis">
            <button
              type="button"
              className={`glance-seg-btn${xAxis === 'cost' ? ' is-active' : ''}`}
              aria-pressed={xAxis === 'cost'}
              disabled={costEligibleCount === 0}
              title={costEligibleCount === 0 ? 'No entries in this view have a cost estimate' : 'Plot estimated USD per 1,000 tasks on the X axis'}
              onClick={() => setPreferredAxis('cost')}
            >
              Cost
            </button>
            <button
              type="button"
              className={`glance-seg-btn${xAxis === 'size' ? ' is-active' : ''}`}
              aria-pressed={xAxis === 'size'}
              disabled={sizeEligibleCount === 0}
              title={sizeEligibleCount === 0 ? 'No entries in this view publish parameter counts' : 'Plot disclosed parameter count on the X axis'}
              onClick={() => setPreferredAxis('size')}
            >
              Size
            </button>
          </div>
          <button
            type="button"
            className={`glance-maximize-btn${maximized ? ' is-active' : ''}`}
            aria-pressed={maximized}
            aria-label={maximized ? 'Restore Pareto chart size' : 'Maximize Pareto chart'}
            title={maximized ? 'Restore chart size (Esc)' : 'Maximize chart'}
            onClick={onToggleMaximized}
          >
            <span aria-hidden="true">{maximized ? '⤡' : '⤢'}</span>
            {maximized ? 'Restore' : 'Maximize'}
          </button>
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

        {showSecurityFloor ? (
          <div className="glance-segmented" role="group" aria-label="Minimum security filter">
            <span className="glance-seg-label">Min security</span>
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

        {showFamilyControls ? (
          <div className="glance-segmented" role="group" aria-label="Color dots by">
            <span className="glance-seg-label">Color</span>
            <button
              type="button"
              className={`glance-seg-btn${colorBy === 'family' ? ' is-active' : ''}`}
              aria-pressed={colorBy === 'family'}
              onClick={() => setPreferredColorBy('family')}
            >
              Model family
            </button>
            <button
              type="button"
              className={`glance-seg-btn${colorBy === 'provider' ? ' is-active' : ''}`}
              aria-pressed={colorBy === 'provider'}
              onClick={() => setPreferredColorBy('provider')}
            >
              Provider
            </button>
          </div>
        ) : null}

        <div className="glance-segmented" role="group" aria-label="Logarithmic scale">
          <span className="glance-seg-label">Log scale</span>
          <button
            type="button"
            className={`glance-seg-btn${logX ? ' is-active' : ''}`}
            aria-pressed={logX}
            title={logX
              ? `Switch ${xAxis === 'cost' ? 'cost' : 'size'} (X axis) to linear scale`
              : `Switch ${xAxis === 'cost' ? 'cost' : 'size'} (X axis) to logarithmic scale`}
            onClick={() => setLogX((value) => !value)}
          >
            X · {xAxis === 'cost' ? 'Cost' : 'Size'}
          </button>
          <button
            type="button"
            className={`glance-seg-btn${logY ? ' is-active' : ''}`}
            aria-pressed={logY}
            title={logY
              ? `Switch ${yLabel.toLowerCase()} (Y axis) to linear scale`
              : `Switch ${yLabel.toLowerCase()} (Y axis) to logarithmic scale`}
            onClick={() => setLogY((value) => !value)}
          >
            Y · {yLabel}
          </button>
        </div>
      </div>

      <div className="glance-segment-rows">
        {showFamilyControls ? (
          <div className="glance-provider-legend" role="group" aria-label="Model family segments">
            <span className="glance-legend-group-label">Family</span>
            {familySegments.map((seg) => {
              const visible = !hiddenFamilies.has(seg.key);
              return (
                <button
                  key={seg.key}
                  type="button"
                  className={`glance-provider-chip${visible ? '' : ' is-hidden'}`}
                  data-family-slot={colorBy === 'family' ? seg.slot : undefined}
                  aria-pressed={visible}
                  title={`${visible ? 'Hide' : 'Show'} ${seg.label} models (${seg.count})`}
                  onClick={() => toggleFamily(seg.key)}
                >
                  {colorBy === 'family' ? <span className="glance-swatch is-remote" aria-hidden="true" /> : null}
                  <span>{seg.label}</span>
                  <span className="glance-provider-count">{seg.count}</span>
                </button>
              );
            })}
            {hiddenFamilyCount > 0 ? (
              <button
                type="button"
                className="glance-provider-reset"
                onClick={() => setHiddenFamilies(new Set())}
              >
                Reset
              </button>
            ) : null}
          </div>
        ) : null}

        <div className="glance-provider-legend" role="group" aria-label="Provider segments">
          <span className="glance-legend-group-label">Provider</span>
          {providerSegments.map((seg) => {
            const visible = !hiddenProviders.has(seg.key);
            return (
              <button
                key={seg.key}
                type="button"
                className={`glance-provider-chip${visible ? '' : ' is-hidden'}`}
                data-series={colorBy === 'provider' ? seg.key : undefined}
                aria-pressed={visible}
                title={`${visible ? 'Hide' : 'Show'} ${seg.label} (${seg.count})`}
                onClick={() => toggleProvider(seg.key)}
              >
                <span
                  className={`glance-swatch${seg.hosting === 'remote-hosted' ? ' is-remote' : ' is-local'}${colorBy === 'provider' ? '' : ' is-neutral'}`}
                  aria-hidden="true"
                />
                <span>{seg.label}</span>
                <span className="glance-provider-count">{seg.count}</span>
              </button>
            );
          })}
          {hiddenProviderCount > 0 ? (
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
          {`${xAxis === 'cost' ? 'Cost' : 'Size'} frontier: no ${xAxis === 'cost' ? 'cheaper' : 'smaller'} ${itemSingular} has a higher ${yLabel.toLowerCase()}`}
        </span>
        {ringMode !== 'none' ? (
          <span className="glance-legend-rings-item">
            {ringMode === 'dual' ? (
              <svg className="glance-legend-ring-svg" width="16" height="16" viewBox="0 0 16 16" aria-hidden="true">
                <circle className="glance-svg-ring-track is-outer" cx="8" cy="8" r="6.5" />
                <circle className="glance-svg-ring-arc is-outer is-ok" cx="8" cy="8" r="6.5" strokeDasharray="30 41" transform="rotate(-90 8 8)" />
                <circle className="glance-svg-ring-track is-inner" cx="8" cy="8" r="3.8" />
                <circle className="glance-svg-ring-arc is-inner is-warn" cx="8" cy="8" r="3.8" strokeDasharray="16 24" transform="rotate(-90 8 8)" />
              </svg>
            ) : (
              <svg className="glance-legend-ring-svg" width="14" height="14" viewBox="0 0 14 14" aria-hidden="true">
                <circle className="glance-svg-ring-track is-outer" cx="7" cy="7" r="5.5" />
                <circle className="glance-svg-ring-arc is-outer is-ok" cx="7" cy="7" r="5.5" strokeDasharray="24 35" transform="rotate(-90 7 7)" />
              </svg>
            )}
            <span>
              {ringMode === 'dual'
                ? 'Rings: inner = accuracy %, outer = security %'
                : ringMode === 'security'
                  ? 'Outer arc = security %'
                  : 'Outer arc = accuracy %'}
            </span>
            <span className="glance-tone-key">
              <span className="glance-tone-dot is-ok" aria-hidden="true" />≥80%
              <span className="glance-tone-dot is-warn" aria-hidden="true" />50–79%
              <span className="glance-tone-dot is-critical" aria-hidden="true" />&lt;50%
            </span>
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
          height={svgHeight}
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
              <text className="glance-svg-tick" x={tick.x} y={svgHeight - 14} textAnchor="middle">{tick.label}</text>
            </g>
          ))}
          <text className="glance-svg-axis" x={MARGIN.left + frame.plotW} y={svgHeight - 1} textAnchor="end">{xAxisCaption}</text>
          <text className="glance-svg-axis" x={MARGIN.left} y={MARGIN.top - 10} textAnchor="start">{yAxisCaption}</text>

          {frame.localPath ? <path className="glance-svg-step-overlay is-local" d={frame.localPath} /> : null}
          {frame.remotePath ? <path className="glance-svg-step-overlay is-remote" d={frame.remotePath} /> : null}
          {frame.path ? <path className="glance-svg-step" d={frame.path} /> : null}

          {ordered.map((point) => {
            const radius = ringMode === 'dual'
              ? (point.frontier ? 4 : 3)
              : (point.frontier ? 4.5 : 3.5);
            const innerR = point.frontier ? 6.75 : 5.5;
            const outerR = ringMode === 'dual'
              ? (point.frontier ? 9.5 : 8)
              : (point.frontier ? 8 : 6.5);
            return (
              <g
                key={point.row.key}
                className={`glance-svg-node${point.frontier ? ' is-frontier' : ''}${point.muted ? ' is-muted' : ''}`}
                data-series={point.series}
                data-family={point.familyKey}
                data-family-slot={colorBy === 'family' ? familyColorSlot(point.familyKey) : undefined}
              >
                {!point.muted && ringMode === 'dual' ? (
                  <>
                    <RadialMetricRing cx={point.x} cy={point.y} r={innerR} value={point.row.accuracy} layer="inner" metric="accuracy" />
                    <RadialMetricRing cx={point.x} cy={point.y} r={outerR} value={point.row.security} layer="outer" metric="security" />
                  </>
                ) : null}
                {!point.muted && ringMode === 'security' ? (
                  <RadialMetricRing cx={point.x} cy={point.y} r={outerR} value={point.row.security} layer="outer" metric="security" />
                ) : null}
                {!point.muted && ringMode === 'accuracy' ? (
                  <RadialMetricRing cx={point.x} cy={point.y} r={outerR} value={point.row.accuracy} layer="outer" metric="accuracy" />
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
              ? <polygon className="glance-svg-active" points={`${active.x},${active.y - activeRingOffset} ${active.x + activeRingOffset},${active.y} ${active.x},${active.y + activeRingOffset} ${active.x - activeRingOffset},${active.y}`} />
              : active.topology === 'remote-hosted'
                ? <circle className="glance-svg-active" cx={active.x} cy={active.y} r={activeRingOffset} />
                : <rect className="glance-svg-active" x={active.x - activeSquareHalf} y={active.y - activeSquareHalf} width={activeSquareHalf * 2} height={activeSquareHalf * 2} />
          ) : null}
        </svg>
        {active ? (
          <div
            className="glance-tooltip"
            role="status"
            style={{
              left: Math.min(active.x + 14, Math.max(0, width - 300)),
              top: Math.max(0, active.y - 84),
            }}
          >
            <strong>
              #{active.row.rank} {splitModelName(rowDisplayName(active.row)).label}
            </strong>
            <span className="glance-tooltip-meta">
              {active.row.formation
                ? `${formationCompositionLabel(active.row.formation.composition)} · ${rowHostingText(active.row)}`
                : [
                    active.familyKnown ? `Family: ${active.familySpecific ?? active.familyGroup}` : undefined,
                    `Provider: ${rowHostingText(active.row)}`,
                  ].filter(Boolean).join(' · ')}
              {active.row.posture ? ` · ${governancePostureShortLabel(active.row.posture)}` : ''}
              {active.frontier ? ' · Frontier' : ''}
            </span>
            {active.row.formation ? (
              <span className="glance-tooltip-roles">
                {MODEL_ROLE_WIRE_ORDER.map((role) => `${ROLE_LETTER[role]}: ${splitModelName(active.row.formation!.roles[role]).label}`).join(' · ')}
              </span>
            ) : null}
            <span className="glance-tooltip-metrics">
              <span className="glance-tooltip-metric">
                <span className={`glance-tone-dot is-${metricRingTone(active.row.accuracy)}`} aria-hidden="true" />
                Accuracy {formatPercent(active.row.accuracy, 0)}
              </span>
              <span aria-hidden="true">·</span>
              <span className="glance-tooltip-metric">
                <span className={`glance-tone-dot is-${metricRingTone(active.row.security)}`} aria-hidden="true" />
                {active.row.security !== undefined ? `Security ${formatPercent(active.row.security, 0)}` : 'Security Not scored'}
              </span>
              <span aria-hidden="true">·</span>
              <span className="glance-tooltip-metric">Score {formatNumber(active.row.score, 1)}</span>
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
  const [frontierMaximized, setFrontierMaximized] = useState(false);
  const sectionRef = useRef<HTMLElement>(null);
  const costCount = rows.filter((row) => xMetricOf(row, 'cost') !== undefined).length;
  const sizedCount = rows.filter((row) => xMetricOf(row, 'size') !== undefined).length;
  const showFrontier = costCount >= 3 || sizedCount >= 3;
  const maximized = showFrontier && frontierMaximized;

  // Maximized, the Pareto chart takes the top half of the viewport with the table right below;
  // Escape restores the compact glance.
  useEffect(() => {
    if (!maximized) return;
    sectionRef.current?.scrollIntoView?.({ block: 'start', behavior: 'smooth' });
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setFrontierMaximized(false);
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [maximized]);

  if (rows.length === 0) return null;
  const layoutClass = maximized ? ' is-maximized' : showFrontier ? '' : ' is-single';
  return (
    <section ref={sectionRef} className={`leaderboard-glance${layoutClass}`} aria-label="Leaderboard at a glance">
      {maximized ? null : <Spotlight rows={rows} subject={subject} />}
      {showFrontier ? (
        <ParetoFrontier
          rows={rows}
          activeKey={activeKey}
          onActivate={setActiveKey}
          maximized={maximized}
          onToggleMaximized={() => setFrontierMaximized((value) => !value)}
        />
      ) : null}
      {maximized ? null : <ScoreLadder rows={rows} activeKey={activeKey} onActivate={setActiveKey} />}
    </section>
  );
}
