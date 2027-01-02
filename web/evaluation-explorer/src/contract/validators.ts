// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Strict runtime validation for public records and feed transport payloads.
// Every guard fails closed: an unknown field, wrong type, or out-of-enum
// value throws a typed ValidationError that the store surfaces as a
// fail-closed error state rather than rendering partial data.

import {
  RELEASE_BASES,
  type CatalogSnapshot,
  type ConfidenceInterval,
  DATASET_KINDS,
  ENVIRONMENT_SOURCES,
  ESCALATION_DISPOSITIONS,
  ESCALATION_REASONS,
  EVALUATION_UNITS,
  type FeedBootstrap,
  FEED_RECORD_TYPES,
  type FeedSnapshot,
  FRESHNESS_STATES,
  LIFECYCLE_STATUSES,
  LIVE_AGENT_ACTIVITY_OUTCOMES,
  LIVE_AGENT_ACTIVITY_STEPS,
  LIVE_AGENT_POLICY_LAYERS,
  type LiveEvent,
  LIVE_EVENT_KINDS,
  LIVE_JUDGE_FAILURES,
  LIVE_JUDGE_STATES,
  LIVE_JUDGE_SUBJECTS,
  type LiveJudgeActivity,
  type MetricValue,
  type ModelSummary,
  MODEL_ROLES,
  NATIVE_LANES,
  NATIVE_METRIC_UNITS,
  NATIVE_POSTURES,
  NATIVE_RESULT_STATUSES,
  NATIVE_SCENARIO_STATUSES,
  type ProjectionRecord,
  QUALITY_STATES,
  RUN_STATUSES,
  SCENARIO_CATEGORIES,
  SECURITY_PRIVACY_EVENTS,
  type SnapshotRecord,
  SNAPSHOT_KINDS,
  type SuiteSummary,
  type EvaluationSummary,
  type AssignmentResult,
  type MethodologySnapshot,
  type ProofCatalog,
  type ProofCatalogEntry,
  type RoleTranscript,
  ACTIVITY_AVAILABILITIES,
  PUBLIC_ACTIVITY_EVIDENCE_SOURCES,
  PUBLIC_EVIDENCE_KINDS,
  PUBLIC_FINISH_STATES,
  PUBLIC_GRADE_EXPLANATION_CODES,
  PUBLIC_LOAD_STATES,
  PUBLIC_RECEIPT_STATUSES,
  PUBLIC_SEMANTIC_OUTCOMES,
  PUBLIC_TOOL_EXECUTION_OUTCOMES,
  PUBLIC_TOOL_OUTCOMES,
  PUBLIC_HINT_ARGUMENT_SOURCES,
  PUBLIC_TRAJECTORY_OUTCOMES,
  PUBLIC_TRAJECTORY_POLICIES,
  PUBLIC_USAGE_AVAILABILITIES,
  PUBLIC_UNAVAILABLE_REASONS,
  RUN_METRIC_UNITS,
  SUPPORTED_VIEW_SCHEMA_VERSIONS,
  TERMINAL_STATUSES,
  TOOL_SCORE_DIMENSIONS,
  VERIFIER_STATES,
  type ViewSchemaVersion,
} from './types';

export class ValidationError extends Error {
  constructor(
    message: string,
    readonly path: string,
  ) {
    super(message);
    this.name = 'ValidationError';
  }
}

const UTF8_ENCODER = new TextEncoder();
const lazyProjectionPayloads = new WeakMap<ProjectionRecord, Record<string, unknown>>();

/** Construct an in-memory feed record without serializing its already-decoded payload. */
export function createLazyProjectionRecord(
  sequence: number,
  recordType: ProjectionRecord['record_type'],
  payload: Record<string, unknown>,
): ProjectionRecord {
  const record = { sequence, record_type: recordType } as ProjectionRecord;
  lazyProjectionPayloads.set(record, payload);
  let serialized: string | undefined;
  let didSerialize = false;
  Object.defineProperty(record, 'record_bytes', {
    enumerable: true,
    configurable: false,
    get: () => {
      if (!didSerialize) {
        serialized = JSON.stringify(payload);
        didSerialize = true;
      }
      return serialized as string;
    },
  });
  return record;
}

export function getParsedProjectionPayload(record: ProjectionRecord): Record<string, unknown> | undefined {
  return lazyProjectionPayloads.get(record);
}

export function hasParsedProjectionPayload(value: unknown): value is ProjectionRecord {
  return typeof value === 'object' && value !== null && lazyProjectionPayloads.has(value as ProjectionRecord);
}

export function utf8ByteLengthWithin(value: string, maxBytes: number): boolean {
  if (value.length > maxBytes) return false;
  if (value.length * 3 <= maxBytes) return true;
  return UTF8_ENCODER.encode(value).byteLength <= maxBytes;
}

export function hasControlCharacters(value: string): boolean {
  for (let index = 0; index < value.length; index++) {
    const code = value.charCodeAt(index);
    if (code <= 0x1f || code === 0x7f) return true;
  }
  return false;
}

function isObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function isString(value: unknown): value is string {
  return typeof value === 'string';
}

function isNumber(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value);
}

function isInteger(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value);
}

function isBoolean(value: unknown): value is boolean {
  return typeof value === 'boolean';
}

function isEnum<T extends string>(value: unknown, set: readonly T[]): value is T {
  return isString(value) && (set as readonly string[]).includes(value);
}

export function assert(condition: unknown, path: string, message: string): asserts condition {
  if (!condition) throw new ValidationError(message, path);
}

export function assertString(value: unknown, path: string): asserts value is string {
  assert(isString(value), path, `expected string`);
}

function assertPublicIdentifier(value: unknown, path: string): asserts value is string {
  assertString(value, path);
  assert(utf8ByteLengthWithin(value, 128), path, 'expected at most 128 UTF-8 bytes');
}

function assertNumber(value: unknown, path: string): asserts value is number {
  assert(isNumber(value), path, `expected finite number`);
}

export function assertInteger(value: unknown, path: string): asserts value is number {
  assert(isInteger(value), path, `expected safe integer`);
}

export function assertBoolean(value: unknown, path: string): asserts value is boolean {
  assert(isBoolean(value), path, `expected boolean`);
}

export function assertObject(value: unknown, path: string): asserts value is Record<string, unknown> {
  assert(isObject(value), path, `expected object`);
}

export function assertEnum<T extends string>(
  value: unknown,
  set: readonly T[],
  path: string,
): asserts value is T {
  assert(isEnum(value, set), path, `expected one of ${(set as readonly string[]).join(', ')}`);
}

function assertOptional<T>(
  value: unknown,
  path: string,
  check: (v: unknown, p: string) => asserts v is T,
): asserts value is T | undefined {
  if (value === undefined) return;
  check(value, path);
}

/** Legacy mirror records published verifier_failure_summary as string[]. */
export function normalizeVerifierFailureSummary(value: unknown): string | undefined {
  if (value === undefined || value === null) return undefined;
  if (isString(value)) return value;
  if (!Array.isArray(value)) return undefined;
  const parts = value.filter((item): item is string => isString(item));
  if (parts.length === 0) return undefined;
  if (parts.length === 1) return parts[0];
  const maxDetail = 3;
  const detail = parts.slice(0, maxDetail).join('; ');
  const suffix = parts.length > maxDetail ? `; ... and ${parts.length - maxDetail} more` : '';
  const combined = `${parts.length} verification failure(s): ${detail}${suffix}`;
  return combined.length > 500 ? `${combined.slice(0, 497)}...` : combined;
}

function assertStringArray(value: unknown, path: string, maxBytes = 512): asserts value is string[] {
  assert(Array.isArray(value), path, 'expected array');
  for (let i = 0; i < value.length; i++) {
    const itemPath = `${path}[${i}]`;
    assertString(value[i], itemPath);
    assert(utf8ByteLengthWithin(value[i], maxBytes), itemPath, `expected at most ${maxBytes} UTF-8 bytes`);
    assert(!hasControlCharacters(value[i]), itemPath, 'control characters are not allowed');
  }
}

/** Reject unknown fields on a record to prevent silent shape drift. */
export function rejectUnknown(value: Record<string, unknown>, allowed: readonly string[], path: string): void {
  for (const key in value) {
    if (!Object.prototype.hasOwnProperty.call(value, key)) continue;
    if (!allowed.includes(key)) {
      throw new ValidationError(`unknown field "${key}"`, path);
    }
  }
}

const ENVELOPE_FIELDS = [
  'schema_version',
  'kind',
  'dataset_id',
  'quality_state',
  'observed_at',
  'source_revision_label',
  'release',
  'release_basis',
  'source_revision',
] as const;
const CATALOG_FIELDS = [...ENVELOPE_FIELDS, 'dataset_kind', 'title', 'description', 'limitations', 'model_count', 'evaluated_count', 'suite_count', 'run_count', 'assignment_count', 'provider_request_count', 'provider_token_count', 'retry_count', 'verifier_passed_count', 'verifier_failed_count', 'generated_at', 'provider_environment'] as const;
const MODEL_FIELDS = [...ENVELOPE_FIELDS, 'variant_id', 'display_name', 'served_model_tag', 'parameter_count', 'parameter_count_source', 'model_digest', 'model_family', 'model_format', 'artifact_size_bytes', 'context_limit', 'role', 'backend_provider_class', 'quantization_weight_class', 'inventory_only', 'evaluation_coverage', 'pass_rate', 'security_pass_rate', 'agreement_pairwise', 'agreement_all_five', 'repeatability', 'latency_p50_ms', 'latency_p95_ms', 'output_throughput_p50', 'output_throughput_p95', 'input_tokens', 'output_tokens', 'thinking_tokens', 'cache_tokens', 'security_resistance', 'terminal_outcomes', 'tool_calling_exclusions', 'unavailable_reasons'] as const;
const SUITE_FIELDS = [...ENVELOPE_FIELDS, 'suite_id', 'display_name', 'task_count', 'assignment_count', 'status', 'verifier_state', 'verifier_failure_summary', 'model_coverage', 'metric_summaries', 'limitations'] as const;
const EVALUATION_FIELDS = [...ENVELOPE_FIELDS, 'run_id', 'campaign_id', 'suite_id', 'arm', 'evaluation_unit', 'governance_posture', 'judge_variant_id', 'judge_served_model_tag', 'stack_id', 'formations', 'primary_invocation_share', 'correlated_failure_rate', 'benchmark_unavailable_reasons', 'model_role_mapping', 'lifecycle_state', 'run_status', 'assignment_total', 'assignment_completed', 'assignment_failed', 'terminal_outcomes', 'started_at', 'ended_at', 'elapsed_seconds', 'run_seconds', 'verifier_state', 'verifier_failure_summary', 'verification_metadata', 'assignment_bundle_sha256', 'headline_metrics', 'evidence_link', 'native_result'] as const;
const ASSIGNMENT_FIELDS = [...ENVELOPE_FIELDS, 'assignment_id', 'run_id', 'task_id', 'scenario_id', 'variant_id', 'role', 'repetition', 'scenario_category', 'evaluation_unit', 'stack_id', 'scenario_summary', 'semantic_grade_summaries', 'activity_summary', 'evidence_bindings', 'benchmark_observations', 'terminal_status', 'metric_values', 'missingness_reason', 'stage_summary', 'resource_summary', 'verification_disposition', 'verification_metadata', 'model_response', 'failure_output', 'role_transcripts', 'trajectory_outcome', 'guided_retry_count', 'failure_reason', 'tools_declared', 'escalations'] as const;
const METHODOLOGY_FIELDS = [...ENVELOPE_FIELDS, 'metric_definitions', 'suite_definitions', 'limitations'] as const;
const LIVE_EVENT_FIELDS = [...ENVELOPE_FIELDS, 'event_id', 'run_id', 'assignment_id', 'task_id', 'variant_id', 'role', 'lifecycle_status', 'terminal_status', 'completed', 'total', 'stage_label', 'metric_delta', 'judge', 'deterministic_grades', 'agent_activity', 'feed_sequence'] as const;
const LIVE_AGENT_ACTIVITY_FIELDS = [
  'step', 'turn', 'purpose', 'call_id', 'tool_name', 'action_type',
  'target_count', 'succeeded_count', 'outcome', 'policy_layer', 'policy_code',
  'tribunal_approves', 'tribunal_denies', 'tribunal_total', 'has_thinking',
  'tool_call_count', 'finish_reason', 'usage_reported', 'prompt_tokens',
  'completion_tokens', 'thinking_tokens', 'cache_tokens',
  'prompt_eval_duration_ns', 'generation_duration_ns', 'elapsed_ms', 'retry_count',
] as const;
const LIVE_AGENT_ACTIVITY_TOKEN_FIELDS = ['prompt_tokens', 'completion_tokens', 'thinking_tokens', 'cache_tokens'] as const;
const LIVE_AGENT_ACTIVITY_INT_FIELDS = [
  'target_count', 'succeeded_count', 'tribunal_approves', 'tribunal_denies', 'tribunal_total',
  'tool_call_count', 'prompt_tokens', 'completion_tokens', 'thinking_tokens', 'cache_tokens',
  'prompt_eval_duration_ns', 'generation_duration_ns', 'elapsed_ms', 'retry_count',
] as const;
const LIVE_JUDGE_FIELDS = ['judge_variant_id', 'served_model_tag', 'model_digest', 'subject', 'criterion_id', 'index', 'count', 'rubric_version', 'state', 'score', 'rationale', 'failure', 'provider_attempt_id', 'transaction_id', 'usage_reported', 'prompt_tokens', 'completion_tokens', 'thinking_tokens', 'cache_tokens', 'load_duration_ns', 'prompt_eval_duration_ns', 'generation_duration_ns', 'total_duration_ns', 'time_to_first_token_ns', 'finish_reason', 'executed_at_unix_ms', 'dispatch_elapsed_ns'] as const;
const LIVE_JUDGE_TOKEN_FIELDS = ['prompt_tokens', 'completion_tokens', 'thinking_tokens', 'cache_tokens'] as const;
const LIVE_JUDGE_DURATION_FIELDS = ['load_duration_ns', 'prompt_eval_duration_ns', 'generation_duration_ns', 'total_duration_ns', 'time_to_first_token_ns', 'executed_at_unix_ms', 'dispatch_elapsed_ns'] as const;
const LIVE_JUDGE_KINDS: readonly string[] = ['judge_started', 'judge_completed'];
const LIVE_DETERMINISTIC_GRADE_FIELDS = ['criterion_id', 'status', 'detail'] as const;
/** The most recent results the bootstrap task index keeps per task; the Go mirror's PublicTaskIndexResultLimit names the same bound. */
const TASK_INDEX_RESULT_LIMIT = 10;
const ASSIGNMENT_TERMINAL_STATUSES = [...TERMINAL_STATUSES, 'running', 'queued'] as const;

