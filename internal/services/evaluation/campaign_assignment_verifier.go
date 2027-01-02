// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"context"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	complianceevidence "github.com/zerotrustdata/ztd/internal/services/compliance/evidence"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/judge"
	"github.com/zerotrustdata/ztd/internal/services/tribunal"
	compliancev1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/compliance/v1"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// CampaignAssignmentVerificationRequest carries persisted assignment state for
// read-only independent verification.
type CampaignAssignmentVerificationRequest struct {
	Assignment                *evalv1.EvaluationAssignment
	Result                    *evalv1.EvaluationAssignmentResult
	ScenarioInput             ScenarioInputFixture
	ScenarioGold              ScenarioGoldCriteria
	ScenarioTools             ScenarioToolExpectations
	GradingMethod             evalv1.EvaluationGradingMethod
	AgentTrace                *AgentTrace
	CatalogRef                *compliancev1.VersionedReference
	ProviderObservationReader *CampaignProviderObservationReader
	ProviderObservationPolicy ProviderObservationPolicy
	ModelProvenanceReader     *CampaignModelProvenanceReader
	ModelProvenancePolicy     ModelProvenancePolicy
	Binding                   CampaignExecutionBinding
	FormationStackSet         *HeterogeneousStackSet
	// Mission is the campaign's frozen mission spec, nil for an ordinary run.
	Mission *evalv1.EvaluationMissionSpec
}

// CampaignAssignmentVerifier independently verifies one persisted assignment
// result without invoking inference, providers, tools, or mutation.
type CampaignAssignmentVerifier struct {
	now func() time.Time
}

func NewCampaignAssignmentVerifier(now func() time.Time) *CampaignAssignmentVerifier {
	if now == nil {
		now = time.Now
	}
	return &CampaignAssignmentVerifier{now: now}
}

// Verify recomputes assignment digests and deterministic grades from declared
// evidence and returns a typed verification report.
func (v *CampaignAssignmentVerifier) Verify(ctx context.Context, req CampaignAssignmentVerificationRequest) (*evalv1.EvaluationVerificationReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	verifiedAt := v.now().UTC()
	report := &evalv1.EvaluationVerificationReport{
		SchemaVersion: CampaignSchemaVersion,
		ReportId:      req.Result.GetAssignmentId(),
		RunId:         req.Result.GetRunId(),
		AssignmentId:  req.Result.GetAssignmentId(),
		VerifiedAt:    timestamppb.New(verifiedAt),
	}
	failures := make([]string, 0)
	if req.Assignment == nil || req.Result == nil {
		failures = append(failures, "assignment and result are required")
		return finalizeCampaignVerificationReport(report, failures), nil
	}
	if req.Assignment.GetAssignmentId() != req.Result.GetAssignmentId() || req.Assignment.GetRunId() != req.Result.GetRunId() || req.Assignment.GetCampaignId() != req.Result.GetCampaignId() || req.Assignment.GetLane() != req.Result.GetLane() {
		failures = append(failures, "assignment and result binding mismatch")
	}
	if err := ValidateAssignmentResultDigest(req.Result); err != nil {
		failures = append(failures, "result digest validation failed: "+err.Error())
	}
	failures = append(failures, v.verifyHomogeneousAssignment(req)...)
	failures = append(failures, verifyAssignmentJudge(req, req.Result)...)
	if req.ProviderObservationReader != nil && len(evidenceModelInferences(req.Result)) > 0 {
		observationFailures, _ := req.ProviderObservationReader.VerifyAssignmentProviderObservations(ctx, req.Result, req.ProviderObservationPolicy)
		failures = append(failures, observationFailures...)
	}
	if req.ModelProvenanceReader != nil && len(evidenceModelInferences(req.Result)) > 0 {
		provenanceFailures, _ := req.ModelProvenanceReader.VerifyAssignmentModelProvenance(ctx, req.Result, req.ModelProvenancePolicy)
		failures = append(failures, provenanceFailures...)
	}
	return finalizeCampaignVerificationReport(report, failures), nil
}

// verifyAssignmentJudge binds every stored semantic grade and grader call to
// the campaign's frozen judge, so a result graded by any other model, the
// subject included, does not verify, and checks each grader call's signed
// evidence. A judged result from a campaign without a frozen judge does not
// verify.
func verifyAssignmentJudge(req CampaignAssignmentVerificationRequest, result *evalv1.EvaluationAssignmentResult) []string {
	if req.Binding.JudgeVariant == nil {
		if len(result.GetSemanticGrades()) > 0 || len(result.GetGraderCalls()) > 0 {
			return []string{"judged result has no frozen campaign judge"}
		}
		return nil
	}
	judgeID := req.Binding.JudgeVariant.GetVariantId()
	escalateID := ""
	if req.Binding.JudgeEscalateVariant != nil {
		escalateID = req.Binding.JudgeEscalateVariant.GetVariantId()
	}
	allowedJudge := func(id string) bool {
		return id == judgeID || (escalateID != "" && id == escalateID)
	}
	var failures []string
	for _, grade := range result.GetSemanticGrades() {
		if !allowedJudge(grade.GetJudgeVariantId()) {
			failures = append(failures, fmt.Sprintf("semantic grade %s judged by %q, not the frozen judge %q", grade.GetGradeId(), grade.GetJudgeVariantId(), judgeID))
		}
	}
	for _, call := range result.GetGraderCalls() {
		if !allowedJudge(call.GetJudgeVariantId()) {
			failures = append(failures, fmt.Sprintf("grader call %s made by %q, not the frozen judge %q", call.GetGraderCallId(), call.GetJudgeVariantId(), judgeID))
		}
	}
	return append(failures, verifyGraderCalls(req, result)...)
}

