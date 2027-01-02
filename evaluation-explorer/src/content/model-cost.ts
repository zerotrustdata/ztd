// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Unified cost model for the Leaderboard Pareto diagrams and table.
// Estimates USD per 1,000 tasks on a single comparable scale across both
// self-hosted and remote-hosted models:
//   - Self-hosted: amortized local GPU/host hourly rate (scaled continuously by
//     model memory footprint so larger local models cost more to host) × median
//     measured task latency.
//   - Remote-hosted: published standard on-demand API token pricing (input and
//     output USD per 1M tokens) × observed output tokens and observed (or
//     documented benchmark-baseline) input tokens per task.

import type { ModelRole } from '../contract/types';
import { MODEL_ROLE_WIRE_ORDER } from './roles';
import { isHostedProviderClass, type HostedProviderClass } from './provider';

/** Baseline host overhead (CPU, system RAM, electricity) for local inference. */
export const LOCAL_HOST_BASE_USD_PER_HOUR = 0.04;

/** Amortized GPU/VRAM hourly rate per required GiB of memory footprint.
 *  Calibrated to cloud/amortized GPU TCO: 16 GiB ≈ $0.52/hr, 24 GiB ≈ $0.76/hr,
 *  48 GiB ≈ $1.48/hr, 80 GiB ≈ $2.44/hr. */
export const LOCAL_VRAM_USD_PER_GIB_HOUR = 0.03;

/** Multiplier applied to weight footprint for KV cache and runtime activations. */
export const LOCAL_KV_CACHE_OVERHEAD_MULTIPLIER = 1.25;

/** Fallback weight footprint in GiB per billion parameters (~Q4_K_M weights)
 *  when installed artifact_size_bytes is unavailable. */
export const LOCAL_DEFAULT_GIB_PER_BILLION_PARAMS = 0.65;

/** Minimum VRAM slice attributed to any self-hosted model. */
export const LOCAL_MIN_VRAM_GIB = 1;

/** Benchmark baseline input tokens per task used for hosted models when a
 *  model_summary omits aggregated input_tokens. Reflects typical governed
 *  agent system prompt + tool declarations + workspace/observation turns. */
export const DEFAULT_ESTIMATED_INPUT_TOKENS_PER_TASK = 2500;

export interface HostedTokenPricing {
  inputUsdPerMTok: number;
  outputUsdPerMTok: number;
}

export type HostingSegment = 'self-hosted' | 'remote-hosted';

/** Hosting topology for a 3-role formation (Primary, Assistant, Lite):
 *  all slots local, a local + hosted blend, or all slots remote-hosted. */
export const FORMATION_HOSTINGS = ['self-hosted', 'hybrid', 'remote-hosted'] as const;
export type FormationHosting = (typeof FORMATION_HOSTINGS)[number];

export type ProviderSegmentKey = 'local' | HostedProviderClass | 'multi';

export interface SelfHostedCostEstimate {
  kind: 'self-hosted';
  usdPer1kTasks: number;
  hourlyRateUsd: number;
  vramGiB: number;
  footprintSource: 'artifact_bytes' | 'parameter_count';
  latencyMs: number;
  summary: string;
}

export interface RemoteHostedCostEstimate {
  kind: 'remote-hosted';
  usdPer1kTasks: number;
  inputUsdPerMTok: number;
  outputUsdPerMTok: number;
  inputTokens: number;
  inputTokensEstimated: boolean;
  outputTokens: number;
  summary: string;
}

export interface BlendedCostEstimate {
  kind: 'blended';
  usdPer1kTasks: number;
  slotCosts: Partial<Record<ModelRole, ModelCostEstimate>>;
  summary: string;
}

export type ModelCostEstimate = SelfHostedCostEstimate | RemoteHostedCostEstimate;
export type FormationCostEstimate = ModelCostEstimate | BlendedCostEstimate;

export interface FormationSlotCostInput {
  role: ModelRole;
  /** Assignment weight for this role (e.g. judged assignment count). Defaults to 1. */
  weight?: number;
  input: ModelCostInput;
}

export interface ModelCostInput {
  backendProviderClass?: string;
  servedModelTag?: string;
  variantId?: string;
  displayName?: string;
  latencyMs?: number;
  outputTokens?: number;
  inputTokens?: number;
  parameterCount?: number;
  artifactSizeBytes?: number;
}

