// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Drives the Evaluations screens in the real App against a fake Gateway whose
// evaluation answers were recorded from a sandbox Gateway (testdata.json).

import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { App } from '../../App';
import type { EvalCommandRequest } from '../../lib/eval/gateway';
import { SessionProvider } from '../../state/session';
import { ToastProvider } from '../../state/toast';
import data from './testdata.json';

const RUN = 'smoke-toy-keyword-1798301561';

type Exec = (req: EvalCommandRequest) => unknown;
interface Call {
  method: string;
  path: string;
  body: unknown;
}

let calls: Call[];
let execs: EvalCommandRequest[];
let tasks: Record<string, unknown>[];
let execOverride: Exec | null;

const ok = (req: EvalCommandRequest, payload: unknown) => ({
  command_key: req.command.join(' '),
  command: req.command,
  ok: true,
  exit_code: 0,
  json_output: true,
  data: payload,
  duration_ms: 1,
});

const flag = (req: EvalCommandRequest, name: string) => req.flags?.find((f) => f.name === name);

function answer(req: EvalCommandRequest): unknown {
  if (execOverride) {
    const out = execOverride(req);
    if (out !== undefined) return out;
  }
  const key = req.command.join(' ');
  switch (key) {
    case 'runs list':
      return ok(req, { runs: data.runs });
    case 'runs show':
      return ok(req, data.run);
    case 'runs assignments':
      if (flag(req, 'brief')) return ok(req, { assignments: data.cases });
      return ok(req, {
        assignments: [flag(req, 'assignment')?.value === data.caseUnscored.assignment_id ? data.caseUnscored : data.caseFail],
      });
    case 'runs trace':
      return ok(req, { transcripts: [data.transcript] });
    case 'runs verify':
      return ok(req, { run_id: RUN, complete: true, expected_cells: 29, scheduled_assignments: 29, terminal: 29 });
    case 'campaigns list':
      return ok(req, { campaigns: data.campaigns });
    case 'models list':
      return ok(req, { variants: data.models });
    case 'suites list':
      return ok(req, { suites: data.suites });
    case 'campaigns create':
      return ok(req, { campaign_id: req.args?.[0] });
    default:
      return { ...ok(req, undefined), ok: false, exit_code: 1, error: `Error: evaluation: ${key}: not faked` };
  }
}

class FakeEventSource {
  static last: FakeEventSource | null = null;
  onopen: (() => void) | null = null;
  onerror: (() => void) | null = null;
  onmessage: ((m: MessageEvent<string>) => void) | null = null;
  constructor() {
    FakeEventSource.last = this;
  }
  close() {}
  push(type: string, data: Record<string, unknown>) {
    this.onmessage?.({ data: JSON.stringify({ user_id: 'u1', web_session_id: 'ws1', event: { type, data } }), lastEventId: '0' } as MessageEvent<string>);
  }
}

beforeEach(() => {
  calls = [];
  execs = [];
  tasks = [];
  execOverride = null;
  window.history.replaceState(null, '', '/console/?view=eval');
  vi.stubGlobal('EventSource', FakeEventSource);
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {});
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: string, init: RequestInit = {}) => {
      const url = new URL(input, 'https://gw.test');
      const method = init.method ?? 'GET';
      const body = init.body ? JSON.parse(String(init.body)) : undefined;
      calls.push({ method, path: url.pathname, body });
      const json = (status: number, payload: unknown) =>
        new Response(JSON.stringify(payload), { status, headers: { 'Content-Type': 'application/json' } });
      switch (`${method} ${url.pathname}`) {
        case 'GET /api/v1/auth/bootstrap/status':
          return json(200, { bootstrapped: true });
        case 'GET /api/v1/health':
          return json(200, { version: 'v1.18.0' });
        case 'GET /api/v1/users/me':
          return json(200, { success: true, user: { id: 'u1' } });
        case 'GET /api/v1/auth/sessions/me':
          return json(200, { success: true, user_id: 'u1', web_session_id: 'ws1' });
        case 'GET /api/v1/operators':
          return json(200, {
            success: true,
            operators: [{ id: 'embedded-operator', user_id: 'u1', status: 'active', operator_type: 'embedded', operator_capabilities: ['data', 'inference'] }],
          });
        case 'GET /api/v1/approvals':
          return json(200, { transactions: null });
        case 'GET /api/v1/auth/platform-enrollments/pending':
          return json(200, { requests: [] });
        case 'GET /api/v1/eval/manage/catalog':
          return json(200, { groups: [] });
        case 'GET /api/v1/eval/manage/tasks':
          return json(200, { tasks });
        case 'POST /api/v1/eval/manage/tasks': {
          const t = { id: `t${tasks.length + 1}`, command_key: body.command.join(' '), command: body.command, args: body.args, status: 'running', exit_code: 0, started_at: '2026-12-26T16:00:00Z', duration_ms: 0 };
          tasks = [t, ...tasks];
          execs.push(body);
          return json(202, t);
        }
        case 'POST /api/v1/eval/manage/exec':
          execs.push(body);
          return json(200, answer(body));
        default: {
          if (method === 'GET' && url.pathname.startsWith('/api/v1/eval/manage/tasks/')) {
            const id = url.pathname.slice('/api/v1/eval/manage/tasks/'.length);
            const found = tasks.find((t) => t.id === id);
            return found ? json(200, found) : json(404, { error: 'not found' });
          }
          return json(404, { error: 'not found' });
        }
      }
    }),
  );
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

