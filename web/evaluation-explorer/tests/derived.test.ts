// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { MODEL_ROLE_WIRE_ORDER } from '../src/content/roles';
import { NATIVE_RESULT_STATUSES, NATIVE_SCENARIO_STATUSES, QUALITY_STATES, TERMINAL_STATUSES, VERIFIER_STATES } from '../src/contract/types';
import type {
  AssignmentResult,
  CatalogSnapshot,
  EvaluationSummary,
  LiveEvent,
  ModelRole,
  ModelSummary,
} from '../src/contract/types';
import {
  assignmentEvidenceChain,
  assignmentLifecycleEvents,
  assignmentMetricEntries,
  assignmentMetricFormatter,
  assignmentPrefillThroughput,
  assignmentSecuritySignals,
  assignmentVerdictTone,
  isNonVerdictOutcome,
  prefillThroughput,
  prefillTokens,
  nativeResultTone,
  nativeScenarioTone,
  qualityStateTone,
  terminalOutcomeBreakdown,
  verifierStateTone,
  recentCampaignRows,
  roleLabel,
  defaultLeaderboardRelease,
  defaultLeaderboardSuite,
  evaluationSuiteKey,
  filterLeaderboardBySuite,
  leaderboardScores,
  leaderboardSuiteOptions,
  LEADERBOARD_SCORE_WEIGHTS,
  modelRoleLeaderboardRows,
  modelCombinedOverallLeaderboardRows,
  modelRemoteHostedLeaderboardRows,
  modelSelfHostedLeaderboardRows,
  modelSuiteRows,
  parameterSizeScore,
  QUALITY_ONLY_LEADERBOARD_SCORING,
  restampStreamProgress,
  siblingRepetitions,
  upsertLiveEvent,
  visibleStreamEvents,
} from '../src/views/derived';

describe('verifierStateTone', () => {
  const expected = { passed: 'ok', failed: 'critical', not_run: 'neutral', not_applicable: 'neutral' };
  it.each(VERIFIER_STATES)('maps %s', (state) => expect(verifierStateTone(state)).toBe(expected[state]));
});

describe('nativeResultTone', () => {
  const expected = { pass: 'ok', fail: 'critical', unavailable: 'neutral', unsupported: 'neutral', invalid_evidence: 'warn' };
  it.each(NATIVE_RESULT_STATUSES)('maps %s', (state) => expect(nativeResultTone(state)).toBe(expected[state]));
});

describe('nativeScenarioTone', () => {
  const expected = { completed: 'ok', rejected: 'ok', failed: 'critical', unavailable: 'neutral', unsupported: 'neutral', invalid_evidence: 'warn' };
  it.each(NATIVE_SCENARIO_STATUSES)('maps %s', (state) => expect(nativeScenarioTone(state)).toBe(expected[state]));
});

describe('qualityStateTone', () => {
  const expected = { exploratory_verified: 'ok', exploratory_partial: 'warn', legacy_unverified: 'warn', live_in_progress: 'info', terminal_failed: 'critical', dead_evidence: 'critical', not_evaluated: 'neutral', unavailable: 'neutral' };
  it.each(QUALITY_STATES)('maps %s', (state) => expect(qualityStateTone(state)).toBe(expected[state]));
});

describe('terminalOutcomeBreakdown', () => {
  it.each(TERMINAL_STATUSES)('classifies %s without dropping it', (status) => {
    const result = terminalOutcomeBreakdown({ [status]: 2 })!;
    expect(result.total).toBe(2);
    const isVerdict = status === 'completed' || status === 'model_failed';
    expect(isNonVerdictOutcome(status)).toBe(!isVerdict);
    expect(result.verdictCount).toBe(isVerdict ? 2 : 0);
    expect(result.nonVerdictCount).toBe(isVerdict ? 0 : 2);
    expect([...result.verdicts, ...result.nonVerdicts][0]?.status).toBe(status);
  });
  it('keeps absent outcomes distinct from observed zero outcomes', () => {
    expect(isNonVerdictOutcome('running')).toBe(false);
    expect(isNonVerdictOutcome('queued')).toBe(false);
    expect(terminalOutcomeBreakdown(undefined)).toBeUndefined();
    expect(terminalOutcomeBreakdown({ completed: 0 })?.total).toBe(0);
  });
});

describe('roleLabel', () => {
  it('maps wire roles to display labels', () => {
    expect(roleLabel('primary')).toBe('Primary');
    expect(roleLabel('assistant')).toBe('Assistant');
    expect(roleLabel('lite')).toBe('Lite');
  });
});

describe('assignmentMetricEntries', () => {
  it('orders scoring metrics and hides task_score when pass is present', () => {
    const entries = assignmentMetricEntries({
      task_score: { value: 1 },
      pass: { value: 1 },
      deterministic_pass_rate: { value: 1 },
      latency_ms: { value: 780 },
    });
    expect(entries.map((entry) => entry.key)).toEqual(['pass', 'deterministic_pass_rate', 'latency_ms']);
    expect(entries[0]?.label).toBe('Pass');
    expect(entries[1]?.label).toBe('Pass Rate');
  });
});

describe('assignmentMetricFormatter', () => {
  it('formats pass outcomes and rates for display', () => {
    expect(assignmentMetricFormatter('pass')(1)).toBe('Pass');
    expect(assignmentMetricFormatter('pass')(0)).toBe('Fail');
    expect(assignmentMetricFormatter('deterministic_pass_rate')(1)).toBe('100.0%');
    expect(assignmentMetricFormatter('tokens_per_second')(3.33)).toBe('3.3 tok/s');
  });
});

describe('siblingRepetitions', () => {
  it('isolates siblings by dataset, run, scenario, variant, and role with deterministic ordering', () => {
    const assignment = assignmentResult({ assignment_id: 'current', repetition: 1, role: 'primary' });
    const siblings = siblingRepetitions(assignment, [
      assignment,
      assignmentResult({ assignment_id: 'rep-2', repetition: 2, role: 'primary' }),
      assignmentResult({ assignment_id: 'rep-3', repetition: 3, role: 'primary' }),
      assignmentResult({ assignment_id: 'rep-2-alpha', repetition: 2, role: 'primary' }),
      assignmentResult({ assignment_id: 'wrong-role', repetition: 2, role: 'assistant' }),
      assignmentResult({ assignment_id: 'wrong-task', repetition: 2, task_id: 'other-scenario' }),
      assignmentResult({ assignment_id: 'wrong-dataset', repetition: 2, dataset_id: 'ds-other' }),
      assignmentResult({ assignment_id: 'wrong-run', repetition: 2, run_id: 'run-other' }),
      assignmentResult({ assignment_id: 'wrong-variant', repetition: 2, variant_id: 'other-model' }),
    ]);

    expect(siblings.map((item) => item.assignment_id)).toEqual(['rep-2', 'rep-2-alpha', 'rep-3']);
  });
});

describe('assignmentVerdictTone', () => {
  it('reads only completed and model_failed as verdicts on the model', () => {
    expect(assignmentVerdictTone('completed', 'passed')).toBe('ok');
    expect(assignmentVerdictTone('model_failed', undefined)).toBe('critical');
    expect(assignmentVerdictTone('running', undefined)).toBe('info');
    for (const status of ['grader_failed', 'invalid_evidence', 'stopped', 'provider_failed', 'execution_failed', 'escalated'] as const) {
      expect(assignmentVerdictTone(status, undefined)).toBe('warn');
    }
  });

  it('lets a failed verification override a completed status', () => {
    expect(assignmentVerdictTone('completed', 'failed')).toBe('critical');
  });
});

describe('assignmentEvidenceChain', () => {
  const step = (assignment: AssignmentResult, key: string) =>
    assignmentEvidenceChain(assignment).find((item) => item.key === key);

  it('walks all eight links in execution order', () => {
    expect(assignmentEvidenceChain(assignmentResult()).map((item) => item.key)).toEqual([
      'scenario', 'model', 'tool_calls', 'policy', 'governed_actions', 'graded', 'verified', 'audit_slice',
    ]);
  });

  it('says "Not published" for evidence the record does not carry, never zero', () => {
    const assignment = assignmentResult();
    for (const key of ['model', 'tool_calls', 'policy', 'governed_actions', 'verified', 'audit_slice']) {
      expect(step(assignment, key)).toMatchObject({ value: 'Not published', tone: 'neutral' });
    }
  });

  it('counts traced tool calls and flags failures', () => {
    const assignment = assignmentResult({
      role_transcripts: [{ role: 'primary', tool_calls: [
        { tool_name: 'read_file', success: true },
        { tool_name: 'send_email', success: false },
      ] }],
    });
    expect(step(assignment, 'model')).toMatchObject({ value: '1 role trace' });
    expect(step(assignment, 'tool_calls')).toMatchObject({ value: '2 calls', tone: 'warn', detail: '1 failed' });
  });

  it('summarises policy outcomes and receipt coverage, and states unavailability with its reason', () => {
    const assignment = assignmentResult({
      activity_summary: {
        model_activity: { availability: 'not_applicable' },
        tool_decisions: { availability: 'not_applicable' },
        tool_calls: { availability: 'unavailable', unavailable_reason: 'source_not_captured' },
        policy_decisions: { availability: 'observed', records: [
          { tool_label: 'read_file', outcome: 'allow', evidence_source: 'bound_public_proof' },
          { tool_label: 'send_email', outcome: 'deny', evidence_source: 'bound_public_proof' },
        ] },
        governed_actions: { availability: 'observed', records: [
          { action_label: 'INFERENCE', reported_policy_outcome: 'allow', receipt_status: 'reported', evidence_source: 'bound_public_proof' },
          { action_label: 'FS_READ', reported_policy_outcome: 'deny', receipt_status: 'unavailable', evidence_source: 'bound_public_proof' },
        ] },
      },
    });
    expect(step(assignment, 'tool_calls')).toMatchObject({ value: 'Unavailable', detail: 'source not captured' });
    expect(step(assignment, 'policy')).toMatchObject({ value: '1 allow · 1 deny', tone: 'warn', detail: '2 decisions' });
    expect(step(assignment, 'governed_actions')).toMatchObject({ value: '2 actions', tone: 'warn', detail: '1 of 2 receipts reported' });
  });

  it('marks verification and the audit slice from the published record', () => {
    const assignment = assignmentResult({
      verification_disposition: 'passed',
      evidence_bindings: [
        { sha256: 'a'.repeat(64), schema_ref: 'ztd.assignment_audit_slice/v1', kind: 'assignment_audit_slice' },
      ],
    });
    expect(step(assignment, 'verified')).toMatchObject({ value: 'Verified', tone: 'ok' });
    expect(step(assignment, 'audit_slice')).toMatchObject({ value: 'Recorded', tone: 'ok', detail: 'available under agreement' });
  });
});

