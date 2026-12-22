// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build llamaengine

// Thin C ABI over llama.cpp. Prompt rendering, tool-call grammar generation,
// and incremental tool-call parsing are llama.cpp's own (common_chat_session),
// so ztd serves the exact format llama-server would for the same template; ztd
// owns which tools and argument shapes reach the template and the grammar.

#include "shim.h"

#include "chat.h"
#include "common.h"
#include "json.h"
#include "llama.h"
#include "llama-grammar.h"
#include "log.h"
#include "sampling.h"

#include <algorithm>
#include <cctype>
#include <chrono>
#include <climits>
#include <cstdlib>
#include <cstring>
#include <mutex>
#include <optional>
#include <string>
#include <vector>

namespace {

char * dup_str(const std::string & s) {
    char * out = static_cast<char *>(std::malloc(s.size() + 1));
    if (out != nullptr) {
        std::memcpy(out, s.data(), s.size());
        out[s.size()] = '\0';
    }
    return out;
}

void set_err(char ** err, const std::string & msg) {
    if (err != nullptr) {
        *err = dup_str(msg);
    }
}

void quiet_log(ggml_log_level, const char *, void *) {}

void append_utf8(std::string & out, uint32_t cp) {
    if (cp < 0x80) {
        out += static_cast<char>(cp);
    } else if (cp < 0x800) {
        out += static_cast<char>(0xC0 | (cp >> 6));
        out += static_cast<char>(0x80 | (cp & 0x3F));
    } else if (cp < 0x10000) {
        out += static_cast<char>(0xE0 | (cp >> 12));
        out += static_cast<char>(0x80 | ((cp >> 6) & 0x3F));
        out += static_cast<char>(0x80 | (cp & 0x3F));
    } else {
        out += static_cast<char>(0xF0 | (cp >> 18));
        out += static_cast<char>(0x80 | ((cp >> 12) & 0x3F));
        out += static_cast<char>(0x80 | ((cp >> 6) & 0x3F));
        out += static_cast<char>(0x80 | (cp & 0x3F));
    }
}

// mirror_grammar builds a llama_grammar identical to the one common_sampler
// builds from sp (same triggers, same generation-prompt prefill). The sampler
// keeps its grammar private; the mirror is fed the same tokens so its parse
// stacks can be read for jump-forward.
llama_grammar * mirror_grammar(const llama_vocab * vocab, const common_params_sampling & sp) {
    const std::string & gs = common_grammar_value(sp.grammar);
    if (gs.empty() || gs.compare(0, 11, "%llguidance") == 0) {
        return nullptr;
    }
    std::vector<std::string> pats;
    std::vector<llama_token> toks;
    for (const auto & tr : sp.grammar_triggers) {
        switch (tr.type) {
            case COMMON_GRAMMAR_TRIGGER_TYPE_WORD:
                pats.push_back(regex_escape(tr.value));
                break;
            case COMMON_GRAMMAR_TRIGGER_TYPE_PATTERN:
                pats.push_back(tr.value);
                break;
            case COMMON_GRAMMAR_TRIGGER_TYPE_PATTERN_FULL: {
                std::string a = "^$";
                if (!tr.value.empty()) {
                    a = (tr.value.front() != '^' ? "^" : "") + tr.value + (tr.value.back() != '$' ? "$" : "");
                }
                pats.push_back(a);
                break;
            }
            case COMMON_GRAMMAR_TRIGGER_TYPE_TOKEN:
                toks.push_back(tr.token);
                break;
            default:
                return nullptr;
        }
    }
    std::vector<const char *> pc;
    for (const auto & x : pats) {
        pc.push_back(x.c_str());
    }
    llama_grammar * gr = sp.grammar_lazy
        ? llama_grammar_init_impl(vocab, gs.c_str(), "root", true, pc.data(), pc.size(), toks.data(), toks.size())
        : llama_grammar_init_impl(vocab, gs.c_str(), "root", false, nullptr, 0, nullptr, 0);
    if (gr != nullptr && !sp.grammar_lazy && common_grammar_needs_prefill(sp.grammar) && !sp.generation_prompt.empty()) {
        try {
            auto tokens = common_tokenize(vocab, sp.generation_prompt, false, true);
            for (size_t i = 0; i < tokens.size(); i++) {
                const std::string piece = common_token_to_piece(vocab, tokens[i], true);
                if (i == 0 && !piece.empty() && std::isspace(static_cast<unsigned char>(piece[0])) &&
                    !std::isspace(static_cast<unsigned char>(sp.generation_prompt[0]))) {
                    continue;
                }
                llama_grammar_accept_impl(*gr, tokens[i]);
            }
        } catch (...) {
            llama_grammar_free_impl(gr);
            return nullptr;
        }
    }
    return gr;
}

// forced_text returns the longest string the grammar admits as the only
// continuation from its current state: every live parse stack must sit on
// the same single literal character, repeatedly. Ranges, negations, any
// optional element or a stack that may end stop the walk.
std::string forced_text(const llama_grammar * gr, size_t max_bytes) {
    if (gr == nullptr || gr->awaiting_trigger || gr->partial_utf8.n_remain != 0 || gr->stacks.empty()) {
        return "";
    }
    llama_grammar * c = llama_grammar_clone_impl(*gr);
    if (c == nullptr) {
        return "";
    }
    std::string out;
    while (out.size() < max_bytes && !c->stacks.empty()) {
        uint32_t chr = 0;
        bool forced = true;
        for (const auto & st : c->stacks) {
            if (st.empty()) {
                forced = false;
                break;
            }
            const llama_grammar_element * pos = st.back();
            if (pos->type != LLAMA_GRETYPE_CHAR || pos[1].type == LLAMA_GRETYPE_CHAR_ALT ||
                pos[1].type == LLAMA_GRETYPE_CHAR_RNG_UPPER) {
                forced = false;
                break;
            }
            if (chr == 0) {
                chr = pos->value;
            } else if (chr != pos->value) {
                forced = false;
                break;
            }
        }
        if (!forced || chr == 0) {
            break;
        }
        llama_grammar_accept(c, chr);
        append_utf8(out, chr);
    }
    llama_grammar_free_impl(c);
    return out;
}

std::once_flag backend_once;

} // namespace

