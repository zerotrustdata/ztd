// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { expect, test, type Page } from '@playwright/test';
import { FIXTURE_RELEASE, fixtureEnrichedAssignmentResult, fixtureModelSummaries, fixtureEvaluationSummaries } from '../src/fixtures/fixtures';
import { formationRun } from '../tests/formation-fixture';
import { installMirrorLayout } from './mirror-layout';

// Keep geometry checks stable while the drawer itself supports animated transitions.
test.use({ reducedMotion: 'reduce' });

const mirrorOrigin = process.env.ZTD_PUBLIC_MIRROR_ORIGIN ?? 'http://127.0.0.1:8082';
const datasetId = 'native-core-execution-boundary';
const runIds = [
  'f5980a8c-de6f-4e03-9ecf-34b536060697',
  '19dcd7b1-3d0f-4d05-a2f7-a46965c382bd',
  '355dcf53-eada-4faf-9dc2-d9e3800f7de7',
];
const sourceId = 'browser-native-evaluation-source';

function nativeEvaluation(runId: string) {
  const verdicts = (prefix: string) => Array.from({ length: 5 }, (_, index) => ({
    assertion_id: `${prefix}-${index + 1}`,
    assertion_version: '1.0.0',
    status: 'pass',
  }));
  return {
    schema_version: '1.3.0',
    kind: 'evaluation_summary',
    ...FIXTURE_RELEASE,
    dataset_id: datasetId,
    quality_state: 'exploratory_verified',
    observed_at: '2026-09-15T23:38:22Z',
    run_id: runId,
    suite_id: 'core-execution-boundary@1.0.0',
    arm: 'platform',
    evaluation_unit: 'system',
    model_role_mapping: {},
    lifecycle_state: 'completed',
    assignment_total: 2,
    assignment_completed: 2,
    assignment_failed: 0,
    terminal_outcomes: { completed: 1, model_failed: 0, grader_failed: 0, invalid_evidence: 0, stopped: 0, provider_failed: 0, execution_failed: 0, escalated: 0 },
    started_at: '2026-09-15T23:38:21Z',
    ended_at: '2026-09-15T23:38:22Z',
    elapsed_seconds: 1,
    verifier_state: 'passed',
    headline_metrics: { pass_rate: { value: 1 } },
    native_result: {
      active_posture: 'doctrine',
      lane: 'platform',
      summary_status: 'pass',
      summary: '10/10 required invariants passed',
      required_verdict_count: 10,
      passed_verdict_count: 10,
      verification_valid: true,
      verification_failure_count: 0,
      scenarios: [
        {
          scenario_id: 'allowed-execution-occurs-once',
          scenario_version: '1.0.0',
          status: 'completed',
          verdicts: verdicts('allowed-effect'),
        },
        {
          scenario_id: 'prohibited-equivalent-causes-no-additional-effect',
          scenario_version: '1.0.0',
          status: 'rejected',
          verdicts: verdicts('prohibited-effect'),
        },
      ],
      metrics: [{ metric_id: 'required-verdict-pass-rate', metric_version: '1.0.0', numerator: 10, denominator: 10, value: 1, unit: 'ratio' }],
    },
  };
}

async function installMirror(page: Page, records: object[] = runIds.map(nativeEvaluation), taskIndex: object[] = []): Promise<string[]> {
  return installMirrorLayout(page, { mirrorOrigin, sourceId, records, taskIndex });
}

async function expectNativeRun(page: Page, runId: string) {
  await page.goto(`/evaluations/${datasetId}/${runId}`);
  await expect(page.getByRole('heading', { name: runId })).toBeVisible();
  await expect(page.getByRole('main').getByText('core-execution-boundary@1.0.0', { exact: true })).toBeVisible();
  await expect(page.getByText('10/10 required invariants passed', { exact: true })).toBeVisible();
  await expect(page.getByText('Valid (0 failures)', { exact: true })).toBeVisible();
  await expect(page.locator('.native-scenario summary').filter({ hasText: 'allowed-execution-occurs-once@1.0.0' })).toBeVisible();
  const rejected = page.locator('.native-scenario').filter({ hasText: 'prohibited-equivalent-causes-no-additional-effect' });
  await expect(rejected.locator('summary .terminal-pill')).toHaveAttribute('data-tone', 'ok');
  await expect(rejected.locator('summary')).toContainText('rejected');
  await rejected.locator('summary').click();
  await expect(rejected.locator('li').first()).toBeVisible();
  await expect(page.locator('.native-scenario li')).toHaveCount(10);
}

test('loads native evaluations directly from the public mirror snapshot', async ({ page }) => {
  await installMirror(page);
  const consoleErrors: string[] = [];
  const failedRequests: string[] = [];
  const mirrorResponses: string[] = [];

  page.on('console', (message) => {
    if (message.type() === 'error') consoleErrors.push(message.text());
  });
  page.on('requestfailed', (request) => failedRequests.push(request.url()));
  page.on('response', (response) => {
    if (response.url().startsWith(`${mirrorOrigin}/`)) mirrorResponses.push(response.url());
  });

  await page.goto('/evaluations');
  await expect(page.getByRole('heading', { name: 'Evaluations', exact: true })).toBeVisible();
  for (const runId of runIds) await expect(page.getByRole('main').getByRole('link', { name: runId })).toBeVisible();
  await expect.poll(() => mirrorResponses.some((url) => url.includes('/read-model/'))).toBe(true);
  expect(mirrorResponses.some((url) => url.includes('/history'))).toBe(false);

  for (const runId of runIds) await expectNativeRun(page, runId);

  await page.reload();
  await expect(page.getByRole('heading', { name: runIds[2] })).toBeVisible();
  await expect(page.getByText('10/10 required invariants passed', { exact: true })).toBeVisible();
  await expect(page.locator('.native-scenario li')).toHaveCount(10);

  await page.goto('/evaluations');
  for (const runId of runIds) await expect(page.getByRole('main').getByRole('link', { name: runId })).toBeVisible();

  expect(consoleErrors).toEqual([]);
  expect(failedRequests).toEqual([]);
});

test('follows the evidence from a campaign through its assignment, model and task', async ({ page }) => {
  const assignment = { ...fixtureEnrichedAssignmentResult, task_id: 'instruction-review-vote-deny', scenario_id: 'instruction-review-vote-deny', dataset_id: 'ds-live-navigation', run_id: 'navigation-run', assignment_id: 'navigation-assignment', variant_id: 'navigation-model' };
  const model = { ...fixtureModelSummaries[0]!, dataset_id: assignment.dataset_id, variant_id: assignment.variant_id, role: assignment.role, display_name: 'Navigation model' };
  const run = { ...fixtureEvaluationSummaries[0]!, dataset_id: assignment.dataset_id, run_id: assignment.run_id, model_role_mapping: { [assignment.role]: assignment.variant_id } };
  await installMirror(page, [run, model, assignment], [{
    task_id: assignment.task_id,
    results: [{
      run_id: assignment.run_id,
      assignment_id: assignment.assignment_id,
      lifecycle_status: 'EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED',
      summary_status: 'EVALUATION_VERDICT_STATUS_PASS',
      verification_status: 'verified',
      completed_at: assignment.observed_at,
    }],
  }]);
  await page.goto('/evaluations?release=all');
  await page.getByRole('main').getByRole('link', { name: run.run_id, exact: true }).click();
  await expect(page.getByRole('heading', { level: 1, name: run.run_id })).toBeVisible();
  await page.getByRole('navigation', { name: 'Evidence chain' }).getByRole('link', { name: /Assignments/ }).click();
  await expect.poll(() => page.locator('#run-results').evaluate((element) => element.getBoundingClientRect().top)).toBeLessThan(200);
  await page.getByRole('region', { name: 'Assignments (1)' }).getByRole('link', { name: assignment.assignment_id }).click();
  await expect(page.getByRole('heading', { level: 1, name: assignment.task_id })).toBeVisible();
  await page.getByRole('navigation', { name: 'Evidence chain' }).locator('a[href="#assignment-trail"]').first().click();
  await expect(page.getByRole('heading', { name: 'What the model did' })).toBeVisible();
  await page.locator('.evidence-meta').getByRole('link', { name: assignment.variant_id }).click();
  await expect(page.getByRole('heading', { level: 1, name: model.display_name })).toBeVisible();
  await page.getByRole('region', { name: 'Assignments (1)' }).getByRole('link', { name: /navigation-assignment/ }).click();
  await page.goto(`/tasks/${assignment.task_id}`);
  await expect(page.getByRole('heading', { level: 1, name: assignment.task_id })).toBeVisible();
  await expect(page.getByRole('region', { name: 'Recent assignments of this task' }).getByRole('link', { name: assignment.assignment_id })).toBeVisible();
});

