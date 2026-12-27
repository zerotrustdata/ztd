// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Evaluations: run, read and compare model evaluations on this Gateway. The
// open screen lives in the URL (lib/eval/route.ts) so it survives a reload and
// works with Back and Forward.

import { useCallback, useEffect, useMemo, useState } from 'react';
import { evalSearch, parseEvalRoute, type EvalPage, type EvalRoute } from '../../lib/eval/route';
import { useEval } from '../../state/eval';
import { EvalDataProvider } from '../../state/evalData';
import { EvalView } from '../eval/EvalView';
import { ActivityPage } from './ActivityPage';
import { CampaignsPage } from './CampaignsPage';
import { EvalNavProvider } from './common';
import { ModelsPage } from './ModelsPage';
import { OverviewPage } from './OverviewPage';
import { RunsPage } from './RunsPage';
import { SuitesPage } from './SuitesPage';

interface NavItem {
  page: EvalPage;
  label: string;
}

const NAV: readonly NavItem[] = [
  { page: 'overview', label: 'Overview' },
  { page: 'runs', label: 'Runs' },
  { page: 'campaigns', label: 'Campaigns' },
  { page: 'models', label: 'Models' },
  { page: 'suites', label: 'Suites' },
  { page: 'activity', label: 'Activity' },
  { page: 'advanced', label: 'Advanced' },
];

// Screens of the full command console (features/eval) for work this view
// does not have a screen of its own for yet.
const ADVANCED_SECTION: Partial<Record<EvalPage, 'catalog' | 'workflows' | 'ops' | 'commands'>> = {
  formations: 'catalog',
  missions: 'workflows',
  techniques: 'workflows',
  rollouts: 'workflows',
  training: 'workflows',
  traces: 'ops',
  checks: 'ops',
  storage: 'ops',
  advanced: 'commands',
};

export function EvalsView() {
  return (
    <EvalDataProvider>
      <EvalsShell />
    </EvalDataProvider>
  );
}

function EvalsShell() {
  const [route, setRoute] = useState<EvalRoute>(() => parseEvalRoute(window.location.search));
  const { runningCount } = useEval();

  useEffect(() => {
    const onPop = () => setRoute(parseEvalRoute(window.location.search));
    window.addEventListener('popstate', onPop);
    return () => window.removeEventListener('popstate', onPop);
  }, []);

  const href = useCallback((to: EvalRoute) => `${window.location.pathname}${evalSearch(window.location.search, to)}`, []);
  const navigate = useCallback(
    (to: EvalRoute) => {
      const next = href(to);
      if (next !== `${window.location.pathname}${window.location.search}`) history.pushState(history.state, '', next);
      setRoute(to);
      window.scrollTo?.({ top: 0 });
    },
    [href],
  );
  const nav = useMemo(() => ({ navigate, href }), [navigate, href]);

  const advanced = ADVANCED_SECTION[route.page];
  const activePage: EvalPage = advanced ? 'advanced' : route.page;

  return (
    <EvalNavProvider value={nav}>
      <div className="page eval-page ev">
        <div className="page-head">
          <div>
            <h1>Evaluations</h1>
            <p>Run, read and compare model evaluations on this Gateway.</p>
          </div>
          {runningCount > 0 && (
            <button type="button" className="btn btn-sm" onClick={() => navigate({ page: 'activity' })}>
              <span className="spinner" /> {runningCount} running
            </button>
          )}
        </div>

        <nav className="eval-tabs" aria-label="Evaluations">
          {NAV.map((n) => (
            <a
              key={n.page}
              href={href({ page: n.page })}
              className={`eval-tab ${activePage === n.page ? 'eval-tab-active' : ''}`}
              aria-current={activePage === n.page ? 'page' : undefined}
              onClick={(e) => {
                if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
                e.preventDefault();
                navigate({ page: n.page });
              }}
            >
              {n.label}
              {n.page === 'activity' && runningCount > 0 && <span className="nav-count">{runningCount}</span>}
            </a>
          ))}
        </nav>

        {route.page === 'overview' && <OverviewPage />}
        {route.page === 'runs' && <RunsPage route={route} />}
        {route.page === 'campaigns' && <CampaignsPage route={route} />}
        {route.page === 'models' && <ModelsPage route={route} />}
        {route.page === 'suites' && <SuitesPage route={route} />}
        {route.page === 'activity' && <ActivityPage />}
        {advanced && (
          <div className="ev-advanced">
            <EvalView key={advanced} initialSection={advanced} embedded />
          </div>
        )}
      </div>
    </EvalNavProvider>
  );
}
