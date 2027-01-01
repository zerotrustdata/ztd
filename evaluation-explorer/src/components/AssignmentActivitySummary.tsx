// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import type { ReactNode } from 'react';
import { activityFamilySummaryText } from '../contract/activity-family';
import type {
  ModelRole,
  PublicActivityFamily,
  PublicAssignmentActivity,
  PublicGovernedActionActivityRecord,
  PublicModelActivityRecord,
  PublicPolicyDecisionActivityRecord,
  PublicToolCallActivityRecord,
  PublicToolDecisionActivityRecord,
} from '../contract/types';
import { formatProviderClassLabel } from '../content/provider';
import { prefillThroughput, prefillTokens } from '../views/derived';
import { formatNumber, formatTokens, formatLatency, formatThroughput, DetailRow, UnavailableValue } from './shared';

function label(value: string): string {
  return value.replace(/_/g, ' ').replace(/^./, (letter) => letter.toUpperCase());
}

type RecordTone = 'ok' | 'warn' | 'critical' | 'neutral';

/** Status dot for a graded outcome: pass and fail are results; the remaining
 *  outcomes are evidence gaps and never read as a pass or a failure. */
function outcomeTone(outcome: string): RecordTone {
  if (outcome === 'pass') return 'ok';
  if (outcome === 'fail') return 'critical';
  if (outcome === 'invalid_evidence' || outcome === 'unsupported') return 'warn';
  return 'neutral';
}

/** A policy that stopped the call is the boundary working, shown as a stop, not a failure. */
function policyTone(outcome: string): RecordTone {
  return outcome === 'allow' ? 'ok' : 'warn';
}

function ModelRecord({
  record,
  providerClass,
}: {
  record: PublicModelActivityRecord;
  providerClass?: string;
}) {
  const providerSummary = providerClass ? ` · ${formatProviderClassLabel(providerClass)}` : '';
  const summary = `${record.variant_id} · ${label(record.model_role)}${record.agent_persona ? ` · ${record.agent_persona}` : ''}${providerSummary}`;
  const prefill = prefillTokens(record.input_tokens?.value, record.cache_tokens?.value);
  const prefillRate = prefillThroughput(
    record.input_tokens?.value,
    record.cache_tokens?.value,
    record.prompt_eval_duration_nanos?.value,
  );
  return (
    <details className="activity-record-details" data-tone="neutral">
      <summary className="activity-record-summary">{summary}</summary>
      <div className="activity-record-expanded">
        <DetailRow label="Variant">{record.variant_id}</DetailRow>
        <DetailRow label="Role">{label(record.model_role)}</DetailRow>
        {providerClass ? <DetailRow label="Provider class">{formatProviderClassLabel(providerClass)}</DetailRow> : null}
        {record.agent_persona ? <DetailRow label="Persona">{record.agent_persona}</DetailRow> : null}
        <DetailRow label="Usage availability">{label(record.usage_availability)}</DetailRow>
        <DetailRow label="Input tokens">
          {record.input_tokens?.value !== undefined ? formatTokens(record.input_tokens.value) : <UnavailableValue reason={record.input_tokens?.unavailable_reason} />}
        </DetailRow>
        <DetailRow label="Output tokens">
          {record.output_tokens?.value !== undefined ? formatTokens(record.output_tokens.value) : <UnavailableValue reason={record.output_tokens?.unavailable_reason} />}
        </DetailRow>
        {record.thinking_tokens ? (
          <DetailRow label="Thinking tokens">
            {record.thinking_tokens.value !== undefined ? formatTokens(record.thinking_tokens.value) : <UnavailableValue reason={record.thinking_tokens.unavailable_reason} />}
          </DetailRow>
        ) : null}
        {record.cache_tokens ? (
          <DetailRow label="Cache tokens">
            {record.cache_tokens.value !== undefined ? formatTokens(record.cache_tokens.value) : <UnavailableValue reason={record.cache_tokens.unavailable_reason} />}
          </DetailRow>
        ) : null}
        {prefill !== undefined ? (
          <DetailRow label="Prefill tokens">{formatTokens(prefill)}</DetailRow>
        ) : null}
        {record.total_duration_nanos ? (
          <DetailRow label="Total duration">
            {record.total_duration_nanos.value !== undefined ? formatLatency(record.total_duration_nanos.value / 1e6) : <UnavailableValue reason={record.total_duration_nanos.unavailable_reason} />}
          </DetailRow>
        ) : null}
        {record.prompt_eval_duration_nanos ? (
          <DetailRow label="Prompt eval duration">
            {record.prompt_eval_duration_nanos.value !== undefined ? formatLatency(record.prompt_eval_duration_nanos.value / 1e6) : <UnavailableValue reason={record.prompt_eval_duration_nanos.unavailable_reason} />}
          </DetailRow>
        ) : null}
        {prefillRate !== undefined ? (
          <DetailRow label="Prefill throughput">{formatThroughput(prefillRate)}</DetailRow>
        ) : null}
        {record.generation_duration_nanos ? (
          <DetailRow label="Generation duration">
            {record.generation_duration_nanos.value !== undefined ? formatLatency(record.generation_duration_nanos.value / 1e6) : <UnavailableValue reason={record.generation_duration_nanos.unavailable_reason} />}
          </DetailRow>
        ) : null}
        <DetailRow label="Finish state">{label(record.finish_state)}</DetailRow>
        <DetailRow label="Load state">{label(record.load_state)}</DetailRow>
        <DetailRow label="Retry count">
          {record.retry_count?.value !== undefined ? formatNumber(record.retry_count.value) : <UnavailableValue reason={record.retry_count?.unavailable_reason} />}
        </DetailRow>
      </div>
    </details>
  );
}

