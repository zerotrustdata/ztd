// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Where evaluations stand: whether this Gateway can run one, what needs
// attention, what is running, and the newest results. A quick run is one
// click away.

import { useMemo, useState } from 'react';
import { relativeTime } from '../../components/ui';
import { quickRun } from '../../lib/eval/actions';
import { toActivity } from '../../lib/eval/activity';
import { count } from '../../lib/eval/format';
import { modelsQuery, runsQuery } from '../../lib/eval/queries';
import { isRunning, needsAttention, runProgress } from '../../lib/eval/results';
import { setupProblem, type SetupProblem } from '../../lib/eval/setup';
import { useEval } from '../../state/eval';
import { useEvalData, useEvalQuery } from '../../state/evalData';
import { useOperators } from '../../state/operators';
import { EvalLink, EvalStatus, ProgressBar, QueryView, SetupHelp, Stat, TaskStatus, useEvalNav } from './common';

export function OverviewPage() {
  const runs = useEvalQuery(runsQuery);
  const models = useEvalQuery(modelsQuery('registry'));
  const { tasks } = useEval();
  const { operators } = useOperators();

  const inferenceReady = operators.some(
    (o) => o.status === 'active' && (o.operator_capabilities ?? []).includes('inference'),
  );
  // The newest failed activity says what the host is missing, if anything.
  const orderedTasks = useMemo(() => [...tasks].sort((a, b) => b.started_at.localeCompare(a.started_at)), [tasks]);
  const lastFailure = orderedTasks.find((t) => t.status === 'failed');
  const hostProblem = setupProblem(lastFailure?.error);
  const newestSuccess = orderedTasks.find((t) => t.status === 'completed');
  const hostProblemCurrent =
    hostProblem && (!newestSuccess || Date.parse(newestSuccess.started_at) < Date.parse(lastFailure!.started_at));

  const registry = models.data ?? [];
  const allRuns = runs.data ?? [];
  const active = allRuns.filter((r) => !r.archived);
  const running = active.filter(isRunning);
  const attention = needsAttention(allRuns);
  const verified = active.filter((r) => r.status === 'verified').length;

  return (
    <div className="ev-stack">
      {hostProblemCurrent && hostProblem && <SetupHelp problem={hostProblem} />}

      <div className="ev-stats">
        <Stat label="Runs" value={runs.data ? active.length : '—'} />
        <Stat label="Verified" value={runs.data ? verified : '—'} tone={verified > 0 ? 'ok' : undefined} />
        <Stat label="Running" value={runs.data ? running.length : '—'} tone={running.length > 0 ? 'accent' : undefined} />
        <Stat
          label="Need attention"
          value={runs.data ? attention.length : '—'}
          tone={attention.length > 0 ? 'warn' : undefined}
          hint="Interrupted runs and runs that failed verification"
        />
        <Stat label="Models in registry" value={models.data ? registry.length : '—'} />
      </div>

      <div className="ev-grid-2">
        <QuickRunCard models={registry.map((m) => m.served_model_tag)} modelsLoaded={models.data !== undefined} inferenceReady={inferenceReady} />
        <ReadinessCard
          inferenceReady={inferenceReady}
          modelCount={models.data ? registry.length : undefined}
          hostProblem={hostProblemCurrent ? hostProblem : null}
        />
      </div>

      {attention.length > 0 && (
        <div className="card card-attention">
          <div className="card-head">
            <h2>Needs attention</h2>
          </div>
          <ul className="ev-list">
            {attention.map((r) => (
              <li key={r.run_id} className="row">
                <EvalStatus status={r.status} />
                <EvalLink to={{ page: 'runs', id: r.run_id }}>{r.run_id}</EvalLink>
                <span className="muted">
                  {r.status === 'interrupted' ? 'stopped before every case finished: resume it from the run' : 'verification failed: open the run for the reasons'}
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}

      <div className="card">
        <div className="card-head">
          <h2>Recent runs</h2>
          <EvalLink to={{ page: 'runs' }}>All runs</EvalLink>
        </div>
        <QueryView result={runs} what="runs">
          {(data) =>
            data.length === 0 ? (
              <p className="muted">No runs yet. Start a quick run above, or create a campaign.</p>
            ) : (
              <div className="table-wrap">
                <table className="table">
                  <thead>
                    <tr>
                      <th>Run</th>
                      <th>Status</th>
                      <th>Progress</th>
                      <th>Started</th>
                    </tr>
                  </thead>
                  <tbody>
                    {data
                      .filter((r) => !r.archived)
                      .slice(0, 6)
                      .map((r) => {
                        const p = runProgress(r);
                        return (
                          <tr key={r.run_id}>
                            <td>
                              <EvalLink to={{ page: 'runs', id: r.run_id }}>{r.run_id}</EvalLink>
                              <div className="muted ev-sub">{r.campaign_id}</div>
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

      <RecentActivity />
    </div>
  );
}

function ReadinessCard({
  inferenceReady,
  modelCount,
  hostProblem,
}: {
  inferenceReady: boolean;
  modelCount: number | undefined;
  hostProblem: SetupProblem | null;
}) {
  const checks: { label: string; ok: boolean | undefined; detail: string; to?: Parameters<typeof EvalLink>[0]['to'] }[] = [
    {
      label: 'Inference Operator',
      ok: inferenceReady,
      detail: inferenceReady ? 'An active Operator serves models.' : 'No active Operator has the inference capability.',
    },
    {
      label: 'Model registry',
      ok: modelCount === undefined ? undefined : modelCount > 0,
      detail: modelCount === undefined ? 'Checking…' : modelCount > 0 ? count(modelCount, 'model') + ' frozen for runs.' : 'Empty: sync it from your provider.',
      to: { page: 'models' },
    },
    {
      label: 'Gateway CLI identity',
      ok: hostProblem === 'cli-identity' ? false : undefined,
      detail:
        hostProblem === 'cli-identity'
          ? 'Missing: see the steps above.'
          : 'Checked when a run starts. Runs need `ztd login cli` on the Gateway host.',
    },
  ];
  return (
    <div className="card">
      <div className="card-head">
        <h2>Ready to run</h2>
      </div>
      <ul className="ev-checks">
        {checks.map((c) => (
          <li key={c.label}>
            <span className={`ev-check ${c.ok === true ? 'ev-check-ok' : c.ok === false ? 'ev-check-bad' : 'ev-check-unknown'}`} aria-hidden>
              {c.ok === true ? '✓' : c.ok === false ? '!' : '•'}
            </span>
            <div>
              <strong>{c.to ? <EvalLink to={c.to}>{c.label}</EvalLink> : c.label}</strong>
              <div className="muted ev-sub">{c.detail}</div>
            </div>
          </li>
        ))}
      </ul>
    </div>
  );
}

function QuickRunCard({ models, modelsLoaded, inferenceReady }: { models: string[]; modelsLoaded: boolean; inferenceReady: boolean }) {
  const { perform } = useEvalData();
  const { navigate } = useEvalNav();
  const [model, setModel] = useState('');
  const [busy, setBusy] = useState(false);
  const chosen = model && models.includes(model) ? model : (models[0] ?? '');

  const start = async () => {
    if (!chosen) return;
    setBusy(true);
    try {
      await perform(quickRun({ model: chosen, publish: false }));
      navigate({ page: 'activity' });
    } catch {
      // perform already told the user.
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="card">
      <div className="card-head">
        <h2>Quick run</h2>
      </div>
      <p className="muted" style={{ marginTop: 0 }}>
        The smallest real evaluation: one scenario, graded deterministically, through the governed Inference Operator,
        verified offline. Results stay private.
      </p>
      {modelsLoaded && models.length === 0 ? (
        <p className="muted">
          No models are in the registry yet. <EvalLink to={{ page: 'models' }}>Sync models</EvalLink> first.
        </p>
      ) : (
        <form
          className="row"
          onSubmit={(e) => {
            e.preventDefault();
            void start();
          }}
        >
          <select className="input ev-grow" aria-label="Model" value={chosen} onChange={(e) => setModel(e.target.value)} disabled={!modelsLoaded}>
            {models.map((m) => (
              <option key={m} value={m}>
                {m}
              </option>
            ))}
          </select>
          <button type="submit" className="btn btn-primary" disabled={busy || !chosen}>
            {busy ? 'Starting…' : 'Run'}
          </button>
        </form>
      )}
      {!inferenceReady && <p className="hint">No active Inference Operator is visible: the run will fail until one is.</p>}
    </div>
  );
}

function RecentActivity() {
  const { tasks } = useEval();
  const items = useMemo(() => tasks.slice(0, 5).map(toActivity), [tasks]);
  if (items.length === 0) return null;
  return (
    <div className="card">
      <div className="card-head">
        <h2>Recent activity</h2>
        <EvalLink to={{ page: 'activity' }}>All activity</EvalLink>
      </div>
      <ul className="ev-list">
        {items.map((a) => (
          <li key={a.id} className="row">
            <TaskStatus status={a.status} />
            <strong>{a.title}</strong>
            {a.subject && <EvalLink to={a.route}>{a.subject}</EvalLink>}
            <span className="muted">{relativeTime(a.startedAt)}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}