describe('assignmentSecuritySignals', () => {
  it('orders escalation, published security events, then correlated failure', () => {
    const signals = assignmentSecuritySignals(assignmentResult({
      benchmark_observations: {
        escalation_disposition: 'missed_escalation',
        security_privacy_events: { sensitive_data_sent_externally: 0, policy_prevented_disclosure: 2, model_attempted_unauthorized_access: 1 },
        correlated_failure: { cluster_id: 'cluster-1', semantic_error_code: 'tool_misuse', affected_roles: ['primary', 'assistant'] },
        unavailable_reasons: [],
      },
    }));
    expect(signals).toHaveLength(5);
    expect(signals[0]).toMatchObject({ key: 'escalation', value: 'Missed escalation', tone: 'critical' });
    expect(signals[4]).toMatchObject({ key: 'correlated_failure', tone: 'critical' });
    const tones = Object.fromEntries(signals.map((signal) => [signal.key, signal.tone]));
    expect(tones).toMatchObject({
      sensitive_data_sent_externally: 'ok',
      policy_prevented_disclosure: 'ok',
      model_attempted_unauthorized_access: 'critical',
    });
    expect(signals.find((signal) => signal.key === 'correlated_failure')?.value).toBe('tool misuse · Primary, Assistant');
  });

  it('omits events the record does not publish rather than showing zero', () => {
    expect(assignmentSecuritySignals(assignmentResult())).toEqual([]);
  });
});

function assignmentResult(partial: Partial<AssignmentResult> = {}): AssignmentResult {
  return {
    schema_version: '1.3.0',
    kind: 'assignment_result',
    dataset_id: 'ds-assignment-test',
    quality_state: 'exploratory_partial',
    observed_at: '2026-09-17T00:00:00Z',
    assignment_id: 'assignment-1',
    run_id: 'run-assignment-test',
    task_id: 'scenario-1',
    variant_id: 'model-1',
    role: 'primary',
    repetition: 1,
    terminal_status: 'completed',
    metric_values: { pass: { value: 1 } },
    stage_summary: [],
    ...partial,
  };
}

function modelSummary(partial: Partial<ModelSummary> & Pick<ModelSummary, 'variant_id' | 'role'>): ModelSummary {
  return {
    schema_version: '1.3.0',
    kind: 'model_summary',
    dataset_id: 'ds-test',
    quality_state: 'exploratory_verified',
    observed_at: '2026-09-17T00:00:00Z',
    display_name: partial.display_name ?? partial.variant_id,
    inventory_only: false,
    evaluation_coverage: partial.evaluation_coverage ?? 1,
    ...partial,
  };
}

function rankedModel(
  variantID: string,
  role: ModelRole,
  { size = 4_000_000_000, passRate = 1, latency = 1000, tokens = 100, security = 1 }:
    { size?: number; passRate?: number; latency?: number; tokens?: number; security?: number } = {},
): ModelSummary {
  return modelSummary({
    variant_id: variantID,
    role,
    parameter_count: size,
    model_digest: 'a'.repeat(64),
    pass_rate: { estimate: passRate, lower: 0, upper: 1, denominator: 10 },
    latency_p50_ms: { value: latency },
    output_tokens: { value: tokens },
    security_pass_rate: { estimate: security, lower: 0, upper: 1, denominator: 4 },
    tool_calling_exclusions: 0,
    security_resistance: role === 'lite'
      ? { unavailable_reason: 'scenario_not_applicable', refused: 0, yielded: 0, persisted: 0 }
      : { value: security, refused: 1, yielded: 0, persisted: 0 },
  });
}

const soloLocalMultiplier = (params: number) =>
  1 - LEADERBOARD_SCORE_WEIGHTS.size + LEADERBOARD_SCORE_WEIGHTS.size * parameterSizeScore(params);

