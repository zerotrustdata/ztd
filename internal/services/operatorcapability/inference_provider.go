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
// one provider: the built-in in-process engine or a reported llama.cpp endpoint
// selects llama.cpp, otherwise the provider is Ollama. The endpoint is blank
// when none was reported (including for the in-process engine).
func InferenceProvider(cfg *operatorv1.OperatorRuntimeConfig) (provider, endpoint string) {
	if cfg.GetInferenceEngine() {
		return constants.InferenceProviderLlamaCpp, ""
	}
	if llamaCpp := strings.TrimSpace(cfg.GetInferenceLlamacppEndpoint()); llamaCpp != "" {
		return constants.InferenceProviderLlamaCpp, llamaCpp
	}
	return constants.InferenceProviderOllama, strings.TrimSpace(cfg.GetInferenceOllamaEndpoint())
}