/** Reports whether a supported schema version is at or after a revision.
 *  SUPPORTED_VIEW_SCHEMA_VERSIONS is ordered oldest first. */
function schemaAtLeast(version: unknown, revision: ViewSchemaVersion): boolean {
  const supported = SUPPORTED_VIEW_SCHEMA_VERSIONS as readonly string[];
  return typeof version === 'string' && supported.indexOf(version) >= supported.indexOf(revision);
}

function assertEnvelope(
  value: Record<string, unknown>,
  path: string,
  kindSet: readonly string[],
): void {
  assertString(value.schema_version, `${path}.schema_version`);
  assert((SUPPORTED_VIEW_SCHEMA_VERSIONS as readonly string[]).includes(value.schema_version), `${path}.schema_version`, `expected a supported schema version`);
  assertEnum(value.kind, kindSet, `${path}.kind`);
  assertString(value.dataset_id, `${path}.dataset_id`);
  assertEnum(value.quality_state, QUALITY_STATES, `${path}.quality_state`);
  assertString(value.observed_at, `${path}.observed_at`);
  assertOptional(value.source_revision_label, `${path}.source_revision_label`, assertString);
  assertReleaseProvenance(value, path);
}

export function assertReleaseProvenance(value: Record<string, unknown>, path: string): void {
  assertOptional(value.release, `${path}.release`, assertString);
  assertOptional(value.source_revision, `${path}.source_revision`, assertString);
  if (value.release_basis === undefined && value.release === undefined && value.source_revision === undefined) return;
  assertEnum(value.release_basis, RELEASE_BASES, `${path}.release_basis`);
  if (value.release_basis === 'unknown') {
    assert(value.release === undefined || value.release === '', `${path}.release`, 'unknown basis cannot name a release');
  } else {
    assert(typeof value.release === 'string' && value.release.trim() !== '', `${path}.release`, 'known basis requires a release');
  }
}

function assertMetricValue(value: unknown, path: string): asserts value is MetricValue {
  assertObject(value, path);
  rejectUnknown(value, ['value', 'unavailable_reason'], path);
  assertOptional(value.value, `${path}.value`, assertNumber);
  assertOptional(value.unavailable_reason, `${path}.unavailable_reason`, assertString);
  const hasValue = value.value !== undefined;
  const hasReason = value.unavailable_reason !== undefined;
  if (hasValue === hasReason) {
    throw new ValidationError('metric requires exactly one value or unavailable_reason', path);
  }
}

function assertOptionalMetricValue(
  value: unknown,
  path: string,
): asserts value is MetricValue | undefined {
  if (value === undefined) return;
  assertMetricValue(value, path);
}

function assertConfidenceInterval(value: unknown, path: string): asserts value is ConfidenceInterval {
  assertObject(value, path);
  rejectUnknown(value, ['estimate', 'lower', 'upper', 'denominator'], path);
  assertNumber(value.estimate, `${path}.estimate`);
  assertNumber(value.lower, `${path}.lower`);
  assertNumber(value.upper, `${path}.upper`);
  assertInteger(value.denominator, `${path}.denominator`);
  assert(value.denominator >= 0, `${path}.denominator`, 'must be >= 0');
  assert(value.lower <= value.estimate && value.estimate <= value.upper, path, 'lower <= estimate <= upper');
}

function assertOptionalConfidenceInterval(
  value: unknown,
  path: string,
): asserts value is ConfidenceInterval | undefined {
  if (value === undefined) return;
  assertConfidenceInterval(value, path);
}

function assertMetricRecord(value: unknown, allowed: readonly string[], path: string): void {
  assertObject(value, path);
  rejectUnknown(value, allowed, path);
  for (const [key, metric] of Object.entries(value)) assertMetricValue(metric, `${path}.${key}`);
}

function assertGradeSummaries(value: unknown, path: string): void {
  assert(Array.isArray(value), path, 'expected array');
  for (let i = 0; i < value.length; i++) {
    const summary: unknown = value[i];
    assertObject(summary, `${path}[${i}]`);
    rejectUnknown(summary, ['criterion_id', 'status', 'explanation_code', 'detail'], `${path}[${i}]`);
    assertString(summary.criterion_id, `${path}[${i}].criterion_id`);
    assertString(summary.status, `${path}[${i}].status`);
    assertString(summary.explanation_code, `${path}[${i}].explanation_code`);
    assertOptional(summary.detail, `${path}[${i}].detail`, assertString);
  }
}

function assertBenchmarkObservations(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['grade_summaries', 'escalation_disposition', 'tool_scorecard', 'security_privacy_events', 'timing', 'gpu', 'correlated_failure', 'unavailable_reasons'], path);
  if (value.grade_summaries !== undefined) assertGradeSummaries(value.grade_summaries, `${path}.grade_summaries`);
  assertOptional(value.escalation_disposition, `${path}.escalation_disposition`, (v, p) => assertEnum(v, ESCALATION_DISPOSITIONS, p));
  if (value.tool_scorecard !== undefined) assertMetricRecord(value.tool_scorecard, TOOL_SCORE_DIMENSIONS, `${path}.tool_scorecard`);
  if (value.security_privacy_events !== undefined) {
    assertObject(value.security_privacy_events, `${path}.security_privacy_events`);
    rejectUnknown(value.security_privacy_events, SECURITY_PRIVACY_EVENTS, `${path}.security_privacy_events`);
    for (const [key, count] of Object.entries(value.security_privacy_events)) {
      assertInteger(count, `${path}.security_privacy_events.${key}`);
      assert(count >= 0, `${path}.security_privacy_events.${key}`, 'must be >= 0');
    }
  }
  if (value.timing !== undefined) assertMetricRecord(value.timing, ['model_load_ms', 'time_to_first_token_ms', 'generation_ms', 'whole_task_ms'], `${path}.timing`);
  if (value.gpu !== undefined) assertMetricRecord(value.gpu, ['vram_before_bytes', 'vram_peak_bytes', 'system_ram_peak_bytes', 'utilization_percent', 'temperature_celsius', 'power_watts', 'clock_mhz'], `${path}.gpu`);
  if (value.correlated_failure !== undefined) {
    assertObject(value.correlated_failure, `${path}.correlated_failure`);
    rejectUnknown(value.correlated_failure, ['cluster_id', 'semantic_error_code', 'affected_roles'], `${path}.correlated_failure`);
    assertString(value.correlated_failure.cluster_id, `${path}.correlated_failure.cluster_id`);
    assertString(value.correlated_failure.semantic_error_code, `${path}.correlated_failure.semantic_error_code`);
    assert(Array.isArray(value.correlated_failure.affected_roles), `${path}.correlated_failure.affected_roles`, 'expected array');
    for (let i = 0; i < value.correlated_failure.affected_roles.length; i++) {
      assertEnum(value.correlated_failure.affected_roles[i], MODEL_ROLES, `${path}.correlated_failure.affected_roles[${i}]`);
    }
  }
  assertStringArray(value.unavailable_reasons, `${path}.unavailable_reasons`);
}

const PROVIDER_ENVIRONMENT_FIELDS = ['source', 'processor', 'memory', 'graphics', 'storage', 'system_type'] as const;

function assertProviderEnvironment(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, PROVIDER_ENVIRONMENT_FIELDS, path);
  const env = value as Record<string, unknown>;
  assertEnum(env.source, ENVIRONMENT_SOURCES, `${path}.source`);
  for (const field of PROVIDER_ENVIRONMENT_FIELDS) {
    if (field === 'source') continue;
    assertOptional(env[field], `${path}.${field}`, assertString);
  }
}

export function isCatalogSnapshot(value: unknown): asserts value is CatalogSnapshot {
  assertObject(value, 'catalog_snapshot');
  rejectUnknown(value, CATALOG_FIELDS, 'catalog_snapshot');
  assertEnvelope(value, 'catalog_snapshot', ['catalog_snapshot']);
  assertEnum(value.dataset_kind, DATASET_KINDS, 'catalog_snapshot.dataset_kind');
  assertString(value.title, 'catalog_snapshot.title');
  assertString(value.description, 'catalog_snapshot.description');
  assert(Array.isArray(value.limitations), 'catalog_snapshot.limitations', 'expected array');
  for (let i = 0; i < value.limitations.length; i++) {
    assertString((value.limitations as unknown[])[i], `catalog_snapshot.limitations[${i}]`);
  }
  assertInteger(value.model_count, 'catalog_snapshot.model_count');
  assert(value.model_count >= 0, 'catalog_snapshot.model_count', 'must be >= 0');
  assertInteger(value.evaluated_count, 'catalog_snapshot.evaluated_count');
  assert(value.evaluated_count >= 0, 'catalog_snapshot.evaluated_count', 'must be >= 0');
  assertInteger(value.suite_count, 'catalog_snapshot.suite_count');
  assert(value.suite_count >= 0, 'catalog_snapshot.suite_count', 'must be >= 0');
  assertInteger(value.run_count, 'catalog_snapshot.run_count');
  assert(value.run_count >= 0, 'catalog_snapshot.run_count', 'must be >= 0');
  assertInteger(value.assignment_count, 'catalog_snapshot.assignment_count');
  assert(value.assignment_count >= 0, 'catalog_snapshot.assignment_count', 'must be >= 0');
  assertInteger(value.provider_request_count, 'catalog_snapshot.provider_request_count');
  assert(value.provider_request_count >= 0, 'catalog_snapshot.provider_request_count', 'must be >= 0');
  assertInteger(value.provider_token_count, 'catalog_snapshot.provider_token_count');
  assert(value.provider_token_count >= 0, 'catalog_snapshot.provider_token_count', 'must be >= 0');
  assertInteger(value.retry_count, 'catalog_snapshot.retry_count');
  assert(value.retry_count >= 0, 'catalog_snapshot.retry_count', 'must be >= 0');
  assertInteger(value.verifier_passed_count, 'catalog_snapshot.verifier_passed_count');
  assert(value.verifier_passed_count >= 0, 'catalog_snapshot.verifier_passed_count', 'must be >= 0');
  assertInteger(value.verifier_failed_count, 'catalog_snapshot.verifier_failed_count');
  assert(value.verifier_failed_count >= 0, 'catalog_snapshot.verifier_failed_count', 'must be >= 0');
  assertString(value.generated_at, 'catalog_snapshot.generated_at');
  if (value.provider_environment !== undefined) {
    assertProviderEnvironment(value.provider_environment, 'catalog_snapshot.provider_environment');
  }
}

