// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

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
	case constants.InferenceProviderOpenRouter:
		backend, err = NewOpenRouterBackend(origin, hostedChatTestKey, logger)
	case constants.InferenceProviderMistral:
		backend, err = NewMistralBackend(origin, hostedChatTestKey, logger)
	case constants.InferenceProviderXAI:
		backend, err = NewXAIBackend(origin, hostedChatTestKey, logger)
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
		{constants.InferenceProviderOpenRouter, constants.EnvVar.OpenRouterAPIKey, NewOpenRouterBackend},
		{constants.InferenceProviderMistral, constants.EnvVar.MistralAPIKey, NewMistralBackend},
		{constants.InferenceProviderXAI, constants.EnvVar.GrokAPIKey, NewXAIBackend},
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
		require.NoError(t, validateHostedChatModelID(constants.InferenceProviderBaseten, valid), valid)
	}
	require.NoError(t, validateHostedChatModelID(constants.InferenceProviderOpenRouter, "meta-llama/llama-3.3-70b-instruct:free"))
	require.ErrorIs(t, validateHostedChatModelID(constants.InferenceProviderBaseten, "meta-llama/llama-3.3-70b-instruct:free"), constants.ErrInferenceModelRefInvalid)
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
		require.ErrorIs(t, validateHostedChatModelID(constants.InferenceProviderBaseten, invalid), constants.ErrInferenceModelRefInvalid, invalid)
		require.ErrorIs(t, validateHostedChatModelID(constants.InferenceProviderOpenRouter, invalid), constants.ErrInferenceModelRefInvalid, invalid)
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

