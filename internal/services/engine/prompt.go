// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Prompt shaping for KV-cache reuse. A cached prefix is reused only while
// every byte before the newest turn renders identically from one request to
// the next, so the engine normalizes what clients tend to vary: the order
// of tools, the key order and spacing of JSON tool results and arguments,
// and (opt-in) volatile values such as timestamps in the system prompt.

const (
	// maxVolatileLineBytes bounds volatile-line detection so a multi-sentence
	// instruction paragraph mentioning a date or keyword is never ripped out
	// of the system prompt and hoisted into a user message.
	maxVolatileLineBytes = 256
	// maxHintLineBytes bounds volatile line previews reported in ztd.cache_hints.
	maxHintLineBytes = 120
)

// canonicalJSON re-encodes a JSON object or array with sorted keys, no
// insignificant whitespace, exact number tokens, and no HTML escaping. It
// reports false for scalars, plain text, malformed JSON, or trailing tokens.
func canonicalJSON(s string) (string, bool) {
	t := strings.TrimSpace(s)
	if t == "" || (t[0] != '{' && t[0] != '[') {
		return s, false
	}
	dec := json.NewDecoder(strings.NewReader(t))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return s, false
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return s, false
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return s, false
	}
	return strings.TrimSuffix(buf.String(), "\n"), true
}

// sortTools orders tools by function name so a client that builds its tool
// list from a map renders the same tools segment every time.
func sortTools(tools []OpenAITool) {
	sort.SliceStable(tools, func(i, j int) bool { return tools[i].Function.Name < tools[j].Function.Name })
}

// rawMessages preserves opaque OpenAI chat message JSON objects across prompt
// shaping so fields not modeled by ztd's policy guard (such as multimodal
// content parts, reasoning_content, or provider-specific keys) pass through
// lossless to llama.cpp's chat template boundary (INV-TYPE JSON-preservation
// boundary).
type rawMessages []map[string]any

func parseRawMessages(b json.RawMessage) (rawMessages, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var msgs rawMessages
	if err := dec.Decode(&msgs); err != nil {
		return nil, err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, io.ErrUnexpectedEOF
	}
	return msgs, nil
}

func (m rawMessages) marshal() (json.RawMessage, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(m); err != nil {
		return nil, err
	}
	return json.RawMessage(bytes.TrimSuffix(buf.Bytes(), []byte("\n"))), nil
}

func (m rawMessages) clone() rawMessages {
	out := make(rawMessages, len(m))
	for i, msg := range m {
		c := make(map[string]any, len(msg))
		for k, v := range msg {
			c[k] = v
		}
		out[i] = c
	}
	return out
}

func messageRole(msg map[string]any) string {
	r, _ := msg["role"].(string)
	return r
}

// canonicalize rewrites JSON tool results and tool-call arguments in canonical
// form. User text is never modified. It returns how many values changed.
func (m rawMessages) canonicalize() int {
	n := 0
	for _, msg := range m {
		if messageRole(msg) == "tool" {
			if s, ok := msg["content"].(string); ok {
				if c, ok := canonicalJSON(s); ok && c != s {
					msg["content"] = c
					n++
				}
			}
		}
		calls, _ := msg["tool_calls"].([]any)
		for _, tc := range calls {
			call, _ := tc.(map[string]any)
			fn, _ := call["function"].(map[string]any)
			if fn == nil {
				continue
			}
			if s, ok := fn["arguments"].(string); ok {
				if c, ok := canonicalJSON(s); ok && c != s {
					fn["arguments"] = c
					n++
				}
			}
		}
	}
	return n
}

// volatileLine matches short system-prompt lines carrying per-request dynamic
// values that bust KV-cache prefixes: ISO dates/timestamps, UUIDs, 10- or
// 13-digit Unix epochs, clock times with meridiem/zone, or key-value headers
// for current date/time and request/session/trace IDs. Instructional prose
// that merely mentions words like "timestamp" without a value delimiter is
// deliberately not matched.
var volatileLine = regexp.MustCompile(`(?i)(\b\d{4}-\d{2}-\d{2}([T ]\d{2}:\d{2}(:\d{2})?)?\b` +
	`|\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b` +
	`|\b1[6-9]\d{8}(\d{3})?\b` +
	`|\b\d{1,2}:\d{2}(:\d{2})?\s?(am|pm|utc|gmt|z)\b` +
	`|^\s*(current (date|time)|today is\b|timestamp|request[ _-]?id|session[ _-]?id|trace[ _-]?id)\s*([:=]|\s+\S))`)

func isVolatileSystemLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || len(trimmed) > maxVolatileLineBytes {
		return false
	}
	return volatileLine.MatchString(trimmed)
}

// volatileSystemLines returns leading system-prompt lines that look volatile.
func (m rawMessages) volatileSystemLines() []string {
	var out []string
	for _, msg := range m {
		if r := messageRole(msg); r != "system" && r != "developer" {
			break
		}
		s, _ := msg["content"].(string)
		for _, line := range strings.Split(s, "\n") {
			if isVolatileSystemLine(line) {
				out = append(out, strings.TrimSpace(line))
			}
		}
	}
	return out
}

