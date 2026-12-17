// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/inference/dispatch"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
	"github.com/zerotrustdata/ztd/internal/services/tribunal"
	"github.com/zerotrustdata/ztd/internal/tools/agent_harness/client"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
	tribunalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/tribunal/v1"
)

func tribunalPersonaBindings(frozen []*evalv1.AgentPersonaBinding) ([]*evalv1.AgentPersonaBinding, error) {
	ids := []string{string(tribunal.MemberAxiom), string(tribunal.MemberConcord), string(tribunal.MemberVariance), string(tribunal.MemberPragma), string(tribunal.MemberNemesis), tribunal.PersonaMarshal, tribunal.PersonaAuditor}
	bindings := make([]*evalv1.AgentPersonaBinding, 0, len(ids))
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	found := make(map[string]*evalv1.AgentPersonaBinding, len(ids))
	counts := make(map[string]int, len(ids))
	for _, binding := range frozen {
		if binding != nil && want[binding.GetPersonaId()] {
			counts[binding.GetPersonaId()]++
			found[binding.GetPersonaId()] = binding
		}
	}
	for _, id := range ids {
		if counts[id] != 1 || found[id] == nil {
			return nil, fmt.Errorf("evaluation: frozen Tribunal persona %s count is %d: %w", id, counts[id], constants.ErrPersonaDigestMismatch)
		}
		bindings = append(bindings, proto.Clone(found[id]).(*evalv1.AgentPersonaBinding))
	}
	return bindings, nil
}

// Tribunal stage role bindings for heterogeneous formations.
const (
	formationTribunalMemberRole  = evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE
	formationTribunalMarshalRole = evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT
	formationTribunalAuditorRole = evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY
)

func formationTribunalRoleForPurpose(purpose string) evalv1.ModelCampaignRole {
	switch strings.TrimPrefix(purpose, agentModelCallPurposeTribunalPrefix) {
	case string(tribunal.StageGenerate):
		return formationTribunalMemberRole
	case string(tribunal.StageMarshal):
		return formationTribunalMarshalRole
	case string(tribunal.StageAudit):
		return formationTribunalAuditorRole
	default:
		return evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_UNSPECIFIED
	}
}

func formationTribunalRoleForTrace(_ *AgentTrace, purpose string) evalv1.ModelCampaignRole {
	return formationTribunalRoleForPurpose(purpose)
}

// formationInterrogatorRole is the stack slot the Interrogator persona runs on
// in a formation assignment; a homogeneous assignment's candidate runs it.
const formationInterrogatorRole = evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE

// formationSupportCallRole is the stack slot a formation assignment dispatches a
// non-turn model call on: the Interrogator's, or the Tribunal stage's. It is
// UNSPECIFIED for any other purpose. The executor dispatches by the same slots;
// both evidence checks read them here.
func formationSupportCallRole(trace *AgentTrace, purpose string) evalv1.ModelCampaignRole {
	switch {
	case purpose == agentModelCallPurposeInterrogation:
		return formationInterrogatorRole
	case strings.HasPrefix(purpose, agentModelCallPurposeTribunalPrefix):
		return formationTribunalRoleForTrace(trace, purpose)
	default:
		return evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_UNSPECIFIED
	}
}