function renderApp() {
  return render(
    <ToastProvider>
      <SessionProvider>
        <App intent={{}} />
      </SessionProvider>
    </ToastProvider>,
  );
}

describe('Evaluations overview', () => {
  it('summarizes runs and readiness, and starts a private quick run', async () => {
    const user = userEvent.setup();
    renderApp();
    expect(await screen.findByRole('heading', { name: 'Evaluations' })).toBeInTheDocument();
    await waitFor(() => expect(screen.getAllByRole('link', { name: RUN }).length).toBeGreaterThan(0));
    expect(screen.getByText('An active Operator serves models.')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Run' }));
    await waitFor(() => expect(execs.some((r) => r.command.join(' ') === 'quickstart')).toBe(true));
    const qs = execs.find((r) => r.command.join(' ') === 'quickstart')!;
    expect(qs.flags).toEqual(expect.arrayContaining([{ name: 'model', value: 'toy-echo:1m' }, { name: 'publish', bool: false }]));
    await waitFor(() => expect(window.location.search).toContain('tab=activity'));
  });

  it('explains a missing Gateway CLI identity instead of the raw error', async () => {
    tasks = [
      {
        id: 't1',
        command_key: 'quickstart',
        command: ['quickstart'],
        status: 'failed',
        exit_code: 1,
        started_at: '2026-12-26T16:00:00Z',
        duration_ms: 40,
        error: 'Error: evaluation: runs start: evaluation: load CLI identity: not authenticated: local CLI credentials are absent',
      },
    ];
    renderApp();
    expect(await screen.findByText('The Gateway host needs a CLI identity to run evaluations.')).toBeInTheDocument();
    expect(screen.getByText('./ztd login cli')).toBeInTheDocument();
  });
});

describe('run results', () => {
  it('opens a run, filters failures, opens a case with its checks and transcript, and keeps the place in the URL', async () => {
    const user = userEvent.setup();
    window.history.replaceState(null, '', `/console/?view=eval&tab=runs&id=${RUN}`);
    renderApp();
    expect(await screen.findByRole('heading', { name: 'Results' })).toBeInTheDocument();
    const stats = within(document.querySelector('.ev-stats') as HTMLElement);
    expect(stats.getByText('Failed').nextSibling?.textContent).toBe('15');
    expect(stats.getByText('Unscored').nextSibling?.textContent).toBe('14');

    const heads = [...document.querySelectorAll('.ev-matrix thead th')].slice(1).map((th) => th.textContent);
    expect(heads[0]).toMatch(/primary/);
    expect(heads[1]).toMatch(/assistant/);
    expect(document.querySelectorAll('.ev-matrix tbody tr')).toHaveLength(13);

    await user.click(screen.getByRole('button', { name: 'Failures' }));
    expect(document.querySelectorAll('.ev-matrix tbody tr').length).toBeLessThan(13);
    await user.click(screen.getByRole('button', { name: 'All scenarios' }));

    await user.click(document.querySelector(`a.ev-chip-fail[href*="${data.caseFail.assignment_id}"]`) as HTMLElement);
    expect(await screen.findByRole('heading', { name: 'Checks' })).toBeInTheDocument();
    expect(window.location.search).toContain(`case=${data.caseFail.assignment_id}`);
    expect(screen.getByText('scenario-content')).toBeInTheDocument();
    expect(await screen.findByText(/The primary owns this/)).toBeInTheDocument();

    await user.click(document.querySelector(`a.ev-chip-unscored[href*="${data.caseUnscored.assignment_id}"]`) as HTMLElement);
    expect(await screen.findByText(/Why it is unscored/)).toBeInTheDocument();
    expect(screen.getByText(/tool-call probe did not return/)).toBeInTheDocument();
  });

  it('reads every run with archived ones included and filters by text', async () => {
    const user = userEvent.setup();
    window.history.replaceState(null, '', '/console/?view=eval&tab=runs');
    renderApp();
    await screen.findByRole('heading', { name: 'Runs' });
    await waitFor(() => expect(screen.getAllByRole('row').length).toBe(data.runs.length + 1));
    expect(execs.find((r) => r.command.join(' ') === 'runs list')?.flags).toEqual([{ name: 'archived', bool: true }]);
    await user.type(screen.getByRole('searchbox', { name: 'Filter runs' }), 'terse');
    expect(screen.getAllByRole('row').length).toBe(data.runs.filter((r) => r.run_id.includes('terse')).length + 1);
  });
});

describe('campaigns', () => {
  it('creates a campaign with an explicit judge and starts a private, verified run', async () => {
    const user = userEvent.setup();
    window.history.replaceState(null, '', '/console/?view=eval&tab=campaigns');
    renderApp();
    await user.click(await screen.findByRole('button', { name: 'New campaign' }));
    await user.type(screen.getByLabelText('Name'), 'ui-check');
    await waitFor(() => expect((screen.getByLabelText('Model') as HTMLSelectElement).options.length).toBe(data.models.length));
    await user.selectOptions(screen.getByLabelText('Model'), 'toy-terse:1m');
    await waitFor(() => expect((screen.getByLabelText('Suite') as HTMLSelectElement).options.length).toBe(data.suites.length));
    await user.selectOptions(screen.getByLabelText('Suite'), 'smoke-suite');
    await user.click(screen.getByRole('button', { name: 'Create and run' }));

    await waitFor(() => expect(execs.some((r) => r.command.join(' ') === 'runs start')).toBe(true));
    const create = execs.find((r) => r.command.join(' ') === 'campaigns create')!;
    expect(create.args).toEqual(['ui-check', 'toy-terse:1m']);
    // The Gateway's own default judge is rarely frozen, so the form always names one.
    expect(create.flags).toEqual(expect.arrayContaining([{ name: 'suite', value: 'smoke-suite' }, { name: 'judge', value: 'toy-terse:1m' }]));
    const start = execs.find((r) => r.command.join(' ') === 'runs start')!;
    expect(start.args).toEqual(['ui-check']);
    expect(start.flags).toEqual(expect.arrayContaining([{ name: 'publish', bool: false }, { name: 'verify', bool: true }]));
  });

  it('shows why a campaign could not be created, next to the form', async () => {
    execOverride = (req) =>
      req.command.join(' ') === 'campaigns create'
        ? { ...ok(req, undefined), ok: false, exit_code: 1, error: 'Error: evaluation: campaigns create: campaign "ui-check" already exists' }
        : undefined;
    const user = userEvent.setup();
    window.history.replaceState(null, '', '/console/?view=eval&tab=campaigns');
    renderApp();
    await user.click(await screen.findByRole('button', { name: 'New campaign' }));
    await user.type(screen.getByLabelText('Name'), 'ui-check');
    await waitFor(() => expect((screen.getByLabelText('Suite') as HTMLSelectElement).options.length).toBeGreaterThan(0));
    await user.click(screen.getByRole('button', { name: 'Create only' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('already exists');
    expect(execs.some((r) => r.command.join(' ') === 'runs start')).toBe(false);
  });
});

describe('activity output', () => {
  it('reloads running task output on evaluations.changed SSE events without polling', async () => {
    tasks = [
      {
        id: 't-live',
        command_key: 'models freeze',
        command: ['models', 'freeze'],
        status: 'running',
        exit_code: 0,
        started_at: '2026-12-26T16:00:00Z',
        duration_ms: 0,
        stdout: 'line 1\n',
      },
    ];
    const user = userEvent.setup();
    window.history.replaceState(null, '', '/console/?view=eval&tab=activity');
    renderApp();

    await user.click(await screen.findByRole('button', { name: 'Output' }));
    expect(await screen.findByText('line 1')).toBeInTheDocument();

    tasks = [{ ...tasks[0], stdout: 'line 1\nline 2\n' }];
    FakeEventSource.last?.push('ztd.v1.platform.evaluations.changed', { subject: 'tasks', task_id: 't-live' });
    expect(await screen.findByText(/line 2/)).toBeInTheDocument();
  });
});
