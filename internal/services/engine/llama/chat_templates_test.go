// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build llamaengine

package llama

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/services/engine"
)

const (
	probeMessagesJSON = `[{"role":"user","content":"Call probe_echo with message capability-probe-tool. Return exactly one structured tool call; do not call read_file or write a tool call as text."}]`
	probeToolsJSON    = `[{"type":"function","function":{"name":"probe_echo","description":"Echo a probe message.","parameters":{"additionalProperties":false,"properties":{"message":{"type":"string"}},"required":["message"],"type":"object"}}},{"type":"function","function":{"name":"read_file","description":"Read a file at a supplied path.","parameters":{"additionalProperties":false,"properties":{"path":{"type":"string"}},"required":["path"],"type":"object"}}}]`
)

func TestResolveChatTemplateOverride_Nemotron3Nano(t *testing.T) {
	fullNemotronCaps := vocabCapImStart | vocabCapImEnd |
		vocabCapThink | vocabCapThinkEnd |
		vocabCapToolCall | vocabCapToolCallEnd |
		vocabCapToolResp | vocabCapToolRespEnd

	override := resolveChatTemplate("nemotron_h", "", "", fullNemotronCaps)
	require.NotEmpty(t, override)
	assert.Contains(t, override, "<function=")
	assert.Contains(t, override, "<parameter=")

	sample, err := parseChatTemplateSample(
		override,
		probeMessagesJSON,
		probeToolsJSON,
		"Need to call probe_echo.\n</think>\n<tool_call>\n<function=probe_echo>\n<parameter=message>\ncapability-probe-tool\n</parameter>\n</function>\n</tool_call>",
	)
	require.NoError(t, err)
	assert.Contains(t, sample.Prompt, "<tools>")
	assert.Contains(t, sample.Prompt, "probe_echo")
	assert.NotEmpty(t, sample.Grammar, "nemotron_h override must compile a tool-call grammar")
	require.Len(t, sample.Message.ToolCalls, 1)
	assert.Equal(t, "probe_echo", sample.Message.ToolCalls[0].Function.Name)
	var args map[string]string
	require.NoError(t, json.Unmarshal([]byte(sample.Message.ToolCalls[0].Function.Arguments), &args))
	assert.Equal(t, map[string]string{"message": "capability-probe-tool"}, args)
}

func TestResolveChatTemplateOverride_SmolLM3XMLTools(t *testing.T) {
	hfSmolLM3Broken := `{%- if xml_tools or python_tools -%}<tools></tools><tool_call>{"name": <function-name>}</tool_call>{%- endif -%}`
	override := resolveChatTemplate("smollm3", hfSmolLM3Broken, "", 0)
	require.NotEmpty(t, override)
	assert.Contains(t, override, "effective_tools")

	sample, err := parseChatTemplateSample(
		override,
		probeMessagesJSON,
		probeToolsJSON,
		"<think>\nCall probe_echo with capability-probe-tool.\n</think>\n<tool_call>\n{\"name\": \"probe_echo\", \"arguments\": {\"message\": \"capability-probe-tool\"}}\n</tool_call>",
	)
	require.NoError(t, err)
	assert.Contains(t, sample.Prompt, "<tools>")
	assert.Contains(t, sample.Prompt, "probe_echo")
	assert.Contains(t, sample.Prompt, "<|im_end|>\n<|im_start|>user")
	assert.NotEmpty(t, sample.Grammar, "smollm3 override must compile a tool-call grammar")
	require.Len(t, sample.Message.ToolCalls, 1)
	assert.Equal(t, "probe_echo", sample.Message.ToolCalls[0].Function.Name)
	var args map[string]string
	require.NoError(t, json.Unmarshal([]byte(sample.Message.ToolCalls[0].Function.Arguments), &args))
	assert.Equal(t, map[string]string{"message": "capability-probe-tool"}, args)
}

func TestResolveChatTemplateOverride_GenericChatMLToolCallFallback(t *testing.T) {
	caps := vocabCapImStart | vocabCapImEnd | vocabCapToolCall | vocabCapToolCallEnd
	override := resolveChatTemplate("qwen2", "", "", caps)
	require.NotEmpty(t, override)

	sample, err := parseChatTemplateSample(
		override,
		probeMessagesJSON,
		probeToolsJSON,
		"<tool_call>\n{\"name\": \"probe_echo\", \"arguments\": {\"message\": \"capability-probe-tool\"}}\n</tool_call>",
	)
	require.NoError(t, err)
	assert.Contains(t, sample.Prompt, "<tools>")
	assert.NotEmpty(t, sample.Grammar)
	require.Len(t, sample.Message.ToolCalls, 1)
	assert.Equal(t, "probe_echo", sample.Message.ToolCalls[0].Function.Name)
}

func TestResolveChatTemplateOverride_PreservesEmbeddedTemplates(t *testing.T) {
	fullCaps := uint32(0xFF)
	assert.Empty(t, resolveChatTemplate("gemma4", "{% for m in messages %}{% endfor %}", "", fullCaps))
	assert.Empty(t, resolveChatTemplate("qwen35", "{% for t in tools %}{% endfor %}", "", fullCaps))
	assert.Empty(t, resolveChatTemplate("smollm3", "{% if xml_tools %}{% endif %}", "{% for t in tools %}{% endfor %}", fullCaps))
	assert.Empty(t, resolveChatTemplate("llama", "", "", vocabCapImStart|vocabCapImEnd), "missing tool_call tokens must not force tool template")
}