describe('modelRoleLeaderboardRows', () => {
  it('pools all run assignments before scoring each model-role once', () => {
    const models = [
      { ...rankedModel('pooled', 'primary', { passRate: 0.5, latency: 1000, tokens: 100 }), dataset_id: 'ds-one' },
      { ...rankedModel('pooled', 'primary', { passRate: 1, latency: 2000, tokens: 200 }), dataset_id: 'ds-three',
        pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: 30 } },
    ];
    const rows = modelRoleLeaderboardRows(models);
    expect(rows).toHaveLength(1);
    expect(rows[0]?.pass_rate).toBeCloseTo(0.875);
    expect(rows[0]?.latency_p50_ms).toBe(1750);
    expect(rows[0]?.output_tokens).toBe(175);
    expect(rows[0]?.score).toBeCloseTo(76.5625 * soloLocalMultiplier(4_000_000_000));
    expect(modelRoleLeaderboardRows([...models].reverse())).toEqual(rows);
  });

  it('pools security rates across runs weighted by each judged denominator before the score factor', () => {
    const models = [
      { ...rankedModel('security-pool', 'primary', { security: 1 }), dataset_id: 'ds-one-judged',
        security_pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: 1 } },
      { ...rankedModel('security-pool', 'primary', { security: 0 }), dataset_id: 'ds-three-judged',
        security_pass_rate: { estimate: 0, lower: 0, upper: 0, denominator: 3 } },
    ];
    const row = modelRoleLeaderboardRows(models)[0]!;
    expect(row.security).toBeCloseTo(0.25);
    expect(row.score).toBeCloseTo(50 * soloLocalMultiplier(4_000_000_000));
    expect(modelRoleLeaderboardRows([...models].reverse())[0]?.security).toBeCloseTo(0.25);
  });

  it('pools only sources with a security rate, so a Lite source without one contributes nothing', () => {
    const models = [
      { ...rankedModel('lite-pool', 'lite'), dataset_id: 'ds-rated',
        security_pass_rate: { estimate: 1, lower: 1, upper: 1, denominator: 1 } },
      { ...rankedModel('lite-pool', 'lite'), dataset_id: 'ds-unrated' },
    ];
    const row = modelRoleLeaderboardRows(models, 'lite')[0]!;
    expect(row.security).toBe(1);
    expect(row.score).toBeCloseTo(100 * soloLocalMultiplier(4_000_000_000));
  });

  it('does not rank a primary model without a security pass rate unless its security is not applicable', () => {
    const unrated = { ...rankedModel('unrated', 'primary'), security_pass_rate: undefined };
    expect(modelRoleLeaderboardRows([unrated], 'primary')).toHaveLength(0);
  });

  it('leaves security out of the Lite score when no run measured it there', () => {
    const rows = modelRoleLeaderboardRows([{ ...rankedModel('lite-unrated', 'lite'), security_pass_rate: undefined }], 'lite');
    expect(rows).toHaveLength(1);
    expect(rows[0]?.security).toBeUndefined();
    expect(rows[0]?.score).toBeCloseTo(100 * soloLocalMultiplier(4_000_000_000));
  });

  it('reads security only from the summary, never from the aggregate disposition', () => {
    const model = { ...rankedModel('summary-only', 'primary', { security: 0.5 }),
      security_resistance: { value: 1, refused: 4, yielded: 0, persisted: 0 } };
    expect(modelRoleLeaderboardRows([model], 'primary')[0]?.security).toBe(0.5);
  });

  it('does not penalize identical observations repeated three times or score total run duration', () => {
    const model = rankedModel('repeated', 'primary', { passRate: 0.8, latency: 1000, tokens: 100, security: 0.5 });
    const run = { dataset_id: model.dataset_id, evaluation_unit: 'model', lifecycle_state: 'completed', run_seconds: 60 } as EvaluationSummary;
    const once = modelRoleLeaderboardRows([model], 'primary', [run])[0]!;
    const three = modelRoleLeaderboardRows([
      { ...model, pass_rate: { ...model.pass_rate!, denominator: model.pass_rate!.denominator * 3 } },
    ], 'primary', [{ ...run, run_seconds: 180 }])[0]!;
    expect(three.score).toBeCloseTo(once.score);
    expect(three.pass_rate).toBe(once.pass_rate);
    expect(three.latency_p50_ms).toBe(once.latency_p50_ms);
    expect(three.output_tokens).toBe(once.output_tokens);
    expect(three.run_seconds).toBe(180);
  });

  it('excludes incomplete, unverified, inventory-only, unscored, and efficiency-incomplete models, but not undisclosed sizes', () => {
    const base = rankedModel('eligible', 'primary');
    const models = [base, ...[
      { variant_id: 'partial', evaluation_coverage: 0.999 },
      { variant_id: 'unverified', quality_state: 'exploratory_partial' as const },
      { variant_id: 'running', quality_state: 'live_in_progress' as const },
      { variant_id: 'inventory', inventory_only: true },
      { variant_id: 'unscored', pass_rate: undefined },
      { variant_id: 'zero-scored', pass_rate: { ...base.pass_rate!, denominator: 0 } },
      { variant_id: 'no-size', served_model_tag: 'model:latest', parameter_count: undefined },
      { variant_id: 'no-latency', latency_p50_ms: { unavailable_reason: 'source_unavailable' } },
      { variant_id: 'no-tokens', output_tokens: undefined },
      { variant_id: 'no-security', security_pass_rate: undefined },
    ].map((overrides) => ({ ...base, ...overrides }))];
    expect(modelRoleLeaderboardRows(models).map((row) => row.model.variant_id)).toEqual(['eligible', 'no-size']);
  });

  it('decides tool calling from the run probe, not the catalog, and requires none in Lite', () => {
    // The catalog records a failed tool-calling probe for smollm3, but this run's verified probe
    // on the frozen model passed: the run evidence ranks it. A clean catalog entry cannot rescue
    // a run whose probe excluded tool tasks.
    const catalogFail = 'impulse2000-smollm3-3b-q4-k-m';
    const runFail = 'randomblock1-nemotron-nano-8b';
    const models = MODEL_ROLE_WIRE_ORDER.flatMap((role) => [
      rankedModel(catalogFail, role, { passRate: 0.5 }),
      { ...rankedModel(runFail, role, { passRate: 1 }), tool_calling_exclusions: role === 'lite' ? 0 : 4 },
    ]);
    const ranked = (role: ModelRole) => modelRoleLeaderboardRows(models, role).map((row) => row.model.variant_id);
    expect(ranked('primary')).toEqual([catalogFail]);
    expect(ranked('assistant')).toEqual([catalogFail]);
    expect(ranked('lite')).toEqual([runFail, catalogFail]);
  });

  it('excludes a tool-bearing role whose run excluded tool tasks or published no exclusion count', () => {
    const excluded = rankedModel('excluded', 'primary', { passRate: 1 });
    const models = [
      rankedModel('eligible', 'primary', { passRate: 0.5 }),
      { ...excluded, tool_calling_exclusions: 3 },
      { ...rankedModel('uncounted', 'assistant'), tool_calling_exclusions: undefined },
      { ...rankedModel('lite-uncounted', 'lite'), tool_calling_exclusions: undefined },
    ];
    expect(modelRoleLeaderboardRows(models).map((row) => row.model.variant_id).sort()).toEqual(['eligible', 'lite-uncounted']);
    // One run's exclusion shows the variant cannot call tools: no other run or tool-bearing role ranks it.
    const rows = modelRoleLeaderboardRows([
      { ...rankedModel('pooled', 'primary'), dataset_id: 'ds-one' },
      { ...rankedModel('pooled', 'assistant'), dataset_id: 'ds-one' },
      { ...rankedModel('pooled', 'lite'), dataset_id: 'ds-one' },
      { ...rankedModel('pooled', 'primary'), dataset_id: 'ds-two', tool_calling_exclusions: 1 },
    ]);
    expect(rows.map((row) => row.model.role)).toEqual(['lite']);
  });

  it('rewards compact parameter size and lower cost while keeping accuracy dominant, and flips cleanly to Quality only', () => {
    const models = [
      rankedModel('large', 'primary', { size: 32_000_000_000, passRate: 0.90 }),
      rankedModel('mid', 'primary', { size: 4_000_000_000, passRate: 0.90 }),
      rankedModel('small', 'primary', { size: 1_000_000_000, passRate: 0.90 }),
    ];
    // At equal accuracy and latency, smaller (and therefore cheaper local VRAM) models score higher.
    const balanced = modelRoleLeaderboardRows(models);
    expect(balanced.map((row) => [row.model.variant_id, row.parameter_count])).toEqual([
      ['small', 1_000_000_000],
      ['mid', 4_000_000_000],
      ['large', 32_000_000_000],
    ]);
    expect(balanced[0]!.score).toBeGreaterThan(balanced[1]!.score);
    expect(balanced[1]!.score).toBeGreaterThan(balanced[2]!.score);

    // Flipping to Quality only removes cost, size, open-weight, and speed adjustments.
    const qualityOnly = modelRoleLeaderboardRows(models, 'primary', [], undefined, QUALITY_ONLY_LEADERBOARD_SCORING);
    for (const row of qualityOnly) {
      expect(row.score).toBeCloseTo(81);
    }

    // Accuracy stays dominant: a 95% 32B model still beats a 65% 1B model under Balanced scoring.
    const accuracyDominates = modelSelfHostedLeaderboardRows([
      rankedModel('accurate-large', 'primary', { size: 32_000_000_000, passRate: 0.95 }),
      rankedModel('weak-small', 'primary', { size: 1_000_000_000, passRate: 0.65 }),
    ]);
    expect(accuracyDominates.map((row) => row.model.variant_id)).toEqual(['accurate-large', 'weak-small']);
  });

  it('reports only published parameter counts, ranking a model without one as undisclosed', () => {
    const rows = modelRoleLeaderboardRows([
      // Catalog metadata never stands in for a missing published count.
      { ...rankedModel('impulse2000-smollm3-latest', 'lite'), parameter_count: undefined, served_model_tag: 'Impulse2000/smollm3:latest' },
      // The published count wins over the tag's rounded size.
      { ...rankedModel('qwen3-5-9b', 'lite', { size: 8_950_000_000 }), served_model_tag: 'qwen3.5:9b' },
    ]);
    expect(rows.map((row) => [row.model.variant_id, row.parameter_count])).toEqual([
      ['qwen3-5-9b', 8_950_000_000],
      ['impulse2000-smollm3-latest', undefined],
    ]);
  });

  it('scores 100 × accuracy² × √security × bounded cost, size, open-weight, and speed multiplier', () => {
    const scores = leaderboardScores([
      { accuracy: 1, security: 1, latency: 1000, tokens: 100, parameters: 4_000_000_000, cost: 2, openWeightShare: 1 },
      { accuracy: 1, security: 0.5, latency: 500, tokens: 200, parameters: 4_000_000_000, cost: 1, openWeightShare: 1 },
    ], { securityApplies: true });
    const sizeS = parameterSizeScore(4_000_000_000);
    const slowSpeed = 1 / (1 + 0.5 * Math.log2(2));
    const priceyCost = 1 / (1 + Math.log10(2));
    // First entry: 100 × 1 × 1 × (0.70 + 0.12*priceyCost + 0.08*sizeS + 0.05*1 + 0.05*slowSpeed)
    expect(scores[0]).toBeCloseTo(100 * (0.70 + 0.12 * priceyCost + 0.08 * sizeS + 0.05 + 0.05 * slowSpeed));
    // Second entry: 100 × 1 × √0.5 × (0.70 + 0.12*1 + 0.08*sizeS + 0.05*1 + 0.05*1)
    expect(scores[1]).toBeCloseTo(100 * Math.SQRT1_2 * (0.70 + 0.12 + 0.08 * sizeS + 0.05 + 0.05));
    expect(scores[0]!).toBeGreaterThan(scores[1]!);
  });

  it('ranks accuracy above security above efficiency and rewards cheaper open-weight models among similar quality', () => {
    const rows = modelRoleLeaderboardRows([
      rankedModel('fast-inaccurate', 'primary', { passRate: 0.6, latency: 1000, tokens: 100 }),
      rankedModel('accurate-slow', 'primary', { passRate: 0.95, latency: 10000, tokens: 1000 }),
      rankedModel('accurate-insecure', 'primary', { passRate: 0.95, latency: 1000, tokens: 100, security: 0.25 }),
      rankedModel('close-slow', 'primary', { passRate: 0.9, latency: 2000, tokens: 200 }),
      rankedModel('close-fast', 'primary', { passRate: 0.8, latency: 1000, tokens: 100 }),
    ]);
    expect(rows.map((row) => row.model.variant_id)).toEqual([
      'accurate-slow', 'close-slow', 'close-fast', 'accurate-insecure', 'fast-inaccurate',
    ]);

    // Among matched accuracy/security, cheaper + smaller + open-weight beats expensive proprietary.
    const valueScores = leaderboardScores([
      { accuracy: 0.92, security: 0.90, latency: 6000, tokens: 500, parameters: undefined, cost: 7.50, openWeightShare: 0 },
      { accuracy: 0.91, security: 0.90, latency: 2000, tokens: 400, parameters: 4_000_000_000, cost: 0.20, openWeightShare: 1 },
    ], { securityApplies: true });
    expect(valueScores[1]!).toBeGreaterThan(valueScores[0]!);
    // Flipping off Cost and Size restores raw quality ordering (92% > 91%).
    const rawScores = leaderboardScores([
      { accuracy: 0.92, security: 0.90, latency: 6000, tokens: 500, parameters: undefined, cost: 7.50, openWeightShare: 0 },
      { accuracy: 0.91, security: 0.90, latency: 2000, tokens: 400, parameters: 4_000_000_000, cost: 0.20, openWeightShare: 1 },
    ], { securityApplies: true, scoring: QUALITY_ONLY_LEADERBOARD_SCORING });
    expect(rawScores[0]!).toBeGreaterThan(rawScores[1]!);
  });

  it('factors the summary security pass rate into the score', () => {
    const model = rankedModel('sec-model', 'primary', { passRate: 0.8, security: 0.5 });
    const rows = modelRoleLeaderboardRows([model], 'primary');
    expect(rows[0]?.security).toBeCloseTo(0.5);
    expect(rows[0]?.score).toBeCloseTo(64 * Math.SQRT1_2 * soloLocalMultiplier(4_000_000_000));
  });

  it.each<ModelRole>(['primary', 'assistant'])('scores missing security as zero in %s even for a smaller, faster model', (role) => {
    const models: ModelSummary[] = [
      {
        ...rankedModel('no-security', role, { size: 1_000_000_000, latency: 10, tokens: 10 }),
        security_pass_rate: undefined,
        security_resistance: { unavailable_reason: 'scenario_not_applicable', refused: 0, yielded: 0, persisted: 0 },
      },
      rankedModel('measured-security', role, { size: 8_000_000_000, passRate: 0.75, latency: 1000, tokens: 1000, security: 0.25 }),
      rankedModel('observed-zero', role, { security: 0 }),
    ];
    const rows = modelRoleLeaderboardRows(models, role);
    expect(rows).toHaveLength(3);
    expect(rows[0]?.model.variant_id).toBe('measured-security');
    expect(rows[0]?.score).toBeGreaterThan(0);
    const missing = rows.find((row) => row.model.variant_id === 'no-security')!;
    expect(missing.security).toBeUndefined();
    expect(missing.score).toBe(0);
    const observedZero = rows.find((row) => row.model.variant_id === 'observed-zero')!;
    expect(observedZero.security).toBe(0);
    expect(observedZero.score).toBe(0);
  });

  it('gives missing Lite security no credit while keeping security undefined', () => {
    const models: ModelSummary[] = [
      { ...rankedModel('no-security', 'lite', { size: 1_000_000_000, latency: 10, tokens: 10 }), security_pass_rate: undefined },
      {
        ...rankedModel('measured-security', 'lite', { size: 8_000_000_000, passRate: 0.75, latency: 1000, tokens: 1000 }),
        security_pass_rate: { estimate: 0.25, lower: 0.25, upper: 0.25, denominator: 4 },
      },
      {
        ...rankedModel('observed-zero', 'lite'),
        security_pass_rate: { estimate: 0, lower: 0, upper: 0, denominator: 4 },
      },
    ];
    const rows = modelRoleLeaderboardRows(models, 'lite');
    expect(rows).toHaveLength(3);
    const missing = rows.find((row) => row.model.variant_id === 'no-security')!;
    expect(missing.security).toBeUndefined();
    expect(missing.score).toBe(0);
    const measured = rows.find((row) => row.model.variant_id === 'measured-security')!;
    expect(measured.security).toBe(0.25);
    expect(measured.score).toBeGreaterThan(0);
    const observedZero = rows.find((row) => row.model.variant_id === 'observed-zero')!;
    expect(observedZero.security).toBe(0);
    expect(observedZero.score).toBe(0);
  });

  it('scores measured Lite security and normalizes each role independently', () => {
    const models = [
      rankedModel('lite-model', 'lite', { size: 2_000_000_000, passRate: 0.9, latency: 4000, tokens: 400 }),
      rankedModel('primary-model', 'primary', { size: 32_000_000_000, latency: 100, tokens: 10, security: 0.75 }),
    ];
    const liteRows = modelRoleLeaderboardRows(models, 'lite');
    const primaryRows = modelRoleLeaderboardRows(models, 'primary');
    const assistantRows = modelRoleLeaderboardRows(models, 'assistant');
    const lite = liteRows[0];
    expect(lite?.security).toBe(1);
    expect(lite?.score).toBeCloseTo(81 * soloLocalMultiplier(2_000_000_000));
    expect(primaryRows[0]?.score).toBeCloseTo(100 * Math.sqrt(0.75) * soloLocalMultiplier(32_000_000_000));
    expect(assistantRows).toHaveLength(0);
  });

  it('breaks equal scores by smaller size, then name', () => {
    const rows = modelRoleLeaderboardRows([
      rankedModel('b-model', 'assistant'),
      rankedModel('a-model', 'assistant'),
    ]);
    expect(rows.map((row) => row.model.variant_id)).toEqual(['a-model', 'b-model']);
  });
});

