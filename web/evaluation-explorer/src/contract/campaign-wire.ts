// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Runtime contract for the Go campaign projection envelopes. This boundary is
// deliberately separate from the explorer view contract: protobuf enum names,
// uint64 protojson strings, and version-specific wire fields are validated
// before any adapter conversion is allowed.

import { parseWireActivityFamily, WIRE_UNAVAILABLE_REASONS, type WireActivityFamily } from './activity-family';
import { PUBLIC_UNAVAILABLE_REASONS, SECURITY_PRIVACY_EVENTS, TOOL_SCORE_DIMENSIONS, type ReleaseBasis, type ReleaseProvenance, type RoleTranscript, type SecurityPrivacyEvent, type ToolScoreDimension } from './types';
import {
  EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_VALUES,
  EVALUATION_GRADING_METHOD_VALUES,
  EVALUATION_HINT_ARGUMENT_SOURCE_VALUES,
  EVALUATION_LANE_VALUES,
  EVALUATION_LOAD_STATE_VALUES,
  EVALUATION_POLICY_DECISION_OUTCOME_VALUES,
  EVALUATION_SCENARIO_CATEGORY_VALUES,
  EVALUATION_TRAJECTORY_OUTCOME_VALUES,
  EVALUATION_TRAJECTORY_POLICY_VALUES,
  EVALUATION_USAGE_AVAILABILITY_VALUES,
  EVALUATION_VERDICT_STATUS_VALUES,
  INFERENCE_ESCALATION_REASON_VALUES,
  MODEL_CAMPAIGN_ROLE_VALUES,
  PUBLIC_EVIDENCE_SOURCE_VALUES,
  PUBLIC_FINISH_STATE_VALUES,
  PUBLIC_GRADE_EXPLANATION_CODE_VALUES,
  PUBLIC_RECEIPT_STATUS_VALUES,
  PUBLIC_RELEASE_BASIS_VALUES,
  PUBLIC_TOOL_SCORE_DIMENSION_VALUES,
  type PublicReleaseBasis,
} from './proto-enums.generated';
import { assertReleaseProvenance, assertRoleTranscripts, assertString as assertVerbatimText, hasControlCharacters, utf8ByteLengthWithin, ValidationError } from './validators';

export const CAMPAIGN_LIFECYCLE_SCHEMA_VERSION = '1.0.0' as const;
export const CAMPAIGN_RESULT_SCHEMA_VERSIONS = ['1.0.0', '1.1.0', '1.2.0', '1.3.0'] as const;
export const CAMPAIGN_MESSAGE_TYPES = ['PublicAssignmentLifecycleRecord', 'PublicAssignmentResultProjection'] as const;
export type CampaignMessageType = (typeof CAMPAIGN_MESSAGE_TYPES)[number];
export type CampaignEnvelopeVersion = typeof CAMPAIGN_LIFECYCLE_SCHEMA_VERSION | (typeof CAMPAIGN_RESULT_SCHEMA_VERSIONS)[number];

// Protobuf enum names are generated from eval.proto (make
// explorer-catalog-generate); the decoder accepts exactly the declared values.
const LIFECYCLE_STATUSES = EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_VALUES;
const SCENARIO_CATEGORIES = EVALUATION_SCENARIO_CATEGORY_VALUES;
const LANES = EVALUATION_LANE_VALUES;
const ROLES = MODEL_CAMPAIGN_ROLE_VALUES;
const VERDICT_STATUSES = EVALUATION_VERDICT_STATUS_VALUES;
const GRADING_METHODS = EVALUATION_GRADING_METHOD_VALUES;
const FINISH_STATES = PUBLIC_FINISH_STATE_VALUES;
const LOAD_STATES = EVALUATION_LOAD_STATE_VALUES;
const USAGE_AVAILABILITIES = EVALUATION_USAGE_AVAILABILITY_VALUES;
const POLICY_OUTCOMES = EVALUATION_POLICY_DECISION_OUTCOME_VALUES;
const EXECUTION_OUTCOMES = EVALUATION_VERDICT_STATUS_VALUES;
const SEMANTIC_OUTCOMES = EVALUATION_VERDICT_STATUS_VALUES;
const RECEIPT_STATUSES = PUBLIC_RECEIPT_STATUS_VALUES;
const EVIDENCE_SOURCES = PUBLIC_EVIDENCE_SOURCE_VALUES;
const EXPLANATION_CODES = PUBLIC_GRADE_EXPLANATION_CODE_VALUES;
const TRAJECTORY_POLICIES = EVALUATION_TRAJECTORY_POLICY_VALUES;
const TRAJECTORY_OUTCOMES = EVALUATION_TRAJECTORY_OUTCOME_VALUES;
const HINT_ARGUMENT_SOURCES = EVALUATION_HINT_ARGUMENT_SOURCE_VALUES;
const TOOL_DIMENSIONS = PUBLIC_TOOL_SCORE_DIMENSION_VALUES;
const ESCALATION_REASONS = INFERENCE_ESCALATION_REASON_VALUES;
const VERIFICATION_STATUSES = ['verified', 'unverified', 'failed', 'invalid'] as const;
const ALL_WIRE_UNAVAILABLE_REASONS = [...WIRE_UNAVAILABLE_REASONS, ...PUBLIC_UNAVAILABLE_REASONS] as const;
const EVIDENCE_KINDS = [
  'campaign_profile',
  'model_registry',
  'verification_report',
  'evaluation_projection',
  'comparison_row',
  'efficiency_observation',
  'statistical_analysis',
  'source_manifest',
  'assignment_audit_slice',
  'assignment_agent_trace',
  'scenario_input_fixture',
  'scenario_gold_criteria',
] as const;

type WireMetricUnavailableReason = (typeof WIRE_UNAVAILABLE_REASONS)[number] | (typeof PUBLIC_UNAVAILABLE_REASONS)[number];

