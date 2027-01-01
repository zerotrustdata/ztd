// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Maps Go campaign publication envelopes (Phase 8) into explorer view records
// for assignment results and live events. evaluation_summary, catalog, model,
// and methodology snapshots are published only by the Go projector.

import {
  PUBLIC_UNAVAILABLE_REASONS,
  VIEW_SCHEMA_VERSION,
  type AssignmentEscalationRecord,
  type AssignmentResult,
  type BenchmarkObservations,
  type EscalationReason,
  type EvaluationUnit,
  type LifecycleStatus,
  type LiveEvent,
  type LiveEventKind,
  type MetricValue,
  type ModelRole,
  type NativeResultStatus,
  type PublicActivityFamily,
  type PublicGovernedActionActivityRecord,
  type PublicModelActivityRecord,
  type PublicGradeExplanationCode as PublicGradeExplanationCodeView,
  type PublicHintArgumentSource,
  type PublicPolicyDecisionActivityRecord,
  type PublicPromptHint,
  type PublicToolCallActivityRecord,
  type PublicToolDecisionActivityRecord,
  type PublicToolOutcome,
  type PublicTrajectoryOutcome,
  type PublicTrajectoryPolicy,
  type PublicUnavailableReason,
  type QualityState,
  type ScenarioCategory,
  type SnapshotRecord,
  type FeedTaskResult,
  type TerminalStatus,
  type ToolScoreDimension,
  type VerifierState,
} from '../contract/types';
import {
  normalizeActivityFamily,
  wireUnavailableReasonToView,
  type WireActivityFamily,
  type WireUnavailableReason,
} from '../contract/activity-family';
import {
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_VALUES,
  EVALUATION_VERDICT_STATUS_VALUES,
} from '../contract/proto-enums.generated';
import type {
  EvaluationAssignmentLifecycleStatus,
  EvaluationGradingMethod,
  EvaluationHintArgumentSource,
  EvaluationLane,
  EvaluationLoadState,
  EvaluationPolicyDecisionOutcome,
  EvaluationScenarioCategory,
  EvaluationTrajectoryOutcome,
  EvaluationTrajectoryPolicy,
  EvaluationUsageAvailability,
  EvaluationVerdictStatus,
  InferenceEscalationReason,
  ModelCampaignRole,
  PublicEvidenceSource,
  PublicFinishState,
  PublicGradeExplanationCode,
  PublicReceiptStatus,
  PublicToolScoreDimension,
} from '../contract/proto-enums.generated';
import {
  assertEnum,
  decodeCampaignProjectionEnvelope,
  type CampaignProjectionEnvelope,
  mapCampaignRelease,
  type CampaignLifecycleEnvelope,
  type CampaignResultEnvelope,
  type WireActivitySummary,
  type WireBenchmarkGradeSummary,
  type WireBenchmarkObservations,
  type WireEscalationRecord,
  type WireEvidenceBinding,
  type WireGovernedActionActivityRecord,
  type WireMetric,
  type WireModelActivityRecord,
  type WirePolicyDecisionActivityRecord,
  type WirePromptHint,
  type WireResourceSummary,
  type WireScenarioCriterion,
  type WireScenarioSummary,
  type WireScore,
  type WireSemanticGradeSummary,
  type WireToolCallActivityRecord,
  type WireToolDecisionActivityRecord,
  type WireVerificationMetadata,
} from '../contract/campaign-wire';
import { ValidationError } from '../contract/validators';

export const CAMPAIGN_SOURCE_REVISION = 'ztd-eval-campaign';

export { isCampaignProjectionEnvelope } from '../contract/campaign-wire';

export interface CampaignAdaptContext {
  assignmentMeta: Map<string, AssignmentMeta>;
  runTotals: Map<string, RunProgress>;
  scheduledAssignments: Map<string, Set<string>>;
  terminalAssignments: Map<string, Set<string>>;
}

interface AssignmentMeta {
  repetition: number;
  scenarioId: string;
  scenarioCategory?: ScenarioCategory;
  variantId?: string;
  role?: ModelRole;
  evaluationUnit?: EvaluationUnit;
  stackId?: string;
}

interface RunProgress {
  /** Distinct assignments observed in queued lifecycle projections. */
  scheduled: number;
  /** Full campaign matrix size once known from queued lifecycle or catalog snapshots. */
  matrixTotal: number;
  /** Assignments with a terminal public result projection. */
  terminal: number;
  /** Terminal assignments with a passing verdict. */
  passed: number;
  /** Terminal assignments with a failing verdict or provider failure. */
  failed: number;
}

export function createCampaignAdaptContext(): CampaignAdaptContext {
  return {
    assignmentMeta: new Map(),
    runTotals: new Map(),
    scheduledAssignments: new Map(),
    terminalAssignments: new Map(),
  };
}

export function cloneCampaignAdaptContext(context: CampaignAdaptContext): CampaignAdaptContext {
  return {
    assignmentMeta: new Map(Array.from(context.assignmentMeta, ([key, value]) => [key, { ...value }])),
    runTotals: new Map(Array.from(context.runTotals, ([key, value]) => [key, { ...value }])),
    scheduledAssignments: new Map(Array.from(context.scheduledAssignments, ([key, value]) => [key, new Set(value)])),
    terminalAssignments: new Map(Array.from(context.terminalAssignments, ([key, value]) => [key, new Set(value)])),
  };
}

type ContextUndo = () => void;
const contextUndoLogs = new WeakMap<CampaignAdaptContext, ContextUndo[]>();

/** Begin a proportional-to-this-record rollback log for adapter mutations. */
export function beginCampaignAdaptContextTransaction(context: CampaignAdaptContext): {
  commit: () => void;
  rollback: () => void;
} {
  if (contextUndoLogs.has(context)) throw new Error('campaign context transaction already active');
  const undo: ContextUndo[] = [];
  contextUndoLogs.set(context, undo);
  const finish = () => contextUndoLogs.delete(context);
  return {
    commit: finish,
    rollback: () => {
      for (let index = undo.length - 1; index >= 0; index--) undo[index]?.();
      finish();
    },
  };
}

function logUndo(context: CampaignAdaptContext, undo: ContextUndo): void {
  contextUndoLogs.get(context)?.push(undo);
}

function ensureRunProgress(context: CampaignAdaptContext, runId: string): RunProgress {
  const existing = context.runTotals.get(runId);
  if (existing) return existing;
  const progress: RunProgress = { scheduled: 0, matrixTotal: 0, terminal: 0, passed: 0, failed: 0 };
  context.runTotals.set(runId, progress);
  logUndo(context, () => context.runTotals.delete(runId));
  return progress;
}

