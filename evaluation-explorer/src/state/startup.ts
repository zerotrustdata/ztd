// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// The evaluation feed. startFeed loads the feed's current read model through
// pointer.json from the origin runtime.json names: the Gateway's evaluation
// explorer listener locally, or a public mirror of it. Once loaded, it opens
// an anonymous Server-Sent Events stream (GET /stream) for immediate,
// sequential delivery of live records and withdrawal resync snapshots. Pointer
// polling continues on a slow cadence for read-model reconciliation, and
// live/status.json polling acts as an automatic fallback whenever SSE is not
// connected (e.g. static bucket origins or transient network blips). Hidden
// tabs pause both timers and the SSE socket, then catch up on visibility.
import {
  parsePublicRuntimeConfig,
  PublicSseStream,
  type PublicPointer,
  type PublicSseOptions,
} from '../../../ztd-adapter/src/public';
import type { FeedBootstrap, FeedSnapshot, ProjectionRecord } from '../contract/types';
import { isFeedSnapshot } from '../contract/validators';
import { evalStore } from './store';
import {
  fetchLiveStatus,
  fetchPointer,
  fetchReadModel,
  loadRuntimeConfig,
  normalizeRecentProjection,
  normalizeStreamRecord,
} from './feed';
import { LIVE_EVENT_STORE_LIMIT, POINTER_POLL_MS } from '../constants';
import { liveStatusIntervalFor, startFeedPolling, type FeedPoller } from './feed-poll';
import { purgeLegacyBootstrapCaches } from './legacy-cache';

export interface StartOptions {
  fetchImpl?: typeof fetch;
  eventSourceFactory?: PublicSseOptions['eventSourceFactory'];
}

const POLL_FAILURE_MESSAGE = 'The evaluation feed is unreachable. Last accepted data remains visible.';
const UPDATING_MESSAGE = 'Updating from the evaluation feed.';
const STREAMING_MESSAGE = 'Streaming live from the evaluation feed.';

let generation = 0;
let poller: FeedPoller | null = null;
let sseStream: PublicSseStream | null = null;
let pointerActive = false;
let sseConnected = false;
let sseEverConnected = false;
/** read_model_sha256 of the read model the store holds in this generation. */
let loadedReadModelSha: string | null = null;
/** The highest sequence applied to the store in this generation: the read model's cursor, then each live record. */
let appliedSequence = 0;
/** Bounded buffer of live records received ahead of the loaded read model, keyed by sequence so
 *  a read-model refresh that lags behind SSE/live polling can replay newer records without dropping them. */
const liveRecordBuffer = new Map<number, ProjectionRecord>();
/** Highest sequence evicted from liveRecordBuffer due to capacity cap in this generation. */
let bufferTruncatedAbove = 0;

function bufferLiveRecord(record: ProjectionRecord): void {
  liveRecordBuffer.set(record.sequence, record);
  while (liveRecordBuffer.size > LIVE_EVENT_STORE_LIMIT) {
    const oldest = liveRecordBuffer.keys().next().value;
    if (oldest === undefined) break;
    liveRecordBuffer.delete(oldest);
    bufferTruncatedAbove = Math.max(bufferTruncatedAbove, oldest);
  }
}

interface Session {
  gen: number;
  origin: string;
  sourceId: string;
  fetchImpl: typeof fetch;
  opts: StartOptions;
}

interface CurrentMirror {
  pointer: PublicPointer;
  bootstrap: FeedBootstrap;
}

/** A missing withdrawal digest and an empty one describe the same withdrawal state. */
function digestOf(value: string | undefined): string {
  return value ?? '';
}

function sameSource(reference: FeedSnapshot, next: { source_id: string; withdrawal_digest?: string }): boolean {
  return reference.source_id === next.source_id && digestOf(reference.withdrawal_digest) === digestOf(next.withdrawal_digest);
}

function isTabVisible(): boolean {
  return typeof document === 'undefined' || document.visibilityState === 'visible';
}

function syncLivePolling(): void {
  poller?.setLiveEnabled(pointerActive && !sseConnected);
}