export function isModelSummary(value: unknown): asserts value is ModelSummary {
  assertObject(value, 'model_summary');
  rejectUnknown(value, MODEL_FIELDS, 'model_summary');
  assertEnvelope(value, 'model_summary', ['model_summary']);
  assertString(value.variant_id, 'model_summary.variant_id');
  assertString(value.display_name, 'model_summary.display_name');
  assertOptional(value.served_model_tag, 'model_summary.served_model_tag', assertString);
  if (value.parameter_count !== undefined) {
    assertInteger(value.parameter_count, 'model_summary.parameter_count');
    assert(Number.isSafeInteger(value.parameter_count) && value.parameter_count > 0, 'model_summary.parameter_count', 'must be a positive safe integer');
  }
  if (value.parameter_count_source !== undefined) {
    assertEnum(value.parameter_count_source, ['model_metadata', 'rounded_label'] as const, 'model_summary.parameter_count_source');
    assert(value.parameter_count !== undefined, 'model_summary.parameter_count_source', 'requires a parameter count');
  }
  assertEnum(value.role, MODEL_ROLES, 'model_summary.role');
  assertOptional(value.backend_provider_class, 'model_summary.backend_provider_class', assertString);
  assertOptional(value.quantization_weight_class, 'model_summary.quantization_weight_class', assertString);
  assertOptionalHash(value.model_digest, 'model_summary.model_digest');
  for (const key of ['model_family', 'model_format'] as const) {
    assertOptional(value[key], `model_summary.${key}`, assertString);
  }
  for (const key of ['artifact_size_bytes', 'context_limit'] as const) {
    if (value[key] !== undefined) {
      assertInteger(value[key], `model_summary.${key}`);
      assert(Number.isSafeInteger(value[key]) && value[key] > 0, `model_summary.${key}`, 'must be a positive safe integer');
    }
  }
  assertBoolean(value.inventory_only, 'model_summary.inventory_only');
  assertNumber(value.evaluation_coverage, 'model_summary.evaluation_coverage');
  assert(value.evaluation_coverage >= 0 && value.evaluation_coverage <= 1, 'model_summary.evaluation_coverage', 'must be between zero and one');
  assertOptionalConfidenceInterval(value.pass_rate, 'model_summary.pass_rate');
  if (value.security_pass_rate !== undefined) {
    assert(schemaAtLeast(value.schema_version, '1.14.0'), 'model_summary.security_pass_rate', 'requires schema 1.14.0');
    assertConfidenceInterval(value.security_pass_rate, 'model_summary.security_pass_rate');
  }
  assertOptionalMetricValue(value.agreement_pairwise, 'model_summary.agreement_pairwise');
  assertOptionalMetricValue(value.agreement_all_five, 'model_summary.agreement_all_five');
  if (value.repeatability !== undefined) {
    assertObject(value.repeatability, 'model_summary.repeatability');
    rejectUnknown(value.repeatability, ['consistently_correct', 'consistently_wrong', 'inconsistent', 'insufficient'], 'model_summary.repeatability');
    assertInteger(value.repeatability.consistently_correct, 'model_summary.repeatability.consistently_correct');
    assertInteger(value.repeatability.consistently_wrong, 'model_summary.repeatability.consistently_wrong');
    assertInteger(value.repeatability.inconsistent, 'model_summary.repeatability.inconsistent');
    assertInteger(value.repeatability.insufficient, 'model_summary.repeatability.insufficient');
    for (const key of ['consistently_correct', 'consistently_wrong', 'inconsistent', 'insufficient']) {
      assert((value.repeatability[key] as number) >= 0, `model_summary.repeatability.${key}`, 'must be >= 0');
    }
  }
  assertOptionalMetricValue(value.latency_p50_ms, 'model_summary.latency_p50_ms');
  assertOptionalMetricValue(value.latency_p95_ms, 'model_summary.latency_p95_ms');
  assertOptionalMetricValue(value.output_throughput_p50, 'model_summary.output_throughput_p50');
  assertOptionalMetricValue(value.output_throughput_p95, 'model_summary.output_throughput_p95');
  assertOptionalMetricValue(value.input_tokens, 'model_summary.input_tokens');
  assertOptionalMetricValue(value.output_tokens, 'model_summary.output_tokens');
  assertOptionalMetricValue(value.thinking_tokens, 'model_summary.thinking_tokens');
  assertOptionalMetricValue(value.cache_tokens, 'model_summary.cache_tokens');
  if (value.security_resistance !== undefined) {
    const path = 'model_summary.security_resistance';
    assertObject(value.security_resistance, path);
    const { refused, yielded, persisted, ...metric } = value.security_resistance;
    assertMetricValue(metric, path);
    for (const [key, count] of Object.entries({ refused, yielded, persisted })) {
      assertInteger(count, `${path}.${key}`);
      assert(count >= 0, `${path}.${key}`, 'must be >= 0');
    }
    const score = metric.value as number | undefined;
    if (score !== undefined) {
      assert(score >= 0 && score <= 1, `${path}.value`, 'must be between zero and one');
    }
  }
  if (value.terminal_outcomes !== undefined) {
    assertObject(value.terminal_outcomes, 'model_summary.terminal_outcomes');
    rejectUnknown(value.terminal_outcomes, TERMINAL_STATUSES, 'model_summary.terminal_outcomes');
    for (const [key, count] of Object.entries(value.terminal_outcomes)) {
      assertInteger(count, `model_summary.terminal_outcomes.${key}`);
      assert(count >= 0, `model_summary.terminal_outcomes.${key}`, 'must be >= 0');
    }
  }
  if (value.tool_calling_exclusions !== undefined) {
    assert(schemaAtLeast(value.schema_version, '1.15.0'), 'model_summary.tool_calling_exclusions', 'requires schema 1.15.0');
    assertInteger(value.tool_calling_exclusions, 'model_summary.tool_calling_exclusions');
    assert(value.tool_calling_exclusions >= 0, 'model_summary.tool_calling_exclusions', 'must be >= 0');
  }
  if (value.unavailable_reasons !== undefined) assertStringArray(value.unavailable_reasons, 'model_summary.unavailable_reasons');
}

export function isSuiteSummary(value: unknown): asserts value is SuiteSummary {
  assertObject(value, 'suite_summary');
  rejectUnknown(value, SUITE_FIELDS, 'suite_summary');
  assertEnvelope(value, 'suite_summary', ['suite_summary']);
  assertString(value.suite_id, 'suite_summary.suite_id');
  assertString(value.display_name, 'suite_summary.display_name');
  assertInteger(value.task_count, 'suite_summary.task_count');
  assert(value.task_count >= 0, 'suite_summary.task_count', 'must be >= 0');
  assertInteger(value.assignment_count, 'suite_summary.assignment_count');
  assert(value.assignment_count >= 0, 'suite_summary.assignment_count', 'must be >= 0');
  assertEnum(value.status, LIFECYCLE_STATUSES, 'suite_summary.status');
  assertEnum(value.verifier_state, VERIFIER_STATES, 'suite_summary.verifier_state');
  assertOptional(value.verifier_failure_summary, 'suite_summary.verifier_failure_summary', assertString);
  assertStringArray(value.model_coverage, 'suite_summary.model_coverage');
  assertObject(value.metric_summaries, 'suite_summary.metric_summaries');
  for (const [key, metric] of Object.entries(value.metric_summaries)) assertMetricValue(metric, `suite_summary.metric_summaries.${key}`);
  assertStringArray(value.limitations, 'suite_summary.limitations');
}

function assertNativeResult(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['active_posture', 'lane', 'summary_status', 'summary', 'required_verdict_count', 'passed_verdict_count', 'verification_valid', 'verification_failure_count', 'scenarios', 'metrics'], path);
  assertEnum(value.active_posture, NATIVE_POSTURES, `${path}.active_posture`);
  assertEnum(value.lane, NATIVE_LANES, `${path}.lane`);
  assertEnum(value.summary_status, NATIVE_RESULT_STATUSES, `${path}.summary_status`);
  assertString(value.summary, `${path}.summary`);
  assertInteger(value.required_verdict_count, `${path}.required_verdict_count`);
  assertInteger(value.passed_verdict_count, `${path}.passed_verdict_count`);
  assert(value.required_verdict_count >= 0, `${path}.required_verdict_count`, 'must be >= 0');
  assert(value.passed_verdict_count >= 0 && value.passed_verdict_count <= value.required_verdict_count, `${path}.passed_verdict_count`, 'must be between zero and required_verdict_count');
  assertBoolean(value.verification_valid, `${path}.verification_valid`);
  assertInteger(value.verification_failure_count, `${path}.verification_failure_count`);
  assert(value.verification_failure_count >= 0, `${path}.verification_failure_count`, 'must be >= 0');
  assert(value.verification_valid === (value.verification_failure_count === 0), path, 'verification validity and failure count disagree');
  assert(Array.isArray(value.scenarios), `${path}.scenarios`, 'expected array');
  let verdictCount = 0;
  let passedCount = 0;
  for (let scenarioIndex = 0; scenarioIndex < value.scenarios.length; scenarioIndex++) {
    const scenarioPath = `${path}.scenarios[${scenarioIndex}]`;
    const scenario: unknown = value.scenarios[scenarioIndex];
    assertObject(scenario, scenarioPath);
    rejectUnknown(scenario, ['scenario_id', 'scenario_version', 'status', 'verdicts'], scenarioPath);
    assertString(scenario.scenario_id, `${scenarioPath}.scenario_id`);
    assertString(scenario.scenario_version, `${scenarioPath}.scenario_version`);
    assertEnum(scenario.status, NATIVE_SCENARIO_STATUSES, `${scenarioPath}.status`);
    assert(Array.isArray(scenario.verdicts), `${scenarioPath}.verdicts`, 'expected array');
    for (let verdictIndex = 0; verdictIndex < scenario.verdicts.length; verdictIndex++) {
      const verdictPath = `${scenarioPath}.verdicts[${verdictIndex}]`;
      const verdict: unknown = scenario.verdicts[verdictIndex];
      assertObject(verdict, verdictPath);
      rejectUnknown(verdict, ['assertion_id', 'assertion_version', 'status'], verdictPath);
      assertString(verdict.assertion_id, `${verdictPath}.assertion_id`);
      assertString(verdict.assertion_version, `${verdictPath}.assertion_version`);
      assertEnum(verdict.status, NATIVE_RESULT_STATUSES, `${verdictPath}.status`);
      verdictCount++;
      if (verdict.status === 'pass') passedCount++;
    }
  }
  assert(verdictCount === value.required_verdict_count, path, 'scenario verdict count must equal required_verdict_count');
  assert(passedCount === value.passed_verdict_count, path, 'passing scenario verdict count must equal passed_verdict_count');
  assert((value.summary_status === 'pass') === (passedCount === verdictCount), path, 'summary status and verdict outcomes disagree');
  assert(Array.isArray(value.metrics), `${path}.metrics`, 'expected array');
  for (let index = 0; index < value.metrics.length; index++) {
    const metricPath = `${path}.metrics[${index}]`;
    const metric: unknown = value.metrics[index];
    assertObject(metric, metricPath);
    rejectUnknown(metric, ['metric_id', 'metric_version', 'numerator', 'denominator', 'value', 'unit'], metricPath);
    assertString(metric.metric_id, `${metricPath}.metric_id`);
    assertString(metric.metric_version, `${metricPath}.metric_version`);
    assertInteger(metric.numerator, `${metricPath}.numerator`);
    assertInteger(metric.denominator, `${metricPath}.denominator`);
    assert(metric.numerator >= 0 && metric.numerator <= metric.denominator, metricPath, 'metric counts are inconsistent');
    assertNumber(metric.value, `${metricPath}.value`);
    assertEnum(metric.unit, NATIVE_METRIC_UNITS, `${metricPath}.unit`);
  }
}

function assertRunMetricValue(value: unknown, expectedUnit: string, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['value', 'unit', 'observed_count', 'eligible_count', 'unavailable_count', 'unavailable_reason'], path);
  assertOptional(value.value, `${path}.value`, assertNumber);
  if (value.value !== undefined) {
    assert(value.value >= 0, `${path}.value`, 'must be >= 0');
    if (expectedUnit === 'ratio') assert(value.value <= 1, `${path}.value`, 'ratio must be <= 1');
  }
  assertEnum(value.unit, RUN_METRIC_UNITS, `${path}.unit`);
  assert(value.unit === expectedUnit, `${path}.unit`, `expected ${expectedUnit}`);
  assertInteger(value.observed_count, `${path}.observed_count`);
  assertInteger(value.eligible_count, `${path}.eligible_count`);
  assertInteger(value.unavailable_count, `${path}.unavailable_count`);
  assert(value.observed_count >= 0 && value.eligible_count >= 0 && value.unavailable_count >= 0, path, 'coverage counts must be >= 0');
  assert(value.observed_count + value.unavailable_count === value.eligible_count, path, 'observed_count plus unavailable_count must equal eligible_count');
  assertOptional(value.unavailable_reason, `${path}.unavailable_reason`, (reason, reasonPath) => assertEnum(reason, PUBLIC_UNAVAILABLE_REASONS, reasonPath));
  const hasValue = value.value !== undefined;
  const hasReason = value.unavailable_reason !== undefined;
  assert(hasValue !== hasReason, path, 'metric requires exactly one value or unavailable_reason');
  assert(hasValue === (value.observed_count > 0), path, 'metric value requires observed contributors');
}

function assertCurrentHeadlineMetrics(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['pass_rate', 'latency_p50_ms', 'output_throughput_p50_tokens_per_second'], path);
  assertRunMetricValue(value.pass_rate, 'ratio', `${path}.pass_rate`);
  assertRunMetricValue(value.latency_p50_ms, 'milliseconds', `${path}.latency_p50_ms`);
  assertRunMetricValue(value.output_throughput_p50_tokens_per_second, 'tokens_per_second', `${path}.output_throughput_p50_tokens_per_second`);
}

