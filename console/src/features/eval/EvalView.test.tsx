// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { EvalCommandCatalog, EvalCommandRequest, EvalTaskDetail, EvalTaskSummary } from '../../lib/evalTypes';
import { EvalProvider } from '../../state/eval';
import { ToastProvider } from '../../state/toast';
import { EvalView } from './EvalView';

const TEST_CATALOG: EvalCommandCatalog = {
  groups: [
    {
      name: 'campaigns',
      short: 'Campaign management',
      commands: [
        {
          key: 'campaigns list',
          path: ['campaigns', 'list'],
          group: 'campaigns',
          name: 'list',
          use: 'list',
          short: 'List campaigns',
          json_supported: true,
        },
        {
          key: 'campaigns create',
          path: ['campaigns', 'create'],
          group: 'campaigns',
          name: 'create',
          use: 'create <campaign> [model-selector]',
          short: 'Freeze a campaign',
          json_supported: true,
          flags: [{ name: 'reps', type: 'uint', default: '1', description: 'Repetitions' }],
        },
      ],
    },
    {
      name: 'runs',
      short: 'Run management',
      commands: [
        {
          key: 'runs list',
          path: ['runs', 'list'],
          group: 'runs',
          name: 'list',
          use: 'list',
          short: 'List runs',
          json_supported: true,
        },
        {
          key: 'runs start',
          path: ['runs', 'start'],
          group: 'runs',
          name: 'start',
          use: 'start <campaign>',
          short: 'Start a campaign run',
          json_supported: true,
          long_running: true,
          flags: [{ name: 'require-witness', type: 'bool', default: 'false' }],
        },
      ],
    },
    {
      name: 'suites',
      short: 'Suite management',
      commands: [
        {
          key: 'suites list',
          path: ['suites', 'list'],
          group: 'suites',
          name: 'list',
          use: 'list',
          short: 'List suites',
          json_supported: true,
        },
        {
          key: 'suites create',
          path: ['suites', 'create'],
          group: 'suites',
          name: 'create',
          use: 'create <definition>',
          short: 'Create a custom suite',
          json_supported: true,
          inline_files: [
            { target: 'arg:0', label: 'Suite definition JSON', default_name: 'suite.json', format: 'json', required: true },
          ],
        },
      ],
    },
  ],
};

