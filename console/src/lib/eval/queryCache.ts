// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// Evaluation reads held in memory. A screen shows the last answer while a newer
// one loads, two screens showing the same thing share one request, and nothing
// is re-read until a change names one of its topics. There is no timer: changes
// come from the console's own actions and the Gateway's event stream.

import type { Topic } from './changes';
import type { EvalQuery } from './queries';

export interface QueryState<T> {
  data?: T;
  error?: string;
  /** A request for this read is in flight. */
  loading: boolean;
}

interface Entry {
  query: EvalQuery<unknown>;
  state: QueryState<unknown>;
  listeners: Set<() => void>;
  stale: boolean;
  /** Changed again while its request was in flight. */
  dirty: boolean;
}

// Reads nobody is looking at that are kept for going back to.
const MAX_IDLE_ENTRIES = 60;

const IDLE: QueryState<never> = { loading: false };

export type Fetch = <T>(query: EvalQuery<T>) => Promise<T>;

export class QueryCache {
  private readonly entries = new Map<string, Entry>();

  constructor(private readonly fetch: Fetch) {}

  getSnapshot<T>(query: EvalQuery<T> | null): QueryState<T> {
    if (!query) return IDLE;
    return (this.entries.get(query.key)?.state as QueryState<T> | undefined) ?? IDLE;
  }

  /** Watches a read, requesting it when nothing current is held. */
  subscribe<T>(query: EvalQuery<T>, listener: () => void): () => void {
    let entry = this.entries.get(query.key);
    if (!entry) {
      entry = { query, state: IDLE, listeners: new Set(), stale: true, dirty: false };
      this.entries.set(query.key, entry);
    }
    entry.listeners.add(listener);
    if (entry.stale && !entry.state.loading) void this.load(entry);
    const held = entry;
    return () => {
      held.listeners.delete(listener);
      if (held.listeners.size === 0) {
        // Re-insert so eviction drops the least recently watched first.
        if (this.entries.get(held.query.key) === held) {
          this.entries.delete(held.query.key);
          this.entries.set(held.query.key, held);
        }
        this.evict();
      }
    };
  }

  /** Re-reads what is on screen under any of these topics, and the rest when next shown. */
  invalidate(topics: readonly Topic[]): void {
    if (topics.length === 0) return;
    const changed = new Set(topics);
    this.markStale((entry) => entry.query.topics.some((t) => changed.has(t)));
  }

  invalidateAll(): void {
    this.markStale(() => true);
  }

  refresh<T>(query: EvalQuery<T>): void {
    this.markStale((entry) => entry.query.key === query.key);
  }

  /** Applies a known change to held data without a request. */
  update<T>(query: EvalQuery<T>, apply: (data: T) => T): void {
    const entry = this.entries.get(query.key);
    if (!entry || entry.state.data === undefined) return;
    const next = apply(entry.state.data as T);
    if (next !== entry.state.data) this.publish(entry, { ...entry.state, data: next });
  }

  private markStale(match: (entry: Entry) => boolean): void {
    for (const entry of this.entries.values()) {
      if (!match(entry)) continue;
      entry.stale = true;
      if (entry.state.loading) entry.dirty = true;
      else if (entry.listeners.size > 0) void this.load(entry);
    }
  }

  private async load(entry: Entry): Promise<void> {
    this.publish(entry, { ...entry.state, loading: true });
    try {
      const data = await this.fetch(entry.query);
      entry.stale = false;
      this.publish(entry, { data, loading: false });
    } catch (err) {
      // Held data stays on screen beside the error. The read stays stale, so it
      // is tried again when next shown or changed, never on a loop.
      entry.stale = true;
      this.publish(entry, {
        data: entry.state.data,
        error: err instanceof Error ? err.message : String(err),
        loading: false,
      });
    }
    if (entry.dirty) {
      entry.dirty = false;
      entry.stale = true;
      if (entry.listeners.size > 0) void this.load(entry);
    }
  }

  private publish(entry: Entry, state: QueryState<unknown>): void {
    entry.state = state;
    entry.listeners.forEach((l) => l());
  }

  private evict(): void {
    let idle = 0;
    for (const entry of this.entries.values()) if (entry.listeners.size === 0) idle += 1;
    for (const [key, entry] of this.entries) {
      if (idle <= MAX_IDLE_ENTRIES) return;
      if (entry.listeners.size > 0 || entry.state.loading) continue;
      this.entries.delete(key);
      idle -= 1;
    }
  }
}
