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

export type JoinEngine = 'ztd-engine' | 'ollama' | 'llamacpp';

export type JoinOperatorState =
  | 'online'
  | 'pending_approval'
  | 'waiting'
  | 'stale'
  | 'offline'
  | 'stopped';

export interface JoinPending {
  request_id: string;
  hostname: string;
  capabilities: string[];
  system_fingerprint?: string;
  expires_at: string;
  approve_command: string;
}

export interface JoinHardware {
  os: string;
  arch: string;
  cpu_count: number;
  memory_mb: number;
  cpu_percent: number;
  memory_used_mb: number;
}

export interface JoinOperatorDetails {
  operator_id: string;
  operator_session_id: string;
  hostname: string;
  external_binding_id?: string;
  status: string;
  capabilities: string[];
  engine?: string;
  compute?: string;
  last_heartbeat_at?: string;
  hardware: JoinHardware;
}

export interface JoinOperatorEntry {
  id: string;
  name: string;
  model: string;
  capabilities: string[];
  engine: string;
  models_dir: string;
  operator_id?: string;
  created_at: string;
  updated_at: string;
  state: JoinOperatorState;
  pending?: JoinPending;
  operator?: JoinOperatorDetails;
}

export interface OperatorsPayload {
  gateway_endpoint: string;
  passcode_required: boolean;
  synced_at?: string;
  listings: JoinOperatorEntry[];
}

export interface LinkKeyCommandPayload {
  listing: JoinOperatorEntry;
  key_id: string;
  link_key: string;
  endpoint: string;
  expires_at: string;
  ttl_seconds: number;
  root_ca_fingerprint: string;
  command: string;
  owner_token?: string;
}

