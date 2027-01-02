// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import {
  TERMINAL_STATUSES,
  type ConfidenceInterval,
  type EscalationReason,
  type EvaluationSummary,
  type FormationEscalationSummary,
  type FormationSummary,
  type GovernancePosture,
  type MetricValue,
  type ModelRole,
  type ModelSummary,
  type TerminalStatus,
} from '../contract/types';
import { isOpenWeightModel, resolveModelProfile } from '../content/framework-catalog';
import {
  estimateFormationCost,
  hostingSegmentOf,
  providerSegmentKey,
  providerSegmentLabel,
  type FormationCostEstimate,
  type FormationHosting,
  type FormationSlotCostInput,
  type HostingSegment,
  type ProviderSegmentKey,
} from '../content/model-cost';
import { formatProviderClassLabel, isHostedProviderClass } from '../content/provider';
import { MODEL_ROLE_WIRE_ORDER } from '../content/roles';
import {
  compareOptionalParameterCount,
  DEFAULT_LEADERBOARD_SCORING,
  evaluationPostureKey,
  leaderboardAccuracy,
  leaderboardCoverage,
  leaderboardEvidence,
  leaderboardScores,
  modelRunSeconds,
  modelSummaryGroups,
  parameterSizeScore,
  sumRunDurations,
  type LeaderboardCoverage,
  type LeaderboardPopulation,
  type LeaderboardScoringOptions,
} from './derived';

export const FORMATION_COMPOSITIONS = ['homogeneous', 'blended'] as const;
export type FormationComposition = (typeof FORMATION_COMPOSITIONS)[number];

export type FormationOrigin = 'system_run' | 'model_run';

export interface FormationMember {
  role: ModelRole;
  variant_id: string;
  display_name: string;
  dataset_id?: string;
  served_model_tag?: string;
  backend_provider_class?: string;
  model_family?: string;
  model_family_group?: string;
  model_family_key?: string;
  hosting: HostingSegment;
  provider_segment?: ProviderSegmentKey;
  parameter_count?: number;
  artifact_size_bytes?: number;
  pass_rate?: ConfidenceInterval;
  security_pass_rate?: ConfidenceInterval;
  latency_p50_ms?: number;
  output_tokens?: number;
  input_tokens?: number;
}

export interface FormationSource {
  run: EvaluationSummary;
  summary: FormationSummary;
}

export interface FormationGroup {
  key: string;
  suite_id: string;
  display_name: string;
  origin: FormationOrigin;
  composition: FormationComposition;
  /** Recorded governance posture of contributing runs, when published (schema 1.19.0). */
  posture?: GovernancePosture;
  summary: FormationSummary;
  sources: FormationSource[];
  /** Contributing standalone per-role summaries for model_run homogeneous formations. */
  model_sources?: ModelSummary[];
}

export interface FormationFilter {
  composition?: FormationComposition | 'all';
  hosting?: FormationHosting | 'all';
  provider?: ProviderSegmentKey | 'all';
  family?: string | 'all';
}

/** A formation is homogeneous when all three roles bind the same model variant;
 *  otherwise it is a blended (multi-model / multi-provider) formation. */
export function formationComposition(mapping: Record<ModelRole, string>): FormationComposition {
  return new Set(MODEL_ROLE_WIRE_ORDER.map((role) => mapping[role])).size === 1 ? 'homogeneous' : 'blended';
}

/** Classify formation hosting across all three role slots: all-local (self-hosted),
 *  local + hosted mix (hybrid), or all-hosted (remote-hosted). */
export function formationHosting(
  mapping: Record<ModelRole, string>,
  isHostedSlot: (role: ModelRole, variantId: string) => boolean,
): FormationHosting {
  const hostedCount = MODEL_ROLE_WIRE_ORDER.filter((role) => isHostedSlot(role, mapping[role])).length;
  if (hostedCount === 0) return 'self-hosted';
  if (hostedCount === MODEL_ROLE_WIRE_ORDER.length) return 'remote-hosted';
  return 'hybrid';
}

export function formationProviders(members: Record<ModelRole, FormationMember>): ProviderSegmentKey[] {
  const unique = new Set<ProviderSegmentKey>();
  for (const role of MODEL_ROLE_WIRE_ORDER) {
    const seg = members[role].provider_segment;
    if (seg) unique.add(seg);
  }
  return Array.from(unique).sort((a, b) => {
    if (a === 'local' && b !== 'local') return -1;
    if (b === 'local' && a !== 'local') return 1;
    return a.localeCompare(b);
  });
}

export function formationProviderSegment(
  providers: ProviderSegmentKey[],
  hosting: FormationHosting = 'self-hosted',
): ProviderSegmentKey {
  if (providers.length === 1) return providers[0]!;
  if (providers.length > 1) return 'multi';
  return hosting === 'self-hosted' ? 'local' : 'multi';
}

