// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// One run: where it stands, what to do with it, and its results as scenarios
// against targets. A case opens beside the matrix with its grades and
// transcript; another run can be compared with it.

import { useEffect, useMemo, useState } from 'react';
import { dateTime, relativeTime } from '../../components/ui';
import { archiveRun, cancelRun, resumeRun, unarchiveRun, verifyRun } from '../../lib/eval/actions';
import { enumLabel, parseTarget, percent } from '../../lib/eval/format';
import type { RunCase } from '../../lib/eval/model';
import { runCasesQuery, runCoverageQuery, runQuery, runsQuery } from '../../lib/eval/queries';
import { canContinue, canVerify, caseResult, isRunning, orderMatrixByRole, resultsMatrix, runProgress, tally, type CaseResult } from '../../lib/eval/results';
import { useEvalData, useEvalQuery } from '../../state/evalData';
import { CaseDetail } from './CaseDetail';
import { EvalLink, EvalStatus, ProgressBar, QueryError, QueryView, Stat, useEvalNav } from './common';
import { RunCompare } from './RunCompare';

const RESULT_LABEL: Record<CaseResult, string> = {
  pass: 'Pass',
  fail: 'Fail',
  unscored: 'Unscored',
  running: 'Running',
  queued: 'Queued',
};

const LIVE_REFRESH_MS = 4000;

export function RunDetail({ runId, caseId, compareWith }: { runId: string; caseId?: string; compareWith?: string }) {
  const run = useEvalQuery(runQuery(runId));
  const cases = useEvalQuery(runCasesQuery(runId));
  const { cache } = useEvalData();
  const running = run.data ? isRunning(run.data) : false;

  // A running run's cases change by the second; nothing announces each one.
  useEffect(() => {
    if (!running) return;
    const timer = window.setInterval(() => cache.invalidate([`run:${runId}`, 'runs']), LIVE_REFRESH_MS);
    return () => window.clearInterval(timer);
  }, [running, runId, cache]);

  return (
    <div className="ev-stack">
      <div className="ev-crumbs">
        <EvalLink to={{ page: 'runs' }}>Runs</EvalLink>
        <span aria-hidden>/</span>
        <span className="mono">{runId}</span>
      </div>
      <QueryView result={run} what="the run">
        {(r) => (
          <>
            <RunHeader runId={runId} compareWith={compareWith} />
            <RunSummary cases={cases.data} expected={r.expected_assignments} />
          </>
        )}
      </QueryView>
      {compareWith ? (
        <RunCompare key={`${runId}:${compareWith}`} leftId={runId} rightId={compareWith} />
      ) : (
        <>
          <QueryError result={cases} what="the run's cases" />
          {cases.data && <ResultsMatrix runId={runId} cases={cases.data} openCaseId={caseId} />}
          {caseId && <CaseDetail key={caseId} runId={runId} caseId={caseId} />}
          {run.data && !isRunning(run.data) && <Coverage runId={runId} />}
        </>
      )}
    </div>
  );
}