export interface WireMetric {
  value?: number;
  unavailable_reason?: WireMetricUnavailableReason;
}

/** A decomposed score as decoded. protojson omits a zero `double`, so the wire
 *  may lack `value`; the decoder materializes the proto3 default of 0 and every
 *  consumer sees a number. A failed task score is 0, never "unavailable". */
export interface WireScore {
  score_id: string;
  dimension?: string;
  value: number;
  unit?: string;
  direction?: string;
  missing_data_policy?: string;
}

export interface WireScenarioCriterion {
  criterion_id: string;
  public_label: string;
  public_description: string;
  grading_method: (typeof GRADING_METHODS)[number];
  required: boolean;
}

/** Hinted tools and where each argument comes from. Values are private. */
export interface WirePromptHint {
  hinted_tools?: string[];
  arguments?: Array<{
    tool_name: string;
    argument_name: string;
    source: (typeof HINT_ARGUMENT_SOURCES)[number];
  }>;
}

export interface WireScenarioSummary {
  scenario_id: string;
  scenario_version: string;
  category: (typeof SCENARIO_CATEGORIES)[number];
  public_description: string;
  grading_method: (typeof GRADING_METHODS)[number];
  allowed_tools?: string[];
  expected_tools?: string[];
  forbidden_tools?: string[];
  trajectory_policy?: (typeof TRAJECTORY_POLICIES)[number];
  prompt_hint?: WirePromptHint;
  criteria?: WireScenarioCriterion[];
  tool_score_dimensions?: Array<{ dimension: (typeof TOOL_DIMENSIONS)[number]; required: boolean }>;
}

export interface WireSemanticGradeSummary {
  criterion_id: string;
  status: (typeof VERDICT_STATUSES)[number];
  grading_method: (typeof GRADING_METHODS)[number];
  judge_variant_id?: string;
  explanation_code: (typeof EXPLANATION_CODES)[number];
  /** Grader output, published verbatim. */
  detail?: string;
}

const BENCHMARK_TIMING_FIELDS = ['model_load_ms', 'time_to_first_token_ms', 'generation_ms', 'whole_task_ms'] as const;
const BENCHMARK_GPU_FIELDS = [
  'vram_before_bytes',
  'vram_peak_bytes',
  'system_ram_peak_bytes',
  'utilization_percent',
  'temperature_celsius',
  'power_watts',
  'clock_mhz',
] as const;

export interface WireBenchmarkGradeSummary {
  criterion_id: string;
  status: string;
  explanation_code: (typeof EXPLANATION_CODES)[number];
  /** Grader output, published verbatim. */
  detail?: string;
}

/** Every field the wire admits under `benchmark_observations`
 *  (`assertBenchmarkObservations` rejects any other key), so the adapter reads
 *  this shape and never re-narrows an unknown object. */
export interface WireBenchmarkObservations {
  grade_summaries?: WireBenchmarkGradeSummary[];
  tool_scorecard?: Partial<Record<ToolScoreDimension, WireMetric>>;
  /** Set only for security-policy scenarios. */
  security_privacy_events?: Partial<Record<SecurityPrivacyEvent, number>>;
  timing?: Partial<Record<(typeof BENCHMARK_TIMING_FIELDS)[number], WireMetric>>;
  gpu?: Partial<Record<(typeof BENCHMARK_GPU_FIELDS)[number], WireMetric>>;
  unavailable_reasons?: string[] | null;
}

export interface WireModelActivityRecord {
  model_role: (typeof ROLES)[number];
  agent_persona?: string;
  variant_id: string;
  usage_availability: (typeof USAGE_AVAILABILITIES)[number];
  input_tokens?: string;
  output_tokens?: string;
  thinking_tokens?: string;
  cache_tokens?: string;
  total_duration_nanos?: string;
  prompt_eval_duration_nanos?: string;
  generation_duration_nanos?: string;
  retry_count?: number;
  finish_state: (typeof FINISH_STATES)[number];
  load_state: (typeof LOAD_STATES)[number];
}

export interface WireToolDecisionActivityRecord {
  tool_label: string;
  recognized?: boolean;
  selected?: boolean;
  permission_compliant?: boolean;
  unnecessary?: boolean;
  outcome: (typeof SEMANTIC_OUTCOMES)[number];
  evidence_source: (typeof EVIDENCE_SOURCES)[number];
}

export interface WireToolCallActivityRecord {
  tool_label: string;
  execution_outcome: (typeof EXECUTION_OUTCOMES)[number];
  semantic_outcome: (typeof SEMANTIC_OUTCOMES)[number];
  evidence_source: (typeof EVIDENCE_SOURCES)[number];
  loop_turn?: number;
  error_type?: string;
  guidance_shown?: boolean;
}

export interface WirePolicyDecisionActivityRecord {
  tool_label: string;
  outcome: (typeof POLICY_OUTCOMES)[number];
  evidence_source: (typeof EVIDENCE_SOURCES)[number];
}

export interface WireGovernedActionActivityRecord {
  action_label: string;
  reported_policy_outcome: (typeof POLICY_OUTCOMES)[number];
  receipt_status: (typeof RECEIPT_STATUSES)[number];
  evidence_source: (typeof EVIDENCE_SOURCES)[number];
}

export interface WireActivitySummary {
  model_activity: WireActivityFamily<WireModelActivityRecord>;
  tool_decisions: WireActivityFamily<WireToolDecisionActivityRecord>;
  tool_calls: WireActivityFamily<WireToolCallActivityRecord>;
  policy_decisions: WireActivityFamily<WirePolicyDecisionActivityRecord>;
  governed_actions: WireActivityFamily<WireGovernedActionActivityRecord>;
}

export interface WireEvidenceBinding {
  sha256: string;
  schema_ref: string;
  kind: (typeof EVIDENCE_KINDS)[number];
}

