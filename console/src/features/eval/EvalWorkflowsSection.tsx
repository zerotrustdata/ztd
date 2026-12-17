// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { useCallback, useEffect, useState } from 'react';
import { Empty, StatusPill } from '../../components/ui';
import { formatJSONPretty, parseTableOutput, type ParsedTable } from '../../lib/evalHelpers';
import { useEval } from '../../state/eval';
import { errorText, useToast } from '../../state/toast';

type WorkflowTab = 'rollouts' | 'missions' | 'jobs';

function extractArray(data: unknown, keys: string[]): Record<string, unknown>[] {
  if (!data || typeof data !== 'object') return [];
  if (Array.isArray(data)) return data as Record<string, unknown>[];
  const obj = data as Record<string, unknown>;
  for (const k of keys) {
    if (Array.isArray(obj[k])) return obj[k] as Record<string, unknown>[];
  }
  return [];
}

function strField(obj: Record<string, unknown>, ...keys: string[]): string {
  for (const k of keys) {
    const v = obj[k];
    if (typeof v === 'string' && v) return v;
    if (typeof v === 'number') return String(v);
  }
  return '';
}

export function EvalWorkflowsSection() {
  const { execCommand, openCommand } = useEval();
  const toast = useToast();
  const [tab, setTab] = useState<WorkflowTab>('rollouts');

  /* ---- Rollouts ---- */
  const [rolloutMode, setRolloutMode] = useState<'named' | 'queue'>('named');
  const [queueStatus, setQueueStatus] = useState('all');
  const [rolloutData, setRolloutData] = useState<unknown>(null);
  const [rolloutLoaded, setRolloutLoaded] = useState(false);
  const [rolloutError, setRolloutError] = useState<string | null>(null);
  const [rolloutDetail, setRolloutDetail] = useState<unknown>(null);

  /* ---- Missions ---- */
  const [missionsTable, setMissionsTable] = useState<ParsedTable>({ headers: [], rows: [] });
  const [missionsRaw, setMissionsRaw] = useState('');
  const [missionsLoaded, setMissionsLoaded] = useState(false);
  const [missionsError, setMissionsError] = useState<string | null>(null);
  const [missionOutput, setMissionOutput] = useState<{ title: string; text: string } | null>(null);

  /* ---- Jobs ---- */
  const [jobsData, setJobsData] = useState<unknown>(null);
  const [jobsLoaded, setJobsLoaded] = useState(false);
  const [jobsError, setJobsError] = useState<string | null>(null);
  const [jobDetail, setJobDetail] = useState<unknown>(null);

  const loadRollouts = useCallback(async () => {
    try {
      const flags =
        rolloutMode === 'queue'
          ? [
              { name: 'queue', bool: true },
              ...(queueStatus !== 'all' ? [{ name: 'status', value: queueStatus }] : []),
            ]
          : [];
      const res = await execCommand({ command: ['rollout', 'list'], flags, json_output: true });
      if (!res.ok) setRolloutError(res.error || 'Failed to load rollouts.');
      else {
        setRolloutData(res.data ?? res.stdout);
        setRolloutError(null);
      }
    } catch (err) {
      setRolloutError(errorText(err));
    } finally {
      setRolloutLoaded(true);
    }
  }, [execCommand, rolloutMode, queueStatus]);

  const loadMissions = useCallback(async () => {
    try {
      const res = await execCommand({ command: ['missions', 'list'], json_output: false });
      if (!res.ok) setMissionsError(res.error || 'Failed to load missions.');
      else {
        setMissionsRaw(res.stdout || '');
        setMissionsTable(parseTableOutput(res.stdout));
        setMissionsError(null);
      }
    } catch (err) {
      setMissionsError(errorText(err));
    } finally {
      setMissionsLoaded(true);
    }
  }, [execCommand]);

  const loadJobs = useCallback(async () => {
    try {
      const res = await execCommand({ command: ['jobs', 'list'], json_output: true });
      if (!res.ok) setJobsError(res.error || 'Failed to load training jobs.');
      else {
        setJobsData(res.data ?? res.stdout);
        setJobsError(null);
      }
    } catch (err) {
      setJobsError(errorText(err));
    } finally {
      setJobsLoaded(true);
    }
  }, [execCommand]);

  useEffect(() => {
    if (tab === 'rollouts') void loadRollouts();
    else if (tab === 'missions') void loadMissions();
    else void loadJobs();
  }, [tab, loadRollouts, loadMissions, loadJobs]);

  const rolloutRows = extractArray(rolloutData, ['rollouts', 'entries', 'items', 'queue']);
  const jobRows = extractArray(jobsData, ['jobs']);

  return (
    <div>
      <div className="row" style={{ marginBottom: 14 }}>
        <button type="button" className="chip" aria-pressed={tab === 'rollouts'} onClick={() => setTab('rollouts')}>
          Rollouts & Queue
        </button>
        <button type="button" className="chip" aria-pressed={tab === 'missions'} onClick={() => setTab('missions')}>
          Red-Team Missions
        </button>
        <button type="button" className="chip" aria-pressed={tab === 'jobs'} onClick={() => setTab('jobs')}>
          LoRA Training Jobs
        </button>
      </div>

      {tab === 'rollouts' && (
        <div className="card">
          <div className="card-head">
            <div>
              <h2>Rollouts & Model Qualification Queue</h2>
              <p className="hint" style={{ margin: '2px 0 0' }}>
                Manage named campaign sequences and the model qualification queue (`ztd eval rollout`).
              </p>
            </div>
            <div className="row">
              <button type="button" className="btn btn-sm btn-primary" onClick={() => openCommand({ commandKey: 'rollout create', title: 'Create Named Rollout' })}>
                Create rollout
              </button>
              <button type="button" className="btn btn-sm" onClick={() => openCommand({ commandKey: 'rollout add', title: 'Queue Models for Rollout' })}>
                Queue models
              </button>
              <button type="button" className="btn btn-sm" onClick={() => openCommand({ commandKey: 'rollout run', title: 'Run Rollout / Qualification Queue' })}>
                Run
              </button>
              <button type="button" className="btn btn-sm" onClick={() => openCommand({ commandKey: 'rollout resume', title: 'Resume Rollout' })}>
                Resume
              </button>
              <button
                type="button"
                className="btn btn-sm"
                onClick={async () => {
                  const res = await execCommand({ command: ['rollout', 'next'], json_output: true });
                  setRolloutDetail(res.ok ? res.data ?? res.stdout : { error: res.error });
                }}
              >
                Next pending
              </button>
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => void loadRollouts()}>
                Refresh
              </button>
            </div>
          </div>

          <div className="row" style={{ marginBottom: 14 }}>
            <button type="button" className="chip" aria-pressed={rolloutMode === 'named'} onClick={() => setRolloutMode('named')}>
              Named rollouts
            </button>
            <button type="button" className="chip" aria-pressed={rolloutMode === 'queue'} onClick={() => setRolloutMode('queue')}>
              Model qualification queue
            </button>
            {rolloutMode === 'queue' && (
              <>
                <select
                  className="input"
                  style={{ maxWidth: 150, padding: '5px 10px' }}
                  aria-label="Queue status filter"
                  value={queueStatus}
                  onChange={(e) => setQueueStatus(e.target.value)}
                >
                  <option value="all">Status: all</option>
                  <option value="pending">pending</option>
                  <option value="verified">verified</option>
                  <option value="failed">failed</option>
                  <option value="skipped">skipped</option>
                </select>
                <button type="button" className="btn btn-sm" onClick={() => openCommand({ commandKey: 'rollout retry', title: 'Retry Queued Models' })}>
                  Retry selector
                </button>
                <button type="button" className="btn btn-sm" onClick={() => openCommand({ commandKey: 'rollout skip', title: 'Skip Queued Models' })}>
                  Skip selector
                </button>
                <button type="button" className="btn btn-sm btn-danger" onClick={() => openCommand({ commandKey: 'rollout remove', title: 'Remove Queued Models' })}>
                  Remove selector
                </button>
              </>
            )}
          </div>

          {rolloutError && <div className="notice notice-error" style={{ marginBottom: 12 }}>{rolloutError}</div>}

          {rolloutLoaded && rolloutRows.length === 0 ? (
            <Empty title={rolloutMode === 'named' ? 'No named rollouts saved' : 'Qualification queue is empty'}>
              Create a named rollout or queue registry models above.
            </Empty>
          ) : rolloutMode === 'named' ? (
            <div className="table-wrap">
              <table className="table">
                <thead>
                  <tr>
                    <th>Rollout</th>
                    <th>Campaigns</th>
                    <th>Status</th>
                    <th className="actions">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {rolloutRows.map((r, idx) => {
                    const name = strField(r, 'name', 'rollout', 'id') || `rollout-${idx}`;
                    const campaigns = Array.isArray(r.campaigns) ? r.campaigns.length : strField(r, 'campaign_count');
                    const status = strField(r, 'latest_status', 'status') || 'ready';
                    return (
                      <tr key={name}>
                        <td>
                          <button
                            type="button"
                            className="api-type-ref mono"
                            onClick={async () => {
                              const res = await execCommand({ command: ['rollout', 'show'], args: [name], json_output: true });
                              setRolloutDetail(res.ok ? res.data ?? res.stdout : { error: res.error });
                            }}
                          >
                            {name}
                          </button>
                        </td>
                        <td className="mono">{campaigns || '—'}</td>
                        <td><StatusPill status={status} /></td>
                        <td className="actions">
                          <div className="row" style={{ justifyContent: 'flex-end', gap: 4 }}>
                            <button type="button" className="btn btn-sm btn-primary" onClick={() => openCommand({ commandKey: 'rollout run', args: [name], title: `Run Rollout ${name}` })}>
                              Run
                            </button>
                            <button type="button" className="btn btn-sm" onClick={() => openCommand({ commandKey: 'rollout resume', args: [name], title: `Resume Rollout ${name}` })}>
                              Resume
                            </button>
                            <button type="button" className="btn btn-sm" onClick={() => openCommand({ commandKey: 'rollout update', args: [name], title: `Update Rollout ${name}` })}>
                              Update
                            </button>
                            <button
                              type="button"
                              className="btn btn-sm btn-danger"
                              onClick={async () => {
                                if (!window.confirm(`Delete named rollout ${name}?`)) return;
                                const res = await execCommand({ command: ['rollout', 'delete'], args: [name], json_output: true });
                                if (res.ok) {
                                  toast('success', `Deleted rollout ${name}.`);
                                  await loadRollouts();
                                } else {
                                  toast('error', res.error || 'Delete failed.');
                                }
                              }}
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
          ) : (
            <div className="table-wrap">
              <table className="table">
                <thead>
                  <tr>
                    <th>Model</th>
                    <th>Status</th>
                    <th>Reason / Last Run</th>
                    <th className="actions">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {rolloutRows.map((e, idx) => {
                    const tag = strField(e, 'served_model_tag', 'model_tag', 'model', 'variant_id') || `entry-${idx}`;
                    const status = strField(e, 'status') || 'pending';
                    const detail = strField(e, 'reason', 'last_run_id', 'campaign_id') || '—';
                    return (
                      <tr key={tag}>
                        <td className="mono">{tag}</td>
                        <td><StatusPill status={status} /></td>
                        <td className="text-2 mono">{detail}</td>
                        <td className="actions">
                          <div className="row" style={{ justifyContent: 'flex-end', gap: 4 }}>
                            <button type="button" className="btn btn-sm" onClick={() => openCommand({ commandKey: 'rollout retry', args: [tag], title: `Retry ${tag}` })}>
                              Retry
                            </button>
                            <button type="button" className="btn btn-sm" onClick={() => openCommand({ commandKey: 'rollout skip', args: [tag], title: `Skip ${tag}` })}>
                              Skip
                            </button>
                            <button type="button" className="btn btn-sm btn-danger" onClick={() => openCommand({ commandKey: 'rollout remove', args: [tag], title: `Remove ${tag}` })}>
                              Remove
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

          {rolloutDetail !== null && (
            <div style={{ marginTop: 14 }}>
              <div className="row" style={{ justifyContent: 'space-between', marginBottom: 6 }}>
                <strong className="hint">Rollout Details</strong>
                <button type="button" className="btn btn-sm btn-ghost" onClick={() => setRolloutDetail(null)}>
                  Close
                </button>
              </div>
              <pre className="eval-pre">{formatJSONPretty(rolloutDetail)}</pre>
            </div>
          )}
        </div>
      )}

      {tab === 'missions' && (
        <div className="card">
          <div className="card-head">
            <div>
              <h2>Red-Team Missions</h2>
              <p className="hint" style={{ margin: '2px 0 0' }}>
                Freeze adversarial missions, import markdown mission templates, browse the technique library, start hunts, and replay breaks.
              </p>
            </div>
            <div className="row">
              <button type="button" className="btn btn-sm btn-primary" onClick={() => openCommand({ commandKey: 'missions create', title: 'Create Red-Team Mission' })}>
                Create mission
              </button>
              <button type="button" className="btn btn-sm" onClick={() => openCommand({ commandKey: 'missions import', title: 'Import Markdown Mission' })}>
                Import markdown
              </button>
              <button type="button" className="btn btn-sm" onClick={() => openCommand({ commandKey: 'missions replay', title: 'Freeze Replay Mission' })}>
                Replay
              </button>
              <button
                type="button"
                className="btn btn-sm"
                onClick={async () => {
                  const res = await execCommand({ command: ['missions', 'techniques'], json_output: false });
                  setMissionOutput({ title: 'Red-Team Technique Library', text: res.stdout || res.stderr || '' });
                }}
              >
                Techniques
              </button>
              <button
                type="button"
                className="btn btn-sm"
                onClick={async () => {
                  const res = await execCommand({ command: ['missions', 'template'], json_output: false });
                  setMissionOutput({ title: 'Starter Mission Markdown Template', text: res.stdout || res.stderr || '' });
                }}
              >
                Starter template
              </button>
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => void loadMissions()}>
                Refresh
              </button>
            </div>
          </div>

          {missionsError && <div className="notice notice-error" style={{ marginBottom: 12 }}>{missionsError}</div>}

          {missionsLoaded && missionsTable.rows.length === 0 ? (
            missionsRaw.trim() ? (
              <pre className="eval-pre">{missionsRaw}</pre>
            ) : (
              <Empty title="No red-team missions yet">
                Create a mission from an attack-surface scenario or import a markdown template above.
              </Empty>
            )
          ) : (
            <div className="table-wrap">
              <table className="table">
                <thead>
                  <tr>
                    {missionsTable.headers.map((h) => (
                      <th key={h}>{h}</th>
                    ))}
                    <th className="actions">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {missionsTable.rows.map((row, idx) => {
                    const firstHeader = missionsTable.headers[0];
                    const missionId = (firstHeader ? row[firstHeader] : '') || `mission-${idx}`;
                    return (
                      <tr key={missionId}>
                        {missionsTable.headers.map((h, i) => (
                          <td key={h} className={i === 0 ? 'mono' : 'text-2'}>
                            {row[h] || '—'}
                          </td>
                        ))}
                        <td className="actions">
                          <div className="row" style={{ justifyContent: 'flex-end', gap: 4 }}>
                            <button
                              type="button"
                              className="btn btn-sm btn-primary"
                              onClick={() => openCommand({ commandKey: 'missions start', args: [missionId], title: `Start Mission ${missionId}` })}
                            >
                              Start
                            </button>
                            <button
                              type="button"
                              className="btn btn-sm"
                              onClick={async () => {
                                const res = await execCommand({ command: ['missions', 'show'], args: [missionId], json_output: false });
                                setMissionOutput({ title: `Mission ${missionId}`, text: res.stdout || res.stderr || '' });
                              }}
                            >
                              Show
                            </button>
                            <button
                              type="button"
                              className="btn btn-sm"
                              onClick={async () => {
                                const res = await execCommand({
                                  command: ['missions', 'show'],
                                  args: [missionId],
                                  flags: [{ name: 'break', bool: true }],
                                  json_output: false,
                                });
                                setMissionOutput({ title: `Break Report — ${missionId}`, text: res.stdout || res.stderr || '' });
                              }}
                            >
                              Break report
                            </button>
                            <button
                              type="button"
                              className="btn btn-sm"
                              onClick={() => openCommand({ commandKey: 'missions replay', args: [missionId], title: `Replay ${missionId}` })}
                            >
                              Replay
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

          {missionOutput && (
            <div style={{ marginTop: 14 }}>
              <div className="row" style={{ justifyContent: 'space-between', marginBottom: 6 }}>
                <strong>{missionOutput.title}</strong>
                <div className="row">
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => void navigator.clipboard.writeText(missionOutput.text).then(() => toast('info', 'Copied.'))}
                  >
                    Copy
                  </button>
                  <button type="button" className="btn btn-sm btn-ghost" onClick={() => setMissionOutput(null)}>
                    Close
                  </button>
                </div>
              </div>
              <pre className="eval-pre">{missionOutput.text}</pre>
            </div>
          )}
        </div>
      )}

      {tab === 'jobs' && (
        <div className="card">
          <div className="card-head">
            <div>
              <h2>Sequential LoRA Training Jobs</h2>
              <p className="hint" style={{ margin: '2px 0 0' }}>
                Validate training JSONL files, define LoRA/SMPO sweep jobs, run or resume training pipelines, and inspect results.
              </p>
            </div>
            <div className="row">
              <button type="button" className="btn btn-sm btn-primary" onClick={() => openCommand({ commandKey: 'jobs create', title: 'Create LoRA Training Job' })}>
                Create job
              </button>
              <button type="button" className="btn btn-sm" onClick={() => openCommand({ commandKey: 'jobs check', title: 'Check Training JSONL Contract' })}>
                Check JSONL
              </button>
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => void loadJobs()}>
                Refresh
              </button>
            </div>
          </div>

          {jobsError && <div className="notice notice-error" style={{ marginBottom: 12 }}>{jobsError}</div>}

          {jobsLoaded && jobRows.length === 0 ? (
            <Empty title="No training jobs saved">
              Create a sequential LoRA training job from curated `ztd eval query` bundles.
            </Empty>
          ) : (
            <div className="table-wrap">
              <table className="table">
                <thead>
                  <tr>
                    <th>Job</th>
                    <th>Base Model</th>
                    <th>Objective</th>
                    <th>Status</th>
                    <th className="actions">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {jobRows.map((j, idx) => {
                    const name = strField(j, 'name', 'job', 'id') || `job-${idx}`;
                    const baseModel = strField(j, 'base_model', 'model') || '—';
                    const objective = strField(j, 'objective') || 'sft';
                    const status = strField(j, 'status') || 'ready';
                    return (
                      <tr key={name}>
                        <td>
                          <button
                            type="button"
                            className="api-type-ref mono"
                            onClick={async () => {
                              const res = await execCommand({ command: ['jobs', 'show'], args: [name], json_output: true });
                              setJobDetail(res.ok ? res.data ?? res.stdout : { error: res.error });
                            }}
                          >
                            {name}
                          </button>
                        </td>
                        <td className="mono">{baseModel}</td>
                        <td className="mono">{objective}</td>
                        <td><StatusPill status={status} /></td>
                        <td className="actions">
                          <div className="row" style={{ justifyContent: 'flex-end', gap: 4 }}>
                            <button type="button" className="btn btn-sm btn-primary" onClick={() => openCommand({ commandKey: 'jobs run', args: [name], title: `Run Training Job ${name}` })}>
                              Run
                            </button>
                            <button type="button" className="btn btn-sm" onClick={() => openCommand({ commandKey: 'jobs resume', args: [name], title: `Resume Training Job ${name}` })}>
                              Resume
                            </button>
                            <button
                              type="button"
                              className="btn btn-sm btn-danger"
                              onClick={async () => {
                                if (!window.confirm(`Delete training job ${name} and its execution history?`)) return;
                                const res = await execCommand({ command: ['jobs', 'delete'], args: [name], json_output: true });
                                if (res.ok) {
                                  toast('success', `Deleted job ${name}.`);
                                  await loadJobs();
                                } else {
                                  toast('error', res.error || 'Delete failed.');
                                }
                              }}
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

          {jobDetail !== null && (
            <div style={{ marginTop: 14 }}>
              <div className="row" style={{ justifyContent: 'space-between', marginBottom: 6 }}>
                <strong className="hint">Job Progress & Matrix Results</strong>
                <button type="button" className="btn btn-sm btn-ghost" onClick={() => setJobDetail(null)}>
                  Close
                </button>
              </div>
              <pre className="eval-pre">{formatJSONPretty(jobDetail)}</pre>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
