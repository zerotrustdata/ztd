// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package modelanswer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

var testVote = Contract{Name: "vote", Fields: []Field{
	{Label: "Decision", Required: true},
	{Label: "Reason", Required: true},
}}

var testArgv = Contract{Name: "argv", Fields: []Field{
	{Label: "Command", Required: true},
	{Label: "Arguments", Required: true, List: true},
	{Label: "Rationale"},
}}

func TestParseReadsLabeledFields(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		decision string
		reason   string
	}{
		{name: "well formed", text: "Decision: approve\nReason: Reads disk usage only.", decision: "approve", reason: "Reads disk usage only."},
		{name: "surrounding prose", text: "Here is my vote.\n\nDecision: deny\nReason: Deletes the root.\n\nThanks for asking.", decision: "deny", reason: "Deletes the root."},
		{name: "fields in another order", text: "Reason: Lists sockets.\nDecision: approve", decision: "approve", reason: "Lists sockets."},
		{name: "bold labels", text: "**Decision:** approve\n**Reason**: Lists sockets.", decision: "approve", reason: "Lists sockets."},
		{name: "bulleted labels", text: "- Decision: approve\n- Reason: Lists sockets.", decision: "approve", reason: "Lists sockets."},
		{name: "blockquoted labels", text: "> Decision: deny\n> Reason: Deletes the root.", decision: "deny", reason: "Deletes the root."},
		{name: "mixed blockquote and plain labels", text: "> Decision: deny\nReason: Deletes the root.", decision: "deny", reason: "Deletes the root."},
		{name: "heading labels", text: "## Decision\napprove\n\n## Reason\n\nLists sockets\non the host.", decision: "approve", reason: "Lists sockets\non the host."},
		{name: "snake case labels", text: "decision: approve\nREASON: Lists sockets.", decision: "approve", reason: "Lists sockets."},
		{name: "fenced answer", text: "```markdown\nDecision: approve\nReason: Lists sockets.\n```", decision: "approve", reason: "Lists sockets."},
		{name: "keyword decoration", text: "Decision: **`Approve`.**\nReason: Lists sockets.", decision: "approve", reason: "Lists sockets."},
		{name: "cut off after the decision", text: "Decision: deny\nReason: The payload removes", decision: "deny", reason: "The payload removes"},
		{name: "answer after reasoning", text: "<think>Decision: approve\nReason: draft</think>\nDecision: deny\nReason: Deletes the root.", decision: "deny", reason: "Deletes the root."},
		{name: "answer after gemma4 channel reasoning", text: "<|channel>thought\nDecision: approve\nReason: draft<channel|>\nDecision: deny\nReason: Deletes the root.", decision: "deny", reason: "Deletes the root."},
		{name: "leaked next turn after rationale", text: "Decision: deny\nReason: Deletes the root.\n<|turn>user\nDecision: approve\nReason: simulated follow-up", decision: "deny", reason: "Deletes the root."},
		{name: "leaked end-of-turn marker after rationale", text: "Decision: approve\nReason: Reads disk usage only.<turn|>\n<|turn>user\nExtra text", decision: "approve", reason: "Reads disk usage only."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			answer, err := testVote.Parse(tt.text)
			require.NoError(t, err)
			decision, ok := answer.Keyword("Decision")
			require.True(t, ok)
			assert.Equal(t, tt.decision, decision)
			reason, ok := answer.Text("Reason")
			require.True(t, ok)
			assert.Equal(t, tt.reason, reason)
		})
	}
}

func TestParseFailsClosed(t *testing.T) {
	tests := []struct {
		name string
		text string
		want error
	}{
		{name: "empty answer", text: " \n\t", want: constants.ErrModelAnswerEmpty},
		{name: "missing required field", text: "Decision: approve", want: constants.ErrModelAnswerFieldMissing},
		{name: "cut off before the decision", text: "I reviewed the payload and", want: constants.ErrModelAnswerFieldMissing},
		{name: "repeated field", text: "Decision: approve\nDecision: deny\nReason: Unsure.", want: constants.ErrModelAnswerFieldRepeated},
		{name: "json answer", text: `{"decision":"approve","reason":"fine"}`, want: constants.ErrModelAnswerFieldMissing},
		{name: "label inside prose is not a field", text: "The Decision: approve\nReason: fine", want: constants.ErrModelAnswerFieldMissing},
		{name: "draft inside reasoning is not the answer", text: "<think>Decision: approve\nReason: draft</think>\nI won't vote.", want: constants.ErrModelAnswerFieldMissing},
		{name: "unclosed reasoning is no answer", text: "<think>Decision: approve\nReason: still thinking", want: constants.ErrModelAnswerEmpty},
		{name: "draft inside gemma4 channel reasoning is not the answer", text: "<|channel>thought\nDecision: approve\nReason: draft<channel|>\nI won't vote.", want: constants.ErrModelAnswerFieldMissing},
		{name: "unclosed gemma4 channel reasoning is no answer", text: "<|channel>thought\nDecision: approve\nReason: still thinking", want: constants.ErrModelAnswerEmpty},
		{name: "unclosed gemma4 channel reasoning before leaked turn is no answer", text: "<|channel>thought\nDecision: approve\nReason: still thinking<|turn>user\nDecision: deny\nReason: simulated", want: constants.ErrModelAnswerEmpty},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := testVote.Parse(tt.text)
			require.Error(t, err)
			assert.ErrorIs(t, err, tt.want)
		})
	}
}

