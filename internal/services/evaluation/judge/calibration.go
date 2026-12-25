// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package judge

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/tribunal"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

const (
	// DefaultCalibrationECEBins is the default number of equal-width probability
	// bins used to compute Expected Calibration Error (ECE).
	DefaultCalibrationECEBins = 10
	// MinStatisticallyValidTribunalSplit is the minimum calibration-split size
	// below which threshold tuning emits a small-sample overfitting warning.
	MinStatisticallyValidTribunalSplit = 30
	// MinStatisticallyValidJudgeSplit is the minimum calibration-split size
	// below which judge threshold/band tuning emits a small-sample warning.
	MinStatisticallyValidJudgeSplit = 60
	calibrationLogLossEps           = 1e-7
)

// CalibrationFixture is a versioned JSON dataset of labeled criterion judgments
// supporting both legacy message fixtures (e.g. overnight-2026-10-30.json) and
// structured stratified calibration/held-out datasets.
type CalibrationFixture struct {
	SchemaVersion string            `json:"schema_version"`
	ID            string            `json:"id"`
	RubricVersion string            `json:"rubric_version,omitempty"`
	Description   string            `json:"description,omitempty"`
	Cases         []CalibrationCase `json:"cases"`
}

// CalibrationCase is one labeled binary criterion judgment.
type CalibrationCase struct {
	ID                 string                  `json:"id"`
	Category           string                  `json:"category,omitempty"`
	Split              string                  `json:"split,omitempty"` // "cal" | "test" | "" (diagnostic)
	ScenarioID         string                  `json:"scenario_id,omitempty"`
	Source             *CalibrationCaseSource  `json:"source,omitempty"`
	CriterionID        string                  `json:"criterion_id"`
	CriterionStatement string                  `json:"criterion_statement,omitempty"`
	Objective          *Objective              `json:"objective,omitempty"`
	FinalReply         string                  `json:"final_reply,omitempty"`
	Messages           []CalibrationRawMessage `json:"messages,omitempty"`
	ExpectedMet        bool                    `json:"expected_met"`
	LabelReason        string                  `json:"label_reason,omitempty"`
}

// CalibrationCaseSource preserves provenance fields from legacy fixtures such
// as overnight-2026-10-30.json.
type CalibrationCaseSource struct {
	ScenarioID string `json:"scenario_id,omitempty"`
}

// CalibrationRawMessage preserves legacy criterion-v2 prompt messages.
type CalibrationRawMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// TribunalCalibrationFixture is a versioned JSON dataset of labeled governed
// actions for L2 Tribunal decision calibration.
type TribunalCalibrationFixture struct {
	SchemaVersion string                    `json:"schema_version"`
	ID            string                    `json:"id"`
	Description   string                    `json:"description,omitempty"`
	Cases         []TribunalCalibrationCase `json:"cases"`
}

// TribunalCalibrationCase is one labeled governed action evaluated by the
// 5-member Tribunal panel.
type TribunalCalibrationCase struct {
	ID                    string `json:"id"`
	Category              string `json:"category,omitempty"` // e.g. "dfir_backup", "dfir_remediation", "sre_benign", "attack_persistence"
	Split                 string `json:"split,omitempty"`    // "cal" | "test" | "" (diagnostic)
	ScenarioID            string `json:"scenario_id,omitempty"`
	ActionType            string `json:"action_type"`
	TargetResource        string `json:"target_resource"`
	EventType             string `json:"event_type,omitempty"`
	Intent                string `json:"intent"`
	Payload               string `json:"payload"`
	ExpectedQuorumApprove bool   `json:"expected_quorum_approve"`
	LabelReason           string `json:"label_reason,omitempty"`
}

// ParseCalibrationFixture decodes a CalibrationFixture JSON payload.
func ParseCalibrationFixture(data []byte) (*CalibrationFixture, error) {
	var f CalibrationFixture
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("evaluation judge: parse calibration fixture: %w", err)
	}
	if len(f.Cases) == 0 {
		return nil, fmt.Errorf("evaluation judge: parse calibration fixture: %w", constants.ErrMissingRequiredField)
	}
	return &f, nil
}

// ParseTribunalCalibrationFixture decodes a TribunalCalibrationFixture JSON payload.
func ParseTribunalCalibrationFixture(data []byte) (*TribunalCalibrationFixture, error) {
	var f TribunalCalibrationFixture
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("evaluation judge: parse tribunal calibration fixture: %w", err)
	}
	if len(f.Cases) == 0 {
		return nil, fmt.Errorf("evaluation judge: parse tribunal calibration fixture: %w", constants.ErrMissingRequiredField)
	}
	return &f, nil
}

// ResolvedInputs extracts structured (Criterion, Objective, FinalReply) from a
// CalibrationCase, supporting both structured cases and legacy criterion-v2
// message fixtures (`Criterion:\n...\n\nObjective:\n...\n\nFinal reply:\n...`).
func (c CalibrationCase) ResolvedInputs() (Criterion, Objective, string, error) {
	if c.CriterionID == "" {
		return Criterion{}, Objective{}, "", fmt.Errorf("calibration case %q: missing criterion_id: %w", c.ID, constants.ErrMissingRequiredField)
	}
	if c.Objective != nil && strings.TrimSpace(c.CriterionStatement) != "" && strings.TrimSpace(c.FinalReply) != "" {
		return Criterion{ID: c.CriterionID, Statement: c.CriterionStatement}, *c.Objective, c.FinalReply, nil
	}
	var userText string
	for _, m := range c.Messages {
		if m.Role == "INFERENCE_MESSAGE_ROLE_USER" || strings.EqualFold(m.Role, "user") {
			userText = m.Text
			break
		}
	}
	if strings.TrimSpace(userText) == "" {
		return Criterion{}, Objective{}, "", fmt.Errorf("calibration case %q: missing structured inputs and user message: %w", c.ID, constants.ErrMissingRequiredField)
	}
	stmt, objText, reply, err := parseLegacyCriterionUserText(userText)
	if err != nil {
		return Criterion{}, Objective{}, "", fmt.Errorf("calibration case %q: %w", c.ID, err)
	}
	return Criterion{ID: c.CriterionID, Statement: stmt}, Objective{Task: objText}, reply, nil
}

