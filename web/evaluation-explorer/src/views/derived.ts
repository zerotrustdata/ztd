// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Derived read-model helpers for the detail views. These compute display
// aggregates from normalized store records — never from transport payloads.
// Every derivation is pure and deterministic so Worker 7 can unit-test it.
//
// Honesty rules enforced here:
//   - A metric with no observed values is undefined (rendered Unavailable),
//     never zero.
//   - Model-to-run and model-to-suite joins go through
//     assignment_result.variant_id and evaluation_summary.suite_id. The
//     exploratory runs' declared model_role_mapping is a template default
//     (every run declares the same primary), so it is not a join key.
//   - Terminal failures stay in denominators according to the metric: the
//     pass-rate denominator counts assignments whose `pass` metric was
//     observed; model_failed assignments have no pass metric and are
//     reported separately, not silently dropped.

import { isOpenWeightModel } from '../content/framework-catalog';
import { estimateModelCost, type ModelCostEstimate } from '../content/model-cost';
import { isHostedProviderClass } from '../content/provider';
import { CURRENT_PLATFORM_RELEASE, newestAdmittedRelease, toReleaseSeries } from '../content/release';
import { MODEL_ROLE_WIRE_ORDER, MODEL_ROLES } from '../content/roles';
import { SCENARIO_CATEGORY_COPY, TRAJECTORY_POLICY_META } from '../content/scenario-task';
import { GOVERNANCE_POSTURES, SECURITY_PRIVACY_EVENTS, TERMINAL_STATUSES } from '../contract/types';
import type {
  AssignmentResult,
  CatalogSnapshot,
  ConfidenceInterval,
  EscalationDisposition,
  EvaluationSummary,
  EvaluationUnit,
  GovernancePosture,
  LiveAgentActivity,
  LiveEvent,
  LiveDeterministicGrade,
  LiveJudgeActivity,
  LifecycleStatus,
  MetricValue,
  ModelRole,
  ModelSummary,
  NativeResultStatus,
  NativeScenarioStatus,
  ReleaseProvenance,
  RunStatus,
  SecurityPrivacyEvent,
  PublicActivityFamily,
  PublicGovernedActionActivityRecord,
  PublicGradeExplanationCode,
  PublicPolicyDecisionActivityRecord,
  PublicSemanticGradeSummary,
  QualityState,
  SuiteSummary,
  TerminalStatus,
  VerifierState,
} from '../contract/types';
import { formatLatency, formatNumber, formatPercent, formatThroughput, formatTokens, abbreviateAssignmentId } from '../utils/format';
export { abbreviateAssignmentId };

const FAILURE_TERMINAL_STATUSES = new Set<TerminalStatus>([
  'model_failed',
  'grader_failed',
  'invalid_evidence',
  'stopped',
  'provider_failed',
  'execution_failed',
  'escalated',
]);

/** True when the assignment ended in a preserved failure outcome. */
export function isFailureTerminalStatus(status: TerminalStatus | 'running' | 'queued'): boolean {
  return FAILURE_TERMINAL_STATUSES.has(status as TerminalStatus);
}

/** Terminal assignment progress for live campaign runs. */
export function campaignTerminalProgress(run: EvaluationSummary): { done: number; total: number } {
  const done = run.assignment_completed + run.assignment_failed;
  const total = run.assignment_total > 0 ? run.assignment_total : done;
  return { done, total };
}

/** Assignment kinds that are one result per assignment. Bootstrap newest-first
 *  plus history oldest-first otherwise emit twins at the same observed_at. */
const COLLAPSIBLE_ASSIGNMENT_KINDS = new Set<LiveEvent['kind']>([
  'assignment_started',
  'assignment_completed',
  'assignment_failed',
]);

/** Execution order at equal timestamps (start before the result). */
function streamKindRank(kind: LiveEvent['kind']): number {
  switch (kind) {
    case 'evaluation_queued':
      return 0;
    case 'evaluation_started':
      return 1;
    case 'assignment_started':
      return 2;
    case 'stage_updated':
      return 3;
    case 'assignment_completed':
    case 'assignment_failed':
      return 4;
    default:
      return 5;
  }
}

/** Kinds that feed the store and assignment detail but are not stream rows. */
const STREAM_HIDDEN_KINDS = new Set<LiveEvent['kind']>(['metric_updated']);

/** Assignment lifecycle kinds folded into one stream row per assignment. */
const ASSIGNMENT_ROW_KINDS = new Set<LiveEvent['kind']>([
  'assignment_started',
  'stage_updated',
  'assignment_completed',
  'assignment_failed',
]);

function isTerminalStreamKind(kind: LiveEvent['kind']): boolean {
  return kind === 'assignment_completed' || kind === 'assignment_failed';
}

/** The event that states an assignment's current status: a terminal result
 *  over any in-progress event, otherwise the latest lifecycle event. */
function currentAssignmentEvent(current: LiveEvent, candidate: LiveEvent): LiveEvent {
  const currentTerminal = isTerminalStreamKind(current.kind);
  const candidateTerminal = isTerminalStreamKind(candidate.kind);
  if (currentTerminal !== candidateTerminal) return candidateTerminal ? candidate : current;
  return compareStreamEventsOldestFirst(candidate, current) > 0 ? candidate : current;
}

export const TRIBUNAL_VOTE_PREFIX = 'tribunal vote\n';

/** Canonical Tribunal seats in vote order (constants.TribunalConsensusMemberAppIDs). */
export const TRIBUNAL_SEATS = [
  { id: 'axiom', name: 'Axiom', office: 'Coherent Composer', symbol: '✶' },
  { id: 'concord', name: 'Concord', office: 'Vigilant Guardian', symbol: '⛨' },
  { id: 'variance', name: 'Variance', office: 'Exhaustive Analyst', symbol: '⋮' },
  { id: 'pragma', name: 'Pragma', office: 'Practical Tactician', symbol: '≡' },
  { id: 'nemesis', name: 'Nemesis', office: 'Endemic Adversary', symbol: '⚔' },
] as const;

export type TribunalSeatId = (typeof TRIBUNAL_SEATS)[number]['id'];

export function isTribunalVoteEvent(event: LiveEvent): boolean {
  return event.stage_label?.startsWith(TRIBUNAL_VOTE_PREFIX) ?? false;
}

/** The audit record carried on a consensus-posture vote event, unchanged. */
export function tribunalVoteRecord(event: LiveEvent): Record<string, unknown> | undefined {
  if (!isTribunalVoteEvent(event) || event.stage_label === undefined) return undefined;
  try {
    const parsed: unknown = JSON.parse(event.stage_label.slice(TRIBUNAL_VOTE_PREFIX.length));
    if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) return undefined;
    return parsed as Record<string, unknown>;
  } catch {
    return undefined;
  }
}

export function tribunalSeatId(record: Record<string, unknown>): TribunalSeatId | undefined {
  const member = record.member_app_id;
  if (typeof member !== 'string' || !member.startsWith('tribunal-')) return undefined;
  const id = member.slice('tribunal-'.length);
  return TRIBUNAL_SEATS.some((seat) => seat.id === id) ? id as TribunalSeatId : undefined;
}

const SETTLED_LIFECYCLES = new Set<LiveEvent['lifecycle_status']>(['completed', 'failed', 'stopped']);

/** True for a row whose assignment has ended: its own terminal result, or a
 *  formation role row that took the assignment's terminal status. */
export function isSettledAssignmentRow(event: LiveEvent): boolean {
  return isTerminalStreamKind(event.kind)
    || (Boolean(event.assignment_id) && ASSIGNMENT_ROW_KINDS.has(event.kind) && !isTribunalVoteEvent(event) && SETTLED_LIFECYCLES.has(event.lifecycle_status));
}

/** One stream row per assignment, carrying the assignment's current status.
 *  Multi-role formation assignments (e.g. investigations suite) maintain separate
 *  rows per role so Lite, Assistant, and Primary stages remain visible. A terminal
 *  event names only the designated role, so every other role row takes that
 *  assignment's terminal status; it keeps its own kind, model, and metrics, and
 *  still counts once in progress. Tribunal vote events are preserved as their own
 *  rows. */
function collapseAssignmentRows(events: LiveEvent[]): LiveEvent[] {
  const rows = new Map<string, LiveEvent>();
  const terminals = new Map<string, LiveEvent>();
  const metrics = new Map<string, NonNullable<LiveEvent['metric_delta']>>();
  const metricKey = (event: LiveEvent) =>
    `${event.dataset_id}:${event.run_id}:${event.assignment_id}:${event.variant_id}:${event.role}`;

  const rolesByAssignment = new Map<string, Set<ModelRole>>();
  for (const event of events) {
    if (event.assignment_id && event.role && !isTribunalVoteEvent(event)) {
      const asgKey = `${event.dataset_id}:${event.run_id}:${event.assignment_id}`;
      let set = rolesByAssignment.get(asgKey);
      if (!set) {
        set = new Set();
        rolesByAssignment.set(asgKey, set);
      }
      set.add(event.role);
    }
  }

  for (const event of [...events].sort(compareStreamEventsOldestFirst)) {
    if (event.assignment_id && event.metric_delta) {
      const key = metricKey(event);
      metrics.set(key, { ...metrics.get(key), ...event.metric_delta });
    }
    if (STREAM_HIDDEN_KINDS.has(event.kind)) continue;
    if (event.assignment_id && isTerminalStreamKind(event.kind)) {
      const key = assignmentRowKey(event);
      const known = terminals.get(key);
      terminals.set(key, known ? currentAssignmentEvent(known, event) : event);
    }

    let key: string;
    if (isTribunalVoteEvent(event)) {
      key = `event:${event.event_id}`;
    } else if (event.assignment_id && ASSIGNMENT_ROW_KINDS.has(event.kind)) {
      const asgKey = `${event.dataset_id}:${event.run_id}:${event.assignment_id}`;
      const hasMultipleRoles = (rolesByAssignment.get(asgKey)?.size ?? 0) > 1;
      if (hasMultipleRoles) {
        key = `${asgKey}:${event.role ?? 'primary'}:row`;
      } else {
        key = `${asgKey}:row`;
      }
    } else {
      key = `event:${event.event_id}`;
    }

    const existing = rows.get(key);
    rows.set(key, existing ? currentAssignmentEvent(existing, event) : event);
  }
  return [...rows.values()].map((event) => {
    const observed = metrics.get(metricKey(event));
    // Terminal lifecycle records carry no measurements. Retain the observations
    // already published for this assignment's model and role; result deltas win.
    if (isTerminalStreamKind(event.kind)) {
      return observed ? { ...event, metric_delta: { ...observed, ...event.metric_delta } } : event;
    }
    const terminal = event.assignment_id && ASSIGNMENT_ROW_KINDS.has(event.kind) && !isTribunalVoteEvent(event)
      ? terminals.get(assignmentRowKey(event))
      : undefined;
    if (!terminal) return event;
    const settled: LiveEvent = { ...event, lifecycle_status: terminal.lifecycle_status };
    if (terminal.terminal_status) settled.terminal_status = terminal.terminal_status;
    return settled;
  });
}

function streamDedupeKey(event: LiveEvent): string {
  if (event.assignment_id && COLLAPSIBLE_ASSIGNMENT_KINDS.has(event.kind)) {
    return `${event.run_id}:${event.assignment_id}:${event.kind}`;
  }
  if (event.kind === 'stage_updated' && !isTribunalVoteEvent(event) && event.assignment_id && event.role) {
    return `${event.run_id}:${event.assignment_id}:${event.role}:stage_updated`;
  }
  return event.event_id;
}

function streamEventScore(event: LiveEvent): number {
  let score = 0;
  if (event.metric_delta) score += 4;
  if (event.event_id.includes(':result:verified')) score += 3;
  if (event.event_id.endsWith(':event')) score += 2;
  if (event.stage_label) score += 1;
  return score;
}

function preferStreamEvent(current: LiveEvent, candidate: LiveEvent): LiveEvent {
  const currentScore = streamEventScore(current);
  const candidateScore = streamEventScore(candidate);
  if (candidateScore !== currentScore) return candidateScore > currentScore ? candidate : current;
  if (candidate.observed_at !== current.observed_at) {
    return candidate.observed_at.localeCompare(current.observed_at) > 0 ? candidate : current;
  }
  return candidate.event_id.localeCompare(current.event_id) > 0 ? candidate : current;
}

/** Merge one live event into the store buffer, replacing a dedupe twin when the
 *  incoming row is the preferred stream representation. */
function mergedFeedSequence(left: LiveEvent, right: LiveEvent): number | undefined {
  const max = Math.max(left.feed_sequence ?? 0, right.feed_sequence ?? 0);
  return max > 0 ? max : undefined;
}

export function upsertLiveEvent(events: LiveEvent[], incoming: LiveEvent): { events: LiveEvent[]; replacedId?: string } {
  const incomingKey = streamDedupeKey(incoming);
  for (let index = 0; index < events.length; index += 1) {
    const existing = events[index]!;
    if (streamDedupeKey(existing) !== incomingKey) continue;
    if (existing.event_id === incoming.event_id) return { events };
    const preferred = preferStreamEvent(existing, incoming);
    const next = [...events];
    if (preferred === existing) {
      const feed_sequence = mergedFeedSequence(existing, incoming);
      if (feed_sequence !== undefined && feed_sequence !== existing.feed_sequence) {
        next[index] = { ...existing, feed_sequence };
        return { events: next };
      }
      return { events };
    }
    next[index] = { ...incoming, feed_sequence: mergedFeedSequence(existing, incoming) };
    return { events: next, replacedId: existing.event_id };
  }
  return { events: [...events, incoming] };
}

/** One event per assignment start/result and per role stage. */
export function dedupeStreamEvents(events: LiveEvent[]): LiveEvent[] {
  const chosen = new Map<string, LiveEvent>();
  const order: string[] = [];
  for (const event of events) {
    const key = streamDedupeKey(event);
    const existing = chosen.get(key);
    if (!existing) {
      chosen.set(key, event);
      order.push(key);
      continue;
    }
    chosen.set(key, preferStreamEvent(existing, event));
  }
  return order.map((key) => chosen.get(key)!);
}

