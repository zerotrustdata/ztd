// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package operatorcapability

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func witnessTestOperator(id, sessionID string, operatorType constants.OperatorType, capabilities ...constants.OperatorCapability) *operatorv1.OperatorDocument {
	values := make([]string, 0, len(capabilities))
	for _, capability := range capabilities {
		values = append(values, string(capability))
	}
	return &operatorv1.OperatorDocument{
		Id:                id,
		OperatorSessionId: sessionID,
		UserId:            "owner-" + id,
		Status:            string(constants.OperatorStatusActive),
		OperatorType:      string(operatorType),
		RuntimeConfig:     &operatorv1.OperatorRuntimeConfig{Capabilities: values},
	}
}

// witnessSelector adapts both public selectors to one shape so the shared
// routing rule is exercised for observer and provenance alike.
type witnessSelector struct {
	capability constants.OperatorCapability
	notFound   error
	ambiguous  error
	selectFor  func([]*operatorv1.OperatorDocument, string) (string, error)
}

func witnessSelectors() []witnessSelector {
	return []witnessSelector{
		{
			capability: constants.OperatorCapabilityObserver,
			notFound:   constants.ErrProviderBoundaryObserverNotFound,
			ambiguous:  constants.ErrProviderBoundaryObserverAmbiguous,
			selectFor: func(ops []*operatorv1.OperatorDocument, sessionID string) (string, error) {
				selected, err := SelectProviderBoundaryObserverForInference(ops, sessionID)
				if err != nil {
					return "", err
				}
				return selected.OperatorSessionID, nil
			},
		},
		{
			capability: constants.OperatorCapabilityProvenance,
			notFound:   constants.ErrProvenanceOperatorNotFound,
			ambiguous:  constants.ErrProvenanceOperatorAmbiguous,
			selectFor: func(ops []*operatorv1.OperatorDocument, sessionID string) (string, error) {
				selected, err := SelectProvenanceOperatorForInference(ops, sessionID)
				if err != nil {
					return "", err
				}
				return selected.OperatorSessionID, nil
			},
		},
	}
}

func TestWitnessForInference_ManyInferenceOperatorsEachWitnessThemselves(t *testing.T) {
	t.Parallel()
	for _, selector := range witnessSelectors() {
		t.Run(string(selector.capability), func(t *testing.T) {
			t.Parallel()
			// Several publicly enrolled hosts, each running its own inference and
			// models and witnessing its own attempts, alongside a dedicated witness.
			operators := []*operatorv1.OperatorDocument{
				witnessTestOperator("host-a", "sess-a", constants.OperatorTypeRemote,
					constants.OperatorCapabilityInference, constants.OperatorCapabilityObserver, constants.OperatorCapabilityProvenance),
				witnessTestOperator("host-b", "sess-b", constants.OperatorTypeRemote,
					constants.OperatorCapabilityData, constants.OperatorCapabilityInference, constants.OperatorCapabilityObserver, constants.OperatorCapabilityProvenance),
				witnessTestOperator("host-c", "sess-c", constants.OperatorTypeRemote,
					constants.OperatorCapabilityInference, constants.OperatorCapabilityObserver, constants.OperatorCapabilityProvenance),
				witnessTestOperator("dedicated", "sess-dedicated", constants.OperatorTypeRemote, selector.capability),
			}
			for _, sessionID := range []string{"sess-a", "sess-b", "sess-c"} {
				selected, err := selector.selectFor(operators, sessionID)
				require.NoError(t, err, sessionID)
				assert.Equal(t, sessionID, selected)
			}
		})
	}
}

func TestWitnessForInference_SelfWitnessBeatsEmbeddedDedicated(t *testing.T) {
	t.Parallel()
	for _, selector := range witnessSelectors() {
		t.Run(string(selector.capability), func(t *testing.T) {
			t.Parallel()
			operators := []*operatorv1.OperatorDocument{
				witnessTestOperator(string(constants.DocIDEmbeddedOperator), "sess-embedded", constants.OperatorTypeEmbedded, selector.capability),
				witnessTestOperator("host-a", "sess-a", constants.OperatorTypeRemote, constants.OperatorCapabilityInference, selector.capability),
			}
			selected, err := selector.selectFor(operators, "sess-a")
			require.NoError(t, err)
			assert.Equal(t, "sess-a", selected)
		})
	}
}

func TestWitnessForInference_FallsBackToSingleDedicatedWitness(t *testing.T) {
	t.Parallel()
	for _, selector := range witnessSelectors() {
		t.Run(string(selector.capability), func(t *testing.T) {
			t.Parallel()
			operators := []*operatorv1.OperatorDocument{
				witnessTestOperator("host-a", "sess-a", constants.OperatorTypeRemote, constants.OperatorCapabilityInference),
				witnessTestOperator("host-b", "sess-b", constants.OperatorTypeRemote, constants.OperatorCapabilityInference),
				witnessTestOperator("dedicated", "sess-dedicated", constants.OperatorTypeRemote, selector.capability),
			}
			for _, sessionID := range []string{"sess-a", "sess-b"} {
				selected, err := selector.selectFor(operators, sessionID)
				require.NoError(t, err, sessionID)
				assert.Equal(t, "sess-dedicated", selected)
			}
		})
	}
}