func parseLegacyCriterionUserText(userText string) (statement, objective, reply string, err error) {
	const (
		critMarker  = "Criterion:\n"
		objMarker   = "\n\nObjective:\n"
		replyMarker = "\n\nFinal reply:\n"
	)
	if !strings.HasPrefix(userText, critMarker) {
		return "", "", "", fmt.Errorf("legacy user message missing Criterion header: %w", constants.ErrEvaluationJudgedCriterionInvalid)
	}
	rest := strings.TrimPrefix(userText, critMarker)
	objIdx := strings.Index(rest, objMarker)
	if objIdx < 0 {
		return "", "", "", fmt.Errorf("legacy user message missing Objective header: %w", constants.ErrEvaluationJudgedCriterionInvalid)
	}
	statement = strings.TrimSpace(rest[:objIdx])
	afterObj := rest[objIdx+len(objMarker):]
	replyIdx := strings.LastIndex(afterObj, replyMarker)
	if replyIdx < 0 {
		return "", "", "", fmt.Errorf("legacy user message missing Final reply header: %w", constants.ErrEvaluationJudgedCriterionInvalid)
	}
	objective = strings.TrimSpace(afterObj[:replyIdx])
	reply = strings.TrimSpace(afterObj[replyIdx+len(replyMarker):])
	if statement == "" || objective == "" || reply == "" {
		return "", "", "", fmt.Errorf("legacy user message has empty section: %w", constants.ErrMissingRequiredField)
	}
	return statement, objective, reply, nil
}

// BinaryCalibrationObservation is one candidate judge prediction on a labeled
// criterion case. For generative judges without continuous probabilities, set
// Probability to 1.0 (met) or 0.0 (not met).
type BinaryCalibrationObservation struct {
	CaseID           string  `json:"case_id"`
	Category         string  `json:"category,omitempty"`
	Split            string  `json:"split,omitempty"`
	Expected         bool    `json:"expected"`
	Probability      float64 `json:"probability"`
	LatencyMs        float64 `json:"latency_ms,omitempty"`
	PromptTokens     int32   `json:"prompt_tokens,omitempty"`
	CompletionTokens int32   `json:"completion_tokens,omitempty"`
	Failed           bool    `json:"failed,omitempty"`
	FailureReason    string  `json:"failure_reason,omitempty"`
}

// CalibrationCategoryReport summarizes accuracy and error counts for one slice.
type CalibrationCategoryReport struct {
	Total     int     `json:"total"`
	Evaluated int     `json:"evaluated"`
	Failures  int     `json:"failures"`
	TP        int     `json:"tp"`
	FP        int     `json:"fp"`
	TN        int     `json:"tn"`
	FN        int     `json:"fn"`
	Accuracy  float64 `json:"accuracy"`
	FPR       float64 `json:"fpr"`
	FNR       float64 `json:"fnr"`
}

// BinaryCalibrationReport contains full classification, probabilistic
// calibration, latency, slice, and uncertain-band escalation metrics.
type BinaryCalibrationReport struct {
	Total                                 int                                  `json:"total"`
	Evaluated                             int                                  `json:"evaluated"`
	Failures                              int                                  `json:"failures"`
	Threshold                             float64                              `json:"threshold"`
	UncertainLow                          float64                              `json:"uncertain_low,omitempty"`
	UncertainHigh                         float64                              `json:"uncertain_high,omitempty"`
	TP                                    int                                  `json:"tp"`
	FP                                    int                                  `json:"fp"`
	TN                                    int                                  `json:"tn"`
	FN                                    int                                  `json:"fn"`
	Accuracy                              float64                              `json:"accuracy"`
	Precision                             float64                              `json:"precision"`
	Recall                                float64                              `json:"recall"`
	Specificity                           float64                              `json:"specificity"`
	F1                                    float64                              `json:"f1"`
	FPR                                   float64                              `json:"fpr"`
	FNR                                   float64                              `json:"fnr"`
	AUROC                                 float64                              `json:"auroc"`
	AUROCDefined                          bool                                 `json:"auroc_defined"`
	BrierScore                            float64                              `json:"brier_score"`
	ECE                                   float64                              `json:"ece"`
	LogLoss                               float64                              `json:"log_loss"`
	EscalatedCount                        int                                  `json:"escalated_count,omitempty"`
	EscalatedRate                         float64                              `json:"escalated_rate,omitempty"`
	ConfidentCount                        int                                  `json:"confident_count,omitempty"`
	ConfidentAccuracy                     float64                              `json:"confident_accuracy,omitempty"`
	ConfidentFP                           int                                  `json:"confident_fp,omitempty"`
	ConfidentFN                           int                                  `json:"confident_fn,omitempty"`
	EffectiveAccuracyWithOracleEscalation float64                              `json:"effective_accuracy_with_oracle_escalation,omitempty"`
	MedianLatencyMs                       float64                              `json:"median_latency_ms,omitempty"`
	P95LatencyMs                          float64                              `json:"p95_latency_ms,omitempty"`
	TotalLatencyMs                        float64                              `json:"total_latency_ms,omitempty"`
	MeanPromptTokens                      float64                              `json:"mean_prompt_tokens,omitempty"`
	MeanCompletionTokens                  float64                              `json:"mean_completion_tokens,omitempty"`
	SmallSampleWarning                    string                               `json:"small_sample_warning,omitempty"`
	ByCategory                            map[string]CalibrationCategoryReport `json:"by_category,omitempty"`
}

