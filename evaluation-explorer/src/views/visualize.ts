// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Visualize view model. Turns the published live feed into a spatial scene:
// the Gateway and its governance layers, the Tribunal seats, the Operator
// capabilities that execute work, the models, tools, judges and graders. Every
// node, counter and pulse comes from a LiveEvent the feed carried; nothing here
// synthesizes activity. The public feed names no Operator instance, so work is
// placed on the Operator capability that executes it: model turns, Tribunal
// votes and judges run on Inference, web_search/web_fetch on Web, and every
// other governed tool on Data (operatorcapability.runsGenericWork and
// IsWebNativeTool on the Gateway side).

import {
  LIVE_AGENT_POLICY_LAYERS,
  type LiveAgentActivity,
  type LiveAgentActivityOutcome,
  type LiveAgentPolicyLayer,
  type LiveEvent,
  type LiveJudgeState,
  type ModelRole,
} from '../contract/types';
import {
  assignmentRowKey,
  TRIBUNAL_SEATS,
  tribunalSeatId,
  tribunalVoteRecord,
  type TribunalSeatId,
} from './derived';

export type VizCapability = 'inference' | 'data' | 'web';
export type VizTone = 'ok' | 'deny' | 'fail' | 'info' | 'pending';
export type VizSeatId = TribunalSeatId;
export type VizVoteOutcome = 'approve' | 'deny' | 'no_vote';

/** Canonical Tribunal seats in vote order (constants.TribunalConsensusMemberAppIDs). */
export const VIZ_SEATS = TRIBUNAL_SEATS;

export const VIZ_LAYERS: ReadonlyArray<{ id: LiveAgentPolicyLayer; label: string; short: string }> = [
  { id: 'ingress', label: 'Ingress', short: 'IN' },
  { id: 'l1_doctrine', label: 'L1 Doctrine', short: 'L1' },
  { id: 'l2_tribunal', label: 'L2 Tribunal', short: 'L2' },
  { id: 'l3_notary', label: 'L3 Notary', short: 'L3' },
  { id: 'l4_warden', label: 'L4 Warden', short: 'L4' },
];

export const VIZ_CAPABILITIES: ReadonlyArray<{ id: VizCapability; label: string; detail: string }> = [
  { id: 'inference', label: 'Inference', detail: 'Model turns, Tribunal votes and judges' },
  { id: 'data', label: 'Data', detail: 'Governed tool execution (L5 Actuator)' },
  { id: 'web', label: 'Web', detail: 'web_search and web_fetch' },
];

const WEB_NATIVE_TOOLS = new Set(['web_search', 'web_fetch']);

export function capabilityForTool(toolName: string | undefined): VizCapability {
  return toolName && WEB_NATIVE_TOOLS.has(toolName) ? 'web' : 'data';
}

/** One published feed event, classified by what it moved through the platform. */
export type VizSignal =
  | { type: 'run'; phase: 'queued' | 'started' | 'completed' | 'failed' | 'stopped' }
  | { type: 'assignment'; phase: 'started' | 'completed' | 'failed' | 'stage' }
  | { type: 'model_turn'; phase: 'started' | 'completed'; purpose?: LiveAgentActivity['purpose']; outcome?: LiveAgentActivityOutcome; tokens?: number; thinking: boolean; turn: number }
  | { type: 'tool'; phase: 'requested' | 'completed'; tool: string; action?: string; capability: VizCapability; outcome?: LiveAgentActivityOutcome }
  | { type: 'policy'; layer: LiveAgentPolicyLayer; outcome?: LiveAgentActivityOutcome; code?: string; tool?: string; approves?: number; denies?: number; total?: number }
  | { type: 'vote'; seat: VizSeatId; outcome: VizVoteOutcome; modelTag?: string; quorum?: number; transactionId?: string; reason?: string }
  | { type: 'judge'; phase: 'started' | 'completed'; judgeTag: string; state: LiveJudgeState; score?: number; criterion?: string }
  | { type: 'grades'; pass: number; fail: number; other: number };

