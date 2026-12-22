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
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/engine"
)

const modelHashBufferBytes = 4 << 20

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
}

// Model is a GGUF model loaded in-process. It serves one generation at a time;
// Start waits for the previous Stream to close or for ctx cancellation.
type Model struct {
	sem       chan struct{}
	mu        sync.Mutex
	m         *C.ztde_model
	name      string
	digest    string
	info      string
	nCtx      int
	swaWindow int
	exactOnly bool
	calls     chan func()
	wg        sync.WaitGroup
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
	_ engine.Backend = (*Model)(nil)
	_ engine.Flusher = (*Model)(nil)
)

func takeErr(cerr *C.char) error {
	if cerr == nil {
		return fmt.Errorf("%w: unknown llama.cpp error", constants.ErrEngineBackendFailed)
	}
	defer C.ztde_str_free(cerr)
	return fmt.Errorf("%w: %s", constants.ErrEngineBackendFailed, C.GoString(cerr))
}

func takeStr(s *C.char) string {
	if s == nil {
		return ""
	}
	defer C.ztde_str_free(s)
	return C.GoString(s)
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
	quiet := C.int32_t(1)
	if p.Verbose {
		quiet = 0
	}
	cp := C.ztde_model_params{
		path:         cpath,
		devices:      cdev,
		n_ctx:        C.int32_t(p.NCtx),
		n_batch:      C.int32_t(p.NBatch),
		n_threads:    C.int32_t(p.NThreads),
		n_gpu_layers: C.int32_t(p.GPULayers),
		quiet:        quiet,
	}
	model := &Model{
		sem:    make(chan struct{}, 1),
		name:   p.Name,
		digest: digest,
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
			NCtx int `json:"n_ctx"`
		}
		if json.Unmarshal([]byte(model.info), &meta) == nil && meta.NCtx > 0 {
			model.nCtx = meta.NCtx
		}
		var swa, exact C.int32_t
		C.ztde_model_cache_caps(cm, &swa, &exact)
		model.swaWindow = int(swa)
		model.exactOnly = exact != 0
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

	var stopJSON string
	if len(p.StopSequences) > 0 {
		encoded, err := json.Marshal(p.StopSequences)
		if err != nil {
			<-m.sem
			return nil, fmt.Errorf("llama: marshal stop sequences: %w", err)
		}
		stopJSON = string(encoded)
	}

	cs := []*C.char{
		C.CString(string(p.Messages)),
		C.CString(string(p.Tools)),
		C.CString(string(p.ToolChoice)),
		C.CString(stopJSON),
		C.CString(string(p.JSONSchema)),
	}
	defer func() {
		for _, s := range cs {
			C.free(unsafe.Pointer(s))
		}
	}()

	gp := C.ztde_gen_params{
		messages_json:       cs[0],
		tools_json:          cs[1],
		tool_choice_json:    cs[2],
		stop_json:           cs[3],
		json_schema:         cs[4],
		parallel_tool_calls: boolInt(p.ParallelToolCalls),
		max_tokens:          C.int32_t(p.MaxTokens),
		temperature:         -1,
		top_p:               -1,
		top_k:               -1,
		min_p:               -1,
		seed:                C.uint32_t(0xFFFFFFFF),
		enable_thinking:     -1,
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
			<-m.sem
			return nil, fmt.Errorf("llama: allocate logit bias: %w", constants.ErrEngineBackendFailed)
		}
		defer C.free(unsafe.Pointer(toks))
		defer C.free(unsafe.Pointer(vals))
		ts := unsafe.Slice(toks, n)
		vs := unsafe.Slice(vals, n)
		i := 0
		for tok, b := range p.LogitBias {
			ts[i], vs[i] = C.int32_t(tok), C.float(b)
			i++
		}
		gp.logit_bias_tokens, gp.logit_bias_values, gp.n_logit_bias = toks, vals, C.int32_t(n)
	}

	var g *C.ztde_gen
	var serr error
	m.do(func() {
		var cerr *C.char
		g = C.ztde_gen_prepare(m.m, &gp, &cerr)
		if g == nil {
			serr = fmt.Errorf("llama: start: %w", takeErr(cerr))
		}
	})
	if serr != nil {
		<-m.sem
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
		<-m.sem
		return nil, fmt.Errorf("llama: start: %w", err)
	}
	st := &stream{m: m, g: g}
	var tokens []int32
	m.do(func() {
		var cerr *C.char
		if C.ztde_gen_begin(g, override, boolInt(p.JumpForward), &cerr) != 0 {
			serr = fmt.Errorf("llama: start: %w", takeErr(cerr))
			return
		}
		if p.Cache != nil {
			m.saveCurrent(p.Cache, g)
			var ptr *C.int32_t
			n := int(C.ztde_gen_prompt_tokens(g, &ptr))
			if n > 0 && ptr != nil {
				tokens = append([]int32(nil), unsafe.Slice((*int32)(unsafe.Pointer(ptr)), n)...)
			}
			st.memPrefix = int(C.ztde_gen_memory_prefix(g))
		}
	})
	if serr != nil {
		m.do(func() { C.ztde_gen_free(g) })
		<-m.sem
		return nil, serr
	}

	var restoreMatch, restoreTotal int
	var restoreState []byte
	var restoreOK bool
	var restoreStart time.Time
	if p.Cache != nil && len(tokens) >= p.Cache.MinTokens() {
		if err := ctx.Err(); err != nil {
			m.do(func() { C.ztde_gen_free(g) })
			<-m.sem
			return nil, fmt.Errorf("llama: start: %w", err)
		}
		restoreStart = time.Now()
		constraint := engine.CacheConstraint{
			SWAWindow: m.swaWindow,
			ExactOnly: m.exactOnly,
			MaxTokens: m.nCtx,
			MinMatch:  st.memPrefix,
		}
		restoreMatch, restoreTotal, restoreState, restoreOK = p.Cache.Lookup(tokens, constraint)
	}

	if err := ctx.Err(); err != nil {
		m.do(func() { C.ztde_gen_free(g) })
		<-m.sem
		return nil, fmt.Errorf("llama: start: %w", err)
	}

	m.do(func() {
		var cerr *C.char
		if restoreOK && restoreMatch > st.memPrefix && len(restoreState) > 0 {
			if C.ztde_gen_restore(g, unsafe.Pointer(&restoreState[0]), C.size_t(len(restoreState)),
				C.int32_t(restoreTotal), C.int32_t(restoreMatch), &cerr) != 0 {
				_ = takeErr(cerr) // a rejected state is a cache miss; prefill recomputes
			} else {
				st.restoreMS = float64(time.Since(restoreStart).Microseconds()) / 1000
			}
		}
		if C.ztde_gen_prefill(g, &cerr) != 0 {
			serr = fmt.Errorf("llama: prefill: %w", takeErr(cerr))
			return
		}
		if p.Cache != nil && len(tokens) >= p.Cache.MinTokens() && st.shouldSnapshot(len(tokens)) {
			st.snapshot(p.Cache, tokens)
		}
	})
	if serr != nil {
		m.do(func() { C.ztde_gen_free(g) })
		<-m.sem
		return nil, serr
	}
	return st, nil
}

