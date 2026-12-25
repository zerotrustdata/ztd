// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Resolves all currently executing evaluation campaigns across live datasets
// into compact per-campaign state (provider, model, P/A/L role status, and
// assignment progress) for the Evaluation Explorer top bar.

import {
  formatCompactProviderLabel,
  formatProviderClassLabel,
  providerSeriesForClass,
  resolveVariantProviderClass,
  type ProviderSeriesKey,
} from '../content/provider';
import { MODEL_ROLE_WIRE_ORDER } from '../content/roles';
import type {
  AssignmentResult,
  EvaluationSummary,
  LiveEvent,
  ModelRole,
  ModelSummary,
  RunStatus,
} from '../contract/types';
import { modelRecordKey, recordKey, resolveModelSummary } from '../state/store';
import { splitModelName } from '../utils/format';

export const MODEL_ROLE_LETTER: Record<ModelRole, 'P' | 'A' | 'L'> = {
  primary: 'P',
  assistant: 'A',
  lite: 'L',
};

export type RoleIndicatorStatus = 'active' | 'completed' | 'idle' | 'unassigned';

export interface CampaignRoleIndicator {
  role: ModelRole;
  letter: 'P' | 'A' | 'L';
  status: RoleIndicatorStatus;
  variantId?: string;
  displayName?: string;
  providerClass?: string;
  taskId?: string;
  stageLabel?: string;
  activeCount: number;
}

export interface ActiveCampaignSummary {
  datasetId: string;
  runId: string;
  campaignId?: string;
  /** Concise label shown in the top bar tile (short model name or formation stack ID). */
  modelLabel: string;
  /** Full display name / variant ID for tooltips and screen readers. */
  fullModelName: string;
  isFormation: boolean;
  /** Raw backend provider class (or 'multi' for multi-provider formations). */
  providerClass?: string;
  /** Design-system series key for provider swatch tinting. */
  providerSeries?: ProviderSeriesKey;
  /** Succinct provider label shown in the top bar tile. */
  providerLabel?: string;
  /** Full provider detail shown in hover tooltips. */
  providerDetail?: string;
  roles: CampaignRoleIndicator[];
  done: number;
  total: number;
  percent: number;
  hasActiveRole: boolean;
  activeTaskId?: string;
  startedAt?: string;
}

const TERMINAL_RUN_STATUSES: ReadonlySet<RunStatus> = new Set<RunStatus>([
  'completed',
  'verified',
  'verify_failed',
  'cancelled',
  'interrupted',
  'in_progress',
  'unavailable',
  'unsupported',
  'invalid_evidence',
  'unspecified',
]);

const TERMINAL_EVENT_KINDS: ReadonlySet<LiveEvent['kind']> = new Set<LiveEvent['kind']>([
  'assignment_completed',
  'assignment_failed',
]);

const TERMINAL_RUN_EVENT_KINDS: ReadonlySet<LiveEvent['kind']> = new Set<LiveEvent['kind']>([
  'evaluation_completed',
  'evaluation_failed',
  'evaluation_stopped',
]);

const ACTIVE_ASSIGNMENT_EVENT_KINDS: ReadonlySet<LiveEvent['kind']> = new Set<LiveEvent['kind']>([
  'assignment_started',
  'agent_activity',
  'judge_started',
  'judge_completed',
  'deterministic_grading_completed',
]);

function compareEventsChronological(left: LiveEvent, right: LiveEvent): number {
  if (left.feed_sequence !== undefined && right.feed_sequence !== undefined && left.feed_sequence !== right.feed_sequence) {
    return left.feed_sequence - right.feed_sequence;
  }
  return left.observed_at.localeCompare(right.observed_at) || left.event_id.localeCompare(right.event_id);
}

function lastMatchingEvent(events: readonly LiveEvent[], predicate: (event: LiveEvent) => boolean): LiveEvent | undefined {
  for (let index = events.length - 1; index >= 0; index -= 1) {
    const event = events[index];
    if (event && predicate(event)) return event;
  }
  return undefined;
}