// stripVolatile removes volatile system-prompt lines for keys that must stay
// invariant across turns when hoisting is enabled.
func (m rawMessages) stripVolatile() {
	for _, msg := range m {
		if r := messageRole(msg); r != "system" && r != "developer" {
			break
		}
		s, ok := msg["content"].(string)
		if !ok {
			continue
		}
		var keep []string
		for _, line := range strings.Split(s, "\n") {
			if !isVolatileSystemLine(line) {
				keep = append(keep, line)
			}
		}
		msg["content"] = strings.Join(keep, "\n")
	}
}

// hoistVolatile moves volatile system-prompt lines into the newest user
// message so the system prompt and everything cached after it stays invariant
// across requests. With append-only history, earlier user turns keep the
// values they were sent with. Returns the lines moved.
func (m rawMessages) hoistVolatile() []string {
	last := -1
	for i := len(m) - 1; i >= 0; i-- {
		if messageRole(m[i]) == "user" {
			if _, ok := m[i]["content"].(string); ok {
				last = i
			}
			break
		}
	}
	if last < 0 {
		return nil
	}
	var moved []string
	for _, msg := range m {
		if r := messageRole(msg); r != "system" && r != "developer" {
			break
		}
		s, ok := msg["content"].(string)
		if !ok {
			continue
		}
		var keep []string
		for _, line := range strings.Split(s, "\n") {
			if isVolatileSystemLine(line) {
				moved = append(moved, strings.TrimSpace(line))
				continue
			}
			keep = append(keep, line)
		}
		msg["content"] = strings.Join(keep, "\n")
	}
	if len(moved) > 0 {
		m[last]["content"] = "Context:\n" + strings.Join(moved, "\n") + "\n\n" + m[last]["content"].(string)
	}
	return moved
}

// normMessage produces the canonical rendering-relevant digest input for one
// message so a client's echoed history matches the engine's recorded
// transcript: tool-call IDs, client-dropped reasoning_content, and
// null-vs-empty content are normalized, and JSON tool arguments/results
// compare in canonical form.
func normMessage(msg map[string]any) string {
	var b strings.Builder
	b.WriteString(messageRole(msg))
	b.WriteByte(0)
	switch c := msg["content"].(type) {
	case nil:
	case string:
		if messageRole(msg) == "tool" {
			if cj, ok := canonicalJSON(c); ok {
				c = cj
			}
		}
		b.WriteString(c)
	default:
		j, _ := json.Marshal(c)
		b.Write(j)
	}
	b.WriteByte(0)
	calls, _ := msg["tool_calls"].([]any)
	for _, tc := range calls {
		call, _ := tc.(map[string]any)
		fn, _ := call["function"].(map[string]any)
		name, _ := fn["name"].(string)
		args, _ := fn["arguments"].(string)
		if c, ok := canonicalJSON(args); ok {
			args = c
		}
		b.WriteString(name)
		b.WriteByte(1)
		b.WriteString(args)
		b.WriteByte(2)
	}
	b.WriteByte(0)
	if id, ok := msg["tool_call_id"].(string); ok {
		b.WriteString(id)
	}
	return b.String()
}

// replyMessage converts a completed assistant Message into the raw shape a
// client echoes back on the next turn.
func replyMessage(m Message) map[string]any {
	out := map[string]any{"role": "assistant"}
	if m.Content != nil {
		out["content"] = *m.Content
	}
	if len(m.ToolCalls) > 0 {
		calls := make([]any, len(m.ToolCalls))
		for i, tc := range m.ToolCalls {
			calls[i] = map[string]any{
				"function": map[string]any{
					"name":      tc.Function.Name,
					"arguments": tc.Function.Arguments,
				},
			}
		}
		out["tool_calls"] = calls
	}
	return out
}