interface ActiveJoin extends LinkKeyCommandPayload {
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

type JoinTab = 'join' | 'operators';
type OperatorsFetchOutcome = 'ok' | 'error' | 'unavailable' | 'aborted';

const DEFAULT_GATEWAY_ENDPOINT = 'enroll.opendevops.ai';
const JOIN_UNAVAILABLE_MESSAGE = 'Gateway join service not available on this host.';
const OPERATORS_POLL_MS = 5000;
const ENROLLMENT_POLL_MS = 3000;
const COUNTDOWN_TICK_MS = 1000;
const COPY_FEEDBACK_MS = 1800;

const CAPABILITY_PRESETS: readonly { label: string; value: string; caps: string[] }[] = [
  { label: 'Inference only', value: 'inference', caps: ['inference'] },
  { label: 'Inference + Provenance', value: 'inference,provenance', caps: ['inference', 'provenance'] },
  {
    label: 'Inference + Provenance + Observer',
    value: 'inference,provenance,observer',
    caps: ['inference', 'provenance', 'observer'],
  },
];

const ENGINE_OPTIONS: readonly { label: string; value: JoinEngine; note: string }[] = [
  { label: 'ZTD Engine (built-in GGUF)', value: 'ztd-engine', note: 'Single binary, zero external daemon' },
  { label: 'Ollama (local daemon)', value: 'ollama', note: 'Uses local http://127.0.0.1:11434' },
  { label: 'llama.cpp (managed llama-server)', value: 'llamacpp', note: 'Supervises loopback llama-server' },
];

const ENGINE_NOTES: Readonly<Record<JoinEngine, string>> = {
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

export function isJoinEngine(value: unknown): value is JoinEngine {
  return value === 'ztd-engine' || value === 'ollama' || value === 'llamacpp';
}

export function isJoinOperatorState(value: unknown): value is JoinOperatorState {
  return (
    value === 'online' ||
    value === 'pending_approval' ||
    value === 'waiting' ||
    value === 'stale' ||
    value === 'offline' ||
    value === 'stopped'
  );
}

function isJoinHardware(value: unknown): value is JoinHardware {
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

function isJoinPending(value: unknown): value is JoinPending {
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

function isJoinOperatorDetails(value: unknown): value is JoinOperatorDetails {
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
    isJoinHardware(value.hardware)
  );
}

export function isJoinOperatorEntry(value: unknown): value is JoinOperatorEntry {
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
    isJoinOperatorState(value.state) &&
    (value.pending === undefined || isJoinPending(value.pending)) &&
    (value.operator === undefined || isJoinOperatorDetails(value.operator))
  );
}

export function isOperatorsPayload(value: unknown): value is OperatorsPayload {
  if (!isRecord(value)) return false;
  return (
    typeof value.gateway_endpoint === 'string' &&
    typeof value.passcode_required === 'boolean' &&
    isOptionalString(value.synced_at) &&
    Array.isArray(value.listings) &&
    value.listings.every(isJoinOperatorEntry)
  );
}

export function isLinkKeyCommandPayload(value: unknown): value is LinkKeyCommandPayload {
  if (!isRecord(value)) return false;
  return (
    isJoinOperatorEntry(value.listing) &&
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

function extractEndpointHostname(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return '';
  if (trimmed.includes('://')) {
    try {
      return new URL(trimmed).hostname.replace(/^\[|\]$/g, '').toLowerCase();
    } catch {
      return '';
    }
  }
  if (trimmed.startsWith('[')) {
    const end = trimmed.indexOf(']');
    if (end > 1) return trimmed.slice(1, end).toLowerCase();
  }
  const firstColon = trimmed.indexOf(':');
  const lastColon = trimmed.lastIndexOf(':');
  if (firstColon !== -1 && firstColon === lastColon) {
    return trimmed.slice(0, firstColon).toLowerCase();
  }
  return trimmed.toLowerCase();
}

export function isLoopbackOrUnspecifiedHost(raw: string): boolean {
  const host = extractEndpointHostname(raw);
  if (!host) return false;
  if (host === 'localhost' || host === '::1' || host === '::' || host === '0.0.0.0') {
    return true;
  }
  return /^127(?:\.\d{1,3}){3}$/.test(host);
}

export function resolveGatewayEndpoint(
  reported: string | undefined,
  pageHostname: string = typeof window !== 'undefined' ? window.location.hostname : '',
): string {
  const trimmed = (reported ?? '').trim();
  if (!trimmed) return DEFAULT_GATEWAY_ENDPOINT;
  if (isLoopbackOrUnspecifiedHost(trimmed) && pageHostname && !isLoopbackOrUnspecifiedHost(pageHostname)) {
    return DEFAULT_GATEWAY_ENDPOINT;
  }
  return trimmed;
}

export function isChatEligible(entry: JoinOperatorEntry): boolean {
  return entry.state === 'online' && entry.capabilities.includes('inference');
}

function isJsonResponse(res: Response): boolean {
  return (res.headers.get('Content-Type') ?? '').toLowerCase().includes('application/json');
}

function isAbortError(err: unknown): boolean {
  return err instanceof Error && err.name === 'AbortError';
}

function stateLabel(state: JoinOperatorState): string {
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

function stateToneClass(state: JoinOperatorState): string {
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

export function JoinView() {
  const [tab, setTab] = useState<JoinTab>('join');
  const [operators, setOperators] = useState<JoinOperatorEntry[]>([]);
  const [gatewayEndpoint, setGatewayEndpoint] = useState(DEFAULT_GATEWAY_ENDPOINT);
  const [passcodeRequired, setPasscodeRequired] = useState(false);
  const [syncedAt, setSyncedAt] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [pollingPaused, setPollingPaused] = useState(false);
  const [retryNonce, setRetryNonce] = useState(0);

  // Playground state
  const [selectedOperatorId, setSelectedOperatorId] = useState<string | null>(null);
  const [prompt, setPrompt] = useState('');
  const [sendingOperatorId, setSendingOperatorId] = useState<string | null>(null);
  const [chatError, setChatError] = useState<string | null>(null);
  const [turnsByOperator, setTurnsByOperator] = useState<Record<string, PlaygroundTurn[]>>({});

  // Join form state (owner_token stays strictly in React memory)
  const [name, setName] = useState('');
  const [model, setModel] = useState('SmolLM2-135M-Instruct-Q4_K_M');
  const [engine, setEngine] = useState<JoinEngine>('ztd-engine');
  const [modelsDir, setModelsDir] = useState('~/models');
  const [capPreset, setCapPreset] = useState('inference');
  const [passcode, setPasscode] = useState('');
  const [minting, setMinting] = useState(false);
  const [mintError, setMintError] = useState<string | null>(null);
  const [activeJoin, setActiveJoin] = useState<ActiveJoin | null>(null);
  const [copyStatus, setCopyStatus] = useState<CopyStatus | null>(null);
  const [nowMs, setNowMs] = useState(() => Date.now());

  const joinTabRef = useRef<HTMLButtonElement>(null);
  const operatorsTabRef = useRef<HTMLButtonElement>(null);
  const copyTimerRef = useRef<number | null>(null);
  const mintControllerRef = useRef<AbortController | null>(null);
  const chatControllerRef = useRef<AbortController | null>(null);
  const activeSelectedOperatorIdRef = useRef<string | null>(null);
  const unmountedRef = useRef(false);
  const nextTurnIdRef = useRef(0);

  const nextTurnId = useCallback((prefix: 'u' | 'a'): string => {
    nextTurnIdRef.current += 1;
    return `${prefix}-${nextTurnIdRef.current}`;
  }, []);

  // Abort in-flight mutation requests and clear copy timers on unmount.
  useEffect(() => {
    unmountedRef.current = false;
    return () => {
      unmountedRef.current = true;
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
        copyTimerRef.current = null;
      }
      mintControllerRef.current?.abort();
      chatControllerRef.current?.abort();
    };
  }, []);

  const fetchOperators = useCallback(async (signal: AbortSignal): Promise<OperatorsFetchOutcome> => {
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
        setLoadError(JOIN_UNAVAILABLE_MESSAGE);
        setPollingPaused(true);
        return 'unavailable';
      }
      const data: unknown = await res.json();
      if (!isOperatorsPayload(data)) {
        throw new Error('Gateway join API returned an unexpected operators payload.');
      }
      setOperators(data.listings);
      setGatewayEndpoint(resolveGatewayEndpoint(data.gateway_endpoint));
      setPasscodeRequired(data.passcode_required);
      setSyncedAt(data.synced_at ?? null);
      setLoadError(null);
      return 'ok';
    } catch (err) {
      if (isAbortError(err)) return 'aborted';
      setLoadError(err instanceof Error ? err.message : 'Unable to reach Gateway join API');
      return 'error';
    } finally {
      if (!signal.aborted) {
        setLoading(false);
      }
    }
  }, []);

  // Poll connected Operators with chained setTimeout + AbortController + document.hidden pause.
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
      const outcome = await fetchOperators(controller.signal);
      if (cancelled || outcome === 'aborted' || outcome === 'unavailable') return;
      if (!document.hidden) {
        timerId = window.setTimeout(() => {
          void runPoll();
        }, OPERATORS_POLL_MS);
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
  }, [fetchOperators, pollingPaused, retryNonce]);

  const activeJoinEntryId = activeJoin?.listing.id ?? null;
  const activeJoinState = activeJoin?.listing.state ?? null;
  const activeJoinExpiresAt = activeJoin?.expires_at ?? null;
  const activeExpiresMs = activeJoinExpiresAt ? Date.parse(activeJoinExpiresAt) : NaN;
  const activeKeyExpired = !Number.isFinite(activeExpiresMs) || nowMs >= activeExpiresMs;
  const shouldTrackEnrollment =
    tab === 'join' &&
    activeJoinEntryId !== null &&
    activeJoinState !== 'online' &&
    !activeKeyExpired;

  // 1s countdown clock: active only while on the Join tab, not online, and not expired.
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
    if (!shouldTrackEnrollment || !activeJoinEntryId) return;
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
        const res = await fetch(`/api/exchange/listings/${encodeURIComponent(activeJoinEntryId)}`, {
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
        if (!isJoinOperatorEntry(updated)) {
          scheduleNext();
          return;
        }
        setActiveJoin((prev) =>
          prev && prev.listing.id === updated.id ? { ...prev, listing: updated } : prev,
        );
        setOperators((prev) =>
          prev.some((item) => item.id === updated.id)
            ? prev.map((item) => (item.id === updated.id ? updated : item))
            : [updated, ...prev],
        );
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
  }, [shouldTrackEnrollment, activeJoinEntryId]);

  const onlineOperators = useMemo(() => operators.filter((item) => item.state === 'online'), [operators]);
  const chatEligibleOperators = useMemo(() => operators.filter(isChatEligible), [operators]);

  const selectedOperator = useMemo(() => {
    if (selectedOperatorId) {
      const explicit = operators.find((item) => item.id === selectedOperatorId);
      if (explicit && isChatEligible(explicit)) {
        return explicit;
      }
    }
    return chatEligibleOperators[0] ?? null;
  }, [operators, chatEligibleOperators, selectedOperatorId]);

  const activeSelectedOperatorId = selectedOperator?.id ?? null;
  const isSendingSelected = activeSelectedOperatorId !== null && sendingOperatorId === activeSelectedOperatorId;

  // Refresh countdown clock whenever returning to the Join tab.
  useEffect(() => {
    if (tab === 'join') {
      setNowMs(Date.now());
    }
  }, [tab]);

  // Track active Playground Operator and clear stale chat error on switch.
  useEffect(() => {
    activeSelectedOperatorIdRef.current = activeSelectedOperatorId;
    setChatError(null);
  }, [activeSelectedOperatorId]);

  const handleTabKeyDown = useCallback(
    (event: KeyboardEvent<HTMLButtonElement>) => {
      let nextTab: JoinTab | null = null;
      if (event.key === 'ArrowRight' || event.key === 'ArrowLeft') {
        nextTab = tab === 'join' ? 'operators' : 'join';
      } else if (event.key === 'Home') {
        nextTab = 'join';
      } else if (event.key === 'End') {
        nextTab = 'operators';
      }
      if (!nextTab) return;
      event.preventDefault();
      setTab(nextTab);
      const targetRef = nextTab === 'join' ? joinTabRef : operatorsTabRef;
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

  const canSubmitJoin =
    !minting &&
    name.trim().length > 0 &&
    model.trim().length > 0 &&
    (!passcodeRequired || passcode.trim().length > 0);

  const handleCreateJoin = useCallback(
    async (event: FormEvent) => {
      event.preventDefault();
      if (!canSubmitJoin) return;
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
          throw new Error(JOIN_UNAVAILABLE_MESSAGE);
        }
        const payload: unknown = await res.json();
        if (!isLinkKeyCommandPayload(payload)) {
          throw new Error('Gateway join API returned an unexpected link-key payload.');
        }
        setActiveJoin(payload);
        setNowMs(Date.now());
        setOperators((prev) => [payload.listing, ...prev.filter((item) => item.id !== payload.listing.id)]);
      } catch (err) {
        if (isAbortError(err)) return;
        setMintError(err instanceof Error ? err.message : 'Failed to generate join command');
      } finally {
        if (!controller.signal.aborted) {
          setMinting(false);
        }
      }
    },
    [canSubmitJoin, capPreset, engine, model, modelsDir, name, passcode],
  );

  const handleRegenerateKey = useCallback(async () => {
    if (!activeJoin || minting) return;
    if (passcodeRequired && !activeJoin.owner_token && !passcode.trim()) {
      setMintError('Join passcode is required to regenerate a link-key.');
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
      if (activeJoin.owner_token) {
        headers['X-Exchange-Owner-Token'] = activeJoin.owner_token;
      }
      const res = await fetch(
        `/api/exchange/listings/${encodeURIComponent(activeJoin.listing.id)}/link-key`,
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
        throw new Error(JOIN_UNAVAILABLE_MESSAGE);
      }
      const payload: unknown = await res.json();
      if (!isLinkKeyCommandPayload(payload)) {
        throw new Error('Gateway join API returned an unexpected link-key payload.');
      }
      setActiveJoin((prev) => ({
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
  }, [activeJoin, minting, passcode, passcodeRequired]);

  const handleSendPrompt = useCallback(
    async (event: FormEvent) => {
      event.preventDefault();
      if (!selectedOperator || !isChatEligible(selectedOperator) || !prompt.trim() || sendingOperatorId === selectedOperator.id) return;
      const userText = prompt.trim();
      const entryId = selectedOperator.id;
      setPrompt('');
      setChatError(null);
      setSendingOperatorId(entryId);

      const prevTurns = turnsByOperator[entryId] ?? [];
      const userTurn: PlaygroundTurn = {
        id: nextTurnId('u'),
        role: 'user',
        content: userText,
      };
      const rollbackUserTurn = () => {
        if (unmountedRef.current) return;
        setTurnsByOperator((prev) => ({
          ...prev,
          [entryId]: (prev[entryId] ?? []).filter((t) => t.id !== userTurn.id),
        }));
      };
      setTurnsByOperator((prev) => ({
        ...prev,
        [entryId]: [...(prev[entryId] ?? []), userTurn],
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
            listing_id: entryId,
            messages: wireMessages,
            temperature: 0.2,
            max_tokens: 256,
          }),
        });
        if (controller.signal.aborted) {
          rollbackUserTurn();
          return;
        }
        if (!res.ok) {
          throw new Error(await readErrorMessage(res));
        }
        if (!isJsonResponse(res)) {
          throw new Error(JOIN_UNAVAILABLE_MESSAGE);
        }
        const data: unknown = await res.json();
        if (controller.signal.aborted) {
          rollbackUserTurn();
          return;
        }
        if (!isChatPayload(data)) {
          throw new Error('Gateway join API returned an unexpected inference payload.');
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
        if (!unmountedRef.current) {
          setTurnsByOperator((prev) => ({
            ...prev,
            [entryId]: [...(prev[entryId] ?? []), assistantTurn],
          }));
        }
      } catch (err) {
        if (isAbortError(err) || controller.signal.aborted) {
          rollbackUserTurn();
          return;
        }
        rollbackUserTurn();
        if (!unmountedRef.current && activeSelectedOperatorIdRef.current === entryId) {
          setPrompt((current) => (current.length === 0 ? userText : current));
          setChatError(err instanceof Error ? err.message : 'Inference request failed');
        }
      } finally {
        if (!unmountedRef.current) {
          setSendingOperatorId((current) => (current === entryId ? null : current));
        }
      }
    },
    [nextTurnId, prompt, selectedOperator, sendingOperatorId, turnsByOperator],
  );

  const handleRetryOperators = useCallback(() => {
    setLoadError(null);
    setLoading(true);
    setPollingPaused(false);
    setRetryNonce((n) => n + 1);
  }, []);

  const currentTurns = selectedOperator ? turnsByOperator[selectedOperator.id] ?? [] : [];
  const syncedTime = formatSyncedTime(syncedAt);
  const copyButtonLabel = (key: string, defaultLabel: string): string => {
    if (copyStatus?.key !== key) return defaultLabel;
    return copyStatus.state === 'copied' ? 'Copied' : 'Copy failed';
  };

  return (
    <section className="join-view" aria-label="Join ztd Gateway">
      <PageHero
        kicker="Join Gateway"
        title="Join This ztd Gateway"
      >
        <p>
          Connect a ztd Operator to <code>{gatewayEndpoint}</code> over outbound post-quantum mTLS with one{' '}
          <code>--link-key</code> command—no inbound ports required—or test connected Operators with live ML-DSA-65 L5
          signed receipts.
        </p>
        <div className="join-hero-bar">
          <div className="join-tabs" role="tablist" aria-label="Join Gateway sections">
            <button
              ref={joinTabRef}
              id="join-tab-connect"
              type="button"
              role="tab"
              aria-selected={tab === 'join'}
              aria-controls="join-panel-connect"
              tabIndex={tab === 'join' ? 0 : -1}
              className={`join-tab-btn${tab === 'join' ? ' is-active' : ''}`}
              onClick={() => setTab('join')}
              onKeyDown={handleTabKeyDown}
            >
              Join Gateway
            </button>
            <button
              ref={operatorsTabRef}
              id="join-tab-operators"
              type="button"
              role="tab"
              aria-selected={tab === 'operators'}
              aria-controls="join-panel-operators"
              tabIndex={tab === 'operators' ? 0 : -1}
              className={`join-tab-btn${tab === 'operators' ? ' is-active' : ''}`}
              onClick={() => setTab('operators')}
              onKeyDown={handleTabKeyDown}
            >
              Operators &amp; Playground ({onlineOperators.length} online)
            </button>
          </div>
          <div className="join-meta-pill">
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
        className={copyStatus?.state === 'failed' ? 'join-copy-status is-error' : 'join-sr-only'}
        role="status"
        aria-live="polite"
      >
        {copyStatus?.message ?? ''}
      </div>

      {loadError ? (
        <div className="join-alert is-critical join-alert-row" role="alert">
          <div>
            <strong>Gateway join API unavailable:</strong> {loadError}
          </div>
          {pollingPaused ? (
            <button type="button" className="join-btn-ghost" onClick={handleRetryOperators}>
              Retry
            </button>
          ) : null}
        </div>
      ) : null}

      {tab === 'join' ? (
        <div
          id="join-panel-connect"
          role="tabpanel"
          aria-labelledby="join-tab-connect"
          className="join-connect-stack"
        >
          <PanelSection title="Step 1 · Configure Operator & Mint One-Time Link Key">
            <p className="join-muted">
              Every Operator joins this Gateway strictly outbound over post-quantum TLS 1.3 mTLS using a standard
              single-use <code>--link-key</code> pinned to the Gateway Root CA, and requires explicit Gateway owner
              approval.
            </p>
            <form className="join-connect-form" onSubmit={handleCreateJoin} aria-busy={minting}>
              <div className="join-form-grid">
                <label className="join-field">
                  <span>Operator name</span>
                  <input
                    type="text"
                    className="join-input"
                    required
                    maxLength={80}
                    placeholder="e.g. my-rtx4090-node"
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                  />
                </label>

                <label className="join-field">
                  <span>Model name</span>
                  <input
                    type="text"
                    className="join-input"
                    required
                    placeholder="e.g. SmolLM2-135M-Instruct-Q4_K_M"
                    value={model}
                    onChange={(e) => setModel(e.target.value)}
                  />
                </label>

                <label className="join-field">
                  <span>Inference engine</span>
                  <select
                    className="join-input"
                    value={engine}
                    onChange={(e) => {
                      if (isJoinEngine(e.target.value)) {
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
                  <small className="join-field-note">{ENGINE_NOTES[engine]}</small>
                </label>

                <label className="join-field">
                  <span>Capabilities</span>
                  <select
                    className="join-input"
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
                  <label className="join-field">
                    <span>GGUF models directory</span>
                    <input
                      type="text"
                      className="join-input"
                      value={modelsDir}
                      onChange={(e) => setModelsDir(e.target.value)}
                      placeholder="~/models"
                    />
                  </label>
                ) : null}

                {passcodeRequired ? (
                  <label className="join-field">
                    <span>Join passcode</span>
                    <input
                      type="password"
                      className="join-input"
                      required
                      value={passcode}
                      onChange={(e) => setPasscode(e.target.value)}
                      placeholder="Enter join passcode"
                    />
                  </label>
                ) : null}
              </div>

              {mintError ? (
                <div className="join-alert is-critical" role="alert">
                  {mintError}
                </div>
              ) : null}

              <div className="join-form-actions">
                <button type="submit" className="join-btn-primary" disabled={!canSubmitJoin}>
                  {minting ? 'Minting link-key…' : 'Generate Join Command'}
                </button>
              </div>
            </form>
          </PanelSection>

          {activeJoin ? (
            <>
              <PanelSection
                title="Step 2 · Run This Command on Your Machine"
                signal={
                  <span className="join-countdown">
                    Key TTL: <strong>{formatCountdown(activeJoin.expires_at, nowMs)}</strong>
                  </span>
                }
              >
                <p className="join-muted">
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

                {activeJoin.root_ca_fingerprint ? (
                  <p className="join-fingerprint">
                    Root CA SHA-256: <code>{activeJoin.root_ca_fingerprint}</code>
                  </p>
                ) : null}

                <div className="join-cmd-block">
                  <pre><code>{activeJoin.command}</code></pre>
                  <div className="join-cmd-actions">
                    <button
                      type="button"
                      className="join-btn-primary"
                      onClick={() => void handleCopy('connect-cmd', activeJoin.command)}
                    >
                      {copyButtonLabel('connect-cmd', 'Copy Command')}
                    </button>
                    <button
                      type="button"
                      className="join-btn-ghost"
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
                  <span className={`join-status-badge ${stateToneClass(activeJoin.listing.state)}`}>
                    {stateLabel(activeJoin.listing.state)}
                  </span>
                }
              >
                <div className="join-tracker">
                  <p className="join-muted">
                    Enrollment ID (<code>external_binding_id</code>): <code>{activeJoin.listing.id}</code>
                  </p>

                  {activeJoin.listing.state === 'waiting' ? (
                    <p>
                      Listening on <code>{gatewayEndpoint}</code>… Paste and run the command above to join this
                      Gateway.
                    </p>
                  ) : null}

                  {activeJoin.listing.state === 'pending_approval' ? (() => {
                    const activePending = activeJoin.listing.pending;
                    return activePending ? (
                      <div className="join-pending-inline">
                        <p>
                          <strong>Operator connected from <code>{activePending.hostname}</code>!</strong>{' '}
                          Gateway owner must approve this enrollment before certificates are issued:
                        </p>
                        <div className="join-cmd-inline">
                          <code>{activePending.approve_command}</code>
                          <button
                            type="button"
                            className="join-btn-primary"
                            onClick={() => void handleCopy('approve-active', activePending.approve_command)}
                          >
                            {copyButtonLabel('approve-active', 'Copy Approve Command')}
                          </button>
                        </div>
                      </div>
                    ) : (
                      <div className="join-pending-inline">
                        <p>
                          Operator enrollment request received and waiting for Gateway owner approval on{' '}
                          <code>{gatewayEndpoint}</code>.
                        </p>
                      </div>
                    );
                  })() : null}

                  {activeJoin.listing.state === 'online' ? (() => {
                    const activeOp = activeJoin.listing.operator;
                    const eligible = isChatEligible(activeJoin.listing);
                    return (
                      <div className="join-online-box">
                        <p>
                          <strong>Online &amp; Verified!</strong>{' '}
                          {activeOp ? (
                            <>
                              Operator <code>{activeOp.operator_id}</code> on <code>{activeOp.hostname}</code> has
                              joined <code>{gatewayEndpoint}</code>.
                            </>
                          ) : (
                            <>Operator has joined and is active on <code>{gatewayEndpoint}</code>.</>
                          )}
                        </p>
                        <button
                          type="button"
                          className="join-btn-primary"
                          onClick={() => {
                            if (eligible) {
                              setSelectedOperatorId(activeJoin.listing.id);
                            }
                            setTab('operators');
                          }}
                        >
                          {eligible ? 'Open in Playground →' : 'View Connected Operators →'}
                        </button>
                      </div>
                    );
                  })() : null}

                  {activeJoin.listing.state === 'stale' ? (
                    <div className="join-state-box is-warn">
                      <p>
                        <strong>Heartbeat Stale.</strong> The Operator&apos;s last heartbeat on{' '}
                        <code>{gatewayEndpoint}</code> has aged out. Check the host process and network connectivity,
                        or regenerate a link-key if re-enrollment is required.
                      </p>
                    </div>
                  ) : null}

                  {activeJoin.listing.state === 'offline' ? (
                    <div className="join-state-box is-critical">
                      <p>
                        <strong>Operator Offline.</strong> The Operator disconnected from{' '}
                        <code>{gatewayEndpoint}</code>. Restart the Operator on your host or regenerate a link-key to
                        re-enroll.
                      </p>
                    </div>
                  ) : null}

                  {activeJoin.listing.state === 'stopped' ? (
                    <div className="join-state-box is-critical">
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
      ) : (
        <div
          id="join-panel-operators"
          role="tabpanel"
          aria-labelledby="join-tab-operators"
          className="join-operators-grid"
        >
          <PanelSection
            title="Connected Operators"
            signal={
              <button
                type="button"
                className="join-btn-ghost"
                onClick={() => setTab('join')}
              >
                + Join Gateway
              </button>
            }
          >
            <div aria-busy={loading && operators.length === 0}>
              {loading && operators.length === 0 ? (
                <p className="join-muted">Loading connected Operators…</p>
              ) : operators.length === 0 ? (
                <div className="join-empty">
                  <p>No Operators connected yet.</p>
                  <button type="button" className="join-btn-primary" onClick={() => setTab('join')}>
                    Connect the first Operator
                  </button>
                </div>
              ) : (
                <ul className="join-operator-list">
                  {operators.map((item) => {
                    const isSelected = selectedOperator?.id === item.id;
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
                        className={`join-operator-card${isSelected && canChat ? ' is-selected' : ''}`}
                      >
                        <div className="join-operator-head">
                          <div>
                            <h3 className="join-operator-name">{item.name}</h3>
                            <p className="join-operator-model">
                              <code>{item.model || '—'}</code>
                              {item.engine ? <span className="join-chip">{item.engine}</span> : null}
                              {item.capabilities.map((c) => (
                                <span key={c} className="join-chip">{c}</span>
                              ))}
                            </p>
                          </div>
                          <span className={`join-status-badge ${stateToneClass(item.state)}`}>
                            {stateLabel(item.state)}
                          </span>
                        </div>

                        {item.operator ? (
                          <dl className="join-hw-grid">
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
                              <dd>
                                <code>
                                  {item.operator.operator_id.length > 12
                                    ? `${item.operator.operator_id.slice(0, 12)}…`
                                    : item.operator.operator_id}
                                </code>
                              </dd>
                            </div>
                          </dl>
                        ) : itemPending ? (
                          <div className="join-pending-inline">
                            <p>
                              Waiting for Gateway owner approval on <code>{itemPending.hostname}</code> (request{' '}
                              <code>{itemPending.request_id}</code>).
                            </p>
                            <div className="join-cmd-inline">
                              <code>{itemPending.approve_command}</code>
                              <button
                                type="button"
                                className="join-btn-ghost"
                                onClick={() => void handleCopy(`approve-${item.id}`, itemPending.approve_command)}
                              >
                                {copyButtonLabel(`approve-${item.id}`, 'Copy')}
                              </button>
                            </div>
                          </div>
                        ) : (
                          <p className="join-muted">
                            Waiting for an Operator to enroll using this link-key.
                          </p>
                        )}

                        <div className="join-card-actions">
                          <button
                            type="button"
                            className="join-btn-primary"
                            disabled={!canChat}
                            aria-pressed={isSelected && canChat}
                            onClick={() => {
                              if (canChat) setSelectedOperatorId(item.id);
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
              selectedOperator && isChatEligible(selectedOperator) ? (
                <span className={`join-status-badge ${stateToneClass(selectedOperator.state)}`}>
                  {selectedOperator.name}
                </span>
              ) : null
            }
          >
            {!selectedOperator || !isChatEligible(selectedOperator) ? (
              <p className="join-muted">
                Select an <strong>Online &amp; Verified</strong> inference-capable Operator to send a governed prompt
                and inspect its signed L5 receipt.
              </p>
            ) : (
              <div className="join-playground">
                <div className="join-playground-meta">
                  <span>Model: <code>{selectedOperator.model}</code></span>
                  <span>Pipeline: <code>L1–L5 Governed Dispatch → L5 Signed Receipt</code></span>
                </div>

                <div className="join-messages" aria-live="polite" aria-busy={isSendingSelected}>
                  {currentTurns.length === 0 ? (
                    <p className="join-muted">
                      Send a prompt to execute live governed inference on <strong>{selectedOperator.name}</strong>.
                    </p>
                  ) : (
                    currentTurns.map((turn) => (
                      <div key={turn.id} className={`join-turn is-${turn.role}`}>
                        <div className="join-turn-role">
                          {turn.role === 'user' ? 'Prompt' : turn.model || 'Assistant'}
                          {turn.latencyMs !== undefined ? (
                            <span className="join-turn-metrics">
                              {turn.latencyMs} ms{turn.totalTokens ? ` · ${turn.totalTokens} tok` : ''}
                            </span>
                          ) : null}
                        </div>
                        <p className="join-turn-body">{turn.content}</p>
                        {turn.receipt ? (
                          <div className="join-receipt">
                            <span className={`join-receipt-badge ${turn.receipt.verified ? 'is-ok' : 'is-warn'}`}>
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
                  <div className="join-alert is-critical" role="alert">
                    {chatError}
                  </div>
                ) : null}

                <form className="join-chat-form" onSubmit={handleSendPrompt} aria-busy={isSendingSelected}>
                  <input
                    type="text"
                    className="join-input"
                    value={prompt}
                    onChange={(e) => setPrompt(e.target.value)}
                    placeholder={`Ask ${selectedOperator.model} anything…`}
                    disabled={isSendingSelected}
                    aria-label="Prompt"
                  />
                  <button type="submit" className="join-btn-primary" disabled={isSendingSelected || !prompt.trim()}>
                    {isSendingSelected ? 'Running…' : 'Send'}
                  </button>
                </form>
              </div>
            )}
          </PanelSection>
        </div>
      )}
    </section>
  );
}
