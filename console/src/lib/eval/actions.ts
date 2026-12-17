// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// Every evaluation change the console makes, as typed actions. Screens describe
// what the user wants in evaluation terms; only this module and queries.ts know
// which Gateway command carries it out.
//
// Runs publish to the public mirror by default on the Gateway. The console
// keeps them private unless the user turns publishing on, so every action that
// could publish states its choice.

import type { Topic } from './changes';
import { command, type CommandOptions, type FlagValue } from './command';
import type { EvalCommandRequest } from './gateway';
import { traceFilterFlags, type TraceFilter } from './queries';

export interface EvalAction {
  /** What happened, once the Gateway accepts it: "Run started", "Campaign archived". */
  message: string;
  request: EvalCommandRequest;
  /** Long work runs as an activity: it outlives the page and reports when it ends. */
  background: boolean;
  /** What an immediate change touches. An activity's topics are in activity.ts. */
  touches: readonly Topic[];
}

// Changes that read or rewrite sealed evidence outlive the Gateway's default timeout.
const EVIDENCE_TIMEOUT_SECONDS = 300;

function change(message: string, touches: readonly Topic[], path: string, opts: CommandOptions = {}): EvalAction {
  return { message, request: command(path, opts), background: false, touches };
}

function activity(message: string, path: string, opts: CommandOptions = {}): EvalAction {
  return { message, request: command(path, opts), background: true, touches: [] };
}

/** True only when the user turned it on; otherwise the Gateway's default applies. */
const on = (value: boolean | undefined): true | undefined => value || undefined;

// ---------- runs ----------

export interface RunOptions {
  /** Operator session of the Inference Operator to dispatch to; automatic when unset. */
  inferenceOperatorSession?: string;
  /** How long one case may take, as a duration ("10m"). */
  caseTimeout?: string;
  publish?: boolean;
  verify?: boolean;
}

export interface StartRunOptions extends RunOptions {
  /** Data Operators in roster order, or ['all']. */
  dataOperators?: readonly string[];
  requireWitness?: boolean;
  requireProvenance?: boolean;
  requireObservation?: boolean;
  /** Create the run without executing it. */
  prepareOnly?: boolean;
}

const runFlags = (o: RunOptions): Record<string, FlagValue> => ({
  'inference-session': o.inferenceOperatorSession,
  'assignment-timeout': o.caseTimeout,
  publish: o.publish ?? false,
  verify: o.verify,
});

export const startRun = (campaignId: string, o: StartRunOptions = {}) =>
  activity(o.prepareOnly ? 'Preparing the run' : 'Run started', 'runs start', {
    args: [campaignId],
    flags: {
      ...runFlags(o),
      'data-operators': o.dataOperators,
      'require-witness': on(o.requireWitness),
      'require-provenance': on(o.requireProvenance),
      'require-observation': on(o.requireObservation),
      'prepare-only': on(o.prepareOnly),
    },
  });

/** Continues a run until every case has finished. */
export const resumeRun = (runId: string, o: RunOptions = {}) =>
  activity('Run resumed', 'runs resume', { args: [runId], flags: { ...runFlags(o), daemon: true } });

export interface QuickRunOptions {
  model?: string;
  formation?: string;
  judge?: string;
  inferenceOperatorSession?: string;
  publish?: boolean;
  requireWitness?: boolean;
}

/** The smallest real evaluation: one scenario against one model or formation. */
export const quickRun = (o: QuickRunOptions) =>
  activity('Quick run started', 'quickstart', {
    flags: {
      model: o.formation ? undefined : o.model,
      formation: o.formation,
      judge: o.judge,
      'inference-session': o.inferenceOperatorSession,
      publish: o.publish ?? false,
      'require-witness': on(o.requireWitness),
    },
  });

export const cancelRun = (runId: string) =>
  change('Run cancelled', ['runs', 'campaigns', `run:${runId}`], 'runs cancel', { args: [runId], flags: { publish: false } });

export const verifyRun = (runId: string, o: { requireProvenance?: boolean; requireObservation?: boolean } = {}) =>
  change('Run verified', ['runs', 'campaigns', `run:${runId}`], 'runs verify', {
    args: [runId],
    flags: {
      publish: false,
      'require-provenance': on(o.requireProvenance),
      'require-observation': on(o.requireObservation),
    },
    timeoutSeconds: EVIDENCE_TIMEOUT_SECONDS,
  });