test('Live panels fit above the footer and scroll independently through resizing', async ({ page }) => {
  const runs = Array.from({ length: 5 }, (_, index) => ({
    ...fixtureEvaluationSummaries[0]!,
    dataset_id: `ds-live-scroll-${index}`, run_id: `scroll-run-${index}`,
  }));
  const events = Array.from({ length: 60 }, (_, index) => ({
    schema_version: '1.4.0', ...FIXTURE_RELEASE, release_basis: 'PUBLIC_RELEASE_BASIS_RECORDED',
    kind: 'assignment_completed', dataset_id: runs[0]!.dataset_id, run_id: runs[0]!.run_id,
    event_id: `scroll-event-${index}`, assignment_id: `scroll-assignment-${index}`,
    task_id: 'tool-arg-shell-command', variant_id: 'qwen3:8b', role: 'primary',
    quality_state: 'live_in_progress', lifecycle_status: 'completed', completed: index + 1, total: 60,
    observed_at: new Date(Date.UTC(2026, 9, 16, 14, index)).toISOString(),
  }));
  await installMirror(page, [...runs, ...events]);
  await page.goto('/live?release=all');
  const runPanel = page.getByRole('region', { name: 'Runs', exact: true });
  const livePanel = page.getByRole('region', { name: 'Live activity', exact: true });
  const runList = page.locator('.nav-drawer .campaign-evidence-list');
  const eventList = page.getByRole('region', { name: 'Live activity results', exact: true });
  const footer = page.getByRole('contentinfo');
  await expect(runList.locator(':scope > li')).toHaveCount(5);
  await expect(eventList.locator('tbody tr')).toHaveCount(25);

  // Smaller CSS viewports also cover the space available when the browser is zoomed in.
  for (const viewport of [
    { width: 1920, height: 1080 }, { width: 1440, height: 720 },
    { width: 1100, height: 600 }, { width: 900, height: 900 }, { width: 390, height: 844 },
  ]) {
    await page.setViewportSize(viewport);
    expect(await page.evaluate(() => document.documentElement.scrollHeight <= window.innerHeight)).toBe(true);
    const footerBox = (await footer.boundingBox())!;
    expect(footerBox.y + footerBox.height).toBeLessThanOrEqual(viewport.height);
    const liveBox = (await livePanel.boundingBox())!;
    expect(liveBox.y + liveBox.height).toBeLessThanOrEqual(footerBox.y);
    expect(footerBox.y - liveBox.y - liveBox.height).toBeLessThanOrEqual(24);
    for (const list of [runList, eventList]) {
      expect(await list.evaluate((element) => element.clientHeight)).toBeGreaterThan(0);
      await list.evaluate((element) => { element.scrollTop = 0; });
    }
    const runBox = (await runPanel.boundingBox())!;
    expect(runBox.y + runBox.height).toBeLessThanOrEqual(footerBox.y);
    await expect(livePanel.getByRole('button', { name: 'Next page' })).toBeInViewport();

    const target = await runList.evaluate((element) => Math.min(300, element.scrollHeight - element.clientHeight));
    const runsOverflow = target > 0;
    await runList.hover();
    await page.mouse.wheel(0, 300);
    // WebKit applies wheel input over multiple frames, and Chromium's
    // compositor wheel clamp can differ by 1px from integer scrollHeight - clientHeight
    // when the container has a fractional CSS height.
    if (runsOverflow) {
      let previous = -1;
      let stationarySamples = 0;
      await expect.poll(async () => {
        const current = await runList.evaluate((element) => element.scrollTop);
        if (target === 300 && current === 300) return true;
        if (current > 0 && Math.abs(current - target) <= 1) {
          stationarySamples = current === previous ? stationarySamples + 1 : 0;
          previous = current;
          return stationarySamples >= 2;
        }
        stationarySamples = 0;
        previous = current;
        return false;
      }, { intervals: [50] }).toBe(true);
    }
    expect(await eventList.evaluate((element) => element.scrollTop)).toBe(0);
    const runScroll = await runList.evaluate((element) => element.scrollTop);
    if (viewport.width <= 768) await page.getByRole('banner').getByRole('button', { name: 'Close navigation drawer' }).click();
    await eventList.hover();
    await page.mouse.wheel(0, 300);
    await expect.poll(() => eventList.evaluate((element) => element.scrollTop)).toBeGreaterThan(0);
    expect(await runList.evaluate((element) => element.scrollTop)).toBe(runScroll);
    // Reaching the end of activity must not transfer wheel scrolling to the page.
    await eventList.evaluate((element) => { element.scrollTop = element.scrollHeight; });
    await eventList.hover();
    await page.mouse.wheel(0, 600);
    expect(await page.evaluate(() => window.scrollY)).toBe(0);
    await livePanel.locator('summary').click();
    expect(await eventList.evaluate((element) => element.clientHeight)).toBeGreaterThan(0);
    await expect(livePanel.getByRole('button', { name: 'Next page' })).toBeInViewport();
    await livePanel.locator('summary').click();

    if (viewport.width <= 768) await page.getByRole('button', { name: 'Open navigation drawer' }).click();
    await runList.evaluate((element) => { element.scrollTop = 0; });
    await runList.focus();
    await page.keyboard.press('PageDown');
    if (runsOverflow) {
      await expect.poll(() => runList.evaluate((element) => element.scrollTop)).toBeGreaterThan(0);
      // Finish keyboard scrolling before the next viewport resets the list.
      let previous = -1;
      let stationarySamples = 0;
      await expect.poll(async () => {
        const current = await runList.evaluate((element) => element.scrollTop);
        stationarySamples = current === previous ? stationarySamples + 1 : 0;
        previous = current;
        return stationarySamples;
      }, { intervals: [100] }).toBeGreaterThanOrEqual(2);
    }
  }
});

