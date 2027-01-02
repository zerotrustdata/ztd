// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { useCallback, useEffect, useRef, useState } from 'react';
import { BrowserRouter, Link, NavLink, Navigate, Route, Routes, useLocation } from 'react-router-dom';
import { useFeedStatus, useConnection, useStoreState, evalStore } from './state/store';
import { startFeed, stopFeed } from './state/startup';
import {
  ActiveCampaignBar,
  ActiveCampaignSummaryBar,
  DEFAULT_INLINE_CAMPAIGN_CAPACITY,
  MIN_INLINE_CAMPAIGN_TILE_WIDTH,
  useActiveCampaigns,
} from './components/ActiveCampaignBar';
import { PoweredByZtdLink } from './components/PoweredByZtdLink';
import { ErrorBanner, FreshnessBadge } from './components/shared';
import { AboutView } from './views/AboutView';
import { DatasetsView } from './views/DatasetsView';
import { DatasetClaimView } from './views/DatasetClaimView';
import { JoinView } from './views/JoinView';
import { OverviewView } from './views/OverviewView';
import { LeaderboardView } from './views/LeaderboardView';
import { ModelsView } from './views/ModelsView';
import { ModelDetailView } from './views/ModelDetailView';
import { EvaluationsView } from './views/EvaluationsView';
import { EvaluationDetailView } from './views/EvaluationDetailView';
import { AssignmentDetailView } from './views/AssignmentDetailView';
import { MethodologyView } from './views/MethodologyView';
import { TasksView } from './views/TasksView';
import { ThemeToggle } from './components/ThemeToggle';
import { NavDrawer } from './components/NavDrawer';
import { AppFooter } from './components/AppFooter';
import { isOverlayDrawerViewport } from './utils/viewport';

/** The Leaderboard moved to the landing page; shared links keep their release and judge filters. */
function LeaderboardRedirect() {
  const { search, hash } = useLocation();
  return <Navigate to={{ pathname: '/', search, hash }} replace />;
}

/** /exchange moved to /join; shared links keep their query string and fragment. */
function ExchangeRedirect() {
  const { search, hash } = useLocation();
  return <Navigate to={{ pathname: '/join', search, hash }} replace />;
}