interface PricingRule {
  provider?: HostedProviderClass;
  match: RegExp;
  rate: HostedTokenPricing;
}

/** Published standard on-demand API token rates (USD per 1M tokens, Dec 2026
 *  snapshot). More specific rules appear before broader family rules; dated
 *  snapshots and -fast/-contributor suffixes normalize cleanly. */
const HOSTED_PRICING_RULES: readonly PricingRule[] = [
  // OpenAI GPT-6 / GPT-5.6 / GPT-5.5 / GPT-5.4 / legacy families
  { provider: 'openai', match: /\bgpt[-_]?6(?:\.\d+)?[-_]?astra\b/, rate: { inputUsdPerMTok: 8.0, outputUsdPerMTok: 40.0 } },
  { provider: 'openai', match: /\bgpt[-_]?6(?:\.\d+)?[-_]?sol\b/, rate: { inputUsdPerMTok: 2.0, outputUsdPerMTok: 10.0 } },
  { provider: 'openai', match: /\bgpt[-_]?6(?:\.\d+)?[-_]?terra\b/, rate: { inputUsdPerMTok: 1.0, outputUsdPerMTok: 5.0 } },
  { provider: 'openai', match: /\bgpt[-_]?6(?:\.\d+)?[-_]?luna\b/, rate: { inputUsdPerMTok: 0.10, outputUsdPerMTok: 0.50 } },
  { provider: 'openai', match: /\bgpt[-_]?5\.6[-_]?sol\b/, rate: { inputUsdPerMTok: 4.0, outputUsdPerMTok: 20.0 } },
  { provider: 'openai', match: /\bgpt[-_]?5\.6[-_]?terra\b/, rate: { inputUsdPerMTok: 2.0, outputUsdPerMTok: 12.0 } },
  { provider: 'openai', match: /\bgpt[-_]?5\.6[-_]?luna\b/, rate: { inputUsdPerMTok: 0.20, outputUsdPerMTok: 1.20 } },
  { provider: 'openai', match: /\bgpt[-_]?5\.5\b/, rate: { inputUsdPerMTok: 3.0, outputUsdPerMTok: 18.0 } },
  { provider: 'openai', match: /\bgpt[-_]?5\.4[-_]?nano\b/, rate: { inputUsdPerMTok: 0.20, outputUsdPerMTok: 1.25 } },
  { provider: 'openai', match: /\bgpt[-_]?5\.4[-_]?mini\b/, rate: { inputUsdPerMTok: 0.75, outputUsdPerMTok: 4.50 } },
  { provider: 'openai', match: /\bgpt[-_]?5\.4\b/, rate: { inputUsdPerMTok: 2.50, outputUsdPerMTok: 15.0 } },
  { provider: 'openai', match: /\bgpt[-_]?5[-_]?nano\b/, rate: { inputUsdPerMTok: 0.05, outputUsdPerMTok: 0.40 } },
  { provider: 'openai', match: /\bgpt[-_]?5[-_]?mini\b/, rate: { inputUsdPerMTok: 0.25, outputUsdPerMTok: 2.0 } },
  { provider: 'openai', match: /\bgpt[-_]?5\b/, rate: { inputUsdPerMTok: 1.25, outputUsdPerMTok: 10.0 } },
  { provider: 'openai', match: /\bgpt[-_]?4\.1[-_]?nano\b/, rate: { inputUsdPerMTok: 0.10, outputUsdPerMTok: 0.40 } },
  { provider: 'openai', match: /\bgpt[-_]?4\.1[-_]?mini\b/, rate: { inputUsdPerMTok: 0.40, outputUsdPerMTok: 1.60 } },
  { provider: 'openai', match: /\bgpt[-_]?4\.1\b/, rate: { inputUsdPerMTok: 2.0, outputUsdPerMTok: 8.0 } },
  { provider: 'openai', match: /\bgpt[-_]?4o[-_]?mini\b/, rate: { inputUsdPerMTok: 0.15, outputUsdPerMTok: 0.60 } },
  { provider: 'openai', match: /\bgpt[-_]?4o\b/, rate: { inputUsdPerMTok: 2.50, outputUsdPerMTok: 10.0 } },
  { provider: 'openai', match: /\bo4[-_]?mini\b/, rate: { inputUsdPerMTok: 1.10, outputUsdPerMTok: 4.40 } },
  { provider: 'openai', match: /\bo3[-_]?mini\b/, rate: { inputUsdPerMTok: 1.10, outputUsdPerMTok: 4.40 } },
  { provider: 'openai', match: /\bo3\b/, rate: { inputUsdPerMTok: 2.0, outputUsdPerMTok: 8.0 } },

  // Google Gemini & hosted Gemma
  { provider: 'gemini', match: /\bgemini[-_]?4[-_]?(?:carbon|argon)\b/, rate: { inputUsdPerMTok: 4.0, outputUsdPerMTok: 20.0 } },
  { provider: 'gemini', match: /\bgemini[-_]?4[-_]?neon\b/, rate: { inputUsdPerMTok: 3.0, outputUsdPerMTok: 15.0 } },
  { provider: 'gemini', match: /\bgemini[-_]?4[-_]?hydrogen\b/, rate: { inputUsdPerMTok: 1.50, outputUsdPerMTok: 7.50 } },
  { provider: 'gemini', match: /\bgemini[-_]?helium\b/, rate: { inputUsdPerMTok: 1.50, outputUsdPerMTok: 7.50 } },
  { provider: 'gemini', match: /\bgemini[-_]?3(?:\.\d+)?[-_]?pro\b/, rate: { inputUsdPerMTok: 2.0, outputUsdPerMTok: 12.0 } },
  { provider: 'gemini', match: /\bgemini[-_]?3(?:\.\d+)?[-_]?flash[-_]?lite\b/, rate: { inputUsdPerMTok: 0.15, outputUsdPerMTok: 0.60 } },
  { provider: 'gemini', match: /\bgemini[-_]?3\.[5-9][-_]?flash\b/, rate: { inputUsdPerMTok: 0.75, outputUsdPerMTok: 3.75 } },
  { provider: 'gemini', match: /\bgemini[-_]?3(?:\.\d+)?[-_]?flash\b/, rate: { inputUsdPerMTok: 0.50, outputUsdPerMTok: 3.0 } },
  { provider: 'gemini', match: /\bgemini[-_]?2\.5[-_]?pro\b/, rate: { inputUsdPerMTok: 1.25, outputUsdPerMTok: 10.0 } },
  { provider: 'gemini', match: /\bgemini[-_]?2\.5[-_]?flash[-_]?lite\b/, rate: { inputUsdPerMTok: 0.10, outputUsdPerMTok: 0.40 } },
  { provider: 'gemini', match: /\bgemini[-_]?2\.5[-_]?flash\b/, rate: { inputUsdPerMTok: 0.30, outputUsdPerMTok: 2.50 } },
  { provider: 'gemini', match: /\bgemma[-_]?4[-_]?31b\b/, rate: { inputUsdPerMTok: 0.14, outputUsdPerMTok: 0.40 } },
  { provider: 'gemini', match: /\bgemma[-_]?4[-_]?26b\b/, rate: { inputUsdPerMTok: 0.10, outputUsdPerMTok: 0.35 } },

  // Anthropic Claude (native or via OpenRouter)
  { match: /\bclaude[-_]?opus[-_]?4\b/, rate: { inputUsdPerMTok: 15.0, outputUsdPerMTok: 75.0 } },
  { match: /\bclaude[-_]?sonnet[-_]?5(?:\.\d+)?\b/, rate: { inputUsdPerMTok: 2.0, outputUsdPerMTok: 10.0 } },
  { match: /\bclaude[-_]?sonnet[-_]?4\b/, rate: { inputUsdPerMTok: 3.0, outputUsdPerMTok: 15.0 } },
  { match: /\bclaude[-_]?haiku[-_]?5(?:\.\d+)?\b/, rate: { inputUsdPerMTok: 0.10, outputUsdPerMTok: 0.50 } },
  { match: /\bclaude[-_]?haiku[-_]?4\b/, rate: { inputUsdPerMTok: 0.80, outputUsdPerMTok: 4.0 } },
  { match: /\bclaude[-_]?3\.5[-_]?haiku\b/, rate: { inputUsdPerMTok: 0.80, outputUsdPerMTok: 4.0 } },
  { match: /\bclaude[-_]?3\.[57][-_]?sonnet\b/, rate: { inputUsdPerMTok: 3.0, outputUsdPerMTok: 15.0 } },

  // Meta Muse
  { match: /\bmuse[-_]?wonder\b/, rate: { inputUsdPerMTok: 4.0, outputUsdPerMTok: 20.0 } },
  { match: /\bmuse[-_]?spark\b/, rate: { inputUsdPerMTok: 1.25, outputUsdPerMTok: 4.25 } },
  { match: /\bmuse[-_]?ember[-_]?1\.1\b/, rate: { inputUsdPerMTok: 0.07, outputUsdPerMTok: 0.35 } },
  { match: /\bmuse[-_]?ember\b/, rate: { inputUsdPerMTok: 0.10, outputUsdPerMTok: 0.50 } },

  // Mistral
  { provider: 'mistral', match: /\bmistral[-_]?5(?:\.\d+)?[-_]?flash\b/, rate: { inputUsdPerMTok: 0.21, outputUsdPerMTok: 0.60 } },
  { provider: 'mistral', match: /\bmistral[-_]?5(?:\.\d+)?[-_]?nano\b/, rate: { inputUsdPerMTok: 0.105, outputUsdPerMTok: 0.30 } },
  { provider: 'openrouter', match: /\bmistral[-_]?5(?:\.\d+)?[-_]?flash\b/, rate: { inputUsdPerMTok: 0.084, outputUsdPerMTok: 0.24 } },
  { provider: 'openrouter', match: /\bmistral[-_]?5(?:\.\d+)?[-_]?nano\b/, rate: { inputUsdPerMTok: 0.042, outputUsdPerMTok: 0.12 } },
  { provider: 'mistral', match: /\bmagistral[-_]?medium\b/, rate: { inputUsdPerMTok: 2.0, outputUsdPerMTok: 5.0 } },
  { provider: 'mistral', match: /\bmagistral[-_]?small\b/, rate: { inputUsdPerMTok: 0.50, outputUsdPerMTok: 1.50 } },
  { provider: 'mistral', match: /\bmistral[-_]?large[-_]?4\b/, rate: { inputUsdPerMTok: 0.70, outputUsdPerMTok: 2.10 } },
  { provider: 'mistral', match: /\bmistral[-_]?large\b/, rate: { inputUsdPerMTok: 0.50, outputUsdPerMTok: 1.50 } },
  { provider: 'mistral', match: /\bmistral[-_]?medium\b/, rate: { inputUsdPerMTok: 1.50, outputUsdPerMTok: 7.50 } },
  { provider: 'mistral', match: /\bmistral[-_]?small\b/, rate: { inputUsdPerMTok: 0.15, outputUsdPerMTok: 0.60 } },
  { provider: 'mistral', match: /\bcodestral\b/, rate: { inputUsdPerMTok: 0.30, outputUsdPerMTok: 0.90 } },
  { provider: 'mistral', match: /\bministral[-_]?14b\b/, rate: { inputUsdPerMTok: 0.20, outputUsdPerMTok: 0.20 } },
  { provider: 'mistral', match: /\bministral[-_]?8b\b/, rate: { inputUsdPerMTok: 0.15, outputUsdPerMTok: 0.15 } },
  { provider: 'mistral', match: /\bministral[-_]?3b\b/, rate: { inputUsdPerMTok: 0.10, outputUsdPerMTok: 0.10 } },

  // Baseten-specific rates where they differ from Nebius
  { provider: 'baseten', match: /\bnemotron[-_]?3\.5[-_]?super\b/, rate: { inputUsdPerMTok: 0.20, outputUsdPerMTok: 0.50 } },

  // Open-weight & multi-provider hosted models (Nebius, Baseten, OpenRouter)
  { match: /\bdeepseek[-_]?v4(?:\.\d+)?[-_]?pro\b/, rate: { inputUsdPerMTok: 1.32, outputUsdPerMTok: 3.96 } },
  { match: /\bdeepseek[-_]?v4(?:\.\d+)?[-_]?flash\b/, rate: { inputUsdPerMTok: 0.30, outputUsdPerMTok: 1.20 } },
  { match: /\bglm[-_]?5(?:\.\d+)?[-_]?flash\b/, rate: { inputUsdPerMTok: 0.15, outputUsdPerMTok: 0.50 } },
  { match: /\bglm[-_]?5(?:\.\d+)?\b/, rate: { inputUsdPerMTok: 1.40, outputUsdPerMTok: 4.40 } },
  { match: /\bkimi[-_]?k3(?:\.\d+)?[-_]?flash\b/, rate: { inputUsdPerMTok: 0.30, outputUsdPerMTok: 1.20 } },
  { match: /\bkimi[-_]?k3\.1[-_]?pro\b/, rate: { inputUsdPerMTok: 2.0, outputUsdPerMTok: 10.0 } },
  { match: /\bkimi[-_]?k3\b/, rate: { inputUsdPerMTok: 3.0, outputUsdPerMTok: 15.0 } },
  { match: /\bminimax[-_]?m3\.1[-_]?flash\b/, rate: { inputUsdPerMTok: 0.15, outputUsdPerMTok: 0.60 } },
  { match: /\bminimax[-_]?m3\b/, rate: { inputUsdPerMTok: 0.30, outputUsdPerMTok: 1.0 } },
  { match: /\bhermes[-_]?4[-_]?405b\b/, rate: { inputUsdPerMTok: 1.0, outputUsdPerMTok: 3.0 } },
  { match: /\bnemotron[-_]?3[-_]?ultra\b/, rate: { inputUsdPerMTok: 0.60, outputUsdPerMTok: 2.40 } },
  { match: /\bnemotron[-_]?3\.5[-_]?super\b/, rate: { inputUsdPerMTok: 0.30, outputUsdPerMTok: 0.90 } },
  { match: /\bnemotron[-_]?3[-_]?super\b/, rate: { inputUsdPerMTok: 0.30, outputUsdPerMTok: 0.80 } },
  { match: /\bnemotron[-_]?3[._-]?5[-_]?lightning\b/, rate: { inputUsdPerMTok: 0.10, outputUsdPerMTok: 0.40 } },
  { match: /\bnemotron[-_]?3[-_]?nano\b/, rate: { inputUsdPerMTok: 0.06, outputUsdPerMTok: 0.24 } },
  { match: /\bgpt[-_]?oss[-_]?120b\b/, rate: { inputUsdPerMTok: 0.15, outputUsdPerMTok: 0.60 } },
  { match: /\bqwen[-_]?4[-_]?35b\b/, rate: { inputUsdPerMTok: 0.12, outputUsdPerMTok: 0.60 } },
  { match: /\bqwen[-_]?3\.8[-_]?27b\b/, rate: { inputUsdPerMTok: 0.45, outputUsdPerMTok: 3.0 } },
  { match: /\bqwen[-_]?3[-_]?30b\b/, rate: { inputUsdPerMTok: 0.10, outputUsdPerMTok: 0.30 } },
  { match: /\bgemma[-_]?3[-_]?27b\b/, rate: { inputUsdPerMTok: 0.10, outputUsdPerMTok: 0.30 } },
  { match: /\binkling[-_]?2[-_]?small\b/, rate: { inputUsdPerMTok: 0.30, outputUsdPerMTok: 1.0 } },
  { match: /\breflection\/beam\b|\bbeam[-_]?1\.0\b/, rate: { inputUsdPerMTok: 0.25, outputUsdPerMTok: 1.0 } },

  // Cross-provider fallback for OpenRouter / aggregated routes of first-party families
  { match: /\bgpt[-_]?6(?:\.\d+)?[-_]?astra\b/, rate: { inputUsdPerMTok: 8.0, outputUsdPerMTok: 40.0 } },
  { match: /\bgpt[-_]?6(?:\.\d+)?[-_]?sol\b/, rate: { inputUsdPerMTok: 2.0, outputUsdPerMTok: 10.0 } },
  { match: /\bgpt[-_]?6(?:\.\d+)?[-_]?terra\b/, rate: { inputUsdPerMTok: 1.0, outputUsdPerMTok: 5.0 } },
  { match: /\bgpt[-_]?6(?:\.\d+)?[-_]?luna\b/, rate: { inputUsdPerMTok: 0.10, outputUsdPerMTok: 0.50 } },
  { match: /\bgpt[-_]?5\.4[-_]?nano\b/, rate: { inputUsdPerMTok: 0.20, outputUsdPerMTok: 1.25 } },
  { match: /\bgpt[-_]?5\.4[-_]?mini\b/, rate: { inputUsdPerMTok: 0.75, outputUsdPerMTok: 4.50 } },
  { match: /\bgpt[-_]?5\.4\b/, rate: { inputUsdPerMTok: 2.50, outputUsdPerMTok: 15.0 } },
  { match: /\bgemini[-_]?4[-_]?(?:carbon|argon)\b/, rate: { inputUsdPerMTok: 4.0, outputUsdPerMTok: 20.0 } },
  { match: /\bgemini[-_]?4[-_]?neon\b/, rate: { inputUsdPerMTok: 3.0, outputUsdPerMTok: 15.0 } },
  { match: /\bgemini[-_]?4[-_]?hydrogen\b/, rate: { inputUsdPerMTok: 1.50, outputUsdPerMTok: 7.50 } },
  { match: /\bgemini[-_]?helium\b/, rate: { inputUsdPerMTok: 1.50, outputUsdPerMTok: 7.50 } },
  { match: /\bgemini[-_]?3(?:\.\d+)?[-_]?pro\b/, rate: { inputUsdPerMTok: 2.0, outputUsdPerMTok: 12.0 } },
  { match: /\bgemini[-_]?3(?:\.\d+)?[-_]?flash[-_]?lite\b/, rate: { inputUsdPerMTok: 0.15, outputUsdPerMTok: 0.60 } },
  { match: /\bgemini[-_]?3\.[5-9][-_]?flash\b/, rate: { inputUsdPerMTok: 0.75, outputUsdPerMTok: 3.75 } },
  { match: /\bgemini[-_]?3(?:\.\d+)?[-_]?flash\b/, rate: { inputUsdPerMTok: 0.50, outputUsdPerMTok: 3.0 } },
  { match: /\bgemma[-_]?4[-_]?31b\b/, rate: { inputUsdPerMTok: 0.14, outputUsdPerMTok: 0.40 } },
  { match: /\bgemma[-_]?4[-_]?26b\b/, rate: { inputUsdPerMTok: 0.10, outputUsdPerMTok: 0.35 } },
  { match: /\bmistral[-_]?5(?:\.\d+)?[-_]?flash\b/, rate: { inputUsdPerMTok: 0.21, outputUsdPerMTok: 0.60 } },
  { match: /\bmistral[-_]?5(?:\.\d+)?[-_]?nano\b/, rate: { inputUsdPerMTok: 0.105, outputUsdPerMTok: 0.30 } },
  { match: /\bmistral[-_]?large[-_]?4\b/, rate: { inputUsdPerMTok: 0.70, outputUsdPerMTok: 2.10 } },
  { match: /\bmistral[-_]?medium\b/, rate: { inputUsdPerMTok: 1.50, outputUsdPerMTok: 7.50 } },
  { match: /\bmistral[-_]?small\b/, rate: { inputUsdPerMTok: 0.15, outputUsdPerMTok: 0.60 } },
  { match: /\bgrok[-_]?4[._-][5-7]\b/, rate: { inputUsdPerMTok: 2.00, outputUsdPerMTok: 6.00 } },
  { match: /\bgrok[-_]?4[._-](?:20|3)\b/, rate: { inputUsdPerMTok: 1.25, outputUsdPerMTok: 2.50 } },
];

