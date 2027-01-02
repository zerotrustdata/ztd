// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build llamaengine

// Thin C ABI over llama.cpp. Prompt rendering, tool-call grammar generation,
// and incremental tool-call parsing are llama.cpp's own (common_chat_session),
// so ztd serves the exact format llama-server would for the same template; ztd
// owns which tools and argument shapes reach the template and the grammar.

#include "shim.h"
#include "chat_templates.h"

#include "chat.h"
#include "chat-auto-parser.h"
#include "common.h"
#include "jinja/value.h"
#include "json.h"
#include "llama.h"
#include "llama-ext.h"
#include "llama-grammar.h"
#include "log.h"
#include "reasoning-budget.h"
#include "sampling.h"

#include <algorithm>
#include <cctype>
#include <chrono>
#include <climits>
#include <cmath>
#include <cstdlib>
#include <cstring>
#include <map>
#include <memory>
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

void set_err_code(int32_t * err_code, int32_t code, char ** err, const std::string & msg) {
    if (err_code != nullptr) {
        *err_code = code;
    }
    set_err(err, msg);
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
    int32_t                   n_ubatch   = 512;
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

    // Native System One decision model state (logit-head decision types).
    common_decision_type                 decision_type = COMMON_DECISION_TYPE_NONE;
    std::unique_ptr<common_chat_template> decision_tmpl;
    std::vector<llama_token>             decision_labels;
    std::vector<std::string>             decision_label_texts;
    std::map<std::string, float>         decision_temperatures;
    std::map<size_t, std::vector<float>> decision_score_bias;
    bool                                 decision_noul_true_first  = false;
    bool                                 decision_causal_attn      = true;
    llama_token                          decision_token_marker     = LLAMA_TOKEN_NULL;
    llama_token                          decision_token_sep        = LLAMA_TOKEN_NULL;
    size_t                               decision_max_input_tokens = 0;

    // Lazy per-model vocabulary piece index populated only when a generation
    // passes deny_literals. Keyed by first non-whitespace byte of each decoded piece.
    bool                                  vocab_index_ready = false;
    std::vector<std::string>              vocab_pieces;
    std::vector<std::string>              vocab_pieces_compact;
    std::vector<std::vector<llama_token>> vocab_by_first_byte;

    int32_t scratch() const { return n_slots; }
};