func TestHostedChatBackend_OpenRouterAndMistralWireQuirks(t *testing.T) {
	t.Run("openrouter uses /api/v1, omits object fields, and pins canonical_slug", func(t *testing.T) {
		const (
			modelID       = "anthropic/claude-sonnet-4.6"
			canonicalSlug = "anthropic/claude-4.6-sonnet-20260217"
		)
		origin, _ := constants.HostedInferenceProviderOrigin(constants.InferenceProviderOpenRouter)
		mux := http.NewServeMux()
		mux.HandleFunc("/api/v1/models", func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "Bearer "+hostedChatTestKey, r.Header.Get(constants.HeaderAuthorization))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{
						"id":                   modelID,
						"canonical_slug":       canonicalSlug,
						"created":              1771342990,
						"context_length":       1000000,
						"supported_parameters": []string{"tools", "temperature"},
					},
				},
			})
		})
		mux.HandleFunc("/api/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, ": OPENROUTER PROCESSING\n\n")
			_, _ = io.WriteString(w, `data: {"id":"gen-1","model":"anthropic/claude-sonnet-4.6","choices":[{"index":0,"delta":{"role":"assistant","content":"ok"},"finish_reason":null}]}`+"\n\n")
			_, _ = io.WriteString(w, `data: {"id":"gen-1","model":"anthropic/claude-sonnet-4.6","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`+"\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		})

		backend := newTestHostedChatBackend(t, constants.InferenceProviderOpenRouter, mux)
		entries, err := backend.ListProviderModelInventory(context.Background())
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, uint32(1000000), entries[0].ContextLimit)
		assert.Contains(t, entries[0].AdvertisedCapabilities, "tools")

		wantDigest, err := models.ComputeHostedModelIdentityDigest(constants.InferenceProviderOpenRouter, origin, modelID, canonicalSlug)
		require.NoError(t, err)
		assert.Equal(t, wantDigest, entries[0].ModelDigest)

		resp, err := backend.Generate(context.Background(), models.GenerateRequest{
			ProviderClass: constants.InferenceProviderOpenRouter,
			Model:         modelID,
			ModelDigest:   wantDigest,
			Messages: []*operatorv1.InferenceMessage{{
				Role:  operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER,
				Parts: []*operatorv1.InferenceMessagePart{{Part: &operatorv1.InferenceMessagePart_Text{Text: "Say ok"}}},
			}},
		})
		require.NoError(t, err)
		require.Len(t, resp.Parts, 1)
		assert.Equal(t, "ok", resp.Parts[0].GetText())
		require.NoError(t, models.ValidateHostedEgress(constants.InferenceProviderOpenRouter, modelID, wantDigest, resp.ToProtoInferenceResult()))
	})

	t.Run("mistral decodes structured thinking blocks, max_context_length, and pins model ID", func(t *testing.T) {
		const modelID = "mistral-large-4"
		origin, _ := constants.HostedInferenceProviderOrigin(constants.InferenceProviderMistral)
		mux := http.NewServeMux()
		mux.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object": "list",
				"data": []map[string]any{
					{
						"id":                 modelID,
						"object":             "model",
						"created":            1796582562,
						"owned_by":           "mistralai",
						"max_context_length": 1048576,
						"capabilities":       map[string]any{"function_calling": true, "reasoning": true},
					},
				},
			})
		})
		mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			frames := []string{
				`{"id":"m-1","model":"mistral-large-4","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`,
				`{"id":"m-1","model":"mistral-large-4","choices":[{"index":0,"delta":{"content":[{"type":"thinking","thinking":[{"type":"text","text":"Need echo."}]}]},"finish_reason":null}]}`,
				`{"id":"m-1","model":"mistral-large-4","choices":[{"index":0,"delta":{"content":[{"type":"text","text":"Done."}]},"finish_reason":null}]}`,
				`{"id":"m-1","model":"mistral-large-4","choices":[{"index":0,"delta":{"tool_calls":[{"id":"tc1","type":"function","function":{"name":"probe_echo","arguments":"{\"msg\":\"hi\"}"},"index":0}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":20,"completion_tokens":10,"total_tokens":30,"completion_tokens_details":{"reasoning_tokens":5}}}`,
			}
			for _, f := range frames {
				_, _ = io.WriteString(w, "data: "+f+"\n\n")
			}
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		})

		backend := newTestHostedChatBackend(t, constants.InferenceProviderMistral, mux)
		entries, err := backend.ListProviderModelInventory(context.Background())
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, uint32(1048576), entries[0].ContextLimit)
		assert.Contains(t, entries[0].AdvertisedCapabilities, "tools")

		wantDigest, err := models.ComputeHostedModelIdentityDigest(constants.InferenceProviderMistral, origin, modelID, modelID)
		require.NoError(t, err)
		assert.Equal(t, wantDigest, entries[0].ModelDigest)

		resp, err := backend.Generate(context.Background(), models.GenerateRequest{
			ProviderClass: constants.InferenceProviderMistral,
			Model:         modelID,
			ModelDigest:   wantDigest,
			Messages: []*operatorv1.InferenceMessage{{
				Role:  operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER,
				Parts: []*operatorv1.InferenceMessagePart{{Part: &operatorv1.InferenceMessagePart_Text{Text: "Echo hi"}}},
			}},
			Tools: []*operatorv1.InferenceToolDeclaration{{
				Name:       "probe_echo",
				JsonSchema: `{"properties":{"msg":{"type":"string"}},"required":["msg"],"type":"object"}`,
			}},
		})
		require.NoError(t, err)
		require.Len(t, resp.Parts, 3)
		assert.Equal(t, "Need echo.", resp.Parts[0].GetThinking())
		assert.Equal(t, "Done.", resp.Parts[1].GetText())
		assert.Equal(t, "probe_echo", resp.Parts[2].GetToolCall().GetName())
		require.NoError(t, models.ValidateHostedEgress(constants.InferenceProviderMistral, modelID, wantDigest, resp.ToProtoInferenceResult()))
	})
}