function isAssignmentTerminalEvent(event: LiveEvent): boolean {
  return (
    TERMINAL_EVENT_KINDS.has(event.kind) ||
    event.lifecycle_status === 'completed' ||
    event.lifecycle_status === 'failed' ||
    event.lifecycle_status === 'stopped'
  );
}

function isAssignmentActiveEvent(event: LiveEvent): boolean {
  if (ACTIVE_ASSIGNMENT_EVENT_KINDS.has(event.kind)) return true;
  if ((event.kind === 'stage_updated' || event.kind === 'metric_updated') && event.lifecycle_status === 'running') {
    return true;
  }
  return false;
}

interface InFlightAssignment {
  assignmentId: string;
  role?: ModelRole;
  variantId?: string;
  taskId?: string;
  stageLabel?: string;
  observedAt: string;
}

function collectInFlightAssignments(
  datasetId: string,
  runEvents: readonly LiveEvent[],
  assignments: ReadonlyMap<string, AssignmentResult>,
): InFlightAssignment[] {
  const byAssignment = new Map<string, LiveEvent[]>();
  for (const event of runEvents) {
    if (!event.assignment_id) continue;
    const list = byAssignment.get(event.assignment_id);
    if (list) list.push(event);
    else byAssignment.set(event.assignment_id, [event]);
  }

  const inFlight: InFlightAssignment[] = [];
  for (const [assignmentId, history] of byAssignment) {
    const stored = assignments.get(recordKey(datasetId, assignmentId));
    if (stored && stored.terminal_status !== 'running' && stored.terminal_status !== 'queued') {
      continue;
    }
    if (history.some(isAssignmentTerminalEvent)) continue;
    if (!history.some(isAssignmentActiveEvent)) continue;

    const latest = history[history.length - 1]!;
    inFlight.push({
      assignmentId,
      role: lastMatchingEvent(history, (event) => event.role !== undefined)?.role,
      variantId: lastMatchingEvent(history, (event) => event.variant_id !== undefined)?.variant_id,
      taskId: lastMatchingEvent(history, (event) => event.task_id !== undefined)?.task_id,
      stageLabel: lastMatchingEvent(history, (event) => event.stage_label !== undefined)?.stage_label,
      observedAt: latest.observed_at,
    });
  }

  return inFlight.sort((a, b) => b.observedAt.localeCompare(a.observedAt) || a.assignmentId.localeCompare(b.assignmentId));
}

function hasTerminalRunEventAfter(runEvents: readonly LiveEvent[], sinceObservedAt?: string): boolean {
  const latestTerminal = lastMatchingEvent(runEvents, (event) => TERMINAL_RUN_EVENT_KINDS.has(event.kind));
  if (!latestTerminal) return false;
  if (!sinceObservedAt) return true;
  return latestTerminal.observed_at.localeCompare(sinceObservedAt) >= 0;
}

/** True when a campaign run is actively executing right now. */
export function isCampaignRunning(
  run: EvaluationSummary,
  runEvents: readonly LiveEvent[],
  assignments: ReadonlyMap<string, AssignmentResult>,
): boolean {
  // Native platform evaluations have no P/A/L model roles.
  if (run.native_result !== undefined || run.arm === 'platform') return false;

  const status = run.run_status;
  if (status && status !== 'unknown') {
    if (status === 'running') return true;
    if (status === 'scheduled' || status === 'initialized') {
      return collectInFlightAssignments(run.dataset_id, runEvents, assignments).length > 0;
    }
    if (TERMINAL_RUN_STATUSES.has(status)) return false;
  }

  if (hasTerminalRunEventAfter(runEvents, run.observed_at)) return false;
  if (run.lifecycle_state === 'running') return true;
  if (run.lifecycle_state === 'queued') {
    return collectInFlightAssignments(run.dataset_id, runEvents, assignments).length > 0;
  }
  return false;
}

function runKey(datasetId: string, runId: string): string {
  return `${datasetId}\u0000${runId}`;
}