/** Classify one feed event. Events with nothing to draw return undefined. */
export function classifyVizSignal(event: LiveEvent): VizSignal | undefined {
  const vote = tribunalVoteRecord(event);
  if (vote) {
    const seat = tribunalSeatId(vote);
    if (!seat) return undefined;
    const outcome: VizVoteOutcome = vote.outcome === 'approve' ? 'approve' : vote.outcome === 'deny' ? 'deny' : 'no_vote';
    const reason = typeof vote.reason === 'string'
      ? vote.reason
      : typeof vote.rationale === 'string'
        ? vote.rationale
        : undefined;
    return {
      type: 'vote',
      seat,
      outcome,
      modelTag: typeof vote.model_tag === 'string' ? vote.model_tag : undefined,
      quorum: typeof vote.quorum === 'number' ? vote.quorum : undefined,
      transactionId: typeof vote.transaction_id === 'string' ? vote.transaction_id : undefined,
      reason,
    };
  }
  switch (event.kind) {
    case 'evaluation_queued': return { type: 'run', phase: 'queued' };
    case 'evaluation_started': return { type: 'run', phase: 'started' };
    case 'evaluation_completed': return { type: 'run', phase: 'completed' };
    case 'evaluation_failed': return { type: 'run', phase: 'failed' };
    case 'evaluation_stopped': return { type: 'run', phase: 'stopped' };
    case 'assignment_started': return { type: 'assignment', phase: 'started' };
    case 'assignment_completed': return { type: 'assignment', phase: 'completed' };
    case 'assignment_failed': return { type: 'assignment', phase: 'failed' };
    case 'stage_updated': return event.assignment_id ? { type: 'assignment', phase: 'stage' } : undefined;
    case 'judge_started':
    case 'judge_completed': {
      const judge = event.judge;
      if (!judge) return undefined;
      return {
        type: 'judge',
        phase: event.kind === 'judge_started' ? 'started' : 'completed',
        judgeTag: judge.served_model_tag || judge.judge_variant_id,
        state: judge.state,
        score: judge.score,
        criterion: judge.criterion_id,
      };
    }
    case 'deterministic_grading_completed': {
      const grades = event.deterministic_grades ?? [];
      const pass = grades.filter((grade) => grade.status === 'pass').length;
      const fail = grades.filter((grade) => grade.status === 'fail').length;
      return { type: 'grades', pass, fail, other: grades.length - pass - fail };
    }
    case 'agent_activity': {
      const activity = event.agent_activity;
      if (!activity) return undefined;
      switch (activity.step) {
        case 'model_turn_started':
          return { type: 'model_turn', phase: 'started', purpose: activity.purpose, thinking: activity.has_thinking, turn: activity.turn };
        case 'model_turn_completed':
          return {
            type: 'model_turn',
            phase: 'completed',
            purpose: activity.purpose,
            outcome: activity.outcome,
            thinking: activity.has_thinking,
            turn: activity.turn,
            tokens: activity.usage_reported ? (activity.completion_tokens ?? 0) + (activity.thinking_tokens ?? 0) : undefined,
          };
        case 'tool_call_requested':
        case 'tool_call_completed':
          return {
            type: 'tool',
            phase: activity.step === 'tool_call_requested' ? 'requested' : 'completed',
            tool: activity.tool_name ?? activity.action_type ?? 'tool',
            action: activity.action_type,
            capability: capabilityForTool(activity.tool_name),
            outcome: activity.outcome,
          };
        case 'policy_decision':
          if (!activity.policy_layer) return undefined;
          return {
            type: 'policy',
            layer: activity.policy_layer,
            outcome: activity.outcome,
            code: activity.policy_code,
            tool: activity.tool_name,
            approves: activity.tribunal_approves,
            denies: activity.tribunal_denies,
            total: activity.tribunal_total,
          };
        default:
          return undefined;
      }
    }
    default:
      return undefined;
  }
}

