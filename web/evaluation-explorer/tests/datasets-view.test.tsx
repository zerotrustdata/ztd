// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it, vi } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { App } from '../src/App';
import { DatasetsView, type DatasetsViewProps } from '../src/views/DatasetsView';
import {
  DATASET_BUNDLES,
  DATASETS_HERO_TITLE,
  DEFAULT_RELEASE_SNAPSHOT,
  OPEN_DATASET_CATALOG,
  OPEN_DATASET_HUB,
  datasetForPaymentLink,
  parseLiveReleaseSummary,
  type DatasetBundle,
  type OpenDatasetReleaseSummary,
} from '../src/content/datasets';
import { PLATFORM_CONTACT_CALENDLY, PLATFORM_CONTACT_EMAIL, ZTD_REPO_URL } from '../src/content/platform';

vi.mock('../src/state/startup', () => ({ startFeed: vi.fn(), stopFeed: vi.fn() }));

const NOOP_FETCH = async () => null;

const ON_SALE: DatasetBundle = {
  ...DATASET_BUNDLES[0]!,
  checkout: { url: 'https://buy.stripe.com/test_dataset', paymentLinkId: 'plink_dataset' },
};

function renderView(props: DatasetsViewProps = {}) {
  render(
    <MemoryRouter>
      <DatasetsView fetchRelease={NOOP_FETCH} {...props} />
    </MemoryRouter>,
  );
  return within(screen.getByRole('region', { name: 'Evaluation datasets' }));
}

