// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { resolveModelProfile } from '../src/content/framework-catalog';
import { fixtureModelSummaries } from '../src/fixtures/fixtures';

describe('published model specifications', () => {
  const model = fixtureModelSummaries.find((entry) => entry.variant_id === 'gemma4-e4b')!;

  it.each([
    { variant_id: 'hf-co-nvidia-nvidia-nemotron-3-5-bolt-e4b-4gb-q4-k-m', display_name: 'NVIDIA Nemotron 3.5 Bolt E4B', model_family: 'gemma4' },
    { variant_id: 'randomblock1-nemotron-nano-8b', display_name: 'Nemotron Nano', model_family: 'llama' },
    { variant_id: 'nemotron-3-nano-4b', display_name: 'Nemotron Nano', model_family: 'nemotron_h' },
    { variant_id: 'custom-model', display_name: 'Custom model', served_model_tag: 'hf.co/nvidia/NVIDIA-Nemotron-3.5-Bolt-E4B-4GB:Q4_K_M', model_family: 'gemma4' },
    { variant_id: 'custom-model', display_name: 'NVIDIA Nemotron Bolt', model_family: undefined },
  ])('identifies Nemotron independently of its base architecture: $variant_id / $display_name', (identity) => {
    const profile = resolveModelProfile({ ...model, served_model_tag: undefined, ...identity });
    expect(profile.family).toBe('Nemotron');
    expect(profile.family_key).toBe('nemotron');
    expect(profile.provider).toBe('NVIDIA');
  });

  it('keeps original Gemma identity and the DeepSeek derivative identity', () => {
    expect(resolveModelProfile({ ...model, model_family: 'gemma4' })).toMatchObject({ family: 'Gemma 4', provider: 'Google' });
    expect(resolveModelProfile({ ...model, variant_id: 'deepseek-r1-7b', display_name: 'DeepSeek R1', served_model_tag: 'deepseek-r1:7b', model_family: 'qwen2' })).toMatchObject({ family: 'DeepSeek R1', provider: 'DeepSeek' });
  });

  it('uses the representation frozen for the deployed variant rather than the catalog', () => {
    expect(resolveModelProfile({ ...model, quantization_weight_class: 'Q8_0' }).quantization).toBe('Q8_0');
    expect(resolveModelProfile({ ...model, quantization_weight_class: 'BF16' }).quantization).toBe('BF16');
  });

  it('leaves unreported specifications unavailable even for a known model', () => {
    const profile = resolveModelProfile({ ...model, served_model_tag: undefined, parameter_count: undefined, quantization_weight_class: undefined });
    expect(profile.served_model_tag).toBeUndefined();
    expect(profile.parameter_count).toBeUndefined();
    expect(profile.quantization).toBeUndefined();
    expect(profile.context_limit).toBeUndefined();
  });

  it('keeps installed artifact bytes separate from parameter count and runtime memory', () => {
    const profile = resolveModelProfile({ ...model, model_digest: 'a'.repeat(64), model_format: 'gguf', artifact_size_bytes: 5 * 1024 ** 3, context_limit: 4096 });
    expect(profile.parameter_count).toBe(8_000_000_000);
    expect(profile.artifact_size_bytes).toBe(5 * 1024 ** 3);
    expect(profile.artifact_label).toBe('5.00 GiB');
    expect(profile.context_limit).toBe(4096);
    expect(profile.model_format).toBe('gguf');
    expect(profile.model_digest).toBe('a'.repeat(64));
  });

  it.each([
    {
      variant_id: 'deepseek-ai-deepseek-v4-pro-0813',
      display_name: 'deepseek-ai/DeepSeek-V4-Pro-0813',
      served_model_tag: 'deepseek-ai/DeepSeek-V4-Pro-0813',
      model_family: 'deepseek',
      backend_provider_class: 'baseten',
      wantFamily: 'DeepSeek V4',
      wantGroup: 'DeepSeek',
      wantCreator: 'DeepSeek',
    },
    {
      variant_id: 'zai-org-glm-5-4',
      display_name: 'zai-org/GLM-5.4',
      served_model_tag: 'zai-org/GLM-5.4',
      model_family: 'glm',
      backend_provider_class: 'baseten',
      wantFamily: 'GLM 5',
      wantGroup: 'GLM',
      wantCreator: 'Zhipu AI',
    },
    {
      variant_id: 'nvidia-nvidia-nemotron-3-ultra-550b-a55b',
      display_name: 'nvidia/NVIDIA-Nemotron-3-Ultra-550B-A55B',
      served_model_tag: 'nvidia/NVIDIA-Nemotron-3-Ultra-550B-A55B',
      model_family: 'nvidia',
      backend_provider_class: 'baseten',
      wantFamily: 'Nemotron',
      wantGroup: 'Nemotron',
      wantCreator: 'NVIDIA',
    },
    {
      variant_id: 'qwen-qwen3-8-27b',
      display_name: 'Qwen/Qwen3.8-27B',
      served_model_tag: 'Qwen/Qwen3.8-27B',
      model_family: 'qwen3.8',
      backend_provider_class: 'nebius',
      wantFamily: 'Qwen 3.8',
      wantGroup: 'Qwen',
      wantCreator: 'Alibaba',
    },
    {
      variant_id: 'moonshotai-kimi-k3-1-pro',
      display_name: 'moonshotai/Kimi-K3.1-Pro',
      served_model_tag: 'moonshotai/Kimi-K3.1-Pro',
      model_family: 'kimi',
      backend_provider_class: 'nebius',
      wantFamily: 'Kimi',
      wantGroup: 'Kimi',
      wantCreator: 'Moonshot AI',
    },
    {
      variant_id: 'minimaxai-minimax-m3-1-flash',
      display_name: 'MiniMaxAI/MiniMax-M3.1-Flash',
      served_model_tag: 'MiniMaxAI/MiniMax-M3.1-Flash',
      model_family: 'minimax',
      backend_provider_class: 'nebius',
      wantFamily: 'MiniMax',
      wantGroup: 'MiniMax',
      wantCreator: 'MiniMax',
    },
    {
      variant_id: 'meta-models-muse-spark-open',
      display_name: 'meta-models/muse-spark-open',
      served_model_tag: 'meta-models/muse-spark-open',
      model_family: 'muse',
      backend_provider_class: 'baseten',
      wantFamily: 'Muse',
      wantGroup: 'Muse',
      wantCreator: 'Meta',
    },
    {
      variant_id: 'openai-gpt-oss-120b',
      display_name: 'openai/gpt-oss-120b',
      served_model_tag: 'openai/gpt-oss-120b',
      model_family: 'gpt',
      backend_provider_class: 'baseten',
      wantFamily: 'GPT-OSS',
      wantGroup: 'GPT',
      wantCreator: 'OpenAI',
    },
    {
      variant_id: 'google-gemma-4-26b-a4b-it',
      display_name: 'google/gemma-4-26b-a4b-it',
      served_model_tag: 'google/gemma-4-26b-a4b-it',
      model_family: 'gemma',
      backend_provider_class: 'openrouter',
      wantFamily: 'Gemma 4',
      wantGroup: 'Gemma',
      wantCreator: 'Google',
    },
    {
      variant_id: 'nousresearch-hermes-4-405b',
      display_name: 'NousResearch/Hermes-4-405B',
      served_model_tag: 'NousResearch/Hermes-4-405B',
      model_family: 'hermes',
      backend_provider_class: 'nebius',
      wantFamily: 'Hermes',
      wantGroup: 'Hermes',
      wantCreator: 'Nous Research',
    },
    {
      variant_id: 'reflection-beam-1-0',
      display_name: 'reflection/Beam-1.0',
      served_model_tag: 'reflection/Beam-1.0',
      model_family: 'beam',
      backend_provider_class: 'baseten',
      wantFamily: 'Beam',
      wantGroup: 'Beam',
      wantCreator: 'Reflection',
    },
    {
      variant_id: 'thinkingmachines-inkling-2-small',
      display_name: 'thinkingmachines/Inkling-2-Small',
      served_model_tag: 'thinkingmachines/Inkling-2-Small',
      model_family: 'inkling',
      backend_provider_class: 'nebius',
      wantFamily: 'Inkling',
      wantGroup: 'Inkling',
      wantCreator: 'Thinking Machines',
    },
  ])('separates hosted provider from model family for $display_name on $backend_provider_class', ({ wantFamily, wantGroup, wantCreator, ...input }) => {
    const profile = resolveModelProfile({ ...model, ...input });
    expect(profile.family).toBe(wantFamily);
    expect(profile.family_group).toBe(wantGroup);
    expect(profile.provider).toBe(wantCreator);
    expect(profile.backend_provider_class).toBe(input.backend_provider_class);
    expect(profile.family_known).toBe(true);
  });

  it.each(['nebius', 'baseten', 'openrouter', 'ollama', 'llamacpp', 'ztd-engine'])(
    'never treats hosting provider slug %s as a model family',
    (providerSlug) => {
      const profile = resolveModelProfile({
        ...model,
        variant_id: `custom-${providerSlug}-entry`,
        display_name: `Custom ${providerSlug} model`,
        served_model_tag: `custom-${providerSlug}`,
        model_family: providerSlug,
        backend_provider_class: providerSlug,
      });
      expect(profile.family_known).toBe(false);
      expect(profile.family).toBe('Other');
      expect(profile.family_group).toBe('Other');
      expect(profile.family.toLowerCase()).not.toContain(providerSlug);
      expect(profile.provider).toBe('Unknown');
    },
  );
});
