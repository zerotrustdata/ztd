// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { Empty, StatusPill, dateTime } from '../../components/ui';
import { formatDurationMS, formatJSONPretty } from '../../lib/evalHelpers';
import { useEval } from '../../state/eval';
import { errorText, useToast } from '../../state/toast';

export function EvalTasksSection() {
  const { tasks, selectedTaskId, selectedTask, selectTask, cancelTask, deleteTask, reloadTasks } = useEval();
  const toast = useToast();

  const onCancel = async (taskId: string, force: boolean) => {
    if (force && !window.confirm('Force-kill this background evaluation task immediately?')) return;
    try {
      await cancelTask(taskId, force);
    } catch (err) {
      toast('error', errorText(err));
    }
  };

  const onDelete = async (taskId: string) => {
    try {
      await deleteTask(taskId);
    } catch (err) {
      toast('error', errorText(err));
    }
  };

  return (
    <div>
      <div className="card">
        <div className="card-head">
          <div>
            <h2>Background Evaluation Tasks</h2>
            <p className="hint" style={{ margin: '2px 0 0' }}>
              Live output, graceful cancellation (`SIGINT`), and exit status for Gateway-managed background `ztd eval` executions.
            </p>
          </div>
          <button type="button" className="btn btn-sm btn-ghost" onClick={() => void reloadTasks()}>
            Refresh
          </button>
        </div>

        {tasks.length === 0 ? (
          <Empty title="No background tasks yet">
            Launch any long-running `ztd eval` operation (runs, rollouts, missions, training jobs, model pulls, backups) in the background to track it here.
          </Empty>
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>Command</th>
                  <th>Status</th>
                  <th>Duration</th>
                  <th>Started</th>
                  <th className="actions">Actions</th>
                </tr>
              </thead>
              <tbody>
                {tasks.map((t) => (
                  <tr key={t.id} className={selectedTaskId === t.id ? 'bound-row' : undefined}>
                    <td>
                      <button type="button" className="api-type-ref mono" onClick={() => selectTask(t.id)}>
                        ztd eval {t.command_key}
                      </button>
                      <div className="hint mono">{t.id}</div>
                    </td>
                    <td>
                      <StatusPill
                        status={t.status === 'canceled' ? 'stopped' : t.status}
                        label={t.status}
                      />
                    </td>
                    <td className="mono">{formatDurationMS(t.duration_ms)}</td>
                    <td className="text-2">{dateTime(t.started_at)}</td>
                    <td className="actions">
                      <div className="row" style={{ justifyContent: 'flex-end', gap: 4 }}>
                        <button type="button" className="btn btn-sm" onClick={() => selectTask(t.id)}>
                          Output
                        </button>
                        {t.status === 'running' ? (
                          <>
                            <button type="button" className="btn btn-sm btn-danger" onClick={() => void onCancel(t.id, false)}>
                              Interrupt
                            </button>
                            <button type="button" className="btn btn-sm btn-danger" onClick={() => void onCancel(t.id, true)}>
                              Force kill
                            </button>
                          </>
                        ) : (
                          <button type="button" className="btn btn-sm btn-ghost" onClick={() => void onDelete(t.id)}>
                            Remove
                          </button>
                        )}
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {selectedTask && (
        <div className="card" style={{ marginTop: 16 }}>
          <div className="card-head">
            <div className="row">
              <h2 className="mono">ztd eval {selectedTask.command_key}</h2>
              <StatusPill
                status={selectedTask.status === 'canceled' ? 'stopped' : selectedTask.status}
                label={selectedTask.status}
              />
              <span className="hint mono">
                exit {selectedTask.exit_code} · {formatDurationMS(selectedTask.duration_ms)}
              </span>
            </div>
            <div className="row">
              {selectedTask.status === 'running' && (
                <>
                  <button type="button" className="btn btn-sm btn-danger" onClick={() => void onCancel(selectedTask.id, false)}>
                    Interrupt
                  </button>
                  <button type="button" className="btn btn-sm btn-danger" onClick={() => void onCancel(selectedTask.id, true)}>
                    Force kill
                  </button>
                </>
              )}
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => selectTask(null)}>
                Close
              </button>
            </div>
          </div>

          {selectedTask.error && (
            <div className="notice notice-error" style={{ marginBottom: 10 }}>
              {selectedTask.error}
            </div>
          )}

          {selectedTask.data !== undefined && (
            <div style={{ marginBottom: 12 }}>
              <div className="hint" style={{ marginBottom: 4 }}>
                Structured Result
              </div>
              <pre className="eval-pre">{formatJSONPretty(selectedTask.data)}</pre>
            </div>
          )}

          <div style={{ marginBottom: 12 }}>
            <div className="hint" style={{ marginBottom: 4 }}>
              Stdout {selectedTask.stdout_truncated ? '(truncated at 2 MiB)' : ''}
            </div>
            <pre className="eval-pre">{selectedTask.stdout || '(empty)'}</pre>
          </div>

          {selectedTask.stderr && (
            <div>
              <div className="hint" style={{ marginBottom: 4 }}>
                Stderr {selectedTask.stderr_truncated ? '(truncated at 2 MiB)' : ''}
              </div>
              <pre className="eval-pre eval-pre-err">{selectedTask.stderr}</pre>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
