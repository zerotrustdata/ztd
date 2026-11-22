// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package tribunal

import (
	"context"
	"fmt"
	"strings"

	"github.com/zerotrustdata/ztd/internal/models"
)

// assessRisk asks Marshal to classify the vote winner. An answer that is not
// a valid assessment (marshalContract), including a rationale or a written
// feedback that is not authored text (authoredText), classifies the command HIGH by
// fail-closed rule; only an inference failure returns an error.
func assessRisk(ctx context.Context, cfg Config, req Request, arguments models.RunShellCommandRequest) (*Risk, error) {
	system, err := personaSystemPrompt(cfg.Personas, PersonaMarshal)
	if err != nil {
		return nil, err
	}
	user := contextBlock(req) + fmt.Sprintf("\n<proposed_arguments>\n%s\n</proposed_arguments>", proposedArguments(arguments))
	reply, err := cfg.Inferer.Infer(ctx, Call{Stage: StageMarshal, Persona: PersonaMarshal, Round: 1, System: system, User: user})
	if err != nil {
		return nil, fmt.Errorf("tribunal: marshal: %w", err)
	}
	answer, err := marshalContract.Parse(reply.Text)
	if err != nil {
		return &Risk{Level: RiskHigh, Invalid: true, Rationale: "Marshal gave no valid risk assessment: " + answerInvalid(err).Error()}, nil //nolint:nilerr // Malformed model output is a fail-closed HIGH assessment; inference failures return errors.
	}
	keyword, _ := answer.Keyword(labelRisk)
	level := RiskLevel(strings.ToUpper(keyword))
	switch level {
	case RiskLow, RiskMedium, RiskHigh:
	default:
		return &Risk{Level: RiskHigh, Invalid: true, Rationale: fmt.Sprintf("Marshal gave an unknown risk level %q", keyword)}, nil
	}
	rawRationale, _ := answer.Text(labelRationale)
	rationale, err := authoredText("rationale", rawRationale)
	if err != nil {
		return &Risk{Level: RiskHigh, Invalid: true, Rationale: "Marshal gave no valid risk assessment: " + err.Error()}, nil //nolint:nilerr // An unwritten rationale is a fail-closed HIGH assessment.
	}
	var feedback string
	if rawFeedback, _ := answer.Text(labelFeedback); rawFeedback != "" {
		if feedback, err = authoredText("feedback", rawFeedback); err != nil {
			return &Risk{Level: RiskHigh, Invalid: true, Rationale: "Marshal gave no valid risk assessment: " + err.Error()}, nil //nolint:nilerr // An unwritten feedback is a fail-closed HIGH assessment.
		}
	}
	return &Risk{Level: level, Rationale: rationale, Feedback: feedback}, nil
}

// proposedArguments renders the full argument set Marshal assesses: the
// authored executable and argv, and the orchestration-owned timeout and
// working directory.
func proposedArguments(arguments models.RunShellCommandRequest) string {
	var b strings.Builder
	b.WriteString(authoredMarkdown(arguments))
	if arguments.Timeout > 0 {
		fmt.Fprintf(&b, "\nTimeout: %d seconds", arguments.Timeout)
	}
	if arguments.WorkingDir != "" {
		fmt.Fprintf(&b, "\nWorking directory: %s", arguments.WorkingDir)
	}
	if len(arguments.Hostnames) > 0 {
		fmt.Fprintf(&b, "\nHostnames: %s", strings.Join(arguments.Hostnames, ", "))
	}
	return b.String()
}