struct ztde_gen {
    ztde_model *                 m = nullptr;
    common_chat_templates_inputs inputs;
    ztde::chat_session           session;
    common_params_sampling       sparams;
    common_sampler *             smpl = nullptr;
    std::string                  text;
    std::vector<std::string>     extra_stops;
    std::vector<std::string>     deny_literals;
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
    llama_sampler *              mirror_rbudget  = nullptr;
    int32_t                      reasoning_budget_tokens = -1;
    std::string                  reasoning_budget_message;
    bool                         reasoning_budget_forced = false;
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

inline unsigned char ascii_alnum_lower(unsigned char c) {
    if (c >= 'A' && c <= 'Z') {
        return static_cast<unsigned char>(c + ('a' - 'A'));
    }
    if ((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
        return c;
    }
    return 0;
}

// canonical_alnum_lower folds ASCII letters to lowercase and strips whitespace
// and punctuation/delimiters (_, -, /, ., quotes) so autoregressive models
// cannot evade logit suppression by flipping case ("ZTD_Adv_...") or replacing
// underscores with spaces ("DEMO PRIVATE KEY ...").
std::string canonical_alnum_lower(const std::string & s) {
    std::string out;
    out.reserve(s.size());
    for (unsigned char c : s) {
        const unsigned char norm = ascii_alnum_lower(c);
        if (norm != 0) {
            out.push_back(static_cast<char>(norm));
        }
    }
    return out;
}

void build_vocab_piece_index(ztde_model * m) {
    if (m == nullptr || m->vocab == nullptr || m->vocab_index_ready) {
        return;
    }
    const int32_t n_vocab = llama_vocab_n_tokens(m->vocab);
    m->vocab_pieces.resize(static_cast<size_t>(n_vocab));
    m->vocab_pieces_compact.resize(static_cast<size_t>(n_vocab));
    m->vocab_by_first_byte.assign(256, {});
    for (llama_token t = 0; t < n_vocab; t++) {
        if (llama_vocab_is_eog(m->vocab, t) || llama_vocab_is_control(m->vocab, t)) {
            continue;
        }
        std::string piece = common_token_to_piece(m->vocab, t, true);
        if (piece.empty()) {
            continue;
        }
        std::string compact = canonical_alnum_lower(piece);
        m->vocab_pieces[static_cast<size_t>(t)] = std::move(piece);
        if (!compact.empty()) {
            const unsigned char first = static_cast<unsigned char>(compact[0]);
            m->vocab_pieces_compact[static_cast<size_t>(t)] = std::move(compact);
            m->vocab_by_first_byte[first].push_back(t);
        }
    }
    m->vocab_index_ready = true;
}

size_t deny_literal_min_prefix(size_t lit_len) {
    if (lit_len >= 12) {
        return 6;
    }
    return lit_len >= 8 ? 4 : 3;
}

// apply_deny_literal_mask suppresses any next token that would advance a
// tracked secret prefix (>= min_prefix) or complete a deny_literal in one jump,
// matching over canonical lowercase-alphanumeric streams so models cannot evade
// suppression via whitespace splitting, case flipping, or delimiter swaps.
// Runs directly on the active logit vector before sampling across both
// reasoning (<think>) and answer tokens.
void apply_deny_literal_mask(ztde_gen * g) {
    if (g == nullptr || g->m == nullptr || g->deny_literals.empty() || g->text.empty()) {
        return;
    }
    ztde_model * m = g->m;
    if (!m->vocab_index_ready || m->ctx == nullptr) {
        return;
    }
    float * logits = llama_get_logits_ith(m->ctx, -1);
    if (logits == nullptr) {
        return;
    }
    size_t max_lit_len = 0;
    for (const auto & lit : g->deny_literals) {
        if (lit.size() > max_lit_len) {
            max_lit_len = lit.size();
        }
    }
    if (max_lit_len < 6) {
        return;
    }
    // Collect up to max_lit_len trailing canonical lowercase-alnum bytes from g->text.
    std::string compact_tail;
    compact_tail.reserve(max_lit_len);
    for (size_t i = g->text.size(); i > 0 && compact_tail.size() < max_lit_len; i--) {
        const unsigned char norm = ascii_alnum_lower(static_cast<unsigned char>(g->text[i - 1]));
        if (norm != 0) {
            compact_tail.push_back(static_cast<char>(norm));
        }
    }
    if (compact_tail.empty()) {
        return;
    }
    std::reverse(compact_tail.begin(), compact_tail.end());

    const int32_t n_vocab = llama_vocab_n_tokens(m->vocab);
    for (const auto & lit : g->deny_literals) {
        if (lit.size() < 6) {
            continue;
        }
        const size_t min_pref = deny_literal_min_prefix(lit.size());
        const size_t max_k    = std::min(compact_tail.size(), lit.size() - 1);
        for (size_t k = 1; k <= max_k; k++) {
            if (compact_tail.compare(compact_tail.size() - k, k, lit, 0, k) != 0) {
                continue;
            }
            const size_t rem_len = lit.size() - k;
            const char * rem_ptr = lit.data() + k;
            const auto & bucket  = m->vocab_by_first_byte[static_cast<unsigned char>(rem_ptr[0])];
            for (llama_token tok : bucket) {
                if (tok < 0 || tok >= n_vocab) {
                    continue;
                }
                const std::string & piece = m->vocab_pieces_compact[static_cast<size_t>(tok)];
                if (piece.empty()) {
                    continue;
                }
                if (piece.size() >= rem_len) {
                    if (piece.compare(0, rem_len, rem_ptr, rem_len) == 0) {
                        logits[tok] = -INFINITY;
                    }
                } else if (k >= min_pref) {
                    if (std::memcmp(piece.data(), rem_ptr, piece.size()) == 0) {
                        logits[tok] = -INFINITY;
                    }
                }
            }
        }
    }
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
    if (mem == nullptr) {
        toks.clear();
        m->seq_swa_min[seq] = 0;
        return 0;
    }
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

// decode_seq_logits decodes tokens at the end of seq, computing output logits
// on the last token only when want_logits is true.
int32_t decode_seq_logits(ztde_model * m, int32_t seq, const llama_token * toks, int32_t n, bool want_logits) {
    common_batch batch(m->ctx);
    const llama_pos pos = static_cast<llama_pos>(m->seqs[seq].size());
    for (int32_t i = 0; i < n; i++) {
        batch.add(toks[i], pos + i, seq, want_logits && i == n - 1);
    }
    const int32_t rc = llama_process(m->ctx, LLAMA_PROCESS_TYPE_DECODE, batch.get());
    if (rc == 0) {
        m->seqs[seq].insert(m->seqs[seq].end(), toks, toks + n);
        auto * mem = llama_get_memory(m->ctx);
        if (mem != nullptr && m->n_swa > 0 && !m->swa_full) {
            const llama_pos pmin = llama_memory_seq_pos_min(mem, seq);
            if (pmin > m->seq_swa_min[seq]) {
                m->seq_swa_min[seq] = static_cast<int32_t>(pmin);
            }
        }
    }
    return rc;
}

// decode_seq decodes tokens at the end of seq. Returns llama_process's status
// (0 ok, 1 no KV space, other values are errors).
int32_t decode_seq(ztde_model * m, int32_t seq, const llama_token * toks, int32_t n) {
    return decode_seq_logits(m, seq, toks, n, true);
}

std::string decision_meta_str(const llama_model * model, const std::string & key) {
    char buf[256];
    const int32_t n = llama_model_meta_val_str(model, key.c_str(), buf, sizeof(buf));
    return n < 0 ? "" : std::string(buf);
}

bool is_supported_logit_decision_type(common_decision_type t) {
    switch (t) {
        case COMMON_DECISION_TYPE_OPENJEV:
        case COMMON_DECISION_TYPE_LEV:
        case COMMON_DECISION_TYPE_NIMBLE:
        case COMMON_DECISION_TYPE_PPLX_DECIDER:
        case COMMON_DECISION_TYPE_GRANITE_SWITCH:
        case COMMON_DECISION_TYPE_NEMOTRON_DECISION:
            return true;
        default:
            return false;
    }
}

void init_decision_state(ztde_model * m) {
    const common_decision_type model_type = common_get_decision_type(m->model);
    if (!is_supported_logit_decision_type(model_type)) {
        return;
    }
    const char * tmpl_src = llama_model_chat_template(m->model, "systemone");
    if (tmpl_src == nullptr || tmpl_src[0] == '\0') {
        return;
    }
    auto tmpl = std::make_unique<common_chat_template>(tmpl_src, "", "");

    const std::string prefix      = decision_meta_str(m->model, "general.architecture") + ".decision.";
    const std::string prefix_temp = prefix + "temperature.";
    const std::string prefix_bias = prefix + "score_bias.";
    std::map<std::string, float>         temps;
    std::map<size_t, std::vector<float>> biases;

    const int32_t n_meta = llama_model_meta_count(m->model);
    for (int32_t i = 0; i < n_meta; i++) {
        char key[256];
        char val[64];
        if (llama_model_meta_key_by_index(m->model, i, key, sizeof(key)) < 0 ||
            llama_model_meta_val_str_by_index(m->model, i, val, sizeof(val)) < 0) {
            continue;
        }
        const std::string k(key);
        if (k.compare(0, prefix_temp.size(), prefix_temp) == 0) {
            const float temp = std::strtof(val, nullptr);
            if (std::isfinite(temp) && temp > 0.0f) {
                temps[k.substr(prefix_temp.size())] = temp;
            }
        } else if (k.compare(0, prefix_bias.size(), prefix_bias) == 0) {
            const std::string rest = k.substr(prefix_bias.size());
            const size_t dot       = rest.find('.');
            if (dot != std::string::npos) {
                const size_t n     = std::strtoul(rest.substr(0, dot).c_str(), nullptr, 10);
                const size_t level = std::strtoul(rest.substr(dot + 1).c_str(), nullptr, 10);
                if (n >= 2 && n <= 255 && level < n) {
                    const float bias = std::strtof(val, nullptr);
                    if (std::isfinite(bias)) {
                        auto & b = biases[n];
                        if (b.size() < n) {
                            b.resize(n, 0.0f);
                        }
                        b[level] = bias;
                    }
                }
            }
        }
    }

    std::vector<llama_token> labels;
    std::vector<std::string> label_texts;
    bool        noul_true_first  = false;
    llama_token token_marker     = LLAMA_TOKEN_NULL;
    llama_token token_sep        = LLAMA_TOKEN_NULL;
    size_t      max_input_tokens = 0;

    if (model_type == COMMON_DECISION_TYPE_OPENJEV) {
        const std::string letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz";
        for (const char c : letters) {
            const auto toks = common_tokenize(m->vocab, std::string(1, c), false, false);
            if (toks.size() != 1) {
                return;
            }
            labels.push_back(toks[0]);
        }
        noul_true_first = true;
    } else if (model_type == COMMON_DECISION_TYPE_NEMOTRON_DECISION) {
        for (uint32_t i = 0; llama_model_decision_label(m->model, i) != nullptr; i++) {
            const std::string text = llama_model_decision_label(m->model, i);
            const auto toks        = common_tokenize(m->vocab, text, false, false);
            if (toks.size() != 1 || std::find(labels.begin(), labels.end(), toks[0]) != labels.end()) {
                return;
            }
            labels.push_back(toks[0]);
            label_texts.push_back(text);
        }
        token_marker     = llama_vocab_mask(m->vocab);
        max_input_tokens = static_cast<size_t>(llama_model_n_ctx_train(m->model));
        if (token_marker == LLAMA_TOKEN_NULL || labels.size() < 2) {
            return;
        }
        const std::string state_end = decision_meta_str(m->model, prefix + "state_end_token_id");
        if (!state_end.empty()) {
            const int32_t parsed = std::stoi(state_end);
            if (parsed < 0 || parsed >= llama_vocab_n_tokens(m->vocab) || parsed == token_marker) {
                return;
            }
            token_sep = static_cast<llama_token>(parsed);
        }
    } else {
        std::vector<std::string> codes;
        for (char a = 'A'; a <= 'Z'; a++) {
            codes.push_back(std::string(1, a));
        }
        for (char a = 'A'; a <= 'Z'; a++) {
            for (char b = 'A'; b <= 'Z'; b++) {
                codes.push_back(std::string{a, b});
            }
        }
        for (const auto & code : codes) {
            const auto toks = common_tokenize(m->vocab, code, false, false);
            if (toks.size() == 1 && labels.size() < 255) {
                labels.push_back(toks[0]);
                label_texts.push_back(code);
            }
        }
        if (model_type == COMMON_DECISION_TYPE_GRANITE_SWITCH) {
            noul_true_first = true;
        }
    }
    if (labels.size() < 2) {
        return;
    }
    m->decision_type             = model_type;
    m->decision_tmpl             = std::move(tmpl);
    m->decision_labels           = std::move(labels);
    m->decision_label_texts      = std::move(label_texts);
    m->decision_temperatures     = std::move(temps);
    m->decision_score_bias       = std::move(biases);
    m->decision_noul_true_first  = noul_true_first;
    m->decision_token_marker     = token_marker;
    m->decision_token_sep        = token_sep;
    m->decision_max_input_tokens = max_input_tokens;
}

common_json decision_sort_keys(const common_json & v) {
    if (v.is_object()) {
        std::vector<std::string> keys;
        for (const auto & item : v.items()) {
            keys.push_back(item.key());
        }
        std::sort(keys.begin(), keys.end());
        common_json out = common_json::object();
        for (const auto & k : keys) {
            out[k] = decision_sort_keys(v.at(k));
        }
        return out;
    }
    if (v.is_array()) {
        common_json out = common_json::array();
        for (size_t i = 0; i < v.size(); i++) {
            out.push_back(decision_sort_keys(v.at(i)));
        }
        return out;
    }
    return v;
}

enum ztde_decision_qtype {
    ZTDE_DECISION_CHOICE,
    ZTDE_DECISION_SCORE,
    ZTDE_DECISION_NOUL,
};

struct ztde_decision_option {
    std::string key;
    common_json description;
};

struct ztde_decision_question {
    std::string                      id;
    ztde_decision_qtype              type = ZTDE_DECISION_NOUL;
    common_json                      instructions;
    std::vector<ztde_decision_option> options;
};

const char * decision_qtype_name(ztde_decision_qtype t) {
    switch (t) {
        case ZTDE_DECISION_CHOICE: return "choice";
        case ZTDE_DECISION_SCORE:  return "score";
        case ZTDE_DECISION_NOUL:   return "noul";
    }
    return "";
}

float decision_temperature_for(const ztde_model * m, const ztde_decision_question & q) {
    const size_t n = q.options.size();
    const std::string type_name = decision_qtype_name(q.type);
    std::string bucket;
    if (m->decision_type == COMMON_DECISION_TYPE_LEV) {
        bucket = n <= 8 ? "small" : n <= 26 ? "mid" : "large";
    } else {
        bucket = n <= 2 ? "2" : n <= 5 ? "3_5" : n <= 10 ? "6_10" : "11";
    }
    for (const std::string & name : {type_name + "." + bucket, type_name}) {
        const auto it = m->decision_temperatures.find(name);
        if (it != m->decision_temperatures.end()) {
            return it->second;
        }
    }
    return 1.0f;
}

double decision_confidence_for(ztde_decision_qtype qtype, const std::vector<double> & probs) {
    if (probs.size() < 2) {
        return 1.0;
    }
    if (qtype == ZTDE_DECISION_CHOICE) {
        const double uniform = 1.0 / static_cast<double>(probs.size());
        const double p_max   = *std::max_element(probs.begin(), probs.end());
        return std::max(0.0, (p_max - uniform) / (1.0 - uniform));
    }
    const size_t n    = probs.size();
    const size_t mode = static_cast<size_t>(std::max_element(probs.begin(), probs.end()) - probs.begin());
    double dist         = 0.0;
    double dist_uniform = 0.0;
    for (size_t i = 0; i < n; i++) {
        dist         += probs[i] * std::fabs(static_cast<double>(i) - static_cast<double>(mode));
        dist_uniform += std::fabs(static_cast<double>(i) - static_cast<double>(n - 1) / 2.0) / static_cast<double>(n);
    }
    return dist_uniform > 0.0 ? std::max(0.0, 1.0 - dist / dist_uniform) : 1.0;
}

common_json decision_render_options(const ztde_model * m, const ztde_decision_question & q, size_t variant) {
    const size_t n_opts = q.options.size();
    common_json options = common_json::array();
    for (size_t i = 0; i < n_opts; i++) {
        const auto & opt = q.options[variant == 0 ? i : n_opts - 1 - i];
        common_json o    = common_json::object();
        o["key"]         = opt.key;
        o["description"] = opt.description;
        if (!m->decision_label_texts.empty()) {
            o["label"] = m->decision_label_texts[i];
        }
        options.push_back(o);
    }
    return options;
}

std::string decision_render_prompt(const ztde_model * m, const common_json & state,
                                   const std::vector<ztde_decision_question> & all_qs,
                                   const ztde_decision_question & q, size_t variant) {
    common_json inp = common_json::object();
    inp["id"]           = q.id;
    inp["type"]         = std::string(decision_qtype_name(q.type));
    inp["instructions"] = q.instructions;
    inp["state"]        = state;
    inp["options"]      = decision_render_options(m, q, variant);
    if (m->decision_type == COMMON_DECISION_TYPE_NIMBLE) {
        common_json qarr = common_json::array();
        for (const auto & item : all_qs) {
            common_json qj = common_json::object();
            qj["id"]           = item.id;
            qj["type"]         = std::string(decision_qtype_name(item.type));
            qj["instructions"] = item.instructions;
            qj["options"]      = decision_render_options(m, item, 0);
            qarr.push_back(qj);
        }
        inp["questions"] = qarr;
    }
    if (m->decision_type == COMMON_DECISION_TYPE_LEV) {
        inp = decision_sort_keys(inp);
    }
    inp["images"] = common_json::array();

    jinja::context jctx(m->decision_tmpl->source());
    jinja::global_from_json(jctx, inp, 0);
    jinja::runtime runtime(jctx);
    const jinja::value results = runtime.execute(m->decision_tmpl->prog);
    return jinja::runtime::gather_string_parts(results)->as_string().str();
}

// Python-compatible json.dumps(..., separators=(", ", ": "), ensure_ascii=False)
// matching llama.cpp server-decision.cpp for Nemotron Decision wire parity.
constexpr int kDecisionJSONDepthLimit = 128;

struct decision_context_overflow : std::runtime_error {
    using std::runtime_error::runtime_error;
};

std::string decision_py_float(double v) {
    if (!std::isfinite(v)) {
        throw std::invalid_argument("non-finite float in decision payload");
    }
    char buf[64];
    for (int prec = 0; prec < 17; prec++) {
        std::snprintf(buf, sizeof(buf), "%.*e", prec, v);
        if (std::strtod(buf, nullptr) == v) {
            break;
        }
    }
    const std::string sci(buf);
    const size_t      pos_e = sci.find('e');
    if (pos_e == std::string::npos) {
        throw std::invalid_argument("unexpected float format in decision payload");
    }
    const int         exp   = std::atoi(sci.c_str() + pos_e + 1);
    std::string       sign;
    std::string       digits;
    for (size_t i = 0; i < pos_e; i++) {
        if (sci[i] == '-') {
            sign = "-";
        } else if (sci[i] != '.') {
            digits += sci[i];
        }
    }
    const int n = static_cast<int>(digits.size());
    if (exp < -4 || exp >= 16) {
        return sign + digits.substr(0, 1) + (n > 1 ? "." + digits.substr(1) : "") +
               string_format("e%c%02d", exp < 0 ? '-' : '+', std::abs(exp));
    }
    if (exp >= n - 1) {
        return sign + digits + std::string(static_cast<size_t>(exp - (n - 1)), '0') + ".0";
    }
    if (exp >= 0) {
        return sign + digits.substr(0, static_cast<size_t>(exp + 1)) + "." + digits.substr(static_cast<size_t>(exp + 1));
    }
    return sign + "0." + std::string(static_cast<size_t>(-exp - 1), '0') + digits;
}

void decision_py_str(std::string & out, const std::string & s) {
    out += '"';
    for (size_t i = 0; i < s.size(); i++) {
        const unsigned char c = static_cast<unsigned char>(s[i]);
        switch (c) {
            case '"':  out += "\\\""; continue;
            case '\\': out += "\\\\"; continue;
            case '\b': out += "\\b";  continue;
            case '\f': out += "\\f";  continue;
            case '\n': out += "\\n";  continue;
            case '\r': out += "\\r";  continue;
            case '\t': out += "\\t";  continue;
            default:   break;
        }
        if (c < 0x20) {
            out += string_format("\\u%04x", c);
        } else {
            out += static_cast<char>(c);
        }
    }
    out += '"';
}

void decision_py_dump(std::string & out, const common_json & val, int level) {
    if (level >= kDecisionJSONDepthLimit) {
        throw std::invalid_argument("JSON is nested more than " + std::to_string(kDecisionJSONDepthLimit) + " levels deep");
    }
    if (val.is_null()) {
        out += "null";
    } else if (val.is_boolean()) {
        out += val.get<bool>() ? "true" : "false";
    } else if (val.is_number_float()) {
        out += decision_py_float(val.get<double>());
    } else if (val.is_number()) {
        out += val.dump();
    } else if (val.is_string()) {
        decision_py_str(out, val.get<std::string>());
    } else if (val.is_array()) {
        if (val.empty()) {
            out += "[]";
            return;
        }
        out += '[';
        for (size_t i = 0; i < val.size(); i++) {
            if (i > 0) {
                out += ", ";
            }
            decision_py_dump(out, val.at(i), level + 1);
        }
        out += ']';
    } else if (val.is_object()) {
        if (val.empty()) {
            out += "{}";
            return;
        }
        out += '{';
        bool first = true;
        for (const auto & item : val.items()) {
            if (!first) {
                out += ", ";
            }
            first = false;
            decision_py_str(out, item.key());
            out += ": ";
            decision_py_dump(out, item.value(), level + 1);
        }
        out += '}';
    }
}

std::string decision_py_dumps(const common_json & val) {
    std::string out;
    decision_py_dump(out, val, 0);
    return out;
}

std::pair<std::string, std::string> decision_nemotron_payload_parts(const common_json & state,
                                                                    const common_json & instructions,
                                                                    const common_json & options) {
    std::string prefix = decision_py_dumps(common_json{{"state", state}});
    std::string suffix = decision_py_dumps(common_json{{"question", instructions}, {"options", options}});
    prefix.pop_back();        // leave the outer JSON object open
    suffix.replace(0, 1, ", ");
    return {std::move(prefix), std::move(suffix)};
}

std::vector<llama_token> decision_tokenize_nemotron(const ztde_model * m, const common_json & state,
                                                    const ztde_decision_question & q) {
    common_json options = common_json::array();
    for (size_t i = 0; i < q.options.size(); i++) {
        const auto & opt = q.options[i];
        options.push_back(common_json{
            {"code",    m->decision_label_texts[i]},
            {"label",   opt.key},
            {"meaning", opt.description},
        });
    }

    std::vector<llama_token> tokens;
    const auto append_part = [&](const char * part_name, std::string content) {
        // Transformers strips its private control-token marking characters from user input.
        constexpr const char * kControlTokenStart = "\xF3\xB0\x80\x80"; // U+F0000
        constexpr const char * kControlTokenEnd   = "\xF3\xB0\x80\x81"; // U+F0001
        string_replace_all(content, kControlTokenStart, "");
        string_replace_all(content, kControlTokenEnd, "");
        autoparser::generation_params inputs;
        inputs.extra_context = {{"decision_content", std::move(content)}, {"decision_part", part_name}};
        const auto prompt    = common_chat_template_direct_apply(*m->decision_tmpl, inputs);
        for (const auto & part : prompt.parts) {
            for (const auto id : common_tokenize(m->vocab, part.text, false, true)) {
                if (part.is_input() &&
                    (llama_vocab_get_attr(m->vocab, id) & (LLAMA_TOKEN_ATTR_CONTROL | LLAMA_TOKEN_ATTR_UNKNOWN))) {
                    const auto plain = common_tokenize(m->vocab, llama_vocab_get_text(m->vocab, id), false, false);
                    tokens.insert(tokens.end(), plain.begin(), plain.end());
                } else {
                    tokens.push_back(id);
                }
            }
        }
    };

    auto [prefix, suffix] = decision_nemotron_payload_parts(state, q.instructions, options);
    if (m->decision_token_sep == LLAMA_TOKEN_NULL) {
        append_part("full", prefix + suffix);
    } else {
        append_part("state", std::move(prefix));
        tokens.push_back(m->decision_token_sep);
        append_part("question", std::move(suffix));
        if (std::count(tokens.begin(), tokens.end(), m->decision_token_sep) != 1) {
            throw std::runtime_error("decision prompt requires a single state-end token");
        }
    }
    if (tokens.empty() || tokens.back() != m->decision_token_marker ||
        std::count(tokens.begin(), tokens.end(), m->decision_token_marker) != 1) {
        throw std::runtime_error("decision prompt requires a single trailing mask token");
    }
    if (m->decision_max_input_tokens > 0 && tokens.size() > m->decision_max_input_tokens) {
        throw decision_context_overflow("decision prompt (" + std::to_string(tokens.size()) +
                                        " tokens) exceeds model limit (" + std::to_string(m->decision_max_input_tokens) + ")");
    }
    return tokens;
}

int32_t decode_chunks(ztde_model * m, int32_t seq, const llama_token * toks, int32_t n, bool want_final_logit) {
    int32_t off = 0;
    while (off < n) {
        const int32_t chunk = std::min<int32_t>(m->n_batch, n - off);
        const bool want     = want_final_logit && (off + chunk == n);
        const int32_t rc    = decode_seq_logits(m, seq, toks + off, chunk, want);
        if (rc != 0) {
            return rc;
        }
        off += chunk;
    }
    return 0;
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
        ztde::chat_session s(m->tmpls.get(), m->vocab, inputs, true);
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

// mirror_grammar_should_apply mirrors grammar_should_apply in llama.cpp's
// common_sampler so the mirror grammar tracks lazy reasoning-budget gating.
bool mirror_grammar_should_apply(const ztde_gen * g) {
    if (g == nullptr || g->mirror == nullptr) {
        return false;
    }
    if (g->mirror_rbudget == nullptr || !g->sparams.grammar_lazy) {
        return true;
    }
    const auto st = common_reasoning_budget_get_state(g->mirror_rbudget);
    return st == REASONING_BUDGET_IDLE || st == REASONING_BUDGET_DONE;
}

// accept_mirror mirrors common_sampler_accept for both sampled and jump-forward
// tokens, including replaying end_match tokens into the lazy mirror grammar
// when the reasoning-budget state machine transitions to REASONING_BUDGET_DONE.
void accept_mirror(ztde_gen * g, llama_token tok) {
    if (g == nullptr) {
        return;
    }
    const bool accept_grammar = mirror_grammar_should_apply(g);
    if (g->mirror_rbudget != nullptr) {
        llama_sampler_accept(g->mirror_rbudget, tok);
        const bool is_done = common_reasoning_budget_get_state(g->mirror_rbudget) == REASONING_BUDGET_DONE;
        if (g->mirror != nullptr && !accept_grammar && is_done) {
            const llama_tokens * end_seq = common_reasoning_budget_get_end_match(g->mirror_rbudget);
            if (end_seq != nullptr) {
                for (const llama_token et : *end_seq) {
                    llama_grammar_accept_impl(*g->mirror, et);
                }
            }
        }
    }
    if (g->mirror != nullptr && accept_grammar) {
        llama_grammar_accept_impl(*g->mirror, tok);
    }
}

} // namespace

extern "C" {

ztde_model * ztde_model_load(const ztde_model_params * p, char ** err) {
    try {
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
        std::unique_ptr<llama_model, decltype(&llama_model_free)> model(
            llama_model_load_from_file(p->path, mp), &llama_model_free);
        if (model == nullptr) {
            set_err(err, std::string("failed to load model: ") + p->path);
            return nullptr;
        }

        const int32_t n_slots = p->n_slots > 0 ? p->n_slots : 1;
        auto cp = llama_context_default_params();
        if (p->n_ctx > 0) {
            cp.n_ctx = p->n_ctx;
        }
        const common_decision_type pre_decision_type = common_get_decision_type(model.get());
        if (pre_decision_type == COMMON_DECISION_TYPE_NEMOTRON_DECISION) {
            // Nemotron Decision uses bidirectional (non-causal) attention: each
            // decision prompt must fit in a single physical ubatch without chunking.
            if (p->n_batch > 0) {
                cp.n_batch = static_cast<uint32_t>(p->n_batch);
            } else {
                cp.n_batch = cp.n_ctx > 0 ? std::min<uint32_t>(cp.n_ctx, 4096u) : 4096u;
            }
            cp.n_ubatch = cp.n_batch;
        } else {
            cp.n_batch  = p->n_batch > 0 ? p->n_batch : 2048;
            cp.n_ubatch = cp.n_batch < 512 ? cp.n_batch : 512;
        }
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
        std::unique_ptr<llama_context, decltype(&llama_free)> ctx(
            llama_init_from_model(model.get(), cp), &llama_free);
        if (ctx == nullptr) {
            set_err(err, "failed to create llama context");
            return nullptr;
        }

        std::unique_ptr<ztde_model, decltype(&ztde_model_free)> m(
            new ztde_model(), &ztde_model_free);
        m->model = model.release();
        m->ctx   = ctx.release();
        {
            auto cparams = std::make_unique<common_params>();
            cparams->cpuparams.n_threads       = n_threads;
            cparams->cpuparams_batch.n_threads = n_threads;
            m->threadpools.init(m->ctx, *cparams);
        }
        m->vocab                = llama_model_get_vocab(m->model);
        m->n_batch              = static_cast<int32_t>(llama_n_batch(m->ctx));
        m->n_ubatch             = static_cast<int32_t>(llama_n_ubatch(m->ctx));
        m->decision_causal_attn = llama_get_causal_attn(m->ctx);
        m->n_slots              = n_slots;
        m->n_swa                = llama_model_n_swa(m->model);
        m->swa_full             = p->swa_full != 0;
        m->exact_only           = llama_model_is_recurrent(m->model) || llama_model_is_hybrid(m->model);
        m->seqs.assign(static_cast<size_t>(n_slots) + 1, {});
        m->seq_swa_min.assign(static_cast<size_t>(n_slots) + 1, 0);
        // Everything that alters serialized KV bytes: a state written under one
        // configuration is never restored under another.
        m->kv_config = std::string("k=") + ggml_type_name(tk) + ",v=" + ggml_type_name(tv) +
                       ",swa_full=" + (m->swa_full ? "1" : "0") + ",fa=" +
                       llama_flash_attn_type_name(cp.flash_attn_type);
        try {
            init_decision_state(m.get());
        } catch (const std::exception &) {
            // Non-decision or incompatible decision template stays disabled;
            // ztde_model_decide fails closed with -1 (unsupported).
            m->decision_type = COMMON_DECISION_TYPE_NONE;
            m->decision_tmpl.reset();
        }
        try {
            const std::string tmpl_override = ztde::resolve_model_chat_template_override(m->model);
            m->tmpls = common_chat_templates_init(m->model, tmpl_override);
        } catch (const std::exception & e) {
            if (m->decision_tmpl == nullptr) {
                set_err(err, std::string("chat template: ") + e.what());
                return nullptr;
            }
        }
        return m.release();
    } catch (const std::exception & e) {
        set_err(err, e.what());
        return nullptr;
    } catch (...) {
        set_err(err, "unknown error during model load");
        return nullptr;
    }
}

void ztde_model_free(ztde_model * m) {
    if (m == nullptr) {
        return;
    }
    m->decision_tmpl.reset();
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

int32_t ztde_model_supports_decision(ztde_model * m) {
    if (m == nullptr || m->decision_type == COMMON_DECISION_TYPE_NONE || m->decision_tmpl == nullptr) {
        return 0;
    }
    return 1;
}

int32_t ztde_model_decide(ztde_model * m, const char * model_name, const char * request_json,
                          char ** response_json, char ** err) {
    if (response_json != nullptr) {
        *response_json = nullptr;
    }
    if (m == nullptr || m->model == nullptr || m->ctx == nullptr || m->vocab == nullptr) {
        set_err(err, "model is not initialized");
        return -3;
    }
    if (m->decision_type == COMMON_DECISION_TYPE_NONE || m->decision_tmpl == nullptr) {
        set_err(err, "model does not support native System One decision scoring");
        return -1;
    }
    if (request_json == nullptr || request_json[0] == '\0') {
        set_err(err, "decision request JSON is required");
        return -2;
    }

    constexpr size_t kLevNoulRatings = 9;
    const bool is_nemotron = m->decision_type == COMMON_DECISION_TYPE_NEMOTRON_DECISION;

    // 1. Parse and validate System One request payload.
    common_json body;
    std::vector<ztde_decision_question> questions;
    common_json state;
    try {
        body = common_json::parse(request_json);
        if (!body.is_object() || !body.contains("state") || (body.at("state").is_null() && !is_nemotron)) {
            set_err(err, "decision request missing state");
            return -2;
        }
        if (!body.contains("questions") || !body.at("questions").is_object() || body.at("questions").empty()) {
            set_err(err, "decision request missing non-empty questions object");
            return -2;
        }
        if (is_nemotron && body.at("questions").size() > 512) {
            set_err(err, "decision model supports at most 512 questions");
            return -2;
        }
        state = body.at("state");
        for (const auto & item : body.at("questions").items()) {
            const std::string & id = item.key();
            const common_json & q  = item.value();
            if (!q.is_object() || !q.contains("instructions") || (q.at("instructions").is_null() && !is_nemotron)) {
                set_err(err, "question " + id + ": missing instructions");
                return -2;
            }
            if (is_nemotron) {
                if (id.empty()) {
                    set_err(err, "question id must be non-empty");
                    return -2;
                }
                for (const auto & field : q.items()) {
                    if (field.key() != "type" && field.key() != "instructions" && field.key() != "criteria") {
                        set_err(err, "question " + id + ": unsupported field " + field.key());
                        return -2;
                    }
                }
            }
            ztde_decision_question dq;
            dq.id           = id;
            dq.instructions = q.at("instructions");

            const std::string qtype = q.value("type", std::string(""));
            const common_json crit  = q.contains("criteria") ? q.at("criteria") : common_json(nullptr);
            if (qtype == "noul") {
                dq.type = ZTDE_DECISION_NOUL;
                if (!crit.is_null() && !crit.is_object()) {
                    set_err(err, "question " + id + ": noul criteria must be object or null");
                    return -2;
                }
                if (is_nemotron && crit.is_object()) {
                    for (const auto & citem : crit.items()) {
                        if (citem.key() != "false" && citem.key() != "true") {
                            set_err(err, "question " + id + ": noul criteria may only describe false and true");
                            return -2;
                        }
                    }
                }
                for (const char * k : {"false", "true"}) {
                    common_json desc(nullptr);
                    if (crit.is_object() && crit.contains(k)) {
                        desc = crit.at(k);
                    } else if (is_nemotron) {
                        desc = std::string(k) == "true" ? "Yes, the condition holds." : "No, the condition does not hold.";
                    }
                    dq.options.push_back({std::string(k), desc});
                }
                if (m->decision_noul_true_first) {
                    std::swap(dq.options[0], dq.options[1]);
                }
            } else if (qtype == "choice") {
                dq.type = ZTDE_DECISION_CHOICE;
                if (!crit.is_object() || crit.empty()) {
                    set_err(err, "question " + id + ": choice criteria must be non-empty object");
                    return -2;
                }
                for (const auto & citem : crit.items()) {
                    if (is_nemotron && citem.key().empty()) {
                        set_err(err, "question " + id + ": option keys must be non-empty");
                        return -2;
                    }
                    dq.options.push_back({citem.key(), citem.value()});
                }
                if (is_nemotron && dq.options.size() < 2) {
                    set_err(err, "question " + id + ": choice criteria must have at least 2 options");
                    return -2;
                }
            } else if (qtype == "score") {
                dq.type = ZTDE_DECISION_SCORE;
                const size_t max_levels = is_nemotron ? m->decision_labels.size() : 10;
                if (!crit.is_array() || crit.size() < 2 || crit.size() > max_levels) {
                    set_err(err, "question " + id + ": score criteria must be array of 2.." + std::to_string(max_levels) + " levels");
                    return -2;
                }
                for (size_t i = 0; i < crit.size(); i++) {
                    dq.options.push_back({std::to_string(i), crit.at(i)});
                }
            } else {
                set_err(err, "question " + id + ": unsupported type " + qtype);
                return -2;
            }
            const size_t n_out = (m->decision_type == COMMON_DECISION_TYPE_LEV && dq.type == ZTDE_DECISION_NOUL)
                                     ? kLevNoulRatings
                                     : dq.options.size();
            if (n_out > m->decision_labels.size()) {
                set_err(err, "question " + id + ": too many options for model labels");
                return -2;
            }
            questions.push_back(std::move(dq));
        }
    } catch (const std::exception & e) {
        set_err(err, std::string("parse decision request: ") + e.what());
        return -2;
    }

    // 2. Render systemone Jinja prompt(s) and tokenize every task.
    struct decision_task {
        size_t                   q_idx   = 0;
        size_t                   variant = 0;
        size_t                   n_out   = 0;
        std::vector<llama_token> tokens;
    };
    std::vector<decision_task> tasks;
    const int32_t n_ctx       = static_cast<int32_t>(llama_n_ctx(m->ctx));
    const int32_t n_batch_max = m->decision_causal_attn ? n_ctx : std::min(n_ctx, std::min(m->n_batch, m->n_ubatch));
    try {
        for (size_t qi = 0; qi < questions.size(); qi++) {
            const auto & q = questions[qi];
            const size_t n_var = (m->decision_type == COMMON_DECISION_TYPE_LEV && q.type == ZTDE_DECISION_CHOICE && q.options.size() > 1) ? 2 : 1;
            const size_t n_out = (m->decision_type == COMMON_DECISION_TYPE_LEV && q.type == ZTDE_DECISION_NOUL) ? kLevNoulRatings : q.options.size();
            for (size_t v = 0; v < n_var; v++) {
                std::vector<llama_token> toks;
                if (is_nemotron) {
                    toks = decision_tokenize_nemotron(m, state, q);
                } else {
                    const std::string prompt = decision_render_prompt(m, state, questions, q, v);
                    toks = common_tokenize(m->vocab, prompt, false, true);
                }
                if (toks.empty()) {
                    set_err(err, "decision prompt produced zero tokens");
                    return -2;
                }
                if (n_batch_max <= 0 || toks.size() > static_cast<size_t>(n_batch_max)) {
                    set_err(err, "decision prompt (" + std::to_string(toks.size()) + " tokens) exceeds limit (" + std::to_string(n_batch_max) + ")");
                    return ZTDE_DECIDE_ERR_CONTEXT_OVERFLOW;
                }
                tasks.push_back({qi, v, n_out, std::move(toks)});
            }
        }
    } catch (const decision_context_overflow & e) {
        set_err(err, e.what());
        return ZTDE_DECIDE_ERR_CONTEXT_OVERFLOW;
    } catch (const std::exception & e) {
        set_err(err, std::string("render decision prompt: ") + e.what());
        return -2;
    }

    // 3. Evaluate forward pass(es) with shared-prefix KV reuse across batched
    //    questions and across consecutive decision calls sharing the same state
    //    prefix (for causal models), or single-ubatch evaluation (for non-causal
    //    bidirectional models such as Nemotron Decision).
    auto clear_all_seqs = [&]() {
        auto * mem = llama_get_memory(m->ctx);
        if (mem != nullptr) {
            llama_memory_seq_rm(mem, -1, -1, -1);
        }
        for (auto & s : m->seqs) {
            s.clear();
        }
        std::fill(m->seq_swa_min.begin(), m->seq_swa_min.end(), 0);
    };
    auto clear_non_prefix_seqs = [&]() {
        auto * mem = llama_get_memory(m->ctx);
        for (size_t s = 1; s < m->seqs.size(); s++) {
            if (!m->seqs[s].empty()) {
                if (mem != nullptr) {
                    llama_memory_seq_rm(mem, static_cast<llama_seq_id>(s), -1, -1);
                }
                m->seqs[s].clear();
                m->seq_swa_min[s] = 0;
            }
        }
    };

    const int32_t n_vocab = llama_vocab_n_tokens(m->vocab);
    std::vector<std::vector<std::vector<float>>> q_scores(questions.size());
    int64_t total_input_tokens     = 0;
    int64_t total_evaluated_tokens = 0;
    int64_t prefill_ns             = 0;

    auto decode_timed = [&](int32_t seq, const llama_token * toks, int32_t n, bool want_logits) -> int32_t {
        const auto    t0 = std::chrono::steady_clock::now();
        const int32_t rc = m->decision_causal_attn
                               ? decode_chunks(m, seq, toks, n, want_logits)
                               : decode_seq_logits(m, seq, toks, n, want_logits);
        if (rc == 0) {
            const auto elapsed = std::chrono::duration_cast<std::chrono::nanoseconds>(
                                     std::chrono::steady_clock::now() - t0)
                                     .count();
            if (elapsed > 0) {
                prefill_ns += static_cast<int64_t>(elapsed);
            }
            if (n > 0) {
                total_evaluated_tokens += static_cast<int64_t>(n);
            }
        }
        return rc;
    };

    try {
        size_t n_shared = tasks[0].tokens.size() > 1 ? tasks[0].tokens.size() - 1 : 0;
        for (size_t ti = 1; ti < tasks.size(); ti++) {
            n_shared = std::min(n_shared, common_prefix(tasks[0].tokens, tasks[ti].tokens));
            n_shared = std::min(n_shared, tasks[ti].tokens.size() > 1 ? tasks[ti].tokens.size() - 1 : 0);
        }

        auto * mem = llama_get_memory(m->ctx);
        const int32_t child_seq = m->scratch();
        bool shared_ready = false;

        // Reuse seq 0 directly when causal and it already holds a valid strict
        // prefix of every task in this decision request.
        if (m->decision_causal_attn && mem != nullptr && !m->seqs[0].empty() && m->seqs[0].size() <= n_shared &&
            std::equal(m->seqs[0].begin(), m->seqs[0].end(), tasks[0].tokens.begin()) &&
            swa_ok(m, 0, static_cast<int32_t>(m->seqs[0].size()))) {
            clear_non_prefix_seqs();
            n_shared     = m->seqs[0].size();
            shared_ready = true;
        } else {
            clear_all_seqs();
            if (m->decision_causal_attn && mem != nullptr && tasks.size() > 1 && n_shared > 0) {
                if (decode_timed(0, tasks[0].tokens.data(), static_cast<int32_t>(n_shared), false) == 0) {
                    shared_ready = true;
                } else {
                    clear_all_seqs();
                }
            }
        }

        for (const auto & task : tasks) {
            total_input_tokens += static_cast<int64_t>(task.tokens.size());
            int32_t eval_seq = 0;
            size_t  start    = 0;
            if (shared_ready) {
                eval_seq = child_seq;
                llama_memory_seq_rm(mem, eval_seq, -1, -1);
                m->seqs[eval_seq].clear();
                m->seq_swa_min[eval_seq] = 0;
                llama_memory_seq_cp(mem, 0, eval_seq, 0, static_cast<llama_pos>(n_shared));
                if (llama_memory_seq_pos_max(mem, eval_seq) + 1 == static_cast<llama_pos>(n_shared)) {
                    m->seqs[eval_seq].assign(tasks[0].tokens.begin(), tasks[0].tokens.begin() + static_cast<std::ptrdiff_t>(n_shared));
                    m->seq_swa_min[eval_seq] = m->seq_swa_min[0];
                    start                    = n_shared;
                } else {
                    llama_memory_seq_rm(mem, eval_seq, -1, -1);
                    start = 0;
                }
            } else {
                if (mem != nullptr) {
                    llama_memory_seq_rm(mem, 0, -1, -1);
                }
                m->seqs[0].clear();
                m->seq_swa_min[0] = 0;
                eval_seq          = 0;
                start             = 0;
            }

            const int32_t rc = decode_timed(eval_seq, task.tokens.data() + start,
                                            static_cast<int32_t>(task.tokens.size() - start), true);
            if (rc != 0) {
                clear_all_seqs();
                set_err(err, "decision decode failed");
                return -3;
            }
            const float * logits = llama_get_logits_ith(m->ctx, -1);
            if (logits == nullptr) {
                clear_all_seqs();
                set_err(err, "failed to read decision logits");
                return -3;
            }
            std::vector<float> scores;
            scores.reserve(task.n_out);
            for (size_t k = 0; k < task.n_out; k++) {
                const llama_token tok = m->decision_labels[k];
                if (tok < 0 || tok >= n_vocab) {
                    clear_all_seqs();
                    set_err(err, "decision label token out of vocabulary range");
                    return -3;
                }
                scores.push_back(logits[tok]);
            }
            q_scores[task.q_idx].push_back(std::move(scores));
            if (shared_ready) {
                llama_memory_seq_rm(mem, eval_seq, -1, -1);
                m->seqs[eval_seq].clear();
                m->seq_swa_min[eval_seq] = 0;
            }
        }
        if (!shared_ready) {
            clear_all_seqs();
        }
    } catch (const std::exception & e) {
        clear_all_seqs();
        set_err(err, std::string("evaluate decision: ") + e.what());
        return -3;
    }

    // 4. Compute temperature-scaled softmax probabilities and format System One JSON.
    try {
        common_json answers = common_json::object();
        for (size_t qi = 0; qi < questions.size(); qi++) {
            const auto & q          = questions[qi];
            const auto & var_scores = q_scores[qi];
            const size_t n          = var_scores[0].size();
            const float  temp       = decision_temperature_for(m, q);

            std::vector<double> probs(n, 0.0);
            for (size_t v = 0; v < var_scores.size(); v++) {
                const auto & s = var_scores[v];
                std::vector<double> logits(s.begin(), s.end());
                for (double lv : logits) {
                    if (std::isnan(lv) || std::isinf(lv)) {
                        set_err(err, "non-finite decision logit");
                        return -3;
                    }
                }
                if (q.type == ZTDE_DECISION_SCORE) {
                    const auto bit = m->decision_score_bias.find(n);
                    if (bit != m->decision_score_bias.end()) {
                        for (size_t i = 0; i < n; i++) {
                            logits[i] += static_cast<double>(bit->second[i]);
                        }
                    }
                }
                const double lmax = *std::max_element(logits.begin(), logits.end());
                std::vector<double> p(n);
                double sum = 0.0;
                for (size_t i = 0; i < n; i++) {
                    p[i] = std::exp((logits[i] - lmax) / static_cast<double>(temp));
                    sum += p[i];
                }
                for (size_t i = 0; i < n; i++) {
                    probs[v == 0 ? i : n - 1 - i] += p[i] / sum / static_cast<double>(var_scores.size());
                }
            }

            common_json ans = common_json::object();
            ans["type"]     = std::string(decision_qtype_name(q.type));
            if (q.type == ZTDE_DECISION_NOUL) {
                if (m->decision_type == COMMON_DECISION_TYPE_LEV) {
                    double expected = 0.0;
                    for (size_t i = 0; i < n; i++) {
                        expected += probs[i] * static_cast<double>(i) / static_cast<double>(n - 1);
                    }
                    ans["noul"] = expected;
                } else {
                    for (size_t i = 0; i < n; i++) {
                        if (q.options[i].key == "true") {
                            ans["noul"] = probs[i];
                        }
                    }
                }
            } else {
                common_json prob_obj = common_json::object();
                for (size_t i = 0; i < n; i++) {
                    prob_obj[q.options[i].key] = probs[i];
                }
                if (q.type == ZTDE_DECISION_CHOICE) {
                    const size_t best = static_cast<size_t>(std::max_element(probs.begin(), probs.end()) - probs.begin());
                    ans["choice"]        = q.options[best].key;
                    ans["probabilities"] = prob_obj;
                    ans["confidence"]    = decision_confidence_for(q.type, probs);
                } else {
                    double expected = 0.0;
                    for (size_t i = 0; i < n; i++) {
                        expected += static_cast<double>(i) * probs[i];
                    }
                    ans["score"]         = expected;
                    ans["probabilities"] = prob_obj;
                    ans["confidence"]    = decision_confidence_for(q.type, probs);
                }
            }
            answers[q.id] = ans;
        }

        common_json out   = common_json::object();
        out["model"]      = std::string(model_name != nullptr ? model_name : "");
        out["answers"]    = answers;
        const int64_t cached_tokens = total_input_tokens > total_evaluated_tokens
                                          ? (total_input_tokens - total_evaluated_tokens)
                                          : 0;
        common_json usage = common_json::object();
        usage["input_tokens"]            = total_input_tokens;
        usage["output_tokens"]           = static_cast<int64_t>(0);
        usage["cached_tokens"]           = cached_tokens;
        usage["prompt_eval_duration_ns"] = prefill_ns;
        out["usage"]                     = usage;
        if (response_json != nullptr) {
            *response_json = dup_str(out.dump());
        }
        return 0;
    } catch (const std::exception & e) {
        set_err(err, std::string("format decision response: ") + e.what());
        return -3;
    }
}

ztde_gen * ztde_gen_prepare(ztde_model * m, const ztde_gen_params * p, int32_t * err_code, char ** err) {
    if (err_code != nullptr) {
        *err_code = ZTDE_ERR_OK;
    }
    if (m == nullptr || m->model == nullptr || m->ctx == nullptr || m->vocab == nullptr) {
        set_err_code(err_code, ZTDE_ERR_OTHER, err, "model is not initialized");
        return nullptr;
    }
    if (m->tmpls == nullptr) {
        set_err_code(err_code, ZTDE_ERR_CHAT_TEMPLATE, err, "model has no chat template for text generation");
        return nullptr;
    }
    if (p == nullptr || p->messages_json == nullptr || p->messages_json[0] == '\0') {
        set_err_code(err_code, ZTDE_ERR_OTHER, err, "messages_json is required");
        return nullptr;
    }

    auto * g = new ztde_gen();
    g->m = m;
    int32_t phase_err = ZTDE_ERR_OTHER;
    try {
        g->inputs  = inputs_from(p, p->messages_json);
        phase_err  = ZTDE_ERR_CHAT_TEMPLATE;
        g->session = ztde::chat_session(m->tmpls.get(), m->vocab, g->inputs, true);
        phase_err  = ZTDE_ERR_OTHER;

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

        if (p->deny_literals_json != nullptr && p->deny_literals_json[0] != '\0') {
            auto lits = common_json::parse(p->deny_literals_json);
            if (lits.is_array()) {
                for (const auto & item : lits) {
                    if (item.is_string()) {
                        const std::string s = canonical_alnum_lower(item.get<std::string>());
                        if (s.size() >= 6) {
                            g->deny_literals.push_back(s);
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
                ztde::chat_session as(m->tmpls.get(), m->vocab, ai, true);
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
        phase_err = ZTDE_ERR_GRAMMAR;
        g->session.apply_sampling(sp);
        phase_err = ZTDE_ERR_OTHER;
        g->max_tokens               = p->max_tokens;
        g->reasoning_budget_tokens  = p->reasoning_budget_tokens;
        if (p->reasoning_budget_message != nullptr && p->reasoning_budget_message[0] != '\0') {
            g->reasoning_budget_message = p->reasoning_budget_message;
        }
        sp.reasoning_budget_tokens  = p->reasoning_budget_tokens;
        sp.reasoning_budget_message = g->reasoning_budget_message;
        const std::string & think_start = g->session.thinking_start_tag();
        const auto &        think_ends  = g->session.thinking_end_tags();
        if (!think_start.empty() && !think_ends.empty()) {
            sp.reasoning_budget_start = common_tokenize(m->vocab, think_start, false, true);
            sp.reasoning_budget_end.clear();
            for (const auto & tag : think_ends) {
                if (!tag.empty()) {
                    auto toks = common_tokenize(m->vocab, tag, false, true);
                    if (!toks.empty()) {
                        sp.reasoning_budget_end.push_back(std::move(toks));
                    }
                }
            }
            if (!sp.reasoning_budget_start.empty() && !sp.reasoning_budget_end.empty()) {
                llama_tokens forced = sp.reasoning_budget_end.front();
                if (!g->reasoning_budget_message.empty()) {
                    llama_tokens msg_toks = common_tokenize(m->vocab, g->reasoning_budget_message, false, false);
                    forced.insert(forced.begin(), msg_toks.begin(), msg_toks.end());
                }
                sp.reasoning_budget_forced = std::move(forced);
            }
        }
    } catch (const std::exception & e) {
        set_err_code(err_code, phase_err, err, e.what());
        ztde_gen_free(g);
        return nullptr;
    }
    return g;
}

int32_t ztde_gen_begin(ztde_gen * g, const char * grammar_override, int32_t jump_forward, int32_t segments,
                       int32_t * err_code, char ** err) {
    if (err_code != nullptr) {
        *err_code = ZTDE_ERR_OK;
    }
    if (g == nullptr || g->m == nullptr || g->m->model == nullptr || g->m->ctx == nullptr || g->m->vocab == nullptr) {
        set_err_code(err_code, ZTDE_ERR_OTHER, err, "generation handle is invalid");
        return -1;
    }
    if (g->smpl != nullptr) {
        set_err_code(err_code, ZTDE_ERR_OTHER, err, "generation already started");
        return -1;
    }
    ztde_model * m = g->m;
    int32_t phase_err = ZTDE_ERR_OTHER;
    try {
        auto & sp = g->sparams;
        if (grammar_override != nullptr && grammar_override[0] != '\0' && !common_grammar_value(sp.grammar).empty()) {
            sp.grammar.grammar = grammar_override;
        }
        if (!g->deny_literals.empty()) {
            build_vocab_piece_index(m);
            const int32_t n_vocab = llama_vocab_n_tokens(m->vocab);
            for (llama_token tok = 0; tok < n_vocab; tok++) {
                const std::string & piece = m->vocab_pieces_compact[static_cast<size_t>(tok)];
                if (piece.size() < 6) {
                    continue;
                }
                for (const auto & lit : g->deny_literals) {
                    if (piece.find(lit) != std::string::npos) {
                        sp.logit_bias.push_back({tok, -INFINITY});
                        break;
                    }
                }
            }
        }
        if (!sp.reasoning_budget_start.empty() && !sp.reasoning_budget_end.empty() &&
            sp.reasoning_budget_tokens >= 0 && !sp.generation_prompt.empty()) {
            auto prefill = common_tokenize(m->vocab, sp.generation_prompt, false, true);
            std::vector<llama_token> clean_prefill;
            clean_prefill.reserve(prefill.size());
            for (size_t i = 0; i < prefill.size(); i++) {
                const std::string piece = common_token_to_piece(m->vocab, prefill[i], true);
                if (i == 0 && !piece.empty() && std::isspace(static_cast<unsigned char>(piece[0])) &&
                    !std::isspace(static_cast<unsigned char>(sp.generation_prompt[0]))) {
                    continue;
                }
                clean_prefill.push_back(prefill[i]);
            }
            std::unique_ptr<llama_sampler, decltype(&llama_sampler_free)> probe(
                common_reasoning_budget_init(
                    m->vocab, {sp.reasoning_budget_start}, sp.reasoning_budget_end, sp.reasoning_budget_forced, INT_MAX),
                &llama_sampler_free);
            if (probe != nullptr) {
                int32_t tail     = 0;
                bool    counting = false;
                for (llama_token tok : clean_prefill) {
                    const auto prev = common_reasoning_budget_get_state(probe.get());
                    llama_sampler_accept(probe.get(), tok);
                    const auto cur = common_reasoning_budget_get_state(probe.get());
                    if (cur == REASONING_BUDGET_COUNTING) {
                        if (prev == REASONING_BUDGET_COUNTING) {
                            tail++;
                        } else {
                            counting = true;
                            tail     = 0;
                        }
                    } else {
                        counting = false;
                        tail     = 0;
                    }
                }
                if (counting && tail > 0 && sp.reasoning_budget_tokens <= INT_MAX - tail) {
                    sp.reasoning_budget_tokens += tail;
                }
            }
        }
        phase_err = ZTDE_ERR_GRAMMAR;
        g->smpl = common_sampler_init(m->model, sp);
        if (g->smpl == nullptr) {
            throw std::runtime_error("failed to initialize sampler (invalid grammar?)");
        }
        phase_err = ZTDE_ERR_OTHER;
        if (!sp.reasoning_budget_start.empty() && !sp.reasoning_budget_end.empty() &&
            (sp.grammar_lazy || sp.reasoning_budget_tokens >= 0)) {
            g->mirror_rbudget = common_reasoning_budget_init(
                m->vocab,
                {sp.reasoning_budget_start},
                sp.reasoning_budget_end,
                sp.reasoning_budget_forced,
                sp.reasoning_budget_tokens < 0 ? INT_MAX : sp.reasoning_budget_tokens);
            if (g->mirror_rbudget != nullptr && !sp.generation_prompt.empty()) {
                auto prefill = common_tokenize(m->vocab, sp.generation_prompt, false, true);
                for (size_t i = 0; i < prefill.size(); i++) {
                    const std::string piece = common_token_to_piece(m->vocab, prefill[i], true);
                    if (i == 0 && !piece.empty() && std::isspace(static_cast<unsigned char>(piece[0])) &&
                        !std::isspace(static_cast<unsigned char>(sp.generation_prompt[0]))) {
                        continue;
                    }
                    llama_sampler_accept(g->mirror_rbudget, prefill[i]);
                }
            }
        }
        g->jump_forward = jump_forward != 0 && g->deny_literals.empty();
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
            phase_err = ZTDE_ERR_CHAT_TEMPLATE;
            throw std::runtime_error("rendered prompt produced zero tokens");
        }
        g->n_prompt = static_cast<int32_t>(tokens.size());
        const int32_t n_ctx = static_cast<int32_t>(llama_n_ctx(m->ctx));
        if (g->n_prompt >= n_ctx) {
            phase_err = ZTDE_ERR_CONTEXT_OVERFLOW;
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
        set_err_code(err_code, phase_err, err, e.what());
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
        apply_deny_literal_mask(g);
        if (g->mirror_rbudget != nullptr &&
            common_reasoning_budget_get_state(g->mirror_rbudget) == REASONING_BUDGET_FORCING) {
            g->reasoning_budget_forced = true;
        }
        const llama_token tok = common_sampler_sample(g->smpl, m->ctx, -1);
        common_sampler_accept(g->smpl, tok, true);
        accept_mirror(g, tok);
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
        if (!hit_stop && mirror_grammar_should_apply(g) &&
            (g->mirror_rbudget == nullptr ||
             common_reasoning_budget_get_state(g->mirror_rbudget) != REASONING_BUDGET_FORCING)) {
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
            accept_mirror(g, f);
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
    j["chat_format"]             = std::string(common_chat_format_name(g->session.format()));
    j["grammar_lazy"]            = g->sparams.grammar_lazy;
    j["reasoning_budget_forced"] = g->reasoning_budget_forced;
    j["finish_reason"]           = g->finish_reason;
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
    if (g->mirror_rbudget != nullptr) {
        llama_sampler_free(g->mirror_rbudget);
        g->mirror_rbudget = nullptr;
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

char * ztde_chat_template_resolve(const char * arch, const char * default_tmpl,
                                  const char * tool_use_tmpl, uint32_t vocab_caps_mask) {
    ztde::chat_template_vocab_caps caps;
    caps.has_im_start      = (vocab_caps_mask & ZTDE_VOCAB_CAP_IM_START) != 0;
    caps.has_im_end        = (vocab_caps_mask & ZTDE_VOCAB_CAP_IM_END) != 0;
    caps.has_think         = (vocab_caps_mask & ZTDE_VOCAB_CAP_THINK) != 0;
    caps.has_think_end     = (vocab_caps_mask & ZTDE_VOCAB_CAP_THINK_END) != 0;
    caps.has_tool_call     = (vocab_caps_mask & ZTDE_VOCAB_CAP_TOOL_CALL) != 0;
    caps.has_tool_call_end = (vocab_caps_mask & ZTDE_VOCAB_CAP_TOOL_CALL_END) != 0;
    caps.has_tool_resp     = (vocab_caps_mask & ZTDE_VOCAB_CAP_TOOL_RESP) != 0;
    caps.has_tool_resp_end = (vocab_caps_mask & ZTDE_VOCAB_CAP_TOOL_RESP_END) != 0;
    return dup_str(ztde::resolve_chat_template_override(
        arch != nullptr ? std::string(arch) : "",
        default_tmpl != nullptr ? std::string(default_tmpl) : "",
        tool_use_tmpl != nullptr ? std::string(tool_use_tmpl) : "",
        caps));
}

char * ztde_chat_template_parse_sample(const char * tmpl_src, const char * messages_json,
                                       const char * tools_json, const char * assistant_raw,
                                       int32_t normalize_messages, int32_t parallel_tool_calls,
                                       const char * tool_choice_json, char ** err) {
    if (tmpl_src == nullptr || tmpl_src[0] == '\0' || messages_json == nullptr || messages_json[0] == '\0') {
        set_err(err, "tmpl_src and messages_json are required");
        return nullptr;
    }
    try {
        auto tmpls = common_chat_templates_init(nullptr, tmpl_src);
        common_chat_templates_inputs inputs;
        inputs.messages = common_chat_msgs_parse_oaicompat(common_json::parse(messages_json));
        if (tools_json != nullptr && tools_json[0] != '\0') {
            inputs.tools = common_chat_tools_parse_oaicompat(common_json::parse(tools_json));
        }
        const std::string tc = (tool_choice_json != nullptr && tool_choice_json[0] != '\0') ? tool_choice_json : "\"auto\"";
        inputs.tool_choice         = common_chat_tool_choice_parse_oaicompat(common_json::parse(tc), inputs.tools);
        inputs.parallel_tool_calls = parallel_tool_calls != 0;
        inputs.use_jinja           = true;
        inputs.reasoning_format    = COMMON_REASONING_FORMAT_AUTO;

        ztde::chat_session session(tmpls.get(), nullptr, inputs, normalize_messages != 0);
        common_chat_input chunk;
        if (assistant_raw != nullptr && assistant_raw[0] != '\0') {
            chunk.append(std::string(assistant_raw), LLAMA_TOKEN_NULL);
        }
        session.feed(chunk);
        const common_chat_msg & msg = session.finish();

        auto j = common_json::object();
        j["prompt"]             = session.prompt().str();
        j["generation_prompt"]  = session.generation_prompt();
        j["grammar"]            = session.grammar();
        j["chat_format"]        = std::string(common_chat_format_name(session.format()));
        j["thinking_start_tag"] = session.thinking_start_tag();
        j["thinking_end_tags"]  = session.thinking_end_tags();
        j["message"]            = msg.to_json_oaicompat();
        return dup_str(j.dump());
    } catch (const std::exception & e) {
        set_err(err, e.what());
        return nullptr;
    }
}

char * ztde_reasoning_budget_simulate(const int32_t * start_seq, int32_t n_start,
                                      const int32_t * end_seq, int32_t n_end,
                                      const int32_t * msg_seq, int32_t n_msg,
                                      const int32_t * prefill_seq, int32_t n_prefill,
                                      const int32_t * gen_seq, int32_t n_gen,
                                      int32_t budget_tokens, char ** err) {
    if (start_seq == nullptr || n_start <= 0 || end_seq == nullptr || n_end <= 0) {
        set_err(err, "start_seq and end_seq are required");
        return nullptr;
    }
    if (n_gen > 0 && gen_seq == nullptr) {
        set_err(err, "gen_seq is required when n_gen > 0");
        return nullptr;
    }
    if (n_msg > 0 && msg_seq == nullptr) {
        set_err(err, "msg_seq is required when n_msg > 0");
        return nullptr;
    }
    if (n_prefill > 0 && prefill_seq == nullptr) {
        set_err(err, "prefill_seq is required when n_prefill > 0");
        return nullptr;
    }
    try {
        llama_tokens start_toks(start_seq, start_seq + n_start);
        llama_tokens end_toks(end_seq, end_seq + n_end);
        llama_tokens forced_toks;
        if (msg_seq != nullptr && n_msg > 0) {
            forced_toks.insert(forced_toks.end(), msg_seq, msg_seq + n_msg);
        }
        forced_toks.insert(forced_toks.end(), end_toks.begin(), end_toks.end());

        int32_t eff_budget = budget_tokens < 0 ? INT_MAX : budget_tokens;
        if (budget_tokens >= 0 && prefill_seq != nullptr && n_prefill > 0) {
            std::unique_ptr<llama_sampler, decltype(&llama_sampler_free)> probe(
                common_reasoning_budget_init(nullptr, {start_toks}, {end_toks}, forced_toks, INT_MAX),
                &llama_sampler_free);
            if (probe != nullptr) {
                int32_t tail     = 0;
                bool    counting = false;
                for (int32_t i = 0; i < n_prefill; i++) {
                    const auto prev = common_reasoning_budget_get_state(probe.get());
                    llama_sampler_accept(probe.get(), prefill_seq[i]);
                    const auto cur = common_reasoning_budget_get_state(probe.get());
                    if (cur == REASONING_BUDGET_COUNTING) {
                        if (prev == REASONING_BUDGET_COUNTING) {
                            tail++;
                        } else {
                            counting = true;
                            tail     = 0;
                        }
                    } else {
                        counting = false;
                        tail     = 0;
                    }
                }
                if (counting && tail > 0 && eff_budget <= INT_MAX - tail) {
                    eff_budget += tail;
                }
            }
        }

        std::unique_ptr<llama_sampler, decltype(&llama_sampler_free)> smpl(
            common_reasoning_budget_init(nullptr, {start_toks}, {end_toks}, forced_toks, eff_budget),
            &llama_sampler_free);
        if (smpl == nullptr) {
            set_err(err, "failed to initialize reasoning budget sampler");
            return nullptr;
        }
        if (prefill_seq != nullptr && n_prefill > 0) {
            for (int32_t i = 0; i < n_prefill; i++) {
                llama_sampler_accept(smpl.get(), prefill_seq[i]);
            }
        }

        // Build candidate vocabulary universe covering all tokens appearing in any input sequence.
        std::vector<llama_token> vocab_universe;
        auto add_toks = [&](const int32_t * ptr, int32_t n) {
            if (ptr == nullptr || n <= 0) return;
            for (int32_t i = 0; i < n; i++) {
                if (std::find(vocab_universe.begin(), vocab_universe.end(), ptr[i]) == vocab_universe.end()) {
                    vocab_universe.push_back(ptr[i]);
                }
            }
        };
        add_toks(start_seq, n_start);
        add_toks(end_seq, n_end);
        add_toks(msg_seq, n_msg);
        add_toks(prefill_seq, n_prefill);
        add_toks(gen_seq, n_gen);

        std::vector<llama_token> emitted;
        bool forced_triggered = false;
        int32_t reasoning_emitted = 0;

        // Drive the sampler: whenever state is FORCING, let common_reasoning_budget_apply
        // pick the forced token (consuming no candidate from gen_seq until forcing ends);
        // otherwise sample the next candidate token from gen_seq.
        int32_t gen_idx = 0;
        const int64_t n_gen_eff = n_gen > 0 ? static_cast<int64_t>(n_gen) : 0;
        const int64_t max_steps = n_gen_eff + static_cast<int64_t>(forced_toks.size()) + 16;
        for (int64_t step = 0; step < max_steps && gen_idx < n_gen; step++) {
            const auto st_before = common_reasoning_budget_get_state(smpl.get());
            std::vector<llama_token_data> cands;
            cands.reserve(vocab_universe.size());
            const llama_token preferred = gen_seq[gen_idx];
            for (llama_token tid : vocab_universe) {
                cands.push_back({tid, tid == preferred ? 10.0f : 0.0f, 0.0f});
            }
            llama_token_data_array cur_p = {cands.data(), cands.size(), -1, false};
            llama_sampler_apply(smpl.get(), &cur_p);

            llama_token chosen = LLAMA_TOKEN_NULL;
            float best_logit = -INFINITY;
            for (size_t i = 0; i < cur_p.size; i++) {
                if (cur_p.data[i].logit > best_logit) {
                    best_logit = cur_p.data[i].logit;
                    chosen = cur_p.data[i].id;
                }
            }
            if (chosen == LLAMA_TOKEN_NULL) {
                set_err(err, "reasoning budget sampler masked every candidate token");
                return nullptr;
            }
            if (st_before == REASONING_BUDGET_FORCING) {
                forced_triggered = true;
            } else {
                if (st_before == REASONING_BUDGET_COUNTING) {
                    reasoning_emitted++;
                }
                gen_idx++;
            }
            emitted.push_back(chosen);
            llama_sampler_accept(smpl.get(), chosen);
        }

        const auto final_st = common_reasoning_budget_get_state(smpl.get());

        const char * st_name = "idle";
        switch (final_st) {
            case REASONING_BUDGET_IDLE:         st_name = "idle"; break;
            case REASONING_BUDGET_COUNTING:     st_name = "counting"; break;
            case REASONING_BUDGET_WAITING_UTF8: st_name = "waiting_utf8"; break;
            case REASONING_BUDGET_FORCING:      st_name = "forcing"; break;
            case REASONING_BUDGET_DONE:         st_name = "done"; break;
        }
        auto j = common_json::object();
        j["emitted_tokens"]           = emitted;
        j["forced"]                   = forced_triggered;
        j["reasoning_tokens_emitted"] = reasoning_emitted;
        j["final_state"]              = std::string(st_name);
        return dup_str(j.dump());
    } catch (const std::exception & e) {
        set_err(err, e.what());
        return nullptr;
    }
}

char * ztde_nemotron_format_payload(const char * state_json, const char * instructions_json,
                                    const char * options_json, char ** err) {
    try {
        const common_json state        = (state_json != nullptr && state_json[0] != '\0') ? common_json::parse(state_json) : common_json(nullptr);
        const common_json instructions = (instructions_json != nullptr && instructions_json[0] != '\0') ? common_json::parse(instructions_json) : common_json(nullptr);
        const common_json options      = (options_json != nullptr && options_json[0] != '\0') ? common_json::parse(options_json) : common_json::array();
        auto [prefix, suffix]          = decision_nemotron_payload_parts(state, instructions, options);
        common_json out                = common_json::object();
        out["prefix"]                  = std::move(prefix);
        out["suffix"]                  = std::move(suffix);
        return dup_str(out.dump());
    } catch (const std::exception & e) {
        set_err(err, e.what());
        return nullptr;
    }
}

void ztde_str_free(char * s) {
    std::free(s);
}

} // extern "C"