// Flush implements engine.Flusher: it waits for any running generation to
// finish and saves the conversation currently held in the KV cache.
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
	m.do(func() { m.saveCurrent(cache, nil) })
}

// saveCurrent saves the conversation in the KV cache (prompt plus generated
// tokens) when the next request will replace most of it and it is not saved
// yet. Runs on the pinned OS thread.
func (m *Model) saveCurrent(cache engine.PrefixCache, g *C.ztde_gen) {
	var ptr *C.int32_t
	n := int(C.ztde_model_cached_tokens(m.m, &ptr))
	if n < cache.MinTokens() || ptr == nil {
		return
	}
	if g != nil && int(C.ztde_gen_memory_prefix(g)) >= n-cache.MinTokens()/4 {
		return // the new request keeps most of it in memory
	}
	minPos := int(C.ztde_model_state_min_pos(m.m))
	if minPos < 0 || minPos >= n {
		return
	}
	cached := append([]int32(nil), unsafe.Slice((*int32)(unsafe.Pointer(ptr)), n)...)
	if cache.Has(cached) {
		return
	}
	size := C.ztde_model_snapshot(m.m, nil, 0)
	if size == 0 {
		return
	}
	buf := make([]byte, int(size))
	if C.ztde_model_snapshot(m.m, unsafe.Pointer(&buf[0]), size) == size {
		cache.Store(cached, minPos, buf)
	}
}

type stream struct {
	mu         sync.Mutex
	m          *Model
	g          *C.ztde_gen
	closed     bool
	memPrefix  int
	restoreMS  float64
	snapshotMS float64
}

// shouldSnapshot reports whether this prompt added enough newly prefilled
// tokens beyond memory or disk restore to be worth writing to disk.
// Runs on the pinned OS thread.
func (s *stream) shouldSnapshot(n int) bool {
	var st engine.Stats
	_ = json.Unmarshal([]byte(takeStr(C.ztde_gen_stats(s.g))), &st)
	covered := s.memPrefix
	if st.RestoredTokens > covered {
		covered = st.RestoredTokens
	}
	return n-covered >= 256
}

// snapshot copies the sequence state after prefill and hands it to the cache
// for asynchronous signing and persistence. Runs on the pinned OS thread.
func (s *stream) snapshot(cache engine.PrefixCache, tokens []int32) {
	minPos := int(C.ztde_model_state_min_pos(s.m.m))
	if minPos < 0 || minPos >= len(tokens) {
		return
	}
	t0 := time.Now()
	size := C.ztde_gen_snapshot(s.g, nil, 0)
	if size == 0 {
		return
	}
	buf := make([]byte, int(size))
	if C.ztde_gen_snapshot(s.g, unsafe.Pointer(&buf[0]), size) != size {
		return
	}
	cache.Store(tokens, minPos, buf)
	s.snapshotMS = float64(time.Since(t0).Microseconds()) / 1000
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
	s.m.do(func() { rc = C.ztde_gen_step(s.g, &piece, &cerr) })
	text := takeStr(piece)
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
	st.CacheRestoreMS = s.restoreMS
	st.CacheSnapshotMS = s.snapshotMS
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

func (s *stream) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	g := s.g
	s.g = nil
	s.mu.Unlock()

	if g != nil {
		s.m.do(func() { C.ztde_gen_free(g) })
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
