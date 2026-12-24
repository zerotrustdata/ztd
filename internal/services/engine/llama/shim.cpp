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
// optional element, or a stack that may end stop the walk.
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

ggml_type kv_type_from_str(const char * s, bool & ok) {
    ok = true;
    if (s == nullptr || s[0] == '\0') {
        return GGML_TYPE_F16;
    }
    const ggml_type allowed[] = {
        GGML_TYPE_F32, GGML_TYPE_F16, GGML_TYPE_BF16,
        GGML_TYPE_Q8_0, GGML_TYPE_Q4_0, GGML_TYPE_Q4_1,
        GGML_TYPE_IQ4_NL, GGML_TYPE_Q5_0, GGML_TYPE_Q5_1,
    };
    for (ggml_type t : allowed) {
        if (std::strcmp(ggml_type_name(t), s) == 0) {
            return t;
        }
    }
    ok = false;
    return GGML_TYPE_F16;
}

// tokenize_parts tokenizes rendered template parts: template text may carry
// special tokens, user/tool input never does, so untrusted text cannot forge
// a control token.
void tokenize_parts(const llama_vocab * vocab, const std::vector<common_chat_prompt_part> & parts,
                    std::vector<llama_token> & out) {
    for (const auto & part : parts) {
        if (part.text.empty()) {
            continue;
        }
        auto t = common_tokenize(vocab, part.text, false, !part.is_input());
        out.insert(out.end(), t.begin(), t.end());
    }
}

size_t common_prefix(const std::vector<llama_token> & a, const std::vector<llama_token> & b) {
    size_t n = 0;
    while (n < a.size() && n < b.size() && a[n] == b[n]) {
        n++;
    }
    return n;
}

} // namespace

struct ztde_model {
    llama_model *             model = nullptr;
    llama_context *           ctx   = nullptr;
    const llama_vocab *       vocab = nullptr;
    common_chat_templates_ptr tmpls;
    // ggml's own CPU threadpool, as llama-server attaches; without it
    // token generation falls back to per-op OpenMP regions (~2x slower).
    common_threadpools        threadpools;
    int32_t                   n_batch    = 2048;
    int32_t                   n_slots    = 1;
    int32_t                   n_swa      = 0;
    bool                      swa_full   = true;
    bool                      exact_only = false;
    std::string               kv_config;
    // Tokens held by each sequence of the KV cache. Sequences 0..n_slots-1
    // are conversation slots; n_slots is scratch for partial snapshots and
    // restores. Slots may share cells via llama_memory_seq_cp.
    std::vector<std::vector<llama_token>> seqs;
    // Earliest contiguous SWA (or recurrent) KV position held by each slot.
    // Live swa_full decoding preserves 0; serialized states restored from RAM
    // or disk carry a floor >= max(0, n_total - n_swa) because llama.cpp's
    // llama_kv_cache::state_write omits SWA-masked cells even under swa_full.
    std::vector<int32_t> seq_swa_min;

    int32_t scratch() const { return n_slots; }
};

struct ztde_gen {
    ztde_model *                 m = nullptr;
    common_chat_templates_inputs inputs;
    common_chat_session          session;
    common_params_sampling       sparams;
    common_sampler *             smpl = nullptr;
    std::string                  text;
    std::vector<std::string>     extra_stops;
    int32_t                      seq          = 0;
    int32_t                      max_tokens   = 0;
    int32_t                      n_prompt     = 0;
    int32_t                      n_cached     = 0;
    int32_t                      n_completion = 0;
    double                       prefill_ms   = 0;
    double                       sample_ms    = 0;
    double                       decode_ms    = 0;
    double                       parse_ms     = 0;
    int32_t                      n_forced     = 0;
    int32_t                      n_jumps      = 0;
    std::vector<llama_token>     prompt;
    std::vector<llama_token>     generated; // accepted completion tokens, EOG excluded
    bool                         jump_forward    = false;
    llama_grammar *              mirror          = nullptr;
    std::string                  finish_reason;
    bool                         done            = false;
    bool                         prefill_started = false;
    std::vector<llama_token>     pending;
    // Append-only history inputs and outcome.
    std::vector<llama_token>     append_tokens;
    std::string                  append_anchor;
    std::string                  append_sentinel;
    common_chat_prompt           append_prompt;
    bool                         append_requested = false;
    std::string                  append_status    = "off";
    // Prompt segment boundaries in tokens.
    int32_t                      seg_system_end = 0;
    int32_t                      seg_tools_end  = 0;
};