// historyKey identifies a conversation prefix: the model scope, rendered
// tools, and message sequence.
func historyKey(scope string, tools json.RawMessage, msgs []map[string]any) string {
	h := sha256.New()
	h.Write([]byte(scope))
	h.Write([]byte{0})
	h.Write(tools)
	for _, msg := range msgs {
		h.Write([]byte{0xff})
		h.Write([]byte(normMessage(msg)))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// conversationKey identifies a conversation across turns from its tools,
// leading system/developer prompts, and first user message.
func conversationKey(tools json.RawMessage, msgs rawMessages) string {
	h := sha256.New()
	h.Write(tools)
	for _, msg := range msgs {
		r := messageRole(msg)
		if r == "system" || r == "developer" || r == "user" {
			h.Write([]byte{0xff})
			h.Write([]byte(normMessage(msg)))
		}
		if r == "user" {
			break
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ConversationID computes a stable conversation affinity key from OpenAI
// tools and messages JSON so backends (such as EngineBackend) can keep
// concurrent conversations resident in distinct KV slots. Returns "" if
// messagesJSON cannot be decoded.
func ConversationID(toolsJSON, messagesJSON json.RawMessage) string {
	raw, err := parseRawMessages(messagesJSON)
	if err != nil || len(raw) == 0 {
		return ""
	}
	return conversationKey(toolsJSON, raw)
}

// withSentinel returns a copy of msgs with sentinel prepended to message i's
// text, or false when that message has no markable text or starts with
// whitespace a chat template might trim.
func withSentinel(msgs rawMessages, i int, sentinel string) (rawMessages, bool) {
	out := msgs.clone()
	switch c := out[i]["content"].(type) {
	case string:
		if c != strings.TrimLeft(c, " \t\r\n") {
			return nil, false // a template that trims would drop the boundary
		}
		out[i]["content"] = sentinel + c
		return out, true
	case []any:
		parts := make([]any, len(c))
		copy(parts, c)
		for k, p := range parts {
			part, _ := p.(map[string]any)
			if t, _ := part["type"].(string); t == "text" {
				txt, _ := part["text"].(string)
				if txt != strings.TrimLeft(txt, " \t\r\n") {
					return nil, false
				}
				np := make(map[string]any, len(part))
				for kk, vv := range part {
					np[kk] = vv
				}
				np["text"] = sentinel + txt
				parts[k] = np
				out[i]["content"] = parts
				return out, true
			}
		}
	}
	return nil, false
}

// transcript is the exact token sequence one conversation ended a request
// with, so the next turn can continue from it.
type transcript struct {
	tokens []int32
	anchor string // tail of the reply's generated text
	conv   string
}

// transcriptStore keeps recent transcripts by history key (LRU-bounded), the
// latest transcript per conversation (bounded to max), and bounded
// conversation-switch counts for auto-prefetching the likely next conversation.
type transcriptStore struct {
	mu        sync.Mutex
	max       int
	byKey     map[string]*transcript
	keyOrder  []string
	conv      map[string][]int32
	convOrder []string
	last      string
	next      map[string]map[string]int
}

func newTranscriptStore(maxEntries int) *transcriptStore {
	if maxEntries <= 0 {
		maxEntries = 1
	}
	return &transcriptStore{
		max:   maxEntries,
		byKey: make(map[string]*transcript),
		conv:  make(map[string][]int32),
		next:  make(map[string]map[string]int),
	}
}

func (t *transcriptStore) put(key string, tr *transcript) {
	if tr == nil {
		return
	}
	stored := &transcript{
		tokens: append([]int32(nil), tr.tokens...),
		anchor: tr.anchor,
		conv:   tr.conv,
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	if _, exists := t.byKey[key]; exists {
		t.keyOrder = removeString(t.keyOrder, key)
	}
	t.byKey[key] = stored
	t.keyOrder = append(t.keyOrder, key)
	for len(t.keyOrder) > t.max {
		old := t.keyOrder[0]
		t.keyOrder = t.keyOrder[1:]
		delete(t.byKey, old)
	}

	if stored.conv != "" {
		if _, exists := t.conv[stored.conv]; exists {
			t.convOrder = removeString(t.convOrder, stored.conv)
		}
		t.conv[stored.conv] = stored.tokens
		t.convOrder = append(t.convOrder, stored.conv)
		for len(t.convOrder) > t.max {
			evicted := t.convOrder[0]
			t.convOrder = t.convOrder[1:]
			delete(t.conv, evicted)
			delete(t.next, evicted)
			for _, edges := range t.next {
				delete(edges, evicted)
			}
			if t.last == evicted {
				t.last = ""
			}
		}
	}
}

func (t *transcriptStore) get(key string) (*transcript, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	tr, ok := t.byKey[key]
	if !ok {
		return nil, false
	}
	return &transcript{
		tokens: append([]int32(nil), tr.tokens...),
		anchor: tr.anchor,
		conv:   tr.conv,
	}, true
}

// switched records that conv ran after the previous request's conversation
// and returns the conversation most often seen after conv along with its
// latest transcript.
func (t *transcriptStore) switched(conv string) (string, []int32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.last != "" && t.last != conv && conv != "" {
		if t.next[t.last] == nil {
			t.next[t.last] = make(map[string]int)
		}
		t.next[t.last][conv]++
	}
	t.last = conv
	best, n := "", 0
	for c, k := range t.next[conv] {
		if _, alive := t.conv[c]; !alive {
			continue
		}
		if k > n || (k == n && c < best) {
			best, n = c, k
		}
	}
	if best == "" {
		return "", nil
	}
	return best, append([]int32(nil), t.conv[best]...)
}

func removeString(xs []string, target string) []string {
	for i, s := range xs {
		if s == target {
			return append(xs[:i], xs[i+1:]...)
		}
	}
	return xs
}

func clipHint(s string) string {
	if len(s) <= maxHintLineBytes {
		return s
	}
	return s[:maxHintLineBytes] + "..."
}
