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

	"github.com/zerotrustdata/ztd/internal/constants"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// A managed runtime reports its loopback router as its llama.cpp endpoint, so
// routing sees an ordinary llama.cpp Operator.
func TestInferenceProvider_ManagedEndpointSelectsLlamaCpp(t *testing.T) {
	provider, endpoint := InferenceProvider(&operatorv1.OperatorRuntimeConfig{
		InferenceLlamacppManaged:   true,
		InferenceLlamacppEndpoint:  "http://127.0.0.1:11480",
		InferenceLlamacppModelRoot: "/models",
	})
	assert.Equal(t, constants.InferenceProviderLlamaCpp, provider)
	assert.Equal(t, "http://127.0.0.1:11480", endpoint)
}
