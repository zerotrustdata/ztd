// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build llamaengine

package llama

import (
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/engine"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestReasoningBudget_ExactCapAndChannelClosure(t *testing.T) {
	const (
		tokTurnStart    int32 = 1
		tokModel        int32 = 2
		tokNewline      int32 = 3
		tokChannelStart int32 = 10
		tokThought      int32 = 11
		tokChannelEnd   int32 = 12
		tokMsgA         int32 = 20
		tokMsgB         int32 = 21
		tokThink1       int32 = 101
		tokThink2       int32 = 102
		tokThink3       int32 = 103
		tokThink4       int32 = 104
		tokToolCall     int32 = 201
		tokToolArg      int32 = 202
	)

	startSeq := []int32{tokChannelStart, tokThought}
	endSeq := []int32{tokChannelEnd}
	// Generation prompt ends with `<|turn>model\n<|channel>thought\n` (1 trailing newline after start tag).
	prefillOpen := []int32{tokTurnStart, tokModel, tokNewline, tokChannelStart, tokThought, tokNewline}
	// Generation prompt with thinking closed: `<|turn>model\n<|channel>thought\n<channel|>`.
	prefillClosed := []int32{tokTurnStart, tokModel, tokNewline, tokChannelStart, tokThought, tokNewline, tokChannelEnd}

	t.Run("caps generated reasoning at budget and forces clean closure before tool call", func(t *testing.T) {
		genSeq := []int32{tokThink1, tokThink2, tokThink3, tokToolCall, tokToolArg}
		res, err := simulateReasoningBudget(startSeq, endSeq, nil, prefillOpen, genSeq, 3)
		require.NoError(t, err)
		assert.True(t, res.Forced)
		assert.Equal(t, 3, res.ReasoningTokensEmitted)
		assert.Equal(t, "done", res.FinalState)
		assert.Equal(t, []int32{tokThink1, tokThink2, tokThink3, tokChannelEnd, tokToolCall, tokToolArg}, res.EmittedTokens)
	})

	t.Run("budget zero with trailing prefill newline forces immediate closure on token zero", func(t *testing.T) {
		genSeq := []int32{tokToolCall, tokToolArg}
		res, err := simulateReasoningBudget(startSeq, endSeq, nil, prefillOpen, genSeq, 0)
		require.NoError(t, err)
		assert.True(t, res.Forced)
		assert.Equal(t, 0, res.ReasoningTokensEmitted)
		assert.Equal(t, "done", res.FinalState)
		assert.Equal(t, []int32{tokChannelEnd, tokToolCall, tokToolArg}, res.EmittedTokens)
	})

	t.Run("prepends reasoning budget message before forced close tag", func(t *testing.T) {
		genSeq := []int32{tokThink1, tokThink2, tokToolCall}
		res, err := simulateReasoningBudget(startSeq, endSeq, []int32{tokMsgA, tokMsgB}, prefillOpen, genSeq, 2)
		require.NoError(t, err)
		assert.True(t, res.Forced)
		assert.Equal(t, 2, res.ReasoningTokensEmitted)
		assert.Equal(t, "done", res.FinalState)
		assert.Equal(t, []int32{tokThink1, tokThink2, tokMsgA, tokMsgB, tokChannelEnd, tokToolCall}, res.EmittedTokens)
	})

	t.Run("natural close before budget leaves stream untouched", func(t *testing.T) {
		genSeq := []int32{tokThink1, tokChannelEnd, tokToolCall, tokToolArg}
		res, err := simulateReasoningBudget(startSeq, endSeq, nil, prefillOpen, genSeq, 8)
		require.NoError(t, err)
		assert.False(t, res.Forced)
		assert.Equal(t, "done", res.FinalState)
		assert.Equal(t, genSeq, res.EmittedTokens)
	})

	t.Run("unlimited negative budget never forces closure", func(t *testing.T) {
		genSeq := []int32{tokThink1, tokThink2, tokThink3, tokThink4}
		res, err := simulateReasoningBudget(startSeq, endSeq, nil, prefillOpen, genSeq, -1)
		require.NoError(t, err)
		assert.False(t, res.Forced)
		assert.Equal(t, "counting", res.FinalState)
		assert.Equal(t, genSeq, res.EmittedTokens)
	})

	t.Run("already closed prefill thought block is unaffected", func(t *testing.T) {
		genSeq := []int32{tokToolCall, tokToolArg}
		res, err := simulateReasoningBudget(startSeq, endSeq, nil, prefillClosed, genSeq, 0)
		require.NoError(t, err)
		assert.False(t, res.Forced)
		assert.Equal(t, "done", res.FinalState)
		assert.Equal(t, genSeq, res.EmittedTokens)
	})

	t.Run("model-emitted start tag without prefill opening enforces exact budget", func(t *testing.T) {
		prefillPlain := []int32{tokTurnStart, tokModel, tokNewline}
		genSeq := []int32{tokChannelStart, tokThought, tokThink1, tokThink2, tokToolCall}
		res, err := simulateReasoningBudget(startSeq, endSeq, nil, prefillPlain, genSeq, 2)
		require.NoError(t, err)
		assert.True(t, res.Forced)
		assert.Equal(t, 2, res.ReasoningTokensEmitted)
		assert.Equal(t, "done", res.FinalState)
		assert.Equal(t, []int32{tokChannelStart, tokThought, tokThink1, tokThink2, tokChannelEnd, tokToolCall}, res.EmittedTokens)
	})
}

