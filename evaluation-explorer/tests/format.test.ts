// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { describe, it, expect } from 'vitest';
import {
  splitModelName,
  formatPercent,
  formatNumber,
  formatLatency,
  formatThroughput,
  formatTokens,
  formatDuration,
  formatTimestamp,
  metricDisplay,
  abbreviateAssignmentId,
  formatRank,
} from '../src/utils/format';

describe('formatPercent', () => {
  it('formats a proportion as a percentage', () => {
    expect(formatPercent(0.82)).toBe('82.0%');
  });

  it('formats with custom fraction digits', () => {
    expect(formatPercent(0.8234, 2)).toBe('82.34%');
  });

  it('returns Unavailable for non-finite values', () => {
    expect(formatPercent(Number.NaN)).toBe('Unavailable');
    expect(formatPercent(Number.POSITIVE_INFINITY)).toBe('Unavailable');
  });
});

describe('formatNumber', () => {
  it('formats integers with locale separators', () => {
    expect(formatNumber(1125)).toBe('1,125');
  });

  it('formats with fraction digits', () => {
    expect(formatNumber(1234.5, 1)).toBe('1,234.5');
  });
});

describe('formatLatency', () => {
  it('formats sub-second latency in milliseconds', () => {
    expect(formatLatency(820)).toBe('820 ms');
  });

  it('formats multi-second latency in seconds', () => {
    expect(formatLatency(2100)).toBe('2.10 s');
  });

  it('returns Unavailable for non-finite values', () => {
    expect(formatLatency(Number.NaN)).toBe('Unavailable');
  });
});

describe('formatThroughput', () => {
  it('formats tokens per second compactly', () => {
    expect(formatThroughput(42.1)).toBe('42.1 tok/s');
  });

  it('formats large throughput compactly', () => {
    expect(formatThroughput(1200)).toBe('1.2K tok/s');
  });
});

describe('formatTokens', () => {
  it('formats token counts compactly', () => {
    expect(formatTokens(20185634)).toBe('20.2M tok');
  });
});

describe('formatDuration', () => {
  it('formats seconds under a minute', () => {
    expect(formatDuration(45)).toBe('45s');
  });

  it('formats minutes', () => {
    expect(formatDuration(90)).toBe('1m 30s');
  });

  it('formats hours', () => {
    expect(formatDuration(21600)).toBe('6h');
  });

  it('returns Unavailable for negative values', () => {
    expect(formatDuration(-1)).toBe('Unavailable');
  });
});

describe('formatTimestamp', () => {
  it('formats a valid ISO timestamp', () => {
    const result = formatTimestamp('2026-09-14T08:00:00Z');
    expect(result).not.toBe('Unavailable');
    expect(result).toContain('2026');
  });

  it('returns Unavailable for undefined', () => {
    expect(formatTimestamp(undefined)).toBe('Unavailable');
  });

  it('returns Unavailable for invalid date', () => {
    expect(formatTimestamp('not-a-date')).toBe('Unavailable');
  });
});

describe('metricDisplay', () => {
  it('renders a present value using the formatter', () => {
    const result = metricDisplay({ value: 0.82 }, formatPercent);
    expect(result.text).toBe('82.0%');
    expect(result.unavailable).toBe(false);
  });

  it('renders Unavailable when value is missing', () => {
    const result = metricDisplay({ unavailable_reason: 'not observed' }, formatPercent);
    expect(result.text).toBe('Unavailable');
    expect(result.unavailable).toBe(true);
    expect(result.reason).toBe('not observed');
  });

  it('renders Unavailable when metric is undefined', () => {
    const result = metricDisplay(undefined, formatPercent);
    expect(result.text).toBe('Unavailable');
    expect(result.unavailable).toBe(true);
    expect(result.reason).toBe('not observed');
  });
});

describe('abbreviateAssignmentId', () => {
  it('returns em-dash for undefined or empty or dash', () => {
    expect(abbreviateAssignmentId(undefined)).toBe('—');
    expect(abbreviateAssignmentId('')).toBe('—');
    expect(abbreviateAssignmentId('—')).toBe('—');
  });

  it('leaves IDs of 6 or fewer characters unchanged', () => {
    expect(abbreviateAssignmentId('asg-1')).toBe('asg-1');
    expect(abbreviateAssignmentId('abxyzx')).toBe('abxyzx');
  });

  it('abbreviates IDs longer than 6 characters to first 6 chars followed by ellipsis', () => {
    expect(abbreviateAssignmentId('assignment-1')).toBe('assign…');
    expect(abbreviateAssignmentId('asg-live-001')).toBe('asg-li…');
    expect(abbreviateAssignmentId('asg-ifeval-001')).toBe('asg-if…');
    expect(abbreviateAssignmentId('abxyzx12345')).toBe('abxyzx…');
  });
});

describe('formatRank', () => {
  it('formats ordinal ranks 1st, 2nd, 3rd, and 4th correctly', () => {
    expect(formatRank(1)).toBe('1st');
    expect(formatRank(2)).toBe('2nd');
    expect(formatRank(3)).toBe('3rd');
    expect(formatRank(4)).toBe('4th');
    expect(formatRank(5)).toBe('5th');
  });

  it('formats teen numbers with th suffix', () => {
    expect(formatRank(11)).toBe('11th');
    expect(formatRank(12)).toBe('12th');
    expect(formatRank(13)).toBe('13th');
    expect(formatRank(14)).toBe('14th');
  });

  it('formats larger numbers correctly', () => {
    expect(formatRank(21)).toBe('21st');
    expect(formatRank(22)).toBe('22nd');
    expect(formatRank(23)).toBe('23rd');
    expect(formatRank(24)).toBe('24th');
    expect(formatRank(101)).toBe('101st');
    expect(formatRank(111)).toBe('111th');
    expect(formatRank(112)).toBe('112th');
    expect(formatRank(121)).toBe('121st');
  });

  it('returns Unavailable for non-finite or invalid numbers', () => {
    expect(formatRank(0)).toBe('Unavailable');
    expect(formatRank(-1)).toBe('Unavailable');
    expect(formatRank(1.5)).toBe('Unavailable');
    expect(formatRank(Number.NaN)).toBe('Unavailable');
  });
});

describe('splitModelName', () => {
  it('reads a Hugging Face pull as its repository, from its owner and quantization', () => {
    expect(splitModelName('hf.co/unsloth/Qwen3.5-9B-GGUF:Q4_K_M')).toEqual({ label: 'Qwen3.5-9B', source: 'hf.co/unsloth · Q4_K_M' });
    expect(splitModelName('hf.co/Salesforce/xLAM-2-3b-fc-r-gguf:latest')).toEqual({ label: 'xLAM-2-3b-fc-r', source: 'hf.co/Salesforce' });
  });

  it('reads a namespaced tag as the model from its namespace and keeps plain names whole', () => {
    expect(splitModelName('Randomblock1/nemotron-nano:8b')).toEqual({ label: 'nemotron-nano:8b', source: 'Randomblock1' });
    expect(splitModelName('gemma4:12b-it-qat')).toEqual({ label: 'gemma4:12b-it-qat' });
    expect(splitModelName('Gemini 3.6 Flash')).toEqual({ label: 'Gemini 3.6 Flash' });
  });
});
