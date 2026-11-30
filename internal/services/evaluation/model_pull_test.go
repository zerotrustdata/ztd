// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

// stagingOllamaModelCommandDispatcher records each typed action and fails the
// pull of any tag named in failPull with an Operator-typed failure.
type stagingOllamaModelCommandDispatcher struct {
	actions  []constants.ActionType
	pulled   []string
	staged   []*operatorv1.LlamaCppModelStageRequested
	failPull map[string]bool
}

func (d *stagingOllamaModelCommandDispatcher) DispatchOllamaModelCommand(_ context.Context, request OllamaModelCommandDispatchRequest) (*OllamaModelCommandDispatchResult, error) {
	d.actions = append(d.actions, request.ActionType)
	completed := operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED
	result := &OllamaModelCommandDispatchResult{Status: 200, Success: true}
	switch request.ActionType {
	case constants.ActionTypeOllamaModelPull:
		var pull operatorv1.OllamaModelPullRequested
		if err := proto.Unmarshal(request.Payload, &pull); err != nil {
			return nil, err
		}
		d.pulled = append(d.pulled, pull.GetModelTag())
		result.PullResult = &operatorv1.OllamaModelPullResult{Status: completed}
		if d.failPull[pull.GetModelTag()] {
			result.PullResult = &operatorv1.OllamaModelPullResult{
				Status:       operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED,
				ErrorMessage: "ollama api: model not found",
				ErrorType:    "provider",
			}
		}
	case constants.ActionTypeOllamaModelCopy:
		result.CopyResult = &operatorv1.OllamaModelCopyResult{Status: completed}
	case constants.ActionTypeLlamaCppModelStage:
		var stage operatorv1.LlamaCppModelStageRequested
		if err := proto.Unmarshal(request.Payload, &stage); err != nil {
			return nil, err
		}
		d.staged = append(d.staged, &stage)
		result.StageResult = &operatorv1.LlamaCppModelStageResult{Status: completed}
	}
	return result, nil
}

