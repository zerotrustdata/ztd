// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package inference

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

const (
	hostedChatTestKey   = "test-hosted-chat-key"
	hostedChatTestModel = "deepseek-ai/DeepSeek-V4.1-Flash"
)

type handlerRoundTripper struct {
	handler http.Handler
}

func (rt handlerRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	rt.handler.ServeHTTP(rec, r)
	resp := rec.Result()
	resp.Request = r
	return resp, nil
}

func newTestHostedChatBackend(t *testing.T, providerClass string, handler http.Handler) *HostedChatBackend {
	t.Helper()

	origin, ok := constants.HostedInferenceProviderOrigin(providerClass)
	require.True(t, ok)

	logger := slog.New(slog.DiscardHandler)
	var (
		backend *HostedChatBackend
		err     error
	)
	switch providerClass {
	case constants.InferenceProviderBaseten:
		backend, err = NewBasetenBackend(origin, hostedChatTestKey, logger)
	case constants.InferenceProviderNebius:
		backend, err = NewNebiusBackend(origin, hostedChatTestKey, logger)
	default:
		t.Fatalf("unexpected provider class %q", providerClass)
	}
	require.NoError(t, err)

	backend.client = &http.Client{Transport: handlerRoundTripper{handler: handler}}
	return backend
}

func TestNewBasetenAndNebiusBackends_Validation(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	for _, tc := range []struct {
		class  string
		envKey constants.EnvVarKey
		ctor   func(string, string, *slog.Logger) (*HostedChatBackend, error)
	}{
		{constants.InferenceProviderBaseten, constants.EnvVar.BasetenAPIKey, NewBasetenBackend},
		{constants.InferenceProviderNebius, constants.EnvVar.NebiusAPIKey, NewNebiusBackend},
	} {
		t.Run(tc.class, func(t *testing.T) {
			origin, ok := constants.HostedInferenceProviderOrigin(tc.class)
			require.True(t, ok)

			_, err := tc.ctor(origin, hostedChatTestKey, nil)
			require.ErrorIs(t, err, constants.ErrMissingRequiredField)

			_, err = tc.ctor("https://evil.example", hostedChatTestKey, logger)
			require.ErrorIs(t, err, constants.ErrInferenceEndpointInvalid)

			_, err = tc.ctor(origin, "", logger)
			require.ErrorIs(t, err, constants.ErrInferenceHostedProviderKeyMissing)

			_, err = tc.ctor(origin, "bad\nkey", logger)
			require.ErrorIs(t, err, constants.ErrInferenceHostedProviderKeyMissing)

			t.Setenv(string(tc.envKey), hostedChatTestKey)
			hosted, err := NewHostedBackend(tc.class, logger)
			require.NoError(t, err)
			assert.Equal(t, tc.class, hosted.ProviderClass())
		})
	}
}

func TestValidateNamespacedHostedModelID(t *testing.T) {
	for _, valid := range []string{
		"deepseek-ai/DeepSeek-V4.1-Flash",
		"zai-org/GLM-5.4",
		"nvidia/Nemotron-3_5-Lightning",
		"openai/gpt-oss-120b",
		"gpt-5",
	} {
		require.NoError(t, validateNamespacedHostedModelID(valid), valid)
	}
	for _, invalid := range []string{
		"",
		"/leading",
		"trailing/",
		"a/b/c",
		"org/..",
		"../etc/passwd",
		"org/model%2Fescape",
		"org/model with space",
		strings.Repeat("a", hostedChatMaxIDLen+1),
	} {
		assert.ErrorIs(t, validateNamespacedHostedModelID(invalid), constants.ErrInferenceModelRefInvalid, invalid)
	}
}

