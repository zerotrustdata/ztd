// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { useMemo } from 'react';
import { Link } from 'react-router-dom';
import { releaseLabel, releaseTag } from '../content/release';
import { useStoreState } from '../state/store';
import { formatNumber } from './shared';
import { formatDuration, formatRelativeTime, formatTimestamp } from '../utils/format';
import {
  governancePostureDescription,
  governancePostureShortLabel,
  recentCampaignRows,
  roleLabel,
  terminalOutcomeBreakdown,
} from '../views/derived';

function formatClock(iso: string | undefined): string {
  if (!iso) return 'Unavailable';
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return 'Unavailable';
  return date.toLocaleString('en-US', { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
}

/** Most recent run for each dataset in the feed. */
export function RunsPanel() {
  const catalogs = useStoreState((state) => Array.from(state.catalogs.values()));
  const evaluations = useStoreState((state) => Array.from(state.evaluations.values()));
  const models = useStoreState((state) => Array.from(state.models.values()));
  const recent = useMemo(
    () => recentCampaignRows(catalogs, evaluations, models),
    [catalogs, evaluations, models],
  );
  return (
    <section className="panel campaign-evidence-panel" aria-label="Runs">
      <div className="panel-head campaign-evidence-head">
        <div>
          <h2>Runs</h2>
        </div>
        <Link to="/evaluations" className="panel-link">
          Explore all
        </Link>
      </div>
      <ul className="campaign-legend" aria-label="Assignment outcome legend">
        <li><span className="campaign-legend-swatch campaign-legend-passed" />Passed</li>
        <li><span className="campaign-legend-swatch campaign-legend-failed" />Model failed</li>
        <li title="Ended without a verdict on the model: unavailable, invalid evidence, provider or harness failure, or stopped">
          <span className="campaign-legend-swatch campaign-legend-no-verdict" />No verdict
        </li>
        <li><span className="campaign-legend-swatch campaign-legend-remaining" />Remaining</li>
      </ul>
      {recent.length === 0 ? (
        <p className="panel-empty">No runs recorded yet.</p>
      ) : (
        <ul className="campaign-evidence-list" aria-label="Recent runs" tabIndex={0}>
          {recent.map((campaign) => {
            const status = campaign.runStatus;
            const href = campaign.runId
              ? `/evaluations/${campaign.datasetId}/${campaign.runId}`
              : `/?dataset=${campaign.datasetId}`;
            const breakdown = terminalOutcomeBreakdown(campaign.terminalOutcomes);
            const passed = breakdown?.verdicts.find((entry) => entry.status === 'completed')?.count ?? 0;
            const failed = breakdown?.verdicts.find((entry) => entry.status === 'model_failed')?.count ?? 0;
            const noVerdict = breakdown?.nonVerdictCount ?? 0;
            const terminal = breakdown?.total ?? 0;
            const judged = passed + failed;
            const totalPassRate = judged > 0 ? `${Math.round((passed / judged) * 100)}%` : undefined;
            const total = Math.max(campaign.assignmentTotal, terminal);
            const share = (count: number) => (total > 0 ? (count / total) * 100 : 0);
            const noVerdictTitle = breakdown?.nonVerdicts
              .map((entry) => `${formatNumber(entry.count)} ${entry.status.replace(/_/g, ' ')}`)
              .join(', ');
            const verification = campaign.verifierState === 'passed' && status !== 'verified'
              ? 'Verified'
              : campaign.verifierState === 'failed' && status !== 'verify_failed'
                ? 'Verify failed'
                : undefined;
            const release = releaseTag(campaign);
            const hasSubmeta = Boolean(campaign.detail || release || campaign.governancePosture);
            const isFormation = campaign.models.length > 1 || campaign.evaluationUnit === 'system';
            const title = isFormation ? (campaign.label ?? campaign.runId ?? 'Formation') : (campaign.modelName ?? campaign.label);
            const titleModel = isFormation ? undefined : (campaign.models.find((model) => model.role === 'primary') ?? campaign.models[0]);
            const otherModels = campaign.models.filter((model) => model.name !== campaign.modelName);
            const startedAt = campaign.startedAt ?? campaign.observedAt;
            const startedClock = formatClock(startedAt);
            const startedRelative = formatRelativeTime(startedAt);
            const startedLabel = startedClock !== 'Unavailable' && startedRelative !== 'Unavailable'
              ? `${startedClock} (${startedRelative})`
              : startedClock !== 'Unavailable'
                ? startedClock
                : undefined;
            return (
              <li key={campaign.datasetId} className="campaign-evidence-row">
                <div className="campaign-evidence-title-row">
                  {isFormation ? (
                    <Link to={href} className="campaign-evidence-title campaign-evidence-title-formation" title={title}>
                      <span className="campaign-evidence-title-text">{title}</span>
                      <span className="campaign-evidence-tag">Formation</span>
                    </Link>
                  ) : titleModel ? (
                    <Link
                      to={`/models/${campaign.datasetId}/${titleModel.variantId}?role=${titleModel.role}`}
                      className="campaign-evidence-title"
                      title={title}
                    >
                      {title}
                    </Link>
                  ) : (
                    <span className="campaign-evidence-title" title={title}>{title}</span>
                  )}
                  <span className={`campaign-evidence-state status-${status}`} title={status === 'unknown' ? 'Run status unavailable: no process-aware host status has been published.' : `Last published run status: ${status}`}>
                    <span className="status-dot" aria-hidden="true" />
                    {status}
                  </span>
                </div>
                <div className="campaign-evidence-meta">
                  <span className="campaign-evidence-run-id" title={campaign.runId ?? campaign.label}>
                    <Link to={href}>{campaign.runId ?? campaign.label}</Link>
                  </span>
                  {hasSubmeta ? (
                    <div className="campaign-evidence-submeta">
                      <span className="campaign-evidence-facts">
                        {campaign.detail ? (
                          <span className="campaign-evidence-suite" title={campaign.detail}>
                            {campaign.detail}
                          </span>
                        ) : null}
                        {release ? (
                          <span className="campaign-evidence-release" title={releaseLabel(campaign)}>
                            {release}
                          </span>
                        ) : null}
                      </span>
                      {campaign.governancePosture ? (
                        <span
                          className={`posture-badge is-${campaign.governancePosture}`}
                          title={governancePostureDescription(campaign.governancePosture)}
                        >
                          {governancePostureShortLabel(campaign.governancePosture)}
                        </span>
                      ) : null}
                    </div>
                  ) : null}
                </div>
                {isFormation ? (
                  <ul className="campaign-evidence-roles campaign-evidence-roles-formation" aria-label="Models by role">
                    {campaign.models.map((model) => {
                      const breakdown = terminalOutcomeBreakdown(model.terminalOutcomes);
                      const mPassed = breakdown?.verdicts.find((entry) => entry.status === 'completed')?.count ?? 0;
                      const mFailed = breakdown?.verdicts.find((entry) => entry.status === 'model_failed')?.count ?? 0;
                      const mNoVerdict = breakdown?.nonVerdictCount ?? 0;
                      const mTerminal = breakdown?.total ?? 0;
                      const roleJudged = mPassed + mFailed;
                      const rolePassRate = model.passRate?.estimate !== undefined
                        ? `${Math.round(model.passRate.estimate * 100)}%`
                        : roleJudged > 0
                          ? `${Math.round((mPassed / roleJudged) * 100)}%`
                          : undefined;

                      const isRunSettled =
                        status === 'completed' ||
                        status === 'verified' ||
                        status === 'verify_failed' ||
                        status === 'cancelled' ||
                        (campaign.assignmentTotal > 0 && terminal >= campaign.assignmentTotal);

                      const roleScheduled = isRunSettled
                        ? mTerminal
                        : model.evaluationCoverage && model.evaluationCoverage > 0
                          ? Math.round(mTerminal / model.evaluationCoverage)
                          : campaign.assignmentTotal > 0 && campaign.models.length > 0
                            ? Math.round(campaign.assignmentTotal / campaign.models.length)
                            : mTerminal;
                      const mTotal = Math.max(roleScheduled, mTerminal);
                      const mShare = (count: number) => (mTotal > 0 ? (count / mTotal) * 100 : 0);

                      return (
                        <li key={model.role} title={model.variantId} className="campaign-evidence-role-item">
                          <div className="campaign-evidence-role-header">
                            <div className="campaign-evidence-role-model">
                              <span className="campaign-evidence-role">{roleLabel(model.role)}</span>{' '}
                              <Link
                                to={`/models/${campaign.datasetId}/${model.variantId}?role=${model.role}`}
                                title={model.name}
                              >
                                {model.name}
                              </Link>
                            </div>
                            {rolePassRate ? (
                              <span className="campaign-evidence-role-rate" title={`${formatNumber(mPassed)} / ${formatNumber(roleJudged > 0 ? roleJudged : mTerminal)} passed`}>
                                {rolePassRate}
                              </span>
                            ) : null}
                          </div>
                          {mTotal > 0 ? (
                            <div
                              className="campaign-outcome-track campaign-outcome-track-role"
                              role="progressbar"
                              aria-label={`${roleLabel(model.role)} outcomes`}
                              aria-valuemin={0}
                              aria-valuemax={mTotal}
                              aria-valuenow={mTerminal}
                              aria-valuetext={`${mPassed} passed, ${mFailed} failed, ${mNoVerdict} no verdict, ${Math.max(0, mTotal - mTerminal)} remaining`}
                            >
                              <span className="campaign-outcome-passed" style={{ width: `${mShare(mPassed)}%` }} title={`${formatNumber(mPassed)} passed`} />
                              <span className="campaign-outcome-failed" style={{ width: `${mShare(mFailed)}%` }} title={`${formatNumber(mFailed)} model failed`} />
                              <span className="campaign-outcome-no-verdict" style={{ width: `${mShare(mNoVerdict)}%` }} title={`${formatNumber(mNoVerdict)} no verdict`} />
                            </div>
                          ) : null}
                        </li>
                      );
                    })}
                  </ul>
                ) : otherModels.length > 0 ? (
                  <ul className="campaign-evidence-roles" aria-label="Models by role">
                    {campaign.models.map((model) => (
                      <li key={model.role} title={model.variantId} className="campaign-evidence-role-inline">
                        <span className="campaign-evidence-role">{roleLabel(model.role)}</span>{' '}
                        <Link
                          to={`/models/${campaign.datasetId}/${model.variantId}?role=${model.role}`}
                          title={model.name}
                        >
                          {model.name}
                        </Link>
                      </li>
                    ))}
                  </ul>
                ) : null}
                {campaign.runId && total > 0 ? (
                  <>
                    <div className="campaign-outcome-summary">
                      <div
                        className="campaign-outcome-track"
                        role="progressbar"
                        aria-label={isFormation ? `${title} formation outcomes` : `${title} assignment outcomes`}
                        aria-valuemin={0}
                        aria-valuemax={total}
                        aria-valuenow={terminal}
                        aria-valuetext={`${passed} passed, ${failed} model failed, ${noVerdict} no verdict, ${total - terminal} remaining`}
                      >
                        <span className="campaign-outcome-passed" style={{ width: `${share(passed)}%` }} title={`${formatNumber(passed)} passed`} />
                        <span className="campaign-outcome-failed" style={{ width: `${share(failed)}%` }} title={`${formatNumber(failed)} model failed`} />
                        <span className="campaign-outcome-no-verdict" style={{ width: `${share(noVerdict)}%` }} title={noVerdictTitle} />
                      </div>
                      {totalPassRate ? (
                        <span
                          className="campaign-outcome-rate"
                          title={`${formatNumber(passed)} / ${formatNumber(judged)} passed`}
                        >
                          {totalPassRate}
                        </span>
                      ) : null}
                    </div>
                    <div className="campaign-evidence-foot">
                      <span>
                        {isFormation ? 'Formation: ' : ''}{formatNumber(passed)} passed · {formatNumber(failed)} failed · {formatNumber(noVerdict)} no verdict
                        {total > terminal ? ` · ${formatNumber(total - terminal)} remaining` : ''}
                      </span>
                      {verification ? (
                        <span className={`campaign-evidence-verification${campaign.verifierState === 'failed' ? ' campaign-verification-failed' : ''}`}>
                          {verification}
                        </span>
                      ) : null}
                    </div>
                  </>
                ) : (
                  <div className="campaign-evidence-foot campaign-evidence-foot-unavailable">
                    <span>Run-level outcomes unavailable</span>
                    {verification ? (
                      <span className={`campaign-evidence-verification${campaign.verifierState === 'failed' ? ' campaign-verification-failed' : ''}`}>
                        {verification}
                      </span>
                    ) : null}
                  </div>
                )}
                {startedLabel || campaign.runSeconds !== undefined ? (
                  <div className="campaign-evidence-times">
                    {startedLabel ? (
                      <span title={`Started ${formatTimestamp(startedAt)}`}>
                        {startedLabel}
                      </span>
                    ) : <span />}
                    {campaign.runSeconds !== undefined ? (
                      <span
                        className="campaign-evidence-runtime"
                        title={`Run time: time spent executing assignments; stop/resume gaps excluded${campaign.endedAt ? `. Ended ${formatTimestamp(campaign.endedAt)}` : ''}`}
                      >
                        Run {formatDuration(campaign.runSeconds)}
                      </span>
                    ) : null}
                  </div>
                ) : null}
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}