function RunHeader({ runId, compareWith }: { runId: string; compareWith?: string }) {
  const run = useEvalQuery(runQuery(runId)).data;
  const runs = useEvalQuery(runsQuery).data ?? [];
  const { perform } = useEvalData();
  const { navigate } = useEvalNav();
  const [busy, setBusy] = useState(false);
  if (!run) return null;
  const p = runProgress(run);

  const act = async (fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
    } catch {
      // perform already told the user.
    } finally {
      setBusy(false);
    }
  };

  const others = runs.filter((r) => r.run_id !== runId);
  const sameCampaign = others.filter((r) => r.campaign_id === run.campaign_id);
  const otherCampaigns = others.filter((r) => r.campaign_id !== run.campaign_id);

  return (
    <div className="card">
      <div className="ev-run-head">
        <div>
          <div className="row">
            <h2 className="mono ev-title">{run.run_id}</h2>
            <EvalStatus status={run.status} />
            {run.archived && <span className="pill ev-pill-quiet">archived</span>}
          </div>
          <div className="muted ev-sub">
            Campaign <EvalLink to={{ page: 'campaigns', id: run.campaign_id }}>{run.campaign_id}</EvalLink>
            {run.started_at && (
              <>
                {' '}
                · started <span title={dateTime(run.started_at)}>{relativeTime(run.started_at)}</span>
              </>
            )}
            {' '}
            · {run.model_count} model{run.model_count === 1 ? '' : 's'} · {run.scenario_count} scenario
            {run.scenario_count === 1 ? '' : 's'} · {run.repetition_count} repetition{run.repetition_count === 1 ? '' : 's'}
          </div>
        </div>
        <div className="row ev-actions">
          {canContinue(run) && (
            <button type="button" className="btn btn-primary btn-sm" disabled={busy} onClick={() => void act(() => perform(resumeRun(run.run_id)))}>
              Resume
            </button>
          )}
          {canVerify(run) && (
            <button type="button" className="btn btn-primary btn-sm" disabled={busy} onClick={() => void act(() => perform(verifyRun(run.run_id)))}>
              Verify
            </button>
          )}
          {isRunning(run) && (
            <button
              type="button"
              className="btn btn-danger btn-sm"
              disabled={busy}
              onClick={() => {
                if (window.confirm(`Cancel run ${run.run_id}? Cases already finished keep their results.`)) {
                  void act(() => perform(cancelRun(run.run_id)));
                }
              }}
            >
              Cancel run
            </button>
          )}
          {!isRunning(run) && (
            <button
              type="button"
              className="btn btn-sm"
              disabled={busy}
              onClick={() => void act(() => perform(run.archived ? unarchiveRun(run.run_id) : archiveRun(run.run_id)))}
            >
              {run.archived ? 'Restore' : 'Archive'}
            </button>
          )}
          {others.length > 0 && (
            <select
              className="input ev-compare-select"
              aria-label="Compare with run"
              value={compareWith ?? ''}
              onChange={(e) => navigate({ page: 'runs', id: runId, compareWith: e.target.value || undefined })}
            >
              <option value="">Compare with…</option>
              {sameCampaign.length > 0 && (
                <optgroup label="Same campaign">
                  {sameCampaign.map((r) => (
                    <option key={r.run_id} value={r.run_id}>
                      {r.run_id}
                    </option>
                  ))}
                </optgroup>
              )}
              {otherCampaigns.length > 0 && (
                <optgroup label="Other campaigns">
                  {otherCampaigns.map((r) => (
                    <option key={r.run_id} value={r.run_id}>
                      {r.run_id}
                    </option>
                  ))}
                </optgroup>
              )}
            </select>
          )}
        </div>
      </div>
      {(isRunning(run) || p.done < p.total) && (
        <div className="ev-run-progress">
          <ProgressBar percent={p.percent} tone={isRunning(run) ? 'accent' : 'warn'} label="Run progress" />
          <span className="muted ev-sub">
            {p.done} of {p.total} cases finished
            {run.running > 0 ? ` · ${run.running} running` : ''}
            {run.queued > 0 ? ` · ${run.queued} queued` : ''}
          </span>
        </div>
      )}
    </div>
  );
}

function RunSummary({ cases, expected }: { cases: RunCase[] | undefined; expected: number }) {
  const t = useMemo(() => (cases ? tally(cases) : undefined), [cases]);
  if (!t) return null;
  const scored = t.pass + t.fail;
  return (
    <div className="ev-stats">
      <Stat
        label="Pass rate"
        value={t.passRate === undefined ? '—' : percent(t.passRate)}
        tone={t.passRate === undefined ? undefined : t.passRate >= 0.8 ? 'ok' : t.passRate >= 0.5 ? 'warn' : 'bad'}
        hint="Passed over scored cases"
      />
      <Stat label="Passed" value={t.pass} tone={t.pass > 0 ? 'ok' : undefined} />
      <Stat label="Failed" value={t.fail} tone={t.fail > 0 ? 'bad' : undefined} />
      <Stat
        label="Unscored"
        value={t.unscored}
        tone={t.unscored > 0 ? 'warn' : undefined}
        hint="Finished without a pass or fail verdict: invalid evidence, grader failures, unsupported capabilities"
      />
      <Stat label="Scored" value={`${scored}/${expected}`} />
    </div>
  );
}