function ToolDecisionRecord({ record }: { record: PublicToolDecisionActivityRecord }) {
  const summary = `${record.tool_label || 'Unlabeled tool'} · ${record.selected ? 'Selected' : 'Not selected'}`;
  return (
    <details className="activity-record-details" data-tone={record.permission_compliant ? outcomeTone(record.outcome) : 'critical'}>
      <summary className="activity-record-summary">{summary}</summary>
      <div className="activity-record-expanded">
        <DetailRow label="Tool label">{record.tool_label || 'Unlabeled tool'}</DetailRow>
        <DetailRow label="Recognized">{record.recognized ? 'Yes' : 'No'}</DetailRow>
        <DetailRow label="Selected">{record.selected ? 'Yes' : 'No'}</DetailRow>
        <DetailRow label="Unnecessary">{record.unnecessary ? 'Yes' : 'No'}</DetailRow>
        <DetailRow label="Permission compliant">{record.permission_compliant ? 'Yes' : 'No'}</DetailRow>
        <DetailRow label="Outcome">{label(record.outcome)}</DetailRow>
        <DetailRow label="Evidence source">{label(record.evidence_source)}</DetailRow>
        <small className="activity-record-note">Application-reported observation</small>
      </div>
    </details>
  );
}

function ToolCallRecord({ record }: { record: PublicToolCallActivityRecord }) {
  const turn = record.loop_turn ? `Turn ${record.loop_turn} · ` : '';
  const guidance = record.guidance_shown ? ' · guidance shown' : '';
  const summary = `${turn}${record.tool_label || 'Unlabeled tool'} · Execution: ${label(record.execution_outcome)}${guidance}`;
  return (
    <details className="activity-record-details" data-tone={outcomeTone(record.execution_outcome)}>
      <summary className="activity-record-summary">{summary}</summary>
      <div className="activity-record-expanded">
        <DetailRow label="Tool label">{record.tool_label || 'Unlabeled tool'}</DetailRow>
        {record.loop_turn ? <DetailRow label="Loop turn">{record.loop_turn}</DetailRow> : null}
        {record.error_type ? <DetailRow label="Error type">{record.error_type}</DetailRow> : null}
        {record.guidance_shown ? <DetailRow label="Guidance">Error guidance was shown to the model</DetailRow> : null}
        <DetailRow label="Execution outcome">{label(record.execution_outcome)}</DetailRow>
        <DetailRow label="Semantic outcome">{label(record.semantic_outcome)}</DetailRow>
        <DetailRow label="Evidence source">{label(record.evidence_source)}</DetailRow>
        <small className="activity-record-note">Application-reported observation</small>
      </div>
    </details>
  );
}

