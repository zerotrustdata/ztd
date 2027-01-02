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
    int32_t      n_ctx;        // 0 = model default (shared across all n_slots)
    int32_t      n_batch;      // 0 = 2048
    int32_t      n_threads;    // 0 = hardware default
    int32_t      n_gpu_layers; // -1 = all
    int32_t      quiet;        // suppress llama.cpp logging
    int32_t      n_slots;      // resident conversation slots in unified KV cache (0 = 1)
    int32_t      swa_full;     // keep full KV for sliding-window layers in live VRAM
    int32_t      flash_attn;   // -1 auto, 0 off, 1 on
    const char * cache_type_k; // ggml type name (""/NULL = f16)
    const char * cache_type_v; // ggml type name (""/NULL = f16)
} ztde_model_params;

typedef struct ztde_gen_params {
    const char *    messages_json;        // OpenAI chat messages array
    const char *    tools_json;           // OpenAI tools array, already compiled by policy ("" = none)
    const char *    tool_choice_json;     // OpenAI tool_choice as JSON ("\"auto\"", {...})
    const char *    stop_json;            // JSON string array of extra stop sequences ("" = none)
    const char *    json_schema;          // optional JSON Schema for structured output ("" = none)
    int32_t         parallel_tool_calls;
    int32_t         max_tokens;           // <= 0 = until EOG or context end
    float           temperature;          // < 0 = default
    float           top_p;                // < 0 = default
    int32_t         top_k;                // < 0 = default
    float           min_p;                // < 0 = default
    uint32_t        seed;                 // 0xFFFFFFFF = random
    int32_t         enable_thinking;      // -1 = template default, 0 = off, 1 = on
    int32_t         reasoning_budget_tokens; // < 0 = unlimited, >= 0 = max generated reasoning tokens before forcing close
    const char *    reasoning_budget_message; // optional text prepended before forced close tag (""/NULL = none)
    const int32_t * logit_bias_tokens;    // OpenAI logit_bias, n_logit_bias entries
    const float *   logit_bias_values;
    int32_t         n_logit_bias;
    const char *    deny_literals_json;   // JSON string array of secret literals suppressed at decode ("" = none)
    // Append-only history: transcript of the previous request (prompt + reply)
    // and messages_json with append_sentinel at the start of the first new
    // message after the reply; append_anchor is the tail of the reply's raw
    // generated text.
    const int32_t * append_tokens;
    int32_t         n_append;
    const char *    append_messages_json;
    const char *    append_sentinel;
    const char *    append_anchor;
} ztde_gen_params;

// Model lifecycle.
ztde_model * ztde_model_load(const ztde_model_params * p, char ** err);
void         ztde_model_free(ztde_model * m);
// Queries live free and total memory (in bytes) across the selected GPU
// offload devices (or all GPU/IGPU devices when devices is empty/NULL).
// Returns 1 when at least one GPU device reports memory, 0 on CPU-only or
// "none" device selection.
int32_t      ztde_device_memory(const char * devices, uint64_t * free_bytes, uint64_t * total_bytes);
char *       ztde_model_info(ztde_model * m); // JSON
// Reports KV-cache prefix reuse constraints: swa_window (>0 for sliding-window
// architectures such as Gemma 4) and exact_only (1 for recurrent/hybrid models).
void         ztde_model_cache_caps(ztde_model * m, int32_t * swa_window, int32_t * exact_only);

// Native System One decision scoring (logit-head decision models such as
// pplx-decider / tev1, openjev, lev, nimble, granite-switch,
// nvidia-nemotron-decision).
// ztde_model_supports_decision returns 1 if m supports decision scoring, 0 otherwise.
// ztde_model_decide evaluates request_json ({"model","state","questions"}) in-process
// with shared-prefix KV reuse (for causal models) or single-ubatch bidirectional
// scoring (for non-causal models such as Nemotron Decision) and sets *response_json
// (freed with ztde_str_free).
// Return codes: 0 = ok, -1 = unsupported model, -2 = invalid request,
// -3 = runtime decode error, -4 = prompt exceeds context/batch limit.
#define ZTDE_DECIDE_ERR_CONTEXT_OVERFLOW (-4)

int32_t      ztde_model_supports_decision(ztde_model * m);
int32_t      ztde_model_decide(ztde_model * m, const char * model_name, const char * request_json,
                               char ** response_json, char ** err);

// Typed error categories returned by ztde_gen_prepare and ztde_gen_begin so
// Go callers classify failures without matching rendered error strings.
#define ZTDE_ERR_OK               0
#define ZTDE_ERR_OTHER            1
#define ZTDE_ERR_CHAT_TEMPLATE    2
#define ZTDE_ERR_GRAMMAR          3
#define ZTDE_ERR_CONTEXT_OVERFLOW 4

// Generation. One generation per model at a time; the caller serializes.
// prepare renders the template and builds the tool-call grammar; begin
// initializes the sampler (optionally with a narrowed grammar, which must
// admit a subset of the prepared one), tokenizes the prompt (append-only
// when requested), and with segments != 0 locates system and tools boundaries.
ztde_gen * ztde_gen_prepare(ztde_model * m, const ztde_gen_params * p, int32_t * err_code, char ** err);
int32_t    ztde_gen_begin(ztde_gen * g, const char * grammar_override, int32_t jump_forward, int32_t segments,
                          int32_t * err_code, char ** err);

// Prompt tokens after begin (owned by g).
int32_t ztde_gen_prompt_tokens(ztde_gen * g, const int32_t ** out);
// Segment boundaries and append-only status as JSON.
char *  ztde_gen_prompt_info(ztde_gen * g);
// Selects the KV slot the generation runs in (default 0).
int32_t ztde_gen_set_seq(ztde_gen * g, int32_t seq);
// Decodes the prompt tokens the slot does not already hold. Returns 0, -1 on
// error, or -2 when the KV cache is full: free another slot and call again.
int32_t ztde_gen_prefill(ztde_gen * g, char ** err);

