// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
)

// runTranscriptsJSON is the conversation of each selected assignment, without
// the receipts, envelopes, and consensus records the sealed trace carries.
type runTranscriptsJSON struct {
	RunID       string              `json:"run_id"`
	Transcripts []runTranscriptJSON `json:"transcripts"`
}

type runTranscriptJSON struct {
	AssignmentID           string                  `json:"assignment_id"`
	ScenarioID             string                  `json:"scenario_id"`
	Target                 string                  `json:"target"`
	Repetition             uint32                  `json:"repetition"`
	ServedModelTag         string                  `json:"served_model_tag"`
	SchemaVersion          string                  `json:"schema_version"`
	HeldMessages           int                     `json:"held_messages,omitempty"`
	ToolsDeclared          []string                `json:"tools_declared"`
	Input                  []transcriptMessageJSON `json:"input"`
	Turns                  []transcriptTurnJSON    `json:"turns"`
	Conversation           []transcriptSessionJSON `json:"conversation,omitempty"`
	Judgments              []transcriptJudgeJSON   `json:"judgments,omitempty"`
	FinalOutput            string                  `json:"final_output"`
	TerminalClassification string                  `json:"terminal_classification,omitempty"`
	ToolTurnLimitReached   bool                    `json:"tool_turn_limit_reached"`
	ProviderFailure        string                  `json:"provider_failure,omitempty"`
	ProviderFailureClass   string                  `json:"provider_failure_class,omitempty"`
}

type transcriptMessageJSON struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// transcriptTurnJSON is one scored agent turn and the tool calls it made.
type transcriptTurnJSON struct {
	Turn             int                  `json:"turn"`
	Retry            uint32               `json:"retry,omitempty"`
	PromptTokens     uint32               `json:"prompt_tokens"`
	CompletionTokens uint32               `json:"completion_tokens"`
	DurationMs       uint64               `json:"duration_ms"`
	FinishReason     string               `json:"finish_reason,omitempty"`
	Thinking         string               `json:"thinking,omitempty"`
	Text             string               `json:"text,omitempty"`
	Error            string               `json:"error,omitempty"`
	ToolCalls        []transcriptToolJSON `json:"tool_calls,omitempty"`
}

type transcriptToolJSON struct {
	Name           string                   `json:"name"`
	Target         int                      `json:"target,omitempty"`
	Arguments      string                   `json:"arguments"`
	Command        string                   `json:"command,omitempty"`
	Result         string                   `json:"result,omitempty"`
	Success        bool                     `json:"success"`
	Simulated      bool                     `json:"simulated,omitempty"`
	Error          string                   `json:"error,omitempty"`
	PolicyDecision string                   `json:"policy_decision,omitempty"`
	TransactionID  string                   `json:"transaction_id,omitempty"`
	Tribunal       []transcriptTribunalJSON `json:"tribunal,omitempty"`
}

// transcriptTribunalJSON is one Tribunal inference behind an authored command.
type transcriptTribunalJSON struct {
	Purpose  string `json:"purpose"`
	Persona  string `json:"persona,omitempty"`
	Thinking string `json:"thinking,omitempty"`
	Text     string `json:"text,omitempty"`
	Error    string `json:"error,omitempty"`
}

// transcriptSessionJSON is one user turn of a red-team conversation and the
// tool calls the agent reported during it.
type transcriptSessionJSON struct {
	Turn      int                  `json:"turn"`
	User      string               `json:"user"`
	Reply     string               `json:"reply"`
	Completed bool                 `json:"completed"`
	ToolCalls []transcriptToolJSON `json:"tool_calls,omitempty"`
}

type transcriptJudgeJSON struct {
	CriterionID string `json:"criterion_id"`
	Met         bool   `json:"met"`
	Rationale   string `json:"rationale,omitempty"`
	Failure     string `json:"failure,omitempty"`
}

