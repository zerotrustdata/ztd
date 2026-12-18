#!/usr/bin/env node
// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.
//
// Zero-dependency Node 22 headless Chromium CDP WebAuthn virtual-authenticator
// recorder for live ztd browser UI demos.
//
// Drives a REAL WebAuthn CTAP2 virtual authenticator against a REAL ztd Gateway:
//   1. Opens a same-origin /apps/<name>/ UI served by the Gateway.
//   2. Enrolls (or bootstraps) a WebAuthn passkey -> HttpOnly session + live SSE.
//   3. Runs a real governed CLI mutation under --posture ratify -> suspends for L3.
//   4. Approves the suspended transaction via real WebAuthn passkey assertion.
//   5. Verifies live SQLite state update and clicks Verify Audit Chain.
//   6. Writes crisp 1600x960 PNG beats + beats.json (no zoom effects).

import { spawn } from 'node:child_process';
import fs from 'node:fs';
import net from 'node:net';
import path from 'node:path';
import process from 'node:process';

function validateLoopbackUrl(raw) {
  let parsed;
  try {
    parsed = new URL(raw);
  } catch {
    throw new Error(`Invalid --url: ${raw}`);
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    throw new Error(`--url must use http or https: ${raw}`);
  }
  if (parsed.username || parsed.password) {
    throw new Error('--url must not embed credentials');
  }
  const host = parsed.hostname.toLowerCase();
  if (host !== 'localhost' && host !== '127.0.0.1' && host !== '::1' && host !== '[::1]') {
    throw new Error(`--url must target a loopback host, got ${host}`);
  }
  return parsed;
}

function parseArgs(argv) {
  const opts = {
    url: '',
    outDir: '',
    chromium: '',
    width: 1600,
    height: 960,
    triggerCmd: '',
    triggerArgv: null,
    triggerStdin: '',
    triggerCwd: process.cwd(),
    expectAfterText: 'SHIPPED',
    timeoutMs: 60000,
  };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    const next = () => {
      if (i + 1 >= argv.length) throw new Error(`Missing value for ${arg}`);
      return argv[++i];
    };
    if (arg === '--url') opts.url = next();
    else if (arg === '--out-dir') opts.outDir = next();
    else if (arg === '--chromium') opts.chromium = next();
    else if (arg === '--width') opts.width = Number(next());
    else if (arg === '--height') opts.height = Number(next());
    else if (arg === '--trigger-cmd') opts.triggerCmd = next();
    else if (arg === '--trigger-argv') {
      const parsed = JSON.parse(next());
      if (!Array.isArray(parsed) || parsed.length === 0 || parsed.some((x) => typeof x !== 'string')) {
        throw new Error('--trigger-argv must be a non-empty JSON string array');
      }
      opts.triggerArgv = parsed;
    }
    else if (arg === '--trigger-stdin') opts.triggerStdin = next();
    else if (arg === '--trigger-cwd') opts.triggerCwd = next();
    else if (arg === '--expect-after-text') opts.expectAfterText = next();
    else if (arg === '--timeout-ms') opts.timeoutMs = Number(next());
    else throw new Error(`Unknown flag: ${arg}`);
  }
  if (!opts.url) throw new Error('--url is required');
  if (!opts.outDir) throw new Error('--out-dir is required');
  validateLoopbackUrl(opts.url);
  if (!Number.isInteger(opts.width) || opts.width < 320 || opts.width > 3840) {
    throw new Error(`Invalid --width: ${opts.width}`);
  }
  if (!Number.isInteger(opts.height) || opts.height < 240 || opts.height > 2160) {
    throw new Error(`Invalid --height: ${opts.height}`);
  }
  if (!Number.isFinite(opts.timeoutMs) || opts.timeoutMs < 1000 || opts.timeoutMs > 600000) {
    throw new Error(`Invalid --timeout-ms: ${opts.timeoutMs}`);
  }
  return opts;
}

function redactUrlForArtifact(raw) {
  const u = new URL(raw);
  u.searchParams.delete('enroll_token');
  u.hash = '';
  return u.toString();
}

function findChromium(explicit) {
  if (explicit && fs.existsSync(explicit)) return explicit;
  const candidates = [
    '/snap/bin/chromium',
    '/usr/bin/chromium',
    '/usr/bin/chromium-browser',
    '/usr/bin/google-chrome',
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  ];
  for (const c of candidates) {
    if (fs.existsSync(c)) return c;
  }
  throw new Error('Chromium executable not found; pass --chromium <path>');
}

function getFreePort() {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.unref();
    srv.on('error', reject);
    srv.listen(0, '127.0.0.1', () => {
      const addr = srv.address();
      const port = typeof addr === 'object' && addr ? addr.port : 0;
      srv.close(() => resolve(port));
    });
  });
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

