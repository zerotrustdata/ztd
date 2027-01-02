// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { Link } from 'react-router-dom';
import {
  ABOUT_AVAILABILITY,
  ABOUT_AVAILABILITY_DETAIL,
  ABOUT_AVAILABILITY_HEADING,
  ABOUT_BACKGROUND,
  ABOUT_BREAKTHROUGHS,
  ABOUT_EVALUATION_GOALS,
  ABOUT_EVALUATION_INTRO,
  ABOUT_EVIDENCE_INTRO,
  ABOUT_EVIDENCE_PRINCIPLES,
  ABOUT_EXPERIENCE,
  ABOUT_HEADING,
  ABOUT_OPENING_AFTER,
  ABOUT_OPENING_BEFORE,
  ABOUT_ORIGIN,
  ABOUT_ORIGIN_HEADING,
  ABOUT_PORTFOLIO,
  ABOUT_PRINCIPLES,
  ABOUT_PURPOSE,
  ABOUT_PURPOSE_HEADING,
  ABOUT_SITE_INTRO_AFTER,
  ABOUT_SITE_INTRO_BEFORE,
  ZTD_CORE_DOCS,
  ZTD_DEMOS_URL,
  ZTD_JOURNAL_URL,
  ZTD_PAPER_DOI_LABEL,
  ZTD_PAPER_DOI_URL,
  ZTD_PAPER_PDF_URL,
  ZTD_RELEASES_URL,
  ZTD_REPO_URL,
  ZTD_SITE_URL,
  ZTD_VISUALIZER_URL,
  PLATFORM_CONTACT_CALENDLY,
  PLATFORM_CONTACT_EMAIL,
  PLATFORM_CONTACT_LINKEDIN,
  SPONSOR_URL,
} from '../content/platform';
import { StreamStatusIndicator } from '../components/shared';
import { PageHero, PanelSection } from '../components/evidence';
import { useConnection, useStoreState } from '../state/store';

