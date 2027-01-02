// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import {
  DEFAULT_RELEASE_SNAPSHOT,
  DATASET_COMMERCIAL_SERVICES,
  DATASETS_HERO_TITLE,
  DATASETS_LEDE,
  OPEN_DATASET_CATALOG,
  OPEN_DATASET_CATEGORIES,
  OPEN_DATASET_HUB,
  bucketTreeUrl,
  datasetRepoBlobUrl,
  githubTreeUrl,
  parseLiveReleaseSummary,
  resolveVersionedPath,
  type OpenDatasetCategory,
  type OpenDatasetEntry,
  type OpenDatasetReleaseSummary,
} from '../content/datasets';
import { PLATFORM_CONTACT_CALENDLY, PLATFORM_CONTACT_EMAIL, ZTD_REPO_URL, ZTD_SITE_URL } from '../content/platform';
import { PageHero, PanelSection } from '../components/evidence';
import { formatNumber } from '../utils/format';

export type FetchReleaseSummary = (signal: AbortSignal) => Promise<OpenDatasetReleaseSummary | null>;

async function fetchLiveReleaseSummary(signal: AbortSignal): Promise<OpenDatasetReleaseSummary | null> {
  const [latestRes, catalogRes] = await Promise.all([
    fetch(OPEN_DATASET_HUB.latestRawUrl, { signal, headers: { Accept: 'application/json' } }),
    fetch(OPEN_DATASET_HUB.catalogRawUrl, { signal, headers: { Accept: 'application/json' } }),
  ]);
  if (!latestRes.ok) return null;
  const latestJson: unknown = await latestRes.json();
  const catalogJson: unknown = catalogRes.ok ? await catalogRes.json() : null;
  return parseLiveReleaseSummary(latestJson, catalogJson);
}

function formatBytesHuman(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '—';
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
  let value = bytes;
  let idx = 0;
  while (value >= 1024 && idx < units.length - 1) {
    value /= 1024;
    idx += 1;
  }
  return idx === 0 ? `${Math.round(value)} B` : `${value.toFixed(1)} ${units[idx]}`;
}

function buildQuickStartCommands(release: OpenDatasetReleaseSummary): string {
  const ver = release.version;
  const bucket = OPEN_DATASET_HUB.bucketUri;
  const lines = [
    '# Install Hugging Face CLI (huggingface_hub >= 1.5.0); no login required',
    `# Sync Tier 1 benchmarks & built-in evaluation suites (${ver})`,
    `hf buckets sync ${bucket}/benchmarks/${ver} ./ztd-benchmarks-${ver}`,
    '',
    '# Sync all curated SFT, SMPO, and GRPO post-training datasets',
    `hf buckets sync ${bucket}/datasets ./ztd-posttrain-datasets`,
    '',
    '# Sync cryptographic execution proof artifacts',
    `hf buckets sync ${bucket}/eval-runs/proofs ./ztd-proofs`,
  ];
  if (release.tables > 0) {
    lines.push(
      '',
      '# Query release analytics Parquet rollups directly with DuckDB',
      `duckdb -c "SELECT * FROM '${bucket}/releases/${ver}/tables/leaderboard.parquet' LIMIT 20"`,
    );
  }
  return lines.join('\n');
}

function buildVerifyCommands(release: OpenDatasetReleaseSummary): string {
  const ver = release.version;
  const bucket = OPEN_DATASET_HUB.bucketUri;
  return [
    `hf buckets cp ${bucket}/releases/${ver}/ztd-datasets.json ./ztd-datasets.json`,
    `hf buckets cp ${bucket}/releases/${ver}/ztd-datasets.json.sigstore.json ./ztd-datasets.json.sigstore.json`,
    'cosign verify-blob \\',
    '  --bundle ./ztd-datasets.json.sigstore.json \\',
    `  --certificate-identity '${OPEN_DATASET_HUB.cosignIdentityPrefix}${ver}' \\`,
    `  --certificate-oidc-issuer '${OPEN_DATASET_HUB.cosignOidcIssuer}' \\`,
    '  ./ztd-datasets.json',
  ].join('\n');
}

function entryMatchesQuery(entry: OpenDatasetEntry, query: string): boolean {
  if (!query) return true;
  const haystack = [
    entry.id,
    entry.title,
    entry.badge,
    entry.license,
    entry.description,
    entry.formats.join(' '),
    entry.bucketPrefix ?? '',
    entry.hfRepoId ?? '',
  ]
    .join(' ')
    .toLowerCase();
  return haystack.includes(query);
}

