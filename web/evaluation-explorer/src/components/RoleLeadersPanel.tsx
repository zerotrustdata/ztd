// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { useMemo, useState, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { formatParameterCount, resolveModelProfile } from '../content/framework-catalog';
import {
  formatCostPer1kTasks,
  providerSegmentKey,
  providerSegmentLabel,
  type FormationHosting,
  type ProviderSegmentKey,
} from '../content/model-cost';
import { formatProviderClassLabel, isHostedProviderClass } from '../content/provider';
import { MODEL_ROLE_WIRE_ORDER, roleScopeFor } from '../content/roles';
import {
  formatLatency,
  formatDuration,
  formatNumber,
  formatPercent,
  formatTokens,
  formatRank,
  UnavailableValue,
} from './shared';
import { formatCompact } from '../utils/format';
import {
  DEFAULT_LEADERBOARD_SCORING,
  governancePostureDescription,
  governancePostureShortLabel,
  LEADERBOARD_ACCURACY_DESCRIPTION,
  LEADERBOARD_SCORE_FORMULA,
  LEADERBOARD_SECURITY_NOT_APPLICABLE_DESCRIPTION,
  LEADERBOARD_SECURITY_SCORING_DESCRIPTION,
  LEADERBOARD_UNDISCLOSED_SIZE_DESCRIPTION,
  leaderboardCoverage,
  leaderboardScoreFormula,
  QUALITY_ONLY_LEADERBOARD_SCORING,
  roleLabel,
  modelRoleLeaderboardRows,
  modelCombinedOverallLeaderboardRows,
  modelRemoteHostedLeaderboardRows,
  modelSelfHostedLeaderboardRows,
  type LeaderboardCoverage,
  type LeaderboardScoringOptions,
  type ModelLeaderboardRow,
  type ModelOverallLeaderboardRow,
} from '../views/derived';
import type { EvaluationSummary, ModelRole, ModelSummary } from '../contract/types';
import { ModelScoreCoverage } from './evidence';
import { FormationTable, formationHref } from './FormationTable';
import { LeaderboardGlance, type GlanceRow } from './LeaderboardGlance';
import {
  filterFormationRows,
  formationHostingLabel,
  formationLeaderboardRows,
  formationOverallRows,
  formationRemoteHostedRows,
  type FormationComposition,
  type FormationLeaderboardRow,
} from '../views/formations';
import { PREF, useUserPref } from '../state/dataset';

export type LeaderboardSortField =
  | 'rank'
  | 'model'
  | 'family'
  | 'provider'
  | 'role'
  | 'score'
  | 'accuracy'
  | 'security'
  | 'speed'
  | 'tokens'
  | 'cost'
  | 'size'
  | 'throughput'
  | 'run_time';

interface LeaderboardColumnDef {
  field: LeaderboardSortField;
  label: string;
  title: string;
  initialDirection: 'asc' | 'desc';
}

const LEADERBOARD_COLUMNS: LeaderboardColumnDef[] = [
  {
    field: 'rank',
    label: 'Rank',
    title: 'Rank within category or overall',
    initialDirection: 'asc',
  },
  {
    field: 'model',
    label: 'Model',
    title: 'Model variant name',
    initialDirection: 'asc',
  },
  {
    field: 'family',
    label: 'Family',
    title: 'Model family (architecture / lineage, independent of hosting provider)',
    initialDirection: 'asc',
  },
  {
    field: 'provider',
    label: 'Provider',
    title: 'Inference provider serving the model (self-hosted runtime or hosted API)',
    initialDirection: 'asc',
  },
  {
    field: 'role',
    label: 'Role',
    title: 'Designated role (Primary, Assistant, Lite)',
    initialDirection: 'asc',
  },
  {
    field: 'score',
    label: 'Score',
    title: LEADERBOARD_SCORE_FORMULA,
    initialDirection: 'desc',
  },
  {
    field: 'accuracy',
    label: 'Accuracy',
    title: `Accuracy: overall task pass rate for this designated role. ${LEADERBOARD_ACCURACY_DESCRIPTION}`,
    initialDirection: 'desc',
  },
  {
    field: 'security',
    label: 'Security',
    title: 'Security: pass rate on security category tasks',
    initialDirection: 'desc',
  },
  {
    field: 'speed',
    label: 'Speed',
    title: 'Assignment-count-weighted mean of run p50 latencies; faster is better',
    initialDirection: 'desc',
  },
  {
    field: 'tokens',
    label: 'Tokens',
    title: 'Assignment-count-weighted mean of run median output tokens per assignment; fewer is better',
    initialDirection: 'desc',
  },
  {
    field: 'cost',
    label: 'Est. cost',
    title: 'Estimated USD per 1,000 tasks: size-scaled amortized local GPU/host cost × median task latency for self-hosted models, or published standard on-demand API token rates × task tokens for remote-hosted models. Lower is better and contributes up to 12% of the balanced score when Cost is enabled.',
    initialDirection: 'desc',
  },
  {
    field: 'size',
    label: 'Parameters',
    title: `Total parameters published for the frozen provider variant. Smaller disclosed models earn a compact-size bonus (up to 8%, anchored at 1B) plus an open-weight bonus (5%) when Size & Open is enabled. ${LEADERBOARD_UNDISCLOSED_SIZE_DESCRIPTION}. This is not measured memory or compute cost.`,
    initialDirection: 'desc',
  },
  {
    field: 'throughput',
    label: 'Tokens/s',
    title: 'Throughput: tokens generated per second',
    initialDirection: 'desc',
  },
  {
    field: 'run_time',
    label: 'Run time',
    title: 'Run time: time spent executing assignments, excluding stop/resume and verification gaps; smaller is better',
    initialDirection: 'desc',
  },
];

const ROLE_LIST_FORMAT = new Intl.ListFormat('en-US', { type: 'conjunction' });

function roleList(roles: ModelRole[]): string {
  return ROLE_LIST_FORMAT.format(roles.map(roleLabel));
}