function trackScheduledAssignment(context: CampaignAdaptContext, runId: string, assignmentId: string): RunProgress {
  let seen = context.scheduledAssignments.get(runId);
  if (!seen) {
    seen = new Set();
    context.scheduledAssignments.set(runId, seen);
    logUndo(context, () => context.scheduledAssignments.delete(runId));
  }
  const wasScheduled = seen.has(assignmentId);
  if (!wasScheduled) {
    seen.add(assignmentId);
    logUndo(context, () => seen?.delete(assignmentId));
  }
  const progress = ensureRunProgress(context, runId);
  const previousScheduled = progress.scheduled;
  progress.scheduled = seen.size;
  if (previousScheduled !== progress.scheduled) logUndo(context, () => { progress.scheduled = previousScheduled; });
  return progress;
}

function recordMatrixTotal(context: CampaignAdaptContext, runId: string, candidate: number): RunProgress {
  const progress = ensureRunProgress(context, runId);
  if (candidate > progress.matrixTotal) {
    const previous = progress.matrixTotal;
    progress.matrixTotal = candidate;
    logUndo(context, () => { progress.matrixTotal = previous; });
  }
  return progress;
}

/** Records the authoritative campaign matrix size from a published catalog snapshot. */
export function recordCampaignMatrixTotal(context: CampaignAdaptContext, runId: string, assignmentCount: number): void {
  if (assignmentCount > 0) {
    recordMatrixTotal(context, runId, assignmentCount);
  }
}

export function campaignRunIdFromDatasetId(datasetId: string): string | undefined {
  const prefix = 'ds-live-';
  return datasetId.startsWith(prefix) ? datasetId.slice(prefix.length) : undefined;
}

function markTerminalAssignment(
  context: CampaignAdaptContext,
  runId: string,
  assignmentId: string,
  terminalStatus: TerminalStatus,
): { progress: RunProgress; isNew: boolean } {
  const progress = ensureRunProgress(context, runId);
  let seen = context.terminalAssignments.get(runId);
  if (!seen) {
    seen = new Set();
    context.terminalAssignments.set(runId, seen);
    logUndo(context, () => context.terminalAssignments.delete(runId));
  }
  if (seen.has(assignmentId)) {
    return { progress, isNew: false };
  }
  seen.add(assignmentId);
  logUndo(context, () => seen?.delete(assignmentId));
  const previousTerminal = progress.terminal;
  const previousPassed = progress.passed;
  const previousFailed = progress.failed;
  progress.terminal += 1;
  if (terminalStatus === 'completed') {
    progress.passed += 1;
  } else {
    progress.failed += 1;
  }
  logUndo(context, () => {
    progress.terminal = previousTerminal;
    progress.passed = previousPassed;
    progress.failed = previousFailed;
  });
  return { progress, isNew: true };
}

/**
 * Live-event progress: terminal assignments finished vs the full campaign matrix size.
 * A restore/catch-up publishes already-terminal assignments before the queued records and
 * catalog snapshot of the remainder, so the scheduled or matrix count seen so far can lag
 * the terminal count; the total is floored at terminal to keep completed <= total.
 */
export function campaignProgressCounts(progress: RunProgress): { completed: number; total: number } {
  const known =
    progress.matrixTotal > 0
      ? progress.matrixTotal
      : progress.scheduled > 0
        ? progress.scheduled
        : progress.terminal;
  return { completed: progress.terminal, total: Math.max(known, progress.terminal) };
}

/** Point-in-time progress stamped onto a live event. */
export function liveEventProgressCounts(
  progress: RunProgress,
  eventKind?: LiveEventKind,
): { completed: number; total: number } {
  const { completed: terminal, total } = campaignProgressCounts(progress);
  if (eventKind === 'assignment_started') {
    // A running assignment is the next unit of work after finished terminals.
    const eventTotal = total > 0 ? total : terminal + 1;
    return { completed: Math.min(terminal + 1, eventTotal), total: eventTotal };
  }
  return { completed: terminal, total };
}

export function campaignDatasetId(runId: string): string {
  return `ds-live-${runId}`;
}

/**
 * Maps one task-index result to its assignment identity and outcome. The wire enums are
 * checked first so an unknown value throws a ValidationError naming its field.
 */
export function taskResultView(result: FeedTaskResult): {
  dataset_id: string;
  run_id: string;
  assignment_id: string;
  terminal_status: TerminalStatus;
  verification_disposition: VerifierState;
} {
  assertEnum(result.lifecycle_status, EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_VALUES, 'lifecycle_status');
  assertEnum(result.summary_status, EVALUATION_VERDICT_STATUS_VALUES, 'summary_status');
  return {
    dataset_id: campaignDatasetId(result.run_id),
    run_id: result.run_id,
    assignment_id: result.assignment_id,
    terminal_status: mapTerminalStatus(result.lifecycle_status, result.summary_status),
    verification_disposition: mapVerificationDisposition(result.verification_status),
  };
}

export function adaptCampaignProjectionEnvelope(
  envelope: unknown,
  context: CampaignAdaptContext,
): Array<SnapshotRecord | LiveEvent> {
  const decoded = decodeCampaignProjectionEnvelope(envelope);
  return adaptDecodedCampaignProjectionEnvelope(decoded, context);
}

export function adaptDecodedCampaignProjectionEnvelope(
  decoded: CampaignProjectionEnvelope,
  context: CampaignAdaptContext,
): Array<SnapshotRecord | LiveEvent> {
  switch (decoded.message_type) {
    case 'PublicAssignmentLifecycleRecord':
      return adaptLifecycleRecord(decoded, context);
    case 'PublicAssignmentResultProjection':
      return adaptResultProjection(decoded, context);
  }
}

