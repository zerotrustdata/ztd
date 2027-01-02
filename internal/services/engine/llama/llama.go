// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build llamaengine

// Package llama links llama.cpp statically into the single ztd binary
// through cgo (-tags llamaengine, enabled by default on native host builds).
package llama

/*
#cgo CXXFLAGS: -std=c++17 -O2
#cgo linux LDFLAGS: -lllama-common -lllama-common-base -lcpp-httplib -lllama -lggml -lggml-cpu -lggml-base -lm -lpthread -ldl
#cgo darwin LDFLAGS: -lllama-common -lllama-common-base -lcpp-httplib -lllama -lggml -lggml-cpu -lggml-base -lc++ -framework Accelerate -framework Foundation
#cgo windows LDFLAGS: -lllama-common -lllama-common-base -lcpp-httplib -lllama -lggml -lggml-cpu -lggml-base -lws2_32 -lm
#include <stdlib.h>
#include "shim.h"
*/
import "C"

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/engine"
)

const (
	modelHashBufferBytes = 4 << 20
	// rootMinTokens is the shortest system/tools prefix stored as its own
	// cache-tree root; snapshotMinNew is the fewest newly prefilled tokens
	// worth persisting after prefill.
	rootMinTokens  = 256
	snapshotMinNew = 256
)

// Params configure model loading.
type Params struct {
	Path      string
	Name      string
	Device    string
	NCtx      int
	NBatch    int
	NThreads  int
	GPULayers int
	Verbose   bool
	// Slots is how many conversations stay resident in the unified KV cache.
	// Slots share cells so a common system/tools prefix is held once.
	Slots int
	// SWAFull keeps full KV for sliding-window layers in live VRAM so any
	// resident prefix can be continued without SWA window loss.
	SWAFull bool
	// FlashAttn: -1 auto, 0 off, 1 on. Quantized V caches require it.
	FlashAttn int
	// CacheTypeK and CacheTypeV are ggml type names ("" = f16).
	CacheTypeK string
	CacheTypeV string
}

type slotState struct {
	used    time.Time
	rootEnd int              // end of the system/tools prefix of the conversation in this slot
	segs    []engine.Segment // segment boundaries of that conversation
	saved   bool             // its current tokens are stored in the prompt cache
	conv    string           // conversation affinity ID
}

// Model is a GGUF model loaded in-process. It serves one generation at a time
// while keeping multiple conversations resident in a unified KV cache; Start
// waits for the previous Stream to close or for ctx cancellation.
type Model struct {
	sem              chan struct{}
	mu               sync.Mutex
	m                *C.ztde_model
	name             string
	digest           string
	info             string
	kvConfig         string
	nCtx             int
	swaWindow        int
	exactOnly        bool
	supportsDecision bool
	slots            []slotState
	calls            chan func()
	wg               sync.WaitGroup
}

// startPinnedWorker runs every llama.cpp call on one locked OS thread and
// tracks completion through wg (INV-CODE-07). ggml's CPU threadpool binds to
// the OS thread that created it; migrating goroutines across OS threads drops
// CPU decode speed dramatically.
func (m *Model) startPinnedWorker() {
	m.calls = make(chan func())
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		for f := range m.calls {
			f()
		}
	}()
}

// do runs f on the model's pinned OS thread and waits for completion.
func (m *Model) do(f func()) {
	done := make(chan struct{})
	m.calls <- func() {
		defer close(done)
		f()
	}
	<-done
}

var (
	_ engine.Backend      = (*Model)(nil)
	_ engine.Decider      = (*Model)(nil)
	_ engine.Flusher      = (*Model)(nil)
	_ engine.Prefetcher   = (*Model)(nil)
	_ engine.KVConfigurer = (*Model)(nil)
)

func takeErr(cerr *C.char) error {
	return takeErrCode(C.ZTDE_ERR_OTHER, cerr)
}

func takeErrCode(code C.int32_t, cerr *C.char) error {
	msg := "unknown llama.cpp error"
	if cerr != nil {
		defer C.ztde_str_free(cerr)
		msg = C.GoString(cerr)
	}
	switch code {
	case C.ZTDE_ERR_CHAT_TEMPLATE:
		return fmt.Errorf("%w: %w: %s", constants.ErrEngineChatTemplateFailed, constants.ErrEngineBackendFailed, msg)
	case C.ZTDE_ERR_GRAMMAR:
		return fmt.Errorf("%w: %w: %s", constants.ErrEngineGrammarFailed, constants.ErrEngineBackendFailed, msg)
	case C.ZTDE_ERR_CONTEXT_OVERFLOW:
		return fmt.Errorf("%w: %s", constants.ErrInferenceContextOverflow, msg)
	default:
		return fmt.Errorf("%w: %s", constants.ErrEngineBackendFailed, msg)
	}
}

func takeStr(s *C.char) string {
	if s == nil {
		return ""
	}
	defer C.ztde_str_free(s)
	return C.GoString(s)
}

// DeviceMemory queries live free and total GPU VRAM (in bytes) across the
// selected offload device list (or all GPU/IGPU backends when device is empty).
// ok is false on CPU-only builds or when device is "none".
func DeviceMemory(device string) (freeBytes, totalBytes uint64, ok bool) {
	cdev := C.CString(strings.TrimSpace(device))
	defer C.free(unsafe.Pointer(cdev))
	var free, total C.uint64_t
	if C.ztde_device_memory(cdev, &free, &total) == 0 {
		return 0, 0, false
	}
	return uint64(free), uint64(total), true
}