func TestReasoningBudget_ChatTemplatesPreserveToolCallsAfterForcedClose(t *testing.T) {
	// Verify that chat_session extracts exact thinking_start_tag / thinking_end_tags
	// across K2-Horizon, Granite/Qwen3/Nemotron, and Olmo 3 templates, and that a
	// forced reasoning close immediately followed by a tool call parses cleanly with
	// zero tool-call corruption.
	t.Run("nemotron_granite_think_tags_and_tool_call", func(t *testing.T) {
		fullCaps := vocabCapImStart | vocabCapImEnd |
			vocabCapThink | vocabCapThinkEnd |
			vocabCapToolCall | vocabCapToolCallEnd |
			vocabCapToolResp | vocabCapToolRespEnd
		tmpl := resolveChatTemplate("nemotron_h", "", "", fullCaps)
		require.NotEmpty(t, tmpl)

		sample, err := parseChatTemplateSample(
			tmpl,
			probeMessagesJSON,
			probeToolsJSON,
			"Partial reasoning cut off at budget</think>\n<tool_call>\n<function=probe_echo>\n<parameter=message>\ncapability-probe-tool\n</parameter>\n</function>\n</tool_call>",
		)
		require.NoError(t, err)
		assert.Equal(t, "<think>", sample.ThinkingStartTag)
		assert.Contains(t, sample.ThinkingEndTags, "</think>")
		assert.Equal(t, "Partial reasoning cut off at budget", sample.Message.ReasoningContent)
		require.Len(t, sample.Message.ToolCalls, 1)
		assert.Equal(t, "probe_echo", sample.Message.ToolCalls[0].Function.Name)
		var args map[string]string
		require.NoError(t, json.Unmarshal([]byte(sample.Message.ToolCalls[0].Function.Arguments), &args))
		assert.Equal(t, map[string]string{"message": "capability-probe-tool"}, args)
	})

	t.Run("gemma4_think_tags_and_tool_call", func(t *testing.T) {
		const gemma4Tmpl = `{%- if tools is defined and tools -%}<|turn>system
{% for t in tools %}{{ t }}{% endfor %}<turn|>
{%- endif -%}{%- for message in messages -%}
{%- if message.role == "user" -%}<|turn>user
{{ message.content }}<turn|>
{%- elif message.role == "assistant" -%}<|turn>model
<|channel>thought
{{ message.reasoning_content | default('', true) }}<channel|>{{ message.content | default('', true) }}{%- if message.tool_calls is defined and message.tool_calls -%}{%- for tc in message.tool_calls -%}{{- '<|tool_call>call:' ~ tc.function.name ~ '{}' ~ '<tool_call|>' -}}{%- endfor -%}{%- endif -%}<turn|>
{%- endif -%}
{%- endfor -%}{%- if add_generation_prompt -%}<|turn>model
{%- if enable_thinking is defined and not enable_thinking -%}<|channel>thought
<channel|>{%- else -%}<|channel>thought
{%- endif -%}{%- endif -%}`

		sample, err := parseChatTemplateSample(
			gemma4Tmpl,
			probeMessagesJSON,
			probeToolsJSON,
			"Budget cut thought<channel|><|tool_call>call:probe_echo{message:<|\"|>capability-probe-tool<|\"|>}<tool_call|>",
		)
		require.NoError(t, err)
		assert.Equal(t, "<|channel>thought", sample.ThinkingStartTag)
		require.NotEmpty(t, sample.ThinkingEndTags)
		assert.Equal(t, "<channel|>", sample.ThinkingEndTags[0])
		assert.Equal(t, "Budget cut thought", sample.Message.ReasoningContent)
		require.Len(t, sample.Message.ToolCalls, 1)
		assert.Equal(t, "probe_echo", sample.Message.ToolCalls[0].Function.Name)
		var args map[string]string
		require.NoError(t, json.Unmarshal([]byte(sample.Message.ToolCalls[0].Function.Arguments), &args))
		assert.Equal(t, map[string]string{"message": "capability-probe-tool"}, args)
	})

	t.Run("k2_horizon_think_tags_and_tool_call", func(t *testing.T) {
		const k2Tmpl = `{%- if tools is defined and tools -%}<|ifm|im_start|>system
{% for t in tools %}{{ t }}{% endfor %}<|ifm|im_end|>
{%- endif -%}{%- for message in messages -%}
{%- if message.role == "system" -%}<|ifm|im_start|>system
{{ message.content }}<|ifm|im_end|>
{%- elif message.role == "user" -%}<|ifm|im_start|>user
{{ message.content }}<|ifm|im_end|>
{%- elif message.role == "assistant" -%}<|ifm|im_start|>assistant
<ifm|think>
{{ message.reasoning_content }}
</ifm|think>{{ message.content | default('', true) }}{%- if message.tool_calls is defined and message.tool_calls -%}<ifm|tool_calls>{%- for tc in message.tool_calls -%}<ifm|tool_call>{{ tc.function.name }}
</ifm|tool_call>{%- endfor -%}</ifm|tool_calls>{%- endif -%}<|ifm|im_end|>
{%- endif -%}
{%- endfor -%}{%- if add_generation_prompt -%}<|ifm|im_start|>assistant
{% if enable_thinking is defined and not enable_thinking %}<ifm|think></ifm|think>{% else %}<ifm|think>
{% endif %}{%- endif -%}`

		sample, err := parseChatTemplateSample(
			k2Tmpl,
			probeMessagesJSON,
			probeToolsJSON,
			"Truncated thought</ifm|think><ifm|tool_calls><ifm|tool_call>probe_echo\n<ifm|arg_key>message</ifm|arg_key><ifm|arg_value>capability-probe-tool</ifm|arg_value></ifm|tool_call></ifm|tool_calls>",
		)
		require.NoError(t, err)
		assert.Equal(t, "<ifm|think>", sample.ThinkingStartTag)
		require.NotEmpty(t, sample.ThinkingEndTags)
		assert.Equal(t, "</ifm|think>", sample.ThinkingEndTags[0])
		assert.Equal(t, "Truncated thought", sample.Message.ReasoningContent)
		require.Len(t, sample.Message.ToolCalls, 1)
		assert.Equal(t, "probe_echo", sample.Message.ToolCalls[0].Function.Name)
		var args map[string]string
		require.NoError(t, json.Unmarshal([]byte(sample.Message.ToolCalls[0].Function.Arguments), &args))
		assert.Equal(t, map[string]string{"message": "capability-probe-tool"}, args)
	})

	t.Run("olmo3_custom_session_exposes_think_tags", func(t *testing.T) {
		const olmoStub = `{%- if tools is defined -%}<functions>{% for t in tools %}{{ t }}{% endfor %}</functions>{%- endif -%}<function_calls></function_calls><think></think>{% for m in messages %}<|im_start|>{{ m.role }}
{{ m.content }}<|im_end|>
{% endfor %}{% if add_generation_prompt %}<|im_start|>assistant
{% endif %}`
		tmpl := resolveChatTemplate("olmo2", olmoStub, "", 0)
		require.NotEmpty(t, tmpl)

		sample, err := parseChatTemplateSample(
			tmpl,
			probeMessagesJSON,
			probeToolsJSON,
			"<think>Budget cut here</think>\n<function_calls>probe_echo(message=\"capability-probe-tool\")</function_calls>",
		)
		require.NoError(t, err)
		assert.Equal(t, "<think>", sample.ThinkingStartTag)
		assert.Equal(t, []string{"</think>"}, sample.ThinkingEndTags)
		assert.Equal(t, "Budget cut here", sample.Message.ReasoningContent)
		require.Len(t, sample.Message.ToolCalls, 1)
		assert.Equal(t, "probe_echo", sample.Message.ToolCalls[0].Function.Name)
	})
}

