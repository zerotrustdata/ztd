// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Suites: the scenario sets campaigns score against.

import { useMemo, useState } from 'react';
import { count, enumLabel } from '../../lib/eval/format';
import { suiteQuery, suitesQuery } from '../../lib/eval/queries';
import type { EvalRoute } from '../../lib/eval/route';
import { useEvalQuery } from '../../state/evalData';
import { EvalLink, QueryView } from './common';

export function SuitesPage({ route }: { route: EvalRoute }) {
  return (
    <div className="ev-stack">
      {route.id && <SuiteDetail key={route.id} suiteId={route.id} />}
      <SuiteList openId={route.id} />
    </div>
  );
}

function SuiteList({ openId }: { openId?: string }) {
  const suites = useEvalQuery(suitesQuery);
  return (
    <div className="card">
      <div className="card-head">
        <h2>Suites</h2>
      </div>
      <QueryView result={suites} what="suites">
        {(data) =>
          data.length === 0 ? (
            <p className="muted">No suites.</p>
          ) : (
            <div className="ev-suite-grid">
              {[...data]
                .sort((a, b) => a.scenario_count - b.scenario_count)
                .map((s) => (
                  <EvalLink key={s.id} to={{ page: 'suites', id: s.id }} className={`ev-suite ${s.id === openId ? 'ev-suite-open' : ''}`}>
                    <div className="row" style={{ justifyContent: 'space-between' }}>
                      <strong className="mono">{s.id}</strong>
                      <span className="muted ev-sub">{count(s.scenario_count, 'scenario')}</span>
                    </div>
                    <p className="muted ev-sub ev-clamp">{s.description}</p>
                    <div className="row">
                      <span className="pill">v{s.version}</span>
                      {s.builtin && <span className="pill pill-accent">built-in</span>}
                    </div>
                  </EvalLink>
                ))}
            </div>
          )
        }
      </QueryView>
    </div>
  );
}

function SuiteDetail({ suiteId }: { suiteId: string }) {
  const suite = useEvalQuery(suiteQuery(suiteId));
  const [category, setCategory] = useState('');
  const categories = useMemo(() => [...new Set((suite.data?.scenarios ?? []).map((s) => s.category))].sort(), [suite.data]);
  return (
    <div className="card">
      <div className="card-head">
        <h2 className="mono">{suiteId}</h2>
        <EvalLink to={{ page: 'suites' }} className="btn btn-sm btn-ghost">
          Close
        </EvalLink>
      </div>
      <QueryView result={suite} what="the suite">
        {(s) => {
          const scenarios = s.scenarios.filter((x) => !category || x.category === category);
          return (
            <>
              <p className="text-2" style={{ marginTop: 0 }}>
                {s.description}
              </p>
              <div className="row" style={{ marginBottom: 10 }}>
                <select className="input" aria-label="Category" value={category} onChange={(e) => setCategory(e.target.value)}>
                  <option value="">Every category ({s.scenarios.length})</option>
                  {categories.map((c) => (
                    <option key={c} value={c}>
                      {enumLabel(c)} ({s.scenarios.filter((x) => x.category === c).length})
                    </option>
                  ))}
                </select>
              </div>
              <div className="table-wrap">
                <table className="table">
                  <thead>
                    <tr>
                      <th>Scenario</th>
                      <th>Category</th>
                      <th>Grading</th>
                      <th>Trajectory</th>
                      <th>Roles</th>
                    </tr>
                  </thead>
                  <tbody>
                    {scenarios.map((x) => (
                      <tr key={x.scenario_id}>
                        <td className="mono">{x.scenario_id}</td>
                        <td>{enumLabel(x.category)}</td>
                        <td>{enumLabel(x.grading_method)}</td>
                        <td>{x.trajectory_policy ? enumLabel(x.trajectory_policy) : '—'}</td>
                        <td>{(x.eligible_roles ?? []).join(', ') || '—'}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </>
          );
        }}
      </QueryView>
    </div>
  );
}