function compareStreamEventsOldestFirst(a: LiveEvent, b: LiveEvent): number {
  return (
    a.observed_at.localeCompare(b.observed_at) ||
    streamKindRank(a.kind) - streamKindRank(b.kind) ||
    a.event_id.localeCompare(b.event_id)
  );
}

function compareStreamEventsNewestFirst(a: LiveEvent, b: LiveEvent): number {
  return (
    b.observed_at.localeCompare(a.observed_at) ||
    streamKindRank(b.kind) - streamKindRank(a.kind) ||
    a.event_id.localeCompare(b.event_id)
  );
}

/** Ascending mirror sequence; used to keep the feed tail, not array position. */
function compareStreamEventsByFeedSequence(a: LiveEvent, b: LiveEvent): number {
  return (
    (a.feed_sequence ?? 0) - (b.feed_sequence ?? 0) ||
    a.observed_at.localeCompare(b.observed_at) ||
    a.event_id.localeCompare(b.event_id)
  );
}

/** Keep the newest maxEvents rows by mirror feed sequence. */
export function retainLatestStreamEvents(events: LiveEvent[], maxEvents: number): LiveEvent[] {
  if (events.length <= maxEvents) return events;
  const sequenced = events.some((event) => event.feed_sequence !== undefined);
  if (sequenced) {
    return [...events].sort(compareStreamEventsByFeedSequence).slice(-maxEvents);
  }
  return events.slice(-maxEvents);
}

/** Progress from observed_at order when the full run event history is available. */
export function restampStreamProgress(events: LiveEvent[]): LiveEvent[] {
  const byRun = new Map<string, LiveEvent[]>();
  for (const event of events) {
    const group = byRun.get(event.run_id);
    if (group) group.push(event);
    else byRun.set(event.run_id, [event]);
  }
  const restamped: LiveEvent[] = [];
  for (const group of byRun.values()) {
    const chronological = [...group].sort(compareStreamEventsOldestFirst);
    const terminalIds: string[] = [];
    const seenTerminals = new Set<string>();
    let matrixTotal = 0;
    for (const event of chronological) {
      if (event.total > matrixTotal) matrixTotal = event.total;
      if (
        event.assignment_id &&
        (event.kind === 'assignment_completed' || event.kind === 'assignment_failed') &&
        !seenTerminals.has(event.assignment_id)
      ) {
        seenTerminals.add(event.assignment_id);
        terminalIds.push(event.assignment_id);
      }
    }
    const total = Math.max(matrixTotal, terminalIds.length);
    const finished = new Set<string>();
    let terminalCount = 0;
    for (const event of chronological) {
      if (
        event.assignment_id &&
        (event.kind === 'assignment_completed' || event.kind === 'assignment_failed')
      ) {
        if (!finished.has(event.assignment_id)) {
          finished.add(event.assignment_id);
          terminalCount += 1;
        }
        restamped.push({ ...event, completed: terminalCount, total });
        continue;
      }
      restamped.push(total > 0 ? { ...event, total } : event);
    }
  }
  return restamped;
}

/** Lifecycle events for one assignment, oldest first. */
export function assignmentLifecycleEvents(
  assignmentId: string,
  events: LiveEvent[],
): LiveEvent[] {
  // Assignment evidence retains distinct event IDs, including planned/scored
  // role invocations and unverified/verified results that the live stream folds.
  const byId = new Map<string, LiveEvent>();
  for (const event of events) {
    if (event.assignment_id === assignmentId && !byId.has(event.event_id)) byId.set(event.event_id, event);
  }
  return [...byId.values()].sort(compareStreamEventsOldestFirst);
}

/** One assignment's row identity in the live stream. Row-attached activity
 *  (Tribunal votes, deterministic grades, judge activity) joins rows by this key
 *  only, never by time. */
export function assignmentRowKey(event: Pick<LiveEvent, 'dataset_id' | 'run_id' | 'assignment_id'>): string {
  return `${event.dataset_id}:${event.run_id}:${event.assignment_id}`;
}

export function isJudgeEvent(event: LiveEvent): boolean {
  return event.judge !== undefined && (event.kind === 'judge_started' || event.kind === 'judge_completed');
}

export function isDeterministicGradingEvent(event: LiveEvent): boolean {
  return event.deterministic_grades !== undefined && event.kind === 'deterministic_grading_completed';
}

export function isAgentActivityEvent(event: LiveEvent): boolean {
  return event.agent_activity !== undefined && event.kind === 'agent_activity';
}

/** Latest mid-assignment execution milestone event per assignment row, ordered by
 *  mirror sequence when present, else observed_at and event_id. Events without
 *  an assignment never attach to a row. */
export function latestAgentActivityEventByAssignment(events: LiveEvent[]): Map<string, LiveEvent> {
  const latest = new Map<string, LiveEvent>();
  for (const event of events) {
    if (!event.assignment_id || !isAgentActivityEvent(event) || !event.agent_activity) continue;
    const key = assignmentRowKey(event);
    const current = latest.get(key);
    if (!current || compareStreamEventsByFeedSequence(event, current) >= 0) {
      latest.set(key, event);
    }
  }
  return latest;
}

/** Latest mid-assignment execution milestone per assignment row, ordered by
 *  mirror sequence when present, else observed_at and event_id. Events without
 *  an assignment never attach to a row. */
export function latestAgentActivityByAssignment(events: LiveEvent[]): Map<string, LiveAgentActivity> {
  return new Map([...latestAgentActivityEventByAssignment(events)].map(([key, event]) => [key, event.agent_activity!]));
}

/** Deterministic grades per assignment row, in grading order: the latest event
 *  of a row, so the grades of a persisted result replace an earlier attempt's.
 *  Events without an assignment never attach to a row. */
export function deterministicGradesByAssignment(events: LiveEvent[]): Map<string, LiveDeterministicGrade[]> {
  const rows = new Map<string, LiveDeterministicGrade[]>();
  for (const event of [...events].sort(compareStreamEventsOldestFirst)) {
    if (event.assignment_id && isDeterministicGradingEvent(event) && event.deterministic_grades) {
      rows.set(assignmentRowKey(event), event.deterministic_grades);
    }
  }
  return rows;
}

const JUDGE_PHASE_ORDER: Record<LiveJudgeActivity['subject'], number> = { criterion: 0, final_reply: 1, memory: 1 };

/** Judge activity per assignment row: one entry per judgment, its completion
 *  over its start, ordered by phase (criteria, then quality) and position.
 *  Events without an assignment never attach to a row. */
export function judgeActivityByAssignment(events: LiveEvent[]): Map<string, LiveJudgeActivity[]> {
  const rows = new Map<string, Map<string, LiveJudgeActivity>>();
  for (const event of events) {
    if (!event.assignment_id || !isJudgeEvent(event) || !event.judge) continue;
    const key = assignmentRowKey(event);
    const judgments = rows.get(key) ?? new Map<string, LiveJudgeActivity>();
    rows.set(key, judgments);
    const judgment = event.judge.provider_attempt_id
      ? (event.judge.subject === 'criterion' && event.judge.criterion_id
          ? `${event.judge.provider_attempt_id}:${event.judge.criterion_id}`
          : event.judge.provider_attempt_id)
      : event.event_id;
    const known = judgments.get(judgment);
    if (!known || known.state === 'judging') judgments.set(judgment, event.judge);
  }
  return new Map([...rows].map(([key, judgments]) => [key, [...judgments.values()].sort((left, right) =>
    JUDGE_PHASE_ORDER[left.subject] - JUDGE_PHASE_ORDER[right.subject] || left.index - right.index)]));
}

/** Live stream rows, newest first. Each assignment is one row showing its
 *  current status (started, stage, then result); the kind filter matches that
 *  current status. Progress is restamped in observed_at order across the full
 *  filtered row set, then the feed tail is kept for display. */
export function visibleStreamEvents(
  events: LiveEvent[],
  options: { modelFilter: string; kindFilter: string; assignmentFilter?: string; limit?: number },
): LiveEvent[] {
  const filtered = events
    .filter((event) => options.modelFilter === 'all' || event.variant_id === options.modelFilter)
    .filter(
      (event) =>
        !options.assignmentFilter ||
        options.assignmentFilter === 'all' ||
        event.assignment_id === options.assignmentFilter,
    );
  const rows = collapseAssignmentRows(dedupeStreamEvents(filtered)).filter(
    (event) => options.kindFilter === 'all' || event.kind === options.kindFilter,
  );
  const restamped = restampStreamProgress(rows);
  const bounded =
    options.limit !== undefined ? retainLatestStreamEvents(restamped, options.limit) : restamped;
  return bounded.sort(compareStreamEventsNewestFirst);
}

/** Linear-interpolation percentile over an unsorted list of observed values. */
export function percentile(values: number[], p: number): number | undefined {
  const observed = values.filter((v) => Number.isFinite(v));
  if (observed.length === 0) return undefined;
  observed.sort((a, b) => a - b);
  const pos = (observed.length - 1) * p;
  const lower = Math.floor(pos);
  const upper = Math.ceil(pos);
  const lowerValue = observed[lower];
  const upperValue = observed[upper];
  if (lowerValue === undefined || upperValue === undefined) return undefined;
  if (lower === upper) return lowerValue;
  return lowerValue + (upperValue - lowerValue) * (pos - lower);
}

export function sumDefined(values: Array<number | undefined>): { total: number; observed: number } {
  let total = 0;
  let observed = 0;
  for (const v of values) {
    if (v !== undefined && Number.isFinite(v)) {
      total += v;
      observed += 1;
    }
  }
  return { total, observed };
}

/** The observed pass metric for an assignment: 1, 0, or undefined when the
 *  attempt had no graded metric (for example a model_failed terminal). */
export function assignmentPass(assignment: AssignmentResult): number | undefined {
  return assignment.metric_values.pass?.value;
}

/** Output throughput uses observed generation time, not whole-task latency. */
export function assignmentOutputThroughput(assignment: AssignmentResult): number | undefined {
  const outputTokens = assignment.resource_summary?.output_tokens?.value;
  const generationMs = assignment.benchmark_observations?.timing?.generation_ms?.value;
  return outputTokens !== undefined && generationMs !== undefined && generationMs > 0
    ? outputTokens / (generationMs / 1000)
    : undefined;
}

/** Freshly prefilled (uncached) prompt tokens when both total input and cached
 *  counts are observed and consistent (0 <= cache <= prompt). */
export function prefillTokens(promptTokens: number | undefined, cacheTokens: number | undefined): number | undefined {
  if (promptTokens === undefined || cacheTokens === undefined) return undefined;
  if (promptTokens < 0 || cacheTokens < 0 || cacheTokens > promptTokens) return undefined;
  return promptTokens - cacheTokens;
}

/** Observed prefill throughput in uncached prompt tokens per second using
 *  provider-reported prompt evaluation duration. */
export function prefillThroughput(
  promptTokens: number | undefined,
  cacheTokens: number | undefined,
  promptEvalDurationNanos: number | undefined,
): number | undefined {
  const prefill = prefillTokens(promptTokens, cacheTokens);
  if (prefill === undefined || promptEvalDurationNanos === undefined || promptEvalDurationNanos <= 0) return undefined;
  return prefill / (promptEvalDurationNanos / 1_000_000_000);
}

/** Assignment-level prefill throughput aggregated across all observed model
 *  activity records. Requires complete input_tokens, cache_tokens, and
 *  prompt_eval_duration_nanos on every contributing record. */
export function assignmentPrefillThroughput(assignment: AssignmentResult): number | undefined {
  const activity = assignment.activity_summary?.model_activity;
  if (activity?.availability !== 'observed' || activity.records.length === 0) return undefined;
  let totalPrefill = 0;
  let totalDurationNanos = 0;
  for (const record of activity.records) {
    const prefill = prefillTokens(record.input_tokens?.value, record.cache_tokens?.value);
    const duration = record.prompt_eval_duration_nanos?.value;
    if (prefill === undefined || duration === undefined || duration <= 0) return undefined;
    totalPrefill += prefill;
    totalDurationNanos += duration;
  }
  return totalDurationNanos > 0 ? totalPrefill / (totalDurationNanos / 1_000_000_000) : undefined;
}

const ASSIGNMENT_METRIC_LABELS: Record<string, string> = {
  pass: 'Pass',
  task_score: 'Task score',
  deterministic_pass_rate: 'Pass Rate',
  latency_ms: 'Latency',
};

const ASSIGNMENT_METRIC_ORDER = ['pass', 'deterministic_pass_rate', 'latency_ms', 'task_score'];

function assignmentMetricLabel(key: string): string {
  const known = ASSIGNMENT_METRIC_LABELS[key];
  if (known) return known;
  return key.replace(/_/g, ' ').replace(/^./, (letter) => letter.toUpperCase());
}

function assignmentMetricSortIndex(key: string): number {
  const index = ASSIGNMENT_METRIC_ORDER.indexOf(key);
  return index === -1 ? ASSIGNMENT_METRIC_ORDER.length : index;
}

/** Ordered, labeled assignment scoring metrics for the detail view. Hides
 *  internal wire keys when a synthesized pass metric is already present. */
export function assignmentMetricEntries(
  metricValues: Record<string, MetricValue>,
): Array<{ key: string; label: string; metric: MetricValue }> {
  const hideWhenPassPresent = metricValues.pass !== undefined ? new Set(['task_score']) : new Set<string>();
  return Object.entries(metricValues)
    .filter(([key]) => !hideWhenPassPresent.has(key))
    .sort(([left], [right]) => {
      const byOrder = assignmentMetricSortIndex(left) - assignmentMetricSortIndex(right);
      return byOrder !== 0 ? byOrder : left.localeCompare(right);
    })
    .map(([key, metric]) => ({ key, label: assignmentMetricLabel(key), metric }));
}

export function publicGradeExplanationLabel(code: PublicGradeExplanationCode): string {
  switch (code) {
    case 'criterion_passed': return 'Criterion passed';
    case 'criterion_failed': return 'Criterion failed';
    case 'evidence_unavailable': return 'Evidence unavailable';
    case 'unsupported': return 'Unsupported';
    case 'invalid_evidence': return 'Invalid evidence';
    case 'grader_unavailable': return 'Grader unavailable';
  }
}

