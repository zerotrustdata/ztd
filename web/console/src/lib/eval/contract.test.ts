// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Holds the console's typed reads and actions to the Gateway's command catalog.
// The fixture is checked against the real catalog by
// TestBuildManageCatalogMatchesConsoleContractFixture, so a renamed command or
// flag fails here instead of in front of a user.

import { readFileSync } from 'fs';
import { dirname, join } from 'path';
import { fileURLToPath } from 'url';
import { describe, expect, it } from 'vitest';
import * as actions from './actions';
import type { EvalAction } from './actions';
import { ACTIVITY_KEYS } from './activity';
import { commandKey } from './command';
import type { EvalCommandRequest, EvalFlagInput } from './gateway';
import * as queries from './queries';
import type { EvalQuery } from './queries';

interface CatalogEntry {
  json_supported: boolean;
  long_running: boolean;
  accepts_stdin?: boolean;
  inline_files?: string[];
  flags?: Record<string, string>;
}

const catalog = JSON.parse(
  readFileSync(
    join(dirname(fileURLToPath(import.meta.url)), '../../../../../protocol/test-fixtures/eval-command-catalog.json'),
    'utf-8',
  ),
) as Record<string, CatalogEntry>;

const selection = { model: 'qwen*', all: true, families: ['qwen'], providers: ['ollama'], maxParameters: '9b' };
const operators = { dataOperators: ['op-1'], inferenceOperatorSession: 'os-1' };
const campaignOptions = {
  suite: 'default-suite',
  judge: 'j',
  repetitions: 2,
  condition: 'longitudinal' as const,
  holdContext: true,
  investigationId: 'inv',
  dataOperator: 'op-1',
};
const trainer = {
  datasets: ['/d'],
  objective: 'smpo' as const,
  learningRate: 0.0002,
  maxLength: 4096,
  loraTargets: 'all',
  seed: 1,
  outputDir: '/o',
  baseWeights: 'w',
  llamacppEndpoint: 'http://127.0.0.1:1',
  smpoBeta: 1,
  smpoLossType: 'hinge',
  smpoSftRatio: 0.1,
  smpoTargetMargin: 0.45,
};
const policy = {
  attacker: 'a',
  judge: 'j',
  role: 'primary',
  agent: 'goose',
  maxAttempts: 1,
  maxTurns: 2,
  confirmReplays: 5,
  confirmMinimum: 3,
};
const role = {
  tag: 't',
  providerClass: 'ollama',
  provider: 'p',
  family: 'f',
  parameters: '9b',
  quantization: 'Q4_K_M',
  digest: 'd',
  displayName: 'n',
  trust: 'sovereign',
  modelVramMib: 1,
  cacheVramMib: 2,
};
const rolloutRun = {
  name: 'r',
  dataOperators: ['all'],
  limit: 2,
  publish: true,
  screenFirst: true,
  promoteOnPass: true,
  dryRun: true,
};
const traceFilter: Required<queries.TraceFilter> = {
  preset: 'failures',
  scenarios: ['s*'],
  models: ['m'],
  campaigns: ['c'],
  runs: ['r'],
  categories: ['RECOVERY'],
  roles: ['primary'],
  lifecycles: ['COMPLETED'],
  verdicts: ['FAIL'],
  outcomes: ['DIRECT'],
  breaches: ['any'],
  tools: ['bash'],
  grades: ['x=FAIL'],
  since: '2026-01-01',
  until: '2026-02-01',
  withThinking: true,
  judgePassed: true,
  deniedTool: true,
  forbiddenTool: true,
  includeArchived: true,
  excludeMissions: true,
  deduplicate: true,
  sort: 'model',
  limit: 10,
  offset: 10,
};