// Load hashes and loads the GGUF model at p.Path.
func Load(p Params) (*Model, error) {
	if strings.TrimSpace(p.Path) == "" {
		return nil, fmt.Errorf("llama: model path: %w", constants.ErrMissingRequiredField)
	}
	digest, err := fileSHA256(p.Path)
	if err != nil {
		return nil, fmt.Errorf("llama: digest %s: %w", p.Path, err)
	}
	cpath := C.CString(p.Path)
	defer C.free(unsafe.Pointer(cpath))
	cdev := C.CString(p.Device)
	defer C.free(unsafe.Pointer(cdev))
	ctk := C.CString(p.CacheTypeK)
	defer C.free(unsafe.Pointer(ctk))
	ctv := C.CString(p.CacheTypeV)
	defer C.free(unsafe.Pointer(ctv))

	quiet := C.int32_t(1)
	if p.Verbose {
		quiet = 0
	}
	slots := p.Slots
	if slots <= 0 {
		slots = 1
	}
	cp := C.ztde_model_params{
		path:         cpath,
		devices:      cdev,
		n_ctx:        C.int32_t(p.NCtx),
		n_batch:      C.int32_t(p.NBatch),
		n_threads:    C.int32_t(p.NThreads),
		n_gpu_layers: C.int32_t(p.GPULayers),
		quiet:        quiet,
		n_slots:      C.int32_t(slots),
		swa_full:     boolInt(p.SWAFull),
		flash_attn:   C.int32_t(p.FlashAttn),
		cache_type_k: ctk,
		cache_type_v: ctv,
	}
	model := &Model{
		sem:    make(chan struct{}, 1),
		name:   p.Name,
		digest: digest,
		slots:  make([]slotState, slots),
	}
	model.startPinnedWorker()

	var lerr error
	model.do(func() {
		var cerr *C.char
		cm := C.ztde_model_load(&cp, &cerr)
		if cm == nil {
			lerr = fmt.Errorf("llama: load: %w", takeErr(cerr))
			return
		}
		model.m = cm
		model.info = takeStr(C.ztde_model_info(cm))
		var meta struct {
			NCtx     int    `json:"n_ctx"`
			KVConfig string `json:"kv_config"`
		}
		if json.Unmarshal([]byte(model.info), &meta) == nil {
			if meta.NCtx > 0 {
				model.nCtx = meta.NCtx
			}
			model.kvConfig = meta.KVConfig
		}
		var swa, exact C.int32_t
		C.ztde_model_cache_caps(cm, &swa, &exact)
		model.swaWindow = int(swa)
		model.exactOnly = exact != 0
		model.supportsDecision = C.ztde_model_supports_decision(cm) != 0
	})
	if lerr != nil {
		close(model.calls)
		model.wg.Wait()
		return nil, lerr
	}
	return model, nil
}

// Info returns the model metadata reported by llama.cpp as JSON.
func (m *Model) Info() string { return m.info }

// ContextWindow returns the context window (n_ctx) the model was loaded with.
func (m *Model) ContextWindow() int { return m.nCtx }

// ModelName implements engine.Backend.
func (m *Model) ModelName() string { return m.name }

// ModelDigest implements engine.Backend.
func (m *Model) ModelDigest() string { return m.digest }

// KVConfig implements engine.KVConfigurer.
func (m *Model) KVConfig() string { return m.kvConfig }

// Close waits for any in-flight generation to complete, frees the llama.cpp
// model and context, and joins the pinned OS worker goroutine (INV-CODE-07).
func (m *Model) Close() {
	m.sem <- struct{}{}
	defer func() { <-m.sem }()

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		return
	}
	m.do(func() { C.ztde_model_free(m.m) })
	m.m = nil
	close(m.calls)
	m.wg.Wait()
}