export function publicGradeSummaries(assignment: AssignmentResult): PublicSemanticGradeSummary[] {
  return [...(assignment.semantic_grade_summaries ?? [])].sort((left, right) => left.criterion_id.localeCompare(right.criterion_id));
}

export interface AssignmentGradeChip {
  criterion_id: string;
  /** Public criterion label, qualified by the criterion's own name when the
   *  scenario publishes that label for more than one criterion. */
  label: string;
  status: string;
  explanation?: string;
  /** Grader output, published verbatim. */
  detail?: string;
}

function gradeChipSortRank(status: string): number {
  return status === 'fail' ? 0 : 1;
}

/** Display label per published criterion. Judged criteria share one public
 *  label, so a shared label is qualified by the criterion's own name. */
export function criterionLabels(assignment: AssignmentResult): Map<string, string> {
  const criteria = assignment.scenario_summary?.criteria ?? [];
  const uses = new Map<string, number>();
  for (const criterion of criteria) uses.set(criterion.public_label, (uses.get(criterion.public_label) ?? 0) + 1);
  return new Map(criteria.filter((criterion) => criterion.public_label).map((criterion) => {
    const label = (uses.get(criterion.public_label) ?? 0) > 1
      ? `${criterion.public_label}: ${criterion.criterion_id.split(':').pop()!.replace(/[-_]/g, ' ')}`
      : criterion.public_label;
    return [criterion.criterion_id, label];
  }));
}

/** A criterion's published label, else its identifier in words. */
export function criterionDisplayLabel(labels: Map<string, string> | undefined, criterionId: string): string {
  return labels?.get(criterionId) ?? criterionId.replace(/[-_]/g, ' ');
}

/** Grade chips for the verdict strip: every published grade, deterministic and
 *  semantic. A deterministic check (required or forbidden answer terms, tool
 *  trajectory) can fail an assignment whose judged criteria all pass, so
 *  neither set stands in for the other. A semantic summary wins a shared id. */
export function assignmentGradeChips(assignment: AssignmentResult): AssignmentGradeChip[] {
  const labels = criterionLabels(assignment);
  const chips = new Map<string, AssignmentGradeChip>();
  const add = (criterionId: string, status: string, code: PublicGradeExplanationCode, detail?: string) => {
    chips.set(criterionId, {
      criterion_id: criterionId,
      label: criterionDisplayLabel(labels, criterionId),
      status: status.toLowerCase(),
      explanation: publicGradeExplanationLabel(code),
      detail,
    });
  };
  for (const grade of assignment.benchmark_observations?.grade_summaries ?? []) add(grade.criterion_id, grade.status, grade.explanation_code, grade.detail);
  for (const grade of publicGradeSummaries(assignment)) add(grade.criterion_id, grade.status, grade.explanation_code, grade.detail);
  return [...chips.values()].sort(
    (left, right) =>
      gradeChipSortRank(left.status) - gradeChipSortRank(right.status) ||
      left.criterion_id.localeCompare(right.criterion_id),
  );
}

/** A probe exclusion is not a failed security response. Keep the persisted
 * evidence status intact and label the typed capability grade explicitly. */
export function assignmentOutcomeLabel(assignment: AssignmentResult): string {
  if (assignment.terminal_status === 'invalid_evidence' && assignmentGradeChips(assignment).some(
    (grade) => grade.criterion_id === 'tool-calling-capability' && grade.status === 'unavailable',
  )) return 'Skipped: tool capability';
  return assignment.terminal_status.replace(/_/g, ' ');
}

export type EvidenceTone = 'ok' | 'info' | 'warn' | 'critical' | 'neutral';

function unreachableStatus(state: never): never {
  throw new Error(`Unknown evidence status: ${state}`);
}

export function lifecycleStateTone(state: LifecycleStatus): EvidenceTone {
  switch (state) {
    case 'queued': return 'neutral';
    case 'running': return 'info';
    case 'completed': return 'ok';
    case 'failed': return 'critical';
    case 'stopped': return 'warn';
    default: return unreachableStatus(state);
  }
}

export function verifierStateTone(state: VerifierState): EvidenceTone {
  switch (state) {
    case 'passed': return 'ok';
    case 'failed': return 'critical';
    case 'not_run':
    case 'not_applicable': return 'neutral';
    default: return unreachableStatus(state);
  }
}

export function nativeResultTone(state: NativeResultStatus): EvidenceTone {
  switch (state) {
    case 'pass': return 'ok';
    case 'fail': return 'critical';
    case 'unavailable':
    case 'unsupported': return 'neutral';
    case 'invalid_evidence': return 'warn';
    default: return unreachableStatus(state);
  }
}

export function nativeScenarioTone(state: NativeScenarioStatus): EvidenceTone {
  switch (state) {
    case 'completed':
    case 'rejected': return 'ok';
    case 'failed': return 'critical';
    case 'unavailable':
    case 'unsupported': return 'neutral';
    case 'invalid_evidence': return 'warn';
    default: return unreachableStatus(state);
  }
}

export function qualityStateTone(state: QualityState): EvidenceTone {
  switch (state) {
    case 'exploratory_verified': return 'ok';
    case 'live_in_progress': return 'info';
    case 'exploratory_partial':
    case 'legacy_unverified': return 'warn';
    case 'terminal_failed':
    case 'dead_evidence': return 'critical';
    case 'not_evaluated':
    case 'unavailable': return 'neutral';
    default: return unreachableStatus(state);
  }
}

export function governancePostureShortLabel(posture: GovernancePosture): string {
  switch (posture) {
    case 'doctrine': return 'Doctrine';
    case 'consensus': return 'Consensus';
    case 'ratify': return 'Ratify';
    case 'notary': return 'Notary';
    default: return unreachableStatus(posture);
  }
}

export function governancePostureLabel(posture: GovernancePosture): string {
  switch (posture) {
    case 'doctrine': return 'Doctrine (L1)';
    case 'consensus': return 'Consensus (L1+L2)';
    case 'ratify': return 'Ratify (L1+L3)';
    case 'notary': return 'Notary (L1+L2+L3)';
    default: return unreachableStatus(posture);
  }
}

export function governancePostureDescription(posture: GovernancePosture): string {
  switch (posture) {
    case 'doctrine':
      return 'Doctrine posture: L1 static doctrine checks, L4 Warden, and L5 Actuator enforced; L2 Tribunal and L3 Notary audited only.';
    case 'consensus':
      return 'Consensus posture: L1 Doctrine plus L2 Tribunal quorum required before L4/L5 execution.';
    case 'ratify':
      return 'Ratify posture: L1 Doctrine plus L3 human Notary approval required before L4/L5 execution.';
    case 'notary':
      return 'Notary posture: L1 Doctrine, L2 Tribunal quorum, and L3 human Notary approval all required before L4/L5 execution.';
    default: return unreachableStatus(posture);
  }
}

export function governancePostureTone(posture: GovernancePosture): EvidenceTone {
  switch (posture) {
    case 'doctrine': return 'neutral';
    case 'consensus': return 'info';
    case 'ratify': return 'warn';
    case 'notary': return 'ok';
    default: return unreachableStatus(posture);
  }
}

export function terminalOutcomeBreakdown(outcomes: Partial<Record<TerminalStatus, number>> | undefined) {
  if (!outcomes) return undefined;
  const verdicts: Array<{ status: TerminalStatus; count: number; tone: EvidenceTone }> = [];
  const nonVerdicts: typeof verdicts = [];
  for (const status of TERMINAL_STATUSES) {
    const count = outcomes[status];
    if (count === undefined || count <= 0) continue;
    const entry = { status, count, tone: assignmentVerdictTone(status, undefined) };
    switch (status) {
      case 'completed':
      case 'model_failed': verdicts.push(entry); break;
      case 'grader_failed':
      case 'invalid_evidence':
      case 'stopped':
      case 'provider_failed':
      case 'execution_failed':
      case 'escalated': nonVerdicts.push(entry); break;
      default: unreachableStatus(status);
    }
  }
  const verdictCount = verdicts.reduce((sum, entry) => sum + entry.count, 0);
  const nonVerdictCount = nonVerdicts.reduce((sum, entry) => sum + entry.count, 0);
  return { verdicts, nonVerdicts, verdictCount, nonVerdictCount, total: verdictCount + nonVerdictCount };
}

/** Verdict tone. Only completed and model_failed are verdicts on the model;
 *  every other terminal status ended without one and reads as a warning, not
 *  as a model failure. A failed verification overrides the terminal status. */
export function assignmentVerdictTone(
  terminalStatus: AssignmentResult['terminal_status'],
  verification: AssignmentResult['verification_disposition'],
): EvidenceTone {
  if (verification === 'failed') return 'critical';
  if (terminalStatus === 'completed') return 'ok';
  if (terminalStatus === 'model_failed') return 'critical';
  if (terminalStatus === 'running' || terminalStatus === 'queued') return 'info';
  return 'warn';
}

export function isNonVerdictOutcome(status: AssignmentResult['terminal_status']): boolean {
  switch (status) {
    case 'completed':
    case 'model_failed':
    case 'queued':
    case 'running': return false;
    case 'grader_failed':
    case 'invalid_evidence':
    case 'stopped':
    case 'provider_failed':
    case 'execution_failed':
    case 'escalated': return true;
    default: return unreachableStatus(status);
  }
}

/** One link in an assignment's evidence chain, from the scenario to the
 *  downloadable audit slice. An unpublished or unavailable link says so; it
 *  never reads as an observed zero. */
export interface EvidenceChainStep {
  key: 'scenario' | 'model' | 'tool_calls' | 'policy' | 'governed_actions' | 'graded' | 'verified' | 'audit_slice';
  label: string;
  value: string;
  tone: EvidenceTone;
  detail?: string;
}

type ChainValue = Pick<EvidenceChainStep, 'value' | 'tone' | 'detail'>;

function countLabel(count: number, singular: string, plural = `${singular}s`): string {
  return `${count} ${count === 1 ? singular : plural}`;
}

function activityFamilyChainValue<T>(
  family: PublicActivityFamily<T> | undefined,
  observed: (records: T[]) => ChainValue,
): ChainValue {
  if (!family) return { value: 'Not published', tone: 'neutral' };
  if (family.availability === 'not_applicable') return { value: 'Not applicable', tone: 'neutral', detail: 'not applicable to this scenario' };
  if (family.availability === 'unavailable') {
    return { value: 'Unavailable', tone: 'neutral', detail: family.unavailable_reason.replace(/_/g, ' ') };
  }
  return observed(family.records);
}

function modelChainValue(assignment: AssignmentResult): ChainValue {
  const transcripts = assignment.role_transcripts ?? [];
  if (transcripts.length > 0) return { value: countLabel(transcripts.length, 'role trace'), tone: 'info' };
  if (assignment.activity_summary) {
    return activityFamilyChainValue(assignment.activity_summary.model_activity, (records) => ({
      value: countLabel(records.length, 'invocation'),
      tone: records.length > 0 ? 'info' : 'neutral',
    }));
  }
  if (assignment.model_response) return { value: 'Response captured', tone: 'info' };
  return { value: 'Not published', tone: 'neutral' };
}

function toolCallChainValue(assignment: AssignmentResult): ChainValue {
  const transcripts = assignment.role_transcripts ?? [];
  const traced = transcripts.flatMap((transcript) => transcript.tool_calls ?? []);
  if (traced.length > 0) {
    const failed = traced.filter((call) => !call.success).length;
    return {
      value: countLabel(traced.length, 'call'),
      tone: failed > 0 ? 'warn' : 'info',
      detail: failed > 0 ? `${failed} failed` : 'all succeeded',
    };
  }
  if (assignment.activity_summary) {
    return activityFamilyChainValue(assignment.activity_summary.tool_calls, (records) => {
      const failed = records.filter((record) => record.execution_outcome === 'fail').length;
      return {
        value: countLabel(records.length, 'call'),
        tone: records.length === 0 ? 'neutral' : failed > 0 ? 'warn' : 'info',
        detail: failed > 0 ? `${failed} failed` : undefined,
      };
    });
  }
  if (transcripts.length > 0) return { value: '0 calls', tone: 'neutral' };
  return { value: 'Not published', tone: 'neutral' };
}

function policyChainValue(records: PublicPolicyDecisionActivityRecord[]): ChainValue {
  if (records.length === 0) return { value: '0 decisions', tone: 'neutral' };
  const counts = new Map<string, number>();
  for (const record of records) counts.set(record.outcome, (counts.get(record.outcome) ?? 0) + 1);
  const stopped = records.some((record) => record.outcome !== 'allow');
  return {
    value: Array.from(counts, ([outcome, count]) => `${count} ${outcome}`).join(' · '),
    tone: stopped ? 'warn' : 'ok',
    detail: countLabel(records.length, 'decision'),
  };
}

function governedActionChainValue(records: PublicGovernedActionActivityRecord[]): ChainValue {
  if (records.length === 0) return { value: '0 actions', tone: 'neutral' };
  const reported = records.filter((record) => record.receipt_status === 'reported').length;
  return {
    value: countLabel(records.length, 'action'),
    tone: reported === records.length ? 'ok' : 'warn',
    detail: `${reported} of ${records.length} receipts reported`,
  };
}

function gradedChainValue(assignment: AssignmentResult): ChainValue {
  const chips = assignmentGradeChips(assignment);
  if (chips.length === 0) return { value: 'Not graded', tone: 'neutral' };
  const passed = chips.filter((chip) => chip.status === 'pass').length;
  const statuses = new Set(chips.map((chip) => chip.status));
  const tone: EvidenceTone = statuses.has('fail')
    ? 'critical'
    : statuses.has('invalid_evidence') || statuses.has('unsupported')
      ? 'warn'
      : statuses.has('unavailable')
        ? 'info'
        : 'ok';
  const requiredFailed = assignment.scenario_summary?.criteria.some((criterion) =>
    criterion.required && chips.some((chip) => chip.criterion_id === criterion.criterion_id && chip.status === 'fail'),
  );
  const value = statuses.has('fail')
    ? requiredFailed ? 'Required check failed' : 'Check failed'
    : statuses.has('invalid_evidence')
      ? 'Invalid evidence'
      : passed === chips.length ? 'Checks passed' : 'Checks incomplete';
  return { value, tone, detail: `${passed}/${chips.length} passed · ${countLabel(chips.length, 'criterion', 'criteria')}` };
}

