// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package pubsub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/inference"
	"github.com/zerotrustdata/ztd/internal/services/storage/storagetest"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// fakeOllama serves the given provider API paths over loopback HTTP.
func fakeOllama(t *testing.T, routes map[string]http.HandlerFunc) string {
	t.Helper()
	mux := http.NewServeMux()
	for path, handler := range routes {
		mux.HandleFunc(path, handler)
	}
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server.URL
}

func TestOllamaMaintenanceService_HandleInventoryRequest_PublishesTypedInventory(t *testing.T) {
	env := newOllamaMaintenanceEnv(t, fakeOllama(t, ollamaInventoryRoutes()))

	env.svc.HandleInventoryRequest(t.Context(), ollamaInventoryMessage(t, "exec-42"))

	var result operatorv1.OllamaModelInventoryResult
	envelope := env.publishedResult(t, &result)
	assert.Equal(t, string(constants.Event.Operator.OllamaModelInventory.Completed), envelope.EventType)
	assert.Equal(t, ollamaTestMessageID, envelope.Id, "the result must be correlated with the originating command")
	assert.Equal(t, "exec-42", result.ExecutionId)
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, result.Status)
	require.Len(t, result.Entries, 2)
	assert.Equal(t, "alias-one:latest", result.Entries[0].ServedModelTag)
	assert.Equal(t, ollamaTestDigestA, result.Entries[0].ModelDigest)
	assert.Equal(t, "qwen3", result.Entries[0].ModelFamily)
	assert.Equal(t, "Q4_K_M", result.Entries[0].Quantization)
	assert.Equal(t, uint64(4_000_000_000), result.Entries[0].ParameterCount)
	assert.Equal(t, uint32(8192), result.Entries[0].ContextLimit)
	assert.Equal(t, []string{"completion", "tools"}, result.Entries[0].AdvertisedCapabilities)
	assert.Equal(t, "alias-two:latest", result.Entries[1].ServedModelTag, "distinct served tags must stay distinct entries")
	assert.Equal(t, ollamaTestDigestB, result.Entries[1].ModelDigest)
}

// stubHostedInventory is a hosted provider client whose catalog is fixed.
type stubHostedInventory struct {
	entries []inference.ProviderModelInventoryEntry
	err     error
}

func (s stubHostedInventory) Generate(context.Context, models.GenerateRequest) (*models.GenerateResponse, error) {
	return nil, constants.ErrInferenceGenerateFailed
}

func (s stubHostedInventory) Status(context.Context) (*models.BackendStatus, error) {
	return &models.BackendStatus{}, nil
}

func (s stubHostedInventory) ProviderClass() string { return constants.InferenceProviderGemini }

func (s stubHostedInventory) ListProviderModelInventory(context.Context) ([]inference.ProviderModelInventoryEntry, error) {
	return s.entries, s.err
}

func TestOllamaMaintenanceService_HandleInventoryRequest_IncludesHostedModels(t *testing.T) {
	hosted := stubHostedInventory{entries: []inference.ProviderModelInventoryEntry{{
		ServedModelTag: "gemini-3.6-flash", ModelDigest: ollamaTestDigestB, ProviderClass: constants.InferenceProviderGemini, Format: constants.HostedModelFormat,
	}}}
	env := newOllamaMaintenanceEnvWithEventsStore(t, fakeOllama(t, ollamaInventoryRoutes()), storagetest.NewTestEventsStore(t, ollamaTestSessionID), []inference.HostedBackend{hosted})

	env.svc.HandleInventoryRequest(t.Context(), ollamaInventoryMessage(t, "exec-hosted"))

	var result operatorv1.OllamaModelInventoryResult
	env.publishedResult(t, &result)
	require.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, result.Status)
	require.Len(t, result.Entries, 3)
	assert.Equal(t, "gemini-3.6-flash", result.Entries[2].ServedModelTag)
	assert.Equal(t, constants.InferenceProviderGemini, result.Entries[2].ProviderClass)
	assert.Equal(t, ollamaTestDigestB, result.Entries[2].ModelDigest)
}

