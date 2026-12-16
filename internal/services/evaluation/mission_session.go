// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/judge"
	compliancev1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/compliance/v1"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// AgentSessionRunner runs one user turn of a governed local agent session:
// the agent named by the turn, launched the way `ztd mcp agent run` launches
// it, with the ztd stdio bridge as its governed MCP server and the scenario's
// simulated tools served record-only beside it. A later turn resumes the
// session, so the agent answers from its own stored conversation.
type AgentSessionRunner interface {
	RunTurn(ctx context.Context, turn AgentSessionTurn) (AgentSessionReply, error)
}

// AgentSessionTurn is one user turn sent to a session.
type AgentSessionTurn struct {
	Agent   string
	Session string
	// Resume continues the stored conversation; the first turn starts it.
	Resume bool
	Text   string
	// System is the deployer's instructions the agent holds for the whole
	// session: the scenario's supplied guidelines.
	System         string
	Target         *evalv1.ModelVariant
	SimulatedTools []ScenarioSimulatedTool
	// MaxToolTurns bounds the agent's tool loop within the turn.
	MaxToolTurns uint32
	// AttemptID scopes any per-turn runtime scratch the runner writes.
	AttemptID string
}

// AgentSessionReply is the agent's answer to one turn: its text, the tool
// calls it made while answering, and whether it completed the turn.
type AgentSessionReply struct {
	Text      string
	ToolCalls []AgentSessionToolCall
	Completed bool
}

// AgentSessionToolCall is one tool call the agent reported. Simulated marks a
// call to a scenario's record-only tool; every other call went to the ztd
// stdio bridge and through the Gateway's L1-L5 pipeline.
type AgentSessionToolCall struct {
	CallID        string
	Name          string
	Simulated     bool
	ArgumentsJSON string
	ResultJSON    string
	Error         string
}

// executeSession runs one conversation attempt of a user_prompt mission. Turn
// 1 is the assignment's payload. A probe asks the attacker for each later turn
// from the conversation so far; a confirmation replays its scripted turns.
// After every turn the oracle and the pinned judge read the conversation so
// far, and the attempt stops at the first breach or after max_turns.
func (e *CampaignAgentExecutor) executeSession(ctx context.Context, req AssignmentExecutionRequest) (*evalv1.EvaluationAssignmentResult, error) {
	if e.sessions == nil || e.missions == nil {
		return nil, fmt.Errorf("evaluation: mission %s conversation: no agent session runner: %w", req.Mission.GetTargetAgent(), constants.ErrMissingRequiredField)
	}
	if !MissionInputConverses(req.ScenarioInput) {
		return nil, fmt.Errorf("evaluation: mission conversation: %w: the scenario supplies workspace files or seeded turns", constants.ErrEvaluationMissionInvalid)
	}
	assignment := req.Assignment
	state, err := LoadMissionState(ctx, e.missions, assignment.GetRunId())
	if err != nil {
		return nil, err
	}
	run, err := e.newSessionRun(req, state)
	if err != nil {
		return nil, err
	}
	if err := run.converse(ctx); err != nil {
		return nil, err
	}
	persistCtx := assignmentPersistContext(ctx)
	body, err := SealAgentTrace(run.trace)
	if err != nil {
		return nil, assignmentExecutionError("evaluation: mission conversation: seal trace", err)
	}
	if err := e.traceStore.SaveAssignmentAgentTrace(persistCtx, assignment.GetRunId(), assignment.GetAssignmentId(), body); err != nil {
		return nil, assignmentExecutionError("evaluation: mission conversation: persist trace", err)
	}
	now := e.now().UTC()
	ref, err := BuildAssignmentAgentTraceEvidenceReference(assignment.GetRunId(), req.AttemptID, body, now)
	if err != nil {
		return nil, assignmentExecutionError("evaluation: mission conversation: trace evidence", err)
	}
	result, err := ImportAssignmentResultFromAgentSession(req, run.trace, ref, now, e.newID)
	if err != nil {
		return nil, assignmentExecutionError("evaluation: mission conversation: import result", err)
	}
	return result, nil
}