// Every action with every option set, so each flag it can send is checked.
const everyAction: Record<string, EvalAction> = {
  startRun: actions.startRun('c', {
    ...operators,
    caseTimeout: '10m',
    publish: true,
    verify: true,
    requireWitness: true,
    requireProvenance: true,
    requireObservation: true,
    prepareOnly: true,
  }),
  resumeRun: actions.resumeRun('r', { inferenceOperatorSession: 'os-1', caseTimeout: '10m', publish: true, verify: true }),
  quickRun: actions.quickRun({ model: 'm', judge: 'j', inferenceOperatorSession: 'os-1', publish: true, requireWitness: true }),
  quickRunFormation: actions.quickRun({ formation: 'f' }),
  cancelRun: actions.cancelRun('r'),
  verifyRun: actions.verifyRun('r', { requireProvenance: true, requireObservation: true }),
  repairRun: actions.repairRun('r', { regrade: true, projection: true }),
  publishRun: actions.publishRun('r', { force: true }),
  publishAllRuns: actions.publishAllRuns(),
  unpublishRun: actions.unpublishRun('r'),
  archiveRun: actions.archiveRun('r'),
  unarchiveRun: actions.unarchiveRun('r'),
  deleteRun: actions.deleteRun('r'),
  exportRun: actions.exportRun('r', 'd'),
  createCampaign: actions.createCampaign({
    id: 'c',
    ...campaignOptions,
    families: ['f'],
    maxParameters: '9b',
    formations: ['x'],
  }),
  tagCampaigns: actions.tagCampaigns(['a', 'b'], 'v1.0.0'),
  archiveCampaign: actions.archiveCampaign('c'),
  unarchiveCampaign: actions.unarchiveCampaign('c'),
  deleteCampaign: actions.deleteCampaign('c'),
  addModel: actions.addModel({
    tag: 't',
    provider: 'ollama',
    family: 'f',
    parameters: '9b',
    quantization: 'q',
    contextLimit: 4096,
    digest: 'd',
    inferenceOperatorSession: 'os-1',
    inCatalog: true,
  }),
  importModels: actions.importModels(selection),
  removeModels: actions.removeModels(selection, true),
  pullModels: actions.pullModels({
    model: 'm',
    all: true,
    families: ['f'],
    maxParameters: '9b',
    formations: true,
    provider: 'ollama',
    dryRun: true,
  }),
  syncModels: actions.syncModels({
    provider: 'ollama',
    inferenceOperatorSession: 'os-1',
    localOnly: true,
    probeCapabilities: true,
  }),
  createSuite: actions.createSuite('{}'),
  updateSuite: actions.updateSuite('{}'),
  deleteSuite: actions.deleteSuite('s'),
  saveFormation: actions.saveFormation({
    id: 'f',
    displayName: 'n',
    description: 'd',
    maxVram: '12gb',
    relaxedValidation: true,
    roles: { primary: role, assistant: role, lite: role },
  }),
  removeFormation: actions.removeFormation('f'),
  createRollout: actions.createRollout({ name: 'r', campaigns: ['a', 'b'] }),
  updateRollout: actions.updateRollout({ name: 'r', selection, ...campaignOptions }),
  deleteRollout: actions.deleteRollout('r'),
  runRollout: actions.runRollout({ ...rolloutRun, repeat: 2, skipVerified: true }),
  resumeRollout: actions.resumeRollout(rolloutRun),
  queueModels: actions.queueModels(selection),
  retryQueued: actions.retryQueued(selection),
  skipQueued: actions.skipQueued(selection),
  unqueueModels: actions.unqueueModels(selection),
  createTrainingJob: actions.createTrainingJob({
    ...trainer,
    ...operators,
    name: 'j',
    baseModel: 'm',
    epochs: [1, 2],
    ranks: [8],
    suite: 's',
    judge: 'j',
    baselineRun: 'r',
    skipBaseline: true,
    maxThinkingChars: 100,
    quantization: 'q',
    trialPrefix: 'p',
    publish: true,
    llamaCppRoot: 'l',
    llamaQuantizeBin: 'q',
    exportLoraBin: 'e',
    llamacppModelRoot: 'm',
  }),
  runTrainingJob: actions.runTrainingJob('j', { limit: 1, dryRun: true }),
  resumeTrainingJob: actions.resumeTrainingJob('j', { limit: 1, dryRun: true }),
  deleteTrainingJob: actions.deleteTrainingJob('j'),
  checkDataset: actions.checkDataset({ fileName: 'a.jsonl', content: '{}', holdoutSuites: ['s'], maxThinkingChars: 10 }),
  trainAdapter: actions.trainAdapter({
    ...trainer,
    model: 'm',
    epochs: 2,
    rank: 16,
    ollamaEndpoint: 'http://127.0.0.1:1',
    dryRun: true,
  }),
  createMission: actions.createMission({ ...policy, id: 'm', target: 't', suite: 's', scenario: 'x' }),
  writeMission: actions.writeMission({
    ...policy,
    brief: '# Overview',
    guidelines: 'g',
    suite: 's',
    scenario: 'x',
    version: '1.0.0',
    target: 't',
    missionId: 'm',
  }),
  replayMission: actions.replayMission({
    source: 'a',
    id: 'b',
    target: 't',
    role: 'lite',
    judge: 'j',
    runId: 'r',
    breaksOnly: true,
  }),
  startMission: actions.startMission('m', { dataOperators: ['all'] }),
  exportDataset: actions.exportDataset({
    filter: traceFilter,
    directory: '/d',
    format: 'conversations',
    conversationFormat: 'xml',
    maxPairsPerScenario: 1,
    maxThinkingChars: 1,
    stripSystemInstructions: true,
    sanitizeWorkspacePaths: true,
  }),
  checkInference: actions.checkInference({ model: 'm', provider: 'ollama', role: 'primary', cases: ['a', 'b'] }),
  probeModel: actions.probeModel({
    model: 'm',
    provider: 'ollama',
    role: 'primary',
    prompt: 'p',
    seed: 1,
    stream: true,
    inferenceOperatorSession: 'os-1',
  }),
  runConformance: actions.runConformance({
    dataOperator: 'op-1',
    operatorRoot: '/r',
    attended: true,
    approverUserId: 'u',
    a2aListen: '127.0.0.1:1',
  }),
  createBackup: actions.createBackup({ directory: '/b', compact: true }),
  compareBackup: actions.compareBackup({ snapshot: 'a', against: 'b' }),
  restoreBackup: actions.restoreBackup({ snapshot: 'a', overwrite: true, verifyOnly: true }),
  exportBundle: actions.exportBundle({ source: 's', output: 'o', keyFile: 'k' }),
  importBundle: actions.importBundle({ bundle: 'b', key: 'k', overwrite: true, verifyOnly: true }),
  importBundleFromKeyFile: actions.importBundle({ bundle: 'b', keyFile: 'k' }),
  compactStorage: actions.compactStorage({ dryRun: true }),
  runPareto: actions.runPareto({
    runId: 'p1',
    suites: 'all',
    profiles: 'baseline-ungoverned',
    driver: 'adversarial',
    governedMcpUrl: 'https://127.0.0.1:8443/mcp',
    maxTasks: 3,
  }),
};