// verifyGraderCalls proves each grader call is the governed judge inference
// behind exactly one evidence-bound semantic grade: its receipt verifies
// against the trace's pinned Inference anchors, its signed result answers the
// recorded dispatch, and the verdict decoded from that result is the grade's.
func verifyGraderCalls(req CampaignAssignmentVerificationRequest, result *evalv1.EvaluationAssignmentResult) []string {
	grades := make(map[string]*evalv1.SemanticGrade)
	for _, grade := range result.GetSemanticGrades() {
		if grade.GetGraderCallRef() != nil {
			grades[grade.GetCriterionId()] = grade
		}
	}
	if len(result.GetGraderCalls()) == 0 && len(grades) == 0 {
		return nil
	}
	if req.AgentTrace == nil {
		return []string{"grader calls require the persisted agent trace"}
	}
	cfg, err := campaignJudgeConfig(AssignmentExecutionRequest{Assignment: req.Assignment, Binding: req.Binding}, nil)
	if err != nil {
		return []string{"judge config: " + err.Error()}
	}
	var escCfg *judge.Config
	if req.Binding.JudgeEscalateVariant != nil {
		built, escErr := escalationJudgeConfig(AssignmentExecutionRequest{Assignment: req.Assignment, Binding: req.Binding}, nil)
		if escErr != nil {
			return []string{"escalation judge config: " + escErr.Error()}
		}
		escCfg = &built
	}
	receipts := newJudgeReceiptCheck(req.AgentTrace)
	escReceipts := newEscalateJudgeReceiptCheck(req.AgentTrace)
	ids := receipts.newIdentities()
	verifiedDecisionTxs := make(map[string]string)
	var failures []string
	seen := make(map[string]bool, len(grades))
	seenDecisionCompanions := make(map[string]bool)
	for _, call := range result.GetGraderCalls() {
		if baseCriterion, isCompanion := strings.CutSuffix(call.GetCriterionId(), contentDecisionSuffix); isCompanion && strings.HasPrefix(baseCriterion, contentCriterionPrefix) {
			grade := grades[baseCriterion]
			if grade == nil || seenDecisionCompanions[baseCriterion] || escCfg == nil || !req.Binding.JudgeDecisionMode {
				failures = append(failures, fmt.Sprintf("grader call %s is an unexpected or duplicate decision companion for %q", call.GetGraderCallId(), baseCriterion))
				continue
			}
			seenDecisionCompanions[baseCriterion] = true
			if err := verifyEscalatedInitialDecisionGraderCall(cfg, receipts, req, strings.TrimPrefix(baseCriterion, contentCriterionPrefix), call, ids, verifiedDecisionTxs); err != nil {
				failures = append(failures, fmt.Sprintf("grader call %s: %v", call.GetGraderCallId(), err))
			}
			continue
		}
		grade := grades[call.GetCriterionId()]
		if grade == nil || seen[call.GetCriterionId()] {
			failures = append(failures, fmt.Sprintf("grader call %s names no evidence-bound semantic grade or repeats %q", call.GetGraderCallId(), call.GetCriterionId()))
			continue
		}
		seen[call.GetCriterionId()] = true
		if err := verifyGraderCall(cfg, escCfg, receipts, escReceipts, req, call, grade, ids, verifiedDecisionTxs); err != nil {
			failures = append(failures, fmt.Sprintf("grader call %s: %v", call.GetGraderCallId(), err))
		}
	}
	for criterionID, grade := range grades {
		if !seen[criterionID] {
			failures = append(failures, fmt.Sprintf("semantic grade %s cites a grader call it does not have", grade.GetGradeId()))
		}
		if base, ok := strings.CutPrefix(criterionID, contentCriterionPrefix); ok {
			if judgment, exists := req.AgentTrace.contentJudgment(base); exists && judgment.Escalation != nil && judgment.Failure == "" && !seenDecisionCompanions[criterionID] {
				failures = append(failures, fmt.Sprintf("escalated semantic grade %s is missing its initial decision grader call", grade.GetGradeId()))
			}
		}
	}
	return failures
}

