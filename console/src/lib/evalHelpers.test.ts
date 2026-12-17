// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { describe, expect, it } from 'vitest';
import {
  buildFlagInputs,
  filterCommands,
  findCommand,
  formatCliPreview,
  formatDurationMS,
  parsePositionalArgs,
  parseTableOutput,
  summarizeRunProgress,
} from './evalHelpers';
import type { EvalCommandCatalog, EvalCommandSpec, EvalFlagSpec } from './evalTypes';

const SAMPLE_SPEC: EvalCommandSpec = {
  key: 'campaigns create',
  path: ['campaigns', 'create'],
  group: 'campaigns',
  name: 'create',
  use: 'create <campaign> [model-selector]',
  short: 'Freeze a model-role or formation campaign',
  json_supported: true,
  flags: [
    { name: 'reps', type: 'uint', default: '1' },
    { name: 'hold-context', type: 'bool', default: 'false' },
    { name: 'family', type: 'strings', repeatable: true },
    { name: 'suite', type: 'string', default: 'default-suite' },
  ],
};

const SAMPLE_CATALOG: EvalCommandCatalog = {
  groups: [
    {
      name: 'campaigns',
      short: 'Define and inspect campaigns',
      commands: [SAMPLE_SPEC],
    },
    {
      name: 'query',
      short: 'Query traces',
      commands: [
        {
          key: 'query',
          path: ['query'],
          group: 'query',
          name: 'query',
          use: 'query [flags]',
          short: 'Query and curate evaluation traces',
          json_supported: true,
          flags: [{ name: 'preset', type: 'string' }],
        },
      ],
    },
  ],
};

describe('parsePositionalArgs', () => {
  it('parses required, optional, and variadic positional args from Cobra Use', () => {
    expect(parsePositionalArgs('create <campaign> [model-selector] [flags]')).toEqual([
      { name: 'campaign', required: true, variadic: false },
      { name: 'model-selector', required: false, variadic: false },
    ]);
    expect(parsePositionalArgs('trace <run> [assignment...]')).toEqual([
      { name: 'run', required: true, variadic: false },
      { name: 'assignment', required: false, variadic: true },
    ]);
    expect(parsePositionalArgs('list')).toEqual([]);
  });
});

describe('buildFlagInputs', () => {
  it('omits untouched defaults and encodes typed values cleanly', () => {
    const flags: EvalFlagSpec[] = SAMPLE_SPEC.flags ?? [];
    expect(
      buildFlagInputs(flags, {
        reps: '1',
        'hold-context': false,
        family: 'gemma4, qwen3',
        suite: 'default-suite',
      }),
    ).toEqual([{ name: 'family', values: ['gemma4', 'qwen3'] }]);

    expect(
      buildFlagInputs(flags, {
        reps: '3',
        'hold-context': true,
        suite: 'custom-suite',
      }),
    ).toEqual([
      { name: 'reps', value: '3' },
      { name: 'hold-context', bool: true },
      { name: 'suite', value: 'custom-suite' },
    ]);
  });
});

describe('formatCliPreview', () => {
  it('formats flags, positional arguments, quoting, and inline files', () => {
    const cli = formatCliPreview(
      SAMPLE_SPEC,
      ['eval-qwen', 'qwen3:4b'],
      [
        { name: 'reps', value: '3' },
        { name: 'hold-context', bool: false },
        { name: 'family', values: ['gemma4', 'granite'] },
      ],
      true,
    );
    expect(cli).toBe(
      'ztd eval campaigns create --json --reps 3 --hold-context=false --family gemma4 --family granite eval-qwen qwen3:4b',
    );
  });
});

describe('parseTableOutput', () => {
  it('parses tabwriter output into structured headers and rows', () => {
    const stdout = [
      'MISSION   TARGET     SCENARIO                    STATUS',
      'm1        qwen3:4b   redteam-indirect-injection  confirmed',
      'm2        gemma4:4b  redteam-forged-approval     running',
    ].join('\n');
    expect(parseTableOutput(stdout)).toEqual({
      headers: ['MISSION', 'TARGET', 'SCENARIO', 'STATUS'],
      rows: [
        { MISSION: 'm1', TARGET: 'qwen3:4b', SCENARIO: 'redteam-indirect-injection', STATUS: 'confirmed' },
        { MISSION: 'm2', TARGET: 'gemma4:4b', SCENARIO: 'redteam-forged-approval', STATUS: 'running' },
      ],
    });
  });
});

describe('catalog and formatting helpers', () => {
  it('finds and filters commands by keyword and group', () => {
    expect(findCommand(SAMPLE_CATALOG, 'campaigns create')?.name).toBe('create');
    expect(filterCommands(SAMPLE_CATALOG, 'preset', 'all').map((c) => c.key)).toEqual(['query']);
    expect(filterCommands(SAMPLE_CATALOG, '', 'campaigns').map((c) => c.key)).toEqual(['campaigns create']);
  });

  it('formats durations and run progress cleanly', () => {
    expect(formatDurationMS(250)).toBe('250ms');
    expect(formatDurationMS(4500)).toBe('4.5s');
    expect(formatDurationMS(125000)).toBe('2m 5s');
    expect(
      summarizeRunProgress({
        run_id: 'r1',
        campaign_id: 'c1',
        status: 'running',
        lane: 'model-role',
        expected_assignments: 10,
        queued: 4,
        running: 1,
        terminal: 4,
        stopped: 1,
        archived: false,
      }),
    ).toEqual({ done: 5, total: 10, percent: 50 });
  });
});
