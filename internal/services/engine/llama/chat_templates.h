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

#include "common.h"
#include "llama.h"

#include <string>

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
