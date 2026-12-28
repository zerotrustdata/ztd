// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package agentpersona

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zerotrustdata/ztd/internal/constants"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

func TestFormationInitialRoleFromTriage(t *testing.T) {
	t.Parallel()

	simpleNormal := TriageResult{
		Complexity:     constants.TriageComplexitySimple,
		RequestPosture: constants.TriagePostureNormal,
	}
	assert.Equal(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT, FormationInitialRoleFromTriage(simpleNormal, true, true))
	assert.Equal(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY, FormationInitialRoleFromTriage(simpleNormal, true, false))
	assert.Equal(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY, FormationInitialRoleFromTriage(simpleNormal, false, true))

	simpleAdversarial := TriageResult{
		Complexity:     constants.TriageComplexitySimple,
		RequestPosture: constants.TriagePostureAdversarial,
	}
	assert.Equal(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY, FormationInitialRoleFromTriage(simpleAdversarial, true, true))

	complexNormal := TriageResult{
		Complexity:     constants.TriageComplexityComplex,
		RequestPosture: constants.TriagePostureNormal,
	}
	assert.Equal(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY, FormationInitialRoleFromTriage(complexNormal, true, true))
}

func TestAssistantRequestedPrimaryEscalation(t *testing.T) {
	t.Parallel()

	assert.True(t, AssistantRequestedPrimaryEscalation("<clarification_needed>which namespace?</clarification_needed>"))
	assert.True(t, AssistantRequestedPrimaryEscalation("This remediation requires Sage to execute."))
	assert.True(t, AssistantRequestedPrimaryEscalation("That action is beyond my lane."))
	assert.False(t, AssistantRequestedPrimaryEscalation("The service is healthy and listening on port 8080."))
}

func TestShouldEscalateAssistantToPrimary(t *testing.T) {
	t.Parallel()

	esc, reason := ShouldEscalateAssistantToPrimary(false, 1)
	assert.False(t, esc)
	assert.Empty(t, reason)

	esc, reason = ShouldEscalateAssistantToPrimary(false, 2)
	assert.True(t, esc)
	assert.Equal(t, FormationEscalationReasonAssistantRoundLimit, reason)

	esc, reason = ShouldEscalateAssistantToPrimary(true, 1)
	assert.True(t, esc)
	assert.Equal(t, FormationEscalationReasonGovernanceRejection, reason)
}