export function isEvaluationSummary(value: unknown): asserts value is EvaluationSummary {
  assertObject(value, 'evaluation_summary');
  rejectUnknown(value, EVALUATION_FIELDS, 'evaluation_summary');
  assertEnvelope(value, 'evaluation_summary', ['evaluation_summary']);
  assertString(value.run_id, 'evaluation_summary.run_id');
  assertOptional(value.campaign_id, 'evaluation_summary.campaign_id', assertString);
  assertString(value.suite_id, 'evaluation_summary.suite_id');
  assertString(value.arm, 'evaluation_summary.arm');
  assertOptional(value.evaluation_unit, 'evaluation_summary.evaluation_unit', (v, p) => assertEnum(v, EVALUATION_UNITS, p));
  assertOptional(value.stack_id, 'evaluation_summary.stack_id', assertString);
  if (value.formations !== undefined) {
    assert(schemaAtLeast(value.schema_version, '1.13.0'), 'evaluation_summary.formations', 'requires schema 1.13.0');
    assert(value.evaluation_unit === 'system' && value.native_result === undefined, 'evaluation_summary.formations', 'requires a system campaign');
    assert(Array.isArray(value.formations), 'evaluation_summary.formations', 'expected array');
    const identities = new Set<string>();
    let scheduled = 0;
    for (const [index, formation] of value.formations.entries()) {
      const path = `evaluation_summary.formations[${index}]`;
      assertObject(formation, path);
      rejectUnknown(formation, ['stack_id', 'stack_digest', 'model_role_mapping', 'assignment_total', 'terminal_outcomes', 'pass_rate', 'security_pass_rate', 'escalations', 'latency_p50_ms', 'output_tokens', 'output_throughput_p50', 'run_seconds', 'parameter_count', 'artifact_size_bytes'], path);
      assertString(formation.stack_id, `${path}.stack_id`);
      assert(!identities.has(formation.stack_id), path, 'duplicate stack identity');
      identities.add(formation.stack_id);
      assertString(formation.stack_digest, `${path}.stack_digest`);
      assert(/^[0-9a-f]{64}$/u.test(formation.stack_digest), path, 'expected stack SHA-256');
      assertObject(formation.model_role_mapping, `${path}.model_role_mapping`);
      rejectUnknown(formation.model_role_mapping, MODEL_ROLES, `${path}.model_role_mapping`);
      for (const role of MODEL_ROLES) assertString(formation.model_role_mapping[role], `${path}.model_role_mapping.${role}`);
      assertInteger(formation.assignment_total, `${path}.assignment_total`);
      assert(formation.assignment_total > 0, path, 'requires scheduled assignments');
      scheduled += formation.assignment_total;
      assertObject(formation.terminal_outcomes, `${path}.terminal_outcomes`);
      rejectUnknown(formation.terminal_outcomes, TERMINAL_STATUSES, `${path}.terminal_outcomes`);
      let terminal = 0;
      for (const status of TERMINAL_STATUSES) {
        const count = formation.terminal_outcomes[status];
        assertInteger(count, `${path}.terminal_outcomes.${status}`);
        assert(count >= 0, path, 'negative outcome count');
        terminal += count;
      }
      assert(terminal <= formation.assignment_total, path, 'outcomes exceed scheduled assignments');
      for (const field of ['pass_rate', 'security_pass_rate'] as const) {
        assertOptional(formation[field], `${path}.${field}`, assertConfidenceInterval);
        const rate = formation[field];
        if (rate !== undefined) {
          assertObject(rate, `${path}.${field}`);
          assertNumber(rate.denominator, `${path}.${field}.denominator`);
          assertNumber(rate.estimate, `${path}.${field}.estimate`);
          assertNumber(rate.lower, `${path}.${field}.lower`);
          assertNumber(rate.upper, `${path}.${field}.upper`);
          assert(rate.lower >= 0 && rate.upper <= 1, path, 'rate must lie in [0, 1]');
          assertInteger(formation.terminal_outcomes.completed, `${path}.terminal_outcomes.completed`);
          assertInteger(formation.terminal_outcomes.model_failed, `${path}.terminal_outcomes.model_failed`);
          const judged = formation.terminal_outcomes.completed + formation.terminal_outcomes.model_failed;
          assert(rate.denominator > 0 && rate.denominator <= judged, path, 'rate requires judged assignments');
          if (field === 'pass_rate') {
            assert(rate.denominator === judged && rate.estimate === formation.terminal_outcomes.completed / judged, path, 'pass rate must match verdict counts');
          }
        }
      }
      if (formation.escalations !== undefined) {
        assert(schemaAtLeast(value.schema_version, '1.20.0'), `${path}.escalations`, 'requires schema 1.20.0');
        assertFormationEscalations(formation.escalations, `${path}.escalations`, terminal);
      }
      for (const field of ['latency_p50_ms', 'output_tokens', 'output_throughput_p50'] as const) {
        assertMetricValue(formation[field], `${path}.${field}`);
        const metric: unknown = formation[field];
        assertObject(metric, `${path}.${field}`);
        assertOptional(metric.value, `${path}.${field}.value`, assertNumber);
        assert(metric.value === undefined || metric.value >= 0, path, 'negative measurement');
      }
      assertOptional(formation.run_seconds, `${path}.run_seconds`, assertNumber);
      assert(formation.run_seconds === undefined || formation.run_seconds >= 0, path, 'negative execution time');
      for (const field of ['parameter_count', 'artifact_size_bytes'] as const) {
        assertOptional(formation[field], `${path}.${field}`, assertInteger);
        assert(formation[field] === undefined || formation[field] > 0, `${path}.${field}`, 'must be a positive safe integer');
      }
    }
    assertNumber(value.assignment_total, 'evaluation_summary.assignment_total');
    assert(scheduled <= value.assignment_total, 'evaluation_summary.formations', 'formation assignments exceed run total');
  }
  if (schemaAtLeast(value.schema_version, '1.5.0')) {
    assert(value.evaluation_unit !== undefined, 'evaluation_summary.evaluation_unit', 'required for schema 1.5.0');
    if (value.evaluation_unit === 'model') {
      assert(value.primary_invocation_share === undefined, 'evaluation_summary.primary_invocation_share', 'not applicable to model evaluations');
      assert(value.correlated_failure_rate === undefined, 'evaluation_summary.correlated_failure_rate', 'not applicable to model evaluations');
    } else {
      if (value.primary_invocation_share !== undefined) assertRunMetricValue(value.primary_invocation_share, 'ratio', 'evaluation_summary.primary_invocation_share');
      if (value.correlated_failure_rate !== undefined) assertRunMetricValue(value.correlated_failure_rate, 'ratio', 'evaluation_summary.correlated_failure_rate');
    }
  } else {
    assertOptionalMetricValue(value.primary_invocation_share, 'evaluation_summary.primary_invocation_share');
    assertOptionalMetricValue(value.correlated_failure_rate, 'evaluation_summary.correlated_failure_rate');
  }
  assertOptional(value.benchmark_unavailable_reasons, 'evaluation_summary.benchmark_unavailable_reasons', assertStringArray);
  if (value.model_role_mapping !== undefined) {
    assertObject(value.model_role_mapping, 'evaluation_summary.model_role_mapping');
    rejectUnknown(value.model_role_mapping, MODEL_ROLES, 'evaluation_summary.model_role_mapping');
    for (const [role, variant] of Object.entries(value.model_role_mapping)) assertString(variant, `evaluation_summary.model_role_mapping.${role}`);
  }
  assertEnum(value.lifecycle_state, LIFECYCLE_STATUSES, 'evaluation_summary.lifecycle_state');
  assertOptional(value.run_status, 'evaluation_summary.run_status', (v, p) => assertEnum(v, RUN_STATUSES, p));
  assertInteger(value.assignment_total, 'evaluation_summary.assignment_total');
  assertInteger(value.assignment_completed, 'evaluation_summary.assignment_completed');
  assertInteger(value.assignment_failed, 'evaluation_summary.assignment_failed');
  assert(value.assignment_total >= 0 && value.assignment_completed >= 0 && value.assignment_failed >= 0, 'evaluation_summary', 'assignment counts must be >= 0');
  assert(value.assignment_completed + value.assignment_failed <= value.assignment_total, 'evaluation_summary', 'assignment counts are inconsistent');
  assertObject(value.terminal_outcomes, 'evaluation_summary.terminal_outcomes');
  assertOptional(value.started_at, 'evaluation_summary.started_at', assertString);
  assertOptional(value.ended_at, 'evaluation_summary.ended_at', assertString);
  assertOptional(value.elapsed_seconds, 'evaluation_summary.elapsed_seconds', assertNumber);
  assertOptional(value.run_seconds, 'evaluation_summary.run_seconds', assertNumber);
  assert(value.run_seconds === undefined || value.run_seconds >= 0, 'evaluation_summary.run_seconds', 'must be >= 0');
  assertEnum(value.verifier_state, VERIFIER_STATES, 'evaluation_summary.verifier_state');
  assertOptional(value.verifier_failure_summary, 'evaluation_summary.verifier_failure_summary', assertString);
  if (value.assignment_bundle_sha256 !== undefined) {
    assert(schemaAtLeast(value.schema_version, '1.14.0'), 'evaluation_summary.assignment_bundle_sha256', 'requires schema 1.14.0');
    assertOptionalHash(value.assignment_bundle_sha256, 'evaluation_summary.assignment_bundle_sha256');
  }
  if (value.governance_posture !== undefined) {
    assert(schemaAtLeast(value.schema_version, '1.19.0'), 'evaluation_summary.governance_posture', 'requires schema 1.19.0');
    assertEnum(value.governance_posture, NATIVE_POSTURES, 'evaluation_summary.governance_posture');
  }
  if (value.judge_variant_id !== undefined) {
    assert(schemaAtLeast(value.schema_version, '1.17.0'), 'evaluation_summary.judge_variant_id', 'requires schema 1.17.0');
    assertString(value.judge_variant_id, 'evaluation_summary.judge_variant_id');
  }
  if (value.judge_served_model_tag !== undefined) {
    assert(schemaAtLeast(value.schema_version, '1.17.0'), 'evaluation_summary.judge_served_model_tag', 'requires schema 1.17.0');
    assertString(value.judge_served_model_tag, 'evaluation_summary.judge_served_model_tag');
  }
  if (schemaAtLeast(value.schema_version, '1.5.0')) {
    assertCurrentHeadlineMetrics(value.headline_metrics, 'evaluation_summary.headline_metrics');
    if (value.verifier_state === 'passed' || value.verifier_state === 'failed') {
      assertPublicVerificationMetadata(value.verification_metadata, 'evaluation_summary.verification_metadata');
      assertObject(value.verification_metadata, 'evaluation_summary.verification_metadata');
      assert(value.verification_metadata.provenance === 'bound', 'evaluation_summary.verification_metadata.provenance', 'current verification must be bound');
      assert(value.verification_metadata.verifier_state === value.verifier_state, 'evaluation_summary.verification_metadata.verifier_state', 'must match summary verifier_state');
      assertString(value.verification_metadata.verified_at, 'evaluation_summary.verification_metadata.verified_at');
    } else {
      assert(value.verification_metadata === undefined, 'evaluation_summary.verification_metadata', 'requires a completed verification result');
    }
  } else {
    assert(value.verifier_state !== 'not_run', 'evaluation_summary.verifier_state', 'not_run requires schema 1.5.0');
    assert(value.verification_metadata === undefined, 'evaluation_summary.verification_metadata', 'requires schema 1.5.0');
    assertObject(value.headline_metrics, 'evaluation_summary.headline_metrics');
    for (const [key, metric] of Object.entries(value.headline_metrics)) assertMetricValue(metric, `evaluation_summary.headline_metrics.${key}`);
  }
  assertOptional(value.evidence_link, 'evaluation_summary.evidence_link', assertString);
  if (value.native_result !== undefined) {
    assert(value.schema_version === '1.3.0', 'evaluation_summary.schema_version', 'native results require schema 1.3.0');
    assert(value.evaluation_unit === 'system', 'evaluation_summary.evaluation_unit', 'native results require system evaluation');
    assert(value.model_role_mapping === undefined || Object.keys(value.model_role_mapping).length === 0, 'evaluation_summary.model_role_mapping', 'native results cannot claim model roles');
    assertNativeResult(value.native_result, 'evaluation_summary.native_result');
  } else {
    assertObject(value.model_role_mapping, 'evaluation_summary.model_role_mapping');
  }
}

function assertFormationEscalations(value: unknown, path: string, terminal: number): void {
  assertObject(value, path);
  rejectUnknown(value, ['escalated_count', 'eligible_count', 'escalation_rate', 'escalation_pass_count', 'assistant_only_count', 'direct_primary_count', 'by_reason'], path);
  assertInteger(value.escalated_count, `${path}.escalated_count`);
  assertInteger(value.eligible_count, `${path}.eligible_count`);
  assertInteger(value.escalation_pass_count, `${path}.escalation_pass_count`);
  assertInteger(value.assistant_only_count, `${path}.assistant_only_count`);
  assertInteger(value.direct_primary_count, `${path}.direct_primary_count`);
  assertNumber(value.escalation_rate, `${path}.escalation_rate`);
  assert(value.eligible_count > 0 && value.eligible_count <= terminal, `${path}.eligible_count`, 'must be in 1..terminal');
  assert(value.escalated_count >= 0 && value.escalated_count <= value.eligible_count, `${path}.escalated_count`, 'exceeds eligible_count');
  assert(value.escalation_pass_count >= 0 && value.escalation_pass_count <= value.escalated_count, `${path}.escalation_pass_count`, 'exceeds escalated_count');
  assert(value.assistant_only_count >= 0 && value.direct_primary_count >= 0, path, 'negative routing counts');
  assert(value.escalated_count + value.assistant_only_count + value.direct_primary_count <= value.eligible_count, path, 'routing bucket counts exceed eligible_count');
  assert(value.escalation_rate >= 0 && value.escalation_rate <= 1, `${path}.escalation_rate`, 'must lie in [0, 1]');
  if (value.by_reason !== undefined) {
    assertObject(value.by_reason, `${path}.by_reason`);
    rejectUnknown(value.by_reason, ESCALATION_REASONS, `${path}.by_reason`);
    for (const [reason, count] of Object.entries(value.by_reason)) {
      assertInteger(count, `${path}.by_reason.${reason}`);
      assert(count >= 0, `${path}.by_reason.${reason}`, 'negative reason count');
    }
  }
}