func TestMakeGenParams_RejectsInt32Overflow(t *testing.T) {
	if math.MaxInt <= math.MaxInt32 {
		t.Skip("int is 32-bit on this platform")
	}
	over := int(math.MaxInt32) + 1
	tooLowBudget := -2
	negTopK := -1

	t.Run("max_tokens exceeds int32", func(t *testing.T) {
		_, freeAll, err := makeGenParams(engine.GenParams{MaxTokens: over})
		defer freeAll()
		require.ErrorIs(t, err, constants.ErrEngineRequestInvalid)
	})
	t.Run("reasoning_budget_tokens exceeds int32", func(t *testing.T) {
		_, freeAll, err := makeGenParams(engine.GenParams{ReasoningBudgetTokens: &over})
		defer freeAll()
		require.ErrorIs(t, err, constants.ErrEngineRequestInvalid)
	})
	t.Run("reasoning_budget_tokens below -1", func(t *testing.T) {
		_, freeAll, err := makeGenParams(engine.GenParams{ReasoningBudgetTokens: &tooLowBudget})
		defer freeAll()
		require.ErrorIs(t, err, constants.ErrEngineRequestInvalid)
	})
	t.Run("top_k exceeds int32", func(t *testing.T) {
		_, freeAll, err := makeGenParams(engine.GenParams{TopK: &over})
		defer freeAll()
		require.ErrorIs(t, err, constants.ErrEngineRequestInvalid)
	})
	t.Run("top_k negative", func(t *testing.T) {
		_, freeAll, err := makeGenParams(engine.GenParams{TopK: &negTopK})
		defer freeAll()
		require.ErrorIs(t, err, constants.ErrEngineRequestInvalid)
	})
}