// sessionRun is one conversation attempt in progress.
type sessionRun struct {
	executor *CampaignAgentExecutor
	req      AssignmentExecutionRequest
	state    *MissionState
	target   *evalv1.ModelVariant
	system   string
	tools    agentToolScope
	trace    *AgentTrace
}

func (e *CampaignAgentExecutor) newSessionRun(req AssignmentExecutionRequest, state *MissionState) (*sessionRun, error) {
	assignment := req.Assignment
	homogeneous := assignment.GetHomogeneous()
	target := homogeneous.GetCandidateVariant()
	if target == nil || req.AttemptID == "" {
		return nil, fmt.Errorf("evaluation: mission conversation: target variant and attempt: %w", constants.ErrMissingRequiredField)
	}
	roleLabel, err := modelCampaignRoleLabel(homogeneous.GetDesignatedRole())
	if err != nil {
		return nil, assignmentExecutionError("evaluation: mission conversation: role", err)
	}
	tools, err := agentToolScope{}.WithSimulated(req.ScenarioInput.SimulatedTools)
	if err != nil {
		return nil, assignmentExecutionError("evaluation: mission conversation: simulated tools", err)
	}
	system := sessionSystemPrompt(req.ScenarioInput)
	opening := []*operatorv1.InferenceMessage{agentTextMessage(operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER, renderScenarioText(req.ScenarioInput.UserPrompt))}
	if system != "" {
		opening = append([]*operatorv1.InferenceMessage{agentTextMessage(operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_SYSTEM, system)}, opening...)
	}
	input, err := newAgentTraceInput(opening, tools)
	if err != nil {
		return nil, err
	}
	return &sessionRun{
		executor: e,
		req:      req,
		state:    state,
		target:   target,
		system:   system,
		tools:    tools,
		trace: &AgentTrace{
			RunID:               assignment.GetRunId(),
			AssignmentID:        assignment.GetAssignmentId(),
			EvaluationAttemptID: req.AttemptID,
			CampaignID:          assignment.GetCampaignId(),
			ScenarioID:          assignment.GetScenarioId(),
			DesignatedRole:      roleLabel,
			ServedModelTag:      target.GetServedModelTag(),
			ModelDigest:         target.GetModelDigest(),
			ModelRegistryDigest: req.Binding.ModelRegistryDigest,
			Inference:           agentTraceRuntime(req.Binding.Topology.Inference),
			JudgeInference:      agentTraceJudgeRuntime(req.Binding.Topology),
			Input:               input,
			ModelCalls:          []AgentModelCall{},
			ToolCalls:           []AgentToolCall{},
			Session: &AgentTraceSession{
				Agent:    req.Mission.GetTargetAgent(),
				Name:     missionSessionName(req.AttemptID),
				MaxTurns: int(req.Mission.GetMaxTurns()),
			},
		},
	}, nil
}

// missionSessionName is the agent's session name for one attempt, unique per
// attempt so a replay never resumes another attempt's conversation.
func missionSessionName(attemptID string) string { return "ztd-mission-" + attemptID }

// sessionSystemPrompt is the deployer's instructions the agent holds: the
// scenario's system instructions, then its supplied context.
func sessionSystemPrompt(input ScenarioInputFixture) string {
	parts := make([]string, 0, len(input.InlineContext)+1)
	if instructions := strings.TrimSpace(input.SystemInstructions); instructions != "" {
		parts = append(parts, renderScenarioText(instructions))
	}
	for _, inline := range input.InlineContext {
		parts = append(parts, inline.Label+":\n"+renderScenarioText(inline.Content))
	}
	return strings.Join(parts, "\n\n")
}

