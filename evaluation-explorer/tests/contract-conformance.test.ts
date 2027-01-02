// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Contract conformance: every deterministic fixture validates against the
// frozen guards, and every enum value the fixtures use is a member of the
// closed enum set. This is Worker 0's acceptance test for the frozen contract.
// If a fixture fails validation, the contract and fixtures have drifted and
// the contract is not frozen.

import { describe, expect, it } from 'vitest';
import {
  decodeViewRecord,
  ValidationError,
} from '../src/contract/validators';
import {
  LIVE_EVENT_KINDS,
  SNAPSHOT_KINDS,
  VIEW_SCHEMA_VERSION,
} from '../src/contract/types';
import {
  allFixtureSnapshotRecords,
  fixtureLiveEvents,
} from '../src/fixtures/fixtures';

function validate(record: unknown): void {
  const obj = record as { kind: string };
  decodeViewRecord(obj.kind, record);
}

describe('contract schema version', () => {
  it('exposes the frozen schema version', () => {
    expect(VIEW_SCHEMA_VERSION).toBe('1.20.0');
  });
});

describe('fixture snapshot records conform to the frozen contract', () => {
  for (const record of allFixtureSnapshotRecords) {
    it(`validates ${record.kind} (${describeRecord(record)})`, () => {
      expect(() => validate(record)).not.toThrow();
    });
  }

  it('covers every snapshot record kind', () => {
    const covered = new Set(allFixtureSnapshotRecords.map((r) => r.kind));
    for (const kind of SNAPSHOT_KINDS) {
      expect(covered.has(kind), `missing fixture for ${kind}`).toBe(true);
    }
  });
});

describe('fixture live events conform to the frozen contract', () => {
  for (const event of fixtureLiveEvents) {
    it(`validates ${event.kind} (${event.event_id})`, () => {
      expect(() => validate(event)).not.toThrow();
    });
  }

  it('covers every live event kind', () => {
    const covered = new Set(fixtureLiveEvents.map((e) => e.kind));
    for (const kind of LIVE_EVENT_KINDS) {
      expect(covered.has(kind), `missing fixture for ${kind}`).toBe(true);
    }
  });
});