func TestWitnessForInference_EmbeddedDedicatedWitnessPreferred(t *testing.T) {
	t.Parallel()
	for _, selector := range witnessSelectors() {
		t.Run(string(selector.capability), func(t *testing.T) {
			t.Parallel()
			operators := []*operatorv1.OperatorDocument{
				witnessTestOperator("host-a", "sess-a", constants.OperatorTypeRemote, constants.OperatorCapabilityInference),
				witnessTestOperator("dedicated", "sess-dedicated", constants.OperatorTypeRemote, selector.capability),
				witnessTestOperator(string(constants.DocIDEmbeddedOperator), "sess-embedded", constants.OperatorTypeEmbedded, selector.capability),
			}
			selected, err := selector.selectFor(operators, "sess-a")
			require.NoError(t, err)
			assert.Equal(t, "sess-embedded", selected)
		})
	}
}

func TestWitnessForInference_NeverCrossWitnessesAnotherInferenceOperator(t *testing.T) {
	t.Parallel()
	for _, selector := range witnessSelectors() {
		t.Run(string(selector.capability), func(t *testing.T) {
			t.Parallel()
			// host-b witnesses its own provider and model store, never host-a's.
			operators := []*operatorv1.OperatorDocument{
				witnessTestOperator("host-a", "sess-a", constants.OperatorTypeRemote, constants.OperatorCapabilityInference),
				witnessTestOperator("host-b", "sess-b", constants.OperatorTypeRemote, constants.OperatorCapabilityInference, selector.capability),
			}
			_, err := selector.selectFor(operators, "sess-a")
			require.ErrorIs(t, err, selector.notFound)
			assert.Contains(t, err.Error(), "sess-a")
		})
	}
}

func TestWitnessForInference_AmbiguousAmongDedicatedWitnesses(t *testing.T) {
	t.Parallel()
	for _, selector := range witnessSelectors() {
		t.Run(string(selector.capability), func(t *testing.T) {
			t.Parallel()
			operators := []*operatorv1.OperatorDocument{
				witnessTestOperator("host-a", "sess-a", constants.OperatorTypeRemote, constants.OperatorCapabilityInference),
				witnessTestOperator("dedicated-1", "sess-dedicated-1", constants.OperatorTypeRemote, selector.capability),
				witnessTestOperator("dedicated-2", "sess-dedicated-2", constants.OperatorTypeRemote, selector.capability, constants.OperatorCapabilityData),
			}
			_, err := selector.selectFor(operators, "sess-a")
			require.ErrorIs(t, err, selector.ambiguous)
			assert.Contains(t, err.Error(), "dedicated-1")
			assert.Contains(t, err.Error(), "dedicated-2")
			assert.Contains(t, err.Error(), "--capabilities")

			// The ambiguity never blocks an inference Operator that witnesses itself.
			operators = append(operators, witnessTestOperator("host-b", "sess-b", constants.OperatorTypeRemote,
				constants.OperatorCapabilityInference, selector.capability))
			selected, err := selector.selectFor(operators, "sess-b")
			require.NoError(t, err)
			assert.Equal(t, "sess-b", selected)
		})
	}
}

func TestWitnessForInference_IgnoresInactiveAndUnconfiguredOperators(t *testing.T) {
	t.Parallel()
	for _, selector := range witnessSelectors() {
		t.Run(string(selector.capability), func(t *testing.T) {
			t.Parallel()
			inactiveSelf := witnessTestOperator("host-a", "sess-a", constants.OperatorTypeRemote, constants.OperatorCapabilityInference, selector.capability)
			inactiveSelf.Status = string(constants.OperatorStatusAvailable)
			inactiveDedicated := witnessTestOperator("dedicated-old", "sess-old", constants.OperatorTypeRemote, selector.capability)
			inactiveDedicated.Status = string(constants.OperatorStatusAvailable)
			unconfiguredEmbedded := witnessTestOperator(string(constants.DocIDEmbeddedOperator), "sess-embedded", constants.OperatorTypeEmbedded)
			unconfiguredEmbedded.RuntimeConfig = nil
			operators := []*operatorv1.OperatorDocument{
				inactiveSelf,
				inactiveDedicated,
				unconfiguredEmbedded,
				witnessTestOperator("dedicated", "sess-dedicated", constants.OperatorTypeRemote, selector.capability),
			}
			selected, err := selector.selectFor(operators, "sess-a")
			require.NoError(t, err)
			assert.Equal(t, "sess-dedicated", selected)
		})
	}
}

func TestWitnessForInference_NoWitness(t *testing.T) {
	t.Parallel()
	for _, selector := range witnessSelectors() {
		t.Run(string(selector.capability), func(t *testing.T) {
			t.Parallel()
			_, err := selector.selectFor(nil, "sess-a")
			require.ErrorIs(t, err, selector.notFound)

			_, err = selector.selectFor([]*operatorv1.OperatorDocument{
				witnessTestOperator("host-a", "sess-a", constants.OperatorTypeRemote, constants.OperatorCapabilityInference),
			}, "sess-a")
			require.ErrorIs(t, err, selector.notFound)
		})
	}
}

func TestWitnessForInference_RequiresInferenceSession(t *testing.T) {
	t.Parallel()
	for _, selector := range witnessSelectors() {
		t.Run(string(selector.capability), func(t *testing.T) {
			t.Parallel()
			operators := []*operatorv1.OperatorDocument{
				witnessTestOperator("dedicated", "sess-dedicated", constants.OperatorTypeRemote, selector.capability),
			}
			_, err := selector.selectFor(operators, "")
			require.ErrorIs(t, err, constants.ErrMissingRequiredField)
			assert.NotErrorIs(t, err, selector.notFound)
		})
	}
}
