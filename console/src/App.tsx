// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { AccountView } from './features/account/AccountView';
import { ApiView } from './features/api/ApiView';
import { ApprovalsView } from './features/approvals/ApprovalsView';
import { AuthScreen } from './features/auth/AuthScreen';
import { EvalsView } from './features/evals/EvalsView';
import { OperatorsView } from './features/operators/OperatorsView';
import { EVAL_ROUTE_PARAMS } from './lib/eval/route';
import type { FragmentIntent } from './lib/fragment';
import { ApprovalsProvider, useApprovals } from './state/approvals';
import { EvalProvider, useEval } from './state/eval';
import { OperatorsProvider, useOperators } from './state/operators';
import { useSession } from './state/session';
import { StreamProvider, useStream } from './state/stream';

export type View = 'operators' | 'approvals' | 'eval' | 'api' | 'account';
const VIEWS: readonly View[] = ['operators', 'approvals', 'eval', 'api', 'account'];
const DEFAULT_VIEW: View = 'operators';

export function initialView(search: string, intent: FragmentIntent): View {
  if (intent.approveTxHash || intent.recoveryToken || intent.platformEnrollmentId) return 'approvals';
  const v = new URLSearchParams(search).get('view');
  return VIEWS.includes(v as View) ? (v as View) : DEFAULT_VIEW;
}

function writeView(view: View): void {
  const p = new URLSearchParams(window.location.search);
  if (view === DEFAULT_VIEW) p.delete('view');
  else p.set('view', view);
  p.delete('role');
  // The Evaluations screen keeps its place in the URL; other views drop it.
  if (view !== 'eval') EVAL_ROUTE_PARAMS.forEach((name) => p.delete(name));
  const qs = p.toString();
  history.replaceState(history.state, '', `${window.location.pathname}${qs ? `?${qs}` : ''}`);
}

export function App({ intent }: { intent: FragmentIntent }) {
  const { status } = useSession();

  if (status === 'loading') {
    return (
      <div className="auth">
        <div className="spinner" aria-label="Loading" />
      </div>
    );
  }

  if (status === 'signed-out') {
    const reasons: string[] = [];
    if (intent.recoveryToken) reasons.push('Sign in to review a CLI recovery request.');
    if (intent.platformEnrollmentId) reasons.push('Sign in to review a platform workload enrollment request.');
    if (intent.approveTxHash) reasons.push('Sign in to approve a suspended transaction.');
    return <AuthScreen enrollmentToken={intent.enrollmentToken} pendingReasons={reasons} />;
  }

  return (
    <StreamProvider enabled>
      <OperatorsProvider>
        <ApprovalsProvider>
          <EvalProvider>
            <Shell intent={intent} />
          </EvalProvider>
        </ApprovalsProvider>
      </OperatorsProvider>
    </StreamProvider>
  );
}

const STREAM_LABEL = { open: 'Live', connecting: 'Connecting', closed: 'Disconnected' } as const;

function Shell({ intent }: { intent: FragmentIntent }) {
  const [view, setViewState] = useState<View>(() => initialView(window.location.search, intent));
  const { total } = useApprovals();
  const { bound } = useOperators();
  const { runningCount } = useEval();
  const { state } = useStream();
  const { user, version } = useSession();

  const setView = (v: View) => {
    writeView(v);
    setViewState(v);
  };

  const navItems: { id: View; label: string; count?: number }[] = [
    { id: 'operators', label: 'Operators', count: bound.length || undefined },
    { id: 'approvals', label: 'Approvals', count: total || undefined },
    { id: 'eval', label: 'Evaluations', count: runningCount || undefined },
    { id: 'api', label: 'API' },
    { id: 'account', label: 'Account' },
  ];

  const renderNavItem = (n: { id: View; label: string; count?: number }) => (
    <button
      key={n.id}
      type="button"
      className="nav-item"
      aria-current={view === n.id ? 'page' : undefined}
      onClick={() => setView(n.id)}
    >
      {n.label}
      {n.count !== undefined && (
        <span className="nav-count" style={n.id === 'operators' ? { background: 'var(--accent-soft)', color: 'var(--accent)' } : undefined}>
          {n.count}
        </span>
      )}
    </button>
  );

  return (
    <div className="shell">
      <nav className="sidebar" aria-label="Sidebar">
        <div className="brand">
          <span className="brand-mark">ztd</span>
          <span>
            ztd Console
            <small>{version ? `Gateway ${version}` : 'Gateway'}</small>
          </span>
        </div>
        {navItems.map(renderNavItem)}
        <div className="sidebar-foot">
          <span className="row" title="Gateway event stream">
            <span className={`dot dot-${state}`} />
            {STREAM_LABEL[state]}
          </span>
          <span className="mono" title={user?.id}>
            {user?.id ? `${user.id.slice(0, 14)}…` : ''}
          </span>
        </div>
      </nav>
      <main className="main">
        {view === 'operators' && <OperatorsView />}
        {view === 'approvals' && (
          <ApprovalsView
            autoApproveTxHash={intent.approveTxHash}
            focusEnrollmentId={intent.platformEnrollmentId}
            recoveryToken={intent.recoveryToken}
          />
        )}
        {view === 'eval' && <EvalsView />}
        {view === 'api' && <ApiView />}
        {view === 'account' && <AccountView />}
      </main>
    </div>
  );
}