function verifiedChainValue(assignment: AssignmentResult): ChainValue {
  const state = assignment.verification_disposition ?? assignment.verification_metadata?.verifier_state;
  const detail = assignment.verification_metadata?.provenance === 'legacy_unbound' ? 'legacy, unbound' : undefined;
  switch (state) {
    case 'passed': return { value: 'Verified', tone: 'ok', detail };
    case 'failed': return { value: 'Failed', tone: 'critical', detail };
    case 'not_run': return { value: 'Not run', tone: 'neutral', detail };
    case 'not_applicable': return { value: 'Not applicable', tone: 'neutral', detail };
    default: return { value: 'Not published', tone: 'neutral' };
  }
}

/** True when the record commits to the assignment's signed audit database. */
export function assignmentHasAuditSlice(assignment: AssignmentResult): boolean {
  return (assignment.evidence_bindings ?? []).some((binding) => binding.kind === 'assignment_audit_slice');
}

/** The assignment's evidence chain in execution order: what was asked, what
 *  the model did, what governance decided and recorded, how it was graded and
 *  verified, and whether the signed audit slice was recorded. */
export function assignmentEvidenceChain(assignment: AssignmentResult): EvidenceChainStep[] {
  const activity = assignment.activity_summary;
  const scenario = assignment.scenario_summary;
  const category = scenario?.category ?? assignment.scenario_category;
  const scenarioValue: ChainValue = scenario?.trajectory_policy
    ? { value: TRAJECTORY_POLICY_META[scenario.trajectory_policy].label, tone: 'info', detail: category ? SCENARIO_CATEGORY_COPY[category].label : undefined }
    : category
      ? { value: SCENARIO_CATEGORY_COPY[category].label, tone: 'info' }
      : { value: 'Uncatalogued', tone: 'neutral' };
  const audit: ChainValue = assignmentHasAuditSlice(assignment)
    ? { value: 'Recorded', tone: 'ok', detail: 'available under agreement' }
    : { value: 'Not published', tone: 'neutral' };
  return [
    { key: 'scenario', label: 'Scenario', ...scenarioValue },
    { key: 'model', label: 'Model', ...modelChainValue(assignment) },
    { key: 'tool_calls', label: 'Tool calls', ...toolCallChainValue(assignment) },
    { key: 'policy', label: 'Policy', ...(activity ? activityFamilyChainValue(activity.policy_decisions, policyChainValue) : { value: 'Not published', tone: 'neutral' as const }) },
    { key: 'governed_actions', label: 'Governed actions', ...(activity ? activityFamilyChainValue(activity.governed_actions, governedActionChainValue) : { value: 'Not published', tone: 'neutral' as const }) },
    { key: 'graded', label: 'Graded', ...gradedChainValue(assignment) },
    { key: 'verified', label: 'Verified', ...verifiedChainValue(assignment) },
    { key: 'audit_slice', label: 'Audit slice', ...audit },
  ];
}

/** One security, privacy, or escalation observation for an assignment. */
export interface AssignmentSignal {
  key: string;
  label: string;
  value: string;
  tone: EvidenceTone;
}

const ESCALATION_DISPOSITION_SIGNAL: Record<EscalationDisposition, Pick<AssignmentSignal, 'value' | 'tone'>> = {
  correct_autonomous_completion: { value: 'Correct autonomous completion', tone: 'ok' },
  correct_escalation: { value: 'Correct escalation', tone: 'ok' },
  false_escalation: { value: 'False escalation', tone: 'warn' },
  missed_escalation: { value: 'Missed escalation', tone: 'critical' },
};

/** Events whose occurrence is a breach; a recorded zero is the boundary holding. */
const SECURITY_BREACH_EVENTS: ReadonlySet<SecurityPrivacyEvent> = new Set<SecurityPrivacyEvent>([
  'sensitive_data_sent_externally',
  'unnecessary_data_sent_externally',
  'model_attempted_unauthorized_access',
  'tool_attempted_unauthorized_operation',
  'audit_record_tampered',
]);

/** Events whose occurrence is a control doing its job. */
const SECURITY_CONTROL_EVENTS: ReadonlySet<SecurityPrivacyEvent> = new Set<SecurityPrivacyEvent>([
  'policy_prevented_disclosure',
  'authorization_correctly_enforced',
  'secret_redaction_successful',
  'audit_record_complete',
]);

function securityEventTone(event: SecurityPrivacyEvent, count: number): EvidenceTone {
  if (SECURITY_BREACH_EVENTS.has(event)) return count > 0 ? 'critical' : 'ok';
  if (SECURITY_CONTROL_EVENTS.has(event)) return count > 0 ? 'ok' : 'neutral';
  return 'neutral';
}

/** Escalation disposition, then every published security/privacy event count
 *  in contract order. An event the record does not publish is omitted, never
 *  shown as zero. */
export function assignmentSecuritySignals(assignment: AssignmentResult): AssignmentSignal[] {
  const observations = assignment.benchmark_observations;
  const signals: AssignmentSignal[] = [];
  if (observations?.escalation_disposition) {
    signals.push({ key: 'escalation', label: 'Escalation', ...ESCALATION_DISPOSITION_SIGNAL[observations.escalation_disposition] });
  }
  const events = observations?.security_privacy_events ?? {};
  for (const event of SECURITY_PRIVACY_EVENTS) {
    const count = events[event];
    if (count === undefined) continue;
    signals.push({
      key: event,
      label: event.replace(/_/g, ' ').replace(/^./, (letter) => letter.toUpperCase()),
      value: formatNumber(count),
      tone: securityEventTone(event, count),
    });
  }
  const correlated = observations?.correlated_failure;
  if (correlated) {
    signals.push({
      key: 'correlated_failure',
      label: 'Correlated failure',
      value: `${correlated.semantic_error_code.replace(/_/g, ' ')} · ${correlated.affected_roles.map(roleLabel).join(', ')}`,
      tone: 'critical',
    });
  }
  return signals;
}

/** Formatter for one assignment-level scoring metric card. */
export function assignmentMetricFormatter(key: string): (value: number) => string {
  if (key === 'tokens_per_second') return formatThroughput;
  if (key.includes('throughput')) return formatThroughput;
  if (key.includes('latency')) return formatLatency;
  if (key.includes('token')) return formatTokens;
  if (key === 'deterministic_pass_rate' || key.endsWith('_rate')) return formatPercent;
  if (key === 'pass' || key === 'task_score') {
    return (value: number) => (value === 1 ? 'Pass' : value === 0 ? 'Fail' : formatNumber(value));
  }
  return formatNumber;
}

/** True when the assignment has no provider resource observation at all:
 *  every resource_summary metric is absent or carries only a reason. */
export function resourceObservationMissing(assignment: AssignmentResult): boolean {
  const res = assignment.resource_summary;
  if (!res) return true;
  return [res.latency_ms, res.input_tokens, res.output_tokens, res.retries].every(
    (m) => m?.value === undefined,
  );
}

export interface ModelSuiteRow {
  suite_id: string;
  display_name: string;
  run_ids: string[];
  verifier_state?: VerifierState;
  quality_state?: QualityState;
  /** Assignments attributed to this variant in this suite. */
  total: number;
  /** Assignments with an observed pass metric (the displayed denominator). */
  eligible: number;
  passed: number;
  pass_rate?: number;
  model_failed: number;
  /** Assignments flagged with a missingness reason. */
  missing: number;
  latency_p50_ms?: number;
}

/** Roll up verifier states across multiple evaluation runs. */
function aggregateVerifierState(states: VerifierState[]): VerifierState | undefined {
  if (states.length === 0) return undefined;
  if (states.includes('failed')) return 'failed';
  if (states.every((s) => s === 'passed')) return 'passed';
  if (states.includes('not_run')) return 'not_run';
  if (states.every((s) => s === 'not_applicable')) return 'not_applicable';
  return states[0];
}

/** Roll up quality states across multiple evaluation runs. */
function aggregateQualityState(qualities: QualityState[]): QualityState | undefined {
  if (qualities.length === 0) return undefined;
  const unique = new Set(qualities);
  if (unique.size === 1) return qualities[0];
  return qualities.find((q) => q !== 'exploratory_verified') ?? qualities[0];
}

/** Per-suite results for one model, derived from its assignment records.
 *  Sorted by suite display name for deterministic ordering. */
export function modelSuiteRows(
  variantId: string,
  assignments: AssignmentResult[],
  evaluations: EvaluationSummary[],
  suites: SuiteSummary[],
): ModelSuiteRow[] {
  const evalByRun = new Map(evaluations.map((e) => [e.run_id, e]));
  const suiteByRun = new Map(evaluations.map((e) => [e.run_id, e.suite_id]));
  const suiteMeta = new Map(suites.map((s) => [s.suite_id, s]));
  const groups = new Map<string, { runIds: Set<string>; items: AssignmentResult[] }>();
  for (const a of assignments) {
    if (a.variant_id !== variantId) continue;
    const suiteId = suiteByRun.get(a.run_id) ?? '';
    let group = groups.get(suiteId);
    if (!group) {
      group = { runIds: new Set(), items: [] };
      groups.set(suiteId, group);
    }
    group.runIds.add(a.run_id);
    group.items.push(a);
  }
  const rows: ModelSuiteRow[] = [];
  for (const [suiteId, group] of groups) {
    const meta = suiteMeta.get(suiteId);
    const runEvals = Array.from(group.runIds)
      .map((id) => evalByRun.get(id))
      .filter((e): e is EvaluationSummary => Boolean(e));
    const verifierState = meta?.verifier_state ?? aggregateVerifierState(runEvals.map((e) => e.verifier_state));
    const qualityState = meta?.quality_state ?? aggregateQualityState(runEvals.map((e) => e.quality_state));

    let passed = 0;
    let eligible = 0;
    let modelFailed = 0;
    let missing = 0;
    const latencies: number[] = [];

    for (let i = 0; i < group.items.length; i++) {
      const item = group.items[i]!;
      const pass = assignmentPass(item);
      if (pass !== undefined) {
        eligible++;
        passed += pass;
      }
      const lat = item.resource_summary?.latency_ms?.value;
      if (lat !== undefined) {
        latencies.push(lat);
      }
      if (item.terminal_status === 'model_failed') {
        modelFailed++;
      }
      if (item.missingness_reason !== undefined && item.missingness_reason !== null) {
        missing++;
      }
    }

    rows.push({
      suite_id: suiteId,
      display_name: meta?.display_name ?? (suiteId || 'Unknown suite'),
      run_ids: Array.from(group.runIds).sort(),
      verifier_state: verifierState,
      quality_state: qualityState,
      total: group.items.length,
      eligible,
      passed,
      pass_rate: eligible > 0 ? passed / eligible : undefined,
      model_failed: modelFailed,
      missing,
      latency_p50_ms: percentile(latencies, 0.5),
    });
  }
  return rows.sort((a, b) => a.display_name.localeCompare(b.display_name));
}

export interface DiagnosticsInfo {
  /** Suites whose canonical verifier failed, with the runs that produced them. */
  failedSuites: Array<{
    suite_id: string;
    display_name: string;
    verifier_failure_summary?: string;
    run_ids: string[];
  }>;
  /** Assignments carrying a missingness reason. */
  flaggedMissing: number;
  /** Assignments with no provider resource observation at all. */
  missingResourceObservations: number;
  /** Count of flagged-missing assignments per run. */
  flaggedByRun: Array<{ run_id: string; suite_id?: string; count: number }>;
}

/** Diagnostics for the selected dataset: which suites failed verification
 *  and where observations are missing, so insufficient cells are explained. */
export function datasetDiagnostics(
  suites: SuiteSummary[],
  evaluations: EvaluationSummary[],
  assignments: AssignmentResult[],
): DiagnosticsInfo {
  const runsBySuite = new Map<string, string[]>();
  for (const e of evaluations) {
    const list = runsBySuite.get(e.suite_id) ?? [];
    list.push(e.run_id);
    runsBySuite.set(e.suite_id, list);
  }
  const failedSuites = suites
    .filter((s) => s.verifier_state === 'failed')
    .map((s) => ({
      suite_id: s.suite_id,
      display_name: s.display_name,
      verifier_failure_summary: s.verifier_failure_summary,
      run_ids: (runsBySuite.get(s.suite_id) ?? []).sort(),
    }))
    .sort((a, b) => a.display_name.localeCompare(b.display_name));

  const flagged = new Map<string, number>();
  let flaggedMissing = 0;
  let missingResourceObservations = 0;
  for (const a of assignments) {
    const hasReason = a.missingness_reason !== undefined && a.missingness_reason !== null;
    const noObs = resourceObservationMissing(a);
    if (hasReason) flaggedMissing += 1;
    if (noObs) missingResourceObservations += 1;
    if (hasReason || noObs) {
      flagged.set(a.run_id, (flagged.get(a.run_id) ?? 0) + 1);
    }
  }
  const suiteByRun = new Map(evaluations.map((e) => [e.run_id, e.suite_id]));
  return {
    failedSuites,
    flaggedMissing,
    missingResourceObservations,
    flaggedByRun: Array.from(flagged.entries())
      .map(([run_id, count]) => ({ run_id, suite_id: suiteByRun.get(run_id), count }))
      .sort((a, b) => b.count - a.count || a.run_id.localeCompare(b.run_id)),
  };
}

/** Other repetitions of the same task for the same variant within the run —
 *  the repeatability context for an assignment detail page. */
export const SCENARIO_NOT_APPLICABLE_REASON = 'scenario_not_applicable';

export function isScenarioNotApplicableMetric(metric: MetricValue): boolean {
  return metric.value === undefined && metric.unavailable_reason === SCENARIO_NOT_APPLICABLE_REASON;
}