/** Loads the pointer and the read model it names. The mirror serves only its current digest, so a
 *  read model that fails is retried once against a freshly read pointer. */
async function loadCurrent(origin: string, fetchImpl: typeof fetch, pointer?: PublicPointer): Promise<CurrentMirror> {
  const first = pointer ?? (await fetchPointer(origin, fetchImpl));
  try {
    return { pointer: first, bootstrap: await fetchReadModel(origin, first, fetchImpl) };
  } catch {
    const retry = await fetchPointer(origin, fetchImpl);
    return { pointer: retry, bootstrap: await fetchReadModel(origin, retry, fetchImpl) };
  }
}

/** Installs a read model at startup. The store is rebuilt only when the snapshot changed. */
function applyReadModel(bootstrap: FeedBootstrap): void {
  const current = evalStore.getState().currentSnapshot;
  const next = bootstrap.snapshot;
  const isSameSnapshot =
    current !== null &&
    current.source_id === next.source_id &&
    current.high_water_sequence === next.high_water_sequence &&
    current.feed_chain_hash === next.feed_chain_hash &&
    digestOf(current.withdrawal_digest) === digestOf(next.withdrawal_digest);

  evalStore.beginBatch();
  try {
    if (!isSameSnapshot) {
      evalStore.initBootstrap(
        next,
        bootstrap.recent_projections.map(normalizeRecentProjection),
      );
    }
    evalStore.acceptTaskIndex(bootstrap.task_index);
    evalStore.acceptDetailReleaseSeries(bootstrap.detail_release_series);
  } finally {
    evalStore.endBatch();
  }
  appliedSequence = next.high_water_sequence;
  liveRecordBuffer.clear();
  bufferTruncatedAbove = 0;
  sseStream?.setLastSequence(appliedSequence);
}

/** Installs a newer read model of the same source. It always applies: a sealed
 *  live snapshot can sit at the same sequence while holding only the status tail,
 *  and it keeps what mounted views loaded on demand. Any live records already
 *  received past the read model's cursor are replayed atomically; if records
 *  above the cursor were evicted from the buffer, SSE rewinds to the snapshot. */
function refreshReadModel(bootstrap: FeedBootstrap): void {
  const currentStreamConnection = evalStore.getState().streamConnection;
  const currentStreamTransport = evalStore.getState().streamTransport;
  const snapshotSeq = bootstrap.snapshot.high_water_sequence;
  let replay: ProjectionRecord[] = [];
  if (bufferTruncatedAbove > snapshotSeq) {
    liveRecordBuffer.clear();
    bufferTruncatedAbove = 0;
  } else {
    for (const seq of liveRecordBuffer.keys()) {
      if (seq <= snapshotSeq) liveRecordBuffer.delete(seq);
    }
    replay = [...liveRecordBuffer.values()].sort((left, right) => left.sequence - right.sequence);
  }

  evalStore.beginBatch();
  try {
    evalStore.initBootstrap(
      bootstrap.snapshot,
      bootstrap.recent_projections.map(normalizeRecentProjection),
      { refresh: true },
    );
    evalStore.acceptTaskIndex(bootstrap.task_index);
    evalStore.acceptDetailReleaseSeries(bootstrap.detail_release_series);
    for (const record of replay) {
      evalStore.acceptProjection(record);
    }
    evalStore.setStreamConnection(currentStreamConnection);
    evalStore.setStreamTransport(currentStreamTransport);
  } finally {
    evalStore.endBatch();
  }
  appliedSequence = evalStore.getState().observedSequence;
  if (sseStream && sseStream.getLastSequence() > appliedSequence) {
    sseStream.resetLastSequence(appliedSequence);
    if (sseConnected && isTabVisible()) {
      sseStream.connect();
    }
  } else {
    sseStream?.setLastSequence(appliedSequence);
  }
}