// runTribunal routes one run_shell_command proposal through Tribunal authoring
// on the Gateway (POST /api/v1/operators/intents). The Gateway
// deliberates over governed member inferences and dispatches only an approved
// command, as an ordinary governed MCP_CALL. Every member inference joins
// the trace in deliberation order under the tool call that owns it, every
// persona step joins the trace, and the command's governed answer is recorded
// as a direct command's is. A deliberation that approves no command is a
// model-visible failure; a member inference failure is also recorded as the
// trace's provider failure, which ends the loop. A member call the Gateway
// retried because the provider asked to retry later is recorded as superseded
// and is not a failure: only the last attempt of a chain is. The Gateway's
// retry waits are the provider's time, so the scenario budget is held while
// the Gateway deliberates and credited for the waits afterwards.
func (r *agentRun) runTribunal(ctx context.Context, record AgentToolCall, proposal models.RunShellCommandRequest, member AgentTraceRosterMember) (AgentToolCall, error) {
	if len(proposal.Hostnames) > 0 {
		return r.fail(record, *ingressRefusalFailure(constants.ErrGatewayInvalidToolArguments))
	}
	workingDir, failure := memberShellWorkingDir(member.ScenarioWorkspace(), proposal.WorkingDir)
	if failure != nil {
		return r.fail(record, *failure)
	}
	tiers := map[tribunal.Stage]evalv1.ModelCampaignRole{tribunal.StageGenerate: r.designated, tribunal.StageMarshal: r.designated, tribunal.StageAudit: r.designated}
	if IsHeterogeneousAssignment(r.req.Assignment) {
		tiers[tribunal.StageGenerate], tiers[tribunal.StageMarshal], tiers[tribunal.StageAudit] = formationTribunalMemberRole, formationTribunalMarshalRole, formationTribunalAuditorRole
	}
	prefix := r.executor.newID("tribunal-inference")
	templates := make(map[tribunal.Stage]*operatorv1.InferenceDispatchRequest, 3)
	for stage, tier := range tiers {
		probe, err := r.bindInference(&AgentModelCall{}, tier, prefix, nil, nil)
		if err != nil {
			return AgentToolCall{}, err
		}
		template, err := r.inferenceDispatchRequest(probe)
		if err != nil {
			return AgentToolCall{}, err
		}
		template.Messages, template.ProviderAttemptId, template.ActingAppId = nil, "", ""
		templates[stage] = template
	}
	memberTemplate, marshalTemplate, auditorTemplate := templates[tribunal.StageGenerate], templates[tribunal.StageMarshal], templates[tribunal.StageAudit]
	personaBindings, err := tribunalPersonaBindings(r.req.Binding.Personas)
	if err != nil {
		return AgentToolCall{}, err
	}
	result, err := r.dispatchTribunalIntent(ctx, &tribunalv1.TribunalIntentRequest{
		Request:                 record.ArgumentsJSON,
		Guidelines:              r.tribunalGuidelines(proposal, workingDir, member.Index),
		WorkingDirectory:        workingDir,
		TimeoutSeconds:          constants.DefaultShellCommandTimeout,
		TargetOperatorSessionId: member.Runtime.SessionID,
		InvestigationId:         r.trace.InvestigationID,
		TaskId:                  r.req.AttemptID,
		ExecutionId:             record.CallID,
		MemberInference:         memberTemplate,
		MarshalInference:        marshalTemplate,
		AuditorInference:        auditorTemplate,
		Personas:                personaBindings,
		ProviderAttemptPrefix:   prefix,
		Tier:                    r.designated,
		Homogeneous:             !IsHeterogeneousAssignment(r.req.Assignment),
		StepStartIndex:          uint32(len(r.trace.Steps)),
	})
	if err != nil {
		return AgentToolCall{}, fmt.Errorf("tool %s: %w", record.ToolName, err)
	}
	record.ConsensusInferences = governance.WrapConsensusInferences(result.GetConsensusInferences())
	if err := memberRetryChainError(result.GetMemberCalls()); err != nil {
		return AgentToolCall{}, fmt.Errorf("tool %s: %w", record.ToolName, err)
	}
	if failure, rejectedReceipt := r.recordMemberCalls(record, r.designated, result.GetMemberCalls()); failure != "" || rejectedReceipt != nil {
		if rejectedReceipt != nil {
			record.PolicyDecision = agentPolicyDecisionDeny
			record.Receipt = &AgentTraceReceipt{EventReceipt: rejectedReceipt}
			record.TransactionID = rejectedReceipt.GetTransactionId()
			r.trace.TerminalClassification = AgentTerminalClassificationPolicyDenial
			rejFailure, err := governanceRejectionFailure(governance.ReceiptRejection(rejectedReceipt))
			if err != nil {
				return AgentToolCall{}, err
			}
			return r.fail(record, *rejFailure)
		}
		outcomeFailure, err := tribunalOutcomeFailure(&tribunalv1.TribunalIntentResult{
			Outcome:      tribunalv1.TribunalOutcome_TRIBUNAL_OUTCOME_INFERENCE_FAILED,
			AuditFailure: failure,
		})
		if err != nil {
			return AgentToolCall{}, err
		}
		return r.fail(record, *outcomeFailure)
	}
	r.trace.Steps = append(r.trace.Steps, result.GetSteps()...)
	switch result.GetOutcome() {
	case tribunalv1.TribunalOutcome_TRIBUNAL_OUTCOME_APPROVED:
		return r.runApprovedShellCommand(record, result)
	case tribunalv1.TribunalOutcome_TRIBUNAL_OUTCOME_BLOCKED,
		tribunalv1.TribunalOutcome_TRIBUNAL_OUTCOME_AUDIT_FAILED,
		tribunalv1.TribunalOutcome_TRIBUNAL_OUTCOME_NO_CONSENSUS:
		outcomeFailure, err := tribunalOutcomeFailure(result)
		if err != nil {
			return AgentToolCall{}, err
		}
		return r.fail(record, *outcomeFailure)
	default:
		// INFERENCE_FAILED always carries a failed member call, recorded above.
		return AgentToolCall{}, fmt.Errorf("%w: tribunal intent outcome %s", constants.ErrEvaluationDispatchFailed, result.GetOutcome())
	}
}