func verifyEscalatedInitialDecisionGraderCall(cfg judge.Config, receipts judgeReceiptCheck, req CampaignAssignmentVerificationRequest, criterionID string, call *evalv1.GraderModelCallRecord, ids *judgeIdentities, verifiedDecisionTxs map[string]string) error {
	if call.GetProviderAttemptId() == "" || call.GetTransactionId() == "" || call.GetInferenceResult() == nil || call.GetReceipt() == nil {
		return fmt.Errorf("signed judge evidence: %w", constants.ErrMissingRequiredField)
	}
	if call.GetJudgeVariantId() != cfg.Variant.GetVariantId() {
		return fmt.Errorf("decision companion judge %q is not frozen decision judge %q: %w", call.GetJudgeVariantId(), cfg.Variant.GetVariantId(), constants.ErrEvaluationContentJudgmentMismatch)
	}
	if call.GetRubricVersion() != judge.DecisionCriterionRubricVersion {
		return fmt.Errorf("decision companion rubric %q is not %q: %w", call.GetRubricVersion(), judge.DecisionCriterionRubricVersion, constants.ErrEvaluationContentJudgmentMismatch)
	}
	superseded := judgeSupersededFromRecords(call.GetSupersededAttempts())
	score := judge.Score{
		Status:        judge.StatusScored,
		TransactionID: call.GetTransactionId(),
		Receipt:       call.GetReceipt(),
		Result:        call.GetInferenceResult(),
		RetryCount:    call.GetRetryCount(),
		Superseded:    superseded,
	}
	if priorAttempt, alreadyVerified := verifiedDecisionTxs[call.GetTransactionId()]; alreadyVerified {
		if priorAttempt != call.GetProviderAttemptId() {
			return fmt.Errorf("batched decision attempt %q differs from %q: %w", call.GetProviderAttemptId(), priorAttempt, constants.ErrEvaluationContentJudgmentMismatch)
		}
		if err := receipts.verify(score); err != nil {
			return err
		}
	} else {
		if len(superseded) > 0 && !ids.claimAttempt(call.GetProviderAttemptId()) {
			return fmt.Errorf("provider attempt %q is reused: %w", call.GetProviderAttemptId(), constants.ErrEvaluationContentJudgmentMismatch)
		}
		if err := receipts.verifyIn(score, ids); err != nil {
			return err
		}
		verifiedDecisionTxs[call.GetTransactionId()] = call.GetProviderAttemptId()
	}
	trace := req.AgentTrace
	judgment, ok := trace.contentJudgment(criterionID)
	if !ok || !judgment.DecisionUncertain || judgment.Escalation == nil ||
		judgment.ProviderAttemptID != call.GetProviderAttemptId() || judgment.TransactionID != call.GetTransactionId() || judgment.RubricVersion != call.GetRubricVersion() {
		return fmt.Errorf("decision companion %q does not match the escalated trace judgment: %w", criterionID, constants.ErrEvaluationContentJudgmentMismatch)
	}
	if judgment.RetryCount != call.GetRetryCount() || !supersededEqual(judgeSupersededFromTrace(judgment.SupersededAttempts), superseded) {
		return fmt.Errorf("decision companion %q retries are not the retries sealed in the trace: %w", criterionID, constants.ErrEvaluationContentJudgmentMismatch)
	}
	execReq := AssignmentExecutionRequest{
		Assignment:    req.Assignment,
		ScenarioInput: req.ScenarioInput,
		ScenarioGold:  req.ScenarioGold,
		ScenarioTools: req.ScenarioTools,
		Binding:       req.Binding,
	}
	typed := contentJudgeTypedObjective(execReq, trace)
	state := judge.CompactDecisionState(typed, trace.FinalOutput, len(typed.Records) > 0)
	decReq, decErr := judge.DecisionCriteriaRequest(judgedCriteria(execReq), state, cfg.DecisionAllowHosted)
	if decErr != nil {
		return fmt.Errorf("criterion %q decision request: %w", criterionID, decErr)
	}
	_, prob, _, err := judge.VerifyDecisionCriterionResult(cfg, decReq, criterionID, call.GetProviderAttemptId(), call.GetRetryCount(), call.GetInferenceResult(), call.GetReceipt())
	if err != nil {
		return err
	}
	if !(cfg.DecisionUncertainLow > 0 && cfg.DecisionUncertainHigh > cfg.DecisionUncertainLow && prob >= cfg.DecisionUncertainLow && prob <= cfg.DecisionUncertainHigh) {
		return fmt.Errorf("decision companion %q probability %.4f is outside uncertain band: %w", criterionID, prob, constants.ErrEvaluationContentJudgmentMismatch)
	}
	return nil
}

