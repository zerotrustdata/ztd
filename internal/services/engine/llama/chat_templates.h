// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build llamaengine

// Chat template resolution for GGUF models whose embedded metadata either
// omits tokenizer.chat_template (causing llama.cpp to fall back to bare
// tool-less ChatML) or ships a non-standard template that ignores OpenAI's
// standard "tools" variable (such as HuggingFaceTB SmolLM3's "xml_tools").
//
// Models with a standard tool-capable embedded template return "" so their
// embedded tokenizer.chat_template is used verbatim.

#ifndef ZTD_ENGINE_CHAT_TEMPLATES_H
#define ZTD_ENGINE_CHAT_TEMPLATES_H

#include "chat.h"
#include "chat-peg-parser.h"
#include "common.h"
#include "json-schema-to-grammar.h"
#include "json.h"
#include "llama.h"
#include "sampling.h"

#include <set>
#include <stdexcept>
#include <string>
#include <unordered_map>
#include <vector>

namespace ztde {

inline constexpr const char * kNemotron3NanoTemplate = R"JINJA({% macro render_extra_keys(json_dict, handled_keys) %}
    {%- if json_dict is mapping %}
        {%- for json_key in json_dict if json_key not in handled_keys %}
            {%- if json_dict[json_key] is mapping or (json_dict[json_key] is sequence and json_dict[json_key] is not string) %}
                {{- '\n<' ~ json_key ~ '>' ~ (json_dict[json_key] | tojson | safe) ~ '</' ~ json_key ~ '>' }}
            {%- else %}
                {{- '\n<' ~ json_key ~ '>' ~ (json_dict[json_key] | string) ~ '</' ~ json_key ~ '>' }}
            {%- endif %}
        {%- endfor %}
    {%- endif %}
{% endmacro %}
{%- set enable_thinking = enable_thinking if enable_thinking is defined else True %}
{%- set truncate_history_thinking = truncate_history_thinking if truncate_history_thinking is defined else True %}

{%- set ns = namespace(last_user_idx = -1) %}
{%- set loop_messages = messages %}
{%- for m in loop_messages %}
  {%- if m["role"] == "user" %}
    {%- set ns.last_user_idx = loop.index0 %}
  {%- endif %}
{%- endfor %}

{%- if messages and messages[0]["role"] == "system" %}
    {%- set system_message = messages[0]["content"] %}
    {%- set loop_messages = messages[1:] %}
{%- else %}
    {%- set system_message = "" %}
    {%- set loop_messages = messages %}
{%- endif %}
{%- if not tools is defined %}
    {%- set tools = [] %}
{%- endif %}
{%- set ns = namespace(last_user_idx = -1) %}
{%- for m in loop_messages %}
  {%- if m["role"] == "user" %}
    {%- set ns.last_user_idx = loop.index0 %}
  {%- endif %}
{%- endfor %}
{%- if system_message is defined %}
    {{- "<|im_start|>system\n" + system_message }}
{%- else %}
    {%- if tools is iterable and tools | length > 0 %}
        {{- "<|im_start|>system\n" }}
    {%- endif %}
{%- endif %}
{%- if tools is iterable and tools | length > 0 %}
    {%- if system_message is defined and system_message | length > 0 %}
        {{- "\n\n" }}
    {%- endif %}
    {{- "# Tools\n\nYou have access to the following functions:\n\n" }}
    {{- "<tools>" }}
    {%- for tool in tools %}
        {%- if tool.function is defined %}
            {%- set tool = tool.function %}
        {%- endif %}
        {{- "\n<function>\n<name>" ~ tool.name ~ "</name>" }}
        {%- if tool.description is defined %}
            {{- '\n<description>' ~ (tool.description | trim) ~ '</description>' }}
        {%- endif %}
        {{- '\n<parameters>' }}
        {%- if tool.parameters is defined and tool.parameters is mapping and tool.parameters.properties is defined and tool.parameters.properties is mapping %}
            {%- for param_name, param_fields in tool.parameters.properties|items %}
                {{- '\n<parameter>' }}
                {{- '\n<name>' ~ param_name ~ '</name>' }}
                {%- if param_fields.type is defined %}
                    {{- '\n<type>' ~ (param_fields.type | string) ~ '</type>' }}
                {%- endif %}
                {%- if param_fields.description is defined %}
                    {{- '\n<description>' ~ (param_fields.description | trim) ~ '</description>' }}
                {%- endif %}
                {%- if param_fields.enum is defined %}
                    {{- '\n<enum>' ~ (param_fields.enum | tojson | safe) ~ '</enum>' }}
                {%- endif %}
                {%- set handled_keys = ['name', 'type', 'description', 'enum'] %}
                {{- render_extra_keys(param_fields, handled_keys) }}
                {{- '\n</parameter>' }}
            {%- endfor %}
        {%- endif %}
        {% set handled_keys = ['type', 'properties', 'required'] %}
        {{- render_extra_keys(tool.parameters, handled_keys) }}
        {%- if tool.parameters is defined and tool.parameters.required is defined %}
            {{- '\n<required>' ~ (tool.parameters.required | tojson | safe) ~ '</required>' }}
        {%- endif %}
        {{- '\n</parameters>' }}
        {%- set handled_keys = ['type', 'name', 'description', 'parameters'] %}
        {{- render_extra_keys(tool, handled_keys) }}
        {{- '\n</function>' }}
    {%- endfor %}
    {{- "\n</tools>" }}

