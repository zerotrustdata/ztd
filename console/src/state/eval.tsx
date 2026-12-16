// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { evalClient } from '../lib/evalClient';
import type {
  CommandPrefill,
  EvalCommandCatalog,
  EvalCommandRequest,
  EvalExecResponse,
  EvalTaskDetail,
  EvalTaskSummary,
} from '../lib/evalTypes';
import { errorText, useToast } from './toast';

interface EvalContextValue {
  catalog: EvalCommandCatalog | null;
  catalogLoaded: boolean;
  catalogError: string | null;
  tasks: EvalTaskSummary[];
  runningCount: number;
  selectedTaskId: string | null;
  selectedTask: EvalTaskDetail | null;
  commandDrawer: CommandPrefill | null;
  reloadCatalog: () => Promise<void>;
  reloadTasks: () => Promise<void>;
  selectTask: (taskId: string | null) => void;
  execCommand: <T = unknown>(req: EvalCommandRequest) => Promise<EvalExecResponse<T>>;
  startTask: (req: EvalCommandRequest) => Promise<EvalTaskSummary>;
  cancelTask: (taskId: string, force?: boolean) => Promise<void>;
  deleteTask: (taskId: string) => Promise<void>;
  openCommand: (prefill: CommandPrefill) => void;
  closeCommand: () => void;
}

const EvalContext = createContext<EvalContextValue | null>(null);

export function EvalProvider({ children }: { children: ReactNode }) {
  const toast = useToast();
  const [catalog, setCatalog] = useState<EvalCommandCatalog | null>(null);
  const [catalogLoaded, setCatalogLoaded] = useState(false);
  const [catalogError, setCatalogError] = useState<string | null>(null);
  const [tasks, setTasks] = useState<EvalTaskSummary[]>([]);
  const [selectedTaskId, setSelectedTaskId] = useState<string | null>(null);
  const [selectedTask, setSelectedTask] = useState<EvalTaskDetail | null>(null);
  const [commandDrawer, setCommandDrawer] = useState<CommandPrefill | null>(null);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const reloadCatalog = useCallback(async () => {
    try {
      const cat = await evalClient.getCatalog();
      if (!mountedRef.current) return;
      setCatalog(cat);
      setCatalogError(null);
    } catch (err) {
      if (!mountedRef.current) return;
      setCatalogError(errorText(err));
    } finally {
      if (mountedRef.current) setCatalogLoaded(true);
    }
  }, []);

  const reloadTasks = useCallback(async () => {
    try {
      const res = await evalClient.listTasks();
      if (!mountedRef.current) return;
      setTasks(res.tasks ?? []);
    } catch {
      // Non-owner or unavailable eval manage service keeps tasks empty cleanly.
    }
  }, []);

  useEffect(() => {
    void reloadCatalog();
    void reloadTasks();
  }, [reloadCatalog, reloadTasks]);

  const runningCount = useMemo(() => tasks.filter((t) => t.status === 'running').length, [tasks]);

  // Refresh active task summaries & selected task detail while any task is running.
  useEffect(() => {
    if (runningCount === 0) return;
    const timer = window.setInterval(() => {
      void reloadTasks();
      if (selectedTaskId) {
        void evalClient
          .getTask(selectedTaskId)
          .then((detail) => {
            if (mountedRef.current) setSelectedTask(detail);
          })
          .catch(() => {});
      }
    }, 1500);
    return () => window.clearInterval(timer);
  }, [runningCount, reloadTasks, selectedTaskId]);

  useEffect(() => {
    if (!selectedTaskId) {
      setSelectedTask(null);
      return;
    }
    let active = true;
    void evalClient
      .getTask(selectedTaskId)
      .then((detail) => {
        if (active && mountedRef.current) setSelectedTask(detail);
      })
      .catch(() => {
        if (active && mountedRef.current) setSelectedTask(null);
      });
    return () => {
      active = false;
    };
  }, [selectedTaskId, tasks]);

  const execCommand = useCallback(async <T = unknown>(req: EvalCommandRequest): Promise<EvalExecResponse<T>> => {
    return evalClient.exec<T>(req);
  }, []);

  const startTask = useCallback(
    async (req: EvalCommandRequest): Promise<EvalTaskSummary> => {
      const sum = await evalClient.startTask(req);
      if (mountedRef.current) {
        setTasks((prev) => [sum, ...prev.filter((t) => t.id !== sum.id)]);
        setSelectedTaskId(sum.id);
      }
      toast('info', `Started background task: ztd eval ${sum.command_key}`);
      return sum;
    },
    [toast],
  );

  const cancelTask = useCallback(
    async (taskId: string, force = false) => {
      await evalClient.cancelTask(taskId, force);
      toast('info', force ? 'Force stop sent to task.' : 'Graceful interrupt sent to task.');
      await reloadTasks();
    },
    [reloadTasks, toast],
  );

  const deleteTask = useCallback(
    async (taskId: string) => {
      await evalClient.deleteTask(taskId);
      if (mountedRef.current) {
        setTasks((prev) => prev.filter((t) => t.id !== taskId));
        if (selectedTaskId === taskId) setSelectedTaskId(null);
      }
      toast('success', 'Removed task from history.');
    },
    [selectedTaskId, toast],
  );

  const openCommand = useCallback((prefill: CommandPrefill) => {
    setCommandDrawer(prefill);
  }, []);

  const closeCommand = useCallback(() => {
    setCommandDrawer(null);
  }, []);

  const value = useMemo<EvalContextValue>(
    () => ({
      catalog,
      catalogLoaded,
      catalogError,
      tasks,
      runningCount,
      selectedTaskId,
      selectedTask,
      commandDrawer,
      reloadCatalog,
      reloadTasks,
      selectTask: setSelectedTaskId,
      execCommand,
      startTask,
      cancelTask,
      deleteTask,
      openCommand,
      closeCommand,
    }),
    [
      catalog,
      catalogLoaded,
      catalogError,
      tasks,
      runningCount,
      selectedTaskId,
      selectedTask,
      commandDrawer,
      reloadCatalog,
      reloadTasks,
      execCommand,
      startTask,
      cancelTask,
      deleteTask,
      openCommand,
      closeCommand,
    ],
  );

  return <EvalContext.Provider value={value}>{children}</EvalContext.Provider>;
}

export function useEval(): EvalContextValue {
  const ctx = useContext(EvalContext);
  if (!ctx) throw new Error('useEval outside EvalProvider');
  return ctx;
}
