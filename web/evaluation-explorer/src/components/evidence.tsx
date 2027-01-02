// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import type { CSSProperties, ReactNode } from 'react';
import type { ConfidenceInterval, ModelSummary, TerminalStatus } from '../contract/types';
import { terminalOutcomeBreakdown, type EvidenceTone } from '../views/derived';
import { scrollToAnchorOnClick } from '../utils/scroll';
import { formatNumber, formatPercent } from '../utils/format';
import { UnavailableValue } from './shared';

export function ToneDot({ tone }: { tone: EvidenceTone }) {
  return <span className={`tone-dot tone-dot-${tone}`} aria-hidden="true" />;
}

export function TonePill({ tone, children, title, className = '' }: {
  tone: EvidenceTone; children: ReactNode; title?: string; className?: string;
}) {
  return <span className={`terminal-pill terminal-pill-${tone} ${className}`} title={title} data-tone={tone}>{children}</span>;
}

export function PageHero({ kicker, title, meta, verdict, tone = 'neutral', children }: {
  kicker: string; title: string; meta?: ReactNode; verdict?: ReactNode; tone?: EvidenceTone; children?: ReactNode;
}) {
  return (
    <header className={`evidence-hero evidence-hero-${tone}`}>
      <div className="evidence-hero-top">
        <div className="evidence-hero-identity">
          <p className="evidence-kicker">{kicker}</p>
          <h1 className="evidence-title">{title}</h1>
          {meta ? <div className="evidence-meta">{meta}</div> : null}
        </div>
        {verdict ? <div className="evidence-verdict">{verdict}</div> : null}
      </div>
      {children}
    </header>
  );
}

export interface ChainStep {
  key: string; label: string; value: string; tone: EvidenceTone; detail?: string;
}

export function EvidenceChain({ steps, targets = {} }: {
  steps: readonly ChainStep[]; targets?: Partial<Record<string, string>>;
}) {
  return (
    <nav className="evidence-chain" aria-label="Evidence chain">
      <ol style={{ '--chain-steps': steps.length } as CSSProperties}>
        {steps.map((step) => {
          const target = targets[step.key];
          const body = <>
            <span className="evidence-step-label">{step.label}</span>
            <span className="evidence-step-value">{step.value}</span>
            {step.detail ? <span className="evidence-step-detail">{step.detail}</span> : null}
          </>;
          return <li key={step.key} className={`evidence-step evidence-step-${step.tone}`}>
            {target ? <a href={`#${target}`} className="evidence-step-body" onClick={scrollToAnchorOnClick(target)}>{body}</a>
              : <div className="evidence-step-body">{body}</div>}
          </li>;
        })}
      </ol>
    </nav>
  );
}

export function PanelSection({ title, note, id, className = '', signal, collapsed = false, children }: {
  title: string; note?: string; id?: string; className?: string; signal?: ReactNode; collapsed?: boolean; children: ReactNode;
}) {
  if (collapsed) {
    return (
      <section id={id} className={`evidence-panel signal-fold ${className}`} aria-label={title}>
        <details>
          <summary className="signal-fold-summary">
            <h2>{title}</h2>
            {signal ? <span className="signal-fold-fact">{signal}</span> : null}
          </summary>
          <div className="signal-fold-body">
            {note ? <p className="panel-note">{note}</p> : null}
            {children}
          </div>
        </details>
      </section>
    );
  }
  return <section id={id} className={`evidence-panel ${className}`} aria-label={title}>
    {signal ? (
      <div className="evidence-panel-header">
        <h2>{title}</h2>
        <div className="evidence-panel-signal">{signal}</div>
      </div>
    ) : (
      <h2>{title}</h2>
    )}
    {note ? <p className="panel-note">{note}</p> : null}
    {children}
  </section>;
}

export function DetailLayout({ children, aside, asideLabel = 'Evidence and context', footer }: {
  children: ReactNode; aside?: ReactNode; asideLabel?: string; footer?: ReactNode;
}) {
  return <div className={`evidence-layout${aside ? '' : ' evidence-layout-single'}`}>
    <div className="evidence-main">{children}</div>
    {aside ? <aside className="evidence-aside" aria-label={asideLabel}>{aside}</aside> : null}
    {footer ? <div className="evidence-full">{footer}</div> : null}
  </div>;
}

export const NON_VERDICT_NOTE = 'Not a verdict on the model; not counted for or against it.';

export function PassRateBar({ interval }: { interval: ConfidenceInterval | undefined }) {
  if (!interval) return <span className="not-evaluated">Not evaluated</span>;
  return <div className="pass-rate-bar">
    <span>{formatPercent(interval.estimate)} · n={formatNumber(interval.denominator)}</span>
    <meter min={0} max={1} value={interval.estimate} aria-label={`Pass rate, ${interval.denominator} eligible observations`} />
  </div>;
}

/** Scoring coverage is distinct from execution coverage: a completed run can
 * contain provider failures and only one assignment with a model verdict. */
export function ModelScoreCoverage({ models }: { models: ModelSummary[] }) {
  const breakdowns = models.map((model) => terminalOutcomeBreakdown(model.terminal_outcomes));
  if (breakdowns.some((value) => value === undefined)) {
    return <div className="model-identity-sub" aria-label="Scored coverage">Scored coverage unavailable</div>;
  }
  const total = breakdowns.reduce((sum, value) => sum + value!.total, 0);
  const scored = models.reduce((sum, model) => sum + (model.pass_rate?.denominator ?? 0), 0);
  const providerFailures = models.reduce((sum, model) => sum + (model.terminal_outcomes?.provider_failed ?? 0), 0);
  if (total === 0) return null;
  return <div className="model-identity-sub" aria-label="Scored coverage"
    title="Scored assignments / recorded terminal assignments. Provider failures include unsupported capabilities; they are excluded from model pass rates and counted as misses in Leaderboard accuracy.">
    {formatNumber(scored)}/{formatNumber(total)} scored
    {providerFailures > 0 ? <> · {formatNumber(providerFailures)} provider failures</> : null}
  </div>;
}

export function OutcomeBreakdown({ outcomes, scope = 'model' }: { outcomes: Partial<Record<TerminalStatus, number>> | undefined; scope?: 'model' | 'run' }) {
  const breakdown = terminalOutcomeBreakdown(outcomes);
  const note = scope === 'run' ? 'Included in the run pass-rate total; no model verdict.' : NON_VERDICT_NOTE;
  if (!breakdown) return <UnavailableValue reason="terminal outcomes not published" />;
  if (breakdown.total === 0) return <span>No terminal outcomes</span>;
  return <div className="outcome-breakdown" data-testid="outcome-breakdown">
    <div className="outcome-bar" aria-label={`${breakdown.verdictCount} model verdicts, ${breakdown.nonVerdictCount} non-verdict outcomes`}>
      {[...breakdown.verdicts, ...breakdown.nonVerdicts].map(({ status, count, tone }) => <span key={status} className={`outcome-segment outcome-segment-${tone}`} style={{ flexGrow: count }} title={`${status.replace(/_/g, ' ')}: ${count}`} />)}
    </div>
    <ul className="outcome-legend">
      {[...breakdown.verdicts, ...breakdown.nonVerdicts].map(({ status, count, tone }) => <li key={status}><ToneDot tone={tone} />{status.replace(/_/g, ' ')}: {formatNumber(count)}</li>)}
    </ul>
    {breakdown.nonVerdictCount > 0 ? <p className="panel-note" title={note}>{formatNumber(breakdown.nonVerdictCount)} non-verdict · {note}</p> : null}
  </div>;
}