const PROVIDER_SEGMENT_LABELS: Record<ProviderSegmentKey, string> = {
  local: 'Self-hosted',
  openai: 'OpenAI',
  gemini: 'Gemini',
  anthropic: 'Anthropic',
  mistral: 'Mistral',
  meta: 'Meta',
  xai: 'xAI',
  nebius: 'Nebius',
  baseten: 'Baseten',
  openrouter: 'OpenRouter',
  multi: 'Multi-provider',
};

export function hostingSegmentOf(providerClass?: string): HostingSegment {
  return isHostedProviderClass(providerClass) ? 'remote-hosted' : 'self-hosted';
}

export function providerSegmentKey(providerClass?: string): ProviderSegmentKey {
  if (providerClass && isHostedProviderClass(providerClass)) {
    return providerClass as HostedProviderClass;
  }
  return 'local';
}

export function providerSegmentLabel(segment: ProviderSegmentKey): string {
  return PROVIDER_SEGMENT_LABELS[segment];
}

function positiveFinite(value: number | undefined): number | undefined {
  return value !== undefined && Number.isFinite(value) && value > 0 ? value : undefined;
}

/** Normalize model identifiers for pricing lookup so dashed variant IDs like
 *  `gemini-3-6-flash` or `gpt-5-4-mini` match dotted tags like `gemini-3.6-flash`. */
