// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  PublicSseStream,
  applyPublicRecord,
  createPublicMirrorState,
  parsePublicRuntimeConfig,
  reconcilePublicSnapshot,
} from '../src/public';

class FakeEventSource {
  onopen: ((event: Event) => void) | null = null;
  onmessage: ((event: MessageEvent) => void) | null = null;
  onerror: ((event: Event) => void) | null = null;
  readyState = 0;
  private readonly listeners = new Map<string, (event: MessageEvent) => void>();

  close(): void {
    this.readyState = 2;
  }

  addEventListener(type: string, listener: EventListenerOrEventListenerObject): void {
    this.listeners.set(type, listener as (event: MessageEvent) => void);
  }

  emit(type: string, data: unknown, lastEventId = ''): void {
    const event = new MessageEvent(type, { data: typeof data === 'string' ? data : JSON.stringify(data), lastEventId });
    this.listeners.get(type)?.(event);
  }
}

describe('public spectator SSE boundary', () => {
  afterEach(() => vi.useRealTimers());

  it('does not report native transport errors as malformed server sentinels', () => {
    const onError = vi.fn();
    const source = new FakeEventSource();
    const stream = new PublicSseStream({
      config: parsePublicRuntimeConfig({ schema_version: '1.0.0', mirror_origin: 'https://feed.example.com' }),
      source_id: 'deployment-a', callbacks: { onError },
      eventSourceFactory: () => source as unknown as EventSource,
    });
    stream.connect();
    source.emit('error', undefined);
    expect(onError).not.toHaveBeenCalled();
    stream.disconnect();
  });

  it('keeps exponential backoff when connections repeatedly open and fail immediately', () => {
    vi.useFakeTimers();
    const created: FakeEventSource[] = [];
    const stream = new PublicSseStream({
      config: parsePublicRuntimeConfig({ schema_version: '1.0.0', mirror_origin: 'https://feed.example.com' }),
      source_id: 'deployment-a', callbacks: {},
      eventSourceFactory: () => {
        const source = new FakeEventSource(); created.push(source);
        return source as unknown as EventSource;
      },
    });
    stream.connect();
    created[0].onopen?.(new Event('open'));
    created[0].onerror?.(new Event('error'));
    vi.advanceTimersByTime(1000);
    created[1].onopen?.(new Event('open'));
    created[1].onerror?.(new Event('error'));
    vi.advanceTimersByTime(1000);
    expect(created).toHaveLength(2);
    vi.advanceTimersByTime(1000);
    expect(created).toHaveLength(3);
    stream.disconnect();
  });

  it('ignores late errors from a source that has already been disconnected', () => {
    const onStateChange = vi.fn();
    const source = new FakeEventSource();
    const stream = new PublicSseStream({
      config: parsePublicRuntimeConfig({ schema_version: '1.0.0', mirror_origin: 'https://feed.example.com' }),
      source_id: 'deployment-a', callbacks: { onStateChange },
      eventSourceFactory: () => source as unknown as EventSource,
    });
    stream.connect();
    stream.disconnect();
    onStateChange.mockClear();
    source.onerror?.(new Event('error'));
    expect(onStateChange).not.toHaveBeenCalled();
  });

  it('opens the mirror stream without credentials and resumes from the observed sequence', () => {
    const created: Array<{ url: string; init: EventSourceInit | undefined; source: FakeEventSource }> = [];
    const stream = new PublicSseStream({
      config: parsePublicRuntimeConfig({ schema_version: '1.0.0', mirror_origin: 'https://feed.example.com' }),
      source_id: 'deployment-a',
      since_sequence: 7,
      callbacks: {},
      eventSourceFactory: (url, init) => {
        const source = new FakeEventSource();
        created.push({ url, init, source });
        return source as unknown as EventSource;
      },
    });

    stream.connect();

    expect(created[0].url).toBe('https://feed.example.com/stream?source=deployment-a&since_id=7');
    expect(created[0].init).toEqual({ withCredentials: false });
  });

  it('supports pausing and resuming from an advanced sequence', () => {
    const urls: string[] = [];
    const sources: FakeEventSource[] = [];
    const stream = new PublicSseStream({
      config: parsePublicRuntimeConfig({ schema_version: '1.0.0', mirror_origin: 'https://feed.example.com' }),
      source_id: 'deployment-a',
      since_sequence: 5,
      callbacks: {},
      eventSourceFactory: (url) => {
        const source = new FakeEventSource();
        urls.push(url);
        sources.push(source);
        return source as unknown as EventSource;
      },
    });

    stream.connect();
    expect(urls[0]).toBe('https://feed.example.com/stream?source=deployment-a&since_id=5');
    stream.pause();
    expect(sources[0].readyState).toBe(2);

    stream.setLastSequence(12);
    stream.connect();
    expect(urls[1]).toBe('https://feed.example.com/stream?source=deployment-a&since_id=12');
    stream.disconnect();
  });

  it('reconnects with backoff after transport errors', async () => {
    const created: FakeEventSource[] = [];
    const stream = new PublicSseStream({
      config: parsePublicRuntimeConfig({ schema_version: '1.0.0', mirror_origin: 'https://feed.example.com' }),
      source_id: 'deployment-a',
      since_sequence: 3,
      callbacks: {},
      eventSourceFactory: () => {
        const source = new FakeEventSource();
        created.push(source);
        return source as unknown as EventSource;
      },
    });

    stream.connect();
    expect(created).toHaveLength(1);
    created[0].onerror?.(new Event('error'));

    await new Promise((resolve) => setTimeout(resolve, 1100));
    expect(created).toHaveLength(2);
    expect(created[1].readyState).toBe(0);

    stream.disconnect();
    created[1].onerror?.(new Event('error'));
    await new Promise((resolve) => setTimeout(resolve, 1100));
    expect(created).toHaveLength(2);
  });

  it('reconciles records and seals their chain position with a snapshot', () => {
    let state = createPublicMirrorState();
    const source = new FakeEventSource();
    const stream = new PublicSseStream({
      config: parsePublicRuntimeConfig({ schema_version: '1.0.0', mirror_origin: 'https://feed.example.com' }),
      source_id: 'deployment-a',
      callbacks: {
        onRecord: (record) => { state = applyPublicRecord(state, record); },
        onSnapshot: (snapshot) => { state = reconcilePublicSnapshot(state, snapshot); },
      },
      eventSourceFactory: () => source as unknown as EventSource,
    });
    stream.connect();

    source.emit('projection', '{"campaign_id":"campaign-a"}', '1');
    source.emit('snapshot', {
      protocol_version: '1.0.0',
      source_id: 'deployment-a',
      high_water_sequence: 1,
      feed_chain_hash: '1'.repeat(64),
      batch_count: 1,
      generated_at: '2026-09-13T00:00:00Z',
      freshness: 'active',
    });

    expect(state.observed_sequence).toBe(1);
    expect(state.high_water_sequence).toBe(1);
    expect(state.feed_chain_hash).toBe('1'.repeat(64));
  });

  it('does not schedule a reconnect when onStateChange(reconnecting) calls pause()', () => {
    vi.useFakeTimers();
    const created: FakeEventSource[] = [];
    const states: string[] = [];
    let stream!: PublicSseStream;
    stream = new PublicSseStream({
      config: parsePublicRuntimeConfig({ schema_version: '1.0.0', mirror_origin: 'https://feed.example.com' }),
      source_id: 'deployment-a',
      callbacks: {
        onStateChange: (state) => {
          states.push(state);
          if (state === 'reconnecting') stream.pause();
        },
      },
      eventSourceFactory: () => {
        const source = new FakeEventSource();
        created.push(source);
        return source as unknown as EventSource;
      },
    });

    stream.connect();
    expect(created).toHaveLength(1);
    created[0].onerror?.(new Event('error'));
    expect(states).toEqual(['connecting', 'reconnecting', 'disconnected']);

    // Even after advancing past max reconnect backoff, no reconnect is attempted while paused.
    vi.advanceTimersByTime(60_000);
    expect(created).toHaveLength(1);

    // Calling connect() later clears paused and resumes cleanly.
    stream.connect();
    expect(created).toHaveLength(2);
    stream.disconnect();
  });
});