func TestPullCatalogModels_PullsAndAliases(t *testing.T) {
	t.Parallel()

	catalogPath := writeModelPullCatalog(t, ModelPullCatalog{
		Models: []ModelPullEntry{{
			VariantID:      "qwen3-8-27b",
			ServedModelTag: "qwen3.8:27b",
			Staging: ModelPullStaging{
				Method:     "ollama_hf_pull",
				OllamaPull: "huggingface.co/unsloth/Qwen3.8-27B-GGUF:UD-Q4_K_M",
				Alias:      "qwen3.8:27b",
			},
		}},
	})
	dispatcher := &stagingOllamaModelCommandDispatcher{}
	result, err := PullCatalogModels(t.Context(), ModelPullRequest{
		CatalogPath:        catalogPath,
		Dispatcher:         dispatcher,
		InferenceSessionID: "infer-session",
		Provider:           constants.InferenceProviderOllama,
		NewID:              func(prefix string) string { return prefix },
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, []string{"huggingface.co/unsloth/Qwen3.8-27B-GGUF:UD-Q4_K_M"}, result.Pulled)
	assert.Equal(t, []string{"qwen3.8:27b"}, result.Aliased)
	assert.Equal(t, []constants.ActionType{constants.ActionTypeOllamaModelPull, constants.ActionTypeOllamaModelCopy}, dispatcher.actions)
}

func TestPullCatalogModels_SkipsManualAndPendingEntries(t *testing.T) {
	t.Parallel()

	catalogPath := writeModelPullCatalog(t, ModelPullCatalog{
		Models: []ModelPullEntry{
			{
				VariantID:      "glm-5-3-air",
				ServedModelTag: "glm-5.3-air",
				Staging:        ModelPullStaging{Method: "pending", Status: "awaiting_single_file_gguf"},
			},
			{
				VariantID:      "glm-5-3-flash",
				ServedModelTag: "glm-5.3-flash",
				Staging: ModelPullStaging{
					Method:          "manual_create",
					OllamaPullError: "sharded GGUF",
				},
			},
		},
	})

	result, err := PullCatalogModels(t.Context(), ModelPullRequest{
		CatalogPath:        catalogPath,
		Dispatcher:         &stagingOllamaModelCommandDispatcher{},
		InferenceSessionID: "infer-session",
		Provider:           constants.InferenceProviderOllama,
		NewID:              func(prefix string) string { return prefix },
	})
	require.NoError(t, err)
	require.Len(t, result.Skipped, 2)
	assert.Equal(t, "awaiting_single_file_gguf", result.Skipped[0].Reason)
	assert.Equal(t, "sharded GGUF", result.Skipped[1].Reason)
}

func TestPullFormationModels_PullsMissingLibraryTag(t *testing.T) {
	t.Parallel()

	dispatcher := &stagingOllamaModelCommandDispatcher{}
	result, err := PullFormationModels(t.Context(), ModelPullRequest{
		Dispatcher:         dispatcher,
		InferenceSessionID: "infer-session",
		Provider:           constants.InferenceProviderOllama,
		VariantIDs:         []string{"gemma3-1b"},
		NewID:              func(prefix string) string { return prefix },
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, []string{"gemma3:1b"}, result.Pulled)
	assert.Equal(t, []string{"gemma3:1b"}, dispatcher.pulled)
}

func TestModelPull_InvalidTimeoutFailsTheRunBeforeAnyPull(t *testing.T) {
	t.Parallel()

	catalogPath := writeModelPullCatalog(t, ModelPullCatalog{
		Models: []ModelPullEntry{
			{VariantID: "one", ServedModelTag: "one:1b", Staging: ModelPullStaging{Method: "ollama_library_pull", OllamaPull: "one:1b"}},
		},
	})
	dispatcher := &stagingOllamaModelCommandDispatcher{}
	req := ModelPullRequest{
		CatalogPath:        catalogPath,
		Timeout:            500 * time.Millisecond,
		Dispatcher:         dispatcher,
		InferenceSessionID: "infer-session",
		Provider:           constants.InferenceProviderOllama,
		NewID:              func(prefix string) string { return prefix },
	}

	_, err := PullCatalogModels(t.Context(), req)
	require.ErrorIs(t, err, constants.ErrEvaluationFlagsInvalid)
	_, err = PullFormationModels(t.Context(), req)
	require.ErrorIs(t, err, constants.ErrEvaluationFlagsInvalid)
	assert.Empty(t, dispatcher.actions)
}

func TestPullCatalogModels_ReportsAFailedPullWhenItHappensAndContinues(t *testing.T) {
	t.Parallel()

	catalogPath := writeModelPullCatalog(t, ModelPullCatalog{
		Models: []ModelPullEntry{
			{VariantID: "broken", ServedModelTag: "broken:1b", Staging: ModelPullStaging{Method: "ollama_library_pull", OllamaPull: "broken:1b"}},
			{VariantID: "next", ServedModelTag: "next:1b", Staging: ModelPullStaging{Method: "ollama_library_pull", OllamaPull: "next:1b"}},
		},
	})
	dispatcher := &stagingOllamaModelCommandDispatcher{failPull: map[string]bool{"broken:1b": true}}
	var events []ModelPullEvent

	result, err := PullCatalogModels(t.Context(), ModelPullRequest{
		CatalogPath:        catalogPath,
		Dispatcher:         dispatcher,
		InferenceSessionID: "infer-session",
		Provider:           constants.InferenceProviderOllama,
		NewID:              func(prefix string) string { return prefix },
		Progress:           func(event ModelPullEvent) { events = append(events, event) },
	})

	require.NoError(t, err)
	assert.Equal(t, []string{"next:1b"}, result.Pulled)
	require.Len(t, result.Failed, 1)
	require.ErrorIs(t, result.Failed[0].Cause, constants.ErrActionExecutionFailed)
	assert.Contains(t, result.Failed[0].Err, "ollama api: model not found")
	require.GreaterOrEqual(t, len(events), 3)
	assert.Equal(t, ModelPullStatusFailed, events[1].Status, "the failure is reported before the next model starts")
	assert.Contains(t, events[1].Detail, "ollama api: model not found")
	assert.Equal(t, "next:1b", events[2].ServedModelTag)
}

func writeModelPullCatalog(t *testing.T, catalog ModelPullCatalog) string {
	t.Helper()
	path := testutil.TempDir(t) + "/model-pull-catalog.json"
	payload, err := json.Marshal(catalog)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, payload, constants.PermFilePublic))
	return path
}