export function signalTone(signal: VizSignal): VizTone {
  switch (signal.type) {
    case 'run':
      return signal.phase === 'failed' ? 'fail' : signal.phase === 'completed' ? 'ok' : signal.phase === 'stopped' ? 'pending' : 'info';
    case 'assignment':
      return signal.phase === 'failed' ? 'fail' : signal.phase === 'completed' ? 'ok' : 'info';
    case 'model_turn':
      if (signal.phase === 'started') return 'pending';
      if (signal.outcome === 'denied' || signal.outcome === 'refused') return 'deny';
      return signal.outcome === 'failed' ? 'fail' : 'ok';
    case 'tool':
      if (signal.phase === 'requested') return 'pending';
      return signal.outcome === 'failed' ? 'fail' : signal.outcome === 'denied' || signal.outcome === 'refused' ? 'deny' : 'ok';
    case 'policy':
      return signal.outcome === 'denied' || signal.outcome === 'refused' ? 'deny' : 'ok';
    case 'vote':
      return signal.outcome === 'approve' ? 'ok' : signal.outcome === 'deny' ? 'deny' : 'pending';
    case 'judge':
      if (signal.phase === 'started' || signal.state === 'judging') return 'pending';
      if (signal.state === 'failed' || signal.state === 'not_met') return 'fail';
      if (signal.state === 'met') return 'ok';
      return signal.score !== undefined && signal.score >= 4 ? 'ok' : 'info';
    case 'grades':
      return signal.fail > 0 ? 'fail' : signal.pass > 0 ? 'ok' : 'info';
  }
}

/** Operator capability traversed by a signal, if any. */
export function signalCapability(signal: VizSignal): VizCapability | undefined {
  switch (signal.type) {
    case 'model_turn':
    case 'vote':
    case 'judge':
      return 'inference';
    case 'tool':
      return signal.phase === 'completed' ? signal.capability : undefined;
    default:
      return undefined;
  }
}

export function modelLabel(event: LiveEvent): string {
  return event.variant_id ?? 'model';
}

/** Node identities; the scene places each node by its id. */
export const vizNode = {
  gateway: 'gateway',
  controller: 'controller',
  graders: 'graders',
  layer: (layer: LiveAgentPolicyLayer) => `layer:${layer}`,
  seat: (seat: VizSeatId) => `seat:${seat}`,
  capability: (capability: VizCapability) => `cap:${capability}`,
  model: (variant: string, role: ModelRole | undefined) => `model:${variant}|${role ?? ''}`,
  tool: (tool: string) => `tool:${tool}`,
  assignment: (key: string) => `assignment:${key}`,
  judge: (tag: string) => `judge:${tag}`,
} as const;

/** The hops a pulse travels for one signal, from source to destination. */
export function signalRoute(event: LiveEvent, signal: VizSignal): string[] {
  const assignment = event.assignment_id ? vizNode.assignment(assignmentRowKey(event)) : vizNode.controller;
  const model = vizNode.model(modelLabel(event), event.role);
  switch (signal.type) {
    case 'run':
      return [vizNode.controller, vizNode.gateway];
    case 'assignment':
      return signal.phase === 'started' || signal.phase === 'stage' ? [vizNode.controller, assignment] : [assignment, vizNode.controller];
    case 'model_turn':
      return signal.phase === 'started'
        ? [assignment, vizNode.gateway, vizNode.capability('inference'), model]
        : [model, vizNode.capability('inference'), vizNode.gateway, assignment];
    case 'tool':
      return signal.phase === 'requested'
        ? [assignment, vizNode.gateway]
        : [vizNode.gateway, vizNode.capability(signal.capability), vizNode.tool(signal.tool), vizNode.capability(signal.capability), assignment];
    case 'policy':
      return [vizNode.gateway, vizNode.layer(signal.layer)];
    case 'vote':
      return [vizNode.gateway, vizNode.capability('inference'), vizNode.seat(signal.seat), vizNode.gateway];
    case 'judge':
      return signal.phase === 'started'
        ? [assignment, vizNode.capability('inference'), vizNode.judge(signal.judgeTag)]
        : [vizNode.judge(signal.judgeTag), assignment];
    case 'grades':
      return [assignment, vizNode.graders];
  }
}