namespace {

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

// effective_min_pos returns the earliest contiguous KV position held by seq,
// or -1 when seq has no valid KV cells.
int32_t effective_min_pos(const ztde_model * m, int32_t seq) {
    auto * mem = llama_get_memory(m->ctx);
    const llama_pos pmin = llama_memory_seq_pos_min(mem, seq);
    if (pmin < 0) {
        return -1;
    }
    return std::max<int32_t>(static_cast<int32_t>(pmin), m->seq_swa_min[seq]);
}

// swa_ok reports whether seq holding n tokens covers every SWA cell needed
// to continue at position n (and at n-1 on an exact prompt length match).
// Checked even when swa_full is enabled because a slot restored from RAM or
// disk has SWA-masked cells omitted by llama_kv_cache::state_write.
bool swa_ok(const ztde_model * m, int32_t seq, int32_t n) {
    if (n <= 0) {
        return true;
    }
    auto * mem = llama_get_memory(m->ctx);
    const llama_pos pmin = llama_memory_seq_pos_min(mem, seq);
    const llama_pos pmax = llama_memory_seq_pos_max(mem, seq);
    if (pmin < 0 || pmax + 1 != n) {
        return false;
    }
    if (m->exact_only) {
        return true;
    }
    if (m->n_swa > 0) {
        const int32_t eff_min = std::max<int32_t>(static_cast<int32_t>(pmin), m->seq_swa_min[seq]);
        return eff_min <= std::max<int32_t>(0, n - m->n_swa);
    }
    return pmin == 0;
}

// trim_seq keeps the first n tokens of seq, or clears it when the KV cache
// cannot safely continue from position n. Returns the length kept.
int32_t trim_seq(ztde_model * m, int32_t seq, int32_t n) {
    auto & toks = m->seqs[seq];
    auto * mem  = llama_get_memory(m->ctx);
    n = std::min<int32_t>(n, static_cast<int32_t>(toks.size()));
    if (n <= 0) {
        llama_memory_seq_rm(mem, seq, -1, -1);
        toks.clear();
        m->seq_swa_min[seq] = 0;
        return 0;
    }
    if (n < static_cast<int32_t>(toks.size())) {
        if (m->exact_only || !llama_memory_seq_rm(mem, seq, static_cast<llama_pos>(n), -1)) {
            llama_memory_seq_rm(mem, seq, -1, -1);
            toks.clear();
            m->seq_swa_min[seq] = 0;
            return 0;
        }
    }
    if (!swa_ok(m, seq, n)) {
        llama_memory_seq_rm(mem, seq, -1, -1);
        toks.clear();
        m->seq_swa_min[seq] = 0;
        return 0;
    }
    toks.resize(static_cast<size_t>(n));
    return n;
}

// decode_seq decodes tokens at the end of seq. Returns llama_process's status
// (0 ok, 1 no KV space, other values are errors).
int32_t decode_seq(ztde_model * m, int32_t seq, const llama_token * toks, int32_t n) {
    common_batch batch(m->ctx);
    const llama_pos pos = static_cast<llama_pos>(m->seqs[seq].size());
    for (int32_t i = 0; i < n; i++) {
        batch.add(toks[i], pos + i, seq, i == n - 1);
    }
    const int32_t rc = llama_process(m->ctx, LLAMA_PROCESS_TYPE_DECODE, batch.get());
    if (rc == 0) {
        m->seqs[seq].insert(m->seqs[seq].end(), toks, toks + n);
        if (m->n_swa > 0 && !m->swa_full) {
            const llama_pos pmin = llama_memory_seq_pos_min(llama_get_memory(m->ctx), seq);
            if (pmin > m->seq_swa_min[seq]) {
                m->seq_swa_min[seq] = static_cast<int32_t>(pmin);
            }
        }
    }
    return rc;
}

common_chat_templates_inputs inputs_from(const ztde_gen_params * p, const char * messages_json) {
    common_chat_templates_inputs inputs;
    inputs.messages = common_chat_msgs_parse_oaicompat(common_json::parse(messages_json));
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
    return inputs;
}

// render_tokens renders inputs without a generation prompt and tokenizes
// them, for locating segment boundaries. Returns false if the template
// rejects the inputs (e.g., templates that require a user message).
bool render_tokens(ztde_model * m, common_chat_templates_inputs inputs, std::vector<llama_token> & out) {
    inputs.add_generation_prompt = false;
    inputs.tool_choice           = COMMON_CHAT_TOOL_CHOICE_AUTO;
    try {
        common_chat_session s(m->tmpls.get(), m->vocab, inputs, {});
        if (llama_vocab_get_add_bos(m->vocab)) {
            out.push_back(llama_vocab_bos(m->vocab));
        }
        tokenize_parts(m->vocab, s.prompt().parts, out);
        return true;
    } catch (const std::exception &) {
        return false;
    }
}

// append_only builds the prompt as the conversation's own transcript (the
// exact tokens of the last prompt and the model's reply) followed by the
// rendering of the new messages only, located with a sentinel placed at the
// start of the first new message and verified against the normal rendering.
// Returns "" on success or a fallback reason.
std::string append_only(ztde_gen * g, std::vector<llama_token> & out) {
    const auto & parts = g->append_prompt.parts;
    std::string text;
    std::vector<size_t> starts;
    starts.reserve(parts.size());
    for (const auto & p : parts) {
        starts.push_back(text.size());
        text += p.text;
    }
    const size_t spos = text.find(g->append_sentinel);
    if (spos == std::string::npos || text.find(g->append_sentinel, spos + 1) != std::string::npos) {
        return "sentinel not rendered once";
    }
    size_t spart = 0;
    while (spart + 1 < parts.size() && starts[spart + 1] <= spos) {
        spart++;
    }
    if (!parts[spart].is_input() || spos + g->append_sentinel.size() > starts[spart] + parts[spart].text.size()) {
        return "sentinel not inside one input part";
    }
    // Locate the reply's end: the last occurrence of its generated tail before
    // the sentinel, trying shorter tails when the template trimmed trailing
    // whitespace or formatting.
    std::string anchor = g->append_anchor;
    size_t cut = std::string::npos;
    while (!anchor.empty()) {
        const size_t apos = text.rfind(anchor, spos);
        if (apos != std::string::npos && apos + anchor.size() <= spos) {
            cut = apos + anchor.size();
            break;
        }
        const size_t end = anchor.find_last_not_of(" \t\r\n");
        if (end != std::string::npos && end + 1 < anchor.size()) {
            anchor.resize(end + 1);
            continue;
        }
        if (anchor.size() <= 8) {
            break;
        }
        anchor = anchor.substr(anchor.size() / 2);
    }
    if (cut == std::string::npos || cut == 0) {
        return "reply end not found in rendering";
    }
    // Guard against a shortened anchor matching inside the middle of an input
    // part (which would duplicate the remainder of the assistant's reply): if
    // cut falls inside an input part, only whitespace may remain in that part.
    size_t cpart = 0;
    while (cpart + 1 < parts.size() && starts[cpart + 1] <= cut - 1) {
        cpart++;
    }
    if (parts[cpart].is_input()) {
        const size_t part_end = starts[cpart] + parts[cpart].text.size();
        for (size_t pos = cut; pos < part_end; pos++) {
            const unsigned char ch = static_cast<unsigned char>(text[pos]);
            if (ch != ' ' && ch != '\t' && ch != '\r' && ch != '\n') {
                return "anchor did not land at end of reply";
            }
        }
    }
    // Build delta: everything after cut with sentinel removed, preserving each
    // part's special-token parsing rule.
    std::vector<common_chat_prompt_part> delta;
    std::string delta_text;
    for (size_t i = 0; i < parts.size(); i++) {
        const size_t b = starts[i];
        const size_t e = b + parts[i].text.size();
        if (e <= cut) {
            continue;
        }
        std::string t = parts[i].text.substr(cut > b ? cut - b : 0);
        if (i == spart) {
            const size_t at = t.find(g->append_sentinel);
            if (at != std::string::npos) {
                t.erase(at, g->append_sentinel.size());
            }
        }
        delta_text += t;
        delta.push_back({t, parts[i].mark});
    }
    // The delta must equal a suffix of the normal rendering without sentinel.
    std::string normal;
    for (const auto & p : g->session.prompt().parts) {
        normal += p.text;
    }
    if (delta_text.empty() || delta_text.size() > normal.size() ||
        normal.compare(normal.size() - delta_text.size(), delta_text.size(), delta_text) != 0) {
        return "new messages render differently with history";
    }
    out = g->append_tokens;
    tokenize_parts(g->m->vocab, delta, out);
    return "";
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

    bool ok_k = true, ok_v = true;
    const ggml_type tk = kv_type_from_str(p->cache_type_k, ok_k);
    const ggml_type tv = kv_type_from_str(p->cache_type_v, ok_v);
    if (!ok_k || !ok_v) {
        set_err(err, "unsupported KV cache type (want f32, f16, bf16, q8_0, q4_0, q4_1, iq4_nl, q5_0 or q5_1)");
        return nullptr;
    }
    if (ggml_is_quantized(tv) && p->flash_attn == 0) {
        set_err(err, "a quantized V cache needs flash attention");
        return nullptr;
    }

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
                const size_t comma = dev_list.find(',', start);
                const std::string name = comma == std::string::npos ? dev_list.substr(start) : dev_list.substr(start, comma - start);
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

    const int32_t n_slots = p->n_slots > 0 ? p->n_slots : 1;
    auto cp = llama_context_default_params();
    if (p->n_ctx > 0) {
        cp.n_ctx = p->n_ctx;
    }
    cp.n_batch         = p->n_batch > 0 ? p->n_batch : 2048;
    cp.n_ubatch        = cp.n_batch < 512 ? cp.n_batch : 512;
    cp.n_seq_max       = static_cast<uint32_t>(n_slots) + 1; // + scratch sequence
    cp.kv_unified      = true;                               // slots share cells for common prefixes
    cp.swa_full        = p->swa_full != 0;
    cp.type_k          = tk;
    cp.type_v          = tv;
    cp.flash_attn_type = p->flash_attn < 0  ? LLAMA_FLASH_ATTN_TYPE_AUTO
                       : p->flash_attn == 0 ? LLAMA_FLASH_ATTN_TYPE_DISABLED
                                            : LLAMA_FLASH_ATTN_TYPE_ENABLED;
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
        auto cparams = std::make_unique<common_params>();
        cparams->cpuparams.n_threads       = n_threads;
        cparams->cpuparams_batch.n_threads = n_threads;
        m->threadpools.init(ctx, *cparams);
    }
    m->vocab      = llama_model_get_vocab(model);
    m->n_batch    = static_cast<int32_t>(llama_n_batch(ctx));
    m->n_slots    = n_slots;
    m->n_swa      = llama_model_n_swa(model);
    m->swa_full   = p->swa_full != 0;
    m->exact_only = llama_model_is_recurrent(model) || llama_model_is_hybrid(model);
    m->seqs.assign(static_cast<size_t>(n_slots) + 1, {});
    m->seq_swa_min.assign(static_cast<size_t>(n_slots) + 1, 0);
    // Everything that alters serialized KV bytes: a state written under one
    // configuration is never restored under another.
    m->kv_config = std::string("k=") + ggml_type_name(tk) + ",v=" + ggml_type_name(tv) +
                   ",swa_full=" + (m->swa_full ? "1" : "0") + ",fa=" +
                   llama_flash_attn_type_name(cp.flash_attn_type);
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

int32_t ztde_device_memory(const char * devices, uint64_t * free_bytes, uint64_t * total_bytes) {
    if (free_bytes != nullptr) {
        *free_bytes = 0;
    }
    if (total_bytes != nullptr) {
        *total_bytes = 0;
    }
    std::call_once(backend_once, [] { llama_backend_init(); });

    std::vector<ggml_backend_dev_t> devs;
    if (devices != nullptr && devices[0] != '\0') {
        std::string dev_list(devices);
        if (dev_list == "none" || dev_list == "NONE" || dev_list == "None") {
            return 0;
        }
        size_t start = 0;
        while (start <= dev_list.size()) {
            const size_t comma = dev_list.find(',', start);
            const std::string name = comma == std::string::npos ? dev_list.substr(start) : dev_list.substr(start, comma - start);
            if (!name.empty()) {
                ggml_backend_dev_t dev = ggml_backend_dev_by_name(name.c_str());
                if (dev != nullptr) {
                    const auto dtype = ggml_backend_dev_type(dev);
                    if (dtype == GGML_BACKEND_DEVICE_TYPE_GPU || dtype == GGML_BACKEND_DEVICE_TYPE_IGPU) {
                        devs.push_back(dev);
                    }
                }
            }
            if (comma == std::string::npos) {
                break;
            }
            start = comma + 1;
        }
    } else {
        const size_t count = ggml_backend_dev_count();
        for (size_t i = 0; i < count; ++i) {
            ggml_backend_dev_t dev = ggml_backend_dev_get(i);
            if (dev == nullptr) {
                continue;
            }
            const auto dtype = ggml_backend_dev_type(dev);
            if (dtype == GGML_BACKEND_DEVICE_TYPE_GPU || dtype == GGML_BACKEND_DEVICE_TYPE_IGPU) {
                devs.push_back(dev);
            }
        }
    }

    uint64_t sum_free  = 0;
    uint64_t sum_total = 0;
    for (ggml_backend_dev_t dev : devs) {
        size_t f = 0;
        size_t t = 0;
        ggml_backend_dev_memory(dev, &f, &t);
        sum_free  += static_cast<uint64_t>(f);
        sum_total += static_cast<uint64_t>(t);
    }
    if (sum_total == 0) {
        return 0;
    }
    if (free_bytes != nullptr) {
        *free_bytes = sum_free;
    }
    if (total_bytes != nullptr) {
        *total_bytes = sum_total;
    }
    return 1;
}

char * ztde_model_info(ztde_model * m) {
    if (m == nullptr || m->model == nullptr || m->ctx == nullptr || m->vocab == nullptr) {
        return dup_str("{}");
    }
    char desc[256] = {0};
    llama_model_desc(m->model, desc, sizeof(desc));
    auto j = common_json::object();
    j["desc"]      = std::string(desc);
    j["n_ctx"]     = static_cast<int64_t>(llama_n_ctx(m->ctx));
    j["n_params"]  = static_cast<int64_t>(llama_model_n_params(m->model));
    j["n_vocab"]   = static_cast<int64_t>(llama_vocab_n_tokens(m->vocab));
    j["n_slots"]   = static_cast<int64_t>(m->n_slots);
    j["n_swa"]     = static_cast<int64_t>(m->n_swa);
    j["swa_full"]  = m->swa_full;
    j["kv_config"] = m->kv_config;
    return dup_str(j.dump());
}

void ztde_model_cache_caps(ztde_model * m, int32_t * swa_window, int32_t * exact_only) {
    if (swa_window != nullptr) {
        *swa_window = (m != nullptr) ? m->n_swa : 0;
    }
    if (exact_only != nullptr) {
        *exact_only = (m != nullptr && m->exact_only) ? 1 : 0;
    }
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
        g->inputs  = inputs_from(p, p->messages_json);
        g->session = common_chat_session(m->tmpls.get(), m->vocab, g->inputs, {});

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

        if (p->n_append > 0 && p->append_tokens != nullptr &&
            p->append_messages_json != nullptr && p->append_sentinel != nullptr && p->append_anchor != nullptr) {
            g->append_requested = true;
            g->append_tokens.assign(p->append_tokens, p->append_tokens + p->n_append);
            g->append_anchor   = p->append_anchor;
            g->append_sentinel = p->append_sentinel;
            try {
                auto ai = inputs_from(p, p->append_messages_json);
                common_chat_session as(m->tmpls.get(), m->vocab, ai, {});
                g->append_prompt = as.prompt();
            } catch (const std::exception & e) {
                g->append_requested = false;
                g->append_status    = std::string("fallback: ") + e.what();
            }
        }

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

int32_t ztde_gen_begin(ztde_gen * g, const char * grammar_override, int32_t jump_forward, int32_t segments, char ** err) {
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

        std::vector<llama_token> tokens;
        if (llama_vocab_get_add_bos(m->vocab)) {
            tokens.push_back(llama_vocab_bos(m->vocab));
        }
        tokenize_parts(m->vocab, g->session.prompt().parts, tokens);
        if (g->append_requested) {
            std::vector<llama_token> appended;
            const std::string why = append_only(g, appended);
            if (why.empty() && !appended.empty()) {
                tokens           = std::move(appended);
                g->append_status = "used";
            } else {
                g->append_status = "fallback: " + (why.empty() ? "empty transcript" : why);
            }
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

        // Locate segment boundaries: leading system messages without tools,
        // then with tools.
        if (segments != 0) {
            common_chat_templates_inputs si = g->inputs;
            std::vector<common_chat_msg> sys;
            for (const auto & msg : si.messages) {
                if (msg.role != "system" && msg.role != "developer") {
                    break;
                }
                sys.push_back(msg);
            }
            si.messages = sys;
            std::vector<llama_token> with_tools, without;
            if (render_tokens(m, si, with_tools)) {
                g->seg_tools_end = static_cast<int32_t>(common_prefix(with_tools, g->prompt));
            }
            si.tools.clear();
            if (!sys.empty() && render_tokens(m, si, without)) {
                g->seg_system_end = std::min(static_cast<int32_t>(common_prefix(without, g->prompt)), g->seg_tools_end);
            }
            if (g->seg_tools_end >= g->n_prompt) {
                g->seg_tools_end = 0;
            }
            if (g->seg_system_end >= g->n_prompt || (g->seg_tools_end > 0 && g->seg_system_end > g->seg_tools_end)) {
                g->seg_system_end = 0;
            }
        }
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

char * ztde_gen_prompt_info(ztde_gen * g) {
    if (g == nullptr) {
        return dup_str("{}");
    }
    auto j = common_json::object();
    j["system_end"] = static_cast<int64_t>(g->seg_system_end);
    j["tools_end"]  = static_cast<int64_t>(g->seg_tools_end);
    j["append"]     = g->append_status;
    return dup_str(j.dump());
}

int32_t ztde_gen_set_seq(ztde_gen * g, int32_t seq) {
    if (g == nullptr || g->m == nullptr || seq < 0 || seq >= g->m->n_slots) {
        return -1;
    }
    g->seq = seq;
    return 0;
}

int32_t ztde_gen_prefill(ztde_gen * g, char ** err) {
    if (g == nullptr || g->m == nullptr || g->m->ctx == nullptr) {
        set_err(err, "generation handle is invalid");
        return -1;
    }
    ztde_model * m = g->m;
    try {
        const auto & tokens = g->prompt;
        auto &       have   = m->seqs[g->seq];
        if (!g->prefill_started) {
            // Reuse the longest valid prefix in the slot; always re-decode at
            // least the last prompt token so its logits are fresh.
            int32_t keep = static_cast<int32_t>(common_prefix(have, tokens));
            if (keep == static_cast<int32_t>(tokens.size()) && keep > 0) {
                keep--;
            }
            keep               = trim_seq(m, g->seq, keep);
            g->n_cached        = keep;
            g->prefill_ms      = 0;
            g->prefill_started = true;
        }
        const auto t0 = std::chrono::steady_clock::now();
        while (have.size() < tokens.size()) {
            const int32_t n  = std::min<int32_t>(m->n_batch, static_cast<int32_t>(tokens.size() - have.size()));
            const int32_t rc = decode_seq(m, g->seq, tokens.data() + have.size(), n);
            if (rc == 1) {
                g->prefill_ms += std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now() - t0).count();
                return -2; // KV full: caller frees another slot and retries
            }
            if (rc != 0) {
                trim_seq(m, g->seq, 0);
                throw std::runtime_error("prompt decode failed");
            }
        }
        g->prefill_ms += std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now() - t0).count();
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
        if (!g->pending.empty()) {
            const auto t = clk::now();
            const int32_t rc = decode_seq(m, g->seq, g->pending.data(), static_cast<int32_t>(g->pending.size()));
            g->decode_ms += ms(t);
            if (rc == 1) {
                return -2;
            }
            g->pending.clear();
            if (rc != 0) {
                trim_seq(m, g->seq, 0);
                throw std::runtime_error("decode failed");
            }
            return 0;
        }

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

        // Jump-forward: append grammar-forced literal text without sampling.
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
        const int32_t room       = static_cast<int32_t>(llama_n_ctx(m->ctx)) - static_cast<int32_t>(m->seqs[g->seq].size()) - 2;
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
        g->generated.insert(g->generated.end(), batch_toks.begin(), batch_toks.end());
        if (piece != nullptr) {
            *piece = dup_str(out);
        }

        // Grammar complete: every parse has ended, so only EOG is admissible.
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
        if (static_cast<int32_t>(m->seqs[g->seq].size() + batch_toks.size()) >= static_cast<int32_t>(llama_n_ctx(m->ctx))) {
            g->done          = true;
            g->finish_reason = "length";
            return 1;
        }

        t = clk::now();
        const int32_t rc = decode_seq(m, g->seq, batch_toks.data(), static_cast<int32_t>(batch_toks.size()));
        g->decode_ms += ms(t);
        if (rc == 1) {
            g->pending = batch_toks;
            return -2;
        }
        if (rc != 0) {
            trim_seq(m, g->seq, 0);
            throw std::runtime_error("decode failed");
        }
    } catch (const std::exception & e) {
        set_err(err, e.what());
        g->done = true;
        return -1;
    }
    return 0;
}

int32_t ztde_gen_generated(ztde_gen * g, const int32_t ** out) {
    if (g == nullptr) {
        if (out != nullptr) {
            *out = nullptr;
        }
        return 0;
    }
    if (out != nullptr) {
        *out = g->generated.data();
    }
    return static_cast<int32_t>(g->generated.size());
}

char * ztde_gen_text(ztde_gen * g) {
    if (g == nullptr) {
        return dup_str("");
    }
    return dup_str(g->text);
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
    j["jumps"]             = static_cast<int64_t>(g->n_jumps);
    j["prefill_ms"]        = g->prefill_ms;
    j["sample_ms"]         = g->sample_ms;
    j["decode_ms"]         = g->decode_ms;
    j["parse_ms"]          = g->parse_ms;
    j["chat_format"]       = std::string(common_chat_format_name(g->session.format()));
    j["grammar_lazy"]      = g->sparams.grammar_lazy;
    j["finish_reason"]     = g->finish_reason;
    j["append"]            = g->append_status;
    j["system_end"]        = static_cast<int64_t>(g->seg_system_end);
    j["tools_end"]         = static_cast<int64_t>(g->seg_tools_end);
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

int32_t ztde_seq_tokens(ztde_model * m, int32_t seq, const int32_t ** out) {
    if (m == nullptr || seq < 0 || seq > m->n_slots) {
        if (out != nullptr) {
            *out = nullptr;
        }
        return 0;
    }
    if (out != nullptr) {
        *out = m->seqs[seq].data();
    }
    return static_cast<int32_t>(m->seqs[seq].size());
}

int32_t ztde_seq_copy(ztde_model * m, int32_t src, int32_t dst, int32_t n) {
    if (m == nullptr || m->ctx == nullptr || src < 0 || dst < 0 || src >= m->n_slots || dst >= m->n_slots || src == dst) {
        return -1;
    }
    auto * mem = llama_get_memory(m->ctx);
    const int32_t src_len = static_cast<int32_t>(m->seqs[src].size());
    n = std::min<int32_t>(n, src_len);
    llama_memory_seq_rm(mem, dst, -1, -1);
    m->seqs[dst].clear();
    m->seq_swa_min[dst] = 0;
    if (n <= 0) {
        return 0;
    }
    if (m->exact_only && n < src_len) {
        return -1;
    }
    llama_memory_seq_cp(mem, src, dst, 0, static_cast<llama_pos>(n));
    m->seqs[dst].assign(m->seqs[src].begin(), m->seqs[src].begin() + static_cast<std::ptrdiff_t>(n));
    m->seq_swa_min[dst] = m->seq_swa_min[src];
    if (!swa_ok(m, dst, n)) {
        trim_seq(m, dst, 0);
        return -1;
    }
    return 0;
}

void ztde_seq_clear(ztde_model * m, int32_t seq) {
    if (m != nullptr && m->ctx != nullptr && seq >= 0 && seq <= m->n_slots) {
        llama_memory_seq_rm(llama_get_memory(m->ctx), seq, -1, -1);
        m->seqs[seq].clear();
        m->seq_swa_min[seq] = 0;
    }
}

int32_t ztde_seq_trim(ztde_model * m, int32_t seq, int32_t n) {
    if (m == nullptr || m->ctx == nullptr || seq < 0 || seq >= m->n_slots) {
        return 0;
    }
    return trim_seq(m, seq, n);
}

int32_t ztde_seq_state_min_pos(ztde_model * m, int32_t seq, int32_t start, int32_t end) {
    if (m == nullptr || m->ctx == nullptr || seq < 0 || seq >= m->n_slots) {
        return -1;
    }
    const int32_t n = static_cast<int32_t>(m->seqs[seq].size());
    if (end <= 0 || end > n) {
        end = n;
    }
    if (start < 0 || start >= end) {
        return -1;
    }
    const int32_t eff_min = effective_min_pos(m, seq);
    if (eff_min < 0) {
        return -1;
    }
    if (m->exact_only) {
        if (start != 0 || end != n) {
            return -1;
        }
        return n - 1;
    }
    if (m->n_swa > 0) {
        // llama_kv_cache::state_write omits SWA-masked cells (pos <= pos_max - n_swa)
        // for any serialized sequence, even when swa_full is enabled.
        const int32_t serialized_tail = std::max<int32_t>(0, end - m->n_swa);
        if (start == 0) {
            return std::max(eff_min, serialized_tail);
        }
        // For a delta snapshot [start, end), if serialized_tail > start there
        // is an SWA gap [start, serialized_tail - 1], so contiguous coverage
        // begins at serialized_tail; otherwise it stays contiguous with eff_min.
        if (serialized_tail > start) {
            return std::max(eff_min, serialized_tail);
        }
        return eff_min;
    }
    return eff_min;
}

size_t ztde_seq_snapshot(ztde_model * m, int32_t seq, int32_t start, int32_t end, void * dst, size_t size) {
    if (m == nullptr || m->ctx == nullptr || seq < 0 || seq >= m->n_slots) {
        return 0;
    }
    const int32_t n = static_cast<int32_t>(m->seqs[seq].size());
    if (end <= 0 || end > n) {
        end = n;
    }
    if (start < 0 || start >= end) {
        return 0;
    }
    if (m->exact_only && (start != 0 || end != n)) {
        return 0;
    }
    if (start == 0 && end == n) {
        return dst == nullptr ? llama_state_seq_get_size(m->ctx, seq)
                              : llama_state_seq_get_data(m->ctx, static_cast<uint8_t *>(dst), size, seq);
    }
    // Positions [start, end) only: share into scratch and serialize scratch.
    auto * mem = llama_get_memory(m->ctx);
    const int32_t sc = m->scratch();
    llama_memory_seq_rm(mem, sc, -1, -1);
    llama_memory_seq_cp(mem, seq, sc, static_cast<llama_pos>(start), static_cast<llama_pos>(end));
    const size_t out = dst == nullptr ? llama_state_seq_get_size(m->ctx, sc)
                                      : llama_state_seq_get_data(m->ctx, static_cast<uint8_t *>(dst), size, sc);
    llama_memory_seq_rm(mem, sc, -1, -1);
    return out;
}

int32_t ztde_seq_restore(ztde_model * m, int32_t seq, const void * data, size_t size, int32_t start,
                         const int32_t * tokens, int32_t n_total, char ** err) {
    if (m == nullptr || m->ctx == nullptr || data == nullptr || size == 0 || tokens == nullptr ||
        seq < 0 || seq >= m->n_slots || start < 0 || start >= n_total) {
        set_err(err, "restore: out of range");
        return -1;
    }
    if (m->exact_only && start > 0) {
        set_err(err, "restore: delta state unsupported on recurrent/hybrid model");
        return -1;
    }
    auto * mem  = llama_get_memory(m->ctx);
    auto & have = m->seqs[seq];
    if (start == 0) {
        llama_memory_seq_rm(mem, seq, -1, -1);
        have.clear();
        m->seq_swa_min[seq] = 0;
        if (llama_state_seq_set_data(m->ctx, static_cast<const uint8_t *>(data), size, seq) != size) {
            llama_memory_seq_rm(mem, seq, -1, -1);
            set_err(err, "restore: state rejected by llama.cpp");
            return -1;
        }
        const llama_pos pmin = llama_memory_seq_pos_min(mem, seq);
        const llama_pos pmax = llama_memory_seq_pos_max(mem, seq);
        if (pmin < 0 || pmax + 1 != n_total) {
            llama_memory_seq_rm(mem, seq, -1, -1);
            set_err(err, "restore: restored span mismatch");
            return -1;
        }
        have.assign(tokens, tokens + n_total);
        if (m->exact_only) {
            m->seq_swa_min[seq] = n_total - 1;
        } else if (m->n_swa > 0) {
            m->seq_swa_min[seq] = std::max<int32_t>(static_cast<int32_t>(pmin), std::max<int32_t>(0, n_total - m->n_swa));
        } else {
            m->seq_swa_min[seq] = static_cast<int32_t>(pmin);
        }
    } else {
        // Delta over [start, n_total); seq must already hold tokens[0..start).
        if (static_cast<int32_t>(have.size()) != start || !std::equal(have.begin(), have.end(), tokens)) {
            set_err(err, "restore: slot does not hold the parent prefix");
            return -1;
        }
        const int32_t sc = m->scratch();
        llama_memory_seq_rm(mem, sc, -1, -1);
        if (llama_state_seq_set_data(m->ctx, static_cast<const uint8_t *>(data), size, sc) != size) {
            llama_memory_seq_rm(mem, sc, -1, -1);
            set_err(err, "restore: state rejected by llama.cpp");
            return -1;
        }
        const llama_pos sc_min = llama_memory_seq_pos_min(mem, sc);
        const llama_pos sc_max = llama_memory_seq_pos_max(mem, sc);
        if (sc_min < start || sc_max + 1 != n_total) {
            llama_memory_seq_rm(mem, sc, -1, -1);
            set_err(err, "restore: delta span overlaps parent or mismatches length");
            return -1;
        }
        llama_memory_seq_cp(mem, sc, seq, -1, -1);
        llama_memory_seq_rm(mem, sc, -1, -1);
        have.assign(tokens, tokens + n_total);
        if (m->n_swa > 0) {
            const int32_t serialized_tail = std::max<int32_t>(0, n_total - m->n_swa);
            if (serialized_tail > start) {
                m->seq_swa_min[seq] = std::max(m->seq_swa_min[seq], serialized_tail);
            }
        }
    }
    if (!swa_ok(m, seq, n_total)) {
        trim_seq(m, seq, 0);
        set_err(err, "restore: sliding-window cells missing");
        return -1;
    }
    return 0;
}

void ztde_str_free(char * s) {
    std::free(s);
}

} // extern "C"