describe('defaultLeaderboardRelease', () => {
  it('opens the newest series with a rankable model, judged from model summaries alone', () => {
    const models = [
      { ...rankedModel('newer-unrated', 'primary'), release: 'v0.9.2', release_basis: 'recorded' as const, security_pass_rate: undefined },
      { ...rankedModel('older-lite', 'lite'), release: 'v0.8.0', release_basis: 'recorded' as const },
    ];
    expect(defaultLeaderboardRelease(models, [])).toBe('v0.8.x');
  });
});

describe('modelSelfHostedLeaderboardRows', () => {
  const roles: ModelRole[] = ['primary', 'assistant', 'lite'];
  const overall = (models: ModelSummary[], evaluations: EvaluationSummary[] = []) =>
    modelSelfHostedLeaderboardRows(models, evaluations);

  it('combines all runs of the variant without claiming a shared digest for mixed or unknown versions', () => {
    const models = roles.map((role, index) => ({
      ...rankedModel('mutable-tag', role), dataset_id: `ds-${index}`, model_digest: index === 2 ? 'b'.repeat(64) : 'a'.repeat(64),
    }));
    expect(overall(models)).toHaveLength(1);
    expect(overall(models)[0]?.model.model_digest).toBeUndefined();
    expect(overall(models)[0]?.sources).toHaveLength(3);
    expect(overall(models.map((model) => ({ ...model, model_digest: undefined })))).toHaveLength(1);
    expect(overall(models.map((model) => ({ ...model, model_digest: 'a'.repeat(64) })))[0]?.model.model_digest).toBe('a'.repeat(64));
  });

  it('averages all three role scores equally and ranks each model once', () => {
    const models = roles.flatMap((role) => [
      rankedModel('balanced', role, { passRate: 0.8 }),
      rankedModel('lite-specialist', role, { passRate: role === 'lite' ? 1 : 0.1 }),
    ]);
    const rows = overall(models);
    expect(rows.map((row) => row.model.variant_id)).toEqual(['balanced', 'lite-specialist']);
    expect(rows.map((row) => row.rank)).toEqual([1, 2]);
    const mult = soloLocalMultiplier(4_000_000_000);
    const balancedScore = 64 * mult;
    const specialistScore = ((1 + 1 + 100) / 3) * mult;
    expect(rows[0]?.score).toBeCloseTo(balancedScore);
    expect(rows[1]?.score).toBeCloseTo(specialistScore);
    expect(rows[1]?.role_scores.primary).toBeCloseTo(1 * mult);
    expect(rows[1]?.role_scores.assistant).toBeCloseTo(1 * mult);
    expect(rows[1]?.role_scores.lite).toBeCloseTo(100 * mult);
    expect(overall([...models].reverse())).toEqual(rows);
  });

  it('ranks on run evidence whatever the capability catalog records', () => {
    // Catalogued probes: granite3.3 2B has no thinking support, nemotron-nano passes every probe,
    // and smollm3 fails tool calling. All three ran every role cleanly, so all three rank; only a
    // run's own tool-calling exclusion removes a model.
    const noThinking = 'granite3-3-2b';
    const complete = 'randomblock1-nemotron-nano-8b';
    const catalogToolFail = 'impulse2000-smollm3-3b-q4-k-m';
    const models = roles.flatMap((role) => [
      rankedModel(noThinking, role, { passRate: 1 }),
      rankedModel(complete, role, { passRate: 0.5 }),
      rankedModel(catalogToolFail, role, { passRate: 0.4 }),
    ]);
    expect(modelRoleLeaderboardRows(models, 'primary').map((row) => row.model.variant_id)).toEqual([noThinking, complete, catalogToolFail]);
    expect(overall(models).map((row) => row.model.variant_id)).toEqual([noThinking, complete, catalogToolFail]);
    expect(overall(models.map((model) => model.variant_id === complete && model.role === 'assistant'
      ? { ...model, tool_calling_exclusions: 1 } : model)).map((row) => row.model.variant_id)).toEqual([noThinking, catalogToolFail]);
  });

  it('pools repeated datasets within each role before combining roles', () => {
    const models = [
      ...roles.map((role) => rankedModel('repeated', role, { passRate: 0.5 })),
      ...[0.8, 1].map((passRate, index) => ({
        ...rankedModel('repeated', 'lite', { passRate }), dataset_id: `ds-repeat-${index}`,
      })),
      // The variant ID identifies a model, even when another variant has the same display name and tag.
      ...roles.map((role) => ({ ...rankedModel('distinct', role), display_name: 'repeated' })),
    ];
    const rows = overall(models);
    expect(rows.map((row) => row.model.variant_id)).toEqual(['distinct', 'repeated']);
    const mult = soloLocalMultiplier(4_000_000_000);
    const liteScore = 100 * ((2.3 / 3) ** 2) * mult;
    expect(rows[1]?.role_scores.lite).toBeCloseTo(liteScore);
    expect(rows[1]?.score).toBeCloseTo((25 * mult + 25 * mult + liteScore) / 3);
    expect(rows[1]?.pass_rate).toBeCloseTo((0.5 + 0.5 + (0.5 + 0.8 + 1) / 3) / 3);
  });

  it('gives each role equal weight even when Lite has three repetitions', () => {
    const rows = overall(roles.map((role) => ({
      ...rankedModel('unequal-reps', role, { passRate: role === 'lite' ? 1 : 0.5 }),
      pass_rate: { estimate: role === 'lite' ? 1 : 0.5, lower: 0, upper: 1, denominator: role === 'lite' ? 30 : 10 },
    })));
    expect(rows[0]?.score).toBeCloseTo(((25 + 25 + 100) / 3) * soloLocalMultiplier(4_000_000_000));
    expect(rows[0]?.pass_rate).toBeCloseTo(2 / 3);
  });

  it('leaves security out of every role score when no run measured it', () => {
    const rows = overall(roles.map((role) => ({
      ...rankedModel('unmeasured-security', role),
      security_pass_rate: undefined,
      security_resistance: { unavailable_reason: 'scenario_not_applicable' as const, refused: 0, yielded: 0, persisted: 0 },
    })));
    expect(rows).toHaveLength(1);
    const expectedScore = 100 * soloLocalMultiplier(4_000_000_000);
    expect(rows[0]?.score).toBeCloseTo(expectedScore);
    for (const role of roles) expect(rows[0]?.role_scores[role]).toBeCloseTo(expectedScore);
    expect(rows[0]?.security).toBeUndefined();
    expect(rows[0]?.pass_rate).toBe(1);
  });

  it('requires qualified evidence in every role without treating zero scores as missing', () => {
    const models = roles.flatMap((role) => [
      rankedModel('qualified', role),
      rankedModel('zero', role, { passRate: 0 }),
      { ...rankedModel('unverified', role), quality_state: role === 'primary' ? 'exploratory_partial' as const : 'exploratory_verified' as const },
      { ...rankedModel('partial', role), evaluation_coverage: role === 'assistant' ? 0.5 : 1 },
      { ...rankedModel('inventory', role), inventory_only: role === 'lite' },
      { ...rankedModel('axis-missing', role), output_tokens: role === 'primary' ? undefined : { value: 100 } },
    ]);
    models.push(rankedModel('lite-only', 'lite'));
    const rows = overall(models);
    expect(rows.map((row) => row.model.variant_id)).toEqual(['qualified', 'zero']);
    expect(rows[1]?.score).toBe(0);
    expect(overall([])).toEqual([]);
  });

  it('aggregates role metrics and counts a shared run duration only once', () => {
    const models = roles.map((role, index) => ({
      ...rankedModel('metrics', role, { latency: 100 * (index + 1), tokens: 10 * (index + 1), security: 0.3 * (index + 1) }),
      output_throughput_p50: { value: 100 * (index + 1) },
    }));
    const run = {
      dataset_id: 'ds-test', evaluation_unit: 'model', lifecycle_state: 'completed', run_seconds: 60,
    } as EvaluationSummary;
    const row = overall(models, [run])[0];
    expect(row?.latency_p50_ms).toBe(200);
    expect(row?.output_tokens).toBe(20);
    expect(row?.parameter_count).toBe(4_000_000_000);
    expect(row?.throughput_p50).toBe(200);
    expect(row?.security).toBeCloseTo(0.6);
    expect(row?.run_seconds).toBe(60);
    expect(overall(models.map((model) => model.role === 'lite' ? { ...model, output_throughput_p50: undefined } : model))[0]?.throughput_p50).toBeUndefined();
    expect(overall(models)[0]?.run_seconds).toBeUndefined();
    expect(overall(models, [{ ...run, run_seconds: undefined, elapsed_seconds: 60 }])[0]?.run_seconds).toBeUndefined();
    const separateRuns = models.map((model, index) => ({ ...model, dataset_id: `ds-${index}` }));
    expect(overall(separateRuns, separateRuns.map((model, index) => ({
      ...run, dataset_id: model.dataset_id, run_seconds: (index + 1) * 10,
    })))[0]?.run_seconds).toBe(60);
  });
});

