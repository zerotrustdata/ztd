// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A tool-call grammar as llama.cpp's schema compiler emits it (abridged).
const sampleGrammar = `json-object ::= "{" space ("}" | json-string space ":" space json-value (space "," space json-string space ":" space json-value)* space "}")
json-array ::= "[" space ("]" | json-value (space "," space json-value)* space "]")
space ::= | " " | "\n"{1,2} [ \t]{0,20}
tool-0 ::= "{" space "\"name\"" space ":" space ("\"" "read_file" "\"") space "," space "\"arguments\"" space ":" space tool-0-schema space "}"
tool-0-schema ::= "{" space tool-0-schema-path-kv space "}"
tool-2-schema ::= "{" space tool-2-schema-body-kv "," space tool-2-schema-to-kv space "}"
tool-call ::= "<tool_call>\n" space (tool-0) space "</tool_call>"`

func TestCanonicalizeGrammar(t *testing.T) {
	out := CanonicalizeGrammar(sampleGrammar)
	lines := strings.Split(out, "\n")
	byRule := map[string]string{}
	for _, l := range lines {
		if i := strings.Index(l, " ::= "); i > 0 {
			byRule[l[:i]] = l[i+5:]
		}
	}
	wantRules := map[string]string{
		"tool-0":        `"{" "\"name\"" ":" " " ("\"" "read_file" "\"") "," " " "\"arguments\"" ":" " " tool-0-schema "}"`,
		"tool-0-schema": `"{" tool-0-schema-path-kv "}"`,
		"tool-2-schema": `"{" tool-2-schema-body-kv "," " " tool-2-schema-to-kv "}"`,
		"json-object":   `"{" ("}" | json-string ":" " " json-value ("," " " json-string ":" " " json-value)* "}")`,
		"json-array":    `"[" ("]" | json-value ("," " " json-value)* "]")`,
		// The space rule and the wrapper keep their freedom; they are never widened.
		"space":     `| " " | "\n"{1,2} [ \t]{0,20}`,
		"tool-call": `"<tool_call>\n" space (tool-0) space "</tool_call>"`,
	}
	for name, want := range wantRules {
		assert.Equal(t, want, byRule[name], name)
	}
	assert.Equal(t, out, CanonicalizeGrammar(out), "idempotent")
}

// Every rewrite substitutes "space" with "" or " ", both alternatives of the
// space rule, so the result can only narrow the grammar: deleting every
// "space" from the input and every " " literal from the output must leave
// the same element sequence.
func TestCanonicalRewritesOnlyNarrow(t *testing.T) {
	in := strings.Split(sampleGrammar, "\n")
	out := strings.Split(CanonicalizeGrammar(sampleGrammar), "\n")
	for i := range in {
		_, ib, _ := strings.Cut(in[i], " ::= ")
		_, ob, _ := strings.Cut(out[i], " ::= ")
		if strings.HasPrefix(in[i], "space ::=") {
			continue
		}
		assert.True(t, narrows(gbnfElements(ib), gbnfElements(ob)), "%s\n=> %s", in[i], out[i])
	}
}

// gbnfElements splits a rule body into quoted literals, brackets and names.
func gbnfElements(body string) []string {
	var out []string
	for i := 0; i < len(body); {
		switch c := body[i]; {
		case c == ' ':
			i++
		case c == '"':
			j := i + 1
			for j < len(body) && body[j] != '"' {
				if body[j] == '\\' {
					j++
				}
				j++
			}
			out = append(out, body[i:j+1])
			i = j + 1
		case strings.ContainsRune("()|*+?", rune(c)):
			out = append(out, string(c))
			i++
		default:
			j := i
			for j < len(body) && !strings.ContainsRune(` "()|*+?`, rune(body[j])) {
				j++
			}
			out = append(out, body[i:j])
			i = j
		}
	}
	return out
}

// narrows reports whether out is in with each "space" kept, dropped, or
// replaced by a single-space literal, and nothing else changed.
func narrows(in, out []string) bool {
	j := 0
	for _, e := range in {
		if e == "space" {
			if j < len(out) && (out[j] == "space" || out[j] == `" "`) {
				j++
			}
			continue
		}
		if j >= len(out) || out[j] != e {
			return false
		}
		j++
	}
	return j == len(out)
}

func TestSingleToolCall(t *testing.T) {
	g := "root ::= tool-calls\ntool-calls ::= (tool-call space)+\n"
	assert.Equal(t, "root ::= tool-calls\ntool-calls ::= tool-call space\n", SingleToolCall(g))
	assert.Equal(t, "root ::= x\n", SingleToolCall("root ::= x\n"))
}

const sampleGemma4Grammar = `space ::= [ \t\n\r]*
gemma4-string ::= "<|\"|>" [^<]* "<|\"|>"
gemma4-dict-key ::= ("path" | "limit") ":"
gemma4-dict-kv ::= gemma4-dict-key space gemma4-value
gemma4-dict ::= "{" space ("}" | gemma4-dict-kv ("," space gemma4-dict-kv)* space "}")
gemma4-array ::= "[" space ("]" | gemma4-value ("," space gemma4-value)* space "]")
tool-0-args ::= "{" space "path" ":" space gemma4-string "," space "limit" ":" space gemma4-number space "}"`

func TestCanonicalizeGrammar_Gemma4ZeroSpace(t *testing.T) {
	out := CanonicalizeGrammar(sampleGemma4Grammar)
	lines := strings.Split(out, "\n")
	byRule := map[string]string{}
	for _, l := range lines {
		if i := strings.Index(l, " ::= "); i > 0 {
			byRule[l[:i]] = l[i+5:]
		}
	}
	wantRules := map[string]string{
		"space":          `[ \t\n\r]*`,
		"gemma4-dict-kv": `gemma4-dict-key gemma4-value`,
		"gemma4-dict":    `"{" ("}" | gemma4-dict-kv ("," gemma4-dict-kv)* "}")`,
		"gemma4-array":   `"[" ("]" | gemma4-value ("," gemma4-value)* "]")`,
		"tool-0-args":    `"{" "path" ":" gemma4-string "," "limit" ":" gemma4-number "}"`,
	}
	for name, want := range wantRules {
		assert.Equal(t, want, byRule[name], name)
	}
	assert.Equal(t, out, CanonicalizeGrammar(out), "idempotent")

	inLines := strings.Split(sampleGemma4Grammar, "\n")
	for i := range inLines {
		if strings.HasPrefix(inLines[i], "space ::=") {
			continue
		}
		_, ib, _ := strings.Cut(inLines[i], " ::= ")
		_, ob, _ := strings.Cut(lines[i], " ::= ")
		assert.True(t, narrows(gbnfElements(ib), gbnfElements(ob)), "%s\n=> %s", inLines[i], lines[i])
	}
}
