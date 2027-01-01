// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, render, screen, fireEvent, within } from '@testing-library/react';
import { App } from '../src/App';
import { evalStore } from '../src/state/store';
import { fixtureEvaluationSummaries } from '../src/fixtures/fixtures';

vi.mock('../src/state/startup', () => ({ startFeed: vi.fn(), stopFeed: vi.fn() }));

const run = { ...fixtureEvaluationSummaries[0]!, run_status: 'running' as const };

beforeEach(() => {
  window.history.replaceState(null, '', '/');
  evalStore.loadFixtures([run], []);
  vi.spyOn(globalThis, 'fetch').mockImplementation((_input, init) =>
    new Promise<Response>((_resolve, reject) => {
      init?.signal?.addEventListener('abort', () => {
        reject(new DOMException('Aborted', 'AbortError'));
      });
    }),
  );
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe('Navigation and runs drawer', () => {
  it('opens by default and keeps live Runs mounted across menu and run navigation', () => {
    render(<App />);
    const toggle = within(screen.getByRole('banner')).getByRole('button', { name: 'Close navigation drawer' });
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    const drawer = screen.getByRole('complementary', { name: 'Navigation and runs' });
    const nav = within(drawer).getByRole('navigation', { name: 'Primary navigation' });
    expect(within(nav).getAllByRole('link')).toHaveLength(9);
    const runs = within(drawer).getByRole('region', { name: 'Runs' });
    expect(within(runs).getByText('running')).toBeInTheDocument();

    for (const label of ['Leaderboard', 'Evals', 'Tasks', 'Models', 'Docs', 'About', 'Join', 'Datasets', 'Live']) {
      fireEvent.click(within(nav).getByRole('link', { name: new RegExp(`^${label}`) }));
      expect(toggle).toHaveAttribute('aria-expanded', 'true');
      expect(screen.getByRole('region', { name: 'Runs' })).toBe(runs);
    }
    fireEvent.click(within(runs).getByRole('link', { name: run.run_id }));
    expect(window.location.pathname).toBe(`/evaluations/${run.dataset_id}/${run.run_id}`);
    expect(screen.getByRole('region', { name: 'Runs' })).toBe(runs);
    act(() => evalStore.acceptProjection({ sequence: 1, record_type: 'projection', record_bytes: JSON.stringify({ ...run, run_status: 'cancelled' }) }));
    expect(within(runs).getByText('cancelled')).toBeInTheDocument();
  });

  it('collapses with either button or Escape and restores focus to the header toggle', () => {
    render(<App />);
    const toggle = within(screen.getByRole('banner')).getByRole('button', { name: 'Close navigation drawer' });
    const drawer = screen.getByRole('complementary', { name: 'Navigation and runs' });
    const close = within(drawer).getByRole('button', { name: 'Close navigation drawer' });
    close.focus();
    fireEvent.click(close);
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(drawer).toHaveAttribute('inert');
    expect(toggle).toHaveFocus();
    fireEvent.click(toggle);
    expect(drawer).not.toHaveAttribute('inert');
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(toggle).toHaveFocus();
    fireEvent.click(toggle);
    fireEvent.click(toggle);
    expect(drawer).toHaveAttribute('inert');
  });

  describe('where the drawer overlays the content', () => {
    beforeEach(() => {
      vi.stubGlobal('matchMedia', (query: string) => ({ matches: query === '(max-width: 768px)', addEventListener: vi.fn(), removeEventListener: vi.fn() }));
    });
    afterEach(() => vi.unstubAllGlobals());

    it('starts closed, so the visitor lands on the content', () => {
      render(<App />);
      expect(within(screen.getByRole('banner')).getByRole('button', { name: 'Open navigation drawer' })).toHaveAttribute('aria-expanded', 'false');
      expect(screen.getByRole('complementary', { hidden: true, name: 'Navigation and runs' })).toHaveAttribute('inert');
    });

    it('closes once a link opens a page, and returns focus to the toggle', () => {
      render(<App />);
      const toggle = within(screen.getByRole('banner')).getByRole('button', { name: 'Open navigation drawer' });
      fireEvent.click(toggle);
      const drawer = screen.getByRole('complementary', { name: 'Navigation and runs' });
      expect(drawer).not.toHaveAttribute('inert');
      fireEvent.click(within(drawer).getByRole('link', { name: 'Models' }));
      expect(window.location.pathname).toBe('/models');
      expect(drawer).toHaveAttribute('inert');
      expect(toggle).toHaveFocus();
    });
  });

  it('lands on the Leaderboard and serves the live stream at /live', () => {
    render(<App />);
    const nav = within(screen.getByRole('navigation', { name: 'Primary navigation' }));
    expect(within(screen.getByRole('main')).getByRole('heading', { level: 2, name: 'How formations & models compare' })).toBeInTheDocument();
    expect(nav.getAllByRole('link').map((link) => link.textContent)).toEqual(['Leaderboard', 'Live', 'Evals', 'Tasks', 'Models', 'Docs', 'About', 'Join', 'Datasets']);
    expect(nav.getByRole('link', { name: 'Leaderboard' })).toHaveAttribute('aria-current', 'page');
    fireEvent.click(nav.getByRole('link', { name: 'Live' }));
    expect(window.location.pathname).toBe('/live');
    expect(nav.getByRole('link', { name: 'Live' })).toHaveAttribute('aria-current', 'page');
    expect(nav.getByRole('link', { name: 'Leaderboard' })).not.toHaveAttribute('aria-current');
  });

  it('redirects a shared /leaderboard link to the landing page with its filters', () => {
    window.history.replaceState(null, '', '/leaderboard?release=all&judge=all');
    render(<App />);
    expect(window.location.pathname).toBe('/');
    expect(window.location.search).toBe('?release=all&judge=all');
    expect(within(screen.getByRole('main')).getByRole('heading', { level: 2, name: 'How formations & models compare' })).toBeInTheDocument();
  });

  it('redirects a legacy /exchange link to /join', () => {
    window.history.replaceState(null, '', '/exchange');
    render(<App />);
    expect(window.location.pathname).toBe('/join');
    expect(within(screen.getByRole('main')).getByRole('heading', { level: 1, name: 'Join This ztd Gateway' })).toBeInTheDocument();
  });

  it('stays open after a link opens a page on desktop', () => {
    render(<App />);
    const drawer = screen.getByRole('complementary', { name: 'Navigation and runs' });
    fireEvent.click(within(drawer).getByRole('link', { name: 'Models' }));
    expect(window.location.pathname).toBe('/models');
    expect(drawer).not.toHaveAttribute('inert');
  });
});