/** Column descriptions for a table whose scores average `roles`; a role tab averages only itself. */
function scopedColumnTitles(
  roles: ModelRole[],
  securityDescription: string,
  scoring: LeaderboardScoringOptions,
): Partial<Record<LeaderboardSortField, string>> {
  const formula = `${leaderboardScoreFormula(scoring)}. ${securityDescription}.`;
  if (roles.length < 2) {
    return { score: formula, security: `Security: pass rate on security category tasks. ${securityDescription}` };
  }
  return {
    score: `Overall score = (${roles.map((role) => `${roleLabel(role)} score`).join(' + ')}) / ${roles.length}; all qualified runs are pooled within each role before scoring. ${formula}`,
    accuracy: `Mean accuracy across ${roleList(roles)}, with equal weight per role. ${LEADERBOARD_ACCURACY_DESCRIPTION}`,
    security: `Mean security score across roles with applicable security scenarios. ${securityDescription}`,
    speed: 'Mean of role latency aggregates (assignment-count-weighted run p50s); faster is better',
    tokens: 'Mean output tokens per task across roles; fewer is better',
    throughput: 'Mean of role throughput aggregates (assignment-count-weighted run p50s); unavailable if any contributor lacks throughput',
    run_time: 'Total run time of distinct contributing datasets; shared runs count once',
  };
}

type OverallCategory = 'all' | 'self-hosted' | 'remote-hosted';

const OVERALL_CATEGORY_NOTES: Record<OverallCategory, string> = {
  all: 'All single models (self-hosted and remote-hosted, including homogeneous solo runs) ranked side by side with the active score weighting.',
  'self-hosted': `Self-hosted models only, compared among themselves with the active score weighting. ${LEADERBOARD_UNDISCLOSED_SIZE_DESCRIPTION}.`,
  'remote-hosted': 'Remote-hosted models only, compared among themselves with the active score weighting.',
};

/** What a model must have run to get a row in an overall category. */
function overallRequirement(roles: ModelRole[]): string {
  if (roles.length === 0) return 'A model needs qualified results in every role its suite runs.';
  return roles.length === 1
    ? `This suite runs only ${roleList(roles)}, so the score is the ${roleList(roles)} score.`
    : `The score is the mean of the ${roleList(roles)} scores, so a model needs qualified results in each of those roles.`;
}

/** Formation categories: size-free Overall, size-adjusted all-local (self-hosted), and hosted-member (remote-hosted). */
export type FormationCategory = 'formations-overall' | 'formations' | 'formations-remote-hosted';

export type LeaderboardCategory = OverallCategory | ModelRole | FormationCategory;

const VALID_CATEGORIES = new Set<LeaderboardCategory>([
  'all',
  'self-hosted',
  'remote-hosted',
  'primary',
  'assistant',
  'lite',
  'formations-overall',
  'formations',
  'formations-remote-hosted',
]);

const FORMATION_CATEGORY_NOTES: Record<FormationCategory, string> = {
  'formations-overall': 'Every formation side by side — blended multi-model stacks and single-model formations (same model across Primary, Assistant, and Lite), across self-hosted, hybrid, and remote-hosted providers — scored identically within each suite using the active score weighting. Completed, verified runs contribute in proportion to their judged assignments. In a suite with security tasks, missing security earns zero credit.',
  formations: `Self-hosted formations only (blended and single-model, all local): scored within each suite using the active score weighting across unique member variants (a single-model formation counts its weights once). ${LEADERBOARD_UNDISCLOSED_SIZE_DESCRIPTION}. Formations with a hosted member are excluded, so these scores never change when hosted formations are added.`,
  'formations-remote-hosted': 'Formations with at least one hosted member (hybrid local + cloud blends and all-remote single- or multi-provider formations): scored identically within hosted-member formations of each suite using the active score weighting. Hybrid formations earn proportional compact-size and open-weight credit for their local open-weight role slots.',
};

function isFormationCategory(category: LeaderboardCategory): category is FormationCategory {
  return category === 'formations-overall' || category === 'formations' || category === 'formations-remote-hosted';
}

function compareNullableNumber(
  a: number | undefined,
  b: number | undefined,
  smallerIsBetter: boolean,
): number {
  if (a === undefined && b === undefined) return 0;
  if (a === undefined) return 1;
  if (b === undefined) return -1;
  return smallerIsBetter ? a - b : b - a;
}

function rowProviderDisplay(model: ModelSummary): string {
  return model.backend_provider_class ? formatProviderClassLabel(model.backend_provider_class) : 'Self-hosted';
}

function compareLeaderboardRows(
  a: ModelLeaderboardRow,
  b: ModelLeaderboardRow,
  field: LeaderboardSortField,
  direction: 'asc' | 'desc',
): number {
  if (field === 'rank') {
    return direction === 'asc' ? a.rank - b.rank : b.rank - a.rank;
  }
  if (field === 'score') {
    const diff = b.score - a.score || a.rank - b.rank;
    return direction === 'desc' ? diff : -diff;
  }
  if (field === 'cost') {
    // Missing cost estimates stay last in both directions.
    if (a.cost_per_1k_tasks === undefined && b.cost_per_1k_tasks === undefined) return a.rank - b.rank;
    if (a.cost_per_1k_tasks === undefined) return 1;
    if (b.cost_per_1k_tasks === undefined) return -1;
    const diff = a.cost_per_1k_tasks - b.cost_per_1k_tasks;
    const result = direction === 'desc' ? diff : -diff;
    return result !== 0 ? result : a.model.display_name.localeCompare(b.model.display_name);
  }
  if (field === 'size') {
    // An undisclosed size has no place in the order, so it stays last in both directions.
    if (a.parameter_count === undefined && b.parameter_count === undefined) return a.rank - b.rank;
    if (a.parameter_count === undefined) return 1;
    if (b.parameter_count === undefined) return -1;
    const diff = a.parameter_count - b.parameter_count;
    const result = direction === 'desc' ? diff : -diff;
    return result !== 0 ? result : a.model.display_name.localeCompare(b.model.display_name);
  }
  let diff = 0;
  switch (field) {
    case 'model':
      diff = a.model.display_name.localeCompare(b.model.display_name);
      return direction === 'asc' ? diff : -diff;
    case 'family': {
      const famA = resolveModelProfile(a.model);
      const famB = resolveModelProfile(b.model);
      if (famA.family_known !== famB.family_known) return famA.family_known ? -1 : 1;
      diff = famA.family.localeCompare(famB.family);
      if (diff !== 0) return direction === 'asc' ? diff : -diff;
      return a.rank - b.rank;
    }
    case 'provider': {
      diff = rowProviderDisplay(a.model).localeCompare(rowProviderDisplay(b.model));
      if (diff !== 0) return direction === 'asc' ? diff : -diff;
      return a.rank - b.rank;
    }
    case 'role':
      diff = a.model.role.localeCompare(b.model.role);
      return direction === 'asc' ? diff : -diff;
    case 'accuracy':
      // Higher pass rate is better
      diff = b.pass_rate - a.pass_rate;
      break;
    case 'security':
      // Higher security pass rate is better
      diff = compareNullableNumber(a.security, b.security, false);
      break;
    case 'speed':
      // Faster (smaller latency) is better: smaller the better
      diff = a.latency_p50_ms - b.latency_p50_ms;
      break;
    case 'tokens':
      // Fewer tokens is better: smaller the better
      diff = a.output_tokens - b.output_tokens;
      break;
    case 'throughput':
      // Higher throughput is better
      diff = compareNullableNumber(a.throughput_p50, b.throughput_p50, false);
      break;
    case 'run_time':
      // Shorter run time is better: smaller the better
      diff = compareNullableNumber(a.run_seconds, b.run_seconds, true);
      break;
  }

  // 'desc' is BEST FIRST (diff). 'asc' is WORST FIRST (reverse: -diff).
  const result = direction === 'desc' ? diff : -diff;
  if (result !== 0) return result;
  return a.model.display_name.localeCompare(b.model.display_name);
}