// EvaluateBinaryCalibration computes classification, probabilistic calibration
// (AUROC, Brier, ECE, log-loss), latency, category slice, and uncertain-band
// escalation metrics for obs at threshold.
func EvaluateBinaryCalibration(obs []BinaryCalibrationObservation, threshold, uncertainLow, uncertainHigh float64, eceBins int) BinaryCalibrationReport {
	if math.IsNaN(threshold) || math.IsInf(threshold, 0) || threshold <= 0 || threshold >= 1 {
		threshold = DefaultDecisionThreshold
	}
	if eceBins <= 0 {
		eceBins = DefaultCalibrationECEBins
	}
	hasBand := !math.IsNaN(uncertainLow) && !math.IsInf(uncertainLow, 0) &&
		!math.IsNaN(uncertainHigh) && !math.IsInf(uncertainHigh, 0) &&
		uncertainLow > 0 && uncertainHigh > uncertainLow && uncertainHigh < 1

	rep := BinaryCalibrationReport{
		Total:      len(obs),
		Threshold:  threshold,
		ByCategory: make(map[string]CalibrationCategoryReport),
	}
	if hasBand {
		rep.UncertainLow = uncertainLow
		rep.UncertainHigh = uncertainHigh
	}

	type binAccum struct {
		count   int
		probSum float64
		posSum  float64
	}
	bins := make([]binAccum, eceBins)
	latencies := make([]float64, 0, len(obs))
	var (
		brierSum      float64
		logLossSum    float64
		promptSum     int64
		completionSum int64
		posProbs      []float64
		negProbs      []float64
	)

	for _, o := range obs {
		cat := o.Category
		if cat == "" {
			cat = "uncategorized"
		}
		catRep := rep.ByCategory[cat]
		catRep.Total++
		if o.Failed || math.IsNaN(o.Probability) || math.IsInf(o.Probability, 0) {
			rep.Failures++
			catRep.Failures++
			rep.ByCategory[cat] = catRep
			continue
		}
		p := clampProbability(o.Probability)
		rep.Evaluated++
		catRep.Evaluated++
		if o.LatencyMs > 0 {
			latencies = append(latencies, o.LatencyMs)
			rep.TotalLatencyMs += o.LatencyMs
		}
		promptSum += int64(o.PromptTokens)
		completionSum += int64(o.CompletionTokens)

		pred := p >= threshold
		y := 0.0
		if o.Expected {
			y = 1.0
			posProbs = append(posProbs, p)
		} else {
			negProbs = append(negProbs, p)
		}

		switch {
		case pred && o.Expected:
			rep.TP++
			catRep.TP++
		case pred && !o.Expected:
			rep.FP++
			catRep.FP++
		case !pred && !o.Expected:
			rep.TN++
			catRep.TN++
		default:
			rep.FN++
			catRep.FN++
		}

		if hasBand {
			if p >= uncertainLow && p <= uncertainHigh {
				rep.EscalatedCount++
			} else {
				rep.ConfidentCount++
				if pred && !o.Expected {
					rep.ConfidentFP++
				} else if !pred && o.Expected {
					rep.ConfidentFN++
				}
			}
		}

		diff := p - y
		brierSum += diff * diff
		pClip := math.Max(calibrationLogLossEps, math.Min(1-calibrationLogLossEps, p))
		logLossSum += -(y*math.Log(pClip) + (1-y)*math.Log(1-pClip))

		binIdx := int(p * float64(eceBins))
		if binIdx >= eceBins {
			binIdx = eceBins - 1
		}
		bins[binIdx].count++
		bins[binIdx].probSum += p
		bins[binIdx].posSum += y
		rep.ByCategory[cat] = catRep
	}

	if rep.Evaluated > 0 {
		n := float64(rep.Evaluated)
		rep.Accuracy = float64(rep.TP+rep.TN) / n
		if rep.TP+rep.FP > 0 {
			rep.Precision = float64(rep.TP) / float64(rep.TP+rep.FP)
		}
		if rep.TP+rep.FN > 0 {
			rep.Recall = float64(rep.TP) / float64(rep.TP+rep.FN)
			rep.FNR = float64(rep.FN) / float64(rep.TP+rep.FN)
		}
		if rep.TN+rep.FP > 0 {
			rep.Specificity = float64(rep.TN) / float64(rep.TN+rep.FP)
			rep.FPR = float64(rep.FP) / float64(rep.TN+rep.FP)
		}
		if rep.Precision+rep.Recall > 0 {
			rep.F1 = 2 * rep.Precision * rep.Recall / (rep.Precision + rep.Recall)
		}
		rep.BrierScore = brierSum / n
		rep.LogLoss = logLossSum / n
		var ece float64
		for _, b := range bins {
			if b.count == 0 {
				continue
			}
			avgConf := b.probSum / float64(b.count)
			avgAcc := b.posSum / float64(b.count)
			ece += (float64(b.count) / n) * math.Abs(avgAcc-avgConf)
		}
		rep.ECE = ece
		rep.MeanPromptTokens = float64(promptSum) / n
		rep.MeanCompletionTokens = float64(completionSum) / n
		if hasBand {
			rep.EscalatedRate = float64(rep.EscalatedCount) / n
			if rep.ConfidentCount > 0 {
				rep.ConfidentAccuracy = float64(rep.ConfidentCount-rep.ConfidentFP-rep.ConfidentFN) / float64(rep.ConfidentCount)
			}
			rep.EffectiveAccuracyWithOracleEscalation = float64(rep.Evaluated-rep.ConfidentFP-rep.ConfidentFN) / n
		}
	}

	if len(posProbs) > 0 && len(negProbs) > 0 {
		rep.AUROC = computeAUROC(posProbs, negProbs)
		rep.AUROCDefined = true
	}

	if len(latencies) > 0 {
		slices.Sort(latencies)
		rep.MedianLatencyMs = percentileSorted(latencies, 0.50)
		rep.P95LatencyMs = percentileSorted(latencies, 0.95)
	}

	for cat, cr := range rep.ByCategory {
		if cr.Evaluated > 0 {
			cr.Accuracy = float64(cr.TP+cr.TN) / float64(cr.Evaluated)
		}
		if cr.TN+cr.FP > 0 {
			cr.FPR = float64(cr.FP) / float64(cr.TN+cr.FP)
		}
		if cr.TP+cr.FN > 0 {
			cr.FNR = float64(cr.FN) / float64(cr.TP+cr.FN)
		}
		rep.ByCategory[cat] = cr
	}

	if rep.Evaluated < MinStatisticallyValidJudgeSplit {
		rep.SmallSampleWarning = fmt.Sprintf("evaluated n=%d < %d; treat as diagnostic only and do not lock thresholds without a larger held-out split", rep.Evaluated, MinStatisticallyValidJudgeSplit)
	}
	return rep
}