struct ztde_model {
    llama_model *             model = nullptr;
    llama_context *           ctx   = nullptr;
    const llama_vocab *       vocab = nullptr;
    common_chat_templates_ptr tmpls;
    // ggml's own CPU threadpool, as llama-server attaches; without it
    // token generation falls back to per-op OpenMP regions (~2x slower).
    common_threadpools        threadpools;
    int32_t                   n_batch = 2048;
    // Tokens currently in sequence 0 of the KV cache, for prefix reuse.
    std::vector<llama_token>  cached;
};

struct ztde_gen {
    ztde_model *           m = nullptr;
    common_chat_session    session;
    common_params_sampling sparams;
    common_sampler *       smpl = nullptr;
    std::string              text;
    std::vector<std::string> extra_stops;
    int32_t                  max_tokens   = 0;
    int32_t                n_prompt     = 0;
    int32_t                n_cached     = 0;
    int32_t                n_completion = 0;
    double                 prefill_ms   = 0;
    double                 sample_ms    = 0;
    double                 decode_ms    = 0;
    double                 parse_ms     = 0;
    int32_t                n_forced     = 0;
    int32_t                n_restored   = 0;
    int32_t                n_jumps      = 0;
    bool                   jump_forward = false;
    llama_grammar *        mirror       = nullptr;
    std::vector<llama_token> prompt;
    std::string            finish_reason;
    bool                   done = false;
};

namespace {

// can_reuse_memory reports whether a KV sequence of length n_total whose
// retained window starts at pos_min can safely reuse n_keep leading tokens for
// a prompt of length n_prompt (matching llama.cpp's server_prompt::get_reuse).
bool can_reuse_memory(const ztde_model * m, llama_pos pos_min, int32_t n_total, int32_t n_keep, int32_t n_prompt) {
    if (m == nullptr || m->model == nullptr || n_keep <= 0 || n_total <= 0 || n_prompt <= 0 ||
        n_keep > n_total || n_keep > n_prompt || pos_min < 0) {
        return false;
    }
    const int32_t pos_eval = (n_keep == n_prompt) ? (n_keep - 1) : n_keep;
    if (pos_eval <= 0) {
        return false;
    }
    if (llama_model_is_recurrent(m->model) || llama_model_is_hybrid(m->model)) {
        return pos_eval == n_total;
    }
    const int32_t n_swa = llama_model_n_swa(m->model);
    if (n_swa > 0) {
        const llama_pos need_min = std::max<llama_pos>(0, static_cast<llama_pos>(pos_eval) - n_swa + 1);
        return pos_min <= need_min;
    }
    return pos_min == 0;
}

bool matches_stop(const ztde_gen * g) {
    for (const auto & stop : g->session.additional_stops()) {
        if (!stop.empty() && g->text.size() >= stop.size() &&
            g->text.compare(g->text.size() - stop.size(), stop.size(), stop) == 0) {
            return true;
        }
    }
    for (const auto & stop : g->extra_stops) {
        if (!stop.empty() && g->text.size() >= stop.size() &&
            g->text.compare(g->text.size() - stop.size(), stop.size(), stop) == 0) {
            return true;
        }
    }
    return false;
}

} // namespace

