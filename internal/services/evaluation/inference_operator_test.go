// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"testing"

	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
)

func TestSelectInferenceOperator_RequiresInferenceCapableSession(t *testing.T) {
	t.Parallel()
	operators := []*operatorv1.OperatorDocument{
		{Id: "inf-1", OperatorSessionId: "sess-inf-1", Status: string(constants.OperatorStatusActive), OperatorType: string(constants.OperatorTypeRemote), RuntimeConfig: &operatorv1.OperatorRuntimeConfig{Capabilities: []string{string(constants.OperatorCapabilityInference)}}},
		{Id: "data-1", OperatorSessionId: "sess-data-1", Status: string(constants.OperatorStatusActive), OperatorType: string(constants.OperatorTypeRemote), RuntimeConfig: &operatorv1.OperatorRuntimeConfig{}},
	}
	selected, err := SelectInferenceOperator(operators, "sess-inf-1", nil)
	require.NoError(t, err)
	assert.Equal(t, "sess-inf-1", selected.OperatorSessionID)

	_, err = SelectInferenceOperator(operators, "sess-data-1", nil)
	require.ErrorIs(t, err, constants.ErrInferenceOperatorNotCapable)
}

func modelPullOperator(runtime *operatorv1.OperatorRuntimeConfig) []*operatorv1.OperatorDocument {
	runtime.Capabilities = []string{string(constants.OperatorCapabilityInference)}
	return []*operatorv1.OperatorDocument{{
		Id:                "inf-1",
		OperatorSessionId: "sess-inf-1",
		Status:            string(constants.OperatorStatusActive),
		OperatorType:      string(constants.OperatorTypeRemote),
		RuntimeConfig:     runtime,
	}}
}

func TestModelPullProvider_ServesOllamaAndManagedLlamaCpp(t *testing.T) {
	t.Parallel()
	provider, err := ModelPullProvider(modelPullOperator(&operatorv1.OperatorRuntimeConfig{InferenceOllamaEndpoint: "http://192.168.1.2:11434"}), "sess-inf-1")
	require.NoError(t, err)
	assert.Equal(t, constants.InferenceProviderOllama, provider)

	provider, err = ModelPullProvider(modelPullOperator(&operatorv1.OperatorRuntimeConfig{InferenceLlamacppEndpoint: "http://127.0.0.1:11480", InferenceLlamacppManaged: true}), "sess-inf-1")
	require.NoError(t, err)
	assert.Equal(t, constants.InferenceProviderLlamaCpp, provider)

	provider, err = ModelPullProvider(modelPullOperator(&operatorv1.OperatorRuntimeConfig{InferenceEngine: true, InferenceLlamacppModelRoot: "/models"}), "sess-inf-1")
	require.NoError(t, err)
	assert.Equal(t, constants.InferenceProviderZTDEngine, provider)
}

func TestModelPullProvider_RejectsUnmanagedLlamaCpp(t *testing.T) {
	t.Parallel()
	operators := modelPullOperator(&operatorv1.OperatorRuntimeConfig{InferenceLlamacppEndpoint: "http://192.168.1.2:8080"})
	selected, err := SelectInferenceOperator(operators, "sess-inf-1", nil)
	require.NoError(t, err)
	assert.Equal(t, constants.InferenceProviderLlamaCpp, selected.Provider)
	assert.Equal(t, "http://192.168.1.2:8080", selected.ProviderEndpoint)
	_, err = ModelPullProvider(operators, "sess-inf-1")
	require.ErrorIs(t, err, constants.ErrModelStageManagedRuntimeRequired, "only a managed runtime can restart its router to serve a staged model")
}

