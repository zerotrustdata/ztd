// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Live view "Visualize" mode: the platform in motion. The Gateway sits at the
// center inside its governance layers, the Tribunal seats arc above it, the
// Operator capabilities and the models, tools and judges they serve sit to the
// right, and the assignments that drive the work sit to the left. Each feed
// event the Explorer receives sends one pulse along the path that work took and
// lights the node it reached. Replay plays the buffered feed events again in
// their original order; it never invents an event.

import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react';
import { Link } from 'react-router-dom';
import type { LiveEvent, ModelSummary } from '../contract/types';
import { resolveModelSummary, useStoreState } from '../state/store';
import { roleLabel } from '../views/derived';
import {
  buildVizScene,
  capabilityForTool,
  eventKey,
  signalCapability,
  signalFocus,
  signalRoute,
  signalSummary,
  signalTone,
  VIZ_CAPABILITIES,
  VIZ_LAYERS,
  VIZ_SEATS,
  vizNode,
  vizTimeline,
  type VizAssignmentNode,
  type VizCounterNode,
  type VizScene,
  type VizSignal,
  type VizTone,
} from '../views/visualize';
import { formatNumber } from '../utils/format';

const WIDTH = 1280;
const HEIGHT = 760;
const CENTER = { x: 600, y: 380 };
const RING_BASE = 62;
const RING_STEP = 21;
const SEAT_RADIUS = 272;
const PULSE_MS = 1400;
const MAX_PULSES = 90;
const MAX_SEEN_KEYS = 2000;
const TICKER_LIMIT = 14;
const REPLAY_MAX_GAP_MS = 700;
const REPLAY_MIN_GAP_MS = 90;

interface Point { x: number; y: number }

interface Pulse {
  id: number;
  path: string;
  tone: VizTone;
  durationMs: number;
  expiresAt: number;
}

interface Flash { tone: VizTone; seq: number; until: number }

interface TickerEntry { key: string; tone: VizTone; text: string; at: string; href?: string }

function prefersReducedMotion(): boolean {
  return typeof window !== 'undefined' && typeof window.matchMedia === 'function'
    && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}

function usePrefersReducedMotion(): boolean {
  const [reduced, setReduced] = useState(prefersReducedMotion);
  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return;
    const query = window.matchMedia('(prefers-reduced-motion: reduce)');
    setReduced(query.matches);
    const onChange = (event: MediaQueryListEvent) => setReduced(event.matches);
    if (typeof query.addEventListener === 'function') {
      query.addEventListener('change', onChange);
      return () => query.removeEventListener('change', onChange);
    }
    return undefined;
  }, []);
  return reduced;
}

function layerAngle(index: number): number {
  return (-72 + index * 13) * (Math.PI / 180);
}

function spread(count: number, start: number, end: number): number[] {
  if (count <= 0) return [];
  if (count === 1) return [(start + end) / 2];
  const step = (end - start) / (count - 1);
  return Array.from({ length: count }, (_, index) => start + step * index);
}

/** Every node's position for the current scene. */
function layoutScene(scene: VizScene): Map<string, Point> {
  const positions = new Map<string, Point>();
  positions.set(vizNode.gateway, CENTER);
  positions.set(vizNode.controller, { x: 130, y: 54 });
  VIZ_LAYERS.forEach((layer, index) => {
    // Each layer's anchor sits on its own ring, fanned to the upper right so
    // the pulses that land on different layers never share a point.
    const radius = RING_BASE + RING_STEP * index;
    const angle = layerAngle(index);
    positions.set(vizNode.layer(layer.id), { x: CENTER.x + radius * Math.cos(angle), y: CENTER.y + radius * Math.sin(angle) });
  });
  const seatAngles = spread(VIZ_SEATS.length, Math.PI * 1.2, Math.PI * 1.8);
  VIZ_SEATS.forEach((seat, index) => {
    const angle = seatAngles[index]!;
    positions.set(vizNode.seat(seat.id), { x: CENTER.x + SEAT_RADIUS * Math.cos(angle), y: CENTER.y + SEAT_RADIUS * 0.92 * Math.sin(angle) });
  });
  positions.set(vizNode.capability('inference'), { x: 960, y: 215 });
  positions.set(vizNode.capability('data'), { x: 960, y: 455 });
  positions.set(vizNode.capability('web'), { x: 960, y: 600 });
  spread(scene.models.length, 105, 330).forEach((y, index) => positions.set(scene.models[index]!.id, { x: 1068, y }));
  spread(scene.tools.length, 415, 705).forEach((y, index) => positions.set(scene.tools[index]!.id, { x: 1068, y }));
  spread(scene.judges.length, 280, 560).forEach((x, index) => positions.set(scene.judges[index]!.id, { x, y: 716 }));
  positions.set(vizNode.graders, { x: 780, y: 716 });
  spread(scene.assignments.length, 135, 720).forEach((y, index) => positions.set(scene.assignments[index]!.id, { x: 130, y }));
  return positions;
}

