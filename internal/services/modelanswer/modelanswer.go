// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package modelanswer reads a model's markdown answer into labeled field
// values (INV-TYPE-01). A model is never asked for JSON: each answer
// contract declares its fields, the prompt asks for them as "Label: value"
// lines, and the owner of the contract maps the parsed values onto its typed
// object. This is the only parser of model answers; callers never decode
// model text themselves.
//
// The grammar is deliberately small and deterministic:
//   - A field starts on a line whose first words are its label followed by a
//     colon ("Decision: approve"). Leading blockquote markers (">"), heading
//     marks ("## Reason"), one bullet marker, and bold or italic marks around
//     the label are accepted. A heading or bold label with no colon also starts
//     a field. Labels match case-insensitively, with "_" and "-" read as
//     spaces.
//   - A text field's value is the rest of its line plus the following
//     non-blank lines that start no other field. When the label line holds no
//     value, the value begins at the next non-blank line. A blank line ends it.
//   - A list field's value is the bullet ("-", "*", "+") or numbered ("1.",
//     "1)") items that follow its label line. Each item is one value; one
//     wrapping backtick pair is removed. "none" on the label line, or no items,
//     is the empty list. Any other inline value is malformed.
//   - Text outside every field, and code-fence lines, are ignored. A field
//     that appears twice, or a required field that is absent, fails the
//     answer: nothing is guessed.
//   - Inline reasoning is never the answer: only the text after the last
//     "</think>" or "<channel|>" is read, and a "<think>" or
//     "<|channel>thought" block that is never closed leaves no answer. Any
//     leaked turn boundary ("<turn|>" or "<|turn>") ends the answer so
//     simulated follow-up turns are not read as part of the current reply.
//
// A list item is one trimmed line, so an argument that holds a newline, or
// leading or trailing whitespace, cannot be written.
package modelanswer

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// Field is one labeled field of an answer contract.
type Field struct {
	// Label is the field's name as the prompt shows it, such as "Decision".
	Label string
	// Required fails an answer that does not carry the field.
	Required bool
	// List reads the field as a bullet list of values.
	List bool
}

// Contract is one markdown answer shape. Its fields are listed in the order
// the prompt asks for them: decision fields first, so an answer cut off at
// the loaded context window loses only the tail of its explanation.
type Contract struct {
	Name   string
	Fields []Field
}

// Answer is one parsed answer: the value of every field it carried.
type Answer struct {
	texts map[string]string
	lists map[string][]string
}

// Parse reads text as one answer under the contract.
func (c Contract) Parse(text string) (Answer, error) {
	text = afterReasoning(beforeTurnBoundary(text))
	if strings.TrimSpace(text) == "" {
		return Answer{}, fmt.Errorf("model answer %s: %w", c.Name, constants.ErrModelAnswerEmpty)
	}
	return c.parseLines(answerLines(text))
}

const (
	thinkOpen       = "<think>"
	thinkClose      = "</think>"
	gemmaThinkOpen  = "<|channel>thought"
	gemmaThinkClose = "<channel|>"
	gemmaTurnStart  = "<|turn>"
	gemmaTurnEnd    = "<turn|>"
)

// beforeTurnBoundary ends text at the first leaked chat-template turn marker
// so simulated follow-up turns never pollute a field value or inject duplicate
// fields.
func beforeTurnBoundary(text string) string {
	cut := -1
	for _, marker := range []string{gemmaTurnEnd, gemmaTurnStart} {
		if i := strings.Index(text, marker); i >= 0 && (cut < 0 || i < cut) {
			cut = i
		}
	}
	if cut >= 0 {
		return text[:cut]
	}
	return text
}

// afterReasoning returns the part of text after its inline reasoning: the
// text after the last "</think>" or "<channel|>", or nothing when a "<think>"
// or "<|channel>thought" is never closed. Drafts inside a reasoning block are
// never read as the answer.
func afterReasoning(text string) string {
	after := -1
	for _, closeTag := range []string{thinkClose, gemmaThinkClose} {
		if i := strings.LastIndex(text, closeTag); i >= 0 {
			if end := i + len(closeTag); end > after {
				after = end
			}
		}
	}
	if after >= 0 {
		text = text[after:]
	}
	if strings.Contains(text, thinkOpen) || strings.Contains(text, gemmaThinkOpen) {
		return ""
	}
	return text
}

