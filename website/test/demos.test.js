// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import assert from 'node:assert/strict';
import { fileURLToPath } from 'node:url';
import test from 'node:test';
import { prepareDemos, validateDemoCatalog } from '../src/demos.js';

const REPOSITORY = fileURLToPath(new URL('../..', import.meta.url));

test('prepareDemos builds /demos/index.html and /demos/catalog.json for all 8 guided themes under strict CSP', async () => {
  const outputs = await prepareDemos(REPOSITORY);
  assert.ok(outputs.has('demos/index.html'));
  assert.ok(outputs.has('demos/catalog.json'));

  const html = outputs.get('demos/index.html');
  const catalog = JSON.parse(outputs.get('demos/catalog.json'));

  assert.equal(catalog.episodes.length, 8);
  assert.equal(catalog.company.name, 'Zero Trust Paper Company');
  assert.match(html, /<link rel="canonical" href="https:\/\/zerotrustdata\.io\/demos\/">/);
  assert.match(html, /<link rel="stylesheet" href="\/demos\.css">/);
  assert.match(html, /<script src="\/demos\.js" defer><\/script>/);
  assert.doesNotMatch(html, /g8e|<script(?! src=)|<[^>]*\sstyle=|<[^>]*\son[a-z]+=/i);

  for (const ep of catalog.episodes) {
    assert.match(html, new RegExp(`data-episode-id="${ep.id}"`));
    assert.equal(ep.video_url, `/demos/media/${ep.id}.mp4`);
    assert.equal(ep.poster_url, `/demos/media/${ep.id}-poster.png`);
  }
});

test('validateDemoCatalog rejects duplicate ids, invalid slugs, and non-HTTPS doc links', () => {
  assert.throws(() => validateDemoCatalog({ scenarios: [] }));
  assert.throws(() => validateDemoCatalog({ scenarios: [{ id: '../evil' }] }));
  assert.throws(() => validateDemoCatalog({ scenarios: [{ id: 'ok-1' }, { id: 'ok-1' }] }));
  assert.throws(() => validateDemoCatalog({
    scenarios: [{ id: 'ok-1', doc_links: [{ label: 'bad', href: 'javascript:alert(1)' }] }]
  }));
});