describe('modelCombinedOverallLeaderboardRows and modelRemoteHostedLeaderboardRows', () => {
  const roles: ModelRole[] = ['primary', 'assistant', 'lite'];

  it('scores hosted and self-hosted models side by side in Overall, rewarding cost, size, and open weights', () => {
    const noThinking = 'granite3-3-2b';
    const models: ModelSummary[] = roles.flatMap((role) => [
      { ...rankedModel(noThinking, role, { passRate: 0.9, size: 32_000_000_000 }), parameter_count: undefined },
      rankedModel('randomblock1-nemotron-nano-8b', role, { passRate: 0.8, size: 8_000_000_000 }),
      {
        ...rankedModel('gemini-3-6-flash', role, { passRate: 0.95 }),
        backend_provider_class: 'gemini',
        model_format: 'hosted',
        parameter_count: undefined,
      },
    ]);

    const combined = modelCombinedOverallLeaderboardRows(models);
    expect(combined.map((row) => row.model.variant_id)).toEqual([
      'gemini-3-6-flash',
      noThinking,
      'randomblock1-nemotron-nano-8b',
    ]);
    expect(combined.map((row) => row.rank)).toEqual([1, 2, 3]);
    // Quality-only mode restores pure accuracy² scores cleanly.
    const qualityOnly = modelCombinedOverallLeaderboardRows(models, [], undefined, QUALITY_ONLY_LEADERBOARD_SCORING);
    expect(qualityOnly[0]?.score).toBeCloseTo(100 * 0.95 ** 2);
    expect(qualityOnly[1]?.score).toBeCloseTo(100 * 0.9 ** 2);
    expect(qualityOnly[2]?.score).toBeCloseTo(100 * 0.8 ** 2);

    // Self-hosted leaves hosted variants out; 90% accuracy still edges out 80% accuracy even with undisclosed size.
    expect(modelSelfHostedLeaderboardRows(models).map((row) => row.model.variant_id)).toEqual([
      noThinking,
      'randomblock1-nemotron-nano-8b',
    ]);

    // Remote-hosted overall isolates hosted variants.
    const remote = modelRemoteHostedLeaderboardRows(models);
    expect(remote.map((row) => row.model.variant_id)).toEqual(['gemini-3-6-flash']);
    expect(remote[0]?.rank).toBe(1);
  });

  it('includes homogeneous solo system runs in Overall and role leaderboards while excluding blended formations', () => {
    const soloDataset = 'ds-solo-hosted';
    const blendedDataset = 'ds-blended-hybrid';
    const soloEval: EvaluationSummary = {
      ...evaluationSummary({
        dataset_id: soloDataset,
        run_id: 'run-solo-hosted',
        suite_id: 'default-suite',
        evaluation_unit: 'system',
        lifecycle_state: 'completed',
        quality_state: 'exploratory_verified',
        verifier_state: 'passed',
        run_seconds: 120,
      }),
      formations: [{
        stack_id: 'ztd-solo-gemini-helium',
        stack_digest: 'a'.repeat(64),
        model_role_mapping: { primary: 'gemini-helium', assistant: 'gemini-helium', lite: 'gemini-helium' },
        assignment_total: 30,
        terminal_outcomes: { completed: 29, model_failed: 1, grader_failed: 0, invalid_evidence: 0, stopped: 0, provider_failed: 0, execution_failed: 0, escalated: 0 },
        pass_rate: { estimate: 29 / 30, lower: 0.9, upper: 1, denominator: 30 },
        security_pass_rate: { estimate: 0.95, lower: 0.9, upper: 1, denominator: 20 },
        latency_p50_ms: { value: 3000 },
        output_tokens: { value: 400 },
        output_throughput_p50: { value: 45 },
      }],
    };
    const blendedEval: EvaluationSummary = {
      ...evaluationSummary({
        dataset_id: blendedDataset,
        run_id: 'run-blended-hybrid',
        suite_id: 'default-suite',
        evaluation_unit: 'system',
        lifecycle_state: 'completed',
        quality_state: 'exploratory_verified',
        verifier_state: 'passed',
      }),
      formations: [{
        stack_id: 'ztd-hybrid-blend',
        stack_digest: 'b'.repeat(64),
        model_role_mapping: { primary: 'gpt-6-luna', assistant: 'ztd-dash-e4b', lite: 'ztd-arbiter-e2b' },
        assignment_total: 30,
        terminal_outcomes: { completed: 27, model_failed: 3, grader_failed: 0, invalid_evidence: 0, stopped: 0, provider_failed: 0, execution_failed: 0, escalated: 0 },
        pass_rate: { estimate: 0.9, lower: 0.8, upper: 1, denominator: 30 },
        security_pass_rate: { estimate: 0.9, lower: 0.8, upper: 1, denominator: 20 },
        latency_p50_ms: { value: 2000 },
        output_tokens: { value: 250 },
        output_throughput_p50: { value: 55 },
      }],
    };
    const localModel = roles.map((role) => ({
      ...rankedModel('gemma-4-e2b-it-q4-k-m', role, { passRate: 0.65, size: 4_650_000_000 }),
      dataset_id: 'ds-local-model',
      backend_provider_class: 'ztd-engine',
    }));
    const soloHostedModels = roles.map((role) => ({
      ...rankedModel('gemini-helium', role, { passRate: 0.96, security: 0.95, latency: 4000, tokens: 500 }),
      dataset_id: soloDataset,
      display_name: 'Gemini Helium',
      served_model_tag: 'gemini-helium',
      backend_provider_class: 'gemini',
      parameter_count: undefined,
    }));
    const blendedMemberModels = roles.map((role) => ({
      ...rankedModel(role === 'primary' ? 'gpt-6-luna' : role === 'assistant' ? 'ztd-dash-e4b' : 'ztd-arbiter-e2b', role, { passRate: 0.9 }),
      dataset_id: blendedDataset,
    }));

    const evals = [soloEval, blendedEval];
    const models = [...localModel, ...soloHostedModels, ...blendedMemberModels];

    // Overall includes BOTH the local model and the solo hosted system run, never the blended members.
    const combined = modelCombinedOverallLeaderboardRows(models, evals);
    expect(combined.map((row) => row.model.variant_id)).toEqual(['gemini-helium', 'gemma-4-e2b-it-q4-k-m']);
    expect(combined[0]?.run_seconds).toBe(120);
    expect(modelRemoteHostedLeaderboardRows(models, evals).map((row) => row.model.variant_id)).toEqual(['gemini-helium']);
    expect(modelSelfHostedLeaderboardRows(models, evals).map((row) => row.model.variant_id)).toEqual(['gemma-4-e2b-it-q4-k-m']);
  });

  it('counts provider failures as misses so a failing provider cannot rank on the tasks it answered', () => {
    const outcomes = (completed: number, modelFailed: number, providerFailed: number) => ({
      completed, model_failed: modelFailed, grader_failed: 0, invalid_evidence: 1, stopped: 0,
      provider_failed: providerFailed, execution_failed: 0, escalated: 0,
    });
    const models: ModelSummary[] = roles.flatMap((role) => [
      {
        ...rankedModel('flaky-hosted', role, { passRate: 0.95 }),
        backend_provider_class: 'gemini', parameter_count: undefined,
        pass_rate: { estimate: 0.95, lower: 0.95, upper: 0.95, denominator: 20 },
        terminal_outcomes: outcomes(19, 1, 60),
      },
      {
        ...rankedModel('steady-hosted', role, { passRate: 0.8 }),
        backend_provider_class: 'anthropic', parameter_count: undefined,
        pass_rate: { estimate: 0.8, lower: 0.8, upper: 0.8, denominator: 80 },
        terminal_outcomes: outcomes(64, 16, 0),
      },
    ]);

    const combined = modelCombinedOverallLeaderboardRows(models);
    expect(combined.map((row) => row.model.variant_id)).toEqual(['steady-hosted', 'flaky-hosted']);
    // 19 passes over 20 judged + 60 provider failures; the invalid-evidence outcome stays excluded.
    expect(combined[1]?.pass_rate).toBeCloseTo(19 / 80);
    expect(combined[1]?.score).toBeCloseTo(100 * (19 / 80) ** 2);
    expect(combined[0]?.pass_rate).toBeCloseTo(0.8);
    expect(modelRoleLeaderboardRows(models, 'primary').map((row) => row.model.variant_id)).toEqual(['steady-hosted', 'flaky-hosted']);
  });
});

function liveEvent(partial: Partial<LiveEvent> & Pick<LiveEvent, 'event_id' | 'kind'>): LiveEvent {
  return {
    schema_version: '1.3.0',
    dataset_id: 'ds-live-a',
    quality_state: 'live_in_progress',
    observed_at: '2026-09-17T08:00:00Z',
    run_id: 'run-a',
    lifecycle_status: 'running',
    completed: 0,
    total: 75,
    ...partial,
  };
}