export function formationHostingLabel(hosting: FormationHosting, providers: ProviderSegmentKey[]): string {
  if (hosting === 'self-hosted') return 'Self-hosted';
  if (hosting === 'hybrid') {
    if (providers.length > 1) {
      return `Hybrid (${providers.map(providerSegmentLabel).join(' + ')})`;
    }
    return 'Hybrid';
  }
  if (providers.length > 1) {
    return `Multi-provider (${providers.map(providerSegmentLabel).join(' + ')})`;
  }
  if (providers.length === 1 && providers[0] !== 'local' && providers[0] !== 'multi') {
    return formatProviderClassLabel(providers[0]);
  }
  return 'Remote-hosted';
}

export function formationCompositionLabel(composition: FormationComposition): string {
  return composition === 'homogeneous' ? 'Single-model' : 'Blended';
}

/** Suites, frozen stack definitions, and governance postures stay separate, including project overrides. */
export function formationGroups(runs: EvaluationSummary[]): FormationGroup[] {
  const groups = new Map<string, FormationSource[]>();
  for (const run of runs) {
    if (run.native_result || run.evaluation_unit !== 'system') continue;
    const posture = evaluationPostureKey(run);
    for (const summary of run.formations ?? []) {
      const key = JSON.stringify([run.suite_id, summary.stack_id, summary.stack_digest, posture ?? '']);
      const sources = groups.get(key) ?? [];
      sources.push({ run, summary });
      groups.set(key, sources);
    }
  }
  return Array.from(groups, ([key, sources]) => {
    sources.sort((a, b) => b.run.observed_at.localeCompare(a.run.observed_at));
    const first = sources[0]!;
    const composition = formationComposition(first.summary.model_role_mapping);
    const posture = evaluationPostureKey(first.run);
    if (sources.length === 1) {
      return {
        key,
        suite_id: first.run.suite_id,
        display_name: first.summary.stack_id,
        origin: 'system_run',
        composition,
        posture,
        sources,
        summary: first.summary,
      };
    }
    const pooledRate = (field: 'pass_rate' | 'security_pass_rate'): ConfidenceInterval | undefined => {
      const rates = sources.map(({ summary }) => summary[field]);
      // A missing contributor must not inherit a different run's security evidence.
      if (rates.some((rate) => !rate)) return undefined;
      const denominator = rates.reduce((sum, rate) => sum + rate!.denominator, 0);
      if (denominator === 0) return undefined;
      const estimate = rates.reduce((sum, rate) => sum + rate!.estimate * rate!.denominator, 0) / denominator;
      return { estimate, lower: estimate, upper: estimate, denominator };
    };
    const metric = (field: 'latency_p50_ms' | 'output_tokens' | 'output_throughput_p50') => {
      let weighted = 0;
      let count = 0;
      for (const { summary } of sources) {
        const value = summary[field].value;
        if (value === undefined) return { unavailable_reason: 'incomplete_contributor_evidence' };
        const weight = summary.pass_rate?.denominator ?? 0;
        weighted += value * weight;
        count += weight;
      }
      return count > 0 ? { value: weighted / count } : { unavailable_reason: 'source_unavailable' };
    };
    const stableSpecification = (field: 'parameter_count' | 'artifact_size_bytes') =>
      sources.every(({ summary }) => summary[field] === first.summary[field]) ? first.summary[field] : undefined;
    const pooledEscalations = (): FormationEscalationSummary | undefined => {
      const items = sources.map(({ summary }) => summary.escalations);
      if (items.some((item) => !item)) return undefined;
      let escalated = 0;
      let eligible = 0;
      let escalationPass = 0;
      let assistantOnly = 0;
      let directPrimary = 0;
      const byReason: Partial<Record<EscalationReason, number>> = {};
      for (const item of items) {
        escalated += item!.escalated_count;
        eligible += item!.eligible_count;
        escalationPass += item!.escalation_pass_count;
        assistantOnly += item!.assistant_only_count;
        directPrimary += item!.direct_primary_count;
        if (item!.by_reason) {
          for (const [reason, count] of Object.entries(item!.by_reason) as Array<[EscalationReason, number]>) {
            if (count > 0) byReason[reason] = (byReason[reason] ?? 0) + count;
          }
        }
      }
      if (eligible === 0) return undefined;
      return {
        escalated_count: escalated,
        eligible_count: eligible,
        escalation_rate: escalated / eligible,
        escalation_pass_count: escalationPass,
        assistant_only_count: assistantOnly,
        direct_primary_count: directPrimary,
        ...(Object.keys(byReason).length > 0 ? { by_reason: byReason } : {}),
      };
    };
    return {
      key,
      suite_id: first.run.suite_id,
      display_name: first.summary.stack_id,
      origin: 'system_run',
      composition,
      posture,
      sources,
      summary: {
        ...first.summary,
        assignment_total: sources.reduce((sum, { summary }) => sum + summary.assignment_total, 0),
        terminal_outcomes: Object.fromEntries(TERMINAL_STATUSES.map((status) => [status,
          sources.reduce((sum, { summary }) => sum + summary.terminal_outcomes[status], 0),
        ])) as Record<TerminalStatus, number>,
        pass_rate: pooledRate('pass_rate'),
        security_pass_rate: pooledRate('security_pass_rate'),
        escalations: pooledEscalations(),
        latency_p50_ms: metric('latency_p50_ms'),
        output_tokens: metric('output_tokens'),
        output_throughput_p50: metric('output_throughput_p50'),
        parameter_count: stableSpecification('parameter_count'),
        artifact_size_bytes: stableSpecification('artifact_size_bytes'),
        run_seconds: sources.every(({ summary }) => summary.run_seconds !== undefined)
          ? sources.reduce((sum, { summary }) => sum + summary.run_seconds!, 0) : undefined,
      },
    };
  });
}