func TestOllamaMaintenanceService_HandleInventoryRequest_FailsWhenAHostedCatalogFails(t *testing.T) {
	hosted := stubHostedInventory{err: constants.ErrInferenceBackendUnavailable}
	env := newOllamaMaintenanceEnvWithEventsStore(t, fakeOllama(t, ollamaInventoryRoutes()), storagetest.NewTestEventsStore(t, ollamaTestSessionID), []inference.HostedBackend{hosted})

	env.svc.HandleInventoryRequest(t.Context(), ollamaInventoryMessage(t, "exec-hosted"))

	var result operatorv1.OllamaModelInventoryResult
	envelope := env.publishedResult(t, &result)
	assert.Equal(t, string(constants.Event.Operator.OllamaModelInventory.Failed), envelope.EventType)
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED, result.Status)
	assert.Contains(t, result.ErrorMessage, constants.InferenceProviderGemini, "a partial inventory is never published")
}

// scopedInventoryMessage is an inventory request listing only classes.
func scopedInventoryMessage(t *testing.T, executionID string, classes ...string) *PubSubCommandMessage {
	t.Helper()
	msg := ollamaInventoryMessage(t, executionID)
	msg.Payload = mustMarshalProto(t, &operatorv1.OllamaModelInventoryRequested{ExecutionId: executionID, ProviderClasses: classes})
	return msg
}

func TestOllamaMaintenanceService_HandleInventoryRequest_HostedScopeNeverReadsTheLocalProvider(t *testing.T) {
	hosted := stubHostedInventory{entries: []inference.ProviderModelInventoryEntry{{
		ServedModelTag: "gemini-3.6-flash", ModelDigest: ollamaTestDigestB, ProviderClass: constants.InferenceProviderGemini, Format: constants.HostedModelFormat,
	}}}
	unreachable := fakeOllama(t, map[string]http.HandlerFunc{"/api/tags": ollamaStatus(http.StatusInternalServerError)})
	env := newOllamaMaintenanceEnvWithEventsStore(t, unreachable, storagetest.NewTestEventsStore(t, ollamaTestSessionID), []inference.HostedBackend{hosted})

	env.svc.HandleInventoryRequest(t.Context(), scopedInventoryMessage(t, "exec-hosted", constants.InferenceProviderGemini))

	var result operatorv1.OllamaModelInventoryResult
	env.publishedResult(t, &result)
	require.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, result.Status, "a hosted-only listing never depends on a reachable local provider")
	require.Len(t, result.Entries, 1)
	assert.Equal(t, constants.InferenceProviderGemini, result.Entries[0].ProviderClass)
}

func TestOllamaMaintenanceService_HandleInventoryRequest_UnservedClassFailsClosed(t *testing.T) {
	hosted := stubHostedInventory{entries: []inference.ProviderModelInventoryEntry{{
		ServedModelTag: "gemini-3.6-flash", ModelDigest: ollamaTestDigestB, ProviderClass: constants.InferenceProviderGemini, Format: constants.HostedModelFormat,
	}}}
	env := newOllamaMaintenanceEnvWithEventsStore(t, fakeOllama(t, ollamaInventoryRoutes()), storagetest.NewTestEventsStore(t, ollamaTestSessionID), []inference.HostedBackend{hosted})

	env.svc.HandleInventoryRequest(t.Context(), scopedInventoryMessage(t, "exec-unserved", constants.InferenceProviderGemini, constants.InferenceProviderAnthropic))

	var result operatorv1.OllamaModelInventoryResult
	envelope := env.publishedResult(t, &result)
	assert.Equal(t, string(constants.Event.Operator.OllamaModelInventory.Failed), envelope.EventType)
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED, result.Status)
	assert.Contains(t, result.ErrorMessage, constants.InferenceProviderAnthropic)
	assert.Empty(t, result.Entries, "a partial inventory is never published")
}

