// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Evaluation reads and actions for the Evaluations screens. Reads go through
// one QueryCache (lib/eval/queryCache.ts); a change re-reads exactly the
// screens that show it: the console's own actions name what they touch, the
// Gateway's evaluations.changed event names runs and tasks, and a finished
// activity names what it changed (lib/eval/activity.ts).

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from 'react';
import { ApiError } from '../lib/api';
import { readableError, toActivity } from '../lib/eval/activity';
import type { EvalAction } from '../lib/eval/actions';
import { parseEvaluationsChange } from '../lib/eval/changes';
import { evalGateway, type EvalExecResponse, type EvalTaskSummary } from '../lib/eval/gateway';
import type { EvalQuery } from '../lib/eval/queries';
import { QueryCache, type QueryState } from '../lib/eval/queryCache';
import { setupProblem, type SetupProblem } from '../lib/eval/setup';
import { Ev } from '../lib/events';
import { useEval } from './eval';
import { useStreamEvents } from './stream';
import { errorText, useToast } from './toast';

/** A failed evaluation command, with the Gateway's reason in words for a person. */
export class EvalCommandError extends Error {
  readonly raw: string;
  readonly setup: SetupProblem | null;

  constructor(raw: string) {
    const message = readableError(raw);
    super(message);
    this.name = 'EvalCommandError';
    this.raw = raw;
    this.setup = setupProblem(raw);
  }
}

function failureText(res: EvalExecResponse): string {
  return res.error || res.stderr?.trim() || `The command exited with status ${res.exit_code}.`;
}

async function fetchQuery<T>(query: EvalQuery<T>): Promise<T> {
  let res: EvalExecResponse;
  try {
    res = await evalGateway.exec(query.request);
  } catch (err) {
    if (err instanceof ApiError) throw new EvalCommandError(err.message);
    throw err;
  }
  if (!res.ok) throw new EvalCommandError(failureText(res));
  return query.select(res);
}

interface EvalDataValue {
  cache: QueryCache;
  /** Carries out an action. Resolves with the started activity for background work. */
  perform: (action: EvalAction) => Promise<EvalTaskSummary | null>;
}

const EvalDataContext = createContext<EvalDataValue | null>(null);

export function EvalDataProvider({ children }: { children: ReactNode }) {
  const toast = useToast();
  const { tasks, reloadTasks } = useEval();
  const [cache] = useState(() => new QueryCache(fetchQuery));

  // Re-read what a finished activity changed, once, when it finishes.
  const seen = useRef(new Map<string, EvalTaskSummary['status']>());
  useEffect(() => {
    for (const task of tasks) {
      const before = seen.current.get(task.id);
      seen.current.set(task.id, task.status);
      if (before === 'running' && task.status !== 'running') {
        const activity = toActivity(task);
        cache.invalidate(activity.topics.length > 0 ? activity.topics : ['runs', 'campaigns']);
      }
    }
  }, [tasks, cache]);

  useStreamEvents((ev) => {
    if (ev.type !== Ev.EvaluationsChanged) return;
    const change = parseEvaluationsChange(ev.data);
    if (!change) return;
    if (change.subject === 'tasks') {
      void reloadTasks();
      return;
    }
    cache.invalidate(['runs', 'campaigns', `campaign:${change.campaignId}`]);
  });

  const perform = useCallback(
    async (action: EvalAction): Promise<EvalTaskSummary | null> => {
      try {
        if (action.background) {
          const task = await evalGateway.startTask(action.request);
          // Mark the task running before reloadTasks so a fast completion
          // still triggers cache invalidation when tasks update.
          seen.current.set(task.id, 'running');
          await reloadTasks();
          toast('info', action.message);
          return task;
        }
        const res = await evalGateway.exec(action.request);
        if (!res.ok) throw new EvalCommandError(failureText(res));
        cache.invalidate(action.touches);
        toast('success', action.message);
        return null;
      } catch (err) {
        const e = err instanceof EvalCommandError ? err : new EvalCommandError(errorText(err));
        toast('error', e.message);
        throw e;
      }
    },
    [cache, reloadTasks, toast],
  );

  const value = useMemo(() => ({ cache, perform }), [cache, perform]);
  return <EvalDataContext.Provider value={value}>{children}</EvalDataContext.Provider>;
}

export function useEvalData(): EvalDataValue {
  const ctx = useContext(EvalDataContext);
  if (!ctx) throw new Error('useEvalData must be used within EvalDataProvider');
  return ctx;
}

export interface EvalQueryResult<T> extends QueryState<T> {
  /** The failure as the screen should explain it. */
  setup: SetupProblem | null;
  refresh: () => void;
}

/** Watches one evaluation read. Pass null to read nothing. */
export function useEvalQuery<T>(query: EvalQuery<T> | null): EvalQueryResult<T> {
  const { cache } = useEvalData();
  const key = query?.key ?? '';
  // The query object changes identity every render; its key does not.
  const queryRef = useRef(query);
  queryRef.current = query;

  const subscribe = useCallback(
    (listener: () => void) => {
      const q = queryRef.current;
      return q ? cache.subscribe(q, listener) : () => {};
    },
    [cache, key],
  );
  const getSnapshot = useCallback(() => cache.getSnapshot(queryRef.current), [cache, key]);
  const state = useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
  const refresh = useCallback(() => {
    if (queryRef.current) cache.refresh(queryRef.current);
  }, [cache]);
  return { ...state, setup: setupProblem(state.error), refresh };
}