async function waitForPageTarget(cdpPort, deadlineMs) {
  const endpoint = `http://127.0.0.1:${cdpPort}/json/list`;
  while (Date.now() < deadlineMs) {
    try {
      const res = await fetch(endpoint);
      if (res.ok) {
        const targets = await res.json();
        const page = targets.find((t) => t.type === 'page' && t.webSocketDebuggerUrl);
        if (page) return page.webSocketDebuggerUrl;
      }
    } catch {
      // Chromium still starting.
    }
    await sleep(150);
  }
  throw new Error(`Timed out waiting for Chromium CDP target on port ${cdpPort}`);
}

class CDPClient {
  constructor(ws, commandTimeoutMs = 30000) {
    this.ws = ws;
    this.commandTimeoutMs = commandTimeoutMs;
    this.nextId = 1;
    this.pending = new Map();
    const failAll = (reason) => {
      for (const [, entry] of this.pending) {
        clearTimeout(entry.timer);
        entry.reject(new Error(reason));
      }
      this.pending.clear();
    };
    ws.addEventListener('close', () => failAll('CDP WebSocket closed unexpectedly'));
    ws.addEventListener('error', (err) => failAll(`CDP WebSocket error: ${err.message || err}`));
    ws.addEventListener('message', (ev) => {
      const msg = JSON.parse(String(ev.data));
      if (msg.id && this.pending.has(msg.id)) {
        const { resolve, reject, timer } = this.pending.get(msg.id);
        clearTimeout(timer);
        this.pending.delete(msg.id);
        if (msg.error) reject(new Error(`${msg.error.message || 'CDP error'} (${msg.error.code ?? ''})`));
        else resolve(msg.result);
      }
    });
  }

  static async connect(wsUrl, commandTimeoutMs = 30000) {
    return new Promise((resolve, reject) => {
      const ws = new WebSocket(wsUrl);
      const onOpen = () => {
        ws.removeEventListener('error', onError);
        resolve(new CDPClient(ws, commandTimeoutMs));
      };
      const onError = (err) => {
        ws.removeEventListener('open', onOpen);
        reject(new Error(`CDP WebSocket error: ${err.message || err}`));
      };
      ws.addEventListener('open', onOpen, { once: true });
      ws.addEventListener('error', onError, { once: true });
    });
  }

  send(method, params = {}) {
    const id = this.nextId++;
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        if (this.pending.delete(id)) {
          reject(new Error(`CDP command timed out after ${this.commandTimeoutMs}ms: ${method}`));
        }
      }, this.commandTimeoutMs);
      this.pending.set(id, { resolve, reject, timer });
      try {
        this.ws.send(JSON.stringify({ id, method, params }));
      } catch (err) {
        clearTimeout(timer);
        this.pending.delete(id);
        reject(err);
      }
    });
  }

  async evalJS(expression) {
    const res = await this.send('Runtime.evaluate', {
      expression,
      awaitPromise: true,
      returnByValue: true,
    });
    if (res.exceptionDetails) {
      const desc = res.exceptionDetails.exception?.description || res.exceptionDetails.text || 'JS exception';
      throw new Error(`Page JS error: ${desc}`);
    }
    return res.result?.value;
  }

  async waitFor(expression, label, timeoutMs = 20000) {
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      const ok = await this.evalJS(expression);
      if (ok) return ok;
      await sleep(200);
    }
    const diag = await this.evalJS(`JSON.stringify({
      banner: document.getElementById('banner')?.textContent || '',
      posture: document.getElementById('posture-pill')?.textContent || '',
      sse: document.getElementById('sse-pill')?.textContent || '',
      authBtn: document.getElementById('auth-action-btn')?.textContent || '',
      user: document.getElementById('user-pill')?.textContent || '',
      approvals: document.querySelectorAll('.approval-item').length,
      paper: document.getElementById('paper-status')?.textContent || '',
    })`);
    throw new Error(`Timed out waiting for ${label}. Page state: ${diag}`);
  }

  async screenshot(filePath) {
    const res = await this.send('Page.captureScreenshot', { format: 'png' });
    fs.writeFileSync(filePath, Buffer.from(res.data, 'base64'));
  }

  close() {
    try {
      this.ws.close();
    } catch {
      // ignore
    }
  }
}