func TestOllamaMaintenanceService_HandleInventoryRequest_ExecutionIDFallsBackToMessageID(t *testing.T) {
	tests := []struct {
		name        string
		executionID string
		want        string
	}{
		{"explicit execution id is preserved", "exec-explicit", "exec-explicit"},
		{"missing execution id uses the envelope id", "", ollamaTestMessageID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newOllamaMaintenanceEnv(t, fakeOllama(t, ollamaInventoryRoutes()))

			env.svc.HandleInventoryRequest(t.Context(), ollamaInventoryMessage(t, tt.executionID))

			var result operatorv1.OllamaModelInventoryResult
			env.publishedResult(t, &result)
			assert.Equal(t, tt.want, result.ExecutionId)
		})
	}
}

func TestOllamaMaintenanceService_HandleInventoryRequest_PublishesTypedFailure(t *testing.T) {
	tests := []struct {
		name      string
		endpoint  func(t *testing.T) string
		message   func(t *testing.T) *PubSubCommandMessage
		wantError string
	}{
		{
			name:     "undecodable request payload",
			endpoint: func(t *testing.T) string { t.Helper(); return fakeOllama(t, ollamaInventoryRoutes()) },
			message: func(t *testing.T) *PubSubCommandMessage {
				t.Helper()
				return ollamaWithPayload(ollamaInventoryMessage(t, ""), []byte{0xff, 0xff})
			},
			wantError: "decode request payload",
		},
		{
			name:      "inference is not enabled",
			endpoint:  func(*testing.T) string { return "" },
			message:   func(t *testing.T) *PubSubCommandMessage { t.Helper(); return ollamaInventoryMessage(t, "") },
			wantError: constants.ErrInferenceBackendUnavailable.Error(),
		},
		{
			name: "provider is unavailable",
			endpoint: func(t *testing.T) string {
				t.Helper()
				return fakeOllama(t, map[string]http.HandlerFunc{"/api/tags": ollamaStatus(http.StatusInternalServerError)})
			},
			message:   func(t *testing.T) *PubSubCommandMessage { t.Helper(); return ollamaInventoryMessage(t, "") },
			wantError: constants.ErrInferenceBackendUnavailable.Error(),
		},
		{
			name: "provider reports no installed models",
			endpoint: func(t *testing.T) string {
				t.Helper()
				return fakeOllama(t, map[string]http.HandlerFunc{"/api/tags": ollamaJSON(`{"models":[]}`)})
			},
			message:   func(t *testing.T) *PubSubCommandMessage { t.Helper(); return ollamaInventoryMessage(t, "") },
			wantError: constants.ErrInferenceModelNotFound.Error(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newOllamaMaintenanceEnv(t, tt.endpoint(t))

			env.svc.HandleInventoryRequest(t.Context(), tt.message(t))

			var result operatorv1.OllamaModelInventoryResult
			envelope := env.publishedResult(t, &result)
			assert.Equal(t, string(constants.Event.Operator.OllamaModelInventory.Failed), envelope.EventType)
			assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED, result.Status)
			assert.Contains(t, result.ErrorMessage, tt.wantError)
			assert.NotEmpty(t, result.ErrorType)
		})
	}
}

func TestOllamaMaintenanceService_HandleInventoryRequest_RecordsObservedStateEvidence(t *testing.T) {
	t.Run("success records the completed event with the inventory content", func(t *testing.T) {
		env := newOllamaMaintenanceEnv(t, fakeOllama(t, ollamaInventoryRoutes()))

		env.svc.HandleInventoryRequest(t.Context(), ollamaInventoryMessage(t, "exec-1"))

		events, err := env.eventsStore.ListEvents(ollamaTestSessionID, 10, 0)
		require.NoError(t, err)
		require.Len(t, events, 1)
		assert.Equal(t, constants.Event.Operator.OllamaModelInventory.Completed, events[0].Type)
		assert.Equal(t, ollamaTestSessionID, events[0].OperatorSessionID)
		assert.Contains(t, events[0].ContentText, "alias-one:latest")
		assert.True(t, events[0].StoredLocally)
	})

	t.Run("failure records the failed event", func(t *testing.T) {
		env := newOllamaMaintenanceEnv(t, "")

		env.svc.HandleInventoryRequest(t.Context(), ollamaInventoryMessage(t, "exec-1"))

		events, err := env.eventsStore.ListEvents(ollamaTestSessionID, 10, 0)
		require.NoError(t, err)
		require.Len(t, events, 1)
		assert.Equal(t, constants.Event.Operator.OllamaModelInventory.Failed, events[0].Type)
	})

	t.Run("evidence failure never blocks the published result", func(t *testing.T) {
		// The session is never created, so the real store rejects the evidence event.
		env := newOllamaMaintenanceEnvWithEventsStore(t, fakeOllama(t, ollamaInventoryRoutes()), storagetest.NewTestEventsStore(t), nil)

		env.svc.HandleInventoryRequest(t.Context(), ollamaInventoryMessage(t, "exec-1"))

		var result operatorv1.OllamaModelInventoryResult
		env.publishedResult(t, &result)
		assert.Len(t, result.Entries, 2)
	})
}