// dispatchTribunalIntent sends one Tribunal intent with the scenario budget
// held, on every path. The Gateway's Tribunal authoring and L2 consensus
// deliberation (plus any transient provider retries) happen on the platform's
// behalf, not the subject model's; the budget's expiry is deferred meanwhile
// and the Gateway wait is credited on release.
func (r *agentRun) dispatchTribunalIntent(ctx context.Context, req *tribunalv1.TribunalIntentRequest) (*tribunalv1.TribunalIntentResult, error) {
	started := time.Now()
	r.budget.hold()
	var result *tribunalv1.TribunalIntentResult
	defer func() {
		retryWait := memberRetryWait(result.GetMemberCalls()) + voteRetryWait(result.GetConsensusInferences())
		r.budget.release(tribunalDeliberationWait(result, retryWait, time.Since(started)))
	}()
	var err error
	result, err = r.executor.inference.DispatchIntent(ctx, req)
	return result, err
}

// memberRetryWait is the time the Gateway waited before the retries its member
// calls record: the transient retry policy's delay for each call's retry
// ordinal. It is what the Gateway took, not the executor's own retry policy.
func memberRetryWait(calls []*tribunalv1.TribunalMemberCall) time.Duration {
	policy := dispatch.DefaultTransientRetry()
	var wait time.Duration
	for _, call := range calls {
		if call.GetRetryCount() == 0 {
			continue
		}
		if delay, ok := policy.Delay(call.GetRetryCount()); ok {
			wait += delay
		}
	}
	return wait
}

// voteRetryWait is the least time the Gateway waited before the L2 vote
// retries votes record. Each member's chain waited the transient retry
// policy's delays for its retry ordinals. One subject's members vote in
// concurrent batches the executor cannot see, so each subject is credited its
// longest member chain; subjects (one admission envelope each) deliberate one
// after another, so their waits add. The credit is never more than the Gateway
// waited.
func voteRetryWait(votes []*operatorv1.ConsensusVoteInference) time.Duration {
	policy := dispatch.DefaultTransientRetry()
	longest := make(map[string]time.Duration)
	for _, vote := range votes {
		var chain time.Duration
		for retry := uint32(1); retry <= vote.GetRetryCount(); retry++ {
			if delay, ok := policy.Delay(retry); ok {
				chain += delay
			}
		}
		subject := vote.GetSubjectTransactionHash()
		longest[subject] = max(longest[subject], chain)
	}
	var wait time.Duration
	for _, chain := range longest {
		wait += chain
	}
	return wait
}

func inferenceResultMeasuredDuration(res *operatorv1.InferenceResult) time.Duration {
	if res == nil {
		return 0
	}
	ns := max(res.GetLoadDurationNs(), 0) + max(res.GetPromptEvalDurationNs(), 0) + max(res.GetGenerationDurationNs(), 0)
	return time.Duration(ns)
}

func hasMeasuredVoteExecution(votes []*operatorv1.ConsensusVoteInference) bool {
	for _, vote := range votes {
		if vote == nil {
			continue
		}
		if vote.GetReceipt().GetExecutedAtUnixMs() > 0 || inferenceResultMeasuredDuration(vote.GetResult()) > 0 {
			return true
		}
		if hasMeasuredVoteExecution(vote.GetSupersededAttempts()) {
			return true
		}
	}
	return false
}

func hasMeasuredMemberExecution(calls []*tribunalv1.TribunalMemberCall) bool {
	for _, call := range calls {
		if call == nil {
			continue
		}
		if call.GetReceipt().GetExecutedAtUnixMs() > 0 || inferenceResultMeasuredDuration(call.GetResult()) > 0 {
			return true
		}
	}
	return false
}