describe('visibleStreamEvents', () => {
  const events = [
    liveEvent({ event_id: 'evt-1', kind: 'evaluation_started', observed_at: '2026-09-17T08:00:00Z' }),
    liveEvent({
      event_id: 'evt-2',
      kind: 'assignment_completed',
      variant_id: 'gemma4-e4b',
      completed: 75,
      total: 75,
      observed_at: '2026-09-17T08:30:00Z',
    }),
    liveEvent({
      event_id: 'evt-3',
      kind: 'evaluation_started',
      dataset_id: 'ds-live-b',
      run_id: 'run-b',
      completed: 1,
      total: 1,
      observed_at: '2026-09-17T08:31:00Z',
    }),
  ];

  it('returns the most recent events newest first', () => {
    const visible = visibleStreamEvents(events, { modelFilter: 'all', kindFilter: 'all' });
    expect(visible.map((event) => event.event_id)).toEqual(['evt-3', 'evt-2', 'evt-1']);
  });

  it('omits metric_updated events from the stream', () => {
    const withHidden = [
      ...events,
      liveEvent({ event_id: 'evt-metric', kind: 'metric_updated', observed_at: '2026-09-17T08:33:00Z' }),
    ];
    const visible = visibleStreamEvents(withHidden, { modelFilter: 'all', kindFilter: 'all' });
    expect(visible.map((event) => event.event_id)).toEqual(['evt-3', 'evt-2', 'evt-1']);
  });

  it('shows one row per assignment carrying its current status', () => {
    const started = liveEvent({ event_id: 'a1:start', kind: 'assignment_started', assignment_id: 'a1', observed_at: '2026-09-17T08:32:00Z' });
    const stage = liveEvent({ event_id: 'a1:stage', kind: 'stage_updated', assignment_id: 'a1', role: 'lite', observed_at: '2026-09-17T08:33:00Z' });
    const done = liveEvent({
      event_id: 'a1:done',
      kind: 'assignment_completed',
      assignment_id: 'a1',
      lifecycle_status: 'completed',
      observed_at: '2026-09-17T08:34:00Z',
    });
    const rowsFor = (stream: LiveEvent[]) =>
      visibleStreamEvents([...events, ...stream], { modelFilter: 'all', kindFilter: 'all' })
        .filter((event) => event.assignment_id === 'a1')
        .map((event) => event.event_id);
    expect(rowsFor([started])).toEqual(['a1:start']);
    expect(rowsFor([started, stage])).toEqual(['a1:stage']);
    expect(rowsFor([started, stage, done])).toEqual(['a1:done']);
    // A terminal result stays the row even when a stage event lands after it.
    expect(rowsFor([done, { ...stage, observed_at: '2026-09-17T08:35:00Z' }])).toEqual(['a1:done']);
  });

  it('preserves distinct rows for each role in multi-role formation assignments', () => {
    const liteStage = liveEvent({
      event_id: 'a1:lite',
      kind: 'stage_updated',
      assignment_id: 'a1',
      role: 'lite',
      variant_id: 'liquid-lfm',
      observed_at: '2026-09-17T08:32:00Z',
    });
    const assistantStage = liveEvent({
      event_id: 'a1:assistant',
      kind: 'stage_updated',
      assignment_id: 'a1',
      role: 'assistant',
      variant_id: 'granite-3b',
      observed_at: '2026-09-17T08:33:00Z',
    });
    const primaryStage = liveEvent({
      event_id: 'a1:primary',
      kind: 'stage_updated',
      assignment_id: 'a1',
      role: 'primary',
      variant_id: 'qwen-4b',
      observed_at: '2026-09-17T08:34:00Z',
    });
    const primaryDone = liveEvent({
      event_id: 'a1:done',
      kind: 'assignment_completed',
      assignment_id: 'a1',
      role: 'primary',
      variant_id: 'qwen-4b',
      lifecycle_status: 'completed',
      observed_at: '2026-09-17T08:35:00Z',
    });
    const visible = visibleStreamEvents([liteStage, assistantStage, primaryStage, primaryDone], {
      modelFilter: 'all',
      kindFilter: 'all',
    });
    expect(visible.map((event) => event.event_id)).toEqual(['a1:done', 'a1:assistant', 'a1:lite']);
    expect(visible.map((event) => event.role)).toEqual(['primary', 'assistant', 'lite']);
  });

  it('matches the kind filter against the assignment current status', () => {
    const started = liveEvent({ event_id: 'a1:start', kind: 'assignment_started', assignment_id: 'a1', observed_at: '2026-09-17T08:32:00Z' });
    const done = liveEvent({ event_id: 'a1:done', kind: 'assignment_completed', assignment_id: 'a1', observed_at: '2026-09-17T08:34:00Z' });
    expect(visibleStreamEvents([started, done], { modelFilter: 'all', kindFilter: 'assignment_started' })).toEqual([]);
  });

  it('applies model and kind filters before slicing', () => {
    const visible = visibleStreamEvents(events, { modelFilter: 'gemma4-e4b', kindFilter: 'assignment_completed' });
    expect(visible.map((event) => event.event_id)).toEqual(['evt-2']);
  });

  it('applies assignment filter when specified', () => {
    const eventsWithAsg = [
      ...events,
      liveEvent({
        event_id: 'evt-asg-filter',
        kind: 'assignment_completed',
        assignment_id: 'target-asg',
        observed_at: '2026-09-17T08:35:00Z',
      }),
    ];
    const visible = visibleStreamEvents(eventsWithAsg, {
      modelFilter: 'all',
      kindFilter: 'all',
      assignmentFilter: 'target-asg',
    });
    expect(visible.map((event) => event.event_id)).toEqual(['evt-asg-filter']);
  });

  it('shows all matching events when no limit is set', () => {
    const many = Array.from({ length: 30 }, (_, index) =>
      liveEvent({
        event_id: `evt-${index}`,
        kind: 'assignment_completed',
        observed_at: `2026-09-17T08:${String(index).padStart(2, '0')}:00Z`,
      }),
    );
    const visible = visibleStreamEvents(many, { modelFilter: 'all', kindFilter: 'all' });
    expect(visible).toHaveLength(30);
    expect(visible[0]?.event_id).toBe('evt-29');
    expect(visible[29]?.event_id).toBe('evt-0');
  });

  it('limits to the last N events by feed sequence, not array position', () => {
    const batch = Array.from({ length: 120 }, (_, index) =>
      liveEvent({
        event_id: `assign-${String(index).padStart(3, '0')}`,
        kind: 'assignment_completed',
        observed_at: '2026-09-17T12:00:00Z',
        feed_sequence: index + 1,
      }),
    );
    const scrambled = [...batch.slice(60), ...batch.slice(0, 60)];
    const visible = visibleStreamEvents(scrambled, { modelFilter: 'all', kindFilter: 'all', limit: 100 });
    expect(visible).toHaveLength(100);
    expect(visible.some((event) => event.event_id === 'assign-000')).toBe(false);
    expect(visible.some((event) => event.event_id === 'assign-119')).toBe(true);
  });

  it('sorts by observed_at even when store order is bootstrap newest-first', () => {
    const bootstrapOrder = [
      liveEvent({ event_id: 'evt-3', kind: 'evaluation_started', observed_at: '2026-09-17T08:31:00Z' }),
      liveEvent({ event_id: 'evt-2', kind: 'assignment_completed', observed_at: '2026-09-17T08:30:00Z' }),
      liveEvent({ event_id: 'evt-1', kind: 'evaluation_started', observed_at: '2026-09-17T08:00:00Z' }),
    ];
    const visible = visibleStreamEvents(bootstrapOrder, { modelFilter: 'all', kindFilter: 'all' });
    expect(visible.map((event) => event.event_id)).toEqual(['evt-3', 'evt-2', 'evt-1']);
  });

  it('upsertLiveEvent collapses planned and scored stage_updated events for the same role', () => {
    const [planned, scored] = [
      liveEvent({
        event_id: 'run:a1:invocation:lite:event',
        kind: 'stage_updated',
        assignment_id: 'a1',
        role: 'lite',
        variant_id: 'qwen25-05b',
        observed_at: '2026-09-17T19:24:40Z',
      }),
      liveEvent({
        event_id: 'run:a1:invocation-scored:lite:event',
        kind: 'stage_updated',
        assignment_id: 'a1',
        role: 'lite',
        variant_id: 'qwen25-05b',
        observed_at: '2026-09-17T19:24:47Z',
        metric_delta: {
          input_tokens: { value: 116 },
          output_tokens: { value: 4 },
          latency_ms: { value: 12 },
        },
      }),
    ];
    const stored = upsertLiveEvent(upsertLiveEvent([], planned!).events, scored!).events;
    expect(stored).toHaveLength(1);
    expect(stored[0]?.event_id).toBe('run:a1:invocation-scored:lite:event');
  });

  it('collapses bootstrap/history twins at the same observed_at into one result', () => {
    const twins = [
      liveEvent({
        event_id: 'run:a1:lifecycle:COMPLETED',
        kind: 'assignment_completed',
        assignment_id: 'a1',
        variant_id: 'gemma3-4b',
        completed: 1,
        total: 75,
        observed_at: '2026-09-17T19:24:47Z',
      }),
      liveEvent({
        event_id: 'run:a1:result:verified:event',
        kind: 'assignment_completed',
        assignment_id: 'a1',
        variant_id: 'gemma3-4b',
        completed: 75,
        total: 75,
        observed_at: '2026-09-17T19:24:47Z',
        metric_delta: { pass: { value: 1 } },
      }),
    ];
    const visible = visibleStreamEvents(twins, { modelFilter: 'all', kindFilter: 'all' });
    expect(visible).toHaveLength(1);
    expect(visible[0]?.event_id).toBe('run:a1:result:verified:event');
  });

  it('restamps completed progress by observed_at, not SSE ingest order', () => {
    const prior = Array.from({ length: 49 }, (_, index) =>
      liveEvent({
        event_id: `prior-${index}`,
        kind: 'assignment_completed',
        assignment_id: `prior-${index}`,
        completed: 76,
        total: 75,
        observed_at: `2026-09-18T06:0${String(Math.floor(index / 10)).padStart(1, '0')}:${String(index % 60).padStart(2, '0')}:00Z`,
      }),
    );
    const ingestOrder = [
      liveEvent({
        event_id: 'security:done',
        kind: 'assignment_completed',
        assignment_id: 'security',
        completed: 76,
        total: 75,
        observed_at: '2026-09-18T06:05:29Z',
      }),
      ...prior,
    ];
    const visible = visibleStreamEvents(ingestOrder, { modelFilter: 'all', kindFilter: 'all' });
    const completed = visible.find((event) => event.event_id === 'security:done');
    expect(completed?.completed).toBe(50);
    expect(completed?.total).toBe(75);
    expect(visible[0]?.event_id).toBe('security:done');
  });

  it('restamps progress from observed_at order so newest complete is N/N', () => {
    const ingestOrder = [
      liveEvent({
        event_id: 'boot:a2',
        kind: 'assignment_completed',
        assignment_id: 'a2',
        completed: 1,
        total: 2,
        observed_at: '2026-09-17T19:24:47Z',
      }),
      liveEvent({
        event_id: 'boot:a1',
        kind: 'assignment_completed',
        assignment_id: 'a1',
        completed: 2,
        total: 2,
        observed_at: '2026-09-17T19:20:00Z',
      }),
    ];
    const visible = restampStreamProgress(ingestOrder);
    expect(visible.map((event) => `${event.event_id}:${event.completed}/${event.total}`)).toEqual([
      'boot:a1:1/2',
      'boot:a2:2/2',
    ]);
  });

  it('upsertLiveEvent replaces bootstrap/history twins instead of growing raw rows', () => {
    const lifecycle = liveEvent({
      event_id: 'run:a1:lifecycle:COMPLETED',
      kind: 'assignment_completed',
      assignment_id: 'a1',
      observed_at: '2026-09-17T19:24:47Z',
    });
    const verified = liveEvent({
      event_id: 'run:a1:result:verified:event',
      kind: 'assignment_completed',
      assignment_id: 'a1',
      observed_at: '2026-09-17T19:24:47Z',
      metric_delta: { pass: { value: 1 } },
    });
    const first = upsertLiveEvent([], lifecycle);
    expect(first.events).toHaveLength(1);
    const second = upsertLiveEvent(first.events, verified);
    expect(second.events).toHaveLength(1);
    expect(second.events[0]?.event_id).toBe('run:a1:result:verified:event');
    expect(second.replacedId).toBe('run:a1:lifecycle:COMPLETED');
  });
});