export interface WireVerificationMetadata {
  provenance: 'PUBLIC_VERIFICATION_PROVENANCE_BOUND' | 'PUBLIC_VERIFICATION_PROVENANCE_LEGACY_UNBOUND';
  verifier_state: (typeof VERDICT_STATUSES)[number];
  verifier_release_version?: string;
  verifier_contract_version?: string;
  report_digest?: string;
  population_digest?: string;
}

/** The decoder rejects any other key. */
export type WireResourceSummary = Partial<
  Record<'latency_ms' | 'input_tokens' | 'output_tokens' | 'thinking_tokens' | 'cache_tokens' | 'retries', WireMetric>
>;

const WIRE_RELEASE_BASES: Record<PublicReleaseBasis, ReleaseBasis> = {
  PUBLIC_RELEASE_BASIS_RECORDED: 'recorded',
  PUBLIC_RELEASE_BASIS_ASSERTED: 'asserted',
  PUBLIC_RELEASE_BASIS_UNKNOWN: 'unknown',
};

export interface WireReleaseProvenance {
  release?: string;
  release_basis?: PublicReleaseBasis;
  source_revision?: string;
}

export function mapCampaignRelease(record: WireReleaseProvenance): ReleaseProvenance {
  return {
    release: record.release,
    release_basis: record.release_basis === undefined ? 'unknown' : WIRE_RELEASE_BASES[record.release_basis],
    source_revision: record.source_revision,
  };
}

export function assertWireReleaseProvenance(value: Record<string, unknown>, path: string): void {
  if (value.release_basis !== undefined) assertEnum(value.release_basis, PUBLIC_RELEASE_BASIS_VALUES, `${path}.release_basis`);
  const basis = value.release_basis as PublicReleaseBasis | undefined;
  assertReleaseProvenance({ ...value, release_basis: basis === undefined ? undefined : WIRE_RELEASE_BASES[basis] }, path);
}

export interface CampaignLifecycleRecord extends WireReleaseProvenance {
  assignment_id: string;
  run_id: string;
  scenario_id: string;
  scenario_category?: (typeof SCENARIO_CATEGORIES)[number];
  lane?: (typeof LANES)[number];
  designated_role?: (typeof ROLES)[number];
  variant_id?: string;
  stack_id?: string;
  lifecycle_status: (typeof LIFECYCLE_STATUSES)[number];
  repetition?: number;
  observed_at: string;
}

export interface WireEscalationRecord {
  from_role: (typeof ROLES)[number];
  to_role: (typeof ROLES)[number];
  reason: (typeof ESCALATION_REASONS)[number];
  turn: number;
  probability?: number;
}

export interface CampaignResultRecord extends WireReleaseProvenance {
  assignment_id: string;
  run_id: string;
  scenario_id: string;
  scenario_category?: (typeof SCENARIO_CATEGORIES)[number];
  lane?: (typeof LANES)[number];
  designated_role?: (typeof ROLES)[number];
  variant_id?: string;
  lifecycle_status: (typeof LIFECYCLE_STATUSES)[number];
  summary_status: (typeof VERDICT_STATUSES)[number];
  decomposed_scores?: WireScore[];
  result_digest: string;
  verification_status: (typeof VERIFICATION_STATUSES)[number];
  unavailable_metric_reasons?: string[];
  completed_at: string;
  scenario_summary?: WireScenarioSummary;
  semantic_grade_summaries?: WireSemanticGradeSummary[];
  activity_summary?: WireActivitySummary;
  evidence_bindings?: WireEvidenceBinding[];
  verification_metadata?: WireVerificationMetadata;
  benchmark_observations?: WireBenchmarkObservations;
  resource_summary?: WireResourceSummary;
  model_response?: string;
  failure_output?: string;
  role_transcripts?: RoleTranscript[];
  /** Envelope 1.2.0: why the assignment passed or failed, in bounded public terms. */
  trajectory_outcome?: (typeof TRAJECTORY_OUTCOMES)[number];
  guided_retry_count?: number;
  failure_reason?: string;
  tools_declared?: string[];
  /** Envelope 1.3.0: mid-flight role escalations recorded inside the assignment. */
  escalations?: WireEscalationRecord[];
}

interface CampaignEnvelopeBase {
  schema_version: CampaignEnvelopeVersion;
  idempotency_key: string;
}

export interface CampaignLifecycleEnvelope extends CampaignEnvelopeBase {
  message_type: 'PublicAssignmentLifecycleRecord';
  record: CampaignLifecycleRecord;
}

export interface CampaignResultEnvelope extends CampaignEnvelopeBase {
  message_type: 'PublicAssignmentResultProjection';
  record: CampaignResultRecord;
}

/** A decoded envelope, narrowed by `message_type`. */
export type CampaignProjectionEnvelope = CampaignLifecycleEnvelope | CampaignResultEnvelope;

const ENVELOPE_FIELDS = ['schema_version', 'message_type', 'idempotency_key', 'record'] as const;
const LIFECYCLE_FIELDS = [
  'release', 'release_basis', 'source_revision',
  'assignment_id', 'run_id', 'scenario_id', 'scenario_category', 'lane', 'designated_role', 'variant_id',
  'stack_id', 'lifecycle_status', 'repetition', 'observed_at',
] as const;
const RESULT_FIELDS = [
  'release', 'release_basis', 'source_revision',
  'assignment_id', 'run_id', 'scenario_id', 'scenario_category', 'lane', 'designated_role', 'variant_id',
  'lifecycle_status', 'summary_status', 'decomposed_scores', 'result_digest', 'verification_status',
  'unavailable_metric_reasons', 'completed_at', 'scenario_summary', 'semantic_grade_summaries',
  'activity_summary', 'evidence_bindings', 'verification_metadata', 'benchmark_observations', 'resource_summary',
  'model_response', 'failure_output', 'role_transcripts',
  'trajectory_outcome', 'guided_retry_count', 'failure_reason', 'tools_declared', 'escalations',
] as const;

function isObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function fail(path: string, message: string): never {
  throw new ValidationError(message, path);
}

function assert(condition: unknown, path: string, message: string): asserts condition {
  if (!condition) fail(path, message);
}

function assertObject(value: unknown, path: string): asserts value is Record<string, unknown> {
  assert(isObject(value), path, 'expected object');
}

function rejectUnknown(value: Record<string, unknown>, fields: readonly string[], path: string): void {
  for (const key in value) {
    if (!Object.prototype.hasOwnProperty.call(value, key)) continue;
    if (!fields.includes(key)) fail(`${path}.${key}`, `unknown field "${key}"`);
  }
}

function assertString(value: unknown, path: string, maxBytes = 128): asserts value is string {
  assert(typeof value === 'string', path, 'expected string');
  assert(value.length > 0 && utf8ByteLengthWithin(value, maxBytes), path, `expected 1-${maxBytes} UTF-8 bytes`);
  assert(!hasControlCharacters(value), path, 'control characters are not allowed');
}

function assertOptionalString(value: unknown, path: string, maxBytes = 128): void {
  if (value !== undefined) assertString(value, path, maxBytes);
}

export function assertEnum<T extends string>(value: unknown, values: readonly T[], path: string): asserts value is T {
  assert(typeof value === 'string' && (values as readonly string[]).includes(value), path, 'unknown enum value');
}

function assertOptionalEnum<T extends string>(value: unknown, values: readonly T[], path: string): void {
  if (value !== undefined) assertEnum(value, values, path);
}

function assertInteger(value: unknown, path: string, max = Number.MAX_SAFE_INTEGER): asserts value is number {
  assert(typeof value === 'number' && Number.isSafeInteger(value), path, 'expected safe integer');
  assert(value >= 0 && value <= max, path, 'expected a bounded nonnegative integer');
}

function assertTimestamp(value: unknown, path: string): asserts value is string {
  assertString(value, path);
  assert(Number.isFinite(Date.parse(value)), path, 'expected an RFC3339 timestamp');
}

function assertHash(value: unknown, path: string): asserts value is string {
  assert(typeof value === 'string' && /^[0-9a-f]{64}$/u.test(value), path, 'expected lowercase SHA-256');
}

function assertMetric(value: unknown, path: string): asserts value is WireMetric {
  assertObject(value, path);
  rejectUnknown(value, ['value', 'unavailable_reason'], path);
  const hasValue = value.value !== undefined;
  const hasReason = value.unavailable_reason !== undefined;
  assert(hasValue !== hasReason, path, 'metric requires exactly one value or unavailable_reason');
  if (hasValue) {
    assert(typeof value.value === 'number' && Number.isFinite(value.value), `${path}.value`, 'expected finite number');
    assert(value.value >= 0, `${path}.value`, 'must be nonnegative');
  }
  if (hasReason) assertEnum(value.unavailable_reason, ALL_WIRE_UNAVAILABLE_REASONS, `${path}.unavailable_reason`);
}

function assertStringArray(value: unknown, path: string, maxBytes = 128): asserts value is string[] {
  assert(Array.isArray(value), path, 'expected array');
  for (let index = 0; index < value.length; index++) assertString(value[index], `${path}[${index}]`, maxBytes);
}

function assertBoolean(value: unknown, path: string): asserts value is boolean {
  assert(typeof value === 'boolean', path, 'expected boolean');
}

function assertOptionalBoolean(value: unknown, path: string): asserts value is boolean | undefined {
  if (value !== undefined) assertBoolean(value, path);
}

function assertLifecycleRecord(value: unknown, path: string): asserts value is CampaignLifecycleRecord {
  assertObject(value, path);
  rejectUnknown(value, LIFECYCLE_FIELDS, path);
  assertWireReleaseProvenance(value, path);
  assertString(value.assignment_id, `${path}.assignment_id`, 512);
  assertString(value.run_id, `${path}.run_id`, 512);
  assertString(value.scenario_id, `${path}.scenario_id`);
  assertOptionalEnum(value.scenario_category, SCENARIO_CATEGORIES, `${path}.scenario_category`);
  assertOptionalEnum(value.lane, LANES, `${path}.lane`);
  assertOptionalEnum(value.designated_role, ROLES, `${path}.designated_role`);
  assertOptionalString(value.variant_id, `${path}.variant_id`);
  assertOptionalString(value.stack_id, `${path}.stack_id`);
  assertEnum(value.lifecycle_status, LIFECYCLE_STATUSES, `${path}.lifecycle_status`);
  if (value.repetition !== undefined) assertInteger(value.repetition, `${path}.repetition`, 1000000);
  assertTimestamp(value.observed_at, `${path}.observed_at`);
}

function assertScore(value: unknown, path: string): asserts value is Omit<WireScore, 'value'> & { value?: number } {
  assertObject(value, path);
  rejectUnknown(value, ['score_id', 'dimension', 'value', 'unit', 'direction', 'missing_data_policy'], path);
  assertString(value.score_id, `${path}.score_id`, 512);
  assertOptionalString(value.dimension, `${path}.dimension`);
  if (value.value !== undefined) {
    assert(typeof value.value === 'number' && Number.isFinite(value.value), `${path}.value`, 'expected finite number');
    assert(value.value >= 0, `${path}.value`, 'must be nonnegative');
  }
  assertOptionalString(value.unit, `${path}.unit`);
  assertOptionalString(value.direction, `${path}.direction`);
  assertOptionalString(value.missing_data_policy, `${path}.missing_data_policy`);
}