/** Records a successful poll or SSE delivery. Restores the live state after an offline period. */
function markReachable(viaSse = false): void {
  const state = evalStore.getState();
  if (state.connection !== 'live') {
    // Re-accept the held snapshot so its freshness is derived again rather than left at source_offline.
    if (state.feedStatus?.freshness === 'source_offline' && state.currentSnapshot && state.pendingSnapshot === null) {
      evalStore.acceptSnapshot(state.currentSnapshot);
    }
    evalStore.setConnection('live', viaSse ? STREAMING_MESSAGE : UPDATING_MESSAGE);
  }
  if (viaSse) {
    evalStore.setStreamTransport('sse');
    if (state.streamConnection !== 'connected') evalStore.setStreamConnection('connected');
  } else if (!sseEverConnected) {
    evalStore.setStreamTransport('poll');
    if (state.streamConnection !== 'connected') evalStore.setStreamConnection('connected');
  }
}

async function pollPointer(session: Session): Promise<void> {
  try {
    const latest = await fetchPointer(session.origin, session.fetchImpl);
    if (session.gen !== generation) return;
    const reference = evalStore.getState().currentSnapshot;
    if (reference && !sameSource(reference, latest)) {
      void startFeed(session.opts);
      return;
    }
    let pointer = latest;
    if (latest.read_model_sha256 !== loadedReadModelSha) {
      const current = await loadCurrent(session.origin, session.fetchImpl, latest);
      if (session.gen !== generation) return;
      refreshReadModel(current.bootstrap);
      pointer = current.pointer;
      loadedReadModelSha = pointer.read_model_sha256;
    }
    pointerActive = pointer.active;
    syncLivePolling();
    markReachable(sseConnected);
  } catch {
    if (session.gen === generation && !sseConnected) evalStore.setOffline(POLL_FAILURE_MESSAGE);
  }
}

async function pollLiveStatus(session: Session): Promise<void> {
  try {
    const status = await fetchLiveStatus(session.origin, session.fetchImpl);
    if (session.gen !== generation) return;
    const snapshot: unknown = status.snapshot;
    isFeedSnapshot(snapshot);
    const reference = evalStore.getState().currentSnapshot;
    if (reference && !sameSource(reference, snapshot)) {
      void startFeed(session.opts);
      return;
    }
    // The status is cached separately from the read model and can be the older of
    // the two, which is not a regression of the feed.
    if (snapshot.high_water_sequence < evalStore.getState().observedSequence) {
      markReachable(false);
      return;
    }
    evalStore.beginBatch();
    try {
      evalStore.acceptSnapshot(snapshot);
      for (const record of [...status.tail].sort((left, right) => left.sequence - right.sequence)) {
        // acceptProjection drops a record at or below the store's cursor, so a replayed tail is harmless.
        if (record.sequence <= appliedSequence) continue;
        const projection = normalizeStreamRecord(record.record_type, String(record.sequence), record.record_bytes);
        evalStore.acceptProjection(projection);
        bufferLiveRecord(projection);
        appliedSequence = record.sequence;
      }
      evalStore.sealLiveSnapshot(snapshot);
      appliedSequence = Math.max(appliedSequence, snapshot.high_water_sequence);
      sseStream?.setLastSequence(appliedSequence);
    } finally {
      evalStore.endBatch();
    }
    markReachable(false);
  } catch {
    if (session.gen === generation && !sseConnected) evalStore.setOffline(POLL_FAILURE_MESSAGE);
  }
}

