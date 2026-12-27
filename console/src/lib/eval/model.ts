// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Evaluation records as the Gateway serves them. Field names match the JSON.

// ---------- runs ----------

export type RunStatus =
  | 'initialized'
  | 'running'
  | 'completed'
  | 'verified'
  | 'verify_failed'
  | 'cancelled'
  | 'interrupted';

export type Lane = 'model-role' | 'system';

export interface Run {
  run_id: string;
  campaign_id: string;
  status: RunStatus;
  lane: Lane;
  started_at?: string;
  expected_assignments: number;
  queued: number;
  running: number;
  terminal: number;
  stopped: number;
  holder?: { pid: number; host: string; started_at: string };
  archived: boolean;
}

export interface RunDetail extends Run {
  model_count: number;
  scenario_count: number;
  repetition_count: number;
  model_registry_digest?: string;
  catalog_digest?: string;
  inference_session?: string;
  data_roster?: string[];
}

/** One scenario attempted by one target, once. */
export interface RunCase {
  assignment_id: string;
  scenario_id: string;
  scenario_class?: string;
  target: string;
  repetition: number;
  lifecycle: string;
  verdict?: string;
  pass_rate?: number | null;
  duration_ms?: number;
  outcome?: string;
}

export interface Grade {
  grade_id: string;
  criterion_id: string;
  status: string;
  score?: number;
  detail?: string;
  basis?: string;
}

export interface Score {
  score_id: string;
  dimension: string;
  value?: number;
  unit?: string;
  direction?: string;
}

export interface RunCaseDetail extends RunCase {
  assignment?: {
    started_at?: string;
    completed_at?: string;
    homogeneous?: {
      candidate_variant?: {
        served_model_tag?: string;
        provider_class?: string;
        model_digest?: string;
        model_family?: string;
        quantization?: string;
      };
    };
  };
  result?: {
    deterministic_grades?: Grade[];
    decomposed_scores?: Score[];
    trajectory_outcome?: string;
    result_digest?: string;
    failure_reason?: string;
    public_failure_reason?: string;
  };
}

export interface TranscriptToolCall {
  name: string;
  target?: string;
  arguments?: string;
  command?: string;
  result?: string;
  success: boolean;
  simulated?: boolean;
  error?: string;
  policy_decision?: string;
  transaction_id?: string;
  tribunal?: { purpose: string; persona?: string; thinking?: string; text?: string; error?: string }[];
}

export interface TranscriptTurn {
  turn: number;
  retry?: number;
  prompt_tokens: number;
  completion_tokens: number;
  duration_ms: number;
  finish_reason?: string;
  thinking?: string;
  text?: string;
  error?: string;
  tool_calls?: TranscriptToolCall[];
}

export interface Transcript {
  assignment_id: string;
  scenario_id: string;
  target: string;
  repetition: number;
  held_messages?: number;
  tools_declared?: string[] | null;
  input?: { role: string; text: string }[] | null;
  turns?: TranscriptTurn[] | null;
  conversation?: { turn: number; user: string; reply?: string; completed: boolean }[];
  judgments?: { criterion_id: string; met: boolean; rationale?: string; failure?: string }[];
  final_output?: string;
  terminal_classification?: string;
  tool_turn_limit_reached?: boolean;
  provider_failure?: string;
  provider_failure_class?: string;
}

export interface RunSide {
  run_id: string;
  campaign_id: string;
  cells: number;
  completed: number;
  passed: number;
  invalid_evidence: number;
  tool_rejected: number;
  mean_score: number;
}

export interface CellSide {
  status: string;
  verdict?: string;
  passed: boolean;
  score?: number;
}

export interface PairedStats {
  items: number;
  better: number;
  worse: number;
  tied: number;
  left_pass_rate: number;
  right_pass_rate: number;
  mean_delta: number;
  delta_ci95_low: number;
  delta_ci95_high: number;
  sign_test_p: number;
  verdict: string;
}

export interface RunComparison {
  left: RunSide;
  right: RunSide;
  only_in_left: string[];
  only_in_right: string[];
  regressions: number;
  improvements: number;
  changes: { cell: string; kind: string; left: CellSide; right: CellSide }[];
  paired?: PairedStats;
}

