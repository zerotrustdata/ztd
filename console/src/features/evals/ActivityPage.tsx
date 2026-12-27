// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Activity: long evaluation work (runs, syncs, downloads) that outlives the
// page. Each entry says what it was, how it ended and where its result is.

import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { dateTime, relativeTime } from '../../components/ui';
import { readableError, toActivity, type Activity } from '../../lib/eval/activity';
import { parseEvaluationsChange } from '../../lib/eval/changes';
import { duration } from '../../lib/eval/format';
import { evalGateway, type EvalTaskDetail } from '../../lib/eval/gateway';
import { setupProblem } from '../../lib/eval/setup';
import { Ev } from '../../lib/events';
import { useEval } from '../../state/eval';
import { useStream, useStreamEvents } from '../../state/stream';
import { errorText, useToast } from '../../state/toast';
import { EvalLink, SetupHelp, TaskStatus } from './common';

const MAX_AUTO_RESULT_LOOKUPS = 10;

type Filter = 'all' | 'running' | 'failed';

export function ActivityPage() {
  const { tasks, reloadTasks } = useEval();
  const [filter, setFilter] = useState<Filter>('all');
  const [open, setOpen] = useState<string | null>(null);
  const items = useMemo(
    () => [...tasks].sort((a, b) => b.started_at.localeCompare(a.started_at)).map(toActivity),
    [tasks],
  );
  const visible = items.filter((a) => filter === 'all' || a.status === filter);
  const runningCount = items.filter((a) => a.status === 'running').length;
  const failedCount = items.filter((a) => a.status === 'failed').length;

  useEffect(() => {
    void reloadTasks();
  }, [reloadTasks]);

  return (
    <div className="card">
      <div className="card-head">
        <h2>Activity</h2>
        <div className="row" role="group" aria-label="Show">
          {(
            [
              ['all', `All (${items.length})`],
              ['running', `Running (${runningCount})`],
              ['failed', `Failed (${failedCount})`],
            ] as const
          ).map(([k, label]) => (
            <button key={k} type="button" className={`btn btn-sm ${filter === k ? 'btn-primary' : 'btn-ghost'}`} aria-pressed={filter === k} onClick={() => setFilter(k)}>
              {label}
            </button>
          ))}
        </div>
      </div>
      {items.length === 0 ? (
        <p className="muted">
          Nothing has run from this console yet. Long work you start, like a run or a model sync, shows here while it runs
          and after it ends.
        </p>
      ) : visible.length === 0 ? (
        <p className="muted">Nothing here.</p>
      ) : (
        <ul className="ev-activity">
          {visible.map((a, idx) => (
            <ActivityRow
              key={a.id}
              a={a}
              autoLookupResult={idx < MAX_AUTO_RESULT_LOOKUPS}
              open={open === a.id}
              onToggle={() => setOpen(open === a.id ? null : a.id)}
            />
          ))}
        </ul>
      )}
    </div>
  );
}

