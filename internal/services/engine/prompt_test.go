// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestCanonicalJSON_NormalizesObjectsArraysAndRejectsMalformedTrailing(t *testing.T) {
	valid := map[string]string{
		`{"b": 1, "a": {"d": [1, 2], "c": "x<y"}}`: `{"a":{"c":"x<y","d":[1,2]},"b":1}`,
		` [ {"z":12345678901234567890} ] `:         `[{"z":12345678901234567890}]`,
		`{"a":1.50}`:                               `{"a":1.50}`,
	}
	for in, want := range valid {
		got, ok := canonicalJSON(in)
		assert.True(t, ok, in)
		assert.Equal(t, want, got, in)
	}

	invalid := []string{
		"plain text",
		`"a string"`,
		`{"a":1} trailing`,
		`{"a":1}}`,
		`[1,2]]`,
		`{bad`,
		``,
	}
	for _, in := range invalid {
		got, ok := canonicalJSON(in)
		assert.False(t, ok, in)
		assert.Equal(t, in, got)
	}
}

func TestSortTools_OrdersFunctionsDeterministicallyByName(t *testing.T) {
	tools := []OpenAITool{
		{Function: OpenAIFunction{Name: "write"}},
		{Function: OpenAIFunction{Name: "read"}},
		{Function: OpenAIFunction{Name: "list"}},
	}
	sortTools(tools)
	assert.Equal(t, "list", tools[0].Function.Name)
	assert.Equal(t, "read", tools[1].Function.Name)
	assert.Equal(t, "write", tools[2].Function.Name)
}

func TestCanonicalizeMessages_RewritesToolPayloadsAndPreservesUserText(t *testing.T) {
	raw, err := parseRawMessages(json.RawMessage(`[
		{"role":"user","content":"{\"b\": 1, \"a\": 2}"},
		{"role":"assistant","content":null,"tool_calls":[{"id":"c1","function":{"name":"f","arguments":"{\"y\": 1, \"x\": 2}"}}]},
		{"role":"tool","tool_call_id":"c1","content":"{\"z\": true, \"a\": [3, 1]}"},
		{"role":"tool","tool_call_id":"c2","content":"not json"}]`))
	require.NoError(t, err)
	assert.Equal(t, 2, raw.canonicalize())
	assert.Equal(t, `{"b": 1, "a": 2}`, raw[0]["content"], "user text must never be rewritten")
	fn := raw[1]["tool_calls"].([]any)[0].(map[string]any)["function"].(map[string]any)
	assert.Equal(t, `{"x":2,"y":1}`, fn["arguments"])          //nolint:testifylint // asserting exact canonical JSON byte layout
	assert.Equal(t, `{"a":[3,1],"z":true}`, raw[2]["content"]) //nolint:testifylint // asserting exact canonical JSON byte layout
	assert.Equal(t, "not json", raw[3]["content"])
}

func TestVolatileSystemLines_DetectsAndHoistsWithoutMatchingInstructionProse(t *testing.T) {
	raw, err := parseRawMessages(json.RawMessage(`[
		{"role":"system","content":"You are an agent.\nInclude a timestamp and request_id in every log entry.\nCurrent time: 2026-12-23T01:02:03Z\nRequest ID: 5f0c2b1e-8d4a-4c1b-9f3e-2a7d6b5c4e3f\nBe brief."},
		{"role":"user","content":"first"},
		{"role":"assistant","content":"ok"},
		{"role":"user","content":"second"}]`))
	require.NoError(t, err)

	detected := raw.volatileSystemLines()
	assert.Equal(t, []string{
		"Current time: 2026-12-23T01:02:03Z",
		"Request ID: 5f0c2b1e-8d4a-4c1b-9f3e-2a7d6b5c4e3f",
	}, detected)

	moved := raw.hoistVolatile()
	assert.Len(t, moved, 2)
	assert.Equal(t, "You are an agent.\nInclude a timestamp and request_id in every log entry.\nBe brief.", raw[0]["content"])
	assert.Equal(t, "first", raw[1]["content"], "earlier user messages stay untouched")
	assert.True(t, strings.HasPrefix(raw[3]["content"].(string), "Context:\nCurrent time: 2026-12-23T01:02:03Z\n"))
	assert.True(t, strings.HasSuffix(raw[3]["content"].(string), "\n\nsecond"))

	// Long instruction paragraphs mentioning a date are not hoisted.
	longPara := strings.Repeat("Always obey policy rules established on 2026-01-01. ", 8)
	longMsg, err := parseRawMessages(json.RawMessage(`[{"role":"system","content":` + mustMarshalJSONString(t, longPara) + `},{"role":"user","content":"hi"}]`))
	require.NoError(t, err)
	assert.Empty(t, longMsg.volatileSystemLines())
}