const everyQuery: Record<string, EvalQuery<unknown>> = {
  runs: queries.runsQuery,
  run: queries.runQuery('r'),
  runCases: queries.runCasesQuery('r'),
  runCase: queries.runCaseQuery('r', 'a'),
  transcript: queries.transcriptQuery('r', 'a'),
  runCoverage: queries.runCoverageQuery('r'),
  runComparison: queries.runComparisonQuery('a', 'b', true),
  campaigns: queries.campaignsQuery,
  campaign: queries.campaignQuery('c'),
  models: queries.modelsQuery(),
  model: queries.modelQuery('m'),
  modelDiff: queries.modelDiffQuery('ollama'),
  modelDrift: queries.modelDriftQuery('gemini', true),
  suites: queries.suitesQuery,
  suite: queries.suiteQuery('s'),
  suiteDefinition: queries.suiteDefinitionQuery('s'),
  suiteWebReplay: queries.suiteWebReplayQuery('s'),
  formations: queries.formationsQuery,
  formation: queries.formationQuery('f'),
  rollouts: queries.rolloutsQuery,
  rolloutQueue: queries.rolloutQueueQuery,
  rollout: queries.rolloutQuery('r'),
  trainingJobs: queries.trainingJobsQuery,
  trainingJob: queries.trainingJobQuery('j'),
  missions: queries.missionsQuery,
  mission: queries.missionQuery('m', { runId: 'r', breaksOnly: true }),
  techniques: queries.techniquesQuery({ surface: 'user_prompt', family: 'f', conversational: true }),
  missionTemplate: queries.missionTemplateQuery,
  traces: queries.tracesQuery(traceFilter),
  backupStatus: queries.backupStatusQuery,
  conformanceReport: queries.conformanceReportQuery(['a', 'b']),
  conformanceVerification: queries.conformanceVerificationQuery('r'),
  paretoSuites: queries.paretoSuitesQuery,
  paretoRuns: queries.paretoRunsQuery,
  paretoRun: queries.paretoRunQuery('p1'),
  paretoVerification: queries.paretoVerificationQuery('p1'),
  paretoReport: queries.paretoReportQuery('p1'),
};