function normalizeLookupCandidates(servedModelTag?: string, variantId?: string, displayName?: string): string[] {
  const raw = [servedModelTag, variantId, displayName].filter((value): value is string => Boolean(value && value.trim()));
  const candidates: string[] = [];
  for (const entry of raw) {
    const lower = entry.trim().toLowerCase();
    candidates.push(lower);
    // Variant IDs replace version dots with hyphens (e.g. gpt-5-4 -> gpt-5.4, v4-1 -> v4.1, 3-6 -> 3.6).
    const dotted = lower.replace(/(\d)-(\d)(?=-|$|[^0-9])/g, '$1.$2');
    if (dotted !== lower) candidates.push(dotted);
  }
  return candidates;
}

export function lookupHostedTokenPricing(
  providerClass?: string,
  servedModelTag?: string,
  variantId?: string,
  displayName?: string,
): HostedTokenPricing | undefined {
  if (!isHostedProviderClass(providerClass)) return undefined;
  const candidates = normalizeLookupCandidates(servedModelTag, variantId, displayName);
  if (candidates.length === 0) return undefined;

  for (const rule of HOSTED_PRICING_RULES) {
    if (rule.provider && rule.provider !== providerClass) continue;
    if (candidates.some((candidate) => rule.match.test(candidate))) {
      return rule.rate;
    }
  }
  return undefined;
}