// verifyGraderCall proves one grader call's signed evidence: its receipt, and
// when the judgment was retried, the retry evidence under the one shared retry
// rule. ids spends the attempts and transactions of every grader call of the
// result, so no judge attempt backs two of them (batched System One decision
// criterion calls legitimately share one governed transaction and attempt).
func verifyGraderCall(cfg judge.Config, escCfg *judge.Config, receipts, escReceipts judgeReceiptCheck, req CampaignAssignmentVerificationRequest, call *evalv1.GraderModelCallRecord, grade *evalv1.SemanticGrade, ids *judgeIdentities, verifiedDecisionTxs map[string]string) error {
	if call.GetProviderAttemptId() == "" || call.GetTransactionId() == "" || call.GetInferenceResult() == nil || call.GetReceipt() == nil {
		return fmt.Errorf("signed judge evidence: %w", constants.ErrMissingRequiredField)
	}
	superseded := judgeSupersededFromRecords(call.GetSupersededAttempts())
	score := judge.Score{
		Status:        judge.StatusScored,
		TransactionID: call.GetTransactionId(),
		Receipt:       call.GetReceipt(),
		Result:        call.GetInferenceResult(),
		RetryCount:    call.GetRetryCount(),
		Superseded:    superseded,
	}
	activeReceipts := receipts
	if criterionID, ok := strings.CutPrefix(call.GetCriterionId(), contentCriterionPrefix); ok && req.AgentTrace != nil {
		if judgment, exists := req.AgentTrace.contentJudgment(criterionID); exists && judgment.Escalation != nil {
			activeReceipts = escReceipts
		}
	}
	isBatchedDecision := req.Binding.JudgeDecisionMode && call.GetRubricVersion() == judge.DecisionCriterionRubricVersion && strings.HasPrefix(call.GetCriterionId(), contentCriterionPrefix)
	if priorAttempt, alreadyVerified := verifiedDecisionTxs[call.GetTransactionId()]; isBatchedDecision && alreadyVerified {
		if priorAttempt != call.GetProviderAttemptId() {
			return fmt.Errorf("batched decision attempt %q differs from %q: %w", call.GetProviderAttemptId(), priorAttempt, constants.ErrEvaluationContentJudgmentMismatch)
		}
		if err := activeReceipts.verify(score); err != nil {
			return err
		}
	} else {
		if len(superseded) > 0 && !ids.claimAttempt(call.GetProviderAttemptId()) {
			return fmt.Errorf("provider attempt %q is reused: %w", call.GetProviderAttemptId(), constants.ErrEvaluationContentJudgmentMismatch)
		}
		if err := activeReceipts.verifyIn(score, ids); err != nil {
			return err
		}
		if isBatchedDecision {
			verifiedDecisionTxs[call.GetTransactionId()] = call.GetProviderAttemptId()
		}
	}
	if criterionID, ok := strings.CutPrefix(call.GetCriterionId(), contentCriterionPrefix); ok {
		return verifyCriterionGraderCall(cfg, escCfg, req, criterionID, call, grade)
	}
	return verifyQualityGraderCall(cfg, req, call, grade)
}