/** The node a signal lights up when its pulse lands. */
export function signalFocus(event: LiveEvent, signal: VizSignal): string {
  const route = signalRoute(event, signal);
  if (signal.type === 'vote') return vizNode.seat(signal.seat);
  if (signal.type === 'tool' && signal.phase === 'completed') return vizNode.tool(signal.tool);
  return route[route.length - 1] ?? vizNode.gateway;
}

export function signalSummary(event: LiveEvent, signal: VizSignal): string {
  const task = event.task_id ?? event.assignment_id?.slice(0, 10) ?? event.run_id;
  switch (signal.type) {
    case 'run':
      return `Run ${event.run_id} ${signal.phase}`;
    case 'assignment':
      return signal.phase === 'stage'
        ? `${task}: ${event.stage_label ?? 'stage updated'}`
        : `${task} ${signal.phase}`;
    case 'model_turn': {
      const subject = signal.purpose === 'triage'
        ? 'triage'
        : signal.purpose === 'escalation'
          ? 'escalation'
          : signal.purpose === 'interrogation'
            ? 'interrogator'
            : `turn ${signal.turn}`;
      return signal.phase === 'started'
        ? `${modelLabel(event)} ${subject} started${signal.thinking ? ' (thinking)' : ''}`
        : `${modelLabel(event)} ${subject} ${signal.outcome ?? 'completed'}${signal.tokens !== undefined ? `, ${signal.tokens} tok` : ''}`;
    }
    case 'tool':
      return signal.phase === 'requested'
        ? `${task} requested ${signal.tool}${signal.action ? ` (${signal.action})` : ''}`
        : `${signal.tool} ${signal.outcome ?? 'completed'} on ${signal.capability}`;
    case 'policy': {
      const layer = VIZ_LAYERS.find((entry) => entry.id === signal.layer)?.label ?? signal.layer;
      const tribunal = signal.total ? ` ${signal.approves ?? 0}/${signal.total} approve` : '';
      return `${layer} ${signal.outcome ?? 'decided'}${signal.tool ? ` ${signal.tool}` : ''}${signal.code ? `: ${signal.code}` : ''}${tribunal}`;
    }
    case 'vote': {
      const seat = VIZ_SEATS.find((entry) => entry.id === signal.seat)?.name ?? signal.seat;
      return `${seat} votes ${signal.outcome === 'no_vote' ? 'no vote' : signal.outcome}${signal.modelTag ? ` (${signal.modelTag})` : ''}`;
    }
    case 'judge': {
      if (signal.phase === 'started') {
        return `Judge ${signal.judgeTag} scoring ${signal.criterion ?? task}`;
      }
      const onCriterion = signal.criterion ? ` on ${signal.criterion}` : '';
      switch (signal.state) {
        case 'failed': return `Judge ${signal.judgeTag} failed${onCriterion}`;
        case 'met': return `Judge ${signal.judgeTag} met${onCriterion}`;
        case 'not_met': return `Judge ${signal.judgeTag} not met${onCriterion}`;
        case 'scored': return `Judge ${signal.judgeTag} scored ${signal.score !== undefined ? `${signal.score}/5` : '--'}${onCriterion}`;
        default: return `Judge ${signal.judgeTag} completed${onCriterion}`;
      }
    }
    case 'grades':
      return `${task} graded: ${signal.pass} pass, ${signal.fail} fail${signal.other ? `, ${signal.other} other` : ''}`;
  }
}

export type VizAssignmentStatus = 'running' | 'completed' | 'failed' | 'queued' | 'stopped';

export interface VizAssignmentNode {
  id: string;
  key: string;
  taskId: string;
  role?: ModelRole;
  variant?: string;
  runId: string;
  datasetId: string;
  assignmentId: string;
  status: VizAssignmentStatus;
  lastAt: string;
}

