// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { NavLink } from 'react-router-dom';
import { RunsPanel } from './RunsPanel';
import { isOverlayDrawerViewport } from '../utils/viewport';

interface NavItemConfig {
  to: string;
  label: string;
  description: string;
}

const NAV_ITEMS: NavItemConfig[] = [
  { to: '/', label: 'Leaderboard', description: 'Governed Scaling Index (GSI): how formations & models compare across overall, blended stacks & role leaders' },
  { to: '/live', label: 'Live', description: 'Real-time GSI campaign feed & telemetry' },
  { to: '/evaluations', label: 'Evals', description: 'Campaign runs & assignment outcomes' },
  { to: '/tasks', label: 'Tasks', description: 'GSI benchmark scenarios & task suite' },
  { to: '/models', label: 'Models', description: 'Evaluated models & scorecards' },
  { to: '/methodology', label: 'Docs', description: 'Governed Scaling Index (GSI) methodology & governance specifications' },
  { to: '/about', label: 'About', description: 'About the Governed Scaling Index, ztd & builder' },
  { to: '/join', label: 'Join', description: 'Join this Gateway with an Operator & test live governed inference' },
  { to: '/datasets', label: 'Datasets', description: 'Apache 2.0 Governed Scaling Index benchmarks, proofs, and post-training datasets' },
];

interface NavDrawerProps {
  isOpen: boolean;
  onClose: () => void;
}

export function NavDrawer({ isOpen, onClose }: NavDrawerProps) {
  return (
    <aside
      id="navigation-drawer"
      className="nav-drawer"
      aria-label="Navigation and runs"
      inert={!isOpen}
      onClick={(event) => {
        // An overlay would otherwise keep covering the page the visitor just opened.
        if (isOverlayDrawerViewport() && (event.target as Element).closest('a')) onClose();
      }}
    >
      <div className="nav-drawer-header">
        <span className="nav-drawer-kicker">Navigation</span>
        <button
          type="button"
          className="nav-drawer-close-btn"
          onClick={onClose}
          aria-label="Close navigation drawer"
        >
          ✕
        </button>
      </div>
      <nav className="nav-drawer-items" aria-label="Primary navigation">
        {NAV_ITEMS.map((item) => (
          <NavLink
            key={item.to}
            to={item.to}
            end={item.to === '/'}
            title={item.description}
            className={({ isActive }) => `nav-drawer-item${isActive ? ' active' : ''}`}
          >
            <span className="nav-drawer-item-label">{item.label}</span>
          </NavLink>
        ))}
      </nav>
      <RunsPanel />
    </aside>
  );
}