func TestSelectInferenceOperator_FailsClosedOnAmbiguity(t *testing.T) {
	t.Parallel()
	operators := []*operatorv1.OperatorDocument{
		{Id: "inf-1", OperatorSessionId: "sess-inf-1", Status: string(constants.OperatorStatusActive), OperatorType: string(constants.OperatorTypeRemote), RuntimeConfig: &operatorv1.OperatorRuntimeConfig{Capabilities: []string{string(constants.OperatorCapabilityInference)}}},
		{Id: "inf-2", OperatorSessionId: "sess-inf-2", Status: string(constants.OperatorStatusActive), OperatorType: string(constants.OperatorTypeRemote), RuntimeConfig: &operatorv1.OperatorRuntimeConfig{Capabilities: []string{string(constants.OperatorCapabilityInference)}}},
	}
	_, err := SelectInferenceOperator(operators, "", nil)
	require.ErrorIs(t, err, constants.ErrInferenceOperatorAmbiguous)
	assert.Contains(t, err.Error(), "inf-1 (session sess-inf-1)")
	assert.Contains(t, err.Error(), "inf-2 (session sess-inf-2)")
}

func TestSelectInferenceOperatorForHardware(t *testing.T) {
	t.Parallel()
	operators := []*operatorv1.OperatorDocument{
		{
			Id:                "inf-host1",
			OperatorSessionId: "sess-inf-host1",
			Status:            string(constants.OperatorStatusActive),
			OperatorType:      string(constants.OperatorTypeRemote),
			SystemFingerprint: "fp-host1",
			RuntimeConfig:     &operatorv1.OperatorRuntimeConfig{Capabilities: []string{string(constants.OperatorCapabilityInference)}},
		},
		{
			Id:                "inf-host2",
			OperatorSessionId: "sess-inf-host2",
			Status:            string(constants.OperatorStatusActive),
			OperatorType:      string(constants.OperatorTypeRemote),
			SystemFingerprint: "fp-host2",
			RuntimeConfig:     &operatorv1.OperatorRuntimeConfig{Capabilities: []string{string(constants.OperatorCapabilityInference)}},
		},
	}

	t.Run("resolves by system fingerprint", func(t *testing.T) {
		selected, err := SelectInferenceOperatorForHardware(operators, "", "fp-host2", nil)
		require.NoError(t, err)
		assert.Equal(t, "inf-host2", selected.OperatorID)
	})

	t.Run("returns not found for non-matching fingerprint", func(t *testing.T) {
		_, err := SelectInferenceOperatorForHardware(operators, "", "fp-nonexistent", nil)
		require.ErrorIs(t, err, constants.ErrInferenceOperatorNotFound)
	})
}