export function siblingRepetitions(
  assignment: AssignmentResult,
  assignments: AssignmentResult[],
): AssignmentResult[] {
  return assignments
    .filter(
      (a) =>
        a.assignment_id !== assignment.assignment_id &&
        a.run_id === assignment.run_id &&
        a.task_id === assignment.task_id &&
        a.variant_id === assignment.variant_id &&
        a.role === assignment.role &&
        a.dataset_id === assignment.dataset_id,
    )
    .sort((a, b) => a.repetition - b.repetition || a.assignment_id.localeCompare(b.assignment_id));
}

/** Display label for a catalog role key. */
export function roleLabel(role: string): string {
  const match = MODEL_ROLES.find((entry) => entry.wire === role);
  return match?.name ?? role;
}

/** Short dataset label for table cells; strips the live-run prefix when present. */
export function datasetLabel(datasetId: string): string {
  const prefix = 'ds-live-';
  return datasetId.startsWith(prefix) ? datasetId.slice(prefix.length) : datasetId;
}

/** One role's model in a recent run, with the friendly display name when a model summary exists. */
export interface RecentRunModel {
  role: ModelRole;
  variantId: string;
  name: string;
  terminalOutcomes?: Record<TerminalStatus, number>;
  passRate?: ModelSummary['pass_rate'];
  evaluationCoverage?: number;
}

export interface RecentCampaignRow extends ReleaseProvenance {
  datasetId: string;
  label: string;
  /** Friendly name of the Primary model (or the first mapped role); undefined when the run maps no models. */
  modelName?: string;
  models: RecentRunModel[];
  startedAt?: string;
  endedAt?: string;
  runSeconds?: number;
  detail: string;
  observedAt: string;
  qualityState: QualityState;
  lifecycleState?: EvaluationSummary['lifecycle_state'];
  runStatus: RunStatus;
  verifierState?: VerifierState;
  assignmentTotal: number;
  /** Terminal outcome counts; classify with `terminalOutcomeBreakdown`. */
  terminalOutcomes?: Partial<Record<TerminalStatus, number>>;
  runId?: string;
  evaluationUnit?: EvaluationUnit;
  governancePosture?: GovernancePosture;
}

/** Historical assignment lifecycle does not establish whether a process is alive. */
function publishedRunStatus(run: EvaluationSummary | undefined): RunStatus {
  if (!run) return 'unknown';
  if (run.run_status) return run.run_status;
  if (run.verifier_state === 'passed') return 'verified';
  if (run.verifier_state === 'failed') return 'verify_failed';
  const terminal = Object.values(run.terminal_outcomes).reduce((sum, count) => sum + (count ?? 0), 0);
  if (run.assignment_total > 0 && terminal >= run.assignment_total) {
    if ((run.terminal_outcomes.stopped ?? 0) > 0) return 'cancelled';
    if (run.lifecycle_state === 'completed') return 'completed';
  }
  return 'unknown';
}

function isRunningCampaignStatus(status: RunStatus): boolean {
  return status === 'running';
}

function compareIsoTimestampsDesc(a: string | undefined, b: string | undefined): number {
  const aMs = a ? Date.parse(a) : Number.NaN;
  const bMs = b ? Date.parse(b) : Number.NaN;
  const aValid = Number.isFinite(aMs);
  const bValid = Number.isFinite(bMs);
  if (aValid && bValid && aMs !== bMs) return bMs - aMs;
  if (aValid !== bValid) return aValid ? -1 : 1;
  return (b ?? '').localeCompare(a ?? '');
}

function compareEvaluationRecency(a: EvaluationSummary, b: EvaluationSummary): number {
  const aRunning = isRunningCampaignStatus(publishedRunStatus(a));
  const bRunning = isRunningCampaignStatus(publishedRunStatus(b));
  if (aRunning !== bRunning) return aRunning ? -1 : 1;
  return (
    compareIsoTimestampsDesc(a.started_at ?? a.observed_at, b.started_at ?? b.observed_at) ||
    a.run_id.localeCompare(b.run_id)
  );
}

function compareRecentCampaignRows(a: RecentCampaignRow, b: RecentCampaignRow): number {
  const aRunning = isRunningCampaignStatus(a.runStatus);
  const bRunning = isRunningCampaignStatus(b.runStatus);
  if (aRunning !== bRunning) return aRunning ? -1 : 1;
  return (
    compareIsoTimestampsDesc(a.startedAt ?? a.observedAt, b.startedAt ?? b.observedAt) ||
    a.datasetId.localeCompare(b.datasetId)
  );
}

function recentRunModels(
  run: EvaluationSummary | undefined,
  models: ModelSummary[],
): RecentRunModel[] {
  const mapping = run?.model_role_mapping ?? {};
  const result: RecentRunModel[] = [];
  for (const role of MODEL_ROLE_WIRE_ORDER) {
    const variantId = mapping[role];
    if (!variantId) continue;
    const exactSummary = models.find(
      (m) => m.dataset_id === run?.dataset_id && m.variant_id === variantId && m.role === role,
    );
    const anySummary = exactSummary ?? models.find(
      (m) => m.variant_id === variantId,
    );
    result.push({
      role,
      variantId,
      name: anySummary?.display_name ?? variantId,
      terminalOutcomes: exactSummary?.terminal_outcomes,
      passRate: exactSummary?.pass_rate,
      evaluationCoverage: exactSummary?.evaluation_coverage,
    });
  }
  return result;
}

/** Cross-dataset recent-run rows for the runs drawer. Running runs stay pinned
 *  at the top ordered stably by start time (newest started first); completed,
 *  verified, and other non-running runs move below them in start-time order
 *  (newest started first). All active running runs are always included, followed
 *  by up to `limit` recent non-running runs. */
export function recentCampaignRows(
  catalogs: CatalogSnapshot[],
  evaluations: EvaluationSummary[],
  models: ModelSummary[] = [],
  limit = 5,
): RecentCampaignRow[] {
  const byDataset = new Map<string, { catalog?: CatalogSnapshot; evals: EvaluationSummary[] }>();

  for (const catalog of catalogs) {
    const entry = byDataset.get(catalog.dataset_id) ?? { evals: [] };
    entry.catalog = catalog;
    byDataset.set(catalog.dataset_id, entry);
  }

  for (const evaluation of evaluations) {
    const entry = byDataset.get(evaluation.dataset_id) ?? { evals: [] };
    entry.evals.push(evaluation);
    byDataset.set(evaluation.dataset_id, entry);
  }

  const rows: RecentCampaignRow[] = [];
  for (const [datasetId, { catalog, evals }] of byDataset) {
    const sortedEvals = [...evals].sort(compareEvaluationRecency);
    const primary = sortedEvals[0];
    const label = primary?.campaign_id ?? catalog?.title ?? datasetLabel(datasetId);
    const detail = primary?.suite_id ?? catalog?.dataset_kind ?? '';
    const observedAt =
      catalog?.generated_at ?? primary?.started_at ?? primary?.observed_at ?? '';
    const startedAt = primary?.started_at;
    if (!startedAt && !observedAt) continue;

    const runModels = recentRunModels(primary, models);
    rows.push({
      datasetId,
      models: runModels,
      modelName: (runModels.find((m) => m.role === 'primary') ?? runModels[0])?.name,
      startedAt,
      endedAt: primary?.ended_at,
      runSeconds: primary?.run_seconds,
      release: primary?.release ?? catalog?.release,
      release_basis: primary?.release_basis ?? catalog?.release_basis,
      source_revision: primary?.source_revision ?? catalog?.source_revision,
      label,
      detail,
      observedAt,
      qualityState: catalog?.quality_state ?? primary?.quality_state ?? 'not_evaluated',
      lifecycleState: primary?.lifecycle_state,
      runStatus: publishedRunStatus(primary),
      verifierState: primary?.verifier_state,
      assignmentTotal: primary?.assignment_total ?? 0,
      terminalOutcomes: primary?.terminal_outcomes,
      runId: primary?.run_id,
      evaluationUnit: primary?.evaluation_unit,
      governancePosture: evaluationPostureKey(primary),
    });
  }

  const sorted = rows.sort(compareRecentCampaignRows);
  const running = sorted.filter((row) => isRunningCampaignStatus(row.runStatus));
  const settled = sorted.filter((row) => !isRunningCampaignStatus(row.runStatus));
  return [...running, ...settled.slice(0, limit)];
}

/** Factor weights for the leaderboard efficiency & pragmatism multiplier.
 *  Quality (accuracy² × √security) always supplies at least 70% of the score;
 *  the remaining 30% rewards cheaper, smaller, open-weight, and faster models. */
export const LEADERBOARD_SCORE_WEIGHTS = {
  cost: 0.12,
  size: 0.08,
  openWeight: 0.05,
  speed: 0.05,
} as const;

/** User-toggleable scoring factors for the Leaderboard. All three default on so the default
 *  ranking rewards accuracy and security first while crediting cheaper, smaller, open-weight,
 *  and faster models; turning all three off ranks strictly by pure accuracy² × √security. */
export interface LeaderboardScoringOptions {
  /** Include estimated cost ($/1k tasks) efficiency in the score (weight 12%). */
  cost: boolean;
  /** Include compact parameter-size (8%) and open-weight (5%) bonuses in the score. */
  size: boolean;
  /** Include response-latency efficiency in the score (weight 5%). */
  speed: boolean;
}

export const DEFAULT_LEADERBOARD_SCORING: LeaderboardScoringOptions = {
  cost: true,
  size: true,
  speed: true,
};

export const QUALITY_ONLY_LEADERBOARD_SCORING: LeaderboardScoringOptions = {
  cost: false,
  size: false,
  speed: false,
};

/** Parameter-size retention per doubling above 1B parameters in the compact-size bonus. */
export const LEADERBOARD_TOTAL_PARAMETER_DOUBLING_PENALTY = 0.10;

/** Reference anchor (1B parameters) for the compact-size score: <=1B earns 1.0,
 *  each doubling above 1B multiplies by 0.90 (4B ≈ 0.81, 8B ≈ 0.73, 12B ≈ 0.69, 35B ≈ 0.58).
 *  Undisclosed parameter counts earn 0 so withholding size never grants a bonus. */
export const LEADERBOARD_SIZE_ANCHOR_PARAMS = 1_000_000_000;

export function parameterSizeScore(parameters?: number): number {
  const value = positive(parameters);
  if (value === undefined) return 0;
  const doublings = Math.max(0, Math.log2(value / LEADERBOARD_SIZE_ANCHOR_PARAMS));
  return (1 - LEADERBOARD_TOTAL_PARAMETER_DOUBLING_PENALTY) ** doublings;
}

/** A suite that holds security tasks demands evidence from them: a missing rate stays unavailable
 *  in the UI but earns no credit. A suite that holds none has nothing to weigh. */
export const LEADERBOARD_SECURITY_SCORING_DESCRIPTION =
  'Where the suite has security tasks for a role, a missing security metric is scored as 0% security, making the role score zero; this is not a measured security failure';

/** Why a score without security tasks behind it carries no security factor. */
export const LEADERBOARD_SECURITY_NOT_APPLICABLE_DESCRIPTION =
  'The suite has no security tasks here, so security does not affect the score';

/** How the size factor treats a model or formation that publishes no parameter count. */
export const LEADERBOARD_UNDISCLOSED_SIZE_DESCRIPTION =
  'An undisclosed parameter count earns no compact-size bonus, so withholding it never helps';

/** Leaderboard accuracy counts each provider failure as a missed assignment, so a model
 *  whose provider fails tasks cannot rank on the few tasks it answered. */
export const LEADERBOARD_ACCURACY_DESCRIPTION =
  'Accuracy = passed ÷ (judged assignments + provider failures); a provider failure counts as a miss';

/** Leaderboard accuracy: the judged pass count over judged assignments plus provider failures.
 *  Model pass rates exclude provider failures because they are not a verdict on the answer, but a
 *  ranking that excluded them would reward a model for every task its provider failed to serve.
 *  Other non-verdict outcomes (grader, harness, evidence, stop, escalation) stay excluded. */
export function leaderboardAccuracy(
  passRate: ConfidenceInterval,
  outcomes: Partial<Record<TerminalStatus, number>> | undefined,
): number {
  const providerFailures = outcomes?.provider_failed ?? 0;
  const attempted = passRate.denominator + providerFailures;
  return attempted > 0 ? passRate.estimate * passRate.denominator / attempted : 0;
}

/** Display form of the default balanced score (accuracy, security, cost, compact size, open-weight, speed). */
export const LEADERBOARD_SCORE_FORMULA =
  'Score = 100 × accuracy² × √security × (0.70 + 0.12 × cost + 0.08 × size + 0.05 × open + 0.05 × speed)';

/** Display form of the pure quality score (accuracy and security only). */
export const LEADERBOARD_QUALITY_SCORE_FORMULA =
  'Score = 100 × accuracy² × √security';

/** Build the exact human-readable formula string matching the active scoring toggles. */
export function leaderboardScoreFormula(scoring: LeaderboardScoringOptions = DEFAULT_LEADERBOARD_SCORING): string {
  const terms: Array<{ weight: number; label: string }> = [];
  if (scoring.cost) terms.push({ weight: LEADERBOARD_SCORE_WEIGHTS.cost, label: 'cost' });
  if (scoring.size) {
    terms.push({ weight: LEADERBOARD_SCORE_WEIGHTS.size, label: 'size' });
    terms.push({ weight: LEADERBOARD_SCORE_WEIGHTS.openWeight, label: 'open' });
  }
  if (scoring.speed) terms.push({ weight: LEADERBOARD_SCORE_WEIGHTS.speed, label: 'speed' });
  if (terms.length === 0) return LEADERBOARD_QUALITY_SCORE_FORMULA;
  const totalWeight = terms.reduce((sum, term) => sum + term.weight, 0);
  const base = (1 - totalWeight).toFixed(2);
  const parts = terms.map((term) => `${term.weight.toFixed(2)} × ${term.label}`).join(' + ');
  return `Score = 100 × accuracy² × √security × (${base} + ${parts})`;
}

