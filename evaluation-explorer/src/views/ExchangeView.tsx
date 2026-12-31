// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { useCallback, useEffect, useMemo, useState, type FormEvent } from 'react';
import { PageHero, PanelSection } from '../components/evidence';

export interface ExchangePending {
  request_id: string;
  hostname: string;
  capabilities: string[];
  system_fingerprint?: string;
  expires_at: string;
  approve_command: string;
}

export interface ExchangeHardware {
  os: string;
  arch: string;
  cpu_count: number;
  memory_mb: number;
  cpu_percent: number;
  memory_used_mb: number;
}

export interface ExchangeOperator {
  operator_id: string;
  operator_session_id: string;
  hostname: string;
  external_binding_id?: string;
  status: string;
  capabilities: string[];
  engine?: string;
  compute?: string;
  last_heartbeat_at?: string;
  hardware: ExchangeHardware;
}

export interface ExchangeListing {
  id: string;
  name: string;
  model: string;
  capabilities: string[];
  engine: string;
  models_dir: string;
  operator_id?: string;
  created_at: string;
  updated_at: string;
  state: 'online' | 'pending_approval' | 'waiting' | 'stale' | 'offline' | 'stopped' | string;
  pending?: ExchangePending;
  operator?: ExchangeOperator;
}

interface ListingsPayload {
  gateway_endpoint: string;
  passcode_required: boolean;
  synced_at?: string;
  listings: ExchangeListing[];
}

interface LinkKeyCommandPayload {
  listing: ExchangeListing;
  key_id: string;
  link_key: string;
  endpoint: string;
  expires_at: string;
  ttl_seconds: number;
  root_ca_fingerprint: string;
  command: string;
}

interface ChatReceipt {
  transaction_id: string;
  operator_id: string;
  operator_session_id: string;
  output_hash: string;
  verified: boolean;
}

interface ChatPayload {
  listing_id: string;
  model: string;
  content: string;
  finish_reason: string;
  usage: {
    prompt_tokens: number;
    completion_tokens: number;
    total_tokens: number;
  };
  latency_ms: number;
  receipt: ChatReceipt;
}

interface PlaygroundTurn {
  id: string;
  role: 'user' | 'assistant';
  content: string;
  model?: string;
  latencyMs?: number;
  totalTokens?: number;
  receipt?: ChatReceipt;
}

type ExchangeTab = 'market' | 'connect';

const CAPABILITY_PRESETS: { label: string; value: string; caps: string[] }[] = [
  { label: 'Inference only', value: 'inference', caps: ['inference'] },
  { label: 'Inference + Provenance', value: 'inference,provenance', caps: ['inference', 'provenance'] },
  { label: 'Inference + Provenance + Observer', value: 'inference,provenance,observer', caps: ['inference', 'provenance', 'observer'] },
];

const ENGINE_OPTIONS: { label: string; value: 'ztd-engine' | 'ollama' | 'llamacpp'; note: string }[] = [
  { label: 'ZTD Engine (built-in GGUF)', value: 'ztd-engine', note: 'Single binary, zero external daemon' },
  { label: 'Ollama (local daemon)', value: 'ollama', note: 'Uses local http://127.0.0.1:11434' },
  { label: 'llama.cpp (managed llama-server)', value: 'llamacpp', note: 'Supervises loopback llama-server' },
];

function stateLabel(state: string): string {
  switch (state) {
    case 'online':
      return 'Online & Verified';
    case 'pending_approval':
      return 'Pending Owner Approval';
    case 'waiting':
      return 'Waiting for Operator';
    case 'stale':
      return 'Stale';
    case 'offline':
      return 'Offline';
    case 'stopped':
      return 'Stopped';
    default:
      return state;
  }
}

function stateToneClass(state: string): string {
  switch (state) {
    case 'online':
      return 'is-ok';
    case 'pending_approval':
    case 'stale':
      return 'is-warn';
    case 'stopped':
    case 'offline':
      return 'is-critical';
    default:
      return 'is-neutral';
  }
}