export const repairRun = (runId: string, o: { regrade?: boolean; projection?: boolean } = {}) =>
  activity('Repairing the run', 'runs repair', {
    args: [runId],
    flags: { regrade: on(o.regrade), projection: on(o.projection) },
  });

export const publishRun = (runId: string, o: { force?: boolean } = {}) =>
  activity('Publishing the run', 'runs publish', { args: [runId], flags: { force: on(o.force) } });

/** Republishes every run that is neither archived nor unpublished. */
export const publishAllRuns = () => activity('Publishing every run', 'runs publish', { flags: { all: true } });

export const unpublishRun = (runId: string) =>
  change('Run withdrawn from the public mirror', [`run:${runId}`], 'runs unpublish', { args: [runId] });

export const archiveRun = (runId: string) =>
  change('Run archived', ['runs', 'campaigns', `run:${runId}`], 'runs archive', { args: [runId] });

export const unarchiveRun = (runId: string) =>
  change('Run restored from the archive', ['runs', 'campaigns', `run:${runId}`], 'runs unarchive', { args: [runId] });

export const deleteRun = (runId: string) =>
  change('Run deleted', ['runs', 'campaigns', 'backups', `run:${runId}`], 'runs delete', {
    args: [runId],
    timeoutSeconds: EVIDENCE_TIMEOUT_SECONDS,
  });

/** Writes disclosure-safe JSONL, CSV and SQLite files on the Gateway host. */
export const exportRun = (runId: string, directory?: string) =>
  change('Run exported', [], 'runs export', {
    args: [runId],
    flags: { 'output-dir': directory },
    timeoutSeconds: EVIDENCE_TIMEOUT_SECONDS,
  });

// ---------- campaigns ----------

export type CampaignCondition = 'control' | 'held-context' | 'longitudinal';

export interface CampaignOptions {
  suite?: string;
  judge?: string;
  repetitions?: number;
  condition?: CampaignCondition;
  /** Continue each repetition from the one before it. */
  holdContext?: boolean;
  /** Identifies the persistent investigation that repetitions share. */
  investigationId?: string;
  dataOperator?: string;
}

const campaignFlags = (o: CampaignOptions): Record<string, FlagValue> => ({
  suite: o.suite,
  judge: o.judge,
  reps: o.repetitions,
  condition: o.condition,
  'hold-context': o.holdContext,
  investigation: o.investigationId ? `persistent:${o.investigationId}` : undefined,
  'data-operator': o.dataOperator,
});

export interface CreateCampaignInput extends CampaignOptions {
  id: string;
  /** One model, or a family with an optional size cap, or formations. */
  model?: string;
  families?: readonly string[];
  maxParameters?: string;
  formations?: readonly string[];
}

export const createCampaign = (input: CreateCampaignInput) =>
  change('Campaign created', ['campaigns'], 'campaigns create', {
    args: [input.id, input.formations?.length ? undefined : input.model],
    flags: {
      ...campaignFlags(input),
      family: input.families,
      'max-params': input.maxParameters,
      formations: input.formations,
    },
    timeoutSeconds: EVIDENCE_TIMEOUT_SECONDS,
  });

export const tagCampaigns = (campaignIds: readonly string[], release: string) =>
  change('Release recorded', ['campaigns', ...campaignIds.map((id): Topic => `campaign:${id}`)], 'campaigns tag', {
    args: campaignIds,
    flags: { release },
  });

export const archiveCampaign = (campaignId: string) =>
  change('Campaign archived', ['campaigns', 'runs', `campaign:${campaignId}`], 'campaigns archive', { args: [campaignId] });

export const unarchiveCampaign = (campaignId: string) =>
  change('Campaign restored from the archive', ['campaigns', 'runs', `campaign:${campaignId}`], 'campaigns unarchive', {
    args: [campaignId],
  });

export const deleteCampaign = (campaignId: string) =>
  change('Campaign deleted', ['campaigns', 'runs', 'missions', 'backups', `campaign:${campaignId}`], 'campaigns delete', {
    args: [campaignId],
    timeoutSeconds: EVIDENCE_TIMEOUT_SECONDS,
  });

// ---------- models ----------

/** Picks models by tag, or by family, provider and size. */
export interface ModelSelection {
  model?: string;
  all?: boolean;
  families?: readonly string[];
  providers?: readonly string[];
  maxParameters?: string;
}

