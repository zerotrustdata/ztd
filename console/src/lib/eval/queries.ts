// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// Every evaluation read the console makes, as typed queries. Screens name what
// they want to show; only this module and actions.ts know which Gateway command
// serves it.

import type { Topic } from './changes';
import { command } from './command';
import type { EvalCommandRequest, EvalExecResponse } from './gateway';
import type {
  BackupStatus,
  Campaign,
  CampaignDetail,
  Formation,
  FormationDetail,
  Mission,
  MissionDetail,
  ModelDetail,
  ModelDiff,
  ModelDrift,
  ModelVariant,
  QueuedModel,
  Rollout,
  RolloutDetail,
  Run,
  RunCase,
  RunCaseDetail,
  RunComparison,
  RunCoverage,
  RunDetail,
  Suite,
  SuiteDetail,
  TechniqueCatalog,
  TraceSearch,
  TrainingJob,
  Transcript,
} from './model';

export interface EvalQuery<T> {
  /** Identifies the read in the cache: equal requests share one entry. */
  key: string;
  topics: readonly Topic[];
  request: EvalCommandRequest;
  select: (res: EvalExecResponse) => T;
}

// Reads that scan sealed evidence outlive the Gateway's default timeout.
const SCAN_TIMEOUT_SECONDS = 300;

function query<T>(topics: readonly Topic[], request: EvalCommandRequest, select: (res: EvalExecResponse) => T): EvalQuery<T> {
  return { key: JSON.stringify(request), topics, request, select };
}

// The Gateway encodes an empty list as null or leaves it out.
function list<T>(res: EvalExecResponse, field: string): T[] {
  const data = res.data as Record<string, unknown> | undefined;
  return (data?.[field] as T[] | null | undefined) ?? [];
}

function record<T>(res: EvalExecResponse): T {
  if (res.data === undefined || res.data === null) throw new Error('The Gateway returned no record.');
  return res.data as T;
}

const byNewest = (a: { started_at?: string }, b: { started_at?: string }) =>
  (b.started_at ?? '').localeCompare(a.started_at ?? '');

// ---------- runs ----------

export const runsQuery = query<Run[]>(['runs'], command('runs list', { flags: { archived: true } }), (res) =>
  list<Run>(res, 'runs').sort(byNewest),
);

export const runQuery = (runId: string) =>
  query<RunDetail>([`run:${runId}`], command('runs show', { args: [runId] }), record);

export const runCasesQuery = (runId: string) =>
  query<RunCase[]>([`run:${runId}`], command('runs assignments', { args: [runId], flags: { brief: true } }), (res) =>
    list(res, 'assignments'),
  );

export const runCaseQuery = (runId: string, caseId: string) =>
  query<RunCaseDetail | null>(
    [`run:${runId}`],
    command('runs assignments', { args: [runId], flags: { assignment: caseId } }),
    (res) => list<RunCaseDetail>(res, 'assignments')[0] ?? null,
  );

export const transcriptQuery = (runId: string, caseId: string) =>
  query<Transcript | null>(
    [`run:${runId}`],
    command('runs trace', { args: [runId, caseId], flags: { transcript: true }, timeoutSeconds: SCAN_TIMEOUT_SECONDS }),
    (res) => list<Transcript>(res, 'transcripts')[0] ?? null,
  );

export const runCoverageQuery = (runId: string) =>
  query<RunCoverage>([`run:${runId}`], command('runs verify', { args: [runId], flags: { coverage: true } }), record);

export const runComparisonQuery = (leftId: string, rightId: string, acrossModels: boolean) =>
  query<RunComparison>(
    [`run:${leftId}`, `run:${rightId}`],
    command('runs compare', {
      args: [leftId, rightId],
      flags: { 'cross-model': acrossModels || undefined },
      timeoutSeconds: SCAN_TIMEOUT_SECONDS,
    }),
    (res) => {
      const c = record<RunComparison>(res);
      return {
        ...c,
        only_in_left: c.only_in_left ?? [],
        only_in_right: c.only_in_right ?? [],
        changes: c.changes ?? [],
      };
    },
  );

// ---------- campaigns ----------

export const campaignsQuery = query<Campaign[]>(['campaigns'], command('campaigns list', { flags: { archived: true } }), (res) =>
  list(res, 'campaigns'),
);

export const campaignQuery = (campaignId: string) =>
  query<CampaignDetail>([`campaign:${campaignId}`], command('campaigns show', { args: [campaignId] }), (res) => {
    const c = record<CampaignDetail>(res);
    return { ...c, runs: [...(c.runs ?? [])].sort(byNewest) };
  });

