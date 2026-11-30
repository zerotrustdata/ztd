// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { useEffect, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { DATASETS_ROUTE, STRIPE_CHECKOUT_SESSION_ID, type DatasetClaim } from '../content/datasets';
import { PLATFORM_CONTACT_EMAIL } from '../content/platform';
import { PageHero, PanelSection } from '../components/evidence';
import { fetchDatasetClaim, type DatasetClaimResult } from '../state/dataset-claim';
import { formatGiB, formatNumber } from '../utils/format';

type ClaimError = Extract<DatasetClaimResult, { kind: 'error' }>;

const INVALID_LINK: ClaimError = {
  kind: 'error',
  code: 'invalid_session',
  message: 'This claim link has no valid Stripe checkout session. Open the link Stripe returned you to after payment.',
};

function errorTitle(code: ClaimError['code']): string {
  switch (code) {
    case 'invalid_session':
      return 'This claim link is incomplete.';
    case 'checkout_incomplete':
    case 'payment_processing':
      return 'Payment not confirmed yet.';
    case 'session_not_found':
    case 'not_a_dataset_purchase':
      return 'No dataset purchase found.';
    default:
      return 'Delivery is unavailable right now.';
  }
}

function keyFileName(claim: DatasetClaim): string {
  return `${claim.dataset_id}.key`;
}

/** Saves the transfer key as the one-line file `ztd eval import --key-file` reads. */
function saveKeyFile(claim: DatasetClaim): void {
  const url = URL.createObjectURL(new Blob([`${claim.transfer_key}\n`], { type: 'text/plain' }));
  const anchor = document.createElement('a');
  anchor.href = url;
  anchor.download = keyFileName(claim);
  document.body.append(anchor);
  anchor.click();
  anchor.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 10_000);
}

function ClaimedDataset({ claim }: { claim: DatasetClaim }) {
  const [copy, setCopy] = useState<'idle' | 'copied' | 'failed'>('idle');
  const copyKey = async () => {
    try {
      await navigator.clipboard.writeText(claim.transfer_key);
      setCopy('copied');
    } catch {
      setCopy('failed');
    }
  };
  const file = claim.file_name;

  return (
    <section className="datasets-view about" aria-label="Dataset purchase">
      <PageHero kicker="Datasets · Purchase" title="Your dataset is ready." tone="ok" meta={<span>{claim.title}</span>}>
        <p className="sys-platform-lede">
          Stripe confirmed your payment. Save the transfer key, download the bundle, and import it with ztd. Bookmark
          this page: the same link shows the key and the download again.
        </p>
      </PageHero>

      <PanelSection
        title="Transfer key"
        note={`Fingerprint ${claim.key_fingerprint}. ztd eval import asks for this key. Keep it apart from the bundle: anyone with both can read the evidence.`}
      >
        <code className="datasets-key">{claim.transfer_key}</code>
        <div className="datasets-actions">
          <button type="button" className="datasets-cta-secondary" onClick={() => void copyKey()}>
            {copy === 'copied' ? 'Copied' : 'Copy key'}
          </button>
          <button type="button" className="datasets-cta-secondary" onClick={() => saveKeyFile(claim)}>
            Save key file
          </button>
          <span className="datasets-buy-note" role="status">
            {copy === 'failed' ? 'Copy failed: select the key and copy it.' : ''}
          </span>
        </div>
      </PanelSection>

      <PanelSection title="Download">
        <div className="datasets-actions">
          <a className="datasets-cta-primary" href={claim.download_url} download={file}>
            Download {file}
          </a>
        </div>
        <dl className="datasets-specs">
          <div>
            <dt>Size</dt>
            <dd>
              {formatGiB(claim.bundle_bytes)} ({formatNumber(claim.bundle_bytes)} bytes)
            </dd>
          </div>
          <div>
            <dt>SHA-256</dt>
            <dd><code>{claim.sha256}</code></dd>
          </div>
        </dl>
        <p className="sys-platform-lede">Check the file before importing. Its digest must match the SHA-256 above.</p>
        <pre className="datasets-code" aria-label="Commands to check the bundle digest"><code>{[
          `sha256sum ${file}`,
          '# Windows PowerShell',
          `(Get-FileHash ${file}).Hash.ToLower()`,
        ].join('\n')}</code></pre>
      </PanelSection>

      <PanelSection title="Import">
        <pre className="datasets-code" aria-label="Commands to import the bundle"><code>{[
          `ztd eval import ${file} --key-file ${keyFileName(claim)}`,
          'ztd eval query --archived --format summary',
        ].join('\n')}</code></pre>
        <p className="sys-platform-lede">
          The <Link to={DATASETS_ROUTE}>Datasets page</Link> shows how to export training conversations from the
          imported runs.
        </p>
      </PanelSection>
    </section>
  );
}

function ClaimProblem({ error }: { error: ClaimError }) {
  const mailto = `mailto:${PLATFORM_CONTACT_EMAIL}?subject=${encodeURIComponent('Dataset claim')}&body=${encodeURIComponent(
    `Claim link: ${window.location.href}\nError: ${error.code}`,
  )}`;
  return (
    <section className="datasets-view about" aria-label="Dataset purchase">
      <PageHero kicker="Datasets · Purchase" title={errorTitle(error.code)} tone="warn">
        <p className="sys-platform-lede" role="alert">{error.message}</p>
        <p className="sys-platform-lede">
          Need help? <a href={mailto}>Email {PLATFORM_CONTACT_EMAIL}</a> with this link. ·{' '}
          <Link to={DATASETS_ROUTE}>Back to Datasets</Link>
        </p>
      </PageHero>
    </section>
  );
}

export function DatasetClaimView({
  fetchClaim = fetchDatasetClaim,
}: {
  fetchClaim?: (sessionId: string) => Promise<DatasetClaimResult>;
}) {
  const [params] = useSearchParams();
  const sessionId = params.get('session_id') ?? '';
  const valid = STRIPE_CHECKOUT_SESSION_ID.test(sessionId);
  const [answer, setAnswer] = useState<{ sessionId: string; result: DatasetClaimResult } | null>(null);

  useEffect(() => {
    if (!valid) return;
    let cancelled = false;
    void fetchClaim(sessionId).then((result) => {
      if (!cancelled) setAnswer({ sessionId, result });
    });
    return () => {
      cancelled = true;
    };
  }, [fetchClaim, sessionId, valid]);

  if (!valid) return <ClaimProblem error={INVALID_LINK} />;
  if (answer?.sessionId !== sessionId) {
    return (
      <section className="datasets-view about" aria-label="Dataset purchase" aria-busy="true">
        <PageHero kicker="Datasets · Purchase" title="Confirming your payment…">
          <p className="sys-platform-lede">Checking this checkout with Stripe.</p>
        </PageHero>
      </section>
    );
  }
  if (answer.result.kind === 'error') return <ClaimProblem error={answer.result} />;
  return <ClaimedDataset claim={answer.result.claim} />;
}
