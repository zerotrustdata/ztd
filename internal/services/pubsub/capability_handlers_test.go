// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package pubsub

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/inference"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func newCapabilityHandlersTestConfig(t *testing.T, inferenceEnabled bool) (*config.Config, fs.RuntimeFileService) {
	t.Helper()
	cfg := testutil.NewTestConfig(t)
	cfg.Inference = config.InferenceConfig{
		Enabled:        inferenceEnabled,
		Provider:       constants.InferenceProviderOllama,
		OllamaEndpoint: fmt.Sprintf("http://127.0.0.1:%d", constants.InferenceOllamaDefaultPort),
	}
	fileSvc, err := fs.NewRuntimeFileService(cfg.WorkDir, testutil.NewTestLogger())
	require.NoError(t, err)
	return cfg, fileSvc
}

// The caller owns the inference provider: an inference-enabled config with no
// provider is a construction error, never a provider built as a side effect.
func TestNewCapabilityHandlers_InferenceEnabledWithoutProviderFailsClosed(t *testing.T) {
	cfg, fileSvc := newCapabilityHandlersTestConfig(t, true)

	handlers, err := NewCapabilityHandlers(cfg, testutil.NewTestLogger(), fileSvc, mustNewScrubbingSvc(t, testutil.NewTestLogger()), &mockResultsPublisher{}, nil)

	require.ErrorIs(t, err, constants.ErrMissingRequiredField)
	require.Nil(t, handlers)
}

func TestNewCapabilityHandlers_InferenceDisabledIgnoresProvider(t *testing.T) {
	cfg, fileSvc := newCapabilityHandlersTestConfig(t, false)
	provider, err := inference.NewProvider(config.InferenceConfig{
		Enabled:        true,
		Provider:       constants.InferenceProviderOllama,
		OllamaEndpoint: fmt.Sprintf("http://127.0.0.1:%d", constants.InferenceOllamaDefaultPort),
	}, nil, testutil.NewTestLogger())
	require.NoError(t, err)
	t.Cleanup(func() { _ = provider.Close() })

	handlers, err := NewCapabilityHandlers(cfg, testutil.NewTestLogger(), fileSvc, mustNewScrubbingSvc(t, testutil.NewTestLogger()), &mockResultsPublisher{}, provider)

	require.NoError(t, err)
	require.Nil(t, handlers.InferenceProvider)
	require.Nil(t, handlers.Inference)
}