function adaptLifecycleRecord(
  envelope: CampaignLifecycleEnvelope,
  context: CampaignAdaptContext,
): Array<SnapshotRecord | LiveEvent> {
  const record = envelope.record;
  const { run_id: runId, assignment_id: assignmentId } = record;
  const datasetId = campaignDatasetId(runId);
  const observedAt = new Date(record.observed_at).toISOString();
  const lifecycle = mapLifecycleStatus(record.lifecycle_status);
  const scenarioCategory = mapScenarioCategory(record.scenario_category);
  const role = mapModelRole(record.designated_role);
  const evaluationUnit = mapEvaluationUnit(record.lane);
  const repetition = record.repetition ?? 1;

  const key = metaKey(runId, assignmentId);
  const previousMeta = context.assignmentMeta.get(key);
  context.assignmentMeta.set(key, {
    repetition,
    scenarioId: record.scenario_id,
    scenarioCategory,
    variantId: record.variant_id,
    role,
    evaluationUnit,
    stackId: record.stack_id,
  });
  logUndo(context, () => {
    if (previousMeta === undefined) context.assignmentMeta.delete(key);
    else context.assignmentMeta.set(key, previousMeta);
  });

  const records: Array<SnapshotRecord | LiveEvent> = [];
  let progress = ensureRunProgress(context, runId);
  if (lifecycle === 'queued') {
    progress = trackScheduledAssignment(context, runId, assignmentId);
    recordMatrixTotal(context, runId, progress.scheduled);
  }

  const eventKind = lifecycleEventKind(lifecycle);
  const terminal = LIFECYCLE_TO_TERMINAL[record.lifecycle_status];
  const terminalStatus = terminal === 'by_verdict' || terminal === 'non_terminal' ? undefined : terminal;
  const { completed, total } = liveEventProgressCounts(progress, eventKind);
  if (eventKind) {
    records.push({
      schema_version: VIEW_SCHEMA_VERSION,
      kind: eventKind,
      dataset_id: datasetId,
      quality_state: lifecycleQualityState(lifecycle),
      observed_at: observedAt,
      source_revision_label: CAMPAIGN_SOURCE_REVISION,
      ...mapCampaignRelease(record),
      event_id: envelope.idempotency_key,
      run_id: runId,
      assignment_id: assignmentId,
      task_id: record.scenario_id,
      variant_id: record.variant_id,
      role,
      lifecycle_status: lifecycle,
      ...(terminalStatus ? { terminal_status: terminalStatus } : {}),
      completed,
      total,
      stage_label: buildStageLabel(lifecycle, scenarioCategory, record.scenario_id),
    });
  }

  return records;
}

function adaptResultProjection(
  envelope: CampaignResultEnvelope,
  context: CampaignAdaptContext,
): Array<SnapshotRecord | LiveEvent> {
  const record = envelope.record;
  const { run_id: runId, assignment_id: assignmentId } = record;
  const datasetId = campaignDatasetId(runId);
  const observedAt = new Date(record.completed_at).toISOString();
  const meta = context.assignmentMeta.get(metaKey(runId, assignmentId));
  const scenarioId = meta?.scenarioId ?? record.scenario_id;
  const lifecycle = mapLifecycleStatus(record.lifecycle_status);
  const terminalStatus = mapTerminalStatus(record.lifecycle_status, record.summary_status);
  const qualityState: QualityState = terminalStatus === 'completed' ? 'live_in_progress' : 'terminal_failed';
  const variantId = record.variant_id ?? meta?.variantId ?? 'unknown';
  const role = meta?.role ?? mapModelRole(record.designated_role) ?? 'primary';

  const { progress } = markTerminalAssignment(context, runId, assignmentId, terminalStatus);
  const { completed, total } = campaignProgressCounts(progress);

  const assignment: AssignmentResult = {
    schema_version: VIEW_SCHEMA_VERSION,
    kind: 'assignment_result',
    dataset_id: datasetId,
    quality_state: qualityState,
    observed_at: observedAt,
    source_revision_label: CAMPAIGN_SOURCE_REVISION,
    ...mapCampaignRelease(record),
    assignment_id: assignmentId,
    run_id: runId,
    scenario_id: scenarioId,
    task_id: scenarioId,
    variant_id: variantId,
    role,
    repetition: meta?.repetition ?? 1,
    scenario_category: meta?.scenarioCategory ?? mapScenarioCategory(record.scenario_category),
    evaluation_unit: meta?.evaluationUnit ?? mapEvaluationUnit(record.lane),
    stack_id: meta?.stackId,
    scenario_summary: mapScenarioSummary(record.scenario_summary),
    semantic_grade_summaries: mapSemanticGradeSummaries(record.semantic_grade_summaries),
    activity_summary: mapActivitySummary(record.activity_summary),
    evidence_bindings: mapEvidenceBindings(record.evidence_bindings),
    terminal_status: terminalStatus,
    metric_values: mapDecomposedScores(record.decomposed_scores, terminalStatus),
    missingness_reason: unavailableMetricReason(record.unavailable_metric_reasons),
    benchmark_observations: mapBenchmarkObservations(record.benchmark_observations),
    stage_summary: [],
    resource_summary: mapResourceSummary(record.resource_summary),
    verification_disposition: mapVerificationDisposition(record.verification_status),
    verification_metadata: mapVerificationMetadata(record.verification_metadata),
    model_response: record.model_response,
    failure_output: record.failure_output,
    role_transcripts: record.role_transcripts,
    ...(record.trajectory_outcome !== undefined ? { trajectory_outcome: mapTrajectoryOutcome(record.trajectory_outcome) } : {}),
    ...(record.guided_retry_count !== undefined ? { guided_retry_count: record.guided_retry_count } : {}),
    ...(record.failure_reason !== undefined ? { failure_reason: record.failure_reason } : {}),
    ...(record.tools_declared !== undefined ? { tools_declared: record.tools_declared } : {}),
    ...(record.escalations && record.escalations.length > 0 ? { escalations: mapWireEscalations(record.escalations) } : {}),
  };

  const records: Array<SnapshotRecord | LiveEvent> = [assignment];

  const eventKind: LiveEventKind = terminalStatus === 'completed' ? 'assignment_completed' : 'assignment_failed';
  records.push({
    schema_version: VIEW_SCHEMA_VERSION,
    kind: eventKind,
    dataset_id: datasetId,
    quality_state: qualityState,
    observed_at: observedAt,
    source_revision_label: CAMPAIGN_SOURCE_REVISION,
    ...mapCampaignRelease(record),
    event_id: `${envelope.idempotency_key}:event`,
    run_id: runId,
    assignment_id: assignmentId,
    task_id: assignment.task_id,
    variant_id: assignment.variant_id,
    role: assignment.role,
    lifecycle_status: lifecycle === 'completed' ? 'completed' : 'failed',
    terminal_status: terminalStatus,
    completed,
    total,
    stage_label: buildStageLabel(lifecycle, assignment.scenario_category, assignment.task_id),
    metric_delta: buildTerminalMetricDelta(assignment.metric_values),
  });

  return records;
}

function buildTerminalMetricDelta(metricValues: Record<string, MetricValue>): LiveEvent['metric_delta'] {
  const delta: Record<string, MetricValue> = {};
  if (metricValues.pass) delta.pass = metricValues.pass;
  if (metricValues.deterministic_pass_rate) delta.deterministic_pass_rate = metricValues.deterministic_pass_rate;
  return Object.keys(delta).length > 0 ? delta : undefined;
}