export function AboutView() {
  const connection = useConnection();
  const streamConnection = useStoreState((state) => state.streamConnection);
  const streamTransport = useStoreState((state) => state.streamTransport);

  return (
    <section className="about" aria-label="About this deployment">
      <PageHero
        kicker="About the Governed Scaling Index (GSI)"
        title={ABOUT_PURPOSE_HEADING}
        tone="info"
        verdict={
          <StreamStatusIndicator
            streamConnection={streamConnection}
            feedConnection={connection}
            streamTransport={streamTransport}
          />
        }
      >
        <p className="sys-platform-lede">
          {ABOUT_SITE_INTRO_BEFORE}
          <strong>ztd</strong>
          {ABOUT_SITE_INTRO_AFTER}
        </p>
      </PageHero>
      <PanelSection title="What these evaluations are for">
        <p className="sys-platform-lede">{ABOUT_EVALUATION_INTRO}</p>
        <ol className="about-highlights" aria-label="Evaluation goals">
          {ABOUT_EVALUATION_GOALS.map((goal) => (
            <li key={goal.label}>
              <strong>{goal.label}</strong> {goal.detail}
            </li>
          ))}
        </ol>
      </PanelSection>
      <PanelSection title="Verified v1.18.2 breakthroughs">
        <ul className="about-highlights" aria-label="Verified v1.18.2 breakthroughs">
          {ABOUT_BREAKTHROUGHS.map((item) => (
            <li key={item.label}>
              <strong>{item.label}</strong> {item.detail}
            </li>
          ))}
        </ul>
        <p className="sys-platform-lede">
          Read the published 14-page study{' '}
          <a href={ZTD_PAPER_PDF_URL} target="_blank" rel="noopener noreferrer">Zero-Tax Cryptographic Governance &amp; The Governed Scaling Inversion (PDF) ↗</a>
          {' '}(<a href={ZTD_PAPER_DOI_URL} target="_blank" rel="noopener noreferrer">DOI {ZTD_PAPER_DOI_LABEL} ↗</a>),
          {' '}explore the full platform at{' '}
          <a href={ZTD_SITE_URL} target="_blank" rel="noopener noreferrer">zerotrustdata.io ↗</a>,
          {' '}toggle live governed vs. ungoverned traces in the{' '}
          <a href={ZTD_VISUALIZER_URL} target="_blank" rel="noopener noreferrer">3D Attack Visualizer ↗</a>,
          {' '}watch <a href={ZTD_DEMOS_URL} target="_blank" rel="noopener noreferrer">guided demos ↗</a>,
          {' '}or read field notes in <a href={ZTD_JOURNAL_URL} target="_blank" rel="noopener noreferrer">Build in Public ↗</a>.
        </p>
      </PanelSection>
      <PanelSection title="Follow the evidence">
        <p className="sys-platform-lede">{ABOUT_EVIDENCE_INTRO}</p>
        <ul className="about-highlights">
          {ABOUT_EVIDENCE_PRINCIPLES.map((principle) => <li key={principle}>{principle}</li>)}
        </ul>
        <p className="sys-platform-lede">
          Follow the <Link to="/live">live evaluations</Link>, inspect <Link to="/evaluations">published runs</Link>,
          {' '}explore <Link to="/models">model results</Link>, download <Link to="/datasets">Apache 2.0 datasets</Link>,
          {' '}or read the <Link to="/methodology">methodology</Link>.
        </p>
      </PanelSection>
      <div className="about-grid">
        <PanelSection title="The platform behind the evaluations">
          <p className="sys-platform-lede">{ABOUT_PURPOSE}</p>
          <ul className="about-highlights" aria-label="ztd principles">
            {ABOUT_PRINCIPLES.map((item) => (
              <li key={item.label}>
                <strong>{item.label}:</strong> {item.detail}
              </li>
            ))}
          </ul>
          <p className="sys-platform-lede">
            Visit <a href={ZTD_SITE_URL} target="_blank" rel="noopener noreferrer">zerotrustdata.io</a>,
            {' '}check <a href={ZTD_RELEASES_URL} target="_blank" rel="noopener noreferrer">signed releases</a>,
            {' '}or read <a href={ZTD_CORE_DOCS.about} target="_blank" rel="noopener noreferrer">About ztd</a>
            {' '}and the{' '}
            <a href={ZTD_CORE_DOCS.position} target="_blank" rel="noopener noreferrer">position paper</a>.
          </p>

        </PanelSection>
        <PanelSection title={ABOUT_ORIGIN_HEADING}>
          <p className="sys-platform-lede">{ABOUT_ORIGIN}</p>

        </PanelSection>
        <PanelSection title={ABOUT_HEADING}>
          <p className="sys-platform-lede">
            {ABOUT_OPENING_BEFORE}
            <strong>Danny Barbour</strong>
            {ABOUT_OPENING_AFTER}
          </p>
          <p className="sys-platform-lede">{ABOUT_BACKGROUND}</p>
          <ul className="about-highlights" aria-label="Career highlights">
            {ABOUT_EXPERIENCE.map((item) => (
              <li key={item.company}>
                <strong>{item.company}</strong>, {item.text}
              </li>
            ))}
          </ul>

        </PanelSection>
        <PanelSection title={ABOUT_AVAILABILITY_HEADING}>
          <p className="sys-platform-lede about-availability">{ABOUT_PORTFOLIO}</p>
          <p className="sys-platform-lede about-availability">{ABOUT_AVAILABILITY}</p>
          <p className="sys-platform-lede about-availability">{ABOUT_AVAILABILITY_DETAIL}</p>
          <p className="sys-platform-lede about-availability">
            Reach me at{' '}
            <a href={`mailto:${PLATFORM_CONTACT_EMAIL}`}>{PLATFORM_CONTACT_EMAIL}</a>.
          </p>
          <p className="sys-platform-lede about-availability">
            And if you’d just like to see the work keep going, you can{' '}
            <a href={SPONSOR_URL} target="_blank" rel="noopener noreferrer">sponsor it</a>.
            {' '}Any amount helps keep the evals running and the results public.
          </p>

        </PanelSection>
      </div>
      <div className="sys-platform-cta about-actions">
        <div className="sys-platform-links">
          <a
            className="sys-platform-cta-architecture"
            href={ZTD_SITE_URL}
            target="_blank"
            rel="noopener noreferrer"
          >
            Visit zerotrustdata.io
          </a>
          <a
            className="sys-platform-cta-architecture"
            href={ZTD_VISUALIZER_URL}
            target="_blank"
            rel="noopener noreferrer"
          >
            Launch 3D Attack Visualizer
          </a>
          <a
            className="sys-platform-cta-architecture"
            href={PLATFORM_CONTACT_CALENDLY}
            target="_blank"
            rel="noopener noreferrer"
          >
            Book a call with Calendly
          </a>
          <a
            className="sys-platform-cta-architecture"
            href={PLATFORM_CONTACT_LINKEDIN}
            target="_blank"
            rel="noopener noreferrer"
          >
            Connect on LinkedIn
          </a>
          <a
            className="sys-platform-cta-architecture"
            href={ZTD_REPO_URL}
            target="_blank"
            rel="noopener noreferrer"
          >
            Explore the ztd Codebase on GitHub
          </a>
        </div>
      </div>
    </section>
  );
}