func pinnedLlamaCppEntry(variantID, modelID string) ModelPullEntry {
	return ModelPullEntry{
		VariantID:      variantID,
		ServedModelTag: "hf.co/acme/" + modelID + ":Q4_K_M",
		Staging: ModelPullStaging{
			Method:          "ollama_hf_pull",
			OllamaPull:      "hf.co/acme/" + modelID + ":Q4_K_M",
			HFGGUFRepo:      "acme/" + modelID + "-GGUF",
			HFGGUFRevision:  strings.Repeat("c3", 20),
			LlamaCppModelID: modelID,
			HFGGUFFiles:     []ModelPullFile{{Path: modelID + ".gguf", SHA256: strings.Repeat("4d", 32), SizeBytes: 1024}},
			Alias:           "acme-alias:latest",
		},
	}
}

func TestPullCatalogModels_LlamaCppStagesPinnedEntriesAndSkipsTheRest(t *testing.T) {
	t.Parallel()

	catalogPath := writeModelPullCatalog(t, ModelPullCatalog{
		Models: []ModelPullEntry{
			pinnedLlamaCppEntry("acme-4b", "Acme-4B-Q4_K_M"),
			{
				VariantID:      "qwen3-4b",
				ServedModelTag: "qwen3:4b",
				Staging:        ModelPullStaging{Method: "ollama_library_pull", OllamaPull: "qwen3:4b"},
			},
		},
	})
	dispatcher := &stagingOllamaModelCommandDispatcher{}
	result, err := PullCatalogModels(t.Context(), ModelPullRequest{
		CatalogPath:        catalogPath,
		Dispatcher:         dispatcher,
		InferenceSessionID: "infer-session",
		Provider:           constants.InferenceProviderLlamaCpp,
		Timeout:            time.Hour,
		NewID:              func(prefix string) string { return prefix },
	})
	require.NoError(t, err)
	assert.Equal(t, []constants.ActionType{constants.ActionTypeLlamaCppModelStage}, dispatcher.actions, "llama.cpp never pulls or aliases through Ollama")
	require.Len(t, dispatcher.staged, 1)
	stage := dispatcher.staged[0]
	assert.Equal(t, "Acme-4B-Q4_K_M", stage.GetModelId())
	assert.Equal(t, "acme/Acme-4B-Q4_K_M-GGUF", stage.GetHfRepo())
	assert.Equal(t, strings.Repeat("c3", 20), stage.GetRevision())
	assert.Equal(t, int32(3600), stage.GetTimeoutSeconds())
	require.Len(t, stage.GetFiles(), 1)
	assert.Equal(t, strings.Repeat("4d", 32), stage.GetFiles()[0].GetSha256())
	assert.Equal(t, []string{"Acme-4B-Q4_K_M"}, result.Pulled)
	assert.Empty(t, result.Aliased)
	require.Len(t, result.Skipped, 1)
	assert.Equal(t, "qwen3-4b", result.Skipped[0].VariantID)
	assert.Equal(t, ModelPullSkipNoLlamaCppPin, result.Skipped[0].Reason)
}

func TestPullFormationModels_LlamaCppSkipsEveryUnpinnedFormationTag(t *testing.T) {
	t.Parallel()

	dispatcher := &stagingOllamaModelCommandDispatcher{}
	result, err := PullFormationModels(t.Context(), ModelPullRequest{
		Dispatcher:         dispatcher,
		InferenceSessionID: "infer-session",
		Provider:           constants.InferenceProviderLlamaCpp,
		NewID:              func(prefix string) string { return prefix },
	})
	require.NoError(t, err)
	assert.Empty(t, dispatcher.actions)
	require.NotEmpty(t, result.Skipped)
	for _, skip := range result.Skipped {
		assert.Equal(t, ModelPullSkipNoLlamaCppPin, skip.Reason)
	}
}

func TestPullCatalogModels_RequiresAProvider(t *testing.T) {
	t.Parallel()

	_, err := PullCatalogModels(t.Context(), ModelPullRequest{
		CatalogPath:        writeModelPullCatalog(t, ModelPullCatalog{Models: []ModelPullEntry{pinnedLlamaCppEntry("acme-4b", "Acme-4B-Q4_K_M")}}),
		Dispatcher:         &stagingOllamaModelCommandDispatcher{},
		InferenceSessionID: "infer-session",
		NewID:              func(prefix string) string { return prefix },
	})
	require.ErrorIs(t, err, constants.ErrInferenceProviderInvalid)
}
