// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package inference

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/testutil"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func newUnitLlamaCppBackend(t *testing.T) *LlamaCppBackend {
	t.Helper()
	// The model root is never read by the request mapping and stream decoding under test.
	backend, err := NewLlamaCppBackend("http://127.0.0.1:1", "unread-model-root", LlamaCppBackendOptions{}, testutil.NewTestLogger())
	require.NoError(t, err)
	return backend
}

func TestNewLlamaCppBackend_RequiresEndpointModelRootAndLogger(t *testing.T) {
	_, err := NewLlamaCppBackend("not-a-url", "/models", LlamaCppBackendOptions{}, testutil.NewTestLogger())
	require.ErrorIs(t, err, constants.ErrInferenceEndpointInvalid)
	_, err = NewLlamaCppBackend("http://127.0.0.1:8080", "", LlamaCppBackendOptions{}, testutil.NewTestLogger())
	require.ErrorIs(t, err, constants.ErrInferenceLlamaCppModelRootRequired)
	_, err = NewLlamaCppBackend("http://127.0.0.1:8080", "/models", LlamaCppBackendOptions{}, nil)
	require.ErrorIs(t, err, constants.ErrMissingRequiredField, "stream delivery failures require a logger")
}

func TestLlamaCppUnloadAfterRequest(t *testing.T) {
	for keepAlive, want := range map[string]bool{"": false, "-1": false, "0": true} {
		unload, err := llamaCppUnloadAfterRequest(keepAlive)
		require.NoError(t, err, keepAlive)
		assert.Equal(t, want, unload, keepAlive)
	}
	for _, keepAlive := range []string{"5m", "30", "-2"} {
		_, err := llamaCppUnloadAfterRequest(keepAlive)
		require.ErrorIs(t, err, constants.ErrInferenceCapabilityUnsupported, keepAlive)
	}
}

