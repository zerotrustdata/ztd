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

// Flusher is implemented by backends that can save the conversations held
// in their KV cache, e.g. at shutdown.
type Flusher interface {
	Flush(cache PrefixCache)
}

// Prefetcher is implemented by backends that can load a conversation's
// saved state into the KV cache ahead of its next request.
type Prefetcher interface {
	// PromptTokens renders and tokenizes the prompt of p without generating.
	PromptTokens(ctx context.Context, p GenParams) ([]int32, error)
	// Prefetch makes tokens' longest saved prefix resident and reports the
	// tier it ended in: "vram", "ram", or "" when nothing was saved.
	Prefetch(cache PrefixCache, tokens []int32) string
}

// KVConfigurer is implemented by backends whose saved states depend on the
// KV cache configuration (types, sliding-window mode, attention kernel).
type KVConfigurer interface {
	KVConfig() string
}

// Decider is implemented by backends that support native in-process System One
// decision inference (noul, choice, score) over a loaded decision GGUF model.
type Decider interface {
	Decide(ctx context.Context, modelName string, requestBody []byte) ([]byte, error)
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
	// Transcript is the prompt followed by every completion token accepted
	// (end-of-generation excluded): the exact tokens the next turn of this
	// conversation can continue from.
	Transcript() []int32
	// Text is the raw generated text.
	Text() string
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
	// ReasoningBudgetTokens caps generated reasoning tokens before the sampler
	// forces clean thought-channel closure using the chat template's closing
	// tag. Nil or negative disables the cap; 0 forces immediate closure.
	ReasoningBudgetTokens *int
	// ReasoningBudgetMessage is optional text prepended right before the
	// forced reasoning close tag when ReasoningBudgetTokens is exhausted.
	ReasoningBudgetMessage string
	StopSequences          []string
	JSONSchema             json.RawMessage
	// LogitBias maps token IDs to additive logit biases (OpenAI logit_bias).
	// Values are validated to [-100, 100] and applied before the grammar so
	// biases cannot push sampling outside the policy grammar.
	LogitBias map[int32]float32
	// DenyLiterals lists case-sensitive literal strings (length >= 6) that the
	// sampler masks out before selecting tokens across reasoning and content.
	// Populated strictly inside local Operator memory for sensitive secrets and
	// never logged or serialized into request hashes.
	DenyLiterals []string
	// JumpForward appends grammar-forced text without sampling it.
	JumpForward bool
	// RewriteGrammar, when set, receives the tool-call grammar the template
	// produced and returns the grammar to enforce. It must only narrow it.
	RewriteGrammar func(grammar string) string
	// Cache, when set, restores the longest valid saved prompt prefix before
	// prefill and saves the prompt state after it.
	Cache PrefixCache
	// ConvID identifies the conversation across turns (tools, system prompt,
	// first user message), so the backend keeps one KV slot per conversation.
	ConvID string
	// Append, when set, builds the prompt from the conversation's previous
	// transcript plus the rendering of the messages after the reply, so the
	// chat template never rewrites an earlier turn.
	Append *AppendHint
}

// AppendHint is the input of append-only history rendering.
type AppendHint struct {
	// Tokens is the previous request's Transcript.
	Tokens []int32
	// Anchor is the tail of the previous reply's generated text.
	Anchor string
	// Messages are the request's messages with Sentinel at the start of the
	// first message after the reply.
	Messages json.RawMessage
	Sentinel string
}

// Segment is a span of prompt tokens ending at End: "system" (the system
// prompt), "tools" (the tool schemas), and "conversation". The tools segment
// is the only part of a prompt the policy shapes (it narrows the schemas),
// so it alone carries the policy digest.
type Segment struct {
	Kind         string `json:"kind"`
	End          int    `json:"end"`
	PolicySHA256 string `json:"policy_sha256,omitempty"`
}

// CacheEntry is one saved KV state. A root entry (Start 0) covers Tokens[0:];
// a child covers Tokens[Start:] on top of its Parent, whose Tokens are exactly
// this entry's Tokens[:Start]. MinPos records the earliest contiguous SWA or
// recurrent KV position preserved in the serialized entry.
type CacheEntry struct {
	ID       string
	Tokens   []int32
	MinPos   int
	Start    int
	Parent   string
	State    []byte
	Segments []Segment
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

// PrefixCache stores prompt states (KV cache snapshots) keyed by token prefix,
// in RAM and on disk. Implementations bind entries to the model digest, KV
// configuration, parent span, and SWA/recurrent floor and sign them.
type PrefixCache interface {
	// Lookup returns the entry sharing the longest reusable prefix with tokens
	// under constraint, its verified state, and the tier it came from ("ram"
	// or "disk").
	Lookup(tokens []int32, constraint CacheConstraint) (match int, entry *CacheEntry, tier string, ok bool)
	// Get returns the verified entry with this ID.
	Get(id string) (*CacheEntry, bool)
	// Store saves an entry (RAM now, disk in the background) and returns its
	// ID, or "" if rejected. It takes ownership of e.State.
	Store(e *CacheEntry) string
	// Find returns the ID of an entry covering exactly tokens.
	Find(tokens []int32) (string, bool)
	// Warm loads tokens' best entry and its parent into RAM in the background.
	Warm(tokens []int32)
	// MinTokens is the shortest non-root prompt worth saving or restoring.
	MinTokens() int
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
	PromptTokens          int     `json:"prompt_tokens"`
	CachedTokens          int     `json:"cached_tokens"`
	CompletionTokens      int     `json:"completion_tokens"`
	ForcedTokens          int     `json:"forced_tokens"`
	Jumps                 int     `json:"jumps"`
	RestoredTokens        int     `json:"restored_tokens"`
	CacheRestoreMS        float64 `json:"cache_restore_ms"`
	CacheSnapshotMS       float64 `json:"cache_snapshot_ms"`
	PrefillMS             float64 `json:"prefill_ms"`
	SampleMS              float64 `json:"sample_ms"`
	DecodeMS              float64 `json:"decode_ms"`
	ParseMS               float64 `json:"parse_ms"`
	ChatFormat            string  `json:"chat_format"`
	GrammarLazy           bool    `json:"grammar_lazy"`
	ReasoningBudgetForced bool    `json:"reasoning_budget_forced,omitempty"`
	FinishReason          string  `json:"finish_reason"`
	// Append is "used", "off", or "fallback: <reason>".
	Append    string `json:"append"`
	SystemEnd int    `json:"system_end"`
	ToolsEnd  int    `json:"tools_end"`
	// CacheTier is where the reused prefix came from: "vram" (a KV slot),
	// "ram", "disk", or "" (none).
	CacheTier    string `json:"cache_tier"`
	ReusedTokens int    `json:"reused_tokens"`
	// SharedTokens were taken from another conversation's slot without
	// copying cells (the shared system/tools prefix).
	SharedTokens int `json:"shared_tokens"`
	Slot         int `json:"slot"`
}