/** A smooth path through the route's hops, skipping hops that are not drawn. */
function pulsePath(route: string[], positions: Map<string, Point>): string | undefined {
  const points = route.map((id) => positions.get(id)).filter((point): point is Point => point !== undefined);
  if (points.length < 2) return undefined;
  let path = `M${points[0]!.x.toFixed(1)},${points[0]!.y.toFixed(1)}`;
  for (let index = 1; index < points.length; index += 1) {
    const from = points[index - 1]!;
    const to = points[index]!;
    const mx = (from.x + to.x) / 2;
    const my = (from.y + to.y) / 2;
    const bend = Math.min(60, Math.hypot(to.x - from.x, to.y - from.y) * 0.18);
    const nx = -(to.y - from.y);
    const ny = to.x - from.x;
    const length = Math.hypot(nx, ny) || 1;
    path += ` Q${(mx + (nx / length) * bend).toFixed(1)},${(my + (ny / length) * bend).toFixed(1)} ${to.x.toFixed(1)},${to.y.toFixed(1)}`;
  }
  return path;
}

function shortLabel(label: string, max = 22): string {
  return label.length > max ? `${label.slice(0, max - 1)}…` : label;
}

function formatEventTime(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return '—';
  return date.toLocaleTimeString('en-US', { hour12: false });
}

function eventHref(event: LiveEvent): string {
  return event.assignment_id
    ? `/evaluations/${event.dataset_id}/${event.run_id}/assignments/${event.assignment_id}`
    : `/evaluations/${event.dataset_id}/${event.run_id}`;
}

function tickerFromTimeline(timeline: Array<{ event: LiveEvent; signal: VizSignal }>): TickerEntry[] {
  return timeline.slice(-TICKER_LIMIT).reverse().map(({ event, signal }) => ({
    key: eventKey(event),
    tone: signalTone(signal),
    text: signalSummary(event, signal),
    at: event.observed_at,
    href: eventHref(event),
  }));
}

const TONE_SYMBOL: Record<VizTone, string> = { ok: '●', deny: '⛔', fail: '✕', info: '◆', pending: '○' };

function flashClass(flashes: Map<string, Flash>, id: string): string {
  const flash = flashes.get(id);
  return flash ? ` is-flash tone-${flash.tone}` : '';
}

function handleNodeKeyDown(event: KeyboardEvent, onActivate: () => void): void {
  if (event.key === 'Enter' || event.key === ' ') {
    event.preventDefault();
    onActivate();
  }
}

function resolveCounterModelName(node: VizCounterNode, scene: VizScene, models: Map<string, ModelSummary>): string {
  const [variant = node.label, role = ''] = node.id.slice('model:'.length).split('|');
  if (node.datasetId) {
    if (role) {
      const exact = resolveModelSummary(models, node.datasetId, `${variant}:${role}`);
      if (exact?.served_model_tag) return exact.served_model_tag;
      if (exact?.display_name) return exact.display_name;
    }
    const direct = resolveModelSummary(models, node.datasetId, variant);
    if (direct?.served_model_tag) return direct.served_model_tag;
    if (direct?.display_name) return direct.display_name;
  }
  for (const assignment of scene.assignments) {
    if (assignment.variant === variant) {
      const summary = resolveModelSummary(models, assignment.datasetId, variant);
      if (summary?.served_model_tag) return summary.served_model_tag;
      if (summary?.display_name) return summary.display_name;
    }
  }
  return node.label;
}

function selectedNodeTitle(selected: string, scene: VizScene, models: Map<string, ModelSummary>): string {
  if (selected === vizNode.gateway) return 'Gateway · PDP';
  if (selected === vizNode.graders) return 'Deterministic graders';
  if (selected.startsWith('assignment:')) {
    const assignment = scene.assignments.find((node) => node.id === selected);
    return assignment ? assignment.taskId : selected.slice('assignment:'.length);
  }
  if (selected.startsWith('layer:')) {
    const id = selected.slice('layer:'.length);
    return VIZ_LAYERS.find((layer) => layer.id === id)?.label ?? id;
  }
  if (selected.startsWith('seat:')) {
    const id = selected.slice('seat:'.length);
    const seat = VIZ_SEATS.find((item) => item.id === id);
    return seat ? `${seat.name} (${seat.office})` : id;
  }
  if (selected.startsWith('cap:')) {
    const id = selected.slice('cap:'.length);
    const capability = VIZ_CAPABILITIES.find((item) => item.id === id);
    return capability ? `${capability.label} capability` : id;
  }
  if (selected.startsWith('model:')) {
    const node = scene.models.find((item) => item.id === selected);
    const [variant = '', role = ''] = selected.slice('model:'.length).split('|');
    const name = node ? resolveCounterModelName(node, scene, models) : variant;
    return role ? `${name} · ${roleLabel(role)}` : name;
  }
  return selected.replace(/^[a-z]+:/, '');
}

function CounterNode({ node, at, kind, label, sub, flash, onSelect, selected }: {
  node: VizCounterNode; at: Point; kind: string; label: string; sub?: string; flash: string;
  onSelect: (id: string) => void; selected: boolean;
}) {
  const maxLabel = kind === 'judge' ? 15 : 24;
  const subText = sub ?? `${formatNumber(node.count)} done`;
  return (
    <g
      className={`viz-node viz-${kind}${flash}${selected ? ' is-selected' : ''}${node.fail > 0 ? ' has-fail' : ''}${node.deny > 0 ? ' has-deny' : ''}`}
      transform={`translate(${at.x},${at.y})`}
      role="button"
      tabIndex={0}
      aria-label={`${label}: ${node.count} completed`}
      aria-pressed={selected}
      onClick={() => onSelect(node.id)}
      onKeyDown={(event) => handleNodeKeyDown(event, () => onSelect(node.id))}
    >
      <title>{`${label} — ${subText}`}</title>
      <circle className="viz-node-halo" r={17} />
      <circle className="viz-node-core" r={10} />
      <text className="viz-node-label" x={18} y={-3}>{shortLabel(label, maxLabel)}</text>
      <text className="viz-node-sub" x={18} y={11}>{shortLabel(subText, kind === 'judge' ? 16 : 26)}</text>
      <text className="viz-node-count" y={4} textAnchor="middle">{node.count > 99 ? '99+' : node.count}</text>
    </g>
  );
}