func TestNormMessage_MatchesClientEchoIgnoringIDsAndReasoning(t *testing.T) {
	empty := ""
	ours := replyMessage(Message{
		Content: &empty,
		ToolCalls: []ToolCall{{
			ID:       "call_1",
			Function: FunctionCall{Name: "read_file", Arguments: `{"path": "/workspace/a"}`},
		}},
	})
	echo, err := parseRawMessages(json.RawMessage(`[{"role":"assistant","content":null,"reasoning_content":"dropped later",
		"tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"/workspace/a\"}"}}]}]`))
	require.NoError(t, err)
	assert.Equal(t, normMessage(ours), normMessage(echo[0]))

	other, err := parseRawMessages(json.RawMessage(`[{"role":"assistant","content":null,
		"tool_calls":[{"function":{"name":"read_file","arguments":"{\"path\":\"/workspace/b\"}"}}]}]`))
	require.NoError(t, err)
	assert.NotEqual(t, normMessage(ours), normMessage(other[0]))
}

func TestWithSentinel_MarksTextContentAndRejectsLeadingWhitespace(t *testing.T) {
	raw, err := parseRawMessages(json.RawMessage(`[
		{"role":"user","content":"a"},
		{"role":"tool","content":"r"},
		{"role":"user","content":[{"type":"image_url"},{"type":"text","text":"t"}]},
		{"role":"user","content":" padded"}]`))
	require.NoError(t, err)

	m, ok := withSentinel(raw, 1, "S")
	require.True(t, ok)
	assert.Equal(t, "Sr", m[1]["content"])
	assert.Equal(t, "r", raw[1]["content"], "original slice must stay untouched")

	m, ok = withSentinel(raw, 2, "S")
	require.True(t, ok)
	assert.Equal(t, "St", m[2]["content"].([]any)[1].(map[string]any)["text"])
	assert.Equal(t, "t", raw[2]["content"].([]any)[1].(map[string]any)["text"])

	_, ok = withSentinel(raw, 3, "S")
	assert.False(t, ok, "leading whitespace that a template may trim must fail closed")
}

func TestTranscriptStore_TracksSwitchesAndEvictsBoundedMaps(t *testing.T) {
	ts := newTranscriptStore(3)
	ts.put("ka", &transcript{tokens: []int32{1}, conv: "A"})
	ts.put("kb", &transcript{tokens: []int32{2}, conv: "B"})
	ts.put("kc", &transcript{tokens: []int32{3}, conv: "C"})
	for range 3 {
		ts.switched("A")
		ts.switched("B")
		ts.switched("C")
	}
	next, toks := ts.switched("A")
	assert.Equal(t, "B", next)
	assert.Equal(t, []int32{2}, toks)
	next, _ = ts.switched("B")
	assert.Equal(t, "C", next)

	// Adding a 4th conversation evicts the oldest conversation and prunes its
	// transition edges so memory stays bounded.
	ts.put("kd", &transcript{tokens: []int32{4}, conv: "D"})
	_, okA := ts.get("ka")
	assert.False(t, okA)
	assert.Len(t, ts.conv, 3)
	assert.NotContains(t, ts.next, "A")
}