// Samples, accepts, and decodes one token. Returns 0 to continue, 1 when the
// generation ended (EOG, stop string, max_tokens, or context full), -1 on
// error (*err set), or -2 when the KV cache is full: free another slot and
// call again (the sampled token is retained). *piece receives the token text.
int32_t ztde_gen_step(ztde_gen * g, char ** piece, char ** err);
// Completion tokens accepted so far (EOG excluded) and their raw text.
int32_t ztde_gen_generated(ztde_gen * g, const int32_t ** out);
char *  ztde_gen_text(ztde_gen * g);

// Current parsed assistant message as OpenAI JSON (content,
// reasoning_content, tool_calls). final != 0 runs the non-partial parse.
char * ztde_gen_msg(ztde_gen * g, int32_t final, char ** err);

// Generation facts as JSON: prompt_tokens, cached_tokens, completion_tokens,
// forced_tokens, jumps, prefill_ms, sample_ms, decode_ms, parse_ms,
// chat_format, grammar_lazy, finish_reason, append, system_end, tools_end.
char * ztde_gen_stats(ztde_gen * g);

// The tool-call grammar compiled for this generation ("" if none).
char * ztde_gen_grammar(ztde_gen * g);

void ztde_gen_free(ztde_gen * g);

// Unified KV slots. Slots share cells via ztde_seq_copy without duplicating
// KV memory. Every trim, copy, and restore enforces SWA and recurrent/hybrid
// coverage bounds so attention never reads missing KV cells.
int32_t ztde_seq_tokens(ztde_model * m, int32_t seq, const int32_t ** out);
int32_t ztde_seq_copy(ztde_model * m, int32_t src, int32_t dst, int32_t n);
void    ztde_seq_clear(ztde_model * m, int32_t seq);
int32_t ztde_seq_trim(ztde_model * m, int32_t seq, int32_t n); // returns the length kept
// Returns the earliest contiguous KV position preserved when snapshotting
// positions [start, end) of seq (end <= 0 means all), or -1 if invalid.
int32_t ztde_seq_state_min_pos(ztde_model * m, int32_t seq, int32_t start, int32_t end);
// State of positions [start, end) of seq (end <= 0 = all); dst == NULL
// returns the required byte size.
size_t  ztde_seq_snapshot(ztde_model * m, int32_t seq, int32_t start, int32_t end, void * dst, size_t size);
// Loads a serialized state of positions [start, n_total) covering
// tokens[0..n_total). When start > 0, seq must already hold tokens[0..start).
int32_t ztde_seq_restore(ztde_model * m, int32_t seq, const void * data, size_t size, int32_t start,
                         const int32_t * tokens, int32_t n_total, char ** err);

// Vocab token capability bits for ztde_chat_template_resolve.
#define ZTDE_VOCAB_CAP_IM_START      (1u << 0)
#define ZTDE_VOCAB_CAP_IM_END        (1u << 1)
#define ZTDE_VOCAB_CAP_THINK         (1u << 2)
#define ZTDE_VOCAB_CAP_THINK_END     (1u << 3)
#define ZTDE_VOCAB_CAP_TOOL_CALL     (1u << 4)
#define ZTDE_VOCAB_CAP_TOOL_CALL_END (1u << 5)
#define ZTDE_VOCAB_CAP_TOOL_RESP     (1u << 6)
#define ZTDE_VOCAB_CAP_TOOL_RESP_END (1u << 7)

// Resolves a chat template override from GGUF metadata and vocabulary token
// capabilities. Returns "" when the model's embedded template is used verbatim.
char * ztde_chat_template_resolve(const char * arch, const char * default_tmpl,
                                  const char * tool_use_tmpl, uint32_t vocab_caps_mask);

// Renders a prompt/grammar with tmpl_src and parses assistant_raw through
// the engine's chat session, returning JSON {prompt, generation_prompt,
// grammar, chat_format, thinking_start_tag, thinking_end_tags, message}.
char * ztde_chat_template_parse_sample(const char * tmpl_src, const char * messages_json,
                                       const char * tools_json, const char * assistant_raw,
                                       int32_t normalize_messages, int32_t parallel_tool_calls,
                                       const char * tool_choice_json, char ** err);

// Simulates llama.cpp's common_reasoning_budget state machine over synthetic
// token sequences (prefill + candidate thought tokens + post-close tail)
// without loading a GGUF file, returning JSON {emitted_tokens, forced,
// reasoning_tokens_emitted, final_state}. Used by unit tests to verify exact
// budget enforcement and zero corruption of post-thought output.
char * ztde_reasoning_budget_simulate(const int32_t * start_seq, int32_t n_start,
                                      const int32_t * end_seq, int32_t n_end,
                                      const int32_t * msg_seq, int32_t n_msg,
                                      const int32_t * prefill_seq, int32_t n_prefill,
                                      const int32_t * gen_seq, int32_t n_gen,
                                      int32_t budget_tokens, char ** err);

// Formats a Nemotron Decision state/question/options payload into its Python
// json.dumps(..., separators=(", ", ": "), ensure_ascii=False) prefix and
// suffix parts as JSON {"prefix": ..., "suffix": ...}. Used by unit tests to
// verify wire-format parity with llama.cpp server-decision without loading a GGUF.
char * ztde_nemotron_format_payload(const char * state_json, const char * instructions_json,
                                    const char * options_json, char ** err);

void ztde_str_free(char * s);

#ifdef __cplusplus
}
#endif

#endif