function AssignmentNode({ node, at, flash, onSelect, selected }: {
  node: VizAssignmentNode; at: Point; flash: string; onSelect: (id: string) => void; selected: boolean;
}) {
  const roleText = node.role ? roleLabel(node.role) : '—';
  return (
    <g
      className={`viz-node viz-assignment status-${node.status}${flash}${selected ? ' is-selected' : ''}`}
      transform={`translate(${at.x},${at.y})`}
      role="button"
      tabIndex={0}
      aria-label={`Assignment ${node.taskId}, ${node.role ? roleLabel(node.role) : 'role unknown'}, ${node.status}`}
      aria-pressed={selected}
      onClick={() => onSelect(node.id)}
      onKeyDown={(event) => handleNodeKeyDown(event, () => onSelect(node.id))}
    >
      <title>{`${node.taskId} (${roleText} · ${node.status})`}</title>
      <rect className="viz-assignment-card" x={-104} y={-17} width={208} height={34} />
      <circle className="viz-assignment-dot" cx={-90} cy={0} r={5} />
      <text className="viz-node-label" x={-78} y={-3}>{shortLabel(node.taskId, 25)}</text>
      <text className="viz-node-sub" x={-78} y={11}>{roleText} · {node.status}</text>
    </g>
  );
}

function SceneDetail({ selected, events, scene, models, onClose }: {
  selected: string; events: LiveEvent[]; scene: VizScene;
  models: Map<string, ModelSummary>; onClose: () => void;
}) {
  const matches = useMemo(() => vizTimeline(events)
    .filter(({ event, signal }) => signalRoute(event, signal).includes(selected))
    .slice(-8)
    .reverse(), [events, selected]);
  const assignment = scene.assignments.find((node) => node.id === selected);
  const title = selectedNodeTitle(selected, scene, models);
  const model = assignment?.variant ? resolveModelSummary(models, assignment.datasetId, assignment.variant) : undefined;
  return (
    <aside className="viz-detail" aria-label="Selected node">
      <div className="viz-detail-head">
        <strong>{title}</strong>
        <button type="button" className="viz-detail-close" onClick={onClose} aria-label="Close node details">×</button>
      </div>
      {assignment ? (
        <p className="viz-detail-meta">
          {model?.served_model_tag ?? assignment.variant ?? 'model'} · {assignment.role ? roleLabel(assignment.role) : '—'} · {assignment.status}{' '}
          <Link to={`/evaluations/${assignment.datasetId}/${assignment.runId}/assignments/${assignment.assignmentId}`}>Evidence</Link>
        </p>
      ) : null}
      {matches.length === 0 ? <p className="viz-detail-empty">No feed events through this node yet.</p> : (
        <ol className="viz-detail-list">
          {matches.map(({ event, signal }) => (
            <li key={eventKey(event)} data-tone={signalTone(signal)}>
              <span>{signalSummary(event, signal)}</span>
              <time dateTime={event.observed_at}>{formatEventTime(event.observed_at)}</time>
            </li>
          ))}
        </ol>
      )}
    </aside>
  );
}

function roleText(role: string | undefined): string {
  return role ? roleLabel(role) : 'model';
}

function stat(value: number): string {
  return formatNumber(value);
}

function addSeenKey(set: Set<string>, key: string): void {
  set.add(key);
  if (set.size > MAX_SEEN_KEYS) {
    const oldest = set.values().next().value;
    if (oldest !== undefined) set.delete(oldest);
  }
}

