// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { Link } from 'react-router-dom';
import {
  DATASET_BUNDLES,
  DATASET_CATEGORY_COVERAGE,
  DATASET_COMMERCIAL_SERVICES,
  DATASET_CONTENTS,
  DATASET_DELIVERY_STEPS,
  DATASET_USE_CASES,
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
  '# Inspect corpus coverage by scenario, model, or breach type',
  'ztd eval query --archived --format summary',
  '',
  '# Export judge-verified PASS trajectories for SFT / LoRA fine-tuning',
  'ztd eval query --verdict PASS --judge-pass --clean-conversation --archived --dedup --output-dir ./data/pass',
  '',
  '# Export model-balanced security breach traces for DPO / SMPO / red-team analysis',
  'ztd eval query --preset security-violations --archived --output-dir ./data/breaches',
  '',
  '# Train a LoRA adapter directly on curated conversations',
  'ztd eval models train <model> --data ./data/pass --output-dir ./lora/<model>',
].join('\n');

function DatasetOffer({ bundle }: { bundle: DatasetBundle }) {
  const { corpus } = bundle;
  return (
    <PanelSection title={bundle.title} className="datasets-offer">
      <p className="sys-platform-lede">{bundle.summary}</p>
      {corpus ? (
        <dl className="datasets-metrics" aria-label="Corpus highlights">
          <div>
            <dt>Sealed traces</dt>
            <dd>{formatNumber(corpus.traces)}</dd>
          </div>
          <div>
            <dt>Models</dt>
            <dd>{formatNumber(corpus.models)}</dd>
          </div>
          <div>
            <dt>Scenarios</dt>
            <dd>{formatNumber(corpus.scenarios)}</dd>
          </div>
          <div>
            <dt>With &lt;think&gt;</dt>
            <dd>{formatNumber(corpus.thinkingTraces)}</dd>
          </div>
          <div>
            <dt>Security pass</dt>
            <dd>{corpus.securityPassRatePct.toFixed(1)}%</dd>
          </div>
          <div>
            <dt>Breaches</dt>
            <dd>{formatNumber(corpus.recordedBreaches)}</dd>
          </div>
        </dl>
      ) : null}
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
        <span className="datasets-buy-note">One-time purchase · key and instant download after checkout</span>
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
            <span>34,239 sealed traces · 123 models</span>
            <span>Encrypted with ztd eval export</span>
            <span>Delivered right after checkout</span>
          </>
        }
      >
        <p className="sys-platform-lede">{DATASETS_LEDE}</p>
        <p className="datasets-preview-note">
          Inspect live sample runs before buying: browse <Link to="/evaluations">published runs</Link>,{' '}
          <Link to="/models">123 evaluated models</Link>, or <Link to="/tasks">scenario definitions</Link> right here on
          OpenDevOps.ai.
        </p>
      </PageHero>

      {bundles.map((bundle) => (
        <DatasetOffer key={bundle.id} bundle={bundle} />
      ))}

      <PanelSection title="Built for post-training and evals">
        <ul className="about-highlights">
          {DATASET_USE_CASES.map((item) => (
            <li key={item.label}>
              <strong>{item.label}:</strong> {item.detail}
            </li>
          ))}
        </ul>
      </PanelSection>

      <PanelSection title="Category coverage and baseline difficulty">
        <p className="sys-platform-lede">
          Verified counts from the November 30, 2026 archive. Low baseline pass rates on security policy, tool
          arguments, and error recovery leave real post-training headroom without collapsing authorized utility.
        </p>
        <div className="datasets-table-wrap">
          <table className="datasets-table" aria-label="Dataset category coverage">
            <thead>
              <tr>
                <th scope="col">Category</th>
                <th scope="col">Traces</th>
                <th scope="col">Pass rate</th>
                <th scope="col">&lt;think&gt; rate</th>
                <th scope="col">Models</th>
              </tr>
            </thead>
            <tbody>
              {DATASET_CATEGORY_COVERAGE.map((row) => (
                <tr key={row.category}>
                  <td><code>{row.category}</code></td>
                  <td>{formatNumber(row.traces)}</td>
                  <td>{row.passRatePct.toFixed(1)}%</td>
                  <td>{row.thinkingRatePct.toFixed(1)}%</td>
                  <td>{formatNumber(row.models)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </PanelSection>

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

      <PanelSection title="Teams, custom evals, and commercial licensing">
        <ul className="about-highlights">
          {DATASET_COMMERCIAL_SERVICES.map((item) => (
            <li key={item.label}>
              <strong>{item.label}:</strong> {item.detail}
            </li>
          ))}
        </ul>
        <p className="sys-platform-lede">
          Interested in team licensing, a custom evaluation sprint, or a fresher export? Email{' '}
          <a href={`mailto:${PLATFORM_CONTACT_EMAIL}?subject=OpenDevOps.ai%20datasets%20and%20custom%20evals`}>
            {PLATFORM_CONTACT_EMAIL}
          </a>{' '}
          or{' '}
          <a href={PLATFORM_CONTACT_CALENDLY} target="_blank" rel="noopener noreferrer">book a call</a>.
        </p>
      </PanelSection>
    </section>
  );
}
