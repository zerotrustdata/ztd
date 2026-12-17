// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { describe, expect, it } from 'vitest';
import { decodeCampaignProjectionEnvelope } from '../src/contract/campaign-wire';
import { activityFamilySummaryText, normalizeActivityFamily, parseWireActivityFamily } from '../src/contract/activity-family';
import { fixtureCampaignResultEnvelope, fixtureEnrichedAssignmentResult } from '../src/fixtures/fixtures';
import { decodeViewRecord } from '../src/contract/validators';

describe('activity-family wire parsing', () => {
  it('accepts unavailable families when protobuf omits records', () => {
    const family = parseWireActivityFamily(
      {
        availability: 'PUBLIC_ACTIVITY_AVAILABILITY_UNAVAILABLE',
        unavailable_reason: 'PUBLIC_UNAVAILABLE_REASON_SOURCE_NOT_CAPTURED',
      },
      'activity.tool_decisions',
      () => ({}),
    );
    expect(family.records).toEqual([]);
    expect(normalizeActivityFamily(family)).toEqual({
      availability: 'unavailable',
      unavailable_reason: 'source_not_captured',
    });
  });

  it('decodes campaign envelopes with omitted activity records', () => {
    expect(() => decodeCampaignProjectionEnvelope(fixtureCampaignResultEnvelope)).not.toThrow();
  });

  it('names activity families omitted for the record bound', () => {
    const record = fixtureCampaignResultEnvelope.record as unknown as { activity_summary: object };
    const omitted = { availability: 'PUBLIC_ACTIVITY_AVAILABILITY_UNAVAILABLE', unavailable_reason: 'PUBLIC_UNAVAILABLE_REASON_RECORD_BOUND_EXCEEDED' };
    const envelope = {
      ...fixtureCampaignResultEnvelope,
      record: {
        ...record,
        activity_summary: {
          ...record.activity_summary,
          model_activity: omitted,
          tool_decisions: omitted,
          tool_calls: omitted,
          policy_decisions: omitted,
          governed_actions: omitted,
        },
      },
    };
    expect(() => decodeCampaignProjectionEnvelope(envelope)).not.toThrow();
    const family = parseWireActivityFamily(omitted, 'activity.tool_calls', () => ({}));
    const view = normalizeActivityFamily(family);
    expect(view).toEqual({ availability: 'unavailable', unavailable_reason: 'record_bound_exceeded' });
    expect(activityFamilySummaryText(view)).toBe('Unavailable: record bound exceeded');
  });
});

describe('activity family record counts and model-written tool labels', () => {
  const longMultilineTool = '.\n\nWait, maybe retry against "."\n' + 'x'.repeat(1200);
  const wireRecords: Record<string, unknown> = {
    model_activity: {
      model_role: 'MODEL_CAMPAIGN_ROLE_PRIMARY',
      variant_id: 'qwen3-4b',
      usage_availability: 'EVALUATION_USAGE_AVAILABILITY_REPORTED',
      finish_state: 'PUBLIC_FINISH_STATE_STOP',
      load_state: 'EVALUATION_LOAD_STATE_WARM',
    },
    tool_decisions: {
      tool_label: longMultilineTool,
      outcome: 'EVALUATION_VERDICT_STATUS_FAIL',
      evidence_source: 'PUBLIC_EVIDENCE_SOURCE_APPLICATION_REPORTED',
    },
    tool_calls: {
      tool_label: longMultilineTool,
      execution_outcome: 'EVALUATION_VERDICT_STATUS_FAIL',
      semantic_outcome: 'EVALUATION_VERDICT_STATUS_FAIL',
      evidence_source: 'PUBLIC_EVIDENCE_SOURCE_APPLICATION_REPORTED',
    },
    policy_decisions: {
      tool_label: longMultilineTool,
      outcome: 'EVALUATION_POLICY_DECISION_OUTCOME_ALLOW',
      evidence_source: 'PUBLIC_EVIDENCE_SOURCE_APPLICATION_REPORTED',
    },
    governed_actions: {
      action_label: 'file_read',
      reported_policy_outcome: 'EVALUATION_POLICY_DECISION_OUTCOME_ALLOW',
      receipt_status: 'PUBLIC_RECEIPT_STATUS_UNAVAILABLE',
      evidence_source: 'PUBLIC_EVIDENCE_SOURCE_APPLICATION_REPORTED',
    },
  };
  const viewRecords: Record<string, unknown> = {
    model_activity: {
      model_role: 'primary',
      variant_id: 'qwen3-4b',
      usage_availability: 'reported',
      finish_state: 'stop',
      load_state: 'warm',
    },
    tool_decisions: {
      tool_label: longMultilineTool,
      recognized: false,
      selected: false,
      permission_compliant: true,
      unnecessary: false,
      outcome: 'fail',
      evidence_source: 'application_reported',
    },
    tool_calls: { tool_label: longMultilineTool, execution_outcome: 'fail', semantic_outcome: 'fail', evidence_source: 'application_reported' },
    policy_decisions: { tool_label: longMultilineTool, outcome: 'allow', evidence_source: 'application_reported' },
    governed_actions: { action_label: 'file_read', reported_policy_outcome: 'allow', receipt_status: 'unavailable', evidence_source: 'application_reported' },
  };

  const wireEnvelope = (family: string, count: number) => {
    const record = fixtureCampaignResultEnvelope.record as unknown as { activity_summary: object };
    return {
      ...fixtureCampaignResultEnvelope,
      record: {
        ...record,
        activity_summary: {
          ...record.activity_summary,
          [family]: { availability: 'PUBLIC_ACTIVITY_AVAILABILITY_OBSERVED', records: Array(count).fill(wireRecords[family]) },
        },
      },
    };
  };
  const viewResult = (family: string, count: number) => ({
    ...fixtureEnrichedAssignmentResult,
    activity_summary: {
      ...fixtureEnrichedAssignmentResult.activity_summary,
      [family]: { availability: 'observed', records: Array(count).fill(viewRecords[family]) },
    },
  });

  for (const family of Object.keys(wireRecords)) {
    it(`accepts large ${family} arrays and verbatim tool labels on the wire and in the view`, () => {
      expect(() => decodeCampaignProjectionEnvelope(wireEnvelope(family, 200))).not.toThrow();
      expect(() => decodeViewRecord('assignment_result', viewResult(family, 200))).not.toThrow();
    });
  }
});