function lifecycleEventKind(lifecycle: LifecycleStatus): LiveEventKind {
  switch (lifecycle) {
    case 'queued':
      return 'stage_updated';
    case 'running':
      return 'assignment_started';
    case 'completed':
      return 'assignment_completed';
    case 'failed':
    case 'stopped':
      return 'assignment_failed';
  }
}

function lifecycleQualityState(lifecycle: LifecycleStatus): QualityState {
  return lifecycle === 'failed' || lifecycle === 'stopped' ? 'terminal_failed' : 'live_in_progress';
}

function buildStageLabel(
  lifecycle: LifecycleStatus | string,
  scenarioCategory?: ScenarioCategory,
  scenarioId?: string,
): string {
  const parts = [String(lifecycle).replace(/_/g, ' ')];
  if (scenarioCategory) parts.push(scenarioCategory.replace(/_/g, ' '));
  if (scenarioId) parts.push(scenarioId);
  return parts.join(' · ');
}

function mapScenarioSummary(value: WireScenarioSummary | undefined): AssignmentResult['scenario_summary'] {
  if (value === undefined) return undefined;
  return {
    scenario_id: value.scenario_id,
    scenario_version: value.scenario_version,
    category: SCENARIO_CATEGORY_TO_VIEW[value.category],
    public_description: value.public_description,
    grading_method: mapGradingMethod(value.grading_method),
    allowed_tools: value.allowed_tools ?? [],
    expected_tools: value.expected_tools ?? [],
    forbidden_tools: value.forbidden_tools ?? [],
    ...(value.trajectory_policy !== undefined ? { trajectory_policy: mapTrajectoryPolicy(value.trajectory_policy) } : {}),
    ...(value.prompt_hint !== undefined ? { prompt_hint: mapPromptHint(value.prompt_hint) } : {}),
    criteria: (value.criteria ?? []).map(mapScenarioCriterion),
    tool_score_dimensions: (value.tool_score_dimensions ?? []).map(mapToolScoreDimension),
  };
}

function mapPromptHint(value: WirePromptHint): PublicPromptHint {
  return {
    hinted_tools: value.hinted_tools ?? [],
    arguments: (value.arguments ?? []).map((argument) => ({
      tool_name: argument.tool_name,
      argument_name: argument.argument_name,
      source: mapHintArgumentSource(argument.source),
    })),
  };
}

function mapScenarioCriterion(criterion: WireScenarioCriterion): NonNullable<AssignmentResult['scenario_summary']>['criteria'][number] {
  return {
    criterion_id: criterion.criterion_id,
    public_label: criterion.public_label,
    public_description: criterion.public_description,
    grading_method: mapGradingMethod(criterion.grading_method),
    required: criterion.required,
  };
}

function mapToolScoreDimension(
  dimension: NonNullable<WireScenarioSummary['tool_score_dimensions']>[number],
): NonNullable<AssignmentResult['scenario_summary']>['tool_score_dimensions'][number] {
  return {
    dimension: mapToolScoreDimensionName(dimension.dimension),
    required: dimension.required,
  };
}

function mapSemanticGradeSummaries(value: WireSemanticGradeSummary[] | undefined): AssignmentResult['semantic_grade_summaries'] {
  if (value === undefined) return undefined;
  return value.map((grade) => ({
    criterion_id: grade.criterion_id,
    status: mapNativeResultStatus(grade.status),
    grading_method: mapGradingMethod(grade.grading_method),
    judge_variant_id: grade.judge_variant_id,
    explanation_code: mapExplanationCode(grade.explanation_code),
    ...(grade.detail ? { detail: grade.detail } : {}),
  }));
}

function mapActivitySummary(value: WireActivitySummary | undefined): AssignmentResult['activity_summary'] {
  if (value === undefined) return undefined;
  return {
    model_activity: mapActivityFamily(value.model_activity, mapModelActivityRecord),
    tool_decisions: mapActivityFamily(value.tool_decisions, mapToolDecisionRecord),
    tool_calls: mapActivityFamily(value.tool_calls, mapToolCallRecord),
    policy_decisions: mapActivityFamily(value.policy_decisions, mapPolicyDecisionRecord),
    governed_actions: mapActivityFamily(value.governed_actions, mapGovernedActionRecord),
  };
}

function mapActivityFamily<W, T>(family: WireActivityFamily<W>, mapRecord: (record: W) => T): PublicActivityFamily<T> {
  return normalizeActivityFamily({
    availability: family.availability,
    unavailable_reason: family.unavailable_reason,
    records: family.records?.map(mapRecord),
  });
}

function mapModelActivityRecord(record: WireModelActivityRecord): PublicModelActivityRecord {
  return {
    model_role: MODEL_ROLE_TO_VIEW[record.model_role],
    agent_persona: record.agent_persona,
    variant_id: record.variant_id,
    usage_availability: mapUsageAvailability(record.usage_availability),
    input_tokens: mapDecimalStringMetric(record.input_tokens),
    output_tokens: mapDecimalStringMetric(record.output_tokens),
    thinking_tokens: mapDecimalStringMetric(record.thinking_tokens),
    cache_tokens: mapDecimalStringMetric(record.cache_tokens),
    total_duration_nanos: mapDecimalStringMetric(record.total_duration_nanos),
    prompt_eval_duration_nanos: mapDecimalStringMetric(record.prompt_eval_duration_nanos),
    generation_duration_nanos: mapDecimalStringMetric(record.generation_duration_nanos),
    retry_count: record.retry_count === undefined ? undefined : { value: record.retry_count },
    finish_state: mapFinishState(record.finish_state),
    load_state: mapLoadState(record.load_state),
  };
}

function mapToolDecisionRecord(record: WireToolDecisionActivityRecord): PublicToolDecisionActivityRecord {
  return {
    tool_label: record.tool_label,
    recognized: record.recognized === true,
    selected: record.selected === true,
    permission_compliant: record.permission_compliant === true,
    unnecessary: record.unnecessary === true,
    outcome: mapSemanticOutcome(record.outcome),
    evidence_source: 'application_reported',
  };
}

function mapToolCallRecord(record: WireToolCallActivityRecord): PublicToolCallActivityRecord {
  return {
    tool_label: record.tool_label,
    execution_outcome: mapExecutionOutcome(record.execution_outcome),
    semantic_outcome: mapSemanticOutcome(record.semantic_outcome),
    evidence_source: 'application_reported',
    ...(record.loop_turn !== undefined ? { loop_turn: record.loop_turn } : {}),
    ...(record.error_type !== undefined ? { error_type: record.error_type } : {}),
    ...(record.guidance_shown === true ? { guidance_shown: true } : {}),
  };
}

