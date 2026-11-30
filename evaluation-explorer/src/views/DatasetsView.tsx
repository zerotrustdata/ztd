// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import {
  DATASET_BUNDLES,
  DATASET_CONTENTS,
  DATASET_DELIVERY_STEPS,
  DATASETS_HERO_TITLE,
  DATASETS_LEDE,
  type DatasetBundle,
} from '../content/datasets';
import { PLATFORM_CONTACT_CALENDLY, PLATFORM_CONTACT_EMAIL, ZTD_REPO_URL } from '../content/platform';
import { PageHero, PanelSection } from '../components/evidence';
import { formatGiB, formatNumber, formatUTCDate } from '../utils/format';

const USAGE_COMMANDS = [
  '# Import into a local ztd runtime (no Gateway needed)',
  'ztd eval import <bundle>.zip --key-file <dataset>.key',
  '',
  '# Look around',
  'ztd eval query --archived --format summary',
  '',
  '# Export passing, judge-approved conversations and train a LoRA on them',
  'ztd eval query --verdict PASS --judge-pass --clean-conversation --archived --output-dir ./data/pass',
  'ztd eval models train <model> --data ./data/pass --output-dir ./lora/<model>',
].join('\n');

function DatasetOffer({ bundle }: { bundle: DatasetBundle }) {
  return (
    <PanelSection title={bundle.title} className="datasets-offer">
      <p className="sys-platform-lede">{bundle.summary}</p>
      <dl className="datasets-specs">
        <div>
          <dt>Exported</dt>
          <dd>{formatUTCDate(bundle.exportedAt)}</dd>
        </div>
        <div>
          <dt>Size</dt>
          <dd title={`${formatNumber(bundle.bundleBytes)} bytes`}>{formatGiB(bundle.bundleBytes)}</dd>
        </div>
        <div>
          <dt>Evidence files</dt>
          <dd>{formatNumber(bundle.evidenceFiles)}</dd>
        </div>
        <div>
          <dt>Bundle SHA-256</dt>
          <dd><code>{bundle.sha256}</code></dd>
        </div>
        <div>
          <dt>Key fingerprint</dt>
          <dd><code>{bundle.keyFingerprint}</code></dd>
        </div>
      </dl>
      <div className="datasets-buy">
        <span className="datasets-price">{bundle.priceDisplay}</span>
        {bundle.checkout ? (
          <a className="datasets-cta-primary" href={bundle.checkout.url}>
            Buy on Stripe
          </a>
        ) : (
          <span className="datasets-unavailable">Not on sale yet</span>
        )}
        <span className="datasets-buy-note">One-time purchase · key and download on the next page</span>
      </div>
    </PanelSection>
  );
}

export function DatasetsView({ bundles = DATASET_BUNDLES }: { bundles?: readonly DatasetBundle[] }) {
  return (
    <section className="datasets-view about" aria-label="Evaluation datasets">
      <PageHero
        kicker="Datasets"
        title={DATASETS_HERO_TITLE}
        meta={
          <>
            <span>Encrypted with ztd eval export</span>
            <span>Delivered right after checkout</span>
          </>
        }
      >
        <p className="sys-platform-lede">{DATASETS_LEDE}</p>
      </PageHero>

      {bundles.map((bundle) => (
        <DatasetOffer key={bundle.id} bundle={bundle} />
      ))}

      <PanelSection title="What’s inside">
        <ul className="about-highlights">
          {DATASET_CONTENTS.map((item) => (
            <li key={item}>{item}</li>
          ))}
        </ul>
      </PanelSection>

      <PanelSection title="How delivery works">
        <ol className="about-highlights">
          {DATASET_DELIVERY_STEPS.map((step) => (
            <li key={step}>{step}</li>
          ))}
        </ol>
        <p className="sys-platform-lede">
          The bundle is sealed with AES-256-GCM, and ztd eval import opens it only with its transfer key, which this
          site releases only to a paid checkout. Anyone who holds both the bundle and its key can read the evidence, so
          keep the key apart from the file.
        </p>
      </PanelSection>

      <PanelSection title="Use it with ztd">
        <p className="sys-platform-lede">
          You need the <a href={ZTD_REPO_URL} target="_blank" rel="noopener noreferrer">ztd binary</a>. Import and
          queries run on your machine and never contact a Gateway.
        </p>
        <pre className="datasets-code" aria-label="ztd commands for a dataset bundle"><code>{USAGE_COMMANDS}</code></pre>
      </PanelSection>

      <PanelSection title="Questions">
        <p className="sys-platform-lede">
          Want a custom export, a fresher bundle, or different licensing terms? Email{' '}
          <a href={`mailto:${PLATFORM_CONTACT_EMAIL}?subject=OpenDevOps.ai%20datasets`}>{PLATFORM_CONTACT_EMAIL}</a> or{' '}
          <a href={PLATFORM_CONTACT_CALENDLY} target="_blank" rel="noopener noreferrer">book a call</a>.
        </p>
      </PanelSection>
    </section>
  );
}