func TestHostedChatBackend_ThinkingControlAndStatusErrors(t *testing.T) {
	t.Parallel()

	baseReq := func(class string) models.GenerateRequest {
		return models.GenerateRequest{
			ProviderClass: class,
			Model:         hostedChatTestModel,
			Messages: []*operatorv1.InferenceMessage{{
				Role:  operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER,
				Parts: []*operatorv1.InferenceMessagePart{{Part: &operatorv1.InferenceMessagePart_Text{Text: "Say ok"}}},
			}},
		}
	}

	for _, class := range []string{constants.InferenceProviderNebius, constants.InferenceProviderMistral, constants.InferenceProviderBaseten, constants.InferenceProviderXAI} {
		t.Run(class+" maps thinking enabled and disabled to reasoning_effort", func(t *testing.T) {
			t.Parallel()
			backend := newTestHostedChatBackend(t, class, http.NewServeMux())

			reqOff := baseReq(class)
			reqOff.Thinking = &operatorv1.InferenceThinkingControl{Mode: &operatorv1.InferenceThinkingControl_Enabled{Enabled: false}}
			bodyOff, err := backend.buildChatRequest(reqOff)
			require.NoError(t, err)
			assert.Equal(t, "none", bodyOff.ReasoningEffort)
			assert.Nil(t, bodyOff.Reasoning)

			reqOn := baseReq(class)
			reqOn.Thinking = &operatorv1.InferenceThinkingControl{Mode: &operatorv1.InferenceThinkingControl_Enabled{Enabled: true}}
			bodyOn, err := backend.buildChatRequest(reqOn)
			require.NoError(t, err)
			assert.Equal(t, "medium", bodyOn.ReasoningEffort)
			assert.Nil(t, bodyOn.Reasoning)
		})
	}

	t.Run("mistral-5 models map thinking to supported low/high reasoning_effort and omit temperature/top_p", func(t *testing.T) {
		t.Parallel()
		backend := newTestHostedChatBackend(t, constants.InferenceProviderMistral, http.NewServeMux())
		topP := float32(0.95)
		seed := int32(42)
		for _, model := range []string{"mistral-5-flash", "mistral-5-nano"} {
			reqOff := baseReq(constants.InferenceProviderMistral)
			reqOff.Model = model
			reqOff.Temperature = 0.2
			reqOff.TopP = &topP
			reqOff.Seed = &seed
			reqOff.Thinking = &operatorv1.InferenceThinkingControl{Mode: &operatorv1.InferenceThinkingControl_Enabled{Enabled: false}}
			bodyOff, err := backend.buildChatRequest(reqOff)
			require.NoError(t, err)
			assert.Equal(t, "low", bodyOff.ReasoningEffort)
			assert.Nil(t, bodyOff.Temperature)
			assert.Nil(t, bodyOff.TopP)
			assert.Nil(t, bodyOff.Seed)
			require.NotNil(t, bodyOff.RandomSeed)
			assert.Equal(t, int32(42), *bodyOff.RandomSeed)

			reqOn := baseReq(constants.InferenceProviderMistral)
			reqOn.Model = model
			reqOn.Temperature = 0.2
			reqOn.TopP = &topP
			reqOn.Thinking = &operatorv1.InferenceThinkingControl{Mode: &operatorv1.InferenceThinkingControl_Enabled{Enabled: true}}
			bodyOn, err := backend.buildChatRequest(reqOn)
			require.NoError(t, err)
			assert.Equal(t, "high", bodyOn.ReasoningEffort)
			assert.Nil(t, bodyOn.Temperature)
			assert.Nil(t, bodyOn.TopP)
		}
	})

	t.Run("openrouter maps thinking enabled and disabled to reasoning object", func(t *testing.T) {
		t.Parallel()
		backend := newTestHostedChatBackend(t, constants.InferenceProviderOpenRouter, http.NewServeMux())

		reqOff := baseReq(constants.InferenceProviderOpenRouter)
		reqOff.Thinking = &operatorv1.InferenceThinkingControl{Mode: &operatorv1.InferenceThinkingControl_Enabled{Enabled: false}}
		bodyOff, err := backend.buildChatRequest(reqOff)
		require.NoError(t, err)
		assert.Empty(t, bodyOff.ReasoningEffort)
		require.NotNil(t, bodyOff.Reasoning)
		require.NotNil(t, bodyOff.Reasoning.Enabled)
		assert.False(t, *bodyOff.Reasoning.Enabled)

		reqOn := baseReq(constants.InferenceProviderOpenRouter)
		reqOn.Thinking = &operatorv1.InferenceThinkingControl{Mode: &operatorv1.InferenceThinkingControl_Enabled{Enabled: true}}
		bodyOn, err := backend.buildChatRequest(reqOn)
		require.NoError(t, err)
		require.NotNil(t, bodyOn.Reasoning)
		require.NotNil(t, bodyOn.Reasoning.Enabled)
		assert.True(t, *bodyOn.Reasoning.Enabled)
	})

	t.Run("thinking level is refused as capability unsupported", func(t *testing.T) {
		t.Parallel()
		backend := newTestHostedChatBackend(t, constants.InferenceProviderNebius, http.NewServeMux())
		req := baseReq(constants.InferenceProviderNebius)
		req.Thinking = &operatorv1.InferenceThinkingControl{Mode: &operatorv1.InferenceThinkingControl_Level{Level: "high"}}
		_, err := backend.buildChatRequest(req)
		require.ErrorIs(t, err, constants.ErrInferenceCapabilityUnsupported)
	})

	t.Run("provider 400 rejecting reasoning_effort classifies as capability unsupported", func(t *testing.T) {
		t.Parallel()
		nebiusBackend := newTestHostedChatBackend(t, constants.InferenceProviderNebius, http.NewServeMux())
		err := nebiusBackend.statusError(http.StatusBadRequest, []byte(`{"error":{"type":"BadRequestError","message":"Unsupported reasoning_effort: none. Expected one of: low, medium, high, xhigh.","param":null}}`), "meta-models/muse-spark-open", "attempt-1")
		require.ErrorIs(t, err, constants.ErrInferenceCapabilityUnsupported)

		mistralBackend := newTestHostedChatBackend(t, constants.InferenceProviderMistral, http.NewServeMux())
		err = mistralBackend.statusError(http.StatusBadRequest, []byte(`{"object":"error","message":"reasoning_effort none is not supported for this model"}`), "mistral-large-4", "attempt-2")
		require.ErrorIs(t, err, constants.ErrInferenceCapabilityUnsupported)
	})
}

