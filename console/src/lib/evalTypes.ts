// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// Strongly typed wire shapes for the Gateway eval management API
// (internal/models/eval_manage.go) and structured `ztd eval --json` responses.

export type EvalTaskStatus = 'running' | 'completed' | 'failed' | 'canceled';

export type EvalFlagType =
  | 'bool'
  | 'string'
  | 'strings'
  | 'int'
  | 'ints'
  | 'uint'
  | 'float'
  | 'duration';

export interface EvalFlagSpec {
  name: string;
  shorthand?: string;
  type: EvalFlagType;
  default?: string;
  description?: string;
  repeatable?: boolean;
}

export interface EvalInlineFileSlot {
  target: string; // "arg:<index>" | "flag:<flag-name>"
  label: string;
  default_name: string;
  format?: string;
  required?: boolean;
}

export interface EvalCommandSpec {
  key: string;
  path: string[];
  group: string;
  name: string;
  use: string;
  short: string;
  long?: string;
  json_supported: boolean;
  long_running?: boolean;
  destructive?: boolean;
  accepts_stdin?: boolean;
  inline_files?: EvalInlineFileSlot[];
  flags?: EvalFlagSpec[];
}

export interface EvalCommandGroup {
  name: string;
  short: string;
  long?: string;
  commands: EvalCommandSpec[];
}

export interface EvalCommandCatalog {
  groups: EvalCommandGroup[];
}

export interface EvalFlagInput {
  name: string;
  value?: string;
  values?: string[];
  bool?: boolean;
}

export interface EvalInlineFile {
  target: string;
  name?: string;
  content: string;
}

export interface EvalCommandRequest {
  command: string[];
  args?: string[];
  flags?: EvalFlagInput[];
  json_output?: boolean;
  stdin?: string;
  inline_files?: EvalInlineFile[];
  timeout_seconds?: number;
}

export interface EvalExecResponse<T = unknown> {
  command_key: string;
  command: string[];
  ok: boolean;
  exit_code: number;
  json_output: boolean;
  data?: T;
  stdout?: string;
  stderr?: string;
  stdout_truncated?: boolean;
  stderr_truncated?: boolean;
  error?: string;
  duration_ms: number;
}

export interface EvalTaskSummary {
  id: string;
  command_key: string;
  command: string[];
  args?: string[];
  status: EvalTaskStatus;
  exit_code: number;
  started_at: string;
  finished_at?: string;
  duration_ms: number;
  error?: string;
}

export interface EvalTaskDetail<T = unknown> extends EvalTaskSummary {
  args?: string[];
  json_output: boolean;
  data?: T;
  stdout?: string;
  stderr?: string;
  stdout_truncated?: boolean;
  stderr_truncated?: boolean;
}

export interface EvalTaskListResponse {
  tasks: EvalTaskSummary[];
}

export interface EvalTaskDeleteResponse {
  deleted: boolean;
}

/* ---------- Domain JSON payloads from `ztd eval ... --json` ---------- */

export interface EvalRunHolder {
  pid: number;
  host: string;
  started_at: string;
}

export interface EvalRunRow {
  run_id: string;
  campaign_id: string;
  status: string;
  lane: string;
  started_at?: string;
  expected_assignments: number;
  queued: number;
  running: number;
  terminal: number;
  stopped: number;
  next_assignment_id?: string;
  archived: boolean;
  holder?: EvalRunHolder;
}

export interface EvalRunListPayload {
  runs: EvalRunRow[];
}

export interface EvalCampaignRow {
  campaign_id: string;
  lane: string;
  model_count: number;
  scenario_count: number;
  repetition_count: number;
  hold_context: boolean;
  model_registry_digest: string;
  catalog_digest: string;
  release?: string;
  release_basis: string;
  stack_count?: number;
  archived: boolean;
  status: string;
  run_ids: string[];
}

export interface EvalCampaignListPayload {
  campaigns: EvalCampaignRow[];
}

export interface EvalCampaignShowPayload extends EvalCampaignRow {
  condition: string;
  suite: string;
  models: string[];
  judge?: string;
  thinking: string;
  runs: EvalRunRow[];
  cells_per_run: number;
  cells_per_run_l2_enforced: number;
  investigation_mode?: string;
  investigation_id?: string;
  data_operator_id?: string;
}

export interface EvalModelRow {
  served_model_tag: string;
  variant_id: string;
  model_digest: string;
  model_family?: string;
  parameter_count?: number;
  formatted_parameter_count?: string;
  quantization?: string;
  scopes?: string[];
}

export interface EvalModelListPayload {
  variants: EvalModelRow[];
}

export interface EvalSuiteSummary {
  id: string;
  version: string;
  description?: string;
  builtin?: boolean;
  source?: string;
  scenario_count: number;
}

export interface EvalSuiteListPayload {
  suites: EvalSuiteSummary[];
}

export interface EvalSuiteScenarioRow {
  scenario_id: string;
  category: string;
  grading_method: string;
  trajectory_policy: string;
  eligible_roles: string[];
}

export interface EvalSuiteShowPayload extends EvalSuiteSummary {
  catalog_digest: string;
  scenarios: EvalSuiteScenarioRow[];
}

export interface EvalFormationSummary {
  id: string;
  display_name: string;
  description: string;
  estimated_vram_mib: number;
  max_vram_mib: number;
  delegated_primary: boolean;
  sovereign_model_count: number;
}

export interface EvalFormationListPayload {
  formations: EvalFormationSummary[];
}

export interface EvalFormationShowRole {
  role: string;
  variant_id: string;
  display_name: string;
  provider: string;
  family: string;
  served_model_tag: string;
  trust: string;
  estimated_vram_mib: number;
}

export interface EvalFormationShowPayload {
  id: string;
  display_name: string;
  description: string;
  estimated_vram_mib: number;
  max_vram_mib: number;
  roles: EvalFormationShowRole[];
}

export interface EvalNamedRolloutSummary {
  name: string;
  campaigns?: string[];
  campaign_count?: number;
  executions?: number;
  latest_status?: string;
  updated_at?: string;
}

export interface EvalRolloutQueueEntry {
  model_tag?: string;
  served_model_tag?: string;
  variant_id?: string;
  status: string;
  reason?: string;
  last_run_id?: string;
  updated_at?: string;
}

export interface EvalTrainingJobSummary {
  name: string;
  base_model?: string;
  objective?: string;
  status?: string;
  steps_total?: number;
  steps_completed?: number;
  updated_at?: string;
}

export interface EvalAssignmentRow {
  assignment_id: string;
  scenario_id: string;
  model_tag?: string;
  designated_role?: string;
  repetition?: number;
  lifecycle?: string;
  verdict?: string;
  failed_grades?: string[];
}

export interface EvalAssignmentsPayload {
  run_id?: string;
  assignments: EvalAssignmentRow[];
}

export interface CommandPrefill {
  commandKey: string;
  args?: string[];
  flags?: Record<string, string | boolean | string[]>;
  inlineFiles?: Record<string, { name?: string; content: string }>;
  stdin?: string;
  mode?: 'sync' | 'task';
  title?: string;
}
