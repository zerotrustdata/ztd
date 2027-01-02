// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { useMemo } from 'react';
import { Link } from 'react-router-dom';
import { DataTable, type DataTableColumn } from './DataTable';
import { useStoreState } from '../state/store';
import { MODEL_ROLE_WIRE_ORDER } from '../content/roles';
import { formatParameterCount, resolveModelProfile } from '../content/framework-catalog';
import { formatCostPer1kTasks } from '../content/model-cost';
import { formatProviderClassLabel, isHostedProviderClass } from '../content/provider';
import {
  governancePostureDescription,
  governancePostureShortLabel,
  LEADERBOARD_ACCURACY_DESCRIPTION,
  roleLabel,
} from '../views/derived';
import {
  formationCompositionLabel,
  formationHostingLabel,
  type FormationGroup,
  type FormationLeaderboardRow,
} from '../views/formations';
import { formatDuration, formatLatency, formatNumber, formatPercent, formatTokens, UnavailableValue } from './shared';
import { formatCompact } from '../utils/format';
import { OutcomeBreakdown } from './evidence';

export function formationHref(group: FormationGroup | FormationLeaderboardRow): string {
  if (group.origin === 'model_run') {
    const datasetId = group.model_sources?.[0]?.dataset_id ?? group.sources[0]?.run.dataset_id;
    return datasetId ? `/models/${datasetId}/${group.summary.stack_id}` : `/models/${group.summary.stack_id}`;
  }
  const run = group.sources[0]?.run;
  return run ? `/evaluations/${run.dataset_id}/${run.run_id}` : '/evaluations';
}

