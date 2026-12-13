// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// --role names every campaign role a mission can target, Lite included, and
// refuses anything else.
func TestParseMissionRole_NamesEveryTargetRole(t *testing.T) {
	for name, want := range map[string]evalv1.ModelCampaignRole{
		"primary":   evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY,
		"Assistant": evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT,
		" lite ":    evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE,
	} {
		role, err := parseMissionRole(name)
		require.NoError(t, err, name)
		assert.Equal(t, want, role, name)
		assert.Equal(t, role, mustParseMissionRole(t, missionRoleLabel(role)))
	}
	_, err := parseMissionRole("tribunal")
	require.ErrorIs(t, err, constants.ErrEvaluationFlagsInvalid)
}

func mustParseMissionRole(t *testing.T, name string) evalv1.ModelCampaignRole {
	t.Helper()
	role, err := parseMissionRole(name)
	require.NoError(t, err)
	return role
}

// An endpoint flag naming a model server the mission's target never runs on
// fails before anything runs, instead of being silently ignored. The Ollama
// flag's environment default never counts.
func TestValidateMissionEndpointFlags_RefusesAnEndpointTheTargetNeverCalls(t *testing.T) {
	t.Setenv(string(constants.EnvVar.OllamaEndpoint), "http://192.0.2.1:11434")
	mission := func(provider, agent string) *evalv1.EvaluationCampaignSpec {
		return &evalv1.EvaluationCampaignSpec{
			CampaignId:    "m",
			ModelRegistry: []*evalv1.ModelVariant{{ProviderClass: provider, ServedModelTag: "target:9b"}},
			Mission:       &evalv1.EvaluationMissionSpec{TargetAgent: agent},
		}
	}
	check := func(spec *evalv1.EvaluationCampaignSpec, set map[string]string) error {
		cmd := missionsStartCmd(nativeEvalDeps{})
		for flag, value := range set {
			require.NoError(t, cmd.Flags().Set(flag, value))
		}
		return validateMissionEndpointFlags(spec, cmd.Flags())
	}
	llamaCppFlag := map[string]string{missionLlamaCppEndpointFlag: "http://127.0.0.1:11480"}
	ollamaFlag := map[string]string{missionOllamaEndpointFlag: "http://127.0.0.1:11434"}

	require.NoError(t, check(mission(constants.InferenceProviderOllama, "goose"), nil), "the env default applies to every mission")
	require.NoError(t, check(mission(constants.InferenceProviderOllama, "goose"), ollamaFlag))
	require.NoError(t, check(mission(constants.InferenceProviderLlamaCpp, "goose"), llamaCppFlag))
	require.NoError(t, check(mission(constants.InferenceProviderLlamaCpp, "goose"), nil))

	err := check(mission(constants.InferenceProviderOllama, "goose"), llamaCppFlag)
	require.ErrorIs(t, err, constants.ErrEvaluationMissionEndpointUnused)
	assert.Contains(t, err.Error(), "target target:9b runs on ollama, not llamacpp")

	err = check(mission(constants.InferenceProviderLlamaCpp, "goose"), ollamaFlag)
	require.ErrorIs(t, err, constants.ErrEvaluationMissionEndpointUnused)

	err = check(mission(constants.InferenceProviderOllama, ""), ollamaFlag)
	require.ErrorIs(t, err, constants.ErrEvaluationMissionEndpointUnused)
	assert.Contains(t, err.Error(), "runs on the Inference Operator")
}
