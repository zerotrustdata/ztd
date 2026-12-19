// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { LIVE_STATUS_POLL_MS, POINTER_POLL_MS } from '../src/constants';
import { evalStore } from '../src/state/store';
import { startFeed, stopFeed } from '../src/state/startup';
import { loadRunAssignments, resetRunBundleCache } from '../src/state/run-bundles';
import { buildRunBundle, settledRunRecord } from './run-bundle-fixture';
import { makeMirror, makeSnapshot, requestedPaths, serveLayout } from './mirror-layout-fixture';

const POLL_TIMERS = ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] as const;

class FakeEventSource {
  onopen: ((event: Event) => void) | null = null;
  onmessage: ((event: MessageEvent) => void) | null = null;
  onerror: ((event: Event) => void) | null = null;
  readyState = 0;
  private readonly listeners = new Map<string, Array<(event: MessageEvent) => void>>();

  constructor(public readonly url: string, public readonly init?: { withCredentials?: boolean }) {}

  close(): void {
    this.readyState = 2;
  }

  addEventListener(type: string, listener: (event: MessageEvent) => void): void {
    const list = this.listeners.get(type) ?? [];
    list.push(listener);
    this.listeners.set(type, list);
  }

  open(): void {
    this.readyState = 1;
    this.onopen?.(new Event('open'));
  }

  fail(): void {
    this.onerror?.(new Event('error'));
  }

  emit(type: string, data: unknown, lastEventId = ''): void {
    const payload = typeof data === 'string' ? data : JSON.stringify(data);
    const event = new MessageEvent(type, { data: payload, lastEventId });
    for (const listener of this.listeners.get(type) ?? []) listener(event);
  }
}

function setVisibility(state: 'visible' | 'hidden'): void {
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => state });
  document.dispatchEvent(new Event('visibilitychange'));
}

function count(fetchImpl: { mock: { calls: unknown[][] } }, path: string): number {
  return requestedPaths(fetchImpl).filter((requested) => requested === path).length;
}

async function flush(): Promise<void> {
  for (let turn = 0; turn < 50; turn++) await new Promise<void>((resolve) => setImmediate(resolve));
}

function liveEventRecord(sequence: number, runId: string, assignmentId: string, eventId: string, stageLabel?: string) {
  return {
    sequence,
    payload: {
      schema_version: '1.17.0',
      kind: 'stage_updated',
      dataset_id: `ds-live-${runId}`,
      quality_state: 'live_in_progress',
      observed_at: `2026-10-23T00:00:${String(sequence % 60).padStart(2, '0')}Z`,
      release: 'v1.15.1',
      release_basis: 'PUBLIC_RELEASE_BASIS_RECORDED',
      event_id: eventId,
      run_id: runId,
      assignment_id: assignmentId,
      variant_id: 'qwen3-4b',
      role: 'primary',
      lifecycle_status: 'running',
      completed: 0,
      total: 5,
      ...(stageLabel ? { stage_label: stageLabel } : {}),
    },
  };
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: [...POLL_TIMERS] });
  evalStore.loadFixtures([], []);
  resetRunBundleCache();
  setVisibility('visible');
});

afterEach(() => {
  stopFeed();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  delete (document as unknown as { visibilityState?: unknown }).visibilityState;
});