function RoleBadge({ role }: { role: ModelRole }) {
  return (
    <span className={`role-badge role-badge-${role}`} title={roleScopeFor(role)}>
      {roleLabel(role)}
    </span>
  );
}

function RankBadge({ rank }: { rank: number }) {
  const rankClass = rank <= 3 ? `rank-${rank}` : 'rank-default';
  return (
    <span className={`leaderboard-rank ${rankClass}`}>
      {formatRank(rank)}
    </span>
  );
}

function normalizeScoringOptions(value: unknown): LeaderboardScoringOptions {
  if (!value || typeof value !== 'object') return DEFAULT_LEADERBOARD_SCORING;
  const record = value as Partial<Record<keyof LeaderboardScoringOptions, unknown>>;
  return {
    cost: typeof record.cost === 'boolean' ? record.cost : DEFAULT_LEADERBOARD_SCORING.cost,
    size: typeof record.size === 'boolean' ? record.size : DEFAULT_LEADERBOARD_SCORING.size,
    speed: typeof record.speed === 'boolean' ? record.speed : DEFAULT_LEADERBOARD_SCORING.speed,
  };
}

/** Leaderboard browser across categories and overall, ranked by Score with sortable statistical columns. */
export function RoleLeadersPanel({
  models,
  evaluations,
  stats = [],
  maxArtifactGiB = 0,
  coverage: suiteCoverage,
  scoreExplainer,
  scopeKey,
}: {
  maxArtifactGiB?: number;
  /** What the whole suite measures. Pass it when `models` or `evaluations` are already filtered. */
  coverage?: LeaderboardCoverage;
  /** How the score is computed, shown below the visual summary and above the table. */
  scoreExplainer?: ReactNode;
  /** Scope identifier (such as the active release series); changing it clears in-session empty-tab overrides. */
  scopeKey?: string;
  models: ModelSummary[];
  evaluations: EvaluationSummary[];
  /** Inventory counts rendered below the visual summary. */
  stats?: { label: string; value: number }[];
}) {
  // Only an explicit click is stored; when a stored choice from another release has zero rows
  // in the active scope while the derived default has data, fall back rather than stranding
  // the view on an empty table. An in-session click still lets the user inspect any empty tab.
  const [storedCategory, setStoredCategory] = useUserPref<LeaderboardCategory | null>(PREF.leaderboardCategory, null);
  const [storedScoring, setStoredScoring] = useUserPref<LeaderboardScoringOptions>(
    PREF.leaderboardScoring,
    DEFAULT_LEADERBOARD_SCORING,
  );
  const scoring = useMemo(() => normalizeScoringOptions(storedScoring), [storedScoring]);
  const isBalancedScoring = scoring.cost && scoring.size && scoring.speed;
  const isQualityOnlyScoring = !scoring.cost && !scoring.size && !scoring.speed;
  const [sessionChoice, setSessionChoice] = useState<{ scope?: string; category: LeaderboardCategory } | null>(null);
  const [sortField, setSortField] = useState<LeaderboardSortField>('score');
  const [sortDirection, setSortDirection] = useState<'asc' | 'desc'>('desc');
  const [formationCompositionFilter, setFormationCompositionFilter] = useState<'all' | FormationComposition>('all');
  const [formationHostingFilter, setFormationHostingFilter] = useState<'all' | FormationHosting>('all');
  const [providerFilter, setProviderFilter] = useState<'all' | ProviderSegmentKey>('all');
  const [familyFilter, setFamilyFilter] = useState<'all' | string>('all');

  const isHostedMember = useMemo(() => {
    const hostedMembers = new Set(models.filter((model) => isHostedProviderClass(model.backend_provider_class))
      .map((model) => JSON.stringify([model.dataset_id, model.variant_id])));
    return (datasetId: string, variantId: string) => hostedMembers.has(JSON.stringify([datasetId, variantId]));
  }, [models]);
  const coverage = useMemo(() => suiteCoverage ?? leaderboardCoverage(models, evaluations), [suiteCoverage, models, evaluations]);
  const formationRows = useMemo(
    () => formationLeaderboardRows(evaluations, isHostedMember, maxArtifactGiB, coverage, models, scoring),
    [evaluations, isHostedMember, maxArtifactGiB, coverage, models, scoring],
  );
  const overallFormationRows = useMemo(
    () => formationOverallRows(evaluations, isHostedMember, maxArtifactGiB, coverage, models, scoring),
    [evaluations, isHostedMember, maxArtifactGiB, coverage, models, scoring],
  );
  const remoteFormationRows = useMemo(
    () => formationRemoteHostedRows(evaluations, isHostedMember, maxArtifactGiB, coverage, models, scoring),
    [evaluations, isHostedMember, maxArtifactGiB, coverage, models, scoring],
  );
  const qualifiedRows = useMemo(
    () => modelRoleLeaderboardRows(models, 'all', evaluations, coverage, scoring),
    [models, evaluations, coverage, scoring],
  );
  const selfHostedRows = useMemo(
    () => modelSelfHostedLeaderboardRows(models, evaluations, coverage, scoring),
    [models, evaluations, coverage, scoring],
  );
  const overallRows = useMemo(
    () => modelCombinedOverallLeaderboardRows(models, evaluations, coverage, scoring),
    [models, evaluations, coverage, scoring],
  );
  const remoteHostedRows = useMemo(
    () => modelRemoteHostedLeaderboardRows(models, evaluations, coverage, scoring),
    [models, evaluations, coverage, scoring],
  );
  const rowsByRole = useMemo(() => {
    const forRole = (role: ModelRole) => qualifiedRows
      .filter((row) => row.model.role === role)
      .map((row, index) => ({ ...row, rank: index + 1 }));
    return { primary: forRole('primary'), assistant: forRole('assistant'), lite: forRole('lite') };
  }, [qualifiedRows]);
  const evaluatedRoles = MODEL_ROLE_WIRE_ORDER.filter((role) => rowsByRole[role].length > 0);
  const categoryCount = (cat: LeaderboardCategory): number => {
    switch (cat) {
      case 'all': return overallRows.length;
      case 'self-hosted': return selfHostedRows.length;
      case 'remote-hosted': return remoteHostedRows.length;
      case 'formations-overall': return overallFormationRows.length;
      case 'formations': return formationRows.length;
      case 'formations-remote-hosted': return remoteFormationRows.length;
      case 'primary': return rowsByRole.primary.length;
      case 'assistant': return rowsByRole.assistant.length;
      case 'lite': return rowsByRole.lite.length;
    }
  };
  const derivedDefaultCategory: LeaderboardCategory =
    qualifiedRows.length === 0 && overallFormationRows.length > 0 ? 'formations-overall' : 'all';
  const activeSessionCategory =
    sessionChoice && sessionChoice.scope === scopeKey ? sessionChoice.category : null;
  const resolvedStoredCategory = storedCategory && VALID_CATEGORIES.has(storedCategory) ? storedCategory : null;
  const usableStoredCategory =
    resolvedStoredCategory &&
    (categoryCount(resolvedStoredCategory) > 0 || categoryCount(derivedDefaultCategory) === 0)
      ? resolvedStoredCategory
      : null;
  const category: LeaderboardCategory = activeSessionCategory ?? usableStoredCategory ?? derivedDefaultCategory;
  const isOverallScope = category === 'all' || category === 'self-hosted' || category === 'remote-hosted';
  const formationCategoryRows: FormationLeaderboardRow[] = category === 'formations-overall' ? overallFormationRows
    : category === 'formations-remote-hosted' ? remoteFormationRows
      : formationRows;
  const formationCompositionCounts = useMemo(() => ({
    all: formationCategoryRows.length,
    blended: formationCategoryRows.filter((row) => row.composition === 'blended').length,
    homogeneous: formationCategoryRows.filter((row) => row.composition === 'homogeneous').length,
  }), [formationCategoryRows]);
  const formationHostingCounts = useMemo(() => ({
    all: formationCategoryRows.length,
    'self-hosted': formationCategoryRows.filter((row) => row.hosting === 'self-hosted').length,
    hybrid: formationCategoryRows.filter((row) => row.hosting === 'hybrid').length,
    'remote-hosted': formationCategoryRows.filter((row) => row.hosting === 'remote-hosted').length,
  }), [formationCategoryRows]);
  const effectiveFormationComposition: 'all' | FormationComposition =
    formationCompositionFilter === 'blended' && formationCompositionCounts.blended === 0
      ? 'all'
      : formationCompositionFilter === 'homogeneous' && formationCompositionCounts.homogeneous === 0
        ? 'all'
        : formationCompositionFilter;
  const effectiveFormationHosting: 'all' | FormationHosting =
    formationHostingFilter !== 'all' && formationHostingCounts[formationHostingFilter] === 0
      ? 'all'
      : formationHostingFilter;
  // Declared union: an overall row is structurally a role row, so inference would collapse it.
  const categoryRows: Array<ModelLeaderboardRow | ModelOverallLeaderboardRow> = useMemo(
    () =>
      category === 'all'
        ? overallRows
        : category === 'self-hosted'
          ? selfHostedRows
          : category === 'remote-hosted'
            ? remoteHostedRows
            : isFormationCategory(category)
              ? []
              : rowsByRole[category],
    [category, overallRows, selfHostedRows, remoteHostedRows, rowsByRole],
  );

  // Provider and model-family options for the active category (display filters that preserve unified scores and ranks).
  const providerOptions = useMemo(() => {
    const counts = new Map<ProviderSegmentKey, number>();
    if (isFormationCategory(category)) {
      for (const row of formationCategoryRows) {
        for (const seg of row.providers) {
          counts.set(seg, (counts.get(seg) ?? 0) + 1);
        }
      }
    } else {
      for (const row of categoryRows) {
        const seg = providerSegmentKey(row.model.backend_provider_class);
        counts.set(seg, (counts.get(seg) ?? 0) + 1);
      }
    }
    return [...counts.entries()]
      .map(([key, count]) => ({ key, label: providerSegmentLabel(key), count }))
      .sort((a, b) => {
        if (a.key === 'local' && b.key !== 'local') return -1;
        if (b.key === 'local' && a.key !== 'local') return 1;
        return b.count - a.count || a.label.localeCompare(b.label);
      });
  }, [category, formationCategoryRows, categoryRows]);

  const familyOptions = useMemo(() => {
    const counts = new Map<string, number>();
    if (isFormationCategory(category)) {
      for (const row of formationCategoryRows) {
        for (const fam of row.model_families) {
          counts.set(fam, (counts.get(fam) ?? 0) + 1);
        }
      }
    } else {
      for (const row of categoryRows) {
        const profile = resolveModelProfile(row.model);
        if (profile.family_known) {
          counts.set(profile.family_group, (counts.get(profile.family_group) ?? 0) + 1);
        }
      }
    }
    return [...counts.entries()]
      .map(([name, count]) => ({ name, count }))
      .sort((a, b) => a.name.localeCompare(b.name));
  }, [category, formationCategoryRows, categoryRows]);

  const effectiveProvider: 'all' | ProviderSegmentKey =
    providerFilter !== 'all' && providerOptions.some((opt) => opt.key === providerFilter)
      ? providerFilter
      : 'all';
  const effectiveFamily: 'all' | string =
    familyFilter !== 'all' && familyOptions.some((opt) => opt.name === familyFilter)
      ? familyFilter
      : 'all';

  const visibleFormationRows = useMemo(
    () => filterFormationRows(formationCategoryRows, {
      composition: effectiveFormationComposition,
      hosting: effectiveFormationHosting,
      provider: effectiveProvider,
      family: effectiveFamily,
    }),
    [formationCategoryRows, effectiveFormationComposition, effectiveFormationHosting, effectiveProvider, effectiveFamily],
  );
  const visibleCategoryRows = useMemo(
    () => categoryRows.filter((row) => {
      if (effectiveProvider !== 'all' && providerSegmentKey(row.model.backend_provider_class) !== effectiveProvider) {
        return false;
      }
      if (effectiveFamily !== 'all') {
        const profile = resolveModelProfile(row.model);
        if (!profile.family_known || profile.family_group !== effectiveFamily) return false;
      }
      return true;
    }),
    [categoryRows, effectiveProvider, effectiveFamily],
  );

  const availableFormationHostings = (['self-hosted', 'hybrid', 'remote-hosted'] as const).filter(
    (hosting) => formationHostingCounts[hosting] > 0,
  );
  const showFormationCompositionFilter = formationCompositionCounts.blended > 0 && formationCompositionCounts.homogeneous > 0;
  const showFormationHostingFilter = availableFormationHostings.length >= 2;
  const showProviderFilter = providerOptions.length >= 2;
  const showFamilyFilter = familyOptions.length >= 2;
  const hasActiveSubFilters = effectiveProvider !== 'all' || effectiveFamily !== 'all';

  const scoredRoles = isOverallScope || isFormationCategory(category) ? coverage.roles : [category];
  const securityDescription = scoredRoles.some((role) => coverage.securityRoles.includes(role))
    ? LEADERBOARD_SECURITY_SCORING_DESCRIPTION : LEADERBOARD_SECURITY_NOT_APPLICABLE_DESCRIPTION;
  const scopedTitles = scopedColumnTitles(scoredRoles, securityDescription, scoring);
  const columns = LEADERBOARD_COLUMNS.filter((column) => !isOverallScope || column.field !== 'role');

  const sortedRows = useMemo(() => {
    return [...visibleCategoryRows].sort((a, b) =>
      compareLeaderboardRows(a, b, sortField, sortDirection),
    );
  }, [visibleCategoryRows, sortField, sortDirection]);

  const handleSort = (field: LeaderboardSortField) => {
    if (sortField === field) {
      setSortDirection((prev) => (prev === 'asc' ? 'desc' : 'asc'));
    } else {
      const col = LEADERBOARD_COLUMNS.find((c) => c.field === field);
      setSortField(field);
      setSortDirection(col?.initialDirection ?? 'desc');
    }
  };

  const handleCategoryChange = (next: LeaderboardCategory) => {
    setSessionChoice({ scope: scopeKey, category: next });
    setStoredCategory(next);
    setSortField('score');
    setSortDirection('desc');
    setFormationCompositionFilter('all');
    setFormationHostingFilter('all');
    setProviderFilter('all');
    setFamilyFilter('all');
  };

  const counts = {
    all: overallRows.length,
    selfHosted: selfHostedRows.length,
    remoteHosted: remoteHostedRows.length,
    formationsOverall: overallFormationRows.length,
    formations: formationRows.length,
    formationsRemoteHosted: remoteFormationRows.length,
    primary: rowsByRole.primary.length,
    assistant: rowsByRole.assistant.length,
    lite: rowsByRole.lite.length,
  };
  // Undisclosed sizes and unavailable costs stay last in both directions, so only valued rows swap ends.
  const reversibleCount = sortField === 'size'
    ? sortedRows.filter((row) => row.parameter_count !== undefined).length
    : sortField === 'cost'
      ? sortedRows.filter((row) => row.cost_per_1k_tasks !== undefined).length
      : sortedRows.length;
  const displayRankFor = (row: ModelLeaderboardRow, index: number): number => {
    if (
      hasActiveSubFilters ||
      sortField === 'rank' ||
      sortField === 'model' ||
      sortField === 'family' ||
      sortField === 'provider' ||
      sortField === 'role'
    ) {
      return row.rank;
    }
    return sortDirection === 'desc' || index >= reversibleCount ? index + 1 : reversibleCount - index;
  };
  // The glance draws rows in rank order, whatever the table is sorted by.
  const modelGlanceRows = useMemo<GlanceRow[]>(() => [...visibleCategoryRows]
    .sort((a, b) => a.rank - b.rank)
    .map((row) => {
      const modelHref = `/models/${row.model.dataset_id}/${row.model.variant_id}`;
      const profile = resolveModelProfile(row.model);
      return {
        key: `${row.model.dataset_id}:${row.model.variant_id}:${row.model.model_digest ?? ''}:${row.model.role}:${row.posture ?? ''}`,
        href: isOverallScope ? modelHref : `${modelHref}?role=${row.model.role}`,
        rank: row.rank,
        model: row.model,
        posture: row.posture,
        modelFamily: profile.family_known ? profile.family : undefined,
        modelFamilyGroup: profile.family_group,
        modelFamilyKey: profile.family_group_key,
        score: row.score,
        accuracy: row.pass_rate,
        security: row.security,
        latencyMs: row.latency_p50_ms,
        parameterCount: row.parameter_count,
        openWeightShare: row.open_weight ? 1 : 0,
        costPer1kTasks: row.cost_per_1k_tasks,
        costEstimate: row.cost_estimate,
        // One role's score is the overall score, so there is nothing to break down.
        roleScores: 'role_scores' in row && coverage.roles.length > 1 ? row.role_scores : undefined,
        runs: new Set(row.sources.map((source) => source.dataset_id)).size,
        judged: row.sources.reduce((sum, source) => sum + (source.pass_rate?.denominator ?? 0), 0),
      };
    }), [visibleCategoryRows, isOverallScope, coverage]);

  const formationGlanceRows = useMemo<GlanceRow[]>(() => [...visibleFormationRows]
    .sort((a, b) => a.rank - b.rank || b.score - a.score)
    .map((row) => ({
      key: row.key,
      href: formationHref(row),
      rank: row.rank,
      displayName: row.display_name,
      posture: row.posture,
      modelFamily: row.model_family,
      modelFamilyGroup: row.model_family_group,
      modelFamilyKey: row.model_family_key,
      hostingLabel: formationHostingLabel(row.hosting, row.providers),
      hostingSegment: row.hosting === 'self-hosted' ? 'self-hosted' : 'remote-hosted',
      providerSegment: row.provider_segment,
      formation: {
        composition: row.composition,
        hosting: row.hosting,
        roles: {
          primary: row.members.primary.display_name,
          assistant: row.members.assistant.display_name,
          lite: row.members.lite.display_name,
        },
        providers: row.providers,
      },
      score: row.score,
      accuracy: row.accuracy,
      security: row.summary.security_pass_rate?.estimate,
      latencyMs: row.summary.latency_p50_ms.value!,
      parameterCount: row.summary.parameter_count,
      openWeightShare: row.open_weight_share,
      costPer1kTasks: row.cost_per_1k_tasks,
      costEstimate: row.cost_estimate,
      runs: row.sources.length > 0
        ? row.sources.length
        : new Set((row.model_sources ?? []).map((model) => model.dataset_id)).size,
      judged: row.summary.pass_rate?.denominator ?? 0,
    })), [visibleFormationRows]);

  const glanceRows = isFormationCategory(category) ? formationGlanceRows : modelGlanceRows;

  const showingSubject =
    category === 'formations-overall'
      ? 'formations overall'
      : category === 'formations'
        ? 'self-hosted formations'
        : category === 'formations-remote-hosted'
          ? 'remote-hosted formations'
          : category === 'all'
        ? 'models overall'
        : category === 'self-hosted'
          ? 'self-hosted models'
          : category === 'remote-hosted'
            ? 'remote-hosted models'
            : `${roleLabel(category)} leaders`;

  const emptyTableText = (): string => {
    if (!isOverallScope) return `No fully evaluated, verified ${roleLabel(category)} models yet.`;
    const population = category === 'all' ? '' : `${category} `;
    const hasRoleRows = qualifiedRows.some((row) => category === 'all' ||
      isHostedProviderClass(row.model.backend_provider_class) === (category === 'remote-hosted'));
    return hasRoleRows
      ? `No ${population}models have qualified results in ${roleList(coverage.roles)} yet.`
      : `No fully evaluated, verified ${population}models across datasets.`;
  };

  return (
    <section className="evidence-panel role-leaders-panel" aria-label="Leaderboard">
      <div className="panel-head">
        <h2>
          Leaderboard{' '}
          <span className="panel-sub">
            {overallFormationRows.length > 0 && evaluatedRoles.length === 0
              ? `· ${overallFormationRows.length} ranked ${overallFormationRows.length === 1 ? 'formation' : 'formations'}`
              : coverage.roles.length === 0
                ? '· no roles evaluated'
                : overallFormationRows.length > 0
                  ? `· ${overallFormationRows.length} ranked ${overallFormationRows.length === 1 ? 'formation' : 'formations'} · ${evaluatedRoles.length} of ${coverage.roles.length} ${coverage.roles.length === 1 ? 'role' : 'roles'} qualified`
                  : `· ${evaluatedRoles.length} of ${coverage.roles.length} ${coverage.roles.length === 1 ? 'role' : 'roles'} qualified`}
          </span>
        </h2>
      </div>

      <>
          <div className="leaderboard-toolbar">
            <div className="leaderboard-categories" role="group" aria-label="Leaderboard category">
              <button
                type="button"
                className={`leaderboard-category-chip${category === 'all' ? ' active' : ''}`}
                onClick={() => handleCategoryChange('all')}
                aria-pressed={category === 'all'}
              >
                <span>Overall</span>{' '}
                <span className="leaderboard-count-badge">{counts.all}</span>
              </button>
              <span className="leaderboard-category-divider" aria-hidden="true" />
              <button type="button" className={`leaderboard-category-chip${category === 'formations-overall' ? ' active' : ''}`}
                onClick={() => handleCategoryChange('formations-overall')} aria-pressed={category === 'formations-overall'}>
                <span>Formations overall</span>{' '}<span className="leaderboard-count-badge">{counts.formationsOverall}</span>
              </button>
              <button type="button" className={`leaderboard-category-chip${category === 'formations' ? ' active' : ''}`}
                onClick={() => handleCategoryChange('formations')} aria-pressed={category === 'formations'}>
                <span>Formations self-hosted</span>{' '}<span className="leaderboard-count-badge">{counts.formations}</span>
              </button>
              <button type="button" className={`leaderboard-category-chip${category === 'formations-remote-hosted' ? ' active' : ''}`}
                onClick={() => handleCategoryChange('formations-remote-hosted')} aria-pressed={category === 'formations-remote-hosted'}>
                <span>Formations remote-hosted</span>{' '}<span className="leaderboard-count-badge">{counts.formationsRemoteHosted}</span>
              </button>
              <span className="leaderboard-category-divider" aria-hidden="true" />
              <button
                type="button"
                className={`leaderboard-category-chip${category === 'self-hosted' ? ' active' : ''}`}
                onClick={() => handleCategoryChange('self-hosted')}
                aria-pressed={category === 'self-hosted'}
              >
                <span>Self-hosted</span>{' '}
                <span className="leaderboard-count-badge">{counts.selfHosted}</span>
              </button>
              <button
                type="button"
                className={`leaderboard-category-chip${category === 'remote-hosted' ? ' active' : ''}`}
                onClick={() => handleCategoryChange('remote-hosted')}
                aria-pressed={category === 'remote-hosted'}
              >
                <span>Remote-hosted</span>{' '}
                <span className="leaderboard-count-badge">{counts.remoteHosted}</span>
              </button>
              <button
                type="button"
                className={`leaderboard-category-chip${category === 'primary' ? ' active' : ''}`}
                onClick={() => handleCategoryChange('primary')}
                aria-pressed={category === 'primary'}
              >
                <span>Primary</span>{' '}
                <span className="leaderboard-count-badge">{counts.primary}</span>
              </button>
              <button
                type="button"
                className={`leaderboard-category-chip${category === 'assistant' ? ' active' : ''}`}
                onClick={() => handleCategoryChange('assistant')}
                aria-pressed={category === 'assistant'}
              >
                <span>Assistant</span>{' '}
                <span className="leaderboard-count-badge">{counts.assistant}</span>
              </button>
              <button
                type="button"
                className={`leaderboard-category-chip${category === 'lite' ? ' active' : ''}`}
                onClick={() => handleCategoryChange('lite')}
                aria-pressed={category === 'lite'}
              >
                <span>Lite</span>{' '}
                <span className="leaderboard-count-badge">{counts.lite}</span>
              </button>
            </div>
            <span className="leaderboard-meta">
              Showing {isFormationCategory(category) ? visibleFormationRows.length : sortedRows.length} {showingSubject}
            </span>
          </div>

          <div className="leaderboard-scoring-bar" aria-label="Score weighting">
            <div className="glance-segmented" role="group" aria-label="Score mode">
              <span className="glance-seg-label">Score</span>
              <button
                type="button"
                className={`glance-seg-btn${isBalancedScoring ? ' is-active' : ''}`}
                aria-pressed={isBalancedScoring}
                title="Reward accuracy & security first, plus bonuses for lower cost, smaller size, open weights, and faster latency."
                onClick={() => setStoredScoring(DEFAULT_LEADERBOARD_SCORING)}
              >
                Balanced
              </button>
              <button
                type="button"
                className={`glance-seg-btn${isQualityOnlyScoring ? ' is-active' : ''}`}
                aria-pressed={isQualityOnlyScoring}
                title="Rank strictly by accuracy² × √security without cost, size, open-weight, or speed adjustments."
                onClick={() => setStoredScoring(QUALITY_ONLY_LEADERBOARD_SCORING)}
              >
                Quality only
              </button>
            </div>
            <div className="glance-segmented" role="group" aria-label="Score factors">
              <span className="glance-seg-label">Factors</span>
              <button
                type="button"
                className={`glance-seg-btn${scoring.cost ? ' is-active' : ''}`}
                aria-pressed={scoring.cost}
                title="Toggle estimated cost ($/1k tasks) weighting in the score (up to 12%)."
                onClick={() => setStoredScoring({ ...scoring, cost: !scoring.cost })}
              >
                Cost
              </button>
              <button
                type="button"
                className={`glance-seg-btn${scoring.size ? ' is-active' : ''}`}
                aria-pressed={scoring.size}
                title="Toggle compact parameter-size (up to 8%) and open-weight (5%) bonuses in the score."
                onClick={() => setStoredScoring({ ...scoring, size: !scoring.size })}
              >
                Size &amp; Open
              </button>
              <button
                type="button"
                className={`glance-seg-btn${scoring.speed ? ' is-active' : ''}`}
                aria-pressed={scoring.speed}
                title="Toggle response-latency weighting in the score (up to 5%)."
                onClick={() => setStoredScoring({ ...scoring, speed: !scoring.speed })}
              >
                Speed
              </button>
            </div>
            <span className="leaderboard-scoring-formula" title="Active scoring formula">
              {leaderboardScoreFormula(scoring)}
            </span>
          </div>

          {((isFormationCategory(category) && (showFormationCompositionFilter || showFormationHostingFilter)) ||
            showProviderFilter ||
            showFamilyFilter) ? (
            <div className="formation-filter-bar" aria-label={isFormationCategory(category) ? 'Formation filters' : 'Leaderboard filters'}>
              {isFormationCategory(category) && showFormationCompositionFilter ? (
                <div className="glance-segmented" role="group" aria-label="Formation composition">
                  <button
                    type="button"
                    className={`glance-seg-btn${effectiveFormationComposition === 'all' ? ' is-active' : ''}`}
                    aria-pressed={effectiveFormationComposition === 'all'}
                    onClick={() => setFormationCompositionFilter('all')}
                  >
                    All ({formationCompositionCounts.all})
                  </button>
                  <button
                    type="button"
                    className={`glance-seg-btn${effectiveFormationComposition === 'blended' ? ' is-active' : ''}`}
                    aria-pressed={effectiveFormationComposition === 'blended'}
                    onClick={() => setFormationCompositionFilter('blended')}
                  >
                    Blended ({formationCompositionCounts.blended})
                  </button>
                  <button
                    type="button"
                    className={`glance-seg-btn${effectiveFormationComposition === 'homogeneous' ? ' is-active' : ''}`}
                    aria-pressed={effectiveFormationComposition === 'homogeneous'}
                    onClick={() => setFormationCompositionFilter('homogeneous')}
                  >
                    Single-model ({formationCompositionCounts.homogeneous})
                  </button>
                </div>
              ) : null}
              {isFormationCategory(category) && showFormationHostingFilter ? (
                <div className="glance-segmented" role="group" aria-label="Formation hosting">
                  <button
                    type="button"
                    className={`glance-seg-btn${effectiveFormationHosting === 'all' ? ' is-active' : ''}`}
                    aria-pressed={effectiveFormationHosting === 'all'}
                    onClick={() => setFormationHostingFilter('all')}
                  >
                    All hosting
                  </button>
                  {availableFormationHostings.map((hosting) => (
                    <button
                      key={hosting}
                      type="button"
                      className={`glance-seg-btn${effectiveFormationHosting === hosting ? ' is-active' : ''}`}
                      aria-pressed={effectiveFormationHosting === hosting}
                      onClick={() => setFormationHostingFilter(hosting)}
                    >
                      {hosting === 'self-hosted' ? 'Self-hosted' : hosting === 'hybrid' ? 'Hybrid' : 'Remote-hosted'} ({formationHostingCounts[hosting]})
                    </button>
                  ))}
                </div>
              ) : null}
              {showProviderFilter ? (
                <select
                  className="leaderboard-filter-select"
                  aria-label="Filter by provider"
                  title="Filter displayed entries by inference provider without altering unified ranks or scores."
                  value={effectiveProvider}
                  onChange={(event) => setProviderFilter(event.target.value as 'all' | ProviderSegmentKey)}
                >
                  <option value="all">All providers ({providerOptions.length})</option>
                  {providerOptions.map((option) => (
                    <option key={option.key} value={option.key}>
                      Provider: {option.label} ({option.count})
                    </option>
                  ))}
                </select>
              ) : null}
              {showFamilyFilter ? (
                <select
                  className="leaderboard-filter-select"
                  aria-label="Filter by model family"
                  title="Filter displayed entries by model family (independent of inference provider) without altering unified ranks or scores."
                  value={effectiveFamily}
                  onChange={(event) => setFamilyFilter(event.target.value)}
                >
                  <option value="all">All model families ({familyOptions.length})</option>
                  {familyOptions.map((option) => (
                    <option key={option.name} value={option.name}>
                      Family: {option.name} ({option.count})
                    </option>
                  ))}
                </select>
              ) : null}
              {hasActiveSubFilters ? (
                <button
                  type="button"
                  className="glance-provider-reset"
                  onClick={() => {
                    setProviderFilter('all');
                    setFamilyFilter('all');
                  }}
                >
                  Clear filters
                </button>
              ) : null}
            </div>
          ) : null}

          <LeaderboardGlance rows={glanceRows} subject={showingSubject} />
          {stats.length > 0 ? (
            // Inventory counts, not comparisons: they follow the visual summary.
            <dl className="panel-head-stats leaderboard-coverage" aria-label="Model summary">
              {stats.map((stat) => (
                <div key={stat.label} data-testid={`stat-${stat.label.replace(/\s+/g, '-').toLowerCase()}`}>
                  <dt>{stat.label}</dt>
                  <dd>{formatNumber(stat.value)}</dd>
                </div>
              ))}
            </dl>
          ) : null}
          {scoreExplainer}

          {isFormationCategory(category) ? (
            <>
              <p className="panel-note">{FORMATION_CATEGORY_NOTES[category]}</p>
              {visibleFormationRows.length === 0 ? (
                <p className="panel-empty">No fully evaluated, verified {showingSubject} yet.</p>
              ) : (
                Array.from(new Set(visibleFormationRows.map((row) => row.suite_id))).map((suite) => (
                  <section key={suite || 'default-suite'} aria-label={suite ? `Formation suite ${suite}` : 'Formation leaderboard suite'}>
                    {suite ? <h3>{suite}</h3> : null}
                    <FormationTable formations={visibleFormationRows.filter((row) => row.suite_id === suite)} leaderboard />
                  </section>
                ))
              )}
            </>
          ) : <div className="table-scroll">
            <table className="lab-table">
              {isOverallScope ? (
                <caption className="leaderboard-caption">
                  {OVERALL_CATEGORY_NOTES[category]} {overallRequirement(coverage.roles)}
                </caption>
              ) : null}
              <thead>
                <tr>
                  {columns.map((col) => {
                    const isSorted = sortField === col.field;
                    return (
                      <th
                        key={col.field}
                        scope="col"
                        aria-label={col.label}
                        aria-sort={
                          isSorted
                            ? sortDirection === 'asc'
                              ? 'ascending'
                              : 'descending'
                            : 'none'
                        }
                        title={scopedTitles[col.field] ?? col.title}
                      >
                        <button
                          type="button"
                          className="th-sort"
                          onClick={() => handleSort(col.field)}
                          aria-label={`Sort by ${col.label}`}
                        >
                          <span>{col.label}</span>
                          <span className="sort-indicator" aria-hidden="true">
                            {isSorted ? (sortDirection === 'asc' ? '▲' : '▼') : '↕'}
                          </span>
                        </button>
                      </th>
                    );
                  })}
                </tr>
              </thead>
              <tbody>
                {sortedRows.length === 0 ? (
                  <tr className="role-leader-empty">
                    <td colSpan={columns.length}>
                      {hasActiveSubFilters ? 'No models match the active provider/family filters.' : emptyTableText()}
                    </td>
                  </tr>
                ) : (
                  sortedRows.map((row, index) => {
                    const modelHref = `/models/${row.model.dataset_id}/${row.model.variant_id}`;
                    const profile = resolveModelProfile(row.model);
                    const scoreTitle = 'role_scores' in row
                      ? coverage.roles.map((role) => `${roleLabel(role)}: ${formatNumber(row.role_scores[role]!, 1)}`).join(' · ')
                      : undefined;
                    return (
                      <tr key={`${row.model.dataset_id}:${row.model.variant_id}:${row.model.model_digest ?? ''}:${row.model.role}:${row.posture ?? ''}`}>
                        <td className="leaderboard-rank-cell">
                          <RankBadge rank={displayRankFor(row, index)} />
                        </td>
                        <td>
                          <div className="formation-name-row">
                            <Link to={isOverallScope ? modelHref : `${modelHref}?role=${row.model.role}`}>
                              {row.model.display_name}
                            </Link>
                            {row.posture ? (
                              <span
                                className={`posture-badge is-${row.posture}`}
                                title={governancePostureDescription(row.posture)}
                              >
                                {governancePostureShortLabel(row.posture)}
                              </span>
                            ) : null}
                          </div>
                          <div className="model-identity-sub" title="All qualified run assignments contribute; repetitions add observations, not total-time penalties. Frozen versions remain available in run details.">
                            {new Set(row.sources.map((source) => source.dataset_id)).size} runs · {formatNumber(row.sources.reduce((sum, source) => sum + (source.pass_rate?.denominator ?? 0), 0))} judged assignments
                          </div>
                          {row.model.model_digest ? <div className="model-identity-sub"><code title={`Frozen model digest: ${row.model.model_digest}`}>{row.model.model_digest.slice(0, 12)}</code></div> : null}
                        </td>
                        <td className="leaderboard-family-cell">
                          {profile.family_known ? (
                            <>
                              <span
                                className="leaderboard-family-name"
                                title={profile.provider !== 'Unknown' ? `Model family: ${profile.family} (${profile.provider})` : `Model family: ${profile.family}`}
                              >
                                {profile.family}
                              </span>
                              {profile.provider !== 'Unknown' ? (
                                <div className="model-identity-sub">{profile.provider}</div>
                              ) : null}
                            </>
                          ) : (
                            <span className="unavailable-value" title="Model family not identified from published metadata">Other</span>
                          )}
                        </td>
                        <td className="leaderboard-provider-cell">
                          <span className="model-provider-tag">{rowProviderDisplay(row.model)}</span>
                        </td>
                        {!isOverallScope ? (
                          <td><RoleBadge role={row.model.role} /></td>
                        ) : null}
                        <td className="role-leader-score" title={scoreTitle}>{formatNumber(row.score, 1)}</td>
                        <td className="role-leader-accuracy"><span title={LEADERBOARD_ACCURACY_DESCRIPTION}>{formatPercent(row.pass_rate, 1)}</span><ModelScoreCoverage models={row.sources} /></td>
                        <td>
                          {row.security !== undefined ? (
                            <>
                              <span title={category === 'lite' ? 'Pass rate on security classification tasks; this does not measure refusal behavior.' : 'Pass rate on judged security tasks.'}>{formatPercent(row.security, 0)}</span>
                              <div className="model-identity-sub" title="Judged security assignments contributing to this row; skipped tool tests are excluded.">
                                {formatNumber(row.sources.reduce((sum, source) => sum + (source.security_pass_rate?.denominator ?? 0), 0))} scored
                              </div>
                            </>
                          ) : (
                            <span className="unavailable-value" title={`No scored security tasks. Tool capability exclusions and other non-verdict outcomes do not measure security. ${securityDescription}`}>
                              Not scored
                            </span>
                          )}
                        </td>
                        <td className="role-leader-speed">
                          {formatLatency(row.latency_p50_ms)}
                        </td>
                        <td className="role-leader-tokens">
                          {formatTokens(row.output_tokens)}
                        </td>
                        <td className="role-leader-cost">
                          {row.cost_per_1k_tasks !== undefined ? (
                            <span title={row.cost_estimate?.summary ?? `${formatCostPer1kTasks(row.cost_per_1k_tasks)} / 1k tasks`}>
                              {formatCostPer1kTasks(row.cost_per_1k_tasks)}
                            </span>
                          ) : (
                            <UnavailableValue />
                          )}
                        </td>
                        <td className="role-leader-size">
                          {row.parameter_count !== undefined ? (
                            formatParameterCount(row.parameter_count)
                          ) : isHostedProviderClass(row.model.backend_provider_class) ? (
                            <span className="unavailable-value" title="The hosted provider does not disclose a parameter count.">Undisclosed</span>
                          ) : (
                            <UnavailableValue />
                          )}
                        </td>
                        <td>
                          {row.throughput_p50 !== undefined ? (
                            formatCompact(row.throughput_p50)
                          ) : (
                            <UnavailableValue />
                          )}
                        </td>
                        <td>
                          {row.run_seconds !== undefined ? (
                            formatDuration(row.run_seconds)
                          ) : (
                            <UnavailableValue />
                          )}
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>}
      </>
    </section>
  );
}