function formatMemGB(mb: number): string {
  if (!Number.isFinite(mb) || mb <= 0) return '—';
  return `${(mb / 1024).toFixed(1)} GiB`;
}

function formatCountdown(expiresAt: string, nowMs: number): string {
  const diffSec = Math.floor((Date.parse(expiresAt) - nowMs) / 1000);
  if (!Number.isFinite(diffSec) || diffSec <= 0) return 'Expired';
  const mins = Math.floor(diffSec / 60);
  const secs = diffSec % 60;
  return `${mins}:${secs.toString().padStart(2, '0')}`;
}

async function readErrorMessage(res: Response): Promise<string> {
  try {
    const data = (await res.json()) as { error?: string };
    if (data && typeof data.error === 'string' && data.error.trim()) {
      return data.error;
    }
  } catch {
    // ignore non-JSON error body
  }
  return `Request failed (HTTP ${res.status})`;
}

export function ExchangeView() {
  const [tab, setTab] = useState<ExchangeTab>('market');
  const [listings, setListings] = useState<ExchangeListing[]>([]);
  const [gatewayEndpoint, setGatewayEndpoint] = useState('enroll.opendevops.ai');
  const [passcodeRequired, setPasscodeRequired] = useState(false);
  const [syncedAt, setSyncedAt] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);

  // Playground state
  const [selectedListingId, setSelectedListingId] = useState<string | null>(null);
  const [prompt, setPrompt] = useState('');
  const [sending, setSending] = useState(false);
  const [chatError, setChatError] = useState<string | null>(null);
  const [turnsByListing, setTurnsByListing] = useState<Record<string, PlaygroundTurn[]>>({});

  // Connect form state
  const [name, setName] = useState('');
  const [model, setModel] = useState('SmolLM2-135M-Instruct-Q4_K_M');
  const [engine, setEngine] = useState<'ztd-engine' | 'ollama' | 'llamacpp'>('ztd-engine');
  const [modelsDir, setModelsDir] = useState('~/models');
  const [capPreset, setCapPreset] = useState('inference');
  const [passcode, setPasscode] = useState('');
  const [minting, setMinting] = useState(false);
  const [mintError, setMintError] = useState<string | null>(null);
  const [activeConnect, setActiveConnect] = useState<LinkKeyCommandPayload | null>(null);
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const [nowMs, setNowMs] = useState(() => Date.now());

  const fetchListings = useCallback(async (signal?: AbortSignal) => {
    try {
      const res = await fetch('/api/exchange/listings', {
        signal,
        headers: { Accept: 'application/json' },
      });
      if (!res.ok) {
        throw new Error(await readErrorMessage(res));
      }
      const data = (await res.json()) as ListingsPayload;
      setListings(Array.isArray(data.listings) ? data.listings : []);
      if (data.gateway_endpoint) setGatewayEndpoint(data.gateway_endpoint);
      setPasscodeRequired(Boolean(data.passcode_required));
      setSyncedAt(data.synced_at ?? null);
      setLoadError(null);
    } catch (err) {
      if ((err as Error).name === 'AbortError') return;
      setLoadError(err instanceof Error ? err.message : 'Unable to reach Exchange API');
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void fetchListings(controller.signal);
    const interval = window.setInterval(() => {
      void fetchListings();
    }, 5000);
    return () => {
      controller.abort();
      window.clearInterval(interval);
    };
  }, [fetchListings]);

  // Poll the active connecting listing faster (every 3s) + update 1s countdown clock.
  const activeConnectListingId = activeConnect?.listing.id ?? null;
  useEffect(() => {
    if (!activeConnectListingId) return;
    const clock = window.setInterval(() => setNowMs(Date.now()), 1000);
    const poll = window.setInterval(async () => {
      try {
        const res = await fetch(`/api/exchange/listings/${encodeURIComponent(activeConnectListingId)}`, {
          headers: { Accept: 'application/json' },
        });
        if (!res.ok) return;
        const updated = (await res.json()) as ExchangeListing;
        setActiveConnect((prev) => (prev && prev.listing.id === updated.id ? { ...prev, listing: updated } : prev));
        setListings((prev) => prev.map((item) => (item.id === updated.id ? updated : item)));
      } catch {
        // transient poll error ignored; next tick retries
      }
    }, 3000);
    return () => {
      window.clearInterval(clock);
      window.clearInterval(poll);
    };
  }, [activeConnectListingId]);

  const onlineListings = useMemo(() => listings.filter((l) => l.state === 'online'), [listings]);

  const selectedListing = useMemo(
    () => listings.find((l) => l.id === selectedListingId) ?? onlineListings[0] ?? null,
    [listings, onlineListings, selectedListingId],
  );

  const handleCopy = useCallback(async (key: string, text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedId(key);
      window.setTimeout(() => setCopiedId((prev) => (prev === key ? null : prev)), 1800);
    } catch {
      // Clipboard API unavailable in non-secure context; ignore silently.
    }
  }, []);

  const handleCreateListing = useCallback(
    async (event: FormEvent) => {
      event.preventDefault();
      setMintError(null);
      setMinting(true);
      try {
        const preset = CAPABILITY_PRESETS.find((p) => p.value === capPreset);
        const res = await fetch('/api/exchange/listings', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
          body: JSON.stringify({
            name: name.trim(),
            model: model.trim(),
            capabilities: preset ? preset.caps : ['inference'],
            engine,
            models_dir: engine === 'ollama' ? '' : modelsDir.trim() || '~/models',
            ...(passcode.trim() ? { passcode: passcode.trim() } : {}),
          }),
        });
        if (!res.ok) {
          throw new Error(await readErrorMessage(res));
        }
        const payload = (await res.json()) as LinkKeyCommandPayload;
        setActiveConnect(payload);
        setNowMs(Date.now());
        setListings((prev) => [payload.listing, ...prev.filter((item) => item.id !== payload.listing.id)]);
      } catch (err) {
        setMintError(err instanceof Error ? err.message : 'Failed to generate connect command');
      } finally {
        setMinting(false);
      }
    },
    [capPreset, engine, model, modelsDir, name, passcode],
  );

  const handleRegenerateKey = useCallback(async () => {
    if (!activeConnect) return;
    setMintError(null);
    setMinting(true);
    try {
      const res = await fetch(`/api/exchange/listings/${encodeURIComponent(activeConnect.listing.id)}/link-key`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
        body: JSON.stringify(passcode.trim() ? { passcode: passcode.trim() } : {}),
      });
      if (!res.ok) {
        throw new Error(await readErrorMessage(res));
      }
      const payload = (await res.json()) as LinkKeyCommandPayload;
      setActiveConnect(payload);
      setNowMs(Date.now());
    } catch (err) {
      setMintError(err instanceof Error ? err.message : 'Failed to regenerate link-key');
    } finally {
      setMinting(false);
    }
  }, [activeConnect, passcode]);

  const handleSendPrompt = useCallback(
    async (event: FormEvent) => {
      event.preventDefault();
      if (!selectedListing || !prompt.trim() || sending) return;
      const userText = prompt.trim();
      setPrompt('');
      setChatError(null);
      setSending(true);

      const listingId = selectedListing.id;
      const prevTurns = turnsByListing[listingId] ?? [];
      const userTurn: PlaygroundTurn = {
        id: `u-${Date.now()}`,
        role: 'user',
        content: userText,
      };
      setTurnsByListing((prev) => ({
        ...prev,
        [listingId]: [...(prev[listingId] ?? []), userTurn],
      }));

      try {
        const wireMessages = [
          { role: 'system', content: 'Be clear and concise.' },
          ...prevTurns.slice(-6).map((t) => ({ role: t.role, content: t.content })),
          { role: 'user', content: userText },
        ];
        const res = await fetch('/api/exchange/chat', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
          body: JSON.stringify({
            listing_id: listingId,
            messages: wireMessages,
            temperature: 0.2,
            max_tokens: 256,
          }),
        });
        if (!res.ok) {
          throw new Error(await readErrorMessage(res));
        }
        const data = (await res.json()) as ChatPayload;
        const assistantTurn: PlaygroundTurn = {
          id: `a-${Date.now()}`,
          role: 'assistant',
          content: data.content,
          model: data.model,
          latencyMs: data.latency_ms,
          totalTokens: data.usage.total_tokens,
          receipt: data.receipt,
        };
        setTurnsByListing((prev) => ({
          ...prev,
          [listingId]: [...(prev[listingId] ?? []), assistantTurn],
        }));
      } catch (err) {
        setChatError(err instanceof Error ? err.message : 'Inference request failed');
      } finally {
        setSending(false);
      }
    },
    [prompt, selectedListing, sending, turnsByListing],
  );

  const currentTurns = selectedListing ? turnsByListing[selectedListing.id] ?? [] : [];

  return (
    <div className="evidence-page exchange-view">
      <PageHero
        kicker="ztd Exchange"
        title="Governed Inference Market & Operator Connect"
      >
        <p>
          Connect any machine over outbound post-quantum mTLS to <code>{gatewayEndpoint}</code> with one standard{' '}
          <code>--link-key</code> command, or run live governed inference verified by ML-DSA-65 L5 receipts.
        </p>
        <div className="exchange-hero-bar">
          <div className="exchange-tabs" role="tablist" aria-label="Exchange sections">
            <button
              type="button"
              role="tab"
              aria-selected={tab === 'market'}
              className={`exchange-tab-btn${tab === 'market' ? ' is-active' : ''}`}
              onClick={() => setTab('market')}
            >
              Market &amp; Playground ({onlineListings.length} online)
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={tab === 'connect'}
              className={`exchange-tab-btn${tab === 'connect' ? ' is-active' : ''}`}
              onClick={() => setTab('connect')}
            >
              Connect Operator
            </button>
          </div>
          <div className="exchange-meta-pill">
            <span>Gateway: <code>{gatewayEndpoint}</code></span>
            {syncedAt ? <span>Synced {new Date(syncedAt).toLocaleTimeString()}</span> : null}
          </div>
        </div>
      </PageHero>

      {loadError ? (
        <div className="exchange-alert is-critical" role="alert">
          <strong>Exchange API unavailable:</strong> {loadError}
        </div>
      ) : null}

      {tab === 'market' ? (
        <div className="exchange-market-grid">
          <PanelSection
            title="Live Governed Operators"
            signal={
              <button
                type="button"
                className="exchange-btn-ghost"
                onClick={() => setTab('connect')}
              >
                + Connect machine
              </button>
            }
          >
            {loading && listings.length === 0 ? (
              <p className="exchange-muted">Loading live Gateway inventory…</p>
            ) : listings.length === 0 ? (
              <div className="exchange-empty">
                <p>No Operators listed yet.</p>
                <button type="button" className="exchange-btn-primary" onClick={() => setTab('connect')}>
                  Connect the first Operator
                </button>
              </div>
            ) : (
              <ul className="exchange-listing-list">
                {listings.map((item) => {
                  const isSelected = selectedListing?.id === item.id;
                  const canChat = item.state === 'online' && item.capabilities.includes('inference');
                  return (
                    <li
                      key={item.id}
                      className={`exchange-listing-card${isSelected ? ' is-selected' : ''}`}
                    >
                      <div className="exchange-listing-head">
                        <div>
                          <h3 className="exchange-listing-name">{item.name}</h3>
                          <p className="exchange-listing-model">
                            <code>{item.model || '—'}</code>
                            {item.engine ? <span className="exchange-chip">{item.engine}</span> : null}
                            {item.capabilities.map((c) => (
                              <span key={c} className="exchange-chip">{c}</span>
                            ))}
                          </p>
                        </div>
                        <span className={`exchange-status-badge ${stateToneClass(item.state)}`}>
                          {stateLabel(item.state)}
                        </span>
                      </div>

                      {item.operator ? (
                        <dl className="exchange-hw-grid">
                          <div>
                            <dt>Host</dt>
                            <dd><code>{item.operator.hostname}</code></dd>
                          </div>
                          <div>
                            <dt>Hardware</dt>
                            <dd>
                              {item.operator.hardware.cpu_count || '—'} vCPU · {formatMemGB(item.operator.hardware.memory_mb)}
                            </dd>
                          </div>
                          <div>
                            <dt>CPU / RAM</dt>
                            <dd>
                              {item.operator.hardware.cpu_percent.toFixed(1)}% · {formatMemGB(item.operator.hardware.memory_used_mb)}
                            </dd>
                          </div>
                          <div>
                            <dt>Operator ID</dt>
                            <dd><code>{item.operator.operator_id.slice(0, 12)}…</code></dd>
                          </div>
                        </dl>
                      ) : item.pending ? (
                        <div className="exchange-pending-inline">
                          <p>
                            Waiting for Gateway owner approval on <code>{item.pending.hostname}</code> (request{' '}
                            <code>{item.pending.request_id}</code>).
                          </p>
                          <div className="exchange-cmd-inline">
                            <code>{item.pending.approve_command}</code>
                            <button
                              type="button"
                              className="exchange-btn-ghost"
                              onClick={() => void handleCopy(`approve-${item.id}`, item.pending!.approve_command)}
                            >
                              {copiedId === `approve-${item.id}` ? 'Copied' : 'Copy'}
                            </button>
                          </div>
                        </div>
                      ) : (
                        <p className="exchange-muted">
                          Waiting for an Operator to enroll using this listing&apos;s link-key.
                        </p>
                      )}

                      <div className="exchange-card-actions">
                        <button
                          type="button"
                          className="exchange-btn-primary"
                          disabled={!canChat}
                          onClick={() => setSelectedListingId(item.id)}
                        >
                          {isSelected && canChat ? 'Selected in Playground' : canChat ? 'Open Playground' : 'Offline'}
                        </button>
                      </div>
                    </li>
                  );
                })}
              </ul>
            )}
          </PanelSection>

          <PanelSection
            title="Governed Inference Playground"
            signal={
              selectedListing ? (
                <span className={`exchange-status-badge ${stateToneClass(selectedListing.state)}`}>
                  {selectedListing.name}
                </span>
              ) : null
            }
          >
            {!selectedListing || selectedListing.state !== 'online' ? (
              <p className="exchange-muted">
                Select an <strong>Online &amp; Verified</strong> Operator to send a governed prompt and inspect its
                signed L5 receipt.
              </p>
            ) : (
              <div className="exchange-playground">
                <div className="exchange-playground-meta">
                  <span>Model: <code>{selectedListing.model}</code></span>
                  <span>Pipeline: <code>L1 Doctrine → L2 3-of-5 Tribunal → L5 Signed Receipt</code></span>
                </div>

                <div className="exchange-messages" aria-live="polite">
                  {currentTurns.length === 0 ? (
                    <p className="exchange-muted">
                      Send a prompt to execute live governed inference on <strong>{selectedListing.name}</strong>.
                    </p>
                  ) : (
                    currentTurns.map((turn) => (
                      <div key={turn.id} className={`exchange-turn is-${turn.role}`}>
                        <div className="exchange-turn-role">
                          {turn.role === 'user' ? 'Prompt' : turn.model || 'Assistant'}
                          {turn.latencyMs !== undefined ? (
                            <span className="exchange-turn-metrics">
                              {turn.latencyMs} ms{turn.totalTokens ? ` · ${turn.totalTokens} tok` : ''}
                            </span>
                          ) : null}
                        </div>
                        <p className="exchange-turn-body">{turn.content}</p>
                        {turn.receipt ? (
                          <div className="exchange-receipt">
                            <span className={`exchange-receipt-badge ${turn.receipt.verified ? 'is-ok' : 'is-warn'}`}>
                              {turn.receipt.verified ? 'Verified L5 ML-DSA-65 Receipt' : 'Unverified Receipt'}
                            </span>
                            <dl>
                              <div>
                                <dt>tx</dt>
                                <dd><code>{turn.receipt.transaction_id}</code></dd>
                              </div>
                              <div>
                                <dt>output_hash</dt>
                                <dd><code>{turn.receipt.output_hash}</code></dd>
                              </div>
                              <div>
                                <dt>operator</dt>
                                <dd><code>{turn.receipt.operator_id}</code></dd>
                              </div>
                            </dl>
                          </div>
                        ) : null}
                      </div>
                    ))
                  )}
                </div>

                {chatError ? (
                  <div className="exchange-alert is-critical" role="alert">
                    {chatError}
                  </div>
                ) : null}

                <form className="exchange-chat-form" onSubmit={handleSendPrompt}>
                  <input
                    type="text"
                    className="exchange-input"
                    value={prompt}
                    onChange={(e) => setPrompt(e.target.value)}
                    placeholder={`Ask ${selectedListing.model} anything…`}
                    disabled={sending}
                    aria-label="Prompt"
                  />
                  <button type="submit" className="exchange-btn-primary" disabled={sending || !prompt.trim()}>
                    {sending ? 'Running…' : 'Send'}
                  </button>
                </form>
              </div>
            )}
          </PanelSection>
        </div>
      ) : (
        <div className="exchange-connect-stack">
          <PanelSection title="Step 1 · Configure Listing & Mint One-Time Link Key">
            <p className="exchange-muted">
              Every Operator connects strictly outbound over post-quantum TLS 1.3 mTLS using a standard single-use{' '}
              <code>--link-key</code> pinned to the Gateway Root CA, and requires explicit Gateway owner approval.
            </p>
            <form className="exchange-connect-form" onSubmit={handleCreateListing}>
              <div className="exchange-form-grid">
                <label className="exchange-field">
                  <span>Listing name</span>
                  <input
                    type="text"
                    className="exchange-input"
                    required
                    maxLength={80}
                    placeholder="e.g. my-rtx4090-node"
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                  />
                </label>

                <label className="exchange-field">
                  <span>Model name</span>
                  <input
                    type="text"
                    className="exchange-input"
                    required
                    placeholder="e.g. SmolLM2-135M-Instruct-Q4_K_M"
                    value={model}
                    onChange={(e) => setModel(e.target.value)}
                  />
                </label>

                <label className="exchange-field">
                  <span>Inference engine</span>
                  <select
                    className="exchange-input"
                    value={engine}
                    onChange={(e) => setEngine(e.target.value as 'ztd-engine' | 'ollama' | 'llamacpp')}
                  >
                    {ENGINE_OPTIONS.map((opt) => (
                      <option key={opt.value} value={opt.value}>
                        {opt.label}
                      </option>
                    ))}
                  </select>
                </label>

                <label className="exchange-field">
                  <span>Capabilities</span>
                  <select
                    className="exchange-input"
                    value={capPreset}
                    onChange={(e) => setCapPreset(e.target.value)}
                  >
                    {CAPABILITY_PRESETS.map((p) => (
                      <option key={p.value} value={p.value}>
                        {p.label}
                      </option>
                    ))}
                  </select>
                </label>

                {engine !== 'ollama' ? (
                  <label className="exchange-field">
                    <span>GGUF models directory</span>
                    <input
                      type="text"
                      className="exchange-input"
                      value={modelsDir}
                      onChange={(e) => setModelsDir(e.target.value)}
                      placeholder="~/models"
                    />
                  </label>
                ) : null}

                {passcodeRequired ? (
                  <label className="exchange-field">
                    <span>Provider passcode</span>
                    <input
                      type="password"
                      className="exchange-input"
                      required
                      value={passcode}
                      onChange={(e) => setPasscode(e.target.value)}
                      placeholder="Enter provider passcode"
                    />
                  </label>
                ) : null}
              </div>

              {mintError ? (
                <div className="exchange-alert is-critical" role="alert">
                  {mintError}
                </div>
              ) : null}

              <div className="exchange-form-actions">
                <button type="submit" className="exchange-btn-primary" disabled={minting || !name.trim()}>
                  {minting ? 'Minting link-key…' : 'Generate Connect Command'}
                </button>
              </div>
            </form>
          </PanelSection>

          {activeConnect ? (
            <>
              <PanelSection
                title="Step 2 · Run This Command on Your Machine"
                signal={
                  <span className="exchange-countdown">
                    Key TTL: <strong>{formatCountdown(activeConnect.expires_at, nowMs)}</strong>
                  </span>
                }
              >
                <p className="exchange-muted">
                  Need <code>ztd</code>? Download the latest release binary from{' '}
                  <a href="https://github.com/zerotrustdata/ztd/releases/latest" target="_blank" rel="noreferrer">
                    github.com/zerotrustdata/ztd/releases
                  </a>
                  . On headless servers without a desktop keyring, append <code>--accept-unrecoverable</code>.
                </p>

                <div className="exchange-cmd-block">
                  <pre><code>{activeConnect.command}</code></pre>
                  <div className="exchange-cmd-actions">
                    <button
                      type="button"
                      className="exchange-btn-primary"
                      onClick={() => void handleCopy('connect-cmd', activeConnect.command)}
                    >
                      {copiedId === 'connect-cmd' ? 'Copied' : 'Copy Command'}
                    </button>
                    <button
                      type="button"
                      className="exchange-btn-ghost"
                      disabled={minting}
                      onClick={() => void handleRegenerateKey()}
                    >
                      Regenerate Link Key
                    </button>
                  </div>
                </div>
              </PanelSection>

              <PanelSection
                title="Step 3 · Live Enrollment Status"
                signal={
                  <span className={`exchange-status-badge ${stateToneClass(activeConnect.listing.state)}`}>
                    {stateLabel(activeConnect.listing.state)}
                  </span>
                }
              >
                <div className="exchange-tracker">
                  <p className="exchange-muted">
                    Listing ID (<code>external_binding_id</code>): <code>{activeConnect.listing.id}</code>
                  </p>

                  {activeConnect.listing.state === 'waiting' ? (
                    <p>
                      Listening on <code>{gatewayEndpoint}</code>… Paste and run the command above to connect your
                      Operator.
                    </p>
                  ) : null}

                  {activeConnect.listing.state === 'pending_approval' && activeConnect.listing.pending ? (
                    <div className="exchange-pending-inline">
                      <p>
                        <strong>Operator connected from <code>{activeConnect.listing.pending.hostname}</code>!</strong>{' '}
                        Gateway owner must approve this enrollment before certificates are issued:
                      </p>
                      <div className="exchange-cmd-inline">
                        <code>{activeConnect.listing.pending.approve_command}</code>
                        <button
                          type="button"
                          className="exchange-btn-primary"
                          onClick={() =>
                            void handleCopy('approve-active', activeConnect.listing.pending!.approve_command)
                          }
                        >
                          {copiedId === 'approve-active' ? 'Copied' : 'Copy Approve Command'}
                        </button>
                      </div>
                    </div>
                  ) : null}

                  {activeConnect.listing.state === 'online' && activeConnect.listing.operator ? (
                    <div className="exchange-online-box">
                      <p>
                        <strong>Online &amp; Verified!</strong> Operator{' '}
                        <code>{activeConnect.listing.operator.operator_id}</code> on{' '}
                        <code>{activeConnect.listing.operator.hostname}</code> is active and accepting governed
                        inference.
                      </p>
                      <button
                        type="button"
                        className="exchange-btn-primary"
                        onClick={() => {
                          setSelectedListingId(activeConnect.listing.id);
                          setTab('market');
                        }}
                      >
                        Open in Playground →
                      </button>
                    </div>
                  ) : null}
                </div>
              </PanelSection>
            </>
          ) : null}
        </div>
      )}
    </div>
  );
}