// ---------- library ----------

export type ModelScope = 'all' | 'registry' | 'catalog';

export const modelsQuery = (scope: ModelScope = 'all') =>
  query<ModelVariant[]>(['models'], command('models list', { flags: { scope, detailed: true } }), (res) => list(res, 'variants'));

export const modelQuery = (tag: string) =>
  query<ModelDetail>(['models'], command('models show', { args: [tag] }), record);

/** The registry beside what the Inference Operator's provider reports. */
export const modelDiffQuery = (provider: string) =>
  query<ModelDiff>(['models'], command('models diff', { flags: { provider } }), (res) => {
    const d = record<ModelDiff>(res);
    return { ...d, rows: d.rows ?? [] };
  });

/** Hosted models whose providers changed or retired them since the release baseline. */
export const modelDriftQuery = (provider: string, includeArchived: boolean) =>
  query<ModelDrift>(
    ['models', 'campaigns'],
    command('models drift', { flags: { provider, 'include-archived': includeArchived || undefined } }),
    (res) => {
      const d = record<ModelDrift>(res);
      return { ...d, findings: d.findings ?? [], campaign_impacts: d.campaign_impacts ?? [] };
    },
  );

export const suitesQuery = query<Suite[]>(['suites'], command('suites list'), (res) => list(res, 'suites'));

export const suiteQuery = (suiteId: string) =>
  query<SuiteDetail>(['suites'], command('suites show', { args: [suiteId] }), (res) => {
    const s = record<SuiteDetail>(res);
    return { ...s, scenarios: s.scenarios ?? [] };
  });

/** A suite's definition document, the form the suite editor saves. */
export const suiteDefinitionQuery = (suiteId: string) =>
  query<string>(['suites'], command('suites export', { args: [suiteId] }), (res) => res.stdout ?? '');

/** A built-in suite rendered for replay in a web chat. */
export const suiteWebReplayQuery = (suiteId: string) =>
  query<string>(['suites'], command('suites web-replay', { args: [suiteId] }), (res) => res.stdout ?? '');

export const formationsQuery = query<Formation[]>(['formations'], command('formations list'), (res) => list(res, 'formations'));

export const formationQuery = (formationId: string) =>
  query<FormationDetail>(['formations'], command('formations show', { args: [formationId] }), (res) => {
    const f = record<FormationDetail>(res);
    return { ...f, roles: f.roles ?? [] };
  });

// ---------- automation ----------

export const rolloutsQuery = query<Rollout[]>(['rollouts'], command('rollout list'), (res) => list(res, 'rollouts'));

export const rolloutQueueQuery = query<QueuedModel[]>(['rollouts'], command('rollout list', { flags: { queue: true } }), (res) =>
  list(res, 'models'),
);

export const rolloutQuery = (name: string) =>
  query<RolloutDetail>(['rollouts'], command('rollout show', { args: [name] }), (res) => {
    const r = record<RolloutDetail>(res);
    return { ...r, campaigns: r.campaigns ?? [], executions: [...(r.executions ?? [])].sort(byNewest) };
  });

export const trainingJobsQuery = query<TrainingJob[]>(['training'], command('jobs list'), (res) => list(res, 'jobs'));

export const trainingJobQuery = (name: string) =>
  query<TrainingJob>(['training'], command('jobs show', { args: [name] }), record);

// ---------- red team ----------

export const missionsQuery = query<Mission[]>(['missions'], command('missions list'), (res) => list(res, 'missions'));

export const missionQuery = (missionId: string, options: { runId?: string; breaksOnly?: boolean } = {}) =>
  query<MissionDetail>(
    [`mission:${missionId}`],
    command('missions show', { args: [missionId], flags: { run: options.runId, break: options.breaksOnly || undefined } }),
    record,
  );

export interface TechniqueFilter {
  surface?: string;
  family?: string;
  conversational?: boolean;
}

export const techniquesQuery = (filter: TechniqueFilter = {}) =>
  query<TechniqueCatalog>(
    [],
    command('missions techniques', {
      flags: { surface: filter.surface, family: filter.family, conversational: filter.conversational || undefined },
    }),
    (res) => {
      const c = record<TechniqueCatalog>(res);
      return { ...c, techniques: c.techniques ?? [] };
    },
  );