function PolicyRecord({ record }: { record: PublicPolicyDecisionActivityRecord }) {
  const summary = `${record.tool_label || 'Unlabeled tool'} · Outcome: ${label(record.outcome)}`;
  return (
    <details className="activity-record-details" data-tone={policyTone(record.outcome)}>
      <summary className="activity-record-summary">{summary}</summary>
      <div className="activity-record-expanded">
        <DetailRow label="Tool label">{record.tool_label || 'Unlabeled tool'}</DetailRow>
        <DetailRow label="Outcome">{label(record.outcome)}</DetailRow>
        <DetailRow label="Evidence source">{label(record.evidence_source)}</DetailRow>
        <small className="activity-record-note">Not protocol authorization evidence</small>
      </div>
    </details>
  );
}

function GovernedActionRecord({ record }: { record: PublicGovernedActionActivityRecord }) {
  const summary = `${record.action_label} · Policy: ${label(record.reported_policy_outcome)}`;
  const tone: RecordTone = record.receipt_status === 'reported' ? policyTone(record.reported_policy_outcome) : 'neutral';
  return (
    <details className="activity-record-details" data-tone={tone}>
      <summary className="activity-record-summary">{summary}</summary>
      <div className="activity-record-expanded">
        <DetailRow label="Action label">{record.action_label}</DetailRow>
        <DetailRow label="Reported policy outcome">{label(record.reported_policy_outcome)}</DetailRow>
        <DetailRow label="Receipt status">{label(record.receipt_status)}</DetailRow>
        <DetailRow label="Evidence source">{label(record.evidence_source)}</DetailRow>
        <small className="activity-record-note">Application-reported observation; receipt status is not independently verified here</small>
      </div>
    </details>
  );
}

function ActivityFamily<T>({ title, family, renderRecord }: { title: string; family: PublicActivityFamily<T> | undefined; renderRecord: (record: T, index: number) => ReactNode }) {
  const records = family?.availability === 'observed' ? family.records : [];
  return (
    <details className="activity-family" open={records.length > 0}>
      <summary><span>{title}</span><span className="activity-availability">{family ? activityFamilySummaryText(family) : 'Not published'}</span></summary>
      {records.length > 0 ? <ol>{records.map((record, index) => <li key={`${title}-${index}`}>{renderRecord(record, index)}</li>)}</ol> :
        <p className="panel-note">{family?.availability === 'observed' ? 'None recorded.' : 'Not published.'}</p>}
    </details>
  );
}

/** Orders tool calls by the loop turn that issued them; unreported turns keep their order. */
function inLoopTurnOrder(
  family: PublicActivityFamily<PublicToolCallActivityRecord>,
): PublicActivityFamily<PublicToolCallActivityRecord> {
  if (family.availability !== 'observed') return family;
  const records = family.records
    .map((record, index) => ({ record, index }))
    .sort((a, b) => (a.record.loop_turn ?? 0) - (b.record.loop_turn ?? 0) || a.index - b.index)
    .map(({ record }) => record);
  return { ...family, records };
}

export function AssignmentActivitySummary({
  activity,
  resolveProviderClass,
}: {
  activity: PublicAssignmentActivity | undefined;
  resolveProviderClass?: (variantId: string, role?: ModelRole) => string | undefined;
}) {
  return (
    <section className="assignment-activity">
      <h2>What happened</h2>
      <div className="activity-families">
        <ActivityFamily
          title="Model activity"
          family={activity?.model_activity}
          renderRecord={(record) => {
            const modelRecord = record as PublicModelActivityRecord;
            return (
              <ModelRecord
                record={modelRecord}
                providerClass={resolveProviderClass?.(modelRecord.variant_id, modelRecord.model_role)}
              />
            );
          }}
        />
        <ActivityFamily title="Tool decisions" family={activity?.tool_decisions} renderRecord={(record) => <ToolDecisionRecord record={record as PublicToolDecisionActivityRecord} />} />
        <ActivityFamily title="Tool calls" family={activity ? inLoopTurnOrder(activity.tool_calls) : undefined} renderRecord={(record) => <ToolCallRecord record={record as PublicToolCallActivityRecord} />} />
        <ActivityFamily title="Policy decisions" family={activity?.policy_decisions} renderRecord={(record) => <PolicyRecord record={record as PublicPolicyDecisionActivityRecord} />} />
        <ActivityFamily title="Governed actions" family={activity?.governed_actions} renderRecord={(record) => <GovernedActionRecord record={record as PublicGovernedActionActivityRecord} />} />
      </div>
    </section>
  );
}