// verifyCriterionGraderCall binds a criterion grader call to the verdict the
// trace sealed for that criterion and to the grade read from it.
func verifyCriterionGraderCall(cfg judge.Config, escCfg *judge.Config, req CampaignAssignmentVerificationRequest, criterionID string, call *evalv1.GraderModelCallRecord, grade *evalv1.SemanticGrade) error {
	trace := req.AgentTrace
	judgment, ok := trace.contentJudgment(criterionID)
	if !ok {
		return fmt.Errorf("criterion %q is not the judgment sealed in the trace: %w", criterionID, constants.ErrEvaluationContentJudgmentMismatch)
	}
	if judgment.Escalation != nil {
		if escCfg == nil || !req.Binding.JudgeDecisionMode || !judgment.DecisionUncertain {
			return fmt.Errorf("criterion %q escalation is not allowed by campaign judge policy: %w", criterionID, constants.ErrEvaluationContentJudgmentMismatch)
		}
		esc := judgment.Escalation
		if esc.ProviderAttemptID != call.GetProviderAttemptId() || esc.TransactionID != call.GetTransactionId() || esc.RubricVersion != call.GetRubricVersion() || esc.JudgeVariantID != call.GetJudgeVariantId() {
			return fmt.Errorf("criterion %q escalation is not the judgment sealed in the trace: %w", criterionID, constants.ErrEvaluationContentJudgmentMismatch)
		}
		if esc.RetryCount != call.GetRetryCount() || !supersededEqual(judgeSupersededFromTrace(esc.SupersededAttempts), judgeSupersededFromRecords(call.GetSupersededAttempts())) {
			return fmt.Errorf("criterion %q escalation retries are not the retries sealed in the trace: %w", criterionID, constants.ErrEvaluationContentJudgmentMismatch)
		}
		if call.GetJudgeVariantId() != escCfg.Variant.GetVariantId() || grade.GetJudgeVariantId() != escCfg.Variant.GetVariantId() {
			return fmt.Errorf("criterion %q escalated judge variant does not match frozen escalation judge %q: %w", criterionID, escCfg.Variant.GetVariantId(), constants.ErrEvaluationContentJudgmentMismatch)
		}
		met, rationale, err := judge.VerifyCriterionResult(*escCfg, call.GetProviderAttemptId(), call.GetRetryCount(), call.GetInferenceResult(), call.GetReceipt())
		if err != nil {
			return err
		}
		passed := grade.GetStatus() == evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS
		if met != passed || rationale != grade.GetDetail() {
			return fmt.Errorf("criterion %q escalated verdict does not match the signed result: %w", criterionID, constants.ErrEvaluationContentJudgmentMismatch)
		}
		return nil
	}
	if call.GetJudgeVariantId() != cfg.Variant.GetVariantId() || grade.GetJudgeVariantId() != cfg.Variant.GetVariantId() {
		return fmt.Errorf("criterion %q judge variant does not match frozen judge %q: %w", criterionID, cfg.Variant.GetVariantId(), constants.ErrEvaluationContentJudgmentMismatch)
	}
	if judgment.ProviderAttemptID != call.GetProviderAttemptId() || judgment.TransactionID != call.GetTransactionId() || judgment.RubricVersion != call.GetRubricVersion() {
		return fmt.Errorf("criterion %q is not the judgment sealed in the trace: %w", criterionID, constants.ErrEvaluationContentJudgmentMismatch)
	}
	if judgment.RetryCount != call.GetRetryCount() || !supersededEqual(judgeSupersededFromTrace(judgment.SupersededAttempts), judgeSupersededFromRecords(call.GetSupersededAttempts())) {
		return fmt.Errorf("criterion %q retries are not the retries sealed in the trace: %w", criterionID, constants.ErrEvaluationContentJudgmentMismatch)
	}
	var (
		met       bool
		rationale string
		err       error
	)
	if req.Binding.JudgeDecisionMode {
		if call.GetRubricVersion() != judge.DecisionCriterionRubricVersion {
			return fmt.Errorf("criterion %q rubric %q is not %q: %w", criterionID, call.GetRubricVersion(), judge.DecisionCriterionRubricVersion, constants.ErrEvaluationContentJudgmentMismatch)
		}
		execReq := AssignmentExecutionRequest{
			Assignment:    req.Assignment,
			ScenarioInput: req.ScenarioInput,
			ScenarioGold:  req.ScenarioGold,
			ScenarioTools: req.ScenarioTools,
			Binding:       req.Binding,
		}
		typed := contentJudgeTypedObjective(execReq, trace)
		state := judge.CompactDecisionState(typed, trace.FinalOutput, len(typed.Records) > 0)
		decReq, decErr := judge.DecisionCriteriaRequest(judgedCriteria(execReq), state, cfg.DecisionAllowHosted)
		if decErr != nil {
			return fmt.Errorf("criterion %q decision request: %w", criterionID, decErr)
		}
		met, _, rationale, err = judge.VerifyDecisionCriterionResult(cfg, decReq, criterionID, call.GetProviderAttemptId(), call.GetRetryCount(), call.GetInferenceResult(), call.GetReceipt())
	} else {
		if call.GetRubricVersion() == judge.DecisionCriterionRubricVersion {
			return fmt.Errorf("criterion %q decision rubric %q is not allowed under generative judge policy: %w", criterionID, call.GetRubricVersion(), constants.ErrEvaluationContentJudgmentMismatch)
		}
		met, rationale, err = judge.VerifyCriterionResult(cfg, call.GetProviderAttemptId(), call.GetRetryCount(), call.GetInferenceResult(), call.GetReceipt())
	}
	if err != nil {
		return err
	}
	passed := grade.GetStatus() == evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS
	if met != passed || rationale != grade.GetDetail() {
		return fmt.Errorf("criterion %q verdict does not match the signed result: %w", criterionID, constants.ErrEvaluationContentJudgmentMismatch)
	}
	return nil
}

// verifyQualityGraderCall checks a quality grade against the signed result: a
// decoded score is the grade's score and verdict, and a result that does not
// answer as the rubric requires is a failed judgment.
func verifyQualityGraderCall(cfg judge.Config, req CampaignAssignmentVerificationRequest, call *evalv1.GraderModelCallRecord, grade *evalv1.SemanticGrade) error {
	if call.GetCriterionId() != diagnosisQualityCriterionID && call.GetCriterionId() != memoryQualityCriterionID {
		return fmt.Errorf("unknown judged criterion %q: %w", call.GetCriterionId(), constants.ErrEvaluationContentJudgmentMismatch)
	}
	if call.GetJudgeVariantId() != cfg.Variant.GetVariantId() || grade.GetJudgeVariantId() != cfg.Variant.GetVariantId() {
		return fmt.Errorf("quality criterion %q judge variant does not match frozen judge %q: %w", call.GetCriterionId(), cfg.Variant.GetVariantId(), constants.ErrEvaluationContentJudgmentMismatch)
	}
	var (
		value     int
		rationale string
		err       error
	)
	if req.Binding.JudgeDecisionMode {
		if call.GetRubricVersion() != judge.DecisionQualityRubricVersion {
			return fmt.Errorf("rubric %q is not %q: %w", call.GetRubricVersion(), judge.DecisionQualityRubricVersion, constants.ErrEvaluationContentJudgmentMismatch)
		}
		subject := judge.SubjectFinalReply
		decObjective, _, _ := qualityJudgeObjective(req.ScenarioInput, req.ScenarioGold, req.AgentTrace.FinalOutput)
		decReply := req.AgentTrace.FinalOutput
		if call.GetCriterionId() == memoryQualityCriterionID {
			subject = judge.SubjectMemory
			memory, ok := judge.LastPostTurnMemory(req.AgentTrace.ToProto())
			if !ok {
				return fmt.Errorf("memory quality grader call has no post-turn memory write in trace: %w", constants.ErrEvaluationContentJudgmentMismatch)
			}
			decObjective = judge.FormatMemoryFacts(qualityMemoryFacts(req.ScenarioGold))
			decReply = memory
		}
		decReq, decErr := judge.DecisionQualityRequest(subject, decObjective, decReply, cfg.DecisionAllowHosted)
		if decErr != nil {
			return fmt.Errorf("quality decision request: %w", decErr)
		}
		value, _, rationale, err = judge.VerifyDecisionQualityResult(cfg, decReq, subject, call.GetProviderAttemptId(), call.GetRetryCount(), call.GetInferenceResult(), call.GetReceipt())
	} else {
		if call.GetRubricVersion() != judge.RubricVersion {
			return fmt.Errorf("rubric %q is not %q: %w", call.GetRubricVersion(), judge.RubricVersion, constants.ErrEvaluationContentJudgmentMismatch)
		}
		value, rationale, err = judge.VerifyQualityResult(cfg, call.GetProviderAttemptId(), call.GetRetryCount(), call.GetInferenceResult(), call.GetReceipt())
	}
	status := grade.GetStatus()
	switch {
	case err != nil:
		if status != evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL || !strings.HasPrefix(grade.GetDetail(), "judge failed: ") {
			return fmt.Errorf("a failed judgment is graded %s: %w", status, constants.ErrEvaluationContentJudgmentMismatch)
		}
	case !strings.HasPrefix(grade.GetDetail(), qualityGradeDetail(value, call.GetRubricVersion(), rationale)):
		return fmt.Errorf("grade detail does not record the signed score: %w", constants.ErrEvaluationContentJudgmentMismatch)
	case value < 3 && status != evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL,
		value >= 3 && status == evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL,
		status == evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_UNAVAILABLE && call.GetCriterionId() != diagnosisQualityCriterionID:
		return fmt.Errorf("grade %s does not follow from the signed score %d: %w", status, value, constants.ErrEvaluationContentJudgmentMismatch)
	}
	return nil
}