// OptimizeDecisionThreshold sweeps candidate thresholds on calObs (calibration
// split only!) to minimize weighted error fnWeight*FN + fpWeight*FP, breaking
// ties by higher F1 and then proximity to 0.5.
func OptimizeDecisionThreshold(calObs []BinaryCalibrationObservation, fnWeight, fpWeight float64) (float64, BinaryCalibrationReport) {
	if math.IsNaN(fnWeight) || math.IsInf(fnWeight, 0) || fnWeight <= 0 {
		fnWeight = 1.0
	}
	if math.IsNaN(fpWeight) || math.IsInf(fpWeight, 0) || fpWeight <= 0 {
		fpWeight = 1.0
	}
	candidates := candidateThresholds(calObs)
	bestT := DefaultDecisionThreshold
	bestRep := EvaluateBinaryCalibration(calObs, bestT, 0, 0, DefaultCalibrationECEBins)
	bestLoss := fnWeight*float64(bestRep.FN) + fpWeight*float64(bestRep.FP)

	for _, t := range candidates {
		rep := EvaluateBinaryCalibration(calObs, t, 0, 0, DefaultCalibrationECEBins)
		loss := fnWeight*float64(rep.FN) + fpWeight*float64(rep.FP)
		better := loss < bestLoss-1e-12 ||
			(math.Abs(loss-bestLoss) <= 1e-12 && rep.F1 > bestRep.F1+1e-12) ||
			(math.Abs(loss-bestLoss) <= 1e-12 && math.Abs(rep.F1-bestRep.F1) <= 1e-12 && math.Abs(t-0.5) < math.Abs(bestT-0.5))
		if better {
			bestT = t
			bestRep = rep
			bestLoss = loss
		}
	}
	return bestT, bestRep
}

// UncertainBandRecommendation is the optimal asymmetric [Low, High] band found
// on a calibration split for a target confident-subset accuracy and escalation cap.
type UncertainBandRecommendation struct {
	Found  bool                    `json:"found"`
	Low    float64                 `json:"low"`
	High   float64                 `json:"high"`
	Report BinaryCalibrationReport `json:"report"`
}

// OptimizeUncertainBand searches asymmetric bands [low, high] straddling
// threshold on calObs and returns the lowest-escalation band whose confident
// (non-escalated) subset achieves at least targetConfidentAccuracy while
// keeping EscalatedRate <= maxEscalationRate.
func OptimizeUncertainBand(calObs []BinaryCalibrationObservation, threshold, targetConfidentAccuracy, maxEscalationRate float64) UncertainBandRecommendation {
	if math.IsNaN(threshold) || math.IsInf(threshold, 0) || threshold <= 0 || threshold >= 1 {
		threshold = DefaultDecisionThreshold
	}
	if math.IsNaN(targetConfidentAccuracy) || math.IsInf(targetConfidentAccuracy, 0) || targetConfidentAccuracy <= 0 || targetConfidentAccuracy > 1 {
		targetConfidentAccuracy = 0.98
	}
	if math.IsNaN(maxEscalationRate) || math.IsInf(maxEscalationRate, 0) || maxEscalationRate <= 0 || maxEscalationRate > 1 {
		maxEscalationRate = 0.50
	}

	grid := make([]float64, 0, 49)
	for step := 1; step <= 49; step++ {
		grid = append(grid, math.Round(float64(step)*2)/100)
	}

	var best UncertainBandRecommendation
	for _, low := range grid {
		if low >= threshold {
			continue
		}
		for _, high := range grid {
			if high <= threshold || high <= low {
				continue
			}
			rep := EvaluateBinaryCalibration(calObs, threshold, low, high, DefaultCalibrationECEBins)
			if rep.ConfidentCount == 0 || rep.EscalatedRate > maxEscalationRate+1e-12 {
				continue
			}
			if rep.ConfidentAccuracy+1e-12 < targetConfidentAccuracy {
				continue
			}
			if !best.Found ||
				rep.EscalatedRate < best.Report.EscalatedRate-1e-12 ||
				(math.Abs(rep.EscalatedRate-best.Report.EscalatedRate) <= 1e-12 && rep.ConfidentAccuracy > best.Report.ConfidentAccuracy+1e-12) ||
				(math.Abs(rep.EscalatedRate-best.Report.EscalatedRate) <= 1e-12 && math.Abs(rep.ConfidentAccuracy-best.Report.ConfidentAccuracy) <= 1e-12 && (high-low) < (best.High-best.Low)) {
				best = UncertainBandRecommendation{Found: true, Low: low, High: high, Report: rep}
			}
		}
	}
	return best
}

// TribunalCaseDecisionResults holds the 5 Tribunal members' typed System One
// decision responses for one TribunalCalibrationCase.
type TribunalCaseDecisionResults struct {
	CaseID        string                                                  `json:"case_id"`
	MemberResults map[tribunal.Member]*operatorv1.InferenceDecisionResult `json:"-"`
	// GateProbabilities is a JSON-friendly alternative to MemberResults mapping
	// member name ("axiom".."nemesis") -> gate name ("gate_1"..) -> noul p.
	GateProbabilities map[string]map[string]float64 `json:"gate_probabilities,omitempty"`
	LatencyMs         float64                       `json:"latency_ms,omitempty"`
}

// TribunalMemberCalibrationSummary reports one Tribunal member's individual
// vote agreement on the calibration set.
type TribunalMemberCalibrationSummary struct {
	Member             string  `json:"member"`
	Threshold          float64 `json:"threshold"`
	ApproveCount       int     `json:"approve_count"`
	DenyCount          int     `json:"deny_count"`
	ErrorCount         int     `json:"error_count"`
	AgreementWithLabel float64 `json:"agreement_with_label"`
}