func TestOllamaMaintenanceService_HandleResidencyRequest_PublishesTypedResidency(t *testing.T) {
	env := newOllamaMaintenanceEnv(t, fakeOllama(t, map[string]http.HandlerFunc{
		"/api/ps": ollamaJSON(`{"models":[{"name":"qwen3:0.6b"},{"name":"qwen3:1.7b"}]}`),
	}))

	env.svc.HandleResidencyRequest(t.Context(), ollamaResidencyMessage(t, "exec-77"))

	var result operatorv1.OllamaModelResidencyResult
	envelope := env.publishedResult(t, &result)
	assert.Equal(t, string(constants.Event.Operator.OllamaModelResidency.Completed), envelope.EventType)
	assert.Equal(t, "exec-77", result.ExecutionId)
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, result.Status)
	require.Len(t, result.Models, 2)
	assert.Equal(t, "qwen3:0.6b", result.Models[0].Name)
	assert.Equal(t, "qwen3:1.7b", result.Models[1].Name)
}

func TestOllamaMaintenanceService_HandleResidencyRequest_NoResidentModelsIsAValidEmptyResult(t *testing.T) {
	env := newOllamaMaintenanceEnv(t, fakeOllama(t, map[string]http.HandlerFunc{"/api/ps": ollamaJSON(`{"models":[]}`)}))

	env.svc.HandleResidencyRequest(t.Context(), ollamaResidencyMessage(t, ""))

	var result operatorv1.OllamaModelResidencyResult
	envelope := env.publishedResult(t, &result)
	assert.Equal(t, string(constants.Event.Operator.OllamaModelResidency.Completed), envelope.EventType)
	assert.Empty(t, result.Models)
	assert.Equal(t, ollamaTestMessageID, result.ExecutionId, "missing execution id falls back to the envelope id")
}

func TestOllamaMaintenanceService_HandleResidencyRequest_PublishesTypedFailure(t *testing.T) {
	tests := []struct {
		name      string
		endpoint  func(t *testing.T) string
		message   func(t *testing.T) *PubSubCommandMessage
		wantError string
	}{
		{
			name: "undecodable request payload",
			endpoint: func(t *testing.T) string {
				t.Helper()
				return fakeOllama(t, map[string]http.HandlerFunc{"/api/ps": ollamaJSON(`{"models":[]}`)})
			},
			message: func(t *testing.T) *PubSubCommandMessage {
				t.Helper()
				return ollamaWithPayload(ollamaResidencyMessage(t, ""), []byte{0xff, 0xff})
			},
			wantError: "decode request payload",
		},
		{
			name:      "inference is not enabled",
			endpoint:  func(*testing.T) string { return "" },
			message:   func(t *testing.T) *PubSubCommandMessage { t.Helper(); return ollamaResidencyMessage(t, "") },
			wantError: constants.ErrInferenceBackendUnavailable.Error(),
		},
		{
			name: "provider is unavailable",
			endpoint: func(t *testing.T) string {
				t.Helper()
				return fakeOllama(t, map[string]http.HandlerFunc{"/api/ps": ollamaStatus(http.StatusBadGateway)})
			},
			message:   func(t *testing.T) *PubSubCommandMessage { t.Helper(); return ollamaResidencyMessage(t, "") },
			wantError: constants.ErrInferenceBackendUnavailable.Error(),
		},
		{
			name: "resident model without a name is rejected",
			endpoint: func(t *testing.T) string {
				t.Helper()
				return fakeOllama(t, map[string]http.HandlerFunc{"/api/ps": ollamaJSON(`{"models":[{"name":""}]}`)})
			},
			message:   func(t *testing.T) *PubSubCommandMessage { t.Helper(); return ollamaResidencyMessage(t, "") },
			wantError: constants.ErrInferenceProviderResponseInvalid.Error(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newOllamaMaintenanceEnv(t, tt.endpoint(t))

			env.svc.HandleResidencyRequest(t.Context(), tt.message(t))

			var result operatorv1.OllamaModelResidencyResult
			envelope := env.publishedResult(t, &result)
			assert.Equal(t, string(constants.Event.Operator.OllamaModelResidency.Failed), envelope.EventType)
			assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED, result.Status)
			assert.Contains(t, result.ErrorMessage, tt.wantError)
			assert.NotEmpty(t, result.ErrorType)
		})
	}
}