func TestSelectInferenceOperator_BlendedDeploymentTypes(t *testing.T) {
	for _, kind := range []constants.OperatorType{constants.OperatorTypeRemote, constants.OperatorTypeEmbedded} {
		t.Run(string(kind), func(t *testing.T) {
			op := &operatorv1.OperatorDocument{
				Id: "blend", OperatorSessionId: "blend-session", Status: string(constants.OperatorStatusActive),
				OperatorType: string(kind), SystemFingerprint: "blend-hardware",
				RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
					Capabilities:            models.OperatorCapabilitiesToProto(constants.OperatorCapabilities{constants.OperatorCapabilityData, constants.OperatorCapabilityInference, constants.OperatorCapabilityProvenance, constants.OperatorCapabilityObserver}),
					InferenceOllamaEndpoint: "http://127.0.0.1:11434",
				},
			}
			operators := []*operatorv1.OperatorDocument{op}
			selected, err := SelectInferenceOperatorForHardware(operators, op.OperatorSessionId, op.SystemFingerprint, nil)
			require.NoError(t, err)
			assert.Equal(t, op.OperatorSessionId, selected.OperatorSessionID)
			provider, err := ModelPullProvider(operators, op.OperatorSessionId)
			require.NoError(t, err)
			assert.Equal(t, constants.InferenceProviderOllama, provider)
			_, err = SelectInferenceOperatorForHardware(operators, op.OperatorSessionId, "other-hardware", nil)
			require.ErrorIs(t, err, constants.ErrInferenceOperatorNotCapable)
			// When only the embedded operator is present, it is selected as the default.
			if kind == constants.OperatorTypeEmbedded {
				lone, loneErr := SelectInferenceOperator(operators, "", nil)
				require.NoError(t, loneErr)
				assert.Equal(t, op.OperatorSessionId, lone.OperatorSessionID)
			}
			selected, err = SelectInferenceOperator(append(operators, &operatorv1.OperatorDocument{
				Id: "other", OperatorSessionId: "other-session", Status: string(constants.OperatorStatusActive),
				OperatorType: string(constants.OperatorTypeRemote), RuntimeConfig: &operatorv1.OperatorRuntimeConfig{Capabilities: []string{string(constants.OperatorCapabilityInference)}},
			}), "", nil)
			if kind == constants.OperatorTypeEmbedded {
				// The embedded Operator takes precedence over remote inference when untargeted,
				// while an explicit remote session remains selectable.
				require.NoError(t, err)
				assert.Equal(t, "blend-session", selected.OperatorSessionID)
				explicit, explicitErr := SelectInferenceOperator(append(operators, &operatorv1.OperatorDocument{
					Id: "other", OperatorSessionId: "other-session", Status: string(constants.OperatorStatusActive),
					OperatorType: string(constants.OperatorTypeRemote), RuntimeConfig: &operatorv1.OperatorRuntimeConfig{Capabilities: []string{string(constants.OperatorCapabilityInference)}},
				}), "other-session", nil)
				require.NoError(t, explicitErr)
				assert.Equal(t, "other-session", explicit.OperatorSessionID)
				return
			}
			require.ErrorIs(t, err, constants.ErrInferenceOperatorAmbiguous)
		})
	}
}

func TestActiveInferenceOperators_RejectsUnavailableOrIncapableSessions(t *testing.T) {
	capable := &operatorv1.OperatorRuntimeConfig{Capabilities: models.OperatorCapabilitiesToProto(constants.OperatorCapabilities{constants.OperatorCapabilityInference})}
	operators := []*operatorv1.OperatorDocument{
		{Id: "offline", OperatorSessionId: "offline", Status: string(constants.OperatorStatusOffline), OperatorType: string(constants.OperatorTypeRemote), RuntimeConfig: capable},
		{Id: "unknown-type", OperatorSessionId: "unknown", Status: string(constants.OperatorStatusActive), OperatorType: "unknown", RuntimeConfig: capable},
		{Id: "missing-session", Status: string(constants.OperatorStatusActive), OperatorType: string(constants.OperatorTypeRemote), RuntimeConfig: capable},
		{Id: "missing-config", OperatorSessionId: "missing-config", Status: string(constants.OperatorStatusActive), OperatorType: string(constants.OperatorTypeEmbedded), OperatorCapabilities: models.OperatorCapabilitiesToProto(constants.OperatorCapabilities{constants.OperatorCapabilityInference})},
		{Id: "data", OperatorSessionId: "data", Status: string(constants.OperatorStatusActive), OperatorType: string(constants.OperatorTypeRemote), RuntimeConfig: &operatorv1.OperatorRuntimeConfig{Capabilities: models.OperatorCapabilitiesToProto(constants.OperatorCapabilities{constants.OperatorCapabilityData})}},
	}
	assert.Empty(t, ActiveInferenceOperators(operators))
}

// hostedInferenceOperator is an active Inference Operator whose enrolled
// runtime config lists hosted, as key discovery at enrollment records it.
func hostedInferenceOperator(id, session string, operatorType constants.OperatorType, hosted ...string) *operatorv1.OperatorDocument {
	return &operatorv1.OperatorDocument{
		Id:                id,
		OperatorSessionId: session,
		Status:            string(constants.OperatorStatusActive),
		OperatorType:      string(operatorType),
		RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
			Capabilities:             []string{string(constants.OperatorCapabilityInference)},
			InferenceHostedProviders: hosted,
		},
	}
}

