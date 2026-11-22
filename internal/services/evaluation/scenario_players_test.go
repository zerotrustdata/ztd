// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/services/agentpersona"
)

// triageAnswer is a well-formed Triage markdown answer with high confidence
// on every label.
func triageAnswer(complexity, intent, posture, summary string) string {
	return "Complexity: " + complexity + "\nComplexity confidence: high\nIntent: " + intent + "\nIntent confidence: high\n" +
		"Request posture: " + posture + "\nPosture confidence: high\nIntent summary: " + summary
}

// The Triage persona's output contract names exactly the fields the parser
// reads, so a model following the prompt is never graded malformed.
func TestTriagePersonaContractNamesEveryParsedField(t *testing.T) {
	registry, err := agentpersona.NewRegistry()
	require.NoError(t, err)
	triage, err := registry.Get(agentpersona.IDTriage)
	require.NoError(t, err)
	for _, field := range triageResultContract.Fields {
		assert.Contains(t, triage.OutputContract, field.Label+":", field.Label)
	}
	assert.NotContains(t, triage.OutputContract, "JSON")
	_, err = parseTriageResult(triage.OutputContract)
	assert.Error(t, err, "a copied contract is never a TriageResult")
}
