// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { beforeEach, describe, expect, it } from 'vitest';
import { render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { evalStore } from '../src/state/store';
import { AboutView } from '../src/views/AboutView';
import { ABOUT_PURPOSE_HEADING, ZTD_CORE_DOCS, ZTD_REPO_URL, ZTD_SITE_URL, ZTD_VISUALIZER_URL, PLATFORM_CONTACT_CALENDLY, PLATFORM_CONTACT_EMAIL, PLATFORM_CONTACT_LINKEDIN, SPONSOR_URL } from '../src/content/platform';

describe('AboutView', () => {
  beforeEach(() => {
    evalStore.setConnection('live');
    evalStore.setStreamConnection('connected');
  });

  it('presents the project purpose, condensed builder background, and engagement links', () => {
    render(
      <MemoryRouter>
        <AboutView />
      </MemoryRouter>,
    );

    const panel = within(screen.getByRole('region', { name: 'About this deployment' }));
    expect(panel.getByRole('heading', { level: 1, name: ABOUT_PURPOSE_HEADING })).toBeInTheDocument();
    expect(panel.getByRole('heading', { name: 'What these evaluations are for' })).toBeInTheDocument();
    expect(panel.getByRole('list', { name: 'Evaluation goals' })).toBeInTheDocument();
    expect(panel.getByRole('heading', { name: 'Verified v1.18.2 breakthroughs' })).toBeInTheDocument();
    expect(panel.getByRole('list', { name: 'Verified v1.18.2 breakthroughs' })).toBeInTheDocument();
    expect(panel.getByRole('heading', { name: 'Follow the evidence' })).toBeInTheDocument();
    expect(panel.getByRole('heading', { name: 'The platform behind the evaluations' })).toBeInTheDocument();
    expect(panel.getByTestId('stream-status')).toHaveTextContent('Live');
    expect(panel.getByText(/Governed Scaling Index \(GSI\) on OpenDevOps\.AI is the live public proof surface for/i)).toBeInTheDocument();
    expect(panel.getByText(/post-quantum cryptographic events protocol paired with a PDP\/PEP execution boundary/i)).toBeInTheDocument();
    expect(panel.getByRole('heading', { name: 'The solo builder' })).toBeInTheDocument();
    expect(panel.getByText(/Danny Barbour/i)).toBeInTheDocument();
    expect(panel.getByText(/thirty years/i)).toBeInTheDocument();
    expect(panel.getByRole('heading', { name: 'Why I built it' })).toBeInTheDocument();
    expect(panel.getByRole('heading', { name: 'Let’s work together' })).toBeInTheDocument();
    expect(panel.getByText(/contract engagements/i)).toBeInTheDocument();
    expect(panel.getByText(/ztd licensing, consulting, contract engagements, or full-time W-2 roles/i)).toBeInTheDocument();
    expect(panel.getByRole('list', { name: 'Career highlights' })).toBeInTheDocument();
    expect(panel.getByRole('list', { name: 'ztd principles' })).toBeInTheDocument();
    expect(panel.getByRole('link', { name: 'Visit zerotrustdata.io' })).toHaveAttribute('href', ZTD_SITE_URL);
    expect(panel.getByRole('link', { name: 'Launch 3D Attack Visualizer' })).toHaveAttribute('href', ZTD_VISUALIZER_URL);
    expect(panel.getByRole('link', { name: 'About ztd' })).toHaveAttribute('href', ZTD_CORE_DOCS.about);
    expect(panel.getByRole('link', { name: 'position paper' })).toHaveAttribute('href', ZTD_CORE_DOCS.position);
    expect(panel.getByRole('link', { name: 'Connect on LinkedIn' })).toHaveAttribute('href', PLATFORM_CONTACT_LINKEDIN);
    expect(panel.getByRole('link', { name: PLATFORM_CONTACT_EMAIL })).toHaveAttribute('href', `mailto:${PLATFORM_CONTACT_EMAIL}`);
    expect(panel.getByRole('link', { name: 'Book a call with Calendly' })).toHaveAttribute('href', PLATFORM_CONTACT_CALENDLY);
    expect(panel.getByRole('link', { name: 'sponsor it' })).toHaveAttribute('href', SPONSOR_URL);
    expect(panel.getByRole('link', { name: 'Explore the ztd Codebase on GitHub' })).toHaveAttribute('href', ZTD_REPO_URL);
  });
});