function isVerifiedCompletedRun(run: EvaluationSummary): boolean {
  return run.lifecycle_state === 'completed' &&
    run.verifier_state === 'passed' &&
    run.quality_state === 'exploratory_verified';
}

/** Complete, verified evidence for a formation leaderboard row. */
function hasFormationEvidence({ run, summary }: FormationSource): boolean {
  return isVerifiedCompletedRun(run) &&
    summary.assignment_total > 0 &&
    TERMINAL_STATUSES.reduce((sum, status) => sum + summary.terminal_outcomes[status], 0) === summary.assignment_total &&
    (summary.pass_rate?.denominator ?? 0) > 0 &&
    (summary.latency_p50_ms.value ?? 0) > 0 && (summary.output_tokens.value ?? 0) > 0;
}

export function qualifiedFormationRuns(runs: EvaluationSummary[]): EvaluationSummary[] {
  return runs.filter((run) => run.evaluation_unit === 'system' && !run.native_result && run.formations?.some((summary) => hasFormationEvidence({ run, summary })));
}

function positive(value: number | undefined): number | undefined {
  return value !== undefined && Number.isFinite(value) && value > 0 ? value : undefined;
}

function modelTerminalOutcomes(model: ModelSummary): Record<TerminalStatus, number> {
  if (model.terminal_outcomes) {
    return Object.fromEntries(
      TERMINAL_STATUSES.map((status) => [status, model.terminal_outcomes?.[status] ?? 0]),
    ) as Record<TerminalStatus, number>;
  }
  const denominator = model.pass_rate?.denominator ?? 0;
  const completed = Math.round((model.pass_rate?.estimate ?? 0) * denominator);
  const outcomes = Object.fromEntries(TERMINAL_STATUSES.map((status) => [status, 0])) as Record<TerminalStatus, number>;
  outcomes.completed = completed;
  outcomes.model_failed = Math.max(0, denominator - completed);
  return outcomes;
}

/** Derive homogeneous formations (Primary = Assistant = Lite = variant) from standalone
 *  verified model_role runs that cover every role in their suite. Metrics pool across all
 *  assignments identically to system-lane FormationSummary records so homogeneous and
 *  blended formations are scored on the exact same formula and scale. */