func TestHostedChatBackend_XAIAdditiveReasoningTokenUsage(t *testing.T) {
	t.Parallel()
	backend := newTestHostedChatBackend(t, constants.InferenceProviderXAI, http.NewServeMux())

	int64Ptr := func(v int64) *int64 { return &v }

	t.Run("normalizes xAI additive reasoning_tokens when total matches exact sum", func(t *testing.T) {
		t.Parallel()
		usage := &hostedChatUsage{
			PromptTokens:     int64Ptr(269),
			CompletionTokens: int64Ptr(9),
			TotalTokens:      int64Ptr(407),
			CompletionTokensDetails: &struct {
				ReasoningTokens *int64 `json:"reasoning_tokens"`
			}{ReasoningTokens: int64Ptr(129)},
		}
		counts, err := backend.usageCounts(usage)
		require.NoError(t, err)
		assert.True(t, counts.reported)
		assert.Equal(t, int32(269), counts.prompt)
		assert.Equal(t, int32(138), counts.completion)
		assert.Equal(t, int32(407), counts.total)
		require.NotNil(t, counts.thinking)
		assert.Equal(t, int32(129), *counts.thinking)
	})

	t.Run("rejects mismatched totals fail-closed", func(t *testing.T) {
		t.Parallel()
		usage := &hostedChatUsage{
			PromptTokens:     int64Ptr(269),
			CompletionTokens: int64Ptr(9),
			TotalTokens:      int64Ptr(999),
			CompletionTokensDetails: &struct {
				ReasoningTokens *int64 `json:"reasoning_tokens"`
			}{ReasoningTokens: int64Ptr(129)},
		}
		_, err := backend.usageCounts(usage)
		require.ErrorIs(t, err, constants.ErrInferenceProviderResponseInvalid)
	})
}

