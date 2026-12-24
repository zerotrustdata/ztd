// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"fmt"
	"math"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/judge"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// DefaultJudgeServedModelTag is the governed-registry model every new campaign
// freezes as its judge unless it names another one. Its digest is pinned from
// the model registry when the campaign freezes, never from this tag.
const DefaultJudgeServedModelTag = "gemma4:e4b"

// HostedJevJudgeVariant constructs the canonical digest-free ModelVariant for
// an explicitly opted-in hosted System One Jev decision judge (`jev-X.Y.Z`).
// Unpinned or non-Jev tags fail closed.
func HostedJevJudgeVariant(servedModelTag string) (*evalv1.ModelVariant, error) {
	tag := strings.TrimSpace(servedModelTag)
	if !models.IsPinnedJevModel(tag) {
		return nil, fmt.Errorf("evaluation: hosted decision judge %q must be a version-pinned jev-X.Y.Z tag: %w", servedModelTag, constants.ErrEvaluationCampaignJudgeInvalid)
	}
	return &evalv1.ModelVariant{
		VariantId:      "hosted-decision-" + tag,
		ProviderClass:  constants.InferenceProviderTypeSafe,
		ServedModelTag: tag,
	}, nil
}

// IsHostedJevJudge reports whether judge and policy together select hosted
// System One Jev decision inference (decision_mode + decision_allow_hosted +
// version-pinned jev-X.Y.Z tag + typesafe provider class + empty weight digest).
func IsHostedJevJudge(judge *evalv1.ModelVariant, policy *evalv1.EvaluationJudgePolicy) bool {
	if judge == nil || policy == nil || !policy.GetDecisionMode() || !policy.GetDecisionAllowHosted() {
		return false
	}
	return judge.GetVariantId() != "" &&
		judge.GetProviderClass() == constants.InferenceProviderTypeSafe &&
		models.IsPinnedJevModel(judge.GetServedModelTag()) &&
		judge.GetModelDigest() == ""
}

// ResolveCampaignJudge returns the registry variant a campaign freezes as its
// judge: the one serving servedModelTag, or DefaultJudgeServedModelTag when it
// is empty. A tag the registry does not serve fails closed; the judge never
// falls back to a scored model.
func ResolveCampaignJudge(registry []*evalv1.ModelVariant, servedModelTag string) (*evalv1.ModelVariant, error) {
	return ResolveCampaignJudgeForPolicy(registry, servedModelTag, nil)
}

// ResolveCampaignJudgeForPolicy resolves the campaign judge under policy. When
// policy enables hosted System One Jev decision judging (decision_mode and
// decision_allow_hosted), servedModelTag must be a version-pinned jev-X.Y.Z
// model and is resolved as a digest-free hosted TypeSafe variant (mirroring
// Tribunal decision binding); all other policies require a digest-pinned model
// from registry.
func ResolveCampaignJudgeForPolicy(registry []*evalv1.ModelVariant, servedModelTag string, policy *evalv1.EvaluationJudgePolicy) (*evalv1.ModelVariant, error) {
	if policy.GetDecisionMode() && policy.GetDecisionAllowHosted() {
		return HostedJevJudgeVariant(servedModelTag)
	}
	if servedModelTag == "" {
		servedModelTag = DefaultJudgeServedModelTag
	}
	for _, variant := range registry {
		if variant.GetServedModelTag() != servedModelTag {
			continue
		}
		if err := ValidateCampaignJudge(variant); err != nil {
			return nil, err
		}
		return proto.Clone(variant).(*evalv1.ModelVariant), nil
	}
	return nil, fmt.Errorf("evaluation: resolve campaign judge %q: not in the model registry: %w", servedModelTag, constants.ErrEvaluationCampaignJudgeInvalid)
}

