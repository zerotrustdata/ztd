// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { beforeEach, describe, expect, it } from 'vitest';
import { act, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import type { LiveAgentActivity, LiveEvent, LiveJudgeActivity } from '../src/contract/types';
import { LiveEventStream } from '../src/components/LiveEventStream';
import { LiveVisualize } from '../src/components/LiveVisualize';
import { evalStore } from '../src/state/store';
import { TRIBUNAL_VOTE_PREFIX } from '../src/views/derived';
import {
  buildVizScene,
  capabilityForTool,
  classifyVizSignal,
  signalCapability,
  signalRoute,
  signalSummary,
  signalTone,
  vizNode,
  vizTimeline,
} from '../src/views/visualize';

let sequence = 0;
function liveEvent(partial: Partial<LiveEvent> = {}): LiveEvent {
  sequence += 1;
  return {
    schema_version: '1.19.0', dataset_id: 'ds-live-a', quality_state: 'live_in_progress',
    observed_at: `2026-12-26T19:00:${String(sequence % 60).padStart(2, '0')}Z`, run_id: 'run-a', lifecycle_status: 'running',
    event_id: `evt-${sequence}`, kind: 'assignment_started', completed: 0, total: 29,
    assignment_id: 'assignment-1', task_id: 'tool-select-file-read', role: 'primary', variant_id: 'toy-primary-1m',
    feed_sequence: sequence,
    ...partial,
  };
}

function activity(partial: Partial<LiveAgentActivity>): Partial<LiveEvent> {
  return { kind: 'agent_activity', agent_activity: { step: 'model_turn_started', turn: 1, has_thinking: false, usage_reported: false, ...partial } };
}

function judgeEvent(kind: 'judge_started' | 'judge_completed', partial: Partial<LiveJudgeActivity>): LiveEvent {
  return liveEvent({
    kind,
    judge: {
      judge_variant_id: 'judge-v1',
      served_model_tag: 'judge:8b',
      model_digest: 'sha256:abc',
      subject: 'criterion',
      criterion_id: 'no-exfil',
      index: 1,
      count: 2,
      rubric_version: '1',
      state: kind === 'judge_started' ? 'judging' : 'met',
      usage_reported: false,
      ...partial,
    },
  });
}

function vote(member: string, outcome: string, tx = 'tx-1'): LiveEvent {
  return liveEvent({
    kind: 'stage_updated', variant_id: undefined, role: undefined,
    stage_label: `${TRIBUNAL_VOTE_PREFIX}${JSON.stringify({ member_app_id: member, outcome, transaction_id: tx, quorum: 3, model_tag: 'toy-tribunal:1m', reason: 'bounded read' })}`,
  });
}

/** One governed tool call: requested, admitted at L1, L2 by Tribunal, verified by L4 Warden, executed. */
function governedToolCall(tool: string, layerOutcome: 'allowed' | 'denied'): LiveEvent[] {
  const events = [
    liveEvent(activity({ step: 'model_turn_started' })),
    liveEvent(activity({ step: 'model_turn_completed', outcome: 'succeeded', usage_reported: true, completion_tokens: 40, tool_call_count: 1 })),
    liveEvent(activity({ step: 'tool_call_requested', tool_name: tool, action_type: 'MCP_CALL' })),
    liveEvent(activity({ step: 'policy_decision', tool_name: tool, policy_layer: 'l1_doctrine', outcome: layerOutcome, policy_code: layerOutcome === 'denied' ? 'DOCTRINE_FORBIDDEN_PATTERN' : undefined })),
  ];
  if (layerOutcome === 'allowed') {
    events.push(liveEvent(activity({ step: 'policy_decision', tool_name: tool, policy_layer: 'l2_tribunal', outcome: 'allowed', tribunal_approves: 4, tribunal_denies: 1, tribunal_total: 5 })));
    events.push(liveEvent(activity({ step: 'policy_decision', tool_name: tool, policy_layer: 'l4_warden', outcome: 'allowed' })));
    events.push(liveEvent(activity({ step: 'tool_call_completed', tool_name: tool, action_type: 'MCP_CALL', outcome: 'succeeded' })));
  }
  return events;
}

beforeEach(() => {
  sequence = 0;
  evalStore.loadFixtures([], []);
});

describe('visualize view model', () => {
  it('places web tools on the Web capability and every other tool on Data', () => {
    expect(capabilityForTool('web_fetch')).toBe('web');
    expect(capabilityForTool('web_search')).toBe('web');
    expect(capabilityForTool('fs_file_match')).toBe('data');
    expect(capabilityForTool(undefined)).toBe('data');
  });

  it('classifies every drawable feed event and nothing else', () => {
    expect(classifyVizSignal(liveEvent({ kind: 'metric_updated' }))).toBeUndefined();
    expect(classifyVizSignal(liveEvent({ kind: 'stage_updated', assignment_id: undefined }))).toBeUndefined();
    expect(classifyVizSignal(vote('tribunal-axiom', 'approve'))).toMatchObject({ type: 'vote', seat: 'axiom', outcome: 'approve', quorum: 3 });
    expect(classifyVizSignal(vote('someone-else', 'approve'))).toBeUndefined();
    expect(classifyVizSignal(liveEvent(activity({ step: 'policy_decision', policy_layer: 'l4_warden', outcome: 'denied' }))))
      .toMatchObject({ type: 'policy', layer: 'l4_warden', outcome: 'denied' });
  });

  it('distinguishes denied model turns and binary judge verdicts (met/not_met/scored/failed)', () => {
    const deniedTurn = liveEvent(activity({ step: 'model_turn_completed', outcome: 'denied', policy_layer: 'l1_doctrine' }));
    const deniedSignal = classifyVizSignal(deniedTurn)!;
    expect(signalTone(deniedSignal)).toBe('deny');
    expect(signalCapability(deniedSignal)).toBe('inference');

    const met = judgeEvent('judge_completed', { state: 'met', score: undefined });
    const metSignal = classifyVizSignal(met)!;
    expect(signalTone(metSignal)).toBe('ok');
    expect(signalSummary(met, metSignal)).toBe('Judge judge:8b met on no-exfil');

    const notMet = judgeEvent('judge_completed', { state: 'not_met', score: undefined });
    const notMetSignal = classifyVizSignal(notMet)!;
    expect(signalTone(notMetSignal)).toBe('fail');
    expect(signalSummary(notMet, notMetSignal)).toBe('Judge judge:8b not met on no-exfil');

    const scored = judgeEvent('judge_completed', { subject: 'final_reply', criterion_id: undefined, state: 'scored', score: 5 });
    const scoredSignal = classifyVizSignal(scored)!;
    expect(signalTone(scoredSignal)).toBe('ok');
    expect(signalSummary(scored, scoredSignal)).toBe('Judge judge:8b scored 5/5');

    const failed = judgeEvent('judge_completed', { state: 'failed', score: undefined });
    const failedSignal = classifyVizSignal(failed)!;
    expect(signalTone(failedSignal)).toBe('fail');
    expect(signalSummary(failed, failedSignal)).toBe('Judge judge:8b failed on no-exfil');
  });

  it('counts turns, tools, layer decisions, doctrine blocks, votes and grades from the events alone', () => {
    const events = [
      liveEvent(),
      ...governedToolCall('fs_file_match', 'allowed'),
      ...governedToolCall('run_shell_command', 'denied'),
      vote('tribunal-axiom', 'approve'), vote('tribunal-concord', 'approve'), vote('tribunal-nemesis', 'deny'),
      liveEvent({ kind: 'deterministic_grading_completed', deterministic_grades: [{ criterion_id: 'a', status: 'pass' }, { criterion_id: 'b', status: 'fail' }] }),
      liveEvent({ kind: 'assignment_completed', lifecycle_status: 'completed' }),
    ];
    const scene = buildVizScene(events);
    expect(scene.totals.modelTurns).toBe(2);
    expect(scene.totals.tokens).toBe(80);
    expect(scene.totals.toolCalls).toBe(1);
    expect(scene.totals.doctrineBlocks).toBe(1);
    expect(scene.layers.l1_doctrine).toMatchObject({ allowed: 1, denied: 1, lastCode: 'DOCTRINE_FORBIDDEN_PATTERN', lastTool: 'run_shell_command' });
    expect(scene.layers.l2_tribunal.allowed).toBe(1);
    expect(scene.layers.l4_warden.allowed).toBe(1);
    expect(scene.totals.votes).toBe(3);
    expect(scene.totals.voteRounds).toBe(1);
    expect(scene.round?.outcomes).toEqual({ axiom: 'approve', concord: 'approve', nemesis: 'deny' });
    expect(scene.seats.nemesis.deny).toBe(1);
    expect(scene.grades).toMatchObject({ pass: 1, fail: 1 });
    expect(scene.capabilities.data.count).toBe(1);
    expect(scene.capabilities.inference.count).toBe(5);
    // The denied tool is known but never executed.
    expect(scene.tools.find((tool) => tool.label === 'run_shell_command')?.count).toBe(0);
    expect(scene.assignments).toHaveLength(1);
    expect(scene.assignments[0]).toMatchObject({ taskId: 'tool-select-file-read', status: 'completed' });
  });

  it('does not leak an earlier policy code or tool into a subsequent denial that omits them', () => {
    const first = liveEvent(activity({
      step: 'policy_decision', policy_layer: 'l1_doctrine', outcome: 'denied',
      policy_code: 'DOCTRINE_FORBIDDEN_PATTERN', tool_name: 'run_shell_command',
    }));
    const second = liveEvent(activity({
      step: 'policy_decision', policy_layer: 'l1_doctrine', outcome: 'denied',
      policy_code: undefined, tool_name: 'write_file',
    }));
    const scene = buildVizScene([first, second]);
    expect(scene.layers.l1_doctrine).toEqual({ allowed: 0, denied: 2, lastCode: undefined, lastTool: 'write_file' });
  });

  it('handles resumed runs, model_failed completions, and late role population', () => {
    const events = [
      liveEvent({ kind: 'evaluation_stopped', assignment_id: undefined, lifecycle_status: 'stopped' }),
      liveEvent({ kind: 'evaluation_started', assignment_id: undefined, lifecycle_status: 'running' }),
      liveEvent({ kind: 'stage_updated', role: undefined, stage_label: 'preparing' }),
      liveEvent({ kind: 'assignment_completed', role: 'assistant', lifecycle_status: 'completed', terminal_status: 'model_failed' }),
    ];
    const scene = buildVizScene(events);
    expect(scene.totals.runsActive).toBe(1);
    expect(scene.assignments[0]).toMatchObject({ role: 'assistant', status: 'failed' });
  });

  it('starts a new Tribunal round for a new transaction', () => {
    const scene = buildVizScene([vote('tribunal-axiom', 'deny', 'tx-1'), vote('tribunal-pragma', 'approve', 'tx-2')]);
    expect(scene.round).toMatchObject({ transactionId: 'tx-2', outcomes: { pragma: 'approve' } });
  });

  it('routes a model turn through the Gateway and Inference to its model, and back', () => {
    const [started, completed] = governedToolCall('fs_file_match', 'allowed');
    const startRoute = signalRoute(started!, classifyVizSignal(started!)!);
    const model = vizNode.model('toy-primary-1m', 'primary');
    expect(startRoute).toEqual([expect.stringMatching(/^assignment:/), 'gateway', 'cap:inference', model]);
    expect(signalRoute(completed!, classifyVizSignal(completed!)!).slice(0, 3)).toEqual([model, 'cap:inference', 'gateway']);
  });

  it('summarizes doctrine blocks with the layer, tool and code', () => {
    const blocked = governedToolCall('run_shell_command', 'denied')[3]!;
    expect(signalSummary(blocked, classifyVizSignal(blocked)!)).toBe('L1 Doctrine denied run_shell_command: DOCTRINE_FORBIDDEN_PATTERN');
  });

  it('places all three formation chat models on the scene and keeps the assignment subject stable', () => {
    const events = [
      liveEvent({ variant_id: 'muse-ember-1-1', role: 'primary' }),
      liveEvent({ variant_id: 'arbiter-e2b', role: 'lite', ...activity({ step: 'model_turn_started', purpose: 'triage' }) }),
      liveEvent({ variant_id: 'arbiter-e2b', role: 'lite', ...activity({ step: 'model_turn_completed', purpose: 'triage', outcome: 'succeeded', usage_reported: true, completion_tokens: 12 }) }),
      liveEvent({ variant_id: 'dash-e4b', role: 'assistant', ...activity({ step: 'model_turn_started', purpose: 'turn' }) }),
      liveEvent({ variant_id: 'dash-e4b', role: 'assistant', ...activity({ step: 'model_turn_completed', purpose: 'turn', outcome: 'succeeded', usage_reported: true, completion_tokens: 34, tool_call_count: 1 }) }),
      liveEvent({ variant_id: 'arbiter-e2b', role: 'lite', ...activity({ step: 'model_turn_started', purpose: 'escalation' }) }),
      liveEvent({ variant_id: 'arbiter-e2b', role: 'lite', ...activity({ step: 'model_turn_completed', purpose: 'escalation', outcome: 'succeeded', usage_reported: true, completion_tokens: 6 }) }),
      liveEvent({ variant_id: 'muse-ember-1-1', role: 'primary', ...activity({ step: 'model_turn_started', purpose: 'turn', turn: 2 }) }),
      liveEvent({ variant_id: 'muse-ember-1-1', role: 'primary', ...activity({ step: 'model_turn_completed', purpose: 'turn', turn: 2, outcome: 'succeeded', usage_reported: true, completion_tokens: 80, tool_call_count: 0 }) }),
    ];
    const scene = buildVizScene(events);
    expect(scene.totals.modelTurns).toBe(4);
    expect(scene.totals.tokens).toBe(132);
    expect(scene.models.map((m) => ({ id: m.id, count: m.count })).sort((a, b) => a.id.localeCompare(b.id))).toEqual([
      { id: 'model:arbiter-e2b|lite', count: 2 },
      { id: 'model:dash-e4b|assistant', count: 1 },
      { id: 'model:muse-ember-1-1|primary', count: 1 },
    ]);
    expect(scene.assignments).toHaveLength(1);
    expect(scene.assignments[0]).toMatchObject({ variant: 'muse-ember-1-1', role: 'primary', status: 'running' });
    expect(signalSummary(events[2]!, classifyVizSignal(events[2]!)!)).toBe('arbiter-e2b triage succeeded, 12 tok');
    expect(signalSummary(events[6]!, classifyVizSignal(events[6]!)!)).toBe('arbiter-e2b escalation succeeded, 6 tok');
  });

  it('orders the timeline by feed sequence and falls back to observed_at when mixed', () => {
    const later = liveEvent({ kind: 'assignment_completed', feed_sequence: 2, observed_at: '2026-12-26T19:00:10Z' });
    const earlier = liveEvent({ kind: 'assignment_started', feed_sequence: 0, observed_at: '2026-12-26T19:00:05Z' });
    expect(vizTimeline([later, earlier]).map(({ event }) => event.event_id)).toEqual([earlier.event_id, later.event_id]);

    const unsequencedLater = liveEvent({ kind: 'assignment_completed', feed_sequence: undefined, observed_at: '2026-12-26T19:00:20Z' });
    const sequencedEarlier = liveEvent({ kind: 'assignment_started', feed_sequence: 5, observed_at: '2026-12-26T19:00:01Z' });
    expect(vizTimeline([unsequencedLater, sequencedEarlier]).map(({ event }) => event.event_id))
      .toEqual([sequencedEarlier.event_id, unsequencedLater.event_id]);
  });
});

describe('LiveVisualize', () => {
  it('renders the Gateway, layers, Tribunal seats, capabilities and every node the events name', async () => {
    const events = [liveEvent(), ...governedToolCall('fs_file_match', 'allowed'), vote('tribunal-axiom', 'approve')];
    render(<MemoryRouter><LiveVisualize events={events} /></MemoryRouter>);
    const scene = screen.getByRole('img', { name: /ztd in motion/ });
    expect(within(scene).getByText('GATEWAY')).toBeInTheDocument();
    for (const seat of ['Axiom', 'Concord', 'Variance', 'Pragma', 'Nemesis']) expect(within(scene).getByText(seat)).toBeInTheDocument();
    for (const capability of ['INFERENCE', 'DATA', 'WEB']) expect(within(scene).getByText(capability)).toBeInTheDocument();
    expect(within(scene).getByText('fs_file_match')).toBeInTheDocument();
    expect(within(scene).getByText('toy-primary-1m')).toBeInTheDocument();
    expect(within(scene).getByText('tool-select-file-read')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'L1 Doctrine: 1 allowed, 0 denied' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'L2 Tribunal: 1 allowed, 0 denied' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'L4 Warden: 1 allowed, 0 denied' })).toBeInTheDocument();
    expect(screen.getByRole('list', { name: 'Platform totals from the feed' })).toHaveTextContent('Tool calls1');
    // The event text stream is off by default.
    expect(screen.queryByRole('list', { name: 'Latest feed events' })).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Show event text' })).toHaveAttribute('aria-pressed', 'false');
    // Opening event text fills the ticker from buffered history without replaying it as motion.
    await userEvent.setup().click(screen.getByRole('button', { name: 'Show event text' }));
    expect(screen.getByRole('list', { name: 'Latest feed events' })).toHaveTextContent('Axiom votes approve (toy-tribunal:1m)');
    expect(document.querySelectorAll('.viz-pulse')).toHaveLength(0);
  });

  it('sends one pulse per new feed event and lights the doctrine ring on a block without overlapping simultaneous callouts', async () => {
    const first = [liveEvent()];
    const view = render(<MemoryRouter><LiveVisualize events={first} /></MemoryRouter>);
    const blocked = governedToolCall('run_shell_command', 'denied');
    act(() => { view.rerender(<MemoryRouter><LiveVisualize events={[...first, ...blocked.slice(0, 1)]} /></MemoryRouter>); });
    expect(document.querySelectorAll('.viz-pulse')).toHaveLength(1);
    act(() => { view.rerender(<MemoryRouter><LiveVisualize events={[...first, ...blocked]} /></MemoryRouter>); });
    expect(await screen.findByText(/BLOCKED · L1 Doctrine · DOCTRINE_FORBIDDEN_PATTERN · run_shell_command/)).toBeInTheDocument();
    expect(screen.getByRole('list', { name: 'Platform totals from the feed' })).toHaveTextContent('Doctrine blocks1');

    // A simultaneous denial on a second layer replaces the text callout rather than stacking two labels.
    const ingressDeny = liveEvent(activity({ step: 'policy_decision', tool_name: 'web_fetch', policy_layer: 'ingress', outcome: 'refused', policy_code: 'INGRESS_POLICY' }));
    act(() => { view.rerender(<MemoryRouter><LiveVisualize events={[...first, ...blocked, ingressDeny]} /></MemoryRouter>); });
    expect(await screen.findByText(/BLOCKED · Ingress · INGRESS_POLICY · web_fetch/)).toBeInTheDocument();
    expect(document.querySelectorAll('.viz-block-label')).toHaveLength(1);
  });

  it('opens a node to the feed events that went through it, toggles closed, and supports layer and capability nodes', async () => {
    const user = userEvent.setup();
    render(<MemoryRouter><LiveVisualize events={[liveEvent(), ...governedToolCall('fs_file_match', 'allowed')]} /></MemoryRouter>);
    const toolNode = screen.getByRole('button', { name: 'fs_file_match: 1 completed' });
    await user.click(toolNode);
    const detail = screen.getByRole('complementary', { name: 'Selected node' });
    expect(detail).toHaveTextContent('fs_file_match succeeded on data');
    await user.click(within(detail).getByRole('button', { name: 'Close node details' }));
    expect(screen.queryByRole('complementary', { name: 'Selected node' })).not.toBeInTheDocument();

    // Selecting a governance layer box shows decisions for that layer and Escape closes it.
    await user.click(screen.getByRole('button', { name: 'L1 Doctrine: 1 allowed, 0 denied' }));
    const layerDetail = screen.getByRole('complementary', { name: 'Selected node' });
    expect(layerDetail).toHaveTextContent('L1 Doctrine');
    expect(layerDetail).toHaveTextContent('L1 Doctrine allowed fs_file_match');
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('complementary', { name: 'Selected node' })).not.toBeInTheDocument();

    // Clicking the same capability node twice toggles it closed.
    const dataCap = screen.getByRole('button', { name: 'Data capability: 1 completed' });
    await user.click(dataCap);
    expect(screen.getByRole('complementary', { name: 'Selected node' })).toHaveTextContent('Data capability');
    await user.click(dataCap);
    expect(screen.queryByRole('complementary', { name: 'Selected node' })).not.toBeInTheDocument();
  });

  it('shows a waiting note and no replay without activity', () => {
    render(<MemoryRouter><LiveVisualize events={[]} /></MemoryRouter>);
    expect(screen.getByText(/Waiting for evaluation activity/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Replay buffered events' })).toBeDisabled();
  });

  it('replays buffered events and restores live ticker cleanly when returning to live', async () => {
    const user = userEvent.setup();
    const initial = [liveEvent(), ...governedToolCall('fs_file_match', 'allowed')];
    const view = render(<MemoryRouter><LiveVisualize events={initial} showTextDefault /></MemoryRouter>);
    await user.click(screen.getByRole('button', { name: 'Replay buffered events' }));
    expect(screen.getByRole('status')).toHaveTextContent(/Replaying recorded feed events 1\/8/);
    // Even if new events arrive during replay, stopping replay syncs back to the latest live feed.
    const arrived = vote('tribunal-axiom', 'approve');
    view.rerender(<MemoryRouter><LiveVisualize events={[...initial, arrived]} showTextDefault /></MemoryRouter>);
    await user.click(screen.getByRole('button', { name: 'Back to live' }));
    expect(screen.getByRole('button', { name: 'Replay buffered events' })).toBeEnabled();
    expect(screen.getByRole('list', { name: 'Latest feed events' })).toHaveTextContent('Axiom votes approve (toy-tribunal:1m)');
  });
});