describe('DatasetsView', () => {
  it('renders the Apache 2.0 hero, primary Hugging Face links, and release snapshot', () => {
    const view = renderView();
    expect(view.getByRole('heading', { level: 1, name: DATASETS_HERO_TITLE })).toBeInTheDocument();

    const primaryLinks = within(view.getByRole('group', { name: 'Primary dataset links' }));
    expect(primaryLinks.getByRole('link', { name: /Hugging Face Dataset Hub/ })).toHaveAttribute(
      'href',
      OPEN_DATASET_HUB.datasetHubUrl,
    );
    expect(primaryLinks.getByRole('link', { name: /Public Storage Bucket/ })).toHaveAttribute(
      'href',
      OPEN_DATASET_HUB.bucketWebUrl,
    );
    expect(primaryLinks.getByRole('link', { name: /Release BOM \(v1\.17\.0\)/ })).toHaveAttribute(
      'href',
      `${OPEN_DATASET_HUB.datasetHubUrl}/blob/main/releases/v1.17.0/ztd-datasets.json`,
    );
    expect(primaryLinks.getByRole('link', { name: /Apache-2\.0 LICENSE/ })).toHaveAttribute(
      'href',
      OPEN_DATASET_HUB.licenseUrl,
    );
    expect(primaryLinks.getByRole('link', { name: /NOTICE/ })).toHaveAttribute('href', OPEN_DATASET_HUB.noticeUrl);

    const metrics = within(view.getByLabelText('Published release metrics'));
    expect(metrics.getByText('3,883')).toBeInTheDocument();
    expect(metrics.getByText('250.8 MiB')).toBeInTheDocument();
    expect(metrics.getByText('3,562')).toBeInTheDocument();
    expect(metrics.getByText('9')).toBeInTheDocument();

    expect(view.getByRole('link', { name: 'leaderboard' })).toHaveAttribute('href', '/');
    expect(view.getByRole('link', { name: 'published runs' })).toHaveAttribute('href', '/evaluations');
    expect(view.getByRole('link', { name: 'evaluated models' })).toHaveAttribute('href', '/models');
    expect(view.getByRole('link', { name: 'scenario definitions' })).toHaveAttribute('href', '/tasks');
  });

  it('filters the interactive catalog by category tab and search query', async () => {
    const user = userEvent.setup();
    const view = renderView();

    const list = view.getByRole('list', { name: 'Dataset catalog' });
    expect(within(list).getAllByRole('listitem')).toHaveLength(OPEN_DATASET_CATALOG.length);

    // Filter to Standalone HF repos
    await user.click(view.getByRole('tab', { name: /Standalone HF repos/ }));
    const standaloneItems = within(view.getByRole('list', { name: 'Dataset catalog' })).getAllByRole('listitem');
    expect(standaloneItems).toHaveLength(2);
    const gemmaSft = view.getByRole('article', {
      name: 'Zero-Trust Governed Tool-Use SFT Corpus (Gemma-4 26B-A4B)',
    });
    expect(within(gemmaSft).getByRole('link', { name: /Open on Hugging Face/ })).toHaveAttribute(
      'href',
      'https://huggingface.co/datasets/badoot/zero-trust-gemma4-sft',
    );

    // Filter back to All and search for GRPO
    await user.click(view.getByRole('tab', { name: /All datasets/ }));
    const search = view.getByRole('searchbox', { name: 'Filter datasets' });
    await user.type(search, 'grpo');
    expect(within(view.getByRole('list', { name: 'Dataset catalog' })).getAllByRole('listitem')).toHaveLength(1);
    const grpoCard = view.getByRole('article', { name: 'GRPO Reinforcement-Learning Splits' });
    expect(within(grpoCard).getByRole('link', { name: /Browse in Bucket/ })).toHaveAttribute(
      'href',
      expect.stringContaining('https://huggingface.co/buckets/badoot/ztd-datasets/tree/datasets/grpo/posttrain-grpo-splits/'),
    );

    // Empty search state offers one-click reset
    await user.clear(search);
    await user.type(search, 'nonexistent-dataset-xyz');
    expect(view.queryByRole('list', { name: 'Dataset catalog' })).not.toBeInTheDocument();
    await user.click(view.getByRole('button', { name: /Show all/ }));
    expect(within(view.getByRole('list', { name: 'Dataset catalog' })).getAllByRole('listitem')).toHaveLength(
      OPEN_DATASET_CATALOG.length,
    );
  });

  it('refreshes release metrics, DuckDB commands, and Cosign identity from live Hugging Face metadata', async () => {
    const liveRelease: OpenDatasetReleaseSummary = {
      ...DEFAULT_RELEASE_SNAPSHOT,
      version: 'v1.18.0',
      manifestPath: 'releases/v1.18.0/ztd-datasets.json',
      totalArtifacts: 5_120,
      totalBytes: 512 * 1024 * 1024,
      evalRuns: 364,
      proofs: 4_230,
      posttrainDatasets: 14,
      tables: 3,
    };
    const view = renderView({ fetchRelease: async () => liveRelease });

    await waitFor(() => {
      expect(view.getByRole('heading', { name: 'Release snapshot (v1.18.0)' })).toBeInTheDocument();
    });
    const metrics = within(view.getByLabelText('Published release metrics'));
    expect(metrics.getByText('5,120')).toBeInTheDocument();
    expect(metrics.getByText('364')).toBeInTheDocument();
    expect(metrics.getByText('4,230')).toBeInTheDocument();
    expect(metrics.getByText('14')).toBeInTheDocument();
    expect(metrics.getByText('3')).toBeInTheDocument();

    expect(view.getByLabelText('Hugging Face download commands')).toHaveTextContent(
      "duckdb -c \"SELECT * FROM 'hf://buckets/badoot/ztd-datasets/releases/v1.18.0/tables/leaderboard.parquet' LIMIT 20\"",
    );
    expect(view.getByLabelText('Sigstore Cosign verification commands')).toHaveTextContent(
      `${OPEN_DATASET_HUB.cosignIdentityPrefix}v1.18.0`,
    );
  });

  it('provides copyable CLI commands, licensing links, and custom evaluation contacts', async () => {
    const user = userEvent.setup();
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    });

    const view = renderView();
    const copyBtn = view.getByRole('button', {
      name: 'Copy download command for Built-in ztd Evaluation Suites & Web Replay',
    });
    await user.click(copyBtn);
    expect(writeText).toHaveBeenCalledWith(
      'hf buckets sync hf://buckets/badoot/ztd-datasets/benchmarks/v1.17.0/builtin-suites ./ztd-builtin-suites',
    );
    expect(copyBtn).toHaveTextContent('Copied CLI');

    expect(view.getByRole('heading', { name: 'Download & verify signatures' })).toBeInTheDocument();
    expect(view.getByRole('heading', { name: 'Licensing, provenance, and custom evaluations' })).toBeInTheDocument();
    expect(view.getByRole('link', { name: 'ztd' })).toHaveAttribute('href', ZTD_REPO_URL);
    expect(view.getByRole('link', { name: PLATFORM_CONTACT_EMAIL })).toHaveAttribute(
      'href',
      expect.stringContaining(`mailto:${PLATFORM_CONTACT_EMAIL}`),
    );
    expect(view.getByRole('link', { name: 'book a call' })).toHaveAttribute('href', PLATFORM_CONTACT_CALENDLY);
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

describe('open dataset catalog & release parser', () => {
  it('assigns unique IDs, valid links, and CLI commands to every catalog entry', () => {
    const ids = new Set<string>();
    for (const entry of OPEN_DATASET_CATALOG) {
      expect(ids.has(entry.id)).toBe(false);
      ids.add(entry.id);
      expect(entry.license.length).toBeGreaterThan(0);
      expect(entry.formats.length).toBeGreaterThan(0);
      expect(Boolean(entry.bucketPrefix || entry.hfRepoId)).toBe(true);
      expect(entry.cliCommand.length).toBeGreaterThan(0);
    }
  });

  it('parses live latest.json and catalog.json payloads cleanly', () => {
    const parsed = parseLiveReleaseSummary(
      {
        version: '1.18.0',
        tag: 'v1.18.0',
        license: 'Apache-2.0',
        manifest: 'releases/v1.18.0/ztd-datasets.json',
        manifest_sha256: 'a'.repeat(64),
      },
      {
        releases: [
          {
            version: 'v1.18.0',
            source_revision: 'b'.repeat(40),
            summary: {
              total_artifacts: 4200,
              total_bytes: 300_000_000,
              eval_runs: 364,
              proofs: 4230,
              posttrain_datasets: 14,
              tables: 3,
            },
          },
        ],
      },
    );
    expect(parsed).toEqual({
      version: 'v1.18.0',
      sourceRevision: 'b'.repeat(40),
      license: 'Apache-2.0',
      manifestPath: 'releases/v1.18.0/ztd-datasets.json',
      manifestSha256: 'a'.repeat(64),
      totalArtifacts: 4200,
      totalBytes: 300_000_000,
      evalRuns: 364,
      proofs: 4230,
      posttrainDatasets: 14,
      tables: 3,
    });
    expect(parseLiveReleaseSummary(null, null)).toBeNull();
  });
});

describe('legacy claim bundle catalog', () => {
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