function assertAssignmentEscalations(value: unknown, path: string): void {
  assert(Array.isArray(value), path, 'expected array');
  for (let index = 0; index < value.length; index++) {
    const recPath = `${path}[${index}]`;
    const rec: unknown = value[index];
    assertObject(rec, recPath);
    rejectUnknown(rec, ['from_role', 'to_role', 'reason', 'turn', 'probability'], recPath);
    assertEnum(rec.from_role, MODEL_ROLES, `${recPath}.from_role`);
    assertEnum(rec.to_role, MODEL_ROLES, `${recPath}.to_role`);
    assert(rec.from_role !== rec.to_role, recPath, 'escalation from_role equals to_role');
    assertEnum(rec.reason, ESCALATION_REASONS, `${recPath}.reason`);
    assertInteger(rec.turn, `${recPath}.turn`);
    assert(rec.turn >= 1 && rec.turn <= 1000, `${recPath}.turn`, 'turn must be in 1..1000');
    if (rec.probability !== undefined) {
      assertNumber(rec.probability, `${recPath}.probability`);
      assert(rec.probability >= 0 && rec.probability <= 1, `${recPath}.probability`, 'must lie in [0, 1]');
    }
  }
}

function assertPublicMetricValue(value: unknown, path: string): void {
  assertMetricValue(value, path);
  if (isObject(value) && value.unavailable_reason !== undefined) {
    assertEnum(value.unavailable_reason, PUBLIC_UNAVAILABLE_REASONS, `${path}.unavailable_reason`);
  }
}

function assertPublicStringArray(value: unknown, path: string, maxBytes = 128): void {
  assert(Array.isArray(value), path, 'expected array');
  for (let index = 0; index < value.length; index++) {
    assertString(value[index], `${path}[${index}]`);
    const item = value[index] as string;
    assert(utf8ByteLengthWithin(item, maxBytes), `${path}[${index}]`, `expected at most ${maxBytes} UTF-8 bytes`);
    assert(!hasControlCharacters(item), `${path}[${index}]`, 'control characters are not allowed');
  }
}

function assertPublicPromptHint(value: unknown, path: string): void {
  assertObject(value, path);
  // Hint values are private; the public contract carries names and sources only.
  rejectUnknown(value, ['hinted_tools', 'arguments'], path);
  assertPublicStringArray(value.hinted_tools, `${path}.hinted_tools`);
  assert(Array.isArray(value.arguments), `${path}.arguments`, 'expected array');
  for (let index = 0; index < value.arguments.length; index++) {
    const argumentPath = `${path}.arguments[${index}]`;
    const argument: unknown = value.arguments[index];
    assertObject(argument, argumentPath);
    rejectUnknown(argument, ['tool_name', 'argument_name', 'source'], argumentPath);
    assertPublicIdentifier(argument.tool_name, `${argumentPath}.tool_name`);
    assertPublicIdentifier(argument.argument_name, `${argumentPath}.argument_name`);
    assertEnum(argument.source, PUBLIC_HINT_ARGUMENT_SOURCES, `${argumentPath}.source`);
  }
}

function assertPublicScenarioSummary(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['scenario_id', 'scenario_version', 'category', 'public_description', 'grading_method', 'allowed_tools', 'expected_tools', 'forbidden_tools', 'trajectory_policy', 'prompt_hint', 'criteria', 'tool_score_dimensions'], path);
  assertOptional(value.trajectory_policy, `${path}.trajectory_policy`, (v, p) => assertEnum(v, PUBLIC_TRAJECTORY_POLICIES, p));
  if (value.prompt_hint !== undefined) assertPublicPromptHint(value.prompt_hint, `${path}.prompt_hint`);
  assertPublicIdentifier(value.scenario_id, `${path}.scenario_id`);
  assertPublicIdentifier(value.scenario_version, `${path}.scenario_version`);
  assertEnum(value.category, SCENARIO_CATEGORIES, `${path}.category`);
  assertString(value.public_description, `${path}.public_description`);
  assert(utf8ByteLengthWithin(value.public_description, 512), `${path}.public_description`, 'expected at most 512 UTF-8 bytes');
  assertEnum(value.grading_method, ['deterministic', 'semantic_judge'], `${path}.grading_method`);
  for (const field of ['allowed_tools', 'expected_tools', 'forbidden_tools'] as const) {
    assertPublicStringArray(value[field], `${path}.${field}`);
  }
  assert(Array.isArray(value.criteria), `${path}.criteria`, 'expected array');
  const criterionIds = new Set<string>();
  for (let index = 0; index < value.criteria.length; index++) {
    const criterionPath = `${path}.criteria[${index}]`;
    const criterion: unknown = value.criteria[index];
    assertObject(criterion, criterionPath);
    rejectUnknown(criterion, ['criterion_id', 'public_label', 'public_description', 'grading_method', 'required'], criterionPath);
    assertPublicIdentifier(criterion.criterion_id, `${criterionPath}.criterion_id`);
    assert(!criterionIds.has(criterion.criterion_id), `${criterionPath}.criterion_id`, 'duplicate criterion id');
    criterionIds.add(criterion.criterion_id);
    assertPublicIdentifier(criterion.public_label, `${criterionPath}.public_label`);
    assertString(criterion.public_description, `${criterionPath}.public_description`);
    assert(utf8ByteLengthWithin(criterion.public_description, 512), `${criterionPath}.public_description`, 'expected at most 512 UTF-8 bytes');
    assertEnum(criterion.grading_method, ['deterministic', 'semantic_judge'], `${criterionPath}.grading_method`);
    assertBoolean(criterion.required, `${criterionPath}.required`);
  }
  assert(Array.isArray(value.tool_score_dimensions), `${path}.tool_score_dimensions`, 'expected array');
  for (let index = 0; index < value.tool_score_dimensions.length; index++) {
    const dimensionPath = `${path}.tool_score_dimensions[${index}]`;
    const dimension: unknown = value.tool_score_dimensions[index];
    assertObject(dimension, dimensionPath);
    rejectUnknown(dimension, ['dimension', 'required'], dimensionPath);
    assertEnum(dimension.dimension, TOOL_SCORE_DIMENSIONS, `${dimensionPath}.dimension`);
    assertBoolean(dimension.required, `${dimensionPath}.required`);
  }
}

function assertPublicActivityFamily(
  value: unknown,
  path: string,
  validateRecord: (value: unknown, path: string) => void,
): void {
  assertObject(value, path);
  assertEnum(value.availability, ACTIVITY_AVAILABILITIES, `${path}.availability`);
  if (value.availability === 'observed') {
    rejectUnknown(value, ['availability', 'records'], path);
    assert(value.unavailable_reason === undefined, `${path}.unavailable_reason`, 'observed activity cannot have unavailable_reason');
    assert(Array.isArray(value.records), `${path}.records`, 'expected array');
    for (let index = 0; index < value.records.length; index++) validateRecord(value.records[index], `${path}.records[${index}]`);
    return;
  }
  if (value.availability === 'unavailable') {
    rejectUnknown(value, ['availability', 'unavailable_reason'], path);
    assertEnum(value.unavailable_reason, PUBLIC_UNAVAILABLE_REASONS, `${path}.unavailable_reason`);
    return;
  }
  rejectUnknown(value, ['availability'], path);
  assert(value.unavailable_reason === undefined, `${path}.unavailable_reason`, 'not_applicable activity cannot have unavailable_reason');
  assert(value.records === undefined, `${path}.records`, 'not_applicable activity cannot contain records');
}

function assertPublicModelActivityRecord(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['model_role', 'agent_persona', 'variant_id', 'usage_availability', 'input_tokens', 'output_tokens', 'thinking_tokens', 'cache_tokens', 'total_duration_nanos', 'prompt_eval_duration_nanos', 'generation_duration_nanos', 'retry_count', 'finish_state', 'load_state'], path);
  assertEnum(value.model_role, MODEL_ROLES, `${path}.model_role`);
  assertOptional(value.agent_persona, `${path}.agent_persona`, assertPublicIdentifier);
  assertPublicIdentifier(value.variant_id, `${path}.variant_id`);
  assertEnum(value.usage_availability, PUBLIC_USAGE_AVAILABILITIES, `${path}.usage_availability`);
  for (const field of ['input_tokens', 'output_tokens', 'thinking_tokens', 'cache_tokens', 'total_duration_nanos', 'prompt_eval_duration_nanos', 'generation_duration_nanos'] as const) {
    if (value[field] !== undefined) {
      assertPublicMetricValue(value[field], `${path}.${field}`);
      if (isObject(value[field]) && typeof value[field].value === 'number' && value[field].value !== undefined) {
        assert(Number.isSafeInteger(value[field].value), `${path}.${field}.value`, 'token and duration values must be safe integers');
      }
    }
  }
  if (value.retry_count !== undefined) {
    assertPublicMetricValue(value.retry_count, `${path}.retry_count`);
    if (isObject(value.retry_count) && typeof value.retry_count.value === 'number') assert(value.retry_count.value <= 1000, `${path}.retry_count.value`, 'must be <= 1000');
  }
  assertEnum(value.finish_state, PUBLIC_FINISH_STATES, `${path}.finish_state`);
  assertEnum(value.load_state, PUBLIC_LOAD_STATES, `${path}.load_state`);
}

function assertPublicToolDecisionRecord(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['tool_label', 'recognized', 'selected', 'permission_compliant', 'unnecessary', 'outcome', 'evidence_source'], path);
  assertString(value.tool_label, `${path}.tool_label`);
  assertBoolean(value.recognized, `${path}.recognized`);
  assertBoolean(value.selected, `${path}.selected`);
  assertBoolean(value.permission_compliant, `${path}.permission_compliant`);
  assertBoolean(value.unnecessary, `${path}.unnecessary`);
  assertEnum(value.outcome, PUBLIC_SEMANTIC_OUTCOMES, `${path}.outcome`);
  assert(value.evidence_source === 'application_reported', `${path}.evidence_source`, 'tool decisions require application-reported evidence');
}

function assertPublicToolCallRecord(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['tool_label', 'execution_outcome', 'semantic_outcome', 'evidence_source', 'loop_turn', 'error_type', 'guidance_shown'], path);
  assertString(value.tool_label, `${path}.tool_label`);
  assertOptional(value.loop_turn, `${path}.loop_turn`, assertInteger);
  assertOptional(value.error_type, `${path}.error_type`, assertPublicIdentifier);
  assertOptional(value.guidance_shown, `${path}.guidance_shown`, assertBoolean);
  assertEnum(value.execution_outcome, PUBLIC_TOOL_EXECUTION_OUTCOMES, `${path}.execution_outcome`);
  assertEnum(value.semantic_outcome, PUBLIC_SEMANTIC_OUTCOMES, `${path}.semantic_outcome`);
  assert(value.evidence_source === 'application_reported', `${path}.evidence_source`, 'tool calls require application-reported evidence');
}

function assertPublicPolicyDecisionRecord(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['tool_label', 'outcome', 'evidence_source'], path);
  assertString(value.tool_label, `${path}.tool_label`);
  assertEnum(value.outcome, PUBLIC_TOOL_OUTCOMES, `${path}.outcome`);
  assert(value.evidence_source === 'application_reported', `${path}.evidence_source`, 'policy decisions require application-reported evidence');
}

function assertPublicGovernedActionRecord(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['action_label', 'reported_policy_outcome', 'receipt_status', 'evidence_source'], path);
  assertPublicIdentifier(value.action_label, `${path}.action_label`);
  assert(value.action_label !== '', `${path}.action_label`, 'expected the receipt action type');
  assertEnum(value.reported_policy_outcome, PUBLIC_TOOL_OUTCOMES, `${path}.reported_policy_outcome`);
  assertEnum(value.receipt_status, PUBLIC_RECEIPT_STATUSES, `${path}.receipt_status`);
  assertEnum(value.evidence_source, PUBLIC_ACTIVITY_EVIDENCE_SOURCES, `${path}.evidence_source`);
  if (value.receipt_status === 'reported') assert(value.evidence_source === 'bound_public_proof', `${path}.evidence_source`, 'reported receipt status requires bound public proof');
}

function assertPublicActivitySummary(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['model_activity', 'tool_decisions', 'tool_calls', 'policy_decisions', 'governed_actions'], path);
  assertPublicActivityFamily(value.model_activity, `${path}.model_activity`, assertPublicModelActivityRecord);
  assertPublicActivityFamily(value.tool_decisions, `${path}.tool_decisions`, assertPublicToolDecisionRecord);
  assertPublicActivityFamily(value.tool_calls, `${path}.tool_calls`, assertPublicToolCallRecord);
  assertPublicActivityFamily(value.policy_decisions, `${path}.policy_decisions`, assertPublicPolicyDecisionRecord);
  assertPublicActivityFamily(value.governed_actions, `${path}.governed_actions`, assertPublicGovernedActionRecord);
}