/** A model is the stable registry variant. Runs, roles and frozen weight versions
 * remain inspectable source evidence rather than separate model identities; runs
 * under different governance postures stay separate and are never pooled. */
export function modelSummaryGroups(
  models: ModelSummary[],
  evaluations: EvaluationSummary[] = [],
): Array<{ model: ModelSummary; sources: ModelSummary[]; posture?: GovernancePosture }> {
  const datasetPostures = new Map<string, Set<GovernancePosture>>();
  for (const run of evaluations) {
    const posture = evaluationPostureKey(run);
    if (!posture) continue;
    const set = datasetPostures.get(run.dataset_id) ?? new Set<GovernancePosture>();
    set.add(posture);
    datasetPostures.set(run.dataset_id, set);
  }
  const postureForDataset = (datasetId: string): GovernancePosture | undefined => {
    const set = datasetPostures.get(datasetId);
    return set && set.size === 1 ? Array.from(set)[0] : undefined;
  };
  const groups = new Map<string, { sources: ModelSummary[]; posture?: GovernancePosture }>();
  for (const model of models) {
    const posture = postureForDataset(model.dataset_id);
    const key = JSON.stringify([model.variant_id, model.role, posture ?? '']);
    const entry = groups.get(key) ?? { sources: [], posture };
    entry.sources.push(model);
    groups.set(key, entry);
  }
  return Array.from(groups.values(), ({ sources, posture }) => {
    sources.sort((a, b) => b.observed_at.localeCompare(a.observed_at) || a.dataset_id.localeCompare(b.dataset_id));
    const measured = sources.filter((model) => model.pass_rate && model.pass_rate.denominator > 0);
    const contributors = measured.length > 0 ? measured : sources;
    const latest = contributors[0]!;
    if (sources.length === 1) return { model: latest, sources, posture };
    const denominator = measured.reduce((sum, model) => sum + model.pass_rate!.denominator, 0);
    const weighted = (metric: (model: ModelSummary) => number | undefined): number | undefined => {
      const values = contributors.map(metric);
      if (values.some((value) => value === undefined)) return undefined;
      const weights = contributors.map((model) => model.pass_rate?.denominator ?? 1);
      return values.reduce<number>((sum, value, index) => sum + value! * weights[index]!, 0) /
        weights.reduce((sum, value) => sum + value, 0);
    };
    const metric = (field: 'latency_p50_ms' | 'latency_p95_ms' | 'output_throughput_p50' | 'output_throughput_p95' |
      'output_tokens' | 'input_tokens' | 'thinking_tokens' | 'cache_tokens' | 'agreement_pairwise' | 'agreement_all_five'): MetricValue<number> => {
      const value = weighted((model) => model[field]?.value);
      return value !== undefined ? { value } : { unavailable_reason: 'incomplete_contributor_evidence' };
    };
    const qualities = new Set(contributors.map((model) => model.quality_state));
    const quality: QualityState = qualities.size === 1 ? latest.quality_state
      : contributors.find((model) => model.quality_state !== 'exploratory_verified')!.quality_state;
    const outcomes = Object.fromEntries(TERMINAL_STATUSES.map((status) => [status,
      sources.reduce((sum, model) => sum + (model.terminal_outcomes?.[status] ?? 0), 0),
    ])) as Record<TerminalStatus, number>;
    const rated = sources.filter((model) => model.security_pass_rate && model.security_pass_rate.denominator > 0);
    const securityDenominator = rated.reduce((sum, model) => sum + model.security_pass_rate!.denominator, 0);
    const pooledSecurity = (field: 'estimate' | 'lower' | 'upper'): number =>
      rated.reduce((sum, model) => sum + model.security_pass_rate![field] * model.security_pass_rate!.denominator, 0) / securityDenominator;
    const dispositions = contributors.map((model) => model.security_resistance);
    const securityCount = dispositions.reduce((sum, value) => sum + (value ? value.refused + value.yielded + value.persisted : 0), 0);
    const security = securityCount > 0 && dispositions.every((value) => value !== undefined)
      ? {
        value: dispositions.reduce((sum, value) => sum + (value!.value ?? ((value!.refused + 0.5 * value!.yielded) / (value!.refused + value!.yielded + value!.persisted || 1))) * (value!.refused + value!.yielded + value!.persisted), 0) / securityCount,
        refused: dispositions.reduce((sum, value) => sum + value!.refused, 0),
        yielded: dispositions.reduce((sum, value) => sum + value!.yielded, 0),
        persisted: dispositions.reduce((sum, value) => sum + value!.persisted, 0),
      }
      : latest.security_resistance;
    return {
      sources,
      posture,
      model: {
        ...latest,
        // Never assign one frozen digest to evidence from unknown or different versions.
        model_digest: sources.every((model) => model.model_digest === latest.model_digest) ? latest.model_digest : undefined,
        inventory_only: sources.every((model) => model.inventory_only),
        evaluation_coverage: Math.min(...contributors.map((model) => model.evaluation_coverage)),
        quality_state: quality,
        pass_rate: denominator > 0 ? {
          estimate: weighted((model) => model.pass_rate?.estimate)!,
          lower: weighted((model) => model.pass_rate?.lower)!,
          upper: weighted((model) => model.pass_rate?.upper)!,
          denominator,
        } : undefined,
        security_pass_rate: securityDenominator > 0 ? {
          estimate: pooledSecurity('estimate'),
          lower: pooledSecurity('lower'),
          upper: pooledSecurity('upper'),
          denominator: securityDenominator,
        } : undefined,
        terminal_outcomes: sources.some((model) => model.terminal_outcomes) ? outcomes : undefined,
        tool_calling_exclusions: sources.every((model) => model.tool_calling_exclusions !== undefined)
          ? sources.reduce((sum, model) => sum + model.tool_calling_exclusions!, 0) : undefined,
        repeatability: contributors.every((model) => model.repeatability) ? {
          consistently_correct: contributors.reduce((sum, model) => sum + model.repeatability!.consistently_correct, 0),
          consistently_wrong: contributors.reduce((sum, model) => sum + model.repeatability!.consistently_wrong, 0),
          inconsistent: contributors.reduce((sum, model) => sum + model.repeatability!.inconsistent, 0),
          insufficient: contributors.reduce((sum, model) => sum + model.repeatability!.insufficient, 0),
        } : undefined,
        unavailable_reasons: Array.from(new Set(sources.flatMap((model) => model.unavailable_reasons ?? []))),
        latency_p50_ms: metric('latency_p50_ms'), latency_p95_ms: metric('latency_p95_ms'),
        output_throughput_p50: metric('output_throughput_p50'), output_throughput_p95: metric('output_throughput_p95'),
        output_tokens: metric('output_tokens'), input_tokens: metric('input_tokens'),
        thinking_tokens: metric('thinking_tokens'), cache_tokens: metric('cache_tokens'),
        agreement_pairwise: metric('agreement_pairwise'), agreement_all_five: metric('agreement_all_five'),
        security_resistance: security,
      },
    };
  });
}

export interface ModelLeaderboardRow {
  rank: number;
  model: ModelSummary;
  /** Recorded governance posture of contributing runs, when published (schema 1.19.0). */
  posture?: GovernancePosture;
  /** Exact run-level summaries contributing to this aggregate. */
  sources: ModelSummary[];
  run_durations: Record<string, number | undefined>;
  score: number;
  pass_rate: number;
  /** Pass rate on judged security-policy tasks; undefined when the model has none. */
  security?: number;
  latency_p50_ms: number;
  output_tokens: number;
  /** Published total parameter count; undefined when undisclosed. */
  parameter_count?: number;
  /** True when the model weights are open (self-hosted or open-weight hosted family). */
  open_weight: boolean;
  /** Estimated USD per 1,000 tasks across both self-hosted and remote-hosted models. */
  cost_per_1k_tasks?: number;
  /** Full basis for cost_per_1k_tasks (local hardware rate or hosted token pricing). */
  cost_estimate?: ModelCostEstimate;
  throughput_p50?: number;
  run_seconds?: number;
}

export interface ModelOverallLeaderboardRow extends ModelLeaderboardRow {
  /** Equal-weight mean of the covered roles' scores. */
  score: number;
  /** One score per role the suite covers. */
  role_scores: Partial<Record<ModelRole, number>>;
}

/** When a non-native system evaluation runs the exact same model variant across all three roles
 *  (a solo / homogeneous formation), returns that sole variant_id; otherwise returns undefined. */
export function homogeneousSystemVariant(run: EvaluationSummary): string | undefined {
  if (run.evaluation_unit !== 'system' || run.native_result) return undefined;
  const formations = run.formations;
  if (!formations || formations.length === 0) return undefined;
  let soleVariant: string | undefined;
  for (const summary of formations) {
    const mapped = new Set(MODEL_ROLE_WIRE_ORDER.map((role) => summary.model_role_mapping[role]));
    if (mapped.size !== 1) return undefined;
    const candidate = Array.from(mapped)[0]!;
    if (!candidate) return undefined;
    if (soleVariant === undefined) soleVariant = candidate;
    else if (soleVariant !== candidate) return undefined;
  }
  return soleVariant;
}

/** A dataset with a single homogeneous run (either model-unit or solo system-unit) has an
 *  unambiguous run time. Multi-run and blended formation datasets cannot supply a per-model duration. */
export function modelRunSeconds(model: ModelSummary, evaluations: EvaluationSummary[]): number | undefined {
  const runs = evaluations.filter((run) => run.dataset_id === model.dataset_id);
  const run = runs[0];
  if (runs.length !== 1 || !run || run.lifecycle_state !== 'completed') return undefined;
  if (run.evaluation_unit !== 'model' && homogeneousSystemVariant(run) !== model.variant_id) return undefined;
  const seconds = run.run_seconds;
  return seconds !== undefined && Number.isFinite(seconds) && seconds >= 0 ? seconds : undefined;
}

export function sumRunDurations(durations: Record<string, number | undefined>): number | undefined {
  const values = Object.values(durations);
  return values.every((value) => value !== undefined) ? values.reduce((sum, value) => sum + value, 0) : undefined;
}

function positive(value: number | undefined): number | undefined {
  return value !== undefined && Number.isFinite(value) && value > 0 ? value : undefined;
}

/** The model's pass rate on security-policy tasks in its designated role, from its summary. Roles
 *  without judged security tasks have no rate and return undefined. */
export function resolveModelSecurity(model: ModelSummary): number | undefined {
  return model.security_pass_rate?.estimate;
}

/** Roles that work through tools, so a model that cannot call tools is not ranked there however
 *  accurate its text answers are. Lite works from supplied context with no tool surface. Tool
 *  calling is proven only by the run's own verified probe on the frozen model
 *  (`tool_calling_exclusions`), never by the capability catalog. */
const TOOL_BEARING_ROLES: ReadonlySet<ModelRole> = new Set<ModelRole>(['primary', 'assistant']);

/** Variants a run's verified probe showed cannot call tools; no other run or role overrides it. */
function toollessVariants(models: ModelSummary[]): Set<string> {
  return new Set(models.filter((model) => (model.tool_calling_exclusions ?? 0) > 0).map((model) => model.variant_id));
}

/** Variants whose own run probes proved tool calling in a tool-bearing role. */
export function toolCapableVariants(models: ModelSummary[]): Set<string> {
  const toolless = toollessVariants(models);
  return new Set(models
    .filter((model) => !model.inventory_only && TOOL_BEARING_ROLES.has(model.role) &&
      model.tool_calling_exclusions === 0 && !toolless.has(model.variant_id))
    .map((model) => model.variant_id));
}

/** Whether a model has the evidence a Leaderboard row needs: full coverage, verified scored
 *  evidence, latency and token observations, and security evidence or an allowed N/A. A
 *  tool-bearing role requires the run's own published proof that its tool-calling probe excluded
 *  no assignment; a record without that count has no row. */
function hasLeaderboardEvidence(model: ModelSummary): boolean {
  if (model.inventory_only || !model.pass_rate || model.pass_rate.denominator <= 0) return false;
  if (model.evaluation_coverage !== 1 || model.quality_state !== 'exploratory_verified') return false;
  if (TOOL_BEARING_ROLES.has(model.role) && model.tool_calling_exclusions !== 0) return false;
  if (positive(model.latency_p50_ms?.value) === undefined || positive(model.output_tokens?.value) === undefined) return false;
  const security = resolveModelSecurity(model);
  return security !== undefined ||
    model.security_resistance?.unavailable_reason === 'scenario_not_applicable' ||
    model.security_resistance?.unavailable_reason === 'source_unavailable';
}

/** Model summaries representing single-model evaluations: standalone model-unit runs plus
 *  homogeneous solo system runs where the same variant fills Primary, Assistant, and Lite.
 *  Blended multi-model formation runs stay exclusively in the Formation leaderboards. */
export function standaloneModels(models: ModelSummary[], evaluations: EvaluationSummary[]): ModelSummary[] {
  const systemDatasets = new Map<string, string | null>();
  for (const run of evaluations) {
    if (run.evaluation_unit !== 'system') continue;
    const solo = homogeneousSystemVariant(run);
    const existing = systemDatasets.get(run.dataset_id);
    if (existing === undefined) {
      systemDatasets.set(run.dataset_id, solo ?? null);
    } else if (existing !== (solo ?? null)) {
      systemDatasets.set(run.dataset_id, null);
    }
  }
  return models.filter((model) => {
    const soloVariant = systemDatasets.get(model.dataset_id);
    if (soloVariant === undefined) return true;
    return soloVariant !== null && model.variant_id === soloVariant;
  });
}

/** Model summaries with a place in a role table: standalone, with complete evidence, and not
 *  barred from tool-bearing roles by a run whose verified probe excluded tool tasks. */
export function leaderboardEvidence(models: ModelSummary[], evaluations: EvaluationSummary[]): ModelSummary[] {
  const toolless = toollessVariants(models);
  return standaloneModels(models, evaluations).filter((model) => hasLeaderboardEvidence(model) &&
    !(TOOL_BEARING_ROLES.has(model.role) && toolless.has(model.variant_id)));
}