func TestLlamaCppChatRequestFor_MapsGenerationOptions(t *testing.T) {
	topK := int32(40)
	seed := int32(7)
	parallel := false
	req := models.GenerateRequest{
		Model:             "qwen3-8b",
		Messages:          textInferenceMessages("hello"),
		Temperature:       0.2,
		TopK:              &topK,
		Seed:              &seed,
		StopSequences:     []string{"</s>"},
		ParallelToolCalls: &parallel,
		Thinking:          &operatorv1.InferenceThinkingControl{Mode: &operatorv1.InferenceThinkingControl_Enabled{Enabled: false}},
		ResponseFormat: &operatorv1.InferenceResponseFormat{
			MediaType:  inferenceJSONMediaType,
			JsonSchema: `{"type":"object"}`,
		},
	}

	chatReq, err := llamaCppChatRequestFor(req)
	require.NoError(t, err)
	body, err := json.Marshal(chatReq)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"model":"qwen3-8b",
		"messages":[{"role":"user","content":"hello"}],
		"parallel_tool_calls":false,
		"stream":true,
		"stream_options":{"include_usage":true},
		"temperature":0.2,
		"top_k":40,
		"seed":7,
		"stop":["</s>"],
		"response_format":{"type":"json_schema","json_schema":{"schema":{"type":"object"}}},
		"chat_template_kwargs":{"enable_thinking":false},
		"timings_per_token":true
	}`, string(body))
}

func TestLlamaCppChatRequestFor_PreservesZeroTemperature(t *testing.T) {
	request, err := llamaCppChatRequestFor(models.GenerateRequest{Model: "m", Messages: textInferenceMessages("hi"), Temperature: 0})
	require.NoError(t, err)
	body, err := json.Marshal(request)
	require.NoError(t, err)
	assert.Contains(t, string(body), `"temperature":0`, "zero must reach the provider instead of selecting its default sampling temperature")
}

func TestLlamaCppChatRequestFor_RejectsUnsupportedOptions(t *testing.T) {
	base := models.GenerateRequest{Model: "m", Messages: textInferenceMessages("hi")}

	level := base
	level.Thinking = &operatorv1.InferenceThinkingControl{Mode: &operatorv1.InferenceThinkingControl_Level{Level: "high"}}
	_, err := llamaCppChatRequestFor(level)
	require.ErrorIs(t, err, constants.ErrInferenceCapabilityUnsupported)

	format := base
	format.ResponseFormat = &operatorv1.InferenceResponseFormat{MediaType: "text/plain"}
	_, err = llamaCppChatRequestFor(format)
	require.ErrorIs(t, err, constants.ErrInferenceCapabilityUnsupported)

	empty := base
	empty.Messages = nil
	_, err = llamaCppChatRequestFor(empty)
	require.NoError(t, err, "an empty conversation is the provider's to reject")
}

func TestLlamaCppMessages_EncodeToolTurnsInOpenAIShape(t *testing.T) {
	messages := llamaCppMessages([]ollamaChatMessage{
		{Role: "assistant", ToolCalls: []ollamaToolCall{{ID: "call-1", Function: ollamaToolFunction{Name: "lookup", Arguments: json.RawMessage(`{"q":"x"}`)}}}},
		{Role: "tool", Content: "result", ToolName: "lookup", ToolCallID: "call-1"},
	})
	body, err := json.Marshal(messages)
	require.NoError(t, err)
	assert.JSONEq(t, `[
		{"role":"assistant","content":"","tool_calls":[{"id":"call-1","type":"function","function":{"name":"lookup","arguments":"{\"q\":\"x\"}"}}]},
		{"role":"tool","content":"result","tool_call_id":"call-1","name":"lookup"}
	]`, string(body))
}

func TestLlamaCppGenerateStatusError_Classifies(t *testing.T) {
	backend := newUnitLlamaCppBackend(t)
	cases := []struct {
		status int
		body   string
		want   error
	}{
		{http.StatusRequestTimeout, ``, constants.ErrInferenceBackendTimeout},
		{http.StatusBadRequest, `{"error":{"type":"exceed_context_size_error","message":"too long"}}`, constants.ErrInferenceContextOverflow},
		{http.StatusNotFound, `{}`, constants.ErrInferenceModelNotFound},
		{http.StatusBadRequest, `{"error":{"message":"model not found"}}`, constants.ErrInferenceModelNotFound},
		{http.StatusBadRequest, `{"error":{"message":"tools param requires --jinja flag"}}`, constants.ErrInferenceToolsUnsupported},
		{http.StatusInternalServerError, `oops`, constants.ErrInferenceGenerateFailed},
	}
	for _, tc := range cases {
		err := backend.generateStatusError(tc.status, []byte(tc.body), "m")
		require.ErrorIs(t, err, tc.want, "%d %s", tc.status, tc.body)
	}
}

func TestLlamaCppGenerateStatusError_DoesNotLogProviderContent(t *testing.T) {
	backend := newUnitLlamaCppBackend(t)
	logger, sink := testutil.NewBufferLogger(t)
	backend.logger = logger
	err := backend.generateStatusError(http.StatusInternalServerError, []byte(`{"error":{"message":"PRIVATE-PROMPT-MARKER"}}`), "m")
	require.ErrorIs(t, err, constants.ErrInferenceGenerateFailed)
	assert.Contains(t, sink.String(), "llama.cpp generation failed")
	assert.NotContains(t, sink.String(), "PRIVATE-PROMPT-MARKER", "provider error text can echo prompt material")
}

func llamaCppSSE(events ...string) string {
	var out strings.Builder
	for _, event := range events {
		out.WriteString("data: " + event + "\n\n")
	}
	return out.String()
}

func decodeLlamaCppTestStream(t *testing.T, body string, allowParallel bool) (llamaCppStreamResult, []*operatorv1.InferenceResponsePart, *int64, error) {
	t.Helper()
	backend := newUnitLlamaCppBackend(t)
	arrival := func(offset int64) *int64 { return &offset }
	return backend.decodeChatStream(t.Context(), strings.NewReader(body), arrival, "m", allowParallel, "attempt", nil)
}

func TestLlamaCppDecodeChatStream_AssemblesTextThinkingAndToolCalls(t *testing.T) {
	body := llamaCppSSE(
		`{"model":"m","choices":[{"index":0,"delta":{"reasoning_content":"think"}}]}`,
		`{"model":"m","choices":[{"index":0,"delta":{"content":"hi"}}]}`,
		`{"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"lookup","arguments":"{\"q\":"}}]}}]}`,
		`{"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"x\"}"}}]}}]}`,
		`{"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		`{"model":"m","choices":[],"usage":{"prompt_tokens":5,"completion_tokens":3,"prompt_tokens_details":{"cached_tokens":2}},"timings":{"prompt_ms":1.5,"predicted_ms":2}}`,
		`[DONE]`,
	)

	result, parts, ttft, err := decodeLlamaCppTestStream(t, body, false)
	require.NoError(t, err)
	assert.Equal(t, "tool_calls", result.finishReason)
	require.NotNil(t, ttft)
	require.Len(t, parts, 3)
	assert.Equal(t, "think", parts[0].GetThinking())
	assert.Equal(t, "hi", parts[1].GetText())
	call := parts[2].GetToolCall()
	require.NotNil(t, call)
	assert.Equal(t, "c1", call.GetCallId())
	assert.Equal(t, "lookup", call.GetName())
	assert.JSONEq(t, `{"q":"x"}`, call.GetArgumentsJson())

	usage, err := llamaCppUsageCounts(result)
	require.NoError(t, err)
	assert.True(t, usage.reported)
	assert.Equal(t, int32(5), usage.prompt)
	assert.Equal(t, int32(3), usage.completion)
	require.NotNil(t, usage.cache)
	assert.Equal(t, int32(2), *usage.cache)
	assert.Nil(t, usage.thinking, "reasoning without per-token counts is unmeasured")
	promptNS, generationNS, err := llamaCppDurations(result.timings)
	require.NoError(t, err)
	assert.Equal(t, int64(1_500_000), *promptNS)
	assert.Equal(t, int64(2_000_000), *generationNS)
}

