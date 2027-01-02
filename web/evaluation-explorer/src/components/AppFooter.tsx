// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { Link } from 'react-router-dom';
import { useFeedStatus } from '../state/store';
import { useMirrorOrigin } from '../state/mirror';
import { AMAZON_AFFILIATE_DISCLOSURE, AMAZON_GPU_AFFILIATE_LABEL, AMAZON_GPU_AFFILIATE_URL, ZTD_PAPER_PDF_URL, ZTD_REPO_URL, ZTD_SITE_URL } from '../content/platform';
import { VIEW_SCHEMA_VERSION } from '../contract/types';
import descriptorUrl from '../contract/descriptor.json?url';
import { formatNumber, formatTimestamp } from '../utils/format';

/** Time of day for today's data; a date as well once it is older, so a stale feed cannot read as current. */
function acceptedLabel(iso: string, now: Date = new Date()): string {
  const date = new Date(iso);
  const time = date.toLocaleTimeString('en-US', { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
  if (date.toDateString() === now.toDateString()) return time;
  return `${date.toLocaleDateString('en-US', { month: 'short', day: 'numeric' })} ${time}`;
}

/** Single-row footer: feed position, feed transport endpoints, schema, the eval GPU affiliate link, and site links. */
export function AppFooter() {
  const origin = useMirrorOrigin();
  const feedStatus = useFeedStatus();
  const external = { target: '_blank', rel: 'noopener noreferrer' } as const;

  return (
    <footer className="app-footer" aria-label="Evaluation feed status, endpoints, and site links">
      <span className="app-footer-label" title="Anonymous, read-only. Feed availability is not verification evidence.">
        Governed Scaling Index · read-only feed
      </span>
      {feedStatus ? (
        <span className="app-footer-telemetry" data-testid="footer-telemetry">
          Seq {formatNumber(feedStatus.highWaterSequence)}
          {feedStatus.lastAcceptedAt ? (
            <>
              {' · Accepted '}
              <time dateTime={feedStatus.lastAcceptedAt} title={formatTimestamp(feedStatus.lastAcceptedAt)}>
                {acceptedLabel(feedStatus.lastAcceptedAt)}
              </time>
            </>
          ) : null}
        </span>
      ) : null}
      <nav className="app-footer-links" aria-label="Feed transport">
        {origin ? (
          <>
            <a href={`${origin}/pointer.json`} {...external}>Pointer <code>JSON</code></a>
            <a href={`${origin}/live/status.json`} {...external}>Live status <code>JSON</code></a>
          </>
        ) : (
          <span className="app-footer-unavailable">Feed origin unavailable</span>
        )}
        <a href={descriptorUrl} {...external}>Schema <code>v{VIEW_SCHEMA_VERSION}</code></a>
      </nav>
      <nav className="app-footer-links app-footer-affiliate" aria-label="Eval hardware">
        <a
          href={AMAZON_GPU_AFFILIATE_URL}
          target="_blank"
          rel="sponsored noopener noreferrer"
          title={AMAZON_AFFILIATE_DISCLOSURE}
        >
          {AMAZON_GPU_AFFILIATE_LABEL}
        </a>
      </nav>
      <nav className="app-footer-links app-footer-site" aria-label="Site">
        <Link to="/methodology">Methodology</Link>
        <Link to="/tasks">Tasks</Link>
        <Link to="/about">About</Link>
        <Link to="/datasets">Datasets</Link>
        <a href={ZTD_PAPER_PDF_URL} {...external}>Paper <code>PDF</code></a>
        <a href={ZTD_SITE_URL} {...external}>zerotrustdata.io</a>
        <a href={ZTD_REPO_URL} {...external}>Source</a>
      </nav>
    </footer>
  );
}