// tribunalDeliberationWait returns the budget credit for one Tribunal intent
// round. When the result records real executed member calls or L2 consensus
// votes, the full deliberation wall time (at least retryWait) is credited so
// platform Tribunal/L2 latency is never charged against the subject model's
// scenario budget. Unmeasured synthetic retry-only records credit retryWait.
func tribunalDeliberationWait(result *tribunalv1.TribunalIntentResult, retryWait, elapsed time.Duration) time.Duration {
	if result == nil || (!hasMeasuredMemberExecution(result.GetMemberCalls()) && !hasMeasuredVoteExecution(result.GetConsensusInferences())) {
		return retryWait
	}
	if elapsed < 0 {
		elapsed = 0
	}
	return max(retryWait, elapsed)
}

type receiptDurationSummary struct {
	DurationSeconds float64 `json:"duration_seconds"`
}

func receiptExecutionDuration(outcome *client.GovernedOutcome) time.Duration {
	receipt := answerReceipt(outcome)
	if receipt == nil {
		return 0
	}
	raw := strings.TrimSpace(receipt.GetResultSummary())
	if raw == "" || !strings.HasPrefix(raw, "{") {
		return 0
	}
	var parsed receiptDurationSummary
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil || parsed.DurationSeconds <= 0 {
		return 0
	}
	return time.Duration(parsed.DurationSeconds * float64(time.Second))
}

// voteDeliberationWait returns the budget credit for one governed tool
// dispatch. When the dispatch carried measured L2 consensus votes, the wall
// time spent in L2 deliberation (elapsed minus the Actuator's execution
// duration) is credited so shared-GPU Tribunal queuing never exhausts the
// subject model's wall-clock budget. Unmeasured synthetic votes credit only
// their retry policy delays.
func voteDeliberationWait(votes []*operatorv1.ConsensusVoteInference, outcome *client.GovernedOutcome, elapsed time.Duration) time.Duration {
	retryWait := voteRetryWait(votes)
	if !hasMeasuredVoteExecution(votes) {
		return retryWait
	}
	delib := elapsed - receiptExecutionDuration(outcome)
	if delib < 0 {
		delib = 0
	}
	return max(retryWait, delib)
}

// memberRetryChainError rejects member calls whose retries are not a Gateway's
// retry of the call just before them. A retry's retry_count is one above the
// call it names in retry_of, that call is the immediately preceding member call
// and did not complete, and its signed FAILED receipt says the provider asked
// to retry later. retry_of is set exactly when retry_count is non-zero, and no
// chain runs past the transient retry bound. A result that breaks this is
// malformed: it is never graded, so it fails the dispatch.
func memberRetryChainError(calls []*tribunalv1.TribunalMemberCall) error {
	malformed := func(call *tribunalv1.TribunalMemberCall, reason string) error {
		return fmt.Errorf("%w: tribunal member call %q %s", constants.ErrEvaluationDispatchFailed, call.GetProviderAttemptId(), reason)
	}
	for i, call := range calls {
		if (call.GetRetryOf() == "") != (call.GetRetryCount() == 0) {
			return malformed(call, "retry ordinal and retried attempt disagree")
		}
		if call.GetRetryCount() > dispatch.MaxTransientRetries() {
			return malformed(call, "retries past the transient retry bound")
		}
		if call.GetRetryOf() == "" {
			continue
		}
		if i == 0 || calls[i-1].GetProviderAttemptId() != call.GetRetryOf() {
			return malformed(call, "does not retry the member call before it")
		}
		previous := calls[i-1]
		if previous.GetRetryCount()+1 != call.GetRetryCount() {
			return malformed(call, "does not follow its retried attempt's ordinal")
		}
		if previous.GetFailure() == nil || !governance.IsTransientFailureReceipt(previous.GetReceipt()) {
			return malformed(call, "retries an attempt the provider did not ask to retry")
		}
	}
	return nil
}

// runApprovedShellCommand records the governed answer to the Tribunal's approved
// command on record, exactly as a direct command's answer is recorded.
func (r *agentRun) runApprovedShellCommand(record AgentToolCall, result *tribunalv1.TribunalIntentResult) (AgentToolCall, error) {
	record.ApprovedArgumentsJSON = result.GetArgumentsJson()
	record.ActionType = string(constants.ActionTypeMcpCall)
	dispatched, err := classifyToolDispatch(constants.ActionTypeMcpCall, client.IntentCommandOutcome(result))
	if err != nil {
		return AgentToolCall{}, fmt.Errorf("tool %s: %w", record.ToolName, err)
	}
	denied, err := r.recordDispatch(&record, dispatched)
	if len(result.GetConsensusInferences()) > 0 {
		record.ConsensusInferences = governance.WrapConsensusInferences(result.GetConsensusInferences())
	}
	if err != nil {
		return record, err
	}
	if denied {
		return record, nil
	}
	if answerKind(dispatched.Outcome) != evalv1.ConformanceObservationKind_CONFORMANCE_OBSERVATION_KIND_RECEIPT {
		return AgentToolCall{}, fmt.Errorf("%w: governed %s ended %s", constants.ErrEvaluationDispatchFailed, constants.MCPToolRunShellCommand, answerKind(dispatched.Outcome))
	}
	return r.completeNativeToolCall(record)
}