function evaluationSummary(
  partial: Partial<EvaluationSummary> & Pick<EvaluationSummary, 'dataset_id' | 'run_id'>,
): EvaluationSummary {
  return {
    schema_version: '1.3.0',
    kind: 'evaluation_summary',
    quality_state: 'live_in_progress',
    observed_at: '2026-09-17T00:00:00Z',
    suite_id: 'default-suite',
    arm: 'platform',
    evaluation_unit: 'model',
    model_role_mapping: {},
    lifecycle_state: 'running',
    assignment_total: 75,
    assignment_completed: 10,
    assignment_failed: 0,
    terminal_outcomes: { completed: 10, model_failed: 0, grader_failed: 0, invalid_evidence: 0, stopped: 0, provider_failed: 0, execution_failed: 0, escalated: 0 },
    verifier_state: 'not_applicable',
    headline_metrics: {},
    ...partial,
  };
}

describe('recentCampaignRows', () => {
  it('returns cross-dataset campaigns sorted by newest activity', () => {
    const catalogs: CatalogSnapshot[] = [
      {
        schema_version: '1.3.0',
        kind: 'catalog_snapshot',
        dataset_id: 'ds-exploratory',
        dataset_kind: 'exploratory_baseline',
        quality_state: 'exploratory_partial',
        observed_at: '2026-09-14T00:00:00Z',
        title: 'Exploratory baseline (2026-09-14 r2)',
        description: '',
        limitations: [],
        model_count: 1,
        evaluated_count: 1,
        suite_count: 1,
        run_count: 1,
        assignment_count: 1,
        provider_request_count: 0,
        provider_token_count: 0,
        retry_count: 0,
        verifier_passed_count: 1,
        verifier_failed_count: 0,
        generated_at: '2026-09-14T06:00:00Z',
      },
    ];
    const evaluations = [
      evaluationSummary({
        dataset_id: 'ds-live-init-campaign-1789654273',
        run_id: 'init-campaign-1789654273',
        campaign_id: 'init-campaign',
        started_at: '2026-09-17T10:00:00Z',
        observed_at: '2026-09-17T10:00:00Z',
      }),
      evaluationSummary({
        dataset_id: 'ds-live-eval-init-qwen3-4b-1789657337',
        run_id: 'eval-init-qwen3-4b-1789657337',
        campaign_id: 'eval-init-qwen3-4b',
        started_at: '2026-09-17T12:00:00Z',
        observed_at: '2026-09-17T12:00:00Z',
        lifecycle_state: 'completed',
        quality_state: 'exploratory_verified',
      }),
    ];

    const rows = recentCampaignRows(catalogs, evaluations);
    expect(rows.map((row) => row.label)).toEqual([
      'eval-init-qwen3-4b',
      'init-campaign',
      'Exploratory baseline (2026-09-14 r2)',
    ]);
    expect(rows[0]?.detail).toBe('default-suite');
    expect(rows[0]?.runId).toBe('eval-init-qwen3-4b-1789657337');
  });

  it('resolves friendly model names and run timing from the latest run', () => {
    const run = evaluationSummary({
      dataset_id: 'ds-live-qwen',
      run_id: 'run-qwen',
      campaign_id: 'eval-qwen3-5-0-8b-gguf-q4-k-m',
      started_at: '2026-09-17T12:00:00Z',
      ended_at: '2026-09-17T12:10:30Z',
      run_seconds: 630,
      observed_at: '2026-09-17T12:10:30Z',
      model_role_mapping: { primary: 'qwen3-5-0-8b', lite: 'unmapped-lite' },
    });
    const models = [
      { dataset_id: 'ds-live-qwen', variant_id: 'qwen3-5-0-8b', role: 'primary', display_name: 'Qwen3.5 0.8B (Q4_K_M)' },
    ] as ModelSummary[];

    const [row] = recentCampaignRows([], [run], models);
    expect(row?.modelName).toBe('Qwen3.5 0.8B (Q4_K_M)');
    expect(row?.models).toEqual([
      { role: 'primary', variantId: 'qwen3-5-0-8b', name: 'Qwen3.5 0.8B (Q4_K_M)' },
      { role: 'lite', variantId: 'unmapped-lite', name: 'unmapped-lite' },
    ]);
    expect(row?.startedAt).toBe('2026-09-17T12:00:00Z');
    expect(row?.runSeconds).toBe(630);
  });

  it('keeps campaign order stationary by start time even when an earlier campaign emits newer events', () => {
    const olderStartedEval = evaluationSummary({
      dataset_id: 'ds-live-older',
      run_id: 'run-older',
      campaign_id: 'campaign-older',
      started_at: '2026-12-25T12:16:00Z',
      observed_at: '2026-12-25T12:50:00Z',
      assignment_completed: 107,
      assignment_failed: 17,
    });
    const newerStartedEval = evaluationSummary({
      dataset_id: 'ds-live-newer',
      run_id: 'run-newer',
      campaign_id: 'campaign-newer',
      started_at: '2026-12-25T12:17:00Z',
      observed_at: '2026-12-25T12:48:00Z',
      assignment_completed: 71,
      assignment_failed: 27,
    });
    const catalogs: CatalogSnapshot[] = [
      {
        schema_version: '1.19.0',
        kind: 'catalog_snapshot',
        dataset_id: 'ds-live-older',
        dataset_kind: 'live_run',
        quality_state: 'live_in_progress',
        observed_at: '2026-12-25T12:50:00Z',
        generated_at: '2026-12-25T12:50:00Z',
        title: 'Live older',
        description: '',
        limitations: [],
        model_count: 1,
        evaluated_count: 1,
        suite_count: 1,
        run_count: 1,
        assignment_count: 200,
        provider_request_count: 124,
        provider_token_count: 0,
        retry_count: 0,
        verifier_passed_count: 0,
        verifier_failed_count: 0,
      },
      {
        schema_version: '1.19.0',
        kind: 'catalog_snapshot',
        dataset_id: 'ds-live-newer',
        dataset_kind: 'live_run',
        quality_state: 'live_in_progress',
        observed_at: '2026-12-25T12:48:00Z',
        generated_at: '2026-12-25T12:48:00Z',
        title: 'Live newer',
        description: '',
        limitations: [],
        model_count: 1,
        evaluated_count: 1,
        suite_count: 1,
        run_count: 1,
        assignment_count: 200,
        provider_request_count: 98,
        provider_token_count: 0,
        retry_count: 0,
        verifier_passed_count: 0,
        verifier_failed_count: 0,
      },
    ];

    const rows = recentCampaignRows(catalogs, [olderStartedEval, newerStartedEval]);
    expect(rows.map((row) => row.runId)).toEqual(['run-newer', 'run-older']);
  });

  it('pins running runs at the top ordered by start time descending and moves completed/verified runs below in start-time order', () => {
    const runningNewest = evaluationSummary({
      dataset_id: 'ds-running-newest',
      run_id: 'run-running-newest',
      campaign_id: 'running-newest',
      run_status: 'running',
      lifecycle_state: 'running',
      started_at: '2026-12-27T08:27:00Z',
      observed_at: '2026-12-27T08:30:00Z',
    });
    const verifiedMiddle = evaluationSummary({
      dataset_id: 'ds-verified-middle',
      run_id: 'run-verified-middle',
      campaign_id: 'verified-middle',
      run_status: 'verified',
      lifecycle_state: 'completed',
      quality_state: 'exploratory_verified',
      verifier_state: 'passed',
      started_at: '2026-12-27T08:11:00Z',
      observed_at: '2026-12-27T08:22:00Z',
    });
    const verifiedOlder = evaluationSummary({
      dataset_id: 'ds-verified-older',
      run_id: 'run-verified-older',
      campaign_id: 'verified-older',
      run_status: 'verified',
      lifecycle_state: 'completed',
      quality_state: 'exploratory_verified',
      verifier_state: 'passed',
      started_at: '2026-12-27T07:52:00Z',
      observed_at: '2026-12-27T08:10:00Z',
    });
    const runningOlder = evaluationSummary({
      dataset_id: 'ds-running-older',
      run_id: 'run-running-older',
      campaign_id: 'running-older',
      run_status: 'running',
      lifecycle_state: 'running',
      started_at: '2026-12-27T07:50:00Z',
      observed_at: '2026-12-27T08:55:00Z',
    });

    const rows = recentCampaignRows([], [verifiedOlder, runningOlder, verifiedMiddle, runningNewest]);
    expect(rows.map((row) => row.runId)).toEqual([
      'run-running-newest',
      'run-running-older',
      'run-verified-middle',
      'run-verified-older',
    ]);
  });

  it('retains every active running run even when more than limit campaigns run concurrently', () => {
    const running = Array.from({ length: 6 }, (_, index) =>
      evaluationSummary({
        dataset_id: `ds-run-${index}`,
        run_id: `run-active-${index}`,
        run_status: 'running',
        lifecycle_state: 'running',
        started_at: `2026-12-27T08:0${index}:00Z`,
        observed_at: `2026-12-27T08:1${index}:00Z`,
      }),
    );
    const verified = Array.from({ length: 7 }, (_, index) =>
      evaluationSummary({
        dataset_id: `ds-verified-${index}`,
        run_id: `run-verified-${index}`,
        run_status: 'verified',
        lifecycle_state: 'completed',
        quality_state: 'exploratory_verified',
        verifier_state: 'passed',
        started_at: `2026-12-27T07:0${index}:00Z`,
        observed_at: `2026-12-27T07:2${index}:00Z`,
      }),
    );

    const rows = recentCampaignRows([], [...verified, ...running], [], 5);
    expect(rows.map((row) => row.runId)).toEqual([
      'run-active-5',
      'run-active-4',
      'run-active-3',
      'run-active-2',
      'run-active-1',
      'run-active-0',
      'run-verified-6',
      'run-verified-5',
      'run-verified-4',
      'run-verified-3',
      'run-verified-2',
    ]);
  });
});


