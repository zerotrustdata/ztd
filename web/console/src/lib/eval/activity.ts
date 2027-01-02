// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Long-running evaluation work as the Activity page shows it: a title, the
// record it concerns and what it changes once it ends. The Gateway reports work
// by command key; this is the one place that key is turned into words.

import type { Topic } from './changes';
import type { EvalTaskSummary, EvalTaskStatus } from './gateway';
import type { EvalPage, EvalRoute } from './route';

export interface Activity {
  id: string;
  title: string;
  /** The record the work concerns, when it names one. */
  subject?: string;
  route: EvalRoute;
  status: EvalTaskStatus;
  startedAt: string;
  finishedAt?: string;
  durationMs: number;
  error?: string;
  /** What to re-read once the work ends. */
  topics: readonly Topic[];
}

interface ActivityKind {
  title: string;
  page: EvalPage;
  topics: (subject: string | undefined) => readonly Topic[];
  /** The first argument names the work's input, not a record on its page. */
  unlinked?: true;
}

const none = (): readonly Topic[] => [];
const runTopics = (id: string | undefined): readonly Topic[] => ['runs', 'campaigns', ...(id ? [`run:${id}` as const] : [])];

const KINDS: Record<string, ActivityKind> = {
  quickstart: { title: 'Quick run', page: 'runs', topics: () => runTopics(undefined) },
  'runs start': {
    title: 'Run campaign',
    page: 'campaigns',
    topics: (id) => ['runs', 'campaigns', ...(id ? [`campaign:${id}` as const] : [])],
  },
  'runs resume': { title: 'Resume run', page: 'runs', topics: runTopics },
  'runs repair': { title: 'Repair run', page: 'runs', topics: runTopics },
  'runs publish': { title: 'Publish', page: 'runs', topics: (id) => (id ? [`run:${id}`] : ['runs']) },
  'missions start': {
    title: 'Red team mission',
    page: 'missions',
    topics: (id) => ['missions', 'runs', 'campaigns', ...(id ? [`mission:${id}` as const, `campaign:${id}` as const] : [])],
  },
  'models pull': { title: 'Download models', page: 'models', topics: () => ['models'], unlinked: true },
  'models freeze': { title: 'Sync model registry', page: 'models', topics: () => ['models'] },
  'models train': { title: 'Train adapter', page: 'training', topics: () => ['training', 'models'], unlinked: true },
  'jobs pipelines run': { title: 'Training pipeline', page: 'training', topics: () => ['training', 'runs', 'campaigns', 'models'], unlinked: true },
  'jobs run': { title: 'Training job', page: 'training', topics: () => ['training', 'runs', 'campaigns', 'models'] },
  'jobs resume': { title: 'Resume training job', page: 'training', topics: () => ['training', 'runs', 'campaigns', 'models'] },
  'rollout run': { title: 'Rollout', page: 'rollouts', topics: () => ['rollouts', 'runs', 'campaigns'] },
  'rollout resume': { title: 'Resume rollout', page: 'rollouts', topics: () => ['rollouts', 'runs', 'campaigns'] },
  'gates inference': { title: 'Inference check', page: 'checks', topics: none },
  'gates probe': { title: 'Test prompt', page: 'checks', topics: none, unlinked: true },
  'conformance run': { title: 'Governance conformance', page: 'checks', topics: none },
  backup: { title: 'Back up evidence', page: 'storage', topics: () => ['backups'], unlinked: true },
  restore: {
    title: 'Restore backup',
    page: 'storage',
    topics: () => ['backups', 'runs', 'campaigns', 'missions', 'suites', 'models', 'training', 'rollouts'],
    unlinked: true,
  },
  export: { title: 'Export bundle', page: 'storage', topics: none, unlinked: true },
  import: { title: 'Import bundle', page: 'storage', topics: () => ['backups'], unlinked: true },
  compact: { title: 'Compact storage', page: 'storage', topics: () => ['backups'] },
};

export const ACTIVITY_KEYS: readonly string[] = Object.keys(KINDS);

export function toActivity(task: EvalTaskSummary): Activity {
  const kind = KINDS[task.command_key];
  const subject = task.args?.find((a) => a !== '');
  return {
    id: task.id,
    title: kind?.title ?? sentence(task.command_key),
    subject,
    route: kind ? { page: kind.page, id: kind.unlinked ? undefined : subject } : { page: 'activity' },
    status: task.status,
    startedAt: task.started_at,
    finishedAt: task.finished_at,
    durationMs: task.duration_ms,
    error: task.error,
    topics: kind?.topics(subject) ?? [],
  };
}

function sentence(key: string): string {
  const words = key.replace(/[-_]/g, ' ');
  return words.charAt(0).toUpperCase() + words.slice(1);
}

/** Turns the Gateway's error chain into a sentence for a person. */
export function readableError(message: string | undefined): string {
  const text = (message ?? '').trim().replace(/^(error:\s*)+/i, '');
  if (!text) return 'The Gateway did not say why.';
  // Go wraps errors outermost first, repeating the package name at each level.
  const parts = text.split(': ').filter((part) => !/^(evaluation|eval|cli|gateway)$/i.test(part.trim()));
  const readable = parts.join(': ') || text;
  return readable.charAt(0).toUpperCase() + readable.slice(1);
}