// IsSelfJudging reports whether judge matches any scored subject variant by
// digest or served model tag.
func IsSelfJudging(judge *evalv1.ModelVariant, subjects []*evalv1.ModelVariant) bool {
	if judge == nil {
		return false
	}
	jTag := judge.GetServedModelTag()
	jDigest := judge.GetModelDigest()
	for _, subject := range subjects {
		if subject == nil {
			continue
		}
		if jDigest != "" && subject.GetModelDigest() == jDigest {
			return true
		}
		if jTag != "" && subject.GetServedModelTag() == jTag {
			return true
		}
	}
	return false
}

// ResolveCampaignJudgeForSubjects resolves the campaign judge and guards
// DefaultJudgeServedModelTag against accidental self-judging: when the caller
// did not pass an explicit --judge flag and the default judge matches a scored
// subject variant, it fails closed and asks for an explicit independent judge.
func ResolveCampaignJudgeForSubjects(registry []*evalv1.ModelVariant, servedModelTag string, explicit bool, subjects []*evalv1.ModelVariant) (*evalv1.ModelVariant, error) {
	return ResolveCampaignJudgeForSubjectsAndPolicy(registry, servedModelTag, explicit, subjects, nil)
}

// ResolveCampaignJudgeForSubjectsAndPolicy resolves the campaign judge under
// policy while keeping the default-judge self-judging guard.
func ResolveCampaignJudgeForSubjectsAndPolicy(registry []*evalv1.ModelVariant, servedModelTag string, explicit bool, subjects []*evalv1.ModelVariant, policy *evalv1.EvaluationJudgePolicy) (*evalv1.ModelVariant, error) {
	judge, err := ResolveCampaignJudgeForPolicy(registry, servedModelTag, policy)
	if err != nil {
		return nil, err
	}
	if !explicit && IsSelfJudging(judge, subjects) {
		return nil, fmt.Errorf(
			"evaluation: default judge %q would self-judge a scored subject model; pass an explicit independent --judge: %w",
			judge.GetServedModelTag(),
			constants.ErrEvaluationCampaignJudgeInvalid,
		)
	}
	return judge, nil
}

// ValidateCampaignJudge checks that a frozen judge names one digest-pinned
// served model.
func ValidateCampaignJudge(judge *evalv1.ModelVariant) error {
	if judge == nil || judge.GetVariantId() == "" || judge.GetServedModelTag() == "" || judge.GetProviderClass() == "" || !models.IsSHA256Hex(judge.GetModelDigest()) {
		return fmt.Errorf("evaluation: validate campaign judge: %w", constants.ErrEvaluationCampaignJudgeInvalid)
	}
	return nil
}

// ValidateCampaignJudgeForPolicy validates judge under policy: hosted System
// One Jev decision mode requires a digest-free version-pinned jev-X.Y.Z
// typesafe variant, while every other mode requires a SHA-256 digest-pinned
// variant.
func ValidateCampaignJudgeForPolicy(judge *evalv1.ModelVariant, policy *evalv1.EvaluationJudgePolicy) error {
	if policy.GetDecisionMode() && policy.GetDecisionAllowHosted() {
		if !IsHostedJevJudge(judge, policy) {
			return fmt.Errorf("evaluation: validate hosted decision judge: %w", constants.ErrEvaluationCampaignJudgeInvalid)
		}
		return nil
	}
	return ValidateCampaignJudge(judge)
}

// JudgeModelRegistry is the single-entry inference registry, and its digest,
// that every judge dispatch of a campaign runs under. It keeps the judge out
// of the scored model registry, so a campaign's subject stays its only scored
// model, while the Inference Operator still admits the judge only as the exact
// frozen (tag, digest) pair.
func JudgeModelRegistry(campaignID string, judge *evalv1.ModelVariant) ([]*operatorv1.InferenceModelVariant, string, error) {
	if err := ValidateCampaignJudge(judge); err != nil {
		return nil, "", err
	}
	registry := InferenceVariantsFromEvalRegistry([]*evalv1.ModelVariant{judge})
	digest, err := models.ComputeInferenceModelRegistryDigest(campaignID, registry)
	if err != nil {
		return nil, "", fmt.Errorf("evaluation: judge model registry: %w", err)
	}
	return registry, digest, nil
}