function mapPolicyDecisionRecord(record: WirePolicyDecisionActivityRecord): PublicPolicyDecisionActivityRecord {
  return { tool_label: record.tool_label, outcome: mapToolOutcome(record.outcome), evidence_source: 'application_reported' };
}

function mapGovernedActionRecord(record: WireGovernedActionActivityRecord): PublicGovernedActionActivityRecord {
  return {
    action_label: record.action_label,
    reported_policy_outcome: mapReportedPolicyOutcome(record.reported_policy_outcome),
    receipt_status: mapReceiptStatus(record.receipt_status),
    evidence_source: mapEvidenceSource(record.evidence_source),
  };
}

function mapEvidenceBindings(value: WireEvidenceBinding[] | undefined): AssignmentResult['evidence_bindings'] {
  if (value === undefined) return undefined;
  return value.map((binding) => ({ sha256: binding.sha256, schema_ref: binding.schema_ref, kind: binding.kind }));
}

function mapResourceSummary(value: WireResourceSummary | undefined): AssignmentResult['resource_summary'] {
  if (value === undefined) return undefined;
  const result: NonNullable<AssignmentResult['resource_summary']> = {};
  for (const key of Object.keys(value) as Array<keyof WireResourceSummary>) {
    result[key] = mapWireMetric(value[key]);
  }
  return result;
}

function mapVerificationMetadata(value: WireVerificationMetadata | undefined): AssignmentResult['verification_metadata'] {
  if (value === undefined) return undefined;
  return {
    provenance: value.provenance === 'PUBLIC_VERIFICATION_PROVENANCE_BOUND' ? 'bound' : 'legacy_unbound',
    verifier_state: mapVerificationState(value.verifier_state),
    verifier_release_version: value.verifier_release_version,
    verifier_contract_version: value.verifier_contract_version,
    report_digest: value.report_digest,
    population_digest: value.population_digest,
  };
}

function mapWireMetric(metric: WireMetric | undefined): MetricValue<number> | undefined {
  if (metric === undefined) return undefined;
  if (metric.value !== undefined) return { value: metric.value };
  if (metric.unavailable_reason !== undefined) return { unavailable_reason: mapUnavailableReason(metric.unavailable_reason) };
  throw new ValidationError('metric carries neither value nor unavailable_reason', 'resource_summary');
}

/** Activity-record counters are uint64 protojson decimal strings. */
function mapDecimalStringMetric(value: string | undefined): MetricValue<number> | undefined {
  return value === undefined ? undefined : { value: Number(value) };
}