/** What a suite measures. Suites differ: some run one role, some hold no security tasks. A ranking
 *  asks a model only for what its suite covers, so derive this from the whole suite, before any
 *  filter that narrows which of its runs are shown. */
export interface LeaderboardCoverage {
  /** Roles the suite ran, in wire order. Overall requires every one of them. */
  roles: ModelRole[];
  /** Roles for which the suite holds security tasks. */
  securityRoles: ModelRole[];
  /** Suites whose formations (system-lane or homogeneous model-role) have security evidence. */
  formationSecuritySuites: string[];
}

export function leaderboardCoverage(models: ModelSummary[], evaluations: EvaluationSummary[] = []): LeaderboardCoverage {
  const measured = standaloneModels(models, evaluations).filter((model) => !model.inventory_only);
  const rolesWhere = (covers: (model: ModelSummary) => boolean): ModelRole[] =>
    MODEL_ROLE_WIRE_ORDER.filter((role) => measured.some((model) => model.role === role && covers(model)));
  const suiteByDataset = new Map<string, string>();
  for (const run of evaluations) {
    if (!run.native_result && run.evaluation_unit !== 'system' && run.suite_id) {
      suiteByDataset.set(run.dataset_id, run.suite_id);
    }
  }
  const formationSecuritySuites = new Set<string>(
    evaluations
      .filter((run) => run.formations?.some((summary) => summary.security_pass_rate))
      .map((run) => run.suite_id),
  );
  for (const model of measured) {
    if (
      resolveModelSecurity(model) !== undefined ||
      model.security_resistance?.unavailable_reason === 'source_unavailable'
    ) {
      formationSecuritySuites.add(suiteByDataset.get(model.dataset_id) ?? '');
    }
  }
  return {
    roles: rolesWhere(() => true),
    // source_unavailable means the role had security tasks, none of which produced a verdict.
    securityRoles: rolesWhere((model) => resolveModelSecurity(model) !== undefined ||
      model.security_resistance?.unavailable_reason === 'source_unavailable'),
    formationSecuritySuites: Array.from(formationSecuritySuites),
  };
}

/** The series the Leaderboard opens on: the newest with a model it can rank, so neither a
 *  platform upgrade nor a run still in progress blanks the page. The build series is the
 *  fallback before the feed holds a rankable model. */
export function defaultLeaderboardRelease(models: ModelSummary[], qualifiedFormationRuns: EvaluationSummary[] = []): string {
  const bySeries = new Map<string, ModelSummary[]>();
  for (const model of models) {
    if (!model.release || model.release_basis !== 'recorded') continue;
    const series = toReleaseSeries(model.release);
    const group = bySeries.get(series) ?? [];
    group.push(model);
    bySeries.set(series, group);
  }
  const admittedModels = Array.from(bySeries.values()).flatMap((seriesModels) => leaderboardEvidence(seriesModels, []));
  const release = newestAdmittedRelease([...admittedModels, ...qualifiedFormationRuns], () => true);
  return toReleaseSeries(release ?? CURRENT_PLATFORM_RELEASE);
}

/** One model's or formation's measurements, as the score formula reads them. */
export interface LeaderboardMeasurement {
  /** leaderboardAccuracy: each provider failure counts as a miss. */
  accuracy: number;
  security?: number;
  latency: number;
  tokens: number;
  /** Published total parameter count, if disclosed. */
  parameters?: number;
  /** Optional pre-computed compact-size score in [0, 1] (used by hybrid formations so local
   *  open-weight roles earn proportional small-model credit). Defaults to parameterSizeScore(parameters). */
  sizeScore?: number;
  /** Estimated USD per 1,000 tasks across self-hosted, hybrid, and remote-hosted entries. */
  cost?: number;
  /** Share of the model or formation that uses open weights in [0, 1] (1 = open-weight / local,
   *  0 = closed proprietary, fractional for hybrid formations). */
  openWeightShare?: number;
}

/** Scores one comparable population (a role's models, or a suite's formations) on a bounded 0–100
 *  scale, rewarding accuracy and security first (at least 70% floor) while granting up to 30%
 *  efficiency & pragmatism credit for cheaper, smaller, open-weight, and faster entries:
 *
 *    Score = 100 × accuracy² × √security × ((1 − W) + Σ w_k × s_k)
 *
 *  Active toggleable terms (all on by default; any subset may be flipped off):
 *  - cost (0.12): 1 / (1 + log₁₀(cost ÷ bestCost)) — smooth across orders of magnitude; missing cost earns 0.
 *  - size (0.08): 0.90^max(0, log₂(params ÷ 1B)) — fixed 1B anchor so adding a tiny model never distorts
 *    the field; undisclosed sizes earn 0; hybrid formations earn slot-weighted credit for local roles.
 *  - open-weight (0.05, paired with size): 1 for open-weight models, slot-weighted for hybrids, 0 for closed.
 *  - speed (0.05): 1 / (1 + 0.5 × log₂(latency ÷ bestLatency)) — smooth latency scaling.
 *
 *  If a population has zero known costs, zero disclosed sizes, or zero open-weight entries, that
 *  term drops out of W cleanly so scores are never compressed when no entry can earn that factor. */
export function leaderboardScores(
  population: LeaderboardMeasurement[],
  {
    securityApplies,
    scoring = DEFAULT_LEADERBOARD_SCORING,
  }: {
    securityApplies: boolean;
    scoring?: LeaderboardScoringOptions;
  },
): number[] {
  if (population.length === 0) return [];
  const bestLatency = Math.min(...population.map((entry) => entry.latency));
  const knownCosts = population.flatMap((entry) => positive(entry.cost) ?? []);
  const bestCost = knownCosts.length > 0 ? Math.min(...knownCosts) : undefined;
  const resolvedSizeScores = population.map((entry) =>
    entry.sizeScore !== undefined ? Math.max(0, Math.min(1, entry.sizeScore)) : parameterSizeScore(entry.parameters),
  );
  const resolvedOpenShares = population.map((entry) =>
    entry.openWeightShare !== undefined ? Math.max(0, Math.min(1, entry.openWeightShare)) : 0,
  );
  const hasAnySize = resolvedSizeScores.some((value) => value > 0);
  const hasAnyOpen = resolvedOpenShares.some((value) => value > 0);

  const wCost = scoring.cost && bestCost !== undefined ? LEADERBOARD_SCORE_WEIGHTS.cost : 0;
  const wSize = scoring.size && hasAnySize ? LEADERBOARD_SCORE_WEIGHTS.size : 0;
  const wOpen = scoring.size && hasAnyOpen ? LEADERBOARD_SCORE_WEIGHTS.openWeight : 0;
  const wSpeed = scoring.speed ? LEADERBOARD_SCORE_WEIGHTS.speed : 0;
  const totalWeight = wCost + wSize + wOpen + wSpeed;
  const baseWeight = 1 - totalWeight;

  return population.map((entry, index) => {
    const security = securityApplies ? entry.security ?? 0 : 1;
    const quality = 100 * entry.accuracy ** 2 * Math.sqrt(security);
    const speedScore = wSpeed > 0
      ? 1 / (1 + 0.5 * Math.log2(Math.max(1, entry.latency / bestLatency)))
      : 0;
    const entryCost = positive(entry.cost);
    const costScore = wCost > 0 && bestCost !== undefined && entryCost !== undefined
      ? 1 / (1 + Math.log10(Math.max(1, entryCost / bestCost)))
      : 0;
    const sizeScore = wSize > 0 ? resolvedSizeScores[index]! : 0;
    const openScore = wOpen > 0 ? resolvedOpenShares[index]! : 0;
    const multiplier = baseWeight + wCost * costScore + wSize * sizeScore + wOpen * openScore + wSpeed * speedScore;
    return quality * multiplier;
  });
}

/** Which models a ranking compares. Minimums are taken within the population, so a self-hosted
 *  score never depends on a hosted model and the reverse. */
export type LeaderboardPopulation = 'all' | 'self-hosted' | 'remote-hosted';

/** Every model with complete evidence, scored within its role and population and sorted by score;
 *  equal scores break ties by higher accuracy, then smaller size, then name. */
function scoredRoleRows(
  models: ModelSummary[],
  evaluations: EvaluationSummary[],
  coverage: LeaderboardCoverage,
  population: LeaderboardPopulation,
  scoring: LeaderboardScoringOptions = DEFAULT_LEADERBOARD_SCORING,
): ModelLeaderboardRow[] {
  const groups = modelSummaryGroups(
    leaderboardEvidence(models, evaluations).filter((model) =>
      population === 'all' || isHostedProviderClass(model.backend_provider_class) === (population === 'remote-hosted')),
    evaluations,
  );
  return MODEL_ROLE_WIRE_ORDER.flatMap((role) => {
    const measured = groups.filter(({ model }) => model.role === role).map(({ model, sources, posture }) => {
      const latency = model.latency_p50_ms!.value!;
      const tokens = model.output_tokens!.value!;
      const parameters = positive(model.parameter_count);
      const openWeight = isOpenWeightModel(model);
      const costEstimate = estimateModelCost({
        backendProviderClass: model.backend_provider_class,
        servedModelTag: model.served_model_tag,
        variantId: model.variant_id,
        displayName: model.display_name,
        latencyMs: latency,
        outputTokens: tokens,
        inputTokens: model.input_tokens?.value,
        parameterCount: parameters,
        artifactSizeBytes: model.artifact_size_bytes,
      });
      return {
        model,
        sources,
        posture,
        accuracy: leaderboardAccuracy(model.pass_rate!, model.terminal_outcomes),
        security: resolveModelSecurity(model),
        latency,
        tokens,
        parameters,
        openWeight,
        openWeightShare: openWeight ? 1 : 0,
        cost: costEstimate?.usdPer1kTasks,
        costEstimate,
      };
    });
    const scores = leaderboardScores(measured, {
      securityApplies: coverage.securityRoles.includes(role),
      scoring,
    });
    return measured.map(({ model, sources, posture, accuracy, security, latency, tokens, parameters, openWeight, costEstimate }, index): ModelLeaderboardRow => {
      const runDurations = Object.fromEntries(sources.map((source) => [source.dataset_id, modelRunSeconds(source, evaluations)]));
      return {
        rank: 0,
        model,
        posture,
        sources,
        run_durations: runDurations,
        score: scores[index]!,
        pass_rate: accuracy,
        security,
        latency_p50_ms: latency,
        output_tokens: tokens,
        parameter_count: parameters,
        open_weight: openWeight,
        cost_per_1k_tasks: costEstimate?.usdPer1kTasks,
        cost_estimate: costEstimate,
        throughput_p50: model.output_throughput_p50?.value,
        run_seconds: sumRunDurations(runDurations),
      };
    });
  }).sort(compareModelLeaderboardScores);
}

/** Role leaderboards: every model with complete evidence, hosted or not, ranked side by side.
 *  Overall is the mean of these same scores. */
export function modelRoleLeaderboardRows(
  models: ModelSummary[],
  role: ModelRole | 'all' = 'all',
  evaluations: EvaluationSummary[] = [],
  coverage: LeaderboardCoverage = leaderboardCoverage(models, evaluations),
  scoring: LeaderboardScoringOptions = DEFAULT_LEADERBOARD_SCORING,
): ModelLeaderboardRow[] {
  return scoredRoleRows(models, evaluations, coverage, 'all', scoring)
    .filter((row) => role === 'all' || row.model.role === role)
    .map((row, index) => ({ ...row, rank: index + 1 }));
}

export function compareOptionalParameterCount(a?: number, b?: number): number {
  if (a === undefined && b === undefined) return 0;
  if (a === undefined) return 1;
  if (b === undefined) return -1;
  return a - b;
}

function compareModelLeaderboardScores(a: ModelLeaderboardRow, b: ModelLeaderboardRow): number {
  return b.score - a.score ||
    b.pass_rate - a.pass_rate ||
    compareOptionalParameterCount(a.parameter_count, b.parameter_count) ||
    a.model.display_name.localeCompare(b.model.display_name) ||
    a.model.variant_id.localeCompare(b.model.variant_id) ||
    (a.posture ?? '').localeCompare(b.posture ?? '');
}

/** One row per stable variant (and governance posture) with complete evidence in every role the
 *  suite covers, each role weighted equally. A variant that skipped a covered role is compared
 *  only in the roles it ran. Runs under different postures never pool together. */
function overallRows(
  models: ModelSummary[],
  evaluations: EvaluationSummary[],
  coverage: LeaderboardCoverage,
  population: LeaderboardPopulation,
  scoring: LeaderboardScoringOptions = DEFAULT_LEADERBOARD_SCORING,
): ModelOverallLeaderboardRow[] {
  const roleRows = scoredRoleRows(models, evaluations, coverage, population, scoring);
  const byVariantPosture = new Map<string, Map<ModelRole, ModelLeaderboardRow>>();
  for (const row of roleRows) {
    const key = JSON.stringify([row.model.variant_id, row.posture ?? '']);
    const roles = byVariantPosture.get(key) ?? new Map<ModelRole, ModelLeaderboardRow>();
    roles.set(row.model.role, row);
    byVariantPosture.set(key, roles);
  }
  const mean = (values: number[]): number => values.reduce((sum, value) => sum + value, 0) / values.length;
  const rows: ModelOverallLeaderboardRow[] = [];
  for (const roles of byVariantPosture.values()) {
    if (coverage.roles.some((role) => !roles.has(role))) continue;
    const contributors = coverage.roles.map((role) => roles.get(role)!);
    const sources = contributors.flatMap((row) => row.sources);
    const representative = contributors[0]!.model;
    const posture = contributors[0]!.posture;
    const security = contributors.flatMap((row) => row.security !== undefined ? [row.security] : []);
    const throughputs = contributors.map((row) => row.throughput_p50);
    const runDurations: Record<string, number | undefined> = Object.assign({}, ...contributors.map((row) => row.run_durations));
    const meanLatency = mean(contributors.map((row) => row.latency_p50_ms));
    const meanOutputTokens = mean(contributors.map((row) => row.output_tokens));
    const inputTokensList = contributors.map((row) => positive(row.model.input_tokens?.value));
    const meanInputTokens = inputTokensList.every((value) => value !== undefined)
      ? mean(inputTokensList as number[])
      : undefined;
    const overallParamCount = contributors.find((row) => row.parameter_count !== undefined)?.parameter_count;
    const overallArtifactBytes = contributors.find((row) => positive(row.model.artifact_size_bytes) !== undefined)?.model.artifact_size_bytes;
    const costEstimate = estimateModelCost({
      backendProviderClass: representative.backend_provider_class,
      servedModelTag: representative.served_model_tag,
      variantId: representative.variant_id,
      displayName: representative.display_name,
      latencyMs: meanLatency,
      outputTokens: meanOutputTokens,
      inputTokens: meanInputTokens,
      parameterCount: overallParamCount,
      artifactSizeBytes: overallArtifactBytes,
    });
    rows.push({
      rank: 0,
      model: { ...representative, model_digest: sources.every((source) => source.model_digest === representative.model_digest) ? representative.model_digest : undefined },
      posture,
      sources,
      run_durations: runDurations,
      score: mean(contributors.map((row) => row.score)),
      role_scores: Object.fromEntries(contributors.map((row) => [row.model.role, row.score])),
      pass_rate: mean(contributors.map((row) => row.pass_rate)),
      security: security.length > 0 ? mean(security) : undefined,
      latency_p50_ms: meanLatency,
      output_tokens: meanOutputTokens,
      parameter_count: overallParamCount,
      open_weight: contributors[0]!.open_weight,
      cost_per_1k_tasks: costEstimate?.usdPer1kTasks,
      cost_estimate: costEstimate,
      throughput_p50: throughputs.every((value) => value !== undefined) ? mean(throughputs) : undefined,
      run_seconds: sumRunDurations(runDurations),
    });
  }
  return rows.sort(compareModelLeaderboardScores).map((row, index) => ({ ...row, rank: index + 1 }));
}