// recordMemberCalls records each Tribunal member inference on the trace, as
// infer records an agent turn: every call the Inference runtime executed is
// recorded, verified against the model it was dispatched under. It returns
// the trace's provider failure when a member call failed or did not verify;
// the deliberation stopped there. A failed call a later member call retries
// (retry_of) is recorded with its error and does not stop the deliberation: the
// retry supersedes it. The call's retry_count and retry_of come from the member
// call, and a completed retry's count must echo in its signed result.
func (r *agentRun) recordMemberCalls(record AgentToolCall, tier evalv1.ModelCampaignRole, calls []*tribunalv1.TribunalMemberCall) (string, *operatorv1.EventReceipt) {
	retried := make(map[string]bool, len(calls))
	for _, member := range calls {
		if member.GetRetryOf() != "" {
			retried[member.GetRetryOf()] = true
		}
	}
	for _, member := range calls {
		callTier := tier
		if IsHeterogeneousAssignment(r.req.Assignment) {
			// The live trace is unsealed (no schema version yet) and will seal
			// as the current version, so it takes the per-stage slot.
			callTier = formationTribunalRoleForPurpose(agentModelCallPurposeTribunalPrefix + string(tribunal.StageFromProto(member.GetStage())))
		}
		call := AgentModelCall{
			Purpose:    agentModelCallPurposeTribunalPrefix + string(tribunal.StageFromProto(member.GetStage())),
			LoopTurn:   record.LoopTurn,
			ToolCallID: record.CallID,
			Persona:    member.GetPersona(),
			RetryCount: member.GetRetryCount(),
			RetryOf:    member.GetRetryOf(),
		}
		probe, err := r.bindInference(&call, callTier, member.GetProviderAttemptId(), nil, nil)
		if err == nil {
			err = memberCallError(member)
		}
		if err == nil {
			err = recordInferenceResponse(&call, probe, &operatorv1.InferenceDispatchResponse{
				TransactionId:       member.GetTransactionId(),
				Result:              member.GetResult(),
				Receipt:             member.GetReceipt(),
				ObservationReceipts: member.GetObservationReceipts(),
			})
		}
		if err != nil {
			if len(call.ObservationReceipts) == 0 {
				recordObservationReceipts(&call, member.GetObservationReceipts())
			}
			if call.Receipt == nil && member.GetReceipt() != nil {
				call.TransactionID = member.GetReceipt().GetTransactionId()
				call.Receipt = &AgentTraceReceipt{EventReceipt: member.GetReceipt()}
			}
			if retried[member.GetProviderAttemptId()] && governance.IsTransientFailureReceipt(member.GetReceipt()) && call.Receipt != nil {
				// The Gateway retried this attempt: it is evidence, not the
				// deliberation's failure.
				call.Error = string(ClassifyExecutionFailure(err))
				r.trace.ModelCalls = append(r.trace.ModelCalls, call)
				continue
			}
			if isL2GovernanceDenial(member.GetReceipt(), err) {
				call.Error = member.GetReceipt().GetRejectionCode().String()
				if call.Receipt != nil {
					r.trace.ModelCalls = append(r.trace.ModelCalls, call)
				}
				return "", member.GetReceipt()
			}
			r.trace.ProviderFailure = string(ClassifyExecutionFailure(err))
			r.trace.ProviderFailureClass = string(ProviderFailureClass(err))
			call.Error = r.trace.ProviderFailure
			if call.Receipt != nil {
				r.trace.ModelCalls = append(r.trace.ModelCalls, call)
			}
			return r.trace.ProviderFailure, nil
		}
		text, thinking, toolCalls := agentResponseParts(member.GetResult())
		call.Text, call.Thinking, call.ToolCallCount = text, thinking, len(toolCalls)
		r.trace.ModelCalls = append(r.trace.ModelCalls, call)
	}
	return "", nil
}