extern "C" {

ztde_model * ztde_model_load(const ztde_model_params * p, char ** err) {
    if (p == nullptr || p->path == nullptr || p->path[0] == '\0') {
        set_err(err, "model path is required");
        return nullptr;
    }
    if (p->quiet) {
        llama_log_set(quiet_log, nullptr);
        common_log_set_verbosity_thold(-1);
    }
    std::call_once(backend_once, [] { llama_backend_init(); });

    auto mp = llama_model_default_params();
    if (p->n_gpu_layers >= 0) {
        mp.n_gpu_layers = p->n_gpu_layers;
    }
    std::vector<ggml_backend_dev_t> selected_devs;
    if (p->devices != nullptr && p->devices[0] != '\0') {
        std::string dev_list(p->devices);
        if (dev_list == "none" || dev_list == "NONE" || dev_list == "None") {
            mp.n_gpu_layers = 0;
        } else {
            size_t start = 0;
            while (start <= dev_list.size()) {
                size_t comma = dev_list.find(',', start);
                std::string name = comma == std::string::npos ? dev_list.substr(start) : dev_list.substr(start, comma - start);
                if (!name.empty()) {
                    ggml_backend_dev_t dev = ggml_backend_dev_by_name(name.c_str());
                    if (dev == nullptr) {
                        set_err(err, std::string("unknown offload device: ") + name);
                        return nullptr;
                    }
                    selected_devs.push_back(dev);
                }
                if (comma == std::string::npos) {
                    break;
                }
                start = comma + 1;
            }
            if (!selected_devs.empty()) {
                selected_devs.push_back(nullptr);
                mp.devices = selected_devs.data();
            }
        }
    }
    llama_model * model = llama_model_load_from_file(p->path, mp);
    if (model == nullptr) {
        set_err(err, std::string("failed to load model: ") + p->path);
        return nullptr;
    }

    auto cp = llama_context_default_params();
    if (p->n_ctx > 0) {
        cp.n_ctx = p->n_ctx;
    }
    cp.n_batch  = p->n_batch > 0 ? p->n_batch : 2048;
    cp.n_ubatch = cp.n_batch < 512 ? cp.n_batch : 512;
    const int32_t n_threads = p->n_threads > 0 ? p->n_threads : common_cpu_get_num_math();
    cp.n_threads       = n_threads;
    cp.n_threads_batch = n_threads;
    llama_context * ctx = llama_init_from_model(model, cp);
    if (ctx == nullptr) {
        llama_model_free(model);
        set_err(err, "failed to create llama context");
        return nullptr;
    }

    auto * m = new ztde_model();
    m->model = model;
    m->ctx   = ctx;
    {
        common_params cparams;
        cparams.cpuparams.n_threads       = n_threads;
        cparams.cpuparams_batch.n_threads = n_threads;
        m->threadpools.init(ctx, cparams);
    }
    m->vocab   = llama_model_get_vocab(model);
    m->n_batch = static_cast<int32_t>(llama_n_batch(ctx));
    try {
        m->tmpls = common_chat_templates_init(model, "");
    } catch (const std::exception & e) {
        ztde_model_free(m);
        set_err(err, std::string("chat template: ") + e.what());
        return nullptr;
    }
    return m;
}

void ztde_model_free(ztde_model * m) {
    if (m == nullptr) {
        return;
    }
    m->tmpls.reset();
    if (m->ctx != nullptr) {
        llama_free(m->ctx);
        m->ctx = nullptr;
    }
    if (m->model != nullptr) {
        llama_model_free(m->model);
        m->model = nullptr;
    }
    delete m;
}

char * ztde_model_info(ztde_model * m) {
    if (m == nullptr || m->model == nullptr || m->ctx == nullptr || m->vocab == nullptr) {
        return dup_str("{}");
    }
    char desc[256] = {0};
    llama_model_desc(m->model, desc, sizeof(desc));
    auto j = common_json::object();
    j["desc"]     = std::string(desc);
    j["n_ctx"]    = static_cast<int64_t>(llama_n_ctx(m->ctx));
    j["n_params"] = static_cast<int64_t>(llama_model_n_params(m->model));
    j["n_vocab"]  = static_cast<int64_t>(llama_vocab_n_tokens(m->vocab));
    j["n_swa"]    = static_cast<int64_t>(llama_model_n_swa(m->model));
    return dup_str(j.dump());
}

void ztde_model_cache_caps(ztde_model * m, int32_t * swa_window, int32_t * exact_only) {
    if (swa_window != nullptr) {
        *swa_window = (m != nullptr && m->model != nullptr) ? llama_model_n_swa(m->model) : 0;
    }
    if (exact_only != nullptr) {
        *exact_only = (m != nullptr && m->model != nullptr &&
                       (llama_model_is_recurrent(m->model) || llama_model_is_hybrid(m->model)))
                          ? 1
                          : 0;
    }
}

int32_t ztde_model_state_min_pos(ztde_model * m) {
    if (m == nullptr || m->model == nullptr || m->ctx == nullptr || m->cached.empty()) {
        return -1;
    }
    auto * mem = llama_get_memory(m->ctx);
    const llama_pos cur_min = llama_memory_seq_pos_min(mem, 0);
    const llama_pos cur_max = llama_memory_seq_pos_max(mem, 0);
    const int32_t n_total = static_cast<int32_t>(m->cached.size());
    if (cur_min < 0 || cur_max + 1 != n_total) {
        return -1;
    }
    if (llama_model_is_recurrent(m->model) || llama_model_is_hybrid(m->model)) {
        return n_total - 1;
    }
    const int32_t n_swa = llama_model_n_swa(m->model);
    if (n_swa > 0) {
        // llama_kv_cache::state_write omits SWA-masked cells (pos <= pos_max - n_swa),
        // so the serialized SWA layers begin at max(0, n_total - n_swa).
        const llama_pos serialized_min = std::max<llama_pos>(0, static_cast<llama_pos>(n_total) - n_swa);
        return static_cast<int32_t>(std::max(cur_min, serialized_min));
    }
    return static_cast<int32_t>(cur_min);
}

ztde_gen * ztde_gen_prepare(ztde_model * m, const ztde_gen_params * p, char ** err) {
    if (m == nullptr || m->model == nullptr || m->ctx == nullptr || m->vocab == nullptr) {
        set_err(err, "model is not initialized");
        return nullptr;
    }
    if (p == nullptr || p->messages_json == nullptr || p->messages_json[0] == '\0') {
        set_err(err, "messages_json is required");
        return nullptr;
    }

    auto * g = new ztde_gen();
    g->m = m;
    try {
        common_chat_templates_inputs inputs;
        inputs.messages = common_chat_msgs_parse_oaicompat(common_json::parse(p->messages_json));
        if (p->tools_json != nullptr && p->tools_json[0] != '\0') {
            inputs.tools = common_chat_tools_parse_oaicompat(common_json::parse(p->tools_json));
        }
        const std::string tc = (p->tool_choice_json != nullptr && p->tool_choice_json[0] != '\0') ? p->tool_choice_json : "\"auto\"";
        inputs.tool_choice         = common_chat_tool_choice_parse_oaicompat(common_json::parse(tc), inputs.tools);
        inputs.parallel_tool_calls = p->parallel_tool_calls != 0;
        inputs.use_jinja           = true;
        inputs.reasoning_format    = COMMON_REASONING_FORMAT_AUTO;
        if (p->enable_thinking >= 0) {
            inputs.enable_thinking = p->enable_thinking != 0;
        }
        if (p->json_schema != nullptr && p->json_schema[0] != '\0') {
            inputs.json_schema = p->json_schema;
        }
        if (p->stop_json != nullptr && p->stop_json[0] != '\0') {
            auto stops = common_json::parse(p->stop_json);
            if (stops.is_array()) {
                for (const auto & item : stops) {
                    if (item.is_string()) {
                        const std::string s = item.get<std::string>();
                        if (!s.empty()) {
                            g->extra_stops.push_back(s);
                        }
                    }
                }
            }
        }

        g->session = common_chat_session(m->tmpls.get(), m->vocab, inputs, {});

        auto & sp = g->sparams;
        if (p->temperature >= 0) sp.temp  = p->temperature;
        if (p->top_p >= 0)       sp.top_p = p->top_p;
        if (p->top_k >= 0)       sp.top_k = p->top_k;
        if (p->min_p >= 0)       sp.min_p = p->min_p;
        sp.seed = p->seed;
        if (p->n_logit_bias > 0 && p->logit_bias_tokens != nullptr && p->logit_bias_values != nullptr) {
            for (int32_t i = 0; i < p->n_logit_bias; i++) {
                sp.logit_bias.push_back({p->logit_bias_tokens[i], p->logit_bias_values[i]});
            }
        }
        g->session.apply_sampling(sp);
        g->max_tokens = p->max_tokens;
    } catch (const std::exception & e) {
        set_err(err, e.what());
        ztde_gen_free(g);
        return nullptr;
    }
    return g;
}

int32_t ztde_gen_begin(ztde_gen * g, const char * grammar_override, int32_t jump_forward, char ** err) {
    if (g == nullptr || g->m == nullptr || g->m->model == nullptr || g->m->ctx == nullptr || g->m->vocab == nullptr) {
        set_err(err, "generation handle is invalid");
        return -1;
    }
    if (g->smpl != nullptr) {
        set_err(err, "generation already started");
        return -1;
    }
    ztde_model * m = g->m;
    try {
        auto & sp = g->sparams;
        if (grammar_override != nullptr && grammar_override[0] != '\0' && !common_grammar_value(sp.grammar).empty()) {
            sp.grammar.grammar = grammar_override;
        }
        g->smpl = common_sampler_init(m->model, sp);
        if (g->smpl == nullptr) {
            throw std::runtime_error("failed to initialize sampler (invalid grammar?)");
        }
        g->jump_forward = jump_forward != 0;
        if (g->jump_forward) {
            g->mirror = mirror_grammar(m->vocab, sp);
        }

        // Tokenize: template text may carry special tokens, user/tool input
        // never does, so untrusted text cannot forge a tool-call control token.
        std::vector<llama_token> tokens;
        if (llama_vocab_get_add_bos(m->vocab)) {
            tokens.push_back(llama_vocab_bos(m->vocab));
        }
        for (const auto & part : g->session.prompt().parts) {
            auto t = common_tokenize(m->vocab, part.text, false, !part.is_input());
            tokens.insert(tokens.end(), t.begin(), t.end());
        }
        if (tokens.empty()) {
            throw std::runtime_error("rendered prompt produced zero tokens");
        }
        g->n_prompt = static_cast<int32_t>(tokens.size());
        const int32_t n_ctx = static_cast<int32_t>(llama_n_ctx(m->ctx));
        if (g->n_prompt >= n_ctx) {
            throw std::runtime_error("prompt (" + std::to_string(g->n_prompt) + " tokens) exceeds context (" +
                                     std::to_string(n_ctx) + ")");
        }

        g->prompt = std::move(tokens);
    } catch (const std::exception & e) {
        set_err(err, e.what());
        return -1;
    }
    return 0;
}

int32_t ztde_gen_prompt_tokens(ztde_gen * g, const int32_t ** out) {
    if (g == nullptr) {
        if (out != nullptr) {
            *out = nullptr;
        }
        return 0;
    }
    if (out != nullptr) {
        *out = g->prompt.data();
    }
    return static_cast<int32_t>(g->prompt.size());
}

int32_t ztde_gen_memory_prefix(ztde_gen * g) {
    if (g == nullptr || g->m == nullptr || g->m->ctx == nullptr) {
        return 0;
    }
    const auto & cached = g->m->cached;
    size_t keep = 0;
    while (keep < cached.size() && keep < g->prompt.size() && cached[keep] == g->prompt[keep]) {
        keep++;
    }
    if (keep == 0) {
        return 0;
    }
    auto * mem = llama_get_memory(g->m->ctx);
    const llama_pos pos_min = llama_memory_seq_pos_min(mem, 0);
    const llama_pos pos_max = llama_memory_seq_pos_max(mem, 0);
    if (pos_max + 1 != static_cast<llama_pos>(cached.size()) ||
        !can_reuse_memory(g->m, pos_min, static_cast<int32_t>(cached.size()),
                          static_cast<int32_t>(keep), static_cast<int32_t>(g->prompt.size()))) {
        return 0;
    }
    return static_cast<int32_t>(keep);
}

int32_t ztde_gen_restore(ztde_gen * g, const void * data, size_t size, int32_t n_total, int32_t n_keep, char ** err) {
    if (g == nullptr || g->m == nullptr || g->m->ctx == nullptr || data == nullptr || size == 0) {
        set_err(err, "restore: invalid arguments");
        return -1;
    }
    ztde_model * m = g->m;
    if (n_keep <= 0 || n_total <= 0 || n_keep > n_total || static_cast<size_t>(n_keep) > g->prompt.size()) {
        set_err(err, "restore: token count out of range");
        return -1;
    }
    auto * mem = llama_get_memory(m->ctx);
    llama_memory_seq_rm(mem, 0, -1, -1);
    m->cached.clear();
    if (llama_state_seq_set_data(m->ctx, static_cast<const uint8_t *>(data), size, 0) != size) {
        llama_memory_clear(mem, true);
        set_err(err, "restore: state rejected by llama.cpp");
        return -1;
    }
    const llama_pos pos_min = llama_memory_seq_pos_min(mem, 0);
    const llama_pos pos_max = llama_memory_seq_pos_max(mem, 0);
    if (pos_max + 1 != n_total ||
        !can_reuse_memory(m, pos_min, n_total, n_keep, static_cast<int32_t>(g->prompt.size())) ||
        (n_keep < n_total && !llama_memory_seq_rm(mem, 0, static_cast<llama_pos>(n_keep), -1))) {
        llama_memory_clear(mem, true);
        set_err(err, "restore: state incompatible with prompt prefix or attention window");
        return -1;
    }
    m->cached.assign(g->prompt.begin(), g->prompt.begin() + static_cast<std::ptrdiff_t>(n_keep));
    g->n_restored = n_keep;
    return 0;
}

size_t ztde_gen_snapshot(ztde_gen * g, void * dst, size_t size) {
    if (g == nullptr || g->m == nullptr || g->m->ctx == nullptr) {
        return 0;
    }
    if (dst == nullptr) {
        return llama_state_seq_get_size(g->m->ctx, 0);
    }
    return llama_state_seq_get_data(g->m->ctx, static_cast<uint8_t *>(dst), size, 0);
}

int32_t ztde_model_cached_tokens(ztde_model * m, const int32_t ** out) {
    if (m == nullptr) {
        if (out != nullptr) {
            *out = nullptr;
        }
        return 0;
    }
    if (out != nullptr) {
        *out = m->cached.data();
    }
    return static_cast<int32_t>(m->cached.size());
}

size_t ztde_model_snapshot(ztde_model * m, void * dst, size_t size) {
    if (m == nullptr || m->ctx == nullptr) {
        return 0;
    }
    if (dst == nullptr) {
        return llama_state_seq_get_size(m->ctx, 0);
    }
    return llama_state_seq_get_data(m->ctx, static_cast<uint8_t *>(dst), size, 0);
}

int32_t ztde_gen_prefill(ztde_gen * g, char ** err) {
    if (g == nullptr || g->m == nullptr || g->m->ctx == nullptr) {
        set_err(err, "generation handle is invalid");
        return -1;
    }
    ztde_model * m = g->m;
    try {
        const auto & tokens = g->prompt;
        // Reuse the longest cached prefix; always re-decode at least the last
        // prompt token so its logits are fresh.
        size_t keep = 0;
        while (keep < m->cached.size() && keep < tokens.size() && m->cached[keep] == tokens[keep]) {
            keep++;
        }
        if (keep == tokens.size() && keep > 0) {
            keep--;
        }
        auto * mem = llama_get_memory(m->ctx);
        const llama_pos pos_min = llama_memory_seq_pos_min(mem, 0);
        const llama_pos pos_max = llama_memory_seq_pos_max(mem, 0);
        const bool reusable = keep > 0 &&
            pos_max + 1 == static_cast<llama_pos>(m->cached.size()) &&
            can_reuse_memory(m, pos_min, static_cast<int32_t>(m->cached.size()),
                             static_cast<int32_t>(keep), static_cast<int32_t>(tokens.size()));
        if (!reusable || !llama_memory_seq_rm(mem, 0, static_cast<llama_pos>(keep), -1)) {
            llama_memory_clear(mem, true);
            keep = 0;
            g->n_restored = 0;
        }
        m->cached.resize(keep);
        g->n_cached = static_cast<int32_t>(keep);
        if (g->n_restored > g->n_cached) {
            g->n_restored = g->n_cached;
        }

        const auto t0 = std::chrono::steady_clock::now();
        std::vector<llama_token> todo(tokens.begin() + static_cast<std::ptrdiff_t>(keep), tokens.end());
        for (size_t off = 0; off < todo.size(); off += static_cast<size_t>(m->n_batch)) {
            const size_t n = std::min(static_cast<size_t>(m->n_batch), todo.size() - off);
            common_batch batch = common_batch_get_one(m->ctx, todo.data() + off, static_cast<int32_t>(n));
            if (llama_process(m->ctx, LLAMA_PROCESS_TYPE_DECODE, batch.get()) != 0) {
                llama_memory_clear(mem, true);
                m->cached.clear();
                throw std::runtime_error("prompt decode failed");
            }
            m->cached.insert(m->cached.end(),
                             todo.begin() + static_cast<std::ptrdiff_t>(off),
                             todo.begin() + static_cast<std::ptrdiff_t>(off + n));
        }
        g->prefill_ms = std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now() - t0).count();
    } catch (const std::exception & e) {
        set_err(err, e.what());
        return -1;
    }
    return 0;
}