function indexRunEvents(
  events: readonly LiveEvent[],
  assignmentEvents: ReadonlyMap<string, LiveEvent[]>,
): Map<string, LiveEvent[]> {
  const byRun = new Map<string, Map<string, LiveEvent>>();
  const add = (event: LiveEvent) => {
    const key = runKey(event.dataset_id, event.run_id);
    let bucket = byRun.get(key);
    if (!bucket) {
      bucket = new Map();
      byRun.set(key, bucket);
    }
    if (!bucket.has(event.event_id)) {
      bucket.set(event.event_id, event);
    }
  };
  for (const history of assignmentEvents.values()) {
    for (const event of history) add(event);
  }
  for (const event of events) add(event);

  const sorted = new Map<string, LiveEvent[]>();
  for (const [key, bucket] of byRun) {
    sorted.set(key, Array.from(bucket.values()).sort(compareEventsChronological));
  }
  return sorted;
}

function datasetModelsByRole(
  models: ReadonlyMap<string, ModelSummary>,
  datasetId: string,
): Map<ModelRole, ModelSummary[]> {
  const byRole = new Map<ModelRole, ModelSummary[]>();
  for (const model of models.values()) {
    if (model.dataset_id !== datasetId) continue;
    const list = byRole.get(model.role);
    if (list) list.push(model);
    else byRole.set(model.role, [model]);
  }
  return byRole;
}

function resolveModelDisplayName(
  models: ReadonlyMap<string, ModelSummary>,
  datasetId: string,
  variantId: string | undefined,
  role?: ModelRole,
): string | undefined {
  if (!variantId) return undefined;
  if (role) {
    const exact = models.get(modelRecordKey(datasetId, variantId, role));
    if (exact?.display_name) return exact.display_name;
    if (exact?.served_model_tag) return exact.served_model_tag;
  }
  const inDataset = resolveModelSummary(models as Map<string, ModelSummary>, datasetId, variantId);
  if (inDataset?.display_name) return inDataset.display_name;
  if (inDataset?.served_model_tag) return inDataset.served_model_tag;
  for (const candidate of models.values()) {
    if (candidate.variant_id === variantId) {
      return candidate.display_name || candidate.served_model_tag || variantId;
    }
  }
  return variantId;
}

function computeProgress(
  run: EvaluationSummary | undefined,
  runEvents: readonly LiveEvent[],
): { done: number; total: number; percent: number } {
  const outcomesTotal = run?.terminal_outcomes
    ? Object.values(run.terminal_outcomes).reduce((sum, count) => sum + (count ?? 0), 0)
    : 0;
  const summaryDone = run ? Math.max(run.assignment_completed + run.assignment_failed, outcomesTotal) : 0;
  const summaryTotal = run?.assignment_total ?? 0;

  let terminalEventDone = 0;
  let eventTotal = 0;
  let latestEventDone = 0;
  for (const event of runEvents) {
    if (event.total > eventTotal) eventTotal = event.total;
    if (event.total > 0) latestEventDone = event.completed;
    if (TERMINAL_EVENT_KINDS.has(event.kind) && event.completed > terminalEventDone) {
      terminalEventDone = event.completed;
    }
  }

  const rawDone = run ? Math.max(summaryDone, terminalEventDone) : Math.max(terminalEventDone, latestEventDone);
  const total = Math.max(summaryTotal, eventTotal, rawDone);
  const done = Math.min(rawDone, total);
  const percent = total > 0 ? Math.min(100, Math.round((done / total) * 100)) : 0;
  return { done, total, percent };
}

