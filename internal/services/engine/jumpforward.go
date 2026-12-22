// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"regexp"
	"strings"
)

// Jump-forward decoding appends text the policy grammar forces without
// sampling it: wherever every live parse admits exactly one next character,
// that character is decided, so the engine tokenizes the whole forced run and
// decodes it in one batch. The backend walks its own grammar state; this file
// shapes the grammar so that most of a tool call is forced.
//
// llama.cpp's schema-to-grammar output allows optional whitespace ("space")
// around every JSON delimiter, which makes almost no position forced. The
// canonical form below pins whitespace to the layout chat templates render
// tool calls in ({"name": "x", "arguments": {"k": "v"}}): nothing inside
// braces and brackets, one space after ':' and ','. Every rewrite replaces
// "space" with one of its own alternatives ("" or " "), so the canonical
// grammar admits a subset of what the original admits and stays inside policy.

// canonicalRewrites are applied in order to every rule except the space rule
// for JSON-formatted tool-call grammars. "space" must stand alone (after a
// blank, "(" or "|"), never inside a rule name such as "x-space".
var canonicalRewrites = []struct {
	re *regexp.Regexp
	to string
}{
	{regexp.MustCompile(`(^|[ (|])space ":" space( |$)`), `$1":" " "$2`},
	{regexp.MustCompile(`(^|[ (|])space "," space( |$)`), `$1"," " "$2`},
	{regexp.MustCompile(`"," space( |$)`), `"," " "$1`},
	{regexp.MustCompile(`"\{" space( |$)`), `"{"$1`},
	{regexp.MustCompile(`(^|[ (|])space "\}"`), `$1"}"`},
	{regexp.MustCompile(`"\[" space( |$)`), `"["$1`},
	{regexp.MustCompile(`(^|[ (|])space "\]"`), `$1"]"`},
}

// gemma4CanonicalRewrites pin whitespace inside Gemma 4's native tool-call
// syntax (<|tool_call>call:fn{a:<|"|>x<|"|>,b:1}<tool_call|>) to zero spaces,
// matching Gemma 4's training distribution while still strictly narrowing each
// optional "space" to its empty alternative.
var gemma4CanonicalRewrites = []struct {
	re *regexp.Regexp
	to string
}{
	{regexp.MustCompile(`":" space( |$)`), `":"$1`},
	{regexp.MustCompile(`gemma4-dict-key space( |$)`), `gemma4-dict-key$1`},
	{regexp.MustCompile(`"," space( |$)`), `","$1`},
	{regexp.MustCompile(`"\{" space( |$)`), `"{"$1`},
	{regexp.MustCompile(`(^|[ (|])space "\}"`), `$1"}"`},
	{regexp.MustCompile(`"\[" space( |$)`), `"["$1`},
	{regexp.MustCompile(`(^|[ (|])space "\]"`), `$1"]"`},
}

func isGemma4Grammar(grammar string) bool {
	return strings.Contains(grammar, "gemma4-dict ::=") || strings.Contains(grammar, "gemma4-string ::=")
}

// CanonicalizeGrammar rewrites a llama.cpp tool-call grammar to its canonical
// whitespace layout (standard JSON spacing, or zero-space for Gemma 4 native
// dicts). Rules it does not recognise are left as they are, so the result is
// never wider than the input.
func CanonicalizeGrammar(grammar string) string {
	rewrites := canonicalRewrites
	if isGemma4Grammar(grammar) {
		rewrites = gemma4CanonicalRewrites
	}
	lines := strings.Split(grammar, "\n")
	for i, line := range lines {
		name, body, ok := strings.Cut(line, " ::= ")
		if !ok || name == "space" {
			continue
		}
		for _, r := range rewrites {
			body = r.re.ReplaceAllString(body, r.to)
		}
		lines[i] = name + " ::= " + body
	}
	return strings.Join(lines, "\n")
}

// SingleToolCall narrows a tool-call grammar that admits one or more calls
// ("(tool-call space)+") to exactly one, which is what
// parallel_tool_calls=false asks for. The template's grammar admits several
// calls either way; without this the model may keep emitting calls until
// max_tokens. Grammars of other shapes are returned unchanged.
func SingleToolCall(grammar string) string {
	return strings.Replace(grammar, "tool-calls ::= (tool-call space)+", "tool-calls ::= tool-call space", 1)
}