export function homogeneousFormationGroups(
  models: ModelSummary[],
  evaluations: EvaluationSummary[],
  coverage: LeaderboardCoverage,
  maxArtifactGiB = 0,
): FormationGroup[] {
  if (models.length === 0) return [];

  const runByDataset = new Map<string, EvaluationSummary>();
  const rejectedDatasets = new Set<string>();
  const systemDatasets = new Set<string>();
  for (const run of evaluations) {
    if (run.evaluation_unit === 'system') {
      systemDatasets.add(run.dataset_id);
      continue;
    }
    if (run.native_result || !isVerifiedCompletedRun(run)) {
      rejectedDatasets.add(run.dataset_id);
      continue;
    }
    runByDataset.set(run.dataset_id, run);
  }

  const evidence = leaderboardEvidence(models, evaluations).filter((model) =>
    !systemDatasets.has(model.dataset_id) &&
    !rejectedDatasets.has(model.dataset_id) &&
    (!(maxArtifactGiB > 0) ||
      (model.artifact_size_bytes !== undefined && model.artifact_size_bytes <= maxArtifactGiB * 1024 ** 3)),
  );
  if (evidence.length === 0) return [];

  const bySuitePostureMap = new Map<string, { suiteId: string; posture?: GovernancePosture; models: ModelSummary[] }>();
  for (const model of evidence) {
    const run = runByDataset.get(model.dataset_id);
    const suiteId = run?.suite_id ?? '';
    const posture = evaluationPostureKey(run);
    const bucketKey = JSON.stringify([suiteId, posture ?? '']);
    const bucket = bySuitePostureMap.get(bucketKey) ?? { suiteId, posture, models: [] };
    bucket.models.push(model);
    bySuitePostureMap.set(bucketKey, bucket);
  }

  const singleSuite = new Set(Array.from(bySuitePostureMap.values(), (b) => b.suiteId)).size === 1;
  const groups: FormationGroup[] = [];

  for (const { suiteId, posture, models: suiteModels } of bySuitePostureMap.values()) {
    const requiredRoles = singleSuite && coverage.roles.length > 0
      ? coverage.roles
      : MODEL_ROLE_WIRE_ORDER.filter((role) => suiteModels.some((model) => model.role === role));
    if (requiredRoles.length === 0) continue;

    const byVariant = new Map<string, ModelSummary[]>();
    for (const model of suiteModels) {
      const bucket = byVariant.get(model.variant_id) ?? [];
      bucket.push(model);
      byVariant.set(model.variant_id, bucket);
    }

    for (const [variantId, variantModels] of byVariant.entries()) {
      const roleGroups = modelSummaryGroups(variantModels);
      const byRole = new Map<ModelRole, { model: ModelSummary; sources: ModelSummary[] }>();
      for (const entry of roleGroups) {
        byRole.set(entry.model.role, entry);
      }
      if (requiredRoles.some((role) => !byRole.has(role))) continue;

      const sortedContributors = [...variantModels].sort(
        (a, b) => b.observed_at.localeCompare(a.observed_at) || a.dataset_id.localeCompare(b.dataset_id),
      );
      const latest = sortedContributors[0]!;
      const roleEntries = requiredRoles.map((role) => byRole.get(role)!);

      const passDenominator = roleEntries.reduce((sum, { model }) => sum + (model.pass_rate?.denominator ?? 0), 0);
      if (passDenominator <= 0) continue;
      const passEstimate = roleEntries.reduce(
        (sum, { model }) => sum + (model.pass_rate?.estimate ?? 0) * (model.pass_rate?.denominator ?? 0),
        0,
      ) / passDenominator;

      const securityRoles = roleEntries.filter(({ model }) => model.security_pass_rate && model.security_pass_rate.denominator > 0);
      const securityDenominator = securityRoles.reduce((sum, { model }) => sum + model.security_pass_rate!.denominator, 0);
      const securityPassRate: ConfidenceInterval | undefined = securityDenominator > 0
        ? (() => {
          const estimate = securityRoles.reduce(
            (sum, { model }) => sum + model.security_pass_rate!.estimate * model.security_pass_rate!.denominator,
            0,
          ) / securityDenominator;
          return { estimate, lower: estimate, upper: estimate, denominator: securityDenominator };
        })()
        : undefined;

      const weightedMetric = (
        field: 'latency_p50_ms' | 'output_tokens' | 'output_throughput_p50',
      ): MetricValue<number> => {
        let weighted = 0;
        let count = 0;
        for (const { model } of roleEntries) {
          const value = model[field]?.value;
          if (value === undefined) return { unavailable_reason: 'incomplete_contributor_evidence' };
          const weight = model.pass_rate?.denominator ?? 0;
          weighted += value * weight;
          count += weight;
        }
        return count > 0 ? { value: weighted / count } : { unavailable_reason: 'source_unavailable' };
      };

      const latencyMetric = weightedMetric('latency_p50_ms');
      const tokensMetric = weightedMetric('output_tokens');
      if (positive(latencyMetric.value) === undefined || positive(tokensMetric.value) === undefined) continue;

      const terminalOutcomes = Object.fromEntries(TERMINAL_STATUSES.map((status) => [status, 0])) as Record<TerminalStatus, number>;
      for (const contributor of sortedContributors) {
        const contribOutcomes = modelTerminalOutcomes(contributor);
        for (const status of TERMINAL_STATUSES) {
          terminalOutcomes[status] += contribOutcomes[status];
        }
      }
      const assignmentTotal = TERMINAL_STATUSES.reduce((sum, status) => sum + terminalOutcomes[status], 0);
      if (assignmentTotal <= 0) continue;

      const stablePositive = (field: 'parameter_count' | 'artifact_size_bytes'): number | undefined => {
        const firstVal = positive(latest[field]);
        if (firstVal === undefined) return undefined;
        return sortedContributors.every((contributor) => positive(contributor[field]) === firstVal) ? firstVal : undefined;
      };

      const commonDigest = latest.model_digest && sortedContributors.every((contributor) => contributor.model_digest === latest.model_digest)
        ? latest.model_digest
        : '';

      const runDurations: Record<string, number | undefined> = {};
      for (const contributor of sortedContributors) {
        if (!(contributor.dataset_id in runDurations)) {
          runDurations[contributor.dataset_id] = modelRunSeconds(contributor, evaluations);
        }
      }

      const summary: FormationSummary = {
        stack_id: variantId,
        stack_digest: commonDigest,
        model_role_mapping: { primary: variantId, assistant: variantId, lite: variantId },
        assignment_total: assignmentTotal,
        terminal_outcomes: terminalOutcomes,
        pass_rate: { estimate: passEstimate, lower: passEstimate, upper: passEstimate, denominator: passDenominator },
        security_pass_rate: securityPassRate,
        latency_p50_ms: latencyMetric,
        output_tokens: tokensMetric,
        output_throughput_p50: weightedMetric('output_throughput_p50'),
        run_seconds: sumRunDurations(runDurations),
        parameter_count: stablePositive('parameter_count'),
        artifact_size_bytes: stablePositive('artifact_size_bytes'),
      };

      const contributingDatasets = Array.from(new Set(sortedContributors.map((contributor) => contributor.dataset_id)));
      const sources: FormationSource[] = contributingDatasets
        .flatMap((datasetId) => {
          const run = runByDataset.get(datasetId);
          return run ? [{ run, summary }] : [];
        })
        .sort((a, b) => b.run.observed_at.localeCompare(a.run.observed_at));

      groups.push({
        key: JSON.stringify([suiteId, 'model_run', variantId, posture ?? '']),
        suite_id: suiteId,
        display_name: latest.display_name,
        origin: 'model_run',
        composition: 'homogeneous',
        posture,
        summary,
        sources,
        model_sources: sortedContributors,
      });
    }
  }

  return groups;
}