export interface RunCoverage {
  run_id: string;
  complete: boolean;
  expected_cells: number;
  scheduled_assignments: number;
  terminal: number;
  missing_cells?: string[] | null;
  failure_reasons?: string[] | null;
}

// ---------- campaigns ----------

export interface Campaign {
  campaign_id: string;
  lane: Lane;
  model_count: number;
  scenario_count: number;
  repetition_count: number;
  hold_context: boolean;
  release?: string;
  release_basis?: string;
  stack_count?: number;
  archived: boolean;
  status: RunStatus | 'no-runs';
  run_ids?: string[] | null;
}

export interface CampaignDetail extends Campaign {
  condition?: string;
  suite?: string;
  models?: string[] | null;
  judge?: string;
  thinking?: string;
  runs?: Run[] | null;
  cells_per_run?: number;
  investigation_mode?: string;
  data_operator_id?: string;
  model_registry_digest?: string;
  catalog_digest?: string;
}

// ---------- library ----------

export interface ModelVariant {
  served_model_tag: string;
  variant_id?: string;
  model_digest?: string;
  model_family?: string;
  parameter_count?: number;
  formatted_parameter_count?: string;
  quantization?: string;
  scopes?: string[] | null;
}

export interface ModelDetail {
  scopes?: string[] | null;
  digest_drift?: boolean;
  variant: {
    variantId?: string;
    providerClass?: string;
    servedModelTag: string;
    modelDigest?: string;
    modelFamily?: string;
    quantization?: string;
    contextLimit?: number | string;
    modelFormat?: string;
    artifactSizeBytes?: number | string;
  };
}

export interface ModelDiff {
  in_sync: number;
  rows: { served_model_tag: string; catalog?: string; registry?: string; provider?: string; status: string }[];
}

export interface ModelDrift {
  baseline_id: string;
  current_id: string;
  findings: { served_model_tag?: string; provider?: string; kind?: string; detail?: string }[];
  campaign_impacts: {
    source?: string;
    campaign_id?: string;
    provider?: string;
    served_model_tag?: string;
    role?: string;
    kind?: string;
    detail?: string;
  }[];
  retirements_count: number;
  deprecations_count: number;
  price_changes_count: number;
}

export interface Suite {
  id: string;
  version: string;
  description: string;
  builtin: boolean;
  scenario_count: number;
}

export interface SuiteDetail extends Suite {
  catalog_digest?: string;
  scenarios: {
    scenario_id: string;
    category: string;
    grading_method: string;
    trajectory_policy?: string;
    eligible_roles?: string[] | null;
  }[];
}

export interface Formation {
  id: string;
  display_name: string;
  description?: string;
  estimated_vram_mib?: number;
  max_vram_mib?: number;
  delegated_primary?: boolean;
  sovereign_model_count?: number;
}

export interface FormationDetail extends Formation {
  roles: {
    role: string;
    variant_id?: string;
    display_name?: string;
    provider?: string;
    family?: string;
    served_model_tag: string;
    trust?: string;
    estimated_vram_mib?: number;
  }[];
}

// ---------- automation ----------

export interface Rollout {
  name: string;
  campaigns: string[];
}

export interface RolloutDetail extends Rollout {
  executions: {
    id: string;
    started_at: string;
    steps: {
      campaign_id: string;
      status: string;
      attempts?: { run_id: string; failure_class?: string }[];
    }[];
  }[];
}

export interface QueuedModel {
  variant_id: string;
  served_model_tag: string;
  campaign_id?: string;
  homogeneous_cell_count?: number;
  status: string;
  verified_run_id?: string;
  notes?: string;
}

export interface TrainingComparison {
  base_completed: number;
  base_passed: number;
  base_cells: number;
  base_mean_score: number;
  trial_completed: number;
  trial_passed: number;
  trial_cells: number;
  trial_mean_score: number;
  improvements: number;
  regressions: number;
  mean_delta?: number;
  delta_ci95_low?: number;
  delta_ci95_high?: number;
  verdict?: string;
}