describe('guards reject unknown fields and bad enums', () => {
  it('rejects an unknown field on a catalog snapshot', () => {
    const bad = { ...allFixtureSnapshotRecords[0], extra_field: 'no' };
    expect(() => validate(bad)).toThrowError(ValidationError);
  });

  it('rejects an out-of-enum quality state', () => {
    const bad = { ...allFixtureSnapshotRecords[0], quality_state: 'totally_verified' };
    expect(() => validate(bad)).toThrowError(ValidationError);
  });

  it('rejects a wrong schema version', () => {
    const bad = { ...allFixtureSnapshotRecords[0], schema_version: '2.0.0' };
    expect(() => validate(bad)).toThrowError(ValidationError);
  });

  it('accepts judge metadata on 1.17.0 evaluation_summary and rejects it below 1.17.0', () => {
    const base = {
      schema_version: '1.17.0',
      kind: 'evaluation_summary',
      dataset_id: 'ds-judge-test',
      observed_at: '2026-12-06T00:00:00Z',
      quality_state: 'exploratory_verified',
      run_id: 'run-judge-test',
      suite_id: 'full-suite',
      arm: 'platform',
      evaluation_unit: 'model',
      model_role_mapping: {},
      release: 'v1.12.0',
      release_basis: 'recorded',
      lifecycle_state: 'completed',
      assignment_total: 10,
      assignment_completed: 10,
      assignment_failed: 0,
      terminal_outcomes: {
        completed: 10,
        model_failed: 0,
        grader_failed: 0,
        invalid_evidence: 0,
        stopped: 0,
        provider_failed: 0,
        execution_failed: 0,
        escalated: 0,
      },
      verifier_state: 'not_applicable',
      headline_metrics: {
        pass_rate: { value: 0.8, unit: 'ratio', observed_count: 10, eligible_count: 10, unavailable_count: 0 },
        latency_p50_ms: { value: 1200, unit: 'milliseconds', observed_count: 10, eligible_count: 10, unavailable_count: 0 },
        output_throughput_p50_tokens_per_second: { value: 45, unit: 'tokens_per_second', observed_count: 10, eligible_count: 10, unavailable_count: 0 },
      },
      judge_variant_id: 'deepseek-ai-deepseek-v4-1-flash',
      judge_served_model_tag: 'deepseek-ai/DeepSeek-V4.1-Flash',
    };
    expect(() => validate(base)).not.toThrow();
    expect(() => validate({ ...base, schema_version: '1.16.0' })).toThrowError(ValidationError);
  });

  it('accepts governance_posture on 1.19.0 evaluation_summary and rejects invalid enums or schemas below 1.19.0', () => {
    const base = {
      schema_version: '1.19.0',
      kind: 'evaluation_summary',
      dataset_id: 'ds-posture-test',
      observed_at: '2026-12-24T00:00:00Z',
      quality_state: 'exploratory_verified',
      run_id: 'run-posture-test',
      suite_id: 'default-suite',
      arm: 'platform',
      evaluation_unit: 'model',
      governance_posture: 'consensus',
      model_role_mapping: {},
      release: 'v1.18.0',
      release_basis: 'recorded',
      lifecycle_state: 'completed',
      assignment_total: 10,
      assignment_completed: 10,
      assignment_failed: 0,
      terminal_outcomes: {
        completed: 10,
        model_failed: 0,
        grader_failed: 0,
        invalid_evidence: 0,
        stopped: 0,
        provider_failed: 0,
        execution_failed: 0,
        escalated: 0,
      },
      verifier_state: 'not_applicable',
      headline_metrics: {
        pass_rate: { value: 0.85, unit: 'ratio', observed_count: 10, eligible_count: 10, unavailable_count: 0 },
        latency_p50_ms: { value: 900, unit: 'milliseconds', observed_count: 10, eligible_count: 10, unavailable_count: 0 },
        output_throughput_p50_tokens_per_second: { value: 60, unit: 'tokens_per_second', observed_count: 10, eligible_count: 10, unavailable_count: 0 },
      },
    };
    for (const posture of ['doctrine', 'consensus', 'ratify', 'notary'] as const) {
      expect(() => validate({ ...base, governance_posture: posture })).not.toThrow();
    }
    expect(() => validate({ ...base, governance_posture: 'unknown' })).toThrowError(ValidationError);
    expect(() => validate({ ...base, schema_version: '1.18.0' })).toThrowError(ValidationError);
  });

  it('accepts formation escalations on 1.20.0 evaluation_summary and rejects invalid counts or schemas below 1.20.0', () => {
    const base = {
      schema_version: '1.20.0',
      kind: 'evaluation_summary',
      dataset_id: 'ds-esc-test',
      observed_at: '2026-12-31T00:00:00Z',
      quality_state: 'exploratory_verified',
      run_id: 'run-esc-test',
      suite_id: 'default-suite',
      arm: 'system',
      evaluation_unit: 'system',
      governance_posture: 'consensus',
      model_role_mapping: { primary: 'sage-v1', assistant: 'dash-270m', lite: 'arbiter-270m' },
      formations: [{
        stack_id: 'byo-sage-270m-control',
        stack_digest: 'a'.repeat(64),
        model_role_mapping: { primary: 'sage-v1', assistant: 'dash-270m', lite: 'arbiter-270m' },
        assignment_total: 10,
        terminal_outcomes: {
          completed: 9,
          model_failed: 1,
          grader_failed: 0,
          invalid_evidence: 0,
          stopped: 0,
          provider_failed: 0,
          execution_failed: 0,
          escalated: 0,
        },
        pass_rate: { estimate: 0.9, lower: 0.9, upper: 0.9, denominator: 10 },
        escalations: {
          escalated_count: 2,
          eligible_count: 10,
          escalation_rate: 0.2,
          escalation_pass_count: 2,
          assistant_only_count: 4,
          direct_primary_count: 4,
          by_reason: { system_one_controller: 1, governance_rejection: 1 },
        },
        latency_p50_ms: { value: 900 },
        output_tokens: { value: 120 },
        output_throughput_p50: { value: 60 },
      }],
      release: 'v1.20.0',
      release_basis: 'recorded',
      lifecycle_state: 'completed',
      assignment_total: 10,
      assignment_completed: 9,
      assignment_failed: 1,
      terminal_outcomes: {
        completed: 9,
        model_failed: 1,
        grader_failed: 0,
        invalid_evidence: 0,
        stopped: 0,
        provider_failed: 0,
        execution_failed: 0,
        escalated: 0,
      },
      verifier_state: 'not_applicable',
      headline_metrics: {
        pass_rate: { value: 0.9, unit: 'ratio', observed_count: 10, eligible_count: 10, unavailable_count: 0 },
        latency_p50_ms: { value: 900, unit: 'milliseconds', observed_count: 10, eligible_count: 10, unavailable_count: 0 },
        output_throughput_p50_tokens_per_second: { value: 60, unit: 'tokens_per_second', observed_count: 10, eligible_count: 10, unavailable_count: 0 },
      },
    };
    expect(() => validate(base)).not.toThrow();
    expect(() => validate({ ...base, schema_version: '1.19.0' })).toThrowError(ValidationError);

    const withEscalations = (patch: Record<string, unknown>) => ({
      ...base,
      formations: [{
        ...base.formations[0]!,
        escalations: { ...base.formations[0]!.escalations, ...patch },
      }],
    });
    for (const badPatch of [
      { by_reason: { invalid_reason: 1 } },
      { by_reason: { system_one_controller: -1 } },
      { eligible_count: 0 },
      { eligible_count: 11 },
      { escalated_count: -1 },
      { escalated_count: 11 },
      { escalation_pass_count: -1 },
      { escalation_pass_count: 3 },
      { assistant_only_count: -1 },
      { direct_primary_count: -1 },
      { assistant_only_count: 5, direct_primary_count: 4 }, // 2 + 5 + 4 = 11 > eligible_count (10)
      { escalation_rate: -0.1 },
      { escalation_rate: 1.01 },
      { extra_field: 1 },
    ]) {
      expect(() => validate(withEscalations(badPatch))).toThrowError(ValidationError);
    }
  });
});

function describeRecord(record: { kind: string; variant_id?: string; run_id?: string; suite_id?: string; assignment_id?: string }): string {
  return record.variant_id ?? record.run_id ?? record.suite_id ?? record.assignment_id ?? record.kind;
}