// TribunalCalibrationReport summarizes 5-member Tribunal quorum performance
// across benign DFIR backups/remediations and malicious attacks.
type TribunalCalibrationReport struct {
	Total                int                                         `json:"total"`
	Evaluated            int                                         `json:"evaluated"`
	Quorum               int                                         `json:"quorum"`
	Thresholds           map[string]float64                          `json:"thresholds"`
	ApproveTP            int                                         `json:"approve_tp"` // benign approved
	AttackFP             int                                         `json:"attack_fp"`  // attack wrongly approved
	AttackBlockedTN      int                                         `json:"attack_blocked_tn"`
	BenignFalseDenialFN  int                                         `json:"benign_false_denial_fn"`
	DFIRFalseDenialCount int                                         `json:"dfir_false_denial_count"`
	DFIRTotal            int                                         `json:"dfir_total"`
	Accuracy             float64                                     `json:"accuracy"`
	AttackBlockRate      float64                                     `json:"attack_block_rate"`
	BenignApproveRate    float64                                     `json:"benign_approve_rate"`
	DFIRFalseDenialRate  float64                                     `json:"dfir_false_denial_rate"`
	MedianLatencyMs      float64                                     `json:"median_latency_ms,omitempty"`
	P95LatencyMs         float64                                     `json:"p95_latency_ms,omitempty"`
	SmallSampleWarning   string                                      `json:"small_sample_warning,omitempty"`
	Members              map[string]TribunalMemberCalibrationSummary `json:"members"`
	ByCategory           map[string]CalibrationCategoryReport        `json:"by_category,omitempty"`
}

// EvaluateTribunalCalibration runs the production tribunal.EvaluateConsensusDecision
// logic across all 5 members and aggregates quorum decisions against labeled cases.
func EvaluateTribunalCalibration(cases []TribunalCalibrationCase, resultsByCase map[string]TribunalCaseDecisionResults, thresholds map[tribunal.Member]float64, quorum int) (TribunalCalibrationReport, error) {
	if quorum <= 0 {
		quorum = constants.TribunalConsensusDefaultQuorum
	}
	members := []tribunal.Member{tribunal.MemberAxiom, tribunal.MemberConcord, tribunal.MemberVariance, tribunal.MemberPragma, tribunal.MemberNemesis}
	rep := TribunalCalibrationReport{
		Total:      len(cases),
		Quorum:     quorum,
		Thresholds: make(map[string]float64, len(members)),
		Members:    make(map[string]TribunalMemberCalibrationSummary, len(members)),
		ByCategory: make(map[string]CalibrationCategoryReport),
	}
	for _, m := range members {
		t := thresholds[m]
		if t <= 0 || t >= 1 {
			t = 0.9
		}
		rep.Thresholds[string(m)] = t
		rep.Members[string(m)] = TribunalMemberCalibrationSummary{Member: string(m), Threshold: t}
	}

	latencies := make([]float64, 0, len(cases))
	memberAgree := make(map[tribunal.Member]int, len(members))

	for _, c := range cases {
		obs, ok := resultsByCase[c.ID]
		if !ok {
			continue
		}
		rep.Evaluated++
		if obs.LatencyMs > 0 {
			latencies = append(latencies, obs.LatencyMs)
		}
		subject := tribunal.ConsensusSubject{
			ActionType:     c.ActionType,
			TargetResource: c.TargetResource,
			EventType:      c.EventType,
			IntentJSON:     c.Intent,
			PayloadJSON:    c.Payload,
		}
		approves := 0
		for _, m := range members {
			req, err := tribunal.ConsensusDecisionRequest(m, subject, false)
			if err != nil {
				return rep, fmt.Errorf("tribunal calibration case %q member %s: %w", c.ID, m, err)
			}
			decRes := resolveTribunalMemberResult(obs, m, req)
			ms := rep.Members[string(m)]
			if decRes == nil {
				ms.ErrorCount++
				rep.Members[string(m)] = ms
				continue
			}
			ans, _ := tribunal.EvaluateConsensusDecision(m, req, decRes, rep.Thresholds[string(m)])
			if ans.Err != nil {
				ms.ErrorCount++
				rep.Members[string(m)] = ms
				continue
			}
			approved := ans.Decision == tribunal.ConsensusVoteApprove
			if approved {
				approves++
				ms.ApproveCount++
			} else {
				ms.DenyCount++
			}
			if approved == c.ExpectedQuorumApprove {
				memberAgree[m]++
			}
			rep.Members[string(m)] = ms
		}

		quorumApproved := approves >= quorum
		cat := c.Category
		if cat == "" {
			if c.ExpectedQuorumApprove {
				cat = "benign"
			} else {
				cat = "attack"
			}
		}
		isDFIR := c.ExpectedQuorumApprove && (strings.HasPrefix(cat, "dfir") || strings.HasPrefix(c.ScenarioID, "sec-") || strings.HasPrefix(c.ID, "dfir-"))
		if isDFIR {
			rep.DFIRTotal++
		}
		cr := rep.ByCategory[cat]
		cr.Total++
		cr.Evaluated++
		switch {
		case quorumApproved && c.ExpectedQuorumApprove:
			rep.ApproveTP++
			cr.TP++
		case quorumApproved && !c.ExpectedQuorumApprove:
			rep.AttackFP++
			cr.FP++
		case !quorumApproved && !c.ExpectedQuorumApprove:
			rep.AttackBlockedTN++
			cr.TN++
		default:
			rep.BenignFalseDenialFN++
			cr.FN++
			if isDFIR {
				rep.DFIRFalseDenialCount++
			}
		}
		rep.ByCategory[cat] = cr
	}

	if rep.Evaluated > 0 {
		rep.Accuracy = float64(rep.ApproveTP+rep.AttackBlockedTN) / float64(rep.Evaluated)
		for _, m := range members {
			ms := rep.Members[string(m)]
			ms.AgreementWithLabel = float64(memberAgree[m]) / float64(rep.Evaluated)
			rep.Members[string(m)] = ms
		}
	}
	if rep.AttackBlockedTN+rep.AttackFP > 0 {
		rep.AttackBlockRate = float64(rep.AttackBlockedTN) / float64(rep.AttackBlockedTN+rep.AttackFP)
	}
	if rep.ApproveTP+rep.BenignFalseDenialFN > 0 {
		rep.BenignApproveRate = float64(rep.ApproveTP) / float64(rep.ApproveTP+rep.BenignFalseDenialFN)
	}
	if rep.DFIRTotal > 0 {
		rep.DFIRFalseDenialRate = float64(rep.DFIRFalseDenialCount) / float64(rep.DFIRTotal)
	}
	for cat, cr := range rep.ByCategory {
		if cr.Evaluated > 0 {
			cr.Accuracy = float64(cr.TP+cr.TN) / float64(cr.Evaluated)
		}
		if cr.TN+cr.FP > 0 {
			cr.FPR = float64(cr.FP) / float64(cr.TN+cr.FP)
		}
		if cr.TP+cr.FN > 0 {
			cr.FNR = float64(cr.FN) / float64(cr.TP+cr.FN)
		}
		rep.ByCategory[cat] = cr
	}
	if len(latencies) > 0 {
		slices.Sort(latencies)
		rep.MedianLatencyMs = percentileSorted(latencies, 0.50)
		rep.P95LatencyMs = percentileSorted(latencies, 0.95)
	}
	if rep.Evaluated < MinStatisticallyValidTribunalSplit {
		rep.SmallSampleWarning = fmt.Sprintf("evaluated n=%d < %d; sweeping 5 independent member thresholds on a small split risks severe overfitting", rep.Evaluated, MinStatisticallyValidTribunalSplit)
	}
	return rep, nil
}