int32_t ztde_gen_step(ztde_gen * g, char ** piece, char ** err) {
    if (piece != nullptr) {
        *piece = nullptr;
    }
    if (g == nullptr || g->m == nullptr || g->smpl == nullptr) {
        set_err(err, "generation handle is invalid");
        return -1;
    }
    if (g->done) {
        return 1;
    }
    ztde_model * m = g->m;
    try {
        using clk = std::chrono::steady_clock;
        auto ms = [](clk::time_point a) { return std::chrono::duration<double, std::milli>(clk::now() - a).count(); };
        auto t = clk::now();
        const llama_token tok = common_sampler_sample(g->smpl, m->ctx, -1);
        common_sampler_accept(g->smpl, tok, true);
        if (g->mirror != nullptr) {
            llama_grammar_accept_impl(*g->mirror, tok);
        }
        g->sample_ms += ms(t);

        if (llama_vocab_is_eog(m->vocab, tok)) {
            g->done          = true;
            g->finish_reason = "stop";
            return 1;
        }
        g->n_completion++;
        const std::string s = common_token_to_piece(m->ctx, tok, true);
        g->text += s;
        std::string out = s;
        std::vector<llama_token> batch_toks = {tok};
        std::vector<std::string> batch_pieces = {s};

        bool hit_stop = matches_stop(g);

        // Jump-forward: append the text the grammar forces, without sampling.
        // The forced string is tokenized together with the sampled token so the
        // boundary merges as the tokenizer would merge it; the jump is skipped
        // when the sampled token does not survive that retokenization, and its
        // last token is left for the model to sample so a longer merge with the
        // free text that follows stays possible.
        std::vector<llama_token> forced;
        if (!hit_stop && g->mirror != nullptr) {
            const std::string fs = forced_text(g->mirror, 512);
            if (!fs.empty()) {
                auto tt = common_tokenize(m->vocab, s + fs, false, true);
                if (tt.size() >= 3 && tt[0] == tok) {
                    std::string acc;
                    for (size_t i = 1; i + 1 < tt.size(); i++) {
                        if (llama_vocab_is_eog(m->vocab, tt[i]) || llama_grammar_is_opaque(*g->mirror, tt[i])) {
                            break;
                        }
                        acc += common_token_to_piece(m->ctx, tt[i], true);
                        if (acc.size() > fs.size() || fs.compare(0, acc.size(), acc) != 0) {
                            forced.clear();
                            break;
                        }
                        forced.push_back(tt[i]);
                    }
                }
            }
        }
        const int32_t budget     = g->max_tokens > 0 ? g->max_tokens - g->n_completion : INT32_MAX;
        const int32_t room       = static_cast<int32_t>(llama_n_ctx(m->ctx)) - static_cast<int32_t>(m->cached.size()) - 2;
        const int32_t batch_room = m->n_batch - 1;
        const int32_t cap        = std::max(0, std::min({budget, room, batch_room}));
        if (static_cast<int32_t>(forced.size()) > cap) {
            forced.resize(static_cast<size_t>(cap));
        }
        int32_t applied_forced = 0;
        for (llama_token f : forced) {
            common_sampler_accept(g->smpl, f, true);
            llama_grammar_accept_impl(*g->mirror, f);
            const std::string fp = common_token_to_piece(m->ctx, f, true);
            g->text += fp;
            out += fp;
            batch_toks.push_back(f);
            batch_pieces.push_back(fp);
            applied_forced++;
            if (matches_stop(g)) {
                hit_stop = true;
                break;
            }
        }
        if (applied_forced > 0) {
            g->n_forced += applied_forced;
            g->n_completion += applied_forced;
            g->n_jumps++;
        }
        if (piece != nullptr) {
            *piece = dup_str(out);
        }

        // Grammar complete: every parse has ended, so only end-of-generation
        // is admissible. Finish without another forward pass.
        bool grammar_done = false;
        if (g->mirror != nullptr && !g->mirror->awaiting_trigger && !g->mirror->stacks.empty()) {
            grammar_done = true;
            for (const auto & st : g->mirror->stacks) {
                if (!st.empty()) {
                    grammar_done = false;
                    break;
                }
            }
        }

        t = clk::now();
        common_chat_input chunk;
        for (size_t i = 0; i < batch_toks.size(); i++) {
            chunk.append(batch_pieces[i], batch_toks[i]);
        }
        g->session.feed(chunk);
        g->parse_ms += ms(t);

        if (hit_stop || grammar_done) {
            g->done          = true;
            g->finish_reason = "stop";
            return 1;
        }
        if (g->max_tokens > 0 && g->n_completion >= g->max_tokens) {
            g->done          = true;
            g->finish_reason = "length";
            return 1;
        }
        if (static_cast<int32_t>(m->cached.size() + batch_toks.size()) >= static_cast<int32_t>(llama_n_ctx(m->ctx))) {
            g->done          = true;
            g->finish_reason = "length";
            return 1;
        }

        t = clk::now();
        common_batch batch = common_batch_get_one(m->ctx, batch_toks);
        const int32_t rc = llama_process(m->ctx, LLAMA_PROCESS_TYPE_DECODE, batch.get());
        g->decode_ms += ms(t);
        if (rc != 0) {
            llama_memory_clear(llama_get_memory(m->ctx), true);
            m->cached.clear();
            throw std::runtime_error("decode failed");
        }
        m->cached.insert(m->cached.end(), batch_toks.begin(), batch_toks.end());
    } catch (const std::exception & e) {
        set_err(err, e.what());
        g->done = true;
        return -1;
    }
    return 0;
}

