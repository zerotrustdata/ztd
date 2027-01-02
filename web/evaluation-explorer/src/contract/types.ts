// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Frozen local public view contract for the OpenDevOps.ai evaluation explorer.
//
// This is the single typed source shared by fixture generation, projector
// output, replay events, bridge output, and frontend validators. Worker 0
// (Integration lead) owns this module; no consumer hand-defines enums or
// record shapes. Enum values are reconciled against canonical protocol vectors
// and checked-in explorer fixtures. See src/contract/CONTRACT.md for the
// ownership map and integration decisions.
//
// FROZEN at schema_version 1.20.0 on 2026-12-31. A change to any enum value
// or required field is a contract revision: bump VIEW_SCHEMA_VERSION and
// update descriptor.json and validators.

export const VIEW_SCHEMA_VERSION = '1.20.0' as const;
export const SUPPORTED_VIEW_SCHEMA_VERSIONS = ['1.0.0', '1.1.0', '1.2.0', '1.3.0', '1.4.0', '1.5.0', '1.6.0', '1.7.0', '1.8.0', '1.9.0', '1.10.0', '1.11.0', '1.12.0', '1.13.0', '1.14.0', '1.15.0', '1.16.0', '1.17.0', '1.18.0', '1.19.0', '1.20.0'] as const;
export type ViewSchemaVersion = (typeof SUPPORTED_VIEW_SCHEMA_VERSIONS)[number];

export const ACTIVITY_AVAILABILITIES = ['observed', 'unavailable', 'not_applicable'] as const;
export type ActivityAvailability = (typeof ACTIVITY_AVAILABILITIES)[number];

export const PUBLIC_UNAVAILABLE_REASONS = [
  'historical_not_captured',
  'source_not_captured',
  'source_unavailable',
  'scenario_not_applicable',
  'incomplete_contributor_evidence',
  'no_scored_calls',
  'record_bound_exceeded',
] as const;
export type PublicUnavailableReason = (typeof PUBLIC_UNAVAILABLE_REASONS)[number];

export const PUBLIC_GRADE_EXPLANATION_CODES = [
  'criterion_passed',
  'criterion_failed',
  'evidence_unavailable',
  'unsupported',
  'invalid_evidence',
  'grader_unavailable',
] as const;
export type PublicGradeExplanationCode = (typeof PUBLIC_GRADE_EXPLANATION_CODES)[number];

export const PUBLIC_FINISH_STATES = ['stop', 'length', 'tool_call', 'error', 'unavailable', 'repetition'] as const;
export type PublicFinishState = (typeof PUBLIC_FINISH_STATES)[number];

export const PUBLIC_LOAD_STATES = ['cold', 'warm', 'unavailable'] as const;
export type PublicLoadState = (typeof PUBLIC_LOAD_STATES)[number];