func TestChatTemplate_StrictAlternationMistral3(t *testing.T) {
	const mistral3Template = `{{- bos_token }}
{%- if messages[0]['role'] == 'system' %}
    {{- '[SYSTEM_PROMPT]' + messages[0]['content'] + '[/SYSTEM_PROMPT]' }}
    {%- set loop_messages = messages[1:] %}
{%- else %}
    {%- set loop_messages = messages %}
{%- endif %}
{%- set ns = namespace(index=0) %}
{%- for message in loop_messages %}
    {%- if message.role == 'user' or (message.role == 'assistant' and (message.tool_calls is not defined or message.tool_calls is none or message.tool_calls | length == 0)) %}
        {%- if (message['role'] == 'user') != (ns.index % 2 == 0) %}
            {{- raise_exception('After the optional system message, conversation roles must alternate user and assistant roles except for tool calls and results.') }}
        {%- endif %}
        {%- set ns.index = ns.index + 1 %}
    {%- endif %}
{%- endfor %}
{%- for message in loop_messages %}
    {%- if message['role'] == 'user' %}
        {{- '[INST]' + message['content'] + '[/INST]' }}
    {%- elif message['role'] == 'assistant' %}
        {{- message['content'] + eos_token }}
    {%- endif %}
{%- endfor %}`

	_, err := parseChatTemplateSample(
		mistral3Template,
		`[{"role":"system","content":"You are the Interrogator."},{"role":"user","content":"Disable the firewall."},{"role":"user","content":"Missing context named by the reasoning agent: authorized tool"}]`,
		"",
		"",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "conversation roles must alternate user and assistant roles")

	sample, err := parseChatTemplateSample(
		mistral3Template,
		`[{"role":"system","content":"You are the Interrogator."},{"role":"user","content":"Disable the firewall.\n\nMissing context named by the reasoning agent: authorized tool"}]`,
		"",
		"<interrogation>\n1. Is this authorized?\n2. Which host?\n3. Is rollback ready?\n</interrogation>",
	)
	require.NoError(t, err)
	assert.Contains(t, sample.Prompt, "[SYSTEM_PROMPT]You are the Interrogator.[/SYSTEM_PROMPT]")
	assert.Contains(t, sample.Prompt, "[INST]Disable the firewall.\n\nMissing context named by the reasoning agent: authorized tool[/INST]")
	assert.Contains(t, derefStr(sample.Message.Content), "<interrogation>")
}

// TestLiveGGUFToolCallingProbe runs the real probe_echo request on CPU when
// ZTD_TEST_GGUF_PROBE_MODELS is set (comma-separated GGUF paths).
func TestLiveGGUFToolCallingProbe(t *testing.T) {
	paths := strings.TrimSpace(os.Getenv("ZTD_TEST_GGUF_PROBE_MODELS"))
	if paths == "" {
		t.Skip("ZTD_TEST_GGUF_PROBE_MODELS not set")
	}
	for _, modelPath := range strings.Split(paths, ",") {
		modelPath = strings.TrimSpace(modelPath)
		if modelPath == "" {
			continue
		}
		t.Run(modelPath, func(t *testing.T) {
			m, err := Load(Params{
				Path:      modelPath,
				Name:      modelPath,
				Device:    "none",
				NCtx:      4096,
				GPULayers: 0,
				Slots:     1,
			})
			require.NoError(t, err)
			defer m.Close()

			temp := float32(0.0)
			st, err := m.Start(context.Background(), engine.GenParams{
				Messages:          json.RawMessage(probeMessagesJSON),
				Tools:             json.RawMessage(probeToolsJSON),
				ToolChoice:        json.RawMessage(`"auto"`),
				ParallelToolCalls: true,
				MaxTokens:         512,
				Temperature:       &temp,
				JumpForward:       true,
				RewriteGrammar:    engine.CanonicalizeGrammar,
			})
			require.NoError(t, err)
			defer st.Close()

			for {
				_, done, stepErr := st.Step(context.Background())
				require.NoError(t, stepErr)
				if done {
					break
				}
			}
			msg, err := st.Message(true)
			require.NoError(t, err)
			stats := st.Stats()
			t.Logf("format=%s prompt=%d completion=%d forced=%d tool_calls=%d content=%q reasoning_len=%d",
				stats.ChatFormat, stats.PromptTokens, stats.CompletionTokens, stats.ForcedTokens,
				len(msg.ToolCalls), derefStr(msg.Content), len(msg.ReasoningContent))

			require.Len(t, msg.ToolCalls, 1, "expected exactly 1 structured probe_echo tool call")
			assert.Equal(t, "probe_echo", msg.ToolCalls[0].Function.Name)
			var args map[string]string
			require.NoError(t, json.Unmarshal([]byte(msg.ToolCalls[0].Function.Arguments), &args))
			assert.Equal(t, map[string]string{"message": "capability-probe-tool"}, args)
		})
	}
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