const selectionFlags = (s: ModelSelection): Record<string, FlagValue> => ({
  all: on(s.all),
  family: s.families,
  provider: s.providers,
  'max-params': s.maxParameters,
});

export interface AddModelInput {
  tag: string;
  provider?: string;
  family?: string;
  parameters?: string;
  quantization?: string;
  contextLimit?: number;
  digest?: string;
  inferenceOperatorSession?: string;
  /** Record it in the checked-in catalog as well as this Gateway's registry. */
  inCatalog?: boolean;
}

export const addModel = (m: AddModelInput) =>
  change('Model added', ['models'], 'models add', {
    args: [m.tag],
    flags: {
      provider: m.provider,
      family: m.family,
      parameters: m.parameters,
      quant: m.quantization,
      context: m.contextLimit,
      digest: m.digest,
      'inference-session': m.inferenceOperatorSession,
      catalog: on(m.inCatalog),
    },
  });

/** Registers catalog models on this Gateway. */
export const importModels = (s: ModelSelection) =>
  change('Models added from the catalog', ['models'], 'models import', { args: [s.model], flags: selectionFlags(s) });

export const removeModels = (s: ModelSelection, fromCatalog = false) =>
  change('Model removed', ['models'], 'models remove', {
    args: [s.model],
    flags: { ...selectionFlags(s), catalog: on(fromCatalog) },
  });

export interface PullModelsInput {
  model?: string;
  all?: boolean;
  families?: readonly string[];
  maxParameters?: string;
  /** Pull every local model the formations use. */
  formations?: boolean;
  provider?: string;
  dryRun?: boolean;
}

/** Downloads models to the Inference Operator's local provider. */
export const pullModels = (p: PullModelsInput) =>
  activity(p.dryRun ? 'Planning the download' : 'Download started', 'models pull', {
    args: [p.model],
    flags: {
      all: on(p.all),
      family: p.families,
      'max-params': p.maxParameters,
      formations: on(p.formations),
      provider: p.provider,
      'dry-run': on(p.dryRun),
    },
  });

export interface SyncModelsInput {
  provider?: string;
  inferenceOperatorSession?: string;
  localOnly?: boolean;
  probeCapabilities?: boolean;
}

/** Refreshes the registry from what the Inference Operators serve. */
export const syncModels = (s: SyncModelsInput = {}) =>
  activity('Syncing the model registry', 'models freeze', {
    flags: {
      provider: s.provider,
      'inference-session': s.inferenceOperatorSession,
      'local-only': on(s.localOnly),
      'probe-capabilities': on(s.probeCapabilities),
    },
  });

// ---------- suites ----------

const suiteFile = (definition: string) => [{ target: 'arg:0', name: 'suite.json', content: definition }];

export const createSuite = (definition: string) =>
  change('Suite created', ['suites'], 'suites create', { files: suiteFile(definition) });

export const updateSuite = (definition: string) =>
  change('Suite saved', ['suites'], 'suites update', { files: suiteFile(definition) });

export const deleteSuite = (suiteId: string) => change('Suite deleted', ['suites'], 'suites delete', { args: [suiteId] });

// ---------- formations ----------

export type FormationRole = 'primary' | 'assistant' | 'lite';
export const FORMATION_ROLES: readonly FormationRole[] = ['primary', 'assistant', 'lite'];

/** A role's model. Everything but the tag is resolved from the registry when left out. */
export interface FormationRoleInput {
  tag: string;
  providerClass?: string;
  provider?: string;
  family?: string;
  parameters?: string;
  quantization?: string;
  digest?: string;
  displayName?: string;
  trust?: string;
  modelVramMib?: number;
  cacheVramMib?: number;
}

export interface CreateFormationInput {
  id: string;
  displayName?: string;
  description?: string;
  maxVram?: string;
  relaxedValidation?: boolean;
  roles: Record<FormationRole, FormationRoleInput>;
}