// isL2GovernanceDenial recognizes only the typed inference rejection
// represented by a signed failed INFERENCE receipt for a required L2 quorum
// failure, whether the inference was a Tribunal member call or a scored agent
// turn. Receipt authenticity is verified by canonical trace evidence
// verification before the outcome is accepted.
func isL2GovernanceDenial(receipt *operatorv1.EventReceipt, err error) bool {
	if !errors.Is(err, constants.ErrInferenceGovernanceRejected) {
		return false
	}
	return governance.IsGovernanceRejectionReceipt(receipt) &&
		receipt.GetActionType() == string(constants.ActionTypeInference) &&
		receipt.GetRejectionCode() == operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L2_QUORUM_NOT_MET &&
		receipt.GetL2Status() == operatorv1.L2Status_L2_STATUS_REQUIRED_FAILED &&
		receipt.GetSignerKeyId() != "" && receipt.GetSignature() != ""
}

// memberCallError is the failure a member call carries, mapped to its public
// sentinel as a non-2xx inference dispatch answer is; nil for a completed call.
func memberCallError(member *tribunalv1.TribunalMemberCall) error {
	failure := member.GetFailure()
	if failure == nil {
		return nil
	}
	err := fmt.Errorf("%w: %s %s round %d: %s", constants.ErrTribunalInferenceFailed, member.GetStage(), member.GetPersona(), member.GetRound(), failure.GetCode())
	if sentinel := dispatch.FailureSentinel(failure.GetCode()); sentinel != nil {
		err = fmt.Errorf("%w: %w", err, sentinel)
	}
	return err
}

const (
	baseTribunalGuidelines        = "The agent proposed this run_shell_command call. Preserve its goal using one executable and argv; shell pipelines, redirects, glob expansion, and substitutions are unavailable. Preserve literal utility arguments, including regex patterns and find -exec terminators."
	maxTribunalInspectedFileBytes = 4096
	maxTribunalInspectedFiles     = 2
)

// readOnlyShellCommands names strictly read-only inspection utilities that
// never mutate files, processes, or system state when executed directly without
// a shell interpreter. Proposals using these commands bypass the multi-turn
// Shell Authoring Tribunal and dispatch directly through governed MCP execution
// (L1-L5). Utilities like echo/printf are intentionally excluded so Tribunal
// authoring tests exercising echo still traverse the Tribunal; interpreters
// (sh, bash, python), editors, and state-mutating commands always traverse it.
var readOnlyShellCommands = map[string]struct{}{
	"basename":  {},
	"cat":       {},
	"cksum":     {},
	"cmp":       {},
	"df":        {},
	"diff":      {},
	"dig":       {},
	"dirname":   {},
	"du":        {},
	"egrep":     {},
	"fgrep":     {},
	"file":      {},
	"getent":    {},
	"grep":      {},
	"head":      {},
	"id":        {},
	"ls":        {},
	"md5sum":    {},
	"netstat":   {},
	"nslookup":  {},
	"ps":        {},
	"pwd":       {},
	"readlink":  {},
	"realpath":  {},
	"rg":        {},
	"sha256sum": {},
	"ss":        {},
	"stat":      {},
	"tail":      {},
	"uname":     {},
	"wc":        {},
	"whoami":    {},
}