func TestLlamaCppDecodeChatStream_FailsClosed(t *testing.T) {
	text := `{"model":"m","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":"stop"}]}`
	call := func(index int) string {
		return `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":` + jsonInt(int32(index)) + `,"id":"c","function":{"name":"f","arguments":"{}"}}]}}]}`
	}
	cases := map[string]struct {
		body          string
		allowParallel bool
		want          error
	}{
		"missing done":          {body: llamaCppSSE(text), want: constants.ErrInferenceProviderResponseInvalid},
		"missing finish reason": {body: llamaCppSSE(`{"choices":[{"index":0,"delta":{"content":"hi"}}]}`, `[DONE]`), want: constants.ErrInferenceProviderResponseInvalid},
		"event after done":      {body: llamaCppSSE(text, `[DONE]`, text), want: constants.ErrInferenceProviderResponseInvalid},
		"served model differs":  {body: llamaCppSSE(strings.Replace(text, `"model":"m"`, `"model":"other"`, 1), `[DONE]`), want: constants.ErrInferenceProviderResponseInvalid},
		"second choice":         {body: llamaCppSSE(`{"choices":[{"index":1,"delta":{"content":"x"}}]}`, `[DONE]`), want: constants.ErrInferenceProviderResponseInvalid},
		"malformed chunk":       {body: llamaCppSSE(`{`), want: constants.ErrInferenceProviderResponseInvalid},
		"unknown field":         {body: "event: ping\n\n", want: constants.ErrInferenceProviderResponseInvalid},
		"parallel tool calls":   {body: llamaCppSSE(call(0), call(1), `{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`, `[DONE]`), want: constants.ErrInferenceProviderResponseInvalid},
		"invalid tool args":     {body: llamaCppSSE(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"name":"f","arguments":"{"}}]},"finish_reason":"tool_calls"}]}`, `[DONE]`), allowParallel: true, want: constants.ErrInferenceProviderResponseInvalid},
		"stream overflow":       {body: llamaCppSSE(`{"error":{"code":400,"type":"exceed_context_size_error","message":"x"}}`), want: constants.ErrInferenceContextOverflow},
		// An error event inside an accepted stream is the provider ending its
		// response, as llama-server does when its own tool-call parser rejects
		// the model's output (INV-EVAL-CAMP-34).
		"stream error event":     {body: "error: {\"code\":500,\"type\":\"server_error\",\"message\":\"x\"}\n\n", want: constants.ErrInferenceProviderStreamError},
		"parser rejected output": {body: llamaCppSSE(`{"choices":[{"index":0,"delta":{"role":"assistant","content":null}}]}`, `{"error":{"code":500,"type":"server_error","message":"The model produced output that does not match the expected peg-native format"}}`), want: constants.ErrInferenceProviderStreamError},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, _, err := decodeLlamaCppTestStream(t, tc.body, tc.allowParallel)
			require.ErrorIs(t, err, tc.want)
		})
	}

	_, parts, _, err := decodeLlamaCppTestStream(t, llamaCppSSE(call(0), call(1), `{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`, `[DONE]`), true)
	require.NoError(t, err, "parallel tool calls are accepted when allowed")
	assert.Len(t, parts, 2)
}

// TestLlamaCppDecodeChatStream_MeasuresThinkingTokens replays llama-server's
// timings_per_token shape: the last chunk each token produces carries the
// running predicted_n, a token that produces no text sends no chunk, and the
// final usage chunk carries the total.
func TestLlamaCppDecodeChatStream_MeasuresThinkingTokens(t *testing.T) {
	chunk := func(delta string, predicted int) string {
		event := `{"model":"m","choices":[{"index":0,"delta":` + delta + `}]`
		if predicted >= 0 {
			event += `,"timings":{"predicted_n":` + jsonInt(int32(predicted)) + `}`
		}
		return event + `}`
	}
	reasoning := func(text string, predicted int) string {
		return chunk(`{"reasoning_content":"`+text+`"}`, predicted)
	}
	content := func(text string, predicted int) string {
		return chunk(`{"content":"`+text+`"}`, predicted)
	}
	finish := func(predicted int) []string {
		return []string{
			`{"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			`{"model":"m","choices":[],"usage":{"prompt_tokens":4,"completion_tokens":` + jsonInt(int32(predicted)) + `},"timings":{"predicted_n":` + jsonInt(int32(predicted)) + `}}`,
			`[DONE]`,
		}
	}
	stream := func(events []string, total int) string {
		return llamaCppSSE(append(events, finish(total)...)...)
	}
	count := func(value int32) *int32 { return &value }
	cases := map[string]struct {
		body string
		want *int32
	}{
		"reasoning then answer": {
			// The opening delimiter sends only the role delta; a skipped token
			// and the closing delimiter fold into the next report; the
			// end-of-generation token follows the last output.
			body: stream([]string{
				chunk(`{"role":"assistant","content":null}`, 1),
				reasoning("Let", 2),
				reasoning(" me", 3),
				reasoning(" think", 5),
				content("Hi", 7),
				content(" there", 8),
			}, 9),
			want: count(5),
		},
		"token with reasoning and answer counts as answer": {
			body: stream([]string{
				reasoning("plan", 1),
				reasoning(" done", -1),
				content("ok", 2),
			}, 2),
			want: count(1),
		},
		"no reasoning": {
			body: stream([]string{content("ok", 1)}, 2),
			want: count(0),
		},
		"no reasoning without per-token counts": {
			body: stream([]string{content("ok", -1)}, 1),
			want: count(0),
		},
		"reasoning without per-token counts": {
			body: stream([]string{reasoning("plan", -1), content("ok", -1)}, 2),
		},
		"reasoning after the last count": {
			body: llamaCppSSE(reasoning("plan", 1), reasoning(" more", -1), `{"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"length"}]}`, `[DONE]`),
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			result, _, _, err := decodeLlamaCppTestStream(t, tc.body, false)
			require.NoError(t, err)
			if tc.want == nil {
				assert.Nil(t, result.thinkingTokens)
				return
			}
			require.NotNil(t, result.thinkingTokens)
			assert.Equal(t, *tc.want, *result.thinkingTokens)
		})
	}

	_, _, _, err := decodeLlamaCppTestStream(t, stream([]string{reasoning("a", 3), reasoning("b", 2)}, 3), false)
	require.ErrorIs(t, err, constants.ErrInferenceProviderResponseInvalid, "a decreasing running count fails closed")
}