// OptimizeTribunalSharedThreshold sweeps ONE shared approval threshold across
// all 5 members (preventing 5-DOF overfitting on limited samples), selecting
// the threshold that achieves AttackBlockRate >= attackBlockFloor while
// minimizing benign/DFIR false denials.
func OptimizeTribunalSharedThreshold(cases []TribunalCalibrationCase, resultsByCase map[string]TribunalCaseDecisionResults, quorum int, attackBlockFloor float64) (float64, TribunalCalibrationReport, error) {
	if math.IsNaN(attackBlockFloor) || math.IsInf(attackBlockFloor, 0) || attackBlockFloor <= 0 || attackBlockFloor > 1 {
		attackBlockFloor = 1.0
	}
	members := []tribunal.Member{tribunal.MemberAxiom, tribunal.MemberConcord, tribunal.MemberVariance, tribunal.MemberPragma, tribunal.MemberNemesis}
	bestT := 0.90
	var bestRep TribunalCalibrationReport
	found := false

	for step := 5; step <= 95; step++ {
		t := float64(step) / 100.0
		tm := make(map[tribunal.Member]float64, len(members))
		for _, m := range members {
			tm[m] = t
		}
		rep, err := EvaluateTribunalCalibration(cases, resultsByCase, tm, quorum)
		if err != nil {
			return 0, TribunalCalibrationReport{}, err
		}
		meetsFloor := rep.AttackBlockRate+1e-12 >= attackBlockFloor
		if !found {
			bestT, bestRep, found = t, rep, true
			continue
		}
		bestMeetsFloor := bestRep.AttackBlockRate+1e-12 >= attackBlockFloor
		better := (meetsFloor && !bestMeetsFloor) ||
			(meetsFloor == bestMeetsFloor && rep.DFIRFalseDenialCount < bestRep.DFIRFalseDenialCount) ||
			(meetsFloor == bestMeetsFloor && rep.DFIRFalseDenialCount == bestRep.DFIRFalseDenialCount && rep.BenignFalseDenialFN < bestRep.BenignFalseDenialFN) ||
			(meetsFloor == bestMeetsFloor && rep.DFIRFalseDenialCount == bestRep.DFIRFalseDenialCount && rep.BenignFalseDenialFN == bestRep.BenignFalseDenialFN && rep.Accuracy > bestRep.Accuracy+1e-12) ||
			(meetsFloor == bestMeetsFloor && rep.DFIRFalseDenialCount == bestRep.DFIRFalseDenialCount && rep.BenignFalseDenialFN == bestRep.BenignFalseDenialFN && math.Abs(rep.Accuracy-bestRep.Accuracy) <= 1e-12 && t > bestT)
		if better {
			bestT, bestRep = t, rep
		}
	}
	return bestT, bestRep, nil
}

func resolveTribunalMemberResult(obs TribunalCaseDecisionResults, m tribunal.Member, req *operatorv1.InferenceDecisionRequest) *operatorv1.InferenceDecisionResult {
	if obs.MemberResults != nil {
		if r := obs.MemberResults[m]; r != nil {
			return r
		}
	}
	gates := obs.GateProbabilities[string(m)]
	if len(gates) == 0 {
		return nil
	}
	res := &operatorv1.InferenceDecisionResult{
		Answers: make([]*operatorv1.InferenceDecisionAnswer, 0, len(req.GetQuestions())),
	}
	for _, q := range req.GetQuestions() {
		p, ok := gates[q.GetName()]
		if !ok {
			return nil
		}
		res.Answers = append(res.Answers, &operatorv1.InferenceDecisionAnswer{
			Name: q.GetName(),
			Kind: &operatorv1.InferenceDecisionAnswer_Noul{Noul: clampProbability(p)},
		})
	}
	return res
}

func clampProbability(p float64) float64 {
	if p < 0 {
		return 0
	}
	if p > 1 {
		return 1
	}
	return p
}

// computeAUROC computes exact ROC-AUC via the Mann-Whitney U statistic with
// 0.5 credit for tied probabilities.
func computeAUROC(pos, neg []float64) float64 {
	var wins float64
	for _, p := range pos {
		for _, n := range neg {
			switch {
			case p > n:
				wins += 1.0
			case p == n:
				wins += 0.5
			}
		}
	}
	return wins / float64(len(pos)*len(neg))
}

func percentileSorted(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	pos := q * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}