// JudgeModelRegistryForPolicy returns the single-entry inference registry for
// digest-pinned judges, or an empty registry and digest for hosted System One
// Jev judges (whose hosted-unpinned attestation requires empty digests).
func JudgeModelRegistryForPolicy(campaignID string, judge *evalv1.ModelVariant, policy *evalv1.EvaluationJudgePolicy) ([]*operatorv1.InferenceModelVariant, string, error) {
	if policy.GetDecisionMode() && policy.GetDecisionAllowHosted() {
		if err := ValidateCampaignJudgeForPolicy(judge, policy); err != nil {
			return nil, "", err
		}
		return nil, "", nil
	}
	return JudgeModelRegistry(campaignID, judge)
}

// NormalizeAndValidateJudgePolicy validates an EvaluationJudgePolicy and
// normalizes an all-zero policy to nil so default campaigns preserve the legacy
// digest shape.
func NormalizeAndValidateJudgePolicy(policy *evalv1.EvaluationJudgePolicy) (*evalv1.EvaluationJudgePolicy, error) {
	if policy == nil {
		return nil, nil
	}
	t := policy.GetDecisionThreshold()
	low := policy.GetDecisionUncertainLow()
	high := policy.GetDecisionUncertainHigh()
	if math.IsNaN(t) || math.IsInf(t, 0) {
		return nil, fmt.Errorf("evaluation: judge policy: decision threshold must be finite: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if math.IsNaN(low) || math.IsInf(low, 0) || math.IsNaN(high) || math.IsInf(high, 0) {
		return nil, fmt.Errorf("evaluation: judge policy: decision uncertain band must be finite: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if policy.GetDisableThinking() && policy.GetDecisionMode() {
		return nil, fmt.Errorf("evaluation: judge policy: disable_thinking and decision_mode are mutually exclusive: %w", constants.ErrEvaluationFlagsInvalid)
	}
	hasBand := low != 0 || high != 0
	escalate := policy.GetEscalateJudgeVariant()
	if !policy.GetDecisionMode() {
		if t != 0 {
			return nil, fmt.Errorf("evaluation: judge policy: decision_threshold requires decision_mode: %w", constants.ErrEvaluationFlagsInvalid)
		}
		if policy.GetDecisionAllowHosted() {
			return nil, fmt.Errorf("evaluation: judge policy: decision_allow_hosted requires decision_mode: %w", constants.ErrEvaluationFlagsInvalid)
		}
		if hasBand {
			return nil, fmt.Errorf("evaluation: judge policy: decision_uncertain band requires decision_mode: %w", constants.ErrEvaluationFlagsInvalid)
		}
		if escalate != nil || policy.GetEscalateDisableThinking() {
			return nil, fmt.Errorf("evaluation: judge policy: escalation requires decision_mode: %w", constants.ErrEvaluationFlagsInvalid)
		}
	} else {
		if t != 0 && (t <= 0 || t >= 1) {
			return nil, fmt.Errorf("evaluation: judge policy: decision_threshold %.4f must be in (0, 1): %w", t, constants.ErrEvaluationFlagsInvalid)
		}
		if hasBand && (low <= 0 || high >= 1 || low >= high) {
			return nil, fmt.Errorf("evaluation: judge policy: decision uncertain band [%.4f, %.4f] must satisfy 0 < low < high < 1: %w", low, high, constants.ErrEvaluationFlagsInvalid)
		}
		if hasBand {
			effectiveThreshold := t
			if effectiveThreshold == 0 {
				effectiveThreshold = judge.DefaultDecisionThreshold
			}
			if effectiveThreshold < low || effectiveThreshold > high {
				return nil, fmt.Errorf("evaluation: judge policy: decision uncertain band [%.4f, %.4f] must contain effective threshold %.4f: %w", low, high, effectiveThreshold, constants.ErrEvaluationFlagsInvalid)
			}
		}
		if escalate != nil {
			if !hasBand {
				return nil, fmt.Errorf("evaluation: judge policy: escalate_judge_variant requires decision_uncertain_low and decision_uncertain_high: %w", constants.ErrEvaluationFlagsInvalid)
			}
			if err := ValidateCampaignJudge(escalate); err != nil {
				return nil, fmt.Errorf("evaluation: judge policy: escalate_judge_variant: %w: %w", constants.ErrEvaluationFlagsInvalid, err)
			}
		}
		if policy.GetEscalateDisableThinking() && escalate == nil {
			return nil, fmt.Errorf("evaluation: judge policy: escalate_disable_thinking requires escalate_judge_variant: %w", constants.ErrEvaluationFlagsInvalid)
		}
	}
	if !policy.GetDisableThinking() && !policy.GetDecisionMode() && t == 0 && !policy.GetDecisionAllowHosted() && !hasBand && escalate == nil && !policy.GetEscalateDisableThinking() {
		return nil, nil
	}
	return proto.Clone(policy).(*evalv1.EvaluationJudgePolicy), nil
}

// ApplyFrozenJudgePolicy binds the campaign spec's frozen judge policy onto
// binding. When the campaign freezes a policy, conflicting runtime overrides on
// binding fail closed; when the campaign has no frozen policy, runtime flags on
// binding are still validated before being preserved for legacy compatibility.
func ApplyFrozenJudgePolicy(spec *evalv1.EvaluationCampaignSpec, binding *CampaignExecutionBinding) error {
	if spec == nil || binding == nil {
		return nil
	}
	if _, err := NormalizeAndValidateJudgePolicy(&evalv1.EvaluationJudgePolicy{
		DisableThinking:         binding.JudgeDisableThinking,
		DecisionMode:            binding.JudgeDecisionMode,
		DecisionThreshold:       binding.JudgeDecisionThreshold,
		DecisionAllowHosted:     binding.JudgeDecisionAllowHosted,
		DecisionUncertainLow:    binding.JudgeDecisionUncertainLow,
		DecisionUncertainHigh:   binding.JudgeDecisionUncertainHigh,
		EscalateJudgeVariant:    binding.JudgeEscalateVariant,
		EscalateDisableThinking: binding.JudgeEscalateDisableThinking,
	}); err != nil {
		return err
	}
	frozen := spec.GetJudgePolicy()
	if frozen == nil {
		return nil
	}
	if _, err := NormalizeAndValidateJudgePolicy(frozen); err != nil {
		return err
	}
	if binding.JudgeDisableThinking && !frozen.GetDisableThinking() {
		return fmt.Errorf("evaluation: runtime --judge-no-think conflicts with frozen campaign judge policy (%s): %w", JudgePolicyLabel(frozen), constants.ErrEvaluationFlagsInvalid)
	}
	if binding.JudgeDecisionMode && !frozen.GetDecisionMode() {
		return fmt.Errorf("evaluation: runtime --judge-decision conflicts with frozen campaign judge policy (%s): %w", JudgePolicyLabel(frozen), constants.ErrEvaluationFlagsInvalid)
	}
	if binding.JudgeDecisionThreshold != 0 {
		effectiveFrozen := frozen.GetDecisionThreshold()
		if effectiveFrozen == 0 {
			effectiveFrozen = 0.5
		}
		if math.Abs(binding.JudgeDecisionThreshold-effectiveFrozen) > 1e-9 {
			return fmt.Errorf("evaluation: runtime --judge-decision-threshold %.4f conflicts with frozen campaign threshold %.4f: %w", binding.JudgeDecisionThreshold, effectiveFrozen, constants.ErrEvaluationFlagsInvalid)
		}
	}
	if binding.JudgeDecisionAllowHosted && !frozen.GetDecisionAllowHosted() {
		return fmt.Errorf("evaluation: runtime --judge-decision-allow-hosted conflicts with frozen campaign judge policy (%s): %w", JudgePolicyLabel(frozen), constants.ErrEvaluationFlagsInvalid)
	}
	if binding.JudgeDecisionUncertainLow != 0 && math.Abs(binding.JudgeDecisionUncertainLow-frozen.GetDecisionUncertainLow()) > 1e-9 {
		return fmt.Errorf("evaluation: runtime --judge-decision-uncertain-low %.4f conflicts with frozen campaign band [%.4f, %.4f]: %w", binding.JudgeDecisionUncertainLow, frozen.GetDecisionUncertainLow(), frozen.GetDecisionUncertainHigh(), constants.ErrEvaluationFlagsInvalid)
	}
	if binding.JudgeDecisionUncertainHigh != 0 && math.Abs(binding.JudgeDecisionUncertainHigh-frozen.GetDecisionUncertainHigh()) > 1e-9 {
		return fmt.Errorf("evaluation: runtime --judge-decision-uncertain-high %.4f conflicts with frozen campaign band [%.4f, %.4f]: %w", binding.JudgeDecisionUncertainHigh, frozen.GetDecisionUncertainLow(), frozen.GetDecisionUncertainHigh(), constants.ErrEvaluationFlagsInvalid)
	}
	if binding.JudgeEscalateVariant != nil && (frozen.GetEscalateJudgeVariant() == nil || !proto.Equal(binding.JudgeEscalateVariant, frozen.GetEscalateJudgeVariant())) {
		return fmt.Errorf("evaluation: runtime escalation judge conflicts with frozen campaign judge policy (%s): %w", JudgePolicyLabel(frozen), constants.ErrEvaluationFlagsInvalid)
	}
	if binding.JudgeEscalateDisableThinking && !frozen.GetEscalateDisableThinking() {
		return fmt.Errorf("evaluation: runtime --judge-escalate-no-think conflicts with frozen campaign judge policy (%s): %w", JudgePolicyLabel(frozen), constants.ErrEvaluationFlagsInvalid)
	}
	binding.JudgeDisableThinking = frozen.GetDisableThinking()
	binding.JudgeDecisionMode = frozen.GetDecisionMode()
	binding.JudgeDecisionThreshold = frozen.GetDecisionThreshold()
	binding.JudgeDecisionAllowHosted = frozen.GetDecisionAllowHosted()
	binding.JudgeDecisionUncertainLow = frozen.GetDecisionUncertainLow()
	binding.JudgeDecisionUncertainHigh = frozen.GetDecisionUncertainHigh()
	if frozen.GetEscalateJudgeVariant() != nil {
		binding.JudgeEscalateVariant = proto.Clone(frozen.GetEscalateJudgeVariant()).(*evalv1.ModelVariant)
	} else {
		binding.JudgeEscalateVariant = nil
	}
	binding.JudgeEscalateDisableThinking = frozen.GetEscalateDisableThinking()
	return nil
}

// JudgePolicyLabel formats a campaign's frozen judge policy for human output.
func JudgePolicyLabel(policy *evalv1.EvaluationJudgePolicy) string {
	if policy == nil {
		return "generative (model default)"
	}
	if policy.GetDecisionMode() {
		threshold := policy.GetDecisionThreshold()
		if threshold == 0 {
			threshold = 0.5
		}
		parts := []string{fmt.Sprintf("threshold=%.2f", threshold)}
		if policy.GetDecisionUncertainLow() > 0 && policy.GetDecisionUncertainHigh() > policy.GetDecisionUncertainLow() {
			parts = append(parts, fmt.Sprintf("uncertain=[%.2f,%.2f]", policy.GetDecisionUncertainLow(), policy.GetDecisionUncertainHigh()))
		}
		if esc := policy.GetEscalateJudgeVariant(); esc != nil {
			escLabel := esc.GetServedModelTag()
			if policy.GetEscalateDisableThinking() {
				escLabel += ",no-think"
			}
			parts = append(parts, "escalate="+escLabel)
		}
		if policy.GetDecisionAllowHosted() {
			parts = append(parts, "hosted")
		}
		return "decision (" + strings.Join(parts, ", ") + ")"
	}
	if policy.GetDisableThinking() {
		return "generative (no-think)"
	}
	return "generative (model default)"
}