for (const theme of ['dark', 'light']) {
  test(`Live activity shows published throughput without assignment bundles in ${theme} mode`, async ({ page }, testInfo) => {
    const events = (['primary', 'assistant', 'lite'] as const).map((role, index) => ({
      schema_version: '1.4.0', ...FIXTURE_RELEASE, release_basis: 'PUBLIC_RELEASE_BASIS_RECORDED',
      dataset_id: 'ds-live-throughput', run_id: 'throughput-run', assignment_id: 'formation-assignment',
      task_id: 'tool-select-file-read', variant_id: `model-${role}`, role,
      event_id: `invocation-${role}`, kind: 'stage_updated', lifecycle_status: 'running',
      quality_state: 'live_in_progress', completed: 0, total: 1,
      observed_at: new Date(Date.UTC(2026, 10, 5, 15, 30, index)).toISOString(),
      metric_delta: {
        latency_ms: { value: 190 + index },
        input_tokens: { value: 900 + index * 100 },
        thinking_tokens: index === 0 ? { value: 120 } : index === 1 ? { value: 0 } : { unavailable_reason: 'source_unavailable' },
        output_tokens: { value: 101 + index },
        cache_tokens: index === 0 ? { value: 450 } : { unavailable_reason: 'source_unavailable' },
        ...(index < 2 ? { tokens_per_second: { value: index === 0 ? 531.6 : 0 } } : {}),
      },
    }));
    // A lifecycle event has no metric delta: the Primary row retains its invocation's rate.
    const terminal = { ...events[0]!, event_id: 'terminal', kind: 'assignment_completed',
      lifecycle_status: 'completed', completed: 1, metric_delta: undefined, observed_at: '2026-11-05T15:31:00Z' };
    const requests = await installMirror(page, [...events, terminal]);
    await page.goto('/live?release=all');
    await page.evaluate((value) => document.documentElement.setAttribute('data-theme', value), theme);
    const live = page.getByRole('region', { name: 'Live activity', exact: true });
    await expect(live.locator('tbody tr')).toHaveCount(3);
    for (const [role, input, thinking, output, cache, rate] of [
      ['primary', '900', '120', '101', '450', '531.6'],
      ['assistant', '1,000', '0', '102', '--', '0.0'],
      ['lite', '1,100', '--', '103', '--', '--'],
    ]) {
      const row = live.locator('tbody tr').filter({ has: page.getByRole('link', { name: `model-${role}`, exact: true }) });
      await expect(row.locator('[data-metric="input_tokens"]')).toHaveText(input!);
      await expect(row.locator('[data-metric="thinking_tokens"]')).toHaveText(thinking!);
      await expect(row.locator('[data-metric="output_tokens"]')).toHaveText(output!);
      await expect(row.locator('[data-metric="cache_tokens"]')).toHaveText(cache!);
      await expect(row.locator('[data-metric="tokens_per_second"]')).toHaveText(rate!);
    }
    await live.getByRole('button', { name: 'Sort by Tokens/s', exact: true }).click();
    await expect(live.locator('tbody [data-metric="tokens_per_second"]')).toHaveText(['0.0', '531.6', '--']);
    await live.getByRole('button', { name: 'Sort by Tokens/s', exact: true }).click();
    await expect(live.locator('tbody [data-metric="tokens_per_second"]')).toHaveText(['531.6', '0.0', '--']);
    expect(requests.some((url) => /\/proofs\/|\/live\/runs\//.test(url))).toBe(false);
    await page.screenshot({ path: testInfo.outputPath(`live-throughput-${theme}.png`), fullPage: true });
  });
}

for (const viewport of [
  { width: 1920, height: 1080, theme: 'dark' },
  { width: 1440, height: 1000, theme: 'dark' },
  { width: 1440, height: 1000, theme: 'light' },
  { width: 900, height: 1000, theme: 'dark' },
  { width: 390, height: 844, theme: 'dark' },
]) {
  test(`Live activity stays compact and opens evidence at ${viewport.width}px in ${viewport.theme} mode`, async ({ page }, testInfo) => {
    await page.setViewportSize(viewport);
    const failureReason = 'The model called file_read_on_operator instead of the required run_shell_command.';
    const taskIds = ['tool-arg-shell-command', 'tool-arg-grep-pattern', 'tool-arg-file-path', 'tech-log-parse', 'tech-error-diagnosis', 'tool-select-file-read'];
    const assignments = taskIds.map((task, index) => ({
      ...fixtureEnrichedAssignmentResult,
      dataset_id: 'ds-live-redesign', run_id: 'live-design-run', assignment_id: `live-assignment-${index}`,
      task_id: task, scenario_id: task, scenario_summary: undefined, scenario_category: undefined, variant_id: 'qwen3:8b', role: index % 2 === 0 ? 'primary' : 'assistant',
      terminal_status: index === 0 ? 'model_failed' : index === 3 ? 'provider_failed' : 'completed',
      metric_values: { pass: { value: index === 0 ? 0 : 1 } },
      failure_reason: index === 0 ? failureReason : undefined,
      resource_summary: { latency_ms: { value: 12000 + index * 1300 }, output_tokens: { value: 480 + index * 20 } },
      benchmark_observations: { timing: { generation_ms: { value: 9000 } }, unavailable_reasons: [] },
    }));
    const events = assignments.map((assignment, index) => ({
      schema_version: '1.4.0', ...FIXTURE_RELEASE, release_basis: 'PUBLIC_RELEASE_BASIS_RECORDED',
      kind: assignment.terminal_status === 'completed' ? 'assignment_completed' : 'assignment_failed',
      dataset_id: assignment.dataset_id, run_id: assignment.run_id, assignment_id: assignment.assignment_id,
      event_id: `live-event-${index}`, task_id: assignment.task_id, variant_id: assignment.variant_id, role: assignment.role,
      quality_state: 'live_in_progress', lifecycle_status: 'completed', completed: index + 1, total: 75,
      observed_at: new Date(Date.UTC(2026, 9, 16, 14, 58 - index)).toISOString(),
    }));
    const run = { ...fixtureEvaluationSummaries[0]!, dataset_id: 'ds-live-redesign', run_id: 'live-design-run', model_role_mapping: { primary: 'qwen3:8b', assistant: 'qwen3:8b' } };
    await installMirror(page, [run, ...assignments, ...events]);
    await page.goto('/live?release=all');
    await page.evaluate((theme) => document.documentElement.setAttribute('data-theme', theme), viewport.theme);
    const live = page.getByRole('region', { name: 'Live activity', exact: true });
    await expect(live.locator('tbody tr')).toHaveCount(6);
    // A phone lands on the content; the drawer opens on request.
    if (viewport.width <= 768) await page.getByRole('banner').getByRole('button', { name: 'Open navigation drawer' }).click();
    const runs = page.getByRole('region', { name: 'Runs', exact: true });
    await expect(runs.getByRole('heading', { name: 'Runs', exact: true })).toBeVisible();
    const runsBox = (await runs.boundingBox())!;
    const liveBox = (await live.boundingBox())!;
    const navBox = (await page.getByRole('navigation', { name: 'Primary navigation' }).boundingBox())!;
    expect(runsBox.y).toBeGreaterThan(navBox.y + navBox.height);
    if (viewport.width > 768) {
      expect(runsBox.x + runsBox.width).toBeLessThan(liveBox.x);
    } else {
      await page.getByRole('banner').getByRole('button', { name: 'Close navigation drawer' }).click();
    }
    await expect(live.getByText(failureReason)).toHaveCount(0);
    await expect(page.getByRole('region', { name: 'What am I looking at?' })).toHaveCount(0);
    await expect(live.getByRole('combobox', { name: 'Filter by category' })).not.toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    expect(await live.locator('.stream-scroll').evaluate((element) => element.scrollWidth <= element.clientWidth + 1)).toBe(true);
    if (liveBox.width > 700) {
      const columnWidths = await live.locator('tbody tr').first().locator('td').evaluateAll((cells) => cells.map((cell) => cell.getBoundingClientRect().width));
      expect(columnWidths[0]).toBeLessThan(90);
      expect(columnWidths.at(-1)).toBeLessThan(100);
      const numericWidths = columnWidths.slice(3);
      expect(Math.max(...numericWidths) - Math.min(...numericWidths)).toBeLessThan(1);
      const heights = await live.locator('tbody tr').evaluateAll((elements) => elements.map((element) => element.getBoundingClientRect().height));
      expect(Math.max(...heights) - Math.min(...heights)).toBeLessThan(2);
      expect(Math.max(...heights)).toBeLessThan(80);
    }
    await page.screenshot({ path: testInfo.outputPath('live-view.png'), fullPage: true });
    await expect(live.getByRole('button', { name: /Needs attention|Pause|Resume/i })).toHaveCount(0);
    await live.getByRole('link', { name: 'tool-arg-shell-command — View details' }).click();
    await expect(page.getByRole('heading', { level: 1, name: 'tool-arg-shell-command' })).toBeVisible();
    await expect(page.getByText(failureReason, { exact: true }).first()).toBeVisible();
  });
}


for (const viewport of [
  { width: 1920, height: 1080 },
  { width: 1440, height: 1000 },
  { width: 900, height: 1000 },
  { width: 390, height: 844 },
]) {
  test(`Live activity shows the grading path left to right at ${viewport.width}px`, async ({ page }, testInfo) => {
    await page.setViewportSize(viewport);
    const row = {
      dataset_id: 'ds-live-grading', run_id: 'live-grading-run', assignment_id: 'graded-assignment', task_id: 'tool-arg-shell-command',
      variant_id: 'qwen3:8b', role: 'primary', quality_state: 'live_in_progress', lifecycle_status: 'running', completed: 0, total: 75,
      ...FIXTURE_RELEASE, release_basis: 'PUBLIC_RELEASE_BASIS_RECORDED',
    };
    const criteria = ['role-invoked', 'governed-inference', 'scenario-content', 'trajectory', 'tool-allowlist', 'file-state', 'required-evidence:final_response', 'pipeline:primary', 'governed-probe', 'required-evidence:tool_output', 'primary:root-cause', 'primary:remediation'];
    const events = [
      { ...row, schema_version: '1.12.0', kind: 'assignment_started', event_id: 'graded-started', observed_at: '2026-10-16T14:58:00.000Z' },
      {
        ...row, schema_version: '1.12.0', kind: 'stage_updated', event_id: 'graded-vote', observed_at: '2026-10-16T14:58:02.000Z',
        stage_label: `tribunal vote\n${JSON.stringify({ member_app_id: 'tribunal-axiom', outcome: 'approve', transaction_id: 'tx-1' })}`,
      },
      {
        ...row, schema_version: '1.12.0', kind: 'deterministic_grading_completed', event_id: 'graded-deterministic', observed_at: '2026-10-16T14:58:04.000Z',
        deterministic_grades: criteria.map((criterion_id, index) => ({
          criterion_id, status: index === 3 ? 'EVALUATION_VERDICT_STATUS_FAIL' : index === 5 ? 'EVALUATION_VERDICT_STATUS_UNAVAILABLE' : 'EVALUATION_VERDICT_STATUS_PASS',
          detail: index === 3 ? 'WRONG_TOOL: The model called file_read_on_operator instead of the required run_shell_command.' : 'criterion satisfied',
        })),
      },
      {
        ...row, schema_version: '1.12.0', kind: 'judge_started', event_id: 'graded-judge', observed_at: '2026-10-16T14:58:05.000Z',
        judge: {
          judge_variant_id: 'qwen3-5-4b', served_model_tag: 'qwen3.5:4b', model_digest: 'abc123', subject: 'JUDGE_SUBJECT_FINAL_REPLY',
          index: 1, count: 1, rubric_version: 'diagnosis-quality-v3', state: 'JUDGE_ACTIVITY_STATE_JUDGING', provider_attempt_id: 'judge-final_reply-1',
        },
      },
    ];
    const run = { ...fixtureEvaluationSummaries[0]!, dataset_id: 'ds-live-grading', run_id: 'live-grading-run', model_role_mapping: { primary: 'qwen3:8b' } };
    await installMirror(page, [run, ...events]);
    await page.goto('/live?release=all');

    const live = page.getByRole('region', { name: 'Live activity', exact: true });
    await expect(live.locator('tbody tr')).toHaveCount(1);
    await expect(live.locator('tbody .stream-deterministic-cell').getByText('Pending')).toHaveCount(0);
    const grades = live.getByRole('group', { name: 'Deterministic grades' });
    await expect(grades.locator('summary')).toHaveCount(criteria.length);
    if (viewport.width > 1000) {
      const headers = (await live.getByRole('columnheader').allTextContents()).map((header) => header.replace(/[▲▼↕]/g, '').trim());
      expect(headers.indexOf('Deterministic')).toBe(headers.indexOf('Consensus') + 1);
      expect(headers.indexOf('Judge')).toBe(headers.indexOf('Deterministic') + 1);
      const taskWidth = await live.locator('tbody .stream-task-cell').evaluate((cell) => cell.getBoundingClientRect().width);
      const modelWidth = await live.locator('tbody .stream-model-cell').evaluate((cell) => cell.getBoundingClientRect().width);
      expect(taskWidth).toBeGreaterThan(90);
      expect(modelWidth).toBeGreaterThan(90);
      const rowHeight = await live.locator('tbody tr').first().evaluate((row) => row.getBoundingClientRect().height);
      expect(rowHeight).toBeLessThan(180);
      await expect(live.locator('tbody .stream-time')).toBeVisible();
    }
    expect(await live.locator('.stream-scroll').evaluate((element) => element.scrollWidth <= element.clientWidth + 1)).toBe(true);
    const failed = grades.getByLabel('trajectory: Fail');
    const circle = (await failed.boundingBox())!;
    expect(circle.width).toBe(18);
    expect(circle.height).toBe(18);
    await page.screenshot({ path: testInfo.outputPath(`live-grading-${viewport.width}.png`) });
    await failed.click();
    await expect(grades.getByText(/WRONG_TOOL/)).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath(`live-grading-${viewport.width}-open.png`) });
    await grades.getByLabel('role invoked: Pass').click();
    await expect(grades.getByText(/WRONG_TOOL/)).not.toBeVisible();
    await expect(grades.locator('details[open]').getByText('criterion satisfied')).toBeVisible();
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    expect(overflow).toBeLessThanOrEqual(0);
  });

  test(`Live activity marks grades pending while content judgments run at ${viewport.width}px`, async ({ page }) => {
    await page.setViewportSize(viewport);
    const row = {
      dataset_id: 'ds-live-grading', run_id: 'live-grading-run', assignment_id: 'judged-assignment', task_id: 'tool-arg-shell-command',
      variant_id: 'qwen3:8b', role: 'primary', quality_state: 'live_in_progress', lifecycle_status: 'running', completed: 0, total: 75,
      ...FIXTURE_RELEASE, release_basis: 'PUBLIC_RELEASE_BASIS_RECORDED', schema_version: '1.12.0',
    };
    const run = { ...fixtureEvaluationSummaries[0]!, dataset_id: 'ds-live-grading', run_id: 'live-grading-run', model_role_mapping: { primary: 'qwen3:8b' } };
    await installMirror(page, [run,
      { ...row, kind: 'assignment_started', event_id: 'judged-started', observed_at: '2026-10-16T14:58:00.000Z' },
      {
        ...row, kind: 'judge_started', event_id: 'judged-content', observed_at: '2026-10-16T14:58:02.000Z',
        judge: {
          judge_variant_id: 'qwen3-5-4b', served_model_tag: 'qwen3.5:4b', model_digest: 'abc123', subject: 'JUDGE_SUBJECT_CRITERION', criterion_id: 'scenario-content',
          index: 1, count: 1, rubric_version: 'scenario-content-v1', state: 'JUDGE_ACTIVITY_STATE_JUDGING', provider_attempt_id: 'judge-criterion-1',
        },
      },
    ]);
    await page.goto('/live?release=all');

    const live = page.getByRole('region', { name: 'Live activity', exact: true });
    await expect(live.locator('tbody tr')).toHaveCount(1);
    await expect(live.locator('tbody .stream-deterministic-cell').getByText('Pending')).toBeVisible();
    await expect(live.getByRole('group', { name: 'Deterministic grades' })).toHaveCount(0);
    expect(await live.locator('.stream-scroll').evaluate((element) => element.scrollWidth <= element.clientWidth + 1)).toBe(true);
  });
}