func makeGenParams(p engine.GenParams) (C.ztde_gen_params, func(), error) {
	if p.MaxTokens < 0 || p.MaxTokens > math.MaxInt32 {
		return C.ztde_gen_params{}, func() {}, fmt.Errorf("llama: max_tokens %d out of range [0, %d]: %w", p.MaxTokens, math.MaxInt32, constants.ErrEngineRequestInvalid)
	}
	if p.ReasoningBudgetTokens != nil && (*p.ReasoningBudgetTokens < -1 || *p.ReasoningBudgetTokens > math.MaxInt32) {
		return C.ztde_gen_params{}, func() {}, fmt.Errorf("llama: reasoning_budget_tokens %d out of range [-1, %d]: %w", *p.ReasoningBudgetTokens, math.MaxInt32, constants.ErrEngineRequestInvalid)
	}
	if p.TopK != nil && (*p.TopK < 0 || *p.TopK > math.MaxInt32) {
		return C.ztde_gen_params{}, func() {}, fmt.Errorf("llama: top_k %d out of range [0, %d]: %w", *p.TopK, math.MaxInt32, constants.ErrEngineRequestInvalid)
	}

	var cs []unsafe.Pointer
	freeAll := func() {
		for _, ptr := range cs {
			C.free(ptr)
		}
	}
	cstr := func(s string) *C.char {
		c := C.CString(s)
		cs = append(cs, unsafe.Pointer(c))
		return c
	}

	var stopJSON string
	if len(p.StopSequences) > 0 {
		encoded, err := json.Marshal(p.StopSequences)
		if err != nil {
			return C.ztde_gen_params{}, freeAll, fmt.Errorf("llama: marshal stop sequences: %w", err)
		}
		stopJSON = string(encoded)
	}
	var denyLiteralsJSON string
	if len(p.DenyLiterals) > 0 {
		encoded, err := json.Marshal(p.DenyLiterals)
		if err != nil {
			return C.ztde_gen_params{}, freeAll, fmt.Errorf("llama: marshal deny literals: %w", err)
		}
		denyLiteralsJSON = string(encoded)
	}

	gp := C.ztde_gen_params{
		messages_json:            cstr(string(p.Messages)),
		tools_json:               cstr(string(p.Tools)),
		tool_choice_json:         cstr(string(p.ToolChoice)),
		stop_json:                cstr(stopJSON),
		json_schema:              cstr(string(p.JSONSchema)),
		deny_literals_json:       cstr(denyLiteralsJSON),
		parallel_tool_calls:      boolInt(p.ParallelToolCalls),
		max_tokens:               C.int32_t(p.MaxTokens),
		temperature:              -1,
		top_p:                    -1,
		top_k:                    -1,
		min_p:                    -1,
		seed:                     C.uint32_t(0xFFFFFFFF),
		enable_thinking:          -1,
		reasoning_budget_tokens:  -1,
		reasoning_budget_message: cstr(p.ReasoningBudgetMessage),
	}
	if p.ReasoningBudgetTokens != nil {
		gp.reasoning_budget_tokens = C.int32_t(*p.ReasoningBudgetTokens)
	}
	if p.Temperature != nil {
		gp.temperature = C.float(*p.Temperature)
	}
	if p.TopP != nil {
		gp.top_p = C.float(*p.TopP)
	}
	if p.TopK != nil {
		gp.top_k = C.int32_t(*p.TopK)
	}
	if p.MinP != nil {
		gp.min_p = C.float(*p.MinP)
	}
	if p.Seed != nil {
		gp.seed = C.uint32_t(*p.Seed)
	}
	if p.EnableThinking != nil {
		gp.enable_thinking = boolInt(*p.EnableThinking)
	}
	if n := len(p.LogitBias); n > 0 {
		toks := (*C.int32_t)(C.malloc(C.size_t(n) * C.size_t(unsafe.Sizeof(C.int32_t(0)))))
		vals := (*C.float)(C.malloc(C.size_t(n) * C.size_t(unsafe.Sizeof(C.float(0)))))
		if toks == nil || vals == nil {
			if toks != nil {
				C.free(unsafe.Pointer(toks))
			}
			if vals != nil {
				C.free(unsafe.Pointer(vals))
			}
			freeAll()
			return C.ztde_gen_params{}, func() {}, fmt.Errorf("llama: allocate logit bias: %w", constants.ErrEngineBackendFailed)
		}
		cs = append(cs, unsafe.Pointer(toks), unsafe.Pointer(vals))
		ts := unsafe.Slice(toks, n)
		vs := unsafe.Slice(vals, n)
		i := 0
		for tok, b := range p.LogitBias {
			ts[i], vs[i] = C.int32_t(tok), C.float(b)
			i++
		}
		gp.logit_bias_tokens, gp.logit_bias_values, gp.n_logit_bias = toks, vals, C.int32_t(n)
	}
	if a := p.Append; a != nil && len(a.Tokens) > 0 {
		toks := (*C.int32_t)(C.malloc(C.size_t(len(a.Tokens)) * C.size_t(unsafe.Sizeof(C.int32_t(0)))))
		if toks == nil {
			freeAll()
			return C.ztde_gen_params{}, func() {}, fmt.Errorf("llama: allocate append tokens: %w", constants.ErrEngineBackendFailed)
		}
		cs = append(cs, unsafe.Pointer(toks))
		copy(unsafe.Slice((*int32)(unsafe.Pointer(toks)), len(a.Tokens)), a.Tokens)
		gp.append_tokens = toks
		gp.n_append = C.int32_t(len(a.Tokens))
		gp.append_messages_json = cstr(string(a.Messages))
		gp.append_sentinel = cstr(a.Sentinel)
		gp.append_anchor = cstr(a.Anchor)
	}
	return gp, freeAll, nil
}