function buildActiveCampaign(
  datasetId: string,
  runId: string,
  run: EvaluationSummary | undefined,
  runEvents: readonly LiveEvent[],
  models: ReadonlyMap<string, ModelSummary>,
  assignments: ReadonlyMap<string, AssignmentResult>,
): ActiveCampaignSummary {
  const inFlight = collectInFlightAssignments(datasetId, runEvents, assignments);
  const mapping = run?.model_role_mapping ?? {};
  const formationMapping = run?.formations?.[0]?.model_role_mapping;
  const roleSummaries = datasetModelsByRole(models, datasetId);

  const inFlightByRole = new Map<ModelRole, InFlightAssignment[]>();
  for (const active of inFlight) {
    const role = active.role;
    if (!role) continue;
    const list = inFlightByRole.get(role);
    if (list) list.push(active);
    else inFlightByRole.set(role, [active]);
  }

  const seenEventByRole = new Map<ModelRole, LiveEvent>();
  for (const event of runEvents) {
    if (event.role) seenEventByRole.set(event.role, event);
  }

  const roles: CampaignRoleIndicator[] = MODEL_ROLE_WIRE_ORDER.map((role) => {
    const activeEntries = inFlightByRole.get(role) ?? [];
    const latestActive = activeEntries[0];
    const roleEvent = seenEventByRole.get(role);
    const datasetRoleModels = roleSummaries.get(role) ?? [];

    const variantId =
      mapping[role] ??
      formationMapping?.[role] ??
      latestActive?.variantId ??
      datasetRoleModels[0]?.variant_id ??
      roleEvent?.variant_id;

    const exactSummary = variantId
      ? models.get(modelRecordKey(datasetId, variantId, role))
      : datasetRoleModels[0];

    const displayName = resolveModelDisplayName(models, datasetId, variantId, role);
    const providerClass = resolveVariantProviderClass(models, datasetId, variantId, role);

    let status: RoleIndicatorStatus = 'unassigned';
    if (activeEntries.length > 0) {
      status = 'active';
    } else if (
      exactSummary &&
      !exactSummary.inventory_only &&
      exactSummary.evaluation_coverage >= 1
    ) {
      status = 'completed';
    } else if (
      mapping[role] !== undefined ||
      formationMapping?.[role] !== undefined ||
      datasetRoleModels.length > 0 ||
      roleEvent !== undefined
    ) {
      status = 'idle';
    }

    return {
      role,
      letter: MODEL_ROLE_LETTER[role],
      status,
      variantId,
      displayName,
      providerClass,
      taskId: latestActive?.taskId,
      stageLabel: latestActive?.stageLabel,
      activeCount: activeEntries.length,
    };
  });

  const distinctVariants = new Set<string>();
  const distinctProviders = new Set<string>();
  for (const indicator of roles) {
    if (indicator.variantId) distinctVariants.add(indicator.variantId);
    if (indicator.providerClass) distinctProviders.add(indicator.providerClass);
  }
  const latestInFlight = inFlight[0];
  if (distinctVariants.size === 0 && latestInFlight?.variantId) {
    distinctVariants.add(latestInFlight.variantId);
    const inferredProvider = resolveVariantProviderClass(models, datasetId, latestInFlight.variantId, latestInFlight.role);
    if (inferredProvider) distinctProviders.add(inferredProvider);
  }

  const isFormation =
    run?.evaluation_unit === 'system' ||
    distinctVariants.size > 1 ||
    (run?.formations !== undefined && run.formations.length > 0 && distinctVariants.size !== 1);

  let fullModelName: string;
  if (isFormation) {
    fullModelName =
      run?.stack_id ??
      run?.formations?.[0]?.stack_id ??
      run?.campaign_id ??
      latestInFlight?.variantId ??
      runId;
  } else {
    const primaryRole = roles.find((item) => item.role === 'primary' && item.variantId)
      ?? roles.find((item) => item.variantId);
    const singleVariant = primaryRole?.variantId ?? latestInFlight?.variantId;
    fullModelName =
      primaryRole?.displayName ??
      resolveModelDisplayName(models, datasetId, singleVariant, primaryRole?.role) ??
      run?.campaign_id ??
      runId;
  }
  const modelLabel = splitModelName(fullModelName).label;

  let providerClass: string | undefined;
  let providerDetail: string | undefined;
  if (distinctProviders.size === 1) {
    providerClass = Array.from(distinctProviders)[0];
    providerDetail = formatProviderClassLabel(providerClass);
  } else if (distinctProviders.size > 1) {
    providerClass = 'multi';
    providerDetail = `Multi-provider (${Array.from(distinctProviders).sort().map(formatCompactProviderLabel).join(', ')})`;
  }

  const providerSeries = providerSeriesForClass(providerClass);
  const providerLabel = providerClass ? formatCompactProviderLabel(providerClass) : undefined;
  const progress = computeProgress(run, runEvents);
  const activeRole = roles.find((item) => item.status === 'active');

  return {
    datasetId,
    runId,
    campaignId: run?.campaign_id,
    modelLabel,
    fullModelName,
    isFormation,
    providerClass,
    providerSeries,
    providerLabel,
    providerDetail,
    roles,
    done: progress.done,
    total: progress.total,
    percent: progress.percent,
    hasActiveRole: activeRole !== undefined,
    activeTaskId: activeRole?.taskId ?? latestInFlight?.taskId,
    startedAt: run?.started_at ?? runEvents[0]?.observed_at,
  };
}

