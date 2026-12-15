// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// Leaderboard at a glance: the visual summary above the leaderboard table. It reads the
// category's ranked rows in rank order and never re-ranks them; the table below stays the
// complete, sortable record of every value drawn here.

import { useEffect, useMemo, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react';
import { Link } from 'react-router-dom';
import type { ModelRole, ModelSummary } from '../contract/types';
import { formatParameterCount } from '../content/framework-catalog';
import { MODEL_ROLE_WIRE_ORDER, roleScopeFor } from '../content/roles';
import { formatLatency, formatNumber, formatPercent, splitModelName } from '../utils/format';
import { roleLabel } from '../views/derived';

/** One ranked leaderboard row, reduced to what the glance draws. */
export interface GlanceRow {
  key: string;
  href: string;
  rank: number;
  model: ModelSummary;
  score: number;
  accuracy: number;
  security?: number;
  latencyMs: number;
  parameterCount?: number;
  /** Scores of the roles the suite covers, whose mean is `score`; present for overall categories only. */
  roleScores?: Partial<Record<ModelRole, number>>;
  runs: number;
  judged: number;
}

const LADDER_TOP = 10;
const ROLE_LETTER: Record<ModelRole, string> = { primary: 'P', assistant: 'A', lite: 'L' };
const AXIS_TICKS = [0, 25, 50, 75, 100];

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

function ModelName({ model, as: Tag = 'span' }: { model: ModelSummary; as?: 'span' | 'h3' }) {
  const { label, source } = splitModelName(model.display_name);
  return (
    <>
      <Tag className="glance-name" title={model.display_name}>{label}</Tag>
      {source ? <span className="glance-source">{source}</span> : null}
    </>
  );
}

/** The accessible name of a link into a ranked model: its full name, then where it ranks. */
function rankedLinkName(row: GlanceRow): string {
  return `${row.model.display_name}, rank ${row.rank}, score ${formatNumber(row.score, 1)}`;
}

function Spotlight({ rows, subject }: { rows: GlanceRow[]; subject: string }) {
  const leader = rows[0]!;
  const runnerUp = rows[1];
  const lead = runnerUp ? leader.score - runnerUp.score : undefined;
  return (
    <article className="glance-card glance-spotlight" aria-label="Top ranked">
      <p className="glance-kicker">
        <span className="glance-kicker-rank">#{leader.rank}</span> of {formatNumber(rows.length)} {subject}
      </p>
      <Link to={leader.href} className="glance-spotlight-name" aria-label={rankedLinkName(leader)}>
        <ModelName model={leader.model} as="h3" />
      </Link>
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
          <span className="glance-lead-name">{splitModelName(runnerUp.model.display_name).label}</span>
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
          <dt title="Assignment-weighted mean of run median (p50) latencies">Response time</dt>
          <dd>{formatLatency(leader.latencyMs)}</dd>
        </div>
        <div>
          <dt>Size</dt>
          <dd>{leader.parameterCount !== undefined ? `${formatParameterCount(leader.parameterCount)} params` : 'Undisclosed'}</dd>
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
              <ModelName model={row.model} />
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
              {formatNumber(rest.length)} more {rest.length === 1 ? 'model' : 'models'}
            </span>
            <div className="glance-track glance-field" aria-hidden="true">
              {AXIS_TICKS.slice(1, -1).map((tick) => <span key={tick} className="glance-grid" style={{ left: `${tick}%` }} />)}
              {rest.map((row) => (
                <span
                  key={row.key}
                  className="glance-field-tick"
                  style={{ left: `${Math.max(0, Math.min(100, row.score))}%` }}
                  title={`#${row.rank} ${row.model.display_name}: ${formatNumber(row.score, 1)}`}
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
  x: number;
  y: number;
  frontier: boolean;
}

interface Box { x: number; y: number; w: number; h: number }

const overlaps = (a: Box, b: Box) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;

const FRONTIER_HEIGHT = 260;
const MARGIN = { top: 14, right: 16, bottom: 30, left: 34 };
const LABEL_CHAR_WIDTH = 6.7;

/** Models no smaller model outscores: walking up in size, each sets a new best score. */
export function sizeFrontierKeys(rows: GlanceRow[]): Set<string> {
  const sized = rows.filter((row) => row.parameterCount !== undefined)
    .sort((a, b) => a.parameterCount! - b.parameterCount! || b.score - a.score);
  const keys = new Set<string>();
  let best = -Infinity;
  for (const row of sized) {
    if (row.score > best) {
      keys.add(row.key);
      best = row.score;
    }
  }
  return keys;
}

function SizeFrontier({
  rows,
  activeKey,
  onActivate,
}: {
  rows: GlanceRow[];
  activeKey: string | null;
  onActivate: (key: string | null) => void;
}) {
  const [wrapRef, width] = useElementWidth<HTMLDivElement>(520);
  const sized = useMemo(() => rows.filter((row) => row.parameterCount !== undefined), [rows]);
  const frontier = useMemo(() => sizeFrontierKeys(sized), [sized]);
  const unsized = rows.length - sized.length;

  const frame = useMemo(() => {
    const billions = sized.map((row) => row.parameterCount! / 1e9);
    let lowExp = Math.floor(Math.log2(Math.min(...billions)));
    let highExp = Math.ceil(Math.log2(Math.max(...billions)));
    if (highExp <= lowExp) { lowExp -= 1; highExp += 1; }
    const topScore = Math.max(...sized.map((row) => row.score));
    const yMax = Math.max(10, Math.ceil(topScore / 10) * 10);
    const yStep = yMax > 60 ? 20 : 10;
    const plotW = Math.max(120, width - MARGIN.left - MARGIN.right);
    const plotH = FRONTIER_HEIGHT - MARGIN.top - MARGIN.bottom;
    const sx = (params: number) => MARGIN.left + ((Math.log2(params / 1e9) - lowExp) / (highExp - lowExp)) * plotW;
    const sy = (score: number) => MARGIN.top + (1 - score / yMax) * plotH;
    const points: FramePoint[] = sized.map((row) => ({
      row, x: sx(row.parameterCount!), y: sy(row.score), frontier: frontier.has(row.key),
    }));
    const xTicks = Array.from({ length: highExp - lowExp + 1 }, (_, index) => {
      const params = 2 ** (lowExp + index) * 1e9;
      return { x: sx(params), label: formatParameterCount(params) ?? '' };
    });
    const yTicks = Array.from({ length: yMax / yStep + 1 }, (_, index) => ({ y: sy(index * yStep), label: String(index * yStep) }));
    const steps = points.filter((point) => point.frontier).sort((a, b) => a.x - b.x);
    const path = steps.length > 0
      ? `M${steps[0]!.x},${steps[0]!.y}` + steps.slice(1).map((point) => `H${point.x}V${point.y}`).join('') + `H${MARGIN.left + plotW}`
      : '';
    // Selective direct labels: frontier models only, placed where they collide with nothing,
    // the step line included.
    const placed: Box[] = steps.flatMap((point, index) => {
      const next = steps[index + 1];
      const run: Box = { x: point.x, y: point.y - 2, w: (next?.x ?? MARGIN.left + plotW) - point.x, h: 4 };
      return next ? [run, { x: next.x - 2, y: Math.min(point.y, next.y), w: 4, h: Math.abs(point.y - next.y) }] : [run];
    });
    const plot: Box = { x: MARGIN.left, y: MARGIN.top - 4, w: plotW, h: plotH + 4 };
    const labels = [...steps].sort((a, b) => b.row.score - a.row.score).flatMap((point) => {
      const text = splitModelName(point.row.model.display_name).label;
      const w = text.length * LABEL_CHAR_WIDTH + 4;
      const h = 13;
      const candidates: Array<Box & { anchor: 'start' | 'end' | 'middle' }> = [
        { x: point.x - w - 8, y: point.y - h / 2, w, h, anchor: 'end' },
        { x: point.x + 8, y: point.y - h / 2, w, h, anchor: 'start' },
        { x: point.x - w / 2, y: point.y - h - 8, w, h, anchor: 'middle' },
        { x: point.x - w / 2, y: point.y + 8, w, h, anchor: 'middle' },
        { x: point.x - 4, y: point.y - h - 6, w, h, anchor: 'start' },
        { x: point.x - 4, y: point.y + 6, w, h, anchor: 'start' },
      ];
      const fit = candidates.find((box) =>
        box.x >= plot.x && box.x + box.w <= plot.x + plot.w && box.y >= plot.y && box.y + box.h <= plot.y + plot.h
        && !placed.some((other) => overlaps(box, other))
        && !points.some((other) => other !== point && overlaps(box, { x: other.x - 4, y: other.y - 4, w: 8, h: 8 })));
      if (!fit) return [];
      placed.push(fit);
      const textX = fit.anchor === 'end' ? fit.x + fit.w - 2 : fit.anchor === 'start' ? fit.x + 2 : fit.x + fit.w / 2;
      return [{ key: point.row.key, text, x: textX, y: fit.y + h - 3, anchor: fit.anchor }];
    });
    return { points, xTicks, yTicks, path, labels, plotW, plotH };
  }, [sized, frontier, width]);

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
  const ordered = [...frame.points].sort((a, b) => Number(a.frontier) - Number(b.frontier));
  const frontierNames = frame.points.filter((point) => point.frontier).sort((a, b) => a.x - b.x)
    .map((point) => `${point.row.model.display_name} (${formatParameterCount(point.row.parameterCount)}, ${formatNumber(point.row.score, 1)})`);

  return (
    <article className="glance-card glance-frontier" aria-label="Score by model size">
      <div className="glance-card-head">
        <p className="glance-kicker">Score by model size</p>
        <p className="glance-legend">
          <span className="glance-legend-step" aria-hidden="true" /> Size frontier: no smaller model scores higher
        </p>
      </div>
      <div className="glance-frontier-plot" ref={wrapRef}>
        <svg
          width={MARGIN.left + frame.plotW + MARGIN.right}
          height={FRONTIER_HEIGHT}
          role="img"
          aria-label={`Score against total parameters for ${sized.length} models. Size frontier, smallest first: ${frontierNames.join('; ')}.`}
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
            <g key={tick.label}>
              <line className="glance-svg-grid" x1={tick.x} x2={tick.x} y1={MARGIN.top} y2={MARGIN.top + frame.plotH} />
              <text className="glance-svg-tick" x={tick.x} y={FRONTIER_HEIGHT - 12} textAnchor="middle">{tick.label}</text>
            </g>
          ))}
          <text className="glance-svg-axis" x={MARGIN.left + frame.plotW} y={FRONTIER_HEIGHT - 1} textAnchor="end">total parameters (log scale) →</text>
          <path className="glance-svg-step" d={frame.path} />
          {ordered.map((point) => (
            <rect
              key={point.row.key}
              className={point.frontier ? 'glance-svg-point is-frontier' : 'glance-svg-point'}
              x={point.x - 4}
              y={point.y - 4}
              width={8}
              height={8}
            />
          ))}
          {frame.labels.map((label) => (
            <text key={label.key} className="glance-svg-label" x={label.x} y={label.y} textAnchor={label.anchor}>{label.text}</text>
          ))}
          {active ? <rect className="glance-svg-active" x={active.x - 7} y={active.y - 7} width={14} height={14} /> : null}
        </svg>
        {active ? (
          <div
            className="glance-tooltip"
            role="status"
            style={{
              left: Math.min(active.x + 12, Math.max(0, width - 220)),
              top: Math.max(0, active.y - 56),
            }}
          >
            <strong>#{active.row.rank} {splitModelName(active.row.model.display_name).label}</strong>
            <span>Score {formatNumber(active.row.score, 1)} · {formatParameterCount(active.row.parameterCount)} params</span>
            <span>Accuracy {formatPercent(active.row.accuracy, 0)}{active.row.security !== undefined ? ` · Security ${formatPercent(active.row.security, 0)}` : ''}</span>
          </div>
        ) : null}
      </div>
      {unsized > 0 ? (
        <p className="glance-footnote">{formatNumber(unsized)} {unsized === 1 ? 'model' : 'models'} with undisclosed size not plotted.</p>
      ) : null}
    </article>
  );
}

/** The visual summary of one leaderboard category's ranked rows, in rank order. */
export function LeaderboardGlance({ rows, subject }: { rows: GlanceRow[]; subject: string }) {
  const [activeKey, setActiveKey] = useState<string | null>(null);
  if (rows.length === 0) return null;
  const sizedCount = rows.filter((row) => row.parameterCount !== undefined).length;
  return (
    <section className={`leaderboard-glance${sizedCount >= 3 ? '' : ' is-single'}`} aria-label="Leaderboard at a glance">
      <Spotlight rows={rows} subject={subject} />
      {sizedCount >= 3 ? <SizeFrontier rows={rows} activeKey={activeKey} onActivate={setActiveKey} /> : null}
      <ScoreLadder rows={rows} activeKey={activeKey} onActivate={setActiveKey} />
    </section>
  );
}
