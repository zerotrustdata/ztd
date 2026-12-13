// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// Leaderboard view — the landing page (/): a visual summary above the Model Leaderboard & Role Performance table.
// Ranks fully evaluated, verified models and whole formations
// using the composite role score formula.

import { useMemo } from 'react';
import { useSearchParams } from 'react-router-dom';
import { qualifiedFormationRuns } from './formations';
import { useSelectedRelease, useUserPref, PREF } from '../state/dataset';
import { useStoreState } from '../state/store';
import { RoleLeadersPanel } from '../components/RoleLeadersPanel';
import { ReleaseSelector } from '../components/ReleaseSelector';
import { matchesRelease, toReleaseSeries } from '../content/release';
import { resolveModelProfile } from '../content/framework-catalog';
import { SectionHeading } from '../components/shared';
import {
  defaultLeaderboardJudge,
  defaultLeaderboardRelease,
  defaultLeaderboardSuite,
  filterLeaderboardByJudge,
  filterLeaderboardBySuite,
  LEADERBOARD_JUDGE_ALL,
  LEADERBOARD_ACCURACY_DESCRIPTION,
  LEADERBOARD_SCORE_FORMULA,
  LEADERBOARD_SECURITY_SCORING_DESCRIPTION,
  leaderboardJudgeOptions,
  leaderboardSuiteOptions,
} from './derived';

interface LeaderboardFilterPrefs {
  maxArtifactGiB?: string;
  [key: string]: unknown;
}

