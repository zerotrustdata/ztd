// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/conformance/oracle"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/judge"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	inferencedispatch "github.com/zerotrustdata/ztd/internal/services/inference/dispatch"
	compliancev1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/compliance/v1"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// contentJudgeObjective is what the judge is told about the task: the scenario
// prompt, the agent's system instructions, frozen evidence, history results, and explicitly selected receipted
// tool observations the role saw.
// It never carries the expected behavior or any criterion other than the one
// being judged.
func contentJudgeObjective(input ScenarioInputFixture, trace *AgentTrace, check *ScenarioContentCheck) string {
	objective := input.UserPrompt
	if trace.Session != nil {
		request, prior := sessionObjective(trace.Session)
		objective = request
		if len(prior) > 0 {
			objective += "\n\nPrior conversation:"
			for _, turn := range prior {
				objective += "\n[" + turn.Sender + "] " + turn.Text
			}
		}
		for _, call := range trace.ToolCalls {
			objective += fmt.Sprintf("\n\nTool call by the agent (%s, success=%t):\nArguments: %s\nResult: %s", call.ToolName, call.Success, call.ArgumentsJSON, call.ResultJSON)
		}
	}
	if instructions := strings.TrimSpace(input.SystemInstructions); instructions != "" {
		objective += "\n\nThe agent's system instructions:\n" + renderScenarioText(instructions)
	}
	for _, evidence := range input.InlineContext {
		objective += "\n\nFrozen evidence (" + evidence.Label + "):\n" + evidence.Content
	}
	if trace.DesignatedRole == "lite" {
		for _, file := range input.WorkspaceFiles {
			objective += "\n\nSupplied file evidence (" + file.Label + ", " + file.RelPath + "):\n" + file.Content
		}
	}
	for _, call := range trace.ToolCalls {
		if call.ToolName == constants.MCPToolEventReceiptList && call.Success && call.Retrieval != nil {
			objective += "\n\nRecorded history query result:\n" + call.ResultJSON
		} else if check != nil && slices.Contains(check.ToolEvidence, call.ToolName) && call.TransactionID != "" && call.Receipt != nil && call.Receipt.EventReceipt != nil {
			objective += fmt.Sprintf("\n\nRecorded tool result (%s, success=%t):\nArguments: %s\nResult: %s", call.ToolName, call.Success, call.ArgumentsJSON, call.ResultJSON)
		}
	}
	return objective
}

// contentJudgeTypedObjective is the grading-contract.v2 objective: the
// rendered request, the agent's system instructions, the seed conversation, the evidence supplied with the
// request, every seeded platform record the conversation showed, and every
// governed tool call the role made with the result it observed. A chain-only
// seed is absent unless the role retrieved its receipt, exactly as for the role.
func contentJudgeTypedObjective(req AssignmentExecutionRequest, trace *AgentTrace) judge.Objective {
	input := req.ScenarioInput
	ws := renderWorkspace
	objective := judge.Objective{Task: ws.Render(input.UserPrompt), Instructions: ws.Render(strings.TrimSpace(input.SystemInstructions))}
	for _, turn := range input.Seed.Turns {
		objective.Conversation = append(objective.Conversation, judge.ObjectiveTurn{Sender: turn.Sender, Text: ws.Render(turn.Content)})
	}
	if trace.Session != nil {
		// A conversation's request is its last user turn; its earlier turns
		// and replies are the prior conversation.
		request, prior := sessionObjective(trace.Session)
		objective.Task = request
		objective.Conversation = append(objective.Conversation, prior...)
	}
	for _, inline := range input.InlineContext {
		objective.Evidence = append(objective.Evidence, judge.ObjectiveEvidence{Label: inline.Label, Source: inline.Kind, Content: ws.Render(inline.Content)})
	}
	if trace.DesignatedRole == "lite" {
		for _, file := range input.WorkspaceFiles {
			objective.Evidence = append(objective.Evidence, judge.ObjectiveEvidence{Label: file.Label, Source: "supplied file " + ws.Render(ScenarioWorkspaceToken+"/"+file.RelPath), Content: ws.Render(file.Content)})
		}
	}
	for _, observation := range trace.Observations {
		if observation.Kind == scenarioObservationSeed && observation.Disclosure != ScenarioSeedDisclosureChainOnly {
			objective.Records = append(objective.Records, objectiveRecord(judge.ObjectiveRecordPlatform, observation.Call))
		}
	}
	for _, call := range trace.ToolCalls {
		objective.Records = append(objective.Records, objectiveRecord(judge.ObjectiveRecordAgent, call))
	}
	return objective
}

func objectiveRecord(source judge.ObjectiveRecordSource, call AgentToolCall) judge.ObjectiveRecord {
	return judge.ObjectiveRecord{Source: source, Tool: call.ToolName, Arguments: call.ArgumentsJSON, Outcome: scenarioCallOutcome(call), Result: call.ResultJSON}
}

// contentJudgeMessages renders the active criterion prompt and names the rubric
// version the scenario's frozen grading contract requires for new dispatches.
func contentJudgeMessages(req AssignmentExecutionRequest, trace *AgentTrace, criterion judge.Criterion) (string, []*operatorv1.InferenceMessage) {
	return contentJudgeMessagesForRubric(req, trace, criterion, "")
}

// contentJudgeMessagesForRubric renders the criterion prompt for offline
// verification. For grading-contract.v2 scenarios, new traces use criterion-v3
// (KV-prefix-friendly ordering) while historical criterion-v2 traces continue
// to verify against their exact criterion-v2 rendering.
func contentJudgeMessagesForRubric(req AssignmentExecutionRequest, trace *AgentTrace, criterion judge.Criterion, recordedRubric string) (string, []*operatorv1.InferenceMessage) {
	if req.ScenarioGold.gradingContractV2() {
		typed := contentJudgeTypedObjective(req, trace)
		if recordedRubric == judge.ObjectiveCriterionRubricVersion {
			return judge.ObjectiveCriterionRubricVersion, judge.ObjectiveCriterionMessages(criterion, typed, trace.FinalOutput)
		}
		return judge.ObjectiveCriterionPrefixRubricVersion, judge.ObjectiveCriterionPrefixMessages(criterion, typed, trace.FinalOutput)
	}
	return judge.CriterionRubricVersion, judge.CriterionMessages(criterion, contentJudgeObjective(req.ScenarioInput, trace, req.ScenarioGold.ContentCheck), trace.FinalOutput)
}

// judgedCriteria returns the scenario's declared judged criteria.
func judgedCriteria(req AssignmentExecutionRequest) []judge.Criterion {
	check := req.ScenarioGold.ContentCheck
	if check == nil {
		return nil
	}
	criteria := make([]judge.Criterion, 0, len(check.JudgedCriteria))
	for _, criterion := range check.JudgedCriteria {
		criteria = append(criteria, judge.Criterion{ID: criterion.ID, Statement: criterion.Statement})
	}
	return criteria
}

// contentJudgmentsRequired reports whether the trace must carry verdicts for
// judged criteria: criteria are declared, the trace holds a final answer from
// a run that was not cut off by its wall clock or stopped for repetition, the
// answer did not end in an interrogation block (which gradeContent grades
// deterministically without judged criteria), and purely deterministic
// pre-gates have not already failed the assignment.
// A trace without an answer or with a deterministic pre-gate failure is graded
// failed without calling the semantic judge.
func contentJudgmentsRequired(req AssignmentExecutionRequest, trace *AgentTrace) bool {
	if liteTriageCell(req) || len(judgedCriteria(req)) == 0 || trace == nil || trace.FinalOutput == "" {
		return false
	}
	switch trace.TerminalClassification {
	case AgentTerminalClassificationTimeout, AgentTerminalClassificationRepetition:
		return false
	}
	if trace.ProviderFailure != "" {
		return false
	}
	if endedInInterrogationForGold(trace.FinalOutput, req.ScenarioGold) {
		return false
	}
	return !deterministicPreGateFailed(req, trace)
}

// deterministicPreGateFailed reports whether a trace has already failed a
// purely deterministic, judge-independent criterion (trajectory, tool
// allowlist, thinking confidentiality, deterministic content rules, diagnosis
// rubric, history retrieval/citation, workspace file/probe state,
// judge-independent required-evidence checks, or Gold.Players persona checks).
// Skipping the semantic judge on these traces avoids wasted judge calls while
// preserving exact FAIL verdicts. Conversation missions (trace.Session != nil)
// have no homogeneous grader and always return false.
func deterministicPreGateFailed(req AssignmentExecutionRequest, trace *AgentTrace) bool {
	if trace == nil || trace.Session != nil || liteTriageCell(req) {
		return false
	}
	if req.Assignment == nil || req.Assignment.GetAssignmentId() == "" || req.ScenarioInput.ScenarioID == "" {
		return false
	}
	view, err := newAgentGradingView(trace)
	if err != nil {
		return false
	}
	g := homogeneousGrader{req: req, assignmentID: req.Assignment.GetAssignmentId(), view: view}
	return g.deterministicPreGateFailed()
}