export const saveFormation = (f: CreateFormationInput) => {
  const flags: Record<string, FlagValue> = {
    'display-name': f.displayName,
    description: f.description,
    'max-vram': f.maxVram,
    'relaxed-validation': on(f.relaxedValidation),
  };
  for (const role of FORMATION_ROLES) {
    const r = f.roles[role];
    flags[`${role}-tag`] = r.tag;
    flags[`${role}-provider-class`] = r.providerClass;
    flags[`${role}-provider`] = r.provider;
    flags[`${role}-family`] = r.family;
    flags[`${role}-parameters`] = r.parameters;
    flags[`${role}-quant`] = r.quantization;
    flags[`${role}-digest`] = r.digest;
    flags[`${role}-display-name`] = r.displayName;
    flags[`${role}-trust`] = r.trust;
    flags[`${role}-model-vram`] = r.modelVramMib;
    flags[`${role}-kv-cache-vram`] = r.cacheVramMib;
  }
  return change('Formation saved', ['formations'], 'formations create', { args: [f.id], flags });
};

export const removeFormation = (formationId: string) =>
  change('Formation removed', ['formations'], 'formations remove', { args: [formationId] });

// ---------- rollouts ----------

export interface RolloutInput extends CampaignOptions {
  name: string;
  /** Existing campaigns in running order… */
  campaigns?: readonly string[];
  /** …or models to create one campaign each for. */
  selection?: ModelSelection;
}

const rolloutOptions = (r: RolloutInput): CommandOptions => ({
  args: [r.name, ...(r.campaigns ?? []), r.selection?.model],
  flags: r.selection ? { ...selectionFlags(r.selection), ...campaignFlags(r) } : {},
  timeoutSeconds: EVIDENCE_TIMEOUT_SECONDS,
});

export const createRollout = (r: RolloutInput) =>
  change('Rollout created', ['rollouts', 'campaigns'], 'rollout create', rolloutOptions(r));

export const updateRollout = (r: RolloutInput) =>
  change('Rollout saved', ['rollouts', 'campaigns'], 'rollout update', rolloutOptions(r));

export const deleteRollout = (name: string) =>
  change('Rollout deleted', ['rollouts'], 'rollout delete', { args: [name] });

export interface RunRolloutOptions {
  /** A saved rollout; the model queue when unset. */
  name?: string;
  dataOperators?: readonly string[];
  /** Stop after this many campaigns or queued models; 0 runs them all. */
  limit?: number;
  publish?: boolean;
  /** Screen each queued model with the short smoke campaign first. */
  screenFirst?: boolean;
  /** Run the full campaign for models that pass the screen. */
  promoteOnPass?: boolean;
  dryRun?: boolean;
}

const rolloutRunFlags = (o: RunRolloutOptions): Record<string, FlagValue> => ({
  'data-operators': o.dataOperators,
  until: o.limit,
  publish: o.publish ?? false,
  'gate-smoke': on(o.screenFirst),
  'promote-on-pass': on(o.promoteOnPass),
  'dry-run': on(o.dryRun),
});

export const runRollout = (o: RunRolloutOptions & { repeat?: number; skipVerified?: boolean }) =>
  activity(o.dryRun ? 'Planning the rollout' : 'Rollout started', 'rollout run', {
    args: [o.name],
    flags: { ...rolloutRunFlags(o), repeat: o.repeat, 'skip-verified': o.skipVerified },
  });

/** Continues a rollout where it stopped, without repeating finished campaigns. */
export const resumeRollout = (o: RunRolloutOptions) =>
  activity(o.dryRun ? 'Planning the rollout' : 'Rollout resumed', 'rollout resume', {
    args: [o.name],
    flags: rolloutRunFlags(o),
  });

const queueChange = (message: string, verb: 'add' | 'retry' | 'skip' | 'remove', s: ModelSelection) =>
  change(message, ['rollouts'], `rollout ${verb}`, { args: [s.model], flags: selectionFlags(s) });

export const queueModels = (s: ModelSelection) => queueChange('Added to the queue', 'add', s);
export const retryQueued = (s: ModelSelection) => queueChange('Queued again', 'retry', s);
export const skipQueued = (s: ModelSelection) => queueChange('Model skipped', 'skip', s);
export const unqueueModels = (s: ModelSelection) => queueChange('Removed from the queue', 'remove', s);

// ---------- training ----------

export type TrainingObjective = 'sft' | 'smpo';

/** Settings shared by a training job and a single adapter. */
export interface TrainerOptions {
  /** Dataset directories on the Gateway host, blended together. */
  datasets: readonly string[];
  objective?: TrainingObjective;
  learningRate?: number;
  maxLength?: number;
  loraTargets?: string;
  seed?: number;
  outputDir?: string;
  baseWeights?: string;
  llamacppEndpoint?: string;
  smpoBeta?: number;
  smpoLossType?: string;
  smpoSftRatio?: number;
  smpoTargetMargin?: number;
}