/** Reports whether a member variant of a run's dataset is served by a hosted provider. */
export type HostedMemberLookup = (datasetId: string, variantId: string) => boolean;

export interface FormationLeaderboardRow extends FormationGroup {
  rank: number;
  score: number;
  /** leaderboardAccuracy over the pooled summary: provider failures count as misses. */
  accuracy: number;
  /** Hosted member variants, sorted; empty for an all-local formation. */
  hosted_variants: string[];
  /** Hosting topology across all three role slots: self-hosted, hybrid, or remote-hosted. */
  hosting: FormationHosting;
  /** Distinct provider segments represented across the formation's role slots. */
  providers: ProviderSegmentKey[];
  /** Single provider segment when all slots share one provider, else 'multi'. */
  provider_segment: ProviderSegmentKey;
  /** Distinct known top-level model family groups across the formation's role slots. */
  model_families: string[];
  /** Specific model family when all slots share one family, else undefined. */
  model_family?: string;
  /** Shared top-level model family group across all slots, or 'Blended' when mixed. */
  model_family_group: string;
  /** Stable key for the formation's model family group. */
  model_family_key: string;
  /** Resolved per-role member definitions (Primary, Assistant, Lite). */
  members: Record<ModelRole, FormationMember>;
  /** Share of formation roles served by open-weight models in [0, 1]. */
  open_weight_share: number;
  /** Compact-size score in [0, 1] (from unique parameter_count, or weighted local-slot shares for hybrids). */
  size_score: number;
  /** Estimated USD per 1,000 tasks across the formation's role slots. */
  cost_per_1k_tasks?: number;
  /** Full breakdown of how cost_per_1k_tasks was derived. */
  cost_estimate?: FormationCostEstimate;
}