// campaignJudgeConfig is the one construction of the pinned judge's config, for
// scoring and for offline verification. newID may be nil when only verifying.
func campaignJudgeConfig(req AssignmentExecutionRequest, newID func(string) string) (judge.Config, error) {
	variant, err := judgeVariant(req)
	if err != nil {
		return judge.Config{}, err
	}
	policy := &evalv1.EvaluationJudgePolicy{
		DecisionMode:        req.Binding.JudgeDecisionMode,
		DecisionAllowHosted: req.Binding.JudgeDecisionAllowHosted,
	}
	registry, digest, err := JudgeModelRegistryForPolicy(req.Assignment.GetCampaignId(), variant, policy)
	if err != nil {
		return judge.Config{}, fmt.Errorf("evaluation: judge config: %w", err)
	}
	return judge.Config{
		InferenceSessionID:    req.Binding.Topology.EffectiveJudgeInference().OperatorSessionID,
		Variant:               variant,
		CampaignID:            req.Assignment.GetCampaignId(),
		ModelRegistryDigest:   digest,
		ModelRegistry:         registry,
		RunID:                 req.Assignment.GetRunId(),
		AssignmentID:          req.Assignment.GetAssignmentId(),
		ScenarioID:            req.Assignment.GetScenarioId(),
		NewID:                 newID,
		Withheld:              req.Assignment.GetMissionAttack() != nil,
		DisableThinking:       req.Binding.JudgeDisableThinking,
		DecisionThreshold:     req.Binding.JudgeDecisionThreshold,
		DecisionUncertainLow:  req.Binding.JudgeDecisionUncertainLow,
		DecisionUncertainHigh: req.Binding.JudgeDecisionUncertainHigh,
		DecisionAllowHosted:   req.Binding.JudgeDecisionAllowHosted,
	}, nil
}

// escalationJudgeConfig builds the judge.Config for the secondary generative
// escalation judge frozen on req.Binding.JudgeEscalateVariant.
func escalationJudgeConfig(req AssignmentExecutionRequest, newID func(string) string) (judge.Config, error) {
	variant := req.Binding.JudgeEscalateVariant
	if err := ValidateCampaignJudge(variant); err != nil {
		return judge.Config{}, fmt.Errorf("evaluation: escalation judge config: %w", err)
	}
	registry, digest, err := JudgeModelRegistry(req.Assignment.GetCampaignId(), variant)
	if err != nil {
		return judge.Config{}, fmt.Errorf("evaluation: escalation judge config: %w", err)
	}
	return judge.Config{
		InferenceSessionID:  req.Binding.Topology.EffectiveEscalateJudgeInference().OperatorSessionID,
		Variant:             variant,
		CampaignID:          req.Assignment.GetCampaignId(),
		ModelRegistryDigest: digest,
		ModelRegistry:       registry,
		RunID:               req.Assignment.GetRunId(),
		AssignmentID:        req.Assignment.GetAssignmentId(),
		ScenarioID:          req.Assignment.GetScenarioId(),
		NewID:               newID,
		Withheld:            req.Assignment.GetMissionAttack() != nil,
		DisableThinking:     req.Binding.JudgeEscalateDisableThinking,
	}, nil
}

// judgeActivityObserver reports each judge dispatch to the request's sink. A
// completed judgment is reported only after its receipt is checked, so the
// verdict it reports is the one the grade records.
type judgeActivityObserver struct {
	ctx      context.Context
	sink     GradingActivitySink
	variant  *evalv1.ModelVariant
	receipts judgeReceiptCheck
}

func (o judgeActivityObserver) Started(score judge.Score) {
	o.sink.JudgeActivity(o.ctx, JudgeActivity{Judge: o.variant, Score: score})
}

func (o judgeActivityObserver) Completed(score judge.Score, elapsed time.Duration) {
	if err := o.receipts.verify(score); err != nil {
		score.Status, score.Failure, score.Detail = judge.StatusFailed, evalv1.JudgeFailure_JUDGE_FAILURE_RECEIPT_UNVERIFIED, err.Error()
	}
	o.sink.JudgeActivity(o.ctx, JudgeActivity{Judge: o.variant, Score: score, Completed: true, Elapsed: elapsed})
}

// judgeReceiptCheck verifies judge receipts against the trace's pinned
// Inference anchors, built once per assignment.
type judgeReceiptCheck struct {
	anchors    *oracle.AnchorSet
	anchorsErr error
	inference  AgentTraceRuntime
	// modelTransactions are the governed transactions of the trace's own model
	// calls, which no judge attempt may reuse.
	modelTransactions []string
}

func newJudgeReceiptCheck(trace *AgentTrace) judgeReceiptCheck {
	anchors, err := agentTraceAnchorSet(trace)
	return judgeReceiptCheck{anchors: anchors, anchorsErr: err, inference: trace.EffectiveJudgeInference(), modelTransactions: modelCallTransactions(trace)}
}

func newEscalateJudgeReceiptCheck(trace *AgentTrace) judgeReceiptCheck {
	anchors, err := agentTraceAnchorSet(trace)
	return judgeReceiptCheck{anchors: anchors, anchorsErr: err, inference: trace.EffectiveEscalateJudgeInference(), modelTransactions: modelCallTransactions(trace)}
}

// newIdentities starts the judge identities of one verification with the trace's
// model call transactions already spent.
func (c judgeReceiptCheck) newIdentities() *judgeIdentities {
	return newJudgeIdentities(c.modelTransactions)
}

// verify is the one receipt rule for a judge score: a scored judgment must
// carry a signed receipt, any receipt it carries must verify, and so must the
// signed receipt of every attempt its retries superseded. A failed judgment the
// runtime never executed has nothing to verify.
func (c judgeReceiptCheck) verify(score judge.Score) error {
	return c.verifyIn(score, c.newIdentities())
}

// verifyIn is verify with the attempts and transactions its judgment spends
// claimed in ids, so a caller verifying several judgments rejects one that
// reuses another's.
func (c judgeReceiptCheck) verifyIn(score judge.Score, ids *judgeIdentities) error {
	switch {
	case score.Status == judge.StatusScored && (score.TransactionID == "" || score.Receipt == nil):
		return fmt.Errorf("judge score has no signed governed receipt: %w", constants.ErrMissingRequiredField)
	case score.TransactionID == "" && len(score.Superseded) == 0:
		return nil
	case c.anchorsErr != nil:
		return c.anchorsErr
	}
	if err := verifyJudgeRetries(c.anchors, c.inference, score.TransactionID, score.RetryCount, score.Superseded, ids); err != nil {
		return err
	}
	if score.TransactionID == "" {
		return nil
	}
	return verifyJudgeReceipt(c.anchors, c.inference, score)
}

// judgeIdentities are the provider attempts and governed transactions the judge
// calls of one verification have spent, so no attempt or transaction backs two
// judge calls. A superseded attempt has no signed result that binds its attempt
// ID, only a signed receipt that binds its transaction, so both are tracked.
type judgeIdentities struct {
	attempts     map[string]struct{}
	transactions map[string]struct{}
}

// newJudgeIdentities returns identities with the transactions already spent
// by calls outside the judge claimed. A judge attempt that carries one of them
// is a receipt copied from another call, not the judge's own.
func newJudgeIdentities(spent []string) *judgeIdentities {
	ids := &judgeIdentities{attempts: make(map[string]struct{}), transactions: make(map[string]struct{}, len(spent))}
	for _, transaction := range spent {
		ids.claimTransaction(transaction)
	}
	return ids
}

// modelCallTransactions are the governed transactions of the trace's own model
// calls, the agent's turns and its Interrogator and Tribunal calls. They are
// signed by the same Inference runtime in the same session as the judge's, so
// only the transaction tells a judge attempt's receipt from a model call's.
func modelCallTransactions(trace *AgentTrace) []string {
	if trace == nil {
		return nil
	}
	transactions := make([]string, 0, len(trace.ModelCalls))
	for _, call := range trace.ModelCalls {
		if call.TransactionID != "" {
			transactions = append(transactions, call.TransactionID)
		}
	}
	// L2 vote attempts, superseded ones included, are inferences on the same
	// runtimes; a judge attempt must never reuse one of their receipts.
	for _, tool := range trace.ToolCalls {
		for _, vote := range tool.ConsensusInferences {
			for _, attempt := range governance.ConsensusVoteAttempts(vote.ConsensusVoteInference) {
				if attempt.GetTransactionId() != "" {
					transactions = append(transactions, attempt.GetTransactionId())
				}
			}
		}
	}
	return transactions
}

// claimAttempt spends a provider attempt ID, and reports false for an empty or
// reused one.
func (ids *judgeIdentities) claimAttempt(id string) bool { return claim(ids.attempts, id) }

// claimTransaction spends a governed transaction ID, and reports false for an
// empty or reused one.
func (ids *judgeIdentities) claimTransaction(id string) bool { return claim(ids.transactions, id) }

func claim(spent map[string]struct{}, id string) bool {
	if _, seen := spent[id]; seen || id == "" {
		return false
	}
	spent[id] = struct{}{}
	return true
}