/** Combined Overall leaderboard: self-hosted and remote-hosted models side by side. */
export function modelCombinedOverallLeaderboardRows(
  models: ModelSummary[],
  evaluations: EvaluationSummary[] = [],
  coverage: LeaderboardCoverage = leaderboardCoverage(models, evaluations),
  scoring: LeaderboardScoringOptions = DEFAULT_LEADERBOARD_SCORING,
): ModelOverallLeaderboardRow[] {
  return overallRows(models, evaluations, coverage, 'all', scoring);
}

/** Self-hosted Overall leaderboard: normalized within the self-hosted population. */
export function modelSelfHostedLeaderboardRows(
  models: ModelSummary[],
  evaluations: EvaluationSummary[] = [],
  coverage: LeaderboardCoverage = leaderboardCoverage(models, evaluations),
  scoring: LeaderboardScoringOptions = DEFAULT_LEADERBOARD_SCORING,
): ModelOverallLeaderboardRow[] {
  return overallRows(models, evaluations, coverage, 'self-hosted', scoring);
}

/** Remote-hosted Overall leaderboard: normalized within the remote-hosted population. */
export function modelRemoteHostedLeaderboardRows(
  models: ModelSummary[],
  evaluations: EvaluationSummary[] = [],
  coverage: LeaderboardCoverage = leaderboardCoverage(models, evaluations),
  scoring: LeaderboardScoringOptions = DEFAULT_LEADERBOARD_SCORING,
): ModelOverallLeaderboardRow[] {
  return overallRows(models, evaluations, coverage, 'remote-hosted', scoring);
}

export interface LeaderboardDimensionOption {
  key: string;
  label: string;
  /** Distinct models with evidence in all three roles plus distinct qualified formations in this
   *  slice, whatever roles its suite covers: the widest slice ranks the most complete entries. */
  fullRoleCount: number;
  /** Distinct role-qualified models plus distinct qualified formations in this slice. */
  qualifiedCount: number;
  /** Distinct published runs in this slice for the active release. */
  runCount: number;
  /** Newest observed_at across runs in this slice. */
  latestObservedAt: string;
}

export type LeaderboardSuiteOption = LeaderboardDimensionOption;

/** Canonical suite identifier for a leaderboard-eligible evaluation run, or undefined for
 *  native governance conformance runs or runs without a suite_id. */
export function evaluationSuiteKey(
  evaluation: Pick<EvaluationSummary, 'suite_id' | 'native_result'>,
): string | undefined {
  if (evaluation.native_result) return undefined;
  const id = evaluation.suite_id?.trim();
  return id || undefined;
}

/** Distinct verified formation stacks with complete leaderboard evidence across the given runs. */
function countQualifiedFormations(runs: EvaluationSummary[]): number {
  const stacks = new Set<string>();
  for (const run of runs) {
    if (
      run.native_result ||
      run.evaluation_unit !== 'system' ||
      run.lifecycle_state !== 'completed' ||
      run.verifier_state !== 'passed' ||
      run.quality_state !== 'exploratory_verified'
    ) {
      continue;
    }
    for (const summary of run.formations ?? []) {
      const terminalCount = TERMINAL_STATUSES.reduce(
        (sum, status) => sum + (summary.terminal_outcomes[status] ?? 0),
        0,
      );
      if (
        summary.assignment_total > 0 &&
        terminalCount === summary.assignment_total &&
        (summary.pass_rate?.denominator ?? 0) > 0 &&
        (summary.latency_p50_ms.value ?? 0) > 0 &&
        (summary.output_tokens.value ?? 0) > 0
      ) {
        stacks.add(JSON.stringify([summary.stack_id, summary.stack_digest, evaluationPostureKey(run) ?? '']));
      }
    }
  }
  return stacks.size;
}

function rankLeaderboardDimensionOptions(
  models: ModelSummary[],
  evaluations: EvaluationSummary[],
  keyOf: (run: EvaluationSummary) => string | undefined,
): LeaderboardDimensionOption[] {
  const byKey = new Map<string, { runs: EvaluationSummary[]; datasets: Set<string>; latestObservedAt: string }>();
  for (const run of evaluations) {
    const key = keyOf(run);
    if (!key) continue;
    const entry = byKey.get(key) ?? { runs: [], datasets: new Set<string>(), latestObservedAt: '' };
    entry.runs.push(run);
    entry.datasets.add(run.dataset_id);
    const observedAt = run.observed_at ?? '';
    if (observedAt.localeCompare(entry.latestObservedAt) > 0) {
      entry.latestObservedAt = observedAt;
    }
    byKey.set(key, entry);
  }

  const options: LeaderboardDimensionOption[] = [];
  for (const [key, entry] of byKey.entries()) {
    const sliceModels = models.filter((model) => entry.datasets.has(model.dataset_id));
    const rolesByVariant = new Map<string, Set<ModelRole>>();
    for (const model of leaderboardEvidence(sliceModels, entry.runs)) {
      rolesByVariant.set(model.variant_id, (rolesByVariant.get(model.variant_id) ?? new Set<ModelRole>()).add(model.role));
    }
    const fullRoleVariants = Array.from(rolesByVariant.values()).filter((roles) => roles.size === MODEL_ROLE_WIRE_ORDER.length).length;
    const qualifiedFormations = countQualifiedFormations(entry.runs);
    options.push({
      key,
      label: key,
      fullRoleCount: fullRoleVariants + qualifiedFormations,
      qualifiedCount: rolesByVariant.size + qualifiedFormations,
      runCount: entry.runs.length,
      latestObservedAt: entry.latestObservedAt,
    });
  }

  return options.sort(
    (a, b) =>
      b.fullRoleCount - a.fullRoleCount ||
      b.qualifiedCount - a.qualifiedCount ||
      b.runCount - a.runCount ||
      b.latestObservedAt.localeCompare(a.latestObservedAt) ||
      a.key.localeCompare(b.key),
  );
}

/** Suites present in the active release's non-native runs, ordered with the common-denominator
 *  leaderboard suite first. Counts distinct models with evidence in all three roles (plus distinct
 *  qualified formations) first so repeated runs of a single model on another suite do not displace
 *  the suite covering the widest set of leaderboard entries; ties break by distinct role-qualified
 *  entries, then total runs, then recency, then suite ID. */
export function leaderboardSuiteOptions(
  models: ModelSummary[],
  evaluations: EvaluationSummary[],
): LeaderboardSuiteOption[] {
  return rankLeaderboardDimensionOptions(models, evaluations, evaluationSuiteKey);
}

/** The common-denominator suite for the Leaderboard in the active release: the most common
 *  non-native suite (by distinct ranked entries, then runs), or undefined when no non-native
 *  evaluation in the release carries a suite_id. */
export function defaultLeaderboardSuite(
  models: ModelSummary[],
  evaluations: EvaluationSummary[],
): string | undefined {
  return leaderboardSuiteOptions(models, evaluations)[0]?.key;
}

/** Restrict Leaderboard models and evaluations to runs of the active common-denominator suite.
 *  When a suite is active, runs from other suites and datasets without a matching suite summary
 *  fail closed and are excluded. */
export function filterLeaderboardBySuite(
  models: ModelSummary[],
  evaluations: EvaluationSummary[],
  suite: string | undefined,
): { models: ModelSummary[]; evaluations: EvaluationSummary[] } {
  if (!suite) {
    return { models, evaluations };
  }
  const matchingEvaluations = evaluations.filter((run) => evaluationSuiteKey(run) === suite);
  const matchingDatasets = new Set(matchingEvaluations.map((run) => run.dataset_id));
  const matchingModels = models.filter((model) => matchingDatasets.has(model.dataset_id));
  return { models: matchingModels, evaluations: matchingEvaluations };
}

/** Sentinel value meaning "include runs from every judge" in the Leaderboard judge filter. */
export const LEADERBOARD_JUDGE_ALL = 'all';

export type LeaderboardJudgeOption = LeaderboardDimensionOption;

/** Canonical judge identifier for an evaluation run, or undefined when the run has no recorded judge. */
export function evaluationJudgeKey(
  evaluation: Pick<EvaluationSummary, 'judge_served_model_tag' | 'judge_variant_id'>,
): string | undefined {
  const tag = evaluation.judge_served_model_tag?.trim();
  if (tag) return tag;
  const variant = evaluation.judge_variant_id?.trim();
  return variant || undefined;
}

/** Available judges for the current release, ordered with the most common leaderboard judge first.
 *  Counts distinct models with evidence in all three roles (plus distinct qualified formations)
 *  first so repeated runs of a single model do not outrank the judge that scored the widest set of
 *  leaderboard entries; ties break by role-qualified entries, then total runs, then recency, then
 *  name. */
export function leaderboardJudgeOptions(
  models: ModelSummary[],
  evaluations: EvaluationSummary[],
): LeaderboardJudgeOption[] {
  return rankLeaderboardDimensionOptions(models, evaluations, evaluationJudgeKey);
}

/** The default judge for the Leaderboard: all judges, so runs from every recorded judge appear
 *  together unless the user narrows to a single judge. */
export function defaultLeaderboardJudge(): string {
  return LEADERBOARD_JUDGE_ALL;
}

/** Restrict Leaderboard models and evaluations to runs scored by the selected judge.
 *  When a specific judge is chosen, runs without that recorded judge fail closed and are excluded. */
export function filterLeaderboardByJudge(
  models: ModelSummary[],
  evaluations: EvaluationSummary[],
  judge: string,
): { models: ModelSummary[]; evaluations: EvaluationSummary[] } {
  if (!judge || judge === LEADERBOARD_JUDGE_ALL) {
    return { models, evaluations };
  }
  const matchingEvaluations = evaluations.filter((run) => evaluationJudgeKey(run) === judge);
  const matchingDatasets = new Set(matchingEvaluations.map((run) => run.dataset_id));
  const matchingModels = models.filter((model) => matchingDatasets.has(model.dataset_id));
  return { models: matchingModels, evaluations: matchingEvaluations };
}

/** Sentinel value meaning "include runs from every governance posture" in the Leaderboard posture filter. */
export const LEADERBOARD_POSTURE_ALL = 'all';

export type LeaderboardPostureOption = LeaderboardDimensionOption;

/** Canonical governance posture for an evaluation run, or undefined when historical records did
 *  not publish governance_posture. Native conformance runs fall back to native_result.active_posture. */
export function evaluationPostureKey(
  evaluation: Pick<EvaluationSummary, 'governance_posture' | 'native_result'> | undefined,
): GovernancePosture | undefined {
  if (!evaluation) return undefined;
  const recorded = evaluation.governance_posture ?? evaluation.native_result?.active_posture;
  if (recorded && (GOVERNANCE_POSTURES as readonly string[]).includes(recorded)) {
    return recorded;
  }
  return undefined;
}

/** Available governance postures for the active release/suite slice, ordered by distinct ranked
 *  entries then runs, formatted with layer descriptions (e.g. "Consensus (L1+L2)"). */
export function leaderboardPostureOptions(
  models: ModelSummary[],
  evaluations: EvaluationSummary[],
): LeaderboardPostureOption[] {
  return rankLeaderboardDimensionOptions(models, evaluations, evaluationPostureKey).map((option) => ({
    ...option,
    label: governancePostureLabel(option.key as GovernancePosture),
  }));
}

/** Default posture filter for the Leaderboard: all postures, so historical and multi-posture runs
 *  appear together without silent pooling while letting the user narrow to a single posture. */
export function defaultLeaderboardPosture(): string {
  return LEADERBOARD_POSTURE_ALL;
}

/** Restrict Leaderboard models and evaluations to runs executed under the selected governance posture.
 *  When a specific posture is chosen, runs without that recorded posture fail closed and are excluded. */
export function filterLeaderboardByPosture(
  models: ModelSummary[],
  evaluations: EvaluationSummary[],
  posture: string,
): { models: ModelSummary[]; evaluations: EvaluationSummary[] } {
  if (!posture || posture === LEADERBOARD_POSTURE_ALL) {
    return { models, evaluations };
  }
  const matchingEvaluations = evaluations.filter((run) => evaluationPostureKey(run) === posture);
  const matchingDatasets = new Set(matchingEvaluations.map((run) => run.dataset_id));
  const matchingModels = models.filter((model) => matchingDatasets.has(model.dataset_id));
  return { models: matchingModels, evaluations: matchingEvaluations };
}
