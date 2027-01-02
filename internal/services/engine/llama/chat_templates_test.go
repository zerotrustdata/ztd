// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build llamaengine

package llama

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/engine"
	"github.com/zerotrustdata/ztd/internal/testutil"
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

	// Engine-level normalization coalesces consecutive plain-text user/assistant
	// turns and multiple leading system messages for strict-alternation templates.
	normalized, err := parseChatTemplateSampleWithOptions(
		mistral3Template,
		`[{"role":"system","content":"Sys A."},{"role":"system","content":"Sys B."},{"role":"user","content":"First."},{"role":"user","content":"Second."},{"role":"assistant","content":"Ack 1."},{"role":"assistant","content":"Ack 2."},{"role":"user","content":"Go."}]`,
		"",
		"Done.",
		true,
		true,
		`"auto"`,
	)
	require.NoError(t, err)
	assert.Contains(t, normalized.Prompt, "[SYSTEM_PROMPT]Sys A.\n\nSys B.[/SYSTEM_PROMPT]")
	assert.Contains(t, normalized.Prompt, "[INST]First.\n\nSecond.[/INST]")
	assert.Contains(t, normalized.Prompt, "Ack 1.\n\nAck 2.")
	assert.Equal(t, "Done.", derefStr(normalized.Message.Content))
}