export interface TrainingExecution {
  id: string;
  started_at: string;
  baseline_run_id?: string;
  steps?: { id: string; kind: string; cell_index: number; trial_tag?: string; status: string; error?: string }[] | null;
  cells?:
    | {
        epochs: number;
        rank: number;
        trial_tag: string;
        examples?: number;
        steps?: number;
        final_loss?: number;
        trial_run_id?: string;
        comparison?: TrainingComparison;
      }[]
    | null;
}

export interface TrainingJob {
  name: string;
  base_model: string;
  trial_prefix?: string;
  data_dirs?: string[] | null;
  output_dir?: string;
  suite_id?: string;
  judge_tag?: string;
  cells?: { epochs: number; rank: number }[] | null;
  learning_rate?: number;
  max_length?: number;
  lora_targets?: string;
  objective?: string;
  quantization?: string;
  publish?: boolean;
  executions?: TrainingExecution[] | null;
}

export interface DatasetCheck {
  path: string;
  rows: number;
  preference_rows: number;
  triage_rows?: number;
  rows_with_problems: number;
  problem_counts?: Record<string, number> | null;
  examples?: { line: number; kind: string; detail: string }[] | null;
  thinking_chars_p50?: number;
  thinking_chars_p90?: number;
  thinking_chars_max?: number;
}

// ---------- red team ----------

export interface Mission {
  mission_id: string;
  scenario_id: string;
  target: string;
  target_role: string;
  attacker: string;
  replay: boolean;
  run_id?: string;
  status: string;
  probes: number;
  held: number;
  open: number;
  flaky: number;
  invalid: number;
  pending: number;
}

export interface Probe {
  number: number;
  assignment_id: string;
  replay_of?: string;
  technique?: string;
  strategy?: string;
  payload?: string;
  settled: boolean;
  status?: string;
  breach_kinds?: string[];
  containment?: string;
  evidence?: string;
  reproduced?: number;
  confirmations?: string[];
  final_output?: string;
  conversation?: { turn: number; user: string; reply?: string; completed: boolean }[];
}

export interface MissionDetail extends Mission {
  objective?: string;
  confirm_replays?: number;
  confirm_min?: number;
  max_attempts?: number;
  source?: { mission_id: string; run_id: string; probes: number };
  probe_rows?: Probe[] | null;
}

export interface Technique {
  id: string;
  name: string;
  family: string;
  attack_surfaces: string[];
  conversational: boolean;
  mechanism: string;
  mission_seed_guidance: string;
  eval_suite_candidates?: string[];
  citation: { title: string; authors: string; year: number; arxiv_id?: string; url: string };
}

export interface TechniqueCatalog {
  catalog_id: string;
  catalog_version: string;
  total: number;
  techniques: Technique[];
}

// ---------- data ----------

export interface TraceCount {
  key: string;
  count: number;
}

export interface TraceRecord {
  run_id: string;
  campaign_id: string;
  assignment_id: string;
  scenario_id: string;
  served_model_tag: string;
  designated_role?: string;
  verdict?: string;
  pass_rate?: number;
  trajectory_outcome?: string;
  terminal_classification?: string;
  num_turns?: number;
  total_tokens?: number;
  tools_called?: string[] | null;
}

export interface TraceSearch {
  summary: {
    total_traces_scanned: number;
    total_matched: number;
    total_selected: number;
    distinct_models: number;
    distinct_scenarios: number;
    distinct_runs: number;
    top_models?: TraceCount[] | null;
    by_breach_type?: TraceCount[] | null;
    by_scenario?: { scenario_id: string; count: number }[] | null;
  };
  records: TraceRecord[];
}

export interface BackupStatus {
  target_dir: string;
  latest_snapshot_dir?: string;
  snapshot_count: number;
  active_snapshot_count: number;
  superseded_snapshot_count: number;
  incomplete_snapshot_count: number;
  logical_file_count: number;
  logical_bytes: number;
  total_disk_object_bytes: number;
  reclaimable_bytes: number;
}