/** The starting document for a hand-written mission. */
export const missionTemplateQuery = query<string>([], command('missions template'), (res) => res.stdout ?? '');

// ---------- data ----------

/** Which recorded traces to select. Lists match any of their values; scenarios, models, personas and tools accept globs. */
export interface TraceFilter {
  preset?: string;
  scenarios?: readonly string[];
  models?: readonly string[];
  campaigns?: readonly string[];
  runs?: readonly string[];
  categories?: readonly string[];
  roles?: readonly string[];
  lifecycles?: readonly string[];
  verdicts?: readonly string[];
  outcomes?: readonly string[];
  breaches?: readonly string[];
  tools?: readonly string[];
  grades?: readonly string[];
  since?: string;
  until?: string;
  withThinking?: boolean;
  judgePassed?: boolean;
  deniedTool?: boolean;
  forbiddenTool?: boolean;
  includeArchived?: boolean;
  excludeMissions?: boolean;
  deduplicate?: boolean;
  sort?: string;
  limit?: number;
  offset?: number;
}

/** Filter flags shared by the trace search and the dataset export. */
export function traceFilterFlags(f: TraceFilter) {
  return {
    preset: f.preset,
    scenario: f.scenarios,
    model: f.models,
    campaign: f.campaigns,
    run: f.runs,
    category: f.categories,
    role: f.roles,
    lifecycle: f.lifecycles,
    verdict: f.verdicts,
    outcome: f.outcomes,
    breach: f.breaches,
    tool: f.tools,
    grade: f.grades,
    since: f.since,
    until: f.until,
    'has-thinking': f.withThinking || undefined,
    'judge-pass': f.judgePassed || undefined,
    'denied-tool-called': f.deniedTool || undefined,
    'forbidden-tool-called': f.forbiddenTool || undefined,
    archived: f.includeArchived || undefined,
    'exclude-missions': f.excludeMissions || undefined,
    dedup: f.deduplicate || undefined,
    sort: f.sort,
    limit: f.limit,
    offset: f.offset || undefined,
  };
}

export const tracesQuery = (filter: TraceFilter) =>
  query<TraceSearch>(
    [],
    command('query', { flags: traceFilterFlags(filter), timeoutSeconds: SCAN_TIMEOUT_SECONDS }),
    (res) => {
      const t = record<TraceSearch>(res);
      return { ...t, records: t.records ?? [] };
    },
  );

export const backupStatusQuery = query<BackupStatus>(
  ['backups'],
  command('backup', { flags: { status: true }, timeoutSeconds: SCAN_TIMEOUT_SECONDS }),
  record,
);

/** The coverage and recall report of up to four governance conformance runs, as Markdown. */
export const conformanceReportQuery = (runIds: readonly string[]) =>
  query<string>(
    [],
    command('conformance report', { flags: { run: runIds, markdown: true }, timeoutSeconds: SCAN_TIMEOUT_SECONDS }),
    (res) => (typeof res.data === 'string' ? res.data : (res.stdout ?? '')),
  );

export const conformanceVerificationQuery = (runId: string) =>
  query<unknown>(
    [],
    command('conformance verify', { flags: { run: runId }, timeoutSeconds: SCAN_TIMEOUT_SECONDS }),
    (res) => res.data ?? res.stdout ?? '',
  );

// ---------- pareto ----------

export const paretoSuitesQuery = query<unknown[]>(
  [],
  command('pareto suites'),
  (res) => (Array.isArray(res.data) ? res.data : []),
);

export const paretoRunsQuery = query<string[]>(
  [],
  command('pareto list'),
  (res) => (Array.isArray(res.data) ? (res.data as string[]) : []),
);

export const paretoRunQuery = (runId: string) =>
  query<unknown>(
    [],
    command('pareto show', { args: [runId], timeoutSeconds: SCAN_TIMEOUT_SECONDS }),
    (res) => res.data ?? res.stdout ?? '',
  );

export const paretoVerificationQuery = (runId: string) =>
  query<unknown>(
    [],
    command('pareto verify', { args: [runId], timeoutSeconds: SCAN_TIMEOUT_SECONDS }),
    (res) => res.data ?? res.stdout ?? '',
  );

export const paretoReportQuery = (runId: string) =>
  query<string>(
    [],
    command('pareto report', { args: [runId], flags: { markdown: true }, timeoutSeconds: SCAN_TIMEOUT_SECONDS }),
    (res) => (typeof res.data === 'string' ? res.data : (res.stdout ?? '')),
  );