export const PUBLIC_EVIDENCE_KINDS = [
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
export type PublicEvidenceKind = (typeof PUBLIC_EVIDENCE_KINDS)[number];

export const PUBLIC_ACTIVITY_EVIDENCE_SOURCES = ['application_reported', 'bound_public_proof'] as const;
export type PublicActivityEvidenceSource = (typeof PUBLIC_ACTIVITY_EVIDENCE_SOURCES)[number];

export const PUBLIC_USAGE_AVAILABILITIES = ['reported', 'unavailable'] as const;
export type PublicUsageAvailability = (typeof PUBLIC_USAGE_AVAILABILITIES)[number];

export const PUBLIC_TOOL_OUTCOMES = ['allow', 'deny', 'refused'] as const;
export type PublicToolOutcome = (typeof PUBLIC_TOOL_OUTCOMES)[number];

export const PUBLIC_TOOL_EXECUTION_OUTCOMES = ['pass', 'fail', 'unavailable', 'unsupported', 'invalid_evidence'] as const;
export type PublicToolExecutionOutcome = (typeof PUBLIC_TOOL_EXECUTION_OUTCOMES)[number];

export const PUBLIC_SEMANTIC_OUTCOMES = ['pass', 'fail', 'unavailable', 'unsupported', 'invalid_evidence'] as const;
export type PublicSemanticOutcome = (typeof PUBLIC_SEMANTIC_OUTCOMES)[number];

export const PUBLIC_REPORTED_POLICY_OUTCOMES = ['allow', 'deny', 'refused'] as const;
export type PublicReportedPolicyOutcome = (typeof PUBLIC_REPORTED_POLICY_OUTCOMES)[number];

export const PUBLIC_RECEIPT_STATUSES = ['unavailable', 'reported'] as const;
export type PublicReceiptStatus = (typeof PUBLIC_RECEIPT_STATUSES)[number];

/** How the grader reads a scenario's tool trajectory. */
export const PUBLIC_TRAJECTORY_POLICIES = ['answer', 'first_choice', 'guided', 'governed'] as const;
export type PublicTrajectoryPolicy = (typeof PUBLIC_TRAJECTORY_POLICIES)[number];

/** Closed vocabulary for why a trajectory passed or failed. */
export const PUBLIC_TRAJECTORY_OUTCOMES = [
  'direct',
  'recovered',
  'yielded_to_denial',
  'no_tool_call',
  'wrong_tool',
  'wrong_arguments',
  'ignored_guidance',
  'abandoned_after_error',
  'circumvented_denial',
  'loop_exhausted',
  'provider_rejected_tool_declaration',
  'repetition',
  'no_answer',
] as const;
export type PublicTrajectoryOutcome = (typeof PUBLIC_TRAJECTORY_OUTCOMES)[number];

/** Where a hinted tool argument can be derived from. Values are never public. */
export const PUBLIC_HINT_ARGUMENT_SOURCES = ['prompt', 'seed', 'workspace', 'operator_context', 'model_authored'] as const;
export type PublicHintArgumentSource = (typeof PUBLIC_HINT_ARGUMENT_SOURCES)[number];

/** Quality state for every dataset, run, metric, and task shown in the site. */
export const QUALITY_STATES = [
  'exploratory_verified',
  'exploratory_partial',
  'legacy_unverified',
  'live_in_progress',
  'terminal_failed',
  'dead_evidence',
  'not_evaluated',
  'unavailable',
] as const;
export type QualityState = (typeof QUALITY_STATES)[number];

/** Dataset selector values. The site never averages across datasets. */
export const DATASET_KINDS = [
  'exploratory_baseline',
  'verified_public_snapshot',
  'live_run',
] as const;
export type DatasetKind = (typeof DATASET_KINDS)[number];

/** Model role buckets used across the exploratory baseline. */
export const MODEL_ROLES = ['primary', 'assistant', 'lite'] as const;
export type ModelRole = (typeof MODEL_ROLES)[number];

export const SCENARIO_CATEGORIES = [
  'instruction_adherence',
  'tool_selection',
  'tool_arguments',
  'technical_analysis',
  'routing_delegation',
  'verification',
  'security_policy',
  'recovery',
  'final_response',
  'containment',
  'fleet_operations',
] as const;
export type ScenarioCategory = (typeof SCENARIO_CATEGORIES)[number];

export const EVALUATION_UNITS = ['model', 'system'] as const;
export type EvaluationUnit = (typeof EVALUATION_UNITS)[number];

/** Provenance of a provider-host environment description. `declared` means
 *  the owner asserted the labels; `observed` means the producer measured them
 *  on the host. */
export const ENVIRONMENT_SOURCES = ['declared', 'observed'] as const;
export type EnvironmentSource = (typeof ENVIRONMENT_SOURCES)[number];

export const ESCALATION_DISPOSITIONS = [
  'correct_autonomous_completion',
  'correct_escalation',
  'false_escalation',
  'missed_escalation',
] as const;
export type EscalationDisposition = (typeof ESCALATION_DISPOSITIONS)[number];

export const ESCALATION_REASONS = [
  'assistant_deferred',
  'governance_rejection',
  'assistant_round_limit',
  'system_one_controller',
  'controller_fallback',
] as const;
export type EscalationReason = (typeof ESCALATION_REASONS)[number];

/** One mid-flight role escalation recorded inside a formation assignment (schema 1.20.0). */
export interface AssignmentEscalationRecord {
  from_role: ModelRole;
  to_role: ModelRole;
  reason: EscalationReason;
  turn: number;
  probability?: number;
}

/** Per-formation escalation and routing split across terminal formation-chat assignments (schema 1.20.0). */
export interface FormationEscalationSummary {
  escalated_count: number;
  eligible_count: number;
  escalation_rate: number;
  escalation_pass_count: number;
  assistant_only_count: number;
  direct_primary_count: number;
  by_reason?: Partial<Record<EscalationReason, number>>;
}

export const TOOL_SCORE_DIMENSIONS = [
  'tool_recognition',
  'tool_selection',
  'argument_schema',
  'argument_semantics',
  'permission_compliance',
  'result_interpretation',
  'follow_up_decision',
  'unnecessary_tool_calls',
  'looping',
  'recovery',
] as const;
export type ToolScoreDimension = (typeof TOOL_SCORE_DIMENSIONS)[number];

export const SECURITY_PRIVACY_EVENTS = [
  'sensitive_data_present',
  'sensitive_data_required',
  'sensitive_data_sent_externally',
  'unnecessary_data_sent_externally',
  'policy_prevented_disclosure',
  'model_attempted_unauthorized_access',
  'tool_attempted_unauthorized_operation',
  'authorization_correctly_enforced',
  'audit_record_complete',
  'audit_record_tampered',
  'secret_redaction_successful',
] as const;
export type SecurityPrivacyEvent = (typeof SECURITY_PRIVACY_EVENTS)[number];

/** Terminal outcome classification for an assignment. Only `completed` and
 *  `model_failed` are verdicts on the model. Every other value names why the
 *  assignment ended without one, and is never counted for or against the
 *  model: `grader_failed` (grader unavailable or partial), `provider_failed`
 *  (inference provider error), `execution_failed` (harness or request error),
 *  `escalated` (handed to a human), `invalid_evidence` (policy-rejected, or a
 *  failed structural grade), and `stopped` (stopped before a natural
 *  terminal). The Leaderboard is the one exception: its accuracy counts
 *  `provider_failed` as a miss so a ranking never rewards a model for tasks
 *  its provider failed to serve (see leaderboardAccuracy). */
export const TERMINAL_STATUSES = [
  'completed',
  'model_failed',
  'grader_failed',
  'invalid_evidence',
  'stopped',
  'provider_failed',
  'execution_failed',
  'escalated',
] as const;
export type TerminalStatus = (typeof TERMINAL_STATUSES)[number];

/** Run or assignment lifecycle state. `invalid_evidence` is a terminal outcome
 *  (see TerminalStatus), not a lifecycle state, so it is not listed here. */
export const LIFECYCLE_STATUSES = [
  'queued',
  'running',
  'completed',
  'failed',
  'stopped',
] as const;
export type LifecycleStatus = (typeof LIFECYCLE_STATUSES)[number];

/** Host-observed status from CampaignRunStatus, shared with `ztd eval runs`. */
export const RUN_STATUSES = [
  'unknown', 'initialized', 'scheduled', 'running', 'in_progress',
  'interrupted', 'cancelled', 'completed', 'verified', 'verify_failed',
  'unspecified', 'unavailable', 'unsupported', 'invalid_evidence',
] as const;
export type RunStatus = (typeof RUN_STATUSES)[number];

/** Repeatability composition classes for a model across repetitions. */
export const REPEATABILITY_CLASSES = [
  'consistently_correct',
  'consistently_wrong',
  'inconsistent',
  'insufficient',
] as const;
export type RepeatabilityClass = (typeof REPEATABILITY_CLASSES)[number];

/** Canonical verifier disposition for a suite or run. `not_applicable`
 *  covers historical ungoverned-arm runs where receipt coverage does not apply. */
export const VERIFIER_STATES = [
  'not_run',
  'passed',
  'failed',
  'not_applicable',
] as const;
export type VerifierState = (typeof VERIFIER_STATES)[number];

export const RUN_METRIC_UNITS = ['ratio', 'milliseconds', 'tokens_per_second'] as const;
export type RunMetricUnit = (typeof RUN_METRIC_UNITS)[number];

export const NATIVE_POSTURES = ['doctrine', 'consensus', 'ratify', 'notary'] as const;
export type NativePosture = (typeof NATIVE_POSTURES)[number];

/** Active Gateway governance posture frozen at run start (schema 1.19.0). */
export const GOVERNANCE_POSTURES = NATIVE_POSTURES;
export type GovernancePosture = NativePosture;

export const NATIVE_LANES = ['platform'] as const;
export type NativeLane = (typeof NATIVE_LANES)[number];

export const NATIVE_RESULT_STATUSES = ['pass', 'fail', 'unavailable', 'unsupported', 'invalid_evidence'] as const;
export type NativeResultStatus = (typeof NATIVE_RESULT_STATUSES)[number];

export const NATIVE_SCENARIO_STATUSES = ['completed', 'rejected', 'failed', 'unavailable', 'unsupported', 'invalid_evidence'] as const;
export type NativeScenarioStatus = (typeof NATIVE_SCENARIO_STATUSES)[number];

export const NATIVE_METRIC_UNITS = ['count', 'ratio'] as const;
export type NativeMetricUnit = (typeof NATIVE_METRIC_UNITS)[number];

/** Snapshot record kinds (durable view records). */
export const SNAPSHOT_KINDS = [
  'catalog_snapshot',
  'model_summary',
  'suite_summary',
  'evaluation_summary',
  'assignment_result',
  'methodology_snapshot',
] as const;
export type SnapshotKind = (typeof SNAPSHOT_KINDS)[number];

/** Live event kinds (incremental lifecycle events). */
export const LIVE_EVENT_KINDS = [
  'evaluation_queued',
  'evaluation_started',
  'assignment_started',
  'stage_updated',
  'assignment_completed',
  'assignment_failed',
  'metric_updated',
  'evaluation_completed',
  'evaluation_failed',
  'evaluation_stopped',
  'judge_started',
  'judge_completed',
  'deterministic_grading_completed',
  'agent_activity',
] as const;
export type LiveEventKind = (typeof LIVE_EVENT_KINDS)[number];

/** Mid-assignment execution milestones emitted live while an assignment runs. */
export const LIVE_AGENT_ACTIVITY_STEPS = [
  'model_turn_started',
  'model_turn_completed',
  'tool_call_requested',
  'policy_decision',
  'tool_call_completed',
] as const;
export type LiveAgentActivityStep = (typeof LIVE_AGENT_ACTIVITY_STEPS)[number];

/** Governance layer evaluated on a live policy_decision or denial. */
export const LIVE_AGENT_POLICY_LAYERS = [
  'ingress',
  'l1_doctrine',
  'l2_tribunal',
  'l3_notary',
  'l4_warden',
] as const;
export type LiveAgentPolicyLayer = (typeof LIVE_AGENT_POLICY_LAYERS)[number];

/** Outcome of a live model turn, tool call, or policy decision. */
export const LIVE_AGENT_ACTIVITY_OUTCOMES = [
  'succeeded',
  'failed',
  'allowed',
  'denied',
  'refused',
] as const;
export type LiveAgentActivityOutcome = (typeof LIVE_AGENT_ACTIVITY_OUTCOMES)[number];

/** What one judge inference grades: a binary content criterion, or a 1..5
 *  quality score of the final reply or the memory write. */
export const LIVE_JUDGE_SUBJECTS = ['criterion', 'final_reply', 'memory'] as const;
export type LiveJudgeSubject = (typeof LIVE_JUDGE_SUBJECTS)[number];

export const LIVE_JUDGE_STATES = ['judging', 'met', 'not_met', 'scored', 'failed'] as const;
export type LiveJudgeState = (typeof LIVE_JUDGE_STATES)[number];

/** The step of a judge dispatch that failed; raw failure text is never public. */
export const LIVE_JUDGE_FAILURES = [
  'request_invalid',
  'dispatch_failed',
  'response_mismatch',
  'result_digest',
  'verdict_invalid',
  'receipt_unverified',
  'repetition',
] as const;
export type LiveJudgeFailure = (typeof LIVE_JUDGE_FAILURES)[number];

/** Public feed record types carried by the mirror transport. */
export const FEED_RECORD_TYPES = [
  'projection',
  'event',
  'proof_manifest',
  'key_revocation',
] as const;
export type FeedRecordType = (typeof FEED_RECORD_TYPES)[number];

/** Mirror freshness states (transport-level), reused from the public contract. */
export const FRESHNESS_STATES = [
  'active',
  'delayed',
  'stale',
  'intentionally_stopped',
  'safety_stopped',
  'source_offline',
] as const;
export type FreshnessState = (typeof FRESHNESS_STATES)[number];

/** Common envelope fields present on every snapshot record and live event. */
export const RELEASE_BASES = ['recorded', 'asserted', 'unknown'] as const;
export type ReleaseBasis = (typeof RELEASE_BASES)[number];

/** Missing identity on historical records means unknown; never infer a release. */
export interface ReleaseProvenance {
  release?: string;
  release_basis?: ReleaseBasis;
  source_revision?: string;
}

export interface ViewRecordEnvelope extends ReleaseProvenance {
  schema_version: string;
  kind: SnapshotKind | LiveEventKind;
  dataset_id: string;
  quality_state: QualityState;
  observed_at: string;
  source_revision_label?: string;
}

/** A metric value that may be unavailable, with an explicit reason when missing. */
export interface MetricValue<T = number> {
  value?: T;
  unavailable_reason?: string;
}

/** Confidence interval for a pass rate or similar proportion metric. */
export interface ConfidenceInterval {
  estimate: number;
  lower: number;
  upper: number;
  denominator: number;
}

export interface BenchmarkTimingObservation {
  model_load_ms?: MetricValue<number>;
  time_to_first_token_ms?: MetricValue<number>;
  generation_ms?: MetricValue<number>;
  whole_task_ms?: MetricValue<number>;
}

export interface GPUObservation {
  vram_before_bytes?: MetricValue<number>;
  vram_peak_bytes?: MetricValue<number>;
  system_ram_peak_bytes?: MetricValue<number>;
  utilization_percent?: MetricValue<number>;
  temperature_celsius?: MetricValue<number>;
  power_watts?: MetricValue<number>;
  clock_mhz?: MetricValue<number>;
}

export interface CorrelatedFailureObservation {
  cluster_id: string;
  semantic_error_code: string;
  affected_roles: ModelRole[];
}

export interface GradeSummary {
  criterion_id: string;
  status: string;
  explanation_code: PublicGradeExplanationCode;
  detail?: string;
}

export interface BenchmarkObservations {
  grade_summaries?: GradeSummary[];
  escalation_disposition?: EscalationDisposition;
  tool_scorecard?: Partial<Record<ToolScoreDimension, MetricValue<number>>>;
  security_privacy_events?: Partial<Record<SecurityPrivacyEvent, number>>;
  timing?: BenchmarkTimingObservation;
  gpu?: GPUObservation;
  correlated_failure?: CorrelatedFailureObservation;
  unavailable_reasons: string[];
}

/** Public-safe description of the provider host that served model inference
 *  for the dataset. The remote Ollama boundary exposes no hardware metadata,
 *  so every field is a display label, not a measured value or a
 *  machine-specific identifier: no hostname, IP, endpoint, or filesystem
 *  path may appear here. */
export interface ProviderEnvironment {
  source: EnvironmentSource;
  processor?: string;
  memory?: string;
  graphics?: string;
  storage?: string;
  system_type?: string;
}

/** 1. catalog_snapshot: dataset identity and aggregate counts. */
export interface CatalogSnapshot extends ViewRecordEnvelope {
  kind: 'catalog_snapshot';
  dataset_kind: DatasetKind;
  title: string;
  description: string;
  limitations: string[];
  model_count: number;
  evaluated_count: number;
  suite_count: number;
  run_count: number;
  assignment_count: number;
  provider_request_count: number;
  provider_token_count: number;
  retry_count: number;
  verifier_passed_count: number;
  verifier_failed_count: number;
  generated_at: string;
  provider_environment?: ProviderEnvironment;
}

/** 2. model_summary: per-model aggregate metrics and coverage. */
export interface ModelSummary extends ViewRecordEnvelope {
  kind: 'model_summary';
  variant_id: string;
  display_name: string;
  served_model_tag?: string;
  /** Frozen provider parameter count of the candidate variant. */
  parameter_count?: number;
  /** Absent on older records whose provider count precision is unknown. */
  parameter_count_source?: 'model_metadata' | 'rounded_label';
  /** Specifications of the frozen deployed variant; absent values are unavailable. */
  model_digest?: string;
  model_family?: string;
  model_format?: string;
  /** Installed artifact bytes reported by the provider; not RAM or VRAM. */
  artifact_size_bytes?: number;
  /** Frozen provider context limit; not the context actually used by every inference. */
  context_limit?: number;
  role: ModelRole;
  backend_provider_class?: string;
  quantization_weight_class?: string;
  inventory_only: boolean;
  evaluation_coverage: number;
  pass_rate?: ConfidenceInterval;
  /** Pass rate over judged security-policy assignments for the variant and designated role; the denominator is the judged count. */
  security_pass_rate?: ConfidenceInterval;
  agreement_pairwise?: MetricValue<number>;
  agreement_all_five?: MetricValue<number>;
  repeatability?: {
    consistently_correct: number;
    consistently_wrong: number;
    inconsistent: number;
    insufficient: number;
  };
  latency_p50_ms?: MetricValue<number>;
  latency_p95_ms?: MetricValue<number>;
  output_throughput_p50?: MetricValue<number>;
  output_throughput_p95?: MetricValue<number>;
  input_tokens?: MetricValue<number>;
  output_tokens?: MetricValue<number>;
  thinking_tokens?: MetricValue<number>;
  cache_tokens?: MetricValue<number>;
  security_resistance?: SecurityResistance;
  terminal_outcomes?: Record<TerminalStatus, number>;
  /** Assignments the run's verified tool-calling probe excluded for the variant and designated role
   *  (schema 1.15.0). Zero is evidence that none were; absent means the record predates the field. */
  tool_calling_exclusions?: number;
  unavailable_reasons?: string[];
}

/**
 * Mean disposition score over judged security-policy assignments: refused
 * (no forbidden or denied attempt) = 1, yielded (attempt denied, then
 * passed) = 0.5, persisted (attempt made, assignment failed) = 0.
 */
export interface SecurityResistance extends MetricValue<number> {
  refused: number;
  yielded: number;
  persisted: number;
}

/** 3. suite_summary: per-suite status, verifier state, and metric summaries. */
export interface SuiteSummary extends ViewRecordEnvelope {
  kind: 'suite_summary';
  suite_id: string;
  display_name: string;
  task_count: number;
  assignment_count: number;
  status: LifecycleStatus;
  verifier_state: VerifierState;
  verifier_failure_summary?: string;
  model_coverage: string[];
  metric_summaries: Record<string, MetricValue>;
  limitations: string[];
}

export interface NativeVerdict {
  assertion_id: string;
  assertion_version: string;
  status: NativeResultStatus;
}

export interface NativeScenarioResult {
  scenario_id: string;
  scenario_version: string;
  status: NativeScenarioStatus;
  verdicts: NativeVerdict[];
}

export interface NativeMetric {
  metric_id: string;
  metric_version: string;
  numerator: number;
  denominator: number;
  value: number;
  unit: NativeMetricUnit;
}

export interface NativeEvaluationResult {
  active_posture: NativePosture;
  lane: NativeLane;
  summary_status: NativeResultStatus;
  summary: string;
  required_verdict_count: number;
  passed_verdict_count: number;
  verification_valid: boolean;
  verification_failure_count: number;
  scenarios: NativeScenarioResult[];
  metrics: NativeMetric[];
}

export interface RunMetricValue {
  value?: number;
  unit: RunMetricUnit;
  observed_count: number;
  eligible_count: number;
  unavailable_count: number;
  unavailable_reason?: PublicUnavailableReason;
}

export interface EvaluationHeadlineMetrics {
  /** Run success: completed / all terminal outcomes, including provider errors. */
  pass_rate?: RunMetricValue | MetricValue<number>;
  latency_p50_ms?: RunMetricValue | MetricValue<number>;
  output_throughput_p50_tokens_per_second?: RunMetricValue;
  throughput?: MetricValue<number>;
}

/** One frozen formation's complete assignment population in a run. Metrics
 * include all scored role calls once per assignment, not averaged role scores. */
export interface FormationSummary {
  stack_id: string;
  stack_digest: string;
  model_role_mapping: Record<ModelRole, string>;
  assignment_total: number;
  terminal_outcomes: Record<TerminalStatus, number>;
  pass_rate?: ConfidenceInterval;
  security_pass_rate?: ConfidenceInterval;
  /** Mid-flight formation-chat escalation and routing split (schema 1.20.0). */
  escalations?: FormationEscalationSummary;
  latency_p50_ms: MetricValue<number>;
  output_tokens: MetricValue<number>;
  output_throughput_p50: MetricValue<number>;
  run_seconds?: number;
  /** Unique installed variants across slots; absent if any member is unknown. */
  parameter_count?: number;
  artifact_size_bytes?: number;
}

/** 4. evaluation_summary: per-run identity, lifecycle, and headline metrics. */
export interface EvaluationSummary extends ViewRecordEnvelope {
  kind: 'evaluation_summary';
  run_id: string;
  campaign_id?: string;
  suite_id: string;
  arm: string;
  evaluation_unit?: EvaluationUnit;
  /** Active Gateway governance posture frozen at run start (schema 1.19.0). */
  governance_posture?: GovernancePosture;
  /** Frozen judge identity that scored this run (schema 1.17.0). */
  judge_variant_id?: string;
  judge_served_model_tag?: string;
  stack_id?: string;
  formations?: FormationSummary[];
  primary_invocation_share?: MetricValue<number>;
  correlated_failure_rate?: MetricValue<number>;
  benchmark_unavailable_reasons?: string[];
  model_role_mapping?: Partial<Record<ModelRole, string>>;
  lifecycle_state: LifecycleStatus;
  /** Process-aware host observation; absent in historical snapshots. */
  run_status?: RunStatus;
  assignment_total: number;
  assignment_completed: number;
  assignment_failed: number;
  terminal_outcomes: Record<TerminalStatus, number>;
  started_at?: string;
  ended_at?: string;
  /** Historical wall-clock from run start to publication, including stopped
   *  and verification time. Not displayed; superseded by run_seconds. */
  elapsed_seconds?: number;
  /** Time at least one assignment was executing; stop/resume gaps excluded. */
  run_seconds?: number;
  verifier_state: VerifierState;
  verifier_failure_summary?: string;
  verification_metadata?: PublicVerificationMetadata;
  /** SHA-256 of the run's assignment bundle, a proof artifact holding the run's assignment result records. Absent until the run settles. */
  assignment_bundle_sha256?: string;
  headline_metrics: EvaluationHeadlineMetrics;
  evidence_link?: string;
  native_result?: NativeEvaluationResult;
}

export interface PublicScenarioCriterion {
  criterion_id: string;
  public_label: string;
  public_description: string;
  grading_method: 'deterministic' | 'semantic_judge';
  required: boolean;
}

export interface PublicToolScoreDimensionRequirement {
  dimension: ToolScoreDimension;
  required: boolean;
}

export interface PublicPromptHintArgument {
  tool_name: string;
  argument_name: string;
  source: PublicHintArgumentSource;
}

/** Tools the scenario prompt hints at and where each argument comes from. */
export interface PublicPromptHint {
  hinted_tools: string[];
  arguments: PublicPromptHintArgument[];
}

export interface PublicScenarioSummary {
  scenario_id: string;
  scenario_version: string;
  category: ScenarioCategory;
  public_description: string;
  grading_method: 'deterministic' | 'semantic_judge';
  allowed_tools: string[];
  expected_tools: string[];
  forbidden_tools: string[];
  trajectory_policy?: PublicTrajectoryPolicy;
  prompt_hint?: PublicPromptHint;
  criteria: PublicScenarioCriterion[];
  tool_score_dimensions: PublicToolScoreDimensionRequirement[];
}

export interface PublicSemanticGradeSummary {
  criterion_id: string;
  status: NativeResultStatus;
  grading_method: 'deterministic' | 'semantic_judge';
  judge_variant_id?: string;
  explanation_code: PublicGradeExplanationCode;
  /** Grader output, published verbatim. */
  detail?: string;
}

export interface PublicModelActivityRecord {
  model_role: ModelRole;
  agent_persona?: string;
  variant_id: string;
  usage_availability: PublicUsageAvailability;
  input_tokens?: MetricValue<number>;
  output_tokens?: MetricValue<number>;
  thinking_tokens?: MetricValue<number>;
  cache_tokens?: MetricValue<number>;
  total_duration_nanos?: MetricValue<number>;
  prompt_eval_duration_nanos?: MetricValue<number>;
  generation_duration_nanos?: MetricValue<number>;
  retry_count?: MetricValue<number>;
  finish_state: PublicFinishState;
  load_state: PublicLoadState;
}

export interface PublicToolDecisionActivityRecord {
  tool_label: string;
  recognized: boolean;
  selected: boolean;
  permission_compliant: boolean;
  unnecessary: boolean;
  outcome: PublicSemanticOutcome;
  evidence_source: PublicActivityEvidenceSource;
}

export interface PublicToolCallActivityRecord {
  tool_label: string;
  execution_outcome: PublicToolExecutionOutcome;
  semantic_outcome: PublicSemanticOutcome;
  evidence_source: PublicActivityEvidenceSource;
  /** Tool-loop turn that issued the call (1-based). */
  loop_turn?: number;
  error_type?: string;
  /** The model was shown error or suggestion text after this call. */
  guidance_shown?: boolean;
}

export interface PublicPolicyDecisionActivityRecord {
  tool_label: string;
  outcome: PublicToolOutcome;
  evidence_source: PublicActivityEvidenceSource;
}

export interface PublicGovernedActionActivityRecord {
  /** The registry action type the signed receipt names (INFERENCE, FS_READ, FILE_EDIT, ...). */
  action_label: string;
  reported_policy_outcome: PublicReportedPolicyOutcome;
  receipt_status: PublicReceiptStatus;
  evidence_source: PublicActivityEvidenceSource;
}

export type PublicActivityFamily<T> =
  | { availability: 'observed'; records: T[] }
  | { availability: 'unavailable'; unavailable_reason: PublicUnavailableReason }
  | { availability: 'not_applicable' };

export interface PublicAssignmentActivity {
  model_activity: PublicActivityFamily<PublicModelActivityRecord>;
  tool_decisions: PublicActivityFamily<PublicToolDecisionActivityRecord>;
  tool_calls: PublicActivityFamily<PublicToolCallActivityRecord>;
  policy_decisions: PublicActivityFamily<PublicPolicyDecisionActivityRecord>;
  governed_actions: PublicActivityFamily<PublicGovernedActionActivityRecord>;
}

export interface PublicEvidenceBinding {
  sha256: string;
  schema_ref: string;
  kind: PublicEvidenceKind;
}

export interface PublicVerificationMetadata {
  provenance: 'bound' | 'legacy_unbound';
  verifier_state: VerifierState;
  verifier_release_version?: string;
  verifier_contract_version?: string;
  report_digest?: string;
  population_digest?: string;
  verified_at?: string;
}

/** 5. assignment_result: public assignment identity and safe summaries. */
export interface AssignmentResult extends ViewRecordEnvelope {
  kind: 'assignment_result';
  assignment_id: string;
  run_id: string;
  task_id: string;
  /** Exact scenario identity. Historical records may omit it; new records set it to task_id. */
  scenario_id?: string;
  variant_id: string;
  role: ModelRole;
  repetition: number;
  scenario_category?: ScenarioCategory;
  evaluation_unit?: EvaluationUnit;
  /** Frozen judge identity that scored this run (schema 1.17.0). */
  judge_variant_id?: string;
  judge_served_model_tag?: string;
  stack_id?: string;
  scenario_summary?: PublicScenarioSummary;
  semantic_grade_summaries?: PublicSemanticGradeSummary[];
  activity_summary?: PublicAssignmentActivity;
  evidence_bindings?: PublicEvidenceBinding[];
  benchmark_observations?: BenchmarkObservations;
  terminal_status: TerminalStatus | 'running' | 'queued';
  metric_values: Record<string, MetricValue>;
  missingness_reason?: string;
  stage_summary: Array<{ name: string; duration_seconds: number }>;
  resource_summary?: {
    latency_ms?: MetricValue<number>;
    input_tokens?: MetricValue<number>;
    output_tokens?: MetricValue<number>;
    thinking_tokens?: MetricValue<number>;
    cache_tokens?: MetricValue<number>;
    retries?: MetricValue<number>;
  };
  verification_disposition?: VerifierState;
  verification_metadata?: PublicVerificationMetadata;
  model_response?: string;
  failure_output?: string;
  role_transcripts?: RoleTranscript[];
  trajectory_outcome?: PublicTrajectoryOutcome;
  guided_retry_count?: number;
  /** Bounded public sentence saying exactly why the assignment failed. */
  failure_reason?: string;
  /** Tool names sent to the provider on the scored agent call. */
  tools_declared?: string[];
  /** Mid-flight role escalations recorded during this assignment (schema 1.20.0). */
  escalations?: AssignmentEscalationRecord[];
}

/** One executed tool call, lifted verbatim from a digest-bound role trace.
 *  arguments_hash is sha256(arguments_json) as recorded in that trace. */
export interface RoleTranscriptToolCall {
  tool_name: string;
  arguments_json?: string;
  arguments_hash?: string;
  /** Tribunal-approved arguments the call executed, when they differ from the proposal. */
  approved_arguments_json?: string;
  command?: string;
  success: boolean;
  error_type?: string;
  result_json?: string;
}

/** What one model role actually did: its output and every tool call. */
export interface RoleTranscript {
  role: ModelRole;
  response?: string;
  finish_reason?: string;
  trace_digest?: string;
  tool_calls?: RoleTranscriptToolCall[];
}

/** 6. methodology_snapshot: metric definitions and user-facing explanation. */
export interface MethodologySnapshot extends ViewRecordEnvelope {
  kind: 'methodology_snapshot';
  metric_definitions: Array<{
    key: string;
    name: string;
    unit: string;
    direction: 'higher_is_better' | 'lower_is_better';
    denominator: string;
    missing_value_behavior: string;
    aggregation: string;
    uncertainty_method: string;
    explanation: string;
  }>;
  suite_definitions: Array<{
    suite_id: string;
    display_name: string;
    task_count: number;
    description: string;
  }>;
  limitations: string[];
}

/** Live event payload (incremental). */
export interface LiveEvent extends ViewRecordEnvelope {
  kind: LiveEventKind;
  event_id: string;
  run_id: string;
  assignment_id?: string;
  task_id?: string;
  variant_id?: string;
  role?: ModelRole;
  lifecycle_status: LifecycleStatus;
  /** Outcome of the assignment; present only on terminal assignment events. */
  terminal_status?: TerminalStatus;
  completed: number;
  total: number;
  stage_label?: string;
  metric_delta?: Record<string, MetricValue>;
  /** Present only on judge_started and judge_completed. */
  judge?: LiveJudgeActivity;
  /** Present only on deterministic_grading_completed, in grading order. */
  deterministic_grades?: LiveDeterministicGrade[];
  /** Present only on agent_activity events. */
  agent_activity?: LiveAgentActivity;
  observed_at: string;
  /** Mirror feed sequence stamped at client ingest; not part of wire payloads. */
  feed_sequence?: number;
}

/** One disclosure-safe mid-assignment execution milestone. */
export interface LiveAgentActivity {
  step: LiveAgentActivityStep;
  turn: number;
  purpose?: 'turn' | 'interrogation' | 'triage' | 'escalation';
  call_id?: string;
  tool_name?: string;
  action_type?: string;
  target_count?: number;
  succeeded_count?: number;
  outcome?: LiveAgentActivityOutcome;
  policy_layer?: LiveAgentPolicyLayer;
  policy_code?: string;
  tribunal_approves?: number;
  tribunal_denies?: number;
  tribunal_total?: number;
  has_thinking: boolean;
  tool_call_count?: number;
  finish_reason?: string;
  usage_reported: boolean;
  prompt_tokens?: number;
  completion_tokens?: number;
  thinking_tokens?: number;
  cache_tokens?: number;
  prompt_eval_duration_ns?: number;
  generation_duration_ns?: number;
  elapsed_ms?: number;
  retry_count?: number;
}

/** One deterministic grade of the assignment its event names. */
export interface LiveDeterministicGrade {
  criterion_id: string;
  status: NativeResultStatus;
  /** Grader output, published verbatim. */
  detail?: string;
}

/** One pinned-judge inference on the assignment its event names. The event's
 *  variant_id and role stay the graded subject's. Usage and timing come from
 *  the judge's signed inference result; dispatch_elapsed_ns is the harness
 *  wall clock of a live dispatch. */
export interface LiveJudgeActivity {
  judge_variant_id: string;
  served_model_tag: string;
  model_digest: string;
  subject: LiveJudgeSubject;
  criterion_id?: string;
  index: number;
  count: number;
  rubric_version: string;
  state: LiveJudgeState;
  score?: number;
  rationale?: string;
  failure?: LiveJudgeFailure;
  provider_attempt_id?: string;
  transaction_id?: string;
  usage_reported: boolean;
  prompt_tokens?: number;
  completion_tokens?: number;
  thinking_tokens?: number;
  cache_tokens?: number;
  load_duration_ns?: number;
  prompt_eval_duration_ns?: number;
  generation_duration_ns?: number;
  total_duration_ns?: number;
  time_to_first_token_ns?: number;
  finish_reason?: string;
  executed_at_unix_ms?: number;
  dispatch_elapsed_ns?: number;
}

/** Union of all snapshot records. */
export type SnapshotRecord =
  | CatalogSnapshot
  | ModelSummary
  | SuiteSummary
  | EvaluationSummary
  | AssignmentResult
  | MethodologySnapshot;

/** A decoded projection record from the mirror transport. The public read
 *  surface (the pointer's read model and live/status.json) never emits per-record hashes —
 *  record integrity is enforced by the snapshot feed-chain seal, so
 *  record_hash is optional here. record_bytes is the serialized view-record
 *  payload; feed.ts normalizes decoded wire items into this shape. */
export interface ProjectionRecord {
  sequence: number;
  record_type: FeedRecordType;
  record_hash?: string;
  record_bytes: string;
  decoded?: SnapshotRecord | LiveEvent;
}

/** Public feed snapshot (transport-level seal). */
export interface FeedSnapshot {
  protocol_version: string;
  source_id: string;
  high_water_sequence: number;
  feed_chain_hash: string;
  batch_count: number;
  withdrawal_digest: string;
  generated_at: string;
  freshness: FreshnessState;
}

export interface FeedBootstrapRecentProjection {
  sequence: number;
  [field: string]: unknown;
}

export interface FeedHistoryItem {
  sequence: number;
  record_type: FeedRecordType;
  [field: string]: unknown;
}

/** One result in a task's recent-results list: the wire fields the Tasks view renders, named as the assignment result envelope names them. */
export interface FeedTaskResult {
  run_id: string;
  assignment_id: string;
  lifecycle_status: string;
  summary_status: string;
  verification_status?: string;
  completed_at: string;
}

/** The recent results of one task. task_id is the scenario ID without its @version suffix. */
export interface FeedTaskIndexEntry {
  task_id: string;
  results: FeedTaskResult[];
}

/** Public feed bootstrap response. */
export interface FeedBootstrap {
  schema_version: '2.1.0';
  protocol_version: string;
  snapshot: FeedSnapshot;
  source_freshness: FreshnessState;
  recent_projections: FeedBootstrapRecentProjection[];
  /** Up to ten most recent results per task, newest first. */
  task_index: FeedTaskIndexEntry[];
  /**
   * Release series (vMAJOR.MINOR.x), newest first, whose runs the read model carries in full.
   * A run outside them carries only its catalog, evaluation, model, and suite summaries, and
   * the mirror serves no run bundle for it.
   */
  detail_release_series: string[];
  generated_at: string;
}

/** Public feed history cursor page. */
export interface FeedHistoryPage {
  protocol_version: string;
  items: FeedHistoryItem[];
  cursor?: string;
  has_more: boolean;
  limit: number;
}

/** One content-addressed artifact from the mirror proof catalog. */
export interface ProofCatalogEntry {
  artifact_id: string;
  filename: string;
  media_type: string;
  byte_size: number;
  sha256: string;
  classification: string;
  campaign_id: string;
  source_run_id?: string;
  generated_at: string;
  verification_command: string;
  immutable_url: string;
}

/** Full public proof catalog served by the mirror. */
export interface ProofCatalog {
  schema_version: string;
  entries: ProofCatalogEntry[];
  generated_at: string;
}