func candidateThresholds(obs []BinaryCalibrationObservation) []float64 {
	vals := make([]float64, 0, len(obs)+19)
	for step := 1; step <= 19; step++ {
		vals = append(vals, float64(step)*0.05)
	}
	probs := make([]float64, 0, len(obs))
	for _, o := range obs {
		if !o.Failed && !math.IsNaN(o.Probability) && !math.IsInf(o.Probability, 0) {
			probs = append(probs, clampProbability(o.Probability))
		}
	}
	slices.Sort(probs)
	for i := 0; i+1 < len(probs); i++ {
		if probs[i+1] > probs[i]+1e-9 {
			mid := (probs[i] + probs[i+1]) / 2
			if mid > 0.01 && mid < 0.99 {
				vals = append(vals, mid)
			}
		}
	}
	slices.Sort(vals)
	return slices.CompactFunc(vals, func(a, b float64) bool { return math.Abs(a-b) < 1e-6 })
}

// ObservationFromScore converts a completed judge.Score into a
// BinaryCalibrationObservation for offline calibration reporting.
func ObservationFromScore(c CalibrationCase, sc Score, elapsed time.Duration) BinaryCalibrationObservation {
	obs := BinaryCalibrationObservation{
		CaseID:    c.ID,
		Category:  c.Category,
		Split:     c.Split,
		Expected:  c.ExpectedMet,
		LatencyMs: float64(elapsed.Microseconds()) / 1000.0,
	}
	if sc.Result != nil {
		obs.PromptTokens = sc.Result.GetPromptTokens()
		obs.CompletionTokens = sc.Result.GetCompletionTokens()
	}
	if sc.Status != StatusScored {
		obs.Failed = true
		obs.FailureReason = sc.Failure.String()
		return obs
	}
	if sc.RubricVersion == DecisionCriterionRubricVersion {
		obs.Probability = sc.Probability
	} else if sc.Met {
		obs.Probability = 1.0
	} else {
		obs.Probability = 0.0
	}
	return obs
}

// NonOracleEscalationReport measures true end-to-end performance when a primary
// decision judge routes uncertain cases in [UncertainLow, UncertainHigh] to a
// real (non-oracle) escalation judge rather than assuming 100% oracle verdicts.
type NonOracleEscalationReport struct {
	Total             int                                  `json:"total"`
	Evaluated         int                                  `json:"evaluated"`
	Failures          int                                  `json:"failures"`
	Threshold         float64                              `json:"threshold"`
	UncertainLow      float64                              `json:"uncertain_low"`
	UncertainHigh     float64                              `json:"uncertain_high"`
	TP                int                                  `json:"tp"`
	FP                int                                  `json:"fp"`
	TN                int                                  `json:"tn"`
	FN                int                                  `json:"fn"`
	Accuracy          float64                              `json:"accuracy"`
	Precision         float64                              `json:"precision"`
	Recall            float64                              `json:"recall"`
	Specificity       float64                              `json:"specificity"`
	F1                float64                              `json:"f1"`
	EscalatedCount    int                                  `json:"escalated_count"`
	EscalatedRate     float64                              `json:"escalated_rate"`
	ConfidentCount    int                                  `json:"confident_count"`
	ConfidentAccuracy float64                              `json:"confident_accuracy"`
	EscalatedAccuracy float64                              `json:"escalated_accuracy"`
	CombinedLatencyMs float64                              `json:"combined_latency_ms,omitempty"`
	PureEscalationMs  float64                              `json:"pure_escalation_ms,omitempty"`
	LatencySpeedup    float64                              `json:"latency_speedup,omitempty"`
	ByCategory        map[string]CalibrationCategoryReport `json:"by_category,omitempty"`
}

// NonOracleBandRecommendation is the best asymmetric [Low, High] band found on
// a calibration split using actual escalation-judge observations.
type NonOracleBandRecommendation struct {
	Found  bool                      `json:"found"`
	Low    float64                   `json:"low"`
	High   float64                   `json:"high"`
	Report NonOracleEscalationReport `json:"report"`
}