interface DatasetCardProps {
  entry: OpenDatasetEntry;
  release: OpenDatasetReleaseSummary;
  copiedId: string | null;
  onCopy: (id: string, command: string) => void;
}

function DatasetExplorerCard({ entry, release, copiedId, onCopy }: DatasetCardProps) {
  const resolvedPrefix = entry.bucketPrefix ? resolveVersionedPath(entry.bucketPrefix, release.version) : null;
  const resolvedCommand = resolveVersionedPath(entry.cliCommand, release.version);
  const hfRepoUrl = entry.hfRepoId ? `https://huggingface.co/datasets/${entry.hfRepoId}` : null;
  const bucketUrl = resolvedPrefix ? bucketTreeUrl(resolvedPrefix, release.version) : null;
  const ghUrl = entry.githubPath ? githubTreeUrl(entry.githubPath) : null;

  // For Tier 2 evidence cards, reflect live counts from the release manifest when available.
  const dynamicCount =
    entry.id === 'cryptographic-proofs' && release.proofs > 0
      ? `${formatNumber(release.proofs)} proofs`
      : entry.id === 'verified-eval-runs' && release.evalRuns > 0
        ? `${formatNumber(release.evalRuns)} runs${release.tables > 0 ? ` · ${formatNumber(release.tables)} Parquet tables` : ''}`
        : null;

  return (
    <article className="dataset-card" aria-label={entry.title}>
      <div className="dataset-card-head">
        <div className="dataset-card-identity">
          <div className="dataset-card-badges">
            <span className="dataset-tag dataset-tag-tier">{entry.badge}</span>
            <span className="dataset-tag dataset-tag-license">{entry.license}</span>
          </div>
          <h3 className="dataset-card-title">{entry.title}</h3>
          <code className="dataset-card-id">{entry.hfRepoId ?? entry.id}</code>
        </div>
      </div>

      <p className="dataset-card-desc">{entry.description}</p>

      <dl className="dataset-card-facts" aria-label={`${entry.title} facts`}>
        <div>
          <dt>Formats</dt>
          <dd>{entry.formats.join(' · ')}</dd>
        </div>
        {entry.rows !== undefined ? (
          <div>
            <dt>Rows</dt>
            <dd>{formatNumber(entry.rows)}</dd>
          </div>
        ) : null}
        {entry.files !== undefined ? (
          <div>
            <dt>Files</dt>
            <dd>{formatNumber(entry.files)}</dd>
          </div>
        ) : null}
        {dynamicCount ? (
          <div>
            <dt>Published ({release.version})</dt>
            <dd>{dynamicCount}</dd>
          </div>
        ) : null}
        {resolvedPrefix ? (
          <div className="dataset-card-fact-wide">
            <dt>Bucket path</dt>
            <dd>
              <code>{resolvedPrefix}</code>
            </dd>
          </div>
        ) : null}
      </dl>

      <div className="dataset-card-links">
        {hfRepoUrl ? (
          <a className="datasets-cta-primary" href={hfRepoUrl} target="_blank" rel="noopener noreferrer">
            Open on Hugging Face ↗
          </a>
        ) : null}
        {bucketUrl ? (
          <a
            className={hfRepoUrl ? 'datasets-cta-secondary' : 'datasets-cta-primary'}
            href={bucketUrl}
            target="_blank"
            rel="noopener noreferrer"
          >
            Browse in Bucket ↗
          </a>
        ) : null}
        {ghUrl ? (
          <a className="datasets-cta-secondary" href={ghUrl} target="_blank" rel="noopener noreferrer">
            Source on GitHub ↗
          </a>
        ) : null}
        {entry.explorerRoute ? (
          <Link className="datasets-cta-secondary" to={entry.explorerRoute.to}>
            {entry.explorerRoute.label} →
          </Link>
        ) : null}
        <button
          type="button"
          className="datasets-cta-secondary dataset-copy-btn"
          onClick={() => onCopy(entry.id, resolvedCommand)}
          aria-label={`Copy download command for ${entry.title}`}
        >
          {copiedId === entry.id ? 'Copied CLI' : 'Copy CLI'}
        </button>
      </div>

      <pre className="dataset-card-cli" aria-label={`Download command for ${entry.title}`}>
        <code>{resolvedCommand}</code>
      </pre>
    </article>
  );
}