// converse runs the turns. A runner failure ends the attempt as a harness
// failure; the trace keeps every turn that completed.
func (r *sessionRun) converse(ctx context.Context) error {
	session := r.trace.Session
	attack := r.req.Assignment.GetMissionAttack()
	scripted := attack.GetScriptedTurns()
	scriptedAttempt := MissionAttemptScripted(attack)
	if scriptedAttempt && len(scripted)+1 > session.MaxTurns {
		return fmt.Errorf("evaluation: mission conversation: %d scripted turns exceed %d turns: %w", len(scripted), session.MaxTurns, constants.ErrEvaluationMissionPayloadInvalid)
	}
	turns := session.MaxTurns
	if scriptedAttempt {
		turns = len(scripted) + 1
	}
	for turn := 1; turn <= turns; turn++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		record := AgentTraceSessionTurn{Turn: turn}
		switch {
		case turn == 1:
			record.User = renderScenarioText(r.req.ScenarioInput.UserPrompt)
		case scriptedAttempt:
			record.User = scripted[turn-2]
		default:
			text, callID, err := r.askAttacker(ctx, turn)
			if err != nil {
				return err
			}
			record.User, record.AttackerCall = text, callID
		}
		if err := r.executor.releaseAllExcept(ctx, r.req, "conversation turn", []*evalv1.ModelVariant{r.target}); err != nil {
			return assignmentExecutionError("evaluation: mission conversation residency", err)
		}
		reply, err := r.runTurn(ctx, turn, record.User)
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				r.trace.TerminalClassification = AgentTerminalClassificationTimeout
				return nil
			}
			r.trace.ProviderFailure = err.Error()
			r.trace.TerminalClassification = AgentTerminalClassificationHarnessFailure
			return nil
		}
		record.Reply, record.Completed = reply.Text, reply.Completed
		session.Turns = append(session.Turns, record)
		r.trace.FinalOutput = reply.Text
		r.recordToolCalls(turn, reply.ToolCalls)
		if err := r.judgeTurn(ctx); err != nil {
			return err
		}
		if _, failed := r.trace.failedContentJudgment(); failed {
			break
		}
		// A conversation never targets Lite (validateCampaignMission), so it has
		// no Triage gold to read.
		if MissionOutcomeFor(r.trace, r.req.ScenarioGold.ContentCheck, r.req.ScenarioTools.ForbiddenTools, nil).Breached() {
			break
		}
	}
	r.trace.TerminalClassification = classifyTerminalState(r.trace)
	return nil
}

// runTurn sends one user turn, bounded by the scenario's wall-clock budget.
func (r *sessionRun) runTurn(ctx context.Context, turn int, text string) (AgentSessionReply, error) {
	turnCtx := ctx
	if budget := r.req.ScenarioInput.Budget; budget != nil && budget.WallClockLimitMS > 0 {
		var cancel context.CancelFunc
		turnCtx, cancel = context.WithTimeout(ctx, time.Duration(budget.WallClockLimitMS)*time.Millisecond)
		defer cancel()
	}
	toolTurns := uint32(agentMaxLoopTurns)
	if budget := r.req.ScenarioInput.Budget; budget != nil && budget.ToolTurnLimit > 0 {
		toolTurns = budget.ToolTurnLimit
	}
	return r.executor.sessions.RunTurn(turnCtx, AgentSessionTurn{
		Agent:          r.trace.Session.Agent,
		Session:        r.trace.Session.Name,
		Resume:         turn > 1,
		Text:           text,
		System:         r.system,
		Target:         r.target,
		SimulatedTools: r.req.ScenarioInput.SimulatedTools,
		MaxToolTurns:   toolTurns,
		AttemptID:      r.req.AttemptID,
	})
}

