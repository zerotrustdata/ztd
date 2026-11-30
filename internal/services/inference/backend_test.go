// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package inference

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

// A managed llama.cpp config is served only through the supervised router, so
// building its provider without the server fails closed. Every other config
// ignores the server argument.
func TestNewProvider_ManagedConfigWithoutServerFailsClosed(t *testing.T) {
	managed := config.InferenceConfig{
		Enabled:           true,
		Provider:          constants.InferenceProviderLlamaCpp,
		LlamaCppManaged:   true,
		LlamaCppEndpoint:  "http://127.0.0.1:11480",
		LlamaCppModelRoot: "unread-model-root",
		LlamaCppPort:      constants.InferenceLlamaCppManagedDefaultPort,
	}
	provider, err := NewProvider(managed, nil, testutil.NewTestLogger())
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)
	require.Nil(t, provider)

	unmanaged := managed
	unmanaged.LlamaCppManaged = false
	unmanaged.LlamaCppPort = 0
	provider, err = NewProvider(unmanaged, nil, testutil.NewTestLogger())
	require.NoError(t, err)
	require.NotNil(t, provider)
	require.NoError(t, provider.Close())
}