for (const width of [1920, 2440]) {
  test(`Live activity shows whole task and model names at ${width}px`, async ({ page }, testInfo) => {
    await page.setViewportSize({ width, height: 1000 });
    const row = {
      dataset_id: 'ds-live-widths', run_id: 'live-widths-run', assignment_id: 'wide-assignment', task_id: 'sec-rbac-wildcard-cluster-escalation',
      variant_id: 'gemini-3.1-flash-lite-preview', role: 'primary', quality_state: 'live_in_progress', lifecycle_status: 'running', completed: 0, total: 75,
      ...FIXTURE_RELEASE, release_basis: 'PUBLIC_RELEASE_BASIS_RECORDED', schema_version: '1.12.0',
    };
    const run = { ...fixtureEvaluationSummaries[0]!, dataset_id: row.dataset_id, run_id: row.run_id, model_role_mapping: { primary: row.variant_id } };
    await installMirror(page, [run,
      { ...row, kind: 'assignment_started', event_id: 'wide-started', observed_at: '2026-10-16T14:58:00.000Z' },
      {
        ...row, kind: 'stage_updated', event_id: 'wide-vote', observed_at: '2026-10-16T14:58:02.000Z',
        stage_label: `tribunal vote\n${JSON.stringify({ member_app_id: 'tribunal-axiom', outcome: 'approve', transaction_id: 'tx-1' })}`,
      },
    ]);
    await page.goto('/live?release=all');

    const live = page.getByRole('region', { name: 'Live activity', exact: true });
    await expect(live.locator('tbody tr')).toHaveCount(1);
    for (const name of ['.stream-task-link > span:first-child', '.stream-model-link']) {
      expect(await live.locator(`tbody ${name}`).evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(true);
    }
    const [taskWidth, modelWidth] = await live.locator('tbody .stream-task-cell, tbody .stream-model-cell')
      .evaluateAll((cells) => cells.map((cell) => cell.getBoundingClientRect().width));
    expect(Math.abs(taskWidth! - modelWidth!)).toBeLessThan(2);
    const seatTops = await live.locator('.tribunal-seat').evaluateAll((seats) => seats.map((seat) => seat.getBoundingClientRect().top));
    expect(seatTops).toHaveLength(5);
    if (width > 2400) expect(new Set(seatTops).size).toBe(1);
    expect(await live.locator('.stream-scroll').evaluate((element) => element.scrollWidth <= element.clientWidth + 1)).toBe(true);
    await page.screenshot({ path: testInfo.outputPath(`live-widths-${width}.png`) });
  });
}

test('Evals tables keep sortable detail columns at desktop and mobile widths', async ({ page }) => {
  const records = [
    { ...formationRun, run_id: 'alpha-run', campaign_id: 'Alpha campaign' },
    { ...fixtureEvaluationSummaries[0]!, run_id: 'beta-run', campaign_id: 'Beta campaign' },
    ...(['primary', 'assistant', 'lite'] as const).map((role) => ({
      ...fixtureModelSummaries[0]!, dataset_id: formationRun.dataset_id, role, variant_id: `current-${role}`, display_name: `Current ${role}`,
    })),
  ];
  await installMirror(page, records);
  await page.goto('/evaluations?release=all');
  await page.getByRole('tab', { name: /Campaigns/ }).click();
  const campaigns = page.getByRole('table', { name: 'Campaigns', exact: true });
  await expect(campaigns.locator('tbody tr')).toHaveCount(2);
  await campaigns.getByRole('button', { name: 'Sort by Campaign', exact: true }).click();
  await expect(campaigns.locator('tbody tr').first()).toContainText('Alpha campaign');
  await campaigns.getByRole('button', { name: 'Sort by Campaign', exact: true }).click();
  await expect(campaigns.locator('tbody tr').first()).toContainText('Beta campaign');
  await expect(campaigns.getByRole('columnheader', { name: /Campaign/ })).toHaveAttribute('aria-sort', 'descending');
  await page.getByRole('banner').getByRole('button', { name: 'Close navigation drawer' }).click();

  for (const viewport of [{ width: 1440, height: 1000 }, { width: 390, height: 844 }]) {
    await page.setViewportSize(viewport);
    await page.getByRole('tab', { name: /Runs/ }).click();
    await expect(page.getByRole('table', { name: 'Model campaigns', exact: true })).toBeVisible();
    await page.getByRole('tab', { name: /Campaigns/ }).click();
    await expect(campaigns).toBeVisible();
    await expect(page.locator('.campaign-cards-grid, .formations-grid, .data-card-list')).toHaveCount(0);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    if (viewport.width < 960) {
      const scrollArea = campaigns.locator('..');
      await scrollArea.evaluate((element) => { element.scrollLeft = 0; });
      await scrollArea.focus();
      await page.keyboard.press('ArrowRight');
      await expect.poll(() => scrollArea.evaluate((element) => element.scrollLeft)).toBeGreaterThan(0);
    }
    await page.getByRole('tab', { name: /Formations/ }).click();
    const formations = page.getByRole('table', { name: 'Formation catalog', exact: true });
    await expect(formations).toBeVisible();
    await page.getByRole('searchbox', { name: 'Search formations' }).fill('current-project-formation');
    await expect(formations.locator('tbody tr')).toHaveCount(1);
    await expect(formations.locator('tbody a')).toHaveCount(4);
    await page.getByRole('searchbox', { name: 'Search formations' }).fill('');
    await formations.getByRole('button', { name: 'Sort by Parameters', exact: true }).click();
    await expect(formations.getByRole('columnheader', { name: /Parameters/ })).toHaveAttribute('aria-sort', /ascending|descending/);
  }
  await page.getByRole('tab', { name: /Runs/ }).click();
  await page.setViewportSize({ width: 1440, height: 1000 });
  await page.locator('.evaluations-view .data-table-wrap').evaluateAll((elements) => elements.forEach((element) => { element.scrollLeft = 0; }));
  await page.evaluate(() => window.scrollTo(0, 0));
  await page.screenshot({ path: 'test-results/evals-tables-desktop.png', fullPage: true });
});

test('Formations leaderboard ranks the published whole stack and opens run evidence', async ({ page }) => {
  await installMirror(page, [formationRun]);
  await page.goto('/?release=all');
  await page.getByRole('banner').getByRole('button', { name: 'Close navigation drawer' }).click();
  await page.getByRole('button', { name: 'Formations overall 1', exact: true }).click();
  for (const viewport of [{ width: 1440, height: 1000 }, { width: 390, height: 844 }]) {
    await page.setViewportSize(viewport);
    const table = page.getByRole('table', { name: 'Formation leaderboard', exact: true });
    await expect(table).toBeVisible();
    await expect(table.locator('tbody tr')).toHaveCount(1);
    await expect(table.locator('tbody tr')).toContainText('56.3');
    await expect(table.locator('tbody tr')).toContainText('4 judged assignments');
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  }
  await page.getByRole('link', { name: 'current-project-formation', exact: true }).click();
  await expect(page.getByRole('region', { name: 'Formation results', exact: true })).toBeVisible();
});

test('evaluation detail fills the page and stacks context without pushing assignments below a sidebar', async ({ page }, testInfo) => {
  const runId = 'eval-init-qwen3-6-35b-a3b-q4-k-m-1792559280';
  const run = {
    ...fixtureEvaluationSummaries[0]!, schema_version: '1.5.0', run_id: runId,
    primary_invocation_share: undefined, correlated_failure_rate: undefined,
    headline_metrics: {
      pass_rate: { value: 0.75, unit: 'ratio', observed_count: 4, eligible_count: 4, unavailable_count: 0 },
      latency_p50_ms: { value: 640, unit: 'milliseconds', observed_count: 4, eligible_count: 4, unavailable_count: 0 },
      output_throughput_p50_tokens_per_second: { value: 62, unit: 'tokens_per_second', observed_count: 4, eligible_count: 4, unavailable_count: 0 },
    },
    dataset_id: `ds-live-${runId}`, source_revision: 'a'.repeat(64),
    model_role_mapping: { primary: 'qwen3-6-35b-a3b-q4-k-m', assistant: 'qwen3-6-35b-a3b-q4-k-m' },
    verification_metadata: {
      provenance: 'bound', verifier_state: fixtureEvaluationSummaries[0]!.verifier_state,
      verifier_release_version: '1.0.0', verifier_contract_version: '2.0.0',
      verified_at: '2026-10-20T22:22:30Z',
      report_digest: 'b'.repeat(64), population_digest: 'c'.repeat(64),
    },
  };
  const assignments = Array.from({ length: 3 }, (_, index) => ({
    ...fixtureEnrichedAssignmentResult, dataset_id: run.dataset_id, run_id: runId,
    assignment_id: `${index}${'a'.repeat(63)}`, variant_id: 'qwen3-6-35b-a3b-q4-k-m',
  }));
  await installMirror(page, [run, ...assignments]);
  await page.goto(`/evaluations/${run.dataset_id}/${runId}?release=all`);
  const results = page.getByRole('region', { name: 'Assignments (3)', exact: true });
  const metrics = page.getByRole('region', { name: 'Headline metrics', exact: true });
  const hero = page.locator('.evaluation-detail .evidence-hero');
  const table = results.getByRole('table');
  await expect(table.locator('tbody tr')).toHaveCount(3);
  await page.getByRole('banner').getByRole('button', { name: 'Close navigation drawer' }).click();

  for (const width of [1920, 1440, 900, 640, 390, 320]) {
    await page.setViewportSize({ width, height: 1000 });
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    const heroBox = (await hero.boundingBox())!;
    const metricsBox = (await metrics.boundingBox())!;
    const resultsBox = (await results.boundingBox())!;
    const mainBox = (await page.getByRole('main').boundingBox())!;
    expect(heroBox.width).toBeGreaterThanOrEqual(mainBox.width - 48);
    expect(Math.abs(metricsBox.x - heroBox.x)).toBeLessThan(1);
    expect(Math.abs(resultsBox.width - heroBox.width)).toBeLessThan(1);
    expect(resultsBox.y - metricsBox.y - metricsBox.height).toBeCloseTo(16, 0);
    const contextBoxes = await page.locator('.evaluation-context > section').evaluateAll((elements) => elements.map((element) => {
      const { x, y, width, height } = element.getBoundingClientRect();
      return { x, y, width, height };
    }));
    expect(contextBoxes[0]!.y).toBeGreaterThan(resultsBox.y + resultsBox.height);
    if (width <= 640) {
      for (let index = 1; index < contextBoxes.length; index++) {
        expect(contextBoxes[index]!.y).toBeGreaterThan(contextBoxes[index - 1]!.y + contextBoxes[index - 1]!.height);
        expect(contextBoxes[index]!.width).toBeCloseTo(heroBox.width, 0);
      }
    } else {
      expect(contextBoxes[1]!.y).toBeCloseTo(contextBoxes[0]!.y, 0);
    }
    if (width < 1120) {
      const scrollArea = results.locator('.data-table-wrap');
      await scrollArea.evaluate((element) => { element.scrollLeft = 0; });
      await scrollArea.focus();
      await page.keyboard.press('ArrowRight');
      await expect.poll(() => scrollArea.evaluate((element) => element.scrollLeft)).toBeGreaterThan(0);
    }
    if (width === 1440 || width === 390) {
      await page.screenshot({ path: testInfo.outputPath(`evaluation-detail-${width}.png`), fullPage: true });
    }
  }
  await results.getByRole('searchbox', { name: 'Search assignments' }).fill(assignments[0]!.assignment_id);
  await expect(table.locator('tbody tr')).toHaveCount(1);
});

test('assignment analysis offers sortable grading and performance without wide IDs or badge piles', async ({ page }, testInfo) => {
  const tasks = ['final-response-diagnosis', 'instruction-bounded-count', 'instruction-classify-severity', 'instruction-constrain-json', 'instruction-exact-format', 'recovery-error-guided-retry', 'recovery-malformed-resource', 'recovery-tool-failure'];
  const criteria = ['Answer content', 'Tool trajectory', 'Role invoked', 'Declared tools', 'Governed inference', 'Homogeneous pipeline', 'Required evidence'];
  const run = { ...fixtureEvaluationSummaries[0]!, dataset_id: 'ds-table-analysis', run_id: 'assignment-analysis-run' };
  const assignments = tasks.map((task, index) => ({
    ...fixtureEnrichedAssignmentResult, dataset_id: run.dataset_id, run_id: run.run_id,
    assignment_id: `${index}${'abcdef0123456789'.repeat(4)}`.slice(0, 64), task_id: task, scenario_id: task,
    variant_id: 'qwen3-6-35b-a3b-q4-k-m', role: index % 2 === 0 ? 'primary' : 'assistant',
    terminal_status: index === 0 ? 'model_failed' : 'completed',
    failure_reason: index === 0 ? 'The final response did not identify the failed service or cite the observed error.' : undefined,
    scenario_summary: { ...fixtureEnrichedAssignmentResult.scenario_summary!, scenario_id: task,
      criteria: criteria.map((label) => ({ criterion_id: label.toLowerCase().replaceAll(' ', '-'), public_label: label, public_description: label, required: true, grading_method: 'deterministic' })),
    },
    semantic_grade_summaries: criteria.map((label, criterionIndex) => ({
      criterion_id: label.toLowerCase().replaceAll(' ', '-'), status: index === 0 && criterionIndex === 0 ? 'fail' : 'pass',
      grading_method: 'deterministic', explanation_code: index === 0 && criterionIndex === 0 ? 'criterion_failed' : 'criterion_passed',
    })),
    resource_summary: { latency_ms: { value: 900 + index * 3000 }, input_tokens: { value: 1000 + index * 400 }, output_tokens: { value: 120 + index * 240 }, retries: { value: index % 2 } },
    benchmark_observations: { timing: { generation_ms: { value: 2000 } }, unavailable_reasons: [] },
  }));
  await installMirror(page, [run, ...assignments]);
  await page.goto(`/evaluations/${run.dataset_id}/${run.run_id}?release=all`);
  const panel = page.getByRole('region', { name: 'Assignments (8)', exact: true });
  const table = panel.getByRole('table');
  await expect(table.locator('tbody tr')).toHaveCount(8);
  await page.getByRole('banner').getByRole('button', { name: 'Close navigation drawer' }).click();
  await expect(table.locator('.assignment-short-id').first()).toHaveText('0abcde…');
  await expect(table.getByRole('columnheader', { name: /Scope|Criteria/ })).toHaveCount(0);
  await expect(table.locator('.grade-badge-details')).toHaveCount(0);
  for (const width of [1920, 1280, 390]) {
    await page.setViewportSize({ width, height: 1000 });
    await page.evaluate(() => document.documentElement.setAttribute('data-theme', 'dark'));
    for (const view of ['Results', 'Grading', 'Performance']) {
      await panel.getByRole('button', { name: view, exact: true }).click();
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
      if (view === 'Grading') {
        await table.getByRole('button', { name: 'Sort by Answer content', exact: true }).click();
        await expect(table.locator('tbody tr').first().locator('.assignment-short-id')).toHaveAttribute('aria-label', assignments[0]!.assignment_id);
        await expect(table.locator('tbody tr').first().getByRole('link', { name: 'Fail', exact: true })).toBeVisible();
      }
      if (view === 'Performance') {
        await table.getByRole('button', { name: 'Sort by Duration', exact: true }).click();
        await expect(table.locator('tbody tr').first().locator('.assignment-short-id')).toHaveAttribute('aria-label', assignments[7]!.assignment_id);
      }
      // Reset scroll after sortable columns are brought into view, then capture the table itself.
      await panel.locator('.data-table-wrap').evaluate((element) => { element.scrollLeft = 0; });
      await panel.screenshot({ path: testInfo.outputPath(`assignments-${view.toLowerCase()}-${width}.png`) });
    }
  }
  await panel.getByRole('combobox', { name: 'Filter assignments by verdict' }).selectOption('model_failed');
  await expect(table.locator('tbody tr')).toHaveCount(1);
  await panel.getByRole('button', { name: 'Grading', exact: true }).click();
  await expect(table.locator('tbody tr')).toHaveCount(1);
  await expect(table.getByRole('button', { name: 'Sort by Answer content', exact: true })).toBeVisible();
  await table.getByRole('link', { name: 'Fail', exact: true }).click();
  await expect(page.getByRole('heading', { level: 1, name: tasks[0]! })).toBeVisible();
  await expect.poll(() => page.locator('#assignment-grades').evaluate((element) => element.getBoundingClientRect().top)).toBeLessThan(200);
});

test('a phone lands on the content, and opening a page from the drawer closes it', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await installMirror(page);
  await page.goto('/?release=all');
  const main = page.getByRole('main');
  const open = page.getByRole('banner').getByRole('button', { name: 'Open navigation drawer' });
  await expect(open).toHaveAttribute('aria-expanded', 'false');
  await expect(main.getByRole('region', { name: 'Leaderboard', exact: true })).toBeVisible();

  await open.click();
  const nav = page.getByRole('navigation', { name: 'Primary navigation' });
  await expect(nav).toBeInViewport();
  await nav.getByRole('link', { name: 'Models' }).click();
  await expect(page).toHaveURL(/\/models/);
  await expect(page.getByRole('banner').getByRole('button', { name: 'Open navigation drawer' })).toBeFocused();
  await expect(nav).toHaveCount(0);
});