function resolveFormationMembers(
  group: FormationGroup,
  models: ModelSummary[],
  isHostedMember: HostedMemberLookup,
): {
  members: Record<ModelRole, FormationMember>;
  hostedVariants: string[];
  hosting: FormationHosting;
  providers: ProviderSegmentKey[];
  providerSegment: ProviderSegmentKey;
  modelFamilies: string[];
  modelFamily?: string;
  modelFamilyGroup: string;
  modelFamilyKey: string;
  openWeightShare: number;
  sizeScore: number;
  costEstimate?: FormationCostEstimate;
} {
  const datasetIds = new Set<string>([
    ...group.sources.map(({ run }) => run.dataset_id),
    ...(group.model_sources ?? []).map((model) => model.dataset_id),
  ]);
  const pool = group.model_sources && group.model_sources.length > 0 ? group.model_sources : models;

  const findSlotModels = (role: ModelRole, variantId: string): ModelSummary[] =>
    pool.filter((model) => datasetIds.has(model.dataset_id) && model.variant_id === variantId && model.role === role);

  const findIdentityFallback = (variantId: string): ModelSummary | undefined =>
    pool.find((model) => datasetIds.has(model.dataset_id) && model.variant_id === variantId) ??
    models.find((model) => model.variant_id === variantId);

  const memberMap = {} as Record<ModelRole, FormationMember>;
  const hostedSet = new Set<string>();
  const slotCostInputs: FormationSlotCostInput[] = [];
  let measuredSlotCount = 0;

  for (const role of MODEL_ROLE_WIRE_ORDER) {
    const variantId = group.summary.model_role_mapping[role];
    const matched = findSlotModels(role, variantId);
    const pooled = matched.length > 0 ? modelSummaryGroups(matched)[0]!.model : undefined;
    const identity = pooled ?? findIdentityFallback(variantId);

    const hostedViaLookup = Array.from(datasetIds).some((datasetId) => isHostedMember(datasetId, variantId));
    const providerClass = identity?.backend_provider_class;
    const isHosted = hostedViaLookup || isHostedProviderClass(providerClass);
    if (isHosted) hostedSet.add(variantId);

    const hosting: HostingSegment = isHosted ? 'remote-hosted' : hostingSegmentOf(providerClass);
    const providerSeg: ProviderSegmentKey | undefined = isHosted
      ? (isHostedProviderClass(providerClass) ? providerSegmentKey(providerClass) : undefined)
      : 'local';

    const profile = resolveModelProfile({
      variant_id: variantId,
      display_name: identity?.display_name ?? variantId,
      served_model_tag: identity?.served_model_tag,
      model_family: identity?.model_family,
      backend_provider_class: providerClass,
    });

    const member: FormationMember = {
      role,
      variant_id: variantId,
      display_name: identity?.display_name ?? variantId,
      dataset_id: pooled?.dataset_id ?? identity?.dataset_id,
      served_model_tag: identity?.served_model_tag,
      backend_provider_class: providerClass,
      model_family: profile.family_known ? profile.family : undefined,
      model_family_group: profile.family_known ? profile.family_group : undefined,
      model_family_key: profile.family_known ? profile.family_group_key : undefined,
      hosting,
      provider_segment: providerSeg,
      parameter_count: positive(identity?.parameter_count),
      artifact_size_bytes: positive(identity?.artifact_size_bytes),
      pass_rate: pooled?.pass_rate,
      security_pass_rate: pooled?.security_pass_rate,
      latency_p50_ms: positive(pooled?.latency_p50_ms?.value),
      output_tokens: positive(pooled?.output_tokens?.value),
      input_tokens: positive(pooled?.input_tokens?.value),
    };
    memberMap[role] = member;

    if (pooled && (member.latency_p50_ms !== undefined || member.output_tokens !== undefined)) {
      measuredSlotCount += 1;
      slotCostInputs.push({
        role,
        weight: member.pass_rate?.denominator ?? 1,
        input: {
          backendProviderClass: member.backend_provider_class,
          servedModelTag: member.served_model_tag,
          variantId: member.variant_id,
          displayName: member.display_name,
          latencyMs: member.latency_p50_ms,
          outputTokens: member.output_tokens,
          inputTokens: member.input_tokens,
          parameterCount: member.parameter_count,
          artifactSizeBytes: member.artifact_size_bytes,
        },
      });
    }
  }

  const hosting = formationHosting(
    group.summary.model_role_mapping,
    (role) => memberMap[role].hosting === 'remote-hosted',
  );
  const providers = formationProviders(memberMap);
  const providerSegment = formationProviderSegment(providers, hosting);

  const distinctFamilyGroups = Array.from(
    new Set(
      MODEL_ROLE_WIRE_ORDER.flatMap((role) =>
        memberMap[role].model_family_group ? [memberMap[role].model_family_group!] : [],
      ),
    ),
  ).sort((a, b) => a.localeCompare(b));
  const distinctSpecificFamilies = Array.from(
    new Set(
      MODEL_ROLE_WIRE_ORDER.flatMap((role) =>
        memberMap[role].model_family ? [memberMap[role].model_family!] : [],
      ),
    ),
  );
  const distinctFamilyKeys = Array.from(
    new Set(
      MODEL_ROLE_WIRE_ORDER.flatMap((role) =>
        memberMap[role].model_family_key ? [memberMap[role].model_family_key!] : [],
      ),
    ),
  );
  const modelFamily = distinctSpecificFamilies.length === 1
    ? distinctSpecificFamilies[0]
    : distinctFamilyGroups.length > 1
      ? distinctFamilyGroups.join(' + ')
      : undefined;
  const modelFamilyGroup = distinctFamilyGroups.length === 1
    ? distinctFamilyGroups[0]!
    : distinctFamilyGroups.length > 1
      ? 'Multi-family'
      : 'Other';
  const modelFamilyKey = distinctFamilyKeys.length === 1
    ? distinctFamilyKeys[0]!
    : distinctFamilyKeys.length > 1
      ? 'blended'
      : 'other';

  // For model_run homogeneous formations, every covered role is in slotCostInputs.
  // For system_run formations, use per-role pricing only when all 3 slots have dataset-matched
  // metrics; otherwise fall back to whole-stack local cost for all-local formations only.
  const canUsePerSlotCost = group.origin === 'model_run'
    ? measuredSlotCount > 0
    : measuredSlotCount === MODEL_ROLE_WIRE_ORDER.length;

  const costEstimate = canUsePerSlotCost
    ? estimateFormationCost(slotCostInputs)
    : hosting === 'self-hosted'
      ? estimateFormationCost([], {
        latencyMs: group.summary.latency_p50_ms.value,
        parameterCount: group.summary.parameter_count,
        artifactSizeBytes: group.summary.artifact_size_bytes,
      })
      : undefined;

  // Weighted open-weight share and compact-size credit across role slots:
  // - All-local formations use their unique stack parameter_count so weights count once.
  // - Hybrid formations earn proportional compact-size credit for their local open-weight slots.
  let openWeighted = 0;
  let sizeWeighted = 0;
  let slotWeightTotal = 0;
  for (const role of MODEL_ROLE_WIRE_ORDER) {
    const member = memberMap[role];
    const weight = positive(member.pass_rate?.denominator) ?? 1;
    const memberOpen = member.hosting === 'self-hosted' || isOpenWeightModel({
      variant_id: member.variant_id,
      display_name: member.display_name,
      served_model_tag: member.served_model_tag,
      // When hosting was identified via lookup without a published provider class, treat as hosted
      // so open-weight status is determined strictly from the model family rather than defaulting local.
      backend_provider_class: member.backend_provider_class ?? 'openrouter',
    });
    openWeighted += (memberOpen ? 1 : 0) * weight;
    sizeWeighted += parameterSizeScore(member.parameter_count) * weight;
    slotWeightTotal += weight;
  }
  const openWeightShare = slotWeightTotal > 0 ? openWeighted / slotWeightTotal : 0;
  const sizeScore = positive(group.summary.parameter_count) !== undefined
    ? parameterSizeScore(group.summary.parameter_count)
    : slotWeightTotal > 0
      ? sizeWeighted / slotWeightTotal
      : 0;

  return {
    members: memberMap,
    hostedVariants: Array.from(hostedSet).sort(),
    hosting,
    providers,
    providerSegment,
    modelFamilies: distinctFamilyGroups,
    modelFamily,
    modelFamilyGroup,
    modelFamilyKey,
    openWeightShare,
    sizeScore,
    costEstimate,
  };
}