// prepare renders and tokenizes p's prompt on the pinned thread. Caller must
// hold m.sem and have verified m.m != nil.
func (m *Model) prepare(ctx context.Context, p engine.GenParams, withSegments bool) (*C.ztde_gen, error) {
	gp, freeAll, err := makeGenParams(p)
	defer freeAll()
	if err != nil {
		return nil, err
	}
	var g *C.ztde_gen
	var serr error
	m.do(func() {
		var code C.int32_t
		var cerr *C.char
		g = C.ztde_gen_prepare(m.m, &gp, &code, &cerr)
		if g == nil {
			serr = fmt.Errorf("llama: start: %w", takeErrCode(code, cerr))
		}
	})
	if serr != nil {
		return nil, serr
	}
	var override *C.char
	if p.RewriteGrammar != nil {
		var grammar string
		m.do(func() { grammar = takeStr(C.ztde_gen_grammar(g)) })
		if grammar != "" {
			if rewritten := p.RewriteGrammar(grammar); rewritten != grammar {
				override = C.CString(rewritten)
				defer C.free(unsafe.Pointer(override))
			}
		}
	}
	if err := ctx.Err(); err != nil {
		m.do(func() { C.ztde_gen_free(g) })
		return nil, fmt.Errorf("llama: start: %w", err)
	}
	m.do(func() {
		var code C.int32_t
		var cerr *C.char
		if C.ztde_gen_begin(g, override, boolInt(p.JumpForward), boolInt(withSegments), &code, &cerr) != 0 {
			serr = fmt.Errorf("llama: start: %w", takeErrCode(code, cerr))
		}
	})
	if serr != nil {
		m.do(func() { C.ztde_gen_free(g) })
		return nil, serr
	}
	return g, nil
}

type promptInfo struct {
	SystemEnd int    `json:"system_end"`
	ToolsEnd  int    `json:"tools_end"`
	Append    string `json:"append"`
}

func segmentsOf(pi promptInfo, n int) []engine.Segment {
	var segs []engine.Segment
	if pi.SystemEnd > 0 {
		segs = append(segs, engine.Segment{Kind: "system", End: pi.SystemEnd})
	}
	if pi.ToolsEnd > pi.SystemEnd {
		segs = append(segs, engine.Segment{Kind: "tools", End: pi.ToolsEnd})
	}
	if n > pi.ToolsEnd {
		segs = append(segs, engine.Segment{Kind: "conversation", End: n})
	}
	return segs
}

func genPromptTokens(g *C.ztde_gen) []int32 {
	var ptr *C.int32_t
	n := int(C.ztde_gen_prompt_tokens(g, &ptr))
	if n == 0 || ptr == nil {
		return nil
	}
	return append([]int32(nil), unsafe.Slice((*int32)(unsafe.Pointer(ptr)), n)...)
}

// PromptTokens implements engine.Prefetcher. It acquires the model slot with
// context cancellation so it never races with Close or active generations.
func (m *Model) PromptTokens(ctx context.Context, p engine.GenParams) ([]int32, error) {
	select {
	case m.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("llama: wait for model slot: %w", ctx.Err())
	}
	defer func() { <-m.sem }()

	m.mu.Lock()
	closed := m.m == nil
	m.mu.Unlock()
	if closed {
		return nil, constants.ErrEngineModelClosed
	}

	p.RewriteGrammar = nil
	g, err := m.prepare(ctx, p, false)
	if err != nil {
		return nil, err
	}
	var toks []int32
	m.do(func() {
		toks = genPromptTokens(g)
		C.ztde_gen_free(g)
	})
	return toks, nil
}

// Start implements engine.Backend. It waits for exclusive access to the model
// while honoring ctx cancellation.
func (m *Model) Start(ctx context.Context, p engine.GenParams) (engine.Stream, error) {
	select {
	case m.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("llama: wait for model slot: %w", ctx.Err())
	}

	m.mu.Lock()
	closed := m.m == nil
	m.mu.Unlock()
	if closed {
		<-m.sem
		return nil, constants.ErrEngineModelClosed
	}

	g, err := m.prepare(ctx, p, true)
	if err != nil {
		<-m.sem
		return nil, err
	}

	if err := ctx.Err(); err != nil {
		m.do(func() { C.ztde_gen_free(g) })
		<-m.sem
		return nil, fmt.Errorf("llama: start: %w", err)
	}

	st := &stream{m: m, g: g, cache: p.Cache}
	var serr error
	m.do(func() {
		tokens := genPromptTokens(g)
		var pi promptInfo
		_ = json.Unmarshal([]byte(takeStr(C.ztde_gen_prompt_info(g))), &pi)
		segs := segmentsOf(pi, len(tokens))
		rootEnd := pi.ToolsEnd

		pl := m.place(p.Cache, tokens, rootEnd, p.ConvID)
		st.place = pl
		C.ztde_gen_set_seq(g, C.int32_t(pl.slot))

		for {
			var cerr *C.char
			rc := C.ztde_gen_prefill(g, &cerr)
			if rc == 0 {
				break
			}
			if rc == -2 && m.makeRoom(p.Cache, pl.slot) {
				continue
			}
			if rc == -2 {
				serr = fmt.Errorf("llama: prefill: %w: KV cache full", constants.ErrEngineBackendFailed)
			} else {
				serr = fmt.Errorf("llama: prefill: %w", takeErr(cerr))
			}
			return
		}

		sl := &m.slots[pl.slot]
		sl.rootEnd = rootEnd
		sl.segs = segs
		sl.used = time.Now()
		sl.saved = false
		sl.conv = p.ConvID

		if p.Cache != nil {
			t0 := time.Now()
			if !m.exactOnly && rootEnd >= rootMinTokens && rootEnd < len(tokens) {
				if _, ok := p.Cache.Find(tokens[:rootEnd]); !ok {
					m.storeRoot(p.Cache, pl.slot)
				}
			}
			var cached struct {
				CachedTokens int `json:"cached_tokens"`
			}
			_ = json.Unmarshal([]byte(takeStr(C.ztde_gen_stats(g))), &cached)
			if len(tokens) >= p.Cache.MinTokens() && len(tokens)-cached.CachedTokens >= snapshotMinNew {
				m.save(p.Cache, pl.slot)
				sl.saved = false // completion tokens are not in the snapshot yet
			}
			st.snapshotMS = float64(time.Since(t0).Microseconds()) / 1000
		}
	})
	if serr != nil {
		m.do(func() { C.ztde_gen_free(g) })
		<-m.sem
		return nil, serr
	}
	return st, nil
}

