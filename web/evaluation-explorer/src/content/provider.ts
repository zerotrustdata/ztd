// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Provider class taxonomy matching internal/constants/inference.go and hosted
// telemetry labels for the evaluation explorer.

import type { ModelRole, ModelSummary } from '../contract/types';
import { modelRecordKey, resolveModelSummary } from '../state/store';

/** Hosted inference provider classes (weights stay with the vendor).
 *  Must match HostedInferenceProviders in internal/constants/inference.go. */
export const HOSTED_PROVIDER_CLASSES = [
  'gemini',
  'anthropic',
  'openai',
  'baseten',
  'nebius',
  'openrouter',
  'mistral',
  'meta',
  'xai',
] as const;
export type HostedProviderClass = (typeof HOSTED_PROVIDER_CLASSES)[number];

/** Local inference provider classes (weights served on an observed host).
 *  Must match LocalInferenceProviders in internal/constants/inference.go. */
export const LOCAL_PROVIDER_CLASSES = ['ollama', 'llamacpp', 'ztd-engine'] as const;
export type LocalProviderClass = (typeof LOCAL_PROVIDER_CLASSES)[number];

/** Display titles for local provider classes whose wire slug differs from their official name. */
const LOCAL_PROVIDER_LABELS: Partial<Record<LocalProviderClass, string>> = {
  'ztd-engine': 'ZTD Engine',
};

/** Compact display titles for dense status bars (header campaign tiles). */
const COMPACT_PROVIDER_LABELS: Record<string, string> = {
  openai: 'OpenAI',
  gemini: 'Gemini',
  anthropic: 'Anthropic',
  mistral: 'Mistral',
  meta: 'Meta',
  xai: 'xAI',
  nebius: 'Nebius',
  baseten: 'Baseten',
  openrouter: 'OpenRouter',
  ollama: 'Ollama',
  llamacpp: 'llama.cpp',
  'ztd-engine': 'ZTD',
  multi: 'Multi',
};

export type ProviderSeriesKey = 'local' | HostedProviderClass | 'multi';

/** Explicit label rendered in GPU / provider-boundary telemetry panels for hosted cells. */
export const HOSTED_NO_TELEMETRY_LABEL = 'hosted: no provider-boundary telemetry';

export function isHostedProviderClass(providerClass?: string): boolean {
  if (!providerClass) return false;
  return (HOSTED_PROVIDER_CLASSES as readonly string[]).includes(providerClass);
}

export function isLocalProviderClass(providerClass?: string): boolean {
  if (!providerClass) return false;
  return (LOCAL_PROVIDER_CLASSES as readonly string[]).includes(providerClass);
}

export function formatProviderClassLabel(providerClass?: string): string {
  if (!providerClass) return '';
  if (providerClass === 'multi') return 'Multi-provider';
  if (isHostedProviderClass(providerClass)) return `${providerClass} (hosted)`;
  return LOCAL_PROVIDER_LABELS[providerClass as LocalProviderClass] ?? providerClass;
}

/** Succinct provider label for compact UI surfaces like the active campaign header bar. */
export function formatCompactProviderLabel(providerClass?: string): string {
  if (!providerClass) return '';
  return COMPACT_PROVIDER_LABELS[providerClass] ?? providerClass;
}

/** Maps a backend provider class to its design-system series token key, or undefined if unknown. */
export function providerSeriesForClass(providerClass?: string): ProviderSeriesKey | undefined {
  if (!providerClass) return undefined;
  if (providerClass === 'multi') return 'multi';
  if (isHostedProviderClass(providerClass)) return providerClass as HostedProviderClass;
  if (isLocalProviderClass(providerClass)) return 'local';
  return undefined;
}

/** Resolves a variant's backend_provider_class from normalized model summaries in the store. */
export function resolveVariantProviderClass(
  models: ReadonlyMap<string, ModelSummary>,
  datasetId: string,
  variantId?: string,
  role?: ModelRole,
): string | undefined {
  if (!variantId) return undefined;
  if (role) {
    const exact = models.get(modelRecordKey(datasetId, variantId, role));
    if (exact?.backend_provider_class) return exact.backend_provider_class;
  }
  const inDataset = resolveModelSummary(models as Map<string, ModelSummary>, datasetId, variantId);
  if (inDataset?.backend_provider_class) return inDataset.backend_provider_class;
  for (const candidate of models.values()) {
    if (candidate.variant_id === variantId && candidate.backend_provider_class) {
      return candidate.backend_provider_class;
    }
  }
  return undefined;
}

/** Normalizes missing provider-boundary telemetry reasons for hosted cells so they
 *  never surface as "source not captured". */
export function formatTelemetryUnavailableReason(reason: string, providerClass?: string): string {
  if (!isHostedProviderClass(providerClass)) return reason;
  const normalized = reason.trim().toLowerCase();
  if (normalized === 'source_not_captured' || normalized === 'source not captured') {
    return HOSTED_NO_TELEMETRY_LABEL;
  }
  return reason;
}
