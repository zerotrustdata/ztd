// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package inference

import (
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// HasCampaignAuthority reports whether a request carries any campaign binding
// field. Such a request must then satisfy the full campaign contract; it never
// falls back to the standard configured-model path.
func HasCampaignAuthority(campaignID, modelRegistryDigest string, modelRegistry []*operatorv1.InferenceModelVariant) bool {
	return campaignID != "" || modelRegistryDigest != "" || len(modelRegistry) != 0
}

// IsHostedDecisionCampaignRequest reports whether a campaign-bound request
// explicitly opts into hosted System One Jev decision inference, where the
// model is version-pinned by tag (`jev-X.Y.Z`) and carries no SHA-256 weight
// digest or local model registry entry.
func IsHostedDecisionCampaignRequest(decision *operatorv1.InferenceDecisionRequest, model, modelDigest, modelRegistryDigest string, modelRegistry []*operatorv1.InferenceModelVariant) bool {
	return decision != nil &&
		decision.GetAllowHosted() &&
		models.IsPinnedJevModel(model) &&
		modelDigest == "" &&
		modelRegistryDigest == "" &&
		len(modelRegistry) == 0
}

// VerifyModelRegistryBinding verifies that every registry variant is
// well-formed and unique by model, that the registry hashes to
// modelRegistryDigest for campaignID, and that it contains exactly the
// requested (model, modelDigest) pair. The Gateway and the executing Operator
// each call it so neither trusts the other's verification.
func VerifyModelRegistryBinding(campaignID, modelRegistryDigest, model, modelDigest string, modelRegistry []*operatorv1.InferenceModelVariant) error {
	seen := make(map[string]struct{}, len(modelRegistry))
	matched := false
	for _, variant := range modelRegistry {
		if variant == nil || variant.GetModel() == "" || !models.IsSHA256Hex(variant.GetDigest()) {
			return constants.ErrInferenceModelRegistryInvalid
		}
		if _, exists := seen[variant.GetModel()]; exists {
			return constants.ErrInferenceModelRegistryInvalid
		}
		seen[variant.GetModel()] = struct{}{}
		if variant.GetModel() == model && variant.GetDigest() == modelDigest {
			matched = true
		}
	}
	digest, err := models.ComputeInferenceModelRegistryDigest(campaignID, modelRegistry)
	if err != nil || digest != modelRegistryDigest {
		return constants.ErrInferenceModelRegistryInvalid
	}
	if !matched {
		return constants.ErrInferenceModelOverrideDenied
	}
	return nil
}