function Shell() {
  // The drawer overlays the content on a phone, so a phone starts on the content.
  const [drawerOpen, setDrawerOpen] = useState(() => !isOverlayDrawerViewport());
  const drawerButtonRef = useRef<HTMLButtonElement>(null);
  const closeDrawer = useCallback(() => {
    setDrawerOpen(false);
    drawerButtonRef.current?.focus();
  }, []);
  const feedStatus = useFeedStatus();
  const connection = useConnection();
  const errors = useStoreState((state) => state.errors);
  const activeCampaigns = useActiveCampaigns();
  const campaignAreaRef = useRef<HTMLDivElement>(null);
  const [campaignAreaWidth, setCampaignAreaWidth] = useState(0);
  const [trayExpanded, setTrayExpanded] = useState(true);

  useEffect(() => {
    const element = campaignAreaRef.current;
    if (!element || typeof ResizeObserver === 'undefined') return;
    const updateWidth = (width: number) => {
      setCampaignAreaWidth((previous) => (Math.abs(previous - width) >= 1 ? width : previous));
    };
    updateWidth(element.getBoundingClientRect().width);
    const observer = new ResizeObserver(([entry]) => {
      if (entry) updateWidth(entry.contentRect.width);
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  const inlineCapacity =
    campaignAreaWidth > 0
      ? Math.floor(campaignAreaWidth / MIN_INLINE_CAMPAIGN_TILE_WIDTH)
      : DEFAULT_INLINE_CAMPAIGN_CAPACITY;
  const useCampaignTray =
    activeCampaigns.length > 0 && (inlineCapacity < 1 || activeCampaigns.length > inlineCapacity);

  useEffect(() => {
    // Start the feed. The startup orchestrator retains only accepted mirror
    // data on transport errors. When runtime.json points at a live mirror,
    // pointer, read model, and live status poll.
    void startFeed();
    return () => stopFeed();
  }, []);

  useEffect(() => {
    if (!drawerOpen) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !event.defaultPrevented) closeDrawer();
    };
    document.addEventListener('keydown', onKeyDown);
    return () => document.removeEventListener('keydown', onKeyDown);
  }, [drawerOpen, closeDrawer]);

  return (
    <div className={`app-shell connection-${connection}${drawerOpen ? '' : ' is-drawer-closed'}`}>
      <a
        className="skip-link"
        href="#main"
        onClick={(event) => {
          event.preventDefault();
          document.getElementById('main')?.focus();
        }}
      >
        Skip to content
      </a>
      <header className="app-header">
        <div className="header-primary">
          <div className="header-leading">
            <button
              ref={drawerButtonRef}
              type="button"
              className={`nav-hamburger-btn${drawerOpen ? ' is-active' : ''}`}
              onClick={() => setDrawerOpen((open) => !open)}
              aria-label={drawerOpen ? 'Close navigation drawer' : 'Open navigation drawer'}
              aria-expanded={drawerOpen}
              aria-controls="navigation-drawer"
              title="Navigation and runs"
            >
              <span className="nav-hamburger-icon" aria-hidden="true">
                <span className="hamburger-line line-1" />
                <span className="hamburger-line line-2" />
                <span className="hamburger-line line-3" />
              </span>
            </button>
            <Link className="header-brand" to="/" aria-label="OpenDevOps.ai home">
              <span className="header-brand-wordmark" aria-hidden="true" />
              <span className="header-brand-logo" aria-hidden="true" />
            </Link>
          </div>
          <div className="header-campaign-slot">
            <div className="header-campaign-area" ref={campaignAreaRef}>
              {activeCampaigns.length > 0 && !useCampaignTray ? (
                <ActiveCampaignBar campaigns={activeCampaigns} mode="inline" />
              ) : null}
              {useCampaignTray ? (
                <ActiveCampaignSummaryBar
                  campaigns={activeCampaigns}
                  expanded={trayExpanded}
                  onToggle={() => setTrayExpanded((open) => !open)}
                />
              ) : null}
            </div>
            <PoweredByZtdLink />
          </div>
          <div className="header-utilities">
            <ThemeToggle />
            <NavLink className="header-cta" to="/join">
              Join
            </NavLink>
            <NavLink className="header-cta" to="/datasets">
              Datasets
            </NavLink>
            {feedStatus ? <FreshnessBadge feedStatus={feedStatus} /> : null}
          </div>
        </div>
        {useCampaignTray && trayExpanded ? (
          <div id="header-campaign-tray" className="header-campaign-tray">
            <ActiveCampaignBar campaigns={activeCampaigns} mode="tray" />
          </div>
        ) : null}
      </header>
      <div className="app-workspace">
        <NavDrawer isOpen={drawerOpen} onClose={closeDrawer} />
        <div className="app-content">
          <ErrorBanner errors={errors} onDismiss={() => evalStore.clearErrors()} />
          <main id="main" className="app-main" tabIndex={-1}>
            <Routes>
              <Route path="/" element={<LeaderboardView />} />
              <Route path="/live" element={<OverviewView />} />
              <Route path="/leaderboard" element={<LeaderboardRedirect />} />
              <Route path="/models" element={<ModelsView />} />
              <Route path="/models/:datasetId?/:variantId" element={<ModelDetailView />} />
              <Route path="/evaluations" element={<EvaluationsView />} />
              <Route path="/evaluations/:datasetId?/:runId" element={<EvaluationDetailView />} />
              <Route path="/evaluations/:datasetId?/:runId/assignments/:assignmentId" element={<AssignmentDetailView />} />
              <Route path="/failures" element={<Navigate to="/evaluations" replace />} />
              <Route path="/about" element={<AboutView />} />
              <Route path="/datasets" element={<DatasetsView />} />
              <Route path="/datasets/claim" element={<DatasetClaimView />} />
              <Route path="/join" element={<JoinView />} />
              <Route path="/exchange" element={<ExchangeRedirect />} />
              <Route path="/sponsors" element={<Navigate to="/datasets" replace />} />
              <Route path="/tasks" element={<TasksView />} />
              <Route path="/tasks/:taskId" element={<TasksView />} />
              <Route path="/methodology" element={<MethodologyView />} />
            </Routes>
          </main>
        </div>
      </div>
      <AppFooter />
    </div>
  );
}

export function App() {
  return (
    <BrowserRouter>
      <Shell />
    </BrowserRouter>
  );
}
