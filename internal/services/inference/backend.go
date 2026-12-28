// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Package inference owns the backend abstraction, the local provider HTTP
// clients (Ollama and a llama.cpp llama-server router), and the governed
// execution handler for local LLM inference (ztdllama). The provider owns
// process lifecycle, VRAM management, model eviction, and multi-model
// residency; the Go backend uses the provider's HTTP API for scored chat and
// explicit campaign-boundary model release. Role routing remains a
// config-and-payload concern.
package inference

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// Backend is the inference backend abstraction. Implementations send
// generation requests to a local inference daemon (Ollama or llama-server)
// and return the generated text, usage metadata, and finish reason. The
// interface is intentionally minimal: the provider owns model loading,
// residency, and eviction. Campaign-boundary release is a Provider
// operation and is not part of the scored Backend contract.
type Backend interface {
	// Generate sends a generation request to the backend and returns the
	// generated text, usage metadata, and finish reason. The request
	// carries the served model name (which encodes the role), the scrubbed
	// prompt, and generation parameters. Uses context.Context for
	// cancellation and timeout.
	Generate(ctx context.Context, req models.GenerateRequest) (*models.GenerateResponse, error)

	// Status queries the backend's readiness and lists the models available
	// in its store. Used by the readiness check at operator startup.
	Status(ctx context.Context) (*models.BackendStatus, error)
}

// DecisionBackend serves bounded System One decisions without generating text.
type DecisionBackend interface {
	Decide(ctx context.Context, req models.DecisionRequest) (*models.DecisionResponse, error)
}

// Provider is the configured local inference provider of an Inference
// Operator: scored generation and decisions plus the model inventory,
// residency, and release operations the Operator's maintenance commands use.
// The runtime that built the Provider closes it after its last request.
type Provider interface {
	Backend
	DecisionBackend
	ListProviderModelInventory(ctx context.Context) ([]ProviderModelInventoryEntry, error)
	ReadResidency(ctx context.Context) (ProviderResidency, error)
	ReleaseModels(ctx context.Context, models []string) error
	// PullModel downloads one model onto the provider. ctx is the only deadline:
	// a download can legitimately outlast ProviderRequestTimeout.
	PullModel(ctx context.Context, model string) error
	// CopyModel aliases an installed model on the provider.
	CopyModel(ctx context.Context, source, destination string) error
	Close() error
}

// NewProvider constructs the provider selected by cfg.Provider. One Provider
// is built per Operator and shared, so per-provider caches such as llama.cpp
// model digests and ZTD Engine signed prompt caches outlive a single request.
// A managed llama.cpp config requires the server that supervises its router;
// every other config ignores server.
func NewProvider(cfg config.InferenceConfig, server *LlamaCppServer, fileSvc fs.RuntimeFileService, logger *slog.Logger) (Provider, error) {
	if cfg.LlamaCppManaged && server == nil {
		return nil, fmt.Errorf("inference: managed llama.cpp provider: llama-server supervisor: %w", constants.ErrMissingRequiredField)
	}
	switch cfg.Provider {
	case constants.InferenceProviderOllama:
		return NewOllamaBackend(cfg.OllamaEndpoint, logger)
	case constants.InferenceProviderZTDEngine:
		b, err := NewEngineBackend(cfg.LlamaCppModelRoot, cfg.LlamaCppTuning, fileSvc, logger)
		if err != nil {
			return nil, err
		}
		b.SetDecodeGuard(cfg.EngineDecodeGuard)
		return b, nil
	case constants.InferenceProviderLlamaCpp:
		var opts LlamaCppBackendOptions
		if cfg.LlamaCppManaged {
			opts = server.backendOptions()
		}
		return NewLlamaCppBackend(cfg.LlamaCppEndpoint, cfg.LlamaCppModelRoot, opts, logger)
	default:
		return nil, fmt.Errorf("inference: provider %q: %w", cfg.Provider, constants.ErrInferenceProviderInvalid)
	}
}