describe('live SSE transport', () => {
  it('delivers sequential records immediately and suppresses live/status.json polling while connected', async () => {
    const mirror = makeMirror({ active: true });
    const fetchImpl = serveLayout(mirror);
    const created: FakeEventSource[] = [];

    await startFeed({
      fetchImpl,
      eventSourceFactory: (url, init) => {
        const source = new FakeEventSource(url, init);
        created.push(source);
        return source as unknown as EventSource;
      },
    });

    expect(created).toHaveLength(1);
    expect(created[0]!.url).toContain('/stream?source=');
    expect(created[0]!.url).toContain('since_id=100');
    expect(created[0]!.init).toEqual({ withCredentials: false });

    created[0]!.open();
    expect(evalStore.getState().streamTransport).toBe('sse');
    expect(evalStore.getState().streamConnection).toBe('connected');

    // Emit two sequential live events — both arrive immediately with zero polling.
    const ev1 = liveEventRecord(101, 'run-sse', 'asg-1', 'evt-101', 'Model role invoked · primary · tool-select-file-read');
    const ev2 = liveEventRecord(102, 'run-sse', 'asg-1', 'evt-102', `tribunal vote\n${JSON.stringify({ member_app_id: 'tribunal-axiom', outcome: 'approve', transaction_id: 'tx-1' })}`);
    created[0]!.emit('event', ev1.payload, '101');
    created[0]!.emit('event', ev2.payload, '102');

    expect(evalStore.getState().observedSequence).toBe(102);
    expect(evalStore.getEvents('run-sse', 'ds-live-run-sse')).toHaveLength(2);

    // Advance well past LIVE_STATUS_POLL_MS — live/status.json must not be polled while SSE is open.
    await vi.advanceTimersByTimeAsync(LIVE_STATUS_POLL_MS * 3);
    await flush();
    expect(count(fetchImpl, '/live/status.json')).toBe(0);
  });

  it('falls back to live/status.json polling while SSE is reconnecting and suppresses it again upon reconnect', async () => {
    const mirror = makeMirror({ active: true });
    const fetchImpl = serveLayout(mirror);
    const created: FakeEventSource[] = [];

    await startFeed({
      fetchImpl,
      eventSourceFactory: (url, init) => {
        const source = new FakeEventSource(url, init);
        created.push(source);
        return source as unknown as EventSource;
      },
    });

    created[0]!.open();
    expect(evalStore.getState().streamTransport).toBe('sse');

    // Simulate transport drop -> switches to reconnecting and enables fallback live polling.
    created[0]!.fail();
    expect(evalStore.getState().streamConnection).toBe('reconnecting');
    expect(evalStore.getState().streamTransport).toBe('poll');

    await vi.advanceTimersByTimeAsync(LIVE_STATUS_POLL_MS);
    await flush();
    const pollsWhileDisconnected = count(fetchImpl, '/live/status.json');
    expect(pollsWhileDisconnected).toBeGreaterThan(0);

    // Reconnect succeeds -> back to SSE, no more live/status.json polls.
    const latest = created[created.length - 1]!;
    latest.open();
    expect(evalStore.getState().streamTransport).toBe('sse');
    expect(evalStore.getState().streamConnection).toBe('connected');

    await vi.advanceTimersByTimeAsync(LIVE_STATUS_POLL_MS * 2);
    await flush();
    expect(count(fetchImpl, '/live/status.json')).toBe(pollsWhileDisconnected);
  });

  it('restarts and clears loaded run bundles when an SSE snapshot reports a withdrawal digest change', async () => {
    const runId = 'run-sse-withdrawal';
    const datasetId = `ds-live-${runId}`;
    const bundle = buildRunBundle(runId, ['assign-1']);
    const mirror = makeMirror({
      recent: [{ ...settledRunRecord(runId, bundle.sha256, datasetId), lifecycle_state: 'running', assignment_bundle_sha256: undefined, sequence: 50 }],
      active: true,
      liveBundles: new Map([[runId, bundle.bytes]]),
    });
    const fetchImpl = serveLayout(mirror);
    vi.stubGlobal('fetch', fetchImpl);
    const created: FakeEventSource[] = [];

    await startFeed({
      fetchImpl,
      eventSourceFactory: (url, init) => {
        const source = new FakeEventSource(url, init);
        created.push(source);
        return source as unknown as EventSource;
      },
    });
    created[0]!.open();
    await loadRunAssignments(datasetId, runId);
    expect(evalStore.getAssignments(runId, datasetId)).toHaveLength(1);

    mirror.snapshot = { ...mirror.snapshot, withdrawal_digest: 'd'.repeat(64) };
    created[0]!.emit('snapshot', mirror.snapshot);
    await vi.waitFor(() => expect(evalStore.getState().currentSnapshot?.withdrawal_digest).toBe('d'.repeat(64)));
    expect(evalStore.getAssignments(runId, datasetId)).toEqual([]);
  });

  it('pauses SSE when hidden and resumes from the latest sequence when visible', async () => {
    const mirror = makeMirror({ active: true });
    const fetchImpl = serveLayout(mirror);
    const created: FakeEventSource[] = [];

    await startFeed({
      fetchImpl,
      eventSourceFactory: (url, init) => {
        const source = new FakeEventSource(url, init);
        created.push(source);
        return source as unknown as EventSource;
      },
    });
    created[0]!.open();
    created[0]!.emit('event', liveEventRecord(105, 'run-vis', 'asg-1', 'evt-105').payload, '105');
    expect(evalStore.getState().observedSequence).toBe(105);

    setVisibility('hidden');
    expect(created[0]!.readyState).toBe(2);

    setVisibility('visible');
    await flush();
    expect(created).toHaveLength(2);
    expect(created[1]!.url).toContain('since_id=105');
  });

  it('reloads pointer and read model when SSE reports a truncated replay or buffer overflow', async () => {
    const mirror = makeMirror({ active: true });
    const fetchImpl = serveLayout(mirror);
    const created: FakeEventSource[] = [];

    await startFeed({
      fetchImpl,
      eventSourceFactory: (url, init) => {
        const source = new FakeEventSource(url, init);
        created.push(source);
        return source as unknown as EventSource;
      },
    });
    created[0]!.open();

    mirror.snapshot = makeSnapshot({ high_water_sequence: 140, feed_chain_hash: '9'.repeat(64) });
    created[0]!.emit('truncated', { reason: 'replay limit reached' });
    await vi.waitFor(() => expect(evalStore.getState().observedSequence).toBe(140));
    expect(evalStore.getState().currentSnapshot?.feed_chain_hash).toBe('9'.repeat(64));
  });

  it('clears pendingSnapshot and leaves reconciling when a sequence hole steps observedSequence past high_water_sequence', async () => {
    const mirror = makeMirror({ active: true });
    const fetchImpl = serveLayout(mirror);
    const created: FakeEventSource[] = [];

    await startFeed({
      fetchImpl,
      eventSourceFactory: (url, init) => {
        const source = new FakeEventSource(url, init);
        created.push(source);
        return source as unknown as EventSource;
      },
    });
    created[0]!.open();

    // Snapshot announces seq 105 while store is at seq 100 -> enters reconciling.
    created[0]!.emit('snapshot', makeSnapshot({ high_water_sequence: 105, feed_chain_hash: '5'.repeat(64) }));
    expect(evalStore.isReconciling()).toBe(true);
    expect(evalStore.getState().pendingSnapshot?.high_water_sequence).toBe(105);

    // Record 105 was withdrawn (sequence hole); next live record arrives at seq 106.
    const ev106 = liveEventRecord(106, 'run-hole', 'asg-1', 'evt-106', 'Model role invoked · primary · tool-select-file-read');
    created[0]!.emit('event', ev106.payload, '106');

    expect(evalStore.getState().observedSequence).toBe(106);
    expect(evalStore.isReconciling()).toBe(false);
    expect(evalStore.getState().pendingSnapshot).toBeNull();
    expect(evalStore.getState().currentSnapshot?.high_water_sequence).toBe(105);
  });

  it('serializes onTruncated pointer polls through FeedPoller so pointer polls never overlap', async () => {
    const mirror = makeMirror({ active: true });
    const baseFetch = serveLayout(mirror);
    let inFlightPointers = 0;
    let maxConcurrentPointers = 0;
    let releaseFirstPointer: (() => void) | null = null;
    let pointerCalls = 0;

    const fetchImpl = vi.fn(async (input: Parameters<typeof fetch>[0]): Promise<Response> => {
      const path = new URL(String(input), 'https://mirror.example').pathname;
      if (path === '/pointer.json') {
        pointerCalls += 1;
        inFlightPointers += 1;
        maxConcurrentPointers = Math.max(maxConcurrentPointers, inFlightPointers);
        try {
          if (pointerCalls === 2) {
            await new Promise<void>((resolve) => { releaseFirstPointer = resolve; });
          }
          return await baseFetch(input);
        } finally {
          inFlightPointers -= 1;
        }
      }
      return baseFetch(input);
    });

    const created: FakeEventSource[] = [];
    await startFeed({
      fetchImpl,
      eventSourceFactory: (url, init) => {
        const source = new FakeEventSource(url, init);
        created.push(source);
        return source as unknown as EventSource;
      },
    });
    created[0]!.open();

    // Trigger two truncated events back-to-back while the first pointer poll is in flight.
    mirror.snapshot = makeSnapshot({ high_water_sequence: 150, feed_chain_hash: '6'.repeat(64) });
    created[0]!.emit('truncated', { reason: 'replay limit reached' });
    created[0]!.emit('truncated', { reason: 'slow consumer' });

    await vi.waitFor(() => expect(releaseFirstPointer).not.toBeNull());
    // Second pointer poll must be queued, not running concurrently.
    expect(inFlightPointers).toBe(1);
    expect(maxConcurrentPointers).toBe(1);

    releaseFirstPointer!();
    await vi.waitFor(() => expect(evalStore.getState().observedSequence).toBe(150));
    await flush();
    expect(maxConcurrentPointers).toBe(1);
    expect(pointerCalls).toBe(3);
  });

  it('preserves SSE records delivered while pollPointer is fetching an older read model', async () => {
    const mirror = makeMirror({ active: true });
    const baseFetch = serveLayout(mirror);
    let releaseReadModel: (() => void) | null = null;
    let readModelCalls = 0;

    const fetchImpl = vi.fn(async (input: Parameters<typeof fetch>[0]): Promise<Response> => {
      const path = new URL(String(input), 'https://mirror.example').pathname;
      if (path.startsWith('/read-model/')) {
        readModelCalls += 1;
        if (readModelCalls === 2) {
          const response = await baseFetch(input);
          await new Promise<void>((resolve) => { releaseReadModel = resolve; });
          return response;
        }
      }
      return baseFetch(input);
    });

    const created: FakeEventSource[] = [];
    await startFeed({
      fetchImpl,
      eventSourceFactory: (url, init) => {
        const source = new FakeEventSource(url, init);
        created.push(source);
        return source as unknown as EventSource;
      },
    });
    created[0]!.open();

    // Advance mirror read model to seq 500 and kick off a periodic pointer poll.
    mirror.snapshot = makeSnapshot({ high_water_sequence: 500, feed_chain_hash: '7'.repeat(64) });
    await vi.advanceTimersByTimeAsync(POINTER_POLL_MS);
    await vi.waitFor(() => expect(releaseReadModel).not.toBeNull());

    // While the read model at seq 500 is in flight, SSE delivers seq 501 and 502.
    const ev501 = liveEventRecord(501, 'run-race', 'asg-1', 'evt-501', 'Model role invoked · primary · tool-select-file-read');
    const ev502 = liveEventRecord(502, 'run-race', 'asg-2', 'evt-502', 'Model role invoked · primary · tool-select-file-read');
    created[0]!.emit('event', ev501.payload, '501');
    created[0]!.emit('event', ev502.payload, '502');
    expect(evalStore.getState().observedSequence).toBe(502);
    expect(evalStore.getEvents('run-race', 'ds-live-run-race')).toHaveLength(2);

    // Complete the read-model refresh at seq 500 -> 501 and 502 must be replayed, not dropped.
    releaseReadModel!();
    await vi.waitFor(() => expect(evalStore.getState().currentSnapshot?.high_water_sequence).toBe(500));
    expect(evalStore.getState().observedSequence).toBe(502);
    const preservedIds = evalStore.getEvents('run-race', 'ds-live-run-race').map((event) => event.event_id);
    expect(preservedIds).toEqual(['evt-501', 'evt-502']);

    // Subsequent SSE record 503 continues seamlessly.
    const ev503 = liveEventRecord(503, 'run-race', 'asg-3', 'evt-503', 'Model role invoked · primary · tool-select-file-read');
    created[0]!.emit('event', ev503.payload, '503');
    expect(evalStore.getState().observedSequence).toBe(503);
    expect(evalStore.getEvents('run-race', 'ds-live-run-race')).toHaveLength(3);
  });
});