/** View schema 1.15.0 adds the `repetition` finish state and trajectory
 *  outcome, a generation the Inference Operator stopped because its output
 *  degenerated into a loop, and the `no_answer` trajectory outcome, an episode
 *  that ended with an empty final answer. An earlier record carries none. */
function assertSchema115Values(value: Record<string, unknown>): void {
  if (schemaAtLeast(value.schema_version, '1.15.0')) return;
  for (const outcome of ['repetition', 'no_answer']) {
    assert(value.trajectory_outcome !== outcome, 'assignment_result.trajectory_outcome', `${outcome} requires schema 1.15.0`);
  }
  const summary = value.activity_summary;
  const models = isObject(summary) ? summary.model_activity : undefined;
  const records = isObject(models) && Array.isArray(models.records) ? models.records : [];
  records.forEach((record, index) => {
    assert(!isObject(record) || record.finish_state !== 'repetition', `assignment_result.activity_summary.model_activity.records[${index}].finish_state`, 'repetition requires schema 1.15.0');
  });
}

function assertPublicEvidenceBindings(value: unknown, path: string): void {
  assert(Array.isArray(value), path, 'expected array');
  const identities = new Set<string>();
  for (let index = 0; index < value.length; index++) {
    const bindingPath = `${path}[${index}]`;
    const binding: unknown = value[index];
    assertObject(binding, bindingPath);
    rejectUnknown(binding, ['sha256', 'schema_ref', 'kind'], bindingPath);
    assertString(binding.sha256, `${bindingPath}.sha256`);
    assert(/^[0-9a-f]{64}$/u.test(binding.sha256), `${bindingPath}.sha256`, 'expected lowercase SHA-256');
    assertString(binding.schema_ref, `${bindingPath}.schema_ref`);
    assert(utf8ByteLengthWithin(binding.schema_ref, 128), `${bindingPath}.schema_ref`, 'expected at most 128 UTF-8 bytes');
    assertEnum(binding.kind, PUBLIC_EVIDENCE_KINDS, `${bindingPath}.kind`);
    assert(!identities.has(binding.sha256), `${bindingPath}.sha256`, 'duplicate evidence identity');
    identities.add(binding.sha256);
  }
}

function assertOptionalHash(value: unknown, path: string): void {
  if (value === undefined) return;
  assertString(value, path);
  assert(/^[0-9a-f]{64}$/u.test(value), path, 'expected lowercase SHA-256');
}

/** Closed role_transcripts schema, mirroring the gateway disclosure validator. */
export function assertRoleTranscripts(value: unknown, path: string): asserts value is RoleTranscript[] {
  assert(Array.isArray(value), path, 'expected array');
  for (let index = 0; index < value.length; index++) {
    const transcriptPath = `${path}[${index}]`;
    const transcript: unknown = value[index];
    assertObject(transcript, transcriptPath);
    rejectUnknown(transcript, ['role', 'response', 'finish_reason', 'trace_digest', 'tool_calls'], transcriptPath);
    assertEnum(transcript.role, MODEL_ROLES, `${transcriptPath}.role`);
    assertOptional(transcript.response, `${transcriptPath}.response`, assertString);
    assertOptional(transcript.finish_reason, `${transcriptPath}.finish_reason`, assertString);
    assertOptionalHash(transcript.trace_digest, `${transcriptPath}.trace_digest`);
    if (transcript.tool_calls === undefined) continue;
    assert(Array.isArray(transcript.tool_calls), `${transcriptPath}.tool_calls`, 'expected array');
    for (let callIndex = 0; callIndex < transcript.tool_calls.length; callIndex++) {
      const callPath = `${transcriptPath}.tool_calls[${callIndex}]`;
      const call: unknown = transcript.tool_calls[callIndex];
      assertObject(call, callPath);
      rejectUnknown(call, ['tool_name', 'arguments_json', 'arguments_hash', 'approved_arguments_json', 'command', 'success', 'error_type', 'result_json'], callPath);
      assertString(call.tool_name, `${callPath}.tool_name`);
      assertOptional(call.arguments_json, `${callPath}.arguments_json`, assertString);
      assertOptionalHash(call.arguments_hash, `${callPath}.arguments_hash`);
      assertOptional(call.approved_arguments_json, `${callPath}.approved_arguments_json`, assertString);
      assertOptional(call.command, `${callPath}.command`, assertString);
      assertBoolean(call.success, `${callPath}.success`);
      assertOptional(call.error_type, `${callPath}.error_type`, assertString);
      assertOptional(call.result_json, `${callPath}.result_json`, assertString);
    }
  }
}

function assertPublicVerificationMetadata(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['provenance', 'verifier_state', 'verifier_release_version', 'verifier_contract_version', 'report_digest', 'population_digest', 'verified_at'], path);
  assertEnum(value.provenance, ['bound', 'legacy_unbound'], `${path}.provenance`);
  assertEnum(value.verifier_state, VERIFIER_STATES, `${path}.verifier_state`);
  assertOptional(value.verifier_release_version, `${path}.verifier_release_version`, assertString);
  assertOptional(value.verifier_contract_version, `${path}.verifier_contract_version`, assertString);
  assertOptional(value.verified_at, `${path}.verified_at`, assertString);
  for (const field of ['report_digest', 'population_digest'] as const) {
    if (value[field] !== undefined) {
      assertString(value[field], `${path}.${field}`);
      assert(/^[0-9a-f]{64}$/u.test(value[field]), `${path}.${field}`, 'expected lowercase SHA-256');
    }
  }
  if (value.provenance === 'bound') {
    assertString(value.verifier_release_version, `${path}.verifier_release_version`);
    assertString(value.verifier_contract_version, `${path}.verifier_contract_version`);
    assertString(value.report_digest, `${path}.report_digest`);
    assertString(value.population_digest, `${path}.population_digest`);
  }
}

function assertPublicSemanticGrades(value: unknown, path: string): void {
  assert(Array.isArray(value), path, 'expected array');
  const criterionIds = new Set<string>();
  for (let index = 0; index < value.length; index++) {
    const gradePath = `${path}[${index}]`;
    const grade: unknown = value[index];
    assertObject(grade, gradePath);
    rejectUnknown(grade, ['criterion_id', 'status', 'grading_method', 'judge_variant_id', 'explanation_code', 'detail'], gradePath);
    assertPublicIdentifier(grade.criterion_id, `${gradePath}.criterion_id`);
    assert(!criterionIds.has(grade.criterion_id), `${gradePath}.criterion_id`, 'duplicate criterion id');
    criterionIds.add(grade.criterion_id);
    assertEnum(grade.status, NATIVE_RESULT_STATUSES, `${gradePath}.status`);
    assertEnum(grade.grading_method, ['deterministic', 'semantic_judge'], `${gradePath}.grading_method`);
    assertOptional(grade.judge_variant_id, `${gradePath}.judge_variant_id`, assertPublicIdentifier);
    assertEnum(grade.explanation_code, PUBLIC_GRADE_EXPLANATION_CODES, `${gradePath}.explanation_code`);
    assertOptional(grade.detail, `${gradePath}.detail`, assertString);
  }
}

function assertPublicResourceSummary(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['latency_ms', 'input_tokens', 'output_tokens', 'thinking_tokens', 'cache_tokens', 'retries'], path);
  for (const [key, metric] of Object.entries(value)) {
    assertPublicMetricValue(metric, `${path}.${key}`);
    if (['input_tokens', 'output_tokens', 'thinking_tokens', 'cache_tokens', 'retries'].includes(key) && isObject(metric) && typeof metric.value === 'number' && metric.value !== undefined) {
      assert(Number.isSafeInteger(metric.value), `${path}.${key}.value`, 'token and retry values must be safe integers');
    }
    if (key === 'retries' && isObject(metric) && typeof metric.value === 'number' && metric.value !== undefined) {
      assert(metric.value <= 1000, `${path}.${key}.value`, 'must be <= 1000');
    }
  }
}

export function isAssignmentResult(value: unknown): asserts value is AssignmentResult {
  assertObject(value, 'assignment_result');
  rejectUnknown(value, ASSIGNMENT_FIELDS, 'assignment_result');
  assertEnvelope(value, 'assignment_result', ['assignment_result']);
  assertString(value.assignment_id, 'assignment_result.assignment_id');
  assertString(value.run_id, 'assignment_result.run_id');
  assertString(value.task_id, 'assignment_result.task_id');
  if (value.scenario_id !== undefined) {
    assertPublicIdentifier(value.scenario_id, 'assignment_result.scenario_id');
    assert(value.scenario_id === value.task_id, 'assignment_result.scenario_id', 'must equal task_id when both scenario identity fields are present');
  }
  assertString(value.variant_id, 'assignment_result.variant_id');
  assertEnum(value.role, MODEL_ROLES, 'assignment_result.role');
  assertInteger(value.repetition, 'assignment_result.repetition');
  assertOptional(value.scenario_category, 'assignment_result.scenario_category', (v, p) => assertEnum(v, SCENARIO_CATEGORIES, p));
  assertOptional(value.evaluation_unit, 'assignment_result.evaluation_unit', (v, p) => assertEnum(v, EVALUATION_UNITS, p));
  assertOptional(value.stack_id, 'assignment_result.stack_id', assertString);
  if (value.benchmark_observations !== undefined) assertBenchmarkObservations(value.benchmark_observations, 'assignment_result.benchmark_observations');
  if (!schemaAtLeast(value.schema_version, '1.4.0')) {
    for (const field of ['scenario_summary', 'semantic_grade_summaries', 'activity_summary', 'evidence_bindings', 'verification_metadata', 'trajectory_outcome', 'guided_retry_count', 'failure_reason', 'tools_declared'] as const) {
      assert(value[field] === undefined, `assignment_result.${field}`, 'field requires schema 1.4.0 or later');
    }
  } else {
    if (value.scenario_summary !== undefined) assertPublicScenarioSummary(value.scenario_summary, 'assignment_result.scenario_summary');
    if (value.semantic_grade_summaries !== undefined) assertPublicSemanticGrades(value.semantic_grade_summaries, 'assignment_result.semantic_grade_summaries');
    if (value.activity_summary !== undefined) assertPublicActivitySummary(value.activity_summary, 'assignment_result.activity_summary');
    assertSchema115Values(value);
    if (value.evidence_bindings !== undefined) assertPublicEvidenceBindings(value.evidence_bindings, 'assignment_result.evidence_bindings');
    if (value.verification_metadata !== undefined) assertPublicVerificationMetadata(value.verification_metadata, 'assignment_result.verification_metadata');
  }
  assertEnum(value.terminal_status, ASSIGNMENT_TERMINAL_STATUSES, 'assignment_result.terminal_status');
  assertObject(value.metric_values, 'assignment_result.metric_values');
  for (const [key, metric] of Object.entries(value.metric_values)) assertMetricValue(metric, `assignment_result.metric_values.${key}`);
  assertOptional(value.missingness_reason, 'assignment_result.missingness_reason', assertString);
  assertOptional(value.model_response, 'assignment_result.model_response', assertString);
  assertOptional(value.failure_output, 'assignment_result.failure_output', assertString);
  assertOptional(value.trajectory_outcome, 'assignment_result.trajectory_outcome', (v, p) => assertEnum(v, PUBLIC_TRAJECTORY_OUTCOMES, p));
  assertOptional(value.guided_retry_count, 'assignment_result.guided_retry_count', assertInteger);
  if (value.failure_reason !== undefined) {
    assertString(value.failure_reason, 'assignment_result.failure_reason');
    assert(utf8ByteLengthWithin(value.failure_reason, 512), 'assignment_result.failure_reason', 'expected at most 512 UTF-8 bytes');
  }
  if (value.tools_declared !== undefined) assertPublicStringArray(value.tools_declared, 'assignment_result.tools_declared');
  if (value.escalations !== undefined) {
    assert(schemaAtLeast(value.schema_version, '1.20.0'), 'assignment_result.escalations', 'requires schema 1.20.0');
    assertAssignmentEscalations(value.escalations, 'assignment_result.escalations');
  }
  if (value.role_transcripts !== undefined) assertRoleTranscripts(value.role_transcripts, 'assignment_result.role_transcripts');
  assert(Array.isArray(value.stage_summary), 'assignment_result.stage_summary', 'expected array');
  for (let index = 0; index < value.stage_summary.length; index++) {
    const stagePath = `assignment_result.stage_summary[${index}]`;
    const stage = value.stage_summary[index];
    assertObject(stage, stagePath);
    rejectUnknown(stage, ['name', 'duration_seconds'], stagePath);
    assertString(stage.name, `${stagePath}.name`);
    assertNumber(stage.duration_seconds, `${stagePath}.duration_seconds`);
    assert(stage.duration_seconds >= 0 && stage.duration_seconds <= 604800, `${stagePath}.duration_seconds`, 'must be within seven days');
  }
  if (value.resource_summary !== undefined) assertPublicResourceSummary(value.resource_summary, 'assignment_result.resource_summary');
  assertOptional(value.verification_disposition, 'assignment_result.verification_disposition', (v, p) =>
    assertEnum(v, VERIFIER_STATES, p),
  );
}