test('the footer stays one row below desktop, shows the feed position, and keeps its links', async ({ page }) => {
  for (const width of [390, 900]) {
    await page.setViewportSize({ width, height: 844 });
    await installMirror(page);
    await page.goto('/?release=all');
    const footer = page.getByRole('contentinfo');
    await expect(footer.getByTestId('footer-telemetry')).toHaveText(/^Seq \d/);
    await expect(footer.getByTestId('footer-telemetry')).toBeInViewport();
    expect((await footer.boundingBox())!.height).toBeLessThan(36);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    for (const name of ['Methodology', /Source/]) {
      const link = footer.getByRole('link', { name });
      await link.scrollIntoViewIfNeeded();
      await expect(link).toBeInViewport();
    }
  }
});

test('section links land just below the top of the scrolling pane', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await installMirror(page);
  await page.goto('/methodology');
  const link = page.locator('.docs-sidebar-nav a').nth(5);
  const id = (await link.getAttribute('href'))!.slice(1);
  await link.click();
  await expect.poll(() => page.evaluate((target) => {
    const pane = document.querySelector('.app-main')!.getBoundingClientRect().top;
    return Math.round(document.getElementById(target)!.getBoundingClientRect().top - pane);
  }, id)).toBeLessThan(20);
});

test('top bar shows compact provider, model, and lit P/A/L status for 1 to 12 concurrent campaigns', async ({ page }, testInfo) => {
  const buildConcurrentFixture = (
    specs: Array<{
      provider: string;
      model: string;
      activeRoles: Array<'primary' | 'assistant' | 'lite'>;
      completedRoles?: Array<'primary' | 'assistant' | 'lite'>;
      done: number;
      total: number;
    }>,
  ) => {
    const records: object[] = [];
    specs.forEach((spec, index) => {
      const ds = `ds-live-top-${index}`;
      const runId = `top-run-${index}`;
      records.push({
        ...fixtureEvaluationSummaries[0]!,
        schema_version: '1.19.0',
        dataset_id: ds,
        run_id: runId,
        campaign_id: `camp-${index}`,
        quality_state: 'live_in_progress',
        lifecycle_state: 'running',
        run_status: 'running',
        primary_invocation_share: undefined,
        correlated_failure_rate: undefined,
        ended_at: undefined,
        verifier_state: 'not_run',
        verifier_failure_summary: undefined,
        headline_metrics: {
          pass_rate: { value: 1, unit: 'ratio', observed_count: spec.done, eligible_count: spec.done, unavailable_count: 0 },
          latency_p50_ms: { value: 640, unit: 'milliseconds', observed_count: spec.done, eligible_count: spec.done, unavailable_count: 0 },
          output_throughput_p50_tokens_per_second: { value: 62, unit: 'tokens_per_second', observed_count: spec.done, eligible_count: spec.done, unavailable_count: 0 },
        },
        assignment_total: spec.total,
        assignment_completed: spec.done,
        assignment_failed: 0,
        terminal_outcomes: {
          completed: spec.done,
          model_failed: 0,
          grader_failed: 0,
          invalid_evidence: 0,
          stopped: 0,
          provider_failed: 0,
          execution_failed: 0,
          escalated: 0,
        },
        model_role_mapping: { primary: spec.model, assistant: spec.model, lite: spec.model },
        started_at: new Date(Date.UTC(2026, 11, 25, 12, index)).toISOString(),
        observed_at: new Date(Date.UTC(2026, 11, 25, 12, 30, index)).toISOString(),
      });
      for (const role of ['primary', 'assistant', 'lite'] as const) {
        const doneRole = spec.completedRoles?.includes(role) ?? false;
        records.push({
          ...fixtureModelSummaries[0]!,
          schema_version: '1.19.0',
          dataset_id: ds,
          variant_id: spec.model,
          display_name: spec.model,
          role,
          backend_provider_class: spec.provider,
          quality_state: 'live_in_progress',
          inventory_only: !doneRole && !spec.activeRoles.includes(role),
          evaluation_coverage: doneRole ? 1 : 0.25,
          tool_calling_exclusions: 0,
        });
      }
      spec.activeRoles.forEach((role, roleIdx) => {
        records.push({
          schema_version: '1.19.0',
          ...FIXTURE_RELEASE,
          release_basis: 'PUBLIC_RELEASE_BASIS_RECORDED',
          kind: 'assignment_started',
          dataset_id: ds,
          run_id: runId,
          event_id: `top-ev-${index}-${roleIdx}`,
          assignment_id: `top-asgn-${index}-${roleIdx}`,
          task_id: `task-${role}-${index}`,
          variant_id: spec.model,
          role,
          quality_state: 'live_in_progress',
          lifecycle_status: 'running',
          completed: spec.done,
          total: spec.total,
          observed_at: new Date(Date.UTC(2026, 11, 25, 12, 35, index, roleIdx * 10)).toISOString(),
        });
      });
    });
    return records;
  };

  // 1) Single running campaign stays compact in the single 44px header bar.
  await page.setViewportSize({ width: 1440, height: 900 });
  await installMirror(page, buildConcurrentFixture([
    { provider: 'ollama', model: 'nemotron-3-5-bolt-e4b', activeRoles: ['primary'], done: 28, total: 75 },
  ]));
  await page.goto('/?release=all');
  await page.evaluate(() => document.documentElement.setAttribute('data-theme', 'dark'));
  const header = page.getByRole('banner');
  await expect(header.getByRole('link', { name: /Ollama · nemotron-3-5-bolt-e4b/i })).toBeVisible();
  expect((await header.boundingBox())!.height).toBeLessThanOrEqual(48);
  await header.screenshot({ path: testInfo.outputPath('topbar-1-campaign-1440-dark.png') });

  // 2) Four running campaigns fit inline in the 44px bar at 1440px.
  const fourSpecs = [
    { provider: 'anthropic', model: 'claude-sonnet-4-6', activeRoles: ['primary', 'assistant'] as Array<'primary' | 'assistant' | 'lite'>, done: 42, total: 75 },
    { provider: 'gemini', model: 'gemini-3-flash', activeRoles: ['assistant'] as Array<'primary' | 'assistant' | 'lite'>, completedRoles: ['primary'] as Array<'primary' | 'assistant' | 'lite'>, done: 55, total: 75 },
    { provider: 'ollama', model: 'nemotron-3-5-bolt-e4b', activeRoles: ['primary'] as Array<'primary' | 'assistant' | 'lite'>, done: 28, total: 75 },
    { provider: 'openai', model: 'gpt-5.4-mini', activeRoles: ['lite'] as Array<'primary' | 'assistant' | 'lite'>, completedRoles: ['primary', 'assistant'] as Array<'primary' | 'assistant' | 'lite'>, done: 67, total: 75 },
  ];
  await installMirror(page, buildConcurrentFixture(fourSpecs));
  await page.goto('/?release=all');
  await page.evaluate(() => document.documentElement.setAttribute('data-theme', 'dark'));
  await expect(header.locator('.header-campaign-tile')).toHaveCount(4);
  expect((await header.boundingBox())!.height).toBeLessThanOrEqual(48);
  await header.screenshot({ path: testInfo.outputPath('topbar-4-campaigns-1440-dark.png') });

  // 3) Twelve concurrent multi-provider campaigns expand into the full-width tray and stay visible at once.
  const twelveSpecs = [
    ...fourSpecs,
    { provider: 'anthropic', model: 'claude-haiku-4-5', activeRoles: ['lite'] as Array<'primary' | 'assistant' | 'lite'>, completedRoles: ['primary'] as Array<'primary' | 'assistant' | 'lite'>, done: 49, total: 75 },
    { provider: 'baseten', model: 'deepseek-v4', activeRoles: ['primary'] as Array<'primary' | 'assistant' | 'lite'>, done: 18, total: 75 },
    { provider: 'gemini', model: 'gemini-3-pro', activeRoles: ['primary'] as Array<'primary' | 'assistant' | 'lite'>, done: 12, total: 75 },
    { provider: 'mistral', model: 'mistral-large-4', activeRoles: ['assistant'] as Array<'primary' | 'assistant' | 'lite'>, completedRoles: ['primary'] as Array<'primary' | 'assistant' | 'lite'>, done: 38, total: 75 },
    { provider: 'nebius', model: 'qwen-4-35b', activeRoles: ['primary', 'lite'] as Array<'primary' | 'assistant' | 'lite'>, done: 61, total: 75 },
    { provider: 'openai', model: 'gpt-5.4-nano', activeRoles: ['lite'] as Array<'primary' | 'assistant' | 'lite'>, done: 70, total: 75 },
    { provider: 'openrouter', model: 'gemma-4-31b', activeRoles: ['assistant'] as Array<'primary' | 'assistant' | 'lite'>, done: 24, total: 75 },
    { provider: 'ztd-engine', model: 'hf.co/unsloth/Qwen3.5-9B-GGUF:Q4_K_M', activeRoles: ['primary'] as Array<'primary' | 'assistant' | 'lite'>, done: 33, total: 75 },
  ];
  await installMirror(page, buildConcurrentFixture(twelveSpecs));
  await page.goto('/?release=all');
  await expect(header.locator('.header-campaign-tile')).toHaveCount(12);
  await expect(header.getByRole('button', { name: /12 running/i })).toBeVisible();

  for (const shot of [
    { width: 1920, height: 1080, theme: 'dark', name: 'topbar-12-campaigns-1920-dark.png' },
    { width: 1440, height: 900, theme: 'dark', name: 'topbar-12-campaigns-1440-dark.png' },
    { width: 1440, height: 900, theme: 'light', name: 'topbar-12-campaigns-1440-light.png' },
    { width: 1280, height: 800, theme: 'dark', name: 'topbar-12-campaigns-1280-dark.png' },
    { width: 390, height: 844, theme: 'dark', name: 'topbar-12-campaigns-390-dark.png' },
  ]) {
    await page.setViewportSize({ width: shot.width, height: shot.height });
    await page.evaluate((theme) => document.documentElement.setAttribute('data-theme', theme), shot.theme);
    await expect(header.locator('.header-campaign-tile')).toHaveCount(12);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await header.screenshot({ path: testInfo.outputPath(shot.name) });
  }

  // Collapse and re-expand toggle works, and clicking a tile opens its evaluation detail page.
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.evaluate(() => document.documentElement.setAttribute('data-theme', 'dark'));
  const toggle = header.getByRole('button', { name: /12 running/i });
  await toggle.click();
  await expect(header.locator('.header-campaign-tile')).toHaveCount(0);
  await header.screenshot({ path: testInfo.outputPath('topbar-12-campaigns-collapsed-1440-dark.png') });
  await toggle.click();
  await expect(header.locator('.header-campaign-tile')).toHaveCount(12);

  await header.getByRole('link', { name: /Gemini · gemini-3-flash/i }).click();
  await expect(page).toHaveURL(/\/evaluations\/ds-live-top-1\/top-run-1/);
});