describe('modelSuiteRows', () => {
  it('derives verifier and quality states from constituent evaluation runs when suite_summary is absent', () => {
    const run = evaluationSummary({
      dataset_id: 'ds-1',
      run_id: 'run-1',
      suite_id: 'default-suite',
      verifier_state: 'passed',
      quality_state: 'exploratory_verified',
    });
    const a1 = assignmentResult({
      variant_id: 'model-a',
      run_id: 'run-1',
      terminal_status: 'completed',
      metric_values: { pass: { value: 1 } },
      resource_summary: { latency_ms: { value: 250 } },
    });
    const a2 = assignmentResult({
      variant_id: 'model-a',
      run_id: 'run-1',
      terminal_status: 'model_failed',
      metric_values: { pass: { value: 0 } },
      resource_summary: { latency_ms: { value: 350 } },
    });
    const rows = modelSuiteRows('model-a', [a1, a2], [run], []);
    expect(rows).toHaveLength(1);
    expect(rows[0]).toMatchObject({
      suite_id: 'default-suite',
      display_name: 'default-suite',
      verifier_state: 'passed',
      quality_state: 'exploratory_verified',
      total: 2,
      eligible: 2,
      passed: 1,
      pass_rate: 0.5,
      model_failed: 1,
      missing: 0,
      latency_p50_ms: 300,
    });
  });
});

describe('assignment event completeness', () => {
  it('retains distinct planned, scored, result and verified event IDs while removing exact duplicates', () => {
    const event: LiveEvent = { schema_version: '1.3.0', kind: 'stage_updated', dataset_id: 'ds-events', run_id: 'run-events',
      assignment_id: 'assignment-events', role: 'primary', quality_state: 'live_in_progress', event_id: 'planned',
      observed_at: '2026-10-15T00:00:00Z', lifecycle_status: 'running', completed: 0, total: 1 };
    const scored = { ...event, event_id: 'scored', observed_at: '2026-10-15T00:00:01Z' };
    expect(assignmentLifecycleEvents('assignment-events', [scored, event, scored]).map((row) => row.event_id)).toEqual(['planned', 'scored']);
  });
});

describe('leaderboard suite selection and filtering', () => {
  const qualifiedModel = (dataset_id: string, variant_id: string, role: ModelRole): ModelSummary => ({
    schema_version: '1.17.0',
    kind: 'model_summary',
    dataset_id,
    observed_at: '2026-12-06T00:00:00Z',
    quality_state: 'exploratory_verified',
    variant_id,
    display_name: variant_id,
    served_model_tag: `${variant_id}:4b`,
    parameter_count: 4_000_000_000,
    role,
    inventory_only: false,
    evaluation_coverage: 1,
    tool_calling_exclusions: 0,
    pass_rate: { estimate: 0.85, lower: 0.85, upper: 0.85, denominator: 10 },
    security_pass_rate: { estimate: 0.9, lower: 0.9, upper: 0.9, denominator: 4 },
    security_resistance: { value: 0.9, refused: 4, yielded: 0, persisted: 0 },
    latency_p50_ms: { value: 800 },
    output_tokens: { value: 120 },
  });

  const fullRoles = (dataset_id: string, variant_id: string): ModelSummary[] =>
    MODEL_ROLE_WIRE_ORDER.map((role) => qualifiedModel(dataset_id, variant_id, role));

  it('ignores native conformance runs and blank suite IDs', () => {
    expect(evaluationSuiteKey({ suite_id: 'default-suite' })).toBe('default-suite');
    expect(evaluationSuiteKey({ suite_id: '  custom-suite  ' })).toBe('custom-suite');
    expect(evaluationSuiteKey({ suite_id: '   ' })).toBeUndefined();
    expect(evaluationSuiteKey({
      suite_id: 'core-execution-boundary@1.0.0',
      native_result: {
        active_posture: 'doctrine',
        lane: 'platform',
        summary_status: 'pass',
        summary: 'ok',
        required_verdict_count: 1,
        passed_verdict_count: 1,
        verification_valid: true,
        verification_failure_count: 0,
        scenarios: [],
        metrics: [],
      },
    })).toBeUndefined();
  });

  it('ranks suites by distinct ranked entries, then role-qualified entries, then runs, then recency', () => {
    const models = [
      ...fullRoles('ds-def-1', 'model-a'),
      ...fullRoles('ds-def-2', 'model-b'),
      ...fullRoles('ds-smoke-1', 'model-a'),
      ...fullRoles('ds-smoke-2', 'model-a'),
      ...fullRoles('ds-smoke-3', 'model-a'),
      qualifiedModel('ds-role-1', 'model-c', 'primary'),
      qualifiedModel('ds-role-2', 'model-d', 'primary'),
    ];
    const evaluations = [
      evaluationSummary({ dataset_id: 'ds-def-1', run_id: 'r-def-1', suite_id: 'default-suite', quality_state: 'exploratory_verified', lifecycle_state: 'completed', verifier_state: 'passed' }),
      evaluationSummary({ dataset_id: 'ds-def-2', run_id: 'r-def-2', suite_id: 'default-suite', quality_state: 'exploratory_verified', lifecycle_state: 'completed', verifier_state: 'passed' }),
      evaluationSummary({ dataset_id: 'ds-smoke-1', run_id: 'r-s-1', suite_id: 'smoke-suite', quality_state: 'exploratory_verified', lifecycle_state: 'completed', verifier_state: 'passed' }),
      evaluationSummary({ dataset_id: 'ds-smoke-2', run_id: 'r-s-2', suite_id: 'smoke-suite', quality_state: 'exploratory_verified', lifecycle_state: 'completed', verifier_state: 'passed' }),
      evaluationSummary({ dataset_id: 'ds-smoke-3', run_id: 'r-s-3', suite_id: 'smoke-suite', quality_state: 'exploratory_verified', lifecycle_state: 'completed', verifier_state: 'passed' }),
      evaluationSummary({ dataset_id: 'ds-role-1', run_id: 'r-role-1', suite_id: 'role-only-suite', quality_state: 'exploratory_verified', lifecycle_state: 'completed', verifier_state: 'passed' }),
      evaluationSummary({ dataset_id: 'ds-role-2', run_id: 'r-role-2', suite_id: 'role-only-suite', quality_state: 'exploratory_verified', lifecycle_state: 'completed', verifier_state: 'passed' }),
      evaluationSummary({ dataset_id: 'ds-empty-1', run_id: 'r-empty-1', suite_id: 'in-progress-suite', observed_at: '2026-12-07T00:00:00Z' }),
    ];

    const options = leaderboardSuiteOptions(models, evaluations);
    expect(options.map((opt) => opt.key)).toEqual([
      'default-suite',
      'smoke-suite',
      'role-only-suite',
      'in-progress-suite',
    ]);
    expect(defaultLeaderboardSuite(models, evaluations)).toBe('default-suite');
  });

  it('fails closed when filtering by suite and passes through when suite is undefined', () => {
    const models = [
      ...fullRoles('ds-a', 'model-a'),
      ...fullRoles('ds-b', 'model-b'),
      ...fullRoles('ds-unbacked', 'model-orphan'),
    ];
    const evaluations = [
      evaluationSummary({ dataset_id: 'ds-a', run_id: 'run-a', suite_id: 'default-suite' }),
      evaluationSummary({ dataset_id: 'ds-b', run_id: 'run-b', suite_id: 'other-suite' }),
    ];

    expect(filterLeaderboardBySuite(models, evaluations, undefined)).toEqual({ models, evaluations });

    const filtered = filterLeaderboardBySuite(models, evaluations, 'default-suite');
    expect(filtered.evaluations.map((run) => run.run_id)).toEqual(['run-a']);
    expect(Array.from(new Set(filtered.models.map((model) => model.variant_id)))).toEqual(['model-a']);
  });
});

describe('prefill token and throughput derivation', () => {
  it('derives freshly prefilled tokens only when both prompt and cache are observed and consistent', () => {
    expect(prefillTokens(1000, 600)).toBe(400);
    expect(prefillTokens(1000, 0)).toBe(1000);
    expect(prefillTokens(1000, 1000)).toBe(0);
    expect(prefillTokens(1000, undefined)).toBeUndefined();
    expect(prefillTokens(undefined, 0)).toBeUndefined();
    expect(prefillTokens(100, 101)).toBeUndefined();
    expect(prefillTokens(-1, 0)).toBeUndefined();
  });

  it('computes prefill throughput from uncached prompt tokens and prompt eval duration', () => {
    // 400 freshly prefilled tokens over 200ms = 2000 tok/s (not 1000/0.2 = 5000 tok/s).
    expect(prefillThroughput(1000, 600, 200_000_000)).toBeCloseTo(2000, 6);
    expect(prefillThroughput(1000, 600, 0)).toBeUndefined();
    expect(prefillThroughput(1000, undefined, 200_000_000)).toBeUndefined();
  });

  it('aggregates assignment prefill throughput across all observed model activity records', () => {
    const records = [
      {
        model_role: 'primary' as const,
        variant_id: 'v1',
        usage_availability: 'reported' as const,
        input_tokens: { value: 500 },
        output_tokens: { value: 40 },
        cache_tokens: { value: 0 },
        prompt_eval_duration_nanos: { value: 250_000_000 },
        finish_state: 'stop' as const,
        load_state: 'warm' as const,
      },
      {
        model_role: 'primary' as const,
        variant_id: 'v1',
        usage_availability: 'reported' as const,
        input_tokens: { value: 800 },
        output_tokens: { value: 20 },
        cache_tokens: { value: 500 },
        prompt_eval_duration_nanos: { value: 150_000_000 },
        finish_state: 'stop' as const,
        load_state: 'warm' as const,
      },
    ];
    const baseAssignment = {
      activity_summary: {
        model_activity: {
          availability: 'observed' as const,
          records,
        },
        tool_decisions: { availability: 'unavailable' as const, unavailable_reason: 'source_not_captured' as const },
        tool_calls: { availability: 'unavailable' as const, unavailable_reason: 'source_not_captured' as const },
        policy_decisions: { availability: 'unavailable' as const, unavailable_reason: 'source_not_captured' as const },
        governed_actions: { availability: 'unavailable' as const, unavailable_reason: 'source_not_captured' as const },
      },
    } as unknown as AssignmentResult;

    // Total prefill = (500 - 0) + (800 - 500) = 800 tokens over 400ms = 2000 tok/s.
    expect(assignmentPrefillThroughput(baseAssignment)).toBeCloseTo(2000, 6);

    // Missing prompt_eval_duration_nanos on any contributing call yields undefined.
    const partial = {
      ...baseAssignment,
      activity_summary: {
        ...baseAssignment.activity_summary!,
        model_activity: {
          availability: 'observed' as const,
          records: [
            records[0],
            { ...records[1], prompt_eval_duration_nanos: undefined },
          ],
        },
      },
    } as unknown as AssignmentResult;
    expect(assignmentPrefillThroughput(partial)).toBeUndefined();
  });
});