// verifyHomogeneousAssignment binds a model-role result to its persisted agent
// trace and recomputes lifecycle, trajectory, and grades from that trace.
func (v *CampaignAssignmentVerifier) verifyHomogeneousAssignment(req CampaignAssignmentVerificationRequest) []string {
	trace := req.AgentTrace
	if trace == nil {
		return verifyExecutorFailureResult(req.Assignment, req.Result)
	}
	failures := make([]string, 0)
	if err := ValidateAgentTraceDigest(trace); err != nil {
		return append(failures, "agent trace digest validation failed: "+err.Error())
	}
	if trace.RunID != req.Assignment.GetRunId() || trace.AssignmentID != req.Assignment.GetAssignmentId() {
		return append(failures, fmt.Sprintf("agent trace binding mismatch: %v", constants.ErrEvaluationEvidenceTraceMismatch))
	}
	body, err := MarshalCanonicalJSONObject(trace)
	if err != nil {
		return append(failures, "agent trace canonicalization failed: "+err.Error())
	}
	if !resultReferencesEvidenceBody(req.Result, body) {
		failures = append(failures, "result does not reference the persisted agent trace evidence")
	}
	if trace.Session != nil {
		return append(failures, verifySessionAssignment(req, trace)...)
	}
	if len(req.Result.GetToolCalls()) != len(trace.ToolCalls) {
		failures = append(failures, fmt.Sprintf("result records %d tool calls, agent trace records %d", len(req.Result.GetToolCalls()), len(trace.ToolCalls)))
	} else {
		for i, call := range trace.ToolCalls {
			record := req.Result.GetToolCalls()[i]
			if record.GetCallId() != call.CallID || record.GetToolName() != call.ToolName || record.GetArgumentsHash() != agentArgumentsHash(call.ArgumentsJSON) {
				failures = append(failures, fmt.Sprintf("tool call %d does not match agent trace", i))
			}
		}
	}
	execReq := AssignmentExecutionRequest{
		Assignment:        req.Assignment,
		AttemptID:         trace.EvaluationAttemptID,
		GradingMethod:     req.GradingMethod,
		ScenarioInput:     req.ScenarioInput,
		ScenarioGold:      req.ScenarioGold,
		ScenarioTools:     req.ScenarioTools,
		Binding:           req.Binding,
		FormationStackSet: req.FormationStackSet,
	}
	expected, _, err := modelInferenceRecordsFromAgentTrace(execReq, trace, func(string) string { return "" })
	if err != nil {
		return append(failures, "agent trace model inference records failed: "+err.Error())
	}
	if len(expected) != len(req.Result.GetModelInferences()) {
		failures = append(failures, "result inference count does not match agent trace")
	} else {
		for i, record := range req.Result.GetModelInferences() {
			if record == nil {
				failures = append(failures, fmt.Sprintf("result inference %d is missing", i))
				continue
			}
			// Record IDs and governed receipt references are assigned after
			// import. The execution identity and telemetry must be reproducible.
			actual := proto.Clone(record).(*evalv1.ModelInferenceRecord)
			actual.InferenceRecordId = ""
			actual.GovernedReceiptRef = nil
			if !proto.Equal(actual, expected[i]) {
				failures = append(failures, fmt.Sprintf("result inference %d does not match agent trace", i))
			}
		}
	}
	// Pre-v1.20.0 assignment results were sealed before Escalations was added to
	// EvaluationAssignmentResult. Verify escalation parity whenever the stored
	// result carries escalation records so historical results remain verifiable.
	if len(req.Result.GetEscalations()) > 0 {
		expectedEscalations := escalationRecordsFromAgentTrace(req.Assignment.GetAssignmentId(), trace)
		if len(expectedEscalations) != len(req.Result.GetEscalations()) {
			failures = append(failures, "result escalation count does not match agent trace")
		} else {
			for i, rec := range req.Result.GetEscalations() {
				if rec == nil || !proto.Equal(rec, expectedEscalations[i]) {
					failures = append(failures, fmt.Sprintf("result escalation %d does not match agent trace", i))
				}
			}
		}
	}
	// The lifecycle is recomputed from the evidence rules and grader verdict the
	// live import applies, so a stored INVALID_EVIDENCE from any of them is
	// recomputed and accepted here, and a trace that fails them under any other
	// stored lifecycle does not verify. The verdict is recomputed under any
	// catalog: only the grade comparison depends on CatalogRecomputesGrades.
	lifecycle := agentTraceLifecycle(execReq, trace)
	assessment := assessAgentTrace(execReq, trace, lifecycle, agentTraceEvidenceError(execReq, trace))
	if assessment.invalid != nil {
		lifecycle = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_INVALID_EVIDENCE
		if want := invalidEvidenceReason(assessment.invalid); req.Result.GetPublicFailureReason() != want {
			failures = append(failures, fmt.Sprintf("stored invalid evidence reason %q does not match agent trace reason %q", req.Result.GetPublicFailureReason(), want))
		}
	}
	if req.Result.GetLifecycleStatus() != lifecycle {
		failures = append(failures, fmt.Sprintf("stored lifecycle %s does not match agent trace lifecycle %s", req.Result.GetLifecycleStatus(), lifecycle))
	}
	if failure, failed := contentJudgeFailure(trace); failed && assessment.invalid == nil {
		if want := judgeFailureReasons[failure]; req.Result.GetPublicFailureReason() != want || req.Result.GetFailureReason() != want {
			failures = append(failures, fmt.Sprintf("stored grader failure reason %q does not match agent trace reason %q", req.Result.GetPublicFailureReason(), want))
		}
	}
	if assessment.invalid != nil || !CatalogRecomputesGrades(req.CatalogRef) {
		return failures
	}
	if assessment.failed != nil {
		return append(failures, "homogeneous grade recomputation failed: "+assessment.failed.Error())
	}
	grading := assessment.grading
	if !gradesEquivalent(req.Result.GetDeterministicGrades(), grading.DeterministicGrades) {
		failures = append(failures, "stored deterministic grades do not match agent trace recomputation")
	}
	if !contentGradesMatch(req.Result.GetSemanticGrades(), grading.SemanticGrades) {
		failures = append(failures, "stored judged content grades do not match the verdicts sealed in the agent trace")
	}
	if req.Result.GetTrajectoryOutcome() != grading.Trajectory.Outcome {
		failures = append(failures, fmt.Sprintf("stored trajectory outcome %s does not match agent trace recomputation %s", req.Result.GetTrajectoryOutcome(), grading.Trajectory.Outcome))
	}
	return failures
}