function startSseStream(session: Session): PublicSseStream | null {
  const hasEventSource = session.opts.eventSourceFactory !== undefined || typeof EventSource === 'function';
  if (!hasEventSource || !session.sourceId) return null;

  const stream = new PublicSseStream({
    config: parsePublicRuntimeConfig({ schema_version: '1.0.0', mirror_origin: session.origin }),
    source_id: session.sourceId,
    since_sequence: appliedSequence,
    eventSourceFactory: session.opts.eventSourceFactory,
    callbacks: {
      onStateChange(state) {
        if (session.gen !== generation) return;
        sseConnected = state === 'connected';
        if (sseConnected) {
          sseEverConnected = true;
          evalStore.setStreamTransport('sse');
          evalStore.setStreamConnection('connected');
          markReachable(true);
        } else if (state === 'reconnecting' && sseEverConnected) {
          evalStore.setStreamTransport('poll');
          evalStore.setStreamConnection('reconnecting');
        } else if (state === 'disconnected' && !sseEverConnected) {
          evalStore.setStreamTransport('poll');
        }
        syncLivePolling();
      },
      onSnapshot(rawSnapshot) {
        if (session.gen !== generation) return;
        const snapshot: unknown = rawSnapshot;
        try {
          isFeedSnapshot(snapshot);
        } catch {
          return;
        }
        const reference = evalStore.getState().currentSnapshot;
        if (reference && !sameSource(reference, snapshot)) {
          void startFeed(session.opts);
          return;
        }
        if (snapshot.high_water_sequence >= evalStore.getState().observedSequence) {
          evalStore.acceptSnapshot(snapshot);
        }
        markReachable(true);
      },
      onRecord(record) {
        if (session.gen !== generation) return;
        if (record.sequence <= appliedSequence) return;
        const projection = normalizeStreamRecord(record.record_type, String(record.sequence), record.record_bytes);
        evalStore.acceptProjection(projection);
        bufferLiveRecord(projection);
        appliedSequence = record.sequence;
        markReachable(true);
      },
      onTruncated() {
        if (session.gen !== generation) return;
        // A replay cap or slow-consumer overflow happened: reload the read model
        // via pointer.json through the poller's serialized queue so polls never overlap.
        poller?.triggerPointerPoll();
      },
      onError() {
        if (session.gen !== generation) return;
        // Server error sentinel (e.g. capacity or shutdown): fall back to
        // polling while the stream reconnects.
        sseConnected = false;
        syncLivePolling();
      },
    },
  });

  if (isTabVisible()) stream.connect();
  return stream;
}

function teardownActive(): void {
  poller?.stop();
  poller = null;
  sseStream?.disconnect();
  sseStream = null;
  pointerActive = false;
  sseConnected = false;
  sseEverConnected = false;
  loadedReadModelSha = null;
  appliedSequence = 0;
  liveRecordBuffer.clear();
  bufferTruncatedAbove = 0;
}

export async function startFeed(opts: StartOptions = {}): Promise<void> {
  const gen = ++generation;
  teardownActive();
  purgeLegacyBootstrapCaches();
  const fetchImpl = opts.fetchImpl ?? fetch.bind(globalThis);
  try {
    evalStore.setConnection('connecting', 'Connecting to the evaluation feed.');
    const runtime = await loadRuntimeConfig(fetchImpl);
    if (gen !== generation) return;
    evalStore.setMirrorOrigin(runtime.mirror_origin);

    const current = await loadCurrent(runtime.mirror_origin, fetchImpl);
    if (gen !== generation) return;
    applyReadModel(current.bootstrap);
    loadedReadModelSha = current.pointer.read_model_sha256;
    markReachable(false);

    const session: Session = {
      gen,
      origin: runtime.mirror_origin,
      sourceId: current.pointer.source_id,
      fetchImpl,
      opts,
    };
    pointerActive = current.pointer.active;

    const started = startFeedPolling({
      pollPointer: () => pollPointer(session),
      pollLiveStatus: () => pollLiveStatus(session),
      liveIntervalMs: liveStatusIntervalFor(runtime.mirror_origin),
      onHidden: () => {
        if (session.gen !== generation) return;
        sseConnected = false;
        sseStream?.pause();
      },
      onVisible: () => {
        if (session.gen !== generation) return;
        if (sseStream) {
          sseStream.setLastSequence(appliedSequence);
          sseStream.connect();
        }
      },
    });
    poller = started;
    sseStream = startSseStream(session);
    syncLivePolling();
  } catch (error) {
    if (gen !== generation) return;
    const message = error instanceof Error ? error.message : 'evaluation feed is unreachable';
    evalStore.setOffline(`The evaluation feed is unreachable: ${message}. Last accepted data remains visible.`);
    // No read model means nothing to poll yet, so the pointer cadence retries the whole start.
    poller = startFeedPolling({
      pollPointer: () => startFeed(opts),
      pollLiveStatus: () => Promise.resolve(),
      liveIntervalMs: POINTER_POLL_MS,
    });
  }
}

export function stopFeed(): void {
  generation++;
  teardownActive();
}
