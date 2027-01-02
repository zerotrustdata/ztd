// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { cp, mkdir, readFile, rm, writeFile } from 'node:fs/promises';
import { dirname, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { prepareDemos } from './demos.js';
import { prepareJournal } from './journal.js';
import { validatePaymentLinks } from './payments.js';
import { prepareReleaseNotes } from './release-notes.js';
import { prepareTerms } from './terms.js';
import { prepareVisualizer } from './visualizer.js';

const SOURCE_DIRECTORY = dirname(fileURLToPath(import.meta.url));
const WEBSITE_DIRECTORY = resolve(SOURCE_DIRECTORY, '..');
const REPOSITORY_DIRECTORY = resolve(WEBSITE_DIRECTORY, '..', '..');
const OUTPUT_DIRECTORY = resolve(WEBSITE_DIRECTORY, 'dist');
const STATIC_DIRECTORY = resolve(WEBSITE_DIRECTORY, 'static');
const README_PATH = resolve(REPOSITORY_DIRECTORY, 'README.md');
const HOMEPAGE_PATH = resolve(SOURCE_DIRECTORY, 'index.html');
// Homepage behavior is its own source file so a markup redesign cannot silently replace it.
const SCRIPT_PATH = resolve(SOURCE_DIRECTORY, 'site.js');
const STYLE_ELEMENT = /<style>([\s\S]*?)<\/style>/;
const LEGACY_BRAND = /g8e/i;

export function prepareHomepage(source, script) {
  const style = source.match(STYLE_ELEMENT);
  if (!style) throw new Error('homepage must contain one inline style');

  return {
    html: source.replace(STYLE_ELEMENT, '<link rel="stylesheet" href="/styles.css">'),
    styles: `${style[1].trim()}\n`,
    script: `${script.trim()}\n`
  };
}

export function validateHomepage({ html, styles, script }) {
  const output = `${html}\n${styles}\n${script}`;
  if (
    LEGACY_BRAND.test(output) ||
    !html.includes('<link rel="canonical" href="https://zerotrustdata.io/">') ||
    !html.includes('https://github.com/zerotrustdata/ztd') ||
    !html.includes('class="wordmark"') ||
    !html.includes('id="pipeline"') ||
    !html.includes('id="start"') ||
    !html.includes('href="/styles.css"') ||
    !html.includes('src="/site.js"') ||
    /<style\b/i.test(html) ||
    /<script(?![^>]*\ssrc=)[^>]*>/i.test(html) ||
    /\sstyle=/i.test(html)
  ) throw new Error('generated website validation failed');
}

async function build() {
  const [source, script, readme] = await Promise.all([
    readFile(HOMEPAGE_PATH, 'utf8'),
    readFile(SCRIPT_PATH, 'utf8'),
    readFile(README_PATH, 'utf8')
  ]);
  const homepage = prepareHomepage(source, script);
  validateHomepage(homepage);
  validatePaymentLinks(homepage.html);
  const [demos, journal, releaseNotes, terms, visualizer] = await Promise.all([
    prepareDemos(REPOSITORY_DIRECTORY),
    prepareJournal(),
    prepareReleaseNotes(REPOSITORY_DIRECTORY),
    prepareTerms(),
    prepareVisualizer(REPOSITORY_DIRECTORY)
  ]);
  if (process.argv.includes('--check')) return;

  await rm(OUTPUT_DIRECTORY, { recursive: true, force: true });
  await mkdir(OUTPUT_DIRECTORY, { recursive: true });
  await cp(STATIC_DIRECTORY, OUTPUT_DIRECTORY, { recursive: true });
  for (const [path, content] of [...demos, ...journal, ...releaseNotes, ...terms, ...visualizer]) {
    const target = resolve(OUTPUT_DIRECTORY, path);
    await mkdir(dirname(target), { recursive: true });
    await writeFile(target, content);
  }
  await Promise.all([
    writeFile(resolve(OUTPUT_DIRECTORY, 'index.html'), homepage.html),
    writeFile(resolve(OUTPUT_DIRECTORY, 'styles.css'), homepage.styles),
    writeFile(resolve(OUTPUT_DIRECTORY, 'site.js'), homepage.script),
    writeFile(resolve(OUTPUT_DIRECTORY, 'llms-full.txt'), readme),
    writeFile(resolve(OUTPUT_DIRECTORY, 'llms.txt'), '# ztd: a post-quantum cryptographic events protocol and zero-trust execution control plane for AI agents\n\n- Canonical overview: https://zerotrustdata.io/llms-full.txt\n- Research Paper (PDF & Zenodo DOI): https://zerotrustdata.io/papers/zero-tax-cryptographic-governance-2026.pdf · https://doi.org/10.5281/zenodo.25817871\n- Platform & 3D Visualizer: https://zerotrustdata.io/ · https://zerotrustdata.io/visualizer/\n- Governed Scaling Index (GSI) & Apache 2.0 Datasets: https://opendevops.ai/ · https://opendevops.ai/datasets\n- Source repository: https://github.com/zerotrustdata/ztd\n')
  ]);
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  build().catch(error => {
    process.stderr.write(`${error.message}\n`);
    process.exitCode = 1;
  });
}
