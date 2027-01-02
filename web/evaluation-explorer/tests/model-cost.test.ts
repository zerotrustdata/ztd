// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import {
  DEFAULT_ESTIMATED_INPUT_TOKENS_PER_TASK,
  estimateFormationCost,
  estimateModelCost,
  formatCostAxisTick,
  formatCostPer1kTasks,
  hostingSegmentOf,
  lookupHostedTokenPricing,
  providerSegmentKey,
  providerSegmentLabel,
} from '../src/content/model-cost';

describe('model-cost', () => {
  it('scales self-hosted cost monotonically with model size and latency', () => {
    const small = estimateModelCost({
      backendProviderClass: 'llamacpp',
      parameterCount: 2_000_000_000,
      latencyMs: 1000,
      outputTokens: 120,
    });
    const medium = estimateModelCost({
      backendProviderClass: 'llamacpp',
      parameterCount: 8_000_000_000,
      latencyMs: 1000,
      outputTokens: 120,
    });
    const large = estimateModelCost({
      backendProviderClass: 'ollama',
      parameterCount: 32_000_000_000,
      latencyMs: 4000,
      outputTokens: 120,
    });

    expect(small?.kind).toBe('self-hosted');
    expect(medium?.kind).toBe('self-hosted');
    expect(large?.kind).toBe('self-hosted');
    expect(medium!.usdPer1kTasks).toBeGreaterThan(small!.usdPer1kTasks);
    expect(large!.usdPer1kTasks).toBeGreaterThan(medium!.usdPer1kTasks);
  });

  it('prefers artifact_size_bytes over parameter_count when both are available for local models', () => {
    const q4 = estimateModelCost({
      backendProviderClass: 'llamacpp',
      parameterCount: 8_000_000_000,
      artifactSizeBytes: 4.5 * 2 ** 30,
      latencyMs: 2000,
    });
    const q8 = estimateModelCost({
      backendProviderClass: 'llamacpp',
      parameterCount: 8_000_000_000,
      artifactSizeBytes: 8.5 * 2 ** 30,
      latencyMs: 2000,
    });

    expect(q4?.kind).toBe('self-hosted');
    expect(q8?.kind).toBe('self-hosted');
    if (q4?.kind === 'self-hosted' && q8?.kind === 'self-hosted') {
      expect(q4.footprintSource).toBe('artifact_bytes');
      expect(q8.vramGiB).toBeGreaterThan(q4.vramGiB);
      expect(q8.usdPer1kTasks).toBeGreaterThan(q4.usdPer1kTasks);
    }
  });

  it('returns undefined for local models missing both size and artifact bytes', () => {
    expect(estimateModelCost({ backendProviderClass: 'ollama', latencyMs: 1200, outputTokens: 100 })).toBeUndefined();
  });

  it('prices remote-hosted models from published token rates using observed or baseline input tokens', () => {
    const withObserved = estimateModelCost({
      backendProviderClass: 'openai',
      servedModelTag: 'gpt-5.4',
      variantId: 'gpt-5-4',
      latencyMs: 3200,
      inputTokens: 2000,
      outputTokens: 400,
    });
    expect(withObserved?.kind).toBe('remote-hosted');
    if (withObserved?.kind === 'remote-hosted') {
      expect(withObserved.inputTokensEstimated).toBe(false);
      // (2000 * 2.50 + 400 * 15.0) / 1000 = 11.00 USD / 1k tasks
      expect(withObserved.usdPer1kTasks).toBeCloseTo(11.0, 6);
    }

    const withBaseline = estimateModelCost({
      backendProviderClass: 'gemini',
      servedModelTag: 'gemini-3.6-flash',
      variantId: 'gemini-3-6-flash',
      latencyMs: 1800,
      outputTokens: 400,
    });
    expect(withBaseline?.kind).toBe('remote-hosted');
    if (withBaseline?.kind === 'remote-hosted') {
      expect(withBaseline.inputTokensEstimated).toBe(true);
      expect(withBaseline.inputTokens).toBe(DEFAULT_ESTIMATED_INPUT_TOKENS_PER_TASK);
      // (2500 * 0.75 + 400 * 3.75) / 1000 = 3.375 USD / 1k tasks
      expect(withBaseline.usdPer1kTasks).toBeCloseTo(3.375, 6);
    }
  });

  it('matches every model in the frozen hosted provider baseline snapshot', () => {
    const raw = JSON.parse(readFileSync('../../eval/provider-snapshots/v1.14.0-hosted-providers.json', 'utf8')) as {
      providers: Array<{ provider: string; models: Array<{ model_id: string }> }>;
    };
    const missing: string[] = [];
    for (const provider of raw.providers) {
      for (const model of provider.models) {
        const rate = lookupHostedTokenPricing(provider.provider, model.model_id);
        if (!rate) missing.push(`${provider.provider}/${model.model_id}`);
      }
    }
    expect(missing).toEqual([]);
  });

  it('prices newly added v1.18/v1.19 hosted models with exact published API rates', () => {
    expect(lookupHostedTokenPricing('gemini', 'gemini-helium')).toEqual({
      inputUsdPerMTok: 1.50,
      outputUsdPerMTok: 7.50,
    });
    expect(lookupHostedTokenPricing('openrouter', 'google/gemini-helium')).toEqual({
      inputUsdPerMTok: 1.50,
      outputUsdPerMTok: 7.50,
    });
    expect(lookupHostedTokenPricing('openrouter', 'anthropic/claude-haiku-5.5', 'anthropic-claude-haiku-5-5')).toEqual({
      inputUsdPerMTok: 0.10,
      outputUsdPerMTok: 0.50,
    });
    expect(lookupHostedTokenPricing('openrouter', 'anthropic/claude-sonnet-5.6', 'anthropic-claude-sonnet-5-6')).toEqual({
      inputUsdPerMTok: 2.0,
      outputUsdPerMTok: 10.0,
    });
    expect(lookupHostedTokenPricing('mistral', 'mistral-5-nano')).toEqual({
      inputUsdPerMTok: 0.105,
      outputUsdPerMTok: 0.30,
    });
    expect(lookupHostedTokenPricing('mistral', 'mistral-5-flash')).toEqual({
      inputUsdPerMTok: 0.21,
      outputUsdPerMTok: 0.60,
    });
    expect(lookupHostedTokenPricing('openrouter', 'mistralai/mistral-5-nano')).toEqual({
      inputUsdPerMTok: 0.042,
      outputUsdPerMTok: 0.12,
    });
    expect(lookupHostedTokenPricing('openrouter', 'mistralai/mistral-5-flash')).toEqual({
      inputUsdPerMTok: 0.084,
      outputUsdPerMTok: 0.24,
    });
    expect(lookupHostedTokenPricing('openrouter', 'moonshotai/kimi-k3.2-flash', 'moonshotai-kimi-k3-2-flash')).toEqual({
      inputUsdPerMTok: 0.30,
      outputUsdPerMTok: 1.20,
    });
  });

  it('prices xAI Grok 4.20, 4.3, and 4.5-4.7 models across dotted, hyphenated, and underscored identifiers', () => {
    expect(hostingSegmentOf('xai')).toBe('remote-hosted');
    expect(providerSegmentKey('xai')).toBe('xai');
    expect(providerSegmentLabel('xai')).toBe('xAI');

    const grok420Rate = { inputUsdPerMTok: 1.25, outputUsdPerMTok: 2.50 };
    for (const [provider, tag, variantId] of [
      ['xai', 'grok-4-20', 'grok-4-20'],
      ['xai', 'grok-4.20', 'grok-4-20'],
      ['xai', 'grok-4_20', undefined],
      ['xai', 'grok-4.3', 'grok-4-3'],
      ['xai', 'grok-4-3', undefined],
      ['openrouter', 'x-ai/grok-4-20-beta', 'x-ai-grok-4-20-beta'],
    ] as const) {
      expect(lookupHostedTokenPricing(provider, tag, variantId), `${provider}/${tag}`).toEqual(grok420Rate);
    }

    const grok45Rate = { inputUsdPerMTok: 2.00, outputUsdPerMTok: 6.00 };
    for (const tag of ['grok-4.5', 'grok-4.6', 'grok-4.7', 'grok-4-5', 'grok-4-6', 'grok-4-7', 'grok-4_6']) {
      expect(lookupHostedTokenPricing('xai', tag), tag).toEqual(grok45Rate);
    }

    const est = estimateModelCost({
      backendProviderClass: 'xai',
      servedModelTag: 'grok-4-20',
      variantId: 'grok-4-20',
      inputTokens: 2000,
      outputTokens: 400,
      latencyMs: 1500,
    });
    expect(est?.kind).toBe('remote-hosted');
    if (est?.kind === 'remote-hosted') {
      // (2000 * 1.25 + 400 * 2.50) / 1000 = 3.50 USD / 1k tasks
      expect(est.usdPer1kTasks).toBeCloseTo(3.5, 6);
    }
  });

  it('returns undefined for completely unknown hosted models instead of fabricating prices', () => {
    expect(lookupHostedTokenPricing('openai', 'unrecognized-custom-model-xyz')).toBeUndefined();
    expect(
      estimateModelCost({
        backendProviderClass: 'openai',
        servedModelTag: 'unrecognized-custom-model-xyz',
        outputTokens: 200,
        latencyMs: 1000,
      }),
    ).toBeUndefined();
  });

  it('classifies hosting and provider segments cleanly and formats costs across magnitudes', () => {
    expect(hostingSegmentOf('llamacpp')).toBe('self-hosted');
    expect(hostingSegmentOf(undefined)).toBe('self-hosted');
    expect(hostingSegmentOf('gemini')).toBe('remote-hosted');
    expect(providerSegmentKey('ollama')).toBe('local');
    expect(providerSegmentKey('openai')).toBe('openai');
    expect(providerSegmentLabel('local')).toBe('Self-hosted');
    expect(providerSegmentLabel('openrouter')).toBe('OpenRouter');
    expect(providerSegmentLabel('multi')).toBe('Multi-provider');

    expect(formatCostPer1kTasks(0.0004)).toBe('<$0.001');
    expect(formatCostPer1kTasks(0.0042)).toBe('$0.0042');
    expect(formatCostPer1kTasks(0.045)).toBe('$0.045');
    expect(formatCostPer1kTasks(1.64)).toBe('$1.64');
    expect(formatCostPer1kTasks(18.5)).toBe('$18.5');
    expect(formatCostPer1kTasks(142)).toBe('$142');
    expect(formatCostAxisTick(0.01)).toBe('$0.01');
    expect(formatCostAxisTick(1)).toBe('$1');
    expect(formatCostAxisTick(100)).toBe('$100');
  });

  it('prices hybrid and multi-provider formations by assignment-weighted slot costs and fails closed on unpriced slots', () => {
    const primaryInput = {
      backendProviderClass: 'openai',
      servedModelTag: 'gpt-5.4',
      inputTokens: 2000,
      outputTokens: 400,
      latencyMs: 3000,
    };
    const assistantInput = {
      backendProviderClass: 'llamacpp',
      parameterCount: 4_000_000_000,
      latencyMs: 1500,
      outputTokens: 200,
    };
    const liteInput = {
      backendProviderClass: 'llamacpp',
      parameterCount: 1_000_000_000,
      latencyMs: 500,
      outputTokens: 80,
    };

    const pCost = estimateModelCost(primaryInput)!;
    const aCost = estimateModelCost(assistantInput)!;
    const lCost = estimateModelCost(liteInput)!;

    const hybrid = estimateFormationCost([
      { role: 'primary', weight: 2, input: primaryInput },
      { role: 'assistant', weight: 2, input: assistantInput },
      { role: 'lite', weight: 1, input: liteInput },
    ]);
    expect(hybrid?.kind).toBe('blended');
    if (hybrid?.kind === 'blended') {
      const expected = (2 * pCost.usdPer1kTasks + 2 * aCost.usdPer1kTasks + 1 * lCost.usdPer1kTasks) / 5;
      expect(hybrid.usdPer1kTasks).toBeCloseTo(expected, 6);
      expect(hybrid.summary).toContain('P:');
      expect(hybrid.summary).toContain('A:');
      expect(hybrid.summary).toContain('L:');
    }

    // Unknown pricing on any hosted slot fails closed rather than understating formation cost.
    const unpriced = estimateFormationCost([
      { role: 'primary', weight: 1, input: { backendProviderClass: 'openai', servedModelTag: 'custom-unpriced', outputTokens: 200, latencyMs: 1000 } },
      { role: 'assistant', weight: 1, input: assistantInput },
      { role: 'lite', weight: 1, input: liteInput },
    ]);
    expect(unpriced).toBeUndefined();

    // All-local whole-stack fallback works when no per-slot metrics are available.
    const fallback = estimateFormationCost([], { latencyMs: 2000, parameterCount: 10_000_000_000 });
    expect(fallback?.kind).toBe('self-hosted');
    expect(fallback!.usdPer1kTasks).toBeGreaterThan(0);
  });
});