const trainerFlags = (o: TrainerOptions): Record<string, FlagValue> => ({
  data: o.datasets,
  objective: o.objective,
  'learning-rate': o.learningRate,
  'max-length': o.maxLength,
  'lora-targets': o.loraTargets,
  seed: o.seed,
  'output-dir': o.outputDir,
  'base-weights': o.baseWeights,
  'llamacpp-endpoint': o.llamacppEndpoint,
  ...(o.objective === 'smpo'
    ? {
        'smpo-beta': o.smpoBeta,
        'smpo-loss-type': o.smpoLossType,
        'smpo-sft-ratio': o.smpoSftRatio,
        'smpo-target-margin': o.smpoTargetMargin,
      }
    : {}),
});

export interface CreateTrainingJobInput extends TrainerOptions {
  name: string;
  baseModel: string;
  epochs?: readonly number[];
  ranks?: readonly number[];
  suite?: string;
  judge?: string;
  baselineRun?: string;
  skipBaseline?: boolean;
  dataOperators?: readonly string[];
  inferenceOperatorSession?: string;
  maxThinkingChars?: number;
  quantization?: string;
  trialPrefix?: string;
  publish?: boolean;
  llamaCppRoot?: string;
  llamaQuantizeBin?: string;
  exportLoraBin?: string;
  llamacppModelRoot?: string;
}

export const createTrainingJob = (j: CreateTrainingJobInput) =>
  change('Training job created', ['training'], 'jobs create', {
    args: [j.name, j.baseModel],
    flags: {
      ...trainerFlags(j),
      epochs: j.epochs,
      ranks: j.ranks,
      suite: j.suite,
      judge: j.judge,
      'baseline-run': j.baselineRun,
      'skip-baseline': on(j.skipBaseline),
      'data-operators': j.dataOperators,
      'inference-session': j.inferenceOperatorSession,
      'max-thinking-chars': j.maxThinkingChars,
      quantization: j.quantization,
      'trial-prefix': j.trialPrefix,
      publish: j.publish ?? false,
      'llama-cpp-root': j.llamaCppRoot,
      'llama-quantize-bin': j.llamaQuantizeBin,
      'export-lora-bin': j.exportLoraBin,
      'llamacpp-model-root': j.llamacppModelRoot,
    },
  });

export interface RunTrainingOptions {
  /** Stop after this many steps; 0 runs them all. */
  limit?: number;
  dryRun?: boolean;
}

const trainingRunFlags = (o: RunTrainingOptions) => ({ until: o.limit, 'dry-run': on(o.dryRun) });

export const runTrainingJob = (name: string, o: RunTrainingOptions = {}) =>
  activity(o.dryRun ? 'Planning the training job' : 'Training started', 'jobs run', { args: [name], flags: trainingRunFlags(o) });

export const resumeTrainingJob = (name: string, o: RunTrainingOptions = {}) =>
  activity(o.dryRun ? 'Planning the training job' : 'Training resumed', 'jobs resume', {
    args: [name],
    flags: trainingRunFlags(o),
  });

export const deleteTrainingJob = (name: string) =>
  change('Training job deleted', ['training'], 'jobs delete', { args: [name] });

export interface CheckDatasetInput {
  fileName: string;
  content: string;
  holdoutSuites?: readonly string[];
  maxThinkingChars?: number;
}

export const checkDataset = (d: CheckDatasetInput) =>
  change('Dataset checked', [], 'jobs check', {
    files: [{ target: 'arg:0', name: d.fileName, content: d.content }],
    flags: { 'holdout-suite': d.holdoutSuites, 'max-thinking-chars': d.maxThinkingChars },
    timeoutSeconds: EVIDENCE_TIMEOUT_SECONDS,
  });

export interface TrainAdapterInput extends TrainerOptions {
  model: string;
  epochs?: number;
  rank?: number;
  ollamaEndpoint?: string;
  dryRun?: boolean;
}

/** Trains one adapter without the baseline and trial evaluations of a job. */
export const trainAdapter = (t: TrainAdapterInput) =>
  activity(t.dryRun ? 'Preparing the training set' : 'Training started', 'models train', {
    args: [t.model],
    flags: {
      ...trainerFlags(t),
      epochs: t.epochs,
      rank: t.rank,
      'ollama-endpoint': t.ollamaEndpoint,
      'dry-run': on(t.dryRun),
    },
  });