function ActivityRow({
  a,
  autoLookupResult,
  open,
  onToggle,
}: {
  a: Activity;
  autoLookupResult: boolean;
  open: boolean;
  onToggle: () => void;
}) {
  const { cancelTask, deleteTask } = useEval();
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const running = a.status === 'running';
  const problem = a.status === 'failed' ? setupProblem(a.error) : null;
  const result = useRunResult(a, autoLookupResult);

  const act = async (fn: () => Promise<void>) => {
    setBusy(true);
    try {
      await fn();
    } catch (err) {
      toast('error', errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <li className={`ev-activity-row ev-activity-${a.status}`}>
      <div className="ev-activity-main">
        <TaskStatus status={a.status} />
        <div className="ev-grow">
          <div className="row">
            <strong>{a.title}</strong>
            {a.subject && a.route.id ? <EvalLink to={a.route}>{a.subject}</EvalLink> : a.subject && <span className="mono">{a.subject}</span>}
            {result?.run_id && (
              <EvalLink to={{ page: 'runs', id: result.run_id }} className="btn btn-sm">
                Open result
              </EvalLink>
            )}
          </div>
          <div className="muted ev-sub">
            <span title={dateTime(a.startedAt)}>{relativeTime(a.startedAt)}</span>
            {!running && ` · took ${duration(a.durationMs)}`}
          </div>
        </div>
        <div className="row">
          {running && (
            <button type="button" className="btn btn-sm btn-danger" disabled={busy} onClick={() => void act(() => cancelTask(a.id, false))}>
              Stop
            </button>
          )}
          <button type="button" className="btn btn-sm btn-ghost" aria-expanded={open} onClick={onToggle}>
            {open ? 'Hide output' : 'Output'}
          </button>
          {!running && (
            <button type="button" className="btn btn-sm btn-ghost" disabled={busy} onClick={() => void act(() => deleteTask(a.id))} aria-label={`Remove ${a.title} from activity`}>
              Remove
            </button>
          )}
        </div>
      </div>
      {a.status === 'failed' &&
        (problem ? <SetupHelp problem={problem} /> : <div className="notice notice-error ev-activity-error">{readableError(a.error)}</div>)}
      {open && <ActivityOutput id={a.id} running={running} />}
    </li>
  );
}

interface ResultShape {
  run_id?: string;
  campaign_id?: string;
  passed?: number;
  cells?: number;
}

/** The run a finished run-creating activity produced, read from its output. */
function useRunResult(a: Activity, enabled: boolean): ResultShape | null {
  const [result, setResult] = useState<ResultShape | null>(null);
  const createsNewRun =
    enabled &&
    a.status === 'completed' &&
    (a.route.page === 'campaigns' || (a.route.page === 'runs' && !a.route.id));
  useEffect(() => {
    if (!createsNewRun) return;
    let alive = true;
    evalGateway
      .getTask(a.id)
      .then((d) => {
        if (alive && d.data && typeof d.data === 'object') setResult(d.data as ResultShape);
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [a.id, createsNewRun]);
  return result;
}

function ActivityOutput({ id, running }: { id: string; running: boolean }) {
  const [detail, setDetail] = useState<EvalTaskDetail | null>(null);
  const [error, setError] = useState<string | null>(null);
  const { state: streamState } = useStream();
  const aliveRef = useRef(true);

  const load = useCallback(() => {
    void evalGateway
      .getTask(id)
      .then((d) => {
        if (!aliveRef.current) return;
        setDetail(d);
        setError(null);
      })
      .catch((err) => {
        if (aliveRef.current) setError(errorText(err));
      });
  }, [id]);

  useEffect(() => {
    aliveRef.current = true;
    load();
    return () => {
      aliveRef.current = false;
    };
  }, [load, running]);

  // Re-sync output if the SSE stream reconnects while the task is running.
  useEffect(() => {
    if (running && streamState === 'open') load();
  }, [running, streamState, load]);

  // The Gateway pushes evaluations.changed (subject: "tasks") whenever a
  // running task writes output (coalesced to 1s) or finishes.
  useStreamEvents((ev) => {
    if (!running || ev.type !== Ev.EvaluationsChanged) return;
    const change = parseEvaluationsChange(ev.data);
    if (change?.subject === 'tasks' && (!change.taskId || change.taskId === id)) {
      load();
    }
  });

  if (error) return <div className="notice notice-error">{error}</div>;
  if (!detail) {
    return (
      <div className="row muted">
        <span className="spinner" /> Loading output…
      </div>
    );
  }
  const result = (detail.data && typeof detail.data === 'object' ? detail.data : {}) as ResultShape;
  return (
    <div className="ev-activity-output">
      {result.run_id && (
        <p>
          Result: <EvalLink to={{ page: 'runs', id: result.run_id }}>{result.run_id}</EvalLink>
          {result.cells !== undefined && result.passed !== undefined && (
            <span className="muted">
              {' '}
              · {result.passed}/{result.cells} passed
            </span>
          )}
        </p>
      )}
      {detail.stdout && (
        <>
          <div className="ev-msg-role">output{detail.stdout_truncated ? ' (truncated)' : ''}</div>
          <pre className="ev-pre ev-pre-scroll">{detail.stdout}</pre>
        </>
      )}
      {detail.stderr && (
        <>
          <div className="ev-msg-role">log{detail.stderr_truncated ? ' (truncated)' : ''}</div>
          <pre className="ev-pre ev-pre-scroll">{detail.stderr}</pre>
        </>
      )}
      {!detail.stdout && !detail.stderr && <p className="muted">No output yet.</p>}
    </div>
  );
}