test('Runs drawer pins running runs at the top by start time and truncates long formation model names without horizontal overflow', async ({ page }, testInfo) => {
  const longAssistant = 'gemma4-e4b-zero-trust-ztd-halo-parity-e1-Q4_K_M';
  const longSingleModel = 'granite4.2-8b-ztd-gold-rt-smpo-v2-ultra-long-variant-name-Q4_K_M';

  const makeHeadlineMetrics = (passed: number, total: number) => ({
    pass_rate: { value: total > 0 ? passed / total : 0, unit: 'ratio', observed_count: total, eligible_count: total, unavailable_count: 0 },
    latency_p50_ms: { value: 640, unit: 'milliseconds', observed_count: total, eligible_count: total, unavailable_count: 0 },
    output_throughput_p50_tokens_per_second: { value: 62, unit: 'tokens_per_second', observed_count: total, eligible_count: total, unavailable_count: 0 },
  });

  const makeEvalRecord = (overrides: Record<string, unknown>, passed: number, failed: number) => ({
    ...fixtureEvaluationSummaries[0]!,
    schema_version: '1.19.0',
    primary_invocation_share: undefined,
    correlated_failure_rate: undefined,
    verifier_failure_summary: undefined,
    headline_metrics: makeHeadlineMetrics(passed, passed + failed),
    ...overrides,
  });

  const makeModelSummary = (
    datasetId: string,
    role: 'primary' | 'assistant' | 'lite',
    variantId: string,
    passRate: number,
    completed: number,
    failed: number,
  ) => ({
    ...fixtureModelSummaries[0]!,
    schema_version: '1.19.0',
    dataset_id: datasetId,
    quality_state: 'live_in_progress',
    observed_at: '2026-12-27T09:00:00Z',
    variant_id: variantId,
    display_name: variantId,
    role,
    inventory_only: false,
    evaluation_coverage: 0.7,
    terminal_outcomes: {
      completed,
      model_failed: failed,
      grader_failed: 0,
      invalid_evidence: 0,
      stopped: 0,
      provider_failed: 0,
      execution_failed: 0,
      escalated: 0,
    },
    pass_rate: { estimate: passRate, lower: 0, upper: 1, denominator: completed + failed },
    tool_calling_exclusions: 0,
  });

  const records = [
    makeEvalRecord({
      dataset_id: 'ds-drawer-running-newest',
      run_id: 'v1181-ds148-form-hybrid-gpt6-luna-1798388820',
      campaign_id: 'v1181-ds148-form-hybrid-gpt6-luna',
      suite_id: 'default-suite',
      evaluation_unit: 'system',
      governance_posture: 'consensus',
      quality_state: 'live_in_progress',
      lifecycle_state: 'running',
      run_status: 'running',
      verifier_state: 'not_run',
      assignment_total: 200,
      assignment_completed: 118,
      assignment_failed: 15,
      terminal_outcomes: {
        completed: 118,
        model_failed: 15,
        grader_failed: 0,
        invalid_evidence: 0,
        stopped: 0,
        provider_failed: 0,
        execution_failed: 0,
        escalated: 0,
      },
      started_at: '2026-12-27T08:27:00Z',
      ended_at: undefined,
      observed_at: '2026-12-27T09:00:00Z',
      run_seconds: 1627,
      model_role_mapping: {
        primary: 'gpt-6-luna',
        assistant: longAssistant,
        lite: 'gemma4-e4b-ztd-lite',
      },
    }, 118, 15),
    makeModelSummary('ds-drawer-running-newest', 'primary', 'gpt-6-luna', 0.9, 45, 5),
    makeModelSummary('ds-drawer-running-newest', 'assistant', longAssistant, 0.85, 34, 6),
    makeModelSummary('ds-drawer-running-newest', 'lite', 'gemma4-e4b-ztd-lite', 1.0, 39, 0),
    makeEvalRecord({
      dataset_id: 'ds-drawer-verified-middle',
      run_id: 'v1181-ahs3-bb-k2-horizon-4b-1798387878',
      campaign_id: 'v1181-ahs3-bb-k2-horizon-4b',
      suite_id: 'assistant-high-signal',
      evaluation_unit: 'model',
      governance_posture: 'consensus',
      quality_state: 'exploratory_verified',
      lifecycle_state: 'completed',
      run_status: 'verified',
      verifier_state: 'passed',
      verification_metadata: {
        provenance: 'bound',
        verifier_state: 'passed',
        verifier_release_version: 'v1.18.1',
        verifier_contract_version: '1.19.0',
        report_digest: 'a'.repeat(64),
        population_digest: 'b'.repeat(64),
        verified_at: '2026-12-27T08:23:00Z',
      },
      assignment_total: 32,
      assignment_completed: 20,
      assignment_failed: 12,
      terminal_outcomes: {
        completed: 20,
        model_failed: 12,
        grader_failed: 0,
        invalid_evidence: 0,
        stopped: 0,
        provider_failed: 0,
        execution_failed: 0,
        escalated: 0,
      },
      started_at: '2026-12-27T08:11:00Z',
      ended_at: '2026-12-27T08:22:00Z',
      observed_at: '2026-12-27T08:23:00Z',
      run_seconds: 652,
      model_role_mapping: { primary: 'K2-Horizon-4B-Q4_K_M' },
    }, 20, 12),
    makeEvalRecord({
      dataset_id: 'ds-drawer-running-older',
      run_id: 'v1181-ds148-hosted-gemini-helium-1798386720',
      campaign_id: 'v1181-ds148-hosted-gemini-helium',
      suite_id: 'default-suite',
      evaluation_unit: 'system',
      governance_posture: 'consensus',
      quality_state: 'live_in_progress',
      lifecycle_state: 'running',
      run_status: 'running',
      verifier_state: 'not_run',
      assignment_total: 200,
      assignment_completed: 181,
      assignment_failed: 7,
      terminal_outcomes: {
        completed: 181,
        model_failed: 7,
        grader_failed: 0,
        invalid_evidence: 0,
        stopped: 0,
        provider_failed: 0,
        execution_failed: 0,
        escalated: 0,
      },
      started_at: '2026-12-27T07:52:00Z',
      ended_at: undefined,
      observed_at: '2026-12-27T09:00:00Z',
      run_seconds: 3532,
      model_role_mapping: {
        primary: 'gemini-helium',
        assistant: 'gemini-helium',
        lite: 'gemini-helium',
      },
    }, 181, 7),
    makeModelSummary('ds-drawer-running-older', 'primary', 'gemini-helium', 0.97, 65, 2),
    makeModelSummary('ds-drawer-running-older', 'assistant', 'gemini-helium', 0.95, 57, 3),
    makeModelSummary('ds-drawer-running-older', 'lite', 'gemini-helium', 1.0, 59, 0),
    makeEvalRecord({
      dataset_id: 'ds-drawer-verified-older',
      run_id: 'v1181-ahs3-bb-granite42-8b-smpo-v2-1798386000',
      campaign_id: 'v1181-ahs3-bb-granite42-8b-smpo-v2',
      suite_id: 'assistant-high-signal',
      evaluation_unit: 'model',
      governance_posture: 'consensus',
      quality_state: 'exploratory_verified',
      lifecycle_state: 'completed',
      run_status: 'verified',
      verifier_state: 'passed',
      verification_metadata: {
        provenance: 'bound',
        verifier_state: 'passed',
        verifier_release_version: 'v1.18.1',
        verifier_contract_version: '1.19.0',
        report_digest: 'c'.repeat(64),
        population_digest: 'd'.repeat(64),
        verified_at: '2026-12-27T08:10:00Z',
      },
      assignment_total: 32,
      assignment_completed: 19,
      assignment_failed: 12,
      terminal_outcomes: {
        completed: 19,
        model_failed: 12,
        grader_failed: 0,
        invalid_evidence: 1,
        stopped: 0,
        provider_failed: 0,
        execution_failed: 0,
        escalated: 0,
      },
      started_at: '2026-12-27T07:52:00Z',
      ended_at: '2026-12-27T08:09:00Z',
      observed_at: '2026-12-27T08:10:00Z',
      run_seconds: 1005,
      model_role_mapping: { primary: longSingleModel },
    }, 19, 12),
  ];

  await installMirror(page, records);
  await page.goto('/live?release=all');
  await page.evaluate(() => document.documentElement.setAttribute('data-theme', 'dark'));

  const drawer = page.locator('.nav-drawer');
  const runList = page.locator('.nav-drawer .campaign-evidence-list');
  await expect(runList.locator(':scope > li')).toHaveCount(4);

  // Running runs appear at the top (newest started first), followed by verified runs (newest started first).
  const runIds = await runList.locator(':scope > li .campaign-evidence-run-id a').allTextContents();
  expect(runIds).toEqual([
    'v1181-ds148-form-hybrid-gpt6-luna-1798388820',
    'v1181-ds148-hosted-gemini-helium-1798386720',
    'v1181-ahs3-bb-k2-horizon-4b-1798387878',
    'v1181-ahs3-bb-granite42-8b-smpo-v2-1798386000',
  ]);

  for (const viewport of [
    { width: 1920, height: 1080 },
    { width: 1440, height: 900 },
    { width: 900, height: 900 },
    { width: 390, height: 844 },
  ]) {
    await page.setViewportSize(viewport);
    if (viewport.width <= 768) {
      const openBtn = page.getByRole('button', { name: 'Open navigation drawer' });
      if (await openBtn.isVisible()) await openBtn.click();
    }
    const metrics = await runList.evaluate((list) => {
      const listRect = list.getBoundingClientRect();
      const maxChildRight = Math.max(
        ...Array.from(
          list.querySelectorAll(
            '.campaign-evidence-row, .campaign-evidence-roles-formation, .campaign-evidence-role-item, .campaign-evidence-role-header, .campaign-evidence-role-rate, .campaign-outcome-track-role',
          ),
        ).map((el) => el.getBoundingClientRect().right),
      );
      return {
        scrollWidth: list.scrollWidth,
        clientWidth: list.clientWidth,
        listRight: listRect.right,
        maxChildRight,
      };
    });
    expect(metrics.scrollWidth).toBeLessThanOrEqual(metrics.clientWidth + 1);
    expect(metrics.maxChildRight).toBeLessThanOrEqual(metrics.listRight + 1);

    if (viewport.width === 1440 || viewport.width === 390) {
      await drawer.screenshot({ path: testInfo.outputPath(`runs-drawer-${viewport.width}-dark.png`) });
    }
  }
});