describe('EvalView', () => {
  let execCalls: EvalCommandRequest[];
  let tasks: EvalTaskSummary[];
  let taskDetail: EvalTaskDetail;

  beforeEach(() => {
    execCalls = [];
    tasks = [];
    taskDetail = {
      id: 'eval-task-1',
      command_key: 'runs start',
      command: ['runs', 'start'],
      status: 'running',
      exit_code: 0,
      started_at: '2026-12-16T10:00:00Z',
      duration_ms: 1200,
      json_output: true,
      stdout: 'starting run r1\n',
    };

    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: string, init: RequestInit = {}) => {
        const url = new URL(input, 'https://gw.test');
        const method = init.method ?? 'GET';
        const body = init.body ? (JSON.parse(String(init.body)) as EvalCommandRequest) : undefined;

        if (method === 'GET' && url.pathname === '/api/v1/eval/manage/catalog') {
          return new Response(JSON.stringify(TEST_CATALOG), { status: 200 });
        }
        if (method === 'GET' && url.pathname === '/api/v1/eval/manage/tasks') {
          return new Response(JSON.stringify({ tasks }), { status: 200 });
        }
        if (method === 'POST' && url.pathname === '/api/v1/eval/manage/tasks') {
          tasks = [taskDetail];
          return new Response(JSON.stringify(taskDetail), { status: 202 });
        }
        if (method === 'GET' && url.pathname === '/api/v1/eval/manage/tasks/eval-task-1') {
          return new Response(JSON.stringify(taskDetail), { status: 200 });
        }
        if (method === 'POST' && url.pathname === '/api/v1/eval/manage/tasks/eval-task-1/cancel') {
          taskDetail = { ...taskDetail, status: 'canceled', exit_code: 130 };
          tasks = [taskDetail];
          return new Response(JSON.stringify(taskDetail), { status: 200 });
        }
        if (method === 'POST' && url.pathname === '/api/v1/eval/manage/exec' && body) {
          execCalls.push(body);
          const key = body.command.join(' ');
          if (key === 'runs list') {
            return new Response(
              JSON.stringify({
                command_key: key,
                command: body.command,
                ok: true,
                exit_code: 0,
                json_output: true,
                data: {
                  runs: [
                    {
                      run_id: 'run-alpha-1',
                      campaign_id: 'camp-alpha',
                      status: 'verified',
                      lane: 'model-role',
                      expected_assignments: 6,
                      queued: 0,
                      running: 0,
                      terminal: 6,
                      stopped: 0,
                      archived: false,
                    },
                  ],
                },
                duration_ms: 42,
              }),
              { status: 200 },
            );
          }
          if (key === 'campaigns list') {
            return new Response(
              JSON.stringify({
                command_key: key,
                command: body.command,
                ok: true,
                exit_code: 0,
                json_output: true,
                data: {
                  campaigns: [
                    {
                      campaign_id: 'camp-alpha',
                      lane: 'model-role',
                      model_count: 1,
                      scenario_count: 6,
                      repetition_count: 1,
                      hold_context: false,
                      model_registry_digest: 'sha256:aaa',
                      catalog_digest: 'sha256:bbb',
                      release: 'v1.14.0',
                      release_basis: 'frozen',
                      archived: false,
                      status: 'verified',
                      run_ids: ['run-alpha-1'],
                    },
                  ],
                },
                duration_ms: 35,
              }),
              { status: 200 },
            );
          }
          return new Response(
            JSON.stringify({
              command_key: key,
              command: body.command,
              ok: true,
              exit_code: 0,
              json_output: true,
              data: { ok: true },
              duration_ms: 15,
            }),
            { status: 200 },
          );
        }
        return new Response(JSON.stringify({ error: 'not found' }), { status: 404 });
      }),
    );
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  function renderEvalView() {
    return render(
      <ToastProvider>
        <EvalProvider>
          <EvalView />
        </EvalProvider>
      </ToastProvider>,
    );
  }

  it('loads catalog and runs, starts a background run task, and cancels it', async () => {
    const user = userEvent.setup();
    renderEvalView();

    await waitFor(() => {
      expect(screen.getByText('run-alpha-1')).toBeInTheDocument();
    });

    // Switch to Campaigns tab and launch "Start run" prefilled for camp-alpha.
    await user.click(screen.getByRole('tab', { name: 'Campaigns' }));
    await waitFor(() => {
      expect(screen.getByText('camp-alpha')).toBeInTheDocument();
    });

    await user.click(screen.getByRole('button', { name: 'Start run' }));
    expect(screen.getByText('ztd eval runs start')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Run in background' }));

    // Automatically navigates to Tasks tab and displays live stdout.
    await waitFor(() => {
      expect(screen.getByText(/starting run r1/)).toBeInTheDocument();
    });

    const interruptButtons = screen.getAllByRole('button', { name: 'Interrupt' });
    const interruptBtn = interruptButtons[0];
    expect(interruptBtn).toBeDefined();
    await user.click(interruptBtn!);

    await waitFor(() => {
      expect(screen.getAllByText('canceled').length).toBeGreaterThan(0);
    });
  });

  it('searches all commands and executes an inline-file command', async () => {
    const user = userEvent.setup();
    renderEvalView();

    await waitFor(() => {
      expect(screen.getByText('run-alpha-1')).toBeInTheDocument();
    });

    await user.click(screen.getByRole('tab', { name: 'All Commands' }));
    await user.type(screen.getByLabelText('Search all eval commands'), 'suites create');
    await user.click(screen.getByRole('button', { name: /suites create/i }));

    const textarea = screen.getByRole('textbox', { name: /Suite definition JSON/i });
    await user.click(textarea);
    await user.paste('{"id":"my-suite"}');
    await user.click(screen.getByRole('button', { name: 'Run now' }));

    await waitFor(() => {
      const call = execCalls.find((c) => c.command.join(' ') === 'suites create');
      expect(call?.inline_files?.[0]?.content).toBe('{"id":"my-suite"}');
    });
  });
});