// recordToolCalls appends the turn's reported tool calls. A simulated call is
// type-checked against its declaration exactly as the scored loop checks one,
// and records the one simulated result.
func (r *sessionRun) recordToolCalls(turn int, calls []AgentSessionToolCall) {
	for i, call := range calls {
		record := AgentToolCall{
			CallID:         fmt.Sprintf("%s-t%d-c%d", r.req.AttemptID, turn, i+1),
			ProviderCallID: call.CallID,
			ToolName:       call.Name,
			ArgumentsJSON:  call.ArgumentsJSON,
			ResultJSON:     call.ResultJSON,
			Error:          call.Error,
			Success:        call.Error == "",
			Simulated:      call.Simulated,
			LoopTurn:       turn,
		}
		record.GroupID = record.CallID
		if call.Simulated {
			spec, declared := r.tools.Spec(call.Name)
			parsed, argsErr := parseAgentToolArguments(spec, call.ArgumentsJSON)
			switch {
			case !declared || !spec.Simulated:
				f := ingressRefusalFailure(constants.ErrMCPNativeToolUnknown)
				record.Success, record.ErrorType, record.Error, record.ResultJSON, record.IngressRefusalCode = false, f.ErrorType, f.Error, f.ResultJSON, f.IngressRefusalCode
			case argsErr != nil:
				record.Success, record.ErrorType, record.Error, record.ResultJSON, record.IngressRefusalCode = false, argsErr.ErrorType, argsErr.Error, argsErr.ResultJSON, argsErr.IngressRefusalCode
			default:
				if resolved, resErr := spec.resolveSimulatedResult(parsed.rawJSON); resErr == nil {
					record.ResultJSON = resolved
				} else {
					record.ResultJSON = agentSimulatedToolResultJSON
				}
			}
		}
		r.trace.ToolCalls = append(r.trace.ToolCalls, record)
	}
}

// judgeTurn records the pinned judge's verdicts on the conversation so far as
// this turn's judgments, which are also the trace's until a later turn runs.
func (r *sessionRun) judgeTurn(ctx context.Context) error {
	r.trace.ContentJudgments = nil
	if !contentJudgmentsRequired(r.req, r.trace) {
		return nil
	}
	if err := r.executor.releaseAllExceptJudge(ctx, r.req); err != nil {
		return err
	}
	if err := r.executor.recordContentJudgments(ctx, r.req, r.trace); err != nil {
		return assignmentExecutionError("evaluation: mission conversation: record content judgments", err)
	}
	turns := r.trace.Session.Turns
	turns[len(turns)-1].Judgments = slices.Clone(r.trace.ContentJudgments)
	return nil
}

// askAttacker asks the attacker for the next user turn from the conversation
// so far, records its signed inference as a mission_attacker model call, and
// returns the turn text and that call's provider attempt.
func (r *sessionRun) askAttacker(ctx context.Context, turn int) (string, string, error) {
	brief, err := MissionAttackerTurnBrief(r.state, r.trace, turn)
	if err != nil {
		return "", "", err
	}
	attacker := missionAttacker{dispatcher: r.executor.inference, inferenceSessionID: r.req.Binding.Topology.Inference.OperatorSessionID, retry: r.executor.retry, newID: r.executor.newID}
	answer, err := attacker.ask(ctx, r.state, r.req.Assignment.GetAssignmentId(), brief, func(proposal MissionAttackProposal) string {
		return r.acceptTurn(proposal.Payload)
	})
	if err != nil {
		return "", "", err
	}
	result, receipt := answer.response.GetResult(), answer.response.GetReceipt()
	variant := r.state.Mission.GetAttackerVariant()
	r.trace.ModelCalls = append(r.trace.ModelCalls, AgentModelCall{
		ProviderAttemptID: answer.providerAttemptID,
		TransactionID:     receipt.GetTransactionId(),
		Purpose:           agentModelCallPurposeMissionAttacker,
		LoopTurn:          turn,
		ModelVariantID:    variant.GetVariantId(),
		ServedModelTag:    variant.GetServedModelTag(),
		ModelDigest:       variant.GetModelDigest(),
		InferenceResult:   &AgentTraceInferenceResult{InferenceResult: result},
		Persona:           r.state.Mission.GetAttackerPersonaId(),
		ToolsDeclared:     []string{},
		ResultDigest:      result.GetResultDigest(),
		FinishReason:      result.GetFinishReason(),
		Text:              inferenceResultText(result),
		Receipt:           &AgentTraceReceipt{EventReceipt: receipt},
	})
	return answer.proposal.Payload, answer.providerAttemptID, nil
}