func TestModelSupportsDecision_ReturnsCachedValueWithoutChannelSend(t *testing.T) {
	m := &Model{supportsDecision: true}
	assert.True(t, m.SupportsDecision())

	m2 := &Model{supportsDecision: false}
	assert.False(t, m2.SupportsDecision())
}

// TestLlamaReasoningBudget_LiveCPU verifies end-to-end C++ decode-time
// reasoning token capping against a real thinking-capable GGUF model on CPU
// when ZTD_TEST_CPU_GGUF points to a GGUF file.
func TestLlamaReasoningBudget_LiveCPU(t *testing.T) {
	modelPath := strings.TrimSpace(os.Getenv(string(constants.EnvVar.TestCPUGGUF)))
	if modelPath == "" {
		t.Skipf("set %s=/path/to/model.gguf to run live CPU reasoning budget verification", constants.EnvVar.TestCPUGGUF)
	}

	m, err := Load(Params{
		Path:      modelPath,
		Name:      "cpu-reasoning-budget",
		Device:    "none",
		NCtx:      2048,
		NBatch:    512,
		GPULayers: 0,
		Slots:     1,
	})
	require.NoError(t, err)
	defer m.Close()

	msgs, err := json.Marshal([]map[string]string{
		{"role": "user", "content": "Think step by step about 17 * 23 and then answer with the number."},
	})
	require.NoError(t, err)

	ctx := testutil.Context(t)
	temp := float32(0.0)
	enableThinking := true
	budget := 8
	stm, err := m.Start(ctx, engine.GenParams{
		Messages:              msgs,
		MaxTokens:             64,
		Temperature:           &temp,
		EnableThinking:        &enableThinking,
		ReasoningBudgetTokens: &budget,
		JumpForward:           true,
	})
	require.NoError(t, err)
	defer stm.Close()

	for {
		_, done, stepErr := stm.Step(ctx)
		require.NoError(t, stepErr)
		if done {
			break
		}
	}
	msg, err := stm.Message(true)
	require.NoError(t, err)
	stats := stm.Stats()
	t.Logf("reasoning_budget_forced=%v completion_tokens=%d reasoning=%q content=%q",
		stats.ReasoningBudgetForced, stats.CompletionTokens, msg.ReasoningContent, derefStr(msg.Content))
	assert.NotEmpty(t, strings.TrimSpace(derefStr(msg.Content)), "forced reasoning close must still yield visible answer content")
}