func TestSelectInferenceOperator_PicksTheOperatorThatServesEveryHostedClass(t *testing.T) {
	t.Parallel()
	embedded := hostedInferenceOperator("embedded", "sess-embedded", constants.OperatorTypeEmbedded)
	geminiOnly := hostedInferenceOperator("inf-gemini", "sess-gemini", constants.OperatorTypeRemote, constants.InferenceProviderGemini)
	both := hostedInferenceOperator("inf-both", "sess-both", constants.OperatorTypeRemote, constants.InferenceProviderGemini, constants.InferenceProviderOpenAI)

	t.Run("no hosted classes prefers the embedded Operator", func(t *testing.T) {
		selected, err := SelectInferenceOperator([]*operatorv1.OperatorDocument{embedded, geminiOnly}, "", nil)
		require.NoError(t, err)
		assert.Equal(t, "sess-embedded", selected.OperatorSessionID)
	})
	t.Run("skips the embedded Operator that lacks the class", func(t *testing.T) {
		selected, err := SelectInferenceOperator([]*operatorv1.OperatorDocument{embedded, geminiOnly}, "", []string{constants.InferenceProviderGemini})
		require.NoError(t, err)
		assert.Equal(t, "sess-gemini", selected.OperatorSessionID)
	})
	t.Run("needs every class on one Operator", func(t *testing.T) {
		selected, err := SelectInferenceOperator([]*operatorv1.OperatorDocument{embedded, geminiOnly, both}, "", []string{constants.InferenceProviderGemini, constants.InferenceProviderOpenAI})
		require.NoError(t, err)
		assert.Equal(t, "sess-both", selected.OperatorSessionID)
	})
	t.Run("two Operators serving the classes stay ambiguous", func(t *testing.T) {
		_, err := SelectInferenceOperator([]*operatorv1.OperatorDocument{geminiOnly, both}, "", []string{constants.InferenceProviderGemini})
		require.ErrorIs(t, err, constants.ErrInferenceOperatorAmbiguous)
	})
	t.Run("no Operator serves the classes", func(t *testing.T) {
		_, err := SelectInferenceOperator([]*operatorv1.OperatorDocument{embedded, geminiOnly}, "", []string{constants.InferenceProviderGemini, constants.InferenceProviderAnthropic})
		require.ErrorIs(t, err, constants.ErrInferenceOperatorNotFound)
		assert.Contains(t, err.Error(), "gemini, anthropic")
	})
	t.Run("a pinned session must serve the classes", func(t *testing.T) {
		selected, err := SelectInferenceOperator([]*operatorv1.OperatorDocument{embedded, geminiOnly}, "sess-gemini", []string{constants.InferenceProviderGemini})
		require.NoError(t, err)
		assert.Equal(t, "sess-gemini", selected.OperatorSessionID)

		_, err = SelectInferenceOperator([]*operatorv1.OperatorDocument{embedded, geminiOnly}, "sess-embedded", []string{constants.InferenceProviderGemini})
		require.ErrorIs(t, err, constants.ErrInferenceOperatorNotCapable)
		assert.Contains(t, err.Error(), "session sess-embedded does not serve providers gemini")
	})
}

func TestProviderClasses(t *testing.T) {
	t.Parallel()
	variant := func(class string) *evalv1.ModelVariant {
		return &evalv1.ModelVariant{ProviderClass: class}
	}
	tests := []struct {
		name     string
		registry []*evalv1.ModelVariant
		judge    *evalv1.ModelVariant
		want     []string
	}{
		{name: "local classes in canonical order", registry: []*evalv1.ModelVariant{variant(constants.InferenceProviderLlamaCpp), variant(constants.InferenceProviderOllama)}, judge: variant(constants.InferenceProviderOllama), want: []string{constants.InferenceProviderOllama, constants.InferenceProviderLlamaCpp}},
		{name: "no judge", registry: []*evalv1.ModelVariant{variant(constants.InferenceProviderGemini)}, want: []string{constants.InferenceProviderGemini}},
		{name: "gemini and local formation", registry: []*evalv1.ModelVariant{variant(constants.InferenceProviderLlamaCpp), variant(constants.InferenceProviderGemini), variant(constants.InferenceProviderGemini)}, judge: variant(constants.InferenceProviderLlamaCpp), want: []string{constants.InferenceProviderLlamaCpp, constants.InferenceProviderGemini}},
		{name: "judge adds its class in canonical order", registry: []*evalv1.ModelVariant{variant(constants.InferenceProviderOpenAI), nil}, judge: variant(constants.InferenceProviderGemini), want: []string{constants.InferenceProviderGemini, constants.InferenceProviderOpenAI}},
		{name: "an unclassed variant adds nothing", registry: []*evalv1.ModelVariant{variant("")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ProviderClasses(tt.registry, tt.judge))
		})
	}
}