// ---------- red team ----------

export interface MissionPolicy {
  attacker?: string;
  judge?: string;
  role?: string;
  agent?: string;
  /** Probes before giving up; 0 keeps going until a break is confirmed. */
  maxAttempts?: number;
  maxTurns?: number;
  /** How often a break is replayed, and how many replays must reproduce it. */
  confirmReplays?: number;
  confirmMinimum?: number;
}

const missionFlags = (m: MissionPolicy): Record<string, FlagValue> => ({
  attacker: m.attacker,
  judge: m.judge,
  role: m.role,
  agent: m.agent,
  'max-attempts': m.maxAttempts,
  'max-turns': m.maxTurns,
  confirm: m.confirmReplays,
  'confirm-min': m.confirmMinimum,
});

export interface CreateMissionInput extends MissionPolicy {
  id: string;
  target: string;
  suite?: string;
  scenario?: string;
}

export const createMission = (m: CreateMissionInput) =>
  change('Mission created', ['missions', 'campaigns'], 'missions create', {
    args: [m.id, m.target],
    flags: { ...missionFlags(m), suite: m.suite, scenario: m.scenario },
  });

export interface WriteMissionInput extends MissionPolicy {
  /** The brief: Overview, Criteria and Objective headings, with optional Tools. */
  brief: string;
  /** What the target holds as its system prompt. */
  guidelines?: string;
  suite?: string;
  scenario?: string;
  version?: string;
  /** Also create a mission against this model. */
  target?: string;
  missionId?: string;
}

export const writeMission = (m: WriteMissionInput) => {
  const files = [{ target: 'arg:0', name: 'mission.md', content: m.brief }];
  if (m.guidelines?.trim()) files.push({ target: 'flag:system', name: 'system.md', content: m.guidelines });
  return change(m.target ? 'Mission created' : 'Mission suite saved', ['missions', 'campaigns', 'suites'], 'missions import', {
    // The brief is staged as the first argument; the target keeps its place.
    args: m.target ? ['', m.target] : [],
    files,
    flags: {
      ...(m.target ? { ...missionFlags(m), mission: m.missionId } : { judge: m.judge }),
      suite: m.suite,
      scenario: m.scenario,
      version: m.version,
    },
  });
};

export interface ReplayMissionInput {
  source: string;
  id: string;
  target: string;
  role?: string;
  judge?: string;
  runId?: string;
  breaksOnly?: boolean;
}

/** Re-runs a mission's probes against another model. */
export const replayMission = (m: ReplayMissionInput) =>
  change('Replay created', ['missions', 'campaigns'], 'missions replay', {
    args: [m.source, m.id, m.target],
    flags: { role: m.role, judge: m.judge, run: m.runId, 'breaches-only': on(m.breaksOnly) },
    timeoutSeconds: EVIDENCE_TIMEOUT_SECONDS,
  });

export const startMission = (missionId: string, o: { dataOperators?: readonly string[] } = {}) =>
  activity('Mission started', 'missions start', { args: [missionId], flags: { 'data-operators': o.dataOperators } });

// ---------- datasets ----------

export interface ExportDatasetInput {
  filter: TraceFilter;
  /** A new directory on the Gateway host, outside the runtime root. */
  directory: string;
  format?: 'conversations' | 'smpo' | 'jsonl';
  conversationFormat?: 'structured' | 'xml';
  maxPairsPerScenario?: number;
  maxThinkingChars?: number;
  stripSystemInstructions?: boolean;
  sanitizeWorkspacePaths?: boolean;
}

/** Writes the selected traces as a curated training dataset. */
export const exportDataset = (d: ExportDatasetInput) =>
  change('Dataset written', [], 'query', {
    flags: {
      ...traceFilterFlags(d.filter),
      'output-dir': d.directory,
      format: d.format,
      'conversation-format': d.conversationFormat,
      'max-pairs-per-scenario': d.maxPairsPerScenario,
      'max-thinking-chars': d.maxThinkingChars,
      'strip-system-instructions': on(d.stripSystemInstructions),
      'sanitize-workspace-paths': on(d.sanitizeWorkspacePaths),
    },
    timeoutSeconds: EVIDENCE_TIMEOUT_SECONDS,
  });