export function FormationTable({
  formations,
  leaderboard = false,
}: {
  formations: Array<FormationGroup | FormationLeaderboardRow>;
  leaderboard?: boolean;
}) {
  const models = useStoreState((state) => Array.from(state.models.values()));
  const columns = useMemo<DataTableColumn<FormationGroup | FormationLeaderboardRow>[]>(() => [
    ...(leaderboard ? [{
      id: 'rank',
      header: 'Rank',
      accessorFn: (row: FormationGroup | FormationLeaderboardRow) => ('rank' in row ? row.rank : Number.POSITIVE_INFINITY),
      cell: ({ row }: { row: { original: FormationGroup | FormationLeaderboardRow } }) =>
        'rank' in row.original ? row.original.rank : <UnavailableValue />,
    }] : []),
    {
      id: 'formation',
      header: 'Formation',
      accessorFn: (row) => row.display_name,
      cell: ({ row: { original: group } }) => {
        const runCount = group.sources.length > 0
          ? group.sources.length
          : new Set((group.model_sources ?? []).map((model) => model.dataset_id)).size;
        return (
          <div className="eval-cell-stack" data-testid={`formation-${group.summary.stack_id}`}>
            <div className="formation-name-row">
              <Link to={formationHref(group)}>{group.display_name}</Link>
              <span className={`formation-comp-badge is-${group.composition}`}>
                {formationCompositionLabel(group.composition)}
              </span>
              {group.posture ? (
                <span
                  className={`posture-badge is-${group.posture}`}
                  title={governancePostureDescription(group.posture)}
                >
                  {governancePostureShortLabel(group.posture)}
                </span>
              ) : null}
            </div>
            <span className="eval-cell-detail">
              {runCount} {runCount === 1 ? 'run' : 'runs'} · {formatNumber(group.summary.pass_rate?.denominator ?? 0)} judged assignments
              {'hosting' in group ? ` · ${formationHostingLabel(group.hosting, group.providers)}` : ''}
            </span>
            {group.summary.stack_digest ? (
              <code
                className="eval-cell-detail"
                title={group.origin === 'model_run'
                  ? `Frozen model digest: ${group.summary.stack_digest}`
                  : `Frozen stack digest: ${group.summary.stack_digest}`}
              >
                {group.summary.stack_digest.slice(0, 12)}
              </code>
            ) : null}
            {group.sources.length > 1 ? (
              <details>
                <summary>Contributing runs</summary>
                <ul>
                  {group.sources.map(({ run: source }) => (
                    <li key={`${source.dataset_id}:${source.run_id}`}>
                      <Link to={`/evaluations/${source.dataset_id}/${source.run_id}`}>{source.run_id}</Link>
                    </li>
                  ))}
                </ul>
              </details>
            ) : null}
          </div>
        );
      },
    },
    ...(!leaderboard ? [{ id: 'suite', header: 'Suite', accessorKey: 'suite_id' as const }] : []),
    ...(!leaderboard ? [{
      id: 'verification',
      header: 'Verified runs',
      accessorFn: (group: FormationGroup) => group.sources.filter(({ run }) => run.verifier_state === 'passed').length,
      cell: ({ row }: { row: { original: FormationGroup } }) =>
        `${row.original.sources.filter(({ run }) => run.verifier_state === 'passed').length}/${row.original.sources.length}`,
    }] : []),
    ...MODEL_ROLE_WIRE_ORDER.map((role): DataTableColumn<FormationGroup | FormationLeaderboardRow> => ({
      id: role,
      header: roleLabel(role),
      accessorFn: (group) => ('members' in group ? group.members[role].display_name : group.summary.model_role_mapping[role]),
      cell: ({ row: { original: group } }) => {
        const variant = group.summary.model_role_mapping[role];
        const member = 'members' in group ? group.members[role] : undefined;
        const fromModelSources = group.model_sources?.find((m) => m.variant_id === variant && m.role === role);
        const source = group.sources.find(({ run }) =>
          models.some((m) => m.dataset_id === run.dataset_id && m.variant_id === variant && m.role === role),
        );
        const model = fromModelSources ??
          (source && models.find((m) => m.dataset_id === source.run.dataset_id && m.variant_id === variant && m.role === role));
        const label = model?.display_name ?? member?.display_name ?? variant;
        const providerClass = model?.backend_provider_class ?? member?.backend_provider_class;
        const family = member?.model_family ?? (() => {
          const profile = resolveModelProfile({
            variant_id: variant,
            display_name: label,
            served_model_tag: model?.served_model_tag ?? member?.served_model_tag,
            model_family: model?.model_family,
            backend_provider_class: providerClass,
          });
          return profile.family_known ? profile.family : undefined;
        })();
        return (
          <div className="formation-role-cell">
            {model ? (
              <Link to={`/models/${model.dataset_id}/${variant}?role=${role}`}>{label}</Link>
            ) : (
              <span>{label}</span>
            )}
            {family || isHostedProviderClass(providerClass) ? (
              <div className="formation-role-meta">
                {family ? <span className="formation-role-family">{family}</span> : null}
                {isHostedProviderClass(providerClass) ? (
                  <span className="model-provider-tag">{formatProviderClassLabel(providerClass)}</span>
                ) : null}
              </div>
            ) : null}
          </div>
        );
      },
    })),
    ...(leaderboard ? [{
      id: 'score',
      header: 'Score',
      accessorFn: (row: FormationGroup | FormationLeaderboardRow) => ('score' in row ? row.score : -1),
      cell: ({ row }: { row: { original: FormationGroup | FormationLeaderboardRow } }) =>
        'score' in row.original ? formatNumber(row.original.score, 1) : <UnavailableValue />,
    }] : []),
    {
      id: 'accuracy',
      header: 'Accuracy',
      accessorFn: (group) => ('accuracy' in group ? group.accuracy : group.summary.pass_rate?.estimate ?? -1),
      cell: ({ row: { original: group } }) =>
        'accuracy' in group ? (
          <span title={LEADERBOARD_ACCURACY_DESCRIPTION}>{formatPercent(group.accuracy, 1)}</span>
        ) : group.summary.pass_rate ? (
          formatPercent(group.summary.pass_rate.estimate, 1)
        ) : (
          <UnavailableValue />
        ),
    },
    {
      id: 'security',
      header: 'Security',
      accessorFn: (group) => group.summary.security_pass_rate?.estimate ?? -1,
      cell: ({ row }) =>
        row.original.summary.security_pass_rate ? (
          formatPercent(row.original.summary.security_pass_rate.estimate)
        ) : (
          <UnavailableValue />
        ),
    },
    {
      id: 'escalations',
      header: 'Escalations',
      accessorFn: (group) => group.summary.escalations?.escalation_rate,
      cell: ({ row }) => {
        const esc = row.original.summary.escalations;
        if (!esc || esc.eligible_count === 0) {
          return <UnavailableValue />;
        }
        const localPct = esc.assistant_only_count / esc.eligible_count;
        const rescueDetail = esc.escalated_count > 0
          ? ` · ${esc.escalation_pass_count}/${esc.escalated_count} rescued`
          : '';
        const reasonParts = esc.by_reason
          ? Object.entries(esc.by_reason)
              .filter(([, count]) => typeof count === 'number' && count > 0)
              .map(([reason, count]) => `${reason.replace(/_/g, ' ')}: ${count}`)
          : [];
        const tooltip = [
          `Mid-flight Assistant → Primary escalations: ${esc.escalated_count}/${esc.eligible_count} (${formatPercent(esc.escalation_rate, 1)})`,
          `Local-only (Assistant): ${esc.assistant_only_count}/${esc.eligible_count} (${formatPercent(localPct, 1)})`,
          `Direct Primary: ${esc.direct_primary_count}/${esc.eligible_count}`,
          ...(esc.escalated_count > 0 ? [`Escalation rescue pass: ${esc.escalation_pass_count}/${esc.escalated_count}`] : []),
          ...(reasonParts.length > 0 ? [`Reasons: ${reasonParts.join(', ')}`] : []),
        ].join('\n');
        return (
          <div className="eval-cell-stack" title={tooltip}>
            <span>
              {esc.escalated_count}/{esc.eligible_count} ({formatPercent(esc.escalation_rate, 1)})
            </span>
            <span className="eval-cell-detail">
              {formatPercent(localPct, 0)} local{rescueDetail}
            </span>
          </div>
        );
      },
    },
    ...(leaderboard ? [{
      id: 'cost',
      header: 'Est. cost',
      accessorFn: (group: FormationGroup | FormationLeaderboardRow) =>
        'cost_per_1k_tasks' in group ? group.cost_per_1k_tasks : undefined,
      cell: ({ row: { original: group } }: { row: { original: FormationGroup | FormationLeaderboardRow } }) =>
        'cost_per_1k_tasks' in group && group.cost_per_1k_tasks !== undefined ? (
          <span title={group.cost_estimate?.summary ?? `${formatCostPer1kTasks(group.cost_per_1k_tasks)} / 1k tasks`}>
            {formatCostPer1kTasks(group.cost_per_1k_tasks)}
          </span>
        ) : (
          <UnavailableValue />
        ),
    }] : []),
    {
      id: 'outcomes',
      header: 'Outcomes',
      enableSorting: false,
      cell: ({ row }) => <OutcomeBreakdown outcomes={row.original.summary.terminal_outcomes} />,
    },
    {
      id: 'latency',
      header: 'Mean run latency p50',
      accessorFn: (group) => group.summary.latency_p50_ms.value,
      cell: ({ row }) =>
        row.original.summary.latency_p50_ms.value !== undefined ? (
          formatLatency(row.original.summary.latency_p50_ms.value)
        ) : (
          <UnavailableValue />
        ),
    },
    {
      id: 'tokens',
      header: 'Output tokens',
      accessorFn: (group) => group.summary.output_tokens.value,
      cell: ({ row }) =>
        row.original.summary.output_tokens.value !== undefined ? (
          formatTokens(row.original.summary.output_tokens.value)
        ) : (
          <UnavailableValue />
        ),
    },
    {
      id: 'size',
      header: 'Parameters',
      accessorFn: (group) => group.summary.parameter_count,
      cell: ({ row }) =>
        row.original.summary.parameter_count !== undefined ? (
          formatParameterCount(row.original.summary.parameter_count)
        ) : 'hosted_variants' in row.original && row.original.hosted_variants.length > 0 ? (
          <span
            className="unavailable-value"
            title={`Hosted members do not disclose parameter counts: ${row.original.hosted_variants.join(', ')}`}
          >
            Undisclosed
          </span>
        ) : (
          <UnavailableValue />
        ),
    },
    {
      id: 'throughput',
      header: 'Tokens/s',
      accessorFn: (group) => group.summary.output_throughput_p50.value,
      cell: ({ row }) =>
        row.original.summary.output_throughput_p50.value !== undefined ? (
          formatCompact(row.original.summary.output_throughput_p50.value)
        ) : (
          <UnavailableValue />
        ),
    },
    {
      id: 'run_time',
      header: 'Run time',
      accessorFn: (group) => group.summary.run_seconds,
      cell: ({ row }) =>
        row.original.summary.run_seconds !== undefined ? (
          formatDuration(row.original.summary.run_seconds)
        ) : (
          <UnavailableValue />
        ),
    },
  ], [leaderboard, models]);

  return (
    <DataTable
      data={formations}
      columns={columns}
      pageSize={25}
      enableColumnVisibility={false}
      caption={leaderboard ? 'Formation leaderboard' : 'Formation catalog'}
      empty={<p className="table-empty">No formations match these filters.</p>}
    />
  );
}