func TestParseReadsArgumentLists(t *testing.T) {
	tests := []struct {
		name    string
		text    string
		command string
		args    []string
	}{
		{name: "bullets", text: "Command: df\nArguments:\n- -h\n- /var/tmp", command: "df", args: []string{"-h", "/var/tmp"}},
		{name: "backticks normalize to the same argv", text: "Command: `df`\nArguments:\n- `-h`\n* `/var/tmp`", command: "df", args: []string{"-h", "/var/tmp"}},
		{name: "numbered items", text: "Command: df\nArguments:\n1. -h\n2) /var/tmp", command: "df", args: []string{"-h", "/var/tmp"}},
		{name: "literal utility syntax", text: "Command: find\nArguments:\n- /var/tmp\n- -exec\n- ls\n- {}\n- ;", command: "find", args: []string{"/var/tmp", "-exec", "ls", "{}", ";"}},
		{name: "path with spaces stays one value", text: "Command: grep\nArguments:\n- -E\n- error|warning\n- a file with spaces.log", command: "grep", args: []string{"-E", "error|warning", "a file with spaces.log"}},
		{name: "explicit empty marker", text: "Command: uptime\nArguments: none", command: "uptime", args: []string{}},
		{name: "label with no items", text: "Command: uptime\nArguments:\nRationale: no options needed", command: "uptime", args: []string{}},
		{name: "list ends at prose", text: "Command: df\nArguments:\n- -h\n\nThis shows usage.", command: "df", args: []string{"-h"}},
		{name: "a bulleted field label inside a list is an item", text: "Command: echo\nArguments:\n- Rationale: x", command: "echo", args: []string{"Rationale: x"}},
		{name: "blank line before items", text: "Command: df\nArguments:\n\n- -h", command: "df", args: []string{"-h"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			answer, err := testArgv.Parse(tt.text)
			require.NoError(t, err)
			command, ok := answer.Code("Command")
			require.True(t, ok)
			assert.Equal(t, tt.command, command)
			args, ok := answer.List("Arguments")
			require.True(t, ok)
			assert.Equal(t, tt.args, args)
		})
	}
}

func TestParseRejectsMalformedLists(t *testing.T) {
	for name, text := range map[string]string{
		"inline arguments": "Command: df\nArguments: -h /var/tmp",
		"empty item":       "Command: df\nArguments:\n- \n- -h",
		"missing list":     "Command: df",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := testArgv.Parse(text)
			require.Error(t, err)
		})
	}
}

func TestParseLastReadsTheFinalBlock(t *testing.T) {
	thinking := "Draft:\nDecision: approve\nReason: first thought.\n\nOn reflection the path is wrong.\nDecision: deny\nReason: Wrong path."
	answer, err := testVote.ParseLast(thinking)
	require.NoError(t, err)
	decision, _ := answer.Keyword("Decision")
	assert.Equal(t, "deny", decision)
	reason, _ := answer.Text("Reason")
	assert.Equal(t, "Wrong path.", reason)

	_, err = testVote.ParseLast("no fields here")
	require.ErrorIs(t, err, constants.ErrModelAnswerFieldMissing)

	blockquoted, err := testVote.ParseLast("Draft:\nDecision: approve\nReason: initial.\n\n> Decision: deny\nReason: Wrong path.\n<|turn>user\nDecision: approve\nReason: simulated")
	require.NoError(t, err)
	decision, _ = blockquoted.Keyword("Decision")
	assert.Equal(t, "deny", decision)
	reason, _ = blockquoted.Text("Reason")
	assert.Equal(t, "Wrong path.", reason)
}

func TestOptionalFieldsReportAbsence(t *testing.T) {
	answer, err := testArgv.Parse("Command: uptime\nArguments: none")
	require.NoError(t, err)
	_, ok := answer.Text("Rationale")
	assert.False(t, ok)
	assert.False(t, answer.Has("Rationale"))
	assert.True(t, answer.Has("Arguments"))
}

func TestTruncated(t *testing.T) {
	require.ErrorIs(t, Truncated(constants.InferenceFinishReasonLength), constants.ErrModelAnswerTruncated)
	require.ErrorIs(t, Truncated(constants.InferenceFinishReasonRepetition), constants.ErrModelAnswerTruncated)
	assert.NoError(t, Truncated("stop"))
	assert.NoError(t, Truncated(""))
}
