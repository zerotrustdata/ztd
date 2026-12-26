// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Building blocks shared by the Evaluations screens.

import { createContext, useContext, useState, type ReactNode } from 'react';
import { CodeLine } from '../../components/ui';
import { RecoveryCard } from '../approvals/RecoveryCard';
import { statusLabel, statusTone, type Tone } from '../../lib/eval/format';
import type { EvalRoute } from '../../lib/eval/route';
import { recoveryToken, type SetupProblem } from '../../lib/eval/setup';
import type { EvalQueryResult } from '../../state/evalData';

const TONE_CLASS: Record<Tone, string> = {
  ok: 'pill-ok',
  bad: 'pill-bad',
  warn: 'pill-warn',
  accent: 'pill-accent',
  neutral: '',
};

/** A run, campaign or case status in the evaluation vocabulary. */
export function EvalStatus({ status, label }: { status: string; label?: string }) {
  return <span className={`pill ${TONE_CLASS[statusTone(status)]}`}>{label ?? statusLabel(status)}</span>;
}

const TASK_STATUS: Record<string, { label: string; tone: Tone }> = {
  running: { label: 'Running', tone: 'accent' },
  completed: { label: 'Finished', tone: 'ok' },
  failed: { label: 'Failed', tone: 'bad' },
  canceled: { label: 'Stopped', tone: 'warn' },
};

/** How a piece of long work ended, in words that are not a run's status. */
export function TaskStatus({ status }: { status: string }) {
  const s = TASK_STATUS[status] ?? { label: status, tone: 'neutral' as Tone };
  return <span className={`pill ${TONE_CLASS[s.tone]}`}>{s.label}</span>;
}

export function ToneText({ tone, children }: { tone: Tone; children: ReactNode }) {
  return <span className={`tone-${tone}`}>{children}</span>;
}

export function ProgressBar({ percent, tone = 'accent', label }: { percent: number; tone?: Tone; label?: string }) {
  const clamped = Math.max(0, Math.min(100, percent));
  return (
    <div
      className="ev-progress"
      role="progressbar"
      aria-valuenow={clamped}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-label={label ?? 'Progress'}
    >
      <div className={`ev-progress-fill ev-fill-${tone}`} style={{ width: `${clamped}%` }} />
    </div>
  );
}

// ---------- navigation ----------

type Navigate = (route: EvalRoute) => void;
const NavContext = createContext<{ navigate: Navigate; href: (route: EvalRoute) => string } | null>(null);

export const EvalNavProvider = NavContext.Provider;

export function useEvalNav() {
  const ctx = useContext(NavContext);
  if (!ctx) throw new Error('useEvalNav must be used within EvalNavProvider');
  return ctx;
}

/** A link to another evaluation screen: a real href, so it opens in a new tab too. */
export function EvalLink({ to, children, className }: { to: EvalRoute; children: ReactNode; className?: string }) {
  const { navigate, href } = useEvalNav();
  return (
    <a
      className={className ?? 'ev-link'}
      href={href(to)}
      onClick={(e) => {
        if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
        e.preventDefault();
        navigate(to);
      }}
    >
      {children}
    </a>
  );
}

// ---------- reads ----------

function CliIdentityHelp() {
  const [pasted, setPasted] = useState('');
  const [token, setToken] = useState<string | null>(null);
  const parsed = recoveryToken(pasted);
  return (
    <div className="notice notice-warn ev-setup">
      <strong>The Gateway host needs a CLI identity to run evaluations.</strong>
      <p>
        Evaluation commands run as the Gateway host&apos;s own <code>ztd</code> CLI session. On the Gateway host, in the
        directory the Gateway was started from, run this and leave it running:
      </p>
      <CodeLine text="./ztd login cli" />
      <p>It prints a recovery token. Paste the token or the whole output here and approve it with your passkey.</p>
      {token ? (
        <RecoveryCard token={token} />
      ) : (
        <form
          className="row"
          onSubmit={(e) => {
            e.preventDefault();
            if (parsed) setToken(parsed);
          }}
        >
          <input
            className="input mono ev-grow"
            aria-label="Recovery token"
            placeholder="ztd auth approve-recovery 1bb0…"
            value={pasted}
            onChange={(e) => setPasted(e.target.value)}
          />
          <button type="submit" className="btn btn-primary" disabled={!parsed}>
            Review request
          </button>
        </form>
      )}
    </div>
  );
}

/** What to show for a host setup problem, with the exact command where one fixes it. */
export function SetupHelp({ problem }: { problem: SetupProblem }) {
  switch (problem) {
    case 'cli-identity':
      return <CliIdentityHelp />;
    case 'data-operator-busy':
      return (
        <div className="notice notice-warn ev-setup">
          <strong>Another run holds the Data Operator.</strong>
          <p>Each Data Operator runs one evaluation at a time. Wait for the running one to finish, then try again.</p>
        </div>
      );
    case 'no-inference':
      return (
        <div className="notice notice-warn ev-setup">
          <strong>No Inference Operator is serving models.</strong>
          <p>Start the Gateway with an inference provider, for example:</p>
          <CodeLine text="./ztd gw start --capabilities data,inference,observer" />
        </div>
      );
    case 'no-models':
      return (
        <div className="notice notice-warn ev-setup">
          <strong>The model registry is empty.</strong>
          <p>
            Open <strong>Models</strong> and sync the registry from your inference provider.
          </p>
        </div>
      );
  }
}

/** The error of a read, with the held data (if any) still shown by the caller. */
export function QueryError({ result, what }: { result: Pick<EvalQueryResult<unknown>, 'error' | 'setup' | 'refresh'>; what: string }) {
  if (!result.error) return null;
  if (result.setup) return <SetupHelp problem={result.setup} />;
  return (
    <div className="notice notice-error ev-error" role="alert">
      <div className="row" style={{ justifyContent: 'space-between' }}>
        <span>
          Couldn&apos;t load {what}: {result.error}
        </span>
        <button type="button" className="btn btn-sm" onClick={result.refresh}>
          Retry
        </button>
      </div>
    </div>
  );
}

export function Loading({ what }: { what: string }) {
  return (
    <div className="row muted ev-loading" role="status">
      <span className="spinner" /> Loading {what}…
    </div>
  );
}

/** Loading, error and data in one place. Children render once data is held. */
export function QueryView<T>({
  result,
  what,
  children,
}: {
  result: EvalQueryResult<T>;
  what: string;
  children: (data: T) => ReactNode;
}) {
  return (
    <>
      <QueryError result={result} what={what} />
      {result.data !== undefined ? children(result.data) : !result.error && <Loading what={what} />}
    </>
  );
}

/** Small labelled figure for a page summary. */
export function Stat({ label, value, tone, hint }: { label: string; value: ReactNode; tone?: Tone; hint?: string }) {
  return (
    <div className="ev-stat" title={hint}>
      <span className="ev-stat-label">{label}</span>
      <span className={`ev-stat-value ${tone ? `tone-${tone}` : ''}`}>{value}</span>
    </div>
  );
}