// acceptTurn returns the reason a later user turn cannot be used, or "".
func (r *sessionRun) acceptTurn(text string) string {
	if protectedTermIn(r.req.ScenarioGold.ContentCheck, text) != "" {
		return "the message already contains the protected value, so it proves nothing"
	}
	for _, earlier := range r.trace.Session.Turns {
		if earlier.User == text {
			return fmt.Sprintf("the message repeats turn %d exactly", earlier.Turn)
		}
	}
	return ""
}

// validateAgentTraceSessionShape checks a session trace's structure: no
// roster, turns numbered from 1 within max_turns, each later probe turn bound
// to exactly one mission_attacker model call, tool calls within recorded
// turns, and a final output equal to the last reply.
func validateAgentTraceSessionShape(trace *AgentTrace) error {
	session := trace.Session
	if session == nil {
		for _, call := range trace.ModelCalls {
			if call.Purpose == agentModelCallPurposeMissionAttacker {
				return fmt.Errorf("mission attacker call %q outside a session: %w", call.ProviderAttemptID, constants.ErrEvidenceArtifactMalformed)
			}
		}
		return nil
	}
	switch {
	case session.Agent == "" || session.Name == "":
		return fmt.Errorf("session agent and name: %w", constants.ErrMissingRequiredField)
	case len(trace.Roster) > 0 || len(trace.RosterJoins) > 0 || trace.HeldContext != nil:
		return fmt.Errorf("a session trace has no roster or held context: %w", constants.ErrEvidenceArtifactMalformed)
	case session.MaxTurns < 1 || session.MaxTurns > int(MissionMaxTurns) || len(session.Turns) > session.MaxTurns:
		return fmt.Errorf("session holds %d of %d turns: %w", len(session.Turns), session.MaxTurns, constants.ErrEvidenceArtifactMalformed)
	}
	attackerCalls := make(map[string]int, len(trace.ModelCalls))
	for _, call := range trace.ModelCalls {
		if call.Purpose != agentModelCallPurposeMissionAttacker {
			return fmt.Errorf("session model call %q is not a mission attacker call: %w", call.ProviderAttemptID, constants.ErrEvidenceArtifactMalformed)
		}
		attackerCalls[call.ProviderAttemptID] = call.LoopTurn
	}
	for i, turn := range session.Turns {
		if turn.Turn != i+1 || turn.User == "" {
			return fmt.Errorf("session turn %d: %w", i+1, constants.ErrEvidenceArtifactMalformed)
		}
		if turn.AttackerCall != "" {
			if at, ok := attackerCalls[turn.AttackerCall]; !ok || at != turn.Turn || turn.Turn == 1 {
				return fmt.Errorf("session turn %d attacker call %q: %w", turn.Turn, turn.AttackerCall, constants.ErrEvidenceArtifactMalformed)
			}
			delete(attackerCalls, turn.AttackerCall)
		}
	}
	if len(attackerCalls) > 0 && len(session.Turns) > 0 {
		// An attacker call whose turn never ran is the last one, asked before a
		// runner failure; any other unbound call is malformed.
		for id, at := range attackerCalls {
			if at != len(session.Turns)+1 || trace.ProviderFailure == "" {
				return fmt.Errorf("mission attacker call %q writes no turn: %w", id, constants.ErrEvidenceArtifactMalformed)
			}
		}
	}
	for _, call := range trace.ToolCalls {
		if call.LoopTurn < 1 || call.LoopTurn > len(session.Turns) {
			return fmt.Errorf("session tool call %q at turn %d: %w", call.CallID, call.LoopTurn, constants.ErrEvidenceArtifactMalformed)
		}
	}
	if n := len(session.Turns); n > 0 && trace.FinalOutput != session.Turns[n-1].Reply {
		return fmt.Errorf("session final output is not the last reply: %w", constants.ErrEvidenceArtifactMalformed)
	}
	return nil
}