function compareActiveCampaigns(a: ActiveCampaignSummary, b: ActiveCampaignSummary): number {
  const providerA = a.providerLabel?.toLowerCase() ?? '\uffff';
  const providerB = b.providerLabel?.toLowerCase() ?? '\uffff';
  return (
    providerA.localeCompare(providerB) ||
    a.modelLabel.localeCompare(b.modelLabel, undefined, { sensitivity: 'base' }) ||
    (a.startedAt ?? '').localeCompare(b.startedAt ?? '') ||
    a.runId.localeCompare(b.runId) ||
    a.datasetId.localeCompare(b.datasetId)
  );
}

/** Resolves every currently running evaluation campaign across all live datasets,
 *  ordered stably by provider then model so concurrent tiles never jump during streaming. */
export function resolveActiveCampaigns(
  evaluations: ReadonlyMap<string, EvaluationSummary>,
  models: ReadonlyMap<string, ModelSummary>,
  events: readonly LiveEvent[],
  assignmentEvents: ReadonlyMap<string, LiveEvent[]>,
  assignments: ReadonlyMap<string, AssignmentResult>,
): ActiveCampaignSummary[] {
  const eventsByRun = indexRunEvents(events, assignmentEvents);
  const seenRuns = new Set<string>();
  const active: ActiveCampaignSummary[] = [];

  for (const run of evaluations.values()) {
    const key = runKey(run.dataset_id, run.run_id);
    seenRuns.add(key);
    const runEvents = eventsByRun.get(key) ?? [];
    if (!isCampaignRunning(run, runEvents, assignments)) continue;
    active.push(buildActiveCampaign(run.dataset_id, run.run_id, run, runEvents, models, assignments));
  }

  // Synthesize an entry for an active SSE run whose evaluation_summary has not landed yet.
  for (const [key, runEvents] of eventsByRun) {
    if (seenRuns.has(key) || runEvents.length === 0) continue;
    if (hasTerminalRunEventAfter(runEvents)) continue;
    const sample = runEvents[0]!;
    if (collectInFlightAssignments(sample.dataset_id, runEvents, assignments).length === 0) continue;
    active.push(buildActiveCampaign(sample.dataset_id, sample.run_id, undefined, runEvents, models, assignments));
  }

  return active.sort(compareActiveCampaigns);
}

/** Structural equality helper so useStoreState only re-renders when displayed campaign state changes. */
export function activeCampaignsEqual(a: ActiveCampaignSummary[], b: ActiveCampaignSummary[]): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i += 1) {
    const left = a[i]!;
    const right = b[i]!;
    if (
      left.datasetId !== right.datasetId ||
      left.runId !== right.runId ||
      left.modelLabel !== right.modelLabel ||
      left.fullModelName !== right.fullModelName ||
      left.isFormation !== right.isFormation ||
      left.providerClass !== right.providerClass ||
      left.providerLabel !== right.providerLabel ||
      left.done !== right.done ||
      left.total !== right.total ||
      left.percent !== right.percent ||
      left.hasActiveRole !== right.hasActiveRole ||
      left.activeTaskId !== right.activeTaskId ||
      left.roles.length !== right.roles.length
    ) {
      return false;
    }
    for (let r = 0; r < left.roles.length; r += 1) {
      const lr = left.roles[r]!;
      const rr = right.roles[r]!;
      if (
        lr.role !== rr.role ||
        lr.status !== rr.status ||
        lr.variantId !== rr.variantId ||
        lr.displayName !== rr.displayName ||
        lr.taskId !== rr.taskId ||
        lr.activeCount !== rr.activeCount
      ) {
        return false;
      }
    }
  }
  return true;
}