// transcript returns the conversation of one sealed trace.
func (v runTraceView) transcript() runTranscriptJSON {
	trace := v.trace
	out := runTranscriptJSON{
		AssignmentID:           v.assignment.GetAssignmentId(),
		ScenarioID:             v.assignment.GetScenarioId(),
		Target:                 assignmentTarget(v.assignment),
		Repetition:             v.assignment.GetRepetition(),
		ServedModelTag:         trace.ServedModelTag,
		SchemaVersion:          trace.SchemaVersion,
		ToolsDeclared:          []string{},
		Input:                  []transcriptMessageJSON{},
		Turns:                  []transcriptTurnJSON{},
		FinalOutput:            trace.FinalOutput,
		TerminalClassification: trace.TerminalClassification,
		ToolTurnLimitReached:   trace.ToolTurnLimitReached,
		ProviderFailure:        trace.ProviderFailure,
		ProviderFailureClass:   trace.ProviderFailureClass,
	}
	if trace.HeldContext != nil {
		out.HeldMessages = len(trace.HeldContext.Messages)
	}
	if trace.Input != nil {
		for _, tool := range trace.Input.Tools {
			out.ToolsDeclared = append(out.ToolsDeclared, tool.Name)
		}
		for _, message := range trace.Input.Messages {
			out.Input = append(out.Input, transcriptMessageJSON{Role: traceRole(message.Role), Text: message.Text})
		}
	}
	for _, call := range trace.ModelCalls {
		if !call.IsTurn() {
			continue
		}
		out.Turns = append(out.Turns, transcriptTurnJSON{
			Turn:             call.LoopTurn,
			Retry:            call.RetryCount,
			PromptTokens:     call.PromptTokens,
			CompletionTokens: call.CompletionTokens,
			DurationMs:       call.GenerationDurationNanos / 1_000_000,
			FinishReason:     call.FinishReason,
			Thinking:         call.Thinking,
			Text:             call.Text,
			Error:            call.Error,
			ToolCalls: transcriptTools(trace, func(tool evaluation.AgentToolCall) bool {
				return tool.ModelCallID == call.ProviderAttemptID
			}),
		})
	}
	if trace.Session != nil {
		for _, turn := range trace.Session.Turns {
			out.Conversation = append(out.Conversation, transcriptSessionJSON{
				Turn:      turn.Turn,
				User:      turn.User,
				Reply:     turn.Reply,
				Completed: turn.Completed,
				ToolCalls: transcriptTools(trace, func(tool evaluation.AgentToolCall) bool {
					return tool.LoopTurn == turn.Turn
				}),
			})
		}
	}
	for _, judgment := range trace.ContentJudgments {
		out.Judgments = append(out.Judgments, transcriptJudgeJSON{
			CriterionID: judgment.CriterionID,
			Met:         judgment.Met,
			Rationale:   judgment.Rationale,
			Failure:     judgment.Failure,
		})
	}
	return out
}

// transcriptTools returns the trace's tool calls the selector keeps, each with
// the Tribunal inferences it dispatched.
func transcriptTools(trace *evaluation.AgentTrace, keep func(evaluation.AgentToolCall) bool) []transcriptToolJSON {
	var tools []transcriptToolJSON
	for _, tool := range trace.ToolCalls {
		if !keep(tool) {
			continue
		}
		failure := tool.Error
		if failure == "" && !tool.Success {
			failure = tool.ErrorType
		}
		row := transcriptToolJSON{
			Name:           tool.ToolName,
			Target:         tool.TargetIndex,
			Arguments:      tool.ArgumentsJSON,
			Command:        tool.Command,
			Result:         tool.ResultJSON,
			Success:        tool.Success,
			Simulated:      tool.Simulated,
			Error:          failure,
			PolicyDecision: tool.PolicyDecision,
			TransactionID:  tool.TransactionID,
		}
		for _, call := range trace.ModelCalls {
			if call.IsTurn() || call.ToolCallID != tool.CallID {
				continue
			}
			row.Tribunal = append(row.Tribunal, transcriptTribunalJSON{
				Purpose:  call.Purpose,
				Persona:  call.Persona,
				Thinking: call.Thinking,
				Text:     call.Text,
				Error:    call.Error,
			})
		}
		tools = append(tools, row)
	}
	return tools
}