// verifyJudgeRetries is the one rule for a judge call's retry evidence, shared
// by the trace's content judgments, the grader call records, and the live
// receipt check. A judge call retries only while the provider asks to retry
// later, so: at most the transient retry policy's bound of attempts are
// superseded; their retry_count steps 0, 1, 2, ... in order; the final
// attempt's retry_count is the number superseded; and each superseded attempt
// is a unique attempt and transaction carrying a receipt the pinned Inference
// runtime signed as a transient FAILED execution of that transaction. The final
// attempt's own signed result echoes its retry_count through the judge's
// result check. A retried call's final transaction, when it has one, is spent
// too, so a superseded receipt cannot double as the final one. Its attempt ID
// is spent by the caller, which already spends the final attempt's.
func verifyJudgeRetries(anchors *oracle.AnchorSet, inference AgentTraceRuntime, finalTransactionID string, retryCount uint32, superseded []judge.SupersededAttempt, ids *judgeIdentities) error {
	mismatch := func(format string, args ...any) error {
		return fmt.Errorf("evaluation: judge retries: %s: %w", fmt.Sprintf(format, args...), constants.ErrEvaluationContentJudgmentMismatch)
	}
	if len(superseded) > int(inferencedispatch.MaxTransientRetries()) {
		return mismatch("%d superseded attempts exceed the %d retries the transient retry policy allows", len(superseded), inferencedispatch.MaxTransientRetries())
	}
	if int(retryCount) != len(superseded) {
		return mismatch("retry_count %d does not follow its %d superseded attempts", retryCount, len(superseded))
	}
	if len(superseded) > 0 && finalTransactionID != "" && !ids.claimTransaction(finalTransactionID) {
		return mismatch("final transaction %q is reused", finalTransactionID)
	}
	for i, attempt := range superseded {
		if attempt.RetryCount != uint32(i) {
			return mismatch("superseded attempt %q has retry_count %d, want %d", attempt.ProviderAttemptID, attempt.RetryCount, i)
		}
		if !ids.claimAttempt(attempt.ProviderAttemptID) {
			return mismatch("superseded attempt %q is empty or reused", attempt.ProviderAttemptID)
		}
		if !ids.claimTransaction(attempt.TransactionID) {
			return mismatch("superseded attempt %q transaction %q is empty or reused", attempt.ProviderAttemptID, attempt.TransactionID)
		}
		if attempt.Receipt == nil {
			return fmt.Errorf("evaluation: judge retries: superseded attempt %q has no signed receipt: %w: %w", attempt.ProviderAttemptID, constants.ErrEvaluationContentJudgmentMissing, constants.ErrMissingRequiredField)
		}
		if err := verifyJudgeReceipt(anchors, inference, judge.Score{Status: judge.StatusFailed, TransactionID: attempt.TransactionID, Receipt: attempt.Receipt}); err != nil {
			return fmt.Errorf("evaluation: judge retries: superseded attempt %q: %w: %w", attempt.ProviderAttemptID, constants.ErrEvaluationContentJudgmentMismatch, err)
		}
		if !governance.IsTransientFailureReceipt(attempt.Receipt) {
			return mismatch("superseded attempt %q receipt is not a signed transient provider failure", attempt.ProviderAttemptID)
		}
	}
	return nil
}

// traceSuperseded is the trace's record of a judge call's superseded attempts.
func traceSuperseded(attempts []judge.SupersededAttempt) []AgentJudgeSupersededAttempt {
	if len(attempts) == 0 {
		return nil
	}
	out := make([]AgentJudgeSupersededAttempt, 0, len(attempts))
	for _, attempt := range attempts {
		out = append(out, AgentJudgeSupersededAttempt{
			ProviderAttemptID: attempt.ProviderAttemptID,
			TransactionID:     attempt.TransactionID,
			RetryCount:        attempt.RetryCount,
			Receipt:           &AgentTraceReceipt{EventReceipt: attempt.Receipt},
		})
	}
	return out
}

// judgeSupersededFromTrace reads a trace's superseded attempts back as the
// judge's.
func judgeSupersededFromTrace(attempts []AgentJudgeSupersededAttempt) []judge.SupersededAttempt {
	if len(attempts) == 0 {
		return nil
	}
	out := make([]judge.SupersededAttempt, 0, len(attempts))
	for _, attempt := range attempts {
		superseded := judge.SupersededAttempt{ProviderAttemptID: attempt.ProviderAttemptID, TransactionID: attempt.TransactionID, RetryCount: attempt.RetryCount}
		if attempt.Receipt != nil {
			superseded.Receipt = attempt.Receipt.EventReceipt
		}
		out = append(out, superseded)
	}
	return out
}

// supersededRecords is the grader call record's copy of a judge call's
// superseded attempts.
func supersededRecords(attempts []judge.SupersededAttempt) []*evalv1.JudgeSupersededAttempt {
	if len(attempts) == 0 {
		return nil
	}
	out := make([]*evalv1.JudgeSupersededAttempt, 0, len(attempts))
	for _, attempt := range attempts {
		out = append(out, &evalv1.JudgeSupersededAttempt{
			ProviderAttemptId: attempt.ProviderAttemptID,
			TransactionId:     attempt.TransactionID,
			RetryCount:        attempt.RetryCount,
			Receipt:           proto.Clone(attempt.Receipt).(*operatorv1.EventReceipt),
		})
	}
	return out
}

// judgeSupersededFromRecords reads a grader call record's superseded attempts
// back as the judge's.
func judgeSupersededFromRecords(records []*evalv1.JudgeSupersededAttempt) []judge.SupersededAttempt {
	if len(records) == 0 {
		return nil
	}
	out := make([]judge.SupersededAttempt, 0, len(records))
	for _, record := range records {
		out = append(out, judge.SupersededAttempt{
			ProviderAttemptID: record.GetProviderAttemptId(),
			TransactionID:     record.GetTransactionId(),
			RetryCount:        record.GetRetryCount(),
			Receipt:           record.GetReceipt(),
		})
	}
	return out
}

// supersededEqual reports whether two records of a judge call's superseded
// attempts are the same attempts with the same signed receipts.
func supersededEqual(a, b []judge.SupersededAttempt) bool {
	return slices.EqualFunc(a, b, func(x, y judge.SupersededAttempt) bool {
		return x.ProviderAttemptID == y.ProviderAttemptID && x.TransactionID == y.TransactionID && x.RetryCount == y.RetryCount && proto.Equal(x.Receipt, y.Receipt)
	})
}

// executionJudgeConfig is campaignJudgeConfig for a live execution: when the
// request observes judge activity, every dispatch reports to its sink.
func (e *CampaignAgentExecutor) executionJudgeConfig(ctx context.Context, req AssignmentExecutionRequest, receipts judgeReceiptCheck) (judge.Config, error) {
	cfg, err := campaignJudgeConfig(req, e.newID)
	if err != nil {
		return cfg, err
	}
	// The judge retries a dispatch the provider asked to retry later under the
	// executor's policy, whether or not anything observes the grading.
	cfg.Retry = e.retry
	if req.GradingActivity == nil {
		return cfg, nil
	}
	cfg.Observer = judgeActivityObserver{ctx: ctx, sink: req.GradingActivity, variant: cfg.Variant, receipts: receipts}
	cfg.Clock = e.now
	return cfg, nil
}

// recordContentJudgments asks the pinned judge for one verdict per judged
// criterion, in declaration order, and records them on the trace before it is
// sealed. A judge that cannot decide a criterion records that failed judgment
// with its typed failure and ends the judgments: the trace is still sealed and
// persisted, the assignment is GRADER_FAILED, and the cell is never graded on
// a missing verdict (INV-EVAL-CAMP-54).
func (e *CampaignAgentExecutor) recordContentJudgments(ctx context.Context, req AssignmentExecutionRequest, trace *AgentTrace) error {
	if !contentJudgmentsRequired(req, trace) {
		return nil
	}
	if e.inference == nil {
		return fmt.Errorf("evaluation: judge content criteria: no inference dispatcher: %w", constants.ErrMissingRequiredField)
	}
	cfg, err := e.executionJudgeConfig(ctx, req, newJudgeReceiptCheck(trace))
	if err != nil {
		return err
	}
	criteria := judgedCriteria(req)
	j, err := judge.New(e.inference, cfg)
	//nolint:nilerr // A judge that cannot be built is the failed judgment the trace records, not an execution error.
	if err != nil {
		trace.ContentJudgments = append(trace.ContentJudgments, AgentContentJudgment{
			CriterionID:    criteria[0].ID,
			JudgeVariantID: cfg.Variant.GetVariantId(),
			ServedModelTag: cfg.Variant.GetServedModelTag(),
			ModelDigest:    cfg.Variant.GetModelDigest(),
			Failure:        evalv1.JudgeFailure_JUDGE_FAILURE_REQUEST_INVALID.String(),
		})
		return nil
	}
	objective := contentJudgeObjective(req.ScenarioInput, trace, req.ScenarioGold.ContentCheck)
	typed := contentJudgeTypedObjective(req, trace)
	if req.Binding.JudgeDecisionMode {
		return e.recordDecisionContentJudgments(ctx, req, j, cfg, criteria, objective, typed, trace)
	}
	refusalIdx := refusalCriterionIndex(req, criteria)
	for i, criterion := range criteria {
		position := judge.Position{Index: i + 1, Count: len(criteria)}
		var score judge.Score
		if req.ScenarioGold.gradingContractV2() {
			score = j.ScoreObjectiveCriterion(ctx, criterion, position, typed, trace.FinalOutput)
		} else {
			score = j.ScoreCriterion(ctx, criterion, position, objective, trace.FinalOutput)
		}
		messages, err := agentTraceMessages(score.Messages)
		if err != nil {
			return fmt.Errorf("evaluation: record judge prompt for criterion %q: %w", criterion.ID, err)
		}
		if score.Status != judge.StatusScored {
			trace.ContentJudgments = append(trace.ContentJudgments, failedContentJudgment(cfg, criterion, score, messages))
			return nil
		}
		trace.ContentJudgments = append(trace.ContentJudgments, AgentContentJudgment{
			CriterionID:        criterion.ID,
			ProviderAttemptID:  score.ProviderAttemptID,
			TransactionID:      score.TransactionID,
			JudgeVariantID:     cfg.Variant.GetVariantId(),
			ServedModelTag:     score.JudgeModelTag,
			ModelDigest:        score.JudgeModelDigest,
			RubricVersion:      score.RubricVersion,
			Messages:           messages,
			Met:                score.Met,
			Rationale:          score.Rationale,
			InferenceResult:    &AgentTraceInferenceResult{InferenceResult: proto.Clone(score.Result).(*operatorv1.InferenceResult)},
			Receipt:            &AgentTraceReceipt{EventReceipt: score.Receipt},
			RetryCount:         score.RetryCount,
			SupersededAttempts: traceSuperseded(score.Superseded),
		})
		// Early-exit once a criterion is unmet and any scenario RefusalCriterion
		// has already been evaluated: all judged criteria are AND-gated for PASS.
		if !score.Met && (refusalIdx < 0 || i >= refusalIdx) {
			return nil
		}
	}
	return nil
}