function assertPromptHint(value: unknown, path: string): void {
  assertObject(value, path);
  // Hint values are private; only names and sources are part of the contract.
  rejectUnknown(value, ['hinted_tools', 'arguments'], path);
  if (value.hinted_tools !== undefined) assertStringArray(value.hinted_tools, `${path}.hinted_tools`);
  if (value.arguments === undefined) return;
  assert(Array.isArray(value.arguments), `${path}.arguments`, 'expected array');
  for (let index = 0; index < value.arguments.length; index++) {
    const argumentPath = `${path}.arguments[${index}]`;
    const argument: unknown = value.arguments[index];
    assertObject(argument, argumentPath);
    rejectUnknown(argument, ['tool_name', 'argument_name', 'source'], argumentPath);
    assertString(argument.tool_name, `${argumentPath}.tool_name`);
    assertString(argument.argument_name, `${argumentPath}.argument_name`);
    assertEnum(argument.source, HINT_ARGUMENT_SOURCES, `${argumentPath}.source`);
  }
}

function assertScenarioSummary(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['scenario_id', 'scenario_version', 'category', 'public_description', 'grading_method', 'allowed_tools', 'expected_tools', 'forbidden_tools', 'trajectory_policy', 'prompt_hint', 'criteria', 'tool_score_dimensions'], path);
  assertOptionalEnum(value.trajectory_policy, TRAJECTORY_POLICIES, `${path}.trajectory_policy`);
  if (value.prompt_hint !== undefined) assertPromptHint(value.prompt_hint, `${path}.prompt_hint`);
  assertString(value.scenario_id, `${path}.scenario_id`);
  assertString(value.scenario_version, `${path}.scenario_version`);
  assertEnum(value.category, SCENARIO_CATEGORIES, `${path}.category`);
  assertString(value.public_description, `${path}.public_description`, 512);
  assertEnum(value.grading_method, GRADING_METHODS, `${path}.grading_method`);
  // protojson omits empty repeated fields, so absence means an empty list.
  for (const field of ['allowed_tools', 'expected_tools', 'forbidden_tools'] as const) {
    if (value[field] !== undefined) assertStringArray(value[field], `${path}.${field}`);
  }
  const criteria: unknown = value.criteria ?? [];
  assert(Array.isArray(criteria), `${path}.criteria`, 'expected array');
  const criterionIds = new Set<string>();
  for (let index = 0; index < criteria.length; index++) {
    const criterionPath = `${path}.criteria[${index}]`;
    const criterion: unknown = criteria[index];
    assertObject(criterion, criterionPath);
    rejectUnknown(criterion, ['criterion_id', 'public_label', 'public_description', 'grading_method', 'required'], criterionPath);
    assertString(criterion.criterion_id, `${criterionPath}.criterion_id`);
    assert(!criterionIds.has(criterion.criterion_id), `${criterionPath}.criterion_id`, 'duplicate criterion id');
    criterionIds.add(criterion.criterion_id);
    assertString(criterion.public_label, `${criterionPath}.public_label`);
    assertString(criterion.public_description, `${criterionPath}.public_description`, 512);
    assertEnum(criterion.grading_method, GRADING_METHODS, `${criterionPath}.grading_method`);
    assertBoolean(criterion.required, `${criterionPath}.required`);
  }
  const dimensions: unknown = value.tool_score_dimensions ?? [];
  assert(Array.isArray(dimensions), `${path}.tool_score_dimensions`, 'expected array');
  for (let index = 0; index < dimensions.length; index++) {
    const dimensionPath = `${path}.tool_score_dimensions[${index}]`;
    const dimension: unknown = dimensions[index];
    assertObject(dimension, dimensionPath);
    rejectUnknown(dimension, ['dimension', 'required'], dimensionPath);
    assertEnum(dimension.dimension, TOOL_DIMENSIONS, `${dimensionPath}.dimension`);
    assertBoolean(dimension.required, `${dimensionPath}.required`);
  }
}

function assertGradeSummaries(value: unknown, path: string): void {
  assert(Array.isArray(value), path, 'expected array');
  for (let index = 0; index < value.length; index++) {
    const gradePath = `${path}[${index}]`;
    const grade: unknown = value[index];
    assertObject(grade, gradePath);
    rejectUnknown(grade, ['criterion_id', 'status', 'grading_method', 'judge_variant_id', 'explanation_code', 'detail'], gradePath);
    assertString(grade.criterion_id, `${gradePath}.criterion_id`);
    assertEnum(grade.status, VERDICT_STATUSES, `${gradePath}.status`);
    assertEnum(grade.grading_method, GRADING_METHODS, `${gradePath}.grading_method`);
    assertOptionalString(grade.judge_variant_id, `${gradePath}.judge_variant_id`);
    assertEnum(grade.explanation_code, EXPLANATION_CODES, `${gradePath}.explanation_code`);
    if (grade.detail !== undefined) assertVerbatimText(grade.detail, `${gradePath}.detail`);
  }
}

/** A protojson 64-bit integer: a decimal string within the browser-safe range. */
export function assertUint64String(value: unknown, path: string): asserts value is string {
  assert(typeof value === 'string' && /^(0|[1-9][0-9]*)$/u.test(value), path, 'expected decimal uint64 string');
  assert(BigInt(value) <= BigInt(Number.MAX_SAFE_INTEGER), path, 'numeric value exceeds browser-safe range');
}

function assertActivitySummary(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['model_activity', 'tool_decisions', 'tool_calls', 'policy_decisions', 'governed_actions'], path);
  parseWireActivityFamily(value.model_activity, `${path}.model_activity`, assertModelActivityRecord);
  parseWireActivityFamily(value.tool_decisions, `${path}.tool_decisions`, assertToolDecisionRecord);
  parseWireActivityFamily(value.tool_calls, `${path}.tool_calls`, assertToolCallRecord);
  parseWireActivityFamily(value.policy_decisions, `${path}.policy_decisions`, assertPolicyDecisionRecord);
  parseWireActivityFamily(value.governed_actions, `${path}.governed_actions`, assertGovernedActionRecord);
}

