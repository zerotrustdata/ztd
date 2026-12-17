// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// Credentialed Gateway client for `/api/v1/eval/manage/*`.

import { api } from './api';
import type {
  EvalCommandCatalog,
  EvalCommandRequest,
  EvalExecResponse,
  EvalTaskDeleteResponse,
  EvalTaskDetail,
  EvalTaskListResponse,
  EvalTaskSummary,
} from './evalTypes';
import { Paths } from './paths';

export const evalClient = {
  getCatalog: (signal?: AbortSignal) => api.get<EvalCommandCatalog>(Paths.evalCatalog, { signal }),

  exec: <T = unknown>(req: EvalCommandRequest, signal?: AbortSignal) =>
    api.post<EvalExecResponse<T>>(Paths.evalExec, req, { signal }),

  listTasks: (signal?: AbortSignal) => api.get<EvalTaskListResponse>(Paths.evalTasks, { signal }),

  startTask: (req: EvalCommandRequest, signal?: AbortSignal) =>
    api.post<EvalTaskSummary>(Paths.evalTasks, req, { signal }),

  getTask: <T = unknown>(taskId: string, signal?: AbortSignal) =>
    api.get<EvalTaskDetail<T>>(Paths.evalTask(taskId), { signal }),

  cancelTask: (taskId: string, force = false) =>
    api.post<EvalTaskSummary>(Paths.evalTaskCancel(taskId), { force }),

  deleteTask: (taskId: string) => api.del<EvalTaskDeleteResponse>(Paths.evalTask(taskId)),
};