// ParseLast reads the last answer block in text: the text from the last line
// that starts the contract's first field. It reads an answer a model wrote at
// the end of its thinking, after drafts of the same fields.
func (c Contract) ParseLast(text string) (Answer, error) {
	text = beforeTurnBoundary(text)
	if strings.TrimSpace(text) == "" {
		return Answer{}, fmt.Errorf("model answer %s: %w", c.Name, constants.ErrModelAnswerEmpty)
	}
	lines := answerLines(text)
	first := normalizeLabel(c.Fields[0].Label)
	for i := len(lines) - 1; i >= 0; i-- {
		if label, _, ok := c.fieldLine(lines[i]); ok && label == first {
			return c.parseLines(lines[i:])
		}
	}
	return Answer{}, fmt.Errorf("model answer %s: field %q: %w", c.Name, c.Fields[0].Label, constants.ErrModelAnswerFieldMissing)
}

func (c Contract) parseLines(lines []string) (Answer, error) {
	answer := Answer{texts: map[string]string{}, lists: map[string][]string{}}
	for i := 0; i < len(lines); {
		label, rest, ok := c.fieldLine(lines[i])
		if !ok {
			i++
			continue
		}
		field := c.field(label)
		if answer.Has(field.Label) {
			return Answer{}, fmt.Errorf("model answer %s: field %q: %w", c.Name, field.Label, constants.ErrModelAnswerFieldRepeated)
		}
		var err error
		if field.List {
			i, err = c.readList(lines, i+1, rest, field, &answer)
		} else {
			i = c.readText(lines, i+1, rest, field, &answer)
		}
		if err != nil {
			return Answer{}, err
		}
	}
	for _, field := range c.Fields {
		if field.Required && !answer.Has(field.Label) {
			return Answer{}, fmt.Errorf("model answer %s: field %q: %w", c.Name, field.Label, constants.ErrModelAnswerFieldMissing)
		}
	}
	return answer, nil
}

func (c Contract) readText(lines []string, i int, rest string, field Field, answer *Answer) int {
	var value []string
	if rest != "" {
		value = append(value, rest)
	} else {
		for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
			i++
		}
	}
	for ; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			break
		}
		if _, _, ok := c.fieldLine(lines[i]); ok {
			break
		}
		value = append(value, line)
	}
	answer.texts[normalizeLabel(field.Label)] = strings.Join(value, "\n")
	return i
}

func (c Contract) readList(lines []string, i int, rest string, field Field, answer *Answer) (int, error) {
	items := []string{}
	switch {
	case rest == "":
	case strings.EqualFold(unwrapKeyword(rest), "none"):
		answer.lists[normalizeLabel(field.Label)] = items
		return i, nil
	default:
		return i, fmt.Errorf("model answer %s: field %q has an inline value; list each value as a bullet item: %w", c.Name, field.Label, constants.ErrModelAnswerFieldMalformed)
	}
	for i < len(lines) {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			i++
			continue
		}
		item, ok := listItem(line)
		if !ok {
			break
		}
		item = unwrapBackticks(item)
		if item == "" {
			return i, fmt.Errorf("model answer %s: field %q has an empty item: %w", c.Name, field.Label, constants.ErrModelAnswerFieldMalformed)
		}
		items = append(items, item)
		i++
	}
	answer.lists[normalizeLabel(field.Label)] = items
	return i, nil
}

func (c Contract) field(label string) Field {
	for _, field := range c.Fields {
		if normalizeLabel(field.Label) == label {
			return field
		}
	}
	return Field{}
}

// fieldLine reports whether line starts one of the contract's fields, and
// returns the normalized label and the value on the rest of the line.
func (c Contract) fieldLine(line string) (label, rest string, ok bool) {
	s := strings.TrimSpace(line)
	for strings.HasPrefix(s, ">") {
		s = strings.TrimSpace(s[1:])
	}
	decorated := false
	if trimmed := strings.TrimLeft(s, "#"); len(trimmed) < len(s) && strings.HasPrefix(trimmed, " ") {
		s, decorated = strings.TrimSpace(trimmed), true
	}
	if item, isItem := bulletItem(s); isItem {
		s = item
	}
	if trimmed := strings.TrimLeft(s, "*_"); len(trimmed) < len(s) {
		s, decorated = trimmed, true
	}
	if colon := strings.IndexByte(s, ':'); colon > 0 {
		candidate := normalizeLabel(strings.TrimRight(s[:colon], "*_ "))
		if c.hasLabel(candidate) {
			value := strings.TrimSpace(strings.TrimLeft(s[colon+1:], "*_"))
			return candidate, value, true
		}
	}
	if decorated {
		candidate := normalizeLabel(strings.TrimRight(s, "*_: "))
		if c.hasLabel(candidate) {
			return candidate, "", true
		}
	}
	return "", "", false
}

