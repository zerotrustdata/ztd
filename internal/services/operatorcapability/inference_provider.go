// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package operatorcapability

import (
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// InferenceProvider returns the provider class and approved endpoint an
// Inference Operator reported in its runtime config. An Operator serves exactly
// one local provider: the built-in in-process ZTD Engine selects ztd-engine, a
// reported llama.cpp endpoint selects llamacpp, otherwise the provider is
// Ollama. The endpoint is blank when none was reported (including for ZTD
// Engine).
func InferenceProvider(cfg *operatorv1.OperatorRuntimeConfig) (provider, endpoint string) {
	if cfg.GetInferenceEngine() {
		return constants.InferenceProviderZTDEngine, ""
	}
	if llamaCpp := strings.TrimSpace(cfg.GetInferenceLlamacppEndpoint()); llamaCpp != "" {
		return constants.InferenceProviderLlamaCpp, llamaCpp
	}
	return constants.InferenceProviderOllama, strings.TrimSpace(cfg.GetInferenceOllamaEndpoint())
}