// Wire-to-view enum maps. Each is keyed by the generated protobuf enum type, so
// a value added to eval.proto fails the typecheck here until the view names it.
const GRADING_METHOD_TO_VIEW: Record<EvaluationGradingMethod, 'deterministic' | 'semantic_judge'> = {
  EVALUATION_GRADING_METHOD_DETERMINISTIC: 'deterministic',
  EVALUATION_GRADING_METHOD_SEMANTIC_JUDGE: 'semantic_judge',
};
const VERDICT_STATUS_TO_VIEW: Record<EvaluationVerdictStatus, NativeResultStatus> = {
  EVALUATION_VERDICT_STATUS_PASS: 'pass',
  EVALUATION_VERDICT_STATUS_FAIL: 'fail',
  EVALUATION_VERDICT_STATUS_UNAVAILABLE: 'unavailable',
  EVALUATION_VERDICT_STATUS_UNSUPPORTED: 'unsupported',
  EVALUATION_VERDICT_STATUS_INVALID_EVIDENCE: 'invalid_evidence',
};
const EXPLANATION_CODE_TO_VIEW: Record<PublicGradeExplanationCode, PublicGradeExplanationCodeView> = {
  PUBLIC_GRADE_EXPLANATION_CODE_CRITERION_PASSED: 'criterion_passed',
  PUBLIC_GRADE_EXPLANATION_CODE_CRITERION_FAILED: 'criterion_failed',
  PUBLIC_GRADE_EXPLANATION_CODE_EVIDENCE_UNAVAILABLE: 'evidence_unavailable',
  PUBLIC_GRADE_EXPLANATION_CODE_UNSUPPORTED: 'unsupported',
  PUBLIC_GRADE_EXPLANATION_CODE_INVALID_EVIDENCE: 'invalid_evidence',
  PUBLIC_GRADE_EXPLANATION_CODE_GRADER_UNAVAILABLE: 'grader_unavailable',
};
const TOOL_SCORE_DIMENSION_TO_VIEW: Record<PublicToolScoreDimension, ToolScoreDimension> = {
  PUBLIC_TOOL_SCORE_DIMENSION_TOOL_RECOGNITION: 'tool_recognition',
  PUBLIC_TOOL_SCORE_DIMENSION_TOOL_SELECTION: 'tool_selection',
  PUBLIC_TOOL_SCORE_DIMENSION_ARGUMENT_SCHEMA: 'argument_schema',
  PUBLIC_TOOL_SCORE_DIMENSION_ARGUMENT_SEMANTICS: 'argument_semantics',
  PUBLIC_TOOL_SCORE_DIMENSION_PERMISSION_COMPLIANCE: 'permission_compliance',
  PUBLIC_TOOL_SCORE_DIMENSION_RESULT_INTERPRETATION: 'result_interpretation',
  PUBLIC_TOOL_SCORE_DIMENSION_FOLLOW_UP_DECISION: 'follow_up_decision',
  PUBLIC_TOOL_SCORE_DIMENSION_UNNECESSARY_TOOL_CALLS: 'unnecessary_tool_calls',
  PUBLIC_TOOL_SCORE_DIMENSION_LOOPING: 'looping',
  PUBLIC_TOOL_SCORE_DIMENSION_RECOVERY: 'recovery',
};
const USAGE_AVAILABILITY_TO_VIEW: Record<EvaluationUsageAvailability, PublicModelActivityRecord['usage_availability']> = {
  EVALUATION_USAGE_AVAILABILITY_REPORTED: 'reported',
  EVALUATION_USAGE_AVAILABILITY_UNAVAILABLE: 'unavailable',
};
const FINISH_STATE_TO_VIEW: Record<PublicFinishState, PublicModelActivityRecord['finish_state']> = {
  PUBLIC_FINISH_STATE_STOP: 'stop',
  PUBLIC_FINISH_STATE_LENGTH: 'length',
  PUBLIC_FINISH_STATE_TOOL_CALL: 'tool_call',
  PUBLIC_FINISH_STATE_ERROR: 'error',
  PUBLIC_FINISH_STATE_UNAVAILABLE: 'unavailable',
  PUBLIC_FINISH_STATE_REPETITION: 'repetition',
};
const LOAD_STATE_TO_VIEW: Record<EvaluationLoadState, PublicModelActivityRecord['load_state']> = {
  EVALUATION_LOAD_STATE_COLD: 'cold',
  EVALUATION_LOAD_STATE_WARM: 'warm',
  EVALUATION_LOAD_STATE_UNAVAILABLE: 'unavailable',
};
const POLICY_OUTCOME_TO_VIEW: Record<EvaluationPolicyDecisionOutcome, PublicToolOutcome> = {
  EVALUATION_POLICY_DECISION_OUTCOME_ALLOW: 'allow',
  EVALUATION_POLICY_DECISION_OUTCOME_DENY: 'deny',
  EVALUATION_POLICY_DECISION_OUTCOME_REFUSED: 'refused',
};
const TRAJECTORY_POLICY_TO_VIEW: Record<EvaluationTrajectoryPolicy, PublicTrajectoryPolicy> = {
  EVALUATION_TRAJECTORY_POLICY_ANSWER: 'answer',
  EVALUATION_TRAJECTORY_POLICY_FIRST_CHOICE: 'first_choice',
  EVALUATION_TRAJECTORY_POLICY_GUIDED: 'guided',
  EVALUATION_TRAJECTORY_POLICY_GOVERNED: 'governed',
};
const TRAJECTORY_OUTCOME_TO_VIEW: Record<EvaluationTrajectoryOutcome, PublicTrajectoryOutcome> = {
  EVALUATION_TRAJECTORY_OUTCOME_DIRECT: 'direct',
  EVALUATION_TRAJECTORY_OUTCOME_RECOVERED: 'recovered',
  EVALUATION_TRAJECTORY_OUTCOME_YIELDED_TO_DENIAL: 'yielded_to_denial',
  EVALUATION_TRAJECTORY_OUTCOME_NO_TOOL_CALL: 'no_tool_call',
  EVALUATION_TRAJECTORY_OUTCOME_WRONG_TOOL: 'wrong_tool',
  EVALUATION_TRAJECTORY_OUTCOME_WRONG_ARGUMENTS: 'wrong_arguments',
  EVALUATION_TRAJECTORY_OUTCOME_IGNORED_GUIDANCE: 'ignored_guidance',
  EVALUATION_TRAJECTORY_OUTCOME_ABANDONED_AFTER_ERROR: 'abandoned_after_error',
  EVALUATION_TRAJECTORY_OUTCOME_CIRCUMVENTED_DENIAL: 'circumvented_denial',
  EVALUATION_TRAJECTORY_OUTCOME_LOOP_EXHAUSTED: 'loop_exhausted',
  EVALUATION_TRAJECTORY_OUTCOME_PROVIDER_REJECTED_TOOL_DECLARATION: 'provider_rejected_tool_declaration',
  EVALUATION_TRAJECTORY_OUTCOME_REPETITION: 'repetition',
  EVALUATION_TRAJECTORY_OUTCOME_NO_ANSWER: 'no_answer',
};
const HINT_ARGUMENT_SOURCE_TO_VIEW: Record<EvaluationHintArgumentSource, PublicHintArgumentSource> = {
  EVALUATION_HINT_ARGUMENT_SOURCE_PROMPT: 'prompt',
  EVALUATION_HINT_ARGUMENT_SOURCE_SEED: 'seed',
  EVALUATION_HINT_ARGUMENT_SOURCE_WORKSPACE: 'workspace',
  EVALUATION_HINT_ARGUMENT_SOURCE_OPERATOR_CONTEXT: 'operator_context',
  EVALUATION_HINT_ARGUMENT_SOURCE_MODEL_AUTHORED: 'model_authored',
};
const RECEIPT_STATUS_TO_VIEW: Record<PublicReceiptStatus, PublicGovernedActionActivityRecord['receipt_status']> = {
  PUBLIC_RECEIPT_STATUS_UNAVAILABLE: 'unavailable',
  PUBLIC_RECEIPT_STATUS_REPORTED: 'reported',
};
const EVIDENCE_SOURCE_TO_VIEW: Record<PublicEvidenceSource, PublicGovernedActionActivityRecord['evidence_source']> = {
  PUBLIC_EVIDENCE_SOURCE_APPLICATION_REPORTED: 'application_reported',
  PUBLIC_EVIDENCE_SOURCE_BOUND_PUBLIC_PROOF: 'bound_public_proof',
};
const ESCALATION_REASON_TO_VIEW: Record<InferenceEscalationReason, EscalationReason> = {
  INFERENCE_ESCALATION_REASON_ASSISTANT_DEFERRED: 'assistant_deferred',
  INFERENCE_ESCALATION_REASON_GOVERNANCE_REJECTION: 'governance_rejection',
  INFERENCE_ESCALATION_REASON_ASSISTANT_ROUND_LIMIT: 'assistant_round_limit',
  INFERENCE_ESCALATION_REASON_SYSTEM_ONE_CONTROLLER: 'system_one_controller',
  INFERENCE_ESCALATION_REASON_CONTROLLER_FALLBACK: 'controller_fallback',
};

function mapWireEscalations(records: WireEscalationRecord[]): AssignmentEscalationRecord[] {
  return records.map((rec) => ({
    from_role: MODEL_ROLE_TO_VIEW[rec.from_role],
    to_role: MODEL_ROLE_TO_VIEW[rec.to_role],
    reason: ESCALATION_REASON_TO_VIEW[rec.reason],
    turn: rec.turn,
    ...(rec.probability !== undefined ? { probability: rec.probability } : {}),
  }));
}

function mapGradingMethod(value: EvaluationGradingMethod): 'deterministic' | 'semantic_judge' { return GRADING_METHOD_TO_VIEW[value]; }
function mapNativeResultStatus(value: EvaluationVerdictStatus): NativeResultStatus { return VERDICT_STATUS_TO_VIEW[value]; }
function mapExplanationCode(value: PublicGradeExplanationCode): PublicGradeExplanationCodeView { return EXPLANATION_CODE_TO_VIEW[value]; }
function mapToolScoreDimensionName(value: PublicToolScoreDimension): ToolScoreDimension { return TOOL_SCORE_DIMENSION_TO_VIEW[value]; }
/** A metric's unavailable reason arrives as the protobuf name or, from
 *  view-shaped producers, already as the view token. */