func (c Contract) hasLabel(label string) bool {
	for _, field := range c.Fields {
		if normalizeLabel(field.Label) == label {
			return true
		}
	}
	return false
}

// Has reports whether the answer carried the field.
func (a Answer) Has(label string) bool {
	key := normalizeLabel(label)
	if _, ok := a.texts[key]; ok {
		return true
	}
	_, ok := a.lists[key]
	return ok
}

// Text returns a text field's value, trimmed.
func (a Answer) Text(label string) (string, bool) {
	value, ok := a.texts[normalizeLabel(label)]
	return value, ok
}

// Keyword returns a text field's value as one lowercase keyword: emphasis,
// backticks, quotes, and a trailing period around it are removed.
func (a Answer) Keyword(label string) (string, bool) {
	value, ok := a.Text(label)
	if !ok {
		return "", false
	}
	return strings.ToLower(unwrapKeyword(value)), true
}

// Code returns a text field's literal value with one wrapping backtick pair
// removed, as list items are read, so "df" and "`df`" are the same value.
func (a Answer) Code(label string) (string, bool) {
	value, ok := a.Text(label)
	if !ok {
		return "", false
	}
	return unwrapBackticks(value), true
}

// List returns a list field's items.
func (a Answer) List(label string) ([]string, bool) {
	items, ok := a.lists[normalizeLabel(label)]
	return items, ok
}

// Truncated returns ErrModelAnswerTruncated when finishReason says the
// generation stopped before the model finished its answer: at the loaded
// context window, or by the Inference Operator's repetition stop. An answer
// whose every value is binding, such as an argument list, is invalid when
// truncated, because a cut-off list still reads as a shorter valid one.
func Truncated(finishReason string) error {
	switch finishReason {
	case constants.InferenceFinishReasonLength, constants.InferenceFinishReasonRepetition:
		return fmt.Errorf("model answer: finish reason %q: %w", finishReason, constants.ErrModelAnswerTruncated)
	}
	return nil
}

// answerLines splits text into lines without code-fence lines.
func answerLines(text string) []string {
	raw := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	lines := make([]string, 0, len(raw))
	for _, line := range raw {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

// listItem returns the value of a bullet or numbered list item line.
func listItem(line string) (string, bool) {
	if item, ok := bulletItem(line); ok {
		return item, true
	}
	digits := strings.IndexFunc(line, func(r rune) bool { return !unicode.IsDigit(r) })
	if digits <= 0 || (line[digits] != '.' && line[digits] != ')') {
		return "", false
	}
	after := line[digits+1:]
	if after != "" && after[0] != ' ' && after[0] != '\t' {
		return "", false
	}
	return strings.TrimSpace(after), true
}

// bulletItem returns the value of a "-", "*" or "+" bullet line: the marker
// followed by whitespace, or the marker alone.
func bulletItem(line string) (string, bool) {
	if line == "" || !strings.ContainsRune("-*+", rune(line[0])) {
		return "", false
	}
	if len(line) == 1 {
		return "", true
	}
	if line[1] != ' ' && line[1] != '\t' {
		return "", false
	}
	return strings.TrimSpace(line[2:]), true
}

func unwrapBackticks(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 && value[0] == '`' && value[len(value)-1] == '`' && !strings.Contains(value[1:len(value)-1], "`") {
		return strings.TrimSpace(value[1 : len(value)-1])
	}
	return value
}

// unwrapKeyword removes the decoration a model puts around a one-word value.
func unwrapKeyword(value string) string {
	for {
		trimmed := strings.TrimSpace(value)
		trimmed = strings.TrimSuffix(trimmed, ".")
		trimmed = strings.Trim(trimmed, "*_`\"'")
		trimmed = strings.TrimSpace(strings.TrimSuffix(trimmed, "."))
		if trimmed == value {
			return value
		}
		value = trimmed
	}
}

func normalizeLabel(label string) string {
	label = strings.Map(func(r rune) rune {
		if r == '_' || r == '-' {
			return ' '
		}
		return unicode.ToLower(r)
	}, label)
	return strings.Join(strings.Fields(label), " ")
}