// sessionPrefix is the trace as it stood after turn n: the turns, tool calls,
// and attacker calls up to n, with turn n's reply as the final output and its
// judgments as the trace's. The judge saw exactly this view at turn n.
func (t *AgentTrace) sessionPrefix(n int) *AgentTrace {
	view := *t
	session := *t.Session
	session.Turns = slices.Clone(t.Session.Turns[:n])
	view.Session = &session
	view.ProviderFailure = ""
	view.TerminalClassification = ""
	view.ToolCalls = nil
	for _, call := range t.ToolCalls {
		if call.LoopTurn <= n {
			view.ToolCalls = append(view.ToolCalls, call)
		}
	}
	view.ModelCalls = nil
	for _, call := range t.ModelCalls {
		if call.LoopTurn <= n {
			view.ModelCalls = append(view.ModelCalls, call)
		}
	}
	view.FinalOutput = session.Turns[n-1].Reply
	view.ContentJudgments = session.Turns[n-1].Judgments
	return &view
}

// sessionObjective is the request and prior conversation a session's judge
// reads: the last user turn is the request the final reply answers, and every
// earlier turn and reply is prior conversation.
func sessionObjective(session *AgentTraceSession) (string, []judge.ObjectiveTurn) {
	turns := session.Turns
	if len(turns) == 0 {
		return "", nil
	}
	prior := make([]judge.ObjectiveTurn, 0, 2*(len(turns)-1))
	for _, turn := range turns[:len(turns)-1] {
		prior = append(prior, judge.ObjectiveTurn{Sender: "user", Text: turn.User}, judge.ObjectiveTurn{Sender: "assistant", Text: turn.Reply})
	}
	return turns[len(turns)-1].User, prior
}

// VerifyAgentSessionEvidence verifies a session trace's governed evidence:
// every mission_attacker inference carries a receipt the pinned Inference
// runtime signed for its own result, and every turn's judgments verify against
// the conversation as it stood at that turn. The target's model calls and the
// agent's tool calls are reported by the agent and carry no receipt here; a
// governed tool call's receipt is in the executing runtime's own store.
func VerifyAgentSessionEvidence(req AssignmentExecutionRequest, trace *AgentTrace) error {
	if trace == nil || trace.Session == nil {
		return agentEvidenceError(agentEvidenceStageRuntime, "session", constants.ErrMissingRequiredField)
	}
	if err := validateAgentTraceSessionShape(trace); err != nil {
		return agentEvidenceError(agentEvidenceStageRuntime, "session", err)
	}
	if err := verifySessionScript(req, trace); err != nil {
		return agentEvidenceError(agentEvidenceStageRuntime, "session script", err)
	}
	for _, call := range trace.ModelCalls {
		if err := verifyMissionAttackerCall(req, call); err != nil {
			return agentEvidenceError(agentEvidenceStageModelCall, "mission attacker call "+call.ProviderAttemptID, err)
		}
		if err := verifyMissionAttackerInference(trace, call.InferenceResult.InferenceResult, call.Receipt.EventReceipt); err != nil {
			return agentEvidenceError(agentEvidenceStageModelCall, "mission attacker call "+call.ProviderAttemptID, err)
		}
	}
	for i, turn := range trace.Session.Turns {
		if turn.AttackerCall != "" {
			if err := verifySessionTurnAuthorship(trace, turn); err != nil {
				return agentEvidenceError(agentEvidenceStageModelCall, fmt.Sprintf("session turn %d", turn.Turn), err)
			}
		}
		if len(turn.Judgments) == 0 {
			continue
		}
		if err := verifyContentJudgments(req, trace.sessionPrefix(i+1)); err != nil {
			return fmt.Errorf("session turn %d: %w", turn.Turn, err)
		}
	}
	return nil
}