    {{- '\n\nIf you choose to call a function ONLY reply in the following format with NO suffix:\n\n<tool_call>\n<function=example_function_name>\n<parameter=example_parameter_1>\nvalue_1\n</parameter>\n<parameter=example_parameter_2>\nThis is the value for the second parameter\nthat can span\nmultiple lines\n</parameter>\n</function>\n</tool_call>\n\n<IMPORTANT>\nReminder:\n- Function calls MUST follow the specified format: an inner <function=...></function> block must be nested within <tool_call></tool_call> XML tags\n- Required parameters MUST be specified\n- You may provide optional reasoning for your function call in natural language BEFORE the function call, but NOT after\n- If there is no function call available, answer the question like normal with your current knowledge and do not tell the user about function calls\n</IMPORTANT>' }}
{%- endif %}

{%- if system_message is defined %}
    {{- '<|im_end|>\n' }}
{%- else %}
    {%- if tools is iterable and tools | length > 0 %}
        {{- '<|im_end|>\n' }}
    {%- endif %}
{%- endif %}

{%- for message in loop_messages %}
    {%- if message.role == "assistant" %}
        {%- if message.reasoning_content is defined and message.reasoning_content is string and message.reasoning_content | trim | length > 0 %}
            {%- set content = "<think>\n" ~ message.reasoning_content ~ "\n</think>\n" ~ (message.content | default('', true)) %}
        {%- else %}
            {%- set content = message.content | default('', true) %}
            {%- if content is string -%}
                {%- if '<think>' not in content and '</think>' not in content -%}
                    {%- set content = "<think></think>" ~ content -%}
                {%- endif -%}
            {%- endif -%}
        {%- endif %}
        {%- if message.tool_calls is defined and message.tool_calls is iterable and message.tool_calls | length > 0 %}
            {{- '<|im_start|>assistant\n' }}
                {%- set include_content = not (truncate_history_thinking and loop.index0 < ns.last_user_idx) %}
                {%- if content is string and content | trim | length > 0 %}
                    {%- if include_content %}
                        {{- (content | trim) ~ '\n' -}}
                    {%- else %}
                        {%- set c = (content | string) %}
                        {%- if '</think>' in c %}
                            {%- set c = c.split('</think>')[-1] %}
                        {%- elif '<think>' in c %}
                            {%- set c = c.split('<think>')[0] %}
                        {%- endif %}
                        {%- set c = "<think></think>" ~ c | trim %}
                        {%- if c | length > 0 %}
                            {{- c ~ '\n' -}}
                        {%- endif %}
                    {%- endif %}
                {%- else %}
                    {{- "<think></think>" -}}
                {%- endif %}
                {%- for tool_call in message.tool_calls %}
                    {%- if tool_call.function is defined %}
                        {%- set tool_call = tool_call.function %}
                    {%- endif %}
                    {{- '<tool_call>\n<function=' ~ tool_call.name ~ '>\n' -}}
                        {%- if tool_call.arguments is defined %}
                            {%- for args_name, args_value in tool_call.arguments|items %}
                                {{- '<parameter=' ~ args_name ~ '>\n' -}}
                                    {%- set args_value = args_value | tojson | safe if args_value is mapping or (args_value is sequence and args_value is not string) else args_value | string %}
                                {{- args_value ~ '\n</parameter>\n' -}}
                            {%- endfor %}
                        {%- endif %}
                    {{- '</function>\n</tool_call>\n' -}}
                {%- endfor %}
                {{- '<|im_end|>\n' }}
        {%- else %}
            {%- if not (truncate_history_thinking and loop.index0 < ns.last_user_idx) %}
                {{- '<|im_start|>assistant\n' ~ (content | default('', true) | string | trim) ~ '<|im_end|>\n' }}
            {%- else %}
                {%- set c = (content | default('', true) | string) %}
                {%- if '<think>' in c and '</think>' in c %}
                    {%- set c = "<think></think>" ~ c.split('</think>')[-1] %}
                {%- endif %}
                {%- set c = c | trim %}
                {%- if c | length > 0 %}
                    {{- '<|im_start|>assistant\n' ~ c ~ '<|im_end|>\n' }}
                {%- else %}
                    {{- '<|im_start|>assistant\n<|im_end|>\n' }}
                {%- endif %}
            {%- endif %}
        {%- endif %}
    {%- elif message.role == "user" or message.role == "system" %}
        {{- '<|im_start|>' + message.role + '\n' }}
        {%- set content = message.content | string %}
        {{- content }}
        {{- '<|im_end|>\n' }}
    {%- elif message.role == "tool" %}
        {%- if loop.previtem and loop.previtem.role != "tool" %}
            {{- '<|im_start|>user\n' }}
        {%- endif %}
        {{- '<tool_response>\n' }}
        {{- message.content }}
        {{- '\n</tool_response>\n' }}
        {%- if not loop.last and loop.nextitem.role != "tool" %}
            {{- '<|im_end|>\n' }}
        {%- elif loop.last %}
            {{- '<|im_end|>\n' }}
        {%- endif %}
    {%- else %}
        {{- '<|im_start|>' + message.role + '\n' + message.content + '<|im_end|>\n' }}
    {%- endif %}
{%- endfor %}

{%- if add_generation_prompt %}
    {%- if enable_thinking %}
        {{- '<|im_start|>assistant\n<think>\n' }}
    {%- else %}
        {{- '<|im_start|>assistant\n<think></think>' }}
    {%- endif %}
{%- endif %})JINJA";

inline constexpr const char * kSmolLM3ToolTemplate = R"JINJA({%- set enable_thinking = enable_thinking if enable_thinking is defined else true -%}
{%- if enable_thinking -%}
    {%- set reasoning_mode = "/think" -%}
{%- else -%}
    {%- set reasoning_mode = "/no_think" -%}
{%- endif -%}
{%- set effective_tools = tools if (tools is defined and tools is iterable and tools | length > 0) else (xml_tools if (xml_tools is defined and xml_tools is iterable and xml_tools | length > 0) else []) -%}
{%- set system_message = "" -%}
{%- set custom_instructions = "" -%}
{%- if messages and messages[0].role == "system" -%}
    {%- set system_message = messages[0].content if messages[0].content is string else "" -%}
    {%- if "/no_think" in system_message -%}
        {%- set reasoning_mode = "/no_think" -%}
    {%- elif "/think" in system_message -%}
        {%- set reasoning_mode = "/think" -%}
    {%- endif -%}
    {%- set custom_instructions = system_message.replace("/no_think", "").replace("/think", "").rstrip() -%}
{%- endif -%}
{{- "<|im_start|>system\n" -}}
{%- if "/system_override" in system_message -%}
    {{- custom_instructions.replace("/system_override", "").rstrip() -}}
    {{- "<|im_end|>\n" -}}
{%- else -%}
    {{- "## Metadata\n\n" -}}
    {{- "Knowledge Cutoff Date: June 2025\n" -}}
    {{- "Reasoning Mode: " + reasoning_mode + "\n\n" -}}
    {{- "## Custom Instructions\n\n" -}}
    {%- if custom_instructions -%}
        {{- custom_instructions + "\n\n" -}}
    {%- else -%}
        {{- "You are a helpful AI assistant named SmolLM, trained by Hugging Face.\n\n" -}}
    {%- endif -%}
    {%- if effective_tools | length > 0 -%}
        {{- "### Tools\n\n" -}}
        {{- "You may call one or more functions to assist with the user query.\nYou are provided with function signatures within <tools></tools> XML tags:\n\n<tools>\n" -}}
        {%- for tool in effective_tools -%}
            {{- (tool | tojson) ~ "\n" -}}
        {%- endfor -%}
        {{- "</tools>\n\nFor each function call, return a json object with function name and arguments within <tool_call></tool_call> XML tags:\n<tool_call>\n{\"name\": <function-name>, \"arguments\": <args-json-object>}\n</tool_call>\n\n" -}}
    {%- endif -%}
    {{- "<|im_end|>\n" -}}
{%- endif -%}
{%- for message in messages -%}
    {%- set content = message.content if message.content is string else "" -%}
    {%- if message.role == "user" -%}
        {{- "<|im_start|>user\n" ~ content ~ "<|im_end|>\n" -}}
    {%- elif message.role == "assistant" -%}
        {{- "<|im_start|>assistant\n" -}}
        {%- if message.reasoning_content is defined and message.reasoning_content is string and message.reasoning_content | length > 0 -%}
            {{- "<think>\n" ~ message.reasoning_content ~ "\n</think>\n" -}}
        {%- elif reasoning_mode == "/no_think" and "<think>" not in content -%}
            {{- "<think>\n\n</think>\n" -}}
        {%- endif -%}
        {%- if content -%}
            {{- content.lstrip("\n") -}}
        {%- endif -%}
        {%- if message.tool_calls is defined and message.tool_calls is iterable and message.tool_calls | length > 0 -%}
            {%- if content and not content.endswith("\n") -%}
                {{- "\n" -}}
            {%- endif -%}
            {%- for tool_call in message.tool_calls -%}
                {%- if tool_call.function is defined -%}
                    {%- set tc = tool_call.function -%}
                {%- else -%}
                    {%- set tc = tool_call -%}
                {%- endif -%}
                {{- "<tool_call>\n{\"name\": \"" ~ tc.name ~ "\", \"arguments\": " -}}
                {%- if tc.arguments is string -%}
                    {{- tc.arguments -}}
                {%- else -%}
                    {{- tc.arguments | tojson -}}
                {%- endif -%}
                {{- "}\n</tool_call>\n" -}}
            {%- endfor -%}
        {%- endif -%}
        {{- "<|im_end|>\n" -}}
    {%- elif message.role == "tool" -%}
        {{- "<|im_start|>user\n<tool_response>\n" ~ content ~ "\n</tool_response><|im_end|>\n" -}}
    {%- endif -%}
{%- endfor -%}
{%- if add_generation_prompt -%}
    {%- if reasoning_mode == "/think" -%}
        {{- "<|im_start|>assistant\n" -}}
    {%- else -%}
        {{- "<|im_start|>assistant\n<think>\n\n</think>\n" -}}
    {%- endif -%}
{%- endif -%})JINJA";

