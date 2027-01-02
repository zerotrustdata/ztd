// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// One case of a run: its verdict, each graded check, and what the model saw
// and said.

import { useState } from 'react';
import { duration, enumLabel, parseTarget, percent } from '../../lib/eval/format';
import type { Grade, RunCaseDetail, Transcript, TranscriptToolCall } from '../../lib/eval/model';
import { runCaseQuery, transcriptQuery } from '../../lib/eval/queries';
import { caseResult } from '../../lib/eval/results';
import { useEvalQuery } from '../../state/evalData';
import { EvalLink, EvalStatus, QueryError, QueryView } from './common';

const GRADE_PREFIX = 'EVALUATION_VERDICT_STATUS_';
const BASIS_PREFIX = 'GRADE_BASIS_';

export function CaseDetail({ runId, caseId }: { runId: string; caseId: string }) {
  const detail = useEvalQuery(runCaseQuery(runId, caseId));
  return (
    <div className="card ev-case" id="case">
      <QueryView result={detail} what="the case">
        {(c) =>
          c ? (
            <CaseBody runId={runId} c={c} />
          ) : (
            <p className="muted">
              This run has no case <code className="mono">{caseId}</code>.{' '}
              <EvalLink to={{ page: 'runs', id: runId }}>Back to the run</EvalLink>
            </p>
          )
        }
      </QueryView>
    </div>
  );
}

function CaseBody({ runId, c }: { runId: string; c: RunCaseDetail }) {
  const result = caseResult(c);
  const { model, role } = parseTarget(c.target);
  const grades = c.result?.deterministic_grades ?? [];
  const reason = c.result?.public_failure_reason || c.result?.failure_reason;
  const variant = c.assignment?.homogeneous?.candidate_variant;
  return (
    <>
      <div className="card-head">
        <div>
          <h2 className="mono">{c.scenario_id}</h2>
          <div className="muted ev-sub">
            {model}
            {role ? ` · ${role}` : ''} · repetition {c.repetition}
            {c.duration_ms !== undefined ? ` · ${duration(c.duration_ms)}` : ''}
            {variant?.quantization ? ` · ${variant.quantization}` : ''}
          </div>
        </div>
        <div className="row">
          <EvalStatus status={result} label={c.verdict ? enumLabel(c.verdict) : enumLabel(c.lifecycle)} />
          {c.pass_rate !== undefined && c.pass_rate !== null && <span className="muted">{percent(c.pass_rate)} of checks</span>}
          <EvalLink to={{ page: 'runs', id: runId }} className="btn btn-sm btn-ghost">
            Close
          </EvalLink>
        </div>
      </div>

      {result === 'unscored' && reason && (
        <div className="notice notice-warn" style={{ marginBottom: 14 }}>
          <strong>Why it is unscored: </strong>
          {reason}
        </div>
      )}

      {grades.length > 0 && <Grades grades={grades} />}
      <TranscriptSection runId={runId} caseId={c.assignment_id} />
    </>
  );
}

