// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package inference

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
)

// HostedBackend is a hosted inference provider client on an Inference
// Operator. It serves governed generation for the models its provider class
// lists and reports them as provider inventory. A hosted provider owns its own
// residency, so a HostedBackend has no load, release, pull, or copy
// operations. Every generation it returns carries an
// InferenceHostedEgressAttestation binding the provider's reported model
// version to the signed result.
type HostedBackend interface {
	Backend
	// ProviderClass is the hosted provider class it serves: one of
	// constants.HostedInferenceProviders.
	ProviderClass() string
	ListProviderModelInventory(ctx context.Context) ([]ProviderModelInventoryEntry, error)
}

// NewHostedBackends builds one client per hosted provider class the Operator
// serves (config.InferenceConfig.HostedProviders, discovered from the keys set
// when it starts). Each reads its API key from the process environment once,
// here; the key is held only by the client and sent only in a request header.
func NewHostedBackends(classes []string, logger *slog.Logger) (map[string]HostedBackend, error) {
	backends := make(map[string]HostedBackend, len(classes))
	for _, class := range classes {
		backend, err := NewHostedBackend(class, logger)
		if err != nil {
			return nil, err
		}
		backends[class] = backend
	}
	return backends, nil
}

// NewHostedBackend builds the client for one hosted provider class. A class
// whose API key config.HostedProviderAPIKey rejects fails closed, as does a
// class this build has no client for.
func NewHostedBackend(class string, logger *slog.Logger) (HostedBackend, error) {
	origin, ok := constants.HostedInferenceProviderOrigin(class)
	if !ok {
		return nil, fmt.Errorf("inference: hosted provider %q: %w", class, constants.ErrInferenceHostedProviderInvalid)
	}
	key, err := config.HostedProviderAPIKey(class)
	if err != nil {
		return nil, fmt.Errorf("inference: %w", err)
	}
	switch class {
	case constants.InferenceProviderGemini:
		return NewGeminiBackend(origin, key, logger)
	case constants.InferenceProviderAnthropic:
		return NewAnthropicBackend(origin, key, logger)
	case constants.InferenceProviderOpenAI:
		return NewOpenAIBackend(origin, key, logger)
	case constants.InferenceProviderBaseten:
		return NewBasetenBackend(origin, key, logger)
	case constants.InferenceProviderNebius:
		return NewNebiusBackend(origin, key, logger)
	case constants.InferenceProviderOpenRouter:
		return NewOpenRouterBackend(origin, key, logger)
	case constants.InferenceProviderMistral:
		return NewMistralBackend(origin, key, logger)
	case constants.InferenceProviderMeta:
		return NewMetaBackend(origin, key, logger)
	default:
		return nil, fmt.Errorf("inference: hosted provider %q: %w", class, constants.ErrInferenceHostedProviderNoClient)
	}
}

// validateHostedModelID admits a bounded bare model ID before it enters an API path.
func validateHostedModelID(model string) error {
	if model == "" || len(model) > 128 {
		return constants.ErrInferenceModelRefInvalid
	}
	for i, character := range model {
		alphanumeric := (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') || (character >= '0' && character <= '9')
		if alphanumeric || (i > 0 && strings.ContainsRune("._-", character)) {
			continue
		}
		return constants.ErrInferenceModelRefInvalid
	}
	return nil
}