func TestHostedChatBackend_XAIInventoryGenerateAndThinking(t *testing.T) {
	t.Parallel()

	const (
		chatModel    = "grok-4-0709"
		imagineModel = "grok-imagine-v1"
		imageModel   = "grok-2-image-1212"
		videoModel   = "grok-video-preview"
	)
	origin, ok := constants.HostedInferenceProviderOrigin(constants.InferenceProviderXAI)
	require.True(t, ok)

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer "+hostedChatTestKey, r.Header.Get(constants.HeaderAuthorization))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"object": "list",
			"data": []map[string]any{
				{"id": chatModel, "object": "model", "created": 1796582562, "owned_by": "xai"},
				{"id": imagineModel, "object": "model", "created": 1796582563, "owned_by": "xai"},
				{"id": imageModel, "object": "model", "created": 1796582564, "owned_by": "xai"},
				{"id": videoModel, "object": "model", "created": 1796582565, "owned_by": "xai"},
			},
		})
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer "+hostedChatTestKey, r.Header.Get(constants.HeaderAuthorization))
		var reqBody hostedChatRequest
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&reqBody))
		assert.Equal(t, chatModel, reqBody.Model)
		assert.True(t, reqBody.Stream)
		assert.True(t, reqBody.StreamOptions.IncludeUsage)
		assert.Equal(t, "medium", reqBody.ReasoningEffort)
		assert.Nil(t, reqBody.Reasoning)
		assert.Equal(t, "auto", reqBody.ToolChoice)
		assert.Len(t, reqBody.Tools, 1)

		w.Header().Set("Content-Type", "text/event-stream")
		frames := []string{
			`{"id":"xai-1","model":"grok-4-0709","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Checking tool."}}]}`,
			`{"id":"xai-1","model":"grok-4-0709","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_xai_1","type":"function","function":{"name":"probe_echo","arguments":"{\"msg\":\"hi\"}"}}]}}]}`,
			`{"id":"xai-1","model":"grok-4-0709","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			`{"id":"xai-1","model":"grok-4-0709","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":150,"prompt_tokens_details":{"cached_tokens":40},"completion_tokens_details":{"reasoning_tokens":30}}}`,
		}
		for _, frame := range frames {
			_, _ = io.WriteString(w, "data: "+frame+"\n\n")
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	})

	backend := newTestHostedChatBackend(t, constants.InferenceProviderXAI, mux)

	entries, err := backend.ListProviderModelInventory(context.Background())
	require.NoError(t, err)
	require.Len(t, entries, 4)

	byTag := make(map[string]ProviderModelInventoryEntry, len(entries))
	for _, entry := range entries {
		assert.Equal(t, constants.InferenceProviderXAI, entry.ProviderClass)
		assert.Equal(t, "grok", entry.ModelFamily)
		byTag[entry.ServedModelTag] = entry
	}

	assert.Equal(t, []string{"completion", "tools"}, byTag[chatModel].AdvertisedCapabilities)
	assert.Equal(t, []string{"completion"}, byTag[imagineModel].AdvertisedCapabilities)
	assert.Equal(t, []string{"completion"}, byTag[imageModel].AdvertisedCapabilities)
	assert.Equal(t, []string{"completion"}, byTag[videoModel].AdvertisedCapabilities)

	wantDigest, err := models.ComputeHostedModelIdentityDigest(constants.InferenceProviderXAI, origin, chatModel, chatModel)
	require.NoError(t, err)
	assert.Equal(t, wantDigest, byTag[chatModel].ModelDigest, "xAI modelVersion must pin model ID")

	resp, err := backend.Generate(context.Background(), models.GenerateRequest{
		ProviderClass: constants.InferenceProviderXAI,
		Model:         chatModel,
		ModelDigest:   wantDigest,
		Thinking:      &operatorv1.InferenceThinkingControl{Mode: &operatorv1.InferenceThinkingControl_Enabled{Enabled: true}},
		Messages: []*operatorv1.InferenceMessage{{
			Role:  operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER,
			Parts: []*operatorv1.InferenceMessagePart{{Part: &operatorv1.InferenceMessagePart_Text{Text: "Echo hi"}}},
		}},
		Tools: []*operatorv1.InferenceToolDeclaration{{
			Name:       "probe_echo",
			JsonSchema: `{"properties":{"msg":{"type":"string"}},"required":["msg"],"type":"object"}`,
		}},
	})
	require.NoError(t, err)
	assert.Equal(t, "stop", resp.FinishReason)
	assert.Equal(t, int32(100), resp.PromptTokens)
	assert.Equal(t, int32(50), resp.CompletionTokens)
	assert.Equal(t, int32(150), resp.TotalTokens)
	require.NotNil(t, resp.CacheTokens)
	assert.Equal(t, int32(40), *resp.CacheTokens)
	require.NotNil(t, resp.ThinkingTokens)
	assert.Equal(t, int32(30), *resp.ThinkingTokens)
	require.Len(t, resp.Parts, 2)
	assert.Equal(t, "Checking tool.", resp.Parts[0].GetThinking())
	assert.Equal(t, "probe_echo", resp.Parts[1].GetToolCall().GetName())
	assert.JSONEq(t, `{"msg":"hi"}`, resp.Parts[1].GetToolCall().GetArgumentsJson())
	require.NoError(t, models.ValidateHostedEgress(constants.InferenceProviderXAI, chatModel, wantDigest, resp.ToProtoInferenceResult()))

	// Verify xAI thinkingControl rejection paths.
	_, _, err = backend.thinkingControl(chatModel, &operatorv1.InferenceThinkingControl{
		Mode:            &operatorv1.InferenceThinkingControl_Enabled{Enabled: false},
		IncludeThoughts: true,
	})
	require.ErrorIs(t, err, constants.ErrInferenceGenerationOptionsInvalid)

	_, _, err = backend.thinkingControl(chatModel, &operatorv1.InferenceThinkingControl{
		Mode: &operatorv1.InferenceThinkingControl_Level{Level: "high"},
	})
	require.ErrorIs(t, err, constants.ErrInferenceCapabilityUnsupported)
}