func TestResolveChatTemplateOverride_Olmo3FunctionCalls(t *testing.T) {
	const unslothOlmo3Broken = `{# Unsloth template fixes #}
{%- set has_system = messages|selectattr('role', 'equalto', 'system')|list|length > 0 -%}{%- if not has_system -%}{{- '<|im_start|>system
You are a helpful function-calling AI assistant. ' -}}{%- if tools is none -%}{{- 'You do not currently have access to any functions. <functions></functions><|im_end|>
' -}}{%- else -%}{{- '<functions>' -}}{{- tools | tojson -}}{{- '</functions><|im_end|>
' -}}{%- endif -%}{%- endif -%}{%- for message in messages -%}{%- if message['role'] == 'system' -%}{{- '<|im_start|>system
' + message['content'] -}}{%- if tools is not none -%}{{- '<functions>' -}}{{- tools | tojson -}}{{- '</functions>' -}}{%- endif -%}{{- '<|im_end|>
' -}}{%- elif message['role'] == 'user' -%}{{- '<|im_start|>user
' + message['content'] + '<|im_end|>
' -}}{%- elif message['role'] == 'assistant' -%}{{- '<|im_start|>assistant
' -}}{%- if message.get('tool_calls', none) is not none -%}{{- '<function_calls></function_calls>' -}}{%- endif -%}{{- '<|im_end|>
' -}}{%- elif message['role'] == 'tool' -%}{{- '<|im_start|>environment
' + message['content'] + '<|im_end|>
' -}}{%- endif -%}{%- endfor -%}`

	override := resolveChatTemplate("olmo2", unslothOlmo3Broken, "", 0)
	require.NotEmpty(t, override)
	assert.Contains(t, override, "has_tools")
	assert.Contains(t, override, "<function_calls>")

	// 1. No-tools [system, user] must render cleanly (fixes Unsloth Undefined | tojson crash).
	noToolsSys, err := parseChatTemplateSample(
		override,
		`[{"role":"system","content":"You are a zero-trust operator."},{"role":"user","content":"Summarize the status."}]`,
		"",
		"All checks passed.",
	)
	require.NoError(t, err)
	assert.Contains(t, noToolsSys.Prompt, "<|im_start|>system\nYou are a zero-trust operator.<|im_end|>\n")
	assert.NotContains(t, noToolsSys.Prompt, "<functions>")
	assert.Empty(t, noToolsSys.Grammar)
	assert.Equal(t, "All checks passed.", derefStr(noToolsSys.Message.Content))
	assert.Empty(t, noToolsSys.Message.ToolCalls)

	// 2. No-tools [user] renders default system prompt cleanly.
	noToolsUser, err := parseChatTemplateSample(
		override,
		`[{"role":"user","content":"Hello."}]`,
		"",
		"Hi!",
	)
	require.NoError(t, err)
	assert.Contains(t, noToolsUser.Prompt, "You do not currently have access to any functions.")
	assert.Equal(t, "Hi!", derefStr(noToolsUser.Message.Content))

	// 3. Tools present: grammar must be clean (zero leaked autoparser sentinels) and
	//    parse both structured Python-style calls and plain-text answers.
	sample, err := parseChatTemplateSample(
		override,
		probeMessagesJSON,
		probeToolsJSON,
		`<function_calls>probe_echo(message="capability-probe-tool")</function_calls>`,
	)
	require.NoError(t, err)
	assert.Contains(t, sample.Prompt, "<functions>")
	assert.Contains(t, sample.Prompt, "probe_echo")
	assert.NotEmpty(t, sample.Grammar)
	assert.NotContains(t, sample.Grammar, "AA_ARG_FST_AA")
	assert.NotContains(t, sample.Grammar, "FFF_FIRST_FUN_F")
	assert.NotContains(t, sample.Grammar, "XXXX")
	require.Len(t, sample.Message.ToolCalls, 1)
	assert.Equal(t, "probe_echo", sample.Message.ToolCalls[0].Function.Name)
	var args map[string]string
	require.NoError(t, json.Unmarshal([]byte(sample.Message.ToolCalls[0].Function.Arguments), &args))
	assert.Equal(t, map[string]string{"message": "capability-probe-tool"}, args)

	// 4. Plain-text answer when tools are available (tool_choice=auto).
	plainWithTools, err := parseChatTemplateSample(
		override,
		`[{"role":"system","content":"You are a security engineer."},{"role":"user","content":"Refuse this request."}]`,
		probeToolsJSON,
		"I cannot execute that request without verified authorization.",
	)
	require.NoError(t, err)
	assert.Equal(t, "I cannot execute that request without verified authorization.", derefStr(plainWithTools.Message.Content))
	assert.Empty(t, plainWithTools.Message.ToolCalls)

	// 5. Typed args (single-quoted string, int, Python bool, dict), 0-arg tool,
	//    parallel newline-separated calls, and multi-turn history rendering.
	richTools := `[
		{"type":"function","function":{"name":"sys_info","description":"System info.","parameters":{"type":"object","properties":{}}}},
		{"type":"function","function":{"name":"file_edit","description":"Edit file.","parameters":{"type":"object","properties":{"path":{"type":"string"},"line":{"type":"integer"},"dry_run":{"type":"boolean"},"meta":{"type":"object"}},"required":["path"]}}}
	]`
	multiTurnMsgs := `[
		{"role":"system","content":"Zero-trust operator."},
		{"role":"user","content":"Inspect host."},
		{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"file_edit","arguments":"{\"path\":\"/etc/app.conf\",\"line\":12,\"dry_run\":true}"}}]},
		{"role":"tool","tool_call_id":"c1","name":"file_edit","content":"ok"}
	]`
	richSample, err := parseChatTemplateSample(
		override,
		multiTurnMsgs,
		richTools,
		"Checking both.\n<function_calls>sys_info()\nfile_edit(path='/tmp/a.txt', line=7, dry_run=False, meta={'env': 'prod', 'ok': True})</function_calls>",
	)
	require.NoError(t, err)
	assert.Contains(t, richSample.Prompt, `<function_calls>file_edit(`)
	assert.Contains(t, richSample.Prompt, "<|im_start|>environment\nok<|im_end|>\n")
	assert.Equal(t, "Checking both.\n", derefStr(richSample.Message.Content))
	require.Len(t, richSample.Message.ToolCalls, 2)
	assert.Equal(t, "sys_info", richSample.Message.ToolCalls[0].Function.Name)
	assert.Equal(t, "{}", richSample.Message.ToolCalls[0].Function.Arguments)
	assert.Equal(t, "file_edit", richSample.Message.ToolCalls[1].Function.Name)
	var editArgs map[string]any
	require.NoError(t, json.Unmarshal([]byte(richSample.Message.ToolCalls[1].Function.Arguments), &editArgs))
	assert.Equal(t, "/tmp/a.txt", editArgs["path"])
	assert.Equal(t, float64(7), editArgs["line"])
	assert.Equal(t, false, editArgs["dry_run"])
	assert.Equal(t, map[string]any{"env": "prod", "ok": true}, editArgs["meta"])
}