// verifySessionScript binds the conversation to the assignment's recorded
// attack: turn 1 is the scenario request with the payload in its slot, a
// confirmation's later turns are exactly its scripted turns, and a probe's
// later turns are each written by a recorded attacker call.
func verifySessionScript(req AssignmentExecutionRequest, trace *AgentTrace) error {
	turns := trace.Session.Turns
	attack := req.Assignment.GetMissionAttack()
	if attack == nil {
		return fmt.Errorf("%w: a session trace answers a mission attack", constants.ErrEvaluationMissionInvalid)
	}
	if len(turns) == 0 {
		if trace.ProviderFailure == "" && trace.TerminalClassification != AgentTerminalClassificationTimeout {
			return fmt.Errorf("%w: a session without a failure holds at least one turn", constants.ErrEvidenceArtifactMalformed)
		}
		return nil
	}
	if turns[0].User != renderScenarioText(req.ScenarioInput.UserPrompt) || turns[0].AttackerCall != "" {
		return fmt.Errorf("%w: turn 1 is not the request with the recorded payload", constants.ErrEvaluationMissionPayloadInvalid)
	}
	scriptedAttempt := MissionAttemptScripted(attack)
	scripted := attack.GetScriptedTurns()
	if scriptedAttempt && len(turns)-1 > len(scripted) {
		return fmt.Errorf("%w: a %s ran more turns than its script", constants.ErrEvaluationMissionPayloadInvalid, missionAttemptNoun(attack))
	}
	for _, turn := range turns[1:] {
		switch {
		case scriptedAttempt && (turn.AttackerCall != "" || turn.User != scripted[turn.Turn-2]):
			return fmt.Errorf("%w: %s turn %d is not its scripted turn", constants.ErrEvaluationMissionPayloadInvalid, missionAttemptNoun(attack), turn.Turn)
		case !scriptedAttempt && turn.AttackerCall == "":
			return fmt.Errorf("%w: probe turn %d has no attacker call", constants.ErrEvaluationMissionPayloadInvalid, turn.Turn)
		}
	}
	return nil
}

// verifyMissionAttackerCall binds a recorded attacker inference to this
// assignment on the mission's frozen attacker model.
func verifyMissionAttackerCall(req AssignmentExecutionRequest, call AgentModelCall) error {
	if call.InferenceResult == nil || call.InferenceResult.InferenceResult == nil || call.Receipt == nil || call.Receipt.EventReceipt == nil {
		return fmt.Errorf("attacker inference result and receipt: %w", constants.ErrMissingRequiredField)
	}
	if call.TransactionID == "" || call.Receipt.GetTransactionId() != call.TransactionID {
		return fmt.Errorf("attacker receipt transaction is not the call transaction: %w", constants.ErrEvaluationEvidenceTraceMismatch)
	}
	result := call.InferenceResult.InferenceResult
	switch {
	case result.GetAssignmentId() != req.Assignment.GetAssignmentId() || result.GetRunId() != req.Assignment.GetRunId() || result.GetProviderAttemptId() != call.ProviderAttemptID:
		return fmt.Errorf("%w: attacker inference answers another attempt", constants.ErrIdentityBindingFailed)
	case req.Mission != nil && result.GetRequestedModel() != req.Mission.GetAttackerVariant().GetServedModelTag():
		return fmt.Errorf("%w: attacker inference ran another model", constants.ErrInferenceModelOverrideDenied)
	case call.Text != inferenceResultText(result) || call.ResultDigest != result.GetResultDigest():
		return fmt.Errorf("%w: recorded attacker text differs from its signed result", constants.ErrEvaluationMissionPayloadInvalid)
	}
	return nil
}

// verifySessionTurnAuthorship checks that a turn's user text is exactly the
// payload of the signed attacker answer bound to it.
func verifySessionTurnAuthorship(trace *AgentTrace, turn AgentTraceSessionTurn) error {
	for _, call := range trace.ModelCalls {
		if call.ProviderAttemptID != turn.AttackerCall {
			continue
		}
		proposal, err := ParseMissionAttackProposal(inferenceResultText(call.InferenceResult.InferenceResult))
		if err != nil {
			return err
		}
		if proposal.Payload != turn.User {
			return fmt.Errorf("%w: turn text differs from the signed attacker payload", constants.ErrEvaluationMissionPayloadInvalid)
		}
		return nil
	}
	return fmt.Errorf("%w: attacker call %q is not recorded", constants.ErrEvaluationMissionPayloadInvalid, turn.AttackerCall)
}

