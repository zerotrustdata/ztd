// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package inferencetest holds test support for inference providers: an
// in-process llama-server router and the fake llama-server executable built
// on it. It imports nothing from the inference package, so the inference
// package's own tests can use it; it keeps its own copies of the wire shapes.
package inferencetest

import (
	"bytes"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

// FakeLlamaCppContextWindow is the n_ctx FakeLlamaCppRouter reports for a
// loaded model unless ContextWindow is changed.
const FakeLlamaCppContextWindow = 8192

// FakeLlamaCppStream is a scripted /v1/chat/completions stream with per-token
// timings: content "hello", a stop, and a usage chunk with timings.
const FakeLlamaCppStream = "data: {\"model\":\"qwen3\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"}}],\"timings\":{\"predicted_n\":1}}\n\n" +
	"data: {\"model\":\"qwen3\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
	"data: {\"model\":\"qwen3\",\"choices\":[],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":2},\"timings\":{\"cache_n\":3,\"prompt_ms\":4,\"predicted_n\":2,\"predicted_ms\":8}}\n\n" +
	"data: [DONE]\n\n"

// FakeLlamaCppRouter is an in-process llama-server router: a fixed model list
// with mutable status, the model lifecycle the backend drives (list, load,
// props, unload), a scripted chat stream, and a record of calls.
//
// With APIKey set it enforces the key as llama-server does: every path except
// /health and /v1/health requires "Authorization: Bearer <key>" or
// "X-Api-Key: <key>", and a missing or wrong key is 401. With no key nothing is
// checked, matching llama-server started without one.
//
// Set the exported fields before the router serves requests.
type FakeLlamaCppRouter struct {
	// Stream is the scripted /v1/chat/completions server-sent event body.
	Stream string
	// ContextWindow is the n_ctx /props reports for a loaded model; zero
	// reports none.
	ContextWindow int64
	// LoadFails makes a load fall back to unloaded, as a runner that cannot
	// start does.
	LoadFails bool
	// Provider, when set, answers every non-lifecycle route in place of the
	// scripted chat stream.
	Provider http.Handler
	// APIKey, when set, is required as described on the type.
	APIKey string
	// OnLoad, when set, runs for each accepted /models/load, after the model
	// is marked loaded. The fake llama-server starts a model worker here.
	OnLoad func(model string)

	mu       sync.Mutex
	statuses map[string]string
	order    []string
	calls    []string
	rejected []string
	chatBody []byte
}

// NewFakeLlamaCppRouter returns a router listing models, all unloaded.
func NewFakeLlamaCppRouter(models ...string) *FakeLlamaCppRouter {
	router := &FakeLlamaCppRouter{statuses: make(map[string]string), ContextWindow: FakeLlamaCppContextWindow}
	for _, model := range models {
		router.statuses[model] = "unloaded"
		router.order = append(router.order, model)
	}
	return router
}

// SetStatus sets a listed model's router status (for example "loaded").
func (f *FakeLlamaCppRouter) SetStatus(model, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses[model] = status
}

// Calls returns "METHOD /path" for every request that passed the key check,
// in arrival order.
func (f *FakeLlamaCppRouter) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// RejectedCalls returns "METHOD /path" for every request refused for a
// missing or wrong key.
func (f *FakeLlamaCppRouter) RejectedCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.rejected...)
}

// ChatBody returns the raw JSON body of the last /v1/chat/completions
// request, or nil when none arrived.
func (f *FakeLlamaCppRouter) ChatBody() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]byte(nil), f.chatBody...)
}

// fakeRouterPublicPaths are the paths llama-server serves without a key.
var fakeRouterPublicPaths = map[string]bool{"/health": true, "/v1/health": true}

func (f *FakeLlamaCppRouter) authorized(r *http.Request) bool {
	if f.APIKey == "" || fakeRouterPublicPaths[r.URL.Path] {
		return true
	}
	key := r.Header.Get("X-Api-Key")
	if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		key = bearer
	}
	return subtle.ConstantTimeCompare([]byte(key), []byte(f.APIKey)) == 1
}

func (f *FakeLlamaCppRouter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	call := r.Method + " " + r.URL.Path
	if !f.authorized(r) {
		f.mu.Lock()
		f.rejected = append(f.rejected, call)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":401,"message":"Invalid API Key","type":"authentication_error"}}`))
		return
	}
	f.mu.Lock()
	f.calls = append(f.calls, call)
	switch r.URL.Path {
	case "/health", "/v1/health", "/models", "/models/load", "/models/unload", "/props":
	default:
		if f.Provider != nil {
			f.mu.Unlock()
			f.Provider.ServeHTTP(w, r)
			return
		}
	}
	var loaded string
	defer func() {
		f.mu.Unlock()
		if loaded != "" && f.OnLoad != nil {
			f.OnLoad(loaded)
		}
	}()
	switch r.URL.Path {
	case "/health", "/v1/health":
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	case "/models":
		type status struct {
			Value string `json:"value"`
		}
		type model struct {
			ID     string `json:"id"`
			Status status `json:"status"`
		}
		listed := struct {
			Data []model `json:"data"`
		}{}
		for _, id := range f.order {
			listed.Data = append(listed.Data, model{ID: id, Status: status{Value: f.statuses[id]}})
		}
		_ = json.NewEncoder(w).Encode(listed)
	case "/models/load":
		name, ok := f.decodeModel(w, r)
		if !ok {
			return
		}
		f.statuses[name] = "loaded"
		if f.LoadFails {
			f.statuses[name] = "unloaded"
		} else {
			loaded = name
		}
		_, _ = w.Write([]byte(`{"success":true}`))
	case "/props":
		if f.statuses[r.URL.Query().Get("model")] != "loaded" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprintf(w, `{"default_generation_settings":{"n_ctx":%d}}`, f.ContextWindow)
	case "/models/unload":
		name, ok := f.decodeModel(w, r)
		if !ok {
			return
		}
		f.statuses[name] = "unloaded"
		_, _ = w.Write([]byte(`{"success":true}`))
	case "/v1/chat/completions":
		f.chatBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(f.Stream))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// decodeModel reads a {"model": ...} request naming a listed model. It writes
// 404 and returns false for an unknown model. The caller holds f.mu.
func (f *FakeLlamaCppRouter) decodeModel(w http.ResponseWriter, r *http.Request) (string, bool) {
	var request struct {
		Model string `json:"model"`
	}
	_ = json.NewDecoder(r.Body).Decode(&request)
	if _, ok := f.statuses[request.Model]; !ok {
		w.WriteHeader(http.StatusNotFound)
		return "", false
	}
	return request.Model, true
}

// GGUF returns a minimal GGUF v3 file declaring architecture and a 32768
// context length, enough for model discovery and digesting.
func GGUF(architecture string) []byte {
	var out bytes.Buffer
	writeString := func(value string) {
		_ = binary.Write(&out, binary.LittleEndian, uint64(len(value)))
		out.WriteString(value)
	}
	out.WriteString("GGUF")
	_ = binary.Write(&out, binary.LittleEndian, uint32(3))
	_ = binary.Write(&out, binary.LittleEndian, uint64(0)) // tensors
	_ = binary.Write(&out, binary.LittleEndian, uint64(2)) // key-value pairs
	writeString("general.architecture")
	_ = binary.Write(&out, binary.LittleEndian, uint32(8)) // string
	writeString(architecture)
	writeString(architecture + ".context_length")
	_ = binary.Write(&out, binary.LittleEndian, uint32(4)) // uint32
	_ = binary.Write(&out, binary.LittleEndian, uint32(32768))
	return out.Bytes()
}
