// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Two runs side by side: pass rates, the paired test over shared cases, and
// every case whose result changed.

import { useState } from 'react';
import { enumLabel, percent, points } from '../../lib/eval/format';
import type { CellSide, RunSide } from '../../lib/eval/model';
import { runComparisonQuery, runQuery } from '../../lib/eval/queries';
import { useEvalQuery } from '../../state/evalData';
import { EvalLink, QueryView, Stat } from './common';

export function RunCompare({ leftId, rightId }: { leftId: string; rightId: string }) {
  const left = useEvalQuery(runQuery(leftId)).data;
  const right = useEvalQuery(runQuery(rightId)).data;
  const sameCampaign = left && right ? left.campaign_id === right.campaign_id : undefined;
  // Runs of different campaigns compare across models; the Gateway refuses otherwise.
  const [acrossModels, setAcrossModels] = useState<boolean | undefined>(undefined);
  const across = acrossModels ?? (sameCampaign === undefined ? undefined : !sameCampaign);
  const cmp = useEvalQuery(across === undefined ? null : runComparisonQuery(leftId, rightId, across));
  const [onlyRegressions, setOnlyRegressions] = useState(false);

  return (
    <div className="card">
      <div className="card-head">
        <h2>Comparison</h2>
        <div className="row">
          <label className="row ev-toggle" title="Match cases by scenario and role even when the models differ">
            <input type="checkbox" checked={!!across} onChange={(e) => setAcrossModels(e.target.checked)} />
            Across models
          </label>
          <EvalLink to={{ page: 'runs', id: leftId }} className="btn btn-sm btn-ghost">
            Close
          </EvalLink>
        </div>
      </div>
      {across === undefined ? (
        <div className="row muted">
          <span className="spinner" /> Reading both runs…
        </div>
      ) : (
        <QueryView result={cmp} what="the comparison">
          {(c) => {
            const changes = onlyRegressions ? c.changes.filter((ch) => isRegression(ch.left, ch.right)) : c.changes;
            return (
              <>
                <div className="ev-compare-sides">
                  <Side label="This run" side={c.left} />
                  <Side label="Compared with" side={c.right} />
                </div>
                <div className="ev-stats">
                  <Stat label="Improvements" value={c.improvements} tone={c.improvements > 0 ? 'ok' : undefined} />
                  <Stat label="Regressions" value={c.regressions} tone={c.regressions > 0 ? 'bad' : undefined} />
                  {c.paired && (
                    <>
                      <Stat
                        label="Pass rate change"
                        value={points(c.paired.right_pass_rate - c.paired.left_pass_rate)}
                        hint={`${percent(c.paired.left_pass_rate)} → ${percent(c.paired.right_pass_rate)} over ${c.paired.items} shared cases`}
                      />
                      <Stat
                        label="Mean score change"
                        value={points(c.paired.mean_delta)}
                        hint={`95% interval ${points(c.paired.delta_ci95_low)} to ${points(c.paired.delta_ci95_high)}; sign test p=${c.paired.sign_test_p.toFixed(3)}`}
                      />
                      <Stat label="Verdict" value={enumLabel(c.paired.verdict)} />
                    </>
                  )}
                </div>
                {(c.only_in_left.length > 0 || c.only_in_right.length > 0) && (
                  <p className="muted">
                    {c.only_in_left.length > 0 && `${c.only_in_left.length} cases only in this run. `}
                    {c.only_in_right.length > 0 && `${c.only_in_right.length} cases only in the other run.`}
                  </p>
                )}
                <div className="row" style={{ justifyContent: 'space-between', margin: '12px 0 8px' }}>
                  <h3 style={{ margin: 0 }}>Changed cases ({c.changes.length})</h3>
                  {c.regressions > 0 && (
                    <label className="row ev-toggle">
                      <input type="checkbox" checked={onlyRegressions} onChange={(e) => setOnlyRegressions(e.target.checked)} />
                      Regressions only
                    </label>
                  )}
                </div>
                {changes.length === 0 ? (
                  <p className="muted">No case changed result.</p>
                ) : (
                  <div className="table-wrap">
                    <table className="table">
                      <thead>
                        <tr>
                          <th>Case</th>
                          <th>This run</th>
                          <th>Compared with</th>
                        </tr>
                      </thead>
                      <tbody>
                        {changes.map((ch) => (
                          <tr key={ch.cell} className={isRegression(ch.left, ch.right) ? 'ev-row-bad' : isRegression(ch.right, ch.left) ? 'ev-row-ok' : ''}>
                            <td className="mono">{ch.cell}</td>
                            <td>
                              <CellText side={ch.left} />
                            </td>
                            <td>
                              <CellText side={ch.right} />
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
              </>
            );
          }}
        </QueryView>
      )}
    </div>
  );
}

/** The compared run lost a pass this run has. */
function isRegression(left: CellSide, right: CellSide): boolean {
  return left.passed && !right.passed;
}

function Side({ label, side }: { label: string; side: RunSide }) {
  const passRate = side.completed > 0 ? side.passed / side.completed : undefined;
  return (
    <div className="ev-compare-side">
      <div className="muted ev-sub">{label}</div>
      <EvalLink to={{ page: 'runs', id: side.run_id }} className="ev-link mono">
        {side.run_id}
      </EvalLink>
      <div className="muted ev-sub">{side.campaign_id}</div>
      <div className="ev-compare-figures">
        <span>
          <strong>{percent(passRate)}</strong> pass
        </span>
        <span>
          {side.passed}/{side.completed} scored
        </span>
        <span>{side.invalid_evidence} unscored</span>
        <span>mean {side.mean_score.toFixed(2)}</span>
      </div>
    </div>
  );
}

function CellText({ side }: { side: CellSide }) {
  const label = side.verdict ? enumLabel(side.verdict) : enumLabel(side.status);
  return (
    <span className={side.passed ? 'tone-ok' : side.verdict === 'fail' ? 'tone-bad' : 'tone-warn'}>
      {label}
      {side.score !== undefined && <span className="muted"> · {side.score.toFixed(2)}</span>}
    </span>
  );
}