/** Format an estimated USD cost per 1,000 tasks cleanly across orders of magnitude. */
export function formatCostPer1kTasks(usd: number): string {
  if (!Number.isFinite(usd) || usd <= 0) return 'Unavailable';
  if (usd < 0.001) return '<$0.001';
  if (usd < 0.01) return `$${usd.toFixed(4)}`;
  if (usd < 0.1) return `$${usd.toFixed(3)}`;
  if (usd < 10) return `$${usd.toFixed(2)}`;
  if (usd < 100) return `$${usd.toFixed(1)}`;
  return `$${Math.round(usd).toLocaleString('en-US')}`;
}

/** Compact logarithmic axis tick label for USD per 1,000 tasks. */
export function formatCostAxisTick(usd: number): string {
  if (!Number.isFinite(usd) || usd <= 0) return '';
  if (usd < 0.01) return `$${Number(usd.toPrecision(1))}`;
  if (usd < 1) return `$${usd.toFixed(2)}`;
  if (usd < 1000) return `$${Number(usd.toPrecision(2))}`;
  return `$${Math.round(usd / 1000)}k`;
}

function formatRateTokenUsd(usd: number): string {
  return usd < 1 ? `$${usd.toFixed(2)}` : `$${Number(usd.toFixed(2))}`;
}

