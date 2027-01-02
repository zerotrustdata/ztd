// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Runs: every run on this Gateway, and one run's results.

import { useMemo, useState } from 'react';
import { relativeTime } from '../../components/ui';
import type { EvalRoute } from '../../lib/eval/route';
import { runsQuery } from '../../lib/eval/queries';
import { isRunning, runProgress } from '../../lib/eval/results';
import { statusLabel } from '../../lib/eval/format';
import { useEvalQuery } from '../../state/evalData';
import { EvalLink, EvalStatus, ProgressBar, QueryView } from './common';
import { RunDetail } from './RunDetail';

export function RunsPage({ route }: { route: EvalRoute }) {
  if (route.id) return <RunDetail runId={route.id} caseId={route.caseId} compareWith={route.compareWith} />;
  return <RunList />;
}

function RunList() {
  const runs = useEvalQuery(runsQuery);
  const [filter, setFilter] = useState('');
  const [status, setStatus] = useState('');
  const [showArchived, setShowArchived] = useState(false);

  const statuses = useMemo(() => [...new Set((runs.data ?? []).map((r) => r.status))].sort(), [runs.data]);
  const visible = useMemo(() => {
    const q = filter.trim().toLowerCase();
    return (runs.data ?? []).filter(
      (r) =>
        (showArchived || !r.archived) &&
        (!status || r.status === status) &&
        (!q || r.run_id.toLowerCase().includes(q) || r.campaign_id.toLowerCase().includes(q)),
    );
  }, [runs.data, filter, status, showArchived]);
  const archivedCount = (runs.data ?? []).filter((r) => r.archived).length;

  return (
    <div className="card">
      <div className="card-head">
        <h2>Runs</h2>
        <div className="row">
          <input
            className="input"
            type="search"
            placeholder="Filter by run or campaign"
            aria-label="Filter runs"
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
          />
          <select className="input" aria-label="Status" value={status} onChange={(e) => setStatus(e.target.value)}>
            <option value="">Any status</option>
            {statuses.map((s) => (
              <option key={s} value={s}>
                {statusLabel(s)}
              </option>
            ))}
          </select>
          {archivedCount > 0 && (
            <label className="row ev-toggle">
              <input type="checkbox" checked={showArchived} onChange={(e) => setShowArchived(e.target.checked)} />
              Archived ({archivedCount})
            </label>
          )}
          <button type="button" className="btn btn-sm btn-ghost" onClick={runs.refresh} disabled={runs.loading} aria-label="Refresh runs">
            {runs.loading ? <span className="spinner" /> : 'Refresh'}
          </button>
        </div>
      </div>
      <QueryView result={runs} what="runs">
        {(data) =>
          data.length === 0 ? (
            <p className="muted">
              No runs yet. Start a <EvalLink to={{ page: 'overview' }}>quick run</EvalLink> or run a{' '}
              <EvalLink to={{ page: 'campaigns' }}>campaign</EvalLink>.
            </p>
          ) : visible.length === 0 ? (
            <p className="muted">No run matches these filters.</p>
          ) : (
            <div className="table-wrap">
              <table className="table">
                <thead>
                  <tr>
                    <th>Run</th>
                    <th>Campaign</th>
                    <th>Status</th>
                    <th>Cases</th>
                    <th>Started</th>
                  </tr>
                </thead>
                <tbody>
                  {visible.map((r) => {
                    const p = runProgress(r);
                    return (
                      <tr key={r.run_id}>
                        <td>
                          <EvalLink to={{ page: 'runs', id: r.run_id }}>{r.run_id}</EvalLink>
                          {r.archived && <span className="pill ev-pill-quiet">archived</span>}
                        </td>
                        <td>
                          <EvalLink to={{ page: 'campaigns', id: r.campaign_id }}>{r.campaign_id}</EvalLink>
                        </td>
                        <td>
                          <EvalStatus status={r.status} />
                        </td>
                        <td className="ev-progress-cell">
                          <ProgressBar percent={p.percent} tone={isRunning(r) ? 'accent' : 'ok'} label={`${r.run_id} progress`} />
                          <span className="muted ev-sub">
                            {p.done}/{p.total}
                          </span>
                        </td>
                        <td className="muted" title={r.started_at}>
                          {relativeTime(r.started_at)}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )
        }
      </QueryView>
    </div>
  );
}