export function LiveVisualize({ events, showTextDefault = false, onShowTextChange }: {
  events: LiveEvent[];
  /** Whether the optional event text stream starts shown (off by default). */
  showTextDefault?: boolean;
  /** Told when the viewer shows or hides the event text, so a parent can keep the choice. */
  onShowTextChange?: (shown: boolean) => void;
}) {
  const models = useStoreState((state) => state.models);
  const [replayEvents, setReplayEvents] = useState<LiveEvent[] | null>(null);
  const sceneEvents = replayEvents ?? events;
  const replayEventsRef = useRef(replayEvents);
  const scene = useMemo(() => buildVizScene(sceneEvents), [sceneEvents]);
  const positions = useMemo(() => layoutScene(scene), [scene]);
  const [pulses, setPulses] = useState<Pulse[]>([]);
  const [flashes, setFlashes] = useState<Map<string, Flash>>(() => new Map());
  const [ticker, setTicker] = useState<TickerEntry[]>([]);
  // The event text stream is optional and off by default: the scene is the view,
  // and no ticker work runs while the text is hidden.
  const [showText, setShowText] = useState(showTextDefault);
  const showTextRef = useRef(showText);
  const [selected, setSelected] = useState<string | null>(null);
  const seen = useRef<Set<string> | null>(null);
  const pulseSeq = useRef(0);
  const eventsRef = useRef(events);
  const reducedMotion = usePrefersReducedMotion();
  const reducedMotionRef = useRef(reducedMotion);
  const pendingTimers = useRef<Set<ReturnType<typeof setTimeout>>>(new Set());
  const [replayProgress, setReplayProgress] = useState<{ done: number; total: number } | null>(null);

  useEffect(() => {
    eventsRef.current = events;
  }, [events]);

  useEffect(() => {
    replayEventsRef.current = replayEvents;
  }, [replayEvents]);

  useEffect(() => {
    reducedMotionRef.current = reducedMotion;
  }, [reducedMotion]);

  const clearPendingTimers = useCallback(() => {
    for (const timer of pendingTimers.current) clearTimeout(timer);
    pendingTimers.current.clear();
  }, []);

  const scheduleTimer = useCallback((fn: () => void, delayMs: number) => {
    const handle = setTimeout(() => {
      pendingTimers.current.delete(handle);
      fn();
    }, delayMs);
    pendingTimers.current.add(handle);
    return handle;
  }, []);

  const toggleSelect = useCallback((id: string) => {
    setSelected((current) => (current === id ? null : id));
  }, []);

  useEffect(() => {
    if (!selected) return;
    const onKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.key === 'Escape') setSelected(null);
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [selected]);

  /** Send one pulse for a feed event and note it in the ticker. */
  const emitSignal = useCallback((event: LiveEvent, signal: VizSignal, layoutPositions: Map<string, Point>) => {
    const tone = signalTone(signal);
    const at = Date.now();
    const path = pulsePath(signalRoute(event, signal), layoutPositions);
    const focus = signalFocus(event, signal);
    const capability = signalCapability(signal);
    pulseSeq.current += 1;
    const seq = pulseSeq.current;
    if (path && !reducedMotionRef.current) {
      setPulses((current) => [
        ...current.filter((pulse) => pulse.expiresAt > at),
        { id: seq, path, tone, durationMs: PULSE_MS, expiresAt: at + PULSE_MS },
      ].slice(-MAX_PULSES));
    }
    setFlashes((current) => {
      const next = new Map<string, Flash>();
      for (const [key, entry] of current) {
        if (entry.until > at) next.set(key, entry);
      }
      next.set(focus, { tone, seq, until: at + 1600 });
      if (capability) {
        next.set(vizNode.capability(capability), { tone, seq, until: at + 1200 });
      }
      if (signal.type === 'policy' || signal.type === 'vote' || signal.type === 'tool' || signal.type === 'model_turn') {
        next.set(vizNode.gateway, { tone: tone === 'deny' ? 'deny' : 'info', seq, until: at + 900 });
      }
      return next;
    });
    if (showTextRef.current) {
      setTicker((current) => [
        { key: `${eventKey(event)}:${seq}`, tone, text: signalSummary(event, signal), at: event.observed_at, href: eventHref(event) },
        ...current,
      ].slice(0, TICKER_LIMIT));
    }
  }, []);

  // Live: every feed event not seen before sends a pulse. The first render only
  // records what is already buffered, so history does not replay on open.
  useEffect(() => {
    if (replayEvents !== null) return;
    const timeline = vizTimeline(events);
    if (seen.current === null) {
      const initial = new Set<string>();
      for (const { event } of timeline) addSeenKey(initial, eventKey(event));
      seen.current = initial;
      if (showTextRef.current) setTicker(tickerFromTimeline(timeline));
      return;
    }
    const fresh = timeline.filter(({ event }) => !seen.current!.has(eventKey(event)));
    if (fresh.length === 0) return;
    for (const { event } of fresh) addSeenKey(seen.current, eventKey(event));
    fresh.slice(-24).forEach(({ event, signal }, index) => {
      if (index === 0) emitSignal(event, signal, positions);
      else scheduleTimer(() => emitSignal(event, signal, positions), index * 70);
    });
  }, [events, replayEvents, positions, emitSignal, scheduleTimer]);

  // Run expiry pruning only while pulses or flashes are active (0 CPU while idle).
  const hasTransientMotion = pulses.length > 0 || flashes.size > 0;
  useEffect(() => {
    if (!hasTransientMotion) return;
    const interval = setInterval(() => {
      const at = Date.now();
      setPulses((current) => (current.some((pulse) => pulse.expiresAt <= at) ? current.filter((pulse) => pulse.expiresAt > at) : current));
      setFlashes((current) => {
        let expired = false;
        for (const entry of current.values()) {
          if (entry.until <= at) { expired = true; break; }
        }
        if (!expired) return current;
        const next = new Map<string, Flash>();
        for (const [key, entry] of current) {
          if (entry.until > at) next.set(key, entry);
        }
        return next;
      });
    }, 200);
    return () => clearInterval(interval);
  }, [hasTransientMotion]);

  useEffect(() => () => clearPendingTimers(), [clearPendingTimers]);

  const stopReplay = useCallback(() => {
    clearPendingTimers();
    const liveTimeline = vizTimeline(eventsRef.current);
    const nextSeen = new Set<string>();
    for (const { event } of liveTimeline) addSeenKey(nextSeen, eventKey(event));
    seen.current = nextSeen;
    setReplayEvents(null);
    setReplayProgress(null);
    setPulses([]);
    setFlashes(new Map());
    setTicker(showTextRef.current ? tickerFromTimeline(liveTimeline) : []);
  }, [clearPendingTimers]);

  const toggleText = useCallback(() => {
    const next = !showTextRef.current;
    showTextRef.current = next;
    setShowText(next);
    onShowTextChange?.(next);
    // Seed from the events the scene shows now; hiding drops the entries.
    setTicker(next ? tickerFromTimeline(vizTimeline(replayEventsRef.current ?? eventsRef.current)) : []);
  }, [onShowTextChange]);

  function startReplay(): void {
    const timeline = vizTimeline(events);
    if (timeline.length === 0) return;
    clearPendingTimers();
    setPulses([]);
    setFlashes(new Map());
    if (showTextRef.current) setTicker([]);
    setReplayEvents([]);
    let index = 0;
    const step = () => {
      const entry = timeline[index];
      if (!entry) {
        setReplayProgress({ done: timeline.length, total: timeline.length });
        scheduleTimer(() => stopReplay(), 2500);
        return;
      }
      const played = timeline.slice(0, index + 1).map(({ event }) => event);
      const stepPositions = layoutScene(buildVizScene(played));
      setReplayEvents(played);
      setReplayProgress({ done: index + 1, total: timeline.length });
      emitSignal(entry.event, entry.signal, stepPositions);
      const next = timeline[index + 1];
      index += 1;
      const gap = next ? Date.parse(next.event.observed_at) - Date.parse(entry.event.observed_at) : 0;
      const delay = next
        ? Math.min(REPLAY_MAX_GAP_MS, Math.max(REPLAY_MIN_GAP_MS, Number.isFinite(gap) ? gap / 4 : REPLAY_MIN_GAP_MS))
        : 2500;
      scheduleTimer(next ? step : () => stopReplay(), delay);
    };
    step();
  }

  const totals = scene.totals;
  const quorum = scene.round?.quorum;
  const roundApprovals = scene.round ? Object.values(scene.round.outcomes).filter((outcome) => outcome === 'approve').length : 0;
  const hasActivity = totals.events > 0;

  // Show the callout banner for the most recent active denied layer so simultaneous
  // blocks on two rings never stack illegible text at the same coordinates.
  let latestBlockedLayerId: string | undefined;
  let latestBlockedSeq = -1;
  for (const layer of VIZ_LAYERS) {
    const flash = flashes.get(vizNode.layer(layer.id));
    if (flash && flash.tone === 'deny' && flash.seq > latestBlockedSeq) {
      latestBlockedSeq = flash.seq;
      latestBlockedLayerId = layer.id;
    }
  }

  return (
    <div className="viz" data-testid="live-visualize">
      <div className="viz-hud" role="list" aria-label="Platform totals from the feed">
        <div className="viz-stat" role="listitem"><span>Runs live</span><strong>{stat(totals.runsActive)}</strong><small>{stat(totals.runs)} seen</small></div>
        <div className="viz-stat" role="listitem"><span>Assignments running</span><strong>{stat(totals.assignmentsRunning)}</strong></div>
        <div className="viz-stat" role="listitem"><span>Model turns</span><strong>{stat(totals.modelTurns)}</strong><small>{stat(totals.tokens)} tok out</small></div>
        <div className="viz-stat" role="listitem"><span>Tool calls</span><strong>{stat(totals.toolCalls)}</strong></div>
        <div className="viz-stat" role="listitem"><span>Policy decisions</span><strong>{stat(totals.policyAllowed + totals.policyDenied)}</strong><small>{stat(totals.policyDenied)} denied</small></div>
        <div className="viz-stat tone-deny" role="listitem"><span>Doctrine blocks</span><strong>{stat(totals.doctrineBlocks)}</strong></div>
        <div className="viz-stat" role="listitem"><span>Tribunal votes</span><strong>{stat(totals.votes)}</strong><small>{stat(totals.votesApprove)} approve · {stat(totals.votesDeny)} deny</small></div>
        <div className="viz-stat" role="listitem"><span>Judgments</span><strong>{stat(totals.judgments)}</strong><small>{stat(scene.grades.pass)} checks passed</small></div>
      </div>

      <div className="viz-stage">
        <svg
          className="viz-scene"
          viewBox={`0 0 ${WIDTH} ${HEIGHT}`}
          role="img"
          aria-label={`ztd in motion: ${totals.events} feed events, ${scene.assignments.length} assignments, ${scene.models.length} models, ${scene.tools.length} tools`}
          preserveAspectRatio="xMidYMid meet"
        >
          <defs>
            <radialGradient id="viz-core-gradient">
              <stop offset="0%" className="viz-core-stop-inner" />
              <stop offset="55%" className="viz-core-stop-mid" />
              <stop offset="100%" className="viz-core-stop-outer" />
            </radialGradient>
            <filter id="viz-glow" x="-50%" y="-50%" width="200%" height="200%">
              <feGaussianBlur stdDeviation="3.5" result="blur" />
              <feMerge><feMergeNode in="blur" /><feMergeNode in="SourceGraphic" /></feMerge>
            </filter>
            <pattern id="viz-grid" width="40" height="40" patternUnits="userSpaceOnUse">
              <path d="M40 0H0V40" fill="none" className="viz-grid-line" />
            </pattern>
          </defs>
          <rect width={WIDTH} height={HEIGHT} className="viz-bg" />
          <rect width={WIDTH} height={HEIGHT} fill="url(#viz-grid)" />

          {/* Static wiring: the routes work can take. */}
          <g className="viz-wires" aria-hidden="true">
            {VIZ_SEATS.map((seat) => {
              const at = positions.get(vizNode.seat(seat.id))!;
              return <line key={seat.id} x1={CENTER.x} y1={CENTER.y} x2={at.x} y2={at.y} />;
            })}
            {VIZ_CAPABILITIES.map((capability) => {
              const at = positions.get(vizNode.capability(capability.id))!;
              return <line key={capability.id} x1={CENTER.x} y1={CENTER.y} x2={at.x} y2={at.y} />;
            })}
            {scene.models.map((node) => {
              const from = positions.get(vizNode.capability('inference'))!;
              const to = positions.get(node.id)!;
              return <line key={node.id} x1={from.x} y1={from.y} x2={to.x} y2={to.y} />;
            })}
            {scene.tools.map((node) => {
              const capability = capabilityForTool(node.label);
              const from = positions.get(vizNode.capability(capability))!;
              const to = positions.get(node.id)!;
              return <line key={node.id} x1={from.x} y1={from.y} x2={to.x} y2={to.y} />;
            })}
            {scene.judges.map((node) => {
              const from = positions.get(vizNode.capability('inference'))!;
              const to = positions.get(node.id)!;
              return <line key={node.id} x1={from.x} y1={from.y} x2={to.x} y2={to.y} />;
            })}
            {(() => {
              const to = positions.get(vizNode.graders)!;
              return <line x1={CENTER.x} y1={CENTER.y} x2={to.x} y2={to.y} />;
            })()}
            {scene.assignments.map((node) => {
              const at = positions.get(node.id)!;
              return <line key={node.id} x1={at.x + 104} y1={at.y} x2={CENTER.x} y2={CENTER.y} className={`status-${node.status}`} />;
            })}
          </g>

          {/* Gateway core and its governance layers. */}
          <g className={`viz-gateway${flashClass(flashes, vizNode.gateway)}`} transform={`translate(${CENTER.x},${CENTER.y})`}>
            <circle r={RING_BASE + RING_STEP * VIZ_LAYERS.length + 10} fill="url(#viz-core-gradient)" className="viz-gateway-aura" />
            {VIZ_LAYERS.map((layer, index) => {
              const stats = scene.layers[layer.id];
              const radius = RING_BASE + RING_STEP * index;
              const flash = flashClass(flashes, vizNode.layer(layer.id));
              return (
                <g key={layer.id} className={`viz-layer${flash}${stats.denied > 0 ? ' has-deny' : ''}`}>
                  <circle r={radius} className="viz-layer-ring" />
                  <circle r={radius} className="viz-layer-spin" style={{ animationDuration: `${18 + index * 6}s` }} />
                  <circle className="viz-layer-anchor" cx={radius * Math.cos(layerAngle(index))} cy={radius * Math.sin(layerAngle(index))} r={2.5} />
                  <text className="viz-layer-label" x={(radius + 4) * Math.cos(layerAngle(index) - 0.09)} y={(radius + 4) * Math.sin(layerAngle(index) - 0.09)} textAnchor="middle">
                    {layer.short}
                  </text>
                </g>
              );
            })}
            <g
              className={`viz-node viz-gateway-hit${selected === vizNode.gateway ? ' is-selected' : ''}`}
              role="button"
              tabIndex={0}
              aria-label={`Gateway: ${totals.policyAllowed + totals.policyDenied} policy decisions`}
              aria-pressed={selected === vizNode.gateway}
              onClick={() => toggleSelect(vizNode.gateway)}
              onKeyDown={(event) => handleNodeKeyDown(event, () => toggleSelect(vizNode.gateway))}
            >
              <circle r={RING_BASE - 12} className="viz-gateway-core" filter="url(#viz-glow)" />
              <text className="viz-gateway-title" y={-6} textAnchor="middle">GATEWAY</text>
              <text className="viz-gateway-sub" y={10} textAnchor="middle">PDP · L1–L5</text>
            </g>
          </g>

          {/* Last doctrine/policy block, called out at the ring it happened on. */}
          {VIZ_LAYERS.map((layer, index) => {
            const stats = scene.layers[layer.id];
            const flash = flashes.get(vizNode.layer(layer.id));
            if (!flash || flash.tone !== 'deny') return null;
            const radius = RING_BASE + RING_STEP * index;
            return (
              <g key={`block-${layer.id}-${flash.seq}`} className="viz-block" transform={`translate(${CENTER.x},${CENTER.y})`}>
                <circle r={radius} className="viz-block-wave" />
                {layer.id === latestBlockedLayerId ? (
                  <text className="viz-block-label" y={RING_BASE + RING_STEP * VIZ_LAYERS.length + 22} textAnchor="middle">
                    BLOCKED · {layer.label}{stats.lastCode ? ` · ${stats.lastCode}` : ''}{stats.lastTool ? ` · ${stats.lastTool}` : ''}
                  </text>
                ) : null}
              </g>
            );
          })}

          {/* Governance readout: decisions the feed published per layer. */}
          <g className="viz-governance" aria-label="Governance decisions by layer">
            <text className="viz-section-label" x={CENTER.x} y={622} textAnchor="middle">GOVERNANCE DECISIONS</text>
            {VIZ_LAYERS.map((layer, index) => {
              const stats = scene.layers[layer.id];
              const layerNodeId = vizNode.layer(layer.id);
              const x = CENTER.x + (index - (VIZ_LAYERS.length - 1) / 2) * 92;
              return (
                <g
                  key={layer.id}
                  className={`viz-node viz-gov-cell${stats.denied > 0 ? ' has-deny' : ''}${flashClass(flashes, layerNodeId)}${selected === layerNodeId ? ' is-selected' : ''}`}
                  transform={`translate(${x},648)`}
                  role="button"
                  tabIndex={0}
                  aria-label={`${layer.label}: ${stats.allowed} allowed, ${stats.denied} denied`}
                  aria-pressed={selected === layerNodeId}
                  onClick={() => toggleSelect(layerNodeId)}
                  onKeyDown={(event) => handleNodeKeyDown(event, () => toggleSelect(layerNodeId))}
                >
                  <rect x={-43} y={-15} width={86} height={34} className="viz-gov-box" />
                  <text className="viz-node-label" y={-1} textAnchor="middle">{layer.label}</text>
                  <text className="viz-node-sub" y={13} textAnchor="middle">
                    {layer.id === 'l2_tribunal' && stats.allowed + stats.denied === 0 && scene.totals.voteRounds > 0
                      ? `${scene.totals.voteRounds} ${scene.totals.voteRounds === 1 ? 'round' : 'rounds'}`
                      : `${stats.allowed}✓ ${stats.denied}✕`}
                  </text>
                </g>
              );
            })}
          </g>

          {/* Tribunal seats. */}
          <g className="viz-tribunal">
            <text className="viz-section-label" x={CENTER.x} y={44} textAnchor="middle">
              TRIBUNAL · L2 CONSENSUS{quorum ? ` · LAST ROUND ${roundApprovals} APPROVE, QUORUM ${quorum}` : ''}{scene.round?.modelTag ? ` · ${scene.round.modelTag}` : ''}
            </text>
            {VIZ_SEATS.map((seat) => {
              const seatNodeId = vizNode.seat(seat.id);
              const at = positions.get(seatNodeId)!;
              const stats = scene.seats[seat.id];
              const roundOutcome = scene.round?.outcomes[seat.id];
              return (
                <g
                  key={seat.id}
                  className={`viz-node viz-seat vote-${roundOutcome ?? 'none'}${flashClass(flashes, seatNodeId)}${selected === seatNodeId ? ' is-selected' : ''}`}
                  transform={`translate(${at.x},${at.y})`}
                  role="button"
                  tabIndex={0}
                  aria-label={`${seat.name}: ${stats.approve} approve, ${stats.deny} deny`}
                  aria-pressed={selected === seatNodeId}
                  onClick={() => toggleSelect(seatNodeId)}
                  onKeyDown={(event) => handleNodeKeyDown(event, () => toggleSelect(seatNodeId))}
                >
                  <circle className="viz-node-halo" r={26} />
                  <circle className="viz-seat-core" r={18} />
                  <text className="viz-seat-symbol" y={6} textAnchor="middle">{seat.symbol}</text>
                  <text className="viz-node-label" y={40} textAnchor="middle">{seat.name}</text>
                  <text className="viz-node-sub" y={53} textAnchor="middle">{stats.approve}✓ {stats.deny}✕</text>
                </g>
              );
            })}
          </g>

          {/* Operator capabilities. */}
          <text className="viz-section-label" x={960} y={150} textAnchor="middle">OPERATOR CAPABILITIES</text>
          {VIZ_CAPABILITIES.map((capability) => {
            const capNodeId = vizNode.capability(capability.id);
            const at = positions.get(capNodeId)!;
            const stats = scene.capabilities[capability.id];
            return (
              <g
                key={capability.id}
                className={`viz-node viz-capability cap-${capability.id}${flashClass(flashes, capNodeId)}${stats.count === 0 ? ' is-idle' : ''}${selected === capNodeId ? ' is-selected' : ''}`}
                transform={`translate(${at.x},${at.y})`}
                role="button"
                tabIndex={0}
                aria-label={`${capability.label} capability: ${stats.count} completed`}
                aria-pressed={selected === capNodeId}
                onClick={() => toggleSelect(capNodeId)}
                onKeyDown={(event) => handleNodeKeyDown(event, () => toggleSelect(capNodeId))}
              >
                <polygon className="viz-capability-shape" points="0,-30 26,-15 26,15 0,30 -26,15 -26,-15" />
                <text className="viz-capability-title" y={-2} textAnchor="middle">{capability.label.toUpperCase()}</text>
                <text className="viz-capability-count" y={13} textAnchor="middle">{stat(stats.count)}</text>
                <title>{`${capability.label} capability: ${capability.detail}. ${stats.count} completed, ${stats.fail} failed, ${stats.deny} denied.`}</title>
              </g>
            );
          })}

          <text className="viz-section-label" x={1060} y={78}>MODELS</text>
          {scene.models.map((node) => (
            <CounterNode
              key={node.id}
              node={node}
              at={positions.get(node.id)!}
              kind="model"
              label={resolveCounterModelName(node, scene, models)}
              sub={`${roleText(node.detail)} · ${node.count} ${node.count === 1 ? 'turn' : 'turns'}`}
              flash={flashClass(flashes, node.id)}
              onSelect={toggleSelect}
              selected={selected === node.id}
            />
          ))}
          <text className="viz-section-label" x={1060} y={388}>TOOLS</text>
          {scene.tools.map((node) => (
            <CounterNode
              key={node.id}
              node={node}
              at={positions.get(node.id)!}
              kind="tool"
              label={node.label}
              sub={`${node.detail ?? 'tool'} · ${node.count} ${node.count === 1 ? 'call' : 'calls'}`}
              flash={flashClass(flashes, node.id)}
              onSelect={toggleSelect}
              selected={selected === node.id}
            />
          ))}
          {scene.judges.length > 0 ? <text className="viz-section-label" x={270} y={690}>JUDGES</text> : null}
          {scene.judges.map((node) => (
            <CounterNode
              key={node.id}
              node={node}
              at={positions.get(node.id)!}
              kind="judge"
              label={node.label}
              sub={`${node.count} ${node.count === 1 ? 'verdict' : 'verdicts'}`}
              flash={flashClass(flashes, node.id)}
              onSelect={toggleSelect}
              selected={selected === node.id}
            />
          ))}
          <g
            className={`viz-node viz-graders${scene.grades.fail > 0 ? ' has-fail' : ''}${flashClass(flashes, vizNode.graders)}${selected === vizNode.graders ? ' is-selected' : ''}`}
            transform={`translate(${positions.get(vizNode.graders)!.x},${positions.get(vizNode.graders)!.y})`}
            role="button"
            tabIndex={0}
            aria-label={`Deterministic graders: ${scene.grades.pass} passed, ${scene.grades.fail} failed`}
            aria-pressed={selected === vizNode.graders}
            onClick={() => toggleSelect(vizNode.graders)}
            onKeyDown={(event) => handleNodeKeyDown(event, () => toggleSelect(vizNode.graders))}
          >
            <rect className="viz-graders-box" x={-44} y={-16} width={88} height={32} />
            <text className="viz-node-label" y={-2} textAnchor="middle">GRADERS</text>
            <text className="viz-node-sub" y={11} textAnchor="middle">{scene.grades.pass}✓ {scene.grades.fail}✕</text>
          </g>

          <text className="viz-section-label" x={130} y={104} textAnchor="middle">ASSIGNMENTS</text>
          {scene.assignments.map((node) => (
            <AssignmentNode
              key={node.id}
              node={node}
              at={positions.get(node.id)!}
              flash={flashClass(flashes, node.id)}
              onSelect={toggleSelect}
              selected={selected === node.id}
            />
          ))}

          {/* Pulses: one per feed event, along the route that work took. */}
          <g className="viz-pulses" aria-hidden="true">
            {pulses.map((pulse) => (
              <g key={pulse.id} className={`viz-pulse tone-${pulse.tone}`}>
                <path d={pulse.path} pathLength={1} className="viz-pulse-trail" style={{ animationDuration: `${pulse.durationMs}ms` }} />
                <circle r={4.5} filter="url(#viz-glow)">
                  <animateMotion dur={`${pulse.durationMs}ms`} path={pulse.path} fill="freeze" />
                </circle>
              </g>
            ))}
          </g>

          {!hasActivity ? (
            <text className="viz-empty" x={CENTER.x} y={HEIGHT - 26} textAnchor="middle">
              Waiting for evaluation activity. Pulses start when the feed delivers events.
            </text>
          ) : null}
        </svg>

        {selected ? (
          <SceneDetail selected={selected} events={sceneEvents} scene={scene} models={models} onClose={() => setSelected(null)} />
        ) : null}
      </div>

      <div className="viz-footer">
        <div className="viz-controls">
          {replayEvents !== null ? (
            <>
              <button type="button" className="stream-view-btn" onClick={stopReplay}>Back to live</button>
              <span className="viz-replay-note" role="status">
                Replaying recorded feed events {replayProgress ? `${replayProgress.done}/${replayProgress.total}` : ''}
              </span>
            </>
          ) : (
            <button type="button" className="stream-view-btn" onClick={startReplay} disabled={!hasActivity}>Replay buffered events</button>
          )}
          <button type="button" className="stream-view-btn" aria-pressed={showText} onClick={toggleText}>
            {showText ? 'Hide event text' : 'Show event text'}
          </button>
          {reducedMotion ? <span className="viz-replay-note">Reduced motion: nodes flash without pulses.</span> : null}
        </div>
        {showText ? (
          <>
            <ol className="viz-ticker" aria-label="Latest feed events" aria-live="polite">
              {ticker.map((entry) => (
                <li key={entry.key} data-tone={entry.tone}>
                  <span className="viz-ticker-symbol" aria-hidden="true">{TONE_SYMBOL[entry.tone]}</span>
                  {entry.href ? <Link to={entry.href}>{entry.text}</Link> : <span>{entry.text}</span>}
                  <time dateTime={entry.at}>{formatEventTime(entry.at)}</time>
                </li>
              ))}
            </ol>
            <p className="viz-legend">
              Every pulse is one published feed event: model turns, tool calls, L1–L4 policy decisions, Tribunal votes, judge verdicts and deterministic grades.
              Work sits on the Operator capability that executes it; the public feed does not name Operator instances.
            </p>
          </>
        ) : null}
      </div>
    </div>
  );
}