function bySuite<T extends FormationGroup>(groups: T[]): T[][] {
  const suites = new Map<string, T[]>();
  for (const group of groups) {
    const suite = suites.get(group.suite_id) ?? [];
    suite.push(group);
    suites.set(group.suite_id, suite);
  }
  return Array.from(suites.values());
}

/** Every formation (system-lane blended and homogeneous, plus model-role homogeneous)
 *  with complete evidence, scored identically by the formation score formula within its
 *  suite and population. A formation counts as remote-hosted when any member is hosted. */
function scoredFormationRows(
  runs: EvaluationSummary[],
  isHostedMember: HostedMemberLookup,
  maxArtifactGiB: number,
  coverage: LeaderboardCoverage,
  population: LeaderboardPopulation,
  models: ModelSummary[] = [],
  scoring: LeaderboardScoringOptions = DEFAULT_LEADERBOARD_SCORING,
): FormationLeaderboardRow[] {
  const admittedRuns = runs.map((run) => ({
    ...run,
    formations: run.formations?.filter((summary) =>
      hasFormationEvidence({ run, summary }) && (!(maxArtifactGiB > 0) ||
        (summary.artifact_size_bytes !== undefined && summary.artifact_size_bytes <= maxArtifactGiB * 1024 ** 3)),
    ),
  }));
  const systemGroups = formationGroups(admittedRuns);
  const homogeneousGroups = homogeneousFormationGroups(models, runs, coverage, maxArtifactGiB);

  const enriched = [...systemGroups, ...homogeneousGroups]
    .map((group) => {
      const resolved = resolveFormationMembers(group, models, isHostedMember);
      return {
        ...group,
        hosted_variants: resolved.hostedVariants,
        hosting: resolved.hosting,
        providers: resolved.providers,
        provider_segment: resolved.providerSegment,
        model_families: resolved.modelFamilies,
        model_family: resolved.modelFamily,
        model_family_group: resolved.modelFamilyGroup,
        model_family_key: resolved.modelFamilyKey,
        members: resolved.members,
        open_weight_share: resolved.openWeightShare,
        size_score: resolved.sizeScore,
        cost_estimate: resolved.costEstimate,
        cost_per_1k_tasks: resolved.costEstimate?.usdPer1kTasks,
      };
    })
    .filter(({ hosted_variants }) => population === 'all' || (hosted_variants.length > 0) === (population === 'remote-hosted'));

  return bySuite(enriched).flatMap((suite) => {
    const measured = suite.map(({ summary, cost_per_1k_tasks, size_score, open_weight_share }) => ({
      accuracy: leaderboardAccuracy(summary.pass_rate!, summary.terminal_outcomes),
      security: summary.security_pass_rate?.estimate,
      latency: summary.latency_p50_ms.value!,
      tokens: summary.output_tokens.value!,
      parameters: summary.parameter_count,
      sizeScore: size_score,
      cost: cost_per_1k_tasks,
      openWeightShare: open_weight_share,
    }));
    const scores = leaderboardScores(measured, {
      securityApplies: coverage.formationSecuritySuites.includes(suite[0]!.suite_id),
      scoring,
    });
    return suite
      .map((group, index): FormationLeaderboardRow => ({
        ...group,
        rank: 0,
        accuracy: measured[index]!.accuracy,
        score: scores[index]!,
      }))
      .sort(
        (a, b) =>
          b.score - a.score ||
          b.accuracy - a.accuracy ||
          compareOptionalParameterCount(a.summary.parameter_count, b.summary.parameter_count) ||
          a.display_name.localeCompare(b.display_name) ||
          a.summary.stack_id.localeCompare(b.summary.stack_id),
      )
      .map((group, index) => ({ ...group, rank: index + 1 }));
  });
}