func TestHostedChatBackend_InventoryAndGenerate(t *testing.T) {
	for _, class := range []string{constants.InferenceProviderBaseten, constants.InferenceProviderNebius} {
		t.Run(class, func(t *testing.T) {
			origin, _ := constants.HostedInferenceProviderOrigin(class)
			const created int64 = 1796534000

			mux := http.NewServeMux()
			mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "Bearer "+hostedChatTestKey, r.Header.Get(constants.HeaderAuthorization))
				w.Header().Set("Content-Type", "application/json")
				payload := map[string]any{
					"data": []map[string]any{
						{
							"id":                 hostedChatTestModel,
							"object":             "model",
							"created":            created,
							"owned_by":           class,
							"context_length":     131072,
							"quantization":       "fp4",
							"supported_features": []string{"tools", "reasoning"},
						},
					},
				}
				if class == constants.InferenceProviderNebius {
					payload["object"] = "list"
				}
				_ = json.NewEncoder(w).Encode(payload)
			})
			mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "Bearer "+hostedChatTestKey, r.Header.Get(constants.HeaderAuthorization))
				var reqBody hostedChatRequest
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&reqBody))
				assert.Equal(t, hostedChatTestModel, reqBody.Model)
				assert.True(t, reqBody.Stream)
				assert.True(t, reqBody.StreamOptions.IncludeUsage)
				assert.Equal(t, "auto", reqBody.ToolChoice)
				assert.Len(t, reqBody.Tools, 1)

				w.Header().Set("Content-Type", "text/event-stream")
				flusher, _ := w.(http.Flusher)
				frames := []string{
					`{"id":"chatcmpl-123","model":"deepseek-ai/DeepSeek-V4.1-Flash","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Need to call weather tool."}}]}`,
					`{"id":"chatcmpl-123","model":"deepseek-ai/DeepSeek-V4.1-Flash","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":"}}]}}]}`,
					`{"id":"chatcmpl-123","model":"deepseek-ai/DeepSeek-V4.1-Flash","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Seattle\"}"}}]}}]}`,
					`{"id":"chatcmpl-123","model":"deepseek-ai/DeepSeek-V4.1-Flash","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
					`{"id":"chatcmpl-123","model":"deepseek-ai/DeepSeek-V4.1-Flash","choices":[],"usage":{"prompt_tokens":120,"completion_tokens":35,"total_tokens":155,"prompt_tokens_details":{"cached_tokens":64},"completion_tokens_details":{"reasoning_tokens":12}}}`,
				}
				for _, frame := range frames {
					_, _ = io.WriteString(w, "data: "+frame+"\n\n")
					if flusher != nil {
						flusher.Flush()
					}
				}
				_, _ = io.WriteString(w, "data: [DONE]\n\n")
			})

			backend := newTestHostedChatBackend(t, class, mux)
			entries, err := backend.ListProviderModelInventory(context.Background())
			require.NoError(t, err)
			require.Len(t, entries, 1)
			assert.Equal(t, class, entries[0].ProviderClass)
			assert.Equal(t, hostedChatTestModel, entries[0].ServedModelTag)
			assert.Equal(t, "deepseek", entries[0].ModelFamily)
			assert.Equal(t, uint32(131072), entries[0].ContextLimit)
			assert.Equal(t, "fp4", entries[0].Quantization)
			assert.Contains(t, entries[0].AdvertisedCapabilities, "tools")

			wantVersion := "1796534000"
			if class == constants.InferenceProviderNebius {
				wantVersion = hostedChatTestModel
			}
			wantDigest, err := models.ComputeHostedModelIdentityDigest(class, origin, hostedChatTestModel, wantVersion)
			require.NoError(t, err)
			assert.Equal(t, wantDigest, entries[0].ModelDigest)

			resp, err := backend.Generate(context.Background(), models.GenerateRequest{
				ProviderClass: class,
				Model:         hostedChatTestModel,
				ModelDigest:   wantDigest,
				Messages: []*operatorv1.InferenceMessage{{
					Role: operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER,
					Parts: []*operatorv1.InferenceMessagePart{{
						Part: &operatorv1.InferenceMessagePart_Text{Text: "Call get_weather for Seattle"},
					}},
				}},
				Tools: []*operatorv1.InferenceToolDeclaration{{
					Name:        "get_weather",
					Description: "Get weather",
					JsonSchema:  `{"properties":{"city":{"type":"string"}},"required":["city"],"type":"object"}`,
				}},
			})
			require.NoError(t, err)
			assert.Equal(t, "stop", resp.FinishReason)
			assert.Equal(t, int32(120), resp.PromptTokens)
			assert.Equal(t, int32(35), resp.CompletionTokens)
			assert.Equal(t, int32(155), resp.TotalTokens)
			require.NotNil(t, resp.CacheTokens)
			assert.Equal(t, int32(64), *resp.CacheTokens)
			require.NotNil(t, resp.ThinkingTokens)
			assert.Equal(t, int32(12), *resp.ThinkingTokens)
			require.Len(t, resp.Parts, 2)
			assert.Equal(t, "Need to call weather tool.", resp.Parts[0].GetThinking())
			assert.Equal(t, "get_weather", resp.Parts[1].GetToolCall().GetName())
			assert.JSONEq(t, `{"city":"Seattle"}`, resp.Parts[1].GetToolCall().GetArgumentsJson())

			require.NoError(t, models.ValidateHostedEgress(class, hostedChatTestModel, wantDigest, resp.ToProtoInferenceResult()))
		})
	}
}

func TestHostedChatBackend_FailClosedOnDigestMismatchAndReroute(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"object": "list",
			"data": []map[string]any{
				{"id": hostedChatTestModel, "object": "model", "created": 1796534000, "owned_by": "baseten"},
			},
		})
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl-1\",\"model\":\"other-org/rerouted-model\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	})

	backend := newTestHostedChatBackend(t, constants.InferenceProviderBaseten, mux)
	userMsg := []*operatorv1.InferenceMessage{{
		Role:  operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER,
		Parts: []*operatorv1.InferenceMessagePart{{Part: &operatorv1.InferenceMessagePart_Text{Text: "hi"}}},
	}}

	// Pinned digest mismatch fails before egress.
	_, err := backend.Generate(context.Background(), models.GenerateRequest{
		ProviderClass: constants.InferenceProviderBaseten,
		Model:         hostedChatTestModel,
		ModelDigest:   strings.Repeat("a", 64),
		Messages:      userMsg,
	})
	require.ErrorIs(t, err, constants.ErrInferenceModelDigestMismatch)

	// Provider rerouting to a different model fails closed when digest is pinned.
	origin, _ := constants.HostedInferenceProviderOrigin(constants.InferenceProviderBaseten)
	wantDigest, err := models.ComputeHostedModelIdentityDigest(constants.InferenceProviderBaseten, origin, hostedChatTestModel, "1796534000")
	require.NoError(t, err)
	_, err = backend.Generate(context.Background(), models.GenerateRequest{
		ProviderClass: constants.InferenceProviderBaseten,
		Model:         hostedChatTestModel,
		ModelDigest:   wantDigest,
		Messages:      userMsg,
	})
	require.ErrorIs(t, err, constants.ErrInferenceModelDigestMismatch)
}
