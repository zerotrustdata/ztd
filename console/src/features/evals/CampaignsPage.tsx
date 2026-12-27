// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Campaigns: a frozen model, suite and judge that runs score against. Create
// one, start a run, and see every run it has had.

import { useMemo, useState } from 'react';
import { relativeTime } from '../../components/ui';
import { archiveCampaign, createCampaign, startRun, unarchiveCampaign } from '../../lib/eval/actions';
import { count } from '../../lib/eval/format';
import { campaignQuery, campaignsQuery, modelsQuery, suitesQuery } from '../../lib/eval/queries';
import type { EvalRoute } from '../../lib/eval/route';
import { isRunning, runProgress } from '../../lib/eval/results';
import { EvalCommandError, useEvalData, useEvalQuery } from '../../state/evalData';
import { EvalLink, EvalStatus, ProgressBar, QueryView, SetupHelp, useEvalNav } from './common';

export function CampaignsPage({ route }: { route: EvalRoute }) {
  if (route.id) return <CampaignDetail key={route.id} campaignId={route.id} />;
  return <CampaignList />;
}

const ID_PATTERN = /^[a-z0-9][a-z0-9._-]{0,62}$/;

function CampaignList() {
  const campaigns = useEvalQuery(campaignsQuery);
  const [filter, setFilter] = useState('');
  const [creating, setCreating] = useState(false);
  const [showArchived, setShowArchived] = useState(false);
  const visible = useMemo(() => {
    const q = filter.trim().toLowerCase();
    return (campaigns.data ?? []).filter((c) => (showArchived || !c.archived) && (!q || c.campaign_id.toLowerCase().includes(q)));
  }, [campaigns.data, filter, showArchived]);
  const archivedCount = (campaigns.data ?? []).filter((c) => c.archived).length;

  return (
    <div className="ev-stack">
      {creating && <CreateCampaign onClose={() => setCreating(false)} />}
      <div className="card">
        <div className="card-head">
          <h2>Campaigns</h2>
          <div className="row">
            <input
              className="input"
              type="search"
              placeholder="Filter campaigns"
              aria-label="Filter campaigns"
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
            />
            {archivedCount > 0 && (
              <label className="row ev-toggle">
                <input type="checkbox" checked={showArchived} onChange={(e) => setShowArchived(e.target.checked)} />
                Archived ({archivedCount})
              </label>
            )}
            {!creating && (
              <button type="button" className="btn btn-primary btn-sm" onClick={() => setCreating(true)}>
                New campaign
              </button>
            )}
          </div>
        </div>
        <QueryView result={campaigns} what="campaigns">
          {(data) =>
            data.length === 0 ? (
              <p className="muted">No campaigns yet. Create one to score a model against a suite.</p>
            ) : visible.length === 0 ? (
              <p className="muted">No campaign matches.</p>
            ) : (
              <div className="table-wrap">
                <table className="table">
                  <thead>
                    <tr>
                      <th>Campaign</th>
                      <th>Status</th>
                      <th>Models</th>
                      <th>Scenarios</th>
                      <th>Runs</th>
                      <th>Release</th>
                    </tr>
                  </thead>
                  <tbody>
                    {visible.map((c) => (
                      <tr key={c.campaign_id}>
                        <td>
                          <EvalLink to={{ page: 'campaigns', id: c.campaign_id }}>{c.campaign_id}</EvalLink>
                          {c.archived && <span className="pill ev-pill-quiet">archived</span>}
                        </td>
                        <td>
                          <EvalStatus status={c.status} />
                        </td>
                        <td>{c.model_count}</td>
                        <td>
                          {c.scenario_count}
                          {c.repetition_count > 1 ? ` × ${c.repetition_count}` : ''}
                        </td>
                        <td>{c.run_ids?.length ?? 0}</td>
                        <td className="muted">{c.release ?? '—'}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )
          }
        </QueryView>
      </div>
    </div>
  );
}

function CreateCampaign({ onClose }: { onClose: () => void }) {
  const models = useEvalQuery(modelsQuery('registry'));
  const suites = useEvalQuery(suitesQuery);
  const { perform } = useEvalData();
  const { navigate } = useEvalNav();
  const [id, setId] = useState('');
  const [model, setModel] = useState('');
  const [suite, setSuite] = useState('smoke-suite');
  const [judge, setJudge] = useState('');
  const [reps, setReps] = useState(1);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<EvalCommandError | null>(null);

  const tags = (models.data ?? []).map((m) => m.served_model_tag);
  const chosenModel = model && tags.includes(model) ? model : (tags[0] ?? '');
  // The Gateway's own default judge is rarely in a fresh registry, so the form always names one.
  const chosenJudge = judge && tags.includes(judge) ? judge : chosenModel;
  const suiteList = suites.data ?? [];
  const chosenSuite = suiteList.find((s) => s.id === suite) ?? suiteList[0];
  const idValid = ID_PATTERN.test(id);
  const ready = idValid && !!chosenModel && !!chosenSuite && reps >= 1;

  const submit = async (start: boolean) => {
    if (!ready || !chosenSuite) return;
    setBusy(true);
    setFailure(null);
    try {
      await perform(
        createCampaign({ id, model: chosenModel, suite: chosenSuite.id, judge: chosenJudge, repetitions: reps > 1 ? reps : undefined }),
      );
    } catch (err) {
      if (err instanceof EvalCommandError) setFailure(err);
      setBusy(false);
      return;
    }
    // The campaign exists now: its page can start a run again if this start fails.
    try {
      if (start) await perform(startRun(id, { publish: false, verify: true }));
    } catch {
      // perform already told the user.
    } finally {
      onClose();
      navigate({ page: 'campaigns', id });
    }
  };

  return (
    <div className="card">
      <div className="card-head">
        <h2>New campaign</h2>
        <button type="button" className="btn btn-sm btn-ghost" onClick={onClose}>
          Cancel
        </button>
      </div>
      <form
        className="ev-form"
        onSubmit={(e) => {
          e.preventDefault();
          void submit(true);
        }}
      >
        <div className="field">
          <label htmlFor="ev-new-id">Name</label>
          <input
            id="ev-new-id"
            className="input mono"
            value={id}
            onChange={(e) => setId(e.target.value.toLowerCase())}
            placeholder="smoke-qwen3-4b"
            aria-invalid={id !== '' && !idValid}
            required
          />
          {id !== '' && !idValid && <span className="hint tone-bad">Lowercase letters, digits, dots, dashes and underscores.</span>}
        </div>
        <div className="field">
          <label htmlFor="ev-new-model">Model</label>
          <select id="ev-new-model" className="input" value={chosenModel} onChange={(e) => setModel(e.target.value)} disabled={tags.length === 0}>
            {tags.length === 0 && <option value="">No models in the registry</option>}
            {tags.map((t) => (
              <option key={t} value={t}>
                {t}
              </option>
            ))}
          </select>
        </div>
        <div className="field">
          <label htmlFor="ev-new-suite">Suite</label>
          <select id="ev-new-suite" className="input" value={chosenSuite?.id ?? ''} aria-describedby="ev-new-suite-hint" onChange={(e) => setSuite(e.target.value)}>
            {suiteList.map((s) => (
              <option key={s.id} value={s.id}>
                {s.id} ({count(s.scenario_count, 'scenario')})
              </option>
            ))}
          </select>
          {chosenSuite && (
            <span className="hint" id="ev-new-suite-hint">
              {firstSentence(chosenSuite.description)}
            </span>
          )}
        </div>
        <div className="field">
          <label htmlFor="ev-new-judge">Judge</label>
          <select id="ev-new-judge" className="input" value={chosenJudge} disabled={tags.length === 0} aria-describedby="ev-new-judge-hint" onChange={(e) => setJudge(e.target.value)}>
            {tags.map((t) => (
              <option key={t} value={t}>
                {t}
              </option>
            ))}
          </select>
          <span className="hint" id="ev-new-judge-hint">
            Scores the suite&apos;s judged criteria; it must be in the registry. Defaults to the model being scored.
          </span>
        </div>
        <div className="field">
          <label htmlFor="ev-new-reps">Repetitions</label>
          <input id="ev-new-reps" className="input" type="number" min={1} max={20} value={reps} onChange={(e) => setReps(Math.max(1, Number(e.target.value) || 1))} />
        </div>
        {failure && (
          <div className="ev-form-actions">
            {failure.setup ? <SetupHelp problem={failure.setup} /> : <div className="notice notice-error" role="alert">{failure.message}</div>}
          </div>
        )}
        <div className="row ev-form-actions">
          <button type="submit" className="btn btn-primary" disabled={!ready || busy}>
            {busy ? 'Working…' : 'Create and run'}
          </button>
          <button type="button" className="btn" disabled={!ready || busy} onClick={() => void submit(false)}>
            Create only
          </button>
          {chosenSuite && chosenModel && (
            <span className="muted">
              {count(chosenSuite.scenario_count * reps, 'scenario run')} for {chosenModel}. Results stay private.
            </span>
          )}
        </div>
      </form>
    </div>
  );
}

function firstSentence(text: string): string {
  const m = text.match(/^.*?[.:](\s|$)/);
  return (m ? m[0] : text).trim();
}

function CampaignDetail({ campaignId }: { campaignId: string }) {
  const campaign = useEvalQuery(campaignQuery(campaignId));
  const { perform } = useEvalData();
  const { navigate } = useEvalNav();
  const [busy, setBusy] = useState(false);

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

  return (
    <div className="ev-stack">
      <div className="ev-crumbs">
        <EvalLink to={{ page: 'campaigns' }}>Campaigns</EvalLink>
        <span aria-hidden>/</span>
        <span className="mono">{campaignId}</span>
      </div>
      <QueryView result={campaign} what="the campaign">
        {(c) => {
          const runs = c.runs ?? [];
          const anyRunning = runs.some(isRunning);
          return (
            <>
              <div className="card">
                <div className="ev-run-head">
                  <div>
                    <div className="row">
                      <h2 className="mono ev-title">{c.campaign_id}</h2>
                      <EvalStatus status={c.status} />
                      {c.archived && <span className="pill ev-pill-quiet">archived</span>}
                    </div>
                    <div className="muted ev-sub">
                      {c.suite ?? 'suite'} · {count(c.scenario_count, 'scenario')}
                      {c.repetition_count > 1 ? ` × ${c.repetition_count}` : ''} · {c.condition ?? c.lane}
                    </div>
                  </div>
                  <div className="row ev-actions">
                    {!c.archived && (
                      <button
                        type="button"
                        className="btn btn-primary btn-sm"
                        disabled={busy || anyRunning}
                        title={anyRunning ? 'A run of this campaign is in progress' : undefined}
                        onClick={() =>
                          void act(async () => {
                            await perform(startRun(c.campaign_id, { publish: false, verify: true }));
                            navigate({ page: 'activity' });
                          })
                        }
                      >
                        Start run
                      </button>
                    )}
                    <button
                      type="button"
                      className="btn btn-sm"
                      disabled={busy || anyRunning}
                      onClick={() => void act(() => perform(c.archived ? unarchiveCampaign(c.campaign_id) : archiveCampaign(c.campaign_id)))}
                    >
                      {c.archived ? 'Restore' : 'Archive'}
                    </button>
                  </div>
                </div>
                <dl className="kv ev-kv">
                  <dt>Models</dt>
                  <dd>
                    {(c.models ?? []).map((m) => (
                      <EvalLink key={m} to={{ page: 'models', id: m }} className="ev-link mono ev-inline">
                        {m}
                      </EvalLink>
                    ))}
                  </dd>
                  {c.judge && (
                    <>
                      <dt>Judge</dt>
                      <dd className="mono">{c.judge}</dd>
                    </>
                  )}
                  {c.thinking && (
                    <>
                      <dt>Thinking</dt>
                      <dd>{c.thinking}</dd>
                    </>
                  )}
                  {c.release && (
                    <>
                      <dt>Release</dt>
                      <dd>{c.release}</dd>
                    </>
                  )}
                  {c.model_registry_digest && (
                    <>
                      <dt>Registry digest</dt>
                      <dd className="mono ev-sub">{c.model_registry_digest}</dd>
                    </>
                  )}
                </dl>
              </div>
              <div className="card">
                <div className="card-head">
                  <h2>Runs</h2>
                  {runs.length >= 2 && (
                    <EvalLink to={{ page: 'runs', id: runs[0]!.run_id, compareWith: runs[1]!.run_id }}>Compare the last two</EvalLink>
                  )}
                </div>
                {runs.length === 0 ? (
                  <p className="muted">No runs yet. Start one above.</p>
                ) : (
                  <div className="table-wrap">
                    <table className="table">
                      <thead>
                        <tr>
                          <th>Run</th>
                          <th>Status</th>
                          <th>Cases</th>
                          <th>Started</th>
                        </tr>
                      </thead>
                      <tbody>
                        {runs.map((r) => {
                          const p = runProgress(r);
                          return (
                            <tr key={r.run_id}>
                              <td>
                                <EvalLink to={{ page: 'runs', id: r.run_id }}>{r.run_id}</EvalLink>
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
                              <td className="muted">{relativeTime(r.started_at)}</td>
                            </tr>
                          );
                        })}
                      </tbody>
                    </table>
                  </div>
                )}
              </div>
            </>
          );
        }}
      </QueryView>
    </div>
  );
}