func TestOllamaMaintenanceService_BackendTargetsConfiguredEndpoint(t *testing.T) {
	hits := make(chan string, 4)
	endpoint := fakeOllama(t, map[string]http.HandlerFunc{
		"/api/ps": func(w http.ResponseWriter, r *http.Request) {
			hits <- r.Method + " " + r.URL.Path
			_, _ = w.Write([]byte(`{"models":[]}`))
		},
	})
	env := newOllamaMaintenanceEnv(t, endpoint)

	env.svc.HandleResidencyRequest(t.Context(), ollamaResidencyMessage(t, ""))

	require.Len(t, hits, 1, "residency must be a single read-only provider query")
	assert.Equal(t, "GET /api/ps", <-hits)
}

func TestOllamaMaintenanceService_HandleReleaseRequest_PublishesTypedRelease(t *testing.T) {
	released := make(chan string, 4)
	env := newOllamaMaintenanceEnv(t, fakeOllama(t, map[string]http.HandlerFunc{
		"/api/generate": func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Model string `json:"model"`
			}
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			released <- body.Model
			_, _ = w.Write([]byte(`{"model":"` + body.Model + `","done":true,"done_reason":"unload"}`))
		},
		"/api/ps": ollamaJSON(`{"models":[]}`),
	}))

	env.svc.HandleReleaseRequest(t.Context(), ollamaReleaseMessage(t, "exec-88", "qwen3:0.6b", "qwen3:1.7b"))

	var result operatorv1.OllamaModelReleaseResult
	envelope := env.publishedResult(t, &result)
	assert.Equal(t, string(constants.Event.Operator.OllamaModelRelease.Completed), envelope.EventType)
	assert.Equal(t, "exec-88", result.ExecutionId)
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, result.Status)
	require.Len(t, released, 2, "every requested tag must be unloaded")
	assert.Equal(t, "qwen3:0.6b", <-released)
	assert.Equal(t, "qwen3:1.7b", <-released)
}