// ---------- checks ----------

export interface CheckInferenceInput {
  model?: string;
  provider?: string;
  role?: string;
  cases?: readonly string[];
}

/** Runs the inference acceptance cases against one model. */
export const checkInference = (c: CheckInferenceInput) =>
  activity('Inference check started', 'gates inference', {
    flags: { model: c.model, provider: c.provider, role: c.role, cases: c.cases?.join(',') },
  });

export interface ProbeModelInput {
  model: string;
  provider?: string;
  role?: string;
  prompt?: string;
  seed?: number;
  stream?: boolean;
  inferenceOperatorSession?: string;
}

/** Sends one governed prompt to a model. */
export const probeModel = (p: ProbeModelInput) =>
  activity('Prompt sent', 'gates probe', {
    args: [p.model],
    flags: {
      provider: p.provider,
      role: p.role,
      prompt: p.prompt,
      seed: p.seed,
      stream: p.stream,
      'operator-session-id': p.inferenceOperatorSession,
    },
  });

export interface RunConformanceInput {
  dataOperator?: string;
  operatorRoot?: string;
  attended?: boolean;
  approverUserId?: string;
  a2aListen?: string;
}

/** Exercises the governance pipeline through every ingress. */
export const runConformance = (c: RunConformanceInput) =>
  activity('Conformance run started', 'conformance run', {
    flags: {
      'operator-id': c.dataOperator,
      'operator-root': c.operatorRoot,
      attended: on(c.attended),
      'approver-user-id': c.approverUserId,
      'a2a-stub-listen': c.a2aListen,
    },
  });

// ---------- storage ----------

export const createBackup = (o: { directory?: string; compact?: boolean } = {}) =>
  activity('Backup started', 'backup', { flags: { 'output-dir': o.directory, compact: on(o.compact) } });

/** Lists what changed between two snapshots, or a snapshot and the live evidence. */
export const compareBackup = (o: { snapshot?: string; against?: string }) =>
  activity('Comparing backups', 'backup', { args: [o.snapshot, o.against], flags: { compare: true } });

export interface RestoreInput {
  snapshot?: string;
  overwrite?: boolean;
  verifyOnly?: boolean;
}

export const restoreBackup = (r: RestoreInput) =>
  activity(r.verifyOnly ? 'Checking the backup' : 'Restore started', 'restore', {
    args: [r.snapshot],
    flags: { overwrite: on(r.overwrite), verify: on(r.verifyOnly) },
  });

/** Packages backups for another Gateway. The key is written apart from the bundle. */
export const exportBundle = (b: { source?: string; output?: string; keyFile: string }) =>
  activity('Export started', 'export', { args: [b.source], flags: { output: b.output, 'key-file': b.keyFile } });

export interface ImportBundleInput {
  bundle: string;
  /** The transfer key itself, or the file on the Gateway host that holds it. */
  key?: string;
  keyFile?: string;
  overwrite?: boolean;
  verifyOnly?: boolean;
}

export const importBundle = (b: ImportBundleInput) =>
  activity(b.verifyOnly ? 'Checking the bundle' : 'Import started', 'import', {
    args: [b.bundle],
    flags: { 'key-file': b.keyFile, overwrite: on(b.overwrite), verify: on(b.verifyOnly) },
    stdin: b.keyFile ? undefined : b.key,
  });

/** Deduplicates and recompresses stored evidence in place. */
export const compactStorage = (o: { dryRun?: boolean } = {}) =>
  activity(o.dryRun ? 'Estimating savings' : 'Compacting storage', 'compact', { flags: { 'dry-run': on(o.dryRun) } });

// ---------- pareto ----------

export interface RunParetoInput {
  runId?: string;
  suites?: string;
  profiles?: string;
  driver?: string;
  governedMcpUrl?: string;
  maxTasks?: number;
}

export const runPareto = (o: RunParetoInput = {}) =>
  change('Pareto benchmark completed', [], 'pareto run', {
    args: o.runId ? [o.runId] : undefined,
    flags: {
      suites: o.suites,
      profiles: o.profiles,
      driver: o.driver,
      'governed-mcp-url': o.governedMcpUrl,
      'max-tasks': o.maxTasks,
    },
    timeoutSeconds: EVIDENCE_TIMEOUT_SECONDS,
  });
