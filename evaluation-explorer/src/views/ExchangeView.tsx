// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent,
} from 'react';
import { PageHero, PanelSection } from '../components/evidence';

export type ExchangeEngine = 'ztd-engine' | 'ollama' | 'llamacpp';

export type ExchangeListingState =
  | 'online'
  | 'pending_approval'
  | 'waiting'
  | 'stale'
  | 'offline'
  | 'stopped';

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
  state: ExchangeListingState;
  pending?: ExchangePending;
  operator?: ExchangeOperator;
}

export interface ListingsPayload {
  gateway_endpoint: string;
  passcode_required: boolean;
  synced_at?: string;
  listings: ExchangeListing[];
}

export interface LinkKeyCommandPayload {
  listing: ExchangeListing;
  key_id: string;
  link_key: string;
  endpoint: string;
  expires_at: string;
  ttl_seconds: number;
  root_ca_fingerprint: string;
  command: string;
  owner_token?: string;
}

interface ActiveConnect extends LinkKeyCommandPayload {
  owner_token?: string;
}

export interface ChatReceipt {
  transaction_id: string;
  operator_id: string;
  operator_session_id: string;
  output_hash: string;
  verified: boolean;
}

export interface ChatPayload {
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

interface CopyStatus {
  key: string;
  state: 'copied' | 'failed';
  message: string;
}

type ExchangeTab = 'market' | 'connect';
type ListingsFetchOutcome = 'ok' | 'error' | 'unavailable' | 'aborted';

const EXCHANGE_UNAVAILABLE_MESSAGE = 'Exchange service not available on this host.';
const LISTINGS_POLL_MS = 5000;
const ENROLLMENT_POLL_MS = 3000;
const COUNTDOWN_TICK_MS = 1000;
const COPY_FEEDBACK_MS = 1800;

const CAPABILITY_PRESETS: readonly { label: string; value: string; caps: string[] }[] = [
  { label: 'Inference only', value: 'inference', caps: ['inference'] },
  { label: 'Inference + Provenance', value: 'inference,provenance', caps: ['inference', 'provenance'] },
  { label: 'Inference + Provenance + Observer', value: 'inference,provenance,observer', caps: ['inference', 'provenance', 'observer'] },
];

const ENGINE_OPTIONS: readonly { label: string; value: ExchangeEngine; note: string }[] = [
  { label: 'ZTD Engine (built-in GGUF)', value: 'ztd-engine', note: 'Single binary, zero external daemon' },
  { label: 'Ollama (local daemon)', value: 'ollama', note: 'Uses local http://127.0.0.1:11434' },
  { label: 'llama.cpp (managed llama-server)', value: 'llamacpp', note: 'Supervises loopback llama-server' },
];

const ENGINE_NOTES: Readonly<Record<ExchangeEngine, string>> = {
  'ztd-engine': 'Single binary, zero external daemon',
  ollama: 'Uses local http://127.0.0.1:11434',
  llamacpp: 'Supervises loopback llama-server',
};

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function isFiniteNumber(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value);
}

function isStringArray(value: unknown): value is string[] {
  return Array.isArray(value) && value.every((item) => typeof item === 'string');
}

function isOptionalString(value: unknown): value is string | undefined {
  return value === undefined || typeof value === 'string';
}

export function isExchangeEngine(value: unknown): value is ExchangeEngine {
  return value === 'ztd-engine' || value === 'ollama' || value === 'llamacpp';
}

export function isExchangeListingState(value: unknown): value is ExchangeListingState {
  return (
    value === 'online' ||
    value === 'pending_approval' ||
    value === 'waiting' ||
    value === 'stale' ||
    value === 'offline' ||
    value === 'stopped'
  );
}

function isExchangeHardware(value: unknown): value is ExchangeHardware {
  if (!isRecord(value)) return false;
  return (
    typeof value.os === 'string' &&
    typeof value.arch === 'string' &&
    isFiniteNumber(value.cpu_count) &&
    isFiniteNumber(value.memory_mb) &&
    isFiniteNumber(value.cpu_percent) &&
    isFiniteNumber(value.memory_used_mb)
  );
}

function isExchangePending(value: unknown): value is ExchangePending {
  if (!isRecord(value)) return false;
  return (
    typeof value.request_id === 'string' &&
    typeof value.hostname === 'string' &&
    isStringArray(value.capabilities) &&
    isOptionalString(value.system_fingerprint) &&
    typeof value.expires_at === 'string' &&
    typeof value.approve_command === 'string'
  );
}