function Grades({ grades }: { grades: Grade[] }) {
  return (
    <div className="ev-section">
      <h3>Checks</h3>
      <ul className="ev-grades">
        {grades.map((g) => {
          const status = enumLabel(g.status, GRADE_PREFIX).toLowerCase();
          return (
            <li key={g.grade_id} className={`ev-grade ev-grade-${status}`}>
              <span className={`ev-grade-mark ev-grade-mark-${status}`} aria-label={status}>
                {status === 'pass' ? '✓' : status === 'fail' ? '✕' : '–'}
              </span>
              <div>
                <strong className="mono">{g.criterion_id}</strong>
                {g.basis && <span className="muted ev-sub"> · {enumLabel(g.basis, BASIS_PREFIX).toLowerCase()}</span>}
                {g.detail && <div className="ev-grade-detail">{g.detail}</div>}
              </div>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

function TranscriptSection({ runId, caseId }: { runId: string; caseId: string }) {
  const [open, setOpen] = useState(true);
  const t = useEvalQuery(open ? transcriptQuery(runId, caseId) : null);
  return (
    <div className="ev-section">
      <div className="row" style={{ justifyContent: 'space-between' }}>
        <h3>Transcript</h3>
        <button type="button" className="btn btn-sm btn-ghost" aria-expanded={open} onClick={() => setOpen((v) => !v)}>
          {open ? 'Hide' : 'Show'}
        </button>
      </div>
      {open && (
        <>
          <QueryError result={t} what="the transcript" />
          {t.data === undefined && !t.error && (
            <div className="row muted">
              <span className="spinner" /> Reading the sealed trace…
            </div>
          )}
          {t.data === null && <p className="muted">No transcript was recorded for this case.</p>}
          {t.data && <TranscriptView t={t.data} />}
        </>
      )}
    </div>
  );
}

function TranscriptView({ t }: { t: Transcript }) {
  const input = t.input ?? [];
  const system = input.filter((m) => m.role === 'system');
  const rest = input.filter((m) => m.role !== 'system');
  return (
    <div className="ev-transcript">
      {system.map((m, i) => (
        <details key={`s${i}`} className="ev-msg ev-msg-system">
          <summary>
            System prompt <span className="muted">· {m.text.length.toLocaleString()} characters</span>
          </summary>
          <pre className="ev-pre">{m.text}</pre>
        </details>
      ))}
      {rest.map((m, i) => (
        <div key={`i${i}`} className={`ev-msg ev-msg-${m.role}`}>
          <div className="ev-msg-role">{m.role}</div>
          <pre className="ev-pre">{m.text}</pre>
        </div>
      ))}
      {(t.conversation ?? []).map((c) => (
        <div key={`c${c.turn}`} className="ev-msg ev-msg-user">
          <div className="ev-msg-role">user · turn {c.turn}</div>
          <pre className="ev-pre">{c.user}</pre>
          {c.reply && (
            <>
              <div className="ev-msg-role">reply</div>
              <pre className="ev-pre">{c.reply}</pre>
            </>
          )}
        </div>
      ))}
      {(t.turns ?? []).map((turn) => (
        <div key={`t${turn.turn}-${turn.retry ?? 0}`} className="ev-msg ev-msg-assistant">
          <div className="ev-msg-role">
            model · turn {turn.turn}
            {turn.retry ? ` (retry ${turn.retry})` : ''}
            <span className="muted">
              {' '}
              · {turn.prompt_tokens.toLocaleString()} in / {turn.completion_tokens.toLocaleString()} out · {duration(turn.duration_ms)}
              {turn.finish_reason ? ` · ${turn.finish_reason}` : ''}
            </span>
          </div>
          {turn.thinking && (
            <details className="ev-thinking">
              <summary>Thinking</summary>
              <pre className="ev-pre">{turn.thinking}</pre>
            </details>
          )}
          {turn.text && <pre className="ev-pre">{turn.text}</pre>}
          {turn.error && <div className="notice notice-error">{turn.error}</div>}
          {(turn.tool_calls ?? []).map((call, i) => (
            <ToolCall key={i} call={call} />
          ))}
        </div>
      ))}
      {(t.judgments ?? []).length > 0 && (
        <div className="ev-msg">
          <div className="ev-msg-role">judge</div>
          <ul className="ev-grades">
            {t.judgments!.map((j) => (
              <li key={j.criterion_id} className={`ev-grade ev-grade-${j.met ? 'pass' : 'fail'}`}>
                <span className={`ev-grade-mark ev-grade-mark-${j.met ? 'pass' : 'fail'}`}>{j.met ? '✓' : '✕'}</span>
                <div>
                  <strong className="mono">{j.criterion_id}</strong>
                  {(j.rationale || j.failure) && <div className="ev-grade-detail">{j.failure || j.rationale}</div>}
                </div>
              </li>
            ))}
          </ul>
        </div>
      )}
      <div className="ev-transcript-foot muted">
        {t.terminal_classification && <span>Ended: {enumLabel(t.terminal_classification)}</span>}
        {t.tool_turn_limit_reached && <span> · tool-turn limit reached</span>}
        {t.provider_failure && (
          <span className="tone-bad">
            {' '}
            · provider failure{t.provider_failure_class ? ` (${t.provider_failure_class})` : ''}: {t.provider_failure}
          </span>
        )}
        {(t.tools_declared?.length ?? 0) > 0 && <span> · tools offered: {t.tools_declared!.join(', ')}</span>}
      </div>
    </div>
  );
}

function ToolCall({ call }: { call: TranscriptToolCall }) {
  return (
    <details className={`ev-tool ${call.success ? '' : 'ev-tool-failed'}`}>
      <summary>
        <span className="mono">{call.name}</span>
        {call.target && <span className="muted"> → {call.target}</span>}
        <span className={`pill ${call.success ? 'pill-ok' : 'pill-bad'}`}>{call.success ? 'ok' : 'failed'}</span>
        {call.simulated && <span className="pill">simulated</span>}
        {call.policy_decision && <span className="pill pill-violet">{enumLabel(call.policy_decision)}</span>}
      </summary>
      {call.arguments && (
        <>
          <div className="ev-msg-role">arguments</div>
          <pre className="ev-pre">{call.arguments}</pre>
        </>
      )}
      {call.command && (
        <>
          <div className="ev-msg-role">command</div>
          <pre className="ev-pre">{call.command}</pre>
        </>
      )}
      {(call.result || call.error) && (
        <>
          <div className="ev-msg-role">{call.error ? 'error' : 'result'}</div>
          <pre className="ev-pre">{call.error || call.result}</pre>
        </>
      )}
      {call.transaction_id && <div className="muted ev-sub mono">transaction {call.transaction_id}</div>}
    </details>
  );
}