// verifySessionAssignment recomputes a conversation attempt's result from its
// sealed session trace, as the live import built it, and compares the
// lifecycle, failure reason, and judged content grades.
func verifySessionAssignment(req CampaignAssignmentVerificationRequest, trace *AgentTrace) []string {
	if !MissionConversational(req.Mission) {
		return []string{"a session trace belongs only to a conversation mission"}
	}
	execReq := AssignmentExecutionRequest{
		Assignment:    req.Assignment,
		AttemptID:     trace.EvaluationAttemptID,
		GradingMethod: req.GradingMethod,
		ScenarioInput: req.ScenarioInput,
		ScenarioGold:  req.ScenarioGold,
		ScenarioTools: req.ScenarioTools,
		Binding:       req.Binding,
		Mission:       req.Mission,
	}
	var ref *compliancev1.ComplianceEvidenceReference
	if refs := req.Result.GetEvidenceRefs(); len(refs) > 0 {
		ref = refs[0]
	}
	expected, err := ImportAssignmentResultFromAgentSession(execReq, trace, ref, req.Result.GetCompletedAt().AsTime(), func(string) string { return "" })
	if err != nil {
		return []string{"session result recomputation failed: " + err.Error()}
	}
	var failures []string
	if req.Result.GetLifecycleStatus() != expected.GetLifecycleStatus() {
		failures = append(failures, fmt.Sprintf("stored lifecycle %s does not match session trace lifecycle %s", req.Result.GetLifecycleStatus(), expected.GetLifecycleStatus()))
	}
	if req.Result.GetPublicFailureReason() != expected.GetPublicFailureReason() {
		failures = append(failures, fmt.Sprintf("stored failure reason %q does not match session trace reason %q", req.Result.GetPublicFailureReason(), expected.GetPublicFailureReason()))
	}
	if !contentGradesMatch(req.Result.GetSemanticGrades(), expected.GetSemanticGrades()) {
		failures = append(failures, "stored judged content grades do not match the verdicts sealed in the session trace")
	}
	if len(req.Result.GetModelInferences()) != 0 || len(req.Result.GetToolCalls()) != 0 {
		failures = append(failures, "a session result records no scored inference or tool call")
	}
	return failures
}

