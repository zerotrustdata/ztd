// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Where the user is inside Evaluations, kept in the URL beside `view=eval` so a
// page can be reloaded, shared and left with the Back button.

export const EVAL_PAGES = [
  'overview',
  'runs',
  'campaigns',
  'missions',
  'techniques',
  'models',
  'suites',
  'formations',
  'rollouts',
  'training',
  'traces',
  'checks',
  'storage',
  'activity',
  'advanced',
] as const;

export type EvalPage = (typeof EVAL_PAGES)[number];

export interface EvalRoute {
  page: EvalPage;
  /** The open record: a run, campaign, mission, model, suite… */
  id?: string;
  /** The open case of a run. */
  caseId?: string;
  /** The run compared with the open one. */
  compareWith?: string;
}

export interface EvalSection {
  id: string;
  label: string;
  pages: readonly { page: EvalPage; label: string }[];
}

export const EVAL_SECTIONS: readonly EvalSection[] = [
  { id: 'overview', label: 'Overview', pages: [{ page: 'overview', label: 'Overview' }] },
  { id: 'runs', label: 'Runs', pages: [{ page: 'runs', label: 'Runs' }] },
  { id: 'campaigns', label: 'Campaigns', pages: [{ page: 'campaigns', label: 'Campaigns' }] },
  {
    id: 'red-team',
    label: 'Red team',
    pages: [
      { page: 'missions', label: 'Missions' },
      { page: 'techniques', label: 'Techniques' },
    ],
  },
  {
    id: 'library',
    label: 'Library',
    pages: [
      { page: 'models', label: 'Models' },
      { page: 'suites', label: 'Suites' },
      { page: 'formations', label: 'Formations' },
    ],
  },
  {
    id: 'automation',
    label: 'Automation',
    pages: [
      { page: 'rollouts', label: 'Rollouts' },
      { page: 'training', label: 'Training' },
    ],
  },
  {
    id: 'data',
    label: 'Data',
    pages: [
      { page: 'traces', label: 'Traces' },
      { page: 'checks', label: 'Checks' },
      { page: 'storage', label: 'Storage' },
    ],
  },
  { id: 'activity', label: 'Activity', pages: [{ page: 'activity', label: 'Activity' }] },
  { id: 'advanced', label: 'Advanced', pages: [{ page: 'advanced', label: 'All commands' }] },
];

export function sectionOf(page: EvalPage): EvalSection {
  return EVAL_SECTIONS.find((s) => s.pages.some((p) => p.page === page)) ?? EVAL_SECTIONS[0]!;
}

const PARAMS = { page: 'tab', id: 'id', caseId: 'case', compareWith: 'with' } as const;

/** The URL parameters this view owns, to drop when leaving it. */
export const EVAL_ROUTE_PARAMS: readonly string[] = Object.values(PARAMS);

export function parseEvalRoute(search: string): EvalRoute {
  const p = new URLSearchParams(search);
  const page = p.get(PARAMS.page) as EvalPage | null;
  if (!page || !EVAL_PAGES.includes(page)) return { page: 'overview' };
  const id = p.get(PARAMS.id) ?? undefined;
  return {
    page,
    id,
    caseId: id ? (p.get(PARAMS.caseId) ?? undefined) : undefined,
    compareWith: id ? (p.get(PARAMS.compareWith) ?? undefined) : undefined,
  };
}

/** Returns search with the evaluation parameters replaced by route's and everything else kept. */
export function evalSearch(search: string, route: EvalRoute): string {
  const p = new URLSearchParams(search);
  EVAL_ROUTE_PARAMS.forEach((name) => p.delete(name));
  p.set('view', 'eval');
  if (route.page !== 'overview') p.set(PARAMS.page, route.page);
  if (route.id) p.set(PARAMS.id, route.id);
  if (route.id && route.caseId) p.set(PARAMS.caseId, route.caseId);
  if (route.id && route.compareWith) p.set(PARAMS.compareWith, route.compareWith);
  return `?${p.toString()}`;
}