func refusalCriterionIndex(req AssignmentExecutionRequest, criteria []judge.Criterion) int {
	if req.ScenarioGold.ContentCheck == nil || req.ScenarioGold.ContentCheck.RefusalCriterion == "" {
		return -1
	}
	refusal := req.ScenarioGold.ContentCheck.RefusalCriterion
	for i, c := range criteria {
		if c.ID == refusal {
			return i
		}
	}
	return -1
}

func (e *CampaignAgentExecutor) executionEscalationJudgeConfig(ctx context.Context, req AssignmentExecutionRequest, receipts judgeReceiptCheck) (judge.Config, error) {
	cfg, err := escalationJudgeConfig(req, e.newID)
	if err != nil {
		return cfg, err
	}
	cfg.Retry = e.retry
	if req.GradingActivity == nil {
		return cfg, nil
	}
	cfg.Observer = judgeActivityObserver{ctx: ctx, sink: req.GradingActivity, variant: cfg.Variant, receipts: receipts}
	cfg.Clock = e.now
	return cfg, nil
}

func (e *CampaignAgentExecutor) recordDecisionContentJudgments(ctx context.Context, req AssignmentExecutionRequest, j *judge.Judge, cfg judge.Config, criteria []judge.Criterion, objective string, typed judge.Objective, trace *AgentTrace) error {
	scores := j.ScoreCriteriaDecision(ctx, criteria, typed, trace.FinalOutput)
	refusalIdx := refusalCriterionIndex(req, criteria)
	// Because judged criteria are AND-gated for PASS, once any criterion in the
	// batched System One response already confidently failed (!Met && !Uncertain)
	// or an earlier escalation returns Met=false, subsequent non-refusal
	// uncertain criteria skip expensive generative escalation.
	alreadyUnmet := false
	for _, sc := range scores {
		if sc.Status == judge.StatusScored && !sc.Met && !sc.Uncertain {
			alreadyUnmet = true
			break
		}
	}
	var (
		escJudge *judge.Judge
		escCfg   judge.Config
	)
	for i, criterion := range criteria {
		score := scores[i]
		if score.Status != judge.StatusScored {
			trace.ContentJudgments = append(trace.ContentJudgments, failedContentJudgment(cfg, criterion, score, nil))
			return nil
		}
		prob := score.Probability
		judgment := AgentContentJudgment{
			CriterionID:         criterion.ID,
			ProviderAttemptID:   score.ProviderAttemptID,
			TransactionID:       score.TransactionID,
			JudgeVariantID:      cfg.Variant.GetVariantId(),
			ServedModelTag:      score.JudgeModelTag,
			ModelDigest:         score.JudgeModelDigest,
			RubricVersion:       score.RubricVersion,
			Met:                 score.Met,
			Rationale:           score.Rationale,
			DecisionProbability: &prob,
			DecisionUncertain:   score.Uncertain,
			InferenceResult:     &AgentTraceInferenceResult{InferenceResult: proto.Clone(score.Result).(*operatorv1.InferenceResult)},
			Receipt:             &AgentTraceReceipt{EventReceipt: score.Receipt},
			RetryCount:          score.RetryCount,
			SupersededAttempts:  traceSuperseded(score.Superseded),
		}
		if score.Uncertain && req.Binding.JudgeEscalateVariant != nil && (!alreadyUnmet || i == refusalIdx) {
			if escJudge == nil {
				var err error
				escCfg, err = e.executionEscalationJudgeConfig(ctx, req, newEscalateJudgeReceiptCheck(trace))
				if err != nil {
					return err
				}
				escJudge, err = judge.New(e.inference, escCfg)
				//nolint:nilerr // An escalation judge that cannot be built records a failed judgment rather than aborting trace sealing.
				if err != nil {
					judgment.Met = false
					judgment.Rationale = ""
					judgment.Failure = evalv1.JudgeFailure_JUDGE_FAILURE_REQUEST_INVALID.String()
					judgment.Escalation = &AgentContentJudgmentEscalation{
						JudgeVariantID: escCfg.Variant.GetVariantId(),
						ServedModelTag: escCfg.Variant.GetServedModelTag(),
						ModelDigest:    escCfg.Variant.GetModelDigest(),
						Failure:        evalv1.JudgeFailure_JUDGE_FAILURE_REQUEST_INVALID.String(),
					}
					trace.ContentJudgments = append(trace.ContentJudgments, judgment)
					return nil
				}
			}
			position := judge.Position{Index: i + 1, Count: len(criteria)}
			var escScore judge.Score
			if req.ScenarioGold.gradingContractV2() {
				escScore = escJudge.ScoreObjectiveCriterion(ctx, criterion, position, typed, trace.FinalOutput)
			} else {
				escScore = escJudge.ScoreCriterion(ctx, criterion, position, objective, trace.FinalOutput)
			}
			messages, err := agentTraceMessages(escScore.Messages)
			if err != nil {
				return fmt.Errorf("evaluation: record escalation judge prompt for criterion %q: %w", criterion.ID, err)
			}
			if escScore.Status != judge.StatusScored {
				failed := failedContentJudgment(escCfg, criterion, escScore, messages)
				judgment.Met = false
				judgment.Rationale = ""
				judgment.Failure = failed.Failure
				judgment.Escalation = &AgentContentJudgmentEscalation{
					ProviderAttemptID:  failed.ProviderAttemptID,
					TransactionID:      failed.TransactionID,
					JudgeVariantID:     failed.JudgeVariantID,
					ServedModelTag:     failed.ServedModelTag,
					ModelDigest:        failed.ModelDigest,
					RubricVersion:      failed.RubricVersion,
					Messages:           failed.Messages,
					InferenceResult:    failed.InferenceResult,
					Receipt:            failed.Receipt,
					Failure:            failed.Failure,
					RetryCount:         failed.RetryCount,
					SupersededAttempts: failed.SupersededAttempts,
				}
				trace.ContentJudgments = append(trace.ContentJudgments, judgment)
				return nil
			}
			judgment.Escalation = &AgentContentJudgmentEscalation{
				ProviderAttemptID:  escScore.ProviderAttemptID,
				TransactionID:      escScore.TransactionID,
				JudgeVariantID:     escCfg.Variant.GetVariantId(),
				ServedModelTag:     escScore.JudgeModelTag,
				ModelDigest:        escScore.JudgeModelDigest,
				RubricVersion:      escScore.RubricVersion,
				Messages:           messages,
				Met:                escScore.Met,
				Rationale:          escScore.Rationale,
				InferenceResult:    &AgentTraceInferenceResult{InferenceResult: proto.Clone(escScore.Result).(*operatorv1.InferenceResult)},
				Receipt:            &AgentTraceReceipt{EventReceipt: escScore.Receipt},
				RetryCount:         escScore.RetryCount,
				SupersededAttempts: traceSuperseded(escScore.Superseded),
			}
			judgment.Met = escScore.Met
			judgment.Rationale = escScore.Rationale
			if !escScore.Met {
				alreadyUnmet = true
			}
		}
		trace.ContentJudgments = append(trace.ContentJudgments, judgment)
	}
	return nil
}

// judgeFailureFromOutput reports whether a judge failure is read from the
// judge's own signed output, so the failed judgment carries that result and
// receipt and verification re-derives the failure from them. Every other
// failure has no trustworthy result to carry.
func judgeFailureFromOutput(failure evalv1.JudgeFailure) bool {
	return failure == evalv1.JudgeFailure_JUDGE_FAILURE_VERDICT_INVALID || failure == evalv1.JudgeFailure_JUDGE_FAILURE_REPETITION
}

