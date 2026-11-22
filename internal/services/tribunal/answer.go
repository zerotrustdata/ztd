// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package tribunal

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/modelanswer"
)

// Every Tribunal answer is markdown with labeled fields, read by
// modelanswer into the typed values below (INV-TYPE-01). No request carries a
// response schema and no answer is decoded as JSON. Each contract lists its
// decision field first. An answer that carries an argument list is invalid
// when its generation was cut off, because a truncated list still reads as a
// shorter valid one.

// Answer field labels, as the persona output contracts show them.
const (
	labelDecision      = "Decision"
	labelReason        = "Reason"
	labelCommand       = "Command"
	labelArguments     = "Arguments"
	labelRisk          = "Risk"
	labelRationale     = "Rationale"
	labelFeedback      = "Feedback"
	labelVerdict       = "Verdict"
	labelSwapToCluster = "Swap to cluster"
)

// consensusVoteContract is a member's L2 vote answer.
var consensusVoteContract = modelanswer.Contract{Name: "consensus vote", Fields: []modelanswer.Field{
	{Label: labelDecision, Required: true},
	{Label: labelReason, Required: true},
}}

// generationContract is a panel member's proposal.
var generationContract = modelanswer.Contract{Name: "tribunal proposal", Fields: []modelanswer.Field{
	{Label: labelCommand, Required: true},
	{Label: labelArguments, Required: true, List: true},
}}

// marshalContract is Marshal's risk assessment. Feedback is written only for
// HIGH.
var marshalContract = modelanswer.Contract{Name: "marshal assessment", Fields: []modelanswer.Field{
	{Label: labelRisk, Required: true},
	{Label: labelRationale, Required: true},
	{Label: labelFeedback},
}}

// auditorContract is the Auditor's verdict. Command and Arguments are written
// only for REVISE, and Swap to cluster only for SWAP; auditVerdict enforces
// which fields each verdict carries.
var auditorContract = modelanswer.Contract{Name: "auditor verdict", Fields: []modelanswer.Field{
	{Label: labelVerdict, Required: true},
	{Label: labelSwapToCluster},
	{Label: labelCommand},
	{Label: labelArguments, List: true},
	{Label: labelRationale, Required: true},
}}

// answerInvalid wraps a parse failure under ErrTribunalAnswerInvalid.
func answerInvalid(err error) error {
	return fmt.Errorf("%w: %w", constants.ErrTribunalAnswerInvalid, err)
}

// authoredArgumentsFrom reads the executable and argv an answer authored. The
// command must be one executable name, and a cut-off generation is invalid.
func authoredArgumentsFrom(answer modelanswer.Answer, finishReason string) (authoredArguments, error) {
	if err := modelanswer.Truncated(finishReason); err != nil {
		return authoredArguments{}, answerInvalid(err)
	}
	command, ok := answer.Code(labelCommand)
	if !ok {
		return authoredArguments{}, answerInvalid(fmt.Errorf("field %q: %w", labelCommand, constants.ErrModelAnswerFieldMissing))
	}
	args, ok := answer.List(labelArguments)
	if !ok {
		return authoredArguments{}, answerInvalid(fmt.Errorf("field %q: %w", labelArguments, constants.ErrModelAnswerFieldMissing))
	}
	if !models.ValidExecutableName(command) {
		return authoredArguments{}, fmt.Errorf("command must be one executable name without whitespace: %w", constants.ErrTribunalAnswerInvalid)
	}
	if templatePlaceholder(command) {
		return authoredArguments{}, fmt.Errorf("command %q is a template placeholder, not an executable: %w", command, constants.ErrTribunalAnswerInvalid)
	}
	return authoredArguments{Command: command, Args: args}, nil
}

// authoredMarkdown renders the authored part of arguments in the shape a
// model answers with, so a prompt never shows a model a shape it must not
// copy.
func authoredMarkdown(arguments models.RunShellCommandRequest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s\n%s:", labelCommand, arguments.Command, labelArguments)
	if len(arguments.Args) == 0 {
		b.WriteString(" none")
	}
	for _, arg := range arguments.Args {
		fmt.Fprintf(&b, "\n- %s", arg)
	}
	return b.String()
}

// authoredText returns a model's trimmed explanation field. The output
// contracts describe these fields by meaning, never by an example value, and
// an answer that copies the template instead of writing is invalid: an empty
// value, a value with no letter or digit (such as "..."), the bare type word
// "string", or a lone angle-bracket placeholder (such as "<why>").
func authoredText(field, value string) (string, error) {
	text := strings.TrimSpace(value)
	switch {
	case text == "":
		return "", fmt.Errorf("%w: %s is empty", constants.ErrTribunalAnswerInvalid, field)
	case !strings.ContainsFunc(text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }):
		return "", fmt.Errorf("%w: %s %q has no words", constants.ErrTribunalAnswerInvalid, field, text)
	case strings.EqualFold(text, "string"), templatePlaceholder(text):
		return "", fmt.Errorf("%w: %s %q is a template placeholder, not an explanation", constants.ErrTribunalAnswerInvalid, field, text)
	}
	return text, nil
}

// templatePlaceholder reports whether text is one <...> placeholder and
// nothing else.
func templatePlaceholder(text string) bool {
	return len(text) >= 2 && text[0] == '<' && text[len(text)-1] == '>' && !strings.ContainsAny(text[1:len(text)-1], "<>")
}