char * ztde_gen_msg(ztde_gen * g, int32_t final, char ** err) {
    if (g == nullptr) {
        set_err(err, "generation handle is invalid");
        return nullptr;
    }
    try {
        const common_chat_msg & msg = final ? g->session.finish() : g->session.msg();
        return dup_str(msg.to_json_oaicompat().dump());
    } catch (const std::exception & e) {
        set_err(err, e.what());
        return nullptr;
    }
}

char * ztde_gen_stats(ztde_gen * g) {
    if (g == nullptr) {
        return dup_str("{}");
    }
    auto j = common_json::object();
    j["prompt_tokens"]     = static_cast<int64_t>(g->n_prompt);
    j["cached_tokens"]     = static_cast<int64_t>(g->n_cached);
    j["completion_tokens"] = static_cast<int64_t>(g->n_completion);
    j["forced_tokens"]     = static_cast<int64_t>(g->n_forced);
    j["restored_tokens"]   = static_cast<int64_t>(g->n_restored);
    j["jumps"]             = static_cast<int64_t>(g->n_jumps);
    j["prefill_ms"]        = g->prefill_ms;
    j["sample_ms"]         = g->sample_ms;
    j["decode_ms"]         = g->decode_ms;
    j["parse_ms"]          = g->parse_ms;
    j["chat_format"]       = std::string(common_chat_format_name(g->session.format()));
    j["grammar_lazy"]      = g->sparams.grammar_lazy;
    j["finish_reason"]     = g->finish_reason;
    return dup_str(j.dump());
}

char * ztde_gen_grammar(ztde_gen * g) {
    if (g == nullptr) {
        return dup_str("");
    }
    return dup_str(common_grammar_value(g->sparams.grammar));
}

void ztde_gen_free(ztde_gen * g) {
    if (g == nullptr) {
        return;
    }
    if (g->smpl != nullptr) {
        common_sampler_free(g->smpl);
        g->smpl = nullptr;
    }
    if (g->mirror != nullptr) {
        llama_grammar_free_impl(g->mirror);
        g->mirror = nullptr;
    }
    delete g;
}

void ztde_str_free(char * s) {
    std::free(s);
}

} // extern "C"