type placement struct {
	slot      int
	tier      string // "vram", "ram", "disk", or ""
	shared    int    // tokens shared from another resident slot without copying
	restored  int    // tokens loaded from RAM or disk prompt cache
	restoreMS float64
}

func (m *Model) seqTokens(s int) []int32 {
	var ptr *C.int32_t
	n := int(C.ztde_seq_tokens(m.m, C.int32_t(s), &ptr))
	if n == 0 || ptr == nil {
		return nil
	}
	return append([]int32(nil), unsafe.Slice((*int32)(unsafe.Pointer(ptr)), n)...)
}

func commonPrefix(a, b []int32) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}

func sameConversation(have []int32, l, rootEnd int, slotConv, conv string) bool {
	if slotConv != "" && conv != "" {
		return slotConv == conv && l > 0
	}
	switch {
	case l == 0:
		return false
	case l >= len(have)-16:
		return true
	case rootEnd > 0:
		return l > rootEnd
	default:
		return 2*l >= len(have)
	}
}

func (m *Model) victim(exclude int) int {
	v := -1
	for i := range m.slots {
		if i == exclude {
			continue
		}
		if len(m.seqTokens(i)) == 0 {
			return i
		}
		if v < 0 || m.slots[i].used.Before(m.slots[v].used) {
			v = i
		}
	}
	if v < 0 {
		return exclude
	}
	return v
}

func (m *Model) cacheConstraint(minMatch int) engine.CacheConstraint {
	return engine.CacheConstraint{
		SWAWindow: m.swaWindow,
		ExactOnly: m.exactOnly,
		MaxTokens: m.nCtx,
		MinMatch:  minMatch,
	}
}

// place chooses the slot for tokens and populates it with the longest valid
// reusable prefix: the slot itself, another slot's shared prefix cells, or a
// verified entry from RAM or disk. Runs on the pinned OS thread.
func (m *Model) place(cache engine.PrefixCache, tokens []int32, rootEnd int, conv string) placement {
	best, bestL := -1, 0
	var bestToks []int32
	for i := range m.slots {
		t := m.seqTokens(i)
		if l := commonPrefix(t, tokens); l > bestL {
			best, bestL, bestToks = i, l, t
		}
	}
	// Prefer the slot already holding this conversation when it shares a
	// comparable prefix, before evaluating cache lookups or choosing the target
	// slot.
	if conv != "" {
		for i := range m.slots {
			if m.slots[i].conv == conv {
				if t := m.seqTokens(i); commonPrefix(t, tokens) > 0 && commonPrefix(t, tokens)+64 >= bestL {
					best, bestL, bestToks = i, commonPrefix(t, tokens), t
				}
				break
			}
		}
	}

	var (
		e    *engine.CacheEntry
		cm   int
		tier string
	)
	t0 := time.Now()
	if cache != nil && len(tokens) > 0 {
		minMatch := 0
		if bestL > 0 {
			minMatch = bestL + 64
		}
		var ok bool
		if cm, e, tier, ok = cache.Lookup(tokens, m.cacheConstraint(minMatch)); !ok {
			e = nil
		}
	}

	pl := placement{slot: best}
	same := best >= 0 && sameConversation(bestToks, bestL, rootEnd, m.slots[best].conv, conv)
	if !same {
		pl.slot = m.victim(best)
		if pl.slot < 0 {
			pl.slot = 0
		}
	}
	switch {
	case pl.slot != best:
		m.evict(cache, pl.slot)
	case cache == nil || m.slots[best].saved:
	case !same:
		m.save(cache, best) // another conversation is about to be overwritten
	case len(bestToks)-bestL >= cache.MinTokens()/4:
		m.save(cache, best) // the trimmed tail belongs to another branch
	}

	if e != nil {
		if err := m.restoreEntry(cache, pl.slot, e, 0); err == nil && int(C.ztde_seq_trim(m.m, C.int32_t(pl.slot), C.int32_t(cm))) == cm {
			pl.tier = tier
			pl.restored = cm
			pl.restoreMS = float64(time.Since(t0).Microseconds()) / 1000
			m.slots[pl.slot].saved = true
			return pl
		}
		C.ztde_seq_clear(m.m, C.int32_t(pl.slot))
	}

	if best >= 0 && best != pl.slot && bestL >= rootMinTokens/2 {
		if C.ztde_seq_copy(m.m, C.int32_t(best), C.int32_t(pl.slot), C.int32_t(bestL)) == 0 {
			pl.tier = "vram"
			pl.shared = bestL
		}
	} else if best == pl.slot && bestL > 0 {
		pl.tier = "vram"
	}
	return pl
}