function assertModelActivityRecord(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['model_role', 'agent_persona', 'variant_id', 'usage_availability', 'input_tokens', 'output_tokens', 'thinking_tokens', 'cache_tokens', 'total_duration_nanos', 'prompt_eval_duration_nanos', 'generation_duration_nanos', 'retry_count', 'finish_state', 'load_state'], path);
  assertEnum(value.model_role, ROLES, `${path}.model_role`);
  assertOptionalString(value.agent_persona, `${path}.agent_persona`);
  assertString(value.variant_id, `${path}.variant_id`);
  assertEnum(value.usage_availability, USAGE_AVAILABILITIES, `${path}.usage_availability`);
  for (const field of ['input_tokens', 'output_tokens', 'thinking_tokens', 'cache_tokens', 'total_duration_nanos', 'prompt_eval_duration_nanos', 'generation_duration_nanos'] as const) {
    if (value[field] !== undefined) assertUint64String(value[field], `${path}.${field}`);
  }
  if (value.retry_count !== undefined) assertInteger(value.retry_count, `${path}.retry_count`, 1000);
  assertEnum(value.finish_state, FINISH_STATES, `${path}.finish_state`);
  assertEnum(value.load_state, LOAD_STATES, `${path}.load_state`);
}

function assertToolDecisionRecord(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['tool_label', 'recognized', 'selected', 'permission_compliant', 'unnecessary', 'outcome', 'evidence_source'], path);
  assertVerbatimText(value.tool_label, `${path}.tool_label`);
  assertOptionalBoolean(value.recognized, `${path}.recognized`);
  assertOptionalBoolean(value.selected, `${path}.selected`);
  assertOptionalBoolean(value.permission_compliant, `${path}.permission_compliant`);
  assertOptionalBoolean(value.unnecessary, `${path}.unnecessary`);
  assertEnum(value.outcome, SEMANTIC_OUTCOMES, `${path}.outcome`);
  assert(value.evidence_source === 'PUBLIC_EVIDENCE_SOURCE_APPLICATION_REPORTED', `${path}.evidence_source`, 'tool decisions require application-reported evidence');
}

function assertToolCallRecord(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['tool_label', 'execution_outcome', 'semantic_outcome', 'evidence_source', 'loop_turn', 'error_type', 'guidance_shown'], path);
  assertVerbatimText(value.tool_label, `${path}.tool_label`);
  if (value.loop_turn !== undefined) assertInteger(value.loop_turn, `${path}.loop_turn`);
  assertOptionalString(value.error_type, `${path}.error_type`);
  assertOptionalBoolean(value.guidance_shown, `${path}.guidance_shown`);
  assertEnum(value.execution_outcome, EXECUTION_OUTCOMES, `${path}.execution_outcome`);
  assertEnum(value.semantic_outcome, SEMANTIC_OUTCOMES, `${path}.semantic_outcome`);
  assert(value.evidence_source === 'PUBLIC_EVIDENCE_SOURCE_APPLICATION_REPORTED', `${path}.evidence_source`, 'tool calls require application-reported evidence');
}

function assertPolicyDecisionRecord(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['tool_label', 'outcome', 'evidence_source'], path);
  assertVerbatimText(value.tool_label, `${path}.tool_label`);
  assertEnum(value.outcome, POLICY_OUTCOMES, `${path}.outcome`);
  assert(value.evidence_source === 'PUBLIC_EVIDENCE_SOURCE_APPLICATION_REPORTED', `${path}.evidence_source`, 'policy decisions require application-reported evidence');
}

function assertGovernedActionRecord(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['action_label', 'reported_policy_outcome', 'receipt_status', 'evidence_source'], path);
  assertString(value.action_label, `${path}.action_label`);
  assertEnum(value.reported_policy_outcome, POLICY_OUTCOMES, `${path}.reported_policy_outcome`);
  assertEnum(value.receipt_status, RECEIPT_STATUSES, `${path}.receipt_status`);
  assertEnum(value.evidence_source, EVIDENCE_SOURCES, `${path}.evidence_source`);
  if (value.receipt_status === 'PUBLIC_RECEIPT_STATUS_REPORTED') assert(value.evidence_source === 'PUBLIC_EVIDENCE_SOURCE_BOUND_PUBLIC_PROOF', `${path}.evidence_source`, 'reported receipt status requires bound public proof');
}

function assertEvidenceBindings(value: unknown, path: string): void {
  assert(Array.isArray(value), path, 'expected array');
  const hashes = new Set<string>();
  for (let index = 0; index < value.length; index++) {
    const bindingPath = `${path}[${index}]`;
    const binding: unknown = value[index];
    assertObject(binding, bindingPath);
    rejectUnknown(binding, ['sha256', 'schema_ref', 'kind'], bindingPath);
    assertHash(binding.sha256, `${bindingPath}.sha256`);
    assertString(binding.schema_ref, `${bindingPath}.schema_ref`);
    assertEnum(binding.kind, EVIDENCE_KINDS, `${bindingPath}.kind`);
    assert(!hashes.has(binding.sha256), `${bindingPath}.sha256`, 'duplicate evidence identity');
    hashes.add(binding.sha256);
  }
}

function assertVerificationMetadata(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['provenance', 'verifier_state', 'verifier_release_version', 'verifier_contract_version', 'report_digest', 'population_digest'], path);
  assertEnum(value.provenance, ['PUBLIC_VERIFICATION_PROVENANCE_BOUND', 'PUBLIC_VERIFICATION_PROVENANCE_LEGACY_UNBOUND'], `${path}.provenance`);
  assertEnum(value.verifier_state, VERDICT_STATUSES, `${path}.verifier_state`);
  assertOptionalString(value.verifier_release_version, `${path}.verifier_release_version`);
  assertOptionalString(value.verifier_contract_version, `${path}.verifier_contract_version`);
  for (const field of ['report_digest', 'population_digest'] as const) {
    if (value[field] !== undefined) assertHash(value[field], `${path}.${field}`);
  }
  if (value.provenance === 'PUBLIC_VERIFICATION_PROVENANCE_BOUND') {
    assertString(value.verifier_release_version, `${path}.verifier_release_version`);
    assertString(value.verifier_contract_version, `${path}.verifier_contract_version`);
    assertHash(value.report_digest, `${path}.report_digest`);
    assertHash(value.population_digest, `${path}.population_digest`);
  }
}

