// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// The Gateway's evaluation management API (`/api/v1/eval/manage/*`): its wire
// shapes and credentialed client. Sources of truth:
//   internal/models/eval_manage.go
//
// This is the transport. Screens never see it: they read through queries.ts and
// act through actions.ts, which are the only modules that name a command.

import { api } from '../api';
import { Paths } from '../paths';

export interface EvalFlagInput {
  name: string;
  value?: string;
  values?: string[];
  bool?: boolean;
}

/** File content staged by the Gateway in place of a positional argument (`arg:<n>`) or a flag (`flag:<name>`). */
export interface EvalInlineFile {
  target: string;
  name?: string;
  content: string;
}

export interface EvalCommandRequest {
  command: string[];
  args?: string[];
  flags?: EvalFlagInput[];
  stdin?: string;
  inline_files?: EvalInlineFile[];
  timeout_seconds?: number;
  json_output?: boolean;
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

export type EvalTaskStatus = 'running' | 'completed' | 'failed' | 'canceled';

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

export interface EvalTaskDetail extends EvalTaskSummary {
  json_output: boolean;
  data?: unknown;
  stdout?: string;
  stderr?: string;
  stdout_truncated?: boolean;
  stderr_truncated?: boolean;
}

export const evalGateway = {
  exec: (req: EvalCommandRequest) => api.post<EvalExecResponse>(Paths.evalExec, req),
  listTasks: () => api.get<{ tasks?: EvalTaskSummary[] }>(Paths.evalTasks),
  startTask: (req: EvalCommandRequest) => api.post<EvalTaskSummary>(Paths.evalTasks, req),
  getTask: (taskId: string) => api.get<EvalTaskDetail>(Paths.evalTask(taskId)),
  cancelTask: (taskId: string, force: boolean) => api.post<EvalTaskSummary>(Paths.evalTaskCancel(taskId), { force }),
  deleteTask: (taskId: string) => api.del<{ deleted: boolean }>(Paths.evalTask(taskId)),
};