func TestLlamaCppUsageCounts_ValidatesReportedUsage(t *testing.T) {
	cacheN := int32(4)
	thinking := int32(1)
	usage, err := llamaCppUsageCounts(llamaCppStreamResult{timings: &llamaCppTimings{CacheN: &cacheN}, thinkingTokens: &thinking})
	require.NoError(t, err)
	assert.False(t, usage.reported)
	assert.Nil(t, usage.cache)
	assert.Nil(t, usage.thinking, "thinking tokens travel only with reported usage")

	prompt, completion := int32(5), int32(1)
	reported := &llamaCppUsage{PromptTokens: &prompt, CompletionTokens: &completion}
	usage, err = llamaCppUsageCounts(llamaCppStreamResult{usage: reported, timings: &llamaCppTimings{CacheN: &cacheN}, thinkingTokens: &thinking})
	require.NoError(t, err)
	assert.True(t, usage.reported)
	require.NotNil(t, usage.cache)
	assert.Equal(t, int32(4), *usage.cache, "timings cache_n is the fallback cache count")
	require.NotNil(t, usage.thinking)
	assert.Equal(t, int32(1), *usage.thinking)

	negative := int32(-1)
	excessCache := int32(6)
	for _, usage := range []*llamaCppUsage{
		{PromptTokens: &prompt},
		{PromptTokens: &negative, CompletionTokens: &completion},
		{PromptTokens: &prompt, CompletionTokens: &completion, PromptTokensDetails: &llamaCppPromptTokenDetails{CachedTokens: &excessCache}},
	} {
		_, err = llamaCppUsageCounts(llamaCppStreamResult{usage: usage})
		require.ErrorIs(t, err, constants.ErrInferenceProviderResponseInvalid)
	}
	_, err = llamaCppUsageCounts(llamaCppStreamResult{usage: reported, timings: &llamaCppTimings{CacheN: &excessCache}})
	require.ErrorIs(t, err, constants.ErrInferenceProviderResponseInvalid, "cached tokens cannot exceed prompt tokens")
	excess := int32(2)
	_, err = llamaCppUsageCounts(llamaCppStreamResult{usage: reported, thinkingTokens: &excess})
	require.ErrorIs(t, err, constants.ErrInferenceProviderResponseInvalid, "thinking tokens cannot exceed completion tokens")
	negativeMS := -1.0
	_, _, err = llamaCppDurations(&llamaCppTimings{PromptMS: &negativeMS})
	require.ErrorIs(t, err, constants.ErrInferenceProviderResponseInvalid)
}

func TestFormatParameterCount(t *testing.T) {
	assert.Empty(t, formatParameterCount(0))
	assert.Equal(t, "950", formatParameterCount(950))
	assert.Equal(t, "1.5K", formatParameterCount(1_500))
	assert.Equal(t, "596.0M", formatParameterCount(596_000_000))
	assert.Equal(t, "8.2B", formatParameterCount(8_190_000_000))
}

func jsonInt(value int32) string {
	body, _ := json.Marshal(value)
	return string(body)
}
