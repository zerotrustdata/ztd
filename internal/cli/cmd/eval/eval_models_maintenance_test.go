// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// A model maintenance command reads the local provider --provider names, not
// the registry's: freezing a llama.cpp inventory over an Ollama registry must
// select the llama.cpp Operator. Hosted models the registry keeps still need
// their classes served.
func TestMaintenanceProviderClasses_LocalFlagReplacesRegistryLocalClass(t *testing.T) {
	registry := []*evalv1.ModelVariant{{ProviderClass: constants.InferenceProviderOllama}, {ProviderClass: constants.InferenceProviderGemini}}

	classes, err := maintenanceProviderClasses("", registry)
	require.NoError(t, err)
	assert.Equal(t, []string{constants.InferenceProviderGemini}, classes)

	classes, err = maintenanceProviderClasses(constants.InferenceProviderLlamaCpp, registry)
	require.NoError(t, err)
	assert.Equal(t, []string{constants.InferenceProviderLlamaCpp, constants.InferenceProviderGemini}, classes)

	for _, invalid := range []string{constants.InferenceProviderGemini, "unknown"} {
		_, err = maintenanceProviderClasses(invalid, nil)
		require.ErrorIs(t, err, constants.ErrInferenceProviderInvalid, invalid)
	}
}

// Freeze, pull, and diff take the local provider class to target; unset keeps
// the default Inference Operator.
func TestModelsMaintenance_RegisterLocalProviderFlag(t *testing.T) {
	for name, cmd := range map[string]*cobra.Command{
		"freeze": modelsFreezeCmd(nativeEvalDeps{}),
		"pull":   modelsPullCmd(nativeEvalDeps{}),
		"diff":   modelsDiffCmd(nativeEvalDeps{}),
	} {
		flag := cmd.Flags().Lookup("provider")
		require.NotNil(t, flag, "%s registers --provider", name)
		assert.Empty(t, flag.DefValue, "%s --provider has no default", name)
	}
}
