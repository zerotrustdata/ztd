// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"fmt"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// Training rows follow the campaign role thinking contract (INV-EVAL-CAMP-92):
// Lite decides without thinking, so a Lite trace exports with its reasoning
// removed and marks its row enable_thinking=false, and the trainer renders that
// row's chat template with thinking disabled, exactly as the Lite role is
// dispatched. Rows of every other role carry no marker and keep the trainer's
// dataset-wide thinking mode.

// trainingRowThinking returns the enable_thinking marker a training row of the
// designated role carries: false for Lite, nil (trainer default) otherwise.
func trainingRowThinking(designatedRole string) *bool {
	role, ok := inferenceModelRoleForTraceRole(designatedRole)
	if !ok || role != operatorv1.ModelRole_MODEL_ROLE_LITE.String() {
		return nil
	}
	disabled := false
	return &disabled
}

// withoutThinking returns msgs with every assistant reasoning removed: the
// structured reasoning_content and any XML <think> block in the content.
func withoutThinking(msgs []ConversationMessage) []ConversationMessage {
	out := make([]ConversationMessage, len(msgs))
	for i, msg := range msgs {
		if msg.Role == curatedRoleAssist {
			msg.ReasoningContent = ""
			msg.Content = strings.TrimSpace(smpoThinkBlockPattern.ReplaceAllString(msg.Content, ""))
		}
		out[i] = msg
	}
	return out
}

// CuratedConversationRow is the conversations.jsonl row of a record with a
// curated conversation: a Lite trace exports without reasoning and marked
// enable_thinking=false.
func CuratedConversationRow(rec *QueryTraceRecord) CuratedConversationJSONLRow {
	row := CuratedConversationJSONLRow{Messages: rec.Conversation.Messages, Tools: rec.Conversation.Tools, EnableThinking: trainingRowThinking(rec.DesignatedRole)}
	if row.EnableThinking != nil && !*row.EnableThinking {
		row.Messages = withoutThinking(row.Messages)
	}
	return row
}

// ValidateCuratedConversationRow validates one conversations.jsonl row: the
// curated conversation and its thinking marker.
func ValidateCuratedConversationRow(row CuratedConversationJSONLRow) error {
	if err := ValidateCuratedConversation(&CuratedConversation{Messages: row.Messages, Tools: row.Tools}); err != nil {
		return err
	}
	return validateRowThinking(row.EnableThinking, row.Messages)
}

// validateRowThinking rejects a row marked enable_thinking=false that still
// carries assistant reasoning: the trainer would teach thinking on a turn the
// role is dispatched without it.
func validateRowThinking(enableThinking *bool, msgs ...[]ConversationMessage) error {
	if enableThinking == nil || *enableThinking {
		return nil
	}
	for _, group := range msgs {
		for _, msg := range group {
			if msg.Role == curatedRoleAssist && (msg.ReasoningContent != "" || smpoThinkBlockPattern.MatchString(msg.Content)) {
				return fmt.Errorf("%w: row marked enable_thinking=false carries assistant reasoning", constants.ErrEvaluationConversationInvalid)
			}
		}
	}
	return nil
}