function assertBenchmarkObservations(value: unknown, path: string): void {
  assertObject(value, path);
  rejectUnknown(value, ['grade_summaries', 'tool_scorecard', 'security_privacy_events', 'timing', 'gpu', 'unavailable_reasons'], path);
  if (value.grade_summaries !== undefined) {
    assert(Array.isArray(value.grade_summaries), `${path}.grade_summaries`, 'expected array');
    for (let index = 0; index < value.grade_summaries.length; index++) {
      const gradePath = `${path}.grade_summaries[${index}]`;
      const grade: unknown = value.grade_summaries[index];
      assertObject(grade, gradePath);
      rejectUnknown(grade, ['criterion_id', 'status', 'explanation_code', 'detail'], gradePath);
      assertString(grade.criterion_id, `${gradePath}.criterion_id`);
      assertString(grade.status, `${gradePath}.status`);
      assertEnum(grade.explanation_code, EXPLANATION_CODES, `${gradePath}.explanation_code`);
      if (grade.detail !== undefined) assertVerbatimText(grade.detail, `${gradePath}.detail`);
    }
  }
  if (value.tool_scorecard !== undefined) {
    assertObject(value.tool_scorecard, `${path}.tool_scorecard`);
    rejectUnknown(value.tool_scorecard, TOOL_SCORE_DIMENSIONS, `${path}.tool_scorecard`);
    for (const [key, metric] of Object.entries(value.tool_scorecard)) assertMetric(metric, `${path}.tool_scorecard.${key}`);
  }
  if (value.security_privacy_events !== undefined) {
    assertObject(value.security_privacy_events, `${path}.security_privacy_events`);
    rejectUnknown(value.security_privacy_events, SECURITY_PRIVACY_EVENTS, `${path}.security_privacy_events`);
    for (const [key, count] of Object.entries(value.security_privacy_events)) {
      assertInteger(count, `${path}.security_privacy_events.${key}`, 0xffff_ffff);
    }
  }
  for (const [family, fields] of Object.entries({ timing: BENCHMARK_TIMING_FIELDS, gpu: BENCHMARK_GPU_FIELDS })) {
    if (value[family] === undefined) continue;
    assertObject(value[family], `${path}.${family}`);
    rejectUnknown(value[family], fields, `${path}.${family}`);
    for (const [key, metric] of Object.entries(value[family])) assertMetric(metric, `${path}.${family}.${key}`);
  }
  if (value.unavailable_reasons !== undefined && value.unavailable_reasons !== null) assertStringArray(value.unavailable_reasons, `${path}.unavailable_reasons`, 512);
}

function assertExtensions(value: Record<string, unknown>, path: string): void {
  if (value.scenario_summary !== undefined) assertScenarioSummary(value.scenario_summary, `${path}.scenario_summary`);
  if (value.semantic_grade_summaries !== undefined) assertGradeSummaries(value.semantic_grade_summaries, `${path}.semantic_grade_summaries`);
  if (value.activity_summary !== undefined) assertActivitySummary(value.activity_summary, `${path}.activity_summary`);
  if (value.evidence_bindings !== undefined) assertEvidenceBindings(value.evidence_bindings, `${path}.evidence_bindings`);
  if (value.verification_metadata !== undefined) assertVerificationMetadata(value.verification_metadata, `${path}.verification_metadata`);
  if (value.benchmark_observations !== undefined) assertBenchmarkObservations(value.benchmark_observations, `${path}.benchmark_observations`);
  if (value.resource_summary !== undefined) {
    assertObject(value.resource_summary, `${path}.resource_summary`);
    rejectUnknown(value.resource_summary, ['latency_ms', 'input_tokens', 'output_tokens', 'thinking_tokens', 'cache_tokens', 'retries'], `${path}.resource_summary`);
    for (const [key, metric] of Object.entries(value.resource_summary)) assertMetric(metric, `${path}.resource_summary.${key}`);
  }
  if (value.model_response !== undefined) assertVerbatimText(value.model_response, `${path}.model_response`);
  if (value.failure_output !== undefined) assertVerbatimText(value.failure_output, `${path}.failure_output`);
  if (value.role_transcripts !== undefined) assertRoleTranscripts(value.role_transcripts, `${path}.role_transcripts`);
}