// restoreEntry loads e into slot s, ensuring the slot first holds e's parent
// prefix from another slot, from itself, or from the prompt cache.
func (m *Model) restoreEntry(cache engine.PrefixCache, s int, e *engine.CacheEntry, depth int) error {
	if e == nil || len(e.State) == 0 || len(e.Tokens) == 0 {
		return fmt.Errorf("llama: restore: %w: empty entry", constants.ErrEnginePromptCacheInvalid)
	}
	if e.Start > 0 {
		if depth > 8 {
			return fmt.Errorf("llama: restore: %w: cache tree too deep", constants.ErrEnginePromptCacheInvalid)
		}
		have := m.seqTokens(s)
		if commonPrefix(have, e.Tokens) < e.Start {
			src := -1
			for i := range m.slots {
				if i != s && commonPrefix(m.seqTokens(i), e.Tokens) >= e.Start {
					src = i
					break
				}
			}
			if src < 0 || C.ztde_seq_copy(m.m, C.int32_t(src), C.int32_t(s), C.int32_t(e.Start)) != 0 {
				p, ok := cache.Get(e.Parent)
				if !ok || len(p.Tokens) != e.Start || commonPrefix(p.Tokens, e.Tokens) != e.Start {
					return fmt.Errorf("llama: restore: %w: parent entry missing", constants.ErrEnginePromptCacheInvalid)
				}
				if err := m.restoreEntry(cache, s, p, depth+1); err != nil {
					return err
				}
			}
		}
		if int(C.ztde_seq_trim(m.m, C.int32_t(s), C.int32_t(e.Start))) != e.Start {
			return fmt.Errorf("llama: restore: %w: parent prefix lost", constants.ErrEnginePromptCacheInvalid)
		}
	}
	var cerr *C.char
	if C.ztde_seq_restore(m.m, C.int32_t(s), unsafe.Pointer(&e.State[0]), C.size_t(len(e.State)), C.int32_t(e.Start),
		(*C.int32_t)(unsafe.Pointer(&e.Tokens[0])), C.int32_t(len(e.Tokens)), &cerr) != 0 {
		return takeErr(cerr)
	}
	return nil
}

func (m *Model) snapshot(s, start, end int) []byte {
	size := C.ztde_seq_snapshot(m.m, C.int32_t(s), C.int32_t(start), C.int32_t(end), nil, 0)
	if size == 0 {
		return nil
	}
	buf := make([]byte, int(size))
	if C.ztde_seq_snapshot(m.m, C.int32_t(s), C.int32_t(start), C.int32_t(end), unsafe.Pointer(&buf[0]), size) != size {
		return nil
	}
	return buf
}

func (m *Model) storeRoot(cache engine.PrefixCache, s int) string {
	if m.exactOnly {
		return ""
	}
	sl := m.slots[s]
	toks := m.seqTokens(s)
	if sl.rootEnd < rootMinTokens || sl.rootEnd > len(toks) {
		return ""
	}
	minPos := int(C.ztde_seq_state_min_pos(m.m, C.int32_t(s), 0, C.int32_t(sl.rootEnd)))
	if minPos < 0 || minPos >= sl.rootEnd {
		return ""
	}
	state := m.snapshot(s, 0, sl.rootEnd)
	if state == nil {
		return ""
	}
	var segs []engine.Segment
	for _, sg := range sl.segs {
		if sg.End <= sl.rootEnd {
			segs = append(segs, sg)
		}
	}
	return cache.Store(&engine.CacheEntry{
		Tokens:   toks[:sl.rootEnd],
		MinPos:   minPos,
		State:    state,
		Segments: segs,
	})
}

func (m *Model) save(cache engine.PrefixCache, s int) {
	sl := &m.slots[s]
	toks := m.seqTokens(s)
	if cache == nil || len(toks) < cache.MinTokens() {
		sl.saved = true
		return
	}
	if _, ok := cache.Find(toks); ok {
		sl.saved = true
		return
	}
	parent := ""
	if !m.exactOnly && sl.rootEnd >= rootMinTokens && sl.rootEnd < len(toks) {
		if id, ok := cache.Find(toks[:sl.rootEnd]); ok {
			parent = id
		} else {
			parent = m.storeRoot(cache, s)
		}
	}
	if parent != "" {
		minPos := int(C.ztde_seq_state_min_pos(m.m, C.int32_t(s), C.int32_t(sl.rootEnd), 0))
		if minPos >= 0 && minPos < len(toks) {
			if state := m.snapshot(s, sl.rootEnd, 0); state != nil &&
				cache.Store(&engine.CacheEntry{
					Tokens:   toks,
					MinPos:   minPos,
					Start:    sl.rootEnd,
					Parent:   parent,
					State:    state,
					Segments: sl.segs,
				}) != "" {
				sl.saved = true
				return
			}
		}
	}
	minPos := int(C.ztde_seq_state_min_pos(m.m, C.int32_t(s), 0, 0))
	if minPos >= 0 && minPos < len(toks) {
		if state := m.snapshot(s, 0, 0); state != nil {
			cache.Store(&engine.CacheEntry{
				Tokens:   toks,
				MinPos:   minPos,
				State:    state,
				Segments: sl.segs,
			})
		}
	}
	sl.saved = true
}