func TestConversationID_ComputesStableKeyAcrossTurns(t *testing.T) {
	tools := json.RawMessage(`[{"type":"function","function":{"name":"read_file"}}]`)
	turn1 := json.RawMessage(`[{"role":"system","content":"sys"},{"role":"user","content":"first"}]`)
	turn2 := json.RawMessage(`[{"role":"system","content":"sys"},{"role":"user","content":"first"},{"role":"assistant","content":"ok"},{"role":"user","content":"second"}]`)
	other := json.RawMessage(`[{"role":"system","content":"sys"},{"role":"user","content":"different"}]`)

	id1 := ConversationID(tools, turn1)
	id2 := ConversationID(tools, turn2)
	idOther := ConversationID(tools, other)

	assert.Len(t, id1, 64)
	assert.Equal(t, id1, id2)
	assert.NotEqual(t, id1, idOther)
	assert.Empty(t, ConversationID(tools, json.RawMessage(`not json`)))
}

func TestServer_AppendOnlyHintChatTemplateKwargsAndCacheHints(t *testing.T) {
	g, _ := newTestGuard(t)
	content := "Done."
	fb := &fakeBackend{
		pieces:     []string{"Done."},
		final:      Message{Content: &content},
		transcript: []int32{1, 2, 3},
		rawText:    "Done.",
	}
	srv, err := NewServer(ServerConfig{
		Backend:         fb,
		Guard:           g,
		Logger:          slog.New(slog.DiscardHandler),
		AppendOnly:      true,
		CanonicalPrompt: true,
	})
	require.NoError(t, err)

	rec := postChat(t, srv, `{"messages":[{"role":"system","content":"sys\nCurrent time: 2026-12-23T01:02:03Z"},{"role":"user","content":"one"}],"chat_template_kwargs":{"enable_thinking":false}}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Nil(t, fb.lastParams.Append)
	require.NotNil(t, fb.lastParams.EnableThinking)
	assert.False(t, *fb.lastParams.EnableThinking)

	var resp ChatCompletionResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Len(t, resp.ZTD.CacheHints, 1)
	assert.Contains(t, resp.ZTD.CacheHints[0], "volatile line(s)")

	// Turn 2 matching turn 1's assistant reply receives an AppendHint.
	rec = postChat(t, srv, `{"messages":[{"role":"system","content":"sys\nCurrent time: 2026-12-23T01:02:03Z"},{"role":"user","content":"one"},{"role":"assistant","content":"Done."},{"role":"user","content":"two"}]}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, fb.lastParams.Append)
	assert.Equal(t, []int32{1, 2, 3}, fb.lastParams.Append.Tokens)
	assert.Equal(t, "Done.", fb.lastParams.Append.Anchor)
	assert.Contains(t, string(fb.lastParams.Append.Messages), fb.lastParams.Append.Sentinel+"two")

	// Client editing the prior assistant reply falls back to a normal render.
	rec = postChat(t, srv, `{"messages":[{"role":"system","content":"sys\nCurrent time: 2026-12-23T01:02:03Z"},{"role":"user","content":"one"},{"role":"assistant","content":"Edited."},{"role":"user","content":"two"}]}`)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Nil(t, fb.lastParams.Append)

	// Per-request append_only=false disables append-only continuation.
	rec = postChat(t, srv, `{"append_only":false,"messages":[{"role":"system","content":"sys\nCurrent time: 2026-12-23T01:02:03Z"},{"role":"user","content":"one"},{"role":"assistant","content":"Done."},{"role":"user","content":"two"}]}`)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Nil(t, fb.lastParams.Append)

	// Per-request hoist_volatile=true moves volatile lines into the newest user message.
	rec = postChat(t, srv, `{"hoist_volatile":true,"messages":[{"role":"system","content":"sys\nCurrent time: 2026-12-23T01:02:03Z"},{"role":"user","content":"one"}]}`)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, string(fb.lastParams.Messages), `Context:\nCurrent time: 2026-12-23T01:02:03Z`)
}

type fakePrefetchBackend struct {
	fakeBackend
	mu             sync.Mutex
	promptTokens   []int32
	prefetchTier   string
	prefetchCalls  int
	prefetchedToks [][]int32
}