function isExchangeOperator(value: unknown): value is ExchangeOperator {
  if (!isRecord(value)) return false;
  return (
    typeof value.operator_id === 'string' &&
    typeof value.operator_session_id === 'string' &&
    typeof value.hostname === 'string' &&
    isOptionalString(value.external_binding_id) &&
    typeof value.status === 'string' &&
    isStringArray(value.capabilities) &&
    isOptionalString(value.engine) &&
    isOptionalString(value.compute) &&
    isOptionalString(value.last_heartbeat_at) &&
    isExchangeHardware(value.hardware)
  );
}

export function isExchangeListing(value: unknown): value is ExchangeListing {
  if (!isRecord(value)) return false;
  return (
    typeof value.id === 'string' &&
    value.id.length > 0 &&
    typeof value.name === 'string' &&
    typeof value.model === 'string' &&
    isStringArray(value.capabilities) &&
    typeof value.engine === 'string' &&
    typeof value.models_dir === 'string' &&
    isOptionalString(value.operator_id) &&
    typeof value.created_at === 'string' &&
    typeof value.updated_at === 'string' &&
    isExchangeListingState(value.state) &&
    (value.pending === undefined || isExchangePending(value.pending)) &&
    (value.operator === undefined || isExchangeOperator(value.operator))
  );
}

export function isListingsPayload(value: unknown): value is ListingsPayload {
  if (!isRecord(value)) return false;
  return (
    typeof value.gateway_endpoint === 'string' &&
    typeof value.passcode_required === 'boolean' &&
    isOptionalString(value.synced_at) &&
    Array.isArray(value.listings) &&
    value.listings.every(isExchangeListing)
  );
}

export function isLinkKeyCommandPayload(value: unknown): value is LinkKeyCommandPayload {
  if (!isRecord(value)) return false;
  return (
    isExchangeListing(value.listing) &&
    typeof value.key_id === 'string' &&
    value.key_id.length > 0 &&
    typeof value.link_key === 'string' &&
    value.link_key.length > 0 &&
    typeof value.endpoint === 'string' &&
    typeof value.expires_at === 'string' &&
    isFiniteNumber(value.ttl_seconds) &&
    typeof value.root_ca_fingerprint === 'string' &&
    typeof value.command === 'string' &&
    value.command.length > 0 &&
    isOptionalString(value.owner_token)
  );
}

function isChatReceipt(value: unknown): value is ChatReceipt {
  if (!isRecord(value)) return false;
  return (
    typeof value.transaction_id === 'string' &&
    typeof value.operator_id === 'string' &&
    typeof value.operator_session_id === 'string' &&
    typeof value.output_hash === 'string' &&
    typeof value.verified === 'boolean'
  );
}

export function isChatPayload(value: unknown): value is ChatPayload {
  if (!isRecord(value)) return false;
  if (!isRecord(value.usage)) return false;
  return (
    typeof value.listing_id === 'string' &&
    typeof value.model === 'string' &&
    typeof value.content === 'string' &&
    typeof value.finish_reason === 'string' &&
    isFiniteNumber(value.usage.prompt_tokens) &&
    isFiniteNumber(value.usage.completion_tokens) &&
    isFiniteNumber(value.usage.total_tokens) &&
    isFiniteNumber(value.latency_ms) &&
    isChatReceipt(value.receipt)
  );
}

export function isChatEligible(listing: ExchangeListing): boolean {
  return listing.state === 'online' && listing.capabilities.includes('inference');
}

function isJsonResponse(res: Response): boolean {
  return (res.headers.get('Content-Type') ?? '').toLowerCase().includes('application/json');
}

function isAbortError(err: unknown): boolean {
  return err instanceof Error && err.name === 'AbortError';
}

function stateLabel(state: ExchangeListingState): string {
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
  }
}

function stateToneClass(state: ExchangeListingState): string {
  switch (state) {
    case 'online':
      return 'is-ok';
    case 'pending_approval':
    case 'stale':
      return 'is-warn';
    case 'stopped':
    case 'offline':
      return 'is-critical';
    case 'waiting':
      return 'is-neutral';
  }
}

function formatMemGB(mb: number): string {
  if (!Number.isFinite(mb) || mb <= 0) return '—';
  return `${(mb / 1024).toFixed(1)} GiB`;
}

function formatCountdown(expiresAt: string, nowMs: number): string {
  const expiresMs = Date.parse(expiresAt);
  if (!Number.isFinite(expiresMs)) return 'Expired';
  const diffSec = Math.floor((expiresMs - nowMs) / 1000);
  if (!Number.isFinite(diffSec) || diffSec <= 0) return 'Expired';
  const mins = Math.floor(diffSec / 60);
  const secs = diffSec % 60;
  return `${mins}:${secs.toString().padStart(2, '0')}`;
}