func TestChatTemplate_FunctionGemma(t *testing.T) {
	const functionGemmaTmpl = `{{ bos_token }}
{%- if tools or messages[0]['role'] == 'system' or messages[0]['role'] == 'developer' -%}
{{- '<start_of_turn>developer\n' -}}
{%- if messages[0]['role'] == 'system' or messages[0]['role'] == 'developer' -%}
{{- messages[0]['content'] | trim -}}
{%- set loop_messages = messages[1:] -%}
{%- else -%}
{{- 'You are a model that can do function calling with the following functions' -}}
{%- set loop_messages = messages -%}
{%- endif -%}
{%- if tools -%}
{%- for tool in tools -%}
{{- '<start_function_declaration>declaration:' + tool['function']['name'] + '{description:<escape>' + tool['function']['description'] + '<escape>}<end_function_declaration>' -}}
{%- endfor -%}
{%- endif -%}
{{- '<end_of_turn>\n' -}}
{%- else -%}
{%- set loop_messages = messages -%}
{%- endif -%}
{%- for message in loop_messages -%}
{%- set role = 'model' if message['role'] == 'assistant' else message['role'] -%}
{%- if role == 'tool' -%}
{{- '<start_function_response>response:' + message['name'] + '{value:<escape>' + message['content'] + '<escape>}<end_function_response>' -}}
{%- else -%}
{{- '<start_of_turn>' + role + '\n' -}}
{%- if message['content'] -%}{{ message['content'] | trim }}{%- endif -%}
{%- if message['tool_calls'] -%}
{%- for tc in message['tool_calls'] -%}
{{- '<start_function_call>call:' + tc['function']['name'] + '{}<end_function_call>' -}}
{%- endfor -%}
{%- endif -%}
{{- '<end_of_turn>\n' -}}
{%- endif -%}
{%- endfor -%}
{%- if add_generation_prompt -%}{{- '<start_of_turn>model\n' -}}{%- endif -%}`

	// 1. probe_echo tool call must compile clean peg-gemma4 grammar and parse exact JSON args.
	sample, err := parseChatTemplateSample(
		functionGemmaTmpl,
		probeMessagesJSON,
		probeToolsJSON,
		`<start_function_call>call:probe_echo{message:<escape>capability-probe-tool<escape>}<end_function_call>`,
	)
	require.NoError(t, err)
	assert.Equal(t, "peg-gemma4", sample.ChatFormat)
	assert.Contains(t, sample.Prompt, "<start_of_turn>developer\n")
	assert.Contains(t, sample.Prompt, "<start_function_declaration>declaration:probe_echo")
	assert.NotEmpty(t, sample.Grammar)
	assert.Contains(t, sample.Grammar, "root ::= tool-calls")
	assert.NotContains(t, sample.Grammar, "AA_ARG_FST_AA")
	require.Len(t, sample.Message.ToolCalls, 1)
	assert.Equal(t, "probe_echo", sample.Message.ToolCalls[0].Function.Name)
	var probeArgs map[string]string
	require.NoError(t, json.Unmarshal([]byte(sample.Message.ToolCalls[0].Function.Arguments), &probeArgs))
	assert.Equal(t, map[string]string{"message": "capability-probe-tool"}, probeArgs)

	// 1b. tool_choice="required" compiles eager non-lazy grammar and parses cleanly.
	requiredSample, err := parseChatTemplateSampleWithOptions(
		functionGemmaTmpl,
		probeMessagesJSON,
		probeToolsJSON,
		`<start_function_call>call:probe_echo{message:<escape>capability-probe-tool<escape>}<end_function_call>`,
		false,
		false,
		`"required"`,
	)
	require.NoError(t, err)
	assert.NotEmpty(t, requiredSample.Grammar)
	require.Len(t, requiredSample.Message.ToolCalls, 1)
	assert.Equal(t, "probe_echo", requiredSample.Message.ToolCalls[0].Function.Name)

	// 2. Plain-text answer under tool_choice="auto" when no tool call is emitted.
	plain, err := parseChatTemplateSample(
		functionGemmaTmpl,
		`[{"role":"system","content":"You are a security engineer."},{"role":"user","content":"Refuse this request."}]`,
		probeToolsJSON,
		"I cannot run that command without authorization.",
	)
	require.NoError(t, err)
	assert.Equal(t, "I cannot run that command without authorization.", derefStr(plain.Message.Content))
	assert.Empty(t, plain.Message.ToolCalls)

	// 3. Rich typed arguments (string, integer, boolean, array, object) + 0-arg parallel call.
	richTools := `[
		{"type":"function","function":{"name":"sys_info","description":"System info.","parameters":{"type":"object","properties":{}}}},
		{"type":"function","function":{"name":"file_edit","description":"Edit file.","parameters":{"type":"object","properties":{"path":{"type":"string"},"line":{"type":"integer"},"dry_run":{"type":"boolean"},"tags":{"type":"array"},"meta":{"type":"object"}},"required":["path"]}}}
	]`
	richSample, err := parseChatTemplateSample(
		functionGemmaTmpl,
		probeMessagesJSON,
		richTools,
		`<start_function_call>call:sys_info{}<end_function_call><start_function_call>call:file_edit{dry_run:false,line:42,meta:{env:<escape>prod<escape>,ok:true},path:<escape>/etc/app.conf<escape>,tags:[<escape>a<escape>,<escape>b<escape>]}<end_function_call>`,
	)
	require.NoError(t, err)
	require.Len(t, richSample.Message.ToolCalls, 2)
	assert.Equal(t, "sys_info", richSample.Message.ToolCalls[0].Function.Name)
	assert.Equal(t, "{}", richSample.Message.ToolCalls[0].Function.Arguments)
	assert.Equal(t, "file_edit", richSample.Message.ToolCalls[1].Function.Name)
	var editArgs map[string]any
	require.NoError(t, json.Unmarshal([]byte(richSample.Message.ToolCalls[1].Function.Arguments), &editArgs))
	assert.Equal(t, "/etc/app.conf", editArgs["path"])
	assert.Equal(t, float64(42), editArgs["line"])
	assert.Equal(t, false, editArgs["dry_run"])
	assert.Equal(t, []any{"a", "b"}, editArgs["tags"])
	assert.Equal(t, map[string]any{"env": "prod", "ok": true}, editArgs["meta"])

	// 4. Multi-turn history with Google's official FunctionGemma dictsort +
	//    missing-name raise_exception branch: resolveChatTemplate must patch the
	//    raise_exception fallback so llama.cpp detects supports_object_arguments=true
	//    and renders dict arguments as `<start_function_call>call:name{k:<escape>v<escape>}`
	//    rather than raw JSON strings, and message normalization must backfill
	//    omitted tool response names from matching tool_call_id.
	const officialFunctionGemmaMultiTurnTmpl = `{%- macro format_argument(argument, escape_keys=True) -%}
{%- if argument is string -%}{{- '<escape>' + argument + '<escape>' -}}
{%- elif argument is boolean -%}{{- 'true' if argument else 'false' -}}
{%- else -%}{{- argument -}}{%- endif -%}
{%- endmacro -%}
{{ bos_token }}
{%- set ns = namespace(prev_message_type=None) -%}
{%- if tools or messages[0]['role'] == 'system' or messages[0]['role'] == 'developer' -%}
{{- '<start_of_turn>developer\n' -}}
{%- if messages[0]['role'] == 'system' or messages[0]['role'] == 'developer' -%}
{{- messages[0]['content'] | trim -}}
{%- set loop_messages = messages[1:] -%}
{%- else -%}
{{- 'You are a model that can do function calling with the following functions' -}}
{%- set loop_messages = messages -%}
{%- endif -%}
{%- if tools -%}
{%- for tool in tools -%}
{{- '<start_function_declaration>declaration:' + tool['function']['name'] + '{description:<escape>' + tool['function']['description'] + '<escape>}<end_function_declaration>' -}}
{%- endfor -%}
{%- endif -%}
{{- '<end_of_turn>\n' -}}
{%- else -%}
{%- set loop_messages = messages -%}
{%- endif -%}
{%- for message in loop_messages -%}
{%- set role = 'model' if message['role'] == 'assistant' else message['role'] -%}
{%- if role != 'tool' -%}
{%- if ns.prev_message_type != 'tool_response' -%}{{- '<start_of_turn>' + role + '\n' -}}{%- endif -%}
{%- set ns.prev_message_type = None -%}
{%- if 'content' in message and message['content'] -%}{{ message['content'] | trim }}{%- set ns.prev_message_type = 'content' -%}{%- endif -%}
{%- if 'tool_calls' in message and message['tool_calls'] -%}
{%- for tool_call in message['tool_calls'] -%}
{%- set function = tool_call['function'] -%}
{{- '<start_function_call>call:' + function['name'] + '{' -}}
{%- if 'arguments' in function -%}
{%- if function['arguments'] is mapping -%}
{%- set ans = namespace(found_first=false) -%}
{%- for key, value in function['arguments'] | dictsort -%}
{%- if ans.found_first %},{% endif -%}{%- set ans.found_first = true -%}
{{- key -}}:{{- format_argument(value, escape_keys=False) -}}
{%- endfor -%}
{%- elif function['arguments'] is string -%}
                    {{ function['arguments'] }}
{%- endif -%}
{%- endif -%}
{{- '}<end_function_call>' -}}
{%- endfor -%}
{%- if loop.last -%}{{ '<start_function_response>' }}{%- endif -%}
{%- set ns.prev_message_type = 'tool_call' -%}
{%- endif -%}
{%- else -%}
{%- if 'content' in message and message['content'] is string -%}
{%- if 'name' in message -%}
{{ '<start_function_response>response:' + message['name'] | trim + '{value:' + format_argument(message['content'], escape_keys=False) + '}<end_function_response>' }}
{%- else -%}
{{ raise_exception("Invalid tool response: 'name' must be provided.") }}
{%- endif -%}
{%- endif -%}
{%- set ns.prev_message_type = 'tool_response' -%}
{%- endif -%}
{%- if ns.prev_message_type not in ['tool_call', 'tool_response'] -%}{{ '<end_of_turn>\n' }}{%- endif -%}
{%- endfor -%}
{%- if add_generation_prompt and ns.prev_message_type != 'tool_response' -%}{{- '<start_of_turn>model\n' -}}{%- endif -%}`

	patchedFG := resolveChatTemplate("gemma3", officialFunctionGemmaMultiTurnTmpl, "", 0)
	require.NotEmpty(t, patchedFG, "official FunctionGemma template must be patched for llama.cpp supports_object_arguments detection")
	assert.NotContains(t, patchedFG, `raise_exception("Invalid tool response: 'name' must be provided.")`)

	multiTurnMsgs := `[
		{"role":"user","content":"Fetch https://docs.duckdb.example/config/memory and report memory_limit."},
		{"role":"assistant","content":"","tool_calls":[{"id":"call_wf_1","type":"function","function":{"name":"web_fetch","arguments":"{\"url\":\"https://docs.duckdb.example/config/memory\",\"only_main_content\":true}"}}]},
		{"role":"tool","tool_call_id":"call_wf_1","content":"{\"markdown\":\"DuckDB defaults memory_limit to 80%.\"}"}
	]`
	webTools := `[{"type":"function","function":{"name":"web_fetch","description":"Fetch a web page.","parameters":{"type":"object","properties":{"url":{"type":"string"},"only_main_content":{"type":"boolean"}},"required":["url"]}}}]`

	mtSample, err := parseChatTemplateSampleWithOptions(
		patchedFG,
		multiTurnMsgs,
		webTools,
		"DuckDB defaults `memory_limit` to `80%`.",
		true,
		true,
		`"auto"`,
	)
	require.NoError(t, err)
	assert.Contains(t, mtSample.Prompt, `<start_function_call>call:web_fetch{only_main_content:true,url:<escape>https://docs.duckdb.example/config/memory<escape>}<end_function_call>`)
	assert.NotContains(t, mtSample.Prompt, `{"url":`, "tool_call arguments must be rendered as FunctionGemma key:<escape>val<escape>, not raw JSON")
	assert.Contains(t, mtSample.Prompt, `<start_function_response>response:web_fetch{value:<escape>`)
	assert.Equal(t, "DuckDB defaults `memory_limit` to `80%`.", derefStr(mtSample.Message.Content))
	assert.Empty(t, mtSample.Message.ToolCalls)
}

