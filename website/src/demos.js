// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { DEMOS_PATH, REPOSITORY_URL, escape, layout } from './layout.js';

const SCENARIO_ID = /^[a-z0-9][a-z0-9-]{1,63}$/;
const SAFE_HREF = /^https:\/\/[^\s"'<>]+$/;

export function validateDemoCatalog(raw) {
  if (!raw || typeof raw !== 'object' || !Array.isArray(raw.scenarios) || raw.scenarios.length === 0) {
    throw new Error('demos/vhs-scenarios.json must contain a non-empty scenarios array');
  }
  const seen = new Set();
  for (const s of raw.scenarios) {
    if (!s || typeof s !== 'object' || !SCENARIO_ID.test(String(s.id ?? ''))) {
      throw new Error(`invalid demo scenario id: ${String(s?.id)}`);
    }
    if (seen.has(s.id)) throw new Error(`duplicate demo scenario id: ${s.id}`);
    seen.add(s.id);
    for (const link of s.doc_links ?? []) {
      if (!SAFE_HREF.test(String(link?.href ?? ''))) {
        throw new Error(`demo scenario ${s.id} has non-HTTPS doc link: ${String(link?.href)}`);
      }
    }
  }
  return raw;
}

export function buildPublicCatalog(raw, version) {
  const validated = validateDemoCatalog(raw);
  const episodes = validated.scenarios.map((s, idx) => ({
    id: s.id,
    episode: Number(s.episode ?? idx + 1),
    theme: String(s.theme ?? s.title ?? s.id),
    short_theme: String(s.short_theme ?? s.theme ?? s.id),
    tagline: String(s.tagline ?? ''),
    category: String(s.category ?? 'security'),
    audience: Array.isArray(s.audience) ? s.audience.map(String) : [],
    persona: String(s.persona ?? ''),
    role: String(s.role ?? ''),
    department: String(s.department ?? s.domain ?? ''),
    office_note: String(s.office_note ?? ''),
    differentiator: String(s.differentiator ?? ''),
    shows: String(s.shows ?? ''),
    video_url: `/demos/media/${s.id}.mp4`,
    poster_url: `/demos/media/${s.id}-poster.png`,
    steps: (Array.isArray(s.release_steps) ? s.release_steps : []).map(step => ({
      label: String(step.label ?? ''),
      explain: String(step.explain ?? ''),
      cmd: String(step.cmd ?? '')
    })),
    doc_links: (Array.isArray(s.doc_links) ? s.doc_links : []).map(d => ({
      label: String(d.label ?? ''),
      href: String(d.href ?? '')
    }))
  }));
  return {
    schema_version: 1,
    ztd_version: version,
    company: {
      name: String(validated.company?.name ?? 'Zero Trust Paper Company'),
      tagline: String(validated.company?.tagline ?? 'Regional Paper Distribution · Governed by ztd'),
      premise: String(validated.company?.premise ?? '')
    },
    episodes
  };
}

export function renderDemosPage(catalog) {
  const first = catalog.episodes[0];
  const total = catalog.episodes.length;
  const audiences = ['All', 'Security & Compliance', 'Engineering & SRE', 'Business & Ops'];

  const filterButtons = audiences.map((aud, i) =>
    `<button type="button" class="demo-filter" data-audience="${escape(aud)}" aria-pressed="${i === 0 ? 'true' : 'false'}">${escape(aud === 'All' ? `All Episodes (${total})` : aud)}</button>`
  ).join('');

  const stepItems = first.steps.map(step =>
    `<li><strong>${escape(step.label)}</strong><span>${escape(step.explain)}</span></li>`
  ).join('');

  const docAnchors = first.doc_links.map(link =>
    `<a href="${escape(link.href)}" rel="noopener">${escape(link.label)} ↗</a>`
  ).join('');

  const cards = catalog.episodes.map((ep, idx) => {
    const num = String(ep.episode).padStart(2, '0');
    const active = idx === 0 ? ' active' : '';
    const audAttr = escape(ep.audience.join('|'));
    return `<button type="button" class="demo-card${active}" data-episode-id="${escape(ep.id)}" data-audiences="${audAttr}" aria-pressed="${idx === 0 ? 'true' : 'false'}">
      <div class="demo-card-top">
        <span class="demo-ep">EP ${num}</span>
        <span class="demo-dept">${escape(ep.department)}</span>
      </div>
      <h3>${escape(ep.short_theme)}</h3>
      <p class="demo-card-persona">${escape(ep.persona)} · ${escape(ep.role)}</p>
      <p class="demo-card-note">“${escape(ep.office_note)}”</p>
    </button>`;
  }).join('\n');

  const content = `
<section class="demos-hero">
  <div class="hero-kicker"><span class="status-dot" aria-hidden="true"></span>GUIDED FEATURE PIPELINE · ${escape(catalog.ztd_version)}<span class="hero-edition">ZERO TRUST PAPER COMPANY × ZTD</span></div>
  <h1><span>Watch ztd</span> work at the office<span class="title-period">.</span></h1>
  <div class="hero-bottom">
    <p>Meet <strong>${escape(catalog.company.name)}</strong> — a light-hearted regional paper distributor adopting AI across Finance, Warehouse Ops, Support, Procurement, Dispatch, HR, and Compliance, backed by an uncompromising post-quantum zero-trust execution boundary. <span>Every clip is recorded automatically against real ztd code with signed ML-DSA-65 receipts.</span></p>
    <a class="text-link" href="#run-local">Run the Office Hub locally <span aria-hidden="true">↓</span><small>make paper-ui · make demos-record</small></a>
  </div>
</section>

<section class="demo-stage" aria-labelledby="demo-player-title">
  <div class="demo-toolbar">
    <div class="demo-filters" role="group" aria-label="Filter episodes by role">${filterButtons}</div>
    <div class="demo-nav-btns">
      <button type="button" id="demo-prev" aria-label="Previous episode">← Previous</button>
      <span id="demo-counter" class="demo-counter">01 / ${String(total).padStart(2, '0')}</span>
      <button type="button" id="demo-next" aria-label="Next episode">Next →</button>
    </div>
  </div>

  <div class="demo-theater">
    <div class="demo-video-col">
      <div class="demo-screen">
        <video id="demo-video" controls playsinline preload="metadata" poster="${escape(first.poster_url)}">
          <source id="demo-video-src" src="${escape(first.video_url)}" type="video/mp4">
        </video>
        <div id="demo-fallback" class="demo-fallback" hidden>
          <span class="demo-badge">RELEASE VIDEO PENDING UPLOAD</span>
          <h3 id="demo-fallback-title">${escape(first.theme)}</h3>
          <p>Record this exact episode locally with one command (isolated Gateway + Office Hub UI + VHS):</p>
          <pre><code id="demo-fallback-cmd">make demos-record ONLY="${escape(first.id)}"</code></pre>
        </div>
      </div>
      <div class="demo-proof-bar">
        <span id="demo-proof-status">Recorded against real <b>ztd ${escape(catalog.ztd_version)}</b> · FIPS 203 ML-KEM + FIPS 204 ML-DSA-65</span>
        <a id="demo-download-link" href="${escape(first.video_url)}">Direct MP4 ↗</a>
      </div>
    </div>

    <div class="demo-info-col">
      <div class="demo-info-kicker">
        <span id="demo-ep-badge" class="demo-badge">EPISODE 01 OF ${String(total).padStart(2, '0')}</span>
        <span id="demo-dept-badge" class="demo-dept">${escape(first.department)}</span>
      </div>
      <h2 id="demo-player-title">${escape(first.theme)}</h2>
      <p id="demo-tagline" class="demo-tagline">${escape(first.tagline)}</p>

      <div class="demo-office-card">
        <span class="demo-card-lbl">At the Office · <b id="demo-persona">${escape(first.persona)} (${escape(first.role)})</b></span>
        <p id="demo-office-note">“${escape(first.office_note)}”</p>
      </div>

      <div class="demo-diff-card">
        <span class="demo-card-lbl">Why ztd sets itself apart</span>
        <p id="demo-differentiator">${escape(first.differentiator)}</p>
      </div>

      <div class="demo-steps-card">
        <span class="demo-card-lbl">What happens in this recording</span>
        <ol id="demo-steps">${stepItems}</ol>
      </div>

      <div id="demo-docs" class="demo-docs">${docAnchors}</div>
    </div>
  </div>
</section>

<section class="demo-chapters" aria-labelledby="chapters-title">
  <div class="section-topline">
    <h2 id="chapters-title">All ${total} Guided Themes <span>Zero Trust Paper Co.</span></h2>
    <span>SELECT AN EPISODE TO WATCH</span>
  </div>
  <div class="demo-grid" id="demo-grid">
${cards}
  </div>
</section>

<section class="demo-local" id="run-local" aria-labelledby="local-title">
  <div class="section-topline">
    <h2 id="local-title">Try the Office Hub &amp; Automated Pipeline Yourself</h2>
    <span>REPRODUCIBLE ON EVERY RELEASE</span>
  </div>
  <div class="demo-local-grid">
    <div class="demo-local-card">
      <h3>1. Browse the super-simple Office Hub UI</h3>
      <p>Run the fictional paper company locally with zero Docker, zero cloud keys, and live SQLite state across all 9 business systems.</p>
      <div class="command">
        <pre><code>make paper-ui
# Open http://127.0.0.1:9100/ui/</code></pre>
      </div>
    </div>
    <div class="demo-local-card">
      <h3>2. Record all ${total} smooth videos automatically</h3>
      <p>Spins up an isolated ephemeral Gateway, records the Office Hub UI + smoothly paced VHS terminal sessions, verifies every audit chain, and emits a SHA-256 manifest.</p>
      <div class="command">
        <pre><code>make demos-record
# or one episode: make demos-record ONLY="priya-finance"</code></pre>
      </div>
    </div>
  </div>
  <p class="install-note">Source catalog: <a href="${REPOSITORY_URL}/blob/main/demos/vhs-scenarios.json" rel="noopener">demos/vhs-scenarios.json</a> · Pipeline orchestrator: <a href="${REPOSITORY_URL}/blob/main/scripts/demo-pipeline.py" rel="noopener">scripts/demo-pipeline.py</a> · <a href="${REPOSITORY_URL}/blob/main/docs/core/position_paper.md" rel="noopener">Position Paper</a></p>
</section>
`;

  return layout({
    title: 'Guided Demos — Zero Trust Paper Company',
    description: `${total} guided feature demos showing ztd post-quantum AI agent governance across Finance, Warehouse Ops, Support, Procurement, Dispatch, HR, and Compliance.`,
    path: DEMOS_PATH,
    section: 'demos',
    current: true,
    content,
    extraCss: '/demos.css',
    extraJs: '/demos.js'
  });
}

export async function prepareDemos(repositoryDirectory) {
  const [scenariosRaw, versionRaw] = await Promise.all([
    readFile(resolve(repositoryDirectory, 'demos/vhs-scenarios.json'), 'utf8'),
    readFile(resolve(repositoryDirectory, 'VERSION'), 'utf8')
  ]);
  const version = versionRaw.trim();
  const catalog = buildPublicCatalog(JSON.parse(scenariosRaw), version);
  return new Map([
    ['demos/index.html', renderDemosPage(catalog)],
    ['demos/catalog.json', `${JSON.stringify(catalog, null, 2)}\n`]
  ]);
}