func (f *fakePrefetchBackend) PromptTokens(_ context.Context, _ GenParams) ([]int32, error) {
	return append([]int32(nil), f.promptTokens...), nil
}

func (f *fakePrefetchBackend) Prefetch(_ PrefixCache, tokens []int32) string {
	f.mu.Lock()
	f.prefetchCalls++
	f.prefetchedToks = append(f.prefetchedToks, append([]int32(nil), tokens...))
	tier := f.prefetchTier
	f.mu.Unlock()
	return tier
}

func TestServer_PrefetchAndCacheStatsTypedEndpoints(t *testing.T) {
	g, _ := newTestGuard(t)
	cache := openTestPromptCache(t, filepath.Join(testutil.TempDir(t), "cache"), g.Signer(), 1<<20, 1<<20, 4)

	// Cache stats returns enabled=false when PromptCache is nil.
	srvNoCache, err := NewServer(ServerConfig{
		Backend: &fakeBackend{},
		Guard:   g,
		Logger:  slog.New(slog.DiscardHandler),
	})
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	srvNoCache.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/cache/stats", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var statsOff CacheStatsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &statsOff))
	assert.False(t, statsOff.Enabled)
	assert.Nil(t, statsOff.Cache)

	// Non-prefetcher backend returns 501 on POST /v1/cache/prefetch.
	rec = httptest.NewRecorder()
	srvNoCache.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/cache/prefetch", strings.NewReader(`{"messages":[{"role":"user","content":"hi"}]}`)))
	assert.Equal(t, http.StatusNotImplemented, rec.Code)

	// Prefetcher backend + active cache reports typed stats and prefetch results.
	hello := "ok"
	pfb := &fakePrefetchBackend{
		fakeBackend: fakeBackend{
			pieces:     []string{"ok"},
			final:      Message{Content: &hello},
			transcript: []int32{10, 20, 30, 40},
			rawText:    "ok",
		},
		promptTokens: []int32{10, 20, 30, 40},
		prefetchTier: "vram",
	}
	srv, err := NewServer(ServerConfig{
		Backend:      pfb,
		Guard:        g,
		Logger:       slog.New(slog.DiscardHandler),
		PromptCache:  cache,
		AutoPrefetch: true,
	})
	require.NoError(t, err)

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/cache/prefetch", strings.NewReader(`{"messages":[{"role":"user","content":"hi"}]}`)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var pfResp PrefetchResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &pfResp))
	assert.Equal(t, "vram", pfResp.Tier)
	assert.Equal(t, 4, pfResp.PromptTokens)
	assert.GreaterOrEqual(t, pfResp.MS, 0.0)

	// Cache stats reflects stored entries.
	cache.Scope(pfb.ModelDigest(), pfb.KVConfig(), g.Policy().Digest()).Store(&CacheEntry{
		Tokens: testTokenSeq(8),
		State:  []byte("state-data"),
	})
	cache.Wait()

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/cache/stats", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var statsOn CacheStatsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &statsOn))
	assert.True(t, statsOn.Enabled)
	require.NotNil(t, statsOn.Cache)
	assert.Equal(t, 1, statsOn.Cache.Entries)
	assert.Equal(t, 1, statsOn.Cache.RAMItems)

	// Alternating conversations triggers AutoPrefetch, joined cleanly by FlushCache.
	require.Equal(t, http.StatusOK, postChat(t, srv, `{"messages":[{"role":"user","content":"conv-a"}]}`).Code)
	require.Equal(t, http.StatusOK, postChat(t, srv, `{"messages":[{"role":"user","content":"conv-b"}]}`).Code)
	require.Equal(t, http.StatusOK, postChat(t, srv, `{"messages":[{"role":"user","content":"conv-a"}]}`).Code)
	srv.FlushCache()

	pfb.mu.Lock()
	calls := pfb.prefetchCalls
	pfb.mu.Unlock()
	assert.GreaterOrEqual(t, calls, 2, "explicit prefetch plus auto-prefetch on conversation switch")
}

func mustMarshalJSONString(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	require.NoError(t, err)
	return string(b)
}