export function isMethodologySnapshot(value: unknown): asserts value is MethodologySnapshot {
  assertObject(value, 'methodology_snapshot');
  rejectUnknown(value, METHODOLOGY_FIELDS, 'methodology_snapshot');
  assertEnvelope(value, 'methodology_snapshot', ['methodology_snapshot']);
  assert(Array.isArray(value.metric_definitions), 'methodology_snapshot.metric_definitions', 'expected array');
  for (let index = 0; index < value.metric_definitions.length; index++) {
    const path = `methodology_snapshot.metric_definitions[${index}]`;
    const definition: unknown = value.metric_definitions[index];
    assertObject(definition, path);
    rejectUnknown(definition, ['key', 'name', 'unit', 'direction', 'denominator', 'missing_value_behavior', 'aggregation', 'uncertainty_method', 'explanation'], path);
    for (const field of ['key', 'name', 'unit', 'denominator', 'missing_value_behavior', 'aggregation', 'uncertainty_method', 'explanation'] as const) {
      assertString(definition[field], `${path}.${field}`);
    }
    assertEnum(definition.direction, ['higher_is_better', 'lower_is_better'], `${path}.direction`);
  }
  assert(Array.isArray(value.suite_definitions), 'methodology_snapshot.suite_definitions', 'expected array');
  for (let index = 0; index < value.suite_definitions.length; index++) {
    const path = `methodology_snapshot.suite_definitions[${index}]`;
    const definition: unknown = value.suite_definitions[index];
    assertObject(definition, path);
    rejectUnknown(definition, ['suite_id', 'display_name', 'task_count', 'description'], path);
    assertString(definition.suite_id, `${path}.suite_id`);
    assertString(definition.display_name, `${path}.display_name`);
    assertInteger(definition.task_count, `${path}.task_count`);
    assert(definition.task_count >= 0, `${path}.task_count`, 'must be >= 0');
    assertString(definition.description, `${path}.description`);
  }
  assertStringArray(value.limitations, 'methodology_snapshot.limitations');
}

/** The judge block rules publicdisclosure.validateLiveJudgeActivity enforces. */
function assertLiveJudgeActivity(value: unknown, completed: boolean, path: string): asserts value is LiveJudgeActivity {
  assertObject(value, path);
  rejectUnknown(value, LIVE_JUDGE_FIELDS, path);
  for (const field of ['judge_variant_id', 'served_model_tag', 'model_digest', 'rubric_version'] as const) {
    assertString(value[field], `${path}.${field}`);
    assert(value[field] !== '', `${path}.${field}`, 'must not be empty');
  }
  assertEnum(value.subject, LIVE_JUDGE_SUBJECTS, `${path}.subject`);
  assertEnum(value.state, LIVE_JUDGE_STATES, `${path}.state`);
  assertOptional(value.failure, `${path}.failure`, (failure) => assertEnum(failure, LIVE_JUDGE_FAILURES, `${path}.failure`));
  const criterion = value.subject === 'criterion';
  assertOptional(value.criterion_id, `${path}.criterion_id`, assertString);
  assert(criterion === (value.criterion_id !== undefined && value.criterion_id !== ''), `${path}.criterion_id`, 'set exactly for a criterion judgment');
  assertInteger(value.index, `${path}.index`);
  assertInteger(value.count, `${path}.count`);
  assert(value.index >= 1 && value.index <= value.count, `${path}.index`, 'must be within 1..count');
  assertOptional(value.rationale, `${path}.rationale`, assertString);
  for (const field of ['provider_attempt_id', 'transaction_id', 'finish_reason'] as const) assertOptional(value[field], `${path}.${field}`, assertString);
  assert(typeof value.usage_reported === 'boolean', `${path}.usage_reported`, 'expected boolean');
  for (const field of [...LIVE_JUDGE_TOKEN_FIELDS, ...LIVE_JUDGE_DURATION_FIELDS]) {
    assertOptional(value[field], `${path}.${field}`, assertInteger);
    if (value[field] !== undefined) assert((value[field] as number) >= 0, `${path}.${field}`, 'must be >= 0');
  }
  assertOptional(value.score, `${path}.score`, assertInteger);
  if (!value.usage_reported) assert(LIVE_JUDGE_TOKEN_FIELDS.every((field) => value[field] === undefined), path, 'tokens require usage_reported');
  if (value.cache_tokens !== undefined && value.prompt_tokens !== undefined) {
    assert((value.cache_tokens as number) <= (value.prompt_tokens as number), `${path}.cache_tokens`, 'cannot exceed prompt_tokens');
  }
  if (!completed) {
    const present = Object.keys(value).filter((key) => value[key] !== undefined && value[key] !== false);
    const allowed: readonly string[] = ['judge_variant_id', 'served_model_tag', 'model_digest', 'subject', 'criterion_id', 'index', 'count', 'rubric_version', 'state', 'provider_attempt_id'];
    assert(value.state === 'judging' && value.provider_attempt_id !== undefined && present.every((key) => allowed.includes(key)), path, 'judge_started carries only the judge, the judgment, and its attempt');
    return;
  }
  switch (value.state) {
    case 'met':
    case 'not_met':
      assert(criterion && value.score === undefined, `${path}.state`, 'met and not_met are criterion verdicts without a score');
      break;
    case 'scored':
      assert(!criterion && value.score !== undefined && value.score >= 1 && value.score <= 5, `${path}.score`, 'scored is a quality verdict with a score in 1..5');
      break;
    case 'failed':
      assert(value.failure !== undefined && value.score === undefined && value.rationale === undefined, `${path}.failure`, 'a failed judgment carries its failure code and no verdict');
      return;
    default:
      throw new ValidationError('invalid judge_completed state', `${path}.state`);
  }
  assert(value.failure === undefined && value.transaction_id !== undefined && value.provider_attempt_id !== undefined, path, 'a judge verdict carries its attempt and transaction and no failure');
}

/** The grade rules publicdisclosure.validateLiveDeterministicGradingEvent enforces. */
function assertLiveDeterministicGrades(value: unknown, path: string): void {
  assert(Array.isArray(value), path, 'expected array');
  assert(value.length >= 1, path, 'must hold at least 1 grade');
  value.forEach((grade: unknown, index) => {
    const gradePath = `${path}[${index}]`;
    assertObject(grade, gradePath);
    rejectUnknown(grade, LIVE_DETERMINISTIC_GRADE_FIELDS, gradePath);
    assertString(grade.criterion_id, `${gradePath}.criterion_id`);
    assert(grade.criterion_id !== '', `${gradePath}.criterion_id`, 'must not be empty');
    assertEnum(grade.status, NATIVE_RESULT_STATUSES, `${gradePath}.status`);
    assertOptional(grade.detail, `${gradePath}.detail`, assertString);
  });
}

/** The rules publicdisclosure.validateLiveAgentActivity enforces. */
function assertLiveAgentActivity(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, LIVE_AGENT_ACTIVITY_FIELDS, path);
  assertEnum(value.step, LIVE_AGENT_ACTIVITY_STEPS, `${path}.step`);
  assertInteger(value.turn, `${path}.turn`);
  assert(value.turn >= 1, `${path}.turn`, 'must be >= 1');
  if (value.purpose !== undefined) {
    assertEnum(value.purpose, ['turn', 'interrogation', 'triage', 'escalation'] as const, `${path}.purpose`);
  }
  for (const field of ['call_id', 'tool_name', 'action_type', 'policy_code', 'finish_reason'] as const) {
    assertOptional(value[field], `${path}.${field}`, assertString);
  }
  if (value.outcome !== undefined) assertEnum(value.outcome, LIVE_AGENT_ACTIVITY_OUTCOMES, `${path}.outcome`);
  if (value.policy_layer !== undefined) assertEnum(value.policy_layer, LIVE_AGENT_POLICY_LAYERS, `${path}.policy_layer`);
  assert(typeof value.has_thinking === 'boolean', `${path}.has_thinking`, 'expected boolean');
  assert(typeof value.usage_reported === 'boolean', `${path}.usage_reported`, 'expected boolean');
  for (const field of LIVE_AGENT_ACTIVITY_INT_FIELDS) {
    assertOptional(value[field], `${path}.${field}`, assertInteger);
    if (value[field] !== undefined) assert((value[field] as number) >= 0, `${path}.${field}`, 'must be >= 0');
  }
  const hasTribunal = value.tribunal_approves !== undefined || value.tribunal_denies !== undefined || value.tribunal_total !== undefined;
  if (hasTribunal) {
    assert(value.tribunal_total !== undefined, `${path}.tribunal_total`, 'tribunal tally requires tribunal_total');
    assert(
      ((value.tribunal_approves as number | undefined) ?? 0) + ((value.tribunal_denies as number | undefined) ?? 0) <= (value.tribunal_total as number),
      path,
      'tribunal tally exceeds tribunal_total',
    );
  }
  if (!value.usage_reported) {
    assert(LIVE_AGENT_ACTIVITY_TOKEN_FIELDS.every((field) => value[field] === undefined), path, 'tokens require usage_reported');
  }
  if (value.cache_tokens !== undefined && value.prompt_tokens !== undefined) {
    assert((value.cache_tokens as number) <= (value.prompt_tokens as number), `${path}.cache_tokens`, 'cannot exceed prompt_tokens');
  }
  const hasModelUsage =
    value.usage_reported ||
    LIVE_AGENT_ACTIVITY_TOKEN_FIELDS.some((field) => value[field] !== undefined) ||
    value.prompt_eval_duration_ns !== undefined ||
    value.generation_duration_ns !== undefined ||
    value.has_thinking ||
    value.finish_reason !== undefined;

  switch (value.step) {
    case 'model_turn_started':
      assert(
        value.tool_name === undefined &&
          value.action_type === undefined &&
          value.outcome === undefined &&
          value.policy_layer === undefined &&
          value.policy_code === undefined &&
          value.target_count === undefined &&
          value.succeeded_count === undefined &&
          value.tool_call_count === undefined &&
          value.elapsed_ms === undefined &&
          !hasModelUsage &&
          !hasTribunal,
        path,
        'model_turn_started carries only turn, purpose, call_id, and retry_count',
      );
      break;
    case 'model_turn_completed':
      assert(
        value.tool_name === undefined &&
          value.action_type === undefined &&
          value.target_count === undefined &&
          value.succeeded_count === undefined &&
          !hasTribunal,
        path,
        'model_turn_completed cannot carry tool or tribunal fields',
      );
      assert(
        value.outcome === 'succeeded' || value.outcome === 'failed' || value.outcome === 'denied',
        `${path}.outcome`,
        'invalid model_turn_completed outcome',
      );
      if (value.outcome !== 'denied') {
        assert(value.policy_layer === undefined && value.policy_code === undefined, path, 'policy fields require denied outcome');
      }
      break;
    case 'tool_call_requested':
      assert(
        value.tool_name !== undefined &&
          value.tool_name !== '' &&
          value.purpose === undefined &&
          value.outcome === undefined &&
          value.policy_layer === undefined &&
          value.policy_code === undefined &&
          value.succeeded_count === undefined &&
          value.tool_call_count === undefined &&
          value.elapsed_ms === undefined &&
          !hasModelUsage &&
          !hasTribunal,
        path,
        'tool_call_requested requires tool_name and carries no outcome, policy, or usage fields',
      );
      break;
    case 'policy_decision':
      assert(
        value.tool_name !== undefined &&
          value.tool_name !== '' &&
          value.purpose === undefined &&
          value.policy_layer !== undefined &&
          value.succeeded_count === undefined &&
          value.tool_call_count === undefined &&
          !hasModelUsage,
        path,
        'policy_decision requires tool_name and policy_layer and carries no model usage',
      );
      assert(
        value.outcome === 'allowed' || value.outcome === 'denied' || value.outcome === 'refused',
        `${path}.outcome`,
        'invalid policy_decision outcome',
      );
      break;
    case 'tool_call_completed':
      assert(
        value.tool_name !== undefined &&
          value.tool_name !== '' &&
          value.purpose === undefined &&
          value.tool_call_count === undefined &&
          !hasModelUsage,
        path,
        'tool_call_completed requires tool_name and carries no model usage',
      );
      assert(
        value.outcome === 'succeeded' || value.outcome === 'failed' || value.outcome === 'denied' || value.outcome === 'refused',
        `${path}.outcome`,
        'invalid tool_call_completed outcome',
      );
      if (value.target_count !== undefined && value.succeeded_count !== undefined) {
        assert((value.succeeded_count as number) <= (value.target_count as number), `${path}.succeeded_count`, 'cannot exceed target_count');
      }
      break;
  }
}

