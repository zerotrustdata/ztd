// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// C ABI over llama.cpp (libllama + llama-common) for the in-process ztd
// inference engine. Every string returned by the shim is heap-allocated and
// released with ztde_str_free.

#ifndef ZTD_ENGINE_SHIM_H
#define ZTD_ENGINE_SHIM_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct ztde_model ztde_model;
typedef struct ztde_gen   ztde_gen;

typedef struct ztde_model_params {
    const char * path;
    const char * devices;      // comma-separated device names, "none" for CPU, or ""/NULL for default
    int32_t      n_ctx;        // 0 = model default
    int32_t      n_batch;      // 0 = 2048
    int32_t      n_threads;    // 0 = hardware default
    int32_t      n_gpu_layers; // -1 = all
    int32_t      quiet;        // suppress llama.cpp logging
} ztde_model_params;

typedef struct ztde_gen_params {
    const char *    messages_json;       // OpenAI chat messages array
    const char *    tools_json;          // OpenAI tools array, already compiled by policy ("" = none)
    const char *    tool_choice_json;    // OpenAI tool_choice as JSON ("\"auto\"", {...})
    const char *    stop_json;           // JSON string array of extra stop sequences ("" = none)
    const char *    json_schema;         // optional JSON Schema for structured output ("" = none)
    int32_t         parallel_tool_calls;
    int32_t         max_tokens;          // <= 0 = until EOG or context end
    float           temperature;         // < 0 = default
    float           top_p;               // < 0 = default
    int32_t         top_k;               // < 0 = default
    float           min_p;               // < 0 = default
    uint32_t        seed;                // 0xFFFFFFFF = random
    int32_t         enable_thinking;     // -1 = template default, 0 = off, 1 = on
    const int32_t * logit_bias_tokens;   // OpenAI logit_bias, n_logit_bias entries
    const float *   logit_bias_values;
    int32_t         n_logit_bias;
} ztde_gen_params;

// Model lifecycle.
ztde_model * ztde_model_load(const ztde_model_params * p, char ** err);
void         ztde_model_free(ztde_model * m);
char *       ztde_model_info(ztde_model * m); // JSON

// Generation. One generation per model at a time; the caller serializes.
// prepare renders the template and builds the tool-call grammar; begin
// initializes the sampler (optionally with a narrowed grammar, which must
// admit a subset of the prepared one) and prefills the prompt.
ztde_gen * ztde_gen_prepare(ztde_model * m, const ztde_gen_params * p, char ** err);
int32_t    ztde_gen_begin(ztde_gen * g, const char * grammar_override, int32_t jump_forward, char ** err);

// Samples, accepts, and decodes one token. Returns 0 to continue, 1 when the
// generation ended (EOG, stop string, max_tokens, or context full), -1 on
// error (*err set). *piece receives the token text (may be empty).
int32_t ztde_gen_step(ztde_gen * g, char ** piece, char ** err);

// Current parsed assistant message as OpenAI JSON (content,
// reasoning_content, tool_calls). final != 0 runs the non-partial parse.
char * ztde_gen_msg(ztde_gen * g, int32_t final, char ** err);

// Generation facts as JSON: prompt_tokens, cached_tokens, completion_tokens,
// forced_tokens, jumps, prefill_ms, sample_ms, decode_ms, parse_ms,
// chat_format, grammar_lazy, finish_reason.
char * ztde_gen_stats(ztde_gen * g);

// The tool-call grammar compiled for this generation ("" if none).
char * ztde_gen_grammar(ztde_gen * g);

void ztde_gen_free(ztde_gen * g);
void ztde_str_free(char * s);

#ifdef __cplusplus
}
#endif

#endif