func TestOllamaMaintenanceService_HandleReleaseRequest_PublishesTypedFailure(t *testing.T) {
	tests := []struct {
		name      string
		endpoint  func(t *testing.T) string
		message   func(t *testing.T) *PubSubCommandMessage
		wantError string
	}{
		{
			name: "undecodable request payload",
			endpoint: func(t *testing.T) string {
				t.Helper()
				return fakeOllama(t, map[string]http.HandlerFunc{"/api/ps": ollamaJSON(`{"models":[]}`)})
			},
			message: func(t *testing.T) *PubSubCommandMessage {
				t.Helper()
				return ollamaWithPayload(ollamaReleaseMessage(t, "", "qwen3:0.6b"), []byte{0xff, 0xff})
			},
			wantError: "decode request payload",
		},
		{
			name: "empty release set is rejected before any provider call",
			endpoint: func(t *testing.T) string {
				t.Helper()
				return fakeOllama(t, map[string]http.HandlerFunc{"/api/ps": ollamaJSON(`{"models":[]}`)})
			},
			message:   func(t *testing.T) *PubSubCommandMessage { t.Helper(); return ollamaReleaseMessage(t, "") },
			wantError: "at least one model tag is required",
		},
		{
			name: "option-like or shell-shaped tag is rejected before any provider call",
			endpoint: func(t *testing.T) string {
				t.Helper()
				return fakeOllama(t, map[string]http.HandlerFunc{"/api/ps": ollamaJSON(`{"models":[]}`)})
			},
			message: func(t *testing.T) *PubSubCommandMessage {
				t.Helper()
				return ollamaReleaseMessage(t, "", "qwen3:0.6b;whoami")
			},
			wantError: constants.ErrInferenceModelTagInvalid.Error(),
		},
		{
			name:      "inference is not enabled",
			endpoint:  func(*testing.T) string { return "" },
			message:   func(t *testing.T) *PubSubCommandMessage { t.Helper(); return ollamaReleaseMessage(t, "", "qwen3:0.6b") },
			wantError: constants.ErrInferenceBackendUnavailable.Error(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newOllamaMaintenanceEnv(t, tt.endpoint(t))

			env.svc.HandleReleaseRequest(t.Context(), tt.message(t))

			var result operatorv1.OllamaModelReleaseResult
			envelope := env.publishedResult(t, &result)
			assert.Equal(t, string(constants.Event.Operator.OllamaModelRelease.Failed), envelope.EventType)
			assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED, result.Status)
			assert.Contains(t, result.ErrorMessage, tt.wantError)
			assert.NotEmpty(t, result.ErrorType)
		})
	}
}

func TestOllamaMaintenanceService_HandlePullRequest_PublishesTypedPull(t *testing.T) {
	bodies := make(chan string, 1)
	env := newOllamaMaintenanceEnv(t, fakeOllama(t, map[string]http.HandlerFunc{
		"/api/pull": func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			bodies <- string(body)
			_, _ = w.Write([]byte(`{"status":"success"}` + "\n"))
		},
	}))

	_, err := env.svc.HandlePullRequest(t.Context(), ollamaPullMessage(t, "exec-pull", "qwen3:0.6b", 60))

	require.NoError(t, err)
	var result operatorv1.OllamaModelPullResult
	envelope := env.publishedResult(t, &result)
	assert.Equal(t, string(constants.Event.Operator.OllamaModelPull.Completed), envelope.EventType)
	assert.Equal(t, "exec-pull", result.ExecutionId)
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, result.Status)
	assert.JSONEq(t, `{"model":"qwen3:0.6b","stream":false}`, <-bodies)
}