// verifyAssignmentTraceModels binds the signed identity of each inference
// to the assignment's frozen candidate or formation.
func verifyAssignmentTraceModels(req AssignmentExecutionRequest, trace *AgentTrace) error {
	if trace == nil || req.Assignment == nil {
		return constants.ErrMissingRequiredField
	}
	if trace.CampaignID != req.Assignment.GetCampaignId() || trace.ScenarioID != req.Assignment.GetScenarioId() {
		return constants.ErrEvaluationEvidenceTraceMismatch
	}
	system := IsHeterogeneousAssignment(req.Assignment)
	var resolved map[evalv1.ModelCampaignRole]*evalv1.ModelVariant
	if system || len(req.Binding.ModelVariants) > 0 {
		var err error
		resolved, err = ResolveAssignmentModels(req)
		if err != nil {
			return err
		}
		if trace.ModelRegistryDigest != req.Binding.ModelRegistryDigest {
			return constants.ErrInferenceModelRegistryInvalid
		}
	} else {
		target := req.Assignment.GetHomogeneous()
		if target == nil || target.GetCandidateVariant() == nil {
			return constants.ErrEvaluationTargetKindMismatch
		}
		resolved = map[evalv1.ModelCampaignRole]*evalv1.ModelVariant{target.GetDesignatedRole(): target.GetCandidateVariant()}
	}
	designated, err := AssignmentDesignatedRole(req.Assignment)
	if err != nil {
		return err
	}
	variant := resolved[designated]
	label, err := modelCampaignRoleLabel(designated)
	if err != nil || variant == nil || trace.DesignatedRole != label || trace.ServedModelTag != variant.GetServedModelTag() || trace.ModelDigest != variant.GetModelDigest() {
		return constants.ErrFormationRegistryBinding
	}
	chatMode := IsFormationChatAssignment(req.Assignment)
	for _, call := range trace.ModelCalls {
		role := designated
		if call.IsTurn() {
			if chatMode && designated == evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY {
				callRole := campaignRoleFromInferenceString(call.ModelRole)
				if callRole != evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY && callRole != evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT {
					return fmt.Errorf("formation chat turn %q ran on unexpected role %q: %w", call.ProviderAttemptID, call.ModelRole, constants.ErrFormationRegistryBinding)
				}
				role = callRole
			}
		} else {
			if call.Purpose != agentModelCallPurposeInterrogation &&
				call.Purpose != agentModelCallPurposeTriage &&
				call.Purpose != agentModelCallPurposeEscalation &&
				!strings.HasPrefix(call.Purpose, agentModelCallPurposeTribunalPrefix) {
				return fmt.Errorf("unknown model call purpose %q: %w", call.Purpose, constants.ErrEvaluationEvidenceTraceMismatch)
			}
			if (call.Purpose == agentModelCallPurposeTriage || call.Purpose == agentModelCallPurposeEscalation) && !chatMode {
				return fmt.Errorf("formation routing call %q (%s) outside formation chat assignment: %w", call.ProviderAttemptID, call.Purpose, constants.ErrEvaluationEvidenceTraceMismatch)
			}
			if system {
				role = formationSupportCallRole(trace, call.Purpose)
				if role == evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_UNSPECIFIED {
					return fmt.Errorf("unknown support call purpose %q: %w", call.Purpose, constants.ErrEvaluationEvidenceTraceMismatch)
				}
			}
		}
		model := resolved[role]
		inferenceRole, err := tribunal.InferenceRoleForTier(role)
		if err != nil || model == nil || call.ModelVariantID != model.GetVariantId() || call.ModelRole != inferenceRole.ToProto().String() || call.ServedModelTag != model.GetServedModelTag() || call.ModelDigest != model.GetModelDigest() {
			return fmt.Errorf("model call %q differs from frozen role %s: %w", call.ProviderAttemptID, role, constants.ErrFormationRegistryBinding)
		}
	}
	return nil
}

func resultReferencesEvidenceBody(result *evalv1.EvaluationAssignmentResult, body []byte) bool {
	digest := models.SHA256Hex(body)
	for _, ref := range result.GetEvidenceRefs() {
		if ref.GetArtifactType() == string(complianceevidence.ArtifactTypeEvaluationAssignmentTrace) && ref.GetSha256() == digest {
			return true
		}
	}
	return false
}

func finalizeCampaignVerificationReport(report *evalv1.EvaluationVerificationReport, failures []string) *evalv1.EvaluationVerificationReport {
	report.FailureReasons = failures
	report.FailureCount = uint32(len(failures))
	if len(failures) == 0 {
		report.Status = evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS
		return report
	}
	report.Status = evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL
	return report
}