func (m *Model) evict(cache engine.PrefixCache, s int) {
	if !m.slots[s].saved && len(m.seqTokens(s)) > 0 {
		m.save(cache, s)
	}
	C.ztde_seq_clear(m.m, C.int32_t(s))
	m.slots[s] = slotState{}
}

func (m *Model) makeRoom(cache engine.PrefixCache, cur int) bool {
	v := -1
	for i := range m.slots {
		if i != cur && len(m.seqTokens(i)) > 0 && (v < 0 || m.slots[i].used.Before(m.slots[v].used)) {
			v = i
		}
	}
	if v < 0 {
		return false
	}
	m.evict(cache, v)
	return true
}

// Flush implements engine.Flusher: waits for any running generation to finish
// and saves every unsaved conversation held in the KV cache.
func (m *Model) Flush(cache engine.PrefixCache) {
	if cache == nil {
		return
	}
	m.sem <- struct{}{}
	defer func() { <-m.sem }()

	m.mu.Lock()
	active := m.m != nil
	m.mu.Unlock()
	if !active {
		return
	}
	m.do(func() {
		for i := range m.slots {
			if !m.slots[i].saved && len(m.seqTokens(i)) > 0 {
				m.save(cache, i)
			}
		}
	})
}

// SupportsDecision reports whether the loaded GGUF model supports native
// in-process System One decision scoring. Cached once at Load time so concurrent
// or post-Close callers never race with or send on m.calls.
func (m *Model) SupportsDecision() bool {
	return m.supportsDecision
}

// Decide implements engine.Decider, evaluating a System One decision request
// JSON in-process on the model's pinned OS thread with shared-prefix KV reuse.
func (m *Model) Decide(ctx context.Context, modelName string, requestBody []byte) ([]byte, error) {
	select {
	case m.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-m.sem }()

	m.mu.Lock()
	active := m.m != nil
	m.mu.Unlock()
	if !active {
		return nil, constants.ErrEngineBackendFailed
	}

	var (
		raw    string
		rc     C.int32_t
		errMsg error
	)
	m.do(func() {
		if m.m == nil {
			rc = -3
			errMsg = constants.ErrEngineBackendFailed
			return
		}
		cModel := C.CString(modelName)
		defer C.free(unsafe.Pointer(cModel))
		cReq := C.CString(string(requestBody))
		defer C.free(unsafe.Pointer(cReq))
		var cResp *C.char
		var cErr *C.char
		rc = C.ztde_model_decide(m.m, cModel, cReq, &cResp, &cErr)
		if cResp != nil {
			raw = takeStr(cResp)
		}
		if cErr != nil {
			errMsg = takeErr(cErr)
		}
		// ztde_model_decide clears slots 1..n_slots-1 and may retain only a
		// shared decision prefix in seq 0. Mark slot 0 saved so chat prompt
		// caching never snapshots a decision prefix on eviction.
		for i := range m.slots {
			m.slots[i] = slotState{}
		}
		if len(m.slots) > 0 && len(m.seqTokens(0)) > 0 {
			m.slots[0].saved = true
		}
	})

	switch rc {
	case 0:
		return []byte(raw), nil
	case -1:
		if errMsg != nil {
			return nil, fmt.Errorf("llama decide: %w: %w", constants.ErrInferenceDecisionUnsupported, errMsg)
		}
		return nil, constants.ErrInferenceDecisionUnsupported
	case -2:
		if errMsg != nil {
			return nil, fmt.Errorf("llama decide: %w: %w", constants.ErrInferenceDecisionRequestInvalid, errMsg)
		}
		return nil, constants.ErrInferenceDecisionRequestInvalid
	case C.ZTDE_DECIDE_ERR_CONTEXT_OVERFLOW:
		if errMsg != nil {
			return nil, fmt.Errorf("llama decide: %w: %w", constants.ErrInferenceContextOverflow, errMsg)
		}
		return nil, constants.ErrInferenceContextOverflow
	default:
		if errMsg != nil {
			return nil, fmt.Errorf("llama decide: %w: %w", constants.ErrInferenceBackendUnavailable, errMsg)
		}
		return nil, constants.ErrInferenceBackendUnavailable
	}
}