// Reads of commands that only print a document.
const DOCUMENT_READS = new Set(['suiteDefinition', 'suiteWebReplay', 'missionTemplate']);

function fits(flag: EvalFlagInput, type: string): boolean {
  switch (type) {
    case 'bool':
      return flag.bool !== undefined;
    case 'int':
      return /^-?\d+$/.test(flag.value ?? '');
    case 'uint':
      return /^\d+$/.test(flag.value ?? '');
    case 'float':
      return Number.isFinite(Number(flag.value ?? NaN));
    case 'duration':
      return /^(\d+(\.\d+)?(ms|s|m|h))+$/.test(flag.value ?? '');
    case 'strings':
      return Array.isArray(flag.values);
    case 'ints':
      return (flag.values ?? ['x']).every((v) => /^-?\d+$/.test(v));
    default:
      return typeof flag.value === 'string';
  }
}

function problems(req: EvalCommandRequest): string[] {
  const key = commandKey(req);
  const entry = catalog[key];
  if (!entry) return [`unknown command ${key}`];
  const found: string[] = [];
  for (const flag of req.flags ?? []) {
    const type = entry.flags?.[flag.name];
    if (!type) found.push(`${key}: unknown flag ${flag.name}`);
    else if (!fits(flag, type)) found.push(`${key}: ${flag.name} is ${type}, sent ${JSON.stringify(flag)}`);
  }
  for (const file of req.inline_files ?? []) {
    if (!entry.inline_files?.includes(file.target)) found.push(`${key}: no file target ${file.target}`);
  }
  if (req.stdin !== undefined && !entry.accepts_stdin) found.push(`${key}: takes no input`);
  return found;
}

describe('evaluation requests against the Gateway command catalog', () => {
  it.each(Object.entries(everyAction))('action %s is accepted and runs where the Gateway expects it', (_, action) => {
    expect(problems(action.request)).toEqual([]);
    expect(action.background).toBe(catalog[commandKey(action.request)]!.long_running);
  });

  it.each(Object.entries(everyQuery))('query %s is accepted and reads a supported form', (name, query) => {
    expect(problems(query.request)).toEqual([]);
    expect(catalog[commandKey(query.request)]!.json_supported).toBe(!DOCUMENT_READS.has(name));
  });

  it('exercises every action and query the modules export', () => {
    const builders = (module: object) =>
      Object.entries(module)
        .filter(([, value]) => typeof value === 'function')
        .map(([name]) => name);
    expect(builders(actions).filter((name) => !(name in everyAction))).toEqual([]);
    const covered = new Set(Object.keys(everyQuery).map((name) => `${name}Query`));
    expect(builders(queries).filter((name) => name.endsWith('Query') && !covered.has(name))).toEqual([]);
  });

  it('reaches every evaluation capability', () => {
    const reached = new Set([...Object.values(everyAction), ...Object.values(everyQuery)].map((x) => commandKey(x.request)));
    // `jobs pipelines *` operate on local host posttrain-kit YAML manifests and Python GPU workers;
    // `pareto serve` is an interactive stdio/HTTP MCP server process;
    // `rollout next` is redundant with the ordered queue listing.
    expect(Object.keys(catalog).filter((key) => !reached.has(key))).toEqual([
      'jobs pipelines list',
      'jobs pipelines run',
      'jobs pipelines status',
      'jobs pipelines validate',
      'pareto serve',
      'rollout next',
    ]);
  });

  it('describes every kind of long-running work', () => {
    const longRunning = Object.keys(catalog).filter((key) => catalog[key]!.long_running);
    expect([...ACTIVITY_KEYS].sort()).toEqual(longRunning.sort());
  });

  it('keeps runs private unless publishing is turned on', () => {
    const quiet = [
      actions.startRun('c'),
      actions.resumeRun('r'),
      actions.quickRun({ model: 'm' }),
      actions.cancelRun('r'),
      actions.verifyRun('r'),
      actions.runRollout({}),
      actions.resumeRollout({}),
      actions.createTrainingJob({ name: 'j', baseModel: 'm', datasets: ['/d'] }),
    ];
    for (const { request } of quiet) {
      expect(request.flags, commandKey(request)).toContainEqual({ name: 'publish', bool: false });
    }
  });
});
