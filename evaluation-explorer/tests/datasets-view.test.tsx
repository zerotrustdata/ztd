// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { describe, expect, it, vi } from 'vitest';
import { render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { App } from '../src/App';
import { DatasetsView } from '../src/views/DatasetsView';
import { DATASET_BUNDLES, DATASETS_HERO_TITLE, datasetForPaymentLink, type DatasetBundle } from '../src/content/datasets';
import { PLATFORM_CONTACT_CALENDLY, PLATFORM_CONTACT_EMAIL, ZTD_REPO_URL } from '../src/content/platform';

vi.mock('../src/state/startup', () => ({ startFeed: vi.fn(), stopFeed: vi.fn() }));

const ON_SALE: DatasetBundle = {
  ...DATASET_BUNDLES[0]!,
  checkout: { url: 'https://buy.stripe.com/test_dataset', paymentLinkId: 'plink_dataset' },
};

function renderView(bundles?: readonly DatasetBundle[]) {
  render(
    <MemoryRouter>
      <DatasetsView bundles={bundles} />
    </MemoryRouter>,
  );
  return within(screen.getByRole('region', { name: 'Evaluation datasets' }));
}

describe('DatasetsView', () => {
  it('lists the bundle with verifiable facts and email inquiry instructions without a price', () => {
    const view = renderView([ON_SALE]);
    expect(view.getByRole('heading', { level: 1, name: DATASETS_HERO_TITLE })).toBeInTheDocument();

    const offer = within(view.getByRole('region', { name: ON_SALE.title }));
    expect(offer.queryByText('$99')).not.toBeInTheDocument();
    expect(offer.getByText('Nov 30, 2026')).toBeInTheDocument();
    expect(offer.getByText('1.38 GiB')).toHaveAttribute('title', '1,484,373,151 bytes');
    expect(offer.getByText('553,245')).toBeInTheDocument();
    expect(offer.getByText(ON_SALE.sha256)).toBeInTheDocument();
    expect(offer.getByText(ON_SALE.keyFingerprint)).toBeInTheDocument();
    expect(offer.queryByRole('link', { name: 'Buy on Stripe' })).not.toBeInTheDocument();
    expect(offer.getByText(/Interested in this dataset\? Send an email to/)).toBeInTheDocument();
    const inquiry = offer.getByRole('link', { name: PLATFORM_CONTACT_EMAIL });
    expect(inquiry).toHaveAttribute(
      'href',
      `mailto:${PLATFORM_CONTACT_EMAIL}?subject=${encodeURIComponent(`Dataset inquiry: ${ON_SALE.title}`)}`,
    );
  });

  it('shows email inquiry instructions even when a bundle has no Payment Link', () => {
    const view = renderView([{ ...ON_SALE, checkout: null }]);
    const offer = within(view.getByRole('region', { name: ON_SALE.title }));
    expect(offer.queryByRole('link', { name: 'Buy on Stripe' })).not.toBeInTheDocument();
    expect(offer.getByRole('link', { name: PLATFORM_CONTACT_EMAIL })).toHaveAttribute(
      'href',
      `mailto:${PLATFORM_CONTACT_EMAIL}?subject=${encodeURIComponent(`Dataset inquiry: ${ON_SALE.title}`)}`,
    );
  });

  it('explains contents, delivery, use with ztd, and how to ask questions', () => {
    const view = renderView([ON_SALE]);
    expect(view.getByRole('heading', { name: 'Built for post-training and evals' })).toBeInTheDocument();
    expect(view.getByRole('heading', { name: 'Category coverage and baseline difficulty' })).toBeInTheDocument();
    expect(view.getByRole('table', { name: 'Dataset category coverage' })).toHaveTextContent('SECURITY_POLICY');
    expect(view.getByRole('heading', { name: 'What’s inside' })).toBeInTheDocument();
    expect(view.getByText(/Sealed agent traces/)).toBeInTheDocument();
    expect(view.getByText(/Send an email to danny@lateraluslabs\.com if you’re interested in a dataset bundle\./)).toBeInTheDocument();
    expect(view.queryByText(/Stripe/)).not.toBeInTheDocument();
    expect(view.getByLabelText('ztd commands for a dataset bundle')).toHaveTextContent('ztd eval import <bundle>.zip --key-file <dataset>.key');
    expect(view.getByLabelText('ztd commands for a dataset bundle')).toHaveTextContent('--preset security-violations');
    expect(view.getByRole('link', { name: 'ztd binary' })).toHaveAttribute('href', ZTD_REPO_URL);
    expect(view.getByRole('link', { name: 'published runs' })).toHaveAttribute('href', '/evaluations');
    expect(view.getByRole('heading', { name: 'Teams, custom evals, and commercial licensing' })).toBeInTheDocument();
    expect(view.getByRole('link', { name: 'book a call' })).toHaveAttribute('href', PLATFORM_CONTACT_CALENDLY);
  });

  it('shows verified corpus metrics on the bundle offer card', () => {
    const view = renderView([ON_SALE]);
    const offer = within(view.getByRole('region', { name: ON_SALE.title }));
    expect(offer.getByText('34,239')).toBeInTheDocument();
    expect(offer.getByText('123')).toBeInTheDocument();
    expect(offer.getByText('38.1%')).toBeInTheDocument();
    expect(offer.getByText('2,509')).toBeInTheDocument();
  });

  it('redirects the retired /sponsors route to /datasets', () => {
    window.history.replaceState(null, '', '/sponsors');
    render(<App />);
    expect(window.location.pathname).toBe('/datasets');
    expect(screen.getByRole('region', { name: 'Evaluation datasets' })).toBeInTheDocument();
    window.history.replaceState(null, '', '/');
  });

  it('routes /datasets/claim to the claim page', () => {
    window.history.replaceState(null, '', '/datasets/claim');
    render(<App />);
    const claim = within(screen.getByRole('region', { name: 'Dataset purchase' }));
    expect(claim.getByRole('heading', { level: 1, name: 'This claim link is incomplete.' })).toBeInTheDocument();
    window.history.replaceState(null, '', '/');
  });
});

describe('dataset catalog', () => {
  it('describes every bundle with checkable public facts only', () => {
    const ids = new Set<string>();
    for (const bundle of DATASET_BUNDLES) {
      expect(ids.has(bundle.id)).toBe(false);
      ids.add(bundle.id);
      expect(bundle.id).toMatch(/^[a-z0-9][a-z0-9-]*$/);
      expect(bundle.fileName).toMatch(/^eval-export-\d{8}T\d{6}Z\.zip$/);
      expect(bundle.sha256).toMatch(/^[0-9a-f]{64}$/);
      expect(bundle.bundleId).toMatch(/^[0-9a-f]{32}$/);
      expect(bundle.keyFingerprint).toMatch(/^[0-9a-f]{16}$/);
      expect(Number.isSafeInteger(bundle.bundleBytes) && bundle.bundleBytes > 0).toBe(true);
      expect(Number.isNaN(Date.parse(bundle.exportedAt))).toBe(false);
      if (bundle.checkout) {
        expect(bundle.checkout.url).toMatch(/^https:\/\/buy\.stripe\.com\//);
        expect(bundle.checkout.paymentLinkId).toMatch(/^plink_[A-Za-z0-9]+$/);
      }
      expect(Object.keys(bundle)).not.toContain('transferKey');
    }
  });

  it('finds a bundle only by the Payment Link that sells it', () => {
    expect(datasetForPaymentLink('plink_dataset', [ON_SALE])).toBe(ON_SALE);
    expect(datasetForPaymentLink('plink_other', [ON_SALE])).toBeUndefined();
    expect(datasetForPaymentLink('plink_dataset', [{ ...ON_SALE, checkout: null }])).toBeUndefined();
  });
});