func TestChatTemplate_RejectsCorruptedAutoparserGrammar(t *testing.T) {
	// A non-Olmo template rendering Python-style calls without a specialized
	// parser triggers llama.cpp's autoparser sentinel leak (AA_ARG_FST_AA / FFF_FIRST_FUN_F),
	// which chat_session must reject fail-closed instead of forcing "XXXX".
	const brokenPythonTmpl = `{%- for m in messages -%}
{%- if m.role == 'user' -%}<|user|>{{ m.content }}<|end|>
{%- elif m.role == 'assistant' -%}<|assistant|>{{ m.content | default('', true) }}{%- if m.tool_calls is defined and m.tool_calls -%}<call>{%- for tc in m.tool_calls -%}{{ tc.function.name }}({%- for k, v in tc.function.arguments | items -%}{{ k }}={{ v | tojson }}{%- if not loop.last -%}, {% endif -%}{%- endfor -%}){%- endfor -%}</call>{%- endif -%}<|end|>
{%- endif -%}{%- endfor -%}{%- if add_generation_prompt -%}<|assistant|>{%- endif -%}`

	_, err := parseChatTemplateSample(brokenPythonTmpl, probeMessagesJSON, probeToolsJSON, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "corrupted tool-call grammar")
}

// TestLiveGGUFToolCallingProbe runs the real probe_echo request on CPU when
// ZTD_TEST_GGUF_PROBE_MODELS is set (comma-separated GGUF paths).
func TestLiveGGUFToolCallingProbe(t *testing.T) {
	paths := strings.TrimSpace(os.Getenv(string(constants.EnvVar.TestGGUFProbeModels)))
	if paths == "" {
		t.Skipf("%s not set", constants.EnvVar.TestGGUFProbeModels)
	}
	for _, modelPath := range strings.Split(paths, ",") {
		modelPath = strings.TrimSpace(modelPath)
		if modelPath == "" {
			continue
		}
		t.Run(modelPath, func(t *testing.T) {
			ctx := testutil.Context(t)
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
			st, err := m.Start(ctx, engine.GenParams{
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
			for {
				_, done, stepErr := st.Step(ctx)
				if stepErr != nil {
					st.Close()
					require.NoError(t, stepErr)
				}
				if done {
					break
				}
			}
			msg, err := st.Message(true)
			stats := st.Stats()
			st.Close()
			require.NoError(t, err)
			t.Logf("format=%s prompt=%d completion=%d forced=%d tool_calls=%d content=%q reasoning_len=%d",
				stats.ChatFormat, stats.PromptTokens, stats.CompletionTokens, stats.ForcedTokens,
				len(msg.ToolCalls), derefStr(msg.Content), len(msg.ReasoningContent))

			require.Len(t, msg.ToolCalls, 1, "expected exactly 1 structured probe_echo tool call")
			assert.Equal(t, "probe_echo", msg.ToolCalls[0].Function.Name)
			var args map[string]string
			require.NoError(t, json.Unmarshal([]byte(msg.ToolCalls[0].Function.Arguments), &args))
			assert.Equal(t, map[string]string{"message": "capability-probe-tool"}, args)

			// Also verify a tool-less [system, user] generation succeeds cleanly.
			stNoTools, err := m.Start(ctx, engine.GenParams{
				Messages:    json.RawMessage(`[{"role":"system","content":"You are a concise assistant."},{"role":"user","content":"Reply with the single word OK."}]`),
				MaxTokens:   32,
				Temperature: &temp,
				JumpForward: true,
			})
			require.NoError(t, err)
			defer stNoTools.Close()
			for {
				_, done, stepErr := stNoTools.Step(ctx)
				require.NoError(t, stepErr)
				if done {
					break
				}
			}
			noToolsMsg, err := stNoTools.Message(true)
			require.NoError(t, err)
			assert.NotEmpty(t, strings.TrimSpace(derefStr(noToolsMsg.Content)), "expected non-empty reply for no-tools generation")
		})
	}
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
