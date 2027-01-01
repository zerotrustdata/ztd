// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// The Judge cell of a live assignment row: every pinned-judge inference on the
// assignment, as it starts and completes, with everything recorded about it.

import type { LiveJudgeActivity, LiveJudgeFailure } from '../contract/types';
import { formatProviderClassLabel } from '../content/provider';
import { formatLatency, formatNumber, formatThroughput } from '../utils/format';
import { prefillThroughput, prefillTokens } from '../views/derived';

const NANOS_PER_MILLISECOND = 1_000_000;

const JUDGE_FAILURE_LABELS: Record<LiveJudgeFailure, string> = {
  request_invalid: 'request invalid',
  dispatch_failed: 'dispatch failed',
  response_mismatch: 'response mismatch',
  result_digest: 'result digest mismatch',
  verdict_invalid: 'verdict invalid',
  receipt_unverified: 'receipt unverified',
  repetition: 'stopped repeating',
};

function judgmentLabel(judgment: LiveJudgeActivity): string {
  switch (judgment.subject) {
    case 'criterion':
      return judgment.criterion_id ?? 'criterion';
    case 'final_reply':
      return 'Diagnosis quality';
    case 'memory':
      return 'Memory quality';
  }
}

function verdictLabel(judgment: LiveJudgeActivity): string {
  switch (judgment.state) {
    case 'judging':
      return 'Judging…';
    case 'met':
      return 'Met';
    case 'not_met':
      return 'Not met';
    case 'scored':
      return `Score ${judgment.score}/5`;
    case 'failed':
      return `Failed: ${judgment.failure ? JUDGE_FAILURE_LABELS[judgment.failure] : 'unknown'}`;
  }
}

function nanos(value: number | undefined): string | undefined {
  return value === undefined ? undefined : formatLatency(value / NANOS_PER_MILLISECOND);
}

function tokens(value: number | undefined): string | undefined {
  return value === undefined ? undefined : formatNumber(value);
}

/** Output tokens per second of generation, from the signed result. */
function judgeThroughput(judgment: LiveJudgeActivity): string | undefined {
  const { completion_tokens: completion, generation_duration_ns: generation } = judgment;
  if (completion === undefined || generation === undefined || generation <= 0) return undefined;
  return formatThroughput(completion / (generation / 1_000_000_000));
}

/** Prefill tokens per second using uncached prompt tokens and provider prompt eval time. */
function judgePrefillThroughput(judgment: LiveJudgeActivity): string | undefined {
  const rate = prefillThroughput(judgment.prompt_tokens, judgment.cache_tokens, judgment.prompt_eval_duration_ns);
  return rate === undefined ? undefined : formatThroughput(rate);
}

function judgmentDetails(judgment: LiveJudgeActivity, providerClass?: string): Array<[string, string | undefined]> {
  const prefill = prefillTokens(judgment.prompt_tokens, judgment.cache_tokens);
  return [
    ['Judge model', judgment.served_model_tag],
    ['Judge variant', judgment.judge_variant_id],
    ['Provider class', providerClass ? formatProviderClassLabel(providerClass) : undefined],
    ['Model digest', judgment.model_digest],
    ['Rubric', judgment.rubric_version],
    ['Position', `${judgment.index} of ${judgment.count}`],
    ['Rationale', judgment.rationale],
    ['Tokens in', tokens(judgment.prompt_tokens)],
    ['Tokens out', tokens(judgment.completion_tokens)],
    ['Thinking tokens', tokens(judgment.thinking_tokens)],
    ['Cache tokens', tokens(judgment.cache_tokens)],
    ['Prefill tokens', tokens(prefill)],
    ['Usage', judgment.state === 'judging' ? undefined : judgment.usage_reported ? 'reported' : 'not reported'],
    ['Load', nanos(judgment.load_duration_ns)],
    ['Prompt eval', nanos(judgment.prompt_eval_duration_ns)],
    ['Prefill throughput', judgePrefillThroughput(judgment)],
    ['Generation', nanos(judgment.generation_duration_ns)],
    ['Total (provider)', nanos(judgment.total_duration_ns)],
    ['Time to first token', nanos(judgment.time_to_first_token_ns)],
    ['Throughput', judgeThroughput(judgment)],
    ['Finish reason', judgment.finish_reason],
    ['Executed at', judgment.executed_at_unix_ms === undefined ? undefined : new Date(judgment.executed_at_unix_ms).toISOString()],
    ['Wall time (live)', nanos(judgment.dispatch_elapsed_ns)],
    ['Attempt', judgment.provider_attempt_id],
    ['Transaction', judgment.transaction_id],
  ];
}

