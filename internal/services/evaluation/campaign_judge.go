// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"fmt"
	"math"

	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// DefaultJudgeServedModelTag is the governed-registry model every new campaign
// freezes as its judge unless it names another one. Its digest is pinned from
// the model registry when the campaign freezes, never from this tag.
const DefaultJudgeServedModelTag = "gemma4:e4b"

// ResolveCampaignJudge returns the registry variant a campaign freezes as its
// judge: the one serving servedModelTag, or DefaultJudgeServedModelTag when it
// is empty. A tag the registry does not serve fails closed; the judge never
// falls back to a scored model.
func ResolveCampaignJudge(registry []*evalv1.ModelVariant, servedModelTag string) (*evalv1.ModelVariant, error) {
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
	judge, err := ResolveCampaignJudge(registry, servedModelTag)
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

// NormalizeAndValidateJudgePolicy validates an EvaluationJudgePolicy and
// normalizes an all-zero policy to nil so default campaigns preserve the legacy
// digest shape.
func NormalizeAndValidateJudgePolicy(policy *evalv1.EvaluationJudgePolicy) (*evalv1.EvaluationJudgePolicy, error) {
	if policy == nil {
		return nil, nil
	}
	t := policy.GetDecisionThreshold()
	if math.IsNaN(t) || math.IsInf(t, 0) {
		return nil, fmt.Errorf("evaluation: judge policy: decision threshold must be finite: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if policy.GetDisableThinking() && policy.GetDecisionMode() {
		return nil, fmt.Errorf("evaluation: judge policy: disable_thinking and decision_mode are mutually exclusive: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if !policy.GetDecisionMode() {
		if t != 0 {
			return nil, fmt.Errorf("evaluation: judge policy: decision_threshold requires decision_mode: %w", constants.ErrEvaluationFlagsInvalid)
		}
		if policy.GetDecisionAllowHosted() {
			return nil, fmt.Errorf("evaluation: judge policy: decision_allow_hosted requires decision_mode: %w", constants.ErrEvaluationFlagsInvalid)
		}
	} else if t != 0 && (t <= 0 || t >= 1) {
		return nil, fmt.Errorf("evaluation: judge policy: decision_threshold %.4f must be in (0, 1): %w", t, constants.ErrEvaluationFlagsInvalid)
	}
	if !policy.GetDisableThinking() && !policy.GetDecisionMode() && t == 0 && !policy.GetDecisionAllowHosted() {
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
		DisableThinking:     binding.JudgeDisableThinking,
		DecisionMode:        binding.JudgeDecisionMode,
		DecisionThreshold:   binding.JudgeDecisionThreshold,
		DecisionAllowHosted: binding.JudgeDecisionAllowHosted,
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
	binding.JudgeDisableThinking = frozen.GetDisableThinking()
	binding.JudgeDecisionMode = frozen.GetDecisionMode()
	binding.JudgeDecisionThreshold = frozen.GetDecisionThreshold()
	binding.JudgeDecisionAllowHosted = frozen.GetDecisionAllowHosted()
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
		if policy.GetDecisionAllowHosted() {
			return fmt.Sprintf("decision (threshold=%.2f, hosted)", threshold)
		}
		return fmt.Sprintf("decision (threshold=%.2f)", threshold)
	}
	if policy.GetDisableThinking() {
		return "generative (no-think)"
	}
	return "generative (model default)"
}