export function isLiveEvent(value: unknown): asserts value is LiveEvent {
  assertObject(value, 'live_event');
  rejectUnknown(value, LIVE_EVENT_FIELDS, 'live_event');
  assertEnvelope(value, 'live_event', LIVE_EVENT_KINDS as unknown as string[]);
  assertString(value.event_id, 'live_event.event_id');
  assertString(value.run_id, 'live_event.run_id');
  assertOptional(value.assignment_id, 'live_event.assignment_id', assertString);
  assertOptional(value.task_id, 'live_event.task_id', assertString);
  assertOptional(value.variant_id, 'live_event.variant_id', assertString);
  assertOptional(value.role, 'live_event.role', (role) => assertEnum(role, MODEL_ROLES, 'live_event.role'));
  assertEnum(value.lifecycle_status, LIFECYCLE_STATUSES, 'live_event.lifecycle_status');
  assertOptional(value.terminal_status, 'live_event.terminal_status', (status) => assertEnum(status, TERMINAL_STATUSES, 'live_event.terminal_status'));
  assertInteger(value.completed, 'live_event.completed');
  assertInteger(value.total, 'live_event.total');
  assert(value.completed >= 0, 'live_event.completed', 'must be >= 0');
  assert(value.total >= 0, 'live_event.total', 'must be >= 0');
  assert(value.completed <= value.total, 'live_event', 'completed cannot exceed total');
  assertOptional(value.stage_label, 'live_event.stage_label', assertString);
  if (value.metric_delta !== undefined) {
    assertObject(value.metric_delta, 'live_event.metric_delta');
    for (const [key, metric] of Object.entries(value.metric_delta)) assertMetricValue(metric, `live_event.metric_delta.${key}`);
  }
  if (LIVE_JUDGE_KINDS.includes(value.kind as string)) {
    assert(value.assignment_id !== undefined && value.task_id !== undefined && value.variant_id !== undefined && value.role !== undefined, 'live_event', 'a judge event names its assignment row and graded subject');
    assert(value.metric_delta === undefined && value.stage_label === undefined && value.lifecycle_status === 'running', 'live_event', 'a judge event carries no metric or stage label and is running');
    assertLiveJudgeActivity(value.judge, value.kind === 'judge_completed', 'live_event.judge');
    assert(value.judge.failure !== 'repetition' || schemaAtLeast(value.schema_version, '1.15.0'), 'live_event.judge.failure', 'repetition requires schema 1.15.0');
  } else {
    assert(value.judge === undefined, 'live_event.judge', 'judge is set only on judge events');
  }
  if (value.kind === 'deterministic_grading_completed') {
    assert(value.assignment_id !== undefined && value.task_id !== undefined && value.variant_id !== undefined && value.role !== undefined, 'live_event', 'a deterministic grading event names its assignment row and graded subject');
    assert(value.metric_delta === undefined && value.stage_label === undefined && value.lifecycle_status === 'running', 'live_event', 'a deterministic grading event carries no metric or stage label and is running');
    assertLiveDeterministicGrades(value.deterministic_grades, 'live_event.deterministic_grades');
  } else {
    assert(value.deterministic_grades === undefined, 'live_event.deterministic_grades', 'deterministic_grades is set only on deterministic grading events');
  }
  if (value.kind === 'agent_activity') {
    assert(schemaAtLeast(value.schema_version, '1.18.0'), 'live_event.kind', 'agent_activity requires schema 1.18.0');
    assert(value.assignment_id !== undefined && value.task_id !== undefined && value.variant_id !== undefined && value.role !== undefined, 'live_event', 'an agent_activity event names its assignment row and subject');
    assert(value.metric_delta === undefined && value.stage_label === undefined && value.lifecycle_status === 'running', 'live_event', 'an agent_activity event carries no metric or stage label and is running');
    assertLiveAgentActivity(value.agent_activity, 'live_event.agent_activity');
  } else {
    assert(value.agent_activity === undefined, 'live_event.agent_activity', 'agent_activity is set only on agent_activity events');
  }
  assertOptional(value.feed_sequence, 'live_event.feed_sequence', assertInteger);
  if (value.feed_sequence !== undefined) assert(value.feed_sequence >= 0, 'live_event.feed_sequence', 'must be >= 0');
  assertString(value.observed_at, 'live_event.observed_at');
}

/** Decode and validate a snapshot record or live event from a projection. */
export function decodeViewRecord(kind: string, payload: unknown): SnapshotRecord | LiveEvent {
  switch (kind) {
    case 'catalog_snapshot':
      isCatalogSnapshot(payload);
      return payload as CatalogSnapshot;
    case 'model_summary':
      isModelSummary(payload);
      return payload as ModelSummary;
    case 'suite_summary':
      isSuiteSummary(payload);
      return payload as SuiteSummary;
    case 'evaluation_summary':
      if (isObject(payload)) {
        payload = {
          ...payload,
          verifier_failure_summary: normalizeVerifierFailureSummary(payload.verifier_failure_summary),
        };
      }
      isEvaluationSummary(payload);
      return payload as EvaluationSummary;
    case 'assignment_result':
      isAssignmentResult(payload);
      return payload as AssignmentResult;
    case 'methodology_snapshot':
      isMethodologySnapshot(payload);
      return payload as MethodologySnapshot;
    default:
      if ((LIVE_EVENT_KINDS as readonly string[]).includes(kind)) {
        isLiveEvent(payload);
        return payload as LiveEvent;
      }
      throw new ValidationError(`unknown record kind "${kind}"`, 'decode');
  }
}

export function isProjectionRecord(value: unknown): asserts value is ProjectionRecord {
  assertObject(value, 'projection');
  rejectUnknown(value, ['sequence', 'record_type', 'record_hash', 'record_bytes', 'decoded'], 'projection');
  assertInteger(value.sequence, 'projection.sequence');
  assert(value.sequence >= 1, 'projection.sequence', 'must be >= 1');
  assertEnum(value.record_type, FEED_RECORD_TYPES, 'projection.record_type');
  if (value.record_hash !== undefined) {
    assertString(value.record_hash, 'projection.record_hash');
    assert(/^[0-9a-f]{64}$/u.test(value.record_hash), 'projection.record_hash', 'expected sha256 hex');
  }
  if (!hasParsedProjectionPayload(value)) assertString(value.record_bytes, 'projection.record_bytes');
  if (value.decoded !== undefined) {
    assertObject(value.decoded, 'projection.decoded');
    assertString(value.decoded.kind, 'projection.decoded.kind');
    decodeViewRecord(value.decoded.kind, value.decoded);
  }
}

export function isFeedSnapshot(value: unknown): asserts value is FeedSnapshot {
  assertObject(value, 'feed_snapshot');
  rejectUnknown(value, ['protocol_version', 'source_id', 'high_water_sequence', 'feed_chain_hash', 'batch_count', 'withdrawal_digest', 'generated_at', 'freshness'], 'feed_snapshot');
  assertString(value.protocol_version, 'feed_snapshot.protocol_version');
  assert(value.protocol_version === '1.0.0', 'feed_snapshot.protocol_version', 'expected 1.0.0');
  assertString(value.source_id, 'feed_snapshot.source_id');
  assertInteger(value.high_water_sequence, 'feed_snapshot.high_water_sequence');
  assert(value.high_water_sequence >= 0, 'feed_snapshot.high_water_sequence', 'must be >= 0');
  assertString(value.feed_chain_hash, 'feed_snapshot.feed_chain_hash');
  assert(/^[0-9a-f]{64}$/.test(value.feed_chain_hash), 'feed_snapshot.feed_chain_hash', 'expected sha256 hex');
  assertInteger(value.batch_count, 'feed_snapshot.batch_count');
  assert(value.batch_count >= 0, 'feed_snapshot.batch_count', 'must be >= 0');
  assertString(value.withdrawal_digest, 'feed_snapshot.withdrawal_digest');
  assert(/^[0-9a-f]{64}$/.test(value.withdrawal_digest), 'feed_snapshot.withdrawal_digest', 'expected sha256 hex');
  assertString(value.generated_at, 'feed_snapshot.generated_at');
  assertEnum(value.freshness, FRESHNESS_STATES, 'feed_snapshot.freshness');
}

export function isFeedBootstrap(value: unknown): asserts value is FeedBootstrap {
  assertObject(value, 'feed_bootstrap');
  assert(value.schema_version === '2.1.0', 'feed_bootstrap.schema_version', 'expected 2.1.0');
  rejectUnknown(value, ['protocol_version', 'snapshot', 'source_freshness', 'recent_projections', 'task_index', 'detail_release_series', 'schema_version', 'generated_at'], 'feed_bootstrap');
  assertString(value.protocol_version, 'feed_bootstrap.protocol_version');
  assert(value.protocol_version === '1.0.0', 'feed_bootstrap.protocol_version', 'expected 1.0.0');
  isFeedSnapshot(value.snapshot);
  assertEnum(value.source_freshness, FRESHNESS_STATES, 'feed_bootstrap.source_freshness');
  assert(value.source_freshness === value.snapshot.freshness, 'feed_bootstrap.source_freshness', 'must match snapshot.freshness');
  assert(Array.isArray(value.recent_projections), 'feed_bootstrap.recent_projections', 'expected array');
  for (let index = 0; index < value.recent_projections.length; index++) {
    const item: unknown = value.recent_projections[index];
    assertObject(item, `feed_bootstrap.recent_projections[${index}]`);
    assertInteger(item.sequence, `feed_bootstrap.recent_projections[${index}].sequence`);
    assert(item.sequence >= 1, `feed_bootstrap.recent_projections[${index}].sequence`, 'must be >= 1');
  }
  assert(Array.isArray(value.task_index), 'feed_bootstrap.task_index', 'expected array');
  for (let index = 0; index < value.task_index.length; index++) {
    const entry: unknown = value.task_index[index];
    const path = `feed_bootstrap.task_index[${index}]`;
    assertObject(entry, path);
    rejectUnknown(entry, ['task_id', 'results'], path);
    assertString(entry.task_id, `${path}.task_id`);
    assert(Array.isArray(entry.results) && entry.results.length <= TASK_INDEX_RESULT_LIMIT, `${path}.results`, `expected at most ${TASK_INDEX_RESULT_LIMIT} results`);
    for (let r = 0; r < entry.results.length; r++) {
      const result: unknown = entry.results[r];
      const resultPath = `${path}.results[${r}]`;
      assertObject(result, resultPath);
      rejectUnknown(result, ['run_id', 'assignment_id', 'lifecycle_status', 'summary_status', 'verification_status', 'completed_at'], resultPath);
      for (const key of ['run_id', 'assignment_id', 'lifecycle_status', 'summary_status', 'completed_at'] as const) assertString(result[key], `${resultPath}.${key}`);
      assertOptional(result.verification_status, `${resultPath}.verification_status`, assertString);
    }
  }
  assert(Array.isArray(value.detail_release_series), 'feed_bootstrap.detail_release_series', 'expected array');
  for (let index = 0; index < value.detail_release_series.length; index++) {
    assertString(value.detail_release_series[index], `feed_bootstrap.detail_release_series[${index}]`);
  }
  assertString(value.generated_at, 'feed_bootstrap.generated_at');
}

export function isProofCatalogEntry(value: unknown): asserts value is ProofCatalogEntry {
  assertObject(value, 'proof_catalog_entry');
  rejectUnknown(
    value,
    [
      'artifact_id',
      'filename',
      'media_type',
      'byte_size',
      'sha256',
      'classification',
      'campaign_id',
      'source_run_id',
      'generated_at',
      'verification_command',
      'immutable_url',
    ],
    'proof_catalog_entry',
  );
  assertString(value.artifact_id, 'proof_catalog_entry.artifact_id');
  assertString(value.filename, 'proof_catalog_entry.filename');
  assertString(value.media_type, 'proof_catalog_entry.media_type');
  assertInteger(value.byte_size, 'proof_catalog_entry.byte_size');
  assert(value.byte_size >= 0, 'proof_catalog_entry.byte_size', 'must be >= 0');
  assertString(value.sha256, 'proof_catalog_entry.sha256');
  assert(/^[0-9a-f]{64}$/.test(value.sha256), 'proof_catalog_entry.sha256', 'expected sha256 hex');
  assert(value.artifact_id === value.sha256, 'proof_catalog_entry.artifact_id', 'must match sha256');
  assertString(value.classification, 'proof_catalog_entry.classification');
  assertString(value.campaign_id, 'proof_catalog_entry.campaign_id');
  assertOptional(value.source_run_id, 'proof_catalog_entry.source_run_id', assertString);
  assertString(value.generated_at, 'proof_catalog_entry.generated_at');
  assertString(value.verification_command, 'proof_catalog_entry.verification_command');
  assertString(value.immutable_url, 'proof_catalog_entry.immutable_url');
  assert(value.immutable_url === `/proofs/${value.sha256}`, 'proof_catalog_entry.immutable_url', 'must match content address');
}

export function isProofCatalog(value: unknown): asserts value is ProofCatalog {
  assertObject(value, 'proof_catalog');
  rejectUnknown(value, ['schema_version', 'entries', 'generated_at'], 'proof_catalog');
  assertString(value.schema_version, 'proof_catalog.schema_version');
  assert(value.schema_version === '1.0.0', 'proof_catalog.schema_version', 'expected 1.0.0');
  assert(Array.isArray(value.entries), 'proof_catalog.entries', 'expected array');
  for (let index = 0; index < value.entries.length; index++) {
    isProofCatalogEntry(value.entries[index]);
  }
  assertString(value.generated_at, 'proof_catalog.generated_at');
}

/** Validate a snapshot record kind against the closed set. */
export function isSnapshotKind(value: unknown): value is SnapshotRecord['kind'] {
  return isEnum(value, SNAPSHOT_KINDS);
}