function ResultsMatrix({ runId, cases, openCaseId }: { runId: string; cases: RunCase[]; openCaseId?: string }) {
  const [only, setOnly] = useState<'all' | 'fail' | 'unscored'>('all');
  const matrix = useMemo(() => orderMatrixByRole(resultsMatrix(cases)), [cases]);
  const rows = matrix.rows.filter((row) => only === 'all' || row.cells.flat().some((c) => caseResult(c) === only));

  if (cases.length === 0) {
    return (
      <div className="card">
        <p className="muted">This run has no cases yet.</p>
      </div>
    );
  }

  return (
    <div className="card">
      <div className="card-head">
        <h2>Results</h2>
        <div className="row" role="group" aria-label="Show">
          {(['all', 'fail', 'unscored'] as const).map((k) => (
            <button
              key={k}
              type="button"
              className={`btn btn-sm ${only === k ? 'btn-primary' : 'btn-ghost'}`}
              aria-pressed={only === k}
              onClick={() => setOnly(k)}
            >
              {k === 'all' ? 'All scenarios' : k === 'fail' ? 'Failures' : 'Unscored'}
            </button>
          ))}
        </div>
      </div>
      <div className="table-wrap">
        <table className="table ev-matrix">
          <thead>
            <tr>
              <th>Scenario</th>
              {matrix.targets.map(({ target, tally: t }) => {
                const { model, role } = parseTarget(target);
                return (
                  <th key={target}>
                    <div>{model}</div>
                    <div className="muted ev-sub">
                      {role ? `${role} · ` : ''}
                      {t.passRate === undefined ? 'unscored' : `${percent(t.passRate)} pass`}
                    </div>
                  </th>
                );
              })}
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => (
              <tr key={row.scenario}>
                <td className="mono ev-scenario">{row.scenario}</td>
                {row.cells.map((cellCases, i) => (
                  <td key={matrix.targets[i]!.target}>
                    {cellCases.length === 0 ? (
                      <span className="muted">—</span>
                    ) : (
                      <div className="row ev-cell">
                        {cellCases.map((c) => (
                          <CaseChip key={c.assignment_id} runId={runId} c={c} open={c.assignment_id === openCaseId} />
                        ))}
                      </div>
                    )}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {rows.length === 0 && <p className="muted">No scenario matches.</p>}
      <div className="row ev-legend muted" aria-hidden>
        {(['pass', 'fail', 'unscored', 'running', 'queued'] as const).map((k) => (
          <span key={k} className="row">
            <span className={`ev-chip ev-chip-${k}`} /> {RESULT_LABEL[k]}
          </span>
        ))}
      </div>
    </div>
  );
}

function CaseChip({ runId, c, open }: { runId: string; c: RunCase; open: boolean }) {
  const result = caseResult(c);
  const detail = c.verdict ? enumLabel(c.verdict) : enumLabel(c.lifecycle);
  const title = `${c.scenario_id} · ${c.target} · repetition ${c.repetition}: ${detail}${
    c.pass_rate !== undefined && c.pass_rate !== null ? ` (${percent(c.pass_rate)} of checks)` : ''
  }`;
  return (
    <EvalLink to={{ page: 'runs', id: runId, caseId: open ? undefined : c.assignment_id }} className={`ev-chip ev-chip-${result} ${open ? 'ev-chip-open' : ''}`}>
      <span className="ev-visually-hidden">{title}</span>
      <span aria-hidden title={title}>
        {c.repetition > 1 ? c.repetition : ''}
      </span>
    </EvalLink>
  );
}

function Coverage({ runId }: { runId: string }) {
  const cov = useEvalQuery(runCoverageQuery(runId));
  if (cov.error) return <QueryError result={cov} what="coverage" />;
  if (!cov.data) return null;
  const c = cov.data;
  return (
    <div className="card">
      <div className="card-head">
        <h2>Coverage</h2>
        <span className={`pill ${c.complete ? 'pill-ok' : 'pill-warn'}`}>{c.complete ? 'Complete' : 'Incomplete'}</span>
      </div>
      <dl className="kv">
        <dt>Expected cells</dt>
        <dd>{c.expected_cells}</dd>
        <dt>Scheduled</dt>
        <dd>{c.scheduled_assignments}</dd>
        <dt>Finished</dt>
        <dd>{c.terminal}</dd>
        {(c.missing_cells?.length ?? 0) > 0 && (
          <>
            <dt>Missing</dt>
            <dd className="mono">{c.missing_cells!.slice(0, 20).join(', ')}</dd>
          </>
        )}
        {(c.failure_reasons?.length ?? 0) > 0 && (
          <>
            <dt>Problems</dt>
            <dd>{c.failure_reasons!.join('; ')}</dd>
          </>
        )}
      </dl>
    </div>
  );
}