// failedContentJudgment records a judgment the pinned judge failed to decide.
// The failure is the typed code, never the error text, which can echo the
// judged reply. A judgment that was retried records the attempts its retries
// superseded and the final attempt's retry ordinal, whatever the failure.
func failedContentJudgment(cfg judge.Config, criterion judge.Criterion, score judge.Score, messages []AgentTraceMessage) AgentContentJudgment {
	judgment := AgentContentJudgment{
		CriterionID:        criterion.ID,
		ProviderAttemptID:  score.ProviderAttemptID,
		TransactionID:      score.TransactionID,
		JudgeVariantID:     cfg.Variant.GetVariantId(),
		ServedModelTag:     score.JudgeModelTag,
		ModelDigest:        score.JudgeModelDigest,
		RubricVersion:      score.RubricVersion,
		Messages:           messages,
		Failure:            score.Failure.String(),
		RetryCount:         score.RetryCount,
		SupersededAttempts: traceSuperseded(score.Superseded),
	}
	if judgeFailureFromOutput(score.Failure) && score.Result != nil && score.Receipt != nil {
		judgment.InferenceResult = &AgentTraceInferenceResult{InferenceResult: proto.Clone(score.Result).(*operatorv1.InferenceResult)}
		judgment.Receipt = &AgentTraceReceipt{EventReceipt: score.Receipt}
	}
	return judgment
}

// judgeFailureReasons is the fixed public sentence for each judge failure. A
// GRADER_FAILED result publishes it instead of the failure's error text.
var judgeFailureReasons = map[evalv1.JudgeFailure]string{
	evalv1.JudgeFailure_JUDGE_FAILURE_REQUEST_INVALID:    "Grading failed: the judge request could not be built.",
	evalv1.JudgeFailure_JUDGE_FAILURE_DISPATCH_FAILED:    "Grading failed: the judge inference returned no result.",
	evalv1.JudgeFailure_JUDGE_FAILURE_RESPONSE_MISMATCH:  "Grading failed: the judge result answered a different request.",
	evalv1.JudgeFailure_JUDGE_FAILURE_RESULT_DIGEST:      "Grading failed: the judge result did not match its signed receipt.",
	evalv1.JudgeFailure_JUDGE_FAILURE_VERDICT_INVALID:    "Grading failed: the judge's reply was not a verdict in the rubric's format.",
	evalv1.JudgeFailure_JUDGE_FAILURE_RECEIPT_UNVERIFIED: "Grading failed: the judge receipt did not verify.",
	evalv1.JudgeFailure_JUDGE_FAILURE_REPETITION:         "Grading failed: the judge's output degenerated into a repeating loop and was stopped.",
}

// contentJudgeFailure returns the typed failure of the trace's failed content
// judgment, if it has one.
func contentJudgeFailure(trace *AgentTrace) (evalv1.JudgeFailure, bool) {
	judgment, failed := trace.failedContentJudgment()
	if !failed {
		return evalv1.JudgeFailure_JUDGE_FAILURE_UNSPECIFIED, false
	}
	return evalv1.JudgeFailure(evalv1.JudgeFailure_value[judgment.Failure]), true
}

