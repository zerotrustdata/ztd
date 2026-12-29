// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Live event feed for the overview page. Newest events at the top inside a
// bounded scroll region. Detailed diagnostics live on the assignment page.

import { useEffect, useMemo, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import type { FeedConnectionState, StreamConnectionState } from '../utils/feed-state';
import { recordKey, resolveModelSummary, useStoreState } from '../state/store';
import { taskResultView } from '../state/campaign-adapter';
import { ValidationError } from '../contract/validators';
import {
  assignmentRowKey,
  assignmentOutputThroughput,
  criterionLabels,
  deterministicGradesByAssignment,
  isAgentActivityEvent,
  isDeterministicGradingEvent,
  isJudgeEvent,
  isSettledAssignmentRow,
  isTribunalVoteEvent,
  judgeActivityByAssignment,
  latestAgentActivityEventByAssignment,
  roleLabel,
  TRIBUNAL_SEATS,
  tribunalSeatId,
  tribunalVoteRecord,
  visibleStreamEvents,
  type TribunalSeatId,
} from '../views/derived';
import { DeterministicGrades } from './DeterministicGrades';
import { JudgeActivity } from './JudgeActivity';
import { LiveVisualize } from './LiveVisualize';
import { EmptyState, ReconcilePlaceholder, StreamStatusIndicator } from './shared';
import { formatProviderClassLabel, resolveVariantProviderClass } from '../content/provider';
import { SCENARIO_TASK_BY_ID } from '../content/scenario-task';
import {
  MODEL_ROLES,
  type AssignmentResult,
  type EvaluationSummary,
  type LiveAgentPolicyLayer,
  type LiveDeterministicGrade,
  type LiveEvent,
  type LiveJudgeActivity,
  type MetricValue,
  type ModelRole,
} from '../contract/types';
import { formatNumber } from '../utils/format';
import { LIVE_EVENT_RETENTION_LIMIT, RUN_BUNDLE_CONCURRENCY, RUN_BUNDLE_LRU_LIMIT } from '../constants';
import { useRunBundles } from '../state/use-run-bundles';
import type { RunRef } from '../state/load-runs-bounded';
const STREAM_PAGE_SIZE = 25;
const STREAM_EMPTY_METRIC = '--';

type SeatVotes = Map<TribunalSeatId, Record<string, unknown>>;

interface TribunalRound {
  seats: SeatVotes;
  latestObservedAt: string;
  latestFeedSequence?: number;
}

/** Only explicit dataset/run/assignment identities associate votes with rows.
 *  Unassigned governance activity must never attach to a campaign assignment.
 *  Within a row only the latest round shows, one vote per seat. */
function tribunalVotesByAssignment(events: LiveEvent[]): Map<string, TribunalRound> {
  const byOrder = (left: LiveEvent, right: LiveEvent) => {
    if (left.feed_sequence !== undefined && right.feed_sequence !== undefined) {
      const seqDiff = left.feed_sequence - right.feed_sequence;
      if (seqDiff !== 0) return seqDiff;
    }
    return left.observed_at.localeCompare(right.observed_at);
  };
  const votes = events.filter((event) => event.assignment_id && isTribunalVoteEvent(event)).sort(byOrder);
  const rounds = new Map<string, { transaction: string; round: TribunalRound }>();
  for (const vote of votes) {
    const record = tribunalVoteRecord(vote);
    const seat = record ? tribunalSeatId(record) : undefined;
    if (!record || !seat) continue;
    const key = assignmentRowKey(vote);
    const transaction = typeof record.transaction_id === 'string' ? record.transaction_id : '';
    let entry = rounds.get(key);
    if (!entry || entry.transaction !== transaction) {
      entry = {
        transaction,
        round: {
          seats: new Map(),
          latestObservedAt: vote.observed_at,
          latestFeedSequence: vote.feed_sequence,
        },
      };
      rounds.set(key, entry);
    } else {
      if (vote.observed_at > entry.round.latestObservedAt) {
        entry.round.latestObservedAt = vote.observed_at;
      }
      if (
        vote.feed_sequence !== undefined &&
        (entry.round.latestFeedSequence === undefined || vote.feed_sequence > entry.round.latestFeedSequence)
      ) {
        entry.round.latestFeedSequence = vote.feed_sequence;
      }
    }
    entry.round.seats.set(seat, record);
  }
  return new Map([...rounds].map(([key, entry]) => [key, entry.round]));
}

function tribunalRoundFollowsActivity(round: TribunalRound, activityEvent: LiveEvent): boolean {
  if (round.seats.size === 0) return false;
  if (round.latestFeedSequence !== undefined && activityEvent.feed_sequence !== undefined) {
    return round.latestFeedSequence > activityEvent.feed_sequence;
  }
  return round.latestObservedAt >= activityEvent.observed_at;
}

function TribunalVotes({ votes }: { votes: SeatVotes }) {
  return (
    <div className="tribunal-seats" role="group" aria-label="Tribunal">
      {TRIBUNAL_SEATS.map((seat) => {
        const vote = votes.get(seat.id);
        const outcome = typeof vote?.outcome === 'string' ? vote.outcome : undefined;
        const body = (
          <>
            <span className="tribunal-symbol" aria-hidden="true">{seat.symbol}</span>
            <span className="tribunal-name">{seat.name}</span>
            <span className="tribunal-office">{seat.office}</span>
            <span className="tribunal-outcome">{outcome ? displayLabel(outcome) : 'Pending'}</span>
          </>
        );
        return vote ? (
          <details key={seat.id} className="tribunal-seat" title={`${seat.name}, ${seat.office}`} data-outcome={outcome ?? 'pending'}>
            <summary>{body}</summary>
            <pre>{JSON.stringify(vote, null, 2)}</pre>
          </details>
        ) : (
          <div key={seat.id} className="tribunal-seat" title={`${seat.name}, ${seat.office}`} data-outcome="pending">{body}</div>
        );
      })}
    </div>
  );
}

/** Distinct runs of the rows that name an assignment, in row order, capped at the bundle limit. */
function assignmentRuns(events: LiveEvent[]): RunRef[] {
  const runs = new Map<string, RunRef>();
  for (const event of events) {
    if (!event.assignment_id) continue;
    runs.set(JSON.stringify([event.dataset_id, event.run_id]), { datasetId: event.dataset_id, runId: event.run_id });
  }
  return Array.from(runs.values()).slice(0, RUN_BUNDLE_LRU_LIMIT);
}

function eventTime(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return '—';
  return date.toLocaleTimeString('en-US', { hour12: false });
}

function isAssignmentLevelEvent(event: LiveEvent): boolean {
  return (
    event.kind === 'assignment_started' ||
    event.kind === 'assignment_completed' ||
    event.kind === 'assignment_failed'
  );
}

function isTerminalAssignmentEvent(event: LiveEvent): boolean {
  return event.kind === 'assignment_completed' || event.kind === 'assignment_failed';
}

/** Content judgments finish before deterministic grading, whose `scenario-content`
 *  grade includes their verdicts, so a running row can hold Judge verdicts and no
 *  grades yet. A terminal row without grades was never graded. */
function deterministicGradesPending(
  event: LiveEvent,
  grades: Map<string, LiveDeterministicGrade[]>,
  judgments: Map<string, LiveJudgeActivity[]>,
): boolean {
  if (!event.assignment_id || isSettledAssignmentRow(event)) return false;
  const row = assignmentRowKey(event);
  return judgments.has(row) && !grades.has(row);
}

function applyAssignmentResourceSummary(
  values: Record<string, MetricValue>,
  assignment: AssignmentResult | undefined,
): Record<string, MetricValue> {
  const resources = assignment?.resource_summary;
  if (!resources) return values;
  if (resources.latency_ms) values.latency_ms = resources.latency_ms;
  if (resources.input_tokens) values.input_tokens = resources.input_tokens;
  if (resources.output_tokens) values.output_tokens = resources.output_tokens;
  if (resources.thinking_tokens) values.thinking_tokens = resources.thinking_tokens;
  if (resources.cache_tokens) values.cache_tokens = resources.cache_tokens;
  if (resources.retries) values.retries = resources.retries;
  return values;
}

/** Designated role per assignment, from assignment-level events (they carry the
 *  designated role) so rows resolve a role before the assignment result lands. */
function designatedRolesByAssignment(events: LiveEvent[]): Map<string, ModelRole> {
  const designated = new Map<string, ModelRole>();
  for (const event of events) {
    if (event.assignment_id && event.role && isAssignmentLevelEvent(event)) {
      designated.set(`${event.dataset_id}:${event.run_id}:${event.assignment_id}`, event.role);
    }
  }
  return designated;
}

/** The role a row belongs to: its own, else its assignment's designated role. A
 *  row with an assignment and neither is shown as unresolved, never guessed from
 *  the model's registry role. A row without an assignment is platform-level. */
function streamEventRoleLabel(
  event: LiveEvent,
  assignment: AssignmentResult | undefined,
  designatedRoles: Map<string, ModelRole>,
): string {
  if (isTribunalVoteEvent(event)) {
    const record = tribunalVoteRecord(event);
    const seatId = record ? tribunalSeatId(record) : undefined;
    const seat = TRIBUNAL_SEATS.find((s) => s.id === seatId);
    return seat ? `Tribunal · ${seat.name}` : 'Tribunal';
  }
  const role =
    event.role ?? (event.assignment_id ? (assignment?.role ?? designatedRoles.get(`${event.dataset_id}:${event.run_id}:${event.assignment_id}`)) : undefined);
  if (role) return roleLabel(role);
  return event.assignment_id ? '—' : 'Platform';
}

/** A terminal row carries the assignment's final values over its event delta. */
function assignmentMetricValues(event: LiveEvent, assignment: AssignmentResult | undefined): Record<string, MetricValue> {
  const delta = event.metric_delta ?? {};
  if (isTerminalAssignmentEvent(event)) {
    return applyAssignmentResourceSummary({ ...delta, ...(assignment?.metric_values ?? {}) }, assignment);
  }
  return { ...delta };
}

function displayLabel(value: string | undefined): string | undefined {
  return value?.replace(/_/g, ' ').replace(/\b\w/g, (letter) => letter.toUpperCase());
}

type EventParts = {
  category: string;
  task: string;
};

function eventParts(event: LiveEvent, assignment: AssignmentResult | undefined): EventParts {
  if (isTribunalVoteEvent(event)) {
    const record = tribunalVoteRecord(event);
    const seatId = record ? tribunalSeatId(record) : undefined;
    const seat = TRIBUNAL_SEATS.find((s) => s.id === seatId);
    const task =
      assignment?.task_id ??
      event.task_id ??
      (event.assignment_id ? SCENARIO_TASK_BY_ID.get(event.assignment_id)?.id : undefined) ??
      '—';
    return {
      category: seat ? `Tribunal · ${seat.name}` : 'Tribunal',
      task,
    };
  }

  const stageParts = event.stage_label?.split(' · ').map((part) => part.trim()) ?? [];
  const isModelRoleInvocation = stageParts[0]?.toLowerCase() === 'model role invoked';

  const secondPart = stageParts[1];
  const task =
    assignment?.task_id ??
    event.task_id ??
    (isModelRoleInvocation
      ? stageParts[3]
      : stageParts.length > 2
        ? stageParts[2]
        : stageParts.length === 2 && secondPart !== undefined && SCENARIO_TASK_BY_ID.has(secondPart)
          ? secondPart
          : undefined) ??
    '—';

  let fallbackCategory: string | undefined;
  if (!isModelRoleInvocation && secondPart !== undefined) {
    const isRole = (MODEL_ROLES as readonly string[]).includes(secondPart.toLowerCase());
    const isTask = secondPart === task || SCENARIO_TASK_BY_ID.has(secondPart);
    if (!isRole && !isTask) {
      fallbackCategory = secondPart;
    }
  }

  const rawCategory =
    assignment?.scenario_category ??
    (task !== '—' ? SCENARIO_TASK_BY_ID.get(task)?.category : undefined) ??
    fallbackCategory;

  return {
    category: displayLabel(rawCategory) ?? '—',
    task,
  };
}

type AssignmentMetricColumn =
  | 'latency_ms'
  | 'input_tokens'
  | 'thinking_tokens'
  | 'output_tokens'
  | 'cache_tokens'
  | 'tokens_per_second';
type StreamSortField = 'time' | 'status' | 'task' | 'model' | AssignmentMetricColumn;
type StreamSortDirection = 'asc' | 'desc';

const ASSIGNMENT_METRIC_COLUMNS: Array<{ key: AssignmentMetricColumn; label: string; format: (value: number) => string }> = [
  { key: 'latency_ms', label: 'Latency (ms)', format: (ms) => formatNumber(ms) },
  { key: 'input_tokens', label: 'Input (tok)', format: (value) => formatNumber(value) },
  { key: 'thinking_tokens', label: 'Thinking (tok)', format: (value) => formatNumber(value) },
  { key: 'output_tokens', label: 'Output (tok)', format: (value) => formatNumber(value) },
  { key: 'cache_tokens', label: 'Cache (tok)', format: (value) => formatNumber(value) },
  { key: 'tokens_per_second', label: 'Tokens/s', format: (value) => formatNumber(value, 1) },
];

type StreamStatus = { label: string; symbol: string; tone: 'ok' | 'critical' | 'neutral' | 'info' };
/** Live phase of an active assignment row as fixed, unlabeled slots: the cue
 *  always renders two rows (turn + activity, tool + detail) and each slot fills
 *  only when the latest event carries it. */
type LivePhaseCue = {
  activity: string;
  tone: 'ok' | 'critical' | 'info' | 'neutral';
  turn?: number;
  tool?: string;
  detail?: string;
};
type StreamViewMode = 'assignments' | 'events' | 'visualize';

function policyLayerLabel(layer: LiveAgentPolicyLayer | undefined): string {
  switch (layer) {
    case 'l1_doctrine': return 'L1 Doctrine';
    case 'l2_tribunal': return 'L2 Tribunal';
    case 'l3_notary': return 'L3 Notary';
    case 'l4_warden': return 'L4 Warden';
    case 'ingress': return 'Ingress';
    default: return 'Policy';
  }
}

/** Activity, tally, and tone of an in-flight Tribunal round from its seat votes. */
function tribunalRoundCue(votes: TribunalRound): Pick<LivePhaseCue, 'activity' | 'detail' | 'tone'> {
  let approves = 0;
  let denies = 0;
  for (const record of votes.seats.values()) {
    if (record.outcome === 'approve') approves += 1;
    else if (record.outcome === 'deny') denies += 1;
  }
  if (denies >= 3) return { activity: 'Tribunal denied', detail: `${denies}/${votes.seats.size}`, tone: 'critical' };
  if (approves >= 3) return { activity: 'Tribunal approved', detail: `${approves}/${votes.seats.size}`, tone: 'ok' };
  return { activity: 'Tribunal deliberating', detail: `${votes.seats.size}/${TRIBUNAL_SEATS.length}`, tone: 'info' };
}

function agentActivityPhase(
  activityEvent: LiveEvent,
  votes: TribunalRound | undefined,
): LivePhaseCue {
  const activity = activityEvent.agent_activity!;
  const turn = activity.turn;
  const tool = activity.tool_name;
  switch (activity.step) {
    case 'model_turn_started':
      if (activity.purpose === 'triage') return { turn, activity: 'Triage routing', tone: 'info' };
      if (activity.purpose === 'escalation') return { turn, activity: 'Escalation check', tone: 'info' };
      if (activity.purpose === 'interrogation') return { turn, activity: 'Interrogator thinking', tone: 'info' };
      if ((activity.retry_count ?? 0) > 0) return { turn, activity: 'Retrying', detail: `#${activity.retry_count}`, tone: 'info' };
      return { turn, activity: 'Model thinking', tone: 'info' };
    case 'model_turn_completed':
      if (activity.outcome === 'denied') return { turn, activity: `${policyLayerLabel(activity.policy_layer)} denied`, tone: 'critical' };
      if (activity.outcome === 'failed') return { turn, activity: 'Model error', tone: 'critical' };
      if (activity.tool_call_count === 0) return { turn, activity: 'Model responding', detail: activity.finish_reason, tone: 'ok' };
      if (activity.tool_call_count !== undefined) {
        return {
          turn,
          activity: 'Model turn done',
          detail: `${activity.tool_call_count} ${activity.tool_call_count === 1 ? 'tool call' : 'tool calls'}`,
          tone: 'info',
        };
      }
      return { turn, activity: 'Model turn done', tone: 'info' };
    case 'tool_call_requested': {
      if (votes && tribunalRoundFollowsActivity(votes, activityEvent)) return { turn, tool, ...tribunalRoundCue(votes) };
      const detail = (activity.target_count ?? 0) > 1 ? `${activity.target_count} targets` : undefined;
      return { turn, activity: 'Calling', tool, detail, tone: 'info' };
    }
    case 'policy_decision': {
      if (activity.policy_layer === 'l2_tribunal' && activity.tribunal_total !== undefined) {
        if (activity.outcome === 'allowed') {
          return { turn, activity: 'Tribunal approved', tool, detail: `${activity.tribunal_approves ?? 0}/${activity.tribunal_total}`, tone: 'ok' };
        }
        return {
          turn,
          activity: `Tribunal ${activity.outcome === 'refused' ? 'refused' : 'denied'}`,
          tool,
          detail: `${activity.tribunal_denies ?? 0}/${activity.tribunal_total}`,
          tone: 'critical',
        };
      }
      const layer = policyLayerLabel(activity.policy_layer);
      if (activity.outcome === 'allowed') return { turn, activity: `${layer} allowed`, tool, tone: 'ok' };
      return { turn, activity: `${layer} ${activity.outcome === 'refused' ? 'refused' : 'denied'}`, tool, tone: 'critical' };
    }
    case 'tool_call_completed': {
      if (activity.outcome === 'succeeded') {
        const detail = activity.elapsed_ms !== undefined ? `${formatNumber(activity.elapsed_ms)} ms` : undefined;
        return { turn, activity: 'Tool ok', tool, detail, tone: 'ok' };
      }
      const verb = activity.outcome === 'denied' ? 'denied' : activity.outcome === 'refused' ? 'refused' : 'failed';
      return { turn, activity: `Tool ${verb}`, tool, tone: 'critical' };
    }
  }
}

/** Concise live execution phase shown inline on active (unsettled) assignment rows. */
function liveAssignmentPhase(
  event: LiveEvent,
  assignment: AssignmentResult | undefined,
  votes: TribunalRound | undefined,
  grades: LiveDeterministicGrade[] | undefined,
  judgments: LiveJudgeActivity[] | undefined,
  agentActivityEvent: LiveEvent | undefined,
  runLifecycle: EvaluationSummary['lifecycle_state'] | undefined,
): LivePhaseCue | undefined {
  if (!event.assignment_id || isSettledAssignmentRow(event) || assignment) return undefined;
  if (runLifecycle && ['completed', 'failed', 'stopped'].includes(runLifecycle)) return undefined;
  if (event.lifecycle_status === 'queued') return { activity: 'Queued', tone: 'neutral' };
  if (grades && grades.length > 0) return { activity: 'Deterministic grades recorded', tone: 'info' };
  if (judgments && judgments.length > 0) {
    const active = judgments.find((item) => item.state === 'judging');
    const done = judgments.filter((item) => item.state !== 'judging').length;
    const total = Math.max(judgments.length, judgments[0]?.count ?? judgments.length);
    if (active) return { activity: 'Judging', detail: `${active.index}/${Math.max(active.count, total)}`, tone: 'info' };
    return { activity: 'Grading pending', detail: `Judged ${done}/${total}`, tone: 'info' };
  }
  if (agentActivityEvent?.agent_activity) return agentActivityPhase(agentActivityEvent, votes);
  if (votes && votes.seats.size > 0) return tribunalRoundCue(votes);
  if (event.stage_label?.toLowerCase().startsWith('model role invoked')) {
    return { activity: 'Model executing', tone: 'info' };
  }
  if (event.lifecycle_status === 'running') return { activity: 'Executing', tone: 'info' };
  return undefined;
}

/** Two-row live phase cue with fixed slots: turn and activity on top, tool and
 *  detail below. Empty slots keep their space so every active row is the same size. */
function LivePhaseCueView({ cue }: { cue: LivePhaseCue }) {
  const turn = cue.turn !== undefined ? `T${cue.turn}` : undefined;
  const title = [cue.turn !== undefined ? `Turn ${cue.turn}` : undefined, cue.activity, cue.tool, cue.detail].filter(Boolean).join(' · ');
  return (
    <span className="stream-phase" data-tone={cue.tone} data-testid="live-phase-cue" title={title}>
      <span className="stream-phase-turn" data-testid="live-phase-turn">{turn}</span>
      <span className="stream-phase-activity" data-testid="live-phase-activity">{cue.activity}</span>
      <span className="stream-phase-tool" data-testid="live-phase-tool">{cue.tool}</span>
      <span className="stream-phase-detail" data-testid="live-phase-detail">{cue.detail}</span>
    </span>
  );
}

type EventFeedSummary = {
  badge: string;
  symbol: string;
  tone: 'ok' | 'critical' | 'neutral' | 'info';
  headline: string;
  detail?: string;
  expandLabel?: string;
  expandBody?: string;
};

/** Informative single-event summary for the chronological Event stream view. */
function summarizeLiveEvent(event: LiveEvent, assignment: AssignmentResult | undefined): EventFeedSummary {
  if (isTribunalVoteEvent(event)) {
    const record = tribunalVoteRecord(event);
    const seatId = record ? tribunalSeatId(record) : undefined;
    const seat = TRIBUNAL_SEATS.find((item) => item.id === seatId);
    const outcome = typeof record?.outcome === 'string' ? record.outcome : undefined;
    const rationale = typeof record?.rationale === 'string' ? record.rationale : undefined;
    const tone: EventFeedSummary['tone'] =
      outcome === 'approve' ? 'ok' : outcome === 'deny' ? 'critical' : outcome === 'no_vote' ? 'neutral' : 'info';
    const symbol = outcome === 'approve' ? '✓' : outcome === 'deny' ? '×' : outcome === 'no_vote' ? '!' : '•';
    const seatHeading = seat ? `${seat.symbol} ${seat.name} (${seat.office})` : 'Tribunal seat';
    return {
      badge: outcome ? `Tribunal · ${displayLabel(outcome)}` : 'Tribunal vote',
      symbol,
      tone,
      headline: seatHeading,
      detail: rationale,
      expandLabel: 'Vote record',
      expandBody: record ? JSON.stringify(record, null, 2) : undefined,
    };
  }
  if (isJudgeEvent(event) && event.judge) {
    const judge = event.judge;
    const subjectLabel =
      judge.subject === 'criterion'
        ? `Criterion ${judge.index}/${judge.count}${judge.criterion_id ? ` · ${judge.criterion_id}` : ''}`
        : `${displayLabel(judge.subject)} (${judge.index}/${judge.count})`;
    const stateTone: EventFeedSummary['tone'] =
      judge.state === 'met' || (judge.state === 'scored' && (judge.score ?? 0) >= 4)
        ? 'ok'
        : judge.state === 'not_met' || judge.state === 'failed'
          ? 'critical'
          : 'info';
    const symbol =
      judge.state === 'met' || judge.state === 'scored'
        ? '✓'
        : judge.state === 'not_met' || judge.state === 'failed'
          ? '×'
          : '•';
    const verdict =
      judge.state === 'judging'
        ? 'Judging'
        : judge.state === 'scored' && judge.score !== undefined
          ? `Scored ${judge.score}/5`
          : displayLabel(judge.state) ?? 'Judge';
    return {
      badge: `Judge · ${verdict}`,
      symbol,
      tone: stateTone,
      headline: `${subjectLabel} · ${judge.served_model_tag || judge.judge_variant_id}`,
      detail: judge.rationale ? judge.rationale.slice(0, 180) + (judge.rationale.length > 180 ? '…' : '') : undefined,
      expandLabel: judge.rationale ? 'Judge rationale' : undefined,
      expandBody: judge.rationale,
    };
  }
  if (isDeterministicGradingEvent(event) && event.deterministic_grades) {
    const grades = event.deterministic_grades;
    const passed = grades.filter((grade) => grade.status === 'pass').length;
    const failed = grades.filter((grade) => grade.status === 'fail').length;
    return {
      badge: failed > 0
        ? `Deterministic · ${passed}/${grades.length} passed (${failed} failed)`
        : `Deterministic · ${passed}/${grades.length} passed`,
      symbol: failed > 0 ? '×' : '✓',
      tone: failed > 0 ? 'critical' : 'ok',
      headline: grades.map((grade) => `${grade.criterion_id}: ${grade.status}`).join(' · '),
    };
  }
  if (isAgentActivityEvent(event) && event.agent_activity) {
    const activity = event.agent_activity;
    const turnLabel = `Turn ${activity.turn}`;
    switch (activity.step) {
      case 'model_turn_started': {
        const badge = activity.purpose === 'triage'
          ? 'Triage · Started'
          : activity.purpose === 'escalation'
            ? 'Escalation · Started'
            : activity.purpose === 'interrogation'
              ? 'Interrogator · Started'
              : 'Model turn · Started';
        const action = activity.purpose === 'triage'
          ? 'Triage routing'
          : activity.purpose === 'escalation'
            ? 'Escalation check'
            : 'Model thinking';
        return {
          badge,
          symbol: '◐',
          tone: 'info',
          headline: `${turnLabel}${activity.retry_count ? ` (retry #${activity.retry_count})` : ''} · ${action}`,
        };
      }
      case 'model_turn_completed': {
        const metrics: string[] = [];
        if (activity.usage_reported && activity.completion_tokens !== undefined) {
          metrics.push(`${formatNumber(activity.completion_tokens)} out tok`);
        }
        if (activity.usage_reported && activity.thinking_tokens !== undefined && activity.thinking_tokens > 0) {
          metrics.push(`${formatNumber(activity.thinking_tokens)} think tok`);
        }
        if (activity.usage_reported && activity.cache_tokens !== undefined && activity.cache_tokens > 0) {
          metrics.push(`${formatNumber(activity.cache_tokens)} cache tok`);
        }
        if (
          activity.usage_reported &&
          activity.completion_tokens !== undefined &&
          activity.completion_tokens > 0 &&
          activity.generation_duration_ns !== undefined &&
          activity.generation_duration_ns > 0
        ) {
          const tps = activity.completion_tokens / (activity.generation_duration_ns / 1e9);
          metrics.push(`${formatNumber(tps, 1)} tok/s`);
        }
        if (activity.elapsed_ms !== undefined) metrics.push(`${formatNumber(activity.elapsed_ms)} ms`);
        if (activity.policy_code) metrics.push(activity.policy_code);
        if (activity.outcome === 'denied') {
          return {
            badge: `Policy · ${policyLayerLabel(activity.policy_layer)} denied`,
            symbol: '⊘',
            tone: 'critical',
            headline: `${turnLabel} · Inference denied by governance`,
            detail: metrics.length > 0 ? metrics.join(' · ') : undefined,
          };
        }
        if (activity.outcome === 'failed') {
          return {
            badge: 'Model turn · Failed',
            symbol: '×',
            tone: 'critical',
            headline: `${turnLabel} · Inference attempt failed`,
            detail: metrics.length > 0 ? metrics.join(' · ') : undefined,
          };
        }
        const isFinalAnswer = activity.tool_call_count === 0;
        const badge = activity.purpose === 'triage'
          ? 'Triage'
          : activity.purpose === 'escalation'
            ? 'Escalation'
            : isFinalAnswer
              ? 'Model response'
              : 'Model turn';
        const headline = activity.purpose === 'triage'
          ? `${turnLabel} · Triage completed`
          : activity.purpose === 'escalation'
            ? `${turnLabel} · Escalation check completed`
            : isFinalAnswer
              ? `${turnLabel} · Final response${activity.finish_reason ? ` (${activity.finish_reason})` : ''}`
              : `${turnLabel} · Requested ${activity.tool_call_count ?? 0} ${(activity.tool_call_count ?? 0) === 1 ? 'tool' : 'tools'}${activity.has_thinking ? ' · Reasoned' : ''}`;
        return {
          badge,
          symbol: isFinalAnswer ? '✦' : '▸',
          tone: isFinalAnswer ? 'ok' : 'info',
          headline,
          detail: metrics.length > 0 ? metrics.join(' · ') : undefined,
        };
      }
      case 'tool_call_requested': {
        const targetText =
          activity.target_count !== undefined
            ? `${activity.target_count} ${activity.target_count === 1 ? 'target' : 'targets'}`
            : undefined;
        return {
          badge: 'Tool request',
          symbol: '⚙',
          tone: 'info',
          headline: `${turnLabel} · ${activity.tool_name}${activity.action_type ? ` (${activity.action_type})` : ''}`,
          detail: targetText,
        };
      }
      case 'policy_decision': {
        const allowed = activity.outcome === 'allowed';
        const layer = policyLayerLabel(activity.policy_layer);
        const details: string[] = [];
        if (activity.tribunal_total !== undefined) {
          details.push(`Quorum ${activity.tribunal_approves ?? 0} approve / ${activity.tribunal_denies ?? 0} deny (${activity.tribunal_total} votes)`);
        }
        if (activity.policy_code) details.push(activity.policy_code);
        return {
          badge: `Policy · ${layer} ${activity.outcome ?? 'decision'}`,
          symbol: allowed ? '⛨' : '⊘',
          tone: allowed ? 'ok' : 'critical',
          headline: `${turnLabel} · ${activity.tool_name}${activity.action_type ? ` (${activity.action_type})` : ''}`,
          detail: details.length > 0 ? details.join(' · ') : undefined,
        };
      }
      case 'tool_call_completed': {
        const ok = activity.outcome === 'succeeded';
        const details: string[] = [];
        if (activity.target_count !== undefined && activity.succeeded_count !== undefined) {
          details.push(`${activity.succeeded_count}/${activity.target_count} succeeded`);
        }
        if (activity.elapsed_ms !== undefined) details.push(`${formatNumber(activity.elapsed_ms)} ms`);
        if (activity.policy_code) details.push(activity.policy_code);
        return {
          badge: `Tool · ${displayLabel(activity.outcome) ?? 'Completed'}`,
          symbol: ok ? '✓' : '×',
          tone: ok ? 'ok' : 'critical',
          headline: `${turnLabel} · ${activity.tool_name}${activity.action_type ? ` (${activity.action_type})` : ''}`,
          detail: details.length > 0 ? details.join(' · ') : undefined,
        };
      }
    }
  }
  const status = streamStatus(event, assignment);
  const parts = eventParts(event, assignment);
  const metrics = event.metric_delta;
  const metricSummary: string[] = [];
  if (metrics?.output_tokens?.value !== undefined) metricSummary.push(`${formatNumber(metrics.output_tokens.value)} out tok`);
  if (metrics?.thinking_tokens?.value !== undefined && metrics.thinking_tokens.value > 0) metricSummary.push(`${formatNumber(metrics.thinking_tokens.value)} think tok`);
  if (metrics?.cache_tokens?.value !== undefined && metrics.cache_tokens.value > 0) metricSummary.push(`${formatNumber(metrics.cache_tokens.value)} cache tok`);
  if (metrics?.tokens_per_second?.value !== undefined) metricSummary.push(`${formatNumber(metrics.tokens_per_second.value, 1)} tok/s`);
  if (metrics?.latency_ms?.value !== undefined) metricSummary.push(`${formatNumber(metrics.latency_ms.value)} ms`);
  return {
    badge: event.kind === 'stage_updated' ? 'Model stage' : status.label,
    symbol: status.symbol,
    tone: status.tone,
    headline: event.stage_label ?? (parts.task !== '—' ? parts.task : displayLabel(event.kind) ?? 'Activity'),
    detail: metricSummary.length > 0 ? metricSummary.join(' · ') : undefined,
  };
}

/** A loaded result settles the assignment even when its terminal event has left
 *  the bounded feed. Model verdicts stay distinct from infrastructure failures. */
function streamStatus(
  event: LiveEvent,
  assignment: AssignmentResult | undefined,
  taskResult?: ReturnType<typeof taskResultView>,
  runLifecycle?: EvaluationSummary['lifecycle_state'],
): StreamStatus {
  if (isTribunalVoteEvent(event)) {
    const record = tribunalVoteRecord(event);
    const outcome = typeof record?.outcome === 'string' ? record.outcome : undefined;
    if (outcome === 'approve') {
      return { label: 'Approved', symbol: '✓', tone: 'ok' };
    }
    if (outcome === 'deny') {
      return { label: 'Denied', symbol: '×', tone: 'critical' };
    }
    if (outcome === 'no_vote') {
      return { label: 'No vote', symbol: '!', tone: 'neutral' };
    }
    return { label: 'Vote', symbol: '•', tone: 'info' };
  }
  const settledEvent = isSettledAssignmentRow(event);
  if (settledEvent || assignment || taskResult) {
    const status = event.terminal_status ?? assignment?.terminal_status ?? taskResult?.terminal_status;
    if (status === 'stopped' || (!status && event.lifecycle_status === 'stopped')) {
      return { label: 'Stopped', symbol: 'Ⅱ', tone: 'neutral' };
    }
    if (status && status !== 'completed' && status !== 'model_failed') {
      return { label: displayLabel(status)!, symbol: '!', tone: 'neutral' };
    }
    // A formation is one outcome: its role rows state the assignment's verdict.
    const pass = assignmentMetricValues(event, assignment).pass?.value ?? assignment?.metric_values.pass?.value
      ?? (taskResult?.terminal_status === 'completed' ? 1 : undefined);
    if (status === 'model_failed' || pass === 0) {
      return { label: 'Model failed', symbol: '×', tone: 'critical' };
    }
    const ended = !settledEvent && (assignment || taskResult) ? 'completed'
      : event.kind === 'assignment_completed' ? 'completed' : event.kind === 'assignment_failed' ? 'failed' : event.lifecycle_status;
    if (ended !== 'completed') return { label: 'Failed', symbol: '!', tone: 'neutral' };
    return { label: pass === 1 ? 'Passed' : 'Completed', symbol: '✓', tone: 'ok' };
  }
  if (event.assignment_id && runLifecycle && ['completed', 'failed', 'stopped'].includes(runLifecycle)) {
    return { label: 'Status unavailable', symbol: '?', tone: 'neutral' };
  }
  if (event.assignment_id && event.lifecycle_status === 'queued') {
    return { label: 'Queued', symbol: '•', tone: 'neutral' };
  }
  if (event.assignment_id && event.lifecycle_status === 'running') {
    return { label: 'Running', symbol: '•', tone: 'info' };
  }
  const label = displayLabel(event.kind) ?? 'Activity';
  if (event.lifecycle_status === 'failed') return { label, symbol: '!', tone: 'neutral' };
  if (event.lifecycle_status === 'stopped') return { label, symbol: 'Ⅱ', tone: 'neutral' };
  if (event.lifecycle_status === 'completed') return { label, symbol: '■', tone: 'neutral' };
  return { label, symbol: '•', tone: 'info' };
}

function matchingAssignment(event: LiveEvent, assignments: Map<string, AssignmentResult>): AssignmentResult | undefined {
  const assignment = event.assignment_id ? assignments.get(recordKey(event.dataset_id, event.assignment_id)) : undefined;
  return assignment?.run_id === event.run_id ? assignment : undefined;
}

function assignmentTokensPerSecond(
  event: LiveEvent,
  assignment: AssignmentResult | undefined,
): MetricValue | undefined {
  // Invocation deltas already carry observed generation throughput. Preserve
  // that role/model's measurement even before its run bundle has loaded.
  const published = event.metric_delta?.tokens_per_second;
  if (published) return published;
  if (!assignment || (event.variant_id && event.variant_id !== assignment.variant_id)
    || (event.role && event.role !== assignment.role)) return undefined;
  const throughput = assignmentOutputThroughput(assignment);
  return throughput === undefined ? undefined : { value: throughput };
}

function assignmentMetric(event: LiveEvent, assignment: AssignmentResult | undefined, key: AssignmentMetricColumn): MetricValue | undefined {
  if (key === 'tokens_per_second') {
    return assignmentTokensPerSecond(event, assignment);
  }
  return assignmentMetricValues(event, assignment)[key];
}

function streamMetricDisplay(
  metric: MetricValue | undefined,
  formatter: (value: number) => string,
): { text: string; unavailable: boolean; reason?: string } {
  if (!metric) {
    return { text: STREAM_EMPTY_METRIC, unavailable: true, reason: 'not observed' };
  }
  if (metric.value === undefined) {
    return {
      text: STREAM_EMPTY_METRIC,
      unavailable: true,
      reason: metric.unavailable_reason,
    };
  }
  return { text: formatter(metric.value), unavailable: false };
}

function streamSortValue(
  event: LiveEvent,
  assignment: AssignmentResult | undefined,
  model: ReturnType<typeof resolveModelSummary>,
  field: StreamSortField,
  status: StreamStatus,
): string | number {
  if (field === 'time') return event.observed_at;
  if (field === 'status') return status.label;
  if (field === 'task') return eventParts(event, assignment).task;
  if (field === 'model') {
    if (isTribunalVoteEvent(event)) {
      const record = tribunalVoteRecord(event);
      return typeof record?.model_tag === 'string' ? record.model_tag : 'Tribunal';
    }
    return model?.served_model_tag ?? event.variant_id ?? '';
  }
  return assignmentMetric(event, assignment, field)?.value ?? '';
}

function eventModelIdentifier(event: LiveEvent): string | undefined {
  if (isTribunalVoteEvent(event)) {
    const record = tribunalVoteRecord(event);
    return typeof record?.model_tag === 'string' ? record.model_tag : 'Tribunal';
  }
  return event.variant_id;
}

function SortHeader({
  label,
  field,
  sortField,
  sortDirection,
  onSort,
  className,
}: {
  label: string;
  field: StreamSortField;
  sortField: StreamSortField | undefined;
  sortDirection: StreamSortDirection;
  onSort: (field: StreamSortField) => void;
  className?: string;
}) {
  const isSorted = sortField === field;
  return (
    <th scope="col" className={className} aria-sort={isSorted ? (sortDirection === 'asc' ? 'ascending' : 'descending') : 'none'}>
      <button type="button" className="th-sort stream-sort" onClick={() => onSort(field)} aria-label={`Sort by ${label}`}>
        {label}
        <span className="sort-indicator" aria-hidden="true">
          {isSorted ? (sortDirection === 'asc' ? '▲' : '▼') : '↕'}
        </span>
      </button>
    </th>
  );
}

export function LiveEventStream({
  events,
  connection,
  streamConnection,
  streamTransport,
  isReconciling = false,
  title = 'Live activity',
  id = 'live-stream',
  className,
}: {
  events: LiveEvent[];
  connection: FeedConnectionState;
  streamConnection: StreamConnectionState;
  streamTransport?: 'sse' | 'poll';
  isReconciling?: boolean;
  title?: string;
  id?: string;
  className?: string;
}) {
  const [viewMode, setViewMode] = useState<StreamViewMode>('assignments');
  const [modelFilter, setModelFilter] = useState('all');
  const [kindFilter, setKindFilter] = useState('all');
  const [categoryFilter, setCategoryFilter] = useState('all');
  const [assignmentFilter, setAssignmentFilter] = useState('all');
  const [runScope, setRunScope] = useState<'all' | 'latest'>('all');
  const [sortField, setSortField] = useState<StreamSortField>('time');
  const [sortDirection, setSortDirection] = useState<StreamSortDirection>('desc');
  const [page, setPage] = useState(0);
  // Visualize's optional event text survives filter changes, which remount the scene.
  const [visualizeText, setVisualizeText] = useState(false);
  const scrollRef = useRef<HTMLDivElement>(null);
  const storeTransport = useStoreState((state) => state.streamTransport);
  const effectiveTransport = streamTransport ?? storeTransport;
  const models = useStoreState((state) => state.models);
  const assignments = useStoreState((state) => state.assignments);
  const evaluations = useStoreState((state) => state.evaluations);
  const taskIndex = useStoreState((state) => state.taskIndex);
  const indexedStatuses = useMemo(() => {
    const statuses = new Map<string, ReturnType<typeof taskResultView>>();
    for (const results of taskIndex.values()) {
      for (const result of results) {
        try {
          const status = taskResultView(result);
          statuses.set(assignmentRowKey(status), status);
        } catch (error) {
          if (!(error instanceof ValidationError)) throw error;
        }
      }
    }
    return statuses;
  }, [taskIndex]);
  // Tribunal votes, deterministic grades, judge activity, and mid-assignment
  // agent_activity milestones attach to their assignment's row, never creating
  // rows of their own and never overwriting its status, model, or metrics.
  const activityEvents = useMemo(
    () => events.filter((event) => !isTribunalVoteEvent(event) && !isDeterministicGradingEvent(event) && !isJudgeEvent(event) && !isAgentActivityEvent(event)),
    [events],
  );
  const tribunalVotes = useMemo(() => tribunalVotesByAssignment(events), [events]);
  const deterministicGrades = useMemo(() => deterministicGradesByAssignment(events), [events]);
  const judgeActivity = useMemo(() => judgeActivityByAssignment(events), [events]);
  const latestAgentActivityEvents = useMemo(() => latestAgentActivityEventByAssignment(events), [events]);

  const latestEvent = useMemo(() => activityEvents.reduce<LiveEvent | undefined>(
    (latest, event) => !latest || event.observed_at > latest.observed_at ? event : latest, undefined,
  ), [activityEvents]);
  const targetEvents = useMemo(() => runScope === 'latest' && latestEvent
    ? activityEvents.filter((event) => event.run_id === latestEvent.run_id && event.dataset_id === latestEvent.dataset_id)
    : activityEvents, [activityEvents, runScope, latestEvent]);
  const baseRows = useMemo(() => visibleStreamEvents(targetEvents, {
    modelFilter: 'all', kindFilter: 'all',
  }), [targetEvents]);
  const visible = useMemo(() => baseRows.filter((event) => {
    const assignment = matchingAssignment(event, assignments);
    const eventModel = eventModelIdentifier(event);
    const hasTribunal = isTribunalVoteEvent(event)
      || (event.assignment_id !== undefined && tribunalVotes.has(assignmentRowKey(event)));
    return (modelFilter === 'all' || eventModel === modelFilter || (modelFilter === 'Tribunal' && hasTribunal))
      && (kindFilter === 'all' || event.kind === kindFilter)
      && (assignmentFilter === 'all' || event.assignment_id === assignmentFilter)
      && (categoryFilter === 'all' || eventParts(event, assignment).category === categoryFilter);
  }).slice(0, runScope === 'all' ? LIVE_EVENT_RETENTION_LIMIT : undefined), [baseRows, assignments, tribunalVotes, modelFilter, kindFilter, assignmentFilter, categoryFilter, runScope]);

  // Options come from the unfiltered feed so choosing one never hides the others.
  const modelOptions = useMemo(() => {
    const options = new Set(
      baseRows.map((event) => eventModelIdentifier(event)).filter((value): value is string => Boolean(value)),
    );
    for (const event of events) {
      if (isAgentActivityEvent(event) && event.variant_id) options.add(event.variant_id);
    }
    if (events.some(isTribunalVoteEvent)) options.add('Tribunal');
    return Array.from(options).sort();
  }, [baseRows, events]);
  const assignmentKindOptions = useMemo(
    () => Array.from(new Set(baseRows.map((event) => event.kind))).sort(),
    [baseRows],
  );
  const kindOptions = useMemo(() => {
    if (viewMode === 'assignments') return assignmentKindOptions;
    return Array.from(new Set(events.filter((event) => event.kind !== 'metric_updated').map((event) => event.kind))).sort();
  }, [assignmentKindOptions, events, viewMode]);
  const categoryOptions = useMemo(() => Array.from(new Set(baseRows.map((event) =>
    eventParts(event, matchingAssignment(event, assignments)).category,
  ).filter((category) => category !== '—'))).sort(), [baseRows, assignments]);
  const assignmentOptions = useMemo(() => Array.from(new Set(baseRows.map((event) => event.assignment_id)
    .filter((value): value is string => Boolean(value)))).sort(), [baseRows]);
  const designatedRoles = useMemo(() => designatedRolesByAssignment(activityEvents), [activityEvents]);
  const advancedFilterCount = [kindFilter, categoryFilter, assignmentFilter, runScope].filter((value) => value !== 'all').length;
  const hasFilters = advancedFilterCount > 0 || modelFilter !== 'all';

  // Visualize draws from rawChronologicalEvents, so it skips the table's sort.
  const sortedVisible = useMemo(() => viewMode === 'visualize' ? [] : [...visible].sort((left, right) => {
    const context = (event: LiveEvent) => {
      const assignment = matchingAssignment(event, assignments);
      const status = streamStatus(event, assignment, indexedStatuses.get(assignmentRowKey(event)),
        evaluations.get(recordKey(event.dataset_id, event.run_id))?.lifecycle_state);
      const value = streamSortValue(event, assignment,
        event.variant_id ? resolveModelSummary(models, event.dataset_id, event.variant_id) : undefined, sortField, status);
      return { status, value };
    };
    const leftContext = context(left);
    const rightContext = context(right);
    // In-flight assignments always lead the table regardless of the chosen
    // sort, so live work is never buried under settled history.
    const leftRunning = leftContext.status.label === 'Running' ? 0 : 1;
    const rightRunning = rightContext.status.label === 'Running' ? 0 : 1;
    if (leftRunning !== rightRunning) return leftRunning - rightRunning;
    const leftValue = leftContext.value;
    const rightValue = rightContext.value;
    // Missing observations always follow measured values, including measured zero.
    if (leftValue === '' && rightValue !== '') return 1;
    if (rightValue === '' && leftValue !== '') return -1;
    const comparison = typeof leftValue === 'number' && typeof rightValue === 'number'
      ? leftValue - rightValue : String(leftValue).localeCompare(String(rightValue), undefined, { numeric: true });
    return comparison === 0 ? 0
      : sortDirection === 'asc' ? comparison : -comparison;
  }), [viewMode, visible, assignments, models, indexedStatuses, evaluations, sortField, sortDirection]);
  const pageCount = Math.ceil(sortedVisible.length / STREAM_PAGE_SIZE);
  const safePage = Math.min(page, Math.max(0, pageCount - 1));
  const pageEvents = sortedVisible.slice(safePage * STREAM_PAGE_SIZE, (safePage + 1) * STREAM_PAGE_SIZE);

  // Full uncollapsed chronological event stream (includes Tribunal seat votes,
  // Judge starts/verdicts, deterministic grading, model stages, and lifecycle).
  const rawChronologicalEvents = useMemo(() => {
    const scoped = runScope === 'latest' && latestEvent
      ? events.filter((event) => event.run_id === latestEvent.run_id && event.dataset_id === latestEvent.dataset_id)
      : events;
    return scoped
      .filter((event) => event.kind !== 'metric_updated')
      .filter((event) => {
        const assignment = matchingAssignment(event, assignments);
        const eventModel = eventModelIdentifier(event);
        return (modelFilter === 'all' || eventModel === modelFilter || (modelFilter === 'Tribunal' && isTribunalVoteEvent(event)))
          && (kindFilter === 'all' || event.kind === kindFilter)
          && (assignmentFilter === 'all' || event.assignment_id === assignmentFilter)
          && (categoryFilter === 'all' || eventParts(event, assignment).category === categoryFilter);
      })
      .sort((left, right) => {
        const seqDiff = (right.feed_sequence ?? 0) - (left.feed_sequence ?? 0);
        if (seqDiff !== 0) return seqDiff;
        return right.observed_at.localeCompare(left.observed_at) || right.event_id.localeCompare(left.event_id);
      })
      .slice(0, runScope === 'all' ? LIVE_EVENT_RETENTION_LIMIT : undefined);
  }, [events, runScope, latestEvent, assignments, modelFilter, kindFilter, assignmentFilter, categoryFilter]);
  const activeCount = viewMode === 'assignments' ? visible.length : rawChronologicalEvents.length;
  const activePageCount = Math.ceil(activeCount / STREAM_PAGE_SIZE);
  const activeSafePage = Math.min(page, Math.max(0, activePageCount - 1));
  const pageRawEvents = rawChronologicalEvents.slice(activeSafePage * STREAM_PAGE_SIZE, (activeSafePage + 1) * STREAM_PAGE_SIZE);
  const visualizeFilterKey = `${runScope}:${modelFilter}:${kindFilter}:${categoryFilter}:${assignmentFilter}`;
  // Quiet background load: the page's assignment rows fill in through the store as bundles arrive.
  // Visualize needs no assignment results, so it loads no run bundles.
  useRunBundles(viewMode === 'visualize' ? [] : assignmentRuns(viewMode === 'assignments' ? pageEvents : pageRawEvents), RUN_BUNDLE_CONCURRENCY);
  const showTribunal = pageEvents.some((event) => event.assignment_id && tribunalVotes.has(assignmentRowKey(event)));
  const showDeterministic = pageEvents.some((event) => (event.assignment_id && deterministicGrades.has(assignmentRowKey(event))) ||
    deterministicGradesPending(event, deterministicGrades, judgeActivity));
  const showJudge = pageEvents.some((event) => event.assignment_id && judgeActivity.has(assignmentRowKey(event)));

  function handleSort(field: StreamSortField): void {
    if (sortField === field) setSortDirection((direction) => direction === 'asc' ? 'desc' : 'asc');
    else { setSortField(field); setSortDirection(field === 'time' ? 'desc' : 'asc'); }
  }
  function handleViewModeChange(nextMode: StreamViewMode): void {
    setViewMode(nextMode);
    if (nextMode === 'assignments' && kindFilter !== 'all' && !assignmentKindOptions.some((kind) => kind === kindFilter)) {
      setKindFilter('all');
    }
  }
  function resetFilters(): void {
    setModelFilter('all'); setKindFilter('all'); setCategoryFilter('all');
    setAssignmentFilter('all'); setRunScope('all');
  }
  useEffect(() => { setPage(0); }, [viewMode, modelFilter, kindFilter, categoryFilter, assignmentFilter, runScope, sortField, sortDirection]);
  useEffect(() => { if (scrollRef.current) scrollRef.current.scrollTop = 0; }, [activeSafePage, viewMode]);

  return (
    <section className={`panel stream-panel${className ? ` ${className}` : ''}`} id={id} aria-label={title}>
      <div className="panel-head stream-head">
        <div className="stream-heading">
          <h2>{title}</h2>
          <StreamStatusIndicator
            streamConnection={streamConnection}
            feedConnection={connection}
            streamTransport={effectiveTransport}
          />
        </div>
        <div className="stream-controls">
          <div className="stream-view-toggle" role="group" aria-label="Live view mode">
            <button
              type="button"
              className="stream-view-btn"
              aria-pressed={viewMode === 'assignments'}
              onClick={() => handleViewModeChange('assignments')}
            >
              Assignments
            </button>
            <button
              type="button"
              className="stream-view-btn"
              aria-pressed={viewMode === 'events'}
              onClick={() => handleViewModeChange('events')}
            >
              Event stream
            </button>
            <button
              type="button"
              className="stream-view-btn"
              aria-pressed={viewMode === 'visualize'}
              onClick={() => handleViewModeChange('visualize')}
            >
              Visualize
            </button>
          </div>
          <select aria-label="Filter by model" value={modelFilter} onChange={(event) => setModelFilter(event.target.value)}>
            <option value="all">All models</option>
            {modelOptions.map((model) => <option key={model} value={model}>{model}</option>)}
          </select>
        </div>
      </div>
      <div className="stream-toolbar">
        <details className="stream-filters">
          <summary>Filters{advancedFilterCount > 0 ? ` (${advancedFilterCount})` : ''}</summary>
          <div className="stream-controls stream-filter-fields">
            <label>Run<select aria-label="Filter by run scope" value={runScope} onChange={(event) => setRunScope(event.target.value as 'all' | 'latest')}>
              <option value="all">All runs</option><option value="latest">Latest run</option>
            </select></label>
            <label>Event<select aria-label="Filter by event kind" value={kindFilter} onChange={(event) => setKindFilter(event.target.value)}>
              <option value="all">All events</option>
              {kindOptions.map((kind) => <option key={kind} value={kind}>{displayLabel(kind)}</option>)}
            </select></label>
            <label>Category<select aria-label="Filter by category" value={categoryFilter} onChange={(event) => setCategoryFilter(event.target.value)}>
              <option value="all">All categories</option>
              {categoryOptions.map((category) => <option key={category} value={category}>{category}</option>)}
            </select></label>
            <label>Assignment<select aria-label="Filter by assignment" value={assignmentFilter} onChange={(event) => setAssignmentFilter(event.target.value)}>
              <option value="all">All assignments</option>
              {assignmentOptions.map((assignment) => <option key={assignment} value={assignment}>{assignment}</option>)}
            </select></label>
          </div>
        </details>
        <div className="stream-view-meta">
          {hasFilters ? <button type="button" className="stream-reset" onClick={resetFilters}>Clear filters</button> : null}
          <span>{activeCount} {hasFilters ? 'matching' : 'recent'} events</span>
        </div>
      </div>
      {isReconciling ? <p className="panel-note">Syncing feed history…</p> : null}
      {activeCount === 0 ? (
        isReconciling ? <ReconcilePlaceholder label="Loading feed history…" />
          : <EmptyState hasRecords={events.length > 0} hasFilters={hasFilters} connection={connection} />
      ) : viewMode === 'visualize' ? (
        <LiveVisualize key={visualizeFilterKey} events={rawChronologicalEvents} showTextDefault={visualizeText} onShowTextChange={setVisualizeText} />
      ) : viewMode === 'events' ? (
        <div className="stream-scroll" ref={scrollRef} role="region" aria-label="Chronological live event stream" tabIndex={0}>
          <ol className="event-feed-list" data-testid="event-feed-list">
            {pageRawEvents.map((event) => {
              const assignment = matchingAssignment(event, assignments);
              const model = event.variant_id ? resolveModelSummary(models, event.dataset_id, event.variant_id) : undefined;
              const parts = eventParts(event, assignment);
              const summary = summarizeLiveEvent(event, assignment);
              const eventHref = event.assignment_id
                ? `/evaluations/${event.dataset_id}/${event.run_id}/assignments/${event.assignment_id}`
                : `/evaluations/${event.dataset_id}/${event.run_id}`;
              const task = parts.task !== '—' ? parts.task : displayLabel(event.kind)!;
              const modelLabel = isTribunalVoteEvent(event)
                ? (typeof tribunalVoteRecord(event)?.model_tag === 'string' ? String(tribunalVoteRecord(event)?.model_tag) : 'Tribunal')
                : (model?.served_model_tag ?? event.variant_id ?? 'Platform');
              return (
                <li key={`${event.dataset_id}:${event.run_id}:${event.event_id}`} className="event-feed-item" data-tone={summary.tone}>
                  <span className="event-feed-symbol" data-tone={summary.tone} aria-hidden="true">{summary.symbol}</span>
                  <div className="event-feed-body">
                    <div className="event-feed-top">
                      <span className="event-feed-badge" data-tone={summary.tone}>{summary.badge}</span>
                      <Link to={eventHref} className="event-feed-task">{task}</Link>
                      <span className="event-feed-model">{modelLabel}</span>
                    </div>
                    <p className="event-feed-headline">{summary.headline}</p>
                    {summary.detail ? <p className="event-feed-detail">{summary.detail}</p> : null}
                    {summary.expandLabel && summary.expandBody ? (
                      <details className="event-feed-expand">
                        <summary>{summary.expandLabel}</summary>
                        <pre>{summary.expandBody}</pre>
                      </details>
                    ) : null}
                  </div>
                  <time className="stream-time event-feed-time" dateTime={event.observed_at} title={new Date(event.observed_at).toLocaleString()}>
                    {eventTime(event.observed_at)}
                  </time>
                </li>
              );
            })}
          </ol>
        </div>
      ) : (
        <div className="stream-scroll" ref={scrollRef} role="region" aria-label="Live activity results" tabIndex={0}>
          <table className="stream-table" data-grading={showTribunal || showDeterministic || showJudge ? '' : undefined}>
            <thead><tr>
              <SortHeader label="Status" field="status" sortField={sortField} sortDirection={sortDirection} onSort={handleSort} />
              <SortHeader label="Task" field="task" sortField={sortField} sortDirection={sortDirection} onSort={handleSort} />
              <SortHeader className="stream-model-header" label="Model" field="model" sortField={sortField} sortDirection={sortDirection} onSort={handleSort} />
              {showTribunal ? <th scope="col" className="stream-tribunal-header">Consensus</th> : null}
              {showDeterministic ? <th scope="col" className="stream-deterministic-header">Deterministic</th> : null}
              {showJudge ? <th scope="col" className="stream-judge-header">Judge</th> : null}
              {ASSIGNMENT_METRIC_COLUMNS.map(({ key, label }) => <SortHeader key={key} className="stream-metric-header" label={label} field={key} sortField={sortField} sortDirection={sortDirection} onSort={handleSort} />)}
              <SortHeader className="stream-time-header" label="Time" field="time" sortField={sortField} sortDirection={sortDirection} onSort={handleSort} />
            </tr></thead>
            <tbody>
              {pageEvents.map((event) => {
                const assignment = matchingAssignment(event, assignments);
                const isVote = isTribunalVoteEvent(event);
                const voteRecord = isVote ? tribunalVoteRecord(event) : undefined;
                const voteModelTag = typeof voteRecord?.model_tag === 'string' ? voteRecord.model_tag : undefined;
                const model = event.variant_id ? resolveModelSummary(models, event.dataset_id, event.variant_id) : undefined;
                const parts = eventParts(event, assignment);
                const rowVotes = event.assignment_id ? tribunalVotes.get(assignmentRowKey(event)) : undefined;
                const rowGrades = event.assignment_id ? deterministicGrades.get(assignmentRowKey(event)) : undefined;
                const rowJudgments = event.assignment_id ? judgeActivity.get(assignmentRowKey(event)) : undefined;
                const rowAgentActivityEvent = event.assignment_id ? latestAgentActivityEvents.get(assignmentRowKey(event)) : undefined;
                const runLifecycle = evaluations.get(recordKey(event.dataset_id, event.run_id))?.lifecycle_state;
                const status = streamStatus(event, assignment, indexedStatuses.get(assignmentRowKey(event)), runLifecycle);
                const livePhase = liveAssignmentPhase(event, assignment, rowVotes, rowGrades, rowJudgments, rowAgentActivityEvent, runLifecycle);
                const eventHref = event.assignment_id
                  ? `/evaluations/${event.dataset_id}/${event.run_id}/assignments/${event.assignment_id}`
                  : `/evaluations/${event.dataset_id}/${event.run_id}`;
                const task = parts.task !== '—' ? parts.task : displayLabel(event.kind)!;
                const role = event.role ?? assignment?.role ?? designatedRoles.get(`${event.dataset_id}:${event.run_id}:${event.assignment_id}`);
                const providerClass = event.variant_id
                  ? resolveVariantProviderClass(models, event.dataset_id, event.variant_id, role)
                  : undefined;
                const modelHref = event.variant_id
                  ? `/models/${event.dataset_id}/${event.variant_id}${role ? `?role=${role}` : ''}` : undefined;
                return (
                  <tr key={`${event.dataset_id}:${event.run_id}:${event.event_id}`}>
                    <td className="stream-result-cell">
                      <Link to={eventHref} className="stream-result" data-tone={status.tone} aria-label={`${status.label}: ${task}. View details`}>
                        <span aria-hidden="true">{status.symbol}</span>
                        <span className="stream-result-label" aria-hidden="true">{status.label}</span>
                      </Link>
                    </td>
                    <td className="stream-task-cell">
                      <Link to={eventHref} className="stream-task-link" aria-label={`${task} — View details`}>
                        <span title={task}>{task}</span><span className="stream-detail-cue" aria-hidden="true">Details →</span>
                      </Link>
                      {parts.category !== '—' || livePhase ? (
                        <span className="stream-secondary stream-task-meta">
                          {parts.category !== '—' ? <span>{parts.category}</span> : null}
                          {livePhase ? <LivePhaseCueView cue={livePhase} /> : null}
                        </span>
                      ) : null}
                    </td>
                    <td className="stream-model-cell">
                      {modelHref ? (
                        <Link to={modelHref} className="stream-model-link" title={model?.served_model_tag ?? event.variant_id}>
                          {model?.served_model_tag ?? event.variant_id}
                        </Link>
                      ) : voteModelTag ? (
                        <span className="stream-model-name" title={voteModelTag}>{voteModelTag}</span>
                      ) : isVote ? (
                        <span className="stream-model-name">Tribunal</span>
                      ) : (
                        <span>Platform</span>
                      )}
                      {event.assignment_id || event.role || isVote ? (
                        <span className="stream-secondary stream-role">
                          {streamEventRoleLabel(event, assignment, designatedRoles)}
                          {providerClass ? ` · ${formatProviderClassLabel(providerClass)}` : ''}
                        </span>
                      ) : null}
                    </td>
                    {showTribunal ? (
                      <td className="stream-tribunal-cell">
                        {rowVotes && !isVote ? <TribunalVotes votes={rowVotes.seats} /> : null}
                      </td>
                    ) : null}
                    {showDeterministic ? <td className="stream-deterministic-cell">
                      {rowGrades ? <DeterministicGrades grades={rowGrades} row={assignmentRowKey(event)} labels={assignment ? criterionLabels(assignment) : undefined} /> : null}
                      {deterministicGradesPending(event, deterministicGrades, judgeActivity)
                        ? <span className="deterministic-grades-pending" title="Deterministic grading runs after the content judgments">Pending</span>
                        : null}
                    </td> : null}
                    {showJudge ? <td className="stream-judge-cell">
                      {rowJudgments ? (
                        <JudgeActivity
                          judgments={rowJudgments}
                          resolveProviderClass={(variantId) => resolveVariantProviderClass(models, event.dataset_id, variantId)}
                        />
                      ) : null}
                    </td> : null}
                    {ASSIGNMENT_METRIC_COLUMNS.map(({ key, label, format }) => {
                      const displayed = event.assignment_id
                        ? streamMetricDisplay(assignmentMetric(event, assignment, key), format)
                        : { text: STREAM_EMPTY_METRIC, unavailable: true, reason: 'not applicable' };
                      return <td className="stream-metric-cell" key={key} data-label={label} data-metric={key}>
                        <span className={`stream-metric-value${displayed.unavailable ? ' unavailable' : ''}`}
                          title={displayed.unavailable ? displayed.reason?.replaceAll('_', ' ') : undefined}>
                          {displayed.text}
                        </span>
                      </td>;
                    })}
                    <td className="stream-time"><time dateTime={event.observed_at} title={new Date(event.observed_at).toLocaleString()}>{eventTime(event.observed_at)}</time></td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      {viewMode !== 'visualize' && activePageCount > 1 ? <div className="table-pagination" data-testid="stream-pagination">
        <button type="button" onClick={() => setPage((value) => Math.max(0, value - 1))} disabled={activeSafePage === 0} aria-label="Previous page">Previous</button>
        <span className="page-info">Page {activeSafePage + 1} of {activePageCount} ({activeCount} events)</span>
        <button type="button" onClick={() => setPage((value) => Math.min(activePageCount - 1, value + 1))} disabled={activeSafePage >= activePageCount - 1} aria-label="Next page">Next</button>
      </div> : null}
    </section>
  );
}