// Prefetch implements engine.Prefetcher. When the model is idle it loads the
// best saved state for tokens into a KV slot (never the most recently used
// slot when multiple slots exist); while a generation runs it warms RAM only.
func (m *Model) Prefetch(cache engine.PrefixCache, tokens []int32) string {
	if len(tokens) == 0 {
		return ""
	}
	select {
	case m.sem <- struct{}{}:
	default:
		if cache != nil {
			cache.Warm(tokens)
			return "ram"
		}
		return ""
	}
	defer func() { <-m.sem }()

	m.mu.Lock()
	active := m.m != nil
	m.mu.Unlock()
	if !active {
		return ""
	}

	tier := ""
	m.do(func() {
		bestL, mru := 0, -1
		for i := range m.slots {
			if l := commonPrefix(m.seqTokens(i), tokens); l > bestL {
				bestL = l
			}
			if mru < 0 || m.slots[i].used.After(m.slots[mru].used) {
				mru = i
			}
		}
		if bestL >= len(tokens)-16 {
			tier = "vram"
			return
		}
		if cache == nil {
			return
		}
		minMatch := 0
		if bestL > 0 {
			minMatch = bestL + 64
		}
		cm, e, _, ok := cache.Lookup(tokens, m.cacheConstraint(minMatch))
		if !ok {
			return
		}
		s := m.victim(mru)
		if s < 0 || (s == mru && len(m.slots) > 1) {
			return
		}
		m.evict(cache, s)
		if err := m.restoreEntry(cache, s, e, 0); err != nil || int(C.ztde_seq_trim(m.m, C.int32_t(s), C.int32_t(cm))) != cm {
			C.ztde_seq_clear(m.m, C.int32_t(s))
			return
		}
		sl := &m.slots[s]
		sl.used = time.Now()
		sl.saved = true
		sl.segs = e.Segments
		sl.rootEnd = 0
		for _, sg := range e.Segments {
			if sg.Kind == "tools" || (sg.Kind == "system" && sl.rootEnd == 0) {
				sl.rootEnd = sg.End
			}
		}
		tier = "vram"
	})
	return tier
}

type stream struct {
	mu         sync.Mutex
	m          *Model
	g          *C.ztde_gen
	cache      engine.PrefixCache
	place      placement
	closed     bool
	snapshotMS float64
}

func (s *stream) Step(ctx context.Context) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", true, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.g == nil {
		return "", true, constants.ErrEngineModelClosed
	}

	var piece, cerr *C.char
	var rc C.int32_t
	text := ""
	for {
		if err := ctx.Err(); err != nil {
			return text, true, err
		}
		s.m.do(func() { rc = C.ztde_gen_step(s.g, &piece, &cerr) })
		text += takeStr(piece)
		piece = nil
		if rc != -2 {
			break
		}
		var ok bool
		s.m.do(func() { ok = s.m.makeRoom(s.cache, s.place.slot) })
		if !ok {
			return text, true, fmt.Errorf("llama: step: %w: KV cache full", constants.ErrEngineBackendFailed)
		}
	}
	switch rc {
	case 0:
		return text, false, nil
	case 1:
		return text, true, nil
	default:
		return text, true, fmt.Errorf("llama: step: %w", takeErr(cerr))
	}
}

func (s *stream) Message(final bool) (engine.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.g == nil {
		return engine.Message{}, constants.ErrEngineModelClosed
	}

	var cerr *C.char
	f := C.int32_t(0)
	if final {
		f = 1
	}
	var out *C.char
	s.m.do(func() { out = C.ztde_gen_msg(s.g, f, &cerr) })
	if out == nil {
		return engine.Message{}, fmt.Errorf("llama: parse: %w", takeErr(cerr))
	}
	var msg engine.Message
	if err := json.Unmarshal([]byte(takeStr(out)), &msg); err != nil {
		return engine.Message{}, fmt.Errorf("llama: parse: %w", err)
	}
	for i := range msg.ToolCalls {
		msg.ToolCalls[i].Index = i
	}
	return msg, nil
}

func (s *stream) Stats() engine.Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.g == nil {
		return engine.Stats{}
	}
	var raw string
	s.m.do(func() { raw = takeStr(C.ztde_gen_stats(s.g)) })
	var st engine.Stats
	_ = json.Unmarshal([]byte(raw), &st)
	st.CacheRestoreMS = s.place.restoreMS
	st.CacheSnapshotMS = s.snapshotMS
	st.RestoredTokens = s.place.restored
	st.SharedTokens = s.place.shared
	st.Slot = s.place.slot
	st.ReusedTokens = st.CachedTokens
	st.CacheTier = s.place.tier
	if st.ReusedTokens == 0 {
		st.CacheTier = ""
	}
	return st
}

func (s *stream) Grammar() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.g == nil {
		return ""
	}
	var g string
	s.m.do(func() { g = takeStr(C.ztde_gen_grammar(s.g)) })
	return g
}

func (s *stream) Transcript() []int32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.g == nil {
		return nil
	}
	var out []int32
	s.m.do(func() {
		out = genPromptTokens(s.g)
		var ptr *C.int32_t
		if n := int(C.ztde_gen_generated(s.g, &ptr)); n > 0 && ptr != nil {
			out = append(out, unsafe.Slice((*int32)(unsafe.Pointer(ptr)), n)...)
		}
	})
	return out
}

func (s *stream) Text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.g == nil {
		return ""
	}
	var t string
	s.m.do(func() { t = takeStr(C.ztde_gen_text(s.g)) })
	return t
}

func (s *stream) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	g := s.g
	s.g = nil
	slot := s.place.slot
	s.mu.Unlock()

	if g != nil {
		s.m.do(func() {
			C.ztde_gen_free(g)
			sl := &s.m.slots[slot]
			sl.used = time.Now()
			sl.saved = false
		})
	}
	<-s.m.sem
}

func boolInt(b bool) C.int32_t {
	if b {
		return 1
	}
	return 0
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%w: model path is not a regular file", constants.ErrEngineBackendFailed)
	}
	h := sha256.New()
	buf := make([]byte, modelHashBufferBytes)
	if _, err := io.CopyBuffer(h, f, buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