inline constexpr const char * kChatMLToolCallTemplate = R"JINJA({%- if tools is defined and tools is iterable and tools | length > 0 -%}
    {{- "<|im_start|>system\n" -}}
    {%- if messages and messages[0].role == "system" -%}
        {{- messages[0].content ~ "\n\n" -}}
    {%- endif -%}
    {{- "# Tools\n\nYou may call one or more functions to assist with the user query.\n\nYou are provided with function signatures within <tools></tools> XML tags:\n<tools>\n" -}}
    {%- for tool in tools -%}
        {{- (tool | tojson) ~ "\n" -}}
    {%- endfor -%}
    {{- "</tools>\n\nFor each function call, return a json object with function name and arguments within <tool_call></tool_call> XML tags:\n<tool_call>\n{\"name\": <function-name>, \"arguments\": <args-json-object>}\n</tool_call><|im_end|>\n" -}}
{%- elif messages and messages[0].role == "system" -%}
    {{- "<|im_start|>system\n" ~ messages[0].content ~ "<|im_end|>\n" -}}
{%- endif -%}
{%- for message in messages -%}
    {%- if loop.first and message.role == "system" -%}
    {%- elif message.role == "user" or message.role == "system" -%}
        {{- "<|im_start|>" ~ message.role ~ "\n" ~ (message.content if message.content is string else "") ~ "<|im_end|>\n" -}}
    {%- elif message.role == "assistant" -%}
        {{- "<|im_start|>assistant\n" -}}
        {%- set content = message.content if message.content is string else "" -%}
        {%- if message.reasoning_content is defined and message.reasoning_content is string and message.reasoning_content | length > 0 -%}
            {{- "<think>\n" ~ message.reasoning_content ~ "\n</think>\n" -}}
        {%- endif -%}
        {{- content -}}
        {%- if message.tool_calls is defined and message.tool_calls is iterable and message.tool_calls | length > 0 -%}
            {%- if content and not content.endswith("\n") -%}
                {{- "\n" -}}
            {%- endif -%}
            {%- for tool_call in message.tool_calls -%}
                {%- if tool_call.function is defined -%}
                    {%- set tc = tool_call.function -%}
                {%- else -%}
                    {%- set tc = tool_call -%}
                {%- endif -%}
                {{- "<tool_call>\n{\"name\": \"" ~ tc.name ~ "\", \"arguments\": " -}}
                {%- if tc.arguments is string -%}
                    {{- tc.arguments -}}
                {%- else -%}
                    {{- tc.arguments | tojson -}}
                {%- endif -%}
                {{- "}\n</tool_call>\n" -}}
            {%- endfor -%}
        {%- endif -%}
        {{- "<|im_end|>\n" -}}
    {%- elif message.role == "tool" -%}
        {{- "<|im_start|>user\n<tool_response>\n" ~ (message.content if message.content is string else "") ~ "\n</tool_response><|im_end|>\n" -}}
    {%- endif -%}
{%- endfor -%}
{%- if add_generation_prompt -%}
    {{- "<|im_start|>assistant\n" -}}
{%- endif -%})JINJA";