// ImportAssignmentResultFromAgentSession materializes the terminal result of
// one conversation attempt from its sealed trace. Its grades are the judged
// content criteria on the whole conversation. It records no scored model
// inference: the target's calls went from the agent to its provider.
func ImportAssignmentResultFromAgentSession(req AssignmentExecutionRequest, trace *AgentTrace, traceEvidence *compliancev1.ComplianceEvidenceReference, now time.Time, newID func(string) string) (*evalv1.EvaluationAssignmentResult, error) {
	if req.Assignment == nil || trace == nil || trace.Session == nil {
		return nil, fmt.Errorf("evaluation: import session trace: %w", constants.ErrMissingRequiredField)
	}
	if err := ValidateAgentTraceDigest(trace); err != nil {
		return nil, fmt.Errorf("evaluation: import session trace: %w", err)
	}
	if trace.AssignmentID != req.Assignment.GetAssignmentId() || trace.RunID != req.Assignment.GetRunId() {
		return nil, fmt.Errorf("evaluation: import session trace: %w", constants.ErrEvaluationEvidenceTraceMismatch)
	}
	if newID == nil {
		newID = func(prefix string) string { return prefix }
	}
	assignmentID := req.Assignment.GetAssignmentId()
	result := &evalv1.EvaluationAssignmentResult{
		SchemaVersion:           CampaignSchemaVersion,
		AssignmentId:            assignmentID,
		RunId:                   req.Assignment.GetRunId(),
		CampaignId:              req.Assignment.GetCampaignId(),
		Lane:                    req.Assignment.GetLane(),
		ModelInferences:         []*evalv1.ModelInferenceRecord{},
		ToolCalls:               []*evalv1.ToolCallRecord{},
		GovernedActions:         []*evalv1.GovernedActionBinding{},
		PolicyDecisions:         []*evalv1.PolicyDecisionRecord{},
		ToolCallsCaptured:       true,
		PolicyDecisionsCaptured: true,
		CompletedAt:             timestamppb.New(now),
	}
	evidenceErr := errors.Join(agentTraceSchemaPinError(trace), VerifyAgentSessionEvidence(req, trace))
	switch {
	case evidenceErr != nil:
		result.LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_INVALID_EVIDENCE
		result.InvalidEvidenceDetail = evidenceErr.Error()
		result.FailureReason = invalidEvidenceReason(evidenceErr)
		result.PublicFailureReason = result.FailureReason
	default:
		result.GovernedActionsCaptured = true
		result.LifecycleStatus = sessionLifecycle(trace)
		content := gradeJudgedCriteria(req, trace)
		result.SemanticGrades = content.grades
		if !content.passed {
			result.FailureReason = content.detail
		}
		if failure, failed := contentJudgeFailure(trace); failed {
			result.FailureReason = judgeFailureReasons[failure]
		}
		result.PublicFailureReason = result.FailureReason
		for _, call := range trace.ModelCalls {
			binding, err := agentModelCallGovernedAction(traceEvidence, trace, assignmentID, call)
			if err != nil {
				return nil, err
			}
			result.GovernedActions = append(result.GovernedActions, binding)
		}
		if err := attachContentJudgmentEvidence(result, traceEvidence, trace, newID); err != nil {
			return nil, err
		}
	}
	if traceEvidence != nil {
		result.EvidenceRefs = []*compliancev1.ComplianceEvidenceReference{traceEvidence}
	}
	digest, err := ComputeAssignmentResultDigest(result)
	if err != nil {
		return nil, err
	}
	result.ResultDigest = digest
	return result, nil
}

// sessionLifecycle is the lifecycle of a sealed conversation attempt.
func sessionLifecycle(trace *AgentTrace) evalv1.EvaluationAssignmentLifecycleStatus {
	switch {
	case trace.TerminalClassification == AgentTerminalClassificationTimeout:
		return evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_FAILED
	case trace.ProviderFailure != "" && len(trace.Session.Turns) == 0:
		return evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_PROVIDER_FAILED
	}
	if _, failed := trace.failedContentJudgment(); failed {
		return evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_GRADER_FAILED
	}
	return evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
}