/** The row summary: judge model, judgments done, verdicts, time, and tokens. */
function judgeSummary(judgments: LiveJudgeActivity[]): string {
  const phases = new Map<string, number>();
  for (const judgment of judgments) phases.set(judgment.subject === 'criterion' ? 'criterion' : 'quality', judgment.count);
  const expected = [...phases.values()].reduce((sum, count) => sum + count, 0);
  const done = judgments.filter((judgment) => judgment.state !== 'judging');
  const verdicts: string[] = [];
  const met = done.filter((judgment) => judgment.state === 'met').length;
  const notMet = done.filter((judgment) => judgment.state === 'not_met').length;
  if (met + notMet > 0) verdicts.push(`${met} met`, `${notMet} not met`);
  const scores = done.filter((judgment) => judgment.state === 'scored').map((judgment) => `${judgment.score}/5`);
  if (scores.length > 0) verdicts.push(`scores ${scores.join(', ')}`);
  const failed = done.filter((judgment) => judgment.state === 'failed').length;
  if (failed > 0) verdicts.push(`${failed} failed`);
  const uniqueAttempts = new Map<string, LiveJudgeActivity>();
  for (const judgment of done) {
    const attemptKey = judgment.provider_attempt_id ?? `${judgment.subject}:${judgment.criterion_id ?? ''}:${judgment.index}`;
    if (!uniqueAttempts.has(attemptKey)) uniqueAttempts.set(attemptKey, judgment);
  }
  const uniqueDone = [...uniqueAttempts.values()];
  const sum = (field: 'total_duration_ns' | 'prompt_tokens' | 'completion_tokens' | 'thinking_tokens' | 'cache_tokens') =>
    uniqueDone.reduce((total, judgment) => total + (judgment[field] ?? 0), 0);
  const hasField = (field: 'thinking_tokens' | 'cache_tokens') =>
    uniqueDone.some((judgment) => judgment[field] !== undefined);
  const parts = [judgments[0]!.served_model_tag, `${done.length}/${expected} judged`, ...verdicts];
  if (sum('total_duration_ns') > 0) parts.push(nanos(sum('total_duration_ns'))!);
  const promptTokens = sum('prompt_tokens');
  const completionTokens = sum('completion_tokens');
  const thinkingTokens = sum('thinking_tokens');
  const cacheTokens = sum('cache_tokens');
  if (promptTokens + completionTokens + thinkingTokens + cacheTokens > 0) {
    const tokenParts = [`${formatNumber(promptTokens)} in`];
    if (hasField('thinking_tokens')) tokenParts.push(`${formatNumber(thinkingTokens)} think`);
    tokenParts.push(`${formatNumber(completionTokens)} out`);
    if (hasField('cache_tokens')) tokenParts.push(`${formatNumber(cacheTokens)} cache`);
    parts.push(`${tokenParts.join(' / ')} tok`);
  }
  return parts.join(' · ');
}

/** Tone for a judgment based on its state and score. */
export function judgeTone(judgment: LiveJudgeActivity): 'ok' | 'warn' | 'critical' | undefined {
  switch (judgment.state) {
    case 'met':
      return 'ok';
    case 'not_met':
    case 'failed':
      return 'critical';
    case 'scored':
      if (judgment.score === undefined) return undefined;
      if (judgment.score >= 4) return 'ok';
      if (judgment.score === 3) return 'warn';
      return 'critical';
    case 'judging':
      return undefined;
  }
}

/** The Judge cell of one assignment row. */
export function JudgeActivity({
  judgments,
  resolveProviderClass,
}: {
  judgments: LiveJudgeActivity[];
  resolveProviderClass?: (variantId: string) => string | undefined;
}) {
  return (
    <div className="judge-activity" role="group" aria-label="Judge">
      <span className="judge-summary">{judgeSummary(judgments)}</span>
      <div className="judge-judgments">
        {judgments.map((judgment) => {
          const providerClass = resolveProviderClass?.(judgment.judge_variant_id);
          return (
            <details
              key={judgment.provider_attempt_id ? `${judgment.provider_attempt_id}:${judgment.subject}:${judgment.criterion_id ?? ''}` : `${judgment.subject}:${judgment.criterion_id ?? ''}`}
              className="judge-judgment"
              data-state={judgment.state}
              data-score={judgment.score}
              data-tone={judgeTone(judgment)}
            >
              <summary>
                <span className="judge-subject">{judgmentLabel(judgment)}</span>
                <span className="judge-verdict">{verdictLabel(judgment)}</span>
              </summary>
              <dl>
                {judgmentDetails(judgment, providerClass).filter((entry): entry is [string, string] => entry[1] !== undefined && entry[1] !== '').map(([label, value]) => (
                  <div key={label}><dt>{label}</dt><dd>{value}</dd></div>
                ))}
              </dl>
            </details>
          );
        })}
      </div>
    </div>
  );
}