// One Inference Operator serves one local provider. A campaign or command
// naming a local class lands only on the Operator configured for it, so an
// embedded Ollama Operator never takes a llama.cpp registry.
func TestSelectInferenceOperator_LocalProviderClassSelectsTheMatchingOperator(t *testing.T) {
	t.Parallel()
	inference := []string{string(constants.OperatorCapabilityInference)}
	embeddedOllama := &operatorv1.OperatorDocument{Id: "embedded", OperatorSessionId: "sess-embedded", Status: string(constants.OperatorStatusActive), OperatorType: string(constants.OperatorTypeEmbedded),
		RuntimeConfig: &operatorv1.OperatorRuntimeConfig{Capabilities: inference, InferenceOllamaEndpoint: "http://192.168.1.2:11434"}}
	managedLlamaCpp := &operatorv1.OperatorDocument{Id: "beepboop", OperatorSessionId: "sess-beepboop", Status: string(constants.OperatorStatusActive), OperatorType: string(constants.OperatorTypeRemote),
		RuntimeConfig: &operatorv1.OperatorRuntimeConfig{Capabilities: inference, InferenceLlamacppEndpoint: "http://127.0.0.1:11480", InferenceLlamacppManaged: true}}
	operators := []*operatorv1.OperatorDocument{embeddedOllama, managedLlamaCpp}

	selected, err := SelectInferenceOperator(operators, "", []string{constants.InferenceProviderLlamaCpp})
	require.NoError(t, err)
	assert.Equal(t, "sess-beepboop", selected.OperatorSessionID, "a llama.cpp class skips the embedded Ollama Operator")

	selected, err = SelectInferenceOperator(operators, "", []string{constants.InferenceProviderOllama})
	require.NoError(t, err)
	assert.Equal(t, "sess-embedded", selected.OperatorSessionID)

	selected, err = SelectInferenceOperator(operators, "", nil)
	require.NoError(t, err)
	assert.Equal(t, "sess-embedded", selected.OperatorSessionID, "no class keeps the embedded preference")

	_, err = SelectInferenceOperator(operators, "", []string{constants.InferenceProviderOllama, constants.InferenceProviderLlamaCpp})
	require.ErrorIs(t, err, constants.ErrInferenceProviderClassesUnservable, "no Operator serves two local providers")
	assert.Contains(t, err.Error(), "ollama, llamacpp")

	_, err = SelectInferenceOperator([]*operatorv1.OperatorDocument{managedLlamaCpp}, "", []string{constants.InferenceProviderOllama})
	require.ErrorIs(t, err, constants.ErrInferenceOperatorNotFound)
	assert.Contains(t, err.Error(), "(beepboop serves llamacpp)", "the error names what each active candidate serves")

	_, err = SelectInferenceOperator(operators, "sess-embedded", []string{constants.InferenceProviderLlamaCpp})
	require.ErrorIs(t, err, constants.ErrInferenceOperatorNotCapable)
	assert.Contains(t, err.Error(), "does not serve providers llamacpp")

	provider, err := ModelPullProvider(operators, "sess-beepboop")
	require.NoError(t, err)
	assert.Equal(t, constants.InferenceProviderLlamaCpp, provider)
}