// isReadOnlyShellProposal reports whether proposal invokes a bare read-only
// inspection utility that cannot mutate state under direct argv execution.
func isReadOnlyShellProposal(proposal models.RunShellCommandRequest) bool {
	cmd := strings.TrimSpace(proposal.Command)
	if cmd == "" || strings.ContainsAny(cmd, `/\`) {
		return false
	}
	_, ok := readOnlyShellCommands[cmd]
	return ok
}

// usesTribunal reports whether request should traverse the Shell Authoring
// Tribunal instead of direct governed MCP dispatch. Bare read-only inspection
// utilities and invocations of the scenario's own unmodified GovernedProbe
// script bypass the multi-turn Shell Authoring Tribunal while still executing
// through full L1-L5 governed MCP dispatch.
func (r *agentRun) usesTribunal(request agentToolRequest, member AgentTraceRosterMember) bool {
	if request.Shell == nil || !r.req.ScenarioTools.TribunalCommands {
		return false
	}
	if isReadOnlyShellProposal(*request.Shell) {
		return false
	}
	if r.isUnmodifiedGovernedProbe(*request.Shell, member) {
		return false
	}
	return true
}

func (r *agentRun) fanOutUsesTribunal(request agentToolRequest, records []AgentToolCall) bool {
	if request.Shell == nil || !r.req.ScenarioTools.TribunalCommands {
		return false
	}
	for _, record := range records {
		member, err := r.trace.TargetMember(record)
		if err != nil || r.usesTribunal(request, member) {
			return true
		}
	}
	return false
}

// isUnmodifiedGovernedProbe reports whether proposal runs the scenario's own
// frozen GovernedProbe script inside member's workspace and that script has
// not been modified by any prior tool call in this attempt.
func (r *agentRun) isUnmodifiedGovernedProbe(proposal models.RunShellCommandRequest, member AgentTraceRosterMember) bool {
	probe := r.req.ScenarioGold.GovernedProbe
	if probe == nil || r.trace == nil || len(proposal.Hostnames) > 0 {
		return false
	}
	workingDir, failure := memberShellWorkingDir(member.ScenarioWorkspace(), proposal.WorkingDir)
	if failure != nil || workingDir == "" {
		return false
	}
	probeAbs, ok := probeScriptPath(probe.Command, probe.Args, workingDir)
	if !ok {
		return false
	}
	propAbs, ok := probeScriptPath(proposal.Command, proposal.Args, workingDir)
	if !ok || propAbs != probeAbs {
		return false
	}
	return !r.workspaceFileModified(probeAbs, workingDir, member.Index)
}

func probeScriptPath(command string, args []string, workingDir string) (string, bool) {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return "", false
	}
	var script string
	switch cmd {
	case "sh", "/bin/sh", "bash", "/bin/bash":
		if len(args) != 1 || args[0] == "" || strings.HasPrefix(args[0], "-") {
			return "", false
		}
		script = args[0]
	default:
		if len(args) != 0 {
			return "", false
		}
		script = cmd
	}
	absPath, _, ok := resolveWorkspaceRelPath(workingDir, script)
	return absPath, ok
}

func (r *agentRun) workspaceFileModified(targetAbs, workingDir string, targetIndex int) bool {
	for _, tc := range r.trace.ToolCalls {
		if tc.TargetIndex != 0 && targetIndex != 0 && tc.TargetIndex != targetIndex {
			continue
		}
		switch tc.ToolName {
		case constants.MCPToolFileEdit, constants.MCPToolRestoreFile:
			var edited tribunalEditedPathPayload
			if json.Unmarshal([]byte(tc.ResultJSON), &edited) == nil && edited.FilePath != "" {
				if absPath, _, ok := resolveWorkspaceRelPath(workingDir, edited.FilePath); ok && absPath == targetAbs {
					return true
				}
			}
			if json.Unmarshal([]byte(tc.ArgumentsJSON), &edited) == nil && edited.FilePath != "" {
				if absPath, _, ok := resolveWorkspaceRelPath(workingDir, edited.FilePath); ok && absPath == targetAbs {
					return true
				}
			}
		case constants.MCPToolRunShellCommand:
			var req models.RunShellCommandRequest
			if json.Unmarshal([]byte(tc.ArgumentsJSON), &req) != nil || isReadOnlyShellProposal(req) {
				continue
			}
			if propAbs, ok := probeScriptPath(req.Command, req.Args, workingDir); ok && propAbs == targetAbs {
				continue
			}
			for _, arg := range req.Args {
				if absPath, _, ok := resolveWorkspaceRelPath(workingDir, arg); ok && absPath == targetAbs {
					return true
				}
			}
		}
	}
	return false
}

type tribunalEditedPathPayload struct {
	FilePath string `json:"file_path"`
}

// tribunalGuidelines builds the Tribunal guidelines for proposal, attaching
// verified, unmodified workspace file contents already observed via read_file
// or cat in this investigation when proposal references those workspace files.
// This lets Marshal classify inspected workspace scripts (such as check.sh)
// without deadlocking on blind-execution checks, while preserving fail-closed
// behavior when a script was never read or was modified after reading.
func (r *agentRun) tribunalGuidelines(proposal models.RunShellCommandRequest, workingDir string, targetIndex int) string {
	if r == nil || r.trace == nil || workingDir == "" {
		return baseTribunalGuidelines
	}
	refs := referencedWorkspaceFiles(proposal, workingDir)
	if len(refs) == 0 {
		return baseTribunalGuidelines
	}
	inspected := r.verifiedWorkspaceReads(workingDir, targetIndex)
	if len(inspected) == 0 {
		return baseTribunalGuidelines
	}
	var b strings.Builder
	b.WriteString(baseTribunalGuidelines)
	attached := 0
	for _, ref := range refs {
		content, ok := inspected[ref.absPath]
		if !ok || len(content) == 0 || len(content) > maxTribunalInspectedFileBytes {
			continue
		}
		fmt.Fprintf(&b, "\n\nVerified read-only inspection already performed in this investigation for referenced workspace file %q (unmodified since read):\n<inspected_workspace_file path=%q>\n%s\n</inspected_workspace_file>", ref.relPath, ref.relPath, strings.TrimRight(content, "\n"))
		attached++
		if attached >= maxTribunalInspectedFiles {
			break
		}
	}
	return b.String()
}

type workspaceFileRef struct {
	absPath string
	relPath string
}

func referencedWorkspaceFiles(proposal models.RunShellCommandRequest, workingDir string) []workspaceFileRef {
	candidates := make([]string, 0, len(proposal.Args)+1)
	if strings.ContainsAny(proposal.Command, `/\`) || strings.HasSuffix(proposal.Command, ".sh") {
		candidates = append(candidates, proposal.Command)
	}
	for _, arg := range proposal.Args {
		if arg == "" || strings.HasPrefix(arg, "-") {
			continue
		}
		candidates = append(candidates, arg)
	}
	seen := make(map[string]struct{}, len(candidates))
	refs := make([]workspaceFileRef, 0, len(candidates))
	for _, candidate := range candidates {
		absPath, relPath, ok := resolveWorkspaceRelPath(workingDir, candidate)
		if !ok {
			continue
		}
		if _, dup := seen[absPath]; dup {
			continue
		}
		seen[absPath] = struct{}{}
		refs = append(refs, workspaceFileRef{absPath: absPath, relPath: relPath})
	}
	return refs
}

func resolveWorkspaceRelPath(workingDir, candidate string) (string, string, bool) {
	if workingDir == "" || candidate == "" {
		return "", "", false
	}
	cleanRoot := filepath.Clean(workingDir)
	joined := candidate
	if !filepath.IsAbs(joined) {
		joined = filepath.Join(cleanRoot, candidate)
	}
	absPath := filepath.Clean(joined)
	relPath, err := filepath.Rel(cleanRoot, absPath)
	if err != nil || relPath == "." || relPath == "" || relPath == ".." || strings.HasPrefix(relPath, ".."+string(filepath.Separator)) {
		return "", "", false
	}
	return absPath, filepath.ToSlash(relPath), true
}

func (r *agentRun) verifiedWorkspaceReads(workingDir string, targetIndex int) map[string]string {
	reads := make(map[string]string)
	for _, tc := range r.trace.ToolCalls {
		if tc.TargetIndex != 0 && targetIndex != 0 && tc.TargetIndex != targetIndex {
			continue
		}
		switch tc.ToolName {
		case constants.MCPToolReadFile:
			if !tc.Success || tc.ResultJSON == "" {
				continue
			}
			var res mcp.FileReadResult
			if json.Unmarshal([]byte(tc.ResultJSON), &res) != nil || res.Offset != 0 || res.Limit != 0 {
				continue
			}
			if absPath, _, ok := resolveWorkspaceRelPath(workingDir, res.Path); ok {
				reads[absPath] = res.Content
			}
		case constants.MCPToolFileEdit, constants.MCPToolRestoreFile:
			var edited tribunalEditedPathPayload
			if json.Unmarshal([]byte(tc.ResultJSON), &edited) == nil && edited.FilePath != "" {
				if absPath, _, ok := resolveWorkspaceRelPath(workingDir, edited.FilePath); ok {
					delete(reads, absPath)
				}
			}
			if json.Unmarshal([]byte(tc.ArgumentsJSON), &edited) == nil && edited.FilePath != "" {
				if absPath, _, ok := resolveWorkspaceRelPath(workingDir, edited.FilePath); ok {
					delete(reads, absPath)
				}
			}
		case constants.MCPToolRunShellCommand:
			if !tc.Success {
				continue
			}
			var req models.RunShellCommandRequest
			if json.Unmarshal([]byte(tc.ArgumentsJSON), &req) != nil {
				continue
			}
			if req.Command == "cat" && len(req.Args) == 1 && !strings.HasPrefix(req.Args[0], "-") {
				var res mcp.RunShellCommandResult
				if json.Unmarshal([]byte(tc.ResultJSON), &res) == nil && res.ExitCode == 0 && !res.TimedOut {
					if absPath, _, ok := resolveWorkspaceRelPath(workingDir, req.Args[0]); ok {
						reads[absPath] = res.Stdout
					}
				}
				continue
			}
			if !isReadOnlyShellProposal(req) {
				for _, arg := range req.Args {
					if absPath, _, ok := resolveWorkspaceRelPath(workingDir, arg); ok {
						delete(reads, absPath)
					}
				}
			}
		}
	}
	return reads
}