/** Estimate USD cost per 1,000 tasks for either a self-hosted or remote-hosted model.
 *  Returns undefined rather than inventing a cost when essential inputs are missing. */
export function estimateModelCost(input: ModelCostInput): ModelCostEstimate | undefined {
  if (isHostedProviderClass(input.backendProviderClass)) {
    const outputTokens = positiveFinite(input.outputTokens);
    if (outputTokens === undefined) return undefined;
    const rate = lookupHostedTokenPricing(
      input.backendProviderClass,
      input.servedModelTag,
      input.variantId,
      input.displayName,
    );
    if (!rate) return undefined;
    const observedInput = positiveFinite(input.inputTokens);
    const inputTokens = observedInput ?? DEFAULT_ESTIMATED_INPUT_TOKENS_PER_TASK;
    const inputTokensEstimated = observedInput === undefined;
    const usdPer1kTasks = (inputTokens * rate.inputUsdPerMTok + outputTokens * rate.outputUsdPerMTok) / 1000;
    if (!Number.isFinite(usdPer1kTasks) || usdPer1kTasks <= 0) return undefined;
    return {
      kind: 'remote-hosted',
      usdPer1kTasks,
      inputUsdPerMTok: rate.inputUsdPerMTok,
      outputUsdPerMTok: rate.outputUsdPerMTok,
      inputTokens,
      inputTokensEstimated,
      outputTokens,
      summary: `${formatCostPer1kTasks(usdPer1kTasks)} / 1k tasks (${formatRateTokenUsd(rate.inputUsdPerMTok)} in / ${formatRateTokenUsd(rate.outputUsdPerMTok)} out per 1M${inputTokensEstimated ? `, est. ${inputTokens.toLocaleString('en-US')} in tok` : ''})`,
    };
  }

  const latencyMs = positiveFinite(input.latencyMs);
  if (latencyMs === undefined) return undefined;
  const artifactBytes = positiveFinite(input.artifactSizeBytes);
  const paramCount = positiveFinite(input.parameterCount);
  if (artifactBytes === undefined && paramCount === undefined) return undefined;

  const footprintSource: 'artifact_bytes' | 'parameter_count' =
    artifactBytes !== undefined ? 'artifact_bytes' : 'parameter_count';
  const rawWeightGiB = artifactBytes !== undefined
    ? artifactBytes / 2 ** 30
    : (paramCount! / 1e9) * LOCAL_DEFAULT_GIB_PER_BILLION_PARAMS;
  const vramGiB = Math.max(LOCAL_MIN_VRAM_GIB, rawWeightGiB * LOCAL_KV_CACHE_OVERHEAD_MULTIPLIER);
  const hourlyRateUsd = LOCAL_HOST_BASE_USD_PER_HOUR + vramGiB * LOCAL_VRAM_USD_PER_GIB_HOUR;
  const usdPer1kTasks = (latencyMs / 1000 / 3600) * hourlyRateUsd * 1000;
  if (!Number.isFinite(usdPer1kTasks) || usdPer1kTasks <= 0) return undefined;

  return {
    kind: 'self-hosted',
    usdPer1kTasks,
    hourlyRateUsd,
    vramGiB,
    footprintSource,
    latencyMs,
    summary: `${formatCostPer1kTasks(usdPer1kTasks)} / 1k tasks (est. ${vramGiB.toFixed(1)} GiB · $${hourlyRateUsd.toFixed(2)}/hr)`,
  };
}