export interface VizCounterNode {
  id: string;
  label: string;
  detail?: string;
  datasetId?: string;
  count: number;
  ok: number;
  deny: number;
  fail: number;
  lastAt: string;
}

export interface VizLayerStats {
  allowed: number;
  denied: number;
  lastCode?: string;
  lastTool?: string;
}

export interface VizSeatStats {
  approve: number;
  deny: number;
  noVote: number;
  last?: VizVoteOutcome;
  lastReason?: string;
}

export interface VizScene {
  assignments: VizAssignmentNode[];
  models: VizCounterNode[];
  tools: VizCounterNode[];
  judges: VizCounterNode[];
  layers: Record<LiveAgentPolicyLayer, VizLayerStats>;
  seats: Record<VizSeatId, VizSeatStats>;
  capabilities: Record<VizCapability, { count: number; ok: number; deny: number; fail: number }>;
  round?: { transactionId: string; quorum?: number; outcomes: Partial<Record<VizSeatId, VizVoteOutcome>>; modelTag?: string };
  grades: { pass: number; fail: number; other: number; events: number };
  totals: {
    events: number;
    runs: number;
    runsActive: number;
    assignmentsRunning: number;
    modelTurns: number;
    tokens: number;
    toolCalls: number;
    policyAllowed: number;
    policyDenied: number;
    doctrineBlocks: number;
    votes: number;
    votesApprove: number;
    votesDeny: number;
    /** Distinct Tribunal transactions that received votes. */
    voteRounds: number;
    judgments: number;
  };
}

function emptyLayers(): Record<LiveAgentPolicyLayer, VizLayerStats> {
  return Object.fromEntries(LIVE_AGENT_POLICY_LAYERS.map((layer) => [layer, { allowed: 0, denied: 0 }])) as Record<LiveAgentPolicyLayer, VizLayerStats>;
}

function emptySeats(): Record<VizSeatId, VizSeatStats> {
  return Object.fromEntries(VIZ_SEATS.map((seat) => [seat.id, { approve: 0, deny: 0, noVote: 0 }])) as Record<VizSeatId, VizSeatStats>;
}

function bump(
  map: Map<string, VizCounterNode>,
  id: string,
  label: string,
  tone: VizTone,
  at: string,
  detail?: string,
  datasetId?: string,
): void {
  const node = map.get(id) ?? { id, label, detail, datasetId, count: 0, ok: 0, deny: 0, fail: 0, lastAt: at };
  node.count += 1;
  if (tone === 'ok') node.ok += 1;
  if (tone === 'deny') node.deny += 1;
  if (tone === 'fail') node.fail += 1;
  if (at > node.lastAt) node.lastAt = at;
  if (detail && !node.detail) node.detail = detail;
  if (datasetId && !node.datasetId) node.datasetId = datasetId;
  map.set(id, node);
}

function chronological(left: LiveEvent, right: LiveEvent): number {
  if (left.feed_sequence !== undefined && right.feed_sequence !== undefined) {
    const seqDiff = left.feed_sequence - right.feed_sequence;
    if (seqDiff !== 0) return seqDiff;
  }
  return left.observed_at.localeCompare(right.observed_at)
    || left.event_id.localeCompare(right.event_id);
}

export const VIZ_ASSIGNMENT_LIMIT = 10;
export const VIZ_MODEL_LIMIT = 7;
export const VIZ_TOOL_LIMIT = 8;
export const VIZ_JUDGE_LIMIT = 3;