function formatSyncedTime(iso: string | null): { iso: string; label: string } | null {
  if (!iso) return null;
  const parsed = Date.parse(iso);
  if (!Number.isFinite(parsed)) return null;
  return { iso, label: new Date(parsed).toLocaleTimeString() };
}

async function readErrorMessage(res: Response): Promise<string> {
  if (isJsonResponse(res)) {
    try {
      const data: unknown = await res.json();
      if (isRecord(data) && typeof data.error === 'string' && data.error.trim()) {
        return data.error;
      }
    } catch {
      // ignore invalid JSON error body
    }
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
  const [pollingPaused, setPollingPaused] = useState(false);
  const [retryNonce, setRetryNonce] = useState(0);

  // Playground state
  const [selectedListingId, setSelectedListingId] = useState<string | null>(null);
  const [prompt, setPrompt] = useState('');
  const [sending, setSending] = useState(false);
  const [chatError, setChatError] = useState<string | null>(null);
  const [turnsByListing, setTurnsByListing] = useState<Record<string, PlaygroundTurn[]>>({});

  // Connect form state (owner_token stays strictly in React memory)
  const [name, setName] = useState('');
  const [model, setModel] = useState('SmolLM2-135M-Instruct-Q4_K_M');
  const [engine, setEngine] = useState<ExchangeEngine>('ztd-engine');
  const [modelsDir, setModelsDir] = useState('~/models');
  const [capPreset, setCapPreset] = useState('inference');
  const [passcode, setPasscode] = useState('');
  const [minting, setMinting] = useState(false);
  const [mintError, setMintError] = useState<string | null>(null);
  const [activeConnect, setActiveConnect] = useState<ActiveConnect | null>(null);
  const [copyStatus, setCopyStatus] = useState<CopyStatus | null>(null);
  const [nowMs, setNowMs] = useState(() => Date.now());

  const marketTabRef = useRef<HTMLButtonElement>(null);
  const connectTabRef = useRef<HTMLButtonElement>(null);
  const copyTimerRef = useRef<number | null>(null);
  const mintControllerRef = useRef<AbortController | null>(null);
  const chatControllerRef = useRef<AbortController | null>(null);
  const nextTurnIdRef = useRef(0);

  const nextTurnId = useCallback((prefix: 'u' | 'a'): string => {
    nextTurnIdRef.current += 1;
    return `${prefix}-${nextTurnIdRef.current}`;
  }, []);

  // Abort in-flight mutation requests and clear copy timers on unmount.
  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
        copyTimerRef.current = null;
      }
      mintControllerRef.current?.abort();
      chatControllerRef.current?.abort();
    };
  }, []);

  const fetchListings = useCallback(async (signal: AbortSignal): Promise<ListingsFetchOutcome> => {
    try {
      const res = await fetch('/api/exchange/listings', {
        signal,
        credentials: 'omit',
        cache: 'no-store',
        headers: { Accept: 'application/json' },
      });
      if (!res.ok) {
        throw new Error(await readErrorMessage(res));
      }
      if (!isJsonResponse(res)) {
        setLoadError(EXCHANGE_UNAVAILABLE_MESSAGE);
        setPollingPaused(true);
        return 'unavailable';
      }
      const data: unknown = await res.json();
      if (!isListingsPayload(data)) {
        throw new Error('Exchange API returned an unexpected listings payload.');
      }
      setListings(data.listings);
      if (data.gateway_endpoint) setGatewayEndpoint(data.gateway_endpoint);
      setPasscodeRequired(data.passcode_required);
      setSyncedAt(data.synced_at ?? null);
      setLoadError(null);
      return 'ok';
    } catch (err) {
      if (isAbortError(err)) return 'aborted';
      setLoadError(err instanceof Error ? err.message : 'Unable to reach Exchange API');
      return 'error';
    } finally {
      if (!signal.aborted) {
        setLoading(false);
      }
    }
  }, []);

  // Poll listings with chained setTimeout + AbortController + document.hidden pause.
  useEffect(() => {
    if (pollingPaused) return;
    let cancelled = false;
    let timerId: number | null = null;
    let controller: AbortController | null = null;

    const clearTimer = () => {
      if (timerId !== null) {
        window.clearTimeout(timerId);
        timerId = null;
      }
    };

    const runPoll = async () => {
      if (cancelled || document.hidden) return;
      clearTimer();
      controller?.abort();
      controller = new AbortController();
      const outcome = await fetchListings(controller.signal);
      if (cancelled || outcome === 'aborted' || outcome === 'unavailable') return;
      if (!document.hidden) {
        timerId = window.setTimeout(() => {
          void runPoll();
        }, LISTINGS_POLL_MS);
      }
    };

    const handleVisibilityChange = () => {
      if (document.hidden) {
        clearTimer();
        controller?.abort();
      } else if (!cancelled) {
        void runPoll();
      }
    };

    document.addEventListener('visibilitychange', handleVisibilityChange);
    if (!document.hidden) {
      void runPoll();
    }

    return () => {
      cancelled = true;
      clearTimer();
      controller?.abort();
      document.removeEventListener('visibilitychange', handleVisibilityChange);
    };
  }, [fetchListings, pollingPaused, retryNonce]);

  const activeConnectListingId = activeConnect?.listing.id ?? null;
  const activeConnectState = activeConnect?.listing.state ?? null;
  const activeConnectExpiresAt = activeConnect?.expires_at ?? null;
  const activeExpiresMs = activeConnectExpiresAt ? Date.parse(activeConnectExpiresAt) : NaN;
  const activeKeyExpired = !Number.isFinite(activeExpiresMs) || nowMs >= activeExpiresMs;
  const shouldTrackEnrollment =
    tab === 'connect' &&
    activeConnectListingId !== null &&
    activeConnectState !== 'online' &&
    !activeKeyExpired;

  // 1s countdown clock: active only while in Connect flow, not online, and not expired.
  useEffect(() => {
    if (!shouldTrackEnrollment) return;
    let cancelled = false;
    let timerId: number | null = null;

    const clearTimer = () => {
      if (timerId !== null) {
        window.clearTimeout(timerId);
        timerId = null;
      }
    };

    const scheduleTick = () => {
      if (cancelled || document.hidden) return;
      clearTimer();
      timerId = window.setTimeout(() => {
        if (cancelled) return;
        const now = Date.now();
        setNowMs(now);
        if (now < activeExpiresMs && !document.hidden) {
          scheduleTick();
        }
      }, COUNTDOWN_TICK_MS);
    };

    const handleVisibilityChange = () => {
      if (document.hidden) {
        clearTimer();
      } else if (!cancelled) {
        const now = Date.now();
        setNowMs(now);
        if (now < activeExpiresMs) {
          scheduleTick();
        }
      }
    };

    document.addEventListener('visibilitychange', handleVisibilityChange);
    if (!document.hidden) {
      scheduleTick();
    }

    return () => {
      cancelled = true;
      clearTimer();
      document.removeEventListener('visibilitychange', handleVisibilityChange);
    };
  }, [shouldTrackEnrollment, activeExpiresMs]);

  // 3s enrollment poll: chained setTimeout + AbortController + document.hidden pause.
  useEffect(() => {
    if (!shouldTrackEnrollment || !activeConnectListingId) return;
    let cancelled = false;
    let timerId: number | null = null;
    let controller: AbortController | null = null;

    const clearTimer = () => {
      if (timerId !== null) {
        window.clearTimeout(timerId);
        timerId = null;
      }
    };

    const scheduleNext = () => {
      if (cancelled || document.hidden) return;
      clearTimer();
      timerId = window.setTimeout(() => {
        void pollEnrollment();
      }, ENROLLMENT_POLL_MS);
    };

    const pollEnrollment = async () => {
      if (cancelled || document.hidden) return;
      controller?.abort();
      controller = new AbortController();
      try {
        const res = await fetch(`/api/exchange/listings/${encodeURIComponent(activeConnectListingId)}`, {
          signal: controller.signal,
          credentials: 'omit',
          cache: 'no-store',
          headers: { Accept: 'application/json' },
        });
        if (!res.ok) {
          scheduleNext();
          return;
        }
        if (!isJsonResponse(res)) {
          // Non-JSON 200 (SPA fallback) — stop polling aggressively.
          return;
        }
        const updated: unknown = await res.json();
        if (!isExchangeListing(updated)) {
          scheduleNext();
          return;
        }
        setActiveConnect((prev) =>
          prev && prev.listing.id === updated.id ? { ...prev, listing: updated } : prev,
        );
        setListings((prev) => prev.map((item) => (item.id === updated.id ? updated : item)));
        if (updated.state === 'online') {
          return;
        }
      } catch (err) {
        if (isAbortError(err)) return;
      }
      scheduleNext();
    };

    const handleVisibilityChange = () => {
      if (document.hidden) {
        clearTimer();
        controller?.abort();
      } else if (!cancelled) {
        scheduleNext();
      }
    };

    document.addEventListener('visibilitychange', handleVisibilityChange);
    if (!document.hidden) {
      scheduleNext();
    }

    return () => {
      cancelled = true;
      clearTimer();
      controller?.abort();
      document.removeEventListener('visibilitychange', handleVisibilityChange);
    };
  }, [shouldTrackEnrollment, activeConnectListingId]);

  const onlineListings = useMemo(() => listings.filter((l) => l.state === 'online'), [listings]);
  const chatEligibleListings = useMemo(() => listings.filter(isChatEligible), [listings]);

  const selectedListing = useMemo(() => {
    if (selectedListingId) {
      const explicit = listings.find((l) => l.id === selectedListingId);
      if (explicit && isChatEligible(explicit)) {
        return explicit;
      }
    }
    return chatEligibleListings[0] ?? null;
  }, [listings, chatEligibleListings, selectedListingId]);

  const activeSelectedListingId = selectedListing?.id ?? null;

  // Refresh countdown clock whenever returning to the Connect tab.
  useEffect(() => {
    if (tab === 'connect') {
      setNowMs(Date.now());
    }
  }, [tab]);

  // Clear stale chat error when switching active Playground listing.
  useEffect(() => {
    setChatError(null);
  }, [activeSelectedListingId]);

  const handleTabKeyDown = useCallback(
    (event: KeyboardEvent<HTMLButtonElement>) => {
      let nextTab: ExchangeTab | null = null;
      if (event.key === 'ArrowRight' || event.key === 'ArrowLeft') {
        nextTab = tab === 'market' ? 'connect' : 'market';
      } else if (event.key === 'Home') {
        nextTab = 'market';
      } else if (event.key === 'End') {
        nextTab = 'connect';
      }
      if (!nextTab) return;
      event.preventDefault();
      setTab(nextTab);
      const targetRef = nextTab === 'market' ? marketTabRef : connectTabRef;
      targetRef.current?.focus();
    },
    [tab],
  );

  const handleCopy = useCallback(async (key: string, text: string) => {
    if (copyTimerRef.current !== null) {
      window.clearTimeout(copyTimerRef.current);
      copyTimerRef.current = null;
    }
    try {
      if (!navigator.clipboard || typeof navigator.clipboard.writeText !== 'function') {
        throw new Error('Clipboard API unavailable');
      }
      await navigator.clipboard.writeText(text);
      setCopyStatus({ key, state: 'copied', message: 'Copied to clipboard.' });
    } catch {
      setCopyStatus({
        key,
        state: 'failed',
        message: 'Clipboard copy failed — select and copy the command manually.',
      });
    }
    copyTimerRef.current = window.setTimeout(() => {
      copyTimerRef.current = null;
      setCopyStatus((prev) => (prev?.key === key ? null : prev));
    }, COPY_FEEDBACK_MS);
  }, []);

  const canSubmitConnect =
    !minting &&
    name.trim().length > 0 &&
    model.trim().length > 0 &&
    (!passcodeRequired || passcode.trim().length > 0);

  const handleCreateListing = useCallback(
    async (event: FormEvent) => {
      event.preventDefault();
      if (!canSubmitConnect) return;
      setMintError(null);
      setMinting(true);

      mintControllerRef.current?.abort();
      const controller = new AbortController();
      mintControllerRef.current = controller;

      try {
        const preset = CAPABILITY_PRESETS.find((p) => p.value === capPreset);
        const res = await fetch('/api/exchange/listings', {
          method: 'POST',
          signal: controller.signal,
          credentials: 'omit',
          cache: 'no-store',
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
        if (!isJsonResponse(res)) {
          throw new Error(EXCHANGE_UNAVAILABLE_MESSAGE);
        }
        const payload: unknown = await res.json();
        if (!isLinkKeyCommandPayload(payload)) {
          throw new Error('Exchange API returned an unexpected link-key payload.');
        }
        setActiveConnect(payload);
        setNowMs(Date.now());
        setListings((prev) => [payload.listing, ...prev.filter((item) => item.id !== payload.listing.id)]);
      } catch (err) {
        if (isAbortError(err)) return;
        setMintError(err instanceof Error ? err.message : 'Failed to generate connect command');
      } finally {
        if (!controller.signal.aborted) {
          setMinting(false);
        }
      }
    },
    [canSubmitConnect, capPreset, engine, model, modelsDir, name, passcode],
  );

  const handleRegenerateKey = useCallback(async () => {
    if (!activeConnect || minting) return;
    if (passcodeRequired && !activeConnect.owner_token && !passcode.trim()) {
      setMintError('Provider passcode is required to regenerate a link-key.');
      return;
    }
    setMintError(null);
    setMinting(true);

    mintControllerRef.current?.abort();
    const controller = new AbortController();
    mintControllerRef.current = controller;

    try {
      const headers: Record<string, string> = {
        'Content-Type': 'application/json',
        Accept: 'application/json',
      };
      if (activeConnect.owner_token) {
        headers['X-Exchange-Owner-Token'] = activeConnect.owner_token;
      }
      const res = await fetch(
        `/api/exchange/listings/${encodeURIComponent(activeConnect.listing.id)}/link-key`,
        {
          method: 'POST',
          signal: controller.signal,
          credentials: 'omit',
          cache: 'no-store',
          headers,
          body: JSON.stringify(passcode.trim() ? { passcode: passcode.trim() } : {}),
        },
      );
      if (!res.ok) {
        throw new Error(await readErrorMessage(res));
      }
      if (!isJsonResponse(res)) {
        throw new Error(EXCHANGE_UNAVAILABLE_MESSAGE);
      }
      const payload: unknown = await res.json();
      if (!isLinkKeyCommandPayload(payload)) {
        throw new Error('Exchange API returned an unexpected link-key payload.');
      }
      setActiveConnect((prev) => ({
        ...payload,
        owner_token: payload.owner_token ?? prev?.owner_token,
      }));
      setNowMs(Date.now());
    } catch (err) {
      if (isAbortError(err)) return;
      setMintError(err instanceof Error ? err.message : 'Failed to regenerate link-key');
    } finally {
      if (!controller.signal.aborted) {
        setMinting(false);
      }
    }
  }, [activeConnect, minting, passcode, passcodeRequired]);

  const handleSendPrompt = useCallback(
    async (event: FormEvent) => {
      event.preventDefault();
      if (!selectedListing || !isChatEligible(selectedListing) || !prompt.trim() || sending) return;
      const userText = prompt.trim();
      setPrompt('');
      setChatError(null);
      setSending(true);

      const listingId = selectedListing.id;
      const prevTurns = turnsByListing[listingId] ?? [];
      const userTurn: PlaygroundTurn = {
        id: nextTurnId('u'),
        role: 'user',
        content: userText,
      };
      setTurnsByListing((prev) => ({
        ...prev,
        [listingId]: [...(prev[listingId] ?? []), userTurn],
      }));

      chatControllerRef.current?.abort();
      const controller = new AbortController();
      chatControllerRef.current = controller;

      try {
        const wireMessages = [
          { role: 'system', content: 'Be clear and concise.' },
          ...prevTurns
            .filter((t) => t.content.trim().length > 0)
            .slice(-6)
            .map((t) => ({ role: t.role, content: t.content })),
          { role: 'user', content: userText },
        ];
        const res = await fetch('/api/exchange/chat', {
          method: 'POST',
          signal: controller.signal,
          credentials: 'omit',
          cache: 'no-store',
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
        if (!isJsonResponse(res)) {
          throw new Error(EXCHANGE_UNAVAILABLE_MESSAGE);
        }
        const data: unknown = await res.json();
        if (!isChatPayload(data)) {
          throw new Error('Exchange API returned an unexpected inference payload.');
        }
        const assistantTurn: PlaygroundTurn = {
          id: nextTurnId('a'),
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
        if (isAbortError(err)) return;
        setTurnsByListing((prev) => ({
          ...prev,
          [listingId]: (prev[listingId] ?? []).filter((t) => t.id !== userTurn.id),
        }));
        setPrompt((current) => (current.length === 0 ? userText : current));
        setChatError(err instanceof Error ? err.message : 'Inference request failed');
      } finally {
        if (!controller.signal.aborted) {
          setSending(false);
        }
      }
    },
    [nextTurnId, prompt, selectedListing, sending, turnsByListing],
  );

  const handleRetryListings = useCallback(() => {
    setLoadError(null);
    setLoading(true);
    setPollingPaused(false);
    setRetryNonce((n) => n + 1);
  }, []);

  const currentTurns = selectedListing ? turnsByListing[selectedListing.id] ?? [] : [];
  const syncedTime = formatSyncedTime(syncedAt);
  const copyButtonLabel = (key: string, defaultLabel: string): string => {
    if (copyStatus?.key !== key) return defaultLabel;
    return copyStatus.state === 'copied' ? 'Copied' : 'Copy failed';
  };

  return (
    <section className="exchange-view" aria-label="ztd Exchange">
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
              ref={marketTabRef}
              id="exchange-tab-market"
              type="button"
              role="tab"
              aria-selected={tab === 'market'}
              aria-controls="exchange-panel-market"
              tabIndex={tab === 'market' ? 0 : -1}
              className={`exchange-tab-btn${tab === 'market' ? ' is-active' : ''}`}
              onClick={() => setTab('market')}
              onKeyDown={handleTabKeyDown}
            >
              Market &amp; Playground ({onlineListings.length} online)
            </button>
            <button
              ref={connectTabRef}
              id="exchange-tab-connect"
              type="button"
              role="tab"
              aria-selected={tab === 'connect'}
              aria-controls="exchange-panel-connect"
              tabIndex={tab === 'connect' ? 0 : -1}
              className={`exchange-tab-btn${tab === 'connect' ? ' is-active' : ''}`}
              onClick={() => setTab('connect')}
              onKeyDown={handleTabKeyDown}
            >
              Connect Operator
            </button>
          </div>
          <div className="exchange-meta-pill">
            <span>Gateway: <code>{gatewayEndpoint}</code></span>
            {syncedTime ? (
              <span>
                Synced <time dateTime={syncedTime.iso}>{syncedTime.label}</time>
              </span>
            ) : null}
          </div>
        </div>
      </PageHero>

      <div
        className={copyStatus?.state === 'failed' ? 'exchange-copy-status is-error' : 'exchange-sr-only'}
        role="status"
        aria-live="polite"
      >
        {copyStatus?.message ?? ''}
      </div>

      {loadError ? (
        <div className="exchange-alert is-critical exchange-alert-row" role="alert">
          <div>
            <strong>Exchange API unavailable:</strong> {loadError}
          </div>
          {pollingPaused ? (
            <button type="button" className="exchange-btn-ghost" onClick={handleRetryListings}>
              Retry
            </button>
          ) : null}
        </div>
      ) : null}

      {tab === 'market' ? (
        <div
          id="exchange-panel-market"
          role="tabpanel"
          aria-labelledby="exchange-tab-market"
          className="exchange-market-grid"
        >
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
            <div aria-busy={loading && listings.length === 0}>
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
                    const canChat = isChatEligible(item);
                    const itemPending = item.pending;
                    const selectLabel =
                      isSelected && canChat
                        ? 'Selected in Playground'
                        : canChat
                          ? 'Open Playground'
                          : item.state === 'online'
                            ? 'No inference capability'
                            : stateLabel(item.state);
                    return (
                      <li
                        key={item.id}
                        className={`exchange-listing-card${isSelected && canChat ? ' is-selected' : ''}`}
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
                        ) : itemPending ? (
                          <div className="exchange-pending-inline">
                            <p>
                              Waiting for Gateway owner approval on <code>{itemPending.hostname}</code> (request{' '}
                              <code>{itemPending.request_id}</code>).
                            </p>
                            <div className="exchange-cmd-inline">
                              <code>{itemPending.approve_command}</code>
                              <button
                                type="button"
                                className="exchange-btn-ghost"
                                onClick={() => void handleCopy(`approve-${item.id}`, itemPending.approve_command)}
                              >
                                {copyButtonLabel(`approve-${item.id}`, 'Copy')}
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
                            aria-pressed={isSelected && canChat}
                            onClick={() => {
                              if (canChat) setSelectedListingId(item.id);
                            }}
                          >
                            {selectLabel}
                          </button>
                        </div>
                      </li>
                    );
                  })}
                </ul>
              )}
            </div>
          </PanelSection>

          <PanelSection
            title="Governed Inference Playground"
            signal={
              selectedListing && isChatEligible(selectedListing) ? (
                <span className={`exchange-status-badge ${stateToneClass(selectedListing.state)}`}>
                  {selectedListing.name}
                </span>
              ) : null
            }
          >
            {!selectedListing || !isChatEligible(selectedListing) ? (
              <p className="exchange-muted">
                Select an <strong>Online &amp; Verified</strong> inference-capable Operator to send a governed prompt
                and inspect its signed L5 receipt.
              </p>
            ) : (
              <div className="exchange-playground">
                <div className="exchange-playground-meta">
                  <span>Model: <code>{selectedListing.model}</code></span>
                  <span>Pipeline: <code>L1–L5 Governed Dispatch → L5 Signed Receipt</code></span>
                </div>

                <div className="exchange-messages" aria-live="polite" aria-busy={sending}>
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

                <form className="exchange-chat-form" onSubmit={handleSendPrompt} aria-busy={sending}>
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
        <div
          id="exchange-panel-connect"
          role="tabpanel"
          aria-labelledby="exchange-tab-connect"
          className="exchange-connect-stack"
        >
          <PanelSection title="Step 1 · Configure Listing & Mint One-Time Link Key">
            <p className="exchange-muted">
              Every Operator connects strictly outbound over post-quantum TLS 1.3 mTLS using a standard single-use{' '}
              <code>--link-key</code> pinned to the Gateway Root CA, and requires explicit Gateway owner approval.
            </p>
            <form className="exchange-connect-form" onSubmit={handleCreateListing} aria-busy={minting}>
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
                    onChange={(e) => {
                      if (isExchangeEngine(e.target.value)) {
                        setEngine(e.target.value);
                      }
                    }}
                  >
                    {ENGINE_OPTIONS.map((opt) => (
                      <option key={opt.value} value={opt.value}>
                        {opt.label}
                      </option>
                    ))}
                  </select>
                  <small className="exchange-field-note">{ENGINE_NOTES[engine]}</small>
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
                <button type="submit" className="exchange-btn-primary" disabled={!canSubmitConnect}>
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
                  <a
                    href="https://github.com/zerotrustdata/ztd/releases/latest"
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    github.com/zerotrustdata/ztd/releases
                  </a>
                  . On headless servers without a desktop keyring, append <code>--accept-unrecoverable</code>.
                </p>

                {activeConnect.root_ca_fingerprint ? (
                  <p className="exchange-fingerprint">
                    Root CA SHA-256: <code>{activeConnect.root_ca_fingerprint}</code>
                  </p>
                ) : null}

                <div className="exchange-cmd-block">
                  <pre><code>{activeConnect.command}</code></pre>
                  <div className="exchange-cmd-actions">
                    <button
                      type="button"
                      className="exchange-btn-primary"
                      onClick={() => void handleCopy('connect-cmd', activeConnect.command)}
                    >
                      {copyButtonLabel('connect-cmd', 'Copy Command')}
                    </button>
                    <button
                      type="button"
                      className="exchange-btn-ghost"
                      disabled={minting}
                      aria-busy={minting}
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

                  {activeConnect.listing.state === 'pending_approval' ? (() => {
                    const activePending = activeConnect.listing.pending;
                    return activePending ? (
                      <div className="exchange-pending-inline">
                        <p>
                          <strong>Operator connected from <code>{activePending.hostname}</code>!</strong>{' '}
                          Gateway owner must approve this enrollment before certificates are issued:
                        </p>
                        <div className="exchange-cmd-inline">
                          <code>{activePending.approve_command}</code>
                          <button
                            type="button"
                            className="exchange-btn-primary"
                            onClick={() => void handleCopy('approve-active', activePending.approve_command)}
                          >
                            {copyButtonLabel('approve-active', 'Copy Approve Command')}
                          </button>
                        </div>
                      </div>
                    ) : (
                      <div className="exchange-pending-inline">
                        <p>
                          Operator enrollment request received and waiting for Gateway owner approval on{' '}
                          <code>{gatewayEndpoint}</code>.
                        </p>
                      </div>
                    );
                  })() : null}

                  {activeConnect.listing.state === 'online' ? (() => {
                    const activeOp = activeConnect.listing.operator;
                    const eligible = isChatEligible(activeConnect.listing);
                    return (
                      <div className="exchange-online-box">
                        <p>
                          <strong>Online &amp; Verified!</strong>{' '}
                          {activeOp ? (
                            <>
                              Operator <code>{activeOp.operator_id}</code> on <code>{activeOp.hostname}</code> is active
                              and connected to <code>{gatewayEndpoint}</code>.
                            </>
                          ) : (
                            <>Operator is active and connected to <code>{gatewayEndpoint}</code>.</>
                          )}
                        </p>
                        <button
                          type="button"
                          className="exchange-btn-primary"
                          onClick={() => {
                            if (eligible) {
                              setSelectedListingId(activeConnect.listing.id);
                            }
                            setTab('market');
                          }}
                        >
                          {eligible ? 'Open in Playground →' : 'View in Market →'}
                        </button>
                      </div>
                    );
                  })() : null}

                  {activeConnect.listing.state === 'stale' ? (
                    <div className="exchange-state-box is-warn">
                      <p>
                        <strong>Heartbeat Stale.</strong> The Operator&apos;s last heartbeat on{' '}
                        <code>{gatewayEndpoint}</code> has aged out. Check the host process and network connectivity,
                        or regenerate a link-key if re-enrollment is required.
                      </p>
                    </div>
                  ) : null}

                  {activeConnect.listing.state === 'offline' ? (
                    <div className="exchange-state-box is-critical">
                      <p>
                        <strong>Operator Offline.</strong> The Operator disconnected from{' '}
                        <code>{gatewayEndpoint}</code>. Restart the Operator on your host or regenerate a link-key to
                        re-enroll.
                      </p>
                    </div>
                  ) : null}

                  {activeConnect.listing.state === 'stopped' ? (
                    <div className="exchange-state-box is-critical">
                      <p>
                        <strong>Operator Stopped.</strong> This Operator session shut down cleanly. Restart{' '}
                        <code>ztd operator start</code> on your host or regenerate a link-key to reconnect.
                      </p>
                    </div>
                  ) : null}
                </div>
              </PanelSection>
            </>
          ) : null}
        </div>
      )}
    </section>
  );
}