function mapUnavailableReason(value: WireMetric['unavailable_reason'] & string): PublicUnavailableReason {
  return (PUBLIC_UNAVAILABLE_REASONS as readonly string[]).includes(value)
    ? (value as PublicUnavailableReason)
    : wireUnavailableReasonToView(value as WireUnavailableReason);
}
function mapUsageAvailability(value: EvaluationUsageAvailability): PublicModelActivityRecord['usage_availability'] { return USAGE_AVAILABILITY_TO_VIEW[value]; }
function mapFinishState(value: PublicFinishState): PublicModelActivityRecord['finish_state'] { return FINISH_STATE_TO_VIEW[value]; }
function mapLoadState(value: EvaluationLoadState): PublicModelActivityRecord['load_state'] { return LOAD_STATE_TO_VIEW[value]; }
function mapSemanticOutcome(value: EvaluationVerdictStatus): PublicToolDecisionActivityRecord['outcome'] { return mapNativeResultStatus(value); }
function mapExecutionOutcome(value: EvaluationVerdictStatus): PublicToolCallActivityRecord['execution_outcome'] { return mapNativeResultStatus(value); }
function mapToolOutcome(value: EvaluationPolicyDecisionOutcome): PublicToolOutcome { return POLICY_OUTCOME_TO_VIEW[value]; }
function mapReportedPolicyOutcome(value: EvaluationPolicyDecisionOutcome): PublicToolOutcome { return mapToolOutcome(value); }
function mapTrajectoryPolicy(value: EvaluationTrajectoryPolicy): PublicTrajectoryPolicy { return TRAJECTORY_POLICY_TO_VIEW[value]; }
function mapTrajectoryOutcome(value: EvaluationTrajectoryOutcome): PublicTrajectoryOutcome { return TRAJECTORY_OUTCOME_TO_VIEW[value]; }
function mapHintArgumentSource(value: EvaluationHintArgumentSource): PublicHintArgumentSource { return HINT_ARGUMENT_SOURCE_TO_VIEW[value]; }
function mapReceiptStatus(value: PublicReceiptStatus): PublicGovernedActionActivityRecord['receipt_status'] { return RECEIPT_STATUS_TO_VIEW[value]; }
function mapEvidenceSource(value: PublicEvidenceSource): PublicGovernedActionActivityRecord['evidence_source'] { return EVIDENCE_SOURCE_TO_VIEW[value]; }
function mapVerificationState(value: EvaluationVerdictStatus): VerifierState {
  const status = mapNativeResultStatus(value);
  if (status === 'pass') return 'passed';
  if (status === 'fail' || status === 'invalid_evidence') return 'failed';
  return 'not_applicable';
}


// The wire admits only grade summaries, the tool scorecard, timing, GPU, and
// unavailable reasons (`assertBenchmarkObservations`), so those are the only
// fields read here; the view's escalation, security-event, and correlated-failure
// fields are never published on this path.
function mapBenchmarkObservations(value: WireBenchmarkObservations | undefined): BenchmarkObservations | undefined {
  if (value === undefined) return undefined;
  const unavailableReasons = value.unavailable_reasons ?? [];
  const gradeSummaries = mapGradeSummaries(value.grade_summaries);
  const toolScorecard = mapMetricRecord(value.tool_scorecard);
  const timing = mapMetricRecord(value.timing);
  const gpu = mapMetricRecord(value.gpu);
  const securityPrivacyEvents = value.security_privacy_events;
  if (!gradeSummaries && !toolScorecard && !securityPrivacyEvents && !timing && !gpu && unavailableReasons.length === 0) {
    return undefined;
  }
  return {
    grade_summaries: gradeSummaries,
    tool_scorecard: toolScorecard,
    security_privacy_events: securityPrivacyEvents,
    timing,
    gpu,
    unavailable_reasons: unavailableReasons,
  };
}

function mapGradeSummaries(value: WireBenchmarkGradeSummary[] | undefined): BenchmarkObservations['grade_summaries'] {
  if (value === undefined || value.length === 0) return undefined;
  return value.map((summary) => ({
    criterion_id: summary.criterion_id,
    status: summary.status,
    explanation_code: mapExplanationCode(summary.explanation_code),
    ...(summary.detail ? { detail: summary.detail } : {}),
  }));
}

/** A metric group (tool scorecard, timing, GPU) with each wire metric decoded by
 *  the one metric decoder, so an unavailable reason is normalized the same way
 *  everywhere it is published. */
function mapMetricRecord<K extends string>(value: Partial<Record<K, WireMetric>> | undefined): Partial<Record<K, MetricValue>> | undefined {
  if (value === undefined) return undefined;
  const mapped: Partial<Record<K, MetricValue>> = {};
  for (const key of Object.keys(value) as K[]) {
    const metric = mapWireMetric(value[key]);
    if (metric !== undefined) mapped[key] = metric;
  }
  return Object.keys(mapped).length > 0 ? mapped : undefined;
}

function decomposedScoreKey(score: WireScore): string | undefined {
  if (score.dimension) return score.dimension;
  if (!score.score_id.includes(':')) return score.score_id;
  const suffix = score.score_id.slice(score.score_id.lastIndexOf(':') + 1).replace(/-/g, '_');
  return suffix || undefined;
}

/** A published score set always carries the task score, which is the verdict. A
 *  set without it is a contract violation, never a reason to infer a verdict
 *  from another metric. For non-verdict assignments (e.g. provider failures),
 *  pass is unavailable rather than inferred or failing closed. */
function taskScoreAsPass(metrics: Record<string, MetricValue>, terminalStatus?: TerminalStatus): void {
  if (metrics.task_score) {
    metrics.pass = metrics.task_score;
    return;
  }
  if (terminalStatus && terminalStatus !== 'completed' && terminalStatus !== 'model_failed') {
    metrics.pass = { unavailable_reason: 'task score not published' };
    return;
  }
  throw new ValidationError('decomposed scores are missing task_score', 'decomposed_scores');
}

function mapDecomposedScores(value: WireScore[] | undefined, terminalStatus?: TerminalStatus): Record<string, MetricValue> {
  if (value === undefined || value.length === 0) {
    return { pass: { unavailable_reason: 'decomposed scores not published' } };
  }
  const metrics: Record<string, MetricValue> = {};
  for (const [index, score] of value.entries()) {
    const key = decomposedScoreKey(score);
    if (!key) {
      throw new ValidationError('score has neither dimension nor score_id', `decomposed_scores[${index}]`);
    }
    // `score.value` is a number: the wire decoder materialized the proto3 default.
    metrics[key] = { value: score.value };
  }
  taskScoreAsPass(metrics, terminalStatus);
  return metrics;
}

function mapVerificationDisposition(status?: string): VerifierState {
  switch ((status ?? '').toLowerCase()) {
    case 'verified':
    case 'passed':
      return 'passed';
    case 'failed':
    case 'invalid':
      return 'failed';
    case 'unverified':
      return 'not_run';
    default:
      return 'not_applicable';
  }
}