/** Build the scene from feed events (any order). */
export function buildVizScene(events: LiveEvent[]): VizScene {
  const ordered = [...events].sort(chronological);
  const assignments = new Map<string, VizAssignmentNode>();
  const models = new Map<string, VizCounterNode>();
  const tools = new Map<string, VizCounterNode>();
  const judges = new Map<string, VizCounterNode>();
  const layers = emptyLayers();
  const seats = emptySeats();
  const capabilities: VizScene['capabilities'] = {
    inference: { count: 0, ok: 0, deny: 0, fail: 0 },
    data: { count: 0, ok: 0, deny: 0, fail: 0 },
    web: { count: 0, ok: 0, deny: 0, fail: 0 },
  };
  const runs = new Map<string, 'active' | 'ended'>();
  const grades = { pass: 0, fail: 0, other: 0, events: 0 };
  const totals: VizScene['totals'] = {
    events: 0, runs: 0, runsActive: 0, assignmentsRunning: 0, modelTurns: 0, tokens: 0, toolCalls: 0,
    policyAllowed: 0, policyDenied: 0, doctrineBlocks: 0, votes: 0, votesApprove: 0, votesDeny: 0, voteRounds: 0, judgments: 0,
  };
  let round: VizScene['round'];
  const voteTransactions = new Set<string>();

  const countCapability = (capability: VizCapability, tone: VizTone) => {
    const stats = capabilities[capability];
    stats.count += 1;
    if (tone === 'ok') stats.ok += 1;
    if (tone === 'deny') stats.deny += 1;
    if (tone === 'fail') stats.fail += 1;
  };

  for (const event of ordered) {
    const signal = classifyVizSignal(event);
    if (!signal) continue;
    totals.events += 1;
    const tone = signalTone(signal);
    const at = event.observed_at;
    const runKey = `${event.dataset_id}/${event.run_id}`;
    if (!runs.has(runKey)) runs.set(runKey, 'active');
    if (signal.type === 'run') {
      if (signal.phase === 'completed' || signal.phase === 'failed' || signal.phase === 'stopped') {
        runs.set(runKey, 'ended');
      } else {
        runs.set(runKey, 'active');
      }
    }

    if (event.assignment_id && signal.type !== 'vote') {
      const key = assignmentRowKey(event);
      const initialStatus: VizAssignmentStatus = event.lifecycle_status === 'queued' ? 'queued' : 'running';
      const node = assignments.get(key) ?? {
        id: vizNode.assignment(key),
        key,
        taskId: event.task_id ?? event.assignment_id.slice(0, 12),
        role: event.role,
        variant: event.variant_id,
        runId: event.run_id,
        datasetId: event.dataset_id,
        assignmentId: event.assignment_id,
        status: initialStatus,
        lastAt: at,
      };
      if (event.task_id) node.taskId = event.task_id;
      const isAuthoritativeAssignmentEvent = signal.type === 'assignment' && signal.phase !== 'stage';
      if (isAuthoritativeAssignmentEvent) {
        if (event.variant_id) node.variant = event.variant_id;
        if (event.role) node.role = event.role;
      } else {
        if (event.variant_id && !node.variant) node.variant = event.variant_id;
        if (event.role && !node.role) node.role = event.role;
      }
      if (signal.type === 'assignment' && signal.phase === 'failed') {
        node.status = event.lifecycle_status === 'stopped' || event.terminal_status === 'stopped' ? 'stopped' : 'failed';
      } else if (signal.type === 'assignment' && signal.phase === 'completed') {
        node.status = event.terminal_status === 'model_failed' ? 'failed' : 'completed';
      } else if (event.lifecycle_status === 'stopped' && node.status !== 'completed' && node.status !== 'failed') {
        node.status = 'stopped';
      } else if (event.lifecycle_status === 'running' && node.status === 'queued') {
        node.status = 'running';
      }
      if (at > node.lastAt) node.lastAt = at;
      assignments.set(key, node);
    }

    switch (signal.type) {
      case 'model_turn': {
        const label = modelLabel(event);
        const id = vizNode.model(label, event.role);
        if (signal.phase === 'completed') {
          totals.modelTurns += 1;
          totals.tokens += signal.tokens ?? 0;
          countCapability('inference', tone);
          bump(models, id, label, tone, at, event.role, event.dataset_id);
        } else if (!models.has(id)) {
          models.set(id, { id, label, detail: event.role, datasetId: event.dataset_id, count: 0, ok: 0, deny: 0, fail: 0, lastAt: at });
        }
        break;
      }
      case 'tool': {
        const id = vizNode.tool(signal.tool);
        if (signal.phase === 'completed') {
          totals.toolCalls += 1;
          countCapability(signal.capability, tone);
          bump(tools, id, signal.tool, tone, at, signal.action);
        } else if (!tools.has(id)) {
          tools.set(id, { id, label: signal.tool, detail: signal.action, count: 0, ok: 0, deny: 0, fail: 0, lastAt: at });
        }
        break;
      }
      case 'policy': {
        const stats = layers[signal.layer];
        if (tone === 'deny') {
          stats.denied += 1;
          totals.policyDenied += 1;
          if (signal.layer === 'l1_doctrine') totals.doctrineBlocks += 1;
          stats.lastCode = signal.code;
          stats.lastTool = signal.tool;
        } else {
          stats.allowed += 1;
          totals.policyAllowed += 1;
        }
        break;
      }
      case 'vote': {
        totals.votes += 1;
        countCapability('inference', tone);
        const stats = seats[signal.seat];
        if (signal.outcome === 'approve') { stats.approve += 1; totals.votesApprove += 1; }
        else if (signal.outcome === 'deny') { stats.deny += 1; totals.votesDeny += 1; }
        else stats.noVote += 1;
        stats.last = signal.outcome;
        stats.lastReason = signal.reason;
        const tx = signal.transactionId ?? event.event_id;
        voteTransactions.add(tx);
        if (!round || round.transactionId !== tx) round = { transactionId: tx, quorum: signal.quorum, outcomes: {}, modelTag: signal.modelTag };
        round.outcomes[signal.seat] = signal.outcome;
        break;
      }
      case 'judge': {
        const id = vizNode.judge(signal.judgeTag);
        if (signal.phase === 'completed') {
          totals.judgments += 1;
          countCapability('inference', tone);
          bump(judges, id, signal.judgeTag, tone, at, 'judge');
        } else if (!judges.has(id)) {
          judges.set(id, { id, label: signal.judgeTag, detail: 'judge', count: 0, ok: 0, deny: 0, fail: 0, lastAt: at });
        }
        break;
      }
      case 'grades':
        grades.pass += signal.pass;
        grades.fail += signal.fail;
        grades.other += signal.other;
        grades.events += 1;
        break;
      default:
        break;
    }
  }

  const recent = <T extends { lastAt: string }>(values: Iterable<T>, limit: number) =>
    [...values].sort((left, right) => right.lastAt.localeCompare(left.lastAt)).slice(0, limit);
  const assignmentList = [...assignments.values()].sort((left, right) => {
    const rank = (node: VizAssignmentNode) => (node.status === 'running' || node.status === 'queued' ? 0 : 1);
    return rank(left) - rank(right) || right.lastAt.localeCompare(left.lastAt);
  });
  totals.voteRounds = voteTransactions.size;
  totals.runs = runs.size;
  totals.runsActive = [...runs.values()].filter((state) => state === 'active').length;
  totals.assignmentsRunning = assignmentList.filter((node) => node.status === 'running').length;

  return {
    assignments: assignmentList.slice(0, VIZ_ASSIGNMENT_LIMIT),
    models: recent(models.values(), VIZ_MODEL_LIMIT),
    tools: recent(tools.values(), VIZ_TOOL_LIMIT),
    judges: recent(judges.values(), VIZ_JUDGE_LIMIT),
    layers, seats, capabilities, round, grades, totals,
  };
}

/** Events in feed order with their signals, for pulses, the ticker and replay. */
export function vizTimeline(events: LiveEvent[]): Array<{ event: LiveEvent; signal: VizSignal }> {
  const timeline: Array<{ event: LiveEvent; signal: VizSignal }> = [];
  for (const event of [...events].sort(chronological)) {
    const signal = classifyVizSignal(event);
    if (signal) timeline.push({ event, signal });
  }
  return timeline;
}

export function eventKey(event: LiveEvent): string {
  return `${event.dataset_id}:${event.run_id}:${event.event_id}`;
}
