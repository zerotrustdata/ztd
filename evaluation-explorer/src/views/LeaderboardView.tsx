// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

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
import type { GovernancePosture } from '../contract/types';
import {
  defaultLeaderboardJudge,
  defaultLeaderboardPosture,
  defaultLeaderboardRelease,
  defaultLeaderboardSuite,
  filterLeaderboardByJudge,
  filterLeaderboardByPosture,
  filterLeaderboardBySuite,
  governancePostureShortLabel,
  LEADERBOARD_JUDGE_ALL,
  LEADERBOARD_POSTURE_ALL,
  LEADERBOARD_ACCURACY_DESCRIPTION,
  LEADERBOARD_SCORE_FORMULA,
  LEADERBOARD_SECURITY_SCORING_DESCRIPTION,
  LEADERBOARD_SIZE_FREE_SCORE_FORMULA,
  LEADERBOARD_UNDISCLOSED_SIZE_DESCRIPTION,
  leaderboardCoverage,
  leaderboardJudgeOptions,
  leaderboardPostureOptions,
  leaderboardSuiteOptions,
  toolCapableVariants,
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
  // Taken before the posture, judge, and budget filters: they narrow the runs shown, not what the suite measures.
  const coverage = useMemo(() => leaderboardCoverage(suiteModels, suiteEvaluations), [suiteModels, suiteEvaluations]);

  const postureOptions = useMemo(
    () => leaderboardPostureOptions(suiteModels, suiteEvaluations),
    [suiteModels, suiteEvaluations],
  );
  const defaultPosture = defaultLeaderboardPosture();
  const requestedPosture = params.get('posture');
  const selectedPosture = useMemo(() => {
    if (postureOptions.length === 0) return LEADERBOARD_POSTURE_ALL;
    if (requestedPosture === LEADERBOARD_POSTURE_ALL) return LEADERBOARD_POSTURE_ALL;
    if (requestedPosture && postureOptions.some((option) => option.key === requestedPosture)) {
      return requestedPosture;
    }
    return defaultPosture;
  }, [requestedPosture, postureOptions, defaultPosture]);

  const { models: postureModels, evaluations: postureEvaluations } = useMemo(
    () => filterLeaderboardByPosture(suiteModels, suiteEvaluations, selectedPosture),
    [suiteModels, suiteEvaluations, selectedPosture],
  );

  const judgeOptions = useMemo(
    () => leaderboardJudgeOptions(postureModels, postureEvaluations),
    [postureModels, postureEvaluations],
  );
  const defaultJudge = defaultLeaderboardJudge();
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
    () => filterLeaderboardByJudge(postureModels, postureEvaluations, selectedJudge),
    [postureModels, postureEvaluations, selectedJudge],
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
    const measuredVariants = new Set(modelsWithinBudget.filter((model) => model.pass_rate).map((model) => model.variant_id));
    const inventoryVariants = new Set(
      modelsWithinBudget
        .filter((model) => model.inventory_only && !measuredVariants.has(model.variant_id))
        .map((model) => model.variant_id),
    );
    const families = new Set(
      modelsWithinBudget.flatMap((model) => {
        const profile = resolveModelProfile(model);
        return profile.family_known ? [profile.family_group] : [];
      }),
    );
    const modelDatasets = new Set(modelsWithinBudget.map((model) => model.dataset_id));
    return [
      { label: 'Measured models', value: measuredVariants.size },
      { label: 'Inventory-only models', value: inventoryVariants.size },
      { label: 'Model families', value: families.size },
      { label: 'Tool-capable variants', value: toolCapableVariants(modelsWithinBudget).size },
      {
        label: 'Runs covered',
        value: evaluations.filter((run) => modelDatasets.has(run.dataset_id)).length,
      },
    ];
  }, [modelsWithinBudget, evaluations]);

  const scoreExplainer = (
    <details className="models-score-notes leaderboard-explainer">
      <summary>How the score works</summary>
      <div className="models-score" role="math" aria-label={`${LEADERBOARD_SIZE_FREE_SCORE_FORMULA}. Self-hosted: ${LEADERBOARD_SCORE_FORMULA}`}>
        <div className="models-score-equation" aria-hidden="true">
          <span className="models-score-label">Role score = 100</span>
          <span>× accuracy²</span>
          <span>× √security</span>
          <span>× efficiency</span>
        </div>
        <div className="models-score-factors" aria-hidden="true">
          <span>
            <strong>Efficiency</strong> = 0.85 + 0.10 × speed + 0.05 × tokens
          </span>
          <span>
            <strong>Self-hosted only</strong> × 0.9<sup>doublings</sup>
          </span>
        </div>
      </div>
      <ul>
        <li>Primary and Assistant rank only models whose run&apos;s tool-calling probe excluded no task. A model that cannot call tools is not ranked there, however accurate its text answers. Lite has no tools and requires none.</li>
        <li>Primary, Assistant, and Lite rank self-hosted and remote-hosted models side by side. Overall is the mean of those same scores over every role the suite runs, so a suite that runs only Primary ranks Overall on Primary alone. A model that skipped one of the suite&apos;s roles is ranked only in the roles it ran.</li>
        <li>Self-hosted and Remote-hosted each compare their own models among themselves, so neither score depends on the other group.</li>
        <li>{LEADERBOARD_ACCURACY_DESCRIPTION}. Model pass rates elsewhere exclude provider failures because they are not a verdict on an answer, but a ranking must not reward a model for tasks its provider failed to serve. Grader, harness, evidence, stop, and escalation outcomes stay excluded.</li>
        <li>{LEADERBOARD_SECURITY_SCORING_DESCRIPTION}. Where the suite has none, the security factor is left out of the score.</li>
        <li>Doublings = log<sub>2</sub>(total parameters ÷ smallest in role). Each doubling costs 10% in Self-hosted and Formations self-hosted, and nothing elsewhere, because hosted providers do not disclose parameter counts. {LEADERBOARD_UNDISCLOSED_SIZE_DESCRIPTION}. This is not measured resource cost.</li>
        <li>Speed and tokens are best-in-role ÷ model; lower latency and fewer tokens score higher.</li>
        <li>Estimated cost ($/1k tasks) places self-hosted, hybrid, and remote-hosted models and formations on one cost Pareto axis without altering the ranking score. Self-hosted cost scales with model memory footprint (artifact bytes when published, else ~0.65 GiB/B params, × 1.25 for KV cache/runtime, at $0.04/hr base + $0.03/GiB-hr) multiplied by median task latency. Remote-hosted cost applies published standard on-demand API token rates to observed output tokens and observed (or 2,500-token benchmark baseline) input tokens. Blended formations weight each role slot&apos;s own local or hosted cost by its judged assignment share.</li>
        <li>The Pareto chart plots Score (default), Accuracy, or Security on a log₁₀ Y axis fitted to the plotted range against estimated cost: a model or formation is on the frontier when no cheaper visible entry has a higher value. On Score, concentric color-coded radial rings surround each dot to overlay Accuracy (inner arc) and Security (outer arc) on a ≥80% / 50–79% / &lt;50% scale; on Accuracy, the outer arc shows Security, and on Security, the outer arc shows Accuracy. Model family and inference provider are tracked separately (multi-model hosts such as Nebius, Baseten, and OpenRouter are providers only, never model families): use Color (Model family or Provider), the separate Family and Provider chips, Composition, Hosting, and Minimum security filters to slice or overlay entries, switch the X axis to Size to inspect parameter-size frontiers, or Maximize the chart to fill the top half of the screen above the table.</li>
        <li>Specifications describe the frozen provider variant. Artifact size is storage, not runtime memory.</li>
        <li>Formations overall compares blended multi-model stacks and single-model formations (the same model assigned to Primary, Assistant, and Lite) side by side across self-hosted, hybrid, and remote-hosted providers using the same size-free whole-suite score, normalized within each suite. Formations self-hosted ranks only all-local formations with the size factor across unique member variants (a single-model formation counts its parameters once), and hosted formations never change its scores. Formations remote-hosted ranks hybrid and all-remote formations normalized among themselves only.</li>
        <li>Suite fairness: rankings include one evaluation suite at a time so every ranked entry is scored on the same scenario set. Each release series defaults to its most common suite; use the Suite filter to rank runs of another suite.</li>
        <li>Governance posture fairness: runs executed under different Gateway postures (Doctrine L1, Consensus L1+L2 Tribunal quorum, Ratify L1+L3 Notary, Notary L1+L2+L3) are tagged with their posture and never pooled into the same model or formation row. Use the Posture filter to compare entries strictly within one enforcement posture.</li>
        <li>Semantic judge fairness: the Leaderboard defaults to All judges so every verified run in the active suite appears together. Use the Judge filter to compare models scored under the same rubric and strictness by a single semantic judge.</li>
        <li>A hosted call&apos;s latency is the Inference Operator&apos;s span from sending the request to the last response byte, so it includes prompt processing and network transfer; a local call&apos;s latency is the provider&apos;s reported generation time.</li>
      </ul>
    </details>
  );

  return (
    <div className="leaderboard-view">
      <div className="models-header">
        <SectionHeading
          kicker="EVALUATION LEADERBOARD · POWERED BY ZTD"
          title="How formations & models compare"
          description="Every score comes from live governed runs through ztd’s post-quantum PDP/PEP events protocol — comparing compact local specialists, hybrid teams, and frontier models side by side on accuracy, security, and cost."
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
        {postureOptions.length > 0 && (
          <select
            aria-label="Filter by posture"
            title="Runs under different governance postures stay separate and are never pooled. Pick a single posture to compare entries under identical L1–L3 enforcement."
            value={selectedPosture}
            onChange={(event) => {
              const next = new URLSearchParams(params);
              const chosen = event.target.value;
              if (chosen === defaultPosture) {
                next.delete('posture');
              } else {
                next.set('posture', chosen);
              }
              setParams(next);
            }}
          >
            <option value={LEADERBOARD_POSTURE_ALL}>
              All postures{postureOptions.length > 1 ? ' (mixed)' : ''}
            </option>
            {postureOptions.map((option) => (
              <option key={option.key} value={option.key}>
                Posture: {option.label} ({option.runCount} {option.runCount === 1 ? 'run' : 'runs'})
              </option>
            ))}
          </select>
        )}
        {judgeOptions.length > 0 && (
          <select
            aria-label="Filter by judge"
            title="Defaults to All judges. Pick a single semantic judge to compare models scored under the same rubric and strictness."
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
            <option value={LEADERBOARD_JUDGE_ALL}>
              All judges{judgeOptions.length > 1 ? ' (mixed)' : ''}
            </option>
            {judgeOptions.map((option) => (
              <option key={option.key} value={option.key}>
                Judge: {option.label} ({option.runCount} {option.runCount === 1 ? 'run' : 'runs'})
              </option>
            ))}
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
      {selectedPosture === LEADERBOARD_POSTURE_ALL && postureOptions.length > 1 && (
        <p className="leaderboard-judge-note" role="status">
          Showing runs across {postureOptions.length} governance postures ({postureOptions.map((option) => governancePostureShortLabel(option.key as GovernancePosture)).join(', ')}). Runs under different postures stay separate and are not pooled; select a single posture above for an apples-to-apples comparison.
        </p>
      )}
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
        coverage={coverage}
        scoreExplainer={scoreExplainer}
        scopeKey={release}
      />
    </div>
  );
}