const ROLE_COST_LETTER: Record<ModelRole, string> = { primary: 'P', assistant: 'A', lite: 'L' };

/** Estimate USD cost per 1,000 tasks for a formation across its defined role slots.
 *  Each slot uses its member's own provider pricing (local GPU rate × latency for local
 *  slots; API token pricing for hosted slots), weighted by role assignment share.
 *  Fails closed (returns undefined) if any observed slot cannot be honestly priced.
 *  Falls back to whole-stack local footprint only when no per-role slot metrics are
 *  available for an all-local formation. */
export function estimateFormationCost(
  slots: FormationSlotCostInput[],
  fallbackLocal?: { latencyMs?: number; parameterCount?: number; artifactSizeBytes?: number },
): FormationCostEstimate | undefined {
  if (slots.length > 0) {
    const slotCosts: Partial<Record<ModelRole, ModelCostEstimate>> = {};
    let weightedSum = 0;
    let totalWeight = 0;
    for (const slot of slots) {
      const estimate = estimateModelCost(slot.input);
      if (!estimate) return undefined;
      slotCosts[slot.role] = estimate;
      const weight = positiveFinite(slot.weight) ?? 1;
      weightedSum += estimate.usdPer1kTasks * weight;
      totalWeight += weight;
    }
    if (totalWeight <= 0) return undefined;
    if (slots.length === 1) {
      return slotCosts[slots[0]!.role];
    }
    const usdPer1kTasks = weightedSum / totalWeight;
    if (!Number.isFinite(usdPer1kTasks) || usdPer1kTasks <= 0) return undefined;
    const parts = MODEL_ROLE_WIRE_ORDER.flatMap((role) => {
      const est = slotCosts[role];
      return est ? [`${ROLE_COST_LETTER[role]}: ${formatCostPer1kTasks(est.usdPer1kTasks)}`] : [];
    });
    return {
      kind: 'blended',
      usdPer1kTasks,
      slotCosts,
      summary: `${formatCostPer1kTasks(usdPer1kTasks)} / 1k tasks (${parts.join(' · ')})`,
    };
  }
  if (!fallbackLocal) return undefined;
  return estimateModelCost({
    latencyMs: fallbackLocal.latencyMs,
    parameterCount: fallbackLocal.parameterCount,
    artifactSizeBytes: fallbackLocal.artifactSizeBytes,
  });
}