func TestOllamaMaintenanceService_HandlePullRequest_FailureReturnsItsErrorAndTypedResult(t *testing.T) {
	providerError := map[string]http.HandlerFunc{"/api/pull": func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"model not found"}`))
	}}
	streamedError := map[string]http.HandlerFunc{"/api/pull": ollamaJSON(`{"error":"disk full"}` + "\n")}
	tests := []struct {
		name         string
		routes       map[string]http.HandlerFunc
		endpointless bool
		message      func(t *testing.T) *PubSubCommandMessage
		wantErr      error
		wantKind     string
		wantMessage  string
	}{
		{
			name:   "provider API error",
			routes: providerError,
			message: func(t *testing.T) *PubSubCommandMessage {
				t.Helper()
				return ollamaPullMessage(t, "", "qwen3:0.6b", 60)
			},
			wantErr:     constants.ErrOllamaAPI,
			wantKind:    "provider",
			wantMessage: "model not found",
		},
		{
			name:   "error streamed during the pull",
			routes: streamedError,
			message: func(t *testing.T) *PubSubCommandMessage {
				t.Helper()
				return ollamaPullMessage(t, "", "qwen3:0.6b", 60)
			},
			wantErr:     constants.ErrOllamaPull,
			wantKind:    "provider",
			wantMessage: "disk full",
		},
		{
			name:   "shell-shaped tag is rejected before any provider call",
			routes: providerError,
			message: func(t *testing.T) *PubSubCommandMessage {
				t.Helper()
				return ollamaPullMessage(t, "", "qwen3;whoami", 60)
			},
			wantErr:     constants.ErrInferenceModelTagInvalid,
			wantKind:    "other",
			wantMessage: constants.ErrInferenceModelTagInvalid.Error(),
		},
		{
			name:         "inference is not enabled",
			endpointless: true,
			message: func(t *testing.T) *PubSubCommandMessage {
				t.Helper()
				return ollamaPullMessage(t, "", "qwen3:0.6b", 60)
			},
			wantErr:     constants.ErrInferenceBackendUnavailable,
			wantKind:    string(inference.AttemptFailureBackendUnavailable),
			wantMessage: constants.ErrInferenceBackendUnavailable.Error(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			endpoint := ""
			if !tt.endpointless {
				endpoint = fakeOllama(t, tt.routes)
			}
			env := newOllamaMaintenanceEnv(t, endpoint)

			_, err := env.svc.HandlePullRequest(t.Context(), tt.message(t))

			require.ErrorIs(t, err, tt.wantErr, "the returned error is what L5 signs as a FAILED receipt")
			var result operatorv1.OllamaModelPullResult
			envelope := env.publishedResult(t, &result)
			assert.Equal(t, string(constants.Event.Operator.OllamaModelPull.Failed), envelope.EventType)
			assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED, result.Status)
			assert.Equal(t, tt.wantKind, result.ErrorType)
			assert.Contains(t, result.ErrorMessage, tt.wantMessage)
		})
	}
}

func TestOllamaMaintenanceService_HandlePullRequest_RequestTimeoutBoundsTheDownload(t *testing.T) {
	release := make(chan struct{})
	endpoint := fakeOllama(t, map[string]http.HandlerFunc{
		"/api/pull": func(http.ResponseWriter, *http.Request) { <-release },
	})
	// Registered after fakeOllama so it runs first: server.Close waits for this
	// handler, which only release can end.
	t.Cleanup(func() { close(release) })
	env := newOllamaMaintenanceEnv(t, endpoint)

	_, err := env.svc.HandlePullRequest(t.Context(), ollamaPullMessage(t, "", "qwen3:0.6b", 1))

	require.ErrorIs(t, err, context.DeadlineExceeded)
	var result operatorv1.OllamaModelPullResult
	env.publishedResult(t, &result)
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED, result.Status)
	assert.Equal(t, "timeout", result.ErrorType)
}

func TestOllamaMaintenanceService_HandleCopyRequest_PublishesTypedCopy(t *testing.T) {
	bodies := make(chan string, 1)
	env := newOllamaMaintenanceEnv(t, fakeOllama(t, map[string]http.HandlerFunc{
		"/api/copy": func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			bodies <- string(body)
		},
	}))

	_, err := env.svc.HandleCopyRequest(t.Context(), ollamaCopyMessage(t, "exec-copy", "hf.co/a/b:Q4", "b:latest"))

	require.NoError(t, err)
	var result operatorv1.OllamaModelCopyResult
	envelope := env.publishedResult(t, &result)
	assert.Equal(t, string(constants.Event.Operator.OllamaModelCopy.Completed), envelope.EventType)
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, result.Status)
	assert.JSONEq(t, `{"source":"hf.co/a/b:Q4","destination":"b:latest"}`, <-bodies)
}

func TestOllamaMaintenanceService_HandleCopyRequest_FailureReturnsItsErrorAndTypedResult(t *testing.T) {
	env := newOllamaMaintenanceEnv(t, fakeOllama(t, map[string]http.HandlerFunc{"/api/copy": ollamaStatus(http.StatusNotFound)}))

	_, err := env.svc.HandleCopyRequest(t.Context(), ollamaCopyMessage(t, "", "missing:1b", "alias:1b"))

	require.ErrorIs(t, err, constants.ErrOllamaAPI)
	var result operatorv1.OllamaModelCopyResult
	envelope := env.publishedResult(t, &result)
	assert.Equal(t, string(constants.Event.Operator.OllamaModelCopy.Failed), envelope.EventType)
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED, result.Status)
	assert.Equal(t, "provider", result.ErrorType)
}
