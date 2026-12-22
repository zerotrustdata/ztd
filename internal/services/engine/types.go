// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Package engine implements ztd's in-process inference engine: an
// OpenAI-compatible server whose tool calls are constrained by the active
// policy while tokens are sampled, checked incrementally during decoding,
// evaluated against ztd's CEL governance bundle and taint tracker at emission,
// and Ed25519-signed into a hash-chained JSON Lines decision log before any
// byte of a tool call leaves the process.
//
// The llama.cpp runtime lives in package internal/services/engine/llama
// (build tag llamaengine). This package holds the runtime-independent policy,
// guard, decision ledger, and HTTP server so default CGO_ENABLED=0 builds
// compile and test cleanly.
package engine

import (
	"context"
	"encoding/json"
)

// Flusher is implemented by backends that can save the conversation held
// in their KV cache, e.g. at shutdown.
type Flusher interface {
	Flush(cache PrefixCache)
}

// Backend is a loaded model that serves one generation at a time.
type Backend interface {
	// ModelName is the name clients address the model by.
	ModelName() string
	// ModelDigest is the lowercase hex SHA-256 of the loaded GGUF artifact.
	ModelDigest() string
	// Start renders the chat template, compiles the tool-call grammar, and
	// prefills the prompt. The returned Stream holds the model until Close.
	Start(ctx context.Context, p GenParams) (Stream, error)
}

// Stream is one in-flight generation.
type Stream interface {
	// Step samples and decodes one token. done is true once generation ended;
	// piece may be empty.
	Step(ctx context.Context) (piece string, done bool, err error)
	// Message is the assistant message parsed so far. final runs the
	// non-partial parse and may only be called once, after the last Step.
	Message(final bool) (Message, error)
	Stats() Stats
	// Grammar is the GBNF the sampler enforces for tool calls ("" if none).
	Grammar() string
	Close()
}

// GenParams are the inputs of one generation. Tools are always the
// policy-compiled tools, never the client's raw list.
type GenParams struct {
	Messages          json.RawMessage
	Tools             json.RawMessage
	ToolChoice        json.RawMessage
	ParallelToolCalls bool
	MaxTokens         int
	Temperature       *float32
	TopP              *float32
	TopK              *int
	MinP              *float32
	Seed              *uint32
	EnableThinking    *bool
	StopSequences     []string
	JSONSchema        json.RawMessage
	// LogitBias maps token IDs to additive logit biases (OpenAI logit_bias).
	// Values are validated to [-100, 100] and applied before the grammar so
	// biases cannot push sampling outside the policy grammar.
	LogitBias map[int32]float32
	// JumpForward appends grammar-forced text without sampling it.
	JumpForward bool
	// RewriteGrammar, when set, receives the tool-call grammar the template
	// produced and returns the grammar to enforce. It must only narrow it.
	RewriteGrammar func(grammar string) string
	// Cache, when set, restores the longest valid saved prompt prefix before
	// prefill and saves the prompt state after it.
	Cache PrefixCache
}

// CacheConstraint describes the loaded model's KV-cache reuse rules for a
// prompt-cache lookup: dense attention, sliding-window attention (such as
// Gemma 4), or recurrent/hybrid state.
type CacheConstraint struct {
	// SWAWindow is the sliding-window span (e.g. 512 for Gemma 4 E2B/E4B,
	// 1024 for Gemma 4 26B/31B), or 0 for non-SWA models.
	SWAWindow int
	// ExactOnly is true for recurrent or hybrid models whose state cannot be
	// rolled back to a shorter prefix.
	ExactOnly bool
	// MaxTokens is the loaded context window (n_ctx); entries with
	// NTokens >= MaxTokens cannot fit in the current context. Zero disables
	// the context-window check.
	MaxTokens int
	// MinMatch skips entries that do not cover strictly more prompt tokens
	// than MinMatch (for example, the prefix already resident in memory).
	MinMatch int
}

// PrefixCache stores prompt states (KV cache snapshots) keyed by an exact
// token prefix. Implementations bind entries to the model and policy.
type PrefixCache interface {
	// Lookup finds the saved sequence sharing the longest reusable prefix with
	// tokens under constraint. match is that prefix length, total is the saved
	// sequence's length; state covers all total tokens and the caller trims it.
	Lookup(tokens []int32, constraint CacheConstraint) (match, total int, state []byte, ok bool)
	// Store saves the state of the whole token sequence whose serialized KV
	// memory covers positions [minPos, len(tokens)-1]. It takes ownership of
	// state and may write it asynchronously.
	Store(tokens []int32, minPos int, state []byte)
	// MinTokens is the shortest prompt worth saving or restoring.
	MinTokens() int
	// Has reports whether exactly this token sequence is already saved.
	Has(tokens []int32) bool
}

// OpenAITool is a tool definition in OpenAI request shape.
type OpenAITool struct {
	Type     string         `json:"type"`
	Function OpenAIFunction `json:"function"`
}

// OpenAIFunction is an OpenAI function tool definition.
type OpenAIFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Strict      *bool           `json:"strict,omitempty"`
}

// Message is an assistant message in OpenAI chat shape.
type Message struct {
	Role             string     `json:"role,omitempty"`
	Content          *string    `json:"content"`
	ReasoningContent string     `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
}

// ToolCall is an OpenAI function tool call.
type ToolCall struct {
	Index    int          `json:"index"`
	ID       string       `json:"id,omitempty"`
	Type     string       `json:"type,omitempty"`
	Function FunctionCall `json:"function"`
}

// FunctionCall is the name and JSON-encoded arguments of a tool call.
type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// Stats are the execution facts of one generation.
type Stats struct {
	PromptTokens     int     `json:"prompt_tokens"`
	CachedTokens     int     `json:"cached_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	ForcedTokens     int     `json:"forced_tokens"`
	Jumps            int     `json:"jumps"`
	RestoredTokens   int     `json:"restored_tokens"`
	CacheRestoreMS   float64 `json:"cache_restore_ms"`
	CacheSnapshotMS  float64 `json:"cache_snapshot_ms"`
	PrefillMS        float64 `json:"prefill_ms"`
	SampleMS         float64 `json:"sample_ms"`
	DecodeMS         float64 `json:"decode_ms"`
	ParseMS          float64 `json:"parse_ms"`
	ChatFormat       string  `json:"chat_format"`
	GrammarLazy      bool    `json:"grammar_lazy"`
	FinishReason     string  `json:"finish_reason"`
}