inline constexpr const char * kOlmo3ToolTemplate = R"JINJA({%- set has_tools = tools is defined and tools is not none and tools is iterable and tools | length > 0 -%}
{%- set has_system = messages | selectattr('role', 'equalto', 'system') | list | length > 0 -%}
{%- if not has_system -%}
{{- '<|im_start|>system
You are a helpful function-calling AI assistant. ' -}}
{%- if not has_tools -%}
{{- 'You do not currently have access to any functions. <functions></functions><|im_end|>
' -}}
{%- else -%}
{{- 'You are provided with function signatures within <functions></functions> XML tags. You may call one or more functions to assist with the user query. Output any function calls within <function_calls></function_calls> XML tags. Do not make assumptions about what values to plug into functions.<functions>' -}}
{{- tools | tojson -}}
{{- '</functions><|im_end|>
' -}}
{%- endif -%}
{%- endif -%}
{%- for message in messages -%}
{%- if message['role'] == 'system' -%}
{{- '<|im_start|>system
' ~ (message['content'] if message['content'] is string else '') -}}
{%- if has_tools -%}
{{- '<functions>' ~ (tools | tojson) ~ '</functions>' -}}
{%- elif message.get('functions', none) is not none -%}
{{- ' <functions>' ~ message['functions'] ~ '</functions>' -}}
{%- endif -%}
{{- '<|im_end|>
' -}}
{%- elif message['role'] == 'user' -%}
{{- '<|im_start|>user
' ~ (message['content'] if message['content'] is string else '') ~ '<|im_end|>
' -}}
{%- elif message['role'] == 'assistant' -%}
{{- '<|im_start|>assistant
' -}}
{%- if message.get('reasoning_content', none) is not none and message['reasoning_content'] | string | length > 0 -%}
{{- '<think>' ~ (message['reasoning_content'] | string) ~ '</think>' -}}
{%- endif -%}
{%- if message.get('content', none) is not none -%}
{{- message['content'] | string -}}
{%- endif -%}
{%- if message.get('function_calls', none) is not none -%}
{{- '<function_calls>' ~ message['function_calls'] ~ '</function_calls>' -}}
{%- elif message.get('tool_calls', none) is not none and message['tool_calls'] | length > 0 -%}
{{- '<function_calls>' -}}
{%- for tool_call in message['tool_calls'] -%}
{%- if tool_call is mapping and tool_call.get('function', none) is not none -%}
{%- set args = tool_call['function']['arguments'] -%}
{%- set ns = namespace(arguments_list=[]) -%}
{%- if args is mapping -%}
{%- for key, value in args | items -%}
{%- set ns.arguments_list = ns.arguments_list + [key ~ '=' ~ (value | tojson)] -%}
{%- endfor -%}
{%- endif -%}
{{- tool_call['function']['name'] ~ '(' ~ (ns.arguments_list | join(', ')) ~ ')' -}}
{%- if not loop.last -%}{{- '
' -}}{%- endif -%}
{%- else -%}
{{- tool_call -}}
{%- endif -%}
{%- endfor -%}
{{- '</function_calls>' -}}
{%- endif -%}
{%- if not loop.last -%}
{{- '<|im_end|>
' -}}
{%- else -%}
{{- eos_token if eos_token is defined and eos_token is not none and eos_token | length > 0 else '<|im_end|>
' -}}
{%- endif -%}
{%- elif message['role'] == 'environment' or message['role'] == 'tool' -%}
{{- '<|im_start|>environment
' ~ (message['content'] if message['content'] is string else '') ~ '<|im_end|>
' -}}
{%- endif -%}
{%- if loop.last and add_generation_prompt -%}
{{- '<|im_start|>assistant
' -}}
{%- endif -%}
{%- endfor -%})JINJA";

struct chat_template_vocab_caps {
    bool has_im_start      = false;
    bool has_im_end        = false;
    bool has_think         = false;
    bool has_think_end     = false;
    bool has_tool_call     = false;
    bool has_tool_call_end = false;
    bool has_tool_resp     = false;
    bool has_tool_resp_end = false;
};

inline bool has_exact_vocab_token(const llama_vocab * vocab, const char * token) {
    if (vocab == nullptr || token == nullptr || token[0] == '\0') {
        return false;
    }
    const auto toks = common_tokenize(vocab, token, false, true);
    if (toks.size() != 1) {
        return false;
    }
    return common_token_to_piece(vocab, toks[0], true) == token;
}

inline chat_template_vocab_caps probe_vocab_caps(const llama_vocab * vocab) {
    chat_template_vocab_caps c;
    c.has_im_start      = has_exact_vocab_token(vocab, "<|im_start|>");
    c.has_im_end        = has_exact_vocab_token(vocab, "<|im_end|>");
    c.has_think         = has_exact_vocab_token(vocab, "<think>");
    c.has_think_end     = has_exact_vocab_token(vocab, "</think>");
    c.has_tool_call     = has_exact_vocab_token(vocab, "<tool_call>");
    c.has_tool_call_end = has_exact_vocab_token(vocab, "</tool_call>");
    c.has_tool_resp     = has_exact_vocab_token(vocab, "<tool_response>");
    c.has_tool_resp_end = has_exact_vocab_token(vocab, "</tool_response>");
    return c;
}

// is_smollm3_xml_tools_only_template detects HuggingFaceTB's original SmolLM3
// Jinja template that guards tool definitions behind "xml_tools" rather than
// OpenAI's standard "tools" variable and omits assistant tool_calls rendering.
inline bool is_smollm3_xml_tools_only_template(const std::string & arch, const std::string & src) {
    if (src.empty()) {
        return false;
    }
    const bool mentions_xml_tools = src.find("xml_tools") != std::string::npos;
    const bool has_tool_call_tag  = src.find("<tool_call>") != std::string::npos;
    const bool has_tool_calls_var = src.find("tool_calls") != std::string::npos;
    if (arch == "smollm3" && mentions_xml_tools && has_tool_call_tag && !has_tool_calls_var) {
        return true;
    }
    if (mentions_xml_tools && has_tool_call_tag && !has_tool_calls_var &&
        src.find("if xml_tools or python_tools") != std::string::npos) {
        return true;
    }
    return false;
}

// is_olmo3_function_calls_template detects AllenAI Olmo 3 / Unsloth Olmo 3
// templates using <functions>...</functions> and Python-style
// <function_calls>name(arg="val")</function_calls> with environment tool turns.
inline bool is_olmo3_function_calls_template(const std::string & arch, const std::string & src) {
    if (src.empty()) {
        return false;
    }
    const bool has_functions = src.find("<functions>") != std::string::npos &&
                               src.find("</functions>") != std::string::npos;
    const bool has_func_calls = src.find("<function_calls>") != std::string::npos &&
                                src.find("</function_calls>") != std::string::npos;
    if (!has_functions || !has_func_calls) {
        return false;
    }
    if (src.find("DSML") != std::string::npos || src.find("<atem:function_calls>") != std::string::npos) {
        return false;
    }
    if (arch == "olmo2" || arch == "olmo3") {
        return true;
    }
    return src.find("<|im_start|>environment") != std::string::npos;
}

// is_functiongemma_template detects Google's FunctionGemma chat template
// using <start_function_declaration>/<end_function_declaration>,
// <start_function_call>call:name{arg:<escape>val<escape>}<end_function_call>,
// and <start_function_response>/<end_function_response>.
inline bool is_functiongemma_template(const std::string & src) {
    if (src.empty()) {
        return false;
    }
    return src.find("<start_function_declaration>") != std::string::npos &&
           src.find("<end_function_declaration>") != std::string::npos &&
           src.find("<start_function_call>") != std::string::npos &&
           src.find("<end_function_call>") != std::string::npos &&
           src.find("<escape>") != std::string::npos;
}

// requires_strict_role_alternation detects templates (such as Ministral 3 /
// Mistral Large 3) that throw a Jinja exception when two non-tool messages of
// the same role appear consecutively after the optional leading system prompt.
inline bool requires_strict_role_alternation(const std::string & src) {
    return src.find("conversation roles must alternate") != std::string::npos;
}

// has_corrupted_autoparser_grammar detects leaked llama.cpp differential
// autoparser probe sentinels inside a compiled GBNF grammar. Catching these
// fails closed instead of letting jump-forward force synthetic placeholder
// tokens (e.g. "XXXX") into tool arguments.
inline bool has_corrupted_autoparser_grammar(const std::string & grammar) {
    if (grammar.empty()) {
        return false;
    }
    return grammar.find("FFF_FIRST_FUN_F") != std::string::npos ||
           grammar.find("SSS_SECOND_FUN_S") != std::string::npos ||
           grammar.find("AA_ARG_FST_AA") != std::string::npos ||
           grammar.find("BB_ARG_SND_BB") != std::string::npos;
}

inline bool is_plain_text_chat_msg(const common_chat_msg & m) {
    return m.content_parts.empty() && m.tool_calls.empty() && m.reasoning_content.empty() &&
           m.tool_name.empty() && m.tool_call_id.empty() && m.extra_json.empty();
}

// normalize_chat_messages_for_template applies minimal lossless message
// normalization before Jinja rendering:
//   1. Coalesces multiple leading plain-text system/developer messages into one
//      (required by templates such as Qwen 3.5, Bonsai-2, and Mistral 3).
//   2. For strict-alternation templates (Mistral 3), coalesces consecutive
//      plain-text user messages or consecutive plain-text non-tool assistant
//      messages with a blank line.
//   3. Backfills missing role="tool" message names from the matching preceding
//      assistant tool_call_id (OpenAI treats tool message `name` as optional,
//      while FunctionGemma requires it for `<start_function_response>response:<name>`).
inline void normalize_chat_messages_for_template(const std::string & tmpl_src,
                                                 std::vector<common_chat_msg> & messages) {
    if (messages.size() < 2) {
        return;
    }
    const bool strict_alt = requires_strict_role_alternation(tmpl_src);
    std::vector<common_chat_msg> out;
    out.reserve(messages.size());
    std::unordered_map<std::string, std::string> call_id_to_name;

    bool in_leading_system = true;
    for (auto & msg : messages) {
        const bool is_sys = (msg.role == "system" || msg.role == "developer");
        if (!is_sys) {
            in_leading_system = false;
        }
        if (msg.role == "assistant") {
            for (const auto & tc : msg.tool_calls) {
                if (!tc.id.empty() && !tc.name.empty()) {
                    call_id_to_name[tc.id] = tc.name;
                }
            }
        } else if (msg.role == "tool" && msg.tool_name.empty() && !msg.tool_call_id.empty()) {
            const auto it = call_id_to_name.find(msg.tool_call_id);
            if (it != call_id_to_name.end()) {
                msg.tool_name = it->second;
            }
        }
        if (in_leading_system && !out.empty() &&
            (out.back().role == "system" || out.back().role == "developer") &&
            is_plain_text_chat_msg(out.back()) && is_plain_text_chat_msg(msg)) {
            if (!out.back().content.empty() && !msg.content.empty()) {
                out.back().content += "\n\n";
            }
            out.back().content += msg.content;
            continue;
        }
        if (strict_alt && !out.empty() && out.back().role == msg.role &&
            (msg.role == "user" || msg.role == "assistant") &&
            is_plain_text_chat_msg(out.back()) && is_plain_text_chat_msg(msg)) {
            if (!out.back().content.empty() && !msg.content.empty()) {
                out.back().content += "\n\n";
            }
            out.back().content += msg.content;
            continue;
        }
        out.push_back(std::move(msg));
    }
    messages = std::move(out);
}

inline common_peg_parser build_python_or_json_value(common_chat_peg_builder & p) {
    return p.rule("python-or-json-value", [&p]() {
        auto ws    = p.space();
        auto value = build_python_or_json_value(p);

        auto member  = p.sequence({ p.python_string(), ws, p.literal(":"), ws, value });
        auto members = p.sequence({ member, p.zero_or_more(p.sequence({ ws, p.literal(","), ws, member })) });
        auto dict    = p.rule("python-or-json-dict", [&]() {
            return p.sequence({ p.literal("{"), ws, p.choice({ p.literal("}"), p.sequence({ members, ws, p.literal("}") }) }), ws });
        });

        auto elements = p.sequence({ value, p.zero_or_more(p.sequence({ p.literal(","), ws, value })) });
        auto array    = p.rule("python-or-json-array", [&]() {
            return p.sequence({ p.literal("["), ws, p.choice({ p.literal("]"), p.sequence({ elements, ws, p.literal("]") }) }), ws });
        });

        return p.choice({ dict, array, p.python_string(), p.python_number(),
                          p.python_bool(), p.python_null(), p.json_bool(), p.json_null() });
    });
}

// build_olmo3_chat_params renders Olmo 3 prompts through llama.cpp's template
// engine (preserving input-part boundaries) and attaches a native PEG parser
// and grammar for Python-style <function_calls>name(arg="val")</function_calls>.
inline common_chat_params build_olmo3_chat_params(const common_chat_templates * tmpls,
                                                  const common_chat_templates_inputs & inputs) {
    common_chat_templates_inputs render_inputs = inputs;
    render_inputs.force_pure_content           = true;
    render_inputs.grammar                      = "";
    render_inputs.json_schema                  = "";
    common_chat_params data                    = common_chat_templates_apply(tmpls, render_inputs);

    const std::string TOOL_CALL_START = "<function_calls>";
    const std::string TOOL_CALL_END   = "</function_calls>";
    const std::string TOOL_LIST_START = "<functions>";
    const std::string TOOL_LIST_END   = "</functions>";
    const std::string THINK_START     = "<think>";
    const std::string THINK_END       = "</think>";

    const std::string tmpl_src        = common_chat_templates_source(tmpls);
    const bool has_think              = tmpl_src.find(THINK_START) != std::string::npos &&
                                        tmpl_src.find(THINK_END) != std::string::npos;
    const bool extract_reasoning      = has_think && inputs.reasoning_format != COMMON_REASONING_FORMAT_NONE;
    const common_json tools_json      = common_chat_tools_to_json_oaicompat(inputs.tools);
    const bool has_response_format    = !inputs.json_schema.empty();
    const common_json response_schema = has_response_format ? common_json::parse(inputs.json_schema) : common_json();

    size_t allowed_tools = 0;
    if (tools_json.is_array() && !tools_json.empty() && !inputs.tool_choice.is_none()) {
        common_chat_foreach_tool(tools_json, inputs.tool_choice, [&](size_t, const common_json &) {
            allowed_tools++;
        });
    }
    const bool has_tools         = allowed_tools > 0;
    const bool require_tool_call = has_tools && (inputs.tool_choice.is_required() || !inputs.tool_choice.allowed.empty());
    const bool include_grammar   = has_response_format || has_tools;

    data.format            = COMMON_CHAT_FORMAT_PEG_NATIVE;
    data.supports_thinking = has_think;
    data.preserved_tokens  = { TOOL_CALL_START, TOOL_CALL_END, TOOL_LIST_START, TOOL_LIST_END };
    if (has_think) {
        data.preserved_tokens.push_back(THINK_START);
        data.preserved_tokens.push_back(THINK_END);
        data.thinking_start_tag = THINK_START;
        data.thinking_end_tags  = { THINK_END };
    }
    data.message_delimiters.add(COMMON_CHAT_ROLE_ASSISTANT, "<|im_start|>assistant\n");
    data.message_delimiters.add(COMMON_CHAT_ROLE_USER, "<|im_start|>user\n");

    data.parser = build_chat_peg_parser([&](common_chat_peg_builder & p) {
        auto gen_prompt = p.literal(data.generation_prompt);
        auto end        = p.end();

        auto reasoning = p.eps();
        if (extract_reasoning) {
            reasoning = p.optional(p.literal(THINK_START) + p.reasoning(p.until(THINK_END)) + p.literal(THINK_END) + p.space());
        }

        if (!has_tools) {
            if (has_response_format) {
                return gen_prompt + reasoning +
                       p.content(p.schema(p.json(), "response-format-schema", response_schema)) + end;
            }
            return gen_prompt + reasoning + p.content(p.rest()) + end;
        }

        auto string_value_parser = p.tool_arg_value(p.choice({
            p.literal("\"") + p.string_content('"') + p.literal("\""),
            p.literal("'") + p.string_content('\'') + p.literal("'")
        }));
        auto bool_value_parser   = p.tool_arg_value(p.choice({ p.python_bool(), p.json_bool() }));
        auto number_value_parser = p.tool_arg_value(p.python_number());
        auto any_value_parser    = p.tool_arg_value(build_python_or_json_value(p));

        auto tool_choices = p.choice();
        common_chat_foreach_tool(tools_json, inputs.tool_choice, [&](size_t idx, const common_json & tool_def) {
            if (!tool_def.contains("function")) {
                return;
            }
            const auto & function = tool_def.at("function");
            const std::string name = function.at("name").get<std::string>();
            const common_json params = common_chat_tool_parameters(function);

            auto args = p.eps();
            if (params.contains("properties") && params.at("properties").is_object() && !params.at("properties").empty()) {
                auto arg_choice = p.choice();
                for (const auto & el : params.at("properties").items()) {
                    const std::string & prop_name = el.key();
                    const auto & prop_def         = el.value();

                    std::string prop_type;
                    if (prop_def.is_object() && prop_def.contains("type") && prop_def.at("type").is_string()) {
                        prop_type = prop_def.at("type").get<std::string>();
                    }
                    common_peg_parser val_parser = any_value_parser;
                    if (prop_type == "string") {
                        val_parser = string_value_parser;
                    } else if (prop_type == "boolean") {
                        val_parser = bool_value_parser;
                    } else if (prop_type == "integer" || prop_type == "number") {
                        val_parser = number_value_parser;
                    }

                    auto arg_rule = p.tool_arg(
                        p.tool_arg_open(p.tool_arg_name(p.literal(prop_name)) + p.literal("=")) +
                        val_parser +
                        p.tool_arg_close(p.eps())
                    );
                    arg_choice |= arg_rule;
                }

                bool has_required = params.contains("required") && params.at("required").is_array() && !params.at("required").empty();
                auto non_empty_args = arg_choice + p.zero_or_more(p.literal(",") + p.space() + arg_choice);
                args = has_required ? non_empty_args : p.optional(non_empty_args);
            }

            auto tool_parser = p.tool(
                p.tool_open(p.tool_name(p.literal(name)) + p.literal("(")) +
                p.space() + p.tool_args(args) + p.space() +
                p.tool_close(p.literal(")"))
            );
            tool_choices |= p.rule("tool-" + std::to_string(idx), tool_parser);
        });

        auto calls = inputs.parallel_tool_calls
            ? p.one_or_more(tool_choices + p.space())
            : (tool_choices + p.space());

        auto tool_section = p.trigger_rule(
            "tool-call",
            p.literal(TOOL_CALL_START) + p.space() + calls + p.literal(TOOL_CALL_END)
        );

        if (require_tool_call) {
            return gen_prompt + reasoning + tool_section + p.space() + end;
        }
        return gen_prompt + reasoning + p.content(p.until(TOOL_CALL_START)) +
               p.optional(tool_section + p.space()) + end;
    });

    if (include_grammar) {
        data.grammar_lazy = !(has_response_format || require_tool_call);
        data.grammar      = build_grammar([&](const common_grammar_builder & builder) {
            data.parser.build_grammar(builder, data.grammar_lazy);
        });
        if (data.grammar_lazy) {
            data.grammar_triggers = {
                { COMMON_GRAMMAR_TRIGGER_TYPE_WORD, TOOL_CALL_START }
            };
        }
    }

    return data;
}

// build_functiongemma_chat_params renders FunctionGemma prompts through
// llama.cpp's template engine (preserving <start_of_turn>developer and
// <start_function_declaration> blocks) and attaches a native PEG parser and
// grammar mapped via common_chat_peg_gemma4_mapper for
// <start_function_call>call:name{k:<escape>v<escape>}<end_function_call>.
inline common_chat_params build_functiongemma_chat_params(const common_chat_templates * tmpls,
                                                          const llama_vocab * vocab,
                                                          const common_chat_templates_inputs & inputs) {
    common_chat_templates_inputs render_inputs = inputs;
    render_inputs.force_pure_content           = true;
    render_inputs.grammar                      = "";
    render_inputs.json_schema                  = "";
    common_chat_params data                    = common_chat_templates_apply(tmpls, render_inputs);

    using gemma4 = common_chat_peg_gemma4_mapper;

    const std::string TOOL_CALL_START = "<start_function_call>";
    const std::string TOOL_CALL_END   = "<end_function_call>";
    const std::string TOOL_RESP_START = "<start_function_response>";
    const std::string ESCAPE_DELIM    = "<escape>";

    const common_json tools_json      = common_chat_tools_to_json_oaicompat(inputs.tools);
    const bool has_response_format    = !inputs.json_schema.empty();
    const common_json response_schema = has_response_format ? common_json::parse(inputs.json_schema) : common_json();

    size_t allowed_tools = 0;
    if (tools_json.is_array() && !tools_json.empty() && !inputs.tool_choice.is_none()) {
        common_chat_foreach_tool(tools_json, inputs.tool_choice, [&](size_t, const common_json &) {
            allowed_tools++;
        });
    }
    const bool has_tools         = allowed_tools > 0;
    const bool require_tool_call = has_tools && (inputs.tool_choice.is_required() || !inputs.tool_choice.allowed.empty());
    const bool include_grammar   = has_response_format || has_tools;

    data.format            = COMMON_CHAT_FORMAT_PEG_GEMMA4;
    data.supports_thinking = false;
    data.additional_stops  = { TOOL_RESP_START };
    data.preserved_tokens  = {
        "<start_function_declaration>",
        "<end_function_declaration>",
        TOOL_CALL_START,
        TOOL_CALL_END,
        TOOL_RESP_START,
        "<end_function_response>",
        ESCAPE_DELIM,
    };
    data.message_delimiters.add(COMMON_CHAT_ROLE_USER, "<start_of_turn>user\n");
    data.message_delimiters.add(COMMON_CHAT_ROLE_ASSISTANT, "<start_of_turn>model\n");

    const common_peg_tokens specials = vocab != nullptr ? common_peg_tokens(vocab) : common_peg_tokens();
    data.parser = build_chat_peg_parser(specials, [&](common_chat_peg_builder & p) {
        auto tok = [&](const std::string & s) -> common_peg_parser {
            return vocab != nullptr ? p.token(s) : p.literal(s);
        };
        auto gen_prompt = p.optional(p.literal(data.generation_prompt));
        auto end        = p.end();

        if (has_response_format) {
            return gen_prompt +
                   p.content(p.schema(p.json(), "response-format-schema", response_schema)) + end;
        }
        if (!has_tools) {
            return gen_prompt + p.content(p.rest()) + end;
        }

        auto string_delim = tok(ESCAPE_DELIM);
        auto call_start   = tok(TOOL_CALL_START);
        auto call_end     = tok(TOOL_CALL_END);
        auto resp_start   = tok(TOOL_RESP_START);

        p.rule("gemma4-string", p.tag(gemma4::STRING, string_delim + p.tag(gemma4::STRING_CONTENT, p.until(string_delim)) + string_delim));
        p.rule("gemma4-bool", p.tag(gemma4::BOOL, p.json_bool()));
        p.rule("gemma4-null", p.tag(gemma4::NULL_, p.json_null()));
        p.rule("gemma4-number", p.tag(gemma4::NUMBER, p.json_number()));

        p.rule("gemma4-dict-key", p.tag(gemma4::DICT_KEY, p.choice({
            string_delim + p.tag(gemma4::DICT_KEY_NAME, p.until(string_delim)) + string_delim,
            p.literal("\"") + p.tag(gemma4::DICT_KEY_NAME, p.chars("[^\"]", 1, -1)) + p.literal("\""),
            p.literal("'") + p.tag(gemma4::DICT_KEY_NAME, p.chars("[^']", 1, -1)) + p.literal("'"),
            p.tag(gemma4::DICT_KEY_NAME, p.chars("[^:}, \t\r\n]", 1, -1)),
        }) + p.literal(":")));

        p.rule("gemma4-dict-kv", p.tag(gemma4::DICT_KV, p.ref("gemma4-dict-key") + p.space() + p.ref("gemma4-value")));

        p.rule("gemma4-dict", [&]() {
            auto ws      = p.space();
            auto member  = p.ref("gemma4-dict-kv");
            auto members = p.sequence({ member, p.zero_or_more(p.sequence({ p.literal(","), ws, member })) });
            return p.tag(gemma4::DICT, p.sequence({
                p.literal("{"), ws,
                p.choice({ p.literal("}"), p.sequence({ members, ws, p.literal("}") }) }),
            }));
        });

        p.rule("gemma4-array", [&]() {
            auto ws       = p.space();
            auto value    = p.ref("gemma4-value");
            auto elements = p.sequence({ value, p.zero_or_more(p.sequence({ p.literal(","), ws, value })) });
            return p.tag(gemma4::ARRAY, p.sequence({
                p.literal("["), ws,
                p.choice({ p.literal("]"), p.sequence({ elements, ws, p.literal("]") }) }),
            }));
        });

        p.rule("gemma4-value", [&]() {
            return p.choice({
                p.ref("gemma4-string"), p.ref("gemma4-dict"), p.ref("gemma4-array"),
                p.ref("gemma4-number"), p.ref("gemma4-bool"), p.ref("gemma4-null"),
            });
        });

        auto tool_choices = p.choice();
        common_chat_foreach_tool(tools_json, inputs.tool_choice, [&](size_t idx, const common_json & tool_def) {
            if (!tool_def.contains("function")) {
                return;
            }
            const auto & function  = tool_def.at("function");
            const std::string name = function.at("name").get<std::string>();
            const common_json params = common_chat_tool_parameters(function);

            auto args_rule = p.ref("gemma4-dict");
            if (params.contains("properties") && params.at("properties").is_object()) {
                const auto & props = params.at("properties");
                if (props.empty()) {
                    args_rule = p.rule("tool-" + std::to_string(idx) + "-args",
                                       p.tag(gemma4::DICT, p.literal("{") + p.space() + p.literal("}")));
                } else {
                    auto prop_kv_choice = p.choice();
                    for (const auto & el : props.items()) {
                        const std::string & prop_name = el.key();
                        const auto & prop_def         = el.value();
                        std::string prop_type;
                        if (prop_def.is_object() && prop_def.contains("type") && prop_def.at("type").is_string()) {
                            prop_type = prop_def.at("type").get<std::string>();
                        }
                        common_peg_parser val_parser = p.ref("gemma4-value");
                        if (prop_type == "string") {
                            val_parser = p.ref("gemma4-string");
                        } else if (prop_type == "boolean") {
                            val_parser = p.ref("gemma4-bool");
                        } else if (prop_type == "integer" || prop_type == "number") {
                            val_parser = p.ref("gemma4-number");
                        } else if (prop_type == "array") {
                            val_parser = p.ref("gemma4-array");
                        } else if (prop_type == "object") {
                            val_parser = p.ref("gemma4-dict");
                        }
                        auto key_parser = p.tag(gemma4::DICT_KEY, p.tag(gemma4::DICT_KEY_NAME, p.literal(prop_name)) + p.literal(":"));
                        prop_kv_choice |= p.tag(gemma4::DICT_KV, key_parser + p.space() + val_parser);
                    }
                    bool has_required = params.contains("required") && params.at("required").is_array() && !params.at("required").empty();
                    auto ws           = p.space();
                    auto non_empty    = prop_kv_choice + p.zero_or_more(p.literal(",") + ws + prop_kv_choice);
                    auto body         = has_required ? non_empty : p.optional(non_empty);
                    args_rule         = p.rule("tool-" + std::to_string(idx) + "-args",
                                               p.tag(gemma4::DICT, p.literal("{") + ws + body + ws + p.literal("}")));
                }
            }

            auto tool_parser = p.tool(p.sequence({
                p.tool_open(p.tool_name(p.literal(name)) + p.peek(p.literal("{"))),
                p.tool_args(args_rule),
            }));
            tool_choices |= p.rule("tool-" + std::to_string(idx), tool_parser);
        });

        auto call_rest  = p.literal("call:") + tool_choices + call_end;
        auto single     = p.rule("tool-call", call_start + call_rest);
        auto more       = inputs.parallel_tool_calls ? p.zero_or_more(p.space() + single) : p.eps();
        auto tail_stop  = p.optional(resp_start);
        auto tool_calls = p.trigger_rule("tool-calls", call_start + call_rest + more + p.space() + tail_stop);

        if (require_tool_call) {
            return gen_prompt + tool_calls + p.space() + end;
        }
        return gen_prompt + p.content(p.until(call_start)) +
               p.optional(tool_calls + p.space()) + end;
    });

    if (include_grammar) {
        data.grammar_lazy = !(has_response_format || require_tool_call);
        data.grammar      = build_grammar([&](const common_grammar_builder & builder) {
            data.parser.build_grammar(builder, data.grammar_lazy);
        });
        if (data.grammar_lazy) {
            data.grammar_triggers = {
                { COMMON_GRAMMAR_TRIGGER_TYPE_WORD, TOOL_CALL_START }
            };
        }
    }

    return data;
}

// chat_session wraps llama.cpp's common_chat_session while supporting custom
// specialized parsers (Olmo 3 Pythonic <function_calls>), lossless message
// normalization, and fail-closed autoparser grammar validation.
class chat_session {
  public:
    chat_session() { result_.role = "assistant"; }

    chat_session(const common_chat_templates * tmpls,
                 const llama_vocab *           vocab,
                 common_chat_templates_inputs  inputs,
                 bool                          normalize_messages = true) {
        const std::string tmpl_src = common_chat_templates_source(tmpls);
        if (normalize_messages) {
            normalize_chat_messages_for_template(tmpl_src, inputs.messages);
        }

        if (is_olmo3_function_calls_template("", tmpl_src)) {
            custom_ = true;
            auto applied = build_olmo3_chat_params(tmpls, inputs);
            init_custom(vocab, std::move(applied));
            return;
        }
        if (is_functiongemma_template(tmpl_src)) {
            custom_ = true;
            auto applied = build_functiongemma_chat_params(tmpls, vocab, inputs);
            init_custom(vocab, std::move(applied));
            return;
        }

        custom_ = false;
        native_ = common_chat_session(tmpls, vocab, inputs, {});
        if (has_corrupted_autoparser_grammar(native_.grammar())) {
            throw std::runtime_error("autoparser produced corrupted tool-call grammar");
        }
    }

    const common_chat_prompt &       prompt() const { return custom_ ? prompt_parts_ : native_.prompt(); }
    common_chat_format               format() const { return custom_ ? parser_params_.format : native_.format(); }
    const common_chat_msg &          msg() const { return custom_ ? result_ : native_.msg(); }
    const std::string &              grammar() const { return custom_ ? grammar_text_ : native_.grammar(); }
    const std::string &              generation_prompt() const { return custom_ ? generation_prompt_text_ : native_.generation_prompt(); }
    const std::vector<std::string> & additional_stops() const { return custom_ ? stops_ : native_.additional_stops(); }
    const std::string &              thinking_start_tag() const { return custom_ ? thinking_start_ : native_.thinking_start_tag(); }
    const std::vector<std::string> & thinking_end_tags() const { return custom_ ? thinking_ends_ : native_.thinking_end_tags(); }

    void apply_sampling(common_params_sampling & sampling) const {
        if (!custom_) {
            native_.apply_sampling(sampling);
            return;
        }
        if (!grammar_text_.empty()) {
            sampling.grammar = { COMMON_GRAMMAR_TYPE_TOOL_CALLS, grammar_text_ };
        } else if (sampling.grammar.type == COMMON_GRAMMAR_TYPE_OUTPUT_FORMAT) {
            sampling.grammar = {};
        }
        sampling.grammar_lazy      = grammar_lazy_;
        sampling.generation_prompt = generation_prompt_text_;
        sampling.preserved_tokens.insert(preserved_tokens_.begin(), preserved_tokens_.end());
        sampling.grammar_triggers.insert(sampling.grammar_triggers.end(), grammar_triggers_.begin(), grammar_triggers_.end());
    }

    const common_chat_msg & feed(const common_chat_input & chunk) {
        if (!custom_) {
            return native_.feed(chunk);
        }
        input_.append(chunk);
        auto parsed = common_chat_parse(input_, true, parser_params_);
        if (!parsed.empty()) {
            result_ = std::move(parsed);
        }
        return result_;
    }

    const common_chat_msg & finish(const common_chat_input & chunk = {}) {
        if (!custom_) {
            return native_.finish(chunk);
        }
        input_.append(chunk);
        auto parsed = common_chat_parse(input_, false, parser_params_);
        if (!parsed.empty()) {
            result_ = std::move(parsed);
        }
        return result_;
    }

  private:
    void init_custom(const llama_vocab * vocab, common_chat_params applied) {
        prompt_parts_           = std::move(applied.prompt);
        result_.role            = "assistant";
        grammar_text_           = std::move(applied.grammar);
        grammar_lazy_           = applied.grammar_lazy;
        stops_                  = std::move(applied.additional_stops);
        generation_prompt_text_ = applied.generation_prompt;
        thinking_start_         = std::move(applied.thinking_start_tag);
        thinking_ends_          = std::move(applied.thinking_end_tags);

        parser_params_.format = applied.format;
        parser_params_.parser = std::move(applied.parser);
        if (vocab != nullptr) {
            parser_params_.generation_prompt = common_chat_input_tokenize(vocab, applied.generation_prompt);
            common_params_sampling resolved;
            resolved.grammar_lazy = applied.grammar_lazy;
            common_sampling_add_preserved_tokens(resolved, vocab, applied.preserved_tokens);
            common_sampling_add_grammar_triggers(resolved, vocab, std::move(applied.grammar_triggers));
            preserved_tokens_ = std::move(resolved.preserved_tokens);
            grammar_triggers_ = std::move(resolved.grammar_triggers);
        } else {
            parser_params_.generation_prompt = common_chat_input(applied.generation_prompt);
            grammar_triggers_                = std::move(applied.grammar_triggers);
        }
    }

    bool                                custom_ = false;
    common_chat_session                 native_;
    common_chat_prompt                  prompt_parts_;
    std::string                         grammar_text_;
    bool                                grammar_lazy_ = false;
    std::vector<common_grammar_trigger> grammar_triggers_;
    std::set<llama_token>               preserved_tokens_;
    std::vector<std::string>            stops_;
    std::string                         generation_prompt_text_;
    std::string                         thinking_start_;
    std::vector<std::string>            thinking_ends_;
    common_chat_parser_params           parser_params_;
    common_chat_input                   input_;
    common_chat_msg                     result_;
};

// patch_functiongemma_tool_response_template replaces FunctionGemma's strict
// missing-name exception on string tool responses with a fallback to
// tool_call_id/'tool'. Without this fallback, llama.cpp's jinja::caps_get()
// tool-call capability probe (which omits `name` on role="tool") aborts with an
// exception, leaving supports_object_arguments=false and causing llama.cpp to
// pass raw JSON strings into FunctionGemma's broken string-arguments branch
// (`call:fn{                    {"k":"v"}}`) on every multi-turn conversation.
inline std::string patch_functiongemma_tool_response_template(const std::string & src) {
    if (!is_functiongemma_template(src)) {
        return "";
    }
    const std::string needle = R"({{ raise_exception("Invalid tool response: 'name' must be provided.") }})";
    const size_t pos = src.find(needle);
    if (pos == std::string::npos) {
        return "";
    }
    const std::string replacement =
        "{{ '<start_function_response>response:' + "
        "((message['tool_call_id'] if 'tool_call_id' in message and message['tool_call_id'] else 'tool') | trim) + "
        "'{value:' + format_argument(message['content'], escape_keys=False) + '}<end_function_response>' }}";
    std::string patched = src;
    patched.replace(pos, needle.size(), replacement);
    return patched;
}

// resolve_chat_template_override returns a Jinja template override when a GGUF
// omits tokenizer.chat_template or embeds a known non-standard tool template,
// or "" when the model's embedded template should be used verbatim.
inline std::string resolve_chat_template_override(const std::string & arch,
                                                  const std::string & default_tmpl,
                                                  const std::string & tool_use_tmpl,
                                                  const chat_template_vocab_caps & caps) {
    if (default_tmpl.empty() && tool_use_tmpl.empty()) {
        if ((arch == "nemotron_h" || arch == "nemotron_h_moe") &&
            caps.has_im_start && caps.has_im_end &&
            caps.has_think && caps.has_think_end &&
            caps.has_tool_call && caps.has_tool_call_end &&
            caps.has_tool_resp && caps.has_tool_resp_end) {
            return kNemotron3NanoTemplate;
        }
        if (caps.has_im_start && caps.has_im_end &&
            caps.has_tool_call && caps.has_tool_call_end) {
            return kChatMLToolCallTemplate;
        }
        return "";
    }
    if (tool_use_tmpl.empty() && is_smollm3_xml_tools_only_template(arch, default_tmpl)) {
        return kSmolLM3ToolTemplate;
    }
    if (tool_use_tmpl.empty() && is_olmo3_function_calls_template(arch, default_tmpl)) {
        return kOlmo3ToolTemplate;
    }
    if (tool_use_tmpl.empty()) {
        if (std::string fg = patch_functiongemma_tool_response_template(default_tmpl); !fg.empty()) {
            return fg;
        }
    }
    return "";
}

inline std::string resolve_model_chat_template_override(const llama_model * model) {
    if (model == nullptr) {
        return "";
    }
    char arch_buf[128] = {0};
    const int32_t arch_n = llama_model_meta_val_str(model, "general.architecture", arch_buf, sizeof(arch_buf));
    const std::string arch = arch_n > 0 ? std::string(arch_buf) : "";

    const char * raw_default  = llama_model_chat_template(model, nullptr);
    const char * raw_tool_use = llama_model_chat_template(model, "tool_use");
    const std::string default_tmpl  = raw_default != nullptr ? std::string(raw_default) : "";
    const std::string tool_use_tmpl = raw_tool_use != nullptr ? std::string(raw_tool_use) : "";

    return resolve_chat_template_override(arch, default_tmpl, tool_use_tmpl, probe_vocab_caps(llama_model_get_vocab(model)));
}

} // namespace ztde

#endif