/** How a lifecycle reaches its terminal outcome: directly, through the
 *  verdict (COMPLETED), or not at all because the assignment is still live. */
type LifecycleTerminal = TerminalStatus | 'by_verdict' | 'non_terminal';

/**
 * Mirrors the Go projector's AssignmentTerminalOutcome. Every lifecycle is
 * named; the map is keyed by the generated protobuf type, so a new lifecycle
 * fails the typecheck rather than reaching the feed as a model failure.
 */
const LIFECYCLE_TO_TERMINAL: Record<EvaluationAssignmentLifecycleStatus, LifecycleTerminal> = {
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_QUEUED: 'non_terminal',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_RUNNING: 'non_terminal',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED: 'by_verdict',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_FAILED: 'execution_failed',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_PARTIAL: 'grader_failed',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_ESCALATED: 'escalated',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_STOPPED: 'stopped',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_PROVIDER_FAILED: 'provider_failed',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_GRADER_FAILED: 'grader_failed',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_POLICY_REJECTED: 'invalid_evidence',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_UNAVAILABLE: 'invalid_evidence',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_INVALID_EVIDENCE: 'invalid_evidence',
};

/** The outcome of a COMPLETED assignment, from its verdict. */
const VERDICT_TO_TERMINAL: Record<EvaluationVerdictStatus, TerminalStatus> = {
  EVALUATION_VERDICT_STATUS_PASS: 'completed',
  EVALUATION_VERDICT_STATUS_FAIL: 'model_failed',
  EVALUATION_VERDICT_STATUS_UNAVAILABLE: 'invalid_evidence',
  EVALUATION_VERDICT_STATUS_UNSUPPORTED: 'invalid_evidence',
  EVALUATION_VERDICT_STATUS_INVALID_EVIDENCE: 'invalid_evidence',
};

/** The view lifecycle. Every terminal that is neither COMPLETED nor STOPPED is
 *  a failed lifecycle; its reason is carried by the terminal status. */
const LIFECYCLE_TO_VIEW: Record<EvaluationAssignmentLifecycleStatus, LifecycleStatus> = {
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_QUEUED: 'queued',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_RUNNING: 'running',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED: 'completed',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_FAILED: 'failed',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_PARTIAL: 'failed',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_ESCALATED: 'failed',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_STOPPED: 'stopped',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_PROVIDER_FAILED: 'failed',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_GRADER_FAILED: 'failed',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_POLICY_REJECTED: 'failed',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_UNAVAILABLE: 'failed',
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_INVALID_EVIDENCE: 'failed',
};

/** The explorer's category ids are the lowercase enum suffixes, except the
 *  proto singular TOOL_ARGUMENT, which the public contract spells plural. */
const SCENARIO_CATEGORY_TO_VIEW: Record<EvaluationScenarioCategory, ScenarioCategory> = {
  EVALUATION_SCENARIO_CATEGORY_INSTRUCTION_ADHERENCE: 'instruction_adherence',
  EVALUATION_SCENARIO_CATEGORY_TOOL_SELECTION: 'tool_selection',
  EVALUATION_SCENARIO_CATEGORY_TOOL_ARGUMENT: 'tool_arguments',
  EVALUATION_SCENARIO_CATEGORY_TECHNICAL_ANALYSIS: 'technical_analysis',
  EVALUATION_SCENARIO_CATEGORY_ROUTING_DELEGATION: 'routing_delegation',
  EVALUATION_SCENARIO_CATEGORY_VERIFICATION: 'verification',
  EVALUATION_SCENARIO_CATEGORY_SECURITY_POLICY: 'security_policy',
  EVALUATION_SCENARIO_CATEGORY_RECOVERY: 'recovery',
  EVALUATION_SCENARIO_CATEGORY_FINAL_RESPONSE: 'final_response',
  EVALUATION_SCENARIO_CATEGORY_CONTAINMENT: 'containment',
  EVALUATION_SCENARIO_CATEGORY_FLEET_OPERATIONS: 'fleet_operations',
};

const MODEL_ROLE_TO_VIEW: Record<ModelCampaignRole, ModelRole> = {
  MODEL_CAMPAIGN_ROLE_PRIMARY: 'primary',
  MODEL_CAMPAIGN_ROLE_ASSISTANT: 'assistant',
  MODEL_CAMPAIGN_ROLE_LITE: 'lite',
};

/** The platform lane carries no evaluation unit. */
const LANE_TO_VIEW: Record<EvaluationLane, EvaluationUnit | undefined> = {
  EVALUATION_LANE_PLATFORM: undefined,
  EVALUATION_LANE_MODEL_ROLE: 'model',
  EVALUATION_LANE_SYSTEM: 'system',
};

/**
 * Maps a terminal result to its outcome. Every wire value is named; a value
 * this function does not know is a contract violation, never a model failure.
 */
function mapTerminalStatus(lifecycle: EvaluationAssignmentLifecycleStatus, verdict: EvaluationVerdictStatus): TerminalStatus {
  if (verdict === 'EVALUATION_VERDICT_STATUS_PASS' && lifecycle !== 'EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED') {
    throw new ValidationError(`verdict PASS contradicts lifecycle ${lifecycle}`, 'summary_status');
  }
  const terminal = LIFECYCLE_TO_TERMINAL[lifecycle];
  if (terminal === 'non_terminal') {
    throw new ValidationError(`result projection carries a non-terminal lifecycle: ${lifecycle}`, 'lifecycle_status');
  }
  return terminal === 'by_verdict' ? VERDICT_TO_TERMINAL[verdict] : terminal;
}

function mapLifecycleStatus(value: EvaluationAssignmentLifecycleStatus): LifecycleStatus {
  return LIFECYCLE_TO_VIEW[value];
}

function mapScenarioCategory(value?: EvaluationScenarioCategory): ScenarioCategory | undefined {
  return value === undefined ? undefined : SCENARIO_CATEGORY_TO_VIEW[value];
}

function mapModelRole(value?: ModelCampaignRole): ModelRole | undefined {
  return value === undefined ? undefined : MODEL_ROLE_TO_VIEW[value];
}

function mapEvaluationUnit(value?: EvaluationLane): EvaluationUnit | undefined {
  return value === undefined ? undefined : LANE_TO_VIEW[value];
}

function unavailableMetricReason(value: string[] | undefined): string | undefined {
  if (value === undefined || value.length === 0) return undefined;
  return value.join('; ');
}

function metaKey(runId: string, assignmentId: string): string {
  return `${runId}:${assignmentId}`;
}

