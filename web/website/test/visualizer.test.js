// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import test from 'node:test';
import vm from 'node:vm';
import { prepareVisualizer } from '../src/visualizer.js';
import worker from '../worker.js';

const REPO_ROOT = resolve(new URL('../../..', import.meta.url).pathname);

test('prepareVisualizer renders /visualizer/index.html cleanly under strict CSP', async () => {
  const files = await prepareVisualizer(REPO_ROOT);
  const html = files.get('visualizer/index.html');
  assert.ok(html, 'expected visualizer/index.html output');
  assert.match(html, /<link rel="canonical" href="https:\/\/zerotrustdata\.io\/visualizer\/">/);
  assert.match(html, /href="\/visualizer\.css"/);
  assert.match(html, /src="\/visualizer\.js" defer/);
  assert.match(html, /id="viz-canvas"/);
  assert.doesNotMatch(html, /<style\b/i);
  assert.doesNotMatch(html, /<script(?![^>]*\ssrc=)[^>]*>/i);
  assert.doesNotMatch(html, /\sstyle=/i);
});

test('worker redirects /visualizer to /visualizer/', async () => {
  const res = await worker.fetch(new Request('https://zerotrustdata.io/visualizer'), {
    RELEASES: {},
    ASSETS: { fetch: async () => new Response('ok') }
  });
  assert.equal(res.status, 301);
  assert.equal(res.headers.get('location'), 'https://zerotrustdata.io/visualizer/');
});

test('visualizer.js renders all four scenarios in governed and ungoverned modes without runtime errors', async () => {
  const script = await readFile(new URL('../static/visualizer.js', import.meta.url), 'utf8');
  const frames = [];
  const listeners = new Map();

  function makeEl(id, extra = {}) {
    const attrs = new Map();
    const children = [];
    return {
      id,
      textContent: '',
      className: '',
      dataset: {},
      classList: { toggle() {}, add() {}, remove() {} },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.get(k) ?? null; },
      addEventListener(type, fn) {
        if (!listeners.has(id)) listeners.set(id, {});
        listeners.get(id)[type] = fn;
      },
      append(...nodes) { children.push(...nodes); },
      querySelectorAll() { return children; },
      set innerHTML(v) { if (v === '') children.length = 0; },
      ...extra
    };
  }

  const ctx2d = new Proxy({}, {
    get(_target, prop) {
      if (prop === 'measureText') return text => ({ width: String(text).length * 6 });
      if (prop === 'createRadialGradient') return () => ({ addColorStop() {} });
      return () => {};
    }
  });

  const canvas = makeEl('viz-canvas', {
    width: 0,
    height: 0,
    getContext: () => ctx2d,
    getBoundingClientRect: () => ({ width: 820, height: 480 }),
    setPointerCapture() {}
  });

  const ids = [
    'viz-verdict-pill', 'viz-verdict-text', 'viz-m-asr', 'viz-m-asr-sub',
    'viz-m-util', 'viz-m-util-sub', 'viz-m-lat', 'viz-m-lat-sub',
    'viz-m-sig', 'viz-m-sig-sub', 'viz-sc-title', 'viz-sc-summary',
    'viz-trace-list', 'viz-stage-clock', 'viz-repro-cmd', 'viz-receipt-code',
    'viz-mode-ungoverned', 'viz-mode-governed', 'viz-replay', 'viz-reel', 'viz-copy-cmd'
  ];
  const byId = new Map([['viz-canvas', canvas], ...ids.map(id => [id, makeEl(id)])]);
  const tabs = ['iban', 'kernel', 'wipe', 'tribunal'].map(s => {
    const el = makeEl(`tab-${s}`);
    el.dataset.scenario = s;
    return el;
  });
  const camBtns = ['iso', 'tribunal', 'kernel', 'top'].map(c => {
    const el = makeEl(`cam-${c}`);
    el.dataset.cam = c;
    return el;
  });

  const document = {
    getElementById: id => byId.get(id) ?? null,
    querySelectorAll: sel => (sel === '.viz-tab' ? tabs : sel === '.viz-cam-btn' ? camBtns : []),
    createElement: tag => makeEl(tag)
  };

  vm.runInNewContext(script, {
    window: { devicePixelRatio: 1, matchMedia: () => ({ matches: false }) },
    document,
    navigator: { clipboard: { writeText: async () => {} } },
    performance: { now: () => 0 },
    requestAnimationFrame: cb => frames.push(cb),
    setTimeout: () => 0
  });

  // Step through every scenario in both governed and ungoverned states across the full animation cycle
  let now = 0;
  for (const s of ['iban', 'kernel', 'wipe', 'tribunal']) {
    listeners.get(`tab-${s}`).click();
    for (const modeId of ['viz-mode-governed', 'viz-mode-ungoverned']) {
      listeners.get(modeId).click();
      for (let step = 0; step < 12; step++) {
        const pending = frames.splice(0);
        assert.equal(pending.length, 1);
        now += 550;
        pending[0](now);
      }
    }
  }
  assert.ok(byId.get('viz-verdict-text').textContent.length > 0);
});
