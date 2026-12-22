// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// C ABI over llama.cpp (libllama + llama-common) for the in-process ztd
// inference engine. Every string returned by the shim is heap-allocated and
// released with ztde_str_free.

#ifndef ZTD_ENGINE_SHIM_H
#define ZTD_ENGINE_SHIM_H

#include <stddef.h>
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
// Reports KV-cache prefix reuse constraints: swa_window (>0 for sliding-window
// architectures such as Gemma 4) and exact_only (1 for recurrent/hybrid models).
void         ztde_model_cache_caps(ztde_model * m, int32_t * swa_window, int32_t * exact_only);
// Returns the smallest KV position preserved when snapshotting sequence 0,
// or -1 if the KV cache is empty or inconsistent.
int32_t      ztde_model_state_min_pos(ztde_model * m);

// Generation. One generation per model at a time; the caller serializes.
// prepare renders the template and builds the tool-call grammar; begin
// initializes the sampler (optionally with a narrowed grammar, which must
// admit a subset of the prepared one) and tokenizes the prompt; prefill
// decodes the prompt tokens not already in the KV cache.
ztde_gen * ztde_gen_prepare(ztde_model * m, const ztde_gen_params * p, char ** err);
int32_t    ztde_gen_begin(ztde_gen * g, const char * grammar_override, int32_t jump_forward, char ** err);

// Prompt tokens after begin (owned by g).
int32_t ztde_gen_prompt_tokens(ztde_gen * g, const int32_t ** out);
// Length of the reusable prompt prefix already in the KV cache (0 if none or
// if trimming the live KV cache would violate SWA/recurrent bounds).
int32_t ztde_gen_memory_prefix(ztde_gen * g);
// Loads a saved sequence state of n_total tokens whose first n_keep tokens
// equal the prompt's, verifies SWA/recurrent coverage, and trims the rest.
int32_t ztde_gen_restore(ztde_gen * g, const void * data, size_t size, int32_t n_total, int32_t n_keep, char ** err);
// Decodes the prompt tokens not already in the KV cache.
int32_t ztde_gen_prefill(ztde_gen * g, char ** err);
// Sequence state after prefill: dst == NULL returns the size.
size_t  ztde_gen_snapshot(ztde_gen * g, void * dst, size_t size);

// Tokens currently in the model's KV cache (prompt and generated) and their
// state, for saving a conversation before another request replaces it.
int32_t ztde_model_cached_tokens(ztde_model * m, const int32_t ** out);
size_t  ztde_model_snapshot(ztde_model * m, void * dst, size_t size);

// Samples, accepts, and decodes one token. Returns 0 to continue, 1 when the
// generation ended (EOG, stop string, max_tokens, or context full), -1 on
// error (*err set). *piece receives the token text (may be empty).
int32_t ztde_gen_step(ztde_gen * g, char ** piece, char ** err);

// Current parsed assistant message as OpenAI JSON (content,
// reasoning_content, tool_calls). final != 0 runs the non-partial parse.
char * ztde_gen_msg(ztde_gen * g, int32_t final, char ** err);

// Generation facts as JSON: prompt_tokens, cached_tokens, completion_tokens,
// forced_tokens, restored_tokens, jumps, prefill_ms, sample_ms, decode_ms,
// parse_ms, chat_format, grammar_lazy, finish_reason.
char * ztde_gen_stats(ztde_gen * g);

// The tool-call grammar compiled for this generation ("" if none).
char * ztde_gen_grammar(ztde_gen * g);

void ztde_gen_free(ztde_gen * g);
void ztde_str_free(char * s);

#ifdef __cplusplus
}
#endif

#endif