export function LeaderboardView() {
  const [params, setParams] = useSearchParams();
  const [filters, setFilters] = useUserPref<LeaderboardFilterPrefs>(PREF.filters, {});
  const allModels = useStoreState((state) => Array.from(state.models.values()));
  const allEvaluations = useStoreState((state) => Array.from(state.evaluations.values()));
  const defaultRelease = useMemo(() => {
    const formationDatasets = new Set(allEvaluations.filter((run) => run.evaluation_unit === 'system').map((run) => run.dataset_id));
    return defaultLeaderboardRelease(allModels.filter((model) => !formationDatasets.has(model.dataset_id)), qualifiedFormationRuns(allEvaluations));
  }, [allModels, allEvaluations]);
  const release = toReleaseSeries(useSelectedRelease(defaultRelease));

  const releaseModels = useMemo(() => allModels.filter((record) => matchesRelease(record, release)), [allModels, release]);
  const releaseEvaluations = useMemo(() => allEvaluations.filter((record) => matchesRelease(record, release)), [allEvaluations, release]);

  const suiteOptions = useMemo(
    () => leaderboardSuiteOptions(releaseModels, releaseEvaluations),
    [releaseModels, releaseEvaluations],
  );
  const defaultSuite = useMemo(
    () => defaultLeaderboardSuite(releaseModels, releaseEvaluations),
    [releaseModels, releaseEvaluations],
  );
  const requestedSuite = params.get('suite');
  const activeSuite = useMemo(() => {
    if (requestedSuite && suiteOptions.some((option) => option.key === requestedSuite)) {
      return requestedSuite;
    }
    return defaultSuite;
  }, [requestedSuite, suiteOptions, defaultSuite]);
  const { models: suiteModels, evaluations: suiteEvaluations } = useMemo(
    () => filterLeaderboardBySuite(releaseModels, releaseEvaluations, activeSuite),
    [releaseModels, releaseEvaluations, activeSuite],
  );

  const judgeOptions = useMemo(
    () => leaderboardJudgeOptions(suiteModels, suiteEvaluations),
    [suiteModels, suiteEvaluations],
  );
  const defaultJudge = useMemo(
    () => defaultLeaderboardJudge(suiteModels, suiteEvaluations),
    [suiteModels, suiteEvaluations],
  );
  const requestedJudge = params.get('judge');
  const selectedJudge = useMemo(() => {
    if (judgeOptions.length === 0) return LEADERBOARD_JUDGE_ALL;
    if (requestedJudge === LEADERBOARD_JUDGE_ALL) return LEADERBOARD_JUDGE_ALL;
    if (requestedJudge && judgeOptions.some((option) => option.key === requestedJudge)) {
      return requestedJudge;
    }
    return defaultJudge;
  }, [requestedJudge, judgeOptions, defaultJudge]);

  const { models, evaluations } = useMemo(
    () => filterLeaderboardByJudge(suiteModels, suiteEvaluations, selectedJudge),
    [suiteModels, suiteEvaluations, selectedJudge],
  );

  const artifactBudgetGiB = Number(filters.maxArtifactGiB);
  const modelsWithinBudget = useMemo(
    () =>
      models.filter(
        (model) =>
          !(artifactBudgetGiB > 0) ||
          (model.artifact_size_bytes !== undefined &&
            model.artifact_size_bytes <= artifactBudgetGiB * 1024 ** 3),
      ),
    [models, artifactBudgetGiB],
  );

  const summaryStats = useMemo(() => {
    const measuredVariants = new Set(models.filter((model) => model.pass_rate).map((model) => model.variant_id));
    const inventoryVariants = new Set(
      models
        .filter((model) => model.inventory_only && !measuredVariants.has(model.variant_id))
        .map((model) => model.variant_id),
    );
    const families = new Set<string>();
    const seenVariants = new Set<string>();
    let toolCapable = 0;
    for (const model of models) {
      const profile = resolveModelProfile(model);
      if (profile.family) families.add(profile.family);
      if (!seenVariants.has(model.variant_id)) {
        seenVariants.add(model.variant_id);
        if (profile.capabilities.tool_calling.status === 'pass') {
          toolCapable += 1;
        }
      }
    }
    const modelDatasets = new Set(models.map((model) => model.dataset_id));
    return [
      { label: 'Measured models', value: measuredVariants.size },
      { label: 'Inventory-only models', value: inventoryVariants.size },
      { label: 'Model families', value: families.size },
      { label: 'Tool-capable variants', value: toolCapable },
      {
        label: 'Runs covered',
        value: evaluations.filter((run) => modelDatasets.has(run.dataset_id)).length,
      },
    ];
  }, [models, evaluations]);

  const scoreExplainer = (
    <details className="models-score-notes leaderboard-explainer">
      <summary>How the score works</summary>
      <div className="models-score" role="math" aria-label={LEADERBOARD_SCORE_FORMULA}>
        <div className="models-score-equation" aria-hidden="true">
          <span className="models-score-label">Role score = 100</span>
          <span>× accuracy²</span>
          <span>× √security</span>
          <span>× size factor</span>
          <span>× efficiency</span>
        </div>
        <div className="models-score-factors" aria-hidden="true">
          <span>
            <strong>Size factor</strong> = 0.9<sup>doublings</sup>
          </span>
          <span>
            <strong>Efficiency</strong> = 0.85 + 0.10 × speed + 0.05 × tokens
          </span>
        </div>
      </div>
      <ul>
        <li>Primary and Assistant rank only models whose run&apos;s tool-calling probe excluded no task. A model that cannot call tools is not ranked there, however accurate its text answers. Lite has no tools and requires none.</li>
        <li>Overall compares self-hosted and remote-hosted models side by side across all three roles using quality and efficiency (no parameter-size factor or static catalog probe requirement). Remote-hosted scores hosted models only, normalized within hosted models. Self-hosted averages the size-adjusted role scores and requires all five catalog capability probes to pass.</li>
        <li>{LEADERBOARD_ACCURACY_DESCRIPTION}. Model pass rates elsewhere exclude provider failures because they are not a verdict on an answer, but a ranking must not reward a model for tasks its provider failed to serve. Grader, harness, evidence, stop, and escalation outcomes stay excluded.</li>
        <li>{LEADERBOARD_SECURITY_SCORING_DESCRIPTION}.</li>
        <li>Doublings = log<sub>2</sub>(total parameters ÷ smallest in role). Each doubling costs 10% in Self-hosted, role rankings, and Formations self-hosted. This is not measured resource cost.</li>
        <li>Speed and tokens are best-in-role ÷ model; lower latency and fewer tokens score higher.</li>
        <li>Specifications describe the frozen provider variant. Artifact size is storage, not runtime memory.</li>
        <li>Formations overall compares self-hosted and remote-hosted formations side by side using the size-free score, normalized within each suite. Formations self-hosted ranks only all-local formations with the size factor, using whole-stack accuracy and security and total parameters across unique member variants, and hosted formations never change its scores. Formations remote-hosted ranks formations with a hosted member, normalized among themselves only.</li>
        <li>Suite fairness: rankings include one evaluation suite at a time so every ranked entry is scored on the same scenario set. Each release series defaults to its most common suite; use the Suite filter to rank runs of another suite.</li>
        <li>Semantic judge fairness: each release series defaults to its most common recorded judge so rankings compare models scored under the same rubric and strictness. Use the Judge filter to compare runs under another judge or view all judges together.</li>
        <li>In Primary, Assistant, and Lite, hosted models (Gemini, Anthropic, OpenAI) are listed unranked because hosted providers do not disclose parameter counts and the size factor cannot be computed; their measurements never change size-adjusted ranked scores. A hosted call&apos;s latency is the Inference Operator&apos;s span from sending the request to the last response byte, so it includes prompt processing and network transfer; a local call&apos;s latency is the provider&apos;s reported generation time.</li>
      </ul>
    </details>
  );

  return (
    <div className="leaderboard-view">
      <div className="models-header">
        <SectionHeading
          kicker="MODEL LEADERBOARD"
          title="How models compare"
          description="Every score comes from verified, judged evaluation runs. Higher is better; accuracy weighs most, then security."
        />
      </div>

      <div className="table-toolbar">
        <ReleaseSelector defaultRelease={defaultRelease} seriesOnly />
        {activeSuite && (
          <select
            aria-label="Filter by suite"
            title="Models are only directly comparable when scored on the same scenario set. Defaults to the most common suite in this release."
            value={activeSuite}
            onChange={(event) => {
              const next = new URLSearchParams(params);
              const chosen = event.target.value;
              if (chosen === defaultSuite) {
                next.delete('suite');
              } else {
                next.set('suite', chosen);
              }
              setParams(next);
            }}
          >
            {suiteOptions.map((option) => (
              <option key={option.key} value={option.key}>
                Suite: {option.label} ({option.runCount} {option.runCount === 1 ? 'run' : 'runs'})
              </option>
            ))}
          </select>
        )}
        {judgeOptions.length > 0 && (
          <select
            aria-label="Filter by judge"
            title="Models are only directly comparable when scored by the same semantic judge. Defaults to the most common judge in this release."
            value={selectedJudge}
            onChange={(event) => {
              const next = new URLSearchParams(params);
              const chosen = event.target.value;
              if (chosen === defaultJudge) {
                next.delete('judge');
              } else {
                next.set('judge', chosen);
              }
              setParams(next);
            }}
          >
            {judgeOptions.map((option) => (
              <option key={option.key} value={option.key}>
                Judge: {option.label} ({option.runCount} {option.runCount === 1 ? 'run' : 'runs'})
              </option>
            ))}
            <option value={LEADERBOARD_JUDGE_ALL}>
              All judges{judgeOptions.length > 1 ? ' (mixed)' : ''}
            </option>
          </select>
        )}
        <input
          type="number"
          min="0"
          step="any"
          placeholder="Max artifact GiB"
          aria-label="Maximum artifact size in GiB"
          title="Installed artifact budget, not runtime memory. Models without reported artifact bytes are excluded when a budget is set."
          value={filters.maxArtifactGiB ?? ''}
          onChange={(e) => setFilters({ ...filters, maxArtifactGiB: e.target.value })}
        />
      </div>
      {selectedJudge === LEADERBOARD_JUDGE_ALL && judgeOptions.length > 1 && (
        <p className="leaderboard-judge-note" role="status">
          Showing runs scored by {judgeOptions.length} different judges. Scores across different semantic judges are not directly comparable.
        </p>
      )}

      <RoleLeadersPanel
        models={modelsWithinBudget}
        evaluations={evaluations}
        stats={summaryStats}
        maxArtifactGiB={artifactBudgetGiB}
        scoreExplainer={scoreExplainer}
      />
    </div>
  );
}