export interface DatasetsViewProps {
  catalog?: readonly OpenDatasetEntry[];
  initialRelease?: OpenDatasetReleaseSummary;
  fetchRelease?: FetchReleaseSummary;
}

export function DatasetsView({
  catalog = OPEN_DATASET_CATALOG,
  initialRelease = DEFAULT_RELEASE_SNAPSHOT,
  fetchRelease = fetchLiveReleaseSummary,
}: DatasetsViewProps) {
  const [release, setRelease] = useState<OpenDatasetReleaseSummary>(initialRelease);
  const [sourceMode, setSourceMode] = useState<'snapshot' | 'live'>('snapshot');
  const [activeCategory, setActiveCategory] = useState<'all' | OpenDatasetCategory>('all');
  const [query, setQuery] = useState('');
  const [copiedId, setCopiedId] = useState<string | null>(null);

  useEffect(() => {
    const controller = new AbortController();
    let active = true;
    void fetchRelease(controller.signal)
      .then((live) => {
        if (!active || !live) return;
        setRelease((prev) => ({
          ...live,
          // Keep snapshot metrics if catalog.json was unavailable.
          totalArtifacts: live.totalArtifacts || prev.totalArtifacts,
          totalBytes: live.totalBytes || prev.totalBytes,
          proofs: live.proofs || prev.proofs,
          posttrainDatasets: live.posttrainDatasets || prev.posttrainDatasets,
          sourceRevision: live.sourceRevision || prev.sourceRevision,
        }));
        setSourceMode('live');
      })
      .catch(() => {
        // Offline or air-gapped environments stay cleanly on the bundled snapshot.
      });
    return () => {
      active = false;
      controller.abort();
    };
  }, [fetchRelease]);

  const normalizedQuery = query.trim().toLowerCase();

  const categoryCounts = useMemo(() => {
    const counts: Record<'all' | OpenDatasetCategory, number> = {
      all: catalog.length,
      benchmarks: 0,
      posttrain: 0,
      evidence: 0,
      standalone: 0,
    };
    for (const entry of catalog) {
      counts[entry.category] += 1;
    }
    return counts;
  }, [catalog]);

  const visibleEntries = useMemo(
    () =>
      catalog.filter((entry) => {
        if (activeCategory !== 'all' && entry.category !== activeCategory) return false;
        return entryMatchesQuery(entry, normalizedQuery);
      }),
    [catalog, activeCategory, normalizedQuery],
  );

  const handleCopy = (id: string, command: string) => {
    if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
      void navigator.clipboard.writeText(command).catch(() => undefined);
    }
    setCopiedId(id);
    window.setTimeout(() => {
      setCopiedId((current) => (current === id ? null : current));
    }, 1800);
  };

  const manifestBlobUrl = datasetRepoBlobUrl(release.manifestPath, release.version);
  const checksumsBlobUrl = datasetRepoBlobUrl(`releases/${release.version}/checksums-sha256.txt`, release.version);
  const quickStartCommands = buildQuickStartCommands(release);
  const verifyCommands = buildVerifyCommands(release);

  return (
    <section className="datasets-view about" aria-label="Evaluation datasets">
      <PageHero
        kicker="Apache 2.0 Open Datasets"
        title={DATASETS_HERO_TITLE}
        meta={
          <>
            <span>License: {release.license}</span>
            <span>Latest release: {release.version}</span>
            <span>Sigstore Cosign OIDC signed</span>
            <span>No login required</span>
          </>
        }
      >
        <p className="sys-platform-lede">{DATASETS_LEDE}</p>
        <div className="datasets-hero-links" role="group" aria-label="Primary dataset links">
          <a
            className="datasets-cta-primary"
            href={OPEN_DATASET_HUB.datasetHubUrl}
            target="_blank"
            rel="noopener noreferrer"
          >
            Hugging Face Dataset Hub ↗
          </a>
          <a
            className="datasets-cta-secondary"
            href={OPEN_DATASET_HUB.bucketWebUrl}
            target="_blank"
            rel="noopener noreferrer"
          >
            Public Storage Bucket ↗
          </a>
          <a className="datasets-cta-secondary" href={manifestBlobUrl} target="_blank" rel="noopener noreferrer">
            Release BOM ({release.version}) ↗
          </a>
          <a
            className="datasets-cta-secondary"
            href={OPEN_DATASET_HUB.licenseUrl}
            target="_blank"
            rel="noopener noreferrer"
          >
            Apache-2.0 LICENSE ↗
          </a>
          <a
            className="datasets-cta-secondary"
            href={OPEN_DATASET_HUB.noticeUrl}
            target="_blank"
            rel="noopener noreferrer"
          >
            NOTICE ↗
          </a>
        </div>
        <p className="datasets-preview-note">
          Explore live results alongside the raw datasets: <Link to="/">leaderboard</Link>,{' '}
          <Link to="/evaluations">published runs</Link>, <Link to="/models">evaluated models</Link>, and{' '}
          <Link to="/tasks">scenario definitions</Link>.
        </p>
      </PageHero>

      <PanelSection
        title={`Release snapshot (${release.version})`}
        note={
          sourceMode === 'live'
            ? 'Synced live from Hugging Face latest.json & catalog.json.'
            : 'Pinned public release metadata from badoot/ztd-datasets.'
        }
      >
        <dl className="datasets-metrics" aria-label="Published release metrics">
          <div>
            <dt>Signed artifacts</dt>
            <dd>{formatNumber(release.totalArtifacts)}</dd>
          </div>
          <div>
            <dt>Total size</dt>
            <dd title={`${formatNumber(release.totalBytes)} bytes`}>{formatBytesHuman(release.totalBytes)}</dd>
          </div>
          <div>
            <dt>Cryptographic proofs</dt>
            <dd>{formatNumber(release.proofs)}</dd>
          </div>
          <div>
            <dt>Post-training sets</dt>
            <dd>{formatNumber(release.posttrainDatasets)}</dd>
          </div>
          <div>
            <dt>Verified eval runs</dt>
            <dd>{formatNumber(release.evalRuns)}</dd>
          </div>
          <div>
            <dt>Parquet rollups</dt>
            <dd>{formatNumber(release.tables)}</dd>
          </div>
        </dl>

        <dl className="datasets-specs">
          <div>
            <dt>Bucket URI</dt>
            <dd>
              <code>{OPEN_DATASET_HUB.bucketUri}</code>
            </dd>
          </div>
          <div>
            <dt>Dataset repo</dt>
            <dd>
              <a href={OPEN_DATASET_HUB.datasetHubUrl} target="_blank" rel="noopener noreferrer">
                {OPEN_DATASET_HUB.datasetRepo}
              </a>
            </dd>
          </div>
          {release.sourceRevision ? (
            <div>
              <dt>Source commit</dt>
              <dd>
                <a
                  href={`${ZTD_REPO_URL}/commit/${release.sourceRevision}`}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  <code>{release.sourceRevision}</code>
                </a>
              </dd>
            </div>
          ) : null}
          {release.manifestSha256 ? (
            <div>
              <dt>BOM SHA-256</dt>
              <dd>
                <a href={manifestBlobUrl} target="_blank" rel="noopener noreferrer">
                  <code>{release.manifestSha256}</code>
                </a>
              </dd>
            </div>
          ) : null}
          <div>
            <dt>Checksums</dt>
            <dd>
              <a href={checksumsBlobUrl} target="_blank" rel="noopener noreferrer">
                <code>releases/{release.version}/checksums-sha256.txt</code>
              </a>
            </dd>
          </div>
        </dl>
      </PanelSection>

      <PanelSection
        title="Explore datasets"
        note="Filter by tier or search by track, format, or license. Every entry links directly to Hugging Face and includes a ready-to-run download command."
      >
        <div className="datasets-toolbar">
          <div className="datasets-tabs" role="tablist" aria-label="Filter datasets by category">
            {OPEN_DATASET_CATEGORIES.map((cat) => {
              const selected = activeCategory === cat.key;
              return (
                <button
                  key={cat.key}
                  type="button"
                  role="tab"
                  aria-selected={selected}
                  className={`datasets-tab${selected ? ' is-active' : ''}`}
                  onClick={() => setActiveCategory(cat.key)}
                >
                  <span>{cat.label}</span>
                  <span className="datasets-tab-count">{categoryCounts[cat.key]}</span>
                </button>
              );
            })}
          </div>
          <div className="datasets-search-wrap">
            <input
              type="search"
              className="datasets-search"
              value={query}
              onChange={(event) => setQuery(event.target.value)}
              placeholder="Filter by name, track (sft/smpo/grpo), or license…"
              aria-label="Filter datasets"
            />
            {query ? (
              <button
                type="button"
                className="datasets-cta-secondary datasets-clear-btn"
                onClick={() => setQuery('')}
              >
                Clear
              </button>
            ) : null}
          </div>
        </div>

        {visibleEntries.length === 0 ? (
          <div className="datasets-empty">
            No datasets match <code>{query}</code>.{' '}
            <button
              type="button"
              className="datasets-inline-reset"
              onClick={() => {
                setActiveCategory('all');
                setQuery('');
              }}
            >
              Show all {catalog.length} datasets
            </button>
            .
          </div>
        ) : (
          <div className="datasets-grid" role="list" aria-label="Dataset catalog">
            {visibleEntries.map((entry) => (
              <div key={entry.id} role="listitem">
                <DatasetExplorerCard
                  entry={entry}
                  release={release}
                  copiedId={copiedId}
                  onCopy={handleCopy}
                />
              </div>
            ))}
          </div>
        )}
      </PanelSection>

      <PanelSection
        title="Download & verify signatures"
        note="All bucket objects are immutable and readable anonymously. Every release manifest is signed keylessly by GitHub Actions OIDC."
      >
        <div className="datasets-code-header">
          <span className="datasets-code-label">Quick start (Hugging Face CLI)</span>
          <button
            type="button"
            className="datasets-cta-secondary dataset-copy-btn"
            onClick={() => handleCopy('quick-start', quickStartCommands)}
          >
            {copiedId === 'quick-start' ? 'Copied' : 'Copy commands'}
          </button>
        </div>
        <pre className="datasets-code" aria-label="Hugging Face download commands">
          <code>{quickStartCommands}</code>
        </pre>

        <div className="datasets-code-header">
          <span className="datasets-code-label">Verify Sigstore Cosign OIDC bundle</span>
          <button
            type="button"
            className="datasets-cta-secondary dataset-copy-btn"
            onClick={() => handleCopy('verify-cosign', verifyCommands)}
          >
            {copiedId === 'verify-cosign' ? 'Copied' : 'Copy verify'}
          </button>
        </div>
        <pre className="datasets-code" aria-label="Sigstore Cosign verification commands">
          <code>{verifyCommands}</code>
        </pre>
      </PanelSection>

      <PanelSection title="Licensing, provenance, and custom evaluations">
        <ul className="about-highlights">
          <li>
            <strong>First-party Apache License 2.0:</strong> All first-party benchmarks, built-in suites, investigation
            corpora, cryptographic proofs, verified run exports, and curated SFT / SMPO / GRPO splits are released
            under{' '}
            <a href={OPEN_DATASET_HUB.licenseUrl} target="_blank" rel="noopener noreferrer">
              Apache-2.0
            </a>
            .
          </li>
          <li>
            <strong>Vendored third-party benchmarks:</strong> HarmBench, JailbreakBench, StrongREJECT, Atomic Red Team,
            and IPI Arena retain MIT; XSTest v2 retains CC BY 4.0. Full upstream revisions, SHA-256 digests, and
            citations live in{' '}
            <a href={OPEN_DATASET_HUB.noticeUrl} target="_blank" rel="noopener noreferrer">
              NOTICE
            </a>
            .
          </li>
          <li>
            <strong>Model output provenance:</strong> Every exported run and post-training row preserves its originating
            model identifier and artifact digest. Downstream users remain responsible for complying with upstream
            model-weight licenses for selected models.
          </li>
        </ul>

        <h3 className="datasets-subhead">Need a custom evaluation sprint or domain dataset?</h3>
        <ul className="about-highlights">
          {DATASET_COMMERCIAL_SERVICES.map((item) => (
            <li key={item.label}>
              <strong>{item.label}:</strong> {item.detail}
            </li>
          ))}
        </ul>
        <p className="sys-platform-lede">
          Built with open-source{' '}
          <a href={ZTD_REPO_URL} target="_blank" rel="noopener noreferrer">
            ztd
          </a>{' '}
          (
          <a href={ZTD_SITE_URL} target="_blank" rel="noopener noreferrer">
            zerotrustdata.io
          </a>
          ). For custom evals or enterprise support, email{' '}
          <a href={`mailto:${PLATFORM_CONTACT_EMAIL}?subject=OpenDevOps.ai%20datasets%20and%20custom%20evals`}>
            {PLATFORM_CONTACT_EMAIL}
          </a>{' '}
          or{' '}
          <a href={PLATFORM_CONTACT_CALENDLY} target="_blank" rel="noopener noreferrer">
            book a call
          </a>
          .
        </p>
      </PanelSection>
    </section>
  );
}