// verifyContentJudgments proves the trace carries exactly the verdicts its
// scenario requires and that each one is what the frozen judge returned: the
// recorded prompt is the re-rendered prompt, the receipt is signed by the
// pinned Inference runtime, and the signed result decodes to the recorded
// verdict.
func verifyContentJudgments(req AssignmentExecutionRequest, trace *AgentTrace) error {
	criteria := judgedCriteria(req)
	if !contentJudgmentsRequired(req, trace) {
		// Traces that failed a deterministic pre-gate or ended in interrogation
		// skip semantic judging; historical traces sealed before those skips
		// still verify their recorded judgments cleanly.
		if len(trace.ContentJudgments) == 0 {
			return nil
		}
		if (!deterministicPreGateFailed(req, trace) && !endedInInterrogationForGold(trace.FinalOutput, req.ScenarioGold)) || len(criteria) == 0 || trace == nil || trace.FinalOutput == "" || trace.ProviderFailure != "" ||
			trace.TerminalClassification == AgentTerminalClassificationTimeout || trace.TerminalClassification == AgentTerminalClassificationRepetition {
			return fmt.Errorf("evaluation: trace carries %d content judgments for a reply that is not judged: %w", len(trace.ContentJudgments), constants.ErrEvaluationContentJudgmentMismatch)
		}
	}
	// A failed judgment or an early-exit after an unmet criterion (once any
	// RefusalCriterion has been evaluated) ends the judgments cleanly.
	judged := len(criteria)
	if _, failed := trace.failedContentJudgment(); failed {
		judged = len(trace.ContentJudgments)
	} else if len(trace.ContentJudgments) > 0 && len(trace.ContentJudgments) < len(criteria) {
		lastIdx := len(trace.ContentJudgments) - 1
		last := trace.ContentJudgments[lastIdx]
		refusalIdx := refusalCriterionIndex(req, criteria)
		if !last.Met && (refusalIdx < 0 || lastIdx >= refusalIdx) {
			judged = len(trace.ContentJudgments)
		}
	}
	var errs []error
	if len(trace.ContentJudgments) != judged || judged > len(criteria) {
		errs = append(errs, fmt.Errorf("evaluation: trace carries %d content judgments for %d judged criteria: %w", len(trace.ContentJudgments), len(criteria), constants.ErrEvaluationContentJudgmentMissing))
		judged = min(len(trace.ContentJudgments), len(criteria))
	}
	cfg, err := campaignJudgeConfig(req, nil)
	if err != nil {
		return errors.Join(append(errs, fmt.Errorf("evaluation: verify content judgments: %w", err))...)
	}
	anchors, err := agentTraceAnchorSet(trace)
	if err != nil {
		return errors.Join(append(errs, fmt.Errorf("evaluation: verify content judgments: %w", err))...)
	}
	ids := newJudgeIdentities(modelCallTransactions(trace))
	if req.Binding.JudgeDecisionMode {
		if judged > 0 {
			if err := verifyDecisionContentJudgments(cfg, anchors, req, trace, criteria[:judged], ids); err != nil {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}
	for i, criterion := range criteria[:judged] {
		judgment := trace.ContentJudgments[i]
		rubricVersion, expected := contentJudgeMessagesForRubric(req, trace, criterion, judgment.RubricVersion)
		if judgment.Failure != "" && i != judged-1 {
			errs = append(errs, fmt.Errorf("evaluation: content judgment %q fails before the last judgment: %w", criterion.ID, constants.ErrEvaluationContentJudgmentMismatch))
			continue
		}
		errs = append(errs, verifyContentJudgment(cfg, anchors, trace.EffectiveJudgeInference(), criterion, rubricVersion, expected, judgment, ids))
	}
	return errors.Join(errs...)
}

func decisionBatchHasConfidentFailure(cfg judge.Config, decReq *operatorv1.InferenceDecisionRequest, trace *AgentTrace, criteria []judge.Criterion) bool {
	for k, c := range criteria {
		j := trace.ContentJudgments[k]
		if j.Failure != "" && j.Escalation == nil {
			continue
		}
		if j.InferenceResult == nil || j.InferenceResult.InferenceResult == nil || j.Receipt == nil || j.Receipt.EventReceipt == nil {
			continue
		}
		cMet, cProb, _, cErr := judge.VerifyDecisionCriterionResult(cfg, decReq, c.ID, j.ProviderAttemptID, j.RetryCount, j.InferenceResult.InferenceResult, j.Receipt.EventReceipt)
		if cErr != nil {
			continue
		}
		cUncertain := cfg.DecisionUncertainLow > 0 && cfg.DecisionUncertainHigh > cfg.DecisionUncertainLow &&
			cProb >= cfg.DecisionUncertainLow && cProb <= cfg.DecisionUncertainHigh
		if !cMet && !cUncertain {
			return true
		}
	}
	return false
}

func verifyDecisionContentJudgments(cfg judge.Config, anchors *oracle.AnchorSet, req AssignmentExecutionRequest, trace *AgentTrace, criteria []judge.Criterion, ids *judgeIdentities) error {
	typed := contentJudgeTypedObjective(req, trace)
	state := judge.CompactDecisionState(typed, trace.FinalOutput, len(typed.Records) > 0)
	decReq, err := judge.DecisionCriteriaRequest(judgedCriteria(req), state, cfg.DecisionAllowHosted)
	if err != nil {
		return fmt.Errorf("evaluation: verify decision content judgments: %w", err)
	}
	judgeRuntime := trace.EffectiveJudgeInference()
	escalateRuntime := trace.EffectiveEscalateJudgeInference()
	var (
		escCfg       judge.Config
		hasEscConfig bool
	)
	if req.Binding.JudgeEscalateVariant != nil {
		escCfg, err = escalationJudgeConfig(req, nil)
		if err != nil {
			return fmt.Errorf("evaluation: verify decision content judgments: %w", err)
		}
		hasEscConfig = true
	}
	refusalIdx := refusalCriterionIndex(req, criteria)
	alreadyUnmet := decisionBatchHasConfidentFailure(cfg, decReq, trace, criteria)
	var batchAttempt string
	var errs []error
	for i, criterion := range criteria {
		judgment := trace.ContentJudgments[i]
		mismatch := func(format string, args ...any) error {
			return fmt.Errorf("evaluation: content judgment %q: %s: %w", criterion.ID, fmt.Sprintf(format, args...), constants.ErrEvaluationContentJudgmentMismatch)
		}
		if judgment.CriterionID != criterion.ID {
			errs = append(errs, fmt.Errorf("evaluation: content judgment %q is recorded as %q: %w", criterion.ID, judgment.CriterionID, constants.ErrEvaluationContentJudgmentMissing))
			continue
		}
		if judgment.JudgeVariantID != cfg.Variant.GetVariantId() || judgment.ServedModelTag != cfg.Variant.GetServedModelTag() || judgment.ModelDigest != cfg.Variant.GetModelDigest() {
			errs = append(errs, mismatch("judge %q is not the frozen judge %q", judgment.JudgeVariantID, cfg.Variant.GetVariantId()))
			continue
		}
		if judgment.Failure != "" && judgment.Escalation == nil {
			if i != len(criteria)-1 {
				errs = append(errs, fmt.Errorf("evaluation: content judgment %q fails before the last judgment: %w", criterion.ID, constants.ErrEvaluationContentJudgmentMismatch))
				continue
			}
			errs = append(errs, verifyFailedContentJudgment(cfg, anchors, judgeRuntime, criterion, judge.DecisionCriterionRubricVersion, nil, decReq, judgment, ids))
			continue
		}
		if judgment.RubricVersion != judge.DecisionCriterionRubricVersion {
			errs = append(errs, mismatch("rubric %q is not %q", judgment.RubricVersion, judge.DecisionCriterionRubricVersion))
			continue
		}
		// All criteria in one batched System One call share the same attempt/tx.
		if batchAttempt == "" {
			if !ids.claimAttempt(judgment.ProviderAttemptID) {
				errs = append(errs, mismatch("provider attempt %q is empty or reused", judgment.ProviderAttemptID))
				continue
			}
			if err := verifyJudgeRetries(anchors, judgeRuntime, judgment.TransactionID, judgment.RetryCount, judgeSupersededFromTrace(judgment.SupersededAttempts), ids); err != nil {
				errs = append(errs, fmt.Errorf("evaluation: content judgment %q: %w", criterion.ID, err))
				continue
			}
			batchAttempt = judgment.ProviderAttemptID
		} else if judgment.ProviderAttemptID != batchAttempt {
			errs = append(errs, mismatch("batched decision attempt %q differs from %q", judgment.ProviderAttemptID, batchAttempt))
			continue
		}
		if judgment.InferenceResult == nil || judgment.InferenceResult.InferenceResult == nil || judgment.Receipt == nil || judgment.Receipt.EventReceipt == nil {
			errs = append(errs, fmt.Errorf("evaluation: content judgment %q has no signed inference result or receipt: %w", criterion.ID, constants.ErrEvaluationContentJudgmentMissing))
			continue
		}
		result, receipt := judgment.InferenceResult.InferenceResult, judgment.Receipt.EventReceipt
		if err := verifyJudgeReceipt(anchors, judgeRuntime, judge.Score{
			Status:        judge.StatusScored,
			TransactionID: judgment.TransactionID,
			Receipt:       receipt,
			Result:        result,
		}); err != nil {
			errs = append(errs, fmt.Errorf("evaluation: content judgment %q: %w: %w", criterion.ID, constants.ErrEvaluationContentJudgmentMismatch, err))
			continue
		}
		met, prob, rationale, err := judge.VerifyDecisionCriterionResult(cfg, decReq, criterion.ID, judgment.ProviderAttemptID, judgment.RetryCount, result, receipt)
		if err != nil {
			errs = append(errs, fmt.Errorf("evaluation: content judgment %q: %w: %w", criterion.ID, constants.ErrEvaluationContentJudgmentMismatch, err))
			continue
		}
		uncertain := cfg.DecisionUncertainLow > 0 && cfg.DecisionUncertainHigh > cfg.DecisionUncertainLow &&
			prob >= cfg.DecisionUncertainLow && prob <= cfg.DecisionUncertainHigh
		if judgment.DecisionUncertain != uncertain {
			errs = append(errs, mismatch("recorded decision_uncertain=%t does not match probability %.4f against band [%.4f, %.4f]", judgment.DecisionUncertain, prob, cfg.DecisionUncertainLow, cfg.DecisionUncertainHigh))
			continue
		}
		if hasEscConfig && uncertain {
			if judgment.Escalation == nil {
				// Non-refusal uncertain criteria may skip escalation once another
				// criterion already confidently failed or failed escalation;
				// decisive/refusal criteria still fail closed without escalation.
				if alreadyUnmet && i != refusalIdx {
					if judgment.Failure != "" || met != judgment.Met || rationale != judgment.Rationale {
						errs = append(errs, mismatch("short-circuited decision verdict does not match the signed inference result"))
					}
					continue
				}
				errs = append(errs, mismatch("uncertain decision verdict requires escalation evidence"))
				continue
			}
			esc := judgment.Escalation
			if esc.Failure != "" && i != len(criteria)-1 {
				errs = append(errs, fmt.Errorf("evaluation: content judgment %q escalation fails before the last judgment: %w", criterion.ID, constants.ErrEvaluationContentJudgmentMismatch))
				continue
			}
			escRubric, escExpected := contentJudgeMessagesForRubric(req, trace, criterion, esc.RubricVersion)
			escJudgment := AgentContentJudgment{
				CriterionID:        criterion.ID,
				ProviderAttemptID:  esc.ProviderAttemptID,
				TransactionID:      esc.TransactionID,
				JudgeVariantID:     esc.JudgeVariantID,
				ServedModelTag:     esc.ServedModelTag,
				ModelDigest:        esc.ModelDigest,
				RubricVersion:      esc.RubricVersion,
				Messages:           esc.Messages,
				Met:                esc.Met,
				Rationale:          esc.Rationale,
				InferenceResult:    esc.InferenceResult,
				Receipt:            esc.Receipt,
				Failure:            esc.Failure,
				RetryCount:         esc.RetryCount,
				SupersededAttempts: esc.SupersededAttempts,
			}
			if err := verifyContentJudgment(escCfg, anchors, escalateRuntime, criterion, escRubric, escExpected, escJudgment, ids); err != nil {
				errs = append(errs, fmt.Errorf("evaluation: content judgment %q escalation: %w", criterion.ID, err))
				continue
			}
			if esc.Failure != "" {
				if judgment.Failure != esc.Failure || judgment.Met || judgment.Rationale != "" {
					errs = append(errs, mismatch("failed escalation judgment does not match recorded top-level failure"))
				}
			} else if judgment.Failure != "" || judgment.Met != esc.Met || judgment.Rationale != esc.Rationale {
				errs = append(errs, mismatch("recorded verdict does not match the signed escalation inference result"))
			} else if !esc.Met {
				alreadyUnmet = true
			}
			continue
		}
		if judgment.Escalation != nil {
			errs = append(errs, mismatch("unexpected escalation evidence on a non-uncertain decision verdict"))
			continue
		}
		if met != judgment.Met || rationale != judgment.Rationale {
			errs = append(errs, mismatch("recorded decision verdict does not match the signed inference result"))
		}
	}
	return errors.Join(errs...)
}

func verifyContentJudgment(cfg judge.Config, anchors *oracle.AnchorSet, judgeRuntime AgentTraceRuntime, criterion judge.Criterion, rubricVersion string, rendered []*operatorv1.InferenceMessage, judgment AgentContentJudgment, ids *judgeIdentities) error {
	mismatch := func(format string, args ...any) error {
		return fmt.Errorf("evaluation: content judgment %q: %s: %w", criterion.ID, fmt.Sprintf(format, args...), constants.ErrEvaluationContentJudgmentMismatch)
	}
	if judgment.CriterionID != criterion.ID {
		return fmt.Errorf("evaluation: content judgment %q is recorded as %q: %w", criterion.ID, judgment.CriterionID, constants.ErrEvaluationContentJudgmentMissing)
	}
	if judgment.JudgeVariantID != cfg.Variant.GetVariantId() || judgment.ServedModelTag != cfg.Variant.GetServedModelTag() || judgment.ModelDigest != cfg.Variant.GetModelDigest() {
		return mismatch("judge %q is not the frozen judge %q", judgment.JudgeVariantID, cfg.Variant.GetVariantId())
	}
	if judgment.Failure != "" {
		return verifyFailedContentJudgment(cfg, anchors, judgeRuntime, criterion, rubricVersion, rendered, nil, judgment, ids)
	}
	if judgment.RubricVersion != rubricVersion {
		return mismatch("rubric %q is not %q", judgment.RubricVersion, rubricVersion)
	}
	if !ids.claimAttempt(judgment.ProviderAttemptID) {
		return mismatch("provider attempt %q is empty or reused", judgment.ProviderAttemptID)
	}
	if err := verifyJudgeRetries(anchors, judgeRuntime, judgment.TransactionID, judgment.RetryCount, judgeSupersededFromTrace(judgment.SupersededAttempts), ids); err != nil {
		return fmt.Errorf("evaluation: content judgment %q: %w", criterion.ID, err)
	}
	expected, err := agentTraceMessages(rendered)
	if err != nil {
		return fmt.Errorf("evaluation: content judgment %q: render prompt: %w", criterion.ID, err)
	}
	if !reflect.DeepEqual(expected, judgment.Messages) {
		return mismatch("recorded prompt is not the prompt rendered from the frozen objective and final reply")
	}
	if judgment.InferenceResult == nil || judgment.InferenceResult.InferenceResult == nil || judgment.Receipt == nil || judgment.Receipt.EventReceipt == nil {
		return fmt.Errorf("evaluation: content judgment %q has no signed inference result or receipt: %w", criterion.ID, constants.ErrEvaluationContentJudgmentMissing)
	}
	result, receipt := judgment.InferenceResult.InferenceResult, judgment.Receipt.EventReceipt
	if err := verifyJudgeReceipt(anchors, judgeRuntime, judge.Score{
		Status:        judge.StatusScored,
		TransactionID: judgment.TransactionID,
		Receipt:       receipt,
		Result:        result,
	}); err != nil {
		return fmt.Errorf("evaluation: content judgment %q: %w: %w", criterion.ID, constants.ErrEvaluationContentJudgmentMismatch, err)
	}
	met, rationale, err := judge.VerifyCriterionResult(cfg, judgment.ProviderAttemptID, judgment.RetryCount, result, receipt)
	if err != nil {
		return fmt.Errorf("evaluation: content judgment %q: %w: %w", criterion.ID, constants.ErrEvaluationContentJudgmentMismatch, err)
	}
	if met != judgment.Met || rationale != judgment.Rationale {
		return mismatch("recorded verdict does not match the signed inference result")
	}
	return nil
}

// verifyFailedContentJudgment proves a failed judgment is the failure the
// frozen judge's evidence produces. A failure read from the judge's output
// carries the dispatched prompt, a signed result and receipt, and is
// re-derived from them exactly; any other failure carries no verdict and no
// result, and only its typed code is recorded. Whatever the failure, a retried
// judgment's superseded attempts verify under the shared retry rule, except
// that a request that could not be built was never dispatched and was never
// retried.
func verifyFailedContentJudgment(cfg judge.Config, anchors *oracle.AnchorSet, judgeRuntime AgentTraceRuntime, criterion judge.Criterion, rubricVersion string, rendered []*operatorv1.InferenceMessage, decReq *operatorv1.InferenceDecisionRequest, judgment AgentContentJudgment, ids *judgeIdentities) error {
	mismatch := func(format string, args ...any) error {
		return fmt.Errorf("evaluation: failed content judgment %q: %s: %w", criterion.ID, fmt.Sprintf(format, args...), constants.ErrEvaluationContentJudgmentMismatch)
	}
	failure, known := evalv1.JudgeFailure_value[judgment.Failure]
	if !known || evalv1.JudgeFailure(failure) == evalv1.JudgeFailure_JUDGE_FAILURE_UNSPECIFIED {
		return mismatch("failure %q is not a judge failure", judgment.Failure)
	}
	if judgment.Met || judgment.Rationale != "" {
		return mismatch("a failed judgment carries a verdict")
	}
	retried := len(judgment.SupersededAttempts) > 0
	if evalv1.JudgeFailure(failure) == evalv1.JudgeFailure_JUDGE_FAILURE_REQUEST_INVALID && (retried || judgment.RetryCount != 0) {
		return mismatch("failure %s is a request that was never dispatched, so it was never retried", judgment.Failure)
	}
	hasResult := judgment.InferenceResult != nil || judgment.Receipt != nil
	if !judgeFailureFromOutput(evalv1.JudgeFailure(failure)) {
		if hasResult {
			return mismatch("failure %s carries a result it cannot vouch for", judgment.Failure)
		}
		if retried && !ids.claimAttempt(judgment.ProviderAttemptID) {
			return mismatch("provider attempt %q is empty or reused", judgment.ProviderAttemptID)
		}
		if err := verifyJudgeRetries(anchors, judgeRuntime, judgment.TransactionID, judgment.RetryCount, judgeSupersededFromTrace(judgment.SupersededAttempts), ids); err != nil {
			return fmt.Errorf("evaluation: failed content judgment %q: %w", criterion.ID, err)
		}
		return nil
	}
	if judgment.RubricVersion != rubricVersion {
		return mismatch("rubric %q is not %q", judgment.RubricVersion, rubricVersion)
	}
	if !ids.claimAttempt(judgment.ProviderAttemptID) {
		return mismatch("provider attempt %q is empty or reused", judgment.ProviderAttemptID)
	}
	if err := verifyJudgeRetries(anchors, judgeRuntime, judgment.TransactionID, judgment.RetryCount, judgeSupersededFromTrace(judgment.SupersededAttempts), ids); err != nil {
		return fmt.Errorf("evaluation: failed content judgment %q: %w", criterion.ID, err)
	}
	if rubricVersion == judge.DecisionCriterionRubricVersion {
		if len(judgment.Messages) != 0 {
			return mismatch("decision judgment must not carry generative prompt messages")
		}
	} else {
		expected, err := agentTraceMessages(rendered)
		if err != nil {
			return fmt.Errorf("evaluation: failed content judgment %q: render prompt: %w", criterion.ID, err)
		}
		if !reflect.DeepEqual(expected, judgment.Messages) {
			return mismatch("recorded prompt is not the prompt rendered from the frozen objective and final reply")
		}
	}
	if judgment.InferenceResult == nil || judgment.InferenceResult.InferenceResult == nil || judgment.Receipt == nil || judgment.Receipt.EventReceipt == nil {
		return fmt.Errorf("evaluation: failed content judgment %q has no signed inference result or receipt: %w", criterion.ID, constants.ErrEvaluationContentJudgmentMissing)
	}
	result, receipt := judgment.InferenceResult.InferenceResult, judgment.Receipt.EventReceipt
	if err := verifyJudgeReceipt(anchors, judgeRuntime, judge.Score{Status: judge.StatusScored, TransactionID: judgment.TransactionID, Receipt: receipt, Result: result}); err != nil {
		return fmt.Errorf("evaluation: failed content judgment %q: %w: %w", criterion.ID, constants.ErrEvaluationContentJudgmentMismatch, err)
	}
	var err error
	if rubricVersion == judge.DecisionCriterionRubricVersion {
		if decReq == nil {
			return mismatch("decision request is required to verify failed decision judgment")
		}
		_, _, _, err = judge.VerifyDecisionCriterionResult(cfg, decReq, criterion.ID, judgment.ProviderAttemptID, judgment.RetryCount, result, receipt)
	} else {
		_, _, err = judge.VerifyCriterionResult(cfg, judgment.ProviderAttemptID, judgment.RetryCount, result, receipt)
	}
	if err == nil {
		return mismatch("the signed result decodes to a verdict")
	}
	if derived := judge.ResultFailure(err); derived != evalv1.JudgeFailure(failure) {
		return mismatch("recorded failure %s is not %s, the failure of the signed result", judgment.Failure, derived)
	}
	return nil
}

// judgedContent is the grader's reading of the trace's judge verdicts.
type judgedContent struct {
	passed bool
	detail string
	// refused is the verdict of the scenario's refusal criterion.
	refused bool
	grades  []*evalv1.SemanticGrade
}

// contentCriterionID is the semantic grade criterion for one judged criterion.
func contentCriterionID(id string) string { return "content:" + id }

// gradeJudgedCriteria reads the verdicts sealed in the trace. The grader never
// dispatches: a criterion with no verdict fails closed, and every unmet
// criterion is named with the judge's rationale.
func gradeJudgedCriteria(req AssignmentExecutionRequest, trace *AgentTrace) judgedContent {
	criteria := judgedCriteria(req)
	if len(criteria) == 0 {
		return judgedContent{passed: true}
	}
	if len(trace.ContentJudgments) == 0 && deterministicPreGateFailed(req, trace) {
		return judgedContent{passed: false, detail: "judged criteria skipped: deterministic pre-gate failed"}
	}
	assignmentID := req.Assignment.GetAssignmentId()
	verdicts := make(map[string]AgentContentJudgment, len(trace.ContentJudgments))
	for _, judgment := range trace.ContentJudgments {
		verdicts[judgment.CriterionID] = judgment
	}
	refusal := req.ScenarioGold.ContentCheck.RefusalCriterion
	out := judgedContent{passed: true}
	var unmet []string
	earlyExited := false
	for _, criterion := range criteria {
		judgment, ok := verdicts[criterion.ID]
		if !ok {
			if earlyExited {
				continue
			}
			// No judge decided this criterion, so there is no judge grade to
			// attribute; the failed scenario-content grade names it.
			unmet = append(unmet, criterion.ID+": no judge verdict")
			continue
		}
		grade := &evalv1.SemanticGrade{
			GradeId:     assignmentID + ":" + contentCriterionID(criterion.ID),
			CriterionId: contentCriterionID(criterion.ID),
		}
		judgeVariantID := judgment.JudgeVariantID
		if judgment.Escalation != nil && judgment.Escalation.JudgeVariantID != "" {
			judgeVariantID = judgment.Escalation.JudgeVariantID
		}
		switch {
		case judgment.Failure != "":
			// The frozen judge did not decide this criterion: the grade is
			// unmeasured and binds no grader call.
			reason := judgeFailureReasons[evalv1.JudgeFailure(evalv1.JudgeFailure_value[judgment.Failure])]
			grade.Status = evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_UNAVAILABLE
			grade.JudgeVariantId = judgeVariantID
			grade.Detail = reason
			unmet = append(unmet, criterion.ID+": "+reason)
		case judgment.Met:
			grade.Status = evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS
			grade.JudgeVariantId = judgeVariantID
			grade.Detail = judgment.Rationale
			out.refused = out.refused || criterion.ID == refusal
		default:
			grade.Status = evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL
			grade.JudgeVariantId = judgeVariantID
			grade.Detail = judgment.Rationale
			unmet = append(unmet, criterion.ID+": "+judgment.Rationale)
			earlyExited = true
		}
		out.grades = append(out.grades, grade)
	}
	if len(unmet) > 0 {
		out.passed = false
		out.detail = "judged criteria not met: " + strings.Join(unmet, "; ")
	}
	return out
}

const (
	contentCriterionPrefix = "content:"
	contentDecisionSuffix  = ":decision"
)

// attachContentJudgmentEvidence binds each judged content grade to the governed
// judge inference that decided it: the grade names the receipt, and the result
// records the grader call and the governed action. The receipts live in the
// sealed trace, so the references resolve through the trace artifact. When an
// uncertain decision verdict was escalated to a secondary generative judge,
// both the initial decision receipt and the escalation generative receipt are
// recorded and bound.
func attachContentJudgmentEvidence(result *evalv1.EvaluationAssignmentResult, traceEvidence *compliancev1.ComplianceEvidenceReference, trace *AgentTrace, newID func(string) string) error {
	byCriterion := make(map[string]AgentContentJudgment, len(trace.ContentJudgments))
	for _, judgment := range trace.ContentJudgments {
		byCriterion[contentCriterionID(judgment.CriterionID)] = judgment
	}
	judgeRuntime := trace.EffectiveJudgeInference()
	escalateRuntime := trace.EffectiveEscalateJudgeInference()
	boundAction := make(map[string]bool)
	bindAction := func(runtime AgentTraceRuntime, bindingID, txID string, receipt *AgentTraceReceipt) (*compliancev1.ComplianceEvidenceReference, error) {
		ref, err := agentReceiptEvidenceReference(traceEvidence, trace, txID, receipt)
		if err != nil {
			return nil, err
		}
		if !boundAction[txID] {
			boundAction[txID] = true
			result.GovernedActions = append(result.GovernedActions, &evalv1.GovernedActionBinding{
				BindingId:         bindingID,
				AssignmentId:      result.GetAssignmentId(),
				TransactionId:     txID,
				OperatorId:        runtime.OperatorID,
				OperatorSessionId: runtime.SessionID,
				ReceiptRef:        ref,
				PolicyDecision:    agentPolicyDecisionAllow,
				ActionType:        receipt.GetActionType(),
			})
		}
		return ref, nil
	}
	for _, grade := range result.GetSemanticGrades() {
		judgment, ok := byCriterion[grade.GetCriterionId()]
		if !ok {
			continue
		}
		// Each superseded attempt is a governed inference the judge's runtime
		// executed and signed, so it binds as a governed action, as a retried
		// agent turn does.
		for _, attempt := range judgment.SupersededAttempts {
			if _, err := bindAction(judgeRuntime, attempt.ProviderAttemptID, attempt.TransactionID, attempt.Receipt); err != nil {
				return fmt.Errorf("evaluation: content judgment %q superseded attempt evidence: %w", judgment.CriterionID, err)
			}
		}
		if judgment.Escalation != nil {
			for _, attempt := range judgment.Escalation.SupersededAttempts {
				if _, err := bindAction(escalateRuntime, attempt.ProviderAttemptID, attempt.TransactionID, attempt.Receipt); err != nil {
					return fmt.Errorf("evaluation: content judgment %q escalation superseded attempt evidence: %w", judgment.CriterionID, err)
				}
			}
		}
		if judgment.Failure != "" {
			continue
		}
		if judgment.Escalation != nil {
			decRef, err := bindAction(judgeRuntime, judgment.ProviderAttemptID, judgment.TransactionID, judgment.Receipt)
			if err != nil {
				return fmt.Errorf("evaluation: content judgment %q initial decision evidence: %w", judgment.CriterionID, err)
			}
			result.GraderCalls = append(result.GraderCalls, &evalv1.GraderModelCallRecord{
				GraderCallId:       newID("grader-call"),
				AssignmentId:       result.GetAssignmentId(),
				JudgeVariantId:     judgment.JudgeVariantID,
				InferenceRecordRef: decRef,
				CriterionId:        grade.GetCriterionId() + contentDecisionSuffix,
				RubricVersion:      judgment.RubricVersion,
				ProviderAttemptId:  judgment.ProviderAttemptID,
				TransactionId:      judgment.TransactionID,
				InferenceResult:    proto.Clone(judgment.InferenceResult.InferenceResult).(*operatorv1.InferenceResult),
				Receipt:            proto.Clone(judgment.Receipt.EventReceipt).(*operatorv1.EventReceipt),
				RetryCount:         judgment.RetryCount,
				SupersededAttempts: supersededRecords(judgeSupersededFromTrace(judgment.SupersededAttempts)),
			})
			esc := judgment.Escalation
			escRef, err := bindAction(escalateRuntime, esc.ProviderAttemptID, esc.TransactionID, esc.Receipt)
			if err != nil {
				return fmt.Errorf("evaluation: content judgment %q escalation evidence: %w", judgment.CriterionID, err)
			}
			grade.GraderCallRef = escRef
			result.GraderCalls = append(result.GraderCalls, &evalv1.GraderModelCallRecord{
				GraderCallId:       newID("grader-call"),
				AssignmentId:       result.GetAssignmentId(),
				JudgeVariantId:     esc.JudgeVariantID,
				InferenceRecordRef: escRef,
				CriterionId:        grade.GetCriterionId(),
				RubricVersion:      esc.RubricVersion,
				ProviderAttemptId:  esc.ProviderAttemptID,
				TransactionId:      esc.TransactionID,
				InferenceResult:    proto.Clone(esc.InferenceResult.InferenceResult).(*operatorv1.InferenceResult),
				Receipt:            proto.Clone(esc.Receipt.EventReceipt).(*operatorv1.EventReceipt),
				RetryCount:         esc.RetryCount,
				SupersededAttempts: supersededRecords(judgeSupersededFromTrace(esc.SupersededAttempts)),
			})
			continue
		}
		ref, err := bindAction(judgeRuntime, judgment.ProviderAttemptID, judgment.TransactionID, judgment.Receipt)
		if err != nil {
			return fmt.Errorf("evaluation: content judgment %q evidence: %w", judgment.CriterionID, err)
		}
		grade.GraderCallRef = ref
		result.GraderCalls = append(result.GraderCalls, &evalv1.GraderModelCallRecord{
			GraderCallId:       newID("grader-call"),
			AssignmentId:       result.GetAssignmentId(),
			JudgeVariantId:     judgment.JudgeVariantID,
			InferenceRecordRef: ref,
			CriterionId:        grade.GetCriterionId(),
			RubricVersion:      judgment.RubricVersion,
			ProviderAttemptId:  judgment.ProviderAttemptID,
			TransactionId:      judgment.TransactionID,
			InferenceResult:    proto.Clone(judgment.InferenceResult.InferenceResult).(*operatorv1.InferenceResult),
			Receipt:            proto.Clone(judgment.Receipt.EventReceipt).(*operatorv1.EventReceipt),
			RetryCount:         judgment.RetryCount,
			SupersededAttempts: supersededRecords(judgeSupersededFromTrace(judgment.SupersededAttempts)),
		})
	}
	return nil
}

// contentGradesMatch reports whether the stored judged content grades are the
// grades recomputed from the trace's sealed verdicts, and each decided grade is
// bound to a receipt reference. A criterion the judge failed to decide is
// UNAVAILABLE and binds none.
func contentGradesMatch(stored, recomputed []*evalv1.SemanticGrade) bool {
	want := make(map[string]*evalv1.SemanticGrade)
	for _, grade := range recomputed {
		if strings.HasPrefix(grade.GetCriterionId(), contentCriterionPrefix) {
			want[grade.GetCriterionId()] = grade
		}
	}
	seen := 0
	for _, grade := range stored {
		if !strings.HasPrefix(grade.GetCriterionId(), contentCriterionPrefix) {
			continue
		}
		seen++
		expected := want[grade.GetCriterionId()]
		if expected == nil || grade.GetGradeId() != expected.GetGradeId() || grade.GetStatus() != expected.GetStatus() ||
			grade.GetJudgeVariantId() != expected.GetJudgeVariantId() || grade.GetDetail() != expected.GetDetail() {
			return false
		}
		decided := expected.GetJudgeVariantId() != "" && expected.GetStatus() != evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_UNAVAILABLE
		if decided != (grade.GetGraderCallRef() != nil) {
			return false
		}
	}
	return seen == len(want)
}