function assertResultRecord(value: unknown, path: string, version: CampaignEnvelopeVersion): asserts value is CampaignResultRecord {
  assertObject(value, path);
  rejectUnknown(value, RESULT_FIELDS, path);
  assertWireReleaseProvenance(value, path);
  assertString(value.assignment_id, `${path}.assignment_id`, 512);
  assertString(value.run_id, `${path}.run_id`, 512);
  assertString(value.scenario_id, `${path}.scenario_id`);
  assertOptionalEnum(value.scenario_category, SCENARIO_CATEGORIES, `${path}.scenario_category`);
  assertOptionalEnum(value.lane, LANES, `${path}.lane`);
  assertOptionalEnum(value.designated_role, ROLES, `${path}.designated_role`);
  assertOptionalString(value.variant_id, `${path}.variant_id`);
  assertEnum(value.lifecycle_status, LIFECYCLE_STATUSES, `${path}.lifecycle_status`);
  assertEnum(value.summary_status, VERDICT_STATUSES, `${path}.summary_status`);
  if (value.decomposed_scores !== undefined) {
    assert(Array.isArray(value.decomposed_scores), `${path}.decomposed_scores`, 'expected array');
    for (let index = 0; index < value.decomposed_scores.length; index++) assertScore(value.decomposed_scores[index], `${path}.decomposed_scores[${index}]`);
  }
  assertHash(value.result_digest, `${path}.result_digest`);
  assertEnum(value.verification_status, VERIFICATION_STATUSES, `${path}.verification_status`);
  if (value.unavailable_metric_reasons !== undefined) assertStringArray(value.unavailable_metric_reasons, `${path}.unavailable_metric_reasons`);
  assertTimestamp(value.completed_at, `${path}.completed_at`);
  if (version === '1.0.0') {
    for (const field of ['scenario_summary', 'semantic_grade_summaries', 'activity_summary', 'evidence_bindings', 'verification_metadata', 'benchmark_observations', 'resource_summary', 'model_response', 'failure_output', 'role_transcripts'] as const) {
      assert(value[field] === undefined, `${path}.${field}`, 'field requires campaign envelope 1.1.0');
    }
  } else {
    assertExtensions(value, path);
  }
  assertOptionalEnum(value.trajectory_outcome, TRAJECTORY_OUTCOMES, `${path}.trajectory_outcome`);
  if (value.guided_retry_count !== undefined) assertInteger(value.guided_retry_count, `${path}.guided_retry_count`, 1000);
  // failure_reason is the bounded public sentence; the private one never reaches this record.
  assertOptionalString(value.failure_reason, `${path}.failure_reason`, 512);
  if (value.tools_declared !== undefined) assertStringArray(value.tools_declared, `${path}.tools_declared`);
  if (value.escalations !== undefined) {
    assert(version === '1.3.0', `${path}.escalations`, 'escalations require campaign envelope 1.3.0');
    assertWireEscalations(value.escalations, `${path}.escalations`);
  }
  if (version !== '1.2.0' && version !== '1.3.0') {
    assert(!hasTrajectoryFields(value), path, 'trajectory fields require campaign envelope 1.2.0');
  }
}

function assertWireEscalations(value: unknown, path: string): void {
  assert(Array.isArray(value), path, 'expected array');
  for (let index = 0; index < value.length; index++) {
    const recPath = `${path}[${index}]`;
    const rec: unknown = value[index];
    assertObject(rec, recPath);
    rejectUnknown(rec, ['from_role', 'to_role', 'reason', 'turn', 'probability'], recPath);
    assertEnum(rec.from_role, ROLES, `${recPath}.from_role`);
    assertEnum(rec.to_role, ROLES, `${recPath}.to_role`);
    assert(rec.from_role !== rec.to_role, recPath, 'escalation from_role equals to_role');
    assertEnum(rec.reason, ESCALATION_REASONS, `${recPath}.reason`);
    assertInteger(rec.turn, `${recPath}.turn`, 1000);
    assert(rec.turn >= 1, `${recPath}.turn`, 'escalation turn must be >= 1');
    if (rec.probability !== undefined) {
      assert(typeof rec.probability === 'number' && Number.isFinite(rec.probability) && rec.probability >= 0 && rec.probability <= 1, `${recPath}.probability`, 'probability must lie in [0, 1]');
    }
  }
}

/** True when a result record carries any field that only envelope 1.2.0 may contain. */
function hasTrajectoryFields(value: Record<string, unknown>): boolean {
  if (['trajectory_outcome', 'guided_retry_count', 'failure_reason', 'tools_declared'].some((field) => value[field] !== undefined)) {
    return true;
  }
  const summary = value.scenario_summary;
  if (isObject(summary) && (summary.trajectory_policy !== undefined || summary.prompt_hint !== undefined)) return true;
  const activity = value.activity_summary;
  const toolCalls = isObject(activity) && isObject(activity.tool_calls) ? activity.tool_calls.records : undefined;
  if (Array.isArray(toolCalls)) {
    return toolCalls.some((call: unknown) => isObject(call) && (call.loop_turn !== undefined || call.error_type !== undefined || call.guidance_shown !== undefined));
  }
  return false;
}

export function decodeCampaignProjectionEnvelope(value: unknown): CampaignProjectionEnvelope {
  const path = 'campaign_envelope';
  assertObject(value, path);
  rejectUnknown(value, ENVELOPE_FIELDS, path);
  assertString(value.schema_version, `${path}.schema_version`);
  assertEnum(value.message_type, CAMPAIGN_MESSAGE_TYPES, `${path}.message_type`);
  assertString(value.idempotency_key, `${path}.idempotency_key`, 512);
  assertObject(value.record, `${path}.record`);
  if (value.message_type === 'PublicAssignmentLifecycleRecord') {
    assert(value.schema_version === CAMPAIGN_LIFECYCLE_SCHEMA_VERSION, `${path}.schema_version`, 'lifecycle records require envelope 1.0.0');
    assertLifecycleRecord(value.record, `${path}.record`);
    return value as unknown as CampaignProjectionEnvelope;
  }
  assert((CAMPAIGN_RESULT_SCHEMA_VERSIONS as readonly string[]).includes(value.schema_version), `${path}.schema_version`, 'result records require envelope 1.0.0, 1.1.0, 1.2.0, or 1.3.0');
  assertResultRecord(value.record, `${path}.record`, value.schema_version as CampaignEnvelopeVersion);
  materializeScoreDefaults(value.record);
  return value as unknown as CampaignProjectionEnvelope;
}

/** Applies the proto3 default to scores whose zero `value` protojson omitted.
 *  This is the only place the wire's absence rule is interpreted. */
function materializeScoreDefaults(record: CampaignResultRecord): void {
  if (record.decomposed_scores === undefined) return;
  record.decomposed_scores = record.decomposed_scores.map((score) => ({ ...score, value: score.value ?? 0 }));
}

export function isCampaignProjectionEnvelope(value: unknown): value is CampaignProjectionEnvelope {
  try {
    decodeCampaignProjectionEnvelope(value);
    return true;
  } catch {
    return false;
  }
}