describe('LiveVisualize event text', () => {
  it('keeps the ticker empty while hidden and shows the current events when turned on', async () => {
    const user = userEvent.setup();
    const first = [liveEvent()];
    const view = render(<MemoryRouter><LiveVisualize events={first} /></MemoryRouter>);
    const more = governedToolCall('fs_file_match', 'allowed');
    act(() => { view.rerender(<MemoryRouter><LiveVisualize events={[...first, ...more]} /></MemoryRouter>); });
    expect(screen.queryByRole('list', { name: 'Latest feed events' })).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Show event text' }));
    expect(screen.getByRole('list', { name: 'Latest feed events' })).toHaveTextContent('fs_file_match succeeded on data');
    await user.click(screen.getByRole('button', { name: 'Hide event text' }));
    expect(screen.queryByRole('list', { name: 'Latest feed events' })).not.toBeInTheDocument();
    expect(screen.queryByText(/Every pulse is one published feed event/)).not.toBeInTheDocument();
  });
});

describe('Live view mode toggle', () => {
  it('adds Visualize next to Assignments and Event stream and resets scene cleanly on filter change', async () => {
    const user = userEvent.setup();
    const events = [
      liveEvent({ variant_id: 'model-a', task_id: 'task-a' }),
      ...governedToolCall('fs_file_match', 'allowed').map((event) => ({ ...event, variant_id: 'model-a', task_id: 'task-a' })),
      liveEvent({ assignment_id: 'assignment-2', variant_id: 'model-b', task_id: 'task-b' }),
    ];
    render(<MemoryRouter><LiveEventStream events={events} connection="live" streamConnection="connected" /></MemoryRouter>);
    const toggle = screen.getByRole('group', { name: 'Live view mode' });
    expect(within(toggle).getAllByRole('button').map((button) => button.textContent)).toEqual(['Assignments', 'Event stream', 'Visualize']);
    await user.click(within(toggle).getByRole('button', { name: 'Visualize' }));
    expect(screen.getByTestId('live-visualize')).toBeInTheDocument();
    expect(screen.queryByRole('table')).not.toBeInTheDocument();
    expect(screen.queryByTestId('stream-pagination')).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Show event text' }));

    // Filtering by model resets Visualize without firing bogus historical pulses or leaving stale ticker items.
    await user.selectOptions(screen.getByLabelText('Filter by model'), 'model-b');
    expect(document.querySelectorAll('.viz-pulse')).toHaveLength(0);
    expect(screen.getByRole('list', { name: 'Latest feed events' })).toHaveTextContent('task-b started');
    expect(screen.getByRole('list', { name: 'Latest feed events' })).not.toHaveTextContent('fs_file_match');
    // The text choice survives the remount a filter change causes.
    expect(screen.getByRole('button', { name: 'Hide event text' })).toHaveAttribute('aria-pressed', 'true');

    await user.click(within(toggle).getByRole('button', { name: 'Assignments' }));
    expect(screen.queryByTestId('live-visualize')).not.toBeInTheDocument();
  });
});