/** Narrow scored formation rows by composition, hosting, provider, and/or model family
 *  without changing their unified population scores or ranks. */
export function filterFormationRows(
  rows: FormationLeaderboardRow[],
  filter: FormationFilter,
): FormationLeaderboardRow[] {
  return rows.filter((row) => {
    if (filter.composition && filter.composition !== 'all' && row.composition !== filter.composition) return false;
    if (filter.hosting && filter.hosting !== 'all' && row.hosting !== filter.hosting) return false;
    if (filter.provider && filter.provider !== 'all') {
      if (filter.provider === 'multi') {
        if (row.provider_segment !== 'multi') return false;
      } else if (!row.providers.includes(filter.provider)) {
        return false;
      }
    }
    if (filter.family && filter.family !== 'all' && !row.model_families.includes(filter.family)) return false;
    return true;
  });
}

/** Overall: all-local, hybrid, and remote-hosted formations (both homogeneous and blended)
 *  side by side, scored with the active scoring weights. */
export function formationOverallRows(
  runs: EvaluationSummary[],
  isHostedMember: HostedMemberLookup,
  maxArtifactGiB = 0,
  coverage?: LeaderboardCoverage,
  models: ModelSummary[] = [],
  scoring: LeaderboardScoringOptions = DEFAULT_LEADERBOARD_SCORING,
): FormationLeaderboardRow[] {
  return scoredFormationRows(runs, isHostedMember, maxArtifactGiB, coverage ?? leaderboardCoverage(models, runs), 'all', models, scoring);
}

/** Self-hosted: all-local formations (both homogeneous and blended), normalized among themselves only. */
export function formationLeaderboardRows(
  runs: EvaluationSummary[],
  isHostedMember: HostedMemberLookup,
  maxArtifactGiB = 0,
  coverage?: LeaderboardCoverage,
  models: ModelSummary[] = [],
  scoring: LeaderboardScoringOptions = DEFAULT_LEADERBOARD_SCORING,
): FormationLeaderboardRow[] {
  return scoredFormationRows(runs, isHostedMember, maxArtifactGiB, coverage ?? leaderboardCoverage(models, runs), 'self-hosted', models, scoring);
}

/** Remote-hosted: formations with at least one hosted member (hybrid or all-remote,
 *  homogeneous or blended), normalized among themselves only. */
export function formationRemoteHostedRows(
  runs: EvaluationSummary[],
  isHostedMember: HostedMemberLookup,
  maxArtifactGiB = 0,
  coverage?: LeaderboardCoverage,
  models: ModelSummary[] = [],
  scoring: LeaderboardScoringOptions = DEFAULT_LEADERBOARD_SCORING,
): FormationLeaderboardRow[] {
  return scoredFormationRows(runs, isHostedMember, maxArtifactGiB, coverage ?? leaderboardCoverage(models, runs), 'remote-hosted', models, scoring);
}