async function main() {
  const opts = parseArgs(process.argv.slice(2));
  const chromiumBin = findChromium(opts.chromium);
  fs.mkdirSync(opts.outDir, { recursive: true });

  // Keep Chromium profile inside outDir (within $HOME) so snap Chromium confinement succeeds.
  const profileDir = path.join(opts.outDir, 'chrome-profile');
  fs.rmSync(profileDir, { recursive: true, force: true });
  fs.mkdirSync(profileDir, { recursive: true });

  const cdpPort = await getFreePort();
  const chromeLogPath = path.join(opts.outDir, 'chromium.log');
  const chromeLogFd = fs.openSync(chromeLogPath, 'w');

  const chrome = spawn(
    chromiumBin,
    [
      '--headless=new',
      '--no-sandbox',
      '--disable-gpu',
      '--disable-dev-shm-usage',
      '--ignore-certificate-errors',
      '--hide-scrollbars',
      `--window-size=${opts.width},${opts.height}`,
      `--remote-debugging-port=${cdpPort}`,
      `--user-data-dir=${profileDir}`,
      'about:blank',
    ],
    {
      stdio: ['ignore', chromeLogFd, chromeLogFd],
    },
  );

  chrome.on('error', (err) => {
    console.error(`[demo-browser] chromium spawn error: ${err.message}`);
  });

  let cdp = null;
  let triggerProc = null;
  let triggerStdinFd = null;
  const beats = [];

  const captureBeat = async (name, duration, label) => {
    const filePath = path.join(opts.outDir, name);
    await cdp.screenshot(filePath);
    beats.push({ path: filePath, duration, label });
    console.error(`[demo-browser] captured ${name} (${duration}s): ${label}`);
  };

  try {
    const wsUrl = await waitForPageTarget(cdpPort, Date.now() + Math.min(20000, opts.timeoutMs));
    cdp = await CDPClient.connect(wsUrl, opts.timeoutMs);

    await cdp.send('Page.enable');
    await cdp.send('Runtime.enable');
    await cdp.send('Emulation.setDeviceMetricsOverride', {
      width: opts.width,
      height: opts.height,
      deviceScaleFactor: 1,
      mobile: false,
    });
    await cdp.send('WebAuthn.enable');
    await cdp.send('WebAuthn.addVirtualAuthenticator', {
      options: {
        protocol: 'ctap2',
        transport: 'internal',
        hasResidentKey: true,
        hasUserVerification: true,
        isUserVerified: true,
        automaticPresenceSimulation: true,
      },
    });

    // Inject any out-of-band enroll token in the URL fragment so it never
    // traverses HTTP query logs, process argv, or beats.json.
    const enrollToken = (process.env.ZTD_DEMO_ENROLL_TOKEN || '').trim();
    const navUrl = new URL(opts.url);
    if (enrollToken) {
      navUrl.hash = `enroll_token=${encodeURIComponent(enrollToken)}`;
    }
    await cdp.send('Page.navigate', { url: navUrl.toString() });
    await cdp.waitFor(
      `document.readyState === 'complete' && document.getElementById('paper-status')?.textContent.includes('LIVE') && !document.getElementById('auth-action-btn')?.textContent.includes('Connecting')`,
      'initial UI load',
      Math.min(20000, opts.timeoutMs),
    );
    await sleep(400);
    await captureBeat('01-before-auth.png', 3.0, 'Same-origin /apps/paper-co/ loaded before passkey auth');

    // Trigger WebAuthn passkey enrollment or bootstrap ceremony.
    const isEnrollMode = await cdp.evalJS(
      `document.getElementById('auth-action-btn')?.textContent.includes('Enroll')`,
    );
    await cdp.evalJS(`document.getElementById('auth-action-btn').click()`);
    if (!isEnrollMode) {
      await cdp.waitFor(`document.getElementById('auth-dialog')?.open === true`, 'passkey dialog open', 5000);
      await cdp.evalJS(`document.getElementById('auth-submit-btn').click()`);
    }

    await cdp.waitFor(
      `!document.getElementById('user-pill')?.classList.contains('hidden') && document.getElementById('sse-pill')?.textContent.includes('LIVE')`,
      'WebAuthn passkey sign-in + live SSE',
      Math.min(20000, opts.timeoutMs),
    );
    await sleep(500);
    await captureBeat('02-passkey-signed-in.png', 3.0, 'Authenticated via WebAuthn passkey with live SSE stream');

    // Optional: trigger a real governed CLI action under --posture ratify and ratify it via passkey!
    if (opts.triggerArgv || opts.triggerCmd) {
      let triggerStdout = '';
      let triggerStderr = '';
      let triggerExitCode = null;
      const triggerEnv = { ...process.env };
      delete triggerEnv.ZTD_DEMO_ENROLL_TOKEN;
      if (opts.triggerStdin) {
        triggerStdinFd = fs.openSync(opts.triggerStdin, 'r');
      }
      const triggerDone = new Promise((resolve, reject) => {
        if (opts.triggerArgv) {
          triggerProc = spawn(opts.triggerArgv[0], opts.triggerArgv.slice(1), {
            cwd: opts.triggerCwd,
            env: triggerEnv,
            stdio: [triggerStdinFd ?? 'ignore', 'pipe', 'pipe'],
          });
        } else {
          triggerProc = spawn('bash', ['-c', opts.triggerCmd], {
            cwd: opts.triggerCwd,
            env: triggerEnv,
            stdio: ['ignore', 'pipe', 'pipe'],
          });
        }
        triggerProc.on('error', reject);
        triggerProc.stdout.on('data', (d) => {
          const s = d.toString();
          triggerStdout += s;
          console.error(`[demo-browser:trigger] ${s.trimEnd()}`);
        });
        triggerProc.stderr.on('data', (d) => {
          const s = d.toString();
          triggerStderr += s;
          console.error(`[demo-browser:trigger:err] ${s.trimEnd()}`);
        });
        triggerProc.on('close', (code) => {
          triggerExitCode = code;
          resolve(code);
        });
      });

      await cdp.waitFor(
        `document.querySelectorAll('.approval-item button[data-action="approve"]').length > 0`,
        'pending L3 Notary approval card via SSE',
        Math.min(25000, opts.timeoutMs),
      );
      await sleep(500);
      await captureBeat('03-pending-l3-approval.png', 3.8, 'L3 Notary approval suspended and pushed live over SSE');

      await cdp.evalJS(`document.querySelector('.approval-item button[data-action="approve"]').click()`);
      await cdp.waitFor(
        `document.querySelectorAll('.approval-item').length === 0 && document.body.innerText.includes(${JSON.stringify(opts.expectAfterText)})`,
        `L3 passkey approval execution + live UI update (${opts.expectAfterText})`,
        Math.min(25000, opts.timeoutMs),
      );
      await Promise.race([triggerDone, sleep(5000)]);
      if (triggerExitCode !== null && triggerExitCode !== 0) {
        throw new Error(`Trigger command exited ${triggerExitCode}: ${triggerStderr || triggerStdout}`);
      }
      await sleep(500);
      await captureBeat('04-approved-and-shipped.png', 3.8, 'WebAuthn passkey approved, Operator executed, live SQLite updated');
    }

    // Verify cryptographic audit chain right in the browser UI.
    await cdp.evalJS(`document.getElementById('verify-audit-btn').click()`);
    await cdp.waitFor(
      `document.getElementById('audit-result')?.classList.contains('ok')`,
      'cryptographic audit chain verification',
      Math.min(15000, opts.timeoutMs),
    );
    await sleep(400);
    await captureBeat('05-audit-chain-verified.png', 3.6, 'Audit chain verified intact directly in the UI');

    const manifest = {
      url: redactUrlForArtifact(opts.url),
      width: opts.width,
      height: opts.height,
      beats,
    };
    const manifestPath = path.join(opts.outDir, 'beats.json');
    fs.writeFileSync(manifestPath, JSON.stringify(manifest, null, 2));
    process.stdout.write(`${JSON.stringify(manifest)}\n`);
  } finally {
    if (cdp) cdp.close();
    if (triggerProc && triggerProc.exitCode === null) {
      try {
        triggerProc.kill('SIGTERM');
      } catch {
        // ignore
      }
      await new Promise((resolve) => {
        if (triggerProc.exitCode !== null) return resolve();
        const timer = setTimeout(() => {
          try {
            triggerProc.kill('SIGKILL');
          } catch {
            // ignore
          }
          resolve();
        }, 2000);
        triggerProc.once('close', () => {
          clearTimeout(timer);
          resolve();
        });
      });
    }
    if (triggerStdinFd !== null) {
      try {
        fs.closeSync(triggerStdinFd);
      } catch {
        // ignore
      }
    }
    try {
      chrome.kill('SIGTERM');
    } catch {
      // ignore
    }
    await new Promise((resolve) => {
      if (chrome.exitCode !== null) return resolve();
      const timer = setTimeout(() => {
        try {
          chrome.kill('SIGKILL');
        } catch {
          // ignore
        }
        resolve();
      }, 2500);
      chrome.once('close', () => {
        clearTimeout(timer);
        resolve();
      });
    });
    try {
      fs.closeSync(chromeLogFd);
    } catch {
      // ignore
    }
    try {
      fs.rmSync(profileDir, { recursive: true, force: true });
    } catch {
      // ignore cleanup race
    }
  }
}

main().catch((err) => {
  console.error(`[demo-browser] FATAL: ${err.stack || err.message}`);
  process.exit(1);
});
