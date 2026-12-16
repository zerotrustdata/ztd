// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { useCallback, useEffect, useState } from 'react';
import { Empty, StatusPill, dateTime } from '../../components/ui';
import { formatJSONPretty, summarizeRunProgress } from '../../lib/evalHelpers';
import type {
  EvalAssignmentRow,
  EvalAssignmentsPayload,
  EvalRunListPayload,
  EvalRunRow,
} from '../../lib/evalTypes';
import { useEval } from '../../state/eval';
import { errorText, useToast } from '../../state/toast';

type DetailTab = 'overview' | 'assignments' | 'trace';

export function EvalRunsSection() {
  const { execCommand, openCommand } = useEval();
  const toast = useToast();

  const [runs, setRuns] = useState<EvalRunRow[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [includeArchived, setIncludeArchived] = useState(false);
  const [statusFilter, setStatusFilter] = useState('');
  const [campaignFilter, setCampaignFilter] = useState('');

  const [selectedRunId, setSelectedRunId] = useState<string | null>(null);
  const [detailTab, setDetailTab] = useState<DetailTab>('overview');
  const [runDetail, setRunDetail] = useState<unknown>(null);
  const [assignments, setAssignments] = useState<EvalAssignmentRow[]>([]);
  const [failedOnly, setFailedOnly] = useState(false);
  const [traceData, setTraceData] = useState<unknown>(null);
  const [traceScenario, setTraceScenario] = useState('');
  const [traceSummaryOnly, setTraceSummaryOnly] = useState(true);
  const [detailLoading, setDetailLoading] = useState(false);
  const [busyAction, setBusyAction] = useState<string | null>(null);

  const loadRuns = useCallback(async () => {
    setLoading(true);
    try {
      const flags = [];
      if (includeArchived) flags.push({ name: 'archived', bool: true });
      if (statusFilter.trim()) flags.push({ name: 'status', value: statusFilter.trim() });
      if (campaignFilter.trim()) flags.push({ name: 'campaign', value: campaignFilter.trim() });
      const res = await execCommand<EvalRunListPayload>({
        command: ['runs', 'list'],
        flags,
        json_output: true,
      });
      if (!res.ok) {
        setError(res.error || 'Failed to load runs.');
      } else {
        setRuns(res.data?.runs ?? []);
        setError(null);
      }
    } catch (err) {
      setError(errorText(err));
    } finally {
      setLoaded(true);
      setLoading(false);
    }
  }, [execCommand, includeArchived, statusFilter, campaignFilter]);

  useEffect(() => {
    void loadRuns();
  }, [loadRuns]);

  const inspectRun = useCallback(
    async (runId: string, tab: DetailTab = 'overview', onlyFailed = failedOnly) => {
      setSelectedRunId(runId);
      setDetailTab(tab);
      setDetailLoading(true);
      try {
        if (tab === 'overview') {
          const res = await execCommand({ command: ['runs', 'show'], args: [runId], json_output: true });
          setRunDetail(res.ok ? res.data ?? res.stdout : { error: res.error, stderr: res.stderr });
        } else if (tab === 'assignments') {
          const flags = onlyFailed ? [{ name: 'failed', bool: true }] : [];
          const res = await execCommand<EvalAssignmentsPayload>({
            command: ['runs', 'assignments'],
            args: [runId],
            flags,
            json_output: true,
          });
          setAssignments(res.ok ? res.data?.assignments ?? [] : []);
          if (!res.ok) toast('error', res.error || 'Failed to load assignments.');
        } else if (tab === 'trace') {
          const flags = [];
          if (traceScenario.trim()) flags.push({ name: 'scenario', value: traceScenario.trim() });
          if (traceSummaryOnly) flags.push({ name: 'summary', bool: true });
          const res = await execCommand({
            command: ['runs', 'trace'],
            args: [runId],
            flags,
            json_output: true,
          });
          setTraceData(res.ok ? res.data ?? res.stdout : { error: res.error, stderr: res.stderr });
        }
      } catch (err) {
        toast('error', errorText(err));
      } finally {
        setDetailLoading(false);
      }
    },
    [execCommand, failedOnly, toast, traceScenario, traceSummaryOnly],
  );

  const quickAct = async (key: string, command: string[], args: string[], label: string, confirmMsg?: string) => {
    if (confirmMsg && !window.confirm(confirmMsg)) return;
    setBusyAction(key);
    try {
      const res = await execCommand({ command, args, json_output: true });
      if (!res.ok) throw new Error(res.error || `Failed: ${label}`);
      toast('success', label);
      await loadRuns();
    } catch (err) {
      toast('error', errorText(err));
    } finally {
      setBusyAction(null);
    }
  };

  return (
    <div>
      <div className="card">
        <div className="card-head">
          <div>
            <h2>Campaign Runs</h2>
            <p className="hint" style={{ margin: '2px 0 0' }}>
              Start, resume, monitor, cancel, verify, trace, compare, publish, repair, export, archive, or delete runs.
            </p>
          </div>
          <div className="row">
            <button
              type="button"
              className="btn btn-sm btn-primary"
              onClick={() => openCommand({ commandKey: 'runs start', title: 'Start Campaign Run' })}
            >
              Start run
            </button>
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => openCommand({ commandKey: 'quickstart', title: 'One-Cell Quickstart Evaluation' })}
            >
              Quickstart
            </button>
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => openCommand({ commandKey: 'runs compare', title: 'Compare Two Runs' })}
            >
              Compare
            </button>
            <button
              type="button"
              className="btn btn-sm"
              onClick={() =>
                openCommand({ commandKey: 'runs publish', flags: { all: true }, title: 'Publish Runs to Mirror' })
              }
            >
              Publish all
            </button>
            <button type="button" className="btn btn-sm btn-ghost" disabled={loading} onClick={() => void loadRuns()}>
              {loading ? 'Refreshing…' : 'Refresh'}
            </button>
          </div>
        </div>

        <div className="row" style={{ marginBottom: 14 }}>
          <input
            type="search"
            className="input"
            style={{ maxWidth: 220, padding: '6px 10px' }}
            placeholder="Filter by campaign ID…"
            aria-label="Filter runs by campaign"
            value={campaignFilter}
            onChange={(e) => setCampaignFilter(e.target.value)}
          />
          <select
            className="input"
            style={{ maxWidth: 180, padding: '6px 10px' }}
            aria-label="Filter runs by status"
            value={statusFilter}
            onChange={(e) => setStatusFilter(e.target.value)}
          >
            <option value="">All statuses</option>
            <option value="running">running</option>
            <option value="verified">verified</option>
            <option value="verify_failed">verify_failed</option>
            <option value="completed">completed</option>
            <option value="interrupted">interrupted</option>
            <option value="cancelled">cancelled</option>
            <option value="prepared">prepared</option>
          </select>
          <label className="toggle">
            <input
              type="checkbox"
              checked={includeArchived}
              onChange={(e) => setIncludeArchived(e.target.checked)}
            />
            Include archived
          </label>
        </div>

        {error && <div className="notice notice-error" style={{ marginBottom: 12 }}>{error}</div>}

        {loaded && runs.length === 0 ? (
          <Empty title="No evaluation runs found">
            Start a campaign run or launch a Quickstart evaluation above.
          </Empty>
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>Run / Campaign</th>
                  <th>Status</th>
                  <th>Lane</th>
                  <th>Progress</th>
                  <th>Started</th>
                  <th className="actions">Actions</th>
                </tr>
              </thead>
              <tbody>
                {runs.map((run) => {
                  const prog = summarizeRunProgress(run);
                  const isBusy = busyAction === run.run_id;
                  return (
                    <tr key={run.run_id} className={selectedRunId === run.run_id ? 'bound-row' : undefined}>
                      <td>
                        <button
                          type="button"
                          className="api-type-ref mono"
                          onClick={() => void inspectRun(run.run_id, 'overview')}
                        >
                          {run.run_id}
                        </button>
                        <div className="hint mono">
                          {run.campaign_id}
                          {run.archived ? ' · archived' : ''}
                          {run.holder ? ` · PID ${run.holder.pid}@${run.holder.host}` : ''}
                        </div>
                      </td>
                      <td>
                        <StatusPill status={run.status} />
                      </td>
                      <td className="text-2">{run.lane}</td>
                      <td>
                        <div className="mono">
                          {prog.done}/{prog.total} ({prog.percent}%)
                        </div>
                        <div className="hint">
                          Q:{run.queued} R:{run.running} T:{run.terminal} S:{run.stopped}
                        </div>
                      </td>
                      <td className="text-2">{dateTime(run.started_at) || '—'}</td>
                      <td className="actions">
                        <div className="row" style={{ justifyContent: 'flex-end', gap: 4 }}>
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() => void inspectRun(run.run_id, 'overview')}
                          >
                            Inspect
                          </button>
                          {!run.archived && run.queued > 0 && run.status !== 'running' && (
                            <button
                              type="button"
                              className="btn btn-sm btn-primary"
                              onClick={() =>
                                openCommand({
                                  commandKey: 'runs resume',
                                  args: [run.run_id],
                                  flags: { daemon: true },
                                  title: `Resume ${run.run_id}`,
                                })
                              }
                            >
                              Resume
                            </button>
                          )}
                          {run.status === 'running' && (
                            <button
                              type="button"
                              className="btn btn-sm btn-danger"
                              disabled={isBusy}
                              onClick={() =>
                                void quickAct(
                                  run.run_id,
                                  ['runs', 'cancel'],
                                  [run.run_id],
                                  `Cancel requested for ${run.run_id}.`,
                                  `Cancel running evaluation ${run.run_id}?`,
                                )
                              }
                            >
                              Cancel
                            </button>
                          )}
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() =>
                              openCommand({ commandKey: 'runs verify', args: [run.run_id], title: `Verify ${run.run_id}` })
                            }
                          >
                            Verify
                          </button>
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() =>
                              openCommand({ commandKey: 'runs publish', args: [run.run_id], title: `Publish ${run.run_id}` })
                            }
                          >
                            Publish
                          </button>
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() =>
                              openCommand({ commandKey: 'runs export', args: [run.run_id], title: `Export ${run.run_id}` })
                            }
                          >
                            Export
                          </button>
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() =>
                              openCommand({ commandKey: 'runs repair', args: [run.run_id], title: `Repair ${run.run_id}` })
                            }
                          >
                            Repair
                          </button>
                          {run.archived ? (
                            <button
                              type="button"
                              className="btn btn-sm"
                              disabled={isBusy}
                              onClick={() =>
                                void quickAct(run.run_id, ['runs', 'unarchive'], [run.run_id], `Unarchived ${run.run_id}.`)
                              }
                            >
                              Unarchive
                            </button>
                          ) : (
                            <button
                              type="button"
                              className="btn btn-sm"
                              disabled={isBusy}
                              onClick={() =>
                                void quickAct(run.run_id, ['runs', 'archive'], [run.run_id], `Archived ${run.run_id}.`)
                              }
                            >
                              Archive
                            </button>
                          )}
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() =>
                              openCommand({
                                commandKey: 'runs unpublish',
                                args: [run.run_id],
                                title: `Unpublish ${run.run_id}`,
                              })
                            }
                          >
                            Unpublish
                          </button>
                          <button
                            type="button"
                            className="btn btn-sm btn-danger"
                            disabled={isBusy}
                            onClick={() =>
                              void quickAct(
                                run.run_id,
                                ['runs', 'delete'],
                                [run.run_id],
                                `Deleted ${run.run_id}.`,
                                `Permanently delete run ${run.run_id} and withdraw it from the public mirror?`,
                              )
                            }
                          >
                            Delete
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {selectedRunId && (
        <div className="card" style={{ marginTop: 16 }}>
          <div className="card-head">
            <div className="row">
              <h2 className="mono">{selectedRunId}</h2>
              <button
                type="button"
                className="chip"
                aria-pressed={detailTab === 'overview'}
                onClick={() => void inspectRun(selectedRunId, 'overview')}
              >
                Overview
              </button>
              <button
                type="button"
                className="chip"
                aria-pressed={detailTab === 'assignments'}
                onClick={() => void inspectRun(selectedRunId, 'assignments')}
              >
                Assignments
              </button>
              <button
                type="button"
                className="chip"
                aria-pressed={detailTab === 'trace'}
                onClick={() => void inspectRun(selectedRunId, 'trace')}
              >
                Traces
              </button>
            </div>
            <button type="button" className="btn btn-sm btn-ghost" onClick={() => setSelectedRunId(null)}>
              Close
            </button>
          </div>

          {detailLoading ? (
            <div className="row">
              <div className="spinner" />
              <span className="muted">Loading run data…</span>
            </div>
          ) : detailTab === 'overview' ? (
            <pre className="eval-pre">{formatJSONPretty(runDetail)}</pre>
          ) : detailTab === 'assignments' ? (
            <div>
              <div className="row" style={{ marginBottom: 10 }}>
                <label className="toggle">
                  <input
                    type="checkbox"
                    checked={failedOnly}
                    onChange={(e) => {
                      const next = e.target.checked;
                      setFailedOnly(next);
                      void inspectRun(selectedRunId, 'assignments', next);
                    }}
                  />
                  Failed / non-passing only
                </label>
              </div>
              {assignments.length === 0 ? (
                <Empty title="No matching assignments" />
              ) : (
                <div className="table-wrap">
                  <table className="table">
                    <thead>
                      <tr>
                        <th>Assignment</th>
                        <th>Scenario</th>
                        <th>Model / Role</th>
                        <th>Lifecycle</th>
                        <th>Verdict</th>
                        <th className="actions">Trace</th>
                      </tr>
                    </thead>
                    <tbody>
                      {assignments.map((a) => (
                        <tr key={a.assignment_id}>
                          <td className="mono">{a.assignment_id}</td>
                          <td className="mono">{a.scenario_id}</td>
                          <td className="text-2">
                            {a.model_tag || '—'} {a.designated_role ? `(${a.designated_role})` : ''}
                          </td>
                          <td>{a.lifecycle ? <StatusPill status={a.lifecycle} /> : '—'}</td>
                          <td>{a.verdict ? <StatusPill status={a.verdict === 'PASS' ? 'completed' : a.verdict === 'FAIL' ? 'failed' : 'stale'} label={a.verdict} /> : '—'}</td>
                          <td className="actions">
                            <button
                              type="button"
                              className="btn btn-sm"
                              onClick={() =>
                                openCommand({
                                  commandKey: 'runs trace',
                                  args: [selectedRunId, a.assignment_id],
                                  flags: { full: true },
                                  title: `Trace ${a.assignment_id}`,
                                })
                              }
                            >
                              Full trace
                            </button>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          ) : (
            <div>
              <div className="row" style={{ marginBottom: 10 }}>
                <input
                  type="text"
                  className="input mono"
                  style={{ maxWidth: 260, padding: '6px 10px' }}
                  placeholder="Scenario ID filter (optional)…"
                  value={traceScenario}
                  onChange={(e) => setTraceScenario(e.target.value)}
                />
                <label className="toggle">
                  <input
                    type="checkbox"
                    checked={traceSummaryOnly}
                    onChange={(e) => setTraceSummaryOnly(e.target.checked)}
                  />
                  Summary only
                </label>
                <button
                  type="button"
                  className="btn btn-sm btn-primary"
                  onClick={() => void inspectRun(selectedRunId, 'trace')}
                >
                  Load traces
                </button>
              </div>
              <pre className="eval-pre">{formatJSONPretty(traceData)}</pre>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
