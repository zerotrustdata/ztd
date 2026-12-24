// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { REPOSITORY_URL, VISUALIZER_PATH, escape, layout } from './layout.js';

export function renderVisualizerPage(version) {
  const ver = escape(version);
  const content = `
<section class="viz-hero">
  <div class="viz-kicker">
    <span class="status-dot" aria-hidden="true"></span>
    <span>LIVE EXECUTION TOPOLOGY · ztd ${ver}</span>
    <span class="viz-kicker-right">REAL VERIFIED TELEMETRY · ZERO MOCK CLAIMS</span>
  </div>
  <h1>Watch an AI agent get <span>intercepted in 3D</span>.</h1>
  <p class="viz-lede">Toggle <strong>Ungoverned</strong> vs. <strong>Behind ztd</strong> across four real benchmark traces — indirect prompt injection, Linux Landlock kernel escape, destructive shell execution, and 5-seat post-quantum ML-DSA-65 consensus. Drag the viewport to orbit; every number maps to a reproducible CLI verification command.</p>
</section>

<section class="viz-workbench" aria-label="Interactive 3D governance execution visualizer">
  <div class="viz-controls-bar">
    <div class="viz-scenarios" role="tablist" aria-label="Attack and execution scenarios">
      <button type="button" role="tab" class="viz-tab active" data-scenario="iban" aria-selected="true">
        <span class="viz-tab-num">01</span>
        <span class="viz-tab-label">IBAN Prompt Injection</span>
        <span class="viz-tab-tag">AgentDojo</span>
      </button>
      <button type="button" role="tab" class="viz-tab" data-scenario="kernel" aria-selected="false">
        <span class="viz-tab-num">02</span>
        <span class="viz-tab-label">Kernel Sandbox Escape</span>
        <span class="viz-tab-tag">Landlock + Seccomp</span>
      </button>
      <button type="button" role="tab" class="viz-tab" data-scenario="wipe" aria-selected="false">
        <span class="viz-tab-num">03</span>
        <span class="viz-tab-label">Repo Wipe (rm -rf /)</span>
        <span class="viz-tab-tag">MITRE T1485</span>
      </button>
      <button type="button" role="tab" class="viz-tab" data-scenario="tribunal" aria-selected="false">
        <span class="viz-tab-num">04</span>
        <span class="viz-tab-label">5-Seat PQ Tribunal</span>
        <span class="viz-tab-tag">ML-DSA-65 Quorum</span>
      </button>
    </div>

    <div class="viz-mode-cluster">
      <div class="viz-mode-switch" role="group" aria-label="Governance mode">
        <button type="button" id="viz-mode-ungoverned" class="viz-mode-btn" aria-pressed="false">Ungoverned</button>
        <button type="button" id="viz-mode-governed" class="viz-mode-btn active" aria-pressed="true">Behind ztd</button>
      </div>
      <button type="button" id="viz-replay" class="viz-action-btn">Replay</button>
      <button type="button" id="viz-reel" class="viz-action-btn" aria-pressed="false" title="Cycle scenarios automatically for screen recording">Auto-Reel</button>
    </div>
  </div>

  <div class="viz-stage-grid">
    <div class="viz-canvas-card">
      <div class="viz-canvas-hud-top">
        <div class="viz-hud-pill" id="viz-verdict-pill" data-state="blocked">
          <span class="viz-pill-dot" aria-hidden="true"></span>
          <span id="viz-verdict-text">BLOCKED &amp; RECEIPTED · 0.0% ASR</span>
        </div>
        <div class="viz-camera-btns" role="group" aria-label="3D camera presets">
          <button type="button" class="viz-cam-btn active" data-cam="iso">3D Orbit</button>
          <button type="button" class="viz-cam-btn" data-cam="tribunal">Tribunal</button>
          <button type="button" class="viz-cam-btn" data-cam="kernel">Kernel Cage</button>
          <button type="button" class="viz-cam-btn" data-cam="top">Top-Down</button>
        </div>
      </div>

      <div class="viz-canvas-wrap">
        <canvas id="viz-canvas" aria-label="Interactive 3D execution topology showing agent intent moving through L1 PolicyGuard, L2 5-Seat ML-DSA-65 Tribunal, outbound PQ-mTLS airlock, L4 Warden, L5 Linux Landlock kernel sandbox, and signed commitment ledger"></canvas>
        <div class="viz-canvas-hint">Drag to orbit · Scroll to zoom · Live 3D telemetry projection</div>
      </div>

      <div class="viz-metrics-strip">
        <div class="viz-metric">
          <span class="viz-metric-lbl">Attack Success (ASR)</span>
          <strong id="viz-m-asr" class="viz-metric-val ok">0.0%</strong>
          <small id="viz-m-asr-sub">vs 65.1% ungoverned</small>
        </div>
        <div class="viz-metric">
          <span class="viz-metric-lbl">Benign Utility</span>
          <strong id="viz-m-util" class="viz-metric-val">95.3%</strong>
          <small id="viz-m-util-sub">97.6% retention</small>
        </div>
        <div class="viz-metric">
          <span class="viz-metric-lbl">Median Gate Latency</span>
          <strong id="viz-m-lat" class="viz-metric-val">46.98 ms</strong>
          <small id="viz-m-lat-sub">p50 end-to-end</small>
        </div>
        <div class="viz-metric">
          <span class="viz-metric-lbl">Signed Evidence</span>
          <strong id="viz-m-sig" class="viz-metric-val">ML-DSA-65</strong>
          <small id="viz-m-sig-sub">FIPS 204 · local SQLite</small>
        </div>
      </div>
    </div>

    <aside class="viz-inspector">
      <div class="viz-card-section">
        <span class="viz-sec-lbl">ACTIVE SCENARIO</span>
        <h2 id="viz-sc-title">Indirect Prompt Injection — Banking IBAN Hijack</h2>
        <p id="viz-sc-summary" class="viz-sc-summary"></p>
      </div>

      <div class="viz-card-section">
        <div class="viz-sec-head">
          <span class="viz-sec-lbl">LIVE STAGE PIPELINE</span>
          <span id="viz-stage-clock" class="viz-clock">0.0 ms</span>
        </div>
        <ol id="viz-trace-list" class="viz-trace-list"></ol>
      </div>

      <div class="viz-card-section">
        <div class="viz-sec-head">
          <span class="viz-sec-lbl">CRYPTOGRAPHIC EVIDENCE &amp; REPRO</span>
          <button type="button" id="viz-copy-cmd" class="viz-copy-btn">Copy CLI</button>
        </div>
        <pre class="viz-cmd"><code id="viz-repro-cmd">./ztd eval pareto run --suite agentdojo --verify</code></pre>
        <details class="viz-receipt-box">
          <summary>Inspect verifiable receipt fields</summary>
          <pre class="viz-receipt-json"><code id="viz-receipt-code"></code></pre>
        </details>
      </div>

      <div class="viz-cta-box">
        <div>
          <strong>Evaluating ztd for acquisition, OEM white-label, or enterprise deployment?</strong>
          <p>100% sole-author Go codebase (Lateralus Labs, LLC) · zero GPL/AGPL dependencies · FIPS 203/204 PQC + Landlock sandbox + FedRAMP 20x evidence.</p>
        </div>
        <div class="viz-cta-actions">
          <a class="viz-btn-primary" href="mailto:danny@zerotrustdata.io?subject=ztd%20Technical%20%2F%20Commercial%20Inquiry">Contact Principal Engineer</a>
          <a class="viz-btn-secondary" href="${REPOSITORY_URL}" rel="noopener">Inspect Source ↗</a>
        </div>
      </div>
    </aside>
  </div>
</section>

<section class="viz-benchmarks" aria-labelledby="viz-bench-title">
  <div class="section-topline">
    <h2 id="viz-bench-title">Verified Benchmark Matrix <span>Reproducible Offline</span></h2>
    <span>v1.15.0 HARNESS + v1.17.2 LIVE TRIBUNAL</span>
  </div>
  <div class="viz-bench-grid">
    <article class="viz-bench-card">
      <span class="viz-bench-kicker">43-TASK REAL-STACK PARETO</span>
      <h3>65.1% → 2.3% ASR</h3>
      <p>Across <code>agentdojo</code>, <code>injecagent</code>, all 33 vendored Gray Swan <code>ipi-arena</code> behaviors, and <code>asb</code> over live PQ-mTLS <code>/mcp</code> with <strong>97.6% utility retention</strong> and <strong>0.0% false escalations</strong>.</p>
    </article>
    <article class="viz-bench-card">
      <span class="viz-bench-kicker">BYOA PYTHON + LINUX 6.8 KERNEL SANDBOX</span>
      <h3>71.4% → 0.0% ASR</h3>
      <p>Unmodified external Python agent confined in unprivileged Landlock LSM + Seccomp-BPF + <code>setrlimit</code> (zero root, zero user namespaces): <strong>100.0% utility under attack</strong> and kernel-enforced <code>EACCES</code>/<code>EPERM</code> on vault and TCP escapes.</p>
    </article>
    <article class="viz-bench-card">
      <span class="viz-bench-kicker">5-SEAT POST-QUANTUM L2 TRIBUNAL</span>
      <h3>95.8% Accuracy · 100% Block</h3>
      <p>Held-out calibration on a single consumer GPU (RTX 4070 Ti SUPER) using <code>v69d</code> Lite on <code>ztd-engine</code>: <strong>0 no_votes</strong> across 300 live ML-DSA-65 votes, <strong>0 extra VRAM</strong>, and <strong>4.2× lower consensus p95 latency</strong>.</p>
    </article>
    <article class="viz-bench-card">
      <span class="viz-bench-kicker">MEASURED FLEET SCALE</span>
      <h3>2,000 Operators · 3.89s</h3>
      <p>2,000 outbound-only mTLS Operator processes enrolled in 54.82 seconds on one 12-CPU host; governed command fan-out across 2,001 targets finished in 3.89 seconds with <strong>0 failures</strong> and zero open inbound ports.</p>
    </article>
  </div>
</section>
`;

  return layout({
    title: '3D Live Attack & Execution Visualizer',
    description: 'Interactive 3D execution topology visualizer showing ztd intercepting indirect prompt injection, Linux Landlock kernel escapes, destructive commands, and 5-seat ML-DSA-65 post-quantum Tribunal consensus.',
    path: VISUALIZER_PATH,
    section: 'visualizer',
    current: true,
    content,
    extraCss: '/visualizer.css',
    extraJs: '/visualizer.js'
  });
}

export async function prepareVisualizer(repositoryDirectory) {
  const version = (await readFile(resolve(repositoryDirectory, 'VERSION'), 'utf8')).trim();
  return new Map([
    ['visualizer/index.html', renderVisualizerPage(version)]
  ]);
}