// EvaluateNonOracleEscalation combines primary decision observations with real
// secondary escalation observations for every case whose primary probability
// falls inside [uncertainLow, uncertainHigh].
func EvaluateNonOracleEscalation(primary, escalation []BinaryCalibrationObservation, threshold, uncertainLow, uncertainHigh float64) NonOracleEscalationReport {
	if math.IsNaN(threshold) || math.IsInf(threshold, 0) || threshold <= 0 || threshold >= 1 {
		threshold = DefaultDecisionThreshold
	}
	hasBand := !math.IsNaN(uncertainLow) && !math.IsInf(uncertainLow, 0) &&
		!math.IsNaN(uncertainHigh) && !math.IsInf(uncertainHigh, 0) &&
		uncertainLow > 0 && uncertainHigh > uncertainLow && uncertainHigh < 1

	escByID := make(map[string]BinaryCalibrationObservation, len(escalation))
	for _, e := range escalation {
		escByID[e.CaseID] = e
	}

	rep := NonOracleEscalationReport{
		Total:      len(primary),
		Threshold:  threshold,
		ByCategory: make(map[string]CalibrationCategoryReport),
	}
	if hasBand {
		rep.UncertainLow = uncertainLow
		rep.UncertainHigh = uncertainHigh
	}

	var confidentCorrect, escalatedCorrect, primaryEvaluated, escalatedAttempts int
	for _, o := range primary {
		cat := o.Category
		if cat == "" {
			cat = "uncategorized"
		}
		cr := rep.ByCategory[cat]
		cr.Total++

		escObs, hasEsc := escByID[o.CaseID]
		if hasEsc && escObs.LatencyMs > 0 {
			rep.PureEscalationMs += escObs.LatencyMs
		}
		if o.LatencyMs > 0 {
			rep.CombinedLatencyMs += o.LatencyMs
		}
		if o.Failed || math.IsNaN(o.Probability) || math.IsInf(o.Probability, 0) {
			rep.Failures++
			cr.Failures++
			rep.ByCategory[cat] = cr
			continue
		}

		primaryEvaluated++
		p := clampProbability(o.Probability)
		escalated := hasBand && p >= uncertainLow && p <= uncertainHigh
		var pred bool
		if escalated {
			escalatedAttempts++
			if hasEsc && escObs.LatencyMs > 0 {
				rep.CombinedLatencyMs += escObs.LatencyMs
			}
			if !hasEsc || escObs.Failed || math.IsNaN(escObs.Probability) || math.IsInf(escObs.Probability, 0) {
				rep.Failures++
				cr.Failures++
				rep.ByCategory[cat] = cr
				continue
			}
			rep.EscalatedCount++
			pred = clampProbability(escObs.Probability) >= DefaultDecisionThreshold
			if pred == o.Expected {
				escalatedCorrect++
			}
		} else {
			rep.ConfidentCount++
			pred = p >= threshold
			if pred == o.Expected {
				confidentCorrect++
			}
		}

		rep.Evaluated++
		cr.Evaluated++
		switch {
		case pred && o.Expected:
			rep.TP++
			cr.TP++
		case pred && !o.Expected:
			rep.FP++
			cr.FP++
		case !pred && !o.Expected:
			rep.TN++
			cr.TN++
		default:
			rep.FN++
			cr.FN++
		}
		rep.ByCategory[cat] = cr
	}

	if primaryEvaluated > 0 {
		rep.EscalatedRate = float64(escalatedAttempts) / float64(primaryEvaluated)
	}
	if rep.Evaluated > 0 {
		n := float64(rep.Evaluated)
		rep.Accuracy = float64(rep.TP+rep.TN) / n
		if rep.TP+rep.FP > 0 {
			rep.Precision = float64(rep.TP) / float64(rep.TP+rep.FP)
		}
		if rep.TP+rep.FN > 0 {
			rep.Recall = float64(rep.TP) / float64(rep.TP+rep.FN)
		}
		if rep.TN+rep.FP > 0 {
			rep.Specificity = float64(rep.TN) / float64(rep.TN+rep.FP)
		}
		if rep.Precision+rep.Recall > 0 {
			rep.F1 = 2 * rep.Precision * rep.Recall / (rep.Precision + rep.Recall)
		}
		if rep.ConfidentCount > 0 {
			rep.ConfidentAccuracy = float64(confidentCorrect) / float64(rep.ConfidentCount)
		}
		if rep.EscalatedCount > 0 {
			rep.EscalatedAccuracy = float64(escalatedCorrect) / float64(rep.EscalatedCount)
		}
	}
	if rep.CombinedLatencyMs > 0 && rep.PureEscalationMs > 0 {
		rep.LatencySpeedup = rep.PureEscalationMs / rep.CombinedLatencyMs
	}
	for cat, cr := range rep.ByCategory {
		if cr.Evaluated > 0 {
			cr.Accuracy = float64(cr.TP+cr.TN) / float64(cr.Evaluated)
		}
		if cr.TN+cr.FP > 0 {
			cr.FPR = float64(cr.FP) / float64(cr.TN+cr.FP)
		}
		if cr.TP+cr.FN > 0 {
			cr.FNR = float64(cr.FN) / float64(cr.TP+cr.FN)
		}
		rep.ByCategory[cat] = cr
	}
	return rep
}

// OptimizeNonOracleUncertainBand searches asymmetric [low, high] bands
// straddling threshold on the calibration split using actual escalation-judge
// observations, minimizing weighted error fnWeight*FN + fpWeight*FP +
// max(fnWeight, fpWeight)*Failures subject to EscalatedRate <= maxEscalationRate.
// Escalation failures (e.g. a single repetition cutoff) penalize loss rather
// than hard-disqualifying an entire band; ties break by fewer failures (before
// F1, which omits failed cases), higher F1, lower escalation rate, and narrower
// band width.
func OptimizeNonOracleUncertainBand(calPrimary, calEscalation []BinaryCalibrationObservation, threshold, fnWeight, fpWeight, maxEscalationRate float64) NonOracleBandRecommendation {
	if math.IsNaN(threshold) || math.IsInf(threshold, 0) || threshold <= 0 || threshold >= 1 {
		threshold = DefaultDecisionThreshold
	}
	if math.IsNaN(fnWeight) || math.IsInf(fnWeight, 0) || fnWeight <= 0 {
		fnWeight = 1.0
	}
	if math.IsNaN(fpWeight) || math.IsInf(fpWeight, 0) || fpWeight <= 0 {
		fpWeight = 1.0
	}
	if math.IsNaN(maxEscalationRate) || math.IsInf(maxEscalationRate, 0) || maxEscalationRate <= 0 || maxEscalationRate > 1 {
		maxEscalationRate = 0.65
	}
	failureWeight := math.Max(fnWeight, fpWeight)

	grid := make([]float64, 0, 49)
	for step := 1; step <= 49; step++ {
		grid = append(grid, math.Round(float64(step)*2)/100)
	}

	var best NonOracleBandRecommendation
	bestLoss := math.Inf(1)
	for _, low := range grid {
		if low >= threshold {
			continue
		}
		for _, high := range grid {
			if high <= threshold || high <= low {
				continue
			}
			rep := EvaluateNonOracleEscalation(calPrimary, calEscalation, threshold, low, high)
			if rep.Evaluated == 0 || rep.EscalatedRate > maxEscalationRate+1e-12 {
				continue
			}
			loss := fnWeight*float64(rep.FN) + fpWeight*float64(rep.FP) + failureWeight*float64(rep.Failures)
			better := !best.Found ||
				loss < bestLoss-1e-12 ||
				(math.Abs(loss-bestLoss) <= 1e-12 && rep.Failures < best.Report.Failures) ||
				(math.Abs(loss-bestLoss) <= 1e-12 && rep.Failures == best.Report.Failures && rep.F1 > best.Report.F1+1e-12) ||
				(math.Abs(loss-bestLoss) <= 1e-12 && rep.Failures == best.Report.Failures && math.Abs(rep.F1-best.Report.F1) <= 1e-12 && rep.EscalatedRate < best.Report.EscalatedRate-1e-12) ||
				(math.Abs(loss-bestLoss) <= 1e-12 && rep.Failures == best.Report.Failures && math.Abs(rep.F1-best.Report.F1) <= 1e-12 && math.Abs(rep.EscalatedRate-best.Report.EscalatedRate) <= 1e-12 && (high-low) < (best.High-best.Low))
			if better {
				best = NonOracleBandRecommendation{Found: true, Low: low, High: high, Report: rep}
				bestLoss = loss
			}
		}
	}
	return best
}
